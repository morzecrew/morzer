package suite

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// goneHolder is the deployment lock a killed process left: nobody holds it,
// and its owner record names what the holder was running.
type goneHolder struct {
	ports.Locker
	owner ports.LockOwner
}

func (l goneHolder) Owner(ctx context.Context, name string) (ports.LockOwner, bool, error) {
	if name != "deployment" {
		return l.Locker.Owner(ctx, name)
	}
	return l.owner, false, nil
}

// What the gate holds the next converge back over needs a person, so status
// lists it with what clears it, and the metrics export, the fleet row and the
// console count it: flagged for manual intervention, left running by a process
// that died, or interrupted past its point of no return. Status listed only
// the first, so an operator watching it or the metric saw nothing while every
// unattended apply was refused (#856). The one running now is not stuck.
func TestWhatTheGateHoldsNeedsAttention(t *testing.T) {
	running := func(id string, typ domain.OperationType) domain.OperationRecord {
		return domain.OperationRecord{
			SchemaVersion: domain.OperationSchemaVersion, ID: id, Type: typ, Status: domain.StatusRunning,
			Steps: []domain.StepRecord{{ID: "converge", Status: domain.StepRunning}},
		}
	}
	interrupted := func(id, noReturn string) domain.OperationRecord {
		return domain.OperationRecord{
			SchemaVersion: domain.OperationSchemaVersion, ID: id, Type: domain.OpTypeApply,
			Status: domain.StatusInterrupted,
			Steps:  []domain.StepRecord{{ID: "converge", Status: domain.StepInterrupted, NoReturn: noReturn}},
		}
	}
	facts := running("op_facts", domain.OpTypeTask)
	facts.Flags = map[string]string{"task": "facts", "facts": "true"}

	for name, tc := range map[string]struct {
		rec domain.OperationRecord
		// alive is the record of the operation holding the lock, when it
		// has journaled one.
		alive domain.OperationRecord
		// held is the deployment lock's live holder, gone a dead one's.
		held, gone *ports.LockOwner
		// remedy is what status says clears it; empty when it is not listed.
		remedy string
	}{
		"flagged for a person": {
			rec: domain.OperationRecord{
				SchemaVersion: domain.OperationSchemaVersion, ID: "op_flagged", Type: domain.OpTypeUpdate,
				Status: domain.StatusManualIntervention,
			},
			remedy: "`morzer status --clear-intervention=op_flagged`",
		},
		"left running by a process that died": {
			rec:    running("op_crashed", domain.OpTypeApply),
			remedy: "`morzer apply --resume`",
		},
		// A kill leaves the lock's owner record naming what it ran.
		"left running by a process that died, its lock record left behind": {
			rec:    running("op_crashed", domain.OpTypeApply),
			gone:   &ports.LockOwner{OperationID: "op_crashed", Type: string(domain.OpTypeApply)},
			remedy: "`morzer apply --resume`",
		},
		"left running while another operation holds the lock": {
			rec:    running("op_crashed", domain.OpTypeApply),
			held:   &ports.LockOwner{OperationID: "op_backup", Type: string(domain.OpTypeBackup)},
			remedy: "`morzer apply --resume`",
		},
		"interrupted past its point of no return": {
			rec:    interrupted("op_cut", "the data is half written"),
			remedy: "`morzer apply --resume`",
		},
		// Until the resume journals it running, it is what the crash left:
		// a resume refused before then leaves it so.
		"interrupted past its point of no return, its resume not yet begun": {
			rec:    interrupted("op_cut", "the data is half written"),
			held:   &ports.LockOwner{OperationID: "op_resuming", Type: string(domain.OpTypeApply), Resumes: "op_cut"},
			remedy: "`morzer apply --resume`",
		},
		"interrupted before its point of no return": {
			rec: interrupted("op_cut", ""),
		},
		"running now": {
			rec:  running("op_live", domain.OpTypeApply),
			held: &ports.LockOwner{OperationID: "op_live", Type: string(domain.OpTypeApply)},
		},
		// A resume keeps the record's id and locks under a new one, naming
		// the record.
		"resumed now": {
			rec:  running("op_crashed", domain.OpTypeApply),
			held: &ports.LockOwner{OperationID: "op_resuming", Type: string(domain.OpTypeApply), Resumes: "op_crashed"},
		},
		"left running while another of its type is resumed": {
			rec:    running("op_crashed", domain.OpTypeApply),
			held:   &ports.LockOwner{OperationID: "op_resuming", Type: string(domain.OpTypeApply), Resumes: "op_other"},
			remedy: "`morzer apply --resume`",
		},
		// `backup push` locks as a backup and journals nothing; a backup
		// that has the lock and has not journaled yet is the same.
		"left running while a holder of its type journals nothing": {
			rec:    running("op_crashed", domain.OpTypeBackup),
			held:   &ports.LockOwner{OperationID: "op_push", Type: string(domain.OpTypeBackup)},
			remedy: "`morzer status --clear-intervention=op_crashed`",
		},
		// A backup runs over another's wreck, which no gate holds it back
		// from: the wreck is still one.
		"left running while another of its type runs": {
			rec:    running("op_crashed", domain.OpTypeBackup),
			alive:  running("op_backup", domain.OpTypeBackup),
			held:   &ports.LockOwner{OperationID: "op_backup", Type: string(domain.OpTypeBackup)},
			remedy: "`morzer status --clear-intervention=op_crashed`",
		},
		// The next lock journals it interrupted, so the gate holds nothing
		// back over it.
		"a facts run a dead holder left": {
			rec:  facts,
			gone: &ports.LockOwner{OperationID: "op_facts", Type: string(domain.OpTypeTask)},
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := fleetHarness(t)
			h.withFleetTarget(t)
			ctx := context.Background()
			rec := tc.rec
			rec.StartedAt = domain.NewTime(time.Now().Add(time.Minute))
			require.NoError(t, h.Deps.State.AppendOperation(ctx, rec))
			if tc.alive.ID != "" {
				alive := tc.alive
				alive.StartedAt = domain.NewTime(time.Now().Add(2 * time.Minute))
				require.NoError(t, h.Deps.State.AppendOperation(ctx, alive))
			}
			if tc.held != nil {
				release, err := h.Locker.Acquire(ctx, "deployment", ports.LockOptions{Owner: *tc.held})
				require.NoError(t, err)
				defer func() { _ = release() }()
			}
			if tc.gone != nil {
				h.Deps.Locker = goneHolder{Locker: h.Deps.Locker, owner: *tc.gone}
			}
			want := 0
			if tc.remedy != "" {
				want = 1
			}

			status, err := ops.GetStatus(ctx, h.Deps)
			require.NoError(t, err)
			require.Len(t, status.NeedsAttention, want, "status")
			if want == 1 {
				assert.Equal(t, rec.ID, status.NeedsAttention[0].ID)
				assert.Contains(t, status.NeedsAttention[0].Remedy, tc.remedy)
				// And one that reaches this record whatever else is
				// held: --resume continues the newest of its type.
				assert.Contains(t, status.NeedsAttention[0].Remedy, "`morzer status --clear-intervention="+rec.ID+"`")
				assert.False(t, status.Healthy(), "a machine whose next converge is held reads as healthy")
			}

			report, err := ops.Metrics(ctx, h.Deps, ops.MetricsOptions{})
			require.NoError(t, err)
			count, ok := sample(parseMetrics(t, report.Text), "morzer_operations_needing_attention")
			require.True(t, ok, "no attention count:\n%s", report.Text)
			assert.Equal(t, float64(want), count, "the metric")

			published, err := ops.FleetPublish(ctx, h.Deps,
				ops.FleetPublishOptions{TargetOptions: ops.TargetOptions{Options: ops.Options{DryRun: true}}})
			require.NoError(t, err)
			row, ok := published.Data.(ops.FleetPublishReport)
			require.True(t, ok)
			assert.Equal(t, want, row.Row.Health.Attention, "the fleet row")

			summary, err := ops.Summarize(ctx, h.Deps)
			require.NoError(t, err)
			assert.Len(t, summary.NeedsAttention, want, "the console")
			if want == 1 && summary.Running != nil {
				assert.NotEqual(t, rec.ID, summary.Running.ID, "the console drew a held operation as running")
			}

			// Doctor reports what status lists, a resume running now
			// included, with the remedy status gives it (#876, #877).
			doctor, err := ops.Doctor(ctx, h.Deps)
			require.NoError(t, err)
			check := findCheck(t, doctor, "config.operations")
			if want == 0 {
				assert.Equal(t, "ok", check.Status, "doctor reported what status does not list: %s", check.Message)
			} else {
				assert.Equal(t, "fail", check.Status, "doctor")
				assert.Contains(t, check.Message, rec.ID)
				assert.Contains(t, check.Remedy, tc.remedy)
				assert.Contains(t, check.Remedy, "`morzer status --clear-intervention="+rec.ID+"`")
			}

			// What is listed is what the gate holds, by its own refusal.
			if want == 1 && tc.held == nil {
				_, err = ops.Apply(ctx, h.Deps, ops.Options{})
				require.Error(t, err)
				assert.Contains(t, err.Error(), rec.ID)
				assert.Contains(t, domain.AsError(err).Hint, tc.remedy)
			}
		})
	}
}

