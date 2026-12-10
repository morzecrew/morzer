package ports

import (
	"context"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
)

// Supervisor manages the host init system's view of the product: the unit
// that starts it at boot and the timer that backs it up.
//
// v1 is systemd. The port exists so a container-only or non-systemd host is a
// new adapter rather than a fork of the lifecycle layer.
type Supervisor interface {
	// Available reports whether this supervisor can be used on this host.
	// A machine without systemd is not an error -- `init` simply skips
	// unit installation and says so.
	Available(ctx context.Context) bool

	// InstallUnits writes unit files atomically and reloads the daemon.
	//
	// The scope decides how far the call's authority over *enablement*
	// reaches; unit contents and unit existence are always the manager's.
	// An implementation must never disable a unit here -- removal is what
	// RemoveUnits is for, and switching one off is the operator's.
	InstallUnits(ctx context.Context, units []Unit, scope EnableScope) error

	// RemoveUnits deletes previously installed units and reloads. Each goes
	// with any failed state it had, so a removal leaves nothing loaded; one
	// the supervisor would not reset is reported once every file is gone.
	RemoveUnits(ctx context.Context, names []string) error

	Enable(ctx context.Context, unit string) error
	Disable(ctx context.Context, unit string) error
	Start(ctx context.Context, unit string) error
	Stop(ctx context.Context, unit string) error

	Status(ctx context.Context, unit string) (UnitState, error)

	// ValidateSchedule asks whether expr is a schedule this supervisor can
	// run, before it is stored and rendered into a unit.
	//
	// The supervisor's question and not the domain's, which deliberately
	// carries no calendar grammar (domain.ValidateBackupSchedule): copying
	// it would disagree with the init system the first time that extended
	// it. Empty is the supervisor's own default and is always accepted. Nil
	// also means this host has nothing to ask the question with, and the
	// value goes unchecked, as every value did before this method existed.
	ValidateSchedule(ctx context.Context, expr string) error

	// SchedulePeriod is the shortest gap between expr's next elapses, by the
	// supervisor's own reading of it. Zero, with no error, when it has none
	// to give: a host without the tool, a schedule that elapses once or
	// never, or a supervisor that spreads no schedule.
	SchedulePeriod(ctx context.Context, expr string) (time.Duration, error)

	// Units renders the unit set this supervisor manages for a product.
	//
	// Unit *content* is supervisor-specific, so the lifecycle layer asks for
	// it rather than composing systemd stanzas it would have to rewrite for
	// any other init system.
	Units(params UnitParams) ([]Unit, error)

	// ManagedUnitNames lists the units this supervisor owns for a product,
	// so they can be queried or removed without the caller knowing their
	// naming scheme.
	ManagedUnitNames(product string) []string

	// InstalledUnits lists which of those are actually present.
	//
	// It answers a question nothing else can: whether this installation
	// manages units at all. `init --install-units=false` is a supported
	// choice, and a later reconciliation that installed units into a
	// machine that deliberately has none would be the manager overruling a
	// decision the operator already made -- on a host where it may not even
	// be root.
	InstalledUnits(ctx context.Context, product string) ([]string, error)

	// UnitsManagerPaths is every manager binary a product's installed units
	// run, each once, and none when it has no unit installed. A self-update
	// that replaces another copy leaves them on theirs (RFC 0046 decision 13).
	UnitsManagerPaths(ctx context.Context, product string) ([]string, error)
}

// CatchUp is a supervisor that does not run a schedule missed while the machine
// was off by itself, as systemd's Persistent= timers do, so the start at boot
// asks it to once it has converged (RFC 0055 §5.6). launchd's is one. A
// scheduled run that cannot reach the engine leaves itself to it where it
// exists, and reports the failure where it does not (decision 31).
type CatchUp interface {
	// CatchUp starts, one at a time, each scheduled job whose latest time is
	// later than the stamp of its last run, and waits for each to exit. A job
	// with no stamp counts from when it was installed, and one the operator
	// disabled, or the init system has not loaded, is not started whatever
	// its stamp says. It returns the jobs it ran and whose stamp then moved,
	// and what it could not do.
	CatchUp(ctx context.Context, params UnitParams) ([]string, error)
}

// BackupUnit is a supervisor that can tell the backup timer's run by the unit
// the process runs in. A unit written before `backup --unattended` existed runs
// `backup` with no flag, and nothing rewrites it (RFC 0040 row 13 expected
// `apply` or `start` to), so its run reads as an operator's. systemd's is one;
// launchd's jobs have passed the flag since they were first written.
type BackupUnit interface {
	// RunsAsBackupUnit reports whether this process runs in product's
	// backup unit. False whenever it cannot tell, so a run it cannot place
	// is an operator's, as it always was.
	RunsAsBackupUnit(product string) bool
}

