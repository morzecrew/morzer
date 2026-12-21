package suite

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// An export taken before the migration to hybrid keys, imported with --force
// over the migrated installation, lowers its secrets floor (RFC 0076 decision
// 8; RFC 0077 rows 20 and 22). Refused until the lowering is named; named, the
// hybrid machine identity is moved aside, kept 0400 under a name of its own,
// and the import mints an X25519 key in its place, attested and reported by
// doctor.
func TestAnImportLowersTheSecretsFloorOnlyWhenNamed(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	classicalPath, classicalRecovery := generateRecoveryKey(t)
	m := initOriginMachine(t, ctx, classicalRecovery)
	m.wireBackupEngine(ctx)
	inst, err := m.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "file://" + filepath.Join(t.TempDir(), "offsite")}}
	require.NoError(t, m.Deps.State.SaveInstallation(ctx, inst))
	exportPath, export := exportOf(t, ctx, m)

	rec := newOfflineKey(t)
	opts := ops.SecretMigrateOptions{To: "hybrid", Recovery: []string{rec.public}}
	plan := opts
	plan.DryRun = true
	result, err := ops.SecretMigrate(ctx, m.Deps, plan)
	require.NoError(t, err)
	planned, ok := result.Data.(ops.SecretMigrateReport)
	require.True(t, ok)
	opts.RecoveryAnswers = []string{rec.answer(t, planned.Challenges[0].Challenge)}
	_, err = ops.SecretMigrate(ctx, m.Deps, opts)
	require.NoError(t, err)
	hybridIdentity, err := os.ReadFile(m.Paths.AgeIdentityFile())
	require.NoError(t, err)

	importOpts := ops.ImportOptions{
		SourcePath: exportPath, Export: export, IdentityFile: classicalPath, Options: ops.Options{Force: true},
	}
	_, err = ops.Import(ctx, m.Deps, importOpts)
	require.Error(t, err, "an export of a lower floor replaced the installation unnamed")
	assert.Contains(t, domain.AsError(err).Hint, "--lower-floor secrets")
	got, err := m.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, domain.CryptoHybrid, got.Crypto.SecretsMode())
	after, err := os.ReadFile(m.Paths.AgeIdentityFile())
	require.NoError(t, err)
	assert.Equal(t, string(hybridIdentity), string(after), "the refused import touched the identity")

	importOpts.LowerFloor = "secrets"
	res, err := ops.Import(ctx, m.Deps, importOpts)
	require.NoError(t, err)

	aside, err := filepath.Glob(m.Paths.AgeIdentityFile() + ".lowered-*")
	require.NoError(t, err)
	require.Len(t, aside, 1, "the hybrid identity was not moved aside")
	kept, err := os.ReadFile(aside[0])
	require.NoError(t, err)
	assert.Equal(t, string(hybridIdentity), string(kept))
	info, err := os.Stat(aside[0])
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o400), info.Mode().Perm())

	key, err := m.Deps.Secrets.IdentityPublicKey(ctx)
	require.NoError(t, err)
	_, suite, err := agecrypt.ParseRecipient(key)
	require.NoError(t, err)
	assert.Equal(t, agecrypt.SuiteX25519, suite)
	set, err := m.Secrets.Load(ctx)
	require.NoError(t, err)
	v, _ := set.Get("db_password")
	assert.Equal(t, "a-value", v.Reveal())
	got, err = m.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, domain.CryptoCompatible, got.Crypto.SecretsMode())

	assert.Equal(t, "secrets", res.Record.Flags["lower_floor"], "the journal does not record the lowering")
	statement := filepath.Join(m.Paths.AttestationsDir(), res.Record.ID+".json")
	assert.FileExists(t, statement, "the lowering was not attested")

	// Run again: the identity is the export's suite now, so the move does
	// nothing, which is what lets a re-run finish an import stopped after it
	// (RFC 0077 row 22). The stop itself is not reproduced here.
	_, err = ops.Import(ctx, m.Deps, importOpts)
	require.NoError(t, err)
	again, err := filepath.Glob(m.Paths.AgeIdentityFile() + ".lowered-*")
	require.NoError(t, err)
	assert.Equal(t, aside, again)

	report, err := ops.Doctor(ctx, m.Deps)
	require.NoError(t, err)
	var found bool
	for _, r := range report.Results {
		if r.ID == "secrets.identity-aside" {
			found = true
			assert.Contains(t, r.Message, aside[0])
		}
	}
	assert.True(t, found, "doctor does not report the identity moved aside")

	// The migration's old identity and state outlive the floor it raised:
	// doctor still names them, and not --finish, which finishes only a
	// migration the record still holds.
	previous, err := filepath.Glob(m.Paths.AgeIdentityFile() + ".previous")
	require.NoError(t, err)
	require.Len(t, previous, 1, "the migration kept no old identity")
	migration := findCheck(t, report, "secrets.migration")
	assert.Equal(t, string(events.CheckWarn), migration.Status, "%s", migration.Message)
	assert.Contains(t, migration.Message, previous[0])
	assert.NotContains(t, migration.Remedy, "--finish")
}

