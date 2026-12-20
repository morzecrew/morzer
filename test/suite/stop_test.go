package suite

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
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// RFC 0040: `morzer stop` keeps a product down across a reboot and an
// unattended update until `morzer start`.

// stoppedHarness is an applied installation an operator has stopped.
func stoppedHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)

	_, err := ops.Stop(context.Background(), h.Deps, ops.StopOptions{Reason: "moving to a new disk"})
	require.NoError(t, err)
	return h
}

func (h *harness) stopRecord() *domain.Stop {
	h.t.Helper()
	inst, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(h.t, err)
	return inst.Stopped
}

// callsSince is what the runtime was asked to do after the first n calls.
func (h *harness) callsSince(n int) []string {
	return slices.Clone(h.Runtime.Calls[n:])
}

func TestStopRecordsTheStopAndNeverReachesTheVolumes(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	before := len(h.Runtime.Calls)

	res, err := ops.Stop(context.Background(), h.Deps, ops.StopOptions{Reason: "moving to a new disk"})
	require.NoError(t, err)
	assert.Contains(t, res.Summary, "stays down until `morzer start`")

	stop := h.stopRecord()
	require.NotNil(t, stop, "the stop was not recorded")
	assert.Equal(t, "moving to a new disk", stop.Reason)
	assert.Equal(t, h.Release.Version(), stop.Release)
	assert.Equal(t, res.Record.ID, stop.OperationID)

	calls := h.callsSince(before)
	assert.Contains(t, calls, "Stop:", "the whole project was not stopped")
	// Decision 1, LOCKED: the volumes are out of reach because Down is.
	assert.NotContains(t, calls, "Down")
	assert.NotContains(t, calls, "Down(volumes)")
	for name, svc := range h.Runtime.Services {
		assert.False(t, svc.Running(), "%s is still running", name)
	}
}

// Boot is an `apply --startup`, and it is what brought a stopped product back
// before this: it must leave it down, succeed, and not touch the runtime.
func TestBootLeavesAStoppedProductDown(t *testing.T) {
	h := stoppedHarness(t)
	before := len(h.Runtime.Calls)

	res, err := ops.Apply(context.Background(), h.Deps, ops.Options{Startup: true})
	require.NoError(t, err, "boot must exit 0 while stopped")
	assert.Contains(t, res.Summary, "stopped by the operator since")
	assert.Contains(t, res.Summary, "moving to a new disk")
	assert.Empty(t, h.callsSince(before), "boot called the runtime while stopped")
	assert.NotNil(t, h.stopRecord())
}

// Decisions 3 and 5: each of these would start the product, and is refused
// with exit 2 and the way back rather than undoing the stop.
func TestWhatWouldStartAStoppedProductIsRefused(t *testing.T) {
	h := stoppedHarness(t)
	ctx := context.Background()
	before := len(h.Runtime.Calls)

	for name, run := range map[string]func() error{
		"apply": func() error { _, err := ops.Apply(ctx, h.Deps, ops.Options{}); return err },
		"update": func() error {
			_, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{To: "1.2.0"})
			return err
		},
		"rollback": func() error { _, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{}); return err },
		"task run": func() error {
			_, err := ops.RunTask(ctx, h.Deps, ops.TaskOptions{Name: "migrate"})
			return err
		},
	} {
		err := run()
		require.Error(t, err, "%s ran while stopped", name)
		assert.Equal(t, domain.ExitUsage, domain.ExitCode(err), "%s: %v", name, err)
		assert.Contains(t, domain.AsError(err).Hint, "morzer start", name)
	}
	assert.Empty(t, h.callsSince(before), "a refused operation called the runtime")
	assert.NotNil(t, h.stopRecord())
}

