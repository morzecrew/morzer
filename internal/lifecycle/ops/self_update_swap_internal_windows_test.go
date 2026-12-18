package ops

import (
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/morzecrew/morzer/internal/domain"
)

// TestWindowsSwapHelperSleeps is the running manager the swap below works
// under: this test binary, copied, run with the variable set.
func TestWindowsSwapHelperSleeps(t *testing.T) {
	if os.Getenv("MORZER_SWAP_HELPER") != "sleep" {
		t.Skip("run by TestWindowsSwapsARunningManager")
	}
	time.Sleep(time.Minute)
}

func copyExe(t *testing.T, to string) {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	in, err := os.Open(self) //nolint:gosec // this test binary
	require.NoError(t, err)
	defer func() { _ = in.Close() }()
	out, err := os.Create(to) //nolint:gosec // under t.TempDir()
	require.NoError(t, err)
	_, err = io.Copy(out, in)
	require.NoError(t, err)
	require.NoError(t, out.Close())
}

// Windows renames a running manager aside and puts the new one at its path,
// a staged binary with no .exe runs by its name, and the one aside is
// removed once it ends, not before (RFC 0079 decision 8, §6).
func TestWindowsSwapsARunningManager(t *testing.T) {
	dir := t.TempDir()
	path, staged := filepath.Join(dir, "morzer.exe"), filepath.Join(dir, ".morzer.self-update.1")
	copyExe(t, path)
	copyExe(t, staged)
	require.NoError(t, osexec.Command(staged, "-test.run=^$").Run(), "the staged binary does not run by its name") //nolint:gosec // a copy of this test binary

	running := osexec.Command(path, "-test.run=^TestWindowsSwapHelperSleeps$") //nolint:gosec // a copy of this test binary
	running.Env = append(os.Environ(), "MORZER_SWAP_HELPER=sleep")
	require.NoError(t, running.Start())
	ended := false
	end := func() {
		if !ended {
			_ = running.Process.Kill()
			_ = running.Wait()
			ended = true
		}
	}
	t.Cleanup(end)

	d := &Deps{Platform: "windows"}
	_, err := d.swapManager(staged, path)
	require.NoError(t, err)
	require.NoError(t, osexec.Command(path, "-test.run=^$").Run(), "the new manager does not run at the path") //nolint:gosec // a copy of this test binary

	require.Error(t, os.Remove(path+".old"), "a running manager aside was removed")
	copyExe(t, staged)
	_, err = d.swapManager(staged, path)
	require.ErrorIs(t, err, domain.ErrLocked, "a second swap went ahead while the one aside still ran")

	end()
	// The loader lets go of the image a moment after the process ends.
	require.Eventually(t, func() bool { return os.Remove(path+".old") == nil }, 10*time.Second, 100*time.Millisecond)
}

// A manager aside that something holds open without sharing its deletion, as
// a scanner can, is waited for as a running one is.
func TestWindowsWaitsForAManagerAsideHeldOpen(t *testing.T) {
	staged, path := swapFixture(t)
	require.NoError(t, os.WriteFile(path+".old", []byte("older"), 0o600))
	held, err := os.Open(path + ".old")
	require.NoError(t, err)
	t.Cleanup(func() { _ = held.Close() })

	_, err = (&Deps{Platform: "windows"}).swapManager(staged, path)
	require.ErrorIs(t, err, domain.ErrLocked)
	assert.Contains(t, domain.AsError(err).Hint, "or something holds it open")
	assert.Equal(t, "old", content(t, path))
}

// A second rename that really fails, here because something holds the new
// binary open without sharing its deletion as a scanner can, leaves the old
// manager at its path, the same file, and it runs (§6).
func TestWindowsUndoesASwapWhoseNewBinaryIsHeld(t *testing.T) {
	dir := t.TempDir()
	path, staged := filepath.Join(dir, "morzer.exe"), filepath.Join(dir, ".morzer.self-update.1")
	copyExe(t, path)
	copyExe(t, staged)
	before, err := os.Stat(path)
	require.NoError(t, err)

	name, err := windows.UTF16PtrFromString(staged)
	require.NoError(t, err)
	held, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	require.NoError(t, err)
	defer func() { _ = windows.CloseHandle(held) }()

	kept, err := (&Deps{Platform: "windows"}).swapManager(staged, path)
	require.ErrorContains(t, err, "the one it replaced is back in place")
	assert.False(t, kept)
	after, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "another file is at the path")
	assert.NoFileExists(t, path+".old")
	require.NoError(t, osexec.Command(path, "-test.run=^$").Run(), "the manager put back does not run") //nolint:gosec // a copy of this test binary
}
