package suite

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
	_ "github.com/morzecrew/morzer/internal/ui/views"
)

// A Mac's boot job is started again every 30 seconds until it succeeds, and
// launchd cannot be told that exit 12 ends that (RFC 0055 §5.6). These are the
// two things the manager does about it: an attempt before the engine answers
// exits 7 before the lock, and an exit 12 holds every later start at boot
// until an operator's run succeeds.

// darwinInstalled is an installation on a Mac of a release made for it.
func darwinInstalled(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	madeForDarwin(t, h.Release.Root)
	rel, err := release.Load(h.Release.Root)
	require.NoError(t, err)
	h.Release = rel
	h.install()
	h.setHookEnv()
	h.Deps.Platform = "darwin"
	return h
}

func operations(t *testing.T, h *harness) int {
	t.Helper()
	recs, err := h.Deps.State.Operations(context.Background(), ports.Filter{})
	require.NoError(t, err)
	return len(recs)
}

func TestAStartAtBootBeforeTheEngineAnswersExitsSevenAndJournalsNothing(t *testing.T) {
	ctx := context.Background()
	h := darwinInstalled(t)
	h.Runtime.Fail["Status"] = errors.New("Cannot connect to the daemon at unix:///var/run/docker.sock")
	before := operations(t, h)

	_, err := ops.Apply(ctx, h.Deps, ops.Options{Startup: true})

	require.Error(t, err)
	assert.Equal(t, domain.ExitRuntime, domain.ExitCode(err), err.Error())
	assert.Contains(t, err.Error(), "the engine does not answer yet")
	assert.Equal(t, before, operations(t, h), "an attempt before the engine answers journalled an operation")
	assert.Empty(t, h.Runtime.UpOptions)

	// An operator's apply is not boot's, and Linux has systemd order the
	// unit after the engine: neither asks first, and each journals its run.
	_, _ = ops.Apply(ctx, h.Deps, ops.Options{})
	assert.Equal(t, before+1, operations(t, h), "an operator's apply asked about the engine first")
	h.Deps.Platform = "linux"
	_, _ = ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	assert.Equal(t, before+2, operations(t, h), "a start at boot on Linux asked about the engine first")
}

// exitTwelve has a start at boot end needing a human: a first start whose
// containers cannot be taken down again. It leaves the operation put right
// by nobody who ran `apply`, with the containers up.
func exitTwelve(t *testing.T, h *harness) {
	t.Helper()
	ctx := context.Background()
	failingFirstUp(h)
	failingTeardown(h)
	res, err := ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	require.Equal(t, domain.ExitManualIntervention, domain.ExitCode(err), "%v", err)

	delete(h.Runtime.Fail, "Down")
	h.Runtime.OnCall = nil
	_, err = ops.ClearIntervention(ctx, h.Deps, res.Record.ID)
	require.NoError(t, err)
}

func TestAnExitTwelveAtBootHoldsEveryLaterStartUntilAnOperatorApplies(t *testing.T) {
	ctx := context.Background()
	h := darwinInstalled(t)
	h.Deps.Supervisor = h.Supervisor
	exitTwelve(t, h)

	// The next start at boot does nothing, and says why.
	calls := len(h.Runtime.Calls)
	res, err := ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	require.NoError(t, err, "a held start at boot must exit 0, or launchd starts it again")
	assert.Contains(t, res.Summary, "held since it ended needing a human (exit 12 at ")
	assert.Contains(t, res.Summary, "sudo morzer apply")
	assert.Len(t, h.Runtime.Calls, calls, "a held start at boot reached the engine")

	units := doctorCheck(t, h, "system.units")
	assert.Equal(t, events.CheckWarn, units.Status)
	assert.Contains(t, units.Message, "the start at boot is held (exit 12 at ")

	// An operator's dry run releases nothing; their apply does.
	_, err = ops.Apply(ctx, h.Deps, ops.Options{DryRun: true})
	require.NoError(t, err)
	res, err = ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	require.NoError(t, err)
	assert.Contains(t, res.Summary, "held")

	_, err = ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	calls = len(h.Runtime.Calls)
	res, err = ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	require.NoError(t, err)
	assert.NotContains(t, res.Summary, "held")
	assert.Greater(t, len(h.Runtime.Calls), calls, "the start at boot after the operator's apply did not converge")
	assert.NotContains(t, doctorCheck(t, h, "system.units").Message, "held")

	// systemd stops retrying on exit 12 itself, and Linux converges at
	// every boot.
	linux := darwinInstalled(t)
	linux.Deps.Platform = "linux"
	exitTwelve(t, linux)
	linux.Deps.Platform = "darwin"
	res, err = ops.Apply(ctx, linux.Deps, ops.Options{Startup: true})
	require.NoError(t, err)
	assert.NotContains(t, res.Summary, "held", "an exit 12 on Linux held a start at boot")
}

// macGuarantees is what a Mac's launchd jobs do without, which system.units
// states on every run (RFC 0055 decision 1).
const macGuarantees = "each schedule runs at the time it names, with no spread; " +
	"a job has no time limit and no order after the start at boot"

