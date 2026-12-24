package tty

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
)

// journalEntry is one operation, and the installation that journalled it.
type journalEntry struct {
	product string
	rec     domain.OperationRecord
}

// journal is every installation's journal, newest first, from the machine
// read: the Operations view spans the machine (decision 7).
func (m *consoleModel) journal() []journalEntry {
	var out []journalEntry
	if k := m.journalKey(); k.product != "" {
		h, _ := m.peek(k).value.(ops.History)
		for _, rec := range h.Operations {
			out = append(out, journalEntry{k.product, rec})
		}
		return out
	}
	all, _ := m.peek(panelKey{"", panelAllHistory}).value.(perInstallation[ops.History])
	for product, h := range all.values {
		for _, rec := range h.Operations {
			out = append(out, journalEntry{product, rec})
		}
	}
	slices.SortStableFunc(out, func(a, b journalEntry) int {
		if r := b.rec.StartedAt.Compare(a.rec.StartedAt.Time); r != 0 {
			return r
		}
		return strings.Compare(a.product, b.product)
	})
	return out
}

// journalKey is the read the journal shown comes from: the chosen
// installation's own, which another's slow read cannot hold up, or the
// machine's for every installation.
func (m *consoleModel) journalKey() panelKey {
	if m.selected != "" {
		return panelKey{m.selected, panelHistory}
	}
	return panelKey{"", panelAllHistory}
}

func opLevel(rec domain.OperationRecord) level {
	switch {
	case rec.Status == domain.StatusRunning:
		return levelRunning
	case rec.Status == domain.StatusSucceeded && rec.DryRun:
		return levelIdle
	case rec.Status == domain.StatusSucceeded:
		return levelOK
	}
	return levelFail
}

func (m *consoleModel) operationColumns() []column {
	if m.selected == "" {
		return []column{{least: firstCol}, {least: secondCol}, {flex: true}, {right: true}, {right: true}}
	}
	return []column{{least: firstCol}, {least: secondCol, flex: true}, {right: true}, {right: true}}
}

// activityChips are Activity's filter chips (spec 0085 row 30).
var activityChips = []string{"all", "running", "updates", "backups", "failed"}

// inChip says an operation of typ at lvl is in the chip chosen.
func (m *consoleModel) inChip(typ domain.OperationType, lvl level) bool {
	switch activityChips[m.nav.chip] {
	case "running":
		return lvl == levelRunning
	case "updates":
		// morzer's own update with an installation's (row 84).
		return typ == domain.OpTypeUpdate || typ == domain.OpTypeRollback || typ == domain.OpTypeManagerUpdate
	case "backups":
		return typ == domain.OpTypeBackup || typ == domain.OpTypeRestore
	case "failed":
		return lvl == levelFail
	}
	return true
}

// filters are the chips of the place shown, and which is chosen: none where it has
// none.
func (m *consoleModel) filters() ([]string, *int) {
	switch m.nav.view {
	case viewActivity:
		return activityChips, &m.nav.chip
	case viewConfig:
		return configChips, &m.nav.configChip
	}
	return nil, nil
}

func (m *consoleModel) moveChip(step int) {
	if names, at := m.filters(); at != nil {
		*at = ((*at+step)%len(names) + len(names)) % len(names)
	}
}

// chipLabels are the chips drawn, the one chosen on the accent.
func (m *consoleModel) chipLabels() []string {
	p := m.palette
	names, at := m.filters()
	out := make([]string, len(names))
	for i, c := range names {
		c = capital(c)
		switch {
		case i != *at:
			out[i] = " " + p.Secondary(c) + " "
		case !p.Colour:
			out[i] = "[" + c + "]"
		default:
			out[i] = paint(p.Text(" "+c+" "), p.Selected())
		}
	}
	return out
}

func (m *consoleModel) chipLine() string { return strings.Join(m.chipLabels(), " ") }

// chipClick chooses the chip drawn at x, the first from the column from.
func (m *consoleModel) chipClick(from, x int) tea.Cmd {
	for i, l := range m.chipLabels() {
		to := from + ui.Width(l)
		if x >= from && x < to {
			_, chosen := m.filters()
			*chosen = i
			return nil
		}
		from = to + 1
	}
	return nil
}

