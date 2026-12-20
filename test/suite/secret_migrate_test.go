package suite

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age/armor"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/target"
	"github.com/morzecrew/morzer/internal/adapters/target/localdir"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// RFC 0077 §5.5: `secret recipients migrate --to hybrid` moves the whole set,
// machine identity included, in one operation, after the operator proves each
// new recovery key, and records the floor.

// offlineKey is a hybrid recovery identity kept where a test can decrypt with
// it, as the offline host keeps one.
type offlineKey struct {
	path, public string
}

func newOfflineKey(t *testing.T) offlineKey {
	t.Helper()
	path, public := hybridIdentityFile(t)
	return offlineKey{path: path, public: public}
}

// answer decrypts a challenge as `age -d -i` on the offline host does.
func (k offlineKey) answer(t *testing.T, challenge string) string {
	t.Helper()
	var out bytes.Buffer
	require.NoError(t, agecrypt.Decrypt(&out, armor.NewReader(strings.NewReader(challenge)), k.path))
	return strings.TrimSpace(out.String())
}

// migrationHarness is an installed release with a backup target and the fake
// store, whose set is X25519.
func migrationHarness(t *testing.T) (*harness, domain.Installation) {
	t.Helper()
	h := fleetHarness(t)
	h.Backup.Root = t.TempDir()
	h.Backup.Export = true
	// The harness's clock, which the migration's Since is read from too.
	h.Backup.Now = h.Deps.Now
	inst := h.install()
	h.setHookEnv()
	registry, err := target.NewRegistry(localdir.New())
	require.NoError(t, err)
	h.Deps.Targets, h.Deps.Objects = registry, registry
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "file://" + filepath.Join(t.TempDir(), "offsite")}}
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
	return h, inst
}

func migrate(t *testing.T, h *harness, opts ops.SecretMigrateOptions) (ops.Result, error) {
	t.Helper()
	if opts.To == "" {
		opts.To = "hybrid"
	}
	return ops.SecretMigrate(context.Background(), h.Deps, opts)
}

// answers runs the plan and answers each challenge with its key.
func answers(t *testing.T, h *harness, opts ops.SecretMigrateOptions, keys ...offlineKey) []string {
	t.Helper()
	opts.DryRun = true
	result, err := migrate(t, h, opts)
	require.NoError(t, err)
	report, ok := result.Data.(ops.SecretMigrateReport)
	require.True(t, ok)
	require.Len(t, report.Challenges, len(keys))
	out := make([]string, len(keys))
	for i, k := range keys {
		require.Equal(t, k.public, report.Challenges[i].RecoveryKey)
		out[i] = k.answer(t, report.Challenges[i].Challenge)
	}
	return out
}

func recipients(t *testing.T, h *harness) []ports.Recipient {
	t.Helper()
	keys, err := h.Secrets.Recipients(context.Background())
	require.NoError(t, err)
	return keys
}

// The plan prints a challenge per recovery key, each opened only by its key,
// and changes nothing.
func TestASecretMigrationPlanPrintsAChallengeEachRecoveryKeyOpens(t *testing.T) {
	h, _ := migrationHarness(t)
	a, b := newOfflineKey(t), newOfflineKey(t)
	before := recipients(t, h)

	result, err := migrate(t, h, ops.SecretMigrateOptions{Options: ops.Options{DryRun: true}, Recovery: []string{a.public, b.public}})
	require.NoError(t, err)
	report, ok := result.Data.(ops.SecretMigrateReport)
	require.True(t, ok)
	require.Len(t, report.Challenges, 2)
	assert.NotEqual(t, a.answer(t, report.Challenges[0].Challenge), b.answer(t, report.Challenges[1].Challenge))
	var out bytes.Buffer
	assert.Error(t, agecrypt.Decrypt(&out, armor.NewReader(strings.NewReader(report.Challenges[0].Challenge)), b.path),
		"a challenge opened with another recovery key")
	assert.Contains(t, result.Summary, "BEGIN AGE ENCRYPTED FILE")
	assert.Contains(t, result.Summary, "--recovery-answer")
	assert.Equal(t, []string{"db_password", "session_key"}, append(report.Rotate, report.Reset...))

	assert.Equal(t, before, recipients(t, h), "a plan changed the set")
	inst := installation(t, h)
	assert.Nil(t, inst.Crypto, "a plan recorded a floor")
}

