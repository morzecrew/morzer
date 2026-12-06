//go:build linux || darwin

package suite

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/lock"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// A facts run killed with SIGKILL -- by the kernel's OOM killer, or by systemd
// once a stop timed out -- left its record running for good, and every later
// operation refused over it, the next facts refresh included, until a person
// cleared it (#574). Once the deployment lock is taken over from a holder the
// lock proves gone, the facts run it was running is journaled as interrupted.
//
// The holder is a real process, killed for real: a child of this test binary
// takes the lock through the production locker and is sent SIGKILL, so the
// flock goes with it and its owner record stays, as a kill leaves them.

const holdLockEnv = "MORZER_TEST_HOLD_DEPLOYMENT_LOCK"

// Which PID the child records as the holder's.
const (
	holderSelf            = "self"              // its own: dead once killed
	holderParentWrongTime = "parent-wrong-time" // a live PID, another process's start time: reused
	holderParent          = "parent"            // a live PID with its own start time: not gone
)

// TestHoldTheDeploymentLockAsAChild is the child: it takes the deployment lock
// as a task operation and waits to be killed.
func TestHoldTheDeploymentLockAsAChild(t *testing.T) {
	spec := os.Getenv(holdLockEnv)
	if spec == "" {
		t.Skip("run by the killed-task tests as their lock holder")
	}
	parts := strings.Split(spec, "|")
	require.Len(t, parts, 3)
	dir, opID, mode := parts[0], parts[1], parts[2]
	owner := ports.LockOwner{OperationID: opID, Type: string(domain.OpTypeTask)}
	switch mode {
	case holderParentWrongTime:
		// One tick after boot: no live process started then.
		owner.PID, owner.PIDStart = os.Getppid(), 1
	case holderParent:
		owner.PID = os.Getppid()
	}
	if _, err := lock.New(dir).Acquire(context.Background(), "deployment", ports.LockOptions{Owner: owner}); err != nil {
		t.Fatalf("the child could not take the lock: %v", err)
	}
	_, _ = os.Stdout.WriteString("holding\n")
	time.Sleep(time.Hour)
}

// killedHolder runs a child that takes the deployment lock in locks for opID,
// recording the holder mode names, then kills it with SIGKILL once it holds the
// lock.
func killedHolder(t *testing.T, locks, opID, mode string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHoldTheDeploymentLockAsAChild$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), holdLockEnv+"="+locks+"|"+opID+"|"+mode)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	cmd.Stderr = cmd.Stdout
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	held := make(chan bool, 1)
	go func() {
		lines := bufio.NewScanner(stdout)
		for lines.Scan() {
			if lines.Text() == "holding" {
				held <- true
				break
			}
		}
		close(held)
		for lines.Scan() {
		}
	}()
	select {
	case ok := <-held:
		require.True(t, ok, "the child ended without taking the lock")
	case <-time.After(30 * time.Second):
		t.Fatal("the child never took the lock")
	}

	require.NoError(t, cmd.Process.Signal(syscall.SIGKILL))
	_ = cmd.Wait()
	_, err = os.Stat(filepath.Join(locks, "deployment.owner.json"))
	require.NoError(t, err, "the kill left no owner record, so nothing here is what a kill leaves")
}

// runningTask is the record a facts run's engine had written when it was
// killed: running, inside its second step.
func runningTask(id string) domain.OperationRecord {
	return domain.OperationRecord{
		SchemaVersion: domain.OperationSchemaVersion, ID: id, Type: domain.OpTypeTask,
		Status: domain.StatusRunning, StartedAt: domain.NewTime(time.Now().Add(-time.Hour)),
		Flags: map[string]string{"task": "facts", "service": "app", "facts": "true"},
		Steps: []domain.StepRecord{
			{ID: "render-secrets", Status: domain.StepSucceeded, Idempotent: true},
			{ID: "run-task", Status: domain.StepRunning},
		},
	}
}

// killedTaskHarness is an applied installation with a reindex task, on the
// production locker, whose journal holds rec, left by a holder killed as mode
// says.
func killedTaskHarness(t *testing.T, rec domain.OperationRecord, mode string) *harness {
	t.Helper()
	h := taskHarness(t, "", reindexTask)
	h.Deps.Locker = lock.ForLayout(h.Paths)
	require.NoError(t, h.Deps.State.AppendOperation(context.Background(), rec))
	killedHolder(t, h.Paths.LockDir(), rec.ID, mode)
	return h
}

func latest(t *testing.T, h *harness, id string) domain.OperationRecord {
	t.Helper()
	recs, err := h.Deps.State.Operations(context.Background(), ports.Filter{ID: id})
	require.NoError(t, err)
	require.Len(t, recs, 1)
	return recs[0]
}

func warnedOf(h *harness) []string {
	var out []string
	for _, e := range h.Events.OfKind(events.KindMessage) {
		if e.Level == events.LevelWarn {
			out = append(out, e.Message)
		}
	}
	return out
}

