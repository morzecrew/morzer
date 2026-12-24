package tty

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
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
	"github.com/morzecrew/morzer/internal/events"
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
	assert.Contains(t, all, "Newest found")

	pressPlace(t, m, "alpha")
	require.Equal(t, "alpha", m.selected)
	press(m, "3")
	one := shown(m)
	assert.Contains(t, one, "1.0.0")
	assert.NotContains(t, one, "2.0.0", "the other installation's releases are not this scope's")
	assert.Len(t, m.scopeTabs(), 6)

	press(m, "6")
	assert.Equal(t, viewFleet, m.nav.view)
	presses(m, "esc", "esc")
	assert.Empty(t, m.selected, "from the places, esc chooses every installation")
	assert.Equal(t, viewOverview, m.nav.view)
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

// Below 110 columns the places are drawn over the list while the arrows are in
// them, the rest as bars (spec 0086 row 1).
func TestANarrowTerminalShowsThePlacesOverTheList(t *testing.T) {
	m := newTestConsole(t, 100, 30, nil)
	m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
	listed(m, entries("alpha", "beta"), nil)
	assert.Contains(t, shown(m), "Services")
	press(m, "left")
	require.Equal(t, paneRail, m.focused())
	for i, l := range strings.Split(shown(m), "\n") {
		assert.NotRegexp(t, `[\pL\pN]`, ansi.Cut(l, placesW, m.width), "row %d beside the places holds no word", i)
	}
	assert.Contains(t, shown(m), "All installations")
	assert.Contains(t, shown(m), "↑↓ place", "the keys stay readable")
	assertFits(t, m)
	pressAt(m, 60, 10)
	assert.Equal(t, paneTable, m.focused(), "a click beside them closes them")
}

// pressPlace clicks the place whose line names what.
func pressPlace(t *testing.T, m *consoleModel, what string) {
	t.Helper()
	for i, l := range placeText(m) {
		if strings.Contains(stripped(l), what) {
			pressAt(m, 5, i)
			return
		}
	}
	require.Failf(t, "no such place", "%q is not in:\n%s", what, columnText(m, paneRail))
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

	assert.Equal(t, []string{"Update to 1.3.0  u", "Roll back to 1.1.0  z", "Check for updates  c", "Back up now  b"}, buttonsOf(m), "the release's, the main one first")

	drain(m, m.key("z"))
	require.Len(t, f.reviewed, 1)
	assert.Equal(t, rollback.Args, f.reviewed[0].Args)
	press(m, "esc")

	spans := m.drawDetail(m.layout().detail).spans
	pressAt(m, spans[3][1]+1, spans[3][0])
	require.Len(t, f.reviewed, 2)
	assert.Equal(t, backup.Args, f.reviewed[1].Args, "a click on Back up now reviews the backup")
	press(m, "esc")

	// Another row has its own buttons; the release's keys stay.
	press(m, "esc")
	press(m, "j")
	require.Equal(t, prefixService+"web", m.overviewRow())
	assert.Equal(t, []string{"Restart  R", "Read log  l"}, buttonsOf(m))
	drain(m, m.key("u"))
	require.Len(t, f.reviewed, 3)
	assert.Equal(t, update.Args, f.reviewed[2].Args, "u updates from any row")
}

