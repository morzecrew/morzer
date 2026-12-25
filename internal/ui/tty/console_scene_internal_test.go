package tty

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/morzecrew/morzer/internal/ports"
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
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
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
		})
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
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := demoBackups(t, &fakeAct{actions: []ConsoleAction{restoreAct}})
			drain(m, m.key("e"))
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			presses(m, "i", "n", "s", "t")
			screen := shown(m)
			assert.Contains(t, typing(m), "[inst▏", "%v", size)
			assert.Contains(t, screen, "inst_demo", "%v", size)
			assert.NotContains(t, screen, "more line", "%v: no key scrolls a question", size)

			m, _ = runningConsole(t, backupPlan)
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			press(m, "q")
			assert.Contains(t, shown(m), "ended.", "%v: whether to quit, whole", size)
			assert.NotContains(t, shown(m), "more line", "%v", size)
		})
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
	m := newTestConsole(t, 80, 16, nil)
	listed(m, entries("demo"), nil)
	m.key("?")
	m.key("e")
	first := shown(m)
	m.key("backspace")
	m.key("pgdown")
	shown(m)
	require.NotZero(t, m.nav.helpAt, "the keys take more than the screen")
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
	_, cmd := m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, value: logTail{text: "from web"}, at: consoleClock})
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
	assert.Empty(t, m.selected, "Esc in the places is theirs: all installations")
	assert.Nil(t, m.run, "which closes what ended well")
	assert.Equal(t, viewOverview, m.nav.view)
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
	for _, v := range []viewKind{viewRun, viewSetup} {
		// Neither is there in a console that starts.
		m.resume("demo/" + jumpAliases[v])
		assert.Equal(t, viewOverview, m.nav.view)
	}
}

// Closing a run whose installation has gone goes where there is something to show:
// every installation, or with none left the setup.
func TestClosingARunWhoseInstallationWentGoesSomewhere(t *testing.T) {
	for name, tc := range map[string]struct {
		left  []string
		setup bool
	}{"others are left": {left: []string{"alpha", "beta"}}, "none is": {}, "none is, and it can set one up": {setup: true}} {
		t.Run(name, func(t *testing.T) {
			m, _ := runningConsole(t, backupPlan)
			if tc.setup {
				m.setup = (&fakeSetup{}).setup()
			}
			listed(m, entries(tc.left...), nil)
			ended(t, m, `{"ok":true}`, nil)
			require.Equal(t, viewRun, m.nav.view)
			press(m, "esc")
			assert.Nil(t, m.run)
			assert.NotEqual(t, viewRun, m.nav.view)
			assert.Empty(t, m.selected, "not the one that went")
			assert.NotPanics(t, func() { shown(m) })
			assert.Equal(t, tc.setup, m.nav.view == viewSetup)
		})
	}
}

// y copies the log shown, and nothing while it is still read.
func TestOnlyTheLogShownIsCopied(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("demo"), nil)
	m.readServiceLog("demo", "web")
	answer(m, panelLogs, logTail{text: "from web"}, nil)
	assert.Equal(t, tea.SetClipboard("from web")(), m.key("y")())
	m.readServiceLog("demo", "db")
	assert.Nil(t, m.key("y"))
	answer(m, panelLogs, nil, errors.New("no"))
	assert.Nil(t, m.key("y"))
}

// A log read for an installation since replaced by another of its name is dropped,
// and the one shown is read again.
func TestALogOfAReplacedInstallationIsReadAgain(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_1"}, nil)
	m.readServiceLog("demo", "web")
	k := panelKey{"demo", panelLogs}
	slot, gen := m.observation(k).slot, m.gen
	m.readPanel(panelStatus)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_2"}, nil)
	_, cmd := m.Update(panelMsg{slot: slot, key: k, gen: gen, value: logTail{text: "the old one's"}, at: consoleClock})
	assert.NotContains(t, shown(m), "the old one's")
	require.NotNil(t, cmd, "asked again")
	answer(m, panelLogs, logTail{text: "the new one's"}, nil)
	assert.Contains(t, shown(m), "the new one's")
}

// With nothing typed the arrows still reach Cancel, and Enter there cancels.
func TestAnEmptyFieldsCancelIsReached(t *testing.T) {
	for _, k := range []string{"tab", "right", "left"} {
		t.Run(k, func(t *testing.T) {
			m := demoBackups(t, &fakeAct{actions: []ConsoleAction{restoreAct}})
			drain(m, m.key("e"))
			press(m, "enter")
			require.Equal(t, sceneField, m.scene(), "Enter reviews nothing")
			presses(m, k, "enter")
			assert.Equal(t, sceneNone, m.scene(), k)
		})
	}
}

