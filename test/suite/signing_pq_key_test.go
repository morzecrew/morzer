package suite

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	signmldsa "github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// RFC 0078 P3: the machine's ML-DSA-65 key, minted by `init` and rotated with
// the minisign key. Nothing signs with it yet; these pin that the record and
// the key file agree at every step that writes either.

// pqKeyOnDisk is the ML-DSA key the machine holds now, typed.
func pqKeyOnDisk(t *testing.T, h *harness) string {
	t.Helper()
	keys, err := h.Deps.SuiteSigner.PublicKeys(context.Background())
	require.NoError(t, err)
	return keys[0].String()
}

// initialized runs `init` on h and returns what it recorded.
func initialized(t *testing.T, h *harness) domain.Installation {
	t.Helper()
	h.setHookEnv()
	realIdentity(t, h)
	_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{Product: "demo", NoRecoveryKey: true})
	require.NoError(t, err)
	inst, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	return inst
}

// repaired runs `init --repair` on h and returns what it recorded.
func repaired(t *testing.T, h *harness) domain.Installation {
	t.Helper()
	_, err := ops.Init(context.Background(), h.Deps, ops.InitOptions{Product: "demo", NoRecoveryKey: true, Repair: true})
	require.NoError(t, err)
	inst, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	return inst
}

// recordNoPQKey makes the record name no ML-DSA key, as on a machine minted
// before 0.26.
func recordNoPQKey(t *testing.T, h *harness) {
	t.Helper()
	inst, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	inst.Signing.PQKey = ""
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
}

func TestInitMintsAndRecordsBothKeys(t *testing.T) {
	h := verifyHarness(t)
	inst := initialized(t, h)

	assert.Equal(t, keyOnDisk(t, h), inst.Signing.PublicKey)
	require.NotEmpty(t, inst.Signing.PQKey, "init minted no ML-DSA key")
	assert.Equal(t, domain.SuiteMLDSA65, domain.KeySuite(inst.Signing.PQKey))
	assert.Equal(t, pqKeyOnDisk(t, h), inst.Signing.PQKey, "state records an ML-DSA key the machine does not hold")
	ok, detail, err := atomicfs.CheckMode(h.Paths.SigningKeyPQFile(), 0o400)
	require.NoError(t, err)
	assert.True(t, ok, detail)

	set, err := inst.Signing.SetKeys()
	require.NoError(t, err)
	require.Len(t, set, 1, "a set is not judged against the machine's ML-DSA key")
	assert.Equal(t, inst.Signing.PQKey, set[0].String())

	assert.Equal(t, events.CheckOK, doctorCheck(t, h, "secrets.signing-identity-pq").Status)
}

// Decision 45: only init and the rotation mint the ML-DSA key. A repair records
// one it finds and mints none, and doctor names the remedy for each case.
func TestARepairRecordsAnMLDSAKeyAndMintsNone(t *testing.T) {
	t.Run("a machine without one is told to rotate", func(t *testing.T) {
		h := verifyHarness(t)
		initialized(t, h)
		require.NoError(t, os.Remove(h.Paths.SigningKeyPQFile()))
		recordNoPQKey(t, h)

		check := doctorCheck(t, h, "secrets.signing-identity-pq")
		assert.Equal(t, events.CheckWarn, check.Status, check.Message)
		assert.Contains(t, check.Remedy, "rotate-signing-key")

		after := repaired(t, h)
		assert.NoFileExists(t, h.Paths.SigningKeyPQFile(), "a repair minted an ML-DSA key outside a rotation")
		assert.Empty(t, after.Signing.PQKey)
	})

	t.Run("a key on disk that state lacks is recorded", func(t *testing.T) {
		h := verifyHarness(t)
		initialized(t, h)
		recordNoPQKey(t, h)

		check := doctorCheck(t, h, "secrets.signing-identity-pq")
		assert.Equal(t, events.CheckWarn, check.Status, check.Message)
		assert.Contains(t, check.Remedy, "init --repair")

		after := repaired(t, h)
		assert.Equal(t, pqKeyOnDisk(t, h), after.Signing.PQKey)
		assert.Equal(t, events.CheckOK, doctorCheck(t, h, "secrets.signing-identity-pq").Status)
	})

	t.Run("a recorded key whose file is gone is kept for the rotation to retire", func(t *testing.T) {
		h := verifyHarness(t)
		inst := initialized(t, h)
		require.NoError(t, os.Remove(h.Paths.SigningKeyPQFile()))

		check := doctorCheck(t, h, "secrets.signing-identity-pq")
		assert.Equal(t, events.CheckWarn, check.Status, check.Message)
		assert.Contains(t, check.Message, "there is none at")
		assert.Contains(t, check.Remedy, "rotate-signing-key")

		after := repaired(t, h)
		assert.NoFileExists(t, h.Paths.SigningKeyPQFile(), "a repair re-minted the ML-DSA key and forgot the recorded one")
		assert.Equal(t, inst.Signing.PQKey, after.Signing.PQKey, "the repair dropped the recorded key")

		_, err := ops.RotateSigningKey(context.Background(), h.Deps, ops.Options{})
		require.NoError(t, err)
		rotated, err := h.Deps.State.LoadInstallation(context.Background())
		require.NoError(t, err)
		assert.Equal(t, pqKeyOnDisk(t, h), rotated.Signing.PQKey)
		require.Len(t, rotated.Signing.PreviousKeys, 2)
		assert.Equal(t, inst.Signing.PQKey, rotated.Signing.PreviousKeys[1].Key, "the lost key was not retired")
	})
}

