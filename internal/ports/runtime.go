// Package ports declares the interfaces the lifecycle layer speaks to.
//
// Interfaces are declared here by the consumer, not by the implementation:
// adapters satisfy them implicitly. The lifecycle layer imports only this
// package, so replacing Compose with another runtime never touches lifecycle
// logic.
//
// Every method takes a context as its first argument, and no method may block
// indefinitely -- cancellation must always reach the external tool.
package ports

import (
	"context"
	"encoding/hex"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
)

// Runtime is the container runtime: bringing services up, running one-shot
// jobs, and reporting what is running.
//
// v1 is compose. Later: podman-compose, systemd-quadlet, single-node k3s.
type Runtime interface {
	// Name reports which runtime this adapter is, matching the key a
	// manifest declares it under.
	//
	// It exists so the lifecycle layer can refuse an installation whose
	// recorded runtime this adapter is not (RFC 0023 decision 5). The
	// alternative was comparing against a literal up there, which is the
	// branch on a runtime's name decision 7 forbids -- an adapter reporting
	// its own name is data, and the comparison stays a comparison of two
	// values neither of which the lifecycle layer has to recognise.
	//
	// Thirteenth method on this port. §6's escape hatch counts new methods
	// forced by the *second adapter*, and this one is forced by the refusal
	// rather than by Quadlet; recorded so the count is honest when that test
	// is applied.
	Name() string

	// Validate parses and checks the runtime configuration without any
	// side effects, returning the fully resolved form for the plan view.
	Validate(ctx context.Context, cfg RuntimeConfig) (Rendered, error)

	// Pull fetches images. References are digests, so a successful pull is
	// reproducible.
	Pull(ctx context.Context, cfg RuntimeConfig, images []string) error

	// Up converges the project to running and waits for health. It is
	// idempotent: calling it on an already-converged project is a no-op.
	Up(ctx context.Context, cfg RuntimeConfig, opts UpOptions) error

	// Down stops the project. It never removes volumes unless
	// DownOptions.Volumes is set, and that flag may only originate at the
	// CLI layer behind an explicit operator confirmation.
	Down(ctx context.Context, cfg RuntimeConfig, opts DownOptions) error

	// Restart restarts the named services, or all of them when empty.
	Restart(ctx context.Context, cfg RuntimeConfig, services []string) error

	// Stop halts the named services without removing their definitions,
	// networks or volumes. Empty stops the whole project.
	//
	// Distinct from Down, which tears the project down: this is the half of
	// the pair that a backup uses to quiesce writers before reading their
	// storage, and it has to be reversible by Start without changing what
	// runs.
	//
	// What it keeps is the definition each service was created from, the
	// values it was created with, and every declared volume. A container's
	// writable layer is not among them: under Quadlet a stop removes the
	// container and Start runs a new one from the same unit and values
	// (RFC 0023 row 29).
	Stop(ctx context.Context, cfg RuntimeConfig, services []string, timeout time.Duration) error

	// Start starts services Stop halted, without reconciling against the
	// declared configuration.
	//
	// Deliberately not Up: Up converges, which may recreate a container
	// whose definition has drifted. Resuming a stack after a backup must
	// put back what was stopped, from the definition and the values it was
	// created with, even when cfg now carries others -- an operation that
	// quietly applied a changed definition as a side effect of taking a
	// backup would be a backup that changed the deployment.
	Start(ctx context.Context, cfg RuntimeConfig, services []string) error

	// RunOneShot runs a service to completion -- migrations, admin jobs.
	RunOneShot(ctx context.Context, cfg RuntimeConfig, service string, opts RunOptions) (ExitResult, error)

	// Exec runs a command inside an already-running service.
	Exec(ctx context.Context, cfg RuntimeConfig, service string, argv []string) (ExitResult, error)

	// ExecInteractive runs a command inside an already-running service with
	// the caller's streams, for as long as it runs (RFC 0050 P2). A command
	// that exits non-zero returns its code and a nil error, as Exec does;
	// the error is a session that could not run. A runtime that cannot hold
	// one returns domain.ErrUnsupported.
	ExecInteractive(ctx context.Context, cfg RuntimeConfig, service string, argv []string, streams ExecIO) (int, error)

	// Status reports the state of every service in the project. A one-off
	// run's container, a task's or a migration's, is no service. One that
	// cannot hold a volume open (ServiceState.OccupiesVolume) is never
	// reported, or a run killed midway would fail the next start check
	// (#700). One still running is reported under its service, with its
	// container and marked OneOff, since it may hold a volume a restore
	// would write (#704).
	Status(ctx context.Context, cfg RuntimeConfig) ([]ServiceState, error)

	// Logs streams service logs. The caller closes the reader.
	//
	// The stream is line-oriented and each line is framed:
	//
	//	<container><spaces>| [<RFC 3339 instant> ]<text>
	//
	// The container prefix is not decoration -- it is the only thing that
	// says which of a scaled service's replicas wrote a line, and the
	// manager parses it to build the structured form of `morzer logs`. The
	// instant is present exactly when LogOptions.Timestamps was set. A
	// runtime that framed its lines some other way would produce a
	// structured stream whose every record was attributed to nothing, so
	// the framing is part of this contract and the runtime contract suite
	// asserts it. Docker Compose sometimes writes NUL bytes right after the
	// `| ` (#743); the manager drops them there, and the suite reads a line
	// the same way.
	Logs(ctx context.Context, cfg RuntimeConfig, opts LogOptions) (io.ReadCloser, error)

	// Stats reports resource use per container, sampled once.
	//
	// A sample, not a stream: the caller decides the cadence, and a port
	// that returned a channel would put the refresh policy in the adapter,
	// where a second implementation would choose differently.
	//
	// A runtime with no notion of resource accounting wraps
	// domain.ErrUnsupported rather than returning an empty slice. The two
	// look identical in a table and mean opposite things -- "this cannot be
	// answered here" and "nothing is running" -- and the second is the wrong
	// thing to show somebody diagnosing load.
	//
	// Mandatory rather than an optional capability like VolumeCapturer,
	// because every runtime this port targets is a container runtime and
	// every container runtime accounts for a container's memory. What varies
	// is whether the adapter can reach the accounting, which is a refusal
	// with a reason and not an interface it declines to implement.
	Stats(ctx context.Context, cfg RuntimeConfig) ([]ServiceStats, error)
}

