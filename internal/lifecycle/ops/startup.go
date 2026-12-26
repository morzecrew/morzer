package ops

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// A Mac's boot job is started again after every failed exit, and launchd has
// no counterpart of systemd's RestartPreventExitStatus=12, so an exit 12 is
// recorded here and ends the retries: while the record stands, a start at boot
// exits 0 without converging, and an operator's `apply` or `start` that
// succeeds removes it (RFC 0055 §5.6, .telltale/logs/macos-host.md). Linux keeps
// systemd's rule, and converges at every boot.
//
// Task Scheduler starts no task again after a failed exit, so on Windows the
// start at boot tries again itself, every 30 seconds, as systemd and launchd
// start it again, and keeps the Mac's record (RFC 0079 p4#3).

// startupRetry is how long a start at boot waits before trying again: systemd's
// RestartSec and launchd's ThrottleInterval.
const startupRetry = 30 * time.Second

// holdsStartup is whether this host records an exit 12 at boot, rather than
// leaving it to the supervisor not to start the job again.
func (d *Deps) holdsStartup() bool { return d.platform() == "darwin" || d.platform() == "windows" }

// startsAgain is who starts a start at boot again after an exit 12 whose
// record could not be written: launchd after 30 seconds, and on Windows, where
// the retry ends at an exit 12, the next boot.
func (d *Deps) startsAgain() string {
	if d.platform() == "windows" {
		return "the next boot starts this again"
	}
	return "launchd starts this again in 30 seconds"
}

// retryStartup runs a start at boot until it succeeds, ends needing a human
// (exit 12), or is interrupted, waiting startupRetry after each other failure.
//
// An attempt that fails once --timeout has run out goes to the wait like any
// other, which ends at once: the start at boot times out the same way whether
// the deadline fell in the wait or in the attempt. Returned as it was, the
// attempt's own failure was the exit whenever the attempt took long (#852).
func retryStartup(ctx context.Context, d *Deps, run func() (Result, error)) (Result, error) {
	for {
		res, err := run()
		code := domain.ExitCode(err)
		if err == nil || code == domain.ExitManualIntervention || code == domain.ExitInterrupted {
			return res, err
		}
		d.warnf("%s; trying again in %s", domain.AsError(err).Message, startupRetry)
		if serr := d.sleep(ctx, startupRetry); serr != nil {
			if errors.Is(serr, context.DeadlineExceeded) {
				return res, domain.Interrupted("timed out waiting to try the start at boot again").
					WithHint("raise --timeout, or put right what the last attempt reported")
			}
			return res, domain.Interrupted("interrupted waiting to try the start at boot again")
		}
	}
}

// startupHoldFile is the record, root's, beside the manager's locks.
func (d *Deps) startupHoldFile() string { return filepath.Join(d.Paths.ManagerDir(), "startup-held") }

// startupHeld is the record's reason, and whether it stands. One that cannot be
// read still stands: the record exists to stop a loop.
func (d *Deps) startupHeld() (string, bool) {
	data, err := os.ReadFile(d.startupHoldFile())
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	return strings.TrimSpace(string(data)), true
}

// heldSummary is what a start at boot says while the record stands.
func (d *Deps) heldSummary(reason string) string {
	return fmt.Sprintf("%s's start at boot is held since it ended needing a human (%s); "+
		"%s releases it once that is put right", d.Paths.Product, reason, d.asAdministrator("morzer apply"))
}

// asAdministrator is a command as a person runs it with the rights it needs:
// with sudo, or on Windows from a terminal opened as administrator.
func (d *Deps) asAdministrator(command string) string {
	if d.platform() == "windows" {
		return "`" + command + "` as administrator"
	}
	return "`sudo " + command + "`"
}

// recordStartup writes the record when a start at boot ends in exit 12, and
// removes it when an operator's run succeeds, under the lock that run holds.
func (d *Deps) recordStartup(opts Options, err error) {
	if opts.DryRun || !d.holdsStartup() {
		return
	}
	switch {
	case opts.Startup && domain.ExitCode(err) == domain.ExitManualIntervention:
		reason := fmt.Sprintf("exit 12 at %s: %s",
			time.Now().UTC().Format(time.RFC3339), domain.AsError(err).Message)
		if werr := atomicfs.WriteFile(d.startupHoldFile(), []byte(reason+"\n"), 0o600); werr != nil {
			d.warnf("cannot record the exit 12, so %s: %s", d.startsAgain(), domain.AsError(werr).Message)
		}
	case !opts.Startup && err == nil:
		if rerr := os.Remove(d.startupHoldFile()); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			d.warnf("cannot release the start at boot, which stays held: %s", rerr)
		}
	}
}

// engineAnswers asks the engine for the project's containers. A Mac's Docker
// Desktop starts at login, and the boot job runs before one: an attempt that
// cannot reach it exits 7 before the lock, so an operator's command never waits
// on a login and nothing is journalled, and launchd tries again in 30 seconds.
func (d *Deps) engineAnswers(ctx context.Context, rel domain.Release, inst domain.Installation, profiles []string) error {
	cfg, err := d.runtimeConfig(rel, inst, profiles)
	if err != nil {
		return err
	}
	if err := d.engineStatus(ctx, cfg); err != nil {
		if errors.Is(err, domain.ErrInterrupted) {
			return err
		}
		return err.WithHint("Docker Desktop starts at login; launchd starts this again in 30 seconds")
	}
	return nil
}

// engineStatus is that question, bounded, which is how a Mac's jobs find out
// whether Docker Desktop has started.
func (d *Deps) engineStatus(ctx context.Context, cfg ports.RuntimeConfig) *domain.Error {
	probe, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := d.Runtime.Status(probe, cfg); err != nil {
		// Stopped, not unanswered: an interrupted run exits 130.
		if ctx.Err() != nil {
			return domain.Interrupted("interrupted while asking the engine")
		}
		return domain.RuntimeError(err, "the engine does not answer yet")
	}
	return nil
}
