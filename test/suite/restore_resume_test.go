package suite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// RFC 0051 P1: `morzer restore --resume` continues a restore from the step
// that was cut off, without restoring again what already went back.

// restoreHarness is an applied installation with one backup to restore.
func restoreHarness(t *testing.T) (*harness, domain.Installation, ports.BackupRef) {
	t.Helper()
	h := newHarness(t)
	// Ids in the order they are minted, as a running clock mints them: the
	// harness's clock is frozen, and the journal's newest-first order falls
	// back on the id within a second.
	h.Deps.Now = steppingClock()
	inst := h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	_, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Backup.List(context.Background())
	require.NoError(t, err)
	return h, inst, refs[0]
}

// restartableRestoreHarness is restoreHarness under a release that declares its
// restore hook restartable (RFC 0051 P2).
func restartableRestoreHarness(t *testing.T) (*harness, domain.Installation, ports.BackupRef) {
	t.Helper()
	h := newHarness(t)
	h.Deps.Now = steppingClock()
	path := filepath.Join(h.Release.Root, "manifest.yaml")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	patched := string(raw)
	for from, to := range map[string]string{
		"    command: [\"hooks/restore\"]\n": "    command: [\"hooks/restore\"]\n    restartable: true\n",
		`min_manager_version: "0.0.0"`:       `min_manager_version: "` + domain.RestartableRestoreMinManagerVersion + `"`,
	} {
		require.Contains(t, patched, from, "the fixture no longer declares what this patches")
		patched = strings.Replace(patched, from, to, 1)
	}
	require.NoError(t, os.WriteFile(path, []byte(patched), 0o644))
	h.Release, err = release.Load(h.Release.Root)
	require.NoError(t, err)
	inst := h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	_, err = ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Backup.List(context.Background())
	require.NoError(t, err)
	return h, inst, refs[0]
}

// interruptRestore runs a restore that a ctrl-C cuts off as it enters a part
// of the backup.
func interruptRestore(
	t *testing.T, h *harness, inst domain.Installation, part ports.RestorePart, opts ops.RestoreOptions,
) (ops.Result, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.Backup.OnRestore = func(ctx context.Context, o ports.RestoreOptions) error {
		if o.Part != part {
			return nil
		}
		cancel()
		return ctx.Err()
	}
	defer func() { h.Backup.OnRestore = nil }()

	opts.Force = true
	opts.ConfirmedInstallationID = inst.ID
	result, err := ops.Restore(ctx, h.Deps, opts)
	require.Error(t, err)
	require.Equal(t, domain.StatusInterrupted, result.Record.Status)
	return result, err
}

// interruptReapply cuts a restore off while it brings the release back up,
// after both data steps finished.
func interruptReapply(t *testing.T, h *harness, inst domain.Installation) (ops.Result, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.Runtime.OnCall = func(method string) {
		if method == "Up" {
			cancel()
		}
	}
	h.Runtime.Fail["Up"] = context.Canceled
	defer func() {
		h.Runtime.OnCall = nil
		delete(h.Runtime.Fail, "Up")
	}()

	result, err := ops.Restore(ctx, h.Deps, ops.RestoreOptions{
		Options: ops.Options{Force: true}, ConfirmedInstallationID: inst.ID,
	})
	require.Error(t, err)
	require.Equal(t, domain.StatusInterrupted, result.Record.Status)
	return result, err
}

func resumeRestore(h *harness, inst domain.Installation) (ops.Result, error) {
	return ops.Restore(context.Background(), h.Deps, ops.RestoreOptions{
		Options:                 ops.Options{Force: true, Resume: true},
		ConfirmedInstallationID: inst.ID,
	})
}

