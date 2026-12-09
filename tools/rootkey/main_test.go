package main

import (
	"bytes"
	"crypto/mldsa"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// The seed file is one line, 0400, and its seed makes the key whose public
// line and fingerprint were printed.
func TestGenerateWritesASeedThatMakesThePrintedKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "root.seed")
	var out bytes.Buffer
	require.NoError(t, run([]string{"generate", "-seed", path}, &out))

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
	require.Error(t, run([]string{"generate", "-seed", path}, &out))
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "kept\n", string(raw))
	assert.Empty(t, out.String())
}

func TestUsage(t *testing.T) {
	for name, args := range map[string][]string{
		"no command":        nil,
		"another command":   {"sign"},
		"no seed path":      {"generate"},
		"an extra argument": {"generate", "-seed", "a", "b"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.EqualError(t, run(args, &bytes.Buffer{}), usage)
		})
	}
}
