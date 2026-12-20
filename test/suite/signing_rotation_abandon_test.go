package suite

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	signmldsa "github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// A rotation whose staged key is lost cannot be resumed. --abandon ends it:
// neither new key moved, so the record names the keys in place again, as it
// did before the rotation, and a fresh rotation can run.
func TestAbandoningARotationWhoseStagedKeyIsGone(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	inst := initialized(t, h)
	interruptedRotation(t, h)
	require.NoError(t, os.Remove(h.Paths.SigningKeyFile()+".next"))
	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{Resume: true})
	require.Error(t, err)

	res, err := ops.AbandonRotation(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Contains(t, res.Summary, "abandoned")
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, inst.Signing, after.Signing, "the record does not name the keys in place")
	assert.Equal(t, keyOnDisk(t, h), after.Signing.PublicKey)
	assert.Equal(t, pqKeyOnDisk(t, h), after.Signing.PQKey)
	assert.NoFileExists(t, h.Paths.SigningKeyPQFile()+".next", "a staged key was left behind")

	stopped, err := h.Deps.State.Operations(ctx, ports.Filter{Type: domain.OpTypeRotateSigningKey})
	require.NoError(t, err)
	require.Len(t, stopped, 2)
	assert.Equal(t, stopped[1].ID, stopped[0].Flags["abandons"])
	assert.Equal(t, stopped[0].ID, stopped[1].Flags["abandoned_by"])

	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{Resume: true})
	require.Error(t, err, "an abandoned rotation was resumed")
	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.NoError(t, err, "a fresh rotation is refused after the stopped one was abandoned")
	rotated, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, keyOnDisk(t, h), rotated.Signing.PublicKey)
	require.Len(t, rotated.Signing.PreviousKeys, 2)
	assert.Equal(t, inst.Signing.PublicKey, rotated.Signing.PreviousKeys[0].Key)
}

// A minisign key that moved into place may have signed, so an abandonment
// keeps it, retired predecessor and all; the ML-DSA key that never moved is
// current again and no longer retired.
func TestAbandoningKeepsAKeyThatMoved(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	inst := initialized(t, h)
	real := h.Deps.SuiteSigner
	h.Deps.SuiteSigner = stuckPQActivation{signmldsa.New(h.Paths.SigningKeyPQFile(), domain.SuiteMLDSA65)}
	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	h.Deps.SuiteSigner = real
	require.NoError(t, os.Remove(h.Paths.SigningKeyPQFile()+".next"))

	_, err = ops.AbandonRotation(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.NotEqual(t, inst.Signing.PublicKey, after.Signing.PublicKey)
	assert.Equal(t, keyOnDisk(t, h), after.Signing.PublicKey, "the minisign key that moved is not current")
	assert.Equal(t, inst.Signing.PQKey, after.Signing.PQKey, "the ML-DSA key in place is not current")
	assert.Equal(t, pqKeyOnDisk(t, h), after.Signing.PQKey)
	require.Len(t, after.Signing.PreviousKeys, 1, "the ML-DSA key that never stopped signing is still retired")
	assert.Equal(t, inst.Signing.PublicKey, after.Signing.PreviousKeys[0].Key)
	assert.Equal(t, domain.RetiredByRotation, after.Signing.PreviousKeys[0].Reason)

	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
}

func TestAbandonRefusesWhenNoRotationWaits(t *testing.T) {
	h := verifyHarness(t)
	initialized(t, h)
	_, err := ops.AbandonRotation(context.Background(), h.Deps, ops.Options{})
	require.Error(t, err)
	assert.Equal(t, domain.CodeUsage, domain.AsError(err).Code)
}

func TestAbandonRefusesResume(t *testing.T) {
	h := verifyHarness(t)
	initialized(t, h)
	interruptedRotation(t, h)
	_, err := ops.AbandonRotation(context.Background(), h.Deps, ops.Options{Resume: true})
	require.Error(t, err)
	assert.Equal(t, domain.CodeUsage, domain.AsError(err).Code)
}

// The refusals that send an operator to --resume name --abandon beside it, for
// the rotation --resume cannot finish.
func TestAStoppedRotationNamesAbandon(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	initialized(t, h)
	interruptedRotation(t, h)
	require.NoError(t, os.Remove(h.Paths.SigningKeyFile()+".next"))

	_, err := ops.RotateSigningKey(ctx, h.Deps, ops.Options{Resume: true})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "rotate-signing-key --abandon")
	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "rotate-signing-key --abandon")
}