// A button with nothing to act on is not drawn, and an observing console
// draws no write button at all.
func TestAButtonWithNoSubjectIsNotDrawn(t *testing.T) {
	m := overviewWith(t, &fakeAct{actions: []ConsoleAction{backup}}, ops.Status{Product: "demo", InstallationID: "inst_demo",
		CurrentRelease: release("1.2.0"), Services: []ports.ServiceState{{Name: "web", State: "running", Health: ports.HealthNone}, {Name: "db", State: "running", Health: ports.HealthNone}}})
	bar := strings.Join(buttonsOf(m), "\n")
	assert.Contains(t, bar, "Back up now")
	assert.NotContains(t, bar, "Update to", "nothing staged")
	assert.NotContains(t, bar, "Roll back", "nothing to roll back to")
	assert.NotContains(t, bar, "Restart", "no one service to name")

	observing := overviewWith(t, &fakeAct{}, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")})
	observing.act = ConsoleAct{}
	assert.Equal(t, []string{"Commands  ctrl+p"}, buttonsOf(observing), "nothing it could review")
}

// Row 8: a is no key; ctrl+p's rows are grouped, each with its key.
func TestThePaletteIsGroupedAndTheAKeyIsGone(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup}}
	m := overviewWith(t, f, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")})
	assert.Nil(t, m.key("a"))
	assert.Nil(t, m.acting)

	press(m, "ctrl+p")
	r := m.layout().list
	drawn, rowAt := m.paletteDrawn(r)
	var groups []string
	for i, line := range drawn {
		if rowAt[i] < 0 {
			if g := strings.TrimSpace(stripped(line)); g == "demo" || g == "morzer" || g == "Go to" {
				groups = append(groups, g)
			}
		}
	}
	assert.Equal(t, []string{"demo", "morzer"}, groups, "the places are found by typing")
	rows := m.paletteShown()
	require.NotEmpty(t, rows)
	assert.Equal(t, "Back up now", rows[0].name, "the scope's commands first")
	assert.Equal(t, "b", rows[0].key, "with the key of the button that reviews it")
}

// Row 21: a click on a palette row runs it; a click outside closes it; the
// wheel moves along its rows.
func TestAClickOnAPaletteRowRunsItAndOutsideClosesIt(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup}, review: ConsoleReview{Plan: "would run", Passed: true}}
	m := overviewWith(t, f, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")})

	press(m, "ctrl+p")
	r := m.layout().list
	_, rowAt := m.paletteDrawn(r)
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

// Row 15: a column a scene keeps out of reach is drawn as bars, its words and its
// colours gone, on its own ground; the rest stays as it is, and the keys that work
// too. With colour off it is blank.
func TestAColumnOutOfReachIsBars(t *testing.T) {
	bars := regexp.MustCompile(`^[ ▄▀-▟]*$`)
	column := func(m *consoleModel, r rect) (words bool, text string) {
		var out []string
		for _, l := range strings.Split(m.View().Content, "\n")[r.y : r.y+r.h] {
			out = append(out, stripped(ansi.Cut(l, r.x, r.x+r.w)))
		}
		text = strings.Join(out, "\n")
		for _, l := range out {
			words = words || !bars.MatchString(l)
		}
		return words, text
	}
	for name, tc := range map[string]struct {
		open                 func(m *consoleModel)
		places, list, detail bool // which have words
	}{
		"a place":      {func(*consoleModel) {}, true, true, true},
		"the commands": {func(m *consoleModel) { drain(m, m.key("ctrl+p")) }, false, true, true},
		"the keys":     {func(m *consoleModel) { m.key("?") }, false, true, true},
		"a review":     {func(m *consoleModel) { drain(m, m.key("b")) }, false, true, true},
		"a restore's field": {func(m *consoleModel) {
			m.acting = &acting{product: "demo", stage: actTyping, stop: func() {}, actions: []ConsoleAction{restoreAct}, review: ConsoleReview{Action: restoreAct}}
		}, false, false, true},
		"quitting while it runs": {func(m *consoleModel) {
			m.run = &running{product: "demo", action: backup, steps: New(m.theme, nil), started: consoleClock}
			m.key("q")
		}, false, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeAct{actions: []ConsoleAction{backup}, review: ConsoleReview{Passed: true, Plan: "would run", Steps: backupPlan}}
			m := overviewWith(t, f, demoStatus())
			m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
			tc.open(m)
			lay := m.layout()
			for _, c := range []struct {
				name  string
				r     rect
				words bool
			}{{"places", lay.places, tc.places}, {"list", lay.list, tc.list}, {"detail", lay.detail, tc.detail}} {
				words, text := column(m, c.r)
				assert.Equal(t, c.words, words, "%s:\n%s", c.name, text)
				if !c.words {
					assert.Contains(t, text, "▄▄", "%s: there is something there", c.name)
				}
			}
			last := strings.Split(m.View().Content, "\n")
			assert.Regexp(t, `[a-z]`, stripped(last[len(last)-1]), "the keys that work are said")
			if !tc.places {
				assert.Contains(t, m.View().Content, "\x1b[38;2;43;45;72m", "in the dark shade, #2B2D48")
			}

			m.palette = theme.NewConsoleOn(true, true, colorprofile.NoTTY)
			_, text := column(m, lay.places)
			assert.Equal(t, tc.places, strings.Trim(text, " │\n") != "", "blank with colour off")
		})
	}
}

