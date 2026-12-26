// Package compose implements ports.Runtime over the `docker compose` CLI.
//
// Parsing and running are treated as different problems. Everything that
// mutates goes through the binary, because reimplementing Compose's
// orchestration would be exactly the "reimplement rather than coordinate"
// mistake the design forbids. Where a machine-readable format exists
// (`--format json`), it is used: parsing human-readable output is a bug
// waiting for the next release of the tool.
package compose

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/ports"
)

// Name is the provider name a manifest selects with providers.runtime.name.
const Name = "compose"

// Runtime is the Compose adapter.
type Runtime struct {
	runner exec.Runner

	// docker is the base command. `docker compose` (the plugin) is the
	// only supported form: standalone docker-compose v1 is end-of-life and
	// its behaviour differs in ways that would need a second code path.
	docker string

	// onLine forwards subprocess output to the live view. Set by the
	// lifecycle layer for the step it is running.
	onLine func(exec.Line)

	// redact is the secret list handed to every subprocess.
	redact []string

	// helperImage is the container a volume's contents are read and
	// written through. Empty means DefaultHelperImage.
	helperImage string

	// relayFor is the installation an ingest's relay is labelled with;
	// empty means no relay (see WithRelay). relayWait spaces its check's
	// tries.
	relayFor  string
	relayWait time.Duration
}

// New returns a Compose runtime.
func New(runner exec.Runner, opts ...Option) *Runtime {
	r := &Runtime{runner: runner, docker: "docker"}
	for _, o := range opts {
		o(r)
	}
	return r
}

type Option func(*Runtime)

// WithOutputSink forwards subprocess output.
func WithOutputSink(fn func(exec.Line)) Option {
	return func(r *Runtime) { r.onLine = fn }
}

// WithRedaction registers values to scrub from output and errors.
func WithRedaction(values []string) Option {
	return func(r *Runtime) { r.redact = values }
}

var (
	_ ports.Runtime        = (*Runtime)(nil)
	_ ports.OptionResolver = (*Runtime)(nil)
)

// args builds a `docker compose` invocation for a project.
//
// The project name and every file are passed explicitly on each call rather
// than relying on the working directory or COMPOSE_PROJECT_NAME. Implicit
// project selection is how a command ends up acting on the wrong deployment.
func (r *Runtime) args(cfg ports.RuntimeConfig, rest ...string) []string {
	argv := []string{r.docker, "compose"}
	if p := r.project(cfg); p != "" {
		argv = append(argv, "--project-name", p)
	}
	if cfg.WorkingDir != "" {
		argv = append(argv, "--project-directory", cfg.WorkingDir)
	}
	for _, f := range cfg.Files {
		argv = append(argv, "--file", f)
	}
	for _, p := range cfg.Profiles {
		argv = append(argv, "--profile", p)
	}
	return append(argv, rest...)
}

func (r *Runtime) command(cfg ports.RuntimeConfig, timeout time.Duration, argv ...string) exec.Command {
	return exec.Command{
		Argv: argv,
		Dir:  cfg.WorkingDir,
		// Filtered, not inherited: a declared parameter is the only
		// way an operator value reaches a Compose file. See
		// exec.FilteredEnv.
		Env:           exec.FilteredEnv(exec.PassthroughEnv, envFor(cfg, argv)),
		Timeout:       timeout,
		Redact:        r.redact,
		OnLine:        r.onLine,
		CaptureOutput: true,
	}
}

// onExisting are the subcommands that act on containers that already exist.
// None of them needs an env file's values, which a container has had since
// it was created.
var onExisting = map[string]bool{
	"stop": true, "down": true, "start": true, "restart": true,
	"ps": true, "logs": true, "exec": true,
}

// envFor is the environment of the compose invocation argv: cfg.Env, except
// that for a subcommand in onExisting each env file that is missing is named
// as the null device. An env file lives on tmpfs (RFC 0064), so after a
// reboot it is gone until an apply renders it again, and an older Compose
// may load it for any of those subcommands and fail (#616). Every other
// subcommand keeps the path: up and run would create a container without its
// secrets, and config would describe one.
func envFor(cfg ports.RuntimeConfig, argv []string) map[string]string {
	if !onExisting[subcommand(argv)] {
		return cfg.Env
	}
	missing := map[string]bool{}
	for _, path := range cfg.EnvFiles {
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			missing[path] = true
		}
	}
	if len(missing) == 0 {
		return cfg.Env
	}
	env := maps.Clone(cfg.Env)
	for name, value := range env {
		if missing[value] {
			env[name] = os.DevNull
		}
	}
	return env
}

// subcommand is the compose subcommand of argv as args builds it: the first
// word after `docker compose` that is neither a flag nor the value of one of
// the flags args adds.
func subcommand(argv []string) string {
	for i := 2; i < len(argv); i++ {
		switch {
		case slices.Contains([]string{"--project-name", "--project-directory", "--file", "--profile"}, argv[i]):
			i++
		case strings.HasPrefix(argv[i], "-"):
		default:
			return argv[i]
		}
	}
	return ""
}

// Name is the key a manifest declares this runtime under.
//
// The literal lives here rather than above `internal/adapters` deliberately:
// this is the layer that is allowed to know a runtime's name, and the whole
// point of the port method is that nothing higher up has to.
func (r *Runtime) Name() string { return "compose" }

// Platforms is both a manager is built for: Compose runs on Linux, and on a
// Mac through Docker Desktop (RFC 0055).
func (r *Runtime) Platforms() []domain.Platform {
	return []domain.Platform{domain.PlatformLinux, domain.PlatformDarwin}
}

// EnvFileLine writes VAR="value" with a backslash, a quote and a dollar
// escaped. Unquoted, Compose interpolates `$` in an env file's value, and a
// single-quoted value cannot hold a `'` (.telltale/specs/0064-a-secret-delivered-as-an-environment-variable/phases/p1.yaml, step 0).
func (r *Runtime) EnvFileLine(variable, value string) string {
	return variable + `="` + envFileEscaper.Replace(value) + `"`
}

var envFileEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`)

var _ ports.EngineUnitNamer = (*Runtime)(nil)

// EngineUnit is the Docker daemon's systemd unit, which the manager's units
// require. In a user's own manager it names rootless Docker's unit, which has
// the same name (.telltale/logs/quadlet-adapter.md, U3).
func (r *Runtime) EngineUnit() string { return "docker.service" }

// OptionProject is the manifest option naming this deployment's Compose
// project -- the namespace containers, networks and volumes are created in.
//
// Declared here because this is the layer that knows what a project is. The
// manager carries the option and bounds its shape; it does not know that
// `project` means anything, and a manager that did would be branching on a
// runtime's name to find out (RFC 0023 decision 7).
const OptionProject = "project"

// project resolves the Compose project name for a configuration.
//
// The option when the vendor set one, the product name otherwise. The fallback
// lives here rather than in the manifest's defaults, where it used to: filling
// it in up there made every release carry a project whether or not it had asked
// for one, and a release on the `runtimes:` spelling inherited it from a field
// on the deprecated block.
//
// It is the namespace durable things are created in, so changing it between
// releases points a deployment at different volumes. That is the manager's
// refusal to make, not this adapter's -- the installation records what it was
// created with.
func (r *Runtime) project(cfg ports.RuntimeConfig) string {
	if p := cfg.Options[OptionProject]; p != "" {
		return p
	}
	return cfg.Product
}

// ResolveOptions reports the options as this runtime will read them.
//
// One default to fill in, and it is the one that matters: an absent `project`
// means the product name, so a release that writes that name out in full is
// declaring what was already in force rather than renaming anything. The
// manager compares these rather than the declared map, which is what lets it
// tell those two apart (ports.OptionResolver).
//
// Everything else is copied through untouched, including keys this runtime does
// not understand. They are still compared, and Validate is where an unknown one
// is refused -- dropping it here would turn "this release changed a setting you
// cannot see" into silence.
func (r *Runtime) ResolveOptions(cfg ports.RuntimeConfig) map[string]string {
	resolved := make(map[string]string, len(cfg.Options)+1)
	maps.Copy(resolved, cfg.Options)
	resolved[OptionProject] = r.project(cfg)
	return resolved
}

// checkOptions refuses a manifest option this runtime has never heard of.
//
// The manager cannot make this refusal -- it has no list, and building one up
// there would be the layer above the adapters holding a catalogue of what each
// runtime understands. So an unknown key survives until here, and here it
// stops, from Validate: the path `apply`, `doctor` and `release verify
// --render-check` all run before anything is deployed.
//
// Refused rather than ignored, because ignoring fails silently and expensively.
// A vendor who mistypes `project` deploys under the product name instead of the
// one they chose, and Compose creates a fresh set of volumes for it without
// complaint -- the same rename this whole wave exists to stop.
func checkOptions(options map[string]string) error {
	known := map[string]bool{OptionProject: true}

	unknown := make([]string, 0, len(options))
	for key := range options {
		if !known[key] {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)

	names := slices.Sorted(maps.Keys(known))

	return domain.ValidationError(nil,
		"this release sets runtime options the compose runtime does not know: %s",
		strings.Join(unknown, ", ")).
		WithHint("it understands: %s", strings.Join(names, ", "))
}

// HookVars is this runtime's contribution to the hook ABI.
//
// One variable, and the same one vendors' hooks have always read. It is
// supplied rather than core because a project is Compose's own idea: under a
// runtime that has none, the variable is absent rather than empty, which a hook
// can test for (RFC 0023 §2.2).
func (r *Runtime) HookVars(cfg ports.RuntimeConfig) map[string]string {
	p := r.project(cfg)
	if p == "" {
		return nil
	}
	return map[string]string{"COMPOSE_PROJECT": p}
}

// RequiredTools names what has to be on the host before this runtime can do
// anything, in the order an operator should read them.
//
// Both, and the second is not redundant: the daemon and the CLI plugin are
// separately installable and separately versioned, and a host with `docker` but
// no `compose` plugin is a real machine that fails at the first operation with
// an error about an unknown subcommand. They are also two entries in the tool
// catalogue with two different probes, so naming one would check one.
//
// The names are the catalogue's, spelled here because this is the layer allowed
// to know them -- the same argument as Name above.
func (r *Runtime) RequiredTools() []string { return []string{"docker", "compose"} }

// Validate parses and checks the merged configuration without side effects.
//
// `docker compose config` does the merging, interpolation, and schema
// validation that Compose itself will do later, so a configuration error
// surfaces during preflight rather than at the moment containers are being
// started.
func (r *Runtime) Validate(ctx context.Context, cfg ports.RuntimeConfig) (ports.Rendered, error) {
	if err := checkOptions(cfg.Options); err != nil {
		return ports.Rendered{}, err
	}
	cmd := r.command(cfg, 60*time.Second, r.args(cfg, "config", "--format", "json")...)
	// The merged config is data, not progress: streaming it into the live
	// view would flood it with YAML.
	cmd.OnLine = nil

	res, err := r.runner.Run(ctx, cmd)
	if err != nil {
		// Compose's own diagnostic, in the message the step line shows: a
		// variable nothing set was otherwise reported with no cause (#298).
		// Its last line, since Compose prints warnings before the error.
		message := "compose configuration is invalid"
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			if last := lastLine(exitErr.Stderr); last != "" {
				message += ": " + last
			}
		}
		return ports.Rendered{}, wrapExit(err, message,
			"run `docker compose config` against the release to see the full diagnostic")
	}

	services, err := serviceNames(res.Stdout)
	if err != nil {
		return ports.Rendered{}, err
	}
	env, config, err := resolvedEnvironment(res.Stdout, cfg.EnvFileVariables)
	if err != nil {
		return ports.Rendered{}, err
	}
	return ports.Rendered{Config: config, Services: services, Environment: env}, nil
}

