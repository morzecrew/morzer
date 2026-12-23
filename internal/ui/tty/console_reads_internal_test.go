package tty

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/morzecrew/morzer/internal/ui/views"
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
		{"activity", "5", panelAllHistory, perInstallation[ops.History]{
			values: map[string]ops.History{"alpha": {Operations: []domain.OperationRecord{{ID: "op_a", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, StartedAt: at(0)}}}},
			errs:   map[string]error{"beta": errors.New("journal unreadable")},
		}, "nothing in the journal"},
		{"releases", "3", panelAllReleases, perInstallation[[]ops.ReleaseEntry]{
			values: map[string][]ops.ReleaseEntry{},
			errs:   map[string]error{"beta": errors.New("journal unreadable")},
		}, "none on this machine"},
		{"services", "2", panelAllStatus, perInstallation[ops.Status]{
			values: map[string]ops.Status{},
			errs:   map[string]error{"beta": errors.New("journal unreadable")},
		}, "no services on any installation"},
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
	m.goScope("")
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": {Product: "alpha"}}, nil)
	assert.NotContains(t, shown(m), "not current")

	m.Update(panelMsg{key: panelKey{"", panelSummaries}, err: context.DeadlineExceeded, at: consoleClock})
	assert.Contains(t, shown(m), "rows not current: context deadline exceeded")
}

// A filter that leaves another installation under the cursor moves the
// cursor, not the scope, and Enter chooses that one; one that leaves none
// puts no hidden installation under Enter or the palette's commands.
func TestAFilterMovesTheSelectionWithTheCursor(t *testing.T) {
	act := &fakeAct{actions: []ConsoleAction{{Label: "backup"}}}
	m := newConsoleModel(context.Background(), ConsoleOptions{Theme: theme.New(false, true), Reads: fakeReads(), Act: act.act(t)})
	t.Cleanup(m.cancel)
	m.now = func() time.Time { return consoleClock }
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	listed(m, entries("alpha", "beta"), nil)
	require.Empty(t, m.selected)
	require.Equal(t, "alpha", cursorKey(m, int(viewOverview)))

	m.key("/")
	for _, r := range "bet" {
		m.key(string(r))
	}
	assert.Equal(t, "beta", cursorKey(m, int(viewOverview)), "the cursor follows the filter")
	assert.Empty(t, m.selected, "a filter chooses no installation")
	m.key("enter")
	m.key("o")
	assert.Equal(t, "beta", m.selected, "o opens the row the filter left")
	m.goScope("")
	require.Empty(t, m.selected)
	m.nav.focus = paneTable

	m.key("/")
	for _, r := range "zzz" {
		m.key(string(r))
	}
	m.key("enter")
	m.key("enter")
	m.key("o")
	assert.Empty(t, m.selected, "o opened an installation the filter hides")
	press(m, "ctrl+p")
	require.NotNil(t, m.acting)
	assert.Empty(t, m.acting.product, "the palette offers the commands of an installation the filter hides")
}

// A click resolves against the rows drawn, which keep the cursor on screen,
// not against an offset the drawing moved; the header row selects nothing.
func TestAClickLandsOnTheRowDrawnAfterTheListMoved(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, manyEntries(40), nil)
	rows := m.listRows(int(viewOverview))
	l := m.nav.list(int(viewOverview))
	l.cursor, l.key, l.follow, l.offset = 35, rows[35].key, true, 0
	require.Contains(t, shown(m), "p36", "the drawing keeps the cursor on screen")

	visible := m.paneRows(paneTable)
	x, y := rowAt(m, 0)
	drawnFirst := rows[35-visible+1]
	require.Contains(t, lineOf(t, shown(m), drawnFirst.label+" "), drawnFirst.label, "the first row drawn")
	click(m, x, y)
	assert.Equal(t, drawnFirst.key, cursorKey(m, int(viewOverview)), "the row clicked is the row drawn there")

	l.offset = 5
	before := cursorKey(m, int(viewOverview))
	click(m, x, y-1)
	assert.Equal(t, before, cursorKey(m, int(viewOverview)), "the header selects nothing")
}

