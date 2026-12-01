package ops

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// periodSupervisor answers SchedulePeriod from a map; nothing else is asked.
type periodSupervisor struct {
	ports.Supervisor
	periods map[string]time.Duration
}

func (s periodSupervisor) SchedulePeriod(_ context.Context, expr string) (time.Duration, error) {
	if expr == "refused" {
		return 0, errors.New("cannot parse")
	}
	return s.periods[expr], nil
}

// Each calendar timer is given its own schedule's period, so its delay fits
// that schedule; one the supervisor cannot measure is given none and keeps its
// maximum, and the operation goes on.
func TestEachCalendarTimerIsGivenItsSchedulesPeriod(t *testing.T) {
	d := &Deps{Supervisor: periodSupervisor{periods: map[string]time.Duration{
		"*:0/5": 5 * time.Minute, "*:0/10": 10 * time.Minute, "*:0/20": 20 * time.Minute,
	}}}
	inst := domain.Installation{Product: "demo"}
	inst.Policy.BackupSchedule, inst.Policy.FleetSchedule, inst.Policy.DoctorSchedule = "*:0/5", "*:0/10", "*:0/20"

	p := d.unitParams(context.Background(), inst)
	if p.BackupPeriod != 5*time.Minute || p.FleetPeriod != 10*time.Minute || p.DoctorPeriod != 20*time.Minute {
		t.Errorf("periods backup %s fleet %s doctor %s, want each its own schedule's", p.BackupPeriod, p.FleetPeriod, p.DoctorPeriod)
	}

	inst.Policy.FleetSchedule = "refused"
	if got := d.unitParams(context.Background(), inst).FleetPeriod; got != 0 {
		t.Errorf("a schedule the supervisor could not measure was given %s", got)
	}
}
