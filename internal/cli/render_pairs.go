package cli

import (
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// renderPairs is every runtime, platform and architecture `--render-check`
// renders a template for: each declared runtime, on each platform the release
// runs on that the runtime runs on, on each declared architecture (or every
// one, when none is declared) a manager is built for (RFC 0080 decisions 6
// and 19). A runtime this build has no adapter for, or one that names no
// platforms, renders on every platform.
//
// None left is an error rather than a check that passes by rendering nothing.
func renderPairs(rel domain.Release, adapters []ports.Runtime) ([]ports.RenderPair, error) {
	archs := rel.Manifest.Requirements.Architectures
	runtimes := rel.Manifest.DeclaredRuntimes().Names()
	platforms := rel.Manifest.Requirements.RunsOn()
	var pairs []ports.RenderPair
	for _, r := range runtimes {
		for _, p := range ops.RuntimeRunsOn(r, adapters, rel.Manifest.RuntimePlatforms(r)) {
			for _, arch := range buildsOn(p, archs) {
				pairs = append(pairs, ports.RenderPair{
					Runtime: r, Host: ports.HostInfo{Platform: string(p), Architecture: arch},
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

// buildsOn is the architectures a manager is built for on a platform, those of
// archs alone when the release declares any.
func buildsOn(p domain.Platform, archs []string) []string {
	var out []string
	for _, build := range domain.ManagerBuilds {
		platform, arch, _ := strings.Cut(build, "/")
		if platform == string(p) && (len(archs) == 0 || slices.Contains(archs, arch)) {
			out = append(out, arch)
		}
	}
	return out
}
