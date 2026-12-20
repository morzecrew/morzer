// Package installps1 drives `install.ps1` the way an operator does: from a
// PowerShell, against a fixture release served over TLS from this process.
//
// What the script would touch on the machine is moved, in the copy each test
// runs: the release API and downloads to the fixture server, %ProgramData%\morzer
// and Program Files to a folder of the test's own in ProgramData, which only
// SYSTEM and Administrators can change, as the folders above Program Files
// are, and the machine's PATH to a key under the current user's hive. The binary in the archive is this test binary, which answers
// `version` as a manager does when MORZER_FAKE_MANAGER names a version.
package installps1

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestMain(m *testing.M) {
	if v := os.Getenv("MORZER_FAKE_MANAGER"); v != "" && len(os.Args) > 1 {
		switch os.Args[1] {
		case "version":
			fmt.Printf("morzer %s\n", v)
			os.Exit(0)
		case "linger":
			time.Sleep(time.Minute)
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

// release is one published release: its files, and the requests made of it.
type release struct {
	version string
	files   map[string][]byte
	srv     *httptest.Server

	mu       sync.Mutex
	hits     []string
	redirect map[string]string // a file's name, or the API's path, to the URL it is redirected to
}

// redirectTo sends requests for name, a file's or the API's path, to url
// instead of serving it.
func (r *release) redirectTo(name, url string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.redirect == nil {
		r.redirect = map[string]string{}
	}
	r.redirect[name] = url
}

func (r *release) archive() string { return "morzer_" + r.version + "_windows_amd64.zip" }

// requests is every path asked for, in order.
func (r *release) requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.hits...)
}

// newRelease publishes version: a zip holding this test binary as morzer.exe,
// SHA256SUMS with its line and one for an architecture nothing runs, and a
// signature over it. mutate changes the files before they are served.
func newRelease(t *testing.T, version string, mutate func(files map[string][]byte)) *release {
	t.Helper()
	r := &release{version: version, files: map[string][]byte{}}

	self, err := os.Executable()
	require.NoError(t, err)
	bin, err := os.ReadFile(self) //nolint:gosec // this test binary
	require.NoError(t, err)
	var buf strings.Builder
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("morzer.exe")
	require.NoError(t, err)
	_, err = w.Write(bin)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	r.files[r.archive()] = []byte(buf.String())

	sum := sha256.Sum256(r.files[r.archive()])
	r.files["SHA256SUMS"] = []byte(hex.EncodeToString(sum[:]) + "  " + r.archive() + "\n" +
		strings.Repeat("0", 64) + "  morzer_" + version + "_windows_nonesuch.zip\n")
	r.files["SHA256SUMS.minisig"] = []byte("untrusted comment: a signature the stub minisign reads\n")
	if mutate != nil {
		mutate(r.files)
	}

	prefix := "/morzecrew/morzer/releases/download/v" + version + "/"
	r.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.hits = append(r.hits, req.URL.Path)
		to := r.redirect[strings.TrimPrefix(req.URL.Path, prefix)]
		r.mu.Unlock()
		if to != "" {
			http.Redirect(w, req, to, http.StatusFound)
			return
		}
		// The release API answers below releases/ whatever the name, so a
		// redirect can bring its lookup back to it.
		if strings.HasPrefix(req.URL.Path, "/repos/morzecrew/morzer/releases/") {
			_, _ = fmt.Fprintf(w, `{"tag_name":"v%s"}`, version)
			return
		}
		body, ok := r.files[strings.TrimPrefix(req.URL.Path, prefix)]
		if !ok || !strings.HasPrefix(req.URL.Path, prefix) {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

// machine is what the copy of the script installs into instead of the
// machine's own: a tree root, an install folder, and a PATH key.
type machine struct {
	base, root, dir string
	pathKey         string // under HKEY_CURRENT_USER
}

// machines numbers each test's folder in ProgramData.
var machines atomic.Int64

func newMachine(t *testing.T) *machine {
	t.Helper()
	// A temporary folder sits in the user's profile, which the user owns:
	// install.ps1 refuses a folder there, as it should.
	base := filepath.Join(os.Getenv("ProgramData"), fmt.Sprintf("morzer-installps1-%d-%d", os.Getpid(), machines.Add(1)))
	mkdirSDDL(t, base, "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	m := &machine{
		base:    base,
		root:    filepath.Join(base, "ProgramData", "morzer"),
		dir:     filepath.Join(base, "Program Files", "morzer"),
		pathKey: `Software\MorzerInstallTest\` + strings.ReplaceAll(t.Name(), "/", "_") + `\Environment`,
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(m.root), 0o700))
	// As Program Files is: only SYSTEM and Administrators write it, and what
	// is made in it inherits that.
	mkdirSDDL(t, filepath.Dir(m.dir), "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)")
	t.Cleanup(func() {
		// The test's key, then its parents while they are empty.
		for key := m.pathKey; key != `Software`; key = filepath.Dir(key) {
			_ = registry.DeleteKey(registry.CURRENT_USER, key)
		}
	})
	return m
}

func (m *machine) target() string { return filepath.Join(m.dir, "morzer.exe") }

// mkdirSDDL makes the folder path with the owner and access list sddl names,
// in the one call, as a folder an administrator prepared would be.
func mkdirSDDL(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	require.NoError(t, err)
	p, err := windows.UTF16PtrFromString(path)
	require.NoError(t, err)
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	require.NoError(t, windows.CreateDirectory(p, &sa), path)
}

// writeSDDL creates an empty file at path with the security descriptor sddl.
func writeSDDL(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	require.NoError(t, err)
	p, err := windows.UTF16PtrFromString(path)
	require.NoError(t, err)
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, &sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err, path)
	require.NoError(t, windows.CloseHandle(h))
}

// userSID is the SID of the account the tests run as, an administrator who is
// neither SYSTEM nor the Administrators group.
func userSID(t *testing.T) string {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	require.NoError(t, err)
	return user.User.Sid.String()
}

// script is install.ps1 with what it touches moved to m and r, and the
// fixture server's certificate trusted. Each line it moves must be there
// exactly once, so a script that renamed one fails here rather than
// installing onto this machine.
func script(t *testing.T, r *release, m *machine) string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "install.ps1"))
	require.NoError(t, err)
	// A Windows checkout may hold the script with CRLF line endings, which
	// PowerShell reads alike.
	s := strings.ReplaceAll(string(src), "\r\n", "\n")
	for old, new := range map[string]string{
		`$Api = "https://api.github.com/repos/$Repo"`:                                        `$Api = "` + r.srv.URL + `/repos/$Repo"`,
		`$Download = "https://github.com/$Repo/releases/download"`:                           `$Download = "` + r.srv.URL + `/$Repo/releases/download"`,
		`$Root = Join-Path ([Environment]::GetFolderPath('CommonApplicationData')) 'morzer'`: `$Root = '` + m.root + `'`,
		`$PathHive = [Microsoft.Win32.Registry]::LocalMachine`:                               `$PathHive = [Microsoft.Win32.Registry]::CurrentUser`,
		`$PathKey = 'SYSTEM\CurrentControlSet\Control\Session Manager\Environment'`:          `$PathKey = '` + m.pathKey + `'`,
		// Windows PowerShell checks a certificate on a thread with no
		// runspace, where a script block cannot run, so the callback that
		// trusts the fixture's is compiled.
		"Set-StrictMode -Version 3.0\n": "Set-StrictMode -Version 3.0\n" +
			"if ($PSVersionTable.PSEdition -eq 'Core') {\n" +
			"    $PSDefaultParameterValues['Invoke-WebRequest:SkipCertificateCheck'] = $true\n" +
			"    $PSDefaultParameterValues['Invoke-RestMethod:SkipCertificateCheck'] = $true\n" +
			"} else {\n" +
			"    Add-Type 'public static class TrustFixture { public static void Enable() { " +
			"System.Net.ServicePointManager.ServerCertificateValidationCallback = (s, c, ch, e) => true; } }'\n" +
			"    [TrustFixture]::Enable()\n" +
			"}\n",
	} {
		require.Equal(t, 1, strings.Count(s, old), "install.ps1 no longer has %q", old)
		s = strings.Replace(s, old, new, 1)
	}
	path := filepath.Join(t.TempDir(), "install.ps1")
	require.NoError(t, os.WriteFile(path, []byte(s), 0o600))
	return path
}

// result is one run of the script.
type result struct {
	stdout, stderr string
	code           int
}

func (r result) all() string { return r.stdout + r.stderr }

// shells are the PowerShells on this machine: Windows PowerShell, which every
// Windows has, and PowerShell 7 where it is installed.
func shells(t *testing.T) []string {
	t.Helper()
	out := []string{"powershell"}
	if _, err := exec.LookPath("pwsh"); err == nil {
		out = append(out, "pwsh")
	}
	return out
}

// run runs the script in shell with args, PATH holding extra first, and the
// fake manager answering as version.
func run(t *testing.T, shell, path, version string, extra []string, args ...string) result {
	t.Helper()
	return runIn(t, "", shell, path, version, extra, args...)
}

// runIn is run from the folder cwd.
func runIn(t *testing.T, cwd, shell, path, version string, extra []string, args ...string) result {
	t.Helper()
	return execute(t, command(cwd, shell, path, version, extra, args...))
}

// command is the run of the script that run makes, not yet started.
func command(cwd, shell, path, version string, extra []string, args ...string) *exec.Cmd {
	argv := append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", path}, args...)
	cmd := exec.Command(shell, argv...) //nolint:gosec // the test's own copy of install.ps1
	cmd.Dir = cwd
	env := []string{}
	for _, kv := range os.Environ() {
		upper := strings.ToUpper(kv)
		// A PowerShell 7 that runs these tests leaves its own module path,
		// with which Windows PowerShell cannot load Get-Acl (spike S4); an
		// operator runs the script in the PowerShell they opened.
		if strings.HasPrefix(upper, "PATH=") || strings.HasPrefix(kv, "MORZER_") ||
			shell == "powershell" && strings.HasPrefix(upper, "PSMODULEPATH=") {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, "MORZER_FAKE_MANAGER="+version,
		"PATH="+strings.Join(append(extra, os.Getenv("PATH")), string(os.PathListSeparator)))
	return cmd
}

// execute runs cmd and says what it printed and how it exited.
func execute(t *testing.T, cmd *exec.Cmd) result {
	t.Helper()
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if exit, ok := err.(*exec.ExitError); ok {
		code = exit.ExitCode()
	} else {
		require.NoError(t, err)
	}
	return result{stdout.String(), stderr.String(), code}
}

// basicUser is this account's token as runas /trustlevel:0x20000 makes it,
// with Administrators deny-only, as a PowerShell opened without Run as
// administrator holds it.
func basicUser(t *testing.T) syscall.Token {
	t.Helper()
	const scopeUser, normalUser, open = 2, 0x20000, 1 // winsafer.h
	safer := windows.NewLazySystemDLL("advapi32.dll")
	var level uintptr
	if ok, _, err := safer.NewProc("SaferCreateLevel").Call(scopeUser, normalUser, open, uintptr(unsafe.Pointer(&level)), 0); ok == 0 {
		t.Fatalf("SaferCreateLevel: %v", err)
	}
	defer func() { _, _, _ = safer.NewProc("SaferCloseLevel").Call(level) }()
	var token windows.Token
	if ok, _, err := safer.NewProc("SaferComputeTokenFromLevel").Call(level, 0, uintptr(unsafe.Pointer(&token)), 0, 0); ok == 0 {
		t.Fatalf("SaferComputeTokenFromLevel: %v", err)
	}
	t.Cleanup(func() { _ = token.Close() })
	return syscall.Token(token)
}

// minisignThat is a folder holding a minisign that verifies, or refuses.
func minisignThat(t *testing.T, verifies bool) string {
	t.Helper()
	dir := t.TempDir()
	code := "1"
	if verifies {
		code = "0"
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "minisign.cmd"), []byte("@exit /b "+code+"\r\n"), 0o600))
	return dir
}

// reports is what the binary at path says its version is.
func reports(t *testing.T, path, version string) string {
	t.Helper()
	cmd := exec.Command(path, "version") //nolint:gosec // the binary the script installed
	cmd.Env = append(os.Environ(), "MORZER_FAKE_MANAGER="+version)
	out, err := cmd.Output()
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}
