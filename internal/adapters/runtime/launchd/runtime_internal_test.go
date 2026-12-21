package launchd

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// passing answers every check as passed, and records what it was asked.
type passing struct{ asked []string }

func (p *passing) WaitReady(_ context.Context, specs []ports.CheckSpec) ([]ports.HealthResult, error) {
	out := make([]ports.HealthResult, len(specs))
	for i, s := range specs {
		p.asked = append(p.asked, s.Check.Name)
		out[i] = ports.HealthResult{Name: s.Check.Name, OK: true}
	}
	return out, nil
}

func (p *passing) CheckOnce(ctx context.Context, specs []ports.CheckSpec) ([]ports.HealthResult, error) {
	return p.WaitReady(ctx, specs)
}

const serviceFile = `services:
  killswitch:
    program: {release: bin/killswitch}
    user: _proxy
    restart: always
  app:
    program: {release: bin/app}
    user: _proxy
    depends_on: [killswitch]
    health:
      - type: tcp
        address: 127.0.0.1:1080
`

type host struct {
	r      *Runtime
	f      *fakeLaunchd
	health *passing
	paths  domain.Paths
	cfg    ports.RuntimeConfig
}

// newHost is the "demo" installation on a fake launchd, its release at
// 1.0.0 with two programs and the service file above.
func newHost(t *testing.T) *host {
	t.Helper()
	root := t.TempDir()
	paths := domain.PathsUnder(root, "demo")
	f, health := newFakeLaunchd(), &passing{}
	r := New(WithHost(f, paths, health), WithDaemonDir(filepath.Join(root, "LaunchDaemons")))
	r.ids = func(context.Context, string, string) (int, int, error) { return os.Getuid(), os.Getgid(), nil }
	r.poll, r.grace = time.Millisecond, 50*time.Millisecond
	h := &host{r: r, f: f, health: health, paths: paths}
	h.release(t, "1.0.0", map[string]string{"bin/killswitch": "ks-1", "bin/app": "app-1"})
	return h
}

// release writes a release's programs and service file and points cfg at it.
func (h *host) release(t *testing.T, version string, programs map[string]string) {
	t.Helper()
	dir := h.paths.ReleaseDir(version)
	for name, body := range programs {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "services.yaml"), []byte(serviceFile), 0o644))
	h.cfg = ports.RuntimeConfig{
		Product: "demo", WorkingDir: dir, Files: []string{filepath.Join(dir, "services.yaml")},
	}
}

func (h *host) up(t *testing.T) []string {
	t.Helper()
	require.NoError(t, h.r.Up(ctx, h.cfg, ports.UpOptions{RemoveOrphans: true}))
	return h.f.took()
}

func (h *host) plist(t *testing.T, service string) string {
	t.Helper()
	for _, dir := range []string{h.r.daemonDir, filepath.Join(h.paths.VarDir, "launchd")} {
		if data, err := os.ReadFile(filepath.Join(dir, Label("demo", service)+".plist")); err == nil {
			return string(data)
		}
	}
	t.Fatalf("no plist for %s", service)
	return ""
}

// A first Up writes each plist where its kind says, runs each program from a
// copy under its digest, and loads them in order, waiting on the checks.
func TestUpLoadsEachServiceInOrderFromACopy(t *testing.T) {
	h := newHost(t)
	assert.Equal(t, []string{
		"bootstrap system " + filepath.Join(h.r.daemonDir, "dev.morzer.demo.killswitch.plist"),
		"bootstrap system " + filepath.Join(h.paths.VarDir, "launchd", "dev.morzer.demo.app.plist"),
	}, h.up(t))
	assert.Len(t, h.health.asked, 1)

	app := h.plist(t, "app")
	assert.Contains(t, app, filepath.Join(h.paths.OptDir, "programs", "sha256-"))
	assert.NotContains(t, app, h.cfg.WorkingDir, "nothing runs from the release root, which a prune removes")
	copies, err := filepath.Glob(filepath.Join(h.paths.OptDir, "programs", "sha256-*", "app"))
	require.NoError(t, err)
	require.Len(t, copies, 1)
	data, err := os.ReadFile(copies[0])
	require.NoError(t, err)
	assert.Equal(t, "app-1", string(data))

	assert.Empty(t, h.up(t), "an Up with nothing changed does nothing")
}

