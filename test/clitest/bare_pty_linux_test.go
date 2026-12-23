package clitest_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/test/clitest"
)

// ended is what a run that never drew wrote, once it ended: stdout and
// stderr together when both were the terminal, as they are here.
func ended(t *testing.T, c *consoleRun, out *bytes.Buffer) (int, string) {
	t.Helper()
	code := c.exit(t)
	time.Sleep(50 * time.Millisecond)
	shown := c.output()
	if out != nil {
		shown = out.String()
	}
	assert.NotContains(t, shown, "\x1b[?1049h", "nothing was drawn on the alternate screen")
	return code, strings.ReplaceAll(shown, "\r\n", "\n")
}

// RFC 0083 T1: bare `morzer` opens the console at an interactive terminal,
// and only there. Every other run gives what it gave before the console
// existed: help on stdout at exit 0, or under --json the usage envelope at
// exit 2. `--help` is help under every one of them, and `morzer tui` keeps
// its refusals.
func TestBareMorzerOpensTheConsoleOnlyWhereItCanDraw(t *testing.T) {
	r := clitest.NewInstalled(t)

	t.Run("a terminal", func(t *testing.T) {
		c := onTerminal(t, terminalRun{}, "--root", r.Root)
		c.waitFor(t, "\x1b[?1049h", "Overview", "demo")
		c.quit(t)
	})

	for _, tc := range []struct {
		name string
		run  func() terminalRun
		args []string
	}{
		{"input from a pipe", func() terminalRun { return terminalRun{in: strings.NewReader("")} }, nil},
		{"output to a pipe", func() terminalRun { return terminalRun{out: &bytes.Buffer{}} }, nil},
		{"--plain", func() terminalRun { return terminalRun{} }, []string{"--plain"}},
		{"CI=1", func() terminalRun { return terminalRun{env: map[string]string{"CI": "1"}} }, nil},
		{"TERM=dumb", func() terminalRun { return terminalRun{env: map[string]string{"TERM": "dumb"}} }, nil},
		{"a bad persistent flag value", func() terminalRun { return terminalRun{} }, []string{"--log-format=bogus"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			argv := append([]string{"--root", r.Root}, tc.args...)

			run := tc.run()
			out, _ := run.out.(*bytes.Buffer)
			code, help := ended(t, onTerminal(t, run, argv...), out)
			assert.Equal(t, 0, code, help)
			assert.Contains(t, help, `Use "morzer [command] --help"`)

			run = tc.run()
			out, _ = run.out.(*bytes.Buffer)
			code, asked := ended(t, onTerminal(t, run, append(argv, "--help")...), out)
			assert.Equal(t, 0, code)
			assert.Equal(t, asked, help, "bare morzer prints the help --help prints")

			// The refusal is on stderr, which is the terminal in every case.
			code, refused := ended(t, onTerminal(t, tc.run(), append(argv, "tui")...), nil)
			assert.NotEqual(t, 0, code, "tui refuses what it cannot draw on: %s", refused)
			if tc.name != "a bad persistent flag value" {
				assert.Equal(t, domain.ExitUsage, code)
				assert.Contains(t, refused, "tui needs a terminal")
			}
		})
	}

	t.Run("--json", func(t *testing.T) {
		argv := []string{"--root", r.Root, "--json"}
		code, out := ended(t, onTerminal(t, terminalRun{}, argv...), nil)
		assert.Equal(t, domain.ExitUsage, code)
		assert.Contains(t, out, `"morzer\" requires a subcommand`)

		code, out = ended(t, onTerminal(t, terminalRun{}, append(argv, "--help")...), nil)
		assert.Equal(t, 0, code)
		assert.Contains(t, out, `Use "morzer [command] --help"`)

		code, out = ended(t, onTerminal(t, terminalRun{}, append(argv, "tui")...), nil)
		assert.Equal(t, domain.ExitUsage, code)
		assert.Contains(t, out, "tui and --json cannot be combined")
	})
}

// Spec 0083 T2b: on a machine with no installation bare `morzer` opens the
// setup screen, with no error and no write to the state directory.
func TestBareMorzerOnAMachineWithNoInstallationOpensSetup(t *testing.T) {
	r := clitest.New(t)
	before := treeOf(t, r.Root)

	c := onTerminal(t, terminalRun{}, "--root", r.Root)
	c.waitFor(t, "no installation on this machine yet", "A new installation", "Rebuild from an export",
		"Rebuild from a backup", "Join a fleet", "enter press")
	out := c.quit(t)
	assert.NotContains(t, out, "Error")
	require.Equal(t, before, treeOf(t, r.Root), "opening the console wrote to the machine")
}
