package suite

import (
	"context"
	"crypto/mldsa"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	mldsaverify "github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// An authority's post-quantum key (RFC 0078 D1): a machine pins it beside the
// minisign one in sync.authority, and from then on a document must carry a
// signature by it, over the ciphertext, in the `.sigs` beside it. The set is
// judged before anything is decrypted, and a document without it is refused
// with no fallback to its minisign signature alone (RFC 0076 decision 3).

const desiredStateContext = "morzer-desired-state"

// pqAuthorityRig is a sync rig whose machine pins the authority's ML-DSA-65
// key beside its minisign key, and checks with the production checker.
type pqAuthorityRig struct {
	*syncRig
	sk *mldsa.PrivateKey
	pk string
}

func newPQAuthorityRig(t *testing.T) *pqAuthorityRig {
	t.Helper()
	r := newSyncRig(t)
	r.h.Deps.Checker = mldsaverify.NewChecker(signer.NewChecker())
	sk, pk := pqKeypair(t, 7)
	r.inst = installation(t, r.h)
	r.inst.Sync.Authority = domain.AuthorityKeys{r.key, pk}
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), r.inst))
	return &pqAuthorityRig{syncRig: r, sk: sk, pk: pk}
}

// publishWithSet writes serial as publish does, and beside it the set sets
// makes from its ciphertext; a nil set writes none.
func (r *pqAuthorityRig) publishWithSet(t *testing.T, serial int64, body string, set func([]byte) []byte) {
	t.Helper()
	sealed := r.seal(t, r.envelope(serial)+body, r.recipient)
	r.put(t, serial, sealed, r.authority, domain.DesiredStateComment(r.inst.Product, r.inst.ID, serial))
	if set != nil {
		docKey, _ := domain.DesiredStateKeys(r.inst.Product, r.inst.ID, serial)
		r.write(t, docKey+ports.SignaturesExt, set(sealed))
	}
}

// signedBy is a set with one signature by sk over the ciphertext, for context.
func signedBy(t *testing.T, sk *mldsa.PrivateKey, context string) func([]byte) []byte {
	return func(sealed []byte) []byte {
		return sigsFile(string(domain.PurposeDesiredState), pqEntry(t, sk, sealed, context))
	}
}

func TestADualSignedDocumentSyncs(t *testing.T) {
	r := newPQAuthorityRig(t)
	r.publishWithSet(t, 100, "parameters:\n  log_level: debug\n", signedBy(t, r.sk, desiredStateContext))

	report := r.syncOK(t)
	assert.Equal(t, domain.SyncOK, report.Result)
	assert.Equal(t, "debug", installation(t, r.h).Parameters["log_level"])
	state := r.state(t)
	require.NotNil(t, state.Applied)
	assert.Equal(t, domain.MinisignKeyID(r.key), state.Applied.AuthorityKeyID,
		"the watermark is kept under the minisign key")
}

// Each way a set can fail its pinned key refuses the document as a bad
// signature, with nothing recorded against the serial: the document is
// sealed to a key this machine does not hold, so a set judged after
// decryption would report it undecryptable instead.
func TestAPinnedPostQuantumKeyRefusesADocumentWithoutItsSignature(t *testing.T) {
	other, _ := pqKeypair(t, 8)
	for name, set := range map[string]func(t *testing.T, r *pqAuthorityRig) func([]byte) []byte{
		// LOCKED 0078-2: both keys pinned, one suite signed.
		"a minisign signature alone": func(*testing.T, *pqAuthorityRig) func([]byte) []byte { return nil },
		"a malformed set": func(*testing.T, *pqAuthorityRig) func([]byte) []byte {
			return func([]byte) []byte { return []byte("{not json") }
		},
		"a set signed by another key": func(t *testing.T, _ *pqAuthorityRig) func([]byte) []byte {
			return signedBy(t, other, desiredStateContext)
		},
		"a signature for another purpose": func(t *testing.T, r *pqAuthorityRig) func([]byte) []byte {
			return signedBy(t, r.sk, "morzer-facts")
		},
		"a signature over other bytes": func(t *testing.T, r *pqAuthorityRig) func([]byte) []byte {
			sign := signedBy(t, r.sk, desiredStateContext)
			return func([]byte) []byte { return sign([]byte("other bytes")) }
		},
		"an empty set": func(*testing.T, *pqAuthorityRig) func([]byte) []byte {
			return func([]byte) []byte { return sigsFile(string(domain.PurposeDesiredState)) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newPQAuthorityRig(t)
			stranger, err := sopsage.GenerateIdentity(filepath.Join(t.TempDir(), "identity"))
			require.NoError(t, err)
			sealed := r.seal(t, r.envelope(100)+"parameters:\n  log_level: debug\n", stranger)
			r.put(t, 100, sealed, r.authority, domain.DesiredStateComment(r.inst.Product, r.inst.ID, 100))
			if build := set(t, r); build != nil {
				docKey, _ := domain.DesiredStateKeys(r.inst.Product, r.inst.ID, 100)
				r.write(t, docKey+ports.SignaturesExt, build(sealed))
			}

			report := r.syncOK(t)
			assert.Equal(t, domain.SyncBadSignature, report.Result)
			state := r.state(t)
			assert.Nil(t, state.Refused, "an unauthenticated serial was recorded as refused")
			assert.Nil(t, state.Applied)
		})
	}
}

