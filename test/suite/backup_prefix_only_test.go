package suite

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// RFC 0062 P2: a target read only under the installation's prefix, for a
// credential limited to it.

// scopedTarget gives h an installation whose one target refuses every listing
// above the installation's prefix, as a credential limited to it does. The
// target is recorded prefix-only when marked is set.
func scopedTarget(t *testing.T, h *harness, marked bool) (domain.Installation, *fakes.BackupTarget) {
	t.Helper()
	fake := fakes.NewBackupTarget()
	h.Deps.Targets, h.Deps.Objects = fake, fake
	h.Backup.Root = filepath.Join(h.Root, "var", "backups")
	require.NoError(t, os.MkdirAll(h.Backup.Root, 0o700))

	inst := h.install()
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "memory:///backups", PrefixOnly: marked}}
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
	own := path.Join("backups", domain.BackupsPrefix, inst.Product, inst.ID)
	fake.ListablePrefixes = []string{own, own + "/*"}
	return inst, fake
}

// TestAPrefixOnlyTargetIsNeverReadAtItsRoot. Every reader on the machine, and
// retention, works with a credential that cannot list the root.
func TestAPrefixOnlyTargetIsNeverReadAtItsRoot(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	inst, _ := scopedTarget(t, h, true)
	inst.Policy.RetainBackups = 1
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))

	backUp(t, h, true)
	newest := backUp(t, h, true)

	listed, err := ops.ListRemote(ctx, h.Deps, ops.TargetOptions{})
	require.NoError(t, err)
	require.Len(t, listed, 1, "retention did not prune under the prefix")
	assert.Equal(t, newest, listed[0].Manifest.ID)

	_, err = ops.VerifyRemote(ctx, h.Deps, ops.FetchOptions{})
	require.NoError(t, err)

	statuses, err := ops.TargetList(ctx, h.Deps)
	require.NoError(t, err)
	require.Len(t, statuses, 1)
	assert.True(t, statuses[0].Reachable, "backup target list read the root: %s", statuses[0].Error)
	assert.True(t, statuses[0].PrefixOnly)

	report, err := ops.Doctor(ctx, h.Deps)
	require.NoError(t, err)
	for _, id := range []string{"backup.target-reachable", "backup.target-freshness"} {
		check := findCheck(t, report, id)
		assert.Equal(t, string(events.CheckOK), check.Status, "%s: %s", id, check.Message)
	}

	require.NoError(t, os.RemoveAll(h.Backup.Dir(newest)))
	_, err = ops.FetchRemote(ctx, h.Deps, ops.FetchOptions{})
	require.NoError(t, err)
}

// TestATargetNotMarkedFailsOnACredentialLimitedToItsPrefix. Its root is read
// too, and a refused root listing is an error naming the flag: never a shorter
// list, which nothing downstream could tell from a whole one.
func TestATargetNotMarkedFailsOnACredentialLimitedToItsPrefix(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	scopedTarget(t, h, false)

	_, err := ops.ListRemote(ctx, h.Deps, ops.TargetOptions{})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "--prefix-only")

	_, err = ops.VerifyRemote(ctx, h.Deps, ops.FetchOptions{})
	require.Error(t, err)
	_, err = ops.FetchRemote(ctx, h.Deps, ops.FetchOptions{})
	require.Error(t, err)

	statuses, err := ops.TargetList(ctx, h.Deps)
	require.NoError(t, err)
	assert.False(t, statuses[0].Reachable, "a target whose root was refused read as reachable")
	assert.Contains(t, statuses[0].Hint, "--prefix-only", "backup target list dropped the remedy")

	report, err := ops.Doctor(ctx, h.Deps)
	require.NoError(t, err)
	check := findCheck(t, report, "backup.target-reachable")
	assert.Contains(t, check.Remedy, "--prefix-only", "doctor dropped the remedy")
}

// TestTargetAddProbesTheWayTheTargetWillBeRead. With --prefix-only the prefix
// is the whole probe, so a credential limited to it passes; without, the root
// is probed too, and the refusal names the flag.
func TestTargetAddProbesTheWayTheTargetWillBeRead(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	inst, _ := scopedTarget(t, h, false)
	inst.Backup.Targets = nil
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
	add := func(prefixOnly bool) error {
		_, err := ops.TargetAdd(ctx, h.Deps, ops.TargetAddOptions{URL: "memory:///backups", PrefixOnly: prefixOnly})
		return err
	}

	err := add(false)
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "--prefix-only")

	require.NoError(t, add(true))
	saved, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	require.Len(t, saved.Backup.Targets, 1)
	assert.True(t, saved.Backup.Targets[0].PrefixOnly, "the setting was not recorded")
}