func TestStartConvergesThenClearsTheStop(t *testing.T) {
	h := stoppedHarness(t)
	ctx := context.Background()
	ups := h.Runtime.UpCount

	res, err := ops.Start(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Contains(t, res.Summary, "started")
	assert.Greater(t, h.Runtime.UpCount, ups, "start did not converge the release")
	assert.Nil(t, h.stopRecord(), "start left the stop recorded")
	assert.Equal(t, domain.OpTypeStart, res.Record.Type)
	assert.Equal(t, "clear-stop", res.Record.Steps[len(res.Record.Steps)-1].ID,
		"the stop must be cleared last, once the release has converged")

	// A script may call it twice.
	again, err := ops.Start(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Contains(t, again.Summary, "was not stopped")
}

// Cleared only once `apply` has converged: a start that fails keeps boot and
// the update timer away from a half-converged machine.
func TestAFailedStartKeepsTheStop(t *testing.T) {
	h := stoppedHarness(t)
	ctx := context.Background()
	h.Runtime.Fail = map[string]error{"Up": domain.RuntimeError(nil, "the daemon refused")}

	_, err := ops.Start(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	require.NotNil(t, h.stopRecord(), "a failed start cleared the stop")

	h.Runtime.Fail = nil
	before := len(h.Runtime.Calls)
	_, err = ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	require.NoError(t, err)
	assert.Empty(t, h.callsSince(before), "boot after a failed start brought the product up")
}

// The record is written first, so a stop killed between its steps leaves a
// product marked stopped and still running, which the next boot leaves alone.
func TestAStopKilledBetweenItsStepsLeavesTheRecord(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.Runtime.OnCall = func(method string) {
		if method == "Stop" {
			cancel()
		}
	}
	h.Runtime.Fail = map[string]error{"Stop": context.Canceled}

	res, err := ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.Error(t, err)
	require.Equal(t, domain.StatusInterrupted, res.Record.Status)
	require.NotNil(t, h.stopRecord(), "the record was not written before the runtime call")
	for name, svc := range h.Runtime.Services {
		assert.True(t, svc.Running(), "%s was stopped by a stop that never reached the runtime", name)
	}

	h.Runtime.OnCall, h.Runtime.Fail = nil, nil
	before := len(h.Runtime.Calls)
	_, err = ops.Apply(context.Background(), h.Deps, ops.Options{Startup: true})
	require.NoError(t, err)
	assert.Empty(t, h.callsSince(before), "boot touched a product marked stopped")

	// Running services under a stop record are still a stopped product to
	// `config set`: re-creating them would be starting what the operator
	// asked to keep down.
	ups := h.Runtime.UpCount
	_, err = ops.ConfigSet(context.Background(), h.Deps, ops.ConfigSetOptions{
		Set: map[string]string{"log_level": "debug"},
	})
	require.NoError(t, err)
	assert.Equal(t, ups, h.Runtime.UpCount, "config set re-created services under a stop")

	// And --resume finishes it, which the unfinished record otherwise
	// blocks.
	notHeld := notHeldWhileResumed(t, h, res.Record.ID)
	_, err = ops.Stop(context.Background(), h.Deps, ops.StopOptions{Options: ops.Options{Resume: true}})
	require.NoError(t, err)
	notHeld()
	for name, svc := range h.Runtime.Services {
		assert.False(t, svc.Running(), "%s is still running after the stop was resumed", name)
	}
}

func TestNothingAppliedIsNothingToStop(t *testing.T) {
	h := newHarness(t)
	h.install()
	// A journal with an operation in it, none of which converged.
	_, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	_ = err

	_, err = ops.Stop(context.Background(), h.Deps, ops.StopOptions{})
	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	assert.Nil(t, h.stopRecord())
}

func TestAReasonIsOneBoundedLine(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)

	for _, reason := range []string{"two\nlines", string(make([]byte, 201))} {
		_, err := ops.Stop(context.Background(), h.Deps, ops.StopOptions{Reason: reason})
		require.Error(t, err)
		assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	}
	assert.Nil(t, h.stopRecord())
}

// Decision 3: restoring during a maintenance window is the natural use, and it
// leaves the product stopped. Nothing re-applies or brings it up.
func TestARestoreWhileStoppedLeavesItStopped(t *testing.T) {
	h := newHarness(t)
	inst := h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	ctx := context.Background()
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	_, err = ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	ups := h.Runtime.UpCount

	res, err := ops.Restore(ctx, h.Deps, ops.RestoreOptions{
		Options:                 ops.Options{Force: true},
		ConfirmedInstallationID: inst.ID,
	})
	require.NoError(t, err)
	assert.Contains(t, res.Summary, "stays stopped")
	assert.Equal(t, ups, h.Runtime.UpCount, "a restore brought a stopped product up")
	assert.NotNil(t, h.stopRecord())
}

// Decision 4, and the unit's `--unattended` that tells the two apart.
func TestTheScheduledBackupIsSkippedWhileStoppedAndAnExplicitOneRuns(t *testing.T) {
	h := stoppedHarness(t)
	ctx := context.Background()
	before, err := h.Backup.List(ctx)
	require.NoError(t, err)

	res, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual", Unattended: true})
	require.NoError(t, err, "a skipped scheduled backup must exit 0")
	assert.Contains(t, res.Summary, "scheduled backup skipped")
	after, err := h.Backup.List(ctx)
	require.NoError(t, err)
	assert.Len(t, after, len(before), "the timer's backup ran while stopped")

	_, err = ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	after, err = h.Backup.List(ctx)
	require.NoError(t, err)
	assert.Len(t, after, len(before)+1, "an operator's backup did not run while stopped")
}

// inBackupUnit is a supervisor that places this process in the product's backup
// unit, as systemd's does for the timer's run whatever its command line says.
type inBackupUnit struct {
	*fakes.Supervisor
	in    bool
	asked string
}

func (s *inBackupUnit) RunsAsBackupUnit(product string) bool {
	s.asked = product
	return s.in
}

func runInBackupUnit(h *harness, in bool) *inBackupUnit {
	s := &inBackupUnit{Supervisor: h.Supervisor, in: in}
	h.Deps.Supervisor = s
	return s
}

func backupRecords(t *testing.T, h *harness) int {
	t.Helper()
	recs, err := h.Deps.State.Operations(context.Background(), ports.Filter{})
	require.NoError(t, err)
	n := 0
	for _, rec := range recs {
		if rec.Type == domain.OpTypeBackup {
			n++
		}
	}
	return n
}

// The bug: a stopped installation listed a backup every night after its stop,
// each the size of the last. Its backup unit was written before `--unattended`
// existed, so the timer's run reached Backup as an operator's `backup --yes`
// does, and nothing rewrote the unit: RFC 0040 row 13 expected `apply` or
// `start` to, and neither does. The unit the process runs in tells them apart.
func TestATimerRunFromAUnitWithoutTheFlagIsSkippedWhileStopped(t *testing.T) {
	h := stoppedHarness(t)
	ctx := context.Background()
	// The state the report showed: stopped, with a backup taken since.
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	unit := runInBackupUnit(h, true)
	backups, records := countBackups(t, h), backupRecords(t, h)

	// What `backup --yes --plain --log-format json` builds: no Unattended.
	res, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{
		Reason: "manual", Verify: true, Prune: true, Push: true, PruneRemote: true,
	})
	require.NoError(t, err, "a skipped scheduled backup must exit 0")
	assert.Contains(t, res.Summary, "scheduled backup skipped",
		"the timer's run was taken for an operator's: %s", res.Summary)
	assert.Equal(t, backups, countBackups(t, h), "another backup of a stopped product, identical to the last")
	assert.Equal(t, records, backupRecords(t, h), "the skip journaled a backup record")
	assert.True(t, stamped(h, domain.StampBackup), "the skip did not stamp as the timer's run")
	assert.Equal(t, "demo", unit.asked, "the unit was asked about another product")
}

// The first run after a stop is skipped too: decision 4 skips the timer's run
// while stopped, and a backup that needs a stopped service's hook would fail.
func TestATimerRunFromAUnitWithoutTheFlagIsSkippedOnTheFirstNightOfAStop(t *testing.T) {
	h := stoppedHarness(t)
	runInBackupUnit(h, true)
	backups := countBackups(t, h)

	res, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	assert.Contains(t, res.Summary, "scheduled backup skipped")
	assert.Equal(t, backups, countBackups(t, h))
}

// An operator's `morzer backup` runs in their shell, never in the unit, and
// runs while stopped (decision 4).
func TestAnOperatorsBackupOutsideTheUnitRunsWhileStopped(t *testing.T) {
	h := stoppedHarness(t)
	runInBackupUnit(h, false)
	backups := countBackups(t, h)

	res, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	assert.Contains(t, res.Summary, "created", "an operator's backup was skipped while stopped")
	assert.Equal(t, backups+1, countBackups(t, h))
	assert.False(t, stamped(h, domain.StampBackup), "an operator's backup stamped as the timer's run")
}

// Services down without a stop record -- a crash, a failed apply -- are not
// the operator's stop, so the unit's run backs up, as the timer's.
func TestATimerRunFromAUnitWithoutTheFlagBacksUpWhatNobodyStopped(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	for name, svc := range h.Runtime.Services {
		svc.State, svc.ExitCode = "exited", 1
		h.Runtime.Services[name] = svc
	}
	runInBackupUnit(h, true)
	backups := countBackups(t, h)

	res, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	assert.Contains(t, res.Summary, "created", "a product nobody stopped was not backed up")
	assert.Equal(t, backups+1, countBackups(t, h))
	assert.True(t, stamped(h, domain.StampBackup), "the unit's run was not taken for the timer's")
}

// oneBackup is an engine holding one backup, whose manifest names components;
// none is a manifest that cannot be read.
type oneBackup struct {
	*fakes.Backup
	ref        ports.BackupRef
	components []ports.Component
}

func (b oneBackup) List(context.Context) ([]ports.BackupRef, error) {
	return []ports.BackupRef{b.ref}, nil
}

func (b oneBackup) Inspect(_ context.Context, ref ports.BackupRef) (ports.BackupManifest, error) {
	if len(b.components) == 0 || ref.ID != b.ref.ID {
		return ports.BackupManifest{}, domain.BackupError(domain.ErrNotFound, "no manifest for %q", ref.ID)
	}
	m := ports.BackupManifest{ID: ref.ID, CreatedAt: ref.At}
	for _, c := range b.components {
		m.Components = append(m.Components, ports.ComponentRecord{Component: c})
	}
	return m, nil
}

// fullBackup is what a backup of the default scope holds.
var fullBackup = []ports.Component{ports.ComponentDatabase, ports.ComponentConfig, ports.ComponentManifest}

// stoppedAgo is a stopped installation whose stop was 30 days ago and whose
// only backup was taken at the offset given from it, holding components.
func stoppedAgo(t *testing.T, sinceStop time.Duration, components ...ports.Component) *harness {
	t.Helper()
	h := newHarness(t)
	inst := h.install()
	ctx := context.Background()
	stop := h.Deps.Now().Add(-30 * 24 * time.Hour)
	inst.Stopped = &domain.Stop{At: domain.NewTime(stop), OperationID: "op_stop"}
	inst.Policy.StaleBackupAfter = 0
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
	h.Deps.Backup = oneBackup{Backup: h.Backup, components: components, ref: ports.BackupRef{
		ID: "backup-1", At: domain.NewTime(stop.Add(sinceStop)), Size: 1024,
	}}
	return h
}

// A backup taken at or after the stop holds the product as it was stopped, and
// the timer skips it from then on, so its age is not staleness: `doctor` and
// `status` would otherwise warn on every run of a long stop.
func TestABackupTakenSinceTheStopIsNotStale(t *testing.T) {
	for name, since := range map[string]time.Duration{"after": time.Hour, "at": 0} {
		t.Run(name, func(t *testing.T) {
			h := stoppedAgo(t, since, fullBackup...)
			ctx := context.Background()

			report, err := ops.Doctor(ctx, h.Deps)
			require.NoError(t, err)
			got := findResult(t, report, "backup.freshness")
			assert.Equal(t, string(events.CheckOK), got.Status, "%s", got.Message)
			assert.Contains(t, got.Message, "taken since the stop",
				"the check went quiet without saying why, which reads as a fresh backup")

			status, err := ops.GetStatus(ctx, h.Deps)
			require.NoError(t, err)
			require.NotNil(t, status.LastBackup, "the age is a fact, and still reported")
			for _, p := range status.Problems {
				assert.NotContains(t, p, "most recent backup")
			}
			assert.False(t, status.BackupOverdue)
		})
	}
}

// A backup from before the stop misses whatever ran between it and the stop,
// so it still ages into a warning -- whose remedy is a backup by hand, since
// the timer skips a stopped product.
func TestABackupFromBeforeTheStopStillGoesStale(t *testing.T) {
	h := stoppedAgo(t, -time.Second, fullBackup...)
	ctx := context.Background()

	report, err := ops.Doctor(ctx, h.Deps)
	require.NoError(t, err)
	got := findResult(t, report, "backup.freshness")
	assert.Equal(t, string(events.CheckWarn), got.Status, "%s", got.Message)
	assert.Contains(t, got.Remedy, "skips a stopped product")
	assert.NotContains(t, got.Remedy, "list-timers", "the timer is skipping on purpose")

	status, err := ops.GetStatus(ctx, h.Deps)
	require.NoError(t, err)
	assert.Contains(t, status.Problems, "the most recent backup is 720h0m0s old")
	assert.True(t, status.BackupOverdue)
}

// A backup since the stop that holds none of the product's data --
// `backup --component config` -- does not hold the product as it was stopped,
// and nor does one whose manifest cannot be read: both still age into the
// warning, as before the stop counted.
func TestABackupSinceTheStopWithoutTheProductsDataStillGoesStale(t *testing.T) {
	for name, components := range map[string][]ports.Component{
		"config only":         {ports.ComponentConfig},
		"unreadable manifest": nil,
	} {
		t.Run(name, func(t *testing.T) {
			h := stoppedAgo(t, time.Hour, components...)
			ctx := context.Background()

			report, err := ops.Doctor(ctx, h.Deps)
			require.NoError(t, err)
			got := findResult(t, report, "backup.freshness")
			assert.Equal(t, string(events.CheckWarn), got.Status,
				"a backup without the product's data silenced the check for the whole stop: %s", got.Message)

			status, err := ops.GetStatus(ctx, h.Deps)
			require.NoError(t, err)
			assert.Contains(t, status.Problems, "the most recent backup is 719h0m0s old")
			assert.True(t, status.BackupOverdue)
		})
	}
}

// journal appends a finished operation of type and status, begun at.
func journal(t *testing.T, h *harness, id string, typ domain.OperationType, status domain.OperationStatus, at time.Time) {
	t.Helper()
	require.NoError(t, h.Deps.State.AppendOperation(context.Background(), domain.OperationRecord{
		SchemaVersion: domain.OperationSchemaVersion, ID: id, Type: typ, Status: status,
		StartedAt: domain.NewTime(at), FinishedAt: domain.NewTime(at.Add(time.Minute)),
	}))
}

// unreadableJournal is a state store whose journal cannot be read.
type unreadableJournal struct{ ports.StateStore }

func (unreadableJournal) Operations(context.Context, ports.Filter) ([]domain.OperationRecord, error) {
	return nil, domain.InstallationError(nil, "the journal is not valid JSON")
}

// A `start` that fails at its health checks leaves the services it started
// running and the stop recorded, so a backup from before it no longer holds the
// product: what ran since is in no backup. It ages into the warning again, and
// a `stop` that succeeds after the failed start is what makes a backup taken
// after it count. A start from before the stop -- an earlier stop's -- is not
// one of these.
func TestAFailedStartEndsWhatABackupHolds(t *testing.T) {
	const hour = time.Hour
	for _, tc := range []struct {
		name   string
		backup time.Duration // after the stop
		// journal adds operations, timed from the stop
		journal func(t *testing.T, h *harness, stop time.Time)
		current bool
		// remedy names `morzer stop` while a failed start may have left
		// services running
		stopFirst bool
	}{
		{"a backup before the failed start", hour, failedStart, false, true},
		{"a backup after it, services still up", 3 * hour, failedStart, false, true},
		{"a backup between it and a stop again", 3 * hour, failedStartRestopped(domain.StatusSucceeded), false, false},
		{"a backup after the stop again", 5 * hour, failedStartRestopped(domain.StatusSucceeded), true, false},
		{"a backup after a stop again that failed", 5 * hour, failedStartRestopped(domain.StatusFailed), false, true},
		// The journal keeps whole seconds; the order it was written in keeps
		// the order the operations ran in.
		{"a backup after a stop again begun the second the start was", 5 * hour, func(t *testing.T, h *harness, stop time.Time) {
			journal(t, h, "op_01A", domain.OpTypeStop, domain.StatusSucceeded, stop)
			journal(t, h, "op_01B", domain.OpTypeStart, domain.StatusFailed, stop.Add(2*hour))
			journal(t, h, "op_01C", domain.OpTypeStop, domain.StatusSucceeded, stop.Add(2*hour))
		}, true, false},
		// An ID is minted before the lock is taken and the start time after
		// it, so a start that minted first can run second: the order the
		// journal was written in is the order the lock was taken.
		{"a failed start that took the lock after a stop again begun the same second", 5 * hour, func(t *testing.T, h *harness, stop time.Time) {
			journal(t, h, "op_01A", domain.OpTypeStop, domain.StatusSucceeded, stop)
			journal(t, h, "op_01C", domain.OpTypeStop, domain.StatusSucceeded, stop.Add(2*hour))
			journal(t, h, "op_01B", domain.OpTypeStart, domain.StatusFailed, stop.Add(2*hour))
		}, false, true},
		// A resume keeps its first run's ID and start time, so it is
		// placed by the record it wrote last: services it started after a
		// stop again were up after that stop (#600).
		{"a start resumed after a stop again", 5 * hour, func(t *testing.T, h *harness, stop time.Time) {
			failedStartRestopped(domain.StatusSucceeded)(t, h, stop)
			journal(t, h, "op_start", domain.OpTypeStart, domain.StatusInterrupted, stop.Add(2*hour))
		}, false, true},
		{"a start from before the stop resumed after it", hour, func(t *testing.T, h *harness, stop time.Time) {
			journal(t, h, "op_start", domain.OpTypeStart, domain.StatusFailed, stop.Add(-hour))
			journal(t, h, "op_stop", domain.OpTypeStop, domain.StatusSucceeded, stop)
			journal(t, h, "op_start", domain.OpTypeStart, domain.StatusInterrupted, stop.Add(-hour))
		}, false, true},
		{"a start from before the stop", hour, func(t *testing.T, h *harness, stop time.Time) {
			journal(t, h, "op_start0", domain.OpTypeStart, domain.StatusSucceeded, stop.Add(-48*hour))
			journal(t, h, "op_stop", domain.OpTypeStop, domain.StatusSucceeded, stop)
		}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := stoppedAgo(t, tc.backup, fullBackup...)
			ctx := context.Background()
			inst, err := h.Deps.State.LoadInstallation(ctx)
			require.NoError(t, err)
			tc.journal(t, h, inst.Stopped.At.Time)

			report, err := ops.Doctor(ctx, h.Deps)
			require.NoError(t, err)
			got := findResult(t, report, "backup.freshness")
			status, err := ops.GetStatus(ctx, h.Deps)
			require.NoError(t, err)
			if tc.current {
				assert.Equal(t, string(events.CheckOK), got.Status, "%s", got.Message)
				assert.Contains(t, got.Message, "taken since the stop")
				assert.Empty(t, status.Problems)
				return
			}
			assert.Equal(t, string(events.CheckWarn), got.Status,
				"a backup the services may have written past silenced the check: %s", got.Message)
			assert.NotEmpty(t, status.Problems, "status called the backup current")
			if tc.stopFirst {
				assert.Contains(t, got.Remedy, "run `morzer stop`, then `morzer backup`",
					"a backup alone cannot settle it while a failed start may have left services running")
			} else {
				assert.NotContains(t, got.Remedy, "morzer stop", "stopped again, a backup is the remedy")
			}
		})
	}

	t.Run("a journal that cannot be read", func(t *testing.T) {
		h := stoppedAgo(t, hour, fullBackup...)
		h.Deps.State = unreadableJournal{h.Deps.State}
		report, err := ops.Doctor(context.Background(), h.Deps)
		require.NoError(t, err)
		got := findResult(t, report, "backup.freshness")
		assert.Equal(t, string(events.CheckWarn), got.Status, "%s", got.Message)
	})
}

