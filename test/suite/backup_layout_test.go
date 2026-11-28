package suite

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/target"
	"github.com/morzecrew/morzer/internal/adapters/target/localdir"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// RFC 0062: each installation's backups under a prefix of its own on a target
// several installations share.

// onSharedTarget gives h an installation with id whose one backup target is
// offsite, a directory other installations use too, as a fleet tool that hands
// every machine one URL does (#436).
func (h *harness) onSharedTarget(t *testing.T, offsite, id string) domain.Installation {
	t.Helper()
	inst, _ := h.withTargets(t)
	inst.ID = id
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "file://" + offsite}}
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
	h.Backup.InstallationID = id
	return inst
}

// backUp takes one backup and pushes it, pruning both the machine and the
// target unless keep is zero.
func backUp(t *testing.T, h *harness, prune bool) string {
	t.Helper()
	result, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{
		Reason: "manual", Verify: true, Push: true, Prune: prune, PruneRemote: prune,
	})
	require.NoError(t, err)
	ref, ok := result.Data.(ports.BackupRef)
	require.True(t, ok)
	return ref.ID
}

// atRootAsAnOlderManagerWould puts a copy of a backup at the target's root, one
// directory per id, which is where every manager before RFC 0062 wrote it.
func atRootAsAnOlderManagerWould(t *testing.T, from, offsite, id string) {
	t.Helper()
	require.NoError(t, os.CopyFS(filepath.Join(offsite, id), os.DirFS(from)))
}

// plantRootManifest writes a manifest alone at the target's root, for the
// listing questions that read nothing else.
func plantRootManifest(t *testing.T, offsite, id, installation string, at time.Time) {
	t.Helper()
	body, err := json.Marshal(ports.BackupManifest{
		SchemaVersion: 1, ID: id, InstallationID: installation, Product: "demo",
		CreatedAt: domain.NewTime(at), Reason: "scheduled",
	})
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(offsite, id), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(offsite, id, ports.BackupManifestFileName), body, 0o600))
}

func remoteIDs(t *testing.T, h *harness, opts ops.TargetOptions) []string {
	t.Helper()
	listed, err := ops.ListRemote(context.Background(), h.Deps, opts)
	require.NoError(t, err)
	ids := make([]string, len(listed))
	for i, b := range listed {
		ids[i] = b.Manifest.InstallationID + ":" + b.Manifest.ID
	}
	return ids
}

// TestTwoInstallationsBackingUpInTheSameSecondKeepBothBackups. Ids are the
// second a backup was taken, so two machines on one target collide, and the
// second push used to replace the first's files.
func TestTwoInstallationsBackingUpInTheSameSecondKeepBothBackups(t *testing.T) {
	offsite := filepath.Join(t.TempDir(), "offsite")
	a, b := newHarness(t), newHarness(t)
	instA := a.onSharedTarget(t, offsite, "inst_01AAAAAAAAAAAAAAAAAAAAAAAA")
	instB := b.onSharedTarget(t, offsite, "inst_01BBBBBBBBBBBBBBBBBBBBBBBB")

	idA, idB := backUp(t, a, false), backUp(t, b, false)
	require.Equal(t, idA, idB, "the fake engine names both backups alike, which is the collision")

	assert.Equal(t, []string{instA.ID + ":" + idA}, remoteIDs(t, a, ops.TargetOptions{}),
		"the first installation's backup was replaced by the second's")
	assert.Equal(t, []string{instB.ID + ":" + idB}, remoteIDs(t, b, ops.TargetOptions{}))
	for _, inst := range []domain.Installation{instA, instB} {
		_, err := os.Stat(filepath.Join(offsite, domain.BackupsPrefix, inst.Product, inst.ID, idA,
			ports.BackupManifestFileName))
		assert.NoError(t, err, "%s's backup is not under its own prefix", inst.ID)
	}
}

