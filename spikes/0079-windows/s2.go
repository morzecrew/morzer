//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// s2 measures §5.4's atomic replace and §9's retry, decision 13's directory
// symlink, the 260-character limit, and decision 27's rename of a release a
// running process holds a file in.
func s2(base string) {
	dir := filepath.Join(base, "s2")
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail("S2", "workdir: %v", err)
		return
	}
	s2Replace(dir)
	s2Scanner(dir)
	s2Current(dir)
	s2LongPath(dir)
	s2ReleaseRename(dir)
}

// s2Replace renames over a rendered file another process holds open, with
// each share mode a holder might use.
func s2Replace(dir string) {
	target := filepath.Join(dir, "rendered.env")
	for _, share := range []string{"r", "rw", "rwd", "go"} {
		writeFile(target, "old")
		release, err := holder(dir, target, share)
		if err != nil {
			fail("S2.1", "hold with %s: %v", share, err)
			continue
		}
		next := filepath.Join(dir, "rendered.env.new")
		writeFile(next, "new")
		err = moveReplace(next, target)
		raw, _ := os.ReadFile(target)
		info("S2.1", "MoveFileEx(REPLACE_EXISTING) over a file held open, share %-3s: %s; the path now holds %q", share, errno(err), raw)
		if share == "rw" {
			check(err != nil, "S2.1", "a holder that does not share delete blocks MoveFileEx, so §9's retry is needed: %s", errno(err))
		}
		perr := err
		if err != nil {
			perr = posixRename(next, target)
			raw, _ = os.ReadFile(target)
			info("S2.1", "POSIX rename by handle (FileRenameInfoEx, REPLACE_IF_EXISTS|POSIX_SEMANTICS), share %-3s: %s; the path now holds %q", share, errno(perr), raw)
		}
		release()
		if share == "rwd" {
			check(perr == nil, "S2.1", "a holder that shares delete does not block a POSIX rename by handle: %s", errno(perr))
		}
		_ = os.Remove(next)
	}
	// Once the holder has let go, a bounded retry gets through.
	writeFile(target, "old")
	release, err := holder(dir, target, "rw")
	if err == nil {
		next := filepath.Join(dir, "rendered.env.retry")
		writeFile(next, "new")
		go func() { time.Sleep(300 * time.Millisecond); release() }()
		tries, err := retry(20, 50*time.Millisecond, func() error { return moveReplace(next, target) })
		check(err == nil, "S2.1", "with the holder letting go after 300ms, a bounded retry (20 x 50ms) replaces it: %d attempts, %s", tries, errno(err))
	}
	// The retry p0#7 proposes: a POSIX rename by handle, repeated only on the
	// sharing violation it returns while a holder does not share delete.
	writeFile(target, "old")
	release, err = holder(dir, target, "rw")
	if err != nil {
		fail("S2.1", "hold with rw: %v", err)
		return
	}
	next := filepath.Join(dir, "rendered.env.posix")
	writeFile(next, "new")
	go func() { time.Sleep(300 * time.Millisecond); release() }()
	tries, err := retryOn(windows.ERROR_SHARING_VIOLATION, 20, 50*time.Millisecond,
		func() error { return posixRename(next, target) })
	raw, _ := os.ReadFile(target)
	if err == nil && tries == 1 {
		unmeasured("S2.1", "the holder did not block the first POSIX rename, so the retry on a sharing violation was not exercised")
		return
	}
	check(err == nil && string(raw) == "new", "S2.1",
		"with the holder letting go after 300ms, a POSIX rename retried only on ERROR_SHARING_VIOLATION (20 x 50ms) replaces it: %d attempts, %s; the path holds %q",
		tries, errno(err), raw)
}

