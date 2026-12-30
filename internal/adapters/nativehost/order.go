package nativehost

import (
	"os"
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

// SelectLogs is Select for reading logs, whose files outlive a service: one of
// p's that is not installed counts while its log at path is there, when named
// or when no service is installed. A first start that failed is taken down, and
// its logs say why.
func SelectLogs(installed []nativeplan.Installed, named []string, runtime string, p nativeplan.Plan,
	path func(service string) string) ([]string, error) {
	none := len(installed) == 0
	for _, name := range p.Start() {
		if !none && !slices.Contains(named, name) ||
			slices.ContainsFunc(installed, func(i nativeplan.Installed) bool { return i.Service == name }) {
			continue
		}
		if _, err := os.Stat(path(name)); err == nil {
			installed = append(installed, nativeplan.Installed{Service: name, DependsOn: p.Services[name].DependsOn})
		}
	}
	return Select(installed, named, runtime)
}
