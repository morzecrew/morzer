package systemd_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morzecrew/morzer/internal/adapters/supervisor/systemd"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// systemd is the one adapter the acceptance run cannot exercise: it needs a
// real init system and root. What is testable is everything this adapter
// decides -- which commands it issues, in what order, and what it makes of the
// answers -- which is the whole of its behaviour.
//
// The unit directory is relocated so nothing touches /etc/systemd, and the
// runner is scripted so systemctl's replies are the ones a test needs rather
// than the ones a healthy machine happens to give.

func newSupervisor(t *testing.T) (*systemd.Supervisor, *fakes.Scripted, string) {
	t.Helper()
	dir := t.TempDir()
	runner := fakes.NewScripted()
	return systemd.New(runner,
		systemd.WithUnitDir(dir),
		systemd.WithSystemctl("/usr/bin/systemctl"),
	), runner, dir
}

// The unit directory is a decision, not a default (RFC 0030 row 3), and this is
// the only test that reads the value production uses.
//
// It exists because relocating the directory is what makes every other test in
// this file runnable without root -- so the constant they all replace is the one
// thing they cannot check. Measured before writing this: changing it to
// `/usr/lib/systemd/system` and running the entire suite passes.
//
// What the value buys, and what it costs, are both settled: `/etc` is where an
// administrator's units live, which is what these are, and systemd loads it in
// preference to `/usr/lib` -- so the manager's file is the one that takes
// effect. The cost is that `systemctl mask` needs this exact path for its
// symlink and finds it occupied (RFC 0030 §3.2). Moving to `/usr/lib` would buy
// masking back and cost the precedence, which is the trade row 3 declined.
func TestGeneratedUnitsLiveWhereAnAdministratorsUnitsLive(t *testing.T) {
	if systemd.UnitDir != "/etc/systemd/system" {
		t.Fatalf("unit directory is %q; RFC 0030 row 3 answers /etc/systemd/system, "+
			"and moving it shadows every unit already installed on an existing "+
			"machine -- change the RFC before changing this", systemd.UnitDir)
	}
}

func TestInstallUnitsWritesReloadsThenEnables(t *testing.T) {
	s, runner, dir := newSupervisor(t)

	units := []ports.Unit{
		{Name: "demo.service", Contents: []byte("[Unit]\n"), Enable: true},
		{Name: "demo-backup.service", Contents: []byte("[Unit]\n"), Enable: false},
		{Name: "demo-backup.timer", Contents: []byte("[Timer]\n"), Enable: true},
	}
	if err := s.InstallUnits(context.Background(), units, ports.EnableAll); err != nil {
		t.Fatalf("InstallUnits: %v", err)
	}

	for _, u := range units {
		info, err := os.Stat(filepath.Join(dir, u.Name))
		if err != nil {
			t.Fatalf("%s was not written: %v", u.Name, err)
		}
		if got := info.Mode().Perm(); got != 0o644 {
			t.Errorf("%s has mode %04o, want 0644", u.Name, got)
		}
	}

	// One reload for the whole set, not one per unit: systemd would
	// otherwise briefly see a half-installed set.
	reloads, reloadAt, firstEnable := 0, -1, -1
	for i, c := range runner.Calls() {
		line := strings.Join(c.Argv, " ")
		if strings.Contains(line, "daemon-reload") {
			reloads++
			if reloadAt < 0 {
				reloadAt = i
			}
		}
		if firstEnable < 0 && strings.Contains(line, "enable") {
			firstEnable = i
		}
	}
	if reloads != 1 {
		t.Errorf("issued %d daemon-reloads, want exactly 1:\n%s", reloads, runner.CommandLines())
	}
	// And the reload comes first, or systemd is asked to enable a unit it
	// has not read yet.
	if reloadAt < 0 || firstEnable < 0 || reloadAt > firstEnable {
		t.Errorf("reload at %d, first enable at %d:\n%s",
			reloadAt, firstEnable, runner.CommandLines())
	}

	if !runner.Ran("enable demo.service") || !runner.Ran("enable demo-backup.timer") {
		t.Errorf("a unit that asked to be enabled was not:\n%s", runner.CommandLines())
	}
	if runner.Ran("enable demo-backup.service") {
		t.Error("the oneshot backup service was enabled, which would run it at every boot")
	}
}

// The scope decides whether a second install re-enables (RFC 0030 §8.1).
//
// This is where row 1 lives, so this is where it is pinned. The measurement in
// §3.1 was that an unrelated `config set` issued `enable demo-backup.timer`
// every time, which is what made `systemctl disable` a decision with a
// half-life. The second install below is that `config set`.
//
// The unit *files* are rewritten on both calls in both scopes, and that is
// asserted too: contents and existence stay the manager's, and a change that
// bought a durable `disable` by leaving stale unit contents on disk would have
// answered a different question.
func TestASecondInstallRespectsTheScope(t *testing.T) {
	units := []ports.Unit{
		{Name: "demo.service", Contents: []byte("[Unit]\nX=1\n"), Enable: true},
		{Name: "demo-backup.service", Contents: []byte("[Unit]\nX=1\n"), Enable: false},
		{Name: "demo-backup.timer", Contents: []byte("[Timer]\nX=1\n"), Enable: true},
	}
	rewritten := []ports.Unit{
		{Name: "demo.service", Contents: []byte("[Unit]\nX=2\n"), Enable: true},
		{Name: "demo-backup.service", Contents: []byte("[Unit]\nX=2\n"), Enable: false},
		{Name: "demo-backup.timer", Contents: []byte("[Timer]\nX=2\n"), Enable: true},
	}

	for name, tc := range map[string]struct {
		scope        ports.EnableScope
		wantSecondly int
	}{
		"a reconciliation leaves enablement alone": {ports.EnableNew, 0},
		"a repair re-asserts it":                   {ports.EnableAll, 2},
	} {
		t.Run(name, func(t *testing.T) {
			s, runner, dir := newSupervisor(t)
			ctx := context.Background()

			// The first install creates the files, so both scopes
			// enable here: a unit nobody has seen yet is not a
			// decision anybody has made.
			if err := s.InstallUnits(ctx, units, tc.scope); err != nil {
				t.Fatalf("first install: %v", err)
			}
			if got := enablesSince(runner, 0); got != 2 {
				t.Fatalf("the first install issued %d enable(s), want 2:\n%s",
					got, runner.CommandLines())
			}

			afterFirst := len(runner.Calls())
			if err := s.InstallUnits(ctx, rewritten, tc.scope); err != nil {
				t.Fatalf("second install: %v", err)
			}
			if got := enablesSince(runner, afterFirst); got != tc.wantSecondly {
				t.Errorf("the second install issued %d enable(s), want %d:\n%s",
					got, tc.wantSecondly, runner.CommandLines())
			}

			// Never, in either scope: switching a unit off is the
			// operator's, and removal is RemoveUnits' job.
			if runner.Ran("disable") {
				t.Errorf("an install disabled a unit:\n%s", runner.CommandLines())
			}

			for _, u := range rewritten {
				got, err := os.ReadFile(filepath.Join(dir, u.Name))
				if err != nil {
					t.Fatalf("%s: %v", u.Name, err)
				}
				if string(got) != string(u.Contents) {
					t.Errorf("%s was not rewritten: %q", u.Name, got)
				}
			}
		})
	}
}

// A unit whose file is missing is created and enabled even when its siblings
// are not, which is the half of row 1 that is easy to lose.
//
// `config set update.channel=…` adds the update pair to a machine that already
// has the other units. Under a rule that skipped enablement whenever *any* unit
// existed, the new timer would be installed and never switched on -- a timer
// that exists, is asked for, and does not fire.
func TestAUnitAddedByAReconciliationIsStillEnabled(t *testing.T) {
	s, runner, _ := newSupervisor(t)
	ctx := context.Background()

	existing := []ports.Unit{{Name: "demo.service", Contents: []byte("x"), Enable: true}}
	if err := s.InstallUnits(ctx, existing, ports.EnableNew); err != nil {
		t.Fatalf("first install: %v", err)
	}

	afterFirst := len(runner.Calls())
	if err := s.InstallUnits(ctx, append(existing,
		ports.Unit{Name: "demo-update.timer", Contents: []byte("y"), Enable: true},
	), ports.EnableNew); err != nil {
		t.Fatalf("second install: %v", err)
	}

	second := runner.Calls()[afterFirst:]
	if !ranIn(second, "enable demo-update.timer") {
		t.Errorf("a newly added timer was installed and not enabled:\n%s", runner.CommandLines())
	}
	if ranIn(second, "enable demo.service") {
		t.Errorf("the unit that already existed was re-enabled:\n%s", runner.CommandLines())
	}
}