// The run moves every key, records the floor and takes a backup to the new
// set.
func TestASecretMigrationMovesEveryKeyAndRecordsTheFloor(t *testing.T) {
	h, _ := migrationHarness(t)
	rec, op := newOfflineKey(t), newOfflineKey(t)
	opts := ops.SecretMigrateOptions{Recovery: []string{rec.public}, Operator: []string{op.public}}
	opts.RecoveryAnswers = answers(t, h, opts, rec)

	result, err := migrate(t, h, opts)
	require.NoError(t, err)
	report, ok := result.Data.(ops.SecretMigrateReport)
	require.True(t, ok)
	assert.NotEmpty(t, report.Machine)
	assert.Empty(t, report.Challenges)
	assert.Equal(t, domain.OpTypeSecretMigrate, result.Record.Type)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	assert.Contains(t, result.Summary, ".previous")

	kinds := map[ports.RecipientKind][]string{}
	for _, k := range recipients(t, h) {
		_, suite, err := agecrypt.ParseRecipient(k.PublicKey)
		require.NoError(t, err)
		assert.Equal(t, agecrypt.SuiteHybrid, suite)
		kinds[k.Kind] = append(kinds[k.Kind], k.PublicKey)
	}
	assert.Equal(t, []string{report.Machine}, kinds[ports.RecipientMachine])
	assert.Equal(t, []string{rec.public}, kinds[ports.RecipientRecovery])
	assert.Equal(t, []string{op.public}, kinds[ports.RecipientOperator])

	inst := installation(t, h)
	require.NotNil(t, inst.Crypto)
	require.NotNil(t, inst.Crypto.Secrets)
	assert.Equal(t, domain.CryptoHybrid, inst.Crypto.Secrets.Mode)
	assert.Equal(t, domain.NewTime(h.Deps.Now()), inst.Crypto.Secrets.Since)
	assert.False(t, inst.Crypto.Secrets.RecoveryProved.IsZero())
	assert.Equal(t, domain.InstallationSchemaVersion, inst.SchemaVersion)

	backups, err := h.Backup.List(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, backups, "no backup to the new set was taken")
	manifest, err := h.Backup.Inspect(context.Background(), backups[len(backups)-1])
	require.NoError(t, err)
	assert.Equal(t, "secret-migrate", manifest.Reason)

	report2, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	check := findCheck(t, report2, "crypto.secrets")
	assert.Contains(t, check.Message, "configured hybrid")
	assert.Contains(t, check.Message, "recovery proved 20")
}

// A backup that fails after the commit does not undo the move: the summary
// names it and the remedy, and the floor stands.
func TestASecretMigrationWhoseBackupFailsSaysSoAndKeepsTheMove(t *testing.T) {
	h, _ := migrationHarness(t)
	rec := newOfflineKey(t)
	opts := ops.SecretMigrateOptions{Recovery: []string{rec.public}}
	opts.RecoveryAnswers = answers(t, h, opts, rec)
	h.Backup.Fail = map[string]error{"Create": domain.BackupError(nil, "the disk is full")}

	result, err := migrate(t, h, opts)
	require.NoError(t, err)
	assert.Contains(t, result.Summary, "take one with `morzer backup`")
	assert.Equal(t, domain.CryptoHybrid, installation(t, h).Crypto.SecretsMode())
}

// A floor recorded with no proof time says so, rather than the zero time.
func TestDoctorSaysWhenAHybridFloorRecordsNoProof(t *testing.T) {
	h, inst := migrationHarness(t)
	inst.Crypto = &domain.Crypto{Secrets: &domain.CryptoSecrets{Mode: domain.CryptoHybrid, Since: domain.NewTime(h.Deps.Now())}}
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	check := findCheck(t, report, "crypto.secrets")
	assert.Contains(t, check.Message, "configured hybrid")
	assert.Contains(t, check.Message, "recovery proved not recorded")
}

