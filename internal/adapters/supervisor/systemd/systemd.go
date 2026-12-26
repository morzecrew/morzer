// Package systemd implements ports.Supervisor over systemctl.
//
// The unit files are generated from templates rather than shipped, because
// they have to embed the manager's own path and the product name. The critical
// property they encode is that exit code 12 -- requires-manual-intervention --
// must not produce a restart loop: a system that needs a human is a system
// that must stop and wait for one, not one that retries every ten seconds
// while filling the journal.
package systemd

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// Name is the provider name.
const Name = "systemd"

// UnitDir is where generated units are written. /etc rather than
// /usr/lib because these are machine-specific, and an operator overriding one
// should find it where local configuration lives.
const UnitDir = "/etc/systemd/system"

type Supervisor struct {
	runner  exec.Runner
	unitDir string

	// systemctl is the binary path, injectable for tests.
	systemctl string

	// analyze is systemd-analyze, which owns the calendar grammar.
	analyze string

	// user writes and drives the units of the user's own manager rather
	// than the system's (RFC 0023 row 26), and env is what each service
	// unit carries for it in Environment=.
	user bool
	env  []string

	// underRoot is a tree under --root, neither the machine's nor the
	// user's, which somebody other than root may change: none of its units
	// runs (UnderRoot).
	underRoot bool
}

type Option func(*Supervisor)

// WithUnitDir relocates unit installation, which is what makes this adapter
// testable without root.
func WithUnitDir(dir string) Option {
	return func(s *Supervisor) { s.unitDir = dir }
}

// WithUserScope writes units into unitDir for the user's own manager and
// drives them with `systemctl --user` (RFC 0023 row 26). Every service unit
// carries env, one KEY=VALUE each, so the manager it runs resolves the same
// installation the one that wrote it did (.telltale/logs/quadlet-adapter.md, U6).
func WithUserScope(unitDir string, env ...string) Option {
	return func(s *Supervisor) { s.unitDir, s.user, s.env = unitDir, true, env }
}

// UnderRoot says the installation's tree is neither the machine's nor the
// user's but one under --root, which somebody other than root may change.
// systemd would run its units as root, and names them by the product alone,
// so they would replace the machine installation's of the same product: such
// a tree gets no unit, and never reads, starts or replaces the machine's (#821,
// as RFC 0079 decision 104 rules for Windows).
func UnderRoot() Option { return func(s *Supervisor) { s.underRoot = true } }

func withSystemctl(path string) Option {
	return func(s *Supervisor) { s.systemctl = path }
}

// rollbackBudget bounds the undo of a failed InstallUnits, which runs whether
// or not the caller's context is still live.
const rollbackBudget = time.Minute

func New(runner exec.Runner, opts ...Option) *Supervisor {
	s := &Supervisor{runner: runner, unitDir: UnitDir, systemctl: "systemctl",
		analyze: "systemd-analyze"}
	for _, o := range opts {
		o(s)
	}
	return s
}

var (
	_ ports.Supervisor  = (*Supervisor)(nil)
	_ ports.BackupUnit  = (*Supervisor)(nil)
	_ ports.BootStepper = (*Supervisor)(nil)
)

// Available reports whether systemd is usable on this host.
//
// A machine without systemd is not an error: `init` skips unit installation
// and says so. Containers and minimal images are legitimate targets.
func (s *Supervisor) Available(ctx context.Context) bool {
	if s.underRoot {
		return false
	}
	if _, err := s.runner.Look(s.systemctl); err != nil {
		return false
	}
	// systemctl exists on hosts where systemd is not PID 1 (a container
	// with the package installed). This is the standard probe for whether
	// it is actually running the system.
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return false
	}
	if s.user {
		// The user's own manager, which runs while they are logged in or
		// lingering. `show` answers whenever it can be reached, where
		// `is-system-running` fails on a degraded one.
		_, err := s.runner.Run(ctx, exec.Command{
			Argv: s.argv("show", "--property=Version"), Timeout: 30 * time.Second, CaptureOutput: true,
		})
		return err == nil
	}
	return true
}

// argv is a systemctl command line in this supervisor's scope.
func (s *Supervisor) argv(args ...string) []string {
	argv := []string{s.systemctl}
	if s.user {
		argv = append(argv, "--user")
	}
	return append(argv, args...)
}

func (s *Supervisor) InstallUnits(ctx context.Context, units []ports.Unit, scope ports.EnableScope) error {
	if s.underRoot {
		return domain.Preflight(nil, "a tree under --root gets no systemd units: systemd would run them as root, "+
			"and only the machine's tree is protected for that")
	}
	if err := atomicfs.MkdirAll(s.unitDir, 0o755); err != nil {
		return err
	}

	// Which units this call is about to create, decided before anything is
	// written, because writing is what destroys the evidence.
	//
	// The file's presence is the question and not `is-enabled`: a unit
	// switched off is still a unit this machine has, and a unit whose file
	// was never written is one nobody has had the chance to decide about.
	// Asking systemd instead would also mean a daemon round trip per unit
	// on a host where the daemon may not be running.
	fresh := make(map[string]bool, len(units))
	for _, u := range units {
		if err := validateUnitName(u.Name); err != nil {
			return err
		}
		// Only a definite absence counts as fresh. A Stat that fails
		// some other way -- a permission the manager lost, a directory
		// that turned into a file -- leaves the unit treated as
		// pre-existing, so a reconciliation does not enable it.
		//
		// That is the safe direction of the two. Guessing "fresh" would
		// have an unreadable filesystem re-enable units on every run,
		// which is the behaviour this change exists to remove, arriving
		// through an error path nobody would look at. Guessing
		// "existing" leaves a unit unenabled, which `doctor` reports and
		// `init --repair` fixes.
		if _, err := os.Stat(filepath.Join(s.unitDir, u.Name)); errors.Is(err, fs.ErrNotExist) {
			fresh[u.Name] = true
		}
	}

	for _, u := range units {
		path := filepath.Join(s.unitDir, u.Name)
		if err := atomicfs.WriteFile(path, u.Contents, 0o644); err != nil {
			return err
		}
	}

	// From here on a failure has to undo what this call created, and the
	// reason is `fresh` itself.
	//
	// A unit written and then left behind by a failed reload is a unit that
	// *exists* on the retry, so `EnableNew` computes it as not fresh and
	// skips it -- installed, wanted, switched off, until somebody runs a
	// repair. That is a transient systemctl failure turning into a permanent
	// state, and it would break the invariant that re-running converges.
	//
	// So the call rolls back to what the machine had: the units it enabled
	// are disabled again, and the files it created are removed. Files it
	// *overwrote* stay, because their previous contents are gone either way
	// and their existence was not this call's doing.
	var enabled, started []string
	rollback := func() {
		// Best-effort throughout: this runs while returning somebody
		// else's error, and a cleanup that fails must not replace the
		// failure that caused it.
		//
		// Detached from cancellation and bounded, as the engine's
		// compensation is. An interrupt is a common way to get here, and
		// on the cancelled context every stop and disable failed while
		// the files were still removed below.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackBudget)
		defer cancel()

		// Stopped before anything is disabled or removed, for the reason
		// RemoveUnits stops first: a timer left running over a deleted
		// file is one systemd can no longer describe.
		for _, name := range started {
			_ = s.Stop(ctx, name)
		}
		for _, name := range enabled {
			_ = s.Disable(ctx, name)
		}
		for name := range fresh {
			_ = os.Remove(filepath.Join(s.unitDir, name))
		}
	}

	// One reload after all units are written, not one per unit: systemd
	// would otherwise briefly see a half-installed set.
	if err := s.daemonReload(ctx); err != nil {
		rollback()
		return err
	}

	for _, u := range units {
		// Never a Disable, in either scope. A unit whose spec does not
		// ask for enablement is left as the machine has it -- the
		// services the timers start must never be enabled, since an
		// enabled oneshot runs at every boot, which is for the product's
		// own unit and its boot steps alone (RFC 0075 decision 19) --
		// and if one somehow is, that is a state to report rather than
		// one to correct behind somebody's back (RFC 0030 §8.1).
		if !u.Enable {
			continue
		}
		if scope == ports.EnableNew && !fresh[u.Name] {
			continue
		}
		if err := s.Enable(ctx, u.Name); err != nil {
			rollback()
			return err
		}
		enabled = append(enabled, u.Name)

		// A timer is started as well as enabled, and only a timer (#139).
		// `enable` links it into timers.target, which is reached at boot,
		// so a schedule set by `config set` or `init` did not fire until
		// the next reboot. The product's service is enabled and left
		// alone: starting it runs `apply --startup`, which is boot's.
		//
		// Started only where this call enables, so a reconciliation that
		// leaves an operator's `disable --now` alone leaves it stopped
		// too. A schedule rewritten under a running timer needs no
		// restart: the reload above re-arms it from the new file.
		if strings.HasSuffix(u.Name, ".timer") {
			if err := s.Start(ctx, u.Name); err != nil {
				rollback()
				return err
			}
			started = append(started, u.Name)
		}
	}
	return nil
}

