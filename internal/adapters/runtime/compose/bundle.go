package compose

import (
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/goccy/go-yaml"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.BundleReader = (*Runtime)(nil)

// interpolation matches what Compose substitutes in a value: $NAME and
// ${NAME...}. `$$` is an escaped dollar, matched first so the name after it is
// not read as a variable.
var interpolation = regexp.MustCompile(`\$\$|\$\{?([A-Za-z_][A-Za-z0-9_]*)`)

// ReadBundle reads the Compose files themselves rather than `compose config`'s
// merge of them, because it runs where no Docker is installed.
//
// Values only: Compose interpolates no key and no comment, so a commented-out
// line naming a variable is not a reference to it. An `include` is followed as
// Compose follows it, relative to the file that includes it, while it stays
// inside the bundle; one that does not, such as a remote one, leaves the
// services it adds unknown, and says so. The product is not needed: a Compose
// file names its services as keys.
//
// A service's `environment:` and `env_file:` are its own and what it extends,
// since Compose merges those in: in the same file, or in a `file:` inside the
// bundle. An `extends` whose file leaves the bundle, or whose path Compose
// would interpolate, is not followed. What a followed one interpolates is
// among the variables, and so is what a static env file's values do, unless
// its entry is `format: raw` (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md).
func (r *Runtime) ReadBundle(_, root string, files []string) (ports.BundleFiles, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return ports.BundleFiles{}, domain.ValidationError(err, "cannot read the release at %s", root)
	}
	defer func() { _ = dir.Close() }()

	out := ports.BundleFiles{NamesEnvFiles: true}
	services := map[string]bool{}
	variables := map[string]bool{}
	volumes := map[string]bool{}
	seen := map[string]bool{}
	defs := extendable{dir: dir, files: map[string]map[string]any{}, variables: variables}
	var order []string
	queue := slices.Clone(files)
	for len(queue) > 0 {
		name := path.Clean(filepath.ToSlash(queue[0]))
		queue = queue[1:]
		if seen[name] {
			continue
		}
		seen[name] = true

		raw, err := dir.ReadFile(name)
		if err != nil {
			return ports.BundleFiles{}, domain.ValidationError(err, "cannot read %s", name)
		}
		var doc map[string]any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return ports.BundleFiles{}, domain.ValidationError(err, "%s is not a Compose file", name).
				WithHint("%s", yaml.FormatError(err, false, true))
		}
		defined, _ := doc["services"].(map[string]any)
		for service := range defined {
			services[service] = true
		}
		defs.files[name] = defined
		order = append(order, name)
		if defined, ok := doc["volumes"].(map[string]any); ok {
			for volume := range defined {
				volumes[volume] = true
			}
		}
		included, complete := includes(doc["include"])
		if !complete {
			out.ServicesPartial = true
		}
		for _, inc := range included {
			next := path.Join(path.Dir(name), inc)
			if next == ".." || strings.HasPrefix(next, "../") {
				out.ServicesPartial = true
				continue
			}
			queue = append(queue, next)
		}
		collectVariables(doc, variables)
	}
	for _, name := range order {
		for service := range defs.files[name] {
			// resolve adds to variables, so they are sorted after this loop.
			environment, envFiles, unread, err := defs.resolve(name, service, map[string]bool{})
			if err != nil {
				return ports.BundleFiles{}, err
			}
			if unread && !slices.Contains(out.ExtendsUnread, service) {
				out.ExtendsUnread = append(out.ExtendsUnread, service)
			}
			for _, v := range environment {
				if out.Environment == nil {
					out.Environment = map[string][]string{}
				}
				if !slices.Contains(out.Environment[service], v) {
					out.Environment[service] = append(out.Environment[service], v)
				}
			}
			// A variable read anywhere else names no env file.
			if len(envFiles) > 0 {
				if out.EnvFiles == nil {
					out.EnvFiles = map[string][]ports.EnvFileEntry{}
				}
				out.EnvFiles[service] = append(out.EnvFiles[service], envFiles...)
			}
		}
	}
	for service := range out.Environment {
		slices.Sort(out.Environment[service])
	}
	slices.Sort(out.ExtendsUnread)
	out.Services = slices.Sorted(maps.Keys(services))
	out.Variables = slices.Sorted(maps.Keys(variables))
	out.Volumes = slices.Sorted(maps.Keys(volumes))
	return out, nil
}