// Decision 18: one rotation retires both keys and records both new ones.
func TestARotationRetiresBothKeysAndRecordsBoth(t *testing.T) {
	h := verifyHarness(t)
	inst := initialized(t, h)

	result, err := ops.RotateSigningKey(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)

	after, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	assert.Equal(t, keyOnDisk(t, h), after.Signing.PublicKey)
	assert.Equal(t, pqKeyOnDisk(t, h), after.Signing.PQKey, "state records an ML-DSA key the machine does not hold")
	assert.NotEqual(t, inst.Signing.PQKey, after.Signing.PQKey, "the ML-DSA key did not change")

	require.Len(t, after.Signing.PreviousKeys, 2)
	assert.Equal(t, inst.Signing.PublicKey, after.Signing.PreviousKeys[0].Key, "minisign's is not the newest predecessor")
	assert.Equal(t, inst.Signing.PQKey, after.Signing.PreviousKeys[1].Key)
	for _, prev := range after.Signing.PreviousKeys {
		assert.Equal(t, domain.RetiredByRotation, prev.Reason)
		assert.Equal(t, after.Signing.PreviousKeys[0].RetiredAt, prev.RetiredAt, "one rotation retired its keys at two times")
	}

	assert.NoFileExists(t, h.Paths.SigningKeyPQFile()+".next", "the staged ML-DSA key was left behind")
	ok, detail, err := atomicfs.CheckMode(h.Paths.SigningKeyPQFile(), 0o400)
	require.NoError(t, err)
	assert.True(t, ok, detail)

	report, ok := result.Data.(ops.RotationReport)
	require.True(t, ok)
	assert.Equal(t, inst.Signing.PQKey, report.RetiredPQ)
	assert.Equal(t, after.Signing.PQKey, report.CurrentPQ)
	assert.Equal(t, events.CheckOK, doctorCheck(t, h, "secrets.signing-identity-pq").Status)
}

// Decision 45: a machine minted before 0.26 gets its ML-DSA key from the
// rotation doctor names, which retires only the minisign key.
func TestARotationGivesAMachineWithoutAnMLDSAKeyItsFirst(t *testing.T) {
	h := verifyHarness(t)
	inst := signingInstallation(t, h)
	assert.Equal(t, events.CheckWarn, doctorCheck(t, h, "secrets.signing-identity-pq").Status)

	_, err := ops.RotateSigningKey(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)

	after, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	assert.Equal(t, pqKeyOnDisk(t, h), after.Signing.PQKey)
	require.Len(t, after.Signing.PreviousKeys, 1, "a key the machine never had was retired")
	assert.Equal(t, inst.Signing.PublicKey, after.Signing.PreviousKeys[0].Key)
	assert.Equal(t, events.CheckOK, doctorCheck(t, h, "secrets.signing-identity-pq").Status)
}

// stuckPQActivation is an ML-DSA signer whose new key cannot be moved into
// place.
type stuckPQActivation struct{ *signmldsa.Signer }

