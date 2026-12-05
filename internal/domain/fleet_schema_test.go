package domain_test

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// A machine writes its row in the schema its authority reads, when nothing in
// it needs a newer one (#551).

// statedInstallation follows an authority whose applied document stated
// schema, with a hint and a fleet timer, so the row carries every field
// schema 7 added that this machine fills by default.
func statedInstallation(schema int) domain.Installation {
	key := base64.StdEncoding.EncodeToString(append([]byte("Ed"), make([]byte, 40)...))
	return domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion, ID: "inst_01", Product: "demo",
		Backup: domain.BackupConfig{Targets: []domain.BackupTargetConfig{{URL: "s3://b/p"}}},
		Sync: domain.SyncConfig{
			Enabled: true, Target: "s3://b/state", Authority: key, Hint: "_morzer.demo.example.com",
			Applied: &domain.SyncDocument{Serial: 40, AuthorityKeyID: domain.MinisignKeyID(key), FleetSchema: schema},
		},
	}
}

func TestARowIsWrittenInTheSchemaTheAuthorityReads(t *testing.T) {
	newest := domain.NewFleetRow(domain.FleetRowInputs{Installation: statedInstallation(0)})
	require.Equal(t, domain.FleetSchemaVersion, newest.Schema, "a document that states nothing is treated as today")
	require.NotNil(t, newest.Sync)
	require.NotEmpty(t, newest.Sync.HintInterval)

	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: statedInstallation(6)})
	assert.Equal(t, 6, row.Schema)
	assert.Empty(t, row.Sync.HintInterval, "a schema 6 row carries a field schema 7 added")
	assert.NotEmpty(t, row.FleetSchedule, "a field schema 6 has is left out")

	inst := statedInstallation(6)
	inst.Sync.Authority = "RWQanother"
	assert.Equal(t, domain.FleetSchemaVersion, domain.NewFleetRow(domain.FleetRowInputs{Installation: inst}).Schema,
		"a document another key signed says what this authority reads")

	assert.Equal(t, domain.FleetSchemaVersion,
		domain.NewFleetRow(domain.FleetRowInputs{Installation: statedInstallation(domain.FleetSchemaVersion + 1)}).Schema,
		"an authority that reads a newer schema is written a newer one than this manager has")
}

func TestARowThatNeedsANewerSchemaKeepsItAndSaysWhy(t *testing.T) {
	inst := statedInstallation(6)
	inst.Policy.FleetInterval = "5m"
	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: inst})
	assert.Equal(t, 7, row.Schema)
	assert.Equal(t, "5m0s", row.FleetInterval)
	assert.NotEmpty(t, row.Sync.HintInterval, "a row kept at 7 left out one of its fields")

	inst.Sync.Intervals = &domain.SyncIntervals{Serial: 40, AuthorityKeyID: inst.Sync.Applied.AuthorityKeyID,
		State: domain.IntervalsRefused, Class: domain.IntervalsNotAllowed, FleetInterval: "2m"}
	schema := inst.FleetRowSchema()
	assert.Equal(t, domain.FleetRowSchema{Authority: 6, Written: 7, Needs: []domain.FleetSchemaNeed{
		{Field: "fleet_interval", Schema: 7}, {Field: "sync.intervals", Schema: 7},
	}}, schema)
	assert.Equal(t, "schema 7, newer than the 6 the authority reads: schema 7 is needed for fleet_interval; "+
		"schema 7 is needed for sync.intervals, so the authority must update", schema.Describe())

	inst.Policy.FleetInterval = ""
	schema = inst.FleetRowSchema()
	assert.Equal(t, []domain.FleetSchemaNeed{{Field: "sync.intervals", Schema: 7}}, schema.Needs,
		"each field that needs the schema is judged on its own")
}

func TestARowIsNeverWrittenOlderThanThisManagerKnows(t *testing.T) {
	schema := statedInstallation(5).FleetRowSchema()
	assert.Equal(t, domain.FleetRowSchema{Authority: 5, Written: 7, Needs: []domain.FleetSchemaNeed{{Schema: 6}}}, schema)
	assert.Contains(t, schema.Describe(), "this manager writes no schema older than 6")
}

func TestTheSchemaWrittenIsDescribed(t *testing.T) {
	assert.Equal(t, domain.FleetRowSchema{Authority: 6, Written: 6}, statedInstallation(6).FleetRowSchema())
	assert.Equal(t, "schema 6, which the authority reads", statedInstallation(6).FleetRowSchema().Describe())
	assert.Equal(t, "schema 7, which the authority reads", statedInstallation(8).FleetRowSchema().Describe())
	assert.Equal(t, "schema 7; no document says which schema the authority reads",
		statedInstallation(0).FleetRowSchema().Describe())
}

// Writing an older schema detaches the row: the one it was made from keeps
// its fields.
func TestAnOlderSchemaLeavesTheRowItCameFromWhole(t *testing.T) {
	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: statedInstallation(0)})
	older, needs := row.InSchema(6)
	require.Empty(t, needs)
	assert.Equal(t, 6, older.Schema)
	assert.Empty(t, older.Sync.HintInterval)
	assert.Equal(t, domain.FleetSchemaVersion, row.Schema)
	assert.NotEmpty(t, row.Sync.HintInterval, "writing an older schema reached into the row it came from")

	same, needs := row.InSchema(0)
	assert.Equal(t, row, same)
	assert.Empty(t, needs)
}
