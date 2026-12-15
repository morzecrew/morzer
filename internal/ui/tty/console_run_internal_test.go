package tty

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// Spec 0085 P2: a reviewed command runs in place, as the console's child,
// drawn from its event stream in a panel that h hides and o opens again.

// backupPlan is a backup's reviewed plan: two steps.
var backupPlan = []ReviewStep{{ID: "take", Description: "Take the backup", WillRun: true}, {ID: "verify", Description: "Verify it", WillRun: true}}

func demoStatus() ops.Status {
	return ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0"), PreviousRelease: release("1.1.0"),
		Services: []ports.ServiceState{{Name: "web", State: "running"}}}
}

// reviewed is demo's Overview with its backup reviewed, not yet run.
func reviewed(t *testing.T, review ConsoleReview) (*consoleModel, *fakeAct) {
	t.Helper()
	f := &fakeAct{actions: []ConsoleAction{backup}, review: review, dir: t.TempDir()}
	m := overviewWith(t, f, demoStatus())
	drain(m, m.key("b"))
	require.NotNil(t, m.acting)
	require.Equal(t, actReview, m.acting.stage)
	return m, f
}

// running is demo's backup, reviewed against plan and started.
func runningConsole(t *testing.T, plan []ReviewStep) (*consoleModel, *fakeAct) {
	t.Helper()
	m, f := reviewed(t, ConsoleReview{Plan: "would run", Passed: true, Steps: plan})
	press(m, "y")
	require.NotNil(t, m.run, "the command runs in place")
	return m, f
}