// The case it exists for: hours of data back, then the session drops. The
// resume brings the release up and runs the smoke test, and restores nothing
// again. It continues the record, so the statement it files replaces the
// interrupted run's.
func TestAResumeAfterTheDataWentBackDoesNotRestoreItAgain(t *testing.T) {
	h, inst, _ := restoreHarness(t)
	before := statements(t, h)
	interrupted, err := interruptReapply(t, h, inst)
	require.Equal(t, []ports.RestorePart{ports.RestoreVolumes, ports.RestoreHook}, h.Backup.Restores)
	hint := domain.AsError(err).Hint
	assert.Contains(t, hint, "morzer restore --resume --force --confirm "+inst.ID)
	assert.Contains(t, hint, "`morzer status --clear-intervention="+interrupted.Record.ID+"` and then `morzer apply` starts the current "+
		"release instead and abandons the restore")

	// Done once, the checks of the backup are not done again: a backup
	// gone since must not fail a resume that no longer reads it.
	h.Backup.Fail["Verify"] = domain.BackupError(domain.ErrNotFound, "injected: pruned")
	h.Backup.Fail["Inspect"] = domain.BackupError(domain.ErrNotFound, "injected: pruned")
	h.Backup.Fail["CheckStagingSpace"] = domain.BackupError(domain.ErrNotFound, "injected: pruned")
	notHeld := notHeldWhileResumed(t, h, interrupted.Record.ID)
	resumed, err := resumeRestore(h, inst)

	require.NoError(t, err)
	notHeld()
	assert.Equal(t, domain.StatusSucceeded, resumed.Record.Status)
	assert.Equal(t, interrupted.Record.ID, resumed.Record.ID, "the resume started a record of its own")
	assert.Equal(t, []ports.RestorePart{ports.RestoreVolumes, ports.RestoreHook}, h.Backup.Restores,
		"the resume restored the data again")
	for _, s := range resumed.Record.Steps {
		assert.Equal(t, domain.StepSucceeded, s.Status, "step %s", s.ID)
	}

	assert.ElementsMatch(t, append(before, interrupted.Record.ID+".json"), statements(t, h),
		"the resume did not file its statement over the interrupted run's")
}

// statements names the attestations on disk.
func statements(t *testing.T, h *harness) []string {
	t.Helper()
	entries, err := os.ReadDir(h.Paths.AttestationsDir())
	require.NoError(t, err)
	var out []string
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".json" {
			out = append(out, e.Name())
		}
	}
	return out
}

// A restore refused for space has stopped nothing, and once space is freed the
// resume asks again and finishes: the check is safe to repeat, and the run
// journals it so (RFC 0081 decision 26).
func TestARestoreRefusedForSpaceResumesOnceThereIsRoom(t *testing.T) {
	h, inst, _ := restoreHarness(t)
	h.Backup.Fail["CheckStagingSpace"] = domain.BackupError(nil, "injected: this restore stages more than is free")
	h.Runtime.Calls = nil

	refused, err := restoreAll(h, inst)
	require.Error(t, err)
	assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a restore that does not fit")
	assert.Empty(t, h.Backup.Restores, "a part was restored past the refusal")

	delete(h.Backup.Fail, "CheckStagingSpace")
	resumed, err := resumeRestore(h, inst)

	require.NoError(t, err, "a restore refused before it stopped anything was not resumed")
	assert.Equal(t, refused.Record.ID, resumed.Record.ID, "the resume started a record of its own")
	assert.Equal(t, []ports.RestorePart{ports.RestoreVolumes, ports.RestoreHook}, h.Backup.Restores)
}

// A restore cut off after its check and before it stopped anything asks again
// when it resumes: space can go while it waits, and a resume that stopped the
// services first would be refused with the product down (RFC 0081 decision 26).
func TestAResumeThatStoppedNothingChecksTheSpaceAgain(t *testing.T) {
	ctx := context.Background()
	h, inst, ref := restoreHarness(t)
	var steps []domain.StepRecord
	for _, id := range []string{"verify-backup", "check-compatibility", "check-space"} {
		steps = append(steps, domain.StepRecord{ID: id, Status: domain.StepSucceeded})
	}
	for _, id := range []string{"stop-services", "restore-volumes", "restore-data", "reapply-release", "smoke-test"} {
		steps = append(steps, domain.StepRecord{ID: id, Status: domain.StepPending})
	}
	require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
		ID: "op-earlier", Type: domain.OpTypeRestore, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now().Add(time.Hour)), InstallationID: inst.ID,
		To: h.Release.Version(), Flags: map[string]string{"backup_id": ref.ID}, Steps: steps,
	}))
	h.Backup.Fail["CheckStagingSpace"] = domain.BackupError(nil, "injected: this restore stages more than is free")
	h.Runtime.Calls = nil

	_, err := resumeRestore(h, inst)

	require.Error(t, err, "a resume that stopped nothing went ahead without the space it needs")
	assert.Contains(t, err.Error(), "injected: this restore stages more than is free")
	assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a resume that does not fit")
	assert.Empty(t, h.Backup.Restores, "a part was restored past the refusal")

	delete(h.Backup.Fail, "CheckStagingSpace")
	resumed, err := resumeRestore(h, inst)

	require.NoError(t, err)
	assert.Equal(t, "op-earlier", resumed.Record.ID)
}

