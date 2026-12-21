package engine

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// journalStore is a minimal in-memory StateStore. The engine only appends, so
// the rest of the interface is unimplemented on purpose: a fuller fake would
// invite tests that assert on behaviour the engine does not have.
type journalStore struct {
	records []domain.OperationRecord
	failOn  int // append call number that fails; 0 disables
	failIf  func(domain.OperationRecord) bool
	calls   int
}

func (s *journalStore) AppendOperation(ctx context.Context, rec domain.OperationRecord) error {
	s.calls++
	if (s.failOn > 0 && s.calls == s.failOn) || (s.failIf != nil && s.failIf(rec)) {
		return errors.New("simulated journal write failure")
	}
	// A copy, as the real store's write is: the engine goes on editing its
	// record's steps, and an alias would rewrite what was journaled.
	rec.Steps = slices.Clone(rec.Steps)
	s.records = append(s.records, rec)
	return nil
}

func (s *journalStore) last() domain.OperationRecord {
	if len(s.records) == 0 {
		return domain.OperationRecord{}
	}
	return s.records[len(s.records)-1]
}

func (s *journalStore) LoadInstallation(context.Context) (domain.Installation, error) {
	return domain.Installation{}, nil
}
func (s *journalStore) SaveInstallation(context.Context, domain.Installation) error { return nil }
func (s *journalStore) InstallationExists(context.Context) (bool, error)            { return true, nil }
func (s *journalStore) CurrentRelease(context.Context) (domain.ReleaseRecord, error) {
	return domain.ReleaseRecord{}, nil
}
func (s *journalStore) PreviousRelease(context.Context) (domain.ReleaseRecord, error) {
	return domain.ReleaseRecord{}, nil
}
func (s *journalStore) SetCurrentRelease(context.Context, domain.ReleaseRecord) error { return nil }
func (s *journalStore) ClearCurrentRelease(context.Context) error                     { return nil }
func (s *journalStore) UpdateCandidate(context.Context) (domain.UpdateCandidate, error) {
	return domain.UpdateCandidate{}, nil
}
func (s *journalStore) SetUpdateCandidate(context.Context, domain.UpdateCandidate) error { return nil }
func (s *journalStore) ClearUpdateCandidate(context.Context) error                       { return nil }
func (s *journalStore) Operations(context.Context, ports.Filter) ([]domain.OperationRecord, error) {
	return s.records, nil
}
func (s *journalStore) LastOperation(context.Context) (domain.OperationRecord, bool, error) {
	return s.last(), len(s.records) > 0, nil
}
func (s *journalStore) UnfinishedOperations(context.Context) ([]domain.OperationRecord, error) {
	return nil, nil
}

// tracker records what each step did, so tests assert on ordering rather than
// on a single boolean.
type tracker struct {
	executed    []string
	compensated []string
	checked     []string
}

func newEngine() (*Engine, *journalStore, *fakes.Collector) {
	store := &journalStore{}
	bus := events.NewStrictBus()
	collector := fakes.NewCollector()
	bus.Subscribe(collector)
	return New(store, bus), store, collector
}

// step builds a step that records its calls.
func step(tr *tracker, id string, fail bool, compensable bool) Step {
	s := Step{
		ID:          id,
		Description: "step " + id,
		Idempotent:  true,
		OnFailure:   Compensate,
		Execute: func(ctx context.Context, st *State) error {
			tr.executed = append(tr.executed, id)
			if fail {
				return domain.RuntimeError(nil, "step %s failed on purpose", id)
			}
			return nil
		},
	}
	if compensable {
		s.Compensate = func(ctx context.Context, st *State) error {
			tr.compensated = append(tr.compensated, id)
			return nil
		}
	}
	return s
}

func operation(steps ...Step) Operation {
	return Operation{
		ID: "op_test", Type: domain.OpTypeApply, Description: "test operation", Steps: steps,
	}
}

func TestRunSucceedsAndJournalsEveryTransition(t *testing.T) {
	eng, store, collector := newEngine()
	tr := &tracker{}

	op := operation(
		step(tr, "one", false, true),
		step(tr, "two", false, true),
	)

	result, err := eng.Run(context.Background(), op, Options{ManagerVersion: "1.0.0"})
	require.NoError(t, err)

	assert.Equal(t, []string{"one", "two"}, tr.executed)
	assert.Empty(t, tr.compensated, "nothing failed, so nothing must be rolled back")
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)

	// The journal must hold a record from before the work as well as
	// after: a crash mid-step has to be recoverable to a known position.
	assert.GreaterOrEqual(t, len(store.records), len(op.Steps)+2,
		"every transition is journaled before and after execution")

	require.Len(t, collector.OfKind(events.KindOperationStarted), 1)
	require.Len(t, collector.OfKind(events.KindStepFinished), 2)
	require.Len(t, collector.OfKind(events.KindOperationFinished), 1)
}

// TestOperationStartedCarriesEveryStepDescription pins the contract the live
// view draws from. A presenter never queries the engine, so the whole step list
// has to be in the first event or the view cannot show what is still to come.
func TestOperationStartedCarriesEveryStepDescription(t *testing.T) {
	eng, _, collector := newEngine()
	tr := &tracker{}

	op := operation(step(tr, "one", false, true), step(tr, "two", false, true))
	_, err := eng.Run(context.Background(), op, Options{ManagerVersion: "1.0.0"})
	require.NoError(t, err)

	started := collector.OfKind(events.KindOperationStarted)
	require.Len(t, started, 1)
	assert.Equal(t, []string{"step one", "step two"}, started[0].Steps)
	assert.Equal(t, len(op.Steps), started[0].StepCount,
		"the count and the list describe the same steps")
}

func TestCheckSkipsSatisfiedSteps(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	skipped := step(tr, "already-done", false, true)
	skipped.Check = func(ctx context.Context, st *State) (bool, error) {
		tr.checked = append(tr.checked, "already-done")
		return true, nil
	}

	result, err := eng.Run(context.Background(),
		operation(skipped, step(tr, "runs", false, true)), Options{})
	require.NoError(t, err)

	assert.Equal(t, []string{"already-done"}, tr.checked)
	assert.Equal(t, []string{"runs"}, tr.executed,
		"a satisfied postcondition means Execute must not run")
	assert.Equal(t, domain.StepSkipped, result.Record.Steps[0].Status)
}

func TestVerifyFailureFailsTheStep(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	// A tool exiting zero is not the same claim as the system being in the
	// desired state, which is why Verify exists separately from Execute.
	s := step(tr, "lies", false, true)
	s.Verify = func(ctx context.Context, st *State) error {
		return domain.RuntimeError(nil, "the change did not take effect")
	}

	_, err := eng.Run(context.Background(), operation(s), Options{})
	require.Error(t, err)
	assert.Contains(t, tr.executed, "lies")
	assert.Contains(t, tr.compensated, "lies")
}

