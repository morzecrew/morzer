package tty

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/teatest/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// Spec 0085 P1: the rail chooses the scope, every tab shows it, and the
// buttons under the tabs act on it.

// drain lands what cmd asks for, an offer then a review, until it asks for
// something else.
func drain(m *consoleModel, cmd tea.Cmd) {
	for cmd != nil {
		switch msg := cmd().(type) {
		case offerMsg, reviewMsg:
			_, cmd = m.Update(msg)
		default:
			return
		}
	}
}

// pressAt clicks at x, y and lands what the click asked for.
func pressAt(m *consoleModel, x, y int) {
	drain(m, m.click(tea.Mouse{X: x, Y: y, Button: tea.MouseLeft}))
}

// release is a release record at version v.
func release(v string) *domain.ReleaseRecord {
	return &domain.ReleaseRecord{Version: domain.MustParseVersion(v)}
}

func scopedReleases(m *consoleModel) {
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{
		"alpha": {{Version: domain.MustParseVersion("1.0.0"), Current: true}},
		"beta":  {{Version: domain.MustParseVersion("2.0.0"), Current: true}},
	}, nil)
}

// Row 4 and §6: the rail's choice changes every tab's scope, and esc goes
// back to every installation (row 5).
func TestTheRailChoiceChangesEveryTabsScope(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	listed(m, entries("alpha", "beta"), nil)
	assert.Empty(t, m.selected, "of several, every installation is the scope")
	assert.Equal(t, []viewKind{viewOverview, viewServices, viewReleases, viewBackups, viewActivity}, m.scopeTabs())

	press(m, "3")
	require.Equal(t, viewReleases, m.nav.view)
	scopedReleases(m)
	all := shown(m)
	assert.Contains(t, all, "1.0.0")
	assert.Contains(t, all, "2.0.0")
	assert.Contains(t, all, "INSTALLATION")

	// The rail: every installation, its line, a rule, then alpha.
	rail := m.layout().rect(paneRail)
	pressAt(m, rail.x+3, rail.y+4)
	require.Equal(t, "alpha", m.selected)
	assert.Equal(t, viewReleases, m.nav.view, "the tab stays where the new scope has it")
	one := shown(m)
	assert.Contains(t, one, "1.0.0")
	assert.NotContains(t, one, "2.0.0", "the other installation's releases are not this scope's")
	assert.Len(t, m.scopeTabs(), 6)

	press(m, "6")
	assert.Equal(t, viewFleet, m.nav.view)
	press(m, "esc")
	assert.Empty(t, m.selected, "esc chooses every installation")
	assert.Equal(t, viewOverview, m.nav.view, "every installation has no Fleet tab")
	press(m, "6")
	assert.Equal(t, viewOverview, m.nav.view, "a key past the scope's tabs does nothing")
	press(m, "2")
	assert.Equal(t, viewServices, m.nav.view, "every installation has Services")
	press(m, "4")
	assert.Equal(t, viewBackups, m.nav.view, "and Backups")
}

// p1#4: a machine with one installation opens on it.
func TestTheOnlyInstallationIsTheScope(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	listed(m, entries("solo"), nil)
	assert.Equal(t, "solo", m.selected)
	assert.Contains(t, shown(m), "Overview")
}

// The rail's arrows choose as they move; Enter in the machine's list
// chooses its row (p1#7).
func TestTheRailsArrowsAndAnEnterInTheListChoose(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	listed(m, entries("alpha", "beta"), nil)
	press(m, "shift+tab")
	require.Equal(t, paneRail, m.focused())
	press(m, "down")
	assert.Equal(t, "alpha", m.selected)
	press(m, "down")
	assert.Equal(t, "beta", m.selected)
	press(m, "down")
	assert.Equal(t, "beta", m.selected, "nothing past the last without setup")
	press(m, "up")
	press(m, "up")
	assert.Empty(t, m.selected)

	press(m, "enter")
	require.Equal(t, paneTable, m.focused(), "enter hands the keys to what the rail chose")
	press(m, "down")
	assert.Empty(t, m.selected, "the list's cursor chooses nothing")
	press(m, "enter")
	assert.NotEmpty(t, m.selected)
	assert.Equal(t, viewOverview, m.nav.view)
}

