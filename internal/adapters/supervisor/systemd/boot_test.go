package systemd_test

import (
	"context"
	"errors"
	"flag"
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

var update = flag.Bool("update", false, "rewrite the golden files")

// bootParams is an installation whose applied release declares four boot
// steps, the two stages interleaved in the list, one of them under a path
// systemd would split or expand and with arguments it would read as quotes, a
// variable and a specifier.
func bootParams() ports.UnitParams {
	return ports.UnitParams{
		Product: "demo", ManagerPath: "/usr/local/bin/morzer", ConfigPath: "/etc/demo/installation.yaml",
		EngineUnit:     "docker.service",
		BootStopMarker: "/var/lib/demo/boot/stopped",
		BootSteps: []ports.BootStep{
			{
				Name: "killswitch", Stage: domain.BootBeforeNetwork,
				Dir: "/opt/demo/releases/1.4.0", Command: []string{"hooks/boot-killswitch"},
				Undo:    []string{"hooks/boot-killswitch", "--undo"},
				Timeout: 10 * time.Second, EnvFile: "/var/lib/demo/boot/killswitch.env",
			},
			{
				Name: "modules", Stage: domain.BootBeforeServices,
				Dir:     "/srv/a b/50%/$HOME/releases/1.4.0",
				Command: []string{"hooks/load-modules", "--wait", `it's "$HOME" at 50%`},
				Undo:    []string{"hooks/load-modules", "--unload", `it's "$HOME" at 50%`, ";"},
				Timeout: 1500 * time.Millisecond, EnvFile: "/srv/a b/50%/$HOME/boot/modules.env",
			},
			{
				Name: "rules", Stage: domain.BootBeforeNetwork,
				Dir: "/opt/demo/releases/1.4.0", Command: []string{"hooks/boot-rules"},
				Timeout: 30 * time.Second, EnvFile: "/var/lib/demo/boot/rules.env",
			},
			{
				Name: "sysctl", Stage: domain.BootBeforeServices,
				Dir: "/opt/demo/releases/1.4.0", Command: []string{"hooks/sysctl"},
				Timeout: 2 * time.Minute, EnvFile: "/var/lib/demo/boot/sysctl.env",
			},
		},
	}
}

// renderedSteps renders bootParams and fails unless all four steps came out,
// so a test that walks them cannot pass by walking none.
func renderedSteps(t *testing.T, s *systemd.Supervisor) []ports.Unit {
	t.Helper()
	units, err := s.Units(bootParams())
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	if n := len(stepUnits(units)); n != len(bootParams().BootSteps) {
		t.Fatalf("%d step units rendered, want %d", n, len(bootParams().BootSteps))
	}
	return units
}

// stepUnits is the boot step units among units, by name.
func stepUnits(units []ports.Unit) map[string]ports.Unit {
	out := map[string]ports.Unit{}
	for _, u := range units {
		if strings.Contains(u.Name, ".boot-") {
			out[u.Name] = u
		}
	}
	return out
}

// Each step's unit is pinned whole (RFC 0075 §5.2): its stage's ordering, the
// list order as an After= chain within the stage and never across it, the stop
// marker's condition, the release's own directory, the environment file, exit
// 2 as success, both timeouts and the signal a stop timeout sends.
func TestEachBootStepRendersAsItsGoldenFile(t *testing.T) {
	units, err := systemd.New(nil).Units(bootParams())
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	steps := stepUnits(units)
	names := make([]string, 0, len(steps))
	for name, u := range steps {
		names = append(names, name)
		if !u.Enable {
			t.Errorf("%s is not enabled, so it would never run at boot", name)
		}
		path := filepath.Join("testdata", name)
		if *update {
			if err := os.WriteFile(path, u.Contents, 0o600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("missing golden file; run `go test ./internal/adapters/supervisor/systemd -run Golden -update`: %v", err)
		}
		if string(u.Contents) != string(want) {
			t.Errorf("%s changed; review the diff and re-run with -update\n got:\n%s\nwant:\n%s", path, u.Contents, want)
		}
	}
	slices.Sort(names)
	if want := []string{
		"demo.boot-killswitch.service", "demo.boot-modules.service",
		"demo.boot-rules.service", "demo.boot-sysctl.service",
	}; !slices.Equal(names, want) {
		t.Errorf("the step units are %q, want %q", names, want)
	}
}

// Both timeouts are the step's, so a step that ignores SIGTERM, and its stop,
// are bounded by it rather than by the host's DefaultTimeoutStopSec (decisions
// 7 and 39). A stop timeout ends it with SIGKILL whatever failure mode the
// host's drop-ins set: Fedora's service.d sets abort, which outranks the unit
// and sends WatchdogSignal (.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075.md). Whole seconds rounded up, so
// nothing renders 0, which systemd reads as no timeout at all.
func TestABootStepIsBoundedByItsTimeoutAtStartAndAtStop(t *testing.T) {
	units, err := systemd.New(nil).Units(bootParams())
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	for name, seconds := range map[string]string{
		"demo.boot-killswitch.service": "10", "demo.boot-modules.service": "2",
		"demo.boot-rules.service": "30", "demo.boot-sysctl.service": "120",
	} {
		t.Run(name, func(t *testing.T) {
			unit := string(stepUnits(units)[name].Contents)
			for _, line := range []string{"TimeoutStartSec=" + seconds, "TimeoutStopSec=" + seconds, "WatchdogSignal=SIGKILL"} {
				if !strings.Contains(unit, "\n"+line+"\n") {
					t.Errorf("%s does not carry %s:\n%s", name, line, unit)
				}
			}
			if strings.Contains(unit, "FailureMode") {
				t.Errorf("%s carries a failure mode a drop-in would override:\n%s", name, unit)
			}
		})
	}

	for _, timeout := range []time.Duration{0, -time.Second} {
		t.Run("timeout "+timeout.String(), func(t *testing.T) {
			p := bootParams()
			p.BootSteps[0].Timeout = timeout
			if _, err := systemd.New(nil).Units(p); !errors.Is(err, domain.ErrInternal) {
				t.Errorf("a timeout of %s was rendered, which systemd reads as none: %v", timeout, err)
			}
		})
	}
}

// A before-services step waits for the engine the runtime names, and for the
// network alone under a runtime that names none, as the product's own unit
// does.
func TestABeforeServicesStepWaitsOnlyForTheEngineTheRuntimeNames(t *testing.T) {
	p := bootParams()
	p.EngineUnit = ""
	units, err := systemd.New(nil).Units(p)
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	for name, after := range map[string]string{
		"demo.boot-modules.service": "After=network-online.target\n",
		"demo.boot-sysctl.service":  "After=network-online.target demo.boot-modules.service\n",
	} {
		t.Run(name, func(t *testing.T) {
			if unit := string(stepUnits(units)[name].Contents); !strings.Contains(unit, "\n"+after) {
				t.Errorf("%s does not carry %q:\n%s", name, after, unit)
			}
		})
	}
}

// A step's arguments reach its command as the release declares them. An empty
// one stays an argument, and so does a lone semicolon, which systemd reads
// bare as the end of one command and the start of the next (.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075.md,
// review of PR #568).
func TestABootStepsArgumentsReadBackAsDeclared(t *testing.T) {
	p := bootParams()
	p.BootSteps[1].Command = []string{"hooks/load-modules", "", ";", "--wait", `it's "$HOME" at 50%`, ""}
	units, err := systemd.New(nil).Units(p)
	if err != nil {
		t.Fatalf("Units: %v", err)
	}
	want := append([]string{"/srv/a b/50%/$HOME/releases/1.4.0/hooks/load-modules"}, p.BootSteps[1].Command[1:]...)
	var exec string
	for line := range strings.Lines(string(stepUnits(units)["demo.boot-modules.service"].Contents)) {
		if value, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "ExecStart="); ok {
			exec = value
		}
	}
	if got := systemd.ExecWords(exec); !slices.Equal(got, want) {
		t.Errorf("ExecStart=%s reads back as %q, want %q", exec, got, want)
	}
	if slices.Contains(strings.Fields(exec), ";") {
		t.Errorf("ExecStart=%s carries a lone semicolon, which systemd reads as a second command", exec)
	}
}

// A step's undo is its unit's ExecStopPost=, which systemd runs after a start
// that failed or timed out as well as on a stop, read back word for word as
// declared (decision 13). A step with none has no such line.
func TestABootStepsUndoReadsBackAsDeclared(t *testing.T) {
	units := stepUnits(renderedSteps(t, systemd.New(nil)))
	execs := func(unit string) []string {
		var out []string
		for line := range strings.Lines(string(units[unit].Contents)) {
			if value, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "ExecStopPost="); ok {
				out = append(out, value)
			}
		}
		return out
	}
	got := execs("demo.boot-modules.service")
	want := append([]string{"/srv/a b/50%/$HOME/releases/1.4.0/hooks/load-modules"}, bootParams().BootSteps[1].Undo[1:]...)
	if len(got) != 1 || !slices.Equal(systemd.ExecWords(got[0]), want) {
		t.Errorf("ExecStopPost= is %q, want one line reading back as %q", got, want)
	}
	if got := execs("demo.boot-rules.service"); len(got) != 0 {
		t.Errorf("a step with no undo renders ExecStopPost=%q", got)
	}
}

