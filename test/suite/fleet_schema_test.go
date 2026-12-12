package suite

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// A machine writes its fleet row in the schema its authority reads (#551).
// The authority here runs this manager with Deps.FleetSchema standing in for
// an older release's: it reads rows up to that schema and states it.

// olderAuthority is an authority rig whose manager reads fleet rows up to
// schema, and whose machine's row was published by a manager on it.
func olderAuthority(t *testing.T, schema int) *authorityRig {
	t.Helper()
	a := newAuthorityRig(t)
	a.h.Deps.FleetSchema = schema
	a.rewriteRow(t, func(row map[string]any) { row["schema"] = schema })
	return a
}

// rewriteRow edits the row on the target and signs it again with the
// machine's key, as a manager that wrote it so would have.
func (a *authorityRig) rewriteRow(t *testing.T, edit func(map[string]any)) {
	t.Helper()
	ctx := context.Background()
	key, err := domain.FleetKey(a.inst.Product, a.inst.ID)
	require.NoError(t, err)
	path := filepath.Join(a.offsite, filepath.FromSlash(key))
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	var row map[string]any
	require.NoError(t, json.Unmarshal(body, &row))
	edit(row)
	body, err = json.Marshal(row)
	require.NoError(t, err)
	sig, err := a.h.Deps.Signer.Sign(ctx, body, "morzer fleet "+a.inst.Product+" "+a.inst.ID)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, body, 0o644))
	require.NoError(t, os.WriteFile(path+".minisig", sig.Encoded, 0o644))
}

// fleetRowStatus is the machine's row as the authority reads it.
func (a *authorityRig) fleetRowStatus(t *testing.T) ops.FleetRowStatus {
	t.Helper()
	list, err := ops.FleetList(context.Background(), a.h.Deps, ops.FleetListOptions{
		TargetOptions: ops.TargetOptions{URL: a.target}, Roster: a.roster, StaleAfter: -1,
	})
	require.NoError(t, err)
	require.Len(t, list.Rows, 1)
	return list.Rows[0]
}

func (a *authorityRig) publishSerial(t *testing.T, serial int64, doc string) (ops.StatePublishReport, error) {
	t.Helper()
	opts := a.publishOpts(doc)
	opts.Serial = serial
	return a.statePublish(t, opts)
}

// The dotdash case: the machine's manager moved to a newer fleet schema than
// the authority's reads. Applying a document that states the authority's, it
// writes its row in that one, so the authority still reads the row and still
// publishes to the machine.
func TestAMachineWritesItsRowInTheSchemaItsAuthorityReads(t *testing.T) {
	a := olderAuthority(t, 6)
	report, err := a.publishSerial(t, 100, "parameters:\n  log_level: debug\n")
	require.NoError(t, err, "the row a schema 6 manager published is refused")
	assert.Equal(t, 6, report.FleetSchema, "the document does not state the schema the authority reads")

	assert.Equal(t, domain.SyncOK, a.syncOK(t).Result)
	status := a.fleetRowStatus(t)
	require.Empty(t, status.Problem, "the authority cannot read the row the machine wrote after its document")
	require.NotNil(t, status.Row)
	assert.Equal(t, 6, status.Row.Schema)

	_, err = a.publishSerial(t, 101, "parameters:\n  log_level: info\n")
	require.NoError(t, err, "the authority's state publish refuses the machine")
	assert.Equal(t, domain.SyncOK, a.syncOK(t).Result)
	assert.Equal(t, "info", installation(t, a.h).Parameters["log_level"])

	sync, err := ops.SyncStatus(context.Background(), a.h.Deps)
	require.NoError(t, err)
	assert.Equal(t, &domain.FleetRowSchema{Authority: 6, Written: 6}, sync.FleetRow)
	check := a.doctorCheck(t)
	assert.Equal(t, "ok", check.Status)
	assert.Contains(t, check.Message, "schema 6, which the authority reads")
}

func (a *authorityRig) doctorCheck(t *testing.T) checkResult {
	t.Helper()
	report, err := ops.Doctor(context.Background(), a.h.Deps)
	require.NoError(t, err)
	return findCheck(t, report, "sync.fleet-schema")
}

// An authority on the newest schema states it, which is what production does:
// Deps.FleetSchema is zero there. It reads a schema a release before its
// machines write it (RFC 0076 decision 2), so the row stays at the one they
// write.
func TestAnAuthorityStatesTheSchemaItReads(t *testing.T) {
	a := newAuthorityRig(t)
	report, err := a.publishSerial(t, 100, "parameters:\n  log_level: debug\n")
	require.NoError(t, err)
	assert.Equal(t, domain.FleetReadSchema, report.FleetSchema)
	assert.Equal(t, domain.SyncOK, a.syncOK(t).Result)
	assert.Equal(t, domain.FleetReadSchema, a.state(t).Applied.FleetSchema)
	assert.Equal(t, domain.FleetSchemaVersion, a.fleetRowStatus(t).Row.Schema)
}