// Below 110 columns the rail is drawn alone while it has focus (p1#3).
func TestANarrowTerminalShowsTheRailOnlyWithFocus(t *testing.T) {
	m := newTestConsole(t, 100, 30, nil)
	listed(m, entries("alpha", "beta"), nil)
	assert.NotContains(t, shown(m), "Installations")
	press(m, "shift+tab")
	require.Equal(t, paneRail, m.focused())
	screen := shown(m)
	assert.Contains(t, screen, "Installations")
	assert.NotContains(t, screen, "NAME", "the list is not drawn under the rail")
	assertFits(t, m)
}

func overviewWith(t *testing.T, f *fakeAct, st ops.Status) *consoleModel {
	t.Helper()
	m := newTestConsole(t, 180, 44, nil)
	m.act = f.act(t)
	listed(m, entries("demo"), nil)
	settle(m)
	answer(m, panelStatus, st, nil)
	return m
}

// Rows 6 and 7: the Overview's buttons, the main one first; a key or a click
// presses one, and a press is its command's review.
func TestAButtonIsPressedByItsKeyOrAClick(t *testing.T) {
	update := ConsoleAction{Label: "update to 1.3.0", Args: []string{"update", "--to=1.3.0"}, Line: "morzer update --to=1.3.0"}
	rollback := ConsoleAction{Label: "rollback to 1.1.0", Args: []string{"rollback", "--to=1.1.0"}, Line: "morzer rollback --to=1.1.0"}
	f := &fakeAct{actions: []ConsoleAction{backup, update, rollback}, review: ConsoleReview{Plan: "would run", Passed: true}}
	m := overviewWith(t, f, ops.Status{Product: "demo", InstallationID: "inst_demo",
		CurrentRelease: release("1.2.0"), PreviousRelease: release("1.1.0"),
		StagedRelease: &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")},
		Services:      []ports.ServiceState{{Name: "web", State: "running"}}})

	bar := strings.Split(shown(m), "\n")[m.layout().main.y+2]
	for _, b := range []string{"Update to 1.3.0  u", "Back up now  b", "Roll back to 1.1.0  z", "Restart web  R", "More  ctrl+p"} {
		assert.Contains(t, bar, b)
	}
	assert.Less(t, strings.Index(bar, "Update to"), strings.Index(bar, "Back up now"), "the main one first")
	assert.Less(t, strings.Index(bar, "Restart web"), strings.Index(bar, "More"), "ctrl+p's last")
	assert.Contains(t, shown(m), "u update", "the status bar names the main button's key")

	drain(m, m.key("z"))
	require.Len(t, f.reviewed, 1)
	assert.Equal(t, rollback.Args, f.reviewed[0].Args)
	press(m, "esc")

	main := m.layout().main
	_, spans := m.buttonLine()
	pressAt(m, main.x+spans[1][0]+1, main.y+2)
	require.Len(t, f.reviewed, 2)
	assert.Equal(t, backup.Args, f.reviewed[1].Args, "a click on Back up now reviews the backup")
}

