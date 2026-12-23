package clitest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/test/clitest"
)

// The setup screen at a terminal (spec 0083 §5.6, T9b): its answers make init
// or installation import, reviewed with the command's own --dry-run and
// handed the terminal, and the console comes back on the installation the
// command made.

// withoutSystemd hides systemctl from what the test runs. Setup's commands
// install units as init and import do by default, and a test may not install
// them on the host running it.
func withoutSystemd(t *testing.T) {
	t.Helper()
	var dirs []string
	for i, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if _, err := os.Stat(filepath.Join(dir, "systemctl")); err != nil {
			dirs = append(dirs, dir)
			continue
		}
		mirror := filepath.Join(t.TempDir(), fmt.Sprint(i))
		require.NoError(t, os.MkdirAll(mirror, 0o755))
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		for _, e := range entries {
			if e.Name() != "systemctl" {
				require.NoError(t, os.Symlink(filepath.Join(dir, e.Name()), filepath.Join(mirror, e.Name())))
			}
		}
		dirs = append(dirs, mirror)
	}
	t.Setenv("PATH", strings.Join(dirs, string(os.PathListSeparator)))
}

const right = "\x1b[C"

// Init asks there whether to trust the key the release ships, as typed
// (decision 17); nothing is written before the review is answered.
func TestSetupHandsInitTheTerminalAndOpensOnWhatItMade(t *testing.T) {
	r := clitest.New(t)
	withoutSystemd(t)
	sk, key := minisignKeypair(t)
	shipKey(t, r.Bundle, key)
	signBundle(t, sk, r.Bundle)
	t.Setenv(asMorzer, "1")
	before := treeOf(t, r.Root)

	c := onTerminal(t, terminalRun{}, "--root", r.Root)
	c.waitFor(t, "no installation on this machine yet", "A new installation", "Rebuild from an export")
	c.press(t, "\r")
	c.waitForNew(t, "A bundle's path, or a registry reference.")
	c.press(t, r.Bundle+"\r")
	c.waitForNew(t, "The installation's name on this machine.")
	c.press(t, "demo\r")
	c.waitForNew(t, "embedded")
	c.press(t, right+"\r")
	c.waitForNew(t, "Where the services run.")
	c.press(t, "\r")
	c.waitForNew(t, "Comma-separated")
	c.press(t, "demo.example\r")
	c.waitForNew(t, "I have its public key")
	c.press(t, right+"\r")
	// Only what changed is drawn: the last question's title begins as the review's does.
	c.waitForNew(t, "view: set up demo", reviewPassed)
	require.Equal(t, before, treeOf(t, r.Root), "setup wrote before its review was answered")

	c.press(t, "y")
	c.waitForNew(t, "Trust the signing key this release ships, "+minisignID(sk))
	c.press(t, "y")
	c.waitForNew(t, "Press Enter to return to the console.")
	c.press(t, "\r")
	c.waitForNew(t, "set up demo finished", "type a command")
	c.press(t, "\x1b")
	assert.Contains(t, c.quit(t), "--root="+r.Root+" init --product=demo")

	r.Run("--json", "release", "trust", "list").ExitCode(0).
		FieldEquals("data.require_signature", true).
		FieldLen("data.keys", 1)
	r.Run("release", "trust", "list").ExitCode(0).StdoutContains(key)
	r.Run("--product", "demo", "status").ExitCode(0)
}

// A rebuild from an export runs installation import, and the console opens
// on the installation it took over, with what is left to do to copy.
func TestSetupHandsImportTheTerminalAndOpensOnWhatItMade(t *testing.T) {
	source := clitest.NewInstalled(t)
	identity := withRecoveryKey(t, source)
	export := filepath.Join(t.TempDir(), "demo.export")
	source.Run("installation", "export", export).ExitCode(0)

	rebuilt := clitest.New(t)
	withoutSystemd(t)
	t.Setenv(asMorzer, "1")
	c := onTerminal(t, terminalRun{}, "--root", rebuilt.Root)
	c.waitFor(t, "Rebuild from an export")
	c.press(t, right+"\r")
	c.waitForNew(t, "The file `installation export` wrote.")
	c.press(t, export+"\r")
	c.waitForNew(t, "Recovery identity")
	c.press(t, identity+"\r")
	c.waitForNew(t, "view: rebuild from demo.export", reviewPassed)

	c.press(t, "y")
	c.waitForNew(t, "Press Enter to return to the console.")
	c.press(t, "\r")
	c.waitForNew(t, "rebuild from demo.export finished", "type a command", "Install a release")
	c.press(t, "\x1b")
	c.quit(t)

	assertIDMatches(t, rebuilt, installationID(t, source))
}
