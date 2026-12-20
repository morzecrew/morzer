// Package fakes provides in-memory port implementations.
//
// They exist so a full operation can run in a unit test: no Docker, no root,
// no network, milliseconds instead of minutes. That is what makes the
// fault-injection suite practical -- killing an operation at each of eleven
// steps is a loop, not an afternoon.
//
// Every fake also has a failure switch, because the interesting tests are the
// ones where something breaks.
package fakes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/ports"
)

// Runtime is an in-memory ports.Runtime.
type Runtime struct {
	mu sync.Mutex

	// RuntimeName is what this fake reports as its runtime. Empty means the
	// legacy one, so every existing test keeps the manager it had. Settable
	// because a manager configured for a runtime the installation does not
	// use is the only way to reach the refusal in runtimeConfig.
	RuntimeName string

	// Services is the simulated project state.
	Services map[string]ports.ServiceState

	// Images is what each service runs, by service name. Set by a test that
	// cares; empty leaves the state's image empty, which is what an
	// unpinned deployment looks like.
	Images map[string]string

	// Calls records method names in order, so a test can assert on
	// sequencing -- that migrations ran before services started, say.
	Calls []string

	// Fail maps a method name to the error it should return. This is the
	// fault-injection switch.
	Fail map[string]error

	// OnCall runs as each method is entered, before it does anything. It
	// is how a test acts at an exact moment in an operation.
	OnCall func(method string)

	// PulledImages records what Pull was asked for.
	PulledImages []string

	// IngestedFrom is the layout directory IngestImages was pointed at,
	// and IngestedRefs what it was asked to load.
	IngestedFrom string
	IngestedRefs []string

	// RemovedImages records what RemoveImage removed, in order, and
	// ImagesInUse are the names it refuses as a container's.
	RemovedImages []string
	ImagesInUse   []string

	// Definitions is what DefinitionDrift reports. Nil reports none.
	Definitions []ports.ServiceDefinition

	// Attachments is what NetworkAttachments reports. Nil reports none.
	Attachments []ports.NetworkAttachment

	// removed are names RemoveImage took out of the store and nothing has
	// put back, so HasImage answers as the daemon would afterwards.
	removed map[string]bool

	// localImages are the names ingest left behind. Unexported because a
	// test arranges them by ingesting rather than by writing the field:
	// which name becomes resolvable is the behaviour under test.
	localImages []string

	// UpCount counts how many times Up ran, for idempotence assertions.
	UpCount int

	// UpConfigs is what each Up was handed, in order, so a test can tell
	// which release a project was brought up from.
	UpConfigs []ports.RuntimeConfig

	// UpOptions is what each Up was asked to do, in the same order, so a
	// test can tell a forced re-creation from a convergence.
	UpOptions []ports.UpOptions

	// DownConfigs is what each Down was handed, so a test can tell a project
	// taken down with its release's files from one taken down by name.
	DownConfigs []ports.RuntimeConfig
	// DownOptions is the options each Down was handed, in order.
	DownOptions []ports.DownOptions

	// VolumeConfigs is what each volume read and write was handed, so a test
	// can tell whose project a volume was found and written in.
	VolumeConfigs []ports.RuntimeConfig

	// ValidateResult is what Validate returns. Its Environment, when nil,
	// is resolved from cfg.EnvFiles and EnvOverrides, as a runtime resolves
	// it.
	ValidateResult ports.Rendered

	// EnvOverrides is what a configuration sets over a service's env file,
	// as an `environment:` entry or a unit's `Environment=` does: a value,
	// or nil for a bare name the runtime fills from its own environment.
	EnvOverrides map[string]map[string]*string

	// LogOutput is what Logs streams, and LogRequests records the options
	// each call was given.
	//
	// The options are recorded because asserting on the output cannot tell a
	// command that honoured `--tail 5 --since 10m` from one that ignored
	// both and streamed everything.
	LogOutput   string
	LogRequests []ports.LogOptions

	// LogWrites is LogOutput split into the chunks the reader hands over,
	// so a test can put a read boundary in the middle of a secret -- the one
	// arrangement a line-by-line filter passes only by accident. Empty means
	// LogOutput arrives in one piece.
	LogWrites []string

	// StatsResult is what Stats returns; StatsCalls counts the samples,
	// which is how `--watch` is asserted to be re-sampling rather than
	// redrawing one reading.
	StatsResult []ports.ServiceStats
	StatsCalls  int

	// ExecResults maps a service name to what a command inside it does.
	// ExecArgv records what each call was asked to run.
	ExecResults map[string]ports.ExitResult
	ExecArgv    [][]string

	// Sessions records each interactive exec, and SessionCode is what one
	// exits with. A session copies its stdin to its stdout, so a test can
	// tell the streams were the caller's.
	Sessions    []Session
	SessionCode int

	// OneShotResults maps a service name to its exit result, and OneShots
	// records what each run was handed.
	OneShotResults map[string]ports.ExitResult
	OneShots       []ports.RunOptions
	OneShotMounts  map[string][]byte

	// Storage is what Volumes reports.
	Storage ports.ProjectStorage

	// SharingRead and SharingWrite are what the last ProbeFileSharing was
	// asked to list and write.
	SharingRead, SharingWrite []string

	// VolumeContents is the simulated contents of each volume, keyed by
	// its actual name. A capture writes this to a file; a restore reads it
	// back, so a round trip through the backup engine really does move
	// bytes.
	VolumeContents map[string]string

	// CaptureWitness records which services were running at the instant
	// each volume was captured.
	//
	// It is how a test asserts the thing the RFC's whole argument rests
	// on: that a cold volume was read with nothing writing to it. Polling
	// status from another goroutine would answer the same question less
	// precisely and only sometimes.
	CaptureWitness map[string][]string

	// VolumeSizes overrides what VolumeSize reports, so a test can present
	// a volume larger than any disk without allocating one.
	VolumeSizes map[string]int64

	// VolumeSizeErrors fails the measurement of one volume while the rest
	// still measure, which is the shape the space check has to survive: a
	// single unmeasurable volume must not decide anything about the ones
	// beside it. Keyed by actual volume name; Fail["VolumeSize"] is the
	// blunter version that fails them all.
	VolumeSizeErrors map[string]error

	// HelperMissing simulates the air-gapped machine: every volume
	// operation refuses with the pull command instead of running.
	HelperMissing bool
}