// extendable is the services of each file read, by name, and a way to read a
// file that is only extended. variables collects what each service resolved
// interpolates, and what its static env files' values do.
type extendable struct {
	dir       *os.Root
	files     map[string]map[string]any
	variables map[string]bool
}

// resolve is a service's `environment:` names and `env_file:` entries with
// what it extends merged in, as Compose merges them.
//
// unread says an extends on the way could not be followed, so what it would
// have merged in is unknown.
func (e extendable) resolve(file, service string, visiting map[string]bool) (
	environment []string, envFiles []ports.EnvFileEntry, unread bool, err error,
) {
	key := file + "\x00" + service
	if visiting[key] {
		return nil, nil, false, nil
	}
	visiting[key] = true

	services, ok := e.files[file]
	if !ok {
		raw, err := e.dir.ReadFile(file)
		if err != nil {
			return nil, nil, false, domain.ValidationError(err, "cannot read %s, which a service extends", file)
		}
		var doc map[string]any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return nil, nil, false, domain.ValidationError(err, "%s is not a Compose file", file).
				WithHint("%s", yaml.FormatError(err, false, true))
		}
		services, _ = doc["services"].(map[string]any)
		e.files[file] = services
	}
	def, _ := services[service].(map[string]any)
	// Compose merges this service into the one extending it, so what it
	// interpolates reaches the deployment; the rest of a file only extended
	// does not.
	collectVariables(def, e.variables)
	environment = environmentNames(def["environment"])
	envFiles = envFileEntries(def["env_file"], file, e.dir, e.variables)

	base, baseFile := "", file
	switch ext := def["extends"].(type) {
	case string:
		base = ext
	case map[string]any:
		base, _ = ext["service"].(string)
		if f, ok := ext["file"].(string); ok {
			next := path.Join(path.Dir(file), f)
			if strings.Contains(f, "$") || next == ".." || strings.HasPrefix(next, "../") || path.IsAbs(f) {
				return environment, envFiles, true, nil
			}
			baseFile = next
		}
	}
	if base == "" {
		return environment, envFiles, false, nil
	}
	inherited, inheritedFiles, unread, err := e.resolve(baseFile, base, visiting)
	if err != nil {
		return nil, nil, false, err
	}
	for _, v := range inherited {
		if !slices.Contains(environment, v) {
			environment = append(environment, v)
		}
	}
	// Compose merges the target's env files before the service's own, so
	// the service's own come last and win.
	return environment, append(inheritedFiles, envFiles...), unread, nil
}

// envFileEntries is a service's `env_file:` in its spellings: a path, a list
// of paths, or a list of {path, format, required}. A static path inside the
// bundle, relative to the file that names it, is read for the variables it
// sets, since a later env file wins over an earlier one, and, unless the entry
// is `format: raw`, for the variables its values interpolate, into variables.
func envFileEntries(v any, file string, dir *os.Root, variables map[string]bool) []ports.EnvFileEntry {
	var items []any
	switch e := v.(type) {
	case string:
		items = []any{e}
	case []any:
		items = e
	}
	var out []ports.EnvFileEntry
	for _, item := range items {
		var entry ports.EnvFileEntry
		pathValue := item
		if long, ok := item.(map[string]any); ok {
			pathValue = long["path"]
			entry.Raw = long["format"] == "raw"
			entry.Optional = long["required"] == false || long["required"] == "false"
		}
		entry.Path, _ = pathValue.(string)
		named := map[string]bool{}
		collectVariables(pathValue, named)
		entry.Variables = slices.Sorted(maps.Keys(named))
		var values []string
		entry.Names, values, entry.Read = staticEnvFile(entry.Path, file, dir)
		if !entry.Raw {
			for _, value := range values {
				collectVariables(value, variables)
			}
		}
		out = append(out, entry)
	}
	return out
}

