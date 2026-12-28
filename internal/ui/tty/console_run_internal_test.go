package tty

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// Spec 0085 P2, spec 0086 rows 18 to 20: a reviewed command runs in place, as the
// console's child, drawn from its event stream on a place of its own.

// backupPlan is a backup's reviewed plan: two steps.
var backupPlan = []ReviewStep{{ID: "take", Description: "Take the backup", WillRun: true}, {ID: "verify", Description: "Verify", WillRun: true}}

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
	// As one that stops a service, which has a place of its own (spec 0088 row 3).
	m.run.quiet = false
	m.openRun()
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
	StepCount: 2, Steps: []string{"Take the backup", "Verify"}})

// The run's place is drawn from its stream as it grows: it counts the reviewed
// plan's steps, says how long the rest took last time, keeps every step on its
// row, and at the end reads the envelope, removes both files and reads the
// installation again.
func TestARunIsDrawnFromItsStream(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	assert.Nil(t, m.acting, "the review closes on the run")
	assert.Equal(t, viewRun, m.nav.view, "the console opens on it")
	answer(m, panelHistory, ops.History{Operations: []domain.OperationRecord{{ID: "op_0", Type: domain.OpTypeBackup,
		Status: domain.StatusSucceeded, Steps: []domain.StepRecord{
			{ID: "take", Status: domain.StepSucceeded, DurationMS: 3000}, {ID: "verify", Status: domain.StepSucceeded, DurationMS: 5000}}}}}, nil)
	screen := shown(m)
	assert.Contains(t, screen, "Backing up")
	assert.Contains(t, screen, "starting · about 8 s left", "no step yet, so none is counted")
	assert.Regexp(t, `·  Verify +~5 s`, screen, "the reviewed plan, until the stream starts its steps")
	assert.Equal(t, []string{"Read log  l", "Copy log  y"}, buttonsOf(m), "none stops it")
	row := func(step string) int { return lineIndex(t, shown(m), step) }
	verify := row("Verify")

	// The run has a step its review did not plan: it is drawn at the end of its
	// group, and not counted.
	emit(t, m, event(events.Event{Kind: events.KindOperationStarted, OpID: "op_1", OpType: domain.OpTypeBackup,
		StepCount: 3, Steps: []string{"Take the backup", "Something else", "Verify"}}),
		startedAs("take", 0, 3, "Take the backup"), event(events.Event{Kind: events.KindStepOutput, StepID: "take", Message: "copying volumes"}),
		"level=INFO msg=\"a log record\"")
	screen = shown(m)
	assert.Contains(t, screen, "step 1 of 2")
	assert.Contains(t, screen, "about 8 s left", "the steps not finished, as long as they took last time")
	assert.Contains(t, screen, "copying volumes", "what it printed last")
	assert.NotContains(t, screen, "a log record")
	assert.Contains(t, litOff(m)[0].text, "Take the backup", "the step running is the row chosen")

	emit(t, m, finished("take", 3*time.Second, nil), startedAs("unlisted", 1, 3, "Something else"))
	assert.Greater(t, row("Something else  "), verify, "a step the plan did not list is drawn")
	assert.Contains(t, shown(m), "step 1 of 2", "and not counted")

	emit(t, m, finished("unlisted", time.Second, nil), startedAs("verify", 2, 3, "Verify"))
	screen = shown(m)
	assert.Contains(t, screen, "step 2 of 2")
	assert.Contains(t, screen, "about 5 s left")
	assert.Regexp(t, `✓  Take the backup +3 s`, screen)
	assert.Equal(t, verify, row("Verify  "), "every step keeps its row")

	emit(t, m, finished("verify", 5*time.Second, nil))
	before := m.handovers
	stream, result := m.run.files.Stream, m.run.files.Result
	assert.NotNil(t, ended(t, m, `{"ok":true}`, nil), "the installation is read again")
	assert.Equal(t, before+1, m.handovers, "a read out across the run is read again")
	screen = shown(m)
	assert.Contains(t, screen, "Backed up")
	assert.Contains(t, litOff(m)[0].text, "Close enter")
	assert.Equal(t, verify, row("Verify  "), "once done too")
	for _, f := range []string{stream, result} {
		_, err := os.Stat(f)
		assert.True(t, errors.Is(err, os.ErrNotExist), "row 11: %s is removed once read", f)
	}
	press(m, "enter")
	assert.Nil(t, m.run, "Close ends it")
	assert.Equal(t, viewOverview, m.nav.view, "and goes back to where it was started")
	assert.NotContains(t, columnText(m, paneRail), "Backup  ", "its place gone")
}

// lineIndex is the screen's row that holds text.
func lineIndex(t *testing.T, screen, text string) int {
	t.Helper()
	i := slices.IndexFunc(strings.Split(screen, "\n"), func(l string) bool { return strings.Contains(l, text) })
	require.GreaterOrEqual(t, i, 0, "%q is not on the screen:\n%s", text, screen)
	return i
}

