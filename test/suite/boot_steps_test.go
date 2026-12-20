package suite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/test/fakes"
)

// Boot steps through the lifecycle (RFC 0075 §5.5, §6): their units follow the
// applied release and profiles, and go with the installation.

// twoBootSteps is killswitch under the embedded profile at before-network, and
// modules under every selection at before-services.
const twoBootSteps = `  - name: killswitch
    stage: before-network
    command: [hooks/boot-step, killswitch]
    profiles: [embedded]
    timeout: 10s
  - name: modules
    stage: before-services
    command: [hooks/boot-step, modules]
`

// declareSteps adds steps to the manifest of the release at root, and the
// executable they run.
func declareSteps(t *testing.T, root, steps string) {
	t.Helper()
	manifest := filepath.Join(root, "manifest.yaml")
	raw, err := os.ReadFile(manifest)
	require.NoError(t, err)
	// A release declaring a step declares the manager that installs it
	// (decision 14).
	raw = []byte(strings.Replace(string(raw), `min_manager_version: "0.0.0"`,
		`min_manager_version: "`+domain.BootMinManagerVersion+`"`, 1))
	require.NoError(t, os.WriteFile(manifest, append(raw, []byte("\nboot:\n"+steps)...), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "hooks", "boot-step"), []byte("#!/bin/sh\nexit 0\n"), 0o755))
}

// withSteps is an installed release declaring steps, on a machine that manages
// its units.
func withSteps(t *testing.T, product, steps string) *harness {
	t.Helper()
	h := installedWithSteps(t, newHarnessFor(t, product), steps)
	h.Deps.Supervisor = h.Supervisor
	h.Supervisor.Installed[product+".service"] = []byte("[Unit]\n")
	return h
}

// userWithSteps is a user installation of a release declaring steps.
func userWithSteps(t *testing.T, steps string) *harness {
	t.Helper()
	return installedWithSteps(t, newHarnessAt(t, "demo", userLayout), steps)
}

func installedWithSteps(t *testing.T, h *harness, steps string) *harness {
	t.Helper()
	declareSteps(t, h.Release.Root, steps)
	rel, err := release.Load(h.Release.Root)
	require.NoError(t, err)
	h.Release = rel
	h.install()
	h.setHookEnv()
	return h
}

func stepUnits(h *harness) []string {
	units, err := h.Supervisor.BootStepUnits(context.Background(), h.Paths.Product)
	require.NoError(h.t, err)
	return units
}

func bootWarnings(h *harness) string {
	var out []string
	for _, e := range h.Events.Events() {
		if e.Level == events.LevelWarn {
			out = append(out, e.Message)
		}
	}
	return strings.Join(out, "\n")
}

