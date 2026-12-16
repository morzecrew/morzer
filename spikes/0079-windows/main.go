//go:build windows

// Command probe measures RFC 0079's §10 assumptions, S1 to S5, on a Windows
// host. Between a `#` header and a `#` summary, each line it prints starts PASS,
// FAIL, INFO or UNMEASURED and names the assertion a decision rests on;
// README.md says which. It exits 1 when any assertion failed.
//
// It changes the machine it runs on (a local user, a service, scheduled tasks,
// directories under C:\ and C:\ProgramData), so run it on a throwaway runner.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

var failures int

func report(verdict, id, format string, args ...any) {
	fmt.Printf("%-10s %-6s %s\n", verdict, id, fmt.Sprintf(format, args...))
}

func pass(id, format string, args ...any) { report("PASS", id, format, args...) }
func info(id, format string, args ...any) { report("INFO", id, format, args...) }
func unmeasured(id, format string, args ...any) {
	report("UNMEASURED", id, format, args...)
}
func fail(id, format string, args ...any) {
	failures++
	report("FAIL", id, format, args...)
}

// check reports PASS when ok, FAIL otherwise, with the same detail.
func check(ok bool, id, format string, args ...any) {
	if ok {
		pass(id, format, args...)
	} else {
		fail(id, format, args...)
	}
}

// errno names a Windows error, so the output says which refusal it was.
func errno(err error) string {
	if err == nil {
		return "ok"
	}
	var e windows.Errno
	if errors.As(err, &e) {
		return fmt.Sprintf("errno %d (%s)", uint32(e), e.Error())
	}
	return err.Error()
}

func isErrno(err error, want windows.Errno) bool {
	var e windows.Errno
	return errors.As(err, &e) && e == want
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: probe s1|s2|s3|s4|s5 <workdir>")
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	if helper(os.Args[1], os.Args[2:]) {
		return
	}
	if len(os.Args) < 3 {
		usage()
	}
	base := os.Args[2]
	if err := os.MkdirAll(base, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("# %s on %s, as %s, at %s\n", os.Args[1], osCaption(), tokenUser(), time.Now().UTC().Format(time.RFC3339))
	switch os.Args[1] {
	case "s1":
		s1(base)
	case "s2":
		s2(base)
	case "s3":
		s3(base)
	case "s4":
		s4()
	case "s5":
		s5(base)
	default:
		usage()
	}
	fmt.Printf("# %s: %d FAIL\n", os.Args[1], failures)
	if failures > 0 {
		os.Exit(1)
	}
}

// helper runs the small roles the spikes start as other processes. It
// reports whether args named one.
func helper(role string, args []string) bool {
	switch role {
	case "hash":
		self, _ := os.Executable()
		fmt.Println(fileHash(self))
	case "sleep": // sleep <seconds> <pidfile>
		writeFile(args[1], fmt.Sprint(os.Getpid()))
		time.Sleep(time.Duration(atoi(args[0])) * time.Second)
	case "hold": // hold <path> <share> <readyfile> <releasefile>
		holdRole(args[0], args[1], args[2], args[3])
	case "sops":
		fmt.Println("sops-probe")
	case "longpath": // longpath <file>
		longpathRole(args[0])
	case "lookpath": // lookpath <outfile>
		lookpathRole(args[0])
	case "breakparent": // breakparent <outfile>
		breakParentRole(args[0])
	case "breakchild": // breakchild <outfile>
		breakChildRole(args[0])
	case "job": // job <name> <seconds> <outdir>
		jobRole(args[0], atoi(args[1]), args[2])
	case "svc": // svc <name> <secretsdir> <outfile>
		svcRole(args[0], args[1], args[2])
	default:
		return false
	}
	return true
}

func atoi(s string) int {
	var n int
	fmt.Sscan(s, &n)
	return n
}

func writeFile(path, s string) {
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
}

func fileHash(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return "unreadable: " + err.Error()
	}
	defer f.Close()
	h := sha256.New()
	_, _ = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// copyFile copies src to dst and appends extra, which leaves a PE file
// runnable (an overlay) while giving it a hash of its own.
func copyFile(src, dst string, extra []byte) error {
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, append(raw, extra...), 0o755)
}

