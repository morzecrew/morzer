package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A release declaring its product keeps no data, at the manager version that
// reads the key (RFC 0063).
func manifestWithNoData() Manifest {
	m := validManifest()
	m.Compatibility.MinManagerVersion = MustParseVersion(BackupNoDataMinManagerVersion)
	m.Backup.Data = BackupDataNone
	m.Operations = nil
	return m
}

func TestAReleaseMayDeclareItKeepsNoData(t *testing.T) {
	m := manifestWithNoData()
	require.NoError(t, m.Validate())
	assert.True(t, m.Backup.KeepsNoData())
}

// Anything that says the product keeps data contradicts the declaration, so it
// cannot hide data a backup would otherwise capture (decision 3).
func TestNoDataIsRefusedBesideWhatSaysThereIsData(t *testing.T) {
	hook := func(name string) func(*Manifest) {
		return func(m *Manifest) {
			m.Operations = map[string]OperationSteps{name: {{Kind: OperationKindHook, Command: []string{"hooks/" + name}}}}
		}
	}
	cases := map[string]struct {
		edit  func(*Manifest)
		field string
	}{
		"a backup operation":  {hook(OpBackup), "operations.backup"},
		"a restore operation": {hook(OpRestore), "operations.restore"},
		"a migrate operation": {hook(OpMigrate), "operations.migrate"},
		"backup.volumes": {func(m *Manifest) {
			m.Backup.Volumes = map[string]VolumeSpec{"uploads": {Consistency: VolumeConsistencies[0]}}
		}, "backup.volumes"},
		"off_machine":       {func(m *Manifest) { m.Backup.OffMachine = OffMachineExpected }, "backup.off_machine"},
		"a schema minimum":  {func(m *Manifest) { m.Compatibility.DatabaseSchemaMin = 1 }, "compatibility.database_schema_min"},
		"a schema maximum":  {func(m *Manifest) { m.Compatibility.DatabaseSchemaMax = 1 }, "compatibility.database_schema_max"},
		"a schema produced": {func(m *Manifest) { m.Compatibility.DatabaseSchemaProduces = 1 }, "compatibility.database_schema_produces"},
		"an older manager": {func(m *Manifest) {
			m.Compatibility.MinManagerVersion = MustParseVersion("0.19.1")
		}, "compatibility.min_manager_version"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := manifestWithNoData()
			tc.edit(&m)
			err := m.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.field)
		})
	}
}

func TestABackupDataDeclarationOtherThanNoneIsRefused(t *testing.T) {
	m := manifestWithNoData()
	m.Backup.Data = "ephemeral"
	err := m.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `backup.data: must be "none", or absent, got "ephemeral"`)
}

// A product that keeps no data keeps no database, so the gates read a release
// declaring only backup.data: none as compatibility.database: none (§5.2).
func TestAReleaseThatKeepsNoDataKeepsNoDatabaseForTheGates(t *testing.T) {
	m := manifestWithNoData()
	assert.Empty(t, m.Compatibility.Database, "the declaration is read, not rewritten")
	assert.Equal(t, DatabaseNone, m.EffectiveCompatibility().Database)

	m.Backup.Data = ""
	assert.Empty(t, m.EffectiveCompatibility().Database, "a release with data says nothing of a database")
}