// InstalledUnit reads a unit this adapter wrote, without its drop-ins: the
// file is what InstallUnits writes (ports.UnitReader).
func (s *Supervisor) InstalledUnit(name string) ([]byte, bool, error) {
	if err := validateUnitName(name); err != nil {
		return nil, false, err
	}
	path := filepath.Join(s.unitDir, name)
	data, err := os.ReadFile(path) // a unit this adapter names, in its own directory
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, nil
	case err != nil:
		return nil, false, domain.Internal(err, "cannot read unit %s", path)
	}
	return data, true, nil
}

func (s *Supervisor) RemoveUnits(ctx context.Context, names []string) error {
	var stuck []string
	for _, name := range names {
		if err := validateUnitName(name); err != nil {
			return err
		}
		// Stop and disable before deleting: removing the file from
		// under a running unit leaves systemd holding a unit it can no
		// longer describe.
		_ = s.Stop(ctx, name)
		_ = s.Disable(ctx, name)
		// After the stop, which can leave a unit failed: one that failed
		// stays loaded, as not-found failed, until its state is reset,
		// file or no file (#611). One that never failed, or was never
		// loaded, has nothing to reset, and systemctl refuses it: so a
		// refusal counts only for a unit still failed after it.
		if err := s.run(ctx, "reset-failed", name); err != nil {
			if state, _ := s.Status(ctx, name); state.Failed() {
				stuck = append(stuck, name)
			}
		}

		if err := os.Remove(filepath.Join(s.unitDir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return domain.Internal(err, "cannot remove unit %s", name)
		}
	}
	if err := s.daemonReload(ctx); err != nil {
		return err
	}
	// Reported after every file is gone, so a unit systemd would not
	// reset never keeps another one on disk.
	if len(stuck) > 0 {
		return domain.Internal(nil, "removed %s, which systemd still holds as failed", strings.Join(stuck, ", ")).
			WithHint("`systemctl reset-failed %s` unloads it", strings.Join(stuck, " "))
	}
	return nil
}

// InstalledUnits reports which managed units are present on disk.
//
// The filesystem rather than `systemctl list-units`: this must answer on a host
// where the daemon is not running, and the question is what this manager has
// written rather than what systemd currently knows about.
func (s *Supervisor) InstalledUnits(ctx context.Context, product string) ([]string, error) {
	if s.underRoot {
		return nil, nil
	}
	var out []string
	for _, name := range UnitNames(product) {
		switch _, err := os.Stat(filepath.Join(s.unitDir, name)); {
		case err == nil:
			out = append(out, name)
		case errors.Is(err, fs.ErrNotExist):
		default:
			return nil, domain.Internal(err, "cannot read unit %s", name)
		}
	}
	return out, nil
}

// execKeys are the directives whose value is a command a unit runs.
var execKeys = []string{"ExecCondition", "ExecStartPre", "ExecStart", "ExecStartPost", "ExecReload", "ExecStop", "ExecStopPost"}

// UnitsManagerPaths reads the binary from every one of the product's units
// that is installed. One manager writes them all with the same path, but a
// unit another copy left behind runs that copy.
//
// Every command a unit runs counts, a reload's included, and so do the drop-ins
// beside it, whose commands systemd runs in place of the unit's own. So do the
// commands systemd itself reports, which every drop-in it loaded has had its
// say in, from /run, a vendor directory or a type-level one.
func (s *Supervisor) UnitsManagerPaths(ctx context.Context, product string) ([]string, error) {
	if s.underRoot {
		return nil, nil
	}
	var out []string
	add := func(bin string) {
		if bin != "" && !slices.Contains(out, bin) {
			out = append(out, bin)
		}
	}
	for _, name := range UnitNames(product) {
		if _, err := os.Stat(filepath.Join(s.unitDir, name)); err == nil && s.runner != nil {
			paths, err := s.effectiveExecPaths(ctx, name)
			if err != nil {
				return nil, err
			}
			for _, bin := range paths {
				add(bin)
			}
		}
		files := []string{filepath.Join(s.unitDir, name)}
		dropIns, err := filepath.Glob(filepath.Join(s.unitDir, name+".d", "*.conf"))
		if err != nil {
			return nil, domain.Internal(err, "cannot list the drop-ins of %s", name)
		}
		for _, path := range append(files, dropIns...) {
			data, err := os.ReadFile(path) // a unit this adapter names, or its drop-in, in its own directory
			switch {
			case errors.Is(err, fs.ErrNotExist):
				continue
			case err != nil:
				return nil, domain.Internal(err, "cannot read unit %s", path)
			}
			for line := range strings.Lines(string(data)) {
				key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
				fields := ExecWords(value)
				if !ok || !slices.Contains(execKeys, strings.TrimSpace(key)) || len(fields) == 0 {
					continue
				}
				// systemd's prefixes before the path: ignore failure,
				// argv[0], full privileges and the rest.
				add(strings.TrimLeft(fields[0], "-@:+!"))
			}
		}
	}
	return out, nil
}

// execPathPattern is a command's binary in `systemctl show`'s rendering of an
// Exec property: `{ path=/usr/local/bin/morzer ; argv[]=… ; … }`, once per
// command. Anchored to the brace, since an argument may carry `path=` too, and
// ended by the argv that follows, since a path may carry a space.
var execPathPattern = regexp.MustCompile(`\{ path=(.+?) ; argv\[\]=`)

// effectiveExecPaths is every binary systemd would run for a unit, as it
// loaded it. Asked only about a unit whose file is installed, so a query that
// fails is an answer nobody has, not a unit with nothing to run: it fails, and
// the caller says it could not check.
func (s *Supervisor) effectiveExecPaths(ctx context.Context, unit string) ([]string, error) {
	res, err := s.runner.Run(ctx, exec.Command{
		Argv:          s.argv("show", unit, "--property="+strings.Join(execKeys, ",")),
		Timeout:       30 * time.Second,
		CaptureOutput: true,
	})
	if err != nil {
		return nil, domain.Internal(err, "cannot ask systemd what %s runs", unit)
	}
	if res.Truncated {
		// A prefix cannot show that every command was looked at.
		return nil, domain.Internal(nil, "systemd's answer about what %s runs was cut short", unit)
	}
	var out []string
	for line := range strings.Lines(res.Stdout) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || !slices.Contains(execKeys, key) {
			continue
		}
		for _, m := range execPathPattern.FindAllStringSubmatch(value, -1) {
			out = append(out, m[1])
		}
	}
	return out, nil
}

func (s *Supervisor) Enable(ctx context.Context, unit string) error {
	return s.run(ctx, "enable", unit)
}
func (s *Supervisor) Disable(ctx context.Context, unit string) error {
	return s.run(ctx, "disable", unit)
}
func (s *Supervisor) Start(ctx context.Context, unit string) error { return s.run(ctx, "start", unit) }
func (s *Supervisor) Stop(ctx context.Context, unit string) error  { return s.run(ctx, "stop", unit) }

func (s *Supervisor) daemonReload(ctx context.Context) error {
	return s.run(ctx, "daemon-reload")
}

func (s *Supervisor) run(ctx context.Context, args ...string) error {
	_, err := s.runner.Run(ctx, exec.Command{
		Argv:          s.argv(args...),
		Timeout:       2 * time.Minute,
		CaptureOutput: true,
	})
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			hint := "this usually means the manager is not running as root"
			if s.user {
				hint = "check that your own systemd manager is running: `systemctl --user status`"
			}
			return domain.Internal(err, "systemctl %s failed: %s",
				strings.Join(args, " "), firstLine(exitErr.Stderr)).
				WithHint("%s", hint)
		}
		return domain.Internal(err, "cannot run systemctl %s", strings.Join(args, " "))
	}
	return nil
}