// A before-network step is wanted, never required, by what follows it, so it
// can never hold boot (decisions 17 and 39); several at one stage are chained
// by After= alone, so one that fails does not skip the next (decision 6).
func TestNothingRequiresABootStep(t *testing.T) {
	for _, u := range renderedSteps(t, systemd.New(nil)) {
		for line := range strings.Lines(string(u.Contents)) {
			if strings.HasPrefix(line, "Requires=") && (strings.Contains(line, ".boot-") || strings.Contains(u.Name, ".boot-")) {
				t.Errorf("%s: %s", u.Name, strings.TrimSpace(line))
			}
			if strings.HasPrefix(line, "Requisite=") || strings.HasPrefix(line, "BindsTo=") {
				t.Errorf("%s: %s", u.Name, strings.TrimSpace(line))
			}
		}
	}
}

// What a step's unit is computed from is checked where it is written, for a
// caller that has not been written yet: a name that is not one systemd unit
// or would collide, a stage this manager does not know, a timeout it cannot
// bound, a path that is not one absolute line, a command outside the release.
func TestABootStepThatCannotBeRenderedIsRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*ports.UnitParams)
		want error
	}{
		"an empty name":              {func(p *ports.UnitParams) { p.BootSteps[0].Name = "" }, domain.ErrInternal},
		"an uppercase name":          {func(p *ports.UnitParams) { p.BootSteps[0].Name = "Kill" }, domain.ErrInternal},
		"a dotted name":              {func(p *ports.UnitParams) { p.BootSteps[0].Name = "a.b" }, domain.ErrInternal},
		"a name with a slash":        {func(p *ports.UnitParams) { p.BootSteps[0].Name = "a/b" }, domain.ErrInternal},
		"two steps of one name":      {func(p *ports.UnitParams) { p.BootSteps[2].Name = "killswitch" }, domain.ErrInternal},
		"a stage it does not know":   {func(p *ports.UnitParams) { p.BootSteps[0].Stage = "after-services" }, domain.ErrInternal},
		"no stage":                   {func(p *ports.UnitParams) { p.BootSteps[0].Stage = "" }, domain.ErrInternal},
		"no command":                 {func(p *ports.UnitParams) { p.BootSteps[0].Command = nil }, domain.ErrInternal},
		"an absolute command":        {func(p *ports.UnitParams) { p.BootSteps[0].Command = []string{"/bin/sh"} }, domain.ErrInternal},
		"a command outside":          {func(p *ports.UnitParams) { p.BootSteps[0].Command = []string{"../../bin/sh"} }, domain.ErrInternal},
		"a relative directory":       {func(p *ports.UnitParams) { p.BootSteps[0].Dir = "releases/1.4.0" }, domain.ErrInternal},
		"a directory of two lines":   {func(p *ports.UnitParams) { p.BootSteps[0].Dir = "/opt/demo\nExecStartPre=/x" }, domain.ErrInternal},
		"a relative env file":        {func(p *ports.UnitParams) { p.BootSteps[0].EnvFile = "killswitch.env" }, domain.ErrInternal},
		"an env file of two lines":   {func(p *ports.UnitParams) { p.BootSteps[0].EnvFile = "/var/lib/demo/k.env\rUser=x" }, domain.ErrInternal},
		"no stop marker":             {func(p *ports.UnitParams) { p.BootStopMarker = "" }, domain.ErrInternal},
		"a relative stop marker":     {func(p *ports.UnitParams) { p.BootStopMarker = "stopped" }, domain.ErrInternal},
		"a stop marker of two lines": {func(p *ports.UnitParams) { p.BootStopMarker = "/var/lib/demo/stopped\nX=y" }, domain.ErrInternal},
		"a command with a quote":     {func(p *ports.UnitParams) { p.BootSteps[0].Command = []string{"hooks/it's"} }, domain.ErrPreflight},
		"a command with a backslash": {func(p *ports.UnitParams) { p.BootSteps[0].Command = []string{`hooks/a\b`} }, domain.ErrPreflight},
		"an argument with a NUL":     {func(p *ports.UnitParams) { p.BootSteps[1].Command[2] = "a\x00b" }, domain.ErrPreflight},
		"an absolute undo":           {func(p *ports.UnitParams) { p.BootSteps[0].Undo = []string{"/bin/sh"} }, domain.ErrInternal},
		"an undo outside":            {func(p *ports.UnitParams) { p.BootSteps[0].Undo = []string{"../../bin/sh"} }, domain.ErrInternal},
		"an empty undo":              {func(p *ports.UnitParams) { p.BootSteps[0].Undo = []string{} }, domain.ErrInternal},
		"an undo with a quote":       {func(p *ports.UnitParams) { p.BootSteps[0].Undo = []string{"hooks/it's"} }, domain.ErrPreflight},
		"an undo argument with NUL":  {func(p *ports.UnitParams) { p.BootSteps[1].Undo[2] = "a\x00b" }, domain.ErrPreflight},
		"an env file with a [":       {func(p *ports.UnitParams) { p.BootSteps[0].EnvFile = "/var/lib/demo/[ab].env" }, domain.ErrPreflight},
		"an env file with a *":       {func(p *ports.UnitParams) { p.BootSteps[0].EnvFile = "/var/lib/demo/*.env" }, domain.ErrPreflight},
		"an env file with a ?":       {func(p *ports.UnitParams) { p.BootSteps[0].EnvFile = "/var/lib/demo/k?.env" }, domain.ErrPreflight},
		"an env file with a \\":      {func(p *ports.UnitParams) { p.BootSteps[0].EnvFile = `/var/lib/demo/k\.env` }, domain.ErrPreflight},
	} {
		t.Run(name, func(t *testing.T) {
			p := bootParams()
			tc.edit(&p)
			if _, err := systemd.New(nil).Units(p); !errors.Is(err, tc.want) {
				t.Errorf("%s: got %v, want %v", name, err, tc.want)
			}
		})
	}
}