// A Mac's doctor says a tree under --root, as the suite's is, gets no launchd
// jobs, and what its jobs do without where it has them (#821). (ops' own tests
// read the machine's tree, whose jobs only root can read.)
func TestAMacsDoctorReadsItsJobsAsRoot(t *testing.T) {
	h := darwinInstalled(t)
	h.Deps.Supervisor = h.Supervisor
	h.Supervisor.Present = false

	mac := doctorCheck(t, h, "system.units")
	assert.Equal(t, events.CheckOK, mac.Status)
	assert.Equal(t, "a tree under --root gets no launchd jobs: launchd runs every job as root, "+
		"and only the machine's tree is protected for that", mac.Message)

	h.Deps.Platform = "linux"
	linux := doctorCheck(t, h, "system.units")
	assert.Equal(t, events.CheckOK, linux.Status, linux.Message)
	assert.Equal(t, "a tree under --root gets no systemd units: systemd would run them as root, "+
		"and only the machine's tree is protected for that", linux.Message)

	// As root, with every job loaded, it says what a Mac does without.
	h.Supervisor.Present = true
	units, err := h.Supervisor.Units(ports.UnitParams{Product: "demo"})
	require.NoError(t, err)
	require.NoError(t, h.Supervisor.InstallUnits(context.Background(), units, ports.EnableAll))
	h.Deps.Platform = "darwin"
	mac = doctorCheck(t, h, "system.units")
	assert.Equal(t, events.CheckOK, mac.Status, mac.Message)
	assert.Equal(t, "all jobs installed and enabled; "+macGuarantees, mac.Message)
	h.Deps.Platform = "linux"
	assert.Equal(t, "all units loaded", doctorCheck(t, h, "system.units").Message)
}

// A Mac's doctor states on every run the guarantees a Mac gives that are
// weaker than Linux's (RFC 0055 decision 1): no container routes the Mac's
// traffic, and while the engine is Docker Desktop nothing converges until a
// login.
func TestAMacsDoctorStatesWhatAMacDoesWithout(t *testing.T) {
	h := darwinInstalled(t)
	h.Deps.Supervisor = h.Supervisor
	units, err := h.Supervisor.Units(ports.UnitParams{Product: "demo"})
	require.NoError(t, err)
	require.NoError(t, h.Supervisor.InstallUnits(context.Background(), units, ports.EnableAll))

	routing := doctorCheck(t, h, "network.routing")
	assert.Equal(t, events.CheckOK, routing.Status, routing.Message)
	assert.Equal(t, "a container's network is its engine VM's, so no container can route this Mac's traffic",
		routing.Message)

	jobs := doctorCheck(t, h, "system.units")
	assert.NotContains(t, jobs.Message, "login", "an engine that is not Docker Desktop was said to wait for one")
	h.Deps.EngineCLI = func(context.Context) (ports.EngineCLI, error) {
		return ports.EngineCLI{Path: "/var/lib/demo/manager/docker/bin/docker", DesktopVersion: "4.44.1"}, nil
	}
	jobs = doctorCheck(t, h, "system.units")
	assert.Equal(t, events.CheckOK, jobs.Status, jobs.Message)
	assert.Contains(t, jobs.Message, "; nothing converges until a login, since Docker Desktop starts at one")

	h.Deps.Platform = "linux"
	assert.Equal(t, "linux", doctorCheck(t, h, "system.platform").Message)
	assert.Equal(t, "all units loaded", doctorCheck(t, h, "system.units").Message)

	// And when a job is wrong, after what is wrong with it: a warning is
	// a run too.
	h.Deps.Platform = "darwin"
	delete(h.Supervisor.Installed, "demo-backup.timer")
	jobs = doctorCheck(t, h, "system.units")
	assert.Equal(t, events.CheckWarn, jobs.Status, jobs.Message)
	assert.Contains(t, jobs.Message, "demo-backup.timer")
	assert.True(t, strings.HasSuffix(jobs.Message,
		"; "+macGuarantees+"; nothing converges until a login, since Docker Desktop starts at one"), jobs.Message)

	// A doctor that cannot settle the engine's CLI, run without root or
	// before `init` made its directory, cannot tell Docker Desktop from
	// another engine, and says what Docker Desktop would mean.
	h.Deps.EngineCLI = func(context.Context) (ports.EngineCLI, error) {
		return ports.EngineCLI{}, domain.Preflight(errors.New("permission denied"),
			"the docker CLI root runs is kept in /var/lib/demo/manager, which `init` creates")
	}
	jobs = doctorCheck(t, h, "system.units")
	assert.True(t, strings.HasSuffix(jobs.Message,
		"; "+macGuarantees+"; with Docker Desktop, nothing converges until a login, since it starts at one"),
		jobs.Message)
}