// An update whose program changed restarts that service alone; one whose
// release root moved and whose bytes did not restarts nothing.
func TestAnUpdateRestartsOnlyWhatChanged(t *testing.T) {
	h := newHost(t)
	h.up(t)
	h.release(t, "1.1.0", map[string]string{"bin/killswitch": "ks-1", "bin/app": "app-2"})
	assert.Equal(t, []string{
		"bootout system/dev.morzer.demo.app",
		"bootstrap system " + filepath.Join(h.paths.VarDir, "launchd", "dev.morzer.demo.app.plist"),
	}, h.up(t))
	assert.Contains(t, h.plist(t, "app"), "sha256-")
}

// Stop disables, then boots out, so neither KeepAlive nor a reboot starts a
// stopped service; Start enables and loads it from the plist on disk.
func TestStopHoldsAndStartReleases(t *testing.T) {
	h := newHost(t)
	h.up(t)
	require.NoError(t, h.r.Stop(ctx, h.cfg, nil, time.Second))
	assert.Equal(t, []string{
		"disable system/dev.morzer.demo.app", "bootout system/dev.morzer.demo.app",
		"disable system/dev.morzer.demo.killswitch", "bootout system/dev.morzer.demo.killswitch",
	}, h.f.took())

	require.NoError(t, h.r.Start(ctx, h.cfg, nil))
	assert.Equal(t, []string{
		"enable system/dev.morzer.demo.killswitch",
		"bootstrap system " + filepath.Join(h.r.daemonDir, "dev.morzer.demo.killswitch.plist"),
		"enable system/dev.morzer.demo.app",
		"bootstrap system " + filepath.Join(h.paths.VarDir, "launchd", "dev.morzer.demo.app.plist"),
	}, h.f.took())

	require.NoError(t, h.r.Stop(ctx, h.cfg, []string{"app"}, 0))
	assert.Equal(t, []string{"disable system/dev.morzer.demo.app", "bootout system/dev.morzer.demo.app"}, h.f.took())
	require.ErrorContains(t, h.r.Stop(ctx, h.cfg, []string{"nope"}, 0), `no launchd service "nope"`)
}

// `morzer start` is an apply, whose Up enables the labels morzer's stop
// disabled and loads them, dependencies first (#775).
func TestAnUpAfterAStopEnablesWhatTheStopDisabled(t *testing.T) {
	h := newHost(t)
	h.up(t)
	require.NoError(t, h.r.Stop(ctx, h.cfg, nil, 0))
	h.f.took()
	assert.Equal(t, []string{
		"enable system/dev.morzer.demo.app", "enable system/dev.morzer.demo.killswitch",
		"bootstrap system " + filepath.Join(h.r.daemonDir, "dev.morzer.demo.killswitch.plist"),
		"bootstrap system " + filepath.Join(h.paths.VarDir, "launchd", "dev.morzer.demo.app.plist"),
	}, h.up(t))
	assert.Empty(t, h.up(t), "an Up with nothing stopped enables nothing")
}

// A label the operator disabled before the stop stays disabled after it, and
// its service down: the stop records only the labels it disabled (#775).
func TestAnUpAfterAStopKeepsTheOperatorsHold(t *testing.T) {
	h := newHost(t)
	h.up(t)
	h.f.disabled[Label("demo", "app")] = true
	require.NoError(t, h.r.Stop(ctx, h.cfg, nil, 0))
	h.f.took()
	assert.Equal(t, []string{
		"enable system/dev.morzer.demo.killswitch",
		"bootstrap system " + filepath.Join(h.r.daemonDir, "dev.morzer.demo.killswitch.plist"),
	}, h.up(t))
	assert.True(t, h.f.disabled[Label("demo", "app")])
}

// An Up for some services enables only those and what they depend on: a
// service the call does not name stays as the stop left it (#775).
func TestAnUpForOneServiceEnablesOnlyWhatItStarts(t *testing.T) {
	h := newHost(t)
	h.up(t)
	require.NoError(t, h.r.Stop(ctx, h.cfg, nil, 0))
	h.f.took()
	require.NoError(t, h.r.Up(ctx, h.cfg, ports.UpOptions{Services: []string{"killswitch"}}))
	assert.Equal(t, []string{
		"enable system/dev.morzer.demo.killswitch",
		"bootstrap system " + filepath.Join(h.r.daemonDir, "dev.morzer.demo.killswitch.plist"),
	}, h.f.took())
	assert.True(t, h.f.disabled[Label("demo", "app")])
	assert.Equal(t, []string{
		"enable system/dev.morzer.demo.app",
		"bootstrap system " + filepath.Join(h.paths.VarDir, "launchd", "dev.morzer.demo.app.plist"),
	}, h.up(t), "the next Up for every service still enables what the stop disabled")
}

