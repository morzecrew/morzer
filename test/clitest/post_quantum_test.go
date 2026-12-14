package clitest_test

import (
	"bytes"
	"crypto/mldsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/clitest"
)

// RFC 0078 P1 through the binary: the verifier and the checker the command line
// wires, not the ones the suite builds for itself. A production chain that lost
// its ML-DSA member would pass every suite test.

// pqKeypair is the ML-DSA-65 key from a seed of b, and its typed text.
func pqKeypair(t *testing.T, b byte) (*mldsa.PrivateKey, string) {
	t.Helper()
	sk, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), bytes.Repeat([]byte{b}, mldsa.PrivateKeySize))
	if err != nil {
		t.Fatal(err)
	}
	return sk, "mldsa65:" + base64.StdEncoding.EncodeToString(sk.PublicKey().Bytes())
}

// signPQ writes PQSUMS and its signature set by sk into dir, before
// signBundle lists every file in SHA256SUMS and signs it with minisign.
func signPQ(t *testing.T, sk *mldsa.PrivateKey, dir string) {
	t.Helper()
	var manifest []byte
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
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
		manifest = append(manifest, []byte(digest[len("sha256:"):]+"  "+filepath.ToSlash(rel)+"\n")...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sig, err := sk.SignDeterministic(manifest, &mldsa.Options{Context: "morzer-release"})
	if err != nil {
		t.Fatal(err)
	}
	key, err := domain.ParsePublicKey("mldsa65:" + base64.StdEncoding.EncodeToString(sk.PublicKey().Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	sigs := fmt.Sprintf(`{"format":"morzer.signatures/v1","purpose":"release","signatures":[`+
		`{"suite":"mldsa65","key_id":%q,"signature":%q}]}`, key.ID(), base64.StdEncoding.EncodeToString(sig))
	if err := os.WriteFile(filepath.Join(dir, ports.PQSumsFileName), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ports.PQSignatureFileName), []byte(sigs), 0o644); err != nil {
		t.Fatal(err)
	}
}

func keyIDOf(t *testing.T, text string) string {
	t.Helper()
	key, err := domain.ParsePublicKey(text)
	if err != nil {
		t.Fatal(err)
	}
	return key.ID()
}

func TestReleaseVerifyReportsEachSuite(t *testing.T) {
	t.Run("an ML-DSA key verifies the set it signed", func(t *testing.T) {
		r := clitest.New(t)
		pq, pk := pqKeypair(t, 1)
		sk, mk := minisignKeypair(t)
		signPQ(t, pq, r.Bundle)
		signBundle(t, sk, r.Bundle)

		r.Run("release", "verify", r.Bundle, "--signing-key", pk).ExitCode(0).
			OutputContains("mldsa65 ✓")
		res := r.Run("--json", "release", "verify", r.Bundle, "--signing-key", pk, "--signing-key", mk).ExitCode(0)
		assertCoverage(t, res.Field("data.signatures"),
			map[string]string{"minisign-ed25519": "verified", "mldsa65": "verified"},
			map[string]string{"minisign-ed25519": minisignID(sk), "mldsa65": keyIDOf(t, pk)})
	})

	t.Run("an ML-DSA key on a bundle with no set is refused, naming it", func(t *testing.T) {
		r := clitest.New(t)
		_, pk := pqKeypair(t, 1)
		sk, _ := minisignKeypair(t)
		signBundle(t, sk, r.Bundle)
		r.Run("release", "verify", r.Bundle, "--signing-key", pk).Failed().
			OutputContains("PQSUMS.sigs", "mldsa65")
	})

	t.Run("a minisign key requires minisign and reports the set unverified", func(t *testing.T) {
		r := clitest.New(t)
		pq, _ := pqKeypair(t, 1)
		sk, mk := minisignKeypair(t)
		signPQ(t, pq, r.Bundle)
		signBundle(t, sk, r.Bundle)
		res := r.Run("--json", "release", "verify", r.Bundle, "--signing-key", mk).ExitCode(0)
		assertCoverage(t, res.Field("data.signatures"),
			map[string]string{"minisign-ed25519": "verified", "mldsa65": "unverified"}, nil)
	})

	t.Run("a set by a key the vendor did not name is refused", func(t *testing.T) {
		r := clitest.New(t)
		pq, _ := pqKeypair(t, 1)
		_, other := pqKeypair(t, 2)
		sk, mk := minisignKeypair(t)
		signPQ(t, pq, r.Bundle)
		signBundle(t, sk, r.Bundle)
		r.Run("release", "verify", r.Bundle, "--signing-key", mk, "--signing-key", other).Failed().
			OutputContains("does not verify against any trusted mldsa65 key")
	})
}

func assertCoverage(t *testing.T, field any, results, keyIDs map[string]string) {
	t.Helper()
	entries, ok := field.([]any)
	if !ok {
		t.Fatalf("signatures is %T %v, want a list", field, field)
	}
	got := map[string]string{}
	for _, e := range entries {
		m, _ := e.(map[string]any)
		suite, _ := m["suite"].(string)
		got[suite], _ = m["result"].(string)
		if want, ok := keyIDs[suite]; ok && m["key_id"] != want {
			t.Errorf("%s key_id is %v, want %s", suite, m["key_id"], want)
		}
	}
	for suite, want := range results {
		if got[suite] != want {
			t.Errorf("%s is %q, want %q (all: %v)", suite, got[suite], want, got)
		}
	}
}

func TestReleaseTrustTakesTypedKeys(t *testing.T) {
	sk, mk := minisignKeypair(t)
	pq, pk := pqKeypair(t, 1)

	t.Run("an ML-DSA key is stored typed, a minisign one bare", func(t *testing.T) {
		r := clitest.NewInstalled(t)
		r.Run("release", "trust", "add", pk).ExitCode(0).StderrContains("mldsa65 key " + keyIDOf(t, pk))
		r.Run("release", "trust", "add", "minisign-ed25519:"+mk).ExitCode(0)
		r.Run("release", "trust", "add", mk).ExitCode(0).StderrContains("already trusted")
		keys, ok := r.Run("--json", "release", "trust", "list").ExitCode(0).Field("data.keys").([]any)
		if !ok || len(keys) != 2 || keys[0] != pk || keys[1] != mk {
			t.Fatalf("stored %v, want exactly [%s… %s]", keys, pk[:20], mk)
		}
	})

	t.Run("the last minisign key stays while a signature is required", func(t *testing.T) {
		r := clitest.New(t)
		signBundle(t, sk, r.Bundle)
		r.Run(initArgs(r, "--signing-key", mk)...).ExitCode(0)
		r.Run("release", "trust", "add", pk).ExitCode(0)
		r.Run("release", "trust", "remove", mk).ExitCode(domain.ExitUsage).
			StderrContains("only trusted minisign key", "requires a signature")
		r.Run("release", "trust", "remove", pk).ExitCode(0)
	})

	t.Run("init stores a minisign key named with its suite bare", func(t *testing.T) {
		r := clitest.New(t)
		signBundle(t, sk, r.Bundle)
		// A required signature is one of each suite a key is given of (#776).
		r.Run(initArgs(r, "--signing-key", "minisign-ed25519:"+mk, "--signing-key", pk)...).Failed().
			OutputContains("a mldsa65 release key is trusted", "there is no PQSUMS.sigs")
		signPQ(t, pq, r.Bundle)
		signBundle(t, sk, r.Bundle)
		r.Run(initArgs(r, "--signing-key", "minisign-ed25519:"+mk, "--signing-key", pk)...).ExitCode(0)
		keys, ok := r.Run("--json", "release", "trust", "list").ExitCode(0).Field("data.keys").([]any)
		if !ok || len(keys) != 2 || keys[0] != mk || keys[1] != pk {
			t.Fatalf("stored %v, want exactly [%s %s…]", keys, mk, pk[:20])
		}
	})

	t.Run("init refuses a required signature with only an ML-DSA key", func(t *testing.T) {
		r := clitest.New(t)
		r.Run("init", "--product", "demo", "--no-recovery-recipient",
			"--install-units=false", "--signing-key", pk).
			ExitCode(domain.ExitUsage).
			StderrContains("minisign")
	})

	t.Run("a repair that creates the installation refuses it before anything exists", func(t *testing.T) {
		r := clitest.New(t)
		r.Run("init", "--repair", "--product", "demo", "--no-recovery-recipient",
			"--install-units=false", "--signing-key", pk).
			ExitCode(domain.ExitUsage).
			StderrContains("names no minisign key")
		if _, err := os.Stat(r.Path("etc", "demo")); !os.IsNotExist(err) {
			t.Errorf("the refused repair left %s behind (%v)", r.Path("etc", "demo"), err)
		}
	})

	t.Run("a key no verifier checks is refused", func(t *testing.T) {
		r := clitest.NewInstalled(t)
		r.Run("release", "trust", "add", "slhdsa-sha2-256s:"+base64.StdEncoding.EncodeToString(make([]byte, 64))).
			ExitCode(domain.ExitUsage).StderrContains("no verifier")
	})
}

// sync.authority holds one key, and fleet rows and desired state are verified
// with it as minisign's until a slot holds a key per suite (D4).
func TestTheAuthorityKeyStaysMinisign(t *testing.T) {
	_, pk := pqKeypair(t, 1)
	r := clitest.NewInstalled(t)
	r.Run("config", "set", "sync.authority="+pk).ExitCode(domain.ExitUsage).
		StderrContains("sync.authority", "minisign")
}

// withoutMLDSAKey makes r's machine one minted before its ML-DSA key: no key
// file, and none in state.
func withoutMLDSAKey(t *testing.T, r *clitest.Runner) {
	t.Helper()
	if err := os.Remove(r.Path("etc", "demo", "signing", "identity.mldsa65.key")); err != nil {
		t.Fatal(err)
	}
	file := r.Path("var", "lib", "demo", "manager", "installation.json")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	inst, _ := doc["installation"].(map[string]any)
	signing, _ := inst["signing"].(map[string]any)
	if _, ok := signing["pq_key"]; !ok {
		t.Fatalf("init recorded no ML-DSA key to remove: %s", raw)
	}
	delete(signing, "pq_key")
	if raw, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// attest verify reports each statement's coverage through the mapping the
// command line does, and judges a set beside a statement (RFC 0078 decisions
// 24 and 28): one this installation holds no key of its suite for is
// unverified; a malformed one refuses the statement, a problem.
func TestAttestVerifyJudgesASignatureSetThroughTheBinary(t *testing.T) {
	r := clitest.NewInstalled(t)
	withoutMLDSAKey(t, r)
	r.Run("config", "set", "http_port=9000").ExitCode(0)
	res := r.Run("--json", "attest", "verify").ExitCode(0)
	assertCoverage(t, res.Field("data.statements.0.signatures"),
		map[string]string{"minisign-ed25519": "verified", "mldsa65": "absent"}, nil)

	file, _ := res.Field("data.statements.0.file").(string)
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	sk, pk := pqKeypair(t, 7)
	sig, err := sk.SignDeterministic(body, &mldsa.Options{Context: "morzer-attestation"})
	if err != nil {
		t.Fatal(err)
	}
	sigs := fmt.Sprintf(`{"format":"morzer.signatures/v1","purpose":"attestation","signatures":[`+
		`{"suite":"mldsa65","key_id":%q,"signature":%q}]}`, keyIDOf(t, pk), base64.StdEncoding.EncodeToString(sig))
	if err := os.WriteFile(file+ports.SignaturesExt, []byte(sigs), 0o600); err != nil {
		t.Fatal(err)
	}
	res = r.Run("--json", "attest", "verify").ExitCode(0)
	assertCoverage(t, res.Field("data.statements.0.signatures"),
		map[string]string{"minisign-ed25519": "verified", "mldsa65": "unverified"}, nil)
	r.Run("attest", "verify").ExitCode(0).StdoutContains("mldsa65 unverified")

	if err := os.WriteFile(file+ports.SignaturesExt, []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	res = r.Run("--json", "attest", "verify").ExitCode(domain.ExitPreflight)
	if refused, _ := res.Field("data.statements.0.signature_set_refused").(string); refused == "" {
		t.Fatalf("a malformed set did not refuse the statement: %s", res.Stdout)
	}
	r.Run("attest", "verify").ExitCode(domain.ExitPreflight).StdoutContains("not a signature file")
}

// support inspect takes --key once per suite through the binary (RFC 0078
// decision 26): the minisign key checks the signature, the ML-DSA key the set
// `support bundle` wrote beside the archive.
func TestSupportInspectTakesAKeyPerSuiteThroughTheBinary(t *testing.T) {
	r := clitest.NewInstalled(t)
	res := r.Run("--json", "support", "bundle", "--dir", t.TempDir()).ExitCode(0)
	path, _ := res.Field("data.path").(string)
	key, _ := res.Field("data.signing_key").(string)
	set, _ := res.Field("data.signature_set_path").(string)
	if path == "" || key == "" || set != path+ports.SignaturesExt {
		t.Fatalf("no archive signed with both keys: %s", res.Stdout)
	}

	res = r.Run("--json", "support", "inspect", path, "--key", key, "--key", recordedMLDSAKey(t, r)).ExitCode(0)
	if source, _ := res.Field("data.signature.source").(string); source != "expected-key" {
		t.Fatalf("checked against %q, not the keys named: %s", source, res.Stdout)
	}
	assertCoverage(t, res.Field("data.signatures"),
		map[string]string{"minisign-ed25519": "verified", "mldsa65": "verified"}, nil)
}

// recordedMLDSAKey is the ML-DSA key `init` recorded for r's machine.
func recordedMLDSAKey(t *testing.T, r *clitest.Runner) string {
	t.Helper()
	raw, err := os.ReadFile(r.Path("var", "lib", "demo", "manager", "installation.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Installation struct {
			Signing struct {
				PQKey string `json:"pq_key"`
			} `json:"signing"`
		} `json:"installation"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Installation.Signing.PQKey == "" {
		t.Fatalf("init recorded no ML-DSA key: %v: %s", err, raw)
	}
	return doc.Installation.Signing.PQKey
}

// config set refuses a required signature with no minisign key before the
// lock, with the command that would make it possible, rather than leaving it
// to the write.
func TestARequiredSignatureNeedsAMinisignKeyInConfig(t *testing.T) {
	_, pk := pqKeypair(t, 1)
	r := clitest.NewInstalled(t, "--signing-key", pk, "--require-signature=false")
	r.Run("config", "set", "release.require_signature=true").ExitCode(domain.ExitUsage).
		StderrContains("needs a trusted minisign signing key", "morzer release trust add")
}