// statusMidResume reads status the moment a resume first journals the record
// it continues: what a reader outside the lock sees while the resume runs it.
type statusMidResume struct {
	ports.StateStore
	d    *ops.Deps
	id   string
	read bool
	held []ops.Attention
	err  error
}

func (s *statusMidResume) AppendOperation(ctx context.Context, rec domain.OperationRecord) error {
	if err := s.StateStore.AppendOperation(ctx, rec); err != nil {
		return err
	}
	if rec.ID == s.id && !s.read {
		s.read = true
		var status ops.Status
		status, s.err = ops.GetStatus(ctx, s.d)
		s.held = status.NeedsAttention
	}
	return nil
}

// notHeldWhileResumed has status read while a resume runs the record id, and
// returns the check that it did not list it: the lock names what a resume
// runs, so status can tell it from a crash's (#856).
func notHeldWhileResumed(t *testing.T, h *harness, id string) func() {
	t.Helper()
	watch := &statusMidResume{StateStore: h.Deps.State, d: h.Deps, id: id}
	state, eng := h.Deps.State, h.Deps.Engine
	h.Deps.State, h.Deps.Engine = watch, engine.New(watch, h.Deps.Bus)
	return func() {
		t.Helper()
		h.Deps.State, h.Deps.Engine = state, eng
		require.True(t, watch.read, "the resume never journaled %s", id)
		require.NoError(t, watch.err)
		for _, held := range watch.held {
			assert.NotEqual(t, id, held.ID, "status listed the record a resume was running as held")
		}
	}
}

