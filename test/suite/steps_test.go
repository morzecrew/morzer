package suite

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// The step bodies each operation only reaches when something specific has gone
// wrong. Three ports the harness never failed before -- the supervisor, the
// renderer, and the state store on a read-only filesystem -- plus the fixtures
// nothing had built: an unfinished operation for `--resume`, a host with a
// supervisor, and a machine that has already been through a recovery.

func TestConfigurationRenderingFailuresStopTheApply(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	h.Renderer.Err = domain.ValidationError(errInjected,
		"template references an undefined value")
	h.Deps.Renderer = h.Renderer

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.Error(t, err, "a configuration file that could not be rendered was "+
		"reported as written, so the product starts against whatever was there before")
	assert.Contains(t, err.Error(), "undefined value")
}

// TestConfigurationIsWrittenWhereTheManifestSaysAndNowhereElse.
func TestConfigurationRenderingWritesEveryDeclaredFile(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)

	target := filepath.Join(h.Root, "etc", "demo", "application.yaml")
	info, err := os.Stat(target)
	require.NoError(t, err, "the declared configuration file was not written")

	// The manifest declares 0640: a configuration file naming secret paths
	// should not be world-readable.
	assert.Equal(t, os.FileMode(0o640), info.Mode().Perm())
}

// TestAStateStoreThatCannotBeWrittenFailsTheOperation is the read-only /var
// case, provoked for real rather than through a fake.
func TestAStateStoreThatCannotBeWrittenFailsTheOperation(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}

	h := newHarness(t)
	h.install()
	h.setHookEnv()

	etc := h.Paths.EtcDir
	require.NoError(t, os.Chmod(etc, 0o500))
	t.Cleanup(func() { _ = os.Chmod(etc, 0o700) })

	_, err := ops.ConfigSet(context.Background(), h.Deps, ops.ConfigSetOptions{
		Set: map[string]string{"log_level": "debug"},
	})
	require.Error(t, err, "a parameter change was reported recorded on a filesystem "+
		"that could not be written")
}

// TestSupervisorFailuresDuringInit. Installing units is the last thing `init`
// does, and a failure there must not leave an installation that believes it is
// managed by systemd when it is not.
// realIdentity writes the machine key `init` verifies on disk.
//
// The fake secret store keeps its values in memory, so nothing creates the age
// identity that `init` then checks is 0400. Writing it with the real generator
// keeps the check meaningful rather than stubbing it out.
func realIdentity(t *testing.T, h *harness) {
	t.Helper()
	_, err := sopsage.GenerateIdentity(h.Paths.AgeIdentityFile())
	require.NoError(t, err)
}

func TestSupervisorFailuresDuringInit(t *testing.T) {
	cases := map[string]string{
		"the units cannot be written": "InstallUnits",
		"the daemon will not reload":  "InstallUnits",
	}

	for name, method := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.setHookEnv()
			realIdentity(t, h)
			h.Supervisor.Present = true
			h.Supervisor.Fail[method] = domain.Internal(errInjected,
				"systemctl daemon-reload failed")
			h.Deps.Supervisor = h.Supervisor

			_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{
				Product: "demo", NoRecoveryKey: true, InstallUnits: true,
			})
			require.Error(t, err, "init reported success after the unit step failed")
		})
	}
}

// TestInitInstallsUnitsWhenASupervisorIsPresent covers the step nothing
// reached before, because no test had a host with a supervisor.
func TestInitInstallsUnitsWhenASupervisorIsPresent(t *testing.T) {
	h := newHarness(t)
	h.setHookEnv()
	realIdentity(t, h)
	h.Supervisor.Present = true
	h.Deps.Supervisor = h.Supervisor

	_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{
		Product: "demo", NoRecoveryKey: true, InstallUnits: true,
		BackupSchedule: "daily",
	})
	require.NoError(t, err)

	assert.NotEmpty(t, h.Supervisor.Installed,
		"a host with systemd got no units, so nothing starts it at boot")

	// The schedule was asked for, so a timer has to exist alongside the
	// service: a backup schedule with no timer is a promise nothing keeps.
	var sawTimer bool
	for name := range h.Supervisor.Installed {
		if strings.Contains(name, "timer") {
			sawTimer = true
		}
	}
	assert.True(t, sawTimer, "a backup schedule was configured but no timer was "+
		"installed: %v", keysOf(h.Supervisor.Installed))
}

