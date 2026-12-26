package atomicfs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/morzecrew/morzer/internal/domain"
)

// The accounts the tree trusts: SYSTEM, Administrators and, for the walk of
// what Windows itself installed, TrustedInstaller (RFC 0079 decisions 2, 30).
const (
	sidSystem         = "S-1-5-18"
	sidAdministrators = "S-1-5-32-544"
	sidTrusted        = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
)

// Access bits that let someone else change, replace or remove an entry.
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

	aceInheritOnly = 0x08
	aceInherited   = 0x10

	// anyWrite is every right decision 2 refuses to anyone else on the
	// manager's own tree, adding a file or a folder included.
	anyWrite = fileWriteData | fileAppendData | fileWriteEA | fileDeleteChild | fileWriteAttrs |
		accessDelete | writeDAC | writeOwner | genericAll | genericWrite
)

// protectedRootSDDL is the machine's root as decision 2 makes it: owned by
// Administrators, inheritance off, full control to SYSTEM and Administrators
// alone, inherited by what is made inside it.
const protectedRootSDDL = "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

// templateSDDL is the DACL a mode names on Windows (RFC 0079 decision 3). The
// private template, 0700, 0600 and 0400, is SYSTEM and Administrators; the
// shared one, 0750 and 0640, is the same until a supervisor names the
// installation's service accounts (tasks run as SYSTEM, decision 7); the
// public one, a mode readable by others, adds read and execute for Users.
// Under a root that is not the machine's, the user who made the tree keeps
// full control of it, so a tree made without elevation stays theirs. Each of
// readers, a SID, may read a file besides: a service's account, for a secret
// its service takes (decision 4).
func templateSDDL(mode fs.FileMode, dir bool, path string, readers ...string) string {
	inherit := ""
	if dir {
		inherit = "OICI"
	}
	grant := func(rights, sid string) string { return "(A;" + inherit + ";" + rights + ";;;" + sid + ")" }
	aces := grant("FA", "SY") + grant("FA", "BA")
	if mode&0o004 != 0 {
		aces += grant("0x1200a9", "BU")
	}
	if user := currentUser(); user != "" && user != sidSystem && !inMachineTree(path) {
		aces += grant("FA", user)
	}
	for _, sid := range readers {
		aces += grant("FR", sid)
	}
	return "D:P" + aces
}

// currentUser is the SID of the token's user, or "" when it cannot be read.
var currentUser = sync.OnceValue(func() string {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return ""
	}
	return user.User.Sid.String()
})

// machineRoot is %ProgramData%\morzer as the paths in use spell it, which
// UseMachineRoot sets, and a seam for the tests, which cannot make that tree
// their own.
var machineRoot = domain.MachineRoot

// UseMachineRoot names root as the machine's tree for the templates, spelled
// as the layout in use spells it: by another case, a short name or a junction
// it is the same tree, which no template grants its user (RFC 0079 decision
// 57).
func UseMachineRoot(root string) { machineRoot = func() string { return root } }