func TestApplyWritesAndEnablesTheStepUnitsAndTheirEnvironment(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)

	assert.Equal(t, []string{"demo.boot-killswitch.service", "demo.boot-modules.service"}, stepUnits(h))
	unit := string(h.Supervisor.Installed["demo.boot-killswitch.service"])
	assert.Contains(t, unit, "stage=before-network\n")
	assert.Contains(t, unit, "dir="+h.Release.Root+"\n", "the applied release's own directory, never current")
	assert.Contains(t, unit, "command=hooks/boot-step killswitch\n")
	assert.Contains(t, unit, "env="+h.Paths.BootEnvFile("killswitch")+"\n")
	assert.Contains(t, unit, "marker="+h.Paths.BootStopMarker()+"\n")
	assert.Contains(t, unit, "timeout=10s\n")
	assert.Contains(t, string(h.Supervisor.Installed["demo.boot-modules.service"]), "timeout=30s\n",
		"the default timeout")
	for _, name := range stepUnits(h) {
		assert.True(t, h.Supervisor.States[name].Enabled, "%s is not enabled", name)
		assert.NotEqual(t, "active", h.Supervisor.States[name].Active, "%s was started at install", name)
	}

	info, err := os.Stat(h.Paths.BootEnvFile("killswitch"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	env, err := os.ReadFile(h.Paths.BootEnvFile("killswitch"))
	require.NoError(t, err)
	for _, line := range []string{
		`DEMO_PHASE="boot"`, `DEMO_OPERATION_TYPE="boot"`, `DEMO_BOOT_STAGE="before-network"`,
		`DEMO_PRODUCT="demo"`, `DEMO_RELEASE_VERSION="1.2.0"`, `DEMO_RELEASE_DIR="` + h.Release.Root + `"`,
		`DEMO_DATA_DIR="` + h.Paths.DataDir() + `"`, `DEMO_PARAM_HTTP_PORT="18080"`, `DEMO_DRY_RUN="0"`,
	} {
		assert.Contains(t, string(env), line+"\n")
	}
	for _, absent := range []string{"OPERATION_ID", "PREVIOUS_VERSION", "SECRETS_DIR", "RESULT_FD", "COMPOSE_PROJECT"} {
		assert.NotContains(t, string(env), "DEMO_"+absent+"=", "a step is told %s", absent)
	}
	modules, err := os.ReadFile(h.Paths.BootEnvFile("modules"))
	require.NoError(t, err)
	assert.Contains(t, string(modules), `DEMO_BOOT_STAGE="before-services"`)
}

// A step is told the host and the runtime as a hook is: each means the same at
// boot (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, a boot step's environment).
func TestABootStepIsToldTheHostAndTheRuntime(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	h.Deps.Platform = "linux"
	applyBaseline(t, h)

	env, err := os.ReadFile(h.Paths.BootEnvFile("modules"))
	require.NoError(t, err)
	for _, line := range []string{
		`DEMO_PLATFORM="linux"`, `DEMO_ARCHITECTURE="` + runtime.GOARCH + `"`, `DEMO_RUNTIME="compose"`,
	} {
		assert.Contains(t, string(env), line+"\n")
	}
}

// A profile turned off takes its step away, unit and environment file, and the
// one turned on adds its own, which runs at the next boot (decision 10).
func TestAProfileChangeAddsOneStepAndRemovesAnother(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps+`  - name: dbproxy
    stage: before-services
    command: [hooks/boot-step, dbproxy]
    profiles: [external-db]
`)
	applyBaseline(t, h)
	require.Equal(t, []string{"demo.boot-killswitch.service", "demo.boot-modules.service"}, stepUnits(h))

	_, err := setSetting(t, h, false, map[string]string{"installation.profile": "external-db"})
	require.NoError(t, err)

	assert.Equal(t, []string{"demo.boot-dbproxy.service", "demo.boot-modules.service"}, stepUnits(h))
	assert.NoFileExists(t, h.Paths.BootEnvFile("killswitch"))
	assert.FileExists(t, h.Paths.BootEnvFile("dbproxy"))
	assert.Contains(t, removedNames(h), "demo.boot-killswitch.service")
}

// A failed install puts back the boot files it rewrote, as the supervisor put
// back the units: the steps it found installed read at the next boot what they
// read before, and a file that was not there is not left behind. The step
// rewrites them for `init --repair` and for `installation import --force` over
// a live installation alike (#759).
func TestAFailedInstallPutsBackTheBootFilesItRewrote(t *testing.T) {
	requireSOPS(t)
	h := withSteps(t, "demo", twoBootSteps)
	realIdentity(t, h)
	applyBaseline(t, h)
	found := []byte("DEMO_PARAM_LOG_LEVEL=\"as found\"\n")
	require.NoError(t, os.WriteFile(h.Paths.BootEnvFile("killswitch"), found, 0o600))
	require.NoError(t, os.Remove(h.Paths.BootEnvFile("modules")))

	h.Supervisor.Fail["InstallUnits"] = errors.New("the units cannot be written")
	_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{
		Product: "demo", Repair: true, NoRecoveryKey: true, InstallUnits: true,
	})
	require.ErrorContains(t, err, `at step "install-units"`)

	env, err := os.ReadFile(h.Paths.BootEnvFile("killswitch"))
	require.NoError(t, err)
	assert.Equal(t, string(found), string(env))
	assert.NoFileExists(t, h.Paths.BootEnvFile("modules"))
}

// A repair that changes the selection rewrites the step units as `config set`
// does: the step the new selection does not declare goes, unit and environment
// file, rather than running at every boot with nothing reconciling it
// (decision 16).
func TestARepairThatChangesTheProfilesRemovesTheStepItNoLongerDeclares(t *testing.T) {
	requireSOPS(t)
	h := withSteps(t, "demo", twoBootSteps)
	realIdentity(t, h)
	applyBaseline(t, h)
	require.Equal(t, []string{"demo.boot-killswitch.service", "demo.boot-modules.service"}, stepUnits(h))

	_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{
		Product: "demo", Repair: true, NoRecoveryKey: true, InstallUnits: true,
		Profiles: []string{"external-db"},
	})
	require.NoError(t, err)

	assert.Equal(t, []string{"demo.boot-modules.service"}, stepUnits(h))
	assert.NoFileExists(t, h.Paths.BootEnvFile("killswitch"))
	assert.FileExists(t, h.Paths.BootEnvFile("modules"))
}

