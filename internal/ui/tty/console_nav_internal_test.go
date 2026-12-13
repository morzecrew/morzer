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
			id := int(viewInstallations)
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
			assert.Equal(t, "p01", m.selected, "the preview shows the row under the cursor")
			assertFits(t, m)
		})
	}
}

func TestTheWheelScrollsWhatIsUnderIt(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, manyEntries(40), nil)
	table := m.layout().rect(paneTable)

	wheel(m, table.x+2, table.y+3, tea.MouseWheelDown)
	assert.Equal(t, 3, m.nav.list(int(viewInstallations)).offset)
	assert.Equal(t, "p01", m.selected, "the wheel scrolls; it selects nothing")
	for range 40 {
		wheel(m, table.x+2, table.y+3, tea.MouseWheelDown)
	}
	assert.Equal(t, 40-m.paneRows(paneTable), m.nav.list(int(viewInstallations)).offset, "never past the last row")
	assert.Contains(t, shown(m), "p40")
	for range 40 {
		wheel(m, table.x+2, table.y+3, tea.MouseWheelUp)
	}
	assert.Zero(t, m.nav.list(int(viewInstallations)).offset)

	// Over the preview, it scrolls the preview, and the list keeps focus.
	answer(m, panelStatus, ops.Status{Product: "p01", InstallationID: "inst_p01", Problems: make([]string, 60)}, nil)
	prev := m.layout().rect(panePreview)
	wheel(m, prev.x+2, prev.y+4, tea.MouseWheelDown)
	assert.Equal(t, 3, m.nav.preview)
	assert.Equal(t, paneTable, m.focused())
}

func TestAClickFocusesAndSelects(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("alpha", "beta", "gamma"), nil)
	table := m.layout().rect(paneTable)

	// The border, the header, then alpha, beta, gamma.
	click(m, table.x+4, table.y+4)
	assert.Equal(t, "gamma", m.selected)
	assert.Equal(t, paneTable, m.focused())

	prev := m.layout().rect(panePreview)
	click(m, prev.x+4, prev.y+5)
	assert.Equal(t, panePreview, m.focused())
	assert.Equal(t, "gamma", m.selected, "a click in the preview selects nothing")

	// A preview tab, on the preview's first row.
	spans := m.previewTabSpans(prev)
	click(m, spans[tabReleases][0], prev.y+1)
	assert.Equal(t, tabReleases, m.nav.tab)

	// A view tab on the header.
	click(m, m.tabSpans()[viewReleases][0], 0)
	assert.Equal(t, viewReleases, m.nav.view)

	// With operations running above the journal's rows, a click still
	// lands on the row drawn under it.
	n := newTestConsole(t, 140, 30, nil)
	listed(n, entries("demo"), nil)
	machine(n, panelAllHistory, map[string]ops.History{"demo": {Operations: []domain.OperationRecord{
		{ID: "op_run", Type: domain.OpTypeUpdate, Status: domain.StatusRunning, StartedAt: at(0)},
		{ID: "op_old", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, StartedAt: at(5000000000)},
	}}}, nil)
	opsPane := n.layout().rect(paneOps)
	require.Len(t, n.listHead(paneOps), 2, "the running operation and its steps")
	click(n, opsPane.x+4, opsPane.y+1+2+1+1)
	assert.Equal(t, paneOps, n.focused())
	assert.Equal(t, "demo/op_old", cursorKey(n, opsList))
}

func TestShiftJAndKScrollThePreviewWhileTheListKeepsFocus(t *testing.T) {
	for _, size := range [][2]int{{140, 30}, {80, 24}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := newTestConsole(t, size[0], size[1], nil)
			listed(m, entries("demo"), nil)
			problems := make([]string, 80)
			for i := range problems {
				problems[i] = fmt.Sprintf("problem %02d", i)
			}
			answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Problems: problems}, nil)
			if size[0] < consoleWide {
				m.key("enter")
				require.True(t, m.nav.opened)
			}
			m.key("J")
			assert.Equal(t, 1, m.nav.preview)
			if size[0] >= consoleWide {
				assert.Equal(t, paneTable, m.focused(), "J scrolls the preview from the list")
			}
			for range 200 {
				m.key("J")
			}
			last := len(m.previewLines(m.previewWidth())) - m.paneRows(panePreview)
			assert.Equal(t, last, m.nav.preview, "the preview stops at its last line")
			assert.Contains(t, shown(m), "inst_demo", "and the last line is on screen")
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
	assert.Contains(t, tableLine(t, s, "beta"), "beta")
	assert.NotContains(t, s, "gamma")
	m.key("enter")
	assert.Contains(t, shown(m), "/ et   / changes it", "the filter stays once typed")

	m.key("2")
	assert.Empty(t, m.nav.filter[int(viewServices)], "each list has its own")
	m.key("1")
	m.key("/")
	m.key("esc")
	assert.Contains(t, shown(m), "3 of 3", "esc clears it")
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
		for _, r := range m.listRows(int(viewInstallations)) {
			keys = append(keys, r.key)
		}
		return strings.Join(keys, ",")
	}
	assert.Equal(t, "zeta,alpha", order(), "a failure first")
	m.key("s")
	assert.Equal(t, "alpha,zeta", order())
	assert.Contains(t, shown(m), "sort name")
	m.key("s")
	assert.Equal(t, "zeta,alpha", order(), "the newest operation first")
	m.key("s")
	assert.Contains(t, shown(m), "sort attention")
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
	assert.NotContains(t, shown(m), "sort ")
	m.key("s")
	assert.Equal(t, "worker,app", order(), "a failure first")
	assert.Contains(t, shown(m), "sort attention")
	m.key("1")
	assert.Equal(t, sortAttention, m.sortOf(int(viewInstallations)))
	assert.Equal(t, sortAge, m.sortOf(opsList), "the journal keeps its own")
}