// The brand and the host stand atop the places.
func TestThePlacesOpenWithTheBrandAndTheHost(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	m.host = []string{"s3604", "ubuntu 22.04", "v0.26.0"}
	m.version = "0.26.0"
	listed(m, entries("alpha", "beta"), nil)
	places := strings.Split(columnText(m, paneRail), "\n")
	assert.Equal(t, "  ▬ ▬ morzer        0.26.0", strings.TrimRight(places[1], " "))
	assert.Equal(t, "  s3604", strings.TrimRight(places[2], " "))
	assert.Equal(t, "  Settings", strings.TrimRight(places[len(places)-2], " "), "apart from the installations")
	assert.Empty(t, strings.TrimSpace(places[len(places)-1]), "level with the keys")
}

// Spec 0087 row 13: the keys in their groups, in two columns where both fit.
func TestTheKeysAreInTheirGroups(t *testing.T) {
	m := overviewWith(t, &fakeAct{actions: []ConsoleAction{backup}}, demoStatus())
	press(m, "?")
	var names []string
	groups, _ := m.helpGroups()
	for _, g := range groups {
		names = append(names, g.name)
	}
	assert.Equal(t, []string{"On this row", "In demo", "Moving", "Anywhere"}, names)
	for _, size := range [][3]int{{180, 44, 2}, {120, 40, 2}, {80, 24, 2}, {64, 24, 2}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			assert.Equal(t, size[2] == 2, regexp.MustCompile(`On this row .*(Moving|Anywhere)`).MatchString(shown(m)), "%s", shown(m))
			assertFits(t, m)
		})
	}
}

// #790: the setup opens beside the places, and ctrl+p, ? and the mouse work there.
func TestSetupOpensBesideTheRailWithThePaletteHelpAndMouse(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil, "alpha")
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 44})
	m.goScope("alpha")
	press(m, "6")
	press(m, "left")
	require.Equal(t, paneRail, m.focused())
	press(m, "down")
	require.Equal(t, viewSetup, m.nav.view, "after the installations is the setup")
	assert.Equal(t, paneRail, m.focused(), "walked to, the light stays on the place")
	assert.Contains(t, columnText(m, paneRail), "Set up another", "the places stay beside it")

	d := m.drawDetail(m.layout().detail)
	require.Equal(t, "Rebuild from a backup", strings.TrimSpace(d.buttons[2].label))
	pressAt(m, d.spans[2][1]+1, d.spans[2][0])
	assert.Equal(t, SetupBackup, m.settingUp.fields.answers().Kind, "a click chooses the kind")
	assert.Equal(t, "identity", m.question().key, "and goes on")
	x, y := rowAt(m, 0)
	pressAt(m, x, y)
	assert.Equal(t, "kind", m.question().key, "a click on a question goes to it")
	assert.Equal(t, paneTable, m.focused())

	press(m, "?")
	assert.True(t, m.nav.help)
	press(m, "esc")
	press(m, "ctrl+p")
	require.NotNil(t, m.acting)
	press(m, "esc")

	pressPlace(t, m, "Overview")
	assert.Equal(t, viewOverview, m.nav.view, "choosing another place leaves the setup")
	assert.Equal(t, "alpha", m.selected)
	assert.Equal(t, SetupBackup, m.settingUp.fields.answers().Kind, "its answers kept")
}