func (stuckPQActivation) ActivateStagedKey(context.Context) error {
	return domain.SecretsError(nil, "injected: cannot move the new ML-DSA key into place")
}

// The ML-DSA key moves after the minisign key, whose predecessor is gone by
// then: a failure there must not put the old record back over the new minisign
// key. The run stops with both new keys recorded, doctor names the resume, and
// the resume finishes the move without rotating again.
func TestAnMLDSAMoveThatFailsIsFinishedByResume(t *testing.T) {
	h := verifyHarness(t)
	inst := initialized(t, h)
	real := h.Deps.SuiteSigner
	h.Deps.SuiteSigner = stuckPQActivation{signmldsa.New(h.Paths.SigningKeyPQFile(), domain.SuiteMLDSA65)}

	_, err := ops.RotateSigningKey(context.Background(), h.Deps, ops.Options{})
	require.Error(t, err)
	h.Deps.SuiteSigner = real

	stopped, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	assert.Equal(t, keyOnDisk(t, h), stopped.Signing.PublicKey, "the record no longer names the minisign key in place")
	assert.Equal(t, inst.Signing.PQKey, pqKeyOnDisk(t, h))
	assert.FileExists(t, h.Paths.SigningKeyPQFile()+".next", "the staged ML-DSA key was discarded")
	check := doctorCheck(t, h, "secrets.signing-identity-pq")
	assert.Equal(t, events.CheckWarn, check.Status)
	assert.Contains(t, check.Message, "is not the key installation state records")
	assert.Contains(t, check.Remedy, "--resume")

	_, err = ops.RotateSigningKey(context.Background(), h.Deps, ops.Options{Resume: true})
	require.NoError(t, err)

	after, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	assert.Equal(t, stopped.Signing, after.Signing, "the resume rotated again")
	assert.Equal(t, after.Signing.PQKey, pqKeyOnDisk(t, h))
	assert.Len(t, after.Signing.PreviousKeys, 2)
	assert.NoFileExists(t, h.Paths.SigningKeyPQFile()+".next")
}

// The minisign move failing leaves both old keys, and no staged key of either.
func TestARotationThatCannotMoveTheMinisignKeyLeavesBothOldKeys(t *testing.T) {
	h := verifyHarness(t)
	inst := initialized(t, h)
	h.Deps.Signer = stuckActivation{signer.New(h.Paths.SigningKeyFile(), "demo")}

	_, err := ops.RotateSigningKey(context.Background(), h.Deps, ops.Options{})
	require.Error(t, err)

	after, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	assert.Equal(t, inst.Signing, after.Signing)
	assert.Equal(t, inst.Signing.PQKey, pqKeyOnDisk(t, h))
	assert.NoFileExists(t, h.Paths.SigningKeyPQFile()+".next", "the staged ML-DSA key was left behind")
}

// An ML-DSA key on disk that is not the recorded one leaves no clear key to
// retire, as for the minisign key.
func TestARotationIsRefusedWhenTheMLDSAKeysDisagree(t *testing.T) {
	h := verifyHarness(t)
	inst := initialized(t, h)
	other, err := signmldsa.New(filepath.Join(t.TempDir(), "other.key"), domain.SuiteMLDSA65).Mint(context.Background())
	require.NoError(t, err)
	inst.Signing.PQKey = other.String()
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))

	check := doctorCheck(t, h, "secrets.signing-identity-pq")
	assert.Equal(t, events.CheckWarn, check.Status)
	assert.Contains(t, check.Message, "is not the key installation state records")

	_, err = ops.RotateSigningKey(context.Background(), h.Deps, ops.Options{})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "init --repair")
	assert.NoFileExists(t, h.Paths.SigningKeyPQFile()+".next", "a refused rotation staged a key")
}

// An ML-DSA key on disk that state never recorded is the one the machine holds,
// and the rotation retires it as the minisign rotation retires an unrecorded
// minisign key, so nothing it signed reads as an unknown signer.
func TestARotationRetiresAnMLDSAKeyStateNeverRecorded(t *testing.T) {
	h := verifyHarness(t)
	initialized(t, h)
	unrecorded := pqKeyOnDisk(t, h)
	recordNoPQKey(t, h)

	_, err := ops.RotateSigningKey(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)

	after, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	require.Len(t, after.Signing.PreviousKeys, 2)
	assert.Equal(t, unrecorded, after.Signing.PreviousKeys[1].Key, "the key the machine held was not retired")
	assert.Equal(t, pqKeyOnDisk(t, h), after.Signing.PQKey)
}

