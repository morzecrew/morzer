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
	m.railChoose(railItem{product: "alpha"})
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
	require.Contains(t, rowText(m, "gamma"), "●")
	rest := maps.Clone(statuses)
	delete(rest, "gamma")
	machine(m, panelAllStatus, rest, map[string]error{"gamma": errors.New("runtime unreachable")})

	head := shown(m)
	for _, c := range []string{"NAME", "RELEASE", "READY TO INSTALL", "SERVICES", "HEALTH", "LAST BACKUP", "INSTALLED", "STATE"} {
		assert.Contains(t, head, c)
	}
	alpha := rowText(m, "alpha")
	assert.Contains(t, alpha, "1.0.0  → 1.1.0", "what runs, then what is ready")
	assert.Contains(t, alpha, "●✗ 1 of 2 up")
	assert.Contains(t, alpha, "✗ api", "the first check that fails")
	assert.Contains(t, alpha, "! 3 d", "an overdue backup is marked")
	assert.Contains(t, rowText(m, "beta"), "✓ 1 of 1")
	assert.Contains(t, rowText(m, "beta"), "● 1 of 1 up")
	gamma := rowText(m, "gamma")
	assert.NotContains(t, gamma, "●", "a failed status draws no service as current")
	assert.Contains(t, head, "could not read gamma: runtime unreachable")
	assertFits(t, m)

	// The rail's state line: the release, the one ready, and the verdict.
	rail := stripped(strings.Join(m.railPane(m.layout().rect(paneRail)), "\n"))
	assert.Contains(t, rail, "1.0.0 → 1.1.0 · worker down")
	press(m, "3")
	assert.Contains(t, stripped(strings.Join(m.railPane(m.layout().rect(paneRail)), "\n")), "1.0.0 → 1.1.0 · worker down",
		"a tab that reads no status keeps the rail as read last")
	m.railChoose(railItem{product: "beta"})
	assert.NotContains(t, rowText(m, "alpha"), "worker down", "one installation chosen reads only its own")
}

// Row 74: Needs you lists one line per thing to act on, in the matrix's
// order, and Enter or a click on a line's button presses it.
func TestNeedsYouListsWhatToActOnAndPressesIt(t *testing.T) {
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

	var lines []string
	for _, r := range m.listRows(needsList) {
		lines = append(lines, stripped(strings.Join(r.cells, " ")))
	}
	require.Equal(t, []string{
		"beta update held, needs you [Open]",
		"gamma worker down [Open services]",
		"alpha 1.1.0 ready to install [Review update]",
		"alpha newest backup 3 d old [Back up now]",
	}, trimButtons(lines), "attention first, as the matrix sorts")

	press(m, "tab")
	require.Equal(t, paneNeeds, m.focused())
	assert.Contains(t, stripped(strings.Join(m.listRows(needsList)[0].cells, " ")), "Open  enter", "the chosen line's button says enter")
	press(m, "j")
	press(m, "j")
	drain(m, m.key("enter"))
	require.Len(t, f.reviewed, 1)
	assert.Equal(t, update.Args, f.reviewed[0].Args, "the line's own command is reviewed")
	assert.Equal(t, "alpha", m.acting.product, "for the line's installation")
	press(m, "esc")

	// A click on a line moves to it; on its button, presses it.
	r := m.layout().rect(paneNeeds)
	y := r.y + 2 + 1 // the border, the header, then the second line
	pressAt(m, r.x+4, y)
	assert.Empty(t, m.selected, "a click off the button only moves to the line")
	row, _ := m.currentRow(needsList)
	require.Equal(t, "gamma/service/app-worker-1", row.key)
	widths := m.columnWidths(needsColumns(), m.listRows(needsList), r.w-2)
	pressAt(m, r.x+1+3+widths[0]+2+widths[1]+2+1, y)
	assert.Equal(t, "gamma", m.selected, "its button opens the installation")
	assert.Equal(t, viewServices, m.nav.view, "on its services")

	quiet := everyConsole(t, nil)
	machine(quiet, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "1.1.0")}, nil)
	assert.Equal(t, []string{"alpha 1.1.0 ready to install"}, trimButtons(needLines(quiet)), "a console that only reads draws no review")
	machine(quiet, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "")}, nil)
	assert.Contains(t, stripped(strings.Join(quiet.needsPane(quiet.layout().rect(paneNeeds)), "\n")), "nothing needs you")
}

