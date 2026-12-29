package ops

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
)

// Only a bind mount under morzer's own folders is left out of the warning about
// storage no backup holds, not every folder on the same drive.
func TestWindowsFolderBesideMorzersOwnIsNotMorzers(t *testing.T) {
	root := t.TempDir()
	d := &Deps{Platform: "windows", Paths: domain.PathsUnder(root, "demo")}
	own := d.ownBindSource(domain.Release{})
	assert.True(t, own(filepath.Join(d.Paths.ReleasesDir(), "1.2.0", "nginx.conf")))
	assert.False(t, own(filepath.Join(root, "customer-data")))
}
