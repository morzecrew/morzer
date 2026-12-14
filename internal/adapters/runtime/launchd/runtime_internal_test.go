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
