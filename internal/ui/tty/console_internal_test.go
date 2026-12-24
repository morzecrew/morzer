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
	"github.com/morzecrew/morzer/internal/ui/theme"
	"github.com/morzecrew/morzer/internal/ui/uitest"
)

// RFC 0073 §6's model tests, carried over to RFC 0083's shell: what is read,
// when, how often and how a failure is said hold as they did; what draws them
// is the table, the operations pane and the preview.

func TestTheTableTellsEveryKindOfInstallationApart(t *testing.T) {
	// Narrower than the rail needs, so each name on screen is the table's.
	m := newTestConsole(t, 100, 30, nil)
	assert.Contains(t, shown(m), "reading…")

	listed(m, []ops.InstallationEntry{
		{Product: "demo"},
		{Product: "wiki", Problem: "installation state is from a newer morzer"},
		{Product: "odd", Skipped: true},
		{Product: "parked", Stopped: &domain.Stop{}},
	}, nil)
	machine(m, panelSummaries, map[string]ops.Summary{"demo": {Product: "demo"}, "parked": {Product: "parked", Stopped: &domain.Stop{}}}, nil)

	s := shown(m)
	var order []int
	for _, r := range []struct{ mark, name, says string }{
		{"✗", "wiki", "unreadable: installation state is from a newer morzer"},
		{"!", "odd", "skipped: not read as an installation"},
		{"✓", "demo", ""},
		{"·", "parked", "stopped"},
	} {
		order = append(order, strings.Index(s, r.mark+"  "+r.name))
		t.Run(r.name, func(t *testing.T) {
			assert.Contains(t, s, r.mark+"  "+r.name)
			m.nav.list(int(viewOverview)).key = r.name
			assert.Contains(t, previewText(m), r.says, "its detail says why")
		})
	}
	assert.IsIncreasing(t, order, "attention sorts first, a stopped installation last")
	m.nav.list(int(viewOverview)).key = ""
	assert.Empty(t, m.selected, "of several, every installation is the scope")
	first, _ := m.currentRow(int(viewOverview))
	assert.Equal(t, "wiki", first.product, "the cursor starts on the first row when none was named")
	assertFits(t, m)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	assertFits(t, m)

	broken := newTestConsole(t, 140, 30, nil)
	listed(broken, nil, errors.New("permission denied reading /etc"))
	s = shown(broken)
	assert.Contains(t, s, "can't read this machine's installations  permission denied reading /etc")
	assert.NotContains(t, s, "No installation on this machine yet", "unreadable is not empty")
}

// T2a: a machine with no installation opens on the screen that names `morzer
// init`, with nothing to switch between.
func TestAMachineWithNoInstallationNamesInit(t *testing.T) {
	m := newTestConsole(t, 120, 24, nil)
	m.host = []string{"new-host", "ubuntu 24.04", "0.26.0"}
	listed(m, nil, nil)
	s := shown(m)
	assert.Contains(t, columnText(m, paneRail), "new-host")
	assert.Contains(t, s, "`morzer init` sets one up")
	assert.NotContains(t, s, "Overview", "no places before there is anything to go to")
	assert.NotContains(t, s, "✗")
	assertFits(t, m)

	m.key("2")
	assert.NotContains(t, shown(m), "`morzer init` sets one up", "another view says what it has")
}

// T11's last clause: a read that fails keeps what it read, and says in each
// place it shows that the read is not current.
func TestAFailedStatusReadKeepsTheLastOneAndSaysItIsNotCurrent(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)

	answer(m, panelStatus, nil, errors.New("cannot connect to the Docker daemon"))
	s := shown(m)
	assert.Contains(t, s, "could not read: cannot connect to the Docker daemon")
	assert.Contains(t, s, "can't read demo  cannot connect to the Docker daemon   nothing was read before it")
	assert.Equal(t, rowStatus, m.overviewRow(), "the Overview opens on it")
	assert.Equal(t, []string{"Run doctor  d", "Read again  r"}, buttonsOf(m), "what may say why is a key away")
	assert.Contains(t, s, "Doctor", "and so is its row")

	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0")}, nil)
	s = shown(m)
	assert.Contains(t, s, "1.2.0")
	assert.NotContains(t, s, "as of", "a read on schedule says no time")
	assert.NotContains(t, s, "not current")

	answer(m, panelStatus, nil, errors.New("cannot connect to the Docker daemon"))
	s = shown(m)
	assert.Contains(t, s, "1.2.0", "the last good reading stays on screen")
	assert.Contains(t, s, "can't read demo  cannot connect to the Docker daemon")
	assert.Contains(t, s, "as of 12:31:08 · not current")
	assert.Contains(t, s, "showing what was read at 12:31:08")

	// The inventory read never touches the runtime, so it is unaffected.
	assert.NoError(t, m.inventory.err)
}

// A failed read's hint is printed where the read is shown.
func TestAFailedReadSaysWhyWhereItIsShown(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, nil, domain.Usage("permission denied on /var/run/docker.sock").
		WithHint("add this user to the docker group, or run as root"))
	assert.Contains(t, shown(m), "add this user to the docker group, or run as root")
}

