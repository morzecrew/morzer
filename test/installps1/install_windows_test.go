package installps1

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/lock"
)

const version = "1.4.0"

// An install makes the machine's tree protected before anything else, lands
// the binary, and says where (RFC 0079 decisions 2 and 9).
func TestInstallPs1InstallsAndProtectsTheTree(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell, func(t *testing.T) {
			r, m := newRelease(t, version, nil), newMachine(t)
			res := run(t, shell, script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir, "-NoModifyPath")
			require.Equal(t, 0, res.code, res.all())

			assert.Equal(t, "morzer "+version, reports(t, m.target(), version))
			assert.Contains(t, res.stdout, "morzer "+version+" installed")
			assert.Contains(t, res.stdout, m.target())
			require.DirExists(t, m.root)
			assert.NoError(t, atomicfs.CheckProtectedTree(m.root), "the tree the script made is not the one morzer accepts")
			assert.Contains(t, res.stderr, "minisign is not installed")
			assert.NoFileExists(t, m.target()+".old")
			// What the folder gives the binary is what morzer accepts a
			// task running.
			who, err := atomicfs.ReplaceableByOthers(m.target(), 0)
			require.NoError(t, err)
			assert.Empty(t, who, "morzer would refuse the binary the script installed")
		})
	}
}

// A tree that already exists and that someone else can write is refused,
// never adopted, and before anything is downloaded (decision 2).
func TestInstallPs1RefusesATreeAnotherCanWrite(t *testing.T) {
	const protected = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	for name, c := range map[string]struct {
		make func(t *testing.T, m *machine)
		says string
	}{
		// Made as any folder is, so it inherits its permissions.
		"inherited":       {func(t *testing.T, m *machine) { require.NoError(t, os.Mkdir(m.root, 0o700)) }, "inherits its permissions"},
		"owned by a user": {func(t *testing.T, m *machine) { mkdirSDDL(t, m.root, "O:"+userSID(t)+protected) }, "is owned by "},
		"Users may write": {func(t *testing.T, m *machine) { mkdirSDDL(t, m.root, "O:BA"+protected+"(A;OICI;0x1301bf;;;BU)") },
			`can be written by BUILTIN\Users`},
		"a junction": {func(t *testing.T, m *machine) {
			elsewhere := filepath.Join(t.TempDir(), "elsewhere")
			mkdirSDDL(t, elsewhere, "O:BA"+protected)
			out, err := exec.Command("cmd", "/c", "mklink", "/J", m.root, elsewhere).CombinedOutput() //nolint:gosec // test folders
			require.NoError(t, err, string(out))
		}, "is a link or junction"},
	} {
		t.Run(name, func(t *testing.T) {
			r, m := newRelease(t, version, nil), newMachine(t)
			c.make(t, m)
			res := run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir, "-NoModifyPath")
			require.Equal(t, 1, res.code, res.all())
			assert.Contains(t, res.stderr, m.root+" ")
			assert.Contains(t, res.stderr, c.says)
			assert.Contains(t, res.stderr, ", so morzer will not use it")
			assert.Empty(t, r.requests(), "the script downloaded before it refused the tree")
			assert.NoFileExists(t, m.target())
		})
	}
}

