package ops

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// Boot steps through the lifecycle (RFC 0075 §5.5): their units are computed
// from the applied release and the installation's profiles, written with the
// others after an operation succeeds, and removed by the prefix only this
// installation's steps carry.

// appliedBootSteps is the applied release's steps for the installation's
// selection on this platform, in its order, with that release. None before a
// release is installed.
func (d *Deps) appliedBootSteps(ctx context.Context, inst domain.Installation) (domain.Release, []domain.BootStepSpec, error) {
	current, err := d.State.CurrentRelease(ctx)
	if err != nil || current.IsZero() {
		return domain.Release{}, nil, err
	}
	rel, err := d.resolveCurrentRelease(ctx, current)
	if err != nil {
		return domain.Release{}, nil, err
	}
	selection, err := d.readSelection(rel, inst, nil)
	if err != nil {
		return domain.Release{}, nil, err
	}
	return rel, rel.Manifest.BootStepsFor(selection, d.platform()), nil
}

// bootUnitParams is unitParams with the applied release's boot steps, and each
// step's environment file by path. Only the callers that write or remove units
// ask for it: system.units reads the static superset alone (§5.7), and
// computing the steps reads the release, which can fail.
func (d *Deps) bootUnitParams(ctx context.Context, inst domain.Installation) (ports.UnitParams, map[string][]byte, error) {
	params := d.unitParams(ctx, inst)
	rel, steps, err := d.appliedBootSteps(ctx, inst)
	if err != nil || len(steps) == 0 {
		return params, nil, err
	}
	// Strictly, not best-effort as a hook's log line takes them: a step
	// under `set -u` would fail at every boot on a variable left out.
	parameters, err := d.parameters(rel, inst)
	if err != nil {
		return params, nil, err
	}
	files := make(map[string][]byte, len(steps))
	for _, step := range steps {
		env := d.hookEnv(inst, rel, domain.Version{}, "", domain.OperationType(ports.HookOperationBoot), ports.PhaseBoot, false)
		// What has no meaning at boot (decision 24): nothing is journaled,
		// there is no previous release, no secret is delivered (decision
		// 18), systemd opens no fd 3, and the runtime's variables describe
		// an engine that may not be up. The host and the runtime the
		// installation runs under mean the same at boot, and stay (RFC 0080;
		// .telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md).
		env.SecretsDir, env.Extra, env.BootStage, env.Parameters = "", nil, step.Stage, parameters
		vars := ports.HookEnvVars(env)
		delete(vars, env.Var("RESULT_FD"))
		content, err := ports.BootEnvFile(vars)
		if err != nil {
			return params, nil, err
		}
		path := d.Paths.BootEnvFile(step.Name)
		files[path] = content
		params.BootSteps = append(params.BootSteps, ports.BootStep{
			Name: step.Name, Stage: step.Stage, Dir: rel.Root, Command: step.Command,
			Timeout: step.EffectiveTimeout(), EnvFile: path, Undo: step.Undo,
		})
	}
	params.BootStopMarker = d.Paths.BootStopMarker()
	return params, files, nil
}

// installUnits renders the installation's units, its steps' among them, writes
// each step's environment file, and installs the units. The files go first, so
// a unit never names one that is not there.
//
// Then the step units the applied release and profiles no longer declare go,
// and their environment files after them (§5.8): here, so `init --repair` and
// `installation import`, which can change both, rewrite the set as the
// reconciliation does (decision 16). Only once the units are computed, so a
// release that cannot be read fails before a unit goes (decision 51), and only
// once the install has succeeded, so a failed one has removed nothing a
// selection put back still declares.
func (d *Deps) installUnits(ctx context.Context, inst domain.Installation, scope ports.EnableScope) ([]ports.Unit, error) {
	params, envFiles, err := d.bootUnitParams(ctx, inst)
	if err != nil {
		return nil, err
	}
	units, err := d.Supervisor.Units(params)
	if err != nil {
		return nil, err
	}
	if err := d.writeBootFiles(inst, envFiles); err != nil {
		return nil, err
	}
	if err := d.Supervisor.InstallUnits(ctx, units, scope); err != nil {
		return nil, err
	}
	d.pruneStepUnits(ctx, units, envFiles)
	return units, nil
}

