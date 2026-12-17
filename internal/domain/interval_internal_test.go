package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Task Scheduler repeats a task at most every 31 days: each interval a timer
// ticks on, and each a document may go up to, is held to that (p4#30).
func TestAnIntervalPastThirtyOneDaysIsTooLongForATask(t *testing.T) {
	var i Installation
	i.Policy.FleetInterval, i.Policy.FleetIntervalMax = "745h", "745h"
	i.Sync.Interval, i.Sync.IntervalMax = "745h", "745h"
	assert.Equal(t, []string{"policy.fleet_interval", "policy.fleet_interval_max", "sync.interval", "sync.interval_max"},
		tooLongForATask(i))

	i.Policy.FleetInterval, i.Policy.FleetIntervalMax = "744h", "744h"
	i.Sync.Interval, i.Sync.IntervalMax = "744h", ""
	assert.Empty(t, tooLongForATask(i))
}
