package tty

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// Spec 0087 row 4, as a property of every board: a row that needs no look has no
// colour but its names' and the quiet one, so that a coloured one is one to look at.
func TestWhatIsFineIsQuiet(t *testing.T) {
	for name, board := range goldenBoards(t) {
		t.Run(name, func(t *testing.T) {
			m := board(t)
			if s := m.scene(); s != sceneNone && s != sceneValue || m.nav.view == viewRun {
				return
			}
			m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
			m.Update(tea.WindowSizeMsg{Width: 170, Height: 40})
			p := m.palette
			cols, _, _ := m.viewColumns()
			rows := m.listRows(m.listID())
			for i, l := range m.tableRows(cols, rows, 90) {
				if rows[i].level < levelOK || m.busy(rows[i]) {
					continue
				}
				if b, ok := m.block(rows, 90); ok && rows[i].key == b.key {
					// Open, it is on a ground of its own; its text is one role.
					l = b.lines[0] + strings.Join(b.lines[len(b.lines)-1:], "")
				}
				for role, open := range map[string]string{"ok": p.OK("x"), "warn": p.Warn("x"), "fail": p.Fail("x"), "accent": p.Accent("x")} {
					open, _, _ = strings.Cut(open, "x")
					assert.NotContains(t, l, open, "%s: %q is drawn in the %s colour", name, stripped(l), role)
				}
			}
		})
	}
	m := newTestConsole(t, 170, 30, nil)
	m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
	p := m.palette
	line := m.rowText(row{level: levelOK, cells: []string{p.Text("Backup"), p.Text("today"), p.Accent("2.0.0")}}, func(c []string) string { return strings.Join(c, " ") })
	assert.Contains(t, line, p.Text("Backup")+" "+p.Secondary("today")+" "+p.Accent("2.0.0"), "its value is quiet, what is coloured stays")
	line = m.rowText(row{level: levelWarn, cells: []string{p.Text("Backup"), p.Text("old")}}, func(c []string) string { return strings.Join(c, " ") })
	assert.Contains(t, line, p.Text("old"), "one to look at is not quiet")
}

// Spec 0087 row 6, as a property: on one terminal a place's buttons start on the same
// row whatever row the list is on.
func TestTheButtonsStandStill(t *testing.T) {
	for name, board := range goldenBoards(t) {
		for _, size := range append(goldenSizes, [2]int{110, 16}, [2]int{150, 20}) {
			t.Run(fmt.Sprintf("%s-%dx%d", name, size[0], size[1]), func(t *testing.T) {
				m := board(t)
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				if m.scene() != sceneNone || m.nav.view == viewSetup || m.layout().detail.w == 0 {
					return
				}
				at := map[int][]string{}
				for range m.listRows(m.listID()) {
					if d := m.drawDetail(m.layout().detail); len(d.spans) > 0 {
						at[d.spans[0][0]] = append(at[d.spans[0][0]], m.overviewRow())
					}
					m.key("down")
				}
				assert.LessOrEqual(t, len(at), 1, "%v", at)
			})
		}
	}
}

// Where a detail is too short for a row of its state, what it says is still read: the
// state is the first line under the buttons, and scrolls with the rest.
func TestAShortDetailStillSaysItsState(t *testing.T) {
	m := newTestConsole(t, 110, 16, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, nil, errors.New("the runtime did not answer "+strings.Repeat("and did not answer ", 8)+"at all"))
	for m.overviewRow() != rowStatus {
		m.key("down")
	}
	require.Less(t, m.layout().detail.h, stateH)
	screen := shown(m)
	assert.Contains(t, screen, "could not read: the runtime did not answer")
	assert.Contains(t, screen, "Run doctor")
	for range 5 {
		m.key("J")
	}
	assert.Contains(t, shown(m), "at all", "its end")
}

