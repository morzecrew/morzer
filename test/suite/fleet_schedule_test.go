package suite

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/supervisor/systemd"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// publishingMachine is followingMachine with a target to publish to, which is
// what gives a machine its fleet timer.
func publishingMachine(t *testing.T) (*harness, string) {
	t.Helper()
	ctx := context.Background()
	h, unitDir := followingMachine(t, "")
	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "file://" + t.TempDir()}}
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
	return h, unitDir
}

func fleetTimer(t *testing.T, unitDir string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(unitDir, "demo-fleet.timer"))
	require.NoError(t, err)
	return string(body)
}

// `fleet.schedule` is when the fleet row is published, and its facts refreshed
// with it, as `doctor.schedule` is for the doctor: validated at the door,
// written to the timer, and back to the hourly default when unset (#470).
func TestTheFleetScheduleCanBeSetAndUnset(t *testing.T) {
	h, unitDir := publishingMachine(t)
	ctx := context.Background()

	_, err := ops.SetSettings(ctx, h.Deps, ops.SetSettingsOptions{
		Set: map[string]string{"fleet.schedule": "  *:0/15 "},
	})
	require.NoError(t, err)
	timer := fleetTimer(t, unitDir)
	assert.Contains(t, timer, "OnCalendar=*:0/15\n", "the schedule did not reach the timer")
	assert.NotContains(t, timer, systemd.DefaultFleetSchedule)

	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, "*:0/15", inst.Policy.FleetSchedule, "the schedule was not stored, or kept its padding")

	_, err = ops.SetSettings(ctx, h.Deps, ops.SetSettingsOptions{
		Set: map[string]string{"fleet.schedule": "daily\nUnit=attacker.service"},
	})
	require.Error(t, err, "a schedule with a second line in it was stored")
	inst, err = h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, "*:0/15", inst.Policy.FleetSchedule, "a refused schedule replaced the stored one")

	_, err = ops.SetSettings(ctx, h.Deps, ops.SetSettingsOptions{Unset: []string{"fleet.schedule"}})
	require.NoError(t, err)
	assert.Contains(t, fleetTimer(t, unitDir), "OnCalendar="+systemd.DefaultFleetSchedule+"\n",
		"unset left something other than the hourly default")
}
