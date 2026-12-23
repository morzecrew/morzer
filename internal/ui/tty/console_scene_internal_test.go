package tty

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// The scenes of spec 0086 rows 13 to 21, beside what each test file has of them.

// updateSteps are an update's: one of them with nothing to do, in all three groups.
var updateSteps = []ReviewStep{
	{ID: "preflight", Description: "Check this host", WillRun: true},
	{ID: "pull-images", Description: "Pull images"},
	{ID: "stage-release", Description: "Stage the release", WillRun: true},
	{ID: "start-services", Description: "Start services", WillRun: true},
	{ID: "health-checks", Description: "Wait for health checks", WillRun: true},
}

func updateStarted(id string, i int) string {
	return event(events.Event{Kind: events.KindStepStarted, OpID: "op_1", StepID: id, StepIndex: i, StepCount: 6, Description: "Its " + id})
}

// undone is a step a failure put back.
func undone(id string) string {
	return event(events.Event{Kind: events.KindStepFinished, OpID: "op_1", StepID: id, Status: string(domain.StepCompensated)})
}

// updateReviewed is an update to 1.3.0's review, its steps timed by the last one.
func updateReviewed(t *testing.T) *consoleModel {
	t.Helper()
	act := ConsoleAction{Label: "update to 1.3.0", Args: []string{"update", "--to=1.3.0"}, Line: "morzer update --to=1.3.0"}
	f := &fakeAct{actions: []ConsoleAction{act}, review: ConsoleReview{Plan: "would update", Passed: true, Steps: updateSteps}, dir: t.TempDir()}
	m := overviewWith(t, f, demoStatus())
	m.readPanel(panelHistory)
	last := domain.OperationRecord{ID: "op_0", Type: domain.OpTypeUpdate, Status: domain.StatusSucceeded}
	for id, took := range map[string]int64{"preflight": 600, "stage-release": 5000, "start-services": 4000, "health-checks": 10000} {
		last.Steps = append(last.Steps, domain.StepRecord{ID: id, Status: domain.StepSucceeded, DurationMS: took})
	}
	answer(m, panelHistory, ops.History{Total: 1, Operations: []domain.OperationRecord{last}}, nil)
	drain(m, m.reviewOf("demo", "update to 1.3.0", argsAre(act.Args...)))
	require.Equal(t, sceneReview, m.scene())
	return m
}

// updateTo has every step that runs done before the one named, which it starts.
func updateTo(t *testing.T, m *consoleModel, at string) {
	t.Helper()
	emit(t, m, event(events.Event{Kind: events.KindOperationStarted, OpID: "op_1", OpType: domain.OpTypeUpdate, StepCount: 5,
		Steps: []string{"Check this host", "Pull images", "Stage the release", "Start services", "Wait for health checks"}}))
	for i, s := range updateSteps {
		if !s.WillRun {
			continue
		}
		emit(t, m, event(events.Event{Kind: events.KindStepStarted, OpID: "op_1", StepID: s.ID, StepIndex: i, StepCount: 5, Description: s.Description}))
		if s.ID == at {
			return
		}
		emit(t, m, finished(s.ID, 3*time.Second, nil))
	}
}

// Row 19: from the review to its end, whatever a step says of itself, each step is
// on the row the review drew it on.
func TestEachStepKeepsItsRowFromReviewToEnd(t *testing.T) {
	for _, size := range [][2]int{{170, 40}, {120, 60}} {
		m := updateReviewed(t)
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		rows := func() []int {
			var out []int
			for _, s := range updateSteps {
				if s.WillRun {
					out = append(out, lineIndex(t, columnText(m, paneTable), s.Description))
				}
			}
			return out
		}
		reviewed := rows()
		press(m, "y")
		assert.Equal(t, reviewed, rows(), "as it starts")
		updateTo(t, m, "stage-release")
		assert.Equal(t, reviewed, rows(), "as it goes")
		emit(t, m, event(events.Event{Kind: events.KindStepOutput, StepID: "stage-release", Message: "copying"}),
			event(events.Event{Kind: events.KindStepProgress, OpID: "op_1", StepID: "stage-release", Detail: "40 of 90 MB"}))
		assert.Equal(t, reviewed, rows(), "with what a step says")
		assert.Contains(t, columnText(m, panePreview), "40 of 90 MB")
		emit(t, m, finished("stage-release", time.Second, &domain.Error{Message: "the disk is full"}),
			undone("preflight"))
		ended(t, m, `{"ok":false,"error":{"message":"the update failed"}}`, errors.New("exit status 1"))
		assert.Equal(t, reviewed, rows(), "and at its end")
		assert.Contains(t, shown(m), "the disk is full", "the step's own error, in the detail")
		assert.Regexp(t, `Put back +what 1 step had changed`, shown(m))
	}
}

