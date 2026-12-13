package tty

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/exp/teatest/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
	_ "github.com/morzecrew/morzer/internal/ui/views" // the registered views the panels draw with
)

// The console's model, driven by its messages with no terminal and no timer:
// RFC 0073 §6, T01–T04, T06, T07 and T09–T11. Reads are started by the
// model and counted there, so what these assert about in-flight reads holds
// without any read running.

var consoleClock = time.Date(2026, 12, 3, 12, 31, 8, 0, time.UTC)

func fakeReads() ConsoleReads {
	return ConsoleReads{
		Inventory: func(context.Context) ([]ops.InstallationEntry, error) { return nil, nil },
		Status: func(_ context.Context, p string) (ops.Status, error) {
			return ops.Status{Product: p, InstallationID: "inst_" + p}, nil
		},
		Releases: func(context.Context, string) ([]ops.ReleaseEntry, error) { return nil, nil },
		Backups:  func(context.Context, string) ([]ports.BackupRef, error) { return nil, nil },
		History:  func(context.Context, string) (ops.History, error) { return ops.History{}, nil },
		Services: func(context.Context, string) ([]ports.ServiceState, error) { return nil, nil },
		Logs:     func(context.Context, string) (string, error) { return "", nil },
		Doctor:   func(context.Context, string) (ops.DoctorReport, error) { return ops.DoctorReport{}, nil },
		Config:   func(context.Context, string) (ConsoleConfig, error) { return ConsoleConfig{}, nil },
		Sync:     func(context.Context, string) (ops.SyncStatusReport, error) { return ops.SyncStatusReport{}, nil },
	}
}

func newTestConsole(t *testing.T, width, height int, th *theme.Theme) *consoleModel {
	t.Helper()
	if th == nil {
		th = theme.New(false, true)
	}
	m := newConsoleModel(context.Background(), ConsoleOptions{Theme: th, Reads: fakeReads()})
	t.Cleanup(m.cancel)
	m.now = func() time.Time { return consoleClock }
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return m
}

func entries(products ...string) []ops.InstallationEntry {
	out := make([]ops.InstallationEntry, len(products))
	for i, p := range products {
		out[i] = ops.InstallationEntry{Product: p}
	}
	return out
}

// listed starts the inventory read, as Init does, and lands its answer.
func listed(m *consoleModel, es []ops.InstallationEntry, err error) {
	m.readInventory()
	m.Update(inventoryMsg{slot: m.inventory.slot, entries: es, err: err, at: consoleClock})
}

// answer lands a read the model started for the selected installation.
func answer(m *consoleModel, kind panelKind, v any, err error) {
	k := panelKey{m.selected, kind}
	m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, value: v, err: err, at: consoleClock})
}

func shown(m *consoleModel) string { return ansi.Strip(m.View().Content) }

// assertFits is the layout's own contract: every row exactly as wide as the
// terminal, so a long name or a wide rune never wraps and scrolls the screen.
func assertFits(t *testing.T, m *consoleModel) {
	t.Helper()
	lines := strings.Split(m.View().Content, "\n")
	assert.Len(t, lines, m.height)
	for i, line := range lines {
		assert.LessOrEqual(t, ui.Width(line), m.width, "row %d: %q", i, ansi.Strip(line))
	}
}

func TestTheListTellsEveryKindOfInstallationApart(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	assert.Contains(t, shown(m), "reading…")

	listed(m, []ops.InstallationEntry{
		{Product: "demo"},
		{Product: "wiki", Problem: "installation state is from a newer morzer"},
		{Product: "odd", Skipped: true},
		{Product: "parked", Stopped: &domain.Stop{}},
	}, nil)

	s := shown(m)
	assert.Contains(t, s, "demo")
	assert.Contains(t, s, "wiki ✗ unreadable")
	assert.Contains(t, s, "odd ? skipped")
	assert.Contains(t, s, "parked stopped")
	assert.Equal(t, "demo", m.selected, "the first installation is shown when none was named")
	assertFits(t, m)

	empty := newTestConsole(t, 120, 30, nil)
	listed(empty, nil, nil)
	assert.Contains(t, shown(empty), "none on this machine")
	assert.Contains(t, shown(empty), "select an installation")

	broken := newTestConsole(t, 120, 30, nil)
	listed(broken, nil, errors.New("permission denied reading /etc"))
	assert.Contains(t, shown(broken), "cannot list the installations: permission denied reading /etc")
	assert.NotContains(t, shown(broken), "none on this machine", "unreadable is not empty")
}

func TestAFailedStatusReadKeepsTheLastOneAndSaysItIsStale(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	listed(m, entries("demo"), nil)

	answer(m, panelOverview, nil, errors.New("cannot connect to the Docker daemon"))
	assert.Contains(t, shown(m), "could not read: cannot connect to the Docker daemon")
	assert.NotContains(t, shown(m), "inst_demo")

	answer(m, panelOverview, ops.Status{Product: "demo", InstallationID: "inst_demo"}, nil)
	assert.Contains(t, shown(m), "read 12:31:08")
	assert.NotContains(t, shown(m), "stale")

	answer(m, panelOverview, nil, errors.New("cannot connect to the Docker daemon"))
	s := shown(m)
	assert.Contains(t, s, "read 12:31:08 · stale: cannot connect to the Docker daemon")
	assert.Contains(t, s, "inst_demo", "the last good reading stays on screen")

	// The inventory read never touches the runtime, so it is unaffected.
	assert.Contains(t, s, "demo")
	assert.NoError(t, m.inventory.err)
}