// resolvedEnvironment reads each service's environment out of the merged
// configuration, which has inlined every `env_file:` into it, as names and
// digests (RFC 0067 decision 1). The configuration comes back with the value
// of every variable an env file delivers replaced by its fingerprint, so no
// secret leaves this adapter (decision 4); one with nothing delivered comes
// back as Compose printed it.
func resolvedEnvironment(raw string, delivered map[string][]string) (map[string][]ports.ResolvedVariable, []byte, error) {
	var doc map[string]any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, nil, domain.RuntimeError(err, "cannot parse the merged compose configuration")
	}
	secret := map[string]bool{}
	for _, names := range delivered {
		for _, name := range names {
			secret[name] = true
		}
	}
	out := map[string][]ports.ResolvedVariable{}
	services, _ := doc["services"].(map[string]any)
	for service, def := range services {
		svc, _ := def.(map[string]any)
		env, _ := svc["environment"].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(env)) {
			v := ports.ResolvedVariable{Name: name}
			switch value := env[name].(type) {
			case nil:
				// No value of its own: Compose takes the variable from
				// the environment it runs in.
				v.Bare = true
			default:
				// `compose config` prints a value as Compose would read it
				// back, every literal `$` doubled; the container gets one
				// (measured on Compose 5.5.1).
				v.Digest = sha256.Sum256([]byte(strings.ReplaceAll(fmt.Sprint(value), "$$", "$")))
				if secret[name] {
					env[name] = "sha256:" + v.Fingerprint()
				}
			}
			out[service] = append(out[service], v)
		}
	}
	if len(secret) == 0 {
		return out, []byte(raw), nil
	}
	config, err := json.Marshal(doc)
	if err != nil {
		return nil, nil, domain.Internal(err, "cannot re-encode the merged compose configuration")
	}
	return out, config, nil
}

