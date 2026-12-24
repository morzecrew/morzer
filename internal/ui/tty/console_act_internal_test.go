package tty

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeAct records what the console asked of the controller and answers as told.
type fakeAct struct {
	actions  []ConsoleAction
	offerErr error
	review   ConsoleReview
	voided   error
	reviewed []ConsoleAction
	handed   []ConsoleReview
	// dir holds a run's files; exit is how the run ends.
	dir  string
	exit error
}

// act is the fake as the console calls it, its runs' files in t's own
// directory, never the package's.
func (f *fakeAct) act(t *testing.T) ConsoleAct {
	if f.dir == "" {
		f.dir = t.TempDir()
	}
	return ConsoleAct{
		Offer: func(context.Context, string) ([]ConsoleAction, error) { return f.actions, f.offerErr },
		Review: func(_ context.Context, _ string, a ConsoleAction) (ConsoleReview, error) {
			f.reviewed = append(f.reviewed, a)
			r := f.review
			r.Action = a
			return r, nil
		},
		HandOver: func(_ context.Context, _ string, r ConsoleReview) (HandOverCommand, error) {
			f.handed = append(f.handed, r)
			if f.voided != nil {
				return nil, f.voided
			}
			return nil, nil
		},
		Run: func(_ context.Context, _ string, r ConsoleReview) (ConsoleRun, error) {
			f.handed = append(f.handed, r)
			if f.voided != nil {
				return ConsoleRun{}, f.voided
			}
			return f.files(), nil
		},
	}
}

// files are a run's two files, empty, and a Wait that returns at once.
func (f *fakeAct) files() ConsoleRun {
	run := ConsoleRun{Stream: filepath.Join(f.dir, "run.jsonl"), Result: filepath.Join(f.dir, "run.json"),
		Wait: func() error { return f.exit }}
	for _, p := range []string{run.Stream, run.Result} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			panic(err)
		}
	}
	return run
}

// press sends a key and lands what it started, as the program would.
func press(m *consoleModel, k string) tea.Cmd {
	cmd := m.key(k)
	if cmd == nil {
		return nil
	}
	switch msg := cmd().(type) {
	case offerMsg, reviewMsg, handOverMsg, startedMsg, elevateMsg:
		_, next := m.Update(msg)
		return next
	}
	return cmd
}

var backup = ConsoleAction{Label: "backup", Args: []string{"backup"}, Line: "morzer --product=demo backup"}

func actingConsole(t *testing.T, f *fakeAct) *consoleModel {
	t.Helper()
	m := newTestConsole(t, 120, 40, nil)
	f.dir = t.TempDir()
	m.act = f.act(t)
	listed(m, entries("demo"), nil)
	return m
}

// §5.8's flow in the model: the menu from the allowlist, the review with the
// command's own dry run, and the terminal handed over only on y.
func TestAnActionIsReviewedThenConfirmedBeforeItIsHandedOver(t *testing.T) {
	f := &fakeAct{
		actions: []ConsoleAction{backup, {Label: "update to 1.3.0", Args: []string{"update", "--to=1.3.0"}, Line: "morzer update --to=1.3.0"}},
		review:  ConsoleReview{Plan: "would run 3 steps\n  create-backup", Passed: true, Identity: "id"},
	}
	m := actingConsole(t, f)
	assert.Contains(t, shown(m), "ctrl+p commands")

	press(m, "ctrl+p")
	view := shown(m)
	assert.Contains(t, view, "type a command")
	assert.Contains(t, view, "›    Back up", "the row Enter does")
	assert.Contains(t, view, "Update to 1.3.0")
	assert.Contains(t, view, "$ morzer --product=demo backup", "what the row under the cursor runs is in the detail")
	press(m, "y")
	assert.Empty(t, f.handed, "y is a letter of the palette's filter, never a hand-over")
	press(m, "backspace")
	for _, r := range "upd" {
		press(m, string(r))
	}
	assert.NotContains(t, shown(m), "$ morzer --product=demo backup", "the filter keeps the rows it matches")
	review := m.key("enter")
	require.NotNil(t, review)
	assert.Nil(t, m.key("enter"), "an Enter typed while the dry run reads runs nothing")
	m.Update(review())
	require.Len(t, f.reviewed, 1)
	assert.Equal(t, []string{"update", "--to=1.3.0"}, f.reviewed[0].Args)
	view = shown(m)
	assert.Contains(t, view, "create-backup", "with no steps to draw, the dry run as printed")
	assert.Equal(t, "Update to 1.3.0 enter", litOff(m)[0].text, "the command is the review's first button")
	assert.Empty(t, f.handed)

	next := press(m, "y")
	require.Len(t, f.handed, 1)
	assert.Equal(t, "id", f.handed[0].Identity, "the run is checked against what was reviewed")
	assert.NotNil(t, next, "the run is read as it goes")
	assert.Nil(t, m.acting)
	require.NotNil(t, m.run, "the command runs in place")
}

