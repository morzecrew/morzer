package suite

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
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