// The install folder goes on the machine PATH, where morzer looks for
// sops.exe first, so one a user could add a file to is refused (decision 24):
// one that exists before anything is downloaded, one the script makes as soon
// as it is made.
func TestInstallPs1RefusesAnInstallFolderAnotherCanWrite(t *testing.T) {
	t.Run("existing", func(t *testing.T) {
		r, m := newRelease(t, version, nil), newMachine(t)
		mkdirSDDL(t, m.dir, "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1301bf;;;BU)")
		res := run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir, "-NoModifyPath")
		require.Equal(t, 1, res.code, res.all())
		assert.Contains(t, res.stderr, m.dir+` can be written by BUILTIN\Users, and a task running as SYSTEM would run what is put there`)
		assert.Empty(t, r.requests(), "the script downloaded before it refused the folder")
		assert.NoFileExists(t, m.target())
	})
	t.Run("made in a folder users may write", func(t *testing.T) {
		r, m := newRelease(t, version, nil), newMachine(t)
		open := filepath.Join(m.base, "tools")
		mkdirSDDL(t, open, "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1301bf;;;BU)")
		dir := filepath.Join(open, "morzer")
		res := run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", dir, "-NoModifyPath")
		require.Equal(t, 1, res.code, res.all())
		assert.Contains(t, res.stderr, dir+` can be written by BUILTIN\Users`)
		assert.NoFileExists(t, filepath.Join(dir, "morzer.exe"))
	})
	// A rule for what is made in it alone would reach morzer.exe and sops.exe.
	t.Run("what is made in it users may write", func(t *testing.T) {
		r, m := newRelease(t, version, nil), newMachine(t)
		mkdirSDDL(t, m.dir, "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OIIO;0x1301bf;;;BU)")
		res := run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir, "-NoModifyPath")
		require.Equal(t, 1, res.code, res.all())
		assert.Contains(t, res.stderr, m.dir+` can be written by BUILTIN\Users`)
		assert.Empty(t, r.requests(), "the script downloaded before it refused the folder")
	})
	// What it already holds is judged too: morzer looks for sops.exe beside
	// itself.
	t.Run("holding a file users may write", func(t *testing.T) {
		r, m := newRelease(t, version, nil), newMachine(t)
		mkdirSDDL(t, m.dir, "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
		writeSDDL(t, filepath.Join(m.dir, "sops.exe"), "O:BAD:(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x1301bf;;;BU)")
		res := run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir, "-NoModifyPath")
		require.Equal(t, 1, res.code, res.all())
		assert.Contains(t, res.stderr, m.dir+` holds sops.exe, which can be written by BUILTIN\Users`)
		assert.Empty(t, r.requests(), "the script downloaded before it refused the folder")
	})
	// Whoever can delete what a folder above holds can put another folder in
	// its place after the install.
	t.Run("in a folder users may empty", func(t *testing.T) {
		r, m := newRelease(t, version, nil), newMachine(t)
		above := filepath.Join(m.base, "tools")
		mkdirSDDL(t, above, "O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x40;;;BU)")
		dir := filepath.Join(above, "morzer")
		mkdirSDDL(t, dir, "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
		res := run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", dir, "-NoModifyPath")
		require.Equal(t, 1, res.code, res.all())
		assert.Contains(t, res.stderr, dir+" is in "+above+`, which can be replaced by BUILTIN\Users`)
		assert.Empty(t, r.requests(), "the script downloaded before it refused the folder")
	})
	// The machine PATH would read it as two entries, or expand a variable in it.
	t.Run("a separator in its name", func(t *testing.T) {
		r, m := newRelease(t, version, nil), newMachine(t)
		res := run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir+`;C:\Users\Public`)
		require.Equal(t, 1, res.code, res.all())
		assert.Contains(t, res.stderr, "-Dir cannot hold ; or %")
		assert.Empty(t, r.requests(), "the script downloaded before it refused the folder")
	})
}

// A folder named relative to where the script runs goes on the machine PATH
// as the folder it is, which every terminal finds wherever it starts.
func TestInstallPs1ResolvesARelativeFolder(t *testing.T) {
	r, m := newRelease(t, version, nil), newMachine(t)
	res := runIn(t, filepath.Dir(m.dir), "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", filepath.Base(m.dir), "-NoModifyPath")
	require.Equal(t, 0, res.code, res.all())
	assert.Equal(t, "morzer "+version, reports(t, m.target(), version))
	assert.Contains(t, res.stdout, m.target())
}