// A repair while a rotation waits for --resume would record the key on disk
// over the one the rotation recorded, and the resume would then move the other
// into place. It keeps the rotation's record for the resume to finish.
func TestARepairKeepsTheKeysOfAnUnfinishedRotation(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	initialized(t, h)
	real := h.Deps.SuiteSigner
	h.Deps.SuiteSigner = stuckPQActivation{signmldsa.New(h.Paths.SigningKeyPQFile(), domain.SuiteMLDSA65)}
	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	h.Deps.SuiteSigner = real
	stopped, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)

	repaired := repaired(t, h)
	assert.Equal(t, stopped.Signing, repaired.Signing, "a repair recorded the key on disk over the rotation's")

	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{Resume: true})
	require.NoError(t, err)
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, keyOnDisk(t, h), after.Signing.PublicKey)
	assert.Equal(t, pqKeyOnDisk(t, h), after.Signing.PQKey)
}

// A machine's first ML-DSA key that did not move into place is named to its
// operator as the resume, which is what finishes it: a fresh rotation is
// refused over the unfinished one.
func TestAFirstMLDSAKeyThatDidNotMoveIsFinishedByResume(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	signingInstallation(t, h)
	real := h.Deps.SuiteSigner
	h.Deps.SuiteSigner = stuckPQActivation{signmldsa.New(h.Paths.SigningKeyPQFile(), domain.SuiteMLDSA65)}
	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	h.Deps.SuiteSigner = real

	check := doctorCheck(t, h, "secrets.signing-identity-pq")
	assert.Contains(t, check.Message, "there is none at")
	assert.Contains(t, check.Remedy, "rotate-signing-key --resume")

	// Run over, it would take the staged key for a new one and record it
	// as both current and retired.
	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err, "a fresh rotation ran over one waiting for --resume")
	assert.Contains(t, domain.AsError(err).Hint, "rotate-signing-key --resume")

	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{Resume: true})
	require.NoError(t, err)
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, pqKeyOnDisk(t, h), after.Signing.PQKey)
}

// stuckPQStage is an ML-DSA signer that cannot read back its staged key.
type stuckPQStage struct{ *signmldsa.Signer }

func (stuckPQStage) StageKey(context.Context) (domain.PublicKey, error) {
	return domain.PublicKey{}, domain.SecretsError(nil, "injected: cannot read the staged ML-DSA key")
}

// A resume whose keys the interrupted run staged and recorded moves them, and
// stages nothing again: a failure staging would discard keys the record names.
func TestAResumeDoesNotStageAgainWhatTheRecordNames(t *testing.T) {
	h := verifyHarness(t)
	initialized(t, h)
	real := signer.New(h.Paths.SigningKeyFile(), "demo")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.Deps.Signer = interruptedActivation{Signer: real, cancel: cancel}
	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	stopped, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)

	h.Deps.Signer = real
	h.Deps.SuiteSigner = stuckPQStage{signmldsa.New(h.Paths.SigningKeyPQFile(), domain.SuiteMLDSA65)}
	_, err = ops.RotateSigningKey(context.Background(), h.Deps, ops.Options{Resume: true})
	require.NoError(t, err)

	after, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	assert.Equal(t, stopped.Signing, after.Signing)
	assert.Equal(t, keyOnDisk(t, h), after.Signing.PublicKey)
	assert.Equal(t, pqKeyOnDisk(t, h), after.Signing.PQKey)
}

// unreadableKey is a minisign signer whose current key cannot be read.
type unreadableKey struct{ *signer.Signer }

func (unreadableKey) PublicKey(context.Context) (ports.PublicSigningKey, error) {
	return ports.PublicSigningKey{}, domain.SecretsError(nil, "injected: cannot read the signing key")
}