func NewRuntime() *Runtime {
	return &Runtime{
		Services:       map[string]ports.ServiceState{},
		Images:         map[string]string{},
		Fail:           map[string]error{},
		OneShotResults: map[string]ports.ExitResult{},
		ExecResults:    map[string]ports.ExitResult{},
		ValidateResult: ports.Rendered{Services: []string{"app", "db"}},
		VolumeContents: map[string]string{},
		CaptureWitness: map[string][]string{},
	}
}

var (
	_ ports.Runtime           = (*Runtime)(nil)
	_ ports.ImageInspector    = (*Runtime)(nil)
	_ ports.ImageIngester     = (*Runtime)(nil)
	_ ports.ImageRemover      = (*Runtime)(nil)
	_ ports.ServiceImager     = (*Runtime)(nil)
	_ ports.VolumeInspector   = (*Runtime)(nil)
	_ ports.VolumeCapturer    = (*Runtime)(nil)
	_ ports.OptionResolver    = (*Runtime)(nil)
	_ ports.FileSharingProber = (*Runtime)(nil)
)

func (r *Runtime) record(method string) error {
	r.mu.Lock()
	r.Calls = append(r.Calls, method)
	err, hook := r.Fail[method], r.OnCall
	r.mu.Unlock()

	// Called outside the lock, and before the method does its work: a test
	// that has to act at a precise point in an operation -- cancel while
	// the services are down, say -- would otherwise have to poll Calls from
	// another goroutine and race on it.
	if hook != nil {
		hook(method)
	}
	return err
}

// Name reports the runtime this fake stands in for.
func (r *Runtime) Name() string {
	if r.RuntimeName == "" {
		return "compose"
	}
	return r.RuntimeName
}

// EnvFileLine writes the line the runtime this fake stands in for reads back:
// escaped and double-quoted for Compose, as is for Quadlet. The adapters'
// own are the measured ones; TestTheFakeWritesEachRuntimesEnvFileLine holds
// these to them, since the Compose adapter's tests import this package.
func (r *Runtime) EnvFileLine(variable, value string) string {
	if r.Name() == "quadlet" {
		return variable + "=" + value
	}
	return variable + `="` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`).Replace(value) + `"`
}

// namespace is what this fake names containers after, resolved the way the
// compose adapter resolves a project: the option when the manifest set one, the
// product otherwise.
//
// Duplicated from the adapter deliberately and narrowly. A fake that read the
// option and a fake that ignored it would produce the same container names for
// every test that does not set one, so the copy is what lets a test about the
// option assert anything at all -- and the adapter's own test is what holds the
// original honest.
func (r *Runtime) namespace(cfg ports.RuntimeConfig) string {
	if p := cfg.Options["project"]; p != "" {
		return p
	}
	return cfg.Product
}

// HookVars is the hook-ABI contribution of the runtime this fake stands in for.
//
// The same variable the compose adapter supplies, under the same name: a fake
// that supplied nothing would make every test of the hook environment agree
// with a manager that had quietly stopped publishing it.
func (r *Runtime) HookVars(cfg ports.RuntimeConfig) map[string]string {
	if p := r.namespace(cfg); p != "" {
		return map[string]string{"COMPOSE_PROJECT": p}
	}
	return nil
}

// ResolveOptions reports the options as the runtime this fake stands in for
// would read them, over the same namespace rule as HookVars.
//
// The copy is deliberate and narrow, like namespace above: a fake that returned
// the declared map unchanged would make every test of the option comparison
// agree with a manager that had stopped resolving. The contract battery in
// test/contract runs the same assertions against this and against the real
// Compose adapter, which is what stops the two drifting.
func (r *Runtime) ResolveOptions(cfg ports.RuntimeConfig) map[string]string {
	resolved := make(map[string]string, len(cfg.Options)+1)
	maps.Copy(resolved, cfg.Options)
	resolved["project"] = r.namespace(cfg)
	return resolved
}

// RequiredTools names what the runtime this fake stands in for needs on a
// host, matching the compose adapter it substitutes for.
//
// Fixed rather than settable: a field every test sets is a field no test
// exercises as production leaves it. A test that needs a runtime naming no
// tools wraps this one in a type that does not implement the capability, which
// is also the only honest way to model an adapter that declines.
func (r *Runtime) RequiredTools() []string { return []string{"docker", "compose"} }

func (r *Runtime) Validate(ctx context.Context, cfg ports.RuntimeConfig) (ports.Rendered, error) {
	if err := r.record("Validate"); err != nil {
		return ports.Rendered{}, err
	}
	rendered := r.ValidateResult
	if rendered.Environment == nil {
		env, err := r.resolveEnvironment(cfg)
		if err != nil {
			return ports.Rendered{}, err
		}
		rendered.Environment = env
	}
	return rendered, nil
}

