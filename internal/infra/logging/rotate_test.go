package logging_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/infra/logging"
)

// seed writes path past its limit, and .1 to .RotateKept holding their numbers.
func seed(t *testing.T, path string) {
	t.Helper()
	for n := 1; n <= logging.RotateKept; n++ {
		require.NoError(t, os.WriteFile(fmt.Sprintf("%s.%d", path, n), []byte(fmt.Sprint(n)), 0o600))
	}
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte("x"), logging.RotateLimit+1), 0o600))
}

// movedUp checks the log past its limit is .1, each older one moved up, and
// the oldest gone.
func movedUp(t *testing.T, path string, size int64) {
	t.Helper()
	big, err := os.Stat(path + ".1")
	require.NoError(t, err)
	assert.Equal(t, size, big.Size())
	for n := 2; n <= logging.RotateKept; n++ {
		data, err := os.ReadFile(fmt.Sprintf("%s.%d", path, n))
		require.NoError(t, err)
		assert.Equal(t, fmt.Sprint(n-1), string(data))
	}
	assert.NoFileExists(t, fmt.Sprintf("%s.%d", path, logging.RotateKept+1))
}

// A log past its limit when opened moves to .1, each older one up, and the
// oldest goes; one under it is appended to.
func TestALogPastItsLimitIsMovedAsideWhenOpened(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backup.log")
	seed(t, path)
	r, err := logging.OpenRotated(path)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Zero(t, info.Size(), "a new log")
	movedUp(t, path, logging.RotateLimit+1)

	require.NoError(t, os.WriteFile(path, []byte("small"), 0o600))
	r, err = logging.OpenRotated(path)
	require.NoError(t, err)
	_, err = r.Write([]byte(" more"))
	require.NoError(t, err)
	require.NoError(t, r.Close())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "small more", string(data))
}

// A writer that never opens its log again, as a service's runner does, moves
// it aside once a write takes it past the limit, and goes on in a new one.
func TestALogIsMovedAsideAsItIsWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "xray.log")
	seed(t, path)
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte("x"), logging.RotateLimit-1), 0o600))
	r, err := logging.OpenRotated(path)
	require.NoError(t, err)
	_, err = r.Write([]byte("ab"))
	require.NoError(t, err)
	_, err = r.Write([]byte("next"))
	require.NoError(t, err)
	require.NoError(t, r.Close())

	movedUp(t, path, logging.RotateLimit+1)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "next", string(data))
	_, err = r.Write([]byte("late"))
	assert.ErrorIs(t, err, os.ErrClosed)
}