// Status reports a unit's state.
//
// `systemctl show` is used rather than `status`, because show emits key=value
// pairs meant for machines while status emits a human-readable block whose
// format changes between systemd versions.
//
// Under --root a unit by the product's name is the machine's, never the
// tree's, so it reads as not there, as InstalledUnits has it.
func (s *Supervisor) Status(ctx context.Context, unit string) (ports.UnitState, error) {
	if err := validateUnitName(unit); err != nil {
		return ports.UnitState{}, err
	}
	if s.underRoot {
		return ports.UnitState{Name: unit}, nil
	}

	res, err := s.runner.Run(ctx, exec.Command{
		Argv: s.argv("show", unit,
			"--property=LoadState,ActiveState,SubState,UnitFileState,ExecMainStatus"),
		Timeout:       30 * time.Second,
		CaptureOutput: true,
	})
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			// An unknown unit is a state to report, not a failure
			// of the query: doctor asks about units that may never
			// have been installed.
			return ports.UnitState{Name: unit, Loaded: false}, nil
		}
		return ports.UnitState{}, domain.Internal(err, "cannot query unit %s", unit)
	}

	props := parseProperties(res.Stdout)
	exitCode, _ := strconv.Atoi(props["ExecMainStatus"])

	return ports.UnitState{
		Name:     unit,
		Loaded:   props["LoadState"] == "loaded",
		Active:   props["ActiveState"],
		Sub:      props["SubState"],
		Enabled:  props["UnitFileState"] == "enabled" || props["UnitFileState"] == "enabled-runtime",
		ExitCode: exitCode,
	}, nil
}

// ValidateSchedule parses expr the way OnCalendar= will, with systemd's own
// parser rather than a copy of its grammar.
//
// Run on the machine that will load the unit, so the answer is the one this
// systemd version gives. systemd ships systemd-analyze beside systemctl; a host
// without it has nothing to ask, and the value is accepted unchecked, as every
// value was before this check existed. Refusing there would block a schedule
// on exactly the hosts least likely to render it. It needs no running systemd
// -- `calendar` is a pure parse -- so a container with the package installed
// is checked too.
func (s *Supervisor) ValidateSchedule(ctx context.Context, expr string) error {
	if strings.TrimSpace(expr) == "" {
		return nil
	}
	if _, err := s.runner.Look(s.analyze); err != nil {
		return nil
	}
	// `--` because an expression is an operand, never a flag, whatever
	// character it starts with.
	_, err := s.runner.Run(ctx, exec.Command{
		Argv:          []string{s.analyze, "calendar", "--", expr},
		Timeout:       30 * time.Second,
		CaptureOutput: true,
	})
	if err == nil {
		return nil
	}
	// A verdict only from a parser that finished. One killed by a signal from
	// outside -- the OOM killer, an operator's kill -- exits -1, and calling
	// that "cannot parse" would send somebody to rewrite a good expression.
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode > 0 {
		return domain.ValidationError(nil, "systemd cannot parse the schedule %q", expr).
			WithHint("it would be written to OnCalendar= and the timer would not load; " +
				"`systemd-analyze calendar '<expression>'` shows what one means, " +
				"e.g. `Sun *-*-* 04:00:00` or `*:0/5`")
	}
	return domain.Internal(err, "cannot run %s calendar", s.analyze)
}

// SchedulePeriod reads the next elapses systemd itself computes for expr and
// answers the shortest gap between them. Twenty cover what a delay of at most
// half an hour needs: a weekday list's shortest gap, February in a monthly
// schedule, the turn of the hour in a minute step that does not divide sixty.
// A host without systemd-analyze has no answer, as ValidateSchedule has none.
func (s *Supervisor) SchedulePeriod(ctx context.Context, expr string) (time.Duration, error) {
	if strings.TrimSpace(expr) == "" {
		return 0, nil
	}
	if _, err := s.runner.Look(s.analyze); err != nil {
		return 0, nil
	}
	res, err := s.runner.Run(ctx, exec.Command{
		Argv:          []string{s.analyze, "calendar", "--iterations=20", "--", expr},
		Timeout:       30 * time.Second,
		CaptureOutput: true,
	})
	if err != nil {
		return 0, domain.Internal(err, "cannot run %s calendar", s.analyze)
	}
	return shortestGap(res.Stdout), nil
}

// elapseLine is one elapse systemd-analyze prints in UTC: the "(in UTC)" line
// under each elapse when the local zone is another, the elapse itself when the
// local zone is UTC and that line is left out. Older systemd labels the later
// elapses "Iter. #N" rather than "Iteration #N".
var elapseLine = regexp.MustCompile(
	`^\s*(?:Next elapse|Iteration #\d+|Iter\. #\d+|\(in UTC\)): \S+ (\d{4}-\d\d-\d\d \d\d:\d\d:\d\d) UTC$`)

// shortestGap is the shortest gap between consecutive elapses in
// systemd-analyze calendar's output, zero with fewer than two.
func shortestGap(out string) time.Duration {
	var elapses []time.Time
	for line := range strings.SplitSeq(out, "\n") {
		if m := elapseLine.FindStringSubmatch(line); m != nil {
			if at, err := time.Parse(time.DateTime, m[1]); err == nil {
				elapses = append(elapses, at)
			}
		}
	}
	var gap time.Duration
	for i := 1; i < len(elapses); i++ {
		if d := elapses[i].Sub(elapses[i-1]); d > 0 && (gap == 0 || d < gap) {
			gap = d
		}
	}
	return gap
}

func parseProperties(out string) map[string]string {
	props := make(map[string]string, 8)
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			props[k] = v
		}
	}
	return props
}

// validateUnitName keeps a product name from becoming a path traversal.
// The name reaches both the filesystem and systemctl's argv.
func validateUnitName(name string) error {
	if name == "" {
		return domain.Internal(nil, "empty unit name")
	}
	if strings.ContainsAny(name, "/\\ ") || strings.Contains(name, "..") {
		return domain.Internal(nil, "invalid unit name %q", name)
	}
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// UnitParams is what the unit templates are rendered against.
type UnitParams struct {
	Product string

	// ManagerPath is the absolute path of the morzer binary. Units must
	// not rely on PATH: systemd's environment is not a login shell's.
	ManagerPath string

	// ConfigPath is passed as --config so a unit keeps working if the
	// default location ever changes.
	ConfigPath string

	Description string

	// BackupSchedule is an OnCalendar expression for the backup timer.
	BackupSchedule string

	// BackupPeriod, FleetPeriod and DoctorPeriod are the shortest gap between
	// their schedules' elapses. Each timer's delay is the smaller of its
	// maximum and a third of it; zero keeps the maximum.
	BackupPeriod, FleetPeriod, DoctorPeriod time.Duration

	// UpdateSchedule is an OnCalendar expression for the update timer.
	//
	// It *is* the maintenance window, which is worth stating because "add a
	// maintenance window" is the obvious next feature request: an operator
	// who wants updates only on Sunday mornings writes that expression in
	// `update.schedule`, and it arrives here verbatim (RFC 0016 decision 25).
	UpdateSchedule string

	// SkipUpdateJitter renders the update timer without RandomizedDelaySec.
	// See updateTimerTemplate for what the jitter is for and why a sandbox
	// is the one installation it does nothing for.
	SkipUpdateJitter bool

	// UpdateJitter is the update timer's RandomizedDelaySec. Zero renders
	// DefaultUpdateJitter.
	UpdateJitter time.Duration

	// UpdateTimer generates the update pair at all. A machine that follows
	// no channel gets no timer -- an installed unit that has nothing to poll
	// would contact nothing on a schedule and read, in `systemctl
	// list-timers`, as though it did.
	UpdateTimer bool

	// FleetSchedule is an OnCalendar expression for the fleet timer.
	FleetSchedule string

	// FleetInterval renders the fleet timer monotonic, every interval, in
	// place of FleetSchedule, when it is above zero.
	FleetInterval time.Duration

	// FleetTimer generates the fleet pair at all. False on a machine with
	// no target to publish to, for the reason UpdateTimer is false on one
	// with no channel: the unit would fail on every tick, and a unit that
	// fails on every tick is one an operator stops reading.
	FleetTimer bool

	// SyncTimer generates the sync pair at all, while `sync.enabled` is
	// (RFC 0057 §5.8).
	SyncTimer bool

	// SyncInterval is the sync timer's period. Zero renders
	// domain.DefaultSyncInterval.
	SyncInterval time.Duration

	// DoctorSchedule is an OnCalendar expression for the doctor timer.
	DoctorSchedule string

	// DoctorTimer generates the doctor pair at all (RFC 0043 §5.4): false on
	// a machine with no notify target and no metrics export, for the reason
	// FleetTimer is false on one with nowhere to publish.
	DoctorTimer bool

	// MetricsDir is the textfile directory the metrics pair writes into;
	// empty leaves the pair out (RFC 0047). Written into ExecStart= as it
	// stands, so domain.ValidateMetricsTextfile is what keeps it one
	// argument.
	MetricsDir string

	// RotateLogs asks for a job that rotates the services' logs, which only
	// launchd renders: no Linux runtime leaves its logs to the manager, so
	// nothing here reads it (#661).
	RotateLogs bool

	// SkipBackupTimer leaves the backup pair out (RFC 0030 row 4).
	//
	// The odd one out by name, and it has to be: the other two conditionals
	// are units that do not exist until something is configured, and this
	// is a unit that exists until something is declared. A caller who
	// forgets this field gets scheduled backups, which is the direction a
	// forgotten field must fall.
	SkipBackupTimer bool

	// EngineUnit is the unit the runtime's engine runs as, which the product
	// and backup units require and start after, and empty when the runtime
	// has none to wait for. The runtime names it, so these templates name no
	// runtime.
	EngineUnit string

	// BootSteps are rendered a unit each, in system scope alone (RFC 0075
	// §5.2), and BootStopMarker is the file whose presence skips them.
	BootSteps      []ports.BootStep
	BootStopMarker string
}

// unitSpec is one unit to render: its name, its template, the description that
// goes in it, and whether it is enabled at boot.
//
// A named type because the alternative was the same four-field anonymous struct
// written out five times, once per conditional block, with the field list
// repeated in full each time.
type unitSpec struct {
	name   string
	tmpl   string
	desc   string
	enable bool
}

// ServiceUnitName and friends derive unit names from the product.
func ServiceUnitName(product string) string        { return product + ".service" }
func BackupServiceUnitName(product string) string  { return product + "-backup.service" }
func BackupTimerUnitName(product string) string    { return product + "-backup.timer" }
func UpdateServiceUnitName(product string) string  { return product + "-update.service" }
func UpdateTimerUnitName(product string) string    { return product + "-update.timer" }
func FleetServiceUnitName(product string) string   { return product + "-fleet.service" }
func FleetTimerUnitName(product string) string     { return product + "-fleet.timer" }
func SyncServiceUnitName(product string) string    { return product + "-sync.service" }
func SyncTimerUnitName(product string) string      { return product + "-sync.timer" }
func DoctorServiceUnitName(product string) string  { return product + "-doctor.service" }
func DoctorTimerUnitName(product string) string    { return product + "-doctor.timer" }
func MetricsServiceUnitName(product string) string { return product + "-metrics.service" }
func MetricsTimerUnitName(product string) string   { return product + "-metrics.timer" }

// cgroupFile names this process's control groups, which systemd names after the
// unit a service's processes run in.
var cgroupFile = "/proc/self/cgroup"

// RunsAsBackupUnit reports whether this process runs in product's backup
// service, by the control group systemd put it in: `<slice>/demo-backup.service`
// under cgroup v2, a line per hierarchy under v1. An operator's shell runs in a
// session's scope, never in the service, so it cannot be taken for the timer's
// run; a file that cannot be read answers false.
func (s *Supervisor) RunsAsBackupUnit(product string) bool {
	data, err := os.ReadFile(cgroupFile)
	if err != nil {
		return false
	}
	unit := "/" + BackupServiceUnitName(product)
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.HasSuffix(strings.TrimSpace(line), unit) {
			return true
		}
	}
	return false
}