// RuntimeConfig identifies which project the operation acts on. It is passed
// per call rather than held in the adapter so one adapter instance can serve
// several projects, and so the adapter holds no mutable state.
type RuntimeConfig struct {
	// Product is what this deployment is called, and it is here so an
	// adapter has something to name things after.
	//
	// It replaces the Compose project name this struct used to carry. A
	// project is Compose's grouping primitive and Quadlet has none -- a unit
	// prefix is a naming convention, not a handle -- so a field spelling one
	// runtime's answer was this layer deciding a question only the adapter
	// can be asked. What the manager knows is the product's name; what the
	// runtime does with it, including whether an option overrides it, is the
	// adapter's (RFC 0023 §2.2).
	Product string

	// Options are the manifest's per-runtime settings, verbatim.
	//
	// Bounded in shape by domain validation -- identifier keys, single-line
	// values -- and uninterpreted from there to here. An adapter reads the
	// keys it knows and refuses the ones it does not from Validate, which is
	// the only place the question can be answered.
	Options map[string]string

	// Files are absolute paths to the Compose files, in merge order.
	Files []string

	// WorkingDir is the release root. Relative paths inside Compose files
	// resolve against it.
	WorkingDir string

	// Env is passed to the runtime process, typically carrying the
	// variables Compose files interpolate. It never contains secret
	// values: a secret reaches a container as a file, or through an env
	// file named in EnvFiles, never through this map.
	Env map[string]string

	// EnvFiles maps each service that takes a secret as an environment
	// variable to the env file it reads (RFC 0064). Paths, never values:
	// the values are in the files.
	EnvFiles map[string]string

	// EnvFileVariables is, for each service in EnvFiles, the variables its
	// env file sets, sorted: names, never values.
	EnvFileVariables map[string][]string

	// Profiles are runtime-level service profiles, distinct from the
	// manifest's deployment profiles (which select files, not services).
	Profiles []string

	// SecretReaders are the services a secret's declaration names, sorted.
	// Each reads a rendered secret, a file or an env file, from a directory
	// a boot clears, so it cannot start before the manager has rendered
	// again (RFC 0074 decision 20). AllReadSecrets says a declaration names
	// no service, so any may read one.
	SecretReaders  []string
	AllReadSecrets bool

	// Images is the reference the manifest pins for each image it declares,
	// by name: what a native runtime finds a payload by, where Env carries a
	// bundled image only as its local alias (RFC 0074 §5.3).
	Images map[string]string
}

// ReadsSecret is whether service reads a rendered secret.
func (c RuntimeConfig) ReadsSecret(service string) bool {
	return c.AllReadSecrets || slices.Contains(c.SecretReaders, service)
}

// EnvFileFormatter is a runtime that can hand a container a secret through an
// env file, and writes each line in the form its own CLI reads back byte for
// byte: Compose interpolates `$` in an unquoted value, and Podman takes the
// rest of the line as it is (RFC 0064 decision 13).
type EnvFileFormatter interface {
	EnvFileLine(variable, value string) string
}

// Rendered is the resolved configuration Validate produces.
type Rendered struct {
	// Config is the merged configuration in canonical form. The value of a
	// variable an env file delivers is replaced by its fingerprint before
	// it leaves the adapter (RFC 0067 decision 4).
	Config []byte

	// Services are the service names the merged configuration defines.
	Services []string

	// Environment is, for each service, every variable its container gets
	// as the runtime resolves it: the name and a digest of the value, never
	// the value (RFC 0067 decision 1).
	Environment map[string][]ResolvedVariable
}

// ResolvedVariable is one variable a container gets.
type ResolvedVariable struct {
	Name string

	// Digest is the SHA-256 of the value. It stays in memory and is never
	// printed: what a message shows is Fingerprint.
	Digest [32]byte

	// Bare is a name passed with no value of its own, which the runtime
	// fills from its own environment when the container starts.
	Bare bool
}

// Fingerprint is the short form `secret list` shows for the same value.
func (v ResolvedVariable) Fingerprint() string { return hex.EncodeToString(v.Digest[:])[:12] }

type UpOptions struct {
	// Services limits the operation; empty means the whole project.
	Services []string

	// Wait blocks until the containers are running, and healthy where they
	// have a healthcheck. With Services set, it waits on those services
	// only: their dependencies are started and converged, and waited on only
	// as far as the services declare (`condition: service_healthy` holds the
	// start), so one already unhealthy does not fail a change that does not
	// touch it (#351).
	Wait bool

	// WaitTimeout bounds that wait. Zero means the context's deadline
	// governs.
	WaitTimeout time.Duration

	// RemoveOrphans deletes containers belonging to the project but no
	// longer declared -- normal after a release changes its service list.
	RemoveOrphans bool

	// ForceRecreate replaces the containers even when their definition is
	// unchanged. A service that reads a value from a rendered file has an
	// unchanged definition after the file changes, so a plain Up leaves it
	// running the old value.
	ForceRecreate bool

	// Reconnect connects each of the services' containers to every existing
	// network its service declares and it is not on, before the up. A start
	// that failed half-way can leave a container disconnected from a network
	// that the next up re-creates, and Docker refuses to disconnect it a
	// second time (#474). Connected again, the up disconnects it and replaces
	// it with its volumes, where removing it would lose an anonymous one. A
	// runtime that never re-creates a network has nothing to reconnect.
	Reconnect bool
}

type DownOptions struct {
	// Volumes destroys named volumes. This deletes application data, so
	// the flag must trace back to an explicit operator confirmation.
	Volumes bool

	RemoveOrphans bool
	Timeout       time.Duration
}

