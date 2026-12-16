package atomicfs

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A file that grew once it was walked is copied only as far as the limits
// left: the walk's size check does not license an unbounded read.
func TestACopyStopsAtWhatTheLimitsLeft(t *testing.T) {
	src := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(src, "grown"), []byte(strings.Repeat("x", 2000)), 0o600))
	dir, err := openDirNoFollow(src)
	require.NoError(t, err)
	defer closeDir(dir)

	root, err := OpenRoot(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = root.Close() }()

	n, err := copyFileIn(dir, root, "grown", 0o600, 500)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "grew past the size limits")
	assert.LessOrEqual(t, n, int64(501))

	for _, limit := range []int64{-1, math.MaxInt64} {
		n, err = copyFileIn(dir, root, "grown", 0o600, limit)
		require.NoError(t, err, limit)
		assert.Equal(t, int64(2000), n, limit)
	}
}