// What the migration refuses, before it journals or changes anything.
func TestASecretMigrationRefusesBeforeItChangesAnything(t *testing.T) {
	rec := newOfflineKey(t)
	_, classical, err := agecrypt.GenerateIdentity(agecrypt.SuiteX25519)
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		opts  ops.SecretMigrateOptions
		setup func(*harness, domain.Installation)
		want  string
	}{
		"to x25519": {opts: ops.SecretMigrateOptions{To: "x25519", Recovery: []string{rec.public}}, want: "--to takes hybrid"},
		"no recovery key": {
			opts: ops.SecretMigrateOptions{}, want: "at least one --recovery key",
		},
		"a classical recovery key": {
			opts: ops.SecretMigrateOptions{Recovery: []string{classical}}, want: "is an X25519 key",
		},
		"a key given twice": {
			opts: ops.SecretMigrateOptions{Recovery: []string{rec.public}, Operator: []string{rec.public}}, want: "given twice",
		},
		"no answer": {
			opts: ops.SecretMigrateOptions{Recovery: []string{rec.public}}, want: "each key needs its answer",
		},
		"a wrong answer": {
			opts: ops.SecretMigrateOptions{Recovery: []string{rec.public}, RecoveryAnswers: []string{"aaaa-bbbb"}},
			want: "does not match its challenge",
		},
		"no backup target": {
			opts: ops.SecretMigrateOptions{Recovery: []string{rec.public}},
			setup: func(h *harness, inst domain.Installation) {
				inst.Backup.Targets = nil
				require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
			},
			want: "no backup target",
		},
		"a set already hybrid": {
			opts: ops.SecretMigrateOptions{Recovery: []string{rec.public}},
			setup: func(h *harness, _ domain.Installation) {
				h.Secrets.SetMachineRecipient(hybridKey(t))
			},
			want: "already on hybrid keys",
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, inst := migrationHarness(t)
			if tc.setup != nil {
				tc.setup(h, inst)
			}
			before := recipients(t, h)
			_, err := migrate(t, h, tc.opts)
			require.Error(t, err)
			assert.Contains(t, domain.AsError(err).Message, tc.want)
			assert.Equal(t, before, recipients(t, h))
			assert.Nil(t, installation(t, h).Crypto)
			records, err := h.Deps.State.Operations(context.Background(), ports.Filter{})
			require.NoError(t, err)
			for _, r := range records {
				assert.NotEqual(t, domain.OpTypeSecretMigrate, r.Type, "a refused migration was journaled")
			}
		})
	}
}

// A migration stopped after its intent is finished by --resume, which takes
// its keys from the journal and asks for no answer the stopped run had given:
// whether it stopped by a crash or by a failure, such as the installation
// record that could not be saved after the files moved.
func TestAnInterruptedSecretMigrationIsFinishedByResume(t *testing.T) {
	for name, stop := range map[string]error{
		"interrupted": domain.SecretsError(domain.ErrInterrupted, "the commit was stopped after its intent"),
		"failed":      domain.InstallationError(nil, "the installation record could not be saved"),
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := migrationHarness(t)
			rec := newOfflineKey(t)
			opts := ops.SecretMigrateOptions{Recovery: []string{rec.public}}
			opts.RecoveryAnswers = answers(t, h, opts, rec)
			h.Secrets.StopCommitAfterIntent(stop)

			_, err := migrate(t, h, opts)
			require.Error(t, err)
			assert.Nil(t, installation(t, h).Crypto, "a commit that stopped recorded the floor")
			pending, err := h.Secrets.MigrationPending()
			require.NoError(t, err)
			require.True(t, pending)

			_, err = migrate(t, h, opts)
			require.Error(t, err, "a fresh migration ran over an unfinished one")
			_, err = ops.Apply(context.Background(), h.Deps, ops.Options{})
			require.Error(t, err, "apply ran over a secret state half moved")
			assert.Contains(t, domain.AsError(err).Hint, "secret recipients migrate --resume")

			result, err := migrate(t, h, ops.SecretMigrateOptions{Options: ops.Options{Resume: true}})
			require.NoError(t, err)
			assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
			assert.Equal(t, domain.CryptoHybrid, installation(t, h).Crypto.SecretsMode())
			pending, err = h.Secrets.MigrationPending()
			require.NoError(t, err)
			assert.False(t, pending)
			var keys []string
			for _, k := range recipients(t, h) {
				keys = append(keys, k.PublicKey)
			}
			assert.Contains(t, keys, rec.public)
		})
	}
}