// TestInitWithoutASupervisorSaysSoRatherThanFailing. A container host has no
// systemd, and refusing to install there would be the manager overreaching.
func TestInitWithoutASupervisorSaysSoRatherThanFailing(t *testing.T) {
	h := newHarness(t)
	h.setHookEnv()
	realIdentity(t, h)
	h.Supervisor.Present = false
	h.Deps.Supervisor = h.Supervisor

	_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{
		Product: "demo", NoRecoveryKey: true, InstallUnits: true,
	})
	require.NoError(t, err, "a host with no supervisor could not be initialised")
	assert.Empty(t, h.Supervisor.Installed)
}

// TestANewInstallationIDIsNotAnOperationID. Both used to be minted by
// NewOperationID, so an installation id read `op_…` beside the journal's
// operation ids and could be mistaken for one of them.
func TestANewInstallationIDIsNotAnOperationID(t *testing.T) {
	h := newHarness(t)
	h.setHookEnv()
	realIdentity(t, h)

	result, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{
		Product: "demo", NoRecoveryKey: true,
	})
	require.NoError(t, err)

	inst, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(inst.ID, "inst_"), "the installation id is %q", inst.ID)
	assert.Len(t, inst.ID, len("inst_")+26, "the prefix and a ULID")
	assert.True(t, strings.HasPrefix(result.Record.ID, "op_"), "the operation id is %q", result.Record.ID)
}

// TestDoctorReportsUnitsAndBackups covers the two checks that need a
// supervisor and a backup history to say anything at all.
func TestDoctorReportsUnitsAndBackups(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	h.Supervisor.Present = true
	h.Deps.Supervisor = h.Supervisor

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	ids := map[string]events.CheckStatus{}
	for _, r := range report.Results {
		ids[r.ID] = r.Status
	}

	// A host with systemd and no units installed is a host that will not
	// come back after a reboot, and doctor is where that is noticed.
	assert.Contains(t, ids, "system.units")
	assert.Contains(t, ids, "backup.freshness")

	// A machine that has never taken a backup is a finding, not a failure
	// of doctor.
	assert.NotEqual(t, events.CheckFail, ids["backup.freshness"],
		"never having taken a backup made doctor itself fail")
}

// TestResumeStartsFromTheStepThatDidNotFinish is the whole point of the
// journal: after a crash, `--resume` picks up rather than starting over.
//
// The crash is simulated as the artifact it leaves -- a journal record whose
// status is still running, with one step journaled as in flight -- because a
// failed apply compensates cleanly and leaves nothing to resume, which is how
// an earlier version of this test managed to skip on every run for as long as
// nobody noticed. The step list comes from a real apply, so a pipeline change
// breaks this fixture loudly rather than silently diverging from it.
func TestResumeStartsFromTheStepThatDidNotFinish(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	ctx := context.Background()

	// A clean apply, to learn the step list a real journal record holds.
	clean, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	require.Equal(t, domain.StatusSucceeded, clean.Record.Status)

	// The record a SIGKILL mid-`start-services` leaves behind: the
	// operation still running, that step in flight, everything after it
	// pending. AppendOperation is exactly the write the dying process had
	// already completed.
	crashed := clean.Record
	crashed.ID = "op-killed-mid-apply"
	crashed.Status = domain.StatusRunning
	crashed.FinishedAt = domain.Time{}
	// The crashed run started after the clean one; --resume acts on the
	// newest record of the type.
	crashed.StartedAt = domain.NewTime(time.Now().Add(time.Second))
	crashed.Steps = append([]domain.StepRecord(nil), clean.Record.Steps...)
	resumeFrom := -1
	for i := range crashed.Steps {
		switch {
		case crashed.Steps[i].ID == "start-services":
			resumeFrom = i
			crashed.Steps[i].Status = domain.StepRunning
		case resumeFrom == -1:
			crashed.Steps[i].Status = domain.StepSucceeded
		default:
			crashed.Steps[i].Status = domain.StepPending
		}
	}
	require.NotEqual(t, -1, resumeFrom,
		"the apply pipeline no longer has a start-services step; update this fixture")
	require.NoError(t, h.Deps.State.AppendOperation(ctx, crashed))

	unfinished, err := h.Deps.State.UnfinishedOperations(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, unfinished, "a running record must surface as unfinished")

	// The resume continues that operation rather than refusing or starting
	// a new one.
	notHeld := notHeldWhileResumed(t, h, crashed.ID)
	second, err := ops.Apply(ctx, h.Deps, ops.Options{Resume: true})
	require.NoError(t, err, "an operation that could be resumed was refused")
	notHeld()
	assert.Equal(t, domain.StatusSucceeded, second.Record.Status)
	assert.Equal(t, crashed.ID, second.Record.ID,
		"a resumed run continues the same operation rather than starting a new one")

	// Every step before the crash point is either carried as its journaled
	// credit or re-ran cleanly; none may end the resumed run failed.
	for i := 0; i < resumeFrom; i++ {
		s := second.Record.Steps[i]
		assert.Contains(t,
			[]domain.StepStatus{domain.StepSucceeded, domain.StepSkipped}, s.Status,
			"step %q did not come through the resume cleanly", s.ID)
	}
}

