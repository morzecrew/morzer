// Package launchd is the launchd runtime: a release's services run as native
// programs under macOS's own service manager, with no container (RFC 0074).
//
// Each service is a plist launchd runs as the user the service names (§5.5).
// The shared plan (internal/adapters/nativeplan) decides what changed and in
// which order; this adapter writes, loads and asks launchd through launchctl.
// Built with New alone it reads a release's files, for the release commands,
// on any host; WithHost gives it the host it drives.
package launchd

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"

	"github.com/morzecrew/morzer/internal/adapters/launchctl"
	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// Name is the runtime's name, as a manifest declares it under `runtimes`.
const Name = "launchd"

// rules is what launchd makes of a service file: a service runs as the user it
// names, and an `env` secret cannot reach it, since a plist is readable by
// every local user (decision 15).
var rules = nativeplan.Rules{
	RequireUser: true,
	EnvSecrets:  false,
	Floor:       domain.NativeRuntimesMinManagerVersion,
}

var (
	_ ports.Runtime           = (*Runtime)(nil)
	_ ports.BundleReader      = (*Runtime)(nil)
	_ ports.PlatformNamer     = (*Runtime)(nil)
	_ ports.OptionlessRuntime = (*Runtime)(nil)
)

// DaemonDir is where launchd reads the plists it loads at boot.
const DaemonDir = "/Library/LaunchDaemons"

// Runtime is the launchd adapter.
type Runtime struct {
	runner exec.Runner
	paths  domain.Paths
	health ports.HealthWaiter
	redact []string

	// ids is the uid and gid of a service's user and group.
	ids func(ctx context.Context, user, group string) (uid, gid int, err error)

	// source opens where an image's payload is read from.
	source func(ctx context.Context, spec domain.ImageSpec, releaseRoot string) (oras.ReadOnlyTarget, error)

	platform  ocispec.Platform
	daemonDir string
	poll      time.Duration
	grace     time.Duration
}

// Option configures the adapter.
type Option func(*Runtime)

// WithHost drives this host's launchd: launchctl through runner, an
// installation's directories by paths, and each service's checks by health.
func WithHost(runner exec.Runner, paths domain.Paths, health ports.HealthWaiter) Option {
	return func(r *Runtime) { r.runner, r.paths, r.health = runner, paths, health }
}

// WithRedaction scrubs values from what a task's run wrote, as the runner
// scrubs what it captures.
func WithRedaction(values []string) Option { return func(r *Runtime) { r.redact = values } }

// WithDaemonDir puts the plists launchd loads at boot under dir.
func WithDaemonDir(dir string) Option { return func(r *Runtime) { r.daemonDir = dir } }

// New returns the launchd adapter.
func New(opts ...Option) *Runtime {
	r := &Runtime{
		ids:       lookupIDs,
		source:    nativepayload.Source,
		platform:  ocispec.Platform{OS: goruntime.GOOS, Architecture: goruntime.GOARCH},
		daemonDir: DaemonDir,
		poll:      250 * time.Millisecond,
		grace:     10 * time.Second,
	}
	for _, o := range opts {
		o(r)
	}
	return r
}

func (r *Runtime) Name() string { return Name }

// TakesNoOptions marks launchd as reading no options: Validate refuses any.
func (r *Runtime) TakesNoOptions() {}

// Platforms is macOS alone.
func (r *Runtime) Platforms() []domain.Platform { return []domain.Platform{domain.PlatformDarwin} }

// ReadBundle reads the service files as a deployment would, for `release
// verify`. The product is not needed: a service file names its services as
// keys.
func (r *Runtime) ReadBundle(_, root string, files []string) (ports.BundleFiles, error) {
	return nativeplan.ReadBundle(root, files, rules)
}

func unsupported(what string) error {
	return domain.RuntimeError(domain.ErrUnsupported, "launchd runs a service's program with no container to %s", what)
}

// installation is the paths of the installation cfg is, which may not be the
// one the adapter was built for: `list` reads others (ops.forInstallation).
func (r *Runtime) installation(cfg ports.RuntimeConfig) domain.Paths {
	if cfg.Product == "" || cfg.Product == r.paths.Product {
		return r.paths
	}
	return r.paths.For(cfg.Product)
}