// In a service's log, the facts are the replica under the cursor.
func TestALogDrillShowsTheReplicaItCameFrom(t *testing.T) {
	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "app", Container: "demo-app-1", State: "running", Health: ports.HealthHealthy},
		{Name: "app", Container: "demo-app-2", State: "running", Health: ports.HealthStarting},
	}}, nil)
	m.key("2")
	m.key("l")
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
	for _, l := range m.drawTable(cols, m.listRows(int(viewOverview)), int(viewOverview), 100, 10) {
		if strings.Contains(stripped(l), "alpha") {
			line = l
		}
	}
	require.NotEmpty(t, line, "no selected row drawn")
	assert.NotContains(t, line, failOn, "the selected row carries text in the fail role")
}

// An installation a summary read failed keeps the row read before, which says
// it is not current, rather than losing it to the error.
func TestARowKeepsItsLastGoodSummaryWhenItsReadFails(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("alpha"), nil)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": {Product: "alpha", Current: &domain.ReleaseRecord{Version: domain.MustParseVersion("1.4.0")}}}, nil)
	machine(m, panelSummaries, map[string]ops.Summary{}, map[string]error{"alpha": errors.New("state locked")})
	m.goScope("")
	assert.Contains(t, rowText(m, "alpha"), "1.4.0", "the last good read is kept")
	assert.Contains(t, previewText(m), "not current: state locked")
}

// A machine read cut short keeps the installations it read.
func TestAMachineReadCutShortKeepsWhatItRead(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("alpha", "beta"), nil)
	m.observation(panelKey{"", panelSummaries}).pending = false
	m.reads.Summary = func(ctx context.Context, p string) (ops.Summary, error) {
		if p == "beta" {
			m.cancel()
			return ops.Summary{}, ctx.Err()
		}
		return ops.Summary{Product: p, Profile: "prod"}, nil
	}
	cmd := m.readMachine(panelSummaries)
	require.NotNil(t, cmd)
	batch, ok := cmd().(tea.BatchMsg)
	require.True(t, ok)
	// The read; the rest of the batch is its timeout.
	msg, ok := batch[0]().(panelMsg)
	require.True(t, ok)
	m.Update(msg)
	assert.Equal(t, "prod", m.summaries().values["alpha"].Profile, "what was read before the end is kept")
	assert.Error(t, m.summaries().errs["beta"], "what was not is named")
}

// A C1 CSI cut short by a newline keeps the newline, as ESC [ does.
func TestCleanKeepsTheLineAC1SequenceRunsInto(t *testing.T) {
	assert.Equal(t, clean("a\x1b[\nb"), clean("a\u009b\nb"))
	assert.Equal(t, "a\nb", clean("a\x9b\nb"))
}

// Help finds a key by every key it answers to.
func TestHelpFindsAKeyByItsOtherKeys(t *testing.T) {
	m := newTestConsole(t, 140, 40, nil)
	listed(m, entries("demo"), nil)
	m.key("?")
	m.key("/")
	for _, r := range "home" {
		m.key(string(r))
	}
	assert.Contains(t, strings.Join(m.helpLines(), "\n"), "g G")
}

// Ctrl+D moves the help half as far as PgDn.
func TestCtrlDMovesTheHelpHalfAPage(t *testing.T) {
	m := newTestConsole(t, 140, 24, nil)
	listed(m, entries("demo"), nil)
	m.key("?")
	m.key("pgdown")
	page := m.nav.helpAt
	m.nav.helpAt = 0
	m.key("ctrl+d")
	assert.Equal(t, max(1, page/2), m.nav.helpAt)
}

