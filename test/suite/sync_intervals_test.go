package suite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/supervisor/systemd"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// intervalsRig is a sync rig whose machine allows a document's intervals,
// publishes a fleet row, and runs the real systemd adapter over a unit
// directory of its own, so each assertion about a timer reads its file.
func intervalsRig(t *testing.T) (*syncRig, string) {
	t.Helper()
	ctx := context.Background()
	r := newSyncRig(t)
	r.inst = installation(t, r.h)
	r.inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "file://" + filepath.Join(t.TempDir(), "backups")}}
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, r.inst))
	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.allow_intervals": "bounded"}))

	unitDir := t.TempDir()
	r.h.Deps.Supervisor = availableSupervisor{Supervisor: systemd.New(fakes.NewScripted(), systemd.WithUnitDir(unitDir))}
	units, err := r.h.Deps.Supervisor.Units(ports.UnitParams{Product: r.inst.Product, SyncTimer: true, FleetTimer: true})
	require.NoError(t, err)
	require.NoError(t, r.h.Deps.Supervisor.InstallUnits(ctx, units, ports.EnableAll))
	return r, unitDir
}

// timer reads one installed timer's file.
func timer(t *testing.T, unitDir, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(unitDir, name))
	require.NoError(t, err)
	return string(body)
}

// A document sets the sync and fleet intervals within the machine's bounds:
// the timers are rewritten after the state, the operation runs with the
// record step alone and says what it put in force and what it held to a
// bound, and a later document without the sections hands them back (RFC
// 0070 §5.5, decisions 7 and 11, .telltale/specs/0070-a-desired-state-document-sets-how-often-a-machine-syncs-and-reports/logs/rfc-0070-intervals.md U1).
func TestADocumentSetsTheIntervalsWithinTheBounds(t *testing.T) {
	r, unitDir := intervalsRig(t)

	r.publish(t, 1, "sync:\n  interval: 2m\nfleet:\n  interval: 30s\n")

	// A dry run says what it would put in force, and changes nothing
	// (decision 14).
	plan, err := ops.SyncNow(context.Background(), r.h.Deps, ops.SyncOptions{Options: ops.Options{DryRun: true}})
	require.NoError(t, err)
	assert.Contains(t, plan.Summary(), "would put sync.interval, fleet.interval from the document in force, "+
		"fleet.interval held to its min")
	assert.Nil(t, installation(t, r.h).Sync.Intervals)
	assert.Contains(t, timer(t, unitDir, "demo-sync.timer"), "OnUnitActiveSec=900\n")

	report := r.syncOK(t)

	require.NotNil(t, report.Intervals)
	assert.Equal(t, []string{"sync.interval", "fleet.interval"}, report.Intervals.Names)
	assert.Equal(t, []domain.IntervalClamp{{Name: "fleet.interval", Bound: "min"}}, report.Intervals.Clamped)
	assert.Contains(t, report.Summary(), "sync.interval, fleet.interval from the document, fleet.interval held to its min")
	assert.False(t, report.NoChange, "a change to the intervals in force is a change")

	state := installation(t, r.h)
	assert.Equal(t, 2*time.Minute, state.Sync.SyncInterval())
	assert.Equal(t, "15m0s", state.Sync.LocalSyncInterval().String(), "the document wrote the machine's own")
	assert.False(t, state.Sync.UnitsPending, "the units were rewritten and stayed marked")
	assert.Contains(t, timer(t, unitDir, "demo-sync.timer"), "OnUnitActiveSec=120\n")
	assert.Contains(t, timer(t, unitDir, "demo-fleet.timer"), "OnUnitActiveSec=60\n")

	records := configRecords(t, r.h)
	i := slices.IndexFunc(records, func(rec domain.OperationRecord) bool { return rec.ID == report.OperationID })
	require.GreaterOrEqual(t, i, 0, "the cycle journalled no operation")
	rec := records[i]
	assert.Equal(t, []string{"record-installation"}, stepIDs(rec))
	assert.Equal(t, "sync.interval,fleet.interval", rec.Flags["intervals"])
	assert.Equal(t, "fleet.interval", rec.Flags["clamped"])

	for name, want := range map[string]string{
		"sync.interval": "15m0s", "sync.interval_min": "1m0s", "sync.allow_intervals": "bounded", "fleet.interval": "",
	} {
		got, err := ops.GetSetting(context.Background(), r.h.Deps, name)
		require.NoError(t, err)
		assert.Equal(t, want, got.Value, "config get %s reads the machine's own, never the document's", name)
	}

	status, err := ops.SyncStatus(context.Background(), r.h.Deps)
	require.NoError(t, err)
	assert.Equal(t, []ops.IntervalStatus{
		{Name: "sync.interval", Value: "2m0s", Source: "document", Serial: 1},
		{Name: "fleet.interval", Value: "1m0s", Source: "document", Serial: 1, Bound: "min"},
	}, status.InForce)

	// The same intervals again change nothing in force, and run nothing.
	r.publish(t, 2, "sync:\n  interval: 2m\nfleet:\n  interval: 30s\n")
	again := r.syncOK(t)
	assert.True(t, again.NoChange)
	assert.Len(t, configRecords(t, r.h), len(records))

	// A bound moved later holds the document's value at once.
	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.interval_min": "5m"}))
	assert.Contains(t, timer(t, unitDir, "demo-sync.timer"), "OnUnitActiveSec=300\n")

	r.publish(t, 3, "parameters:\n  log_level: debug\n")
	back := r.syncOK(t)
	assert.Nil(t, back.Intervals)
	assert.Nil(t, installation(t, r.h).Sync.Intervals)
	assert.Contains(t, timer(t, unitDir, "demo-sync.timer"), "OnUnitActiveSec=900\n")
	assert.Contains(t, timer(t, unitDir, "demo-fleet.timer"), "OnCalendar=", "the fleet timer is back on its calendar")
}

