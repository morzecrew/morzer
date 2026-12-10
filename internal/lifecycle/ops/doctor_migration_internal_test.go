package ops

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// keptFiles is a migrator whose commit kept old files, and left no intent.
type keptFiles struct {
	ports.SecretSuiteMigrator
	left []string
}

func (k keptFiles) MigrationPending() (bool, error) { return false, nil }
func (k keptFiles) PreviousLeft() ([]string, error) { return k.left, nil }

// doctor reads the installation once, before its checks. A migration that
// commits after that read records its floor before its kept files are
// listed, so the files are not a lowering's leftovers to remove by hand:
// --finish removes them, and the check says so.
func TestSecretMigrationDoesNotAdviseRemovalFromAStaleRecord(t *testing.T) {
	ctx := context.Background()
	paths := domain.PathsUnder(t.TempDir(), "demo")
	store := state.New(paths)
	stale := domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion,
		ID:            "inst_test",
		Product:       "demo",
		CreatedAt:     domain.NewTime(nowForTest()),
	}
	migrated := stale
	migrated.Crypto = &domain.Crypto{Secrets: &domain.CryptoSecrets{
		Mode: domain.CryptoHybrid, Since: domain.NewTime(nowForTest()),
	}}
	require.NoError(t, store.SaveInstallation(ctx, migrated))

	d := &Deps{Paths: paths, State: store, Backup: fakes.NewBackup()}
	got := d.checkSecretMigration(stale, keptFiles{left: []string{paths.AgeIdentityFile() + ".previous"}}).Run(ctx)

	assert.Equal(t, events.CheckWarn, got.Status, "%s", got.Message)
	assert.NotContains(t, got.Remedy, "by hand")
	assert.Contains(t, got.Remedy, "--finish")
}