// A state that does not fit its line is cut there and whole in the text under the
// buttons; one that does is not said twice.
func TestAStateTooLongIsWholeUnderTheButtons(t *testing.T) {
	m := newTestConsole(t, 150, 30, nil)
	listed(m, entries("demo"), nil)
	long := "the runtime did not answer " + strings.Repeat("and did not answer ", 8) + "at all"
	answer(m, panelStatus, nil, fmt.Errorf("%s", long))
	for m.overviewRow() != rowStatus {
		m.key("down")
	}
	_, _, state, _ := m.detailParts(40)
	assert.Contains(t, state, "could not read: the runtime")
	assert.LessOrEqual(t, len([]rune(stripped(state))), 40)
	assert.Contains(t, previewText(m), "at all", "its end is there")

	answer(m, panelStatus, ops.Status{Product: "demo", CurrentRelease: release("1.2.0"), StagedRelease: &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")}}, nil)
	m.goRow(overviewList, rowRelease)
	assert.Equal(t, 1, strings.Count(previewText(m), "is ready to install"))
}

// Spec 0087 row 5: the groups have names, which the arrows pass over and no row needs.
func TestTheOverviewsGroupsHaveNames(t *testing.T) {
	st := ops.Status{Product: "demo", CurrentRelease: release("1.2.0"), Problems: []string{"the port is taken"},
		Services: []ports.ServiceState{svcUp}, Health: []ports.HealthResult{{Name: "answers", OK: true}}}
	m := overviewWith(t, &fakeAct{}, st)
	names := func() (out []string) {
		for _, r := range m.listRows(overviewList) {
			if r.head != "" {
				out = append(out, r.head)
			}
		}
		return out
	}
	assert.Equal(t, []string{"Needs you", "Services", "Checks", "Upkeep"}, names())
	m.key("g")
	assert.Equal(t, prefixProblem, overviewKind(m.overviewRow()), "the first row is under the first name")
	seen := 0
	for at := ""; at != m.overviewRow(); seen++ {
		at = m.overviewRow()
		require.NotEmpty(t, at)
		m.key("down")
	}
	assert.Equal(t, len(st.Services)+len(st.Health)+8, seen, "every row is stopped on, and no name")
	m.key("k")
	assert.Equal(t, rowSync, m.overviewRow())

	st.Problems, st.Services, st.Health = nil, nil, nil
	answer(m, panelStatus, st, nil)
	assert.Equal(t, []string{"Upkeep"}, names(), "no name over nothing")

	m.jumpTo(viewMorzer)
	m.key("g")
	r, ok := m.currentRow(m.listID())
	require.True(t, ok, "Settings opens with a name")
	assert.Equal(t, managerKey, r.key)
	assert.Regexp(t, `(?s)\n +morzer *\n.*\n +This console *\n`, columnText(m, paneTable))
}

// A blank row stands over a group's name where there are rows to spare, and the name
// alone where there are not.
func TestAGroupsNameTakesTheBlankRowsPlaceWhereRowsAreFew(t *testing.T) {
	for size, want := range map[[2]int]bool{{170, 27}: true, {110, 24}: true, {109, 40}: false, {80, 24}: false, {120, 23}: false} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := overviewWith(t, &fakeAct{}, demoStatus())
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			blank := false
			for _, r := range m.overviewRows() {
				blank = blank || r.blank && r.head == ""
			}
			assert.Equal(t, want, blank, "%v", size)
		})
	}
}

// The setup's buttons stand under the field they act on.
func TestTheSetupsButtonsAreUnderItsField(t *testing.T) {
	m := goldenBoards(t)["setup-typed"](t)
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 27})
	require.True(t, m.typing())
	assert.Empty(t, m.drawDetail(m.layout().detail).spans, "and none are beside it")
	b, top, ok := m.blockAt(m.layout().list)
	require.True(t, ok)
	require.NotEmpty(t, b.spans)
	assert.Equal(t, top, m.View().Cursor.Y)
	assert.Greater(t, top+b.spans[0][0], m.View().Cursor.Y)
}

