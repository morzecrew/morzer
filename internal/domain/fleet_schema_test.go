package domain_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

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
			Enabled: true, Target: "s3://b/state", Authority: domain.AuthorityKeys{key}, Hint: "_morzer.demo.example.com",
			Applied: &domain.SyncDocument{Serial: 40, AuthorityKeyID: domain.MinisignKeyID(key), FleetSchema: schema},
		},
	}
}

func TestARowIsWrittenInTheSchemaTheAuthorityReads(t *testing.T) {
	newest := domain.NewFleetRow(domain.FleetRowInputs{Installation: statedInstallation(0)})
	require.Equal(t, 8, newest.Schema,
		"a document that states nothing is treated as today, short of schema 9 (RFC 0078 decision 47)")
	require.NotNil(t, newest.Sync)
	require.NotEmpty(t, newest.Sync.HintInterval)

	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: statedInstallation(6)})
	assert.Equal(t, 6, row.Schema)
	assert.Empty(t, row.Sync.HintInterval, "a schema 6 row carries a field schema 7 added")
	assert.NotEmpty(t, row.FleetSchedule, "a field schema 6 has is left out")

	inst := statedInstallation(6)
	inst.Sync.Authority = domain.AuthorityKeys{"RWQanother"}
	assert.Equal(t, 8, domain.NewFleetRow(domain.FleetRowInputs{Installation: inst}).Schema,
		"a document another key signed says what this authority reads")

	assert.Equal(t, domain.FleetSchemaVersion,
		domain.NewFleetRow(domain.FleetRowInputs{Installation: statedInstallation(domain.FleetSchemaVersion + 1)}).Schema,
		"an authority that reads a newer schema is written a newer one than this manager has")
}

func TestARowThatNeedsANewerSchemaKeepsItAndSaysWhy(t *testing.T) {
	inst := statedInstallation(6)
	inst.Policy.FleetInterval = "5m"
	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: inst})
	assert.Equal(t, 8, row.Schema, "kept at the newest an authority that states no 9 gets")
	assert.Equal(t, "5m0s", row.FleetInterval)
	assert.NotEmpty(t, row.Sync.HintInterval, "a row kept at its newest left out one of its fields")

	inst.Sync.Intervals = &domain.SyncIntervals{Serial: 40, AuthorityKeyID: inst.Sync.Applied.AuthorityKeyID,
		State: domain.IntervalsRefused, Class: domain.IntervalsNotAllowed, FleetInterval: "2m"}
	schema := inst.FleetRowSchema("")
	assert.Equal(t, domain.FleetRowSchema{Authority: 6, Written: 8, Needs: []domain.FleetSchemaNeed{
		{Field: "fleet_interval", Schema: 7}, {Field: "sync.intervals", Schema: 7},
	}}, schema)
	assert.Equal(t, "schema 8; the authority reads 6 and must update: schema 7 is needed for fleet_interval; "+
		"schema 7 is needed for sync.intervals", schema.Describe())

	inst.Policy.FleetInterval = ""
	schema = inst.FleetRowSchema("")
	assert.Equal(t, []domain.FleetSchemaNeed{{Field: "sync.intervals", Schema: 7}}, schema.Needs,
		"each field that needs the schema is judged on its own")
}

func TestARowIsNeverWrittenOlderThanThisManagerKnows(t *testing.T) {
	schema := statedInstallation(5).FleetRowSchema("")
	assert.Equal(t, domain.FleetRowSchema{Authority: 5, Written: 8, Needs: []domain.FleetSchemaNeed{{Schema: 6}}}, schema)
	assert.Contains(t, schema.Describe(), "this manager writes no schema older than 6")
}

func TestTheSchemaWrittenIsDescribed(t *testing.T) {
	assert.Equal(t, domain.FleetRowSchema{Authority: 6, Written: 6}, statedInstallation(6).FleetRowSchema(""))
	assert.Equal(t, "schema 6, which the authority reads", statedInstallation(6).FleetRowSchema("").Describe())
	assert.Equal(t, "schema 7, which the authority reads", statedInstallation(7).FleetRowSchema("").Describe())
	assert.Equal(t, "schema 8, which the authority reads", statedInstallation(8).FleetRowSchema("").Describe())
	assert.Equal(t, "schema 9, which the authority reads", statedInstallation(9).FleetRowSchema("").Describe())
	assert.Equal(t, "schema 8; no document says which schema the authority reads",
		statedInstallation(0).FleetRowSchema("").Describe())
}

// Writing an older schema detaches the row: the one it was made from keeps
// its fields.
func TestAnOlderSchemaLeavesTheRowItCameFromWhole(t *testing.T) {
	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: statedInstallation(0)})
	older, needs := row.InSchema(6)
	require.Empty(t, needs)
	assert.Equal(t, 6, older.Schema)
	assert.Empty(t, older.Sync.HintInterval)
	assert.Equal(t, 8, row.Schema)
	assert.NotEmpty(t, row.Sync.HintInterval, "writing an older schema reached into the row it came from")

	same, needs := row.InSchema(0)
	assert.Equal(t, row, same)
	assert.Empty(t, needs)
}