func TestCompensationRunsInReverseOrder(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	op := operation(
		step(tr, "first", false, true),
		step(tr, "second", false, true),
		step(tr, "third", true, true), // fails
	)

	result, err := eng.Run(context.Background(), op, Options{})
	require.Error(t, err)

	assert.Equal(t, []string{"first", "second", "third"}, tr.executed)
	// Newest first, starting with the step that failed: it may have
	// mutated before failing, and undoing "first" before "second" would
	// undo a precondition the later step still depends on.
	assert.Equal(t, []string{"third", "second", "first"}, tr.compensated,
		"compensation runs newest-first, including the step that failed")

	assert.Equal(t, domain.StatusCompensated, result.Record.Status)
	assert.Equal(t, domain.ExitCompensated, domain.ExitCode(err),
		"a compensated failure exits 11, not with the underlying cause's code")
}

func TestSkippedStepsAreNotCompensated(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	skipped := step(tr, "skipped", false, true)
	skipped.Check = func(ctx context.Context, st *State) (bool, error) { return true, nil }

	op := operation(skipped, step(tr, "ran", false, true), step(tr, "failed", true, true))

	_, err := eng.Run(context.Background(), op, Options{})
	require.Error(t, err)

	assert.NotContains(t, tr.compensated, "skipped",
		"a step that never ran has nothing to undo, and undoing it would revert state it did not create")
	assert.Contains(t, tr.compensated, "ran")
}

func TestNonCompensableFailureRequiresManualIntervention(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	// A step that mutated and cannot undo it is exactly the case that
	// needs a human, and must not be reported as a clean rollback. The
	// step declares this itself rather than the engine inferring it from a
	// nil Compensate -- see the field's documentation.
	irreversible := step(tr, "migration", true, false)
	irreversible.RequiresInterventionOnFailure = true

	op := operation(step(tr, "before", false, true), irreversible)

	result, err := eng.Run(context.Background(), op, Options{})
	require.Error(t, err)

	assert.Equal(t, domain.StatusManualIntervention, result.Record.Status)
	assert.Equal(t, domain.ExitManualIntervention, domain.ExitCode(err))
	assert.True(t, result.Record.Status.NeedsAttention(),
		"the status must keep surfacing in status and doctor until cleared")
	assert.Contains(t, tr.compensated, "before",
		"earlier compensable steps still roll back")
}

// A step that succeeded and made the earlier steps unsafe to undo -- a
// migration past what the release being returned to can read -- closes the
// way back. A later failure undoes only what came after it, and ends needing a
// person rather than reported as a rollback.
func TestAFailurePastThePointOfNoReturnIsNotRolledBack(t *testing.T) {
	eng, store, _ := newEngine()
	tr := &tracker{}

	pivot := step(tr, "migrate", false, false)
	pivot.Execute = func(ctx context.Context, st *State) error {
		tr.executed = append(tr.executed, "migrate")
		st.PassPointOfNoReturn("the schema moved past what the old release reads")
		st.PassPointOfNoReturn("a later reason, which must not replace the first")
		return nil
	}
	op := operation(
		step(tr, "before", false, true),
		pivot,
		step(tr, "after", false, true),
		step(tr, "health", true, false),
	)

	result, err := eng.Run(context.Background(), op, Options{})
	require.Error(t, err)

	assert.Equal(t, domain.StatusManualIntervention, result.Record.Status)
	assert.Equal(t, domain.ExitManualIntervention, domain.ExitCode(err))
	assert.Equal(t, []string{"after"}, tr.compensated,
		"only what came after the point of no return may be undone")
	assert.Contains(t, err.Error(), `after step "migrate"`)
	assert.Contains(t, err.Error(), "the schema moved past what the old release reads")
	assert.NotContains(t, err.Error(), "a later reason")
	assert.Equal(t, "the schema moved past what the old release reads",
		store.last().Steps[1].Message, "the journal does not say where the way back closed")
}