// emit writes lines to the run's stream and reads it, as the next tick does.
func emit(t *testing.T, m *consoleModel, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(m.run.files.Stream, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	for _, l := range lines {
		_, err = f.WriteString(l + "\n")
		require.NoError(t, err)
	}
	require.NoError(t, f.Close())
	tailed(m)
}

func tailed(m *consoleModel) tea.Cmd {
	r := m.run
	_, cmd := m.Update(readStream(r, r.files.Stream, r.offset, r.partial))
	return cmd
}

func event(e events.Event) string {
	b, err := json.Marshal(e)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// ended writes the run's envelope, has it exit, and reads the stream's end.
func ended(t *testing.T, m *consoleModel, envelope string, exit error) tea.Cmd {
	t.Helper()
	require.NoError(t, os.WriteFile(m.run.files.Result, []byte(envelope), 0o600))
	m.Update(runExitedMsg{run: m.run, err: exit})
	return tailed(m)
}

func started(id string, i int) string {
	return event(events.Event{Kind: events.KindStepStarted, OpID: "op_1", StepID: id, StepIndex: i, StepCount: 2,
		Description: backupPlan[min(i, 1)].Description})
}

// startedAs is step id started at index i of n, described as desc.
func startedAs(id string, i, n int, desc string) string {
	return event(events.Event{Kind: events.KindStepStarted, OpID: "op_1", StepID: id, StepIndex: i, StepCount: n, Description: desc})
}

func finished(id string, d time.Duration, err *domain.Error) string {
	status := domain.StepSucceeded
	if err != nil {
		status = domain.StepFailed
	}
	return event(events.Event{Kind: events.KindStepFinished, OpID: "op_1", StepID: id, Status: string(status), Duration: d, Err: err})
}

var opStarted = event(events.Event{Kind: events.KindOperationStarted, OpID: "op_1", OpType: domain.OpTypeBackup,
	StepCount: 2, Steps: []string{"Take the backup", "Verify it"}})

// Rows 10, 11, 13 and 14, and p2#6: the panel is drawn from the stream as it
// grows, counts the reviewed plan's steps, says how long the rest took last
// time, and at the end reads the envelope, removes both files and reads the
// installation again.
func TestARunIsDrawnFromItsStream(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	assert.Nil(t, m.acting, "the review closes on the run")
	answer(m, panelHistory, ops.History{Operations: []domain.OperationRecord{{ID: "op_0", Type: domain.OpTypeBackup,
		Status: domain.StatusSucceeded, Steps: []domain.StepRecord{
			{ID: "take", Status: domain.StepSucceeded, DurationMS: 3000}, {ID: "verify", Status: domain.StepSucceeded, DurationMS: 5000}}}}}, nil)
	screen := shown(m)
	assert.Contains(t, screen, "Backing up · demo")
	assert.Contains(t, screen, "Hide  h")
	assert.Contains(t, screen, "Copy log  y")
	assert.Contains(t, screen, "starting · 0:00", "no step yet, so none is counted")
	assert.Contains(t, screen, "· Verify it", "the reviewed plan, pending, until the stream lists its steps")

	// The run has a step its review did not plan: it is drawn, and not
	// counted (row 13).
	emit(t, m, event(events.Event{Kind: events.KindOperationStarted, OpID: "op_1", OpType: domain.OpTypeBackup,
		StepCount: 3, Steps: []string{"Take the backup", "Something else", "Verify it"}}),
		startedAs("take", 0, 3, "Take the backup"), event(events.Event{Kind: events.KindStepOutput, StepID: "take", Message: "copying volumes"}),
		"level=INFO msg=\"a log record\"")
	screen = shown(m)
	assert.Contains(t, screen, "step 1 of 2")
	assert.Contains(t, screen, "~8 s left", "the steps not finished, as long as they took last time")
	assert.Contains(t, screen, "copying volumes", "the step's output beside the steps")
	assert.NotContains(t, screen, "a log record")

	emit(t, m, finished("take", 3*time.Second, nil), startedAs("unlisted", 1, 3, "Something else"))
	assert.Contains(t, shown(m), "Something else", "a step the plan did not list is drawn")
	assert.Contains(t, shown(m), "step 1 of 2", "and not counted")

	emit(t, m, finished("unlisted", time.Second, nil), startedAs("verify", 2, 3, "Verify it"))
	screen = shown(m)
	assert.Contains(t, screen, "step 2 of 2")
	assert.Contains(t, screen, "~5 s left")
	assert.Contains(t, screen, "✓ Take the backup  3 s")

	emit(t, m, finished("verify", 5*time.Second, nil))
	before := m.handovers
	stream, result := m.run.files.Stream, m.run.files.Result
	assert.NotNil(t, ended(t, m, `{"ok":true}`, nil), "the installation is read again")
	assert.Equal(t, before+1, m.handovers, "a read out across the run is read again")
	screen = shown(m)
	assert.Contains(t, screen, "Backed up · demo")
	assert.Contains(t, screen, "Close  enter")
	assert.Contains(t, screen, "Read the log  l")
	for _, f := range []string{stream, result} {
		_, err := os.Stat(f)
		assert.True(t, errors.Is(err, os.ErrNotExist), "row 11: %s is removed once read", f)
	}
	press(m, "enter")
	assert.Nil(t, m.run, "Close ends it")
}

// Rows 14 and 15: a failed run says where, what the envelope's error says and
// its hint; its log is its primary button, and y copies the error.
func TestAFailedRunSaysWhy(t *testing.T) {
	m, f := runningConsole(t, backupPlan)
	emit(t, m, opStarted, started("take", 0), finished("take", time.Second, nil), started("verify", 1),
		finished("verify", time.Second, &domain.Error{Message: "checksum mismatch"}))
	ended(t, m, `{"ok":false,"error":{"code":"backup_failed","category":"internal","message":"the backup did not verify",`+
		`"hint":"take another with morzer backup"}}`, errors.New("exit status 1"))
	screen := shown(m)
	assert.Contains(t, screen, "Backup failed · demo")
	assert.Contains(t, screen, "failed at step 2")
	assert.Contains(t, screen, "checksum mismatch", "the step's own error")
	assert.Contains(t, screen, "take another with morzer backup", "the envelope's hint")
	for _, b := range []string{"Read the log  l", "Copy error  y", "Close  esc"} {
		assert.Contains(t, screen, b)
	}
	press(m, "y")
	assert.Equal(t, "copied: the backup did not verify\ntake another with morzer backup", m.outcome)

	// z rolls back only from a run that did what it was asked: a failed one
	// neither draws the hint nor takes the key, its release read again or not.
	answer(m, panelStatus, demoStatus(), nil)
	f.actions = append(f.actions, ConsoleAction{Label: "rollback to 1.1.0", Args: []string{"rollback", "--to=1.1.0"}, Line: "morzer rollback --to=1.1.0"})
	assert.NotContains(t, shown(m), "z roll back")
	reviews := len(f.reviewed)
	drain(m, m.key("z"))
	require.NotNil(t, m.run, "z does nothing on a failed run")
	assert.Len(t, f.reviewed, reviews)
	press(m, "enter")
	require.True(t, m.run.reading, "enter is its primary: the log")
	assert.Contains(t, shown(m), "[2/2] Verify it", "the log is the run as plain mode prints it (p2#5)")
	press(m, "esc")
	assert.False(t, m.run.reading)
	press(m, "esc")
	assert.Nil(t, m.run)
}

// A run that wrote no envelope says what it said last, not a log record: sudo
// refusing, a crash.
func TestARunWithoutAnEnvelopeSaysWhatItSaid(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	emit(t, m, "sudo: a password is required", "level=WARN msg=after")
	ended(t, m, "", errors.New("exit status 1"))
	screen := shown(m)
	assert.Contains(t, screen, "Backup failed")
	assert.Contains(t, screen, "sudo: a password is required")
	assert.NotContains(t, screen, "msg=after")
}

// Row 41: a stream with no step events is one step, the command's.
func TestARunWithoutStepsIsOneStep(t *testing.T) {
	m, _ := runningConsole(t, nil)
	assert.Contains(t, shown(m), "Back up  0 s")
	assert.NotContains(t, shown(m), "step 0", "no plan, nothing counted")
	ended(t, m, `{"ok":true}`, nil)
	assert.Contains(t, shown(m), "✓ Back up")
}

// Rows 16 and 49: h hides the run; the header, the rail and Activity say it
// goes; o, a click on the chip, or Activity's button opens it; a run that ends
// hidden is marked until it is opened.
func TestAHiddenRunIsChippedAndOpenedAgain(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	emit(t, m, opStarted, started("take", 0))
	press(m, "h")
	assert.True(t, m.run.hidden)
	lines := strings.Split(shown(m), "\n")
	assert.Contains(t, lines[0], "demo · backup 1 of 2 · 0:00  o open")
	assert.Contains(t, shown(m), "backing up · 1 of 2", "the rail row")

	m.jumpTo(viewActivity)
	answer(m, panelHistory, ops.History{Total: 2, Operations: []domain.OperationRecord{
		{ID: "op_1", Type: domain.OpTypeBackup, Status: domain.StatusRunning},
		{ID: "op_0", Type: domain.OpTypeRestart, Status: domain.StatusSucceeded},
	}}, nil)
	rows := m.listRows(int(viewActivity))
	require.Len(t, rows, 2, "the run's own journal row is not drawn twice (p2#13)")
	assert.Equal(t, runRowKey, rows[0].key, "the run is Activity's first row")
	assert.Equal(t, "demo/op_0", rows[1].key)
	assert.Contains(t, shown(m), "Open the run  o")
	press(m, "o")
	assert.False(t, m.run.hidden)

	press(m, "h")
	ended(t, m, `{"ok":true}`, nil)
	assert.True(t, m.run.hidden, "a run that ends hidden stays hidden")
	head := strings.Split(shown(m), "\n")[0]
	assert.Contains(t, head, "✓ demo · backup · 0:00  o open")
	pressAt(m, m.width-3, 0)
	assert.False(t, m.run.hidden, "a click on the chip opens it")
	assert.Contains(t, shown(m), "Backed up · demo")
}

// Row 17: one run at a time. A write button is faint and, pressed, says which
// runs; a review's command refuses the same way. Reads go on.
func TestOneRunAtATime(t *testing.T) {
	m, f := runningConsole(t, backupPlan)
	press(m, "h")
	i := slices.IndexFunc(m.buttons(), func(b button) bool { return b.key == "b" })
	require.GreaterOrEqual(t, i, 0)
	assert.True(t, m.buttons()[i].faint)
	assert.Nil(t, press(m, "b"))
	assert.Nil(t, m.acting, "no review opens")
	assert.Equal(t, "one at a time: backup", m.outcome)

	reviews := len(f.reviewed)
	drain(m, m.key("ctrl+p"))
	drain(m, m.key("enter"))
	require.NotNil(t, m.acting)
	assert.Equal(t, actMenu, m.acting.stage, "the palette's command is not reviewed")
	assert.Len(t, f.reviewed, reviews, "no dry run")
	assert.Contains(t, shown(m), "one at a time: backup")
	press(m, "esc")
	assert.Nil(t, press(m, "R"), "R neither")
	assert.Len(t, f.handed, 1, "nothing else starts")
	assert.NotNil(t, press(m, "r"), "reads go on")
}

// Row 19, p2#7 and p2#11: q, or ctrl+c, while it runs asks; Wait keeps the
// console, the run shown, until it ends, when q quits at once; Leave it
// running quits now; esc stays.
func TestQuittingWhileItRunsAsks(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	press(m, "h")
	assert.Nil(t, press(m, "q"))
	require.True(t, m.run.asking)
	screen := shown(m)
	assert.Contains(t, screen, "Wait  enter")
	assert.Contains(t, screen, "Leave it running  q")
	press(m, "esc")
	assert.False(t, m.run.asking)
	assert.Nil(t, press(m, "ctrl+c"), "ctrl+c asks as q does")
	require.True(t, m.run.asking)
	press(m, "enter")
	assert.False(t, m.run.asking)
	assert.False(t, m.run.hidden, "the run is shown while it is waited for")
	ended(t, m, `{"ok":true}`, nil)
	assert.Contains(t, shown(m), "Backed up · demo", "what it did is read before the console goes")
	cmd := press(m, "q")
	require.NotNil(t, cmd)
	assert.IsType(t, tea.QuitMsg{}, cmd(), "once it ended, q quits at once")

	m, _ = runningConsole(t, backupPlan)
	press(m, "q")
	cmd = press(m, "q")
	require.NotNil(t, cmd)
	assert.IsType(t, tea.QuitMsg{}, cmd(), "Leave it running quits now")
}

// Row 9: the review's buttons. The command is the first, only once the review
// passed; tab and the arrows move; enter or a click presses; y still runs.
func TestTheReviewsButtons(t *testing.T) {
	m, f := reviewed(t, ConsoleReview{Plan: "would run", Passed: true})
	screen := shown(m)
	assert.Contains(t, screen, "▸ Back up  enter")
	assert.Contains(t, screen, "Copy command  c")
	assert.Contains(t, screen, "Cancel  esc")
	assert.Contains(t, screen, "Back up demo", "the title is the action and the installation")

	press(m, "tab")
	assert.Equal(t, 1, m.reviewButton())
	screen = shown(m)
	assert.Contains(t, screen, "[› Copy command  c]", "the button tab is on is marked")
	assert.Contains(t, screen, "[▸ Back up  enter]", "the command is still the primary")
	press(m, "enter")
	assert.Equal(t, "copied: "+backup.Line, m.acting.note, "enter presses the button tab is on")
	assert.Empty(t, f.handed)
	press(m, "left")
	press(m, "enter")
	assert.Len(t, f.handed, 1, "enter on the command runs it")

	m, _ = reviewed(t, ConsoleReview{Plan: "would run", Passed: true})
	d := m.reviewBox()
	cancel := d.spans[len(d.spans)-1]
	pressAt(m, cancel[0], d.y)
	assert.Nil(t, m.acting, "a click presses Cancel")

	m, _ = reviewed(t, ConsoleReview{Plan: "error: the lock is held"})
	assert.NotContains(t, shown(m), "▸ Back up  enter", "a review that did not pass has no command")
	assert.Contains(t, shown(m), "[› Copy command  c]", "nor a primary: tab is on Copy")
	for _, b := range m.reviewButtons() {
		assert.False(t, b.main, b.label)
	}
}

// Row 12: a command that needs root has sudo's credentials first; a failed
// sudo -v ends the action with sudo's words and runs nothing.
func TestARootCommandHasSudosCredentialsFirst(t *testing.T) {
	for _, cached := range []bool{false, true} {
		m, f := reviewed(t, ConsoleReview{Plan: "would run", Passed: true})
		m.acting.review.Action.Sudo = true
		asked := 0
		m.act.Elevate = func(context.Context) (HandOverCommand, error) {
			asked++
			if cached {
				return nil, nil
			}
			return sudoV{}, nil
		}
		next := press(m, "y")
		require.Equal(t, 1, asked)
		if cached {
			require.NotNil(t, next)
			m.Update(next())
			assert.Len(t, f.handed, 1, "sudo -n has them: the run starts")
			continue
		}
		require.NotNil(t, next, "sudo -v is given the terminal")
		assert.True(t, m.handing.Load())
		assert.Empty(t, f.handed)
		m.Update(elevatedMsg{gen: m.acting.gen, err: errors.New("sudo: 3 incorrect password attempts")})
		assert.False(t, m.handing.Load())
		assert.Contains(t, shown(m), "sudo: 3 incorrect password attempts")
		assert.Nil(t, press(m, "y"), "nothing to run")
		assert.Empty(t, f.handed)
	}
}

// sudoV stands for sudo -v given the terminal.
type sudoV struct{}

func (sudoV) Run() error          { return nil }
func (sudoV) SetStdin(io.Reader)  {}
func (sudoV) SetStdout(io.Writer) {}
func (sudoV) SetStderr(io.Writer) {}

// standIn is a stand-in morzer (§6): a child writing a scripted JSONL stream
// on its standard error and its envelope on its standard output, to the
// run's two files, as started gives them.
const standIn = `#!/bin/sh
e() { echo "$1" >&2; }
e '{"kind":"operation.started","operation_id":"op_1","operation_type":"backup","step_count":2,"steps":["Take the backup","Verify it"]}'
e '{"kind":"step.started","operation_id":"op_1","step_id":"take","description":"Take the backup","step_count":2}'
e '{"kind":"step.progress","operation_id":"op_1","step_id":"take","progress":0.64,"detail":"41 of 64 MB"}'
while [ ! -e "$1" ]; do sleep 0.05; done
e '{"kind":"step.finished","operation_id":"op_1","step_id":"take","status":"succeeded","duration_ms":2000000000}'
e '{"kind":"step.started","operation_id":"op_1","step_id":"verify","description":"Verify it","step_index":1,"step_count":2}'
e '{"kind":"step.finished","operation_id":"op_1","step_id":"verify","status":"succeeded","duration_ms":1000000000}'
echo '{"ok":true}'
`

// §6: a stand-in morzer drives the panel: it counts the plan's steps, draws
// progress, hides and opens again, and shows done; quitting during the run
// leaves the stand-in running.
func TestAStandInDrivesThePanel(t *testing.T) {
	m, f := reviewed(t, ConsoleReview{Plan: "would run", Passed: true, Steps: backupPlan})
	script, gate := f.dir+"/morzer", f.dir+"/go-on"
	require.NoError(t, os.WriteFile(script, []byte(standIn), 0o700)) //nolint:gosec // a stand-in
	var child *exec.Cmd
	m.act.Run = func(context.Context, string, ConsoleReview) (ConsoleRun, error) {
		run := f.files()
		out, err := os.OpenFile(run.Result, os.O_WRONLY, 0)
		require.NoError(t, err)
		stream, err := os.OpenFile(run.Stream, os.O_WRONLY, 0)
		require.NoError(t, err)
		child = exec.Command(script, gate) //nolint:gosec // the stand-in
		child.Stdout, child.Stderr = out, stream
		require.NoError(t, child.Start())
		_ = out.Close()
		_ = stream.Close()
		run.Wait = child.Wait
		return run, nil
	}
	press(m, "y")
	require.NotNil(t, m.run)
	t.Cleanup(func() { _ = child.Process.Kill() })
	require.Eventually(t, func() bool { tailed(m); return strings.Contains(shown(m), "41 of 64 MB") }, 5*time.Second, 20*time.Millisecond)
	screen := shown(m)
	assert.Contains(t, screen, "step 1 of 2")
	assert.Contains(t, screen, "▰▰▰▰▰▰▱▱▱▱ 41 of 64 MB", "the step's progress")

	press(m, "h")
	assert.Contains(t, strings.Split(shown(m), "\n")[0], "backup 1 of 2")
	press(m, "o")
	assert.Contains(t, shown(m), "Backing up · demo")

	press(m, "q")
	quit := press(m, "q")
	require.NotNil(t, quit)
	assert.IsType(t, tea.QuitMsg{}, quit())
	assert.NoError(t, child.Process.Signal(syscall.Signal(0)), "the stand-in runs on once the console quits")

	require.NoError(t, os.WriteFile(gate, nil, 0o600))
	m.Update(runExitedMsg{run: m.run, err: m.run.files.Wait()})
	require.Eventually(t, func() bool { tailed(m); return m.run.ended }, 5*time.Second, 20*time.Millisecond)
	screen = shown(m)
	assert.Contains(t, screen, "Backed up · demo")
	assert.Contains(t, screen, "✓ Verify it  1 s")
}

// Row 2: a setup that needs root has sudo -v ask too, and is then handed the
// terminal; sudo never asks it for the password.
func TestASetupThatNeedsRootHasSudosCredentialsFirst(t *testing.T) {
	m, f := reviewed(t, ConsoleReview{Plan: "would run", Passed: true})
	m.acting.setup, m.acting.review.Action.Sudo = true, true
	asked := 0
	m.act.Elevate = func(context.Context) (HandOverCommand, error) { asked++; return nil, nil }
	next := press(m, "y")
	require.Equal(t, 1, asked)
	require.NotNil(t, next)
	m.Update(next())
	require.Len(t, f.handed, 1, "then the setup is handed the terminal")
}

// p2#4: done, beside the steps is what now holds, read again since it ended:
// the release, the services, the newest backup, and z to roll back, which
// reviews the rollback. The status line says how long its down steps took.
func TestADoneRunSaysWhatNowHolds(t *testing.T) {
	m, f := runningConsole(t, []ReviewStep{{ID: "recreate-services", Description: "Re-create web", WillRun: true}})
	emit(t, m, event(events.Event{Kind: events.KindOperationStarted, OpID: "op_1", StepCount: 1, Steps: []string{"Re-create web"}}),
		startedAs("recreate-services", 0, 1, "Re-create web"), finished("recreate-services", 8*time.Second, nil),
		event(events.Event{Kind: events.KindOperationFinished, OpID: "op_1", Status: "succeeded", Duration: 9 * time.Second}))
	m.now = func() time.Time { return consoleClock.Add(time.Second) }
	ended(t, m, `{"ok":true}`, nil)
	assert.Contains(t, shown(m), "reading what now holds", "the status read before it ended is not what holds")
	st := demoStatus()
	st.LastBackup = &ops.BackupSummary{At: domain.Time{Time: consoleClock}}
	m.Update(panelMsg{slot: m.observation(panelKey{"demo", panelStatus}).slot, key: panelKey{"demo", panelStatus}, gen: m.gen, value: st, at: m.now()})
	screen := shown(m)
	assert.Contains(t, screen, "9 s · web down 8 s", "the engine's own total")
	assert.Contains(t, screen, "release 1.2.0")
	assert.Contains(t, screen, "web running")
	assert.Contains(t, screen, "backup 1 s ago")
	assert.Contains(t, screen, "z roll back to 1.1.0")
	f.actions = append(f.actions, ConsoleAction{Label: "rollback to 1.1.0", Args: []string{"rollback", "--to=1.1.0"}, Line: "morzer rollback --to=1.1.0"})
	drain(m, m.key("z"))
	assert.Nil(t, m.run, "z closes the run")
	require.NotEmpty(t, f.reviewed)
	assert.Equal(t, []string{"rollback", "--to=1.1.0"}, f.reviewed[len(f.reviewed)-1].Args)
}
