package suite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// Task Scheduler starts no task again after a failed exit, so on Windows the
// start at boot tries again itself, every 30 seconds, and keeps a Mac's record
// of an exit 12 (RFC 0079 p4#3).

// windowsInstalled is an installation on Windows: the Mac's release, whose
// engine starts at a login as Docker Desktop does on Windows. Its preflight
// refuses Windows, so only what comes before it is tested here.
func windowsInstalled(t *testing.T) *harness {
	t.Helper()
	h := darwinInstalled(t)
	h.Deps.Platform = "windows"
	return h
}

// The wait ends with the run: a stop or a shutdown while it waits ends the
// start at boot with the attempt's error.
func TestAStartAtBootOnWindowsStopsTryingWhenInterrupted(t *testing.T) {
	h := windowsInstalled(t)
	h.Runtime.Fail["Status"] = errors.New("no engine")
	waited := 0
	h.Deps.Sleep = func(context.Context, time.Duration) error {
		waited++
		return context.Canceled
	}
	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{Startup: true})
	assert.Equal(t, domain.ExitRuntime, domain.ExitCode(err), "%v", err)
	assert.Contains(t, domain.AsError(err).Hint, "this tries again in 30 seconds")
	assert.Equal(t, 1, waited)
}

// A start at boot held by an exit 12 on Windows exits 0 and names the
// administrator's apply that releases it, as a Mac's does. (The suite's release
// runs hooks, which no release made for Windows may yet, so the hold is made
// on a Mac's terms; ops' own tests record it on Windows.)
func TestAStartAtBootHeldOnWindowsNamesTheAdministratorsApply(t *testing.T) {
	ctx := context.Background()
	h := darwinInstalled(t)
	h.Deps.Supervisor = h.Supervisor
	exitTwelve(t, h)
	h.Deps.Platform = "windows"
	h.Deps.Sleep = func(context.Context, time.Duration) error {
		t.Error("a held start at boot was tried again")
		return nil
	}

	res, err := ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	require.NoError(t, err)
	assert.Contains(t, res.Summary, "held since it ended needing a human (exit 12 at ")
	assert.Contains(t, res.Summary, "`morzer apply` as administrator releases it")
	units := doctorCheck(t, h, "system.units")
	assert.Equal(t, events.CheckWarn, units.Status)
	assert.Contains(t, units.Message, "`morzer apply` as administrator releases it")
}

// Windows' doctor reads its tasks as an administrator, and says what its tasks
// do without, as a Mac's does.
func TestWindowsDoctorReadsItsTasksAsAdministrator(t *testing.T) {
	h := windowsInstalled(t)
	h.Deps.Supervisor = h.Supervisor
	h.Supervisor.Present = false

	units := doctorCheck(t, h, "system.units")
	assert.Equal(t, events.CheckWarn, units.Status)
	assert.Equal(t, "scheduled tasks that run as SYSTEM can be read only by an administrator; "+macGuarantees, units.Message)
	assert.Equal(t, "run `morzer doctor` as administrator", units.Remedy)

	h.Supervisor.Present = true
	all, err := h.Supervisor.Units(ports.UnitParams{Product: "demo"})
	require.NoError(t, err)
	require.NoError(t, h.Supervisor.InstallUnits(context.Background(), all, ports.EnableAll))
	units = doctorCheck(t, h, "system.units")
	assert.Equal(t, events.CheckOK, units.Status, units.Message)
	assert.Equal(t, "all jobs installed and enabled; "+macGuarantees, units.Message)
}