// serviceNames extracts service names from `compose config --format json`.
func serviceNames(raw string) ([]string, error) {
	var doc struct {
		Services map[string]json.RawMessage `json:"services"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, domain.RuntimeError(err, "cannot parse the merged compose configuration")
	}
	// Sorted so plans and diffs are stable between runs.
	return slices.Sorted(maps.Keys(doc.Services)), nil
}

// ServiceImages reads each service's image from the merged configuration.
//
// Naming the services is what reaches a one-shot behind a profile: `compose
// config` leaves out a service whose profile is not active, and includes it
// when it is named, the same way `compose run` starts it. `--profile '*'`
// would reach it too, and answer differently: it keeps a dependency named
// `required: false`, which the run does not start, and passes a closure that
// reaches another inactive profile, which the run refuses. Measured with
// Compose 5.7.1 (#575).
func (r *Runtime) ServiceImages(ctx context.Context, cfg ports.RuntimeConfig, services ...string) (map[string]string, error) {
	argv := append(r.args(cfg, "config", "--format", "json"), services...)
	cmd := r.command(cfg, 60*time.Second, argv...)
	cmd.OnLine = nil

	res, err := r.runner.Run(ctx, cmd)
	if err != nil {
		return nil, wrapExit(err, "cannot read the project's images",
			"run `docker compose config` against the release to see the full diagnostic")
	}
	return parseServiceImages(res.Stdout)
}

var _ ports.DefinitionDrifter = (*Runtime)(nil)

// DefinitionDrift compares each service's declared definition hash, from
// `compose config --hash '*'`, with the `com.docker.compose.config-hash` label
// on its containers, from `compose ps --all` (RFC 0044 §5.4). The hash is what
// `up` compares to decide whether to re-create a container, so a mismatch is
// exactly a service the next `up` would re-create. Measured with Compose 5.5.1.
func (r *Runtime) DefinitionDrift(ctx context.Context, cfg ports.RuntimeConfig) ([]ports.ServiceDefinition, error) {
	cmd := r.command(cfg, 60*time.Second, r.args(cfg, "config", "--hash", "*")...)
	cmd.OnLine = nil
	res, err := r.runner.Run(ctx, cmd)
	if err != nil {
		return nil, wrapExit(err, "cannot read the services' definition hashes",
			"`docker compose config --hash '*'` needs a Compose that supports it")
	}
	declared, err := parseConfigHashes(res.Stdout)
	if err != nil {
		return nil, err
	}

	cmd = r.command(cfg, 60*time.Second, r.args(cfg, "ps", "--all", "--format", "json")...)
	cmd.OnLine = nil
	res, err = r.runner.Run(ctx, cmd)
	if err != nil {
		return nil, wrapExit(err, "cannot read service status",
			"check that the Docker daemon is running: `docker info`")
	}
	entries, err := parsePSEntries(res.Stdout)
	if err != nil {
		return nil, err
	}

	out := make([]ports.ServiceDefinition, 0, len(declared))
	index := make(map[string]int, len(declared))
	for _, d := range declared {
		index[d.Service] = len(out)
		out = append(out, d)
	}
	for _, e := range entries {
		// A `compose run` container carries a hash of its own, and `up`
		// never re-creates it.
		if label(e.Labels, "com.docker.compose.oneoff") == "True" {
			continue
		}
		i, ok := index[e.Service]
		if !ok {
			continue // an orphan, which `up --remove-orphans` handles
		}
		out[i].Running = append(out[i].Running, label(e.Labels, "com.docker.compose.config-hash"))
	}
	return out, nil
}

// parseConfigHashes reads `compose config --hash`'s `<service> <hash>` lines,
// in the order printed.
func parseConfigHashes(raw string) ([]ports.ServiceDefinition, error) {
	var out []ports.ServiceDefinition
	for line := range strings.SplitSeq(strings.TrimSpace(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return nil, domain.RuntimeError(nil, "cannot parse compose config --hash output: %q", line)
		}
		out = append(out, ports.ServiceDefinition{Service: fields[0], Declared: fields[1]})
	}
	return out, nil
}

// label reads one label from `ps`'s comma-separated Labels. A value can itself
// hold commas -- the config_files label lists every file -- so a key is looked
// for only at the start of the string or right after a comma.
func label(labels, key string) string {
	for rest := labels; rest != ""; {
		item, next, _ := strings.Cut(rest, ",")
		if k, v, ok := strings.Cut(item, "="); ok && k == key {
			return v
		}
		rest = next
	}
	return ""
}

// parseServiceImages extracts each service's image from `compose config
// --format json`. A service with no image, one built rather than pulled, is
// reported with an empty reference rather than left out: it is still a service
// the configuration defines, and a name it does not define fails the command
// instead. Measured with Compose 5.5.1.
func parseServiceImages(raw string) (map[string]string, error) {
	var doc struct {
		Services map[string]struct {
			Image string `json:"image"`
		} `json:"services"`
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, domain.RuntimeError(err, "cannot parse the merged compose configuration")
	}
	out := make(map[string]string, len(doc.Services))
	for name, svc := range doc.Services {
		out[name] = svc.Image
	}
	return out, nil
}

// Pull fetches images.
//
// Compose pulls what the merged configuration references, which is what the
// manifest pinned by digest. The image list is passed for the progress
// reporting and for the contract test; Compose resolves the rest itself.
func (r *Runtime) Pull(ctx context.Context, cfg ports.RuntimeConfig, images []string) error {
	// The images the manifest pins, not the ones the Compose file happens to
	// name.
	//
	// `docker compose pull` was what this used to run, and it ignored the
	// argument entirely. The two agree only for as long as every service
	// interpolates a manifest image -- and diverge silently the moment one
	// does not, at which point the release pulls something nobody pinned.
	// The manifest is the authority on what a release consists of.
	if len(images) == 0 {
		return nil
	}

	for _, ref := range images {
		// Already here is already correct: a digest-pinned reference
		// cannot mean different bytes on a second pull, and skipping is
		// what lets a boot-time apply work without a network.
		if present, err := r.HasImage(ctx, ref); err == nil && present {
			continue
		}

		cmd := r.command(cfg, 30*time.Minute, r.docker, "pull", ref)
		if _, err := r.runner.Run(ctx, cmd); err != nil {
			return wrapExit(err, "cannot pull "+domain.ShortImageRef(ref),
				"check registry reachability and credentials; `morzer doctor` tests both")
		}
	}
	return nil
}

// Up converges the project to running.
//
// It is idempotent by construction: Compose reconciles against the declared
// state, so calling Up on a converged project changes nothing.
//
// Named services are waited on alone (#351). Compose's `--wait` also covers the
// dependencies it found running, so one already unhealthy would fail a
// re-create that does not touch it, and the compensation running the same Up.
// The first call starts and converges the dependencies as any `up` does (RFC
// 0050 decision 1); the second re-creates nothing and waits on the names only.
// It prepares no image either: the first did, and `pull_policy: always` pulls
// on every `up`, which is one more call to a registry that can fail. Measured
// with Compose 5.5.1; both flags are in 2.17, as `--wait-timeout` is.
func (r *Runtime) Up(ctx context.Context, cfg ports.RuntimeConfig, opts ports.UpOptions) error {
	var wait []string
	if opts.Wait {
		wait = append(wait, "--wait")
		if opts.WaitTimeout > 0 {
			wait = append(wait, "--wait-timeout", strconv.Itoa(int(opts.WaitTimeout.Seconds())))
		}
	}
	waitNamed := len(wait) > 0 && len(opts.Services) > 0

	// Named services bring up every service on a network they re-create
	// (#476). A Compose that cannot tell brings up what it was named, as it
	// did before.
	services := opts.Services
	if len(services) > 0 {
		if widened, _, err := r.recreating(ctx, cfg, services); err == nil {
			services = widened
		}
	}

	// A container reconnected by hand has none of the aliases or addresses
	// Compose gives its endpoint, and an up that keeps it keeps it so; a
	// re-create puts them back and keeps its anonymous volumes.
	force := opts.ForceRecreate
	if opts.Reconnect && r.reconnect(ctx, cfg, services) {
		force = true
	}

	// A forced re-create of the whole project replaces every container
	// already. One of named services does not re-create what they depend on.
	if !force || len(services) > 0 {
		// `config` of named services is them and what they depend on,
		// under the profiles `up` enables for them.
		scope := func() ([]string, error) { return r.configServices(ctx, cfg, services...) }
		if err := r.recreateLostImageMounts(ctx, cfg, scope, ""); err != nil {
			return err
		}
	}

	argv := r.args(cfg, "up", "--detach")
	if !waitNamed {
		argv = append(argv, wait...)
	}
	if opts.RemoveOrphans {
		argv = append(argv, "--remove-orphans")
	}
	if force {
		argv = append(argv, "--force-recreate")
	}
	argv = append(argv, services...)

	timeout := opts.WaitTimeout
	if timeout > 0 {
		// Give Compose room past its own wait timeout to report the
		// failure, rather than killing it at the same instant and
		// losing the diagnostic.
		timeout += 60 * time.Second
	}

	if err := r.up(ctx, cfg, timeout, argv); err != nil || !waitNamed {
		return err
	}
	argv = r.args(cfg, "up", "--detach", "--no-deps", "--no-build", "--pull", "never")
	argv = append(append(argv, wait...), services...)
	return r.up(ctx, cfg, timeout, argv)
}

func (r *Runtime) up(ctx context.Context, cfg ports.RuntimeConfig, timeout time.Duration, argv []string) error {
	if _, err := r.runner.Run(ctx, r.command(cfg, timeout, argv...)); err != nil {
		// Compose's reason, such as the container that is unhealthy, in
		// the message the step line shows, and not only in the verbose log
		// (#351). Its last line, since Compose prints progress before it.
		message := "cannot start services"
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			if last := lastLine(exitErr.Stderr); last != "" {
				message += ": " + last
			}
		}
		return wrapExit(err, message,
			"run `morzer status` for per-service state, or `docker compose logs` for detail")
	}
	return nil
}

// Down stops the project.
//
// Volumes are removed only when explicitly requested. That flag traces back to
// an operator confirmation at the CLI layer -- nothing in the lifecycle layer
// sets it on its own, because a compensation that deletes application data
// would be worse than the failure it is undoing.
func (r *Runtime) Down(ctx context.Context, cfg ports.RuntimeConfig, opts ports.DownOptions) error {
	argv := r.args(cfg, "down")
	if opts.Volumes {
		argv = append(argv, "--volumes")
	}
	if opts.RemoveOrphans {
		argv = append(argv, "--remove-orphans")
	}
	if opts.Timeout > 0 {
		argv = append(argv, "--timeout", strconv.Itoa(int(opts.Timeout.Seconds())))
	}

	if _, err := r.runner.Run(ctx, r.command(cfg, 10*time.Minute, argv...)); err != nil {
		return wrapExit(err, "cannot stop services", "")
	}
	return nil
}

func (r *Runtime) Restart(ctx context.Context, cfg ports.RuntimeConfig, services []string) error {
	argv := append(r.args(cfg, "restart"), services...)
	if _, err := r.runner.Run(ctx, r.command(cfg, 10*time.Minute, argv...)); err != nil {
		return wrapExit(err, "cannot restart services", "")
	}
	return nil
}

// Stop halts services without removing anything.
//
// `compose stop` rather than `compose down`: down removes containers and
// networks, and the caller here means to put back exactly what it took away.
func (r *Runtime) Stop(ctx context.Context, cfg ports.RuntimeConfig, services []string, timeout time.Duration) error {
	argv := r.args(cfg, "stop")
	if timeout > 0 {
		// Rounded up, never down to zero. Compose takes whole seconds,
		// so a sub-second grace truncates to `--timeout 0` -- which is
		// an immediate SIGKILL, the opposite of the small grace the
		// caller asked for.
		seconds := int(timeout.Seconds())
		if seconds < 1 {
			seconds = 1
		}
		argv = append(argv, "--timeout", strconv.Itoa(seconds))
	}
	argv = append(argv, services...)

	// The subprocess bound has to outlast the grace Compose was given, or
	// the runner kills the CLI mid-stop and the services stay up while the
	// caller is told they were stopped.
	limit := timeout + 5*time.Minute
	if limit < 15*time.Minute {
		limit = 15 * time.Minute
	}

	if _, err := r.runner.Run(ctx, r.command(cfg, limit, argv...)); err != nil {
		return wrapExit(err, "cannot stop services", "")
	}
	return nil
}

// Start starts what Stop halted.
//
// `compose start` and emphatically not `compose up`: up reconciles against the
// declared configuration and will recreate a container whose definition has
// drifted. Resuming a stack after a backup must not be the thing that applies a
// change nobody asked for.
func (r *Runtime) Start(ctx context.Context, cfg ports.RuntimeConfig, services []string) error {
	argv := append(r.args(cfg, "start"), services...)
	if _, err := r.runner.Run(ctx, r.command(cfg, 15*time.Minute, argv...)); err != nil {
		return wrapExit(err, "cannot start services",
			"run `morzer status` for per-service state, or `docker compose logs` for detail")
	}
	return nil
}

// RunOneShot runs a service to completion -- migrations above all.
//
// A non-zero exit is returned as data in ExitResult rather than as an error,
// because the caller decides what it means: a migration exiting 2 means
// "nothing to do" under the hook ABI, not failure.
//
// The services it depends on are started first, as its `depends_on` asks, and
// waited for where it names a condition. With `--no-deps`, which this used to
// pass, a first install ran its migrations before anything had started the
// database they migrate -- migrate runs before start-services -- so a migration
// service could never reach it. Measured with Compose v2: under `--no-deps` a
// dependency is not started and does not resolve; without it, it is started
// and the condition honoured. The cost, measured too: on an update, a
// dependency whose configuration changed is recreated before the migration
// runs rather than by the `up` that follows it, so migrations run against the
// new release's database service. That is the one they prepare.
func (r *Runtime) RunOneShot(ctx context.Context, cfg ports.RuntimeConfig, service string, opts ports.RunOptions) (ports.ExitResult, error) {
	argv := r.args(cfg, "run")
	if opts.Remove {
		argv = append(argv, "--rm")
	}
	for k, v := range opts.Env {
		// Values here come from the hook ABI, never from the secret
		// store: argv is world-readable through /proc.
		argv = append(argv, "--env", k+"="+v)
	}
	for _, m := range opts.Mounts {
		// `run` has only the short --volume syntax, which splits on ':'.
		// A path holding one would mount something else or fail obscurely,
		// so it is refused by name; the default layout has none.
		if strings.Contains(m.Source, ":") || strings.Contains(m.Target, ":") {
			return ports.ExitResult{}, domain.RuntimeError(nil,
				"cannot mount %s into the container: Compose's --volume cannot express a path with ':' in it", m.Source).
				WithHint("install under a root whose path has no ':'")
		}
		volume := m.Source + ":" + m.Target
		if m.ReadOnly {
			volume += ":ro"
		}
		argv = append(argv, "--volume", volume)
	}
	argv = append(argv, service)
	argv = append(argv, opts.Argv...)

	// What the run starts, as `compose config <service>` resolves it, asked
	// once for the image mounts and the cleanup both (#575). Only an answer is
	// kept: a read that failed is asked again rather than failing both.
	var reached []string
	read := false
	closure := func() ([]string, error) {
		if read {
			return reached, nil
		}
		names, err := r.configServices(ctx, cfg, service)
		reached, read = names, err == nil
		return names, err
	}

	// What the run starts first needs its image mounts, as `up` does: a
	// migration runs before start-services.
	if err := r.recreateLostImageMounts(ctx, cfg, closure, service); err != nil {
		return ports.ExitResult{}, err
	}

	cmd, tail := withOutputTail(r.command(cfg, opts.Timeout, argv...))
	// Compose's own progress for the services it starts first -- "Container
	// demo-db-1 Healthy" -- goes to stderr with the container's, and the
	// caller hands that output on as the container's and quotes it in errors.
	// The variable rather than `--progress quiet`: Compose reads it from
	// 2.36, and an older one ignores it, where an unknown flag value would
	// fail the run. Measured with Compose 5.5.1.
	cmd.Env = append(cmd.Env, "COMPOSE_PROGRESS=quiet")
	res, err := r.runner.Run(ctx, cmd)
	// A run of a service the configuration starts starts nothing else: Compose
	// refuses a configuration where such a service needs one it does not
	// start, and leaves out one it names `required: false`. Measured with
	// Compose 5.7.1.
	if opts.Remove && !slices.Contains(opts.Started, service) {
		r.removeCompletedOnDemand(ctx, cfg, service, closure, opts.Started)
	}
	out := ports.ExitResult{
		ExitCode: res.ExitCode,
		Stdout:   res.Stdout,
		Stderr:   res.Stderr,
		Output:   tail.String(),
		Duration: res.Duration,

		Truncated: res.Truncated,
	}

	if err != nil {
		var exitErr *exec.ExitError
		if asExit(err, &exitErr) {
			// The process ran and failed: that is a result.
			out.ExitCode = exitErr.ExitCode
			return out, nil
		}
		return out, wrapExit(err, fmt.Sprintf("cannot run service %q", service), "")
	}
	return out, nil
}

// removeCompletedOnDemand removes what `run --rm` leaves: the containers of
// dependencies it started that have finished. `--rm` removes the one-shot's own
// container and no other, so a task whose service waits on a chain of one-shot
// jobs behind a profile left each of them exited, and `status` drew a healthy
// deployment with a row of failures.
//
// Only the run's own dependencies, its closure as `compose config <service>`
// resolves it, less the services the configuration starts, started when the
// caller knows them, and only a container that exited 0. Anything else is not
// this run's: during an update a migration runs against the new release's
// configuration, and an old release's service it no longer defines must
// survive for a compensation to use. A failed job stays for `docker compose
// logs`, and a service `up` starts is left as `up` would leave it. By
// container name, since `compose rm` does not reach a service whose profile is
// inactive. Best effort: the run has happened, and its result is the caller's
// answer.
func (r *Runtime) removeCompletedOnDemand(
	ctx context.Context, cfg ports.RuntimeConfig, service string, closure func() ([]string, error), started []string,
) {
	log := logging.FromContext(ctx)
	names, err := closure()
	if err != nil {
		log.Warn("cannot read the configuration's services", "error", err)
		return
	}
	// Cloned: the closure's answer is shared with the image mounts' check.
	jobs := slices.DeleteFunc(slices.Clone(names), func(s string) bool { return s == service })
	if len(jobs) == 0 {
		return
	}
	if len(started) == 0 {
		if started, err = r.configServices(ctx, cfg); err != nil {
			log.Warn("cannot read the configuration's services", "error", err)
			return
		}
	}
	jobs = slices.DeleteFunc(jobs, func(s string) bool { return slices.Contains(started, s) })
	if len(jobs) == 0 {
		return
	}

	ps := r.command(cfg, 60*time.Second, r.args(cfg, "ps", "--all", "--format", "json")...)
	ps.OnLine = nil
	res, err := r.runner.Run(ctx, ps)
	if err != nil {
		log.Warn("cannot list the containers a one-shot left", "error", err)
		return
	}
	entries, err := parsePSEntries(res.Stdout)
	if err != nil {
		log.Warn("cannot list the containers a one-shot left", "error", err)
		return
	}

	var done []string
	for _, e := range entries {
		if e.Name != "" && slices.Contains(jobs, e.Service) &&
			strings.EqualFold(e.State, "exited") && e.ExitCode == 0 {
			done = append(done, e.Name)
		}
	}
	if len(done) == 0 {
		return
	}
	// Without -f: a container that started again since `ps` is refused
	// rather than killed.
	rm := r.command(cfg, 60*time.Second, append([]string{r.docker, "rm"}, done...)...)
	rm.OnLine = nil
	if _, err := r.runner.Run(ctx, rm); err != nil {
		log.Warn("cannot remove the completed containers a one-shot left", "containers", done, "error", err)
	}
}

// configServices is the services `compose config` resolves for those named:
// them and what they depend on, under the profiles naming them enables, or,
// named none, every service the configuration starts.
func (r *Runtime) configServices(ctx context.Context, cfg ports.RuntimeConfig, named ...string) ([]string, error) {
	cmd := r.command(cfg, 60*time.Second, append(r.args(cfg, "config", "--format", "json"), named...)...)
	cmd.OnLine = nil
	res, err := r.runner.Run(ctx, cmd)
	if err != nil {
		return nil, err
	}
	return serviceNames(res.Stdout)
}

func (r *Runtime) Exec(ctx context.Context, cfg ports.RuntimeConfig, service string, argv []string) (ports.ExitResult, error) {
	full := append(r.args(cfg, "exec", "--no-TTY", service), argv...)

	cmd, tail := withOutputTail(r.command(cfg, 5*time.Minute, full...))
	res, err := r.runner.Run(ctx, cmd)
	out := ports.ExitResult{
		ExitCode: res.ExitCode,
		Stdout:   res.Stdout,
		Stderr:   res.Stderr,
		Output:   tail.String(),
		Duration: res.Duration,

		Truncated: res.Truncated,
	}
	if err != nil {
		var exitErr *exec.ExitError
		if asExit(err, &exitErr) {
			out.ExitCode = exitErr.ExitCode
			return out, nil
		}
		return out, wrapExit(err, fmt.Sprintf("cannot exec in service %q", service), "")
	}
	return out, nil
}

// outputTailLines bounds ExitResult.Output: a few more lines than any error
// quotes, and never the whole of a chatty run.
const outputTailLines = 10

// outputTail keeps the last lines of a run's two streams, in the order they
// arrived.
//
// Stderr alone is not the tail of what a one-shot said. A Compose older than
// 2.36 writes its own progress there -- "Container demo-migrate-run-1 Created"
// -- before the container starts, whatever RunOneShot asks, so a migration that
// reports its failure on stdout would leave Compose's progress as the last lines
// of stderr. Measured with Compose 5.5.1, before RunOneShot turned it off.
// Blank lines are dropped: one is never the reason a run failed.
type outputTail struct {
	mu    sync.Mutex
	lines []string
}

// withOutputTail returns the command with its output also fed to a tail, and
// the tail. Lines arrive from both stream readers at once, already redacted.
func withOutputTail(cmd exec.Command) (exec.Command, *outputTail) {
	tail := &outputTail{}
	sink := cmd.OnLine
	cmd.OnLine = func(l exec.Line) {
		tail.add(l.Text)
		if sink != nil {
			sink(l)
		}
	}
	return cmd, tail
}

func (t *outputTail) add(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lines = append(t.lines, text)
	if len(t.lines) > outputTailLines {
		t.lines = t.lines[1:]
	}
}

func (t *outputTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, "\n")
}