// lockFlips is a journal across whose read the deployment lock changes hands:
// the operation it names finishes, or starts, between the journal's read and
// the lock's.
type lockFlips struct {
	ports.StateStore
	flip func()
}

func (s lockFlips) Operations(ctx context.Context, f ports.Filter) ([]domain.OperationRecord, error) {
	recs, err := s.StateStore.Operations(ctx, f)
	s.flip()
	return recs, err
}

// unfinishedFlips is lockFlips for the read of the unfinished records, which
// doctor's config.operations makes and no other check of its harness does.
type unfinishedFlips struct {
	ports.StateStore
	flip func()
}

func (s unfinishedFlips) UnfinishedOperations(ctx context.Context) ([]domain.OperationRecord, error) {
	recs, err := s.StateStore.UnfinishedOperations(ctx)
	s.flip()
	return recs, err
}

// An operation that finishes, or starts, while status or doctor reads the
// journal was running all along, and is not one a crash left: read once, the
// lock says nobody holds it beside a record that says it runs (#856, #876).
func TestAnOperationThatEndsWhileTheJournalIsReadWasNotACrash(t *testing.T) {
	readers := map[string]struct {
		wrap func(state ports.StateStore, flip func()) ports.StateStore
		held func(t *testing.T, d *ops.Deps) string
	}{
		"status": {
			wrap: func(state ports.StateStore, flip func()) ports.StateStore { return lockFlips{state, flip} },
			held: func(t *testing.T, d *ops.Deps) string {
				status, err := ops.GetStatus(context.Background(), d)
				require.NoError(t, err)
				if len(status.NeedsAttention) == 0 {
					return ""
				}
				return status.NeedsAttention[0].ID
			},
		},
		"doctor": {
			wrap: func(state ports.StateStore, flip func()) ports.StateStore { return unfinishedFlips{state, flip} },
			held: func(t *testing.T, d *ops.Deps) string {
				doctor, err := ops.Doctor(context.Background(), d)
				require.NoError(t, err)
				if check := findCheck(t, doctor, "config.operations"); check.Status != "ok" {
					return check.Message
				}
				return ""
			},
		},
	}
	for name, finishes := range map[string]bool{"finishes": true, "starts": false} {
		for reader, read := range readers {
			t.Run(reader+", "+name, func(t *testing.T) {
				h := fleetHarness(t)
				h.withFleetTarget(t)
				ctx := context.Background()
				owner := ports.LockOwner{OperationID: "op_live", Type: string(domain.OpTypeApply)}
				require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
					SchemaVersion: domain.OperationSchemaVersion, ID: "op_live", Type: domain.OpTypeApply,
					Status: domain.StatusRunning, StartedAt: domain.NewTime(time.Now()),
				}))
				var release func() error
				take := func() {
					var err error
					release, err = h.Locker.Acquire(ctx, "deployment", ports.LockOptions{Owner: owner})
					require.NoError(t, err)
				}
				if finishes {
					take()
				}
				state := h.Deps.State
				flipped := false
				h.Deps.State = read.wrap(state, func() {
					if flipped {
						return
					}
					flipped = true
					if finishes {
						require.NoError(t, release())
					} else {
						take()
					}
				})

				held := read.held(t, h.Deps)
				require.True(t, flipped)
				assert.Empty(t, held, "an operation in flight was listed as a crash's")
			})
		}
	}
}