// A button with nothing to act on is not drawn, and an observing console
// draws no write button at all.
func TestAButtonWithNoSubjectIsNotDrawn(t *testing.T) {
	m := overviewWith(t, &fakeAct{actions: []ConsoleAction{backup}}, ops.Status{Product: "demo", InstallationID: "inst_demo",
		CurrentRelease: release("1.2.0"), Services: []ports.ServiceState{{Name: "web"}, {Name: "db"}}})
	bar, _ := m.buttonLine()
	assert.Contains(t, bar, "Back up now")
	assert.NotContains(t, bar, "Update to", "nothing staged")
	assert.NotContains(t, bar, "Roll back", "nothing to roll back to")
	assert.NotContains(t, bar, "Restart", "no one service to name")

	observing := overviewWith(t, &fakeAct{}, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")})
	observing.act = ConsoleAct{}
	bar, _ = observing.buttonLine()
	assert.NotContains(t, bar, "Back up now")
	assert.Contains(t, bar, "More")
}

// Row 8: a is no key; ctrl+p's rows are grouped, each with its key.
func TestThePaletteIsGroupedAndTheAKeyIsGone(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup}}
	m := overviewWith(t, f, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")})
	assert.Nil(t, m.key("a"))
	assert.Nil(t, m.acting)

	press(m, "ctrl+p")
	r, rowAt := m.paletteBox()
	box := strings.Split(shown(m), "\n")[r.y : r.y+r.h]
	var groups []string
	for i, line := range box {
		if rowAt[i] < 0 {
			if g := strings.TrimSpace(ansi.Cut(line, r.x+1, r.x+r.w-1)); g == "demo" || g == "Go to" || g == "Everything" {
				groups = append(groups, g)
			}
		}
	}
	assert.Equal(t, []string{"demo", "Go to", "Everything"}, groups)
	rows := m.paletteShown()
	require.NotEmpty(t, rows)
	assert.Equal(t, "backup", rows[0].label, "the scope's commands first")
	assert.Equal(t, "b", rows[0].key, "with the key of the button that reviews it")
}

// Row 21: a click on a palette row runs it; a click outside closes it; the
// wheel moves along its rows.
func TestAClickOnAPaletteRowRunsItAndOutsideClosesIt(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup}, review: ConsoleReview{Plan: "would run", Passed: true}}
	m := overviewWith(t, f, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")})

	press(m, "ctrl+p")
	r, rowAt := m.paletteBox()
	wheel(m, r.x+2, r.y+2, tea.MouseWheelDown)
	assert.Equal(t, 1, m.acting.cursor)
	wheel(m, r.x+2, r.y+2, tea.MouseWheelUp)
	assert.Equal(t, 0, m.acting.cursor)

	y := -1
	for i, row := range rowAt {
		if row == 0 {
			y = i
		}
	}
	require.GreaterOrEqual(t, y, 0)
	pressAt(m, r.x+4, r.y+y)
	require.Len(t, f.reviewed, 1, "the click ran the row: backup's review")
	press(m, "esc")

	press(m, "ctrl+p")
	require.NotNil(t, m.acting)
	pressAt(m, 0, m.height-1)
	assert.Nil(t, m.acting, "a click outside closes it")
}

// Row 20: behind an overlay the screen is in the shade role, its colours
// stripped; with colour off it is blank.
func TestBehindAnOverlayTheScreenIsShaded(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
	listed(m, entries("alpha", "beta"), nil)
	press(m, "?")
	lines := strings.Split(m.View().Content, "\n")
	last := lines[len(lines)-1]
	assert.Contains(t, last, "\x1b[38;2;43;45;72m", "the dark shade, #2B2D48")
	assert.NotRegexp(t, `[\pL\pN]`, stripped(last), "bars, no words: a terminal with a least contrast lifts words")
	assert.Contains(t, stripped(last), "▄▄")
	assert.NotContains(t, last, "\x1b[38;2;93;97;144m", "and not the faint role it replaces")

	blank := newTestConsole(t, 180, 44, nil)
	listed(blank, entries("alpha", "beta"), nil)
	press(blank, "?")
	screen := strings.Split(shown(blank), "\n")
	assert.Empty(t, strings.TrimSpace(screen[0]), "the header is blank behind the keys")
	assert.Empty(t, strings.TrimSpace(screen[len(screen)-1]))
}