// psEntry is the shape `docker compose ps --format json` emits, one object per
// line.
type psEntry struct {
	Name     string `json:"Name"`
	Service  string `json:"Service"`
	Image    string `json:"Image"`
	State    string `json:"State"`
	Health   string `json:"Health"`
	ExitCode int    `json:"ExitCode"`
	Status   string `json:"Status"`
	// Labels is every label, comma-separated, as one string.
	Labels string `json:"Labels"`
}

// Status reports the state of every service.
func (r *Runtime) Status(ctx context.Context, cfg ports.RuntimeConfig) ([]ports.ServiceState, error) {
	argv := r.args(cfg, "ps", "--all", "--format", "json")
	cmd := r.command(cfg, 60*time.Second, argv...)
	cmd.OnLine = nil

	res, err := r.runner.Run(ctx, cmd)
	if err != nil {
		return nil, wrapExit(err, "cannot read service status",
			"check that the Docker daemon is running: `docker info`")
	}
	return parsePS(res.Stdout)
}

// decodeJSONLines reads both shapes the docker CLI has emitted across
// versions: a JSON array, and newline-delimited objects.
//
// One reader for every `--format json` this adapter parses. Which shape arrives
// is a property of the tool and not of the command, so two copies of the rule
// would be two places to notice the day a Compose release changes it -- and the
// second copy is how one of them stops being noticed.
func decodeJSONLines[T any](raw, what string) ([]T, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}

	var out []T
	if strings.HasPrefix(raw, "[") {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, domain.RuntimeError(err, "cannot parse %s output", what)
		}
		return out, nil
	}
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry T
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return nil, domain.RuntimeError(err, "cannot parse %s output", what)
		}
		out = append(out, entry)
	}
	return out, nil
}

