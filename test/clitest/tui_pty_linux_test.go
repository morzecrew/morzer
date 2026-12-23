package clitest_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/morzecrew/morzer/internal/adapters/backup/hookbackup"
	"github.com/morzecrew/morzer/internal/cli"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/test/clitest"
)

// The console as an operator opens it: a pseudo-terminal, the real wiring for
// each installation, every panel shown, and q. RFC 0073 T05 and T09 through
// production's path rather than a model's: the installations' files are byte
// for byte what they were, no secret reaches the screen, and the terminal is
// handed back.
//
// Linux-only by its plumbing, as the prompt's pty tests are.

const consoleCanary = "tui-canary-6d1f20"

func TestTheConsoleShowsEveryPanelAndChangesNothing(t *testing.T) {
	r := withTwoInstallations(t)
	r.RunWithInput(consoleCanary+"\n", "--product", "demo", "secret", "set", "smtp_password").ExitCode(0)
	demoID := fmt.Sprint(r.Run("--json", "--product", "demo", "status").Field("data.installation_id"))
	sandboxID := fmt.Sprint(r.Run("--json", "--product", "sandbox", "status").Field("data.installation_id"))
	before := treeOf(t, r.Root)

	console := openConsole(t, r.Root)
	// Of two installations, the console opens on every one; the : bar
	// chooses demo, once the rail lists it.
	console.waitFor(t, "All installations", "sandbox")
	console.press(t, ":demo")
	console.press(t, "\r")
	// The Overview's rows: its last, which names the installation, sync above
	// it, and the configuration; doctor runs only when asked. Then the
	// services, the releases, the logs and doctor, each asked for (T11).
	console.waitFor(t, "Installation")
	console.press(t, "G")
	console.waitFor(t, demoID)
	console.press(t, "k")
	console.waitFor(t, "sync is off for this installation")
	console.press(t, ":cfg")
	console.press(t, "\r")
	console.waitFor(t, "drifted") // never applied, so its file is not there
	console.press(t, "\t")
	console.press(t, "G")
	console.waitFor(t, "15m0s")
	console.press(t, "\x1b[5~") // a page up
	console.waitFor(t, "log_level", "Settings")
	console.press(t, "2")
	console.waitFor(t, "nothing installed, or nothing running")
	console.press(t, "3")
	console.waitFor(t, "runs now")
	console.press(t, "l")
	console.waitFor(t, "no lines in the log")
	console.press(t, "d")
	console.await(t, time.Minute, "release.update-available")
	console.press(t, ":sandbox")
	console.press(t, "\r")
	console.press(t, "G")
	console.waitFor(t, sandboxID)

	assert.NotContains(t, console.quit(t), consoleCanary)
	assert.Equal(t, before, treeOf(t, r.Root), "opening the console changed an installation's files")
}

func TestTheConsoleRefusesAnInstallationThatIsNotThere(t *testing.T) {
	r := clitest.NewInstalled(t)
	console := openConsole(t, r.Root, "--product", "nope")
	assert.Equal(t, domain.ExitUsage, console.exit(t))
	console.waitFor(t, `no installation named "nope"`)
	assert.NotContains(t, console.output(), "\x1b[?1049h", "refused before the screen was taken")
}

// A terminal to draw on is not enough: with no keys to read, nothing could
// move the console or end it with q.
func TestTheConsoleRefusesARunWithNoKeysToRead(t *testing.T) {
	r := clitest.NewInstalled(t)
	console := openConsoleReading(t, strings.NewReader(""), r.Root)
	assert.Equal(t, domain.ExitUsage, console.exit(t))
	console.waitFor(t, "tui needs a terminal")
	assert.NotContains(t, console.output(), "\x1b[?1049h", "refused before the screen was taken")
}

// Wiring an installation whose notify target no longer resolves logs that
// it was dropped. Under the console that line would be drawn over the
// screen, so nothing is logged while the console has it.
func TestNothingIsLoggedOverTheConsole(t *testing.T) {
	r := clitest.NewInstalled(t)
	r.SetSecret("chat_webhook", "https://hooks.example/T0/B1/console")
	r.Run("notify", "target", "add", "--name", "chat", "--url-secret", "chat_webhook").ExitCode(0)
	r.Run("secret", "remove", "chat_webhook", "--force").ExitCode(0)

	console := openConsole(t, r.Root)
	console.waitFor(t, "Release", "1.2.0")
	_, screen, ok := strings.Cut(console.quit(t), "\x1b[?1049h")
	require.True(t, ok)
	assert.NotContains(t, screen, "notify target was dropped")
}

