package tty

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// everyConsole is every installation's scope over alpha, beta and gamma,
// acting where f is given.
func everyConsole(t *testing.T, f *fakeAct) *consoleModel {
	t.Helper()
	m := newTestConsole(t, 180, 44, nil)
	if f != nil {
		f.dir = t.TempDir()
		m.act = f.act(t)
	}
	listed(m, entries("alpha", "beta", "gamma"), nil)
	require.Empty(t, m.selected)
	return m
}

var (
	svcUp   = ports.ServiceState{Name: "web", Container: "app-web-1", State: "running", Health: ports.HealthHealthy}
	svcDown = ports.ServiceState{Name: "worker", Container: "app-worker-1", State: "exited"}
	stored  = &ops.BackupSummary{ID: "bkp_old", At: at(72 * time.Hour), Size: 4 << 20}
)

// summary is an installation with release current, and staged where given.
func summary(product, current, staged string) ops.Summary {
	s := ops.Summary{Product: product, InstallationID: "inst_" + product,
		Current: &domain.ReleaseRecord{Version: domain.MustParseVersion(current), InstalledAt: at(48 * time.Hour)}}
	if staged != "" {
		s.Staged = &domain.UpdateCandidate{Version: domain.MustParseVersion(staged)}
	}
	return s
}

// Row 72: every installation's status is read one after another, each given
// the one read's time, and only while a tab that draws it is shown.
func TestEveryInstallationsStatusIsReadOneAfterAnother(t *testing.T) {
	m := everyConsole(t, nil)
	var (
		mu        sync.Mutex
		read      []string
		deadlines []time.Duration
	)
	m.reads.Status = func(ctx context.Context, p string) (ops.Status, error) {
		mu.Lock()
		defer mu.Unlock()
		read = append(read, p)
		d, ok := ctx.Deadline()
		if !ok {
			d = time.Now().Add(time.Hour)
		}
		deadlines = append(deadlines, time.Until(d))
		return ops.Status{Product: p}, nil
	}
	k := panelKey{"", panelAllStatus}
	m.Update(consoleTickMsg(consoleClock))
	assert.True(t, m.observation(k).pending, "Overview asks for it")
	assert.Equal(t, 3*consoleTimeout, m.observation(k).bound, "its place is held for each installation's read")

	m.observation(k).pending = false
	clear(m.slots)
	batch, ok := m.readMachine(panelAllStatus)().(tea.BatchMsg)
	require.True(t, ok)
	msg, ok := batch[0]().(panelMsg)
	require.True(t, ok)
	assert.Equal(t, []string{"alpha", "beta", "gamma"}, read, "one after another, in the inventory's order")
	for _, d := range deadlines {
		assert.LessOrEqual(t, d, consoleTimeout, "each read is given one read's time")
	}
	m.Update(msg)
	assert.False(t, m.observation(k).pending)
	m.Update(consoleTickMsg(consoleClock))
	assert.True(t, m.observation(k).pending, "asked again on the first tick after it ended")

	for _, tab := range []string{"3", "5"} {
		press(m, tab)
		m.observation(k).pending = false
		clear(m.slots)
		m.Update(consoleTickMsg(consoleClock))
		assert.False(t, m.observation(k).pending, "tab %s draws no installation's status", tab)
	}
	for _, tab := range []string{"2", "4"} {
		press(m, tab)
		m.Update(consoleTickMsg(consoleClock))
		assert.True(t, m.observation(k).pending, "tab %s draws them", tab)
	}
	m.goScope("alpha")
	m.observation(k).pending = false
	clear(m.slots)
	m.Update(consoleTickMsg(consoleClock))
	assert.False(t, m.observation(k).pending, "one installation reads its own status alone")
}

