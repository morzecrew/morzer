package suite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// hold-services, the startup hold, doctor's system.boot-steps and a step's
// undo (RFC 0075 §5.4, §5.7, decisions 9, 13 and 23).

// holdStep is modules at before-services, holding the services while it has
// failed at this boot.
const holdStep = `  - name: modules
    stage: before-services
    command: [hooks/boot-step, modules]
    on_failure: hold-services
`

// failAtBoot leaves a step unit failed, as systemd does when its run fails.
func failAtBoot(h *harness, unit string) {
	state := h.Supervisor.States[unit]
	state.Active, state.Sub = "failed", "failed"
	h.Supervisor.States[unit] = state
}

// resetFailed is `systemctl reset-failed`: the unit is inactive, not run.
func resetFailed(h *harness, unit string) {
	state := h.Supervisor.States[unit]
	state.Active, state.Sub = "inactive", "dead"
	h.Supervisor.States[unit] = state
}

// The boot job asks for each hold-services step of the applied selection
// before it brings anything up, and exits 12 naming the one that failed at this
// boot, which RestartPreventExitStatus=12 keeps from looping.
func TestAFailedHoldStepHoldsTheStartAtBoot(t *testing.T) {
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	failAtBoot(h, "demo.boot-modules.service")
	h.Runtime.Calls = nil

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{Startup: true})
	require.Error(t, err)
	assert.Equal(t, domain.ExitManualIntervention, domain.ExitCode(err), err.Error())
	assert.Contains(t, err.Error(), "boot step modules failed at this boot")
	hint := domain.AsError(err).Hint
	assert.Contains(t, hint, "`journalctl -b -u demo.boot-modules.service`")
	// The boot job run again is what brings the services up and clears its
	// own failure, where `morzer apply` left it failed (#611).
	assert.Contains(t, hint, "then `systemctl restart demo.service` brings the services up and clears the boot job's failure")
	assert.NotContains(t, hint, "morzer apply")
	assert.Empty(t, h.Runtime.CallsMatching("Up"), "the services were brought up")
}

