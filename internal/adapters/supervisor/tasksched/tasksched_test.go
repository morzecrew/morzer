package tasksched_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/supervisor/tasksched"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// Task Scheduler is a service CI runs only on its Windows lane: these tests pin
// what this adapter decides -- what it registers, which schtasks commands it
// issues, and what it makes of the answers -- against a scheduler that keeps
// its tasks in a store directory as Task Scheduler does
// (tasksched_windows_test.go runs the real one).

var update = flag.Bool("update", false, "rewrite the golden files")

// metricsDir is absolute wherever the tests run, as the metrics check needs.
var metricsDir = filepath.Join(os.TempDir(), "node_exporter")

// scheduler is Task Scheduler as far as this adapter sees it: schtasks
// registers, changes and deletes the files of a store, and PowerShell reads
// each task's state and deletes empty folders.
type scheduler struct {
	mu     sync.Mutex
	store  string
	calls  []string
	states map[string]stateOf // by task name
	fail   map[string]error   // by a substring of the command line
	after  map[string]error   // as fail, once the command has done its work
	onRun  func(name string)  // what a run does, which a catch-up waits on
}

type stateOf struct {
	State   int
	Result  int64
	LastRun string
}

func (f *scheduler) Run(ctx context.Context, cmd exec.Command) (exec.Result, error) {
	f.mu.Lock()
	line := strings.Join(cmd.Argv, " ")
	f.calls = append(f.calls, line)
	for match, err := range f.fail {
		if strings.Contains(line, match) {
			f.mu.Unlock()
			return exec.Result{}, err
		}
	}
	f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return exec.Result{}, err
	}
	argv := cmd.Argv[1:]
	var (
		res exec.Result
		err error
	)
	switch filepath.Base(cmd.Argv[0]) {
	case "schtasks.exe":
		err = f.schtasks(argv)
	case "powershell.exe":
		res, err = f.powershell(argv[len(argv)-1])
	default:
		return exec.Result{}, fmt.Errorf("unexpected %s", line)
	}
	for match, aerr := range f.after {
		if err == nil && strings.Contains(line, match) {
			err = aerr
		}
	}
	return res, err
}

func (f *scheduler) Look(name string) (string, error) { return name, nil }