// Row 23: the header is the brand and the host, the version as the host
// strip gives it.
func TestTheHeaderIsTheBrandAndTheHost(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	m.host = []string{"s3604", "ubuntu 22.04", "v0.26.0"}
	listed(m, entries("alpha", "beta"), nil)
	header := strings.Split(shown(m), "\n")[0]
	assert.True(t, strings.HasPrefix(header, "▬ ▬ morzer  │  s3604 · ubuntu 22.04 · v0.26.0"), header)
}

// Row 25: the keys in their groups.
func TestTheKeysAreInTheirGroups(t *testing.T) {
	m := newTestConsole(t, 180, 60, nil)
	listed(m, entries("alpha", "beta"), nil)
	var names []string
	for _, g := range m.helpGroups() {
		names = append(names, g.name)
	}
	assert.Equal(t, []string{"Move", "Act on the row", "Read", "Find", "While it runs", "Anywhere"}, names)
	press(m, "?")
	assert.NotContains(t, shown(m), "a hands a command the terminal")
}

// Row 22, #790: the setup opens beside the rail, and ctrl+p, ? and the mouse
// work there.
func TestSetupOpensBesideTheRailWithThePaletteHelpAndMouse(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil, "alpha")
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 44})
	press(m, "shift+tab")
	require.Equal(t, paneRail, m.focused())
	press(m, "down")
	press(m, "down")
	require.NotNil(t, m.settingUp, "the rail's last row is the setup")
	screen := shown(m)
	assert.Contains(t, screen, "Installations", "the rail stays beside it")
	assert.Contains(t, screen, "1 New")

	_, spans := m.setupTabs()
	main := m.layout().main
	pressAt(m, main.x+spans[2][0], main.y+1)
	assert.Equal(t, SetupKind(2), m.settingUp.kind, "a click chooses a setup tab")

	press(m, "?")
	assert.True(t, m.nav.help)
	press(m, "esc")
	press(m, "ctrl+p")
	require.NotNil(t, m.acting)
	press(m, "esc")

	rail := m.layout().rect(paneRail)
	pressAt(m, rail.x+3, rail.y+4)
	assert.Nil(t, m.settingUp, "choosing an installation leaves the setup")
	assert.Equal(t, "alpha", m.selected)
	assert.NotNil(t, m.setupKept, "its answers kept")
}

// The rail held at its end, or its chosen row clicked again, chooses nothing
// new, so an open log stays open.
func TestChoosingTheInstallationChosenKeepsWhatIsOpen(t *testing.T) {
	m := servicesConsole(t, &fakeAct{})
	press(m, "enter")
	require.True(t, m.nav.logs)
	press(m, "shift+tab")
	press(m, "shift+tab")
	require.Equal(t, paneRail, m.focused())
	press(m, "down")
	assert.Equal(t, "demo", m.selected)
	assert.True(t, m.nav.logs, "the log is still open")
	assert.Equal(t, viewServices, m.nav.view)
}

