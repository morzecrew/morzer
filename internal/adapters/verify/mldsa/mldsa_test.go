package mldsa_test

import (
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mldsaverify "github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
)

// What morzer depends on in crypto/mldsa, pinned (RFC 0078 D15): the standard
// library runs FIPS 204's vectors itself, so these pin a known key from a
// fixed seed, agreement with a second implementation in both directions, and
// the lengths the domain duplicates.

func seed() []byte {
	s := make([]byte, mldsa.PrivateKeySize)
	for i := range s {
		s[i] = byte(i)
	}
	return s
}

func key(t *testing.T, sk *mldsa.PrivateKey) domain.PublicKey {
	t.Helper()
	suite := domain.SuiteMLDSA65
	if sk.PublicKey().Parameters() == mldsa.MLDSA87() {
		suite = domain.SuiteMLDSA87
	}
	k, err := domain.ParsePublicKey(string(suite) + ":" + base64.StdEncoding.EncodeToString(sk.PublicKey().Bytes()))
	require.NoError(t, err)
	return k
}

func sign(t *testing.T, sk *mldsa.PrivateKey, data []byte, purpose domain.SignaturePurpose) domain.SignatureEntry {
	t.Helper()
	sig, err := sk.SignDeterministic(data, &mldsa.Options{Context: purpose.Context()})
	require.NoError(t, err)
	k := key(t, sk)
	return domain.SignatureEntry{Suite: k.Suite, KeyID: k.ID(), Bytes: sig}
}

// The digests are of the public keys circl derives from the same seed.
func TestAFixedSeedGivesAKnownKey(t *testing.T) {
	for params, want := range map[mldsa.Parameters]string{
		mldsa.MLDSA65(): "d666806e11cee19a7c989f7445f90dd419cf4d2d51db8c0fdb4c0f0a542238c9",
		mldsa.MLDSA87(): "91dc389cfaa01470b7f66eee45a4ae9026d154817c754dfe22298b3fa241ffcd",
	} {
		sk, err := mldsa.NewPrivateKey(params, seed())
		require.NoError(t, err)
		sum := sha256.Sum256(sk.PublicKey().Bytes())
		assert.Equal(t, want, hex.EncodeToString(sum[:]), params.String())
	}
}

func TestTheDomainsLengthsAreTheStandardLibrarys(t *testing.T) {
	assert.Equal(t, mldsa.MLDSA65PublicKeySize, domain.MLDSA65PublicKeySize)
	assert.Equal(t, mldsa.MLDSA87PublicKeySize, domain.MLDSA87PublicKeySize)
	assert.Equal(t, mldsa.MLDSA65SignatureSize, domain.MLDSA65SignatureSize)
	assert.Equal(t, mldsa.MLDSA87SignatureSize, domain.MLDSA87SignatureSize)
}