func (f *scheduler) path(name string) string {
	return filepath.Join(append([]string{f.store}, strings.Split(strings.TrimPrefix(name, `\`), `\`)...)...)
}

func (f *scheduler) schtasks(argv []string) error {
	name := argv[2]
	switch argv[0] {
	case "/Create":
		data, err := os.ReadFile(argv[4])
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(f.path(name)), 0o755); err != nil {
			return err
		}
		return os.WriteFile(f.path(name), data, 0o644)
	case "/Delete":
		return os.Remove(f.path(name))
	case "/Change":
		data, err := os.ReadFile(f.path(name))
		if err != nil {
			return err
		}
		text := utf16Text(data)
		from, to := "<Enabled>false</Enabled>", "<Enabled>true</Enabled>"
		if argv[3] == "/DISABLE" {
			from, to = to, from
		}
		return os.WriteFile(f.path(name), utf16Bytes(strings.Replace(text, from, to, 1)), 0o644)
	case "/Run":
		if f.onRun != nil {
			f.onRun(name)
		}
	}
	return nil
}

var (
	taskPath     = regexp.MustCompile(`GetFolder\('([^']*)'\)\.GetTasks`)
	deleteFolder = regexp.MustCompile(`GetFolder\('([^']*)'\)\.DeleteFolder\('([^']*)'`)
)

func (f *scheduler) powershell(script string) (exec.Result, error) {
	if m := deleteFolder.FindStringSubmatch(script); m != nil {
		return exec.Result{}, os.Remove(f.path(strings.TrimSuffix(m[1], `\`) + `\` + m[2]))
	}
	m := taskPath.FindStringSubmatch(script)
	if m == nil {
		return exec.Result{}, fmt.Errorf("unexpected script %s", script)
	}
	m[1] += `\`
	entries, _ := os.ReadDir(f.path(m[1]))
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, e := range entries {
		st := f.states[m[1]+e.Name()]
		if st.LastRun == "" {
			st.LastRun = "1999-11-30T00:00:00.0000000Z"
		}
		if st.Result == 0 && st.State == 0 {
			st.State, st.Result = 3, 0x41303
		}
		out = append(out, map[string]any{"Name": e.Name(), "State": st.State, "Result": st.Result, "LastRun": st.LastRun})
	}
	if len(out) == 1 {
		data, err := json.Marshal(out[0])
		return exec.Result{Stdout: string(data)}, err
	}
	if len(out) == 0 {
		return exec.Result{}, nil
	}
	data, err := json.Marshal(out)
	return exec.Result{Stdout: string(data)}, err
}

func (f *scheduler) set(name string, st stateOf) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.states[name] = st
}

func (f *scheduler) ran(match string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if strings.Contains(c, match) {
			return true
		}
	}
	return false
}

func (f *scheduler) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

func utf16Text(data []byte) string {
	units := make([]uint16, 0, len(data)/2)
	for i := 2; i+1 < len(data); i += 2 {
		units = append(units, binary.LittleEndian.Uint16(data[i:]))
	}
	return string(utf16.Decode(units))
}

func utf16Bytes(text string) []byte {
	out := []byte{0xff, 0xfe}
	for _, u := range utf16.Encode([]rune(text)) {
		out = binary.LittleEndian.AppendUint16(out, u)
	}
	return out
}

type fixture struct {
	root  string
	paths domain.Paths
	sched *scheduler
	s     *tasksched.Supervisor
	now   time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{
		root:  root,
		paths: domain.PathsUnder(root, "demo"),
		sched: &scheduler{store: filepath.Join(root, "System32", "Tasks"), states: map[string]stateOf{}, fail: map[string]error{}, after: map[string]error{}},
		now:   time.Date(2026, time.December, 17, 12, 0, 0, 0, time.UTC),
	}
	f.s = tasksched.New(f.sched, f.paths, filepath.Join(root, "System32"),
		tasksched.WithElevated(func() bool { return true }),
		tasksched.WithClock(func() time.Time { return f.now }, time.Millisecond, 50*time.Millisecond))
	return f
}

// every is a unit set with every job, as an installation that sets everything
// has.
func every() ports.UnitParams {
	return ports.UnitParams{
		Product: "demo", ManagerPath: `C:\Program Files\morzer\morzer.exe`,
		ConfigPath:  `C:\ProgramData\morzer\etc\demo\installation.yaml`,
		UpdateTimer: true, FleetTimer: true, SyncTimer: true, SyncInterval: 10 * time.Minute,
		DoctorTimer: true, MetricsDir: metricsDir, RotateLogs: true,
		UpdateSchedule: "Sat,Sun *-*-* 04:00:00",
	}
}

func units(t *testing.T, f *fixture, p ports.UnitParams) []ports.Unit {
	t.Helper()
	out, err := f.s.Units(p)
	require.NoError(t, err)
	return out
}

func byName(us []ports.Unit, job string) ports.Unit {
	for _, u := range us {
		if u.Name == tasksched.TaskName("demo", job) {
			return u
		}
	}
	return ports.Unit{}
}

// Each task is pinned as a whole, so a setting dropped from one turns this red:
// SYSTEM, no time limit, and the boot trigger above all (RFC 0079 §5.8).
func TestEachTaskRendersAsItsGoldenFile(t *testing.T) {
	f := newFixture(t)
	logs := filepath.Join(f.paths.VarDir, "logs")
	for _, u := range units(t, f, every()) {
		job := strings.TrimPrefix(u.Name, `\Morzer\demo\`)
		// The log is the fixture's own.
		got := strings.ReplaceAll(string(u.Contents), filepath.Join(logs, job+".log"),
			`C:\ProgramData\morzer\var\lib\demo\logs\`+job+".log")
		got = strings.ReplaceAll(got, metricsDir, `C:\ProgramData\node_exporter`)
		golden := filepath.Join("testdata", job+".xml")
		if *update {
			require.NoError(t, os.MkdirAll("testdata", 0o755))
			require.NoError(t, os.WriteFile(golden, []byte(got), 0o644))
		}
		want, err := os.ReadFile(golden)
		require.NoError(t, err, "run with -update to write %s", golden)
		// A Windows checkout may give the golden files CRLF line ends.
		assert.Equal(t, strings.ReplaceAll(string(want), "\r\n", "\n"), got, job)
	}
}

// What the boot task and every other task share: each runs as SYSTEM, writes
// its output to its own log, and starts no missed run by itself, which the
// catch-up does instead (decision 7, p4#2).
func TestEveryTaskRunsAsSystemAndLogsItsOutput(t *testing.T) {
	f := newFixture(t)
	us := units(t, f, every())
	require.Len(t, us, 8)
	for _, u := range us {
		text := string(u.Contents)
		job := strings.TrimPrefix(u.Name, `\Morzer\demo\`)
		assert.Contains(t, text, "<UserId>S-1-5-18</UserId>", job)
		assert.Contains(t, text, "<RunLevel>HighestAvailable</RunLevel>", job)
		assert.Contains(t, text, "<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>", job)
		assert.NotContains(t, text, "StartWhenAvailable", job)
		assert.NotContains(t, text, "RestartOnFailure", job, "apply --startup tries again itself (p4#3)")
		assert.Contains(t, text, "--task-log "+filepath.Join(f.paths.VarDir, "logs", job+".log"), job)
		assert.True(t, u.Enable, job)
	}
	assert.Contains(t, string(byName(us, "boot").Contents), "<BootTrigger></BootTrigger>")
	assert.Contains(t, string(byName(us, "boot").Contents), "apply --startup")
}

// A boot step has nowhere to run on Windows, as on a Mac.
func TestBootStepsAreRefused(t *testing.T) {
	f := newFixture(t)
	p := every()
	p.BootSteps = []ports.BootStep{{Name: "net"}}
	_, err := f.s.Units(p)
	require.ErrorIs(t, err, domain.ErrPreflight)
	assert.Contains(t, err.Error(), "net")
}

// A fresh task is registered on, and the task store then holds what Units
// rendered, read back as doctor reads it.
func TestInstallRegistersEachTaskAndReadsItBack(t *testing.T) {
	f := newFixture(t)
	us := units(t, f, every())
	require.NoError(t, f.s.InstallUnits(context.Background(), us, ports.EnableNew))

	installed, err := f.s.InstalledUnits(context.Background(), "demo")
	require.NoError(t, err)
	assert.Len(t, installed, len(us))
	for _, u := range us {
		data, ok, err := f.s.InstalledUnit(u.Name)
		require.NoError(t, err)
		require.True(t, ok, u.Name)
		assert.Equal(t, string(u.Contents), string(data), u.Name)
		st, err := f.s.Status(context.Background(), u.Name)
		require.NoError(t, err)
		assert.True(t, st.Enabled, u.Name)
		assert.True(t, st.Loaded, u.Name)
	}
	paths, err := f.s.UnitsManagerPaths(context.Background(), "demo")
	require.NoError(t, err)
	assert.Equal(t, []string{`C:\Program Files\morzer\morzer.exe`}, paths)
}

// Registering again leaves a task an operator disabled off, unless the call
// enables every task, and leaves a task as rendered alone (RFC 0030, p4#5).
func TestInstallKeepsWhatTheOperatorDisabled(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	p := every()
	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew))
	backup := tasksched.TaskName("demo", "backup")
	require.NoError(t, f.s.Disable(ctx, backup))

	f.sched.reset()
	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew))
	assert.False(t, f.sched.ran("/Create"), "nothing changed, so nothing is registered")

	p.BackupSchedule = "*-*-* 05:00"
	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew))
	assert.True(t, f.sched.ran(`/Create /TN \Morzer\demo\backup`))
	st, err := f.s.Status(ctx, backup)
	require.NoError(t, err)
	assert.False(t, st.Enabled, "a new schedule keeps the operator's disable")
	data, _, err := f.s.InstalledUnit(backup)
	require.NoError(t, err)
	assert.Contains(t, string(data), "2000-01-01T05:00:00")

	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableAll))
	st, err = f.s.Status(ctx, backup)
	require.NoError(t, err)
	assert.True(t, st.Enabled, "init --repair enables every task")
}

// A failed registration undoes the call: a task it created goes, and one it
// replaced is put back as it was.
func TestAFailedInstallPutsBackWhatItChanged(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	p := every()
	p.UpdateTimer, p.FleetTimer, p.SyncTimer, p.DoctorTimer, p.MetricsDir, p.RotateLogs = false, false, false, false, "", false
	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew))
	backup := tasksched.TaskName("demo", "backup")
	before, _, err := f.s.InstalledUnit(backup)
	require.NoError(t, err)

	// Doctor is registered, then metrics is refused.
	p.BackupSchedule, p.DoctorTimer, p.MetricsDir = "*-*-* 05:00", true, metricsDir
	f.sched.fail[`/Create /TN \Morzer\demo\metrics`] = errors.New("refused")
	err = f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew)
	require.Error(t, err)

	after, ok, err := f.s.InstalledUnit(backup)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, string(before), string(after), "the backup task is back as it was")
	require.True(t, f.sched.ran(`/Create /TN \Morzer\demo\doctor`), "doctor was not registered first")
	_, ok, err = f.s.InstalledUnit(tasksched.TaskName("demo", "doctor"))
	require.NoError(t, err)
	assert.False(t, ok, "the task the call created stayed")
}

// Removing every task leaves no task and no folder behind, \Morzer\ included
// once no installation is left in it (p4#7). app and app-backup, the names one
// is a prefix of, keep their tasks apart (§6).
func TestRemoveLeavesNoTaskOrFolder(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	for _, product := range []string{"app", "app-backup"} {
		p := every()
		p.Product = product
		us, err := f.s.Units(p)
		require.NoError(t, err)
		require.NoError(t, f.s.InstallUnits(ctx, us, ports.EnableNew))
	}

	require.NoError(t, f.s.RemoveUnits(ctx, f.s.ManagedUnitNames("app")))
	assert.NoDirExists(t, filepath.Join(f.sched.store, "Morzer", "app"))
	installed, err := f.s.InstalledUnits(ctx, "app-backup")
	require.NoError(t, err)
	assert.Len(t, installed, 8, "removing app took app-backup's tasks")

	require.NoError(t, f.s.RemoveUnits(ctx, f.s.ManagedUnitNames("app-backup")))
	assert.NoDirExists(t, filepath.Join(f.sched.store, "Morzer"))

	// Nothing left to remove is not an error.
	require.NoError(t, f.s.RemoveUnits(ctx, f.s.ManagedUnitNames("app")))
}

// A state that cannot be read may be running, so nothing is started while it
// lasts, and the catch-up says why (decision 25).
func TestCatchUpStartsNothingWhileAStateCannotBeRead(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	p := every()
	p.UpdateTimer, p.FleetTimer, p.SyncTimer, p.DoctorTimer, p.MetricsDir, p.RotateLogs = false, false, false, false, "", false
	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew))
	f.now = time.Date(2026, time.December, 17, 12, 0, 0, 0, time.Local)
	f.stampAt(t, domain.StampBackup, f.now.Add(-30*time.Hour))
	f.sched.fail["GetTasks"] = errors.New("Access is denied.")

	_, err := f.s.CatchUp(ctx, p)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot read the state of demo's tasks")
	assert.False(t, f.sched.ran("/Run"))
}

// Status reads Task Scheduler's numbers, in systemd's words.
func TestStatusReadsTheStateAsNumbers(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, every()), ports.EnableNew))
	backup := tasksched.TaskName("demo", "backup")
	for name, tc := range map[string]struct {
		state       stateOf
		active, sub string
		exitCode    int
	}{
		"never ran": {stateOf{State: 3, Result: 0x41303}, "inactive", "waiting", 0},
		"ran fine":  {stateOf{State: 3, Result: 0}, "inactive", "waiting", 0},
		"running":   {stateOf{State: 4, Result: 0x41301}, "active", "running", 0},
		"failed":    {stateOf{State: 3, Result: 4}, "failed", "exited", 4},
		"not found": {stateOf{State: 3, Result: -2147024894}, "failed", "exited", 0x80070002},
		"cut short": {stateOf{State: 3, Result: 0x41301}, "inactive", "waiting", 0},
		"stopped":   {stateOf{State: 3, Result: 0x41306}, "inactive", "waiting", 0},
	} {
		t.Run(name, func(t *testing.T) {
			f.sched.set(backup, tc.state)
			st, err := f.s.Status(ctx, backup)
			require.NoError(t, err)
			assert.Equal(t, tc.active, st.Active)
			assert.Equal(t, tc.sub, st.Sub)
			assert.Equal(t, tc.exitCode, st.ExitCode)
		})
	}

	st, err := f.s.Status(ctx, tasksched.TaskName("demo", "metrics"))
	require.NoError(t, err)
	assert.True(t, st.Loaded)
	require.NoError(t, f.s.RemoveUnits(ctx, []string{backup}))
	st, err = f.s.Status(ctx, backup)
	require.NoError(t, err)
	assert.False(t, st.Loaded)
}

// A schedule Task Scheduler cannot run as written is refused naming it.
func TestAScheduleTaskSchedulerCannotRunIsRefused(t *testing.T) {
	f := newFixture(t)
	err := f.s.ValidateSchedule(context.Background(), "Mon *-*-01 04:00")
	require.ErrorIs(t, err, domain.ErrValidation)
	assert.Contains(t, err.Error(), "Task Scheduler cannot run the schedule")
	require.NoError(t, f.s.ValidateSchedule(context.Background(), "Sun *-*-* 04:00"))
	require.NoError(t, f.s.ValidateSchedule(context.Background(), ""))
	period, err := f.s.SchedulePeriod(context.Background(), "daily")
	require.NoError(t, err)
	assert.Zero(t, period, "no spread, as on a Mac (p4#9)")
}

// A name that is not \Morzer\<product>\<job> reaches neither the store's path
// nor schtasks.
func TestANameOutsideTheFolderIsRefused(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct{ name, task string }{
		{"another folder", `\Other\demo\boot`},
		{"a job morzer has not", `\Morzer\demo\shell`},
		{"a parent", `\Morzer\..\boot`},
		{"a space", `\Morzer\a b\boot`},
		{"no installation", `\Morzer\\boot`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.s.Status(context.Background(), tc.task)
			assert.Error(t, err)
		})
	}
}

// Available needs schtasks and a token that may register SYSTEM's tasks.
func TestAvailableNeedsSchtasksAndElevation(t *testing.T) {
	f := newFixture(t)
	assert.False(t, f.s.Available(context.Background()), "no schtasks.exe")
	require.NoError(t, os.MkdirAll(filepath.Join(f.root, "System32"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "System32", "schtasks.exe"), nil, 0o644))
	assert.True(t, f.s.Available(context.Background()))
	low := tasksched.New(f.sched, f.paths, filepath.Join(f.root, "System32"))
	assert.False(t, low.Available(context.Background()), "not elevated")
}

// A tree under --root gets no task, and never reads, starts or replaces the
// machine installation's: Task Scheduler runs every task as SYSTEM and keeps
// one set per product, and only the machine's tree is protected for that.
func TestATreeUnderRootHasNoTasks(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	system := filepath.Join(f.root, "System32")
	require.NoError(t, os.MkdirAll(system, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(system, "schtasks.exe"), nil, 0o644))
	p := every()
	p.FleetTimer, p.SyncTimer, p.MetricsDir, p.RotateLogs = false, false, "", false
	us := units(t, f, p)
	require.NoError(t, f.s.InstallUnits(ctx, us, ports.EnableNew))
	f.stampAt(t, domain.StampBackup, f.now.Add(-30*24*time.Hour))
	before := len(f.sched.calls)

	// The real clock, so a catch-up that ran would end at its budget.
	r := tasksched.New(f.sched, f.paths, system, tasksched.WithElevated(func() bool { return true }),
		tasksched.UnderRoot(), tasksched.WithClock(time.Now, time.Millisecond, 50*time.Millisecond))
	assert.False(t, r.Available(ctx))
	installed, err := r.InstalledUnits(ctx, "demo")
	require.NoError(t, err)
	assert.Empty(t, installed, "the machine installation's tasks read as this tree's")
	bins, err := r.UnitsManagerPaths(ctx, "demo")
	require.NoError(t, err)
	assert.Empty(t, bins, "the machine installation's tasks' binaries read as this tree's")
	for _, u := range us {
		state, err := r.Status(ctx, u.Name)
		require.NoError(t, err)
		assert.Equal(t, ports.UnitState{Name: u.Name}, state, "the machine installation's %s reads as this tree's", u.Name)
	}
	ran, err := r.CatchUp(ctx, p)
	require.NoError(t, err)
	assert.Empty(t, ran)
	err = r.InstallUnits(ctx, us, ports.EnableAll)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `a tree under --root gets no scheduled task: Task Scheduler runs every task as SYSTEM, `+
		`and only %ProgramData%\morzer is protected for that`)
	assert.Equal(t, before, len(f.sched.calls), "the machine installation's tasks were touched: %v", f.sched.calls[before:])
}

// stampAt writes a scheduled run's stamp, at a time.
func (f *fixture) stampAt(t *testing.T, job string, at time.Time) {
	t.Helper()
	path := f.paths.StampFile(job)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	require.NoError(t, os.Chtimes(path, at, at))
}

// A schedule that passed while the machine was off runs once at the start at
// boot, its run reaching the engine; one an operator disabled does not, and
// one whose stamp is newer than its schedule is not due (decisions 7 and 28).
func TestCatchUpRunsWhatWasMissedOnce(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	p := every()
	p.FleetTimer, p.SyncTimer, p.MetricsDir, p.RotateLogs = false, false, "", false
	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew))

	// Backup was due at 02:30 today and last ran yesterday; update was due at
	// 04:00 on Saturday, and is disabled; doctor ran at 06:00 today.
	f.now = time.Date(2026, time.December, 17, 12, 0, 0, 0, time.Local)
	f.stampAt(t, domain.StampBackup, f.now.Add(-30*time.Hour))
	f.stampAt(t, domain.StampUpdate, f.now.Add(-30*24*time.Hour))
	f.stampAt(t, domain.StampDoctor, f.now.Add(-5*time.Hour))
	require.NoError(t, f.s.Disable(ctx, tasksched.TaskName("demo", "update")))

	runs := 0
	f.sched.onRun = func(name string) {
		runs++
		f.sched.set(name, stateOf{State: 3, Result: 0, LastRun: fmt.Sprintf("2026-12-17T12:00:0%dZ", runs)})
		f.stampAt(t, domain.StampBackup, f.now)
	}
	ran, err := f.s.CatchUp(ctx, p)
	require.NoError(t, err)
	assert.Equal(t, []string{tasksched.TaskName("demo", "backup")}, ran)
	assert.Equal(t, 1, runs)
}

// A caught-up run that did not reach the engine left its stamp, so the job is
// still due, which the catch-up reports.
func TestCatchUpReportsARunThatLeftItsStamp(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	p := every()
	p.UpdateTimer, p.FleetTimer, p.SyncTimer, p.DoctorTimer, p.MetricsDir, p.RotateLogs = false, false, false, false, "", false
	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew))
	f.now = time.Date(2026, time.December, 17, 12, 0, 0, 0, time.Local)
	f.stampAt(t, domain.StampBackup, f.now.Add(-30*time.Hour))
	f.sched.onRun = func(name string) {
		f.sched.set(name, stateOf{State: 3, Result: 7, LastRun: "2026-12-17T12:00:01Z"})
	}
	ran, err := f.s.CatchUp(ctx, p)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "still due")
	assert.Empty(t, ran)
}

// While a job a catch-up may start is running, nothing is started; the boot
// task running is not waited on, since it is the one catching up (decision 28).
func TestCatchUpWaitsForARunningJobButNotTheBootTask(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	f := newFixture(t)
	p := every()
	p.UpdateTimer, p.FleetTimer, p.SyncTimer, p.MetricsDir, p.RotateLogs = false, false, false, "", false
	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew))
	f.now = time.Date(2026, time.December, 17, 12, 0, 0, 0, time.Local)
	f.stampAt(t, domain.StampBackup, f.now.Add(-30*time.Hour))
	f.stampAt(t, domain.StampDoctor, f.now.Add(-time.Hour))
	f.sched.set(tasksched.TaskName("demo", "boot"), stateOf{State: 4, Result: 0x41301})
	f.sched.set(tasksched.TaskName("demo", "doctor"), stateOf{State: 4, Result: 0x41301})

	_, err := f.s.CatchUp(ctx, p)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.False(t, f.sched.ran("/Run"), "backup started while doctor ran")

	f.sched.set(tasksched.TaskName("demo", "doctor"), stateOf{State: 3, Result: 0})
	f.sched.onRun = func(name string) {
		f.sched.set(name, stateOf{State: 3, Result: 0, LastRun: "2026-12-17T12:00:01Z"})
		f.stampAt(t, domain.StampBackup, f.now)
	}
	ran, err := f.s.CatchUp(context.Background(), p)
	require.NoError(t, err)
	assert.Equal(t, []string{tasksched.TaskName("demo", "backup")}, ran,
		"the boot task running does not hold the catch-up up")
}

// A job that has never run is due only from when its task was registered: a
// schedule that passed before then was not missed (decision 28).
func TestCatchUpCountsFromRegistrationBeforeTheFirstRun(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	p := every()
	p.UpdateTimer, p.FleetTimer, p.SyncTimer, p.DoctorTimer, p.MetricsDir, p.RotateLogs = false, false, false, false, "", false
	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew))
	f.now = time.Date(2026, time.December, 17, 12, 0, 0, 0, time.Local)
	backup := filepath.Join(f.sched.store, "Morzer", "demo", "backup")
	registered := f.now.Add(-time.Hour) // after 02:30's run
	require.NoError(t, os.Chtimes(backup, registered, registered))

	ran, err := f.s.CatchUp(ctx, p)
	require.NoError(t, err)
	assert.Empty(t, ran)
	assert.False(t, f.sched.ran("/Run"))

	registered = f.now.Add(-12 * time.Hour) // before it
	require.NoError(t, os.Chtimes(backup, registered, registered))
	f.sched.onRun = func(name string) {
		f.sched.set(name, stateOf{State: 3, Result: 0, LastRun: "2026-12-17T12:00:01Z"})
		f.stampAt(t, domain.StampBackup, f.now)
	}
	ran, err = f.s.CatchUp(ctx, p)
	require.NoError(t, err)
	assert.Len(t, ran, 1)
}

// quoteArgs is what the C runtime splits back into the same arguments.
func TestArgumentsAreQuotedAsWindowsSplitsThem(t *testing.T) {
	f := newFixture(t)
	p := every()
	p.ConfigPath = `C:\Program Data\my "demo"\installation.yaml`
	us := units(t, f, p)
	assert.Contains(t, string(byName(us, "boot").Contents),
		`--config &#34;C:\Program Data\my \&#34;demo\&#34;\installation.yaml&#34;`)
}

// A metrics directory goes into the task's arguments: one Task Scheduler would
// expand, or split, is refused, and Windows' backslashes are not (p4#11).
func TestAMetricsDirectoryTheArgumentsCannotCarryIsRefused(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct{ name, dir string }{
		{"a variable", filepath.Join(metricsDir, "%TEMP%")},
		{"a space", filepath.Join(metricsDir, "a b")},
		{"a quote", filepath.Join(metricsDir, `a"b`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := every()
			p.MetricsDir = tc.dir
			_, err := f.s.Units(p)
			assert.Error(t, err)
		})
	}
}

// A registration that reports a failure may still have registered its task,
// so the failed call removes it too.
func TestAFailedInstallRemovesATaskItsFailureRegistered(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	p := every()
	p.UpdateTimer, p.FleetTimer, p.SyncTimer, p.DoctorTimer, p.MetricsDir, p.RotateLogs = false, false, false, false, "", false
	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew))

	p.DoctorTimer = true
	f.sched.after[`/Create /TN \Morzer\demo\doctor`] = errors.New("timed out")
	require.Error(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew))
	_, ok, err := f.s.InstalledUnit(tasksched.TaskName("demo", "doctor"))
	require.NoError(t, err)
	assert.False(t, ok, "the task the failed call registered stayed")
}

// A task a failed call cannot put back is named, since it may run as the call
// wrote it.
func TestAFailedInstallNamesWhatItCouldNotPutBack(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	p := every()
	p.UpdateTimer, p.FleetTimer, p.SyncTimer, p.DoctorTimer, p.MetricsDir, p.RotateLogs = false, false, false, false, "", false
	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew))

	p.DoctorTimer, p.MetricsDir = true, metricsDir
	f.sched.fail[`/Create /TN \Morzer\demo\metrics`] = errors.New("refused")
	f.sched.fail[`/Delete /TN \Morzer\demo\doctor`] = errors.New("Access is denied.")
	err := f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `\Morzer\demo\doctor could not be put back as they were: `)
	assert.Contains(t, err.Error(), "refused")
	assert.Equal(t, "run `morzer doctor` as administrator to see how each differs, then run this again", domain.AsError(err).Hint)

	delete(f.sched.fail, `/Delete /TN \Morzer\demo\doctor`)
	err = f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "could not be put back")
}

