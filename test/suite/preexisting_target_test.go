package suite

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// RFC 0048: a release that adds a configuration target where a file already
// is. The installed release never rendered the path, so the drift checks
// cannot see the file, and the update used to replace it and keep nothing.

const proxyRendered = "server_name demo;\n"

// addedTarget is the configuration target addTarget declares, as a manifest
// names it: a harness renders it under its Root.
const addedTarget = "/etc/nginx/conf.d/demo.conf"

// addTarget declares addedTarget in a bundle.
func addTarget(t *testing.T, bundle string) {
	t.Helper()
	path := filepath.Join(bundle, "manifest.yaml")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	block := "  - template: templates/proxy.conf.tmpl\n    target: " + addedTarget + "\n"
	out := strings.Replace(string(data), "configuration:\n", "configuration:\n"+block, 1)
	require.NotEqual(t, string(data), out, "manifest has no configuration block")
	require.NoError(t, os.WriteFile(path, []byte(out), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(bundle, "templates", "proxy.conf.tmpl"),
		[]byte(proxyRendered), 0o644))
}

func writeOperatorFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func renderPlanStep(t *testing.T, h *harness) events.PlanStep {
	t.Helper()
	plans := h.Events.OfKind(events.KindPlan)
	require.NotEmpty(t, plans)
	for _, step := range plans[len(plans)-1].Plan {
		if step.ID == "render-configuration" {
			return step
		}
	}
	t.Fatal("the plan has no render-configuration step")
	return events.PlanStep{}
}

func TestAnUpdateKeepsAFileAtANewTargetAndSaysWhere(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	ctx := context.Background()
	src := stageRecoverableUpgradeSource(t, h)
	addTarget(t, src)
	target := filepath.Join(h.Root, addedTarget)
	writeOperatorFile(t, target, "the operator's own block\n")

	_, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src, Options: ops.Options{DryRun: true}})
	require.NoError(t, err)
	assert.Contains(t, renderPlanStep(t, h).Description, target+" exists, and 1.2.0 does not render it")
	assert.Equal(t, "the operator's own block\n", readFile(t, target), "a plan replaced the file")

	res, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	copied := filepath.Join(h.Paths.VarDir, "replaced", res.Record.ID, target)
	assert.Equal(t, proxyRendered, readFile(t, target))
	assert.Equal(t, "the operator's own block\n", readFile(t, copied), "the file was replaced and not kept")
	info, err := os.Stat(copied)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	assert.Contains(t, res.Summary, copied, "the summary does not say where the old file is")

	back, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{Options: ops.Options{Force: true}})
	require.NoError(t, err)
	assert.Contains(t, back.Summary, copied, "rollback does not name the copy of a file 1.2.0 does not render")
}

// A file that already holds what the release renders loses nothing, so it is
// neither named nor copied.
func TestAnUpdateLeavesAFileThatAlreadyMatches(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	ctx := context.Background()
	src := stageUpgradeSource(t, h)
	addTarget(t, src)
	target := filepath.Join(h.Root, addedTarget)
	writeOperatorFile(t, target, proxyRendered)

	res, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	assert.NotContains(t, res.Summary, "replaced")
	assert.NoDirExists(t, filepath.Join(h.Paths.VarDir, "replaced"))
}

// A failed update puts the file back through the render step's compensator,
// so the copy it kept would only be a second, misleading one.
func TestAFailedUpdateRestoresTheFileAndKeepsNoCopy(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	ctx := context.Background()
	src := stageUpgradeSource(t, h)
	addTarget(t, src)
	target := filepath.Join(h.Root, addedTarget)
	writeOperatorFile(t, target, "the operator's own block\n")
	h.Runtime.Fail["Pull"] = domain.RuntimeError(nil, "injected: registry unreachable")

	res, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.Error(t, err)
	assert.Equal(t, "the operator's own block\n", readFile(t, target))
	assert.NoDirExists(t, filepath.Join(h.Paths.VarDir, "replaced", res.Record.ID))
}

// Decision 4: an unattended tick holds, as it does for drift, and installs once
// the file is gone.
func TestAFileAtANewTargetHoldsAnUnattendedUpdate(t *testing.T) {
	h, _, _, _ := followingHarnessWith(t, func(t *testing.T, dir string) {
		recoverableUpdate(t, dir)
		addTarget(t, dir)
	})
	target := filepath.Join(h.Root, addedTarget)
	h.setHookEnv()
	applyBaseline(t, h)
	armAutoApply(t, h)
	ctx := context.Background()
	writeOperatorFile(t, target, "the operator's own block\n")

	res, err := ops.RunUnattended(ctx, h.Deps, ops.UnattendedOptions{})
	require.NoError(t, err, "a held tick must exit 0")
	assert.False(t, res.Applied, "the tick replaced a file nobody was watching")
	assert.Contains(t, res.Assessment.Why(), target)
	assert.Contains(t, res.Assessment.Why(), "morzer update --dry-run")
	assert.Equal(t, "the operator's own block\n", readFile(t, target))

	require.NoError(t, os.Remove(target))
	res, err = ops.RunUnattended(ctx, h.Deps, ops.UnattendedOptions{})
	require.NoError(t, err)
	assert.True(t, res.Applied, "the tick still held once the file was gone: %s", res.Assessment.Why())
}

