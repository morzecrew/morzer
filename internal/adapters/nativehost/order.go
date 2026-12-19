package nativehost

import (
	"slices"

	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
)

// StopOrder is installed services, each before what it recorded depending on.
func StopOrder(installed []nativeplan.Installed) []string {
	var out []string
	placed := map[string]bool{}
	var place func(string, map[string]bool)
	place = func(name string, walking map[string]bool) {
		if placed[name] || walking[name] {
			return
		}
		walking[name] = true
		for _, other := range installed {
			if slices.Contains(other.DependsOn, name) {
				place(other.Service, walking)
			}
		}
		placed[name] = true
		out = append(out, name)
	}
	for _, i := range installed {
		place(i.Service, map[string]bool{})
	}
	return out
}

// Select is what a call names, refused when one is not installed, or every
// installed service in stop order. runtime names the runtime in the refusal.
func Select(installed []nativeplan.Installed, named []string, runtime string) ([]string, error) {
	if len(named) == 0 {
		return StopOrder(installed), nil
	}
	for _, name := range named {
		if !slices.ContainsFunc(installed, func(i nativeplan.Installed) bool { return i.Service == name }) {
			return nil, domain.Usage("this installation has no %s service %q", runtime, name)
		}
	}
	return named, nil
}