func needLines(m *consoleModel) []string {
	var lines []string
	for _, r := range m.listRows(needsList) {
		lines = append(lines, stripped(strings.Join(r.cells, " ")))
	}
	return lines
}

// trimButtons draws each line's button as [label], whatever its ground.
func trimButtons(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		l = strings.TrimSpace(l)
		for _, b := range []string{"Open services", "Open", "Review update", "Back up now"} {
			if strings.HasSuffix(l, " "+b) {
				l = strings.TrimSuffix(l, " "+b) + " [" + b + "]"
				break
			}
		}
		out[i] = strings.Join(strings.Fields(l), " ")
	}
	return out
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
	assert.Contains(t, shown(m), "INSTALLATION")
	press(m, "j")
	press(m, "j")
	assert.Equal(t, "worker", m.cursorServiceName())
	press(m, "enter")
	assert.Equal(t, "beta", m.selected, "enter opens it in its installation")
	assert.Equal(t, viewServices, m.nav.view, "on the same tab")
	answer(m, panelStatus, statuses["beta"], nil)
	assert.Equal(t, "worker", m.cursorServiceName(), "on the same service")

	press(m, "esc")
	press(m, "4")
	require.Empty(t, m.selected)
	backups := m.listRows(int(viewBackups))
	require.Len(t, backups, 2)
	assert.Contains(t, stripped(strings.Join(backups[0].cells, " ")), "bkp_old ! 3 d")
	assert.Contains(t, stripped(strings.Join(backups[1].cells, " ")), "none listed")
	assert.Contains(t, shown(m), "Backups !1", "the tab counts the overdue")
	assert.Contains(t, stripped(m.railAttention(m.installationRows())), "1 old backup", "and the rail")
	drain(m, m.key("b"))
	require.Len(t, f.reviewed, 1, "b backs up the row's installation")
	assert.Equal(t, "alpha", m.acting.product)
	press(m, "esc")
	press(m, "enter")
	assert.Equal(t, "alpha", m.selected)
	assert.Equal(t, viewBackups, m.nav.view)
	assert.True(t, m.observation(panelKey{"alpha", panelBackups}).pending, "its backups are read from its engine")

	press(m, "esc")
	press(m, "3")
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{
		"alpha": {{Version: domain.MustParseVersion("0.9.0")}, {Version: domain.MustParseVersion("1.1.0"), Staged: true},
			{Version: domain.MustParseVersion("1.0.0"), Current: true}, {Version: domain.MustParseVersion("0.8.0")}},
		"beta": {{Version: domain.MustParseVersion("2.0.0"), Current: true}},
	}, nil)
	releases := m.listRows(int(viewReleases))
	require.Len(t, releases, 2, "one row per installation")
	assert.Equal(t, "alpha 1.0.0 → 1.1.0 — 0.9.0, 0.8.0", strings.Join(strings.Fields(stripped(strings.Join(releases[0].cells, " "))), " "))
	assert.Contains(t, shown(m), "NEWEST FOUND")
	assert.Contains(t, shown(m), "↑ Update to 1.1.0  u", "the row's button")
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
	assert.True(t, narrow.nav.opened, "a narrow first enter reads the row's detail")
	assert.Empty(t, narrow.selected)
	assert.Contains(t, shown(narrow), "enter list its backups")
	press(narrow, "enter")
	assert.Equal(t, "alpha", narrow.selected, "then opens it in its installation")
}

