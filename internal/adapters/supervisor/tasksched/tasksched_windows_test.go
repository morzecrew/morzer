package tasksched_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/morzecrew/morzer/internal/adapters/supervisor/tasksched"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// The real Task Scheduler, through the real schtasks and Windows PowerShell:
// what it stores of a registered task, which doctor compares, an operator's
// disable kept across a new registration, a failed run's result, and a removal
// that leaves no task or folder (RFC 0079 §6). GitHub's Windows runners run as
// an administrator; each test uses an installation of its own name.
func realSupervisor(t *testing.T) (*tasksched.Supervisor, ports.UnitParams, string) {
	t.Helper()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("registering a task that runs as SYSTEM needs an elevated token")
	}
	system, err := windows.GetSystemDirectory()
	require.NoError(t, err)
	product := fmt.Sprintf("mzt%d", time.Now().UnixNano()%1_000_000_000)
	paths := domain.PathsUnder(t.TempDir(), product)
	s := tasksched.New(exec.New(), paths, system, tasksched.WithElevated(func() bool { return true }))
	t.Cleanup(func() { _ = s.RemoveUnits(context.Background(), s.ManagedUnitNames(product)) })

	// whoami.exe refuses the arguments a task passes the manager: a run
	// that ends, and fails, without a manager installed.
	p := ports.UnitParams{
		Product: product, ManagerPath: filepath.Join(system, "whoami.exe"),
		ConfigPath:  filepath.Join(paths.EtcDir, "installation.yaml"),
		UpdateTimer: true, FleetTimer: true, FleetInterval: 15 * time.Minute, DoctorTimer: true,
		SyncTimer: true, MetricsDir: filepath.Join(t.TempDir(), "metrics"), RotateLogs: true,
		UpdateSchedule: "Sat,Sun *-*-* 04:00:00", BackupSchedule: "*-*-01 03:00", DoctorSchedule: "*:15",
		FleetSchedule: "Mon *-06-* 05:00",
	}
	require.True(t, s.Available(context.Background()))
	return s, p, system
}

// Task Scheduler stores each task with fields of its own, and what this
// adapter reads back of it is what it rendered (p4#6).
func TestWindowsStoresEachTaskAsRendered(t *testing.T) {
	ctx := context.Background()
	s, p, _ := realSupervisor(t)
	us, err := s.Units(p)
	require.NoError(t, err)
	require.NoError(t, s.InstallUnits(ctx, us, ports.EnableNew))

	installed, err := s.InstalledUnits(ctx, p.Product)
	require.NoError(t, err)
	assert.Len(t, installed, len(us))
	for _, u := range us {
		data, ok, err := s.InstalledUnit(u.Name)
		require.NoError(t, err)
		require.True(t, ok, u.Name)
		assert.Equal(t, string(u.Contents), string(data), u.Name)
		st, err := s.Status(ctx, u.Name)
		require.NoError(t, err)
		assert.True(t, st.Enabled, u.Name)
		assert.Equal(t, "waiting", st.Sub, u.Name)
	}
}

// A task an operator disabled stays off when its schedule changes (p4#5).
func TestWindowsKeepsAnOperatorsDisable(t *testing.T) {
	ctx := context.Background()
	s, p, _ := realSupervisor(t)
	us, err := s.Units(p)
	require.NoError(t, err)
	require.NoError(t, s.InstallUnits(ctx, us, ports.EnableNew))
	backup := tasksched.TaskName(p.Product, "backup")
	require.NoError(t, s.Disable(ctx, backup))

	p.BackupSchedule = "*-*-02 03:00"
	us, err = s.Units(p)
	require.NoError(t, err)
	require.NoError(t, s.InstallUnits(ctx, us, ports.EnableNew))
	st, err := s.Status(ctx, backup)
	require.NoError(t, err)
	assert.False(t, st.Enabled)
	data, _, err := s.InstalledUnit(backup)
	require.NoError(t, err)
	assert.Contains(t, string(data), "<Day>2</Day>")
}

// A run that exits non-zero reads as failed with its exit code, as a number.
func TestWindowsReadsAFailedRun(t *testing.T) {
	ctx := context.Background()
	s, p, _ := realSupervisor(t)
	us, err := s.Units(p)
	require.NoError(t, err)
	require.NoError(t, s.InstallUnits(ctx, us, ports.EnableNew))
	backup := tasksched.TaskName(p.Product, "backup")
	require.NoError(t, s.Start(ctx, backup))

	var st ports.UnitState
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(time.Second) {
		st, err = s.Status(ctx, backup)
		require.NoError(t, err)
		if st.Active == "failed" {
			break
		}
	}
	assert.Equal(t, "failed", st.Active, "%+v", st)
	assert.NotZero(t, st.ExitCode)
}

// Removing every task leaves no task and no folder behind (p4#7).
func TestWindowsRemovesTasksAndFolders(t *testing.T) {
	ctx := context.Background()
	s, p, system := realSupervisor(t)
	us, err := s.Units(p)
	require.NoError(t, err)
	require.NoError(t, s.InstallUnits(ctx, us, ports.EnableNew))
	require.NoError(t, s.RemoveUnits(ctx, s.ManagedUnitNames(p.Product)))

	installed, err := s.InstalledUnits(ctx, p.Product)
	require.NoError(t, err)
	assert.Empty(t, installed)
	_, err = os.Stat(filepath.Join(system, "Tasks", "Morzer", p.Product))
	assert.True(t, os.IsNotExist(err), "the installation's folder is gone: %v", err)
}