type RunOptions struct {
	Argv    []string
	Env     map[string]string
	Timeout time.Duration

	// Remove deletes the container after it exits, and the containers of
	// on-demand dependencies it started that completed successfully. Off
	// when the caller wants to inspect a failed job.
	Remove bool

	// Started are the services the configuration starts, as Validate
	// reported them for the same configuration. A runtime that would ask
	// for them again to tell an on-demand dependency from a started one
	// takes them instead (#575). Empty means not known, and it asks.
	Started []string

	// Mounts are host files put into the container, for a task's inputs
	// (RFC 0041). A runtime that cannot mount one must refuse the run, not
	// start the container without it.
	Mounts []Mount
}

// ExecIO is what an interactive session reads and writes.
type ExecIO struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer

	// TTY asks for a terminal. The caller sets it only when its stdin and
	// stdout are both terminals.
	TTY bool
}

// Mount is one host path in a one-off container.
type Mount struct {
	Source   string
	Target   string
	ReadOnly bool
}

type LogOptions struct {
	Services []string
	Follow   bool
	Tail     int
	Since    time.Time

	// Timestamps asks the runtime to prefix each line with the instant the
	// container emitted it.
	//
	// Off for the human stream, where the runtime's own layout is what an
	// operator is used to reading, and on for the structured one: a record
	// carrying a `ts` field has to get that instant from the container, and
	// the moment the manager happened to read the line is a different fact
	// wearing the same name.
	Timestamps bool
}

// LogLine is one framed line of a log stream, taken apart.
//
// The text is what the container wrote; everything else is the frame around it,
// which the manager reads so that a machine consumer does not have to.
type LogLine struct {
	// At is when the container emitted the line, and zero when the stream
	// was not asked for timestamps -- never the moment the manager read it,
	// which is a different fact wearing the same name.
	At time.Time `json:"ts,omitzero"`

	// Container is the instance that wrote the line. Service is which
	// service it belongs to, and empty when the line's container is not one
	// the project reported -- a container renamed by `container_name:`, or
	// a line the runtime itself wrote about the stream.
	Container string `json:"container,omitempty"`
	Service   string `json:"service,omitempty"`

	Text string `json:"line"`
}

// ServiceStats is one container's resource use at one instant.
//
// One row per container and never an aggregate. `docker stats` reports
// containers, so a scaled service is several rows -- and a row keyed by service
// alone would silently print one replica's numbers under the service's name.
// Summing is the caller's decision, and not every sum means anything: memory
// adds, a memory limit does not.
type ServiceStats struct {
	// Service is the Compose service; Container and Replica say which
	// instance of it this row is.
	Service   string `json:"service"`
	Container string `json:"container"`

	// Replica is the instance number a runtime that scales a service
	// assigns, and zero when the runtime does not name one. Omitted rather
	// than printed as 0, which would read as a replica index.
	Replica int `json:"replica,omitempty"`

	CPUPercent float64 `json:"cpu_percent"`

	// MemoryBytes is the working set. MemoryLimit is the ceiling the
	// runtime reports, which for a container with no limit of its own is
	// the host's memory rather than zero -- that is what the runtime
	// answers, and inventing "unlimited" from it would be this layer
	// guessing.
	MemoryBytes int64 `json:"memory_bytes"`
	MemoryLimit int64 `json:"memory_limit,omitempty"`

	// The four IO counters, and nil where the host does not account for
	// them -- block IO under a rootless daemon, above all, which is an
	// ordinary configuration and not a fault.
	//
	// Pointers because zero is a real reading: a container that has written
	// nothing reports 0, and a host that cannot say must not be reported as
	// one that can.
	NetRxBytes *int64 `json:"net_rx_bytes"`
	NetTxBytes *int64 `json:"net_tx_bytes"`
	BlockRead  *int64 `json:"block_read_bytes"`
	BlockWrite *int64 `json:"block_write_bytes"`
}

// ExitResult is the outcome of a process the runtime ran on the caller's
// behalf. A non-zero ExitCode is data, not an error: the caller decides
// whether it means failure.
type ExitResult struct {
	ExitCode int
	Stdout   string
	Stderr   string

	// Output is the last lines of both streams: in the order they arrived
	// where the runtime reads the two as they are written, and stdout's
	// last lines, then stderr's, where the process writes each stream to a
	// file of its own, which keeps no order between them. A failure is
	// quoted from here rather than from Stderr, because a runtime may write
	// its own progress to stderr ahead of anything the process says, and a
	// process that reports its failure on stdout would then be quoted as
	// the runtime's progress.
	Output string

	// Truncated says Stdout or Stderr holds only the start of what the
	// process wrote. The runtime keeps a bounded head of each stream, so a
	// caller handing the output on must say when that is not all of it.
	Truncated bool

	Duration time.Duration
}

func (r ExitResult) OK() bool { return r.ExitCode == 0 }

// ServiceHealth is the health a runtime reports for a container.
type ServiceHealth string

const (
	HealthUnknown   ServiceHealth = "unknown"
	HealthStarting  ServiceHealth = "starting"
	HealthHealthy   ServiceHealth = "healthy"
	HealthUnhealthy ServiceHealth = "unhealthy"
	HealthNone      ServiceHealth = "none" // no healthcheck declared
)

type ServiceState struct {
	Name string `json:"name"`

	// Container is the instance this state describes, and empty when the
	// runtime does not name one.
	//
	// A service is not one container: a scaled service is several, and
	// every one of them appears here under the same Name. Without the
	// instance there is nothing to tell two rows apart, and nothing to
	// attribute a log line to.
	Container string `json:"container,omitempty"`

	Image    string        `json:"image,omitempty"`
	State    string        `json:"state"` // running, exited, created, ...
	Health   ServiceHealth `json:"health"`
	ExitCode int           `json:"exit_code,omitempty"`
	Status   string        `json:"status,omitempty"` // human-readable, e.g. "Up 3 hours"

	// OneOff marks the container of a one-off run, a task's or a
	// migration's, still going under Name. Stop and Start do not reach it,
	// so a cold capture cannot stop it and must wait for it instead (#704).
	OneOff bool `json:"one_off,omitempty"`
}