// The selected row's backup is the newest one: one the journal saw finish
// after the status was read is not drawn with the older one's age.
func TestTheBackupCellIsTheNewestBackup(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	finished := at(time.Minute)
	machine(m, panelSummaries, map[string]ops.Summary{"demo": {Product: "demo",
		LastBackup: &domain.OperationRecord{Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, StartedAt: at(2 * time.Minute), FinishedAt: finished}}}, nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo",
		LastBackup: &ops.BackupSummary{ID: "old", At: at(5 * time.Hour), Size: 4 << 20}}, nil)
	row := rowText(m, "demo")
	assert.Contains(t, row, "1 m")
	assert.NotContains(t, row, "4 MiB", "the older backup's size is not the newer one's")

	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo",
		LastBackup: &ops.BackupSummary{ID: "new", At: at(90 * time.Second), Size: 4 << 20}}, nil)
	assert.Contains(t, rowText(m, "demo"), "4 MiB", "the same backup carries its size")
}

// On a narrow terminal, Enter on a journal row opens that operation, and Esc
// comes back to the journal.
func TestANarrowEnterOnAJournalRowOpensTheOperation(t *testing.T) {
	m := newTestConsole(t, 80, 30, nil)
	listed(m, entries("demo"), nil)
	m.goScope("") // every installation's journal
	m.key("5")
	machine(m, panelAllHistory, map[string]ops.History{"demo": {Operations: []domain.OperationRecord{
		{ID: "op_one", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, StartedAt: at(time.Minute),
			Steps: []domain.StepRecord{{ID: "take", Status: domain.StepSucceeded}}}}}}, nil)
	assert.NotContains(t, shown(m), "take", "its steps do not fit under the list")
	m.key("enter")
	assert.Contains(t, shown(m), "op_one")
	assert.Contains(t, shown(m), "✓  take")
	m.key("esc")
	assert.Equal(t, viewActivity, m.nav.view)
	assert.Equal(t, paneTable, m.focused())
}

// A retry keeps a kept report marked not current until it succeeds.
func TestARetryKeepsTheNotCurrentMarkUntilItSucceeds(t *testing.T) {
	m := newTestConsole(t, 140, 40, nil)
	listed(m, entries("demo"), nil)
	m.nav.list(overviewList).key = rowDoctor
	m.key("r")
	answer(m, panelDoctor, ops.DoctorReport{NotRun: []string{"manager.version"}}, nil)
	m.key("r")
	answer(m, panelDoctor, nil, errors.New("doctor timed out"))
	require.Contains(t, shown(m), "not current")
	m.key("r")
	assert.True(t, m.peek(panelKey{"demo", panelDoctor}).pending)
	assert.Contains(t, shown(m), "not current", "the retry has not answered yet")
}

// r reads the log only while it is on screen.
func TestRReadsNoLogTheScreenHides(t *testing.T) {
	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{{Name: "app", State: "running"}}}, nil)
	m.key("2")
	m.key("l")
	answer(m, panelLogs, logTail{service: "app", text: "app-1 | up"}, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	require.True(t, m.nav.logs)
	m.nav.focus = paneTable
	require.NotContains(t, shown(m), "app-1 | up", "the narrow list hides the log")
	m.key("r")
	assert.False(t, m.peek(panelKey{"demo", panelLogs}).pending, "r read a log nothing shows")
}

// Every service's log is drawn where none runs: what stopped them is in it.
func TestTheLogsAreDrawnWithNoServiceRunning(t *testing.T) {
	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo"}, nil)
	m.key("l")
	require.True(t, m.nav.logs)
	answer(m, panelLogs, logTail{text: "app-1 | cannot bind port 443"}, nil)
	assert.Contains(t, columnText(m, panePreview), "app-1 | cannot bind port 443")
}

// The match drawn is the hit the preview is on, after what it shows changes.
func TestTheMatchCountFollowsThePreview(t *testing.T) {
	m := newTestConsole(t, 140, 40, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{{Name: "app", State: "running"}}}, nil)
	m.key("2")
	m.showLogs("", "logs")
	answer(m, panelLogs, logTail{text: "app-1 | up\napp-2 | up\napp-3 | up"}, nil)
	m.nav.search = "up"
	m.jumpMatch(0)
	m.jumpMatch(1)
	m.jumpMatch(1)
	require.Contains(t, shown(m), "match 3 of 3")
	answer(m, panelLogs, logTail{text: "app-1 | up"}, nil)
	assert.NotContains(t, shown(m), "match 3 of 1")
	assert.Regexp(t, `match 1 of 1|1 match`, shown(m))
}

