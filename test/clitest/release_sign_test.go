package clitest_test

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morzecrew/morzer/internal/adapters/source/oci"
	verifymldsa "github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/test/clitest"
)

// `release sign`, `release key generate` and `release index` with an ML-DSA
// key (RFC 0078 P3), through the binary's command tree. What is written is
// checked the way a customer's manager checks it: `release verify` with the
// vendor's public keys, and the follower's read of an index.

// pqKey mints an ML-DSA-65 key with `release key generate`, returning its file
// and the public line it printed.
func pqKey(t *testing.T, r *clitest.Runner) (string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "release.mldsa65.key")
	out := r.Run("release", "key", "generate", path).ExitCode(0)
	return path, strings.TrimSpace(out.Stdout)
}

func TestReleaseKeyGenerateWritesAKeyOnlyItsOwnerReads(t *testing.T) {
	r := clitest.New(t)
	path, pub := pqKey(t, r)

	if !strings.HasPrefix(pub, "mldsa65:") {
		t.Errorf("printed %q, want the typed public line", pub)
	}
	if _, err := domain.ParsePublicKey(pub); err != nil {
		t.Errorf("the printed key does not parse: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o400 {
		t.Errorf("the key is %o, want 0400", mode)
	}

	// A key replaced is every signature it made broken.
	before, _ := os.ReadFile(path)
	r.Run("release", "key", "generate", path).ExitCode(2).OutputContains("already exists")
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("generate replaced a key")
	}
}

// The vendor's path: build, sign with both keys, and `release verify` with
// both public halves accepts what was written, as does `release archive`.
func TestReleaseSignWritesWhatVerifyAccepts(t *testing.T) {
	r := clitest.New(t)
	r.Run("release", "build", r.Bundle).ExitCode(0)
	pqPath, pqPub := pqKey(t, r)
	minisignPath, minisignPub := indexKey(t)

	before := bundleBytes(t, r.Bundle)
	r.Run("--dry-run", "release", "sign", r.Bundle, "--key", pqPath, "--key", minisignPath).ExitCode(0).
		OutputContains("would sign")
	if !maps.Equal(before, bundleBytes(t, r.Bundle)) {
		t.Error("a dry run changed the bundle")
	}

	out := r.Run("--json", "release", "sign", r.Bundle, "--key", pqPath, "--key", minisignPath).ExitCode(0)
	out.FieldEquals("data.signatures.0.suite", "mldsa65").
		FieldEquals("data.signatures.1.suite", "minisign-ed25519")
	for _, name := range []string{ports.PQSumsFileName, ports.PQSignatureFileName, ports.SignatureFileName} {
		if _, err := os.Stat(filepath.Join(r.Bundle, name)); err != nil {
			t.Errorf("%s was not written: %v", name, err)
		}
	}

	r.Run("--json", "release", "verify", r.Bundle, "--signing-key", minisignPub, "--signing-key", pqPub).
		ExitCode(0).
		FieldEquals("data.signatures.0.result", "verified").
		FieldEquals("data.signatures.1.result", "verified")
	r.Run("release", "archive", r.Bundle, "-o", filepath.Join(t.TempDir(), "demo.tar.zst")).ExitCode(0)
}