// serviceTemplate is the main unit.
//
// Three decisions are load-bearing:
//
//   - Type=oneshot with RemainAfterExit: `apply` converges and exits, it does
//     not stay resident. The unit represents "the product is applied", not "a
//     process is running".
//   - RestartPreventExitStatus=12: exit 12 means a human must look. Restarting
//     would spin, fill the journal, and bury the one message that matters.
//   - --plain and JSON logs: there is no TTY under systemd, and the journal
//     indexes structured fields.
const serviceTemplate = `[Unit]
Description={{.Description}}
Documentation=man:{{.Product}}(1)
{{if not .User}}After=network-online.target{{with .EngineUnit}} {{.}}{{end}}
Wants=network-online.target
{{else}}{{with .EngineUnit}}After={{.}}
{{end}}{{end}}{{with .EngineUnit}}Requires={{.}}
{{end}}
[Service]
{{template "env" .}}Type=oneshot
RemainAfterExit=yes
ExecStart={{command .ManagerPath}} apply --startup --plain --log-format json{{if .ConfigPath}} --config {{arg .ConfigPath}}{{end}}
ExecReload={{command .ManagerPath}} apply --plain --log-format json{{if .ConfigPath}} --config {{arg .ConfigPath}}{{end}}

# Exit 12 is requires-manual-intervention. Restarting on it would loop
# forever and bury the reason in the journal.
Restart=on-failure
RestartPreventExitStatus=12
RestartSec=30s

TimeoutStartSec=1800
{{template "oom" .}}StandardOutput=journal
StandardError=journal

[Install]
WantedBy={{if .User}}default.target{{else}}multi-user.target{{end}}
`

const backupServiceTemplate = `[Unit]
Description={{.Description}}
After={{.Product}}.service{{with .EngineUnit}} {{.}}{{end}}
{{with .EngineUnit}}Requires={{.}}
{{end}}
[Service]
{{template "env" .}}Type=oneshot
ExecStart={{command .ManagerPath}} backup --unattended --yes --plain --log-format json{{if .ConfigPath}} --config {{arg .ConfigPath}}{{end}}
TimeoutStartSec=7200
{{template "oom" .}}StandardOutput=journal
StandardError=journal
`

// backupTimerTemplate schedules backups.
//
// RandomizedDelaySec spreads load when several machines share a backup target,
// and Persistent catches up a run missed while the machine was off -- a VM
// that was down overnight should still get its daily backup.
const backupTimerTemplate = `[Unit]
Description={{.Description}}

[Timer]
OnCalendar={{.BackupSchedule}}
Persistent=true
RandomizedDelaySec={{.BackupJitterSeconds}}
FixedRandomDelay=yes

[Install]
WantedBy=timers.target
`

// updateServiceTemplate runs one scheduled update tick.
//
// `--unattended` is the whole difference from what an operator types: it
// follows the channel, stages what it finds, and installs it only if the release
// declares that a failure cannot end needing a database restore.
//
// No Restart= at all, unlike the main unit. A tick that failed is a tick; the
// timer brings the next one, and restarting a oneshot that just refused an
// update would retry the refusal every thirty seconds until the journal is the
// only thing on the disk.
const updateServiceTemplate = `[Unit]
Description={{.Description}}
After={{if not .User}}network-online.target {{end}}{{.Product}}.service
{{if not .User}}Wants=network-online.target
{{end}}
[Service]
{{template "env" .}}Type=oneshot
ExecStart={{command .ManagerPath}} update --unattended --plain --log-format json{{if .ConfigPath}} --config {{arg .ConfigPath}}{{end}}
TimeoutStartSec=3600
{{template "oom" .}}StandardOutput=journal
StandardError=journal
`

// updateTimerTemplate schedules the poll.
//
// RandomizedDelaySec is not decoration here: without it every installation of a
// product asks the vendor's registry at the same second of the same minute, and
// the vendor discovers their customer base by watching their own rate limiter.
//
// Except on a sandbox (RFC 0016 decision 26), which polls its own vendor's
// registry: there is no customer base to spread, and a delay of up to half an
// hour on every tick turns "follow main every five minutes" into every five to
// thirty-five.
//
// An operator sets the spread, or none, as `update.randomized_delay` (RFC 0016
// decision 31); the two defaults above are what an unset one means.
//
// Persistent catches up a tick missed while the machine was off, which is the
// case a laptop-shaped deployment hits daily.
const updateTimerTemplate = `[Unit]
Description={{.Description}}

[Timer]
OnCalendar={{.UpdateSchedule}}
Persistent=true
{{- if not .SkipUpdateJitter}}
RandomizedDelaySec={{printf "%.0f" .UpdateJitter.Seconds}}
FixedRandomDelay=yes
{{- end}}

[Install]
WantedBy=timers.target
`

// fleetServiceTemplate publishes this installation's row (RFC 0026 P4).
//
// The last phase of that design, and deliberately so: a scheduled publisher
// built before the payload was stable would have put badly-shaped objects in
// twelve buckets, and objects in buckets are the one thing this design cannot
// recall.
//
// No Restart=, like the update tick and for the same reason. A publish that
// failed is a gap in a *view* whose subject -- the deployment -- is fine, and
// this machine still knows everything the row would have said. The next tick
// carries the current truth, which is better than a retry carrying the old one.
//
// After the product's own service so a machine that has just booted publishes
// what converged rather than what was still starting: the row's health counts
// come from the runtime, and "0/3 up" thirty seconds into a boot is a true
// statement about a moment nobody wants a fleet screen to be showing.
const fleetServiceTemplate = `[Unit]
Description={{.Description}}
After={{if not .User}}network-online.target {{end}}{{.Product}}.service
{{if not .User}}Wants=network-online.target
{{end}}
[Service]
{{template "env" .}}Type=oneshot
ExecStart={{command .ManagerPath}} fleet publish --plain --log-format json{{if .ConfigPath}} --config {{arg .ConfigPath}}{{end}}
TimeoutStartSec=300
{{template "oom" .}}StandardOutput=journal
StandardError=journal
`