// `init --release` records a release before anything renders it, so the first
// apply treats every target as new and keeps a file it finds there.
func TestTheFirstApplyKeepsAFileAtItsTarget(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	target := applicationTarget(h)
	writeOperatorFile(t, target, "written before the first apply\n")

	res, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	copied := filepath.Join(h.Paths.VarDir, "replaced", res.Record.ID, target)
	assert.Equal(t, "written before the first apply\n", readFile(t, copied))
	assert.Contains(t, res.Summary, copied)

	// Converged now, so the release owns its target and a second apply keeps
	// nothing, edited file or not.
	writeOperatorFile(t, target, "edited after\n")
	res, err = ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.NotContains(t, res.Summary, "kept at")
}

// A plain restore puts back data and renders no configuration, so it is not
// what makes the release own its targets: after one, over an apply an older
// manager rendered outside the tree (#897), a file at a target is still kept.
// A start renders them, and the release owns them from there.
func TestARestoreDoesNotMakeATargetTheReleases(t *testing.T) {
	h := newHarness(t)
	inst := h.install()
	h.setHookEnv()
	ctx := context.Background()
	current := h.Deps.ManagerVersion
	h.Deps.ManagerVersion = domain.MustParseVersion("0.27.0")
	applyBaseline(t, h)
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	h.Deps.ManagerVersion = current

	_, err = ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	_, err = ops.Restore(ctx, h.Deps, ops.RestoreOptions{
		Options:                 ops.Options{Force: true},
		ConfirmedInstallationID: inst.ID,
	})
	require.NoError(t, err)
	target := applicationTarget(h)
	writeOperatorFile(t, target, "there before the start\n")

	res, err := ops.Start(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Equal(t, "there before the start\n",
		readFile(t, filepath.Join(h.Paths.VarDir, "replaced", res.Record.ID, target)))

	writeOperatorFile(t, target, "edited after\n")
	res, err = ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.NotContains(t, res.Summary, "kept at", "the start rendered the target and did not count")
}

// An undo that cannot put a file back keeps the copy: it may be the only one.
func TestAFailedUpdateThatCannotRestoreKeepsTheCopy(t *testing.T) {
	requireNonRoot(t)
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	ctx := context.Background()
	src := stageUpgradeSource(t, h)
	addTarget(t, src)
	target := filepath.Join(h.Root, addedTarget)
	writeOperatorFile(t, target, "the operator's own block\n")
	dir := filepath.Dir(target)
	h.Runtime.Fail["Pull"] = domain.RuntimeError(nil, "injected: registry unreachable")
	h.Runtime.OnCall = func(method string) {
		if method == "Pull" {
			require.NoError(t, os.Chmod(dir, 0o500))
		}
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	res, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.Error(t, err)
	kept := filepath.Join(h.Paths.VarDir, "replaced", res.Record.ID)
	assert.Equal(t, "the operator's own block\n", readFile(t, filepath.Join(kept, target)),
		"the undo removed the only copy")
	assert.Contains(t, err.Error(), kept, "the failure does not say where the copy is")
}

// A file can appear after the tick checked and before the render: the
// unattended update refuses it rather than replace it with nobody watching.
func TestAnUnattendedUpdateRefusesAFileThatAppearedAfterTheCheck(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	src := stageUpgradeSource(t, h)
	addTarget(t, src)
	target := filepath.Join(h.Root, addedTarget)
	writeOperatorFile(t, target, "written while the backup ran\n")

	_, err := ops.Update(context.Background(), h.Deps,
		ops.UpdateOptions{Ref: src, Options: ops.Options{Unattended: true}})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Error(), "an unattended update does not replace it")
	assert.Equal(t, "written while the backup ran\n", readFile(t, target))
}

// The tick passes that it is unattended, so a file that appears once its gate
// has passed is refused by the render rather than replaced.
func TestATickRefusesAFileThatAppearsAfterItsGate(t *testing.T) {
	h, _, _, _ := followingHarnessWith(t, func(t *testing.T, dir string) {
		recoverableUpdate(t, dir)
		addTarget(t, dir)
	})
	target := filepath.Join(h.Root, addedTarget)
	h.setHookEnv()
	applyBaseline(t, h)
	armAutoApply(t, h)
	// The tick's first question to the engine is its own, before the gate
	// (RFC 0055 decision 29).
	statuses := 0
	h.Runtime.OnCall = func(method string) {
		if method == "Status" {
			statuses++
		}
		if method == "Status" && statuses > 1 && target != "" {
			if _, err := os.Stat(target); err != nil {
				writeOperatorFile(t, target, "written while the update ran\n")
			}
		}
	}

	res, err := ops.RunUnattended(context.Background(), h.Deps, ops.UnattendedOptions{})
	require.Error(t, err, "the file appeared before the gate, so the test proves nothing")
	assert.Contains(t, domain.AsError(err).Error(), "an unattended update does not replace it")
	assert.False(t, res.Applied, "the tick replaced a file that appeared after its gate")
	assert.Equal(t, "written while the update ran\n", readFile(t, target))
}

// Two spellings of one target are one file, written twice and kept and put
// back twice, so the second would replace the copy of the operator's file:
// refused before anything is written, whichever spelling comes first.
func TestARenderRefusesTwoSpellingsOfOneTarget(t *testing.T) {
	for _, otherFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("other spelling first: %v", otherFirst), func(t *testing.T) {
			h := newHarness(t)
			h.install()
			h.setHookEnv()
			applyBaseline(t, h)
			src := stageUpgradeSource(t, h)
			addTarget(t, src)
			target := filepath.Join(h.Root, addedTarget)
			path := filepath.Join(src, "manifest.yaml")
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			other := filepath.Dir(addedTarget) + "/./" + filepath.Base(addedTarget)
			block := "  - template: templates/other.conf.tmpl\n    target: " + other + "\n"
			at, with := "configuration:\n", "configuration:\n"+block
			if !otherFirst {
				at = "    target: " + addedTarget + "\n"
				with = at + block
			}
			out := strings.Replace(string(data), at, with, 1)
			require.NotEqual(t, string(data), out)
			require.NoError(t, os.WriteFile(path, []byte(out), 0o644))
			require.NoError(t, os.WriteFile(filepath.Join(src, "templates", "other.conf.tmpl"), []byte("other\n"), 0o644))
			writeOperatorFile(t, target, "the operator's own block\n")

			_, err = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src})
			require.Error(t, err)
			assert.Contains(t, domain.AsError(err).Error(), "the same file")
			assert.Equal(t, "the operator's own block\n", readFile(t, target))
		})
	}
}

