package release_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	"github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	"github.com/morzecrew/morzer/internal/adapters/verify/checksum"
	verifymldsa "github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// `release sign` writes the post-quantum layout of RFC 0078 §5.2: PQSUMS, its
// signature set, SHA256SUMS listing both, and SHA256SUMS.minisig last. What
// matters is what each manager reads: a 0.24 manager holds the two lists to
// each other and checks both signatures, and one before it checksums the two
// new files and checks minisign's, as it always has (decision 1).

func signingKeys(t *testing.T) (*mldsa.Signer, domain.PublicKey, *signer.Signer, string) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	pq := mldsa.New(filepath.Join(dir, "release.mldsa65.key"), domain.SuiteMLDSA65)
	pqPub, err := pq.Mint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	classic := signer.New(filepath.Join(dir, "release.key"), "test")
	classicPub, err := classic.EnsureKey(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return pq, pqPub, classic, classicPub.Line
}

func TestSignWritesBothListsAndEveryManagerReadsThem(t *testing.T) {
	dir := bundle(t, nil)
	if err := release.WriteSums(dir); err != nil {
		t.Fatal(err)
	}
	pq, pqPub, classic, classicPub := signingKeys(t)

	signed, err := release.Sign(context.Background(), dir, []ports.SuiteSigner{pq}, classic, "test")
	if err != nil {
		t.Fatal(err)
	}
	if len(signed.Entries) != 1 || signed.Minisign == nil {
		t.Fatalf("signed = %+v", signed)
	}

	entries, err := release.ArchiveEntries(dir)
	if err != nil {
		t.Fatal(err)
	}
	manifests := []string{ports.SumsFileName, ports.SignatureFileName, ports.PQSumsFileName, ports.PQSignatureFileName}
	var content []string
	for _, e := range entries {
		if !slices.Contains(manifests, e) {
			content = append(content, e)
		}
	}
	if got := listed(t, dir, ports.PQSumsFileName); !slices.Equal(sorted(got), sorted(content)) {
		t.Errorf("PQSUMS lists %v, want every file but the four manifests: %v", got, content)
	}
	want := append(slices.Clone(content), ports.PQSumsFileName, ports.PQSignatureFileName)
	if got := listed(t, dir, ports.SumsFileName); !slices.Equal(sorted(got), sorted(want)) {
		t.Errorf("SHA256SUMS lists %v, want %v", got, want)
	}

	// A 0.24 manager: the lists agree and cover the bundle, the set
	// verifies against the key, and minisign's signature over SHA256SUMS.
	if err := checksum.VerifySumsFile(dir); err != nil {
		t.Fatalf("the lists do not verify: %v", err)
	}
	list := read(t, dir, ports.PQSumsFileName)
	set, err := domain.ParseSignatureFile(ports.PQSignatureFileName, read(t, dir, ports.PQSignatureFileName),
		domain.PurposeRelease)
	if err != nil {
		t.Fatal(err)
	}
	results := verifymldsa.CheckSet(list, domain.PurposeRelease, set, []domain.PublicKey{pqPub})
	if len(results) != 1 || !results[0].Verified {
		t.Errorf("PQSUMS.sigs does not verify against the key: %+v", results)
	}
	sums := read(t, dir, ports.SumsFileName)
	if !signer.NewChecker().Check(sums, read(t, dir, ports.SignatureFileName), classicPub) {
		t.Error("SHA256SUMS.minisig does not verify over the list written")
	}

	// A manager before 0.24: every file but SHA256SUMS and its signature is
	// listed, and every line's digest is its file's. PQSUMS is a file.
	before := make([]string, 0, len(entries))
	for _, e := range entries {
		if e != ports.SumsFileName && e != ports.SignatureFileName {
			before = append(before, e)
		}
	}
	if got := listed(t, dir, ports.SumsFileName); !slices.Equal(sorted(got), sorted(before)) {
		t.Errorf("a pre-0.24 manager finds the list incomplete: %v, want %v", got, before)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(sums)), "\n") {
		fields := strings.Fields(line)
		sum := sha256.Sum256(read(t, dir, fields[1]))
		if hex.EncodeToString(sum[:]) != fields[0] {
			t.Errorf("%s: its line does not match the file", fields[1])
		}
	}
}

// Decision 9: without the minisign key, a bundle carrying SHA256SUMS.minisig is
// refused before anything is written, since the new list would leave that
// signature over the old one.
func TestSignWithoutTheMinisignKeyLeavesASignedBundleAsItWas(t *testing.T) {
	dir := bundle(t, nil)
	if err := release.WriteSums(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ports.SignatureFileName), []byte("untrusted comment: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, dir)
	pq, _, _, _ := signingKeys(t)

	_, err := release.Sign(context.Background(), dir, []ports.SuiteSigner{pq}, nil, "test")
	if err == nil || !strings.Contains(err.Error(), ports.SignatureFileName) {
		t.Fatalf("err = %v, want a refusal naming %s", err, ports.SignatureFileName)
	}
	if after := snapshot(t, dir); !maps.Equal(before, after) {
		t.Error("a refused sign changed the bundle")
	}
}

func listed(t *testing.T, dir, name string) []string {
	t.Helper()
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(read(t, dir, name))), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || len(fields[0]) != 64 {
			t.Fatalf("%s: malformed line %q", name, line)
		}
		out = append(out, fields[1])
	}
	return out
}

func read(t *testing.T, dir, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func sorted(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return out
}

// snapshot is every file under dir and its bytes.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := release.ArchiveEntries(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		out[e] = string(read(t, dir, e))
	}
	return out
}