func TestALateReadForTheLastInstallationNeverReplacesTheCurrentOne(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("alpha", "beta"), nil)
	m.goScope("alpha")
	require.Equal(t, "alpha", m.selected)

	// alpha's read was started by the choice; beta is chosen before it
	// returns, and beta's own read answers first.
	alphaRead := m.observation(panelKey{"alpha", panelStatus})
	require.True(t, alphaRead.pending)
	lateGen := m.gen
	m.goScope("beta")
	require.Equal(t, "beta", m.selected, "the scope is the rail's choice")
	answer(m, panelStatus, ops.Status{Product: "beta", InstallationID: "inst_beta"}, nil)

	m.Update(panelMsg{slot: alphaRead.slot, key: panelKey{"alpha", panelStatus}, gen: lateGen,
		value: ops.Status{Product: "alpha", InstallationID: "inst_alpha"}, at: consoleClock})

	s := shown(m)
	assert.NotContains(t, s, "inst_alpha")
	st, _ := m.status()
	assert.Equal(t, "inst_beta", st.InstallationID)
	assert.False(t, alphaRead.pending, "the late read gave its slot back")
	assert.Nil(t, alphaRead.value, "a read for an installation no longer selected is discarded")
}

func TestAnotherInstallationUnderTheSameNameDropsWhatWasRead(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_old"}, nil)
	m.nav.list(overviewList).key = rowSync
	answer(m, panelSync, ops.SyncStatusReport{Enabled: true, Target: "old-target"}, nil)
	require.Contains(t, shown(m), "old-target")

	// The status is read on every tick whichever tab is shown.
	require.NotNil(t, m.readPanel(panelStatus))
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_new"}, nil)
	assert.NotContains(t, shown(m), "old-target", "the sync read belonged to the installation that was removed")
	_, kept := m.panels[panelKey{"demo", panelSync}]
	assert.False(t, kept, "drawing the screen stored nothing")
	m.nav.list(overviewList).key = rowAbout
	assert.Contains(t, shown(m), "inst_new")
}

func TestASlowReadIsNeverAskedTwiceAndAtMostFourRun(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	status := m.observation(panelKey{"demo", panelStatus})
	require.True(t, status.pending)
	before := len(m.slots)
	require.Equal(t, 3, before, "the rows, the journal and the selected status; its sync waits")

	for range 3 {
		m.Update(consoleTickMsg(consoleClock))
	}
	assert.Len(t, m.slots, before, "ticks while the reads are out start nothing")
	m.key("r")
	assert.Len(t, m.slots, before+1, "r reads the inventory again, and nothing still out")

	m.key("7")
	assert.Equal(t, viewConfig, m.nav.view)
	assert.Len(t, m.slots, 4, "a fifth read waits")
	assert.False(t, m.observation(panelKey{"demo", panelConfig}).pending)

	// The status read never returns. Past its deadline and the grace it
	// gives back its place, and nothing asks the runtime a second time.
	stuck := status.slot
	m.Update(slotExpiredMsg(stuck))
	assert.Len(t, m.slots, 3)
	assert.True(t, status.pending, "the preview still waits for its own read")
	m.Update(consoleTickMsg(consoleClock))
	assert.Len(t, m.slots, 4, "the freed place serves the place on screen")
	assert.True(t, m.observation(panelKey{"demo", panelConfig}).pending)
	assert.Equal(t, stuck, status.slot, "and the status is not asked again")

	// When the abandoned read does return, it is recorded and counted once.
	m.Update(panelMsg{slot: stuck, key: panelKey{"demo", panelStatus}, gen: m.gen,
		value: ops.Status{Product: "demo", InstallationID: "inst_demo"}, at: consoleClock})
	assert.Len(t, m.slots, 4)
	assert.False(t, status.pending)
}

// TestAReadThatNeverReturnsIsGivenUpOnByTheClock is decision 23's timer: the
// read is started with an expiry beside it, the expiry arrives while the read
// is still out, and the screen says the read failed. In a bubble, so the
// clock is the production one and no test time passes.
func TestAReadThatNeverReturnsIsGivenUpOnByTheClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newTestConsole(t, 140, 30, nil)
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
// What was last read stays, marked not current.
func TestAReportThatCameBackAfterItsDeadlineIsAFailedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newTestConsole(t, 140, 30, nil)
		listed(m, entries("demo"), nil)
		answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_good"}, nil)
		m.reads.Status = func(ctx context.Context, product string) (ops.Status, error) {
			<-ctx.Done()
			return ops.Status{Product: product, InstallationID: "inst_late", Problems: []string{ctx.Err().Error()}}, nil
		}

		batch, ok := m.readPanel(panelStatus)().(tea.BatchMsg)
		require.True(t, ok)
		msg, ok := batch[0]().(panelMsg)
		require.True(t, ok)
		assert.ErrorIs(t, msg.err, context.DeadlineExceeded)
		m.Update(msg)
		assert.Contains(t, shown(m), "can't read demo  context deadline exceeded")
		s, _ := m.status()
		assert.Equal(t, "inst_good", s.InstallationID, "what was read before is kept")
	})
}