// A planned step that is skipped keeps its row and says so, its last time gone.
func TestAPlannedStepThatIsSkippedSaysSo(t *testing.T) {
	m := updateReviewed(t)
	press(m, "y")
	updateTo(t, m, "stage-release")
	emit(t, m, event(events.Event{Kind: events.KindStepFinished, OpID: "op_1", StepID: "stage-release", Status: string(domain.StepSkipped)}))
	assert.Regexp(t, `Stage the release +nothing to do`, columnText(m, paneTable))
}

// The field a restore asks for is drawn at every size, with what to type in it.
func TestARestoresFieldIsAlwaysDrawn(t *testing.T) {
	for _, size := range [][2]int{{170, 24}, {150, 20}, {149, 24}, {120, 24}, {110, 20}, {110, 16}, {100, 24}, {80, 24}, {60, 16}} {
		m := demoBackups(t, &fakeAct{actions: []ConsoleAction{restoreAct}})
		drain(m, m.key("e"))
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		presses(m, "i", "n", "s", "t")
		screen := shown(m)
		assert.Contains(t, screen, "[inst"+m.g().input, "%v", size)
		assert.Contains(t, screen, "inst_demo", "%v", size)
		assert.NotContains(t, screen, "more line", "%v: no key scrolls a question", size)

		m, _ = runningConsole(t, backupPlan)
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		press(m, "q")
		assert.Contains(t, shown(m), "ended.", "%v: whether to quit, whole", size)
		assert.NotContains(t, shown(m), "more line", "%v", size)
	}
}

// The step's own error is not said again where the command's has it.
func TestAStepsErrorIsSaidOnce(t *testing.T) {
	m := updateReviewed(t)
	press(m, "y")
	updateTo(t, m, "stage-release")
	emit(t, m, finished("stage-release", time.Second, &domain.Error{Message: "the disk is full"}))
	ended(t, m, `{"ok":false,"error":{"message":"stage the release: the disk is full"}}`, errors.New("exit status 1"))
	assert.Equal(t, 1, strings.Count(shown(m), "the disk is full"))
}

// Where a review's facts do not fit, the last row names the key that scrolls them.
func TestAReviewsLastRowNamesTheKeyForItsFacts(t *testing.T) {
	m := updateReviewed(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	require.Contains(t, shown(m), "more line")
	assert.Contains(t, m.hints(), "scroll the detail")
	for range 20 {
		m.key("J")
		shown(m)
	}
	assert.NotContains(t, stripped(m.hints()), "scroll the detail", "at its end")
	assert.Contains(t, shown(m), "morzer update --to=1.3.0")
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 40})
	assert.NotContains(t, m.hints(), "scroll the detail", "all of it drawn")
}

// updateRun is a run of updateSteps, its stream open.
func updateRun(t *testing.T) *consoleModel {
	t.Helper()
	m, _ := runningConsole(t, updateSteps)
	emit(t, m, event(events.Event{Kind: events.KindOperationStarted, OpID: "op_1", OpType: domain.OpTypeBackup, StepCount: 6,
		Steps: []string{"Check this host", "Pull images", "Stage the release", "Start services", "Wait for health checks", "Smoke test"}}))
	return m
}

// Row 19: a step the plan did not list, or said had nothing to do, goes to the end
// of the group it is of; one skipped is counted with those that have nothing to do.
func TestAStepThePlanDidNotListIsInItsGroup(t *testing.T) {
	m := updateRun(t)
	row := func(text string) int { return lineIndex(t, columnText(m, paneTable), text) }
	assert.Contains(t, shown(m), "1 more has nothing to do")
	emit(t, m, updateStarted("pull-images", 1), finished("pull-images", time.Second, nil),
		updateStarted("smoke-test", 5), finished("smoke-test", time.Second, nil))
	assert.NotContains(t, shown(m), "nothing to do", "it had something to do after all")
	assert.Less(t, row("Stage the release"), row("Its pull-images"))
	assert.Less(t, row("Its pull-images"), row("Switch"), "before the services go down")
	assert.Less(t, row("Wait for health checks"), row("Its smoke-test"), "among the checks")

	skipped := event(events.Event{Kind: events.KindStepFinished, OpID: "op_1", StepID: "prune-releases", Status: string(domain.StepSkipped)})
	emit(t, m, updateStarted("prune-releases", 5), skipped)
	assert.Contains(t, shown(m), "1 more has nothing to do", "what was skipped is counted")
	assert.NotContains(t, columnText(m, paneTable), "Its prune-releases")
}