// Row 30: every installation's Activity has an INSTALLATION column and the
// chips, moved by [ and ] and a click.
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
	assert.Contains(t, shown(m), "INSTALLATION")
	assert.Contains(t, shown(m), "[all]  running   updates   backups   failed")
	assert.Equal(t, []string{"op_r", "op_u", "op_b", "op_z"}, keys())
	for _, want := range [][]string{{"op_r"}, {"op_u", "op_z"}, {"op_b"}, {"op_b"}, {"op_r", "op_u", "op_b", "op_z"}} {
		press(m, "]")
		assert.Equal(t, want, keys(), "chip %s", activityChips[m.nav.chip])
	}
	press(m, "[")
	assert.Equal(t, "failed", activityChips[m.nav.chip], "[ goes back, round the end")

	r := m.layout().rect(paneTable)
	labels := m.chipLabels()
	x := r.x + 1
	for _, l := range labels[:2] {
		x += len(stripped(l)) + 1
	}
	pressAt(m, x+1, r.y+1)
	assert.Equal(t, "updates", activityChips[m.nav.chip], "a click chooses the chip under it")

	m.railChoose(railItem{product: "alpha"})
	assert.NotContains(t, shown(m), "running   updates", "one installation's Activity has no chips")
	assert.NotContains(t, shown(m), "INSTALLATION")
}

// Rows 56 and 73: an overdue backup, as status says it, is counted on its own:
// on the rail, on the Backups tab, and not again as something to look at.
func TestAnOldBackupIsCountedOnItsOwn(t *testing.T) {
	m := everyConsole(t, nil)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", ""), "beta": summary("beta", "2.0.0", "")}, nil)
	machine(m, panelAllStatus, map[string]ops.Status{
		"alpha": {Product: "alpha", LastBackup: stored, BackupOverdue: true, Problems: []string{"the most recent backup is 72h0m0s old"}},
		"beta":  {Product: "beta", LastBackup: stored, Problems: []string{"the release has no channel"}},
	}, nil)
	attention := stripped(m.railAttention(m.installationRows()))
	assert.Equal(t, "1 to look at · 1 old backup", attention, "the old backup alone is not also something to look at")
	assert.Contains(t, shown(m), "Backups !1")

	one := newTestConsole(t, 180, 44, nil)
	listed(one, entries("solo"), nil)
	answer(one, panelStatus, ops.Status{Product: "solo", InstallationID: "inst_solo", LastBackup: stored, BackupOverdue: true}, nil)
	assert.Contains(t, shown(one), "Backups !1", "one installation's tab marks its own")
}

// p3: a run started in one installation and ended with every installation
// chosen still rolls back, its own installation.
func TestARunEndedUnderEveryInstallationRollsBackItsOwn(t *testing.T) {
	m, f := runningConsole(t, []ReviewStep{{ID: "recreate-services", Description: "Re-create web", WillRun: true}})
	m.railChoose(railItem{})
	require.Empty(t, m.selected)
	emit(t, m, event(events.Event{Kind: events.KindOperationStarted, OpID: "op_1", StepCount: 1, Steps: []string{"Re-create web"}}),
		startedAs("recreate-services", 0, 1, "Re-create web"), finished("recreate-services", 8*time.Second, nil),
		event(events.Event{Kind: events.KindOperationFinished, OpID: "op_1", Status: "succeeded", Duration: 9 * time.Second}))
	m.now = func() time.Time { return consoleClock.Add(time.Second) }
	ended(t, m, `{"ok":true}`, nil)
	k := panelKey{"demo", panelStatus}
	m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, value: demoStatus(), at: m.now()})
	assert.Contains(t, shown(m), "z roll back to 1.1.0")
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
	press(m, "tab")
	require.Equal(t, paneNeeds, m.focused())
	drain(m, m.key("enter"))
	require.NotNil(t, m.acting)
	assert.Contains(t, stripped(strings.Join(m.reviewLines(80), "\n")), "~8 s", "the steps' times from alpha's journal")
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
	assert.Contains(t, shown(m), "↑ Update to 1.1.0  u", "the release kept after a rollback")
	drain(m, m.key("u"))
	require.Len(t, f.reviewed, 1)
	assert.Equal(t, update.Args, f.reviewed[0].Args)
	press(m, "esc")

	press(m, "4")
	machine(m, panelAllStatus, map[string]ops.Status{"alpha": {Product: "alpha", LastBackup: stored}}, nil)
	assert.Contains(t, shown(m), "Copy id  y")
	press(m, "y")
	assert.Contains(t, m.outcome, "copied: bkp_old")
}

