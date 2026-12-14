package suite

import (
	"bytes"
	"context"
	"crypto/mldsa"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	gominisign "github.com/jedisct1/go-minisign"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/managerfeed/signed"
	"github.com/morzecrew/morzer/internal/adapters/verify"
	"github.com/morzecrew/morzer/internal/adapters/verify/checksum"
	"github.com/morzecrew/morzer/internal/adapters/verify/minisign"
	mldsaverify "github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/contract"
)

// Post-quantum signatures in a product bundle (RFC 0078 P1): PQSUMS, its
// signature set, and how both read beside SHA256SUMS. Keys and signatures come
// from Go's crypto/mldsa at test time, from fixed seeds, so nothing here signs
// with an implementation of its own (row 3).

// pqKeypair is the ML-DSA-65 key from a seed of b, and its typed text.
func pqKeypair(t *testing.T, b byte) (*mldsa.PrivateKey, string) {
	t.Helper()
	sk, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), bytes.Repeat([]byte{b}, mldsa.PrivateKeySize))
	require.NoError(t, err)
	return sk, "mldsa65:" + base64.StdEncoding.EncodeToString(sk.PublicKey().Bytes())
}

// pqKeyID is the key_id a signature by sk names.
func pqKeyID(t *testing.T, sk *mldsa.PrivateKey) string {
	t.Helper()
	key, err := domain.ParsePublicKey("mldsa65:" + base64.StdEncoding.EncodeToString(sk.PublicKey().Bytes()))
	require.NoError(t, err)
	return key.ID()
}

// pqEntry is one signature file entry by sk over data, for context.
func pqEntry(t *testing.T, sk *mldsa.PrivateKey, data []byte, context string) string {
	t.Helper()
	sig, err := sk.SignDeterministic(data, &mldsa.Options{Context: context})
	require.NoError(t, err)
	return fmt.Sprintf(`{"suite":"mldsa65","key_id":%q,"signature":%q}`,
		pqKeyID(t, sk), base64.StdEncoding.EncodeToString(sig))
}

func sigsFile(purpose string, entries ...string) []byte {
	return fmt.Appendf(nil, `{"format":"morzer.signatures/v1","purpose":%q,"signatures":[%s]}`,
		purpose, strings.Join(entries, ","))
}

// pqManifest is PQSUMS's text: every file but the four manifest and signature
// files, in sha256sum's format.
func pqManifest(t *testing.T, dir string) []byte {
	t.Helper()
	var out []byte
	require.NoError(t, filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		switch rel {
		case ports.SumsFileName, ports.SignatureFileName, ports.PQSumsFileName, ports.PQSignatureFileName:
			return nil
		}
		digest, err := atomicfs.DigestFile(path)
		if err != nil {
			return err
		}
		out = append(out, []byte(digest[len("sha256:"):]+"  "+filepath.ToSlash(rel)+"\n")...)
		return nil
	}))
	return out
}

// signPQ does what `release sign` will (P3): PQSUMS, its signature set by sk,
// and SHA256SUMS written last, listing both.
func signPQ(t *testing.T, dir string, sk *mldsa.PrivateKey) {
	t.Helper()
	manifest := pqManifest(t, dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ports.PQSumsFileName), manifest, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ports.PQSignatureFileName),
		sigsFile("release", pqEntry(t, sk, manifest, "morzer-release")), 0o644))
	writeSumsFile(t, dir)
}

// dualSignedBundle is a bundle signed with both suites: a minisign key and an
// ML-DSA key, returned as the texts policy.signing_keys holds.
func dualSignedBundle(t *testing.T) (dir, minisignKey, pqKey string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "bundle")
	require.NoError(t, atomicfs.CopyTree(testBundlePath(t), dir, atomicfs.DefaultExtractLimits()))
	pq, pqKey := pqKeypair(t, 1)
	signPQ(t, dir, pq)
	sk, minisignKey := minisignKeypair(t)
	signWith(t, dir, sk)
	return dir, minisignKey, pqKey
}

// resign re-lists SHA256SUMS and signs it again with a fresh minisign key,
// after a test edited PQSUMS or its signature set.
func resign(t *testing.T, dir string) string {
	t.Helper()
	sk, key := minisignKeypair(t)
	signWith(t, dir, sk)
	return key
}

