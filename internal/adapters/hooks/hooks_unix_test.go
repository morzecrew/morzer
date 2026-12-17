//go:build unix

package hooks_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/morzecrew/morzer/internal/adapters/hooks"
	"github.com/morzecrew/morzer/internal/infra/exec"
)

// TestATimeoutReachesTheWholeProcessGroup: a hook that backgrounds work and
// exits would otherwise leave the child running past the operation.
func TestATimeoutReachesTheWholeProcessGroup(t *testing.T) {
	rel := release(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "still-alive")
	pidFile := filepath.Join(dir, "child.pid")

	// The child announces itself, so the test can watch the process rather
	// than wait out the work it would have done. Waiting three seconds for
	// a file not to appear proves the same thing and charges every run for
	// it -- and proves it only for a child that sleeps less than three
	// seconds.
	cmd := hook(t, rel, "migrate", `#!/bin/sh
sh -c 'sleep 30; echo yes > `+marker+`' &
echo $! > `+pidFile+`
sleep 300
`)

	_, err := hooks.NewRunner(exec.New()).
		Run(context.Background(), rel, cmd, env(), 300*time.Millisecond)
	if err == nil {
		t.Fatal("a hanging hook was reported successful")
	}

	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("the hook never recorded its child: %v", err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("the hook wrote %q, want a pid", raw)
	}

	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(child, 0) != syscall.ESRCH {
		if time.Now().After(deadline) {
			t.Fatalf("pid %d, backgrounded by the hook, survived the timeout: a "+
				"killed operation leaves work running behind it", child)
		}
		time.Sleep(10 * time.Millisecond)
	}

	if _, err := os.Stat(marker); err == nil {
		t.Error("the backgrounded child got far enough to write its marker")
	}
}