func TestALateReadForTheLastInstallationNeverReplacesTheCurrentOne(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	m.reads.Status = func(_ context.Context, p string) (ops.Status, error) {
		return ops.Status{Product: p, InstallationID: "inst_" + p}, nil
	}
	listed(m, entries("alpha", "beta"), nil)
	require.Equal(t, "alpha", m.selected)

	// alpha's read was started by the selection; beta is chosen before it
	// returns, and beta's own read answers first.
	alphaRead := m.observation(panelKey{"alpha", panelOverview})
	require.True(t, alphaRead.pending)
	lateGen := m.gen
	m.key("j")
	m.key("enter")
	require.Equal(t, "beta", m.selected)
	answer(m, panelOverview, ops.Status{Product: "beta", InstallationID: "inst_beta"}, nil)

	m.Update(panelMsg{slot: alphaRead.slot, key: panelKey{"alpha", panelOverview}, gen: lateGen,
		value: ops.Status{Product: "alpha", InstallationID: "inst_alpha"}, at: consoleClock})

	s := shown(m)
	assert.Contains(t, s, "inst_beta")
	assert.NotContains(t, s, "inst_alpha")
	assert.False(t, alphaRead.pending, "the late read gave its slot back")
	assert.Nil(t, alphaRead.value, "a read for an installation no longer selected is discarded")
}

func TestAnotherInstallationUnderTheSameNameDropsWhatWasRead(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelOverview, ops.Status{Product: "demo", InstallationID: "inst_old"}, nil)
	m.key("4")
	answer(m, panelHistory, ops.History{Total: 1, Operations: []domain.OperationRecord{{ID: "op_old"}}}, nil)
	require.Contains(t, shown(m), "op_old")

	// The status is read on every tick whichever panel is shown.
	answer(m, panelOverview, ops.Status{Product: "demo", InstallationID: "inst_new"}, nil)
	assert.NotContains(t, shown(m), "op_old", "the journal read belonged to the installation that was removed")
	_, kept := m.panels[panelKey{"demo", panelHistory}]
	assert.False(t, kept, "drawing the screen stored nothing")
	m.key("1")
	assert.Contains(t, shown(m), "inst_new")
}

func TestASlowReadIsNeverAskedTwiceAndAtMostFourRun(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	listed(m, entries("demo"), nil)
	status := m.observation(panelKey{"demo", panelOverview})
	require.True(t, status.pending)
	before := len(m.slots)

	for range 3 {
		m.Update(consoleTickMsg(consoleClock))
	}
	assert.Equal(t, before, len(m.slots), "ticks while the status read is out start nothing")
	m.key("r")
	assert.Equal(t, before+1, len(m.slots), "r reads the inventory again, and not the status")

	m.key("2")
	m.key("3")
	assert.Len(t, m.slots, 4)
	m.key("4")
	assert.Len(t, m.slots, 4, "a fifth read waits")
	assert.False(t, m.observation(panelKey{"demo", panelHistory}).pending)

	// The status read never returns. Past its deadline and the grace it
	// gives back its place, and nothing asks the runtime a second time.
	stuck := status.slot
	m.Update(slotExpiredMsg(stuck))
	assert.Len(t, m.slots, 3)
	assert.True(t, status.pending, "the panel still waits for its own read")
	m.Update(consoleTickMsg(consoleClock))
	assert.Len(t, m.slots, 4, "the freed place serves the history panel on screen")
	assert.True(t, m.observation(panelKey{"demo", panelHistory}).pending)
	assert.Equal(t, stuck, status.slot, "and the status is not asked again")

	// When the abandoned read does return, it is recorded and counted once.
	m.Update(panelMsg{slot: stuck, key: panelKey{"demo", panelOverview}, gen: m.gen,
		value: ops.Status{Product: "demo", InstallationID: "inst_demo"}, at: consoleClock})
	assert.Len(t, m.slots, 4)
	assert.False(t, status.pending)
}

// TestAReadThatNeverReturnsIsGivenUpOnByTheClock is decision 23's timer: the
// read is started with an expiry beside it, the expiry arrives while the read
// is still out, and the screen says the read failed. In a bubble, so the clock is the production one and no
// test time passes.
func TestAReadThatNeverReturnsIsGivenUpOnByTheClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newTestConsole(t, 120, 30, nil)
		never := make(chan struct{})
		defer close(never)
		m.reads.Inventory = func(context.Context) ([]ops.InstallationEntry, error) {
			<-never
			return nil, nil
		}

		start := time.Now()
		batch, ok := m.readInventory()().(tea.BatchMsg)
		require.True(t, ok)
		got := make(chan tea.Msg, len(batch))
		for _, cmd := range batch {
			go func() { got <- cmd() }()
		}
		expired := <-got
		assert.Equal(t, slotExpiredMsg(m.inventory.slot), expired)
		assert.Equal(t, consoleTimeout+consoleGrace, time.Since(start))

		// Given up on, it says so rather than "reading…" for the rest
		// of the session, and is still never asked twice.
		m.Update(expired)
		assert.Contains(t, shown(m), "no answer in 20s")
		assert.True(t, m.inventory.pending)
	})
}

