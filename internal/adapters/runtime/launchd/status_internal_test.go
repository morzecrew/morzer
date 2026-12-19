package launchd

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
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
	assert.Equal(t, ports.HealthHealthy, states[1].Health, "a declared check is run")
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

// checker answers every check with ok, but holds one it names in hang until
// its context ends and then fails it, as a probe the bound cuts short.
type checker struct {
	ok    bool
	hang  map[string]bool
	mu    sync.Mutex
	asked []ports.CheckSpec
}

func (c *checker) WaitReady(ctx context.Context, specs []ports.CheckSpec) ([]ports.HealthResult, error) {
	return c.CheckOnce(ctx, specs)
}

func (c *checker) CheckOnce(ctx context.Context, specs []ports.CheckSpec) ([]ports.HealthResult, error) {
	c.mu.Lock()
	c.asked = append(c.asked, specs...)
	c.mu.Unlock()
	out := make([]ports.HealthResult, len(specs))
	for i, s := range specs {
		if c.hang[s.Name()] {
			<-ctx.Done()
		}
		out[i] = ports.HealthResult{Name: s.Name(), OK: c.ok && !c.hang[s.Name()]}
	}
	return out, nil
}

// Status runs a running service's tcp and http checks, which read no working
// directory, and reads its health from them (#737).
func TestStatusRunsARunningServicesChecks(t *testing.T) {
	h := newHost(t)
	h.up(t)
	c := &checker{ok: true}
	h.r.health = c
	health := func(ctx context.Context) ports.ServiceHealth {
		t.Helper()
		states, err := h.r.Status(ctx, h.cfg)
		require.NoError(t, err)
		assert.Equal(t, ports.HealthNone, states[0].Health, "the kill switch declares no check")
		return states[1].Health
	}

	assert.Equal(t, ports.HealthHealthy, health(ctx))
	require.Len(t, c.asked, 1)
	assert.Equal(t, ports.CheckSpec{Check: domain.HealthCheck{
		Name: "app.health[0]", Type: domain.HealthTCP, Address: "127.0.0.1:1080",
	}}, c.asked[0], "no working directory, so nothing is written")

	c.ok = false
	assert.Equal(t, ports.HealthUnhealthy, health(ctx))

	c.hang = map[string]bool{"app.health[0]": true}
	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	assert.Equal(t, ports.HealthUnknown, health(short), "a probe cut short is not a failure")

	c.hang, c.asked = nil, nil
	require.NoError(t, h.r.Stop(ctx, h.cfg, []string{"app"}, 0))
	assert.Equal(t, ports.HealthUnknown, health(ctx))
	assert.Empty(t, c.asked, "a service not running is not probed")
}

// A check that is neither tcp nor http may need the program's working
// directory, which for a release program is a copy Status must not write, so
// it is not run and its service reads unknown. A service file refuses one
// today; the guard is for a file read under other rules.
func TestStatusRunsNoOtherCheck(t *testing.T) {
	c := &checker{ok: true}
	states := []ports.ServiceState{{Name: "app", State: ports.StateRunning, Health: ports.HealthUnknown}}
	nativehost.Probe(ctx, c, map[string]nativeplan.Service{"app": {Health: []domain.HealthCheck{
		{Type: domain.HealthTCP, Address: "127.0.0.1:1080"},
		{Type: domain.HealthCommand, Command: []string{"bin/ready"}},
	}}}, states)
	assert.Equal(t, ports.HealthUnknown, states[0].Health)
	require.Len(t, c.asked, 1)
	assert.Equal(t, domain.HealthTCP, c.asked[0].Check.Type)
}

// One check the bound cuts short leaves another that failed before it
// unhealthy: whether a failure may be the bound's is judged for each check.
func TestStatusJudgesEachCheckCutShortOnItsOwn(t *testing.T) {
	c := &checker{hang: map[string]bool{"slow": true}}
	states := []ports.ServiceState{
		{Name: "app", State: ports.StateRunning, Health: ports.HealthUnknown},
		{Name: "db", State: ports.StateRunning, Health: ports.HealthUnknown},
	}
	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	nativehost.Probe(short, c, map[string]nativeplan.Service{
		"app": {Health: []domain.HealthCheck{{Name: "slow", Type: domain.HealthHTTP, URL: "http://127.0.0.1:1/"}}},
		"db":  {Health: []domain.HealthCheck{{Name: "refused", Type: domain.HealthTCP, Address: "127.0.0.1:1"}}},
	}, states)
	assert.Equal(t, ports.HealthUnknown, states[0].Health)
	assert.Equal(t, ports.HealthUnhealthy, states[1].Health, "a failure before the bound is the check's")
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