func TestATaskKilledMidRunIsInterruptedWhenTheLockIsNextTaken(t *testing.T) {
	for name, mode := range map[string]string{
		"its PID is gone":       holderSelf,
		"its PID was handed on": holderParentWrongTime,
	} {
		t.Run(name, func(t *testing.T) {
			h := killedTaskHarness(t, runningTask("op_killed"), mode)

			_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
			require.NoError(t, err, "a task whose process was killed still refused the next")

			rec := latest(t, h, "op_killed")
			assert.Equal(t, domain.StatusInterrupted, rec.Status)
			assert.False(t, rec.FinishedAt.IsZero(), "an interrupted record carries when it was found ended")
			assert.Equal(t, domain.StepInterrupted, rec.Steps[1].Status, "the step in flight is not marked interrupted")
			assert.Equal(t, domain.StepSucceeded, rec.Steps[0].Status, "a step that finished lost its outcome")
			require.NotNil(t, rec.Error)
			assert.Contains(t, rec.Error.Message, "run-task")
			assert.NotEmpty(t, rec.Flags["abandoned_at"], "the record does not say it was found abandoned")
			assert.Equal(t, "facts", rec.Flags["task"], "the record lost the flags it was journaled with")

			said := strings.Join(warnedOf(h), "\n")
			assert.Contains(t, said, "op_killed", "the output did not say which operation was interrupted")

			// The record the next run finds is its predecessor's, released.
			_, err = ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
			require.NoError(t, err)
			assert.Equal(t, 1, strings.Count(strings.Join(warnedOf(h), "\n"), "op_killed"),
				"the second run interrupted the task again")
			assert.Equal(t, rec, latest(t, h, "op_killed"), "the second run rewrote the record")
		})
	}
}

// A holder whose PID is alive with its own start time is not proved gone,
// whatever the flock says, so its record stays and still refuses.
func TestARunningTaskWhoseHolderMayBeAliveStillRefuses(t *testing.T) {
	h := killedTaskHarness(t, runningTask("op_alive"), holderParent)

	_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "op_alive", "refused for something other than the record")
	assert.Equal(t, domain.StatusRunning, latest(t, h, "op_alive").Status)
}

// Only a task is cleared: an apply, update, restore or a sync's converge killed
// midway is resumed or cleared by a person, and a record whose kind this
// manager does not know, or that names none, is left to one too.
func TestOnlyATaskIsInterruptedForItsKilledHolder(t *testing.T) {
	for _, kind := range []domain.OperationType{
		domain.OpTypeApply, domain.OpTypeUpdate, domain.OpTypeRestore, domain.OpTypeRollback, domain.OpTypeConfig,
		"", "a-kind-from-later",
	} {
		t.Run(string(kind), func(t *testing.T) {
			rec := runningTask("op_killed")
			rec.Type = kind
			h := killedTaskHarness(t, rec, holderSelf)

			_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
			require.Error(t, err)
			assert.Contains(t, domain.AsError(err).Message, "op_killed", "refused for something other than the record")
			assert.Equal(t, domain.StatusRunning, latest(t, h, "op_killed").Status)
		})
	}
}

// Only the facts run, too. A task's container is the runtime's, and outlives a
// manager killed with SIGKILL, so an operator's task -- a restore, a reindex --
// may still be at work when its manager is gone. Its record keeps refusing
// until a person has looked; the facts run, which nobody is there to clear,
// only prints.
func TestAnOperatorsTaskIsNotInterruptedForItsKilledHolder(t *testing.T) {
	for name, flags := range map[string]map[string]string{
		"an operator's task":          {"task": "reindex", "service": "app"},
		"a facts flag that is not on": {"task": "facts", "service": "app", "facts": "false"},
		"no flags":                    nil,
	} {
		t.Run(name, func(t *testing.T) {
			rec := runningTask("op_killed")
			rec.Flags = flags
			h := killedTaskHarness(t, rec, holderSelf)

			_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
			require.Error(t, err)
			assert.Contains(t, domain.AsError(err).Message, "op_killed", "refused for something other than the record")
			assert.Equal(t, domain.StatusRunning, latest(t, h, "op_killed").Status)
		})
	}
}

// A task killed after it journaled its outcome, before it let the lock go,
// keeps that outcome.
func TestATaskKilledAfterItFinishedKeepsItsOutcome(t *testing.T) {
	rec := runningTask("op_finished")
	rec.Status = domain.StatusSucceeded
	rec.Steps[1].Status = domain.StepSucceeded
	h := killedTaskHarness(t, rec, holderSelf)

	_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
	require.NoError(t, err)
	assert.Equal(t, domain.StatusSucceeded, latest(t, h, "op_finished").Status)
	assert.NotContains(t, strings.Join(warnedOf(h), "\n"), "op_finished")
}