// pruneStepUnits removes the step units by their prefix, which only this
// installation's steps carry (decision 5), that are not among units, then the
// environment files no step in envFiles wants. A failure is warned rather than
// returned: the install has succeeded, and install-units' compensator relies
// on nothing failing after it, since undoing a completed install removes every
// unit a repair found. doctor's boot.steps names a unit whose file is left,
// and a repair removes it. One systemd still holds as failed once its file is
// gone is found by neither, since both read the files, so each warning carries
// the remedy the error names.
func (d *Deps) pruneStepUnits(ctx context.Context, units []ports.Unit, envFiles map[string][]byte) {
	said := func(err error) string {
		e := domain.AsError(err)
		if e.Hint == "" {
			return e.Message
		}
		return e.Message + "; " + e.Hint
	}
	present, err := d.stepUnitsPresent(ctx)
	if err != nil {
		d.warnf("the step units no step declares were not removed: cannot list them: %s", said(err))
		return
	}
	stale := slices.DeleteFunc(present, func(name string) bool {
		return slices.ContainsFunc(units, func(u ports.Unit) bool { return u.Name == name })
	})
	if err := d.removeStepUnits(ctx, stale); err != nil {
		d.warnf("removing %s, which no step declares: %s", strings.Join(stale, ", "), said(err))
		return
	}
	if err := d.pruneBootFiles(envFiles); err != nil {
		d.warnf("the environment files no step declares were not removed: %s", said(err))
	}
}

// writeBootFiles writes each step's environment file, 0600 and replaced by
// rename, so a step stopped while it is rewritten never finds it missing
// (decision 8), and puts the stop marker in step with the stop record: an
// installation stopped before its first step unit is written is still kept
// down at boot (decision 12).
func (d *Deps) writeBootFiles(inst domain.Installation, envFiles map[string][]byte) error {
	if len(envFiles) == 0 {
		return nil
	}
	if err := os.MkdirAll(d.Paths.BootDir(), 0o700); err != nil {
		return domain.Internal(err, "cannot create %s", d.Paths.BootDir())
	}
	for _, path := range slices.Sorted(maps.Keys(envFiles)) {
		if err := atomicfs.WriteFile(path, envFiles[path], 0o600); err != nil {
			return err
		}
	}
	return d.syncStopMarker(inst.Stopped != nil)
}

// syncStopMarker writes the marker every step unit's condition reads while
// stopped is true, and removes it otherwise. Only where step units have been
// written: an installation that never had one has no boot directory to mark.
func (d *Deps) syncStopMarker(stopped bool) error {
	marker := d.Paths.BootStopMarker()
	if !stopped {
		if err := os.Remove(marker); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return domain.Internal(err, "cannot remove %s", marker)
		}
		return nil
	}
	if _, err := os.Stat(d.Paths.BootDir()); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return atomicfs.WriteFile(marker, nil, 0o600)
}

// stepUnitsPresent lists the installation's step units on disk, by their
// prefix, and none where the supervisor writes no step units.
func (d *Deps) stepUnitsPresent(ctx context.Context) ([]string, error) {
	stepper, ok := d.Supervisor.(ports.BootStepper)
	if !ok {
		return nil, nil
	}
	return stepper.BootStepUnits(ctx, d.Paths.Product)
}

// removeStepUnits removes step units, each let finish first if it is still
// running at this boot, so no step is killed part way (decision 10), and
// stopped before it goes so a failed undo is reported (decision 13).
func (d *Deps) removeStepUnits(ctx context.Context, names []string) error {
	if len(names) == 0 {
		return nil
	}
	d.waitWhileActivating(ctx, names)
	for _, name := range names {
		state, err := d.Supervisor.Status(ctx, name)
		if err != nil {
			// RemoveUnits stops it regardless, unseen.
			d.warnf("%s could not be asked whether it runs before it was removed: %s; `journalctl -u %s` "+
				"says whether its undo ran", name, domain.AsError(err).Message, name)
			continue
		}
		if state.Active != "active" {
			continue
		}
		// RemoveUnits stops the unit again, and ignores what that returns.
		if d.Supervisor.Stop(ctx, name) == nil {
			d.reportFailedUndo(ctx, name, d.warnf)
		}
	}
	return d.Supervisor.RemoveUnits(ctx, names)
}

