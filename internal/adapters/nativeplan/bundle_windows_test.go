package nativeplan_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
)

// A Windows host shows no executable bit on any file, so it asks a Mac's
// program for none either (#900); one that is missing is still found.
func TestWindowsAsksAMacsProgramForNoExecutableBit(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "services.yaml"), []byte(services), 0o644))
	require.NoError(t, os.Mkdir(filepath.Join(root, "bin"), 0o755))
	program := filepath.Join(root, "bin", "killswitch")
	require.NoError(t, os.WriteFile(program, []byte("#!/bin/sh\n"), 0o755))
	info, err := os.Stat(program)
	require.NoError(t, err)
	require.Zero(t, info.Mode().Perm()&0o111, "Go shows no executable bit on Windows")

	require.False(t, rules.Windows, "the rules are a Mac's")
	_, err = nativeplan.ReadBundle(root, []string{"services.yaml"}, rules)
	require.NoError(t, err)

	require.NoError(t, os.Remove(program))
	_, err = nativeplan.ReadBundle(root, []string{"services.yaml"}, rules)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bin/killswitch is not in the release")
}
