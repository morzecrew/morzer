package exec_test

import (
	"context"
	"os"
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