func failedStart(t *testing.T, h *harness, stop time.Time) {
	journal(t, h, "op_stop", domain.OpTypeStop, domain.StatusSucceeded, stop)
	journal(t, h, "op_start", domain.OpTypeStart, domain.StatusFailed, stop.Add(2*time.Hour))
}

func failedStartRestopped(status domain.OperationStatus) func(*testing.T, *harness, time.Time) {
	return func(t *testing.T, h *harness, stop time.Time) {
		failedStart(t, h, stop)
		journal(t, h, "op_stop2", domain.OpTypeStop, status, stop.Add(4*time.Hour))
	}
}

// The same through the operations themselves: a stop, a backup, a start that
// fails at Up, a stop again, and a backup after it. On the clock production
// leaves them, the wall clock, which the engine journals with and the stop
// record is stamped from; only doctor's reading is moved a month on, where
// every backup here is past the threshold. A second apart, as both clocks
// keep whole seconds.
func TestAFailedStartEndsWhatABackupHoldsThroughTheOperations(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	h.Deps.Now, h.Backup.Now = nil, time.Now
	ctx := context.Background()
	step := func() { time.Sleep(1100 * time.Millisecond) }
	freshness := func() string {
		t.Helper()
		h.Deps.Now = func() time.Time { return time.Now().Add(30 * 24 * time.Hour) }
		defer func() { h.Deps.Now = nil }()
		report, err := ops.Doctor(ctx, h.Deps)
		require.NoError(t, err)
		return findResult(t, report, "backup.freshness").Status
	}

	_, err := ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	step()
	_, err = ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	require.Equal(t, string(events.CheckOK), freshness(), "a backup since the stop was not current")

	step()
	h.Runtime.Fail = map[string]error{"Up": domain.RuntimeError(nil, "the daemon refused")}
	_, err = ops.Start(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	h.Runtime.Fail = nil
	require.NotNil(t, h.stopRecord(), "a failed start cleared the stop")
	assert.Equal(t, string(events.CheckWarn), freshness(), "a backup from before a failed start was current")

	step()
	_, err = ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	assert.Equal(t, string(events.CheckWarn), freshness(), "a backup from before the stop again was current")

	step()
	_, err = ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	assert.Equal(t, string(events.CheckOK), freshness(), "a backup after the stop again was not current")
}

// recoverableUpdate makes the channel's 1.3.0 one the unattended gate may
// install, as TestAnUnattendedTickInstallsWhatDeclaresItselfRecoverable does.
func recoverableUpdate(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "manifest.yaml")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	patched := strings.Replace(string(raw), "database_schema_produces: 14", "database_schema_produces: 12", 1)
	require.NotEqual(t, string(raw), patched, "the fixture no longer declares what this patches")
	require.NoError(t, os.WriteFile(path, []byte(patched), 0o644))
}