// A run stopped past the point of no return is resumed behind it (#805). The
// point lived in the stopped process's memory, and the step that passed it
// runs again on resume and may find nothing to say -- a migration already at
// its schema -- so a later failure compensated across it, starting the old
// release over the migrated database.
func TestAResumedRunStaysBehindThePointOfNoReturn(t *testing.T) {
	eng, store, _ := newEngine()
	const why = "the schema moved past what the old release reads"

	// The first run passes the point at migrate and is stopped after it.
	first := &tracker{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pivot := step(first, "migrate", false, false)
	pivot.Execute = func(ctx context.Context, st *State) error {
		st.PassPointOfNoReturn(why)
		return nil
	}
	stopped := step(first, "after", false, true)
	stopped.Execute = func(ctx context.Context, st *State) error {
		cancel()
		<-ctx.Done()
		return ctx.Err()
	}
	result, err := eng.Run(ctx, operation(
		step(first, "before", false, true), pivot, stopped, step(first, "health", false, false),
	), Options{})
	require.Error(t, err)
	require.Equal(t, domain.StatusInterrupted, result.Record.Status)
	prior := store.last()
	require.Equal(t, why, prior.Steps[1].NoReturn, "the journal does not carry where the way back closed")

	// The resume's migration has nothing to report, and a later step fails.
	second := &tracker{}
	written := len(store.records)
	result, err = eng.Run(context.Background(), operation(
		step(second, "before", false, true), step(second, "migrate", false, false),
		step(second, "after", false, true), step(second, "health", true, false),
	), Options{Resume: true, Prior: &prior})
	require.Error(t, err)

	assert.Equal(t, domain.StatusManualIntervention, result.Record.Status)
	assert.Equal(t, []string{"after"}, second.compensated,
		"the resume compensated across the point the first run passed")
	assert.Contains(t, err.Error(), `after step "migrate"`)
	assert.Contains(t, err.Error(), why)
	assert.Equal(t, why, store.last().Steps[1].NoReturn, "a later resume would not know where the way back closed")
	everyWriteCarries(t, store.records[written:], 1, why)
}

// A step stopped after it passed the point is resumed behind it too: a
// restore's data step says so before it starts writing, and may be stopped
// half way through.
func TestAStepStoppedPastThePointOfNoReturnIsResumedBehindIt(t *testing.T) {
	eng, store, _ := newEngine()
	const why = "the restore has begun writing the data"

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := &tracker{}
	writing := step(first, "restore-data", false, false)
	writing.Execute = func(ctx context.Context, st *State) error {
		st.PassPointOfNoReturn(why)
		cancel()
		<-ctx.Done()
		return ctx.Err()
	}
	result, err := eng.Run(ctx, operation(step(first, "stop", false, true), writing,
		step(first, "start", false, false)), Options{})
	require.Error(t, err)
	require.Equal(t, domain.StatusInterrupted, result.Record.Status)
	prior := store.last()

	second := &tracker{}
	written := len(store.records)
	_, err = eng.Run(context.Background(), operation(step(second, "stop", false, true),
		step(second, "restore-data", false, false), step(second, "start", true, false)),
		Options{Resume: true, Prior: &prior})
	require.Error(t, err)
	assert.Empty(t, second.compensated, "the resume undid what came before the half-written data")
	assert.Contains(t, err.Error(), why)
	assert.Equal(t, why, store.last().Steps[1].NoReturn, "a later resume would not know where the way back closed")
	everyWriteCarries(t, store.records[written:], 1, why)
}

// A step that passes the point by starting is on record with it from the
// write that says it is running: a process killed inside it, which journals
// nothing more, leaves the point for `--resume` to restore, and a resume whose
// replayed preparation fails undoes none of it.
func TestAStepThatPassesThePointByStartingIsJournaledWithItWhileRunning(t *testing.T) {
	const why = "the restore has begun writing the data"
	eng, store, _ := newEngine()
	first := &tracker{}
	var killedHere domain.OperationRecord
	writing := step(first, "restore-data", false, false)
	writing.NoReturn = why
	writing.Execute = func(context.Context, *State) error {
		// What the journal holds now is what a SIGKILL here leaves.
		killedHere = store.last()
		return nil
	}
	_, err := eng.Run(context.Background(), operation(step(first, "stop", false, true), writing,
		step(first, "start", false, false)), Options{})
	require.NoError(t, err)
	require.Equal(t, domain.StepRunning, killedHere.Steps[1].Status)
	require.Equal(t, why, killedHere.Steps[1].NoReturn, "the running step's write does not carry the point")

	second := &tracker{}
	replay := step(second, "stop", true, true)
	replay.Idempotent = true
	_, err = eng.Run(context.Background(), operation(replay,
		step(second, "restore-data", false, false), step(second, "start", false, false)),
		Options{Resume: true, Prior: &killedHere})
	require.Error(t, err)
	assert.Empty(t, second.compensated, "the resume undid what came before the half-written data")
	assert.Contains(t, err.Error(), why)
}

// A step that would pass the point by starting does not start when the journal
// cannot say so: a crash inside it would leave a record a resume compensates
// across. Nothing past the point is done yet, so what came before is undone as
// for any failure.
func TestAStepThatPassesThePointDoesNotStartUnjournaled(t *testing.T) {
	eng, store, _ := newEngine()
	store.failIf = func(rec domain.OperationRecord) bool {
		return len(rec.Steps) > 1 && rec.Steps[1].Status == domain.StepRunning
	}
	tr := &tracker{}
	writing := step(tr, "restore-data", false, false)
	writing.NoReturn = "the restore has begun writing the data"
	_, err := eng.Run(context.Background(), operation(step(tr, "stop", false, true), writing,
		step(tr, "start", false, false)), Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "restore-data")
	assert.NotContains(t, tr.executed, "restore-data", "the step started with the journal saying nothing of the point")
	assert.Equal(t, []string{"stop"}, tr.compensated)
}

// A step that did not start because its journal write failed changed nothing:
// it is neither undone nor reported as needing a person, though it is one a
// failure would leave half done.
func TestAStepStoppedBeforeItStartsNeedsNoIntervention(t *testing.T) {
	eng, store, _ := newEngine()
	store.failIf = func(rec domain.OperationRecord) bool {
		return len(rec.Steps) > 1 && rec.Steps[1].Status == domain.StepRunning
	}
	tr := &tracker{}
	writing := step(tr, "restore-volumes", false, true)
	writing.NoReturn = "the restore has begun writing the volumes"
	writing.RequiresInterventionOnFailure = true
	result, err := eng.Run(context.Background(), operation(step(tr, "stop", false, true), writing,
		step(tr, "start", false, false)), Options{})
	require.Error(t, err)
	assert.NotContains(t, tr.executed, "restore-volumes")
	assert.Equal(t, []string{"stop"}, tr.compensated, "a step that never started was undone")
	assert.NotEqual(t, domain.StatusManualIntervention, result.Record.Status)
	assert.NotEqual(t, domain.ExitManualIntervention, domain.ExitCode(err))
}

// everyWriteCarries asserts that each journal write carries the point step idx
// passed: a crash after any one of them leaves it as the record a resume reads.
func everyWriteCarries(t *testing.T, records []domain.OperationRecord, idx int, why string) {
	t.Helper()
	require.NotEmpty(t, records)
	for n, rec := range records {
		assert.Equal(t, why, rec.Steps[idx].NoReturn, "journal write %d of %d does not carry the point", n+1, len(records))
	}
}

// The write that records a step's outcome carries the point the step passed.
// A crash after it, before any other, leaves that record for a resume.
func TestTheStepThatPassesThePointIsJournaledWithIt(t *testing.T) {
	const why = "the schema moved past what the old release reads"
	for _, fails := range []bool{false, true} {
		t.Run(map[bool]string{false: "finishing", true: "failing"}[fails], func(t *testing.T) {
			eng, store, _ := newEngine()
			tr := &tracker{}
			pivot := step(tr, "migrate", false, false)
			pivot.Execute = func(ctx context.Context, st *State) error {
				st.PassPointOfNoReturn(why)
				if fails {
					return errors.New("the migration failed after it began")
				}
				return nil
			}
			_, _ = eng.Run(context.Background(),
				operation(step(tr, "before", false, true), pivot, step(tr, "after", false, false)), Options{})

			var outcome []domain.OperationRecord
			for _, rec := range store.records {
				if s := rec.Steps[1].Status; s != domain.StepPending && s != domain.StepRunning {
					outcome = append(outcome, rec)
				}
			}
			everyWriteCarries(t, outcome, 1, why)
		})
	}
}

// The same point closes the way back for a step that aborts rather than
// compensates. Record-state is one: an update whose release record could not be
// written after migrating ended `failed`, which blocks nothing, and the next
// boot's apply converged the old release over the migrated database.
func TestAnAbortPastThePointOfNoReturnNeedsAPerson(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	pivot := step(tr, "migrate", false, false)
	pivot.Execute = func(ctx context.Context, st *State) error {
		st.PassPointOfNoReturn("the schema moved past what the old release reads")
		return nil
	}
	record := step(tr, "record-state", true, false)
	record.OnFailure = Abort

	result, err := eng.Run(context.Background(),
		operation(step(tr, "before", false, true), pivot, record), Options{})
	require.Error(t, err)

	assert.Equal(t, domain.StatusManualIntervention, result.Record.Status)
	assert.Equal(t, domain.ExitManualIntervention, domain.ExitCode(err))
	assert.Empty(t, tr.compensated, "an abort undoes nothing, past the point or not")
	assert.Contains(t, err.Error(), `after step "migrate"`)
}

// A step that passes the point and then fails closes the way back as surely as
// one that finished: nothing before it is undone. A restore's data steps do
// this, so a failed restore does not start the product over half-written data.
func TestAStepThatFailsPastThePointOfNoReturnIsNotRolledBack(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	pivot := step(tr, "restore-volumes", false, false)
	pivot.Execute = func(ctx context.Context, st *State) error {
		st.PassPointOfNoReturn("the restore has begun writing the data")
		return errors.New("injected: the disk filled")
	}

	result, err := eng.Run(context.Background(),
		operation(step(tr, "stop-services", false, true), pivot), Options{})
	require.Error(t, err)

	assert.Equal(t, domain.StatusManualIntervention, result.Record.Status)
	assert.Empty(t, tr.compensated, "a step before the point was undone")
	assert.Contains(t, err.Error(), `failed at step "restore-volumes", past the point it cannot be rolled back over`)
	assert.Contains(t, err.Error(), "the restore has begun writing the data")
}

// A rollback that fails is the failure that decides what an operator does
// next, so every intervention names it -- not only the one reached because the
// rollback failed. Here the failed step needs a person anyway, or the way back
// had already closed, and an earlier undo failed as well.
func TestEveryInterventionNamesTheRollbackThatFailed(t *testing.T) {
	brokenUndo := func(tr *tracker, id string) Step {
		s := step(tr, id, false, true)
		s.Compensate = func(context.Context, *State) error {
			return domain.RuntimeError(nil, "could not put %s back", id)
		}
		return s
	}

	t.Run("the failed step cannot be undone", func(t *testing.T) {
		eng, _, _ := newEngine()
		tr := &tracker{}
		irreversible := step(tr, "migration", true, false)
		irreversible.RequiresInterventionOnFailure = true

		_, err := eng.Run(context.Background(), operation(brokenUndo(tr, "render"), irreversible), Options{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "could not put render back")
	})

	t.Run("past the point of no return", func(t *testing.T) {
		eng, _, _ := newEngine()
		tr := &tracker{}
		pivot := step(tr, "migrate", false, false)
		pivot.Execute = func(ctx context.Context, st *State) error {
			st.PassPointOfNoReturn("the schema moved")
			return nil
		}

		_, err := eng.Run(context.Background(),
			operation(pivot, brokenUndo(tr, "start"), step(tr, "health", true, false)), Options{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "could not put start back")
	})
}

func TestContinuePolicyKeepsGoing(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	optional := step(tr, "optional", true, false)
	optional.OnFailure = Continue

	op := operation(optional, step(tr, "after", false, true))

	result, err := eng.Run(context.Background(), op, Options{})
	require.NoError(t, err, "a Continue-policy failure must not fail the operation")

	assert.Equal(t, []string{"optional", "after"}, tr.executed)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	assert.Equal(t, domain.StepFailed, result.Record.Steps[0].Status,
		"the failure is still recorded, it just does not stop the operation")
}

func TestAbortPolicyLeavesEverythingAlone(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	failing := step(tr, "preflight", true, false)
	failing.OnFailure = Abort

	_, err := eng.Run(context.Background(), operation(failing, step(tr, "never", false, true)), Options{})
	require.Error(t, err)

	assert.NotContains(t, tr.executed, "never")
	assert.Empty(t, tr.compensated, "Abort means there was nothing to undo in the first place")
	assert.Equal(t, domain.ExitRuntime, domain.ExitCode(err),
		"an aborted operation surfaces the underlying error's own exit code")
}

func TestDryRunMutatesNothingAndJournalsNothing(t *testing.T) {
	eng, store, collector := newEngine()
	tr := &tracker{}

	planned := step(tr, "would-run", false, true)
	planned.Check = func(ctx context.Context, st *State) (bool, error) {
		tr.checked = append(tr.checked, "would-run")
		return false, nil
	}
	satisfied := step(tr, "already-done", false, true)
	satisfied.Check = func(ctx context.Context, st *State) (bool, error) { return true, nil }

	_, err := eng.Run(context.Background(), operation(planned, satisfied), Options{DryRun: true})
	require.NoError(t, err)

	assert.Empty(t, tr.executed, "--dry-run must not execute anything")
	assert.Equal(t, []string{"would-run"}, tr.checked, "--dry-run runs every Check")
	assert.Empty(t, store.records,
		"a planning run is not something that happened to the installation")

	plans := collector.OfKind(events.KindPlan)
	require.Len(t, plans, 1)
	require.Len(t, plans[0].Plan, 2)
	assert.True(t, plans[0].Plan[0].WillRun)
	assert.False(t, plans[0].Plan[1].WillRun, "a satisfied check means the step will not run")
}

func TestCancellationIsInterruptionNotFailure(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	ctx, cancel := context.WithCancel(context.Background())

	blocking := step(tr, "long", false, true)
	blocking.Execute = func(ctx context.Context, st *State) error {
		tr.executed = append(tr.executed, "long")
		cancel()
		<-ctx.Done()
		return ctx.Err()
	}

	result, err := eng.Run(ctx, operation(blocking, step(tr, "after", false, true)), Options{})
	require.Error(t, err)

	// A tool killed by our own SIGTERM must not be reported as a broken
	// tool: the operator would go hunting for a bug that is not there.
	assert.Equal(t, domain.StatusInterrupted, result.Record.Status)
	assert.Equal(t, domain.ExitInterrupted, domain.ExitCode(err))
	assert.NotContains(t, tr.executed, "after")
}

func TestCompensationRunsEvenAfterCancellation(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	ctx, cancel := context.WithCancel(context.Background())

	first := step(tr, "mutating", false, true)
	failing := step(tr, "cancelled", false, true)
	failing.Execute = func(ctx context.Context, st *State) error {
		tr.executed = append(tr.executed, "cancelled")
		cancel()
		return domain.RuntimeError(nil, "failed while the context was cancelled")
	}

	_, err := eng.Run(ctx, operation(first, failing), Options{})
	require.Error(t, err)

	// This is the property that matters: compensation gets a fresh
	// context. Using the cancelled one would abort every compensator
	// immediately and guarantee the half-applied state it exists to
	// prevent.
	assert.Contains(t, tr.compensated, "mutating",
		"compensation must run on a fresh context, not the cancelled one")
}

func TestJournalFailureDoesNotFailTheOperation(t *testing.T) {
	store := &journalStore{failOn: 2}
	bus := events.NewStrictBus()
	eng := New(store, bus)
	tr := &tracker{}

	// A full disk must not turn a working deployment into a broken one.
	_, err := eng.Run(context.Background(), operation(step(tr, "work", false, true)), Options{})
	require.NoError(t, err, "a journal write failure is logged, not fatal")
	assert.Equal(t, []string{"work"}, tr.executed)
}

// An *operation-level* timeout is the parent context expiring, which is an
// interruption -- the same classification the operator's signal gets. The
// per-step budget is deliberately different; see
// TestAStepTimeoutIsAFailureThatCompensates.
func TestOperationTimeoutBecomesInterruption(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	slow := step(tr, "slow", false, true)
	slow.Execute = func(ctx context.Context, st *State) error {
		tr.executed = append(tr.executed, "slow")
		<-ctx.Done()
		return ctx.Err()
	}

	result, err := eng.Run(context.Background(), operation(slow),
		Options{Timeout: 10 * time.Millisecond})
	require.Error(t, err)
	assert.Equal(t, domain.StatusInterrupted, result.Record.Status)
	assert.Equal(t, domain.ExitInterrupted, domain.ExitCode(err))
}

// An operation no --resume continues rolls an interruption back, by a signal
// or its --timeout, whatever the stopped step's policy: an import, whose steps
// keep what they replace in memory only (#759). Past a point of no return it
// stays interrupted, and running it again finishes it (RFC 0077 decision 22).
//
// In a synctest bubble the deadline passes only once every goroutine blocks,
// which is in "stopped": a slow scheduler cannot move it between steps.
func TestAnOperationThatCompensatesInterruptionsRollsBackUpToThePointOfNoReturn(t *testing.T) {
	for _, tc := range []struct {
		name     string
		noReturn bool
		want     domain.OperationStatus
		undone   []string
	}{
		{"before the point", false, domain.StatusCompensated, []string{"stopped", "before"}},
		{"past the point", true, domain.StatusInterrupted, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				eng, _, _ := newEngine()
				tr := &tracker{}
				pivot := step(tr, "pivot", false, false)
				pivot.OnFailure = Abort
				pivot.Execute = func(ctx context.Context, st *State) error {
					if tc.noReturn {
						st.PassPointOfNoReturn("the identity was moved aside")
					}
					return nil
				}
				stopped := step(tr, "stopped", false, true)
				stopped.OnFailure = Abort
				stopped.Execute = func(ctx context.Context, st *State) error {
					<-ctx.Done()
					return ctx.Err()
				}
				op := operation(step(tr, "before", false, true), pivot, stopped)
				op.CompensateInterrupted = true

				result, err := eng.Run(context.Background(), op, Options{Timeout: 10 * time.Millisecond})
				require.Error(t, err)
				assert.Equal(t, tc.want, result.Record.Status)
				assert.Equal(t, domain.ExitInterrupted, domain.ExitCode(err))
				assert.Equal(t, tc.undone, tr.compensated)
			})
		})
	}
}