// A run's step says how long it has gone of what it took the last time; one its
// stream left open is done, or failed, as the run was.
func TestARunsStepSaysHowLongItTakes(t *testing.T) {
	last := ops.History{Operations: []domain.OperationRecord{{ID: "op_0", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded,
		Steps: []domain.StepRecord{{ID: "preflight", Status: domain.StepSucceeded, DurationMS: 5000}}}}}
	for name, ok := range map[string]bool{"done": true, "failed": false} {
		t.Run(name, func(t *testing.T) {
			m := updateRun(t)
			answer(m, panelHistory, last, nil)
			emit(t, m, updateStarted("preflight", 0))
			m.now = func() time.Time { return consoleClock.Add(2 * time.Second) }
			assert.Regexp(t, `Check this host +2 s of 5 s  ▄{6} `, shown(m))
			if ok {
				ended(t, m, `{"ok":true}`, nil)
				assert.Regexp(t, `✓  Check this host`, shown(m))
				assert.NotContains(t, shown(m), "not reached", "its stream only did not say")
				return
			}
			ended(t, m, `{"ok":false,"error":{"message":"no"}}`, errors.New("exit status 1"))
			assert.Regexp(t, `✗  Check this host`, shown(m))
			assert.Regexp(t, `·  Stage the release +not reached`, shown(m))
		})
	}
}

// Below 110 columns a review has a line a group: how long it takes, where the
// journal times all of it.
func TestANarrowReviewSumsItsGroups(t *testing.T) {
	m, _ := reviewed(t, ConsoleReview{Plan: "would run", Passed: true, Steps: updateSteps})
	answer(m, panelHistory, ops.History{Operations: []domain.OperationRecord{{ID: "op_0", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded,
		Steps: []domain.StepRecord{{ID: "preflight", Status: domain.StepSucceeded, DurationMS: 5000},
			{ID: "start-services", Status: domain.StepSucceeded, DurationMS: 4000}, {ID: "health-checks", Status: domain.StepSucceeded, DurationMS: 8000}}}}}, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	assert.Regexp(t, `Prepare  +\n`, shown(m), "one of its steps has no time: no guess")
	assert.Regexp(t, `Switch +~4 s  ▄{15}  services down`, shown(m))
	assert.Regexp(t, `Check +~8 s  ▄{30} `, shown(m))
	assert.Contains(t, shown(m), "4 steps run. 1 more has nothing to do.")
	assert.NotContains(t, shown(m), "Takes", "nor of the whole")
}

// A dry run that refused draws what it printed, whatever plan it got to.
func TestARefusedDryRunIsNotDrawnAsAPlan(t *testing.T) {
	m, _ := reviewed(t, ConsoleReview{Plan: "+ [1/5] check this host\n\nerror: the lock is held", Steps: updateSteps})
	assert.Contains(t, columnText(m, paneTable), "The dry run")
	assert.Contains(t, columnText(m, paneTable), "+ [1/5] check this host")
	assert.NotContains(t, columnText(m, paneTable), "Switch")
}

// The dry run read over a review leaves it only for the review.
func TestTheDryRunGoesBackToItsReview(t *testing.T) {
	m, _ := reviewed(t, ConsoleReview{Plan: "would run", Passed: true, Steps: backupPlan})
	press(m, "s")
	for _, k := range []string{"1", "3", "d", ":", "ctrl+p", "?"} {
		press(m, k)
		require.Equal(t, sceneLog, m.scene(), k)
	}
	pressAt(m, 6, 8)
	require.Equal(t, sceneLog, m.scene(), "nor by a click on a place")
	press(m, "esc")
	assert.Equal(t, sceneReview, m.scene())
	assert.Equal(t, viewOverview, m.nav.view)
}

// Typing after the keys were scrolled shows what it finds from its start.
func TestFindingAKeyStartsAtTheTop(t *testing.T) {
	m := newTestConsole(t, 120, 24, nil)
	listed(m, entries("demo"), nil)
	m.key("?")
	m.key("e")
	first := shown(m)
	m.key("pgdown")
	require.NotEqual(t, first, shown(m), "what e finds takes more than the screen")
	m.key("backspace")
	m.key("e")
	assert.Equal(t, first, shown(m))
	m.key("q")
	assert.True(t, m.nav.help, "q is typed")
}

// With every installation the scope, a log is one of them's own: another service's
// asked for before it is not drawn as its, and it is read once the slot is free,
// outliving a change of scope.
func TestAnotherInstallationsLogIsReadForIt(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("alpha", "beta"), nil)
	require.Empty(t, m.selected)
	var asked []string
	var err error
	m.reads.Logs = func(ctx context.Context, product, service string) (string, error) {
		asked, err = append(asked, product+"/"+service), ctx.Err()
		return "", nil
	}
	m.readServiceLog("beta", "web")
	m.readServiceLog("beta", "db")
	k := panelKey{"beta", panelLogs}
	_, cmd := m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, value: logTail{service: "web", text: "from web"}, at: consoleClock})
	assert.NotContains(t, shown(m), "from web")
	require.NotNil(t, cmd, "its own is asked for now")
	m.selStop()
	batch, ok := cmd().(tea.BatchMsg)
	require.True(t, ok)
	batch[0]()
	assert.Equal(t, []string{"beta/db"}, asked)
	require.NoError(t, err, "a scope that changes does not cut it short")
}

