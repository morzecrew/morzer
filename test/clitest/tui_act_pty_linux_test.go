package clitest_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/lock"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/clitest"
)

// The whole of §5.8's flow, at a terminal: an action chosen, reviewed with
// the command's own dry run, confirmed, handed the terminal, and the console
// back and read again. The command it ran is journalled as the same command
// typed (T13, T14).
func TestTheConsoleHandsAnActionToItsCommandAndComesBack(t *testing.T) {
	r := clitest.NewInstalled(t)
	t.Setenv(asMorzer, "1")
	c := openConsole(t, r.Root, "--product", "demo")
	c.waitFor(t, "ctrl+p commands")

	c.press(t, "\x10") // ctrl+p
	// The cursor's row spelled out below the list: the renderer redraws
	// only the cells that change as the commands land above the reads, so
	// the row itself is never written whole.
	c.waitForNew(t, "takes a backup of the installation")
	c.press(t, "\r")
	c.waitForNew(t, "y runs it, with the terminal")

	c.press(t, "y")
	c.waitForNew(t, "--product=demo backup\r\n", "Press Enter to return to the console.")
	time.Sleep(300 * time.Millisecond)
	c.mu.Lock()
	handed := c.out.String()[c.pressed:]
	c.mu.Unlock()
	assert.Equal(t, 1, strings.Count(handed, "\x1b[?1049l"), "the console waits for Enter before it comes back")
	assert.NotContains(t, handed, "\x1b[?1049h", "the console waits for Enter before it comes back")
	c.press(t, "\r")
	c.waitForNew(t, "backup finished")
	c.press(t, "5")
	out := c.quit(t)
	assert.NotContains(t, out, "--force")

	r.Run("backup").ExitCode(0)
	delegated, typed := backupRecords(t, r)
	assert.Equal(t, typed, delegated, "the delegated backup is journalled as the one typed")
}

// The command, not the console, holds the gate. A lock taken after the review
// voids it; one already held when it was reviewed passes the dry run, which
// takes no lock, and the command itself refuses it (T13).
func TestTheConsolesCommandStillRefusesWhatItWouldTyped(t *testing.T) {
	r := clitest.NewInstalled(t)
	t.Setenv(asMorzer, "1")
	c := openConsole(t, r.Root, "--product", "demo")
	c.waitFor(t, "ctrl+p commands")

	c.press(t, "\x10") // ctrl+p
	c.waitForNew(t, "takes a backup of the installation")
	c.press(t, "\r")
	c.waitForNew(t, "y runs it, with the terminal")
	release, err := lock.New(domain.PathsUnder(r.Root, "demo").LockDir()).Acquire(context.Background(), "deployment",
		ports.LockOptions{Owner: ports.LockOwner{PID: os.Getpid(), OperationID: "op-held", Type: "update"}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = release() })
	c.press(t, "y")
	c.waitForNew(t, "not run: its lock changed since the review")

	c.press(t, "\x10") // ctrl+p
	c.waitForNew(t, "takes a backup of the installation")
	c.press(t, "\r")
	c.waitForNew(t, "y runs it, with the terminal")
	c.press(t, "y")
	c.waitForNew(t, "the deployment lock is held by update operation op-held", "Press Enter to return to the console.")
	c.press(t, "\r")
	c.waitForNew(t, "backup exited with status 4")
	c.quit(t)
	delegated, _ := backupRecords(t, r)
	assert.Empty(t, delegated, "a refused backup journals nothing")
}

// backupRecords are the journal's backup records, without what differs from
// one run to the next, oldest first, split into the first and the rest.
func backupRecords(t *testing.T, r *clitest.Runner) (first, rest []map[string]any) {
	t.Helper()
	data, err := os.ReadFile(r.Path("var", "lib", "demo", "manager", "operations.jsonl"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	require.NoError(t, err)
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var rec map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &rec))
		if rec["type"] != "backup" || rec["status"] != "succeeded" {
			continue
		}
		for _, k := range []string{"id", "started_at", "finished_at", "pid", "duration_ms"} {
			delete(rec, k)
		}
		steps, _ := rec["steps"].([]any)
		for _, s := range steps {
			step, ok := s.(map[string]any)
			require.True(t, ok)
			delete(step, "duration_ms")
		}
		records = append(records, rec)
	}
	if len(records) == 0 {
		return nil, nil
	}
	return records[:1], records[1:]
}

// Under a terminal that is the console's controlling terminal, as an
// operator's is: Ctrl+C during a hand-over reaches the command, which ends as
// interrupted, and not the console, which comes back, says the command failed,
// and quits on q with its own exit (T14).
func TestCtrlCDuringAHandOverEndsTheCommandAndNotTheConsole(t *testing.T) {
	r, hook := installedWithAWaitingBackup(t)
	c := startConsoleProcess(t, r.Root, "--product", "demo")
	c.waitFor(t, "ctrl+p commands")
	c.press(t, "\x10") // ctrl+p
	c.waitForNew(t, "takes a backup of the installation")
	c.press(t, "\r")
	c.waitForNew(t, "y runs it, with the terminal")
	c.press(t, "y")
	c.waitForNew(t, "backup hook waiting")

	c.press(t, "\x03")
	c.waitForNew(t, "Press Enter to return to the console.")
	assert.NoFileExists(t, hook+".done", "the hook ran to its end")
	c.press(t, "\r")
	c.waitForNew(t, "backup exited with status 130")
	// Still running: the help is drawn by the update loop, which a console
	// ended by the interrupt no longer has.
	c.press(t, "?")
	c.waitForNew(t, "the tabs")
	c.press(t, "q")
	assert.Equal(t, 0, c.exit(t), "the console's exit is its session's, not the command's")
	_, typed := backupRecords(t, r)
	assert.Empty(t, typed)
}