// Row 26: the matrix's columns, from the rows' reads and each status; a status
// that failed is named, and draws nothing as current.
func TestTheMatrixSaysEachInstallationsServicesHealthAndBackup(t *testing.T) {
	m := everyConsole(t, nil)
	machine(m, panelSummaries, map[string]ops.Summary{
		"alpha": summary("alpha", "1.0.0", "1.1.0"), "beta": summary("beta", "2.0.0", ""), "gamma": summary("gamma", "3.0.0", ""),
	}, nil)
	statuses := map[string]ops.Status{
		"alpha": {Product: "alpha", Services: []ports.ServiceState{svcUp, svcDown},
			Health:     []ports.HealthResult{{Name: "home", OK: true}, {Name: "api", OK: false}},
			LastBackup: stored, BackupOverdue: true, Problems: []string{"the most recent backup is 72h0m0s old"}},
		"beta":  {Product: "beta", Services: []ports.ServiceState{svcUp}, Health: []ports.HealthResult{{Name: "home", OK: true}}},
		"gamma": {Product: "gamma", Services: []ports.ServiceState{svcUp}},
	}
	machine(m, panelAllStatus, statuses, nil)
	require.Contains(t, rowText(m, "gamma"), "1 of 1 up")
	rest := maps.Clone(statuses)
	delete(rest, "gamma")
	machine(m, panelAllStatus, rest, map[string]error{"gamma": errors.New("runtime unreachable")})

	head := shown(m)
	for _, c := range []string{"Name", "Runs", "Services", "Checks", "Backup"} {
		assert.Contains(t, head, c)
	}
	alpha := rowText(m, "alpha")
	assert.Contains(t, alpha, "✗  alpha", "marked as what is worst in it")
	assert.Contains(t, alpha, "1.0.0")
	assert.Contains(t, alpha, "1 of 2 up")
	assert.Contains(t, alpha, "api fails", "the first check that fails")
	assert.Contains(t, alpha, "3 d", "its newest backup's age")
	assert.Contains(t, rowText(m, "beta"), "1 of 1 up")
	assert.Contains(t, rowText(m, "beta"), "1 of 1", "its checks")
	gamma := rowText(m, "gamma")
	assert.NotContains(t, gamma, "up", "a failed status draws no service as current")
	assert.Contains(t, head, "could not read gamma: runtime unreachable")
	assertFits(t, m)

	places := func() string { return stripped(strings.Join(placeText(m), "\n")) }
	assert.Regexp(t, `✗ alpha\s*\n\s*✓ beta`, places(), "the places mark each")
	press(m, "3")
	assert.Contains(t, places(), "✗ alpha", "a view that reads no status keeps the marks as read last")
	m.goScope("beta")
	assert.NotContains(t, places(), "✗ alpha", "one installation chosen reads only its own")
}

// Spec 0086 row 23: an installation's detail says what needs you there, the worst
// first, with the buttons that act on it, then the one that opens it.
func TestAnInstallationsDetailSaysWhatNeedsYouAndActsOnIt(t *testing.T) {
	update := ConsoleAction{Label: "update", Args: []string{"update", "--to=1.1.0"}}
	f := &fakeAct{actions: []ConsoleAction{update, backup}}
	m := everyConsole(t, f)
	held := domain.OperationRecord{ID: "op_held", Type: domain.OpTypeUpdate, Status: domain.StatusManualIntervention}
	beta := summary("beta", "2.0.0", "")
	beta.NeedsAttention = []domain.OperationRecord{held}
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "1.1.0"), "beta": beta, "gamma": summary("gamma", "3.0.0", "")}, nil)
	machine(m, panelAllStatus, map[string]ops.Status{
		"alpha": {Product: "alpha", LastBackup: stored, BackupOverdue: true},
		"gamma": {Product: "gamma", Services: []ports.ServiceState{svcDown}},
	}, nil)
	assert.Contains(t, shown(m), "3 of 3 need you")

	assert.Contains(t, previewText(m), "update held, needs you", "beta first, held")
	assert.Equal(t, []string{"Open it  o"}, buttonsOf(m))
	press(m, "j")
	assert.Contains(t, previewText(m), "worker down")
	assert.Equal(t, []string{"Read worker's log  l", "Restart worker  R", "Open it  o"}, buttonsOf(m))
	press(m, "j")
	assert.Regexp(t, `its newest backup is 3 d old.*1.1.0 is ready to install`, previewText(m), "both of alpha's")
	assert.Equal(t, []string{"Back up now  b", "Update to 1.1.0  u", "Open it  o"}, buttonsOf(m))

	presses(m, "enter", "right")
	drain(m, m.key("enter"))
	require.Len(t, f.reviewed, 1)
	assert.Equal(t, update.Args, f.reviewed[0].Args, "Enter on the row, then on its second button")
	assert.Equal(t, "alpha", m.acting.product, "for the row's installation")
	press(m, "esc")

	press(m, "esc")
	press(m, "k")
	press(m, "l")
	require.NotNil(t, m.nav.log)
	assert.Equal(t, "gamma", m.nav.log.product, "the log is its installation's")
	assert.Empty(t, m.selected, "and is read from where it was asked for")
	press(m, "esc")
	assert.Contains(t, previewText(m), "worker down", "which esc goes back to")

	quiet := everyConsole(t, nil)
	machine(quiet, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "1.1.0")}, nil)
	assert.Contains(t, previewText(quiet), "1.1.0 is ready to install")
	assert.Equal(t, []string{"Open it  o"}, buttonsOf(quiet), "a console that only reads offers no review")
	machine(quiet, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "")}, nil)
	assert.NotContains(t, shown(quiet), "need you")
}