// A repair that cannot read the applied release removes no step unit: the
// damaged release keeps the units it had, and the repair fails (decision 51).
func TestARepairThatCannotReadTheReleaseKeepsItsStepUnits(t *testing.T) {
	requireSOPS(t)
	h := withSteps(t, "demo", twoBootSteps)
	realIdentity(t, h)
	applyBaseline(t, h)
	require.NoError(t, os.Remove(filepath.Join(h.Release.Root, "manifest.yaml")))

	_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{
		Product: "demo", Repair: true, NoRecoveryKey: true, InstallUnits: true,
		Profiles: []string{"external-db"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `at step "install-units"`)
	assert.Contains(t, err.Error(), "no manifest at")
	assert.Equal(t, []string{"demo.boot-killswitch.service", "demo.boot-modules.service"}, stepUnits(h))
}

// A repair whose install fails puts back the selection it replaced, and the
// step that selection declares keeps its unit and its environment file: the
// stale step units go only once the install has succeeded, so nothing fails
// after it and a failed one has removed nothing (decision 16).
func TestARepairWhoseInstallFailsKeepsTheStepItWouldHaveDropped(t *testing.T) {
	requireSOPS(t)
	h := withSteps(t, "demo", twoBootSteps)
	realIdentity(t, h)
	applyBaseline(t, h)
	h.Supervisor.Fail["InstallUnits"] = errors.New("the units cannot be written")

	_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{
		Product: "demo", Repair: true, NoRecoveryKey: true, InstallUnits: true,
		Profiles: []string{"external-db"},
	})
	require.ErrorContains(t, err, `at step "install-units"`)
	assert.Equal(t, []string{"demo.boot-killswitch.service", "demo.boot-modules.service"}, stepUnits(h))
	assert.FileExists(t, h.Paths.BootEnvFile("killswitch"))
}

// The stale step units go after the install, so a listing that fails then is
// warned rather than failing an install that has already succeeded: doctor's
// boot.steps names a unit left behind, and a repair removes it.
func TestAStepListingThatFailsAfterTheInstallWarns(t *testing.T) {
	h := newHarness(t)
	h.setHookEnv()
	realIdentity(t, h)
	h.Supervisor.Present = true
	h.Supervisor.Fail["BootStepUnits"] = errors.New("the unit directory is unreadable")
	h.Deps.Supervisor = h.Supervisor

	_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{
		Product: "demo", NoRecoveryKey: true, InstallUnits: true,
	})
	require.NoError(t, err)
	assert.Contains(t, h.Supervisor.Installed, "demo.service")
	assert.Contains(t, bootWarnings(h), "the unit directory is unreadable")
}

// A step unit systemd still holds as failed once its file is gone is found by
// no later listing, which reads the files, so the warning carries the way out
// the supervisor names.
func TestAStepUnitLeftFailedIsWarnedWithItsRemedy(t *testing.T) {
	requireSOPS(t)
	h := withSteps(t, "demo", twoBootSteps)
	realIdentity(t, h)
	applyBaseline(t, h)
	h.Supervisor.Fail["RemoveUnits"] = domain.Internal(nil,
		"removed demo.boot-killswitch.service, which systemd still holds as failed").
		WithHint("`systemctl reset-failed demo.boot-killswitch.service` unloads it")

	_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{
		Product: "demo", Repair: true, NoRecoveryKey: true, InstallUnits: true,
		Profiles: []string{"external-db"},
	})
	require.NoError(t, err)
	assert.Contains(t, bootWarnings(h), "`systemctl reset-failed demo.boot-killswitch.service` unloads it")
}

func removedNames(h *harness) []string {
	var out []string
	for _, r := range h.Supervisor.Removed {
		out = append(out, r.Name)
	}
	return out
}

