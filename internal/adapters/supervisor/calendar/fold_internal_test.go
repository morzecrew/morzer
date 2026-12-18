package calendar

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// In the hour a clock change repeats, the latest time a schedule named is the
// latest instant, not the latest reading of the clock: at 02:15 the second
// time, 02:59 the first time came earlier.
func TestLatestTakesTheLatestInstantInARepeatedHour(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	times, err := Parse("*-*-* *:*:00", "launchd")
	require.NoError(t, err)
	now := time.Date(2026, time.October, 25, 1, 15, 30, 0, time.UTC).In(berlin)
	got := Latest(times, now)
	want := time.Date(2026, time.October, 25, 1, 15, 0, 0, time.UTC)
	assert.True(t, want.Equal(got), "want %s, got %s", want, got.UTC())
}