// Running reports whether the service is up and not unhealthy. A service with
// no healthcheck counts as running when its state says so -- absence of a
// probe is not evidence of illness.
func (s ServiceState) Running() bool {
	return s.State == "running" && s.Health != HealthUnhealthy
}

// OccupiesVolume reports whether this service may still hold a volume open.
//
// Deliberately not Running(): an unhealthy container still holds its files, and
// a *paused* one is frozen mid-write with its handles open -- neither running
// nor stopped. A restore that asked Running() would untar straight over a
// volume a paused container was holding.
//
// Enumerated by what does *not* occupy, so a state this manager has never seen
// -- a new one from a later runtime -- refuses a restore rather than permitting
// one. Refusing is the safe direction.
//
// It lives on the port rather than in the backup engine because the states are
// the runtime's vocabulary, and every implementation of Runtime is held to the
// same reading of them by the contract suite.
func (s ServiceState) OccupiesVolume() bool {
	switch normaliseServiceState(s.State) {
	case StateExited, StateCreated, StateDead, "":
		// Nothing started, nothing left running, or no container at
		// all: no handles into the volume.
		return false
	default:
		// running, paused, restarting, removing -- and anything new.
		return true
	}
}

// Quiescible reports whether this service can be stopped for a backup *and
// started again afterwards*.
//
// Narrower than OccupiesVolume, and conservative in the opposite direction. The
// two questions are not the same one: "might this hold the volume open" must
// count an unrecognised state, while "can I stop this and put it back" must
// not.
//
// `removing` is why the pair exists. It occupies the volume, so a restore
// refuses against it -- but stopping it and starting it back fails, because by
// then there is no container to start. Collapsing the two turned a transient
// state into a failed nightly backup reporting that the deployment was down.
func (s ServiceState) Quiescible() bool {
	switch normaliseServiceState(s.State) {
	case StateRunning, StatePaused, StateRestarting:
		return true
	default:
		return false
	}
}

// The container states a runtime may report. Compose lowercases them; the
// vocabulary is Docker's and these are the ones the manager reasons about.
const (
	StateRunning    = "running"
	StatePaused     = "paused"
	StateRestarting = "restarting"
	StateRemoving   = "removing"
	StateExited     = "exited"
	StateCreated    = "created"
	StateDead       = "dead"
)

func normaliseServiceState(state string) string {
	return strings.ToLower(strings.TrimSpace(state))
}

// RegistryProber is an optional capability a Runtime may implement: checking
// that an image's registry is reachable without transferring any layers.
//
// It is a separate interface rather than a Runtime method because not every
// runtime has a registry to probe, and a mandatory method would force every
// adapter to implement a stub. Callers type-assert and degrade gracefully when
// the assertion fails.
type RegistryProber interface {
	ProbeRegistry(ctx context.Context, imageRef string) error
}

// ImageInspector reports whether an image is already on this machine.
//
// It exists for the question an operator has to answer *before* losing network
// access, not after: will this deployment come up on a host that cannot reach a
// registry. `apply --startup` already skips pulls when images are local, so the
// capability is there — what was missing was any way to find out beforehand,
// which meant discovering it at the moment nothing could be done about it.
//
// Optional for the same reason as RegistryProber: a runtime with no local image
// store has nothing to answer, and a mandatory method would make it lie.
type ImageInspector interface {
	// HasImage reports whether imageRef is present locally. An image that
	// cannot be checked is reported as an error rather than as absent:
	// "not here" and "cannot tell" lead an operator to different actions.
	HasImage(ctx context.Context, imageRef string) (bool, error)
}

// ToolRequirer names the host tools this runtime needs before there is
// anything to run.
//
// It exists for one question `doctor` has to answer with no installation on the
// machine: what does `init` need next. That branch used to name a tool
// directly, which was the lifecycle layer stating which runtime this machine
// will use -- a leak with no runtime's name in it, and therefore one no checker
// can see (RFC 0023 §2.2). Asking the wired adapter turns it back into data the
// adapter owns.
//
// Optional and type-asserted like the capabilities around it, and here the
// decline is a real answer rather than a courtesy: a runtime that is not a
// separate binary on this host -- one built into the manager, or reached over a
// socket -- has no tool to name, and a mandatory method would make it invent
// one. A caller that gets no answer checks nothing rather than guessing.
//
// The names are the same vocabulary `requirements.tools` uses, because they are
// looked up in the same catalogue.
type ToolRequirer interface {
	// RequiredTools names the tools, in the order an operator should see
	// them. Empty means the same as not implementing the interface.
	RequiredTools() []string
}

// ToolFloorer names the oldest version of a required tool a runtime can drive,
// where one exists.
//
// Optional beside ToolRequirer: a runtime whose tools work at any version a
// release would ask for has no floor to name, and a release states its own in
// `requirements.tools`. For §6's count it is the second addition the second
// adapter forced, after EngineUnitNamer: Quadlet gained what the adapter relies
// on in Podman 5.0 and 5.3 (.telltale/logs/quadlet-podman-floor.md).
type ToolFloorer interface {
	// ToolFloors maps a tool, named as RequiredTools names it, to the
	// constraint its version must meet. A tool left out has no floor.
	ToolFloors() map[string]domain.Constraint
}