// UnitReader is a supervisor that can read back a unit it installed, so doctor
// can tell a unit an older manager, a package or a hand edit left from the one
// this manager writes (#580).
type UnitReader interface {
	// InstalledUnit is the named unit's file as installed, and false when
	// there is none.
	InstalledUnit(name string) ([]byte, bool, error)
}

// EnableScope says which of the units in an InstallUnits call may be enabled
// (RFC 0030 §8.1).
//
// Enablement is the one part of a unit that is unambiguously a local decision,
// and it used to travel on the same call as the parts that are not. A
// reconciliation rewrites contents and reconciles existence on every run, and
// it re-enabled everything while it was there -- so `systemctl disable` on a
// managed timer held until the next unrelated `config set` and was then undone
// with no message. This is the seam that separates the three.
type EnableScope int

const (
	// EnableNew enables only units the call created, leaving an existing
	// unit's enablement exactly as the machine had it.
	//
	// The zero value, deliberately. A caller written later that does not
	// think about this gets the scope that cannot overrule anybody, and the
	// failure mode of guessing wrong is a unit that is not enabled -- which
	// `doctor` reports and `init --repair` fixes -- rather than a decision
	// silently reversed, which nothing reports because nothing knows a
	// decision was made.
	EnableNew EnableScope = iota

	// EnableAll re-asserts enablement on every unit whose spec asks for it.
	//
	// For `init` and `init --repair`: the first has nothing to overrule, and
	// the second is a command whose whole purpose is to put right what
	// somebody found broken. Reversing an operator's `disable` is a
	// legitimate thing for it to do precisely because they ran it.
	EnableAll
)

// UnitParams is what a supervisor needs to render its units.
type UnitParams struct {
	Product string

	// ManagerPath is the absolute path of the manager binary. A supervisor
	// must not rely on PATH: an init system's environment is not a login
	// shell's.
	ManagerPath string

	// ConfigPath is passed to the manager so a unit keeps working if the
	// default configuration location ever changes.
	ConfigPath string

	Description string

	// BackupSchedule is a supervisor-specific schedule expression.
	BackupSchedule string

	// SkipBackupTimer leaves the backup pair out (RFC 0030 row 4).
	//
	// Named against the grain of UpdateTimer and FleetTimer beside it, and
	// deliberately: those units do not exist until something is configured,
	// and this one exists until something is declared. A `BackupTimer bool`
	// would read more symmetrically and would mean that any caller composing
	// UnitParams and forgetting a field gets a machine with no scheduled
	// backups -- the zero value deciding the one thing it must not decide,
	// which is the defect `SkipBackupBeforeUpdate` was renamed to avoid.
	SkipBackupTimer bool

	// BackupPeriod, FleetPeriod and DoctorPeriod are the shortest gap between
	// their schedules' elapses, from SchedulePeriod; zero when unknown. A
	// timer's spread is never more than a third of it, so a short schedule's
	// runs are not pushed past each other.
	BackupPeriod, FleetPeriod, DoctorPeriod time.Duration

	// UpdateSchedule is the schedule expression for the update timer, and
	// is also the maintenance window: an operator who wants updates only on
	// Sunday mornings says so here, rather than through a second mechanism
	// that would express it worse.
	UpdateSchedule string

	// UpdateTimer asks for the update pair at all. False on a machine that
	// follows no channel: a timer that polls nothing would still appear in
	// the supervisor's own listing as though it did.
	UpdateTimer bool

	// SkipUpdateJitter leaves the update timer's RandomizedDelaySec out.
	// True on a sandbox, which polls its vendor's own registry and wants a
	// short schedule to mean what it says. Named for the unsafe direction,
	// as SkipBackupTimer is: a caller that forgets it keeps the jitter.
	// True too when an operator set `update.randomized_delay` to 0.
	SkipUpdateJitter bool

	// UpdateJitter is the update timer's RandomizedDelaySec, from
	// `update.randomized_delay` (RFC 0016 decision 31). Zero is the
	// supervisor's default; SkipUpdateJitter is how none is said, so a
	// caller that forgets this field keeps the spread too.
	UpdateJitter time.Duration

	// FleetSchedule is the schedule expression for publishing this
	// installation's fleet row.
	//
	// More often than the other two, and for a reason the other two do not
	// have: the row's value is its age. A reader calls a row stale after a
	// day by default, so a publisher on a daily schedule would spend its
	// life at the threshold and report a healthy machine as stale whenever
	// the two drifted apart.
	FleetSchedule string

	// FleetInterval runs the fleet timer every interval instead of on
	// FleetSchedule, when it is above zero (RFC 0070 decision 4).
	FleetInterval time.Duration

	// FleetTimer asks for the fleet pair at all. False on a machine that
	// configures no target, for the reason UpdateTimer is: a timer with
	// nowhere to publish would fail on every tick, and a unit that fails
	// every tick is a unit an operator learns to ignore.
	FleetTimer bool

	// SyncTimer asks for the sync pair at all: true while `sync.enabled`
	// is (RFC 0057 §5.8).
	SyncTimer bool

	// SyncInterval is how often the sync timer ticks, from
	// `sync.interval`. Zero is the supervisor's default.
	SyncInterval time.Duration

	// DoctorSchedule is an OnCalendar expression for the doctor timer
	// (RFC 0043 §5.4). Empty takes the supervisor's default.
	DoctorSchedule string

	// DoctorTimer asks for the doctor pair at all. False on a machine with
	// no notify target and no metrics export, since a scheduled `doctor`
	// with nobody to tell and nowhere to write writes only to the journal
	// (RFC 0043 decision 4, RFC 0047 decision 3), and false when
	// `doctor.scheduled` is off.
	DoctorTimer bool

	// MetricsDir is the textfile directory the metrics pair writes into,
	// and empty when the installation exports no metrics, which leaves the
	// pair out (RFC 0047 decisions 2 and 15).
	MetricsDir string

	// RotateLogs installs a job that rotates the services' logs hourly, for
	// a runtime that keeps them itself (LogRotator). Named by the runtime's
	// capability, so the supervisor does not decide which runtime runs.
	RotateLogs bool

	// EngineUnit is the unit the runtime's engine runs as, which the
	// product and backup units require and start after. Empty for a runtime
	// with no engine to wait for. The runtime names it, through
	// EngineUnitNamer, so the supervisor does not decide which runtime the
	// machine uses.
	EngineUnit string

	// BootSteps are the applied release's boot steps for this
	// installation's profiles and platform, in the order the release lists
	// them, which is the order each stage runs them in (RFC 0075 decision 6).
	// A supervisor that cannot run one refuses a non-empty list.
	BootSteps []BootStep

	// BootStopMarker is the file whose presence skips every step at boot
	// while the product is kept down (RFC 0075 decision 12). Required with
	// BootSteps.
	BootStopMarker string
}