// The production chain: the order root.go wires.
func productionChain() *verify.Chain {
	return verify.NewChain(checksum.New(), minisign.New(), mldsaverify.New())
}

func TestVerifierContract_MLDSA(t *testing.T) {
	// A key per bundle, as signBundle mints one, so "a key that is not
	// configured" is one.
	seed := byte(1)
	contract.RunVerifierSuite(t, testBundlePath(t),
		contract.VerifierClaims{SignatureSet: true},
		func(t *testing.T) ports.Verifier { return mldsaverify.New() },
		func(t *testing.T, dir string) string {
			t.Helper()
			if _, err := os.Stat(dir); err != nil {
				require.NoError(t, atomicfs.CopyTree(testBundlePath(t), dir, atomicfs.DefaultExtractLimits()))
			}
			seed++
			sk, key := pqKeypair(t, seed)
			signPQ(t, dir, sk)
			return key
		})
}

// The chain with all three members, as production wires it, claims
// everything the two-member chain did.
func TestVerifierContract_ChainWithPostQuantum(t *testing.T) {
	contract.RunVerifierSuite(t, testBundlePath(t),
		contract.VerifierClaims{Digest: true, Contents: true, Signature: true},
		func(t *testing.T) ports.Verifier { return productionChain() }, signBundle)
}

// An old manager is the chain without its third member. It checksums PQSUMS
// and PQSUMS.sigs like any other listed file and signs nothing new (§6 "old
// manager, new artifacts"; 0.23.0 itself is measured in the log).
func TestAnOldManagerAcceptsAPostQuantumBundle(t *testing.T) {
	dir, mk, pk := dualSignedBundle(t)
	old := verify.NewChain(checksum.New(), minisign.New())
	keyID, err := old.VerifySigned(context.Background(), ports.BundlePath(dir),
		ports.Expectation{PublicKeys: []string{mk}, Required: true})
	require.NoError(t, err)
	assert.Equal(t, domain.MinisignKeyID(mk), keyID)

	// And with the ML-DSA key in its policy, which a 0.23 manager could
	// never have written: it refuses as a malformed key, not as a bundle.
	_, err = old.VerifySigned(context.Background(), ports.BundlePath(dir),
		ports.Expectation{PublicKeys: []string{mk, pk}, Required: true})
	if err != nil {
		assert.NotContains(t, err.Error(), "does not verify")
	}
}

// expectations are the four ways an installation can hold keys.
func expectations(mk, pk string) map[string]ports.Expectation {
	return map[string]ports.Expectation{
		"no keys":       {},
		"minisign only": {PublicKeys: []string{mk}, Required: true},
		"ML-DSA only":   {PublicKeys: []string{pk}},
		"both":          {PublicKeys: []string{mk, pk}, Required: true},
	}
}