// What does not verify is refused, and nothing is installed.
func TestInstallPs1RefusesWhatItCannotTrust(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell, func(t *testing.T) {
			cases := map[string]struct {
				mutate func(map[string][]byte)
				path   []string
				args   []string
				says   string
				before bool // refused before anything is downloaded
			}{
				"checksum mismatch": {
					mutate: func(f map[string][]byte) {
						f["SHA256SUMS"] = []byte(strings.Repeat("1", 64) + "  morzer_" + version + "_windows_amd64.zip\n")
					},
					says: "checksum mismatch for morzer_" + version + "_windows_amd64.zip",
				},
				"no line for the archive": {
					mutate: func(f map[string][]byte) { f["SHA256SUMS"] = []byte(strings.Repeat("1", 64) + "  other.zip\n") },
					says:   "SHA256SUMS has no line for",
				},
				"a pinned digest that differs": {
					args: []string{"-Digest", "sha256:" + strings.Repeat("a", 64)},
					says: "-Digest does not match what was downloaded",
				},
				"signature required, no minisign": {
					args: []string{"-RequireSignature"}, says: "-RequireSignature was given and minisign is not on PATH", before: true,
				},
				"a signature that does not verify": {
					path: []string{minisignThat(t, false)}, says: "the signature does not verify against the key this script carries",
				},
				"contradictory flags": {
					args: []string{"-RequireSignature", "-NoVerifySignature"}, says: "contradict each other", before: true,
				},
				"no windows archive in the release": {
					mutate: func(f map[string][]byte) {
						delete(f, "morzer_"+version+"_windows_amd64.zip")
						f["SHA256SUMS"] = []byte(strings.Repeat("1", 64) + "  morzer_" + version + "_linux_amd64.tar.zst\n")
					},
					says: "release " + version + " publishes no windows/amd64 archive",
				},
			}
			for name, c := range cases {
				t.Run(name, func(t *testing.T) {
					r, m := newRelease(t, version, c.mutate), newMachine(t)
					args := append([]string{"-Version", version, "-Dir", m.dir, "-NoModifyPath"}, c.args...)
					res := run(t, shell, script(t, r, m), version, c.path, args...)
					require.Equal(t, 1, res.code, res.all())
					assert.Contains(t, res.stderr, c.says)
					assert.NoFileExists(t, m.target())
					if c.before {
						assert.Empty(t, r.requests(), "the script downloaded before it refused")
					}
				})
			}
		})
	}
}

// A minisign that verifies is what the script says it checked.
func TestInstallPs1ChecksTheSignatureWhenMinisignIsThere(t *testing.T) {
	r, m := newRelease(t, version, nil), newMachine(t)
	res := run(t, "powershell", script(t, r, m), version, []string{minisignThat(t, true)},
		"-Version", version, "-Dir", m.dir, "-NoModifyPath", "-RequireSignature")
	require.Equal(t, 0, res.code, res.all())
	assert.Contains(t, res.stderr, "signature verifies against the key this script carries")
	assert.Contains(t, r.requests(), "/morzecrew/morzer/releases/download/v"+version+"/SHA256SUMS.minisig")
}

// Only a signature the server says is not there counts as unpublished. One
// whose download fails otherwise may be kept from this download on purpose,
// and the install stops before it runs anything.
func TestInstallPs1StopsWhenTheSignatureCannotBeDownloaded(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell, func(t *testing.T) {
			r, m := newRelease(t, version, nil), newMachine(t)
			r.redirectTo("SHA256SUMS.minisig", "http://127.0.0.1:1/SHA256SUMS.minisig")

			res := run(t, shell, script(t, r, m), version, []string{minisignThat(t, true)},
				"-Version", version, "-Dir", m.dir, "-NoModifyPath")
			require.Equal(t, 1, res.code, res.all())
			assert.Contains(t, res.stderr, "cannot download "+r.srv.URL)
			assert.NotContains(t, res.stderr, "no signature published")
			assert.NoFileExists(t, m.target())
		})
	}
}

// A release that publishes no signature installs, and says so.
func TestInstallPs1SaysWhenNoSignatureIsPublished(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell, func(t *testing.T) {
			r := newRelease(t, version, func(f map[string][]byte) { delete(f, "SHA256SUMS.minisig") })
			m := newMachine(t)
			res := run(t, shell, script(t, r, m), version, []string{minisignThat(t, true)},
				"-Version", version, "-Dir", m.dir, "-NoModifyPath")
			require.Equal(t, 0, res.code, res.all())
			assert.Contains(t, res.stderr, "no signature published at")
			assert.FileExists(t, m.target())
		})
	}
}

// The version comes from the release API when nobody names one, and is the
// one the script installs.
func TestInstallPs1ResolvesTheNewestRelease(t *testing.T) {
	r, m := newRelease(t, version, nil), newMachine(t)
	res := run(t, "powershell", script(t, r, m), version, nil, "-Dir", m.dir, "-NoModifyPath")
	require.Equal(t, 0, res.code, res.all())
	assert.Equal(t, "/repos/morzecrew/morzer/releases/latest", r.requests()[0])
	assert.Equal(t, "morzer "+version, reports(t, m.target(), version))
}