// And on every run means without --verbose: the report as `doctor` draws it
// by default, which folds each group whose checks all pass into one line,
// still shows what a Mac does without.
func TestAMacsDoctorShowsWhatAMacDoesWithoutUnasked(t *testing.T) {
	h := darwinInstalled(t)
	h.Deps.Supervisor = h.Supervisor
	units, err := h.Supervisor.Units(ports.UnitParams{Product: "demo"})
	require.NoError(t, err)
	require.NoError(t, h.Supervisor.InstallUnits(context.Background(), units, ports.EnableAll))

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, ui.Render(&out, ui.ModeRich, theme.New(false, true), report))
	assert.Contains(t, out.String(), "no container can route this Mac's traffic")
	assert.Contains(t, out.String(), "each schedule runs at the time it names")
	for _, r := range report.Results {
		if r.ID == "network.routing" || r.ID == "system.units" {
			assert.Equal(t, events.CheckOK, r.Status, "%s: stating a guarantee is not a finding", r.ID)
		}
	}
}

// What a container can route is the Mac's, not the release's, so a doctor
// that cannot read the release still says it.
func TestAMacsDoctorStatesWhatAContainerRoutesWithoutTheRelease(t *testing.T) {
	h := darwinInstalled(t)
	require.NoError(t, os.RemoveAll(h.Release.Root))

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	stated := slices.IndexFunc(report.Results, func(r events.CheckResult) bool {
		return strings.Contains(r.Message, "no container can route this Mac's traffic")
	})
	require.NotEqual(t, -1, stated, "a doctor that cannot read the release left the routing unsaid")
	assert.Equal(t, events.CheckOK, report.Results[stated].Status)

	h.Deps.Platform = "linux"
	report, err = ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	assert.False(t, slices.ContainsFunc(report.Results, func(r events.CheckResult) bool {
		return strings.Contains(r.Message, "route")
	}), "Linux was told what a Mac does without")

	// Nor the installation's: one whose state cannot be read is still on
	// this Mac.
	h.Deps.Platform = "darwin"
	require.NoError(t, os.WriteFile(h.Deps.Paths.InstallationState(), []byte("{not json"), 0o600))
	report, err = ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(report.Results, func(r events.CheckResult) bool {
		return strings.Contains(r.Message, "no container can route this Mac's traffic")
	}), "a doctor that cannot read the installation left the routing unsaid")
}

// operatorMeanwhile is a notifier that, once the start at boot has finished
// needing a human, has an operator put it right and apply before the start's
// own run returns: the window after its lock is released.
type operatorMeanwhile struct {
	t    *testing.T
	h    *harness
	done bool
}

func (n *operatorMeanwhile) Name() string { return "operator" }

func (n *operatorMeanwhile) Notify(ctx context.Context, ev events.Event) error {
	if n.done || ev.Kind != events.KindOperationFinished || ev.Status != string(domain.StatusManualIntervention) {
		return nil
	}
	n.done = true
	delete(n.h.Runtime.Fail, "Down")
	n.h.Runtime.OnCall = nil
	_, err := ops.ClearIntervention(ctx, n.h.Deps, ev.OpID)
	require.NoError(n.t, err)
	_, err = ops.Apply(ctx, n.h.Deps, ops.Options{})
	require.NoError(n.t, err)
	return nil
}

// The record is of the run the lock was held for: an operator's apply that
// succeeds after the start at boot released the lock is not undone by that
// start writing its record afterwards.
func TestAnOperatorsApplyAfterTheLockIsReleasedIsNotUndoneByTheRecord(t *testing.T) {
	ctx := context.Background()
	h := darwinInstalled(t)
	operator := &operatorMeanwhile{t: t, h: h}
	h.Deps.Notifier = operator
	failingFirstUp(h)
	failingTeardown(h)

	_, err := ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	require.Equal(t, domain.ExitManualIntervention, domain.ExitCode(err), "%v", err)
	require.True(t, operator.done, "the operator never ran")

	res, err := ops.Apply(ctx, h.Deps, ops.Options{Startup: true})
	require.NoError(t, err)
	assert.NotContains(t, res.Summary, "held", "the record of a run before the operator's apply held the boot after it")
}

// A schedule launchd has not loaded does not run until the next boot, so a
// job with its plist in place and enabled, but unloaded, is reported.
func TestAnUnloadedScheduleOnAMacIsReported(t *testing.T) {
	ctx := context.Background()
	h := darwinInstalled(t)
	h.Deps.Supervisor = h.Supervisor
	units, err := h.Supervisor.Units(ports.UnitParams{Product: "demo"})
	require.NoError(t, err)
	require.NoError(t, h.Supervisor.InstallUnits(ctx, units, ports.EnableAll))
	state, err := h.Supervisor.Status(ctx, "demo-backup.timer")
	require.NoError(t, err)
	state.Active, state.Sub = "inactive", "unloaded"
	h.Supervisor.States["demo-backup.timer"] = state

	got := doctorCheck(t, h, "system.units")
	assert.Equal(t, events.CheckWarn, got.Status, got.Message)
	assert.Contains(t, got.Message, "demo-backup.timer: not loaded")
	assert.Contains(t, got.Remedy, "init --repair --install-units")
}