// An update moves the step units to the new release's directory, and a
// rollback to a release that declares no step takes them away (decision 11).
func TestARollbackToAReleaseWithoutAStepRemovesItsUnit(t *testing.T) {
	h := newHarness(t)
	h.Deps.Supervisor = h.Supervisor
	h.install()
	h.setHookEnv()
	h.Supervisor.Installed["demo.service"] = []byte("[Unit]\n")
	applyBaseline(t, h)
	require.Empty(t, stepUnits(h))

	src := stageUpgradeSource(t, h)
	declareSteps(t, src, twoBootSteps)
	_, err := ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	require.Equal(t, []string{"demo.boot-killswitch.service", "demo.boot-modules.service"}, stepUnits(h))
	assert.Contains(t, string(h.Supervisor.Installed["demo.boot-killswitch.service"]),
		"dir="+filepath.Join(h.Paths.ReleasesDir(), "1.3.0")+"\n")

	setSchema(t, h, 12)
	_, err = ops.Rollback(context.Background(), h.Deps, ops.RollbackOptions{})
	require.NoError(t, err)
	assert.Empty(t, stepUnits(h), "the rollback left the steps of a release no longer applied")
	assert.NoFileExists(t, h.Paths.BootEnvFile("killswitch"))
	assert.NoFileExists(t, h.Paths.BootEnvFile("modules"))
}

// Units are written only after an operation succeeds, so a failed update has
// none to undo (decision 34).
func TestAFailedUpdateLeavesNoStepUnit(t *testing.T) {
	h := newHarness(t)
	h.Deps.Supervisor = h.Supervisor
	h.install()
	h.setHookEnv()
	h.Supervisor.Installed["demo.service"] = []byte("[Unit]\n")
	applyBaseline(t, h)

	src := stageRecoverableUpgradeSource(t, h)
	declareSteps(t, src, twoBootSteps)
	h.Health.Healthy = false
	_, err := ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src})
	require.Error(t, err)
	assert.Empty(t, stepUnits(h))
	assert.NoDirExists(t, h.Paths.BootDir())
}

// The collision fixture (§6): installations named app, app-boot and app-boot-x
// on one machine. app's step backup would be app-boot's backup unit under
// #545's naming, and its step x app-boot-x's boot job. Reconciling and
// removing app's steps touches none of the others' units.
func TestAppsStepsTouchNoOtherInstallationsUnits(t *testing.T) {
	h := withSteps(t, "app", `  - name: backup
    stage: before-services
    command: [hooks/boot-step]
  - name: x
    stage: before-network
    command: [hooks/boot-step]
    profiles: [embedded]
`)
	others := []string{
		"app-boot.service", "app-boot-backup.service", "app-boot-backup.timer", "app-boot.boot-x.service",
		"app-boot-x.service", "app-boot-x.boot-backup.service",
	}
	for _, name := range others {
		h.Supervisor.Installed[name] = []byte("[Unit]\n")
	}
	applyBaseline(t, h)
	assert.Equal(t, []string{"app.boot-backup.service", "app.boot-x.service"}, stepUnits(h))

	_, err := setSetting(t, h, false, map[string]string{"installation.profile": "external-db"})
	require.NoError(t, err)
	assert.Equal(t, []string{"app.boot-backup.service"}, stepUnits(h))

	removeIt(t, h, ops.RemoveOptions{ConfirmedInstallationID: "inst_01TESTINSTALLATION"})
	assert.Empty(t, stepUnits(h))
	assert.NoDirExists(t, h.Paths.BootDir())
	for _, name := range others {
		assert.Contains(t, h.Supervisor.Installed, name, "removing app took %s", name)
	}
	for _, removed := range removedNames(h) {
		assert.True(t, removed == "app.service" || strings.HasPrefix(removed, "app-") && !strings.HasPrefix(removed, "app-boot") ||
			strings.HasPrefix(removed, "app.boot-"), "app's removal named %s", removed)
	}
}

// installation remove takes the step units though nothing else of the
// installation's is left to remove, so a step never outlives it.
func TestRemoveTakesStepUnitsLeftAlone(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	for name := range h.Supervisor.Installed {
		if !strings.HasPrefix(name, "demo.boot-") {
			delete(h.Supervisor.Installed, name)
		}
	}
	require.Len(t, stepUnits(h), 2)

	removeIt(t, h, ops.RemoveOptions{ConfirmedInstallationID: "inst_01TESTINSTALLATION"})
	assert.Empty(t, stepUnits(h))
	assert.NoDirExists(t, h.Paths.BootDir())
}

