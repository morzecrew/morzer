package tty

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// RFC 0083 T3: each pane's keys, wheel and clicks, wide and narrow.

func cursorKey(m *consoleModel, id int) string {
	r, _ := m.currentRow(id)
	return r.key
}

func click(m *consoleModel, x, y int) {
	m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
}

func wheel(m *consoleModel, x, y int, b tea.MouseButton) {
	m.Update(tea.MouseWheelMsg{X: x, Y: y, Button: b})
}

func TestEachListMovesByItsKeysAndNeverPastItsEnds(t *testing.T) {
	for _, size := range [][2]int{{140, 30}, {80, 24}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := newTestConsole(t, size[0], size[1], nil)
			listed(m, manyEntries(40), nil)
			id := int(viewOverview)
			page := m.paneRows(paneTable)

			m.key("j")
			assert.Equal(t, "p02", cursorKey(m, id))
			m.key("pgdown")
			assert.Equal(t, fmt.Sprintf("p%02d", 2+page), cursorKey(m, id))
			m.key("pgup")
			assert.Equal(t, "p02", cursorKey(m, id))
			m.key("G")
			assert.Equal(t, "p40", cursorKey(m, id), "the last row can be reached")
			assert.Contains(t, shown(m), "p40")
			m.key("j")
			assert.Equal(t, "p40", cursorKey(m, id), "nor passed")
			m.key("g")
			assert.Equal(t, "p01", cursorKey(m, id))
			m.key("k")
			assert.Equal(t, "p01", cursorKey(m, id))
			assert.Empty(t, m.selected, "the cursor chooses no installation")
			assertFits(t, m)
		})
	}
}

func TestTheWheelScrollsWhatIsUnderIt(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, manyEntries(40), nil)
	table := m.layout().list

	wheel(m, table.x+2, table.y+3, tea.MouseWheelDown)
	assert.Equal(t, 3, m.nav.list(int(viewOverview)).offset)
	assert.Equal(t, "p01", cursorKey(m, int(viewOverview)), "the wheel scrolls; it selects nothing")
	for range 40 {
		wheel(m, table.x+2, table.y+3, tea.MouseWheelDown)
	}
	assert.Equal(t, 40-m.paneRows(paneTable), m.nav.list(int(viewOverview)).offset, "never past the last row")
	assert.Contains(t, shown(m), "p40")
	for range 40 {
		wheel(m, table.x+2, table.y+3, tea.MouseWheelUp)
	}
	assert.Zero(t, m.nav.list(int(viewOverview)).offset)

	m.goScope("p01")
	answer(m, panelStatus, ops.Status{Product: "p01", InstallationID: "inst_p01", Problems: make([]string, 60)}, nil)
	prev := m.layout().list
	wheel(m, prev.x+2, prev.y+4, tea.MouseWheelDown)
	assert.Equal(t, 3, m.nav.list(overviewList).offset)
	assert.Equal(t, paneTable, m.focused())
	m.key("5")
	long := make([]domain.StepRecord, 60)
	for i := range long {
		long[i] = domain.StepRecord{ID: fmt.Sprintf("step-%02d", i), Status: domain.StepSucceeded}
	}
	answer(m, panelHistory, ops.History{Operations: []domain.OperationRecord{{ID: "op", Type: domain.OpTypeApply, Status: domain.StatusSucceeded, Steps: long}}}, nil)
	prev = m.layout().detail
	wheel(m, prev.x+2, prev.y+4, tea.MouseWheelDown)
	assert.Equal(t, 3, m.nav.preview, "over a detail, it scrolls the detail")
	assert.Equal(t, paneTable, m.focused(), "and the arrows stay on the list")
}