// What a command does, costs and runs is read whole at every size: scrolled where
// it does not fit, by a key the last row names or the wheel over it.
func TestACommandIsReadWholeAtEverySize(t *testing.T) {
	long := ConsoleAction{Label: "restart every service", CopyOnly: true, Args: []string{"restart"},
		Does: "restarts " + strings.Repeat("a-service, ", 200) + "in turn", Line: "morzer --product=demo restart --the-end"}
	for _, size := range [][2]int{{170, 24}, {120, 24}, {110, 20}, {100, 24}, {80, 24}, {60, 20}, {60, 16}} {
		for _, by := range []string{"ctrl+d", "wheel"} {
			t.Run(fmt.Sprintf("%dx%d by %s", size[0], size[1], by), func(t *testing.T) {
				m := overviewWith(t, &fakeAct{actions: []ConsoleAction{long, backup}}, demoStatus())
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				drain(m, m.key("ctrl+p"))
				typed(m, "every service")
				require.Contains(t, shown(m), "more line", "%v", size)
				assert.Contains(t, stripped(m.hints()), "ctrl+d scroll", "%v", size)
				at := m.layout().detail
				for range 80 {
					if by == "wheel" {
						wheel(m, at.x+2, at.y+2, tea.MouseWheelDown)
					} else {
						m.key("ctrl+d")
					}
					shown(m)
				}
				assert.Contains(t, shown(m), "--the-end", "%v by %s", size, by)
				assert.NotContains(t, stripped(m.hints()), "ctrl+d", "%v: at its end", size)
				end := shown(m)
				m.key("ctrl+u")
				assert.NotEqual(t, end, shown(m), "%v: the first key back moves it", size)
				m.key("backspace")
				assert.Zero(t, *m.textAt(), "what is typed starts at its start")
			})
		}
	}
}

// Another command's detail starts at its start, reached by a key or the wheel, and
// one that can only be copied names one key for it.
func TestAnotherCommandsDetailStartsAtItsStart(t *testing.T) {
	m := overviewWith(t, &fakeAct{actions: []ConsoleAction{stopAll, checkAct, backup}}, demoStatus())
	drain(m, m.key("ctrl+p"))
	typed(m, "stop")
	assert.Equal(t, 1, strings.Count(stripped(m.hints()), "copy"))
	for range "stop" {
		m.key("backspace")
	}
	list := m.layout().list
	for name, move := range map[string]func(){
		"a key":     func() { m.key("down") },
		"the wheel": func() { wheel(m, list.x+2, list.y+4, tea.MouseWheelDown) },
	} {
		t.Run(name, func(t *testing.T) {
			m.acting.cursor, m.acting.text = 0, 3
			move()
			require.Equal(t, 1, m.acting.cursor)
			assert.Zero(t, m.acting.text)
		})
	}
	assert.Contains(t, stripped(m.hints()), "tab copy the command")
}

// morzer's own place is there with no installation, so a run started on it goes
// back to it.
func TestMorzersOwnRunGoesBackToItsPlace(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	m.setup = (&fakeSetup{}).setup()
	m.run.from = place{product: "demo", view: viewMorzer}
	listed(m, nil, nil)
	ended(t, m, `{"ok":true}`, nil)
	press(m, "esc")
	assert.Equal(t, viewMorzer, m.nav.view)
}

// Closing goes back to every installation's scope where the run was started from
// it, whatever was opened meanwhile, and never to a view the scope has not.
func TestClosingARunGoesBackToItsScope(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	listed(m, entries("alpha", "demo"), nil)
	require.Equal(t, "demo", m.selected)
	m.run.from = place{view: viewActivity}
	ended(t, m, `{"ok":true}`, nil)
	press(m, "esc")
	assert.Empty(t, m.selected)
	assert.Equal(t, viewActivity, m.nav.view)

	m, _ = runningConsole(t, backupPlan)
	m.run.from = place{product: "demo", view: viewFleet}
	listed(m, entries("alpha", "beta"), nil)
	ended(t, m, `{"ok":true}`, nil)
	press(m, "esc")
	assert.Empty(t, m.selected)
	assert.Equal(t, viewOverview, m.nav.view, "every installation's has no Fleet")
}

