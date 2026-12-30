package launchd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
)

var ctx = context.Background()

// killswitch is decision 20's first kind, which launchd starts at boot; xray
// depends on it, so the boot job's Up starts it.
var (
	killswitch = nativeplan.Definition{
		Service: "killswitch", Program: "/var/morzer/bin/killswitch", WorkingDir: "/var/morzer/bin",
		User: "_proxy", Group: "_proxy", Restart: "always", AtBoot: true, Digest: "sha256:k1",
	}
	xray = nativeplan.Definition{
		Service: "xray", Program: "/var/morzer/xray/xray", Args: []string{"run", "-c", "/etc/x.json"},
		WorkingDir: "/var/morzer/xray", Environment: map[string]string{"B": "b & <c>", "A": "a"},
		User: "_proxy", Restart: "on-failure", StopTimeout: 1500 * time.Millisecond,
		DependsOn: []string{"killswitch"}, Digest: "sha256:x1",
	}
	migrate = nativeplan.Definition{
		Service: "migrate", Program: "/var/morzer/bin/migrate", WorkingDir: "/", User: "_proxy",
		Restart: "no", Digest: "sha256:m1",
	}
)

func installedNamed(t *testing.T, m *manager) map[string]nativeplan.Installed {
	t.Helper()
	all, err := m.Installed(ctx)
	require.NoError(t, err)
	out := map[string]nativeplan.Installed{}
	for _, i := range all {
		out[i.Service] = i
	}
	return out
}

// A plist launchd starts at boot is in its own directory, every other in
// VarDir's, each with a record of what was written; writing loads nothing.
func TestWriteKeepsEachPlistWhereItsKindSays(t *testing.T) {
	f := newFakeLaunchd()
	m := newTestManager(t, f)
	require.NoError(t, m.Write(ctx, killswitch))
	require.NoError(t, m.Write(ctx, xray))
	assert.Empty(t, f.took(), "writing loads nothing")

	assert.FileExists(t, filepath.Join(m.daemonDir, "dev.morzer.demo.killswitch.plist"))
	assert.FileExists(t, filepath.Join(m.ownDir, "dev.morzer.demo.xray.plist"))
	assert.NoFileExists(t, filepath.Join(m.daemonDir, "dev.morzer.demo.xray.plist"))

	got := installedNamed(t, m)
	assert.Equal(t, nativeplan.Installed{Service: "killswitch", Digest: "sha256:k1", AtBoot: true}, got["killswitch"])
	assert.Equal(t, nativeplan.Installed{Service: "xray", Digest: "sha256:x1", DependsOn: []string{"killswitch"}}, got["xray"])

	// A change of kind moves the plist, and loads nothing.
	moved := xray
	moved.AtBoot = true
	require.NoError(t, m.Write(ctx, moved))
	assert.FileExists(t, filepath.Join(m.daemonDir, "dev.morzer.demo.xray.plist"))
	assert.NoFileExists(t, filepath.Join(m.ownDir, "dev.morzer.demo.xray.plist"))
	assert.Empty(t, f.took())
}

// Neither another installation's services nor the supervisor's jobs are this
// installation's, though their labels share its prefix.
func TestInstalledIsThisInstallationsServicesAlone(t *testing.T) {
	m := newTestManager(t, newFakeLaunchd())
	require.NoError(t, os.MkdirAll(m.daemonDir, 0o755))
	for _, name := range []string{"dev.morzer.demo.plist", "dev.morzer.demo-backup.plist",
		"dev.morzer.demox.app.plist", "dev.morzer.demo.a.b.plist", "dev.morzer.demo.app.json"} {
		require.NoError(t, os.WriteFile(filepath.Join(m.daemonDir, name), nil, 0o644))
	}
	all, err := m.Installed(ctx)
	require.NoError(t, err)
	assert.Empty(t, all)
}

// Start bootstraps from where the plist is, kickstarts only a service that
// loading does not run, and records the digest it loaded, which Installed
// reports while it runs.
func TestStartLoadsFromWhereThePlistIs(t *testing.T) {
	f := newFakeLaunchd()
	m := newTestManager(t, f)
	for _, def := range []nativeplan.Definition{killswitch, xray, migrate} {
		require.NoError(t, m.Write(ctx, def))
	}
	for _, s := range []string{"killswitch", "xray", "migrate"} {
		require.NoError(t, m.Start(ctx, s))
	}
	assert.Equal(t, []string{
		"bootstrap system " + filepath.Join(m.daemonDir, "dev.morzer.demo.killswitch.plist"),
		"bootstrap system " + filepath.Join(m.ownDir, "dev.morzer.demo.xray.plist"),
		"bootstrap system " + filepath.Join(m.ownDir, "dev.morzer.demo.migrate.plist"),
		"kickstart system/dev.morzer.demo.migrate",
	}, f.took())
	got := installedNamed(t, m)
	for s, digest := range map[string]string{"killswitch": "sha256:k1", "xray": "sha256:x1", "migrate": "sha256:m1"} {
		assert.True(t, got[s].Running, s)
		assert.Equal(t, digest, got[s].Loaded, s)
	}
}

