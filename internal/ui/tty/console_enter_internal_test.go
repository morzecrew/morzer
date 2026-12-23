package tty

import (
	"errors"
	"fmt"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// Below its least size the console draws only that it needs more, so Enter
// presses nothing.
func TestEnterPressesNothingBelowTheLeastSize(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup}}
	m := overviewWith(t, f, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")})
	m.key("enter")
	require.Equal(t, panePreview, m.focused())
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 12})
	drain(m, m.key("enter"))
	assert.Nil(t, m.acting, "a button nobody sees was pressed")
	assert.Empty(t, f.reviewed)
}

// A report kept from before a read that failed is not drawn as current on its
// row, and is again once a read succeeds.
func TestARowSaysItsReportIsNotCurrent(t *testing.T) {
	var failing ops.DoctorReport
	failing.Summary.Fail = 1
	for _, tc := range []struct {
		name, row    string
		kind         panelKind
		value, found any
	}{
		{"config", "Config", panelConfig, ConsoleConfig{Drift: ops.ConfigDiffReport{ServicesCompared: true}},
			ConsoleConfig{Drift: ops.ConfigDiffReport{ServicesCompared: true, Drift: []ops.TargetDiff{{Target: "/etc/demo/app.yaml"}}}}},
		{"doctor", "Doctor", panelDoctor, ops.DoctorReport{}, failing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := overviewWith(t, &fakeAct{}, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")})
			answer(m, tc.kind, tc.value, nil)
			assert.Contains(t, tableLine(t, m, tc.row), "✓")
			answer(m, tc.kind, nil, errors.New("the daemon did not answer"))
			line := tableLine(t, m, tc.row)
			assert.NotContains(t, line, "✓")
			assert.Contains(t, line, "not current")
			answer(m, tc.kind, tc.value, nil)
			assert.Contains(t, tableLine(t, m, tc.row), "✓")
			answer(m, tc.kind, tc.found, nil)
			answer(m, tc.kind, nil, errors.New("the daemon did not answer"))
			line = tableLine(t, m, tc.row)
			assert.Contains(t, line, "✗", "what it found is worse than not current")
			assert.Contains(t, line, "not current")
		})
		t.Run(tc.name+" never read", func(t *testing.T) {
			m := overviewWith(t, &fakeAct{}, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")})
			answer(m, tc.kind, nil, errors.New("the daemon did not answer"))
			line := tableLine(t, m, tc.row)
			assert.Contains(t, line, "not read")
			assert.Contains(t, line, "the daemon did not answer")
		})
	}
}

// While a failed read is made again its row says so where it was asked for, and
// is not drawn as passing where it was not.
func TestARetriedReportIsNotDrawnAsPassing(t *testing.T) {
	m := overviewWith(t, &fakeAct{}, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")})
	answer(m, panelConfig, ConsoleConfig{Drift: ops.ConfigDiffReport{ServicesCompared: true}}, nil)
	answer(m, panelConfig, nil, errors.New("the daemon did not answer"))
	m.observation(panelKey{"demo", panelConfig}).pending = true
	assert.Contains(t, tableLine(t, m, "Config"), "not current")

	answer(m, panelDoctor, ops.DoctorReport{}, nil)
	answer(m, panelDoctor, nil, errors.New("the daemon did not answer"))
	m.key("d")
	assert.Contains(t, tableLine(t, m, "Doctor"), "running")
	assert.NotContains(t, tableLine(t, m, "Doctor"), "not current", "asked for, it is being made so")
}

// The row the Overview opens on stays the row once its buttons are in use,
// though a later read has something worse above it.
func TestTheRowWhoseButtonsAreInUseStays(t *testing.T) {
	for _, tc := range []struct {
		name string
		use  func(m *consoleModel)
	}{
		{"enter", func(m *consoleModel) { m.key("enter") }},
		{"a click", func(m *consoleModel) {
			d := m.drawDetail(m.layout().detail)
			at := len(d.spans) - 1 // Copy its id
			m.click(tea.Mouse{X: d.spans[at][1] + 1, Y: d.spans[at][0], Button: tea.MouseLeft})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0"),
				Services: []ports.ServiceState{svcUp}, LastBackup: stored, BackupOverdue: true}
			m := overviewWith(t, &fakeAct{actions: []ConsoleAction{backup}}, st)
			require.Equal(t, rowBackup, m.overviewRow(), "what needs a look")
			tc.use(m)
			st.Services = []ports.ServiceState{svcDown}
			answer(m, panelStatus, st, nil)
			assert.Equal(t, rowBackup, m.overviewRow())
			assert.Contains(t, buttonsOf(m), "Copy its id  y")
		})
	}
}

// A row with no button is chosen, not lit: Enter does nothing on it, and the
// last row does not say it does.
func TestARowWithNoButtonIsNotLit(t *testing.T) {
	m := overviewWith(t, &fakeAct{}, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")})
	m.act = ConsoleAct{}
	for m.overviewRow() != rowBackup {
		m.key("j")
	}
	require.Empty(t, m.buttons())
	assert.Empty(t, litOff(m), shown(m))
	assert.Contains(t, tableLine(t, m, "Backup"), "▌")
	assert.NotContains(t, m.hints(), "enter")
	m.key("enter")
	assert.Equal(t, paneTable, m.focused())
}

// A one-off run of a service is not the service: its log is not the service's,
// and what is said of one is not done to the other.
func TestAOneOffRunIsNotItsService(t *testing.T) {
	regular := ports.ServiceState{Name: "app", Container: "demo-app-1", State: "running"}
	oneOff := ports.ServiceState{Name: "app", Container: "demo-app-run-1", State: "running", OneOff: true}
	open := func(t *testing.T) *consoleModel {
		restart := ConsoleAction{Label: "restart app", Service: "app", Args: []string{"restart", "app"}}
		return overviewWith(t, &fakeAct{actions: []ConsoleAction{restart}}, ops.Status{Product: "demo", InstallationID: "inst_demo",
			CurrentRelease: release("1.2.0"), Services: []ports.ServiceState{regular, oneOff}})
	}
	t.Run("the log opened from the Overview is read", func(t *testing.T) {
		m := open(t)
		m.nav.list(int(viewServices)).key = serviceKey(oneOff)
		for m.overviewRow() != prefixService+serviceKey(regular) {
			m.key("j")
		}
		m.key("l")
		assert.True(t, m.peek(panelKey{"demo", panelLogs}).pending, "the one-off run's row kept the log from being read")
	})
	t.Run("the service is not restarted from its row", func(t *testing.T) {
		m := open(t)
		m.key("2")
		m.nav.list(int(viewServices)).key = serviceKey(regular)
		m.key("l")
		require.Contains(t, buttonsOf(m), "Restart app  R")
		m.nav.focus = paneTable
		m.nav.list(int(viewServices)).key = serviceKey(oneOff)
		m.followLog()
		require.True(t, m.oneOffShown())
		assert.NotContains(t, buttonsOf(m), "Restart app  R")
		drain(m, m.key("R"))
		assert.Nil(t, m.acting)
	})
}

// A run's row in Activity has how long it has gone where the others have how
// long they took, and now where they have when.
func TestARunsRowIsInActivitysColumns(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	emit(t, m, opStarted, started("take", 0))
	press(m, "h")
	for _, scope := range []string{"demo", ""} {
		t.Run("scope "+scope, func(t *testing.T) {
			m.selected = scope
			m.jumpTo(viewActivity)
			r, ok := m.runRow()
			require.True(t, ok)
			cols := m.operationColumns()
			require.Len(t, r.cells, len(cols))
			assert.Equal(t, "now", stripped(r.cells[len(cols)-1]))
			assert.Equal(t, "<1 s", stripped(r.cells[len(cols)-2]))
		})
	}
}

// A step a dry run only listed took no time.
func TestAPlannedStepHasNoTime(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	lines := m.stepLines([]domain.StepRecord{{ID: "listed", Status: domain.StepPlanned}, {ID: "quick", Status: domain.StepSucceeded}}, 70)
	require.Len(t, lines, 2)
	assert.NotContains(t, stripped(lines[0]), "<1 s")
	assert.Contains(t, stripped(lines[1]), "<1 s")
}

// Restarting into a new morzer ends the console, so it waits for the command
// the console is running, as q does.
func TestMorzerIsNotRestartedUnderARun(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	emit(t, m, opStarted, started("take", 0))
	press(m, "h")
	m.manager.installed = "0.27.0"
	m.jumpTo(viewMorzer)
	bs := m.buttons()
	require.Contains(t, bs[0].label, "Restart into 0.27.0")
	assert.True(t, bs[0].faint)
	assert.Nil(t, bs[0].press())
	assert.Empty(t, m.restartInto)
	assert.Contains(t, shown(m), "one at a time")

	ended(t, m, `{"ok":true}`, nil)
	bs = m.buttons()
	assert.False(t, bs[0].faint)
	require.NotNil(t, bs[0].press())
	assert.NotEmpty(t, m.restartInto)
}

// What a read changes under the light never leaves it on something else: a row
// that is gone gives the light back to the list, and a button keeps it where it
// goes.
func TestAReadDoesNotMoveTheLightToAnotherButton(t *testing.T) {
	running := ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0"), PreviousRelease: release("1.1.0")}
	staged := running
	staged.StagedRelease = &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")}
	acts := &fakeAct{actions: []ConsoleAction{backup}}

	for _, size := range [][2]int{{170, 27}, {80, 24}} {
		t.Run(fmt.Sprintf("the row is gone, %d wide", size[0]), func(t *testing.T) {
			m := newTestConsole(t, size[0], size[1], nil)
			m.act = acts.act(t)
			listed(m, entries("demo"), nil)
			machine(m, panelSummaries, map[string]ops.Summary{"demo": summary("demo", "1.2.0", "")}, nil)
			answer(m, panelStatus, nil, errors.New("cannot connect to the Docker daemon"))
			require.Equal(t, rowStatus, m.overviewRow())
			presses(m, "enter", "right")
			require.Contains(t, litOff(m)[0].text, "Read it again")
			answer(m, panelStatus, staged, nil)
			assert.Equal(t, paneTable, m.focused())
			assert.Equal(t, rowRelease, m.overviewRow(), "a row, not the blank line in its place")
			assert.Contains(t, litOff(m)[0].text, "Release", shown(m))
		})
	}
	t.Run("a button before it is gone", func(t *testing.T) {
		m := overviewWith(t, acts, staged)
		presses(m, "enter", "right")
		require.Contains(t, litOff(m)[0].text, "Roll back to 1.1.0")
		answer(m, panelStatus, running, nil)
		assert.Contains(t, litOff(m)[0].text, "Roll back to 1.1.0")
	})
	t.Run("it is gone", func(t *testing.T) {
		m := overviewWith(t, acts, running)
		m.key("enter")
		require.Contains(t, litOff(m)[0].text, "Roll back to 1.1.0")
		one := running
		one.PreviousRelease = nil
		answer(m, panelStatus, one, nil)
		assert.Equal(t, paneTable, m.focused(), "Check for updates was not chosen")
	})
	t.Run("another row has the same button", func(t *testing.T) {
		both := running
		both.Services = []ports.ServiceState{svcUp, {Name: "worker", Container: "app-worker-1", State: "running", Health: ports.HealthHealthy}}
		m := overviewWith(t, acts, both)
		presses(m, "2", "enter")
		require.Contains(t, litOff(m)[0].text, "Restart web")
		one := running
		one.Services = both.Services[1:]
		answer(m, panelStatus, one, nil)
		require.Contains(t, buttonsOf(m), "Restart worker  R")
		assert.Equal(t, paneTable, m.focused(), "worker was not chosen")
	})
	t.Run("a log's service is gone", func(t *testing.T) {
		up := running
		up.Services = []ports.ServiceState{svcUp}
		m := overviewWith(t, acts, up)
		presses(m, "2", "l")
		answer(m, panelLogs, logTail{service: "web", text: "ready"}, nil)
		m.key("right")
		require.Contains(t, litOff(m)[0].text, "Copy it")
		answer(m, panelStatus, running, nil)
		assert.Contains(t, litOff(m)[0].text, "Copy it", "its log is still read")
	})
	t.Run("buttons with no key", func(t *testing.T) {
		m := overviewWith(t, acts, running)
		m.jumpTo(viewMorzer)
		presses(m, "G", "enter", "right", "right")
		require.Contains(t, litOff(m)[0].text, "Light")
		answer(m, panelStatus, running, nil)
		assert.Contains(t, litOff(m)[0].text, "Light")
	})
	t.Run("its command is of another release", func(t *testing.T) {
		m := overviewWith(t, acts, staged)
		m.key("enter")
		require.Contains(t, litOff(m)[0].text, "Update to 1.3.0")
		newer := running
		newer.StagedRelease = &domain.UpdateCandidate{Version: domain.MustParseVersion("1.4.0")}
		answer(m, panelStatus, newer, nil)
		require.Contains(t, buttonsOf(m), "Update to 1.4.0  u")
		assert.Equal(t, paneTable, m.focused(), "1.4.0 was not chosen")
	})
	t.Run("its command is of another backup", func(t *testing.T) {
		m := everyConsole(t, acts)
		machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "")}, nil)
		newest := func(id string) {
			machine(m, panelAllStatus, map[string]ops.Status{"alpha": {Product: "alpha", LastBackup: &ops.BackupSummary{ID: id, At: at(time.Hour)}}}, nil)
		}
		newest("bkp_1")
		presses(m, "4", "enter", "right", "right")
		require.Contains(t, litOff(m)[0].text, "Restore it")
		newest("bkp_1")
		require.Contains(t, litOff(m)[0].text, "Restore it", "the same backup")
		newest("bkp_2")
		require.Contains(t, buttonsOf(m), "Restore it  e")
		assert.Equal(t, paneTable, m.focused(), "bkp_2 was not chosen")
	})
	t.Run("what an installation needs is of another release", func(t *testing.T) {
		m := everyConsole(t, acts)
		ready := func(v string) {
			machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", v)}, nil)
		}
		ready("1.1.0")
		presses(m, "g", "enter")
		require.Contains(t, litOff(m)[0].text, "Update to 1.1.0")
		ready("1.2.0")
		require.Contains(t, buttonsOf(m), "Update to 1.2.0  u")
		assert.Equal(t, paneTable, m.focused(), "1.2.0 was not chosen")
	})
	t.Run("its command is of another morzer", func(t *testing.T) {
		m := everyConsole(t, acts)
		m.version = "0.26.0"
		m.jumpTo(viewMorzer)
		found := func(v string) { m.manager.checked, m.manager.newer = true, v }
		found("0.27.0")
		m.key("enter")
		require.Contains(t, litOff(m)[0].text, "Update morzer")
		row, b := m.underLight()
		found("0.28.0")
		m.holdLight(row, b)
		assert.Equal(t, paneTable, m.focused(), "0.28.0 was not chosen")
	})
	t.Run("its words change", func(t *testing.T) {
		m := overviewWith(t, acts, running)
		m.nav.list(overviewList).key = rowDoctor
		m.key("enter")
		require.Contains(t, litOff(m)[0].text, "Run doctor")
		answer(m, panelDoctor, ops.DoctorReport{}, nil)
		assert.Contains(t, litOff(m)[0].text, "Run it again")
	})
}
