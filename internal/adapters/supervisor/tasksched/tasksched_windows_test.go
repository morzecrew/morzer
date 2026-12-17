//go:build tasksched

// These register real tasks that run as SYSTEM, so they run only when asked
// for, with -tags tasksched, as launchd's run with -tags launchd, and only
// from an elevated shell.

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
	s, p, system, _ := realSupervisorAt(t)
	return s, p, system
}

func realSupervisorAt(t *testing.T) (*tasksched.Supervisor, ports.UnitParams, string, domain.Paths) {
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
	return s, p, system, paths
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
		// Listed by Task Scheduler as well as stored. A task whose trigger
		// falls within the test, metrics' every minute, may have run the
		// fixture's morzer.exe, which does not exist, so it may read exited.
		assert.NotEqual(t, "unloaded", st.Sub, u.Name)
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

// A task that runs reads as running, state 4, and one stopped then reads as
// waiting, not failed (decision 25).
func TestWindowsReadsARunningTaskAndAStoppedOne(t *testing.T) {
	ctx := context.Background()
	s, p, system := realSupervisor(t)
	backup := tasksched.TaskName(p.Product, "backup")
	// A task of this installation's name that runs a while.
	_, err := exec.New().Run(ctx, exec.Command{CaptureOutput: true, Argv: []string{
		filepath.Join(system, "schtasks.exe"), "/Create", "/TN", backup, "/RU", "SYSTEM", "/SC", "ONCE", "/ST", "23:59", "/F",
		"/TR", filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe") + " -NoProfile -Command Start-Sleep 60",
	}})
	require.NoError(t, err)
	require.NoError(t, s.Start(ctx, backup))

	var st ports.UnitState
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
		if st, err = s.Status(ctx, backup); err == nil && st.Sub == "running" {
			break
		}
	}
	require.NoError(t, err)
	require.Equal(t, "running", st.Sub, "%+v", st)

	require.NoError(t, s.Stop(ctx, backup))
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
		if st, err = s.Status(ctx, backup); err == nil && st.Sub != "running" {
			break
		}
	}
	require.NoError(t, err)
	assert.Equal(t, "waiting", st.Sub, "%+v", st)
	assert.Equal(t, "inactive", st.Active, "a stopped run read as failed: %+v", st)
}

// The catch-up starts a missed schedule through the real Task Scheduler and
// sees it run and end. The task here exits before it reaches the engine, so
// its stamp stays, which the catch-up reports as still due.
func TestWindowsCatchUpRunsAMissedSchedule(t *testing.T) {
	ctx := context.Background()
	s, p, _, paths := realSupervisorAt(t)
	p.UpdateTimer, p.FleetTimer, p.SyncTimer, p.DoctorTimer, p.MetricsDir, p.RotateLogs = false, false, false, false, "", false
	us, err := s.Units(p)
	require.NoError(t, err)
	require.NoError(t, s.InstallUnits(ctx, us, ports.EnableNew))
	stamp := paths.StampFile(domain.StampBackup)
	require.NoError(t, os.MkdirAll(filepath.Dir(stamp), 0o700))
	require.NoError(t, os.WriteFile(stamp, nil, 0o600))
	long := time.Now().Add(-90 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(stamp, long, long))

	ran, err := s.CatchUp(ctx, p)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "still due")
	assert.Empty(t, ran)
	st, err := s.Status(ctx, tasksched.TaskName(p.Product, "backup"))
	require.NoError(t, err)
	assert.Equal(t, "failed", st.Active, "the backup task did not run: %+v", st)
}

// A folder Task Scheduler does not have holds no task, and is not an error;
// any other failure to read it is one (decision 25).
func TestWindowsReadsAFolderItDoesNotHaveAsEmpty(t *testing.T) {
	s, _, _ := realSupervisor(t)
	n, err := tasksched.StateCount(context.Background(), s, "no-such-installation")
	require.NoError(t, err)
	assert.Zero(t, n)
}