// A timeout is a failed read (§5.4), even when the report comes back: status
// records an unreachable runtime as one of its problems and returns no error.
// What was last read stays, marked stale.
func TestAReportThatCameBackAfterItsDeadlineIsAFailedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newTestConsole(t, 120, 30, nil)
		listed(m, entries("demo"), nil)
		answer(m, panelOverview, ops.Status{Product: "demo", InstallationID: "inst_good"}, nil)
		m.reads.Status = func(ctx context.Context, product string) (ops.Status, error) {
			<-ctx.Done()
			return ops.Status{Product: product, InstallationID: "inst_late", Problems: []string{ctx.Err().Error()}}, nil
		}

		batch, ok := m.readPanel(panelOverview)().(tea.BatchMsg)
		require.True(t, ok)
		msg, ok := batch[0]().(panelMsg)
		require.True(t, ok)
		assert.ErrorIs(t, msg.err, context.DeadlineExceeded)
		m.Update(msg)
		assert.Contains(t, shown(m), "inst_good")
		assert.Contains(t, shown(m), "stale: context deadline exceeded")
	})
}

func TestAPanelShowsWhatTheCommandShows(t *testing.T) {
	th := theme.New(false, true)
	m := newTestConsole(t, 120, 40, th)
	listed(m, entries("demo"), nil)
	status := ops.Status{
		Product: "demo", InstallationID: "inst_demo", Mode: "sandbox",
		CurrentRelease: &domain.ReleaseRecord{Name: "demo", Version: domain.MustParseVersion("2.4.0")},
		Problems:       []string{"the health check for web failed"},
	}
	answer(m, panelOverview, status, nil)

	// The registered view, drawn at the pane's width: what `morzer status`
	// prints on a terminal that wide.
	buf := &sizedBuffer{width: 120 - consoleList - 3}
	require.NoError(t, ui.Render(buf, ui.ModeRich, th, status))
	s := shown(m)
	for _, line := range strings.Split(ansi.Strip(buf.String()), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			assert.Contains(t, s, line)
		}
	}
	assertFits(t, m)
}

// TestANarrowPaneIsDrawnForItsWidth is decision 20 where it shows: a report
// wider than the pane is laid out for the pane, as the command lays it out on a
// terminal that wide, rather than for a default width and cut off.
func TestANarrowPaneIsDrawnForItsWidth(t *testing.T) {
	th := theme.New(false, true)
	m := newTestConsole(t, 64, 40, th)
	listed(m, entries("demo"), nil)
	m.key("enter")
	status := ops.Status{Product: "demo", InstallationID: "inst_demo",
		Problems: []string{strings.Repeat("the health check for web failed again ", 4)}}
	answer(m, panelOverview, status, nil)

	buf := &sizedBuffer{width: 64}
	require.NoError(t, ui.Render(buf, ui.ModeRich, th, status))
	s := shown(m)
	for _, line := range strings.Split(ansi.Strip(buf.String()), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			assert.Contains(t, s, line)
		}
	}
	rows := strings.Split(s, "\n")
	assert.NotContains(t, strings.Join(rows[:len(rows)-1], "\n"), "…", "nothing in the panel was cut to fit")
}

func TestTheKeysMoveFocusAndPanelsAndTheLayoutFitsTheTerminal(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	listed(m, entries("demo", "wiki"), nil)

	m.key("2")
	assert.Equal(t, panelReleases, m.panel)
	m.key("tab")
	assert.True(t, m.panelFoc)
	m.key("j")
	assert.Equal(t, "demo", m.selected, "with the panel focused, j scrolls rather than selects")
	m.key("esc")
	m.key("j")
	assert.Equal(t, "demo", m.selected, "moving the cursor selects nothing; Enter does")
	m.key("enter")
	assert.Equal(t, "wiki", m.selected)
	assert.False(t, m.panelFoc, "on a wide terminal the list keeps the focus")
	m.key("?")
	assert.Contains(t, shown(m), "KEYS")
	m.key("esc")
	assert.NotContains(t, shown(m), "KEYS")
	assertFits(t, m)

	// Narrow: one pane at a time, Enter opens it and Esc comes back.
	n := newTestConsole(t, 80, 24, nil)
	listed(n, entries("demo", "wiki"), nil)
	assert.Contains(t, shown(n), "INSTALLATIONS")
	n.key("j")
	assert.Equal(t, "demo", n.selected, "moving the cursor on a narrow terminal selects nothing")
	n.key("enter")
	assert.Equal(t, "wiki", n.selected)
	assert.NotContains(t, shown(n), "INSTALLATIONS")
	n.key("esc")
	assert.Contains(t, shown(n), "INSTALLATIONS")
	assertFits(t, n)

	small := newTestConsole(t, 59, 15, nil)
	assert.Contains(t, shown(small), "the console needs 60x16; this terminal is 59x15")

	// The ASCII theme and a wide rune in a report.
	a := newTestConsole(t, 100, 20, theme.New(false, false))
	listed(a, []ops.InstallationEntry{{Product: "demo"}, {Product: "wiki", Problem: "x"}}, nil)
	answer(a, panelOverview, nil, errors.New("状態を読めません: "+strings.Repeat("長い", 60)))
	assert.NotContains(t, a.View().Content, "✗")
	assertFits(t, a)
}

