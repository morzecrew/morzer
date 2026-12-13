package ui_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
)

func TestAnAgeIsTheOneUnitAGlanceNeeds(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Minute:                   "now",
		0:                              "now",
		4 * time.Second:                "4 s",
		12*time.Minute + time.Second:   "12 min",
		9*time.Hour + 59*time.Minute:   "9 h",
		47 * time.Hour:                 "47 h",
		3*24*time.Hour + 5*time.Hour:   "3 d",
		59*time.Second + time.Second/2: "59 s",
	} {
		assert.Equal(t, want, ui.Age(d), "%s", d)
	}
}

func TestUnknownHealthIsNeverDrawnAsHealthy(t *testing.T) {
	// T4: a pip says up only for a service that is running and healthy, or
	// declares no probe. Anything not yet known is not up.
	for _, c := range []struct {
		svc     ports.ServiceState
		stopped bool
		want    ui.Condition
	}{
		{ports.ServiceState{State: "running", Health: ports.HealthHealthy}, false, ui.ConditionUp},
		{ports.ServiceState{State: "running", Health: ports.HealthNone}, false, ui.ConditionUp},
		{ports.ServiceState{State: "running", Health: ports.HealthUnknown}, false, ui.ConditionUnknown},
		{ports.ServiceState{State: "running", Health: ports.HealthStarting}, false, ui.ConditionUnknown},
		{ports.ServiceState{State: "running"}, false, ui.ConditionUnknown},
		{ports.ServiceState{State: "created"}, false, ui.ConditionUnknown},
		{ports.ServiceState{State: "running", Health: ports.HealthUnhealthy}, false, ui.ConditionFailed},
		{ports.ServiceState{State: "restarting"}, false, ui.ConditionFailed},
		{ports.ServiceState{State: "exited", ExitCode: 137}, false, ui.ConditionFailed},
		{ports.ServiceState{State: "exited", ExitCode: 137}, true, ui.ConditionDown},
		{ports.ServiceState{State: "exited", OneOff: true}, false, ui.ConditionDown},
		{ports.ServiceState{State: "exited", ExitCode: 1, OneOff: true}, false, ui.ConditionFailed},
	} {
		assert.Equal(t, c.want, ui.ServiceCondition(c.svc, c.stopped), "%+v stopped=%t", c.svc, c.stopped)
	}
}

func TestAServiceStateNamesItsExitCodeAndHealth(t *testing.T) {
	assert.Equal(t, "exited (137)", ui.ServiceStateText(ports.ServiceState{State: "exited", ExitCode: 137}))
	assert.Equal(t, "running, starting", ui.ServiceStateText(ports.ServiceState{State: "running", Health: ports.HealthStarting}))
	assert.Equal(t, "running", ui.ServiceStateText(ports.ServiceState{State: "running", Health: ports.HealthNone}))
}
