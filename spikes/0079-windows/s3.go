//go:build windows

package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	sidSystem         = "S-1-5-18"
	sidAdministrators = "S-1-5-32-544"
	sidTrusted        = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
	sidCreatorOwner   = "S-1-3-0"

	// The SDDL decision 2 makes the tree with: owned by Administrators,
	// inheritance off, full control to SYSTEM and Administrators alone.
	protectedSDDL = "O:BAG:SYD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	privateSDDL   = "D:PAI(A;;FA;;;SY)(A;;FA;;;BA)"
)

// s3 measures decision 2's protected tree against a standard user, the
// replaceability walk of §5.3, and §5.6's virtual account reading a secret
// through a directory it cannot list.
func s3(base string) {
	user := "morzer-spike"
	pw := password()
	out, err := run("net.exe", "user", user, pw, "/add")
	if err != nil {
		fail("S3", "create a standard user: %v %s", err, out)
		return
	}
	userSID, _, _, err := windows.LookupSID("", user)
	if err != nil {
		fail("S3", "look up the user: %v", err)
		return
	}
	groups, _ := run("net.exe", "user", user)
	info("S3", "standard user %s (%s), groups: %s", user, userSID, localGroups(groups))
	tok, err := logonNetwork(user, pw)
	if err != nil {
		fail("S3", "log the user on: %v", err)
		return
	}
	defer tok.Close()
	as := func(fn func()) { impersonate(tok, fn) }
	as(func() {
		check(threadUser() == userSID.String(), "S3", "impersonation takes: the thread runs as %s", threadUser())
	})

	// The hazard decision 2 exists for.
	squat := filepath.Join(os.Getenv("ProgramData"), "morzer-squat")
	var squatErr error
	as(func() { squatErr = os.Mkdir(squat, 0o755) })
	owner := ownerOf(squat)
	check(squatErr == nil && owner == userSID.String(), "S3.1", "a standard user creates %s and owns it: %v, owner %s", squat, squatErr, owner)

	tree := filepath.Join(os.Getenv("ProgramData"), "morzer-spike")
	if err := mkdirSDDL(tree, protectedSDDL); err != nil {
		fail("S3", "make the protected tree: %v", err)
		return
	}
	etc := filepath.Join(tree, "etc", "demo")
	_ = os.MkdirAll(etc, 0o755)
	cfg := filepath.Join(etc, "installation.yaml")
	writeFile(cfg, "id: inst\n")
	info("S3.2", "tree %s: owner %s, DACL %s", tree, ownerOf(tree), describeDACL(tree))

	attempts := []struct {
		what string
		op   func() error
	}{
		{"create a file in the tree's root", func() error { return os.WriteFile(filepath.Join(tree, "planted.txt"), nil, 0o644) }},
		{"create a directory under etc\\demo", func() error { return os.Mkdir(filepath.Join(etc, "planted"), 0o755) }},
		{"open installation.yaml for writing", func() error {
			f, err := os.OpenFile(cfg, os.O_WRONLY, 0)
			if err == nil {
				f.Close()
			}
			return err
		}},
		{"read installation.yaml", func() error { _, err := os.ReadFile(cfg); return err }},
		{"delete installation.yaml", func() error { return os.Remove(cfg) }},
		{"rename installation.yaml", func() error { return os.Rename(cfg, cfg+".moved") }},
		{"rewrite the tree's DACL", func() error {
			return setDACL(tree, "D:PAI(A;OICI;FA;;;"+userSID.String()+")")
		}},
		{"take ownership of the tree", func() error {
			return windows.SetNamedSecurityInfo(tree, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, userSID, nil, nil, nil)
		}},
	}
	for _, a := range attempts {
		var err error
		as(func() { err = a.op() })
		check(err != nil, "S3.2", "the standard user cannot %s: %s", a.what, errno(err))
	}

	s3Walk(tree, userSID, as)
	s3Service(tree)
}

func password() string {
	b := make([]byte, 5) // net user asks before taking more than 14 characters
	_, _ = rand.Read(b)
	return "Ms1!" + hex.EncodeToString(b)
}

func localGroups(netUser string) string {
	for _, line := range strings.Split(netUser, "\n") {
		if strings.HasPrefix(line, "Local Group Memberships") {
			return strings.Join(strings.Fields(strings.TrimPrefix(line, "Local Group Memberships")), " ")
		}
	}
	return "?"
}

