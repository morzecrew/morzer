package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Spec 0085 row 18: a command the console starts runs in a process group of
// its own, on the console's terminal, and outlives the console however it
// ends. Each case starts a stand-in console under a real pseudo-terminal
// (script), has it start the child as the console does, ends the console, and
// asserts the console was gone while the child had not finished, then that the
// child finished and wrote both its files. CI runs it on Linux and macOS.

// runRole is the environment variable that makes TestRunStandIn a stand-in
// console; runDir is where it writes what it started.
const (
	runRole = "MORZER_TEST_RUN_ROLE"
	runDir  = "MORZER_TEST_RUN_DIR"
)

// runChild is the command the stand-in starts: twenty events on standard
// error over two seconds, then its envelope.
const runChild = `#!/bin/sh
i=0
while [ $i -lt 20 ]; do echo "{\"kind\":\"message\",\"message\":\"$i\"}" >&2; i=$((i+1)); sleep 0.1; done
echo '{"ok":true}'
`

// TestRunStandIn is the stand-in console, when runRole names one: it starts
// the child with started, says where, and reads its terminal as the console
// does, or, as "exit", returns at once.
func TestRunStandIn(t *testing.T) {
	role := os.Getenv(runRole)
	if role == "" {
		return
	}
	dir := os.Getenv(runDir)
	run, err := started(context.Background(), filepath.Join(dir, "child.sh"), nil, nil, false)
	require.NoError(t, err)
	say := strings.Join([]string{run.Stream, run.Result, strconv.Itoa(os.Getpid())}, "\n")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "started"), []byte(say), 0o600))
	if role == "exit" {
		return
	}
	b := make([]byte, 1)
	for {
		if _, err := os.Stdin.Read(b); err != nil {
			return
		}
	}
}

// waitFor is the file at path once something is in it.
func waitFor(t *testing.T, path string) string {
	t.Helper()
	var said []byte
	require.Eventually(t, func() bool {
		said, _ = os.ReadFile(path) //nolint:gosec // the test's own
		return len(said) > 0
	}, 10*time.Second, 20*time.Millisecond, "the stand-in console started nothing")
	return string(said)
}

// gone says pid has exited: no process, or one waiting to be reaped.
func gone(pid int) bool {
	out, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output() //nolint:gosec // a pid
	stat := strings.TrimSpace(string(out))
	return stat == "" || strings.HasPrefix(stat, "Z")
}

// fakeSudo stands in for sudo on PATH (spec 0085 §6): it notes each call in
// $FAKE_SUDO/calls; -v caches credentials, or refuses where $FAKE_SUDO/refuse
// is; -n refuses without them, and otherwise runs what follows it.
const fakeSudo = `#!/bin/sh
echo "$*" >> "$FAKE_SUDO/calls"
case "$1" in
-v) if [ -e "$FAKE_SUDO/refuse" ]; then echo "sudo: 3 incorrect password attempts" >&2; exit 1; fi
    : > "$FAKE_SUDO/cached"; exit 0;;
-n) shift
    if [ ! -e "$FAKE_SUDO/cached" ]; then echo "sudo: a password is required" >&2; exit 1; fi
    if [ "$1" = true ]; then exit 0; fi
    exec "$@";;
esac
exit 2
`

// Row 12: sudo -n true finding nothing gives the terminal to sudo -v alone;
// once that has cached credentials, sudo -n true finds them and the command
// starts as sudo -n. A refused sudo -v ends with sudo's own words.
func TestSudoAsksOnItsOwnTerminalThenRunsWithoutAsking(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sudo"), []byte(fakeSudo), 0o700))                                               //nolint:gosec // a stand-in
	require.NoError(t, os.WriteFile(filepath.Join(dir, "morzer"), []byte("#!/bin/sh\necho \"$*\" >&2\necho '{\"ok\":true}'\n"), 0o700)) //nolint:gosec // a stand-in
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_SUDO", dir)
	calls := func() string {
		b, _ := os.ReadFile(filepath.Join(dir, "calls")) //nolint:gosec // the stand-in's
		return string(b)
	}

	require.NoError(t, os.WriteFile(filepath.Join(dir, "refuse"), nil, 0o600))
	v, err := elevated(context.Background())
	require.NoError(t, err)
	require.NotNil(t, v, "nothing cached: sudo -v is handed the terminal")
	var term strings.Builder
	v.SetStdout(&term)
	assert.EqualError(t, v.Run(), "sudo: 3 incorrect password attempts", "sudo's own words")
	assert.Contains(t, term.String(), "sudo: 3 incorrect password attempts", "said on the terminal too")

	require.NoError(t, os.Remove(filepath.Join(dir, "refuse")))
	v, err = elevated(context.Background())
	require.NoError(t, err)
	v.SetStdout(&term)
	require.NoError(t, v.Run())
	v, err = elevated(context.Background())
	require.NoError(t, err)
	assert.Nil(t, v, "sudo -n true finds the credentials sudo -v cached")
	assert.Equal(t, "-n true\n-v\n-n true\n-v\n-n true\n", calls())

	run, err := started(context.Background(), filepath.Join(dir, "morzer"), []string{"--product=demo"}, []string{"backup"}, true)
	require.NoError(t, err)
	require.NoError(t, run.Wait())
	assert.Contains(t, calls(), "-n "+filepath.Join(dir, "morzer")+" --product=demo --json --verbose backup\n", "the child is sudo -n")
	out, err := os.ReadFile(run.Result)
	require.NoError(t, err)
	assert.Equal(t, "{\"ok\":true}\n", string(out))
	said, err := os.ReadFile(run.Stream)
	require.NoError(t, err)
	assert.Equal(t, "--product=demo --json --verbose backup\n", string(said))
	_ = os.Remove(run.Result)
	_ = os.Remove(run.Stream)
}

// A console gone while it checked starts nothing, and leaves no file.
func TestAConsoleGoneStartsNothing(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	mark := filepath.Join(dir, "ran")
	script := filepath.Join(t.TempDir(), "morzer")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+mark+"'\n"), 0o700)) //nolint:gosec // a stand-in
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := started(ctx, script, nil, []string{"backup"}, false)
	require.ErrorIs(t, err, context.Canceled)
	time.Sleep(100 * time.Millisecond)
	left, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, left, "no child ran and no run file was made")
}

// A console gone while sudo -n true ran hands no terminal to sudo -v.
func TestAConsoleGoneAsksSudoForNothing(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sudo"), []byte(fakeSudo), 0o700)) //nolint:gosec // a stand-in
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_SUDO", dir)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	v, err := elevated(ctx)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, v)
}
