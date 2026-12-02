package suite

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/infra/tools"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// noSops is a machine with Docker and Compose and no sops on its PATH (#486).
type noSops struct{ infraexec.Runner }

func (r noSops) Look(name string) (string, error) {
	if name == "sops" {
		return "", domain.Preflight(domain.ErrToolMissing, "required tool %q was not found in PATH", name).
			WithHint("install %s and make sure it is on the PATH of the user running the manager", name)
	}
	return "/usr/bin/" + name, nil
}

func (r noSops) Run(_ context.Context, cmd infraexec.Command) (infraexec.Result, error) {
	if len(cmd.Argv) > 1 && cmd.Argv[1] == "compose" {
		return infraexec.Result{Stdout: "5.5.1\n"}, nil
	}
	return infraexec.Result{Stdout: `{"Client":{"Version":"29.7.2"},"Server":{"Version":"29.7.2"}}`}, nil
}

// init on a machine with no sops is refused before its first step, naming the
// tool, and leaves nothing behind: before, it ran six steps and failed at the
// recovery recipient with a hint that blamed the recipients (#486).
func TestInitWithoutSopsIsRefusedBeforeItChangesAnything(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.Deps.Tools = tools.NewRegistry(noSops{})

	files := func() []string {
		var out []string
		for _, dir := range []string{h.Paths.EtcDir, h.Paths.VarDir, h.Paths.RunDir, h.Paths.OptDir} {
			_ = filepath.WalkDir(dir, func(path string, e os.DirEntry, _ error) error {
				if e != nil {
					out = append(out, path)
				}
				return nil
			})
		}
		return out
	}
	before := files()

	for name, opts := range map[string]ops.InitOptions{
		"init":    {Product: "demo", NoRecoveryKey: true},
		"dry run": {Product: "demo", NoRecoveryKey: true, Options: ops.Options{DryRun: true}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ops.Init(ctx, h.Deps, opts)
			require.Error(t, err)
			assert.ErrorIs(t, err, domain.ErrPreflight)
			assert.Contains(t, err.Error(), `"sops" was not found in PATH`)

			exists, err := h.Deps.State.InstallationExists(ctx)
			require.NoError(t, err)
			assert.False(t, exists, "a refused init created an installation")
			assert.Equal(t, before, files(), "a refused init wrote under the product's directories")
		})
	}
}

// A repair is held to the same tools, and a refused one leaves the
// installation's state as it was.
func TestARepairWithoutSopsLeavesTheInstallationAsItWas(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.install()
	before, err := os.ReadFile(h.Paths.InstallationState())
	require.NoError(t, err)
	h.Deps.Tools = tools.NewRegistry(noSops{})

	_, err = ops.Init(ctx, h.Deps, ops.InitOptions{Product: "demo", NoRecoveryKey: true, Repair: true})
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrPreflight)
	assert.Contains(t, err.Error(), `"sops" was not found in PATH`)
	after, err := os.ReadFile(h.Paths.InstallationState())
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "a refused repair changed the installation's state")
}

// init holds the runtime it will use to that runtime's tools, though another
// this manager drives is ready: doctor with no installation needs only one.
func TestInitHoldsTheRuntimeItWillUseToItsTools(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	ready := runtimeNamingTools{h.Runtime, "first", nil}
	unready := runtimeNamingTools{h.Runtime, "second", []string{"no-such-tool"}}
	h.Deps.Runtime, h.Deps.Runtimes = ready, []ports.Runtime{ready, unready}

	_, err := ops.Init(ctx, h.Deps, ops.InitOptions{
		Product: "demo", NoRecoveryKey: true, ReleasePath: testBundlePath(t), Runtime: "second",
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrPreflight)
	assert.Contains(t, err.Error(), "no-such-tool")
	exists, err := h.Deps.State.InstallationExists(ctx)
	require.NoError(t, err)
	assert.False(t, exists, "init went on with the runtime it will use unfit")
}

// A deadline that passes during the tool checks leaves them unfinished, which
// is not the same as passed.
func TestInitWhoseToolChecksRunOutOfTimeIsRefused(t *testing.T) {
	h := newHarness(t)
	h.Deps.Tools = tools.NewRegistry(noSops{})
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	_, err := ops.Init(ctx, h.Deps, ops.InitOptions{Product: "demo", NoRecoveryKey: true})
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrPreflight)
	assert.Contains(t, err.Error(), "did not finish")
}

