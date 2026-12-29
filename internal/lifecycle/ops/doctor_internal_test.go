package ops

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// Quadlet gives a source such as %h/conf as its unit writes it, and systemd
// expands it: it is not a path under the folder doctor runs in.
func TestABindSourceNotYetExpandedIsNotMorzers(t *testing.T) {
	d := &Deps{Platform: "linux", Paths: domain.PathsUnder(t.TempDir(), "demo")}
	require.NoError(t, os.MkdirAll(d.Paths.ReleasesDir(), 0o700))
	t.Chdir(d.Paths.ReleasesDir())
	assert.False(t, d.ownBindSource(domain.Release{})("%h/conf"))
}

// A link of that very name in the folder doctor runs in changes nothing: the
// source is still systemd's to expand.
func TestABindSourceNotYetExpandedIgnoresALinkOfThatName(t *testing.T) {
	d := &Deps{Platform: "linux", Paths: domain.PathsUnder(t.TempDir(), "demo")}
	require.NoError(t, os.MkdirAll(d.Paths.ReleasesDir(), 0o700))
	t.Chdir(t.TempDir())
	if err := os.Symlink(d.Paths.ReleasesDir(), "%h"); err != nil {
		t.Skip("this account cannot make a link: ", err)
	}
	assert.False(t, d.ownBindSource(domain.Release{})("%h/conf"))
}
