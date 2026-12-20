package ops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// install-units is the last step of init and of import, so no operation
// reaches its compensation today; a step added after it would. A failed init
// takes every step unit with the others, by the prefix only this installation's
// carry, and the environment files after them (RFC 0075 decision 16).
func TestInstallUnitsCompensationTakesTheStepUnitsAndTheirFiles(t *testing.T) {
	d := &Deps{Paths: domain.PathsUnder(t.TempDir(), "demo")}
	supervisor := fakes.NewSupervisor()
	supervisor.Present = true
	for _, name := range []string{"demo.service", "demo.boot-x.service", "demo-boot.boot-x.service"} {
		supervisor.Installed[name] = []byte("[Unit]\n")
	}
	d.Supervisor = supervisor
	require.NoError(t, os.MkdirAll(d.Paths.BootDir(), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(d.Paths.BootDir(), "x.env"), nil, 0o600))

	st := &engine.State{}
	st.Set(keyUnitsInstalled, true)
	require.NoError(t, stepInstallUnits(d, "demo", ports.EnableAll).Compensate(context.Background(), st))

	assert.NotContains(t, supervisor.Installed, "demo.service")
	assert.NotContains(t, supervisor.Installed, "demo.boot-x.service")
	assert.Contains(t, supervisor.Installed, "demo-boot.boot-x.service", "another installation's step went too")
	assert.NoDirExists(t, d.Paths.BootDir())
}

// install-units stops, one after the other, each step unit the selection no
// longer declares, after waiting out one still starting. A valid release's
// steps take at most half of each stage's total to stop, their undo and the
// SIGTERM after it, and the install keeps the two minutes it had.
func TestInstallUnitsOutlastsTheStepsItStops(t *testing.T) {
	stops := 2 * domain.MaxBootTimeout
	for range domain.BootStages {
		stops += domain.MaxBootStageTotal / 2
	}
	step := stepInstallUnits(&Deps{}, "demo", ports.EnableAll)
	assert.GreaterOrEqual(t, step.Timeout, 2*time.Minute+stops)
}

// currentOnly is state that holds a current release and nothing else.
type currentOnly struct {
	ports.StateStore
	record domain.ReleaseRecord
}

func (s currentOnly) CurrentRelease(context.Context) (domain.ReleaseRecord, error) {
	return s.record, nil
}

// A tree under --root gets no units (#821), so apply does not warn that its
// release's boot steps are not installed, and doctor's system.boot-steps says
// it runs none, as system.units does, rather than give a remedy that installs
// nothing (#858). The machine's tree with no systemd is told what it was.
func TestATreeUnderRootIsNotToldToInstallItsBootSteps(t *testing.T) {
	ctx := context.Background()
	rel := diffBundle(t, "steps", func(dir string) {
		manifest := filepath.Join(dir, "manifest.yaml")
		raw, err := os.ReadFile(manifest)
		require.NoError(t, err)
		raw = []byte(strings.Replace(string(raw), `min_manager_version: "0.0.0"`,
			`min_manager_version: "`+domain.BootMinManagerVersion+`"`, 1))
		raw = append(raw, "\nboot:\n  - name: modules\n    stage: before-services\n    command: [hooks/boot-step]\n"...)
		require.NoError(t, os.WriteFile(manifest, raw, 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "hooks", "boot-step"), []byte("#!/bin/sh\n"), 0o755)) //nolint:gosec // a hook
	})
	sup := fakes.NewSupervisor()
	sup.Present = false
	inst := domain.Installation{Product: "demo"}
	run := func(paths domain.Paths) (events.CheckResult, []string) {
		bus := events.NewBus()
		var warnings []string
		defer bus.SubscribeFunc(func(e events.Event) {
			if e.Level == events.LevelWarn {
				warnings = append(warnings, e.Message)
			}
		})()
		d := &Deps{Platform: "linux", Paths: paths, Supervisor: sup, Bus: bus,
			State: currentOnly{record: domain.ReleaseRecord{Name: "demo", Root: rel.Root}}}
		require.NoError(t, d.writeUnits(ctx, inst))
		return d.checkBootSteps(inst).Run(ctx), warnings
	}

	under, warned := run(domain.PathsUnder(t.TempDir(), "demo"))
	assert.Empty(t, warned, "apply told a tree under --root to install its boot steps")
	assert.Equal(t, events.CheckOK, under.Status, under.Message)
	assert.Equal(t, "a tree under --root runs none of the release's boot steps, modules: systemd would run them "+
		"as root, and only the machine's tree is protected for that", under.Message)
	assert.Empty(t, under.Remedy)
	assert.True(t, under.Stated, "doctor's folded view hides why the steps do not run")
	none := (&Deps{Platform: "linux", Paths: domain.PathsUnder(t.TempDir(), "demo"), Supervisor: sup,
		State: currentOnly{}}).checkBootSteps(inst).Run(ctx)
	assert.Equal(t, "the release declares no boot step", none.Message)
	assert.False(t, none.Stated)

	machine, warned := run(domain.DefaultPaths("demo"))
	assert.Equal(t, []string{"the release's boot steps modules are not installed: this machine manages no " +
		"systemd units; `morzer init --repair --install-units` installs them"}, warned)
	assert.Equal(t, events.CheckWarn, machine.Status, machine.Message)
	assert.Equal(t, "the release's boot steps modules are not installed: this machine manages no systemd units",
		machine.Message)
	assert.Equal(t, bootRemedyRepair, machine.Remedy)
}
