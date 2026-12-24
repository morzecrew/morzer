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
	assert.Contains(t, view, "$ morzer --product=demo stop")
	assert.Contains(t, view, "not run from the console")
	assert.Contains(t, m.hints(), "enter copy it")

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
	assert.Contains(t, view, "1 found")
	assert.Regexp(t, `›    Backups +a place +4`, view, "with its number key")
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
	assert.Equal(t, viewConfig, m.nav.view)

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
	assert.Equal(t, rowDoctor, m.overviewRow())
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
	assert.Contains(t, buttonsOf(m), "Restart  R")
	m.nav.help = true
	assert.Regexp(t, `\[R\] Restart\b`, shown(m), "by its button's own label")
	m.nav.help = false
	press(m, "ctrl+p")
	assert.Regexp(t, `Restart web +~12 s down +R`, shown(m), "what it costs beside it")
	press(m, "esc")

	if next := press(m, "R"); next != nil {
		m.Update(next())
	}
	require.Len(t, f.reviewed, 1, "R goes straight to the review")
	assert.Equal(t, restartWeb.Args, f.reviewed[0].Args)
	view := shown(m)
	assert.Contains(t, view, "re-creates web only; api keeps serving")
	assert.Contains(t, view, "Restart web in demo")
	assert.Equal(t, "Restart web enter", litOff(m)[0].text)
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
	assert.Regexp(t, `Prepare +services stay up`, view)
	assert.Regexp(t, `·  check the installation +~2 s  ▄{6}\s`, view, "timed from the journal, three cells a second")
	assert.Regexp(t, `Switch +services down`, view)
	assert.Regexp(t, `·  re-create web +~9 s  ▄{27}\s`, view)
	assert.NotContains(t, view, "Check ", "no step of it runs")
	assert.Contains(t, view, "1 more has nothing to do")
	assert.NotContains(t, view, "pull images", "which it does not list")
	assert.Regexp(t, `Takes +about 11 s`, view)
	assert.Regexp(t, `Down +about 9 s  web`, view)

	press(m, "s")
	view = shown(m)
	assert.Contains(t, view, "= [2/3] pull images  (already present)", "the dry run as it was printed")
	assert.Contains(t, view, "this is a plan; nothing was changed")
	assert.Equal(t, tea.SetClipboard(m.acting.review.Plan)(), m.key("y")(), "copied as printed")
	press(m, "esc")
	assert.Equal(t, sceneReview, m.scene(), "esc is back at the review")
	press(m, "esc")
	press(m, "ctrl+p")
	assert.Regexp(t, `Restart web +~9 s down`, shown(m), "the downtime is the step that re-created it")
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
	for v := range viewRun {
		m.jumpTo(v)
		lines := strings.Split(shown(m), "\n")
		require.Len(t, lines, 30, viewNames[v])
		assert.Contains(t, lines[len(lines)-2], "update demo · pull-images · 1:00", viewNames[v])
	}
}

// A step's bar is three cells a second, and shorter for all where the longest
// would not fit: 30 cells at the most, and what the column has. Every line fits.
func TestThePlansBarsShareOneScale(t *testing.T) {
	step := func(name string, took time.Duration) planStep {
		return planStep{id: name, name: name, last: took, timed: true, progress: -1}
	}
	bars := func(m *consoleModel, width int, steps ...planStep) []int {
		lines, on := m.planLines(planList{groups: []planGroup{{steps: steps}}}, width, false)
		assert.Equal(t, -1, on, "a review has no step chosen")
		var out []int
		for _, l := range lines {
			assert.LessOrEqual(t, ui.Width(l), width, l)
			out = append(out, strings.Count(stripped(l), "▄"))
		}
		return out
	}
	m := newTestConsole(t, 170, 30, nil)
	m.acting = &acting{stage: actReview}
	assert.Equal(t, []int{12, 3, 0}, bars(m, 80, step("a", 4*time.Second), step("b", time.Second), step("c", 100*time.Millisecond)))
	assert.Equal(t, []int{30, 15, 1}, bars(m, 80, step("a", time.Minute), step("b", 30*time.Second), step("c", 2*time.Second)))
	short := bars(m, 34, step("a step with a long name", time.Minute), step("b", 30*time.Second))
	assert.Less(t, short[0], 30)
	assert.Equal(t, []int{0, 0}, bars(m, 24, step("a step with a long name", time.Minute), step("b", 30*time.Second)), "no room: no bar")
	assert.Equal(t, []int{0}, bars(m, 80, step("a", 300*time.Millisecond)), "nothing to compare")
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
	assert.Contains(t, view, "1.2.0 is kept  if the migrations can be undone")
	assert.NotContains(t, view, "can roll back")
}