func TestCheckSetReportsPerTrustedKey(t *testing.T) {
	data := []byte("PQSUMS bytes\n")
	sk65, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed())
	require.NoError(t, err)
	sk87, err := mldsa.NewPrivateKey(mldsa.MLDSA87(), seed())
	require.NoError(t, err)
	other, err := mldsa.GenerateKey(mldsa.MLDSA65())
	require.NoError(t, err)
	check := func(entries []domain.SignatureEntry, trusted ...domain.PublicKey) []domain.KeyResult {
		return mldsaverify.NewChecker(nil).CheckSet(data, domain.PurposeRelease, entries, trusted)
	}

	good := sign(t, sk65, data, domain.PurposeRelease)
	assert.Equal(t, []domain.KeyResult{{Key: key(t, sk65), Verified: true}}, check([]domain.SignatureEntry{good}, key(t, sk65)))
	assert.Equal(t, []domain.KeyResult{{Key: key(t, sk87), Verified: true}},
		check([]domain.SignatureEntry{sign(t, sk87, data, domain.PurposeRelease)}, key(t, sk87)))

	t.Run("another purpose's signature", func(t *testing.T) {
		got := check([]domain.SignatureEntry{sign(t, sk65, data, domain.PurposeManager)}, key(t, sk65))
		assert.False(t, got[0].Verified, "a manager signature verified as a release one")
	})
	t.Run("a signature naming the key, by another", func(t *testing.T) {
		forged := sign(t, other, data, domain.PurposeRelease)
		forged.KeyID = key(t, sk65).ID()
		assert.False(t, check([]domain.SignatureEntry{forged}, key(t, sk65))[0].Verified)
	})
	t.Run("a signature by a key that is not trusted is not checked", func(t *testing.T) {
		got := check([]domain.SignatureEntry{sign(t, other, data, domain.PurposeRelease)}, key(t, sk65))
		assert.Equal(t, []domain.KeyResult{{Key: key(t, sk65)}}, got)
	})
	t.Run("a truncated signature", func(t *testing.T) {
		short := good
		short.Bytes = good.Bytes[:len(good.Bytes)-1]
		assert.False(t, check([]domain.SignatureEntry{short}, key(t, sk65))[0].Verified)
	})
	t.Run("over other bytes", func(t *testing.T) {
		got := mldsaverify.CheckSet([]byte("PQSUMS bytes"), domain.PurposeRelease, []domain.SignatureEntry{good},
			[]domain.PublicKey{key(t, sk65)})
		assert.False(t, got[0].Verified)
	})
	t.Run("a minisign key is not reported", func(t *testing.T) {
		mk, err := domain.ParsePublicKey("RWRS3ZHbN8tEYuF9Se2e+JzQMiUCoLbABbJtzSxBThI/U4Bhw+AR+IbQ")
		require.NoError(t, err)
		assert.Empty(t, check([]domain.SignatureEntry{good}, mk))
	})
}

// Go's and circl's ML-DSA-65 agree, in both directions, for the same seed and
// context; and the context separates them as it should.
func TestCirclAndTheStandardLibraryAgree(t *testing.T) {
	data := []byte("SHA256SUMS bytes\n")
	var s [32]byte
	copy(s[:], seed())
	cpk, csk := mldsa65.NewKeyFromSeed(&s)
	cpkBytes, err := cpk.MarshalBinary()
	require.NoError(t, err)

	sk, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed())
	require.NoError(t, err)
	assert.Equal(t, sk.PublicKey().Bytes(), cpkBytes)

	goSig := sign(t, sk, data, domain.PurposeRelease)
	assert.True(t, mldsa65.Verify(cpk, data, []byte("morzer-release"), goSig.Bytes))
	assert.False(t, mldsa65.Verify(cpk, data, []byte("morzer-manager"), goSig.Bytes))

	circlSig := make([]byte, mldsa65.SignatureSize)
	require.NoError(t, mldsa65.SignTo(csk, data, []byte("morzer-release"), false, circlSig))
	got := mldsaverify.CheckSet(data, domain.PurposeRelease,
		[]domain.SignatureEntry{{Suite: domain.SuiteMLDSA65, KeyID: key(t, sk).ID(), Bytes: circlSig}},
		[]domain.PublicKey{key(t, sk)})
	assert.True(t, got[0].Verified, "a circl signature did not verify")
}

func TestCheckKeyJudgesOnlyMLDSAKeys(t *testing.T) {
	sk, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed())
	require.NoError(t, err)
	v := mldsaverify.New()
	require.NoError(t, v.CheckKey(key(t, sk).String()))
	assert.True(t, v.Judges(domain.SuiteMLDSA87))
	assert.False(t, v.Judges(domain.SuiteMinisign))
	assert.False(t, v.Judges(domain.SuiteSLHDSA))
	for _, bad := range []string{
		"RWRS3ZHbN8tEYuF9Se2e+JzQMiUCoLbABbJtzSxBThI/U4Bhw+AR+IbQ",
		"mldsa65:" + base64.StdEncoding.EncodeToString(make([]byte, 1951)),
	} {
		assert.Error(t, v.CheckKey(bad), bad)
	}
}