// A machine that manages no units gets no step units, and apply says the
// release's steps are not installed (decision 32).
func TestNoUnitsMeansNoStepUnitsAndAWarning(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	delete(h.Supervisor.Installed, "demo.service")
	applyBaseline(t, h)

	assert.Empty(t, h.Supervisor.Installed)
	assert.NoDirExists(t, h.Paths.BootDir())
	assert.Contains(t, bootWarnings(h), "the release's boot steps killswitch, modules are not installed")

	// A tree under --root, as the suite's is, gets no units at all, and is
	// not told to install its steps, which would install none (#858). ops'
	// own tests read the machine's tree with no systemd running.
	h = withSteps(t, "demo", twoBootSteps)
	h.Supervisor.Present = false
	applyBaseline(t, h)
	assert.Empty(t, stepUnits(h))
	assert.NotContains(t, bootWarnings(h), "boot steps")
}

// Enablement is the operator's (decision 33): a step unit they disabled stays
// disabled through a reconciliation, a stop and a start.
func TestAnOperatorsDisableOfAStepSurvivesReconcileStopAndStart(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	require.NoError(t, h.Supervisor.Disable(ctx, "demo.boot-killswitch.service"))

	applyBaseline(t, h)
	assert.False(t, h.Supervisor.States["demo.boot-killswitch.service"].Enabled, "apply re-enabled it")

	_, err := ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	_, err = ops.Start(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.False(t, h.Supervisor.States["demo.boot-killswitch.service"].Enabled, "a stop and a start re-enabled it")
	assert.True(t, h.Supervisor.States["demo.boot-modules.service"].Enabled)

	// init --repair --install-units is the one command that re-asserts it.
	realIdentity(t, h)
	_, err = ops.Init(ctx, h.Deps, ops.InitOptions{Product: "demo", Repair: true, NoRecoveryKey: true, InstallUnits: true})
	require.NoError(t, err)
	assert.True(t, h.Supervisor.States["demo.boot-killswitch.service"].Enabled, "a repair left the step disabled")
}

// A step unit still running when its removal comes is let finish first, so no
// step is killed part way (decision 10).
func TestRemovingAStepStillRunningLetsTheRunFinish(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	waits := 0
	h.Deps.Sleep = func(context.Context, time.Duration) error { waits++; return nil }
	h.Supervisor.Activating["demo.boot-killswitch.service"] = 3

	_, err := setSetting(t, h, false, map[string]string{"installation.profile": "external-db"})
	require.NoError(t, err)

	i := slices.IndexFunc(h.Supervisor.Removed, func(r fakes.RemovedUnit) bool { return r.Name == "demo.boot-killswitch.service" })
	require.GreaterOrEqual(t, i, 0, "the step was not removed")
	assert.False(t, h.Supervisor.Removed[i].Activating, "the step was removed while it ran")
	assert.GreaterOrEqual(t, waits, 2)
}

// While stop holds the product down its steps are skipped at boot, by a marker
// every step unit's condition reads, and the ones running are stopped; start
// takes the marker away (decision 12).
func TestStopSkipsTheStepsAtBootAndStartRunsThemAgain(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	require.NoError(t, h.Supervisor.Start(ctx, "demo.boot-killswitch.service"))

	_, err := ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	assert.FileExists(t, h.Paths.BootStopMarker())
	assert.Contains(t, h.Supervisor.Stopped, "demo.boot-killswitch.service")
	assert.NotContains(t, h.Supervisor.Stopped, "demo.boot-modules.service", "a step that was not running was stopped")
	assert.Equal(t, []string{"demo.boot-killswitch.service", "demo.boot-modules.service"}, stepUnits(h),
		"stop removed a step unit")

	_, err = ops.Start(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.NoFileExists(t, h.Paths.BootStopMarker())
}

// A step still running at this boot when stop comes is let finish, then
// stopped, so its effect ends with the product's rather than outlasting it.
func TestStopLetsAStepStillRunningFinishThenStopsIt(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	h.Deps.Sleep = func(context.Context, time.Duration) error { return nil }
	h.Supervisor.Activating["demo.boot-killswitch.service"] = 2

	_, err := ops.Stop(context.Background(), h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"demo.boot-killswitch.service"}, h.Supervisor.Stopped)
}

// A step that will not stop is a warning, not a failed stop: the product is
// down either way, and the marker keeps the step from the next boot.
func TestAStepThatWillNotStopWarnsAndTheStopStands(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	require.NoError(t, h.Supervisor.Start(ctx, "demo.boot-killswitch.service"))
	h.Supervisor.Fail["Stop"] = errors.New("the unit is masked")

	_, err := ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	assert.Contains(t, bootWarnings(h), "demo.boot-killswitch.service did not stop: the unit is masked; "+
		"`journalctl -u demo.boot-killswitch.service` says why")
	assert.FileExists(t, h.Paths.BootStopMarker())
}

// markerFirst is the supervisor with a check on every install: a step unit is
// never written while the stop marker it reads is missing, so no step written
// for an installation kept down runs at the next boot (decision 12).
type markerFirst struct {
	*fakes.Supervisor
	t      *testing.T
	marker string
}

func (m markerFirst) InstallUnits(ctx context.Context, units []ports.Unit, scope ports.EnableScope) error {
	for _, u := range units {
		if strings.Contains(u.Name, ".boot-") {
			assert.FileExists(m.t, m.marker, "%s was installed before the stop marker", u.Name)
		}
	}
	return m.Supervisor.InstallUnits(ctx, units, scope)
}

// An installation stopped before its step units were first written gets the
// marker with them: otherwise its steps would run at the next boot of an
// installation kept down (decision 12). `stop` itself reconciles the units now
// (RFC 0040 decision 20), so they are first written there; and a manager that
// wrote none at the stop gets them, marker first, from the next
// reconciliation.
func TestStepUnitsFirstWrittenWhileStoppedCarryTheMarker(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", twoBootSteps)
	h.Deps.Supervisor = markerFirst{h.Supervisor, t, h.Paths.BootStopMarker()}
	_, err := ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	require.Equal(t, []string{"demo.boot-killswitch.service", "demo.boot-modules.service"}, stepUnits(h))
	assert.FileExists(t, h.Paths.BootStopMarker())

	// As a manager that wrote no step unit at the stop left it.
	for _, unit := range stepUnits(h) {
		delete(h.Supervisor.Installed, unit)
	}
	require.NoError(t, os.RemoveAll(h.Paths.BootDir()))
	_, err = setSetting(t, h, false, map[string]string{"installation.domains": "a.test"})
	require.NoError(t, err)
	require.Equal(t, []string{"demo.boot-killswitch.service", "demo.boot-modules.service"}, stepUnits(h))
	assert.FileExists(t, h.Paths.BootStopMarker())
}

// A user installation has no system boot to run a step in, so a selection that
// would install one is refused, naming it (decision 4).
func TestAUserInstallationRefusesASelectionThatDeclaresAStep(t *testing.T) {
	h := userWithSteps(t, twoBootSteps)

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "a user installation cannot run")
	assert.Contains(t, err.Error(), "killswitch, modules")
}