// TestFaultInjectionAtEveryStep is the suite the spec calls the one that
// matters most: the step engine's value is entirely in what happens when
// something breaks, so every step of a representative operation is failed in
// turn and the resulting state asserted.
func TestFaultInjectionAtEveryStep(t *testing.T) {
	const stepCount = 6

	for failAt := 0; failAt < stepCount; failAt++ {
		t.Run("fails at step "+string(rune('0'+failAt)), func(t *testing.T) {
			eng, store, _ := newEngine()
			tr := &tracker{}

			steps := make([]Step, stepCount)
			for i := range steps {
				id := string(rune('a' + i))
				steps[i] = step(tr, id, i == failAt, true)
			}

			result, err := eng.Run(context.Background(), operation(steps...), Options{})
			require.Error(t, err, "the operation must fail when a step does")

			// Everything up to and including the failing step ran;
			// nothing after it did.
			assert.Len(t, tr.executed, failAt+1,
				"execution must stop at the failing step")

			// Every step that ran rolls back, newest first --
			// including the failing one, which may have mutated
			// before it failed.
			assert.Len(t, tr.compensated, failAt+1,
				"every step that ran, including the one that failed, must be compensated")
			for i := 0; i <= failAt; i++ {
				expected := string(rune('a' + failAt - i))
				assert.Equal(t, expected, tr.compensated[i],
					"compensation order must be newest-first")
			}

			assert.Equal(t, domain.StatusCompensated, result.Record.Status)
			assert.Equal(t, domain.ExitCompensated, domain.ExitCode(err))

			// The journal must describe where things stopped, which
			// is what makes the failure diagnosable at all.
			last := store.last()
			require.NotNil(t, last.Error)
			assert.Equal(t, string(rune('a'+failAt)), last.Steps[failAt].ID)
			assert.Equal(t, domain.StepCompensated, last.Steps[failAt].Status,
				"the failing step rolled itself back, so it is compensated rather than failed")
			assert.Contains(t, last.Error.Error(), string(rune('a'+failAt)),
				"the journalled error must name the step that failed")
		})
	}
}