// s2Scanner writes and renames as rendering does, as fast as it can, with
// Defender as the runner has it, and counts what got in the way.
func s2Scanner(dir string) {
	out, err := powershell(`Get-MpComputerStatus | Select-Object AMServiceEnabled,RealTimeProtectionEnabled,OnAccessProtectionEnabled | ConvertTo-Json -Compress`)
	info("S2.2", "Defender on this runner: %s %v", strings.Join(strings.Fields(out), " "), errOrNil(err))
	// The runner ships with real-time protection off. Turn it on, so a real
	// scanner sees every file this spike writes.
	out, err = powershell(`Set-MpPreference -DisableRealtimeMonitoring $false -ErrorAction Stop; Start-Sleep 5; ` +
		`Get-MpComputerStatus | Select-Object RealTimeProtectionEnabled,OnAccessProtectionEnabled | ConvertTo-Json -Compress`)
	info("S2.2", "after turning real-time protection on: %s %v", strings.Join(strings.Fields(out), " "), errOrNil(err))
	self, _ := os.Executable()
	body, _ := os.ReadFile(self)
	counts := map[string]int{}
	attempts := 0
	const n = 200
	for _, ext := range []string{".env", ".exe"} {
		target := filepath.Join(dir, "scanned"+ext)
		for i := 0; i < n; i++ {
			tmp := filepath.Join(dir, fmt.Sprintf("scan-%d%s", i, ext))
			content := []byte(fmt.Sprintf("KEY=%d\n", i))
			if ext == ".exe" {
				content = append(body, byte(i))
			}
			if err := os.WriteFile(tmp, content, 0o644); err != nil {
				counts[ext+" write "+errno(err)]++
				continue
			}
			attempts++
			if err := moveReplace(tmp, target); err != nil {
				counts[ext+" rename "+errno(err)]++
				tries, rerr := retry(20, 50*time.Millisecond, func() error { return moveReplace(tmp, target) })
				counts[fmt.Sprintf("%s retried, %d attempts, %s", ext, tries, errno(rerr))]++
			} else {
				counts[ext+" ok"]++
			}
		}
	}
	for k, v := range counts {
		info("S2.2", "%d of %d: %s", v, n, k)
	}
	blocked := 0
	for k, v := range counts {
		if strings.Contains(k, "rename errno") {
			blocked += v
		}
	}
	if attempts < 2*n {
		unmeasured("S2.2", "%d of %d writes failed, so only %d renames ran: the sample is short of the %d planned",
			2*n-attempts, 2*n, attempts, 2*n)
	}
	rtp, _ := powershell(`(Get-MpComputerStatus).RealTimeProtectionEnabled`)
	switch {
	case blocked == 0 && strings.EqualFold(strings.TrimSpace(rtp), "True"):
		info("S2.2", "with Defender's real-time protection on, no rename of a just-written file was blocked in %d renames", attempts)
	case blocked == 0:
		unmeasured("S2.2", "real-time protection stayed off, so whether a real scanner blocks a rename stays unmeasured; S2.1 measures a holder that does")
	default:
		pass("S2.2", "a scanner held a just-written file %d times; see the retried lines for whether the retry got through", blocked)
	}
}

func errOrNil(err error) string {
	if err == nil {
		return ""
	}
	return "(" + err.Error() + ")"
}

// s2Current replaces a `current` directory symlink, decision 13's question.
func s2Current(dir string) {
	root := filepath.Join(dir, "current-test")
	for _, v := range []string{"1", "2", "3"} {
		d := filepath.Join(root, "releases", v)
		_ = os.MkdirAll(d, 0o755)
		writeFile(filepath.Join(d, "VERSION"), v)
	}
	current := filepath.Join(root, "current")
	read := func() string {
		raw, err := os.ReadFile(filepath.Join(current, "VERSION"))
		if err != nil {
			return "unreadable: " + errno(err)
		}
		return string(raw)
	}
	err := os.Symlink(`releases\1`, current)
	check(err == nil, "S2.3", "an elevated process makes `current` a relative directory symlink: %v; it reads release %s", err, read())

	// As the POSIX code does it: a new link beside, renamed over.
	err = os.Symlink(`releases\2`, current+".new")
	info("S2.3", "making current.new: %v", err)
	err = moveReplace(current+".new", current)
	info("S2.3", "MoveFileEx(REPLACE_EXISTING) of a directory symlink over `current`: %s; current reads %s", errno(err), read())
	movefileOK := err == nil && read() == "2"

	// POSIX semantics by handle: FileRenameInfoEx with REPLACE_IF_EXISTS.
	_ = os.Remove(current + ".new")
	if err := os.Symlink(`releases\3`, current+".new"); err != nil {
		info("S2.3", "making current.new again: %v", err)
	}
	err = posixRename(current+".new", current)
	info("S2.3", "SetFileInformationByHandle(FileRenameInfoEx, REPLACE_IF_EXISTS|POSIX_SEMANTICS) over `current`: %s; current reads %s", errno(err), read())
	posixOK := err == nil && read() == "3"

	// With a file open through the link, as a running service has.
	f, ferr := os.Open(filepath.Join(current, "VERSION"))
	_ = os.Remove(current + ".new")
	_ = os.Symlink(`releases\1`, current+".new")
	if posixOK {
		err = posixRename(current+".new", current)
	} else {
		err = moveReplace(current+".new", current)
	}
	info("S2.3", "replacing `current` while a file under it is open (%v): %s; current reads %s", ferr, errno(err), read())
	if ferr == nil {
		f.Close()
	}
	check(movefileOK || posixOK, "S2.3", "a directory symlink `current` can be replaced by one rename: MoveFileEx %v, POSIX rename %v", movefileOK, posixOK)

	// Remove then create: the fallback with a window where `current` is gone.
	_ = os.Remove(current + ".new")
	rmErr := os.Remove(current)
	mkErr := os.Symlink(`releases\2`, current)
	info("S2.3", "remove then create `current`: remove %v, create %v; reads %s", rmErr, mkErr, read())

	// The junction decision 13 falls back to.
	junction := filepath.Join(root, "jcurrent")
	out, err := run("cmd.exe", "/c", "mklink", "/J", junction, filepath.Join(root, "releases", "1"))
	info("S2.3", "mklink /J: %v %s", err, out)
	out, err = run("cmd.exe", "/c", "mklink", "/J", junction+".new", filepath.Join(root, "releases", "2"))
	info("S2.3", "mklink /J new: %v %s", err, out)
	err = moveReplace(junction+".new", junction)
	info("S2.3", "MoveFileEx(REPLACE_EXISTING) of a junction over a junction: %s", errno(err))
	err = posixRename(junction+".new", junction)
	raw, _ := os.ReadFile(filepath.Join(junction, "VERSION"))
	info("S2.3", "POSIX rename of a junction over a junction: %s; reads %q", errno(err), raw)
}