// SHA256SUMS with its PQSUMS and PQSUMS.sigs lines set aside must name exactly
// PQSUMS's files with the same digests, whatever keys are trusted, so neither
// list vouches for a file the other does not (row 11).
func TestTheTwoManifestsMustAgree(t *testing.T) {
	ctx := context.Background()
	editPQSums := func(t *testing.T, dir string, edit func(string) string) {
		t.Helper()
		path := filepath.Join(dir, ports.PQSumsFileName)
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, []byte(edit(string(raw))), 0o644))
	}
	cases := map[string]struct {
		edit func(t *testing.T, dir string)
		says string
	}{
		"a file only in PQSUMS": {func(t *testing.T, dir string) {
			editPQSums(t, dir, func(s string) string { return s + strings.Repeat("ab", 32) + "  extra.yaml\n" })
		}, "extra.yaml"},
		"a file only in SHA256SUMS": {func(t *testing.T, dir string) {
			editPQSums(t, dir, func(s string) string {
				lines := strings.SplitAfter(s, "\n")
				return strings.Join(lines[1:], "")
			})
		}, "PQSUMS"},
		"one digest different": {func(t *testing.T, dir string) {
			editPQSums(t, dir, func(s string) string {
				return strings.Repeat("0", 64) + s[64:]
			})
		}, "PQSUMS"},
		"PQSUMS listing a manifest file": {func(t *testing.T, dir string) {
			editPQSums(t, dir, func(s string) string { return s + strings.Repeat("ab", 32) + "  SHA256SUMS.minisig\n" })
		}, "SHA256SUMS.minisig"},
		"PQSUMS listed twice": {func(t *testing.T, dir string) {
			editPQSums(t, dir, func(s string) string { return s + strings.SplitAfter(s, "\n")[0] })
		}, "more than once"},
		"a malformed PQSUMS line": {func(t *testing.T, dir string) {
			editPQSums(t, dir, func(s string) string { return s + "garbage\n" })
		}, "PQSUMS: malformed line"},
		"PQSUMS.sigs without PQSUMS": {func(t *testing.T, dir string) {
			require.NoError(t, os.Remove(filepath.Join(dir, ports.PQSumsFileName)))
		}, "PQSUMS.sigs"},
	}
	for name, c := range cases {
		for mode := range expectations("", "") {
			t.Run(name+", "+mode, func(t *testing.T) {
				dir, _, pk := dualSignedBundle(t)
				c.edit(t, dir)
				mk := resign(t, dir)
				err := productionChain().Verify(ctx, ports.BundlePath(dir), expectations(mk, pk)[mode])
				require.Error(t, err)
				assert.Contains(t, err.Error(), c.says)
			})
		}
	}

	// Unsigned, a bundle may lack SHA256SUMS; not once it has a second list
	// that SHA256SUMS is what lists.
	t.Run("PQSUMS with no SHA256SUMS is refused", func(t *testing.T) {
		dir, _, _ := dualSignedBundle(t)
		require.NoError(t, os.Remove(filepath.Join(dir, ports.SumsFileName)))
		err := productionChain().Verify(ctx, ports.BundlePath(dir), ports.Expectation{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "but no SHA256SUMS to list it")
	})

	t.Run("an unlisted PQSUMS is refused by old and new", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "bundle")
		require.NoError(t, atomicfs.CopyTree(testBundlePath(t), dir, atomicfs.DefaultExtractLimits()))
		sk, mk := minisignKeypair(t)
		signWith(t, dir, sk) // SHA256SUMS first, then PQSUMS: the order the RFC warns about
		pq, _ := pqKeypair(t, 1)
		manifest := pqManifest(t, dir)
		require.NoError(t, os.WriteFile(filepath.Join(dir, ports.PQSumsFileName), manifest, 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, ports.PQSignatureFileName),
			sigsFile("release", pqEntry(t, pq, manifest, "morzer-release")), 0o644))
		for _, v := range []ports.Verifier{verify.NewChain(checksum.New(), minisign.New()), productionChain()} {
			err := v.Verify(ctx, ports.BundlePath(dir), ports.Expectation{PublicKeys: []string{mk}, Required: true})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "PQSUMS: present in the bundle but not listed")
		}
	})

	for mode := range expectations("", "") {
		t.Run("exactly the two extra lines are accepted, "+mode, func(t *testing.T) {
			dir, mk, pk := dualSignedBundle(t)
			require.NoError(t, productionChain().Verify(ctx, ports.BundlePath(dir), expectations(mk, pk)[mode]))
		})
		t.Run("PQSUMS without its signature set is accepted, "+mode, func(t *testing.T) {
			dir, _, pk := dualSignedBundle(t)
			require.NoError(t, os.Remove(filepath.Join(dir, ports.PQSignatureFileName)))
			mk := resign(t, dir)
			cov, err := productionChain().VerifyCoverage(ctx, ports.BundlePath(dir), expectations(mk, pk)[mode])
			if mode == "both" {
				// Unless a signature is required and an ML-DSA key trusted (#776).
				require.Error(t, err)
				assert.Contains(t, err.Error(), "there is no PQSUMS.sigs")
				return
			}
			require.NoError(t, err)
			assert.Contains(t, cov, domain.SuiteCoverage{Suite: domain.SuiteMLDSA65, Result: domain.CoverageAbsent})
		})
	}
}

