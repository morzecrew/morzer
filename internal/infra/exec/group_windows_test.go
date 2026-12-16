package exec_test

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/infra/exec"
)

// A command's exit code is its own.
func TestAWindowsCommandsExitCodeIsReturned(t *testing.T) {
	res, err := exec.New().Run(context.Background(), exec.Command{Argv: []string{"cmd", "/c", "exit 3"}})
	if err == nil {
		t.Fatalf("a command that exited 3 returned no error: %+v", res)
	}
	assert.Equal(t, 3, res.ExitCode)
}

// A command that outlives its timeout is ended with everything it started:
// the job ends the grandchild that would otherwise keep writing (RFC 0079
// decision 10).
func TestATimeoutEndsTheWholeWindowsJob(t *testing.T) {
	out := filepath.Join(t.TempDir(), "ping.txt")
	script := "Start-Process -NoNewWindow -FilePath ping -ArgumentList '-n','120','127.0.0.1' -RedirectStandardOutput '" +
		out + "'; Start-Sleep -Seconds 120"
	started := time.Now()
	_, err := exec.New().Run(context.Background(), exec.Command{
		Argv:         []string{"powershell", "-NoProfile", "-NonInteractive", "-Command", script},
		Timeout:      8 * time.Second,
		GraceTimeout: time.Second,
	})
	require.Error(t, err)
	assert.Less(t, time.Since(started), 30*time.Second, "the timeout did not end the command")

	size := func() int {
		raw, _ := os.ReadFile(out)
		return strings.Count(string(raw), "\n")
	}
	require.Eventually(t, func() bool { return size() > 0 }, 5*time.Second, 100*time.Millisecond,
		"the grandchild never wrote, so this proves nothing")
	before := size()
	time.Sleep(3 * time.Second)
	assert.Equal(t, before, size(), "the grandchild kept running after its job ended")
}

// breakHelper names the file a re-run of this test binary writes once it is
// sent CTRL_BREAK, which Go delivers as os.Interrupt.
const breakHelper = "MORZER_EXEC_BREAK_HELPER"

// TestMain plays the helper. It waits here rather than in an init function:
// Go on Windows delivers no console control event until package init is
// done, so a helper waiting in init is never told.
func TestMain(m *testing.M) {
	if file := os.Getenv(breakHelper); file != "" {
		got := make(chan os.Signal, 1)
		signal.Notify(got, os.Interrupt)
		<-got
		_ = os.WriteFile(file, []byte("break"), 0o600)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A cancelled command is sent CTRL_BREAK first and has the grace period to
// exit on it, before its job is ended (RFC 0079 decision 10).
func TestATimedOutWindowsCommandIsSentCtrlBreakFirst(t *testing.T) {
	file := filepath.Join(t.TempDir(), "break")
	started := time.Now()
	_, err := exec.New().Run(context.Background(), exec.Command{
		Argv:         []string{os.Args[0], "-test.run=^$"},
		Env:          append(os.Environ(), breakHelper+"="+file),
		Timeout:      3 * time.Second,
		GraceTimeout: 30 * time.Second,
	})
	require.Error(t, err)
	got, readErr := os.ReadFile(file)
	require.NoError(t, readErr, "the command was ended without CTRL_BREAK")
	assert.Equal(t, "break", string(got))
	assert.Less(t, time.Since(started), 20*time.Second, "the command waited out its grace period")
}

// A child's environment keeps PATH, which Windows spells Path.
func TestTheWindowsPathIsPassedThrough(t *testing.T) {
	for _, kv := range exec.FilteredEnv(exec.PassthroughEnv, nil) {
		if name, value, _ := strings.Cut(kv, "="); strings.EqualFold(name, "PATH") && value != "" {
			return
		}
	}
	t.Fatal("the filtered environment has no PATH")
}
