// Package scm is the scm runtime: a release's services run as native programs
// under Windows' Service Control Manager, with no container (RFC 0074).
//
// Each service is an SCM service running morzer's own runner, a copy of
// morzer.exe, which starts the release's program as the service's virtual
// account (rows 10, 11, 89). The shared plan (internal/adapters/nativeplan)
// decides what changed and in which order; this adapter writes definitions and
// registers, starts and stops services through svc/mgr. Built with New alone
// it reads a release's files, for the release commands, on any host; WithHost
// gives it Windows to drive.
package scm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// Name is the runtime's name, as a manifest declares it under `runtimes`.
const Name = "scm"

// rules is what scm makes of a service file: a service runs as its own
// virtual account unless it names LocalSystem, and an `env` secret reaches it
// through the runner (decisions 11, 22).
var rules = nativeplan.Rules{
	RequireUser: false,
	EnvSecrets:  true,
	Floor:       domain.WindowsMinManagerVersion, // the first manager with scm, and the first for Windows
	Windows:     true,
}

var (
	_ ports.Runtime           = (*Runtime)(nil)
	_ ports.BundleReader      = (*Runtime)(nil)
	_ ports.PlatformNamer     = (*Runtime)(nil)
	_ ports.OptionlessRuntime = (*Runtime)(nil)
	_ ports.EnvFileFormatter  = (*Runtime)(nil)
	_ ports.SecretAccounts    = (*Runtime)(nil)
	_ ports.HostReleaser      = (*Runtime)(nil)
	_ ports.ImageIngester     = (*Runtime)(nil)
	_ ports.TreeProber        = (*Runtime)(nil)
)

// Runtime is the scm adapter.
type Runtime struct {
	host   host
	paths  domain.Paths
	health ports.HealthWaiter
	redact []string

	source   nativehost.Source
	platform ocispec.Platform
	// self is the morzer.exe the services' runner is copied from.
	self  func() (program, error)
	poll  time.Duration
	grace time.Duration
}

// Option configures the adapter.
type Option func(*Runtime)

// WithHost drives this host's Service Control Manager: an installation's
// directories by paths, and each service's checks by health.
func WithHost(paths domain.Paths, health ports.HealthWaiter) Option {
	return func(r *Runtime) { r.host, r.paths, r.health = newHost(), paths, health }
}

// WithRedaction scrubs values from what a task's run wrote, as the runner
// scrubs what it captures.
func WithRedaction(values []string) Option { return func(r *Runtime) { r.redact = values } }

// New returns the scm adapter.
func New(opts ...Option) *Runtime {
	r := &Runtime{
		source:   nativepayload.Source,
		platform: ocispec.Platform{OS: "windows", Architecture: goruntime.GOARCH},
		poll:     250 * time.Millisecond,
		grace:    10 * time.Second,
	}
	r.self = sync.OnceValues(func() (program, error) { return executable(os.Executable) })
	for _, o := range opts {
		o(r)
	}
	return r
}

// program is a program file: its path and its SHA-256, in hex.
type program struct{ path, sum string }

// executable is the program exe names.
func executable(exe func() (string, error)) (program, error) {
	path, err := exe()
	if err != nil {
		return program{}, domain.Internal(err, "cannot find morzer's own program")
	}
	f, err := os.Open(path) // morzer's own program
	if err != nil {
		return program{}, domain.Internal(err, "cannot read %s", path)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return program{}, domain.Internal(err, "cannot read %s", path)
	}
	return program{path: path, sum: hex.EncodeToString(h.Sum(nil))}, nil
}

func (r *Runtime) Name() string { return Name }

// TakesNoOptions marks scm as reading no options: Validate refuses any.
func (r *Runtime) TakesNoOptions() {}

// Platforms is Windows alone.
func (r *Runtime) Platforms() []domain.Platform { return []domain.Platform{domain.PlatformWindows} }