// HookVarSupplier names the hook variables this runtime contributes.
//
// The hook ABI has a core set every installation gets, and this is how a
// runtime adds to it. `<PRODUCT>_COMPOSE_PROJECT` used to be core: it is
// Compose's grouping primitive, published to every vendor hook, and absent
// under a runtime with no projects — so the core ABI was promising a value one
// runtime could not mean (RFC 0023 §2.2, which called it the expensive one).
//
// Supplied rather than renamed. The name is what a vendor's hook already
// writes, and it stays exactly that on a Compose installation; what changes is
// who promises it. On a runtime that supplies nothing, the variable is absent,
// which is the honest answer and the one a hook can test for.
//
// Keys are unprefixed suffixes — `COMPOSE_PROJECT`, not
// `DEMO_COMPOSE_PROJECT`. The caller applies the product's namespace, because
// the namespace is the manager's and an adapter that built it would be a second
// implementation of HookEnv.Var.
type HookVarSupplier interface {
	// HookVars returns this runtime's contribution for one configuration.
	// An empty map and a nil map mean the same thing: nothing to add.
	HookVars(cfg RuntimeConfig) map[string]string
}

// OptionResolver answers what a runtime will actually read from the options it
// is given.
//
// The manager records the options an installation was created with and refuses
// a release that changes them, because they name durable things -- under
// Compose the project is the prefix on every volume (RFC 0023 decision 16).
// That comparison was made against the *declared* map, and declared is not what
// the runtime reads: a value the vendor omitted and a value the vendor wrote
// out in full can name the same thing, and the manager cannot tell, because
// knowing that `project` falls back to the product name is exactly the
// knowledge decision 7 keeps out of these layers.
//
// So the adapter is asked. Given a configuration it returns the options as it
// will read them, with its own defaults filled in, and the manager compares
// those. A release that spells out a value that was already in force is applied
// rather than refused; a release that changes one is refused as before.
//
// Optional and type-asserted like the capabilities around it. A runtime that
// declines has no defaults worth naming, and the manager falls back to
// comparing what was declared -- the behaviour before this interface existed,
// which over-refuses rather than under-refuses.
type OptionResolver interface {
	// ResolveOptions returns cfg.Options with this runtime's defaults
	// applied.
	//
	// Every key it was given must survive, including ones this runtime does
	// not understand: an unknown key is still compared, and a resolver that
	// dropped one would hide a change rather than resolve it. Refusing an
	// unknown key is Validate's job, and happens later.
	//
	// It must not write into cfg.Options. The caller may be holding an
	// installation's recorded baseline, and a map edited here is a map that
	// gets persisted -- so resolving is a question that must leave no trace.
	// The manager passes a copy rather than trusting this, because a contract
	// the boundary cannot enforce is one every future adapter can break.
	ResolveOptions(cfg RuntimeConfig) map[string]string
}

// OptionlessRuntime is a runtime that reads no options: its Validate refuses
// any (RFC 0023 decision 15). Options an installation recorded for it were
// never read, so the manager compares none against a release, and clears them
// once under the lock with a warning naming them (decision 16).
//
// Optional and type-asserted like the capabilities around it. A runtime that
// does not implement it reads its options, and they are compared.
type OptionlessRuntime interface {
	// TakesNoOptions marks the runtime; it is never called.
	TakesNoOptions()
}

// ImageIngester loads the images a bundle carries into the local image store.
//
// Optional and type-asserted, like the capabilities above, and for a sharper
// reason than theirs: ingest is the most runtime-specific operation in this
// interface. It exists because a local image store has an idea of which
// registry an image came from, and a bundle is not a registry -- so the way in
// is whatever that particular runtime's store will accept. A runtime with no
// local store has nothing to ingest into, and a mandatory method would make it
// answer a question it cannot have.
//
// The contract is about the outcome, not the mechanism: after IngestImages
// returns without error, every image named in refs resolves locally under the
// name domain.ImageSpec.LocalAlias derives for it. How the bytes got there is
// the adapter's business.
type ImageIngester interface {
	// IngestImages makes the images in an OCI layout resolvable locally.
	//
	// layoutDir is the layout -- the directory holding oci-layout,
	// index.json and blobs/. refs are the images to ingest, by the
	// reference the manifest pins; the implementation derives from each
	// the digest to fetch and the local name to leave behind, so that the
	// caller and the adapter cannot disagree about either.
	//
	// Idempotent: an image already present is not fetched again, which is
	// what lets a failed update be retried without re-reading gigabytes.
	IngestImages(ctx context.Context, layoutDir string, refs []string) error
}

// ImageRemover removes a name from the local image store.
//
// Optional and type-asserted, like ImageInspector and ImageIngester: a runtime
// with no local store has nothing to remove, and a mandatory method would make
// it answer a question it cannot have. Used only for the images of releases a
// prune removed (RFC 0031); deciding which names may go is the caller's.
type ImageRemover interface {
	// RemoveImage removes ref from the local store. Never forced. A
	// reference the store refuses because a container uses its image is
	// domain.ErrImageInUse, which the caller reports as kept and does not
	// retry. Idempotent: a reference already absent is not an error,
	// because the name is gone either way.
	RemoveImage(ctx context.Context, ref string) error
}

// PayloadCollector removes what a native runtime keeps for an installation's
// releases that it keeps no longer: the payloads it unpacked and the copies of
// programs it made (RFC 0074 decision 35).
//
// Optional and type-asserted, like ImageRemover, and called where a prune
// removes a pruned release's images, after the directories. kept is every
// release the installation keeps, and the caller withholds the call when any
// of them cannot be read: a release nobody can read names payloads nobody can
// see. The caller holds the installation's lock.
type PayloadCollector interface {
	CollectPayloads(ctx context.Context, kept []domain.Release) error
}

// HostChecker gives doctor the checks of a runtime that drives the host
// itself, which no engine answers for: a native runtime's identities and what
// it runs programs from (RFC 0074 decisions 26 and 27).
//
// Optional and type-asserted. stopped says `morzer stop` holds the
// installation, so what it stopped is no finding.
type HostChecker interface {
	HostChecks(cfg RuntimeConfig, stopped bool) []HostCheck
}

// HostCheck is one of a runtime's doctor checks. Run gives what passed, or
// the problems it found and what to do about them.
type HostCheck struct {
	ID          string
	Description string
	// WarnOnly makes a failure a warning.
	WarnOnly bool
	Run      func(ctx context.Context) (passed string, problems []string, remedy string)
}