// The button that settles what a row needs a look for is coloured while it is not lit,
// and none where the row is fine or its buttons run nothing.
func TestTheButtonThatSettlesItIsColoured(t *testing.T) {
	update := ConsoleAction{Label: "update to 1.3.0", Args: []string{"update", "--to=1.3.0"}}
	st := ops.Status{Product: "demo", CurrentRelease: release("1.2.0"), Problems: []string{"the port is taken"},
		StagedRelease: &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")}, Services: []ports.ServiceState{svcUp}}
	m := overviewWith(t, &fakeAct{actions: []ConsoleAction{backup, update}}, st)
	m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
	coloured := func() (out []string) {
		open, _, _ := strings.Cut(m.palette.PressNeeded("x"), "x")
		for _, l := range m.drawDetail(m.layout().detail).lines {
			for _, part := range strings.Split(l, open)[1:] {
				out = append(out, strings.Join(strings.Fields(strings.Split(stripped(part), "  ")[0]), " "))
			}
		}
		return out
	}
	m.goRow(overviewList, rowRelease)
	assert.Equal(t, []string{"Update to 1.3.0"}, coloured())
	m.key("enter")
	assert.Empty(t, coloured(), "lit, it is on the accent")
	m.key("right")
	assert.Equal(t, []string{"Update to 1.3.0"}, coloured())
	m.key("esc")
	m.goRow(overviewList, prefixService+serviceKey(svcUp))
	assert.Empty(t, coloured(), "a service that is well")
	m.goRow(overviewList, prefixProblem+"0")
	require.NotEmpty(t, m.buttons())
	assert.Empty(t, coloured(), "its buttons settle nothing")
}

// Spec 0087 row 8: what is typed has the terminal's own cursor, blinking, where the
// next letter goes, and nothing else has one.
func TestWhatIsTypedHasTheTerminalsCursor(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	m.act = (&fakeAct{actions: []ConsoleAction{backup}}).act(t)
	listed(m, entries("demo"), nil)
	assert.Empty(t, typing(m), "nothing is typed on a place")

	for name, open := range map[string]string{"a filter": "/", "the : bar": ":", "the keys": "?", "the commands": "ctrl+p"} {
		t.Run(name, func(t *testing.T) {
			drain(m, m.key(open))
			require.NotEmpty(t, typing(m), name)
			presses(m, "b", "a")
			assert.Contains(t, typing(m), " ba▏", name)
			c := m.View().Cursor
			assert.True(t, c.Blink, name)
			assert.Equal(t, tea.CursorBar, c.Shape, name)
			m.key("esc")
			assert.Empty(t, typing(m), "%s closed", name)
		})
	}
	m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
	m.key("/")
	assert.Equal(t, m.palette.AccentColor(), m.View().Cursor.Color)
	assert.NotContains(t, m.View().Content, caret, "the mark is not sent")
}

// Settings stands at the bottom of the places however many installations scroll over
// it, is clicked there, and is reached by either name.
func TestSettingsIsAlwaysAtTheBottomOfThePlaces(t *testing.T) {
	var many []string
	for i := range 40 {
		many = append(many, fmt.Sprintf("site-%02d", i))
	}
	for _, size := range [][2]int{{170, 40}, {120, 24}, {110, 16}, {80, 24}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := newTestConsole(t, size[0], size[1], nil)
			m.version = "0.30.0"
			listed(m, entries(many...), nil)
			m.key("left")
			y := size[1] - 2
			assert.Contains(t, columnText(m, paneRail), "Settings", "%v", size)
			assert.Contains(t, strings.Split(shown(m), "\n")[y], "Settings", "%v", size)
			assertFits(t, m)
			pressAt(m, 4, y)
			assert.Equal(t, viewMorzer, m.nav.view, "%v: clicked", size)
		})
	}
	for _, name := range []string{"settings", "morzer"} {
		t.Run(name, func(t *testing.T) {
			m := newTestConsole(t, 170, 40, nil)
			listed(m, entries("demo"), nil)
			hit(m, append([]string{":"}, append(strings.Split(name, ""), "enter")...)...)
			assert.Equal(t, viewMorzer, m.nav.view, name)
		})
	}
	m := newTestConsole(t, 170, 40, nil)
	m.act = (&fakeAct{actions: []ConsoleAction{backup}}).act(t)
	listed(m, entries("demo"), nil)
	drain(m, m.key("ctrl+p"))
	hit(m, strings.Split("settings", "")...)
	drain(m, m.key("enter"))
	assert.Equal(t, viewMorzer, m.nav.view, "from the commands")
}