// TestEveryReaderOnAMachineSeesOnlyItsOwnBackups. A neighbour's backups, under
// its own prefix and at the root, are newer here, so a reader that took the
// whole target would list, fetch, count and verify them.
func TestEveryReaderOnAMachineSeesOnlyItsOwnBackups(t *testing.T) {
	ctx := context.Background()
	offsite := filepath.Join(t.TempDir(), "offsite")
	a, b := newHarness(t), newHarness(t)
	instA := a.onSharedTarget(t, offsite, "inst_01AAAAAAAAAAAAAAAAAAAAAAAA")
	b.onSharedTarget(t, offsite, "inst_01BBBBBBBBBBBBBBBBBBBBBBBB")

	own := backUp(t, a, false)
	backUp(t, b, false)
	newest := backUp(t, b, false)
	atRootAsAnOlderManagerWould(t, b.Backup.Dir(newest), offsite, "20990101T000000Z")

	assert.Equal(t, []string{instA.ID + ":" + own}, remoteIDs(t, a, ops.TargetOptions{}))

	statuses, err := ops.TargetList(ctx, a.Deps)
	require.NoError(t, err)
	require.Len(t, statuses, 1)
	assert.Equal(t, 1, statuses[0].Backups, "backup target list counted another installation's backups")
	assert.Equal(t, own, statuses[0].Latest)

	verified, err := ops.VerifyRemote(ctx, a.Deps, ops.FetchOptions{})
	require.NoError(t, err)
	assert.Contains(t, verified.Summary, "1 backup(s)")

	require.NoError(t, os.RemoveAll(a.Backup.Dir(own)))
	fetched, err := ops.FetchRemote(ctx, a.Deps, ops.FetchOptions{})
	require.NoError(t, err)
	ref, ok := fetched.Data.(ports.BackupRef)
	require.True(t, ok)
	assert.Equal(t, own, ref.ID, "backup fetch took another installation's newest backup")
}

// TestFreshnessIsNotClearedByAnotherInstallationsBackupWithTheSameID. The
// check matched the newest local backup by id alone, so a neighbour's backup
// named alike passed it while this one never left the machine.
func TestFreshnessIsNotClearedByAnotherInstallationsBackupWithTheSameID(t *testing.T) {
	ctx := context.Background()
	offsite := filepath.Join(t.TempDir(), "offsite")
	a, b := newHarness(t), newHarness(t)
	a.onSharedTarget(t, offsite, "inst_01AAAAAAAAAAAAAAAAAAAAAAAA")
	b.onSharedTarget(t, offsite, "inst_01BBBBBBBBBBBBBBBBBBBBBBBB")

	pushed := backUp(t, b, false)
	atRootAsAnOlderManagerWould(t, b.Backup.Dir(pushed), offsite, pushed)
	_, err := ops.Backup(ctx, a.Deps, ops.BackupOptions{Reason: "manual", Verify: true, Push: false})
	require.NoError(t, err)

	report, err := ops.Doctor(ctx, a.Deps)
	require.NoError(t, err)
	check := findCheck(t, report, "backup.target-freshness")
	assert.Equal(t, string(events.CheckFail), check.Status,
		"another installation's backup with the same id cleared this one's freshness")
}

// TestRetentionCountsBothLayouts. Backups an older manager left at the root
// are this installation's too, and age out under the same keep count.
func TestRetentionCountsBothLayouts(t *testing.T) {
	offsite := filepath.Join(t.TempDir(), "offsite")
	h := newHarness(t)
	inst := h.onSharedTarget(t, offsite, "inst_01AAAAAAAAAAAAAAAAAAAAAAAA")
	inst.Policy.RetainBackups = 2
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))

	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	plantRootManifest(t, offsite, "20200101T000001Z", inst.ID, old)
	plantRootManifest(t, offsite, "20200101T000002Z", inst.ID, old.Add(time.Second))
	plantRootManifest(t, offsite, "20200101T000003Z", "inst_01NEIGHBOUR", old)

	var taken []string
	for range 3 {
		taken = append(taken, backUp(t, h, true))
	}

	atRoot, err := localdir.New().List(context.Background(), mustTarget(t, offsite))
	require.NoError(t, err)
	assert.Equal(t, []string{"20200101T000003Z"}, idsOfManifests(atRoot),
		"this installation's old-layout backups did not age out, or a neighbour's went with them")
	assert.Equal(t, []string{inst.ID + ":" + taken[2], inst.ID + ":" + taken[1]},
		remoteIDs(t, h, ops.TargetOptions{}))
}

// TestABackupInBothLayoutsCountsOnce. Pushed at the root by an older manager
// and under the prefix by `backup push`, it is one backup: listed once, and
// every copy goes when retention removes it.
func TestABackupInBothLayoutsCountsOnce(t *testing.T) {
	offsite := filepath.Join(t.TempDir(), "offsite")
	h := newHarness(t)
	inst := h.onSharedTarget(t, offsite, "inst_01AAAAAAAAAAAAAAAAAAAAAAAA")
	inst.Policy.RetainBackups = 1
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))

	first := backUp(t, h, false)
	atRootAsAnOlderManagerWould(t, h.Backup.Dir(first), offsite, first)
	assert.Equal(t, []string{inst.ID + ":" + first}, remoteIDs(t, h, ops.TargetOptions{}))

	second := backUp(t, h, true)
	assert.Equal(t, []string{inst.ID + ":" + second}, remoteIDs(t, h, ops.TargetOptions{}))
	for _, dir := range []string{filepath.Join(offsite, first), filepath.Join(h.ownDir(t, offsite), first)} {
		_, err := os.Stat(dir)
		assert.True(t, os.IsNotExist(err), "retention left a copy of %s at %s", first, dir)
	}
}