// HostReleaser is a runtime that makes something on the host for an
// installation beyond its services, as launchd creates the users and groups
// its services run as, and takes it back when the installation is removed
// (RFC 0074 decision 19).
//
// Optional and type-asserted. `installation remove` calls it once the
// services are down; what another installation still uses stays.
type HostReleaser interface {
	ReleaseHost(ctx context.Context, product string) error
}

// LogRotator is a runtime that keeps its services' logs in files of its own,
// which no engine rotates: launchd. RotateLogs rotates each that is past the
// runtime's bound and names the services it rotated (#661).
//
// Optional and type-asserted. Its presence is what installs the supervisor's
// hourly rotation job (UnitParams.RotateLogs). It takes no lock, as reading
// logs takes none.
type LogRotator interface {
	RotateLogs(ctx context.Context, cfg RuntimeConfig) ([]string, error)
}

// HostSecretReader is a runtime whose services read their rendered secrets on
// the host, each as its own user, rather than through a mount an engine makes:
// launchd. Each passes through the secrets directory to reach its file, so the
// directory lets every user through (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, decision 15 attempt 2).
//
// Optional and type-asserted, a marker with nothing to call.
type HostSecretReader interface {
	ReadsSecretsOnHost()
}

// SecretAccounts is a runtime whose services read their rendered secrets on
// the host as accounts no uid names: scm, each service its own virtual
// account (RFC 0079 decision 4).
//
// Optional and type-asserted. SecretReaders names, as SIDs, the accounts that
// may read a file services take: each one's, or, for no services, those of
// every service of the installation product. Every render asks it, and a
// file is written readable by those alone, besides SYSTEM and Administrators.
type SecretAccounts interface {
	SecretReaders(ctx context.Context, product string, services []string) ([]string, error)
}

// ServiceImager reports the image each service of a resolved configuration
// runs, whether or not anything is running it.
//
// Optional and type-asserted, like the capabilities around it. It exists for
// `attest verify --against-live`, which must tell an attested image nothing is
// running from one that only a one-shot migration service runs: the second is
// not running by design, and Status cannot say which is which because it
// reports containers, and a one-shot's container is gone.
type ServiceImager interface {
	// ServiceImages maps each named service to its image reference. With
	// no names it covers the services the configuration starts. A named
	// service is covered even when the configuration starts it only on
	// demand, because that is the case the caller is asking about. A
	// service built rather than pulled maps to an empty reference, so a
	// caller asking whether a service exists is not told it does not.
	ServiceImages(ctx context.Context, cfg RuntimeConfig, services ...string) (map[string]string, error)
}

// DefinitionDrifter compares the definition each service would be created from
// now with the one its containers were created from (RFC 0044 §5.4).
//
// Optional and type-asserted, like ImageRemover: a runtime that records no
// definition on what it creates has nothing to compare, and is reported as not
// compared rather than as drift.
type DefinitionDrifter interface {
	// DefinitionDrift reports each service the configuration declares, with
	// the hash its declared definition has and the hash each of its
	// containers was created with, stopped ones included. A container the
	// configuration does not declare, and a one-off container, are left out.
	DefinitionDrift(ctx context.Context, cfg RuntimeConfig) ([]ServiceDefinition, error)
}

// NetworkInspector reports what stands in the way of re-creating a project's
// networks (#474).
//
// Optional and type-asserted, like DefinitionDrifter: a runtime that never
// re-creates a network on a start has nothing attached to report.
type NetworkInspector interface {
	// NetworkAttachments reports each container outside the project that is
	// attached to a network bringing up the named services would re-create,
	// or the whole project with none named, and each of the project's own
	// one-off runs on one, marked OneOff. The daemon refuses to remove a
	// network such a container is on, and by then others may have been
	// re-created.
	NetworkAttachments(ctx context.Context, cfg RuntimeConfig, services []string) ([]NetworkAttachment, error)
}

// NetworkAttachment is a container attached to one of a project's networks.
type NetworkAttachment struct {
	Network   string
	Container string

	// OneOff marks a container of one of the project's own one-off runs, a
	// migration or a task: it is waited for, since disconnecting it would
	// break the run.
	OneOff bool
}

// RefuseNetworkAttachments is the refusal for a start that would re-create a
// network something is on, given before any container is touched: another
// project's container is to be disconnected, and one of the project's own
// one-off runs is to be waited for. Nothing attached refuses nothing.
func RefuseNetworkAttachments(attached []NetworkAttachment) error {
	if len(attached) == 0 {
		return nil
	}
	var others, runs []string
	var first NetworkAttachment
	for _, a := range attached {
		named := a.Container + " on " + a.Network
		if a.OneOff {
			runs = append(runs, named)
			continue
		}
		if len(others) == 0 {
			first = a
		}
		others = append(others, named)
	}
	if len(others) == 0 {
		return domain.RuntimeError(nil,
			"cannot re-create a network while a one-off run of this installation is on it: %s",
			strings.Join(runs, ", ")).
			WithHint("it is a migration or a task, so do not disconnect it: wait for it to finish, " +
				"then run this again; no container was touched")
	}
	message := "cannot re-create a network a container of another project is attached to: " + strings.Join(others, ", ")
	wait := ""
	if len(runs) > 0 {
		message += "; a one-off run of this installation is on it too: " + strings.Join(runs, ", ")
		wait = " and wait for the one-off run to finish"
	}
	return domain.RuntimeError(nil, "%s", message).
		WithHint("disconnect %s from %s%s, then run this again; no container was touched",
			first.Container, first.Network, wait)
}

// BundleReader reads a runtime's own files in a bundle without the runtime:
// `release verify` runs on a vendor's build machine, which may have none.
//
// Optional and type-asserted, like DefinitionDrifter: a runtime that cannot
// read its files alone is not checked.
type BundleReader interface {
	// ReadBundle reports what the files, named relative to root and read
	// inside it, define and interpolate. The product is the release's: a
	// runtime whose files carry it in their names needs it to tell a
	// service's name from the product's, since a product name may itself
	// hold a dash.
	ReadBundle(product, root string, files []string) (BundleFiles, error)
}