// A run stopped between verifying and committing leaves no intent, so a
// write may land before the resume. The resume stages again rather than
// install what was staged before that write.
func TestAResumedSecretMigrationKeepsAWriteMadeBeforeItsCommit(t *testing.T) {
	h, _ := migrationHarness(t)
	rec := newOfflineKey(t)
	opts := ops.SecretMigrateOptions{Recovery: []string{rec.public}}
	opts.RecoveryAnswers = answers(t, h, opts, rec)
	h.Secrets.Fail = map[string]error{"Commit": domain.SecretsError(domain.ErrInterrupted, "stopped before the intent")}
	_, err := migrate(t, h, opts)
	require.Error(t, err)
	h.Secrets.Fail = nil

	ctx := context.Background()
	require.NoError(t, h.Secrets.Set(ctx, "db_password", domain.NewSecret("set-after-verify")))
	_, err = migrate(t, h, ops.SecretMigrateOptions{Options: ops.Options{Resume: true}})
	require.NoError(t, err)
	set, err := h.Secrets.Load(ctx)
	require.NoError(t, err)
	v, _ := set.Get("db_password")
	assert.Equal(t, "set-after-verify", v.Reveal(), "the resume installed what was staged before the write")
}

// A run stopped after its commit settled, before the step's success was
// journaled, is finished by a resume that does not commit again.
func TestAResumedSecretMigrationDoesNotCommitTwice(t *testing.T) {
	h, _ := migrationHarness(t)
	rec := newOfflineKey(t)
	opts := ops.SecretMigrateOptions{Recovery: []string{rec.public}}
	opts.RecoveryAnswers = answers(t, h, opts, rec)
	h.Secrets.StopSettleAfterRemoving(domain.SecretsError(domain.ErrInterrupted, "stopped after settling"))
	first, err := migrate(t, h, opts)
	require.Error(t, err)
	machine, err := h.Secrets.IdentityPublicKey(context.Background())
	require.NoError(t, err)

	notHeld := notHeldWhileResumed(t, h, first.Record.ID)
	result, err := migrate(t, h, ops.SecretMigrateOptions{Options: ops.Options{Resume: true}})
	require.NoError(t, err)
	notHeld()
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	again, err := h.Secrets.IdentityPublicKey(context.Background())
	require.NoError(t, err)
	assert.Equal(t, machine, again, "the resume moved the keys again")
}

// A run stopped after the backup was created, before it was verified, takes
// it again on resume: the reference the first made is not journaled.
func TestAResumedSecretMigrationTakesItsBackupAgain(t *testing.T) {
	h, _ := migrationHarness(t)
	rec := newOfflineKey(t)
	opts := ops.SecretMigrateOptions{Recovery: []string{rec.public}}
	opts.RecoveryAnswers = answers(t, h, opts, rec)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	now := h.Backup.Now
	h.Backup.Now = func() time.Time {
		cancel()
		return now()
	}
	_, err := ops.SecretMigrate(ctx, h.Deps, ops.SecretMigrateOptions{To: "hybrid", Recovery: opts.Recovery,
		RecoveryAnswers: opts.RecoveryAnswers})
	require.Error(t, err)
	h.Backup.Now = now

	result, err := migrate(t, h, ops.SecretMigrateOptions{Options: ops.Options{Resume: true}})
	require.NoError(t, err)
	assert.NotContains(t, result.Summary, "backup to the new keys failed")
	for _, s := range result.Record.Steps {
		assert.Equal(t, domain.StepSucceeded, s.Status, "step %s", s.ID)
	}
}

