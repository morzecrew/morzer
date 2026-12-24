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

// reviewPassed is said of a review only once its dry run passed: until then y
// runs nothing.
const reviewPassed = "Nothing has run yet."

// The whole flow at a terminal (spec 0085 §5.4): an action chosen, reviewed
// with the command's own dry run, confirmed, and run in place, its steps drawn
// in the console, which keeps the terminal. The command it ran is journalled
// as the same command typed.
func TestTheConsoleRunsAnActionInPlaceAsTyped(t *testing.T) {
	r := clitest.NewInstalled(t)
	t.Setenv(asMorzer, "1")
	c := openConsole(t, r.Root, "--product", "demo")
	c.waitFor(t, "ctrl+p commands")

	c.press(t, "\x10") // ctrl+p
	// What the cursor's row does, in the detail: the renderer redraws only
	// the cells that change as the commands land above the reads, so the row
	// itself is never written whole.
	c.waitForNew(t, "Takes a backup of the installation")
	c.press(t, "\r")
	c.waitForNew(t, reviewPassed)

	c.press(t, "y")
	// Where it was asked for, with nothing to close (spec 0088 row 3).
	c.waitForNew(t, "Backed up in")
	c.mu.Lock()
	ran := c.out.String()[c.pressed:]
	c.mu.Unlock()
	assert.NotContains(t, ran, "\x1b[?1049l", "the console keeps the terminal")
	assert.NotContains(t, ran, "Close")

	// One key verifies it, on its row, and the place stays (spec 0088 rows 3 and 10).
	c.press(t, "/backup\r")
	c.waitForNew(t, "Verify")
	c.press(t, "v")
	c.waitForNew(t, "Verified in")
	out := c.quit(t)
	assert.NotContains(t, out, "--force")

	r.Run("backup").ExitCode(0)
	delegated, typed := backupRecords(t, r)
	assert.Equal(t, typed, delegated, "the backup run in place is journalled as the one typed")
}