// Decision 9: the timer stages and never installs while stopped, whatever
// auto_apply says; `start` does not install what it staged, and the first tick
// after it does.
func TestTheUpdateTimerStagesWhileStoppedAndInstallsAfterStart(t *testing.T) {
	h, _, _, _ := followingHarnessWith(t, recoverableUpdate)
	h.setHookEnv()
	applyBaseline(t, h)
	armAutoApply(t, h)
	ctx := context.Background()
	_, err := ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err)

	res, err := ops.RunUnattended(ctx, h.Deps, ops.UnattendedOptions{})
	require.NoError(t, err, "a tick while stopped must exit 0")
	assert.False(t, res.Applied, "the timer installed while stopped")
	assert.Contains(t, res.Assessment.Why(), "stopped by the operator")
	candidate, err := h.Deps.State.UpdateCandidate(ctx)
	require.NoError(t, err)
	require.True(t, candidate.IsStaged(), "the release was not staged")

	_, err = ops.Start(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", current.Version.String(), "start installed the staged release")
	candidate, err = h.Deps.State.UpdateCandidate(ctx)
	require.NoError(t, err)
	assert.True(t, candidate.IsStaged(), "start dropped the staged release")

	res, err = ops.RunUnattended(ctx, h.Deps, ops.UnattendedOptions{})
	require.NoError(t, err)
	assert.True(t, res.Applied, "the first tick after start did not install: %s", res.Assessment.Why())
}

