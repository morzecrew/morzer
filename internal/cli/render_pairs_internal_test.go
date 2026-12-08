package cli

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	"github.com/morzecrew/morzer/internal/domain"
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

func pairNames(pairs []ports.RenderPair) []string {
	out := make([]string, len(pairs))
	for i, p := range pairs {
		out[i] = p.String()
	}
	return out
}

// `--render-check` renders each runtime on each platform and architecture a
// manager runs it on, of those the release declares (RFC 0080 decisions 6 and
// 19, logs/rfc-0080.md).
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
		// A runtime the table does not name renders on every platform the
		// release runs on (decision 19).
		{"a runtime the table does not name renders everywhere",
			[]string{"launchd"}, both, []string{"arm64"},
			[]string{"launchd linux/arm64", "launchd darwin/arm64"}},
		{"an architecture no manager is built for renders nothing",
			[]string{"compose"}, nil, []string{"amd64", "riscv64"},
			[]string{"compose linux/amd64"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pairs, err := renderPairs(pairRelease(tc.runtimes, tc.platforms, tc.archs))
			require.NoError(t, err)
			assert.Equal(t, tc.want, pairNames(pairs))
		})
	}

	// Checks that never ran are not reported as passing (logs/rfc-0080.md,
	// no pair left to render).
	for _, rel := range []domain.Release{
		pairRelease([]string{"quadlet"}, []domain.Platform{domain.PlatformDarwin}, nil),
		pairRelease([]string{"compose"}, []domain.Platform{domain.PlatformDarwin}, []string{"amd64"}),
	} {
		_, err := renderPairs(rel)
		require.Error(t, err)
		assert.Contains(t, domain.AsError(err).Message, "no manager runs")
	}
}

// The table says where each runtime runs, and a build that registered a runtime
// its table does not place on this platform would have the check skip pairs a
// real host deploys. Run by the Linux and macOS lanes alike.
func TestEveryRuntimeThisBuildRegistersIsInItsTable(t *testing.T) {
	names := []string{compose.Name}
	for _, r := range hostRuntimes(nil, nil, nil, 1000) {
		names = append(names, r.Name())
	}
	for _, name := range names {
		assert.Contains(t, runtimePlatforms[name], domain.Platform(runtime.GOOS),
			"%s runs on %s and the table does not say so", name, runtime.GOOS)
	}
}
