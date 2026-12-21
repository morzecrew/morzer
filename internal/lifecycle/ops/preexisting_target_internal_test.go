package ops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
)

// No spelling of a target climbs out of the copies' directory, and a path is
// owned whatever its spelling.
func TestAKeptCopyStaysUnderItsDirectory(t *testing.T) {
	d := &Deps{Paths: domain.PathsUnder(t.TempDir(), "demo")}
	st := &engine.State{OpID: "op_1"}
	require.NoError(t, d.keepReplaced(st, "/../../escape/demo.conf", configBackup{Content: []byte("x")}))
	assert.FileExists(t, filepath.Join(d.replacedDir("op_1"), "escape", "demo.conf"))

	owned := ownedTargets{declared: map[string]bool{"/etc/b.conf": true}}
	assert.True(t, owned.owns("/etc/a/../b.conf"))
}

// A resume is a new operation: the copies its interrupted run kept are
// carried into it, so its summary still says where they are.
func TestAResumeCarriesTheCopiesItsRunKept(t *testing.T) {
	prior := &domain.OperationRecord{Flags: map[string]string{
		replacedFlag + "/etc/x.conf": "/var/lib/demo/replaced/op_0/etc/x.conf mode 0644",
		"skip_backup":                "true",
	}}
	flags := carryReplaced(map[string]string{"ref": "b"}, prior)
	assert.NotContains(t, flags, "skip_backup")
	assert.NotPanics(t, func() { carryReplaced(nil, prior) }, "a plain apply has no flags of its own")
	assert.Contains(t, replacedNote(flags), "/var/lib/demo/replaced/op_0/etc/x.conf")
}

// A directory of copies rollback cannot list is said, not skipped.
func TestRollbackSaysWhenItCannotListTheCopies(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory whatever its mode")
	}
	d := &Deps{Paths: domain.PathsUnder(t.TempDir(), "demo")}
	locked := filepath.Join(d.replacedDir("op_1"), "etc")
	require.NoError(t, os.MkdirAll(locked, 0o700))
	require.NoError(t, os.Chmod(locked, 0o000))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

	note := d.keptCopiesNote(domain.Release{})
	assert.True(t, strings.Contains(note, "could be listed"), note)
}

// Rollback compares the release's targets cleaned, as the copies are, so a
// target it renders is not reported as one it leaves.
func TestRollbackComparesTargetsCleaned(t *testing.T) {
	d := &Deps{Paths: domain.PathsUnder(t.TempDir(), "demo")}
	st := &engine.State{OpID: "op_1"}
	require.NoError(t, d.keepReplaced(st, d.configTarget("/etc/b.conf"), configBackup{Content: []byte("x")}))
	rel := domain.Release{Manifest: domain.Manifest{Configuration: []domain.ConfigurationFile{{Target: "/etc/a/../b.conf"}}}}
	assert.Empty(t, d.keptCopiesNote(rel))
}

// The mode is the last " mode " in the flag: a path may hold the text too.
func TestTheSummaryNamesACopyWhosePathSaysMode(t *testing.T) {
	kept := "/srv/dark mode /replaced/op_1/srv/dark mode /app.conf"
	note := replacedNote(map[string]string{replacedFlag + "/srv/dark mode /app.conf": kept + " mode 0644"})
	assert.Contains(t, note, "is kept at "+kept)
}

// The restore point puts back an earlier run's copies only when this run's
// render did not run: when it did, its own undo has decided what stays, such
// as the files a first start's render created where its containers could not
// be taken down.
func TestTheRestorePointLeavesWhatTheRenderUndid(t *testing.T) {
	paths := domain.PathsUnder(t.TempDir(), "demo")
	d := &Deps{Paths: paths, State: state.New(paths)}
	ctx := context.Background()
	target := filepath.Join(t.TempDir(), "demo.conf")
	require.NoError(t, os.WriteFile(target, []byte("rendered"), 0o600))
	require.NoError(t, d.keepUndo(ctx, "op_1", map[string]configBackup{
		target: configBackup{Content: []byte("before"), Mode: 0o600}.writing([]byte("rendered")),
	}))

	ran := &engine.State{}
	ran.Set(keyConfigBackups, map[string]configBackup{target: {Created: true}})
	require.NoError(t, d.putBackKept(ctx, ran, "op_1"))
	got, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "rendered", string(got), "the copies overrode what the render's own undo left")

	require.NoError(t, d.putBackKept(ctx, &engine.State{}, "op_1"))
	got, err = os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "before", string(got))
}