// fleetTimerTemplate schedules it.
//
// Hourly, which is the one place this project's timers differ in kind rather
// than in hour. A backup's value does not decay between runs and a row's is
// nothing but its age: `fleet ls` calls a row stale after a day by default, so
// a daily publisher would sit exactly at the threshold and report healthy
// machines as stale whenever scheduler jitter went the wrong way.
//
// RandomizedDelaySec spreads twelve machines that share one prefix, and
// Persistent catches up a machine that was off -- which publishes a fresh row
// at boot, the moment somebody is most likely to be looking at the fleet.
const fleetTimerTemplate = `[Unit]
Description={{.Description}}

[Timer]
OnCalendar={{.FleetSchedule}}
Persistent=true
RandomizedDelaySec={{.FleetJitterSeconds}}
FixedRandomDelay=yes

[Install]
WantedBy=timers.target
`

// fleetIntervalTimerTemplate schedules the fleet publish every interval after
// the last, as the sync timer runs (RFC 0070 decision 4). OnBootSec publishes
// after a boot, as Persistent does for the calendar timer; a timer rewritten
// from the calendar fires at the daemon-reload that installs it, since its
// OnBootSec has passed (.telltale/specs/0070-a-desired-state-document-sets-how-often-a-machine-syncs-and-reports/logs/rfc-0070-intervals.md, U3).
const fleetIntervalTimerTemplate = `[Unit]
Description={{.Description}}

[Timer]
OnBootSec=2min
OnUnitActiveSec={{.FleetPeriodSeconds}}
RandomizedDelaySec={{.FleetIntervalJitterSeconds}}

[Install]
WantedBy=timers.target
`

// FleetPeriodSeconds is the fleet timer's interval, in whole seconds.
func (p UnitParams) FleetPeriodSeconds() int64 { return int64(p.FleetInterval.Seconds()) }

// FleetIntervalJitterSeconds is a third of it.
func (p UnitParams) FleetIntervalJitterSeconds() int64 { return p.FleetPeriodSeconds() / 3 }

// syncServiceTemplate runs one sync cycle (RFC 0057 §5.8).
//
// `--unattended` makes a tick that cannot take the lock exit 0, as an update
// tick does: an operator's apply is in the way and the next tick is soon. No
// Restart=, like every tick here: a refused document is recorded and is not
// tried again, so a restart would only fetch it twice.
const syncServiceTemplate = `[Unit]
Description={{.Description}}
After={{if not .User}}network-online.target {{end}}{{.Product}}.service
{{if not .User}}Wants=network-online.target
{{end}}
[Service]
{{template "env" .}}Type=oneshot
ExecStart={{command .ManagerPath}} sync now --unattended --plain --log-format json{{if .ConfigPath}} --config {{arg .ConfigPath}}{{end}}
TimeoutStartSec=3600
{{template "oom" .}}StandardOutput=journal
StandardError=journal
`

// syncTimerTemplate schedules it every interval after the last tick, rather
// than on a calendar: the interval is a duration (`sync.interval`), and a
// machine that was off has nothing to catch up, since only the newest document
// is ever applied. The delay spreads machines that read one bucket, by up to a
// third of the interval.
const syncTimerTemplate = `[Unit]
Description={{.Description}}

[Timer]
OnBootSec=2min
OnUnitActiveSec={{.SyncPeriodSeconds}}
RandomizedDelaySec={{.SyncJitterSeconds}}

[Install]
WantedBy=timers.target
`

// SyncPeriodSeconds is the sync timer's period, in whole seconds.
func (p UnitParams) SyncPeriodSeconds() int64 {
	if p.SyncInterval <= 0 {
		return int64(domain.DefaultSyncInterval.Seconds())
	}
	return int64(p.SyncInterval.Seconds())
}

// SyncJitterSeconds is a third of the period.
func (p UnitParams) SyncJitterSeconds() int64 { return p.SyncPeriodSeconds() / 3 }

// The calendar timers' greatest delays. FixedRandomDelay keeps each machine's
// offset the same at every run, so a delay longer than the period would still
// keep the cadence; the third of the period is for a systemd older than 247,
// which ignores FixedRandomDelay and draws a new delay every run.
const (
	DefaultBackupJitter = 15 * time.Minute
	DefaultFleetJitter  = 15 * time.Minute
	DefaultDoctorJitter = 30 * time.Minute
)

// BackupJitterSeconds is the backup timer's RandomizedDelaySec.
func (p UnitParams) BackupJitterSeconds() int64 {
	return jitterSeconds(DefaultBackupJitter, p.BackupPeriod)
}

// FleetJitterSeconds is the fleet timer's RandomizedDelaySec.
func (p UnitParams) FleetJitterSeconds() int64 {
	return jitterSeconds(DefaultFleetJitter, p.FleetPeriod)
}

// DoctorJitterSeconds is the doctor timer's RandomizedDelaySec.
func (p UnitParams) DoctorJitterSeconds() int64 {
	return jitterSeconds(DefaultDoctorJitter, p.DoctorPeriod)
}

// jitterSeconds is the smaller of ceiling and a third of period, in whole
// seconds; no period keeps ceiling.
func jitterSeconds(ceiling, period time.Duration) int64 {
	if period > 0 && period/3 < ceiling {
		return int64((period / 3).Seconds())
	}
	return int64(ceiling.Seconds())
}

// doctorServiceTemplate runs the scheduled `doctor` (RFC 0043 §5.4): it sends
// the outbox, runs every check and notifies one `doctor.finished` when one
// warns or fails.
//
// No Restart=, like the update and fleet ticks: a failing check is the report,
// and the next tick carries the current truth. It exits 3 on a failed check,
// which systemd records as the unit's failure.
const doctorServiceTemplate = `[Unit]
Description={{.Description}}
After={{if not .User}}network-online.target {{end}}{{.Product}}.service
{{if not .User}}Wants=network-online.target
{{end}}
[Service]
{{template "env" .}}Type=oneshot
ExecStart={{command .ManagerPath}} doctor --unattended --plain --log-format json{{if .ConfigPath}} --config {{arg .ConfigPath}}{{end}}
TimeoutStartSec=900
StandardOutput=journal
StandardError=journal
`

// doctorTimerTemplate schedules it. Persistent catches up a machine that was
// off, and the delay spreads machines that report to one receiver.
const doctorTimerTemplate = `[Unit]
Description={{.Description}}

[Timer]
OnCalendar={{.DoctorSchedule}}
Persistent=true
RandomizedDelaySec={{.DoctorJitterSeconds}}
FixedRandomDelay=yes

[Install]
WantedBy=timers.target
`

// metricsServiceTemplate writes the status metrics into the node exporter's
// textfile directory (RFC 0047 §5.2). The directory is in the command rather
// than read from the state, so a run whose state will not load still knows
// where to say so (decision 15).
const metricsServiceTemplate = `[Unit]
Description={{.Description}}
After={{.Product}}.service

[Service]
{{template "env" .}}Type=oneshot
ExecStart={{command .ManagerPath}} metrics --textfile {{.MetricsDir}} --plain --log-format json{{if .ConfigPath}} --config {{arg .ConfigPath}}{{end}}
TimeoutStartSec=120
StandardOutput=journal
StandardError=journal
`

// metricsTimerTemplate runs it every minute. Not Persistent: a run missed
// while the machine was off is not worth catching up, since the next one
// writes the current state anyway.
const metricsTimerTemplate = `[Unit]
Description={{.Description}}

[Timer]
OnCalendar=*:*:00
AccuracySec=1s

[Install]
WantedBy=timers.target
`

// DefaultDoctorSchedule runs the scheduled `doctor` each morning, after the
// nightly backup and update ticks, so it reports on both.
const DefaultDoctorSchedule = "*-*-* 06:00:00"

// DefaultFleetSchedule publishes on the hour.
//
// See fleetTimerTemplate: hourly against a staleness default of a day gives a
// machine twenty-four chances to be current, so one missed tick is not a row
// somebody investigates.
const DefaultFleetSchedule = domain.DefaultFleetSchedule

// DefaultUpdateSchedule is a daily check at an hour when nobody is deploying.
//
// Daily rather than every few minutes: the cost of a tick belongs to the
// vendor's registry, and a default that polled aggressively would be this
// manager spending somebody else's budget by nobody's decision.
const DefaultUpdateSchedule = "*-*-* 03:30:00"