// Rows 27 to 29: every installation's Services, Backups and Releases, one
// row per service or installation, each opened in its installation.
func TestEveryInstallationsListsOpenInTheirInstallation(t *testing.T) {
	update := ConsoleAction{Label: "update", Args: []string{"update", "--to=1.1.0"}}
	f := &fakeAct{actions: []ConsoleAction{update, backup}}
	m := everyConsole(t, f)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "1.1.0"), "beta": summary("beta", "2.0.0", "")}, nil)
	statuses := map[string]ops.Status{
		"alpha": {Product: "alpha", Services: []ports.ServiceState{svcUp}, LastBackup: stored, BackupOverdue: true},
		"beta":  {Product: "beta", Services: []ports.ServiceState{svcUp, svcDown}},
	}
	press(m, "2")
	machine(m, panelAllStatus, statuses, nil)
	rows := m.listRows(int(viewServices))
	require.Len(t, rows, 3, "every installation's services")
	assert.NotEqual(t, rows[0].key, rows[1].key, "one container name in two installations is two rows")
	assert.Contains(t, shown(m), "Installation")
	press(m, "j")
	press(m, "j")
	assert.Equal(t, "worker", m.cursorServiceName())
	press(m, "o")
	assert.Equal(t, "beta", m.selected, "o opens it in its installation")
	assert.Equal(t, viewServices, m.nav.view, "on the same tab")
	answer(m, panelStatus, statuses["beta"], nil)
	assert.Equal(t, "worker", m.cursorServiceName(), "on the same service")

	presses(m, "esc", "esc")
	press(m, "4")
	require.Empty(t, m.selected)
	backups := m.listRows(int(viewBackups))
	require.Len(t, backups, 2)
	assert.Contains(t, stripped(strings.Join(backups[0].cells, " ")), "3 d bkp_old")
	assert.Contains(t, stripped(strings.Join(backups[1].cells, " ")), "none listed")
	assert.Regexp(t, `Backups +!`, stripped(strings.Join(placeText(m), "\n")), "the place marks the overdue")
	drain(m, m.key("b"))
	require.Len(t, f.reviewed, 1, "b backs up the row's installation")
	assert.Equal(t, "alpha", m.acting.product)
	press(m, "esc")
	press(m, "o")
	assert.Equal(t, "alpha", m.selected)
	assert.Equal(t, viewBackups, m.nav.view)
	assert.True(t, m.observation(panelKey{"alpha", panelBackups}).pending, "its backups are read from its engine")

	presses(m, "esc", "esc")
	press(m, "3")
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{
		"alpha": {{Version: domain.MustParseVersion("0.9.0")}, {Version: domain.MustParseVersion("1.1.0"), Staged: true},
			{Version: domain.MustParseVersion("1.0.0"), Current: true}, {Version: domain.MustParseVersion("0.8.0")}},
		"beta": {{Version: domain.MustParseVersion("2.0.0"), Current: true}},
	}, nil)
	releases := m.listRows(int(viewReleases))
	require.Len(t, releases, 2, "one row per installation")
	assert.Equal(t, "alpha 1.0.0 1.1.0 — 0.9.0, 0.8.0", strings.Join(strings.Fields(stripped(strings.Join(releases[0].cells, " "))), " "))
	assert.Contains(t, shown(m), "Newest found")
	assert.Contains(t, buttonsOf(m), "Update to 1.1.0  u", "the row's button")
	drain(m, m.key("u"))
	require.Len(t, f.reviewed, 2)
	assert.Equal(t, update.Args, f.reviewed[1].Args)
	assert.Equal(t, "alpha", m.acting.product)
	press(m, "esc")
	press(m, "j")
	assert.NotContains(t, shown(m), "Update to", "beta has nothing staged")

	narrow := everyConsole(t, nil)
	narrow.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	press(narrow, "4")
	machine(narrow, panelAllStatus, statuses, nil)
	press(narrow, "enter")
	assert.Zero(t, narrow.layout().list.w, "on a narrow terminal its detail is in the list's place")
	assert.Empty(t, narrow.selected)
	assert.Contains(t, shown(narrow), "Open it")
	press(narrow, "o")
	assert.Equal(t, "alpha", narrow.selected, "then it opens in its installation")
}

