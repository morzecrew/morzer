package suite

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// A machine an older manager set up has the units that manager wrote. The next
// apply or update rewrites them to what this one writes (RFC 0040 decision
// 13): the backup unit's `--unattended`, and the doctor timer a notify target
// already configured now wants (RFC 0043 decision 4).
func TestAnApplyReconcilesUnitsAnOlderManagerWrote(t *testing.T) {
	h := appliedHarness(t)
	ctx := context.Background()
	h.Supervisor.Present = true
	h.Deps.Supervisor = h.Supervisor
	units, err := h.Supervisor.Units(ports.UnitParams{Product: "demo"})
	require.NoError(t, err)
	require.NoError(t, h.Supervisor.InstallUnits(ctx, units, ports.EnableAll))

	// A target configured before the doctor timer existed: nothing has
	// reconciled the units since.
	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Notify.Targets = []domain.NotifyTargetConfig{{Name: "chat", URL: "https://hooks.example/morzer"}}
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
	require.NotContains(t, h.Supervisor.Installed, "demo-doctor.timer")

	_, err = ops.Apply(ctx, h.Deps, ops.Options{DryRun: true})
	require.NoError(t, err)
	assert.NotContains(t, h.Supervisor.Installed, "demo-doctor.timer", "a dry run reconciled the units")

	// Boot's apply runs inside the product's own unit, and leaves them.
	_, err = ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	require.NoError(t, err)
	assert.NotContains(t, h.Supervisor.Installed, "demo-doctor.timer", "the boot-time apply reconciled the units")

	_, err = ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Contains(t, h.Supervisor.Installed, "demo-doctor.timer", "the apply left the units as the older manager wrote them")
}

// An update reconciles them as an apply does.
func TestAnUpdateReconcilesUnitsAnOlderManagerWrote(t *testing.T) {
	h, _, _, _ := followingHarnessWith(t, recoverableUpdate)
	h.setHookEnv()
	applyBaseline(t, h)
	ctx := context.Background()
	h.Supervisor.Present = true
	h.Deps.Supervisor = h.Supervisor
	units, err := h.Supervisor.Units(ports.UnitParams{Product: "demo"})
	require.NoError(t, err)
	require.NoError(t, h.Supervisor.InstallUnits(ctx, units, ports.EnableAll))
	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Notify.Targets = []domain.NotifyTargetConfig{{Name: "chat", URL: "https://hooks.example/morzer"}}
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))

	_, err = ops.RunUnattended(ctx, h.Deps, ops.UnattendedOptions{})
	require.NoError(t, err)
	candidate, err := h.Deps.State.UpdateCandidate(ctx)
	require.NoError(t, err)
	_, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{To: candidate.Version.String()})
	require.NoError(t, err)
	assert.Contains(t, h.Supervisor.Installed, "demo-doctor.timer", "the update left the units as the older manager wrote them")
}

// A product stopped before its manager learned a unit change kept the old
// units for the whole stop: apply and update refuse while stopped, and start
// ends the stop (#580). The stop itself rewrites them, with the templates of
// the manager running it, and leaves the product's own service unstarted.
func TestAStopReconcilesUnitsAnOlderManagerWrote(t *testing.T) {
	h := appliedHarness(t)
	ctx := context.Background()
	h.Supervisor.Present = true
	h.Deps.Supervisor = h.Supervisor
	units, err := h.Supervisor.Units(ports.UnitParams{Product: "demo"})
	require.NoError(t, err)
	require.NoError(t, h.Supervisor.InstallUnits(ctx, units, ports.EnableAll))
	h.Supervisor.Installed["demo-backup.service"] = []byte("# written by an older manager\n")
	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Notify.Targets = []domain.NotifyTargetConfig{{Name: "chat", URL: "https://hooks.example/morzer"}}
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))

	_, err = ops.Stop(ctx, h.Deps, ops.StopOptions{Options: ops.Options{DryRun: true}})
	require.NoError(t, err)
	assert.NotContains(t, h.Supervisor.Installed, "demo-doctor.timer", "a dry run reconciled the units")

	_, err = ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	assert.Contains(t, h.Supervisor.Installed, "demo-doctor.timer", "the stop left the units as the older manager wrote them")
	assert.Equal(t, "# fake unit for demo\n", string(h.Supervisor.Installed["demo-backup.service"]))
	assert.NotEqual(t, "active", h.Supervisor.States["demo.service"].Active, "the stop started the product's service")
}

// doctor names a unit whose contents differ from what this manager writes,
// whatever left it so: a manager replaced during a stop, a package, a hand
// edit (#580).
func TestDoctorNamesAUnitThatDiffersFromWhatThisManagerWrites(t *testing.T) {
	h := appliedHarness(t)
	ctx := context.Background()
	h.Supervisor.Present = true
	h.Deps.Supervisor = h.Supervisor
	units, err := h.Supervisor.Units(ports.UnitParams{Product: "demo"})
	require.NoError(t, err)
	require.NoError(t, h.Supervisor.InstallUnits(ctx, units, ports.EnableAll))

	report, err := ops.Doctor(ctx, h.Deps)
	require.NoError(t, err)
	got := findResult(t, report, "system.units")
	require.Equal(t, "ok", got.Status, "%s", got.Message)

	h.Supervisor.Installed["demo-backup.service"] = []byte("# written by an older manager\n")
	report, err = ops.Doctor(ctx, h.Deps)
	require.NoError(t, err)
	got = findResult(t, report, "system.units")
	assert.Equal(t, "warn", got.Status)
	assert.Contains(t, got.Message, "demo-backup.service: differs from what this manager writes")
	assert.Equal(t, "run `morzer apply`, which rewrites them", got.Remedy,
		"a unit that only differs needs no repair that re-enables what an operator switched off")

	_, err = ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	h.Supervisor.Installed["demo-backup.service"] = []byte("# written by an older manager\n")
	report, err = ops.Doctor(ctx, h.Deps)
	require.NoError(t, err)
	got = findResult(t, report, "system.units")
	assert.Contains(t, got.Remedy, "`morzer stop` again", "apply refuses while the product is stopped")
}

// systemd keeps a unit loaded after its file is deleted, until the next
// daemon-reload, so a unit the supervisor still reports is missing all the
// same when its file is gone.
func TestDoctorNamesAUnitWhoseFileIsGoneThoughItIsLoaded(t *testing.T) {
	h := appliedHarness(t)
	ctx := context.Background()
	h.Supervisor.Present = true
	h.Deps.Supervisor = h.Supervisor
	units, err := h.Supervisor.Units(ports.UnitParams{Product: "demo"})
	require.NoError(t, err)
	require.NoError(t, h.Supervisor.InstallUnits(ctx, units, ports.EnableAll))
	delete(h.Supervisor.Installed, "demo-backup.timer")
	require.True(t, h.Supervisor.States["demo-backup.timer"].Loaded)

	report, err := ops.Doctor(ctx, h.Deps)
	require.NoError(t, err)
	got := findResult(t, report, "system.units")
	assert.Equal(t, "warn", got.Status)
	assert.Contains(t, got.Message, "demo-backup.timer: not installed")
}
