// Package tasksched implements ports.Supervisor with Windows' Task Scheduler
// (RFC 0079 §5.8, decision 7).
//
// One task per systemd service, in a folder of the installation's own,
// \Morzer\<installation>\, run as SYSTEM at the highest run level: the boot
// task, which runs `apply --startup` at boot, and one task per schedule, its
// triggers translated from the systemd calendar as launchd's are. Tasks are
// written and changed through schtasks.exe, read from the task store's files,
// and their state read as numbers through Windows PowerShell, so nothing this
// adapter reads is translated text (p4#4).
package tasksched

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/adapters/supervisor/calendar"
	"github.com/morzecrew/morzer/internal/adapters/supervisor/systemd"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// Name is the provider name.
const Name = "Task Scheduler"

// folder is where every installation's folder is.
const folder = `\Morzer\`

// rollbackBudget bounds the undo of a failed InstallUnits, which runs whether
// or not the caller's context is still live.
const rollbackBudget = time.Minute

// The jobs' names in an installation's folder.
const (
	jobBoot    = "boot"
	jobBackup  = "backup"
	jobUpdate  = "update"
	jobFleet   = "fleet"
	jobSync    = "sync"
	jobDoctor  = "doctor"
	jobMetrics = "metrics"
	jobLogs    = "logs"
)

var allJobs = []string{jobBoot, jobBackup, jobUpdate, jobFleet, jobSync, jobDoctor, jobMetrics, jobLogs}

type Supervisor struct {
	runner exec.Runner

	// product and logDir are the installation's, whose tasks this supervisor
	// writes: each task's run writes its output to a log in logDir.
	product string
	logDir  string

	// stamp is where a scheduled run records that it reached the engine,
	// which the catch-up reads.
	stamp func(job string) string

	// store is the task store, %SystemRoot%\System32\Tasks, where Task
	// Scheduler keeps each task's definition as a file under its path.
	store string

	// schtasks and powershell by their paths in System32: PATH does not
	// choose what runs.
	schtasks, powershell string

	elevated func() bool

	// underRoot is a tree outside the machine's, under --root: its own user
	// may change it, so none of its jobs runs as SYSTEM (UnderRoot).
	underRoot bool

	// now, poll and startBudget are the catch-up's clock, as launchd's are.
	now         func() time.Time
	poll        time.Duration
	startBudget time.Duration
}

type Option func(*Supervisor)

// WithStore relocates the task store this adapter reads, which is what makes it
// testable away from Windows.
func WithStore(dir string) Option { return func(s *Supervisor) { s.store = dir } }

// WithElevated says how to tell whether the process may write tasks: only an
// elevated token or SYSTEM registers a task that runs as SYSTEM.
func WithElevated(elevated func() bool) Option { return func(s *Supervisor) { s.elevated = elevated } }

// UnderRoot says the installation's tree is not %ProgramData%\morzer but one
// under --root, which its own user may change (RFC 0079 row 62). Task
// Scheduler runs every task as SYSTEM and keeps one task set per product for
// the whole machine, so such a tree gets no task, and never reads, starts or
// replaces the machine installation's.
func UnderRoot() Option { return func(s *Supervisor) { s.underRoot = true } }

func withClock(now func() time.Time, poll, startBudget time.Duration) Option {
	return func(s *Supervisor) { s.now, s.poll, s.startBudget = now, poll, startBudget }
}

// New returns the supervisor for the installation at paths, given System32's
// directory.
func New(runner exec.Runner, paths domain.Paths, system32 string, opts ...Option) *Supervisor {
	s := &Supervisor{
		runner:      runner,
		product:     paths.Product,
		logDir:      paths.LogsDir(),
		stamp:       paths.StampFile,
		store:       filepath.Join(system32, "Tasks"),
		schtasks:    filepath.Join(system32, "schtasks.exe"),
		powershell:  filepath.Join(system32, "WindowsPowerShell", "v1.0", "powershell.exe"),
		elevated:    func() bool { return false },
		now:         time.Now,
		poll:        2 * time.Second,
		startBudget: time.Minute,
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

var (
	_ ports.Supervisor = (*Supervisor)(nil)
	_ ports.CatchUp    = (*Supervisor)(nil)
	_ ports.UnitReader = (*Supervisor)(nil)
)

// Available is true where schtasks runs and the token may register a task
// that runs as SYSTEM.
func (s *Supervisor) Available(context.Context) bool {
	if s.underRoot {
		return false
	}
	if _, err := os.Stat(s.schtasks); err != nil {
		return false
	}
	return s.elevated()
}

// TaskName is a job's task: \Morzer\<product>\<job>.
func TaskName(product, job string) string { return folder + product + `\` + job }

// TaskNames lists every task this supervisor may own for a product, whether or
// not this installation has it: the superset removal walks.
func TaskNames(product string) []string {
	out := make([]string, len(allJobs))
	for i, job := range allJobs {
		out[i] = TaskName(product, job)
	}
	return out
}

// ManagedUnitNames lists the tasks this supervisor owns for a product.
func (s *Supervisor) ManagedUnitNames(product string) []string { return TaskNames(product) }

// job is one task to render.
type job struct {
	name string
	args []string

	// boot is the boot task: run at boot.
	boot bool

	// calendar is when a scheduled job runs, and every is the period of one
	// that runs on an interval instead.
	calendar []calendar.Interval
	every    time.Duration
}

// Units renders the tasks for a product: those systemd.BuildUnits renders, one
// per service, each with its timer's schedule.
func (s *Supervisor) Units(p ports.UnitParams) ([]ports.Unit, error) {
	if len(p.BootSteps) > 0 {
		names := make([]string, len(p.BootSteps))
		for i, step := range p.BootSteps {
			names[i] = step.Name
		}
		return nil, domain.Preflight(nil, "Task Scheduler cannot run the boot steps %s", strings.Join(names, ", ")).
			WithHint("boot steps run under systemd on Linux alone (RFC 0075 §5.6)")
	}
	jobs, err := s.jobs(p)
	if err != nil {
		return nil, err
	}
	units := make([]ports.Unit, 0, len(jobs))
	for _, j := range jobs {
		var t triggers
		switch {
		case j.boot:
			t.Boot = &struct{}{}
		case j.every > 0:
			t.Time = everyTrigger(j.every)
		default:
			t.Calendar = calendarTriggers(j.calendar)
		}
		description := fmt.Sprintf("morzer: %s's %s", p.Product, strings.TrimPrefix(j.name, TaskName(p.Product, "")))
		units = append(units, ports.Unit{Name: j.name, Contents: newTask(description, t, j.args).render(), Enable: true})
	}
	return units, nil
}

// ponytail: launchd's job list again, with Task Scheduler's names; one list
// both build from once a third supervisor needs it.
func (s *Supervisor) jobs(p ports.UnitParams) ([]job, error) {
	schedule := func(field, expr, fallback string) ([]calendar.Interval, error) {
		if strings.TrimSpace(expr) == "" {
			expr = fallback
		}
		times, err := calendar.Parse(expr, Name)
		if err != nil {
			return nil, domain.Internal(refuseSchedule(expr, err), "the %s cannot be a Task Scheduler schedule", field)
		}
		return times, nil
	}
	// Each task's run writes its own output, its lines stamped, since Task
	// Scheduler keeps none (p4#2).
	command := func(job string, args ...string) []string {
		argv := append([]string{p.ManagerPath}, args...)
		argv = append(argv, "--plain", "--log-format", "json")
		if p.ConfigPath != "" {
			argv = append(argv, "--config", p.ConfigPath)
		}
		return append(argv, "--task-log", filepath.Join(s.logDir, job+".log"))
	}
	name := func(job string) string { return TaskName(p.Product, job) }

	jobs := []job{{name: name(jobBoot), args: command(jobBoot, "apply", "--startup"), boot: true}}
	if !p.SkipBackupTimer {
		times, err := schedule("backup schedule", p.BackupSchedule, systemd.DefaultBackupSchedule)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job{name: name(jobBackup),
			args: command(jobBackup, "backup", "--unattended", "--yes"), calendar: times})
	}
	if p.UpdateTimer {
		times, err := schedule("update schedule", p.UpdateSchedule, systemd.DefaultUpdateSchedule)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job{name: name(jobUpdate), args: command(jobUpdate, "update", "--unattended"), calendar: times})
	}
	switch {
	case p.FleetTimer && p.FleetInterval > 0:
		jobs = append(jobs, job{name: name(jobFleet), args: command(jobFleet, "fleet", "publish"), every: p.FleetInterval})
	case p.FleetTimer:
		times, err := schedule("fleet schedule", p.FleetSchedule, systemd.DefaultFleetSchedule)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job{name: name(jobFleet), args: command(jobFleet, "fleet", "publish"), calendar: times})
	}
	if p.SyncTimer {
		every := p.SyncInterval
		if every <= 0 {
			every = domain.DefaultSyncInterval
		}
		jobs = append(jobs, job{name: name(jobSync), args: command(jobSync, "sync", "now", "--unattended"), every: every})
	}
	if p.DoctorTimer {
		times, err := schedule("doctor schedule", p.DoctorSchedule, systemd.DefaultDoctorSchedule)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job{name: name(jobDoctor), args: command(jobDoctor, "doctor", "--unattended"), calendar: times})
	}
	if p.MetricsDir != "" {
		if err := domain.ValidateMetricsTextfile(p.MetricsDir); err != nil {
			return nil, domain.Internal(err, "the metrics directory cannot be written into a task")
		}
		jobs = append(jobs, job{name: name(jobMetrics),
			args: command(jobMetrics, "metrics", "--textfile", p.MetricsDir), calendar: []calendar.Interval{{}}})
	}
	if p.RotateLogs {
		jobs = append(jobs, job{name: name(jobLogs), args: command(jobLogs, "logs", "--rotate"), every: time.Hour})
	}
	return jobs, nil
}

// storePath is where the task store keeps a task's definition.
func (s *Supervisor) storePath(name string) string {
	return filepath.Join(append([]string{s.store}, strings.Split(strings.TrimPrefix(name, `\`), `\`)...)...)
}

// stored reads a task's definition from the store, and false when there is
// none: a definite absence, which schtasks' exit code is not (p4#4).
func (s *Supervisor) stored(name string) (task, []byte, bool, error) {
	data, err := os.ReadFile(s.storePath(name)) // a task this adapter names, in the task store
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return task{}, nil, false, nil
	case err != nil:
		return task{}, nil, false, domain.Internal(err, "cannot read task %s", name)
	}
	t, err := parseTask(data)
	if err != nil {
		return task{}, nil, false, domain.Internal(err, "cannot read task %s", name)
	}
	return t, data, true, nil
}

// InstalledUnit is a task's definition as the store holds it, rendered again
// from the fields this adapter writes, without its enablement, which is the
// operator's (ports.UnitReader).
func (s *Supervisor) InstalledUnit(name string) ([]byte, bool, error) {
	if err := validateName(name); err != nil {
		return nil, false, err
	}
	t, _, ok, err := s.stored(name)
	if err != nil || !ok {
		return nil, ok, err
	}
	t.Settings.Enabled = ""
	return t.render(), true, nil
}

// InstallUnits registers the tasks, each with the enablement it has, so a
// task an operator disabled stays off; only a task the call creates, or every
// one under EnableAll, is switched on (p4#5). A task already as rendered, and
// as enabled, is left alone. Registering the boot task does not run it.
func (s *Supervisor) InstallUnits(ctx context.Context, units []ports.Unit, scope ports.EnableScope) error {
	if s.underRoot {
		return domain.Preflight(nil, "a tree under --root gets no scheduled task: Task Scheduler runs every task as SYSTEM, "+
			"and only %%ProgramData%%\\morzer is protected for that")
	}
	if err := atomicfs.MkdirAll(s.logDir, 0o700); err != nil {
		return err
	}

	// Decided before anything is registered: only a definite absence is a
	// fresh task, so one that cannot be read is not enabled behind
	// somebody's back.
	fresh := make(map[string]bool, len(units))
	previous := make(map[string][]byte, len(units))
	enabled := make(map[string]bool, len(units))
	same := make(map[string]bool, len(units))
	for _, u := range units {
		if err := validateName(u.Name); err != nil {
			return err
		}
		t, data, ok, err := s.stored(u.Name)
		if err != nil {
			return err
		}
		if !ok {
			fresh[u.Name] = true
			continue
		}
		previous[u.Name], enabled[u.Name] = data, t.enabled()
		t.Settings.Enabled = ""
		same[u.Name] = bytes.Equal(t.render(), u.Contents)
	}

	// A failure undoes what this call did, as launchd's adapter does: a task
	// left behind is not fresh on the retry, so EnableNew would leave it off.
	// What it cannot put back is named, since such a task may run as this
	// call wrote it.
	var registered []string
	rollback := func(cause error) error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackBudget)
		defer cancel()
		var left []string
		for _, name := range registered {
			var err error
			if fresh[name] {
				// A registration that failed outright left nothing,
				// which schtasks will not delete.
				if err = s.schtask(ctx, "/Delete", "/TN", name, "/F"); err != nil {
					if _, _, ok, serr := s.stored(name); serr == nil && !ok {
						err = nil
					}
				}
			} else {
				err = s.register(ctx, name, previous[name])
			}
			if err != nil {
				left = append(left, name)
			}
		}
		if len(left) == 0 {
			return cause
		}
		return domain.Internal(cause, "%s could not be put back as they were", strings.Join(left, ", ")).
			WithHint("run `morzer doctor` as administrator to see how each differs, then run this again")
	}

	for _, u := range units {
		on := u.Enable && (scope == ports.EnableAll || fresh[u.Name])
		if !fresh[u.Name] {
			on = on || enabled[u.Name]
			if same[u.Name] && on == enabled[u.Name] {
				continue
			}
		}
		data, err := registration(u.Contents, on)
		if err != nil {
			return rollback(domain.Internal(err, "cannot render task %s", u.Name))
		}
		// Counted before it runs: a registration that reports a failure
		// may still have registered the task.
		registered = append(registered, u.Name)
		if err := s.register(ctx, u.Name, data); err != nil {
			return rollback(err)
		}
	}
	return nil
}

// register writes a task's XML to a file of its own and has schtasks register
// it, replacing the task of that name.
func (s *Supervisor) register(ctx context.Context, name string, data []byte) error {
	f, err := os.CreateTemp(s.logDir, ".task-*.xml")
	if err != nil {
		return domain.Internal(err, "cannot write task %s", name)
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return domain.Internal(err, "cannot write task %s", name)
	}
	return s.schtask(ctx, "/Create", "/TN", name, "/XML", f.Name(), "/F")
}

// schtask runs schtasks.exe.
func (s *Supervisor) schtask(ctx context.Context, args ...string) error {
	_, err := s.runner.Run(ctx, exec.Command{
		Argv:          append([]string{s.schtasks}, args...),
		Timeout:       30 * time.Second,
		CaptureOutput: true,
	})
	return err
}

// RemoveUnits ends and deletes each task, and the installation's folder once
// it holds none, and \Morzer\ once that holds nothing, which schtasks cannot do
// (p4#7). The logs stay, as a journal does.
func (s *Supervisor) RemoveUnits(ctx context.Context, names []string) error {
	folders := map[string]bool{}
	for _, name := range names {
		if err := validateName(name); err != nil {
			return err
		}
		folders[filepath.Dir(s.storePath(name))] = true
		if _, err := os.Stat(s.storePath(name)); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		// Ended first, so a run in progress does not outlive its task. /End
		// succeeds on a task that is not running, so a failure is kept
		// unless the task is seen not to run.
		if err := s.schtask(ctx, "/End", "/TN", name); err != nil {
			product, job := splitName(name)
			all, serr := s.states(ctx, product)
			if st, listed := all[job]; serr != nil || (listed && st.State == stateRunning) {
				return err
			}
		}
		if err := s.schtask(ctx, "/Delete", "/TN", name, "/F"); err != nil {
			if _, serr := os.Stat(s.storePath(name)); !errors.Is(serr, fs.ErrNotExist) {
				return err
			}
		}
	}
	for dir := range folders {
		if err := s.removeEmptyFolder(ctx, dir); err != nil {
			return err
		}
	}
	return s.removeEmptyFolder(ctx, filepath.Join(s.store, strings.Trim(folder, `\`)))
}

// removeEmptyFolder deletes a task folder the store holds empty, through the
// Schedule.Service COM object.
func (s *Supervisor) removeEmptyFolder(ctx context.Context, dir string) error {
	entries, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return domain.Internal(err, "cannot read task folder %s", dir)
	case len(entries) > 0:
		return nil
	}
	rel, err := filepath.Rel(s.store, dir)
	if err != nil {
		return domain.Internal(err, "cannot name task folder %s", dir)
	}
	parent, leaf := `\`+filepath.Dir(rel), filepath.Base(rel)
	if filepath.Dir(rel) == "." {
		parent = `\`
	}
	parent = strings.ReplaceAll(parent, "/", `\`)
	script := fmt.Sprintf("$s = New-Object -ComObject Schedule.Service; $s.Connect(); "+
		"$s.GetFolder('%s').DeleteFolder('%s', 0)", psQuote(parent), psQuote(leaf))
	if _, err := s.ps(ctx, script); err != nil {
		return domain.Internal(err, "cannot remove task folder %s%s", parent, leaf)
	}
	return nil
}

// psQuote escapes a value for a single-quoted PowerShell string.
func psQuote(v string) string { return strings.ReplaceAll(v, "'", "''") }

// ps runs a Windows PowerShell script and returns what it printed. The
// environment is filtered as the BitLocker check's is (spike S4).
func (s *Supervisor) ps(ctx context.Context, script string) (string, error) {
	res, err := s.runner.Run(ctx, exec.Command{
		Argv:          []string{s.powershell, "-NoProfile", "-NonInteractive", "-Command", script},
		Env:           exec.FilteredEnv(exec.PowerShellEnv, nil),
		Timeout:       time.Minute,
		CaptureOutput: true,
	})
	return res.Stdout, err
}

// InstalledUnits reports which of a product's tasks the store has.
func (s *Supervisor) InstalledUnits(_ context.Context, product string) ([]string, error) {
	if s.underRoot {
		return nil, nil
	}
	var out []string
	for _, name := range TaskNames(product) {
		switch _, err := os.Stat(s.storePath(name)); {
		case err == nil:
			out = append(out, name)
		case errors.Is(err, fs.ErrNotExist):
		default:
			return nil, domain.Internal(err, "cannot read task %s", name)
		}
	}
	return out, nil
}

// UnitsManagerPaths is every manager binary a product's tasks run, each once:
// none under --root, whose tree has no task of its own.
func (s *Supervisor) UnitsManagerPaths(_ context.Context, product string) ([]string, error) {
	if s.underRoot {
		return nil, nil
	}
	var out []string
	for _, name := range TaskNames(product) {
		t, _, ok, err := s.stored(name)
		if err != nil {
			return nil, err
		}
		if ok && t.Actions.Command != "" && !slices.Contains(out, t.Actions.Command) {
			out = append(out, t.Actions.Command)
		}
	}
	return out, nil
}

func (s *Supervisor) Enable(ctx context.Context, name string) error {
	if err := validateName(name); err != nil {
		return err
	}
	return s.schtask(ctx, "/Change", "/TN", name, "/ENABLE")
}

func (s *Supervisor) Disable(ctx context.Context, name string) error {
	if err := validateName(name); err != nil {
		return err
	}
	return s.schtask(ctx, "/Change", "/TN", name, "/DISABLE")
}

// Start runs a task now.
func (s *Supervisor) Start(ctx context.Context, name string) error {
	if err := validateName(name); err != nil {
		return err
	}
	return s.schtask(ctx, "/Run", "/TN", name)
}

// Stop ends a task's run in progress. The task stays, and runs at its next
// trigger.
func (s *Supervisor) Stop(ctx context.Context, name string) error {
	if err := validateName(name); err != nil {
		return err
	}
	return s.schtask(ctx, "/End", "/TN", name)
}

// The numbers Task Scheduler gives a task's state, and the results it
// records for a task that has not run or is running
// (SCHED_S_TASK_HAS_NOT_RUN, SCHED_S_TASK_RUNNING).
const (
	stateRunning     = 4
	resultNotRun     = 0x41303
	resultRunning    = 0x41301
	resultTerminated = 0x41306 // ended by /End, as `systemctl stop` ends a run
)

// taskState is one task's state as Task Scheduler reports it: the number of
// its state, its last result, and when it last ran, as text compared only for
// a change.
type taskState struct {
	Name    string
	State   int
	Result  int64
	LastRun string
}

// states reads the state of every task in a product's folder, in one run of
// Windows PowerShell, as numbers, never Task Scheduler's translated words
// (decision 25). It asks the Schedule.Service COM object, which answers in
// about a fifth of the time Get-ScheduledTask takes, with the same numbers.
func (s *Supervisor) states(ctx context.Context, product string) (map[string]taskState, error) {
	// A folder Task Scheduler does not have holds no task; any other error
	// is one, never an empty folder, since a state not read may be running
	// (decision 25).
	script := fmt.Sprintf("$s = New-Object -ComObject Schedule.Service; $s.Connect(); "+
		"try { $t = @($s.GetFolder('%s').GetTasks(1)) } "+
		"catch { if ($_.Exception.HResult -in 0x80070002, 0x80070003) { $t = @() } else { throw } }; "+
		"@($t | ForEach-Object { [pscustomobject]@{ Name = $_.Name; State = [int]$_.State; "+
		"Result = [int64]$_.LastTaskResult; LastRun = $_.LastRunTime.ToUniversalTime().ToString('o') } }) | "+
		"ConvertTo-Json -Compress", psQuote(folder+product))
	out, err := s.ps(ctx, script)
	if err != nil {
		return nil, domain.Internal(err, "cannot read the state of %s's tasks", product)
	}
	return parseStates(out)
}

// parseStates reads what states' script prints: nothing, one object, or a
// list of them.
func parseStates(out string) (map[string]taskState, error) {
	out = strings.TrimSpace(out)
	var list []taskState
	switch {
	case out == "":
	case strings.HasPrefix(out, "{"):
		var one taskState
		if err := json.Unmarshal([]byte(out), &one); err != nil {
			return nil, domain.Internal(err, "reading the tasks' state gave %q", out)
		}
		list = []taskState{one}
	default:
		if err := json.Unmarshal([]byte(out), &list); err != nil {
			return nil, domain.Internal(err, "reading the tasks' state gave %q", out)
		}
	}
	m := make(map[string]taskState, len(list))
	for _, st := range list {
		// COM gives a result as a signed 32-bit number; Task Scheduler
		// shows it unsigned, 0x80070002 and not -2147024894.
		if st.Result < 0 {
			st.Result += 1 << 32
		}
		m[st.Name] = st
	}
	return m, nil
}

// Status reports a task's state in systemd's words, which is what `doctor`
// reads: loaded means the store has it, failed means its last run exited
// non-zero. Under --root a task by the product's name is the machine's, never
// the tree's, so it reads as not there, as InstalledUnits has it.
func (s *Supervisor) Status(ctx context.Context, name string) (ports.UnitState, error) {
	if err := validateName(name); err != nil {
		return ports.UnitState{}, err
	}
	if s.underRoot {
		return ports.UnitState{Name: name}, nil
	}
	t, _, ok, err := s.stored(name)
	if err != nil {
		return ports.UnitState{}, err
	}
	if !ok {
		return ports.UnitState{Name: name}, nil
	}
	state := ports.UnitState{Name: name, Loaded: true, Enabled: t.enabled(), Active: "inactive", Sub: "waiting"}
	product, job := splitName(name)
	all, err := s.states(ctx, product)
	if err != nil {
		return ports.UnitState{}, err
	}
	st, found := all[job]
	switch {
	case !found:
		// In the store and not in Task Scheduler's own list: registered
		// by something other than schtasks, and run at no time.
		state.Sub = "unloaded"
	case st.State == stateRunning:
		state.Active, state.Sub = "active", "running"
	// A run the machine went down under keeps "running" as its result, and
	// one stopped is "terminated": neither is a failure the run reported.
	case st.Result != 0 && st.Result != resultNotRun && st.Result != resultRunning && st.Result != resultTerminated:
		state.ExitCode = int(st.Result)
		state.Active, state.Sub = "failed", "exited"
	}
	return state, nil
}

// splitName is a task's product and job.
func splitName(name string) (product, job string) {
	product, job, _ = strings.Cut(strings.TrimPrefix(name, folder), `\`)
	return product, job
}

// SchedulePeriod has nothing to answer: Task Scheduler runs each schedule at
// the time it names, with no spread, as launchd does (p4#9).
func (s *Supervisor) SchedulePeriod(context.Context, string) (time.Duration, error) { return 0, nil }

// ValidateSchedule accepts what Task Scheduler runs at exactly the times
// systemd would, and refuses the rest naming the forms it takes.
func (s *Supervisor) ValidateSchedule(_ context.Context, expr string) error {
	if strings.TrimSpace(expr) == "" {
		return nil
	}
	if _, err := calendar.Parse(expr, Name); err != nil {
		return refuseSchedule(expr, err)
	}
	return nil
}

// refuseSchedule is the error `config set` reports for a schedule Task
// Scheduler cannot run as written.
func refuseSchedule(expr string, why error) error {
	return domain.ValidationError(nil, "Task Scheduler cannot run the schedule %q as written: %s", expr, why).
		WithHint("Windows runs a schedule at fixed times: `*-*-* 02:30` daily, `Sun *-*-* 04:00` " +
			"weekly, `*-*-01 03:00` monthly, or `*:15` each hour; not a repetition, " +
			"a range of times, seconds or a time zone")
}

// validateName keeps a task's name to \Morzer\<product>\<job>: it reaches the
// task store's path and schtasks' argv.
func validateName(name string) error {
	product, job := splitName(name)
	if !strings.HasPrefix(name, folder) || product == "" || !slices.Contains(allJobs, job) ||
		strings.ContainsAny(product, `\/:*?"<>| `) || strings.Contains(product, "..") {
		return domain.Internal(nil, "invalid task name %q", name)
	}
	return nil
}
