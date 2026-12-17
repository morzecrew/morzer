package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// A command that never opens the machine's tree runs as anywhere; every other
// one does (RFC 0079 decision 31).
func TestWindowsKnowsWhichCommandsOpenTheTree(t *testing.T) {
	for _, command := range []string{
		"morzer status", "morzer init", "morzer list", "morzer secret set", "morzer console",
		"morzer release prune", "morzer release trust add", "morzer release list", "morzer release fetch",
		"morzer versions",
	} {
		t.Run(command, func(t *testing.T) { assert.False(t, opensNoTree(command)) })
	}
	for _, command := range []string{
		"morzer", "morzer version", "morzer help", "morzer release verify", "morzer release sign",
		"morzer completion powershell",
	} {
		t.Run(command, func(t *testing.T) { assert.True(t, opensNoTree(command)) })
	}
	assert.NoError(t, guardMachineTree("morzer status", domain.PathsUnder(t.TempDir(), "acme")),
		"a tree under --root is the user's")
}

// The guard asks for an elevated token first, lets only init make the tree,
// and refuses a tree it did not make protected (RFC 0079 decisions 2, 11, 32).
func TestWindowsGuardsTheMachineTree(t *testing.T) {
	root := filepath.Join(t.TempDir(), "morzer")

	err := guardTree("morzer init", root, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "only an administrator may open")
	assert.Contains(t, domain.AsError(err).Hint, "Run as administrator")
	assert.NoDirExists(t, root, "an unelevated command makes nothing")

	err = guardTree("morzer status", root, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not exist")
	assert.NoDirExists(t, root, "only init makes the tree")

	// Making the tree sets its owner to Administrators, which only an
	// elevated token may.
	if !tokenElevated() {
		t.Skip("the rest makes the tree, which needs an elevated token")
	}
	require.NoError(t, guardTree("morzer init", root, true))
	assert.DirExists(t, root)
	require.NoError(t, guardTree("morzer status", root, true), "the tree init made passes")
	require.NoError(t, guardTree("morzer init", root, true), "a second init finds it protected")

	// A folder that inherits its access list, as one made by anyone else
	// would, is refused and left as it is.
	require.NoError(t, os.Remove(root))
	require.NoError(t, os.Mkdir(root, 0o700))
	err = guardTree("morzer init", root, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "inherits its permissions")
}

// The console never offers an action under sudo on Windows, where Windows 11
// ships one: the machine's tree admits only an elevated console.
func TestWindowsOffersNothingUnderSudo(t *testing.T) {
	system := domain.DefaultPaths("acme")
	assert.False(t, needsSudo(system))
	assert.False(t, setupNeedsSudo(system))
}

// The directory morzer.exe runs from comes first on PATH, once however often
// the CLI wires itself, so the sops.exe beside it is found by a task running
// as SYSTEM too (RFC 0079 decision 24).
func TestWindowsPutsTheManagersDirectoryFirstOnPath(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	t.Setenv("PATH", `C:\Windows\System32`)

	putManagerFirstOnPath()
	putManagerFirstOnPath()

	assert.Equal(t, filepath.Dir(exe)+`;C:\Windows\System32`, os.Getenv("PATH"))
}
