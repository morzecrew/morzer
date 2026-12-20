package ops

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/preflight"
	"github.com/morzecrew/morzer/internal/ports"
)

// refuseHeldByBootStep refuses to bring the services up while a hold-services
// step of rel, under the installation's selection, failed at this boot (RFC
// 0075 §5.4, decision 23). systemd keeps a unit's failed state for the boot, so
// a failed unit is one that failed at this boot, and one that has not run, as
// an update's new step has not, holds nothing. The boot job exits 12, which
// RestartPreventExitStatus=12 keeps from looping; an operator's or unattended
// apply, start, update, rollback or restart is refused as any precondition
// is, so the update that fixes a broken step is reached by reset-failed.
// Nothing unattended resets it. A step still running holds until it has
// finished (decision 63).
func (d *Deps) refuseHeldByBootStep(ctx context.Context, inst domain.Installation, rel domain.Release, startup bool) error {
	if len(rel.Manifest.Boot) == 0 || d.Supervisor == nil || !d.Supervisor.Available(ctx) {
		return nil
	}
	selection, err := d.readSelection(rel, inst, nil)
	if err != nil {
		// A selection rel does not declare, as an import with --force
		// records unchecked: a rollback is the way back to a release that
		// declares it. Which steps it runs cannot be known, so every step
		// on this platform is checked.
		selection = nil
		for _, step := range rel.Manifest.Boot {
			selection = append(selection, step.Profiles...)
		}
	}
	for _, step := range rel.Manifest.BootStepsFor(selection, d.platform()) {
		if step.EffectiveOnFailure() != domain.BootHoldServices {
			continue
		}
		unit := d.stepUnitName(step.Name)
		state, err := d.Supervisor.Status(ctx, unit)
		if err != nil {
			return err
		}
		// Restarted by an operator, it is running and may yet fail, so it
		// holds until it has finished rather than letting an operation that
		// started meanwhile bring the services up first.
		if state.Active == "activating" || state.Active == "deactivating" {
			return domain.Preflight(nil, "boot step %s is %s, and holds the services until it has finished",
				step.Name, state.Active).
				WithHint("once `systemctl status %s` shows it has finished, run this again", unit)
		}
		if !state.Failed() {
			continue
		}
		if startup {
			return domain.ManualIntervention(nil, "boot step %s failed at this boot, and holds the services of %s",
				step.Name, inst.Product).
				WithHint("%s", holdRemedy(unit, inst))
		}
		return domain.Preflight(nil, "boot step %s failed at this boot, and holds the services while it has", step.Name).
			WithHint("%s", holdRemedy(unit, inst))
	}
	return nil
}

// refuseHeldAtApply is apply's hold check, the boot job's included. At boot a
// hold also takes down what the engine has started of the services: a restart
// policy has it start them before the step runs, and nothing stops them at
// shutdown (#611). They are stopped as `stop` stops them, with no stop
// recorded, since a hold is not an operator's and its remedies bring them
// back. A dry run, and an operator's refusal, take nothing down (RFC 0075 row
// 64). The take-down is made under the deployment lock, locked saying whether
// the caller holds it, and only once the hold has been asked again there: an
// operator who reset the step and ran `apply` while this waited has brought
// the services up, and they stay up (row 69).
func (d *Deps) refuseHeldAtApply(ctx context.Context, inst domain.Installation, rel domain.Release, opts Options, locked bool) error {
	err := d.refuseHeldByBootStep(ctx, inst, rel, opts.Startup)
	// Exit 12 is the boot job's refusal for a failed step alone: an
	// operator's is a precondition, and so is a step still running, which
	// may yet succeed (row 63).
	if err == nil || opts.DryRun || domain.ExitCode(err) != domain.ExitManualIntervention {
		return err
	}
	if !locked {
		// A hold released meanwhile returns nil, and the boot job goes
		// on to bring the services up.
		return d.withLock(ctx, d.newOpID(), domain.OpTypeApply, opts, func(ctx context.Context) error {
			return d.refuseHeldAtApply(ctx, inst, rel, opts, true)
		})
	}
	held := domain.AsError(err)
	cfg, stopErr := d.runtimeConfig(rel, inst, nil)
	if stopErr == nil {
		stopErr = d.Runtime.Stop(ctx, cfg, nil, stopTimeout)
	}
	if stopErr != nil {
		// No cause: an interrupted stop would exit as an interruption, and
		// systemd starts a boot job again on any status but 12.
		return domain.ManualIntervention(nil, "%s, and its services could not be taken down: %s",
			held.Message, domain.AsError(stopErr).Message).
			WithHint("%s; `morzer status` shows which still run", held.Hint)
	}
	return domain.ManualIntervention(nil, "%s, which are stopped", held.Message).WithHint("%s", held.Hint)
}