// A user installation's manager starts after the host's network, at login or
// with lingering, and runs as the user, so it has no stage to map a step to
// (decision 4). Its supervisor refuses rather than render a unit the user's
// manager would run at the wrong moment.
func TestAUserInstallationRendersNoBootStep(t *testing.T) {
	s := systemd.New(nil, systemd.WithUserScope(t.TempDir()))
	_, err := s.Units(bootParams())
	if !errors.Is(err, domain.ErrPreflight) || !strings.Contains(err.Error(), "killswitch") {
		t.Errorf("a user installation rendered boot steps: %v", err)
	}
	if _, err := s.Units(ports.UnitParams{Product: "demo", ManagerPath: "/usr/local/bin/morzer"}); err != nil {
		t.Errorf("a user installation with no step was refused: %v", err)
	}
}

// Adding steps changes no other unit, and a release with none renders exactly
// the set it rendered before boot steps existed.
func TestBootStepsLeaveTheOtherUnitsAsTheyWere(t *testing.T) {
	with := renderedSteps(t, systemd.New(nil))
	plain := bootParams()
	plain.BootSteps, plain.BootStopMarker = nil, ""
	without, err := systemd.New(nil).Units(plain)
	if err != nil {
		t.Fatal(err)
	}
	if len(stepUnits(without)) != 0 {
		t.Errorf("a release with no step rendered %d step units", len(stepUnits(without)))
	}
	if got := len(with) - len(stepUnits(with)); got != len(without) {
		t.Fatalf("%d other units with steps, %d without", got, len(without))
	}
	for i, u := range without {
		if with[i].Name != u.Name || string(with[i].Contents) != string(u.Contents) {
			t.Errorf("%s differs once the release declares steps", u.Name)
		}
	}
}