// init refuses it too, in its plan and before it writes the installation.
func TestInitOfAUserInstallationRefusesAReleaseWhoseSelectionDeclaresAStep(t *testing.T) {
	ctx := context.Background()
	h := newHarnessAt(t, "demo", userLayout)
	h.setHookEnv()
	realIdentity(t, h)
	src := filepath.Join(t.TempDir(), "bundle-1.2.0")
	copyBundle(t, testBundlePath(t), src)
	retargetManifest(t, src, h.Root)
	declareSteps(t, src, twoBootSteps)
	opts := ops.InitOptions{Product: "demo", NoRecoveryKey: true, GenerateSecrets: true, ReleasePath: src}

	plan := opts
	plan.DryRun = true
	_, err := ops.Init(ctx, h.Deps, plan)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runs the boot steps modules under this selection")

	_, err = ops.Init(ctx, h.Deps, opts)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runs the boot steps modules under this selection")
	exists, err := h.Deps.State.InstallationExists(ctx)
	require.NoError(t, err)
	assert.False(t, exists, "the refused init left an installation")
}

// The profile change is refused before it is stored, not by the apply it runs:
// a user installation whose release declares a step only under a profile it has
// not selected runs, and keeps its profile when asked for that one.
func TestAUserInstallationRefusesTheProfileThatWouldInstallAStep(t *testing.T) {
	h := userWithSteps(t, `  - name: tunnel
    stage: before-services
    command: [hooks/boot-step]
    profiles: [external-db]
`)
	applyBaseline(t, h)
	before := installation(t, h).Profiles

	_, err := setSetting(t, h, false, map[string]string{"installation.profile": "external-db"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runs the boot steps tunnel under this selection")
	assert.Equal(t, before, installation(t, h).Profiles)
	assert.Empty(t, configRecords(t, h), "the refused change was journaled")
}

// This manager enforces hold-services, so a release declaring such a step is
// installed with its unit (decision 23).
func TestAHoldServicesStepIsInstalled(t *testing.T) {
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	assert.Equal(t, []string{"demo.boot-modules.service"}, stepUnits(h))
}

// A parameter change rewrites the steps' environment files, which a step
// reads at the next boot, and leaves their units alone (decision 8).
func TestAParameterChangeRewritesTheEnvironmentFile(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	before := string(h.Supervisor.Installed["demo.boot-killswitch.service"])

	_, err := ops.ConfigSet(context.Background(), h.Deps, ops.ConfigSetOptions{Set: map[string]string{"log_level": "debug"}})
	require.NoError(t, err)

	env, err := os.ReadFile(h.Paths.BootEnvFile("killswitch"))
	require.NoError(t, err)
	assert.Contains(t, string(env), `DEMO_PARAM_LOG_LEVEL="debug"`+"\n")
	assert.Equal(t, before, string(h.Supervisor.Installed["demo.boot-killswitch.service"]))

	// Only the files of step units present: a machine that manages no
	// units gets none for a step it never installed.
	h = withSteps(t, "demo", twoBootSteps)
	delete(h.Supervisor.Installed, "demo.service")
	applyBaseline(t, h)
	_, err = ops.ConfigSet(context.Background(), h.Deps, ops.ConfigSetOptions{Set: map[string]string{"log_level": "debug"}})
	require.NoError(t, err)
	assert.NoDirExists(t, h.Paths.BootDir())
}

// update --dry-run names each step it adds, drops or changes and its stage,
// and the update's summary says the ones it adds run at the next boot
// (decisions 2, 35 and 37).
func TestAnUpdateNamesTheStepsItAdds(t *testing.T) {
	ctx := context.Background()
	kept := `  - name: kept
    stage: before-network
    command: [hooks/boot-step]
`
	h := withSteps(t, "demo", kept+`  - name: modules
    stage: before-services
    command: [hooks/boot-step, modules]
    timeout: 20s
  - name: gone
    stage: before-services
    command: [hooks/boot-step]
`)
	applyBaseline(t, h)
	src := stageUpgradeSource(t, h)
	declareSteps(t, src, kept+twoBootSteps)

	plan, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src, Options: ops.Options{DryRun: true}})
	require.NoError(t, err)
	preview, ok := plan.Data.(map[string]any)["preview"].(ops.UpdatePreview)
	require.True(t, ok)
	assert.Equal(t, []ops.BootStepChange{
		{Name: "gone", Stage: domain.BootBeforeServices, Change: ops.ChangeRemoved},
		{Name: "killswitch", Stage: domain.BootBeforeNetwork, Change: ops.ChangeAdded},
		{Name: "modules", Stage: domain.BootBeforeServices, Change: ops.ChangeChanged},
	}, preview.BootSteps, "kept is declared the same, and is not listed")

	done, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	assert.Contains(t, done.Summary, "the boot step killswitch (before-network) runs at the next boot")
}

