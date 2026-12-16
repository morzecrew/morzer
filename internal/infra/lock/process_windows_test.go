package lock_test

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/lock"
	"github.com/morzecrew/morzer/internal/ports"
)

// holdHelper names the lock directory a re-run of this test binary takes the
// operation lock in, and holds until it is killed.
const holdHelper = "MORZER_LOCK_HOLD_HELPER"

func init() {
	dir := os.Getenv(holdHelper)
	if dir == "" {
		return
	}
	release, err := lock.New(dir).Acquire(context.Background(), "operation", ports.LockOptions{Owner: ports.LockOwner{OperationID: "op_held", Type: "update"}})
	if err != nil {
		fmt.Println("refused:", err)
		os.Exit(1)
	}
	fmt.Println("held")
	time.Sleep(time.Hour)
	// Used after the sleep, so the lock's file stays reachable, and no
	// collection closes it, while the helper holds it.
	_ = release()
}

// A lock another process holds is refused here, and is free once that
// process is gone, however it ended.
func TestAWindowsLockHeldByAnotherProcess(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "locks")
	holder := exec.Command(os.Args[0], "-test.run=^$")
	holder.Env = append(os.Environ(), holdHelper+"="+dir)
	out, err := holder.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, holder.Start())
	t.Cleanup(func() { _ = holder.Process.Kill(); _ = holder.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "held", strings.TrimSpace(line))

	opts := ports.LockOptions{Owner: ports.LockOwner{OperationID: "op_here", Type: "update"}}
	_, err = lock.New(dir).Acquire(context.Background(), "operation", opts)
	require.Error(t, err)
	assert.Equal(t, domain.ExitLocked, domain.ExitCode(err), "%v", err)

	require.NoError(t, holder.Process.Kill())
	_ = holder.Wait()
	require.Eventually(t, func() bool {
		release, err := lock.New(dir).Acquire(context.Background(), "operation", opts)
		if err != nil {
			return false
		}
		return release() == nil
	}, 10*time.Second, 100*time.Millisecond, "the lock outlived the process that held it")
}