// runningServices are the services the fake engine has running.
func runningServices(h *harness) []string {
	var out []string
	for name, s := range h.Runtime.Services {
		if s.State == "running" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// The engine starts a service whose restart policy says so as it starts,
// before the step runs, and nothing stops the project at shutdown: on #611's
// hosts the database was up through the hold. So the boot job takes down what
// the engine started before it exits 12. It records no stop, since a hold is
// not an operator's, and the remedies bring the services back (RFC 0075 row
// 64). The baseline's running services are what the engine restarted at boot.
func TestAHoldAtBootTakesDownWhatTheEngineStarted(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	require.NotEmpty(t, runningServices(h), "the fixture runs no service to take down")
	failAtBoot(h, "demo.boot-modules.service")
	h.Runtime.Calls = nil

	_, err := ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	require.Error(t, err)
	assert.Equal(t, domain.ExitManualIntervention, domain.ExitCode(err), err.Error())
	assert.Contains(t, err.Error(), "boot step modules failed at this boot, and holds the services of demo, which are stopped")
	assert.Contains(t, domain.AsError(err).Hint, "`systemctl reset-failed demo.boot-modules.service`")
	assert.Empty(t, runningServices(h), "services still ran after the boot job exited 12 for the hold of boot step modules")
	assert.Contains(t, h.Runtime.CallsMatching("Stop"), "Stop:", "the boot job did not take the services down for the hold")
	assert.Empty(t, h.Runtime.CallsMatching("Up"), "the services were brought up")

	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Nil(t, inst.Stopped, "the hold's take-down recorded an operator's stop")
	assert.NoFileExists(t, h.Deps.Paths.BootStopMarker(), "the hold's take-down wrote the stop marker")

	// reset-failed, then the boot job run again.
	resetFailed(h, "demo.boot-modules.service")
	_, err = ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	require.NoError(t, err)
	assert.NotEmpty(t, runningServices(h), "the remedy did not bring the services back")
}

// A take-down that fails leaves the services up, and the boot job still exits
// 12, naming the hold and the stop that failed: any other status has systemd
// start it again in 30 seconds. An interrupted stop too, which would otherwise
// exit as an interruption.
func TestAHoldAtBootWhoseTakeDownFailsStillExits12NamingBoth(t *testing.T) {
	for name, cause := range map[string]*domain.Error{
		"the engine refuses": domain.RuntimeError(errors.New("exit status 1"), "cannot stop services"),
		"interrupted":        domain.Interrupted("interrupted while stopping services"),
	} {
		t.Run(name, func(t *testing.T) {
			h := withSteps(t, "demo", holdStep)
			applyBaseline(t, h)
			failAtBoot(h, "demo.boot-modules.service")
			h.Runtime.Calls = nil
			h.Runtime.Fail["Stop"] = cause

			_, err := ops.Apply(context.Background(), h.Deps, ops.Options{Startup: true})
			require.Error(t, err)
			assert.Equal(t, domain.ExitManualIntervention, domain.ExitCode(err), err.Error())
			msg := domain.AsError(err).Message
			assert.Contains(t, msg, "boot step modules failed at this boot, and holds the services of demo")
			assert.Contains(t, msg, "its services could not be taken down: "+cause.Message)
			assert.Contains(t, domain.AsError(err).Hint, "`morzer status` shows which still run")
			assert.NotEmpty(t, h.Runtime.CallsMatching("Stop"), "the take-down for the hold was not tried")
		})
	}
}

// A selection the release does not declare, as an import with --force records
// unchecked (row 62), names no services to stop: the take-down fails, and the
// boot job exits 12 saying so, rather than stopping nothing and saying it had.
func TestAHoldAtBootUnderAnUndeclaredSelectionSaysTheTakeDownFailed(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	failAtBoot(h, "demo.boot-modules.service")
	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Profiles = []string{"imported-unchecked"}
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
	h.Runtime.Calls = nil

	_, err = ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	require.Error(t, err)
	assert.Equal(t, domain.ExitManualIntervention, domain.ExitCode(err), err.Error())
	msg := domain.AsError(err).Message
	assert.Contains(t, msg, "boot step modules failed at this boot, and holds the services of demo")
	assert.Contains(t, msg, "its services could not be taken down", "the hold's take-down said nothing of its failure")
	assert.Empty(t, h.Runtime.CallsMatching("Stop"), "the hold stopped services with a configuration it could not compute")
}

// A dry run changes nothing, at boot as anywhere: it says the hold stops the
// start, and takes nothing down.
func TestADryRunAtBootTakesNothingDown(t *testing.T) {
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	failAtBoot(h, "demo.boot-modules.service")
	h.Runtime.Calls = nil

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{Startup: true, DryRun: true})
	require.Error(t, err)
	assert.Equal(t, domain.ExitManualIntervention, domain.ExitCode(err), err.Error())
	assert.Contains(t, err.Error(), "boot step modules failed at this boot")
	assert.Empty(t, h.Runtime.CallsMatching("Stop"), "a dry run at boot took the services down")
	assert.NotEmpty(t, runningServices(h), "a dry run at boot stopped a service")
}

// Found under the lock, after the check before it passed, the hold at boot
// takes the services down there too.
func TestAHoldFoundUnderTheLockAtBootTakesTheServicesDown(t *testing.T) {
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	h.Runtime.Calls = nil
	h.Locker.BeforeAcquire = func() {
		h.Locker.BeforeAcquire = nil
		failAtBoot(h, "demo.boot-modules.service")
	}

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{Startup: true})
	require.Error(t, err)
	assert.Equal(t, domain.ExitManualIntervention, domain.ExitCode(err), err.Error())
	assert.Contains(t, err.Error(), "boot step modules failed at this boot")
	assert.Contains(t, h.Runtime.CallsMatching("Stop"), "Stop:", "the hold found under the lock took nothing down")
	assert.Empty(t, runningServices(h), "services still ran after the hold found under the lock")
}