// A run that cannot be ended keeps its task: deleting it would leave the run
// going with no task. A failed /End on a task that is not running does not.
func TestRemoveKeepsATaskWhoseRunCannotBeEnded(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	p := every()
	p.UpdateTimer, p.FleetTimer, p.SyncTimer, p.DoctorTimer, p.MetricsDir, p.RotateLogs = false, false, false, false, "", false
	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew))
	backup := tasksched.TaskName("demo", "backup")
	f.sched.fail[`/End /TN \Morzer\demo\backup`] = errors.New("Access is denied.")

	f.sched.set(backup, stateOf{State: 4, Result: 0x41301})
	require.Error(t, f.s.RemoveUnits(ctx, []string{backup}))
	assert.False(t, f.sched.ran(`/Delete /TN \Morzer\demo\backup`))

	f.sched.set(backup, stateOf{State: 3})
	require.NoError(t, f.s.RemoveUnits(ctx, []string{backup}))
	_, ok, err := f.s.InstalledUnit(backup)
	require.NoError(t, err)
	assert.False(t, ok)
}

// An interval task fires at whole repetitions from its trigger's start, so one
// stamped a moment after a firing is due at the next firing, not a moment
// after it.
func TestCatchUpCountsAnIntervalFromItsTriggersStart(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	p := every()
	p.UpdateTimer, p.SyncTimer, p.DoctorTimer, p.MetricsDir, p.RotateLogs = false, false, false, "", false
	p.BackupSchedule, p.FleetInterval = "", time.Hour
	require.NoError(t, f.s.InstallUnits(ctx, units(t, f, p), ports.EnableNew))

	f.now = time.Date(2026, time.December, 17, 11, 0, 2, 0, time.Local)
	f.stampAt(t, domain.StampFleet, time.Date(2026, time.December, 17, 10, 0, 5, 0, time.Local))
	f.sched.onRun = func(name string) {
		f.sched.set(name, stateOf{State: 3, LastRun: "2026-12-17T11:00:03Z"})
		f.stampAt(t, domain.StampFleet, f.now)
	}
	ran, err := f.s.CatchUp(ctx, p)
	require.NoError(t, err)
	assert.Equal(t, []string{tasksched.TaskName("demo", "fleet")}, ran)

	// Stamped since the 11:00 firing: nothing is due.
	ran, err = f.s.CatchUp(ctx, p)
	require.NoError(t, err)
	assert.Empty(t, ran)
}
