//go:build unix

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestARunOutlivesItsConsole(t *testing.T) {
	for _, tool := range []string{"script", "ps"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	self, err := os.Executable()
	require.NoError(t, err)
	for _, how := range []string{"the terminal closes", "its group is hung up", "the console exits"} {
		t.Run(how, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "child.sh"), []byte(runChild), 0o700)) //nolint:gosec // a stand-in command
			role := "console"
			if how == "the console exits" {
				role = "exit"
			}
			line := self + " -test.run=^TestRunStandIn$"
			args := []string{"-qec", line, os.DevNull}
			if runtime.GOOS == "darwin" {
				args = []string{"-q", os.DevNull, "/bin/sh", "-c", line}
			}
			term := exec.Command("script", args...)
			term.Env = append(os.Environ(), runRole+"="+role, runDir+"="+dir)
			// The terminal stays open until the case closes it: script
			// reads its standard input from a pipe held here.
			hold, w, err := os.Pipe()
			require.NoError(t, err)
			t.Cleanup(func() { _ = w.Close(); _ = hold.Close() })
			term.Stdin = hold
			require.NoError(t, term.Start())
			t.Cleanup(func() { _ = term.Process.Kill(); _, _ = term.Process.Wait() })

			said := waitFor(t, filepath.Join(dir, "started"))
			parts := strings.Split(said, "\n")
			require.Len(t, parts, 3)
			stream, result := parts[0], parts[1]
			console, err := strconv.Atoi(parts[2])
			require.NoError(t, err)

			switch how {
			case "the terminal closes":
				require.NoError(t, term.Process.Kill())
			case "its group is hung up":
				pgid, err := syscall.Getpgid(console)
				require.NoError(t, err)
				require.NoError(t, syscall.Kill(-pgid, syscall.SIGHUP))
			}
			require.Eventually(t, func() bool { return gone(console) }, 5*time.Second, 20*time.Millisecond,
				"the console is still running: the case ended nothing")
			out, err := os.ReadFile(result) //nolint:gosec // the file started made
			require.NoError(t, err)
			require.Empty(t, out, "the child had finished before the console was gone: the case proves nothing")

			var envelope string
			require.Eventually(t, func() bool {
				b, _ := os.ReadFile(result) //nolint:gosec // as above
				envelope = string(b)
				return envelope != ""
			}, 10*time.Second, 50*time.Millisecond, "the child never finished")
			assert.Equal(t, "{\"ok\":true}\n", envelope)
			events, err := os.ReadFile(stream) //nolint:gosec // as above
			require.NoError(t, err)
			assert.Equal(t, 20, strings.Count(string(events), "\n"), "every event reached the stream")
			for _, f := range []string{stream, result} {
				info, err := os.Stat(f)
				require.NoError(t, err)
				assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "row 11")
				assert.True(t, strings.HasPrefix(filepath.Base(f), "morzer-run-"), "row 11")
				_ = os.Remove(f)
			}
		})
	}
}
