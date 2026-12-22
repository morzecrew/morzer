package tty

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
)

var (
	restartWeb = ConsoleAction{Label: "restart web", Args: []string{"restart", "--", "web"},
		Line: "morzer --product=demo restart -- web", Service: "web", Does: "re-creates web only; api keeps serving"}
	stopAll = ConsoleAction{Label: "stop", Args: []string{"stop"}, Line: "morzer --product=demo stop", CopyOnly: true}
)

// T5: a command off the allowlist is offered only as its line. Enter and tab
// copy it; nothing reviews or runs it.
func TestACopyOnlyRowIsCopiedNeverRun(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup, stopAll}}
	m := actingConsole(t, f)
	press(m, "ctrl+p")
	for _, r := range "stop" {
		press(m, string(r))
	}
	view := shown(m)
	assert.Contains(t, view, "copy "+m.g().dot+" morzer --product=demo stop")
	assert.Contains(t, view, "not run from the console")

	for _, k := range []string{"enter", "tab"} {
		cmd := press(m, k)
		require.NotNil(t, cmd, k)
		assert.Equal(t, tea.SetClipboard("morzer --product=demo stop")(), cmd(), "%s copies the line", k)
	}
	assert.Empty(t, f.reviewed, "a copy-only row is never reviewed")
	assert.Contains(t, shown(m), "copied: morzer --product=demo stop")
	assert.Nil(t, m.startReview(1), "nor started by its index")
}

// Without a controller, ctrl+p still holds the views; a opens nothing.
func TestThePaletteHoldsTheViewsWhenTheConsoleOnlyObserves(t *testing.T) {
	m := newTestConsole(t, 120, 40, nil)
	listed(m, entries("demo"), nil)
	assert.Nil(t, m.key("a"))
	assert.Nil(t, m.acting)
	m.key("ctrl+p")
	require.NotNil(t, m.acting)
	for _, r := range "backups" {
		m.key(string(r))
	}
	view := shown(m)
	assert.Contains(t, view, "│  Go to ", "under its group, which the filter matches too")
	assert.Regexp(t, `▌ backups +4 *│`, view, "with its number key")
	m.key("enter")
	assert.Nil(t, m.acting)
	assert.Equal(t, viewBackups, m.nav.view)
}

// The : bar goes to a view or a tab by alias or name; tab completes, and a
// name that is no view is said, with the bar kept open to mend it.
func TestTheColonBarJumpsByName(t *testing.T) {
	m := newTestConsole(t, 120, 40, nil)
	listed(m, entries("demo"), nil)
	m.key(":")
	for _, r := range "svc" {
		m.key(string(r))
	}
	m.key("enter")
	assert.Equal(t, viewServices, m.nav.view)
	assert.Equal(t, inputNone, m.nav.input)

	m.key(":")
	m.key("f")
	m.key("l")
	m.key("tab")
	assert.Equal(t, "fleet", m.nav.typed)
	m.key("enter")
	assert.Equal(t, viewFleet, m.nav.view)

	m.key(":")
	m.key("c")
	m.key("f")
	m.key("g")
	m.key("enter")
	assert.Equal(t, viewOverview, m.nav.view)
	assert.Equal(t, tabConfig, m.tab())

	m.key(":")
	m.key("x")
	m.key("enter")
	assert.Equal(t, inputJump, m.nav.input)
	assert.Contains(t, shown(m), "nothing is called that")
	m.key("esc")
	assert.Equal(t, inputNone, m.nav.input)

	// An installation by name, and a prefix that names two things says so.
	listed(m, entries("demo", "docs"), nil)
	m.jumpTo(viewFleet)
	m.key(":")
	for _, r := range "docs" {
		m.key(string(r))
	}
	m.key("enter")
	assert.Equal(t, viewFleet, m.nav.view, "the tab stays where the installation has it")
	assert.Equal(t, "docs", m.selected)
	items := m.places()
	assert.Equal(t, place{product: "docs", view: viewFleet}, items[m.placeAt(items)], "and the places are on it")

	m.key(":")
	m.key("d")
	m.key("o")
	m.key("enter")
	assert.Contains(t, shown(m), "that begins doctor, installation docs")
	m.key("c")
	m.key("enter")
	assert.Equal(t, inputNone, m.nav.input, "doc is Doctor's alias exactly, whatever docs begins with")
	assert.Equal(t, tabDoctor, m.tab())
}