// An operator's recovery that lands while the boot job waits for the lock is
// never undone: the take-down is made under the lock, once the hold has been
// asked again, so a hold released meanwhile takes nothing down and the boot
// job brings the services up (RFC 0075 row 69).
func TestAHoldReleasedWhileTheBootJobWaitsTakesNothingDown(t *testing.T) {
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	failAtBoot(h, "demo.boot-modules.service")
	h.Runtime.Calls = nil
	h.Locker.BeforeAcquire = func() {
		h.Locker.BeforeAcquire = nil
		resetFailed(h, "demo.boot-modules.service")
	}

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{Startup: true})
	require.NoError(t, err, "the boot job refused a hold released while it waited for the lock")
	assert.Empty(t, h.Runtime.CallsMatching("Stop"), "the boot job took down services an operator's recovery brought up")
	assert.NotEmpty(t, runningServices(h), "no service runs after the hold was released")
}

// An operator's apply and start refuse while the unit is failed, naming both
// remedies, and go ahead once it is not: restarted, or reset to go on without
// the step at this boot.
func TestAnOperatorsApplyRefusesWhileAHoldStepHasFailed(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	failAtBoot(h, "demo.boot-modules.service")
	h.Runtime.Calls = nil

	_, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrPreflight), err.Error())
	hint := domain.AsError(err).Hint
	assert.Contains(t, hint, "`systemctl restart demo.boot-modules.service`")
	assert.Contains(t, hint, "`systemctl reset-failed demo.boot-modules.service`")
	assert.Contains(t, hint, "then `systemctl restart demo.service` brings the services up")
	// The operator's refusal takes nothing down: the boot job did, at boot.
	assert.Empty(t, h.Runtime.CallsMatching("Stop"), "an operator's apply refused for the hold took the services down")
	assert.NotEmpty(t, runningServices(h), "an operator's apply refused for the hold stopped a service")

	resetFailed(h, "demo.boot-modules.service")
	applyBaseline(t, h)
}

// A hold step restarted while an apply waits for the lock, and failed, holds
// that apply too: the check is made again once the lock is held.
func TestAHoldStepThatFailsWhileApplyWaitsHoldsIt(t *testing.T) {
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	h.Runtime.Calls = nil
	h.Locker.BeforeAcquire = func() {
		h.Locker.BeforeAcquire = nil
		failAtBoot(h, "demo.boot-modules.service")
	}

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrPreflight), err.Error())
	assert.Contains(t, err.Error(), "boot step modules failed at this boot")
	assert.Empty(t, h.Runtime.CallsMatching("Up"), "the services were brought up past the hold")
}

// A broken step never blocks the update that fixes it: the update refuses
// while the running release's hold step has failed, and goes through after
// reset-failed. A step the update adds has not run, and holds nothing.
func TestAnUpdateGoesThroughAfterResetFailed(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	failAtBoot(h, "demo.boot-modules.service")
	src := stageUpgradeSource(t, h)
	declareSteps(t, src, holdStep+`  - name: added
    stage: before-services
    command: [hooks/boot-step]
    on_failure: hold-services
`)

	_, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrPreflight), err.Error())

	resetFailed(h, "demo.boot-modules.service")
	_, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	require.Contains(t, stepUnits(h), "demo.boot-added.service")

	_, err = ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	require.NoError(t, err, "a step not yet run held the start at boot")
}

// A rollback re-applies the previous release and starts its services, so it is
// refused while the running release's hold step has failed, as an update is,
// and goes through after reset-failed (RFC 0075 decision 23).
func TestARollbackRefusesWhileAHoldStepHasFailed(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	src := stageUpgradeSource(t, h)
	declareSteps(t, src, holdStep)
	_, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	setSchema(t, h, 12) // what 1.2.0 can still read, so only the hold refuses
	failAtBoot(h, "demo.boot-modules.service")
	h.Runtime.Calls = nil

	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.Error(t, err, "a rollback brought the services up past the hold")
	assert.True(t, errors.Is(err, domain.ErrPreflight), err.Error())
	assert.Contains(t, err.Error(), "boot step modules failed at this boot")
	assert.Empty(t, h.Runtime.CallsMatching("Up"), "the services were brought up past the hold")

	resetFailed(h, "demo.boot-modules.service")
	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.NoError(t, err)
}

