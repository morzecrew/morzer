package sopsage_test

import (
	"context"
	"os"
	osexec "os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// RFC 0077 §5.5 and §5.6, the store's half of the migration to hybrid keys:
// staged files, verified, moved under an intent record whose digests decide
// what a crash left.

type migrationRig struct {
	dir, identity, file string
	store               *sopsage.Store
	recovery            string
	oldIdentity         []byte
	oldState            []byte
}

func newMigrationRig(t *testing.T) *migrationRig {
	t.Helper()
	if _, err := osexec.LookPath("sops"); err != nil {
		t.Skip("sops is not installed")
	}
	ctx := context.Background()
	r := &migrationRig{dir: t.TempDir()}
	r.identity = filepath.Join(r.dir, "age", "identity")
	r.file = filepath.Join(r.dir, "secrets.sops.yaml")
	_, err := sopsage.GenerateIdentity(r.identity)
	require.NoError(t, err)
	r.store = sopsage.New(infraexec.New(), r.file, r.identity)
	require.NoError(t, r.store.Set(ctx, "db_password", domain.NewSecret("hunter2")))
	require.NoError(t, r.store.Set(ctx, "api_token", domain.NewSecret("t0ken")))
	_, r.recovery, err = agecrypt.GenerateIdentity(agecrypt.SuiteHybrid)
	require.NoError(t, err)
	r.oldIdentity, err = os.ReadFile(r.identity)
	require.NoError(t, err)
	r.oldState, err = os.ReadFile(r.file)
	require.NoError(t, err)
	return r
}

func (r *migrationRig) begin(t *testing.T) ports.SecretMigration {
	t.Helper()
	m, release, err := r.store.BeginMigration(context.Background())
	require.NoError(t, err)
	t.Cleanup(release)
	return m
}

// stage stages and verifies the new set, as the operation does before commit.
func (r *migrationRig) stage(t *testing.T, m ports.SecretMigration) string {
	t.Helper()
	ctx := context.Background()
	machine, err := m.Stage(ctx, string(agecrypt.SuiteHybrid),
		[]ports.Recipient{{PublicKey: r.recovery, Kind: ports.RecipientRecovery}})
	require.NoError(t, err)
	require.NoError(t, m.Verify(ctx, string(agecrypt.SuiteHybrid), domain.SecretSchema{}, filepath.Join(r.dir, "scratch")))
	return machine
}

// moved asserts the new set is in place, the old kept beside it, and the
// values the same.
func (r *migrationRig) moved(t *testing.T, machine string) {
	t.Helper()
	ctx := context.Background()
	keys, err := r.store.Recipients(ctx)
	require.NoError(t, err)
	require.Len(t, keys, 2)
	for _, k := range keys {
		_, suite, err := agecrypt.ParseRecipient(k.PublicKey)
		require.NoError(t, err)
		assert.Equal(t, agecrypt.SuiteHybrid, suite, "the state names a %s key", suite)
	}
	pub, err := r.store.IdentityPublicKey(ctx)
	require.NoError(t, err)
	assert.Equal(t, machine, pub)
	set, err := r.store.Load(ctx)
	require.NoError(t, err)
	v, _ := set.Get("db_password")
	assert.Equal(t, "hunter2", v.Reveal())

	previous, err := os.ReadFile(r.identity + ".previous")
	require.NoError(t, err)
	assert.Equal(t, r.oldIdentity, previous)
	info, err := os.Stat(r.identity + ".previous")
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o400), info.Mode().Perm())
	previous, err = os.ReadFile(r.file + ".previous")
	require.NoError(t, err)
	assert.Equal(t, r.oldState, previous)

	// The old identity opens the old state and not the new.
	old := sopsage.New(infraexec.New(), r.file, r.identity+".previous")
	_, err = old.Load(ctx)
	assert.Error(t, err, "the old machine identity opens the new secret state")

	pending, err := r.store.MigrationPending()
	require.NoError(t, err)
	assert.False(t, pending, "the intent record outlived the commit")
	for _, path := range []string{r.identity, r.file, filepath.Join(r.dir, "secrets.recipients.yaml")} {
		_, err := os.Stat(path + ".staged")
		assert.ErrorIs(t, err, os.ErrNotExist, "%s is still staged", path)
	}
}