// holdRemedy is what releases a hold: the step's journal, then its unit run
// again or reset, then the boot job run again, which brings the services up
// and clears its own failure (RFC 0075 row 68). Not while the installation is
// stopped, since the boot job leaves it down then.
func holdRemedy(unit string, inst domain.Installation) string {
	remedy := fmt.Sprintf("`journalctl -b -u %s` says why; `systemctl restart %s` runs it again, or "+
		"`systemctl reset-failed %s` goes on without it at this boot", unit, unit, unit)
	if inst.Stopped == nil {
		remedy += fmt.Sprintf("; then `systemctl restart %s.service` brings the services up and clears the "+
			"boot job's failure", inst.Product)
	}
	return remedy
}

// The remedies system.boot-steps gives, each for the kind of line it answers.
const (
	bootRemedyJournal = "`journalctl -b -u <unit>` says why a step failed"
	bootRemedyReboot  = "a reboot runs a step that has not run"
	bootRemedyRepair  = "`morzer init --repair --install-units` writes the units the applied release declares"
	bootRemedyVerify  = "run `morzer release verify` on the applied release"
	// --no-hostonly keeps Ubuntu's initrd generic, as it ships: a plain
	// `dracut -f` rebuilds it host-only, without lvm, crypt or mdraid (#611).
	bootRemedyInitrd = "where the root is not on the network, turn the initrd's network off: on Ubuntu, " +
		"`ln -s /usr/lib/dracut/dracut.conf.d/no-network/10-no-network.conf /etc/dracut.conf.d/` and " +
		"`dracut -f --no-hostonly`"
)

// checkBootSteps is system.boot-steps (RFC 0075 §5.7, decision 9): a check of
// its own, since its severity and remedies are not system.units'. It fails
// while a hold-services step failed at this boot, and warns for a declared
// step's unit missing, disabled or different from what the applied release
// renders, for a step unit no declared step wants, for a continue step failed
// at this boot, for one that has not run since it was installed, and for a
// before-network step on a host whose initrd brings up the network.
func (d *Deps) checkBootSteps(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "system.boot-steps",
		Category:    preflight.CategorySystem,
		Description: "the release's boot steps are installed and in force",
		// A failed hold step fails the check; every other line warns.
		Fatal: true,
		Run: func(ctx context.Context) events.CheckResult {
			_, steps, err := d.appliedBootSteps(ctx, inst)
			if err != nil {
				return preflight.Warn(bootRemedyVerify,
					"cannot work out the release's boot steps: %s", domain.AsError(err).Message)
			}
			names := make([]string, len(steps))
			for i, step := range steps {
				names[i] = step.Name
			}
			if !d.Supervisor.Available(ctx) {
				if !d.unitsRun() {
					return bootStepsUnderRoot(names)
				}
				return bootStepsNotInstalled(names)
			}
			present, err := d.stepUnitsPresent(ctx)
			if err != nil {
				return preflight.Warn(bootRemedyRepair, "cannot list the step units: %s", domain.AsError(err).Message)
			}
			// A step unit left where no other unit is runs at every boot,
			// so it is compared and named rather than passed over.
			if installed, err := d.Supervisor.InstalledUnits(ctx, inst.Product); err == nil && len(installed) == 0 && len(present) == 0 {
				return bootStepsNotInstalled(names)
			}
			if len(steps) == 0 && len(present) == 0 {
				return preflight.OK("the release declares no boot step")
			}
			return d.bootStepsResult(ctx, inst, steps, present)
		},
	}
}

// bootStepsNotInstalled is the check on a machine that manages no units:
// decision 32's warning, where the release declares a step.
func bootStepsNotInstalled(names []string) events.CheckResult {
	if len(names) == 0 {
		return preflight.OK("the release declares no boot step")
	}
	return preflight.Warn(bootRemedyRepair, "the release's boot steps %s are not installed: this machine manages "+
		"no systemd units", strings.Join(names, ", "))
}