// End to end against the real store and sops: the state moves, the old
// identity is kept and no longer opens it, and an export taken after it
// restores onto a new machine with the new recovery key, floor and all.
func TestRecoveryKeysMoveToHybridAndAnExportRestoresWithThem(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	_, classicalRecovery := generateRecoveryKey(t)
	origin := initOriginMachine(t, ctx, classicalRecovery)
	origin.wireBackupEngine(ctx)
	inst, err := origin.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "file://" + filepath.Join(t.TempDir(), "offsite")}}
	require.NoError(t, origin.Deps.State.SaveInstallation(ctx, inst))
	const known = "the-value-that-must-survive"
	require.NoError(t, origin.Deps.Secrets.Set(ctx, "db_password", domain.NewSecret(known)))
	oldIdentity, err := os.ReadFile(origin.Paths.AgeIdentityFile())
	require.NoError(t, err)

	rec := newOfflineKey(t)
	opts := ops.SecretMigrateOptions{To: "hybrid", Recovery: []string{rec.public}}
	plan := opts
	plan.DryRun = true
	result, err := ops.SecretMigrate(ctx, origin.Deps, plan)
	require.NoError(t, err)
	planned, ok := result.Data.(ops.SecretMigrateReport)
	require.True(t, ok)
	challenges := planned.Challenges
	require.Len(t, challenges, 1)
	opts.RecoveryAnswers = []string{rec.answer(t, challenges[0].Challenge)}
	_, err = ops.SecretMigrate(ctx, origin.Deps, opts)
	require.NoError(t, err)

	keys, err := origin.Secrets.Recipients(ctx)
	require.NoError(t, err)
	for _, k := range keys {
		_, suite, err := agecrypt.ParseRecipient(k.PublicKey)
		require.NoError(t, err)
		assert.Equal(t, agecrypt.SuiteHybrid, suite)
	}
	set, err := origin.Secrets.Load(ctx)
	require.NoError(t, err)
	v, _ := set.Get("db_password")
	assert.Equal(t, known, v.Reveal())
	previous, err := os.ReadFile(origin.Paths.AgeIdentityFile() + ".previous")
	require.NoError(t, err)
	assert.Equal(t, oldIdentity, previous)
	_, err = origin.Secrets.WithIdentity(origin.Paths.AgeIdentityFile() + ".previous").Load(ctx)
	assert.Error(t, err, "the old machine identity opens the new secret state")

	exportPath := filepath.Join(t.TempDir(), "demo.export.yaml")
	_, err = ops.Export(ctx, origin.Deps, ops.ExportOptions{Path: exportPath})
	require.NoError(t, err)
	export, err := ops.LoadExport(exportPath)
	require.NoError(t, err)
	require.NotEmpty(t, export.Secrets.Recipients)
	for _, r := range export.Secrets.Recipients {
		assert.Equal(t, string(agecrypt.SuiteHybrid), r.Suite, "the export does not name %s's suite", r.Kind)
	}
	// Shown for the reader, never trusted: import reads each key's suite
	// from the key, so a suite written wrong changes nothing.
	for i := range export.Secrets.Recipients {
		export.Secrets.Recipients[i].Suite = string(agecrypt.SuiteX25519)
	}
	rebuilt := newMachine(t, t.TempDir())
	_, err = ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{SourcePath: exportPath, Export: export, IdentityFile: rec.path})
	require.NoError(t, err, "the new recovery key does not restore the migrated installation")
	set, err = rebuilt.Secrets.Load(ctx)
	require.NoError(t, err)
	v, _ = set.Get("db_password")
	assert.Equal(t, known, v.Reveal())
	got, err := rebuilt.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, domain.CryptoHybrid, got.Crypto.SecretsMode(), "import dropped the floor")
}

// migrated runs a whole migration, its backup taken at the harness's time.
func migrated(t *testing.T, h *harness) {
	t.Helper()
	rec := newOfflineKey(t)
	opts := ops.SecretMigrateOptions{Recovery: []string{rec.public}}
	opts.RecoveryAnswers = answers(t, h, opts, rec)
	_, err := migrate(t, h, opts)
	require.NoError(t, err)
}

// afterTheMigration moves the backups a minute past the migration's second,
// where one is plainly taken after its commit.
func afterTheMigration(h *harness) {
	h.Backup.Now = func() time.Time { return h.Deps.Now().Add(time.Minute) }
}

func finish(t *testing.T, h *harness, dryRun bool) (ops.Result, error) {
	t.Helper()
	return ops.SecretMigrate(context.Background(), h.Deps,
		ops.SecretMigrateOptions{Options: ops.Options{DryRun: dryRun}, Finish: true})
}

func previousLeft(t *testing.T, h *harness) []string {
	t.Helper()
	left, err := h.Secrets.PreviousLeft()
	require.NoError(t, err)
	return left
}

