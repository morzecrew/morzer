package suite

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// resumedLast journals an apply that failed, a later apply that succeeded, and
// the first apply resumed after both and failed again. A resume keeps the id
// and start time of its first run, so by start time the second apply is the
// newest, and by when they last ran the first is (#604). It returns the first
// apply's id and when its resume finished.
func resumedLast(t *testing.T, h *harness) (string, time.Time) {
	t.Helper()
	ctx := context.Background()
	base := time.Now().Add(time.Hour).Truncate(time.Second)
	first := domain.OperationRecord{
		ID: "op_first", Type: domain.OpTypeApply, Status: domain.StatusFailed,
		StartedAt: domain.NewTime(base), FinishedAt: domain.NewTime(base.Add(time.Minute)),
	}
	resumed := first
	resumed.FinishedAt = domain.NewTime(base.Add(2 * time.Hour))
	for _, rec := range []domain.OperationRecord{
		first,
		{
			ID: "op_second", Type: domain.OpTypeApply, Status: domain.StatusSucceeded,
			StartedAt: domain.NewTime(base.Add(time.Hour)), FinishedAt: domain.NewTime(base.Add(time.Hour + time.Minute)),
		},
		resumed,
	} {
		require.NoError(t, h.Deps.State.AppendOperation(ctx, rec))
	}
	return first.ID, resumed.FinishedAt.Time
}

// The last operation is the one that ran last, a resumed one included.
func TestStatusNamesAResumedOperationAsTheLast(t *testing.T) {
	h := appliedHarness(t)
	id, _ := resumedLast(t, h)

	status, err := ops.GetStatus(context.Background(), h.Deps)
	require.NoError(t, err)
	require.NotNil(t, status.LastOperation)
	assert.Equal(t, id, status.LastOperation.ID, "status named an operation that ran before the resume")
}

// Each type's last outcome is that of the operation of the type that finished
// last, a resumed one included.
func TestTheMetricsReportAResumedOperationAsTheLastOfItsType(t *testing.T) {
	h := appliedHarness(t)
	_, finished := resumedLast(t, h)

	report, err := ops.Metrics(context.Background(), h.Deps, ops.MetricsOptions{})
	require.NoError(t, err)
	families := parseMetrics(t, report.Text)
	ok, found := sample(families, "morzer_last_operation_success", "type", "apply")
	require.True(t, found, "%s", report.Text)
	assert.Equal(t, 0.0, ok, "the metric reported the apply the resume ran after")
	at, found := sample(families, "morzer_last_operation_timestamp_seconds", "type", "apply")
	require.True(t, found, "%s", report.Text)
	assert.Equal(t, float64(finished.Unix()), at)
}

// The fleet row's last operation is the one that ran last, a resumed one
// included.
func TestTheFleetRowNamesAResumedOperationAsTheLast(t *testing.T) {
	h := fleetHarness(t)
	h.withFleetTarget(t)
	h.setHookEnv()
	applyOnce(t, h)
	id, finished := resumedLast(t, h)

	result, err := ops.FleetPublish(context.Background(), h.Deps,
		ops.FleetPublishOptions{TargetOptions: ops.TargetOptions{Options: ops.Options{DryRun: true}}})
	require.NoError(t, err)
	report, ok := result.Data.(ops.FleetPublishReport)
	require.True(t, ok)
	require.NotNil(t, report.Row.LastOperation)
	assert.Equal(t, id, report.Row.LastOperation.ID, "the row named an operation that ran before the resume")
	assert.Equal(t, string(domain.StatusFailed), report.Row.LastOperation.Outcome)
	assert.True(t, finished.Equal(report.Row.LastOperation.At.Time))
}