// §6, as a program: a click on the rail chooses the scope, a click on a
// button presses it, and a click on a palette row runs it. The renderer
// writes only the cells that change, so what each click did is heard from
// the reads and reviews it starts, not read off the stream.
func TestTheMouseChoosesPressesAndRunsInTheProgram(t *testing.T) {
	statuses, offers, reviews := make(chan string, 256), make(chan string, 16), make(chan string, 16)
	say := func(c chan string, v string) {
		select {
		case c <- v:
		default:
		}
	}
	act := func(product string) []ConsoleAction {
		return []ConsoleAction{
			{Label: "backup", Args: []string{"backup"}, Line: "morzer --product=" + product + " backup", Does: "takes a backup"},
			{Label: "restart web", Args: []string{"restart", "web"}, Service: "web", Line: "morzer --product=" + product + " restart web", Does: "restarts web"},
		}
	}
	status := func(p string) ops.Status {
		return ops.Status{Product: p, InstallationID: "inst_" + p, CurrentRelease: release("1.2.0"),
			Services: []ports.ServiceState{{Name: "web", State: "running"}}}
	}
	reads := fakeReads()
	reads.Inventory = func(context.Context) ([]ops.InstallationEntry, error) { return entries("alpha", "beta"), nil }
	reads.Status = func(_ context.Context, p string) (ops.Status, error) {
		say(statuses, p)
		return status(p), nil
	}
	console := ConsoleAct{
		Offer: func(_ context.Context, p string) ([]ConsoleAction, error) {
			say(offers, p)
			return act(p), nil
		},
		Review: func(_ context.Context, _ string, a ConsoleAction) (ConsoleReview, error) {
			say(reviews, a.Label)
			return ConsoleReview{Plan: "the plan of " + a.Label, Passed: true}, nil
		},
	}

	// Where to click: a model in the same state, drawn at the same size.
	twin := newTestConsole(t, 180, 44, nil)
	twin.act = console
	listed(twin, entries("alpha", "beta"), nil)
	rail := twin.layout().rect(paneRail)
	twin.railChoose(railItem{product: "alpha"})
	answer(twin, panelStatus, status("alpha"), nil)
	main := twin.layout().main
	bar, spans := twin.buttonLine()
	require.Contains(t, bar, "Back up now")
	drain(twin, twin.key("ctrl+p"))
	box, rowAt := twin.paletteBox()
	restart := -1
	for y, row := range rowAt {
		if row >= 0 && twin.paletteShown()[row].label == "restart web" {
			restart = y
		}
	}
	require.GreaterOrEqual(t, restart, 0)

	m := newConsoleModel(context.Background(), ConsoleOptions{Theme: theme.New(false, true), Reads: reads, Act: console})
	tm := teatest.NewTestModel(t, m, teatest.WithInitialTermSize(180, 44))
	click := func(x, y int) { tm.Send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}) }
	// heard clicks until c says want: a click the screen is not yet drawn
	// for does nothing, and the next one lands.
	heard := func(c chan string, want string, x, y int) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			click(x, y)
			select {
			case got := <-c:
				if got == want {
					return
				}
			case <-time.After(200 * time.Millisecond):
			case <-deadline:
				t.Fatalf("no click at %d,%d gave %q", x, y, want)
			}
		}
	}
	teatest.WaitFor(t, tm.Output(), func(b []byte) bool { return strings.Contains(string(b), "All installations") },
		teatest.WithDuration(5*time.Second))

	heard(statuses, "alpha", rail.x+3, rail.y+4)
	time.Sleep(100 * time.Millisecond) // the status lands, and its buttons with it
	heard(reviews, "backup", main.x+spans[0][0]+1, main.y+2)

	tm.Send(tea.KeyPressMsg{Code: tea.KeyEscape})
	for len(offers) > 0 {
		<-offers // the button's own, before ctrl+p asks again
	}
	tm.Send(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	select {
	case <-offers:
	case <-time.After(5 * time.Second):
		t.Fatal("ctrl+p asked for no commands")
	}
	time.Sleep(100 * time.Millisecond) // the commands land in the palette
	heard(reviews, "restart web", box.x+4, box.y+restart)

	tm.Send(tea.KeyPressMsg{Code: tea.KeyEscape})
	tm.Send(tea.KeyPressMsg{Code: 'q', Text: "q"})
	tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))
}

// The rail's first lines share their rows with the tabs and the buttons: a
// click there is the rail's, so All installations is chosen by it.
func TestAClickOnAllInstallationsChoosesThem(t *testing.T) {
	for _, line := range []struct {
		name string
		y    int
	}{{"its name", 1}, {"what needs you", 2}} {
		t.Run(line.name, func(t *testing.T) {
			m := newTestConsole(t, 180, 44, nil)
			listed(m, entries("alpha", "beta"), nil)
			rail := m.layout().rect(paneRail)
			pressAt(m, rail.x+3, rail.y+4)
			require.Equal(t, "alpha", m.selected)
			pressAt(m, rail.x+3, rail.y+line.y)
			assert.Empty(t, m.selected, "the line chooses every installation")
		})
	}
}