// A timer this call enables is started too, and nothing else is (#139).
//
// `systemctl enable` links a unit into the target it is wanted by, and that
// target is reached at boot. For a timer that meant a schedule an operator had
// just set, through `config set` or `init`, and that did not fire until the
// machine next rebooted -- installed, enabled, and listed with no next run.
//
// The product's service is the unit that must not follow: starting it runs
// `apply --startup`, which belongs to boot, and `init` installs it before
// there is anything to apply. The oneshots are never enabled, so never started.
func TestATimerItEnablesIsAlsoStarted(t *testing.T) {
	s, runner, _ := newSupervisor(t)
	ctx := context.Background()

	units := []ports.Unit{
		{Name: "demo.service", Contents: []byte("[Unit]\n"), Enable: true},
		{Name: "demo-backup.service", Contents: []byte("[Unit]\n"), Enable: false},
		{Name: "demo-backup.timer", Contents: []byte("[Timer]\n"), Enable: true},
	}
	if err := s.InstallUnits(ctx, units, ports.EnableNew); err != nil {
		t.Fatalf("InstallUnits: %v", err)
	}

	enabledAt, startedAt := -1, -1
	for i, c := range runner.Calls() {
		switch strings.Join(c.Argv[1:], " ") {
		case "enable demo-backup.timer":
			enabledAt = i
		case "start demo-backup.timer":
			startedAt = i
		}
	}
	if startedAt < 0 {
		t.Fatalf("the timer was enabled and never started, so it waits for a "+
			"reboot to fire:\n%s", runner.CommandLines())
	}
	if startedAt < enabledAt {
		t.Errorf("the timer was started before it was enabled:\n%s", runner.CommandLines())
	}
	if runner.Ran("start demo.service") {
		t.Errorf("the product's service was started, which runs apply outside boot:\n%s",
			runner.CommandLines())
	}
	if runner.Ran("start demo-backup.service") {
		t.Errorf("the oneshot backup service was started:\n%s", runner.CommandLines())
	}

	// A reconciliation enables nothing that exists, so it starts nothing
	// either: a timer the operator stopped with `disable --now` stays stopped.
	afterFirst := len(runner.Calls())
	if err := s.InstallUnits(ctx, units, ports.EnableNew); err != nil {
		t.Fatalf("second install: %v", err)
	}
	if ranIn(runner.Calls()[afterFirst:], "start") {
		t.Errorf("a reconciliation started a unit it did not enable:\n%s", runner.CommandLines())
	}
}

// A timer that cannot be started fails the install, and the rollback undoes
// the enable. A timer reported as installed that never fires is the defect
// above, arriving through an error path nobody would read.
func TestAStartThatFailsRollsTheEnableBack(t *testing.T) {
	runner := fakes.NewScripted()
	runner.OnError("start demo-backup.timer", &exec.ExitError{
		Argv: []string{"systemctl", "start", "demo-backup.timer"}, ExitCode: 1,
	})
	s := systemd.New(runner, systemd.WithUnitDir(t.TempDir()),
		systemd.WithSystemctl("/usr/bin/systemctl"))

	err := s.InstallUnits(context.Background(), []ports.Unit{
		{Name: "demo-update.timer", Contents: []byte("x"), Enable: true},
		{Name: "demo-backup.timer", Contents: []byte("y"), Enable: true},
	}, ports.EnableNew)
	if err == nil {
		t.Fatal("a timer that could not be started was reported as installed")
	}

	for _, want := range []string{
		"stop demo-update.timer", "disable demo-update.timer", "disable demo-backup.timer",
	} {
		if !runner.Ran(want) {
			t.Errorf("the rollback did not %s:\n%s", want, runner.CommandLines())
		}
	}
}

// enablesSince counts `systemctl enable` calls made after the first n calls.
//
// Positional rather than a reset on the runner, so the assertion is about one
// install rather than about everything the test has done so far -- and so a
// second install that issued its enables *before* the reload would still be
// counted here and caught by the ordering assertion elsewhere.
func enablesSince(runner *fakes.Scripted, from int) int {
	n := 0
	for _, c := range runner.Calls()[from:] {
		// `enable`, not `is-enabled`: the query is not the assertion.
		if len(c.Argv) > 1 && c.Argv[1] == "enable" {
			n++
		}
	}
	return n
}

func ranIn(calls []exec.Command, match string) bool {
	return slices.ContainsFunc(calls, func(c exec.Command) bool {
		return strings.Contains(strings.Join(c.Argv, " "), match)
	})
}

// TestInstallUnitsRefusesANameThatIsAPath is the traversal guard. A unit name
// derives from the product name and reaches both the filesystem and argv.
func TestInstallUnitsRefusesANameThatIsAPath(t *testing.T) {
	s, runner, dir := newSupervisor(t)

	for _, name := range []string{
		"../escape.service",
		"/etc/systemd/system/evil.service",
		"demo evil.service",
		"sub/demo.service",
		"",
	} {
		if err := s.InstallUnits(context.Background(),
			[]ports.Unit{{Name: name, Contents: []byte("x")}}, ports.EnableAll); err == nil {
			t.Errorf("a unit named %q was accepted", name)
		}
	}

	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("a refused unit still wrote something: %v", entries)
	}
	if len(runner.Calls()) != 0 {
		t.Errorf("a refused unit still ran systemctl:\n%s", runner.CommandLines())
	}
}

func TestInstallUnitsStopsWhenTheReloadFails(t *testing.T) {
	s, runner, _ := newSupervisor(t)
	runner.OnError("daemon-reload", &exec.ExitError{
		Argv: []string{"systemctl", "daemon-reload"}, ExitCode: 1,
		Stderr: "Failed to reload daemon",
	})

	err := s.InstallUnits(context.Background(),
		[]ports.Unit{{Name: "demo.service", Contents: []byte("x"), Enable: true}}, ports.EnableAll)
	if err == nil {
		t.Fatal("a failed daemon-reload was ignored")
	}
	// Enabling a unit systemd has not read is worse than not enabling it.
	if runner.Ran("enable") {
		t.Errorf("a unit was enabled after the reload failed:\n%s", runner.CommandLines())
	}
}