func TestResumeContinuesFromFirstIncompleteStep(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	prior := domain.OperationRecord{
		ID: "op_test", Type: domain.OpTypeApply, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now()),
		Steps: []domain.StepRecord{
			{ID: "a", Status: domain.StepSucceeded, Idempotent: true},
			{ID: "b", Status: domain.StepSucceeded, Idempotent: true},
			{ID: "c", Status: domain.StepInterrupted, Idempotent: true},
			{ID: "d", Status: domain.StepPending, Idempotent: true},
		},
	}

	op := operation(
		step(tr, "a", false, true), step(tr, "b", false, true),
		step(tr, "c", false, true), step(tr, "d", false, true),
	)

	result, err := eng.Run(context.Background(), op, Options{Resume: true, Prior: &prior})
	require.NoError(t, err)

	// Completed idempotent steps re-run: safe by declaration, and the only
	// way the in-memory state they produce exists in the resuming process.
	assert.Equal(t, []string{"a", "b", "c", "d"}, tr.executed,
		"resume must rebuild step state by re-running idempotent steps")
	assert.Equal(t, "op_test", result.Record.ID,
		"a resumed run continues the same operation rather than starting a new one")
}

// A stop after the last step was journaled, before the operation was, leaves
// it running with every step finished. A resume closes it as succeeded: the
// completed non-idempotent step keeps its credit, and nothing else is left
// to run (#671).
func TestResumeClosesAnOperationWhoseStepsAllFinished(t *testing.T) {
	eng, store, _ := newEngine()
	tr := &tracker{}

	prior := domain.OperationRecord{
		ID: "op_test", Type: domain.OpTypeApply, Status: domain.StatusRunning,
		StartedAt: domain.NewTime(time.Now()),
		Steps: []domain.StepRecord{
			{ID: "a", Status: domain.StepSucceeded, Idempotent: false},
			{ID: "b", Status: domain.StepSkipped, Idempotent: false},
		},
	}

	a, b := step(tr, "a", false, true), step(tr, "b", false, true)
	a.Idempotent, b.Idempotent = false, false

	result, err := eng.Run(context.Background(), operation(a, b), Options{Resume: true, Prior: &prior})

	require.NoError(t, err, "a record whose steps all finished could not be resumed")
	assert.Empty(t, tr.executed, "a finished step ran again")
	assert.Equal(t, "op_test", result.Record.ID)
	assert.Equal(t, domain.StatusSucceeded, store.last().Status)
	assert.Equal(t, domain.StepSkipped, store.last().Steps[1].Status,
		"the journal dropped a finished step's outcome")
}

// A completed non-idempotent step is never re-run by resume, so it must not
// block one. This is what makes an update interrupted after its pre-update
// backup -- non-idempotent, completed, and at index 2 of everything that
// follows -- resumable at all.
func TestResumeSkipsACompletedNonIdempotentStep(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	prior := domain.OperationRecord{
		ID: "op_test", Type: domain.OpTypeApply, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now()),
		Steps: []domain.StepRecord{
			{ID: "a", Status: domain.StepSucceeded, Idempotent: false},
			{ID: "b", Status: domain.StepInterrupted, Idempotent: true},
		},
	}

	notIdempotent := step(tr, "a", false, true)
	notIdempotent.Idempotent = false

	result, err := eng.Run(context.Background(),
		operation(notIdempotent, step(tr, "b", false, true)),
		Options{Resume: true, Prior: &prior})

	require.NoError(t, err, "a completed non-idempotent step blocked a resume that would never re-run it")
	assert.Equal(t, []string{"b"}, tr.executed,
		"resume must re-run only the step that did not finish")
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
}