// TestPrefixOnlyOnATargetNoInstallationRecords. A rebuilt machine with a
// scoped credential names the installation, and reads its prefix alone.
func TestPrefixOnlyOnATargetNoInstallationRecords(t *testing.T) {
	ctx := context.Background()
	origin := newHarness(t)
	inst, fake := scopedTarget(t, origin, true)
	backUp(t, origin, false)

	rebuilt := newHarness(t)
	rebuilt.Deps.Targets, rebuilt.Deps.Objects = fake, fake
	from := ops.TargetOptions{
		URL: "memory:///backups", Installation: inst.ID, Product: inst.Product, PrefixOnly: true,
	}

	listed, err := ops.ListRemote(ctx, rebuilt.Deps, from)
	require.NoError(t, err)
	assert.Len(t, listed, 1)

	from.PrefixOnly = false
	_, err = ops.ListRemote(ctx, rebuilt.Deps, from)
	require.Error(t, err, "the root was read without --prefix-only")
	assert.Contains(t, domain.AsError(err).Hint, "--prefix-only")

	from.PrefixOnly, from.Installation, from.Product = true, "", ""
	_, err = ops.ListRemote(ctx, rebuilt.Deps, from)
	require.Error(t, err, "backups/ was listed under a credential limited to one prefix")
	assert.Contains(t, domain.AsError(err).Hint, "--installation")
}

// TestPrefixOnlyNeedsATarget. A configured target carries its own setting.
func TestPrefixOnlyNeedsATarget(t *testing.T) {
	h := newHarness(t)
	scopedTarget(t, h, false)
	_, err := ops.ListRemote(context.Background(), h.Deps, ops.TargetOptions{PrefixOnly: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--prefix-only needs --target")
}

// TestTheExportCarriesPrefixOnly. A rebuilt machine reads its targets as the
// lost one did.
func TestTheExportCarriesPrefixOnly(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	recoveryPath, recoveryPub := generateRecoveryKey(t)
	origin := initOriginMachine(t, ctx, recoveryPub)

	inst, err := origin.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "file:///srv/offsite", PrefixOnly: true}}
	require.NoError(t, origin.Deps.State.SaveInstallation(ctx, inst))

	exportPath := filepath.Join(t.TempDir(), "demo.export.yaml")
	_, err = ops.Export(ctx, origin.Deps, ops.ExportOptions{Path: exportPath})
	require.NoError(t, err)
	export, err := ops.LoadExport(exportPath)
	require.NoError(t, err)

	rebuilt := newMachine(t, t.TempDir())
	_, err = ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
		SourcePath: exportPath, Export: export, IdentityFile: recoveryPath,
	})
	require.NoError(t, err)
	imported, err := rebuilt.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	require.Len(t, imported.Backup.Targets, 1)
	assert.True(t, imported.Backup.Targets[0].PrefixOnly,
		"the rebuilt machine would read the root its credential cannot list")
}

// stallingTarget answers nothing until its context ends, as a target that
// accepted a connection and then stopped answering does.
type stallingTarget struct{ ports.BackupTarget }

func (s stallingTarget) List(ctx context.Context, ref ports.TargetRef) ([]ports.BackupManifest, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(5 * time.Second):
		return nil, errors.New("nothing bounded the listing")
	}
}

// TestTargetAddGivesUpOnATargetThatStopsAnswering. The probe holds the
// deployment lock, so an unbounded one blocked every backup for as long as
// the target stayed silent.
func TestTargetAddGivesUpOnATargetThatStopsAnswering(t *testing.T) {
	h := newHarness(t)
	inst, fake := scopedTarget(t, h, false)
	inst.Backup.Targets = nil
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
	h.Deps.Targets = stallingTarget{fake}

	start := time.Now()
	_, err := ops.TargetAdd(context.Background(), h.Deps, ops.TargetAddOptions{
		Options: ops.Options{Timeout: 200 * time.Millisecond},
		URL:     "memory:///backups",
	})
	require.Error(t, err)
	assert.Less(t, time.Since(start), 3*time.Second, "the probe outlived --timeout")
}

// TestACredentialsFileNeedsATarget. With no --target the configured targets'
// stored credentials are used, so a file handed in was silently ignored.
func TestACredentialsFileNeedsATarget(t *testing.T) {
	h := newHarness(t)
	scopedTarget(t, h, true)
	_, err := ops.ListRemote(context.Background(), h.Deps, ops.TargetOptions{
		Credentials: ports.TargetCredentials{AccessKeyID: "AKIAEXAMPLE"},
	})
	require.Error(t, err, "credentials from a file were accepted and then not used")
	assert.Contains(t, err.Error(), "--credentials-file needs --target")
}