// A read error in a pane's footer is cleaned as the body's is.
func TestAFooterDropsTheControlsInAReadError(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	m.key("2")
	answer(m, panelStatus, nil, errors.New("bad\x1b]0;owned\x07 read"))
	assert.NotContains(t, m.View().Content, "\x1b]0;owned")
}

// A filter that hides every row says so, not that the list is empty.
func TestAFilterThatHidesEveryRowSaysSo(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{{Name: "web", State: "running"}}}, nil)
	m.key("2")
	m.key("/")
	for _, r := range "zzz" {
		m.key(string(r))
	}
	m.key("enter")
	s := shown(m)
	assert.Contains(t, s, "no row matches the filter")
	assert.NotContains(t, s, "no services: nothing installed")
}

// No drift is said of the files alone when the services were not compared.
func TestNoDriftIsQualifiedWhenTheServicesWereNotCompared(t *testing.T) {
	m := newTestConsole(t, 140, 40, nil)
	lines := stripped(strings.Join(m.configLines(ConsoleConfig{Drift: ops.ConfigDiffReport{
		Release: "2.4.0", Targets: 2, ServicesSkipped: "the runtime did not answer"}}), "\n"))
	assert.NotContains(t, lines, "✓ no drift\n")
	assert.Contains(t, lines, "the services were not compared")
}

// A service's log is read for that service, so the runtime takes its end
// after picking its lines.
func TestAServiceLogIsReadForThatService(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	var asked []string
	m.reads.Logs = func(_ context.Context, _, service string) (string, error) {
		asked = append(asked, service)
		return "", nil
	}
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "web", Container: "demo-web-1", State: "running"}}}, nil)
	m.key("2")
	cmd := m.openLogs()
	require.NotNil(t, cmd)
	batch, ok := cmd().(tea.BatchMsg)
	require.True(t, ok)
	batch[0]() // the read; the rest is its timeout
	assert.Contains(t, asked, "web")
}

// With a service's log open, moving the Services list's cursor to another
// service shows that service and its log, by key or by click: the preview
// follows the table.
func TestALogFollowsTheCursorToAnotherService(t *testing.T) {
	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "killswitch", Container: "demo-killswitch-1", State: "running"},
		{Name: "xray", Container: "demo-xray-1", State: "running"},
	}}, nil)
	m.key("2")
	m.key("l")
	require.Equal(t, "killswitch", m.nav.service)

	m.key("shift+tab") // from the log back to the list
	m.key("down")
	assert.Equal(t, "xray", m.nav.service)
	assert.Contains(t, previewText(m), "demo-xray-1")
	assert.NotContains(t, previewText(m), "killswitch")
	assert.Contains(t, shown(m), "Services › xray", "the title names the service shown")

	x, y := rowAt(m, 0)
	click(m, x, y)
	assert.Equal(t, "killswitch", m.nav.service)
	assert.NotContains(t, previewText(m), "xray")

	m.key("esc")
	assert.False(t, m.nav.logs, "esc leaves the log, wherever it followed")
}

// pump runs what cmd asks for and lands every read it starts, the reads that
// lands asks for too. The deadline each read also sets only ticks, and is
// left to tick.
func pump(m *consoleModel, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	got := make(chan tea.Msg, 1)
	go func() { got <- cmd() }()
	select {
	case msg := <-got:
		switch msg := msg.(type) {
		case tea.BatchMsg:
			for _, c := range msg {
				pump(m, c)
			}
		case panelMsg:
			_, next := m.Update(msg)
			pump(m, next)
		}
	case <-time.After(200 * time.Millisecond):
	}
}