func parsePSEntries(raw string) ([]psEntry, error) {
	return decodeJSONLines[psEntry](raw, "compose ps")
}

// parsePS reduces the listing to the port's vocabulary.
func parsePS(raw string) ([]ports.ServiceState, error) {
	entries, err := parsePSEntries(raw)
	if err != nil {
		return nil, err
	}

	out := make([]ports.ServiceState, 0, len(entries))
	for _, e := range entries {
		name := e.Service
		if name == "" {
			// A listing that named no service: the container is the
			// only handle there is, so it becomes the name and the
			// Container field stays empty rather than repeating it
			// as an instance the listing never reported.
			name = e.Name
		}
		state := ports.ServiceState{
			Name:     name,
			Image:    e.Image,
			State:    strings.ToLower(e.State),
			Health:   normaliseHealth(e.Health),
			ExitCode: e.ExitCode,
			Status:   e.Status,
		}
		if e.Service != "" {
			state.Container = e.Name
		}
		// `--all` also lists `compose run` containers, and a task run killed
		// before or during its run leaves one, created or exited (#700).
		// It is no service, and counted as one it failed the next start.
		// One still running stays: it may hold a volume a restore writes.
		state.OneOff = label(e.Labels, "com.docker.compose.oneoff") == "True"
		if state.OneOff && !state.OccupiesVolume() {
			continue
		}
		out = append(out, state)
	}
	return out, nil
}