// operationRows are the journal's, the scope's own (row 4); chipped, those
// in the chip chosen.
func (m *consoleModel) operationRows(chipped bool) []row {
	entries := m.journal()
	rows := make([]row, 0, len(entries)+1)
	if r, ok := m.runRow(); ok && (!chipped || m.inChip(opTypeOf(m.run.action.Args), levelRunning)) {
		// The run in place first (row 16), its journal row its own.
		rows = append(rows, r)
	}
	for _, e := range entries {
		if m.selected != "" && e.product != m.selected || m.runsOwn(e) {
			continue
		}
		lvl := opLevel(e.rec)
		if chipped && !m.inChip(e.rec.Type, lvl) {
			continue
		}
		cells := []string{m.palette.Text(string(e.rec.Type))}
		if m.selected == "" {
			cells = append(cells, m.palette.Text(clean(e.product)))
		}
		took := ""
		if lvl != levelRunning && !e.rec.FinishedAt.IsZero() {
			took = m.palette.Secondary(clock(e.rec.DurationAt(m.now())))
		}
		rows = append(rows, row{
			key: e.product + "/" + e.rec.ID, product: e.product, label: string(e.rec.Type) + " " + clean(e.product), level: lvl, when: e.rec.StartedAt.Time,
			cells: append(cells, m.opSays(e.rec, lvl), took, m.palette.Secondary(m.when(e.rec.StartedAt.Time))),
		})
	}
	return rows
}

// opSays is what an operation did, or why it did not: the release it went to,
// from which one where they differ (spec 0086 row 11), and its error.
func (m *consoleModel) opSays(rec domain.OperationRecord, lvl level) string {
	p := m.palette
	var parts []string
	if rec.DryRun {
		parts = append(parts, p.Secondary("dry run"))
	}
	if s := m.opRelease(rec); s != "" {
		parts = append(parts, p.Text(s))
	}
	if s := opProblem(rec); s != "" {
		parts = append(parts, m.tone(lvl)(clean(oneLine(s))))
	}
	return strings.Join(parts, p.Secondary(", "))
}

// opRelease is the releases an operation went between: both only where they are
// known and differ.
func (m *consoleModel) opRelease(rec domain.OperationRecord) string {
	from, to := rec.From, rec.To
	switch {
	case from.IsZero() && to.IsZero():
		return ""
	case to.IsZero():
		return clean(from.String())
	case from.IsZero(), from.Equal(to):
		return clean(to.String())
	}
	return clean(from.String()) + " " + m.g().arrow + " " + clean(to.String())
}

// opProblem is one phrase for an operation that did not just succeed.
func opProblem(rec domain.OperationRecord) string {
	switch {
	case rec.Status == domain.StatusRunning:
		if s := currentStep(rec); s != "" {
			return "running, at " + s
		}
		return "running"
	case rec.Status == domain.StatusManualIntervention && rec.Error != nil:
		return "needs you: " + rec.Error.Message
	case rec.Status == domain.StatusManualIntervention:
		return "needs you"
	case rec.Error != nil && rec.Error.StepID != "":
		return fmt.Sprintf("%s at %s: %s", rec.Status, rec.Error.StepID, rec.Error.Message)
	case rec.Error != nil:
		return string(rec.Status) + ": " + rec.Error.Message
	case rec.Status != domain.StatusSucceeded:
		return string(rec.Status)
	}
	return ""
}

func currentStep(rec domain.OperationRecord) string {
	for i := len(rec.Steps) - 1; i >= 0; i-- {
		if rec.Steps[i].Status == domain.StepRunning {
			return rec.Steps[i].ID
		}
	}
	return ""
}

// day is when without the time, for what was days ago.
func (m *consoleModel) day(t time.Time) string {
	s := m.when(t)
	if !strings.HasPrefix(s, "today") && !strings.HasPrefix(s, "yesterday") && len(s) > 6 {
		return s[:strings.LastIndexByte(s, ' ')]
	}
	return s
}

// when is a time as the journal is read by day: the time today, the day and
// time before.
func (m *consoleModel) when(t time.Time) string {
	if t.IsZero() {
		return m.g().none
	}
	now := m.now()
	local := t.In(now.Location())
	y1, m1, d1 := now.Date()
	y2, m2, d2 := local.Date()
	switch {
	case y1 == y2 && m1 == m2 && d1 == d2:
		return "today " + local.Format("15:04")
	case now.Sub(local) < 48*time.Hour && now.AddDate(0, 0, -1).Day() == d2:
		return "yesterday " + local.Format("15:04")
	}
	return local.Format("Jan 2 15:04")
}

