package runner

import (
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
)

// Environ is the program's environment: base, the runner's own as SCM gives a
// service, then the definition's, then each NAME=value line of its env file,
// split at the first = and the value taken to the end of the line, a CR ending
// it dropped, as Podman's --env-file reads the same line (decision 22, p5#6). A later name wins, as
// os/exec keeps the last of each, by case on Windows. A line with no = refuses
// the start, naming the file and the line's number, never its text, which may
// hold a secret.
func Environ(base []string, d Definition) ([]string, error) {
	env := slices.Clone(base)
	for _, name := range slices.Sorted(maps.Keys(d.Environment)) {
		env = append(env, name+"="+d.Environment[name])
	}
	if d.EnvFile == "" {
		return env, nil
	}
	data, err := os.ReadFile(d.EnvFile)
	if err != nil {
		return nil, domain.SecretsError(err, "cannot read the env file %s of service %s", d.EnvFile, d.Service)
	}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		if name, _, ok := strings.Cut(line, "="); !ok || name == "" {
			return nil, domain.SecretsError(nil, "line %d of the env file %s of service %s is not NAME=value",
				i+1, d.EnvFile, d.Service)
		}
		env = append(env, line)
	}
	return env, nil
}
