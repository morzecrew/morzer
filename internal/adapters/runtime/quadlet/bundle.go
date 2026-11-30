package quadlet

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.BundleReader = (*Runtime)(nil)

// ReadBundle reads the Quadlet files themselves, inside the release, because
// `release verify` runs where no Podman is installed.
//
// A service is a `.container` file's name without the product's prefix, a
// one-shot included, since a task names it. A variable is one a value names,
// in either of systemd's forms: a comment interpolates nothing.
func (r *Runtime) ReadBundle(product, root string, files []string) (ports.BundleFiles, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return ports.BundleFiles{}, domain.ValidationError(err, "cannot read the release at %s", root)
	}
	defer func() { _ = dir.Close() }()

	b, err := readFiles(product, files, func(name string) ([]byte, error) {
		return dir.ReadFile(path.Clean(filepath.ToSlash(name)))
	})
	if err != nil {
		return ports.BundleFiles{}, err
	}

	var out ports.BundleFiles
	for _, u := range b.containers() {
		out.Services = append(out.Services, u.service)
		if names := u.environmentNames(); len(names) > 0 {
			if out.Environment == nil {
				out.Environment = map[string][]string{}
			}
			out.Environment[u.service] = names
		}
	}
	sort.Strings(out.Services)
	seen := map[string]bool{}
	for _, u := range b.units {
		for _, e := range u.entries {
			for _, name := range variables([]byte(e.value)) {
				if !seen[name] {
					seen[name] = true
					out.Variables = append(out.Variables, name)
				}
			}
		}
	}
	sort.Strings(out.Variables)
	for _, v := range b.storage(nil).Volumes {
		out.Volumes = append(out.Volumes, v.Name)
	}
	return out, nil
}

// environmentNames is the variables a container unit's Environment= lines set,
// sorted. systemd takes several assignments a line, each quoted or not, and an
// empty line resets the list, which Podman follows (logs/rfc-0064-p1.md).
func (u unitFile) environmentNames() []string {
	var out []string
	for _, line := range u.values("Container", "Environment") {
		words := systemdWords(line)
		if len(words) == 0 {
			out = nil
			continue
		}
		for _, word := range words {
			if name, _, ok := strings.Cut(word, "="); ok && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	sort.Strings(out)
	return out
}

// systemdWords splits a value into words as systemd does for Environment=:
// on whitespace outside quotes, single or double, the quotes removed.
func systemdWords(s string) []string {
	var out []string
	var word strings.Builder
	var quote rune
	inWord := false
	for _, c := range s {
		switch {
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(c)
		case c == '"' || c == '\'':
			quote, inWord = c, true
		case c == ' ' || c == '\t':
			if inWord {
				out = append(out, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(c)
			inWord = true
		}
	}
	if inWord {
		out = append(out, word.String())
	}
	return out
}
