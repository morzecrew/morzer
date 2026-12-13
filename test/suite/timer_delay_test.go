package suite

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/supervisor/systemd"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// A five-minute backup schedule gets a delay of a third of five minutes, fixed
// per machine, rather than fifteen minutes drawn afresh each run, which slipped
// runs past each other (.telltale/logs/timer-delay.md, step 0).
func TestAShortScheduleGetsADelayThatFitsIt(t *testing.T) {
	h, unitDir := followingMachine(t, "")
	runner := fakes.NewScripted()
	runner.OnOutput("calendar --iterations=20 -- *:0/5",
		"    Next elapse: Tue 2026-12-01 12:00:00 UTC\n   Iteration #2: Tue 2026-12-01 12:05:00 UTC\n")
	h.Deps.Supervisor = availableSupervisor{Supervisor: systemd.New(runner, systemd.WithUnitDir(unitDir))}

	_, err := ops.SetSettings(context.Background(), h.Deps, ops.SetSettingsOptions{
		Set: map[string]string{"backup.schedule": "*:0/5"},
	})
	require.NoError(t, err)

	body, err := os.ReadFile(filepath.Join(unitDir, "demo-backup.timer"))
	require.NoError(t, err)
	assert.Contains(t, string(body), "OnCalendar=*:0/5\nPersistent=true\nRandomizedDelaySec=100\nFixedRandomDelay=yes\n")
}

// doctor's unit check measures each schedule once. Building the unit
// parameters twice asked the supervisor for every period twice, and on systemd
// each ask is a systemd-analyze run.
func TestDoctorMeasuresEachScheduleOnce(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Deps.Supervisor = h.Supervisor
	units, err := h.Supervisor.Units(ports.UnitParams{Product: "demo"})
	require.NoError(t, err)
	require.NoError(t, h.Supervisor.InstallUnits(context.Background(), units, ports.EnableAll))
	h.Supervisor.PeriodAsks = 0

	doctorCheck(t, h, "system.units")
	assert.Equal(t, 3, h.Supervisor.PeriodAsks, "the backup, fleet and doctor schedules, once each")
}
