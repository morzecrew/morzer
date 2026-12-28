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
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// Spec 0085 P5: morzer's own update (§5.8).

// selfUpdating is what self-update's stream carries: its run opened with
// its six steps, then each step, the last one running.
func selfUpdating() []string {
	descs := []string{"download the release", "check the signed checksums", "run it once",
		"hold every installation's lock", "put it in place", "record it on each installation"}
	ids := []string{"download", "verify", "run", "lock", "swap", "record"}
	out := []string{event(events.Event{Kind: events.KindOperationStarted, OpID: "op_1", OpType: domain.OpTypeManagerUpdate,
		Description: "update morzer to 0.27.0", StepCount: len(descs), Steps: descs})}
	for i, id := range ids {
		out = append(out, startedAs(id, i, len(ids), descs[i]))
		if i < len(ids)-1 {
			out = append(out, finished(id, time.Second, nil))
		}
	}
	return out
}

var selfAct = ConsoleAction{Label: "update morzer to 0.27.0", Args: []string{"self-update", "--to=0.27.0"},
	Line: "morzer self-update --to=0.27.0"}

// fakeManager is the check, as the CLI answers it: nothing asked unasked
// without consent.
type fakeManager struct {
	consent bool
	newer   string
	err     error
	unread  []string
	partial bool
	asked   []bool
}

func (f *fakeManager) read(_ context.Context, asked bool) (ManagerFound, error) {
	f.asked = append(f.asked, asked)
	found := ManagerFound{Unread: f.unread, Partial: f.partial, TurnOn: "alpha"}
	if f.consent {
		found.AskedBy, found.TurnOn = []string{"beta"}, ""
	}
	switch {
	case !asked && !f.consent:
		found.NotAsked = true
		return found, nil
	case f.err != nil:
		return found, f.err
	}
	found.Newer = f.newer
	return found, nil
}

// managerConsole is the morzer place over every installation, morzer 0.26.0
// running, its check made at start.
func managerConsole(t *testing.T, f *fakeAct, check *fakeManager) *consoleModel {
	t.Helper()
	m := everyConsole(t, f)
	m.reads.Manager, m.version = check.read, "0.26.0"
	msg, ok := m.checkManager(false)().(managerMsg)
	require.True(t, ok)
	m.managerUpdate(msg)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "")}, nil)
	m.jumpTo(viewMorzer)
	return m
}

// Spec 0086 row 22: the place says whether this console checks for updates, and for
// which installations, a check that failed too; and the file it runs from.
func TestMorzersPlaceSaysWhatItChecksAndWhereItRuns(t *testing.T) {
	row := func(m *consoleModel, key string) string {
		m.jumpTo(viewMorzer)
		m.goRow(int(viewMorzer), key)
		for _, r := range m.managerRows() {
			if r.key == key {
				return strings.Join(strings.Fields(stripped(strings.Join(r.cells, " "))), " ")
			}
		}
		return ""
	}
	for name, tc := range map[string]struct {
		check  *fakeManager
		row    string
		detail string
	}{
		"on":             {&fakeManager{consent: true}, "Automatic checks on for beta", "on for beta"},
		"not looked for": {&fakeManager{partial: true}, "Automatic checks not read for every installation, as this user", "not read for every installation"},
		"on for one":     {&fakeManager{consent: true, partial: true}, "Automatic checks on for beta", "on for beta"},
		"not read":       {&fakeManager{unread: []string{"alpha"}}, "Automatic checks not read for alpha", "not read for alpha"},
		"on, and failed": {&fakeManager{consent: true, err: errors.New("no network")}, "Automatic checks on for beta", "on for beta"},
		"off":            {&fakeManager{}, "Automatic checks off", "off Asks GitHub"},
	} {
		t.Run(name, func(t *testing.T) {
			m := managerConsole(t, nil, tc.check)
			assert.Equal(t, tc.row, row(m, checksKey))
			assert.Contains(t, previewText(m), tc.detail)
			assert.Contains(t, previewText(m), "It only tells you: installing it stays your click.")
			if tc.check.consent {
				assert.Contains(t, previewText(m), "Set by manager.check on any installation here")
			} else {
				assert.Contains(t, previewText(m), "Sets manager.check on alpha")
			}
			assert.Equal(t, []string{"Check for updates  c"}, buttonsOf(m), "a console that only observes changes nothing")
			if name == "not read" {
				m.goRow(int(viewMorzer), managerKey)
				assert.Contains(t, previewText(m), "not checked: manager.check was not read for alpha", "which is not that it is off")
				m.manager.asked = ManagerFound{Partial: true}
				assert.Contains(t, previewText(m), "not checked: manager.check was not read for every installation, as this user")
				m.goRow(int(viewMorzer), checksKey)
			}
			asked := len(tc.check.asked)
			check(t, m, m.key("c"))
			assert.Len(t, tc.check.asked, asked+1)
		})
	}

	m := managerConsole(t, nil, &fakeManager{})
	assert.Empty(t, row(m, pathKey), "not told, not shown")
	m.path = "/usr/local/bin/morzer"
	assert.Equal(t, "Runs from /usr/local/bin/morzer", row(m, pathKey))
	assert.Equal(t, []string{"Copy path  y"}, buttonsOf(m))
	assert.Contains(t, fmt.Sprint(m.key("y")()), "/usr/local/bin/morzer")

	m = newTestConsole(t, 170, 27, nil)
	m.reads.Manager = (&fakeManager{}).read
	assert.Equal(t, "Automatic checks reading…", row(m, checksKey), "before the check at start answers")
	m.reads.Manager = nil
	assert.Empty(t, row(m, checksKey), "a console that cannot check says nothing of it")
}

