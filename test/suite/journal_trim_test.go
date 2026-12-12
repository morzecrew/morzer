package suite

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/coldlog"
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

// The facts runs a trim drops stay in the history, archived (#720): `history
// --limit 0` lists them, and `history <id>` shows one whole.
func TestTheFactsRunsATrimDropsAreArchived(t *testing.T) {
	ctx := context.Background()
	f := newFactsRig(t)
	f.h.Deps.Now = steppingClock()
	require.NoError(t, setSettings(t, f.h, map[string]string{"retention.operations": "1"}))
	for range 4 {
		_, err := ops.Apply(ctx, f.h.Deps, ops.Options{})
		require.NoError(t, err)
	}
	hot, err := f.h.Deps.State.Operations(ctx, ports.Filter{})
	require.NoError(t, err)
	inHot := map[string]bool{}
	for _, rec := range hot {
		inHot[rec.ID] = true
	}

	all, err := ops.ListHistory(ctx, f.h.Deps, 0)
	require.NoError(t, err)
	assert.Equal(t, all.Total, len(all.Operations))
	var archived []domain.OperationRecord
	facts := 0
	for _, rec := range all.Operations {
		if rec.Flags["facts"] == "true" {
			facts++
		}
		if !inHot[rec.ID] {
			archived = append(archived, rec)
		}
	}
	require.GreaterOrEqual(t, facts, 4)
	require.Len(t, archived, facts-1, "every facts run but the newest is archived")
	for _, rec := range archived {
		assert.Equal(t, "true", rec.Flags["facts"])
		assert.Empty(t, rec.Steps, "a listing gives an archived operation without its steps")
		whole, err := ops.ShowOperation(ctx, f.h.Deps, rec.ID)
		require.NoError(t, err)
		assert.NotEmpty(t, whole.Steps, "one operation is given whole")
	}

	cut, err := ops.ListHistory(ctx, f.h.Deps, 2)
	require.NoError(t, err)
	assert.Equal(t, len(hot), cut.Total, "a listing cut at a limit reads the journal alone")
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

// An operation refused before it runs still trims the journal as it lets the
// lock go.
func TestARefusedOperationStillTrimsTheJournal(t *testing.T) {
	ctx := context.Background()
	h := newHarnessAt(t, "demo", userLayout)
	h.install()
	h.setHookEnv()
	require.NoError(t, setSettings(t, h, map[string]string{"retention.operations": "1"}))
	for _, id := range []string{"op_facts_1", "op_facts_2", "op_facts_3"} {
		require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
			ID: id, Type: domain.OpTypeTask, Status: domain.StatusSucceeded, StartedAt: domain.NewTime(time.Now()),
			Flags: map[string]string{"facts": "true"},
		}))
	}

	h.Runtime.Fail["ProbeEngineScope"] = domain.Preflight(nil, "the Docker daemon is the system's")
	_, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.ErrorIs(t, err, domain.ErrPreflight)

	facts, _ := journalCounts(t, h)
	assert.Equal(t, 1, facts)
}

// retention.operations_archive removes the archive's months more than that
// many before the current one, as an operation lets the lock go, and touches
// no removed installation's archive beside it (#720). Unset keeps them all;
// zero is refused.
func TestTheArchiveKeepsTheMonthsRetentionAllows(t *testing.T) {
	ctx := context.Background()
	h := newHarnessAt(t, "demo", userLayout)
	h.install()
	h.setHookEnv()
	h.Deps.Now = func() time.Time { return time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC) }
	month := func(m time.Month) time.Time { return time.Date(2026, m, 1, 0, 0, 0, 0, time.UTC) }
	removed := coldlog.Name(h.Paths.RemovedJournalArchive("op_earlier"), month(time.August))
	for _, path := range []string{
		coldlog.Name(h.Paths.JournalArchive(), month(time.August)),
		coldlog.Name(h.Paths.JournalArchive(), month(time.September)),
		coldlog.Name(h.Paths.JournalArchive(), month(time.October)),
		coldlog.Name(h.Paths.JournalArchive(), month(time.December)),
		removed,
	} {
		entry, err := coldlog.NewEntry()
		require.NoError(t, err)
		require.NoError(t, entry.Add([]byte(`{"schema_version":1,"id":"op_archived"}`)))
		require.NoError(t, entry.Commit(path, 0o640))
	}
	refused := func() {
		t.Helper()
		h.Runtime.Fail["ProbeEngineScope"] = domain.Preflight(nil, "the Docker daemon is the system's")
		_, err := ops.Apply(ctx, h.Deps, ops.Options{})
		require.ErrorIs(t, err, domain.ErrPreflight)
		delete(h.Runtime.Fail, "ProbeEngineScope")
	}
	segments := func() []time.Month {
		t.Helper()
		paths, err := coldlog.Segments(h.Paths.JournalArchive())
		require.NoError(t, err)
		var months []time.Month
		for _, p := range paths {
			m, _ := coldlog.Month(p)
			months = append(months, m.Month())
		}
		return months
	}

	refused()
	assert.Len(t, segments(), 4, "unset keeps the whole archive")

	for _, bad := range []string{"0", "-1", "a year"} {
		_, err := setSetting(t, h, false, map[string]string{"retention.operations_archive": bad})
		require.Error(t, err, bad)
	}
	require.NoError(t, setSettings(t, h, map[string]string{"retention.operations_archive": "2"}))
	assert.Equal(t, 2, installation(t, h).Policy.RetainOperationsArchive)
	refused()
	assert.Equal(t, []time.Month{time.October, time.December}, segments())
	assert.FileExists(t, removed)

	_, err := ops.SetSettings(ctx, h.Deps, ops.SetSettingsOptions{Unset: []string{"retention.operations_archive"}})
	require.NoError(t, err)
	assert.Zero(t, installation(t, h).Policy.RetainOperationsArchive)
}