// The command above draws its progress in raw mode, so the terminal's Ctrl+C
// reaches it as a key and never signals the console. A command that has not
// taken raw mode, or one still starting, leaves the terminal to send SIGINT to
// the whole process group, the console's included: the command ends as
// interrupted, and the console, whose context is cut from the root's, comes
// back (§5.8).
func TestAnInterruptToTheGroupEndsTheCommandAndNotTheConsole(t *testing.T) {
	r, _ := installedWithAWaitingBackup(t)
	c := startConsoleProcess(t, r.Root, "--product", "demo")
	c.waitFor(t, "ctrl+p commands")
	c.press(t, "\x10") // ctrl+p
	c.waitForNew(t, "takes a backup of the installation")
	c.press(t, "\r")
	c.waitForNew(t, "y runs it, with the terminal")
	c.press(t, "y")
	c.waitForNew(t, "backup hook waiting")

	require.NoError(t, syscall.Kill(-c.pid, syscall.SIGINT))
	c.waitForNew(t, "Press Enter to return to the console.")
	c.press(t, "\r")
	c.waitForNew(t, "backup exited with status 130")
	c.press(t, "?")
	c.waitForNew(t, "the tabs")
	c.press(t, "q")
	assert.Equal(t, 0, c.exit(t))
}

// A terminal lost during a hand-over takes the console and the command with
// it, as it would the command typed (T14).
func TestALostTerminalDuringAHandOverLeavesNoConsoleOrCommand(t *testing.T) {
	r, _ := installedWithAWaitingBackup(t)
	c := startConsoleProcess(t, r.Root, "--product", "demo")
	c.waitFor(t, "ctrl+p commands")
	c.press(t, "\x10") // ctrl+p
	c.waitForNew(t, "takes a backup of the installation")
	c.press(t, "\r")
	c.waitForNew(t, "y runs it, with the terminal")
	c.press(t, "y")
	c.waitForNew(t, "backup hook waiting")

	children := childrenOf(t, c.pid)
	require.Len(t, children, 1, "the command runs as the console's child")
	require.NoError(t, c.master.Close())
	assert.NotEqual(t, 0, c.exit(t), "the console ended with its terminal")
	assert.Eventually(t, func() bool { return !alive(children[0]) }, 10*time.Second, 50*time.Millisecond,
		"the command outlived the terminal it was given")
}

// installedWithAWaitingBackup is an installation whose backup hook waits until
// it is interrupted. It says so, and marks a run it was let finish.
func installedWithAWaitingBackup(t *testing.T) (*clitest.Runner, string) {
	t.Helper()
	r := clitest.New(t)
	hook := filepath.Join(r.Bundle, "hooks", "backup")
	mark := r.Path("hook")
	script := "#!/bin/sh\necho backup hook waiting\n" +
		"trap 'kill $!; exit 130' INT TERM HUP\nsleep 20 & wait\ntouch '" + mark + ".done'\n"
	require.NoError(t, os.WriteFile(hook, []byte(script), 0o755)) //nolint:gosec // a hook
	r.Run("init", "--release", r.Bundle, "--profile", "embedded", "--domain", "demo.example",
		"--no-recovery-recipient", "--install-units=false").ExitCode(0)
	return r, mark
}

// startConsoleProcess is openConsole in a process of its own, in a session
// whose controlling terminal is the pty, so the terminal's Ctrl+C and hangup
// are delivered as they are to an operator's console.
func startConsoleProcess(t *testing.T, root string, args ...string) *consoleRun {
	t.Helper()
	master, slave := openPTY(t)
	require.NoError(t, unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 60, Col: 120}))
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("CI", "")
	t.Setenv("COLUMNS", "")
	t.Setenv("INVOCATION_ID", "") // restored when the test ends
	require.NoError(t, os.Unsetenv("INVOCATION_ID"))
	t.Setenv(asMorzer, "1")

	cmd := exec.Command(os.Args[0], append(append([]string{"--root", root}, args...), "tui")...) //nolint:gosec // this test binary
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	require.NoError(t, cmd.Start())
	_ = slave.Close()

	c := &consoleRun{master: master, done: make(chan int, 1), pid: cmd.Process.Pid}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			c.mu.Lock()
			c.out.Write(buf[:n])
			c.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	go func() {
		_ = cmd.Wait()
		c.done <- cmd.ProcessState.ExitCode()
	}()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return c
}

func childrenOf(t *testing.T, pid int) []int {
	t.Helper()
	// Each thread lists the children it started, and Go starts one from
	// whichever thread it is on.
	tasks, err := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/children", pid))
	require.NoError(t, err)
	var out []int
	for _, task := range tasks {
		data, err := os.ReadFile(task)
		require.NoError(t, err)
		for _, f := range strings.Fields(string(data)) {
			n, err := strconv.Atoi(f)
			require.NoError(t, err)
			out = append(out, n)
		}
	}
	return out
}

func alive(pid int) bool {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	// A zombie has ended; only its parent's wait is left.
	return err == nil && !strings.Contains(string(data), ") Z ")
}