func TestAClickFocusesAndSelects(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("alpha", "beta", "gamma"), nil)
	assert.Empty(t, m.selected, "of several, every installation is the scope")

	// A click picks the row, and the scope stays every installation's.
	x, y := rowAt(m, 2)
	click(m, x, y)
	assert.Equal(t, "gamma", m.nav.list(int(viewOverview)).key)
	assert.Empty(t, m.selected)
	assert.Equal(t, paneTable, m.focused())

	// A place: gamma, the last installation's line.
	for i, l := range placeText(m) {
		if strings.Contains(stripped(l), "gamma") {
			click(m, 6, i)
		}
	}
	assert.Equal(t, "gamma", m.selected)
	assert.Equal(t, paneRail, m.focused())
	for i, l := range placeText(m) {
		if strings.Contains(stripped(l), "Releases") {
			click(m, 6, i)
		}
	}
	assert.Equal(t, viewReleases, m.nav.view, "a view of the open one")

	// A click in the detail, off its buttons, chooses nothing.
	prev := m.layout().detail
	click(m, prev.x+4, prev.y+prev.h-1)
	assert.Equal(t, paneRail, m.focused())
	assert.Equal(t, "gamma", m.selected)

	// On a blank line between groups, nothing either.
	m.key("1")
	answer(m, panelStatus, ops.Status{Product: "gamma", InstallationID: "inst_gamma", CurrentRelease: release("1.0.0")}, nil)
	require.Equal(t, rowRelease, m.overviewRow())
	require.True(t, m.listRows(overviewList)[1].blank)
	x, y = rowAt(m, 2)
	click(m, x, y)
	require.Equal(t, prefixService, m.overviewRow())
	x, y = rowAt(m, 1)
	click(m, x, y)
	assert.Equal(t, prefixService, m.overviewRow())

	// Another installation's line opens it on the view shown.
	m.key("2")
	pressPlace(t, m, "beta")
	assert.Equal(t, "beta", m.selected)
	assert.Equal(t, viewServices, m.nav.view)
}

// A list longer than its column says how many rows are below, and the last row
// is reached.
func TestALongListSaysHowManyMore(t *testing.T) {
	m := newTestConsole(t, 170, 27, nil)
	listed(m, manyEntries(40), nil)
	visible := m.paneRows(paneTable)
	assert.Contains(t, columnText(m, paneTable), fmt.Sprintf("     %d more", 40-visible))
	assert.NotContains(t, columnText(m, paneTable), fmt.Sprintf("p%02d", visible+1), "counted, not drawn")
	m.key("G")
	assert.Contains(t, tableLine(t, m, "p40"), "› ")
	assert.NotContains(t, columnText(m, paneTable), " more")
	assertFits(t, m)
}

// The Overview reads its sync itself, and compares its files only when asked: the
// runtime answers for it (spec 0087 row 19).
func TestTheOverviewComparesOnlyWhenAsked(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.0.0")}, nil)
	settle(m)
	m.readVisible(false)
	assert.False(t, m.peek(panelKey{"demo", panelSync}).tried.IsZero())
	for m.overviewRow() != rowConfig {
		m.key("j")
	}
	settle(m)
	m.readVisible(true)
	assert.True(t, m.peek(panelKey{"demo", panelDrift}).tried.IsZero(), "not for its row being chosen")
	assert.Contains(t, tableLine(t, m, "Config"), "open it to compare")
	settle(m)
	m.key("r")
	assert.True(t, m.peek(panelKey{"demo", panelDrift}).pending)
	assert.Contains(t, tableLine(t, m, "Config"), "comparing")
	answer(m, panelDrift, ops.ConfigDiffReport{ServicesCompared: true}, nil)
	assert.Contains(t, tableLine(t, m, "Config"), "no drift", "and its row keeps what it said")
}

// Each button is pressed where it is drawn, at every size (row 9).
func TestAClickPressesTheButtonUnderIt(t *testing.T) {
	for _, size := range [][2]int{{170, 27}, {120, 40}, {80, 24}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := newTestConsole(t, size[0], size[1], nil)
			listed(m, entries("demo", "wiki"), nil)
			d := m.drawDetail(m.layout().detail)
			require.NotEmpty(t, d.spans)
			for i, s := range d.spans {
				line := []rune(strings.Split(shown(m), "\n")[s[0]])
				drawn := string(line[s[1]:s[2]])
				assert.Contains(t, drawn, strings.TrimSpace(d.buttons[i].label), "drawn where it is pressed")
				assert.Regexp(t, `^\[.*\]$`, drawn, "all of it, and nothing beside it")
			}
			last := d.spans[len(d.spans)-1]
			click(m, last[1]+2, last[0])
			assert.Equal(t, "demo", m.selected, "Open")
		})
	}
}