// DefaultUpdateJitter is the update timer's spread when the installation sets
// none. See updateTimerTemplate for what it protects.
const DefaultUpdateJitter = 30 * time.Minute

// DefaultBackupSchedule is a nightly backup at a quiet hour.
const DefaultBackupSchedule = "*-*-* 02:30:00"

// BuildUnits renders the unit set for a product, for the system's manager.
func BuildUnits(p UnitParams) ([]ports.Unit, error) { return buildUnits(p, unitData{}) }

// buildUnits renders the unit set in scope, whose UnitParams it ignores.
func buildUnits(p UnitParams, scope unitData) ([]ports.Unit, error) {
	// Each schedule is one line of a root-owned file, so this refuses a value
	// that could be two. The lifecycle layer validates the one an operator can
	// set, and this is deliberately a second check rather than a repeat of it:
	// the guard that matters is the one nearest the write, because it holds
	// for a caller that has not been written yet. A newline here is a second
	// directive, and `Unit=` in a [Timer] section names what the timer starts.
	for _, s := range []struct{ field, value string }{
		{"backup schedule", p.BackupSchedule},
		{"update schedule", p.UpdateSchedule},
		{"fleet schedule", p.FleetSchedule},
		{"doctor schedule", p.DoctorSchedule},
	} {
		if strings.ContainsAny(s.value, "\n\r") {
			return nil, domain.Internal(nil,
				"the %s carries a line break and would add a directive to the unit",
				s.field)
		}
	}

	// systemd refuses a command whose path carries a quote, a backslash or a
	// control character, however it is quoted, and would load none of these.
	if refusedInCommand(p.ManagerPath) {
		return nil, domain.Preflight(nil,
			"the manager's path %q carries a character systemd refuses in a unit's command", p.ManagerPath).
			WithHint("install the manager in a directory whose path has no quote, backslash or control character")
	}

	// Trimmed, not just compared: a whitespace-only schedule is non-empty, so
	// an exact check on "" would skip the default and render `OnCalendar=`
	// with nothing after it, which systemd refuses to load.
	if strings.TrimSpace(p.BackupSchedule) == "" {
		p.BackupSchedule = DefaultBackupSchedule
	}
	if strings.TrimSpace(p.UpdateSchedule) == "" {
		p.UpdateSchedule = DefaultUpdateSchedule
	}
	if strings.TrimSpace(p.FleetSchedule) == "" {
		p.FleetSchedule = DefaultFleetSchedule
	}
	if strings.TrimSpace(p.DoctorSchedule) == "" {
		p.DoctorSchedule = DefaultDoctorSchedule
	}
	if p.UpdateJitter <= 0 {
		p.UpdateJitter = DefaultUpdateJitter
	}
	if p.Description == "" {
		p.Description = p.Product + " (managed by morzer)"
	}

	steps, err := bootStepUnits(p, scope.User)
	if err != nil {
		return nil, err
	}

	specs := []unitSpec{
		{ServiceUnitName(p.Product), serviceTemplate, p.Description, true},
	}

	// The backup pair, which used to be as unconditional as the service
	// above it (RFC 0030 row 4).
	//
	// Left out rather than generated-and-disabled, which is the same choice
	// the update and fleet pairs make: a unit that exists and never fires
	// still appears in `systemctl list-timers`, still has to be explained,
	// and is one reconciliation away from being switched on by something
	// that reads its spec rather than the installation.
	if !p.SkipBackupTimer {
		specs = append(specs,
			unitSpec{BackupServiceUnitName(p.Product), backupServiceTemplate,
				p.Product + " backup", false},
			// The timer is enabled, not the backup service: enabling
			// a oneshot service would run it at every boot.
			unitSpec{BackupTimerUnitName(p.Product), backupTimerTemplate,
				p.Product + " scheduled backup", true},
		)
	}

	if p.UpdateTimer {
		specs = append(specs,
			unitSpec{UpdateServiceUnitName(p.Product), updateServiceTemplate,
				p.Product + " update check", false},
			// The timer is enabled, not the service, for the same
			// reason the backup pair is: enabling a oneshot would
			// run it at every boot.
			unitSpec{UpdateTimerUnitName(p.Product), updateTimerTemplate,
				p.Product + " scheduled update check", true},
		)
	}

	if p.FleetTimer {
		timer := fleetTimerTemplate
		if p.FleetInterval > 0 {
			timer = fleetIntervalTimerTemplate
		}
		specs = append(specs,
			unitSpec{FleetServiceUnitName(p.Product), fleetServiceTemplate,
				p.Product + " fleet row", false},
			// The timer is enabled and the service is not, which is the
			// third time this file says so and the third time it is
			// load-bearing: enabling a oneshot runs it at every boot.
			unitSpec{FleetTimerUnitName(p.Product), timer,
				p.Product + " scheduled fleet publish", true},
		)
	}

	if p.SyncTimer {
		specs = append(specs,
			unitSpec{SyncServiceUnitName(p.Product), syncServiceTemplate,
				p.Product + " sync", false},
			// The timer is enabled and the service is not: enabling a
			// oneshot runs it at every boot.
			unitSpec{SyncTimerUnitName(p.Product), syncTimerTemplate,
				p.Product + " scheduled sync", true},
		)
	}

	if p.DoctorTimer {
		specs = append(specs,
			unitSpec{DoctorServiceUnitName(p.Product), doctorServiceTemplate,
				p.Product + " doctor", false},
			// The timer is enabled and the service is not: enabling a
			// oneshot runs it at every boot.
			unitSpec{DoctorTimerUnitName(p.Product), doctorTimerTemplate,
				p.Product + " scheduled doctor", true},
		)
	}

	if p.MetricsDir != "" {
		if err := domain.ValidateMetricsTextfile(p.MetricsDir); err != nil {
			return nil, domain.Internal(err, "the metrics directory cannot be written into a unit")
		}
		specs = append(specs,
			unitSpec{MetricsServiceUnitName(p.Product), metricsServiceTemplate,
				p.Product + " metrics", false},
			// The timer is enabled and the service is not: enabling a
			// oneshot runs it at every boot.
			unitSpec{MetricsTimerUnitName(p.Product), metricsTimerTemplate,
				p.Product + " scheduled metrics", true},
		)
	}

	units := make([]ports.Unit, 0, len(specs))
	for _, spec := range specs {
		params := p
		params.Description = spec.desc
		scope.UnitParams = params

		rendered, err := renderUnit(spec.name, spec.tmpl, scope)
		if err != nil {
			return nil, err
		}
		units = append(units, ports.Unit{Name: spec.name, Contents: rendered, Enable: spec.enable})
	}
	return append(units, steps...), nil
}

// unitData is what a template renders: the parameters, and the scope the
// supervisor writes for. Not fields of UnitParams, which mirrors the port's
// and so may hold only what the lifecycle layer decides.
//
// A user unit names no network-online.target, which only the system manager
// has, and keeps the runtime's engine unit. For Compose that is docker.service,
// which in the user's manager is rootless Docker's own unit
// (.telltale/logs/quadlet-adapter.md, U3).
type unitData struct {
	UnitParams
	User bool
	Env  []string
}

// envTemplate is a service unit's Environment= lines, one per entry, each one
// quoted word, so a path with a space stays one assignment.
const envTemplate = `{{define "env"}}{{range .Env}}Environment={{value .}}
{{end}}{{end}}{{define "oom"}}{{if not .User}}OOMScoreAdjust=-500
{{end}}{{end}}`

// The "oom" template is set in the units that run an operation. A manager the
// OOM killer takes leaves its operation unfinished, holding back every one after
// it, and on a small host it was the likeliest victim (#574). -500 is dockerd's
// own score; the containers dockerd starts keep the default. A process the
// manager starts itself, a hook among them, inherits the score. Only the
// system's manager is asked: a user's manager cannot lower a score below its
// own, and ignores the line (measured on systemd 262, where the unit ran at the
// user manager's 100).

