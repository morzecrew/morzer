package cli

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/jsonout"
)

// With --output, a task's output goes through as it printed it, and the
// invocation exits with the task's own status (RFC 0035 decisions 12 and 21).
func TestATasksOutputAndExitCodeAreItsOwn(t *testing.T) {
	var out, errOut bytes.Buffer
	app := &App{Stream: ui.Streams{Out: &out, Err: &errOut}}
	run := ops.TaskRun{Task: "report", Service: "app", ExitCode: new(4), Stdout: "rows: 40", Stderr: "warning: slow"}
	failed := domain.RuntimeError(nil, "task report, the service \"app\", exited with code 4")

	err := app.finishTask(run, failed, true, false)

	if got := exitCodeFor(err); got != 4 {
		t.Errorf("exit %d, want the task's own 4", got)
	}
	if !silentFailure(err) {
		t.Error("the step's error, already on the screen, would be printed twice")
	}
	if out.String() != "rows: 40\n" {
		t.Errorf("stdout is %q, want the task's own, ended", out.String())
	}
	if errOut.String() != "warning: slow\n" {
		t.Errorf("stderr is %q, want the task's own, ended", errOut.String())
	}
}

// Output the runtime cut is followed by a warning, on stderr so a report piped
// to a file is not changed by it.
func TestATaskWhoseOutputWasCutIsFollowedByAWarning(t *testing.T) {
	var out, errOut bytes.Buffer
	app := &App{Stream: ui.Streams{Out: &out, Err: &errOut}}

	if err := app.finishTask(ops.TaskRun{Stdout: "row 1", Truncated: true}, nil, true, false); err != nil {
		t.Fatal(err)
	}
	if out.String() != "row 1\n" {
		t.Errorf("stdout is %q, want the task's own and nothing else", out.String())
	}
	if !strings.Contains(errOut.String(), "output is cut short") {
		t.Errorf("stderr says nothing of the cut: %q", errOut.String())
	}

	errOut.Reset()
	_ = app.finishTask(ops.TaskRun{Stdout: "row 1"}, nil, true, false)
	if errOut.Len() != 0 {
		t.Errorf("a whole output was warned about: %q", errOut.String())
	}

	// A failure's last lines are the last of what was kept, not of what the
	// task printed, so they carry the warning too.
	errOut.Reset()
	failed := domain.RuntimeError(nil, "task seed, the service \"app\", exited with code 3")
	_ = app.finishTask(ops.TaskRun{ExitCode: new(3), Stderr: "early line", Truncated: true}, failed, false, false)
	if !strings.Contains(errOut.String(), "output is cut short") {
		t.Errorf("a failure's lines from cut output carried no warning: %q", errOut.String())
	}
}

// A refusal before the task ran carries no exit code of the task's, and keeps
// the manager's own.
func TestARefusedTaskKeepsTheManagersExitCode(t *testing.T) {
	app := &App{Stream: ui.Streams{Out: &bytes.Buffer{}, Err: &bytes.Buffer{}}}
	refusal := domain.Usage("task seed takes no arguments")

	err := app.finishTask(ops.TaskRun{}, refusal, false, false)
	if got := exitCodeFor(err); got != domain.ExitUsage {
		t.Errorf("exit %d, want usage", got)
	}
	if silentFailure(err) {
		t.Error("a refusal nothing has printed would be silent")
	}
}

// With --json, stdout is the envelope and nothing else.
func TestATasksOutputStaysInTheEnvelope(t *testing.T) {
	var out bytes.Buffer
	app := &App{json: jsonout.New(jsonout.Options{Out: &out}), Stream: ui.Streams{Out: &out, Err: &out}}

	for _, output := range []bool{false, true} {
		if err := app.finishTask(ops.TaskRun{Stdout: "rows: 40"}, nil, output, false); err != nil {
			t.Fatal(err)
		}
	}
	if out.Len() != 0 {
		t.Errorf("the task's output was written beside the envelope: %q", out.String())
	}
}

// Without --output, a task that succeeded prints nothing of its own: the
// operation's result is the answer, and its streams are for whoever asks.
func TestATaskPrintsNothingOfItsOwnUnlessAsked(t *testing.T) {
	var out, errOut bytes.Buffer
	app := &App{Stream: ui.Streams{Out: &out, Err: &errOut}}

	run := ops.TaskRun{Task: "seed", Service: "app", Stdout: "workspace: demo", Stderr: "[envfile] A <- A_FILE", Truncated: true}
	if err := app.finishTask(run, nil, false, false); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Errorf("a task nobody asked to hear printed:\n--- stdout ---\n%s--- stderr ---\n%s", out.String(), errOut.String())
	}
}

// A task that failed shows the end of its stderr, so the operator sees why
// without running it again, and nothing of its stdout.
func TestAFailedTaskShowsTheEndOfItsStderr(t *testing.T) {
	var out, errOut bytes.Buffer
	app := &App{Stream: ui.Streams{Out: &out, Err: &errOut}}

	var lines []string
	for i := 1; i <= taskFailureTailLines+5; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	run := ops.TaskRun{Task: "seed", Service: "app", ExitCode: new(3), Stdout: "rows: 40", Stderr: strings.Join(lines, "\n") + "\n"}
	failed := domain.RuntimeError(nil, "task seed, the service \"app\", exited with code 3")

	err := app.finishTask(run, failed, false, false)

	if got := exitCodeFor(err); got != 3 {
		t.Errorf("exit %d, want the task's own 3", got)
	}
	if out.Len() != 0 {
		t.Errorf("a failed task's stdout was printed: %q", out.String())
	}
	want := strings.Join(lines[len(lines)-taskFailureTailLines:], "\n") + "\n"
	if errOut.String() != want {
		t.Errorf("stderr is %q, want the last %d lines of the task's: %q", errOut.String(), taskFailureTailLines, want)
	}
}