// Windows renames a running morzer.exe but never replaces it, so an install
// over one that runs moves it aside and leaves it for morzer's next start
// (decision 8).
func TestInstallPs1ReplacesARunningManager(t *testing.T) {
	m := newMachine(t)
	first := newRelease(t, version, nil)
	res := run(t, "powershell", script(t, first, m), version, nil, "-Version", version, "-Dir", m.dir, "-NoModifyPath")
	require.Equal(t, 0, res.code, res.all())

	running := exec.Command(m.target(), "linger") //nolint:gosec // the binary the script installed
	running.Env = append(os.Environ(), "MORZER_FAKE_MANAGER="+version)
	require.NoError(t, running.Start())
	t.Cleanup(func() { _ = running.Process.Kill(); _ = running.Wait() })

	second := newRelease(t, "1.5.0", nil)
	res = run(t, "powershell", script(t, second, m), "1.5.0", nil, "-Version", "1.5.0", "-Dir", m.dir, "-NoModifyPath")
	require.Equal(t, 0, res.code, res.all())
	assert.Equal(t, "morzer 1.5.0", reports(t, m.target(), "1.5.0"))
	assert.FileExists(t, m.target()+".old", "the running binary was not kept aside")

	// The one aside still runs, so a third install cannot move the second
	// aside, and refuses with it still in place.
	third := newRelease(t, "1.6.0", nil)
	res = run(t, "powershell", script(t, third, m), "1.6.0", nil, "-Version", "1.6.0", "-Dir", m.dir, "-NoModifyPath")
	require.Equal(t, 1, res.code, res.all())
	assert.Contains(t, res.stderr, "cannot remove "+m.target()+".old, which the last update moved aside")
	assert.Equal(t, "morzer 1.5.0", reports(t, m.target(), "1.5.0"))
	staged, err := filepath.Glob(filepath.Join(m.dir, ".morzer.install.*"))
	require.NoError(t, err)
	assert.Empty(t, staged, "the refused install left its copy behind")
}

// A download redirected off https is refused: SHA256SUMS served beside the
// file it describes vouches for nothing once either can come from anywhere.
func TestInstallPs1RefusesARedirectOffHttps(t *testing.T) {
	r, m := newRelease(t, version, nil), newMachine(t)
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(r.files[r.archive()])
	}))
	t.Cleanup(plain.Close)
	r.redirectTo(r.archive(), plain.URL+"/"+r.archive())

	res := run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir, "-NoModifyPath")
	require.Equal(t, 1, res.code, res.all())
	assert.Contains(t, res.stderr, "which is not https")
	assert.NoFileExists(t, m.target())
}

// A release download redirects before it is served, as GitHub's do, so a
// chain that stays on https installs: here one relative Location, then one
// absolute.
func TestInstallPs1FollowsRedirectsThatStayOnHttps(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell, func(t *testing.T) {
			r, m := newRelease(t, version, nil), newMachine(t)
			prefix := "/morzecrew/morzer/releases/download/v" + version + "/"
			r.files["back.zip"] = r.files[r.archive()]
			r.redirectTo(r.archive(), "hop.zip")
			r.redirectTo("hop.zip", r.srv.URL+prefix+"back.zip")

			res := run(t, shell, script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir, "-NoModifyPath")
			require.Equal(t, 0, res.code, res.all())
			assert.Subset(t, r.requests(), []string{prefix + r.archive(), prefix + "hop.zip", prefix + "back.zip"})
			assert.Equal(t, "morzer "+version, reports(t, m.target(), version))
		})
	}
}

// A redirect through http and back to https is refused too: the hop that left
// https is where someone on the path could have sent the download anywhere.
// Windows PowerShell follows such a chain to its end, which is https.
func TestInstallPs1RefusesARedirectThroughHttp(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell, func(t *testing.T) {
			r, m := newRelease(t, version, nil), newMachine(t)
			r.files["back.zip"] = r.files[r.archive()]
			plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				http.Redirect(w, req, r.srv.URL+"/morzecrew/morzer/releases/download/v"+version+"/back.zip", http.StatusFound)
			}))
			t.Cleanup(plain.Close)
			r.redirectTo(r.archive(), plain.URL+"/"+r.archive())

			res := run(t, shell, script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir, "-NoModifyPath")
			require.Equal(t, 1, res.code, res.all())
			assert.Contains(t, res.stderr, "cannot download "+r.srv.URL)
			if shell == "powershell" {
				assert.Contains(t, res.stderr, "was redirected to "+plain.URL+"/"+r.archive()+", which is not https")
			}
			assert.NoFileExists(t, m.target())
		})
	}
}