// The bar forgets a miss once it is opened again or its text completed; an
// installation named as an alias is reached by `installation <name>`; and
// :cfg opens Config where the console shows one column.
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
	assert.Equal(t, viewConfig, narrow.nav.view)
	answer(narrow, panelConfig, ConsoleConfig{}, nil)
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

// A step's long name is cut in the plan, beside its time, and read whole in the
// dry run as it was printed. Below 110 columns the plan is a key away.
func TestALongStepIsReadWholeInTheDryRun(t *testing.T) {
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
	assert.Contains(t, shown(m), "1 step runs.", "counted beside the facts")
	assert.NotContains(t, shown(m), "render the secrets")
	press(m, "p")
	assert.Regexp(t, `·  render the secrets.*… +~3 s`, shown(m))
	assert.Contains(t, litOff(m)[0].text, "Restart web", "its buttons under it, lit as they were")
	assertFits(t, m)
	press(m, "s")
	assert.Contains(t, shown(m), "end-of-line-word")
	press(m, "esc")
	press(m, "p")
	assert.Contains(t, shown(m), "1 step runs.")
}

// A palette longer than its column scrolls its rows, and keeps the filter, the
// cursor's row and what it runs in view.
func TestALongPaletteKeepsTheSelectedCommandInView(t *testing.T) {
	actions := []ConsoleAction{backup}
	for i := range 14 {
		name := fmt.Sprintf("svc%02d", i)
		actions = append(actions, ConsoleAction{Label: "restart " + name, Args: []string{"restart", "--", name},
			Line: "morzer --product=demo restart -- " + name, Service: name, Does: "re-creates " + name})
	}
	m := actingConsole(t, &fakeAct{actions: actions})
	for _, size := range [][2]int{{80, 24}, {120, 30}, {170, 20}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			press(m, "ctrl+p")
			assert.Contains(t, shown(m), "$ morzer --product=demo backup", "the selected command, whole")
			press(m, "down")
			press(m, "enter")
			for range 9 {
				press(m, "down")
			}
			view := shown(m)
			assert.Contains(t, view, "Restart   / type a service")
			assert.Contains(t, view, "$ morzer --product=demo restart -- svc09")
			assert.Contains(t, view, "Re-creates svc09")
			assert.Contains(t, view, "›    svc09")
			assertFits(t, m)
			press(m, "esc")
			press(m, "esc")
		})
	}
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

// A command whose description is longer than the detail has room for is scrolled
// there, its line after it.
func TestALongDescriptionIsWhole(t *testing.T) {
	var names []string
	for i := range 40 {
		names = append(names, fmt.Sprintf("svc%09d", i+1))
	}
	every := ConsoleAction{Label: "restart every service", Args: []string{"restart"}, CopyOnly: true,
		Line: "morzer --product=demo restart", Does: "re-creates " + strings.Join(names, ", ") + ": every one is down while it is re-created"}
	m := actingConsole(t, &fakeAct{actions: []ConsoleAction{backup, every}})
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 27})
	press(m, "ctrl+p")
	presses(m, "e", "v", "e", "r", "y")
	view := shown(m)
	assert.Contains(t, view, "Restart every service", "the selected row")
	for _, part := range []string{"svc000000001", "every one is down", "$ morzer --product=demo restart", "enter copies it"} {
		assert.Contains(t, view, part)
	}
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 16})
	assertFits(t, m)
}

// A restore point is named as what it keeps, never as a backup: a rollback
// takes none (#855). A pre-update backup is still the backup taken first.
func TestTheReviewNamesARestorePointAsWhatItKeeps(t *testing.T) {
	m := newTestConsole(t, 120, 40, nil)
	m.acting = &acting{product: "demo"}
	keep := ReviewStep{ID: "restore-point", Description: "keep 1.3.0 to bring back on failure", WillRun: true}
	lines := stripped(strings.Join(m.reviewFacts(ConsoleReview{Steps: []ReviewStep{keep}}), "\n"))
	assert.Contains(t, lines, "keep 1.3.0 to bring back on failure")
	assert.NotContains(t, strings.ToLower(lines), "backup", "a rollback was said to take a backup")

	backup := ReviewStep{ID: "pre-update-backup", Description: "back up before updating", WillRun: true}
	lines = stripped(strings.Join(m.reviewFacts(ConsoleReview{Steps: []ReviewStep{backup, keep}}), "\n"))
	assert.Regexp(t, `Backup +taken first`, lines)
}
