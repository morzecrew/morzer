package tty

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// Up and down go between the rows of a detail's buttons, in the column the light is
// in, or to a shorter last row's end; past the first and the last they scroll.
func TestUpAndDownGoBetweenTheRowsOfButtons(t *testing.T) {
	m := overviewWith(t, &fakeAct{actions: []ConsoleAction{backup}}, ops.Status{Product: "demo", InstallationID: "inst_demo",
		CurrentRelease: release("1.2.0"), PreviousRelease: release("1.1.0"),
		StagedRelease: &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")}})
	m.key("enter")
	require.Equal(t, 2, m.buttonsAcross(), buttonsOf(m))
	require.Len(t, m.buttons(), 4)
	at := func(want int, k string) {
		t.Helper()
		m.key(k)
		assert.Equal(t, want, m.nav.button, "after %s", k)
	}
	at(2, "down")
	at(2, "down")
	at(3, "right")
	at(1, "up")
	at(1, "up")
	at(3, "j")
	at(1, "k")
	assert.Equal(t, panePreview, m.focused())
	assert.Contains(t, m.hints(), "↑↓ ← → button")

	// Two in the first row and one in the last: down from the second goes to it.
	m.key("esc")
	for overviewKind(m.overviewRow()) != rowBackup {
		m.key("j")
	}
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0"), PreviousRelease: release("1.1.0")}, nil)
	m.goRow(overviewList, rowRelease)
	m.key("enter")
	require.Len(t, m.buttons(), 3, buttonsOf(m))
	at(1, "right")
	at(2, "down")
	at(0, "up")
}

// A page is still a page: it scrolls the detail, whatever its buttons.
func TestUpAndDownScrollPastTheButtons(t *testing.T) {
	m := newTestConsole(t, 150, 20, nil)
	listed(m, entries("demo"), nil)
	d := ops.DoctorReport{}
	for range 30 {
		d.Results = append(d.Results, events.CheckResult{ID: "disk.space", Status: events.CheckWarn, Message: "low"})
	}
	m.key("d")
	answer(m, panelDoctor, d, nil)
	m.key("enter")
	require.Equal(t, len(m.buttons()), m.buttonsAcross(), "one row of buttons: %v", buttonsOf(m))
	assert.Contains(t, m.hints(), "↑↓ scroll")
	m.key("down")
	assert.Equal(t, 1, m.nav.preview)
	m.key("pgdown")
	assert.Greater(t, m.nav.preview, 2)
	m.key("g")
	assert.Zero(t, m.nav.preview)
	assert.Zero(t, m.nav.button)
}

// A question's rows too: a review's, whose plan the arrows scroll past them, and a
// restore's field, where they type nothing.
func TestUpAndDownGoBetweenAQuestionsRows(t *testing.T) {
	m := goldenBoards(t)["review"](t)
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 27})
	require.Equal(t, 2, m.buttonsAcross(), buttonsOf(m))
	m.key("down")
	assert.Equal(t, 2, m.acting.button)
	assert.Zero(t, m.acting.scroll)
	m.key("up")
	assert.Zero(t, m.acting.button)
	assert.NotContains(t, m.hints(), "scroll the plan", "all of it is drawn")
	for i := range 30 {
		m.acting.review.Steps = append(m.acting.review.Steps, ReviewStep{ID: fmt.Sprintf("step-%d", i), Description: "one more", WillRun: true})
	}
	assert.Contains(t, m.hints(), "PgDn scroll the plan")
	presses(m, "down", "down")
	assert.Equal(t, 2, m.acting.button)
	assert.Equal(t, 1, m.acting.scroll, "past the last row it scrolls the plan")

	f := goldenBoards(t)["restore"](t)
	f.Update(tea.WindowSizeMsg{Width: 170, Height: 27})
	typed := f.acting.field
	presses(f, "down", "up")
	assert.Equal(t, typed, f.acting.field)
}

// All installations is a place whatever the machine has, and the console opens on
// it: the only installation is left and opened as any other is.
func TestEveryInstallationIsAPlaceWithOnlyOne(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	inventoried(m, entries("demo"), nil)
	assert.Empty(t, m.selected, "it opens on every installation")
	assert.Equal(t, viewOverview, m.nav.view)
	assert.Contains(t, columnText(m, paneTable), "demo")

	m.key("left")
	for m.selected == "" {
		m.key("down")
	}
	assert.Equal(t, "demo", m.selected)
	assert.Contains(t, columnText(m, paneRail), "All installations")
	m.key("up")
	assert.Empty(t, m.selected, "and back with the arrows")

	inventoried(m, entries("demo"), nil)
	assert.Empty(t, m.selected, "a read does not open it")

	none := newTestConsole(t, 170, 30, nil)
	inventoried(none, nil, nil)
	assert.NotContains(t, columnText(none, paneRail), "All installations", "nothing to list")
}

// Doctor's detail names what failed, what to look at and what a pass states of this
// machine, and counts the rest; its report read in full names every one.
func TestDoctorsDetailCountsWhatPassed(t *testing.T) {
	m := newTestConsole(t, 170, 40, nil)
	listed(m, entries("demo"), nil)
	m.key("d")
	d := ops.DoctorReport{Results: []events.CheckResult{
		{ID: "disk.space", Status: events.CheckOK, Message: "enough"},
		{ID: "system.units", Status: events.CheckOK, Message: "none here", Stated: true},
		{ID: "backup.offsite", Status: events.CheckWarn, Message: "kept here only"},
	}}
	d.Summary.OK, d.Summary.Warn = 2, 1
	answer(m, panelDoctor, d, nil)
	text := previewText(m)
	assert.Contains(t, text, "1 to look at, 2 passed")
	assert.Contains(t, text, "backup.offsite")
	assert.Contains(t, text, "system.units none here")
	assert.NotContains(t, text, "disk.space")

	presses(m, "enter", "right", "enter")
	require.Equal(t, sceneLog, m.scene())
	assert.Contains(t, shown(m), "disk.space")
}

// The corner says how to refresh and to quit, where they do, as far as it has room:
// closer together, then quit alone, then neither.
func TestTheCornerSaysHowToQuit(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("demo"), nil)
	last := func() string {
		lines := strings.Split(shown(m), "\n")
		return strings.TrimRight(lines[len(lines)-1], " ")
	}
	assert.True(t, strings.HasSuffix(last(), "r refresh   q quit"), last())
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	assert.Contains(t, last(), "? keys")
	assert.True(t, strings.HasSuffix(last(), "  q quit"), last())
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 16})
	assert.NotContains(t, last(), "quit")
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 30})
	m.key("/")
	assert.NotContains(t, last(), "quit", "q is typed there")
	m.key("esc")
	listed(m, nil, assert.AnError)
	assert.Equal(t, 1, strings.Count(last(), "r re"), "r is named once: %s", last())
	assertFits(t, m)
}
