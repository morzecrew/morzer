package suite

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/backup/hookbackup"
	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// RFC 0063: a release whose product keeps no data still backs up what a
// recovery needs, and the backup is accepted with none of the product's.

// TestABackupOfAReleaseThatKeepsNoDataIsAccepted: with no hook and no named
// volume, both refusals give way to the declaration, and the backup holds the
// configuration (decision 2). The same project without it is still refused.
func TestABackupOfAReleaseThatKeepsNoDataIsAccepted(t *testing.T) {
	ctx := context.Background()
	for _, scope := range []ports.Scope{
		{},
		{Components: []ports.Component{ports.ComponentConfig}},
		{Components: []ports.Component{ports.ComponentDatabase}},
	} {
		f := newVolumeFixture(t, domain.BackupSpec{Data: domain.BackupDataNone}, true)
		require.NoError(t, os.MkdirAll(filepath.Dir(f.paths.InstallationFile()), 0o700))
		require.NoError(t, os.WriteFile(f.paths.InstallationFile(), []byte("schema_version: 1\n"), 0o600))
		f.runtime.Storage = ports.ProjectStorage{
			Binds: []ports.BindMount{{Source: "/srv/conf", Services: []string{"app"}}},
		}

		ref, err := f.engine.Create(ctx, scope, nil)
		require.NoError(t, err, "a release that keeps no data could not back up (scope %v)", scope.Components)
		manifest, err := f.engine.Inspect(ctx, ref)
		require.NoError(t, err)
		var held []ports.Component
		for _, c := range manifest.Components {
			assert.NotContains(t, []ports.Component{ports.ComponentDatabase, ports.ComponentFiles, ports.ComponentVolumes},
				c.Component, "a backup of no data claimed product data")
			held = append(held, c.Component)
		}
		// The configuration is what such a backup is for, whenever the
		// scope asks for it.
		if len(scope.Components) == 0 || slices.Contains(scope.Components, ports.ComponentConfig) {
			assert.Contains(t, held, ports.ComponentConfig, "the backup dropped the configuration (scope %v)", scope.Components)
		}
	}

	f := newVolumeFixture(t, domain.BackupSpec{}, true)
	f.runtime.Storage = ports.ProjectStorage{}
	_, err := f.engine.Create(ctx, ports.Scope{}, nil)
	require.Error(t, err, "without the declaration, nothing captured is still a refusal")
}

// TestANamedVolumeIsCapturedWhateverTheReleaseSays: the declaration cannot
// hide data the files did not show (decision 4).
func TestANamedVolumeIsCapturedWhateverTheReleaseSays(t *testing.T) {
	ctx := context.Background()
	f := newVolumeFixture(t, domain.BackupSpec{Data: domain.BackupDataNone}, true)

	ref, err := f.engine.Create(ctx, ports.Scope{}, nil)
	require.NoError(t, err)
	manifest, err := f.engine.Inspect(ctx, ref)
	require.NoError(t, err)
	assert.Len(t, manifest.VolumeRecords(), 3, "a volume was left out because the release said it keeps no data")
}

// noDataBackups is a backup engine holding one backup with no product data in
// it, which a restore must never be asked to put back.
type noDataBackups struct {
	ports.BackupEngine
	restored bool
}

func (n *noDataBackups) List(context.Context) ([]ports.BackupRef, error) {
	return []ports.BackupRef{{ID: "20261129T200000Z"}}, nil
}

func (n *noDataBackups) Inspect(_ context.Context, ref ports.BackupRef) (ports.BackupManifest, error) {
	return ports.BackupManifest{ID: ref.ID, Components: []ports.ComponentRecord{
		{Component: ports.ComponentConfig, Path: "installation.yaml"},
		{Component: ports.ComponentExport, Path: "export.yaml.age"},
	}}, nil
}

func (n *noDataBackups) Restore(context.Context, ports.BackupRef, ports.RestoreOptions) error {
	n.restored = true
	return nil
}