// On a machine whose operator did not allow them, a document's intervals are
// refused as not-allowed and the rest of it applies (decision 16).
func TestADocumentsIntervalsAreRefusedWhereTheMachineDoesNotAllowThem(t *testing.T) {
	r, unitDir := intervalsRig(t)
	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.allow_intervals": "off"}))

	r.publish(t, 1, "sync:\n  interval: 2m\nparameters:\n  log_level: debug\n")
	report := r.syncOK(t)

	require.NotNil(t, report.Intervals)
	assert.Equal(t, domain.IntervalsRefused, report.Intervals.State)
	assert.Equal(t, domain.IntervalsNotAllowed, report.Intervals.Class)
	assert.Contains(t, report.Summary(), "its intervals refused (not-allowed)")
	state := installation(t, r.h)
	assert.Equal(t, int64(1), state.Sync.Applied.Serial, "the rest of the document did not apply")
	assert.Equal(t, 15*time.Minute, state.Sync.SyncInterval())
	assert.Contains(t, timer(t, unitDir, "demo-sync.timer"), "OnUnitActiveSec=900\n")

	r.publish(t, 2, "sync:\n  interval: 2m\n")
	assert.True(t, r.syncOK(t).NoChange, "refused intervals alone ran an operation")
}

// Turning the switch off, changing the authority or the target, or turning
// sync off hands the timers back at once, in a journalled operation that says
// so (decision 12).
func TestTheIntervalsAreDroppedWithTheSwitchTheAuthorityTheTargetOrSync(t *testing.T) {
	for name, change := range map[string]ops.SetSettingsOptions{
		"the switch":          {Set: map[string]string{"sync.allow_intervals": "off"}},
		"the switch unset":    {Unset: []string{"sync.allow_intervals"}},
		"the authority":       {Set: map[string]string{"sync.authority": authorityKey2}},
		"the target":          {Set: map[string]string{"sync.target": "file://" + filepath.Join(t.TempDir(), "elsewhere")}},
		"sync":                {Set: map[string]string{"sync.enabled": "false"}},
		"sync unset":          {Unset: []string{"sync.enabled"}},
		"the target and sync": {Unset: []string{"sync.enabled", "sync.target"}},
	} {
		t.Run(name, func(t *testing.T) {
			r, unitDir := intervalsRig(t)
			r.publish(t, 1, "sync:\n  interval: 2m\n")
			r.syncOK(t)
			require.Contains(t, timer(t, unitDir, "demo-sync.timer"), "OnUnitActiveSec=120\n")

			_, err := ops.SetSettings(context.Background(), r.h.Deps, change)
			require.NoError(t, err)

			state := installation(t, r.h)
			assert.Nil(t, state.Sync.Intervals)
			if state.Sync.Enabled {
				assert.Contains(t, timer(t, unitDir, "demo-sync.timer"), "OnUnitActiveSec=900\n")
			}
			// The harness's clock is fixed, so the journal's order says
			// nothing about which came last: the settings operation is
			// the one that records settings.
			var dropped string
			for _, rec := range configRecords(t, r.h) {
				if slices.Contains(stepIDs(rec), "record-settings") {
					dropped = rec.Flags["sync.intervals"]
				}
			}
			assert.Equal(t, "dropped", dropped)
		})
	}
}