// BundleFiles is what a bundle's runtime files say about themselves.
type BundleFiles struct {
	// Services are the services the files define.
	Services []string

	// ServicesPartial is set when a file takes services from somewhere the
	// reader does not follow, so Services may not be all of them.
	ServicesPartial bool

	// Variables are the names the files interpolate.
	Variables []string

	// Environment is, for each service, the variable names its
	// `environment:` sets. Compose gives them precedence over an
	// `env_file:`, even when empty (RFC 0064 decision 14).
	Environment map[string][]string

	// ExtendsUnread are the services that extend one in a file the reader
	// could not follow: outside the bundle, absolute, or interpolated. What
	// they inherit is unknown, Environment and EnvFiles included.
	ExtendsUnread []string

	// NamesEnvFiles says the files name each service's env file themselves,
	// through <PRODUCT>_ENV_FILE_<SERVICE>, so EnvFiles is what verify
	// checks. A runtime whose own unit names the file leaves it false.
	NamesEnvFiles bool

	// EnvFiles is, for each service, its own `env_file:` entries: what says
	// the service reads the env file the manager writes for it, and how
	// (RFC 0064 decision 1).
	EnvFiles map[string][]EnvFileEntry

	// Volumes are the named volumes the files define: the keys of a Compose
	// file's top-level `volumes:`, external ones included, and on Quadlet a
	// `.volume` unit or a `Volume=` whose source is a name (RFC 0063).
	Volumes []string

	// Payloads are the `images` keys the files run as native programs,
	// sorted: each must be declared, and have a payload for every platform
	// the runtime runs on (RFC 0074 decision 23).
	Payloads []string

	// MinManagerVersion is the oldest manager that reads the files, or empty
	// when every manager does (RFC 0074 decision 7).
	MinManagerVersion string
}

// PlatformNamer is a runtime that names the platforms it runs on, which the
// release commands judge its files and render its templates on (RFC 0074
// decision 8). A runtime without it runs wherever a release does.
type PlatformNamer interface {
	Platforms() []domain.Platform
}

// EnvFileEntry is one entry of a service's `env_file:`, in either spelling.
type EnvFileEntry struct {
	// Path is the path as the file writes it, before interpolation.
	Path string

	// Variables are the names its path interpolates.
	Variables []string

	// Raw is `format: raw`, which takes each value as written, quotes
	// included.
	Raw bool

	// Optional is `required: false`, which starts the service without the
	// file when it is missing.
	Optional bool

	// Read says the reader read the file, a static path inside the bundle,
	// and Names are the variables it sets. False for one it could not:
	// interpolated, absolute, outside the bundle, or missing.
	Read  bool
	Names []string
}

// ServiceDefinition is one service's declared definition hash against its
// containers'.
type ServiceDefinition struct {
	Service  string
	Declared string
	// Running holds one hash per container, in no particular order.
	Running []string
}

// Drifted reports whether `up` would re-create the service: some container
// carries another hash. A service with no container has nothing to differ.
func (s ServiceDefinition) Drifted() bool {
	for _, hash := range s.Running {
		if hash != s.Declared {
			return true
		}
	}
	return false
}

// VolumeInspector reports the storage a project's resolved configuration
// declares.
//
// Read-only and cheap, so `doctor` can ask it on every invocation. It is what
// makes "which of this deployment's volumes is no backup covering" an
// answerable question rather than something an operator discovers during a
// restore.
type VolumeInspector interface {
	Volumes(ctx context.Context, cfg RuntimeConfig) (ProjectStorage, error)
}

// VolumeCapturer reads and writes a volume's contents.
//
// Optional for the same reason as RegistryProber: a runtime with no volume
// concept has nothing to answer. Callers type-assert and say plainly what they
// cannot do rather than failing obscurely.
//
// The implementation must not depend on the host's storage layout.
// /var/lib/docker/volumes is an implementation detail, and it is unreadable
// under a rootless daemon or a remote one -- so a volume is read the way
// anything else reads one, through a container that mounts it.
type VolumeCapturer interface {
	// CaptureVolume writes the volume's contents to destPath as an
	// uncompressed tar. The volume is mounted read-only: a helper that
	// misbehaves must not be able to write into the product's data.
	CaptureVolume(ctx context.Context, cfg RuntimeConfig, volume, destPath string) error

	// RestoreVolume replaces the volume's contents with the tar at
	// srcPath.
	//
	// Replaces, not merges. A restore that left files the backup does not
	// contain would produce a volume matching no point in time, which
	// beside a database restored to an exact one is how dangling
	// references are made.
	RestoreVolume(ctx context.Context, cfg RuntimeConfig, volume, srcPath string) error

	// VolumeSize reports how many bytes the volume holds, so a backup that
	// will not fit can be refused before it is started rather than
	// discovered halfway through.
	//
	// A bound rather than a measurement, and one that must err high. Only
	// one direction is dangerous: a size reported too small passes the
	// space check and fills the disk during the copy, which happens after
	// the services have been stopped for it.
	//
	// An error refuses the backup. That is the default because the
	// alternative is a backup admitted onto a disk nobody checked, and it
	// applies to every failure an implementation does not explicitly
	// exempt -- including ones it has not thought of. The one exemption is
	// domain.ErrMeasureIncomplete, which an implementation wraps when the
	// measurement did not *run*: nothing was learned about the volume, it
	// may work next time, and refusing every backup of a deployment over a
	// helper that exits non-zero on one awkward volume is its own failure.
	// A measurement that ran and produced something unusable is not that
	// case and must not be marked -- it is a property of this helper in
	// this environment, and it will produce the same nothing tomorrow.
	VolumeSize(ctx context.Context, cfg RuntimeConfig, volume string) (int64, error)

	// HelperImage is the image the three methods above run. Reported by
	// `doctor` so an operator preparing an air-gapped machine learns which
	// image to cache before backup night rather than during it.
	HelperImage() string
}