func servicesConsole(t *testing.T, f *fakeAct) *consoleModel {
	t.Helper()
	m := actingConsole(t, f)
	// Wide enough for the service's preview beside the list.
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo", CurrentRelease: release("1.2.0"),
		Services: []ports.ServiceState{{Name: "web", State: "running"}, {Name: "api", State: "running"}}}, nil)
	answer(m, panelHistory, ops.History{Operations: []domain.OperationRecord{
		{ID: "op_r", Type: domain.OpTypeRestart, Status: domain.StatusSucceeded, Flags: map[string]string{"services": "web"},
			StartedAt: at(time.Hour), FinishedAt: domain.Time{Time: at(time.Hour).Add(12 * time.Second)}},
	}}, nil)
	m.jumpTo(viewServices)
	return m
}

// Decision 18: R restarts the service under the cursor, through its review,
// and says what it costs from the journal's last restart of it.
func TestRRestartsTheServiceUnderTheCursorThroughItsReview(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup, restartWeb}, review: ConsoleReview{Passed: true, Steps: []ReviewStep{
		{ID: "preflight", Description: "check the installation", WillRun: true},
		{ID: "recreate-services", Description: "re-create web", WillRun: true},
	}}}
	m := servicesConsole(t, f)
	l := m.nav.list(int(viewServices))
	for i, r := range m.listRows(int(viewServices)) {
		if strings.Contains(r.key, "web") {
			l.cursor, l.key = i, r.key
		}
	}
	require.Equal(t, "web", m.cursorServiceName())
	assert.Contains(t, previewText(m), "Restart down for about 12 s", "what it cost the last time")
	assert.Contains(t, buttonsOf(m), "Restart web  R")
	m.nav.help = true
	assert.Contains(t, shown(m), "restart web · ~12 s down")
	m.nav.help = false

	if next := press(m, "R"); next != nil {
		m.Update(next())
	}
	require.Len(t, f.reviewed, 1, "R goes straight to the review")
	assert.Equal(t, restartWeb.Args, f.reviewed[0].Args)
	view := shown(m)
	assert.Contains(t, view, "re-creates web only; api keeps serving")
	assert.Contains(t, view, "› Restart web  enter")
}

// The review draws the command's own plan, numbered, with each step's time
// from the journal, and the run's phases where every step can be placed.
func TestTheReviewDrawsThePlanAndWhenItHurts(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{restartWeb}, review: ConsoleReview{Passed: true,
		Plan: "  + [1/3] check the installation\n  = [2/3] pull images  (already present)\n  + [3/3] re-create web\n\nthis is a plan; nothing was changed\n",
		Steps: []ReviewStep{
			{ID: "preflight", Description: "check the installation", WillRun: true},
			{ID: "pull-images", Description: "pull images"},
			{ID: "recreate-services", Description: "re-create web", WillRun: true},
		}}}
	m := servicesConsole(t, f)
	answer(m, panelHistory, ops.History{Operations: []domain.OperationRecord{
		{ID: "op_r", Type: domain.OpTypeRestart, Status: domain.StatusSucceeded, Flags: map[string]string{"services": "web"},
			StartedAt: at(time.Hour), FinishedAt: domain.Time{Time: at(time.Hour).Add(14 * time.Second)}, Steps: []domain.StepRecord{
				{ID: "preflight", Status: domain.StepSucceeded, DurationMS: 2000},
				{ID: "recreate-services", Status: domain.StepSucceeded, DurationMS: 9000},
			}},
	}}, nil)
	press(m, "ctrl+p")
	press(m, "enter")
	view := shown(m)
	assert.Regexp(t, `\+ \[1/3\] check the installation +~2 s`, view, "the plan as printed, timed from the journal")
	assert.Contains(t, view, "= [2/3] pull images  (already present)")
	assert.Regexp(t, `\+ \[3/3\] re-create web +~9 s`, view)
	assert.Contains(t, view, "this is a plan; nothing was changed")
	m.closeAct()
	m.nav.help = true
	assert.Contains(t, shown(m), "restart web · ~9 s down", "the downtime is the step that re-created it")
	assert.Contains(t, view, "When it hurts")
	assert.Contains(t, view, "0:00")
	assert.Contains(t, view, "0:02")
	assert.Contains(t, view, "serving ~2 s")
	assert.Contains(t, view, "down ~9 s")
}