// And one spelling written twice is refused the same way. Keyed by target, the
// second render used to replace the first unseen, so the file held whichever
// template came last.
func TestARenderRefusesOneTargetDeclaredTwice(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	src := stageUpgradeSource(t, h)
	addTarget(t, src)
	target := filepath.Join(h.Root, addedTarget)
	path := filepath.Join(src, "manifest.yaml")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	block := "  - template: templates/other.conf.tmpl\n    target: " + addedTarget + "\n"
	require.NoError(t, os.WriteFile(path,
		[]byte(strings.Replace(string(data), "configuration:\n", "configuration:\n"+block, 1)), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(src, "templates", "other.conf.tmpl"), []byte("other\n"), 0o644))
	writeOperatorFile(t, target, "the operator's own block\n")

	_, err = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Error(), target+" is declared twice")
	assert.Equal(t, "the operator's own block\n", readFile(t, target))

	_, err = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src, Options: ops.Options{DryRun: true}})
	require.NoError(t, err)
	assert.Contains(t, renderPlanStep(t, h).Description, "cannot render: configuration target "+target+" is declared twice",
		"the plan showed one of the two renders as the file")
}

// A rollback that returns to a release declaring a target the release it
// leaves does not render counts a file there as an update does: the plan names
// it, and the render keeps a copy and says where.
func TestARollbackKeepsAFileTheReleaseItLeavesDoesNotRender(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	ctx := context.Background()
	src := stageRecoverableUpgradeSource(t, h)
	addTarget(t, src)
	target := filepath.Join(h.Root, addedTarget)
	_, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	// 1.4.0 stops rendering the target, and the file stays.
	next := stageRecoverableUpgradeSource(t, h)
	manifest := filepath.Join(next, "manifest.yaml")
	data, err := os.ReadFile(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(manifest,
		[]byte(strings.Replace(string(data), "  version: 1.3.0\n", "  version: 1.4.0\n", 1)), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(next, "VERSION"), []byte("1.4.0\n"), 0o644))
	_, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: next})
	require.NoError(t, err)
	writeOperatorFile(t, target, "the operator's own block\n")

	back := ops.RollbackOptions{Options: ops.Options{Force: true, DryRun: true}}
	_, err = ops.Rollback(ctx, h.Deps, back)
	require.NoError(t, err)
	assert.Contains(t, renderPlanStep(t, h).Description, target+" exists, and 1.4.0 does not render it")

	back.DryRun = false
	res, err := ops.Rollback(ctx, h.Deps, back)
	require.NoError(t, err)
	copied := filepath.Join(h.Paths.VarDir, "replaced", res.Record.ID, target)
	assert.Equal(t, proxyRendered, readFile(t, target))
	assert.Equal(t, "the operator's own block\n", readFile(t, copied), "the file was replaced and not kept")
	assert.Contains(t, res.Summary, copied, "the summary does not say where the old file is")
}
