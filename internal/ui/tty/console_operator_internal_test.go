package tty

import (
	"errors"
	"fmt"
	"os"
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

// What an operator meets when two things happen at once: a command that goes on, a
// read that lands, and what is open over either.

// hit is key k as the program sends it, which a read landing is told apart from.
func hit(m *consoleModel, keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, k := range keys {
		named := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "down": tea.KeyDown, "tab": tea.KeyTab}
		msg := tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
		if code, ok := named[k]; ok {
			msg = tea.KeyPressMsg{Code: code}
		} else if rest, ok := strings.CutPrefix(k, "ctrl+"); ok {
			msg = tea.KeyPressMsg{Code: []rune(rest)[0], Mod: tea.ModCtrl}
		}
		_, cmd = m.Update(msg)
	}
	return cmd
}

// roundConsole checks every one of alpha, beta and gamma, on Releases: alpha's goes.
func roundConsole(t *testing.T, f *fakeAct) *consoleModel {
	t.Helper()
	f.actions = append(f.actions, checkAct)
	m := setupConsole(t, f, &fakeSetup{}, nil, "alpha", "beta", "gamma")
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 44})
	rows, releases := map[string]ops.Summary{}, map[string][]ops.ReleaseEntry{}
	for _, p := range []string{"alpha", "beta", "gamma"} {
		rows[p] = summary(p, "1.0.0", "")
		releases[p] = []ops.ReleaseEntry{{Version: domain.MustParseVersion("1.0.0"), Current: true}}
	}
	machine(m, panelSummaries, rows, nil)
	hit(m, "3")
	machine(m, panelAllReleases, releases, nil)
	landRun(m, hit(m, "c"))
	require.NotNil(t, m.run)
	require.Equal(t, "alpha", m.run.product)
	return m
}

// nextOfRound ends the check that goes and returns what the console asks for then: a
// tick, where nothing was in the round's way.
func nextOfRound(t *testing.T, m *consoleModel) {
	t.Helper()
	require.NoError(t, os.WriteFile(m.run.files.Result, []byte(`{"ok":true,"data":{"installed":"1.0.0","available":false}}`), 0o600))
	m.Update(runExitedMsg{run: m.run})
	tailed(m)
	require.True(t, m.run.ended)
}

// offered lands the commands the round's next check waits for, and starts it.
func offered(t *testing.T, m *consoleModel, f *fakeAct) {
	t.Helper()
	a := m.acting
	require.NotNil(t, a)
	require.True(t, a.queued)
	_, cmd := m.Update(offerMsg{gen: a.gen, actions: f.actions})
	landRun(m, cmd)
}