// A failure while staging changed nothing in state, so the run stays
// resumable and keeps what it staged: a resume whose check cannot read the
// current key must not discard keys the record names.
func TestAResumeThatCannotStageKeepsTheStagedKeys(t *testing.T) {
	h := verifyHarness(t)
	initialized(t, h)
	real := signer.New(h.Paths.SigningKeyFile(), "demo")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.Deps.Signer = interruptedActivation{Signer: real, cancel: cancel}
	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err)

	h.Deps.Signer = unreadableKey{real}
	_, err = ops.RotateSigningKey(context.Background(), h.Deps, ops.Options{Resume: true})
	require.Error(t, err)
	assert.FileExists(t, h.Paths.SigningKeyFile()+".next", "the staged minisign key was discarded")
	assert.FileExists(t, h.Paths.SigningKeyPQFile()+".next", "the staged ML-DSA key was discarded")

	h.Deps.Signer = real
	_, err = ops.RotateSigningKey(context.Background(), h.Deps, ops.Options{Resume: true})
	require.NoError(t, err, "the rotation can no longer be resumed")
	after, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	assert.Equal(t, keyOnDisk(t, h), after.Signing.PublicKey)
	assert.Equal(t, pqKeyOnDisk(t, h), after.Signing.PQKey)
}

// Whether a rotation waits for --resume is read from the journal, and a
// journal that cannot be read is not one that holds none: neither a repair nor
// a fresh rotation goes on as though nothing waited.
func TestAnUnreadableJournalIsNotAnEmptyOne(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	initialized(t, h)
	real := h.Deps.SuiteSigner
	h.Deps.SuiteSigner = stuckPQStage{signmldsa.New(h.Paths.SigningKeyPQFile(), domain.SuiteMLDSA65)}
	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	h.Deps.SuiteSigner = real
	stopped, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)

	store := h.Deps.State
	h.Deps.State = unreadableJournal{store}
	_, err = ops.Init(ctx, h.Deps, ops.InitOptions{Product: "demo", NoRecoveryKey: true, Repair: true})
	assert.Error(t, err, "a repair went on without knowing whether a rotation waits")
	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	assert.Error(t, err, "a rotation ran without knowing whether one waits")

	after, err := store.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, stopped.Signing, after.Signing)
}

// A rotation 0.25 stopped journaled no ML-DSA step, and the engine resumes
// only the step list it journaled. This build finishes it as 0.25 planned it,
// and the next rotation gives the machine its first ML-DSA key.
func TestARotationAnOlderManagerStoppedIsFinishedByResume(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	inst := signingInstallation(t, h)
	real := signer.New(h.Paths.SigningKeyFile(), "demo")
	suite := h.Deps.SuiteSigner

	stop, cancel := context.WithCancel(ctx)
	defer cancel()
	h.Deps.Signer, h.Deps.SuiteSigner = interruptedActivation{Signer: real, cancel: cancel}, nil
	_, err := ops.RotateSigningKey(stop, h.Deps, ops.Options{})
	require.Error(t, err)

	h.Deps.Signer, h.Deps.SuiteSigner = real, suite
	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{Resume: true})
	require.NoError(t, err, "the stopped rotation can no longer be finished")
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, keyOnDisk(t, h), after.Signing.PublicKey)
	assert.Empty(t, after.Signing.PQKey)
	require.Len(t, after.Signing.PreviousKeys, 1)
	assert.Equal(t, inst.Signing.PublicKey, after.Signing.PreviousKeys[0].Key)

	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	after, err = h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, pqKeyOnDisk(t, h), after.Signing.PQKey)
}

// A resume whose keys the record already names has no record of its own to
// put back, so a failure moving the minisign key stops it for --resume again
// rather than ending it compensated, which nothing can resume.
func TestAResumeThatCannotMoveTheKeyCanBeResumedAgain(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	initialized(t, h)
	real := signer.New(h.Paths.SigningKeyFile(), "demo")

	stop, cancel := context.WithCancel(ctx)
	defer cancel()
	h.Deps.Signer = interruptedActivation{Signer: real, cancel: cancel}
	_, err := ops.RotateSigningKey(stop, h.Deps, ops.Options{})
	require.Error(t, err)

	h.Deps.Signer = stuckActivation{real}
	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{Resume: true})
	require.Error(t, err)

	h.Deps.Signer = real
	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{Resume: true})
	require.NoError(t, err, "the rotation can no longer be resumed")
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, keyOnDisk(t, h), after.Signing.PublicKey)
	assert.Equal(t, pqKeyOnDisk(t, h), after.Signing.PQKey)
}

