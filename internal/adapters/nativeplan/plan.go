// Package nativeplan is the service plan a native runtime converges its
// service manager to (RFC 0074 §5.2, §5.4): the release's service files read,
// overlaid and validated, the order the services start in, a digest of each
// one's definition, and the convergence that restarts only what changed.
//
// Only the native adapters import it, launchd's now and SCM's later: there is
// no public `native` runtime (decision 6). What differs between them, the
// identity a service names and whether an `env` secret can reach it, is the
// adapter's to say through Rules.
package nativeplan

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Rules is what one adapter makes of a service file.
type Rules struct {
	// RequireUser refuses a service that names no user: under launchd a
	// service runs as the user it declares, never as root by default (RFC
	// 0074 §4; .telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, the defaults).
	RequireUser bool

	// EnvSecrets says the adapter can deliver an `env` secret (RFC 0064).
	// launchd cannot in v1 (decision 15).
	EnvSecrets bool

	// Floor is the oldest manager that reads the adapter's files.
	Floor string

	// Windows says the adapter's services run on Windows, on every host
	// that reads its files: working_dir is a Windows path, and a release
	// program is asked for no execute bit, which Windows does not keep.
	Windows bool
}

// File is one service file: the name it is reported by, and its bytes.
type File struct {
	Name string
	Data []byte
}

// Program is what a service runs: a file of a payload, by the `images` key
// that pins it, or a file of the release.
type Program struct {
	Image   string `yaml:"image" json:"image,omitempty"`
	Path    string `yaml:"path" json:"path,omitempty"`
	Release string `yaml:"release" json:"release,omitempty"`
}

// Service is one service as its files declare it once they are overlaid,
// before any value is interpolated.
type Service struct {
	Name    string
	Program Program
	Args    []string
	// WorkingDir is an absolute path on the host, or empty for the
	// program's own root.
	WorkingDir  string
	Environment map[string]string
	User        string
	Group       string
	DependsOn   []string
	Restart     string
	StopTimeout time.Duration
	Health      []domain.HealthCheck
	OneShot     bool
}

// Plan is a release's services, validated, and the order they start in.
type Plan struct {
	Services map[string]Service
	rules    Rules
	start    []string
	// images is every image a file names, before a later file's program
	// replaces an earlier one's, sorted.
	images []string
}

// Start is the services `Up` starts, in the order it starts them: each after
// every service it depends on, ties broken by name. A one-shot service is not
// among them, since `Up` never starts one.
func (p Plan) Start() []string { return slices.Clone(p.start) }

// Stop is Start reversed: each service stops before what it depends on.
func (p Plan) Stop() []string {
	out := slices.Clone(p.start)
	slices.Reverse(out)
	return out
}

// entry is one file's declaration of a service. A pointer is a field the file
// sets, so a later file overlays only what it writes.
type entry struct {
	Program     *Program              `yaml:"program"`
	Args        *[]string             `yaml:"args"`
	WorkingDir  *string               `yaml:"working_dir"`
	Environment map[string]string     `yaml:"environment"`
	User        *string               `yaml:"user"`
	Group       *string               `yaml:"group"`
	DependsOn   []string              `yaml:"depends_on"`
	Restart     *string               `yaml:"restart"`
	StopTimeout *domain.Duration      `yaml:"stop_timeout"`
	Health      *[]domain.HealthCheck `yaml:"health"`
	OneShot     *bool                 `yaml:"oneshot"`
}

// overlay applies a later file's declaration, as a Compose override merges:
// `environment` by key, `depends_on` united, and every other field it sets
// replacing the earlier one (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, the overlay).
func (e *entry) overlay(later *entry) {
	if later.Program != nil {
		e.Program = later.Program
	}
	if later.Args != nil {
		e.Args = later.Args
	}
	if later.WorkingDir != nil {
		e.WorkingDir = later.WorkingDir
	}
	if len(later.Environment) > 0 && e.Environment == nil {
		e.Environment = map[string]string{}
	}
	maps.Copy(e.Environment, later.Environment)
	if later.User != nil {
		e.User = later.User
	}
	if later.Group != nil {
		e.Group = later.Group
	}
	for _, d := range later.DependsOn {
		if !slices.Contains(e.DependsOn, d) {
			e.DependsOn = append(e.DependsOn, d)
		}
	}
	if later.Restart != nil {
		e.Restart = later.Restart
	}
	if later.StopTimeout != nil {
		e.StopTimeout = later.StopTimeout
	}
	if later.Health != nil {
		e.Health = later.Health
	}
	if later.OneShot != nil {
		e.OneShot = later.OneShot
	}
}