// --finish verifies the backup the migration took, then removes the old
// identity and state; doctor nags until it does, and afterwards counts the
// backups that predate it, which the new keys do not open (RFC 0077 row 8).
func TestASecretMigrationIsFinishedOnceABackupSinceItVerifies(t *testing.T) {
	h, _ := migrationHarness(t)
	now := h.Backup.Now
	h.Backup.Now = func() time.Time { return h.Deps.Now().Add(-time.Hour) }
	_, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	h.Backup.Now = now
	migrated(t, h)

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	check := findCheck(t, report, "secrets.migration")
	assert.Equal(t, "warn", check.Status)
	assert.Contains(t, check.Message, "identity.previous")
	assert.Contains(t, check.Remedy, "migrate --finish")

	plan, err := finish(t, h, true)
	require.NoError(t, err)
	assert.Contains(t, plan.Summary, "would verify backup")
	assert.NotEmpty(t, previousLeft(t, h), "a plan removed the old files")

	result, err := finish(t, h, false)
	require.NoError(t, err)
	assert.Equal(t, domain.OpTypeSecretMigrateFinish, result.Record.Type)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	assert.Contains(t, result.Summary, "Keep the old recovery keys offline")
	assert.Empty(t, previousLeft(t, h))

	report, err = ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	check = findCheck(t, report, "secrets.migration")
	assert.Equal(t, "ok", check.Status)
	assert.Contains(t, check.Message, "1 retained backups predate it")

	again, err := finish(t, h, false)
	require.NoError(t, err)
	assert.Contains(t, again.Summary, "nothing to finish")

	// With no backup engine nothing was listed, so nothing can be counted.
	h.Deps.Backup = nil
	report, err = ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	check = findCheck(t, report, "secrets.migration")
	assert.Equal(t, "warn", check.Status)
	assert.Contains(t, check.Message, "cannot list the backups")
}

