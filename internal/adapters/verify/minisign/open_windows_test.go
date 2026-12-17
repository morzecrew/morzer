package minisign

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// A key file is read as itself: a link to one is refused, not followed.
func TestAKeyFileThatIsALinkIsRefusedOnWindows(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.pub")
	require.NoError(t, os.WriteFile(real, []byte("key"), 0o600))

	f, err := openKeyFile(real)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	link := filepath.Join(dir, "link.pub")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("this account cannot make a link: %v", err)
	}
	_, err = openKeyFile(link)
	require.Error(t, err)
	_, err = openKeyFile(dir)
	require.Error(t, err, "a directory is not a key file")
}