func TestTheKeysMoveFocusAndViewsAndTheLayoutFitsTheTerminal(t *testing.T) {
	releases := map[string][]ops.ReleaseEntry{
		"demo": {{Version: domain.MustParseVersion("1.0.0"), Current: true}},
		"wiki": {{Version: domain.MustParseVersion("2.0.0"), Current: true}},
	}
	cursor := func(m *consoleModel, v viewKind) string { r, _ := m.currentRow(int(v)); return r.product }

	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo", "wiki"), nil)
	m.key("3")
	assert.Equal(t, viewReleases, m.nav.view)
	machine(m, panelAllReleases, releases, nil)
	m.key("tab")
	assert.Equal(t, panePreview, m.focused())
	m.key("j")
	assert.Equal(t, "demo", cursor(m, viewReleases), "with the preview focused, j scrolls rather than moves")
	m.key("esc")
	assert.Equal(t, paneTable, m.focused())
	m.key("left")
	assert.Equal(t, paneRail, m.focused(), "left of the list are the places")
	m.key("left")
	assert.Equal(t, paneRail, m.focused(), "and nothing left of them")
	m.key("right")
	assert.Equal(t, paneTable, m.focused())
	m.key("right")
	assert.Equal(t, panePreview, m.focused())
	for range len(m.buttons()) + 1 {
		m.key("right")
	}
	assert.Equal(t, len(m.buttons())-1, m.buttonAt(), "never past the last button")
	for range len(m.buttons()) {
		m.key("left")
	}
	assert.Equal(t, paneTable, m.focused(), "left of the first button is the list")
	m.key("1")
	m.key("j")
	assert.Empty(t, m.selected, "the cursor moves without choosing")
	m.key("enter")
	assert.Equal(t, panePreview, m.focused(), "enter goes to the row's buttons")
	m.key("o")
	assert.Equal(t, "wiki", m.selected, "o opens the row's installation")
	m.key("?")
	assert.Contains(t, shown(m), "Keys")
	assert.Contains(t, shown(m), "Between columns")
	m.key("esc")
	assert.NotContains(t, shown(m), "Between columns")
	assertFits(t, m)

	// Narrow: the list alone, Enter opens the detail at full width in its
	// place and Esc comes back.
	n := newTestConsole(t, 80, 24, nil)
	listed(n, entries("demo", "wiki"), nil)
	n.key("3")
	machine(n, panelAllReleases, releases, nil)
	n.key("j")
	assert.Equal(t, "wiki", cursor(n, viewReleases))
	assert.Zero(t, n.layout().places.w, "no places beside a narrow list")
	assert.Equal(t, stripH, n.layout().detail.h, "its detail in a few rows under it")
	n.key("enter")
	assert.Zero(t, n.layout().list.w, "enter opens the detail in the list's place")
	n.key("esc")
	assert.NotZero(t, n.layout().list.w)
	n.key("left")
	assert.NotZero(t, n.layout().places.w, "left opens the places over the list")
	assert.Contains(t, shown(n), "All installations")
	assertFits(t, n)
	n.key("esc")
	assert.Zero(t, n.layout().places.w, "and esc closes them")
	assertFits(t, n)

	small := newTestConsole(t, 59, 15, nil)
	assert.Contains(t, shown(small), "the console needs 60x16; this terminal is 59x15")

	// A wide rune in a report.
	a := newTestConsole(t, 100, 20, theme.New(false, false))
	listed(a, []ops.InstallationEntry{{Product: "demo"}, {Product: "wiki", Problem: "x"}}, nil)
	a.goScope("demo")
	answer(a, panelStatus, nil, errors.New("状態を読めません: "+strings.Repeat("長い", 60)))
	assertFits(t, a)
}

// Spec 0086 row 6: Esc closes what was opened from a row, then goes from the
// buttons to the list, from the list to the places, and to every installation.
func TestEscComesBackOneStepAtATime(t *testing.T) {
	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo", "wiki"), nil)
	m.key("o")
	require.Equal(t, "demo", m.selected)
	assert.Equal(t, viewOverview, m.nav.view)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "web", State: "running", Health: ports.HealthHealthy},
	}}, nil)
	m.key("2")
	assert.Equal(t, viewServices, m.nav.view)
	m.key("enter")
	require.Equal(t, panePreview, m.focused())
	m.key("l")
	require.NotNil(t, m.nav.log)
	assert.Equal(t, "web", m.nav.log.service)
	assert.True(t, m.observation(panelKey{"demo", panelLogs}).pending, "the log is read when asked for")
	assert.Contains(t, shown(m), "web's log")
	m.key("esc")
	assert.Nil(t, m.nav.log)
	assert.Equal(t, viewServices, m.nav.view)
	assert.Equal(t, panePreview, m.focused(), "back on the button it was opened from")
	m.key("esc")
	assert.Equal(t, paneTable, m.focused())
	m.key("esc")
	assert.Equal(t, paneRail, m.focused())
	assert.Equal(t, "demo", m.selected)
	m.key("esc")
	assert.Empty(t, m.selected, "then every installation")
	assert.Equal(t, paneRail, m.focused())
	m.key("esc")
	assert.Empty(t, m.selected, "and no further")

	one := newTestConsole(t, 160, 30, nil)
	listed(one, entries("demo"), nil)
	presses(one, "esc", "esc")
	assert.Empty(t, one.selected, "the only installation too")
}