func (r *Runtime) manager(cfg ports.RuntimeConfig) *manager {
	p := r.installation(cfg)
	return &manager{
		ctl:       launchctl.New(r.runner, launchctl.Path),
		product:   cfg.Product,
		daemonDir: r.daemonDir,
		ownDir:    filepath.Join(p.VarDir, "launchd"),
		logDir:    filepath.Join(p.VarDir, "logs"),
		ids:       r.ids,
		poll:      r.poll,
		grace:     r.grace,
	}
}

// plan reads the configuration's service files.
func (r *Runtime) plan(cfg ports.RuntimeConfig) (nativeplan.Plan, error) {
	files := make([]nativeplan.File, len(cfg.Files))
	for i, path := range cfg.Files {
		data, err := os.ReadFile(path) //nolint:gosec // a file of the release, which the manager verified
		if err != nil {
			return nativeplan.Plan{}, domain.ValidationError(err, "cannot read the service file %s", path)
		}
		name := path
		if rel, err := filepath.Rel(cfg.WorkingDir, path); err == nil {
			name = rel
		}
		files[i] = nativeplan.File{Name: name, Data: data}
	}
	return nativeplan.Parse(files, rules)
}

// Validate checks the service files as a deployment reads them, changing
// nothing on the host: a program is named, not located, so a payload not yet
// pulled does not refuse, and a service's user or group is refused only when
// it is missing and its name is not one the adapter creates (decision 19).
func (r *Runtime) Validate(ctx context.Context, cfg ports.RuntimeConfig) (ports.Rendered, error) {
	// The manager bounds the options' shape and never reads them, so a key
	// this runtime does not know is refused here or nowhere (RFC 0023
	// decision 15). It knows none.
	if len(cfg.Options) > 0 {
		return ports.Rendered{}, domain.ValidationError(nil,
			"runtimes.launchd.options sets %s, and the launchd runtime takes no options",
			strings.Join(slices.Sorted(maps.Keys(cfg.Options)), ", "))
	}
	p, err := r.plan(cfg)
	if err != nil {
		return ports.Rendered{}, err
	}
	if r.runner != nil {
		if err := r.identities(ctx, cfg.Product, p, false); err != nil {
			return ports.Rendered{}, err
		}
	}
	named := func(prog nativeplan.Program) (nativeplan.Located, error) {
		if prog.Image != "" {
			return nativeplan.Located{Path: prog.Image + ":" + prog.Path, Dir: "/"}, nil
		}
		return nativeplan.Located{Path: "release:" + prog.Release, Dir: "/"}, nil
	}
	defs, err := p.Resolve(cfg, named)
	if err != nil {
		return ports.Rendered{}, err
	}
	config, err := json.MarshalIndent(defs, "", "  ")
	if err != nil {
		return ports.Rendered{}, domain.Internal(err, "cannot encode the service definitions")
	}
	return ports.Rendered{
		Config: append(config, '\n'), Services: p.Start(), Environment: map[string][]ports.ResolvedVariable{},
	}, nil
}

// Up gives the services their users and groups, then converges launchd to
// the plan (§5.4, §5.5).
func (r *Runtime) Up(ctx context.Context, cfg ports.RuntimeConfig, opts ports.UpOptions) error {
	p, err := r.plan(cfg)
	if err != nil {
		return err
	}
	if err := r.identities(ctx, cfg.Product, p, true); err != nil {
		return err
	}
	// `morzer start` is an apply: what its stop disabled is brought back,
	// once nothing Converge refuses is left to refuse.
	if _, err := p.Refusals(cfg, r.locate(cfg), opts.Services); err != nil {
		return err
	}
	m := r.manager(cfg)
	if err := m.enableStopped(ctx, p.Scope(opts.Services)); err != nil {
		return err
	}
	return p.Converge(ctx, m, r.health, cfg, r.locate(cfg), opts)
}