func (m *consoleModel) operationsTable() ([]column, string, *observation) {
	empty := "nothing in any installation's journal"
	if m.selected != "" {
		empty = "nothing in this installation's journal"
	}
	return m.operationColumns(), empty, m.peek(m.journalKey())
}

// operationLines are one operation in full: when, what it went between, its
// error, and its steps, each with a bar of its time.
func (m *consoleModel) operationLines(e journalEntry, width int) []string {
	p, rec := m.palette, e.rec
	when := m.when(rec.StartedAt.Time)
	if !rec.FinishedAt.IsZero() {
		when += ", took " + clock(rec.DurationAt(m.now()))
	}
	lines := []string{p.Secondary(when), ""}
	if m.selected == "" {
		lines = append(lines, m.fact("Of", p.Text(clean(e.product))))
	}
	if s := m.opRelease(rec); s != "" {
		lines = append(lines, m.fact("Release", p.Text(s)))
	}
	if rec.DryRun {
		lines = append(lines, m.fact("Kind", p.Text("dry run")))
	}
	if len(lines) > 2 {
		lines = append(lines, "")
	}
	if rec.Error != nil {
		lines = append(append(lines, m.operationError(rec.Error)...), "")
	}
	lines = append(lines, m.stepLines(rec.Steps, width)...)
	return append(lines, "", p.Secondary(clean(rec.ID)))
}

// operationError is why an operation failed, and its hint.
func (m *consoleModel) operationError(err *domain.Error) []string {
	if err == nil {
		return nil
	}
	lines := []string{m.palette.Fail(clean(err.Message))}
	if err.Hint != "" {
		lines = append(lines, m.palette.Secondary(clean(err.Hint)))
	}
	return lines
}

// stepLines are an operation's steps with their times, those that had nothing
// to do counted in one line.
func (m *consoleModel) stepLines(steps []domain.StepRecord, width int) []string {
	p, g := m.palette, m.g()
	name, idle, longest := 0, 0, time.Duration(0)
	for _, s := range steps {
		if s.Status == domain.StepSkipped {
			idle++
			continue
		}
		name = max(name, ui.Width(clean(s.ID)))
		longest = max(longest, time.Duration(s.DurationMS)*time.Millisecond)
	}
	name = min(name, max(8, width-3-8))
	room := width - 3 - name - 2 - 6 - 2
	var lines []string
	for _, s := range steps {
		if s.Status == domain.StepSkipped {
			continue
		}
		d := time.Duration(s.DurationMS) * time.Millisecond
		took := ""
		if s.Status != domain.StepPending && s.Status != domain.StepPlanned {
			took = clock(d)
		}
		id := ui.Truncate(clean(s.ID), name, g.more)
		line := m.stepMark(s.Status) + "  " + p.Text(id) + strings.Repeat(" ", name-ui.Width(id)) + "  " + p.Secondary(fmt.Sprintf("%6s", took))
		if n := barCells(d, longest, min(24, room)); n > 0 {
			line += "  " + p.Faint(strings.Repeat(m.barGlyph(), n))
		}
		lines = append(lines, line)
		if s.Error != "" {
			lines = append(lines, "   "+p.Fail(clean(oneLine(s.Error))))
		}
		// What it left word of, or why nothing goes back past it.
		if said := cmp.Or(s.Message, s.NoReturn); said != "" {
			lines = append(lines, "   "+p.Secondary(clean(oneLine(said))))
		}
	}
	if idle > 0 {
		lines = append(lines, "   "+p.Secondary(fmt.Sprintf("%d more had nothing to do", idle)))
	}
	return lines
}

// barCells is how many of room cells d takes, longest taking them all; none for
// what took no time worth a cell.
func barCells(d, longest time.Duration, room int) int {
	if longest < time.Second || room < 4 {
		return 0
	}
	return int((float64(d)/float64(longest))*float64(room) + 0.5)
}

func (m *consoleModel) barGlyph() string {
	if m.palette.Unicode {
		return "▄"
	}
	return "="
}

func (m *consoleModel) stepMark(s domain.StepStatus) string {
	p, sym := m.palette, m.palette.Symbols
	switch s {
	case domain.StepSucceeded:
		return p.Secondary(sym.OK)
	case domain.StepRunning:
		return p.Accent(sym.Active)
	case domain.StepSkipped:
		return p.Secondary(sym.Skipped)
	case domain.StepFailed, domain.StepInterrupted:
		return p.Fail(sym.Fail)
	case domain.StepCompensated:
		return p.Warn(sym.Compensated)
	}
	return p.Secondary(sym.Pending)
}