// Spec 0086 row 5: the places are walked with the arrows, the open one's views
// among them, and each is shown as it is reached.
func TestThePlacesAreWalkedWithTheArrows(t *testing.T) {
	m := newTestConsole(t, 160, 40, nil)
	listed(m, entries("demo", "wiki"), nil)
	m.key("left")
	at := func() string {
		if m.nav.view == viewSetup {
			return "setup"
		}
		return m.selected + "/" + viewNames[m.nav.view]
	}
	var seen []string
	for range 14 {
		seen = append(seen, at())
		m.key("down")
	}
	assert.Equal(t, []string{"/Overview", "/Services", "/Releases", "/Backups", "/Activity",
		"demo/Overview", "demo/Services", "demo/Releases", "demo/Backups", "demo/Activity", "demo/Fleet", "demo/Config",
		"wiki/Overview", "wiki/Services"}, seen)
	assert.Equal(t, paneRail, m.focused(), "the arrows stay on the places")
	m.key("up")
	m.key("up")
	m.key("up")
	assert.Equal(t, "demo/Overview", at(), "up from the open one's first is the one above")
	for range 20 {
		m.key("down")
	}
	assert.Equal(t, viewMorzer, m.nav.view, "morzer is the last")
	m.key("enter")
	assert.Equal(t, paneTable, m.focused(), "enter hands the arrows to the list")
	assertFits(t, m)
}

func TestAReportCannotDriveTheTerminal(t *testing.T) {
	in := "ok \x1b[31mred\x1b[0m\x1b[2J\x1b]0;owned\x07\x1b[10;10H\x1bP+q\x1b\\\u009b2J\x07\x08\r done\n\tnext"
	assert.Equal(t, "ok \x1b[31mred\x1b[0m done\n\tnext", clean(in))
	// A colour sequence carrying a control is not colour, and nor is a
	// private sequence that happens to end in m.
	assert.Equal(t, "amb", clean("a\x1b[31\rmb"))
	assert.Equal(t, "amb", clean("a\x1b[3\x1b[2Jmb"))
	assert.Equal(t, "ab", clean("a\x1b[>4;2mb"))

	m := newTestConsole(t, 160, 30, theme.New(true, true))
	listed(m, entries("demo"), nil)
	m.key("5")
	answer(m, panelHistory, ops.History{Total: 1, Operations: []domain.OperationRecord{
		{ID: "op_\x1b[2J\x1b]0;owned\x07x", Type: domain.OpTypeApply, Status: domain.StatusFailed,
			Error: &domain.Error{Message: "boom\x1b[2J"}},
	}}, nil)
	v := m.View().Content
	assert.NotContains(t, v, "\x1b[2J")
	assert.NotContains(t, v, "\x1b]0;")
	assert.Contains(t, ansi.Strip(v), "op_x")
}

// TestTheConsoleRunsAsAProgram is the model under Bubble Tea itself: Init
// reads the inventory, the only installation is chosen and read, and q ends
// the program.
func TestTheConsoleRunsAsAProgram(t *testing.T) {
	reads := fakeReads()
	reads.Inventory = func(context.Context) ([]ops.InstallationEntry, error) { return entries("demo"), nil }
	m := newConsoleModel(context.Background(), ConsoleOptions{Theme: theme.New(false, true), Reads: reads})
	tm := teatest.NewTestModel(t, m, teatest.WithInitialTermSize(140, 40))

	teatest.WaitFor(t, tm.Output(), func(b []byte) bool {
		return strings.Contains(string(b), "none running") // what its status says of its services
	}, teatest.WithDuration(5*time.Second))
	tm.Send(tea.KeyPressMsg{Code: 'q', Text: "q"})
	tm.WaitFinished(t, teatest.WithFinalTimeout(5*time.Second))
}

// A read started for an installation that is then removed and initialised
// again under the same name belongs to the old one: when it lands it is
// discarded, the tab is not asked a second time meanwhile, and the new
// installation's preview opens at its top.
func TestAReadForTheReplacedInstallationIsDiscarded(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_old"}, nil)
	settle(m)
	m.jumpTo(viewConfig)
	m.readVisible(false)
	params := make([]ops.ConfigEntry, 30)
	for i := range params {
		params[i] = ops.ConfigEntry{Name: fmt.Sprintf("p%02d", i)}
	}
	params[0].Value = strings.Repeat("a line\n", 60)
	answer(m, panelConfig, ConsoleConfig{Parameters: ops.ConfigReport{Parameters: params}}, nil)
	m.goRow(int(viewConfig), "p00")
	m.key("r")
	history := m.observation(panelKey{"demo", panelConfig})
	require.True(t, history.pending)
	oldGen, oldSlot := m.gen, history.slot
	m.key("J")
	require.Equal(t, 1, m.nav.preview)

	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_new"}, nil)
	assert.Equal(t, 0, m.nav.preview, "the new installation's preview opens at its top")
	m.Update(consoleTickMsg(consoleClock))
	assert.Equal(t, oldSlot, m.observation(panelKey{"demo", panelConfig}).slot,
		"the config is not asked again while the old read is out")

	m.Update(panelMsg{slot: oldSlot, key: panelKey{"demo", panelConfig}, gen: oldGen,
		value: ConsoleConfig{Parameters: ops.ConfigReport{Parameters: []ops.ConfigEntry{{Name: "late_param"}}}}, at: consoleClock})
	assert.NotContains(t, shown(m), "late_param")
}