// A volume half-written is wiped and written again from the start.
func TestAResumeInterruptedWritingVolumesWritesThemAgain(t *testing.T) {
	h, inst, _ := restoreHarness(t)
	_, err := interruptRestore(t, h, inst, ports.RestoreVolumes, ops.RestoreOptions{})
	assert.Contains(t, domain.AsError(err).Hint, "restore --resume")

	resumed, err := resumeRestore(h, inst)

	require.NoError(t, err)
	assert.Equal(t, domain.StatusSucceeded, resumed.Record.Status)
	assert.Equal(t,
		[]ports.RestorePart{ports.RestoreVolumes, ports.RestoreVolumes, ports.RestoreHook},
		h.Backup.Restores)
}

// Nothing tells how far a hook got, so a restore cut off there is not resumed:
// the hint says so and names a fresh restore, and the resume is refused before
// anything runs.
func TestARestoreInterruptedInItsHookIsNotResumed(t *testing.T) {
	h, inst, ref := restoreHarness(t)
	_, err := interruptRestore(t, h, inst, ports.RestoreHook, ops.RestoreOptions{})
	hint := domain.AsError(err).Hint
	assert.Contains(t, hint, "would be refused")
	assert.Contains(t, hint, "morzer restore --backup "+ref.ID+" --force --confirm "+inst.ID)
	runs := len(h.Backup.Restores)

	_, err = resumeRestore(h, inst)

	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	assert.Len(t, h.Backup.Restores, runs, "a refused resume restored something")
}

// A release that declares its restore hook restartable has said it may run
// again from the start, so a restore cut off in the hook resumes and runs it
// again (RFC 0051 decision 1). The journal records the promise, which is what
// the resume reads (decision 5), and the hint names the resume.
func TestARestoreInterruptedInARestartableHookResumes(t *testing.T) {
	h, inst, _ := restartableRestoreHarness(t)
	interrupted, err := interruptRestore(t, h, inst, ports.RestoreHook, ops.RestoreOptions{})
	assert.Contains(t, domain.AsError(err).Hint, "morzer restore --resume --force --confirm "+inst.ID)
	assert.NotContains(t, domain.AsError(err).Hint, "would be refused")
	var data domain.StepRecord
	for _, s := range interrupted.Record.Steps {
		if s.ID == "restore-data" {
			data = s
		}
	}
	assert.True(t, data.Restartable, "the journal does not record the hook as restartable")

	resumed, err := resumeRestore(h, inst)

	require.NoError(t, err)
	assert.Equal(t, domain.StatusSucceeded, resumed.Record.Status)
	assert.Equal(t, interrupted.Record.ID, resumed.Record.ID)
	assert.Equal(t,
		[]ports.RestorePart{ports.RestoreVolumes, ports.RestoreHook, ports.RestoreHook},
		h.Backup.Restores, "the resume did not run the hook again, or wrote the volumes twice")
}

// The backup, the components and the cross-installation flag come from the
// record, and a flag that would name another restore is refused.
func TestAResumeRestoresWhatTheRestoreWasStartedWith(t *testing.T) {
	h, inst, older := restoreHarness(t)
	_, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)

	interrupted, _ := interruptRestore(t, h, inst, ports.RestoreVolumes, ops.RestoreOptions{
		BackupID:               older.ID,
		Components:             []ports.Component{ports.ComponentDatabase, ports.ComponentVolumes},
		AllowCrossInstallation: true,
	})
	assert.Equal(t, older.ID, interrupted.Record.Flags["backup_id"])

	for name, opts := range map[string]ops.RestoreOptions{
		"--backup":                   {BackupID: older.ID},
		"--component":                {Components: []ports.Component{ports.ComponentDatabase}},
		"--allow-cross-installation": {AllowCrossInstallation: true},
	} {
		opts.Options = ops.Options{Force: true, Resume: true}
		opts.ConfirmedInstallationID = inst.ID
		_, err := ops.Restore(context.Background(), h.Deps, opts)
		require.Error(t, err, name)
		assert.Equal(t, domain.ExitUsage, domain.ExitCode(err), name)
		assert.Contains(t, err.Error(), name)
	}

	var asked []ports.RestoreOptions
	h.Backup.OnRestore = func(_ context.Context, o ports.RestoreOptions) error {
		asked = append(asked, o)
		return nil
	}
	resumed, err := resumeRestore(h, inst)

	require.NoError(t, err)
	assert.Equal(t, older.ID, resumed.Record.Flags["backup_id"])
	require.Len(t, asked, 2)
	for _, o := range asked {
		assert.Equal(t, []ports.Component{ports.ComponentDatabase, ports.ComponentVolumes}, o.Components)
		assert.True(t, o.Force, "the cross-installation authorisation was not carried")
	}
}