// A rotation a killed process left journaled as running would hold back every
// later operation; abandoning it closes it as failed.
func TestAbandoningARotationLeftRunningClosesIt(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	initialized(t, h)
	interruptedRotation(t, h)
	recs, err := h.Deps.State.Operations(ctx, ports.Filter{Type: domain.OpTypeRotateSigningKey})
	require.NoError(t, err)
	running := recs[0]
	running.Status = domain.StatusRunning
	require.NoError(t, h.Deps.State.AppendOperation(ctx, running))

	_, err = ops.AbandonRotation(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	closed, err := h.Deps.State.Operations(ctx, ports.Filter{ID: running.ID})
	require.NoError(t, err)
	assert.Equal(t, domain.StatusFailed, closed[0].Status)
	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.NoError(t, err, "the abandoned rotation still holds back the next operation")
}

// failingDiscard is a minisign signer that cannot remove a staged key.
type failingDiscard struct{ *signer.Signer }

func (failingDiscard) DiscardStagedKey(context.Context) error {
	return domain.SecretsError(nil, "injected: cannot remove the staged signing key")
}

// An abandonment that fails is not a rotation to resume: --resume refuses it,
// and --abandon again finishes it.
func TestAnAbandonmentThatFailsIsFinishedByAbandoningAgain(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	inst := initialized(t, h)
	interruptedRotation(t, h)
	real := h.Deps.Signer
	h.Deps.Signer = failingDiscard{signer.New(h.Paths.SigningKeyFile(), "demo")}
	_, err := ops.AbandonRotation(ctx, h.Deps, ops.Options{})
	require.Error(t, err)
	h.Deps.Signer = real

	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{Resume: true})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "rotate-signing-key --abandon")

	_, err = ops.AbandonRotation(ctx, h.Deps, ops.Options{})
	require.NoError(t, err, "the abandonment that failed cannot be finished")
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, inst.Signing, after.Signing)
	assert.NoFileExists(t, h.Paths.SigningKeyFile()+".next")
}

// A rotation giving a machine its first ML-DSA key that is abandoned leaves the
// record naming none; an ML-DSA key on disk then is one the record does not
// name, and the summary says so rather than that the keys are in place.
func TestAbandoningNamesAnUnrecordedMLDSAKey(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	initialized(t, h)
	require.NoError(t, os.Remove(h.Paths.SigningKeyPQFile()))
	recordNoPQKey(t, h)
	interruptedRotation(t, h)
	_, err := signmldsa.New(h.Paths.SigningKeyPQFile(), domain.SuiteMLDSA65).Mint(ctx)
	require.NoError(t, err)

	res, err := ops.AbandonRotation(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Empty(t, after.Signing.PQKey)
	assert.Contains(t, res.Summary, "init --repair", "an ML-DSA key the record does not name reads as in place")
}

// interruptedDiscard stops an abandonment as it removes the staged keys.
type interruptedDiscard struct {
	*signer.Signer
	cancel context.CancelFunc
}

func (s interruptedDiscard) DiscardStagedKey(ctx context.Context) error {
	s.cancel()
	return ctx.Err()
}

// An abandonment a killed process left journaled as running is closed by the
// next --abandon, which then finishes it, rather than blocking its own retry.
func TestAKilledAbandonmentIsFinishedByAbandoningAgain(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	inst := initialized(t, h)
	interruptedRotation(t, h)
	real := h.Deps.Signer
	stop, cancel := context.WithCancel(ctx)
	defer cancel()
	h.Deps.Signer = interruptedDiscard{Signer: signer.New(h.Paths.SigningKeyFile(), "demo"), cancel: cancel}
	_, err := ops.AbandonRotation(stop, h.Deps, ops.Options{})
	require.Error(t, err)
	h.Deps.Signer = real
	recs, err := h.Deps.State.Operations(ctx, ports.Filter{Type: domain.OpTypeRotateSigningKey})
	require.NoError(t, err)
	killed := recs[0]
	require.NotEmpty(t, killed.Flags["abandons"])
	killed.Status = domain.StatusRunning
	require.NoError(t, h.Deps.State.AppendOperation(ctx, killed))

	_, err = ops.AbandonRotation(ctx, h.Deps, ops.Options{})
	require.NoError(t, err, "a killed abandonment blocks its own retry")
	closed, err := h.Deps.State.Operations(ctx, ports.Filter{ID: killed.ID})
	require.NoError(t, err)
	assert.NotEqual(t, domain.StatusRunning, closed[0].Status)
	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, inst.Signing, after.Signing)
	_, err = ops.RotateSigningKey(ctx, h.Deps, ops.Options{})
	require.NoError(t, err, "the killed abandonment still holds back the next operation")
}

// A rotation an abandonment names, beside that abandonment left running by a
// killed process, is ended by --abandon, which reads the abandonment and the
// rotation it names, and not by --resume, which refuses an abandonment, nor
// by the clear, which would close it with the keys not put in place. Status
// sends both to --abandon (#875).
func TestARotationBesideItsStoppedAbandonmentIsSentToAbandon(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	initialized(t, h)
	interruptedRotation(t, h)
	recs, err := h.Deps.State.Operations(ctx, ports.Filter{Type: domain.OpTypeRotateSigningKey})
	require.NoError(t, err)
	rotation := recs[0]
	rotation.Status = domain.StatusRunning
	require.NoError(t, h.Deps.State.AppendOperation(ctx, rotation))
	require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
		SchemaVersion: domain.OperationSchemaVersion, ID: "op_abandoning", Type: domain.OpTypeRotateSigningKey,
		Status: domain.StatusRunning, StartedAt: domain.NewTime(rotation.StartedAt.Add(time.Minute)),
		Flags: map[string]string{"abandons": rotation.ID},
	}))

	status, err := ops.GetStatus(ctx, h.Deps)
	require.NoError(t, err)
	require.Len(t, status.NeedsAttention, 2)
	for _, held := range status.NeedsAttention {
		assert.Contains(t, held.Remedy, "rotate-signing-key --abandon", "%s", held.ID)
		assert.NotContains(t, held.Remedy, "--resume", "%s", held.ID)
		assert.NotContains(t, held.Remedy, "--clear-intervention", "%s", held.ID)
	}

	res, err := ops.AbandonRotation(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	report, ok := res.Data.(ops.AbandonReport)
	require.True(t, ok)
	assert.Equal(t, rotation.ID, report.Abandoned)
}