// Row 30: Activity's chips, moved by [ and ] and a click, of every installation
// and of one.
func TestActivitysChipsChooseWhatEveryInstallationsJournalShows(t *testing.T) {
	m := everyConsole(t, nil)
	press(m, "5")
	machine(m, panelAllHistory, map[string]ops.History{
		"alpha": {Operations: []domain.OperationRecord{
			{ID: "op_u", Type: domain.OpTypeUpdate, Status: domain.StatusSucceeded, StartedAt: at(time.Hour)},
			{ID: "op_r", Type: domain.OpTypeRestart, Status: domain.StatusRunning, StartedAt: at(time.Minute)},
		}},
		"beta": {Operations: []domain.OperationRecord{
			{ID: "op_b", Type: domain.OpTypeBackup, Status: domain.StatusFailed, StartedAt: at(2 * time.Hour)},
			{ID: "op_z", Type: domain.OpTypeRollback, Status: domain.StatusSucceeded, StartedAt: at(3 * time.Hour)},
		}},
	}, nil)
	keys := func() []string {
		var out []string
		for _, r := range m.listRows(int(viewActivity)) {
			_, id, _ := strings.Cut(r.key, "/")
			out = append(out, id)
		}
		return out
	}
	assert.Regexp(t, `rollback +beta`, columnText(m, paneTable), "each row names its installation")
	assert.Contains(t, shown(m), "[All]  Running   Updates   Backups   Failed")
	assert.Equal(t, []string{"op_r", "op_u", "op_b", "op_z"}, keys())
	for _, want := range [][]string{{"op_r"}, {"op_u", "op_z"}, {"op_b"}, {"op_b"}, {"op_r", "op_u", "op_b", "op_z"}} {
		press(m, "]")
		assert.Equal(t, want, keys(), "chip %s", activityChips[m.nav.chip])
	}
	press(m, "[")
	assert.Equal(t, "failed", activityChips[m.nav.chip], "[ goes back, round the end")

	y := 0
	x := 0
	for i, l := range strings.Split(shown(m), "\n") {
		if at := strings.Index(l, "Updates"); at >= 0 {
			y, x = i, len([]rune(l[:at]))
			break
		}
	}
	pressAt(m, x+1, y)
	assert.Equal(t, "updates", activityChips[m.nav.chip], "a click chooses the chip under it")

	m.goScope("alpha")
	assert.Contains(t, shown(m), "Running  [Updates]", "one installation's Activity has them too")
}