// normaliseHealth maps Docker's health strings onto the port's vocabulary.
// An empty string means no healthcheck is declared, which is distinct from
// unknown -- absence of a probe is not evidence of illness.
func normaliseHealth(s string) ports.ServiceHealth {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "healthy":
		return ports.HealthHealthy
	case "unhealthy":
		return ports.HealthUnhealthy
	case "starting":
		return ports.HealthStarting
	case "":
		return ports.HealthNone
	default:
		return ports.HealthUnknown
	}
}

// Logs streams service logs.
//
// This is the one method that does not go through the shared runner: the
// caller wants a live stream it closes itself, and the runner's model is
// run-to-completion.
func (r *Runtime) Logs(ctx context.Context, cfg ports.RuntimeConfig, opts ports.LogOptions) (io.ReadCloser, error) {
	argv := r.args(cfg, "logs", "--no-color")
	if opts.Timestamps {
		argv = append(argv, "--timestamps")
	}
	if opts.Follow {
		argv = append(argv, "--follow")
	}
	if opts.Tail > 0 {
		argv = append(argv, "--tail", strconv.Itoa(opts.Tail))
	}
	if !opts.Since.IsZero() {
		argv = append(argv, "--since", opts.Since.Format(time.RFC3339))
	}
	argv = append(argv, opts.Services...)

	cfg.Env = envFor(cfg, argv)
	return startStream(ctx, argv, cfg, r.redact)
}