var procLogonUserW = windows.NewLazySystemDLL("advapi32.dll").NewProc("LogonUserW")

// logonNetwork logs user on with a network logon, which gives an
// impersonation token without the interactive logon right.
func logonNetwork(user, pw string) (windows.Token, error) {
	var tok windows.Token
	r, _, e := procLogonUserW.Call(
		uintptr(unsafe.Pointer(utf16(user))), uintptr(unsafe.Pointer(utf16("."))),
		uintptr(unsafe.Pointer(utf16(pw))), 3 /* LOGON32_LOGON_NETWORK */, 0, uintptr(unsafe.Pointer(&tok)))
	if r == 0 {
		return 0, e
	}
	return tok, nil
}

// impersonate runs fn on this OS thread as tok's user.
func impersonate(tok windows.Token, fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.SetThreadToken(nil, tok); err != nil {
		fail("S3", "impersonate: %v", err)
		return
	}
	defer windows.RevertToSelf()
	fn()
}

func threadUser() string {
	var t windows.Token
	if err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &t); err != nil {
		return "no thread token: " + err.Error()
	}
	defer t.Close()
	u, err := t.GetTokenUser()
	if err != nil {
		return err.Error()
	}
	return u.User.Sid.String()
}

func mkdirSDDL(path, sddl string) error {
	_ = os.RemoveAll(path)
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	return windows.CreateDirectory(utf16(path), sa)
}

// setDACL replaces path's DACL with the one sddl gives; a "P" in it turns
// inheritance off.
func setDACL(path, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	si := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	if strings.Contains(sddl, "D:P") {
		si |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, si, nil, nil, dacl, nil)
}

func ownerOf(path string) string {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return "unreadable: " + errno(err)
	}
	o, _, err := sd.Owner()
	if err != nil || o == nil {
		return "none"
	}
	return o.String()
}

type ace struct {
	allow bool
	flags byte
	mask  uint32
	sid   string
}

func acesOf(path string) ([]ace, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return nil, fmt.Errorf("no DACL: %v", err)
	}
	var out []ace
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var a *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &a); err != nil {
			return nil, err
		}
		sid := (*windows.SID)(unsafe.Pointer(&a.SidStart))
		out = append(out, ace{allow: a.Header.AceType == 0, flags: a.Header.AceFlags, mask: uint32(a.Mask), sid: sid.String()})
	}
	return out, nil
}

func describeDACL(path string) string {
	aces, err := acesOf(path)
	if err != nil {
		return err.Error()
	}
	var parts []string
	for _, a := range aces {
		kind := "deny"
		if a.allow {
			kind = "allow"
		}
		parts = append(parts, fmt.Sprintf("%s %s 0x%x flags 0x%x", kind, a.sid, a.mask, a.flags))
	}
	return strings.Join(parts, "; ")
}

const (
	fileWriteData   = 0x2 // FILE_ADD_FILE on a directory
	fileAppendData  = 0x4 // FILE_ADD_SUBDIRECTORY on a directory
	fileWriteEA     = 0x10
	fileDeleteChild = 0x40
	fileWriteAttrs  = 0x100
	accessDelete    = 0x10000
	writeDAC        = 0x40000
	writeOwner      = 0x80000
	genericAll      = 0x10000000
	genericWrite    = 0x40000000
	inheritOnly     = 0x08
)