// staticEnvFile is the variables an env file sets, and the values Compose
// would interpolate, read when its path is static and inside the bundle; a
// file Compose refuses is not read either. It parses statements as Compose
// does, measured on Compose 5.7.1 (#620). Space and `#` comments come between
// statements. A name, of letters, digits and `_.-[]` after an optional
// `export`, ends at `=` or `:`, or at a newline as a bare NAME. A quoted value
// may span lines, a backslash escaping the next character, and the line goes
// on after it as the next statement. An unquoted one ends at the line, or at a
// space and a `#`. A single-quoted value is literal. Inside a double-quoted
// one `\$` is a literal dollar, written `$$` as collectVariables reads one,
// and another escape keeps its backslash, so it joins no `$` to a name.
func staticEnvFile(p, file string, dir *os.Root) (names, values []string, ok bool) {
	if p == "" || strings.Contains(p, "$") || path.IsAbs(p) {
		return nil, nil, false
	}
	next := path.Join(path.Dir(file), p)
	if next == ".." || strings.HasPrefix(next, "../") {
		return nil, nil, false
	}
	raw, err := dir.ReadFile(next)
	if err != nil {
		return nil, nil, false
	}
	blank := func(r rune) bool { return r != '\n' && unicode.IsSpace(r) }
	for src := string(raw); ; {
		if src = strings.TrimLeftFunc(src, unicode.IsSpace); strings.HasPrefix(src, "#") {
			_, src, _ = strings.Cut(src, "\n")
			continue
		}
		if rest, cut := strings.CutPrefix(src, "export"); cut && strings.IndexFunc(rest, unicode.IsSpace) == 0 {
			src = rest
		}
		end := strings.IndexFunc(src, func(r rune) bool {
			return !blank(r) && !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune("_.-[]", r)
		})
		if end < 0 {
			break // the end, or a bare name ending the file: Compose sets it as the empty name's value
		}
		name := strings.TrimSpace(src[:end])
		if !strings.ContainsRune("=:\n", rune(src[end])) || strings.ContainsFunc(name, unicode.IsSpace) {
			return nil, nil, false
		}
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
		value := strings.TrimLeftFunc(src[end+1:], blank)
		switch {
		case src[end] == '\n':
			src = src[end+1:]
		case value == "" || value[0] != '"' && value[0] != '\'':
			value, src, _ = strings.Cut(value, "\n")
			value, _, _ = strings.Cut(value, " #")
			values = append(values, value)
		default:
			var text strings.Builder
			i := 1
			for ; i < len(value) && value[i] != value[0]; i++ {
				if value[i] == '\\' && i+1 < len(value) {
					i++
					if value[i] == '$' {
						text.WriteByte('$')
					} else {
						text.WriteByte('\\')
					}
				}
				text.WriteByte(value[i])
			}
			if i == len(value) {
				return nil, nil, false
			}
			if value[0] == '"' {
				values = append(values, text.String())
			}
			src = value[i+1:]
		}
	}
	slices.Sort(names)
	return names, values, true
}

// environmentNames is the variables a service's `environment:` sets, in its
// map spelling and its list one, `NAME=value` or a bare `NAME`.
func environmentNames(v any) []string {
	var out []string
	switch env := v.(type) {
	case map[string]any:
		for name := range env {
			out = append(out, name)
		}
	case []any:
		for _, entry := range env {
			if s, ok := entry.(string); ok {
				name, _, _ := strings.Cut(s, "=")
				out = append(out, name)
			}
		}
	}
	slices.Sort(out)
	return out
}

// includes returns the bundle-relative paths an `include` names, in its short
// and long spellings, and whether that is all of them: a remote or absolute
// one, one Compose would interpolate first, or a shape this does not know, is
// not followed.
func includes(v any) ([]string, bool) {
	if v == nil {
		return nil, true
	}
	entries, ok := v.([]any)
	if !ok {
		return nil, false
	}
	var out []string
	complete := true
	add := func(p any) {
		s, ok := p.(string)
		if !ok || path.IsAbs(s) || strings.Contains(s, "://") || strings.HasPrefix(s, "git@") ||
			strings.Contains(s, "$") {
			complete = false
			return
		}
		out = append(out, s)
	}
	for _, e := range entries {
		switch t := e.(type) {
		case string:
			add(t)
		case map[string]any:
			if paths, ok := t["path"].([]any); ok {
				for _, p := range paths {
					add(p)
				}
			} else {
				add(t["path"])
			}
		default:
			complete = false
		}
	}
	return out, complete
}

func collectVariables(v any, into map[string]bool) {
	switch t := v.(type) {
	case string:
		for _, m := range interpolation.FindAllStringSubmatch(t, -1) {
			if m[1] != "" {
				into[m[1]] = true
			}
		}
	case map[string]any:
		for _, e := range t {
			collectVariables(e, into)
		}
	case []any:
		for _, e := range t {
			collectVariables(e, into)
		}
	}
}