// The lookup of the newest release is refused through http too: the version
// it names is what every download after it fetches. Windows PowerShell's
// Invoke-RestMethod follows such a chain to its end, which is https.
func TestInstallPs1RefusesALookupRedirectedThroughHttp(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell, func(t *testing.T) {
			r, m := newRelease(t, version, nil), newMachine(t)
			plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				http.Redirect(w, req, r.srv.URL+"/repos/morzecrew/morzer/releases/back", http.StatusFound)
			}))
			t.Cleanup(plain.Close)
			r.redirectTo("/repos/morzecrew/morzer/releases/latest", plain.URL+"/latest")

			res := run(t, shell, script(t, r, m), version, nil, "-Dir", m.dir, "-NoModifyPath")
			require.Equal(t, 1, res.code, res.all())
			assert.Contains(t, res.stderr, "cannot reach the release API")
			if shell == "powershell" {
				assert.Contains(t, res.stderr, "was redirected to "+plain.URL+"/latest, which is not https")
			}
			assert.Equal(t, []string{"/repos/morzecrew/morzer/releases/latest"}, r.requests(), "the script went on past the lookup")
			assert.NoFileExists(t, m.target())
		})
	}
}

// Without an administrator the script refuses before anything is downloaded
// or written: no tree, no folder, no PATH. CI's shell is elevated, so the run
// gets this account's token with Administrators deny-only, which is what
// IsInRole reads as not an administrator.
func TestInstallPs1RefusesWithoutAnAdministrator(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell, func(t *testing.T) {
			r, m := newRelease(t, version, nil), newMachine(t)
			cmd := command("", shell, script(t, r, m), version, nil, "-Dir", m.dir)
			cmd.SysProcAttr = &syscall.SysProcAttr{Token: basicUser(t)}

			res := execute(t, cmd)
			require.Equal(t, 1, res.code, res.all())
			assert.Contains(t, res.stderr, "install.ps1 installs for every user, which needs an administrator")
			assert.Empty(t, r.requests(), "the script downloaded before it refused")
			assert.NoDirExists(t, m.root)
			assert.NoDirExists(t, m.dir)
			_, err := registry.OpenKey(registry.CURRENT_USER, m.pathKey, registry.QUERY_VALUE)
			assert.Error(t, err, "the refused run made the PATH key")
		})
	}
}

// Power lost between the two renames leaves only morzer.exe.old, and no task
// can start a manager to repair it; running the script again does (§6).
func TestInstallPs1RestoresAManagerLostBetweenTheRenames(t *testing.T) {
	m := newMachine(t)
	r := newRelease(t, version, nil)
	res := run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir, "-NoModifyPath")
	require.Equal(t, 0, res.code, res.all())
	require.NoError(t, os.Rename(m.target(), m.target()+".old"))

	res = run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir, "-NoModifyPath")
	require.Equal(t, 0, res.code, res.all())
	assert.Equal(t, "morzer "+version, reports(t, m.target(), version))
	assert.NoFileExists(t, m.target()+".old")
}

// The install folder is added to the machine's PATH once, the PATH written
// back as REG_EXPAND_SZ with what it held unexpanded.
func TestInstallPs1AddsItsFolderToThePathOnce(t *testing.T) {
	m := newMachine(t)
	const before = `%SystemRoot%\system32;C:\Tools`
	writeMachinePath(t, m, before)

	r := newRelease(t, version, nil)
	for range 2 {
		res := run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir)
		require.Equal(t, 0, res.code, res.all())
	}
	assert.Equal(t, before+";"+m.dir, readMachinePath(t, m))
}

