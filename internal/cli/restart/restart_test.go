package restart_test

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Spec 0085 §6 and row 35: once a self-update renamed a newer binary over
// the console's, restarting runs the new one, told where the console was.
func TestARestartRunsTheBinaryNowAtThePath(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("needs the go command to build the stand-ins")
	}
	dir := t.TempDir()
	build := func(marker, out string) {
		cmd := exec.Command(gobin, "build", "-o", out, "-ldflags", "-X main.marker="+marker, "./testdata/standin")
		b, err := cmd.CombinedOutput()
		require.NoError(t, err, string(b))
	}
	running, staged := filepath.Join(dir, "morzer"), filepath.Join(dir, ".morzer-new")
	build("old", running)
	build("new", staged)

	out, err := exec.Command(running, staged).CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, "old\nnew at demo/rel, \"\" left\n", string(out))
	assert.NoFileExists(t, staged, "moved over the running one")
}