// A failed run says where, what the envelope's error says and its hint, and what
// now holds; its log is what Enter reads, and y copies the error.
func TestAFailedRunSaysWhy(t *testing.T) {
	m, f := runningConsole(t, append(slices.Clone(backupPlan), ReviewStep{ID: "prune", Description: "Prune old ones", WillRun: true}))
	emit(t, m, opStarted, started("take", 0), finished("take", time.Second, nil), started("verify", 1),
		finished("verify", time.Second, &domain.Error{Message: "checksum mismatch"}))
	ended(t, m, `{"ok":false,"error":{"code":"backup_failed","category":"internal","message":"the backup did not verify",`+
		`"hint":"take another with morzer backup"}}`, errors.New("exit status 1"))
	screen := shown(m)
	assert.Contains(t, screen, "Backup failed")
	assert.Contains(t, screen, "at Verify, after <1 s")
	assert.Contains(t, screen, "checksum mismatch", "the step's own error")
	assert.Contains(t, screen, "take another with morzer backup", "the envelope's hint")
	assert.Regexp(t, `·  Prune old ones +not reached`, screen)
	assert.Equal(t, []string{"Read log  l", "Copy error  y", "Close  esc"}, buttonsOf(m))
	assert.Contains(t, litOff(m)[0].text, "Read log enter")
	assert.Equal(t, tea.SetClipboard("the backup did not verify\ntake another with morzer backup")(), m.key("y")())
	assert.Equal(t, "copied the error", m.outcome)

	// z rolls back only from a run that did what it was asked: a failed one
	// neither offers it nor takes the key, its release read again or not.
	answer(m, panelStatus, demoStatus(), nil)
	f.actions = append(f.actions, ConsoleAction{Label: "rollback to 1.1.0", Args: []string{"rollback", "--to=1.1.0"}, Line: "morzer rollback --to=1.1.0"})
	assert.Regexp(t, `Runs +1\.2\.0`, shown(m), "what now holds")
	assert.NotContains(t, shown(m), "Roll back to")
	reviews := len(f.reviewed)
	drain(m, m.key("z"))
	require.NotNil(t, m.run, "z does nothing on a failed run")
	assert.Len(t, f.reviewed, reviews)
	press(m, "enter")
	require.Equal(t, sceneLog, m.scene())
	assert.Contains(t, shown(m), "[2/2] Verify", "the log is the run as plain mode prints it (p2#5)")
	press(m, "esc")
	assert.Equal(t, sceneNone, m.scene())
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
	assert.Regexp(t, `Back up +<1 s`, shown(m))
	assert.NotContains(t, shown(m), "step 0", "no plan, nothing counted")
	ended(t, m, `{"ok":true}`, nil)
	assert.Regexp(t, `✓  Back up +<1 s`, shown(m))
}

// Row 18: the run is a place like any other. The console can go anywhere while it
// runs; its line says how far it is, and it is reached by the arrows, a click, its
// row in Activity, :run and the palette. One that ends elsewhere is marked there,
// and nothing on the screen changes place.
func TestTheRunIsAPlace(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	emit(t, m, opStarted, started("take", 0))
	assert.Regexp(t, `▌ .+ Backup +1 of 2`, columnText(m, paneRail))
	press(m, "1")
	assert.Equal(t, viewOverview, m.nav.view)
	assert.Regexp(t, `Backup +1 of 2`, columnText(m, paneRail))

	m.jumpTo(viewActivity)
	answer(m, panelHistory, ops.History{Total: 2, Operations: []domain.OperationRecord{
		{ID: "op_1", Type: domain.OpTypeBackup, Status: domain.StatusRunning},
		{ID: "op_0", Type: domain.OpTypeRestart, Status: domain.StatusSucceeded},
	}}, nil)
	rows := m.listRows(int(viewActivity))
	require.Len(t, rows, 2, "the run's own journal row is not drawn twice (p2#13)")
	assert.Equal(t, runRowKey, rows[0].key, "the run is Activity's first row")
	assert.Equal(t, "demo/op_0", rows[1].key)
	assert.Regexp(t, `Take the backup`, previewText(m), "its steps beside it")
	for name, open := range map[string]func(){
		"its button": func() {
			press(m, "enter")
			assert.Equal(t, viewActivity, m.nav.view, "Enter on a row goes to its buttons")
			press(m, "enter")
		},
		":run": func() { presses(m, ":", "r", "u", "n", "enter") },
		"the palette": func() {
			drain(m, m.key("ctrl+p"))
			typed(m, "back up")
			m.acting.cursor = slices.IndexFunc(m.paletteShown(), func(r paletteRow) bool { return r.kind == paletteView && r.name == "Back up" })
			press(m, "enter")
		},
		"the arrows": func() {
			m.nav.focus = paneRail
			for m.nav.view != viewRun {
				at := m.placeAt(m.places())
				drain(m, m.key("down"))
				require.NotEqual(t, at, m.placeAt(m.places()), "no line for it")
			}
		},
	} {
		m.jumpTo(viewActivity)
		open()
		assert.Equal(t, viewRun, m.nav.view, name)
	}

	press(m, "1")
	ended(t, m, `{"ok":true}`, nil)
	assert.Equal(t, viewOverview, m.nav.view, "the console stays where it was")
	assert.Regexp(t, `✓ Backup +done`, columnText(m, paneRail))
	for i, l := range placeText(m) {
		if strings.Contains(stripped(l), "✓ Backup") {
			pressAt(m, 6, i)
		}
	}
	assert.Contains(t, shown(m), "Backed up", "a click on its line opens it")
}