// A restart is a bootout, a wait until launchd no longer has the label, and
// a bootstrap of the plist written since: a bootstrap during the bootout
// would fail, and `kickstart -k` would run the old definition.
func TestRestartWaitsForTheBootoutAndLoadsTheNewPlist(t *testing.T) {
	f := newFakeLaunchd()
	m := newTestManager(t, f)
	require.NoError(t, m.Write(ctx, xray))
	require.NoError(t, m.Start(ctx, "xray"))
	f.took()

	changed := xray
	changed.Args, changed.Digest = []string{"run", "-c", "/etc/y.json"}, "sha256:x2"
	require.NoError(t, m.Write(ctx, changed))
	assert.Equal(t, "sha256:x1", installedNamed(t, m)["xray"].Loaded, "written is not loaded")

	f.lingers = 3
	require.NoError(t, m.Restart(ctx, "xray"))
	assert.Equal(t, []string{
		"bootout system/dev.morzer.demo.xray",
		"bootstrap system " + filepath.Join(m.ownDir, "dev.morzer.demo.xray.plist"),
	}, f.took())
	assert.Equal(t, "sha256:x2", installedNamed(t, m)["xray"].Loaded)
	plist, err := os.ReadFile(f.jobs["dev.morzer.demo.xray"].path)
	require.NoError(t, err)
	assert.Contains(t, string(plist), "/etc/y.json")
}

// A bootout launchd does not finish within the service's stop timeout, and
// the grace past it, fails the restart, which loads nothing.
func TestARestartGivesUpOnABootoutThatDoesNotFinish(t *testing.T) {
	f := newFakeLaunchd()
	m := newTestManager(t, f)
	quick := xray
	quick.StopTimeout = time.Millisecond
	require.NoError(t, m.Write(ctx, quick))
	require.NoError(t, m.Start(ctx, "xray"))
	f.took()

	f.lingers = 1 << 30
	err := m.Restart(ctx, "xray")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `service "xray" did not stop within`)
	assert.Equal(t, []string{"bootout system/dev.morzer.demo.xray"}, f.took())
}

// An operator's disable holds a service, and a stopped one reports no loaded
// digest, so a start after it reloads whatever is written.
func TestInstalledReportsHeldAndStoppedServices(t *testing.T) {
	f := newFakeLaunchd()
	m := newTestManager(t, f)
	require.NoError(t, m.Write(ctx, killswitch))
	require.NoError(t, m.Start(ctx, "killswitch"))
	f.disabled["dev.morzer.demo.killswitch"] = true
	f.jobs["dev.morzer.demo.killswitch"].running = false

	got := installedNamed(t, m)["killswitch"]
	assert.True(t, got.Held)
	assert.False(t, got.Running)
	assert.Empty(t, got.Loaded)
	assert.Equal(t, "sha256:k1", got.Digest)
}

// A record that is missing reads as an empty digest, which the plan rewrites
// and restarts (U3).
func TestAMissingRecordReadsAsNothingWritten(t *testing.T) {
	f := newFakeLaunchd()
	m := newTestManager(t, f)
	require.NoError(t, m.Write(ctx, xray))
	require.NoError(t, m.Start(ctx, "xray"))
	require.NoError(t, os.Remove(m.recordPath("xray")))
	got := installedNamed(t, m)["xray"]
	assert.True(t, got.Running)
	assert.Empty(t, got.Digest)
	assert.Empty(t, got.Loaded)
}

// Remove boots the service out, waits, clears its disable, and removes its
// plist and record; its log stays for `installation remove`.
func TestRemoveLeavesOnlyTheLog(t *testing.T) {
	f := newFakeLaunchd()
	m := newTestManager(t, f)
	require.NoError(t, m.Write(ctx, killswitch))
	require.NoError(t, m.Start(ctx, "killswitch"))
	f.took()
	f.lingers = 2

	require.NoError(t, m.Remove(ctx, "killswitch"))
	assert.Equal(t, []string{"bootout system/dev.morzer.demo.killswitch", "enable system/dev.morzer.demo.killswitch"}, f.took())
	assert.NoFileExists(t, m.bootPlist("killswitch"))
	assert.NoFileExists(t, m.recordPath("killswitch"))
	assert.FileExists(t, m.logPath("killswitch"))
	assert.Empty(t, installedNamed(t, m))

	// One never loaded is removed without a bootout.
	require.NoError(t, m.Write(ctx, xray))
	require.NoError(t, m.Remove(ctx, "xray"))
	assert.Equal(t, []string{"enable system/dev.morzer.demo.xray"}, f.took())
}

