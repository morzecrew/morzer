package quadlet

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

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
// sorted, split as Quadlet splits them (systemdWords). An empty line resets
// the list, which Podman follows, and a line Quadlet drops sets nothing
// (.telltale/specs/0064-a-secret-delivered-as-an-environment-variable/phases/p1.yaml).
func (u unitFile) environmentNames() []string {
	var out []string
	for _, line := range u.values("Container", "Environment") {
		words, ok := systemdWords(line)
		switch {
		case !ok:
			continue
		case len(words) == 0:
			out = nil
			continue
		}
		for _, word := range words {
			// A bare NAME too: Podman forwards what its own
			// environment holds for it, over the env file.
			name, _, _ := strings.Cut(word, "=")
			if name != "" && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	sort.Strings(out)
	return out
}

// systemdWords splits a value as Quadlet splits Environment=, measured against
// its generator's --dryrun on Podman 6.1.1: words part on whitespace outside
// quotes; single or double quotes join what they hold into the word, mid-word
// too; a backslash escapes the next character, in and out of quotes, with C's
// escapes and systemd's \s. ok is false for an escape Quadlet does not take,
// such as a backslash before a space, for which it drops the whole line.
func systemdWords(s string) (words []string, ok bool) {
	var word strings.Builder
	var quote rune
	inWord := false
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch {
		case c == '\\':
			escaped, used, ok := cUnescape(runes[i+1:])
			if !ok {
				return nil, false
			}
			i += used
			word.WriteRune(escaped)
			inWord = true
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(c)
		case c == '"' || c == '\'':
			quote, inWord = c, true
		case c == ' ' || c == '\t':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(c)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, false
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, true
}

// cUnescape is the character the escape after a backslash stands for, and
// how many runes it took: C's escapes, systemd's \s, \xHH, \uHHHH,
// \UHHHHHHHH and three octal digits, as Quadlet decodes them (\x50 and \120
// both gave P under its generator). Anything else is not an escape it takes.
func cUnescape(after []rune) (r rune, used int, ok bool) {
	if len(after) == 0 {
		return 0, 0, false
	}
	switch c := after[0]; c {
	case '\\', '"', '\'':
		return c, 1, true
	case 'a':
		return '\a', 1, true
	case 'b':
		return '\b', 1, true
	case 'f':
		return '\f', 1, true
	case 'n':
		return '\n', 1, true
	case 'r':
		return '\r', 1, true
	case 't':
		return '\t', 1, true
	case 'v':
		return '\v', 1, true
	case 's':
		return ' ', 1, true
	case 'x':
		return digits(after[1:], 2, 16)
	case 'u':
		return digits(after[1:], 4, 16)
	case 'U':
		return digits(after[1:], 8, 16)
	default:
		if c >= '0' && c <= '7' {
			r, used, ok := digits(after, 3, 8)
			return r, used - 1, ok
		}
	}
	return 0, 0, false
}

// digits reads n digits in base from s as one rune, and how many runes the
// escape took, its letter included.
func digits(s []rune, n, base int) (rune, int, bool) {
	if len(s) < n {
		return 0, 0, false
	}
	v, err := strconv.ParseUint(string(s[:n]), base, 32)
	if err != nil || v > unicode.MaxRune {
		return 0, 0, false
	}
	return rune(v), n + 1, true
}