func TestAReportCannotDriveTheTerminal(t *testing.T) {
	in := "ok \x1b[31mred\x1b[0m\x1b[2J\x1b]0;owned\x07\x1b[10;10H\x1bP+q\x1b\\\u009b2J\x07\x08\r done\n\tnext"
	assert.Equal(t, "ok \x1b[31mred\x1b[0m done\n\tnext", clean(in))
	// A colour sequence carrying a control is not colour, and nor is a
	// private sequence that happens to end in m.
	assert.Equal(t, "amb", clean("a\x1b[31\rmb"))
	assert.Equal(t, "amb", clean("a\x1b[3\x1b[2Jmb"))
	assert.Equal(t, "ab", clean("a\x1b[>4;2mb"))

	m := newTestConsole(t, 120, 30, theme.New(true, true))
	listed(m, entries("demo"), nil)
	m.key("4")
	answer(m, panelHistory, ops.History{Total: 1, Operations: []domain.OperationRecord{
		{ID: "op_\x1b[2J\x1b]0;owned\x07x", Type: domain.OpTypeApply},
	}}, nil)
	v := m.View().Content
	assert.NotContains(t, v, "\x1b[2J")
	assert.NotContains(t, v, "\x1b]0;")
	assert.Contains(t, ansi.Strip(v), "op_x")
}

func TestALongHistoryIsCutAndSaysHowLong(t *testing.T) {
	m := newTestConsole(t, 120, 40, nil)
	listed(m, entries("demo"), nil)
	m.key("4")
	ops20 := make([]domain.OperationRecord, 20)
	for i := range ops20 {
		ops20[i] = domain.OperationRecord{ID: fmt.Sprintf("op_%02d", i), Type: domain.OpTypeApply}
	}
	answer(m, panelHistory, ops.History{Total: 143, Operations: ops20}, nil)
	assert.Contains(t, shown(m), "20 of 143 operations")
	assertFits(t, m)
}

// TestTheConsoleRunsAsAProgram is the model under Bubble Tea itself: Init
// reads the inventory, the first installation is selected and read, and q
// ends the program.
func TestTheConsoleRunsAsAProgram(t *testing.T) {
	reads := fakeReads()
	reads.Inventory = func(context.Context) ([]ops.InstallationEntry, error) { return entries("demo", "wiki"), nil }
	m := newConsoleModel(context.Background(), ConsoleOptions{Theme: theme.New(false, true), Reads: reads})
	tm := teatest.NewTestModel(t, m, teatest.WithInitialTermSize(120, 40))

	teatest.WaitFor(t, tm.Output(), func(b []byte) bool {
		return strings.Contains(string(b), "inst_demo")
	}, teatest.WithDuration(5*time.Second))
	tm.Send(tea.KeyPressMsg{Code: 'q', Text: "q"})
	tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))
}

// A read started for an installation that is then removed and initialised
// again under the same name belongs to the old one: when it lands it is
// discarded, the panel is not asked a second time meanwhile, and the new
// installation's report opens at its top.
func TestAReadForTheReplacedInstallationIsDiscarded(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelOverview, ops.Status{Product: "demo", InstallationID: "inst_old"}, nil)
	m.key("4")
	answer(m, panelHistory, ops.History{Total: 3, Operations: []domain.OperationRecord{
		{ID: "op_1"}, {ID: "op_2"}, {ID: "op_3"},
	}}, nil)
	m.key("r")
	history := m.observation(panelKey{"demo", panelHistory})
	require.True(t, history.pending)
	oldGen, oldSlot := m.gen, history.slot
	m.key("tab")
	m.key("j")
	require.Equal(t, 1, m.scroll)

	answer(m, panelOverview, ops.Status{Product: "demo", InstallationID: "inst_new"}, nil)
	assert.Equal(t, 0, m.scroll, "the new installation's report opens at its top")
	m.Update(consoleTickMsg(consoleClock))
	assert.Equal(t, oldSlot, m.observation(panelKey{"demo", panelHistory}).slot,
		"the history panel is asked again while the old read is out")

	m.Update(panelMsg{slot: oldSlot, key: panelKey{"demo", panelHistory}, gen: oldGen,
		value: ops.History{Total: 1, Operations: []domain.OperationRecord{{ID: "op_late"}}}, at: consoleClock})
	assert.NotContains(t, shown(m), "op_late")
}

// The pane j and k move is marked, and not by colour alone (§5.6).
func TestTheFocusedPaneIsMarked(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	listed(m, entries("demo"), nil)
	headings := func() string { return strings.Split(shown(m), "\n")[1] }
	assert.Contains(t, headings(), "▸ INSTALLATIONS")
	assert.NotContains(t, headings(), "▸ demo")
	m.key("tab")
	assert.NotContains(t, headings(), "▸ INSTALLATIONS")
	assert.Contains(t, headings(), "▸ demo")
}

// A narrow terminal shows the pane the keys move, whichever width focus was
// given at.
func TestAResizeShowsThePaneTheKeysMove(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	listed(m, entries("demo", "wiki"), nil)
	m.key("tab")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	assert.Contains(t, strings.Split(shown(m), "\n")[1], "▸ demo")

	m.key("esc")
	assert.Contains(t, strings.Split(shown(m), "\n")[1], "▸ INSTALLATIONS")
	m.key("j")
	assert.Equal(t, 1, m.cursor)
}