// TestResumeFindsAnInterruptedOperation: an operator's Ctrl-C journals the
// operation as interrupted -- which is terminal and needs no attention, so it
// never appears in UnfinishedOperations. `--resume` has to find it anyway;
// "resume it with `morzer apply --resume`" is what the operator was told.
func TestResumeFindsAnInterruptedOperation(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	ctx := context.Background()

	clean, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)

	interrupted := clean.Record
	interrupted.ID = "op-ctrl-c"
	interrupted.Status = domain.StatusInterrupted
	interrupted.StartedAt = domain.NewTime(time.Now().Add(time.Second))
	interrupted.Steps = append([]domain.StepRecord(nil), clean.Record.Steps...)
	seen := false
	for i := range interrupted.Steps {
		switch {
		case interrupted.Steps[i].ID == "health-checks":
			seen = true
			interrupted.Steps[i].Status = domain.StepInterrupted
		case !seen:
			interrupted.Steps[i].Status = domain.StepSucceeded
		default:
			interrupted.Steps[i].Status = domain.StepPending
		}
	}
	require.True(t, seen, "the apply pipeline no longer has a health-checks step; update this fixture")
	require.NoError(t, h.Deps.State.AppendOperation(ctx, interrupted))

	resumed, err := ops.Apply(ctx, h.Deps, ops.Options{Resume: true})
	require.NoError(t, err, "an interrupted operation was not found or not resumed")
	assert.Equal(t, interrupted.ID, resumed.Record.ID)
	assert.Equal(t, domain.StatusSucceeded, resumed.Record.Status)
}

// TestAnUnfinishedOperationBlocksANewOne: the requires-manual-intervention
// flag exists to stop automation proceeding over a state a human has not
// looked at, and the preflight gate is where that stops -- a reboot's `apply
// --startup` above all. Clearing the flag is what re-opens the road.
func TestAnUnfinishedOperationBlocksANewOne(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	ctx := context.Background()

	require.NoError(t, h.Deps.State.AppendOperation(ctx,
		domain.OperationRecord{
			ID: "op-stuck", Type: domain.OpTypeUpdate,
			Status: domain.StatusManualIntervention, StartedAt: domain.NewTime(time.Now()),
		}))

	// It is genuinely recorded as needing attention...
	unfinished, err := h.Deps.State.UnfinishedOperations(ctx)
	require.NoError(t, err)
	require.Len(t, unfinished, 1)
	require.True(t, unfinished[0].Status.NeedsAttention())

	// ...so `apply` refuses, naming the operation and the way forward.
	_, err = ops.Apply(ctx, h.Deps, ops.Options{})
	require.Error(t, err, "apply proceeded over an operation flagged for manual intervention")
	assert.Contains(t, domain.AsError(err).Error(), "op-stuck",
		"the refusal must name the operation that blocks it")

	// A human acknowledging the state is exactly what clears the road.
	_, err = ops.ClearIntervention(ctx, h.Deps, "op-stuck")
	require.NoError(t, err)

	_, err = ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err, "clearing the flag must let the next operation run")
}