// A self-update takes every installation's deployment lock, unattended when
// the update timer runs it, and interrupts what a killed holder left in any of
// them.
func TestASelfUpdateInterruptsATaskAKilledHolderLeft(t *testing.T) {
	s := newSelfUpdateHost(t, "0.12.0")
	other := domain.PathsUnder(s.Root, "other")
	journal := state.New(other)
	require.NoError(t, journal.AppendOperation(context.Background(), runningTask("op_killed")))
	killedHolder(t, other.LockDir(), "op_killed", holderSelf)

	_, err := ops.SelfUpdate(context.Background(), s.Deps, ops.SelfUpdateOptions{})
	require.NoError(t, err)
	recs, err := journal.Operations(context.Background(), ports.Filter{ID: "op_killed"})
	require.NoError(t, err)
	require.Len(t, recs, 1)
	assert.Equal(t, domain.StatusInterrupted, recs[0].Status)
}

// The gone holder proves only the operation it named gone. A task record it
// did not name may belong to a process the lock knows nothing of, so it still
// refuses, and a holder that named no operation proves nothing about a record
// that names none either.
func TestATaskIsInterruptedOnlyForTheHolderThatRanIt(t *testing.T) {
	for name, tc := range map[string]struct{ held, recorded string }{
		"another operation's holder":       {"op_other", "op_killed"},
		"a holder that named no operation": {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := taskHarness(t, "", reindexTask)
			h.Deps.Locker = lock.ForLayout(h.Paths)
			require.NoError(t, h.Deps.State.AppendOperation(context.Background(), runningTask(tc.recorded)))
			killedHolder(t, h.Paths.LockDir(), tc.held, holderSelf)

			_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
			require.Error(t, err, "a task was let past a record its holder did not name")
			assert.Contains(t, domain.AsError(err).Message, "(task) did not finish", "refused for something other than the record")
			// Refused before the lock: what the dead holder left is still
			// there for a command it does name.
			left, held, err := lock.ForLayout(h.Paths).Owner(context.Background(), "deployment")
			require.NoError(t, err)
			assert.False(t, held)
			assert.NotZero(t, left.PID, "the refusal took the lock and spent the dead holder's record")
			// By hand: a filter on no ID selects every record.
			recs, err := h.Deps.State.Operations(context.Background(), ports.Filter{Type: domain.OpTypeTask})
			require.NoError(t, err)
			require.Len(t, recs, 1)
			assert.Equal(t, domain.StatusRunning, recs[0].Status)
		})
	}
}

// refusingAppend fails every journal write for one operation.
type refusingAppend struct {
	ports.StateStore
	id string
}

func (s refusingAppend) AppendOperation(ctx context.Context, rec domain.OperationRecord) error {
	if rec.ID == s.id {
		return assert.AnError
	}
	return s.StateStore.AppendOperation(ctx, rec)
}

// A record that cannot be rewritten stays running and refuses, as before this
// existed, and the output says why it was not interrupted.
func TestATaskThatCannotBeJournaledInterruptedStillRefuses(t *testing.T) {
	h := killedTaskHarness(t, runningTask("op_killed"), holderSelf)
	h.Deps.State = refusingAppend{StateStore: h.Deps.State, id: "op_killed"}

	_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "op_killed", "refused for something other than the record")
	assert.Contains(t, strings.Join(warnedOf(h), "\n"), "op_killed (task) was left running by process")
	assert.Contains(t, strings.Join(warnedOf(h), "\n"), "could not be journaled as interrupted")
	assert.NotContains(t, strings.Join(warnedOf(h), "\n"), "journaled it as interrupted", "a write that failed was reported as made")
	assert.Equal(t, domain.StatusRunning, latest(t, h, "op_killed").Status)
}

// unreadableRecord fails the read of one operation's record.
type unreadableRecord struct {
	ports.StateStore
	id string
}

func (s unreadableRecord) Operations(ctx context.Context, f ports.Filter) ([]domain.OperationRecord, error) {
	if f.ID == s.id {
		return nil, assert.AnError
	}
	return s.StateStore.Operations(ctx, f)
}

// A record that cannot be read back once the lock is taken is not interrupted,
// and the output says so: taking the lock spent the dead holder's record, so no
// later command will find it again, and a person clears the task, as before
// this existed.
func TestATaskWhoseRecordCannotBeReadIsSaidSo(t *testing.T) {
	h := killedTaskHarness(t, runningTask("op_killed"), holderSelf)
	journal := h.Deps.State
	h.Deps.State = unreadableRecord{StateStore: journal, id: "op_killed"}

	_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "op_killed", "refused for something other than the record")
	said := strings.Join(warnedOf(h), "\n")
	assert.Contains(t, said, "op_killed")
	assert.Contains(t, said, "could not be read")
	h.Deps.State = journal
	assert.Equal(t, domain.StatusRunning, latest(t, h, "op_killed").Status)
}
