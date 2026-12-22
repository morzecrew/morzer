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
	got := (&Deps{}).configTarget("/etc/demo/app/10-main.json")
	if runtime.GOOS != "windows" {
		assert.Equal(t, "/etc/demo/app/10-main.json", got)
		return
	}
	root := domain.MachineRoot()
	require.True(t, filepath.IsAbs(root), "the machine's root %q", root)
	assert.Equal(t, filepath.Join(root, "etc", "demo", "app", "10-main.json"), got)
}

// --root's prefix outranks the machine's root, on every OS.
func TestRootsPrefixOutranksTheMachinesRoot(t *testing.T) {
	prefix := t.TempDir()
	assert.Equal(t, filepath.Join(prefix, "etc", "demo", "x.json"),
		(&Deps{TargetPrefix: prefix}).configTarget("/etc/demo/x.json"))
}

// No spelling of a target climbs out of its tree: ".." is cleaned as a rooted
// path, and a backslash is a separator where Windows reads it as one.
func TestAConfigurationTargetDoesNotClimbOutOfItsTree(t *testing.T) {
	tree := t.TempDir()
	d := &Deps{TargetPrefix: tree}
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
	d := &Deps{Paths: domain.PathsUnder(tree, "demo"), TargetPrefix: tree}
	target := d.configTarget("/etc/demo/x.json")
	require.NoError(t, d.keepReplaced(&engine.State{OpID: "op_1"}, target, configBackup{Content: []byte("x")}))
	rel := domain.Release{Manifest: domain.Manifest{Configuration: []domain.ConfigurationFile{{Target: "/etc/demo/x.json"}}}}
	assert.Empty(t, d.keptCopiesNote(rel), "rollback reported a target it renders as one it leaves")
}

// A copy keeps its target's drive, so rollback names the target on that drive
// and not on the copies' own: --config may name a tree on one drive while the
// configuration is under the machine's root on another.
func TestAKeptCopyKeepsItsTargetsDrive(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows paths have a drive")
	}
	d := &Deps{Paths: domain.PathsUnder(t.TempDir(), "demo"), TargetPrefix: `Z:\`}
	target := d.configTarget("/etc/demo/x.json")
	require.Equal(t, `Z:\etc\demo\x.json`, target)
	require.NoError(t, d.keepReplaced(&engine.State{OpID: "op_1"}, target, configBackup{Content: []byte("x")}))
	assert.FileExists(t, filepath.Join(d.replacedDir("op_1"), "Z$", "etc", "demo", "x.json"))
	rel := domain.Release{Manifest: domain.Manifest{Configuration: []domain.ConfigurationFile{{Target: "/etc/demo/x.json"}}}}
	assert.Empty(t, d.keptCopiesNote(rel), "rollback named the target on the copies' drive")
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

// On Windows 0.27.0 wrote a target where the manifest named it, not under the
// machine's root (#895). What it converged rendered nothing where this
// manager writes, so a file there is not the release's own until a later
// manager converges; under --root, and off Windows, both wrote the same path.
func TestAReleaseZeroTwentySevenConvergedOnWindowsRenderedNothingHere(t *testing.T) {
	ctx := context.Background()
	paths := domain.PathsUnder(t.TempDir(), "demo")
	d := &Deps{Paths: paths, State: state.New(paths), Platform: "windows"}
	converged := func(op domain.OperationType, by string) {
		require.NoError(t, d.State.AppendOperation(ctx, domain.OperationRecord{
			SchemaVersion: 1, ID: "op_" + by, Type: op, Status: domain.StatusSucceeded,
			StartedAt: domain.NewTime(time.Now()), ManagerVersion: by,
		}))
	}
	converged(domain.OpTypeApply, "0.27.0")
	got, err := d.everConverged(ctx)
	require.NoError(t, err)
	assert.False(t, got, "0.27.0's render counted as this manager's on Windows")

	d.Platform = "linux"
	got, err = d.everConverged(ctx)
	require.NoError(t, err)
	assert.True(t, got, "0.27.0's render wrote the same path on Linux")

	d.Platform, d.TargetPrefix = "windows", t.TempDir()
	got, err = d.everConverged(ctx)
	require.NoError(t, err)
	assert.True(t, got, "0.27.0's render wrote the same path under --root")
	d.TargetPrefix = ""

	d.Platform = "windows"
	converged(domain.OpTypeStart, "0.27.1")
	got, err = d.everConverged(ctx)
	require.NoError(t, err)
	assert.True(t, got, "a later manager's start, which renders, did not count")
}