// ReadBundle reads the service files as a deployment would, for `release
// verify`.
func (r *Runtime) ReadBundle(_, root string, files []string) (ports.BundleFiles, error) {
	read, err := nativeplan.ReadBundle(root, files, rules)
	if err != nil {
		return ports.BundleFiles{}, err
	}
	// Read again for the accounts, which the shared reader leaves to the
	// adapter.
	parsed := make([]nativeplan.File, 0, len(files))
	for _, name := range files {
		data, err := os.ReadFile(filepath.Join(root, name)) // a file of the release being verified
		if err != nil {
			return ports.BundleFiles{}, domain.ValidationError(err, "cannot read the service file %s", name)
		}
		parsed = append(parsed, nativeplan.File{Name: name, Data: data})
	}
	p, err := nativeplan.Parse(parsed, rules)
	if err != nil {
		return ports.BundleFiles{}, err
	}
	return read, refusals(p)
}

func unsupported(what string) error {
	return domain.RuntimeError(domain.ErrUnsupported, "scm runs a service's program with no container to %s", what)
}

// onWindows refuses what needs a Service Control Manager to drive.
func (r *Runtime) onWindows() error {
	if r.host == nil {
		return domain.RuntimeError(domain.ErrUnsupported,
			"the scm runtime drives Windows' Service Control Manager, and runs only on Windows")
	}
	return nil
}

// installation is the paths of the installation cfg is, which may not be the
// one the adapter was built for: `list` reads others.
func (r *Runtime) installation(cfg ports.RuntimeConfig) domain.Paths {
	if cfg.Product == "" || cfg.Product == r.paths.Product {
		return r.paths
	}
	return r.paths.For(cfg.Product)
}

func (r *Runtime) manager(cfg ports.RuntimeConfig) *manager {
	p := r.installation(cfg)
	product := cfg.Product
	if product == "" {
		product = p.Product
	}
	return &manager{
		host:     r.host,
		product:  product,
		dir:      filepath.Join(p.VarDir, "scm"),
		logs:     p.LogsDir(),
		envFiles: cfg.EnvFiles,
		runner:   r.runnerCopy(p),
		redact:   r.redact,
		poll:     r.poll,
		grace:    r.grace,
	}
}

// binDir holds the copies of morzer.exe the services run (p6#4).
func binDir(p domain.Paths) string { return filepath.Join(p.VarDir, "scm", "bin") }

// runnerCopy is the copy of morzer.exe the services run, in a folder its
// SHA-256 names, readable and runnable by Users as %ProgramFiles% is, so no
// service runs the program self-update replaces (row 89); written when write
// and absent.
func (r *Runtime) runnerCopy(p domain.Paths) func(write bool) (string, error) {
	return func(write bool) (string, error) {
		self, err := r.self()
		if err != nil {
			return "", err
		}
		path := filepath.Join(binDir(p), self.sum, "morzer.exe")
		if !write {
			return path, nil
		}
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path, nil
		}
		data, err := os.ReadFile(self.path)
		if err != nil {
			return "", domain.Internal(err, "cannot read %s", self.path)
		}
		if err := atomicfs.WriteFile(path, data, 0o755); err != nil {
			return "", err
		}
		return path, nil
	}
}

// plan reads the configuration's service files.
func (r *Runtime) plan(cfg ports.RuntimeConfig) (nativeplan.Plan, error) {
	files := make([]nativeplan.File, len(cfg.Files))
	for i, path := range cfg.Files {
		data, err := os.ReadFile(path) // a file of the release, which the manager verified
		if err != nil {
			return nativeplan.Plan{}, domain.ValidationError(err, "cannot read the service file %s", path)
		}
		name := path
		if rel, err := filepath.Rel(cfg.WorkingDir, path); err == nil {
			name = rel
		}
		files[i] = nativeplan.File{Name: name, Data: data}
	}
	p, err := nativeplan.Parse(files, rules)
	if err != nil {
		return nativeplan.Plan{}, err
	}
	return p, refusals(p)
}

