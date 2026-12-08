package ops

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/test/fakes"
)

// The files every runtime call is given are the host's: one restricted to
// another platform is left out, whatever the selection (RFC 0080 decision 10).
func TestARuntimeConfigLayersOnlyTheHostsFiles(t *testing.T) {
	inst := domain.Installation{Runtime: "compose", Product: "demo"}
	rel := domain.Release{
		Manifest: domain.Manifest{Runtimes: domain.Runtimes{"compose": {Files: []domain.RuntimeFile{
			{File: "compose.yaml"},
			{File: "killswitch.yaml", Platforms: []domain.Platform{domain.PlatformLinux}},
			{File: "mac.yaml", Platforms: []domain.Platform{domain.PlatformDarwin}},
		}}}},
		Root: "/opt/demo/releases/1",
	}
	files := func(d *Deps) []string {
		t.Helper()
		cfg, err := d.runtimeConfig(rel, inst, nil)
		require.NoError(t, err)
		var out []string
		for _, f := range cfg.Files {
			out = append(out, filepath.Base(f))
		}
		return out
	}

	d := &Deps{Runtime: &fakes.Runtime{RuntimeName: "compose"}, Platform: "darwin"}
	assert.Equal(t, []string{"compose.yaml", "mac.yaml"}, files(d))
	d.Platform = "linux"
	assert.Equal(t, []string{"compose.yaml", "killswitch.yaml"}, files(d))

	// As production leaves it, with nothing injected: the platform this
	// manager was built for.
	d.Platform = ""
	want := map[string][]string{
		"linux":  {"compose.yaml", "killswitch.yaml"},
		"darwin": {"compose.yaml", "mac.yaml"},
	}[runtime.GOOS]
	assert.Equal(t, want, files(d))
}