// A refresh of the list keeps the cursor on its installation, not on the one
// shown, and keeps it in the list when that installation is gone.
func TestARefreshKeepsTheCursorWhereItWas(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	listed(m, entries("alpha", "beta", "gamma"), nil)
	m.key("j")
	listed(m, entries("alpha", "beta", "gamma"), nil)
	assert.Equal(t, 1, m.cursor)
	listed(m, entries("zeta", "alpha", "beta"), nil)
	assert.Equal(t, 2, m.cursor)
	listed(m, entries("alpha"), nil)
	assert.Equal(t, 0, m.cursor)
	assert.Equal(t, "alpha", m.selected)
}

func manyEntries(n int) []ops.InstallationEntry {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("p%02d", i+1)
	}
	return entries(names...)
}

// A list longer than its pane shows a window that follows the cursor, so the
// installation Enter opens is the one on screen, in either layout.
func TestTheCursorIsAlwaysOnScreen(t *testing.T) {
	m := newTestConsole(t, 120, 16, nil)
	listed(m, manyEntries(20), nil)
	for range 19 {
		m.key("j")
	}
	assert.Contains(t, shown(m), "▸ p20")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
	assert.Contains(t, shown(m), "▸ p20")
	for range 19 {
		m.key("k")
	}
	assert.Contains(t, shown(m), "▸ p01")
	assertFits(t, m)
}

// A failed refresh of the list is said whatever the list holds: nothing, or
// more than the pane has room for.
func TestAFailedListingIsSaidWhateverTheListHolds(t *testing.T) {
	m := newTestConsole(t, 120, 16, nil)
	listed(m, nil, nil)
	listed(m, nil, errors.New("permission denied"))
	assert.Contains(t, shown(m), "stale: permission denied")

	m = newTestConsole(t, 120, 16, nil)
	listed(m, manyEntries(20), nil)
	listed(m, nil, errors.New("permission denied"))
	assert.Contains(t, shown(m), "stale: permission denied")
}

// An error is drawn on its row: a line break or a tab in it would split the
// pane across the other pane's rows.
func TestAnErrorOverSeveralLinesStaysOnItsRow(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelOverview, nil, errors.New("first line\nsecond line"))
	assertFits(t, m)
	assert.Contains(t, shown(m), "first line second line")
}

// shownAsTheCommand asserts every line the registered view draws for report at
// width is on the console's screen: what the command prints on a terminal that
// wide (T06).
func shownAsTheCommand(t *testing.T, m *consoleModel, th *theme.Theme, width int, report any) {
	t.Helper()
	buf := &sizedBuffer{width: width}
	require.NoError(t, ui.Render(buf, ui.ModeRich, th, report))
	require.NotEmpty(t, strings.TrimSpace(buf.String()), "%T draws nothing, so nothing is compared", report)
	s := shown(m)
	for _, line := range strings.Split(ansi.Strip(buf.String()), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			assert.Contains(t, s, line, "%T", report)
		}
	}
}

func TestEveryP2PanelShowsWhatItsCommandShows(t *testing.T) {
	th := theme.New(false, true)
	const width = 160 - consoleList - 3
	m := newTestConsole(t, 160, 60, th)
	listed(m, entries("demo"), nil)

	services := []ports.ServiceState{
		{Name: "app", Container: "demo-app-1", State: "running", Health: "unhealthy", Image: "registry.example/demo/app:2.4.0"},
		{Name: "db", Container: "demo-db-1", State: "exited", Status: "Exited (1) 3 minutes ago"},
	}
	m.key("5")
	answer(m, panelServices, services, nil)
	shownAsTheCommand(t, m, th, width, services)

	doctor := ops.DoctorReport{
		Results: []events.CheckResult{
			{ID: "runtime.services", Category: "runtime", Description: "services are running",
				Status: events.CheckFail, Message: "db is not running", Remedy: "morzer start"},
			{ID: "config.drift", Category: "config", Description: "configuration matches the release",
				Status: events.CheckWarn, Message: "application.yaml differs"},
		},
		Worst:  events.CheckFail,
		NotRun: []string{"release.update-available", "manager.version"},
	}
	doctor.Summary.Fail, doctor.Summary.Warn = 1, 1
	m.key("7")
	m.key("r")
	answer(m, panelDoctor, doctor, nil)
	shownAsTheCommand(t, m, th, width, doctor)
	assert.Contains(t, shown(m), "not run here: release.update-available, manager.version; `morzer doctor` runs them")

	config := ConsoleConfig{
		Parameters: ops.ConfigReport{Parameters: []ops.ConfigEntry{{Name: "log_level", Value: "debug", Source: "set"}}},
		Settings:   ops.SettingsReport{Settings: []ops.SettingEntry{{Name: "update.channel", Value: "stable"}}},
		Drift: ops.ConfigDiffReport{Release: "2.4.0", Targets: 1, Redacted: true, Drift: []ops.TargetDiff{
			{Target: "/etc/demo/application.yaml", Diff: "--- a\n+++ b\n-level: info\n+level: debug\n"},
		}},
	}
	m.key("8")
	answer(m, panelConfig, config, nil)
	for _, report := range []any{config.Drift, config.Parameters, config.Settings} {
		shownAsTheCommand(t, m, th, width, report)
	}
	s := shown(m)
	drift, parameter := strings.Index(s, "+level: debug"), strings.Index(s, "log_level")
	require.True(t, drift >= 0 && parameter >= 0)
	assert.Less(t, drift, parameter, "the drift, which is the finding, comes first")

	sync := ops.SyncStatusReport{Enabled: true, Target: "s3://acme-state/demo", Interval: "15m0s",
		LastReached: domain.NewTime(consoleClock)}
	m.key("9")
	answer(m, panelSync, sync, nil)
	shownAsTheCommand(t, m, th, width, sync)
	assert.Contains(t, shown(m), "target:      s3://acme-state/demo", "as `sync status` prints it")

	// A log is shown as `logs` prints it, less what could drive the
	// terminal (T09).
	m.key("6")
	m.key("r")
	answer(m, panelLogs, "app-1  | started\x1b]0;owned\x07\nbatch-1  | \x1b[2Jdone\n", nil)
	s = shown(m)
	assert.Contains(t, s, "app-1  | started")
	assert.Contains(t, s, "batch-1  | done")
	assert.NotContains(t, m.View().Content, "\x1b]0;")
	assert.NotContains(t, m.View().Content, "\x1b[2J")
	assert.True(t, m.View().AltScreen, "the console draws on the alternate screen")
	assertFits(t, m)

	answer(m, panelLogs, "", nil)
	assert.Contains(t, shown(m), "no lines in the log", "an empty log is not an unread one")
}