// A check of every installation goes on under whatever is open, and takes neither the
// screen nor a key: a form, a filter, a review.
func TestARoundOfChecksTakesNothingFromTheOperator(t *testing.T) {
	t.Run("a filter", func(t *testing.T) {
		f := &fakeAct{}
		m := roundConsole(t, f)
		hit(m, "2", "/", "w")
		nextOfRound(t, m)
		require.Equal(t, sceneNone, m.scene(), "the next is asked for unseen")
		hit(m, "e", "b")
		assert.Equal(t, "web", m.nav.typed)
		offered(t, m, f)
		assert.Equal(t, "beta", m.run.product, "and goes on")
		assert.Equal(t, viewServices, m.nav.view)
		assert.Equal(t, "web", m.nav.typed)
	})
	t.Run("a form", func(t *testing.T) {
		f := &fakeAct{}
		m := roundConsole(t, f)
		pressPlace(t, m, "Set up another")
		send(m, enter)
		send(m, enter)
		require.True(t, m.settingUp.inForm)
		typed(m, "./bun")
		nextOfRound(t, m)
		typed(m, "dle")
		offered(t, m, f)
		assert.Equal(t, "beta", m.run.product)
		assert.Contains(t, shown(m), "./bundle")
	})
	t.Run("the commands", func(t *testing.T) {
		f := &fakeAct{}
		m := roundConsole(t, f)
		hit(m, "ctrl+p", "b", "e", "t")
		nextOfRound(t, m)
		require.Equal(t, sceneCommands, m.scene())
		assert.Equal(t, "bet", m.acting.typed)
		m.Update(consoleTickMsg(consoleClock))
		assert.Equal(t, "bet", m.acting.typed, "it waits while they are open")
		assert.Equal(t, []string{"beta", "gamma"}, m.toCheck)
		hit(m, "esc")
		m.Update(consoleTickMsg(consoleClock))
		offered(t, m, f)
		assert.Equal(t, "beta", m.run.product)
	})
	t.Run("commands opened as it starts", func(t *testing.T) {
		f := &fakeAct{}
		m := roundConsole(t, f)
		nextOfRound(t, m)
		require.True(t, m.acting.queued)
		hit(m, "ctrl+p")
		require.Equal(t, sceneCommands, m.scene())
		assert.Equal(t, []string{"beta", "gamma"}, m.toCheck, "it is not lost")
		hit(m, "esc")
		m.Update(consoleTickMsg(consoleClock))
		offered(t, m, f)
		assert.Equal(t, "beta", m.run.product)
		assert.Equal(t, []string{"gamma"}, m.toCheck, "nor asked twice")
	})
	t.Run("a command that goes", func(t *testing.T) {
		m := roundConsole(t, &fakeAct{})
		m.Update(consoleTickMsg(consoleClock))
		assert.Equal(t, []string{"beta", "gamma"}, m.toCheck, "the next waits for it")
		assert.NotContains(t, shown(m), "one at a time", "and says nothing of it")
	})
	t.Run("c again", func(t *testing.T) {
		m := roundConsole(t, &fakeAct{})
		nextOfRound(t, m)
		hit(m, "c")
		assert.Equal(t, []string{"gamma"}, m.toCheck, "the round is not begun again")
		assert.Contains(t, shown(m), "one at a time: check for updates")
	})
	t.Run("one that cannot start", func(t *testing.T) {
		m := roundConsole(t, &fakeAct{})
		nextOfRound(t, m)
		m.Update(offerMsg{gen: m.acting.gen, err: errors.New("beta is held")})
		assert.Equal(t, sceneNone, m.scene())
		assert.Nil(t, m.acting)
		assert.Empty(t, m.toCheck, "it ends the round")
		assert.Contains(t, shown(m), "cannot check beta: beta is held", "a line says why")
		c, _ := m.checkOf("beta")
		assert.Equal(t, "beta is held", c.err, "and its row")
	})
	t.Run("the log of the one before", func(t *testing.T) {
		f := &fakeAct{}
		m := roundConsole(t, f)
		m.jumpTo(viewRun)
		emit(t, m, opStarted, event(events.Event{Kind: events.KindStepOutput, StepID: "take", Message: "alpha has none newer"}))
		hit(m, "l")
		require.Contains(t, shown(m), "alpha has none newer")
		nextOfRound(t, m)
		offered(t, m, f)
		require.Equal(t, "beta", m.run.product)
		assert.Contains(t, shown(m), "alpha has none newer", "it is of the check it was opened from")
		assert.Contains(t, shown(m), "printed in alpha")
		assert.Contains(t, fmt.Sprint(hit(m, "y")()), "alpha has none newer")
		hit(m, "esc", "l")
		assert.NotContains(t, shown(m), "alpha has none newer", "opened again it is beta's")
	})
}