// What Enter acts on is marked, and not by colour alone (spec 0086 row 4).
func TestWhatIsLitIsMarkedWithoutColour(t *testing.T) {
	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo", "wiki"), nil)
	assert.Contains(t, tableLine(t, m, "demo"), "› ")
	assert.Contains(t, columnText(m, paneRail), "▌   Overview", "the place shown")
	m.key("right")
	assert.Contains(t, tableLine(t, m, "demo"), "▌ ")
	assert.Contains(t, columnText(m, panePreview), "[› Open  enter]")
	m.key("left")
	m.key("left")
	assert.Contains(t, columnText(m, paneRail), "›   Overview")
	assert.Contains(t, tableLine(t, m, "demo"), "▌ ")

	ascii := newTestConsole(t, 160, 30, theme.New(false, false))
	listed(ascii, entries("demo", "wiki"), nil)
	assert.Contains(t, tableLine(t, ascii, "demo"), "> ")
	assert.Contains(t, columnText(ascii, paneRail), "|   Overview")
}

// A narrow terminal shows the pane the keys move, whichever width focus was
// given at.
func TestAResizeShowsThePaneTheKeysMove(t *testing.T) {
	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo", "wiki"), nil)
	m.key("3")
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{
		"demo": {{Version: domain.MustParseVersion("1.0.0"), Current: true}},
		"wiki": {{Version: domain.MustParseVersion("2.0.0"), Current: true}},
	}, nil)
	m.key("tab")
	require.Equal(t, panePreview, m.focused())
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	assert.Equal(t, panePreview, m.focused())
	assert.Zero(t, m.layout().list.w, "the detail, whose buttons the arrows are on, in the list's place")
	assertFits(t, m)
	m.key("esc")
	m.key("j")
	r, _ := m.currentRow(int(viewReleases))
	assert.Equal(t, "wiki", r.product)
}

// A refresh of the list keeps the cursor on its installation, and keeps it in
// the list when that installation is gone.
func TestARefreshKeepsTheCursorWhereItWas(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("alpha", "beta", "gamma"), nil)
	m.key("j")
	cursor := func() string { r, _ := m.currentRow(int(viewOverview)); return r.key }
	listed(m, entries("alpha", "beta", "gamma"), nil)
	assert.Equal(t, "beta", cursor())
	listed(m, entries("zeta", "alpha", "beta"), nil)
	assert.Equal(t, "beta", cursor())
	listed(m, entries("alpha"), nil)
	assert.Equal(t, "alpha", cursor())
}

// settle lands the machine's reads the listing started, empty, so the
// places they held are free.
func settle(m *consoleModel) {
	machine(m, panelSummaries, map[string]ops.Summary{}, nil)
	machine(m, panelAllHistory, map[string]ops.History{}, nil)
	if m.selected != "" && m.observation(panelKey{m.selected, panelHistory}).pending {
		// One installation's journal is its own read.
		answer(m, panelHistory, ops.History{}, nil)
	}
}

func manyEntries(n int) []ops.InstallationEntry {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("p%02d", i+1)
	}
	return entries(names...)
}

// A list longer than its pane shows a window that follows the cursor, so the
// row the preview shows is the one on screen, in either layout.
func TestTheCursorIsAlwaysOnScreen(t *testing.T) {
	m := newTestConsole(t, 140, 20, nil)
	listed(m, manyEntries(20), nil)
	for range 19 {
		m.key("j")
	}
	assert.Contains(t, shown(m), "› ?  p20")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
	assert.Contains(t, shown(m), "› ?  p20")
	for range 19 {
		m.key("k")
	}
	assert.Contains(t, shown(m), "› ?  p01")
	assertFits(t, m)
}

// A failed refresh of the list is said whatever the list holds: nothing, or
// more than the pane has room for.
func TestAFailedListingIsSaidWhateverTheListHolds(t *testing.T) {
	m := newTestConsole(t, 140, 16, nil)
	listed(m, nil, nil)
	listed(m, nil, errors.New("permission denied"))
	assert.Contains(t, shown(m), "can't read this machine's installations  permission denied")

	m = newTestConsole(t, 140, 16, nil)
	listed(m, manyEntries(20), nil)
	listed(m, nil, errors.New("permission denied"))
	assert.Contains(t, shown(m), "can't read this machine's installations  permission denied")
	assert.Contains(t, shown(m), "as of 12:31:08 · not current")
}

// An error is drawn on its row: a line break or a tab in it would split the
// pane across the other pane's rows.
func TestAnErrorOverSeveralLinesStaysOnItsRow(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, nil, errors.New("first line\nsecond line"))
	assertFits(t, m)
	assert.Contains(t, shown(m), "first line second line")
}