// TestAReaderWithNoInstallationAsksWhichOne. On a rebuilt machine, a target
// several installations share holds more than one newest backup, and which
// one's is wanted is the operator's to say (RFC 0062 decision 5).
func TestAReaderWithNoInstallationAsksWhichOne(t *testing.T) {
	ctx := context.Background()
	offsite := filepath.Join(t.TempDir(), "offsite")
	a, b := newHarness(t), newHarness(t)
	instA := a.onSharedTarget(t, offsite, "inst_01AAAAAAAAAAAAAAAAAAAAAAAA")
	instB := b.onSharedTarget(t, offsite, "inst_01BBBBBBBBBBBBBBBBBBBBBBBB")
	shared := backUp(t, a, false)
	backUp(t, b, false)
	onlyB := backUp(t, b, false)

	rebuilt := func(t *testing.T) *harness {
		t.Helper()
		h := newHarness(t)
		registry, err := target.NewRegistry(localdir.New())
		require.NoError(t, err)
		h.Deps.Targets, h.Deps.Objects, h.Deps.Backup = registry, registry, nil
		return h
	}
	from := func(installation, product, id string) ops.FetchOptions {
		return ops.FetchOptions{
			TargetOptions: ops.TargetOptions{
				URL: "file://" + offsite, Installation: installation, Product: product,
			},
			BackupID: id,
		}
	}

	t.Run("every installation is listed, each named", func(t *testing.T) {
		assert.ElementsMatch(t,
			[]string{instA.ID + ":" + shared, instB.ID + ":" + shared, instB.ID + ":" + onlyB},
			remoteIDs(t, rebuilt(t), from("", "", "").TargetOptions))
	})

	for name, id := range map[string]string{"with no id": "", "with an id both hold": shared} {
		t.Run("a fetch "+name+" is refused", func(t *testing.T) {
			_, err := ops.FetchRemote(ctx, rebuilt(t).Deps, from("", "", id))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "2 installations")
			assert.Contains(t, domain.AsError(err).Hint, instA.ID)
			assert.Contains(t, domain.AsError(err).Hint, instB.ID)
		})
	}

	t.Run("an id only one installation holds names it", func(t *testing.T) {
		fetched, err := ops.FetchRemote(ctx, rebuilt(t).Deps, from("", "", onlyB))
		require.NoError(t, err)
		assert.Contains(t, fetched.Summary, onlyB)
	})

	t.Run("--installation picks one", func(t *testing.T) {
		h := rebuilt(t)
		_, err := ops.FetchRemote(ctx, h.Deps, from(instA.ID, "", ""))
		require.NoError(t, err)
		staged, err := readFetchedInstallation(filepath.Join(h.Paths.BackupsDir(), shared))
		require.NoError(t, err)
		assert.Equal(t, instA.ID, staged)
	})

	t.Run("--installation with --product lists nothing under backups/ to find it", func(t *testing.T) {
		h := rebuilt(t)
		h.Deps.Objects = nil
		_, err := ops.FetchRemote(ctx, h.Deps, from(instB.ID, "demo", ""))
		require.NoError(t, err, "naming the prefix outright still searched for it")
	})

	t.Run("import reads as on a machine with none, even on one that has an installation", func(t *testing.T) {
		objects, ok := a.Deps.Targets.(ports.ObjectStore)
		require.True(t, ok, "the registry is the object store too")
		a.Deps.Objects = objects
		_, err := ops.ExportFromRemoteBackup(ctx, a.Deps,
			ops.TargetOptions{URL: "file://" + offsite}, "", "unused-identity")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "2 installations",
			"import read only the installation it is about to replace")
	})
}

