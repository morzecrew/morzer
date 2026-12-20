package launchd

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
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
// a label launchd does not have prints and boots out with 113. A job whose
// label ends `.run` is a task: a kickstart runs it at once, writing task's
// streams to the files its plist names and ending with its exit.
type fakeLaunchd struct {
	mu       sync.Mutex
	jobs     map[string]*fakeJob
	disabled map[string]bool
	calls    []string
	lingers  int
	// refuse makes a subcommand exit with the code it maps to; "dscl ATTR"
	// makes a dscl write of ATTR exit so.
	refuse map[string]int
	task   fakeTask
	// plists is each plist as it was bootstrapped, by label.
	plists  map[string]string
	nextPid int
	// psGone has ps find none of the pids it is given.
	psGone bool
	// dir is the host's directory, by kind, name and attribute, and wrote
	// each dscl call that changed it.
	dir   map[string]map[string]map[string]string
	wrote []string
}

// fakeTask is what a task's run does: what it writes, how it ends, or that
// launchd cannot spawn it, or that it never ends.
type fakeTask struct {
	stdout, stderr string
	exit           string
	spawnFails     bool
	hangs          bool
	// awaited, when set, is called once, the first time print reports a
	// hanging run: the run is then being awaited, between two polls.
	awaited func()
}

type fakeJob struct {
	path     string
	running  bool
	leaving  int // prints left before it is gone; -1 while not booting out
	runs     int
	jobState string
	lastExit string
	pid      int
	// state, when set, is what print reports in place of running or not.
	state string
}

func newFakeLaunchd() *fakeLaunchd {
	return &fakeLaunchd{jobs: map[string]*fakeJob{}, disabled: map[string]bool{}, refuse: map[string]int{},
		task: fakeTask{exit: "0"}, plists: map[string]string{},
		dir: map[string]map[string]map[string]string{
			users:  {"root": {"UniqueID": "0"}},
			groups: {"wheel": {"PrimaryGroupID": "0"}, "_spare": {"PrimaryGroupID": "499"}},
		}}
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
	switch cmd.Argv[0] {
	case psPath:
		return f.ps(cmd.Argv)
	case dsclPath:
		return f.dscl(cmd.Argv)
	}
	args := cmd.Argv[1:]
	if args[0] != "print" && args[0] != "print-disabled" && args[0] != "list" {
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
		f.jobs[label] = &fakeJob{path: target, running: runs, leaving: -1, jobState: "uninitialized"}
		f.plists[label] = string(data)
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
			if job.pid == 0 {
				f.nextPid++
				job.pid = 1000 + f.nextPid
			}
		} else {
			job.pid = 0
		}
		if job.state != "" {
			state = job.state
		}
		if job.leaving == 0 {
			delete(f.jobs, label)
		} else if job.leaving > 0 {
			job.leaving--
		}
		out := fmt.Sprintf("system/%s = {\n\tpath = %s\n\tstate = %s\n\truns = %d\n\tjob state = %s\n",
			label, job.path, state, job.runs, job.jobState)
		if job.lastExit != "" {
			out += "\tlast exit code = " + job.lastExit + "\n"
		}
		if f.task.hangs && job.jobState == "running" && f.task.awaited != nil {
			f.task.awaited()
			f.task.awaited = nil
		}
		if job.pid != 0 {
			out += fmt.Sprintf("\tpid = %d\n", job.pid)
		}
		return exec.Result{Stdout: out + "}\n"}, nil
	case "list":
		var b strings.Builder
		b.WriteString("PID\tStatus\tLabel\n")
		for _, l := range slices.Sorted(maps.Keys(f.jobs)) {
			fmt.Fprintf(&b, "-\t0\t%s\n", l)
		}
		return exec.Result{Stdout: b.String()}, nil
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
		if strings.HasSuffix(label, ".run") && args[1] != "-k" {
			f.runTask(label, job)
		}
	}
	return exec.Result{}, nil
}

// ps answers `ps -o pid=,%cpu=,rss= -p <pids>` for the running jobs it is
// given, and exits 1 when it finds none of them.
func (f *fakeLaunchd) ps(argv []string) (exec.Result, error) {
	var b strings.Builder
	for _, pid := range strings.Split(argv[len(argv)-1], ",") {
		for _, job := range f.jobs {
			if !f.psGone && job.running && fmt.Sprint(job.pid) == pid {
				fmt.Fprintf(&b, "%6s   %d.5  %d\n", pid, job.pid-1000, 2048*(job.pid-1000))
			}
		}
	}
	if b.Len() == 0 {
		return f.exit(argv, 1, "")
	}
	return exec.Result{Stdout: b.String()}, nil
}

// dscl answers `dscl . -list|-create|-delete` from dir, as directory
// services do: -list names each record holding the attribute, with its value.
func (f *fakeLaunchd) dscl(argv []string) (exec.Result, error) {
	args := argv[2:]
	if code, ok := f.refuse["dscl"]; ok {
		return f.exit(argv, code, "dscl refused")
	}
	kind, name, _ := strings.Cut(strings.TrimPrefix(args[1], "/"), "/")
	records := f.dir[kind]
	switch args[0] {
	case "-list":
		var b strings.Builder
		for _, n := range slices.Sorted(maps.Keys(records)) {
			if v, ok := records[n][args[2]]; ok {
				fmt.Fprintf(&b, "%-24s%s\n", n, v)
			}
		}
		return exec.Result{Stdout: b.String()}, nil
	case "-create":
		if code, ok := f.refuse["dscl "+args[len(args)-2]]; ok && len(args) == 4 {
			return f.exit(argv, code, "dscl refused")
		}
		if records[name] == nil {
			records[name] = map[string]string{}
		}
		if len(args) == 4 {
			records[name][args[2]] = args[3]
		}
	case "-delete":
		if records[name] == nil {
			return f.exit(argv, 56, "eDSRecordNotFound")
		}
		delete(records, name)
	}
	f.wrote = append(f.wrote, strings.Join(args, " "))
	return exec.Result{}, nil
}

var plistPath = regexp.MustCompile(`<key>(StandardOutPath|StandardErrorPath)</key>\s*<string>([^<]*)</string>`)

func (f *fakeLaunchd) runTask(label string, job *fakeJob) {
	if f.task.spawnFails {
		job.running, job.jobState, job.lastExit = false, "spawn failed", "78: EX_CONFIG"
		return
	}
	// A run that never ends may print first.
	for _, m := range plistPath.FindAllStringSubmatch(f.plists[label], -1) {
		body := f.task.stdout
		if m[1] == "StandardErrorPath" {
			body = f.task.stderr
		}
		if fh, err := os.OpenFile(m[2], os.O_WRONLY|os.O_APPEND, 0); err == nil {
			_, _ = fh.WriteString(body)
			_ = fh.Close()
		}
	}
	if f.task.hangs {
		job.runs, job.jobState = job.runs+1, "running"
		return
	}
	job.running, job.runs, job.jobState, job.lastExit = false, job.runs+1, "exited", f.task.exit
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