// TestDoctorAndTheLogsRunOnlyWhenAskedFor is T11, and decision 15 for the
// fleet: opening the panel, the ticks and a selection never run them; r with
// the panel shown does, once.
func TestDoctorAndTheLogsRunOnlyWhenAskedFor(t *testing.T) {
	for _, tc := range []struct {
		key   string
		kind  panelKind
		says  string
		value any
	}{
		{"7", panelDoctor, "not run: r runs doctor here", ops.DoctorReport{}},
		{"6", panelLogs, "not read: r reads the end of each service's log", "app | ready"},
		{"0", panelFleet, "not read: r reads the fleet's rows off this installation's targets", ops.FleetReport{}},
	} {
		t.Run(panelNames[tc.kind], func(t *testing.T) {
			m := newTestConsole(t, 120, 40, nil)
			listed(m, entries("demo", "wiki"), nil)
			m.key(tc.key)
			o := func() *observation { return m.peek(panelKey{m.selected, tc.kind}) }
			for range 3 {
				m.Update(consoleTickMsg(consoleClock))
			}
			m.key("j")
			m.key("enter")
			m.key("k")
			m.key("enter")
			assert.True(t, o().tried.IsZero(), "it ran before it was asked for")
			assert.Contains(t, shown(m), tc.says)

			m.key("r")
			require.True(t, o().pending, "r with the panel shown runs it")
			answer(m, tc.kind, tc.value, nil)
			asked := o().tried
			for range 3 {
				m.Update(consoleTickMsg(consoleClock.Add(time.Hour)))
			}
			assert.False(t, o().pending, "a tick ran it again")
			assert.Equal(t, asked, o().tried)
		})
	}

	// A bundle's own checks may take minutes, so doctor's read is given
	// longer than a local read is, and the fleet, which reads every row on
	// every target, is given two minutes.
	for kind, bound := range map[panelKind]time.Duration{panelDoctor: consoleDoctor, panelFleet: consoleFleet, panelLogs: consoleTimeout} {
		t.Run(panelNames[kind]+" bound", func(t *testing.T) {
			b := newTestConsole(t, 120, 40, nil)
			listed(b, entries("demo"), nil)
			b.key(fmt.Sprint((int(kind) + 1) % 10))
			b.key("r")
			assert.Equal(t, bound, b.peek(panelKey{"demo", kind}).bound)
		})
	}
}

// Ten tabs do not fit a narrow pane on one row; none is cut off.
func TestEveryTabIsOnScreenAtTheNarrowestWidth(t *testing.T) {
	m := newTestConsole(t, consoleMinW, consoleMinH, nil)
	listed(m, entries("demo"), nil)
	m.key("enter")
	s := shown(m)
	for i, name := range panelNames {
		assert.Regexp(t, fmt.Sprintf(`(?m)(^|[\s[])%d %s`, (i+1)%10, name), s)
	}
	assertFits(t, m)
}