// onDesktop is a Mac's wiring: every docker command first settles the CLI root
// runs into the manager directory, which the engine refuses while `init` has
// not created it, as dockerdesktop.Engine.Settle does.
type onDesktop struct {
	infraexec.Runner
	managerDir string
	refuse     error // a refusal once the directory exists
}

func (r onDesktop) settle(context.Context) (ports.EngineCLI, error) {
	if r.refuse != nil {
		return ports.EngineCLI{}, r.refuse
	}
	if _, err := os.Stat(r.managerDir); err != nil {
		return ports.EngineCLI{}, domain.Preflight(fmt.Errorf("%w: %w", domain.ErrEngineUnsettled, err),
			"the docker CLI root runs is kept in %s, which `init` creates", r.managerDir)
	}
	return ports.EngineCLI{Path: "/usr/bin/docker"}, nil
}

func (r onDesktop) Look(name string) (string, error) {
	if name == "docker" {
		cli, err := r.settle(context.Background())
		return cli.Path, err
	}
	return r.Runner.Look(name)
}

// macHarness is a harness on a fresh Mac: no VarDir, and the engine of
// onDesktop over the tools runner given.
func macHarness(t *testing.T, wrap func(infraexec.Runner) infraexec.Runner) *harness {
	t.Helper()
	h := newHarness(t)
	require.NoError(t, os.RemoveAll(h.Paths.VarDir))
	desktop := onDesktop{wrap(infraexec.New()), h.Paths.ManagerDir(), nil}
	h.Deps.Tools = tools.NewRegistry(desktop)
	h.Deps.EngineCLI = desktop.settle
	return h
}

// treeUnder lists every entry under the product's directories.
func treeUnder(h *harness) []string {
	var out []string
	for _, dir := range []string{h.Paths.EtcDir, h.Paths.VarDir, h.Paths.RunDir, h.Paths.OptDir} {
		_ = filepath.WalkDir(dir, func(path string, e os.DirEntry, _ error) error {
			if e != nil {
				out = append(out, path)
			}
			return nil
		})
	}
	return out
}

// init on a fresh Mac gets past its own tool checks: it creates the directory
// root's docker CLI is settled into before them, which the checks then settle
// and check, as the steps' first docker command did before #489.
func TestInitOnAFreshMacPassesItsToolChecks(t *testing.T) {
	h := macHarness(t, func(r infraexec.Runner) infraexec.Runner { return toolsHere{r} })
	h.setHookEnv()
	realIdentity(t, h)

	_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{Product: "demo", NoRecoveryKey: true})
	require.NoError(t, err)
	assert.DirExists(t, h.Paths.ManagerDir())
}

// A Mac's init refused by a check has created the two directories the CLI is
// settled into, with their managed modes, and nothing else: no step ran.
func TestARefusedInitOnAMacCreatesOnlyTheEnginesDirectories(t *testing.T) {
	ctx := context.Background()
	h := macHarness(t, func(r infraexec.Runner) infraexec.Runner { return noSops{r} })
	before := treeUnder(h)

	_, err := ops.Init(ctx, h.Deps, ops.InitOptions{Product: "demo", NoRecoveryKey: true})
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrPreflight)
	assert.Contains(t, err.Error(), `"sops" was not found in PATH`)
	assert.NotContains(t, err.Error(), "which `init` creates", "the docker checks did not settle the CLI")

	exists, err := h.Deps.State.InstallationExists(ctx)
	require.NoError(t, err)
	assert.False(t, exists, "a refused init created an installation")
	assert.ElementsMatch(t, append(before, h.Paths.VarDir, h.Paths.ManagerDir()), treeUnder(h))
	for _, dir := range h.Paths.ManagedDirs() {
		if dir.Path == h.Paths.VarDir || dir.Path == h.Paths.ManagerDir() {
			info, err := os.Stat(dir.Path)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(dir.Mode), info.Mode().Perm(), dir.Path)
		}
	}
}