// reportFailedUndo warns when a step unit morzer just stopped is failed: its
// run had ended well, since only an active unit is stopped, so what failed is
// its undo, and what the step did stays until the next boot. Measured on
// systemd 259 and 262: an undo that exits non-zero leaves the unit failed with
// Result=exit-code, and stopping a unit already failed runs no undo
// (.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075.md).
func (d *Deps) reportFailedUndo(ctx context.Context, unit string, warn func(string, ...any)) {
	if state, err := d.Supervisor.Status(ctx, unit); err != nil || !state.Failed() {
		return
	}
	step := strings.TrimSuffix(strings.TrimPrefix(unit, d.Paths.Product+".boot-"), ".service")
	warn("the undo of boot step %s failed when its unit stopped, so what it did stays until the next boot; "+
		"`journalctl -u %s` says why", step, unit)
}

// stepUnitName is a step's unit: row 5's name, which no other installation's
// unit can carry.
func (d *Deps) stepUnitName(step string) string {
	return d.Paths.Product + ".boot-" + step + ".service"
}

// stepWaitPoll is how often a wait for a running step asks again.
const stepWaitPoll = time.Second

// stepRemovalBudget is the longest removing one release's step units can
// take: waitWhileActivating, then each unit stopped in turn. A stage's steps
// take at most half its total to stop, their undo and the SIGTERM after it,
// since the total counts their start as much again.
var stepRemovalBudget = 2*domain.MaxBootTimeout +
	time.Duration(len(domain.BootStages))*domain.MaxBootStageTotal/2

// waitWhileActivating waits until none of the units is activating, at most
// twice the step ceiling: a unit removed because no declared step wants it
// belongs to a release no longer read, whose own timeout is not known here,
// and systemd ends its run at that timeout first (.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075.md).
func (d *Deps) waitWhileActivating(ctx context.Context, names []string) {
	for polls := int(2 * domain.MaxBootTimeout / stepWaitPoll); polls > 0; polls-- {
		running := slices.ContainsFunc(names, func(name string) bool {
			state, err := d.Supervisor.Status(ctx, name)
			return err == nil && state.Active == "activating"
		})
		if !running || d.sleep(ctx, stepWaitPoll) != nil {
			return
		}
	}
}

// pruneBootFiles removes every environment file no declared step wants, after
// the units that named them have gone: systemd reads the file when it spawns a
// step's undo, so it outlives the stop (§5.8).
func (d *Deps) pruneBootFiles(wanted map[string][]byte) error {
	entries, err := os.ReadDir(d.Paths.BootDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return domain.Internal(err, "cannot list %s", d.Paths.BootDir())
	}
	for _, e := range entries {
		path := filepath.Join(d.Paths.BootDir(), e.Name())
		if _, keep := wanted[path]; keep || !strings.HasSuffix(e.Name(), ".env") {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return domain.Internal(err, "cannot remove %s", path)
		}
	}
	return nil
}

// keepBootFiles is every file in the boot directory as install-units found it,
// for an install that fails to put back.
func (d *Deps) keepBootFiles() (replacedFiles, error) {
	paths, err := d.bootFiles()
	if err != nil {
		return nil, err
	}
	return keepReplaced(paths...)
}

// restoreBootFiles puts the boot directory back as kept: each file kept
// written back, and one written since removed. Nothing when nothing was kept.
func (d *Deps) restoreBootFiles(kept replacedFiles) error {
	if kept == nil {
		return nil
	}
	paths, err := d.bootFiles()
	if err != nil {
		return err
	}
	for _, path := range paths {
		if _, ok := kept[path]; !ok {
			kept[path] = nil
		}
	}
	return kept.restore()
}

// bootFiles lists the files in the boot directory, and none while there is no
// directory.
func (d *Deps) bootFiles() ([]string, error) {
	entries, err := os.ReadDir(d.Paths.BootDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, domain.Internal(err, "cannot list %s", d.Paths.BootDir())
	}
	var paths []string
	for _, e := range entries {
		if e.Type().IsRegular() {
			paths = append(paths, filepath.Join(d.Paths.BootDir(), e.Name()))
		}
	}
	return paths, nil
}