// Row 73: an installation whose backup is overdue, as status says it, is marked
// for a look, and so is its Backups place.
func TestAnOldBackupIsMarked(t *testing.T) {
	m := everyConsole(t, nil)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", ""), "beta": summary("beta", "2.0.0", "")}, nil)
	machine(m, panelAllStatus, map[string]ops.Status{
		"alpha": {Product: "alpha", LastBackup: stored, BackupOverdue: true},
		"beta":  {Product: "beta", LastBackup: stored},
	}, nil)
	places := stripped(strings.Join(placeText(m), "\n"))
	assert.Contains(t, places, "! alpha")
	assert.Contains(t, places, "✓ beta", "as old, and allowed to be")
	assert.Regexp(t, `Backups +!`, places)
	assert.Contains(t, shown(m), "1 of 3 needs you")

	one := newTestConsole(t, 180, 44, nil)
	listed(one, entries("solo"), nil)
	answer(one, panelStatus, ops.Status{Product: "solo", InstallationID: "inst_solo", LastBackup: stored, BackupOverdue: true}, nil)
	assert.Regexp(t, `Backups +!`, stripped(strings.Join(placeText(one), "\n")), "one installation's marks its own")
	assert.Contains(t, tableLine(t, one, "Backup "), "older than its policy allows")
}

// p3: a run started in one installation and ended with every installation
// chosen still rolls back, its own installation.
func TestARunEndedUnderEveryInstallationRollsBackItsOwn(t *testing.T) {
	m, f := runningConsole(t, []ReviewStep{{ID: "recreate-services", Description: "Re-create web", WillRun: true}})
	m.goScope("")
	require.Empty(t, m.selected)
	emit(t, m, event(events.Event{Kind: events.KindOperationStarted, OpID: "op_1", StepCount: 1, Steps: []string{"Re-create web"}}),
		startedAs("recreate-services", 0, 1, "Re-create web"), finished("recreate-services", 8*time.Second, nil),
		event(events.Event{Kind: events.KindOperationFinished, OpID: "op_1", Status: "succeeded", Duration: 9 * time.Second}))
	m.now = func() time.Time { return consoleClock.Add(time.Second) }
	ended(t, m, `{"ok":true}`, nil)
	k := panelKey{"demo", panelStatus}
	m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, value: demoStatus(), at: m.now()})
	assert.Contains(t, columnText(m, paneRail), "✓ Backup", "marked where it is")
	drain(m, m.openRun())
	assert.Contains(t, buttonsOf(m), "Roll back to 1.1.0  z")
	f.actions = append(f.actions, ConsoleAction{Label: "rollback to 1.1.0", Args: []string{"rollback", "--to=1.1.0"}})
	drain(m, m.key("z"))
	require.NotNil(t, m.acting, "z reviews the rollback")
	assert.Equal(t, "demo", m.acting.product, "of the run's own installation")
	assert.Equal(t, []string{"rollback", "--to=1.1.0"}, f.reviewed[len(f.reviewed)-1].Args)
}

// A review or a run under every installation is costed from its own
// installation's journal: its step times and the time left.
func TestEveryInstallationsReviewIsCostedFromItsOwnJournal(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup}, review: ConsoleReview{Plan: "would run", Passed: true, Steps: backupPlan}}
	m := everyConsole(t, f)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "")}, nil)
	machine(m, panelAllStatus, map[string]ops.Status{"alpha": {Product: "alpha", LastBackup: stored, BackupOverdue: true}}, nil)
	machine(m, panelAllHistory, map[string]ops.History{"alpha": {Operations: []domain.OperationRecord{{ID: "op_0",
		Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, Steps: []domain.StepRecord{
			{ID: "take", Status: domain.StepSucceeded, DurationMS: 3000}, {ID: "verify", Status: domain.StepSucceeded, DurationMS: 5000}}}}}}, nil)
	drain(m, m.key("b"))
	require.NotNil(t, m.acting)
	assert.Contains(t, shown(m), "about 8 s", "the steps' times from alpha's journal")
	press(m, "y")
	require.NotNil(t, m.run)
	left, ok := m.runLeft()
	require.True(t, ok, "the time left under every installation")
	assert.Equal(t, 8*time.Second, left)
}