// A fresh restore still runs over an unfinished one: it starts a record of its
// own, and the old one is left for --clear-intervention (RFC 0051 decision
// 14).
func TestAFreshRestoreRunsOverAnUnfinishedOne(t *testing.T) {
	h, inst, _ := restoreHarness(t)
	interrupted, _ := interruptRestore(t, h, inst, ports.RestoreHook, ops.RestoreOptions{})

	fresh, err := ops.Restore(context.Background(), h.Deps, ops.RestoreOptions{
		Options: ops.Options{Force: true}, ConfirmedInstallationID: inst.ID,
	})

	require.NoError(t, err)
	assert.NotEqual(t, interrupted.Record.ID, fresh.Record.ID)
	assert.Equal(t, domain.StatusSucceeded, fresh.Record.Status)
}

// A resume is confirmed again, as the restore was.
func TestAResumeIsConfirmedAgain(t *testing.T) {
	h, inst, _ := restoreHarness(t)
	_, _ = interruptRestore(t, h, inst, ports.RestoreVolumes, ops.RestoreOptions{})

	for _, opts := range []ops.RestoreOptions{
		{Options: ops.Options{Resume: true}, ConfirmedInstallationID: inst.ID},
		{Options: ops.Options{Resume: true, Force: true}},
	} {
		_, err := ops.Restore(context.Background(), h.Deps, opts)
		require.Error(t, err)
		assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	}
	assert.Equal(t, []ports.RestorePart{ports.RestoreVolumes}, h.Backup.Restores)
}

// Anything but a backup since the restore began refuses the resume, naming a
// fresh restore: an apply may have written to the volumes already put back,
// and a stop changes the steps. Either runs only once the restore, cut off
// past the point of no return, is cleared (#810).
func TestAResumeIsRefusedOverAnOperationThatCameAfter(t *testing.T) {
	for name, tc := range map[string]struct {
		between func(t *testing.T, h *harness)
		refused bool
	}{
		"apply": {func(t *testing.T, h *harness) {
			_, err := ops.ClearIntervention(context.Background(), h.Deps, "")
			require.NoError(t, err)
			_, err = ops.Apply(context.Background(), h.Deps, ops.Options{})
			require.NoError(t, err)
		}, true},
		"stop": {func(t *testing.T, h *harness) {
			_, err := ops.ClearIntervention(context.Background(), h.Deps, "")
			require.NoError(t, err)
			_, err = ops.Stop(context.Background(), h.Deps, ops.StopOptions{})
			require.NoError(t, err)
		}, true},
		"backup": {func(t *testing.T, h *harness) {
			_, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
			require.NoError(t, err)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			h, inst, ref := restoreHarness(t)
			_, _ = interruptReapply(t, h, inst)
			tc.between(t, h)

			_, err := resumeRestore(h, inst)

			if !tc.refused {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
			assert.Contains(t, err.Error(), name)
			assert.Contains(t, domain.AsError(err).Hint, "morzer restore --backup "+ref.ID)
		})
	}
}

// An apply resumed since the restore began ran after it, though it keeps the
// ID and start time of a run from before: the resume is refused (#600).
func TestAResumeIsRefusedOverAnApplyResumedSinceItBegan(t *testing.T) {
	h, inst, ref := restoreHarness(t)
	ctx := context.Background()
	before := domain.OperationRecord{
		SchemaVersion: domain.OperationSchemaVersion, ID: "op_apply_before", Type: domain.OpTypeApply,
		Status: domain.StatusFailed, StartedAt: domain.NewTime(h.Deps.Now().Add(-time.Hour)),
	}
	require.NoError(t, h.Deps.State.AppendOperation(ctx, before))
	_, _ = interruptReapply(t, h, inst)
	resumed := before
	resumed.FinishedAt = domain.NewTime(h.Deps.Now())
	require.NoError(t, h.Deps.State.AppendOperation(ctx, resumed))

	_, err := resumeRestore(h, inst)
	require.Error(t, err, "a restore resumed over an apply that ran since it began")
	assert.Contains(t, err.Error(), "apply op_apply_before ran after it began")
	assert.Contains(t, domain.AsError(err).Hint, "morzer restore --backup "+ref.ID)
}

// A restore that crashed blocks every converge, and the gate names the command
// that finishes it -- unless it crashed in the hook, which the resume refuses.
func TestTheGateNamesTheResumeOfAnUnfinishedRestore(t *testing.T) {
	for name, tc := range map[string]struct {
		steps  []domain.StepRecord
		resume bool
	}{
		"in the volumes": {[]domain.StepRecord{
			{ID: "verify-backup", Status: domain.StepSucceeded, Restartable: true},
			{ID: "restore-volumes", Status: domain.StepRunning, Restartable: true},
		}, true},
		"in the hook": {[]domain.StepRecord{
			{ID: "restore-volumes", Status: domain.StepSucceeded, Restartable: true},
			{ID: "restore-data", Status: domain.StepRunning},
		}, false},
		// A release that declared its hook restartable, as the journal
		// recorded it (RFC 0051 decision 5).
		"in a restartable hook": {[]domain.StepRecord{
			{ID: "restore-volumes", Status: domain.StepSucceeded, Restartable: true},
			{ID: "restore-data", Status: domain.StepRunning, Restartable: true},
		}, true},
		// Stopped once its last step was journaled, before the restore
		// was: a resume only closes it (#671).
		"after its last step": {[]domain.StepRecord{
			{ID: "restore-volumes", Status: domain.StepSucceeded, Restartable: true},
			{ID: "restore-data", Status: domain.StepSucceeded},
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			inst := h.install()
			h.setHookEnv()
			applyBaseline(t, h)
			require.NoError(t, h.Deps.State.AppendOperation(context.Background(), domain.OperationRecord{
				ID: "op-crashed", Type: domain.OpTypeRestore, Status: domain.StatusRunning,
				StartedAt: domain.NewTime(time.Now()), InstallationID: inst.ID, Steps: tc.steps,
			}))

			_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})

			require.Error(t, err)
			named := "morzer restore --resume --force --confirm " + inst.ID
			if tc.resume {
				assert.Contains(t, err.Error()+domain.AsError(err).Hint, named)
			} else {
				assert.NotContains(t, err.Error()+domain.AsError(err).Hint, "--resume")
			}
		})
	}
}