// A step its stream never ended took until the run did, and no longer.
func TestAnEndedRunsClockStops(t *testing.T) {
	m := updateReviewed(t)
	press(m, "y")
	updateTo(t, m, "start-services")
	m.now = func() time.Time { return consoleClock.Add(3 * time.Second) }
	ended(t, m, "", errors.New("signal: killed"))
	m.now = func() time.Time { return consoleClock.Add(time.Hour) }
	assert.Regexp(t, `✗  Start services +3 s`, columnText(m, paneTable))
	assert.NotContains(t, shown(m), "1 h")
}

// With every installation the scope, one replaced by another of its name is seen
// in the reads of them all: a log still out is the one before's, and is read again.
func TestALogOfAnotherInstallationReplacedIsReadAgain(t *testing.T) {
	for name, land := range map[string]func(m *consoleModel, id string){
		"a summary": func(m *consoleModel, id string) {
			m.readMachine(panelSummaries)
			machine(m, panelSummaries, map[string]ops.Summary{"beta": {InstallationID: id}}, nil)
		},
		"a status": func(m *consoleModel, id string) {
			m.readMachine(panelAllStatus)
			machine(m, panelAllStatus, map[string]ops.Status{"beta": {Product: "beta", InstallationID: id}}, nil)
		},
		"its own status": func(m *consoleModel, id string) {
			m.requestOf("beta", panelStatus)
			k := panelKey{"beta", panelStatus}
			m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, value: ops.Status{Product: "beta", InstallationID: id}, at: consoleClock})
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestConsole(t, 170, 30, nil)
			listed(m, entries("alpha", "beta"), nil)
			land(m, "inst_1")
			k := panelKey{"beta", panelLogs}
			arrive := func(text string) tea.Cmd {
				_, cmd := m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, value: logTail{text: text}, at: consoleClock})
				return cmd
			}
			m.readServiceLog("beta", "web")
			land(m, "inst_1")
			arrive("the first's")
			assert.Contains(t, shown(m), "the first's", "the same installation still")

			m.requestOf("beta", panelLogs)
			land(m, "inst_2")
			m.requestOf("beta", panelLogs) // refused: the first is still out
			require.NotNil(t, arrive("the old one's"), "asked again")
			assert.NotContains(t, shown(m), "the old one's")
			arrive("the new one's")
			assert.Contains(t, shown(m), "the new one's", "and once")

			land(m, "inst_3")
			assert.NotContains(t, shown(m), "the new one's", "nor is one read before it")
			for i := range consoleMaxRead {
				m.slots[-1-i] = true // every place held by other reads
			}
			m.Update(consoleTickMsg(consoleClock))
			require.False(t, m.peek(k).pending, "refused")
			assert.NotContains(t, shown(m), "the new one's", "nor while it is asked for")
			clear(m.slots)
			m.Update(consoleTickMsg(consoleClock))
			require.True(t, m.peek(k).pending, "read again once a place is free")
			assert.NotContains(t, shown(m), "the new one's", "nor while it is read")
			arrive("the newest one's")
			assert.Contains(t, shown(m), "the newest one's")
		})
		t.Run(name+", first named while the log is read", func(t *testing.T) {
			m := newTestConsole(t, 170, 30, nil)
			listed(m, entries("alpha", "beta"), nil)
			m.readServiceLog("beta", "web")
			k := panelKey{"beta", panelLogs}
			slot, gen := m.observation(k).slot, m.gen
			land(m, "inst_1")
			land(m, "inst_2")
			m.Update(panelMsg{slot: slot, key: k, gen: gen, value: logTail{text: "the old one's"}, at: consoleClock})
			assert.NotContains(t, shown(m), "the old one's")
		})
	}
}

