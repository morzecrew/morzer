package mldsa_test

import (
	"context"
	"crypto/mldsa"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mldsasign "github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	mldsaverify "github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
)

// A set signed for a purpose is written as a signature file, read back by
// P1's parser, and verified by P1's checker against the signer's own public
// key, for both suites: ML-DSA-87 for the manager's root, ML-DSA-65 for
// everything else (RFC 0078 decision 6). The same set fails over other bytes
// and as another purpose, whose context differs.
func TestASignedSetVerifiesWithTheCheckerReleasesShipped(t *testing.T) {
	ctx := context.Background()
	data := []byte("e3b0c442  morzer_linux_amd64.tar.gz\n")
	for suite, purpose := range map[domain.SignatureSuite]domain.SignaturePurpose{
		domain.SuiteMLDSA87: domain.PurposeManager,
		domain.SuiteMLDSA65: domain.PurposeRelease,
	} {
		t.Run(string(suite), func(t *testing.T) {
			signer := mldsasign.New(filepath.Join(t.TempDir(), "key"), suite)
			minted, err := signer.Mint(ctx)
			require.NoError(t, err)
			keys, err := signer.PublicKeys(ctx)
			require.NoError(t, err)
			require.Equal(t, []domain.PublicKey{minted}, keys)

			set, err := signer.SignSet(ctx, data, purpose)
			require.NoError(t, err)
			raw, err := domain.FormatSignatureFile("SHA256SUMS.sigs", purpose, set)
			require.NoError(t, err)
			read, err := domain.ParseSignatureFile("SHA256SUMS.sigs", raw, purpose)
			require.NoError(t, err)
			require.Len(t, read, 1)
			assert.Equal(t, suite, read[0].Suite)
			assert.Equal(t, minted.ID(), read[0].KeyID)

			results := mldsaverify.CheckSet(data, purpose, read, keys)
			assert.Equal(t, []domain.KeyResult{{Key: minted, Verified: true}}, results)
			coverage, err := domain.JudgeSignatureSet("SHA256SUMS.sigs", purpose, read, keys, results, true)
			require.NoError(t, err)
			assert.Equal(t, []domain.SuiteCoverage{{Suite: suite, Result: domain.CoverageVerified, KeyID: minted.ID()}}, coverage)

			other := []byte("e3b0c442  morzer_linux_arm64.tar.gz\n")
			assert.False(t, mldsaverify.CheckSet(other, purpose, read, keys)[0].Verified, "other bytes")
			assert.False(t, mldsaverify.CheckSet(data, domain.PurposeFleet, read, keys)[0].Verified, "another purpose")
		})
	}
}

// The key file is one line, `<suite>-seed:<base64>`, 0400, whose seed makes
// the key Mint returned; a seed is never read as a public key.
func TestMintWritesOneSeedLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signing", "identity.mldsa65.key")
	key, err := mldsasign.New(path, domain.SuiteMLDSA65).Mint(context.Background())
	require.NoError(t, err)

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o400), info.Mode().Perm())
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	line, ok := strings.CutSuffix(string(raw), "\n")
	require.True(t, ok, "one line, ended")
	encoded, ok := strings.CutPrefix(line, "mldsa65-seed:")
	require.True(t, ok)
	seed, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	sk, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed)
	require.NoError(t, err)
	assert.Equal(t, sk.PublicKey().Bytes(), key.Bytes)

	_, err = domain.ParsePublicKey(line)
	assert.Error(t, err, "a seed is never read as a public key")
}

// A key is never replaced: Mint refuses a path that holds a file and leaves
// it as it was, since a replaced key breaks every signature it made.
func TestMintRefusesAPathThatHoldsAKey(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "key")
	signer := mldsasign.New(path, domain.SuiteMLDSA65)
	first, err := signer.Mint(ctx)
	require.NoError(t, err)
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	_, err = signer.Mint(ctx)
	require.ErrorIs(t, err, fs.ErrExist)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	keys, err := signer.PublicKeys(ctx)
	require.NoError(t, err)
	assert.Equal(t, []domain.PublicKey{first}, keys)
}

