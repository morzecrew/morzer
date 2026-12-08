package launchd

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/logging"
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

func writeLog(t *testing.T, h *host, service, body string) string {
	t.Helper()
	path := filepath.Join(h.paths.VarDir, "logs", Label("demo", service)+".log")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

func readAll(t *testing.T, rc io.ReadCloser) string {
	t.Helper()
	data, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	return string(data)
}

// Logs frames each line with its service's name, padded to the longest, and
// keeps the last Tail of each; a last line with no newline is still a line.
func TestLogsFramesEachServicesLines(t *testing.T) {
	h := newHost(t)
	h.up(t)
	writeLog(t, h, "killswitch", "k1\nk2\nk3\n")
	writeLog(t, h, "app", "a1\n\na3")

	rc, err := h.r.Logs(ctx, h.cfg, ports.LogOptions{})
	require.NoError(t, err)
	assert.Equal(t, "killswitch | k1\nkillswitch | k2\nkillswitch | k3\napp        | a1\napp        | \napp        | a3\n",
		readAll(t, rc))

	rc, err = h.r.Logs(ctx, h.cfg, ports.LogOptions{Services: []string{"killswitch"}, Tail: 2})
	require.NoError(t, err)
	assert.Equal(t, "killswitch | k2\nkillswitch | k3\n", readAll(t, rc))

	long := strings.Repeat("x", 100<<10)
	writeLog(t, h, "app", long+"\n")
	rc, err = h.r.Logs(ctx, h.cfg, ports.LogOptions{Services: []string{"app"}, Tail: 1})
	require.NoError(t, err)
	assert.Equal(t, "app | "+long+"\n", readAll(t, rc), "a long line is framed whole")
}

// A secret anywhere in a long line is scrubbed by the stream filter, which
// matches whole lines: a line split into frames would put a newline and a
// frame inside it, and neither half would match.
func TestLogsKeepALongLineWholeForTheFilter(t *testing.T) {
	h := newHost(t)
	h.up(t)
	writeLog(t, h, "app", strings.Repeat("x", (16<<10)-3)+"s3cretTOKEN\n")
	rc, err := h.r.Logs(ctx, h.cfg, ports.LogOptions{Services: []string{"app"}})
	require.NoError(t, err)
	redactor := logging.NewRedactor()
	redactor.Register("s3cretTOKEN")
	out := readAll(t, redactor.Stream(rc))
	assert.NotContains(t, out, "s3c")
	assert.NotContains(t, out, "TOKEN")
	assert.Equal(t, 1, strings.Count(out, "\n"))
}

// A followed stream gives what each file gains, reads a rotated file from its
// start, and ends when its reader is closed.
func TestLogsFollow(t *testing.T) {
	h := newHost(t)
	h.up(t)
	path := writeLog(t, h, "app", "a1\n")
	rc, err := h.r.Logs(ctx, h.cfg, ports.LogOptions{Services: []string{"app"}, Follow: true})
	require.NoError(t, err)
	lines := bufio.NewScanner(rc)
	next := func() string {
		t.Helper()
		require.True(t, lines.Scan())
		return lines.Text()
	}
	assert.Equal(t, "app | a1", next())

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = f.WriteString("a2 partial")
	require.NoError(t, err)
	time.Sleep(20 * time.Millisecond)
	_, err = f.WriteString(" done\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	assert.Equal(t, "app | a2 partial done", next(), "a line is framed once it ends")

	require.NoError(t, os.WriteFile(path, []byte("r\n"), 0o600))
	assert.Equal(t, "app | r", next(), "a rotated file is read from its start")

	require.NoError(t, rc.Close())
	assert.False(t, lines.Scan())
}

// launchd keeps no instant with a line, so asking for one is refused.
func TestLogsRefusesInstants(t *testing.T) {
	h := newHost(t)
	h.up(t)
	_, err := h.r.Logs(ctx, h.cfg, ports.LogOptions{Timestamps: true})
	require.ErrorIs(t, err, domain.ErrUnsupported)
	_, err = h.r.Logs(ctx, h.cfg, ports.LogOptions{Since: time.Now()})
	require.ErrorIs(t, err, domain.ErrUnsupported)
	_, err = h.r.Logs(ctx, h.cfg, ports.LogOptions{Services: []string{"nope"}})
	require.ErrorContains(t, err, `no launchd service "nope"`)
}

// A followed log moved aside and replaced by a longer one is read from the
// replacement's start, not from where the old one was read to.
func TestLogsFollowAReplacedFile(t *testing.T) {
	h := newHost(t)
	h.up(t)
	h.r.poll = 50 * time.Millisecond
	path := writeLog(t, h, "app", "a1\n")
	rc, err := h.r.Logs(ctx, h.cfg, ports.LogOptions{Services: []string{"app"}, Follow: true})
	require.NoError(t, err)
	defer func() { _ = rc.Close() }()
	lines := bufio.NewScanner(rc)
	require.True(t, lines.Scan())
	require.NoError(t, os.Rename(path, path+".1"))
	require.NoError(t, os.WriteFile(path, []byte("new1\nnew2\n"), 0o600))
	require.True(t, lines.Scan())
	assert.Equal(t, "app | new1", lines.Text())
}

// A long line still being written is framed once its newline is there, whole,
// and not before; a flush frames it as it stands.
func TestFrameWaitsForTheEndOfALongLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	long := strings.Repeat("y", bufSize+10)
	require.NoError(t, os.WriteFile(path, []byte("a\n"+long), 0o600))
	var b strings.Builder
	at, scanned, err := frame(&b, path, 0, 0, "app", 3, false)
	require.NoError(t, err)
	assert.Equal(t, "app | a\n", b.String())
	assert.Equal(t, int64(2+len(long)), scanned, "searched to the end, so not searched again")

	b.Reset()
	_, _, err = frame(&b, path, at, scanned, "app", 3, true)
	require.NoError(t, err)
	assert.Equal(t, "app | "+long+"\n", b.String())

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString("z\nb\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	b.Reset()
	_, scanned, err = frame(&b, path, at, scanned, "app", 3, false)
	require.NoError(t, err)
	assert.Equal(t, "app | "+long+"z\napp | b\n", b.String(), "found from where the search stopped")
	assert.Zero(t, scanned)
}