// refusals refuses, on any host, what SCM could not run as written: a
// service that names a user other than LocalSystem, or any group, since under
// scm a service runs as its own virtual account, or as LocalSystem when it
// names that, and Windows has no primary group to run as (row 11, p6#2); and
// a program that is not an .exe, which the runner refuses only as the
// service starts (row 97).
func refusals(p nativeplan.Plan) error {
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(p.Services)) {
		s := p.Services[name]
		if prog := s.Program.Release + s.Program.Path; !strings.EqualFold(filepath.Ext(prog), ".exe") {
			problems = append(problems, "service "+quote(name)+" runs "+quote(prog)+
				", and under scm a program is an .exe")
		}
		if s.User != "" && s.User != localSystem {
			problems = append(problems, "service "+quote(name)+" runs as user "+quote(s.User)+
				", and under scm a service runs as its own virtual account, NT SERVICE\\Morzer.<installation>."+name+
				", or as LocalSystem when it names that")
		}
		if s.Group != "" {
			problems = append(problems, "service "+quote(name)+" names group "+quote(s.Group)+
				", and under scm a service runs as an account, with no group of its own to run as")
		}
	}
	if len(problems) > 0 {
		return domain.ValidationError(nil, "%s", strings.Join(problems, "; "))
	}
	return nil
}

func quote(s string) string { return `"` + s + `"` }

