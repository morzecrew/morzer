package nativeplan

import (
	"fmt"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// ReadBundle reads service files inside root, as an adapter's
// ports.BundleReader does: the files are parsed and validated as a deployment
// would read them, and what they say is reported for `release verify`.
//
// Values only judge names here: verify has none, so every variable reads as
// set, and what `environment` and `args` interpolate is among Variables.
func ReadBundle(root string, files []string, rules Rules) (ports.BundleFiles, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return ports.BundleFiles{}, domain.ValidationError(err, "cannot read the release at %s", root)
	}
	defer func() { _ = dir.Close() }()

	read := make([]File, len(files))
	for i, name := range files {
		data, err := dir.ReadFile(name)
		if err != nil {
			return ports.BundleFiles{}, domain.ValidationError(err, "cannot read the service file %s", name)
		}
		read[i] = File{Name: name, Data: data}
	}
	plan, err := Parse(read, rules)
	if err != nil {
		return ports.BundleFiles{}, err
	}

	// A release file a service runs is checked as a hook is: there, a regular
	// file, and executable, which a deployment would otherwise find partway
	// through an operation. A Windows host's files show no executable bit,
	// whichever plan names them, so there it is left to the host that deploys.
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(plan.Services)) {
		file := plan.Services[name].Program.Release
		if file == "" {
			continue
		}
		info, err := dir.Stat(file)
		switch {
		case err != nil:
			problems = append(problems, fmt.Sprintf("service %q: program.release %s is not in the release", name, file))
		case !info.Mode().IsRegular():
			problems = append(problems, fmt.Sprintf("service %q: program.release %s is not a regular file", name, file))
		case !rules.Windows && runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0:
			problems = append(problems, fmt.Sprintf("service %q: program.release %s is not executable (mode %04o)",
				name, file, info.Mode().Perm()))
		}
	}
	if len(problems) > 0 {
		return ports.BundleFiles{}, domain.ValidationError(nil, "the service files %s name programs the release "+
			"does not run:\n  - %s", strings.Join(files, ", "), strings.Join(problems, "\n  - "))
	}

	out := ports.BundleFiles{Environment: map[string][]string{}, MinManagerVersion: rules.Floor}
	variables := map[string]bool{}
	record := func(name string) (string, bool) {
		variables[name] = true
		return "", true
	}
	for _, name := range slices.Sorted(maps.Keys(plan.Services)) {
		s := plan.Services[name]
		out.Services = append(out.Services, name)
		if len(s.Environment) > 0 {
			out.Environment[name] = slices.Sorted(maps.Keys(s.Environment))
		}
		for _, v := range append(slices.Clone(s.Args), slices.Collect(maps.Values(s.Environment))...) {
			if _, err := expand(v, record); err != nil {
				return ports.BundleFiles{}, domain.ValidationError(err, "service %q: %v", name, err)
			}
		}
	}
	// Every image a file names, the base's among them when a profile gives
	// its service another: an installation without that profile runs it.
	out.Payloads = slices.Clone(plan.images)
	out.Variables = slices.Sorted(maps.Keys(variables))
	return out, nil
}