// Row 7: every installation's Releases offers u on the newer release a
// rollback kept; Backups copies the row's newest backup's id.
func TestEveryInstallationsRowsUpdateToAKeptReleaseAndCopyTheNewestBackup(t *testing.T) {
	update := ConsoleAction{Label: "update", Args: []string{"update", "--to=1.1.0"}}
	f := &fakeAct{actions: []ConsoleAction{update, backup}}
	m := everyConsole(t, f)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "")}, nil)
	press(m, "3")
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{"alpha": {
		{Version: domain.MustParseVersion("1.0.0"), Current: true}, {Version: domain.MustParseVersion("1.1.0")}}}, nil)
	assert.Contains(t, buttonsOf(m), "Update to 1.1.0  u", "the release kept after a rollback")
	drain(m, m.key("u"))
	require.Len(t, f.reviewed, 1)
	assert.Equal(t, update.Args, f.reviewed[0].Args)
	press(m, "esc")

	press(m, "4")
	machine(m, panelAllStatus, map[string]ops.Status{"alpha": {Product: "alpha", LastBackup: stored}}, nil)
	assert.Contains(t, buttonsOf(m), "Copy its id  y")
	press(m, "y")
	assert.Contains(t, m.outcome, "copied: bkp_old")
}

// A chip that would hide the held operation opened from the Overview is set aside
// until Esc, and given back.
func TestAnOperationOpenedFromTheOverviewIsShownWhateverTheChip(t *testing.T) {
	m := newTestConsole(t, 180, 44, nil)
	listed(m, entries("alpha"), nil)
	held := domain.OperationRecord{ID: "op_u", Type: domain.OpTypeUpdate, Status: domain.StatusManualIntervention, StartedAt: at(time.Hour),
		Error: &domain.Error{Message: "the new release did not answer"}}
	answer(m, panelStatus, ops.Status{Product: "alpha", InstallationID: "inst_alpha", CurrentRelease: release("1.0.0"),
		NeedsAttention: []ops.Attention{{OperationRecord: held, Remedy: "morzer update --resume"}}}, nil)
	answer(m, panelHistory, ops.History{Operations: []domain.OperationRecord{held,
		{ID: "op_b", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, StartedAt: at(2 * time.Hour)}}}, nil)
	presses(m, "5", "]", "]", "]")
	require.Equal(t, "backups", activityChips[m.nav.chip])
	press(m, "1")
	assert.Equal(t, prefixHeld+"op_u", m.overviewRow(), "the Overview opens on what needs you")
	assert.Contains(t, previewText(m), "the new release did not answer")
	assert.Contains(t, previewText(m), "morzer update --resume", "and what clears it")
	presses(m, "enter", "enter")
	require.Equal(t, viewActivity, m.nav.view)
	row, ok := m.currentRow(int(viewActivity))
	require.True(t, ok)
	assert.Equal(t, "alpha/op_u", row.key, "the update, not hidden by the backups chip")
	press(m, "esc")
	assert.Equal(t, viewOverview, m.nav.view)
	assert.Equal(t, "backups", activityChips[m.nav.chip], "the chip is given back")
}

// A summary whose last read failed is not current: nothing is offered from it,
// and its detail says so.
func TestNothingIsOfferedFromASummaryNotCurrent(t *testing.T) {
	m := everyConsole(t, nil)
	beta := summary("beta", "2.0.0", "2.1.0")
	beta.NeedsAttention = []domain.OperationRecord{{ID: "op_held", Type: domain.OpTypeUpdate, Status: domain.StatusManualIntervention}}
	machine(m, panelSummaries, map[string]ops.Summary{"beta": beta}, nil)
	require.Contains(t, previewText(m), "2.1.0 is ready to install")
	machine(m, panelSummaries, map[string]ops.Summary{"beta": beta}, map[string]error{"beta": errors.New("state locked")})
	assert.Contains(t, previewText(m), "not current: state locked")
	assert.NotContains(t, previewText(m), "is ready to install")
	assert.Contains(t, rowText(m, "beta"), "!  beta", "marked for a look")
}

// On the smallest console the list still draws its names and rows, and Enter the
// row's detail with its buttons.
func TestTheSmallestConsoleDrawsARowAndItsButtons(t *testing.T) {
	for _, size := range [][2]int{{60, 16}, {80, 16}, {80, 19}, {80, 20}, {110, 16}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := everyConsole(t, nil)
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			beta := summary("beta", "2.0.0", "")
			beta.NeedsAttention = []domain.OperationRecord{{ID: "op_held", Type: domain.OpTypeUpdate, Status: domain.StatusManualIntervention}}
			machine(m, panelSummaries, map[string]ops.Summary{"beta": beta}, nil)
			assert.Contains(t, rowText(m, "beta"), "2.0.0")
			assertFits(t, m)
			press(m, "enter")
			assert.Contains(t, shown(m), "[› Open it  enter]")
			assert.Contains(t, shown(m), "update held")
			assertFits(t, m)
		})
	}
}