// bootStepsUnderRoot is the check for a tree under --root, which gets no
// units (#821): the remedy decision 32's warning gives would install none, so
// it says the tree runs none, stated as system.units states it (#858).
func bootStepsUnderRoot(names []string) events.CheckResult {
	if len(names) == 0 {
		return preflight.OK("the release declares no boot step")
	}
	said := preflight.OK("a tree under --root runs none of the release's boot steps, %s: systemd would run them "+
		"as root, and only the machine's tree is protected for that", strings.Join(names, ", "))
	said.Stated = true
	return said
}

// bootStepsResult compares each declared step with its unit and its state, and
// each step unit present with the steps declared.
func (d *Deps) bootStepsResult(ctx context.Context, inst domain.Installation, steps []domain.BootStepSpec, present []string) events.CheckResult {
	var problems, remedies []string
	hold := ""
	need := func(remedy string) {
		for _, r := range remedies {
			if r == remedy {
				return
			}
		}
		remedies = append(remedies, remedy)
	}
	expected := map[string][]byte{}
	params, _, err := d.bootUnitParams(ctx, inst)
	var units []ports.Unit
	if err == nil {
		units, err = d.Supervisor.Units(params)
	}
	if err != nil {
		// Nothing to compare an installed unit with is not a match.
		problems = append(problems, "cannot render what the applied release writes: "+domain.AsError(err).Message)
		need(bootRemedyVerify)
	}
	for _, u := range units {
		expected[u.Name] = u.Contents
	}
	stepper, _ := d.Supervisor.(ports.BootStepper)
	initrd := ""
	if d.InitrdNetwork != nil {
		initrd = d.InitrdNetwork(ctx)
	}
	wanted := map[string]bool{}
	for _, step := range steps {
		unit := d.stepUnitName(step.Name)
		wanted[unit] = true
		label := fmt.Sprintf("boot step %s (%s, %s)", step.Name, step.Stage, unit)
		var contents []byte
		var readErr error
		if stepper != nil {
			contents, readErr = stepper.BootStepUnit(ctx, unit)
		}
		switch {
		case readErr != nil:
			// Its state is still worth saying: a failed hold step holds.
			problems = append(problems, label+": cannot read its unit: "+domain.AsError(readErr).Message)
		case contents == nil:
			problems = append(problems, label+": not installed")
			need(bootRemedyRepair)
			continue
		}
		if want, ok := expected[unit]; ok && contents != nil && !bytes.Equal(want, contents) {
			problems = append(problems, label+": differs from what the applied release renders")
			need(bootRemedyRepair)
		}
		state, err := d.Supervisor.Status(ctx, unit)
		if err != nil {
			problems = append(problems, label+": cannot query")
			continue
		}
		if !state.Enabled {
			problems = append(problems, label+": not enabled")
			need(bootRemedyRepair)
		}
		switch {
		case state.Failed() && step.EffectiveOnFailure() == domain.BootHoldServices:
			problems = append(problems, label+": failed at this boot, and holds the services")
			if hold == "" {
				hold = holdRemedy(unit, inst)
			}
		case state.Failed():
			problems = append(problems, label+": failed at this boot")
			need(bootRemedyJournal)
		case state.Active == "inactive" && inst.Stopped == nil:
			// A stop's marker skips the steps at boot, which is what the
			// operator asked for, so only a running installation's step
			// that has not run is said.
			problems = append(problems, label+": has not run at this boot; it runs at the next")
			need(bootRemedyReboot)
		}
		if step.Stage == domain.BootBeforeNetwork && initrd != "" {
			problems = append(problems, label+": the initrd brings up the network before it runs ("+initrd+")")
			need(bootRemedyInitrd)
		}
	}
	for _, unit := range present {
		if !wanted[unit] {
			problems = append(problems, unit+": no step the applied release declares wants it")
			need(bootRemedyRepair)
		}
	}
	switch {
	case hold != "":
		return preflight.Fail(strings.Join(append([]string{hold}, remedies...), "; "), "%s", strings.Join(problems, "; "))
	case len(problems) > 0:
		return preflight.Warn(strings.Join(remedies, "; "), "%s", strings.Join(problems, "; "))
	}
	return preflight.OK("%d boot step(s) installed", len(steps))
}
