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

// countingJournal counts the reads of the operation journal, through whichever
// of the three methods makes them. Each reads the whole file.
type countingJournal struct {
	ports.StateStore
	reads *int
}

func (s countingJournal) Operations(ctx context.Context, f ports.Filter) ([]domain.OperationRecord, error) {
	*s.reads++
	return s.StateStore.Operations(ctx, f)
}

func (s countingJournal) LastOperation(ctx context.Context) (domain.OperationRecord, bool, error) {
	*s.reads++
	return s.StateStore.LastOperation(ctx)
}

func (s countingJournal) UnfinishedOperations(ctx context.Context) ([]domain.OperationRecord, error) {
	*s.reads++
	return s.StateStore.UnfinishedOperations(ctx)
}

func countJournalReads(h *harness) *int {
	var reads int
	h.Deps.State = countingJournal{StateStore: h.Deps.State, reads: &reads}
	return &reads
}

// A command reads the journal once for everything it shows from it.
//
// The journal is never compacted, so a read costs more the longer the machine
// has run, and `status` read it three times: for the last operation, for what
// needs attention, and to ask whether anything was ever applied. The fleet row
// read it twice, and the metrics export, every minute where its timer is
// installed, three times (#573).
//
// The one read serves every field: the newest record is the last operation,
// and a record flagged for a person needs attention, not one running, whose
// process holds the deployment lock.
func TestStatusReadsTheJournalOnce(t *testing.T) {
	h := appliedHarness(t)
	ctx := context.Background()
	at := time.Now()
	for _, rec := range []domain.OperationRecord{
		{ID: "op_flagged", Type: domain.OpTypeUpdate, Status: domain.StatusManualIntervention,
			StartedAt: domain.NewTime(at.Add(time.Hour))},
		{ID: "op_running", Type: domain.OpTypeBackup, Status: domain.StatusRunning,
			StartedAt: domain.NewTime(at.Add(2 * time.Hour))},
	} {
		require.NoError(t, h.Deps.State.AppendOperation(ctx, rec))
	}
	release, err := h.Locker.Acquire(ctx, "deployment", ports.LockOptions{
		Owner: ports.LockOwner{OperationID: "op_running", Type: string(domain.OpTypeBackup)},
	})
	require.NoError(t, err)
	defer func() { _ = release() }()
	reads := countJournalReads(h)

	status, err := ops.GetStatus(ctx, h.Deps)
	require.NoError(t, err)
	require.NotNil(t, status.LastOperation, "the read served nothing, so its count says nothing")
	assert.Equal(t, "op_running", status.LastOperation.ID, "the last operation is not the newest")
	require.Len(t, status.NeedsAttention, 1, "a running operation was shown as needing attention")
	assert.Equal(t, "op_flagged", status.NeedsAttention[0].ID)
	assert.Equal(t, 1, *reads, "status read the journal more than once")
}

func TestMetricsReadTheJournalOnce(t *testing.T) {
	h := appliedHarness(t)
	reads := countJournalReads(h)

	report, err := ops.Metrics(context.Background(), h.Deps, ops.MetricsOptions{})
	require.NoError(t, err)
	families := parseMetrics(t, report.Text)
	_, ok := sample(families, "morzer_last_operation_success", "type", "apply")
	require.True(t, ok, "the read served nothing, so its count says nothing:\n%s", report.Text)
	_, ok = sample(families, "morzer_runtime_up")
	require.True(t, ok, "the runtime was not asked, so whether anything was applied was not read:\n%s", report.Text)
	assert.Equal(t, 1, *reads, "the metrics export read the journal more than once")
}

// Before the first apply the runtime has no project to describe, so it is not
// asked: the same read says so.
func TestMetricsBeforeTheFirstApplyAskNoRuntime(t *testing.T) {
	h := newHarness(t)
	h.install()
	ctx := context.Background()
	require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
		ID: "op_init", Type: domain.OpTypeInit, Status: domain.StatusSucceeded,
		StartedAt: domain.NewTime(time.Now()),
	}))
	reads := countJournalReads(h)

	report, err := ops.Metrics(ctx, h.Deps, ops.MetricsOptions{})
	require.NoError(t, err)
	families := parseMetrics(t, report.Text)
	_, ok := sample(families, "morzer_last_operation_success", "type", "init")
	require.True(t, ok, "the read served nothing, so its count says nothing:\n%s", report.Text)
	_, asked := sample(families, "morzer_runtime_up")
	assert.False(t, asked, "the runtime was asked about a project never applied:\n%s", report.Text)
	assert.Equal(t, 1, *reads, "the metrics export read the journal more than once")
}

func TestTheFleetRowReadsTheJournalOnce(t *testing.T) {
	h := fleetHarness(t)
	h.withFleetTarget(t)
	h.setHookEnv()
	applyOnce(t, h)
	reads := countJournalReads(h)

	// A dry run builds the row and refreshes no facts, so every read
	// counted is the row's.
	result, err := ops.FleetPublish(context.Background(), h.Deps,
		ops.FleetPublishOptions{TargetOptions: ops.TargetOptions{Options: ops.Options{DryRun: true}}})
	require.NoError(t, err)
	report, ok := result.Data.(ops.FleetPublishReport)
	require.True(t, ok)
	row := report.Row
	require.NotNil(t, row.LastOperation, "the read served nothing, so its count says nothing")
	assert.Equal(t, string(domain.OpTypeApply), row.LastOperation.Kind)
	assert.Equal(t, 1, *reads, "the fleet row read the journal more than once")
}

// A journal that cannot be read shows nothing from it, and stops nothing else:
// status still answers, and the metrics export still asks the runtime, since
// whether anything was applied is not known.
func TestAJournalThatCannotBeReadShowsNothingFromIt(t *testing.T) {
	h := appliedHarness(t)
	ctx := context.Background()
	h.Deps.State = failingJournalStore{StateStore: h.Deps.State, err: assert.AnError}

	status, err := ops.GetStatus(ctx, h.Deps)
	require.NoError(t, err, "an unreadable journal must not fail status")
	assert.Nil(t, status.LastOperation)
	assert.Empty(t, status.NeedsAttention)
	assert.NotEmpty(t, status.Services, "the runtime was not asked")

	report, err := ops.Metrics(ctx, h.Deps, ops.MetricsOptions{})
	require.NoError(t, err)
	families := parseMetrics(t, report.Text)
	_, counted := sample(families, "morzer_operations_needing_attention")
	assert.False(t, counted, "a journal that could not be read was exported as a count:\n%s", report.Text)
	_, asked := sample(families, "morzer_runtime_up")
	assert.True(t, asked, "the runtime was not asked:\n%s", report.Text)
}