// managerNote is morzer's Version row as its place draws it.
func managerNote(t *testing.T, m *consoleModel) string {
	t.Helper()
	view := m.nav.view
	defer m.setView(view)
	m.setView(viewMorzer)
	return tableLine(t, m, "Version")
}

// morzerPlace is where the places tell of morzer: its version beside its name, and the
// line of Settings, where its update is.
func morzerPlace(m *consoleModel) string {
	var out []string
	for _, l := range placeText(m) {
		if s := stripped(l); strings.Contains(s, "morzer") || strings.Contains(s, "Settings") {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return strings.Join(out, "\n")
}

// check lands what c, or the palette's row, asked.
func check(t *testing.T, m *consoleModel, cmd tea.Cmd) {
	t.Helper()
	require.NotNil(t, cmd)
	m.Update(cmd())
}

// Row 34: at start the console asks only where an installation consented;
// unasked, the morzer row says so, and c on it asks.
func TestMorzerIsCheckedAtStartOnlyWithConsent(t *testing.T) {
	t.Run("no consent", func(t *testing.T) {
		c := &fakeManager{newer: "0.27.0"}
		m := managerConsole(t, nil, c)
		assert.Equal(t, []bool{false}, c.asked)
		assert.Contains(t, managerNote(t, m), "not checked", "not asked is not up to date")
		assert.Contains(t, previewText(m), "not checked: no installation here has manager.check on")
		assert.NotContains(t, morzerPlace(m), "↑", "nothing was asked")
		assert.Contains(t, buttonsOf(m), "Check for updates  c")

		check(t, m, m.key("c"))
		assert.Equal(t, []bool{false, true}, c.asked, "c asks, the asking being the consent")
		assert.Regexp(t, `(?s)↑ 0\.26\.0\n▌ Settings +↑$`, morzerPlace(m), "the version and the place are marked")
		assert.Contains(t, managerNote(t, m), "0.27.0 is out")
		assert.NotContains(t, buttonsOf(m), "Update morzer  u", "a console that only observes offers no update")
	})
	t.Run("consent", func(t *testing.T) {
		c := &fakeManager{consent: true, newer: "0.27.0"}
		m := managerConsole(t, nil, c)
		assert.Contains(t, morzerPlace(m), "↑")
	})
	t.Run("up to date", func(t *testing.T) {
		m := managerConsole(t, nil, &fakeManager{consent: true})
		out := shown(m)
		assert.Contains(t, out, "up to date")
		assert.NotContains(t, morzerPlace(m), "↑")
	})
}

// Row 34: a check at start that fails draws nothing; one asked for says why.
func TestAFailedMorzerCheckIsSaidOnlyWhenAsked(t *testing.T) {
	c := &fakeManager{consent: true, err: errors.New("cannot reach github.com")}
	m := managerConsole(t, nil, c)
	assert.Contains(t, managerNote(t, m), "not checked", "a failed check at start draws nothing")
	assert.NotContains(t, shown(m), "cannot check")
	assert.NotContains(t, shown(m), "manager.check on", "an installation did consent")

	check(t, m, m.key("c"))
	out := shown(m)
	assert.Contains(t, out, "cannot check")
	assert.Contains(t, out, "cannot check for a newer morzer: cannot reach github.com")
}

// §5.8: Update morzer reviews self-update, runs it in place as no
// installation's run, and its end offers to restart into what it put in
// place, or later, which the header then says.
func TestUpdatingMorzerEndsOnARestart(t *testing.T) {
	updated := func(t *testing.T) (*consoleModel, *fakeAct) {
		t.Helper()
		f := &fakeAct{actions: []ConsoleAction{selfAct}, review: ConsoleReview{Plan: "would replace", Passed: true}}
		m := managerConsole(t, f, &fakeManager{consent: true, newer: "0.27.0"})
		assert.Equal(t, []string{"Update morzer  u", "Check for updates  c", "Copy version  y"}, buttonsOf(m))

		drain(m, m.key("u"))
		require.Len(t, f.reviewed, 1)
		assert.Equal(t, selfAct.Args, f.reviewed[0].Args)
		assert.Empty(t, m.acting.product, "morzer's, no installation's")
		landRun(m, m.key("y"))
		require.NotNil(t, m.run)
		assert.Empty(t, m.run.product)
		assert.Contains(t, shown(m), "Updating morzer")
		emit(t, m, selfUpdating()...)
		out := shown(m)
		assert.Contains(t, out, "✓  download the release", "each step as it ran")
		assert.Contains(t, out, "record it on each installation")
		assert.NotContains(t, out, "   Update morzer to 0.27.0", "the steps, not the run as one")
		assert.Contains(t, columnText(m, paneRail), "Self-update", "the places name what runs")
		ended(t, m, `{"ok":true,"data":{"path":"/usr/local/bin/morzer","from":"0.26.0","to":"0.27.0","updated":true}}`, nil)
		out = shown(m)
		assert.Contains(t, out, "Updated morzer")
		assert.Contains(t, out, "Installed 0.27.0")
		assert.Contains(t, out, "this console runs 0.26.0")
		assert.Equal(t, "↻ Restart into 0.27.0 enter", litOff(m)[0].text)
		assert.Equal(t, []string{"↻ Restart into 0.27.0", "Later  esc", "Read log  l", "Copy log  y"}, buttonsOf(m), "morzer keeps no release to roll back to")
		m.selected = "alpha"
		assert.Nil(t, m.readHeld(), "morzer's run has no installation to read again")
		m.selected = ""
		return m, f
	}

	t.Run("later", func(t *testing.T) {
		m, _ := updated(t)
		press(m, "esc")
		require.Nil(t, m.run)
		assert.Regexp(t, `(?s)↻ 0\.26\.0\n.*Settings +↻$`, morzerPlace(m), "and that a restart waits")
		assert.Contains(t, managerNote(t, m), "restart for 0.27.0")
		assert.Equal(t, "Restart into 0.27.0", buttonsOf(m)[0])
		assert.NotContains(t, strings.Join(buttonsOf(m), "\n"), "Update morzer", "it is in place")
		assert.Empty(t, m.restartInto)
		// One installation's palette has morzer's group too (p5#5).
		drain(m, m.choose("alpha"))
		drain(m, m.openAct())
		require.NotEmpty(t, m.paletteRows())
		for _, r := range m.paletteRows() {
			assert.NotContains(t, r.name, "Update morzer", "the palette: nothing to install")
		}
		press(m, "esc")
		assert.NotContains(t, shown(m), "is published", "nothing to install")
	})
	t.Run("restart", func(t *testing.T) {
		m, _ := updated(t)
		cmd := m.key("enter")
		require.NotNil(t, cmd)
		assert.IsType(t, tea.QuitMsg{}, cmd(), "the console ends, for the CLI to start the new one")
		assert.Equal(t, "/settings", m.restartInto, "the place it was on")
	})
	// ran ends the update with what the child that ran it said.
	ran := func(t *testing.T, data string) *consoleModel {
		t.Helper()
		f := &fakeAct{actions: []ConsoleAction{selfAct}, review: ConsoleReview{Passed: true}}
		m := managerConsole(t, f, &fakeManager{consent: true, newer: "0.27.0"})
		drain(m, m.key("u"))
		landRun(m, m.key("y"))
		require.NotNil(t, m.run)
		ended(t, m, `{"ok":true,"data":`+data+`}`, nil)
		return m
	}
	t.Run("what it could not lock or record", func(t *testing.T) {
		m := ran(t, `{"from":"0.26.0","to":"0.27.0","updated":true,"warnings":[`+
			`"/etc/locked cannot be read by this process, so the swap does not hold its locks",`+
			`"alpha's journal does not record the update: disk full"]}`)
		out := shown(m)
		assert.Contains(t, out, "! /etc/locked cannot be read", "beside the steps")
		assert.Contains(t, out, "! alpha's journal does not")
		assert.Contains(t, out, "Restart into 0.27.0", "the swap is done")
	})
	t.Run("nothing newer by then", func(t *testing.T) {
		m := ran(t, `{"from":"0.26.0","to":"0.26.0","updated":false}`)
		out := shown(m)
		assert.Contains(t, out, "Up to date")
		assert.NotContains(t, out, "Restart into")
	})
	t.Run("put in place by another first", func(t *testing.T) {
		// The binary at the path runs 0.27.0 already; this console 0.26.0.
		m := ran(t, `{"from":"0.27.0","to":"0.27.0","updated":false}`)
		out := shown(m)
		assert.Contains(t, out, "0.27.0 is in place already")
		assert.Equal(t, "↻ Restart into 0.27.0 enter", litOff(m)[0].text)
		press(m, "esc")
		assert.Contains(t, managerNote(t, m), "restart for 0.27.0")
		assert.Empty(t, m.managerNewer(), "not offered again")
	})
}

// A check asked for replaces what the last one asked for said.
func TestACheckAskedForSaysWhatItFound(t *testing.T) {
	c := &fakeManager{consent: true, err: errors.New("no route to host")}
	m := managerConsole(t, nil, c)
	check(t, m, m.key("c"))
	assert.Contains(t, m.outcome, "cannot check for a newer morzer")
	c.err, c.newer = nil, "0.27.0"
	check(t, m, m.key("c"))
	assert.Equal(t, "morzer 0.27.0 is published", m.outcome)
	assert.True(t, m.outcomeOK)
}

// q while sudo asks before a review quits: no review has started.
func TestQuitWhileSudoAsksBeforeAReview(t *testing.T) {
	act := selfAct
	act.Sudo, act.SudoReview = true, true
	f := &fakeAct{actions: []ConsoleAction{act}, review: ConsoleReview{Passed: true}}
	m := managerConsole(t, f, &fakeManager{consent: true, newer: "0.27.0"})
	m.act.Elevate = func(context.Context) (HandOverCommand, error) { return nil, nil }
	cmd := m.key("u")
	var msg tea.Msg
	for i := 0; ; i++ {
		require.NotNil(t, cmd)
		require.Less(t, i, 5, "sudo was never asked")
		if msg = cmd(); isElevate(msg) {
			break
		}
		_, cmd = m.Update(msg)
	}
	assert.Nil(t, press(m, "q"), "it waits for sudo")
	_, cmd = m.Update(msg)
	require.NotNil(t, cmd, "q was not honoured")
	assert.IsType(t, tea.QuitMsg{}, cmd())
	assert.Empty(t, f.reviewed, "no review after q")
}

// Spec 0086 row 22: a newer morzer is marked on its place, whose row reviews its
// update; the palette offers the check, and the update under morzer's own group.
func TestANewerMorzerIsOnItsPlace(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{selfAct}, review: ConsoleReview{Passed: true}}
	m := managerConsole(t, f, &fakeManager{consent: true, newer: "0.27.0"})
	assert.Contains(t, morzerPlace(m), "↑")
	assert.Contains(t, previewText(m), "0.27.0 is published")
	press(m, "enter")
	drain(m, m.key("enter"))
	require.Len(t, f.reviewed, 1)
	assert.Equal(t, selfAct.Args, f.reviewed[0].Args)

	press(m, "esc")
	drain(m, m.openAct())
	var labels []string
	for _, r := range m.paletteRows() {
		if r.group == "morzer" {
			labels = append(labels, r.name)
		}
	}
	assert.Equal(t, []string{"Update morzer to 0.27.0", "Check for updates", "Settings"}, labels)
}

// Row 39: a dry run that needs root has sudo's credentials before it runs.
func TestAReviewThatNeedsRootAsksSudoFirst(t *testing.T) {
	act := selfAct
	act.Sudo, act.SudoReview = true, true
	f := &fakeAct{actions: []ConsoleAction{act}, review: ConsoleReview{Passed: true}}
	m := managerConsole(t, f, &fakeManager{consent: true, newer: "0.27.0"})
	asked, before := 0, -1
	m.act.Elevate = func(context.Context) (HandOverCommand, error) {
		asked, before = asked+1, len(f.reviewed)
		return nil, nil
	}

	landRun(m, m.key("u"))
	assert.Equal(t, 1, asked)
	assert.Zero(t, before, "no dry run before sudo has its credentials")
	require.Len(t, f.reviewed, 1, "the review, once sudo has them")
	assert.Equal(t, actReview, m.acting.stage)
}

// Row 35: a console that restarted itself opens where it was, every
// installation included, whatever --product named and however many the
// inventory lists.
func TestARestartedConsoleOpensWhereItWas(t *testing.T) {
	for _, tc := range []struct {
		at, selectArg string
		product       string
		view          viewKind
	}{
		{"/rel", "", "", viewReleases},
		{"/rel", "demo", "", viewReleases},
		{"demo/settings", "", "demo", viewMorzer},
		{"demo/morzer", "", "demo", viewMorzer}, // as a console before 0.30 names it
		{"demo/bak", "", "demo", viewBackups},
		{"nonsense", "", "", viewOverview},
	} {
		t.Run(tc.at+" "+tc.selectArg, func(t *testing.T) {
			m := newConsoleModel(context.Background(), ConsoleOptions{Reads: fakeReads(), Resume: tc.at, Select: tc.selectArg})
			t.Cleanup(m.cancel)
			m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
			inventoried(m, entries("demo"), nil)
			assert.Equal(t, tc.product, m.selected)
			assert.Equal(t, tc.view, m.nav.view)
		})
	}
}

// Row 84: morzer's own update is under Activity's updates chip.
func TestMorzersUpdateIsAnUpdate(t *testing.T) {
	assert.Equal(t, domain.OpTypeManagerUpdate, opTypeOf(selfAct.Args))
	m := newTestConsole(t, 120, 40, nil)
	m.nav.chip = 2
	require.Equal(t, "updates", activityChips[m.nav.chip])
	assert.True(t, m.inChip(domain.OpTypeManagerUpdate, levelOK))
}

// Row 105: from one installation's palette, morzer's update is morzer's own,
// reviewed and run in no installation's name.
func TestMorzersUpdateFromOneInstallationIsNotItsOwn(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{selfAct}, review: ConsoleReview{Passed: true}}
	m := managerConsole(t, f, &fakeManager{consent: true, newer: "0.27.0"})
	drain(m, m.choose("alpha"))
	drain(m, m.openAct())
	at := slices.IndexFunc(m.paletteShown(), func(r paletteRow) bool { return r.name == "Update morzer to 0.27.0" })
	require.GreaterOrEqual(t, at, 0)
	m.acting.cursor = at
	press(m, "enter")
	require.Len(t, f.reviewed, 1)
	assert.Equal(t, "Update morzer to 0.27.0", m.reviewTitle())
	landRun(m, m.key("y"))
	require.NotNil(t, m.run)
	assert.Contains(t, shown(m), "Updating morzer")
	assert.NotContains(t, shown(m), "Updating morzer · alpha")
}