// The command, not the console, holds the gate. A lock taken after the review
// voids it; one already held when it was reviewed passes the dry run, which
// takes no lock, and the command itself refuses it, which its place says.
func TestTheConsolesCommandStillRefusesWhatItWouldTyped(t *testing.T) {
	r := clitest.NewInstalled(t)
	t.Setenv(asMorzer, "1")
	c := openConsole(t, r.Root, "--product", "demo")
	c.waitFor(t, "ctrl+p commands")

	c.press(t, "\x10") // ctrl+p
	c.waitForNew(t, "Takes a backup of the installation")
	c.press(t, "\r")
	c.waitForNew(t, reviewPassed)
	release, err := lock.New(domain.PathsUnder(r.Root, "demo").LockDir()).Acquire(context.Background(), "deployment",
		ports.LockOptions{Owner: ports.LockOwner{PID: os.Getpid(), OperationID: "op-held", Type: "update"}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = release() })
	c.press(t, "y")
	c.waitForNew(t, "not run: its lock changed since the review")

	c.press(t, "\x10") // ctrl+p
	c.waitForNew(t, "Takes a backup of the installation")
	c.press(t, "\r")
	c.waitForNew(t, reviewPassed)
	c.press(t, "y")
	c.waitForNew(t, "failed after", "the deployment lock is held")
	c.press(t, "\x1b")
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
// operator's is: Ctrl+C while a command runs asks first, and the command goes
// on (spec 0085 rows 19 and 60); left running, it outlives the console, which
// quits with its own exit.
func TestCtrlCDuringARunAsksAndTheCommandGoesOn(t *testing.T) {
	r, hook := installedWithAWaitingBackup(t)
	c := startConsoleProcess(t, r.Root, "--product", "demo")
	child := running(t, c)

	c.press(t, "\x03")
	c.waitForNew(t, "Quit while it runs?", "Leave it running")
	c.press(t, "\x1b")
	assert.True(t, alive(child), "the question signals nothing")
	c.press(t, "\x03")
	c.waitForNew(t, "Quit while it runs?")
	c.press(t, "q")
	assert.Equal(t, 0, c.exit(t), "the console's exit is its session's, not the command's")
	assert.True(t, alive(child), "the command outlives the console")
	assert.NoFileExists(t, hook+".done", "the hook is still waiting")
}

// A SIGINT to the console's process group, the terminal's Ctrl+C where the
// console is not reading keys, ends the console and not the command: the
// command runs in a process group of its own (spec 0085 row 18).
func TestAnInterruptToTheConsolesGroupLeavesTheCommand(t *testing.T) {
	r, _ := installedWithAWaitingBackup(t)
	c := startConsoleProcess(t, r.Root, "--product", "demo")
	child := running(t, c)

	require.NoError(t, syscall.Kill(-c.pid, syscall.SIGINT))
	c.exit(t)
	assert.True(t, alive(child), "the interrupt did not reach the command")
}

// A terminal lost while a command runs ends the console and not the command,
// which goes on in its own process group (spec 0085 row 18).
func TestALostTerminalEndsTheConsoleAndNotTheCommand(t *testing.T) {
	r, _ := installedWithAWaitingBackup(t)
	c := startConsoleProcess(t, r.Root, "--product", "demo")
	child := running(t, c)

	require.NoError(t, c.master.Close())
	assert.NotEqual(t, 0, c.exit(t), "the console ended with its terminal")
	time.Sleep(300 * time.Millisecond)
	assert.True(t, alive(child), "the command outlived the terminal")
}

// running starts the backup from the console and waits until it runs: the
// console's one child, the command, waiting in its hook. The command is ended
// with the test, by the interrupt its hook waits for.
func running(t *testing.T, c *consoleRun) int {
	t.Helper()
	c.waitFor(t, "ctrl+p commands")
	c.press(t, "\x10") // ctrl+p
	c.waitForNew(t, "Takes a backup of the installation")
	c.press(t, "\r")
	c.waitForNew(t, reviewPassed)
	c.press(t, "y")
	c.waitForNew(t, "Backing up")
	var children []int
	require.Eventually(t, func() bool { children = childrenOf(t, c.pid); return len(children) == 1 },
		10*time.Second, 50*time.Millisecond, "the command runs as the console's child")
	child := children[0]
	t.Cleanup(func() {
		_ = syscall.Kill(-child, syscall.SIGINT)
		assert.Eventually(t, func() bool { return !alive(child) }, 10*time.Second, 50*time.Millisecond, "the command ended")
	})
	return child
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

// A value changed in its row at a terminal (spec 0087 rows 20 to 26): a port typed, one
// out of range refused where it was typed, a setting chosen, and one reset. Each is
// reviewed by the command's own dry run, runs as the command typed, and is recorded.
func TestTheConsoleChangesAValueInItsRow(t *testing.T) {
	r := clitest.NewInstalled(t)
	t.Setenv(asMorzer, "1")
	c := openConsole(t, r.Root, "--product", "demo")
	c.waitFor(t, "ctrl+p commands")
	value := func(name string) string { return strings.TrimSpace(r.Run("config", "get", name).ExitCode(0).Stdout) }
	require.Equal(t, "18080", value("http_port"))

	c.press(t, "7")
	c.waitForNew(t, "Release parameters", "18080")
	c.press(t, "/http_port\r")
	c.press(t, "\r")
	c.waitForNew(t, "a port, 1 to 65535", "Review")
	c.press(t, "0") // 180800
	c.press(t, "\r")
	c.waitForNew(t, "180800 is not a port")
	require.Equal(t, "18080", value("http_port"))
	c.press(t, "\x7f")
	c.press(t, "1") // 180801, then back to 18081
	c.press(t, "\x7f")
	c.press(t, "\x7f")
	c.press(t, "1")
	c.press(t, "\r")
	c.waitForNew(t, "18080 → 18081", "Change now")
	require.Equal(t, "18080", value("http_port"), "nothing is changed by its review")
	c.press(t, "\r")
	c.waitForNew(t, "succeeded", "Close")
	require.Equal(t, "18081", value("http_port"))
	c.press(t, "\r")

	c.press(t, "/update.check\r")
	c.press(t, "\r")
	c.waitForNew(t, "Off, in use")
	c.press(t, "\r")
	c.waitForNew(t, "off → on", "No service is touched.")
	c.press(t, "\r")
	c.waitForNew(t, "set here", "Reset to off")
	require.Equal(t, "true", value("update.check"))
	c.press(t, "x")
	c.waitForNew(t, "on → off", "Reset now")
	c.press(t, "\r")
	require.Eventually(t, func() bool { return value("update.check") == "false" }, 10*time.Second, 50*time.Millisecond)
	c.waitForNew(t, "✓")
	c.quit(t)
}

// A value of many lines edited at a terminal in the operator's editor (spec 0087 row
// 27), which draws on the terminal the console gave it: what it saved is reviewed, runs
// as reviewed and is recorded, and the file goes. An editor that changes nothing leaves
// all as it was. The releases past what is kept go by their own review (row 31).
func TestTheConsoleEditsAndPrunesInPlace(t *testing.T) {
	r := clitest.New(t)
	manifest := filepath.Join(r.Bundle, "manifest.yaml")
	raw, err := os.ReadFile(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(manifest, []byte(strings.NewReplacer("\nparameters:\n", "\nparameters:\n  rules:\n    type: text\n    default: \"\"\n",
		`min_manager_version: "0.0.0"`, `min_manager_version: "0.15.0"`).Replace(string(raw))), 0o644))
	r.Run("init", "--release", r.Bundle, "--profile", "embedded", "--domain", "demo.example",
		"--no-recovery-recipient", "--install-units=false").ExitCode(0)
	r.FetchReleases("1.3.0", "1.4.0", "1.5.0")
	r.Run("config", "set", "retention.releases=1").ExitCode(0)

	bin, temp := t.TempDir(), t.TempDir()
	editor := filepath.Join(bin, "lines")
	require.NoError(t, os.WriteFile(editor, []byte("#!/bin/sh\ntest -t 0 && test -t 1 && echo EDITING\ntest -e "+bin+"/idle || printf 'first\\nsecond\\n' > \"$1\"\n"), 0o755))
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", editor)
	t.Setenv("TMPDIR", temp)
	t.Setenv(asMorzer, "1")
	value := func() string { return strings.TrimSpace(r.Run("config", "get", "rules").ExitCode(0).Stdout) }
	left := func() []string {
		dirs, err := filepath.Glob(filepath.Join(temp, "morzer-config-edit-*"))
		require.NoError(t, err)
		return dirs
	}
	c := openConsole(t, r.Root, "--product", "demo")
	c.waitFor(t, "ctrl+p commands")
	c.press(t, "7")
	c.waitForNew(t, "Release parameters", "rules")
	c.press(t, "/rules\r")
	c.waitForNew(t, "Edit in lines")
	c.press(t, "e")
	c.waitForNew(t, "EDITING", "— → first ... 2 lines", "Change now")
	assert.Empty(t, value(), "nothing is changed by its review")
	require.Len(t, left(), 1)
	c.press(t, "\x1b")
	c.waitForNew(t, "Edit in lines")
	assert.Empty(t, left(), "cancelled, the file goes")
	c.press(t, "e")
	c.waitForNew(t, "EDITING", "Change now")
	c.press(t, "\r")
	c.waitForNew(t, "Changed rules")
	assert.Equal(t, "first\nsecond", value())
	assert.Empty(t, left())
	require.NoError(t, os.WriteFile(filepath.Join(bin, "idle"), nil, 0o600))
	c.press(t, "e")
	c.waitForNew(t, "EDITING", "rules is as it was: nothing was changed")
	assert.Empty(t, left())

	c.press(t, "3")
	c.waitForNew(t, "1.4.0", "old")
	c.press(t, "x")
	c.waitForNew(t, "1.4.0 and 1.3.0", "retention.releases keeps 1 more", "Remove now")
	stored := filepath.Join(r.Root, "opt", "demo", "releases")
	assert.DirExists(t, filepath.Join(stored, "1.3.0"))
	c.press(t, "\r")
	c.waitForNew(t, "Removed old releases in")
	assert.NoDirExists(t, filepath.Join(stored, "1.3.0"))
	assert.NoDirExists(t, filepath.Join(stored, "1.4.0"))
	assert.DirExists(t, filepath.Join(stored, "1.5.0"))
	c.quit(t)
}