// TestARootWithNoOlderBackupsIsListedOnceAWeek. Once a listing of a target's
// root finds none of this installation's backups an older manager wrote
// there, readers list only the prefix until a week has passed (#721); a root
// that still holds one is listed by every read.
func TestARootWithNoOlderBackupsIsListedOnceAWeek(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	inst, fake := scopedTarget(t, h, false)
	at := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	h.Deps.Now = func() time.Time { return at }
	scoped := fake.ListablePrefixes

	fake.ListablePrefixes = nil
	_, err := ops.ListRemote(ctx, h.Deps, ops.TargetOptions{})
	require.NoError(t, err)
	fake.ListablePrefixes = scoped
	_, err = ops.ListRemote(ctx, h.Deps, ops.TargetOptions{})
	require.NoError(t, err, "a root found to hold none of this installation's backups was listed again")
	report, err := ops.Doctor(ctx, h.Deps)
	require.NoError(t, err)
	check := findCheck(t, report, "backup.target-reachable")
	assert.Equal(t, string(events.CheckOK), check.Status, check.Message)

	at = at.Add(8 * 24 * time.Hour)
	_, err = ops.ListRemote(ctx, h.Deps, ops.TargetOptions{})
	require.Error(t, err, "a root found clean more than a week ago was not listed again")

	// One that holds an older manager's backup of this installation is
	// never taken for clean.
	fake.ListablePrefixes = nil
	body, err := json.Marshal(ports.BackupManifest{
		SchemaVersion: 1, ID: "20200101T000001Z", InstallationID: inst.ID, Product: inst.Product,
		CreatedAt: domain.NewTime(at.Add(-time.Hour)), Reason: "scheduled",
	})
	require.NoError(t, err)
	root := ports.TargetRef{Scheme: "memory", Path: "/backups"}
	require.NoError(t, fake.PutObject(ctx, root, "20200101T000001Z/"+ports.BackupManifestFileName, body))
	_, err = ops.ListRemote(ctx, h.Deps, ops.TargetOptions{})
	require.NoError(t, err)
	fake.ListablePrefixes = scoped
	_, err = ops.ListRemote(ctx, h.Deps, ops.TargetOptions{})
	require.Error(t, err, "a root holding this installation's older backup was taken for clean")
}

// A root found clean of this installation's backups is not clean of another's:
// an import, which reads as on a machine with none, still lists it for the
// installation it names (#721).
func TestARootCleanOfOneInstallationIsListedForAnother(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	inst, fake := scopedTarget(t, h, false)
	fake.ListablePrefixes = nil
	_, err := ops.ListRemote(ctx, h.Deps, ops.TargetOptions{})
	require.NoError(t, err)

	other := "inst_01BBBBBBBBBBBBBBBBBBBBBBBB"
	body, err := json.Marshal(ports.BackupManifest{
		SchemaVersion: 1, ID: "20200101T000001Z", InstallationID: other, Product: inst.Product,
		CreatedAt: domain.NewTime(time.Now().Add(-time.Hour)), Reason: "scheduled",
	})
	require.NoError(t, err)
	root := ports.TargetRef{Scheme: "memory", Path: "/backups"}
	require.NoError(t, fake.PutObject(ctx, root, "20200101T000001Z/"+ports.BackupManifestFileName, body))

	_, err = ops.ExportFromRemoteBackup(ctx, h.Deps,
		ops.TargetOptions{Product: inst.Product, Installation: other}, "", "unused-identity")
	if err != nil {
		assert.NotContains(t, err.Error(), "no backups were found",
			"another installation's older backup was hidden by this one's clean root")
	}
}

// A record of clean roots that does not read whole is none: the root is
// listed, not skipped on the entries read before the fault (#721).
func TestARecordOfCleanRootsThatDoesNotReadIsNone(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	_, fake := scopedTarget(t, h, false)
	scoped := fake.ListablePrefixes
	fake.ListablePrefixes = nil
	_, err := ops.ListRemote(ctx, h.Deps, ops.TargetOptions{})
	require.NoError(t, err)

	raw, err := os.ReadFile(h.Paths.BackupRootsFile())
	require.NoError(t, err)
	record := map[string]json.RawMessage{}
	require.NoError(t, json.Unmarshal(raw, &record))
	record["~ a later entry"] = json.RawMessage("5")
	raw, err = json.Marshal(record)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(h.Paths.BackupRootsFile(), raw, 0o640))

	fake.ListablePrefixes = scoped
	_, err = ops.ListRemote(ctx, h.Deps, ops.TargetOptions{})
	require.Error(t, err, "a record that did not read whole still skipped the root")
}