// An Up that names a service the release does not define is refused before
// it enables anything the stop disabled (#775).
func TestARefusedUpKeepsWhatTheStopDisabled(t *testing.T) {
	h := newHost(t)
	h.up(t)
	require.NoError(t, h.r.Stop(ctx, h.cfg, nil, 0))
	h.f.took()
	require.ErrorContains(t, h.r.Up(ctx, h.cfg, ports.UpOptions{Services: []string{"killswitch", "typo"}}),
		`no service "typo"`)
	assert.Empty(t, h.f.took())
	assert.True(t, h.f.disabled[Label("demo", "killswitch")])
	assert.Contains(t, h.up(t), "enable system/dev.morzer.demo.killswitch", "the stop's record is kept")
}

// The stop records a label before it disables it, so one whose disable never
// happened is enabled by the next Up, which is already so, and nothing is
// left held that no one disabled (#775).
func TestAStopCutShortLeavesNothingHeld(t *testing.T) {
	h := newHost(t)
	h.up(t)
	h.f.refuse["disable"] = 1
	require.Error(t, h.r.Stop(ctx, h.cfg, nil, 0))
	delete(h.f.refuse, "disable")
	h.f.took()
	assert.Equal(t, []string{"enable system/dev.morzer.demo.app"}, h.up(t))
	assert.Empty(t, h.up(t))
}

// The port's Restart keeps the definition launchd holds (U12).
func TestRestartKickstartsWhatRuns(t *testing.T) {
	h := newHost(t)
	h.up(t)
	require.NoError(t, h.r.Restart(ctx, h.cfg, nil))
	assert.Equal(t, []string{
		"kickstart -k system/dev.morzer.demo.killswitch", "kickstart -k system/dev.morzer.demo.app",
	}, h.f.took())
}

// Down removes every service, each before what it depends on.
func TestDownRemovesDependantsFirst(t *testing.T) {
	h := newHost(t)
	h.up(t)
	require.NoError(t, h.r.Down(ctx, h.cfg, ports.DownOptions{}))
	assert.Equal(t, []string{
		"bootout system/dev.morzer.demo.app", "enable system/dev.morzer.demo.app",
		"bootout system/dev.morzer.demo.killswitch", "enable system/dev.morzer.demo.killswitch",
	}, h.f.took())
	entries, err := filepath.Glob(filepath.Join(h.r.daemonDir, "*.plist"))
	require.NoError(t, err)
	assert.Empty(t, entries)
}

// Validate reads the files as a deployment does and touches nothing.
func TestValidateTouchesNothing(t *testing.T) {
	h := newHost(t)
	rendered, err := h.r.Validate(ctx, h.cfg)
	require.NoError(t, err)
	assert.Equal(t, []string{"killswitch", "app"}, rendered.Services)
	assert.Contains(t, string(rendered.Config), "release:bin/app")
	assert.Empty(t, h.f.took())
	assert.NoDirExists(t, filepath.Join(h.paths.OptDir, "programs"))

	h.cfg.Files = []string{filepath.Join(h.cfg.WorkingDir, "missing.yaml")}
	_, err = h.r.Validate(ctx, h.cfg)
	require.ErrorIs(t, err, domain.ErrValidation)
}

// The runtime takes no options, and only the adapter can refuse a key it does
// not know (RFC 0023 decision 15).
func TestValidateRefusesEveryOption(t *testing.T) {
	h := newHost(t)
	h.cfg.Options = map[string]string{"project": "x", "label": "y"}
	_, err := h.r.Validate(ctx, h.cfg)
	require.ErrorIs(t, err, domain.ErrValidation)
	assert.ErrorContains(t, err, "runtimes.launchd.options sets label, project, and the launchd runtime takes no options")
	assert.Empty(t, h.f.took())
}