func TestRecoveryMigrationMovesTheWholeSetAndKeepsTheOld(t *testing.T) {
	r := newMigrationRig(t)
	m := r.begin(t)
	machine := r.stage(t, m)

	// Nothing has moved before commit.
	current, err := os.ReadFile(r.file)
	require.NoError(t, err)
	assert.Equal(t, r.oldState, current)

	require.NoError(t, m.Commit(context.Background()))
	require.NoError(t, m.Settle(context.Background()))
	r.moved(t, machine)
}

// Every write refuses while an intent record exists: the files may be half
// moved (§5.6). The migration itself still finishes.
func TestRecoveryMigrationRefusesWritesWhileItsIntentExists(t *testing.T) {
	r := newMigrationRig(t)
	m := r.begin(t)
	machine := r.stage(t, m)
	require.NoError(t, sopsage.WriteMigrationIntent(m))

	err := r.store.Set(context.Background(), "db_password", domain.NewSecret("changed"))
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "migrate --resume")
	err = r.store.AddRecipient(context.Background(), ports.Recipient{PublicKey: r.recovery, Kind: ports.RecipientRecovery})
	require.Error(t, err, "a recipient was added to a set half moved")

	require.NoError(t, m.Commit(context.Background()))
	require.NoError(t, m.Settle(context.Background()))
	r.moved(t, machine)
}

// A crash between two renames is finished by the next commit: the digests say
// which file moved (§5.6).
func TestRecoveryMigrationFinishesACommitACrashCut(t *testing.T) {
	r := newMigrationRig(t)
	m := r.begin(t)
	machine := r.stage(t, m)
	require.NoError(t, sopsage.WriteMigrationIntent(m))
	require.NoError(t, os.Rename(r.identity, r.identity+".previous"))
	require.NoError(t, os.Rename(r.identity+".staged", r.identity))
	require.NoError(t, os.Rename(r.file, r.file+".previous"))

	require.NoError(t, m.Commit(context.Background()))
	require.NoError(t, m.Settle(context.Background()))
	r.moved(t, machine)
}

// A staged file gone before it could move: the old set is put back whole, and
// the migration says so rather than finishing half of it.
func TestRecoveryMigrationPutsTheOldSetBackWhenTheNewCannotFinish(t *testing.T) {
	r := newMigrationRig(t)
	m := r.begin(t)
	r.stage(t, m)
	require.NoError(t, sopsage.WriteMigrationIntent(m))
	require.NoError(t, os.Rename(r.identity, r.identity+".previous"))
	require.NoError(t, os.Rename(r.identity+".staged", r.identity))
	require.NoError(t, os.Remove(r.file+".staged"))

	err := m.Commit(context.Background())
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "keys it started from are back")

	identity, err := os.ReadFile(r.identity)
	require.NoError(t, err)
	assert.Equal(t, r.oldIdentity, identity)
	set, err := r.store.Load(context.Background())
	require.NoError(t, err)
	v, _ := set.Get("api_token")
	assert.Equal(t, "t0ken", v.Reveal())
	pending, err := r.store.MigrationPending()
	require.NoError(t, err)
	assert.False(t, pending)
}

// A file matching neither side is refused and named, never guessed.
func TestRecoveryMigrationRefusesAFileMatchingNeitherSet(t *testing.T) {
	r := newMigrationRig(t)
	m := r.begin(t)
	r.stage(t, m)
	require.NoError(t, sopsage.WriteMigrationIntent(m))
	require.NoError(t, os.Remove(r.file+".staged"))
	require.NoError(t, os.WriteFile(r.file, []byte("sops: {}\n"), 0o600))

	err := m.Commit(context.Background())
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, r.file)
	pending, err := r.store.MigrationPending()
	require.NoError(t, err)
	assert.True(t, pending, "the record that names both digests was removed")
}

