package cli

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

const (
	standInRole = "MORZER_WINDOWS_STAND_IN"
	standInDir  = "MORZER_WINDOWS_STAND_IN_DIR"
)

// A run the console started goes on when the console's window closes, which
// ends every process attached to that console.
func TestARunOutlivesItsConsoleOnWindows(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(standInRole, "console")
	t.Setenv(standInDir, dir)

	var inR, inW, outR, outW windows.Handle
	require.NoError(t, windows.CreatePipe(&inR, &inW, nil, 0))
	require.NoError(t, windows.CreatePipe(&outR, &outW, nil, 0))
	out := os.NewFile(uintptr(outR), "console output")
	t.Cleanup(func() { _ = out.Close(); _ = windows.CloseHandle(inW) })
	var console windows.Handle
	require.NoError(t, windows.CreatePseudoConsole(windows.Coord{X: 80, Y: 25}, inR, outW, 0, &console))
	_ = windows.CloseHandle(inR)
	_ = windows.CloseHandle(outW)
	go func() { _, _ = io.Copy(io.Discard, out) }()

	attrs, err := windows.NewProcThreadAttributeList(1)
	require.NoError(t, err)
	defer attrs.Delete()
	// The attribute's value is the console handle itself, not a pointer to it.
	value := *(*unsafe.Pointer)(unsafe.Pointer(&console)) //nolint:gosec // as above
	require.NoError(t, attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, value, unsafe.Sizeof(console)))
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	self, err := os.Executable()
	require.NoError(t, err)
	line, err := windows.UTF16PtrFromString(windows.EscapeArg(self) + " -test.run=^TestWindowsRunStandIn$")
	require.NoError(t, err)
	var pi windows.ProcessInformation
	require.NoError(t, windows.CreateProcess(nil, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, nil, &si.StartupInfo, &pi))
	defer func() { _ = windows.CloseHandle(pi.Process); _ = windows.CloseHandle(pi.Thread) }()

	// Waited for from the run itself: Go drops a console's events that come
	// while a process is still in package init, so a run closed on before it
	// got that far would outlive its console whatever it was started with.
	require.Eventually(t, func() bool { return exists(filepath.Join(dir, "running")) }, 10*time.Second, 20*time.Millisecond,
		"the console never started its run")
	windows.ClosePseudoConsole(console)
	ev, err := windows.WaitForSingleObject(pi.Process, 5000)
	require.NoError(t, err)
	require.Equal(t, uint32(windows.WAIT_OBJECT_0), ev, "the console outlived its window: the case closed nothing")
	// The run waits for this before it finishes, so it cannot have finished
	// before its console closed, however slowly this test ran. Written once a
	// run still attached to the console has had time to be ended with it: a
	// pause that only makes the test slower, never wrong.
	time.Sleep(2 * time.Second)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "release"), nil, 0o600))
	require.Eventually(t, func() bool { return exists(filepath.Join(dir, "done")) }, 10*time.Second, 50*time.Millisecond,
		"the run ended with its console")
}

// TestWindowsRunStandIn is the console, then the run it detaches, when the
// test above starts it.
func TestWindowsRunStandIn(t *testing.T) {
	dir := os.Getenv(standInDir)
	switch os.Getenv(standInRole) {
	case "console":
		run := exec.Command(os.Args[0], "-test.run=^TestWindowsRunStandIn$")
		run.Env = append(os.Environ(), standInRole+"=run")
		detach(run)
		require.NoError(t, run.Start())
		time.Sleep(time.Hour)
	case "run":
		require.NoError(t, os.WriteFile(filepath.Join(dir, "running"), nil, 0o600))
		// Bounded: a test that failed before it released the run must not
		// leave it waiting for good.
		require.Eventually(t, func() bool { return exists(filepath.Join(dir, "release")) },
			time.Minute, 20*time.Millisecond, "the test never released the run")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "done"), nil, 0o600))
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
