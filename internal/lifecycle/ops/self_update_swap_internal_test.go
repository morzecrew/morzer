package ops

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

// swapFixture is a running manager and a staged one beside it.
func swapFixture(t *testing.T) (staged, path string) {
	t.Helper()
	dir := t.TempDir()
	staged, path = filepath.Join(dir, ".morzer.self-update.1"), filepath.Join(dir, "morzer.exe")
	require.NoError(t, os.WriteFile(path, []byte("old"), 0o600))
	require.NoError(t, os.WriteFile(staged, []byte("new"), 0o600))
	return staged, path
}

func content(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

// failRename makes the nth rename a swap makes fail, counting from 1.
func failRename(t *testing.T, nth ...int) {
	t.Helper()
	calls := 0
	renameManager = func(from, to string) error {
		calls++
		for _, n := range nth {
			if calls == n {
				return errors.New("sharing violation")
			}
		}
		return atomicfs.Rename(from, to)
	}
	t.Cleanup(func() { renameManager = atomicfs.Rename })
}

// Windows renames the running binary aside and the staged one in, and the
// next start removes the one aside (RFC 0079 decision 8).
func TestWindowsSwapsTheManagerWithTwoRenames(t *testing.T) {
	staged, path := swapFixture(t)
	require.NoError(t, os.WriteFile(path+".old", []byte("older"), 0o600))
	d := &Deps{Platform: "windows"}

	kept, err := d.swapManager(staged, path)
	require.NoError(t, err)
	assert.False(t, kept)
	assert.Equal(t, "new", content(t, path))
	assert.Equal(t, "old", content(t, path+".old"), "the one replaced is not the one aside")
	assert.NoFileExists(t, staged)
}

// A failed second rename puts the old binary back at its path, so it still
// runs (decision 8).
func TestWindowsUndoesAFailedSwap(t *testing.T) {
	staged, path := swapFixture(t)
	failRename(t, 2)

	kept, err := (&Deps{Platform: "windows"}).swapManager(staged, path)
	require.Error(t, err)
	assert.False(t, kept)
	assert.Contains(t, err.Error(), "the one it replaced is back in place")
	assert.Equal(t, "old", content(t, path))
	assert.NoFileExists(t, path+".old")
}

// An undo that fails too leaves both binaries and names both remedies
// (decision 26).
func TestWindowsNamesBothRemediesWhenTheUndoFails(t *testing.T) {
	staged, path := swapFixture(t)
	failRename(t, 2, 3)

	kept, err := (&Deps{Platform: "windows"}).swapManager(staged, path)
	require.Error(t, err)
	assert.True(t, kept, "the staged binary is one of the two remedies")
	assert.Contains(t, err.Error(), "cannot put the old one back from "+path+".old either")
	hint := domain.AsError(err).Hint
	assert.Contains(t, hint, "no task can start the manager until a binary is back at "+path)
	assert.Contains(t, hint, "rename "+path+".old to morzer.exe, or run install.ps1 again with -Dir "+domain.PowerShellQuote(filepath.Dir(path)))
	assert.Contains(t, hint, staged)
	assert.NoFileExists(t, path)
	assert.Equal(t, "old", content(t, path+".old"))
	assert.Equal(t, "new", content(t, staged))

	// install.ps1 writes morzer.exe alone, so it puts back no other name.
	staged, path = swapFixture(t)
	other := filepath.Join(filepath.Dir(path), "morzer-1.exe")
	require.NoError(t, os.Rename(path, other))
	failRename(t, 2, 3)
	_, err = (&Deps{Platform: "windows"}).swapManager(staged, other)
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "rename "+other+".old to morzer-1.exe. The new binary is "+staged)
}

// Something aside that cannot be removed and is not held, a folder with
// something in it here, is no running manager to wait for, and the swap
// refuses before it renames anything. A running one is waited for: the
// Windows tests hold one.
func TestWindowsRefusesAnAsideNoManagerHolds(t *testing.T) {
	staged, path := swapFixture(t)
	require.NoError(t, os.MkdirAll(filepath.Join(path+".old", "held"), 0o700))

	_, err := (&Deps{Platform: "windows"}).swapManager(staged, path)
	require.ErrorIs(t, err, domain.ErrInternal)
	assert.Contains(t, err.Error(), "cannot remove "+path+".old")
	assert.Contains(t, domain.AsError(err).Hint, "check what "+path+".old is")
	assert.Equal(t, "old", content(t, path))
	assert.Equal(t, "new", content(t, staged))
}

// Linux and a Mac replace the binary with one rename, and leave nothing aside.
func TestUnixSwapsTheManagerWithOneRename(t *testing.T) {
	staged, path := swapFixture(t)

	kept, err := (&Deps{Platform: "linux"}).swapManager(staged, path)
	require.NoError(t, err)
	assert.False(t, kept)
	assert.Equal(t, "new", content(t, path))
	assert.NoFileExists(t, path+".old")
}

// Going back is install.ps1 on Windows, run as administrator, and install.sh
// elsewhere; each names the version and the folder.
func TestGoingBackNamesThePlatformsInstaller(t *testing.T) {
	v := domain.MustParseVersion("1.2.0")
	windows := &Deps{Platform: "windows"}
	assert.Equal(t, `moving back is a re-run of install.ps1 with -Version 1.2.0 -Dir 'C:\Program Files\morzer', from a terminal opened with Run as administrator`,
		windows.reinstallManager(v, `C:\Program Files\morzer`, "morzer.exe"))
	// PowerShell writes an apostrophe twice inside single quotes; a POSIX
	// shell's '\'' does not parse there.
	assert.Contains(t, windows.reinstallManager(v, `C:\Tools\O'Brien\morzer`, "morzer.exe"),
		`-Dir 'C:\Tools\O''Brien\morzer',`)
	// install.ps1 writes morzer.exe alone, into a folder with no ; or %.
	for _, at := range [][2]string{{`C:\Tools`, "morzer-dev.exe"}, {`C:\Tools;x`, "morzer.exe"}, {`C:\%T%`, "morzer.exe"}} {
		assert.Equal(t, "moving back is putting release 1.2.0's morzer.exe in "+at[0]+" as "+at[1]+" by hand, from a "+
			"terminal opened with Run as administrator; install.ps1 writes morzer.exe, into a folder with no ; or %",
			windows.reinstallManager(v, at[0], at[1]))
	}
	assert.Equal(t, "moving back is a re-run of install.sh with --version 1.2.0 --dir /usr/local/bin",
		(&Deps{Platform: "linux"}).reinstallManager(v, "/usr/local/bin", "morzer"))
}
