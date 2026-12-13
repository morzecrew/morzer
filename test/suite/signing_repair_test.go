package suite

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	signmldsa "github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// A key `init --repair` replaces is kept as retired with `reason: repair`, so
// what it signed still verifies as this installation's predecessor (the
// author's ruling of 2026-12-11; .telltale/logs/repair-retires-key.md).

// A lost minisign key: the repair mints a new one, and the recorded one is
// retired rather than forgotten, so the statement it signed still verifies.
func TestARepairRetiresTheMinisignKeyItReplaces(t *testing.T) {
	h := verifyHarness(t)
	inst := attested(t, h)
	h.setHookEnv()
	realIdentity(t, h)
	old := inst.Signing.PublicKey
	require.NoError(t, os.Remove(h.Paths.SigningKeyFile()))

	after := repaired(t, h)

	assert.Equal(t, keyOnDisk(t, h), after.Signing.PublicKey)
	assert.NotEqual(t, old, after.Signing.PublicKey, "the repair minted no key")
	assert.Equal(t, inst.Signing.PQKey, after.Signing.PQKey, "the repair changed the ML-DSA key")
	require.Len(t, after.Signing.PreviousKeys, 1)
	assert.Equal(t, old, after.Signing.PreviousKeys[0].Key)
	assert.Equal(t, domain.RetiredByRepair, after.Signing.PreviousKeys[0].Reason)
	assert.False(t, after.Signing.PreviousKeys[0].RetiredAt.IsZero())

	report, err := ops.AttestVerify(context.Background(), h.Deps, ops.VerifyOptions{})
	require.NoError(t, err)
	var predecessor int
	for _, s := range report.Statements {
		if s.Signature.Outcome == domain.SignedByPredecessor {
			predecessor++
			assert.Equal(t, old, s.Signature.Key)
			assert.Equal(t, domain.RetiredByRepair, s.Signature.Reason)
		}
	}
	assert.Equal(t, 1, predecessor, "the replaced key's statement does not verify as a predecessor's")
	assert.Equal(t, events.CheckOK, doctorCheck(t, h, "secrets.signing-identity").Status)
}

// An ML-DSA key file that holds another key: the repair records it and retires
// the recorded one. A repair mints no ML-DSA key (RFC 0078 decision 45), so
// this is the only way it replaces one.
func TestARepairRetiresTheMLDSAKeyItReplaces(t *testing.T) {
	h := verifyHarness(t)
	inst := initialized(t, h)
	require.NoError(t, os.Remove(h.Paths.SigningKeyPQFile()))
	_, err := signmldsa.New(h.Paths.SigningKeyPQFile(), domain.SuiteMLDSA65).Mint(context.Background())
	require.NoError(t, err)

	after := repaired(t, h)

	assert.Equal(t, pqKeyOnDisk(t, h), after.Signing.PQKey)
	assert.Equal(t, inst.Signing.PublicKey, after.Signing.PublicKey, "the repair changed the minisign key")
	require.Len(t, after.Signing.PreviousKeys, 1)
	assert.Equal(t, inst.Signing.PQKey, after.Signing.PreviousKeys[0].Key)
	assert.Equal(t, domain.RetiredByRepair, after.Signing.PreviousKeys[0].Reason)
	assert.Equal(t, events.CheckOK, doctorCheck(t, h, "secrets.signing-identity-pq").Status)

	set, err := after.Signing.SetKeys()
	require.NoError(t, err)
	assert.Len(t, set, 2, "a set signed by the replaced key would not verify")
}

// A repair that finds the keys it records retires nothing.
func TestARepairThatChangesNoKeyRetiresNone(t *testing.T) {
	h := verifyHarness(t)
	inst := initialized(t, h)

	after := repaired(t, h)

	assert.Equal(t, inst.Signing, after.Signing)
}

// While a rotation waits for --resume, a repair keeps its record and mints
// nothing, so doctor names the resume before the repair for a lost key.
func TestDoctorNamesTheResumeForAKeyLostMidRotation(t *testing.T) {
	h := verifyHarness(t)
	initialized(t, h)
	interruptedRotation(t, h)
	require.NoError(t, os.Remove(h.Paths.SigningKeyFile()))

	check := doctorCheck(t, h, "secrets.signing-identity")
	assert.Equal(t, events.CheckWarn, check.Status, check.Message)
	assert.Contains(t, check.Remedy, "rotate-signing-key --resume")
}
