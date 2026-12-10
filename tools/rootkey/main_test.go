package main

import (
	"bytes"
	"context"
	"crypto/mldsa"
	"encoding/base64"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/managerfeed/signed"
	signmldsa "github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// The seed file is one line, 0400, and its seed makes the key whose public
// line and fingerprint were printed.
func TestGenerateWritesASeedThatMakesThePrintedKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "root.seed")
	var out bytes.Buffer
	require.NoError(t, run([]string{"generate", "-seed", path}, &out, domain.PublicKey{}))

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o400), info.Mode().Perm())

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	line, ok := strings.CutSuffix(string(raw), "\n")
	require.True(t, ok, "one line, ended")
	encoded, ok := strings.CutPrefix(line, seedPrefix)
	require.True(t, ok)
	seed, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	sk, err := mldsa.NewPrivateKey(mldsa.MLDSA87(), seed)
	require.NoError(t, err)

	printed := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, printed, 2)
	pub, err := domain.ParsePublicKey(printed[0])
	require.NoError(t, err)
	assert.Equal(t, domain.SuiteMLDSA87, pub.Suite)
	assert.Equal(t, sk.PublicKey().Bytes(), pub.Bytes)
	assert.Equal(t, "fingerprint "+pub.Fingerprint(), printed[1])

	_, err = domain.ParsePublicKey(line)
	assert.Error(t, err, "a seed is never read as a public key")
}

// A seed is never overwritten: an existing path is refused and left as it was.
func TestGenerateRefusesAPathThatExists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "root.seed")
	require.NoError(t, os.WriteFile(path, []byte("kept\n"), 0o600))
	var out bytes.Buffer
	require.Error(t, run([]string{"generate", "-seed", path}, &out, domain.PublicKey{}))
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "kept\n", string(raw))
	assert.Empty(t, out.String())
}

func TestUsage(t *testing.T) {
	for name, args := range map[string][]string{
		"no command":          nil,
		"another command":     {"check"},
		"sign with no paths":  {"sign"},
		"sign with no out":    {"sign", "-seed", "a", "-in", "b"},
		"no seed path":        {"generate"},
		"verify with no sigs": {"verify", "-in", "a"},
		"an extra argument":   {"generate", "-seed", "a", "b"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.EqualError(t, run(args, &bytes.Buffer{}, domain.PublicKey{}), usage)
		})
	}
}

// generateRoot mints a test root as the maintainer does, and returns its seed
// file and public key.
func generateRoot(t *testing.T) (string, domain.PublicKey) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "root.seed")
	var out bytes.Buffer
	require.NoError(t, run([]string{"generate", "-seed", path}, &out, domain.PublicKey{}))
	pub, err := domain.ParsePublicKey(strings.SplitN(out.String(), "\n", 2)[0])
	require.NoError(t, err)
	return path, pub
}

func writeSums(t *testing.T) (dir, sums string) {
	t.Helper()
	dir = t.TempDir()
	sums = filepath.Join(dir, "SHA256SUMS")
	require.NoError(t, os.WriteFile(sums, []byte("0123  morzer_0.25.0_linux_amd64.tar.zst\n"), 0o600))
	return dir, sums
}

// The set sign writes is one the root verifies through a self-update's own
// check, and it holds one mldsa87 entry by the root.
func TestSignWritesASetASelfUpdateVerifies(t *testing.T) {
	seed, root := generateRoot(t)
	dir, sums := writeSums(t)
	sigs := filepath.Join(dir, "SHA256SUMS.sigs")
	var out bytes.Buffer
	require.NoError(t, run([]string{"sign", "-seed", seed, "-in", sums, "-out", sigs}, &out, root))

	raw, err := os.ReadFile(sigs)
	require.NoError(t, err)
	body, err := os.ReadFile(sums)
	require.NoError(t, err)
	_, err = signed.CheckSignatureSet(body, raw, root)
	require.NoError(t, err)
	entries, err := domain.ParseSignatureFile("SHA256SUMS.sigs", raw, domain.PurposeManager)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, domain.SuiteMLDSA87, entries[0].Suite)
	assert.Equal(t, root.ID(), entries[0].KeyID)
	assert.Equal(t, sigs+" verifies against "+root.Fingerprint()+"\n", out.String())

	_, err = signed.CheckSignatureSet(append(body, '\n'), raw, root)
	assert.Error(t, err, "over other bytes it fails")
}

