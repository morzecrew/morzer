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

// kept checks .1 to .RotateKept still hold their numbers: nothing was aged.
func kept(t *testing.T, path string) {
	t.Helper()
	for n := 1; n <= logging.RotateKept; n++ {
		data, err := os.ReadFile(fmt.Sprintf("%s.%d", path, n))
		require.NoError(t, err)
		assert.Equal(t, fmt.Sprint(n), string(data), ".%d", n)
	}
}

// A reader holding the log, as Windows lets one hold a file against its
// rename, refuses the rotation: the log goes on where it is, no kept log is
// aged by the refused tries, and the log is moved aside once the reader lets
// go.
func TestAHeldLogAgesNothingAndRotatesLater(t *testing.T) {
	path := filepath.Join(t.TempDir(), "xray.log")
	seed(t, path)
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte("x"), logging.RotateLimit-1), 0o600))
	r, err := logging.OpenRotated(path)
	require.NoError(t, err)
	defer func() { _ = r.Close() }()
	reader, err := os.Open(path)
	require.NoError(t, err)

	_, err = r.Write([]byte("ab"))
	require.NoError(t, err, "a refused rotation is not the write's failure")
	for range 3 { // past two more tries
		_, err = r.Write(bytes.Repeat([]byte("y"), logging.RotateLimit/10+1))
		require.NoError(t, err)
	}
	kept(t, path)

	require.NoError(t, reader.Close())
	_, err = r.Write(bytes.Repeat([]byte("z"), logging.RotateLimit/10+1))
	require.NoError(t, err)
	big, err := os.Stat(path + ".1")
	require.NoError(t, err)
	assert.Greater(t, big.Size(), int64(logging.RotateLimit))
	for n := 2; n <= logging.RotateKept; n++ {
		data, err := os.ReadFile(fmt.Sprintf("%s.%d", path, n))
		require.NoError(t, err)
		assert.Equal(t, fmt.Sprint(n-1), string(data), ".%d", n)
	}
}

// A log past its limit that a reader holds when it is opened is opened all
// the same, appended to, and its kept logs left as they are.
func TestAHeldLogStillOpens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "xray.log")
	seed(t, path)
	reader, err := os.Open(path)
	require.NoError(t, err)
	defer func() { _ = reader.Close() }()
	r, err := logging.OpenRotated(path)
	require.NoError(t, err)
	_, err = r.Write([]byte("more"))
	require.NoError(t, err)
	require.NoError(t, r.Close())
	kept(t, path)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, int64(logging.RotateLimit+1+4), info.Size())
}