// TestAJournalRecordThisBuildCannotInterpretBlocksAndClears.
//
// A downgrade after an upgrade, or a damaged line: the journal holds a status
// this manager has no meaning for. It used to be treated as a finished
// operation needing nobody's attention -- invisible in `status`, invisible in
// `doctor`, and no obstacle to an `apply --startup` at the next reboot. Failing
// closed is only safe if there is a way out, so the escape hatch is the same
// one every other blocked state uses.
func TestAJournalRecordThisBuildCannotInterpretBlocksAndClears(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	ctx := context.Background()

	require.NoError(t, h.Deps.State.AppendOperation(ctx,
		domain.OperationRecord{
			ID: "op-from-the-future", Type: domain.OpTypeUpdate,
			Status:    domain.OperationStatus("quiesced-pending-review"),
			StartedAt: domain.NewTime(time.Now()),
		}))

	unfinished, err := h.Deps.State.UnfinishedOperations(ctx)
	require.NoError(t, err)
	require.Len(t, unfinished, 1,
		"a record this build cannot interpret vanished from the unfinished list")

	_, err = ops.Apply(ctx, h.Deps, ops.Options{})
	require.Error(t, err, "apply proceeded over a record it cannot interpret")
	assert.Contains(t, domain.AsError(err).Error(), "op-from-the-future")

	_, err = ops.ClearIntervention(ctx, h.Deps, "op-from-the-future")
	require.NoError(t, err, "the fail-closed state has no way out")

	_, err = ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
}

// TestAnAbandonedRunningOperationCanBeCleared: a SIGKILL leaves a record
// journaled as running forever. When its in-flight step is not safe to repeat,
// `--resume` rightly refuses -- so acknowledging the record with
// `--clear-intervention` must be the road back, or the gate would block every
// future operation with no exit.
func TestAnAbandonedRunningOperationCanBeCleared(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	ctx := context.Background()

	require.NoError(t, h.Deps.State.AppendOperation(ctx,
		domain.OperationRecord{
			ID: "op-dead-process", Type: domain.OpTypeUpdate,
			Status: domain.StatusRunning, StartedAt: domain.NewTime(time.Now()),
		}))

	_, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.Error(t, err, "apply proceeded over a record a dead process left running")

	// Resume genuinely refuses this record -- it journaled no steps this
	// manager can continue from -- which is why acknowledging it has to be
	// the road back.
	_, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{Options: ops.Options{Resume: true}})
	require.Error(t, err, "an empty running record was resumed")

	_, err = ops.ClearIntervention(ctx, h.Deps, "op-dead-process")
	require.NoError(t, err, "the abandoned running record could not be acknowledged")

	_, err = ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err, "clearing the abandoned record must let the next operation run")
}

// TestClearInterventionIsSerialisedByTheDeploymentLock: acknowledgement runs
// under the same lock every mutation takes, because holding it is the only
// thing that stops a queued `--resume` from finishing the target between a
// liveness check and the acknowledgement's append -- which would journal a
// stale failed record over a success.
func TestClearInterventionIsSerialisedByTheDeploymentLock(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	ctx := context.Background()

	require.NoError(t, h.Deps.State.AppendOperation(ctx,
		domain.OperationRecord{
			ID: "op-wreck", Type: domain.OpTypeUpdate,
			Status: domain.StatusRunning, StartedAt: domain.NewTime(time.Now()),
		}))

	release, err := h.Deps.Locker.Acquire(ctx, "deployment", ports.LockOptions{})
	require.NoError(t, err)

	_, err = ops.ClearIntervention(ctx, h.Deps, "op-wreck")
	require.Error(t, err, "an acknowledgement was written while the deployment lock was held")

	require.NoError(t, release())
	_, err = ops.ClearIntervention(ctx, h.Deps, "op-wreck")
	require.NoError(t, err, "the acknowledgement must succeed once the lock is free")
}