// A chip that would hide the operation opened from the Overview's activity is
// set aside until Esc, and given back.
func TestAnOperationOpenedFromTheOverviewIsShownWhateverTheChip(t *testing.T) {
	m := everyConsole(t, nil)
	machine(m, panelAllHistory, map[string]ops.History{"alpha": {Operations: []domain.OperationRecord{
		{ID: "op_u", Type: domain.OpTypeUpdate, Status: domain.StatusSucceeded, StartedAt: at(time.Hour)},
		{ID: "op_b", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, StartedAt: at(2 * time.Hour)},
	}}}, nil)
	press(m, "5")
	press(m, "]")
	press(m, "]")
	press(m, "]")
	require.Equal(t, "backups", activityChips[m.nav.chip])
	press(m, "1")
	press(m, "tab")
	press(m, "tab")
	require.Equal(t, paneOps, m.focused())
	press(m, "enter")
	require.Equal(t, viewActivity, m.nav.view)
	row, ok := m.currentRow(int(viewActivity))
	require.True(t, ok)
	assert.Equal(t, "alpha/op_u", row.key, "the update chosen, not hidden by the backups chip")
	press(m, "esc")
	assert.Equal(t, viewOverview, m.nav.view)
	assert.Equal(t, "backups", activityChips[m.nav.chip], "the chip is given back")
}

// On the smallest console, Needs you with a line to act on draws that line.
func TestNeedsYouDrawsALineOnTheSmallestConsole(t *testing.T) {
	m := everyConsole(t, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
	beta := summary("beta", "2.0.0", "")
	beta.NeedsAttention = []domain.OperationRecord{{ID: "op_held", Type: domain.OpTypeUpdate, Status: domain.StatusManualIntervention}}
	machine(m, panelSummaries, map[string]ops.Summary{"beta": beta}, nil)
	assert.Contains(t, stripped(strings.Join(m.needsPane(m.layout().rect(paneNeeds)), "\n")), "update held")
	assertFits(t, m)
}

// A summary whose last read failed is not current: Needs you lists nothing
// from it, while the matrix says it is not current.
func TestNeedsYouListsNothingFromASummaryNotCurrent(t *testing.T) {
	m := everyConsole(t, nil)
	beta := summary("beta", "2.0.0", "2.1.0")
	beta.NeedsAttention = []domain.OperationRecord{{ID: "op_held", Type: domain.OpTypeUpdate, Status: domain.StatusManualIntervention}}
	machine(m, panelSummaries, map[string]ops.Summary{"beta": beta}, nil)
	require.Len(t, m.listRows(needsList), 2)
	machine(m, panelSummaries, map[string]ops.Summary{"beta": beta}, map[string]error{"beta": errors.New("state locked")})
	assert.Empty(t, m.listRows(needsList))
	assert.Contains(t, rowText(m, "beta"), "not current: state locked")
}

// On a short console the activity pane, focused, takes from Needs you the
// room to draw a line Enter can open.
func TestAShortConsoleDrawsALineInTheFocusedPane(t *testing.T) {
	for _, c := range []struct {
		h       int
		running bool
	}{{16, false}, {17, false}, {18, true}} {
		t.Run(fmt.Sprintf("80x%d running %t", c.h, c.running), func(t *testing.T) {
			shortConsoleDrawsALine(t, c.h, c.running)
		})
	}
}

// shortConsoleDrawsALine is the test at height h, with an operation running,
// whose head lines over the journal take room too, where running.
func shortConsoleDrawsALine(t *testing.T, h int, running bool) {
	m := everyConsole(t, nil)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: h})
	beta := summary("beta", "2.0.0", "")
	beta.NeedsAttention = []domain.OperationRecord{{ID: "op_held", Type: domain.OpTypeUpdate, Status: domain.StatusManualIntervention}}
	machine(m, panelSummaries, map[string]ops.Summary{"beta": beta}, nil)
	journal := []domain.OperationRecord{{ID: "op_u", Type: domain.OpTypeUpdate, Status: domain.StatusSucceeded, StartedAt: at(time.Hour)}}
	if running {
		journal = append(journal, domain.OperationRecord{ID: "op_r", Type: domain.OpTypeRestart, Status: domain.StatusRunning,
			StartedAt: at(time.Minute)})
	}
	machine(m, panelAllHistory, map[string]ops.History{"alpha": {Operations: journal}}, nil)
	press(m, "tab")
	require.Equal(t, paneNeeds, m.focused())
	assert.Contains(t, stripped(strings.Join(m.needsPane(m.layout().rect(paneNeeds)), "\n")), "update held", "80x%d", h)
	press(m, "tab")
	require.Equal(t, paneOps, m.focused())
	pane := stripped(strings.Join(m.opsPane(m.layout().rect(paneOps)), "\n"))
	assert.Contains(t, pane, "OPERATION", "80x%d: the journal's header", h)
	assert.Regexp(t, `\n│ *\S* *(update|restart) +alpha`, pane, "80x%d: the journal's row", h)
	assertFits(t, m)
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
	press(m, "enter")
	require.Equal(t, "beta", m.selected)
	answer(m, panelStatus, statuses["beta"], nil)
	assert.Len(t, m.listRows(int(viewServices)), 2, "beta's services, though no row names beta")
	press(m, "esc")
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
	require.Contains(t, rowText(m, "alpha"), "worker down")
	k := panelKey{"", panelAllStatus}
	m.Update(consoleTickMsg(consoleClock))
	require.True(t, m.observation(k).pending)
	m.Update(slotExpiredMsg(m.observation(k).slot))
	assert.NotContains(t, rowText(m, "alpha"), "worker down", "a read that failed as a whole")

	other := everyConsole(t, nil)
	machine(other, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "")}, nil)
	machine(other, panelAllStatus, map[string]ops.Status{"alpha": {Product: "alpha", InstallationID: "inst_old",
		Services: []ports.ServiceState{svcDown}}}, nil)
	assert.NotContains(t, rowText(other, "alpha"), "worker down", "another installation's status")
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