// Without the minisign key, the signature it would invalidate is refused, and
// nothing in the bundle changes.
func TestReleaseSignRefusesToInvalidateAMinisignSignature(t *testing.T) {
	r := clitest.New(t)
	r.Run("release", "build", r.Bundle).ExitCode(0)
	if err := os.WriteFile(filepath.Join(r.Bundle, ports.SignatureFileName), []byte("untrusted comment: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := bundleBytes(t, r.Bundle)
	pqPath, _ := pqKey(t, r)

	r.Run("release", "sign", r.Bundle, "--key", pqPath).ExitCode(2).OutputContains(ports.SignatureFileName)
	if !maps.Equal(before, bundleBytes(t, r.Bundle)) {
		t.Error("a refused sign changed the bundle")
	}
}

// Two lists that disagree are refused, not signed over: a PQSUMS whose line
// for a file differs from SHA256SUMS's.
func TestReleaseSignRefusesListsThatDisagree(t *testing.T) {
	r := clitest.New(t)
	r.Run("release", "build", r.Bundle).ExitCode(0)
	pqPath, _ := pqKey(t, r)
	r.Run("release", "sign", r.Bundle, "--key", pqPath).ExitCode(0)

	pqsums := filepath.Join(r.Bundle, ports.PQSumsFileName)
	data, err := os.ReadFile(pqsums)
	if err != nil {
		t.Fatal(err)
	}
	tampered := "0" + string(data[1:])
	if err := os.WriteFile(pqsums, []byte(tampered), 0o644); err != nil {
		t.Fatal(err)
	}
	before := bundleBytes(t, r.Bundle)

	r.Run("release", "sign", r.Bundle, "--key", pqPath).Failed().OutputContains("disagree", "release build")
	if !maps.Equal(before, bundleBytes(t, r.Bundle)) {
		t.Error("a refused sign changed the bundle")
	}
}

// A sign whose result does not verify puts every file back: here the bundle
// ships a minisign.pub that is not the key signing it.
func TestARefusedSignLeavesTheBundleAsItFoundIt(t *testing.T) {
	r := clitest.New(t)
	_, otherPub := indexKey(t)
	shipped := "untrusted comment: minisign public key\n" + otherPub + "\n"
	if err := os.WriteFile(filepath.Join(r.Bundle, "minisign.pub"), []byte(shipped), 0o644); err != nil {
		t.Fatal(err)
	}
	r.Run("release", "build", r.Bundle).ExitCode(0)
	before := bundleBytes(t, r.Bundle)
	pqPath, _ := pqKey(t, r)
	minisignPath, _ := indexKey(t)

	r.Run("release", "sign", r.Bundle, "--key", pqPath, "--key", minisignPath).Failed()
	if !maps.Equal(before, bundleBytes(t, r.Bundle)) {
		t.Error("a refused sign left the bundle changed")
	}
}

func TestReleaseSignRefusesKeysItCannotUse(t *testing.T) {
	r := clitest.New(t)
	r.Run("release", "build", r.Bundle).ExitCode(0)
	minisignPath, _ := indexKey(t)
	otherMinisign, _ := indexKey(t)
	notAKey := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notAKey, []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r.Run("release", "sign", r.Bundle).ExitCode(2).OutputContains("needs --key")
	r.Run("release", "sign", r.Bundle, "--key", minisignPath).ExitCode(2).OutputContains("needs an ML-DSA key")
	r.Run("release", "sign", r.Bundle, "--key", minisignPath, "--key", otherMinisign).
		ExitCode(2).OutputContains("two minisign keys")
	r.Run("release", "sign", r.Bundle, "--key", notAKey).ExitCode(6).OutputContains("neither")
	r.Run("release", "sign", r.Bundle, "--key", notAKey+".missing").ExitCode(2).OutputContains("no key at")
}

// A build after a sign re-lists SHA256SUMS and leaves PQSUMS as it was, so the
// set counts as a signature the build would invalidate; --force removes it.
func TestReleaseBuildRefusesToInvalidateAPostQuantumSet(t *testing.T) {
	r := clitest.New(t)
	r.Run("release", "build", r.Bundle).ExitCode(0)
	pqPath, _ := pqKey(t, r)
	r.Run("release", "sign", r.Bundle, "--key", pqPath).ExitCode(0)

	r.Run("release", "build", r.Bundle).Failed().OutputContains(ports.PQSignatureFileName, "--force")
	r.Run("release", "build", r.Bundle, "--force").ExitCode(0)
	for _, name := range []string{ports.PQSumsFileName, ports.PQSignatureFileName} {
		if _, err := os.Stat(filepath.Join(r.Bundle, name)); err == nil {
			t.Errorf("--force left %s over a list it did not sign", name)
		}
	}
}

// `release index` given an ML-DSA key beside the minisign one publishes
// index.json.sigs, the layer a follower from 0.24 checks.
func TestReleaseIndexSignsTheSetWithAnMLDSAKey(t *testing.T) {
	r, _, channel, _, keyPath, pub := indexFixture(t)
	pqPath, pqPub := pqKey(t, r)

	r.Run("--json", "release", "index", channel, "--key", keyPath, "--key", pqPath).ExitCode(0).
		FieldEquals("data.signatures.0.suite", "mldsa65")
	publishedIndex(t, channel, pub)

	src := oci.New()
	defer func() { _ = src.Close() }()
	got, found, err := src.FetchIndex(context.Background(), indexRef(channel))
	if err != nil || !found || got.Signatures == nil {
		t.Fatalf("no signature set: found %v, err %v", found, err)
	}
	entries, err := domain.ParseSignatureFile(domain.ChannelIndexSignaturesFile, got.Signatures,
		domain.PurposeChannelIndex)
	if err != nil {
		t.Fatal(err)
	}
	key, err := domain.ParsePublicKey(pqPub)
	if err != nil {
		t.Fatal(err)
	}
	results := verifymldsa.CheckSet(got.Index, domain.PurposeChannelIndex, entries, []domain.PublicKey{key})
	if len(results) != 1 || !results[0].Verified {
		t.Errorf("index.json.sigs does not verify against the key: %+v", results)
	}

	// Every follower requires the minisign layer, so a minisign key is.
	r.Run("release", "index", channel, "--key", pqPath).ExitCode(2).OutputContains("only ML-DSA keys")
}

// bundleBytes is every file in the bundle and its bytes.
func bundleBytes(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := release.ArchiveEntries(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]string, len(entries))
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(e)))
		if err != nil {
			t.Fatal(err)
		}
		out[e] = string(data)
	}
	return out
}