// TestACorruptRecordWithoutAnIDStillBlocks: a journal line that unmarshals
// with no operation ID must not slip through the resume-exclusion filter --
// an empty ID matching the "nothing to exclude" sentinel would let ordinary
// operations mutate over an unfinished state.
func TestACorruptRecordWithoutAnIDStillBlocks(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	ctx := context.Background()

	require.NoError(t, h.Deps.State.AppendOperation(ctx,
		domain.OperationRecord{
			Type: domain.OpTypeUpdate,
			// No ID: the shape a hand-edited or corrupt line takes.
			Status: domain.StatusRunning, StartedAt: domain.NewTime(time.Now()),
		}))

	_, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.Error(t, err, "apply proceeded over an unfinished record that has no ID")
}

// TestResumeIsExemptFromOnlyItsOwnWreck: `apply --resume` continues one
// specific operation; a crashed *update* still needing attention must block it
// like any other mutation, or resume becomes a gate bypass.
func TestResumeIsExemptFromOnlyItsOwnWreck(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	ctx := context.Background()

	require.NoError(t, h.Deps.State.AppendOperation(ctx,
		domain.OperationRecord{
			ID: "op-stuck-update", Type: domain.OpTypeUpdate,
			Status: domain.StatusManualIntervention, StartedAt: domain.NewTime(time.Now()),
		}))
	require.NoError(t, h.Deps.State.AppendOperation(ctx,
		domain.OperationRecord{
			ID: "op-crashed-apply", Type: domain.OpTypeApply,
			Status: domain.StatusRunning, StartedAt: domain.NewTime(time.Now().Add(time.Second)),
		}))

	_, err := ops.Apply(ctx, h.Deps, ops.Options{Resume: true})
	require.Error(t, err, "apply --resume drove over another operation's wreck")
	assert.Contains(t, domain.AsError(err).Error(), "op-stuck-update",
		"the refusal must name the blocking operation, not the one being resumed")
}

// TestClearingTheInterventionFlagMarksItResolved. The flag is what `doctor` and
// `status` keep surfacing, so clearing it has to actually clear it -- even
// though nothing currently blocks on it.
func TestClearingTheInterventionFlagMarksItResolved(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()

	require.NoError(t, h.Deps.State.AppendOperation(context.Background(),
		domain.OperationRecord{
			ID: "op-stuck", Type: domain.OpTypeUpdate,
			Status: domain.StatusManualIntervention, StartedAt: domain.NewTime(time.Now()),
		}))

	_, err := ops.ClearIntervention(context.Background(), h.Deps, "op-stuck")
	require.NoError(t, err)

	unfinished, err := h.Deps.State.UnfinishedOperations(context.Background())
	require.NoError(t, err)
	for _, rec := range unfinished {
		if rec.ID == "op-stuck" && rec.Status.NeedsAttention() {
			t.Error("the operation still asks for a human after being cleared, so " +
				"doctor keeps reporting a problem the operator has already fixed")
		}
	}
}

func TestClearingWhenNothingNeedsAttention(t *testing.T) {
	h := newHarness(t)
	h.install()

	_, err := ops.ClearIntervention(context.Background(), h.Deps, "op-nobody-recorded")
	require.Error(t, err, "an operation id nobody recorded was cleared")
	assert.Contains(t, err.Error(), "op-nobody-recorded")
}

// TestStatusReportsEveryPartOfTheMachine, including the parts that are absent.
func TestStatusReportsEveryPartOfTheMachine(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()

	report, err := ops.GetStatus(context.Background(), h.Deps)
	require.NoError(t, err)

	assert.Equal(t, "demo", report.Product)
	assert.NotEmpty(t, report.InstallationID)
	// Pointers, so "absent" is nil rather than a zero value: a first
	// install has no previous release, and null is what says so in the
	// JSON envelope.
	require.NotNil(t, report.CurrentRelease, "status reports no current release "+
		"on a machine that has one installed")
	assert.Nil(t, report.PreviousRelease,
		"a first install reported a previous release to roll back to")

	// After an apply the services are known.
	_, err = ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)

	after, err := ops.GetStatus(context.Background(), h.Deps)
	require.NoError(t, err)
	assert.NotEmpty(t, after.Services, "status reports no services on a machine "+
		"that has just been applied")
}