// An entry that names the folder only through this session's variables is
// not one a task running as SYSTEM finds it by, so the folder is added as
// itself.
func TestInstallPs1AddsItsFolderWhereOnlyThisSessionFindsIt(t *testing.T) {
	m := newMachine(t)
	t.Setenv("INSTALLPS1_SESSION_DIR", m.dir)
	const before = `%SystemRoot%\system32;%INSTALLPS1_SESSION_DIR%`
	writeMachinePath(t, m, before)

	res := run(t, "powershell", script(t, newRelease(t, version, nil), m), version, nil, "-Version", version, "-Dir", m.dir)
	require.Equal(t, 0, res.code, res.all())
	assert.Equal(t, before+";"+m.dir, readMachinePath(t, m))
}

func writeMachinePath(t *testing.T, m *machine, v string) {
	t.Helper()
	key, _, err := registry.CreateKey(registry.CURRENT_USER, m.pathKey, registry.ALL_ACCESS)
	require.NoError(t, err)
	defer func() { _ = key.Close() }()
	require.NoError(t, key.SetExpandStringValue("Path", v))
}

// readMachinePath is the PATH the script wrote, which must stay REG_EXPAND_SZ
// with what it held unexpanded.
func readMachinePath(t *testing.T, m *machine) string {
	t.Helper()
	key, err := registry.OpenKey(registry.CURRENT_USER, m.pathKey, registry.QUERY_VALUE)
	require.NoError(t, err)
	defer func() { _ = key.Close() }()
	_, kind, err := key.GetValue("Path", nil)
	require.NoError(t, err)
	assert.Equal(t, uint32(registry.EXPAND_SZ), kind)
	raw, _, err := key.GetStringValue("Path")
	require.NoError(t, err)
	return raw
}

// -PrintOnly says what it would do and changes nothing: no tree, no binary,
// no PATH, no download.
func TestInstallPs1PrintOnlyChangesNothing(t *testing.T) {
	r, m := newRelease(t, version, nil), newMachine(t)
	res := run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir, "-PrintOnly")
	require.Equal(t, 0, res.code, res.all())
	for _, want := range []string{
		"archive         morzer_" + version + "_windows_amd64.zip",
		"install to      " + m.target(),
		"tree            " + m.root + " (absent: would be created, protected)",
		"PATH            added to the machine PATH",
		"signature       skipped: minisign is not installed",
	} {
		assert.Contains(t, res.stdout, want)
	}
	assert.NoDirExists(t, m.root)
	assert.NoDirExists(t, m.dir)
	assert.Empty(t, r.requests())
	_, err := registry.OpenKey(registry.CURRENT_USER, m.pathKey, registry.QUERY_VALUE)
	assert.Error(t, err, "-PrintOnly made the PATH key")
}

// A failure exits 1 run as a file, and as a script block in an operator's
// session it says so without closing that session.
func TestInstallPs1FailsWithoutClosingTheSession(t *testing.T) {
	r, m := newRelease(t, version, nil), newMachine(t)
	path := script(t, r, m)
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", //nolint:gosec // the test's own copy
		"& ([scriptblock]::Create((Get-Content -Raw -LiteralPath '"+path+"'))) -RequireSignature -NoVerifySignature; "+
			"'still here, exit '+$LASTEXITCODE")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Contains(t, string(out), "contradict each other")
	assert.Contains(t, string(out), "still here, exit 1")
}

// A folder whose lock is held, as by a self-update replacing morzer.exe in
// it, refuses the install before anything in it changes; once it is free the
// same run installs (#824). The lock is self-update's own, lock.Directory.
func TestInstallPs1RefusesWhileTheFolderIsLocked(t *testing.T) {
	r, m := newRelease(t, version, nil), newMachine(t)
	mkdirSDDL(t, m.dir, "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	release, err := lock.Directory(m.dir)
	require.NoError(t, err)

	res := run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir, "-NoModifyPath")
	require.Equal(t, 1, res.code, res.all())
	assert.Contains(t, res.stderr, "another install or self-update is replacing "+m.target())
	assert.NoFileExists(t, m.target())
	staged, err := filepath.Glob(filepath.Join(m.dir, ".morzer.install.*"))
	require.NoError(t, err)
	assert.Empty(t, staged, "the refused install staged its copy")

	require.NoError(t, release())
	res = run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir, "-NoModifyPath")
	require.Equal(t, 0, res.code, res.all())
	assert.Equal(t, "morzer "+version, reports(t, m.target(), version))
}