// A restore that crashed while it wrote the volumes blocks every converge until
// a person looks; once they cleared it, the resume writes the volumes again
// and finishes.
func TestAClearedRestoreResumes(t *testing.T) {
	h, inst, _ := restoreHarness(t)
	interrupted, _ := interruptRestore(t, h, inst, ports.RestoreVolumes, ops.RestoreOptions{})
	crashed := interrupted.Record
	crashed.Status = domain.StatusRunning
	crashed.Steps[4].Status = domain.StepRunning
	require.Equal(t, "restore-volumes", crashed.Steps[4].ID)
	require.NoError(t, h.Deps.State.AppendOperation(context.Background(), crashed))

	_, err := ops.ClearIntervention(context.Background(), h.Deps, crashed.ID)
	require.NoError(t, err)
	resumed, err := resumeRestore(h, inst)

	require.NoError(t, err)
	assert.Equal(t, crashed.ID, resumed.Record.ID)
	assert.Equal(t,
		[]ports.RestorePart{ports.RestoreVolumes, ports.RestoreVolumes, ports.RestoreHook},
		h.Backup.Restores)
}

// A data step that fails leaves the product down rather than starting it over
// data the restore half-wrote, and the restore, once cleared, resumes from that
// step (RFC 0051 decision 11). The services were started again by the undo of
// `stop-services`, which also left a record no resume could continue.
func TestAFailedDataStepLeavesTheProductDownAndResumes(t *testing.T) {
	h, inst, _ := restoreHarness(t)
	h.Backup.OnRestore = func(_ context.Context, o ports.RestoreOptions) error {
		if o.Part == ports.RestoreVolumes {
			return domain.BackupError(nil, "injected: the disk filled")
		}
		return nil
	}
	calls := len(h.Runtime.Calls)

	failed, err := ops.Restore(context.Background(), h.Deps, ops.RestoreOptions{
		Options: ops.Options{Force: true}, ConfirmedInstallationID: inst.ID,
	})
	h.Backup.OnRestore = nil

	require.Error(t, err)
	assert.Equal(t, domain.StatusManualIntervention, failed.Record.Status)
	assert.Contains(t, domain.AsError(err).Hint, "morzer restore --resume --force --confirm "+inst.ID)
	assert.NotContains(t, h.callsSince(calls), "Up", "the product was started over half-restored data")
	for _, s := range failed.Record.Steps {
		if s.ID == "stop-services" {
			assert.Equal(t, domain.StepSucceeded, s.Status, "stop-services was undone")
		}
	}

	_, err = ops.ClearIntervention(context.Background(), h.Deps, failed.Record.ID)
	require.NoError(t, err)
	resumed, err := resumeRestore(h, inst)

	require.NoError(t, err)
	assert.Equal(t, failed.Record.ID, resumed.Record.ID)
	assert.Equal(t,
		[]ports.RestorePart{ports.RestoreVolumes, ports.RestoreVolumes, ports.RestoreHook},
		h.Backup.Restores)
}