// The dry run read over a review goes with it, whatever takes the review away.
func TestADryRunGoesWithItsReview(t *testing.T) {
	f := &fakeAct{review: ConsoleReview{Plan: "would init", Passed: true, Steps: backupPlan}}
	m := roundConsole(t, f)
	pressPlace(t, m, "Set up another")
	send(m, enter)
	send(m, tea.KeyPressMsg{Code: '2', Text: "2"})
	send(m, enter)
	typed(m, "/tmp/x.export")
	send(m, enter)
	typed(m, "/tmp/id")
	send(m, enter)
	require.Equal(t, sceneReview, m.scene())
	hit(m, "s")
	require.Equal(t, sceneLog, m.scene())
	nextOfRound(t, m)
	m.Update(consoleTickMsg(consoleClock))
	assert.Contains(t, shown(m), "would init", "a round of checks leaves it")

	m, _ = reviewed(t, ConsoleReview{Plan: "would back up", Passed: true, Steps: backupPlan})
	hit(m, "s")
	m.setup = (&fakeSetup{}).setup()
	m.selected = ""
	listed(m, nil, nil)
	assert.NotPanics(t, func() { shown(m) }, "every installation gone")
	assert.Nil(t, m.nav.log)
}

// Each match in a log is come to in turn, those on its last page too, and then the
// first again.
func TestEveryMatchInALogIsReached(t *testing.T) {
	m := overviewWith(t, &fakeAct{}, demoStatus())
	hit(m, "l")
	lines := make([]string, 100)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i)
	}
	for _, i := range []int{10, 90, 95} {
		lines[i] += " ERROR"
	}
	answer(m, panelLogs, logTail{text: strings.Join(lines, "\n")}, nil)
	shown(m)
	hit(m, "/", "e", "r", "r", "o", "r", "enter")
	for _, want := range []string{"match 1 of 3", "match 2 of 3", "match 3 of 3", "match 1 of 3"} {
		assert.Contains(t, shown(m), want)
		assert.Contains(t, shown(m), want, "drawn again")
		hit(m, "n")
	}
	hit(m, "n") // the last
	last := shown(m)
	hit(m, "k")
	assert.NotEqual(t, last, shown(m), "one key back moves it")
}

// A log copied is said in a few words, where it was copied, and not on the next place.
func TestALogCopiedIsSaidShort(t *testing.T) {
	m := overviewWith(t, &fakeAct{}, demoStatus())
	hit(m, "l")
	answer(m, panelLogs, logTail{text: strings.Repeat("a line of it\n", 90)}, nil)
	assert.Equal(t, tea.SetClipboard(strings.Repeat("a line of it\n", 90))(), hit(m, "y")())
	assert.Contains(t, shown(m), "copied the log")
	hit(m, "esc")
	assert.NotContains(t, shown(m), "a line of it")
	assert.Contains(t, shown(m), "copied the log")
	hit(m, "3")
	assert.NotContains(t, shown(m), "copied the log")

	m, _ = reviewed(t, ConsoleReview{Plan: "step one\nstep two", Passed: true, Steps: backupPlan})
	hit(m, "s", "y")
	assert.Contains(t, shown(m), "copied the dry run")
	hit(m, "esc")
	assert.NotContains(t, shown(m), "step one")

	m, _ = runningConsole(t, backupPlan)
	hit(m, "1", "b")
	require.Contains(t, shown(m), "one at a time")
	ended(t, m, `{"ok":true}`, nil)
	assert.NotContains(t, shown(m), "one at a time", "it has ended")
}

// A read that lands under a review or the keys leaves the light on its button once
// they close, or gives it back to the list where the button is gone.
func TestAReadUnderAReviewLeavesTheLight(t *testing.T) {
	roll := ConsoleAction{Label: "rollback to 1.1.0", Args: []string{"rollback", "--to=1.1.0"}, Line: "morzer rollback"}
	f := &fakeAct{actions: []ConsoleAction{backup, roll}, review: ConsoleReview{Plan: "x", Passed: true, Steps: backupPlan}}
	m := overviewWith(t, f, demoStatus())
	hit(m, "enter")
	require.Equal(t, "Roll back to 1.1.0", m.buttons()[m.buttonAt()].label)
	drain(m, hit(m, "enter"))
	require.Equal(t, sceneReview, m.scene())
	st := demoStatus()
	st.StagedRelease = &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")}
	m.readPanel(panelStatus)
	answer(m, panelStatus, st, nil)
	hit(m, "esc")
	require.Contains(t, buttonsOf(m)[0], "Update to 1.3.0")
	assert.Equal(t, "Roll back to 1.1.0", m.buttons()[m.buttonAt()].label)

	m = demoBackups(t, &fakeAct{actions: []ConsoleAction{verifyAct}})
	m.readPanel(panelBackups)
	answer(m, panelBackups, []ports.BackupRef{{ID: "bkp_1", At: at(3 * time.Hour)}, {ID: "bkp_2", At: at(5 * time.Hour)}}, nil)
	hit(m, "enter", "?")
	m.readPanel(panelBackups)
	answer(m, panelBackups, []ports.BackupRef{{ID: "bkp_2", At: at(5 * time.Hour)}}, nil)
	hit(m, "esc")
	assert.Equal(t, paneTable, m.nav.focus, "the row it was on is gone")
}

