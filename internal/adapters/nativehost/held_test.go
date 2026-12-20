package nativehost_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/domain"
)

// A file is another installation's when it is in another tree's VarDir, and
// a refusal names that tree, or the machine's installation; a file in this
// tree, or in none, is no other installation's (#857).
func TestElsewhereIsAnotherInstallationsTree(t *testing.T) {
	machine, under := domain.DefaultPaths("demo"), domain.PathsUnder(filepath.Join(t.TempDir(), "srv"), "demo")
	in := func(p domain.Paths) string { return filepath.Join(p.LogsDir(), "x.log") }

	root, ok := nativehost.Elsewhere(in(machine), under.VarDir, "demo")
	assert.True(t, ok)
	assert.Equal(t, "SCM holds x for the machine's installation of demo, and this installation would replace it",
		domain.AsError(nativehost.Held("SCM", "x", root, "demo", "")).Message)
	root, ok = nativehost.Elsewhere(in(under), machine.VarDir, "demo")
	assert.True(t, ok)
	assert.Equal(t, under.Root(), root)

	_, ok = nativehost.Elsewhere(in(under), under.VarDir, "demo")
	assert.False(t, ok, "this tree's own file")
	// Windows names a file alike in any case, and so does a Mac by default.
	shouted := filepath.Join(under.Root(), "VAR", "Lib", "demo", "logs", "x.log")
	root, ok = nativehost.Elsewhere(shouted, machine.VarDir, "demo")
	assert.True(t, ok, "another tree's file, spelled in another case")
	assert.Equal(t, under.Root(), root)
	_, ok = nativehost.Elsewhere(shouted, under.VarDir, "demo")
	assert.False(t, ok, "this tree's own file, spelled in another case")
	_, ok = nativehost.Elsewhere(in(domain.PathsUnder(under.Root(), "other")), under.VarDir, "demo")
	assert.False(t, ok, "another product's file")
	require.NoError(t, os.MkdirAll(under.VarDir, 0o750))
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(under.Root(), link))
	_, ok = nativehost.Elsewhere(in(domain.PathsUnder(link, "demo")), under.VarDir, "demo")
	assert.False(t, ok, "this tree's own file, through a link to it, as a Mac's /var is to /private/var")
	_, ok = nativehost.Elsewhere(filepath.Join(t.TempDir(), "x.exe"), under.VarDir, "demo")
	assert.False(t, ok, "a file in no tree")
	_, ok = nativehost.Elsewhere("", under.VarDir, "demo")
	assert.False(t, ok)
}