// A hook that fails is not resumed, as one cut off is not, and the hint names
// the fresh restore instead; the product is left down all the same.
func TestAFailedRestoreHookNamesAFreshRestore(t *testing.T) {
	h, inst, ref := restoreHarness(t)
	h.Backup.OnRestore = func(_ context.Context, o ports.RestoreOptions) error {
		if o.Part == ports.RestoreHook {
			return domain.BackupError(nil, "injected: the database refused the dump")
		}
		return nil
	}
	calls := len(h.Runtime.Calls)

	failed, err := ops.Restore(context.Background(), h.Deps, ops.RestoreOptions{
		Options: ops.Options{Force: true}, ConfirmedInstallationID: inst.ID,
	})
	h.Backup.OnRestore = nil

	require.Error(t, err)
	assert.Equal(t, domain.StatusManualIntervention, failed.Record.Status)
	assert.NotContains(t, h.callsSince(calls), "Up", "the product was started over half-restored data")
	hint := domain.AsError(err).Hint
	assert.Contains(t, hint, "a resume would be refused")
	assert.Contains(t, hint, "morzer restore --backup "+ref.ID+" --force --confirm "+inst.ID)
}

// A re-apply that fails after the data went back cannot be rolled back over
// either: it needs a person, and its resume brings the release up without
// restoring the data again. It was reported as "earlier changes were rolled
// back", which was untrue of the data, and no resume could continue it.
func TestAFailedReapplyAfterTheDataWentBackResumes(t *testing.T) {
	h, inst, _ := restoreHarness(t)
	// The re-apply's up fails; any later one would succeed.
	h.Runtime.Fail["Up"] = domain.RuntimeError(nil, "injected: the release does not start")
	h.Runtime.OnCall = func(method string) {
		if method == "Up" {
			delete(h.Runtime.Fail, "Up")
		}
	}

	failed, err := ops.Restore(context.Background(), h.Deps, ops.RestoreOptions{
		Options: ops.Options{Force: true}, ConfirmedInstallationID: inst.ID,
	})
	h.Runtime.OnCall = nil

	require.Error(t, err)
	assert.Equal(t, domain.StatusManualIntervention, failed.Record.Status)
	assert.NotContains(t, err.Error(), "rolled back")
	assert.Contains(t, domain.AsError(err).Hint, "morzer restore --resume --force --confirm "+inst.ID)

	_, err = ops.ClearIntervention(context.Background(), h.Deps, failed.Record.ID)
	require.NoError(t, err)
	resumed, err := resumeRestore(h, inst)

	require.NoError(t, err)
	assert.Equal(t, failed.Record.ID, resumed.Record.ID)
	assert.Equal(t, []ports.RestorePart{ports.RestoreVolumes, ports.RestoreHook}, h.Backup.Restores,
		"the resume restored the data again")
}

// A resume that starts at the re-apply skips the data steps, and still does not
// roll back over them when the re-apply fails: the step passes the point itself.
func TestAResumedReapplyThatFailsCanBeResumedAgain(t *testing.T) {
	h, inst, _ := restoreHarness(t)
	_, _ = interruptReapply(t, h, inst)
	h.Runtime.Fail["Up"] = domain.RuntimeError(nil, "injected: the release does not start")
	h.Runtime.OnCall = func(method string) {
		if method == "Up" {
			delete(h.Runtime.Fail, "Up")
		}
	}

	failed, err := resumeRestore(h, inst)
	h.Runtime.OnCall = nil

	require.Error(t, err)
	assert.Equal(t, domain.StatusManualIntervention, failed.Record.Status)
	_, err = ops.ClearIntervention(context.Background(), h.Deps, failed.Record.ID)
	require.NoError(t, err)
	resumed, err := resumeRestore(h, inst)
	require.NoError(t, err)
	assert.Equal(t, domain.StatusSucceeded, resumed.Record.Status)
	assert.Equal(t, []ports.RestorePart{ports.RestoreVolumes, ports.RestoreHook}, h.Backup.Restores)
}

