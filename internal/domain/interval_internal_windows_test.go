package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// On Windows an interval too long for a task is refused where it is set.
func TestWindowsRefusesAnIntervalTaskSchedulerCannotRepeat(t *testing.T) {
	var i Installation
	i.Policy.FleetInterval = "745h"
	err := i.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "policy.fleet_interval: is longer than 31 days")
}