// interruptedRotation stops a rotation as its minisign key is moved, with both
// new keys staged and recorded, and returns the record it left.
func interruptedRotation(t *testing.T, h *harness) domain.Installation {
	t.Helper()
	real := signer.New(h.Paths.SigningKeyFile(), "demo")
	stop, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.Deps.Signer = interruptedActivation{Signer: real, cancel: cancel}
	_, err := ops.RotateSigningKey(stop, h.Deps, ops.Options{})
	require.Error(t, err)
	h.Deps.Signer = real
	stopped, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	return stopped
}

// A repair while a rotation waits for --resume mints no key in place of one
// whose file is gone: the record names the rotation's keys, and a key minted
// here would be neither. The resume then moves the recorded key into place.
func TestARepairMintsNoKeyWhileARotationWaits(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	initialized(t, h)
	stopped := interruptedRotation(t, h)
	require.NoError(t, os.Remove(h.Paths.SigningKeyFile()))

	repaired := repaired(t, h)
	assert.Equal(t, stopped.Signing, repaired.Signing)
	assert.NoFileExists(t, h.Paths.SigningKeyFile(), "a repair minted a key while a rotation waits")

	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{Resume: true})
	require.NoError(t, err)
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, stopped.Signing, after.Signing)
	assert.Equal(t, keyOnDisk(t, h), after.Signing.PublicKey)
	assert.Equal(t, pqKeyOnDisk(t, h), after.Signing.PQKey)
}

// Whether a rotation waits is asked before a repair writes a key: a journal
// that cannot be read stops it with nothing minted.
func TestARepairThatCannotReadTheJournalMintsNoKey(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	initialized(t, h)
	interruptedRotation(t, h)
	require.NoError(t, os.Remove(h.Paths.SigningKeyFile()))

	h.Deps.State = unreadableJournal{h.Deps.State}
	_, err := ops.Init(ctx, h.Deps, ops.InitOptions{Product: "demo", NoRecoveryKey: true, Repair: true})
	require.Error(t, err)
	assert.NoFileExists(t, h.Paths.SigningKeyFile(), "a repair minted a key before reading the journal")
}

// A resume whose staged minisign key is gone has not moved the recorded key
// into place, and must not say it has, nor move the ML-DSA key after it.
func TestAResumeWhoseStagedKeyIsGoneDoesNotFinish(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	inst := initialized(t, h)
	interruptedRotation(t, h)
	require.NoError(t, os.Remove(h.Paths.SigningKeyFile()+".next"))

	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{Resume: true})
	require.Error(t, err, "a resume reported a key in place that is not")
	assert.Equal(t, inst.Signing.PublicKey, keyOnDisk(t, h))
	assert.Equal(t, inst.Signing.PQKey, pqKeyOnDisk(t, h), "the ML-DSA key moved after a minisign move that did not happen")
}

// Likewise for the ML-DSA key: a resume that finds its staged key gone and the
// old one in place stops, and stays waiting for --resume.
func TestAResumeWhoseStagedMLDSAKeyIsGoneDoesNotFinish(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	inst := initialized(t, h)
	real := h.Deps.SuiteSigner
	h.Deps.SuiteSigner = stuckPQActivation{signmldsa.New(h.Paths.SigningKeyPQFile(), domain.SuiteMLDSA65)}
	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	h.Deps.SuiteSigner = real
	require.NoError(t, os.Remove(h.Paths.SigningKeyPQFile()+".next"))

	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{Resume: true})
	require.Error(t, err, "a resume reported an ML-DSA key in place that is not")
	assert.Equal(t, inst.Signing.PQKey, pqKeyOnDisk(t, h))

	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "rotate-signing-key --resume", "the rotation no longer waits for --resume")
}

// After the ML-DSA move fails, the keys on disk disagree with the record by
// design: a fresh rotation names the resume that finishes it, not a repair,
// which keeps the record as it is.
func TestAFreshRotationAfterAFailedMLDSAMoveNamesTheResume(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	initialized(t, h)
	real := h.Deps.SuiteSigner
	h.Deps.SuiteSigner = stuckPQActivation{signmldsa.New(h.Paths.SigningKeyPQFile(), domain.SuiteMLDSA65)}
	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	h.Deps.SuiteSigner = real

	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "rotate-signing-key --resume")
}