// What a present signature set does (D2), through the production chain.
func TestAPostQuantumSignatureSetIsChecked(t *testing.T) {
	ctx := context.Background()

	t.Run("a valid set by a trusted key verifies, and the record keeps the minisign key", func(t *testing.T) {
		dir, mk, pk := dualSignedBundle(t)
		chain := productionChain()
		keyID, err := chain.VerifySigned(ctx, ports.BundlePath(dir),
			ports.Expectation{PublicKeys: []string{mk, pk}, Required: true})
		require.NoError(t, err)
		assert.Equal(t, domain.MinisignKeyID(mk), keyID, "the release record names the minisign key (D8)")

		cov, err := chain.VerifyCoverage(ctx, ports.BundlePath(dir),
			ports.Expectation{PublicKeys: []string{mk, pk}, Required: true})
		require.NoError(t, err)
		key, err := domain.ParsePublicKey(pk)
		require.NoError(t, err)
		assert.Equal(t, []domain.SuiteCoverage{
			{Suite: domain.SuiteMinisign, Result: domain.CoverageVerified, KeyID: domain.MinisignKeyID(mk)},
			{Suite: domain.SuiteMLDSA65, Result: domain.CoverageVerified, KeyID: key.ID()},
		}, cov)
		assert.Equal(t, "minisign ✓, mldsa65 ✓", domain.CoverageLine(cov))
	})

	// release verify asks for coverage, and the checksum member reports none:
	// a file that no longer matches its digest still refuses the bundle there.
	t.Run("a member that reports no coverage still refuses", func(t *testing.T) {
		dir, mk, pk := dualSignedBundle(t)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "VERSION"), []byte("9.9.9\n"), 0o644))
		_, err := productionChain().VerifyCoverage(ctx, ports.BundlePath(dir),
			ports.Expectation{PublicKeys: []string{mk, pk}, Required: true})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "VERSION")
	})

	t.Run("with no ML-DSA key trusted it is unverified and accepted", func(t *testing.T) {
		dir, mk, _ := dualSignedBundle(t)
		cov, err := productionChain().VerifyCoverage(ctx, ports.BundlePath(dir),
			ports.Expectation{PublicKeys: []string{mk}, Required: true})
		require.NoError(t, err)
		assert.Contains(t, cov, domain.SuiteCoverage{Suite: domain.SuiteMLDSA65, Result: domain.CoverageUnverified})
	})

	refusals := map[string]struct {
		sigs func(t *testing.T, manifest []byte) []byte
		says string
	}{
		"signed by another key": {func(t *testing.T, m []byte) []byte {
			other, _ := pqKeypair(t, 9)
			return sigsFile("release", pqEntry(t, other, m, "morzer-release"))
		}, "does not verify against any trusted mldsa65 key"},
		"signed for another purpose": {func(t *testing.T, m []byte) []byte {
			sk, _ := pqKeypair(t, 1)
			return sigsFile("release", pqEntry(t, sk, m, "morzer-manager"))
		}, "does not verify against any trusted mldsa65 key"},
		"signed over other bytes": {func(t *testing.T, m []byte) []byte {
			sk, _ := pqKeypair(t, 1)
			return sigsFile("release", pqEntry(t, sk, append(m, '\n'), "morzer-release"))
		}, "does not verify against any trusted mldsa65 key"},
		"truncated": {func(t *testing.T, m []byte) []byte {
			sk, _ := pqKeypair(t, 1)
			sig, err := sk.SignDeterministic(m, &mldsa.Options{Context: "morzer-release"})
			require.NoError(t, err)
			return sigsFile("release", fmt.Sprintf(`{"suite":"mldsa65","key_id":%q,"signature":%q}`,
				pqKeyID(t, sk), base64.StdEncoding.EncodeToString(sig[:len(sig)-1])))
		}, "3309"},
		"past the bound": {func(t *testing.T, m []byte) []byte {
			sk, _ := pqKeypair(t, 1)
			return append(sigsFile("release", pqEntry(t, sk, m, "morzer-release")), bytes.Repeat([]byte(" "), 64<<10)...)
		}, "65536"},
		"one key twice": {func(t *testing.T, m []byte) []byte {
			sk, _ := pqKeypair(t, 1)
			e := pqEntry(t, sk, m, "morzer-release")
			return sigsFile("release", e, e)
		}, "more than once"},
		"an unknown suite": {func(t *testing.T, m []byte) []byte {
			return sigsFile("release", `{"suite":"ed448","key_id":"0123456789abcdef","signature":"AAAA"}`)
		}, "ed448"},
		"another purpose's file": {func(t *testing.T, m []byte) []byte {
			sk, _ := pqKeypair(t, 1)
			return sigsFile("channel-index", pqEntry(t, sk, m, "morzer-release"))
		}, `"channel-index"`},
	}
	for name, c := range refusals {
		t.Run(name+" is refused", func(t *testing.T) {
			dir, _, pk := dualSignedBundle(t)
			manifest, err := os.ReadFile(filepath.Join(dir, ports.PQSumsFileName))
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dir, ports.PQSignatureFileName), c.sigs(t, manifest), 0o644))
			mk := resign(t, dir)
			err = productionChain().Verify(ctx, ports.BundlePath(dir),
				ports.Expectation{PublicKeys: []string{mk, pk}, Required: true})
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.says)
			assert.Contains(t, err.Error(), ports.PQSignatureFileName)
		})
	}

	t.Run("a valid ML-DSA set does not stand in for a minisign signature that fails", func(t *testing.T) {
		dir, _, pk := dualSignedBundle(t)
		_, otherMinisign := minisignKeypair(t)
		err := productionChain().Verify(ctx, ports.BundlePath(dir),
			ports.Expectation{PublicKeys: []string{otherMinisign, pk}, Required: true})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "does not verify against any configured signing key")
	})
}