// A dry run that refuses offers nothing to run; a review voided at the
// hand-over cannot be confirmed again, only reviewed again (T13).
func TestARefusedOrVoidedReviewRunsNothing(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup}, review: ConsoleReview{Plan: "error: the lock is held", Passed: false}}
	m := actingConsole(t, f)
	press(m, "ctrl+p")
	press(m, "enter")
	assert.Contains(t, shown(m), "the dry run did not pass, so there is nothing to run")
	assert.Nil(t, press(m, "y"))
	assert.Empty(t, f.handed)

	f.review.Passed, f.voided = true, errors.New("not run: its lock changed since the review")
	press(m, "esc")
	assert.Nil(t, m.acting)
	press(m, "ctrl+p")
	press(m, "enter")
	assert.Nil(t, press(m, "y"))
	assert.Contains(t, shown(m), "not run: its lock changed since the review")
	assert.Nil(t, press(m, "y"), "a voided review is not confirmed twice")
	assert.Len(t, f.handed, 1)

	drain(m, m.key("ctrl+p"))
	assertCommandsOnBackUp(t, m)
}

// A review that could not be made is not one that passed.
func TestAReviewThatFailedOffersNothingToRun(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup}}
	m := actingConsole(t, f)
	f.review = ConsoleReview{Passed: true}
	m.act.Review = func(context.Context, string, ConsoleAction) (ConsoleReview, error) {
		return f.review, errors.New("the dry run did not start: no such file")
	}
	press(m, "ctrl+p")
	press(m, "enter")
	assert.Contains(t, shown(m), "the dry run did not start")
	assert.Nil(t, press(m, "y"))
	assert.Empty(t, f.handed)

	drain(m, m.key("ctrl+p"))
	assertCommandsOnBackUp(t, m)
}

// While an action is open only the keys that act there are named: the columns'
// keys, refresh and help do nothing until Esc closes it.
func TestTheFooterNamesOnlyTheKeysAnOpenActionTakes(t *testing.T) {
	m := actingConsole(t, &fakeAct{actions: []ConsoleAction{backup}})
	press(m, "ctrl+p")
	footer := func() string { s := strings.Split(shown(m), "\n"); return s[len(s)-1] }
	for _, inert := range []string{"enter buttons", "/ find", "? keys"} {
		assert.NotContains(t, shown(m), inert)
	}
	assert.Contains(t, footer(), "enter review it   esc back   tab copy the command")
	press(m, "esc")
	assert.Contains(t, footer(), "? keys")
}

// While an action is open, a stray a is typed into the palette's filter, and
// anywhere else does nothing, so it cannot throw away a review or a dry run
// still out.
func TestAStrayAKeepsAnOpenActionWhereItIs(t *testing.T) {
	passed := ConsoleReview{Plan: "would run 3 steps", Passed: true, Identity: "id"}
	for _, tc := range []struct {
		stage    string
		offerErr error
		review   ConsoleReview
		landed   []string // pressed, each answer landed
		pending  string   // pressed last, its answer still out
	}{
		{stage: "the menu"},
		{stage: "a menu that could not be read", offerErr: errors.New("no state")},
		{stage: "a review in progress", review: passed, pending: "enter"},
		{stage: "a passed review", review: passed, landed: []string{"enter"}},
		{stage: "a refused review", review: ConsoleReview{Plan: "error: the lock is held"}, landed: []string{"enter"}},
		{stage: "a check before the hand-over", review: passed, landed: []string{"enter"}, pending: "y"},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			f := &fakeAct{actions: []ConsoleAction{backup}, offerErr: tc.offerErr, review: tc.review}
			m := actingConsole(t, f)
			for _, k := range append([]string{"ctrl+p"}, tc.landed...) {
				press(m, k)
			}
			var out tea.Cmd
			if tc.pending != "" {
				out = m.key(tc.pending)
				require.NotNil(t, out)
			}
			view := shown(m)
			assert.Nil(t, m.key("a"), "a starts nothing: no offer, no dry run")
			if m.acting.stage == actMenu {
				assert.Equal(t, "a", m.acting.typed, "the palette takes it as a letter")
			} else {
				assert.Equal(t, view, shown(m))
			}
			switch tc.pending {
			case "enter":
				m.Update(out())
				assert.Equal(t, "Back up enter", litOff(m)[0].text, "the dry run still out is shown when it lands")
			case "y":
				_, next := m.Update(out())
				assert.NotNil(t, next, "the check still out starts the run")
			}
		})
	}
}

// An answer for an action that was closed, or replaced, is not shown.
func TestALateAnswerForAClosedActionIsDropped(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup}}
	m := actingConsole(t, f)
	stale, ok := m.key("ctrl+p")().(offerMsg)
	require.True(t, ok)
	press(m, "esc")
	press(m, "ctrl+p")
	stale.actions = []ConsoleAction{{Label: "rollback to 0.9.0"}}
	m.Update(stale)
	assert.NotContains(t, shown(m), "0.9.0")
}