// A build that rotates the minisign key alone leaves the ML-DSA key it did not
// move where it is, recorded and not retired.
func TestAMinisignOnlyRotationKeepsTheMLDSAKey(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	inst := initialized(t, h)
	h.Deps.SuiteSigner = nil

	res, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, inst.Signing.PQKey, after.Signing.PQKey, "the ML-DSA key nothing moved is no longer recorded")
	require.Len(t, after.Signing.PreviousKeys, 1, "the ML-DSA key nothing moved was retired")
	assert.Equal(t, inst.Signing.PublicKey, after.Signing.PreviousKeys[0].Key)
	report, ok := res.Data.(ops.RotationReport)
	require.True(t, ok)
	assert.Empty(t, report.RetiredPQ, "the report names an ML-DSA key nothing retired")
}

// failingRestore is a state store whose second installation write fails: the
// rotation records its keys, and putting the old record back is refused.
type failingRestore struct {
	ports.StateStore
	saves *int
}

func (s failingRestore) SaveInstallation(ctx context.Context, inst domain.Installation) error {
	if *s.saves++; *s.saves == 2 {
		return domain.InstallationError(nil, "injected: cannot write installation state")
	}
	return s.StateStore.SaveInstallation(ctx, inst)
}

// A rotation whose old record cannot be put back keeps the keys staged that
// the record still names, rather than leave it naming keys nobody holds.
func TestARotationThatCannotPutTheRecordBackKeepsItsKeys(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	initialized(t, h)
	h.Deps.Signer = stuckActivation{signer.New(h.Paths.SigningKeyFile(), "demo")}
	h.Deps.State = failingRestore{StateStore: h.Deps.State, saves: new(int)}

	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	require.NotEqual(t, keyOnDisk(t, h), after.Signing.PublicKey, "the record was put back")
	assert.FileExists(t, h.Paths.SigningKeyFile()+".next", "a staged key the record names was discarded")
	assert.FileExists(t, h.Paths.SigningKeyPQFile()+".next", "a staged key the record names was discarded")
}

// unwritableJournal is a state store whose journal takes no record.
type unwritableJournal struct{ ports.StateStore }

func (unwritableJournal) AppendOperation(context.Context, domain.OperationRecord) error {
	return domain.InstallationError(nil, "injected: cannot write the journal")
}

// A rotation the journal does not hold could not be resumed if a move failed,
// so it changes no key.
func TestARotationTheJournalCannotHoldChangesNothing(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	inst := initialized(t, h)
	h.Deps.State = unwritableJournal{h.Deps.State}
	h.Deps.Engine = engine.New(h.Deps.State, h.Deps.Bus)

	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, inst.Signing, after.Signing)
	assert.Equal(t, inst.Signing.PublicKey, keyOnDisk(t, h))
	assert.Equal(t, inst.Signing.PQKey, pqKeyOnDisk(t, h))
	assert.NoFileExists(t, h.Paths.SigningKeyFile()+".next")
	assert.NoFileExists(t, h.Paths.SigningKeyPQFile()+".next")
}

// unsyncedJournal is a state store whose journal takes each record and then
// fails to flush it, as a write that may not survive a power cut.
type unsyncedJournal struct{ ports.StateStore }

func (s unsyncedJournal) AppendOperation(ctx context.Context, rec domain.OperationRecord) error {
	if err := s.StateStore.AppendOperation(ctx, rec); err != nil {
		return err
	}
	return domain.InstallationError(nil, "injected: cannot flush the journal")
}

// A record the journal took but could not flush is not one --resume can count
// on, so the rotation changes no key either.
func TestARotationTheJournalCannotFlushChangesNothing(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	inst := initialized(t, h)
	h.Deps.State = unsyncedJournal{h.Deps.State}
	h.Deps.Engine = engine.New(h.Deps.State, h.Deps.Bus)

	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, inst.Signing, after.Signing)
	assert.Equal(t, inst.Signing.PublicKey, keyOnDisk(t, h))
	assert.NoFileExists(t, h.Paths.SigningKeyFile()+".next")
}