// #790: ctrl+p opens the palette from inside the setup form too, where ?
// is typed.
func TestCtrlPOpensThePaletteInTheSetupForm(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
	require.NotNil(t, m.settingUp)
	press(m, "enter")
	require.True(t, m.settingUp.inForm)
	m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	assert.NotNil(t, m.acting, "the palette is open")
	press(m, "esc")
	assert.True(t, m.settingUp.inForm, "the form is where it was")
}

// Setup chosen on a narrow rail is reached with enter or tab: the rail lets
// go before the setup takes its keys.
func TestANarrowRailHandsTheSetupItsKeysOnlyOnceItLetsGo(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil, "alpha")
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	press(m, "shift+tab")
	require.Equal(t, paneRail, m.focused())
	press(m, "down")
	press(m, "down")
	require.NotNil(t, m.settingUp)
	assert.NotContains(t, shown(m), "1 New", "the rail alone is drawn")
	press(m, "enter")
	assert.NotEqual(t, paneRail, m.focused())
	assert.False(t, m.settingUp.inForm, "enter left the rail and started no form")
	assert.Contains(t, shown(m), "1 New")
}

// Keys typed while the rail alone is drawn, or below the least size, press
// no hidden button.
func TestAHiddenButtonRowPressesNothing(t *testing.T) {
	for _, hidden := range []struct {
		name string
		hide func(t *testing.T, m *consoleModel)
	}{
		{"the rail alone", func(t *testing.T, m *consoleModel) {
			m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
			press(m, "shift+tab")
			require.Equal(t, paneRail, m.focused())
		}},
		{"below the least size", func(t *testing.T, m *consoleModel) {
			m.Update(tea.WindowSizeMsg{Width: 100, Height: 1})
			require.NotEqual(t, paneRail, m.focused())
		}},
	} {
		t.Run(hidden.name, func(t *testing.T) {
			f := &fakeAct{actions: []ConsoleAction{backup}}
			m := overviewWith(t, f, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")})
			hidden.hide(t, m)
			drain(m, m.key("b"))
			assert.Empty(t, f.reviewed, "b pressed a button not on screen")
			assert.NotContains(t, m.statusBar(), "b back up")
		})
	}
}

// The buttons fit their line, the last going first, and More stays.
func TestTheButtonsFitTheirLine(t *testing.T) {
	update := ConsoleAction{Label: "update to 1.3.0", Args: []string{"update", "--to=1.3.0"}}
	f := &fakeAct{actions: []ConsoleAction{backup, update}}
	m := overviewWith(t, f, ops.Status{Product: "demo", InstallationID: "inst_demo",
		CurrentRelease: release("1.2.0"), PreviousRelease: release("1.1.0"),
		StagedRelease: &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")},
		Services:      []ports.ServiceState{{Name: "a-service-with-a-long-name", State: "running"}}})
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 30})
	bar, spans := m.buttonLine()
	assert.LessOrEqual(t, spans[len(spans)-1][1], m.layout().main.w, bar)
	assert.Contains(t, bar, "More")
	assert.Contains(t, bar, "Update to 1.3.0", "the first stays")
	assert.Len(t, spans, len(m.buttons()), "a key presses only a button drawn")
}