// With no backup taken since the migration, or one that does not verify, the
// old files stay and the refusal names `morzer backup`.
func TestASecretMigrationIsNotFinishedWithoutABackupThatVerifies(t *testing.T) {
	h, _ := migrationHarness(t)
	h.Backup.Fail = map[string]error{"Create": domain.BackupError(nil, "the disk is full")}
	migrated(t, h)
	h.Backup.Fail = nil

	_, err := finish(t, h, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no backup has been taken since the migration")
	assert.Contains(t, domain.AsError(err).Hint, "morzer backup")
	assert.NotEmpty(t, previousLeft(t, h))
	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	assert.Contains(t, findCheck(t, report, "secrets.migration").Remedy, "take a backup with `morzer backup`")
	h.Backup.Fail = map[string]error{"List": domain.BackupError(nil, "the backup directory cannot be read")}
	report, err = ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	check := findCheck(t, report, "secrets.migration")
	assert.Contains(t, check.Message, "cannot list the backups")
	assert.NotContains(t, check.Remedy, "--finish", "a --finish that cannot list the backups was recommended")
	h.Backup.Fail = nil

	afterTheMigration(h)
	_, err = ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	h.Backup.Fail = map[string]error{"Verify": domain.BackupError(nil, "a chunk is missing")}
	result, err := finish(t, h, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not verify")
	assert.Equal(t, domain.StatusFailed, result.Record.Status)
	finished, ok := result.Data.(ops.SecretMigrateFinishReport)
	require.True(t, ok)
	assert.Empty(t, finished.Removed, "a run that removed nothing reported files removed")
	assert.NotEmpty(t, previousLeft(t, h), "the old files went though the backup did not verify")
}

// A backup without the installation export does not carry the migrated
// state, so --finish verifies the newest one that does, and refuses while
// none taken since the migration does.
func TestASecretMigrationIsFinishedOnlyByABackupCarryingTheExport(t *testing.T) {
	h, _ := migrationHarness(t)
	h.Backup.Fail = map[string]error{"Create": domain.BackupError(nil, "the disk is full")}
	migrated(t, h)
	h.Backup.Fail = nil
	afterTheMigration(h)
	databaseOnly := ops.BackupOptions{Reason: "manual", Components: []ports.Component{ports.ComponentDatabase}}
	_, err := ops.Backup(context.Background(), h.Deps, databaseOnly)
	require.NoError(t, err)

	_, err = finish(t, h, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "carries the installation export")
	assert.Contains(t, domain.AsError(err).Hint, "morzer backup")
	assert.NotEmpty(t, previousLeft(t, h))

	full, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	now := h.Backup.Now
	h.Backup.Now = func() time.Time { return now().Add(time.Hour) }
	_, err = ops.Backup(context.Background(), h.Deps, databaseOnly)
	require.NoError(t, err)

	result, err := finish(t, h, false)
	require.NoError(t, err)
	ref, ok := full.Data.(ports.BackupRef)
	require.True(t, ok)
	assert.Contains(t, result.Summary, "verified backup "+ref.ID)
	assert.Equal(t, ref.ID, result.Record.Flags["backup"], "the journal does not say which backup let the old keys go")
	assert.Empty(t, previousLeft(t, h))
}

// Since is kept to the second, so a backup in the migration's own second may
// predate its commit and hold the old state: there only the migration's own
// backup, taken after the commit, counts.
func TestABackupInTheMigrationsSecondDoesNotFinishIt(t *testing.T) {
	h, _ := migrationHarness(t)
	h.Backup.Fail = map[string]error{"Create": domain.BackupError(nil, "the disk is full")}
	migrated(t, h)
	h.Backup.Fail = nil
	_, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)

	_, err = finish(t, h, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no backup has been taken since the migration")
	assert.NotEmpty(t, previousLeft(t, h))
}

// What --finish refuses: no migration, the flags of another run, and a commit
// not finished, which doctor fails on too.
func TestASecretMigrationFinishRefuses(t *testing.T) {
	h, _ := migrationHarness(t)
	_, err := finish(t, h, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no migration to finish")

	_, err = ops.SecretMigrate(context.Background(), h.Deps, ops.SecretMigrateOptions{To: "hybrid", Finish: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--finish takes none of the flags that start a migration")

	rec := newOfflineKey(t)
	opts := ops.SecretMigrateOptions{Recovery: []string{rec.public}}
	opts.RecoveryAnswers = answers(t, h, opts, rec)
	h.Secrets.StopCommitAfterIntent(domain.Interrupted("killed"))
	_, err = migrate(t, h, opts)
	require.Error(t, err)

	_, err = finish(t, h, false)
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "migrate --resume")
	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	check := findCheck(t, report, "secrets.migration")
	assert.Equal(t, "fail", check.Status, "%s / %s", check.Message, check.Remedy)
	assert.Contains(t, check.Remedy, "migrate --resume")
}

// killedFinish journals rec again as a --finish killed outright, its steps
// not begun, which refuses every other operation until it is finished.
func killedFinish(t *testing.T, h *harness, rec domain.OperationRecord) domain.OperationRecord {
	t.Helper()
	killed := rec
	killed.ID = "op-killed-finish"
	killed.Status = domain.StatusRunning
	killed.FinishedAt = domain.Time{}
	killed.StartedAt = domain.NewTime(time.Now().Add(time.Second))
	killed.Steps = append([]domain.StepRecord(nil), rec.Steps...)
	for i := range killed.Steps {
		killed.Steps[i].Status = domain.StepPending
	}
	require.NoError(t, h.Deps.State.AppendOperation(context.Background(), killed))
	return killed
}

func finishResume(t *testing.T, h *harness) (ops.Result, error) {
	t.Helper()
	return ops.SecretMigrate(context.Background(), h.Deps,
		ops.SecretMigrateOptions{Options: ops.Options{Resume: true}, Finish: true})
}

// A --finish killed before it removed anything refuses a plain --finish, as
// every unfinished operation does, and --finish --resume finishes it under
// its own record.
func TestAKilledFinishIsFinishedByResume(t *testing.T) {
	h, _ := migrationHarness(t)
	migrated(t, h)
	h.Secrets.Fail["FinishMigration"] = domain.SecretsError(nil, "a disk error")
	failed, err := finish(t, h, false)
	require.Error(t, err)
	delete(h.Secrets.Fail, "FinishMigration")
	killed := killedFinish(t, h, failed.Record)

	_, err = finish(t, h, false)
	require.Error(t, err, "a plain --finish ran beside a killed one")
	assert.Contains(t, domain.AsError(err).Hint, "--finish --resume")

	notHeld := notHeldWhileResumed(t, h, killed.ID)
	result, err := finishResume(t, h)
	require.NoError(t, err)
	notHeld()
	assert.Equal(t, killed.ID, result.Record.ID)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	assert.Empty(t, previousLeft(t, h))
}

// A --finish killed after it removed the files, before its record closed:
// --finish --resume closes the record rather than reporting nothing to do.
func TestAKilledFinishWithNothingLeftIsClosedByResume(t *testing.T) {
	h, _ := migrationHarness(t)
	migrated(t, h)
	done, err := finish(t, h, false)
	require.NoError(t, err)
	killed := killedFinish(t, h, done.Record)

	result, err := finishResume(t, h)
	require.NoError(t, err)
	assert.Equal(t, killed.ID, result.Record.ID)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	assert.Contains(t, result.Summary, "nothing was left to remove")
	unfinished, err := h.Deps.State.UnfinishedOperations(context.Background())
	require.NoError(t, err)
	assert.Empty(t, unfinished, "the killed --finish still blocks every operation")
}