// Validate checks the service files as a deployment reads them, changing
// nothing on the host: a program is named, not located, so a payload not yet
// pulled does not refuse.
func (r *Runtime) Validate(_ context.Context, cfg ports.RuntimeConfig) (ports.Rendered, error) {
	// The manager bounds the options' shape and never reads them, so a key
	// this runtime does not know is refused here or nowhere (RFC 0023
	// decision 15). It knows none.
	if len(cfg.Options) > 0 {
		return ports.Rendered{}, domain.ValidationError(nil,
			"runtimes.scm.options sets %s, and the scm runtime takes no options",
			strings.Join(slices.Sorted(maps.Keys(cfg.Options)), ", "))
	}
	p, err := r.plan(cfg)
	if err != nil {
		return ports.Rendered{}, err
	}
	named := func(prog nativeplan.Program) (nativeplan.Located, error) {
		if prog.Image != "" {
			return nativeplan.Located{Path: prog.Image + ":" + prog.Path, Dir: `C:\`}, nil
		}
		return nativeplan.Located{Path: "release:" + prog.Release, Dir: `C:\`}, nil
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

// Up converges SCM to the plan (§5.4), once what morzer's stop disabled in
// scope is enabled again.
func (r *Runtime) Up(ctx context.Context, cfg ports.RuntimeConfig, opts ports.UpOptions) error {
	if err := r.onWindows(); err != nil {
		return err
	}
	p, err := r.plan(cfg)
	if err != nil {
		return err
	}
	m := r.manager(cfg)
	if err := m.refuseHeld(p); err != nil {
		return err
	}
	// `morzer start` is an apply: what its stop disabled is brought back,
	// once nothing Converge refuses is left to refuse.
	if _, err := p.Refusals(cfg, r.locate(cfg), opts.Services); err != nil {
		return err
	}
	if err := m.enableStopped(p.Scope(opts.Services)); err != nil {
		return err
	}
	if err := m.rejoin(); err != nil {
		return err
	}
	return p.Converge(ctx, m, r.health, cfg, r.locate(cfg), opts)
}

// Down removes every service the installation has: first each task's run
// SCM still holds, as one a manager that stopped mid-run leaves, then the
// services, dependants first, then any definition or record a removal before
// it could not.
func (r *Runtime) Down(ctx context.Context, cfg ports.RuntimeConfig, _ ports.DownOptions) error {
	if err := r.onWindows(); err != nil {
		return err
	}
	m := r.manager(cfg)
	if err := m.dropRuns(ctx); err != nil {
		return err
	}
	installed, err := m.Installed(ctx)
	if err != nil {
		return err
	}
	for _, name := range nativehost.StopOrder(installed) {
		if err := m.Remove(ctx, name); err != nil {
			return err
		}
	}
	return m.sweep()
}

// services is what a call names, or every service the installation has, in
// stop order.
func (r *Runtime) services(ctx context.Context, m *manager, named []string) ([]string, error) {
	if err := r.onWindows(); err != nil {
		return nil, err
	}
	installed, err := m.Installed(ctx)
	if err != nil {
		return nil, err
	}
	return nativehost.Select(installed, named, Name)
}

// Stop disables each service, then stops it, so neither a recovery action nor
// a reboot starts it again (row 20). A timeout above zero bounds the wait for
// each in place of its stop timeout. A service it disables is marked as
// morzer's in the same SCM call, for the next Up to enable; one already
// disabled is the operator's, or this stop's before, and is not touched
// (rows 27, 107).
func (r *Runtime) Stop(ctx context.Context, cfg ports.RuntimeConfig, services []string, timeout time.Duration) error {
	m := r.manager(cfg)
	names, err := r.services(ctx, m, services)
	if err != nil {
		return err
	}
	for _, name := range names {
		rec := m.read(name)
		st, ok, err := m.host.Query(m.name(name))
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		// One already disabled is the operator's, or this stop's before:
		// marking it would make the operator's hold read as morzer's
		// (rows 27, 107).
		if st.Config.Start != startDisabled {
			if err := m.setStart(m.name(name), rec, true); err != nil {
				return err
			}
		}
		wait := rec.StopTimeout
		if timeout > 0 {
			wait = timeout
		}
		if err := m.stop(ctx, m.name(name), wait); err != nil {
			return err
		}
	}
	return nil
}

// Start enables each service, then starts it, dependencies first when none is
// named (row 20).
func (r *Runtime) Start(ctx context.Context, cfg ports.RuntimeConfig, services []string) error {
	m := r.manager(cfg)
	names, err := r.services(ctx, m, services)
	if err != nil {
		return err
	}
	if len(services) == 0 {
		slices.Reverse(names)
	}
	for _, name := range names {
		rec := m.read(name)
		if err := m.setStart(m.name(name), rec, false); err != nil {
			return err
		}
		if err := m.load(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// Restart stops and starts each service. A named service the release defines
// and SCM does not hold, as it never holds a one-shot, has nothing to restart
// and is passed over, as Compose passes over one with no container.
func (r *Runtime) Restart(ctx context.Context, cfg ports.RuntimeConfig, services []string) error {
	if err := r.onWindows(); err != nil {
		return err
	}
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
	names, err := r.services(ctx, m, services)
	if err != nil {
		return err
	}
	if len(services) == 0 {
		slices.Reverse(names)
	}
	for _, name := range names {
		if err := m.load(ctx, name); err != nil {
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

// Stats is refused: SCM knows the runner's process, and the program's run in
// a Job Object only the runner holds (p6#7).
func (r *Runtime) Stats(context.Context, ports.RuntimeConfig) ([]ports.ServiceStats, error) {
	return nil, domain.RuntimeError(domain.ErrUnsupported,
		"scm runs a service's program in a job only its runner holds, so it reports no resource use")
}

// Logs streams each service's log, every line framed with the service's name
// where the port puts a container. The runner stamps each line as it writes
// it, so the instant is given for Timestamps and Since drops the lines before
// it (p6#8). Closing the reader ends a followed stream. A failed first start's
// logs are read though its services are gone (nativehost.SelectLogs).
func (r *Runtime) Logs(ctx context.Context, cfg ports.RuntimeConfig, opts ports.LogOptions) (io.ReadCloser, error) {
	m := r.manager(cfg)
	if err := r.onWindows(); err != nil {
		return nil, err
	}
	installed, err := m.Installed(ctx)
	if err != nil {
		return nil, err
	}
	p, _ := r.plan(cfg) // a release that does not read adds no service
	names, err := nativehost.SelectLogs(installed, opts.Services, Name, p, m.logPath)
	if err != nil {
		return nil, err
	}
	if len(opts.Services) == 0 {
		slices.Reverse(names)
	}
	return nativehost.Logs{Path: m.logPath, Poll: r.poll, Stamped: true}.Open(ctx, names, opts), nil
}

// EnvFileLine is NAME=value, which the runner reads as Podman's --env-file
// does: split at the first =, the value to the end of the line (row 102).
func (r *Runtime) EnvFileLine(variable, value string) string { return variable + "=" + value }

// SecretReaders is, for services, each one's virtual account and its runs',
// by the SIDs Windows derives from their names; for none, the installation's
// group, which every service's accounts join, made when absent (p6#3).
func (r *Runtime) SecretReaders(_ context.Context, product string, services []string) ([]string, error) {
	if len(services) == 0 {
		if err := r.onWindows(); err != nil {
			return nil, err
		}
		sid, err := r.host.Group(groupName(product), true)
		if err != nil {
			return nil, err
		}
		return []string{sid}, nil
	}
	out := make([]string, 0, 2*len(services))
	for _, s := range services {
		out = append(out, serviceSID(serviceName(product, s)), serviceSID(runName(product, s)))
	}
	return out, nil
}

// ReleaseHost deletes the installation's group, once its services are down
// (p6#3), and leaves it while SCM holds a service of the product: another
// installation's, as a tree under --root and the machine's share the names,
// whose accounts are in it (#857).
func (r *Runtime) ReleaseHost(_ context.Context, product string) error {
	if err := r.onWindows(); err != nil {
		return err
	}
	if names, err := r.host.Services(prefix(product)); err != nil || len(names) > 0 {
		return err
	}
	return r.host.DeleteGroup(groupName(product))
}

// ProbeTrees refuses a tree whose product SCM holds a service of, stopped or
// not, for an installation in another tree: a service's name, its virtual
// account, and the group every one joins, name the product alone, so the two
// trees would read each other's secrets (#871). A service whose definition is
// in no tree, as one an operator registered, is no other tree's.
func (r *Runtime) ProbeTrees(_ context.Context, paths domain.Paths) error {
	if r.host == nil {
		return nil
	}
	m := r.manager(ports.RuntimeConfig{Product: paths.Product})
	m.dir = filepath.Join(paths.VarDir, "scm") // the tree asked about, which holder reads
	names, err := m.host.Services(prefix(m.product))
	if err != nil {
		return err
	}
	slices.Sort(names)
	for _, name := range names {
		// One gone since it was listed reads as a status in no tree.
		st, _, err := m.host.Query(name)
		if err != nil {
			return err
		}
		if root, held := m.holder(st); held {
			return nativehost.Runs("SCM", name, root, m.product, "delete it with `sc.exe delete "+name+"`")
		}
	}
	return nil
}

// store is the installation's payloads and program copies.
func (r *Runtime) store(cfg ports.RuntimeConfig) nativehost.Store {
	return nativehost.Store{Paths: r.installation(cfg), Platform: r.platform, Source: r.source}
}

// locate finds each program a service runs, writing a release file's copy
// when there is none; lookup writes nothing.
func (r *Runtime) locate(cfg ports.RuntimeConfig) nativeplan.Locate {
	return r.store(cfg).Locate(cfg, nativepayload.CopyProgram)
}

func (r *Runtime) lookup(cfg ports.RuntimeConfig) nativeplan.Locate {
	return r.store(cfg).Locate(cfg, nativepayload.ProgramAt)
}

// Pull unpacks the payload of each image a service runs and images names
// (§5.3).
func (r *Runtime) Pull(ctx context.Context, cfg ports.RuntimeConfig, images []string) error {
	p, err := r.plan(cfg)
	if err != nil {
		return err
	}
	return r.store(cfg).Pull(ctx, cfg, p, images)
}

// IngestImages unpacks, from the bundle's layout, the payload of each image
// refs pins that an scm service file of the release names (U5).
func (r *Runtime) IngestImages(ctx context.Context, layoutDir string, refs []string) error {
	rel, err := release.Load(filepath.Dir(layoutDir))
	if err != nil {
		return err
	}
	return r.store(ports.RuntimeConfig{Product: r.paths.Product}).Ingest(ctx, rel, Name, rules, refs)
}
