package tty

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// One installation's machine read that fails is said, never a silent gap in
// a list that otherwise reads as whole and current.
func TestAnInstallationAMachineReadMissedIsNamed(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		kind      panelKind
		value     any
		empty     string
	}{
		{"operations", "5", panelAllHistory, perInstallation[ops.History]{
			values: map[string]ops.History{"alpha": {Operations: []domain.OperationRecord{{ID: "op_a", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, StartedAt: at(0)}}}},
			errs:   map[string]error{"beta": errors.New("journal unreadable")},
		}, "nothing in the journal"},
		{"releases", "3", panelAllReleases, perInstallation[[]ops.ReleaseEntry]{
			values: map[string][]ops.ReleaseEntry{},
			errs:   map[string]error{"beta": errors.New("journal unreadable")},
		}, "no release on any installation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestConsole(t, 140, 30, nil)
			listed(m, entries("alpha", "beta"), nil)
			m.key(tc.key)
			m.Update(panelMsg{key: panelKey{"", tc.kind}, value: tc.value, at: consoleClock})
			s := shown(m)
			assert.Contains(t, s, "could not read beta: journal unreadable")
			assert.NotContains(t, s, tc.empty, "a list with a failed read is not empty")
		})
	}
}

// A machine read that ran out of time keeps the rows it read before, and the
// installations list says they are not current.
func TestRowsKeptAfterAFailedSummaryReadSaySo(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("alpha"), nil)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": {Product: "alpha"}}, nil)
	assert.NotContains(t, shown(m), "not current")

	m.Update(panelMsg{key: panelKey{"", panelSummaries}, err: context.DeadlineExceeded, at: consoleClock})
	assert.Contains(t, shown(m), "rows not current: context deadline exceeded")
}

// A filter that leaves another installation under the cursor selects it, and
// one that leaves none puts no hidden installation under a.
func TestAFilterMovesTheSelectionWithTheCursor(t *testing.T) {
	act := &fakeAct{actions: []ConsoleAction{{Label: "backup"}}}
	m := newConsoleModel(context.Background(), ConsoleOptions{Theme: theme.New(false, true), Reads: fakeReads(), Act: act.act()})
	t.Cleanup(m.cancel)
	m.now = func() time.Time { return consoleClock }
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	listed(m, entries("alpha", "beta"), nil)
	require.Equal(t, "alpha", m.selected)

	m.key("/")
	for _, r := range "bet" {
		m.key(string(r))
	}
	assert.Equal(t, "beta", m.selected, "the preview and a follow the cursor")
	m.key("enter")

	m.key("/")
	for _, r := range "zzz" {
		m.key(string(r))
	}
	m.key("enter")
	m.key("a")
	assert.Nil(t, m.acting, "a acted on an installation the filter hides")
}

// A click resolves against the rows drawn, which keep the cursor on screen,
// not against an offset the drawing moved; the header row selects nothing.
func TestAClickLandsOnTheRowDrawnAfterTheListMoved(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, manyEntries(40), nil)
	rows := m.listRows(int(viewInstallations))
	l := m.nav.list(int(viewInstallations))
	l.cursor, l.key, l.follow, l.offset = 35, rows[35].key, true, 0
	require.Contains(t, shown(m), "p36", "the drawing keeps the cursor on screen")

	r := m.layout().rect(paneTable)
	visible := m.paneRows(paneTable)
	drawnFirst := rows[35-visible+1]
	require.Contains(t, lineOf(t, shown(m), drawnFirst.label+" "), drawnFirst.label, "the first row drawn")
	click(m, r.x+4, r.y+2)
	assert.Equal(t, drawnFirst.key, cursorKey(m, int(viewInstallations)), "the row clicked is the row drawn there")

	l.offset = 5
	before := cursorKey(m, int(viewInstallations))
	click(m, r.x+4, r.y+1)
	assert.Equal(t, before, cursorKey(m, int(viewInstallations)), "the header selects nothing")
}

// In a service's log, the facts are the replica under the cursor.
func TestALogDrillShowsTheReplicaItCameFrom(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "app", Container: "demo-app-1", State: "running", Health: ports.HealthHealthy},
		{Name: "app", Container: "demo-app-2", State: "running", Health: ports.HealthStarting},
	}}, nil)
	m.key("2")
	m.key("enter")
	require.True(t, m.nav.logs)
	assert.Contains(t, previewText(m), "demo-app-1")
	assert.NotContains(t, previewText(m), "demo-app-2")
}

// clean drops a raw eight-bit C1 control, which is not UTF-8 and would reach a
// terminal that accepts eight-bit controls as CSI.
func TestCleanDropsARawEightBitControl(t *testing.T) {
	assert.Equal(t, "ab", clean("a\x9b2Jb"))
	assert.Equal(t, "ab", clean("a\x9d0;title\x07b"))
	assert.Equal(t, "ab", clean("a\x9d0;title\x9cb"), "ended by a raw ST")
	assert.Equal(t, "a�b", clean("a\xffb"), "other invalid bytes still show as a replacement")
}

// The selected row is drawn in the text role, which meets 4.5:1 on the
// selected background, so no role under it there carries the row.
func TestTheSelectedRowIsDrawnInARoleThatReads(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
	listed(m, entries("alpha"), nil)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": {Product: "alpha", LastOperation: &domain.OperationRecord{Type: domain.OpTypeUpdate, Status: domain.StatusFailed}}}, nil)
	failOn := strings.SplitN(m.palette.Fail("x"), "x", 2)[0]
	require.NotEmpty(t, failOn)
	cols, _, _ := m.viewColumns()
	var line string
	for _, l := range m.drawTable(cols, m.listRows(int(viewInstallations)), int(viewInstallations), 100, 10) {
		if strings.Contains(stripped(l), "update failed") {
			line = l
		}
	}
	require.NotEmpty(t, line, "no selected row drawn")
	assert.NotContains(t, line, failOn, "the selected row carries text in the fail role")
}