func (e *entry) service(name string) Service {
	s := Service{Name: name, Environment: e.Environment, DependsOn: e.DependsOn}
	if e.Program != nil {
		s.Program = *e.Program
	}
	if e.Args != nil {
		s.Args = *e.Args
	}
	if e.WorkingDir != nil {
		s.WorkingDir = *e.WorkingDir
	}
	if e.User != nil {
		s.User = *e.User
	}
	if e.Group != nil {
		s.Group = *e.Group
	}
	if e.StopTimeout != nil {
		s.StopTimeout = e.StopTimeout.Duration()
	}
	if e.Health != nil {
		s.Health = *e.Health
	}
	if e.OneShot != nil {
		s.OneShot = *e.OneShot
	}
	switch {
	case e.Restart != nil:
		s.Restart = *e.Restart
	case s.OneShot:
		s.Restart = "no"
	default:
		// The kill switch in §5.2's example declares none, and launchd
		// keeps it alive (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, the defaults).
		s.Restart = "on-failure"
	}
	return s
}

// decodeOne decodes a file's one YAML document strictly. A second document
// is refused rather than dropped unread, typos and all.
func decodeOne(data []byte, v any) error {
	dec := yaml.NewDecoder(bytes.NewReader(data), yaml.Strict(), yaml.DisallowUnknownField())
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	var rest any
	if err := dec.Decode(&rest); !errors.Is(err, io.EOF) {
		return errors.New("the file holds more than one YAML document")
	}
	return nil
}

// Parse reads service files in the order they layer, overlays them by service
// name and validates the result.
//
// Each file is decoded strictly, so a typo is refused rather than falling back
// to a default. Validation runs once every file is overlaid, since a profile
// may supply what the base file leaves out.
func Parse(files []File, rules Rules) (Plan, error) {
	merged := map[string]*entry{}
	var images []string
	for _, f := range files {
		var doc struct {
			Services map[string]*entry `yaml:"services"`
		}
		if err := decodeOne(f.Data, &doc); err != nil {
			return Plan{}, domain.ValidationError(err, "%s is not a valid service file:\n  %s",
				f.Name, strings.ReplaceAll(strings.TrimRight(yaml.FormatError(err, false, true), "\n"), "\n", "\n  ")).
				WithHint("a service file is a `services:` map; unknown fields are refused, so a typo " +
					"cannot fall back to a default")
		}
		for _, name := range slices.Sorted(maps.Keys(doc.Services)) {
			e := doc.Services[name]
			if e == nil {
				e = &entry{}
			}
			if e.Program != nil && e.Program.Image != "" && !slices.Contains(images, e.Program.Image) {
				images = append(images, e.Program.Image)
			}
			if prev, ok := merged[name]; ok {
				prev.overlay(e)
			} else {
				merged[name] = e
			}
		}
	}

	slices.Sort(images)
	p := Plan{Services: make(map[string]Service, len(merged)), rules: rules, images: images}
	for name, e := range merged {
		p.Services[name] = e.service(name)
	}
	var problems []string
	if len(p.Services) == 0 {
		problems = append(problems, "the files define no service")
	}
	for _, name := range slices.Sorted(maps.Keys(p.Services)) {
		for _, problem := range p.check(p.Services[name]) {
			problems = append(problems, fmt.Sprintf("service %q: %s", name, problem))
		}
	}
	start, cycle := p.order()
	if cycle != nil {
		problems = append(problems, "depends_on forms a cycle: "+strings.Join(cycle, " -> "))
	}
	if len(problems) > 0 {
		names := make([]string, len(files))
		for i, f := range files {
			names[i] = f.Name
		}
		return Plan{}, domain.ValidationError(nil, "the service files %s are not valid:\n  - %s",
			strings.Join(names, ", "), strings.Join(problems, "\n  - "))
	}
	p.start = start
	return p, nil
}