// p3#4: a step the bar cannot place leaves no bar rather than a guess.
func TestThePhasesAreDrawnOnlyWhereEveryStepIsPlaced(t *testing.T) {
	steps := func(ids ...string) []ReviewStep {
		var out []ReviewStep
		for _, id := range ids {
			out = append(out, ReviewStep{ID: id, WillRun: true})
		}
		return out
	}
	place, ok := phases(steps("preflight", "pre-update-backup", "start-services", "health-checks", "smoke-test"))
	assert.True(t, ok)
	assert.Equal(t, []int{phaseServing, phaseServing, phaseDown, phaseChecks, phaseChecks}, place)

	_, ok = phases(steps("create-backup", "verify-backup"))
	assert.False(t, ok, "nothing goes down: no bar")
	_, ok = phases(steps("preflight", "start-services", "something-new"))
	assert.False(t, ok, "a step after the downtime the bar cannot name")
	_, ok = phases(steps("start-services", "health-checks", "migrate"))
	assert.False(t, ok, "down again after the checks")
}

// §5.5's strip: a running operation is said on every view, by its step.
func TestARunningOperationIsSaidOnEveryView(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	machine(m, panelSummaries, map[string]ops.Summary{"demo": {Product: "demo", Running: &domain.OperationRecord{
		ID: "op_u", Type: domain.OpTypeUpdate, Status: domain.StatusRunning, StartedAt: at(time.Minute),
		Steps: []domain.StepRecord{{ID: "preflight", Status: domain.StepSucceeded}, {ID: "pull-images", Status: domain.StepRunning}},
	}}}, nil)
	for v := range viewCount {
		m.jumpTo(v)
		lines := strings.Split(shown(m), "\n")
		require.Len(t, lines, 30, viewNames[v])
		assert.Contains(t, lines[len(lines)-2], "update demo · pull-images · 1:00", viewNames[v])
	}
}

// A phase far longer than the others leaves each of them room, and the bar
// its width: a last phase given what the first left drew a negative width.
func TestTheBarFitsALongPhaseBesideShortOnes(t *testing.T) {
	m := newTestConsole(t, 80, 24, nil)
	steps := []ReviewStep{
		{ID: "preflight", WillRun: true},
		{ID: "recreate-services", WillRun: true},
		{ID: "health-checks", WillRun: true},
	}
	took := []time.Duration{50 * time.Second, time.Second, time.Second}
	for _, tc := range []struct {
		name  string
		width int
	}{
		{name: "74 columns", width: 74},
		{name: "40 columns", width: 40},
		{name: "26 columns", width: 26},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lines []string
			require.NotPanics(t, func() { lines = m.phaseBar(steps, took, []bool{true, true, true}, tc.width) })
			require.Len(t, lines, 5)
			bar := ansi.Strip(lines[2])
			assert.Equal(t, max(3*8, tc.width-2), ui.Width(bar))
			for _, run := range strings.FieldsFunc(bar, func(r rune) bool { return r == ' ' }) {
				assert.NotEmpty(t, run)
			}
		})
	}
}

// An update's review names the release it keeps to return to, and does not
// promise a rollback a migration may refuse.
func TestAnUpdatesReviewDoesNotPromiseTheRollback(t *testing.T) {
	update := ConsoleAction{Label: "update to 1.3.0", Args: []string{"update", "--to=1.3.0"}, Line: "morzer --product=demo update --to=1.3.0"}
	f := &fakeAct{actions: []ConsoleAction{update}, review: ConsoleReview{Passed: true}}
	m := actingConsole(t, f)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	v, err := domain.ParseVersion("1.2.0")
	require.NoError(t, err)
	answer(m, panelStatus, ops.Status{Product: "demo", CurrentRelease: &domain.ReleaseRecord{Version: v}}, nil)
	press(m, "ctrl+p")
	press(m, "enter")
	view := shown(m)
	assert.Contains(t, view, "it keeps 1.2.0 to roll back to, if the migrations can be undone")
	assert.NotContains(t, view, "it can roll back to")
}