// installations app, app-boot and app-boot-x on one machine: #545's
// `<product>-boot-<step>` would make app's step `backup` app-boot's backup unit
// and its step `x` app-boot-x's boot job. The dotted name cannot be any
// installation's (decision 5), so listing by its prefix touches only app's.
// No natural fixture produces this, so it is built by hand.
func TestBootStepUnitsListsOnlyThisInstallationsSteps(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{
		"app.service", "app-backup.service", "app.boot-backup.service", "app.boot-x.service",
		"app-boot.service", "app-boot-backup.service", "app-boot.boot-x.service",
		"app-boot-x.service", "app-boot-x.boot-y.service",
		"app.boot-x.timer", "apple.boot-x.service",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A drop-in directory and enablement links are not units of their own.
	for _, sub := range []string{"app.boot-x.service.d", "sysinit.target.wants"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s := systemd.New(nil, systemd.WithUnitDir(dir))
	for product, want := range map[string][]string{
		"app":        {"app.boot-backup.service", "app.boot-x.service"},
		"app-boot":   {"app-boot.boot-x.service"},
		"app-boot-x": {"app-boot-x.boot-y.service"},
		"apps":       nil,
	} {
		t.Run(product, func(t *testing.T) {
			got, err := s.BootStepUnits(context.Background(), product)
			if err != nil || !slices.Equal(got, want) {
				t.Errorf("%s's step units are %q, %v; want %q", product, got, err, want)
			}
			for _, name := range got {
				if slices.Contains(systemd.UnitNames(product), name) {
					t.Errorf("%s is in %s's static set too", name, product)
				}
			}
		})
	}

	// Every name the renderer gives app's steps is one the listing finds.
	if name := systemd.BootStepUnitName("app", "backup"); name != "app.boot-backup.service" ||
		slices.Contains(systemd.UnitNames("app-boot"), name) {
		t.Errorf("app's step backup is %s", name)
	}
}

// A machine that has never had a unit written lists none, and a unit
// directory that cannot be read is an answer nobody has, not an empty one.
func TestBootStepUnitsReadsTheDiskOrSaysItCannot(t *testing.T) {
	missing := systemd.New(nil, systemd.WithUnitDir(filepath.Join(t.TempDir(), "absent")))
	if got, err := missing.BootStepUnits(context.Background(), "demo"); err != nil || got != nil {
		t.Errorf("a missing unit directory gives %q, %v", got, err)
	}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	broken := systemd.New(nil, systemd.WithUnitDir(file))
	if _, err := broken.BootStepUnits(context.Background(), "demo"); !errors.Is(err, domain.ErrInternal) {
		t.Errorf("an unreadable unit directory was read as empty: %v", err)
	}
}

// self-update reads every command a product's units run as a copy of the
// manager (RFC 0046 row 13). A step's command is the release's, so it must
// never be read as one (decision 29).
func TestUnitsManagerPathsNeverReportsABootStepsCommand(t *testing.T) {
	dir := t.TempDir()
	s := systemd.New(nil, systemd.WithUnitDir(dir))
	for _, u := range renderedSteps(t, s) {
		if err := os.WriteFile(filepath.Join(dir, u.Name), u.Contents, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.UnitsManagerPaths(context.Background(), "demo")
	if err != nil || !slices.Equal(got, []string{"/usr/local/bin/morzer"}) {
		t.Errorf("the units' binaries read back as %q, %v", got, err)
	}
}

// A step unit is enabled, so it runs at the next boot, and never started at
// install: a before-network kill switch started on a live host before its
// tunnel is up cuts every connection, an operator's SSH among them (decision
// 2). InstallUnits starts timers alone.
func TestABootStepUnitIsEnabledAndNeverStarted(t *testing.T) {
	s, runner, _ := newSupervisor(t)
	units := renderedSteps(t, s)
	if err := s.InstallUnits(context.Background(), units, ports.EnableAll); err != nil {
		t.Fatalf("InstallUnits: %v", err)
	}
	for name := range stepUnits(units) {
		if !runner.Ran("enable " + name) {
			t.Errorf("%s was not enabled:\n%s", name, runner.CommandLines())
		}
		if runner.Ran("start " + name) {
			t.Errorf("%s was started at install:\n%s", name, runner.CommandLines())
		}
	}
}

// doctor compares a step unit's file with what the applied release renders
// (RFC 0075 §5.7), so the file is read as it is on disk; absent is no error and
// no bytes, and a name that is not one unit is refused.
func TestBootStepUnitReadsTheFileAsInstalled(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.boot-x.service"), []byte("[Unit]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := systemd.New(nil, systemd.WithUnitDir(dir))
	got, err := s.BootStepUnit(context.Background(), "app.boot-x.service")
	if err != nil || string(got) != "[Unit]\n" {
		t.Errorf("BootStepUnit = %q, %v", got, err)
	}
	if got, err := s.BootStepUnit(context.Background(), "app.boot-y.service"); err != nil || got != nil {
		t.Errorf("an absent unit read as %q, %v", got, err)
	}
	if _, err := s.BootStepUnit(context.Background(), "../app.boot-x.service"); err == nil {
		t.Error("a path outside the unit directory was read")
	}
}

// A tree under --root gets no unit, and never reads, starts or replaces the
// machine installation's: systemd would run its units as root, and they are
// named by the product alone, so they would replace the machine's (#821).
func TestATreeUnderRootHasNoUnits(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	units := renderedSteps(t, systemd.New(nil))
	machine := map[string][]byte{}
	for _, u := range units {
		machine[u.Name] = u.Contents
		if err := os.WriteFile(filepath.Join(dir, u.Name), u.Contents, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// systemd says each of the machine's units is loaded, enabled and running.
	runner := fakes.NewScripted().On("show", exec.Result{
		Stdout: "LoadState=loaded\nActiveState=active\nSubState=running\nUnitFileState=enabled\nExecMainStatus=0\n",
	})
	s := systemd.New(runner, systemd.WithUnitDir(dir), systemd.WithSystemctl("/usr/bin/systemctl"), systemd.UnderRoot())

	if s.Available(ctx) {
		t.Error("a tree under --root reads systemd as available")
	}
	if got, err := s.InstalledUnits(ctx, "demo"); err != nil || len(got) != 0 {
		t.Errorf("the machine's units read as the tree's: %q, %v", got, err)
	}
	if got, err := s.BootStepUnits(ctx, "demo"); err != nil || len(got) != 0 {
		t.Errorf("the machine's step units read as the tree's: %q, %v", got, err)
	}
	if got, err := s.UnitsManagerPaths(ctx, "demo"); err != nil || len(got) != 0 {
		t.Errorf("the machine's units' binaries read as the tree's: %q, %v", got, err)
	}
	// An update's summary and the step checks ask a unit's state by name.
	for _, u := range units {
		if got, err := s.Status(ctx, u.Name); err != nil || got.Loaded || got.Enabled || got.Active != "" {
			t.Errorf("the machine's %s reads as the tree's: %+v, %v", u.Name, got, err)
		}
	}
	// The tree's own units name its installation file.
	p := bootParams()
	p.ConfigPath = "/srv/test/etc/demo/installation.yaml"
	tree, err := systemd.New(nil).Units(p)
	if err != nil {
		t.Fatal(err)
	}
	err = s.InstallUnits(ctx, tree, ports.EnableAll)
	if err == nil || !strings.Contains(err.Error(), "a tree under --root gets no systemd units: "+
		"systemd would run them as root, and only the machine's tree is protected for that") {
		t.Errorf("InstallUnits under --root: %v", err)
	}
	for name, want := range machine {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !slices.Equal(got, want) {
			t.Errorf("the machine's %s was replaced: %v", name, err)
		}
	}
	if len(runner.Calls()) > 0 {
		t.Errorf("systemctl was run for a tree under --root:\n%s", runner.CommandLines())
	}
}