// The applied document's intervals lapse at its expiry, at the first cycle
// past it, with a warning and no operation, even when that cycle finds
// nothing new (decision 19, U5).
func TestADocumentsIntervalsLapseWithIt(t *testing.T) {
	r, unitDir := intervalsRig(t)
	r.publish(t, 1, "sync:\n  interval: 2m\n")
	r.syncOK(t)
	before := len(configRecords(t, r.h))

	r.h.Deps.Now = func() time.Time { return time.Date(2026, 8, 11, 12, 0, 0, 0, time.UTC) }
	_, _ = r.sync(t)

	state := installation(t, r.h)
	assert.Nil(t, state.Sync.Intervals)
	assert.False(t, state.Sync.UnitsPending)
	assert.Equal(t, 15*time.Minute, state.Sync.SyncInterval())
	assert.Contains(t, timer(t, unitDir, "demo-sync.timer"), "OnUnitActiveSec=900\n")
	assert.Len(t, configRecords(t, r.h), before, "the lapse ran an operation")
}

// A Mac's sync tick never rewrites the units, since reloading the sync job
// stops the tick: they stay marked, doctor says so with the command that
// rewrites them, and that command run from a shell does (U2, U4).
func TestAMacsSyncTickLeavesTheUnitsToTheNextCommand(t *testing.T) {
	r, unitDir := intervalsRig(t)
	r.h.Deps.Platform = "darwin"
	r.publish(t, 1, "sync:\n  interval: 2m\n")

	report, err := ops.SyncNow(context.Background(), r.h.Deps, ops.SyncOptions{Tick: true})
	require.NoError(t, err)
	assert.Equal(t, domain.SyncOK, report.Result)

	state := installation(t, r.h)
	assert.Equal(t, 2*time.Minute, state.Sync.SyncInterval(), "the document's interval is in force")
	assert.True(t, state.Sync.UnitsPending)
	assert.Contains(t, timer(t, unitDir, "demo-sync.timer"), "OnUnitActiveSec=900\n", "the tick rewrote its own job")

	// A second tick finds nothing new and still writes nothing.
	_, err = ops.SyncNow(context.Background(), r.h.Deps, ops.SyncOptions{Tick: true})
	require.NoError(t, err)
	assert.True(t, installation(t, r.h).Sync.UnitsPending)

	r.syncOK(t)
	assert.False(t, installation(t, r.h).Sync.UnitsPending)
	assert.Contains(t, timer(t, unitDir, "demo-sync.timer"), "OnUnitActiveSec=120\n")
}

// A rewrite that fails after a document moved a timer fails nothing: the
// document is applied, the units stay marked, doctor warns naming the command
// that rewrites them, and the next cycle writes them (U2).
func TestAFailedRewriteIsRetriedByTheNextCycle(t *testing.T) {
	r := newSyncRig(t)
	inst := installation(t, r.h)
	inst.Sync.AllowIntervals = domain.AllowIntervalsBounded
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	sup := fakes.NewSupervisor()
	units, err := sup.Units(ports.UnitParams{Product: inst.Product, SyncTimer: true})
	require.NoError(t, err)
	require.NoError(t, sup.InstallUnits(context.Background(), units, ports.EnableAll))
	r.h.Deps.Supervisor = sup
	sup.Fail["InstallUnits"] = errors.New("systemctl daemon-reload failed")

	r.publish(t, 1, "sync:\n  interval: 2m\n")
	report := r.syncOK(t)
	assert.Equal(t, domain.SyncOK, report.Result)
	assert.True(t, installation(t, r.h).Sync.UnitsPending)

	check := doctorCheck(t, r.h, "system.units")
	assert.Equal(t, events.CheckWarn, check.Status)
	assert.Contains(t, check.Message, "the timers are not yet rewritten for the intervals in force")
	assert.Equal(t, "run `morzer sync now`", check.Remedy)

	// The next cycle tries again first, and a failure again fails nothing.
	again := r.syncOK(t)
	assert.Equal(t, domain.SyncCurrent, again.Result)
	assert.True(t, installation(t, r.h).Sync.UnitsPending)

	delete(sup.Fail, "InstallUnits")
	r.publish(t, 2, "sync:\n  interval: 2m\n")
	r.syncOK(t)
	assert.False(t, installation(t, r.h).Sync.UnitsPending)
	assert.Equal(t, events.CheckOK, doctorCheck(t, r.h, "system.units").Status)
}