// wrapExit turns an exec error into a runtime domain error, preserving a
// process's own diagnostic rather than replacing it with a generic message.
func wrapExit(err error, message, hint string) error {
	if err == nil {
		return nil
	}
	// An interruption or a preflight failure is already correctly typed;
	// re-wrapping it as a runtime error would send it to the wrong exit
	// code.
	if de := domain.AsError(err); de.Code == domain.CodeInterrupted || de.Code == domain.CodePreflight {
		return err
	}

	e := domain.RuntimeError(err, "%s", message)
	if hint != "" {
		e = e.WithHint("%s", hint)
	}
	return e
}

// HasImage reports whether an image is already in the local store.
//
// `docker image inspect` answers from the daemon's own index without touching
// the network, which is what makes this usable as the pre-flight for an offline
// install: an operator can ask on a connected machine whether a disconnected
// one would come up.
//
// A non-zero exit means absent; anything else means the question could not be
// answered, and saying so beats reporting "absent" for a daemon that is down.
func (r *Runtime) HasImage(ctx context.Context, imageRef string) (bool, error) {
	res, err := r.runner.Run(ctx, exec.Command{
		Argv:          []string{r.docker, "image", "inspect", imageRef},
		Timeout:       30 * time.Second,
		Redact:        r.redact,
		CaptureOutput: true,
	})
	if err == nil {
		return true, nil
	}

	var exitErr *exec.ExitError
	if !asExit(err, &exitErr) {
		return false, domain.RuntimeError(err, "cannot inspect local images")
	}

	stderr := strings.ToLower(res.Stderr + exitErr.Stderr)
	if strings.Contains(stderr, "no such image") || strings.Contains(stderr, "not found") {
		return false, nil
	}
	return false, domain.RuntimeError(err, "cannot inspect %s: %s",
		imageRef, firstLineOrUnreachable(exitErr.Stderr))
}

// RemoveImage removes one name from the local store with `docker image rm`,
// never `-f`.
//
// The exit status cannot tell a refusal from an absent name -- both are 1 -- so
// stderr decides, on the texts RFC 0031 §2.2 measured on Docker 29.7.2. By name
// the refusal is `conflict: unable to remove repository reference` there, and
// `conflict: unable to delete <ref> (must be forced)` on the containerd image
// store a fresh Docker 29 install uses; both end naming the container that is
// using the image. Nothing here removes by image ID, where the text differs.
func (r *Runtime) RemoveImage(ctx context.Context, ref string) error {
	res, err := r.runner.Run(ctx, exec.Command{
		Argv: []string{r.docker, "image", "rm", ref},
		// Deleting the last name deletes the layers no other image holds,
		// and a multi-gigabyte image on a slow disk is not quick.
		Timeout:       5 * time.Minute,
		Redact:        r.redact,
		CaptureOutput: true,
	})
	if err == nil {
		return nil
	}

	var exitErr *exec.ExitError
	if !asExit(err, &exitErr) {
		return domain.RuntimeError(err, "cannot remove %s", ref)
	}

	stderr := res.Stderr + exitErr.Stderr
	switch {
	case strings.Contains(stderr, "conflict: unable to remove repository reference"),
		strings.Contains(stderr, "conflict: unable to delete") &&
			strings.Contains(stderr, "is using its referenced image"):
		return domain.RuntimeError(domain.ErrImageInUse, "a container uses %s", ref)
	case strings.Contains(strings.ToLower(stderr), "no such image"):
		// Removing an alias takes its repository's digest references on
		// the same image with it, so this is the ordinary second half of
		// one prune, not a failure.
		return nil
	}
	return domain.RuntimeError(err, "cannot remove %s: %s", ref, firstLineOrUnreachable(exitErr.Stderr))
}

// ProbeRegistry checks that an image's registry is reachable, without
// transferring any layers.
//
// `docker manifest inspect` fetches only the manifest document, which makes
// this cheap enough for `doctor` to run on every invocation. Distinguishing
// "unreachable" from "unauthorised" matters: the remedies are a network fix
// and a `docker login` respectively.
//
// A pinned reference is probed by its digest alone: given `repo:tag@digest`,
// the CLI fetches the tag and fails once a rebuild has moved it, while the
// pinned image still pulls (#711).
func (r *Runtime) ProbeRegistry(ctx context.Context, imageRef string) error {
	res, err := r.runner.Run(ctx, exec.Command{
		Argv:          []string{r.docker, "manifest", "inspect", domain.DigestRef(imageRef)},
		Timeout:       30 * time.Second,
		Redact:        r.redact,
		CaptureOutput: true,
	})
	if err == nil {
		return nil
	}

	var exitErr *exec.ExitError
	if !asExit(err, &exitErr) {
		return domain.RuntimeError(err, "cannot probe the registry")
	}

	stderr := strings.ToLower(res.Stderr + exitErr.Stderr)
	switch {
	case strings.Contains(stderr, "unauthorized") || strings.Contains(stderr, "authentication required"):
		return domain.RuntimeError(err, "authentication required").
			WithHint("run `docker login <registry>` as the user the manager runs as")
	case strings.Contains(stderr, "manifest unknown") || strings.Contains(stderr, "not found"):
		return domain.RuntimeError(err, "the image does not exist in the registry").
			WithHint("the release may reference a digest that was never published")
	default:
		return domain.RuntimeError(err, "%s", firstLineOrUnreachable(exitErr.Stderr))
	}
}

// lastLine is the last line of s with text on it, or empty.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// firstLineOrUnreachable is the first line of what the CLI printed, or
// "unreachable" when it printed nothing.
func firstLineOrUnreachable(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unreachable"
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

var (
	_ ports.RegistryProber = (*Runtime)(nil)
	_ ports.ImageInspector = (*Runtime)(nil)
	_ ports.ImageRemover   = (*Runtime)(nil)
	_ ports.ServiceImager  = (*Runtime)(nil)
)