// unitQuoted escapes what would end a double-quoted systemd word or be read as
// an escape inside it, and doubles `%`, which systemd expands as a specifier
// inside quotes too.
var unitQuoted = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`, "\r", `\r`, "%", "%%")

// unitValue is s as one double-quoted systemd word, as an Environment= line
// takes it.
func unitValue(s string) string { return `"` + unitQuoted.Replace(s) + `"` }

// unitCommand is s as the command of an Exec*= line: as it stands while nothing
// in it is special to systemd, which is every ordinary path, and otherwise
// quoted as unitValue quotes it. ExecWords reads it back.
func unitCommand(s string) string {
	if !strings.ContainsAny(s, " \t\n\r\"'\\%") {
		return s
	}
	return unitValue(s)
}

// unitArg is s as an argument after the command, where systemd also expands
// variables, so a `$` is doubled. An empty argument is quoted, or systemd
// would drop it, and a lone `;` escaped, or systemd would end the command
// there and read what follows as another (.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075.md, review of #568).
func unitArg(s string) string {
	switch s {
	case "":
		return `""`
	case ";":
		return `\;`
	}
	return unitCommand(strings.ReplaceAll(s, "$", "$$"))
}

// ExecWords splits the value of an Exec*= line into its words, undoing what
// unitCommand and unitArg write: quotes, C escapes, a doubled `%`, and a
// doubled `$` after the command. A specifier or a variable is left as written.
func ExecWords(value string) []string {
	var words []string
	var word strings.Builder
	inWord, quote := false, byte(0)
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case quote == 0 && (c == ' ' || c == '\t'):
			if inWord {
				words, inWord = append(words, word.String()), false
				word.Reset()
			}
			continue
		case quote != 0 && c == quote:
			quote = 0
		case quote == 0 && (c == '"' || c == '\''):
			quote = c
		case c == '\\' && i+1 < len(value):
			i++
			word.WriteByte(unescaped(value[i]))
		case c == '%' && i+1 < len(value) && value[i+1] == '%':
			i++
			word.WriteByte('%')
		default:
			word.WriteByte(c)
		}
		inWord = true
	}
	if inWord {
		words = append(words, word.String())
	}
	for i := 1; i < len(words); i++ {
		words[i] = strings.ReplaceAll(words[i], "$$", "$")
	}
	return words
}

// unescaped is the byte a C escape names.
func unescaped(c byte) byte {
	switch c {
	case 'n':
		return '\n'
	case 't':
		return '\t'
	case 'r':
		return '\r'
	}
	return c
}

// unitPath is s as the value of a directive that takes a path as it stands,
// WorkingDirectory= and the like, which expand specifiers but unquote nothing.
func unitPath(s string) string { return strings.ReplaceAll(s, "%", "%%") }

// isControl is a character no directive's value can carry: a line break would
// end it and start another.
func isControl(r rune) bool { return r < ' ' || r == 0x7f }

// refusedInCommand reports a path systemd refuses as a command's, however it
// is quoted: one carrying a quote, a backslash or a control character.
func refusedInCommand(path string) bool {
	return strings.ContainsFunc(path, func(r rune) bool { return isControl(r) || strings.ContainsRune(`"'\`, r) })
}

var unitFuncs = template.FuncMap{"command": unitCommand, "arg": unitArg, "value": unitValue, "path": unitPath}

func renderUnit(name, tmpl string, p any) ([]byte, error) {
	t, err := template.New(name).Funcs(unitFuncs).Option("missingkey=error").Parse(envTemplate + tmpl)
	if err != nil {
		return nil, domain.Internal(err, "cannot parse the %s unit template", name)
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, p); err != nil {
		return nil, domain.Internal(err, "cannot render the %s unit", name)
	}
	return buf.Bytes(), nil
}

// UnitNames lists the units this supervisor manages for a product.
// UnitNames lists every unit this supervisor may own for a product, whether or
// not this installation generates it.
//
// Deliberately the superset. It is what removal walks, and a machine that once
// followed a channel and then stopped must still have its update timer taken
// away -- a list narrowed to what the *current* configuration generates would
// leave the orphan running.
func UnitNames(product string) []string {
	return []string{
		ServiceUnitName(product),
		BackupServiceUnitName(product),
		BackupTimerUnitName(product),
		UpdateServiceUnitName(product),
		UpdateTimerUnitName(product),
		FleetServiceUnitName(product),
		FleetTimerUnitName(product),
		SyncServiceUnitName(product),
		SyncTimerUnitName(product),
		DoctorServiceUnitName(product),
		DoctorTimerUnitName(product),
		MetricsServiceUnitName(product),
		MetricsTimerUnitName(product),
	}
}

// ManagerPath resolves the running binary's absolute path, for embedding in
// units. A relative path would break the moment systemd ran it from /.
func ManagerPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "morzer"
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return exe
	}
	return resolved
}

// Units renders the unit set for a product, satisfying ports.Supervisor.
func (s *Supervisor) Units(params ports.UnitParams) ([]ports.Unit, error) {
	// Field by field, and every field: this is the seam where a port field
	// added later is silently dropped, and the value that goes missing is
	// read as its zero. `TestTheTwoUnitParamsCarryTheSameFields` fails when
	// the two structs stop agreeing, which is the half of that a test can
	// see without knowing what each field means.
	return buildUnits(UnitParams{
		Product:          params.Product,
		ManagerPath:      params.ManagerPath,
		ConfigPath:       params.ConfigPath,
		Description:      params.Description,
		BackupSchedule:   params.BackupSchedule,
		BackupPeriod:     params.BackupPeriod,
		FleetPeriod:      params.FleetPeriod,
		DoctorPeriod:     params.DoctorPeriod,
		SkipBackupTimer:  params.SkipBackupTimer,
		UpdateSchedule:   params.UpdateSchedule,
		UpdateTimer:      params.UpdateTimer,
		SkipUpdateJitter: params.SkipUpdateJitter,
		UpdateJitter:     params.UpdateJitter,
		FleetSchedule:    params.FleetSchedule,
		FleetInterval:    params.FleetInterval,
		FleetTimer:       params.FleetTimer,
		SyncTimer:        params.SyncTimer,
		SyncInterval:     params.SyncInterval,
		DoctorSchedule:   params.DoctorSchedule,
		DoctorTimer:      params.DoctorTimer,
		MetricsDir:       params.MetricsDir,
		RotateLogs:       params.RotateLogs,
		EngineUnit:       params.EngineUnit,
		BootSteps:        params.BootSteps,
		BootStopMarker:   params.BootStopMarker,
	}, unitData{User: s.user, Env: s.env})
}

// ManagedUnitNames lists the units this supervisor owns for a product.
func (s *Supervisor) ManagedUnitNames(product string) []string { return UnitNames(product) }

// BootStepUnitName is a boot step's unit, `<product>.boot-<step>.service`
// (RFC 0075 decision 5). A dot cannot occur in a product's name, so no other
// installation's unit or step unit can carry the prefix.
func BootStepUnitName(product, step string) string {
	return bootStepPrefix(product) + step + ".service"
}

func bootStepPrefix(product string) string { return product + ".boot-" }

// BootStepUnits lists the product's boot step units on disk, by the prefix only
// its steps carry. The disk is the record: no list of them is kept anywhere
// else (RFC 0075 decision 14), so this answers on a host where the daemon is
// not running, as InstalledUnits does.
func (s *Supervisor) BootStepUnits(_ context.Context, product string) ([]string, error) {
	if s.underRoot {
		return nil, nil
	}
	entries, err := os.ReadDir(s.unitDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, domain.Internal(err, "cannot list the units in %s", s.unitDir)
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, bootStepPrefix(product)) && strings.HasSuffix(name, ".service") {
			out = append(out, name)
		}
	}
	return out, nil
}

// BootStepUnit reads a step unit's file from the unit directory, or nil when
// it is absent.
func (s *Supervisor) BootStepUnit(_ context.Context, name string) ([]byte, error) {
	if err := validateUnitName(name); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(s.unitDir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, domain.Internal(err, "cannot read unit %s", name)
	}
	return raw, nil
}

