package suite

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// The journal keeps the newest finished facts runs retention.operations
// allows, trimmed as an operation lets the deployment lock go, and every
// operation that is not one (#719).
func TestTheJournalKeepsOnlyTheNewestFactsRuns(t *testing.T) {
	f := newFactsRig(t)
	f.h.Deps.Now = steppingClock()
	require.NoError(t, setSettings(t, f.h, map[string]string{"retention.operations": "2"}))
	_, appliedBefore := journalCounts(t, f.h)

	for range 4 {
		_, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
		require.NoError(t, err)
	}

	facts, applies := journalCounts(t, f.h)
	assert.Equal(t, 2, facts, "facts runs kept")
	assert.Equal(t, appliedBefore+4, applies, "applies kept")
	recs, err := f.h.Deps.State.Operations(context.Background(), ports.Filter{Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, "true", recs[0].Flags["facts"], "the newest facts run is kept")
}

// journalCounts is how many facts runs and applies the journal holds.
func journalCounts(t *testing.T, h *harness) (facts, applies int) {
	t.Helper()
	recs, err := h.Deps.State.Operations(context.Background(), ports.Filter{})
	require.NoError(t, err)
	for _, rec := range recs {
		switch {
		case rec.Flags["facts"] == "true":
			facts++
		case rec.Type == domain.OpTypeApply:
			applies++
		}
	}
	return facts, applies
}