// Retention keeps the backup an unfinished restore reads, including one waiting
// on intervention.
func TestRetentionKeepsTheBackupAnUnfinishedRestoreReads(t *testing.T) {
	for name, interrupt := range map[string]func(t *testing.T, h *harness, inst domain.Installation){
		"interrupted": func(t *testing.T, h *harness, inst domain.Installation) {
			_, _ = interruptRestore(t, h, inst, ports.RestoreVolumes, ops.RestoreOptions{})
		},
		"waiting on intervention": func(t *testing.T, h *harness, inst domain.Installation) {
			h.Backup.OnRestore = func(context.Context, ports.RestoreOptions) error {
				return domain.BackupError(nil, "injected")
			}
			defer func() { h.Backup.OnRestore = nil }()
			result, err := ops.Restore(context.Background(), h.Deps, ops.RestoreOptions{
				Options: ops.Options{Force: true}, ConfirmedInstallationID: inst.ID,
			})
			require.Error(t, err)
			require.Equal(t, domain.StatusManualIntervention, result.Record.Status)
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, inst, read := restoreHarness(t)
			inst.Policy.RetainBackups = 1
			require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
			interrupt(t, h, inst)

			for range 2 {
				_, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual", Prune: true})
				require.NoError(t, err)
			}

			assert.Contains(t, backupIDs(t, h), read.ID, "retention pruned the backup the restore reads")
			assert.Len(t, backupIDs(t, h), 2, "more than one backup outlived the policy")
		})
	}
}

// Once the restore finishes, its backup is pruned like any other.
func TestRetentionLetsTheBackupGoOnceTheRestoreFinishes(t *testing.T) {
	h, inst, read := restoreHarness(t)
	inst.Policy.RetainBackups = 1
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
	_, _ = interruptRestore(t, h, inst, ports.RestoreVolumes, ops.RestoreOptions{})
	_, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual", Prune: true})
	require.NoError(t, err)
	require.Contains(t, backupIDs(t, h), read.ID)

	_, err = resumeRestore(h, inst)
	require.NoError(t, err)
	_, err = ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual", Prune: true})
	require.NoError(t, err)

	assert.NotContains(t, backupIDs(t, h), read.ID)
}

func backupIDs(t *testing.T, h *harness) []string {
	t.Helper()
	refs, err := h.Backup.List(context.Background())
	require.NoError(t, err)
	ids := make([]string, len(refs))
	for i, r := range refs {
		ids[i] = r.ID
	}
	return ids
}

// The check a resume makes again sweeps what a killed restore staged, so it
// runs under the deployment lock: before the lock, a resume started while
// another restore runs would remove that restore's staging and only then be
// refused (RFC 0081 decision 36).
func TestAResumeChecksTheSpaceOnlyOnceItHoldsTheLock(t *testing.T) {
	ctx := context.Background()
	h, inst, ref := restoreHarness(t)
	var steps []domain.StepRecord
	for _, id := range []string{"verify-backup", "check-compatibility", "check-space"} {
		steps = append(steps, domain.StepRecord{ID: id, Status: domain.StepSucceeded})
	}
	for _, id := range []string{"stop-services", "restore-volumes", "restore-data", "reapply-release", "smoke-test"} {
		steps = append(steps, domain.StepRecord{ID: id, Status: domain.StepPending})
	}
	require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
		ID: "op-earlier", Type: domain.OpTypeRestore, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now().Add(time.Hour)), InstallationID: inst.ID,
		To: h.Release.Version(), Flags: map[string]string{"backup_id": ref.ID}, Steps: steps,
	}))
	// The check reached at all is the failure: it is what sweeps.
	h.Backup.Fail["CheckStagingSpace"] = domain.BackupError(nil, "injected: the check ran")
	release, err := h.Locker.Acquire(ctx, "deployment", ports.LockOptions{
		Owner: ports.LockOwner{PID: 4321, Type: "restore"},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = release() })

	_, err = resumeRestore(h, inst)

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "injected: the check ran",
		"the resume swept the staging of an operation holding the lock")
}