// A filter on every installation's rows is set aside when a row opens in its
// installation, and given back on the way out.
func TestARowOpenedFromAFilterIsShownInItsInstallation(t *testing.T) {
	m := everyConsole(t, nil)
	press(m, "2")
	statuses := map[string]ops.Status{
		"alpha": {Product: "alpha", Services: []ports.ServiceState{svcUp}},
		"beta":  {Product: "beta", Services: []ports.ServiceState{svcUp, svcDown}},
	}
	machine(m, panelAllStatus, statuses, nil)
	m.nav.filter[int(viewServices)] = "beta"
	require.Len(t, m.listRows(int(viewServices)), 2)
	press(m, "o")
	require.Equal(t, "beta", m.selected)
	answer(m, panelStatus, statuses["beta"], nil)
	assert.Len(t, m.listRows(int(viewServices)), 2, "beta's services, though no row names beta")
	presses(m, "esc", "esc")
	require.Empty(t, m.selected)
	assert.Equal(t, "beta", m.nav.filter[int(viewServices)], "the filter is given back")
}

// An every-installation status read that failed as a whole is not drawn as
// current; nor is a status of another installation under the same name.
func TestAStatusNotCurrentIsNotDrawn(t *testing.T) {
	m := everyConsole(t, nil)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "")}, nil)
	machine(m, panelAllStatus, map[string]ops.Status{"alpha": {Product: "alpha", InstallationID: "inst_alpha",
		Services: []ports.ServiceState{svcDown}}}, nil)
	require.Contains(t, rowText(m, "alpha"), "0 of 1 up")
	k := panelKey{"", panelAllStatus}
	m.Update(consoleTickMsg(consoleClock))
	require.True(t, m.observation(k).pending)
	m.Update(slotExpiredMsg(m.observation(k).slot))
	assert.NotContains(t, rowText(m, "alpha"), "of 1 up", "a read that failed as a whole")

	other := everyConsole(t, nil)
	machine(other, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "")}, nil)
	machine(other, panelAllStatus, map[string]ops.Status{"alpha": {Product: "alpha", InstallationID: "inst_old",
		Services: []ports.ServiceState{svcDown}}}, nil)
	assert.NotContains(t, rowText(other, "alpha"), "of 1 up", "another installation's status")
}

// One status read that outlives its time does not keep the next waiting.
func TestAStatusReadThatHangsLetsTheNextBeRead(t *testing.T) {
	t.Parallel()
	m := everyConsole(t, nil)
	release := make(chan struct{})
	defer close(release)
	m.reads.Status = func(ctx context.Context, p string) (ops.Status, error) {
		if p == "alpha" {
			<-release // a check's process still closing, past the deadline
		}
		return ops.Status{Product: p}, nil
	}
	start := time.Now()
	batch, ok := m.readMachine(panelAllStatus)().(tea.BatchMsg)
	require.True(t, ok)
	done := make(chan tea.Msg, 1)
	go func() { done <- batch[0]() }()
	select {
	case msg := <-done:
		all, _ := msg.(panelMsg).value.(perInstallation[ops.Status])
		assert.Contains(t, all.values, "beta", "read after alpha's time ran out")
		assert.Error(t, all.errs["alpha"])
		assert.Less(t, time.Since(start), 2*consoleTimeout+5*time.Second)
	case <-time.After(3 * consoleTimeout):
		t.Fatal("the read waited on alpha past its time")
	}
}