// A resume runs the completed idempotent steps before its resume point again.
// Interrupted in one of those, it leaves a journal whose resume point is now
// earlier than a completed non-idempotent step -- an update's migration, say
// -- and the next resume must still credit that step rather than run it
// again (RFC 0051 decision 15).
func TestASecondResumeKeepsTheCreditOfStepsAfterItsResumePoint(t *testing.T) {
	eng, store, _ := newEngine()
	tr := &tracker{}

	prior := domain.OperationRecord{
		ID: "op_test", Type: domain.OpTypeApply, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now()),
		Steps: []domain.StepRecord{
			{ID: "a", Status: domain.StepInterrupted, Idempotent: true},
			{ID: "b", Status: domain.StepSucceeded, Idempotent: false},
			{ID: "c", Status: domain.StepSucceeded, Idempotent: true},
			{ID: "d", Status: domain.StepPending, Idempotent: true},
		},
	}

	notIdempotent := step(tr, "b", false, true)
	notIdempotent.Idempotent = false

	result, err := eng.Run(context.Background(),
		operation(step(tr, "a", false, true), notIdempotent, step(tr, "c", false, true), step(tr, "d", false, true)),
		Options{Resume: true, Prior: &prior})

	require.NoError(t, err)
	assert.Equal(t, []string{"a", "c", "d"}, tr.executed,
		"a completed non-idempotent step after the resume point ran again; a completed idempotent one must still re-run")
	assert.Equal(t, domain.StepSucceeded, store.last().Steps[1].Status,
		"the journal dropped the credit the resume kept")
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
}

// The step at the resume point is the one resume re-runs, and the one whose
// effect may be half-applied: the process died while it was journaled as
// running. Re-applying is only safe when the step declares it.
func TestResumeRefusesToReRunANonIdempotentStepThatWasRunning(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	prior := domain.OperationRecord{
		ID: "op_test", Type: domain.OpTypeApply, Status: domain.StatusRunning,
		StartedAt: domain.NewTime(time.Now()),
		Steps: []domain.StepRecord{
			{ID: "a", Status: domain.StepSucceeded, Idempotent: true},
			{ID: "b", Status: domain.StepRunning, Idempotent: false},
		},
	}

	notIdempotent := step(tr, "b", false, true)
	notIdempotent.Idempotent = false

	_, err := eng.Run(context.Background(),
		operation(step(tr, "a", false, true), notIdempotent),
		Options{Resume: true, Prior: &prior})

	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	assert.Empty(t, tr.executed, "nothing must run when resume is refused")
}

// A non-idempotent step journaled as pending never started, so re-"running"
// it is running it for the first time -- refusal would make any operation
// with a non-idempotent step unresumable even when the crash landed before it.
func TestResumeRunsAPendingNonIdempotentStep(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	prior := domain.OperationRecord{
		ID: "op_test", Type: domain.OpTypeApply, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now()),
		Steps: []domain.StepRecord{
			{ID: "a", Status: domain.StepSucceeded, Idempotent: true},
			{ID: "b", Status: domain.StepPending, Idempotent: false},
		},
	}

	notIdempotent := step(tr, "b", false, true)
	notIdempotent.Idempotent = false

	result, err := eng.Run(context.Background(),
		operation(step(tr, "a", false, true), notIdempotent),
		Options{Resume: true, Prior: &prior})

	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b"}, tr.executed,
		"the idempotent step re-runs to rebuild state; the pending one runs for the first time")
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
}

// Completed-step credit is carried by position, so a step list that changed
// since the interruption -- a manager upgrade inserting or reordering steps --
// would apply that credit to the wrong steps. Refused, both by ID and by
// length.
func TestResumeRefusesWhenTheStepListChanged(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	prior := domain.OperationRecord{
		ID: "op_test", Type: domain.OpTypeApply, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now()),
		Steps: []domain.StepRecord{
			{ID: "a", Status: domain.StepSucceeded, Idempotent: true},
			{ID: "b", Status: domain.StepInterrupted, Idempotent: true},
		},
	}

	// Same length, different step at the resume point.
	_, err := eng.Run(context.Background(),
		operation(step(tr, "a", false, true), step(tr, "renamed", false, true)),
		Options{Resume: true, Prior: &prior})
	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	assert.Empty(t, tr.executed)

	// A different number of steps.
	_, err = eng.Run(context.Background(),
		operation(step(tr, "a", false, true), step(tr, "b", false, true), step(tr, "c", false, true)),
		Options{Resume: true, Prior: &prior})
	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	assert.Empty(t, tr.executed)

	// A mismatch *after* the resume point: those steps run too, so the
	// identity check covers the whole list, not only the prefix.
	tail := domain.OperationRecord{
		ID: "op_test", Type: domain.OpTypeApply, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now()),
		Steps: []domain.StepRecord{
			{ID: "a", Status: domain.StepSucceeded, Idempotent: true},
			{ID: "b", Status: domain.StepInterrupted, Idempotent: true},
			{ID: "c", Status: domain.StepPending, Idempotent: true},
		},
	}
	_, err = eng.Run(context.Background(),
		operation(step(tr, "a", false, true), step(tr, "b", false, true), step(tr, "swapped", false, true)),
		Options{Resume: true, Prior: &tail})
	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	assert.Empty(t, tr.executed)
}

// A manager upgrade that reclassifies a step as idempotent must not
// retroactively bless the old implementation's half-applied effect: the
// journaled declaration refuses alongside the current one.
func TestResumeHonoursTheJournaledIdempotencyDeclaration(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	prior := domain.OperationRecord{
		ID: "op_test", Type: domain.OpTypeApply, Status: domain.StatusRunning,
		StartedAt: domain.NewTime(time.Now()),
		Steps: []domain.StepRecord{
			{ID: "a", Status: domain.StepSucceeded, Idempotent: true},
			// Journaled by a manager whose "b" was not safe to repeat.
			{ID: "b", Status: domain.StepRunning, Idempotent: false},
		},
	}

	// This build's "b" claims idempotency -- for its own implementation,
	// which is not the one that half-ran.
	_, err := eng.Run(context.Background(),
		operation(step(tr, "a", false, true), step(tr, "b", false, true)),
		Options{Resume: true, Prior: &prior})

	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	assert.Empty(t, tr.executed, "nothing must run when resume is refused")
}

// The same holds for a step that finished: its completed effect is the old
// implementation's, so the journaled declaration keeps its credit alongside
// the current one, before the resume point and after it.
func TestResumeKeepsTheCreditOfAStepJournaledAsNotIdempotent(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	prior := domain.OperationRecord{
		ID: "op_test", Type: domain.OpTypeApply, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now()),
		Steps: []domain.StepRecord{
			// Journaled by a manager whose "a" and "c" were not safe to
			// repeat; this build's claim idempotency.
			{ID: "a", Status: domain.StepSucceeded, Idempotent: false},
			{ID: "b", Status: domain.StepInterrupted, Idempotent: true},
			{ID: "c", Status: domain.StepSucceeded, Idempotent: false},
		},
	}

	_, err := eng.Run(context.Background(),
		operation(step(tr, "a", false, true), step(tr, "b", false, true), step(tr, "c", false, true)),
		Options{Resume: true, Prior: &prior})

	require.NoError(t, err)
	assert.Equal(t, []string{"b"}, tr.executed,
		"a step the journal recorded as not safe to repeat ran again because this build calls it idempotent")
}