// Each P2 panel is read through its own read function, for the installation
// shown, and nothing else answers for it.
func TestEachP2PanelIsReadThroughItsOwnRead(t *testing.T) {
	m := newTestConsole(t, 120, 40, nil)
	listed(m, entries("demo"), nil)
	asked := map[panelKind]string{}
	m.reads.Services = func(_ context.Context, p string) ([]ports.ServiceState, error) {
		asked[panelServices] = p
		return []ports.ServiceState{{Name: "app"}}, nil
	}
	m.reads.Logs = func(_ context.Context, p string) (string, error) {
		asked[panelLogs] = p
		return "app-1  | up", nil
	}
	m.reads.Doctor = func(_ context.Context, p string) (ops.DoctorReport, error) {
		asked[panelDoctor] = p
		return ops.DoctorReport{NotRun: []string{"manager.version"}}, nil
	}
	m.reads.Config = func(_ context.Context, p string) (ConsoleConfig, error) {
		asked[panelConfig] = p
		return ConsoleConfig{Drift: ops.ConfigDiffReport{Release: "2.4.0"}}, nil
	}
	m.reads.Sync = func(_ context.Context, p string) (ops.SyncStatusReport, error) {
		asked[panelSync] = p
		return ops.SyncStatusReport{Target: "s3://acme-state/demo"}, nil
	}
	want := map[panelKind]any{
		panelServices: []ports.ServiceState{{Name: "app"}},
		panelLogs:     "app-1  | up",
		panelDoctor:   ops.DoctorReport{NotRun: []string{"manager.version"}},
		panelConfig:   ConsoleConfig{Drift: ops.ConfigDiffReport{Release: "2.4.0"}},
		panelSync:     ops.SyncStatusReport{Target: "s3://acme-state/demo"},
	}
	for kind, value := range want {
		batch, ok := m.readPanel(kind)().(tea.BatchMsg)
		require.True(t, ok)
		msg, ok := batch[0]().(panelMsg)
		require.True(t, ok)
		require.NoError(t, msg.err)
		assert.Equal(t, value, msg.value, panelNames[kind])
		assert.Equal(t, "demo", asked[kind], panelNames[kind])
		m.Update(msg)
	}
}

// Doctor's read is given its own bound, by the clock as well as on the
// observation: its context's deadline, and the expiry that gives back its
// place, both come consoleDoctor after it starts (and ten seconds after that).
func TestDoctorsReadRunsAgainstItsOwnBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newTestConsole(t, 120, 30, nil)
		listed(m, entries("demo"), nil)
		never := make(chan struct{})
		defer close(never)
		deadline := make(chan time.Time, 1)
		m.reads.Doctor = func(ctx context.Context, _ string) (ops.DoctorReport, error) {
			at, _ := ctx.Deadline()
			deadline <- at
			<-never
			return ops.DoctorReport{}, nil
		}

		start := time.Now()
		batch, ok := m.readPanel(panelDoctor)().(tea.BatchMsg)
		require.True(t, ok)
		got := make(chan tea.Msg, len(batch))
		for _, cmd := range batch {
			go func() { got <- cmd() }()
		}
		assert.Equal(t, consoleDoctor, (<-deadline).Sub(start))
		expired := <-got
		assert.Equal(t, consoleDoctor+consoleGrace, time.Since(start))
		m.panel = panelDoctor
		m.Update(expired)
		assert.Contains(t, shown(m), fmt.Sprintf("no answer in %s", consoleDoctor+consoleGrace))
	})
}

// The panel shown is marked among the tabs, and not by colour alone (§5.6):
// with colour off, a highlighted tab reads as every other.
func TestTheTabShownIsMarkedWithoutColour(t *testing.T) {
	m := newTestConsole(t, 120, 30, theme.New(false, false))
	listed(m, entries("demo"), nil)
	m.key("7")
	s := m.View().Content
	assert.Contains(t, s, "[7 Doctor]")
	assert.NotContains(t, s, "[1 Overview]")
}

// A bundle's own checks may take five minutes together, on top of the probes
// doctor makes itself; a doctor that takes that long is not a failed read.
func TestDoctorIsGivenTheTimeABundlesChecksMayTake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newTestConsole(t, 120, 30, nil)
		listed(m, entries("demo"), nil)
		m.reads.Doctor = func(ctx context.Context, _ string) (ops.DoctorReport, error) {
			select {
			case <-time.After(domain.MaxPreflightTotal + time.Minute):
				return ops.DoctorReport{Worst: events.CheckOK}, nil
			case <-ctx.Done():
				return ops.DoctorReport{}, ctx.Err()
			}
		}
		batch, ok := m.readPanel(panelDoctor)().(tea.BatchMsg)
		require.True(t, ok)
		msg, ok := batch[0]().(panelMsg)
		require.True(t, ok)
		assert.NoError(t, msg.err)
	})
}

// On request means r with the panel shown (§5.4): not with the list in its
// place on a narrow terminal, nor under the help.
func TestRRunsDoctorOnlyWithItsPanelShown(t *testing.T) {
	doctor := func(m *consoleModel) *observation { return m.peek(panelKey{"demo", panelDoctor}) }

	narrow := newTestConsole(t, 80, 24, nil)
	listed(narrow, entries("demo"), nil)
	narrow.key("enter")
	narrow.key("7")
	narrow.key("esc")
	require.NotContains(t, shown(narrow), "not run: r runs doctor here")
	narrow.key("r")
	assert.False(t, doctor(narrow).pending, "r ran doctor with the list shown")

	wide := newTestConsole(t, 120, 30, nil)
	listed(wide, entries("demo"), nil)
	wide.key("7")
	wide.key("?")
	wide.key("r")
	assert.False(t, doctor(wide).pending, "r ran doctor under the help")
	wide.key("?")
	wide.key("r")
	assert.True(t, doctor(wide).pending, "r with the panel shown runs it")
}

// A read still out when its installation is replaced keeps the bound it was
// given, so giving up on it says how long it had.
func TestAReplacedInstallationsReadKeepsItsBound(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelOverview, ops.Status{Product: "demo", InstallationID: "inst_old"}, nil)
	m.key("7")
	m.key("r")
	slot := m.peek(panelKey{"demo", panelDoctor}).slot

	answer(m, panelOverview, ops.Status{Product: "demo", InstallationID: "inst_new"}, nil)
	m.Update(slotExpiredMsg(slot))
	o := m.peek(panelKey{"demo", panelDoctor})
	require.True(t, o.pending)
	assert.EqualError(t, o.err, fmt.Sprintf("no answer in %s", consoleDoctor+consoleGrace))
}