// A dry run says when a named lowering would move an identity of another
// suite aside, at the same floor too: a classical export over a hybrid
// identity that no crypto section records (RFC 0077 row 20).
func TestADryRunSaysWhenTheLoweringMovesTheIdentityAside(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	recoveryPath, recoveryPub := generateRecoveryKey(t)
	origin := initOriginMachine(t, ctx, recoveryPub)
	exportPath, export := exportOf(t, ctx, origin)

	rebuilt := newMachine(t, t.TempDir())
	placeHybridIdentity(t, rebuilt.Paths.AgeIdentityFile())
	before, err := os.ReadFile(rebuilt.Paths.AgeIdentityFile())
	require.NoError(t, err)

	res, err := ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
		SourcePath: exportPath, Export: export, IdentityFile: recoveryPath, LowerFloor: "secrets",
		Options: ops.Options{Force: true, DryRun: true},
	})
	require.NoError(t, err)
	assert.Contains(t, res.Summary, "moves this machine's "+string(agecrypt.SuiteHybrid)+" identity aside")
	after, err := os.ReadFile(rebuilt.Paths.AgeIdentityFile())
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "the dry run moved the identity")
}

// A directory it cannot read is not a directory with no identity aside in it:
// doctor says it could not look.
func TestDoctorDoesNotReportNoIdentityAsideWhenItCannotLook(t *testing.T) {
	requireSOPS(t)
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory whatever its mode")
	}
	ctx := context.Background()
	_, recoveryPub := generateRecoveryKey(t)
	m := initOriginMachine(t, ctx, recoveryPub)
	identity := m.Paths.AgeIdentityFile()
	require.NoError(t, os.WriteFile(identity+".lowered-20261210T000000Z", []byte("kept"), 0o400))
	dir := filepath.Dir(identity)
	require.NoError(t, os.Chmod(dir, 0o300))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	report, err := ops.Doctor(ctx, m.Deps)
	require.NoError(t, err)
	for _, r := range report.Results {
		if r.ID == "secrets.identity-aside" {
			assert.NotEqual(t, events.CheckOK, r.Status, "an unreadable directory was reported as holding nothing: %s", r.Message)
			return
		}
	}
	t.Fatal("doctor ran no secrets.identity-aside check")
}

// An import stopped after the move is finished by running it again, and doctor
// names its record where it says to clear it: the bare clear acknowledges the
// first record held, which beside another is not necessarily this one (#877).
// The record named is the one whose journal says it moved a file found aside;
// with none, doctor names no record and leaves it to status.
func TestDoctorNamesTheImportItSaysToClear(t *testing.T) {
	for name, tc := range map[string]struct {
		moved  bool
		remedy string
	}{
		"the import that moved it":   {moved: true, remedy: "`morzer status --clear-intervention=op_moved`"},
		"no import that says it did": {remedy: "as `morzer status` names it"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.install()
			ctx := context.Background()
			aside := h.Deps.Paths.AgeIdentityFile() + ".lowered-20261210T000000Z"
			require.NoError(t, os.WriteFile(aside, []byte("kept"), 0o400))
			moved := domain.OperationRecord{
				SchemaVersion: domain.OperationSchemaVersion, ID: "op_moved", Type: domain.OpTypeImport,
				Status: domain.StatusInterrupted, StartedAt: domain.NewTime(time.Now()),
				Steps: []domain.StepRecord{{ID: "move-identity-aside", Status: domain.StepSucceeded,
					NoReturn: "the machine identity was moved aside to " + aside}},
			}
			if tc.moved {
				moved.Flags = map[string]string{"identity_aside": aside}
			}
			// A newer import, stopped before any move, is the first held.
			for _, rec := range []domain.OperationRecord{moved, {
				SchemaVersion: domain.OperationSchemaVersion, ID: "op_other", Type: domain.OpTypeImport,
				Status: domain.StatusRunning, StartedAt: domain.NewTime(time.Now().Add(time.Minute)),
			}} {
				require.NoError(t, h.Deps.State.AppendOperation(ctx, rec))
			}

			report, err := ops.Doctor(ctx, h.Deps)
			require.NoError(t, err)
			check := findCheck(t, report, "secrets.identity-aside")
			assert.Equal(t, string(events.CheckWarn), check.Status, "%s", check.Message)
			assert.Contains(t, check.Message, "did not finish")
			assert.Contains(t, check.Remedy, tc.remedy)
			assert.NotContains(t, check.Remedy, "op_other", "doctor named an import that moved nothing")
		})
	}
}