// A log whose read was refused, on a terminal too small to draw it, is read once
// it is not.
func TestALogRefusedOnASmallTerminalIsReadOnceItGrows(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("demo"), nil)
	m.readServiceLog("demo", "web")
	k := panelKey{"demo", panelLogs}
	m.handovers++ // a command handed the terminal meanwhile: what was read is dropped
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, value: logTail{text: "stale"}, at: consoleClock})
	m.Update(consoleTickMsg(consoleClock))
	require.False(t, m.peek(k).pending, "too small to read for")
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 30})
	m.Update(consoleTickMsg(consoleClock))
	require.True(t, m.peek(k).pending)
	answer(m, panelLogs, logTail{text: "ready"}, nil)
	assert.Contains(t, shown(m), "ready")
	m.Update(consoleTickMsg(consoleClock))
	assert.False(t, m.peek(k).pending, "read once: r reads it again")

	m.readServiceLog("demo", "db")
	answer(m, panelLogs, nil, errors.New("db has no container"))
	m.Update(consoleTickMsg(consoleClock))
	assert.False(t, m.peek(k).pending, "one that failed says so, and is left to r")

	m.openLog(logView{kind: logDoctor, product: "demo"})
	delete(m.panels, k)
	m.Update(consoleTickMsg(consoleClock))
	assert.NotContains(t, m.panels, k, "doctor's report is not a service's log")
}

// The log shown names its service for its own installation's reads alone.
func TestALogsServiceIsItsInstallationsOwn(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("alpha", "beta"), nil)
	m.selected = "alpha"
	var asked []string
	m.reads.Logs = func(_ context.Context, product, service string) (string, error) {
		asked = append(asked, product+"/"+service)
		return "", nil
	}
	m.readServiceLog("beta", "web")
	batch, ok := m.requestOf("alpha", panelLogs)().(tea.BatchMsg)
	require.True(t, ok)
	batch[0]()
	assert.Equal(t, []string{"alpha/"}, asked)
}

// The question a restore asks starts at its start, however far what the command
// does was scrolled.
func TestARestoresQuestionStartsAtItsStart(t *testing.T) {
	long := restoreAct
	long.Does = strings.Repeat("puts it back, ", 80)
	m := overviewWith(t, &fakeAct{actions: []ConsoleAction{long}}, demoStatus())
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 16})
	drain(m, m.key("ctrl+p"))
	m.key("ctrl+d")
	m.key("ctrl+d")
	require.NotZero(t, m.acting.text)
	drain(m, m.key("enter"))
	require.Equal(t, sceneField, m.scene())
	assert.Contains(t, shown(m), "Type the installation's id")
	assert.Contains(t, typing(m), "[▏")
}

// What a service's log could not be read for is said of that log alone.
func TestALogsErrorIsItsOwnServices(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("demo"), nil)
	m.readServiceLog("demo", "web")
	answer(m, panelLogs, logTail{text: "from web"}, nil)
	m.readServiceLog("demo", "db")
	answer(m, panelLogs, nil, errors.New("db has no container"))
	assert.Contains(t, shown(m), "db has no container")
	for _, other := range []string{"api", "web"} {
		m.readServiceLog("demo", other)
		assert.NotContains(t, shown(m), "db has no container", other)
	}
}

// What a replaced installation's log could not be read for does not stop the read
// of the one there now.
func TestAReplacedInstallationsErrorIsNotTheNewOnes(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("alpha", "beta"), nil)
	summary := func(id string) {
		m.readMachine(panelSummaries)
		machine(m, panelSummaries, map[string]ops.Summary{"beta": {InstallationID: id}}, nil)
	}
	summary("inst_1")
	m.readServiceLog("beta", "web")
	k := panelKey{"beta", panelLogs}
	m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, err: errors.New("the old one's error"), at: consoleClock})
	m.Update(consoleTickMsg(consoleClock))
	require.False(t, m.peek(k).pending, "its own error is left to r")
	summary("inst_2")
	m.Update(consoleTickMsg(consoleClock))
	assert.True(t, m.peek(k).pending)
	assert.NotContains(t, shown(m), "the old one's error")
}

