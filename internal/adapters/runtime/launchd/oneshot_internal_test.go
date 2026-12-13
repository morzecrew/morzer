package launchd

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// A task runs as a job of its own, with the caller's argv and environment,
// never kept alive though the service restarts, and leaves nothing behind.
func TestRunOneShotRunsAJobOfItsOwn(t *testing.T) {
	h := newHost(t)
	h.r.redact = []string{"s3cret"}
	h.f.task = fakeTask{stdout: "one\ntwo s3cret\n", stderr: "warn\n", exit: "3"}

	res, err := h.r.RunOneShot(ctx, h.cfg, "killswitch", ports.RunOptions{
		Argv: []string{"--once"}, Env: map[string]string{"MODE": "task"},
	})
	require.NoError(t, err)
	assert.Equal(t, 3, res.ExitCode)
	assert.Equal(t, "one\ntwo [redacted]", res.Stdout)
	assert.Equal(t, "warn", res.Stderr)
	assert.Equal(t, "one\ntwo [redacted]\nwarn", res.Output, "stdout's last lines, then stderr's")
	assert.False(t, res.Truncated)

	label := "dev.morzer.demo.killswitch.run"
	assert.Equal(t, []string{
		"bootstrap system " + filepath.Join(h.paths.VarDir, "launchd", label+".plist"),
		"kickstart system/" + label,
		"bootout system/" + label,
	}, h.f.took())
	plist := h.f.plists[label]
	assert.Contains(t, plist, "<string>--once</string>")
	assert.Contains(t, plist, "<key>MODE</key>\n\t\t<string>task</string>")
	assert.NotContains(t, plist, "KeepAlive", "a run of a service that restarts would never end")
	assert.NotContains(t, plist, "RunAtLoad")

	left, err := filepath.Glob(filepath.Join(h.paths.VarDir, "*", label+"*"))
	require.NoError(t, err)
	assert.Empty(t, left, "the run's plist and streams are removed")
	installed, err := h.r.manager(h.cfg).Installed(ctx)
	require.NoError(t, err)
	assert.Empty(t, installed, "a run is not a service of the installation")
}

// A program launchd cannot start is refused, not reported as a failed run.
func TestRunOneShotRefusesWhatLaunchdCannotStart(t *testing.T) {
	h := newHost(t)
	h.f.task = fakeTask{spawnFails: true}
	_, err := h.r.RunOneShot(ctx, h.cfg, "app", ports.RunOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "launchd could not start the one-shot app: last exit code = 78: EX_CONFIG")
}

// A run that outlasts its timeout is booted out; a cancelled one says so.
// Either keeps what it printed until then, for the caller to show as a
// failure's (RFC 0035 decision 21).
func TestRunOneShotIsBoundedAndCancellable(t *testing.T) {
	h := newHost(t)
	h.f.task = fakeTask{hangs: true, stdout: "indexed 12 of 40\n", stderr: "waiting for the index lock\n"}
	res, err := h.r.RunOneShot(ctx, h.cfg, "app", ports.RunOptions{Timeout: 20 * time.Millisecond})
	require.ErrorContains(t, err, "the one-shot app did not finish within 20ms")
	assert.Contains(t, h.f.took(), "bootout system/dev.morzer.demo.app.run")
	assert.Equal(t, "indexed 12 of 40", res.Stdout)
	assert.Equal(t, "waiting for the index lock", res.Stderr)

	// Cancelled once a poll has seen the run going, not on a timer, which a
	// slow runner can let fire before the run is kickstarted.
	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	h.f.task.awaited = cancel
	res, err = h.r.RunOneShot(cancelled, h.cfg, "app", ports.RunOptions{})
	require.ErrorIs(t, err, domain.ErrInterrupted)
	assert.Contains(t, h.f.took(), "bootout system/dev.morzer.demo.app.run", "a cancelled run is unloaded")
	assert.Equal(t, "waiting for the index lock", res.Stderr)
}

