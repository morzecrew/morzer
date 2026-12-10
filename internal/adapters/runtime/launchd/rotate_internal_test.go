package launchd

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pastBound writes marker at the start of path and makes it one byte past the
// bound, sparse, so a rotation finds it.
func pastBound(t *testing.T, path, marker string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(marker), 0o600))
	require.NoError(t, os.Truncate(path, logBound+1))
}

// A log past the bound is copied to .0 and emptied in place: the same file, so
// a writer holding it open to append, as launchd does, writes on at its new
// end. A log under the bound is left (#661).
func TestRotateLogsCopiesAsideAndTruncatesInPlace(t *testing.T) {
	h := newHost(t)
	rotated, err := h.r.RotateLogs(ctx, h.cfg)
	require.NoError(t, err, "an installation with no log directory has nothing to rotate")
	assert.Empty(t, rotated)

	h.up(t)
	path := writeLog(t, h, "app", "")
	writeLog(t, h, "killswitch", "small\n")
	pastBound(t, path, "first\n")
	before, err := os.Stat(path)
	require.NoError(t, err)
	w, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0) //nolint:gosec // the test's own file
	require.NoError(t, err)
	defer func() { _ = w.Close() }()

	rotated, err = h.r.RotateLogs(ctx, h.cfg)
	require.NoError(t, err)
	assert.Equal(t, []string{"app"}, rotated)

	_, err = w.WriteString("after\n")
	require.NoError(t, err)
	live, err := os.ReadFile(path) //nolint:gosec // the test's own file
	require.NoError(t, err)
	assert.Equal(t, "after\n", string(live), "the writer's next line is not at the old offset")
	after, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "the log was replaced rather than truncated")

	gen := path + ".0"
	info, err := os.Stat(gen)
	require.NoError(t, err)
	assert.Equal(t, int64(logBound+1), info.Size())
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	head := make([]byte, 6)
	f, err := os.Open(gen) //nolint:gosec // the test's own file
	require.NoError(t, err)
	_, err = f.Read(head)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	assert.Equal(t, "first\n", string(head))

	small, err := os.ReadFile(writeLogPath(h, "killswitch"))
	require.NoError(t, err)
	assert.Equal(t, "small\n", string(small))
	_, err = os.Stat(writeLogPath(h, "killswitch") + ".0")
	assert.ErrorIs(t, err, os.ErrNotExist, "a log under the bound was rotated")
}

// Generations move up one at each rotation and the oldest past five goes.
func TestRotateLogsKeepsFiveGenerations(t *testing.T) {
	h := newHost(t)
	h.up(t)
	path := writeLog(t, h, "app", "")
	for i := 1; i <= logKeep+1; i++ {
		pastBound(t, path, fmt.Sprintf("gen-%d\n", i))
		_, err := h.r.RotateLogs(ctx, h.cfg)
		require.NoError(t, err)
	}
	for i := range logKeep {
		data := make([]byte, 6)
		f, err := os.Open(fmt.Sprintf("%s.%d", path, i)) //nolint:gosec // the test's own file
		require.NoError(t, err)
		_, err = f.Read(data)
		require.NoError(t, err)
		require.NoError(t, f.Close())
		assert.Equal(t, fmt.Sprintf("gen-%d\n", logKeep+1-i), string(data), "generation %d", i)
	}
	_, err := os.Stat(fmt.Sprintf("%s.%d", path, logKeep))
	assert.ErrorIs(t, err, os.ErrNotExist, "a sixth generation was kept")
	left, err := os.ReadDir(h.paths.VarDir + "/logs")
	require.NoError(t, err)
	for _, e := range left {
		assert.NotContains(t, e.Name(), ".tmp", "a temporary copy was left")
	}
}

func writeLogPath(h *host, service string) string {
	return h.paths.VarDir + "/logs/" + Label("demo", service) + ".log"
}

// A copy that fails moves no generation: the oldest is dropped only once the
// new copy is there to take a place (#661).
func TestRotateLogsThatCannotCopyKeepsEveryGeneration(t *testing.T) {
	h := newHost(t)
	h.up(t)
	path := writeLog(t, h, "app", "")
	for i := range logKeep {
		require.NoError(t, os.WriteFile(fmt.Sprintf("%s.%d", path, i), fmt.Appendf(nil, "old-%d\n", i), 0o600))
	}
	pastBound(t, path, "live\n")
	require.NoError(t, os.Mkdir(path+".0.tmp", 0o700), "a directory where the copy goes makes it fail")

	_, err := h.r.RotateLogs(ctx, h.cfg)
	require.Error(t, err)
	for i := range logKeep {
		data, err := os.ReadFile(fmt.Sprintf("%s.%d", path, i)) //nolint:gosec // the test's own file
		require.NoError(t, err, "generation %d is gone", i)
		assert.Equal(t, fmt.Sprintf("old-%d\n", i), string(data), "generation %d moved", i)
	}
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, int64(logBound+1), info.Size(), "the live log was truncated with no copy of it")
}