// --signing-key requires a signature of each suite it names a key of (D11),
// and a suite it names no key of has no opinion.
func TestASigningKeyRequiresItsOwnSuite(t *testing.T) {
	ctx := context.Background()
	authoring := func(keys ...string) ports.Expectation {
		return ports.Expectation{PublicKeys: keys, Required: true, Authoring: true}
	}

	dir, mk, pk := dualSignedBundle(t)
	require.NoError(t, productionChain().Verify(ctx, ports.BundlePath(dir), authoring(pk)))
	require.NoError(t, productionChain().Verify(ctx, ports.BundlePath(dir), authoring(mk, pk)))

	require.NoError(t, os.Remove(filepath.Join(dir, ports.PQSignatureFileName)))
	mk = resign(t, dir)
	err := productionChain().Verify(ctx, ports.BundlePath(dir), authoring(pk))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "there is no PQSUMS.sigs")
	require.NoError(t, productionChain().Verify(ctx, ports.BundlePath(dir), authoring(mk)),
		"a minisign key alone asks nothing of the post-quantum suite")
}

// A malformed key in the policy is a configuration error, whichever member
// reads it first; a key of a suite this manager has no verifier for is one.
func TestAKeyNoMemberCanUseIsRefusedAsConfiguration(t *testing.T) {
	dir, mk, _ := dualSignedBundle(t)
	for _, bad := range []string{"ed448:AAAA", "mldsa65:AAAA", "slhdsa-sha2-256s:" + base64.StdEncoding.EncodeToString(make([]byte, 64))} {
		err := productionChain().Verify(context.Background(), ports.BundlePath(dir),
			ports.Expectation{PublicKeys: []string{mk, bad}, Required: true})
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "policy.signing_keys[1]", bad)
	}
}

// padTo writes data and then newlines, which sha256sum and this reader both
// skip, to size bytes.
func padTo(t *testing.T, path string, size int) {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Less(t, len(raw), size)
	require.NoError(t, os.WriteFile(path, append(raw, bytes.Repeat([]byte("\n"), size-len(raw))...), 0o644))
}