// What the port refuses: a service the release does not define, and input
// files nothing can put into a program's view.
func TestRunOneShotRefusals(t *testing.T) {
	h := newHost(t)
	_, err := h.r.RunOneShot(ctx, h.cfg, "nope", ports.RunOptions{})
	require.ErrorContains(t, err, `no service "nope"`)
	_, err = h.r.RunOneShot(ctx, h.cfg, "app", ports.RunOptions{Mounts: []ports.Mount{{Source: "/a", Target: "/b"}}})
	require.ErrorIs(t, err, domain.ErrUnsupported)
	assert.Empty(t, h.f.took())
}

// A stream is read in bounded memory: its head up to the runner's bound, and
// each of its last lines up to lineLimit.
func TestReadStreamIsBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out")
	long := strings.Repeat("x", 3*lineLimit)
	require.NoError(t, os.WriteFile(path, []byte("a\n\n"+long+"\nlast"), 0o600))
	text, tail, cut := readStream(path)
	assert.False(t, cut)
	assert.Equal(t, "a\n\n"+long+"\nlast", text)
	assert.Equal(t, []string{"a", long[:lineLimit], "last"}, tail)

	text, tail, cut = readStream(filepath.Join(t.TempDir(), "missing"))
	assert.Empty(t, text)
	assert.Empty(t, tail)
	assert.False(t, cut)
}

// A run that fails before it loads, after its first stream was created,
// leaves nothing behind either. killswitch depends on nothing, so the second
// lookup is its second stream's.
func TestRunOneShotThatFailsEarlyLeavesNothing(t *testing.T) {
	h := newHost(t)
	calls := 0
	h.r.ids = func(context.Context, string, string) (int, int, error) {
		if calls++; calls > 1 {
			return -1, -1, domain.ValidationError(nil, "no such user")
		}
		return os.Getuid(), os.Getgid(), nil
	}
	_, err := h.r.RunOneShot(ctx, h.cfg, "killswitch", ports.RunOptions{})
	require.ErrorContains(t, err, "no such user")
	left, err := filepath.Glob(filepath.Join(h.paths.VarDir, "*", "*.run*"))
	require.NoError(t, err)
	assert.Empty(t, left)
}

// A service run once starts what it depends on first, as an Up starts a
// dependant's, and is not itself started.
func TestRunOneShotStartsWhatTheServiceDependsOn(t *testing.T) {
	h := newHost(t)
	h.f.task = fakeTask{exit: "0"}
	_, err := h.r.RunOneShot(ctx, h.cfg, "app", ports.RunOptions{})
	require.NoError(t, err)
	installed, err := h.r.manager(h.cfg).Installed(ctx)
	require.NoError(t, err)
	var running []string
	for _, i := range installed {
		if i.Running {
			running = append(running, i.Service)
		}
	}
	assert.Equal(t, []string{"killswitch"}, running)
	calls := h.f.took()
	start := slices.IndexFunc(calls, func(c string) bool { return strings.Contains(c, "demo.killswitch") })
	run := slices.Index(calls, "kickstart system/dev.morzer.demo.app.run")
	require.GreaterOrEqual(t, start, 0)
	assert.Less(t, start, run, "what it depends on is up before it runs")
}

// A run whose service depends on one an operator stopped is refused, and the
// stop is kept: started, it would run without what it depends on.
func TestRunOneShotRefusesAHeldPrerequisite(t *testing.T) {
	h := newHost(t)
	h.up(t)
	require.NoError(t, h.r.Stop(ctx, h.cfg, []string{"killswitch"}, 0))
	h.f.took()
	_, err := h.r.RunOneShot(ctx, h.cfg, "app", ports.RunOptions{})
	require.ErrorIs(t, err, domain.ErrValidation)
	assert.ErrorContains(t, err, `"killswitch"`)
	for _, call := range h.f.took() {
		assert.NotContains(t, call, ".run", "nothing of the run is loaded")
		assert.NotContains(t, call, "enable", "the stop is kept")
	}
}