// restartable builds a step that may be started again when it did not finish,
// and keeps its credit once it did (RFC 0051 decision 5).
func restartable(tr *tracker, id string) Step {
	s := step(tr, id, false, true)
	s.Idempotent, s.Restartable = false, true
	return s
}

// A restartable step cut off part-way runs again from its start, and the
// journal says what it is, so the next resume can ask.
func TestResumeStartsAnInterruptedRestartableStepAgain(t *testing.T) {
	eng, store, _ := newEngine()
	tr := &tracker{}

	prior := domain.OperationRecord{
		ID: "op_test", Type: domain.OpTypeRestore, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now()),
		Steps: []domain.StepRecord{
			{ID: "a", Status: domain.StepSucceeded, Idempotent: true},
			{ID: "b", Status: domain.StepInterrupted, Restartable: true},
			{ID: "c", Status: domain.StepPending, Idempotent: true},
		},
	}
	op := operation(step(tr, "a", false, true), restartable(tr, "b"), step(tr, "c", false, true))
	op.Type = domain.OpTypeRestore

	result, err := eng.Run(context.Background(), op, Options{Resume: true, Prior: &prior})

	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b", "c"}, tr.executed)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	assert.True(t, store.last().Steps[1].Restartable, "the journal does not record the step as restartable")
}

// Once it finished, a restartable step is not run again: that is what it
// says that Idempotent does not.
func TestResumeKeepsTheCreditOfAFinishedRestartableStep(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	prior := domain.OperationRecord{
		ID: "op_test", Type: domain.OpTypeApply, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now()),
		Steps: []domain.StepRecord{
			{ID: "a", Status: domain.StepSucceeded, Restartable: true},
			{ID: "b", Status: domain.StepInterrupted, Idempotent: true},
		},
	}

	_, err := eng.Run(context.Background(),
		operation(restartable(tr, "a"), step(tr, "b", false, true)),
		Options{Resume: true, Prior: &prior})

	require.NoError(t, err)
	assert.Equal(t, []string{"b"}, tr.executed)
}

// Both sides must say a started step may be started again, as for
// idempotency: a journal written before Restartable existed, or by a manager
// that did not call the step so, refuses whatever this build says. Each side
// may say it either way.
func TestResumeHonoursTheJournaledRestartableDeclaration(t *testing.T) {
	cases := []struct {
		name    string
		journal domain.StepRecord
		allowed bool
	}{
		{"journaled as neither", domain.StepRecord{ID: "b", Status: domain.StepRunning}, false},
		{"journaled as restartable", domain.StepRecord{ID: "b", Status: domain.StepRunning, Restartable: true}, true},
		{"journaled as idempotent", domain.StepRecord{ID: "b", Status: domain.StepRunning, Idempotent: true}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng, _, _ := newEngine()
			tr := &tracker{}
			prior := domain.OperationRecord{
				ID: "op_test", Type: domain.OpTypeApply, Status: domain.StatusRunning,
				StartedAt: domain.NewTime(time.Now()),
				Steps: []domain.StepRecord{
					{ID: "a", Status: domain.StepSucceeded, Idempotent: true},
					tc.journal,
				},
			}

			_, err := eng.Run(context.Background(),
				operation(step(tr, "a", false, true), restartable(tr, "b")),
				Options{Resume: true, Prior: &prior})

			if !tc.allowed {
				require.Error(t, err)
				assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
				assert.Empty(t, tr.executed, "nothing must run when resume is refused")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, []string{"a", "b"}, tr.executed)
		})
	}
}

// A step exceeding its own budget while the operation is live is a step
// failure: the OnFailure policy applies and compensation runs. Treating it as
// an interruption -- which skips compensation -- left a rollback whose
// start-services step timed out with the release pointer moved and nothing
// rolling it back.
func TestAStepTimeoutIsAFailureThatCompensates(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	slow := Step{
		ID: "slow", Description: "step slow", Idempotent: true,
		OnFailure: Compensate,
		Timeout:   30 * time.Millisecond,
		Execute: func(ctx context.Context, st *State) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}

	result, err := eng.Run(context.Background(),
		operation(step(tr, "a", false, true), slow), Options{})

	require.Error(t, err)
	assert.False(t, errors.Is(err, domain.ErrInterrupted),
		"a per-step timeout with a live operation is not an interruption")
	assert.Equal(t, domain.StatusCompensated, result.Record.Status,
		"the completed step must be compensated after a step timeout")
	assert.Equal(t, []string{"a"}, tr.compensated)
}

// The operator's signal -- parent context cancelled -- stays an interruption,
// with compensation deliberately not run.
func TestParentCancellationDuringAStepIsAnInterruption(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	ctx, cancel := context.WithCancel(context.Background())
	blocking := Step{
		ID: "blocking", Description: "step blocking", Idempotent: true,
		OnFailure: Compensate,
		// A generous per-step budget, so the parent's cancellation is
		// unambiguously what stops it.
		Timeout: time.Minute,
		Execute: func(stepCtx context.Context, st *State) error {
			cancel()
			<-stepCtx.Done()
			return stepCtx.Err()
		},
	}

	result, err := eng.Run(ctx, operation(step(tr, "a", false, true), blocking), Options{})

	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrInterrupted),
		"the operator's cancellation must classify as an interruption")
	assert.Equal(t, domain.StatusInterrupted, result.Record.Status)
	assert.Empty(t, tr.compensated,
		"an interrupted operation does not compensate; that is --resume's job")
}

func TestResumeWithoutPriorIsAUsageError(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	_, err := eng.Run(context.Background(), operation(step(tr, "a", false, true)),
		Options{Resume: true})

	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
}

func TestStateCarriesValuesBetweenSteps(t *testing.T) {
	eng, _, _ := newEngine()

	producer := Step{ID: "produce", Idempotent: true, Execute: func(ctx context.Context, st *State) error {
		st.Set("answer", 42)
		return nil
	}}
	consumer := Step{ID: "consume", Idempotent: true, Execute: func(ctx context.Context, st *State) error {
		got, err := GetTyped[int](st, "answer")
		if err != nil {
			return err
		}
		if got != 42 {
			return domain.Internal(nil, "expected 42, got %d", got)
		}
		return nil
	}}

	_, err := eng.Run(context.Background(), operation(producer, consumer), Options{})
	require.NoError(t, err)
}

func TestGetTypedReportsMismatchesClearly(t *testing.T) {
	st := newState("op", domain.OpTypeApply, false, events.NewBus())
	st.Set("value", "a string")

	_, err := GetTyped[int](st, "value")
	require.Error(t, err, "a mistyped state key must be an error at the point of use")
	assert.Contains(t, err.Error(), "value")

	_, err = GetTyped[int](st, "absent")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "absent")
}

