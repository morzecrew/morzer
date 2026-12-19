package cli

import (
	"context"
	"io/fs"
	"os"
	osexec "os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/morzecrew/morzer/internal/adapters/supervisor/systemd"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// A tree under --root gets no scheduled task, even run as administrator;
// the machine's tree does.
func TestWindowsRegistersTasksOnlyForTheMachinesTree(t *testing.T) {
	if !tokenElevated() {
		t.Skip("registering a task that runs as SYSTEM needs an elevated token")
	}
	ctx := context.Background()
	assert.True(t, newSupervisor(exec.New(), domain.DefaultPaths("demo")).Available(ctx))
	assert.False(t, newSupervisor(exec.New(), domain.PathsUnder(t.TempDir(), "demo")).Available(ctx))
}

// Windows offers its native runtime beside the incumbent, which secrets ask
// for their readers (RFC 0074 row 6).
func TestWindowsOffersItsNativeRuntime(t *testing.T) {
	runtimes := hostRuntimes(nil, nil, nil, 0, domain.PathsUnder(t.TempDir(), "demo"), nil)
	require.Len(t, runtimes, 1)
	assert.Equal(t, "scm", runtimes[0].Name())
	assert.Implements(t, (*ports.SecretAccounts)(nil), runtimes[0])
}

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

	// With no tree there is no installation to lock, so the binary can
	// be updated before init; still only by an administrator.
	require.NoError(t, guardTree("morzer self-update", root, true))
	assert.NoDirExists(t, root, "self-update makes no tree")
	require.Error(t, guardTree("morzer self-update", root, false))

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
	machine, read := machinePath()
	require.True(t, read)
	require.NotEmpty(t, machine)
	t.Setenv("PATH", `C:\Users\someone\bin;`+machine)

	searchAsSystemDoes()
	searchAsSystemDoes()

	assert.Equal(t, filepath.Dir(exe)+";"+machine, os.Getenv("PATH"))
	assert.NotContains(t, os.Getenv("PATH"), `C:\Users\someone\bin`)
}

// A tool in the folder a command is typed in is not found: Windows searches
// that folder before PATH, and Go refuses what it finds there, so a sops.exe
// downloaded into it hid the one beside morzer.exe.
func TestWindowsSearchesNotTheCurrentDirectory(t *testing.T) {
	t.Setenv("PATH", os.Getenv("PATH"))
	t.Setenv("NoDefaultCurrentDirectoryInExePath", "")
	require.NoError(t, os.Unsetenv("NoDefaultCurrentDirectoryInExePath"))
	here, there := t.TempDir(), t.TempDir()
	for _, dir := range []string{here, there} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "mzc-tool.exe"), nil, 0o755))
	}
	t.Chdir(here)

	searchAsSystemDoes()
	t.Setenv("PATH", there+";"+os.Getenv("PATH"))

	found, err := osexec.LookPath("mzc-tool")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(there, "mzc-tool.exe"), found)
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
	name, err := windows.UTF16PtrFromString(dir)
	require.NoError(t, err)
	buf := make([]uint16, windows.MAX_PATH)
	require.NoError(t, windows.GetVolumePathName(name, &buf[0], uint32(len(buf))))

	mount, err := volumeMount(filepath.Join(dir, "run", "demo"))
	require.NoError(t, err)
	assert.Equal(t, windows.UTF16ToString(buf), mount)
}

// A machine PATH that was read and expanded to nothing is not one that could
// not be read: the administrator's own PATH does not stand in for it.
func TestWindowsKeepsAnEmptyMachinePath(t *testing.T) {
	assert.Equal(t, `C:\morzer`, systemPath(`C:\morzer`, "", true, `C:\Users\me\bin`))
	assert.Equal(t, `C:\morzer;C:\Users\me\bin`, systemPath(`C:\morzer`, "", false, `C:\Users\me\bin`))
	assert.Equal(t, `C:\morzer;C:\Windows`, systemPath(`C:\morzer`, `c:\MORZER;C:\Windows;`, true, ""))
}

// A quoted entry holding the separator stays one entry through the
// expansion and the join, as Windows reads it.
func TestWindowsKeepsAQuotedPathEntryWhole(t *testing.T) {
	machine := expandForSystem(`"C:\Tools;Legacy\bin";%SystemRoot%`, map[string]string{"SYSTEMROOT": `C:\Windows`})
	assert.Equal(t, `"C:\Tools;Legacy\bin";C:\Windows`, machine)
	// Left out whole when it names a per-user variable, not cut at its separator.
	assert.Equal(t, `C:\bin`, expandForSystem(`"%USERPROFILE%\Tools;Legacy";C:\bin`, nil))
	path := systemPath(`C:\morzer`, machine, true, "")
	assert.Equal(t, []string{`C:\morzer`, `C:\Tools;Legacy\bin`, `C:\Windows`}, filepath.SplitList(path))
}

// The lookup climbs only past folders that do not exist yet: any other error
// fails it, since what it could not read may be another volume's mount point.
// A name Windows refuses stands in for such an error; one denied by its access
// list does not, as every account may traverse a folder it cannot read.
func TestWindowsClimbsOnlyPastWhatIsNotThere(t *testing.T) {
	_, err := volumeMount(filepath.Join(t.TempDir(), "bad?name", "run"))
	require.Error(t, err)
	assert.NotErrorIs(t, err, fs.ErrNotExist)
}

// Every start removes the binary the last self-update moved aside, once no
// manager runs it (RFC 0079 decision 8): Windows renames a running morzer.exe
// but never removes it, so the update leaves it behind.
func TestWindowsStartRemovesTheManagerTheLastUpdateMovedAside(t *testing.T) {
	old := systemd.ManagerPath() + ".old"
	require.NoError(t, os.WriteFile(old, []byte("the manager before the update"), 0o600))
	t.Cleanup(func() { _ = os.Remove(old) })

	Execute(context.Background(), BuildInfo{Version: "1.2.3"}, []string{"version"})
	assert.NoFileExists(t, old)
}