// followConsole is a console with killswitch's log open and the list
// focused, its logs read by a fake that records each service asked for.
func followConsole(t *testing.T, services []ports.ServiceState, logs func(service string) (string, error)) (*consoleModel, *[]string, tea.Cmd) {
	t.Helper()
	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo"), nil)
	asked := &[]string{}
	m.reads.Logs = func(_ context.Context, _, service string) (string, error) {
		*asked = append(*asked, service)
		return logs(service)
	}
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: services}, nil)
	m.key("2")
	// The view's reads the test never runs hold no place among the four.
	clear(m.slots)
	open := m.key("l")
	m.key("shift+tab") // from the log back to the list
	return m, asked, open
}

func lineOfLog(service string) (string, error) { return service + " says hello\n", nil }

// The log the cursor moves to is the one read and shown, by key or by click.
func TestALogFollowedIsTheOneRead(t *testing.T) {
	m, asked, open := followConsole(t, []ports.ServiceState{
		{Name: "killswitch", Container: "demo-killswitch-1", State: "running"},
		{Name: "xray", Container: "demo-xray-1", State: "running"},
	}, lineOfLog)
	pump(m, open)
	pump(m, m.key("down"))
	assert.Equal(t, []string{"killswitch", "xray"}, *asked)
	assert.Contains(t, previewText(m), "xray says hello")

	x, y := rowAt(m, 0)
	_, cmd := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	pump(m, cmd)
	assert.Equal(t, []string{"killswitch", "xray", "killswitch"}, *asked)
	assert.Contains(t, previewText(m), "killswitch says hello")
}

// A log asked for while the one before it is out is read when that one lands,
// whether it read or failed, and the one before's error is not this one's.
func TestALogFollowedIsReadAfterTheOneBeforeFails(t *testing.T) {
	m, asked, open := followConsole(t, []ports.ServiceState{
		{Name: "killswitch", Container: "demo-killswitch-1", State: "running"},
		{Name: "xray", Container: "demo-xray-1", State: "running"},
	}, func(service string) (string, error) {
		if service == "killswitch" {
			return "", errors.New("journal unreadable")
		}
		return lineOfLog(service)
	})
	m.key("down") // killswitch's read is still out
	pump(m, open)
	assert.Equal(t, []string{"killswitch", "xray"}, *asked)
	assert.Contains(t, previewText(m), "xray says hello")
	assert.NotContains(t, previewText(m), "journal unreadable")
}

// Filtering the list moves the log with the cursor, as moving it does.
func TestALogFollowsTheCursorAFilterMoves(t *testing.T) {
	m, asked, open := followConsole(t, []ports.ServiceState{
		{Name: "killswitch", Container: "demo-killswitch-1", State: "running"},
		{Name: "xray", Container: "demo-xray-1", State: "running"},
	}, lineOfLog)
	pump(m, open)
	for _, k := range []string{"/", "x", "r", "enter"} {
		pump(m, m.key(k))
	}
	assert.Contains(t, previewText(m), "xray says hello")
	assert.Equal(t, []string{"killswitch", "xray"}, *asked)
	assert.Contains(t, shown(m), "Services › xray")
}

// From a one-off run's row, the service of the same name has its log read;
// on the one-off's row nothing reads a log the preview would not show.
func TestALogFollowedPastAOneOffRunIsRead(t *testing.T) {
	m, asked, open := followConsole(t, []ports.ServiceState{
		{Name: "killswitch", Container: "demo-killswitch-1", State: "running"},
		{Name: "app", Container: "demo-app-run-0a1b2c3d", State: "running", OneOff: true},
		{Name: "app", Container: "demo-app-1", State: "running"},
	}, lineOfLog)
	pump(m, open)
	pump(m, m.key("down"))
	m.key("r")
	m.key("l")
	assert.False(t, m.observation(panelKey{"demo", panelLogs}).pending, "no log is read on a one-off's row")
	assert.Equal(t, []string{"killswitch"}, *asked)

	pump(m, m.key("down"))
	assert.Equal(t, []string{"killswitch", "app"}, *asked)
	assert.Contains(t, previewText(m), "app says hello")
}

