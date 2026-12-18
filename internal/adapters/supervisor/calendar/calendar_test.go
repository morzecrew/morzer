package calendar

import (
	"testing"
	"time"
	_ "time/tzdata" // the clock change below, wherever the tests run

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every form launchd and Task Scheduler run at exactly the times systemd would,
// and what each becomes (RFC 0055 §5.6).
func TestACalendarRunAtFixedFieldsTranslates(t *testing.T) {
	for expr, want := range map[string][]Interval{
		"*-*-* 02:30:00":      {{Hour: 2, Minute: 30}},
		"*-*-* 02:30":         {{Hour: 2, Minute: 30}},
		"02:30":               {{Hour: 2, Minute: 30}},
		"*-*-* *:00:00":       {{Minute: 0}},
		"*:15":                {{Minute: 15}},
		"*:*:00":              {{}},
		"Sun *-*-* 04:00:00":  {{Weekday: 0, Hour: 4, Minute: 0}},
		"sunday 04:00":        {{Weekday: 0, Hour: 4, Minute: 0}},
		"Mon,Wed *-*-* 09:00": {{Weekday: 1, Hour: 9, Minute: 0}, {Weekday: 3, Hour: 9, Minute: 0}},
		"Mon..Wed 09:00": {
			{Weekday: 1, Hour: 9, Minute: 0}, {Weekday: 2, Hour: 9, Minute: 0},
			{Weekday: 3, Hour: 9, Minute: 0},
		},
		"*-*-01 03:00":  {{Day: 1, Hour: 3, Minute: 0}},
		"*-06-* 03:00":  {{Month: 6, Hour: 3, Minute: 0}},
		"*-12-25 07:05": {{Month: 12, Day: 25, Hour: 7, Minute: 5}},
		"daily":         {{Hour: 0, Minute: 0}},
		"hourly":        {{Minute: 0}},
		"weekly":        {{Weekday: 1, Hour: 0, Minute: 0}},
		"monthly":       {{Day: 1, Hour: 0, Minute: 0}},
		"yearly":        {{Month: 1, Day: 1, Hour: 0, Minute: 0}},
		"minutely":      {{}},
		"quarterly": {
			{Month: 1, Day: 1, Hour: 0, Minute: 0}, {Month: 4, Day: 1, Hour: 0, Minute: 0},
			{Month: 7, Day: 1, Hour: 0, Minute: 0}, {Month: 10, Day: 1, Hour: 0, Minute: 0},
		},
		"semiannually":   {{Month: 1, Day: 1, Hour: 0, Minute: 0}, {Month: 7, Day: 1, Hour: 0, Minute: 0}},
		"Mon,Mon 01:00":  {{Weekday: 1, Hour: 1, Minute: 0}},
		"Fri,Mon 01:00":  {{Weekday: 1, Hour: 1, Minute: 0}, {Weekday: 5, Hour: 1, Minute: 0}},
		"*-*-* 23:59:00": {{Hour: 23, Minute: 59}},
	} {
		t.Run(expr, func(t *testing.T) {
			got, err := Parse(expr, "launchd")
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

// The catch-up compares a job's stamp with the last time its schedule passed,
// in the machine's own time (RFC 0055 §5.6).
func TestTheLatestTimeAScheduleRanIsTheLastOneAtOrBeforeNow(t *testing.T) {
	now := time.Date(2026, time.November, 18, 10, 0, 0, 0, time.UTC) // a Wednesday
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, time.UTC) }
	for expr, want := range map[string]time.Time{
		"*-*-* 02:30":         at(2026, time.November, 18, 2, 30),
		"*-*-* 11:00":         at(2026, time.November, 17, 11, 0),
		"*-*-* 10:00":         now,
		"*:15":                at(2026, time.November, 18, 9, 15),
		"minutely":            now,
		"Sat,Sun *-*-* 04:00": at(2026, time.November, 15, 4, 0),
		"Wed 10:01":           at(2026, time.November, 11, 10, 1),
		"*-*-31 03:00":        at(2026, time.October, 31, 3, 0),
		"*-11-* 23:59":        at(2026, time.November, 17, 23, 59),
		"*-12-25 07:00":       at(2025, time.December, 25, 7, 0),
		"quarterly":           at(2026, time.October, 1, 0, 0),
		"*-02-29 00:00":       at(2024, time.February, 29, 0, 0),
	} {
		t.Run(expr, func(t *testing.T) {
			times, err := Parse(expr, "launchd")
			require.NoError(t, err)
			got := Latest(times, now)
			assert.True(t, want.Equal(got), "want %s, got %s", want, got)
		})
	}
}

// 2100 is not a leap year, so a leap day's schedule can last have run eight
// years before.
func TestTheLatestLeapDayCanBeEightYearsBack(t *testing.T) {
	times, err := Parse("*-02-29 00:00", "launchd")
	require.NoError(t, err)
	got := Latest(times, time.Date(2101, time.March, 1, 0, 0, 0, 0, time.UTC))
	assert.True(t, time.Date(2096, time.February, 29, 0, 0, 0, 0, time.UTC).Equal(got), "got %s", got)
}

// A time the clocks skipped did not happen that day, and a schedule runs in the
// machine's own time zone.
func TestTheLatestTimeKeepsToTheMachinesClock(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	times, err := Parse("*-*-* 02:30", "launchd")
	require.NoError(t, err)

	// Clocks went from 02:00 to 03:00 on 29 March 2026.
	got := Latest(times, time.Date(2026, time.March, 29, 12, 0, 0, 0, berlin))
	assert.True(t, time.Date(2026, time.March, 28, 2, 30, 0, 0, berlin).Equal(got), "got %s", got)

	got = Latest(times, time.Date(2026, time.November, 18, 2, 0, 0, 0, berlin))
	assert.True(t, time.Date(2026, time.November, 17, 2, 30, 0, 0, berlin).Equal(got), "got %s", got)
	assert.True(t, time.Date(2026, time.November, 17, 1, 30, 0, 0, time.UTC).Equal(got), "got %s", got)

	// Clocks went from 03:00 back to 02:00 on 25 October 2026, so 02:30 came
	// at 00:30 and again at 01:30 UTC: the latest is whichever has passed.
	for _, tc := range []struct {
		name      string
		now, want time.Time
	}{
		{"the first passed", time.Date(2026, time.October, 25, 0, 45, 0, 0, time.UTC),
			time.Date(2026, time.October, 25, 0, 30, 0, 0, time.UTC)},
		{"the second passed", time.Date(2026, time.October, 25, 1, 45, 0, 0, time.UTC),
			time.Date(2026, time.October, 25, 1, 30, 0, 0, time.UTC)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Latest(times, tc.now.In(berlin))
			assert.True(t, tc.want.Equal(got), "want %s, got %s", tc.want, got)
		})
	}
}

// What a supervisor running fixed fields cannot run as written is refused
// naming it, where the reason is its own.
func TestACalendarRefusalNamesTheSupervisor(t *testing.T) {
	for expr, why := range map[string]string{
		"2026-*-* 02:30":   "Task Scheduler has no year",
		"*-*-* 02:30:15":   "Task Scheduler starts a job at a minute, so the seconds must be 00",
		"Mon *-*-01 04:00": "Task Scheduler cannot run a weekday only when it is also a given day of the month",
	} {
		t.Run(expr, func(t *testing.T) {
			_, err := Parse(expr, "Task Scheduler")
			require.Error(t, err)
			assert.Contains(t, err.Error(), why)
		})
	}
}