// The seed tools/rootkey writes for the manager's root (decision 40) is read
// as the key its seed makes.
func TestTheRootsSeedFileIsRead(t *testing.T) {
	seed := make([]byte, mldsa.PrivateKeySize)
	for i := range seed {
		seed[i] = byte(i)
	}
	path := filepath.Join(t.TempDir(), "root.seed")
	require.NoError(t, os.WriteFile(path, []byte("mldsa87-seed:"+base64.StdEncoding.EncodeToString(seed)+"\n"), 0o400))
	sk, err := mldsa.NewPrivateKey(mldsa.MLDSA87(), seed)
	require.NoError(t, err)

	keys, err := mldsasign.New(path, domain.SuiteMLDSA87).PublicKeys(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []domain.PublicKey{{Suite: domain.SuiteMLDSA87, Bytes: sk.PublicKey().Bytes()}}, keys)
}

// A file that is not a seed of the signer's suite signs nothing, and no file
// is ErrNoSigningKey: a normal state, not a failure.
func TestAKeyFileThatIsNotTheSignersIsRefused(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	root := filepath.Join(dir, "root.seed")
	_, err := mldsasign.New(root, domain.SuiteMLDSA87).Mint(ctx)
	require.NoError(t, err)

	_, err = mldsasign.New(root, domain.SuiteMLDSA65).SignSet(ctx, []byte("x"), domain.PurposeRelease)
	if assert.Error(t, err) {
		assert.Contains(t, err.Error(), "mldsa87")
	}

	seed := base64.StdEncoding.EncodeToString(make([]byte, mldsa.PrivateKeySize))
	for name, content := range map[string]string{
		"a minisign key":   "untrusted comment: minisign encrypted secret key\nRWQAAEIy\n",
		"a public key":     "mldsa65:" + seed + "\n",
		"a short seed":     "mldsa65-seed:" + base64.StdEncoding.EncodeToString(make([]byte, 31)) + "\n",
		"two lines":        "mldsa65-seed:" + seed[:20] + "\n" + seed[20:] + "\n",
		"not base64":       "mldsa65-seed:*\n",
		"an unknown suite": "mldsa44-seed:" + seed + "\n",
	} {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-"))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o400))
		_, err := mldsasign.New(path, domain.SuiteMLDSA65).PublicKeys(ctx)
		assert.Error(t, err, name)
		assert.False(t, errors.Is(err, domain.ErrNoSigningKey), name)
	}

	_, err = mldsasign.New(filepath.Join(dir, "absent"), domain.SuiteMLDSA65).PublicKeys(ctx)
	assert.ErrorIs(t, err, domain.ErrNoSigningKey)
}

// A rotation stages the successor beside the key, and a staged key outlives
// the process that staged it: staging again returns it rather than minting
// another. Activating moves it into place; with nothing staged, activating
// does nothing, so a resumed rotation can call it again.
func TestAStagedKeyIsKeptUntilActivatedOrDiscarded(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "key")
	signer := mldsasign.New(path, domain.SuiteMLDSA65)
	_, err := signer.Mint(ctx)
	require.NoError(t, err)

	staged, err := signer.StageKey(ctx)
	require.NoError(t, err)
	again, err := mldsasign.New(path, domain.SuiteMLDSA65).StageKey(ctx)
	require.NoError(t, err)
	assert.Equal(t, staged, again, "an interrupted rotation's key is returned, not replaced")

	require.NoError(t, signer.ActivateStagedKey(ctx))
	keys, err := signer.PublicKeys(ctx)
	require.NoError(t, err)
	assert.Equal(t, []domain.PublicKey{staged}, keys)
	require.NoError(t, signer.ActivateStagedKey(ctx), "nothing staged")

	_, err = signer.StageKey(ctx)
	require.NoError(t, err)
	require.NoError(t, signer.DiscardStagedKey(ctx))
	_, err = os.Stat(path + ".next")
	assert.ErrorIs(t, err, fs.ErrNotExist)
	keys, err = signer.PublicKeys(ctx)
	require.NoError(t, err)
	assert.Equal(t, []domain.PublicKey{staged}, keys, "discarding leaves the key in place")
}

// Callers racing to stage all get the one key that was staged.
func TestCallersRacingToStageAllGetOneKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	const n = 8
	keys := make([]domain.PublicKey, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			keys[i], errs[i] = mldsasign.New(path, domain.SuiteMLDSA65).StageKey(context.Background())
		})
	}
	wg.Wait()
	for i := range n {
		require.NoError(t, errs[i])
		assert.Equal(t, keys[0], keys[i])
	}
}