// A service of an image whose payload is not on the host is refused, naming
// what pulls it; nothing is fetched.
func TestAnImageWithNoPayloadIsRefused(t *testing.T) {
	h := newHost(t)
	dir := h.cfg.WorkingDir
	require.NoError(t, os.WriteFile(filepath.Join(dir, "services.yaml"),
		[]byte("services:\n  xray:\n    program: {image: xray, path: xray}\n    user: _proxy\n"), 0o644))
	h.cfg.Images = map[string]string{"xray": "registry.example/xray@sha256:" + strings.Repeat("a", 64)}
	err := h.r.Up(ctx, h.cfg, ports.UpOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `image "xray" has no payload for`)
	assert.Contains(t, domain.AsError(err).Hint, "morzer apply")
	assert.Empty(t, h.f.took())

	h.cfg.Images = nil
	require.ErrorContains(t, h.r.Up(ctx, h.cfg, ports.UpOptions{}), "which the manifest does not declare")
}

// A log moved aside while the services are stopped is created again before
// launchd loads the service, which it would otherwise refuse to spawn as a
// user who cannot create it.
func TestStartCreatesALogMovedAside(t *testing.T) {
	h := newHost(t)
	h.up(t)
	require.NoError(t, h.r.Stop(ctx, h.cfg, nil, 0))
	log := filepath.Join(h.paths.VarDir, "logs", Label("demo", "app")+".log")
	require.NoError(t, os.Rename(log, log+".1"))
	require.NoError(t, h.r.Start(ctx, h.cfg, nil))
	info, err := os.Stat(log)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

// Services a caller names are started and restarted in the order given, and
// the caller's slice is left as it was.
func TestNamedServicesKeepTheirOrder(t *testing.T) {
	h := newHost(t)
	h.up(t)
	require.NoError(t, h.r.Stop(ctx, h.cfg, nil, 0))
	h.f.took()
	named := []string{"killswitch", "app"}
	require.NoError(t, h.r.Start(ctx, h.cfg, named))
	assert.Equal(t, []string{"killswitch", "app"}, named)
	var enabled []string
	for _, call := range h.f.took() {
		if l, ok := strings.CutPrefix(call, "enable system/dev.morzer.demo."); ok {
			enabled = append(enabled, l)
		}
	}
	assert.Equal(t, named, enabled)
	require.NoError(t, h.r.Restart(ctx, h.cfg, named))
	assert.Equal(t, []string{"kickstart -k system/dev.morzer.demo.killswitch", "kickstart -k system/dev.morzer.demo.app"},
		h.f.took())
}

// A service the release defines and launchd does not hold, as it never holds
// a one-shot, has nothing to restart and is passed over, as the runtime
// contract has it; a name the release does not define is refused (#660).
func TestRestartPassesOverADefinedServiceNotInstalled(t *testing.T) {
	h := newHost(t)
	require.NoError(t, h.r.Restart(ctx, h.cfg, []string{"app"}))
	assert.Empty(t, h.f.took())
	require.ErrorContains(t, h.r.Restart(ctx, h.cfg, []string{"nope"}), `no launchd service "nope"`)

	h.up(t)
	require.NoError(t, h.r.Restart(ctx, h.cfg, []string{"app"}))
	assert.Equal(t, []string{"kickstart -k system/dev.morzer.demo.app"}, h.f.took())
}

// A plist edited on disk is put back by the next Up, as doctor's remedy for
// definition drift says, and one left as written is not written again.
func TestUpPutsBackAnEditedPlist(t *testing.T) {
	h := newHost(t)
	h.up(t)
	path := h.r.manager(h.cfg).ownPlist("app")
	want, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(slices.Clone(want), "<!-- edited -->\n"...), 0o644))
	h.up(t)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))

	before, err := os.Stat(path)
	require.NoError(t, err)
	h.up(t)
	after, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "an unchanged plist is not replaced")
}

// otherTree is another installation of "demo", under a root of its own, on
// the same launchd and its LaunchDaemons: as a tree under --root and the
// machine's installation of one product are.
func (h *host) otherTree(t *testing.T) *host {
	t.Helper()
	paths := domain.PathsUnder(t.TempDir(), "demo")
	health := &passing{}
	r := New(WithHost(h.f, paths, health), WithDaemonDir(h.r.daemonDir))
	r.ids, r.poll, r.grace = h.r.ids, h.r.poll, h.r.grace
	o := &host{r: r, f: h.f, health: health, paths: paths}
	o.release(t, "1.0.0", map[string]string{"bin/killswitch": "ks-1", "bin/app": "app-1"})
	return o
}