// T4: each view's rows from its typed report, on the reports the CLI's golden
// tests render (uitest). Unknown health is never drawn as healthy.
func TestUnknownHealthIsNeverDrawnHealthy(t *testing.T) {
	services := report[[]ports.ServiceState](t, uitest.InspectReports(), "services")
	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: services}, nil)

	// app, its starting replica, db with no healthcheck, cache unhealthy,
	// worker exited.
	for svc, mark := range map[string]string{"db": "●", "cache": "✗", "worker": "✗"} {
		t.Run(svc, func(t *testing.T) {
			assert.Regexp(t, mark+`\s+`+svc, tableLine(t, m, svc+" "), "on the Overview")
		})
	}
	m.key("2")
	s := shown(m)
	assert.Contains(t, s, "?  app", "the starting replica is not known to be healthy")
	assert.Contains(t, tableLine(t, m, "cache "), "✗  cache")
	assert.Contains(t, tableLine(t, m, "worker "), "✗  worker")
	// Two replicas of one service are two rows, and the preview is the one
	// under the cursor.
	assert.Contains(t, previewText(m), "demo-app-1")
	assert.NotContains(t, previewText(m), "starting")
	m.key("j")
	assert.Contains(t, previewText(m), "demo-app-2")
	assert.Contains(t, previewText(m), "starting")
}

// T4: an empty report is drawn differently from an unreadable one.
func TestAnEmptyReportIsNotAnUnreadableOne(t *testing.T) {
	empty := report[[]ports.ServiceState](t, uitest.InspectReports(), "services-empty")
	for _, tc := range []struct {
		name, key string
		kind      panelKind
		empty     any
		says      string
	}{
		{"services", "2", panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: empty}, "no services: nothing installed, or nothing running"},
		{"backups", "4", panelBackups, report[[]ports.BackupRef](t, uitest.ListReports(), "backups-empty"), "no backup taken yet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestConsole(t, 140, 30, nil)
			listed(m, entries("demo"), nil)
			m.key(tc.key)
			answer(m, tc.kind, tc.empty, nil)
			assert.Contains(t, shown(m), tc.says)

			u := newTestConsole(t, 140, 30, nil)
			listed(u, entries("demo"), nil)
			u.key(tc.key)
			answer(u, tc.kind, nil, errors.New("backup target unreachable"))
			assert.Contains(t, shown(u), "could not read: backup target unreachable")
			assert.NotContains(t, shown(u), tc.says)
		})
	}
}

// T4: a redacted field stays redacted. The reports arrive redacted, and the
// console draws them as they arrive: the CLI's configuration report, with a
// parameter a secret holds.
func TestARedactedFieldStaysRedacted(t *testing.T) {
	m := newTestConsole(t, 160, 50, nil)
	listed(m, entries("demo"), nil)
	m.jumpTo(viewConfig)
	cfg := uitest.ConfigReport()
	cfg.Parameters = append(cfg.Parameters, ops.ConfigEntry{Name: "smtp_password", Value: "(redacted)", Source: "secret"})
	answer(m, panelConfig, ConsoleConfig{Parameters: cfg}, nil)
	s := shown(m)
	assert.Regexp(t, `smtp_password +\(redacted\)`, lineOf(t, s, "smtp_password"))
	assert.Contains(t, lineOf(t, s, "http_port"), "8080")
}

func TestDoctorTheLogsAndTheFleetRunOnlyWhenAskedFor(t *testing.T) {
	for _, tc := range []struct {
		name  string
		show  func(m *consoleModel)
		kind  panelKind
		says  string
		by    string // the key that asks
		value any
	}{
		{"doctor", func(m *consoleModel) { m.nav.list(overviewList).key = rowDoctor }, panelDoctor, "not run yet", "r", ops.DoctorReport{}},
		{"logs", func(m *consoleModel) {
			answer(m, panelStatus, ops.Status{Product: "demo", Services: []ports.ServiceState{svcUp}}, nil)
			m.key("2")
		}, panelLogs, clean(svcUp.Name), "l", logTail{text: "app | ready"}},
		{"fleet", func(m *consoleModel) { m.key("6") }, panelFleet, "the rows on this installation's targets are not read yet", "r", ops.FleetReport{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestConsole(t, 160, 40, nil)
			listed(m, entries("demo", "wiki"), nil)
			m.goScope("demo")
			tc.show(m)
			o := func() *observation { return m.peek(panelKey{m.selected, tc.kind}) }
			for range 3 {
				m.Update(consoleTickMsg(consoleClock))
			}
			assert.True(t, o().tried.IsZero(), "it ran before it was asked for")
			assert.Contains(t, shown(m), tc.says)

			m.key(tc.by)
			require.True(t, o().pending, "asked for, it runs")
			answer(m, tc.kind, tc.value, nil)
			asked := o().tried
			for range 3 {
				m.Update(consoleTickMsg(consoleClock.Add(time.Hour)))
			}
			assert.False(t, o().pending, "a tick ran it again")
			assert.Equal(t, asked, o().tried)
		})
	}

	for kind, bound := range map[panelKind]time.Duration{panelDoctor: consoleDoctor, panelFleet: consoleFleet, panelLogs: consoleTimeout} {
		t.Run(fmt.Sprint(kind, " bound"), func(t *testing.T) {
			b := newTestConsole(t, 140, 40, nil)
			listed(b, entries("demo"), nil)
			b.request(kind)
			assert.Equal(t, bound, b.peek(panelKey{"demo", kind}).bound)
		})
	}
}

