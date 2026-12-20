package suite

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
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
			remedy: "`morzer status --clear-intervention`",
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
		"interrupted before its point of no return": {
			rec: interrupted("op_cut", ""),
		},
		"running now": {
			rec:  running("op_live", domain.OpTypeApply),
			held: &ports.LockOwner{OperationID: "op_live", Type: string(domain.OpTypeApply)},
		},
		// A resume keeps the record's id and locks under a new one.
		"resumed now": {
			rec:  running("op_crashed", domain.OpTypeApply),
			held: &ports.LockOwner{OperationID: "op_resuming", Type: string(domain.OpTypeApply)},
		},
		// A backup runs over another's wreck, which no gate holds it back
		// from: the wreck is still one.
		"left running while another of its type runs": {
			rec:    running("op_crashed", domain.OpTypeBackup),
			alive:  running("op_backup", domain.OpTypeBackup),
			held:   &ports.LockOwner{OperationID: "op_backup", Type: string(domain.OpTypeBackup)},
			remedy: "`morzer status --clear-intervention`",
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

// An operation that finishes, or starts, while status reads the journal was
// running all along, and is not one a crash left: read once, the lock says
// nobody holds it beside a record that says it runs (#856).
func TestAnOperationThatEndsWhileTheJournalIsReadWasNotACrash(t *testing.T) {
	for name, finishes := range map[string]bool{"finishes": true, "starts": false} {
		t.Run(name, func(t *testing.T) {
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
			h.Deps.State = lockFlips{StateStore: state, flip: func() {
				if flipped {
					return
				}
				flipped = true
				if finishes {
					require.NoError(t, release())
				} else {
					take()
				}
			}}

			status, err := ops.GetStatus(ctx, h.Deps)
			require.NoError(t, err)
			require.True(t, flipped)
			assert.Empty(t, status.NeedsAttention, "an operation in flight was listed as a crash's")
		})
	}
}