// A file that is in place but matches neither set is refused, even when the
// old one waits beside it: putting the old back would overwrite it.
func TestRecoveryMigrationRefusesToPutBackOverAFileItDidNotWrite(t *testing.T) {
	r := newMigrationRig(t)
	m := r.begin(t)
	r.stage(t, m)
	require.NoError(t, sopsage.WriteMigrationIntent(m))
	require.NoError(t, os.Rename(r.identity, r.identity+".previous"))
	require.NoError(t, os.WriteFile(r.identity, []byte("AGE-SECRET-KEY-SOMEONE-ELSES\n"), 0o400))
	require.NoError(t, os.Remove(r.file+".staged"))

	err := m.Commit(context.Background())
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, r.identity)
	got, err := os.ReadFile(r.identity)
	require.NoError(t, err)
	assert.Equal(t, "AGE-SECRET-KEY-SOMEONE-ELSES\n", string(got), "the file was replaced")
}

// A staged path that is a link is refused, at staging and at commit: promoted,
// the live identity or state would be whatever it points at.
func TestRecoveryMigrationRefusesALinkAtAStagedPath(t *testing.T) {
	t.Run("the staged identity", func(t *testing.T) {
		r := newMigrationRig(t)
		elsewhere := filepath.Join(r.dir, "elsewhere")
		_, err := sopsage.GenerateSuiteIdentity(elsewhere, agecrypt.SuiteHybrid)
		require.NoError(t, err)
		require.NoError(t, os.Symlink(elsewhere, r.identity+".staged"))
		m := r.begin(t)
		_, err = m.Stage(context.Background(), string(agecrypt.SuiteHybrid),
			[]ports.Recipient{{PublicKey: r.recovery, Kind: ports.RecipientRecovery}})
		require.Error(t, err)
		assert.Contains(t, domain.AsError(err).Message, "not a regular file")
	})
	t.Run("the staged state", func(t *testing.T) {
		r := newMigrationRig(t)
		m := r.begin(t)
		r.stage(t, m)
		staged := r.file + ".staged"
		require.NoError(t, os.Rename(staged, staged+".real"))
		require.NoError(t, os.Symlink(staged+".real", staged))
		err := m.Commit(context.Background())
		require.Error(t, err)
		assert.Contains(t, domain.AsError(err).Message, "not a regular file")
		current, err := os.ReadFile(r.file)
		require.NoError(t, err)
		assert.Equal(t, r.oldState, current, "the state moved")
	})
}

// A required secret left unset fails both renders alike, and that is apply's
// to report, not the migration's.
func TestRecoveryMigrationVerifyLeavesAnUnsetRequiredSecretToApply(t *testing.T) {
	r := newMigrationRig(t)
	ctx := context.Background()
	m := r.begin(t)
	_, err := m.Stage(ctx, string(agecrypt.SuiteHybrid), []ports.Recipient{{PublicKey: r.recovery, Kind: ports.RecipientRecovery}})
	require.NoError(t, err)
	schema := domain.SecretSchema{Secrets: []domain.SecretDeclaration{{Name: "never_set", Required: true}}}
	require.NoError(t, m.Verify(ctx, string(agecrypt.SuiteHybrid), schema, filepath.Join(r.dir, "scratch")))
}