// A unit left on disk and disabled before the update that declares its step
// stays disabled, as an install keeps an existing unit's enablement, so the
// summary does not say that step runs at the next boot.
func TestAnUpdateClaimsNoStepWhoseUnitStaysDisabled(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", "  - name: modules\n    stage: before-services\n    command: [hooks/boot-step]\n")
	applyBaseline(t, h)
	h.Supervisor.Installed["demo.boot-killswitch.service"] = []byte("left")
	h.Supervisor.States["demo.boot-killswitch.service"] = ports.UnitState{
		Name: "demo.boot-killswitch.service", Loaded: true, Active: "inactive"}
	src := stageUpgradeSource(t, h)
	declareSteps(t, src, twoBootSteps)

	done, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	assert.Contains(t, stepUnits(h), "demo.boot-killswitch.service")
	assert.NotContains(t, done.Summary, "killswitch")
}

// On a machine that manages no units the update installs no step, so its
// summary says nothing runs; the warning says why.
func TestAnUpdateWithNoUnitsClaimsNoStep(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", "  - name: modules\n    stage: before-services\n    command: [hooks/boot-step]\n")
	delete(h.Supervisor.Installed, "demo.service")
	applyBaseline(t, h)
	src := stageUpgradeSource(t, h)
	declareSteps(t, src, twoBootSteps)

	done, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	assert.NotContains(t, done.Summary, "boot step")
	assert.Contains(t, bootWarnings(h), "the release's boot steps killswitch, modules are not installed")
}