// A scope's tabs say its own read failures and its own empty journal, and
// its journal is its own read.
func TestAScopeSaysOnlyItsOwnReads(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	listed(m, entries("alpha", "beta"), nil)
	machine(m, panelAllHistory, map[string]ops.History{}, map[string]error{"alpha": errors.New("alpha's journal timed out")})
	press(m, "3")
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{
		"alpha": {{Version: domain.MustParseVersion("1.0.0"), Current: true}},
	}, map[string]error{"beta": errors.New("beta's releases unreadable")})
	assert.Contains(t, shown(m), "beta's releases unreadable")
	m.railChoose(railItem{product: "alpha"})
	assert.NotContains(t, shown(m), "beta's releases unreadable")
	assert.NotContains(t, shown(m), "not current")

	press(m, "5")
	require.Equal(t, viewActivity, m.nav.view)
	assert.True(t, m.observation(panelKey{"alpha", panelHistory}).pending, "alpha's journal is read on its own")
	answer(m, panelHistory, ops.History{}, nil)
	v := shown(m)
	assert.Contains(t, v, "nothing in this installation's journal")
	assert.NotContains(t, v, "alpha's journal timed out", "the machine's read is not the one shown")
	assert.NotContains(t, v, "not current", "nor is its footer")
	m.readVisible(true)
	assert.False(t, m.observation(panelKey{"", panelAllHistory}).pending, "the machine's journal is not read for one installation")
}

// Under the setup the wheel scrolls nothing it hides; below its least size
// the console takes no click and no wheel.
func TestTheMouseReachesOnlyWhatIsDrawn(t *testing.T) {
	var names []string
	for _, e := range manyEntries(40) {
		names = append(names, e.Product)
	}
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil, names...)
	m.railChoose(railItem{setup: true})
	require.NotNil(t, m.settingUp)
	main := m.layout().main
	wheel(m, main.x+5, main.y+10, tea.MouseWheelDown)
	assert.Zero(t, m.nav.list(int(viewOverview)).offset)

	m.Update(tea.WindowSizeMsg{Width: 3, Height: 1})
	press(m, "ctrl+p")
	require.NotNil(t, m.acting)
	cursor := m.acting.cursor
	assert.NotPanics(t, func() { click(m, 0, 0); click(m, 1, 0); wheel(m, 0, 0, tea.MouseWheelDown) })
	assert.Equal(t, cursor, m.acting.cursor, "the wheel moves no palette row it does not draw")
}

// A read from the palette leaves the setup, its answers kept, to show what
// it reads.
func TestAPaletteReadLeavesTheSetup(t *testing.T) {
	for _, read := range []struct {
		name  string
		shows func(m *consoleModel) bool
	}{
		{"run doctor", func(m *consoleModel) bool { return m.nav.tab == tabDoctor }},
		{"read the logs", func(m *consoleModel) bool { return m.nav.logs }},
	} {
		t.Run(read.name, func(t *testing.T) {
			m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil, "alpha")
			m.Update(tea.WindowSizeMsg{Width: 180, Height: 44})
			m.railChoose(railItem{product: "alpha"})
			m.railChoose(railItem{setup: true})
			require.NotNil(t, m.settingUp)
			press(m, "ctrl+p")
			typed(m, read.name)
			press(m, "enter")
			assert.Nil(t, m.settingUp)
			assert.NotNil(t, m.setupKept)
			assert.True(t, read.shows(m), "what it reads is shown")
		})
	}
}

// All chosen again is still the operator's choice: an inventory of one does
// not take it back.
func TestChoosingAllAgainIsKept(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	listed(m, entries("alpha", "beta"), nil)
	m.railChoose(railItem{})
	listed(m, entries("alpha"), nil)
	assert.Empty(t, m.selected)
}

// With no colour to draw a button's ground, as under NO_COLOR, it is
// bracketed.
func TestAButtonWithNoGroundIsBracketed(t *testing.T) {
	assert.Equal(t, "[Back up now  b]", theme.NewConsoleOn(true, true, colorprofile.Ascii).Press("Back up now  b", false))
	assert.Equal(t, "[Back up now  b]", theme.NewConsoleOn(true, true, colorprofile.Ascii).Press("Back up now  b", true))
	assert.Equal(t, " Back up now  b ", ansi.Strip(theme.NewConsoleOn(true, true, colorprofile.TrueColor).Press("Back up now  b", false)))
}

