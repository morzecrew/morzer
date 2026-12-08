package launchd

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/ports"
)

func (h *host) job(service string) *fakeJob { return h.f.jobs[Label("demo", service)] }

// Status reads each installed service from print, in start order, telling a
// stopped service from a running, a crash-looping and a failed one.
func TestStatusReadsEachJob(t *testing.T) {
	h := newHost(t)
	h.up(t)
	states, err := h.r.Status(ctx, h.cfg)
	require.NoError(t, err)
	require.Len(t, states, 2)
	assert.Equal(t, ports.ServiceState{
		Name: "killswitch", Container: "killswitch", State: "running", Health: ports.HealthNone,
		Status: "running, pid " + strconv.Itoa(h.job("killswitch").pid),
	}, states[0])
	assert.Equal(t, "app", states[1].Name)
	assert.Equal(t, ports.HealthUnknown, states[1].Health, "a declared check is not run")
	assert.True(t, states[1].Running())

	at := func(i int) ports.ServiceState {
		t.Helper()
		states, err := h.r.Status(ctx, h.cfg)
		require.NoError(t, err)
		return states[i]
	}
	ks := h.job("killswitch")
	ks.running, ks.state, ks.lastExit = false, "spawn scheduled", "1"
	assert.Equal(t, ports.StateRestarting, at(0).State)
	assert.Equal(t, 1, at(0).ExitCode)

	ks.state, ks.jobState, ks.lastExit = "", "spawn failed", "78: EX_CONFIG"
	assert.Equal(t, "could not start, last exit code = 78: EX_CONFIG", at(0).Status)
	assert.Equal(t, 78, at(0).ExitCode)

	ks.jobState, ks.lastExit = "exited", ""
	assert.Equal(t, ports.StateCreated, at(0).State)

	require.NoError(t, h.r.Stop(ctx, h.cfg, []string{"app"}, 0))
	assert.Equal(t, ports.ServiceState{Name: "app", Container: "app", State: "exited", Health: ports.HealthUnknown,
		Status: "stopped"}, at(1))
	require.NoError(t, h.r.Start(ctx, h.cfg, []string{"app"}))
	delete(h.f.jobs, Label("demo", "app"))
	assert.Equal(t, "not loaded", at(1).Status, "a plist launchd does not hold is not an absent service")
}

func TestExitStatusReadsACodeOrASignal(t *testing.T) {
	for _, tc := range []struct {
		props map[string]string
		code  int
		ok    bool
	}{
		{map[string]string{"last exit code": "3"}, 3, true},
		{map[string]string{"last exit code": "78: EX_CONFIG"}, 78, true},
		{map[string]string{"last exit code": "(never exited)", "last terminating signal": "Terminated: 15"}, 143, true},
		{map[string]string{"last exit code": "(never exited)"}, 0, false},
		{map[string]string{}, 0, false},
	} {
		code, ok := exitStatus(tc.props)
		assert.Equal(t, tc.code, code, tc.props)
		assert.Equal(t, tc.ok, ok, tc.props)
	}
}

// Stats samples each running service's process with ps; a stopped one has
// no row, and processes gone before ps reads them leave none.
func TestStatsReadsRunningProcesses(t *testing.T) {
	h := newHost(t)
	stats, err := h.r.Stats(ctx, h.cfg)
	require.NoError(t, err)
	assert.Empty(t, stats)
	assert.NotNil(t, stats, "nothing running is an answer, not a refusal")

	h.up(t)
	_, err = h.r.Status(ctx, h.cfg) // assigns the fake's pids
	require.NoError(t, err)
	require.NoError(t, h.r.Stop(ctx, h.cfg, []string{"app"}, 0))
	stats, err = h.r.Stats(ctx, h.cfg)
	require.NoError(t, err)
	pid := h.job("killswitch").pid - 1000
	assert.Equal(t, []ports.ServiceStats{{
		Service: "killswitch", Container: "killswitch", CPUPercent: float64(pid) + 0.5, MemoryBytes: int64(2048*pid) * 1024,
	}}, stats)

	h.f.psGone = true
	stats, err = h.r.Stats(ctx, h.cfg)
	require.NoError(t, err)
	assert.Empty(t, stats)
}

// Drift is a plist on disk that differs from what the release renders now,
// whether an operator edited it or the release changed.
func TestDefinitionDriftComparesThePlists(t *testing.T) {
	h := newHost(t)
	defs, err := h.r.DefinitionDrift(ctx, h.cfg)
	require.NoError(t, err)
	require.Len(t, defs, 2)
	assert.Empty(t, defs[0].Running, "nothing installed, nothing to compare")
	assert.NoDirExists(t, filepath.Join(h.paths.OptDir, "programs"), "drift writes no copy")

	h.up(t)
	drifted := func() []string {
		t.Helper()
		defs, err := h.r.DefinitionDrift(ctx, h.cfg)
		require.NoError(t, err)
		var out []string
		for _, d := range defs {
			if d.Drifted() {
				out = append(out, d.Service)
			}
		}
		return out
	}
	assert.Empty(t, drifted())

	path := filepath.Join(h.r.daemonDir, Label("demo", "killswitch")+".plist")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(data), "<integer>10</integer>", "<integer>1</integer>", 1)), 0o644))
	assert.Equal(t, []string{"killswitch"}, drifted(), "an operator's edit is drift")

	h.release(t, "1.1.0", map[string]string{"bin/killswitch": "ks-1", "bin/app": "app-2"})
	assert.Equal(t, []string{"killswitch", "app"}, drifted(), "a release's change is drift")
}
