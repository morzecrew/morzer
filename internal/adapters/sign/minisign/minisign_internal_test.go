package minisign

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// TestEnsureKeyRefusesToMintOverAKeyItCannotRead is the branch that protects
// the identity.
//
// EnsureKey mints when there is no key. The dangerous neighbour of that is
// minting when there is a key it merely failed to *read* -- a permissions
// problem, a transient IO error -- because that silently destroys the identity
// every artifact this installation has already emitted was signed with, and
// produces no error while doing it.
//
// Covered here rather than left to the interop tests: they exercise the happy
// path, and this branch only runs when something is already wrong.
func TestEnsureKeyRefusesToMintOverAKeyItCannotRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "identity.key")

	// A file that exists and is not a readable key. Corruption rather than
	// a permission bit, so the test does not depend on not being root --
	// under `sudo just ci` a 0000 file is readable and the test would pass
	// for the wrong reason.
	require.NoError(t, os.WriteFile(path, []byte("not a minisign key\n"), 0o400))

	before, err := os.ReadFile(path)
	require.NoError(t, err)

	_, err = New(path, "demo").EnsureKey(context.Background())
	require.Error(t, err, "EnsureKey minted over a key it could not read")
	assert.False(t, errors.Is(err, domain.ErrNoSigningKey),
		"an unreadable key was reported as an absent one, which is the reading that mints over it")

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, before, after, "the unreadable key was overwritten")
}

// A passphrase-encrypted key is refused rather than prompted for. This manager
// signs from a systemd timer, which has no terminal to prompt on.
func TestAnEncryptedKeyIsRefusedRatherThanPrompted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "identity.key")

	// Mint one, then flip the KDF algorithm bytes to scrypt so it parses
	// as an encrypted key. Editing the encoded payload rather than
	// constructing one by hand keeps the fixture honest about the format.
	s := New(path, "demo")
	_, err := s.EnsureKey(context.Background())
	require.NoError(t, err)

	body, err := os.ReadFile(path)
	require.NoError(t, err)
	encrypted := encryptedForm(t, string(body))
	// EnsureKey wrote it 0400, which is the property asserted elsewhere and
	// in the way here.
	require.NoError(t, os.Chmod(path, 0o600))
	require.NoError(t, os.WriteFile(path, []byte(encrypted), 0o600))

	_, err = s.Sign(context.Background(), []byte("x"), "morzer demo")
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "passphrase-encrypted")
}

// The library signs with minisign 2's SLH-DSA keys, and morzer does not: its
// records call every signature it makes here minisign-ed25519.
func TestAnSLHDSAKeyDoesNotSign(t *testing.T) {
	path := filepath.Join(t.TempDir(), "identity.key")
	// go-minisign's own test key, made by minisign 2.0 with `minisign -G -W`.
	const secret = "untrusted comment: minisign2 encrypted secret key\n" +
		"U0wAAEIyAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" +
		"0N1fJoj/wjehpro8UPGCc4OlSbjhWFiZzRQYQIpQ1Z/EKs3L+STpxLuKLDCa2cJ1ScxTakhH4tqC" +
		"VPvaGZUOyGi0c90LvDNkX7RR533sjolauZPtX1G5Rpw0LEqk1bmePi9hQIzWNpA=\n"
	require.NoError(t, os.WriteFile(path, []byte(secret), 0o400))

	_, err := New(path, "demo").Sign(context.Background(), []byte("x"), "morzer demo")
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "SLH-DSA")
}

// sanitiseComment has an empty case and two replacement rules, and all three
// have to be decided rather than inherited: a comment minisign cannot read back
// makes a signature file that fails to parse, which looks like a corrupt
// signature rather than a bad comment.
func TestSanitiseCommentMakesAnyStringUsableAsATrustedComment(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want string
	}{
		{"plain", "morzer demo apply", "morzer demo apply"},
		{"newlines become spaces", "morzer\ndemo\rapply", "morzer demo apply"},
		{"tabs become spaces", "morzer\tdemo", "morzer demo"},
		{"unprintable becomes a placeholder", "morzer \x00demo", "morzer ?demo"},
		{"non-ascii becomes a placeholder", "morzer démo", "morzer d?mo"},
		{"surrounding space is trimmed", "  morzer demo  ", "morzer demo"},

		// The empty case, decided rather than inherited. An empty
		// trusted comment is legal minisign, but a signature that says
		// nothing about what it signed is worth less than one that
		// names the tool that made it.
		{"empty falls back", "", "morzer"},
		{"whitespace only falls back", " \n\t ", "morzer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, sanitiseComment(tc.in))
		})
	}
}