// longDetail puts a list on demo's Activity whose row's detail is longer than any
// column.
func longDetail(m *consoleModel) {
	steps := make([]domain.StepRecord, 80)
	for i := range steps {
		steps[i] = domain.StepRecord{ID: fmt.Sprintf("step-%02d", i), Status: domain.StepSucceeded}
	}
	m.key("5")
	answer(m, panelHistory, ops.History{Operations: []domain.OperationRecord{
		{ID: "op_long", Type: domain.OpTypeApply, Status: domain.StatusSucceeded, StartedAt: at(time.Hour), Steps: steps}}}, nil)
}

func TestShiftJAndKScrollThePreviewWhileTheListKeepsFocus(t *testing.T) {
	for _, size := range [][2]int{{140, 30}, {80, 24}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := newTestConsole(t, size[0], size[1], nil)
			listed(m, entries("demo"), nil)
			longDetail(m)
			if size[0] < placesWide {
				// Under the list there are only its first line and its
				// buttons: the detail opened is what scrolls.
				m.key("enter")
			}
			focus := m.focused()
			m.key("J")
			assert.Equal(t, 1, m.nav.preview)
			assert.Equal(t, focus, m.focused(), "J scrolls the detail from where the arrows are")
			for range 200 {
				m.key("J")
			}
			last := len(m.detailText(m.textWidth())) - m.paneRows(panePreview)
			assert.Equal(t, last, m.nav.preview, "the preview stops at its last line")
			assert.Contains(t, shown(m), "op_long", "and the last line is on screen")
			m.key("K")
			assert.Equal(t, last-1, m.nav.preview)
			assertFits(t, m)
		})
	}
}

// RFC 0073's pin: on a wide terminal the list keeps the focus while the
// preview follows it.
func TestTheListKeepsFocusOnAWideTerminal(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("alpha", "beta"), nil)
	m.key("j")
	m.key("2")
	m.key("1")
	assert.Equal(t, paneTable, m.focused())
}

func TestAFilterNarrowsTheListItIsTypedInto(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("alpha", "beta", "gamma"), nil)
	m.key("/")
	for _, r := range "et" {
		m.key(string(r))
	}
	s := shown(m)
	assert.Contains(t, s, "/ et")
	assert.Contains(t, s, "1 of 3")
	assert.Contains(t, tableLine(t, m, "beta"), "beta")
	assert.NotContains(t, columnText(m, paneTable), "gamma", "the rail still lists it; the table does not")
	m.key("enter")
	assert.Contains(t, shown(m), "All installations   / et", "the filter stays once typed")

	m.key("3")
	assert.Equal(t, viewReleases, m.nav.view)
	assert.Empty(t, m.nav.filter[int(viewReleases)], "each list has its own")
	m.key("1")
	m.key("/")
	m.key("esc")
	assert.Contains(t, columnText(m, paneTable), "gamma", "esc clears it")
}

func TestSortCyclesAttentionNameAndAge(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("alpha", "zeta"), nil)
	machine(m, panelSummaries, map[string]ops.Summary{
		"alpha": {Product: "alpha", LastOperation: &domain.OperationRecord{Status: domain.StatusSucceeded, StartedAt: at(48 * 3600e9)}},
		"zeta":  {Product: "zeta", LastOperation: &domain.OperationRecord{Type: domain.OpTypeUpdate, Status: domain.StatusFailed, StartedAt: at(3600e9)}},
	}, nil)
	order := func() string {
		var keys []string
		for _, r := range m.listRows(int(viewOverview)) {
			keys = append(keys, r.key)
		}
		return strings.Join(keys, ",")
	}
	assert.Equal(t, "zeta,alpha", order(), "a failure first")
	m.key("s")
	assert.Equal(t, "alpha,zeta", order())
	assert.Contains(t, shown(m), "by name")
	m.key("s")
	assert.Equal(t, "zeta,alpha", order(), "the newest operation first")
	m.key("s")
	assert.Contains(t, shown(m), "by attention")
}

