package cli

import (
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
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
		for _, p := range runtimeRunsOn(r, adapters, platforms) {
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

// runtimeRunsOn is the platforms of the release's that a runtime runs on, by
// its adapter's own word (RFC 0074 decision 8), in the release's order: every
// one for a runtime this build has no adapter for, or whose adapter names none.
// Compared by the name the adapter reports, so nothing here names a runtime
// (RFC 0023 decisions 7 and 7c).
func runtimeRunsOn(runtime string, adapters []ports.Runtime, platforms []domain.Platform) []domain.Platform {
	i := slices.IndexFunc(adapters, func(a ports.Runtime) bool { return a.Name() == runtime })
	if i < 0 {
		return platforms
	}
	namer, ok := adapters[i].(ports.PlatformNamer)
	if !ok {
		return platforms
	}
	only := namer.Platforms()
	return slices.DeleteFunc(slices.Clone(platforms), func(p domain.Platform) bool { return !slices.Contains(only, p) })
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