// Down removes every service the installation has, dependants first.
func (r *Runtime) Down(ctx context.Context, cfg ports.RuntimeConfig, _ ports.DownOptions) error {
	m := r.manager(cfg)
	installed, err := m.Installed(ctx)
	if err != nil {
		return err
	}
	for _, name := range stopOrder(installed) {
		if err := m.Remove(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// stopOrder is installed services, each before what it recorded depending on.
func stopOrder(installed []nativeplan.Installed) []string {
	deps := map[string][]string{}
	for _, i := range installed {
		deps[i.Service] = i.DependsOn
	}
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

// services is what a call names, or every service the installation has.
func (r *Runtime) services(ctx context.Context, m *manager, named []string) ([]string, []nativeplan.Installed, error) {
	installed, err := m.Installed(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(named) > 0 {
		for _, name := range named {
			if !slices.ContainsFunc(installed, func(i nativeplan.Installed) bool { return i.Service == name }) {
				return nil, nil, domain.Usage("this installation has no launchd service %q", name)
			}
		}
		return named, installed, nil
	}
	return stopOrder(installed), installed, nil
}

// Stop disables each service, then boots it out, so neither KeepAlive nor a
// reboot starts it again (decision 20). A timeout above zero bounds the wait
// for each bootout in place of its stop timeout.
//
// A label it disables is marked in the service's record first, for the next
// Up to enable; one already disabled is the operator's, and is not (#775).
func (r *Runtime) Stop(ctx context.Context, cfg ports.RuntimeConfig, services []string, timeout time.Duration) error {
	m := r.manager(cfg)
	names, _, err := r.services(ctx, m, services)
	if err != nil {
		return err
	}
	disabled, err := m.ctl.Disabled(ctx)
	if err != nil {
		return err
	}
	for _, name := range names {
		rec := m.read(name)
		if !disabled[m.label(name)] && !rec.StopDisabled {
			rec.StopDisabled = true
			if err := m.write(name, rec); err != nil {
				return err
			}
		}
		if err := m.ctl.Disable(ctx, m.label(name)); err != nil {
			return err
		}
		if timeout > 0 {
			rec.StopTimeout = timeout
		}
		if err := m.unload(ctx, name, rec); err != nil {
			return err
		}
	}
	return nil
}

// Start enables each service, then loads it from the plist on disk, without
// rendering it again (decision 20), in the order it depends on.
func (r *Runtime) Start(ctx context.Context, cfg ports.RuntimeConfig, services []string) error {
	m := r.manager(cfg)
	names, _, err := r.services(ctx, m, services)
	if err != nil {
		return err
	}
	// Named, in the order given; otherwise dependencies first.
	if len(services) == 0 {
		slices.Reverse(names)
	}
	for _, name := range names {
		if err := m.ctl.Enable(ctx, m.label(name)); err != nil {
			return err
		}
		if err := m.load(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// Restart restarts each running service with the definition launchd holds,
// `kickstart -k` (U12). A named service the release defines and launchd does
// not hold, as it never holds a one-shot, has nothing to restart and is
// passed over, as Compose passes over one with no container (#660).
func (r *Runtime) Restart(ctx context.Context, cfg ports.RuntimeConfig, services []string) error {
	m := r.manager(cfg)
	if len(services) > 0 {
		installed, err := m.Installed(ctx)
		if err != nil {
			return err
		}
		p, err := r.plan(cfg)
		if err != nil {
			return err
		}
		services = slices.DeleteFunc(slices.Clone(services), func(name string) bool {
			_, defined := p.Services[name]
			return defined && !slices.ContainsFunc(installed, func(i nativeplan.Installed) bool { return i.Service == name })
		})
		if len(services) == 0 {
			return nil
		}
	}
	names, _, err := r.services(ctx, m, services)
	if err != nil {
		return err
	}
	// Named, in the order given; otherwise dependencies first.
	if len(services) == 0 {
		slices.Reverse(names)
	}
	for _, name := range names {
		if err := m.ctl.Kickstart(ctx, m.label(name), true); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runtime) Exec(context.Context, ports.RuntimeConfig, string, []string) (ports.ExitResult, error) {
	return ports.ExitResult{}, unsupported("enter")
}

func (r *Runtime) ExecInteractive(context.Context, ports.RuntimeConfig, string, []string, ports.ExecIO) (int, error) {
	return 0, unsupported("enter")
}