// d and l open doctor and the logs from anywhere, and run them.
func TestDAndLOpenAndRunWhatTheyName(t *testing.T) {
	m := newTestConsole(t, 140, 40, nil)
	listed(m, entries("demo"), nil)
	settle(m)
	m.key("3")
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{}, nil)
	m.key("d")
	assert.Equal(t, viewOverview, m.nav.view)
	assert.Equal(t, rowDoctor, m.overviewRow())
	assert.True(t, m.peek(panelKey{"demo", panelDoctor}).pending)
	m.key("esc")
	assert.Equal(t, viewReleases, m.nav.view, "esc goes back where d was pressed")

	m.key("l")
	assert.Equal(t, viewReleases, m.nav.view, "a log is over the place it was asked for on")
	assert.Equal(t, sceneLog, m.scene())
	assert.True(t, m.peek(panelKey{"demo", panelLogs}).pending)
}

func TestEveryPlaceIsOnScreenAtTheSmallestSize(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil, "demo")
	m.goScope("demo")
	m.Update(tea.WindowSizeMsg{Width: consoleMinW, Height: consoleMinH})
	m.key("left")
	for _, name := range append(viewNames[:viewSetup:viewSetup], "All installations", "+ Set up another") {
		assert.Contains(t, columnText(m, paneRail), name)
	}
	assertFits(t, m)
}

func TestEachTabIsReadThroughItsOwnRead(t *testing.T) {
	m := newTestConsole(t, 140, 40, nil)
	listed(m, entries("demo"), nil)
	asked := map[panelKind]string{}
	m.reads.Logs = func(_ context.Context, p, _ string) (string, error) {
		asked[panelLogs] = p
		return "app-1  | up", nil
	}
	m.reads.Doctor = func(_ context.Context, p string) (ops.DoctorReport, error) {
		asked[panelDoctor] = p
		return ops.DoctorReport{NotRun: []string{"manager.version"}}, nil
	}
	m.reads.Config = func(_ context.Context, p string) (ConsoleConfig, error) {
		asked[panelConfig] = p
		return ConsoleConfig{Parameters: ops.ConfigReport{Release: "2.4.0"}}, nil
	}
	m.reads.Drift = func(_ context.Context, p string) (ops.ConfigDiffReport, error) {
		asked[panelDrift] = p
		return ops.ConfigDiffReport{Targets: 2}, nil
	}
	m.reads.Sync = func(_ context.Context, p string) (ops.SyncStatusReport, error) {
		asked[panelSync] = p
		return ops.SyncStatusReport{Target: "s3://acme-state/demo"}, nil
	}
	want := map[panelKind]any{
		panelLogs:   logTail{text: "app-1  | up"},
		panelDoctor: ops.DoctorReport{NotRun: []string{"manager.version"}},
		panelConfig: ConsoleConfig{Parameters: ops.ConfigReport{Release: "2.4.0"}},
		panelDrift:  ops.ConfigDiffReport{Targets: 2},
		panelSync:   ops.SyncStatusReport{Target: "s3://acme-state/demo"},
	}
	for kind, value := range want {
		batch, ok := m.readPanel(kind)().(tea.BatchMsg)
		require.True(t, ok)
		msg, ok := batch[0]().(panelMsg)
		require.True(t, ok)
		require.NoError(t, msg.err)
		assert.Equal(t, value, msg.value, kind)
		assert.Equal(t, "demo", asked[kind], kind)
		m.Update(msg)
	}

	// Each row's state, read for every installation but never a runtime.
	settle(m)
	m.reads.Summary = func(_ context.Context, p string) (ops.Summary, error) {
		return ops.Summary{Product: p, Profile: "small"}, nil
	}
	batch, ok := m.readMachine(panelSummaries)().(tea.BatchMsg)
	require.True(t, ok)
	msg, ok := batch[0]().(panelMsg)
	require.True(t, ok)
	got, ok := msg.value.(perInstallation[ops.Summary])
	require.True(t, ok)
	assert.Equal(t, "small", got.values["demo"].Profile)
}

func TestDoctorsReadRunsAgainstItsOwnBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newTestConsole(t, 140, 30, nil)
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
		m.nav.list(overviewList).key = rowDoctor
		m.Update(expired)
		assert.Contains(t, shown(m), fmt.Sprintf("no answer in %s", consoleDoctor+consoleGrace))
	})
}

func TestDoctorIsGivenTheTimeABundlesChecksMayTake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newTestConsole(t, 140, 30, nil)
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

