package launchctl_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/launchctl"
)

// The logs' directory lets a service's user through to its own log, whoever
// made it and at whatever mode, and what is in it stays its owner's to read.
func TestTheLogDirectoryIsPassableAndItsLogsAreNot(t *testing.T) {
	mode := func(path string) os.FileMode {
		info, err := os.Stat(path)
		require.NoError(t, err)
		return info.Mode().Perm()
	}
	for _, tc := range []struct {
		name string
		was  os.FileMode
	}{
		{"missing", 0},
		{"closed, as the jobs made it", 0o700},
		{"listable, as a service made it", 0o755},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "demo", "logs")
			job, outside := filepath.Join(dir, "job.log"), filepath.Join(t.TempDir(), "outside")
			if tc.was != 0 {
				require.NoError(t, os.MkdirAll(dir, 0o755)) //nolint:gosec // the mode an installation has
				require.NoError(t, os.WriteFile(job, []byte("kept\n"), 0o644))
				require.NoError(t, os.WriteFile(outside, nil, 0o644))
				require.NoError(t, os.Symlink(outside, filepath.Join(dir, "link")))
				require.NoError(t, os.Chmod(dir, tc.was))
			}

			require.NoError(t, launchctl.LogDir(dir))

			assert.Equal(t, os.FileMode(0o711), mode(dir))
			assert.Equal(t, os.FileMode(0o055), mode(filepath.Dir(dir))&0o055, "the directory above it is closed")
			if tc.was == 0 {
				return
			}
			assert.Equal(t, os.FileMode(0o600), mode(job))
			assert.Equal(t, os.FileMode(0o644), mode(outside), "a link was followed out of the directory")
			data, err := os.ReadFile(job)
			require.NoError(t, err)
			assert.Equal(t, "kept\n", string(data))
		})
	}
}