// The bar forgets a miss once it is opened again or its text completed; an
// installation named as an alias is reached by `installation <name>`; and
// :cfg opens the preview where the console shows one pane.
func TestTheColonBarMendsItsMissAndReachesEveryName(t *testing.T) {
	m := newTestConsole(t, 120, 40, nil)
	listed(m, entries("demo", "svc"), nil)
	typeIn := func(s string) {
		for _, r := range s {
			m.key(string(r))
		}
	}
	m.key(":")
	typeIn("x")
	m.key("enter")
	require.Contains(t, shown(m), "nothing is called that")
	m.key("esc")
	m.key(":")
	assert.NotContains(t, shown(m), "nothing is called that", "a new bar says no old miss")
	typeIn("x")
	m.key("enter")
	m.key("backspace")
	typeIn("fl")
	m.key("tab")
	assert.Equal(t, "fleet", m.nav.typed)
	assert.NotContains(t, shown(m), "nothing is called that", "completed text is not the text that missed")
	m.key("esc")

	m.key(":")
	typeIn("fleet")
	m.key("enter")
	assert.Equal(t, inputJump, m.nav.input)
	assert.Equal(t, "Fleet is one installation's: choose one first", m.nav.jumpMiss, "every installation has no Fleet")
	m.key("esc")
	m.goScope("demo")
	m.key(":")
	typeIn("svc")
	m.key("enter")
	assert.Equal(t, viewServices, m.nav.view, "the alias keeps its view")
	m.key(":")
	typeIn("installation sv")
	m.key("tab")
	assert.Equal(t, "installation svc", m.nav.typed)
	m.key("enter")
	assert.Equal(t, inputNone, m.nav.input)
	assert.Equal(t, "svc", m.selected, "the installation named as an alias is reached")

	narrow := newTestConsole(t, 80, 24, nil)
	listed(narrow, entries("demo"), nil)
	narrow.key(":")
	for _, r := range "cfg" {
		narrow.key(string(r))
	}
	narrow.key("enter")
	assert.Equal(t, tabConfig, narrow.tab())
	assert.Contains(t, columnText(narrow, paneTable), "›")
}

// The strip keeps an operation it last read as running beside a read that
// failed, and says it is not current: the operation may have ended.
func TestTheStripSaysARunningOperationItCouldNotReadAgainIsNotCurrent(t *testing.T) {
	m := newTestConsole(t, 120, 40, nil)
	listed(m, entries("demo"), nil)
	running := ops.Summary{Product: "demo", Running: &domain.OperationRecord{ID: "op_u", Type: domain.OpTypeUpdate,
		Status: domain.StatusRunning, StartedAt: at(0)}}
	machine(m, panelSummaries, map[string]ops.Summary{"demo": running}, nil)
	require.Contains(t, m.stripLine(), "update demo")
	assert.NotContains(t, m.stripLine(), "not current")

	machine(m, panelSummaries, map[string]ops.Summary{}, map[string]error{"demo": errors.New("state is locked")})
	assert.Contains(t, m.stripLine(), "update demo", "kept, as a panel keeps its last good value")
	assert.Contains(t, m.stripLine(), "not current")

	k := panelKey{"", panelSummaries}
	m.Update(panelMsg{slot: m.observation(k).slot, key: k, err: errors.New("cannot list"), at: consoleClock})
	assert.Contains(t, m.stripLine(), "not current", "a read of no installation at all is not current either")
}

// A timed step's line wraps as an untimed one does, its time beside the
// first line: none of what the dry run printed is cut.
func TestATimedPlanLineWrapsWhole(t *testing.T) {
	long := "render the secrets into /run/demo/secrets for the services that read them at start, end-of-line-word"
	f := &fakeAct{actions: []ConsoleAction{restartWeb}, review: ConsoleReview{Passed: true,
		Plan:  "  + [1/1] " + long + "\n",
		Steps: []ReviewStep{{ID: "render-secrets", Description: long, WillRun: true}}}}
	m := servicesConsole(t, f)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 40})
	answer(m, panelHistory, ops.History{Operations: []domain.OperationRecord{
		{ID: "op_r", Type: domain.OpTypeRestart, Status: domain.StatusSucceeded, StartedAt: at(time.Hour),
			Flags: map[string]string{"services": "web"},
			Steps: []domain.StepRecord{{ID: "render-secrets", Status: domain.StepSucceeded, DurationMS: 3000}}},
	}}, nil)
	press(m, "ctrl+p")
	press(m, "enter")
	view := shown(m)
	assert.Contains(t, view, "end-of-line-word", "the end of a timed line is not cut")
	assert.Regexp(t, `\+ \[1/1\] render the secrets.* +~3 s`, view, "the time beside its first line")
}