// Needs you filtered to nothing says so, not that nothing needs you.
func TestNeedsYouFilteredToNothingSaysSo(t *testing.T) {
	m := everyConsole(t, nil)
	machine(m, panelSummaries, map[string]ops.Summary{"beta": summary("beta", "2.0.0", "2.1.0")}, nil)
	m.nav.filter[needsList] = "zzz"
	pane := stripped(strings.Join(m.needsPane(m.layout().rect(paneNeeds)), "\n"))
	assert.Contains(t, pane, "no row matches the filter")
	assert.NotContains(t, pane, "nothing needs you")
}

// A review opened from every installation reads that installation's status
// for what it keeps; failed, ctrl+p offers that installation's commands.
func TestAReviewFromEveryInstallationIsOfItsInstallation(t *testing.T) {
	update := ConsoleAction{Label: "update", Args: []string{"update", "--to=1.1.0"}}
	f := &fakeAct{actions: []ConsoleAction{update, backup}, review: ConsoleReview{Plan: "would run", Passed: true}}
	m := everyConsole(t, f)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "1.1.0")}, nil)
	machine(m, panelAllStatus, map[string]ops.Status{"alpha": {Product: "alpha", CurrentRelease: release("1.0.0")}}, nil)
	press(m, "tab")
	drain(m, m.key("enter"))
	require.NotNil(t, m.acting)
	assert.Contains(t, stripped(strings.Join(m.reviewLines(100), "\n")), "it keeps 1.0.0", "alpha's status")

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

// l on every installation's Services opens the service's log in its
// installation, with or without the button drawn.
func TestLOnEveryInstallationsServicesOpensItsLog(t *testing.T) {
	m := everyConsole(t, nil)
	press(m, "2")
	machine(m, panelAllStatus, map[string]ops.Status{"beta": {Product: "beta", Services: []ports.ServiceState{svcUp}}}, nil)
	require.NotNil(t, m.openServiceLog())
	assert.Equal(t, "beta", m.selected)
	assert.True(t, m.nav.logs)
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