// resolveEnvironment reads each service's env file back in the form
// EnvFileLine wrote it, then lays EnvOverrides over it, as a runtime applies
// an `environment:` entry or an `--env` over an env file. Values become
// digests here, as they do in the adapters.
func (r *Runtime) resolveEnvironment(cfg ports.RuntimeConfig) (map[string][]ports.ResolvedVariable, error) {
	values := map[string]map[string]*string{}
	for service, path := range cfg.EnvFiles {
		// A service the configuration does not run, as one behind an
		// inactive profile, is not in what the runtime resolves.
		if services := r.ValidateResult.Services; len(services) > 0 && !slices.Contains(services, service) {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
			name, raw, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			value := raw
			if r.Name() != "quadlet" {
				value = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\$`, `$`).Replace(strings.TrimSuffix(strings.TrimPrefix(raw, `"`), `"`))
			}
			if values[service] == nil {
				values[service] = map[string]*string{}
			}
			values[service][name] = &value
		}
	}
	for service, set := range r.EnvOverrides {
		if values[service] == nil {
			values[service] = map[string]*string{}
		}
		for name, value := range set {
			values[service][name] = value
		}
	}
	if len(values) == 0 {
		return nil, nil
	}
	out := map[string][]ports.ResolvedVariable{}
	for service, set := range values {
		for _, name := range slices.Sorted(maps.Keys(set)) {
			v := ports.ResolvedVariable{Name: name, Bare: set[name] == nil}
			if set[name] != nil {
				v.Digest = sha256.Sum256([]byte(*set[name]))
			}
			out[service] = append(out[service], v)
		}
	}
	return out, nil
}

func (r *Runtime) Pull(ctx context.Context, cfg ports.RuntimeConfig, images []string) error {
	if err := r.record("Pull"); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.PulledImages = append(r.PulledImages, images...)
	for _, ref := range images {
		delete(r.removed, ref)
		// Pulled is present, for the helper as for anything else.
		if ref == r.HelperImage() {
			r.HelperMissing = false
		}
	}
	return nil
}

func (r *Runtime) Up(ctx context.Context, cfg ports.RuntimeConfig, opts ports.UpOptions) error {
	if err := r.record("Up"); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// Compose refuses to bring up a service no file of the configuration
	// defines, as Restart does, and starts nothing (#328).
	for _, name := range opts.Services {
		if !r.defines(name) {
			return domain.RuntimeError(fmt.Errorf("no such service: %s", name), "cannot start services")
		}
	}
	r.UpCount++
	r.UpConfigs = append(r.UpConfigs, cfg)
	r.UpOptions = append(r.UpOptions, opts)
	for _, name := range r.ValidateResult.Services {
		r.Services[name] = ports.ServiceState{
			Name: name, State: "running", Health: ports.HealthHealthy,
			// What this service is running, because the real
			// adapter reports it and a fake that left it empty made
			// every image comparison read as "nothing is running".
			// A fake that diverges from the adapter it stands in
			// for turns every test built on it into a fiction.
			Image: r.Images[name],
			// Named the way Compose names one, because the container
			// is what attributes a log line to a service and a fake
			// that left it empty would make every structured record
			// unattributed while the real runtime attributed them.
			Container: r.namespace(cfg) + "-" + name + "-1",
		}
	}
	return nil
}

func (r *Runtime) Down(ctx context.Context, cfg ports.RuntimeConfig, opts ports.DownOptions) error {
	if err := r.record("Down"); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	// The fake enforces the port's invariant, so a test that accidentally
	// passes Volumes true fails loudly here rather than silently in
	// production.
	if opts.Volumes {
		r.Calls = append(r.Calls, "Down(volumes)")
	}
	r.DownConfigs = append(r.DownConfigs, cfg)
	r.DownOptions = append(r.DownOptions, opts)
	for name := range r.Services {
		r.Services[name] = ports.ServiceState{Name: name, State: "exited"}
	}
	return nil
}

func (r *Runtime) Restart(ctx context.Context, cfg ports.RuntimeConfig, services []string) error {
	if err := r.record("Restart"); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// Compose refuses a service no file of the configuration defines -- one
	// in the overlay of a profile that is not active -- and restarts
	// nothing. A fake that restarted it would pass what fails on a real
	// machine (#324). One defined behind a Compose profile, with no
	// container, it skips; here that is a service with an image that
	// ValidateResult leaves out, as ServiceImages reads it.
	for _, name := range services {
		if !r.defines(name) {
			return domain.RuntimeError(fmt.Errorf("no such service: %s", name), "cannot restart services")
		}
	}
	r.Calls = append(r.Calls, "Restart:"+strings.Join(services, ","))
	return nil
}

// defines reports whether a file of the configuration defines the service:
// one it starts, or one with an image that ValidateResult leaves out, behind
// a Compose profile. Called with r.mu held.
func (r *Runtime) defines(name string) bool {
	_, behindProfile := r.Images[name]
	return behindProfile || slices.Contains(r.ValidateResult.Services, name)
}

func (r *Runtime) Stop(ctx context.Context, cfg ports.RuntimeConfig, services []string, timeout time.Duration) error {
	if err := r.record("Stop"); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Calls = append(r.Calls, "Stop:"+strings.Join(services, ","))

	for _, name := range r.stopTargets(services) {
		r.Services[name] = ports.ServiceState{Name: name, State: "exited"}
	}
	return nil
}

func (r *Runtime) Start(ctx context.Context, cfg ports.RuntimeConfig, services []string) error {
	if err := r.record("Start"); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Calls = append(r.Calls, "Start:"+strings.Join(services, ","))

	for _, name := range r.stopTargets(services) {
		r.Services[name] = ports.ServiceState{
			Name: name, State: "running", Health: ports.HealthHealthy,
		}
	}
	return nil
}

// stopTargets resolves an empty service list to the whole project, matching
// what `compose stop` and `compose start` do. Callers must hold the lock.
func (r *Runtime) stopTargets(services []string) []string {
	if len(services) > 0 {
		return services
	}
	out := slices.Collect(maps.Keys(r.Services))
	return out
}

// Volumes reports the configured storage, sorted.
//
// Sorted on the way out rather than returned as set, because the port promises
// it and the Compose adapter delivers it. A fake that handed back insertion
// order let a test depend on an ordering production does not produce -- and the
// backup manifest records volume components in exactly this order, so "two
// backups of an unchanged project look the same" was being asserted against the
// one implementation that did not guarantee it.
func (r *Runtime) Volumes(ctx context.Context, cfg ports.RuntimeConfig) (ports.ProjectStorage, error) {
	if err := r.record("Volumes"); err != nil {
		return ports.ProjectStorage{}, err
	}
	r.mu.Lock()
	r.VolumeConfigs = append(r.VolumeConfigs, cfg)
	r.mu.Unlock()

	out := ports.ProjectStorage{
		Volumes:   append([]ports.NamedVolume(nil), r.Storage.Volumes...),
		Binds:     append([]ports.BindMount(nil), r.Storage.Binds...),
		Anonymous: append([]ports.AnonymousVolume(nil), r.Storage.Anonymous...),
	}
	sort.Slice(out.Volumes, func(i, j int) bool { return out.Volumes[i].Name < out.Volumes[j].Name })
	sort.Slice(out.Binds, func(i, j int) bool { return out.Binds[i].Source < out.Binds[j].Source })
	for i := range out.Volumes {
		out.Volumes[i].Services = append([]string(nil), out.Volumes[i].Services...)
		sort.Strings(out.Volumes[i].Services)
	}
	for i := range out.Binds {
		out.Binds[i].Services = append([]string(nil), out.Binds[i].Services...)
		sort.Strings(out.Binds[i].Services)
	}
	sort.Slice(out.Anonymous, func(i, j int) bool {
		if out.Anonymous[i].Service != out.Anonymous[j].Service {
			return out.Anonymous[i].Service < out.Anonymous[j].Service
		}
		return out.Anonymous[i].Target < out.Anonymous[j].Target
	})
	return out, nil
}

// ProbeFileSharing records what it was asked to reach; Fail decides what a
// container found there.
func (r *Runtime) ProbeFileSharing(ctx context.Context, read, write []string) error {
	r.mu.Lock()
	r.SharingRead, r.SharingWrite = read, write
	r.mu.Unlock()
	return r.record("ProbeFileSharing")
}

// ProbeEngineScope is the user-layout probe; Fail decides whose the engine is.
func (r *Runtime) ProbeEngineScope(context.Context) error { return r.record("ProbeEngineScope") }

// ProbeTrees is whether another tree runs the product; Fail decides. It is
// not in Calls: every command that brings the product up asks it first, and
// the sequences tests assert on are what the runtime was asked to change.
func (r *Runtime) ProbeTrees(context.Context, domain.Paths) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.Fail["ProbeTrees"]
}

func (r *Runtime) HelperImage() string { return "busybox@sha256:" + strings.Repeat("f", 64) }

// CaptureVolume writes the simulated contents out, recording who was running
// while it did.
func (r *Runtime) CaptureVolume(ctx context.Context, cfg ports.RuntimeConfig, volume, destPath string) error {
	if err := r.record("CaptureVolume"); err != nil {
		return err
	}
	if err := r.helperPresent(); err != nil {
		return err
	}

	r.mu.Lock()
	r.Calls = append(r.Calls, "CaptureVolume:"+volume)
	// OccupiesVolume, not Running: an unhealthy container is not "running"
	// but still holds its files open, and a witness that excluded it would
	// let a capture look cold while something had the volume.
	var running []string
	for name, state := range r.Services {
		if state.OccupiesVolume() {
			running = append(running, name)
		}
	}
	sort.Strings(running)
	r.CaptureWitness[volume] = running
	contents := r.VolumeContents[volume]
	r.mu.Unlock()

	return os.WriteFile(destPath, []byte(contents), 0o600)
}

func (r *Runtime) RestoreVolume(ctx context.Context, cfg ports.RuntimeConfig, volume, srcPath string) error {
	if err := r.record("RestoreVolume"); err != nil {
		return err
	}
	if err := r.helperPresent(); err != nil {
		return err
	}

	data, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.VolumeConfigs = append(r.VolumeConfigs, cfg)
	r.Calls = append(r.Calls, "RestoreVolume:"+volume)
	r.VolumeContents[volume] = string(data)
	return nil
}

func (r *Runtime) VolumeSize(ctx context.Context, cfg ports.RuntimeConfig, volume string) (int64, error) {
	if err := r.record("VolumeSize"); err != nil {
		return 0, err
	}
	if err := r.helperPresent(); err != nil {
		return 0, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err, ok := r.VolumeSizeErrors[volume]; ok {
		return 0, err
	}
	if size, ok := r.VolumeSizes[volume]; ok {
		return size, nil
	}
	return int64(len(r.VolumeContents[volume])), nil
}

// helperPresent reproduces the adapter's refusal on a machine that has never
// pulled the helper image, so the offline path is exercised without a daemon.
func (r *Runtime) helperPresent() error {
	r.mu.Lock()
	missing := r.HelperMissing
	r.mu.Unlock()
	if !missing {
		return nil
	}
	return domain.RuntimeError(domain.ErrToolMissing,
		"the volume helper image %s is not on this machine", r.HelperImage()).
		WithHint("run `docker pull %s` while this machine has a network", r.HelperImage())
}

// RequireHelper refuses as the adapters do when the helper is missing.
func (r *Runtime) RequireHelper(context.Context, string) (string, error) {
	if err := r.record("RequireHelper"); err != nil {
		return "", err
	}
	if err := r.helperPresent(); err != nil {
		return "", err
	}
	return r.HelperImage(), nil
}

func (r *Runtime) RunOneShot(ctx context.Context, cfg ports.RuntimeConfig, service string, opts ports.RunOptions) (ports.ExitResult, error) {
	if err := r.record("RunOneShot"); err != nil {
		return ports.ExitResult{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.OneShots = append(r.OneShots, opts)
	// What the container would read at each mount, taken while the run is
	// in flight: a task's inputs are removed when the operation ends.
	for _, m := range opts.Mounts {
		if r.OneShotMounts == nil {
			r.OneShotMounts = map[string][]byte{}
		}
		data, err := os.ReadFile(m.Source)
		if err != nil {
			return ports.ExitResult{}, err
		}
		r.OneShotMounts[m.Target] = data
	}
	if res, ok := r.OneShotResults[service]; ok {
		return res, nil
	}
	return ports.ExitResult{ExitCode: 0}, nil
}

func (r *Runtime) Exec(ctx context.Context, cfg ports.RuntimeConfig, service string, argv []string) (ports.ExitResult, error) {
	if err := r.record("Exec"); err != nil {
		return ports.ExitResult{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	r.ExecArgv = append(r.ExecArgv, argv)
	if res, ok := r.ExecResults[service]; ok {
		return res, nil
	}
	return ports.ExitResult{ExitCode: 0}, nil
}

// Session is one interactive exec the fake ran.
type Session struct {
	Service string
	Argv    []string
	TTY     bool
}

func (r *Runtime) ExecInteractive(
	ctx context.Context, cfg ports.RuntimeConfig, service string, argv []string, streams ports.ExecIO,
) (int, error) {
	if err := r.record("ExecInteractive"); err != nil {
		return -1, err
	}
	r.mu.Lock()
	r.Sessions = append(r.Sessions, Session{Service: service, Argv: argv, TTY: streams.TTY})
	code := r.SessionCode
	r.mu.Unlock()
	if streams.Stdin != nil && streams.Stdout != nil {
		if _, err := io.Copy(streams.Stdout, streams.Stdin); err != nil {
			return -1, err
		}
	}
	return code, nil
}

// Stats reports whatever the test arranged, and counts the samples.
//
// Nothing is invented from the service list: a fake that made up plausible
// numbers would let a command that never called this pass every assertion about
// what it printed.
func (r *Runtime) Stats(ctx context.Context, cfg ports.RuntimeConfig) ([]ports.ServiceStats, error) {
	if err := r.record("Stats"); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.StatsCalls++

	// Nothing running is nothing sampled, as in the real adapter -- which
	// does not even call the daemon, because `docker stats` with no
	// container names samples the whole host. A fake that reported an
	// arranged sample for a project that was never started would disagree
	// with it about the answer `stats` gives mid-incident.
	running := false
	for _, s := range r.Services {
		running = running || s.Running()
	}
	if !running {
		return nil, nil
	}
	return r.StatsResult, nil
}

// SwapImage changes what a service reports it is running, without the manager
// being involved.
//
// This is somebody pulling a different image and restarting a container by
// hand. It exists so `attest verify --against-live` can be shown to *fail* --
// RFC 0025 decision 8 makes the whole design conditional on that being
// constructible, and a fake that could only ever agree with the statement would
// make the check untestable rather than correct.
func (r *Runtime) SwapImage(service, image string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.Services[service]
	if !ok {
		return
	}
	s.Image = image
	r.Services[service] = s
}

// RemoveService drops a service from what the runtime reports, standing in for
// a container somebody stopped and removed outside the manager.
func (r *Runtime) RemoveService(service string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.Services, service)
}

func (r *Runtime) Status(ctx context.Context, cfg ports.RuntimeConfig) ([]ports.ServiceState, error) {
	if err := r.record("Status"); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]ports.ServiceState, 0, len(r.Services))
	for _, s := range r.Services {
		out = append(out, s)
	}
	// Sorted so assertions are stable: map iteration is not. The instances of
	// a scaled service come in container order, as Compose lists them.
	before := func(a, b ports.ServiceState) bool {
		return a.Name < b.Name || a.Name == b.Name && a.Container < b.Container
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && before(out[j], out[j-1]); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out, nil
}

// IngestImages loads a bundle's images the way the real adapter does: what
// becomes resolvable afterwards is the *alias*, never the reference the
// manifest pins.
//
// That asymmetry is the whole of RFC 0011 decision 19, and a fake that made
// both resolve would be a fake that agreed with an implementation which had
// quietly gone back to deploying the manifest's reference -- the exact
// regression the design cannot survive.
func (r *Runtime) IngestImages(ctx context.Context, layoutDir string, refs []string) error {
	if err := r.record("IngestImages"); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	r.IngestedFrom = layoutDir
	r.IngestedRefs = append(r.IngestedRefs, refs...)
	for _, ref := range refs {
		alias, ok := domain.ImageSpec{Ref: ref}.LocalAlias()
		if !ok {
			return domain.ValidationError(nil, "%q is not pinned by digest", ref)
		}
		r.localImages = append(r.localImages, alias)
		delete(r.removed, alias)
	}
	return nil
}

// RemoveImage refuses a name in ImagesInUse the way the daemon does, and
// records every other.
func (r *Runtime) RemoveImage(ctx context.Context, ref string) error {
	if err := r.record("RemoveImage"); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if slices.Contains(r.ImagesInUse, ref) {
		return domain.RuntimeError(domain.ErrImageInUse, "a container uses %s", ref)
	}
	r.RemovedImages = append(r.RemovedImages, ref)
	if r.removed == nil {
		r.removed = map[string]bool{}
	}
	r.removed[ref] = true
	return nil
}

// DefinitionDrift answers from Definitions.
func (r *Runtime) DefinitionDrift(ctx context.Context, cfg ports.RuntimeConfig) ([]ports.ServiceDefinition, error) {
	if err := r.record("DefinitionDrift"); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.Definitions), nil
}

// NetworkAttachments answers from Attachments.
func (r *Runtime) NetworkAttachments(ctx context.Context, cfg ports.RuntimeConfig, services []string) ([]ports.NetworkAttachment, error) {
	if err := r.record("NetworkAttachments"); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.Attachments), nil
}

// ServiceImages answers from Images. With no names it covers the services Up
// starts, which are ValidateResult's, so a service a test leaves out of those
// is one the configuration runs only on demand -- a one-shot behind a profile.
// An empty image is a service built rather than pulled, reported with no
// reference as the real runtime reports it.

func (r *Runtime) ServiceImages(ctx context.Context, cfg ports.RuntimeConfig, services ...string) (map[string]string, error) {
	if err := r.record("ServiceImages"); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(services) == 0 {
		services = r.ValidateResult.Services
	}
	out := make(map[string]string, len(services))
	for _, name := range services {
		if img, ok := r.Images[name]; ok {
			out[name] = img
		}
	}
	return out, nil
}

// HasImage answers from what was pulled and what was ingested, so a test can
// arrange a machine that has never pulled and assert doctor says so.
func (r *Runtime) HasImage(ctx context.Context, imageRef string) (bool, error) {
	if err := r.record("HasImage"); err != nil {
		return false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.removed[imageRef] {
		return false, nil
	}
	for _, present := range append(append([]string{}, r.PulledImages...), r.localImages...) {
		if present == imageRef {
			return true, nil
		}
	}
	return false, nil
}

// Logs streams what the test arranged, in the chunks it arranged.
//
// The chunking is the point: the port hands over a byte stream, and where a
// read boundary falls is the kernel's business -- so a fake that always
// delivered whole lines could never exercise a secret split across two reads.
func (r *Runtime) Logs(ctx context.Context, cfg ports.RuntimeConfig, opts ports.LogOptions) (io.ReadCloser, error) {
	if err := r.record("Logs"); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	r.LogRequests = append(r.LogRequests, opts)
	if len(r.LogWrites) > 0 {
		return io.NopCloser(&chunkReader{chunks: r.LogWrites}), nil
	}
	return io.NopCloser(strings.NewReader(r.LogOutput)), nil
}

// chunkReader hands over one arranged chunk per Read, however much room the
// caller offered.
type chunkReader struct {
	chunks []string
	at     int
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if c.at >= len(c.chunks) {
		return 0, io.EOF
	}
	chunk := c.chunks[c.at]
	if len(chunk) > len(p) {
		// A chunk larger than the caller's buffer is split rather than
		// dropped, and the remainder stays in place for the next read.
		n := copy(p, chunk)
		c.chunks[c.at] = chunk[n:]
		return n, nil
	}
	c.at++
	return copy(p, chunk), nil
}

// CallsMatching returns recorded calls whose name starts with prefix.
func (r *Runtime) CallsMatching(prefix string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, c := range r.Calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// SecretStore is an in-memory ports.SecretStore.
//
// It enforces the same invariants as the real one -- 0400 files in a 0700
// directory, no last-recipient removal -- so the contract suite is a genuine
// test of both rather than of the real adapter only.
type SecretStore struct {
	mu sync.Mutex

	values     map[string]string
	changed    map[string]time.Time
	recipients []ports.Recipient
	rendered   map[string][]byte

	// Fail maps a method name to the error it should return.
	Fail map[string]error

	// RenderOwner is the real store's WithRenderOwner: who every rendered
	// file belongs to, read at each render.
	RenderOwner func() (uid, gid int, err error)

	// RenderDirMode is the real store's WithRenderDirMode: the render
	// directory's mode, read at each render, 0700 when nil.
	RenderDirMode func() fs.FileMode

	// RenderGate is the real store's WithRenderGate: asked first in every
	// render.
	RenderGate func(context.Context) error

	// RenderFailsAfterWriting makes the next Render write its files and
	// then return this error, once: a render cut off part way, which leaves
	// some files new.
	RenderFailsAfterWriting error

	// migration is a migration in progress; stopCommit makes the next
	// commit stop after its intent, and stopSettle the next settle after
	// it removed it, each with its error.
	migration  fakeMigration
	stopCommit error
	stopSettle error

	Now func() time.Time
}

func NewSecretStore() *SecretStore {
	return &SecretStore{
		values:   map[string]string{},
		changed:  map[string]time.Time{},
		rendered: map[string][]byte{},
		Fail:     map[string]error{},
		Now:      time.Now,
		recipients: []ports.Recipient{
			{PublicKey: fakeMachineKey(agecrypt.SuiteX25519), Kind: ports.RecipientMachine},
		},
	}
}

// fakeMachineKey is a real recipient of suite s whose identity nobody keeps.
// Real because the code under test parses it -- the fleet row publishes only a
// key that parses as X25519 (RFC 0077 decision 19) -- and a placeholder would
// test the branch a broken key takes instead.
func fakeMachineKey(s agecrypt.Suite) string {
	_, public, err := agecrypt.GenerateIdentity(s)
	if err != nil {
		panic(err)
	}
	return public
}

var _ ports.SecretStore = (*SecretStore)(nil)

func (s *SecretStore) fail(method string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Fail[method]
}

func (s *SecretStore) Initialized(ctx context.Context) (bool, error) {
	if err := s.fail("Initialized"); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.values) > 0, nil
}

func (s *SecretStore) Load(ctx context.Context) (domain.SecretSet, error) {
	if err := s.fail("Load"); err != nil {
		return domain.SecretSet{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make(map[string]domain.Secret, len(s.values))
	for k, v := range s.values {
		out[k] = domain.NewSecret(v)
	}
	return domain.NewSecretSet(out), nil
}

func (s *SecretStore) Set(ctx context.Context, name string, value domain.Secret) error {
	if err := s.fail("Set"); err != nil {
		return err
	}
	if value.IsEmpty() {
		return domain.SecretsError(nil, "refusing to store an empty value for secret %q", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[name] = value.Reveal()
	s.changed[name] = s.Now()
	return nil
}

func (s *SecretStore) Restore(ctx context.Context, name string, value domain.Secret, changedAt time.Time) error {
	if err := s.fail("Restore"); err != nil {
		return err
	}
	if value.IsEmpty() {
		return domain.SecretsError(nil, "refusing to restore an empty value for secret %q", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[name] = value.Reveal()
	if changedAt.IsZero() {
		delete(s.changed, name)
	} else {
		s.changed[name] = changedAt
	}
	return nil
}

func (s *SecretStore) Generate(ctx context.Context, name string, spec ports.GenSpec) error {
	if err := s.fail("Generate"); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.values[name]; exists && !spec.Overwrite {
		return domain.SecretsError(nil, "secret %q already exists", name)
	}
	if !spec.Generator.Auto() {
		return domain.SecretsError(nil, "secret %q has no generator", name)
	}

	// Deterministic but distinct per name, and long enough to survive the
	// redactor's minimum-length rule.
	s.values[name] = fmt.Sprintf("generated-%s-%d", name, len(s.values)+1)
	s.changed[name] = s.Now()
	return nil
}

func (s *SecretStore) Rotate(ctx context.Context, name string, spec ports.GenSpec) error {
	if err := s.fail("Rotate"); err != nil {
		return err
	}
	s.mu.Lock()
	_, exists := s.values[name]
	s.mu.Unlock()
	if !exists {
		return domain.SecretsError(domain.ErrSecretNotFound, "secret %q does not exist", name)
	}
	spec.Overwrite = true
	return s.Generate(ctx, name, spec)
}

func (s *SecretStore) Remove(ctx context.Context, name string) error {
	if err := s.fail("Remove"); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, name)
	delete(s.changed, name)
	return nil
}

func (s *SecretStore) Metadata(ctx context.Context) ([]ports.SecretMetadata, error) {
	if err := s.fail("Metadata"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]ports.SecretMetadata, 0, len(s.values))
	for name, value := range s.values {
		m := ports.SecretMetadata{
			Name:        name,
			Fingerprint: fmt.Sprintf("%x", len(value)*31),
			Length:      len(value),
		}
		if t, ok := s.changed[name]; ok {
			m.LastChanged = domain.NewTime(t)
		}
		out = append(out, m)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Name < out[j-1].Name; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out, nil
}

// Render writes real files, because the permission invariants are the point.
func (s *SecretStore) Render(ctx context.Context, targetDir string, schema domain.SecretSchema) ([]ports.RenderedFile, error) {
	if err := s.fail("Render"); err != nil {
		return nil, err
	}
	if s.RenderGate != nil {
		if err := s.RenderGate(ctx); err != nil {
			return nil, err
		}
	}
	// Read at every render, before anything is, as the real store reads it.
	owner := [2]int{-1, -1}
	if s.RenderOwner != nil {
		uid, gid, err := s.RenderOwner()
		if err != nil {
			return nil, err
		}
		schema, owner = schema.OwnedBy(uid, gid), [2]int{uid, gid}
	}

	set, err := s.Load(ctx)
	if err != nil {
		return nil, err
	}
	if missing := schema.Missing(set); len(missing) > 0 {
		return nil, domain.SecretsError(domain.ErrSecretNotFound,
			"required secret(s) not set: %s", strings.Join(missing, ", "))
	}

	dirMode := fs.FileMode(0o700)
	if s.RenderDirMode != nil {
		dirMode = s.RenderDirMode()
	}
	files, err := renderToDisk(targetDir, dirMode, schema, set)
	if err != nil {
		return files, err
	}
	if s.RenderOwner != nil {
		if err := os.Lchown(targetDir, owner[0], owner[1]); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	failure := s.RenderFailsAfterWriting
	s.RenderFailsAfterWriting = nil
	s.mu.Unlock()
	if failure != nil {
		return nil, failure
	}
	return files, nil
}

func (s *SecretStore) Recipients(ctx context.Context) ([]ports.Recipient, error) {
	if err := s.fail("Recipients"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ports.Recipient, len(s.recipients))
	copy(out, s.recipients)
	return out, nil
}

func (s *SecretStore) AddRecipient(ctx context.Context, r ports.Recipient) error {
	if err := s.fail("AddRecipient"); err != nil {
		return err
	}
	if err := s.ValidateRecipient(r.PublicKey); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := []string{r.PublicKey}
	for _, existing := range s.recipients {
		if existing.PublicKey == r.PublicKey {
			return nil
		}
		keys = append(keys, existing.PublicKey)
	}
	// One suite, as the real store holds (RFC 0077 §5.2).
	if _, err := agecrypt.ValidateSet(agecrypt.Unique(keys)); err != nil {
		return err
	}
	s.recipients = append(s.recipients, r)
	return nil
}

// SetMachineRecipient replaces this machine's own recipient, for a test whose
// documents are encrypted to a real identity.
func (s *SecretStore) SetMachineRecipient(publicKey string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.recipients {
		if r.Kind == ports.RecipientMachine {
			s.recipients[i].PublicKey = publicKey
		}
	}
}

func (s *SecretStore) RemoveRecipient(ctx context.Context, r ports.Recipient) error {
	if err := s.fail("RemoveRecipient"); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var remaining []ports.Recipient
	found := false
	for _, existing := range s.recipients {
		if existing.PublicKey == r.PublicKey {
			found = true
			if existing.Kind == ports.RecipientMachine {
				return domain.SecretsError(nil,
					"refusing to remove this machine's own recipient key")
			}
			continue
		}
		remaining = append(remaining, existing)
	}
	if !found {
		return domain.SecretsError(domain.ErrNotFound, "not a recipient")
	}
	if len(remaining) == 0 {
		return domain.SecretsError(nil, "refusing to remove the last recipient")
	}
	s.recipients = remaining
	return nil
}

// ReencryptFor replaces the recipient set wholesale.
//
// It applies the two rules that are not about cryptography -- an empty set is
// refused, keys are validated and de-duplicated -- and deliberately does not
// apply RemoveRecipient's refusals, matching the real store: this is the method
// recovery uses to drop a machine key whose host no longer exists.
func (s *SecretStore) ReencryptFor(ctx context.Context, recipients []ports.Recipient) error {
	if err := s.fail("ReencryptFor"); err != nil {
		return err
	}
	if len(recipients) == 0 {
		return domain.SecretsError(nil, "refusing to re-encrypt for an empty recipient set").
			WithHint("the secret state would become permanently undecryptable")
	}

	next := make([]ports.Recipient, 0, len(recipients))
	seen := map[string]bool{}
	for _, r := range recipients {
		if err := s.ValidateRecipient(r.PublicKey); err != nil {
			return err
		}
		if seen[r.PublicKey] {
			continue
		}
		seen[r.PublicKey] = true
		if r.Kind == "" {
			r.Kind = ports.RecipientOperator
		}
		next = append(next, r)
	}
	keys := make([]string, 0, len(next))
	for _, r := range next {
		keys = append(keys, r.PublicKey)
	}
	if _, err := agecrypt.ValidateSet(keys); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.recipients = next
	return nil
}

// This fake deliberately does NOT implement ports.RecoverableSecretStore.
//
// Every question that capability exists to answer is a question about
// cryptography: can this offline key open this state, does a re-encryption
// leave the new machine able to read it, is what an export carries actually
// ciphertext. A fake holding plaintext in a map can answer none of them, and
// one that returned plausible values would let the recovery scenario -- the
// test the whole feature exists for -- pass without proving anything.
//
// So `installation import` refuses a fake store, and the recovery path is
// proven end to end against the real sops-age store with real age keys in
// TestRecoveryRebuildsAMachineFromAnOfflineKey.

// SetChanged backdates a secret's last-changed timestamp, so a test can put a
// secret past a rotation period without waiting ninety days for it.
func (s *SecretStore) SetChanged(name string, when time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.changed[name] = when
}

// Seed sets values directly, for test arrangement.
func (s *SecretStore) Seed(values map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range values {
		s.values[k] = v
		s.changed[k] = s.Now()
	}
}

// EnsureIdentity creates the machine identity if absent and returns its public
// half. Idempotent, matching the real store: regenerating would orphan every
// encrypted value.
func (s *SecretStore) EnsureIdentity(ctx context.Context, suite string) (string, error) {
	if err := s.fail("EnsureIdentity"); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, r := range s.recipients {
		if r.Kind == ports.RecipientMachine {
			return r.PublicKey, nil
		}
	}
	machine := ports.Recipient{PublicKey: fakeMachineKey(agecrypt.Suite(suite)), Kind: ports.RecipientMachine}
	s.recipients = append(s.recipients, machine)
	return machine.PublicKey, nil
}

// IdentityPublicKey returns the machine key without creating one.
func (s *SecretStore) IdentityPublicKey(ctx context.Context) (string, error) {
	if err := s.fail("IdentityPublicKey"); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, r := range s.recipients {
		if r.Kind == ports.RecipientMachine {
			return r.PublicKey, nil
		}
	}
	return "", domain.SecretsError(domain.ErrNotFound, "no machine identity exists")
}

// fakeMigration is a migration's staged set, held in memory: the staged
// recipients and the values as staging found them, which a commit installs as
// the real store's does, and whether a commit wrote its intent and stopped.
type fakeMigration struct {
	staged   []ports.Recipient
	values   map[string]string
	pending  bool
	previous bool
}

var _ ports.SecretSuiteMigrator = (*SecretStore)(nil)

// BeginMigration is the real store's, without a lock to take.
func (s *SecretStore) BeginMigration(ctx context.Context) (ports.SecretMigration, func(), error) {
	if err := s.fail("BeginMigration"); err != nil {
		return nil, nil, err
	}
	return &secretMigration{s: s}, func() {}, nil
}

// MigrationPending reports a commit that wrote its intent and stopped.
func (s *SecretStore) MigrationPending() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.migration.pending, nil
}

// PreviousLeft names the old files a commit kept, as the real store's paths.
func (s *SecretStore) PreviousLeft() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.migration.previous {
		return nil, nil
	}
	return []string{"age/identity.previous", "secrets.sops.yaml.previous", "secrets.recipients.yaml.previous"}, nil
}

// FinishMigration removes them, refusing while an intent exists.
func (s *SecretStore) FinishMigration(ctx context.Context) error {
	if err := s.fail("FinishMigration"); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.migration.pending {
		return domain.SecretsError(nil, "a migration of the secret state did not finish")
	}
	s.migration.previous = false
	return nil
}

// StopCommitAfterIntent makes the next commit write its intent and return err
// before it moves anything, as a crash (domain.ErrInterrupted) or a failure
// there would leave it.
func (s *SecretStore) StopCommitAfterIntent(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopCommit = err
}

// StopSettleAfterRemoving makes the next settle remove the intent and return
// err, as a crash before the step's success was journaled would leave it.
func (s *SecretStore) StopSettleAfterRemoving(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopSettle = err
}

// RecoveryChallenge is derived, as the real store's is, from the machine key
// rather than its identity, which the fake does not keep.
func (s *SecretStore) RecoveryChallenge(ctx context.Context, installationID, recipient string) (string, error) {
	machine, err := s.IdentityPublicKey(ctx)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(machine + "\x00" + installationID + "\x00" + recipient))
	return hex.EncodeToString(sum[:12]), nil
}

// secretMigration stages in memory.
type secretMigration struct {
	s *SecretStore
}

func (m *secretMigration) Stage(ctx context.Context, suite string, keep []ports.Recipient) (string, error) {
	if err := m.s.fail("Stage"); err != nil {
		return "", err
	}
	machine := ports.Recipient{PublicKey: fakeMachineKey(agecrypt.Suite(suite)), Kind: ports.RecipientMachine}
	m.s.mu.Lock()
	defer m.s.mu.Unlock()
	if m.s.migration.pending {
		return "", domain.Internal(nil, "the secret state is being committed and cannot be staged again")
	}
	m.s.migration.staged = append([]ports.Recipient{machine}, keep...)
	m.s.migration.values = maps.Clone(m.s.values)
	return machine.PublicKey, nil
}

func (m *secretMigration) Verify(ctx context.Context, suite string, schema domain.SecretSchema, scratch string) error {
	if err := m.s.fail("Verify"); err != nil {
		return err
	}
	m.s.mu.Lock()
	defer m.s.mu.Unlock()
	if len(m.s.migration.staged) == 0 {
		return domain.SecretsError(nil, "nothing is staged")
	}
	return nil
}

func (m *secretMigration) Commit(ctx context.Context) error {
	if err := m.s.fail("Commit"); err != nil {
		return err
	}
	m.s.mu.Lock()
	defer m.s.mu.Unlock()
	if len(m.s.migration.staged) == 0 {
		return domain.SecretsError(nil, "nothing is staged")
	}
	m.s.migration.pending = true
	if err := m.s.stopCommit; err != nil {
		m.s.stopCommit = nil
		return err
	}
	m.s.recipients, m.s.migration.staged = m.s.migration.staged, nil
	m.s.values, m.s.migration.values = m.s.migration.values, nil
	m.s.migration.previous = true
	return nil
}

func (m *secretMigration) Settle(ctx context.Context) error {
	m.s.mu.Lock()
	defer m.s.mu.Unlock()
	m.s.migration.pending = false
	if err := m.s.stopSettle; err != nil {
		m.s.stopSettle = nil
		return err
	}
	return nil
}

func (m *secretMigration) Discard(ctx context.Context) error {
	m.s.mu.Lock()
	defer m.s.mu.Unlock()
	m.s.migration.staged = nil
	return nil
}

// ValidateRecipient is the real store's parse, both suites, so a test using a
// key production would refuse fails the way production would.
func (s *SecretStore) ValidateRecipient(key string) error {
	if strings.TrimSpace(key) == "" {
		return domain.SecretsError(nil, "the recipient key is empty")
	}
	return agecrypt.ValidateRecipient(key)
}