// --verbose printed the output as it arrived, so the end does not print it
// again; --output still does, because it was asked for.
func TestVerboseDoesNotPrintATasksOutputTwice(t *testing.T) {
	var out, errOut bytes.Buffer
	app := &App{Flags: globalFlags{verbose: true}, Stream: ui.Streams{Out: &out, Err: &errOut}}
	run := ops.TaskRun{Task: "seed", Service: "app", ExitCode: new(3), Stdout: "rows: 40", Stderr: "boom"}
	failed := domain.RuntimeError(nil, "task seed, the service \"app\", exited with code 3")

	_ = app.finishTask(run, failed, false, true)
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Errorf("--verbose printed the output again:\n--- stdout ---\n%s--- stderr ---\n%s", out.String(), errOut.String())
	}

	_ = app.finishTask(run, failed, true, true)
	if out.String() != "rows: 40\n" || errOut.String() != "boom\n" {
		t.Errorf("--verbose --output did not print the output: stdout %q, stderr %q", out.String(), errOut.String())
	}
}

// A runtime that reads the output back after the run, Quadlet's or launchd's,
// streams none of it, so --verbose printed nothing and a failure still shows
// the end of its stderr (RFC 0035 decision 21).
func TestVerboseShowsAFailureWhatItDidNotStream(t *testing.T) {
	var out, errOut bytes.Buffer
	app := &App{Flags: globalFlags{verbose: true}, Stream: ui.Streams{Out: &out, Err: &errOut}}
	run := ops.TaskRun{Task: "seed", Service: "app", ExitCode: new(3), Stdout: "rows: 40", Stderr: "boom"}
	failed := domain.RuntimeError(nil, "task seed, the service \"app\", exited with code 3")

	_ = app.finishTask(run, failed, false, false)
	if out.Len() != 0 || errOut.String() != "boom\n" {
		t.Errorf("want the end of stderr alone: stdout %q, stderr %q", out.String(), errOut.String())
	}
}

// Under Quadlet the task's own output is read back once it ends, while
// Podman's pulls and systemctl stream as they run: --verbose printed lines,
// none of them the task's, and a failure still shows the end of its stderr.
// Under Compose the task's stderr streams with the rest, and is not shown
// twice.
func TestVerboseCountsOnlyTheTaskStderrItPrinted(t *testing.T) {
	var seen verboseLines
	seen.saw(events.StepOutput("", "", "Trying to pull docker.io/library/demo:1.0..."))
	if seen.printed("warn\nboom\n") {
		t.Error("a pull's progress was taken for the task's stderr")
	}
	seen.saw(events.StepOutput("", "", "boom"))
	if !seen.printed("warn\nboom\n") {
		t.Error("stderr --verbose printed as it arrived would be shown again")
	}
}

// A task prints what it likes: a line runs to the runner's 4 MiB, and lines
// keep streaming past the 256 KiB it keeps. What --verbose remembers of them
// to compare one line at the end stays small however long they are.
func TestVerboseRemembersLittleOfLongLines(t *testing.T) {
	var seen verboseLines
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := range 64 {
		seen.saw(events.StepOutput("", "", strings.Repeat(string(rune('a'+i%26)), 1<<20)))
	}
	seen.saw(events.StepOutput("", "", "boom"))
	runtime.GC()
	runtime.ReadMemStats(&after)
	if grew := int64(after.HeapAlloc) - int64(before.HeapAlloc); grew > 16<<20 {
		t.Errorf("64 lines of 1 MiB kept %d MiB", grew>>20)
	}
	if !seen.printed("warn\nboom\n") {
		t.Error("the last line printed was forgotten")
	}
}

// A task that ran out of time has no exit code of its own, and shows what it
// printed until then as a task that exited does; the invocation exits with the
// manager's code for the timeout, which is printed after it.
func TestATaskThatTimedOutShowsTheEndOfItsStderr(t *testing.T) {
	var out, errOut bytes.Buffer
	app := &App{Stream: ui.Streams{Out: &out, Err: &errOut}}
	run := ops.TaskRun{Task: "seed", Service: "app", Stdout: "rows: 40", Stderr: "waiting for the lock"}
	timedOut := domain.RuntimeError(nil, "docker compose run timed out after 2m0s")

	err := app.finishTask(run, timedOut, false, false)

	if got := exitCodeFor(err); got != domain.ExitCode(timedOut) {
		t.Errorf("exit %d, want the manager's %d", got, domain.ExitCode(timedOut))
	}
	if silentFailure(err) {
		t.Error("the timeout, which nothing has printed, would be silent")
	}
	if out.Len() != 0 || errOut.String() != "waiting for the lock\n" {
		t.Errorf("want the end of stderr alone: stdout %q, stderr %q", out.String(), errOut.String())
	}
}
