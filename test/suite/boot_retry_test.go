package suite

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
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

// windowsInstalled is an installation on Windows of the Mac's release, whose
// preflight refuses Windows, so only what comes before it is tested here.
func windowsInstalled(t *testing.T) *harness {
	t.Helper()
	h := darwinInstalled(t)
	h.Deps.Platform = "windows"
	return h
}

// Windows has no engine that starts at a login, so a start at boot asks none
// first, and a scheduled run stamps as it begins, whatever the engine says
// (RFC 0079 §5.9, row 15).
func TestOnWindowsNothingWaitsForAnEngine(t *testing.T) {
	h := windowsInstalled(t)
	h.Runtime.Fail["Status"] = errors.New("no engine")
	h.Deps.Sleep = func(context.Context, time.Duration) error { return context.Canceled }
	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{Startup: true})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "the engine does not answer yet")
	assert.NotContains(t, domain.AsError(err).Hint, "Docker Desktop")

	for _, s := range scheduledRuns {
		t.Run(s.job, func(t *testing.T) {
			h := windowsInstalled(t)
			withCatchUp(h)
			h.Runtime.Fail["Status"] = errors.New("no engine")
			err := s.run(context.Background(), h.Deps)
			if err != nil {
				assert.NotContains(t, domain.AsError(err).Hint, "Docker Desktop", err.Error())
			}
			assert.True(t, stamped(h, s.job), "a scheduled run on Windows waited for an engine")
		})
	}
}

// --timeout bounds the whole start at boot on Windows, the waits between its
// attempts included.
//
// In a synctest bubble the deadline passes only once every goroutine blocks,
// which is in the wait: an attempt slowed by the race detector cannot spend
// the budget before the wait begins (#852).
func TestAStartAtBootOnWindowsStopsTryingAtItsTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := windowsInstalled(t)
		waited := 0
		h.Deps.Sleep = func(ctx context.Context, _ time.Duration) error {
			waited++
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Second):
				return errors.New("the wait outlasted --timeout")
			}
		}
		_, err := ops.Apply(context.Background(), h.Deps, ops.Options{Startup: true, Timeout: 200 * time.Millisecond})
		require.Error(t, err)
		assert.Equal(t, domain.ExitInterrupted, domain.ExitCode(err), "%v", err)
		assert.Contains(t, err.Error(), "timed out waiting to try the start at boot again")
		assert.Equal(t, 1, waited)
	})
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

// Windows' doctor says a tree under --root, as the suite's is, gets no
// scheduled tasks, and what its tasks do without where it has them, as a
// Mac's does. (ops' own tests read the machine's tree.)
func TestWindowsDoctorReadsItsTasks(t *testing.T) {
	h := windowsInstalled(t)
	h.Deps.Supervisor = h.Supervisor
	h.Supervisor.Present = false

	units := doctorCheck(t, h, "system.units")
	assert.Equal(t, events.CheckOK, units.Status)
	assert.Equal(t, "a tree under --root gets no scheduled tasks: Task Scheduler runs every task as SYSTEM, "+
		"and only the machine's tree is protected for that", units.Message)

	h.Supervisor.Present = true
	all, err := h.Supervisor.Units(ports.UnitParams{Product: "demo"})
	require.NoError(t, err)
	require.NoError(t, h.Supervisor.InstallUnits(context.Background(), all, ports.EnableAll))
	units = doctorCheck(t, h, "system.units")
	assert.Equal(t, events.CheckOK, units.Status, units.Message)
	assert.Equal(t, "all jobs installed and enabled; "+macGuarantees, units.Message)
}