// Every list sorts, each on its own: a services list keeps the report's
// order until s puts a failed service first.
func TestSortWorksOnEveryListAndEachKeepsItsOwn(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "app", State: "running", Health: ports.HealthHealthy},
		{Name: "worker", State: "exited", ExitCode: 1},
	}}, nil)
	m.key("2")
	order := func() string {
		var keys []string
		for _, r := range m.listRows(int(viewServices)) {
			keys = append(keys, r.label)
		}
		return strings.Join(keys, ",")
	}
	assert.Equal(t, "app,worker", order(), "as the report lists them")
	assert.NotContains(t, shown(m), "by ")
	m.key("s")
	assert.Equal(t, "worker,app", order(), "a failure first")
	assert.Contains(t, shown(m), "by attention")
	assert.Equal(t, sortAge, m.sortOf(int(viewActivity)), "the journal keeps its own")
	m.key("1")
	before := columnText(m, paneTable)
	m.key("s")
	assert.Equal(t, before, columnText(m, paneTable), "the Overview keeps its groups")
}

func TestHelpFindsAKeyByWhatItDoes(t *testing.T) {
	m := newTestConsole(t, 140, 40, nil)
	listed(m, entries("demo"), nil)
	m.key("?")
	for _, r := range "doctor" {
		m.key(string(r))
	}
	s := shown(m)
	assert.Contains(t, s, "Run doctor")
	assert.NotContains(t, s, "Between columns")
	m.key("esc")
	assert.False(t, m.nav.help)
	m.key("?")
	assert.Contains(t, shown(m), "Between columns", "opened again, all of them")
	m.key("?")
	assert.False(t, m.nav.help)
}

// T11: under the ASCII theme no rune above U+007F, and the header reads
// morzer alone; with colour off no colour sequence, and the header reads the
// brand. Every tab of both scopes, and the help, whose shade is blank with
// colour off.
func TestTheLookHoldsWithoutUnicodeOrColour(t *testing.T) {
	for _, scope := range []struct{ name, product string }{{"all installations", ""}, {"demo", "demo"}} {
		t.Run(scope.name, func(t *testing.T) {
			m := newTestConsole(t, 140, 30, theme.New(false, false))
			m.host = []string{"prod-01", "ubuntu 24.04", "0.26.0"}
			listed(m, []ops.InstallationEntry{{Product: "demo"}, {Product: "wiki", Problem: "unreadable"}}, nil)
			machine(m, panelSummaries, map[string]ops.Summary{"demo": {Product: "demo", Staged: &domain.UpdateCandidate{}}}, nil)
			m.goScope(scope.product)
			for _, k := range []string{"", "?", "esc", "2", "3", "4", "5", "6", "1", "tab"} {
				if k != "" {
					m.key(k)
				}
				v := m.View().Content
				for _, r := range v {
					require.LessOrEqual(t, r, rune(0x7f), "%q in %q after %q", r, v, k)
				}
				if k != "?" {
					assert.Regexp(t, `(?s)^[ |]*\n  morzer +\|.*\n  prod-01 +\|`, v, "the brand and the host atop the places")
				}
			}
		})
	}

	plain := newTestConsole(t, 140, 30, theme.New(false, true))
	plain.host = []string{"prod-01"}
	listed(plain, entries("demo"), nil)
	v := plain.View().Content
	assert.NotContains(t, v, "\x1b[")
	assert.Regexp(t, `(?s)  ▬ ▬ morzer +│.*\n  prod-01 +│`, v)
}

// §5.3 Freshness: a status kept after a failed read is never drawn on the
// selected row as current.
func TestTheRowDrawsNoHealthFromAFailedStatusRead(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "web", State: "running", Health: ports.HealthHealthy},
	}}, nil)
	health := func() string { return stripped(strings.Join(m.listRows(int(viewOverview))[0].cells, " ")) }
	assert.Contains(t, health(), "1 of 1 up")

	answer(m, panelStatus, nil, errors.New("daemon gone"))
	assert.NotContains(t, health(), "1 of 1 up", "what is kept is drawn as current")
	assert.Contains(t, tableLine(t, m, "web"), "●  web", "the Overview keeps it")
	assert.Contains(t, shown(m), "· not current", "as of when it was read")
}