// A log open follows the cursor onto a one-off run, which says it has none.
func TestALogFollowedOntoAOneOffRunSaysItHasNone(t *testing.T) {
	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "app", Container: "demo-app-1", State: "running"},
		{Name: "migrate", Container: "demo-migrate-run-0a1b2c3d", State: "running", OneOff: true},
	}}, nil)
	m.key("2")
	m.key("enter")
	m.key("shift+tab") // from the log back to the list
	m.key("down")
	assert.Contains(t, previewText(m), "demo-migrate-run-0a1b2c3d")
	assert.Contains(t, previewText(m), "a one-off run's output is not in its service's log")
	assert.NotContains(t, previewText(m), "Log ")
}

// A one-off run's row does not offer a log the runtime will not return.
func TestAOneOffRunOffersNoLog(t *testing.T) {
	m := newTestConsole(t, 160, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "migrate", Container: "demo-migrate-run-0a1b2c3d", State: "running", OneOff: true}}}, nil)
	m.key("2")
	assert.NotContains(t, previewText(m), "enter or l reads its log")
	m.key("enter")
	assert.False(t, m.nav.logs)
}

// A verified row is drawn by its health: a signature says who wrote it.
func TestAVerifiedFleetRowIsDrawnByItsHealth(t *testing.T) {
	down := fleetRow("alpha", "inst_01AAAAAAAAAAAAAAAAAAAAAAAA", ops.FleetVerified, 0)
	assert.NotEqual(t, levelOK, fleetLevel(views.FleetOf(ops.FleetReport{Rows: []ops.FleetRowStatus{down}}).Rows[0]))
	unknown := fleetRow("alpha", "inst_01AAAAAAAAAAAAAAAAAAAAAAAA", ops.FleetVerified, 2)
	unknown.Row.Health = domain.FleetHealth{}
	assert.Equal(t, levelUnknown, fleetLevel(views.FleetOf(ops.FleetReport{Rows: []ops.FleetRowStatus{unknown}}).Rows[0]))
}

// One key on two targets is two rows, each reachable.
func TestOneKeyOnTwoTargetsIsTwoRows(t *testing.T) {
	m := newTestConsole(t, 160, 40, nil)
	listed(m, entries("demo"), nil)
	m.key("6")
	a := fleetRow("alpha", "inst_01AAAAAAAAAAAAAAAAAAAAAAAA", ops.FleetVerified, 2)
	b := a
	b.Target, b.Problem = "s3://fleet/backup", "the second target's copy"
	m.readPanel(panelFleet)
	answer(m, panelFleet, ops.FleetReport{Rows: []ops.FleetRowStatus{a, b}}, nil)
	m.key("down")
	assert.Contains(t, previewText(m), "s3://fleet/backup")
	assert.Contains(t, previewText(m), "the second target's copy")
}

// rowText is an installation's row as the table draws its cells.
func rowText(m *consoleModel, product string) string {
	rows := m.listRows(int(viewOverview))
	for _, r := range rows {
		if r.product == product {
			return stripped(m.tableRows(m.installationColumns(), []row{r}, 120)[0])
		}
	}
	return ""
}

// A raw ST is the terminator only as a whole character: a byte inside
// another is part of the payload.
func TestCleanEndsAStringOnlyAtAWholeST(t *testing.T) {
	assert.Equal(t, "ab", clean("a\x9d0;Ühidden\x07b"))
	assert.Equal(t, "ab", clean("a\x9d0;x\u009cb"))
	assert.Equal(t, "ab", clean("a\x9d0;x\x9cb"))
}

// A log asked for while another service's is out is read when that one
// lands.
func TestALogAskedForWhileAnotherIsOutIsRead(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{
		{Name: "api", Container: "demo-api-1", State: "running"}, {Name: "web", Container: "demo-web-1", State: "running"}}}, nil)
	m.key("2")
	m.key("l")
	require.True(t, m.peek(panelKey{"demo", panelLogs}).pending)
	m.key("esc")
	m.key("down")
	m.key("l")
	require.Equal(t, "web", m.nav.service)
	k := panelKey{"demo", panelLogs}
	m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, value: logTail{service: "api", text: "api-1 | up"}, at: consoleClock})
	assert.True(t, m.peek(k).pending, "web's log is read once api's lands")
}