// TestStatusSurvivesARuntimeThatCannotAnswer. `status` is what an operator runs
// when Docker is broken.
func TestStatusSurvivesARuntimeThatCannotAnswer(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Runtime.Fail["Status"] = domain.RuntimeError(errInjected, "cannot connect to the daemon")

	report, err := ops.GetStatus(context.Background(), h.Deps)
	require.NoError(t, err, "status failed because the runtime did, which is the "+
		"one situation it exists for")
	assert.Equal(t, "demo", report.Product)
}

// TestExportNeedsAStoreThatCanExport. The fake secret store does not implement
// the recovery capability, and the refusal for that is a usage error naming the
// provider rather than a nil dereference deep inside the operation.
//
// The capability is optional on purpose: a provider that cannot hand out its
// encrypted state is a legitimate provider, it just cannot be recovered from.
// The real store's refusals are covered in test/suite/recovery_test.go and in
// the sopsage key tests.
func TestExportNeedsAStoreThatCanExport(t *testing.T) {
	h := newHarness(t)
	h.install()

	_, err := ops.Export(context.Background(), h.Deps, ops.ExportOptions{
		Path: filepath.Join(t.TempDir(), "demo.export"),
	})
	require.Error(t, err)
	assert.Equal(t, domain.CodeUsage, domain.AsError(err).Code)
	assert.Contains(t, err.Error(), "export or import",
		"the refusal does not say which capability is missing")
}

func keysOf(m map[string][]byte) []string {
	out := slices.Collect(maps.Keys(m))
	return out
}

// TestInitKeepsTheRecoveryKeyWhenThereIsNoSecretYet: the offline key an
// operator gives `init` is kept when init has no secret to write, so the state
// the first secret creates later -- an operator's `secret set`, or an update
// generating one its release adds -- can still be opened with it.
func TestInitKeepsTheRecoveryKeyWhenThereIsNoSecretYet(t *testing.T) {
	h := newHarness(t)
	h.setHookEnv()
	realIdentity(t, h)
	ctx := context.Background()
	_, recoveryPub := generateRecoveryKey(t)

	_, err := ops.Init(ctx, h.Deps, ops.InitOptions{Product: "demo", RecoveryRecipient: recoveryPub})
	require.NoError(t, err)
	require.NoError(t, h.Deps.Secrets.Set(ctx, "first", domain.NewSecret("a-first-value")))

	recipients, err := h.Deps.Secrets.Recipients(ctx)
	require.NoError(t, err)
	var keys []string
	for _, r := range recipients {
		keys = append(keys, r.PublicKey)
	}
	assert.Contains(t, keys, recoveryPub, "the recovery key given to init was dropped")
}

// TestInitAddsAgainARecoveryKeyWithoutItsLabel: a key that is a recipient but
// not labelled as the recovery key -- a crash between the state's write and the
// label's -- is not taken as present, so `init --repair` adds it again, which
// is what writes the label `doctor` counts.
func TestInitAddsAgainARecoveryKeyWithoutItsLabel(t *testing.T) {
	h := newHarness(t)
	h.setHookEnv()
	realIdentity(t, h)
	ctx := context.Background()
	_, recoveryPub := generateRecoveryKey(t)

	_, err := ops.Init(ctx, h.Deps, ops.InitOptions{Product: "demo", NoRecoveryKey: true})
	require.NoError(t, err)
	require.NoError(t, h.Deps.Secrets.AddRecipient(ctx,
		ports.Recipient{PublicKey: recoveryPub, Kind: ports.RecipientOperator}))

	result, err := ops.Init(ctx, h.Deps, ops.InitOptions{Product: "demo", Repair: true, RecoveryRecipient: recoveryPub})
	require.NoError(t, err)
	for _, s := range result.Record.Steps {
		if s.ID == "add-recovery-recipient" {
			assert.Equal(t, domain.StepSucceeded, s.Status, "the unlabelled key was taken as already added")
			return
		}
	}
	t.Fatal("init has no add-recovery-recipient step")
}