// BootStep is one boot step as a supervisor renders it (RFC 0075 §5.2): what
// the lifecycle layer decided from the applied release, every path absolute,
// so a supervisor derives none. It carries no directive of the init system's
// (decision 15) and nothing secret (decision 18).
type BootStep struct {
	// Name is the step's own, which its unit takes.
	Name  string
	Stage domain.BootStage

	// Dir is the applied release's own directory, never the current link:
	// the step's working directory, and what Command's first word is
	// relative to (decision 22).
	Dir     string
	Command []string

	// Timeout bounds the step's run and its stop, each (decision 39): the
	// effective timeout, never zero.
	Timeout time.Duration

	// EnvFile is the environment file the step reads (decision 8).
	EnvFile string

	// Undo is the step's undo, relative to Dir as Command is, or nil: run
	// when the unit stops, and after a start that failed (decision 13).
	Undo []string
}

// BootStepper is a supervisor that writes a unit for each boot step, and lists
// the ones a product has on disk (RFC 0075 §5.8). systemd's is one. A step
// unit's name comes from a release, so it cannot be in ManagedUnitNames, which
// stays the static superset; UnitsManagerPaths and InstalledUnits read that
// alone, so neither ever sees a release's command (decision 29).
type BootStepper interface {
	// BootStepUnits lists the product's step units present, by name.
	BootStepUnits(ctx context.Context, product string) ([]string, error)

	// BootStepUnit is a step unit's file as installed, or nil when it is
	// absent: doctor compares it with what the applied release renders
	// (§5.7).
	BootStepUnit(ctx context.Context, name string) ([]byte, error)
}

// Unit is a supervisor unit to install.
type Unit struct {
	// Name includes the suffix: "morzer.service", "morzer-backup.timer".
	Name string

	// Contents is the rendered unit file.
	Contents []byte

	// Enable requests the unit be enabled at boot after installation.
	Enable bool
}

// UnitState is what the supervisor reports about a unit.
type UnitState struct {
	Name string `json:"name"`

	// Loaded is false when the unit file is absent or unparseable.
	Loaded bool `json:"loaded"`

	// Active is the high-level state: active, inactive, failed,
	// activating, deactivating.
	Active string `json:"active"`

	// Sub is the fine-grained state: running, dead, exited, waiting.
	Sub string `json:"sub,omitempty"`

	Enabled bool `json:"enabled"`

	// ExitCode is the last exit status, which is how a
	// requires-manual-intervention (12) surfaces through systemd.
	ExitCode int `json:"exit_code,omitempty"`
}

func (u UnitState) Failed() bool { return u.Active == "failed" }