// A run's detail starts at its start once it ends: what it came to, not where what it
// printed was scrolled to.
func TestAnEndedRunIsReadFromItsStart(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	lines := []string{opStarted, started("take", 0)}
	for i := range 10 {
		lines = append(lines, event(events.Event{Kind: events.KindStepOutput, StepID: "take", Message: fmt.Sprintf("volume %d", i)}))
	}
	emit(t, m, lines...)
	hit(m, "J", "J", "J", "J", "J", "J")
	require.NotZero(t, m.nav.preview)
	ended(t, m, `{"ok":false,"error":{"message":"there is no space left"}}`, errors.New("exit status 1"))
	assert.Contains(t, columnText(m, panePreview), "there is no space left")
}

// What was being typed in a place ends as another opens: a run's keys are its own.
func TestAFilterEndsWithItsPlace(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	hit(m, "2", "/", "w", "ctrl+c")
	require.Equal(t, sceneQuit, m.scene())
	hit(m, "enter")
	require.Equal(t, viewRun, m.nav.view)
	assert.Contains(t, columnText(m, paneTable), "Back up")
	hit(m, "l")
	assert.Equal(t, sceneLog, m.scene(), "l is read as a key")
	hit(m, "esc", "q")
	assert.Equal(t, sceneQuit, m.scene(), "and so is q")
}

// A plan too tall for its buttons names the key that brings the facts back.
func TestAShortPlanNamesItsWayBack(t *testing.T) {
	m := updateReviewed(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 18})
	assert.NotContains(t, stripped(m.hints()), "p the facts")
	hit(m, "p")
	assert.Contains(t, stripped(m.hints()), "p the facts")
	hit(m, "p")
	assert.False(t, m.acting.plan)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	hit(m, "p")
	assert.NotContains(t, stripped(m.hints()), "p the facts", "a button says it")
}

// Enter while a key's command is still asked for does nothing else, and the light in
// the commands stays on the row it was moved to as they land.
func TestCommandsThatLandMoveNothing(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{checkAct, backup}, review: ConsoleReview{Plan: "x", Passed: true, Steps: backupPlan}}
	m := overviewWith(t, f, demoStatus())
	cmd := hit(m, "b")
	hit(m, "enter")
	assert.False(t, m.peek(panelKey{"demo", panelDoctor}).pending, "doctor is not run for it")
	drain(m, cmd)
	assert.Equal(t, sceneReview, m.scene())
	hit(m, "esc")

	cmd = hit(m, "ctrl+p")
	hit(m, "down")
	was := m.paletteShown()[m.acting.cursor].label
	drain(m, cmd)
	assert.Equal(t, was, m.paletteShown()[m.acting.cursor].label)
	hit(m, "esc")
	drain(m, hit(m, "ctrl+p"))
	assert.Zero(t, m.acting.cursor, "one not moved is on the first command")
}