// Doctor's report and the fleet's rows of an installation since replaced go,
// whichever read says so. One still read is asked for again, as no tick reads it, and
// one asked for since is kept when the other reads catch up.
func TestAReportOfAReplacedInstallationIsDropped(t *testing.T) {
	summary := func(m *consoleModel, id string) {
		m.readMachine(panelSummaries)
		machine(m, panelSummaries, map[string]ops.Summary{"beta": {InstallationID: id}}, nil)
	}
	status := func(m *consoleModel, id string) {
		m.readPanel(panelStatus)
		answer(m, panelStatus, ops.Status{Product: "beta", InstallationID: id}, nil)
	}
	for name, tc := range map[string]struct {
		kind         panelKind
		value        any
		first, later func(m *consoleModel, id string)
	}{
		"doctor, by a summary":     {panelDoctor, ops.DoctorReport{}, summary, status},
		"doctor, by its status":    {panelDoctor, ops.DoctorReport{}, status, summary},
		"the fleet, by a summary":  {panelFleet, ops.FleetReport{}, summary, status},
		"the fleet, by its status": {panelFleet, ops.FleetReport{}, status, summary},
	} {
		t.Run(name, func(t *testing.T) {
			m := newTestConsole(t, 170, 30, nil)
			listed(m, entries("alpha", "beta"), nil)
			drain(m, m.goScope("beta"))
			o := func() *observation { return m.peek(panelKey{"beta", tc.kind}) }
			tc.first(m, "inst_1")
			tc.later(m, "inst_1")

			m.request(tc.kind)
			tc.first(m, "inst_2")
			answer(m, tc.kind, tc.value, nil)
			assert.Nil(t, o().value, "the old one's")
			require.True(t, o().pending, "asked for again")
			answer(m, tc.kind, tc.value, nil)
			tc.later(m, "inst_2")
			assert.NotNil(t, o().value, "the others say so later, which is nothing new")
			tc.first(m, "")
			assert.NotNil(t, o().value, "nor one that could not tell")

			m.request(tc.kind)
			tc.first(m, "inst_3")
			assert.Nil(t, o().value, "what was kept while it is read again goes at once")
			answer(m, tc.kind, tc.value, nil)
			answer(m, tc.kind, tc.value, nil)
			require.NotNil(t, o().value)
			tc.first(m, "inst_4")
			assert.Nil(t, o().value, "so does what was read")
			require.True(t, o().pending, "which is asked for again too")
			answer(m, tc.kind, tc.value, nil)
			assert.NotNil(t, o().value)

			drain(m, m.goScope("alpha"))
			m.readMachine(panelSummaries)
			machine(m, panelSummaries, map[string]ops.Summary{"beta": {InstallationID: "inst_5"}}, nil)
			assert.Nil(t, o().value, "of one that is not the scope it goes")
			assert.False(t, o().pending, "and nobody asked for it")
		})
	}
}

// A read nobody waits for any more is not asked for again: of a log closed before
// it landed, or of a report left for another installation.
func TestAReadLeftIsNotAskedForAgain(t *testing.T) {
	land := func(m *consoleModel, k panelKey, gen int) {
		m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: gen, value: nil, at: consoleClock})
	}
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("alpha", "beta"), nil)
	k := panelKey{"beta", panelLogs}
	m.readServiceLog("beta", "web")
	m.closeLog()
	m.handovers++ // a command handed the terminal meanwhile: what was read is dropped
	land(m, k, m.gen)
	assert.False(t, m.peek(k).pending, "a log closed")

	k = panelKey{"beta", panelDoctor}
	drain(m, m.goScope("beta"))
	m.request(panelDoctor)
	gen := m.gen
	drain(m, m.goScope("alpha"))
	drain(m, m.goScope("beta"))
	require.NotEqual(t, gen, m.gen)
	land(m, k, gen)
	assert.False(t, m.peek(k).pending, "a report left")
}

// A log opened where the terminal is too small to read it does not take the error
// of the one before for its own, and is read once there is room.
func TestALogOpenedOnASmallTerminalIsReadOnceItGrows(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("demo"), nil)
	m.readServiceLog("demo", "db")
	answer(m, panelLogs, nil, errors.New("db has no container"))
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	m.readServiceLog("demo", "api")
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 30})
	assert.NotContains(t, shown(m), "db has no container")
	m.Update(consoleTickMsg(consoleClock))
	assert.True(t, m.peek(panelKey{"demo", panelLogs}).pending)
}

// A read asked for before an installation was known to be replaced lands after, and
// does not bring the one before back, whether or not its kind had said anything yet.
func TestALateReadDoesNotUndoAReplacement(t *testing.T) {
	for _, said := range []bool{false, true} {
		t.Run(fmt.Sprintf("said before: %v", said), func(t *testing.T) {
			m := newTestConsole(t, 170, 30, nil)
			listed(m, entries("alpha", "beta"), nil)
			summary := func(id string) {
				m.readMachine(panelSummaries)
				machine(m, panelSummaries, map[string]ops.Summary{"beta": {InstallationID: id}}, nil)
			}
			statuses := func(id string) {
				machine(m, panelAllStatus, map[string]ops.Status{"beta": {Product: "beta", InstallationID: id}}, nil)
			}
			summary("inst_1")
			if said {
				m.readMachine(panelAllStatus)
				statuses("inst_1")
			}
			m.readMachine(panelAllStatus)
			summary("inst_2")
			m.readServiceLog("beta", "web")
			k := panelKey{"beta", panelLogs}
			m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, value: logTail{text: "the new one's"}, at: consoleClock})
			m.checks = map[string]checked{"beta": {id: "inst_2"}}

			statuses("inst_1")
			assert.Contains(t, shown(m), "the new one's")
			_, ok := m.checkOf("beta")
			assert.True(t, ok, "nor is what its check found forgotten")
			assert.Equal(t, "inst_2", m.ids["beta"])
		})
	}
}