// Row 17: one run at a time. A write button is faint and, pressed, says which
// runs; a review's command refuses the same way. Reads go on.
func TestOneRunAtATime(t *testing.T) {
	m, f := runningConsole(t, backupPlan)
	press(m, "1")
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

// Row 15: q, or ctrl+c, while it runs asks, in the detail, everything else out of
// reach. Waiting shows the run until it ends, when q quits at once; Leave it
// running quits now; esc is back where it was.
func TestQuittingWhileItRunsAsks(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	press(m, "2")
	assert.Nil(t, press(m, "q"))
	require.Equal(t, sceneQuit, m.scene())
	assert.Contains(t, shown(m), "Back up is running in demo.")
	assert.Equal(t, []string{"Wait for it", "Leave it running  q"}, buttonsOf(m))
	press(m, "3")
	assert.Equal(t, viewServices, m.nav.view, "a place is out of reach")
	press(m, "esc")
	assert.Equal(t, sceneNone, m.scene())
	assert.Equal(t, viewServices, m.nav.view)
	assert.Nil(t, press(m, "ctrl+c"), "ctrl+c asks as q does")
	require.True(t, m.run.asking)
	press(m, "enter")
	assert.False(t, m.run.asking)
	assert.Equal(t, viewRun, m.nav.view, "the run is shown while it is waited for")
	ended(t, m, `{"ok":true}`, nil)
	assert.Contains(t, shown(m), "Backed up", "what it did is read before the console goes")
	cmd := press(m, "q")
	require.NotNil(t, cmd)
	assert.IsType(t, tea.QuitMsg{}, cmd(), "once it ended, q quits at once")

	m, _ = runningConsole(t, backupPlan)
	press(m, "q")
	cmd = press(m, "q")
	require.NotNil(t, cmd)
	assert.IsType(t, tea.QuitMsg{}, cmd(), "Leave it running quits now")
}

// Row 17: the review's buttons. The command is the first, only once the review
// passed; tab and the arrows move; enter or a click presses; y still runs.
func TestTheReviewsButtons(t *testing.T) {
	m, f := reviewed(t, ConsoleReview{Plan: "would run", Passed: true, Steps: backupPlan})
	assert.Equal(t, []string{"Back up  enter", "Cancel  esc", "Show dry run  s", "Copy command  c"}, buttonsOf(m))
	assert.Contains(t, shown(m), "Back up demo", "the title is the action and the installation")

	presses(m, "tab", "tab", "tab")
	assert.Equal(t, "Copy command enter", litOff(m)[0].text, "the light is on the one Enter presses")
	assert.Regexp(t, `\[  Back up +y\]`, shown(m), "and off the command, whose key is y meanwhile")
	press(m, "enter")
	assert.Equal(t, "copied: "+backup.Line, m.acting.note, "enter presses the button tab is on")
	assert.Empty(t, f.handed)
	press(m, "tab")
	press(m, "enter")
	assert.Len(t, f.handed, 1, "enter on the command runs it")

	spans := func(m *consoleModel) drawnDetail { return m.drawDetail(m.layout().detail) }
	m, _ = reviewed(t, ConsoleReview{Plan: "would run", Passed: true})
	d := spans(m)
	pressAt(m, d.spans[1][1], d.spans[1][0])
	assert.Nil(t, m.acting, "a click presses Cancel")

	m, _ = reviewed(t, ConsoleReview{Plan: "would run", Passed: true})
	pressAt(m, 40, 5)
	pressAt(m, 5, 6)
	assert.NotNil(t, m.acting, "a click on the plan or on a place does nothing")
	assert.Equal(t, viewOverview, m.nav.view)

	// Where the row is too narrow for them, the buttons take more, every one
	// drawn whole and pressed where it is drawn.
	m, _ = reviewed(t, ConsoleReview{Plan: "would run", Passed: true, Steps: backupPlan})
	m.acting.review.Action.Label = "backup into the offsite bucket"
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 24})
	assert.Equal(t, "Back up into the offsite bucket enter", litOff(m)[0].text)
	d = spans(m)
	require.Len(t, d.spans, 5)
	assert.Greater(t, d.spans[1][0], d.spans[0][0], "Cancel on the row below")
	pressAt(m, d.spans[1][1], d.spans[1][0])
	assert.Nil(t, m.acting, "a click on the second row presses Cancel")

	m, _ = reviewed(t, ConsoleReview{Plan: "+ [1/2] take the backup\n\nerror: the lock is held\nhint:  wait for it"})
	assert.Equal(t, []string{"Cancel  esc", "Copy command  c"}, buttonsOf(m), "a review that did not pass has no command")
	assert.Contains(t, previewText(m), "the dry run did not pass, so there is nothing to run")
	assert.Contains(t, previewText(m), "error: the lock is held", "and why, in place of the facts")
	assert.Contains(t, previewText(m), "hint: wait for it")
	assert.Contains(t, columnText(m, paneTable), "+ [1/2] take the backup", "what it printed in the plan's")
}

