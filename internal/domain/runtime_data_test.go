package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Data per runtime, RFC 0084 §5.4: a runtime may keep no data while the
// release's other runtimes keep theirs.

// twoRuntimesOneKeepingNoData is #656's release: Compose with the release-wide backup
// keys, data operations and schema bounds, and a native runtime that keeps no
// data, at the floor that reads the key.
func twoRuntimesOneKeepingNoData() Manifest {
	m := validManifest()
	m.Compatibility.MinManagerVersion = MustParseVersion(RuntimeDataMinManagerVersion)
	m.Compatibility.DatabaseSchemaMin, m.Compatibility.DatabaseSchemaMax = 12, 14
	m.Compatibility.DatabaseSchemaProduces = 14
	m.Backup = BackupSpec{
		Volumes:    map[string]VolumeSpec{"cache": {Consistency: VolumeHot}},
		OffMachine: OffMachineExpected,
	}
	hook := func(name string) OperationSteps {
		return OperationSteps{{Kind: OperationKindHook, Command: []string{"hooks/" + name}}}
	}
	m.Operations = map[string]OperationSteps{
		OpBackup: hook("backup"), OpRestore: hook("restore"), OpMigrate: hook("migrate"),
		OpSmokeTest: hook("smoke-test"),
	}
	m.Runtimes["native"] = RuntimeDecl{
		Files:  []RuntimeFile{{File: "services.yaml"}},
		Backup: &RuntimeBackup{Data: BackupDataNone},
	}
	return m
}

func TestTheReleaseWideBackupKeysStayBesideARuntimeThatKeepsNoData(t *testing.T) {
	m := twoRuntimesOneKeepingNoData()
	require.NoError(t, m.Validate(), "decision 9: they serve the other runtimes")
}

// Decision 8: each reader asks about one runtime, and the one that keeps no
// data finds no data operation, no off-machine expectation and no schema.
func TestARuntimeThatKeepsNoDataIsAskedAboutItself(t *testing.T) {
	m := twoRuntimesOneKeepingNoData()

	assert.False(t, m.KeepsNoData(LegacyRuntimeName))
	assert.True(t, m.KeepsNoData("native"))

	assert.True(t, m.ExpectsOffMachine(LegacyRuntimeName))
	assert.False(t, m.ExpectsOffMachine("native"))

	for _, op := range []string{OpBackup, OpRestore, OpMigrate} {
		_, declared := m.Operation(LegacyRuntimeName, op, "linux")
		assert.True(t, declared, op)
		_, declared = m.Operation("native", op, "linux")
		assert.False(t, declared, "%s is found on a runtime that keeps no data", op)
		assert.Empty(t, m.OperationSteps("native", op, "linux"), op)
	}
	_, declared := m.Operation("native", OpSmokeTest, "linux")
	assert.True(t, declared, "an operation about something other than data is everyone's")

	assert.Equal(t, m.Compatibility, m.EffectiveCompatibility(LegacyRuntimeName))
	native := m.EffectiveCompatibility("native")
	assert.Equal(t, DatabaseNone, native.Database)
	assert.Zero(t, native.DatabaseSchemaMin)
	assert.Zero(t, native.DatabaseSchemaMax)
	assert.Zero(t, native.DatabaseSchemaProduces)
	assert.Equal(t, m.Compatibility.MinManagerVersion, native.MinManagerVersion)

	// A database the release names is the other runtimes', not this one's.
	m.Compatibility.Database = "postgres"
	assert.Equal(t, DatabaseNone, m.EffectiveCompatibility("native").Database)
	assert.Equal(t, DatabaseKind("postgres"), m.EffectiveCompatibility(LegacyRuntimeName).Database)
}

// The release-wide key keeps its own answers: every runtime keeps no data,
// and a database the release names is kept as RFC 0063 §5.2 reads it.
func TestTheReleaseWideKeyAnswersForEveryRuntime(t *testing.T) {
	m := validManifest()
	m.Backup.Data = BackupDataNone
	m.Compatibility.Database = "postgres"
	for _, runtime := range []string{LegacyRuntimeName, "native", ""} {
		assert.True(t, m.KeepsNoData(runtime))
		assert.Equal(t, DatabaseKind("postgres"), m.EffectiveCompatibility(runtime).Database)
	}
}

// Decision 10, the key's one value, and decision 11's floor.
func TestARuntimesBackupDataIsValidated(t *testing.T) {
	problem := func(edit func(*Manifest)) string {
		t.Helper()
		m := twoRuntimesOneKeepingNoData()
		edit(&m)
		err := m.Validate()
		if err == nil {
			return ""
		}
		return err.Error()
	}
	setNative := func(b *RuntimeBackup) func(*Manifest) {
		return func(m *Manifest) {
			decl := m.Runtimes["native"]
			decl.Backup = b
			m.Runtimes["native"] = decl
		}
	}

	assert.Contains(t, problem(setNative(&RuntimeBackup{Data: "some"})),
		`runtimes.native.backup.data: must be "none", got "some"`)
	assert.Contains(t, problem(setNative(&RuntimeBackup{})),
		`runtimes.native.backup.data: must be "none", got ""`, "a block that says nothing")

	assert.Contains(t, problem(func(m *Manifest) {
		m.Backup = BackupSpec{Data: BackupDataNone}
		m.Operations = nil
		m.Compatibility.DatabaseSchemaMin, m.Compatibility.DatabaseSchemaMax = 0, 0
		m.Compatibility.DatabaseSchemaProduces = 0
	}), "runtimes.native.backup.data: must not be declared beside backup.data: none")

	assert.Contains(t, problem(func(m *Manifest) {
		decl := m.Runtimes[LegacyRuntimeName]
		decl.Backup = &RuntimeBackup{Data: BackupDataNone}
		m.Runtimes[LegacyRuntimeName] = decl
	}), "backup.data: must be declared once, as backup.data: none, since every runtime declares")

	for _, b := range []*RuntimeBackup{{Data: BackupDataNone}, {}} {
		assert.Contains(t, problem(func(m *Manifest) {
			setNative(b)(m)
			m.Compatibility.MinManagerVersion = MustParseVersion("0.24.0")
		}), "compatibility.min_manager_version: must be at least "+RuntimeDataMinManagerVersion+
			", because a runtime declares backup")
	}
}