// refusedFor asserts err refuses a label launchd holds for the installation
// under root.
func refusedFor(t *testing.T, err error, label, root string) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, domain.CodePreflight, domain.AsError(err).Code)
	assert.Equal(t, "launchd holds "+label+" for the installation of demo under "+root+
		", and this installation would replace it", domain.AsError(err).Message)
}

// A tree under --root keeps the labels the machine's installation of the
// product uses, so neither installation replaces the other's jobs: an Up or a
// task refuses a label launchd holds for another tree, naming it, before it
// writes anything, and a Down or a stop leaves the other's jobs as they are
// (#857).
func TestAnInstallationLeavesAnothersJobsAlone(t *testing.T) {
	h := newHost(t)
	h.up(t)
	other := h.otherTree(t)
	boot := filepath.Join(h.r.daemonDir, Label("demo", "killswitch")+".plist")
	plist, err := os.ReadFile(boot)
	require.NoError(t, err)
	wrote := len(h.f.wrote)

	refusedFor(t, other.r.Up(ctx, other.cfg, ports.UpOptions{}), "dev.morzer.demo.app", h.paths.Root())
	_, err = other.r.RunOneShot(ctx, other.cfg, "killswitch", ports.RunOptions{})
	refusedFor(t, err, "dev.morzer.demo.app", h.paths.Root())
	assert.Empty(t, h.f.took(), "a refusal loaded, enabled or booted out a job")
	assert.Len(t, h.f.wrote, wrote, "a refusal made a user or group")
	assert.NoDirExists(t, filepath.Join(other.paths.VarDir, "launchd"))

	// A plist of its own for a label the first tree's job holds, as a tree
	// stopped before the other loaded it has, reads as not this tree's either.
	app, err := os.ReadFile(filepath.Join(h.paths.VarDir, "launchd", Label("demo", "app")+".plist"))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(other.paths.VarDir, "launchd"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(other.paths.VarDir, "launchd", Label("demo", "app")+".plist"), app, 0o644))
	installed, err := other.r.manager(other.cfg).Installed(ctx)
	require.NoError(t, err)
	assert.Empty(t, installed, "the other tree's jobs read as this one's")
	drift, err := other.r.DefinitionDrift(ctx, other.cfg)
	require.NoError(t, err)
	for _, d := range drift {
		if d.Service == "killswitch" {
			assert.Empty(t, d.Running, "the other tree's plist at boot read as this one's")
		}
	}
	require.NoError(t, other.r.Stop(ctx, other.cfg, nil, 0))
	require.NoError(t, other.r.Restart(ctx, other.cfg, nil))
	require.NoError(t, other.r.Restart(ctx, other.cfg, []string{"app"}))
	require.NoError(t, other.r.Down(ctx, other.cfg, ports.DownOptions{}))
	assert.Empty(t, h.f.took(), "a stop, a restart or a removal touched the other tree's jobs")
	got, err := os.ReadFile(boot)
	require.NoError(t, err)
	assert.Equal(t, string(plist), string(got))
	assert.Empty(t, h.up(t), "the first tree's jobs are not as it left them")

	// Stopped, its job at boot is still its own, by the log its plist names.
	require.NoError(t, h.r.Stop(ctx, h.cfg, nil, 0))
	h.f.took()
	refusedFor(t, other.r.Up(ctx, other.cfg, ports.UpOptions{}), "dev.morzer.demo.killswitch", h.paths.Root())
	assert.Empty(t, h.f.took())

	// Once it is gone the other tree may run, and then the first refuses.
	require.NoError(t, h.r.Down(ctx, h.cfg, ports.DownOptions{}))
	other.up(t)
	refusedFor(t, h.r.Up(ctx, h.cfg, ports.UpOptions{}), "dev.morzer.demo.app", other.paths.Root())
}

// runsFor asserts err refuses a tree whose product launchd runs, by label,
// for the installation under root.
func runsFor(t *testing.T, err error, label, root string) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, domain.CodePreflight, domain.AsError(err).Code)
	assert.Equal(t, "launchd runs "+label+" for the installation of demo under "+root+
		", and a host runs demo from one tree only", domain.AsError(err).Message)
}