// The help names the tab keys the scope has: five for every installation,
// six for one.
func TestTheHelpNamesTheScopesTabKeys(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	listed(m, entries("alpha", "beta"), nil)
	press(m, "?")
	assert.Contains(t, shown(m), "1 to 5")
	press(m, "esc")
	m.railChoose(railItem{product: "alpha"})
	press(m, "?")
	assert.Contains(t, shown(m), "1 to 6")
}

// The costs the buttons, the palette and a review say come from the
// journal, so every tab reads the chosen installation's: choosing another
// on Services reads its journal there.
func TestEveryTabReadsTheChosenJournal(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	listed(m, entries("alpha", "beta"), nil)
	m.railChoose(railItem{product: "alpha"})
	press(m, "2")
	require.Equal(t, viewServices, m.nav.view)
	// Every read out answered, so the four places are free.
	answer(m, panelStatus, ops.Status{Product: "alpha"}, nil)
	settle(m)
	drain(m, m.railChoose(railItem{product: "beta"}))
	require.Equal(t, viewServices, m.nav.view)
	assert.True(t, m.observation(panelKey{"beta", panelHistory}).pending, "beta's journal is read on Services")
}

// Doctor opened from a service's log leaves the log, so l opens it again
// where it is drawn.
func TestDoctorFromALogLeavesIt(t *testing.T) {
	m := servicesConsole(t, &fakeAct{})
	press(m, "l")
	require.True(t, m.nav.logs)
	press(m, "d")
	require.Equal(t, viewOverview, m.nav.view)
	assert.False(t, m.nav.logs, "the log stays the Services view's")
	press(m, "l")
	assert.Equal(t, viewServices, m.nav.view)
	assert.True(t, m.nav.logs)
}

// A rail longer than its pane takes no click on its bottom border, where
// the next line is not drawn.
func TestTheRailsBottomBorderChoosesNothing(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	listed(m, manyEntries(40), nil)
	rail := m.layout().rect(paneRail)
	pressAt(m, rail.x+3, rail.y+rail.h-1)
	assert.Empty(t, m.selected)
}

// An installation chosen and then gone from the inventory leaves its scope
// for every installation's, which the rail marks, and a tab only it had for
// Overview.
func TestAnInstallationGoneLeavesItsScope(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	listed(m, entries("alpha", "beta", "gamma"), nil)
	m.railChoose(railItem{product: "alpha"})
	press(m, "6")
	require.Equal(t, viewFleet, m.nav.view)
	listed(m, entries("beta", "gamma"), nil)
	assert.Empty(t, m.selected)
	assert.Equal(t, viewOverview, m.nav.view)
}

// The rail focused beside the setup says the rail's keys: enter lets it go
// to the setup, and starts nothing.
func TestTheRailBesideTheSetupSaysItsOwnKeys(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil, "alpha")
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 44})
	press(m, "shift+tab")
	require.Equal(t, paneRail, m.focused())
	press(m, "down")
	press(m, "down")
	require.NotNil(t, m.settingUp)
	require.Equal(t, paneRail, m.focused())
	assert.NotContains(t, m.statusBar(), "enter start")
	assert.Contains(t, m.statusBar(), "enter open")
}

// Back to a service's log after another log was read reads that service's
// again, so it is not left reading.
func TestBackToALogReadsItAgain(t *testing.T) {
	m := servicesConsole(t, &fakeAct{})
	press(m, "l")
	require.True(t, m.nav.logs)
	web := m.nav.service
	require.NotEmpty(t, web)
	answer(m, panelLogs, logTail{service: web, text: "web | ready"}, nil)
	press(m, "d")
	answer(m, panelDoctor, ops.DoctorReport{}, nil)
	press(m, "l")
	require.Empty(t, m.nav.service, "every service's log")
	answer(m, panelLogs, logTail{text: "web | ready\napi | ready"}, nil)
	press(m, "esc")
	press(m, "esc")
	require.Equal(t, web, m.nav.service)
	assert.True(t, m.observation(panelKey{"demo", panelLogs}).pending, "the log restored is read")
}
