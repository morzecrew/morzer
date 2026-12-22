package ops

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
)

// A configuration target lands in the tree it belongs to. On Windows that is
// %ProgramData%\morzer, whose DACL init sets: used as written, the target was
// \etc on the current drive, a folder any user may create first and own
// (#895). On Linux and a Mac the machine's root is "", and the target is the
// path the manifest names.
func TestAConfigurationTargetIsUnderTheMachinesRoot(t *testing.T) {
	got := (&Deps{Paths: domain.DefaultPaths("demo")}).configTarget("/etc/demo/app/10-main.json")
	if runtime.GOOS != "windows" {
		assert.Equal(t, "/etc/demo/app/10-main.json", got)
		return
	}
	root := domain.MachineRoot()
	require.True(t, filepath.IsAbs(root), "the machine's root %q", root)
	assert.Equal(t, filepath.Join(root, "etc", "demo", "app", "10-main.json"), got)
}

// A tree of its own holds its targets, whichever flag named it, and a user's
// tree does too: <PRODUCT>_CONFIG_FILE names the file there (#897).
func TestAConfigurationTargetIsUnderItsInstallationsTree(t *testing.T) {
	dir := t.TempDir()
	for _, paths := range []domain.Paths{
		domain.PathsUnder(dir, "demo"),
		domain.UserPaths(filepath.Join(dir, "data"), filepath.Join(dir, "run"), "demo"),
	} {
		d := &Deps{Paths: paths}
		assert.Equal(t, paths.ApplicationFile(), d.configTarget("/etc/demo/application.yaml"))
		assert.Equal(t, filepath.Join(paths.Root(), "etc", "nginx", "x.conf"), d.configTarget("/etc/nginx/x.conf"))
	}
}

// No spelling of a target climbs out of its tree: ".." is cleaned as a rooted
// path, and a backslash is a separator where Windows reads it as one.
func TestAConfigurationTargetDoesNotClimbOutOfItsTree(t *testing.T) {
	tree := t.TempDir()
	d := &Deps{Paths: domain.PathsUnder(tree, "demo")}
	assert.Equal(t, filepath.Join(tree, "etc", "demo", "x.json"), d.configTarget("/../../etc/demo/x.json"))
	for _, target := range []string{`/a\..\..\..\escape.json`, `/etc/../../../escape.json`, `//server/share/x.json`} {
		got := d.configTarget(target)
		rel, err := filepath.Rel(tree, got)
		require.NoError(t, err)
		assert.False(t, rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)),
			"%s resolved to %s, outside %s", target, got, tree)
	}
}

// A file the render replaces is kept, and rollback finds it as the target it
// renders, when the target has a drive: on Windows every target under a root
// has one, the machine's included (#895).
func TestAKeptCopyOfATargetUnderItsTreeIsFoundAgain(t *testing.T) {
	tree := t.TempDir()
	d := &Deps{Paths: domain.PathsUnder(tree, "demo")}
	target := d.configTarget("/etc/demo/x.json")
	require.NoError(t, d.keepReplaced(&engine.State{OpID: "op_1"}, target, configBackup{Content: []byte("x")}))
	rel := domain.Release{Manifest: domain.Manifest{Configuration: []domain.ConfigurationFile{{Target: "/etc/demo/x.json"}}}}
	assert.Empty(t, d.keptCopiesNote(rel), "rollback reported a target it renders as one it leaves")
}

// A copy keeps its target's drive, so rollback names the target on that drive
// and not on the copies' own.
func TestAKeptCopyKeepsItsTargetsDrive(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows paths have a drive")
	}
	d := &Deps{Paths: domain.PathsUnder(t.TempDir(), "demo")}
	require.NoError(t, d.keepReplaced(&engine.State{OpID: "op_1"}, `Z:\etc\demo\x.json`, configBackup{Content: []byte("x")}))
	assert.FileExists(t, filepath.Join(d.replacedDir("op_1"), "Z$", "etc", "demo", "x.json"))
	assert.Contains(t, d.keptCopiesNote(domain.Release{}), `Z:\etc\demo\x.json, which`,
		"rollback named the target on the copies' drive")
}

// A copy 0.27.0 kept has no drive, as its target had none: a first folder of
// one letter is that target's folder, not a drive.
func TestACopyKeptWithoutADriveNamesATargetWithoutOne(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows paths have a drive")
	}
	d := &Deps{Paths: domain.PathsUnder(t.TempDir(), "demo")}
	legacy := filepath.Join(d.replacedDir("op_1"), "c", "x.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacy), 0o700))
	require.NoError(t, os.WriteFile(legacy, []byte("x"), 0o600))
	note := d.keptCopiesNote(domain.Release{})
	assert.Contains(t, note, `\c\x.json, which`)
	assert.NotContains(t, note, `c:\x.json`)
}

// 0.27.0 and older wrote a target where the manifest named it, whatever root
// the tree was under (#895, #897). What one of them converged there rendered
// nothing where this manager writes, so a file there is not the release's own
// until a later manager converges. With no root, both write the same path.
func TestAReleaseAnOlderManagerConvergedUnderARootRenderedNothingThere(t *testing.T) {
	ctx := context.Background()
	under, machine := domain.PathsUnder(t.TempDir(), "demo"), domain.PathsUnder("", "demo")
	d := &Deps{State: state.New(under)}
	at := time.Now()
	converged := func(op domain.OperationType, by string) {
		at = at.Add(time.Second)
		require.NoError(t, d.State.AppendOperation(ctx, domain.OperationRecord{
			SchemaVersion: 1, ID: "op_" + by, Type: op, Status: domain.StatusSucceeded,
			StartedAt: domain.NewTime(at), ManagerVersion: by,
			Steps: []domain.StepRecord{{ID: renderConfigurationStep, Status: domain.StepSucceeded}},
		}))
	}
	counts := func(paths domain.Paths) bool {
		d.Paths = paths
		got, err := d.everConverged(ctx)
		require.NoError(t, err)
		return got
	}
	converged(domain.OpTypeApply, "0.26.0")
	converged(domain.OpTypeApply, "0.27.0")
	assert.False(t, counts(under), "an older manager's render counted as this one's")
	assert.True(t, counts(machine), "an older manager's render wrote the same path with no root")

	converged(domain.OpTypeStart, "0.27.1")
	assert.True(t, counts(under), "a later manager's start, which renders, did not count")
}

// A development build's records say 0.0.0, which is no older than this one.
func TestADevelopmentBuildsRenderCounts(t *testing.T) {
	assert.False(t, renderedBesideTheTree("0.0.0"))
	assert.False(t, renderedBesideTheTree(""))
	assert.True(t, renderedBesideTheTree("0.27.0"))
	assert.False(t, renderedBesideTheTree("0.28.0-rc.1"))
}