// inMachineTree reports whether path is the machine's root or under it.
func inMachineTree(path string) bool {
	root := machineRoot()
	abs, err := filepath.Abs(path)
	if err != nil || root == "" {
		return false
	}
	return strings.EqualFold(abs, root) || strings.HasPrefix(strings.ToLower(abs), strings.ToLower(root)+`\`)
}

// templateACL is the access list templateSDDL names.
func templateACL(path string, mode fs.FileMode, dir bool, readers ...string) (*windows.ACL, error) {
	sd, err := windows.SecurityDescriptorFromString(templateSDDL(mode, dir, path, readers...))
	if err != nil {
		return nil, domain.Internal(err, "cannot build the access list for %s", path)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return nil, domain.Internal(err, "cannot build the access list for %s", path)
	}
	return dacl, nil
}

const setProtectedDACL = windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION |
	windows.PROTECTED_DACL_SECURITY_INFORMATION)

// applyTemplate gives path the access list its mode names, inheritance off
// (RFC 0079 decision 3).
func applyTemplate(path string, mode fs.FileMode, dir bool, readers ...string) error {
	dacl, err := templateACL(path, mode, dir, readers...)
	if err != nil {
		return err
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, setProtectedDACL, nil, nil, dacl, nil); err != nil {
		return domain.Internal(err, "cannot set the access list of %s", path)
	}
	return nil
}

// modeDiffers says how path's access list differs from the one want names.
func modeDiffers(path string, info fs.FileInfo, want fs.FileMode, readers ...string) (string, error) {
	return templateDiffers(path, want, info.IsDir(), readers...)
}

type winACE struct {
	kind  byte
	allow bool
	flags byte
	mask  uint32
	sid   string
}

// The ACE types that deny: plain, object, callback and callback object. Every
// other type in an access list counts as a grant, so one this code does not
// know, a conditional allow among them, is never taken as harmless.
func denies(kind byte) bool {
	switch kind {
	case windows.ACCESS_DENIED_ACE_TYPE, 0x6, 0xa, 0xc:
		return true
	}
	return false
}

// objectACE says the ACE carries a flags field and up to two GUIDs between its
// mask and its SID: the allow and deny object types, and their callback forms.
func objectACE(kind byte) bool { return kind == 0x5 || kind == 0x6 || kind == 0xb || kind == 0xc }

// acesOf lists a security descriptor's DACL.
func acesOf(sd *windows.SECURITY_DESCRIPTOR) ([]winACE, error) {
	dacl, _, err := sd.DACL()
	if err != nil {
		return nil, err
	}
	if dacl == nil {
		return nil, errors.New("no access list: anyone may do anything")
	}
	var out []winACE
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var a *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &a); err != nil {
			return nil, err
		}
		start := unsafe.Pointer(&a.SidStart) //nolint:gosec // the SID follows the ACE's mask in the ACL
		if kind := a.Header.AceType; objectACE(kind) {
			// The object types put a flags field where the SID would be,
			// then an object type GUID and an inherited one, each only
			// when its flag is set.
			guids := *(*uint32)(start) //nolint:gosec // the flags field of an object ACE
			start = unsafe.Add(start, 4+16*int(guids&1)+16*int(guids>>1&1))
		}
		sid := (*windows.SID)(start)
		out = append(out, winACE{kind: a.Header.AceType, allow: !denies(a.Header.AceType),
			flags: a.Header.AceFlags, mask: uint32(a.Mask), sid: sid.String()})
	}
	return out, nil
}

func protected(sd *windows.SECURITY_DESCRIPTOR) bool {
	control, _, err := sd.Control()
	return err == nil && control&windows.SE_DACL_PROTECTED != 0
}

// templateDiffers says how path's DACL differs from the one its mode names,
// or "" when it is that one (decision 3: CheckMode compares DACLs).
func templateDiffers(path string, want fs.FileMode, dir bool, readers ...string) (string, error) {
	got, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "", domain.Internal(err, "cannot read the access list of %s", path)
	}
	wantSD, err := windows.SecurityDescriptorFromString(templateSDDL(want, dir, path, readers...))
	if err != nil {
		return "", domain.Internal(err, "cannot build the access list for %s", path)
	}
	gotACEs, err := acesOf(got)
	if err != nil {
		return fmt.Sprintf("access list: %v", err), nil
	}
	wantACEs, err := acesOf(wantSD)
	if err != nil {
		return "", domain.Internal(err, "cannot build the access list for %s", path)
	}
	norm := func(aces []winACE) []string {
		out := make([]string, 0, len(aces))
		for _, a := range aces {
			out = append(out, fmt.Sprintf("%d %s 0x%x 0x%x", a.kind, a.sid, a.mask, a.flags&^aceInherited))
		}
		slices.Sort(out)
		return out
	}
	name := templateName(want)
	switch {
	case !protected(got):
		return fmt.Sprintf("inherits its access list, expected the %s template of mode %04o", name, want.Perm()), nil
	case !slices.Equal(norm(gotACEs), norm(wantACEs)):
		return fmt.Sprintf("access list is not the %s template of mode %04o", name, want.Perm()), nil
	}
	return "", nil
}

func templateName(mode fs.FileMode) string {
	switch {
	case mode&0o004 != 0:
		return "public"
	case mode&0o040 != 0:
		return "shared"
	}
	return "private"
}

// accountName names a SID for a message, as DOMAIN\name when it can.
func accountName(sid string) string {
	s, err := windows.StringToSid(sid)
	if err != nil {
		return sid
	}
	account, domainName, _, err := s.LookupAccount("")
	if err != nil {
		return sid
	}
	if domainName == "" {
		return account
	}
	return domainName + `\` + account
}

// securityOf reads path's own owner and DACL, not those of what a link or
// junction names.
func securityOf(path string) (*windows.SECURITY_DESCRIPTOR, bool, bool, error) {
	h, err := openNoFollow(path, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		return nil, false, false, err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return nil, false, false, err
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, false, false, err
	}
	dir := info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	reparse := info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	return sd, dir, reparse, nil
}

func ownerSID(sd *windows.SECURITY_DESCRIPTOR) string {
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return ""
	}
	return owner.String()
}

// replaceableEntryWindows says why someone other than SYSTEM, Administrators
// and TrustedInstaller could replace or remove one entry, or "" (RFC 0079
// decision 30): its owner, or an ACE that applies to the entry itself and
// grants delete, a change of its access list or owner, or, on a file, a
// write, or, on a directory, the deletion of a child. The right to add a file
// or a folder to a directory does not let anyone replace what is there.
func replaceableEntryWindows(p string, sd *windows.SECURITY_DESCRIPTOR, dir bool) (string, error) {
	switch owner := ownerSID(sd); owner {
	case sidSystem, sidAdministrators, sidTrusted:
	default:
		return fmt.Sprintf("%s is owned by %s, not SYSTEM, Administrators or TrustedInstaller", p, accountName(owner)), nil
	}
	aces, err := acesOf(sd)
	if err != nil {
		return fmt.Sprintf("%s: %v", p, err), nil
	}
	bad := uint32(accessDelete | writeDAC | writeOwner | genericAll | genericWrite)
	if dir {
		bad |= fileDeleteChild
	} else {
		bad |= fileWriteData | fileAppendData
	}
	for _, a := range aces {
		if !a.allow || a.flags&aceInheritOnly != 0 || trustedSID(a.sid, true) {
			continue
		}
		if a.mask&bad != 0 {
			return fmt.Sprintf("%s can be replaced by %s", p, accountName(a.sid)), nil
		}
	}
	return "", nil
}

func trustedSID(sid string, installer bool) bool {
	return sid == sidSystem || sid == sidAdministrators || installer && sid == sidTrusted
}

// replaceableByOthersHere is the Windows walk (RFC 0079 decision 30, §5.3):
// from the volume root to the entry, each directory, each link or junction
// and what it names, and the entry itself. A uid means nothing here.
func replaceableByOthersHere(path string, _ int) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", domain.Internal(err, "cannot resolve %s", path)
	}
	return walkWindows(abs, 0)
}

func walkWindows(path string, links int) (string, error) {
	vol := filepath.VolumeName(path)
	cur := vol + `\`
	judge := func(p string) (bool, error) {
		sd, dir, reparse, err := securityOf(p)
		if err != nil {
			return false, domain.Internal(err, "cannot read who can write %s", p)
		}
		who, err := replaceableEntryWindows(p, sd, dir)
		if who != "" || err != nil {
			return reparse, &replaceable{who, err}
		}
		return reparse, nil
	}
	if _, err := judge(cur); err != nil {
		return unwrapReplaceable(err)
	}
	for _, name := range strings.Split(strings.TrimPrefix(path[len(vol):], `\`), `\`) {
		if name == "" || name == "." {
			continue
		}
		next := filepath.Join(cur, name)
		reparse, err := judge(next)
		if err != nil {
			return unwrapReplaceable(err)
		}
		if !reparse {
			cur = next
			continue
		}
		// A link or a junction is followed as a symlink is, within the
		// same bound, and what it names is walked from its own root.
		if links++; links > maxLinks {
			return "", domain.Internal(nil, "%s passes through more than %d links", path, maxLinks)
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", domain.Internal(err, "cannot read the link %s", next)
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(cur, target)
		}
		if who, err := walkWindows(filepath.Clean(target), links); who != "" || err != nil {
			return who, err
		}
		cur = filepath.Clean(target)
	}
	return "", nil
}

// replaceable carries a finding, or an error, out of judge.
type replaceable struct {
	who string
	err error
}

func (r *replaceable) Error() string { return r.who }

func unwrapReplaceable(err error) (string, error) {
	if r, ok := errors.AsType[*replaceable](err); ok {
		return r.who, r.err
	}
	return "", err
}

// EnsureProtectedRoot makes the machine's root as decision 2 says, when it is
// absent: created in one call with its access list, so it is never readable
// or writable by anyone else, even for a moment. A root that exists is
// checked, and refused if anyone else can write it, never repaired.
func EnsureProtectedRoot(root string) error {
	if _, err := os.Lstat(root); err == nil {
		return CheckProtectedTree(root)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return domain.Internal(err, "cannot read %s", root)
	}
	sd, err := windows.SecurityDescriptorFromString(protectedRootSDDL)
	if err != nil {
		return domain.Internal(err, "cannot build the access list for %s", root)
	}
	name, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return domain.Internal(err, "cannot create %s", root)
	}
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	if err := windows.CreateDirectory(name, sa); err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return CheckProtectedTree(root)
		}
		return domain.Internal(err, "cannot create %s", root)
	}
	return nil
}

// CheckProtectedTree checks the machine's root and the layout's folders in it
// (RFC 0079 decision 32): the root, etc, var, var\lib, run and opt, and each
// installation's folder in etc, var\lib, run and opt. Each must be a folder,
// not a link, owned by SYSTEM or Administrators, with inheritance off, and
// give no one else any right to write, add, delete or change permissions. A
// folder that fails is refused, never repaired in place (decision 2).
func CheckProtectedTree(root string) error {
	check := func(p string) error {
		why, err := ProtectedDiffers(p)
		if err != nil {
			return err
		}
		if why != "" {
			return domain.Preflight(nil, "%s %s, so morzer will not use the tree at %s", p, why, root).
				WithHint("whoever could write it may have left something there: move %s aside, check it, and run "+
					"`morzer init` again from an elevated prompt", root)
		}
		return nil
	}
	// The root and the layout's folders first, so none is listed before
	// it is known not to be a link or junction to somewhere else.
	if err := check(root); err != nil {
		return err
	}
	for _, sub := range []string{"etc", "var", `var\lib`, "run", "opt"} {
		if err := check(filepath.Join(root, sub)); err != nil {
			return err
		}
	}
	for _, sub := range []string{"etc", `var\lib`, "run", "opt"} {
		children, err := os.ReadDir(filepath.Join(root, sub))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return domain.Internal(err, "cannot list %s", filepath.Join(root, sub))
		}
		for _, c := range children {
			if err := check(filepath.Join(root, sub, c.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// ProtectedDiffers says how the folder at p falls short of the machine tree's
// protection (RFC 0079 decision 32), or "" when it does not, or is absent: a
// folder, not a link, owned by SYSTEM or Administrators, with inheritance off,
// and giving no one else a right to write, add, delete or change permissions.
func ProtectedDiffers(p string) (string, error) {
	sd, dir, reparse, err := securityOf(p)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return "", nil
	}
	if err != nil {
		return "", domain.Internal(err, "cannot read who can write %s", p)
	}
	switch {
	case reparse:
		return "is a link or junction", nil
	case !dir:
		return "is not a folder", nil
	}
	if owner := ownerSID(sd); !trustedSID(owner, false) {
		return "is owned by " + accountName(owner), nil
	}
	if !protected(sd) {
		return "inherits its permissions", nil
	}
	aces, err := acesOf(sd)
	if err != nil {
		return err.Error(), nil
	}
	for _, a := range aces {
		if a.allow && !trustedSID(a.sid, false) && a.mask&anyWrite != 0 {
			return "can be written by " + accountName(a.sid), nil
		}
	}
	return "", nil
}