// A host runs a product from one tree only: while launchd runs a job of the
// product for another tree, or loads one at boot, a tree is refused, naming
// that tree, so the two never share a label or its disable (#872). Its own
// jobs, and one in no tree, refuse nothing; asking changes nothing; and once
// the other is gone, the refusal turns round.
func TestATreeIsRefusedWhileAnotherRunsItsProduct(t *testing.T) {
	h := newHost(t)
	other := h.otherTree(t)
	// The manager's own jobs, which a tree's units would be, are no service of
	// the product's.
	h.f.jobs["dev.morzer.demo-backup"] = &fakeJob{path: filepath.Join(h.paths.VarDir, "manager", "backup.plist"),
		running: true, leaving: -1}
	require.NoError(t, other.r.ProbeTrees(ctx, other.paths), "nothing runs the product yet")
	h.up(t)
	h.f.jobs["dev.morzer.demo.extra"] = &fakeJob{path: filepath.Join(t.TempDir(), "extra.plist"), running: true, leaving: -1}
	require.NoError(t, h.r.ProbeTrees(ctx, h.paths), "a tree's own jobs, and one in no tree")
	runsFor(t, other.r.ProbeTrees(ctx, other.paths), Label("demo", "app"), h.paths.Root())
	runsFor(t, h.r.ProbeTrees(ctx, other.paths), Label("demo", "app"), h.paths.Root())

	// Stopped, its labels disabled, its job at boot still names it.
	require.NoError(t, h.r.Stop(ctx, h.cfg, nil, 0))
	h.f.took()
	runsFor(t, other.r.ProbeTrees(ctx, other.paths), Label("demo", "killswitch"), h.paths.Root())
	assert.Empty(t, h.f.took(), "asking changed launchd")

	h.f.refuse["list"] = 1
	err := other.r.ProbeTrees(ctx, other.paths)
	require.Error(t, err)
	assert.NotErrorIs(t, err, domain.ErrPreflight, "a probe that could not ask launchd refused")
	delete(h.f.refuse, "list")

	require.NoError(t, h.r.Down(ctx, h.cfg, ports.DownOptions{}))
	require.NoError(t, other.r.ProbeTrees(ctx, other.paths))
	other.up(t)
	runsFor(t, h.r.ProbeTrees(ctx, h.paths), Label("demo", "app"), other.paths.Root())
}

// A job loaded from this tree's plist under a label another tree's plist at
// boot names reads as the other's, as no Up of either leaves it: a removal
// deletes the plist at boot of each job it lists, which is the other tree's
// (#857).
func TestAJobUnderAnotherTreesBootPlistIsLeftWithIt(t *testing.T) {
	h := newHost(t)
	h.up(t)
	require.NoError(t, h.r.Stop(ctx, h.cfg, nil, 0))
	other := h.otherTree(t)
	label := Label("demo", "killswitch")
	boot := filepath.Join(h.r.daemonDir, label+".plist")
	plist, err := os.ReadFile(boot)
	require.NoError(t, err)
	own := filepath.Join(other.paths.VarDir, "launchd", label+".plist")
	require.NoError(t, os.MkdirAll(filepath.Dir(own), 0o755))
	require.NoError(t, os.WriteFile(own, plist, 0o644))
	h.f.jobs[label] = &fakeJob{path: own, running: true, leaving: -1}
	h.f.took()

	require.NoError(t, other.r.Down(ctx, other.cfg, ports.DownOptions{}))
	assert.Empty(t, h.f.took(), "a removal booted out a job under the other tree's plist at boot")
	got, err := os.ReadFile(boot)
	require.NoError(t, err, "a removal deleted the other tree's plist at boot")
	assert.Equal(t, string(plist), string(got))
}

// A task's run another tree has loaded is not this tree's to boot out, as a
// run a manager that stopped mid-run left is (#857).
func TestATaskLeavesAnotherTreesRunAlone(t *testing.T) {
	h := newHost(t)
	other := h.otherTree(t)
	label := Label("demo", "killswitch") + ".run"
	h.f.jobs[label] = &fakeJob{path: filepath.Join(h.paths.VarDir, "launchd", label+".plist"), running: true, leaving: -1}

	_, err := other.r.RunOneShot(ctx, other.cfg, "killswitch", ports.RunOptions{})
	refusedFor(t, err, label, h.paths.Root())
	assert.Empty(t, h.f.took())
	assert.True(t, h.f.jobs[label].running)
}
