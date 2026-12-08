package launchd

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morzecrew/morzer/internal/adapters/launchctl"
	"github.com/morzecrew/morzer/internal/infra/exec"
)

// fakeLaunchd answers launchctl as launchd does, from what it was told: a
// bootstrap loads a plist, runs it when it says RunAtLoad or KeepAlive, and
// refuses one already loaded with 5; a bootout returns at once and the label
// stays printable for lingers more prints, as a process does until it exits;
// a label launchd does not have prints and boots out with 113.
type fakeLaunchd struct {
	mu       sync.Mutex
	jobs     map[string]*fakeJob
	disabled map[string]bool
	calls    []string
	lingers  int
	// refuse makes a subcommand exit with the code it maps to.
	refuse map[string]int
}

type fakeJob struct {
	path    string
	running bool
	leaving int // prints left before it is gone; -1 while not booting out
}

func newFakeLaunchd() *fakeLaunchd {
	return &fakeLaunchd{jobs: map[string]*fakeJob{}, disabled: map[string]bool{}, refuse: map[string]int{}}
}

var _ exec.Runner = (*fakeLaunchd)(nil)

func (f *fakeLaunchd) Look(name string) (string, error) { return name, nil }

func (f *fakeLaunchd) exit(argv []string, code int, stderr string) (exec.Result, error) {
	return exec.Result{ExitCode: code, Stderr: stderr}, &exec.ExitError{Argv: argv, ExitCode: code, Stderr: stderr}
}

func (f *fakeLaunchd) Run(ctx context.Context, cmd exec.Command) (exec.Result, error) {
	if err := ctx.Err(); err != nil {
		return exec.Result{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	args := cmd.Argv[1:]
	if args[0] != "print" && args[0] != "print-disabled" {
		f.calls = append(f.calls, strings.Join(args, " "))
	}
	if code, ok := f.refuse[args[0]]; ok {
		return f.exit(cmd.Argv, code, args[0]+" refused")
	}
	target := args[len(args)-1]
	label := strings.TrimPrefix(target, "system/")
	job := f.jobs[label]
	switch args[0] {
	case "bootstrap":
		label = strings.TrimSuffix(filepath.Base(target), ".plist")
		if f.jobs[label] != nil {
			return f.exit(cmd.Argv, 5, "Bootstrap failed: 5: Input/output error")
		}
		data, err := os.ReadFile(target)
		if err != nil {
			return f.exit(cmd.Argv, 2, err.Error())
		}
		runs := strings.Contains(string(data), "<key>RunAtLoad</key>") || strings.Contains(string(data), "<key>KeepAlive</key>")
		f.jobs[label] = &fakeJob{path: target, running: runs, leaving: -1}
	case "bootout":
		if job == nil {
			return f.exit(cmd.Argv, 113, "Boot-out failed: 113: Could not find service")
		}
		job.running, job.leaving = false, f.lingers
	case "print":
		if job == nil {
			return f.exit(cmd.Argv, 113, fmt.Sprintf("Could not find service %q in domain for system", label))
		}
		state := "not running"
		if job.running {
			state = "running"
		}
		if job.leaving == 0 {
			delete(f.jobs, label)
		} else if job.leaving > 0 {
			job.leaving--
		}
		return exec.Result{Stdout: fmt.Sprintf("system/%s = {\n\tpath = %s\n\tstate = %s\n}\n", label, job.path, state)}, nil
	case "print-disabled":
		var b strings.Builder
		b.WriteString("disabled services = {\n")
		for _, l := range slices.Sorted(maps.Keys(f.disabled)) {
			state := "enabled"
			if f.disabled[l] {
				state = "disabled"
			}
			fmt.Fprintf(&b, "\t%q => %s\n", l, state)
		}
		b.WriteString("}\n")
		return exec.Result{Stdout: b.String()}, nil
	case "enable":
		f.disabled[label] = false
	case "disable":
		f.disabled[label] = true
	case "kickstart":
		if job == nil {
			return f.exit(cmd.Argv, 113, "Could not find service")
		}
		job.running = true
	}
	return exec.Result{}, nil
}

func (f *fakeLaunchd) took() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	return out
}

// newTestManager is a manager of the "demo" installation over directories
// under the test's, giving each log file to this process's own uid and gid.
func newTestManager(t *testing.T, f *fakeLaunchd) *manager {
	t.Helper()
	root := t.TempDir()
	return &manager{
		ctl:       launchctl.New(f, launchctl.Path),
		product:   "demo",
		daemonDir: filepath.Join(root, "LaunchDaemons"),
		ownDir:    filepath.Join(root, "var", "launchd"),
		logDir:    filepath.Join(root, "var", "logs"),
		ids: func(context.Context, string, string) (int, int, error) {
			return os.Getuid(), os.Getgid(), nil
		},
		poll:  time.Millisecond,
		grace: 50 * time.Millisecond,
	}
}
