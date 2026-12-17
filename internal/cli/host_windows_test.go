package cli

import (
	"os"
	"path/filepath"
	"strings"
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

// What a command searches is what a task running as SYSTEM searches: the
// directory morzer.exe runs from, then the machine's PATH, once however often
// the CLI wires itself. A directory only on an administrator's own PATH is
// left out, so doctor does not find a sops the boot task would not
// (RFC 0079 decision 24, §9).
func TestWindowsSearchesAsSystemDoes(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	machine := machinePath()
	require.NotEmpty(t, machine)
	t.Setenv("PATH", `C:\Users\someone\bin;`+machine)

	searchAsSystemDoes()
	searchAsSystemDoes()

	assert.Equal(t, filepath.Dir(exe)+";"+machine, os.Getenv("PATH"))
	assert.NotContains(t, os.Getenv("PATH"), `C:\Users\someone\bin`)
}

// The machine's PATH is expanded as SYSTEM would: an entry naming a per-user
// variable, or one the machine does not set, is left out rather than
// expanded as the administrator running the command.
func TestWindowsExpandsTheMachinePathAsSystemDoes(t *testing.T) {
	got := expandForSystem(`%SystemRoot%\system32;%USERPROFILE%\bin;C:\tools;;%systemroot%;%Missing%\x`,
		map[string]string{"SYSTEMROOT": `C:\Windows`})
	assert.Equal(t, `C:\Windows\system32;C:\tools;C:\Windows`, got)

	// A machine variable naming another machine variable resolves, at any
	// depth; one naming a per-user variable, or in a loop, does not.
	vars := machineVars(map[string]string{
		"Tool_Home": `%ProgramFiles%\Tool`, "TOOL_BIN": `%tool_home%\bin`, "Mine": `%USERPROFILE%\x`,
		"A": "%B%", "B": "%A%", "ProgramFiles": `D:\not-this`,
	}, map[string]string{"ProgramFiles": `C:\Program Files`})
	assert.Equal(t, `C:\Program Files\Tool\bin;C:\Program Files\Tool`,
		expandForSystem(`%TOOL_BIN%;%Mine%;%A%;%TOOL_HOME%`, vars))
}

// The volume a path is on is read from the nearest folder that exists, so
// the gate can tell a drive's own volume from one mounted in a folder.
func TestWindowsFindsTheVolumeAPathIsOn(t *testing.T) {
	dir := t.TempDir()
	mount, err := volumeMount(filepath.Join(dir, "run", "demo"))
	require.NoError(t, err)
	assert.Equal(t, strings.ToUpper(filepath.VolumeName(dir))+`\`, strings.ToUpper(mount))
}