// RFC 0082 P3: backup.attestations needs no schema of its own, so a row for an
// authority that reads 7 is written in 7 without it, and the row it came from
// keeps it (decision 15).
func TestTheAttestationBoundsAreLeftOutOfASchemaSevenRow(t *testing.T) {
	kept := 500
	row := domain.NewFleetRow(domain.FleetRowInputs{
		Installation: statedInstallation(0),
		Backup:       &domain.FleetBackup{Targets: 1, Attestations: &domain.FleetAttestations{Kept: &kept}},
	})
	require.Equal(t, 8, row.Schema)
	older, needs := row.InSchema(7)
	assert.Empty(t, needs, "the attestation bounds kept a row newer than its authority reads")
	assert.Equal(t, 7, older.Schema)
	require.NotNil(t, older.Backup)
	assert.Nil(t, older.Backup.Attestations)
	assert.Equal(t, 1, older.Backup.Targets, "leaving the bounds out cleared the rest of the block")
	require.NotNil(t, row.Backup.Attestations, "writing schema 7 reached into the row it came from")
	assert.Equal(t, 500, *row.Backup.Attestations.Kept)

	// A row with no backup block has nothing to leave out.
	bare, needs := domain.NewFleetRow(domain.FleetRowInputs{Installation: statedInstallation(0)}).InSchema(7)
	assert.Empty(t, needs)
	assert.Equal(t, 7, bare.Schema)
}

// A recipient longer than schema 7 reads whole, as a hybrid key is, keeps the
// row at 8, so an authority that reads 7 refuses it by version rather than
// cutting the key (RFC 0077 decision 23). An X25519 key goes in a 7 row.
func TestALongAgeRecipientKeepsTheRowAtTheSchemaThatReadsItWhole(t *testing.T) {
	inst := statedInstallation(7)
	hybrid := "age1pq1" + strings.Repeat("q", domain.MaxAgeRecipient-len("age1pq1"))
	x25519 := "age1" + strings.Repeat("q", 58)

	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: inst, AgeRecipient: hybrid})
	assert.Equal(t, 8, row.Schema)
	assert.Equal(t, hybrid, row.AgeRecipient, "the row cut the key")
	assert.Equal(t, domain.FleetRowSchema{Authority: 7, Written: 8, Needs: []domain.FleetSchemaNeed{
		{Field: "age_recipient", Schema: 8},
	}}, inst.FleetRowSchema(hybrid))

	row = domain.NewFleetRow(domain.FleetRowInputs{Installation: inst, AgeRecipient: x25519})
	assert.Equal(t, 7, row.Schema)
	assert.Equal(t, x25519, row.AgeRecipient, "a schema 7 row lost a key schema 7 reads whole")
	assert.Equal(t, domain.FleetRowSchema{Authority: 7, Written: 7}, inst.FleetRowSchema(x25519))

	edge := strings.Repeat("q", domain.MaxAttestedText)
	assert.Equal(t, 7, domain.NewFleetRow(domain.FleetRowInputs{Installation: inst, AgeRecipient: edge}).Schema,
		"a recipient schema 7 reads whole was held to 8")
}

// Schema 9 and its signing_keys are written only for an authority whose
// applied document states 9 or more: one that states less, or nothing, may run
// a manager that lists a row's set as a broken row (RFC 0078 decisions 47 and
// 48).
func TestSchema9IsWrittenOnlyForAnAuthorityThatReadsIt(t *testing.T) {
	const minisign = "RWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3"
	for stated, want := range map[int]int{0: 8, 6: 6, 8: 8, 9: 9, 10: 10, 11: 11, 12: 11} {
		t.Run(fmt.Sprintf("the authority states %d", stated), func(t *testing.T) {
			inst := statedInstallation(stated)
			inst.Signing = domain.Signing{PublicKey: minisign, PQKey: testPQKey(1)}
			row := domain.NewFleetRow(domain.FleetRowInputs{Installation: inst})
			assert.Equal(t, want, row.Schema)
			assert.Equal(t, minisign, row.SigningKey)
			if want >= 9 {
				assert.Equal(t, []string{minisign, testPQKey(1)}, row.SigningKeys)
			} else {
				assert.Empty(t, row.SigningKeys)
			}
		})
	}

	// A row an authority reading 6 cannot take is kept at 8, never 9.
	inst := statedInstallation(6)
	inst.Policy.FleetInterval = "5m"
	inst.Signing = domain.Signing{PublicKey: minisign, PQKey: testPQKey(1)}
	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: inst})
	assert.Equal(t, 8, row.Schema)
	assert.Empty(t, row.SigningKeys)
}