// A seed that is not the root's makes a set the root refuses: nothing is
// written, since every manager from 0.24.0 would refuse the release.
func TestSignWithAnotherSeedWritesNothing(t *testing.T) {
	seed, _ := generateRoot(t)
	_, root := generateRoot(t)
	dir, sums := writeSums(t)
	sigs := filepath.Join(dir, "SHA256SUMS.sigs")
	err := run([]string{"sign", "-seed", seed, "-in", sums, "-out", sigs}, &bytes.Buffer{}, root)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nothing was written")
	_, err = os.Stat(sigs)
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

// A set already there is never overwritten.
func TestSignRefusesAnOutThatExists(t *testing.T) {
	seed, root := generateRoot(t)
	dir, sums := writeSums(t)
	sigs := filepath.Join(dir, "SHA256SUMS.sigs")
	require.NoError(t, os.WriteFile(sigs, []byte("kept\n"), 0o600))
	require.Error(t, run([]string{"sign", "-seed", seed, "-in", sums, "-out", sigs}, &bytes.Buffer{}, root))
	raw, err := os.ReadFile(sigs)
	require.NoError(t, err)
	assert.Equal(t, "kept\n", string(raw))
}

// verify passes the set sign wrote, over the SHA256SUMS it signed.
func TestVerifyPassesASetTheRootSigned(t *testing.T) {
	seed, root := generateRoot(t)
	dir, sums := writeSums(t)
	sigs := filepath.Join(dir, "SHA256SUMS.sigs")
	require.NoError(t, run([]string{"sign", "-seed", seed, "-in", sums, "-out", sigs}, &bytes.Buffer{}, root))

	var out bytes.Buffer
	require.NoError(t, run([]string{"verify", "-in", sums, "-sigs", sigs}, &out, root))
	assert.Equal(t, sigs+" verifies against "+root.Fingerprint()+"\n", out.String())
}

// verify refuses every set the root did not sign over these bytes, including
// one a self-update would let through as unverified: a set with no root
// signature at all.
func TestVerifyRefusesASetTheRootDidNotSign(t *testing.T) {
	seed, root := generateRoot(t)
	otherSeed, _ := generateRoot(t)
	dir, sums := writeSums(t)
	body, err := os.ReadFile(sums)
	require.NoError(t, err)

	signedBy := func(t *testing.T, seed string, suite domain.SignatureSuite) string {
		t.Helper()
		entries, err := signmldsa.New(seed, suite).SignSet(context.Background(), body, domain.PurposeManager)
		require.NoError(t, err)
		raw, err := domain.FormatSignatureFile(ports.ManagerSignaturesFileName, domain.PurposeManager, entries)
		require.NoError(t, err)
		path := filepath.Join(t.TempDir(), "SHA256SUMS.sigs")
		require.NoError(t, os.WriteFile(path, raw, 0o600))
		return path
	}
	vendorSeed := filepath.Join(t.TempDir(), "vendor.seed")
	require.NoError(t, os.WriteFile(vendorSeed,
		[]byte("mldsa65-seed:"+base64.StdEncoding.EncodeToString(make([]byte, 32))+"\n"), 0o400))
	tampered := filepath.Join(dir, "tampered")
	require.NoError(t, os.WriteFile(tampered, append(body, '\n'), 0o600))

	for name, c := range map[string]struct{ sums, sigs string }{
		"no set":                {sums, filepath.Join(dir, "SHA256SUMS.sigs")},
		"another seed":          {sums, signedBy(t, otherSeed, domain.SuiteMLDSA87)},
		"no root signature":     {sums, signedBy(t, vendorSeed, domain.SuiteMLDSA65)},
		"over other SHA256SUMS": {tampered, signedBy(t, seed, domain.SuiteMLDSA87)},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			assert.Error(t, run([]string{"verify", "-in", c.sums, "-sigs", c.sigs}, &out, root))
			assert.Empty(t, out.String())
		})
	}
}

// A SHA256SUMS larger than a self-update reads is never signed or passed: the
// root's signature would put a release out that no manager installs.
func TestASHA256SUMSASelfUpdateWouldNotReadIsRefused(t *testing.T) {
	seed, root := generateRoot(t)
	dir := t.TempDir()
	sums := filepath.Join(dir, "SHA256SUMS")
	big := bytes.Repeat([]byte("0123  morzer_0.25.0_linux_amd64.tar.zst\n"), (1<<20)/40+1)
	require.NoError(t, os.WriteFile(sums, big, 0o600))

	sigs := filepath.Join(dir, "SHA256SUMS.sigs")
	require.Error(t, run([]string{"sign", "-seed", seed, "-in", sums, "-out", sigs}, &bytes.Buffer{}, root))
	_, err := os.Stat(sigs)
	require.ErrorIs(t, err, fs.ErrNotExist)

	entries, err := signmldsa.New(seed, domain.SuiteMLDSA87).SignSet(context.Background(), big, domain.PurposeManager)
	require.NoError(t, err)
	raw, err := domain.FormatSignatureFile(ports.ManagerSignaturesFileName, domain.PurposeManager, entries)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(sigs, raw, 0o600))
	assert.Error(t, run([]string{"verify", "-in", sums, "-sigs", sigs}, &bytes.Buffer{}, root))
}

// An oversized set is refused by its size, as a self-update refuses it,
// before it is read whole.
func TestVerifyRefusesAnOversizedSetByItsSize(t *testing.T) {
	_, root := generateRoot(t)
	dir, sums := writeSums(t)
	sigs := filepath.Join(dir, "SHA256SUMS.sigs")
	require.NoError(t, os.WriteFile(sigs, make([]byte, domain.MaxSignatureFileSize+1), 0o600))
	err := run([]string{"verify", "-in", sums, "-sigs", sigs}, &bytes.Buffer{}, root)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "larger than any release's")
}