// `--resume` continues the newest record of its type, when that one is
// unfinished, and no other (findResumable). Status, the gate's refusal and
// doctor offer it only for that record; any other held record is offered
// `morzer doctor` and its named clear. Status offered the resume to every held
// record of a type that has one, which for all but the newest continues
// another record or is refused (#875).
func TestOnlyTheRecordAResumeContinuesIsOfferedIt(t *testing.T) {
	notOffered := func(t *testing.T, where, id, remedy string) {
		t.Helper()
		assert.NotContains(t, remedy, "--resume", "%s offered %s a resume that does not continue it", where, id)
		assert.Contains(t, remedy, "morzer doctor", where)
		assert.Contains(t, remedy, "`morzer status --clear-intervention="+id+"`", where)
	}

	t.Run("two interrupted restores", func(t *testing.T) {
		h, inst, _ := restoreHarness(t)
		older, _ := interruptRestore(t, h, inst, ports.RestoreVolumes, ops.RestoreOptions{})
		newer, _ := interruptRestore(t, h, inst, ports.RestoreVolumes, ops.RestoreOptions{})
		resume := "`morzer restore --resume --force --confirm " + inst.ID + "`"

		status, err := ops.GetStatus(context.Background(), h.Deps)
		require.NoError(t, err)
		require.Len(t, status.NeedsAttention, 2)
		for _, held := range status.NeedsAttention {
			switch held.ID {
			case newer.Record.ID:
				assert.Contains(t, held.Remedy, resume)
				assert.Contains(t, held.Remedy, "`morzer status --clear-intervention="+held.ID+"`")
			case older.Record.ID:
				notOffered(t, "status", held.ID, held.Remedy)
			default:
				t.Fatalf("status listed %s, neither restore", held.ID)
			}
		}

		// Doctor lists both, and gives the first the remedy status gives it.
		doctor, err := ops.Doctor(context.Background(), h.Deps)
		require.NoError(t, err)
		check := findCheck(t, doctor, "config.operations")
		assert.Contains(t, check.Message, older.Record.ID)
		assert.Contains(t, check.Message, newer.Record.ID)
		assert.Contains(t, check.Remedy, resume)
		assert.Contains(t, check.Remedy, "`morzer status` says what clears each of the others")

		// And the resume continues the one it was offered for.
		resumed, err := resumeRestore(h, inst)
		require.NoError(t, err)
		assert.Equal(t, newer.Record.ID, resumed.Record.ID)
	})

	// Status reads the journal in the order operations last ran, which is
	// not the order they started in; a resume takes the newest by start.
	t.Run("two crashed applies, the older written last", func(t *testing.T) {
		h := appliedHarness(t)
		at := time.Now().Add(time.Hour)
		for _, rec := range []domain.OperationRecord{
			{ID: "op_newer", StartedAt: domain.NewTime(at.Add(time.Minute))},
			{ID: "op_older", StartedAt: domain.NewTime(at)},
		} {
			rec.SchemaVersion, rec.Type, rec.Status = domain.OperationSchemaVersion, domain.OpTypeApply, domain.StatusRunning
			require.NoError(t, h.Deps.State.AppendOperation(context.Background(), rec))
		}

		status, err := ops.GetStatus(context.Background(), h.Deps)
		require.NoError(t, err)
		require.Len(t, status.NeedsAttention, 2)
		for _, held := range status.NeedsAttention {
			if held.ID == "op_newer" {
				assert.Contains(t, held.Remedy, "`morzer apply --resume`")
			} else {
				notOffered(t, "status", held.ID, held.Remedy)
			}
		}

		// The resume takes the newer, and the gate holds it back over the
		// older, offering that one no resume.
		_, err = ops.Apply(context.Background(), h.Deps, ops.Options{Resume: true})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "op_older")
		notOffered(t, "the gate", "op_older", domain.AsError(err).Hint)
	})

	// The journal orders two that started in the same second by which
	// reached it first, the order a resume reads; clearing the older writes
	// it last, which puts it first in the order operations last ran.
	t.Run("two crashed applies started in one second, the older cleared", func(t *testing.T) {
		h := appliedHarness(t)
		at := domain.NewTime(time.Now().Add(time.Hour))
		for _, id := range []string{"op_older", "op_newer"} {
			require.NoError(t, h.Deps.State.AppendOperation(context.Background(), domain.OperationRecord{
				SchemaVersion: domain.OperationSchemaVersion, ID: id, Type: domain.OpTypeApply,
				Status: domain.StatusRunning, StartedAt: at,
			}))
		}
		_, err := ops.ClearIntervention(context.Background(), h.Deps, "op_older")
		require.NoError(t, err)

		status, err := ops.GetStatus(context.Background(), h.Deps)
		require.NoError(t, err)
		require.Len(t, status.NeedsAttention, 1)
		require.Equal(t, "op_newer", status.NeedsAttention[0].ID)
		assert.Contains(t, status.NeedsAttention[0].Remedy, "`morzer apply --resume`",
			"status offered no resume to the record a resume continues")

		// Which it does: the resume takes op_newer, and refuses it only
		// for the steps a hand-built record lacks.
		_, err = ops.Apply(context.Background(), h.Deps, ops.Options{Resume: true})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "operation op_newer journaled 0 steps")
	})

	t.Run("a crashed apply a newer one finished after", func(t *testing.T) {
		h := appliedHarness(t)
		at := time.Now().Add(time.Hour)
		for _, rec := range []domain.OperationRecord{
			{ID: "op_crashed", Status: domain.StatusRunning, StartedAt: domain.NewTime(at)},
			{ID: "op_finished", Status: domain.StatusSucceeded, StartedAt: domain.NewTime(at.Add(time.Minute))},
		} {
			rec.SchemaVersion, rec.Type = domain.OperationSchemaVersion, domain.OpTypeApply
			require.NoError(t, h.Deps.State.AppendOperation(context.Background(), rec))
		}

		status, err := ops.GetStatus(context.Background(), h.Deps)
		require.NoError(t, err)
		require.Len(t, status.NeedsAttention, 1)
		notOffered(t, "status", "op_crashed", status.NeedsAttention[0].Remedy)
	})

	t.Run("a restore a newer one finished after", func(t *testing.T) {
		h, inst, _ := restoreHarness(t)
		held, _ := interruptRestore(t, h, inst, ports.RestoreVolumes, ops.RestoreOptions{})
		_, err := ops.Restore(context.Background(), h.Deps, ops.RestoreOptions{
			Options: ops.Options{Force: true}, ConfirmedInstallationID: inst.ID,
		})
		require.NoError(t, err)
		id := held.Record.ID

		status, err := ops.GetStatus(context.Background(), h.Deps)
		require.NoError(t, err)
		require.Len(t, status.NeedsAttention, 1)
		require.Equal(t, id, status.NeedsAttention[0].ID)
		notOffered(t, "status", id, status.NeedsAttention[0].Remedy)

		_, err = ops.Apply(context.Background(), h.Deps, ops.Options{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), id)
		notOffered(t, "the gate", id, domain.AsError(err).Hint)

		doctor, err := ops.Doctor(context.Background(), h.Deps)
		require.NoError(t, err)
		notOffered(t, "doctor", id, findCheck(t, doctor, "config.operations").Remedy)

		// What a resume would have done.
		_, err = resumeRestore(h, inst)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no interrupted restore operation to resume")
	})
}