// TestAConsoleOpenedOnAConfigShowsThatInstallationAlone is §5.1's rule: a scope
// the operator named by its configuration is never widened to the machine.
func TestAConsoleOpenedOnAConfigShowsThatInstallationAlone(t *testing.T) {
	r := withTwoInstallations(t)
	demoID := fmt.Sprint(r.Run("--json", "--product", "demo", "status").Field("data.installation_id"))

	console := openConsole(t, r.Root, "--config", r.Path("etc", "demo", "installation.yaml"))
	console.waitFor(t, "Installation")
	console.press(t, "G")
	console.waitFor(t, demoID)
	assert.NotContains(t, console.quit(t), "sandbox")
}

// TestABackupsPanelWithNoReleaseSaysSo is decision 7: a backup list that could
// not be read is not an empty one. `backup list` refuses before the first
// release, and the panel says what it says -- until a release lands, when the
// next read attaches the engine again and lists (decision 22), and the status
// read, wired before there was a release to back up, is wired again and names
// the last backup as `status` does.
func TestABackupsPanelWithNoReleaseSaysSo(t *testing.T) {
	r := withoutARelease(t)
	console := openConsole(t, r.Root)
	// The installation's own tabs: until the listing names it, the console
	// shows every installation, which has no fourth tab.
	console.waitFor(t, "Backups")
	console.press(t, "4")
	console.waitFor(t, "could not read: no release is installed")

	installRelease(t, r)
	console.press(t, "r")
	console.waitFor(t, "no backup taken yet")
	backupTaken(t, r, "console-backup")
	console.press(t, "1")
	// The Overview's row, which only the status read gives, and its detail.
	console.press(t, "/Backup")
	console.waitForNew(t, "console-backup")
	console.press(t, "\r")
	console.quit(t)
}

// A state that would not load when the console first read it is wired again
// once it does: the installation behind the name is not the one wired.
func TestAStateThatWouldNotLoadIsWiredAgainWhenItDoes(t *testing.T) {
	r := withoutARelease(t)
	installRelease(t, r)
	backupTaken(t, r, "console-backup")
	file := domain.PathsUnder(r.Root, "demo").InstallationState()
	require.NoError(t, os.Rename(file, file+".away"))

	console := openConsole(t, r.Root)
	console.waitFor(t, "can't read")
	require.NoError(t, os.Rename(file+".away", file))
	console.press(t, "/Backup")
	console.waitFor(t, "console-backup")
	console.press(t, "\r")
	console.quit(t)
}

// backupTaken leaves a backup an hour old in demo's backup store, as `backup`
// would, without running anything.
func backupTaken(t *testing.T, r *clitest.Runner, id string) {
	t.Helper()
	dir := filepath.Join(domain.PathsUnder(r.Root, "demo").BackupsDir(), id)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	data, err := json.Marshal(ports.BackupManifest{
		SchemaVersion: hookbackup.BackupManifestSchemaVersion,
		ID:            id,
		CreatedAt:     domain.NewTime(time.Now().Add(-time.Hour)),
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ports.BackupManifestFileName), data, 0o600))
}

// installRelease puts the bundle in demo's release store and records it as
// current, as a finished update leaves them, without running anything.
func installRelease(t *testing.T, r *clitest.Runner) {
	t.Helper()
	paths := domain.PathsUnder(r.Root, "demo")
	root := filepath.Join(paths.ReleasesDir(), "1.2.0")
	require.NoError(t, os.MkdirAll(paths.ReleasesDir(), 0o755))
	require.NoError(t, os.CopyFS(root, os.DirFS(r.Bundle)))
	rel, err := release.Load(root)
	require.NoError(t, err)
	require.NoError(t, state.New(paths).SetCurrentRelease(context.Background(), domain.ReleaseRecord{
		SchemaVersion: domain.InstallationSchemaVersion,
		Name:          rel.Name(),
		Version:       rel.Version(),
		Digest:        rel.Digest,
		Root:          rel.Root,
	}))
}

type consoleRun struct {
	master *os.File
	mu     sync.Mutex
	out    bytes.Buffer
	done   chan int
	// pid is the console's process, when it runs in one of its own.
	pid int
	// pressed is how much had been read when a key was last pressed.
	pressed int
}

func openConsole(t *testing.T, root string, args ...string) *consoleRun {
	t.Helper()
	return openConsoleReading(t, nil, root, args...)
}

// openConsoleReading is openConsole with keys read from in, or from the
// terminal when in is nil.
func openConsoleReading(t *testing.T, in io.Reader, root string, args ...string) *consoleRun {
	t.Helper()
	return openConsoleSized(t, in, 120, root, args...)
}

// openConsoleSized is openConsoleReading on a terminal cols wide.
func openConsoleSized(t *testing.T, in io.Reader, cols uint16, root string, args ...string) *consoleRun {
	t.Helper()
	return onTerminal(t, terminalRun{in: in, cols: cols}, append(append([]string{"--root", root}, args...), "tui")...)
}