// fleet.interval and fleet.schedule are one timer: setting one while the
// other is set is refused, and one command may swap them (decision 20).
func TestTheFleetTimerRunsOnAScheduleOrAnInterval(t *testing.T) {
	h := newHarness(t)
	h.install()
	require.NoError(t, setSettings(t, h, map[string]string{"fleet.schedule": "hourly"}))

	err := setSettings(t, h, map[string]string{"fleet.interval": "15m"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fleet.interval and fleet.schedule are both set")

	_, err = ops.SetSettings(context.Background(), h.Deps, ops.SetSettingsOptions{
		Set: map[string]string{"fleet.interval": "15m"}, Unset: []string{"fleet.schedule"},
	})
	require.NoError(t, err)
	assert.Equal(t, "15m0s", installation(t, h).Policy.FleetInterval)

	err = setSettings(t, h, map[string]string{"fleet.interval": "30s"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not a duration of at least 1m")

	err = setSettings(t, h, map[string]string{"sync.allow_intervals": "unbounded"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"unbounded" is not off or bounded`)
	err = setSettings(t, h, map[string]string{"fleet.interval_max": "soon"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"soon" is not a duration of at least 1s`)
	require.NoError(t, setSettings(t, h, map[string]string{"fleet.interval_max": "2h"}))
	got, err := ops.GetSetting(context.Background(), h.Deps, "fleet.interval_max")
	require.NoError(t, err)
	assert.Equal(t, "2h0m0s", got.Value)
	_, err = ops.SetSettings(context.Background(), h.Deps, ops.SetSettingsOptions{Unset: []string{"fleet.interval_max"}})
	require.NoError(t, err)
	got, err = ops.GetSetting(context.Background(), h.Deps, "fleet.interval_max")
	require.NoError(t, err)
	assert.Equal(t, "1h0m0s", got.Value, "an unset bound reads as its default")

	err = setSettings(t, h, map[string]string{"sync.interval_min": "10s"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sync.interval_min is shorter than 1m0s")
	assert.Contains(t, domain.AsError(err).Hint, "git+https://")
}

// A cycle that waited for the lock while sync was turned off, or while the
// target moved, applies nothing it fetched: the document's intervals are not
// put back after the change that dropped them (RFC 0070 decision 12).
func TestACycleThatWaitedAppliesNothingOnceSyncIsOffOrTheTargetMoved(t *testing.T) {
	for name, change := range map[string]func(*domain.Installation){
		"sync off":     func(i *domain.Installation) { i.Sync.Enabled, i.Sync.Intervals = false, nil },
		"target moved": func(i *domain.Installation) { i.Sync.Target, i.Sync.Intervals = "file://"+t.TempDir(), nil },
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := intervalsRig(t)
			r.publish(t, 1, "sync:\n  interval: 2m\n")
			once := false
			r.h.Locker.BeforeAcquire = func() {
				if once {
					return
				}
				once = true
				inst := installation(t, r.h)
				change(&inst)
				require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
			}
			assert.Equal(t, domain.SyncCurrent, r.syncOK(t).Result)
			state := installation(t, r.h)
			assert.Nil(t, state.Sync.Applied, "the document fetched before the change was applied")
			assert.Nil(t, state.Sync.Intervals, "the document's intervals were put back")
		})
	}
}

// unavailableSupervisor is a supervisor this command cannot reach, as a Mac's
// launchd is to a command run without root.
type unavailableSupervisor struct{ ports.Supervisor }

func (unavailableSupervisor) Available(context.Context) bool { return false }

// A command on a Mac run without root cannot reach launchd's jobs: it writes
// none, and the rewrite stays marked for one that can. On Linux a supervisor
// that cannot be reached is systemd not in use, with no timers to wait for.
func TestAMacCommandWithoutRootLeavesTheUnitsMarked(t *testing.T) {
	r, unitDir := intervalsRig(t)
	r.h.Deps.Platform = "darwin"
	sup := r.h.Deps.Supervisor
	r.h.Deps.Supervisor = unavailableSupervisor{sup}
	r.publish(t, 1, "sync:\n  interval: 2m\n")
	r.syncOK(t)
	assert.True(t, installation(t, r.h).Sync.UnitsPending, "a rewrite that wrote nothing was marked done")
	assert.Contains(t, timer(t, unitDir, "demo-sync.timer"), "OnUnitActiveSec=900\n")

	r.h.Deps.Supervisor = sup
	r.syncOK(t)
	assert.False(t, installation(t, r.h).Sync.UnitsPending)
	assert.Contains(t, timer(t, unitDir, "demo-sync.timer"), "OnUnitActiveSec=120\n")

	r, _ = intervalsRig(t)
	r.h.Deps.Supervisor = unavailableSupervisor{r.h.Deps.Supervisor}
	r.publish(t, 1, "sync:\n  interval: 2m\n")
	r.syncOK(t)
	assert.False(t, installation(t, r.h).Sync.UnitsPending, "a Linux host without systemd kept a rewrite waiting")
}
