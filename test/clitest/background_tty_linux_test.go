package clitest_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// backgroundJob runs morzer as a background job of an interactive shell, its
// output on the shell's terminal, and says how it ended: DONE, or STOPPED when
// the terminal stopped it.
const backgroundJob = `set -m
"$1" version >/dev/tty 2>&1 &
pid=$!
for i in $(seq 100); do
  case "$(ps -o stat= -p "$pid")" in
    T*) echo STOPPED; kill -9 "$pid"; exit 0;;
    ""|Z*) echo DONE; exit 0;;
  esac
  sleep 0.1
done
echo TIMEOUT; kill -9 "$pid"
`

// A command run in the background at a terminal, `morzer status &`, draws in
// colour and finishes. Asking the terminal for its background puts it in raw
// mode, which stops a background job with SIGTTOU, so the theme asks only from
// the terminal's foreground process group, as Lip Gloss v1 did.
func TestABackgroundJobAtATerminalIsNeverStopped(t *testing.T) {
	for _, tool := range []string{"script", "bash", "ps"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	self, err := os.Executable()
	require.NoError(t, err)
	job := filepath.Join(t.TempDir(), "job.sh")
	require.NoError(t, os.WriteFile(job, []byte(backgroundJob), 0o600))

	cmd := exec.Command("script", "-qec", "bash --norc "+job+" "+self, os.DevNull)
	// In colour, which is what asks the terminal: without what turns colour
	// off, or says the run is CI's or a systemd service's, as a hosted
	// runner's is.
	for _, kv := range os.Environ() {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "NO_COLOR", "CLICOLOR", "CI", "INVOCATION_ID":
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, asMorzer+"=1", "TERM=xterm-256color")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.Contains(t, strings.ReplaceAll(string(out), "\r", ""), "\nDONE", "%s", out)
	require.Contains(t, string(out), "\x1b[", "drawn without colour, so the terminal was never asked")
}