// The rail held at its end, or its chosen row clicked again, chooses nothing
// new, so an open log stays open.
func TestChoosingTheInstallationChosenKeepsWhatIsOpen(t *testing.T) {
	m := servicesConsole(t, &fakeAct{})
	press(m, "l")
	require.NotNil(t, m.nav.log)
	drain(m, m.choose("demo"))
	assert.Equal(t, "demo", m.selected)
	assert.NotNil(t, m.nav.log, "the log is still open")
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
	alpha := slices.IndexFunc(placeText(twin), func(l string) bool { return strings.Contains(stripped(l), "alpha") })
	twin.goScope("alpha")
	answer(twin, panelStatus, status("alpha"), nil)
	detail := twin.drawDetail(twin.layout().detail)
	at := slices.IndexFunc(detail.buttons, func(b button) bool { return strings.TrimSpace(b.key) == "b" })
	require.GreaterOrEqual(t, at, 0)
	drain(twin, twin.key("ctrl+p"))
	box := twin.layout().list
	_, rowAt := twin.paletteDrawn(box)
	restart := -1
	for y, row := range rowAt {
		if row >= 0 && twin.paletteShown()[row].name == "Restart web" {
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

	heard(statuses, "alpha", 5, alpha)
	time.Sleep(100 * time.Millisecond) // the status lands, and its buttons with it
	heard(reviews, "backup", detail.spans[at][1]+1, detail.spans[at][0])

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

// All installations is a place like any other: a click on it chooses them.
func TestAClickOnAllInstallationsChoosesThem(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	listed(m, entries("alpha", "beta"), nil)
	pressPlace(t, m, "alpha")
	require.Equal(t, "alpha", m.selected)
	pressPlace(t, m, "All installations")
	assert.Empty(t, m.selected)
}

// #790: ctrl+p opens the palette from a question being typed too, where ? is typed.
func TestCtrlPOpensThePaletteInAQuestion(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
	send(m, enter)
	require.True(t, m.typing())
	typed(m, "a?")
	assert.False(t, m.nav.help)
	m.Update(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	assert.NotNil(t, m.acting, "the palette is open")
	press(m, "esc")
	assert.True(t, m.typing(), "the question is where it was")
	assert.Equal(t, "a?", m.settingUp.fields.release)
}

// The setup chosen on a narrow terminal's places is reached with enter: they close,
// on its questions.
func TestNarrowPlacesHandTheSetupItsKeysOnceTheyClose(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil, "alpha")
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.goScope("alpha")
	press(m, "6")
	press(m, "left")
	require.Equal(t, paneRail, m.focused())
	press(m, "down")
	require.Equal(t, viewSetup, m.nav.view)
	press(m, "enter")
	assert.Equal(t, paneTable, m.focused())
	assert.Empty(t, m.settingUp.done, "nothing was answered")
	press(m, "enter")
	assert.Contains(t, shown(m), "Join a fleet")
}

// Keys typed while the rail alone is drawn, or below the least size, press
// no hidden button.
func TestAHiddenButtonRowPressesNothing(t *testing.T) {
	for _, hidden := range []struct {
		name string
		hide func(t *testing.T, m *consoleModel)
	}{
		{"under the places", func(t *testing.T, m *consoleModel) {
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
			assert.NotContains(t, m.hints(), "b back up")
		})
	}
}

// The buttons are one width, on as many rows as they need, none cut (spec 0086
// row 9).
func TestTheButtonsAreOneWidthAndNoneIsCut(t *testing.T) {
	update := ConsoleAction{Label: "update to 1.3.0", Args: []string{"update", "--to=1.3.0"}}
	f := &fakeAct{actions: []ConsoleAction{backup, update}}
	m := overviewWith(t, f, ops.Status{Product: "demo", InstallationID: "inst_demo",
		CurrentRelease: release("1.2.0"), PreviousRelease: release("1.1.0"),
		StagedRelease: &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")}})
	for _, size := range [][2]int{{180, 44}, {150, 27}, {120, 40}, {110, 30}, {80, 24}, {60, 24}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		if !m.placesFit() {
			// Under the list first, where they give up the blank rows
			// between them rather than a button.
			assert.Len(t, m.drawDetail(m.layout().detail).spans, 4, "%v, under the list", size)
			assertFits(t, m)
			press(m, "enter")
		}
		lay := m.layout()
		d := m.drawDetail(lay.detail)
		require.Len(t, d.spans, 4, "%v", size)
		for _, s := range d.spans {
			assert.Equal(t, d.spans[0][2]-d.spans[0][1], s[2]-s[1], "%v: one width", size)
			assert.LessOrEqual(t, s[2], lay.detail.x+lay.detail.w, "%v", size)
			assert.Zero(t, (s[0]-d.spans[0][0])%2, "%v: a blank row between", size)
		}
		assertFits(t, m)
		m.nav.focus = paneTable
	}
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
	m.goScope("alpha")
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

// On the setup the wheel scrolls no list but its own; below its least size
// the console takes no click and no wheel.
func TestTheMouseReachesOnlyWhatIsDrawn(t *testing.T) {
	var names []string
	for _, e := range manyEntries(40) {
		names = append(names, e.Product)
	}
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil, names...)
	m.goTo(place{view: viewSetup})
	require.Equal(t, viewSetup, m.nav.view)
	list := m.layout().list
	wheel(m, list.x+5, list.y+10, tea.MouseWheelDown)
	assert.Zero(t, m.nav.list(int(viewOverview)).offset)

	press(m, "ctrl+p")
	require.NotNil(t, m.acting)
	m.Update(tea.WindowSizeMsg{Width: 3, Height: 1})
	cursor := m.acting.cursor
	assert.NotPanics(t, func() { click(m, 0, 0); click(m, 1, 0); wheel(m, 0, 0, tea.MouseWheelDown) })
	assert.Equal(t, cursor, m.acting.cursor, "the wheel moves no palette row it does not draw")
}

// Doctor from the palette leaves the setup, its answers kept, to show its row; a
// log is over it, and esc is back in it.
func TestAPaletteReadOverTheSetup(t *testing.T) {
	over := func(t *testing.T, read string) *consoleModel {
		m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil, "alpha")
		m.Update(tea.WindowSizeMsg{Width: 180, Height: 44})
		m.goScope("alpha")
		m.goTo(place{product: "alpha", view: viewSetup})
		require.Equal(t, viewSetup, m.nav.view)
		press(m, "ctrl+p")
		typed(m, read)
		press(m, "enter")
		return m
	}
	t.Run("run doctor", func(t *testing.T) {
		m := over(t, "run doctor")
		assert.Equal(t, tabDoctor, m.tab())
		press(m, "esc")
		assert.Equal(t, viewSetup, m.nav.view, "and back")
	})
	t.Run("read the logs", func(t *testing.T) {
		m := over(t, "read logs")
		assert.Contains(t, shown(m), "Every service's log")
		press(m, "esc")
		assert.Equal(t, viewSetup, m.nav.view)
		assert.Contains(t, shown(m), "Join a fleet")
	})
}

// All chosen again is still the operator's choice: an inventory of one does
// not take it back.
func TestChoosingAllAgainIsKept(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	listed(m, entries("alpha", "beta"), nil)
	m.goScope("")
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
	assert.Regexp(t, `\[1-5\] Go to a place`, shown(m))
	press(m, "esc")
	m.goScope("alpha")
	press(m, "?")
	assert.Regexp(t, `\[1-6\] Go to a place`, shown(m))
}

// The costs the buttons, the palette and a review say come from the
// journal, so every tab reads the chosen installation's: choosing another
// on Services reads its journal there.
func TestEveryTabReadsTheChosenJournal(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	listed(m, entries("alpha", "beta"), nil)
	m.goScope("alpha")
	press(m, "2")
	require.Equal(t, viewServices, m.nav.view)
	// Every read out answered, so the four places are free.
	answer(m, panelStatus, ops.Status{Product: "alpha"}, nil)
	settle(m)
	drain(m, m.goScope("beta"))
	require.Equal(t, viewServices, m.nav.view)
	assert.True(t, m.observation(panelKey{"beta", panelHistory}).pending, "beta's journal is read on Services")
}

// Doctor asked for in a log closes it, and l opens it again.
func TestDoctorFromALogLeavesIt(t *testing.T) {
	m := servicesConsole(t, &fakeAct{})
	press(m, "l")
	require.NotNil(t, m.nav.log)
	press(m, "d")
	require.Equal(t, viewOverview, m.nav.view)
	assert.Nil(t, m.nav.log)
	press(m, "l")
	assert.NotNil(t, m.nav.log)
}

// More installations than the column has rows scroll, the place shown kept in
// sight, and a click lands on the one drawn.
func TestManyPlacesScrollWithTheOneShown(t *testing.T) {
	m := newTestConsole(t, 180, 30, nil)
	listed(m, manyEntries(40), nil)
	m.goScope("p30")
	assert.Contains(t, columnText(m, paneRail), "p30")
	assert.Contains(t, columnText(m, paneRail), "morzer", "the brand stays")
	pressPlace(t, m, "p35")
	assert.Equal(t, "p35", m.selected)
	assertFits(t, m)
}

// An installation chosen and then gone from the inventory leaves its scope
// for every installation's, which the rail marks, and a tab only it had for
// Overview.
func TestAnInstallationGoneLeavesItsScope(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	listed(m, entries("alpha", "beta", "gamma"), nil)
	m.goScope("alpha")
	press(m, "6")
	require.Equal(t, viewFleet, m.nav.view)
	listed(m, entries("beta", "gamma"), nil)
	assert.Empty(t, m.selected)
	assert.Equal(t, viewOverview, m.nav.view)
}

// The places focused beside the setup say the places' keys: enter goes to its
// questions, and starts nothing.
func TestThePlacesBesideTheSetupSayTheirOwnKeys(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil, "alpha")
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 44})
	m.goScope("alpha")
	press(m, "6")
	press(m, "left")
	press(m, "down")
	require.Equal(t, viewSetup, m.nav.view)
	require.Equal(t, paneRail, m.focused())
	assert.Contains(t, stripped(m.hints()), "enter open")
	press(m, "enter")
	assert.Contains(t, stripped(m.hints()), "enter answer it")
	press(m, "enter")
	assert.Contains(t, stripped(m.hints()), "enter press")
	send(m, enter)
	assert.Contains(t, stripped(m.hints()), "enter next   shift+tab the one before   esc the questions")
}

// Another service's log read since is not drawn as this one's: it is read again.
func TestALogOpenedAgainIsReadAgain(t *testing.T) {
	m := servicesConsole(t, &fakeAct{})
	press(m, "l")
	require.NotNil(t, m.nav.log)
	web := m.nav.log.service
	require.NotEmpty(t, web)
	answer(m, panelLogs, logTail{text: "web | ready"}, nil)
	press(m, "esc")
	m.readServiceLog("demo", "")
	answer(m, panelLogs, logTail{text: "web | ready\napi | ready"}, nil)
	press(m, "esc")
	press(m, "l")
	require.Equal(t, web, m.nav.log.service)
	assert.NotContains(t, shown(m), "api | ready")
	assert.True(t, m.observation(panelKey{"demo", panelLogs}).pending)
}

// Spec 0086 row 10: what a key does now is said in the last row alone.
func TestTheLastRowAloneSaysWhatTheKeysDo(t *testing.T) {
	m := newTestConsole(t, 170, 27, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.0.0")}, nil)
	last := func() (above, keys string) {
		lines := strings.Split(shown(m), "\n")
		return strings.Join(lines[:len(lines)-1], "\n"), lines[len(lines)-1]
	}
	_, keys := last()
	assert.NotContains(t, keys, "read again", "nothing failed")
	assert.NotContains(t, keys, "J/K", "the detail is whole")

	answer(m, panelStatus, nil, errors.New("cannot connect to the Docker daemon"))
	above, keys := last()
	assert.Contains(t, above, "can't read demo")
	assert.NotContains(t, above, "retry")
	assert.NotContains(t, above, "now ago")
	assert.Contains(t, keys, "r read again")

	m.key("d")
	var report ops.DoctorReport
	for i := range 60 {
		report.Results = append(report.Results, events.CheckResult{ID: fmt.Sprintf("check.%d", i), Status: events.CheckWarn, Message: "a line"})
	}
	answer(m, panelDoctor, report, nil)
	above, keys = last()
	assert.Regexp(t, `\d+ more lines`, above)
	assert.NotContains(t, above, "J scrolls")
	assert.Contains(t, keys, "J/K scroll the detail")

	press(m, "tab")
	press(m, "/")
	_, keys = last()
	assert.Contains(t, keys, "enter find   esc cancel")
	assert.NotContains(t, keys, "commands", "typed, not pressed")
	for _, k := range []string{"l", "i", "n", "e", "enter"} {
		press(m, k)
	}
	above, keys = last()
	assert.Contains(t, above, "match 1 of 60")
	assert.Contains(t, keys, "n N match")
}

// An empty list lights its first button, which Enter presses.
func TestEnterOnAnEmptyListPressesItsButton(t *testing.T) {
	m := newTestConsole(t, 170, 27, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.0.0")}, nil)
	m.key("6")
	require.Empty(t, m.listRows(m.listID()))
	assert.Contains(t, shown(m), "[› Read rows  enter]")
	assert.Contains(t, m.hints(), "enter press")
	m.key("enter")
	assert.True(t, m.peek(panelKey{"demo", panelFleet}).pending, "it read the rows")
	m.key("left")
	assert.Equal(t, paneRail, m.focused(), "and the places are one step back")

	// Too short to draw the button under the list: Enter opens it first.
	m = newTestConsole(t, 80, 18, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.0.0")}, nil)
	m.key("6")
	assert.NotContains(t, shown(m), "Read rows")
	m.key("enter")
	assert.True(t, m.peek(panelKey{"demo", panelFleet}).tried.IsZero(), "nothing off the screen is pressed")
	assert.Contains(t, shown(m), "[› Read rows  enter]")
}

// A row asked for by name is shown, though the list's filter leaves it out.
func TestARowAskedForByNameIsNotFiltered(t *testing.T) {
	for name, ask := range map[string]func(m *consoleModel){
		"d":    func(m *consoleModel) { m.key("d") },
		":doc": func(m *consoleModel) { _, miss := m.jump("doc"); assert.Empty(t, miss) },
		":cfg": func(m *consoleModel) { _, miss := m.jump("cfg"); assert.Empty(t, miss) },
	} {
		t.Run(name, func(t *testing.T) {
			m := overviewWith(t, &fakeAct{}, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")})
			for _, k := range []string{"/", "r", "e", "l", "e", "a", "s", "e", "enter"} {
				press(m, k)
			}
			require.Equal(t, rowRelease, m.overviewRow())
			if name == "d" {
				m.nav.filter[overviewList] = "o"
				ask(m)
				require.Equal(t, rowDoctor, m.overviewRow())
				assert.Equal(t, "o", m.nav.filter[overviewList], "a filter that keeps the row stays")
				m.nav.filter[overviewList] = "release"
			}
			ask(m)
			want := rowDoctor
			if name == ":cfg" {
				want = rowConfig
			}
			assert.Equal(t, want, m.overviewRow())
		})
	}
}

// Every button the light can reach is on the screen, whole and with its key,
// however little room the detail has and however long a name is.
func TestEveryButtonTheLightReachesIsDrawn(t *testing.T) {
	const long = "customer-notification-background-worker-of-the-second-region"
	update := ConsoleAction{Label: "update to 1.3.0", Args: []string{"update", "--to=1.3.0"}}
	for _, size := range [][2]int{{110, 16}, {110, 17}, {120, 18}, {150, 16}, {150, 27}, {170, 16}, {80, 24}, {60, 16}, {60, 24}} {
		for _, key := range []string{rowRelease, prefixService} {
			m := overviewWith(t, &fakeAct{actions: []ConsoleAction{backup, update}}, ops.Status{Product: "demo", InstallationID: "inst_demo",
				CurrentRelease: release("1.2.0"), PreviousRelease: release("1.1.0"),
				StagedRelease: &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")},
				Services:      []ports.ServiceState{{Name: long, State: "running", Image: "registry.example/worker:1"}}})
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			for overviewKind(m.overviewRow()) != key {
				at := m.overviewRow()
				m.key("j")
				require.NotEqual(t, at, m.overviewRow(), "no %s row", key)
			}
			if m.placesFit() {
				assert.Contains(t, columnText(m, paneTable), "1.3.0 is ready", "%v: a long name hides no other row's note", size)
			}
			m.key("enter")
			for i, b := range m.buttons() {
				m.nav.button = i
				on := litOff(m)
				require.Len(t, on, 1, "%v: %s is not drawn:\n%s", size, b.label, shown(m))
				assert.True(t, strings.HasSuffix(on[0].text, " enter"), "%v: %q lost its key", size, on[0].text)
				assert.Contains(t, on[0].text, clean(b.label)[:min(11, len(b.label))])
			}
			assertFits(t, m)
		}
	}
}

// An installation can need more buttons than the detail has rows: the ones drawn
// follow the light.
func TestTheButtonsFollowTheLightWhereTheyDoNotFit(t *testing.T) {
	down := svcDown
	down.Name = "customer-notification-background-worker-of-the-second-region"
	m := everyConsole(t, &fakeAct{actions: []ConsoleAction{backup}})
	answer(m, panelSummaries, perInstallation[ops.Summary]{values: map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "1.1.0")}}, nil)
	answer(m, panelAllStatus, perInstallation[ops.Status]{values: map[string]ops.Status{"alpha": {Product: "alpha",
		Services: []ports.ServiceState{down}, LastBackup: stored, BackupOverdue: true}}}, nil)
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 16})
	m.key("g")
	m.key("enter")
	bs := m.buttons()
	require.Greater(t, len(bs), len(m.drawDetail(m.layout().detail).spans), "the case this is about: %v", buttonsOf(m))
	for range bs {
		on := litOff(m)
		require.Len(t, on, 1, shown(m))
		label := clean(bs[m.buttonAt()].label)
		assert.Contains(t, on[0].text, label[:min(7, len(label))])
		m.key("right")
	}

	// The first scrolled off, a click lights the button it pressed.
	d := m.drawDetail(m.layout().detail)
	require.NotEqual(t, clean(bs[0].label), clean(strings.TrimSpace(d.buttons[0].label)))
	for i, s := range d.spans[:len(d.spans)-1] { // the last, Open, leaves the row
		m.nav.button = len(bs) - 1
		m.click(tea.Mouse{X: s[1] + 1, Y: s[0], Button: tea.MouseLeft})
		m.closeAct()
		m.closeLog()
		assert.Equal(t, strings.TrimSpace(d.buttons[i].label), bs[m.buttonAt()].label)
	}
}

// A flexible column gives up its width down to its least, so the columns after
// it start where they do on every other list, before the others give up any.
func TestAColumnKeepsItsLeast(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	cols := []column{{least: firstCol, flex: true}, {least: secondCol}, {flex: true}}
	rows := []row{{cells: []string{"app", "running", strings.Repeat("x", 90)}}}
	widths := m.columnWidths(cols, rows, 56)
	assert.Equal(t, firstCol, widths[0])
	assert.Equal(t, secondCol, widths[1])
}

// What the console says above a list leaves the list room for the chosen row.
func TestALongErrorLeavesTheListItsRows(t *testing.T) {
	for _, size := range [][2]int{{60, 16}, {80, 20}, {110, 16}, {170, 16}, {170, 27}} {
		m := overviewWith(t, &fakeAct{}, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")})
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		answer(m, panelStatus, nil, errors.New("cannot connect: "+strings.Repeat("the daemon at this socket did not answer in time ", 40)))
		assert.Contains(t, shown(m), "can't read demo", "%v", size)
		m.key("G")
		assert.Contains(t, litOff(m)[0].text, "Installation", "%v: the chosen row is drawn:\n%s", size, shown(m))
		m.key("g")
		assert.Contains(t, litOff(m)[0].text, "Release", "%v", size)
		assertFits(t, m)
	}
}