var (
	// serviceName is a runtime's name rule: no dot, so decision 17's
	// `dev.morzer.<installation>.<service>` splits at its dots, and one path
	// segment for a definition's file (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, service names).
	serviceName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	envName     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// check is what is wrong with one service, its dependencies excepted, which
// order judges with the whole graph.
func (p Plan) check(s Service) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	// Every field but `environment` and `args` is literal, judged before any
	// value exists (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, which values are interpolated).
	literal := func(field, value string) bool {
		if strings.Contains(value, "$") {
			add("%s is not interpolated, so it may not hold a $", field)
			return false
		}
		return true
	}

	if !serviceName.MatchString(s.Name) {
		add("a service's name must match %s", serviceName)
	}
	switch prog := s.Program; {
	case prog.Image == "" && prog.Release == "":
		add("program names neither an image nor a release file")
	case prog.Image != "" && prog.Release != "":
		add("program names both an image and a release file; it runs one")
	case prog.Release != "":
		if prog.Path != "" {
			add("program.path goes with program.image; a release file is named by program.release alone")
		}
		if literal("program.release", prog.Release) && !inside(prog.Release) {
			add("program.release must be a path inside the release, slash-separated, with no .., \\, : or NUL")
		}
	default:
		if !domain.ValidImageName(prog.Image) {
			add("program.image %q is not an image name", prog.Image)
		}
		if literal("program.path", prog.Path) && !inside(prog.Path) {
			add("program.path must be a path inside the payload, slash-separated, with no .., \\, : or NUL")
		}
	}
	// The default is the program's own root; one written is the host's,
	// since the release root moves with every release (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, a
	// release program and the release root).
	switch {
	case s.WorkingDir == "" || !literal("working_dir", s.WorkingDir):
	case p.rules.Windows && !windowsDir(s.WorkingDir):
		add(`working_dir must be an absolute Windows path, such as C:\data, clean, with no / or NUL; ` +
			"leave it out for the program's own directory")
	case !p.rules.Windows && (!path.IsAbs(s.WorkingDir) ||
		path.Clean(s.WorkingDir) != s.WorkingDir || strings.ContainsRune(s.WorkingDir, 0)):
		add("working_dir must be an absolute, clean path with no NUL; leave it out for the program's own directory")
	}
	for _, k := range slices.Sorted(maps.Keys(s.Environment)) {
		if !envName.MatchString(k) {
			add("environment names %q, which is not a variable name", k)
		}
	}
	if s.User == "" && p.rules.RequireUser {
		add("user is required: a service runs as the user it names")
	}
	literal("user", s.User)
	literal("group", s.Group)
	switch s.Restart {
	case "on-failure", "always", "no":
	default:
		add("restart must be on-failure, always or no, got %q", s.Restart)
	}
	for i, c := range s.Health {
		field := fmt.Sprintf("health[%d]", i)
		switch c.Type {
		case domain.HealthHTTP:
			if c.URL == "" {
				add("%s.url is required for type %q", field, c.Type)
			}
			literal(field+".url", c.URL)
		case domain.HealthTCP:
			if c.Address == "" {
				add("%s.address is required for type %q", field, c.Type)
			} else if literal(field+".address", c.Address) {
				// The prober dials it as written, so with no port it
				// could never pass.
				if _, port, err := net.SplitHostPort(c.Address); err != nil || port == "" {
					add("%s.address must be host:port, got %q", field, c.Address)
				}
			}
		case domain.HealthCommand:
			// Its environment is the hook ABI's, which needs the
			// operation (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, per-service command checks).
			add("%s is a command check, which a service file does not take; use http or tcp, or "+
				"declare it in the manifest's health.checks", field)
		case "":
			add("%s.type is required (%q or %q)", field, domain.HealthHTTP, domain.HealthTCP)
		default:
			add("%s.type %q is not a check type", field, c.Type)
		}
	}
	for _, d := range s.DependsOn {
		other, ok := p.Services[d]
		switch {
		case d == s.Name:
			add("depends_on names the service itself")
		case !ok:
			add("depends_on names %q, which no file defines", d)
		case other.OneShot:
			add("depends_on names %q, a one-shot task, which nothing starts before this service", d)
		}
	}
	// `Up` never starts a one-shot task, so nothing would act on these
	// (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, one-shot rules).
	if s.OneShot {
		if s.Restart != "no" {
			add("a one-shot task is never restarted, so restart must be no or left out")
		}
		if len(s.Health) > 0 || len(s.DependsOn) > 0 {
			add("a one-shot task runs on its own, so it takes no health and no depends_on")
		}
	}
	return problems
}

// inside reports whether p names a path inside its root: relative,
// slash-separated, and never leaving it. Judged with `path`, not `filepath`,
// so a file reads the same on every host, and `\` and `:` are refused on all
// of them, as is a NUL, which no host can open.
func inside(p string) bool {
	clean := path.Clean(p)
	return p != "" && !path.IsAbs(p) && !strings.ContainsAny(p, "\\:\x00") &&
		clean != "." && clean != ".." && !strings.HasPrefix(clean, "../")
}