func TestHelpFindsAKeyByWhatItDoes(t *testing.T) {
	m := newTestConsole(t, 140, 40, nil)
	listed(m, entries("demo"), nil)
	m.key("?")
	m.key("/")
	for _, r := range "doctor" {
		m.key(string(r))
	}
	s := shown(m)
	assert.Contains(t, s, "run doctor")
	assert.NotContains(t, s, "the six views")
	m.key("esc")
	m.key("esc")
	assert.False(t, m.nav.help)
}

// T11: under the ASCII theme no rune above U+007F, and the header reads
// morzer alone; with colour off no colour sequence, and the header reads the
// brand.
func TestTheLookHoldsWithoutUnicodeOrColour(t *testing.T) {
	m := newTestConsole(t, 140, 30, theme.New(false, false))
	m.host = []string{"prod-01", "ubuntu 24.04", "0.26.0"}
	listed(m, []ops.InstallationEntry{{Product: "demo"}, {Product: "wiki", Problem: "unreadable"}}, nil)
	machine(m, panelSummaries, map[string]ops.Summary{"demo": {Product: "demo", Staged: &domain.UpdateCandidate{}}}, nil)
	for _, k := range []string{"", "?", "esc", "2", "3", "5", "1", "tab"} {
		if k != "" {
			m.key(k)
		}
		v := m.View().Content
		for _, r := range v {
			require.LessOrEqual(t, r, rune(0x7f), "%q in %q after %q", r, v, k)
		}
		assert.True(t, strings.HasPrefix(v, "morzer |"), "the header: %q", strings.Split(v, "\n")[0])
	}

	plain := newTestConsole(t, 140, 30, theme.New(false, true))
	listed(plain, entries("demo"), nil)
	v := plain.View().Content
	assert.NotContains(t, v, "\x1b[")
	assert.True(t, strings.HasPrefix(v, "▬ ▬ morzer │"))
}

// §5.3 Freshness: a status kept after a failed read is never drawn on the
// selected row as current.
func TestTheRowDrawsNoHealthFromAFailedStatusRead(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "web", State: "running", Health: ports.HealthHealthy},
	}}, nil)
	health := func() string { return stripped(m.listRows(int(viewInstallations))[0].cells[3]) }
	assert.Equal(t, "●", health())

	answer(m, panelStatus, nil, errors.New("daemon gone"))
	assert.NotContains(t, health(), "●", "the kept pip is drawn as current")
	assert.Contains(t, previewText(m), "● web", "the preview keeps it")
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
	lists := []struct {
		name string
		id   int
		pane paneKind
		open func(m *consoleModel)
	}{
		{"installations", int(viewInstallations), paneTable, func(*consoleModel) {}},
		{"operations pane", opsList, paneOps, func(m *consoleModel) { m.key("tab") }},
		{"services", int(viewServices), paneTable, func(m *consoleModel) { m.key("2") }},
		{"backups", int(viewBackups), paneTable, func(m *consoleModel) { m.key("4") }},
		{"operations", int(viewOperations), paneTable, func(m *consoleModel) { m.key("5") }},
	}
	for _, size := range [][2]int{{140, 30}, {80, 24}} {
		for _, l := range lists {
			t.Run(fmt.Sprintf("%s/%dx%d", l.name, size[0], size[1]), func(t *testing.T) {
				m := newTestConsole(t, size[0], size[1], nil)
				listed(m, manyEntries(40), nil)
				answer(m, panelStatus, ops.Status{Product: "p01", InstallationID: "inst_p01", Services: services}, nil)
				answer(m, panelBackups, backups, nil)
				machine(m, panelAllHistory, map[string]ops.History{"p01": {Operations: journal}}, nil)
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

				r := m.layout().rect(l.pane)
				wheel(m, r.x+2, r.y+3, tea.MouseWheelDown)
				assert.Equal(t, 3, m.nav.list(l.id).offset, "the wheel scrolls the pane under it")
				assert.Equal(t, rows[0].key, cursorKey(m, l.id), "and moves no selection")

				// The border, what the pane says above its table, its
				// header, then the rows from the offset.
				click(m, r.x+4, r.y+2+len(m.listHead(l.pane))+1)
				assert.Equal(t, rows[3+1].key, cursorKey(m, l.id), "a click lands on the row under it")
				assert.Equal(t, l.pane, m.focused())
			})
		}
	}
}

// T3: the preview's own keys, with the preview focused, wide and narrow.
func TestThePreviewMovesByItsKeysWhenFocused(t *testing.T) {
	problems := make([]string, 80)
	for i := range problems {
		problems[i] = fmt.Sprintf("problem %02d", i)
	}
	for _, size := range [][2]int{{140, 30}, {80, 24}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := newTestConsole(t, size[0], size[1], nil)
			listed(m, entries("demo"), nil)
			answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Problems: problems}, nil)
			if size[0] >= consoleWide {
				m.key("tab")
				m.key("tab")
			} else {
				m.key("enter")
			}
			require.Equal(t, panePreview, m.focused())
			last := len(m.previewLines(m.previewWidth())) - m.paneRows(panePreview)

			m.key("j")
			assert.Equal(t, 1, m.nav.preview)
			m.key("pgdown")
			assert.Equal(t, 1+m.paneRows(panePreview), m.nav.preview)
			m.key("G")
			assert.Equal(t, last, m.nav.preview, "the last line can be reached")
			assert.Contains(t, shown(m), "inst_demo")
			m.key("k")
			assert.Equal(t, last-1, m.nav.preview)
			m.key("g")
			assert.Zero(t, m.nav.preview)
			assertFits(t, m)
		})
	}
}
