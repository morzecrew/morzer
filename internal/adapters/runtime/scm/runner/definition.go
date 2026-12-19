// Package runner is the program the Service Control Manager starts for each
// service of the scm runtime (RFC 0074 decision 10). A release's program does
// not speak the service protocol, so this does, on its behalf: it starts the
// program with no shell, holds its processes in a Job Object, stamps its
// output into a log, stops it after its grace period, hands it its `env`
// secrets from their rendered file (decision 22), and tells SCM a requested
// stop from a crash.
//
// It is morzer's own binary, run through the hidden subcommand Command, which
// the CLI hands over before any wiring: a service runs as its own account,
// which no elevated guard admits (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/phases/p5.yaml).
package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
)

// Command is the hidden subcommand a service's command line names, followed
// by the path of its definition.
const Command = "__service-run"

// Definition is what a service runs, as the scm runtime writes it beside the
// service. It holds no secret: an `env` secret is read from EnvFile when the
// program starts.
type Definition struct {
	Service     string            `json:"service"`
	Program     string            `json:"program"`
	Args        []string          `json:"args,omitempty"`
	WorkingDir  string            `json:"working_dir,omitempty"`
	Environment map[string]string `json:"environment,omitempty"`
	EnvFile     string            `json:"env_file,omitempty"`
	Log         string            `json:"log"`
	// Stdout and Stderr, both or neither, are files of a task's run of its
	// own, which take the program's two streams as written, apart and with no
	// stamp; the log keeps the runner's own lines (p6#12).
	Stdout      string        `json:"stdout,omitempty"`
	Stderr      string        `json:"stderr,omitempty"`
	Restart     string        `json:"restart"`
	StopTimeout time.Duration `json:"stop_timeout"`
}

// Load reads the definition at path, refusing a field it does not know and
// one that is missing or not absolute.
func Load(path string) (Definition, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the service's own definition, in a folder the runner checked
	if err != nil {
		return Definition{}, domain.Internal(err, "cannot read the service's definition %s", path)
	}
	var d Definition
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return Definition{}, domain.Internal(err, "cannot read the service's definition %s", path)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Definition{}, domain.Internal(err, "the service's definition %s holds more than one object", path)
	}
	switch {
	case d.Service == "":
		return Definition{}, domain.Internal(nil, "the definition %s names no service", path)
	case !filepath.IsAbs(d.Program):
		return Definition{}, domain.Internal(nil, "the definition %s names program %q, which is not an absolute path", path, d.Program)
	case !strings.EqualFold(filepath.Ext(d.Program), ".exe"):
		// Windows runs a .bat or .cmd through cmd.exe, which reads its
		// arguments as a shell would, and a name with no extension is
		// looked up through PATHEXT.
		return Definition{}, domain.Internal(nil, "the definition %s names program %q, which is not an .exe", path, d.Program)
	case !filepath.IsAbs(d.Log):
		return Definition{}, domain.Internal(nil, "the definition %s names log %q, which is not an absolute path", path, d.Log)
	case (d.Stdout == "") != (d.Stderr == ""):
		return Definition{}, domain.Internal(nil, "the definition %s names one of stdout and stderr, and not the other", path)
	case d.Stdout != "" && (!filepath.IsAbs(d.Stdout) || !filepath.IsAbs(d.Stderr)):
		return Definition{}, domain.Internal(nil, "the definition %s names stdout %q and stderr %q, which are not both absolute paths",
			path, d.Stdout, d.Stderr)
	case d.EnvFile != "" && !filepath.IsAbs(d.EnvFile):
		return Definition{}, domain.Internal(nil, "the definition %s names env file %q, which is not an absolute path", path, d.EnvFile)
	case d.WorkingDir != "" && !filepath.IsAbs(d.WorkingDir):
		return Definition{}, domain.Internal(nil, "the definition %s names working directory %q, which is not an absolute path", path, d.WorkingDir)
	case d.Restart != "no" && d.Restart != "on-failure" && d.Restart != "always":
		return Definition{}, domain.Internal(nil, "the definition %s names restart %q, which is not on-failure, always or no", path, d.Restart)
	case d.StopTimeout <= 0:
		return Definition{}, domain.Internal(nil, "the definition %s names no stop timeout", path)
	}
	return d, nil
}

// processAborted is ERROR_PROCESS_ABORTED, "The process terminated
// unexpectedly", on every platform this package builds for.
const processAborted = 1067

// operationAborted is ERROR_OPERATION_ABORTED, which a task's run reports
// when it was asked to stop: the program did not finish, whatever it exited
// with.
const operationAborted = 995

// Report is what the runner tells SCM once the program has ended: whether the
// code is the service's own, and the code. A requested stop is a clean stop,
// whatever the program exited with, so recovery actions answer crashes only.
// An exit by itself is a failure when its code is not 0, carrying the code as
// the service's own. Under restart always an exit with 0 is one too, which SCM
// records as ERROR_PROCESS_ABORTED, since a code of 0 reads as no error even
// as the service's own. Recovery actions that act on such failures then
// restart what the restart policy names (p5#5, p5#10). A task's run asked to
// stop did not finish, which ERROR_OPERATION_ABORTED says, since a clean stop
// would read as the task's success.
func Report(requested, task bool, restart string, code int) (specific bool, exit uint32) {
	switch {
	case requested && task:
		return false, operationAborted
	case requested:
		return false, 0
	case code != 0:
		return true, uint32(code) //nolint:gosec // a Windows exit code is a DWORD, which ExitCode gives as an int
	case restart == "always":
		return false, processAborted
	}
	return false, 0
}