func TestRRunsDoctorOnlyWithItsTabShown(t *testing.T) {
	doctor := func(m *consoleModel) *observation { return m.peek(panelKey{"demo", panelDoctor}) }

	// Narrow, the places are over it.
	narrow := newTestConsole(t, 80, 24, nil)
	listed(narrow, entries("demo"), nil)
	narrow.nav.list(overviewList).key = rowDoctor
	narrow.key("left")
	require.Equal(t, paneRail, narrow.focused())
	narrow.key("r")
	assert.False(t, doctor(narrow).pending, "r ran doctor with the places over it")

	wide := newTestConsole(t, 140, 30, nil)
	listed(wide, entries("demo"), nil)
	wide.nav.list(overviewList).key = rowDoctor
	wide.key("?")
	wide.key("r")
	assert.False(t, doctor(wide).pending, "r ran doctor under the keys")
	wide.key("esc")
	wide.key("r")
	assert.True(t, doctor(wide).pending, "r with the tab shown runs it")
}

func TestAReplacedInstallationsReadKeepsItsBound(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_old"}, nil)
	m.key("d")
	slot := m.peek(panelKey{"demo", panelDoctor}).slot

	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_new"}, nil)
	m.Update(slotExpiredMsg(slot))
	o := m.peek(panelKey{"demo", panelDoctor})
	require.True(t, o.pending)
	assert.EqualError(t, o.err, fmt.Sprintf("no answer in %s", consoleDoctor+consoleGrace))
}

func TestTheConfigTabSaysWhatConfigDiffSays(t *testing.T) {
	m := newTestConsole(t, 160, 60, nil)
	listed(m, entries("demo"), nil)
	m.jumpTo(viewConfig)
	answer(m, panelConfig, ConsoleConfig{}, nil)
	for _, drift := range []ops.ConfigDiffReport{
		{Release: "2.4.0", Targets: 2, Redacted: true, ServicesCompared: true},
		{Release: "2.4.0", Targets: 1, ServicesCompared: true,
			Drift: []ops.TargetDiff{{Target: "/etc/demo/application.yaml"}}},
	} {
		answer(m, panelDrift, drift, nil)
		s := previewText(m)
		for _, line := range strings.Split(drift.Summary(), "\n") {
			assert.Contains(t, s, strings.Join(strings.Fields(line), " "))
		}
	}
}

func TestACancelledRequestLeavesTheTabUnread(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo", "wiki"), nil)
	settle(m)
	m.goScope("demo")
	m.key("d")
	o := m.peek(panelKey{"demo", panelDoctor})
	slot, gen := o.slot, m.gen
	m.goScope("wiki")
	m.Update(panelMsg{slot: slot, key: panelKey{"demo", panelDoctor}, gen: gen, err: context.Canceled, at: consoleClock})
	m.goScope("demo")
	require.Equal(t, "demo", m.selected)
	m.nav.list(overviewList).key = rowDoctor
	assert.Contains(t, previewText(m), "not run yet")
	assert.NotContains(t, previewText(m), "reading…")
}

func TestRRunsDoctorOnlyWhenTheTerminalFits(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	settle(m)
	m.nav.list(overviewList).key = rowDoctor
	m.Update(tea.WindowSizeMsg{Width: 140, Height: consoleMinH - 1})
	m.key("r")
	assert.False(t, m.peek(panelKey{"demo", panelDoctor}).pending, "r ran doctor behind the size message")
	// What else r read has come back.
	listed(m, entries("demo"), nil)
	settle(m)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo"}, nil)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m.key("r")
	assert.True(t, m.peek(panelKey{"demo", panelDoctor}).pending)
}

func TestAReplacedInstallationsRequestShowsItsReadAndItsExpiry(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_old"}, nil)
	m.key("d")
	slot := m.peek(panelKey{"demo", panelDoctor}).slot

	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_new"}, nil)
	assert.Contains(t, shown(m), "reading…")
	assert.NotContains(t, shown(m), "not run yet")
	m.Update(slotExpiredMsg(slot))
	assert.Contains(t, shown(m), fmt.Sprintf("no answer in %s", consoleDoctor+consoleGrace))
}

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

// TestARequestComesBeforeTheRefreshesRAsksFor is decision 18: with every
// place but one held, r runs the request shown, and the refreshes it also
// asks for wait.
func TestARequestComesBeforeTheRefreshesRAsksFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var asked []string
		doctor := func(_ context.Context, p string) (ops.DoctorReport, error) {
			asked = append(asked, p)
			return ops.DoctorReport{}, nil
		}

		m := newTestConsole(t, 140, 30, nil)
		m.reads.Doctor = doctor
		listed(m, entries("demo"), nil)
		require.Len(t, m.slots, 3, "the rows, the journal and the status are out")
		m.nav.list(overviewList).key = rowDoctor
		run(m.key("r"))
		assert.Equal(t, []string{"demo"}, asked, "the inventory waited for doctor")

		asked = nil
		full := newTestConsole(t, 140, 30, nil)
		full.reads.Doctor = doctor
		listed(full, entries("demo"), nil)
		full.readInventory()
		require.Len(t, full.slots, consoleMaxRead)
		full.nav.list(overviewList).key = rowDoctor
		run(full.key("r"))
		assert.Empty(t, asked)
		assert.Contains(t, previewText(full), "4 reads are out; r again once one returns")

		full.Update(inventoryMsg{slot: full.inventory.slot, entries: entries("demo"), at: consoleClock})
		run(full.key("r"))
		assert.Equal(t, []string{"demo"}, asked, "a place came free")
		assert.NotContains(t, shown(full), "reads are out", "the refusal outlived the request that met it")
	})
}
