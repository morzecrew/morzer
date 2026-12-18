package cli

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	launchdruntime "github.com/morzecrew/morzer/internal/adapters/runtime/launchd"
	"github.com/morzecrew/morzer/internal/adapters/runtime/quadlet"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// pairRelease declares the runtimes, platforms and architectures given.
func pairRelease(runtimes []string, platforms []domain.Platform, archs []string) domain.Release {
	var rel domain.Release
	rel.Manifest.Runtimes = domain.Runtimes{}
	for _, r := range runtimes {
		rel.Manifest.Runtimes[r] = domain.RuntimeDecl{Files: []domain.RuntimeFile{{File: r + "/file"}}}
	}
	rel.Manifest.Requirements.Platforms = platforms
	rel.Manifest.Requirements.Architectures = archs
	return rel
}

// adapters is every runtime this build reads a bundle with, as
// App.bundleRuntimes holds them.
var adapters = []ports.Runtime{compose.New(nil), quadlet.New(nil), launchdruntime.New()}

func pairNames(pairs []ports.RenderPair) []string {
	out := make([]string, len(pairs))
	for i, p := range pairs {
		out[i] = p.String()
	}
	return out
}

// `--render-check` renders each runtime on each platform and architecture a
// manager runs it on, of those the release declares (RFC 0080 decisions 6 and
// 19, .telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md).
func TestRenderPairs(t *testing.T) {
	both := []domain.Platform{domain.PlatformLinux, domain.PlatformDarwin}
	for _, tc := range []struct {
		name      string
		runtimes  []string
		platforms []domain.Platform
		archs     []string
		want      []string
	}{
		{"no platform declared is linux, and no architecture both",
			[]string{"compose"}, nil, nil,
			[]string{"compose linux/amd64", "compose linux/arm64"}},
		// No manager is built for an Intel Mac (RFC 0055 decision 12).
		{"darwin/amd64 is skipped",
			[]string{"compose"}, both, nil,
			[]string{"compose linux/amd64", "compose linux/arm64", "compose darwin/arm64"}},
		{"quadlet runs on linux alone",
			[]string{"compose", "quadlet"}, both, []string{"arm64"},
			[]string{"compose linux/arm64", "compose darwin/arm64", "quadlet linux/arm64"}},
		// Each adapter names its platforms (RFC 0074 decision 8), and a
		// runtime this build has no adapter for renders on every platform
		// the release runs on (RFC 0080 decision 19).
		{"launchd renders on darwin alone",
			[]string{"compose", "launchd"}, both, []string{"arm64"},
			[]string{"compose linux/arm64", "compose darwin/arm64", "launchd darwin/arm64"}},
		{"a runtime with no adapter renders everywhere",
			[]string{"kube"}, both, []string{"arm64"},
			[]string{"kube linux/arm64", "kube darwin/arm64"}},
		{"an architecture no manager is built for renders nothing",
			[]string{"compose"}, nil, []string{"amd64", "riscv64"},
			[]string{"compose linux/amd64"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pairs, err := renderPairs(pairRelease(tc.runtimes, tc.platforms, tc.archs), adapters)
			require.NoError(t, err)
			assert.Equal(t, tc.want, pairNames(pairs))
		})
	}

	// Checks that never ran are not reported as passing (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md,
	// no pair left to render).
	for _, rel := range []domain.Release{
		pairRelease([]string{"quadlet"}, []domain.Platform{domain.PlatformDarwin}, nil),
		pairRelease([]string{"compose"}, []domain.Platform{domain.PlatformDarwin}, []string{"amd64"}),
	} {
		_, err := renderPairs(rel, adapters)
		require.Error(t, err)
		assert.Contains(t, domain.AsError(err).Message, "no manager runs")
	}
}

// A runtime narrowed by runs_on renders only where it runs: #656's Compose on
// Linux and launchd on a Mac (RFC 0084 §5.1).
func TestRenderPairsKeepToARuntimesRunsOn(t *testing.T) {
	rel := pairRelease([]string{"compose", "launchd"}, []domain.Platform{domain.PlatformLinux, domain.PlatformDarwin}, nil)
	decl := rel.Manifest.Runtimes["compose"]
	decl.RunsOn = []domain.Platform{domain.PlatformLinux}
	rel.Manifest.Runtimes["compose"] = decl

	pairs, err := renderPairs(rel, adapters)
	require.NoError(t, err)
	assert.Equal(t, []string{"compose linux/amd64", "compose linux/arm64", "launchd darwin/arm64"}, pairNames(pairs))
}

// unplaced is a runtime whose adapter names no platforms.
type unplaced struct{ ports.Runtime }

func (unplaced) Name() string { return "kube" }

// An adapter that names no platforms runs wherever the release does.
func TestARuntimeNamingNoPlatformsRunsEverywhere(t *testing.T) {
	both := []domain.Platform{domain.PlatformLinux, domain.PlatformDarwin}
	assert.Equal(t, both, ops.RuntimeRunsOn("kube", []ports.Runtime{unplaced{}}, both))
}

// A runtime this build registers names the platform it was built for: one that
// did not would have `--render-check` and verify skip what a real host deploys.
// Run by the Linux and macOS lanes alike.
func TestEveryRuntimeThisBuildRegistersRunsHere(t *testing.T) {
	for _, r := range append([]ports.Runtime{compose.New(nil)}, hostRuntimes(nil, nil, nil, 1000, domain.Paths{}, nil)...) {
		namer, ok := r.(ports.PlatformNamer)
		require.True(t, ok, "%s names no platforms", r.Name())
		assert.Contains(t, namer.Platforms(), domain.Platform(runtime.GOOS),
			"%s runs on %s and does not say so", r.Name(), runtime.GOOS)
	}
}

// A manager is built for Windows on amd64 alone, so a release that runs there
// renders its templates for that pair, and for no other Windows architecture.
func TestTemplatesRenderForWindowsOnAmd64(t *testing.T) {
	assert.Equal(t, []string{"amd64"}, buildsOn(domain.PlatformWindows, nil))
	assert.Empty(t, buildsOn(domain.PlatformWindows, []string{"arm64"}))
}
