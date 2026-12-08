package nativepayload_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/domain"
)

func program(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o700))
	return path
}

// A release program is copied under its digest, executable by every service
// user, and a second copy of the same bytes writes nothing.
func TestAProgramIsCopiedUnderItsDigest(t *testing.T) {
	release, store := t.TempDir(), filepath.Join(t.TempDir(), "programs")
	src := program(t, release, "bin/app", "app-1")

	c, err := nativepayload.CopyProgram(store, src)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(c.Root, "app"), c.Path)
	assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, c.Digest)
	assert.Equal(t, filepath.Join(store, "sha256-"+c.Digest[len("sha256:"):]), c.Root)
	info, err := os.Stat(c.Path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())
	data, err := os.ReadFile(c.Path)
	require.NoError(t, err)
	assert.Equal(t, "app-1", string(data))

	before, err := os.Stat(c.Path)
	require.NoError(t, err)
	again, err := nativepayload.CopyProgram(store, src)
	require.NoError(t, err)
	assert.Equal(t, c, again)
	after, err := os.Stat(c.Path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "the copy was written again")

	// The same bytes under another name join the digest's directory.
	other, err := nativepayload.CopyProgram(store, program(t, release, "bin/app-alias", "app-1"))
	require.NoError(t, err)
	assert.Equal(t, c.Root, other.Root)
	assert.FileExists(t, filepath.Join(c.Root, "app-alias"))

	// Changed bytes are a new copy beside the old.
	changed, err := nativepayload.CopyProgram(store, program(t, release, "bin/app", "app-2"))
	require.NoError(t, err)
	assert.NotEqual(t, c.Root, changed.Root)
	staging, err := filepath.Glob(filepath.Join(store, ".staging-*"))
	require.NoError(t, err)
	assert.Empty(t, staging)
}

func TestAProgramThatIsNotARegularFileIsRefused(t *testing.T) {
	release := t.TempDir()
	target := program(t, release, "bin/real", "x")
	require.NoError(t, os.Symlink(target, filepath.Join(release, "bin/link")))
	_, err := nativepayload.CopyProgram(t.TempDir(), filepath.Join(release, "bin/link"))
	require.ErrorIs(t, err, domain.ErrValidation)
	_, err = nativepayload.CopyProgram(t.TempDir(), filepath.Join(release, "bin/missing"))
	require.ErrorIs(t, err, domain.ErrValidation)
}

// Collection keeps the copies named, and removes every other and any staging
// directory left behind.
func TestCollectProgramsKeepsWhatIsNamed(t *testing.T) {
	release, store := t.TempDir(), filepath.Join(t.TempDir(), "programs")
	kept, err := nativepayload.CopyProgram(store, program(t, release, "a", "a"))
	require.NoError(t, err)
	gone, err := nativepayload.CopyProgram(store, program(t, release, "b", "b"))
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(store, ".staging-left"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(store, "not-a-copy"), nil, 0o644))

	require.NoError(t, nativepayload.CollectPrograms(store, map[string]bool{kept.Digest: true}))
	assert.DirExists(t, kept.Root)
	assert.NoDirExists(t, gone.Root)
	assert.NoDirExists(t, filepath.Join(store, ".staging-left"))
	assert.FileExists(t, filepath.Join(store, "not-a-copy"), "what is not a copy is not collection's")
	require.NoError(t, nativepayload.CollectPrograms(filepath.Join(t.TempDir(), "none"), nil))
}