// A service's log open, or closed again, takes nothing from what else was read.
func TestALogLeavesTheOtherReadsTheirs(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{svcUp}}, nil)
	m.key("2")
	status := func() any { return m.peek(panelKey{"demo", panelStatus}).value }
	later := func() {
		m.now = func() time.Time { return consoleClock.Add(time.Minute) }
		m.peek(panelKey{"demo", panelStatus}).pending = false
		clear(m.slots)
		m.Update(consoleTickMsg(consoleClock))
		require.True(t, m.peek(panelKey{"demo", panelStatus}).pending, "read again")
	}
	m.readServiceLog("demo", "web")
	later()
	assert.NotNil(t, status(), "with it open")
	m.closeLog()
	later()
	assert.NotNil(t, status(), "and closed")
}

// A detail scrolled goes back to its start when its own installation is replaced, and
// not when another is.
func TestAnotherInstallationsReplacementLeavesTheScroll(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("alpha", "beta"), nil)
	drain(m, m.goScope("alpha"))
	summary := func(alpha, beta string) {
		m.readMachine(panelSummaries)
		machine(m, panelSummaries, map[string]ops.Summary{"alpha": {InstallationID: alpha}, "beta": {InstallationID: beta}}, nil)
	}
	summary("inst_a1", "inst_b1")
	m.nav.preview = 3
	summary("inst_a1", "inst_b2")
	assert.Equal(t, 3, m.nav.preview)
	summary("inst_a2", "inst_b2")
	assert.Zero(t, m.nav.preview)
}

// A summary asked for before an installation was named by another read, and naming
// another, is in doubt: it is read again on the next tick, not on its slow turn.
func TestASummaryInDoubtIsReadAgainAtOnce(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("alpha", "beta"), nil)
	summaries := func() *observation { return m.peek(panelKey{"", panelSummaries}) }
	land := func(id string) {
		machine(m, panelSummaries, map[string]ops.Summary{"beta": {InstallationID: id}}, nil)
	}
	require.True(t, summaries().pending)
	m.readMachine(panelAllStatus)
	machine(m, panelAllStatus, map[string]ops.Status{"beta": {Product: "beta", InstallationID: "inst_1"}}, nil)
	land("inst_2")
	require.Equal(t, "inst_1", m.ids["beta"], "it may be of the one before")
	m.Update(consoleTickMsg(consoleClock))
	require.True(t, summaries().pending)
	land("inst_2")
	assert.Equal(t, "inst_2", m.ids["beta"], "asked for since, it is not")
	m.Update(consoleTickMsg(consoleClock))
	assert.False(t, summaries().pending, "once")
}

// What is asked for again is read, not only marked so.
func TestADroppedReportIsReadAgain(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("alpha", "beta"), nil)
	drain(m, m.goScope("beta"))
	var ran []string
	m.reads.Doctor = func(_ context.Context, product string) (ops.DoctorReport, error) {
		ran = append(ran, product)
		return ops.DoctorReport{}, nil
	}
	m.readMachine(panelSummaries)
	machine(m, panelSummaries, map[string]ops.Summary{"beta": {InstallationID: "inst_1"}}, nil)
	m.request(panelDoctor)
	answer(m, panelDoctor, ops.DoctorReport{}, nil)
	m.readMachine(panelSummaries)
	k := panelKey{"", panelSummaries}
	_, cmd := m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, at: consoleClock,
		value: perInstallation[ops.Summary]{values: map[string]ops.Summary{"beta": {InstallationID: "inst_2"}}}})
	require.NotNil(t, cmd)
	batch, ok := cmd().(tea.BatchMsg)
	require.True(t, ok)
	batch[0]()
	assert.Equal(t, []string{"beta"}, ran)
}