// encryptedForm rewrites an unencrypted key's payload so its KDF algorithm
// reads as scrypt, which is how IsEncrypted decides.
func encryptedForm(t *testing.T, file string) string {
	t.Helper()
	lines := strings.Split(strings.TrimRight(file, "\n"), "\n")
	require.Len(t, lines, 2, "a minisign secret key is a comment and a payload")

	payload, err := base64.StdEncoding.DecodeString(lines[1])
	require.NoError(t, err)
	require.Len(t, payload, secretKeyPayloadLen)
	payload[2], payload[3] = 'S', 'c'

	return lines[0] + "\n" + base64.StdEncoding.EncodeToString(payload) + "\n"
}

// Callers racing to mint the first key all get the winner's, and none of them
// reads a key file before its bytes are there: a loser that read the winner's
// path between its creation and its write would fail to parse it.
func TestCallersRacingToMintAllGetTheWinnersKey(t *testing.T) {
	for range 20 {
		s := New(filepath.Join(t.TempDir(), "signing", "identity.key"), "demo")
		const callers = 32
		keys := make([]string, callers)
		errs := make([]error, callers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				key, err := s.EnsureKey(context.Background())
				keys[i], errs[i] = key.Line, err
			}()
		}
		close(start)
		wg.Wait()
		for i := range callers {
			if errs[i] != nil {
				t.Fatalf("a caller failed while another was minting: %v", errs[i])
			}
			if keys[i] != keys[0] {
				t.Fatalf("callers got different keys: %q and %q", keys[i], keys[0])
			}
		}
	}
}

// The trusted comment is returned only for a signature that verified, and
// only as the signer wrote it: a comment edited after signing fails the global
// signature, so it is never read as the signer's.
func TestCheckCommentReturnsOnlyAVerifiedComment(t *testing.T) {
	ctx := context.Background()
	signer := New(filepath.Join(t.TempDir(), "authority.key"), "authority")
	key, err := signer.EnsureKey(ctx)
	require.NoError(t, err)
	data := []byte("the document's ciphertext")
	sig, err := signer.Sign(ctx, data, "morzer desired-state product=demo installation=inst_01 serial=7")
	require.NoError(t, err)

	checker := NewChecker()
	comment, ok := checker.CheckComment(data, sig.Encoded, key.Line)
	require.True(t, ok)
	assert.Equal(t, "morzer desired-state product=demo installation=inst_01 serial=7", comment)

	// Only the line's own prefix is taken off: a comment that itself
	// begins with it comes back as signed.
	prefixed, err := signer.Sign(ctx, data, "trusted comment: as written")
	require.NoError(t, err)
	comment, ok = checker.CheckComment(data, prefixed.Encoded, key.Line)
	require.True(t, ok)
	assert.Equal(t, "trusted comment: as written", comment)

	_, ok = checker.CheckComment([]byte("other bytes"), sig.Encoded, key.Line)
	assert.False(t, ok, "a signature over other bytes was accepted")

	forged := strings.Replace(string(sig.Encoded), "serial=7", "serial=9", 1)
	comment, ok = checker.CheckComment(data, []byte(forged), key.Line)
	assert.False(t, ok, "a comment edited after signing was read as the signer's: %q", comment)

	other := New(filepath.Join(t.TempDir(), "other.key"), "other")
	otherKey, err := other.EnsureKey(ctx)
	require.NoError(t, err)
	_, ok = checker.CheckComment(data, sig.Encoded, otherKey.Line)
	assert.False(t, ok, "a signature was accepted against another key")
}

// A minisign key is one key however it is written (RFC 0078 D3): with its
// suite named it checks what the bare line checks, and a key of another suite
// checks nothing, whichever reader holds it.
func TestTheCheckerReadsATypedMinisignKey(t *testing.T) {
	ctx := context.Background()
	signer := New(filepath.Join(t.TempDir(), "machine.key"), "machine")
	key, err := signer.EnsureKey(ctx)
	require.NoError(t, err)
	data := []byte("a statement")
	sig, err := signer.Sign(ctx, data, "a comment")
	require.NoError(t, err)

	checker := NewChecker()
	typed := "minisign-ed25519:" + key.Line
	assert.True(t, checker.Check(data, sig.Encoded, typed), "a typed minisign key checked nothing")
	comment, ok := checker.CheckComment(data, sig.Encoded, typed)
	assert.True(t, ok)
	assert.Equal(t, "a comment", comment)

	pk := "mldsa65:" + base64.StdEncoding.EncodeToString(make([]byte, domain.MLDSA65PublicKeySize))
	assert.False(t, checker.Check(data, sig.Encoded, pk))
	_, ok = checker.CheckComment(data, sig.Encoded, pk)
	assert.False(t, ok)
}