// fileRenameInfo is FILE_RENAME_INFO with the Ex flags.
type fileRenameInfo struct {
	Flags          uint32
	RootDirectory  windows.Handle
	FileNameLength uint32
	FileName       [1]uint16
}

// posixRename renames from to the full path to, replacing what is there,
// with POSIX semantics, by handle. from is opened as the link itself, never
// followed. A bare name would be resolved against the working directory.
func posixRename(from, to string) error {
	h, err := windows.CreateFile(utf16(from), windows.DELETE|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer windows.CloseHandle(h)
	name, _ := windows.UTF16FromString(to)
	nameBytes := (len(name) - 1) * 2
	size := int(unsafe.Offsetof(fileRenameInfo{}.FileName)) + nameBytes + 2
	buf := make([]byte, size)
	info := (*fileRenameInfo)(unsafe.Pointer(&buf[0]))
	info.Flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	info.FileNameLength = uint32(nameBytes)
	copy(unsafe.Slice(&info.FileName[0], len(name)), name)
	return windows.SetFileInformationByHandle(h, windows.FileRenameInfoEx, &buf[0], uint32(size))
}

// s2LongPath stages and places a release deeper than MAX_PATH.
func s2LongPath(dir string) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\FileSystem`, registry.QUERY_VALUE)
	if err == nil {
		v, _, verr := k.GetIntegerValue("LongPathsEnabled")
		info("S2.4", "LongPathsEnabled on this runner: %d %v", v, errOrNil(verr))
		k.Close()
	}
	staging := filepath.Join(dir, "long", "staging")
	deep := staging
	for len(deep) < 300 {
		deep = filepath.Join(deep, "a-directory-name-of-forty-characters-xx")
	}
	file := filepath.Join(deep, "config.yaml")
	err = os.MkdirAll(deep, 0o755)
	if err == nil {
		err = os.WriteFile(file, []byte("deep: true\n"), 0o644)
	}
	check(err == nil, "S2.4", "Go creates and writes a release file %d characters deep: %v", len(file), err)
	placed := filepath.Join(dir, "long", "releases-1.2.0")
	err = os.Rename(staging, placed)
	check(err == nil, "S2.4", "Go renames the staged release into place: %v", err)
	placedFile := strings.Replace(file, staging, placed, 1)
	raw, err := os.ReadFile(placedFile)
	check(err == nil && string(raw) == "deep: true\n", "S2.4", "and reads it back at %d characters: %v", len(placedFile), err)

	out, err := run("cmd.exe", "/c", "type", placedFile)
	info("S2.4", "cmd.exe `type` of that path: %v %s", err, firstLine(out))
	out, err = powershell(`Get-Content -LiteralPath '` + placedFile + `'`)
	info("S2.4", "Windows PowerShell Get-Content of it: %v %s", err, firstLine(out))
	self, _ := os.Executable()
	deepExe := filepath.Join(filepath.Dir(placedFile), "service.exe")
	if err := copyFile(self, deepExe, nil); err == nil {
		out, err := exec.Command(deepExe, "hash").CombinedOutput()
		info("S2.4", "starting an executable %d characters deep: %v %s", len(deepExe), err, firstLine(string(out)))
	}

	// A stock Windows has LongPathsEnabled 0. A process reads it when it
	// starts, so turn it off and ask new processes.
	k, err = registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\FileSystem`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		unmeasured("S2.4", "with LongPathsEnabled 0: cannot open the key: %v", err)
		return
	}
	defer k.Close()
	if err := k.SetDWordValue("LongPathsEnabled", 0); err != nil {
		unmeasured("S2.4", "with LongPathsEnabled 0: cannot set it: %v", err)
		return
	}
	defer func() { _ = k.SetDWordValue("LongPathsEnabled", 1) }()
	out, err = run(self, "longpath", placedFile)
	check(err == nil && strings.Contains(out, "go=ok"), "S2.4", "with LongPathsEnabled 0, a new Go process still creates, renames and reads %d characters deep: %v %s", len(placedFile), err, strings.Join(strings.Fields(out), " "))
	out, err = run("cmd.exe", "/c", "type", placedFile)
	info("S2.4", "with LongPathsEnabled 0, cmd.exe `type`: %v %s", err, firstLine(out))
	out, err = powershell(`Get-Content -LiteralPath '` + placedFile + `'`)
	info("S2.4", "with LongPathsEnabled 0, Windows PowerShell Get-Content: %v %s", err, firstLine(out))
	o, err := exec.Command(deepExe, "hash").CombinedOutput()
	info("S2.4", "with LongPathsEnabled 0, starting the executable %d characters deep: %v %s", len(deepExe), err, firstLine(string(o)))
}

