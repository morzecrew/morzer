package suite

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	launchdruntime "github.com/morzecrew/morzer/internal/adapters/runtime/launchd"
	"github.com/morzecrew/morzer/internal/adapters/runtime/quadlet"
	"github.com/morzecrew/morzer/internal/domain"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// A runtime narrowed to the platforms it runs on (RFC 0084 P1): `init` counts
// the declared runtimes by platform, and an installation's runtime stays where
// it runs.

// everyAdapter is what the CLI hands Deps.KnownRuntimes: every runtime this
// build has, inert, whichever this host drives.
func everyAdapter() []ports.Runtime {
	return []ports.Runtime{compose.New(infraexec.New()), quadlet.New(infraexec.New()), launchdruntime.New()}
}

// runningOn makes a bundle made for Linux and a Mac whose compose runtime runs
// on runsOn alone, written as YAML, at the floor that reads the key.
func runningOn(t *testing.T, src, runsOn string) string {
	t.Helper()
	patchManifest(t, src, "requirements:\n", "requirements:\n  platforms: [linux, darwin]\n")
	patchManifest(t, src, `min_manager_version: "0.0.0"`,
		`min_manager_version: "`+domain.RuntimePlatformsMinManagerVersion+`"`)
	patchManifest(t, src, "runtimes:\n  compose:\n", "runtimes:\n  compose:\n    runs_on: "+runsOn+"\n")
	return src
}

// #656's release: Compose on Linux, and launchd, whose adapter runs it on a
// Mac alone. `init` takes Compose on Linux and launchd on a Mac with no
// --runtime; this Linux host cannot drive launchd, which canDrive says after
// the choice, as it always has.
func TestInitTakesTheOneRuntimeThatRunsOnThisPlatform(t *testing.T) {
	ctx := context.Background()
	fresh := func(platform string) (*harness, string) {
		h := newHarness(t)
		h.setHookEnv()
		realIdentity(t, h)
		h.Deps.Platform = platform
		h.Deps.KnownRuntimes = everyAdapter()
		src := filepath.Join(t.TempDir(), "bundle-1.2.0")
		copyBundle(t, testBundlePath(t), src)
		retargetManifest(t, src, h.Root)
		runningOn(t, src, "[linux]")
		patchManifest(t, src, "\nrequirements:\n", "  launchd:\n    files: [compose/compose.yaml]\n\nrequirements:\n")
		return h, src
	}
	initOn := func(h *harness, src string, dryRun bool) error {
		_, err := ops.Init(ctx, h.Deps, ops.InitOptions{
			Product: "demo", ReleasePath: src, NoRecoveryKey: true, GenerateSecrets: true,
			Options: ops.Options{DryRun: dryRun},
		})
		return err
	}

	for _, dryRun := range []bool{true, false} {
		h, src := fresh("linux")
		require.NoError(t, initOn(h, src, dryRun), "dry run %t", dryRun)
		if !dryRun {
			assert.Equal(t, "compose", installation(t, h).RuntimeName())
		}

		h, src = fresh("darwin")
		assert.ErrorContains(t, initOn(h, src, dryRun), "cannot drive the launchd runtime on this host",
			"dry run %t: a Mac takes launchd, not a question", dryRun)
	}
}

// Decision 2: Compose and Quadlet both run on Linux, so a release declaring
// both asks for --runtime whether this host drives Quadlet (a user) or not
// (root): the count never reads what the host drives.
func TestTwoRuntimesOnLinuxAskForRootAndForAUser(t *testing.T) {
	ctx := context.Background()
	for _, drives := range [][]string{{"compose"}, {"compose", "quadlet"}} {
		h := newHarness(t)
		h.setHookEnv()
		realIdentity(t, h)
		h.Deps.Platform = "linux"
		h.Deps.KnownRuntimes = everyAdapter()
		h.Deps.Runtimes = []ports.Runtime{h.Runtime}
		if len(drives) > 1 {
			h.Deps.Runtimes = append(h.Deps.Runtimes, runtimeNamingTools{h.Runtime, "quadlet", nil})
		}
		src := filepath.Join(t.TempDir(), "bundle-1.2.0")
		copyBundle(t, testBundlePath(t), src)
		retargetManifest(t, src, h.Root)
		patchManifest(t, src, "\nrequirements:\n", "  quadlet:\n    files: [compose/compose.yaml]\n\nrequirements:\n")

		for _, dryRun := range []bool{true, false} {
			_, err := ops.Init(ctx, h.Deps, ops.InitOptions{
				Product: "demo", ReleasePath: src, NoRecoveryKey: true, Options: ops.Options{DryRun: dryRun},
			})
			assert.ErrorContains(t, err, "this release declares 2 runtimes; choose one with --runtime",
				"drives %v, dry run %t", drives, dryRun)
		}
	}
}

// Decision 6: a release that narrows the installation's runtime away from this
// platform, while being made for it, is refused by update and by init
// --repair before anything is staged, and by apply when it is what runs.
func TestARuntimeNarrowedAwayFromThisPlatformIsRefused(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	realIdentity(t, h)
	h.Deps.Platform = "linux"
	current := func() string {
		t.Helper()
		rec, err := h.Deps.State.CurrentRelease(ctx)
		require.NoError(t, err)
		return rec.Version.String()
	}
	refused := func(err error) {
		t.Helper()
		require.ErrorIs(t, err, domain.ErrIncompatible)
		assert.Contains(t, err.Error(), "runs the compose runtime on darwin only, not on linux")
		assert.Contains(t, domain.AsError(err).Hint, "runtimes.compose.runs_on")
	}

	_, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: runningOn(t, stageUpgradeSource(t, h), "[darwin]")})
	refused(err)
	assert.Equal(t, "1.2.0", current())

	_, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: runningOn(t, stageUpgradeSource(t, h), "[linux]")})
	require.NoError(t, err, "a release that runs the installation's runtime here updates")
	assert.Equal(t, "1.3.0", current())

	_, err = ops.Init(ctx, h.Deps, ops.InitOptions{
		Product: "demo", Repair: true, NoRecoveryKey: true,
		ReleasePath: runningOn(t, asVersion(t, stageUpgradeSource(t, h), "1.3.1"), "[darwin]"),
	})
	refused(err)
	assert.Equal(t, "1.3.0", current())

	// Installed where it runs, then run here, as a restore onto another
	// platform would leave it: apply refuses to start it.
	h.Deps.Platform = "darwin"
	_, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{
		Ref: runningOn(t, asVersion(t, stageUpgradeSource(t, h), "1.3.2"), "[darwin]"),
	})
	require.NoError(t, err)
	h.Deps.Platform = "linux"
	ups := len(h.Runtime.UpOptions)
	_, err = ops.Apply(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runs the compose runtime on darwin only, not on linux")
	assert.Len(t, h.Runtime.UpOptions, ups, "a runtime narrowed away from this platform was started")
}