func run(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// powershell runs Windows PowerShell 5.1 without the PSModulePath a
// PowerShell 7 parent leaves, which stops 5.1 loading its own modules (S4).
func powershell(script string) (string, error) {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "PSMODULEPATH=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func osCaption() string {
	out, err := powershell("(Get-CimInstance Win32_OperatingSystem).Caption + ' ' + (Get-CimInstance Win32_OperatingSystem).Version")
	if err != nil {
		return "unknown OS"
	}
	return out
}

func tokenUser() string {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "unknown"
	}
	return u.User.Sid.String()
}

// moveNoReplace is MoveFileEx with no flags: it fails if to exists.
func moveNoReplace(from, to string) error {
	return windows.MoveFileEx(utf16(from), utf16(to), 0)
}

func moveReplace(from, to string) error {
	return windows.MoveFileEx(utf16(from), utf16(to), windows.MOVEFILE_REPLACE_EXISTING)
}

func utf16(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		panic(err)
	}
	return p
}

// openShared opens path for reading with the share mode named: r, rw, rwd.
func openShared(path, share string) (windows.Handle, error) {
	var mode uint32
	if strings.Contains(share, "r") {
		mode |= windows.FILE_SHARE_READ
	}
	if strings.Contains(share, "w") {
		mode |= windows.FILE_SHARE_WRITE
	}
	if strings.Contains(share, "d") {
		mode |= windows.FILE_SHARE_DELETE
	}
	return windows.CreateFile(utf16(path), windows.GENERIC_READ, mode, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
}

// holdRole keeps path open in another process until releasefile appears, as
// a service or a scanner would. "go" holds it as Go's os.Open does.
func holdRole(path, share, ready, release string) {
	var closeFn func()
	if share == "go" {
		f, err := os.Open(path)
		if err != nil {
			writeFile(ready, "open failed: "+err.Error())
			return
		}
		closeFn = func() { f.Close() }
	} else {
		h, err := openShared(path, share)
		if err != nil {
			writeFile(ready, "open failed: "+errno(err))
			return
		}
		closeFn = func() { windows.CloseHandle(h) }
	}
	writeFile(ready, "held")
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(release); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	closeFn()
}

// holder starts holdRole in another process and returns once the handle is
// open, with the function that lets go of it.
func holder(dir, path, share string) (func(), error) {
	self, _ := os.Executable()
	tag := fmt.Sprintf("%d", time.Now().UnixNano())
	ready := filepath.Join(dir, "ready-"+tag)
	release := filepath.Join(dir, "release-"+tag)
	cmd := exec.Command(self, "hold", path, share, ready, release)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	if err := waitFor(ready, 20*time.Second); err != nil {
		_ = cmd.Process.Kill()
		return nil, err
	}
	if raw, _ := os.ReadFile(ready); string(raw) != "held" {
		_ = cmd.Wait()
		return nil, errors.New(string(raw))
	}
	return func() {
		writeFile(release, "go")
		_ = cmd.Wait()
	}, nil
}

func waitFor(path string, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if st, err := os.Stat(path); err == nil && st.Size() > 0 {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("%s did not appear within %s", path, limit)
}

// retry runs op until it succeeds, up to tries times, sleeping between, and
// says how many attempts it took: §9's bounded retry on a sharing violation.
func retry(tries int, wait time.Duration, op func() error) (int, error) {
	var err error
	for i := 1; i <= tries; i++ {
		if err = op(); err == nil {
			return i, nil
		}
		time.Sleep(wait)
	}
	return tries, err
}

// retryOn is retry that repeats only the one refusal a holder letting go
// clears, as §9's retry is proposed to; any other error ends it.
func retryOn(want windows.Errno, tries int, wait time.Duration, op func() error) (int, error) {
	var err error
	for i := 1; i <= tries; i++ {
		if err = op(); err == nil || !isErrno(err, want) {
			return i, err
		}
		time.Sleep(wait)
	}
	return tries, err
}

// processAlive reports whether pid is still running.
func processAlive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return !isErrno(err, windows.ERROR_INVALID_PARAMETER)
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return true
	}
	return code == 259 // STILL_ACTIVE
}

func waitExit(pid int, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}
