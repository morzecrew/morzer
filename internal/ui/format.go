package ui

import (
	"fmt"
	"time"

	"github.com/morzecrew/morzer/internal/ports"
)

// The formatting the CLI's views and the console both need, kept once so the
// two renderings of one report say the same thing (RFC 0083 decision 5).

// Elapsed renders an elapsed time the way somebody watching reads one: `840ms`,
// `4.2s`, `3m07s`, `1h12m`.
func Elapsed(d time.Duration) string {
	switch {
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// Age renders how long ago something happened, to the one unit a glance needs:
// `4 s`, `12 min`, `9 h`, `3 d`. A time in the future, from a clock that moved,
// is `now` rather than a negative age.
func Age(d time.Duration) string {
	switch {
	case d < time.Second:
		return "now"
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	default:
		return fmt.Sprintf("%d d", int(d.Hours()/24))
	}
}

// ServiceStateText is a service's state in Compose's own words, with the exit
// code beside "exited", because "exited (137)" is the thing worth reading and
// the word alone cannot tell a finished job from a killed service, and its
// health when it declares one.
func ServiceStateText(svc ports.ServiceState) string {
	state := svc.State
	if state == "exited" {
		state = fmt.Sprintf("exited (%d)", svc.ExitCode)
	}
	if svc.Health != ports.HealthNone && svc.Health != "" {
		state += ", " + string(svc.Health)
	}
	return state
}

// Condition is what one service's pip says.
type Condition int

const (
	// ConditionUnknown is a service whose health is not known yet: starting,
	// or not reported. Never drawn as healthy.
	ConditionUnknown Condition = iota
	// ConditionUp is running, and healthy or declaring no probe.
	ConditionUp
	// ConditionFailed is unhealthy, or down when it should be up.
	ConditionFailed
	// ConditionDown is not running, on purpose: the product is stopped, or
	// the service is a one-off run that has finished.
	ConditionDown
)

// ServiceCondition is the pip for one service. stopped says the product is
// stopped on purpose, so a service down is not a failure.
func ServiceCondition(svc ports.ServiceState, stopped bool) Condition {
	switch {
	case svc.State == "running" && svc.Health == ports.HealthUnhealthy:
		return ConditionFailed
	case svc.State == "running" && (svc.Health == ports.HealthHealthy || svc.Health == ports.HealthNone):
		return ConditionUp
	case svc.State == "running":
		return ConditionUnknown
	case stopped || (svc.OneOff && svc.State == "exited" && svc.ExitCode == 0):
		return ConditionDown
	case svc.State == "created":
		return ConditionUnknown
	default:
		return ConditionFailed
	}
}
