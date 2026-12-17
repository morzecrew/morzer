package exec_test

import (
	"context"
	"os"
	osexec "os/exec"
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
// decision 10). Both are this test binary, which starts in well under the
// timeout, as PowerShell on a fresh runner does not.
func TestATimeoutEndsTheWholeWindowsJob(t *testing.T) {
	out := filepath.Join(t.TempDir(), "lines")
	started := time.Now()
	_, err := exec.New().Run(context.Background(), exec.Command{
		Argv:         []string{os.Args[0], "-test.run=^$"},
		Env:          append(os.Environ(), parentHelper+"="+out),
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

// A command that succeeds leaves nothing running: its job is closed when it
// returns, which ends the grandchild it left (RFC 0079 decision 45).
func TestAWindowsCommandLeavesNothingRunning(t *testing.T) {
	out := filepath.Join(t.TempDir(), "lines")
	_, err := exec.New().Run(context.Background(), exec.Command{
		Argv: []string{os.Args[0], "-test.run=^$"},
		Env:  append(os.Environ(), leaverHelper+"="+out),
	})
	require.NoError(t, err)

	size := func() int {
		raw, _ := os.ReadFile(out)
		return strings.Count(string(raw), "\n")
	}
	require.Positive(t, size(), "the grandchild never wrote, so this proves nothing")
	time.Sleep(time.Second)
	before := size()
	time.Sleep(2 * time.Second)
	assert.Equal(t, before, size(), "the grandchild kept running after its command returned")
}

// breakHelper names the file a re-run of this test binary writes once it is
// sent CTRL_BREAK, which Go delivers as os.Interrupt.
const breakHelper = "MORZER_EXEC_BREAK_HELPER"

// parentHelper names the file the grandchild a re-run of this test binary
// starts appends to; writerHelper makes a re-run that grandchild.
// leaverHelper makes a re-run that starts the grandchild and exits at once.
const (
	parentHelper = "MORZER_EXEC_PARENT_HELPER"
	leaverHelper = "MORZER_EXEC_LEAVER_HELPER"
	writerHelper = "MORZER_EXEC_WRITER_HELPER"
)

// TestMain plays the helper. It waits here rather than in an init function:
// Go on Windows delivers no console control event until package init is
// done, so a helper waiting in init is never told.
func TestMain(m *testing.M) {
	// The grandchild appends a line every 100ms and, as ping does, outlives
	// CTRL_BREAK: only its job ends it.
	if file := os.Getenv(writerHelper); file != "" {
		signal.Notify(make(chan os.Signal, 1), os.Interrupt)
		for range 1200 {
			if f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
				_, _ = f.WriteString("line\n")
				_ = f.Close()
			}
			time.Sleep(100 * time.Millisecond)
		}
		os.Exit(0)
	}
	for _, helper := range []string{parentHelper, leaverHelper} {
		if file := os.Getenv(helper); file != "" {
			signal.Notify(make(chan os.Signal, 1), os.Interrupt)
			writer := osexec.Command(os.Args[0], "-test.run=^$")
			writer.Env = append(os.Environ(), writerHelper+"="+file)
			if err := writer.Start(); err != nil {
				os.Exit(1)
			}
			if helper == parentHelper {
				time.Sleep(120 * time.Second)
			}
			// The leaver returns once the grandchild has written, so the
			// test knows it ran.
			for range 100 {
				if info, err := os.Stat(file); err == nil && info.Size() > 0 {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			os.Exit(0)
		}
	}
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