// A step an operator restarted is still running, and may yet fail: it holds
// the services until it has finished, rather than letting an operation that
// started meanwhile bring them up before it does.
func TestAHoldStepStillRunningHoldsTheServices(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	unit := "demo.boot-modules.service"
	resetFailed(h, unit)
	h.Supervisor.Activating[unit] = 1000
	h.Runtime.Calls = nil

	_, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.Error(t, err, "an apply brought the services up while the hold step ran")
	assert.True(t, errors.Is(err, domain.ErrPreflight), err.Error())
	assert.Contains(t, err.Error(), "boot step modules is activating")
	assert.Empty(t, h.Runtime.CallsMatching("Up"), "the services were brought up while the hold step ran")

	// The boot job waits for it too, and takes nothing down: the step may
	// yet succeed, and only a failed one holds the services down (row 64).
	_, err = ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	require.Error(t, err, "the boot job brought the services up while the hold step ran")
	assert.True(t, errors.Is(err, domain.ErrPreflight), err.Error())
	assert.Empty(t, h.Runtime.CallsMatching("Stop"), "the boot job took the services down while the hold step modules ran")

	h.Supervisor.Activating[unit] = 0
	applyBaseline(t, h)
}

// An import with --force records profiles unchecked, so the running release
// may not declare the selection a rollback goes back to. The hold check reads
// the running release's steps without refusing that selection: rollback is the
// way back to a release that declares it.
func TestARollbackChecksTheHoldUnderASelectionTheRunningReleaseDoesNotDeclare(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	src := stageUpgradeSource(t, h)
	declareSteps(t, src, holdStep)
	manifest := filepath.Join(src, "manifest.yaml")
	raw, err := os.ReadFile(manifest)
	require.NoError(t, err)
	dropped := strings.Replace(string(raw), "      external-db: [compose/compose.external-db.yaml]\n", "", 1)
	require.NotEqual(t, string(raw), dropped, "the fixture no longer declares external-db")
	require.NoError(t, os.WriteFile(manifest, []byte(dropped), 0o644))
	_, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	setSchema(t, h, 12)
	imported := func(profiles ...string) {
		inst, err := h.Deps.State.LoadInstallation(ctx)
		require.NoError(t, err)
		inst.Profiles = profiles
		require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
	}
	imported("external-db")

	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.NoError(t, err, "the hold check refused a selection the release rolled back to declares")

	// And a failed hold step still holds under it.
	imported()
	_, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	setSchema(t, h, 12)
	imported("external-db")
	failAtBoot(h, "demo.boot-modules.service")
	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.Error(t, err, "a rollback brought the services up past the hold")
	assert.Contains(t, err.Error(), "boot step modules failed at this boot")
}

// A restart re-creates the services it names, which starts one the hold keeps
// down, so it is refused as an update is.
func TestARestartRefusesWhileAHoldStepHasFailed(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	failAtBoot(h, "demo.boot-modules.service")
	h.Runtime.Calls = nil

	_, err := ops.Restart(ctx, h.Deps, ops.RestartOptions{Services: []string{"app"}})
	require.Error(t, err, "a restart brought a service up past the hold")
	assert.True(t, errors.Is(err, domain.ErrPreflight), err.Error())
	assert.Contains(t, err.Error(), "boot step modules failed at this boot")
	assert.Empty(t, h.Runtime.CallsMatching("Up"), "a service was brought up past the hold")

	resetFailed(h, "demo.boot-modules.service")
	_, err = ops.Restart(ctx, h.Deps, ops.RestartOptions{Services: []string{"app"}})
	require.NoError(t, err)
}

// A continue step that failed holds nothing: doctor warns of it instead.
func TestAFailedContinueStepHoldsNothing(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	failAtBoot(h, "demo.boot-modules.service")

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{Startup: true})
	require.NoError(t, err)
	applyBaseline(t, h)
}

// A step's undo reaches its unit (decision 13).
func TestAStepsUndoIsInItsUnit(t *testing.T) {
	h := withSteps(t, "demo", `  - name: killswitch
    stage: before-network
    command: [hooks/boot-step, on]
    undo: [hooks/boot-step, off]
`)
	applyBaseline(t, h)
	assert.Contains(t, string(h.Supervisor.Installed["demo.boot-killswitch.service"]), "undo=hooks/boot-step off\n")
}