// The log file is created before the service loads, its user's at 0600, and
// one already there keeps what it holds (U13).
func TestTheLogFileIsTheServicesBeforeItLoads(t *testing.T) {
	m := newTestManager(t, newFakeLaunchd())
	var asked []string
	m.ids = func(_ context.Context, user, group string) (int, int, error) {
		asked = append(asked, user+":"+group)
		return os.Getuid(), os.Getgid(), nil
	}
	// As the scheduled jobs, which init installs first, made it up to 0.31.0.
	require.NoError(t, os.MkdirAll(m.logDir, 0o700))
	require.NoError(t, os.WriteFile(m.logPath("xray"), []byte("kept\n"), 0o644))
	require.NoError(t, m.Write(ctx, xray))
	info, err := os.Stat(m.logDir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o711), info.Mode().Perm(), "launchd opens the log as the service's user")
	info, err = os.Stat(m.logPath("xray"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	data, err := os.ReadFile(m.logPath("xray"))
	require.NoError(t, err)
	assert.Equal(t, "kept\n", string(data))
	assert.Equal(t, []string{"_proxy:"}, asked)

	m.ids = func(context.Context, string, string) (int, int, error) {
		return 0, 0, domain.ValidationError(nil, "no user _proxy")
	}
	require.ErrorContains(t, m.Write(ctx, killswitch), "no user _proxy")
	assert.NoFileExists(t, m.bootPlist("killswitch"), "nothing is written for a service whose user is missing")
}

func TestThePlistSaysWhatTheServiceRunsAs(t *testing.T) {
	data, err := render("dev.morzer.demo.xray", "/var/logs/x.log", "/var/logs/x.log", xray)
	require.NoError(t, err)
	plist := string(data)
	for _, want := range []string{
		"<key>Label</key>\n\t<string>dev.morzer.demo.xray</string>",
		"<array>\n\t\t<string>/var/morzer/xray/xray</string>\n\t\t<string>run</string>",
		"<key>WorkingDirectory</key>\n\t<string>/var/morzer/xray</string>",
		"<key>A</key>\n\t\t<string>a</string>\n\t\t<key>B</key>\n\t\t<string>b &amp; &lt;c&gt;</string>",
		"<key>UserName</key>\n\t<string>_proxy</string>",
		"<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>",
		"<key>ThrottleInterval</key>\n\t<integer>10</integer>",
		"<key>ExitTimeOut</key>\n\t<integer>2</integer>",
		"<key>StandardErrorPath</key>\n\t<string>/var/logs/x.log</string>",
	} {
		assert.Contains(t, plist, want)
	}
	for _, absent := range []string{"RunAtLoad", "GroupName"} {
		assert.NotContains(t, plist, absent)
	}

	data, err = render("dev.morzer.demo.killswitch", "/l", "/l", killswitch)
	require.NoError(t, err)
	assert.Contains(t, string(data), "<key>RunAtLoad</key>\n\t<true/>")
	assert.Contains(t, string(data), "<key>KeepAlive</key>\n\t<true/>")
	data, err = render("dev.morzer.demo.migrate", "/l", "/l", migrate)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "KeepAlive")
	assert.NotContains(t, string(data), "ThrottleInterval")
}

// A value XML cannot carry is refused, rather than run as U+FFFD.
func TestAPlistRefusesWhatXMLCannotCarry(t *testing.T) {
	for _, bad := range []string{"a\x01b", "a\xffb", "\x1b[0m"} {
		def := xray
		def.Environment = map[string]string{"K": bad}
		_, err := render("l", "/l", "/l", def)
		require.Error(t, err, "%q", bad)
		assert.ErrorIs(t, err, domain.ErrValidation)
	}
	def := xray
	def.Args = []string{"tab\there", "line\nbreak", "ünïcode"}
	_, err := render("l", "/l", "/l", def)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(Label("demo", "xray"), labelPrefix))
}

// A plist's StandardOutPath is the dictionary's own, not a variable of that
// name, and a plist cut short names none (#857).
func TestStandardOutIsThePlistsOwn(t *testing.T) {
	data, err := render("x", "/a/out.log", "/a/err.log", nativeplan.Definition{
		Service: "x", Program: "/p", WorkingDir: "/", User: "u",
		Environment: map[string]string{"StandardOutPath": "/elsewhere"},
	})
	require.NoError(t, err)
	assert.Equal(t, "/a/out.log", standardOut(data))
	assert.Empty(t, standardOut(data[:len(data)/2]))
	assert.Empty(t, standardOut(nil))
}