// FileSharingProber checks, from a container, that the engine reaches the
// host's directories as services need them, where it reaches them through file
// sharing as one user: a Mac's Docker Desktop (RFC 0055 §5.3 and decision 16).
// A listing passes there where a write fails, so each is tried.
//
// Optional like the capabilities around it: an engine that reads the host as
// root has nothing to probe. A runtime that answers it is also what gives the
// engine's user the rendered secrets and DataDir, and holds hooks until a docker
// CLI is settled; one with no engine, launchd on a Mac, does none of it (RFC
// 0074 decision 15).
type FileSharingProber interface {
	// ProbeFileSharing lists each directory in read and writes, then
	// removes, a file in each in write. An error wrapping
	// domain.ErrPreflight refuses, naming the directory a container cannot
	// reach; any other error is a probe that did not run.
	ProbeFileSharing(ctx context.Context, read, write []string) error
}

// EngineScopeProber says whether the engine a runtime drives is the user's own,
// for an installation in the user layout (RFC 0023 row 32). On the system's
// engine, a user installation and a system one of the same product would select
// one project and share its containers and named volumes.
//
// Optional like the capabilities around it: an engine that is the user's by
// construction has nothing to probe. For §6's count it is forced by row 32, not
// by the second adapter (.telltale/logs/quadlet-adapter.md, U7).
type EngineScopeProber interface {
	// ProbeEngineScope returns an error wrapping domain.ErrPreflight when
	// the engine is not the user's own; any other error is a probe that did
	// not run.
	ProbeEngineScope(ctx context.Context) error
}

// TreeProber is a runtime that names what it makes on the host by the product
// alone: its services and their group, its labels and their disables, its
// project or its units. A tree under --root and the machine's installation of
// one product would share them, so a host runs a product from one tree only
// (#871 to #874).
//
// Optional like the capabilities around it: an engine reached per user, or a
// runtime that names nothing on the host, has nothing to probe.
type TreeProber interface {
	// ProbeTrees returns a domain.Preflight error, naming the tree, when the
	// host runs the product of paths for an installation in another tree. Any
	// other error is a probe that did not run, a preflight it wraps included,
	// as a Mac's docker CLI that `init` has not settled yet.
	ProbeTrees(ctx context.Context, paths domain.Paths) error
}

// EngineUnitNamer names the unit a runtime's engine runs as, so the manager's
// own units can require it and start after it.
//
// The systemd supervisor used to name Docker's unit itself, which was it
// stating which runtime the machine uses, and a runtime with no daemon then had
// a product unit that could never start (RFC 0023 row 14). Optional like the
// capabilities around it: rootless Podman runs each container from a unit of
// its own, so there is no engine to wait for, and it declines. For §6's count it
// is forced by the second adapter (.telltale/logs/quadlet-adapter.md, "The P3b build").
type EngineUnitNamer interface {
	// EngineUnit returns the unit's name. Empty means the same as not
	// implementing the interface.
	EngineUnit() string
}

// ProjectStorage is everything a project's resolved configuration mounts.
type ProjectStorage struct {
	// Volumes are the named volumes, sorted by name so plans and manifests
	// do not shuffle between runs.
	Volumes []NamedVolume

	// Binds are host paths mounted into containers. Reported, never
	// captured -- see UncapturedVolume.
	Binds []BindMount

	// Anonymous are volumes a service mounts without naming, sorted.
	//
	// Reported and never captured, for a reason worth stating: the runtime
	// invents a name that changes when the container is recreated, so there
	// is nothing a later restore could put the contents back into. Silence
	// would be worse than the limitation -- a vendor who wrote `- /data`
	// instead of `- data:/data` has a volume holding real data that no
	// backup covers and none can.
	Anonymous []AnonymousVolume
}

// AnonymousVolume is an unnamed mount: real storage with no stable identity.
type AnonymousVolume struct {
	// Service is the service that mounts it.
	Service string

	// Target is the path it is mounted at inside the container, which is
	// the only handle an operator has for finding it.
	Target string
}

// NamedVolume is one named volume and who writes to it.
type NamedVolume struct {
	// Name is the key in the project's `volumes:` block.
	Name string

	// Actual is the volume's name in the runtime, normally the project
	// name and Name joined -- and something else entirely when the volume
	// is external or names itself.
	Actual string

	// External marks a volume the project uses but does not own. It is
	// still captured: the data is the deployment's whether or not Compose
	// created the volume.
	External bool

	// Services are the services that mount it, sorted.
	Services []string
}

// BindMount is a host path a service mounts.
type BindMount struct {
	// Source is the host path.
	Source string

	// Services are the services that mount it, sorted.
	Services []string
}

// ToolInfo is a resolved external binary. The lifecycle layer uses it for
// preflight and doctor; adapters expose it so version checks are not
// re-implemented per adapter.
type ToolInfo struct {
	Name    string         `json:"name"`
	Path    string         `json:"path"`
	Version domain.Version `json:"version"`
	Raw     string         `json:"raw,omitempty"` // unparsed version output
}

// EngineCLI is the docker CLI a manager on a Mac runs (RFC 0055 decisions 18
// and 21): a checked copy of Docker Desktop's, or the one on PATH that only
// root can replace.
type EngineCLI struct {
	Path string

	// DesktopVersion is the Docker Desktop release it was copied from, and
	// empty for a CLI found on PATH.
	DesktopVersion string

	// Verified is the Docker Desktop releases, major.minor, the acceptance
	// run last passed on.
	Verified []string

	// DroppedHelpers names the credential helpers of root's own config left
	// out of the manager's, which someone other than root could replace.
	DroppedHelpers []string

	// RootConfig is the file root's own config was read from. `sudo` on a
	// Mac keeps HOME, so there it is the invoking user's.
	RootConfig string
}