// TestInstallationNamesOnlyThisMachinesOwn. Another installation's backups are
// reached through `installation import`, which replaces this one.
func TestInstallationNamesOnlyThisMachinesOwn(t *testing.T) {
	offsite := filepath.Join(t.TempDir(), "offsite")
	h := newHarness(t)
	inst := h.onSharedTarget(t, offsite, "inst_01AAAAAAAAAAAAAAAAAAAAAAAA")

	_, err := ops.ListRemote(context.Background(), h.Deps,
		ops.TargetOptions{Installation: "inst_01BBBBBBBBBBBBBBBBBBBBBBBB"})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "installation import")

	_, err = ops.ListRemote(context.Background(), h.Deps, ops.TargetOptions{Installation: inst.ID})
	assert.NoError(t, err, "naming this machine's own installation was refused")
}

// readFetchedInstallation is the installation a fetched backup's manifest
// names.
func readFetchedInstallation(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, ports.BackupManifestFileName))
	if err != nil {
		return "", err
	}
	var m ports.BackupManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return "", err
	}
	return m.InstallationID, nil
}

// TestAFetchByIDDoesNotNeedEveryTargetToAnswer. A fetch by id used to stop at
// the first target holding it; reading every target first made one that is
// down fail a fetch the first could serve.
func TestAFetchByIDDoesNotNeedEveryTargetToAnswer(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	inst, _ := h.withTargets(t)
	id := backUp(t, h, false)
	require.NoError(t, os.RemoveAll(h.Backup.Dir(id)))

	// A second target, added after the backup was taken, that does not
	// answer.
	down := fakes.NewBackupTarget()
	down.FailWith = domain.BackupError(nil, "the target is down")
	registry, err := target.NewRegistry(localdir.New(), down)
	require.NoError(t, err)
	h.Deps.Targets = registry
	inst.Backup.Targets = append(inst.Backup.Targets, domain.BackupTargetConfig{URL: "memory:///backups"})
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))

	fetched, err := ops.FetchRemote(ctx, h.Deps, ops.FetchOptions{BackupID: id})
	require.NoError(t, err, "a target that is down failed a fetch the first target could serve")
	assert.Contains(t, fetched.Summary, id)
}

// TestAPushRefusesABackupOfAnotherInstallation. After an import replaces the
// installation here, the replaced one's backups are still on the machine. One
// pushed under this installation's prefix would sit where no reader offers it,
// since its manifest names the other.
func TestAPushRefusesABackupOfAnotherInstallation(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	inst, offsite := h.withTargets(t)
	result, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual", Verify: true, Push: false})
	require.NoError(t, err)
	ref, ok := result.Data.(ports.BackupRef)
	require.True(t, ok)

	inst.ID = "inst_01REPLACEDREPLACEDREPLACE"
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))

	_, err = ops.Push(ctx, h.Deps, ops.PushOptions{BackupID: ref.ID})
	require.Error(t, err, "another installation's backup was pushed under this one's prefix")
	assert.Contains(t, err.Error(), "inst_01TESTINSTALLATION")
	_, statErr := os.Stat(filepath.Join(offsite, domain.BackupsPrefix))
	assert.True(t, os.IsNotExist(statErr), "the refused push wrote to the target")
}

// TestAMachineWhoseInstallationCannotBeReadDoesNotReadAsOneWithNone. Its
// backups are on the target, or none are yet; read as a machine with no
// installation, a fetch took a neighbour's newest because it was the only
// installation there.
func TestAMachineWhoseInstallationCannotBeReadDoesNotReadAsOneWithNone(t *testing.T) {
	ctx := context.Background()
	offsite := filepath.Join(t.TempDir(), "offsite")
	h, neighbour := newHarness(t), newHarness(t)
	inst := h.onSharedTarget(t, offsite, "inst_01AAAAAAAAAAAAAAAAAAAAAAAA")
	neighbour.onSharedTarget(t, offsite, "inst_01BBBBBBBBBBBBBBBBBBBBBBBB")
	backUp(t, neighbour, false)

	objects, ok := h.Deps.Targets.(ports.ObjectStore)
	require.True(t, ok)
	h.Deps.Objects = objects
	require.NoError(t, os.WriteFile(h.Paths.InstallationState(), []byte("{ not an installation"), 0o600))
	// The fallback verifier, so a fetch of the neighbour's backup succeeds
	// rather than failing on an engine that does not know it.
	h.Deps.Backup = nil

	from := ops.TargetOptions{URL: "file://" + offsite}
	_, err := ops.FetchRemote(ctx, h.Deps, ops.FetchOptions{TargetOptions: from})
	require.Error(t, err, "a machine whose installation could not be read fetched a neighbour's backup")
	assert.Contains(t, domain.AsError(err).Hint, "--installation")

	from.Installation = inst.ID
	_, err = ops.ListRemote(ctx, h.Deps, from)
	assert.NoError(t, err, "naming the installation did not let the target be read")
}