// removeAllStepUnits takes every step unit and the boot directory with the
// installation: `installation remove`, and a failed init's compensation.
func (d *Deps) removeAllStepUnits(ctx context.Context) error {
	steps, err := d.stepUnitsPresent(ctx)
	if err != nil {
		return err
	}
	if err := d.removeStepUnits(ctx, steps); err != nil {
		return err
	}
	return atomicfs.RemoveAll(d.Paths.BootDir())
}

// stopRunningSteps stops the step units active or still activating, as stop
// keeps the product down, each still activating let finish first, which runs
// each one's undo (decisions 12 and 13). A unit that will not stop, or whose
// undo fails, is a warning, since the product is down either way.
func (d *Deps) stopRunningSteps(ctx context.Context, warn func(string, ...any)) {
	if d.Supervisor == nil || !d.Supervisor.Available(ctx) {
		return
	}
	names, err := d.stepUnitsPresent(ctx)
	if err != nil {
		warn("the boot step units could not be listed: %s", domain.AsError(err).Message)
		return
	}
	d.waitWhileActivating(ctx, names)
	for _, name := range names {
		state, err := d.Supervisor.Status(ctx, name)
		if err != nil {
			warn("%s could not be asked whether it runs: %s; `systemctl stop %s` stops it",
				name, domain.AsError(err).Message, name)
			continue
		}
		if state.Active != "active" {
			continue
		}
		if err := d.Supervisor.Stop(ctx, name); err != nil {
			warn("%s did not stop: %s; `journalctl -u %s` says why", name, domain.AsError(err).Message, name)
			continue
		}
		d.reportFailedUndo(ctx, name, warn)
	}
}

// refuseUnrunnableBootSteps refuses a selection whose steps this installation
// cannot run, naming them: a user installation has no system boot to run one
// in (decision 4).
func (d *Deps) refuseUnrunnableBootSteps(rel domain.Release, selection []string) error {
	steps := rel.Manifest.BootStepsFor(selection, d.platform())
	if len(steps) == 0 || !d.Paths.UserLayout() {
		return nil
	}
	names := make([]string, len(steps))
	for i, step := range steps {
		names[i] = step.Name
	}
	return domain.IncompatibleError(nil, "release %s runs the boot steps %s under this selection, "+
		"and a user installation cannot run them", rel.Version(), strings.Join(names, ", ")).
		WithHint("a boot step runs as root under the system's systemd, before the network or the services; " +
			"a user's own manager has no order against either. Choose profiles without them, or install the release " +
			"as a system installation")
}

// warnBootStepsNotInstalled says the release's steps are not installed on a
// machine that manages no units (decision 32), whatever its reason: no
// systemd, or `init --install-units=false`, which stands (RFC 0030).
func (d *Deps) warnBootStepsNotInstalled(ctx context.Context, inst domain.Installation) {
	_, steps, err := d.appliedBootSteps(ctx, inst)
	if err != nil || len(steps) == 0 {
		return
	}
	names := make([]string, len(steps))
	for i, step := range steps {
		names[i] = step.Name
	}
	d.warnf("the release's boot steps %s are not installed: this machine manages no systemd units; "+
		"`morzer init --repair --install-units` installs them", strings.Join(names, ", "))
}

// rewriteBootEnvFiles rewrites the environment files of the step units present
// after a parameter change, and leaves the units alone (decision 8). A failure
// warns: the change is stored, and the next reconciliation writes them.
func (d *Deps) rewriteBootEnvFiles(ctx context.Context, inst domain.Installation) {
	if d.Supervisor == nil {
		return
	}
	present, err := d.stepUnitsPresent(ctx)
	if err == nil && len(present) == 0 {
		return
	}
	var envFiles map[string][]byte
	if err == nil {
		_, envFiles, err = d.bootUnitParams(ctx, inst)
	}
	if err == nil {
		err = d.writeBootFiles(inst, envFiles)
	}
	if err != nil {
		d.warnf("the boot steps' environment files were not rewritten: %s; the steps read the old values "+
			"at the next boot until `morzer apply` rewrites them", domain.AsError(err).Message)
	}
}