// A machine read that kept an installation's last good value says in its
// footer that not all of it is current.
func TestAFooterSaysAMachineReadIsNotAllCurrent(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("alpha", "beta"), nil)
	m.key("5")
	hist := map[string]ops.History{
		"alpha": {Operations: []domain.OperationRecord{{ID: "op_a", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, StartedAt: at(0)}}},
		"beta":  {Operations: []domain.OperationRecord{{ID: "op_b", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, StartedAt: at(0)}}},
	}
	machine(m, panelAllHistory, hist, nil)
	machine(m, panelAllHistory, map[string]ops.History{"alpha": hist["alpha"]}, map[string]error{"beta": errors.New("journal unreadable")})
	assert.Contains(t, shown(m), "1 not current")
}

// r with every slot out keeps a failed read's not current mark.
func TestARefusedRetryKeepsTheNotCurrentMark(t *testing.T) {
	m := newTestConsole(t, 140, 40, nil)
	listed(m, entries("demo"), nil)
	m.nav.list(overviewList).key = rowDoctor
	m.key("r")
	answer(m, panelDoctor, ops.DoctorReport{NotRun: []string{"manager.version"}}, nil)
	m.key("r")
	answer(m, panelDoctor, nil, errors.New("doctor timed out"))
	for i := range consoleMaxRead {
		m.slots[1000+i] = true
	}
	m.key("r")
	for i := range consoleMaxRead {
		delete(m.slots, 1000+i)
	}
	m.key("r")
	require.True(t, m.peek(panelKey{"demo", panelDoctor}).pending)
	assert.Contains(t, shown(m), "not current", "the refusal took the failed read's place")
}

// K moves the preview from where it is drawn, after a search hit near its end.
func TestKMovesThePreviewFromWhereItIsDrawn(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", Services: []ports.ServiceState{{Name: "app", State: "running"}}}, nil)
	m.key("2")
	m.showLogs("", "logs")
	var b strings.Builder
	for i := range 100 {
		fmt.Fprintf(&b, "app-1 | line %d\n", i)
	}
	answer(m, panelLogs, logTail{text: b.String() + "app-1 | needle"}, nil)
	m.nav.search = "needle"
	m.jumpMatch(0)
	last := len(m.detailText(m.textWidth())) - m.paneRows(panePreview)
	require.Greater(t, m.nav.preview, last, "the hit is past the last offset")
	m.key("K")
	assert.Equal(t, last-1, m.nav.preview)
}

// Many installations a machine read missed leave the table its room.
func TestManyUnreadInstallationsLeaveTheTableItsRoom(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, manyEntries(25), nil)
	m.key("3")
	errs := map[string]error{}
	for _, e := range manyEntries(24) {
		errs[e.Product] = errors.New("journal unreadable")
	}
	m.Update(panelMsg{key: panelKey{"", panelAllReleases}, value: perInstallation[[]ops.ReleaseEntry]{
		values: map[string][]ops.ReleaseEntry{"p25": {{Current: true}}}, errs: errs}, at: consoleClock})
	assert.LessOrEqual(t, len(m.unread()), unreadShownBound)
	assert.Contains(t, shown(m), "p25", "the row read is drawn")
	assert.Contains(t, shown(m), "could not read 21 more")
}

// An installation the inventory could not read is named above a machine
// list, never left out of it in silence.
func TestAnInstallationTheInventoryCouldNotReadIsNamed(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	es := entries("alpha", "beta")
	es[1].Problem = "state.json is not valid JSON"
	listed(m, es, nil)
	m.key("3")
	m.observation(panelKey{"", panelAllReleases}).pending = false
	clear(m.slots) // the reads the view started, which never land here
	cmd := m.readMachine(panelAllReleases)
	require.NotNil(t, cmd)
	batch, ok := cmd().(tea.BatchMsg)
	require.True(t, ok)
	msg, ok := batch[0]().(panelMsg)
	require.True(t, ok)
	m.Update(msg)
	assert.Contains(t, shown(m), "could not read beta: state.json is not valid JSON")
	assert.NotContains(t, shown(m), "none on this machine")
}