// `config diff` says beneath its diffs, on stderr, whether anything drifted and
// why a diff's lines are not shown; the panel says it too, or a clean
// comparison and a withheld one would both read as an empty section.
func TestTheConfigurationPanelSaysWhatConfigDiffSays(t *testing.T) {
	m := newTestConsole(t, 160, 60, nil)
	listed(m, entries("demo"), nil)
	m.key("8")
	for _, drift := range []ops.ConfigDiffReport{
		{Release: "2.4.0", Targets: 2, Redacted: true, ServicesCompared: true},
		{Release: "2.4.0", Targets: 1, ServicesCompared: true,
			Drift: []ops.TargetDiff{{Target: "/etc/demo/application.yaml"}}},
	} {
		answer(m, panelConfig, ConsoleConfig{Drift: drift}, nil)
		s := shown(m)
		for _, line := range strings.Split(drift.Summary(), "\n") {
			assert.Contains(t, s, line)
		}
	}
}

// A request cancelled by choosing another installation is not a read still
// out: back on the first, doctor says it has not run, not `reading…`.
func TestACancelledRequestLeavesThePanelUnread(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	listed(m, entries("demo", "wiki"), nil)
	m.key("7")
	m.key("r")
	o := m.peek(panelKey{"demo", panelDoctor})
	slot, gen := o.slot, m.gen
	m.key("j")
	m.key("enter")
	m.Update(panelMsg{slot: slot, key: panelKey{"demo", panelDoctor}, gen: gen, err: context.Canceled, at: consoleClock})
	m.key("k")
	m.key("enter")
	require.Equal(t, "demo", m.selected)
	s := shown(m)
	assert.Contains(t, s, "not run: r runs doctor here")
	assert.NotContains(t, s, "reading…")
}

// A terminal too small for the console shows only the size it needs, so the
// panel is not shown and r does not run doctor behind that message.
func TestRRunsDoctorOnlyWhenTheTerminalFits(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	listed(m, entries("demo"), nil)
	m.key("7")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: consoleMinH - 1})
	m.key("r")
	assert.False(t, m.peek(panelKey{"demo", panelDoctor}).pending, "r ran doctor behind the size message")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.key("r")
	assert.True(t, m.peek(panelKey{"demo", panelDoctor}).pending)
}

// A read still out when its installation is replaced keeps its in-flight mark,
// so r cannot start another: the panel says a read is out, and then that it
// was given up on, rather than that doctor has not run.
func TestAReplacedInstallationsRequestShowsItsReadAndItsExpiry(t *testing.T) {
	m := newTestConsole(t, 120, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelOverview, ops.Status{Product: "demo", InstallationID: "inst_old"}, nil)
	m.key("7")
	m.key("r")
	slot := m.peek(panelKey{"demo", panelDoctor}).slot

	answer(m, panelOverview, ops.Status{Product: "demo", InstallationID: "inst_new"}, nil)
	assert.Contains(t, shown(m), "reading…")
	assert.NotContains(t, shown(m), "not run: r runs doctor here")
	m.Update(slotExpiredMsg(slot))
	assert.Contains(t, shown(m), fmt.Sprintf("no answer in %s", consoleDoctor+consoleGrace))
}

// run carries out a command and every command it batches, as Bubble Tea
// would. In a synctest bubble the ticks among them return at once.
func run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	if batch, ok := cmd().(tea.BatchMsg); ok {
		for _, c := range batch {
			run(c)
		}
	}
}

// r on doctor is a request, so the refreshes it also asks for cannot take its
// place among the four; and with every place taken by a read already out, the
// panel says why nothing ran rather than staying silent.
func TestARequestComesBeforeTheRefreshesRAsksFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var asked []string
		doctor := func(_ context.Context, p string) (ops.DoctorReport, error) {
			asked = append(asked, p)
			return ops.DoctorReport{}, nil
		}

		m := newTestConsole(t, 120, 30, nil)
		m.reads.Doctor = doctor
		listed(m, entries("demo"), nil)
		m.key("2")
		m.key("3")
		require.Len(t, m.slots, 3, "the overview, releases and backups are out")
		m.key("7")
		run(m.key("r"))
		assert.Equal(t, []string{"demo"}, asked, "the inventory took doctor's place")

		asked = nil
		full := newTestConsole(t, 120, 30, nil)
		full.reads.Doctor = doctor
		listed(full, entries("demo"), nil)
		full.key("2")
		full.key("3")
		full.readInventory()
		require.Len(t, full.slots, consoleMaxRead)
		full.key("7")
		run(full.key("r"))
		assert.Empty(t, asked)
		assert.Contains(t, shown(full), "4 reads are out; r again once one returns")

		full.Update(inventoryMsg{slot: full.inventory.slot, entries: entries("demo"), at: consoleClock})
		run(full.key("r"))
		assert.Equal(t, []string{"demo"}, asked, "a place came free")
		assert.NotContains(t, shown(full), "reads are out", "the refusal outlived the request that met it")
	})
}