// Spec 0086 row 4: the light is on the button Enter presses, of every question
// and of the run, and it alone says enter; the keys and the pointer move it or
// light what they are over.
func TestTheLightIsOnTheButtonEnterPresses(t *testing.T) {
	on := func(t *testing.T, m *consoleModel) string {
		t.Helper()
		l := litOff(m)
		require.Len(t, l, 1, "one light:\n%s", shown(m))
		return strings.TrimSuffix(l[0].text, " enter")
	}
	m, _ := reviewed(t, ConsoleReview{Plan: "would run", Passed: true, Steps: backupPlan})
	width := func() int { d := m.drawDetail(m.layout().detail); return d.spans[2][2] - d.spans[0][1] }
	wide := width()
	for _, tc := range [][2]string{{"right", "Cancel"}, {"right", "Show dry run"}, {"right", "Copy command"}, {"right", "Back up"}, {"left", "Copy command"}} {
		press(m, tc[0])
		assert.Equal(t, tc[1], on(t, m))
		assert.Equal(t, wide, width(), "nothing shifts")
	}

	m, _ = runningConsole(t, backupPlan)
	assert.Contains(t, on(t, m), "Take the backup", "the step, while it runs")
	press(m, "enter")
	assert.Equal(t, "Read log", on(t, m), "so a second Enter does nothing")
	press(m, "q")
	assert.Equal(t, "Wait for it", on(t, m), "the question starts on waiting")
	press(m, "right")
	assert.Equal(t, "Leave it running", on(t, m))
	cmd := press(m, "enter")
	require.NotNil(t, cmd)
	assert.IsType(t, tea.QuitMsg{}, cmd())
	press(m, "esc")
	press(m, "q")
	assert.Equal(t, "Wait for it", on(t, m), "asked again, on waiting again")
	press(m, "esc")
	assert.Equal(t, "Read log", on(t, m), "the place's own light is where it was")
	press(m, "esc")
	ended(t, m, `{"ok":true}`, nil)
	assert.Equal(t, "Close", on(t, m))
	press(m, "right")
	assert.Equal(t, "Roll back to 1.1.0", on(t, m))
	press(m, "right")
	assert.Equal(t, "Read log", on(t, m))
	press(m, "enter")
	assert.Equal(t, sceneLog, m.scene(), "and not Close")
	assert.Empty(t, litOff(m), "a log is read: Enter does nothing")
	press(m, "enter")
	press(m, "esc")
	assert.Equal(t, "Read log", on(t, m))
	presses(m, "left", "left", "enter")
	assert.Nil(t, m.run, "back on Close")
}

// Where Enter presses nothing, no button says it does: while the dry run is
// read, and over a restore's empty field.
func TestNoButtonIsLitWhereEnterPressesNothing(t *testing.T) {
	m, _ := reviewed(t, ConsoleReview{Plan: "would run", Passed: true})
	m.acting.stage = actReviewing
	assert.Contains(t, buttonsOf(m), "Copy command  c")
	assert.Empty(t, litOff(m), shown(m))
	assert.NotContains(t, m.hints(), "enter")
	press(m, "tab")
	m.acting.stage = actReview
	assert.Equal(t, "Back up enter", litOff(m)[0].text, "a tab before the light was there moved nothing")

	m.acting.stage, m.acting.field = actTyping, ""
	assert.Empty(t, litOff(m), shown(m))
	assert.Nil(t, press(m, "enter"))
	assert.Equal(t, actTyping, m.acting.stage, "an Enter over nothing typed is not a Cancel")
	press(m, "i")
	assert.Equal(t, "Review enter", litOff(m)[0].text)
}

// A question's buttons answer the pointer: the one under it on a ground of its
// own, the light where it was. Only a question asks the terminal for the motion.
func TestAButtonUnderThePointerIsLighter(t *testing.T) {
	m, _ := reviewed(t, ConsoleReview{Plan: "would run", Passed: true})
	m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
	over := "48;2;69;70;122"
	assert.Equal(t, tea.MouseModeAllMotion, m.View().MouseMode)
	assert.NotContains(t, m.View().Content, over)
	s := m.drawDetail(m.layout().detail).spans[1]
	m.Update(tea.MouseMotionMsg{X: s[1], Y: s[0]})
	assert.Contains(t, m.View().Content, over)
	assert.Equal(t, 0, m.litButton(), "Enter presses what it did")
	press(m, "right")
	assert.NotContains(t, m.View().Content, over, "the lit one stays on the accent")
	press(m, "left")
	m.Update(tea.MouseMotionMsg{X: s[1], Y: s[0] - 1})
	assert.NotContains(t, m.View().Content, over)
	m.Update(tea.MouseMotionMsg{X: s[1], Y: s[0]})
	require.Contains(t, m.View().Content, over)
	press(m, "esc")
	require.Nil(t, m.acting)
	assert.Equal(t, tea.MouseModeCellMotion, m.View().MouseMode)
	drain(m, m.key("b"))
	require.Equal(t, actReview, m.acting.stage)
	assert.NotContains(t, m.View().Content, over, "the pointer may have moved since: nothing said where")
}

// Row 12: a command that needs root has sudo's credentials first; a failed
// sudo -v ends the action with sudo's words and runs nothing.
func TestARootCommandHasSudosCredentialsFirst(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cached bool
	}{{"uncached", false}, {"cached", true}} {
		t.Run(tc.name, func(t *testing.T) { sudoFirst(t, tc.cached) })
	}
}

