package lock

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// A held lock refuses a second holder until it is released (RFC 0079
// decision 12): LockFileEx, which Windows enforces between handles.
func TestAWindowsLockIsExclusiveAndReleasable(t *testing.T) {
	l := New(filepath.Join(t.TempDir(), "locks"))
	ctx := context.Background()
	release, err := l.Acquire(ctx, "operation", ports.LockOptions{Owner: ports.LockOwner{OperationID: "op_1", Type: "update"}})
	require.NoError(t, err)

	_, err = l.Acquire(ctx, "operation", ports.LockOptions{Owner: ports.LockOwner{OperationID: "op_2", Type: "update"}})
	require.Error(t, err)
	assert.Equal(t, domain.ExitLocked, domain.ExitCode(err), "%v", err)

	require.NoError(t, release())
	again, err := l.Acquire(ctx, "operation", ports.LockOptions{Owner: ports.LockOwner{OperationID: "op_3", Type: "update"}})
	require.NoError(t, err)
	require.NoError(t, again())
}

// A directory's lock is a file in it, held the same way.
func TestAWindowsDirectoryLockIsExclusive(t *testing.T) {
	dir := t.TempDir()
	release, err := Directory(dir)
	require.NoError(t, err)
	_, err = Directory(dir)
	require.Error(t, err)
	require.NoError(t, release())
	again, err := Directory(dir)
	require.NoError(t, err)
	require.NoError(t, again())
}

// A process is alive while it runs and not once it has exited, and its start
// time is the creation time Windows keeps for it.
func TestAWindowsProcessIsAliveUntilItExits(t *testing.T) {
	assert.True(t, processAlive(os.Getpid()))
	assert.NotZero(t, pidStart(os.Getpid()))

	cmd := exec.Command(os.Args[0], "-test.run=^$")
	require.NoError(t, cmd.Run())
	assert.False(t, processAlive(cmd.Process.Pid))
}

// A file a lock is taken on opens however deep the tree is.
func TestALockedFileOpensPastMaxPathOnWindows(t *testing.T) {
	dir := t.TempDir()
	for len(dir) < 300 {
		dir = filepath.Join(dir, strings.Repeat("d", 40))
	}
	require.NoError(t, os.MkdirAll(dir, 0o750))
	f, err := OpenFile(filepath.Join(dir, "operations.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	require.NoError(t, Exclusive(f))
}