// A review opened from every installation reads that installation's status
// for what it keeps; failed, ctrl+p offers that installation's commands.
func TestAReviewFromEveryInstallationIsOfItsInstallation(t *testing.T) {
	update := ConsoleAction{Label: "update", Args: []string{"update", "--to=1.1.0"}}
	f := &fakeAct{actions: []ConsoleAction{update, backup}, review: ConsoleReview{Plan: "would run", Passed: true}}
	m := everyConsole(t, f)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "1.1.0")}, nil)
	machine(m, panelAllStatus, map[string]ops.Status{"alpha": {Product: "alpha", CurrentRelease: release("1.0.0")}}, nil)
	drain(m, m.key("u"))
	require.NotNil(t, m.acting)
	assert.Contains(t, shown(m), "1.0.0 is kept", "alpha's status")

	m.acting.err = errors.New("dry run failed")
	drain(m, m.key("ctrl+p"))
	require.NotNil(t, m.acting)
	assert.Equal(t, "alpha", m.acting.product)
	var groups []string
	for _, r := range m.paletteRows() {
		groups = append(groups, r.group)
	}
	assert.Contains(t, groups, "alpha", "alpha's commands")
}

// l on every installation's Services reads the service's log, which is its
// installation's, without making that the scope; the answer lands though no
// selection owns it.
func TestLOnEveryInstallationsServicesOpensItsLog(t *testing.T) {
	m := everyConsole(t, nil)
	press(m, "2")
	machine(m, panelAllStatus, map[string]ops.Status{"beta": {Product: "beta", Services: []ports.ServiceState{svcUp}}}, nil)
	require.NotNil(t, m.key("l"))
	assert.Empty(t, m.selected)
	k := panelKey{"beta", panelLogs}
	require.True(t, m.peek(k).pending)
	m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, value: logTail{service: "web", text: "app-web-1 | ready"}, at: consoleClock})
	assert.Contains(t, shown(m), "web's log in beta")
	assert.Regexp(t, `│  ready`, shown(m), "its lines, without the prefix each has")
	press(m, "esc")
	assert.Nil(t, m.nav.log)
	assert.Equal(t, viewServices, m.nav.view, "back where it was opened")
}

// The kept release is offered, not a staged one a failed read last said.
func TestAFailedSummaryOffersNoStagedRelease(t *testing.T) {
	m := everyConsole(t, nil)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "1.2.0")}, nil)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "1.2.0")}, map[string]error{"alpha": errors.New("locked")})
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{"alpha": {
		{Version: domain.MustParseVersion("1.0.0"), Current: true}, {Version: domain.MustParseVersion("1.1.0")}}}, nil)
	v, ok := m.newerRelease("alpha")
	require.True(t, ok)
	assert.Equal(t, "1.1.0", v)
}

// A status read still going past its time is not asked again until it ends;
// the other installations are read meanwhile.
func TestAStatusReadStillGoingIsNotAskedAgain(t *testing.T) {
	m := everyConsole(t, nil)
	var (
		mu    sync.Mutex
		asked = map[string]int{}
	)
	started, release := make(chan struct{}, 1), make(chan struct{})
	defer close(release)
	m.reads.Status = func(ctx context.Context, p string) (ops.Status, error) {
		mu.Lock()
		asked[p]++
		mu.Unlock()
		if p == "alpha" {
			started <- struct{}{}
			<-release
		}
		return ops.Status{Product: p}, nil
	}
	first, ok := m.readMachine(panelAllStatus)().(tea.BatchMsg)
	require.True(t, ok)
	go first[0]()
	<-started
	clear(m.slots)
	m.observation(panelKey{"", panelAllStatus}).pending = false
	again, ok := m.readMachine(panelAllStatus)().(tea.BatchMsg)
	require.True(t, ok)
	msg, ok := again[0]().(panelMsg)
	require.True(t, ok)
	all, _ := msg.value.(perInstallation[ops.Status])
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, asked["alpha"], "alpha's read still goes")
	assert.ErrorContains(t, all.errs["alpha"], "has not ended")
	assert.Contains(t, all.values, "beta", "beta is read meanwhile")
}

// A restore's cost, offered for a row of every installation's, is that
// installation's newest backup's age.
func TestARestoreFromEveryInstallationIsCostedFromItsBackup(t *testing.T) {
	m := everyConsole(t, nil)
	machine(m, panelAllStatus, map[string]ops.Status{"alpha": {Product: "alpha", LastBackup: stored}}, nil)
	restore := ConsoleAction{Label: "restore", Args: []string{"restore", "bkp_old"}}
	assert.Equal(t, "data back 3 d", stripped(m.actionCost("alpha", restore)))
}