// A machine whose own units are gone manages none (decision 32), so a step unit
// left from when it did is taken, rather than left to run at every boot with
// nothing reconciling it.
func TestAMachineThatManagesNoUnitsKeepsNoStepUnit(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	require.NotEmpty(t, stepUnits(h))
	for name := range h.Supervisor.Installed {
		if !strings.HasPrefix(name, "demo.boot-") {
			delete(h.Supervisor.Installed, name)
		}
	}
	src := stageUpgradeSource(t, h)
	declareSteps(t, src, twoBootSteps)

	_, err := ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	assert.Empty(t, stepUnits(h))
	assert.NoDirExists(t, h.Paths.BootDir())
	assert.Contains(t, bootWarnings(h), "the release's boot steps killswitch, modules are not installed")
}

// A step unit systemd cannot be asked about may be running: stop says so
// rather than reporting it stopped by saying nothing.
func TestAStepStopCannotAskAboutWarns(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	require.NoError(t, h.Supervisor.Start(ctx, "demo.boot-killswitch.service"))
	h.Supervisor.Fail["Status"] = errors.New("the bus is gone")

	_, err := ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	assert.Contains(t, bootWarnings(h), "demo.boot-killswitch.service could not be asked whether it runs: the bus is gone; "+
		"`systemctl stop demo.boot-killswitch.service` stops it")
}

// A parameter change whose step units cannot be listed says the files were not
// rewritten, as one that cannot write them does.
func TestAParameterChangeThatCannotListTheStepsWarns(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	h.Supervisor.Fail["BootStepUnits"] = errors.New("the unit directory is unreadable")

	_, err := ops.ConfigSet(context.Background(), h.Deps, ops.ConfigSetOptions{Set: map[string]string{"log_level": "debug"}})
	require.NoError(t, err)
	assert.Contains(t, bootWarnings(h), "the boot steps' environment files were not rewritten: the unit directory is unreadable")
}

// An update's plan compares each selected step as it renders, after the
// selected step before it: a step the selection leaves out changes nothing a
// selected one runs after (decision 35).
func TestAPlannedUpdateIgnoresAStepTheSelectionLeavesOut(t *testing.T) {
	h := withSteps(t, "demo", `  - name: tun
    stage: before-services
    command: [hooks/boot-step]
    profiles: [external-db]
  - name: modules
    stage: before-services
    command: [hooks/boot-step]
`)
	applyBaseline(t, h)
	src := stageUpgradeSource(t, h)
	declareSteps(t, src, `  - name: tunnel
    stage: before-services
    command: [hooks/boot-step]
    profiles: [external-db]
  - name: modules
    stage: before-services
    command: [hooks/boot-step]
`)
	plan, err := ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src, Options: ops.Options{DryRun: true}})
	require.NoError(t, err)
	preview, ok := plan.Data.(map[string]any)["preview"].(ops.UpdatePreview)
	require.True(t, ok)
	assert.Empty(t, preview.BootSteps)
}

// `release diff` lists each step added, dropped or declared differently
// between two bundles, over the whole manifest: no installation selects
// (decision 35).
func TestReleaseDiffListsTheBootSteps(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	src := stageUpgradeSource(t, h)
	declareSteps(t, src, `  - name: modules
    stage: before-services
    command: [hooks/boot-step]
    timeout: 20s
  - name: added
    stage: before-services
    command: [hooks/boot-step]
`)
	next, err := release.Load(src)
	require.NoError(t, err)

	diff, err := ops.DiffReleases(h.Release, next)
	require.NoError(t, err)
	kinds := map[string]ops.ChangeKind{}
	for _, c := range diff.Boot {
		kinds[c.Name] = c.Kind
	}
	assert.Equal(t, map[string]ops.ChangeKind{
		"killswitch": ops.ChangeRemoved, "modules": ops.ChangeChanged, "added": ops.ChangeAdded,
	}, kinds)
}