// systemd runs a step's undo when morzer stops its unit to remove it, and
// RemoveUnits ignores what the stop returns, so the unit's state after the stop
// is read: an undo that failed leaves it failed, and is reported naming the
// step and its journal. The unit still goes, and what the step did stays until
// the next boot. One whose undo succeeds is not reported, nor one that failed
// at boot, which ran its undo then.
func TestAnUndoThatFailsWhenItsStepIsRemovedWarns(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	require.NoError(t, h.Supervisor.Start(ctx, "demo.boot-killswitch.service"))
	h.Supervisor.UndoFails["demo.boot-killswitch.service"] = true

	_, err := setSetting(t, h, false, map[string]string{"installation.profile": "external-db"})
	require.NoError(t, err)
	assert.NotContains(t, stepUnits(h), "demo.boot-killswitch.service")
	assert.Contains(t, bootWarnings(h), "the undo of boot step killswitch failed when its unit stopped, "+
		"so what it did stays until the next boot; `journalctl -u demo.boot-killswitch.service` says why")
	assert.Contains(t, h.Supervisor.Stopped, "demo.boot-killswitch.service", "the unit was not stopped before it went")

	// An undo that succeeds is not reported.
	h = withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	require.NoError(t, h.Supervisor.Start(ctx, "demo.boot-killswitch.service"))
	_, err = setSetting(t, h, false, map[string]string{"installation.profile": "external-db"})
	require.NoError(t, err)
	assert.Contains(t, h.Supervisor.Stopped, "demo.boot-killswitch.service")
	assert.NotContains(t, bootWarnings(h), "the undo of boot step killswitch failed")

	// Failed at boot: its undo ran then.
	h = withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	failAtBoot(h, "demo.boot-killswitch.service")
	_, err = setSetting(t, h, false, map[string]string{"installation.profile": "external-db"})
	require.NoError(t, err)
	assert.NotContains(t, bootWarnings(h), "the undo of boot step killswitch failed")

	// One that cannot be asked about is said: a failed undo would go unsaid.
	h = withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	require.NoError(t, h.Supervisor.Start(ctx, "demo.boot-killswitch.service"))
	h.Supervisor.Fail["Status"] = errors.New("the bus is gone")
	_, err = setSetting(t, h, false, map[string]string{"installation.profile": "external-db"})
	require.NoError(t, err)
	assert.Contains(t, bootWarnings(h), "demo.boot-killswitch.service could not be asked whether it runs before it "+
		"was removed: the bus is gone; `journalctl -u demo.boot-killswitch.service` says whether its undo ran")
}

// stop runs the undo of each step it stops, and says when one fails. The step
// is then failed, so start refuses it as a hold until it is restarted or reset:
// its effect may still be in force (.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075.md).
func TestAnUndoThatFailsOnStopWarnsAndAHoldStepThenHoldsStart(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	require.NoError(t, h.Supervisor.Start(ctx, "demo.boot-modules.service"))
	h.Supervisor.UndoFails["demo.boot-modules.service"] = true

	_, err := ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	assert.Contains(t, bootWarnings(h), "the undo of boot step modules failed when its unit stopped")

	_, err = ops.Start(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrPreflight), err.Error())
	// Stopped, the boot job leaves the product down, so running it again is
	// no remedy here: `start` is.
	hint := domain.AsError(err).Hint
	assert.Contains(t, hint, "`systemctl reset-failed demo.boot-modules.service`")
	assert.NotContains(t, hint, "systemctl restart demo.service", "the hold's remedy named the boot job while stopped")
}