// A restore or a return cut off once it began writing the data holds back
// every converge, as one a crash left running does, and the gate names the
// resume; `--clear-intervention` lets it go. Cut off before, it left nothing a
// converge cannot run over, and holds nothing back (#810).
func TestAnInterruptionPastThePointOfNoReturnHoldsTheNextConverge(t *testing.T) {
	interruptAt := func(t *testing.T, h *harness, inst domain.Installation, call string) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.Runtime.OnCall = func(method string) {
			if method == call {
				cancel()
			}
		}
		h.Runtime.Fail[call] = context.Canceled
		defer func() {
			h.Runtime.OnCall = nil
			delete(h.Runtime.Fail, call)
		}()
		result, err := ops.Restore(ctx, h.Deps, ops.RestoreOptions{
			Options: ops.Options{Force: true}, ConfirmedInstallationID: inst.ID,
		})
		require.Error(t, err)
		require.Equal(t, domain.StatusInterrupted, result.Record.Status)
	}
	for name, tc := range map[string]struct {
		interrupt func(t *testing.T) (*harness, domain.Installation)
		held      bool
	}{
		"a restore writing the volumes": {func(t *testing.T) (*harness, domain.Installation) {
			h, inst, _ := restoreHarness(t)
			_, _ = interruptRestore(t, h, inst, ports.RestoreVolumes, ops.RestoreOptions{})
			return h, inst
		}, true},
		"a restore stopping the services": {func(t *testing.T) (*harness, domain.Installation) {
			h, inst, _ := restoreHarness(t)
			interruptAt(t, h, inst, "Down")
			return h, inst
		}, false},
		"a return once the pointer moved": {func(t *testing.T) (*harness, domain.Installation) {
			h, inst, rebind := returnHarness(t)
			interruptReturnAt(t, h, inst, rebind, "Up")
			return h, inst
		}, true},
		"a return stopping the release it leaves": {func(t *testing.T) (*harness, domain.Installation) {
			h, inst, rebind := returnHarness(t)
			// Whatever it ends as, interrupted or rolled back, it is short
			// of the data and holds nothing.
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h.Runtime.OnCall = func(method string) {
				if method == "Down" && ctx.Err() == nil {
					cancel()
					delete(h.Runtime.Fail, "Down")
				}
			}
			h.Runtime.Fail["Down"] = context.Canceled
			_, err := returnWith(ctx, h, inst, "")
			require.ErrorIs(t, err, domain.ErrInterrupted)
			h.Runtime.OnCall = nil
			rebind()
			return h, inst
		}, false},
	} {
		for verb, run := range map[string]func(h *harness) error{
			"apply": func(h *harness) error {
				_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
				return err
			},
			"start": func(h *harness) error {
				_, err := ops.Start(context.Background(), h.Deps, ops.Options{})
				return err
			},
			"the start at boot": func(h *harness) error {
				_, err := ops.Apply(context.Background(), h.Deps, ops.Options{Startup: true})
				return err
			},
		} {
			t.Run(name+", then "+verb, func(t *testing.T) {
				h, inst := tc.interrupt(t)
				// Status lists what the gate holds, with the resume (#856).
				status, err := ops.GetStatus(context.Background(), h.Deps)
				require.NoError(t, err)
				if tc.held {
					require.Len(t, status.NeedsAttention, 1, "status does not list what holds the converge back")
					assert.Contains(t, status.NeedsAttention[0].Remedy,
						"morzer restore --resume --force --confirm "+inst.ID)
					assert.Contains(t, status.NeedsAttention[0].Remedy,
						"`morzer status --clear-intervention="+status.NeedsAttention[0].ID+"`")
				} else {
					assert.Empty(t, status.NeedsAttention, "status lists what holds nothing back")
				}
				calls := len(h.Runtime.Calls)

				err = run(h)

				if !tc.held {
					require.NoError(t, err)
					return
				}
				require.Error(t, err, "%s ran over what the interrupted operation left", verb)
				assert.Equal(t, domain.ExitPreflight, domain.ExitCode(err))
				assert.Contains(t, err.Error(), "did not finish")
				assert.Contains(t, err.Error(), "past its point of no return")
				assert.Contains(t, domain.AsError(err).Hint, "morzer restore --resume --force --confirm "+inst.ID)
				assert.Empty(t, h.callsSince(calls), "the refusal came after the runtime was called")
				doctor, derr := ops.Doctor(context.Background(), h.Deps)
				require.NoError(t, derr)
				assert.Equal(t, "fail", findCheck(t, doctor, "config.operations").Status)

				cleared, err := ops.ClearIntervention(context.Background(), h.Deps, "")
				require.NoError(t, err)
				assert.Contains(t, cleared.Summary, "interrupted past its point of no return")
				require.NoError(t, run(h), "the cleared record still held it back")
			})
		}
	}
}
