package runner_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/scm/runner"
)

// abs is an absolute path on any host.
func abs(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join(t.TempDir(), name)
}

func write(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	path := abs(t, "definition.json")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

func valid(t *testing.T) runner.Definition {
	t.Helper()
	return runner.Definition{
		Service: "xray", Program: abs(t, "xray.exe"), Args: []string{"run", "-c", "a b.json"},
		Environment: map[string]string{"A": "1"}, Log: abs(t, "xray.log"),
		Restart: "on-failure", StopTimeout: 10 * time.Second,
	}
}

// A definition reads back as it was written.
func TestADefinitionLoads(t *testing.T) {
	d := valid(t)
	got, err := runner.Load(write(t, d))
	require.NoError(t, err)
	assert.Equal(t, d, got)

	d.Stdout, d.Stderr = abs(t, "out"), abs(t, "err")
	got, err = runner.Load(write(t, d))
	require.NoError(t, err)
	assert.Equal(t, d, got, "a task's run, with its two streams")
}

// A definition the scm runtime did not write as it writes one is refused,
// naming what is wrong: the runner runs what it names as the service.
func TestADefinitionThatIsNotWhole(t *testing.T) {
	for name, change := range map[string]func(*runner.Definition){
		"no service":           func(d *runner.Definition) { d.Service = "" },
		"program not absolute": func(d *runner.Definition) { d.Program = "xray.exe" },
		"program a batch file": func(d *runner.Definition) { d.Program = abs(t, "xray.cmd") },
		"program with no .exe": func(d *runner.Definition) { d.Program = abs(t, "xray") },
		"log not absolute":     func(d *runner.Definition) { d.Log = "xray.log" },
		"env file not absolute": func(d *runner.Definition) {
			d.EnvFile = "xray.env"
		},
		"working dir not absolute": func(d *runner.Definition) { d.WorkingDir = "data" },
		"unknown restart":          func(d *runner.Definition) { d.Restart = "unless-stopped" },
		"no stop timeout":          func(d *runner.Definition) { d.StopTimeout = 0 },
		"stdout alone":             func(d *runner.Definition) { d.Stdout = abs(t, "out") },
		"stderr alone":             func(d *runner.Definition) { d.Stderr = abs(t, "err") },
		"stderr not absolute": func(d *runner.Definition) {
			d.Stdout, d.Stderr = abs(t, "out"), "err"
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := valid(t)
			change(&d)
			_, err := runner.Load(write(t, d))
			assert.Error(t, err)
		})
	}
	t.Run("unknown field", func(t *testing.T) {
		path := abs(t, "definition.json")
		require.NoError(t, os.WriteFile(path, []byte(`{"service":"x","shell":"cmd.exe"}`), 0o600))
		_, err := runner.Load(path)
		assert.ErrorContains(t, err, "shell")
	})
	t.Run("trailing object", func(t *testing.T) {
		data, err := json.Marshal(valid(t))
		require.NoError(t, err)
		path := abs(t, "definition.json")
		require.NoError(t, os.WriteFile(path, append(data, []byte(`{"program":"C:\\evil.exe"}`)...), 0o600))
		_, err = runner.Load(path)
		assert.ErrorContains(t, err, "more than one object")
	})
	t.Run("absent", func(t *testing.T) {
		_, err := runner.Load(abs(t, "none.json"))
		assert.ErrorContains(t, err, "cannot read the service's definition")
	})
}

// A requested stop is a clean stop whatever the program exited with, but for
// a task's run, which did not finish; an exit by itself is a failure unless
// it is 0 under a policy that does not restart a clean exit (p5#5).
func TestWhatTheRunnerReports(t *testing.T) {
	for _, c := range []struct {
		requested bool
		task      bool
		restart   string
		code      int
		specific  bool
		exit      uint32
	}{
		{true, false, "always", 0xc000013a, false, 0},
		{true, false, "on-failure", 1, false, 0},
		{false, false, "no", 3, true, 3},
		{false, false, "on-failure", 3, true, 3},
		{false, false, "on-failure", 0, false, 0},
		{false, false, "no", 0, false, 0},
		{false, false, "always", 0, false, 1067},
		{false, false, "always", 0xc0000005, true, 0xc0000005},
		{true, true, "no", 0, false, 995},
		{false, true, "no", 3, true, 3},
		{false, true, "no", 0, false, 0},
	} {
		specific, exit := runner.Report(c.requested, c.task, c.restart, c.code)
		assert.Equal(t, c.specific, specific, "%+v", c)
		assert.Equal(t, c.exit, exit, "%+v", c)
	}
}

// The program's environment is the runner's, then the definition's, then the
// env file's lines as they are written (decision 22, p5#6).
func TestTheProgramsEnvironment(t *testing.T) {
	d := valid(t)
	d.Environment = map[string]string{"B": "2", "A": "1"}
	d.EnvFile = abs(t, "xray.env")
	require.NoError(t, os.WriteFile(d.EnvFile, []byte("TOKEN=a=b \"c\" $d\n\nA=from the file\n"), 0o400))
	env, err := runner.Environ([]string{"PATH=C:\\Windows"}, d)
	require.NoError(t, err)
	assert.Equal(t, []string{"PATH=C:\\Windows", "A=1", "B=2", `TOKEN=a=b "c" $d`, "A=from the file"}, env)

	// A file saved with Windows line endings reads the same, as Podman reads it.
	d.EnvFile = abs(t, "crlf.env")
	require.NoError(t, os.WriteFile(d.EnvFile, []byte("TOKEN=x\r\n\r\nC=3\r\n"), 0o400))
	env, err = runner.Environ(nil, d)
	require.NoError(t, err)
	assert.Equal(t, []string{"A=1", "B=2", "TOKEN=x", "C=3"}, env)

	d.EnvFile = ""
	env, err = runner.Environ(nil, d)
	require.NoError(t, err)
	assert.Equal(t, []string{"A=1", "B=2"}, env)
}

// A line that is not NAME=value refuses the start, naming the file and the
// line, never what the line holds; an env file that cannot be read refuses it
// too.
func TestABadEnvFile(t *testing.T) {
	d := valid(t)
	d.EnvFile = abs(t, "xray.env")
	require.NoError(t, os.WriteFile(d.EnvFile, []byte("A=1\nhunter2\n"), 0o400))
	_, err := runner.Environ(nil, d)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "line 2 of the env file "+d.EnvFile)
	assert.NotContains(t, err.Error(), "hunter2")

	d.EnvFile = abs(t, "nameless.env")
	require.NoError(t, os.WriteFile(d.EnvFile, []byte("=nameless\n"), 0o400))
	_, err = runner.Environ(nil, d)
	assert.ErrorContains(t, err, "line 1")

	d.EnvFile = abs(t, "none.env")
	_, err = runner.Environ(nil, d)
	assert.ErrorContains(t, err, "cannot read the env file")
}

// Outside SCM the subcommand refuses, on Windows and off it, saying what it
// is for.
func TestTheRunnerRefusesOutsideSCM(t *testing.T) {
	var out strings.Builder
	assert.Equal(t, 2, runner.Main([]string{"definition.json"}, &out))
	assert.Contains(t, out.String(), runner.Command)
	out.Reset()
	assert.Equal(t, 2, runner.Main(nil, &out))
}
