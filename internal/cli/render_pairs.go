package cli

import (
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	"github.com/morzecrew/morzer/internal/adapters/runtime/quadlet"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// runtimePlatforms is the platforms each runtime this manager knows runs on:
// Compose on both, Quadlet built into the Linux manager alone
// (runtimes_linux.go). Keyed by each adapter's Name, so it names a runtime as
// data and nothing branches on one (RFC 0023 decisions 7 and 7c). A test on
// each build holds it to hostRuntimes. RFC 0074's capability replaces it (RFC
// 0080 decision 19; logs/rfc-0080.md, where the table lives).
var runtimePlatforms = map[string][]domain.Platform{
	compose.Name: {domain.PlatformLinux, domain.PlatformDarwin},
	quadlet.Name: {domain.PlatformLinux},
}

// renderPairs is every runtime, platform and architecture `--render-check`
// renders a template for: each declared runtime, on each platform the release
// runs on that the table does not rule out, on each declared architecture (or
// every one, when none is declared) a manager is built for (RFC 0080 decisions
// 6 and 19). A runtime the table does not name renders on every platform.
//
// None left is an error rather than a check that passes by rendering nothing.
func renderPairs(rel domain.Release) ([]ports.RenderPair, error) {
	archs := rel.Manifest.Requirements.Architectures
	runtimes := rel.Manifest.DeclaredRuntimes().Names()
	platforms := rel.Manifest.Requirements.RunsOn()
	var pairs []ports.RenderPair
	for _, r := range runtimes {
		for _, p := range runtimeRunsOn(r, platforms) {
			for _, build := range domain.ManagerBuilds {
				platform, arch, _ := strings.Cut(build, "/")
				if platform != string(p) || (len(archs) > 0 && !slices.Contains(archs, arch)) {
					continue
				}
				pairs = append(pairs, ports.RenderPair{
					Runtime: r, Host: ports.HostInfo{Platform: platform, Architecture: arch},
				})
			}
		}
	}
	if len(pairs) == 0 {
		declared := "any architecture"
		if len(archs) > 0 {
			declared = domain.JoinAnd(archs)
		}
		return nil, domain.ValidationError(domain.ErrTemplateRender,
			"no manager runs %s on %s with %s, so there is nothing to render templates for",
			domain.JoinAnd(runtimes), domain.JoinPlatforms(platforms), declared).
			WithHint("managers are built for %s", domain.JoinAnd(domain.ManagerBuilds))
	}
	return pairs, nil
}

// runtimeRunsOn is the platforms of the release's that the table does not rule
// out for runtime, in the release's order; every one for a runtime it does not
// name.
func runtimeRunsOn(runtime string, platforms []domain.Platform) []domain.Platform {
	only, known := runtimePlatforms[runtime]
	if !known {
		return platforms
	}
	return slices.DeleteFunc(slices.Clone(platforms), func(p domain.Platform) bool { return !slices.Contains(only, p) })
}
