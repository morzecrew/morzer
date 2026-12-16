//go:build unix

package suite

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// The file appears whole or not at all, readable by the node exporter's user
// whatever the umask, and a symlink at its name is replaced, never written
// through (decision 8).
func TestTheMetricsFileIsWrittenAtomically(t *testing.T) {
	h := appliedHarness(t)
	ctx := context.Background()
	dir := t.TempDir()
	_, err := ops.SetSettings(ctx, h.Deps, ops.SetSettingsOptions{Set: map[string]string{"metrics.textfile": dir}})
	require.NoError(t, err)

	elsewhere := filepath.Join(t.TempDir(), "victim")
	require.NoError(t, os.WriteFile(elsewhere, []byte("keep\n"), 0o600))
	require.NoError(t, os.Symlink(elsewhere, filepath.Join(dir, "morzer-status-demo.prom")))

	old := syscall.Umask(0o077)
	_, err = ops.Metrics(ctx, h.Deps, ops.MetricsOptions{Textfile: dir})
	syscall.Umask(old)
	require.NoError(t, err)

	path := filepath.Join(dir, "morzer-status-demo.prom")
	info, err := os.Lstat(path)
	require.NoError(t, err)
	assert.True(t, info.Mode().IsRegular(), "the symlink was written through rather than replaced")
	assert.Equal(t, os.FileMode(0o644), info.Mode().Perm())
	victim, err := os.ReadFile(elsewhere)
	require.NoError(t, err)
	assert.Equal(t, "keep\n", string(victim))

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "a temporary file was left beside the metrics")

	// A directory that cannot be written is an error, and the last file
	// stays.
	if os.Geteuid() != 0 {
		require.NoError(t, os.Chmod(dir, 0o555)) //nolint:gosec // the point is a directory nobody may write
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		_, err = ops.Metrics(ctx, h.Deps, ops.MetricsOptions{Textfile: dir})
		require.Error(t, err)
		_, err = os.Stat(path)
		assert.NoError(t, err, "a failed write removed the last file")
	}
}