func TestRemoveUnitsStopsAndDisablesBeforeDeleting(t *testing.T) {
	s, runner, dir := newSupervisor(t)

	path := filepath.Join(dir, "demo.service")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := s.RemoveUnits(context.Background(), []string{"demo.service"}); err != nil {
		t.Fatalf("RemoveUnits: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("the unit file survived removal")
	}

	// Deleting the file from under a running unit leaves systemd holding
	// one it can no longer describe.
	if !runner.Ran("stop demo.service") || !runner.Ran("disable demo.service") {
		t.Errorf("the unit was not stopped and disabled before removal:\n%s",
			runner.CommandLines())
	}
}

// A unit removed while failed stays loaded as `not-found failed` until its
// state is reset, file or no file: #611 found a boot step's after `installation
// remove` on systemd 259 and 262. So each unit RemoveUnits removes is reset
// after its stop and disable, which may leave it failed if a step's undo fails,
// and a removal leaves nothing loaded (RFC 0075 row 65).
func TestRemoveUnitsResetsTheFailedStateOfEveryUnitItRemoves(t *testing.T) {
	s, runner, dir := newSupervisor(t)
	names := []string{"demo.service", "demo-backup.timer", "demo.boot-netfail.service"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := s.RemoveUnits(context.Background(), names); err != nil {
		t.Fatalf("RemoveUnits: %v", err)
	}
	position := func(line string) int {
		for i, c := range runner.Calls() {
			if strings.Join(c.Argv, " ") == "/usr/bin/systemctl "+line {
				return i
			}
		}
		return -1
	}
	for _, name := range names {
		reset := position("reset-failed " + name)
		if reset < 0 {
			t.Errorf("%s was removed without reset-failed, so a failed one stays loaded:\n%s",
				name, runner.CommandLines())
			continue
		}
		if reset < position("stop "+name) || reset < position("disable "+name) {
			t.Errorf("%s was reset before its stop and disable, which can leave it failed again:\n%s",
				name, runner.CommandLines())
		}
	}
}

// TestRemoveUnitsToleratesAUnitThatWasNeverInstalled matters because `init`
// compensating a failed run removes units it may never have written.
func TestRemoveUnitsToleratesAUnitThatWasNeverInstalled(t *testing.T) {
	s, runner, _ := newSupervisor(t)
	runner.OnError("stop", &exec.ExitError{ExitCode: 5, Stderr: "Unit not loaded."})
	runner.OnError("disable", &exec.ExitError{ExitCode: 1, Stderr: "does not exist"})
	runner.OnError("reset-failed", &exec.ExitError{ExitCode: 1, Stderr: "Unit demo.service not loaded."})

	if err := s.RemoveUnits(context.Background(), []string{"demo.service"}); err != nil {
		t.Errorf("removing a unit that was never installed: %v", err)
	}
}

// TestRemoveUnitsReportsAUnitItCouldNotReset. A reset systemd refuses for a
// unit that stays failed leaves it loaded, so the removal says so, once every
// unit's file is gone and systemd has reloaded.
func TestRemoveUnitsReportsAUnitItCouldNotReset(t *testing.T) {
	s, runner, dir := newSupervisor(t)
	names := []string{"demo.boot-netfail.service", "demo.service"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runner.OnError("reset-failed demo.boot-netfail.service",
		&exec.ExitError{ExitCode: 1, Stderr: "Failed to reset failed state: Connection timed out"})
	runner.OnOutput("show demo.boot-netfail.service", "LoadState=loaded\nActiveState=failed\nSubState=failed")

	err := s.RemoveUnits(context.Background(), names)
	if err == nil || !strings.Contains(err.Error(), "demo.boot-netfail.service") {
		t.Fatalf("RemoveUnits = %v, want an error naming the unit still failed", err)
	}
	for _, name := range names {
		if _, statErr := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(statErr) {
			t.Errorf("%s is still on disk: the failed reset cut the removal short", name)
		}
	}
	if !strings.Contains(runner.CommandLines(), "daemon-reload") {
		t.Errorf("systemd was not reloaded:\n%s", runner.CommandLines())
	}
}

// The third of os.Remove's three outcomes, and the only one that carries an
// error.
//
// The file went away, it was already gone, or removal failed for some other
// reason -- and RemoveUnits treats each differently. The first two have tests
// above: one deletes a unit it wrote, the other takes the missing-file branch.
// The third had none, so deleting the code that reports it changed nothing any
// test could see. It matters because of what a swallowed
// failure leaves: a unit file still on disk after an uninstall said it was gone,
// which systemd goes on honouring. A timer that survives the removal of the
// product it belongs to is the same class of problem as an old unit shadowing a
// new one (RFC 0030 §8.4), reached by a different route.
//
// A non-empty directory standing where the unit file should be is the way to
// make os.Remove fail for a reason that is not "not there", without root.
func TestRemoveUnitsReportsAFailureThatIsNotAMissingFile(t *testing.T) {
	s, _, dir := newSupervisor(t)

	occupied := filepath.Join(dir, "demo.service")
	if err := os.MkdirAll(filepath.Join(occupied, "in the way"), 0o755); err != nil {
		t.Fatalf("fixture: %v", err)
	}

	err := s.RemoveUnits(context.Background(), []string{"demo.service"})
	if err == nil {
		t.Fatal("a unit that could not be deleted was reported as removed")
	}
	if !strings.Contains(err.Error(), "demo.service") {
		t.Errorf("the failure must name the unit it could not remove; got %v", err)
	}
}

func TestRemoveUnitsRefusesAPathName(t *testing.T) {
	s, _, _ := newSupervisor(t)
	if err := s.RemoveUnits(context.Background(), []string{"../../etc/passwd"}); err == nil {
		t.Error("a traversing unit name was accepted for removal")
	}
}

func TestStatusReadsMachineReadableProperties(t *testing.T) {
	s, runner, _ := newSupervisor(t)
	runner.OnOutput("show demo.service", strings.Join([]string{
		"LoadState=loaded",
		"ActiveState=active",
		"SubState=running",
		"UnitFileState=enabled",
		"ExecMainStatus=0",
	}, "\n"))

	state, err := s.Status(context.Background(), "demo.service")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !state.Loaded || !state.Enabled {
		t.Errorf("state = %+v; want loaded and enabled", state)
	}
	if state.Active != "active" || state.Sub != "running" {
		t.Errorf("state = %+v; want active/running", state)
	}

	// `show`, not `status`: show emits key=value pairs meant for machines,
	// and its format does not change between systemd versions.
	if !runner.Ran("show") {
		t.Errorf("Status must query with `show`:\n%s", runner.CommandLines())
	}
}

func TestStatusUnderstandsEveryEnabledSpelling(t *testing.T) {
	for _, spelling := range []string{"enabled", "enabled-runtime"} {
		s, runner, _ := newSupervisor(t)
		runner.OnOutput("show", "LoadState=loaded\nUnitFileState="+spelling)

		state, err := s.Status(context.Background(), "demo.service")
		if err != nil {
			t.Fatal(err)
		}
		if !state.Enabled {
			t.Errorf("UnitFileState=%s was read as not enabled", spelling)
		}
	}
}

func TestStatusReportsAFailedUnitRatherThanHidingIt(t *testing.T) {
	s, runner, _ := newSupervisor(t)
	runner.OnOutput("show", strings.Join([]string{
		"LoadState=loaded",
		"ActiveState=failed",
		"SubState=failed",
		"UnitFileState=enabled",
		"ExecMainStatus=137",
	}, "\n"))

	state, err := s.Status(context.Background(), "demo.service")
	if err != nil {
		t.Fatal(err)
	}
	if state.Active != "failed" || state.ExitCode != 137 {
		t.Errorf("state = %+v; a failed unit and its exit code must both survive", state)
	}
}

// TestStatusOfAnUnknownUnitIsAStateNotAnError is what lets `doctor` ask about
// units that may never have been installed.
func TestStatusOfAnUnknownUnitIsAStateNotAnError(t *testing.T) {
	s, runner, _ := newSupervisor(t)
	runner.OnError("show", &exec.ExitError{ExitCode: 4, Stderr: "Unit could not be found."})

	state, err := s.Status(context.Background(), "demo.service")
	if err != nil {
		t.Fatalf("an unknown unit must be a state, not an error: %v", err)
	}
	if state.Loaded {
		t.Error("an unknown unit was reported loaded")
	}
	if state.Name != "demo.service" {
		t.Errorf("the state is not attributed to the unit: %q", state.Name)
	}
}

func TestStatusRefusesAPathName(t *testing.T) {
	s, _, _ := newSupervisor(t)
	if _, err := s.Status(context.Background(), "../evil"); err == nil {
		t.Error("a traversing unit name was accepted for a status query")
	}
}

func TestAvailableIsFalseWithoutSystemctl(t *testing.T) {
	missing := fakes.NewScripted()
	missing.LookErr = errors.New("systemctl not found in PATH")

	s := systemd.New(missing, systemd.WithUnitDir(t.TempDir()))
	if s.Available(context.Background()) {
		t.Error("systemd reported available with no systemctl on PATH")
	}
}

func TestBuildUnitsRendersTheSetAndItsDefaults(t *testing.T) {
	units, err := systemd.BuildUnits(systemd.UnitParams{
		Product:     "demo",
		ManagerPath: "/usr/local/bin/morzer",
		ConfigPath:  "/etc/demo/installation.yaml",
	})
	if err != nil {
		t.Fatalf("BuildUnits: %v", err)
	}
	if len(units) != 3 {
		t.Fatalf("rendered %d units, want the service, the backup service and the timer", len(units))
	}

	byName := map[string]ports.Unit{}
	for _, u := range units {
		byName[u.Name] = u
	}
	// UnitNames is the superset -- it is what *removal* walks, so it names
	// the update pair whether or not this installation generates one.
	for _, want := range []string{
		systemd.ServiceUnitName("demo"),
		systemd.BackupServiceUnitName("demo"),
		systemd.BackupTimerUnitName("demo"),
	} {
		if _, ok := byName[want]; !ok {
			t.Errorf("no unit named %s", want)
		}
	}

	// A machine that follows no channel gets no update timer: an installed
	// timer that polls nothing still appears in `systemctl list-timers` as
	// though it did.
	if _, ok := byName[systemd.UpdateTimerUnitName("demo")]; ok {
		t.Error("an installation with no channel got an update timer")
	}
	// The same rule for the fleet pair, on the same reasoning: a machine
	// with no target to publish to would fail on every tick.
	if _, ok := byName[systemd.FleetTimerUnitName("demo")]; ok {
		t.Error("an installation with no target got a fleet timer")
	}

	// The timer is enabled and the oneshot backup service is not: enabling
	// a oneshot would run it at every boot.
	if !byName[systemd.BackupTimerUnitName("demo")].Enable {
		t.Error("the backup timer is not enabled, so nothing would schedule a backup")
	}
	if byName[systemd.BackupServiceUnitName("demo")].Enable {
		t.Error("the oneshot backup service is enabled, so it would run at every boot")
	}

	service := string(byName[systemd.ServiceUnitName("demo")].Contents)
	if !strings.Contains(service, "/usr/local/bin/morzer") {
		t.Error("the unit does not embed an absolute manager path, so systemd could not run it")
	}

	// An unset schedule takes the declared default rather than rendering an
	// empty OnCalendar, which systemd refuses to load.
	timer := string(byName[systemd.BackupTimerUnitName("demo")].Contents)
	if !strings.Contains(timer, systemd.DefaultBackupSchedule) {
		t.Errorf("the timer has no schedule:\n%s", timer)
	}
}

func TestBuildUnitsHonoursAnExplicitSchedule(t *testing.T) {
	units, err := systemd.BuildUnits(systemd.UnitParams{
		Product: "demo", ManagerPath: "/bin/morzer", BackupSchedule: "Mon *-*-* 04:00:00",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range units {
		if strings.HasSuffix(u.Name, ".timer") &&
			!strings.Contains(string(u.Contents), "Mon *-*-* 04:00:00") {
			t.Errorf("the operator's schedule was not used:\n%s", u.Contents)
		}
	}
}

func TestManagerPathIsAbsolute(t *testing.T) {
	if p := systemd.ManagerPath(); !filepath.IsAbs(p) && p != "morzer" {
		t.Errorf("ManagerPath returned %q; a relative path breaks when systemd runs it from /", p)
	}
}

// TestTheUpdateTimerIsGeneratedOnlyWhenAsked, and carries what makes it safe to
// leave running.
func TestTheUpdateTimerIsGeneratedOnlyWhenAsked(t *testing.T) {
	units, err := systemd.BuildUnits(systemd.UnitParams{
		Product:     "demo",
		ManagerPath: "/usr/local/bin/morzer",
		UpdateTimer: true,
	})
	if err != nil {
		t.Fatalf("BuildUnits: %v", err)
	}

	byName := map[string]ports.Unit{}
	for _, u := range units {
		byName[u.Name] = u
	}

	service, ok := byName[systemd.UpdateServiceUnitName("demo")]
	if !ok {
		t.Fatal("no update service unit")
	}
	if !strings.Contains(string(service.Contents), "update --unattended") {
		t.Errorf("the update service does not run an unattended update:\n%s", service.Contents)
	}
	// A oneshot that just refused an update must not be retried every
	// thirty seconds until the journal is the only thing on the disk.
	if strings.Contains(string(service.Contents), "Restart=") {
		t.Errorf("the update service restarts on failure:\n%s", service.Contents)
	}
	if service.Enable {
		t.Error("the update service is enabled, so it would run at every boot")
	}

	timer, ok := byName[systemd.UpdateTimerUnitName("demo")]
	if !ok {
		t.Fatal("no update timer unit")
	}
	if !timer.Enable {
		t.Error("the update timer is not enabled, so nothing would poll")
	}
	// Without a spread, every installation of a product asks the vendor's
	// registry at the same second, and the vendor discovers their customer
	// base by watching their own rate limiter.
	if !strings.Contains(string(timer.Contents), "RandomizedDelaySec=") {
		t.Errorf("the update timer has no randomised delay:\n%s", timer.Contents)
	}
	if !strings.Contains(string(timer.Contents), systemd.DefaultUpdateSchedule) {
		t.Errorf("the update timer does not carry the default schedule:\n%s", timer.Contents)
	}
}

// TestTheUpdateScheduleIsTheMaintenanceWindow.
//
// Worth an assertion because "add a maintenance window" is the obvious next
// feature request, and the answer is that OnCalendar already is one.
func TestTheUpdateScheduleIsTheMaintenanceWindow(t *testing.T) {
	units, err := systemd.BuildUnits(systemd.UnitParams{
		Product:        "demo",
		ManagerPath:    "/usr/local/bin/morzer",
		UpdateTimer:    true,
		UpdateSchedule: "Sun *-*-* 04:00:00",
	})
	if err != nil {
		t.Fatalf("BuildUnits: %v", err)
	}
	for _, u := range units {
		if u.Name == systemd.UpdateTimerUnitName("demo") {
			if !strings.Contains(string(u.Contents), "OnCalendar=Sun *-*-* 04:00:00") {
				t.Errorf("the operator's window is not in the timer:\n%s", u.Contents)
			}
			return
		}
	}
	t.Fatal("no update timer unit")
}

// TestTheFleetTimerIsGeneratedOnlyWhenThereIsSomewhereToPublish.
//
// RFC 0026 P4, the last phase of that design and last on purpose: a scheduled
// publisher built before the payload was stable would have put badly-shaped
// objects in twelve buckets, and objects in buckets are the one thing this
// design cannot recall.
func TestTheFleetTimerIsGeneratedOnlyWhenThereIsSomewhereToPublish(t *testing.T) {
	units, err := systemd.BuildUnits(systemd.UnitParams{
		Product:     "demo",
		ManagerPath: "/usr/local/bin/morzer",
		ConfigPath:  "/etc/demo/installation.yaml",
		FleetTimer:  true,
	})
	if err != nil {
		t.Fatalf("BuildUnits: %v", err)
	}

	byName := map[string]ports.Unit{}
	for _, u := range units {
		byName[u.Name] = u
	}

	service, ok := byName[systemd.FleetServiceUnitName("demo")]
	if !ok {
		t.Fatal("no fleet service unit")
	}
	if !strings.Contains(string(service.Contents), "fleet publish") {
		t.Errorf("the fleet service does not publish a row:\n%s", service.Contents)
	}
	if !strings.Contains(string(service.Contents), "--config /etc/demo/installation.yaml") {
		t.Errorf("the fleet service does not name the installation it publishes:\n%s",
			service.Contents)
	}
	// A publish that failed is a gap in a view whose subject is fine, and
	// the next tick carries the current truth. Restarting would retry the
	// old one thirty seconds later.
	if strings.Contains(string(service.Contents), "Restart=") {
		t.Errorf("the fleet service restarts on failure:\n%s", service.Contents)
	}
	if service.Enable {
		t.Error("the oneshot fleet service is enabled, so it would run at every boot")
	}
	// After the product's own service: health counts come from the runtime,
	// and "0/3 up" thirty seconds into a boot is a true statement about a
	// moment nobody wants a fleet screen showing.
	if !strings.Contains(string(service.Contents), "After=network-online.target demo.service") {
		t.Errorf("the fleet service does not wait for the deployment:\n%s", service.Contents)
	}

	timer, ok := byName[systemd.FleetTimerUnitName("demo")]
	if !ok {
		t.Fatal("no fleet timer unit")
	}
	if !timer.Enable {
		t.Error("the fleet timer is not enabled, so nothing would publish")
	}
	if !strings.Contains(string(timer.Contents), systemd.DefaultFleetSchedule) {
		t.Errorf("the fleet timer carries no schedule:\n%s", timer.Contents)
	}
	// Twelve machines sharing one prefix must not all write at the same
	// second, and a machine that was off should publish once at boot rather
	// than wait for the next hour.
	if !strings.Contains(string(timer.Contents), "RandomizedDelaySec=") {
		t.Errorf("the fleet timer has no randomised delay:\n%s", timer.Contents)
	}
	if !strings.Contains(string(timer.Contents), "Persistent=true") {
		t.Errorf("the fleet timer does not catch up a missed run:\n%s", timer.Contents)
	}
}

// The fleet schedule is more frequent than the others, and that is a decision.
//
// A row's only value is its age. `fleet ls` calls one stale after a day by
// default, so a publisher on the daily schedule the other timers use would sit
// at the threshold and report healthy machines as stale whenever jitter went
// the wrong way.
func TestTheFleetTimerRunsMoreOftenThanTheBackupOne(t *testing.T) {
	if systemd.DefaultFleetSchedule == systemd.DefaultBackupSchedule {
		t.Error("the fleet row is published on the backup's daily schedule, " +
			"which is the staleness threshold it is read against")
	}
	if !strings.Contains(systemd.DefaultFleetSchedule, "*:") {
		t.Errorf("the default fleet schedule %q is not sub-daily",
			systemd.DefaultFleetSchedule)
	}
}

// Removal walks the superset, so a unit this installation stopped generating is
// still taken away.
//
// The property that lets a machine which once had a target stop having a timer.
// A list narrowed to what the *current* configuration generates would leave the
// orphan running -- publishing on a schedule to a target its operator removed.
func TestUnitNamesIsTheSupersetIncludingTheFleetPair(t *testing.T) {
	names := map[string]bool{}
	for _, n := range systemd.UnitNames("demo") {
		names[n] = true
	}
	for _, want := range []string{
		systemd.ServiceUnitName("demo"),
		systemd.BackupServiceUnitName("demo"),
		systemd.BackupTimerUnitName("demo"),
		systemd.UpdateServiceUnitName("demo"),
		systemd.UpdateTimerUnitName("demo"),
		systemd.FleetServiceUnitName("demo"),
		systemd.FleetTimerUnitName("demo"),
	} {
		if !names[want] {
			t.Errorf("%s is not in the removal set, so an orphan of it would keep running", want)
		}
	}
}

// A reload failure must not strand a newly written unit as never-enabled.
//
// The write succeeds, the reload fails, and the call returns an error. On the
// retry the file exists, so `EnableNew` computes it as not fresh and skips it
// -- and the timer the operator just configured is installed, wanted, and off,
// until somebody runs a repair. Before the scope existed the retry re-enabled
// everything and this could not happen.
func TestAFailedReloadDoesNotStrandANewUnitDisabled(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	units := []ports.Unit{{Name: "demo-update.timer", Contents: []byte("x"), Enable: true}}

	// The failing run. A separate runner per attempt, because a scripted
	// rule cannot be withdrawn -- and two runners over one unit directory is
	// exactly the situation: the transient failure clears, the files it
	// wrote do not.
	failing := fakes.NewScripted()
	failing.OnError("daemon-reload", &exec.ExitError{
		Argv: []string{"systemctl", "daemon-reload"}, ExitCode: 1,
		Stderr: "Failed to reload daemon",
	})
	first := systemd.New(failing, systemd.WithUnitDir(dir), systemd.WithSystemctl("/usr/bin/systemctl"))
	if err := first.InstallUnits(ctx, units, ports.EnableNew); err == nil {
		t.Fatal("a failed daemon-reload was reported as success")
	}

	// The operator runs the command again once the machine is healthy.
	healthy := fakes.NewScripted()
	second := systemd.New(healthy, systemd.WithUnitDir(dir), systemd.WithSystemctl("/usr/bin/systemctl"))
	if err := second.InstallUnits(ctx, units, ports.EnableNew); err != nil {
		t.Fatalf("retry: %v", err)
	}

	if !healthy.Ran("enable demo-update.timer") {
		t.Errorf("the retry left the new timer installed and switched off, "+
			"so re-running does not converge:\n%s", healthy.CommandLines())
	}
}

// The rollback removes only what the call created.
//
// A unit whose file was already there is one the machine had before this call,
// and its contents are overwritten either way -- deleting it would turn a
// failed reload into a machine missing the units it had a moment ago, which is
// a worse outcome than the one the rollback exists to prevent.
func TestARollbackLeavesTheUnitsThatWereAlreadyThere(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	existing := []ports.Unit{{Name: "demo.service", Contents: []byte("old"), Enable: true}}

	healthy := fakes.NewScripted()
	first := systemd.New(healthy, systemd.WithUnitDir(dir), systemd.WithSystemctl("/usr/bin/systemctl"))
	if err := first.InstallUnits(ctx, existing, ports.EnableNew); err != nil {
		t.Fatal(err)
	}

	failing := fakes.NewScripted()
	failing.OnError("daemon-reload", &exec.ExitError{
		Argv: []string{"systemctl", "daemon-reload"}, ExitCode: 1,
	})
	second := systemd.New(failing, systemd.WithUnitDir(dir), systemd.WithSystemctl("/usr/bin/systemctl"))
	if err := second.InstallUnits(ctx, append(existing,
		ports.Unit{Name: "demo-update.timer", Contents: []byte("new"), Enable: true},
	), ports.EnableNew); err == nil {
		t.Fatal("a failed daemon-reload was reported as success")
	}

	if _, err := os.Stat(filepath.Join(dir, "demo.service")); err != nil {
		t.Errorf("the rollback removed a unit the machine already had: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "demo-update.timer")); !os.IsNotExist(err) {
		t.Errorf("the unit this call created survived the rollback: %v", err)
	}
	// And it did not disable anything, because nothing was enabled before
	// the reload failed.
	if failing.Ran("disable") {
		t.Errorf("a rollback before any enable still disabled a unit:\n%s",
			failing.CommandLines())
	}
}

// An enable that fails part-way leaves nothing half-enabled.
func TestARollbackDisablesWhatItHadAlreadyEnabled(t *testing.T) {
	ctx := context.Background()
	runner := fakes.NewScripted()
	runner.OnError("enable demo-backup.timer", &exec.ExitError{
		Argv: []string{"systemctl", "enable", "demo-backup.timer"}, ExitCode: 1,
	})
	s := systemd.New(runner, systemd.WithUnitDir(t.TempDir()),
		systemd.WithSystemctl("/usr/bin/systemctl"))

	err := s.InstallUnits(ctx, []ports.Unit{
		{Name: "demo.service", Contents: []byte("x"), Enable: true},
		{Name: "demo-backup.timer", Contents: []byte("y"), Enable: true},
	}, ports.EnableNew)
	if err == nil {
		t.Fatal("a failed enable was reported as success")
	}

	if !runner.Ran("disable demo.service") {
		t.Errorf("the unit enabled before the failure was left enabled, with its "+
			"file removed:\n%s", runner.CommandLines())
	}
}

// A schedule is parsed by systemd's own parser before it is stored, and the
// answer is the exit status -- the one thing systemd-analyze promises.
func TestValidateScheduleAsksSystemdAnalyze(t *testing.T) {
	ctx := context.Background()
	s, runner, _ := newSupervisor(t)
	runner.OnExit("calendar -- every 5m", 1,
		"Failed to parse calendar specification 'every 5m': Invalid argument")

	err := s.ValidateSchedule(ctx, "every 5m")
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("a schedule systemd refused was not a validation error: %v", err)
	}

	if err := s.ValidateSchedule(ctx, "Sun *-*-* 04:00:00"); err != nil {
		t.Fatalf("a schedule systemd accepted was refused: %v", err)
	}
	// `--`, or an expression beginning with a dash is read as a flag.
	if !runner.Ran("systemd-analyze calendar -- Sun *-*-* 04:00:00") {
		t.Errorf("the expression was not passed as an operand:\n%s", runner.CommandLines())
	}
}

// Empty is the adapter's own default, and a host without systemd-analyze has
// nothing to ask: neither may refuse, and neither runs anything.
func TestValidateScheduleAcceptsWhatItCannotJudge(t *testing.T) {
	ctx := context.Background()
	s, runner, _ := newSupervisor(t)
	if err := s.ValidateSchedule(ctx, "   "); err != nil {
		t.Errorf("an empty schedule, which renders the default, was refused: %v", err)
	}

	runner.LookErr = errors.New("not installed")
	runner.OnExit("calendar", 1, "should never be asked")
	if err := s.ValidateSchedule(ctx, "every 5m"); err != nil {
		t.Errorf("a host without systemd-analyze refused a schedule: %v", err)
	}
	if runner.Ran("calendar") {
		t.Errorf("something was run with nothing to run:\n%s", runner.CommandLines())
	}
}

// Against the real parser, because the scripted tests above assume what it
// does: exit 0 for what OnCalendar= accepts, non-zero for what it does not.
// If that assumption is wrong, this is the test that says so.
func TestValidateScheduleAgainstTheRealParser(t *testing.T) {
	runner := exec.New()
	if _, err := runner.Look("systemd-analyze"); err != nil {
		t.Skip("systemd-analyze is not installed")
	}
	s := systemd.New(runner, systemd.WithUnitDir(t.TempDir()))
	ctx := context.Background()

	// The defaults included: a check that refused one of this adapter's own
	// schedules would refuse an operator's attempt to type it back in.
	// Blank too, which the parser itself refuses: it means the default here,
	// and `config set update.schedule=` must not be turned into an error.
	for _, ok := range []string{"", "   ", "Sun *-*-* 04:00:00", "*:0/5", "daily",
		systemd.DefaultBackupSchedule, systemd.DefaultUpdateSchedule, systemd.DefaultFleetSchedule} {
		if err := s.ValidateSchedule(ctx, ok); err != nil {
			t.Errorf("%q is a calendar systemd accepts, and was refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"every 5m", "definitely-not-a-calendar", "-1"} {
		if err := s.ValidateSchedule(ctx, bad); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%q is not a calendar, and was accepted: %v", bad, err)
		}
	}
}

// A parser that could not be run at all is not a verdict on the schedule. It
// is reported as the failure it is, rather than as "invalid" -- which would
// send an operator to rewrite an expression that was fine -- or as "valid".
func TestValidateScheduleReportsAParserThatDidNotRun(t *testing.T) {
	s, runner, _ := newSupervisor(t)
	runner.OnError("calendar", errors.New("signal: killed"))

	err := s.ValidateSchedule(context.Background(), "Sun *-*-* 04:00:00")
	if err == nil {
		t.Fatal("a parser that never ran was taken as accepting the schedule")
	}
	if errors.Is(err, domain.ErrValidation) {
		t.Errorf("a parser that never ran was reported as refusing the schedule: %v", err)
	}

	// And one that ran and was killed by a signal from outside, which the
	// runner reports as an exit with code -1. Only a parser that finished
	// gave a verdict.
	s, runner, _ = newSupervisor(t)
	runner.OnExit("calendar", -1, "")
	err = s.ValidateSchedule(context.Background(), "Sun *-*-* 04:00:00")
	if err == nil || errors.Is(err, domain.ErrValidation) {
		t.Errorf("a parser killed by a signal was read as a verdict: %v", err)
	}
}

// cancelAt cancels the operation's context the moment a matching command is
// run, standing in for an interrupt landing mid-install, and records whether
// each later command still had a live context to run under.
type cancelAt struct {
	*fakes.Scripted
	match  string
	cancel context.CancelFunc
	live   map[string]bool
}

func (c *cancelAt) Run(ctx context.Context, cmd exec.Command) (exec.Result, error) {
	line := strings.Join(cmd.Argv[1:], " ")
	if strings.Contains(line, c.match) {
		c.cancel()
	}
	c.live[line] = ctx.Err() == nil
	return c.Scripted.Run(ctx, cmd)
}

// An install interrupted mid-way still undoes what it did. Run on the cancelled
// context, the rollback's stop failed and the file was removed anyway, leaving
// a timer running that systemd can no longer describe.
func TestARollbackAfterAnInterruptStillStopsWhatItStarted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runner := &cancelAt{Scripted: fakes.NewScripted(), match: "start demo-backup.timer",
		cancel: cancel, live: map[string]bool{}}
	s := systemd.New(runner, systemd.WithUnitDir(t.TempDir()),
		systemd.WithSystemctl("/usr/bin/systemctl"))

	err := s.InstallUnits(ctx, []ports.Unit{
		{Name: "demo-update.timer", Contents: []byte("x"), Enable: true},
		{Name: "demo-backup.timer", Contents: []byte("y"), Enable: true},
	}, ports.EnableNew)
	if err == nil {
		t.Fatal("an interrupted install was reported as done")
	}
	for _, want := range []string{"stop demo-update.timer", "disable demo-update.timer"} {
		if !runner.live[want] {
			t.Errorf("the rollback ran %q on the cancelled context, so it did nothing:\n%s",
				want, runner.CommandLines())
		}
	}
}

// The doctor pair exists only when asked for, runs the scheduled doctor
// against the installation's file, and takes its OnCalendar from the setting,
// the morning default when unset (RFC 0043 §5.4).
func TestTheDoctorTimerIsGeneratedOnlyWhenAskedFor(t *testing.T) {
	params := systemd.UnitParams{
		Product: "demo", ManagerPath: "/usr/local/bin/morzer", ConfigPath: "/etc/demo/installation.yaml",
	}
	units, err := systemd.BuildUnits(params)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range units {
		if strings.Contains(u.Name, "-doctor.") {
			t.Errorf("%s was generated with nobody to tell", u.Name)
		}
	}

	params.DoctorTimer = true
	for schedule, want := range map[string]string{"": systemd.DefaultDoctorSchedule, "Mon *-*-* 07:00:00": "Mon *-*-* 07:00:00"} {
		params.DoctorSchedule = schedule
		units, err := systemd.BuildUnits(params)
		if err != nil {
			t.Fatal(err)
		}
		byName := map[string]ports.Unit{}
		for _, u := range units {
			byName[u.Name] = u
		}
		service, timer := byName[systemd.DoctorServiceUnitName("demo")], byName[systemd.DoctorTimerUnitName("demo")]
		if !strings.Contains(string(service.Contents),
			"doctor --unattended --plain --log-format json --config /etc/demo/installation.yaml") {
			t.Errorf("the doctor service does not run the scheduled doctor:\n%s", service.Contents)
		}
		if service.Enable || !timer.Enable {
			t.Errorf("enabled: service %t, timer %t; want the timer only", service.Enable, timer.Enable)
		}
		if !strings.Contains(string(timer.Contents), "OnCalendar="+want+"\n") {
			t.Errorf("schedule %q rendered:\n%s", schedule, timer.Contents)
		}
	}

	params.DoctorSchedule = "daily\nUnit=evil.service"
	if _, err := systemd.BuildUnits(params); err == nil {
		t.Error("a doctor schedule with a line break was rendered")
	}
}

// The sync pair exists only while sync is on, ticks every interval after the
// last tick with a third of it as spread, and runs the unattended cycle, which
// exits 0 when another operation holds the lock (RFC 0057 §5.8).
func TestTheSyncTimerTicksEveryInterval(t *testing.T) {
	off, err := systemd.BuildUnits(systemd.UnitParams{Product: "demo", ManagerPath: "/usr/local/bin/morzer"})
	if err != nil {
		t.Fatalf("BuildUnits: %v", err)
	}
	for _, u := range off {
		if u.Name == systemd.SyncTimerUnitName("demo") || u.Name == systemd.SyncServiceUnitName("demo") {
			t.Errorf("%s was generated with sync off", u.Name)
		}
	}

	for interval, want := range map[time.Duration][2]string{
		0:                {"OnUnitActiveSec=900\n", "RandomizedDelaySec=300\n"},
		10 * time.Minute: {"OnUnitActiveSec=600\n", "RandomizedDelaySec=200\n"},
	} {
		units, err := systemd.BuildUnits(systemd.UnitParams{
			Product: "demo", ManagerPath: "/usr/local/bin/morzer", SyncTimer: true, SyncInterval: interval,
		})
		if err != nil {
			t.Fatalf("BuildUnits: %v", err)
		}
		byName := map[string]ports.Unit{}
		for _, u := range units {
			byName[u.Name] = u
		}
		timer, service := byName[systemd.SyncTimerUnitName("demo")], byName[systemd.SyncServiceUnitName("demo")]
		for _, line := range want {
			if !strings.Contains(string(timer.Contents), line) {
				t.Errorf("interval %s: the sync timer has no %q:\n%s", interval, line, timer.Contents)
			}
		}
		if !timer.Enable || service.Enable {
			t.Error("the sync timer must be enabled and its oneshot service not")
		}
		if !strings.Contains(string(service.Contents), "/usr/local/bin/morzer sync now --unattended") {
			t.Errorf("the sync service does not run the unattended cycle:\n%s", service.Contents)
		}
		if strings.Contains(string(service.Contents), "Restart=") {
			t.Errorf("the sync service restarts on failure:\n%s", service.Contents)
		}
	}
}

// The commands systemd itself reports for a unit count too: every drop-in it
// loaded has had its say there, a runtime one under /run, a vendor one or a
// type-level one included, none of which sits beside the unit.
func TestUnitsManagerPathsAsksSystemdWhatItRuns(t *testing.T) {
	s, runner, dir := newSupervisor(t)
	if err := os.WriteFile(filepath.Join(dir, "demo.service"),
		[]byte("[Service]\nExecStart=/usr/local/bin/morzer apply --startup\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner.OnOutput("show demo.service", strings.Join([]string{
		"ExecStart={ path=/srv/runtime/morzer ; argv[]=/srv/runtime/morzer apply --startup ; ignore_errors=no ; start_time=[n/a] ; stop_time=[n/a] ; pid=0 ; code=(null) ; status=0/0 }",
		"ExecReload=",
	}, "\n"))

	paths, err := s.UnitsManagerPaths(context.Background(), "demo")
	if err != nil {
		t.Fatalf("UnitsManagerPaths: %v", err)
	}
	for _, want := range []string{"/usr/local/bin/morzer", "/srv/runtime/morzer"} {
		if !slices.Contains(paths, want) {
			t.Errorf("paths = %v; want %s among them", paths, want)
		}
	}
	if runner.Ran("show demo-backup.service") {
		t.Error("asked systemd about a unit that is not installed")
	}
}

// A unit systemd will not say anything about is not one it can be shown to run
// safely: the failure is the answer, so manager.binary cannot pass on the files
// alone.
func TestUnitsManagerPathsFailsWhenSystemdWillNotSay(t *testing.T) {
	s, runner, dir := newSupervisor(t)
	if err := os.WriteFile(filepath.Join(dir, "demo.service"),
		[]byte("[Service]\nExecStart=/usr/local/bin/morzer apply --startup\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner.OnExit("show demo.service", 1, "Failed to connect to bus")
	if paths, err := s.UnitsManagerPaths(context.Background(), "demo"); err == nil {
		t.Errorf("paths = %v; a query systemd failed was taken as nothing to add", paths)
	}
}

// Only a command's own binary counts: an argument that happens to carry
// `path=` is an argument.
func TestUnitsManagerPathsReadsOnlyTheBinary(t *testing.T) {
	s, runner, dir := newSupervisor(t)
	if err := os.WriteFile(filepath.Join(dir, "demo.service"),
		[]byte("[Service]\nExecStart=/usr/local/bin/morzer apply --startup\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner.OnOutput("show demo.service",
		"ExecStart={ path=/usr/local/bin/morzer ; argv[]=/usr/local/bin/morzer apply --output-path=/tmp/result ; ignore_errors=no ; start_time=[n/a] ; stop_time=[n/a] ; pid=0 ; code=(null) ; status=0/0 }\n")
	paths, err := s.UnitsManagerPaths(context.Background(), "demo")
	if err != nil {
		t.Fatalf("UnitsManagerPaths: %v", err)
	}
	if slices.Contains(paths, "/tmp/result") {
		t.Errorf("paths = %v; an argument was read as a binary", paths)
	}
}

// An answer cut short cannot show that every command was looked at.
func TestUnitsManagerPathsRefusesAnAnswerCutShort(t *testing.T) {
	s, runner, dir := newSupervisor(t)
	if err := os.WriteFile(filepath.Join(dir, "demo.service"),
		[]byte("[Service]\nExecStart=/usr/local/bin/morzer apply --startup\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner.On("show demo.service", exec.Result{Stdout: "ExecStart={ path=/usr/local/bin/morzer ; argv[]=/usr/local/bin/morzer", Truncated: true})
	if paths, err := s.UnitsManagerPaths(context.Background(), "demo"); err == nil {
		t.Errorf("paths = %v; a truncated answer was taken as the whole", paths)
	}
}

// A user installation's units belong to the user's own manager (RFC 0023 row
// 26): written where it reads them, driven with `--user`, wanted by the target
// a user manager starts, and ordered only against units it has. Each service
// carries the data home that resolves the installation it was written for
// (.telltale/logs/quadlet-adapter.md, U3 and U6).
func TestAUserScopeDrivesTheUsersOwnManager(t *testing.T) {
	dir := t.TempDir()
	runner := fakes.NewScripted()
	s := systemd.New(runner,
		systemd.WithUserScope(dir, "XDG_DATA_HOME=/home/u/.local/share"),
		systemd.WithSystemctl("/usr/bin/systemctl"))

	units, err := s.Units(ports.UnitParams{
		Product: "demo", ManagerPath: "/home/u/.local/bin/morzer",
		ConfigPath:  "/home/u/.local/share/morzer/etc/demo/installation.yaml",
		UpdateTimer: true, FleetTimer: true, SyncTimer: true, DoctorTimer: true,
		MetricsDir: "/home/u/metrics", EngineUnit: "docker.service",
	})
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	ctx := context.Background()
	if err := s.InstallUnits(ctx, units, ports.EnableAll); err != nil {
		t.Fatalf("InstallUnits: %v", err)
	}
	if _, err := s.Status(ctx, "demo.service"); err != nil {
		t.Fatalf("Status: %v", err)
	}
	if err := s.RemoveUnits(ctx, []string{"demo-update.timer"}); err != nil {
		t.Fatalf("RemoveUnits: %v", err)
	}

	calls := runner.Calls()
	if len(calls) == 0 {
		t.Fatal("nothing ran")
	}
	for _, c := range calls {
		if len(c.Argv) < 2 || c.Argv[1] != "--user" {
			t.Errorf("`%s` drives the system's manager", strings.Join(c.Argv, " "))
		}
	}

	services := 0
	for _, u := range units {
		body := string(u.Contents)
		if _, err := os.Stat(filepath.Join(dir, u.Name)); err != nil && u.Name != "demo-update.timer" {
			t.Errorf("%s is not in the user's unit directory: %v", u.Name, err)
		}
		if strings.Contains(body, "network-online.target") {
			t.Errorf("%s orders against a target only the system's manager has:\n%s", u.Name, body)
		}
		if strings.HasSuffix(u.Name, ".service") {
			services++
			if !strings.Contains(body, "[Service]\nEnvironment=\"XDG_DATA_HOME=/home/u/.local/share\"\n") {
				t.Errorf("%s does not carry the data home:\n%s", u.Name, body)
			}
		}
	}
	if services != 7 {
		t.Errorf("rendered %d services, want 7", services)
	}
	main := string(units[0].Contents)
	for _, want := range []string{"After=docker.service\n", "Requires=docker.service\n", "WantedBy=default.target\n"} {
		if !strings.Contains(main, want) {
			t.Errorf("the product unit lacks %q:\n%s", want, main)
		}
	}
}

// TestTheUnitsWaitOnlyForTheEngineTheRuntimeNames. The product unit and the
// backup service require the runtime's engine and start after it, and the
// runtime names it. `Requires=` alone starts the engine beside the backup, not
// before it, so a backup the timer started while the engine was down could run
// before the engine answered. A runtime with no engine, such as rootless Podman, names
// none, and a unit that still required one would never start (RFC 0023
// row 14). Compose names docker.service, and its units render as they always
// have.
func TestTheUnitsWaitOnlyForTheEngineTheRuntimeNames(t *testing.T) {
	header := func(t *testing.T, units []ports.Unit, name string) string {
		t.Helper()
		for _, u := range units {
			if u.Name == name {
				body := string(u.Contents)
				head, _, _ := strings.Cut(body, "\n[Service]")
				return head
			}
		}
		t.Fatalf("no unit %s", name)
		return ""
	}
	params := systemd.UnitParams{Product: "demo", ManagerPath: "/usr/local/bin/morzer"}

	withEngine := params
	withEngine.EngineUnit = "docker.service"
	units, err := systemd.BuildUnits(withEngine)
	if err != nil {
		t.Fatalf("BuildUnits: %v", err)
	}
	if got, want := header(t, units, "demo.service"), "[Unit]\nDescription=demo (managed by morzer)\n"+
		"Documentation=man:demo(1)\nAfter=network-online.target docker.service\n"+
		"Wants=network-online.target\nRequires=docker.service\n"; got != want {
		t.Errorf("the product unit's header changed:\n got %q\nwant %q", got, want)
	}
	if got, want := header(t, units, "demo-backup.service"),
		"[Unit]\nDescription=demo backup\nAfter=demo.service docker.service\nRequires=docker.service\n"; got != want {
		t.Errorf("the backup service does not wait for the engine it requires:\n got %q\nwant %q", got, want)
	}

	units, err = systemd.BuildUnits(params)
	if err != nil {
		t.Fatalf("BuildUnits: %v", err)
	}
	if got, want := header(t, units, "demo.service"), "[Unit]\nDescription=demo (managed by morzer)\n"+
		"Documentation=man:demo(1)\nAfter=network-online.target\nWants=network-online.target\n"; got != want {
		t.Errorf("with no engine, the product unit's header is:\n got %q\nwant %q", got, want)
	}
	if got, want := header(t, units, "demo-backup.service"),
		"[Unit]\nDescription=demo backup\nAfter=demo.service\n"; got != want {
		t.Errorf("with no engine, the backup service's header is:\n got %q\nwant %q", got, want)
	}

	user := systemd.New(fakes.NewScripted(), systemd.WithUserScope(t.TempDir(), "XDG_DATA_HOME=/home/u/.local/share"))
	units, err = user.Units(ports.UnitParams{Product: "demo", ManagerPath: "/home/u/.local/bin/morzer"})
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	if got, want := header(t, units, "demo.service"),
		"[Unit]\nDescription=demo (managed by morzer)\nDocumentation=man:demo(1)\n"; got != want {
		t.Errorf("with no engine, the user's product unit's header is:\n got %q\nwant %q", got, want)
	}
}

// A path systemd would split or expand reaches it as one word it reads back
// unchanged: a home with a space, a `%` it would take for a specifier, a `$`
// for a variable, and in an argument a quote or a backslash, which systemd
// refuses in a command's path. The binary check reads the same path back, from
// the files and from systemd's own answer. An ordinary path is written as it
// stands, so a system installation's units are what they were.
func TestUnitPathsReachSystemdAsOneWordEach(t *testing.T) {
	odd := `/home/a b/50%/$HOME/q"uo't\e`
	manager := `/home/a b/50%/$HOME/bin/morzer`
	config := filepath.Join(odd, "share", "morzer", "etc", "demo", "installation.yaml")
	dir := t.TempDir()
	s := systemd.New(nil, systemd.WithUserScope(dir, "XDG_DATA_HOME="+odd+"/share"))
	units, err := s.Units(ports.UnitParams{
		Product: "demo", ManagerPath: manager, ConfigPath: config,
		UpdateTimer: true, DoctorTimer: true,
	})
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	for _, u := range units {
		if err := os.WriteFile(filepath.Join(dir, u.Name), u.Contents, 0o600); err != nil {
			t.Fatal(err)
		}
		for line := range strings.Lines(string(u.Contents)) {
			line = strings.TrimSuffix(line, "\n")
			if value, ok := strings.CutPrefix(line, "Environment="); ok &&
				value != `"XDG_DATA_HOME=/home/a b/50%%/$HOME/q\"uo't\\e/share"` {
				t.Errorf("%s: Environment=%s", u.Name, value)
			}
			key, value, _ := strings.Cut(line, "=")
			if !strings.HasPrefix(key, "Exec") {
				continue
			}
			// systemd expands a variable in an argument, never in the
			// command's path.
			if !strings.Contains(value, `/$HOME/bin/morzer" `) || !strings.Contains(value, "/$$HOME/q") {
				t.Errorf("%s: a `$` is not written as systemd reads it: %s", u.Name, line)
			}
			words := systemd.ExecWords(value)
			if words[0] != manager || !slices.Equal(words[len(words)-2:], []string{"--config", config}) {
				t.Errorf("%s: %s reads back as %q", u.Name, line, words)
			}
		}
	}
	paths, err := s.UnitsManagerPaths(context.Background(), "demo")
	if err != nil || !slices.Equal(paths, []string{manager}) {
		t.Errorf("the units' binary reads back as %q, %v; want %q", paths, err, manager)
	}

	asked, runner, askedDir := newSupervisor(t)
	if err := os.WriteFile(filepath.Join(askedDir, "demo.service"), []byte("[Service]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runner.OnOutput("show demo.service",
		"ExecStart={ path=/home/a b/bin/morzer ; argv[]=/home/a b/bin/morzer apply ; ignore_errors=no }\n")
	if paths, err := asked.UnitsManagerPaths(context.Background(), "demo"); err != nil ||
		!slices.Contains(paths, "/home/a b/bin/morzer") {
		t.Errorf("systemd's answer reads back as %q, %v", paths, err)
	}

	for _, refused := range []string{`/opt/q"uo/morzer`, `/opt/it's/morzer`, `/opt/b\s/morzer`, "/opt/l\nf/morzer"} {
		if _, err := s.Units(ports.UnitParams{Product: "demo", ManagerPath: refused}); !errors.Is(err, domain.ErrPreflight) {
			t.Errorf("a manager at %q was written into a command systemd refuses: %v", refused, err)
		}
	}

	plain, err := systemd.New(nil).Units(ports.UnitParams{
		Product: "demo", ManagerPath: "/usr/local/bin/morzer", ConfigPath: "/etc/demo/installation.yaml",
	})
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	if want := "ExecStart=/usr/local/bin/morzer apply --startup --plain --log-format json " +
		"--config /etc/demo/installation.yaml\n"; !strings.Contains(string(plain[0].Contents), want) {
		t.Errorf("an ordinary path is not written as it stands:\n%s", plain[0].Contents)
	}
}

// A calendar timer's delay is a stable offset per machine, never more than a
// third of its schedule's period: a random one longer than the period slips
// runs and drops most of them (.telltale/logs/timer-delay.md, step 0). The update timer
// keeps RFC 0016's 1800 seconds whatever its schedule.
func TestACalendarTimersDelayFitsItsSchedule(t *testing.T) {
	five := 5 * time.Minute
	units, err := systemd.BuildUnits(systemd.UnitParams{
		Product: "demo", ManagerPath: "/usr/local/bin/morzer",
		FleetTimer: true, FleetSchedule: "*:0/5", FleetPeriod: five,
		BackupSchedule: "*:0/5", BackupPeriod: five,
		DoctorTimer: true, DoctorSchedule: "*:0/5", DoctorPeriod: five,
		UpdateTimer: true, UpdateSchedule: "*:0/5",
	})
	if err != nil {
		t.Fatalf("BuildUnits: %v", err)
	}
	byName := map[string]string{}
	for _, u := range units {
		byName[u.Name] = string(u.Contents)
	}
	for name, delay := range map[string]string{
		systemd.FleetTimerUnitName("demo"):  "RandomizedDelaySec=100\n",
		systemd.BackupTimerUnitName("demo"): "RandomizedDelaySec=100\n",
		systemd.DoctorTimerUnitName("demo"): "RandomizedDelaySec=100\n",
		systemd.UpdateTimerUnitName("demo"): "RandomizedDelaySec=1800\n",
	} {
		timer := byName[name]
		if !strings.Contains(timer, delay+"FixedRandomDelay=yes\n") {
			t.Errorf("%s has no %qFixedRandomDelay=yes:\n%s", name, delay, timer)
		}
	}
}

// With no period, from an empty schedule or one that could not be measured,
// each timer keeps its own maximum.
func TestACalendarTimerWithNoPeriodKeepsItsMaximum(t *testing.T) {
	units, err := systemd.BuildUnits(systemd.UnitParams{
		Product: "demo", ManagerPath: "/usr/local/bin/morzer", FleetTimer: true, DoctorTimer: true,
	})
	if err != nil {
		t.Fatalf("BuildUnits: %v", err)
	}
	for _, u := range units {
		want := map[string]string{
			systemd.FleetTimerUnitName("demo"):  "RandomizedDelaySec=900\nFixedRandomDelay=yes\n",
			systemd.BackupTimerUnitName("demo"): "RandomizedDelaySec=900\nFixedRandomDelay=yes\n",
			systemd.DoctorTimerUnitName("demo"): "RandomizedDelaySec=1800\nFixedRandomDelay=yes\n",
		}[u.Name]
		if want != "" && !strings.Contains(string(u.Contents), want) {
			t.Errorf("%s has no %q:\n%s", u.Name, want, u.Contents)
		}
	}
}

// The period is systemd's own reading of the schedule, from the UTC elapses it
// prints, the "(in UTC)" lines or, where the local zone is UTC, the elapses
// themselves (systemd 261).
func TestSchedulePeriodIsTheShortestGapSystemdGives(t *testing.T) {
	for name, tc := range map[string]struct {
		expr, out string
		want      time.Duration
	}{
		"local zone UTC": {"*:0/5", "  Original form: *:0/5\n" +
			"Normalized form: *-*-* *:00/5:00\n" +
			"    Next elapse: Tue 2026-12-01 12:00:00 UTC\n       From now: 1min 45s left\n" +
			"   Iteration #2: Tue 2026-12-01 12:05:00 UTC\n       From now: 6min left\n", 5 * time.Minute},
		"another local zone, irregular gaps": {"Mon,Fri *-*-* 03:00", "  Original form: Mon,Fri *-*-* 03:00\n" +
			"    Next elapse: Fri 2026-12-04 03:00:00 MSK\n       (in UTC): Fri 2026-12-04 00:00:00 UTC\n" +
			"   Iteration #2: Mon 2026-12-07 03:00:00 MSK\n       (in UTC): Mon 2026-12-07 00:00:00 UTC\n" +
			"   Iteration #3: Fri 2026-12-11 03:00:00 MSK\n       (in UTC): Fri 2026-12-11 00:00:00 UTC\n", 72 * time.Hour},
		"monthly, across February": {"*-*-01 00:00", "" +
			"    Next elapse: Fri 2027-01-01 00:00:00 UTC\n" +
			"   Iteration #2: Mon 2027-02-01 00:00:00 UTC\n" +
			"   Iteration #3: Mon 2027-03-01 00:00:00 UTC\n", 28 * 24 * time.Hour},
		"never again": {"2020-01-01 00:00", "  Original form: 2020-01-01 00:00\n    Next elapse: never\n", 0},
		"an older systemd's label": {"*:0/10", "" +
			"    Next elapse: Tue 2026-12-01 12:00:00 UTC\n" +
			"       Iter. #2: Tue 2026-12-01 12:10:00 UTC\n" +
			"       Iter. #3: Tue 2026-12-01 12:20:00 UTC\n", 10 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			s, runner, _ := newSupervisor(t)
			runner.OnOutput("calendar --iterations=20 -- "+tc.expr, tc.out)
			got, err := s.SchedulePeriod(context.Background(), tc.expr)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("period = %s, want %s", got, tc.want)
			}
		})
	}
}

// A host without systemd-analyze, and an empty schedule, have no period; a
// schedule it refuses is an error the caller reads as none.
func TestSchedulePeriodWithNothingToAsk(t *testing.T) {
	ctx := context.Background()
	s, runner, _ := newSupervisor(t)
	if got, err := s.SchedulePeriod(ctx, " "); err != nil || got != 0 {
		t.Errorf("empty schedule = %s, %v", got, err)
	}
	runner.OnExit("calendar", 1, "Failed to parse calendar specification")
	if _, err := s.SchedulePeriod(ctx, "bogus"); err == nil {
		t.Error("a schedule systemd refused had a period")
	}
	runner.LookErr = errors.New("not installed")
	if got, err := s.SchedulePeriod(ctx, "*:0/5"); err != nil || got != 0 {
		t.Errorf("without systemd-analyze = %s, %v", got, err)
	}
}

// The periods reach the rendering through the supervisor's Units, the seam the
// lifecycle uses, as well as through BuildUnits.
func TestUnitsPassesEachTimersPeriodOn(t *testing.T) {
	s, _, _ := newSupervisor(t)
	units, err := s.Units(ports.UnitParams{
		Product: "demo", ManagerPath: "/usr/local/bin/morzer",
		BackupPeriod: 3 * time.Minute, FleetTimer: true, FleetPeriod: 6 * time.Minute,
		DoctorTimer: true, DoctorPeriod: 9 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		systemd.BackupTimerUnitName("demo"): "RandomizedDelaySec=60\n",
		systemd.FleetTimerUnitName("demo"):  "RandomizedDelaySec=120\n",
		systemd.DoctorTimerUnitName("demo"): "RandomizedDelaySec=180\n",
	}
	matched := 0
	for _, u := range units {
		line, ok := want[u.Name]
		if !ok {
			continue
		}
		matched++
		if !strings.Contains(string(u.Contents), line) {
			t.Errorf("%s did not get its own period, want %q:\n%s", u.Name, line, u.Contents)
		}
	}
	if matched != len(want) {
		t.Errorf("rendered %d of the %d timers", matched, len(want))
	}
}

// The fleet timer runs every interval in place of its calendar when it has one
// (RFC 0070 decision 4): monotonic, as the sync timer runs, with a third of
// the interval as its spread and a publish soon after boot, and never both.
func TestTheFleetTimerRunsOnAnIntervalInPlaceOfItsCalendar(t *testing.T) {
	timer := func(p systemd.UnitParams) string {
		t.Helper()
		units, err := systemd.BuildUnits(p)
		if err != nil {
			t.Fatalf("BuildUnits: %v", err)
		}
		for _, u := range units {
			if u.Name == systemd.FleetTimerUnitName("demo") {
				if !u.Enable {
					t.Error("the fleet timer is not enabled")
				}
				return string(u.Contents)
			}
		}
		t.Fatal("no fleet timer")
		return ""
	}
	base := systemd.UnitParams{Product: "demo", ManagerPath: "/usr/local/bin/morzer", FleetTimer: true, FleetSchedule: "hourly"}

	every := base
	every.FleetInterval = 15 * time.Minute
	got := timer(every)
	for _, line := range []string{"OnBootSec=2min\n", "OnUnitActiveSec=900\n", "RandomizedDelaySec=300\n"} {
		if !strings.Contains(got, line) {
			t.Errorf("the fleet timer on an interval has no %q:\n%s", line, got)
		}
	}
	for _, line := range []string{"OnCalendar=", "Persistent="} {
		if strings.Contains(got, line) {
			t.Errorf("the fleet timer on an interval keeps its calendar's %q:\n%s", line, got)
		}
	}

	got = timer(base)
	if !strings.Contains(got, "OnCalendar=hourly\n") || strings.Contains(got, "OnUnitActiveSec=") {
		t.Errorf("the fleet timer with no interval left its calendar:\n%s", got)
	}
}

// TestTheUnitsThatRunOperationsAreTheOOMKillersLastChoice. A manager killed
// with SIGKILL leaves the operation it was running unfinished, and on a small
// host it was the OOM killer's likeliest victim, beside a dockerd at -500 (#574).
// The units that run an operation set -500 in the system's manager; doctor and
// metrics only read, and a user's manager cannot lower a score, so neither sets
// one.
func TestTheUnitsThatRunOperationsAreTheOOMKillersLastChoice(t *testing.T) {
	params := ports.UnitParams{
		Product: "demo", ManagerPath: "/usr/local/bin/morzer",
		UpdateTimer: true, FleetTimer: true, SyncTimer: true, DoctorTimer: true,
		MetricsDir: "/var/lib/metrics", EngineUnit: "docker.service",
	}
	operations := map[string]bool{
		"demo.service": true, "demo-backup.service": true, "demo-update.service": true,
		"demo-fleet.service": true, "demo-sync.service": true,
	}

	units, err := systemd.New(fakes.NewScripted()).Units(params)
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	for _, u := range units {
		set := strings.Contains(string(u.Contents), "OOMScoreAdjust=")
		switch {
		case operations[u.Name] && !strings.Contains(string(u.Contents), "\nOOMScoreAdjust=-500\n"):
			t.Errorf("%s runs operations and is not protected:\n%s", u.Name, u.Contents)
		case !operations[u.Name] && set:
			t.Errorf("%s runs no operation and sets a score:\n%s", u.Name, u.Contents)
		}
		delete(operations, u.Name)
	}
	if len(operations) > 0 {
		t.Errorf("rendered none of %v", operations)
	}

	user, err := systemd.New(fakes.NewScripted(), systemd.WithUserScope(t.TempDir())).Units(params)
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	for _, u := range user {
		if strings.Contains(string(u.Contents), "OOMScoreAdjust=") {
			t.Errorf("%s asks a user's manager for a score it cannot set:\n%s", u.Name, u.Contents)
		}
	}
}

// doctor compares what InstalledUnit reads with what Units renders (#580), so
// it has to read back the bytes InstallUnits wrote, and say plainly when a
// unit has no file.
func TestInstalledUnitReadsBackWhatInstallUnitsWrote(t *testing.T) {
	s, _, _ := newSupervisor(t)
	units := []ports.Unit{
		{Name: "demo.service", Contents: []byte("[Unit]\nDescription=demo\n"), Enable: true},
		{Name: "demo-backup.timer", Contents: []byte("[Timer]\nOnCalendar=daily\n"), Enable: true},
	}
	if err := s.InstallUnits(context.Background(), units, ports.EnableAll); err != nil {
		t.Fatalf("InstallUnits: %v", err)
	}
	for _, u := range units {
		got, present, err := s.InstalledUnit(u.Name)
		if err != nil || !present || string(got) != string(u.Contents) {
			t.Errorf("%s read back as %q, present %v, err %v; want %q", u.Name, got, present, err, u.Contents)
		}
	}
	if _, present, err := s.InstalledUnit("demo-update.timer"); err != nil || present {
		t.Errorf("a unit never written read as present %v, err %v", present, err)
	}
	if _, _, err := s.InstalledUnit("../demo.service"); err == nil {
		t.Error("a name outside the unit directory was read")
	}
}