// SHA256SUMS and PQSUMS are read to 4 MiB, through every member that reads
// them, and refused past it by name and bound. A SHA256SUMS that cannot be
// read is refused, never taken for one that is absent (D1).
func TestTheManifestsArePastTheBoundRefused(t *testing.T) {
	ctx := context.Background()
	const bound = 4 << 20

	doors := map[string]func(t *testing.T, size int) error{
		"SHA256SUMS, the checksum member, no keys": func(t *testing.T, size int) error {
			dir, _ := signedBundle(t)
			padTo(t, filepath.Join(dir, ports.SumsFileName), size)
			return checksum.New().Verify(ctx, ports.BundlePath(dir), ports.Expectation{})
		},
		"SHA256SUMS, the minisign member": func(t *testing.T, size int) error {
			dir := filepath.Join(t.TempDir(), "bundle")
			require.NoError(t, atomicfs.CopyTree(testBundlePath(t), dir, atomicfs.DefaultExtractLimits()))
			writeSumsFile(t, dir)
			padTo(t, filepath.Join(dir, ports.SumsFileName), size)
			sk, key := minisignKeypair(t)
			signSumsAsIs(t, dir, sk)
			return minisign.New().Verify(ctx, ports.BundlePath(dir), ports.Expectation{PublicKeys: []string{key}, Required: true})
		},
		"PQSUMS, the chain": func(t *testing.T, size int) error {
			dir := filepath.Join(t.TempDir(), "bundle")
			require.NoError(t, atomicfs.CopyTree(testBundlePath(t), dir, atomicfs.DefaultExtractLimits()))
			pq, pk := pqKeypair(t, 1)
			path := filepath.Join(dir, ports.PQSumsFileName)
			require.NoError(t, os.WriteFile(path, pqManifest(t, dir), 0o644))
			padTo(t, path, size)
			manifest, err := os.ReadFile(path)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dir, ports.PQSignatureFileName),
				sigsFile("release", pqEntry(t, pq, manifest, "morzer-release")), 0o644))
			mk := resign(t, dir)
			return productionChain().Verify(ctx, ports.BundlePath(dir), ports.Expectation{PublicKeys: []string{mk, pk}, Required: true})
		},
	}
	for name, door := range doors {
		t.Run(name+": one byte past the bound is refused", func(t *testing.T) {
			err := door(t, bound+1)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "larger than 4194304 bytes")
		})
		t.Run(name+": at the bound it verifies", func(t *testing.T) {
			require.NoError(t, door(t, bound))
		})
	}

	t.Run("an unreadable SHA256SUMS is not an absent one", func(t *testing.T) {
		dir, _ := signedBundle(t)
		path := filepath.Join(dir, ports.SumsFileName)
		require.NoError(t, os.Remove(path))
		require.NoError(t, os.Mkdir(path, 0o755))
		err := checksum.New().Verify(ctx, ports.BundlePath(dir), ports.Expectation{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot read "+path)
	})
}

// signSumsAsIs signs SHA256SUMS as it stands, without re-listing the bundle.
func signSumsAsIs(t *testing.T, dir string, sk gominisign.PrivateKey) {
	t.Helper()
	sig, err := sk.SignFile(filepath.Join(dir, ports.SumsFileName), gominisign.SignOptions{})
	require.NoError(t, err)
	encoded, err := sig.MarshalText()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ports.SignatureFileName), encoded, 0o644))
}

// floodFIFO replaces path with a FIFO whose writer offers 16 MiB of fill and
// sends how much the reader took before it stopped reading.
func floodFIFO(t *testing.T, path string, fill byte) <-chan int {
	t.Helper()
	require.NoError(t, os.Remove(path))
	require.NoError(t, syscall.Mkfifo(path, 0o644))
	written := make(chan int, 1)
	go func() {
		w, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			written <- -1
			return
		}
		defer func() { _ = w.Close() }()
		chunk := bytes.Repeat([]byte{fill}, 4096)
		n := 0
		for n < 16<<20 {
			k, err := w.Write(chunk)
			n += k
			if err != nil {
				break
			}
		}
		written <- n
	}()
	return written
}

// Refused without being read whole: a FIFO offering more than the bound, whose
// writer counts what the reader took.
func TestTheManifestsAreReadNoFurtherThanTheBound(t *testing.T) {
	for _, name := range []string{ports.SumsFileName, ports.PQSumsFileName} {
		t.Run(name, func(t *testing.T) {
			dir, mk, pk := dualSignedBundle(t)
			path := filepath.Join(dir, name)
			written := floodFIFO(t, path, '\n')
			done := make(chan error, 1)
			go func() {
				done <- productionChain().Verify(context.Background(), ports.BundlePath(dir),
					ports.Expectation{PublicKeys: []string{mk, pk}, Required: true})
			}()
			select {
			case err := <-done:
				require.Error(t, err)
				assert.Contains(t, err.Error(), "larger than 4194304 bytes")
			case <-time.After(20 * time.Second):
				t.Fatal("reading the manifest blocked")
			}
			assert.Less(t, <-written, 8<<20, "the verifier read on past the bound")
		})
	}
}