// p5#14: c pressed while the check at start is going is asked once that
// one answers, so a start with no consent does not swallow it.
func TestACheckAskedWhileTheStartsGoesIsAsked(t *testing.T) {
	c := &fakeManager{newer: "0.27.0"}
	m := everyConsole(t, nil)
	m.reads.Manager, m.version = c.read, "0.26.0"
	atStart := m.checkManager(false)
	require.NotNil(t, atStart)
	assert.Nil(t, m.checkManager(true), "one check at a time")
	first, ok := atStart().(managerMsg)
	require.True(t, ok)
	again := m.managerUpdate(first)
	require.NotNil(t, again, "c was not asked")
	second, ok := again().(managerMsg)
	require.True(t, ok)
	m.managerUpdate(second)
	assert.Equal(t, []bool{false, true}, c.asked)
	assert.Equal(t, "0.27.0", m.managerNewer())
}

// Where the places are not drawn, the first row marks morzer's version.
func TestTheVersionIsMarkedOnANarrowTerminal(t *testing.T) {
	m := managerConsole(t, nil, &fakeManager{consent: true, newer: "0.27.0"})
	m.Update(tea.WindowSizeMsg{Width: consoleMinW, Height: consoleMinH})
	head := func() string { return strings.Split(shown(m), "\n")[0] }
	assert.Contains(t, head(), "↑ 0.26.0")
	m.manager.installed = "0.27.0"
	assert.Contains(t, head(), "↻ 0.26.0")
}

// The theme is chosen on morzer's place too.
func TestTheThemeIsChosenOnMorzersPlace(t *testing.T) {
	m := managerConsole(t, nil, &fakeManager{})
	m.goRow(int(viewMorzer), themeKey)
	assert.Equal(t, []string{"Dark, in use", "Light"}, buttonsOf(m))
	presses(m, "enter", "right", "enter")
	assert.Equal(t, theme.ThemeLight, m.choice)
	assert.Equal(t, []string{"Dark", "Light, in use"}, buttonsOf(m))
}

func isElevate(msg tea.Msg) bool { _, ok := msg.(elevateMsg); return ok }
