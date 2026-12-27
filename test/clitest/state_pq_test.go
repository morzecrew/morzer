package clitest_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/test/clitest"
	"github.com/morzecrew/morzer/test/fakes"
)

// An authority's keys (RFC 0078 D1): `state key generate` writes a minisign
// key and an ML-DSA-65 key beside it, each once and readable by its owner
// alone, and prints the minisign key a machine before 0.25 pins.
func TestStateKeyGenerateWritesBothKeys(t *testing.T) {
	r := clitest.New(t)
	key := r.Path("authority.key")

	out := r.Run("--json", "state", "key", "generate", key).ExitCode(0)
	keys := publicKeys(t, out)
	if keys[0] != out.Field("data.public_key") || !strings.HasPrefix(keys[1], "mldsa65:") {
		t.Fatalf("`--json` names the keys %v", keys)
	}
	for _, path := range []string{key, key + ".mldsa65"} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode&0o077 != 0 {
			t.Errorf("%s is readable by others: %v", path, mode)
		}
	}
	r.Run("state", "key", "generate", key).ExitCode(2).SaysAll("already exists")

	// An authority made before 0.25 has the minisign key alone: the
	// command makes the other and keeps the one there.
	minisignKey, _ := out.Field("data.public_key").(string)
	if err := os.Remove(key + ".mldsa65"); err != nil {
		t.Fatal(err)
	}
	r.Run("state", "key", "generate", key).ExitCode(0).StdoutContains(minisignKey).
		StderrContains("mldsa65:", "sync.authority="+minisignKey+",mldsa65:")
	if _, err := os.Stat(key + ".mldsa65"); err != nil {
		t.Fatal("the missing ML-DSA key was not made:", err)
	}
}

// As main wires it: `state publish --key` signs with the ML-DSA key beside the
// minisign one, writes the set beside the document, and a machine pinning
// both keys, comma-separated, applies what it wrote.
func TestStatePublishSignsWithBothKeysAndTheMachineApplies(t *testing.T) {
	r := clitest.New(t)
	key := r.Path("authority.key")
	out := r.Run("--json", "state", "key", "generate", key).ExitCode(0)
	keys := publicKeys(t, out)
	target := "file://" + r.Path("desired")
	r.Run("init",
		"--release", r.Bundle,
		"--profile", "embedded",
		"--no-recovery-recipient",
		"--install-units=false",
		"--sync-target", target,
		"--sync-authority", keys[0]+","+keys[1],
	).ExitCode(0)
	r.Run("config", "get", "sync.authority").ExitCode(0).StdoutContains(keys[0] + "," + keys[1])
	r.Run("backup", "target", "add", target).ExitCode(0)
	row := r.Run("--json", "fleet", "publish", "--target", target).ExitCode(0)
	id, _ := row.Field("data.row.installation_id").(string)
	pub, _ := row.Field("data.row.signing_key").(string)
	if id == "" || pub == "" {
		t.Fatalf("`fleet publish --json` names installation %q and key %q", id, pub)
	}
	roster := r.Path("roster.yaml")
	if err := os.WriteFile(roster, []byte("schema: 1\ninstallations:\n  - product: demo\n    id: "+id+"\n    key: "+pub+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r.RunWithInput("parameters: {}\n", "--json", "state", "publish", "--target", target, "--expect", roster,
		"--product", "demo", "--installation", id, "--file", "-", "--key", key).ExitCode(0)
	sets, err := filepath.Glob(filepath.Join(r.Path("desired"), "state", "demo", id, "*.age.sigs"))
	if err != nil || len(sets) != 1 {
		t.Fatalf("the publish wrote %d sets: %v", len(sets), err)
	}
	r.Run("config", "set", "sync.enabled=true").ExitCode(0)
	r.Run("--json", "sync", "now").ExitCode(0).FieldEquals("data.result", "ok")

	// The proof reads the applied document again, with the keys and the
	// target of the installation it was published to, on a machine with
	// another beside it (spec 0089 §5.4).
	r.Run("init", "--product", "wiki", "--no-recovery-recipient", "--install-units=false").ExitCode(0)
	before := fakes.Tree(t, r.Root)
	proof := r.Run("--json", "manager-proof").ExitCode(0).FieldLen("data.installations", 2)
	assert.Equal(t, before, fakes.Tree(t, r.Root), "the proof changed the machine")
	ok := map[string]any{"product": "demo", "result": "ok"}
	assert.Contains(t, proof.Field("data.installations"), ok)
	if err := os.WriteFile(strings.TrimSuffix(sets[0], ".sigs"), []byte("not the authority's"), 0o600); err != nil {
		t.Fatal(err)
	}
	proof = r.Run("--json", "manager-proof").ExitCode(0)
	assert.NotContains(t, proof.Field("data.installations"), ok, "the proof did not read the document")
}

// publicKeys is the two keys `state key generate --json` names.
func publicKeys(t *testing.T, out clitest.Result) []string {
	t.Helper()
	raw, _ := out.Field("data.public_keys").([]any)
	var keys []string
	for _, k := range raw {
		if s, ok := k.(string); ok {
			keys = append(keys, s)
		}
	}
	if len(keys) != 2 {
		t.Fatalf("`--json` names the keys %v", raw)
	}
	return keys
}