// Where only the notice that it needs more room is drawn no key starts or chooses
// anything, and q and ctrl+c still quit.
func TestNothingStartsUnseen(t *testing.T) {
	m, f := reviewed(t, ConsoleReview{Plan: "x", Passed: true, Steps: backupPlan})
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 12})
	assert.Nil(t, hit(m, "y"))
	assert.Nil(t, m.run)
	assert.Empty(t, f.handed)
	assert.IsType(t, tea.QuitMsg{}, hit(m, "q")())
	assert.IsType(t, tea.QuitMsg{}, hit(m, "ctrl+c")())

	m.Update(tea.WindowSizeMsg{Width: 180, Height: 44})
	hit(m, "esc")
	drain(m, hit(m, "ctrl+p"))
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 12})
	assert.Nil(t, hit(m, "enter"))
	assert.Nil(t, hit(m, "q"), "a letter of the filter")
	assert.Equal(t, sceneCommands, m.scene())

	m, _ = runningConsole(t, backupPlan)
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 12})
	assert.Nil(t, hit(m, "q"), "asked")
	assert.IsType(t, tea.QuitMsg{}, hit(m, "q")(), "and answered")
}

// A digit in a log read over the setup's form leaves the setup as it is.
func TestALogOverTheSetupLeavesItsKind(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup}}
	m := setupConsole(t, f, &fakeSetup{}, nil, "alpha", "beta")
	m.goScope("alpha")
	pressPlace(t, m, "Set up another")
	send(m, enter)
	send(m, tea.KeyPressMsg{Code: '2', Text: "2"})
	send(m, enter)
	require.True(t, m.settingUp.inForm)
	kind := m.settingUp.kind
	send(m, tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	typed(m, "read the logs")
	send(m, enter)
	require.Equal(t, sceneLog, m.scene())
	hit(m, "1")
	assert.Equal(t, kind, m.settingUp.kind)
	assert.Equal(t, sceneLog, m.scene())
	hit(m, "esc")
	assert.True(t, m.settingUp.inForm)
}

// A run's place says what its own installation's journal and status do, whichever
// installation is the scope, and goes on reading the status while it is shown.
func TestARunIsReadForItsOwnInstallation(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	answer(m, panelHistory, ops.History{Operations: []domain.OperationRecord{{ID: "op_0", Type: domain.OpTypeBackup,
		Status: domain.StatusSucceeded, Steps: []domain.StepRecord{
			{ID: "take", Status: domain.StepSucceeded, DurationMS: 3000}, {ID: "verify", Status: domain.StepSucceeded, DurationMS: 5000}}}}}, nil)
	emit(t, m, opStarted, started("take", 0))
	m.readMachine(panelAllHistory)
	machine(m, panelAllHistory, map[string]ops.History{"demo": {}}, nil)
	require.Contains(t, shown(m), "about 8 s left", "its own read, not the older one of them all")
	listed(m, entries("beta", "demo"), nil)
	drain(m, m.goScope("beta"))
	m.openRun()
	assert.Contains(t, shown(m), "about 8 s left")

	ended(t, m, `{"ok":true}`, nil)
	k := panelKey{"demo", panelStatus}
	land := func() {
		m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, value: demoStatus(), at: m.now()})
	}
	land()
	m.now = func() time.Time { return consoleClock.Add(time.Minute) }
	clear(m.slots) // the reads of the start, which land elsewhere
	m.Update(consoleTickMsg(m.now()))
	assert.True(t, m.peek(k).pending, "read again while it is shown")
	land()
	m.jumpTo(viewOverview)
	m.Update(consoleTickMsg(m.now()))
	assert.False(t, m.peek(k).pending, "and not once it is left")
}

// On the setup's place the last row says what Esc does there: it leaves the setup, and
// not the installation chosen.
func TestEscOnTheSetupsPlaceSaysWhatItDoes(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil, "alpha", "beta")
	m.goScope("alpha")
	m.nav.focus = paneRail
	for range 40 {
		if m.settingUp != nil {
			break
		}
		hit(m, "down")
	}
	require.NotNil(t, m.settingUp)
	scope := m.selected
	require.NotEmpty(t, scope)
	assert.Contains(t, stripped(m.hints()), "esc leave the setup")
	hit(m, "esc")
	assert.Nil(t, m.settingUp)
	assert.Equal(t, scope, m.selected)
	assert.Contains(t, stripped(m.hints()), "esc all installations")
}