// A render that fails for another reason compared nothing, so it fails the
// check, even when both fail alike.
func TestRecoveryMigrationVerifyFailsWhenNeitherStateRenders(t *testing.T) {
	r := newMigrationRig(t)
	ctx := context.Background()
	gated := sopsage.New(infraexec.New(), r.file, r.identity, sopsage.WithRenderGate(func(context.Context) error {
		return domain.SecretsError(nil, "this disk is not encrypted")
	}))
	m, release, err := gated.BeginMigration(ctx)
	require.NoError(t, err)
	defer release()
	_, err = m.Stage(ctx, string(agecrypt.SuiteHybrid), []ports.Recipient{{PublicKey: r.recovery, Kind: ports.RecipientRecovery}})
	require.NoError(t, err)
	schema := domain.SecretSchema{Secrets: []domain.SecretDeclaration{{Name: "db_password", Required: true}}}
	err = m.Verify(ctx, string(agecrypt.SuiteHybrid), schema, filepath.Join(r.dir, "scratch"))
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "this disk is not encrypted")
}

// A write that lands between staging and verifying is caught: the staged state
// no longer holds what the current one does.
func TestRecoveryMigrationVerifyCatchesAWriteAfterStaging(t *testing.T) {
	r := newMigrationRig(t)
	ctx := context.Background()
	m := r.begin(t)
	_, err := m.Stage(ctx, string(agecrypt.SuiteHybrid), []ports.Recipient{{PublicKey: r.recovery, Kind: ports.RecipientRecovery}})
	require.NoError(t, err)
	require.NoError(t, r.store.Set(ctx, "db_password", domain.NewSecret("a-new-value-0")))

	err = m.Verify(ctx, string(agecrypt.SuiteHybrid), domain.SecretSchema{}, filepath.Join(r.dir, "scratch"))
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "does not hold what the current state holds")

	require.NoError(t, m.Discard(ctx))
	_, err = os.Stat(r.identity + ".staged")
	assert.ErrorIs(t, err, os.ErrNotExist, "the staged identity outlived its discard")
}

// Verify renders both states with the release's schema and compares them.
func TestRecoveryMigrationVerifyRendersBothStates(t *testing.T) {
	r := newMigrationRig(t)
	ctx := context.Background()
	m := r.begin(t)
	_, err := m.Stage(ctx, string(agecrypt.SuiteHybrid), []ports.Recipient{{PublicKey: r.recovery, Kind: ports.RecipientRecovery}})
	require.NoError(t, err)
	schema := domain.SecretSchema{Secrets: []domain.SecretDeclaration{{Name: "db_password", Required: true}}}
	scratch := filepath.Join(r.dir, "scratch")
	require.NoError(t, os.Mkdir(scratch, 0o700))
	require.NoError(t, m.Verify(ctx, string(agecrypt.SuiteHybrid), schema, scratch))
	_, err = os.Stat(scratch)
	assert.ErrorIs(t, err, os.ErrNotExist, "the rendered secrets outlived the check")
}

// The challenge is the same each time for one recipient, and another for
// another, so a dry run and the run after it agree without storing it.
func TestRecoveryChallengeIsDerivedNotStored(t *testing.T) {
	r := newMigrationRig(t)
	ctx := context.Background()
	a, err := r.store.RecoveryChallenge(ctx, "inst_01", r.recovery)
	require.NoError(t, err)
	again, err := r.store.RecoveryChallenge(ctx, "inst_01", r.recovery)
	require.NoError(t, err)
	assert.Equal(t, a, again)
	assert.Regexp(t, `^[a-z2-7]{4}(-[a-z2-7]{4}){5}$`, a)

	_, other, err := agecrypt.GenerateIdentity(agecrypt.SuiteHybrid)
	require.NoError(t, err)
	b, err := r.store.RecoveryChallenge(ctx, "inst_01", other)
	require.NoError(t, err)
	assert.NotEqual(t, a, b)
	c, err := r.store.RecoveryChallenge(ctx, "inst_02", r.recovery)
	require.NoError(t, err)
	assert.NotEqual(t, a, c)
}