// A version too long for the brand's line gives up its end and keeps its mark.
func TestALongVersionKeepsItsMark(t *testing.T) {
	m := newTestConsole(t, 170, 40, nil)
	m.version, m.manager.newer = "0.30.0-rc.10+build.7", "0.31.0"
	listed(m, entries("demo"), nil)
	assert.Regexp(t, `morzer  ↑ 0\.30\.0-rc…`, columnText(m, paneRail))
}

// A group's name comes back on the screen with its first row.
func TestAGroupsNameScrollsWithItsFirstRow(t *testing.T) {
	st := ops.Status{Product: "demo", CurrentRelease: release("1.2.0"), Problems: []string{"the port is taken"}}
	for i := range 12 {
		st.Services = append(st.Services, ports.ServiceState{Name: fmt.Sprintf("svc-%02d", i), Container: fmt.Sprint(i), State: "running"})
	}
	m := overviewWith(t, &fakeAct{}, st)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m.key("G")
	require.NotContains(t, columnText(m, paneTable), "Needs you")
	m.key("g")
	assert.Contains(t, columnText(m, paneTable), "Needs you")
	m.key("G")
	for m.overviewRow() != prefixService+serviceKey(st.Services[0]) {
		m.key("up")
	}
	assert.Regexp(t, `(?m)^ +Services *$`, columnText(m, paneTable))
}

// Typed from the places where they are over the screen, a filter and a name are drawn:
// the places close.
func TestWhatIsTypedIsDrawnOnANarrowTerminal(t *testing.T) {
	for _, k := range []string{":", "/"} {
		t.Run(map[string]string{":": "the : bar", "/": "a filter"}[k], func(t *testing.T) {
			m := newTestConsole(t, 80, 24, nil)
			listed(m, entries("demo", "wiki"), nil)
			m.key("left")
			require.Equal(t, paneRail, m.focused())
			presses(m, k, "w", "i")
			assert.Contains(t, typing(m), k+" wi▏", k)
		})
	}
}

// A step that is done has a quiet mark in its run's list; the run's own end keeps its
// colour, being news.
func TestAStepThatIsDoneIsQuiet(t *testing.T) {
	m := goldenBoards(t)["run-done"](t)
	m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 27})
	ok, _, _ := strings.Cut(m.palette.OK("x"), "x")
	list := strings.Join(m.listColumn(m.layout().list), "\n")
	assert.Contains(t, stripped(list), "✓")
	assert.NotContains(t, list, ok)
	assert.Contains(t, m.View().Content, ok, "the run succeeded")
}

// What a command does is read from its first line, with no blank row in it.
func TestWhatACommandDoesIsNotSplit(t *testing.T) {
	long := backup
	long.Does = strings.TrimSpace(strings.Repeat("takes a backup of it ", 8))
	m := overviewWith(t, &fakeAct{actions: []ConsoleAction{long}}, demoStatus())
	drain(m, m.key("ctrl+p"))
	hit(m, strings.Split("backup", "")...)
	lines := strings.Split(columnText(m, panePreview), "\n")
	var said []int
	for i, l := range lines {
		if strings.Contains(l, "backup of") {
			said = append(said, i)
		}
	}
	require.Greater(t, len(said), 1, "it wraps: %q", lines)
	assert.Equal(t, len(said)-1, said[len(said)-1]-said[0], "%q", lines)
}

// A problem is its row's state, over the buttons, in the warning's colour.
func TestAProblemIsItsRowsState(t *testing.T) {
	m := overviewWith(t, &fakeAct{}, ops.Status{Product: "demo", CurrentRelease: release("1.2.0"), Problems: []string{"the port is taken"}})
	m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
	m.goRow(overviewList, prefixProblem+"0")
	_, _, state, text := m.detailParts(60)
	assert.Equal(t, m.palette.Warn("the port is taken"), state)
	assert.Empty(t, text)
}

