package ops

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// `installation remove --backup --purge` refuses a folder target inside what it
// deletes, however the folder is spelled, and takes one beside it.
func TestWindowsFolderTargetInsideTheInstallation(t *testing.T) {
	root := t.TempDir()
	d := &Deps{Paths: domain.PathsUnder(root, "demo")}
	require.NoError(t, os.MkdirAll(d.Paths.VarDir, 0o700))
	url := func(dir string) string { return "file:///" + filepath.ToSlash(dir) }

	inside := filepath.Join(d.Paths.VarDir, "offsite")
	_, is := d.insideInstallation(url(inside))
	assert.True(t, is, "with its drive")

	_, is = d.insideInstallation(url(filepath.Join(root, "backups")))
	assert.False(t, is, "a folder beside the installation's, on its drive")

	// A path with no drive is on the drive this process works on.
	t.Chdir(root)
	_, is = d.insideInstallation("file://" + filepath.ToSlash(inside[len(filepath.VolumeName(inside)):]))
	assert.True(t, is, "with no drive")
}

// Only a bind mount under morzer's own folders is left out of the warning about
// storage no backup holds, not every folder on the same drive.
func TestWindowsFolderBesideMorzersOwnIsNotMorzers(t *testing.T) {
	root := t.TempDir()
	d := &Deps{Platform: "windows", Paths: domain.PathsUnder(root, "demo")}
	own := d.ownBindSource(domain.Release{})
	assert.True(t, own(filepath.Join(d.Paths.ReleasesDir(), "1.2.0", "nginx.conf")))
	assert.False(t, own(filepath.Join(root, "customer-data")))
}