// A run's end moves the light to what to do next only where the arrows were on the
// run's steps, and Esc in the places leaves its place there.
func TestARunsEndLeavesTheArrowsInThePlaces(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	m.nav.focus = paneRail
	ended(t, m, `{"ok":true}`, nil)
	assert.Equal(t, paneRail, m.nav.focus)
	press(m, "esc")
	assert.NotNil(t, m.run, "Esc in the places is theirs")
}

// A command started from an ended run's place takes it, and closing goes back to
// where the first was started.
func TestARunAfterARunGoesBackToWhereTheFirstStarted(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	first := m.run
	ended(t, m, `{"ok":true}`, nil)
	require.Equal(t, viewRun, m.nav.view)
	drain(m, m.key("ctrl+p"))
	m.acting.cursor = slices.IndexFunc(m.paletteShown(), func(r paletteRow) bool { return r.kind == paletteRun })
	drain(m, m.key("enter"))
	require.Equal(t, sceneReview, m.scene())
	press(m, "y")
	require.NotSame(t, first, m.run)
	ended(t, m, `{"ok":true}`, nil)
	press(m, "esc")
	assert.Nil(t, m.run)
	assert.Equal(t, viewOverview, m.nav.view)
}

// Under the question the wheel moves nothing.
func TestTheWheelMovesNothingUnderAQuestion(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	m.jumpTo(viewActivity)
	var recs []domain.OperationRecord
	for range 80 {
		recs = append(recs, domain.OperationRecord{ID: "op_0", Type: domain.OpTypeRestart, Status: domain.StatusSucceeded})
	}
	answer(m, panelHistory, ops.History{Total: len(recs), Operations: recs}, nil)
	press(m, "q")
	require.Equal(t, sceneQuit, m.scene())
	at := m.layout().list
	wheel(m, at.x+2, at.y+4, tea.MouseWheelDown)
	press(m, "esc")
	assert.Zero(t, m.nav.list(int(viewActivity)).offset)
}

// The line that names what runs on the machine leaves the run in place to its own.
func TestTheRunningLineLeavesTheRunToItsPlace(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	rec := domain.OperationRecord{ID: "op_1", Type: domain.OpTypeBackup, Status: domain.StatusRunning}
	machine(m, panelSummaries, map[string]ops.Summary{"demo": {Running: &rec}}, nil)
	assert.Empty(t, m.stripLine())
	m.run.product = "other"
	assert.Contains(t, m.stripLine(), "demo")
}

// An installation that goes takes its scope away, and leaves the run in place shown.
func TestTheRunStaysShownWhenItsInstallationGoes(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	require.Equal(t, viewRun, m.nav.view)
	listed(m, entries("alpha", "beta"), nil)
	require.Empty(t, m.selected)
	assert.Equal(t, viewRun, m.nav.view)
}

// A console opened on a place only the one before had opens on the Overview.
func TestNoConsoleOpensOnARunItDoesNotHave(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	m.resume("demo/" + jumpAliases[viewRun])
	assert.Equal(t, viewOverview, m.nav.view)
}