// TestRestoringABackupWithNoProductDataStopsNothing: it holds nothing to put
// back, so the restore says so and exits 0 before any service stops, rather
// than refusing over a restore operation the release never needed
// (decision 10).
func TestRestoringABackupWithNoProductDataStopsNothing(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	inst := h.install()
	h.setHookEnv()
	_, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)

	engine := &noDataBackups{BackupEngine: h.Deps.Backup}
	h.Deps.Backup = engine
	h.Runtime.Calls = nil

	for _, dryRun := range []bool{true, false} {
		result, err := ops.Restore(ctx, h.Deps, ops.RestoreOptions{
			Options:                 ops.Options{Force: true, DryRun: dryRun},
			ConfirmedInstallationID: inst.ID,
		})
		require.NoError(t, err, "a backup with nothing to restore failed the restore")
		assert.Contains(t, result.Summary, "holds no product data")
		// What a script reads under --json: no journal record, so no
		// `operation` in the envelope (operating/backups.md).
		assert.Empty(t, result.Record.ID, "a restore with nothing to put back carries an operation")
	}
	assert.False(t, engine.restored, "the engine was asked to restore a backup with nothing in it")
	for _, call := range h.Runtime.Calls {
		assert.NotContains(t, []string{"Down", "Stop", "Up"}, call, "a service was touched")
	}
}

// TestAnUpdateFromAReleaseThatKeepsNoDataNeedsNoForce: the pre-update backup
// is taken and accepted, so the update proceeds with no --skip-backup and no
// --force, attended or not (RFC 0063 §2).
func TestAnUpdateFromAReleaseThatKeepsNoDataNeedsNoForce(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	inst := h.install()
	h.setHookEnv()
	applyBaseline(t, h)

	public, err := sopsage.GenerateIdentity(filepath.Join(t.TempDir(), "backup.key"))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(h.Deps.Paths.BackupsDir(), 0o700))
	h.Runtime.Storage = ports.ProjectStorage{}
	installed := domain.Release{Root: t.TempDir(), Manifest: domain.Manifest{
		Metadata: domain.Metadata{Name: "demo", Version: domain.MustParseVersion("1.2.0")},
		Backup:   domain.BackupSpec{Data: domain.BackupDataNone},
	}}
	h.Deps.Backup = hookbackup.New(hookbackup.Config{
		Release:        installed,
		Installation:   inst,
		Paths:          h.Deps.Paths,
		ManagerVersion: "0.0.0-test",
		Runtime:        h.Runtime,
		RuntimeConfig:  ports.RuntimeConfig{Product: "demo"},
		Now:            func() time.Time { return time.Now().UTC() },
		Recipients:     func(context.Context) ([]string, error) { return []string{public}, nil },
	})

	_, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: stageUpgradeSource(t, h)})
	require.NoError(t, err, "an update of a release that keeps no data failed its pre-update backup")
	backups, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	require.Len(t, backups, 1, "the update did not back up before it changed anything")
}

// keepNoData turns a staged release into one that declares its product keeps
// no data and says nothing about a database, as RFC 0063 §5.2 allows.
func keepNoData(t *testing.T, dir string) {
	t.Helper()
	for _, edit := range [][2]string{
		{"  migrate:\n    kind: hook\n    command: [\"hooks/migrate\"]\n    timeout: 10m\n", ""},
		{"  backup:\n    kind: hook\n    command: [\"hooks/backup\"]\n    timeout: 60m\n", ""},
		{"  restore:\n    kind: hook\n    command: [\"hooks/restore\"]\n    timeout: 120m\n", ""},
		{"backup:\n  volumes:\n    uploads: {consistency: hot}\n", "backup:\n  data: none\n"},
		{"  database_schema_min: 12\n", ""},
		{"  database_schema_max: 14\n", ""},
		{"  database_schema_produces: 14\n", ""},
		{`min_manager_version: "0.0.0"`, `min_manager_version: "` + domain.BackupNoDataMinManagerVersion + `"`},
	} {
		patchManifest(t, dir, edit[0], edit[1])
	}
}

// TestAnUnattendedUpdateToAReleaseThatKeepsNoDataIsNotRefused: a release
// that keeps no data keeps no database, so the unattended gate does not ask it
// what its migrations leave behind (RFC 0063 §1 and §5.2).
func TestAnUnattendedUpdateToAReleaseThatKeepsNoDataIsNotRefused(t *testing.T) {
	h, _, _, _ := followingHarnessWith(t, keepNoData)
	h.setHookEnv()
	applyBaseline(t, h)
	armAutoApply(t, h)

	res, err := ops.RunUnattended(context.Background(), h.Deps, ops.UnattendedOptions{})
	require.NoError(t, err)
	assert.NotContains(t, res.Assessment.Why(), "database_schema_produces",
		"the gate asked a release that keeps no data about its migrations")
	assert.True(t, res.Applied, "an unattended update of a release that keeps no data was held: %s",
		res.Assessment.Why())
}