// A machine that pins no post-quantum key judges a set beside a document as
// every set is judged (RFC 0078 decision 24): signatures by a key it does not
// pin change nothing, and a malformed set is refused. No set at all is a
// document as every authority before 0.25 publishes it.
func TestASetBesideADocumentIsJudgedWithoutAPinnedKey(t *testing.T) {
	sk, _ := pqKeypair(t, 7)
	for name, tc := range map[string]struct {
		set  func([]byte) []byte
		want domain.SyncOutcome
	}{
		"no set":                    {nil, domain.SyncOK},
		"a set by a key not pinned": {signedBy(t, sk, desiredStateContext), domain.SyncOK},
		"a malformed set":           {func([]byte) []byte { return []byte("{not json") }, domain.SyncBadSignature},
	} {
		t.Run(name, func(t *testing.T) {
			r := &pqAuthorityRig{syncRig: newSyncRig(t)}
			r.h.Deps.Checker = mldsaverify.NewChecker(signer.NewChecker())
			r.publishWithSet(t, 100, "parameters:\n  log_level: debug\n", tc.set)
			assert.Equal(t, tc.want, r.syncOK(t).Result)
		})
	}
}

// Pinning the authority's post-quantum key beside the minisign one is the same
// authority: its watermark stands, so a replayed serial stays refused.
func TestPinningThePostQuantumKeyKeepsTheWatermark(t *testing.T) {
	r := newSyncRig(t)
	r.publish(t, 100, "parameters:\n  log_level: debug\n")
	require.Equal(t, domain.SyncOK, r.syncOK(t).Result)

	_, pk := pqKeypair(t, 7)
	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.authority": r.key + ", " + pk}))
	state := r.state(t)
	assert.Equal(t, domain.AuthorityKeys{r.key, pk}, state.Authority)
	require.NotNil(t, state.Applied, "adding the post-quantum key forgot the applied document")
	assert.Equal(t, int64(100), state.Applied.Serial)

	other := signer.New(filepath.Join(t.TempDir(), "other.key"), "other")
	pub, err := other.EnsureKey(context.Background())
	require.NoError(t, err)
	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.authority": pub.Line + "," + pk}))
	assert.Nil(t, r.state(t).Applied, "a new minisign key is a new authority, with a watermark of its own")
}

// sync.authority holds one key per suite, a minisign key among them.
func TestSyncAuthorityRefusesAShapeNoMachineCanFollow(t *testing.T) {
	r := newSyncRig(t)
	_, pk := pqKeypair(t, 7)
	_, pk2 := pqKeypair(t, 8)
	for name, value := range map[string]string{
		"a post-quantum key alone": pk,
		"two keys of one suite":    r.key + "," + pk + "," + pk2,
		"two minisign keys":        r.key + "," + r.key,
	} {
		t.Run(name, func(t *testing.T) {
			require.Error(t, setSettings(t, r.h, map[string]string{"sync.authority": value}))
			assert.Equal(t, domain.AuthorityKeys{r.key}, r.state(t).Authority)
		})
	}
}