// order is the start order, or a cycle among the services `Up` starts.
//
// Each service is placed once everything it depends on is, the smallest name
// first among those ready, so the order is the same on every run. A service
// left unplaced depends on another left unplaced, so following those leads
// round a cycle, which is what is reported.
func (p Plan) order() ([]string, []string) {
	var pending []string
	for _, name := range slices.Sorted(maps.Keys(p.Services)) {
		if !p.Services[name].OneShot {
			pending = append(pending, name)
		}
	}
	// Edges check refuses (an unknown name, itself, a one-shot) are left
	// out here, so each problem is reported once.
	deps := func(name string) []string {
		var out []string
		for _, d := range p.Services[name].DependsOn {
			if other, ok := p.Services[d]; ok && d != name && !other.OneShot {
				out = append(out, d)
			}
		}
		return out
	}
	var placed []string
	for len(pending) > 0 {
		i := slices.IndexFunc(pending, func(name string) bool {
			for _, d := range deps(name) {
				if !slices.Contains(placed, d) {
					return false
				}
			}
			return true
		})
		if i < 0 {
			var walk []string
			at := pending[0]
			for !slices.Contains(walk, at) {
				walk = append(walk, at)
				for _, d := range deps(at) {
					if !slices.Contains(placed, d) {
						at = d
						break
					}
				}
			}
			cycle := walk[slices.Index(walk, at):]
			return nil, append(cycle, at)
		}
		placed = append(placed, pending[i])
		pending = slices.Delete(pending, i, i+1)
	}
	return placed, nil
}

// Located is where a program is on the host: its path, the root it is in,
// which is its default working directory, and the digest that names its bytes.
type Located struct {
	Path   string
	Dir    string
	Digest string
}

// Locate finds a program on the host. The adapter answers it from the payload
// store for an image, and for a release file from the copy it keeps keyed by
// the file's digest, never from the release root (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, a release
// program and the release root).
type Locate func(Program) (Located, error)

// Definition is a service as its service manager is given it.
type Definition struct {
	Service     string
	Program     string
	Args        []string
	WorkingDir  string
	Environment map[string]string
	User        string
	Group       string
	Restart     string
	StopTimeout time.Duration

	// DependsOn is what the service depends on, which the manager records
	// so that once a release no longer declares the service it is removed
	// before what it depended on (§5.4). It is not in Digest: a change of
	// order restarts nothing.
	DependsOn []string

	// AtBoot is whether the service manager starts the service by itself at
	// boot: one that reads no rendered secret, declares no depends_on and is
	// not a one-shot task. The boot job's Up starts every other, in order,
	// once it has rendered (decisions 20 and 28). It is not in Digest: a
	// service that changes kind is rewritten, which may move its definition,
	// and keeps running.
	AtBoot bool

	// Digest is the SHA-256 of what decision 4 compares: the program, by
	// the digest of its bytes, and the values the service is run with. The
	// program's path on the host is not in it, so a definition does not
	// change because the release it came from did (§5.4).
	Digest string
}

// Resolve is the plan's services as their service manager runs them, given
// the values the files interpolate and the services that read a secret.
func (p Plan) Resolve(cfg ports.RuntimeConfig, locate Locate) (map[string]Definition, error) {
	out := make(map[string]Definition, len(p.Services))
	for _, name := range slices.Sorted(maps.Keys(p.Services)) {
		s := p.Services[name]
		atBoot := !s.OneShot && len(s.DependsOn) == 0 && !cfg.ReadsSecret(name)
		def, err := p.resolve(s, cfg.Env, locate, atBoot)
		if err != nil {
			return nil, err
		}
		out[name] = def
	}
	return out, nil
}