// A parameter change is stored and applied by `start`, not by re-creating the
// services the operator stopped.
func TestAConfigChangeWhileStoppedStartsNothing(t *testing.T) {
	h := stoppedHarness(t)
	ups := h.Runtime.UpCount

	res, err := ops.ConfigSet(context.Background(), h.Deps, ops.ConfigSetOptions{
		Set: map[string]string{"log_level": "debug"},
	})
	require.NoError(t, err)
	assert.Contains(t, res.Summary, "morzer start")
	assert.Equal(t, ups, h.Runtime.UpCount, "config set brought a stopped service up")
}

// Every reader tells "down on purpose" from "broken" (decisions 7, 10, 12).
func TestStatusDoctorAndLsSayTheProductIsStopped(t *testing.T) {
	h := stoppedHarness(t)
	ctx := context.Background()

	status, err := ops.GetStatus(ctx, h.Deps)
	require.NoError(t, err)
	require.NotNil(t, status.Stopped)
	assert.Equal(t, "moving to a new disk", status.Stopped.Reason)
	assert.Contains(t, status.Next, "start")

	report, err := ops.Doctor(ctx, h.Deps)
	require.NoError(t, err)
	for _, res := range report.Results {
		switch res.ID {
		case "runtime.services", "runtime.health":
			assert.Equal(t, events.CheckOK, res.Status, "%s: %s", res.ID, res.Message)
			assert.Contains(t, res.Message, "stopped by the operator", res.ID)
		}
	}

	h.Deps.StateFor = func(p domain.Paths) ports.StateStore { return state.New(p) }
	entries, err := ops.ListInstallations(ctx, h.Deps, ops.ListOptions{})
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.NotNil(t, entries[0].Stopped)
	assert.False(t, entries[0].Stopped.At.IsZero())
}