// However much is typed, its end and the cursor after it are on the screen.
func TestTheCursorStaysOnTheScreen(t *testing.T) {
	for name, open := range map[string]string{"a filter": "/", "the : bar": ":", "the keys": "?", "the commands": "ctrl+p"} {
		for _, size := range append(goldenSizes, [2]int{consoleMinW, consoleMinH}) {
			t.Run(fmt.Sprintf("%s-%dx%d", name, size[0], size[1]), func(t *testing.T) {
				m := newTestConsole(t, size[0], size[1], nil)
				listed(m, entries(strings.Repeat("w", 40)), nil)
				m.goScope(strings.Repeat("w", 40))
				m.key(open)
				for range 2 * size[0] {
					m.key("a")
				}
				m.key("z")
				v := m.View()
				require.NotNil(t, v.Cursor)
				require.Less(t, v.Cursor.X, size[0])
				line := []rune(stripped(strings.Split(v.Content, "\n")[v.Cursor.Y]))
				require.Greater(t, len(line), v.Cursor.X-1)
				assert.Equal(t, "z", string(line[v.Cursor.X-1]), "the last letter typed is before it")
			})
		}
	}
}

// With more installations than the places have rows, Settings keeps the last of them on
// the screen, which it stands under.
func TestSettingsKeepsThePlacesNearItOnTheScreen(t *testing.T) {
	var names []string
	for i := range 40 {
		names = append(names, fmt.Sprintf("app%02d", i))
	}
	m := newTestConsole(t, 170, 24, nil)
	listed(m, entries(names...), nil)
	m.jumpTo(viewMorzer)
	assert.Contains(t, columnText(m, paneRail), "app39")
	m.nav.focus = paneRail
	m.key("up")
	assert.Contains(t, columnText(m, paneRail), "app39", "and going up moves nothing")
}

// The names of groups at either end of a list stop nothing: the cursor goes to the
// first row and to the last.
func TestTheCursorEndsOnARow(t *testing.T) {
	m := newTestConsole(t, 170, 40, nil)
	listed(m, entries("demo"), nil)
	for _, k := range []string{"g", "up", "pgup", "G", "down", "pgdown"} {
		m.key(k)
		_, ok := m.currentRow(m.listID())
		assert.True(t, ok, k)
	}
	m.jumpTo(viewMorzer)
	for _, k := range []string{"G", "g"} {
		m.key(k)
		rows := m.listRows(m.listID())
		r, ok := m.currentRow(m.listID())
		require.True(t, ok, k)
		if k == "G" {
			assert.Equal(t, rows[len(rows)-1].key, r.key)
		} else {
			assert.Equal(t, managerKey, r.key)
		}
	}
}

// A detail with something to say under its buttons has a line of it on the screen on
// every terminal the console takes, and scrolls to the rest.
func TestADetailAlwaysHasALineToRead(t *testing.T) {
	st := demoStatus()
	st.StagedRelease = &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")}
	st.Problems = []string{strings.Repeat("the port is taken ", 20)}
	for _, w := range []int{110, 120, 149, 150, 170} {
		for h := consoleMinH; h <= 30; h++ {
			t.Run(fmt.Sprintf("%dx%d", w, h), func(t *testing.T) {
				m := overviewWith(t, &fakeAct{actions: []ConsoleAction{backup}}, st)
				m.Update(tea.WindowSizeMsg{Width: w, Height: h})
				m.key("g")
				for range m.listRows(overviewList) {
					r := m.layout().detail
					said := strings.TrimSpace(stripped(strings.Join(m.detailText(max(1, r.w-4)), "")))
					if d := m.drawDetail(r); said != "" {
						assert.Positive(t, d.rows, "%s: %d buttons over %q", m.overviewRow(), len(d.buttons), said)
					}
					m.key("down")
				}
			})
		}
	}
}
