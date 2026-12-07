package suite

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/release"
)

// RFC 0080 P2: a runtime file or a configuration entry restricted to the
// platforms it is for. The harness runs on Linux and says which platform it is,
// so a file chosen by runtime.GOOS rather than by the platform the manager
// compares a release with would show here.

// withPlatformFiles is an installation of a release made for both platforms, at
// the floor that reads a file's platforms, after edit has changed its bundle.
func withPlatformFiles(t *testing.T, edit func(h *harness)) *harness {
	t.Helper()
	h := newHarness(t)
	madeForDarwin(t, h.Release.Root)
	patchManifest(t, h.Release.Root, `min_manager_version: "`+domain.PlatformsMinManagerVersion+`"`,
		`min_manager_version: "`+domain.PlatformFilesMinManagerVersion+`"`)
	edit(h)
	rel, err := release.Load(h.Release.Root)
	require.NoError(t, err)
	h.Release = rel
	h.install()
	h.setHookEnv()
	return h
}

func writeBundleFile(t *testing.T, root, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(content), 0o644))
}

// An installation moved from Linux to a Mac stops layering the file made for
// Linux, and the container it defined goes with the orphans (decision 10).
func TestAMacLeavesOutARuntimeFileMadeForLinux(t *testing.T) {
	h := withPlatformFiles(t, func(h *harness) {
		patchManifest(t, h.Release.Root, "      - compose/compose.yaml\n",
			"      - compose/compose.yaml\n      - {file: compose/killswitch.yaml, platforms: [linux]}\n")
		writeBundleFile(t, h.Release.Root, "compose/killswitch.yaml", "services: {}\n")
	})
	h.Deps.Platform = "linux"
	applyBaseline(t, h)
	cfg, _ := lastUp(t, h)
	assert.Equal(t, []string{"compose.yaml", "killswitch.yaml", "compose.embedded.yaml"}, composeFiles(cfg))

	h.Deps.Platform = "darwin"
	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	cfg, up := lastUp(t, h)
	assert.Equal(t, []string{"compose.yaml", "compose.embedded.yaml"}, composeFiles(cfg))
	assert.True(t, up.RemoveOrphans, "the container the Linux file defined was left running")
}
