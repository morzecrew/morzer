package ops

import (
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/infra/coldlog"
)

// The cap removes only months more than that many before the current one,
// however large it is: a count too large to subtract from a date keeps every
// month and removes none (#746).
func TestTheArchiveCapRemovesOnlyMonthsPastIt(t *testing.T) {
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		months int
		kept   []time.Month
	}{
		{1, []time.Month{time.November, time.December}},
		{2, []time.Month{time.October, time.November, time.December}},
		{120, []time.Month{time.October, time.November, time.December}},
		{1_000_000_000_000_000, []time.Month{time.October, time.November, time.December}},
		{math.MaxInt, []time.Month{time.October, time.November, time.December}},
	} {
		t.Run(fmt.Sprint(tc.months), func(t *testing.T) {
			base := filepath.Join(t.TempDir(), "operations")
			for _, m := range []time.Month{time.October, time.November, time.December} {
				entry, err := coldlog.NewEntry()
				require.NoError(t, err)
				require.NoError(t, entry.Add([]byte(`{"id":"op_a"}`)))
				require.NoError(t, entry.Commit(coldlog.Name(base, time.Date(2026, m, 1, 0, 0, 0, 0, time.UTC)), 0o640))
			}

			require.NoError(t, pruneArchive(base, now, tc.months))

			segments, err := coldlog.Segments(base)
			require.NoError(t, err)
			var kept []time.Month
			for _, p := range segments {
				m, _ := coldlog.Month(p)
				kept = append(kept, m.Month())
			}
			assert.Equal(t, tc.kept, kept)
		})
	}
}