// The folder's lock is held from before the script stages morzer.exe until
// it has edited the PATH, so a self-update, which takes it before its swap,
// refuses meanwhile, and so does a second install. The copy of the script
// waits at the PATH edit, morzer.exe already in place, until the test lets
// go, and the PATH it then edits is the one it finds.
func TestInstallPs1HoldsTheLockThroughThePathEdit(t *testing.T) {
	for _, shell := range shells(t) {
		t.Run(shell, func(t *testing.T) {
			r, m := newRelease(t, version, nil), newMachine(t)
			gate := t.TempDir()
			ready, proceed := filepath.Join(gate, "ready"), filepath.Join(gate, "go")
			const edit = "$key = $PathHive.CreateSubKey($PathKey)"
			paused := edited(t, script(t, r, m), edit, pause(ready, proceed)+edit)

			first := command("", shell, paused, version, nil, "-Version", version, "-Dir", m.dir)
			var stdout, stderr strings.Builder
			first.Stdout, first.Stderr = &stdout, &stderr
			require.NoError(t, first.Start())
			// A test that fails before letting go must not leave it waiting.
			t.Cleanup(func() { _ = os.WriteFile(proceed, nil, 0o600); _ = first.Wait() })
			require.Eventually(t, func() bool { _, err := os.Stat(ready); return err == nil }, time.Minute, 50*time.Millisecond,
				"the script never reached the PATH edit: %s%s", &stdout, &stderr)
			assert.Equal(t, "morzer "+version, reports(t, m.target(), version))

			if release, err := lock.Directory(m.dir); !errors.Is(err, domain.ErrLocked) {
				t.Errorf("self-update's lock on the folder was not refused while the script held it: %v", err)
				if err == nil {
					_ = release()
				}
			}
			res := run(t, shell, script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir)
			require.Equal(t, 1, res.code, res.all())
			assert.Contains(t, res.stderr, "another install or self-update is replacing "+m.target())
			// As an install into this folder that ended while this one
			// downloaded leaves it: the PATH is read again under the lock.
			before := `C:\Tools;` + m.dir
			writeMachinePath(t, m, before)

			require.NoError(t, os.WriteFile(proceed, nil, 0o600))
			require.NoError(t, first.Wait(), "%s%s", &stdout, &stderr)
			assert.Equal(t, "morzer "+version, reports(t, m.target(), version))
			assert.Equal(t, before, readMachinePath(t, m), "the folder was added to the PATH twice")
		})
	}
}

// Two installs into different folders at once each add their folder to the
// machine PATH (#854). The edit reads the value, appends and writes it back,
// and the folder's lock cannot keep a second install out of it when that
// install is into another folder, so a lock the whole machine shares does.
// The first install pauses inside its edit, after its read; the second, into
// another folder, must wait for it rather than read the same value, which
// would leave one folder or the other off the PATH.
func TestInstallPs1AddsTwoFoldersInstalledAtOnce(t *testing.T) {
	r := newRelease(t, version, nil)
	m, other := newMachine(t), newMachine(t)
	require.Equal(t, m.pathKey, other.pathKey, "the two installs must edit one PATH")
	const before = `%SystemRoot%\system32;C:\Tools`
	writeMachinePath(t, m, before)

	gate := t.TempDir()
	ready, proceed, reached := filepath.Join(gate, "ready"), filepath.Join(gate, "go"), filepath.Join(gate, "reached")
	const read = "if (-not (OnPath $current $Dir)) {"
	first := command("", "powershell", edited(t, script(t, r, m), read, pause(ready, proceed)+read),
		version, nil, "-Version", version, "-Dir", m.dir)
	var stdout, stderr strings.Builder
	first.Stdout, first.Stderr = &stdout, &stderr
	require.NoError(t, first.Start())
	t.Cleanup(func() { _ = os.WriteFile(proceed, nil, 0o600); _ = first.Wait() })
	require.Eventually(t, func() bool { _, err := os.Stat(ready); return err == nil }, time.Minute, 50*time.Millisecond,
		"the first install never read the PATH: %s%s", &stdout, &stderr)

	// The second says when it has come to the edit, before it takes the
	// lock: what it does from there is what this test is about.
	const edit = "if (-not $onPath -and -not $NoModifyPath) {\n"
	second := command("", "powershell", edited(t, script(t, r, other), edit, edit+"[IO.File]::WriteAllText('"+reached+"', '')\n"),
		version, nil, "-Version", version, "-Dir", other.dir)
	var stdout2, stderr2 strings.Builder
	second.Stdout, second.Stderr = &stdout2, &stderr2
	require.NoError(t, second.Start())
	done := make(chan error, 1)
	go func() { done <- second.Wait() }()
	require.Eventually(t, func() bool { _, err := os.Stat(reached); return err == nil }, time.Minute, 50*time.Millisecond,
		"the second install never came to the PATH edit: %s%s", &stdout2, &stderr2)

	var secondErr error
	ended := false
	select {
	case secondErr = <-done:
		ended = true
		t.Errorf("the second install edited the PATH while the first was inside its edit: %s%s", &stdout2, &stderr2)
	case <-time.After(3 * time.Second):
	}
	require.NoError(t, os.WriteFile(proceed, nil, 0o600))
	require.NoError(t, first.Wait(), "%s%s", &stdout, &stderr)
	if !ended {
		secondErr = <-done
	}
	require.NoError(t, secondErr, "%s%s", &stdout2, &stderr2)
	assert.Equal(t, before+";"+m.dir+";"+other.dir, readMachinePath(t, m))
}