// T3, for every pane at a wide and a narrow size: the movement keys reach
// both ends of the list and a page at a time, the wheel scrolls the pane
// under it without moving the selection, and a click lands on the row drawn
// under it.
func TestEveryListMovesScrollsAndTakesClicks(t *testing.T) {
	journal := make([]domain.OperationRecord, 40)
	backups := make([]ports.BackupRef, 40)
	services := make([]ports.ServiceState, 40)
	for i := range 40 {
		journal[i] = domain.OperationRecord{ID: fmt.Sprintf("op_%02d", i), Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, StartedAt: at(time.Duration(i) * time.Minute)}
		backups[i] = ports.BackupRef{ID: fmt.Sprintf("bkp_%02d", i), At: at(time.Duration(i) * time.Hour)}
		services[i] = ports.ServiceState{Name: fmt.Sprintf("svc%02d", i), State: "running", Health: ports.HealthHealthy}
	}
	// The machine's lists on every installation, the rest on p01's.
	all := func(m *consoleModel) { m.goScope("") }
	lists := []struct {
		name string
		id   int
		pane paneKind
		open func(m *consoleModel)
	}{
		{"installations", int(viewOverview), paneTable, all},
		{"every installation's activity", int(viewActivity), paneTable, func(m *consoleModel) { all(m); m.key("5") }},
		{"services", int(viewServices), paneTable, func(m *consoleModel) { m.key("2") }},
		{"backups", int(viewBackups), paneTable, func(m *consoleModel) { m.key("4") }},
		{"activity", int(viewActivity), paneTable, func(m *consoleModel) { m.key("5") }},
	}
	for _, size := range [][2]int{{140, 30}, {80, 24}} {
		for _, l := range lists {
			t.Run(fmt.Sprintf("%s/%dx%d", l.name, size[0], size[1]), func(t *testing.T) {
				m := newTestConsole(t, size[0], size[1], nil)
				listed(m, manyEntries(40), nil)
				m.goScope("p01")
				answer(m, panelStatus, ops.Status{Product: "p01", InstallationID: "inst_p01", Services: services}, nil)
				answer(m, panelBackups, backups, nil)
				machine(m, panelAllHistory, map[string]ops.History{"p01": {Operations: journal}}, nil)
				// The journal of p01 alone is its own read; every
				// installation's, the machine's.
				answer(m, panelHistory, ops.History{Operations: journal}, nil)
				l.open(m)
				require.Equal(t, l.pane, m.focused())
				rows := m.listRows(l.id)
				require.Len(t, rows, 40)
				page := m.paneRows(l.pane)

				m.key("G")
				assert.Equal(t, rows[39].key, cursorKey(m, l.id), "the last row can be reached")
				assertFits(t, m)
				m.key("g")
				assert.Equal(t, rows[0].key, cursorKey(m, l.id))
				m.key("pgdown")
				assert.Equal(t, rows[page].key, cursorKey(m, l.id), "a page down")
				m.key("ctrl+u")
				assert.Equal(t, rows[page-max(1, page/2)].key, cursorKey(m, l.id), "half a page up")
				m.key("g")

				r := m.layout().list
				wheel(m, r.x+2, r.y+3, tea.MouseWheelDown)
				assert.Equal(t, 3, m.nav.list(l.id).offset, "the wheel scrolls the pane under it")
				assert.Equal(t, rows[0].key, cursorKey(m, l.id), "and moves no selection")

				x, y := rowAt(m, 1)
				click(m, x, y)
				assert.Equal(t, rows[3+1].key, cursorKey(m, l.id), "a click lands on the row under it")
				assert.Equal(t, l.pane, m.focused())
			})
		}
	}
}

// T3: the preview's own keys, with the preview focused, wide and narrow.
func TestThePreviewMovesByItsKeysWhenFocused(t *testing.T) {
	for _, size := range [][2]int{{140, 30}, {80, 24}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := newTestConsole(t, size[0], size[1], nil)
			listed(m, entries("demo"), nil)
			longDetail(m)
			m.key("enter")
			require.Equal(t, panePreview, m.focused())
			last := len(m.detailText(m.textWidth())) - m.paneRows(panePreview)

			m.key("j")
			assert.Equal(t, 1, m.nav.preview)
			m.key("pgdown")
			assert.Equal(t, 1+m.paneRows(panePreview), m.nav.preview)
			m.key("G")
			assert.Equal(t, last, m.nav.preview, "the last line can be reached")
			assert.Contains(t, shown(m), "op_long")
			m.key("k")
			assert.Equal(t, last-1, m.nav.preview)
			m.key("g")
			assert.Zero(t, m.nav.preview)
			assertFits(t, m)
		})
	}
}