// A repair is not a start: it keeps the stop, and only `morzer start` clears
// one.
func TestARepairKeepsTheStop(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	_, recoveryPub := generateRecoveryKey(t)
	h := initOriginMachine(t, ctx, recoveryPub)

	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Stopped = &domain.Stop{At: domain.NewTime(h.Deps.Now()), Reason: "maintenance", OperationID: "op_stop"}
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))

	_, err = ops.Init(ctx, h.Deps, ops.InitOptions{Product: "demo", Repair: true, RecoveryRecipient: recoveryPub})
	require.NoError(t, err)
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, inst.Stopped, after.Stopped, "a repair cleared the stop")
}

// An export carries the whole installation, and the stop in it belongs to the
// machine that was stopped: the rebuilt one is started by the `apply` that
// follows the import, which a carried stop would refuse.
func TestAnImportDoesNotCarryTheStop(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	recoveryPath, recoveryPub := generateRecoveryKey(t)
	origin := initOriginMachine(t, ctx, recoveryPub)

	inst, err := origin.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Stopped = &domain.Stop{At: domain.NewTime(origin.Deps.Now()), OperationID: "op_stop"}
	require.NoError(t, origin.Deps.State.SaveInstallation(ctx, inst))

	exportPath := filepath.Join(t.TempDir(), "demo.export.yaml")
	_, err = ops.Export(ctx, origin.Deps, ops.ExportOptions{Path: exportPath})
	require.NoError(t, err)
	export, err := ops.LoadExport(exportPath)
	require.NoError(t, err)
	require.NotNil(t, export.Installation.Stopped, "the export no longer carries the stop this guards against")

	rebuilt := newMachine(t, t.TempDir())
	_, err = ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
		SourcePath: exportPath, Export: export, IdentityFile: recoveryPath,
	})
	require.NoError(t, err)
	got, err := rebuilt.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Nil(t, got.Stopped, "the import carried the old machine's stop")
}

// A `stop` that commits while `config set` waits for the lock survives it.
// `config set` saves a whole installation, so steps built from the copy it read
// before the lock would write the stop record away, and the next boot would
// start the product.
func TestAStopThatLandsWhileConfigSetWaitsIsKept(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	ctx := context.Background()

	landed := false
	h.Locker.BeforeAcquire = func() {
		if landed {
			return
		}
		landed = true
		inst, err := h.Deps.State.LoadInstallation(ctx)
		require.NoError(t, err)
		inst.Stopped = &domain.Stop{At: domain.NewTime(h.Deps.Now()), OperationID: "op_stop"}
		require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
	}
	ups := h.Runtime.UpCount

	_, err := ops.ConfigSet(ctx, h.Deps, ops.ConfigSetOptions{Set: map[string]string{"log_level": "debug"}})
	require.NoError(t, err)
	require.NotNil(t, h.stopRecord(), "config set wrote away a stop that landed while it waited")
	assert.Equal(t, ups, h.Runtime.UpCount, "config set re-created services under a stop that landed while it waited")

	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, "debug", inst.Parameters["log_level"], "the change itself was lost")
}