// walk is §5.3's replaceability walk, from the volume root to path. literal
// reads the prose as written: any write bit to anyone else, inherit-only
// ACEs included. refined counts only what lets someone else replace what is
// already there: on the object itself, not an inherit-only template, and on
// a directory only the right to delete a child, never the right to add one.
func walk(path string, refined bool) []string {
	var findings []string
	vol := filepath.VolumeName(path) + `\`
	parts := strings.Split(strings.TrimPrefix(path, vol), `\`)
	cur := vol
	for i := -1; i < len(parts); i++ {
		if i >= 0 {
			cur = filepath.Join(cur, parts[i])
		}
		st, err := os.Lstat(cur)
		if err != nil {
			findings = append(findings, cur+": "+err.Error())
			continue
		}
		isDir := st.IsDir()
		switch o := ownerOf(cur); o {
		case sidSystem, sidAdministrators, sidTrusted:
		default:
			findings = append(findings, fmt.Sprintf("%s: owned by %s", cur, o))
		}
		aces, err := acesOf(cur)
		if err != nil {
			findings = append(findings, cur+": "+err.Error())
			continue
		}
		for _, a := range aces {
			if !a.allow {
				continue
			}
			switch a.sid {
			case sidSystem, sidAdministrators, sidTrusted:
				continue
			}
			bad := uint32(accessDelete | writeDAC | writeOwner | genericAll | genericWrite)
			if refined {
				if a.flags&inheritOnly != 0 {
					continue
				}
				if isDir {
					bad |= fileDeleteChild
				} else {
					bad |= fileWriteData | fileAppendData
				}
			} else {
				bad |= fileWriteData | fileAppendData | fileWriteEA | fileWriteAttrs | fileDeleteChild
			}
			if a.mask&bad != 0 {
				findings = append(findings, fmt.Sprintf("%s: %s may 0x%x (flags 0x%x)", cur, a.sid, a.mask&bad, a.flags))
			}
		}
	}
	return findings
}

// s3Walk runs both readings of the walk over real paths and over trees a
// standard user can, or cannot, replace a file in, and checks each verdict
// against what the user can actually do.
func s3Walk(tree string, userSID *windows.SID, as func(func())) {
	pf := filepath.Join(os.Getenv("ProgramFiles"), "morzer-spike")
	_ = os.MkdirAll(pf, 0o755)
	self, _ := os.Executable()
	exe := filepath.Join(pf, "morzer.exe")
	_ = copyFile(self, exe, nil)
	for _, p := range []string{`C:\`, os.Getenv("ProgramData"), os.Getenv("ProgramFiles")} {
		info("S3.3", "%s: owner %s, DACL %s", p, ownerOf(p), describeDACL(p))
	}
	for _, p := range []string{exe, filepath.Join(tree, "etc", "demo", "installation.yaml")} {
		lit, ref := walk(p, false), walk(p, true)
		info("S3.3", "walk of %s, as written: %d findings %v", p, len(lit), lit)
		check(len(ref) == 0, "S3.3", "walk of %s, counting only what replaces: %d findings %v", p, len(ref), ref)
	}

	bu := userSID.String()
	enablePrivilege("SeRestorePrivilege")
	cases := []struct {
		name     string
		dirSDDL  string // added to the protected directory, "" for none
		fileSDDL string // the file's whole DACL, "" to inherit
		owner    bool   // the file is owned by the user
		exploit  func(f string) error
		canWin   bool
	}{
		{"owner is the user", "", "", true, func(f string) error {
			if err := setDACL(f, "D:PAI(A;;FA;;;"+bu+")"); err != nil {
				return err
			}
			return os.WriteFile(f, []byte("replaced"), 0o644)
		}, true},
		{"file grants write data", "", "D:PAI(A;;FA;;;SY)(A;;FA;;;BA)(A;;FW;;;" + bu + ")", false, overwrite, true},
		{"directory grants delete child and add file", "(A;;0x46;;;" + bu + ")", "", false, func(f string) error {
			if err := os.Remove(f); err != nil {
				return err
			}
			return os.WriteFile(f, []byte("replaced"), 0o644)
		}, true},
		{"file grants delete", "", "D:PAI(A;;FA;;;SY)(A;;FA;;;BA)(A;;SD;;;" + bu + ")", false, func(f string) error {
			return os.Remove(f)
		}, true},
		{"file grants WRITE_DAC", "", "D:PAI(A;;FA;;;SY)(A;;FA;;;BA)(A;;WD;;;" + bu + ")", false, func(f string) error {
			// By handle: SetNamedSecurityInfo also reads the old DACL,
			// which WRITE_DAC alone does not allow.
			// SetKernelObjectSecurity writes the DACL as given, with no
			// inheritance to compute, so it needs nothing but WRITE_DAC.
			h, err := ntOpen(f, windows.WRITE_DAC)
			if err != nil {
				return fmt.Errorf("open for WRITE_DAC: %w", err)
			}
			sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + bu + ")")
			if err != nil {
				windows.CloseHandle(h)
				return err
			}
			r, _, e := procSetKernelObjectSecurity.Call(uintptr(h), uintptr(windows.DACL_SECURITY_INFORMATION), uintptr(unsafe.Pointer(sd)))
			windows.CloseHandle(h)
			if r == 0 {
				return fmt.Errorf("SetKernelObjectSecurity: %w", e)
			}
			return overwrite(f)
		}, true},
		{"file grants WRITE_OWNER", "", "D:PAI(A;;FA;;;SY)(A;;FA;;;BA)(A;;WO;;;" + bu + ")", false, func(f string) error {
			sid, _ := windows.StringToSid(bu)
			if err := windows.SetNamedSecurityInfo(f, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, sid, nil, nil, nil); err != nil {
				return err
			}
			if err := setDACL(f, "D:PAI(A;;FA;;;"+bu+")"); err != nil {
				return err
			}
			return os.WriteFile(f, []byte("replaced"), 0o644)
		}, true},
		{"directory has CREATOR OWNER and add file, as ProgramData", "(A;OICIIO;FA;;;CO)(A;;0x6;;;" + bu + ")", "", false, func(f string) error {
			if err := os.WriteFile(f, []byte("replaced"), 0o644); err == nil {
				return nil
			}
			if err := os.Remove(f); err == nil {
				return nil
			}
			return os.Rename(f, f+".moved")
		}, false},
	}
	for i, c := range cases {
		d := filepath.Join(tree, fmt.Sprintf("m%d", i+1))
		_ = os.MkdirAll(d, 0o755)
		if c.dirSDDL != "" {
			if err := setDACL(d, "D:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"+c.dirSDDL); err != nil {
				fail("S3.3", "%s: set the directory's DACL: %v", c.name, err)
				continue
			}
		}
		f := filepath.Join(d, "morzer.exe")
		writeFile(f, "original")
		if c.fileSDDL != "" {
			if err := setDACL(f, c.fileSDDL); err != nil {
				fail("S3.3", "%s: set the file's DACL: %v", c.name, err)
				continue
			}
		}
		if c.owner {
			if err := windows.SetNamedSecurityInfo(f, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, userSID, nil, nil, nil); err != nil {
				fail("S3.3", "%s: give the file to the user: %v", c.name, err)
				continue
			}
		}
		lit, ref := walk(f, false), walk(f, true)
		var err error
		as(func() { err = c.exploit(f) })
		won := err == nil
		why := "ok"
		if err != nil {
			why = err.Error()
		}
		check(won == c.canWin, "S3.3", "%s: the standard user %s the file: %s", c.name, map[bool]string{true: "replaces or removes", false: "cannot replace"}[won], why)
		check((len(ref) > 0) == won, "S3.3", "%s: the walk counting only what replaces %s: %v", c.name, map[bool]string{true: "refuses", false: "passes"}[len(ref) > 0], ref)
		info("S3.3", "%s: the walk as written %s: %v", c.name, map[bool]string{true: "refuses", false: "passes"}[len(lit) > 0], lit)
	}
}

// ntOpen opens path asking for access and nothing else. CreateFile adds
// FILE_READ_ATTRIBUTES, which a grant of write data or WRITE_DAC alone
// does not give, so it would refuse what an attacker calling NtCreateFile
// gets. Synchronous I/O needs SYNCHRONIZE, which WRITE_DAC alone lacks, so
// only an open that reads or writes asks for it.
func ntOpen(path string, access uint32) (windows.Handle, error) {
	options := uint32(windows.FILE_NON_DIRECTORY_FILE)
	if access&(windows.FILE_WRITE_DATA|windows.FILE_READ_DATA) != 0 {
		access |= windows.SYNCHRONIZE
		options |= windows.FILE_SYNCHRONOUS_IO_NONALERT
	}
	name, err := windows.NewNTUnicodeString(`\??\` + path)
	if err != nil {
		return 0, err
	}
	oa := windows.OBJECT_ATTRIBUTES{ObjectName: name, Attributes: windows.OBJ_CASE_INSENSITIVE}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var h windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, access, &oa, &iosb, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN, options, 0, 0)
	return h, err
}

// overwrite writes over a file's bytes in place with FILE_WRITE_DATA alone,
// which is all a write grant needs to give.
func overwrite(f string) error {
	h, err := ntOpen(f, windows.FILE_WRITE_DATA)
	if err != nil {
		return fmt.Errorf("open for FILE_WRITE_DATA: %w", err)
	}
	defer windows.CloseHandle(h)
	var n uint32
	if err := windows.WriteFile(h, []byte("replaced"), &n, nil); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

var procSetKernelObjectSecurity = windows.NewLazySystemDLL("advapi32.dll").NewProc("SetKernelObjectSecurity")

func enablePrivilege(name string) {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &tok); err != nil {
		info("S3", "open token: %v", err)
		return
	}
	defer tok.Close()
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, utf16(name), &luid); err != nil {
		info("S3", "lookup %s: %v", name, err)
		return
	}
	tp := windows.Tokenprivileges{PrivilegeCount: 1}
	tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
	if err := windows.AdjustTokenPrivileges(tok, false, &tp, 0, nil, nil); err != nil {
		info("S3", "enable %s: %v", name, err)
	}
}

// s3Service starts a service under its virtual account and has it open the
// secret its declaration names, the one it does not, and the directory.
func s3Service(tree string) {
	const name = "MorzerSpikeSvc"
	secrets := filepath.Join(tree, "run", "demo", "secrets")
	_ = os.MkdirAll(secrets, 0o755)
	binDir := `C:\morzer-spike-bin`
	_ = os.MkdirAll(binDir, 0o755)
	self, _ := os.Executable()
	exe := filepath.Join(binDir, "probe.exe")
	_ = copyFile(self, exe, nil)
	outDir := `C:\morzer-spike-out`
	_ = os.MkdirAll(outDir, 0o755)
	outFile := filepath.Join(outDir, "svc.txt")
	_ = os.Remove(outFile)

	m, err := mgr.Connect()
	if err != nil {
		fail("S3.4", "connect to the service manager: %v", err)
		return
	}
	defer m.Disconnect()
	s, err := m.CreateService(name, exe, mgr.Config{
		ServiceStartName: `NT SERVICE\` + name,
		StartType:        mgr.StartManual,
		DisplayName:      "morzer spike",
	}, "svc", name, secrets, outFile)
	if err != nil {
		fail("S3.4", "create the service: %v", err)
		return
	}
	defer func() { _ = s.Delete(); s.Close() }()
	svcSID, _, _, err := windows.LookupSID("", `NT SERVICE\`+name)
	if err != nil {
		fail("S3.4", "look up the virtual account: %v", err)
		return
	}
	info("S3.4", "virtual account NT SERVICE\\%s is %s", name, svcSID)
	named := filepath.Join(secrets, "db_password")
	other := filepath.Join(secrets, "api_token")
	writeFile(named, "s3cret")
	writeFile(other, "other")
	if err := setDACL(named, privateSDDL+"(A;;FR;;;"+svcSID.String()+")"); err != nil {
		fail("S3.4", "grant the named secret: %v", err)
	}
	_ = setDACL(other, privateSDDL)
	info("S3.4", "secrets directory DACL: %s", describeDACL(secrets))
	if err := s.Start(); err != nil {
		fail("S3.4", "start the service: %v", err)
		return
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		st, err := s.Query()
		if err == nil && st.State == svc.Stopped {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		fail("S3.4", "the service wrote nothing: %v", err)
		return
	}
	facts := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			facts[k] = v
		}
	}
	check(facts["user"] == svcSID.String(), "S3.4", "the service runs as its virtual account: %s", facts["user"])
	check(facts["named"] == "s3cret", "S3.4", "it opens the secret its declaration names, through directories it cannot list: %s", facts["named"])
	check(strings.HasPrefix(facts["other"], "errno 5"), "S3.4", "it cannot open the secret it is not granted: %s", facts["other"])
	check(strings.HasPrefix(facts["list"], "errno 5"), "S3.4", "it cannot list the private secrets directory: %s", facts["list"])
}

type spikeService struct{ secrets, out string }

func (s *spikeService) Execute(_ []string, _ <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	status <- svc.Status{State: svc.Running}
	var lines []string
	lines = append(lines, "user="+tokenUser())
	_, err := os.ReadDir(s.secrets)
	lines = append(lines, "list="+errno(err))
	raw, err := os.ReadFile(filepath.Join(s.secrets, "db_password"))
	if err != nil {
		lines = append(lines, "named="+errno(err))
	} else {
		lines = append(lines, "named="+string(raw))
	}
	raw, err = os.ReadFile(filepath.Join(s.secrets, "api_token"))
	if err != nil {
		lines = append(lines, "other="+errno(err))
	} else {
		lines = append(lines, "other="+string(raw))
	}
	_ = os.WriteFile(s.out, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
	status <- svc.Status{State: svc.StopPending}
	return false, 0
}

func svcRole(name, secrets, out string) {
	if err := svc.Run(name, &spikeService{secrets: secrets, out: out}); err != nil {
		_ = os.WriteFile(out, []byte("run="+err.Error()+"\n"), 0o644)
	}
}