// A schema 9 row names the suites sync.authority pins, each by its key id and
// never by the key, so an authority signing with both suites can find the
// machines that still check minisign alone (#774). An older row leaves them
// out, as the manager that wrote it did.
func TestARowNamesTheSuitesItsAuthorityIsPinnedBy(t *testing.T) {
	minisign := statedInstallation(9).Sync.Authority[0]
	pq := testPQKey(1)
	pqKey, err := domain.ParsePublicKey(pq)
	require.NoError(t, err)
	for stated, want := range map[int][]domain.FleetAuthorityKey{
		9: {{Suite: "minisign-ed25519", KeyID: domain.MinisignKeyID(minisign)}, {Suite: "mldsa65", KeyID: pqKey.ID()}},
		8: nil,
	} {
		inst := statedInstallation(stated)
		inst.Sync.Authority = domain.AuthorityKeys{minisign, pq}
		row := domain.NewFleetRow(domain.FleetRowInputs{Installation: inst})
		require.NotNil(t, row.Sync)
		assert.Equal(t, want, row.Sync.AuthorityKeys, "stated %d", stated)
		assert.Equal(t, domain.MinisignKeyID(minisign), row.Sync.AuthorityKeyID, "stated %d", stated)
		body, err := json.Marshal(row)
		require.NoError(t, err)
		assert.NotContains(t, string(body), strings.TrimPrefix(pq, "mldsa65:"), "a row carried the authority's key")
	}

	// One pinned key is one suite.
	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: statedInstallation(9)})
	assert.Equal(t, []domain.FleetAuthorityKey{{Suite: "minisign-ed25519", KeyID: domain.MinisignKeyID(minisign)}},
		row.Sync.AuthorityKeys)
}

// A schema 10 row moves its keys into the identity object beside it and names
// it by the digest of its bytes; a row of 9 keeps its keys and has none
// (#722).
func TestASchema10RowWritesItsKeysIntoItsIdentity(t *testing.T) {
	const minisign = "RWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3"
	inst := statedInstallation(10)
	inst.Signing = domain.Signing{PublicKey: minisign}
	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: inst, AgeRecipient: "age1recipient"})
	require.Equal(t, 10, row.Schema)

	written, body, err := row.WithIdentity()
	require.NoError(t, err)
	assert.Equal(t, domain.IdentityDigest(body), written.IdentityDigest)
	assert.Empty(t, written.SigningKey)
	assert.Empty(t, written.SigningKeys)
	assert.Empty(t, written.AgeRecipient)
	var identity domain.FleetIdentity
	require.NoError(t, json.Unmarshal(body, &identity))
	assert.Equal(t, domain.FleetIdentity{
		Schema: 10, SigningKey: minisign, SigningKeys: []string{minisign}, AgeRecipient: "age1recipient",
	}, identity)
	assert.Equal(t, minisign, row.SigningKey, "the row it was taken from lost its keys")

	older := domain.NewFleetRow(domain.FleetRowInputs{Installation: statedInstallation(9), AgeRecipient: "age1recipient"})
	kept, body, err := older.WithIdentity()
	require.NoError(t, err)
	assert.Nil(t, body)
	assert.Equal(t, older, kept)
}

// A row states fleet.heartbeat only while the timer runs on an interval
// shorter than it, and only in schema 10 (#723).
func TestARowStatesItsHeartbeat(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		stated                   int
		interval, beat, schedule string
		want                     string
	}{
		{"set", 10, "1m", "15m", "", "15m0s"},
		{"unset", 10, "1m", "", "", ""},
		{"no longer than the interval", 10, "15m", "15m", "", ""},
		{"on the calendar", 10, "", "15m", "hourly", ""},
		{"schema 9", 9, "1m", "15m", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := statedInstallation(tc.stated)
			inst.Policy.FleetInterval, inst.Policy.FleetHeartbeat, inst.Policy.FleetSchedule = tc.interval, tc.beat, tc.schedule
			row := domain.NewFleetRow(domain.FleetRowInputs{Installation: inst})
			assert.Equal(t, tc.want, row.Heartbeat)
			assert.Equal(t, tc.stated, row.Schema)
		})
	}

	inst := statedInstallation(10)
	inst.Policy.FleetInterval, inst.Policy.FleetHeartbeat = "1m", "15m"
	assert.Equal(t, 15*time.Minute, inst.FleetHeartbeatInForce())
	inst.Backup.Targets = nil
	assert.Zero(t, inst.FleetHeartbeatInForce(), "a heartbeat is in force with no fleet timer")
	inst = statedInstallation(10)
	inst.Policy.FleetSchedule, inst.Policy.FleetHeartbeat = "hourly", "15m"
	assert.Zero(t, inst.FleetHeartbeatInForce(), "a heartbeat is in force on the calendar")
}