// longpathRole is S2.4 asked of a process started with LongPathsEnabled 0.
func longpathRole(file string) {
	raw, err := os.ReadFile(file)
	if err != nil || string(raw) != "deep: true\n" {
		fmt.Printf("go=read %v\n", err)
		return
	}
	dir := filepath.Join(filepath.Dir(file), "made-while-off")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Printf("go=mkdir %v\n", err)
		return
	}
	if err := os.WriteFile(filepath.Join(dir, "a"), raw, 0o644); err != nil {
		fmt.Printf("go=write %v\n", err)
		return
	}
	if err := os.Rename(filepath.Join(dir, "a"), filepath.Join(dir, "b")); err != nil {
		fmt.Printf("go=rename %v\n", err)
		return
	}
	fmt.Println("go=ok")
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// s2ReleaseRename renames a release directory aside while a running process
// holds a file in it, decision 27's first rename.
func s2ReleaseRename(dir string) {
	self, _ := os.Executable()
	try := func(label string, hold func(rel string) (func(), error)) {
		rel := filepath.Join(dir, "rel-"+label)
		_ = os.MkdirAll(filepath.Join(rel, "bin"), 0o755)
		writeFile(filepath.Join(rel, "data.db"), "data")
		_ = copyFile(self, filepath.Join(rel, "bin", "service.exe"), nil)
		release, err := hold(rel)
		if err != nil {
			fail("S2.5", "%s: setup: %v", label, err)
			return
		}
		aside := rel + ".aside"
		err = moveNoReplace(rel, aside)
		_, stillThere := os.Stat(filepath.Join(rel, "data.db"))
		_, moved := os.Stat(aside)
		info("S2.5", "renaming a release aside, %s: %s; still in place %v, aside exists %v", label, errno(err), stillThere == nil, moved == nil)
		switch {
		case label == "nothing open":
			check(err == nil, "S2.5", "%s: it renames: %s", label, errno(err))
		case err != nil:
			check(stillThere == nil && moved != nil, "S2.5", "%s: the first rename fails and nothing has moved, so the repair can be refused naming the services: %s", label, errno(err))
		default:
			info("S2.5", "%s: the rename went through while it ran, so the rename alone does not find a running service (decision 27); it runs on from the aside name", label)
		}
		release()
		if err != nil {
			tries, rerr := retry(20, 100*time.Millisecond, func() error { return moveNoReplace(rel, aside) })
			info("S2.5", "%s: once the holder stops, the rename goes through: %d attempts, %s", label, tries, errno(rerr))
		}
	}
	try("nothing open", func(string) (func(), error) { return func() {}, nil })
	try("a running service.exe", func(rel string) (func(), error) {
		pidFile := filepath.Join(filepath.Dir(rel), "svc.pid")
		_ = os.Remove(pidFile)
		cmd := exec.Command(filepath.Join(rel, "bin", "service.exe"), "sleep", "120", pidFile)
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		if err := waitFor(pidFile, 20*time.Second); err != nil {
			return nil, err
		}
		return func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }, nil
	})
	try("data.db open, share rw", func(rel string) (func(), error) {
		return holder(filepath.Dir(rel), filepath.Join(rel, "data.db"), "rw")
	})
	try("data.db open, share rwd", func(rel string) (func(), error) {
		return holder(filepath.Dir(rel), filepath.Join(rel, "data.db"), "rwd")
	})
}
