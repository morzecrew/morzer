package suite

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/release"
)

// anotherTree is the refusal a runtime gives while it runs the product for an
// installation in another tree.
var anotherTree = domain.Preflight(nil,
	"SCM runs Morzer.demo.app for the machine's installation of demo, and a host runs demo from one tree only")

// A host runs a product from one tree only, so `init` of a tree whose product
// the runtime runs for another is refused before it creates anything: no
// identity, no installation, no journal (#871 to #874). A probe that cannot
// run refuses nothing.
func TestInitIsRefusedWhileAnotherTreeRunsTheProduct(t *testing.T) {
	ctx := context.Background()
	opts := ops.InitOptions{Product: "demo", NoRecoveryKey: true, GenerateSecrets: true}

	refused := newHarness(t)
	refused.Runtime.Fail["ProbeTrees"] = anotherTree
	_, err := ops.Init(ctx, refused.Deps, opts)
	require.ErrorIs(t, err, domain.ErrPreflight)
	assert.Equal(t, domain.ExitPreflight, domain.ExitCode(err))
	assert.Equal(t, domain.AsError(anotherTree).Message, domain.AsError(err).Message)
	assert.NoFileExists(t, refused.Paths.AgeIdentityFile())
	exists, err := refused.Deps.State.InstallationExists(ctx)
	require.NoError(t, err)
	assert.False(t, exists)
	journal, err := refused.Deps.State.Operations(ctx, ops.OperationFilterAll())
	require.NoError(t, err)
	assert.Empty(t, journal, "the refusal was journaled")

	// Chosen by the release it stages, as by a plan of a release elsewhere,
	// the runtime is asked before the installation is written.
	late := newHarness(t)
	realIdentity(t, late)
	late.Runtime.Fail["ProbeTrees"] = anotherTree
	src := filepath.Join(t.TempDir(), "bundle-1.2.0")
	copyBundle(t, testBundlePath(t), src)
	retargetManifest(t, src, late.Root)
	_, err = ops.Init(ctx, late.Deps, ops.InitOptions{Product: "demo", NoRecoveryKey: true, ReleasePath: src})
	require.ErrorIs(t, err, domain.ErrPreflight)
	exists, err = late.Deps.State.InstallationExists(ctx)
	require.NoError(t, err)
	assert.False(t, exists)

	unasked := newHarness(t)
	realIdentity(t, unasked)
	// As a Mac's docker CLI is, until init creates the directory it is kept
	// in: a preflight refusal, which the probe could not get past.
	unsettled := domain.Preflight(fmt.Errorf("%w: no such directory", domain.ErrEngineUnsettled),
		"the docker CLI root runs is kept in %s, which `init` creates", unasked.Paths.ManagerDir())
	unasked.Runtime.Fail["ProbeTrees"] = domain.RuntimeError(unsettled, "cannot ask the Docker daemon which projects it runs")
	_, err = ops.Init(ctx, unasked.Deps, opts)
	require.NoError(t, err, "a probe that could not run refused init")
}

// Every command that brings the product up, or runs a task, is refused the
// same way, a plan included, before it journals anything or asks the runtime
// to change anything; so is a render of its secrets, before a file is
// written. What takes it down is not: removing one of the two trees is the
// way out the refusal names (#871 to #874).
func TestBringingUpIsRefusedWhileAnotherTreeRunsTheProduct(t *testing.T) {
	ctx := context.Background()
	h := taskHarness(t, "", reindexTask)
	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	_, err = ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)

	refused := func(commands map[string]func() error) {
		t.Helper()
		h.Runtime.Fail["ProbeTrees"] = anotherTree
		defer delete(h.Runtime.Fail, "ProbeTrees")
		journal, err := h.Deps.State.Operations(ctx, ops.OperationFilterAll())
		require.NoError(t, err)
		before := len(h.Runtime.Calls)
		for name, run := range commands {
			err := run()
			require.Error(t, err, "%s went ahead", name)
			assert.Equal(t, domain.AsError(anotherTree).Message, domain.AsError(err).Message, name)
			assert.Equal(t, domain.ExitPreflight, domain.ExitCode(err), name)
		}
		assert.Empty(t, h.callsSince(before), "a refused command asked the runtime to change something")
		after, err := h.Deps.State.Operations(ctx, ops.OperationFilterAll())
		require.NoError(t, err)
		assert.Len(t, after, len(journal), "a refusal was journaled")
	}
	upgrade := stageRecoverableUpgradeSource(t, h)
	refused(map[string]func() error{
		"apply":      func() error { _, err := ops.Apply(ctx, h.Deps, ops.Options{}); return err },
		"apply plan": func() error { _, err := ops.Apply(ctx, h.Deps, ops.Options{DryRun: true}); return err },
		"start":      func() error { _, err := ops.Start(ctx, h.Deps, ops.Options{}); return err },
		"update": func() error {
			_, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: upgrade})
			return err
		},
		"restore": func() error {
			_, err := ops.Restore(ctx, h.Deps, ops.RestoreOptions{
				Options: ops.Options{Force: true}, ConfirmedInstallationID: inst.ID,
			})
			return err
		},
		"task run": func() error {
			_, err := ops.RunTask(ctx, h.Deps, ops.TaskOptions{Name: "reindex"})
			return err
		},
	})
	_, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: upgrade})
	require.NoError(t, err)
	refused(map[string]func() error{
		"rollback": func() error { _, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{}); return err },
	})

	h.Runtime.Fail["ProbeTrees"] = anotherTree
	require.NoError(t, os.RemoveAll(h.Paths.SecretsRenderDir()))
	schema, err := release.LoadSecretSchema(h.Release)
	require.NoError(t, err)
	_, err = h.Deps.RenderSecrets(ctx, schema)
	require.ErrorIs(t, err, domain.ErrPreflight)
	assert.NoDirExists(t, h.Paths.SecretsRenderDir(), "a refused render wrote the secrets")

	_, err = ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err, "a stop was refused")
	_, err = ops.Remove(ctx, h.Deps, ops.RemoveOptions{Options: ops.Options{Force: true}, ConfirmedInstallationID: inst.ID})
	require.NoError(t, err, "the removal the refusal names was refused")
}