// unreadShownBound is the most lines the unread installations take: those
// named with their errors and the line naming the rest.
const unreadShownBound = unreadShown + 1

// Opened on an installation that is not the first, the list's cursor starts
// on it, so back on every installation the row drawn as selected is the one
// opened.
func TestTheListStartsOnTheInstallationOpened(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	m.selected, m.chosen = "sandbox", true
	listed(m, entries("demo", "sandbox"), nil)
	row, ok := m.currentRow(int(viewOverview))
	require.True(t, ok)
	assert.Equal(t, "sandbox", row.product, "the cursor is on the installation opened")
	presses(m, "esc", "esc")
	require.Empty(t, m.selected)
	presses(m, "right", "k")
	assert.Equal(t, "demo", cursorKey(m, int(viewOverview)), "k moves up from it")
}

// The channel's report has a read of its own, so its row stays while the status
// cannot be read, as when Docker is down.
func TestTheChannelIsReachedWithNoStatus(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, nil, errors.New("cannot connect to the Docker daemon"))
	for m.overviewRow() != rowChannel {
		at := m.overviewRow()
		m.key("j")
		require.NotEqual(t, at, m.overviewRow(), "no Channel row:\n%s", shown(m))
	}
	assert.NotContains(t, tableLine(t, m, "Channel"), "none", "not read is not none")
	answer(m, panelSync, ops.SyncStatusReport{}, nil)
	assert.Contains(t, columnText(m, panePreview), "sync is off for this installation")
}

// A narrow terminal's whole detail takes the list's place, and what its read
// says of itself with it.
func TestAWholeDetailSaysItsReadFailed(t *testing.T) {
	m := newTestConsole(t, 80, 24, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.0.0")}, nil)
	m.key("4")
	answer(m, panelBackups, []ports.BackupRef{{ID: "bkp_1", At: at(time.Hour)}}, nil)
	m.key("enter")
	require.Zero(t, m.layout().list.w)
	assert.NotContains(t, shown(m), "not current")
	answer(m, panelBackups, nil, errors.New("the store did not answer"))
	assert.Contains(t, shown(m), "the store did not answer")
	assert.Regexp(t, `as of \d\d:\d\d:\d\d . not current`, shown(m))
	assertFits(t, m)
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 30})
	assert.NotContains(t, columnText(m, panePreview), "the store did not answer", "said once, above the list")
}

// What a step left word of is beside it: where a replaced identity went, why the
// way back needs a restore.
func TestAnOperationsStepsSayTheirMessages(t *testing.T) {
	m := newTestConsole(t, 170, 30, nil)
	lines := strings.Join(m.stepLines([]domain.StepRecord{
		{ID: "pull", Status: domain.StepSkipped, Message: "already satisfied"},
		{ID: "migrate", Status: domain.StepSucceeded, DurationMS: 1200, Message: "the database was migrated: going back needs a restore", NoReturn: "the database was migrated: going back needs a restore"},
		{ID: "identity", Status: domain.StepSucceeded, DurationMS: 200, Message: "the identity it replaced is kept at /var/lib/demo/old.key"},
		{ID: "replace", Status: domain.StepFailed, DurationMS: 300, Error: "disk full", NoReturn: "the volumes were replaced"},
	}, 70), "\n")
	lines = stripped(lines)
	assert.Equal(t, 1, strings.Count(lines, "going back needs a restore"))
	assert.Contains(t, lines, "disk full")
	assert.Contains(t, lines, "the volumes were replaced")
	assert.Contains(t, lines, "kept at /var/lib/demo/old.key")
	assert.NotContains(t, lines, "already satisfied", "counted instead")
}