// A palette longer than the overlay scrolls its rows and keeps the filter
// and the selected command's details in view.
func TestALongPaletteKeepsTheSelectedCommandInView(t *testing.T) {
	actions := []ConsoleAction{backup}
	for i := range 14 {
		name := fmt.Sprintf("svc%02d", i)
		actions = append(actions, ConsoleAction{Label: "restart " + name, Args: []string{"restart", "--", name},
			Line: "morzer --product=demo restart -- " + name, Service: name, Does: "re-creates " + name})
	}
	f := &fakeAct{actions: actions}
	m := actingConsole(t, f)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	press(m, "ctrl+p")
	view := shown(m)
	assert.Contains(t, view, "$ morzer --product=demo backup", "the selected command, whole")
	assert.Contains(t, view, "> ", "the filter line")
	for range 10 {
		press(m, "down")
	}
	view = shown(m)
	assert.Contains(t, view, "$ morzer --product=demo restart -- svc09")
	assert.Contains(t, view, "re-creates svc09")
	assert.Contains(t, view, "restart svc09")
	assertFits(t, m)
}

// The strip is cut to the terminal, not wrapped: "not current" comes before
// what grows with the installation's name and step, so it stays in view.
func TestAStaleRunningOperationSaysSoOnANarrowStrip(t *testing.T) {
	name := strings.Repeat("w", 63)
	m := newTestConsole(t, 80, 24, nil)
	listed(m, entries(name), nil)
	machine(m, panelSummaries, map[string]ops.Summary{name: {Product: name, Running: &domain.OperationRecord{
		ID: "op_u", Type: domain.OpTypeUpdate, Status: domain.StatusRunning, StartedAt: at(time.Minute),
		Steps: []domain.StepRecord{{ID: "pull-images", Status: domain.StepRunning}},
	}}}, nil)
	machine(m, panelSummaries, map[string]ops.Summary{}, map[string]error{name: errors.New("state is locked")})
	lines := strings.Split(shown(m), "\n")
	require.Len(t, lines, 24)
	assert.Contains(t, lines[len(lines)-2], "not current")
}

// A command whose description is longer than the palette has room for keeps
// its line and what it says of it whole; the description is cut, marked,
// and read whole in the review.
func TestALongDescriptionIsCutAndTheCommandKept(t *testing.T) {
	var names []string
	for i := range 40 {
		names = append(names, fmt.Sprintf("svc%09d", i+1))
	}
	every := ConsoleAction{Label: "restart every service", Args: []string{"restart"}, CopyOnly: true,
		Line: "morzer --product=demo restart", Does: "re-creates " + strings.Join(names, ", ") + ": every one is down while it is re-created"}
	m := actingConsole(t, &fakeAct{actions: []ConsoleAction{backup, every}})
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 16})
	press(m, "ctrl+p")
	press(m, "down")
	view := shown(m)
	assert.Contains(t, view, "restart every service", "the selected row")
	assert.Contains(t, view, "$ morzer --product=demo restart", "the command, whole")
	assert.Contains(t, view, "enter or tab copies it", "what it says of the command")
	assert.Contains(t, view, "svc000000001")
	assert.NotContains(t, view, "every one is down", "the description is cut")
	assert.Contains(t, view, "…")
	assertFits(t, m)
}

// A restore point is named as what it keeps, never as a backup: a rollback
// takes none (#855). A pre-update backup is still the backup taken first.
func TestTheReviewNamesARestorePointAsWhatItKeeps(t *testing.T) {
	m := newTestConsole(t, 120, 40, nil)
	m.acting = &acting{product: "demo"}
	keep := ReviewStep{ID: "restore-point", Description: "keep 1.3.0 to bring back on failure", WillRun: true}
	lines := stripped(strings.Join(m.reviewSafety(ConsoleReview{Steps: []ReviewStep{keep}}), "\n"))
	assert.Contains(t, lines, "keep 1.3.0 to bring back on failure")
	assert.NotContains(t, lines, "backup", "a rollback was said to take a backup")

	backup := ReviewStep{ID: "pre-update-backup", Description: "back up before updating", WillRun: true}
	lines = stripped(strings.Join(m.reviewSafety(ConsoleReview{Steps: []ReviewStep{backup, keep}}), "\n"))
	assert.Contains(t, lines, "a backup is taken first: back up before updating")
}