// bootStepTemplate is a boot step's unit (RFC 0075 §5.2): a oneshot that stays
// active once it has run, enabled and never started at install (decisions 2
// and 19).
//
// before-network has the start ordering of Debian's nftables.service, plus
// After=local-fs.target since the command and its environment file are on
// disk, and without that unit's Conflicts= and Before=shutdown.target, so a
// kill switch stays until the kernel halts (decision 38). Its own
// Wants=network-pre.target is what pulls that passive target in. It is wanted,
// never required, by what follows, so it never blocks boot (decisions 17 and
// 39). before-services runs after the network and the engine, before the boot
// job. A step is After= the one before it at its stage, with no Requires=, so
// one that fails does not skip the next (decision 6).
//
// Both timeouts are the step's, so a step that ignores SIGTERM is bounded by
// it and not by the host's DefaultTimeoutStopSec (decision 39).
// WatchdogSignal=SIGKILL is what a stop timeout sends under the abort failure
// mode, which Fedora's service.d drop-in sets and which outranks this file;
// under terminate and kill it is FinalKillSignal, SIGKILL by default. So no
// failure mode is written, and the step ends with SIGKILL either way
// (.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075.md).
const bootStepTemplate = `[Unit]
Description={{.Product}} boot step {{.Step.Name}} (managed by morzer)
{{if .BeforeNetwork}}DefaultDependencies=no
After=local-fs.target{{with .After}} {{.}}{{end}}
Before=network-pre.target
Wants=network-pre.target
{{else}}After=network-online.target{{with .EngineUnit}} {{.}}{{end}}{{with .After}} {{.}}{{end}}
Wants=network-online.target
Before={{.Product}}.service
{{end}}ConditionPathExists=!{{path .BootStopMarker}}

[Service]
Type=oneshot
RemainAfterExit=yes
WorkingDirectory={{path .Step.Dir}}
EnvironmentFile={{path .Step.EnvFile}}
ExecStart={{command .Command}}{{range .Args}} {{arg .}}{{end}}
{{with .UndoCommand}}ExecStopPost={{command .}}{{range $.UndoArgs}} {{arg .}}{{end}}
{{end}}SuccessExitStatus=2
TimeoutStartSec={{.Timeout}}
TimeoutStopSec={{.Timeout}}
WatchdogSignal=SIGKILL
StandardOutput=journal
StandardError=journal

[Install]
WantedBy={{if .BeforeNetwork}}sysinit.target{{else}}multi-user.target{{end}}
`

// bootStepData is what bootStepTemplate renders.
type bootStepData struct {
	UnitParams
	Step          ports.BootStep
	BeforeNetwork bool

	// After is the unit of the step before this one at its stage.
	After string

	// Command is the step's file in its release's directory, Args the rest.
	Command string
	Args    []string

	// UndoCommand and UndoArgs are the step's undo as Command and Args are,
	// or empty: its ExecStopPost= (decision 13).
	UndoCommand string
	UndoArgs    []string

	// Timeout is the step's, in whole seconds rounded up.
	Timeout int64
}

// bootStepName is a step's name: the task pattern its manifest entry takes
// (RFC 0075 §5.1), which keeps its unit one systemd name and its prefix exact.
var bootStepName = regexp.MustCompile(domain.TaskNamePattern)

// bootStepUnits renders a unit for each boot step, in system scope alone
// (RFC 0075 decision 4).
//
// Every value is checked here although the manifest's load and the lifecycle
// check what they own first, for the reason the schedules above are: the
// guard nearest the write holds for a caller not yet written. A step reaches
// root at every boot with nobody watching.
func bootStepUnits(p UnitParams, user bool) ([]ports.Unit, error) {
	if len(p.BootSteps) == 0 {
		return nil, nil
	}
	names := make([]string, len(p.BootSteps))
	for i, step := range p.BootSteps {
		names[i] = step.Name
	}
	if user {
		return nil, domain.Preflight(nil, "a user installation cannot run the boot steps %s",
			strings.Join(names, ", ")).
			WithHint("a boot step runs under the system's systemd, before the network or the services; " +
				"a user's own manager has no order against either (RFC 0075 decision 4)")
	}
	if err := checkUnitPath("the boot steps' stop marker", p.BootStopMarker); err != nil {
		return nil, err
	}

	units := make([]ports.Unit, 0, len(p.BootSteps))
	after := map[domain.BootStage]string{}
	for i, step := range p.BootSteps {
		if !bootStepName.MatchString(step.Name) || slices.Contains(names[:i], step.Name) {
			return nil, domain.Internal(nil, "the boot step name %q is not one a unit can take once", step.Name)
		}
		var network bool
		switch step.Stage {
		case domain.BootBeforeNetwork:
			network = true
		case domain.BootBeforeServices:
		default:
			return nil, domain.Internal(nil, "boot step %s names the stage %q, which this manager does not know",
				step.Name, step.Stage)
		}
		if step.Timeout <= 0 {
			return nil, domain.Internal(nil, "boot step %s has no timeout, and systemd reads 0 as none", step.Name)
		}
		if err := checkUnitPath("boot step "+step.Name+"'s directory", step.Dir); err != nil {
			return nil, err
		}
		if err := checkUnitPath("boot step "+step.Name+"'s environment file", step.EnvFile); err != nil {
			return nil, err
		}
		if strings.ContainsAny(step.EnvFile, `*?[\`) {
			return nil, domain.Preflight(nil, "boot step %s's environment file %q holds a wildcard or a backslash",
				step.Name, step.EnvFile).
				WithHint("systemd reads EnvironmentFile= as a wildcard pattern, so the step would load another file " +
					"or none; place the installation under a path without *, ?, [ or \\")
		}
		command, err := stepCommand(step, "command", step.Command)
		if err != nil {
			return nil, err
		}
		var undo string
		if step.Undo != nil {
			if undo, err = stepCommand(step, "undo", step.Undo); err != nil {
				return nil, err
			}
		}

		name := BootStepUnitName(p.Product, step.Name)
		data := bootStepData{
			UnitParams: p, Step: step, BeforeNetwork: network, After: after[step.Stage],
			Command: command, Args: step.Command[1:], Timeout: int64(math.Ceil(step.Timeout.Seconds())),
		}
		if undo != "" {
			data.UndoCommand, data.UndoArgs = undo, step.Undo[1:]
		}
		rendered, err := renderUnit(name, bootStepTemplate, data)
		if err != nil {
			return nil, err
		}
		units = append(units, ports.Unit{Name: name, Contents: rendered, Enable: true})
		after[step.Stage] = name
	}
	return units, nil
}

// stepCommand is a step's command or undo as its unit runs it: the file in the
// release's own directory, refused unless systemd would run exactly that with
// exactly the arguments declared.
func stepCommand(step ports.BootStep, what string, command []string) (string, error) {
	if len(command) == 0 || !filepath.IsLocal(command[0]) {
		return "", domain.Internal(nil, "boot step %s's %s %q is not a file of its release", step.Name, what, command)
	}
	path := filepath.Join(step.Dir, command[0])
	if refusedInCommand(path) {
		return "", domain.Preflight(nil,
			"boot step %s's %s %q carries a character systemd refuses in a unit's command", step.Name, what, path).
			WithHint("the release names a file whose path has a quote, a backslash or a control character; " +
				"systemd would not load the unit")
	}
	// No process's argument can hold a NUL, and a unit file cannot carry one
	// quoted or escaped.
	if arg := slices.IndexFunc(command[1:], func(a string) bool { return strings.ContainsRune(a, 0) }); arg >= 0 {
		return "", domain.Preflight(nil, "boot step %s's %s argument %d holds a NUL, which no command's argument can carry",
			step.Name, what, arg+1).
			WithHint("the release declares an argument with a NUL in it; systemd would not load the unit")
	}
	return path, nil
}

// checkUnitPath refuses a path a unit cannot carry as one directive's value.
func checkUnitPath(what, path string) error {
	if !filepath.IsAbs(path) || strings.ContainsFunc(path, isControl) {
		return domain.Internal(nil, "%s %q is not one absolute path", what, path)
	}
	return nil
}

// CmdlinePath is the kernel command line the initrd acted on.
const CmdlinePath = "/proc/cmdline"

// initrdNetworkModules are the dracut modules that bring up a link in the
// initrd, as `lsinitrd -m` names them.
var initrdNetworkModules = []string{"network", "network-legacy", "network-manager", "systemd-networkd"}

// InitrdNetwork is doctor's probe for an initrd that brings up the network
// before a before-network step runs (RFC 0075 §9, decision 9): why, or
// nothing. Nothing after the switch root records which link the initrd
// configured, so the command line it acted on is read for rd.neednet or an
// ip= other than off or none, then `lsinitrd -m`, which needs dracut and root,
// for a network module. Neither found, or neither readable, is nothing: the
// warning is advice.
func InitrdNetwork(runner exec.Runner, cmdline string) func(context.Context) string {
	return func(ctx context.Context) string {
		if raw, err := os.ReadFile(cmdline); err == nil {
			for _, arg := range strings.Fields(string(raw)) {
				key, value, _ := strings.Cut(arg, "=")
				if key == "rd.neednet" && value != "0" ||
					key == "ip" && value != "" && value != "off" && value != "none" {
					return "the kernel command line sets " + arg
				}
			}
		}
		res, err := runner.Run(ctx, exec.Command{
			Argv: []string{"lsinitrd", "-m"}, Timeout: 30 * time.Second, CaptureOutput: true,
		})
		if err != nil {
			return ""
		}
		for _, line := range strings.Split(res.Stdout, "\n") {
			if module := strings.TrimSpace(line); slices.Contains(initrdNetworkModules, module) {
				return "the initrd carries dracut's " + module + " module"
			}
		}
		return ""
	}
}