// --finish removes the old identity and state a commit kept, and the new set
// still opens the state; run again, it finds nothing left (RFC 0077 row 8).
func TestRecoveryMigrationFinishRemovesWhatTheCommitKept(t *testing.T) {
	r := newMigrationRig(t)
	m := r.begin(t)
	r.stage(t, m)
	require.NoError(t, m.Commit(context.Background()))
	require.NoError(t, m.Settle(context.Background()))

	left, err := r.store.PreviousLeft()
	require.NoError(t, err)
	assert.Contains(t, left, r.identity+".previous")
	assert.Contains(t, left, r.file+".previous")

	require.NoError(t, r.store.FinishMigration(context.Background()))
	for _, path := range left {
		_, err := os.Lstat(path)
		assert.ErrorIs(t, err, os.ErrNotExist, "%s outlived --finish", path)
	}
	left, err = r.store.PreviousLeft()
	require.NoError(t, err)
	assert.Empty(t, left)
	set, err := r.store.Load(context.Background())
	require.NoError(t, err)
	v, _ := set.Get("db_password")
	assert.Equal(t, "hunter2", v.Reveal())
	require.NoError(t, r.store.FinishMigration(context.Background()), "a second --finish has nothing to do")
}

// The old identity is 0400, which its owner cannot open for writing: a user
// installation's --finish makes it writable, overwrites it, then removes it.
// A second link to the file sees what the overwrite left.
func TestRecoveryMigrationFinishOverwritesAnIdentityItsOwnerCannotWrite(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a 0400 file regardless")
	}
	r := newMigrationRig(t)
	m := r.begin(t)
	r.stage(t, m)
	require.NoError(t, m.Commit(context.Background()))
	require.NoError(t, m.Settle(context.Background()))
	previous := r.identity + ".previous"
	require.NoError(t, os.Chmod(previous, 0o400))
	link := filepath.Join(filepath.Dir(previous), "identity.link")
	require.NoError(t, os.Link(previous, link))
	before, err := os.ReadFile(link)
	require.NoError(t, err)
	require.NotEmpty(t, before)

	require.NoError(t, r.store.FinishMigration(context.Background()))
	_, err = os.Lstat(previous)
	assert.ErrorIs(t, err, os.ErrNotExist)
	after, err := os.ReadFile(link)
	require.NoError(t, err)
	assert.Equal(t, make([]byte, len(before)), after, "the old identity was removed without being overwritten")
}

// While a commit's intent exists the .previous files may be all the old set
// there is, so --finish refuses and names --resume.
func TestRecoveryMigrationFinishRefusesWhileItsIntentExists(t *testing.T) {
	r := newMigrationRig(t)
	m := r.begin(t)
	r.stage(t, m)
	require.NoError(t, sopsage.WriteMigrationIntent(m))
	require.NoError(t, os.Rename(r.identity, r.identity+".previous"))

	err := r.store.FinishMigration(context.Background())
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "migrate --resume")
	_, err = os.Stat(r.identity + ".previous")
	assert.NoError(t, err, "the old identity went while the commit was unfinished")
}

// A .previous path that is not a regular file was not written by a commit:
// --finish refuses it rather than removing what it holds.
func TestRecoveryMigrationFinishRefusesWhatIsNotAFileItKept(t *testing.T) {
	r := newMigrationRig(t)
	m := r.begin(t)
	r.stage(t, m)
	require.NoError(t, m.Commit(context.Background()))
	require.NoError(t, m.Settle(context.Background()))
	require.NoError(t, os.Remove(r.identity+".previous"))
	kept := filepath.Join(r.identity+".previous", "keep")
	require.NoError(t, os.MkdirAll(filepath.Dir(kept), 0o700))
	require.NoError(t, os.WriteFile(kept, []byte("not the migration's"), 0o600))

	err := r.store.FinishMigration(context.Background())
	require.Error(t, err)
	_, err = os.Stat(kept)
	assert.NoError(t, err, "--finish removed a directory the commit did not write")
}