// pathLock is the name of the lock every install takes around its edit of the
// machine PATH.
const pathLock = `Global\morzer-install-path`

// An install that finds the PATH's lock held past its wait refuses, saying
// so, and leaves the PATH as it was, with morzer.exe already in place; a run
// once the lock is free adds the folder. A lock that an install which ended
// inside its edit left abandoned is taken, not refused.
func TestInstallPs1WaitsForTheLockOnThePath(t *testing.T) {
	t.Run("held", func(t *testing.T) {
		r, m := newRelease(t, version, nil), newMachine(t)
		const before = `%SystemRoot%\system32`
		writeMachinePath(t, m, before)
		name, err := windows.UTF16PtrFromString(pathLock)
		require.NoError(t, err)
		// A mutex belongs to the thread that took it.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		held, err := windows.CreateMutex(nil, true, name)
		require.NoError(t, err)
		defer func() { _ = windows.ReleaseMutex(held); _ = windows.CloseHandle(held) }()

		res := run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir)
		require.Equal(t, 1, res.code, res.all())
		assert.Contains(t, res.stderr, "another install has held the lock on the machine PATH")
		assert.Equal(t, before, readMachinePath(t, m))
		assert.Equal(t, "morzer "+version, reports(t, m.target(), version))

		require.NoError(t, windows.ReleaseMutex(held))
		res = run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir)
		require.Equal(t, 0, res.code, res.all())
		assert.Equal(t, before+";"+m.dir, readMachinePath(t, m))
	})

	t.Run("abandoned", func(t *testing.T) {
		r, m := newRelease(t, version, nil), newMachine(t)
		name, err := windows.UTF16PtrFromString(pathLock)
		require.NoError(t, err)
		// Kept open, so the mutex outlives the process that abandons it.
		open, err := windows.CreateMutex(nil, false, name)
		require.NoError(t, err)
		defer func() { _ = windows.CloseHandle(open) }()
		out, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command",
			"$m = [Threading.Mutex]::new($false, '"+pathLock+"'); [void]$m.WaitOne(); exit 0").CombinedOutput()
		require.NoError(t, err, string(out))

		res := run(t, "powershell", script(t, r, m), version, nil, "-Version", version, "-Dir", m.dir)
		require.Equal(t, 0, res.code, res.all())
		assert.Equal(t, m.dir, readMachinePath(t, m))
	})
}

// pause is PowerShell that says it has come this far, by making the file
// ready, then waits until the file proceed exists.
func pause(ready, proceed string) string {
	return "[IO.File]::WriteAllText('" + ready + "', ''); " +
		"while (-not (Test-Path -LiteralPath '" + proceed + "')) { Start-Sleep -Milliseconds 50 }; "
}

// edited is the script at path with old, which it must hold exactly once,
// replaced by new.
func edited(t *testing.T, path, old, new string) string {
	t.Helper()
	src, err := os.ReadFile(path) //nolint:gosec // the test's own copy
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(src), old), "install.ps1 no longer has %q", old)
	out := filepath.Join(t.TempDir(), "install.ps1")
	require.NoError(t, os.WriteFile(out, []byte(strings.Replace(string(src), old, new, 1)), 0o600))
	return out
}