func sudoFirst(t *testing.T, cached bool) {
	{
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
			return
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
e '{"kind":"operation.started","operation_id":"op_1","operation_type":"backup","step_count":2,"steps":["Take the backup","Verify"]}'
e '{"kind":"step.started","operation_id":"op_1","step_id":"take","description":"Take the backup","step_count":2}'
e '{"kind":"step.progress","operation_id":"op_1","step_id":"take","progress":0.64,"detail":"41 of 64 MB"}'
while [ ! -e "$1" ]; do sleep 0.05; done
e '{"kind":"step.finished","operation_id":"op_1","step_id":"take","status":"succeeded","duration_ms":2000000000}'
e '{"kind":"step.started","operation_id":"op_1","step_id":"verify","description":"Verify","step_index":1,"step_count":2}'
e '{"kind":"step.finished","operation_id":"op_1","step_id":"verify","status":"succeeded","duration_ms":1000000000}'
echo '{"ok":true}'
`

// §6: a stand-in morzer drives the run's place: it counts the plan's steps, draws
// progress, goes on while another place is shown, and shows done; quitting during
// the run leaves the stand-in running.
func TestAStandInDrivesTheRun(t *testing.T) {
	m, f := reviewed(t, ConsoleReview{Plan: "would run", Passed: true, Steps: backupPlan})
	script, gate := f.dir+"/morzer", f.dir+"/go-on"
	require.NoError(t, os.WriteFile(script, []byte(standIn), 0o700)) // a stand-in
	var child *exec.Cmd
	m.act.Run = func(context.Context, string, ConsoleReview) (ConsoleRun, error) {
		run := f.files()
		out, err := os.OpenFile(run.Result, os.O_WRONLY, 0)
		require.NoError(t, err)
		stream, err := os.OpenFile(run.Stream, os.O_WRONLY, 0)
		require.NoError(t, err)
		child = exec.Command(script, gate) // the stand-in
		child.Stdout, child.Stderr = out, stream
		require.NoError(t, child.Start())
		_ = out.Close()
		_ = stream.Close()
		run.Wait = child.Wait
		return run, nil
	}
	press(m, "y")
	require.NotNil(t, m.run)
	m.openRun()
	t.Cleanup(func() {
		// Killed and reaped, where the test ended before it did.
		if child.Process.Signal(syscall.Signal(0)) == nil {
			_ = child.Process.Kill()
			_ = child.Wait()
		}
	})
	require.Eventually(t, func() bool { tailed(m); return strings.Contains(shown(m), "41 of 64 MB") }, 5*time.Second, 20*time.Millisecond)
	screen := shown(m)
	assert.Contains(t, screen, "step 1 of 2")

	press(m, "1")
	assert.Regexp(t, `Backup +1 of 2`, columnText(m, paneRail))
	drain(m, m.openRun())
	assert.Contains(t, shown(m), "Backing up")

	press(m, "q")
	quit := press(m, "q")
	require.NotNil(t, quit)
	assert.IsType(t, tea.QuitMsg{}, quit())
	// The console signals no child: the process outliving the console's
	// own exit is TestARunOutlivesItsConsole's, and test/clitest's.
	assert.NoError(t, child.Process.Signal(syscall.Signal(0)), "quitting signalled nothing to the stand-in")

	require.NoError(t, os.WriteFile(gate, nil, 0o600))
	m.Update(runExitedMsg{run: m.run, err: m.run.files.Wait()})
	require.Eventually(t, func() bool { tailed(m); return m.run.ended }, 5*time.Second, 20*time.Millisecond)
	screen = shown(m)
	assert.Contains(t, screen, "Backed up")
	assert.Regexp(t, `✓  Verify +1 s`, screen)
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

// Row 20: done, beside the steps is what now holds, read again since it ended:
// the release, the services, the newest backup, and the way back, which z reviews.
// Under the title is how long it took, and its down steps.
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
	st.Services = []ports.ServiceState{svcUp}
	m.Update(panelMsg{slot: m.observation(panelKey{"demo", panelStatus}).slot, key: panelKey{"demo", panelStatus}, gen: m.gen, value: st, at: m.now()})
	screen := shown(m)
	assert.Contains(t, screen, "in 9 s, web down for 8 s", "the engine's own total")
	assert.Regexp(t, `Runs +1\.2\.0`, screen)
	assert.Regexp(t, `Services +1 of 1 up`, screen)
	assert.Regexp(t, `Backup +1 s ago`, screen)
	assert.Contains(t, buttonsOf(m), "Roll back to 1.1.0  z")
	f.actions = append(f.actions, ConsoleAction{Label: "rollback to 1.1.0", Args: []string{"rollback", "--to=1.1.0"}, Line: "morzer rollback --to=1.1.0"})
	drain(m, m.key("z"))
	require.NotEmpty(t, f.reviewed)
	assert.Equal(t, []string{"rollback", "--to=1.1.0"}, f.reviewed[len(f.reviewed)-1].Args)
	require.NotNil(t, m.acting, "z reviews the rollback")
	assert.NotNil(t, m.run, "over the run, which stays until another starts")
	assert.Contains(t, shown(m), "Roll back to 1.1.0", "the review is what is drawn")
	press(m, "esc")
	assert.Contains(t, shown(m), "Backed up", "a rollback not run leaves the run as it was")
}

// A command starting cannot be cancelled: its child may run already, which
// nothing calls back. q while it starts asks once it runs, and quits where it
// did not start.
func TestAStartingRunIsNotCancelledAndQuitWaitsForIt(t *testing.T) {
	m, f := reviewed(t, ConsoleReview{Plan: "would run", Passed: true})
	start := m.key("y")
	require.NotNil(t, start)
	require.True(t, m.launching())
	assert.Nil(t, m.key("esc"))
	require.NotNil(t, m.acting, "esc does not cancel a command starting")
	for _, b := range m.reviewButtons() {
		assert.NotEqual(t, "Cancel", b.label, "nor is Cancel offered")
	}
	label, going := m.going()
	assert.True(t, going, "one at a time holds while it starts")
	assert.Equal(t, "backup", label)
	assert.Nil(t, m.key("q"), "q waits for the start")
	m.Update(start())
	require.NotNil(t, m.run)
	assert.True(t, m.run.asking, "once it runs, q's question")
	assert.Len(t, f.handed, 1)

	m, f = reviewed(t, ConsoleReview{Plan: "would run", Passed: true})
	f.voided = errors.New("not run: its lock changed since the review")
	start = m.key("y")
	assert.Nil(t, m.key("q"))
	_, quit := m.Update(start())
	require.NotNil(t, quit, "nothing started: q quits")
	assert.IsType(t, tea.QuitMsg{}, quit())
	assert.Nil(t, m.run)
}

// What now holds is the run's own installation, read once it ended, though
// the rail has moved to another; a selection changed while that read is out
// does not drop it.
func TestAnEndedRunIsReadForItsOwnInstallation(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	m.selectProduct("beta")
	m.now = func() time.Time { return consoleClock.Add(time.Second) }
	ended(t, m, `{"ok":true}`, nil)
	k := panelKey{"demo", panelStatus}
	o := m.observation(k)
	require.True(t, o.pending, "demo's status is asked for")
	slot, gen := o.slot, m.gen
	m.selectProduct("gamma")
	m.Update(panelMsg{slot: slot, key: k, gen: gen, value: demoStatus(), at: m.now()})
	assert.Contains(t, shown(m), "demo · in", "which it names, not the scope's")
	assert.Regexp(t, `Runs +1\.2\.0`, shown(m))
}

// A read asked for that a run's end made stale is asked again when it lands:
// no tick reads it.
func TestAReadAskedForIsAskedAgainOnceARunMadeItStale(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	require.NotNil(t, m.request(panelDoctor))
	k := panelKey{"demo", panelDoctor}
	slot := m.observation(k).slot
	ended(t, m, `{"ok":true}`, nil)
	_, again := m.Update(panelMsg{slot: slot, key: k, gen: m.gen, value: "a report", at: m.now()})
	assert.NotNil(t, again, "asked again")
	o := m.observation(k)
	assert.True(t, o.pending)
	assert.Equal(t, m.handovers, o.asked, "after the run")
}

// The stream's warnings are on the panel, as plain mode prints them, while it
// runs and with its result.
func TestARunsWarningsAreShown(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	emit(t, m, opStarted, event(events.Event{Kind: events.KindMessage, Level: events.LevelWarn,
		Message: "the backup could not be copied off the machine\x1b[2J"}))
	screen := shown(m)
	assert.Contains(t, screen, "! the backup could not be copied off")
	assert.NotContains(t, m.View().Content, "\x1b[2J", "cleaned")
	ended(t, m, `{"ok":true}`, nil)
	assert.Contains(t, shown(m), "! the backup could not be copied off", "kept with the result")
}

// A command that exited 0 with an envelope not ok, and nothing said, failed:
// the panel does not say it finished.
func TestAnEnvelopeNotOKIsAFailure(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	ended(t, m, `{"ok":false}`, nil)
	screen := shown(m)
	assert.Contains(t, screen, "Backup failed")
	assert.Contains(t, screen, "backup failed")
	assert.NotContains(t, screen, "finished")
}

// Wait over the palette closes it: the run is what is shown.
func TestWaitShowsTheRunOverThePalette(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	press(m, "1")
	drain(m, m.key("ctrl+p"))
	require.NotNil(t, m.acting)
	press(m, "ctrl+c")
	require.True(t, m.run.asking)
	before := m.acting.cursor
	m.wheel(tea.Mouse{Button: tea.MouseWheelDown})
	assert.Equal(t, before, m.acting.cursor, "nothing under the question moves")
	press(m, "enter")
	assert.Nil(t, m.acting, "the palette is closed")
	assert.Contains(t, shown(m), "Backing up")

	press(m, "l")
	require.Equal(t, sceneLog, m.scene())
	press(m, "q")
	require.Equal(t, sceneQuit, m.scene(), "asked over its log")
	press(m, "enter")
	assert.Equal(t, sceneNone, m.scene(), "the log is closed too: the run is shown")
	assert.Equal(t, viewRun, m.nav.view)

	presses(m, "?", "ctrl+c", "enter")
	assert.Equal(t, sceneNone, m.scene(), "and the keys")
}

// The log opens at its end, counted in rows as drawn: one long line wraps
// into many.
func TestTheLogOpensAtItsEnd(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	for i := range 3 {
		_, _ = fmt.Fprintln(&m.run.log, fmt.Sprintf("line-%d ", i)+strings.Repeat("word ", 150)+fmt.Sprintf("end-%d", i))
	}
	ended(t, m, `{"ok":true}`, nil)
	press(m, "l")
	screen := shown(m)
	assert.Contains(t, screen, "end-2", "the last row")
	assert.NotContains(t, screen, "line-0", "not the first")
	press(m, "g")
	assert.Contains(t, shown(m), "line-0", "it scrolls")
}

// An installation named run is opened by its button and by its name typed whole,
// and is not the run's place; Enter on the places moves the arrows to the list.
func TestAnInstallationNamedRunIsNotTheRun(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	listed(m, entries("demo", "run"), nil)
	drain(m, m.choose(""))
	m.jumpTo(viewOverview)
	m.nav.list(int(viewOverview)).key = "run"
	assert.Equal(t, []string{"Open  o"}, buttonsOf(m))
	drain(m, m.enter())
	drain(m, m.enter())
	assert.Equal(t, "run", m.selected, "the installation is chosen")
	assert.Equal(t, viewOverview, m.nav.view)
	_, miss := m.jump("run")
	assert.Empty(t, miss)
	assert.Equal(t, viewRun, m.nav.view, ":run is the run's")
	_, miss = m.jump("installation run")
	assert.Empty(t, miss)
	assert.Equal(t, viewOverview, m.nav.view)

	// On Activity, the run's row current, Enter from the places moves the arrows.
	drain(m, m.choose("demo"))
	m.jumpTo(viewActivity)
	require.Equal(t, runRowKey, m.listRows(int(viewActivity))[0].key)
	m.nav.focus = paneRail
	drain(m, m.enter())
	assert.Equal(t, viewActivity, m.nav.view)
	assert.Equal(t, paneTable, m.focused())
}

// A click opens the run where it is drawn: among the places, and in the first row
// where they are not drawn.
func TestTheRunIsOpenedWhereItIsDrawn(t *testing.T) {
	amongThePlaces := func(m *consoleModel) (x, y int) {
		return 6, slices.IndexFunc(placeText(m), func(l string) bool {
			return strings.Contains(stripped(l), "Backup") && !strings.Contains(stripped(l), "Backups")
		})
	}
	for _, tc := range []struct {
		name  string
		width int
		at    func(m *consoleModel) (x, y int)
	}{
		{"wide", 180, amongThePlaces},
		{"narrow", 80, func(*consoleModel) (x, y int) { return 74, 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := runningConsole(t, backupPlan)
			press(m, "1")
			m.Update(tea.WindowSizeMsg{Width: tc.width, Height: 30})
			x, y := tc.at(m)
			require.GreaterOrEqual(t, y, 0)
			pressAt(m, 60, 12)
			assert.Equal(t, viewOverview, m.nav.view)
			pressAt(m, x, y)
			assert.Equal(t, viewRun, m.nav.view)
		})
	}
}

// The run is a place beside the setup's: going to it leaves the setup, whose
// answers are kept.
func TestTheRunIsReachedFromTheSetup(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	m.setup = (&fakeSetup{}).setup()
	m.openSetup()
	require.Equal(t, viewSetup, m.nav.view)
	m.settingUp.fields.product = "wiki"
	drain(m, m.goTo(place{product: m.selected, view: viewRun}))
	assert.Equal(t, viewRun, m.nav.view)
	assert.Equal(t, "wiki", m.settingUp.fields.product)
	assert.Contains(t, shown(m), "Backing up")
}

// A read of what now holds that failed says so, not that it is reading.
func TestAFailedReadOfWhatNowHoldsSaysSo(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	m.now = func() time.Time { return consoleClock.Add(time.Second) }
	ended(t, m, `{"ok":true}`, nil)
	k := panelKey{"demo", panelStatus}
	o := m.observation(k)
	m.Update(panelMsg{slot: o.slot, key: k, gen: m.gen, err: errors.New("docker is not answering"), at: m.now()})
	screen := shown(m)
	assert.Contains(t, screen, "cannot read what now holds: docker is")
	assert.NotContains(t, screen, "reading what now holds")
}

// On a narrow terminal the steps have the screen, what is said of the run and its
// buttons under them; Enter gives the detail the screen, with what it printed. A
// short one keeps the step running in sight.
func TestANarrowRunKeepsWhatMatters(t *testing.T) {
	var plan []ReviewStep
	for i := range 20 {
		plan = append(plan, ReviewStep{ID: fmt.Sprintf("s%02d", i), Description: fmt.Sprintf("Step %02d", i), WillRun: true})
	}
	m, _ := runningConsole(t, plan)
	m.Update(tea.WindowSizeMsg{Width: 70, Height: 24})
	var names []string
	for _, s := range plan {
		names = append(names, s.Description)
	}
	emit(t, m, event(events.Event{Kind: events.KindOperationStarted, OpID: "op_1", OpType: domain.OpTypeBackup, StepCount: 20, Steps: names}),
		startedAs("s15", 15, 20, "Step 15"),
		event(events.Event{Kind: events.KindStepOutput, OpID: "op_1", StepID: "s15", Message: "dumping the database"}))
	screen := shown(m)
	assert.Contains(t, litOff(m)[0].text, "Step 15", "followed")
	assert.Contains(t, screen, "step 16 of 20")
	assert.Contains(t, screen, "Read log")
	assert.NotContains(t, screen, "Step 00")
	presses(m, "up", "up", "up", "up", "up", "up", "up", "up", "up", "up", "up", "up", "up", "up")
	assert.Contains(t, shown(m), "Step 00", "until the arrows scroll them")
	press(m, "enter")
	assert.Contains(t, shown(m), "dumping the database")
	assertFits(t, m)

	m.now = func() time.Time { return consoleClock.Add(time.Second) }
	ended(t, m, `{"ok":true}`, nil)
	m.Update(panelMsg{slot: m.observation(panelKey{"demo", panelStatus}).slot, key: panelKey{"demo", panelStatus}, gen: m.gen, value: demoStatus(), at: m.now()})
	m.Update(tea.WindowSizeMsg{Width: 70, Height: 16})
	screen = shown(m)
	assert.Regexp(t, `Runs +1\.2\.0`, screen, "the result in a short one")
	assert.Contains(t, buttonsOf(m), "Roll back to 1.1.0  z")
	assertFits(t, m)
}

// A restart's time left is from the same service's last restart, not
// another's.
func TestARestartsTimeLeftIsItsServicesOwn(t *testing.T) {
	m, _ := runningConsole(t, []ReviewStep{{ID: "recreate-services", Description: "Re-create web", WillRun: true}})
	m.run.action.Service = "web"
	answer(m, panelHistory, ops.History{Operations: []domain.OperationRecord{
		{ID: "op_r", Type: domain.OpTypeRestart, Status: domain.StatusSucceeded, Flags: map[string]string{"services": "db"},
			Steps: []domain.StepRecord{{ID: "recreate-services", Status: domain.StepSucceeded, DurationMS: 9000}}},
	}}, nil)
	m.run.action.Args = []string{"restart", "--", "web"}
	_, ok := m.runLeft()
	assert.False(t, ok, "db's restart says nothing of web's")
	m.run.action.Service = "db"
	left, ok := m.runLeft()
	require.True(t, ok)
	assert.Equal(t, 9*time.Second, left)
}

// An estimate is from the last run that succeeded: a newer one that failed,
// or that still goes, says nothing of a whole run's steps.
func TestAnEstimateIsFromTheLastRunThatSucceeded(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	step := func(ms int64) []domain.StepRecord {
		return []domain.StepRecord{{ID: "take", Status: domain.StepSucceeded, DurationMS: ms}}
	}
	answer(m, panelHistory, ops.History{Operations: []domain.OperationRecord{
		{ID: "op_3", Type: domain.OpTypeBackup, Status: domain.StatusRunning, Steps: step(1000)},
		{ID: "op_2", Type: domain.OpTypeBackup, Status: domain.StatusFailed, Steps: step(99000)},
		{ID: "op_1", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, Steps: step(5000)},
	}}, nil)
	took, ok := m.stepTook("demo", domain.OpTypeBackup, "", "take")
	require.True(t, ok)
	assert.Equal(t, 5*time.Second, took)
}

// Until the run's stream names its operation, the operation running in its
// installation is the run's own, and Activity lists the run once.
func TestActivityListsARunNotYetNamedOnce(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	answer(m, panelHistory, ops.History{Operations: []domain.OperationRecord{
		{ID: "op_9", Type: domain.OpTypeBackup, Status: domain.StatusRunning},
		{ID: "op_1", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded},
	}}, nil)
	var keys []string
	for _, r := range m.operationRows(false) {
		keys = append(keys, r.key)
	}
	assert.Equal(t, []string{runRowKey, "demo/op_1"}, keys)
}

// A run that is over has its result as the only colour that says how it went: the bars and
// the phase its services were down in, which are a warning until then, are quiet.
func TestAFinishedRunsBarsAreQuiet(t *testing.T) {
	for name, tc := range map[string]struct {
		envelope, says, note string
		exit                 error
	}{
		"succeeded": {`{"ok":true}`, "✓ succeeded", "services were down", nil},
		"failed":    {`{"ok":false,"error":{"message":"web did not start"}}`, "✗ failed", "services down", errors.New("exit status 1")},
	} {
		t.Run(name, func(t *testing.T) {
			m := updateReviewed(t)
			m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
			colours := func(tone func(string) string) int {
				start, _, _ := strings.Cut(tone("|"), "|")
				lines, _ := m.planLines(m.runPlan(), 80, false)
				return strings.Count(strings.Join(lines, "\n"), start)
			}
			press(m, "y")
			updateTo(t, m, "start-services")
			assert.NotZero(t, colours(m.palette.Warn), "while it goes its services are down")
			assert.Contains(t, columnText(m, paneTable), "services down")

			if tc.exit == nil {
				updateTo(t, m, "")
			} else {
				emit(t, m, finished("start-services", 4*time.Second, &domain.Error{Message: "web did not start"}))
			}
			ended(t, m, tc.envelope, tc.exit)
			assert.Zero(t, colours(m.palette.Warn))
			assert.Zero(t, colours(m.palette.Accent))
			assert.Contains(t, columnText(m, paneTable), tc.note)
			assert.Contains(t, columnText(m, panePreview), tc.says)
			if tc.exit != nil {
				assert.NotZero(t, colours(m.palette.Fail), "the step that failed keeps its colour")
			}
		})
	}
}
