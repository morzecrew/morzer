package release

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// Windows keeps no executable bit, so a release whose hooks are narrowed off
// it loads there; a hook missing is still found (RFC 0079 decision 6).
func TestWindowsAsksAHookForNoExecutableBit(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "hooks"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "hooks", "migrate"), []byte("#!/bin/sh\n"), 0o755))
	info, err := os.Stat(filepath.Join(dir, "hooks", "migrate"))
	require.NoError(t, err)
	require.Zero(t, info.Mode().Perm()&0o111, "Go shows no executable bit on Windows")

	var missing []string
	checkExecutable(domain.Release{Root: dir}, "hooks/migrate", "operations.migrate", &missing)
	assert.Empty(t, missing)
}
