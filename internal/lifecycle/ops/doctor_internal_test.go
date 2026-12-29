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