func (p Plan) resolve(s Service, env map[string]string, locate Locate, atBoot bool) (Definition, error) {
	lookup := func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	}
	def := Definition{
		Service: s.Name, User: s.User, Group: s.Group, Restart: s.Restart, StopTimeout: s.StopTimeout,
		DependsOn: slices.Clone(s.DependsOn), AtBoot: atBoot,
	}
	for i, a := range s.Args {
		v, err := expand(a, lookup)
		if err != nil {
			return Definition{}, domain.ValidationError(err, "service %q: args[%d]: %v", s.Name, i, err)
		}
		def.Args = append(def.Args, v)
	}
	if len(s.Environment) > 0 {
		def.Environment = make(map[string]string, len(s.Environment))
	}
	for k, raw := range s.Environment {
		v, err := expand(raw, lookup)
		if err != nil {
			return Definition{}, domain.ValidationError(err, "service %q: environment %s: %v", s.Name, k, err)
		}
		def.Environment[k] = v
	}
	at, err := locate(s.Program)
	if err != nil {
		return Definition{}, err
	}
	def.Program, def.WorkingDir = at.Path, s.WorkingDir
	if def.WorkingDir == "" {
		def.WorkingDir = at.Dir
	}

	canonical, err := json.Marshal(struct {
		Program       Program           `json:"program"`
		ProgramDigest string            `json:"program_digest"`
		Args          []string          `json:"args"`
		WorkingDir    string            `json:"working_dir"`
		Environment   map[string]string `json:"environment"`
		User          string            `json:"user"`
		Group         string            `json:"group"`
		Restart       string            `json:"restart"`
		StopTimeout   time.Duration     `json:"stop_timeout"`
	}{s.Program, at.Digest, def.Args, s.WorkingDir, def.Environment, s.User, s.Group, s.Restart, s.StopTimeout})
	if err != nil {
		return Definition{}, domain.Internal(err, "cannot encode service %q's definition", s.Name)
	}
	sum := sha256.Sum256(canonical)
	def.Digest = "sha256:" + hex.EncodeToString(sum[:])
	return def, nil
}

// expand interpolates s as Compose does, from lookup: `$$` is a dollar,
// `$NAME` and `${NAME}` the variable's value, `${NAME:-d}` d when it is unset
// or empty, and `${NAME-d}` d when it is unset. An unset variable with no
// default is refused rather than read as empty, and so is any other form
// (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, which values are interpolated).
func expand(s string, lookup func(string) (string, bool)) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '$' {
			b.WriteByte(s[i])
			i++
			continue
		}
		if strings.HasPrefix(s[i:], "$$") {
			b.WriteByte('$')
			i += 2
			continue
		}
		var name, rest string
		if strings.HasPrefix(s[i:], "${") {
			end := strings.IndexByte(s[i:], '}')
			if end < 0 {
				return "", fmt.Errorf("%q opens ${ and never closes it", s)
			}
			body := s[i+2 : i+end]
			name = body[:nameLength(body)]
			rest = body[len(name):]
			i += end + 1
		} else {
			name = s[i+1 : i+1+nameLength(s[i+1:])]
			i += 1 + len(name)
		}
		if name == "" {
			return "", fmt.Errorf("%q has a $ that names no variable; write $$ for a dollar", s)
		}
		value, set := lookup(name)
		switch {
		case rest == "":
			if !set {
				return "", fmt.Errorf("%q reads %s, which is not set, and gives no default", s, name)
			}
		case strings.HasPrefix(rest, ":-") || strings.HasPrefix(rest, "-"):
			def := strings.TrimPrefix(strings.TrimPrefix(rest, ":"), "-")
			if strings.Contains(def, "$") {
				return "", fmt.Errorf("%q has a default that reads a variable, which a service file does not take", s)
			}
			if !set || (value == "" && strings.HasPrefix(rest, ":")) {
				value = def
			}
		default:
			return "", fmt.Errorf("%q writes ${%s%s}, a form a service file does not take; "+
				"use ${%s}, ${%s:-default} or ${%s-default}", s, name, rest, name, name, name)
		}
		b.WriteString(value)
	}
	return b.String(), nil
}

// nameLength is how much of s, from its start, is a variable's name.
func nameLength(s string) int {
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter := c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
		if !letter && (i == 0 || c < '0' || c > '9') {
			return i
		}
	}
	return len(s)
}

// windowsDir says p is an absolute Windows path as one spelling has it: a
// drive letter and its root, then names that are neither . nor .., with no
// character a Windows name cannot hold, and no / (RFC 0074 p6, review).
func windowsDir(p string) bool {
	if len(p) < 3 || p[0]|0x20 < 'a' || p[0]|0x20 > 'z' || p[1] != ':' || p[2] != '\\' {
		return false
	}
	if len(p) == 3 {
		return true
	}
	for _, name := range strings.Split(p[3:], `\`) {
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/:*?\"<>|") ||
			strings.ContainsFunc(name, func(r rune) bool { return r < ' ' }) {
			return false
		}
	}
	return true
}