// The command's outcome is the console's status line, a failure shown as one,
// and every panel is read again (§5.8).
func TestTheConsoleComesBackSayingHowTheCommandEnded(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup}}
	m := actingConsole(t, f)
	settle(m)
	answer(m, panelStatus, nil, nil)
	m.nav.list(overviewList).key = rowConfig
	answer(m, panelConfig, nil, nil)

	exit := exec.Command("sh", "-c", "exit 9").Run()
	_, cmd := m.Update(handedBackMsg{label: backup.Label, err: exit})
	assert.Contains(t, shown(m), "backup exited with status 9")
	assert.NotNil(t, cmd)
	assert.True(t, m.observation(panelKey{"demo", panelConfig}).pending, "the tab shown is read again")
	assert.True(t, m.observation(panelKey{"demo", panelStatus}).pending, "and the status")

	// A row not chosen, read a moment before, is read again when it is.
	answer(m, panelStatus, demoStatus(), nil)
	m.nav.list(overviewList).key = rowChannel
	answer(m, panelSync, nil, nil)
	m.observation(panelKey{"demo", panelSync}).tried = consoleClock
	m.nav.list(overviewList).key = rowRelease
	m.Update(handedBackMsg{label: backup.Label})
	settle(m)
	answer(m, panelStatus, demoStatus(), nil)
	m.nav.list(overviewList).key = rowChannel
	m.readVisible(false)
	assert.True(t, m.observation(panelKey{"demo", panelSync}).pending)
}

// A read still out when the command was handed the terminal answers for before
// the command: it is dropped when it lands, and read again.
func TestAReadOutAcrossTheHandOverIsReadAgain(t *testing.T) {
	m := actingConsole(t, &fakeAct{actions: []ConsoleAction{backup}})
	settle(m)
	m.nav.list(overviewList).key = rowConfig
	m.readPanel(panelConfig)
	m.readInventory()
	k := panelKey{"demo", panelConfig}
	require.True(t, m.observation(k).pending)
	require.True(t, m.inventory.pending)
	before := panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, value: "before the command", at: consoleClock}
	listedBefore := inventoryMsg{slot: m.inventory.slot, entries: entries("demo", "before"), at: consoleClock}

	m.Update(handedBackMsg{label: backup.Label})
	m.Update(before)
	m.Update(listedBefore)
	assert.Nil(t, m.observation(k).value, "what was read before the command is not shown after it")
	assert.Len(t, m.entries, 1, "nor what was listed")

	m.Update(consoleTickMsg(consoleClock))
	assert.True(t, m.observation(k).pending, "the tab is read again")
	assert.True(t, m.inventory.pending, "and the list")
	answer(m, panelConfig, "after the command", nil)
	listed(m, entries("demo", "after"), nil)
	assert.Equal(t, "after the command", m.observation(k).value, "and what is read after it is shown")
	assert.Len(t, m.entries, 2)
}

func TestHowAHandedOverCommandEndedIsSaid(t *testing.T) {
	killed := exec.Command("sh", "-c", "kill -9 $$").Run()
	for _, c := range []struct {
		name string
		err  error
		want string
		ok   bool
	}{
		{"finished", nil, "backup finished", true},
		{"exited", exec.Command("sh", "-c", "exit 4").Run(), "backup exited with status 4", false},
		{"killed", killed, "backup was ended by a signal", false},
		{"not started", errors.New("no such file"), "backup did not run: no such file", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := HandOverOutcome("backup", c.err)
			assert.Equal(t, c.want, got)
			assert.Equal(t, c.ok, ok)
		})
	}
}

// Without a controller the console only observes: no key acts, and the
// palette offers no command.
func TestAConsoleWithNoControllerOffersNoAction(t *testing.T) {
	acting := overviewWith(t, &fakeAct{actions: []ConsoleAction{backup}}, demoStatus())
	acting.nav.help = true
	require.Contains(t, shown(acting), "Back up now", "with a controller the help names the command keys")

	m := newTestConsole(t, 120, 40, nil)
	listed(m, entries("demo"), nil)
	m.nav.help = true
	assert.NotContains(t, shown(m), "Back up now", "the help offers no command")
	m.nav.help = false
	for _, k := range []string{"u", "b", "z", "R"} {
		assert.Nil(t, m.key(k), k)
	}
	assert.Nil(t, m.acting)
	press(m, "ctrl+p")
	require.NotNil(t, m.acting)
	for _, r := range m.paletteShown() {
		assert.NotEqual(t, paletteRun, r.kind, r.name)
	}
}

// assertCommandsOnBackUp says the commands are drawn, the light on Back up, with
// what it runs beside them: where ctrl+p goes from a review that cannot be run.
func assertCommandsOnBackUp(t *testing.T, m *consoleModel) {
	t.Helper()
	require.Len(t, litOff(m), 1)
	assert.Contains(t, litOff(m)[0].text, "Back up")
	assert.Contains(t, columnText(m, panePreview), "$ "+backup.Line)
}