// The ML-DSA member bounds its own read of PQSUMS.sigs. In the chain the
// checksum member has streamed the file through its digest first, so the bound
// is what holds for the member asked alone, and for a file that grows between
// the two reads.
func TestTheSignatureSetIsReadNoFurtherThanTheBound(t *testing.T) {
	dir, _, pk := dualSignedBundle(t)
	path := filepath.Join(dir, ports.PQSignatureFileName)
	written := floodFIFO(t, path, ' ')
	done := make(chan error, 1)
	go func() {
		_, err := mldsaverify.New().VerifyCoverage(context.Background(), ports.BundlePath(dir),
			ports.Expectation{PublicKeys: []string{pk}})
		done <- err
	}()
	select {
	case err := <-done:
		require.Error(t, err)
		assert.Contains(t, err.Error(), "larger than 65536 bytes")
	case <-time.After(20 * time.Second):
		t.Fatal("reading the signature set blocked")
	}
	assert.Less(t, <-written, 8<<20, "the verifier read on past the bound")
}

// A manager release's signature set over SHA256SUMS (RFC 0078 D13): read and
// parsed from P1, after the minisign signature, and verified against roots this
// binary carries, of which P1 compiles in none. ForKey's roots stand in for
// P2's.
func TestAManagerReleasesSignatureSetIsReadAndJudged(t *testing.T) {
	v := domain.MustParseVersion("0.13.0")
	root, rootKey := pqKeypair(t, 1)
	other, _ := pqKeypair(t, 2)
	parsedRoot, err := domain.ParsePublicKey(rootKey)
	require.NoError(t, err)
	setOver := func(sk *mldsa.PrivateKey, context string) func([]byte) []byte {
		return func(sums []byte) []byte { return sigsFile("manager", pqEntry(t, sk, sums, context)) }
	}

	for name, c := range map[string]struct {
		set   func(sums []byte) []byte
		roots []domain.PublicKey
		want  string
	}{
		"no set":                         {},
		"a set and no root":              {set: setOver(other, "morzer-manager")},
		"a set by the root":              {set: setOver(root, "morzer-manager"), roots: []domain.PublicKey{parsedRoot}},
		"no set beside a root":           {roots: []domain.PublicKey{parsedRoot}},
		"a set by another key":           {set: setOver(other, "morzer-manager"), roots: []domain.PublicKey{parsedRoot}, want: "does not verify"},
		"a set signed for a release":     {set: setOver(root, "morzer-release"), roots: []domain.PublicKey{parsedRoot}, want: "does not verify"},
		"a set that is not one":          {set: func([]byte) []byte { return []byte("{}") }, want: ports.ManagerSignaturesFileName},
		"a set for another purpose":      {set: func(s []byte) []byte { return sigsFile("release", pqEntry(t, other, s, "morzer-release")) }, want: "purpose"},
		"a set past the signature bound": {set: func([]byte) []byte { return bytes.Repeat([]byte(" "), domain.MaxSignatureFileSize+1) }, want: "the signature set at"},
	} {
		t.Run(name, func(t *testing.T) {
			sk, key := minisignKeypair(t)
			dir := publishManager(t, sk, "0.13.0", "0.13.0")
			if c.set != nil {
				sums, err := os.ReadFile(filepath.Join(dir, ports.SumsFileName))
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(dir, ports.ManagerSignaturesFileName), c.set(sums), 0o600))
			}
			dst := filepath.Join(t.TempDir(), "morzer")
			err := signed.ForKey(key, nil, c.roots...).Unpack(context.Background(), dir, v, dst)
			if c.want == "" {
				require.NoError(t, err)
				assert.FileExists(t, dst)
				return
			}
			require.Error(t, err)
			assert.Contains(t, domain.AsError(err).Message, c.want)
			assert.NoFileExists(t, dst, "a refused release was unpacked")
		})
	}
}