// doctor's system.boot-steps reports each state §5.7 names, failing only for a
// hold step failed at this boot, and naming the step, its stage and its unit.
func TestDoctorReportsEachStateOfTheBootSteps(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		steps  string
		setup  func(*harness)
		status events.CheckStatus
		want   string
		remedy string
	}{
		"in force": {twoBootSteps, func(h *harness) {
			for _, unit := range []string{"demo.boot-killswitch.service", "demo.boot-modules.service"} {
				require.NoError(t, h.Supervisor.Start(ctx, unit))
			}
		}, events.CheckOK, "2 boot step(s) installed", ""},
		"a hold step failed": {holdStep, func(h *harness) { failAtBoot(h, "demo.boot-modules.service") },
			events.CheckFail, "boot step modules (before-services, demo.boot-modules.service): failed at this boot, and holds the services",
			"`systemctl reset-failed demo.boot-modules.service` goes on without it at this boot; " +
				"then `systemctl restart demo.service` brings the services up"},
		"a continue step failed": {twoBootSteps, func(h *harness) { failAtBoot(h, "demo.boot-modules.service") },
			events.CheckWarn, "boot step modules (before-services, demo.boot-modules.service): failed at this boot",
			"`journalctl -b -u <unit>`"},
		"missing": {twoBootSteps, func(h *harness) { delete(h.Supervisor.Installed, "demo.boot-killswitch.service") },
			events.CheckWarn, "boot step killswitch (before-network, demo.boot-killswitch.service): not installed",
			"`morzer init --repair --install-units`"},
		"disabled": {twoBootSteps, func(h *harness) {
			require.NoError(t, h.Supervisor.Disable(ctx, "demo.boot-killswitch.service"))
		}, events.CheckWarn, "boot step killswitch (before-network, demo.boot-killswitch.service): not enabled",
			"`morzer init --repair --install-units`"},
		"stale": {twoBootSteps, func(h *harness) {
			h.Supervisor.Installed["demo.boot-killswitch.service"] = []byte("written by hand\n")
		}, events.CheckWarn, "boot step killswitch (before-network, demo.boot-killswitch.service): differs from what the applied release renders",
			"`morzer init --repair --install-units`"},
		"an orphan": {twoBootSteps, func(h *harness) {
			h.Supervisor.Installed["demo.boot-gone.service"] = []byte("[Unit]\n")
		}, events.CheckWarn, "demo.boot-gone.service: no step the applied release declares wants it",
			"`morzer init --repair --install-units`"},
		"not yet run": {twoBootSteps, func(*harness) {}, events.CheckWarn,
			"boot step killswitch (before-network, demo.boot-killswitch.service): has not run at this boot; it runs at the next",
			"a reboot"},
	} {
		t.Run(name, func(t *testing.T) {
			h := withSteps(t, "demo", tc.steps)
			applyBaseline(t, h)
			tc.setup(h)
			got := doctorCheck(t, h, "system.boot-steps")
			assert.Equal(t, tc.status, got.Status, got.Message)
			assert.Contains(t, got.Message, tc.want)
			assert.Contains(t, got.Remedy, tc.remedy)
		})
	}
}

// A stopped installation's steps are skipped at boot by the marker, so not
// having run is what stop asked for, not a warning.
func TestDoctorDoesNotReportStepsAStopSkipped(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	_, err := ops.Stop(context.Background(), h.Deps, ops.StopOptions{})
	require.NoError(t, err)

	got := doctorCheck(t, h, "system.boot-steps")
	assert.Equal(t, events.CheckOK, got.Status, got.Message)
}

// A machine that manages no units: the steps are not installed, and doctor
// says so as apply does (decision 32). A tree under --root, as the suite's
// is, runs none, and doctor says that, as system.units does (#858); ops' own
// tests read the machine's tree with no systemd running. A release with no
// step has nothing to report.
func TestDoctorSaysTheStepsAreNotInstalledWhereNoUnitsAre(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	h.Supervisor.Present = false
	applyBaseline(t, h)
	got := doctorCheck(t, h, "system.boot-steps")
	assert.Equal(t, events.CheckOK, got.Status, got.Message)
	assert.Equal(t, "a tree under --root runs none of the release's boot steps, killswitch, modules: "+
		"systemd would run them as root, and only the machine's tree is protected for that", got.Message)

	h = withSteps(t, "demo", twoBootSteps)
	delete(h.Supervisor.Installed, "demo.service")
	applyBaseline(t, h)
	got = doctorCheck(t, h, "system.boot-steps")
	assert.Equal(t, events.CheckWarn, got.Status, got.Message)
	assert.Contains(t, got.Message, "the release's boot steps killswitch, modules are not installed")

	plain := newHarness(t)
	plain.Deps.Supervisor = plain.Supervisor
	plain.install()
	plain.setHookEnv()
	applyBaseline(t, plain)
	got = doctorCheck(t, plain, "system.boot-steps")
	assert.Equal(t, events.CheckOK, got.Status, got.Message)
	assert.Contains(t, got.Message, "the release declares no boot step")
}