// terminalRun is how onTerminal runs morzer: on a terminal cols wide (120
// when zero), with keys read from in and output written to out when either
// is set, the terminal otherwise, and env set over a terminal an operator
// has.
type terminalRun struct {
	in   io.Reader
	out  io.Writer
	cols uint16
	env  map[string]string
}

// onTerminal runs morzer with argv as typed at a terminal.
func onTerminal(t *testing.T, run terminalRun, argv ...string) *consoleRun {
	t.Helper()
	master, slave := openPTY(t)
	in, out := run.in, run.out
	if in == nil {
		in = slave
	}
	if out == nil {
		out = slave
	}
	cols := run.cols
	if cols == 0 {
		cols = 120
	}
	require.NoError(t, unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 120, Col: cols}))

	// A terminal an operator has: nothing here may say "do not draw".
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("CI", "")
	t.Setenv("COLUMNS", "")
	t.Setenv("INVOCATION_ID", "")
	require.NoError(t, os.Unsetenv("INVOCATION_ID"))
	for k, v := range run.env {
		t.Setenv(k, v)
	}

	c := &consoleRun{master: master, done: make(chan int, 1)}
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
		c.done <- cli.ExecuteWith(context.Background(), cli.BuildInfo{Version: "test"}, argv,
			ui.Streams{Out: out, Err: slave, In: in})
	}()
	return c
}

func (c *consoleRun) output() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.String()
}

// drawn says out holds every one of want: as bytes, or as the text a terminal
// shows, its styles and cursor moves taken out and its spaces run together,
// since the console styles a key apart from what it does and Bubble Tea moves
// the cursor over a run of blanks.
func drawn(out string, want []string) bool {
	text := spaces.ReplaceAllString(ansi.Strip(cursorMove.ReplaceAllString(out, " ")), " ")
	for _, w := range want {
		if !strings.Contains(out, w) && !strings.Contains(text, spaces.ReplaceAllString(w, " ")) {
			return false
		}
	}
	return true
}

var spaces = regexp.MustCompile(` +`)

func (c *consoleRun) waitFor(t *testing.T, want ...string) {
	t.Helper()
	c.await(t, 10*time.Second, want...)
}

// waitForNew is waitFor in what was drawn since the last key, for a screen
// that shows the same words twice.
func (c *consoleRun) waitForNew(t *testing.T, want ...string) {
	t.Helper()
	c.mu.Lock()
	from := c.pressed
	c.mu.Unlock()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if drawn(c.output()[from:], want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("after the last key the console never showed %q; it showed:\n%s", want, c.output()[from:])
}

// await is waitFor for a read given longer than ten seconds: doctor's.
func (c *consoleRun) await(t *testing.T, within time.Duration, want ...string) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if drawn(c.output(), want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the console never showed %q; it showed:\n%s", want, c.output())
}

func (c *consoleRun) press(t *testing.T, key string) {
	t.Helper()
	c.mu.Lock()
	c.pressed = c.out.Len()
	c.mu.Unlock()
	_, err := c.master.Write([]byte(key))
	require.NoError(t, err)
	time.Sleep(100 * time.Millisecond)
}

// quit presses q and waits until the terminal is handed back and read, so
// what is asserted of the output is all of it: the command can end before the
// last of its screen has been read off the terminal.
func (c *consoleRun) quit(t *testing.T) string {
	t.Helper()
	c.press(t, "q")
	assert.Equal(t, 0, c.exit(t))
	c.waitFor(t, "\x1b[?1049l")
	return c.output()
}

func (c *consoleRun) exit(t *testing.T) int {
	t.Helper()
	select {
	case code := <-c.done:
		return code
	case <-time.After(10 * time.Second):
		t.Fatalf("the console did not end; it showed:\n%s", c.output())
		return -1
	}
}

// openPTY returns the two ends of a fresh pseudo-terminal, or skips where the
// environment has none.
func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pty available: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	n, err := unix.IoctlGetInt(int(m.Fd()), unix.TIOCGPTN)
	require.NoError(t, err)
	require.NoError(t, unix.IoctlSetPointerInt(int(m.Fd()), unix.TIOCSPTLCK, 0))
	s, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return m, s
}

// treeOf is every file and directory under root with its mode, size, time and
// contents, as one comparable string.
func treeOf(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		line := fmt.Sprintf("%s %v %d %s", path, info.Mode(), info.Size(), info.ModTime().Format(time.RFC3339Nano))
		if d.Type().IsRegular() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			h := sha256.New()
			_, err = io.Copy(h, f)
			_ = f.Close()
			if err != nil {
				return err
			}
			line += fmt.Sprintf(" %x", h.Sum(nil))
		}
		lines = append(lines, line)
		return nil
	}))
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}