// The copies undo only under the record they were kept under. Once the release
// is recorded again, the same release by another operation included, they put
// nothing back; written back as it was, as a failed update's staging undo
// writes it, the record makes them the undo again.
func TestCopiesUndoOnlyUnderTheRecordTheyWereKeptUnder(t *testing.T) {
	paths := domain.PathsUnder(t.TempDir(), "demo")
	d := &Deps{Paths: paths, State: state.New(paths)}
	ctx := context.Background()
	was := domain.ReleaseRecord{Name: "demo", Version: domain.MustParseVersion("1.2.0"),
		Root: "/releases/1.2.0", Digest: "sha256:12", OperationID: "op_0"}
	require.NoError(t, d.State.SetCurrentRelease(ctx, was))
	target := filepath.Join(t.TempDir(), "demo.conf")
	require.NoError(t, os.WriteFile(target, []byte("rendered"), 0o600))
	require.NoError(t, d.keepUndo(ctx, "op_1", map[string]configBackup{
		target: configBackup{Created: true}.writing([]byte("rendered")),
	}))

	again := was
	again.OperationID = "op_1"
	require.NoError(t, d.State.SetCurrentRelease(ctx, again))
	kept, err := d.keptUndo(ctx, "op_1")
	require.NoError(t, err)
	assert.Empty(t, kept, "the copies were the undo under the release recorded again")

	require.NoError(t, d.State.SetCurrentRelease(ctx, was))
	kept, err = d.keptUndo(ctx, "op_1")
	require.NoError(t, err)
	assert.Len(t, kept, 1)
}

// A resume may render other bytes than the run before it, as a one-run
// --profile not given again makes it, and keeps their digest before it writes
// them. A crash between the two leaves the earlier run's bytes in the file,
// and the copy of what that run replaced is still the undo.
func TestACopyOutlivesAResumeThatRendersOtherBytes(t *testing.T) {
	paths := domain.PathsUnder(t.TempDir(), "demo")
	d := &Deps{Paths: paths, State: state.New(paths)}
	ctx := context.Background()
	target := filepath.Join(t.TempDir(), "demo.conf")
	first := configBackup{Content: []byte("before"), Mode: 0o600}.writing([]byte("first render"))
	require.NoError(t, d.keepUndo(ctx, "op_1", map[string]configBackup{target: first}))
	require.NoError(t, os.WriteFile(target, []byte("first render"), 0o600))

	kept, err := d.keptUndo(ctx, "op_1")
	require.NoError(t, err)
	require.Contains(t, kept, target)
	kept[target] = kept[target].writing([]byte("second render"))
	require.NoError(t, d.keepUndo(ctx, "op_1", kept))

	kept, err = d.keptUndo(ctx, "op_1")
	require.NoError(t, err)
	assert.Equal(t, "before", string(kept[target].Content), "the copy of what the first run replaced was lost")
}

// A target that cannot be read cannot be told written or not, and is refused
// rather than taken for one the render never replaced: dropped, its copy goes
// with an undo that reports success.
func TestACopyWhoseTargetCannotBeReadIsRefused(t *testing.T) {
	paths := domain.PathsUnder(t.TempDir(), "demo")
	d := &Deps{Paths: paths, State: state.New(paths)}
	ctx := context.Background()
	target := filepath.Join(t.TempDir(), "demo.conf")
	require.NoError(t, d.keepUndo(ctx, "op_1", map[string]configBackup{
		target: configBackup{Created: true}.writing([]byte("rendered")),
	}))
	require.NoError(t, os.Mkdir(target, 0o700))

	_, err := d.keptUndo(ctx, "op_1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), target)
	require.Error(t, d.putBackKept(ctx, &engine.State{}, "op_1"), "the undo passed over a copy it could not check")
	assert.FileExists(t, d.undoFile("op_1"))
}

// An operation that keeps no copies removes nobody else's: an apply records
// its release, and may be rolled back, beside an update's copies that a resume
// still needs.
func TestAnOperationWithoutCopiesRemovesNone(t *testing.T) {
	paths := domain.PathsUnder(t.TempDir(), "demo")
	d := &Deps{Paths: paths, State: state.New(paths)}
	require.NoError(t, d.keepUndo(context.Background(), "op_1", map[string]configBackup{"/etc/demo.conf": {Created: true}}))
	d.removeUndo("")
	d.dropUndo(Options{}, domain.OperationRecord{Status: domain.StatusCompensated})
	assert.FileExists(t, filepath.Join(d.undoDir("op_1"), "configuration.json"))
}