func TestPanickingSinkDoesNotStopTheOperation(t *testing.T) {
	store := &journalStore{}
	bus := events.NewBus() // recovering bus, as in production
	panicked := false
	bus.OnPanic(func(any) { panicked = true })
	bus.SubscribeFunc(func(e events.Event) {
		if e.Kind == events.KindStepStarted {
			panic("the terminal was resized into nonsense")
		}
	})

	eng := New(store, bus)
	tr := &tracker{}

	_, err := eng.Run(context.Background(), operation(step(tr, "work", false, true)), Options{})

	require.NoError(t, err,
		"a failed presenter is logged and dropped, never propagated")
	assert.True(t, panicked, "the panic must still be reported")
	assert.Equal(t, []string{"work"}, tr.executed)
}

// TestReadOnlyStepFailureDoesNotDemandAHuman guards the distinction the
// RequiresInterventionOnFailure flag exists to draw.
//
// Health checks and smoke tests have no compensator because they mutate
// nothing. Treating their failure as "manual intervention required" would flag
// every transient failure for an operator acknowledgement, which trains people
// to clear the flag without looking -- and then the one time it matters, they
// clear that one too.
func TestReadOnlyStepFailureDoesNotDemandAHuman(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	readOnly := step(tr, "health-check", true, false) // fails, no compensator
	require.False(t, readOnly.RequiresInterventionOnFailure)

	op := operation(step(tr, "mutating", false, true), readOnly)

	result, err := eng.Run(context.Background(), op, Options{})
	require.Error(t, err)

	assert.Equal(t, domain.StatusCompensated, result.Record.Status,
		"a read-only step's failure is a clean rollback, not a state needing repair")
	assert.Equal(t, domain.ExitCompensated, domain.ExitCode(err))
	assert.Contains(t, tr.compensated, "mutating")
}

// TestAPlansStepsSayPlannedRatherThanPending is the record half of the plan.
//
// `pending` means a step has not run *yet*, and the whole point of a plan is
// that none of its steps was ever going to. The record already reports
// `succeeded` at the operation level -- correctly, because planning is what
// succeeded -- so `pending` steps underneath it are the only thing in the
// document still claiming work is owed.
func TestAPlansStepsSayPlannedRatherThanPending(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	first := step(tr, "would-run", false, true)
	satisfied := step(tr, "already-done", false, true)
	satisfied.Check = func(ctx context.Context, st *State) (bool, error) { return true, nil }

	res, err := eng.Run(context.Background(), operation(first, satisfied), Options{DryRun: true})
	require.NoError(t, err)

	assert.Equal(t, domain.StatusSucceeded, res.Record.Status,
		"planning succeeded; it is the steps that never ran")
	require.Len(t, res.Record.Steps, 2)
	for _, s := range res.Record.Steps {
		assert.Equal(t, domain.StepPlanned, s.Status,
			"step %q: a plan's steps are planned, not pending", s.ID)
	}
}

// TestAPlanIsNotSomethingResumeCanContinue guards the reason the status is its
// own value rather than a reuse of `pending`.
//
// FirstIncompleteStep treats pending as resumable -- correctly, for a run that
// stopped -- so a record whose steps are all pending reads as resumable from
// step 0. A plan's record is never journaled, so `--resume` cannot reach one
// today; this pins that it would be refused if it ever did.
func TestAPlanIsNotSomethingResumeCanContinue(t *testing.T) {
	eng, _, _ := newEngine()
	tr := &tracker{}

	res, err := eng.Run(context.Background(),
		operation(step(tr, "a", false, true), step(tr, "b", false, true)),
		Options{DryRun: true})
	require.NoError(t, err)

	_, resumable := res.Record.FirstIncompleteStep()
	assert.False(t, resumable,
		"a plan offered a step to resume from: resuming it would run every "+
			"step while reporting that it continued something")
}

// A flag a step learns while it runs reaches the journal with that step's
// record, even when a later step fails, and never the caller's own map.
func TestAFlagAStepSetsIsJournalledWithIt(t *testing.T) {
	eng, store, _ := newEngine()
	tr := &tracker{}

	learn := Step{
		ID: "learn", Description: "learn", Idempotent: true, OnFailure: Abort,
		Execute: func(ctx context.Context, st *State) error {
			st.SetFlag("input.snapshot", "12 sha256:abc")
			return nil
		},
	}
	op := operation(learn, step(tr, "fail", true, false))
	op.Flags = map[string]string{"task": "restore"}

	result, err := eng.Run(context.Background(), op, Options{})
	require.Error(t, err)

	assert.Equal(t, map[string]string{"task": "restore", "input.snapshot": "12 sha256:abc"}, result.Record.Flags)
	assert.Equal(t, "12 sha256:abc", store.last().Flags["input.snapshot"],
		"the flag was not journalled with the operation that failed after it")
	assert.Equal(t, map[string]string{"task": "restore"}, op.Flags, "the caller's map was written to")
}

// Every clear the engine says names the record it is about: the bare flag
// acknowledges the first record held, which beside another is not necessarily
// this one (#877). A resume keeps its record's id under an operation id of its
// own, so the record is the one named, not the run.
func TestEveryClearTheEngineSaysNamesTheRecord(t *testing.T) {
	const clear = "`morzer status --clear-intervention=op_wreck`"
	prior := func(status domain.StepStatus, idempotent bool) *domain.OperationRecord {
		return &domain.OperationRecord{
			ID: "op_wreck", Type: domain.OpTypeApply, Status: domain.StatusInterrupted,
			StartedAt: domain.NewTime(time.Now()),
			Steps:     []domain.StepRecord{{ID: "a", Status: status, Idempotent: idempotent}},
		}
	}
	for name, tc := range map[string]struct {
		step  func(tr *tracker) Step
		prior *domain.OperationRecord
	}{
		"a step that cannot undo what it changed": {
			step: func(tr *tracker) Step {
				s := step(tr, "a", true, false)
				s.RequiresInterventionOnFailure = true
				return s
			},
			prior: prior(domain.StepPending, true),
		},
		"a step that fails past the point of no return": {
			step: func(tr *tracker) Step {
				s := step(tr, "a", false, false)
				s.Execute = func(ctx context.Context, st *State) error {
					st.PassPointOfNoReturn("the data is half written")
					return errors.New("injected: the disk filled")
				}
				return s
			},
			prior: prior(domain.StepPending, true),
		},
		"a resume refused over a step not safe to repeat": {
			step:  func(tr *tracker) Step { return step(tr, "a", false, true) },
			prior: prior(domain.StepRunning, false),
		},
	} {
		t.Run(name, func(t *testing.T) {
			eng, _, _ := newEngine()
			op := operation(tc.step(&tracker{}))
			op.ID = "op_resume"

			_, err := eng.Run(context.Background(), op, Options{Resume: true, Prior: tc.prior})

			require.Error(t, err)
			assert.Contains(t, domain.AsError(err).Hint, clear)
		})
	}
}