// A step unit left on a machine that manages no other unit runs at every boot,
// so doctor names it rather than saying only that none is installed.
func TestDoctorNamesAStepUnitLeftWhereNoUnitsAre(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	delete(h.Supervisor.Installed, "demo.service")
	applyBaseline(t, h)
	h.Supervisor.Installed["demo.boot-old.service"] = []byte("left")
	got := doctorCheck(t, h, "system.boot-steps")
	assert.Equal(t, events.CheckWarn, got.Status, got.Message)
	assert.Contains(t, got.Message, "demo.boot-old.service: no step the applied release declares wants it")
}

// What doctor cannot read or render it says, rather than calling an unreadable
// unit missing or passing one it had nothing to compare with.
func TestDoctorSaysWhatItCouldNotReadOrRender(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	h.Supervisor.Fail["BootStepUnit"] = errors.New("permission denied")
	got := doctorCheck(t, h, "system.boot-steps")
	assert.Equal(t, events.CheckWarn, got.Status, got.Message)
	assert.Contains(t, got.Message, "boot step killswitch (before-network, demo.boot-killswitch.service): cannot read its unit: permission denied")
	assert.NotContains(t, got.Message, "not installed")

	h = withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	h.Supervisor.Fail["Units"] = errors.New("template broke")
	got = doctorCheck(t, h, "system.boot-steps")
	assert.Equal(t, events.CheckWarn, got.Status, got.Message)
	assert.Contains(t, got.Message, "cannot render what the applied release writes: template broke")
}

// A before-network step on a host whose initrd brings up the network starts
// after the interface is up (§9), which doctor warns of with the opt-out.
func TestDoctorWarnsOfAnInitrdThatBringsUpTheNetwork(t *testing.T) {
	ctx := context.Background()
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	for _, unit := range stepUnits(h) {
		require.NoError(t, h.Supervisor.Start(ctx, unit))
	}
	h.Deps.InitrdNetwork = func(context.Context) string { return "the kernel command line sets rd.neednet=1" }

	got := doctorCheck(t, h, "system.boot-steps")
	assert.Equal(t, events.CheckWarn, got.Status, got.Message)
	assert.Contains(t, got.Message, "boot step killswitch (before-network, demo.boot-killswitch.service): "+
		"the initrd brings up the network before it runs (the kernel command line sets rd.neednet=1)")
	assert.Contains(t, got.Remedy, "10-no-network.conf")
	// A plain `dracut -f` rebuilds Ubuntu's generic initrd as a host-only one,
	// without lvm, crypt or mdraid (#611).
	assert.Contains(t, got.Remedy, "`dracut -f --no-hostonly`")

	// No before-network step, nothing to warn of.
	h = withSteps(t, "demo", holdStep)
	applyBaseline(t, h)
	require.NoError(t, h.Supervisor.Start(ctx, "demo.boot-modules.service"))
	h.Deps.InitrdNetwork = func(context.Context) string { return "the kernel command line sets rd.neednet=1" }
	assert.Equal(t, events.CheckOK, doctorCheck(t, h, "system.boot-steps").Status)
}

// Boot steps run on Linux alone, so doctor asks about them nowhere else
// (RFC 0079 §5.9).
func TestDoctorAsksAboutBootStepsOnLinuxAlone(t *testing.T) {
	h := withSteps(t, "demo", twoBootSteps)
	applyBaseline(t, h)
	for _, platform := range []string{"windows", "darwin"} {
		h.Deps.Platform = platform
		report, err := ops.Doctor(context.Background(), h.Deps)
		require.NoError(t, err)
		for _, r := range report.Results {
			assert.NotEqual(t, "system.boot-steps", r.ID, platform)
		}
	}
}