// A refused `init --repair` on a Mac leaves the directories it found as it
// found them: the two it creates before its checks are created only when
// missing, and correcting an existing one's mode is the repair's own step.
func TestARefusedRepairOnAMacLeavesExistingDirectoriesAlone(t *testing.T) {
	ctx := context.Background()
	h := macHarness(t, func(r infraexec.Runner) infraexec.Runner { return noSops{r} })
	require.NoError(t, os.MkdirAll(h.Paths.ManagerDir(), 0o755))
	require.NoError(t, os.Chmod(h.Paths.VarDir, 0o755))
	require.NoError(t, os.Chmod(h.Paths.ManagerDir(), 0o755))

	_, err := ops.Init(ctx, h.Deps, ops.InitOptions{Product: "demo", NoRecoveryKey: true, Repair: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"sops" was not found in PATH`)
	for _, dir := range []string{h.Paths.VarDir, h.Paths.ManagerDir()} {
		info, err := os.Stat(dir)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o755), info.Mode().Perm(), "a refused repair changed the mode of %s", dir)
	}
}

// A path init cannot use for one of the two directories is refused before
// createEngineDirs looks at it: the installation's own check reads the manager
// directory's installation.json, and names the path that failed.
func TestAnEngineDirectoryThatIsAFileIsRefusedByName(t *testing.T) {
	h := macHarness(t, func(r infraexec.Runner) infraexec.Runner { return toolsHere{r} })
	require.NoError(t, os.MkdirAll(h.Paths.VarDir, 0o750))
	require.NoError(t, os.WriteFile(h.Paths.ManagerDir(), []byte("not a directory"), 0o644))

	_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{Product: "demo", NoRecoveryKey: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), h.Paths.ManagerDir()+"/installation.json")
	assert.Contains(t, err.Error(), "not a directory")
	assert.NotContains(t, err.Error(), "which `init` creates", "a docker check reported what the directory refused")
}

// A plan on a fresh Mac creates nothing, so root's docker CLI cannot be
// settled yet: its docker checks warn, as doctor's do, and the plan goes on.
func TestAPlanOfInitOnAFreshMacCreatesNothing(t *testing.T) {
	h := macHarness(t, func(r infraexec.Runner) infraexec.Runner { return toolsHere{r} })
	before := treeUnder(h)

	_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{
		Product: "demo", NoRecoveryKey: true, Options: ops.Options{DryRun: true},
	})
	require.NoError(t, err)
	assert.Equal(t, before, treeUnder(h), "a plan created a directory")
	assert.NoDirExists(t, h.Paths.VarDir)
}

// doctor with no installation on a fresh Mac creates nothing, and the docker
// and compose checks, which cannot run until init creates the manager
// directory, warn rather than fail.
func TestDoctorOnAFreshMacWarnsThatInitChecksDocker(t *testing.T) {
	h := macHarness(t, func(r infraexec.Runner) infraexec.Runner { return toolsHere{r} })

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	seen := 0
	for _, r := range report.Results {
		if r.ID == "tools.docker" || r.ID == "tools.compose" {
			seen++
			assert.Equal(t, events.CheckWarn, r.Status, r.ID)
			assert.Contains(t, r.Message, "once it creates "+h.Paths.ManagerDir(), r.ID)
		}
	}
	assert.Equal(t, 2, seen, "doctor ran no docker or compose check")
	assert.NoDirExists(t, h.Paths.VarDir, "doctor created a directory")
}

// Only "not yet" is a warning: a Mac whose engine refuses its CLI for another
// reason still fails doctor's docker and compose checks.
func TestDoctorOnAMacStillFailsAnEngineThatRefusesItsCLI(t *testing.T) {
	h := newHarness(t)
	desktop := onDesktop{toolsHere{infraexec.New()}, h.Paths.ManagerDir(),
		domain.Preflight(domain.ErrToolMissing, "root does not run docker at /usr/local/bin/docker: the admin user can replace it")}
	h.Deps.Tools = tools.NewRegistry(desktop)
	h.Deps.EngineCLI = desktop.settle

	for _, id := range []string{"tools.docker", "tools.compose"} {
		check := doctorCheck(t, h, id)
		assert.Equal(t, events.CheckFail, check.Status, id)
		assert.Contains(t, check.Message, "the admin user can replace it", id)
	}
}

// On Linux, where root runs the docker CLI on PATH, a refused init on a fresh
// machine has created nothing at all, the directory a Mac's CLI is kept in
// included.
func TestARefusedInitOnAFreshLinuxMachineCreatesNothing(t *testing.T) {
	h := newHarness(t)
	require.NoError(t, os.RemoveAll(h.Paths.VarDir))
	h.Deps.Tools = tools.NewRegistry(noSops{})
	before := treeUnder(h)

	_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{Product: "demo", NoRecoveryKey: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"sops" was not found in PATH`)
	assert.Equal(t, before, treeUnder(h), "a refused init wrote under the product's directories")
	assert.NoDirExists(t, h.Paths.VarDir)
}
