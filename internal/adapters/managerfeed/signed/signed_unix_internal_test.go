//go:build unix

package signed

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/infra/exec"
)

// A root shell with umask 077 must not install a manager other users cannot
// run: the mode is the one asked for, not the one the umask leaves.
func TestTheBinaryKeepsItsModeUnderAnyUmask(t *testing.T) {
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)

	src := filepath.Join(t.TempDir(), "morzer")
	require.NoError(t, os.WriteFile(src, []byte("#!/bin/sh\n"), 0o600))
	dst := filepath.Join(t.TempDir(), "staged")
	require.NoError(t, copyFile(src, dst, 0o755, maxArchive))

	info, err := os.Stat(dst)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())
}

// A binary that never answers its proof is ended, and proves nothing.
func TestAProofThatHangsIsEnded(t *testing.T) {
	before := proofTimeout
	proofTimeout = 200 * time.Millisecond
	t.Cleanup(func() { proofTimeout = before })
	path := filepath.Join(t.TempDir(), "morzer")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755)) // the binary to run

	started := time.Now()
	_, err := New(exec.New()).Prove(context.Background(), path, "")
	require.Error(t, err)
	assert.Less(t, time.Since(started), 15*time.Second)
}