// A row that needs a field the authority's schema lacks is written in the
// newest, as today, and the machine says why. Once nothing needs it, the row
// is in the authority's schema again.
func TestARowThatNeedsANewerSchemaSaysWhy(t *testing.T) {
	ctx := context.Background()
	a := olderAuthority(t, 6)
	interval := func(every string) {
		inst, err := a.h.Deps.State.LoadInstallation(ctx)
		require.NoError(t, err)
		inst.Policy.FleetInterval = every
		require.NoError(t, a.h.Deps.State.SaveInstallation(ctx, inst))
	}
	interval("5m")
	_, err := a.publishSerial(t, 100, "parameters:\n  log_level: debug\n")
	require.NoError(t, err)
	assert.Equal(t, domain.SyncOK, a.syncOK(t).Result)

	assert.Contains(t, a.fleetRowStatus(t).Problem, "written by a newer manager (schema 8, this manager reads 6)")
	sync, err := ops.SyncStatus(ctx, a.h.Deps)
	require.NoError(t, err)
	assert.Equal(t, &domain.FleetRowSchema{Authority: 6, Written: 8, Needs: []domain.FleetSchemaNeed{
		{Field: "fleet_interval", Schema: 7},
	}}, sync.FleetRow)
	check := a.doctorCheck(t)
	assert.Equal(t, "warn", check.Status)
	assert.Contains(t, check.Message, "the authority reads 6 and must update: schema 7 is needed for fleet_interval")
	assert.Contains(t, check.Remedy, "update the manager the authority publishes with")

	interval("")
	_, err = ops.FleetPublish(ctx, a.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	assert.Empty(t, a.fleetRowStatus(t).Problem, "a row that no longer needs schema 7 is still written in it")
	_, err = a.publishSerial(t, 101, "parameters:\n  log_level: info\n")
	require.NoError(t, err)
	assert.Equal(t, "ok", a.doctorCheck(t).Status)
}

// An authority that states nothing is treated as today. A row from a manager
// on 0.22.0, whose parser refuses the field, gets a document without it, so
// the machine writes its newest schema, which the older authority cannot read.
func TestAMachineWhoseAuthorityStatesNothingWritesItsNewest(t *testing.T) {
	ctx := context.Background()
	a := olderAuthority(t, 6)
	a.rewriteRow(t, func(row map[string]any) { row["manager_version"] = "0.22.0" })
	report, err := a.publishSerial(t, 100, "parameters:\n  log_level: debug\n")
	require.NoError(t, err)
	assert.Zero(t, report.FleetSchema, "a document states the schema to a manager that refuses the field")

	assert.Equal(t, domain.SyncOK, a.syncOK(t).Result)
	assert.Zero(t, a.state(t).Applied.FleetSchema)
	assert.Contains(t, a.fleetRowStatus(t).Problem, "written by a newer manager (schema 8, this manager reads 6)")
	_, err = a.publishSerial(t, 101, "parameters:\n  log_level: info\n")
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "does not verify against the roster's key: it was written by a newer manager")

	sync, err := ops.SyncStatus(ctx, a.h.Deps)
	require.NoError(t, err)
	assert.Nil(t, sync.FleetRow)
	check := a.doctorCheck(t)
	assert.Equal(t, "ok", check.Status)
	assert.Contains(t, check.Message, "no document says which schema the authority reads")
}

// rawBackup is the backup block of the machine's row as it sits on the target.
func (a *authorityRig) rawBackup(t *testing.T) (schema float64, backup map[string]any) {
	t.Helper()
	key, err := domain.FleetKey(a.inst.Product, a.inst.ID)
	require.NoError(t, err)
	body, err := os.ReadFile(filepath.Join(a.offsite, filepath.FromSlash(key)))
	require.NoError(t, err)
	var row struct {
		Schema float64        `json:"schema"`
		Backup map[string]any `json:"backup"`
	}
	require.NoError(t, json.Unmarshal(body, &row))
	return row.Schema, row.Backup
}

// RFC 0082 P3: the row reports both attestation bounds, a count and null for
// one unset, to an authority that reads schema 8 or later; a machine whose
// authority reads 7 writes 7 without them (decisions 14 and 15).
func TestTheRowReportsTheAttestationBounds(t *testing.T) {
	ctx := context.Background()
	for _, authority := range []int{0, 7} {
		var a *authorityRig
		if authority == 0 {
			a = newAuthorityRig(t)
		} else {
			a = olderAuthority(t, authority)
		}
		inst := installation(t, a.h)
		inst.Policy.RetainAttestations = 500
		require.NoError(t, a.h.Deps.State.SaveInstallation(ctx, inst))
		_, err := a.publishSerial(t, 100, "parameters:\n  log_level: debug\n")
		require.NoError(t, err)
		require.Equal(t, domain.SyncOK, a.syncOK(t).Result)
		_, err = ops.FleetPublish(ctx, a.h.Deps, ops.FleetPublishOptions{})
		require.NoError(t, err)

		schema, backup := a.rawBackup(t)
		if authority == 7 {
			assert.Equal(t, float64(7), schema)
			assert.NotContains(t, backup, "attestations", "a schema 7 row carries a field schema 8 added")
			assert.Empty(t, a.fleetRowStatus(t).Problem)
			continue
		}
		assert.Equal(t, float64(domain.FleetSchemaVersion), schema)
		assert.Equal(t, map[string]any{"kept": float64(500), "kept_remote": nil}, backup["attestations"])
		require.NotNil(t, a.fleetRowStatus(t).Row.Backup.Attestations, "the authority does not read the bounds back")
	}
}
