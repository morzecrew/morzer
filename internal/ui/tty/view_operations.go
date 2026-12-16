package tty

import (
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
		return []column{{title: "OPERATION"}, {title: "INSTALLATION"}, {title: "RESULT", flex: true}, {title: "WHEN"}}
	}
	return []column{{title: "OPERATION"}, {title: "RESULT", flex: true}, {title: "WHEN"}}
}

// activityChips are Activity's filter chips with All installations chosen
// (row 30).
var activityChips = [...]string{"all", "running", "updates", "backups", "failed"}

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

func (m *consoleModel) moveChip(step int) {
	n := len(activityChips)
	m.nav.chip = ((m.nav.chip+step)%n + n) % n
}

// chipLabels are the chips drawn, the one chosen on the accent.
func (m *consoleModel) chipLabels() []string {
	p := m.palette
	out := make([]string, len(activityChips))
	for i, c := range activityChips {
		switch {
		case i != m.nav.chip:
			out[i] = " " + p.Secondary(c) + " "
		case !p.Colour:
			out[i] = "[" + c + "]"
		default:
			out[i] = " " + p.Accent(p.Bold(c)) + " "
		}
	}
	return out
}

func (m *consoleModel) chipLine() string { return strings.Join(m.chipLabels(), " ") }

// chipClick chooses the chip drawn at x on the list pane r's first line.
func (m *consoleModel) chipClick(r rect, x int) tea.Cmd {
	from := r.x + 1
	for i, l := range m.chipLabels() {
		to := from + ui.Width(l)
		if x >= from && x < to {
			m.nav.chip = i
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
		what := string(e.rec.Type) + " " + clean(e.product)
		cells := []string{m.palette.Text(what)}
		if m.selected == "" {
			cells = []string{m.palette.Text(string(e.rec.Type)), m.palette.Text(clean(e.product))}
		}
		rows = append(rows, row{
			key: e.product + "/" + e.rec.ID, product: e.product, label: what, level: lvl, when: e.rec.StartedAt.Time,
			cells: append(cells, m.tone(lvl)(clean(oneLine(m.opResult(e.rec)))), m.palette.Secondary(m.when(e.rec.StartedAt.Time))),
		})
	}
	return rows
}

// opResult is one phrase for how an operation went.
func (m *consoleModel) opResult(rec domain.OperationRecord) string {
	g := m.g()
	var out string
	switch {
	case rec.Status == domain.StatusRunning:
		out = "running"
		if s := currentStep(rec); s != "" {
			out += ", at " + s
		}
	case rec.Status == domain.StatusManualIntervention:
		out = "needs you"
		if rec.Error != nil {
			out += ": " + rec.Error.Message
		}
	case rec.Error != nil && rec.Error.StepID != "":
		out = fmt.Sprintf("%s at %s: %s", rec.Status, rec.Error.StepID, rec.Error.Message)
	case rec.Error != nil:
		out = string(rec.Status) + ": " + rec.Error.Message
	case rec.Status != domain.StatusSucceeded:
		out = string(rec.Status)
	default:
		out = "in " + ui.Elapsed(rec.DurationAt(m.now()))
	}
	if !rec.From.IsZero() || !rec.To.IsZero() {
		out = fmt.Sprintf("%s %s %s %s %s", rec.From, g.arrow, rec.To, g.dot, out)
	}
	if rec.DryRun {
		out = "dry run " + g.dot + " " + out
	}
	return out
}

func currentStep(rec domain.OperationRecord) string {
	for i := len(rec.Steps) - 1; i >= 0; i-- {
		if rec.Steps[i].Status == domain.StepRunning {
			return rec.Steps[i].ID
		}
	}
	return ""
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

// opsHead is the top of the operations pane: each operation running now and
// its steps (§5.3), from the journal.
func (m *consoleModel) opsHead() []string {
	var lines []string
	for _, e := range m.journal() {
		if e.rec.Status != domain.StatusRunning {
			continue
		}
		lines = append(lines,
			m.symbol(levelRunning)+" "+m.palette.Bold(string(e.rec.Type)+" "+clean(e.product))+"  "+
				m.palette.Secondary(clean(m.opResult(e.rec))+" "+m.g().dot+" "+ui.Elapsed(e.rec.DurationAt(m.now()))),
			"  "+m.stepStrip(e.rec))
	}
	return lines
}

// stepStrip is an operation's steps on one line: done, current, to come.
func (m *consoleModel) stepStrip(rec domain.OperationRecord) string {
	parts := make([]string, 0, len(rec.Steps))
	for _, s := range rec.Steps {
		parts = append(parts, m.stepMark(s.Status)+" "+m.palette.Text(clean(s.ID)))
	}
	return strings.Join(parts, " "+m.palette.Border(m.g().h)+" ")
}

// opsPane is the journal under the installations table.
func (m *consoleModel) opsPane(r rect) []string {
	o := m.peek(panelKey{"", panelAllHistory})
	head := m.listHead(paneOps)
	rows := m.listRows(opsList)
	body := append([]string{}, head...)
	switch {
	case len(rows) > 0:
		body = append(body, m.drawTable(m.operationColumns(), rows, opsList, r.w-2, r.h-2-len(head))...)
	case o.value == nil:
		body = append(body, m.state(o, "reading"+m.g().more)...)
	case len(m.unread(paneOps)) > 0:
		// Not empty: what could not be read is named above.
	case len(m.allRows(opsList)) > 0:
		body = append(body, m.palette.Secondary("no row matches the filter"))
	default:
		body = append(body, m.palette.Secondary("nothing in the journal"))
	}
	return m.box(r, "Activity", m.focused() == paneOps, body, m.freshness(o, m.keyHint("5", "all of it")))
}

func (m *consoleModel) operationsTable() ([]column, string, *observation) {
	empty := "nothing in any installation's journal"
	if m.selected != "" {
		empty = "nothing in this installation's journal"
	}
	return m.operationColumns(), empty, m.peek(m.journalKey())
}

// operationLines are one operation in full: its steps and its error.
func (m *consoleModel) operationLines(e journalEntry) []string {
	p, sym := m.palette, m.palette.Symbols
	rec := e.rec
	lines := []string{
		m.symbol(opLevel(rec)) + " " + p.Bold(string(rec.Type)+" "+clean(e.product)),
		p.Secondary("id       ") + p.Text(clean(rec.ID)),
		p.Secondary("status   ") + m.tone(opLevel(rec))(string(rec.Status)),
		p.Secondary("started  ") + p.Text(m.when(rec.StartedAt.Time)),
	}
	if !rec.FinishedAt.IsZero() {
		lines = append(lines, p.Secondary("took     ")+p.Text(ui.Elapsed(rec.DurationAt(m.now()))))
	}
	if !rec.From.IsZero() || !rec.To.IsZero() {
		lines = append(lines, p.Secondary("release  ")+p.Text(fmt.Sprintf("%s %s %s", rec.From, m.g().arrow, rec.To)))
	}
	if rec.Error != nil {
		lines = append(lines, "", p.Fail(sym.Fail+" "+clean(rec.Error.Message)))
		if rec.Error.Hint != "" {
			lines = append(lines, p.Secondary(clean(rec.Error.Hint)))
		}
	}
	if len(rec.Steps) > 0 {
		lines = append(lines, "", p.Bold("Steps"))
		for _, s := range rec.Steps {
			line := m.stepMark(s.Status) + " " + p.Text(clean(s.ID))
			if s.DurationMS > 0 {
				line += p.Secondary("  " + ui.Elapsed(time.Duration(s.DurationMS)*time.Millisecond))
			}
			if s.Error != "" {
				line += "  " + p.Fail(clean(oneLine(s.Error)))
			} else if s.Message != "" {
				line += "  " + p.Secondary(clean(oneLine(s.Message)))
			}
			lines = append(lines, line)
		}
	}
	return lines
}

func (m *consoleModel) stepMark(s domain.StepStatus) string {
	p, sym := m.palette, m.palette.Symbols
	switch s {
	case domain.StepSucceeded:
		return p.OK(sym.OK)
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
