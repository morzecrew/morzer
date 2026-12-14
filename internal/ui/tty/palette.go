package tty

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// The ctrl+p palette (§5.5, decision 8): every view, the reads the console runs
// on request, and the commands for the selection. An allowlisted command is
// reviewed and run; any other is offered only as its line, to copy.

type paletteKind int

const (
	paletteView paletteKind = iota
	paletteRead
	paletteRun
	paletteCopy
	// paletteSet is a setting: applied in place, the palette left open on it.
	paletteSet
)

// paletteRow is one thing the palette offers.
type paletteRow struct {
	kind  paletteKind
	label string
	line  string // the command it runs or copies, "" for a view or a read
	cost  string // what it costs, where the console can read it
	key   string // the key bound to it, if any
	does  string // what it does, spelled out under the list
	// run is what Enter does for a view or a read.
	run    func() tea.Cmd
	action int // the action's index, for a command
}

// paletteRows are the rows the palette offers, before its filter.
func (m *consoleModel) paletteRows() []paletteRow {
	var rows []paletteRow
	for v := range viewCount {
		rows = append(rows, paletteRow{
			kind: paletteView, label: "go to " + strings.ToLower(viewNames[v]), key: fmt.Sprint(int(v) + 1),
			does: "shows the " + strings.ToLower(viewNames[v]) + " view, as :" + jumpAliases[v] + " does",
			run:  func() tea.Cmd { m.jumpTo(v); return m.readVisible(false) },
		})
	}
	if m.selected != "" && m.selectionShown() {
		rows = append(rows,
			paletteRow{kind: paletteRead, label: "run doctor", key: "d", does: "runs doctor's checks on " + clean(m.selected) + ", read only",
				run: m.openDoctor},
			paletteRow{kind: paletteRead, label: "read the logs", key: "l", does: "reads the end of every service's log, scrubbed",
				run: func() tea.Cmd { return m.showLogs("", "logs") }},
			paletteRow{kind: paletteRead, label: "read the fleet's rows", does: "reads the rows on this installation's own targets",
				run: func() tea.Cmd { m.jumpTo(viewFleet); return m.request(panelFleet) }},
		)
	}
	if m.canSetUp() {
		rows = append(rows, paletteRow{kind: paletteRead, label: "set up another installation",
			does: "opens the setup screen: init, or rebuilding one from an export or a backup",
			run:  m.openSetup})
	}
	if a := m.acting; a != nil {
		rows = append(rows, m.actionRows(a)...)
	}
	// The settings last: they are not about the selection.
	for _, t := range theme.ConsoleThemes {
		r := paletteRow{kind: paletteSet, label: "theme: " + string(t), does: themeDoes[t] + ", and kept for the next run",
			run: func() tea.Cmd { return m.useTheme(t) }}
		if t == m.choice {
			r.cost = "in use"
		}
		rows = append(rows, r)
	}
	return rows
}

// actionRows are the commands the palette offers for the selection.
func (m *consoleModel) actionRows(a *acting) []paletteRow {
	var rows []paletteRow
	for i, action := range a.actions {
		r := paletteRow{kind: paletteRun, label: clean(action.Label), line: clean(action.Line), does: clean(action.Does), action: i}
		if action.CopyOnly {
			r.kind = paletteCopy
		}
		r.cost = m.actionCost(action)
		if action.Service != "" && action.Service == m.cursorServiceName() {
			r.key = "R"
		}
		rows = append(rows, r)
	}
	return rows
}

// paletteShown are the rows the palette's filter keeps.
func (m *consoleModel) paletteShown() []paletteRow {
	find := strings.ToLower(m.acting.typed)
	var out []paletteRow
	for _, r := range m.paletteRows() {
		if find == "" || strings.Contains(strings.ToLower(r.label+" "+r.line), find) {
			out = append(out, r)
		}
	}
	return out
}

// paletteKey is a key while the palette is open: typing filters, the arrows
// move, Enter does the row, tab copies its command.
func (m *consoleModel) paletteKey(k string) tea.Cmd {
	a := m.acting
	rows := m.paletteShown()
	switch k {
	case "ctrl+c":
		return tea.Quit
	case "esc":
		m.closeAct()
		return nil
	case "up", "ctrl+k":
		a.cursor = max(0, a.cursor-1)
		return nil
	case "down", "ctrl+j":
		a.cursor = max(0, min(len(rows)-1, a.cursor+1))
		return nil
	case "backspace":
		if r := []rune(a.typed); len(r) > 0 {
			a.typed, a.cursor = string(r[:len(r)-1]), 0
		}
		return nil
	case "tab":
		if a.cursor < len(rows) && rows[a.cursor].line != "" {
			return m.copyLine(rows[a.cursor].line)
		}
		return nil
	case "enter":
		if a.cursor >= len(rows) || a.onActions && !a.read {
			return nil
		}
		r := rows[a.cursor]
		switch r.kind {
		case paletteView, paletteRead:
			m.closeAct()
			return r.run()
		case paletteSet:
			return r.run()
		case paletteCopy:
			return m.copyLine(r.line)
		default:
			return m.startReview(r.action)
		}
	}
	if r := []rune(k); len(r) == 1 && r[0] >= 0x20 || k == "space" {
		if k == "space" {
			k = " "
		}
		a.typed, a.cursor = a.typed+k, 0
	}
	return nil
}

// copyLine puts a command on the clipboard, by OSC 52 where the terminal
// takes it, and says so.
func (m *consoleModel) copyLine(line string) tea.Cmd {
	if m.acting != nil {
		m.acting.note, m.acting.noteWarn, m.acting.themeNote = "copied: "+line, false, false
	}
	return tea.SetClipboard(line)
}

// paletteLines are the palette's lines, for a box high rows tall: the
// filter, the rows, and the row under the cursor spelled out.
//
// It is the filter line, one line a row, and what follows them, apart: the
// rows scroll, and the filter and the selected command's details stay.
func (m *consoleModel) paletteLines(width, high int) (head, lines, tail []string) {
	p, g, a := m.palette, m.g(), m.acting
	head = []string{p.Accent("> ") + p.Text(clean(a.typed)) + p.Accent(g.input)}
	rows := m.paletteShown()
	a.cursor = max(0, min(a.cursor, len(rows)-1))
	labelW := 0
	for _, r := range rows {
		labelW = max(labelW, ui.Width(r.label))
	}
	labelW = min(labelW, 28)
	for i, r := range rows {
		bar := " "
		if i == a.cursor {
			bar = p.Accent(p.Symbols.Bar)
		}
		label := ui.Truncate(r.label, labelW, g.more)
		label += strings.Repeat(" ", labelW-ui.Width(label))
		right := r.cost
		if r.key != "" {
			right = strings.TrimSpace(p.Accent(r.key) + "  " + r.cost)
		}
		line := r.line
		if r.kind == paletteCopy {
			line = "copy " + g.dot + " " + line
		}
		room := max(0, width-labelW-4-ui.Width(right))
		text := bar + " " + p.Text(label) + "  " + p.Secondary(ui.Truncate(line, room, g.more))
		pad := max(1, width-ui.Width(text)-ui.Width(right))
		lines = append(lines, text+strings.Repeat(" ", pad)+right)
	}
	switch {
	case !a.read:
		tail = append(tail, p.Secondary("  reading what may be done"+g.more))
	case a.err != nil:
		tail = append(tail, p.Fail("  "+p.Symbols.Fail+" cannot list the commands: "+clean(oneLine(a.err.Error()))))
	case len(rows) == 0:
		tail = append(tail, p.Secondary("  nothing matches"))
	}
	tail = append(tail, "")
	if a.cursor < len(rows) {
		r := rows[a.cursor]
		// Whole, wrapped: a command cut short is not the one it runs.
		for _, l := range ui.Wrap("$ "+r.line, width) {
			if r.line != "" {
				tail = append(tail, p.Text(l))
			}
		}
		var does, after []string
		if r.does != "" {
			does = ui.Wrap(r.does, width)
		}
		if r.kind == paletteCopy {
			after = append(after, p.Warn(p.Symbols.Warn+" not run from the console: enter or tab copies it"))
		}
		after = append(after, m.paletteNote(width)...)
		// The description gives way, marked, to one row, the command and
		// what is said of it: the review shows it whole.
		if room := max(0, high-len(head)-1-len(tail)-len(after)); len(does) > room {
			does = does[:room]
			if room > 0 {
				does[room-1] = ui.Truncate(does[room-1], width-ui.Width(g.more), "") + g.more
			}
		}
		for _, l := range does {
			tail = append(tail, p.Secondary(l))
		}
		return head, lines, append(tail, after...)
	}
	return head, lines, append(tail, m.paletteNote(width)...)
}

// paletteNote is what the palette last did, wrapped to its width: a warning
// when it did less than was asked.
func (m *consoleModel) paletteNote(width int) []string {
	p, a := m.palette, m.acting
	if a.note == "" {
		return nil
	}
	note, warn := a.note, a.noteWarn
	if held := m.themeHeld(); a.themeNote && held != "" {
		note, warn = note+"; "+held, true
	}
	style, sym := p.OK, p.Symbols.OK
	if warn {
		style, sym = p.Warn, p.Symbols.Warn
	}
	var out []string
	for _, l := range ui.Wrap(sym+" "+clean(note), width) {
		out = append(out, style(l))
	}
	return out
}

// themeDoes is what each theme draws, as the palette spells it out.
var themeDoes = map[theme.ConsoleTheme]string{
	theme.ThemeSystem: "draws on the terminal's own background",
	theme.ThemeDark:   "paints a dark background, on 256 colours or more",
	theme.ThemeLight:  "paints a light background, on 256 colours or more",
}

// actionCost is what an action costs, where the journal says: a restart's
// downtime from its last run, a restore's data age from the newest backup.
func (m *consoleModel) actionCost(a ConsoleAction) string {
	switch {
	case a.Service != "":
		if d, ok := m.lastRestart(a.Service); ok {
			return about(d) + " down"
		}
	case len(a.Args) > 0 && a.Args[0] == "restore":
		if st, ok := m.status(); ok && st.LastBackup != nil {
			return "data back " + ui.Age(m.now().Sub(st.LastBackup.At.Time))
		}
	}
	return ""
}

// cursorServiceName is the service under the Services list's cursor, where
// that list is shown.
func (m *consoleModel) cursorServiceName() string {
	if m.nav.view != viewServices {
		return ""
	}
	if svc, ok := m.cursorService(); ok && !svc.OneOff {
		return svc.Name
	}
	return ""
}

// selectedHistory is the selected installation's journal, as the machine's
// read last had it.
func (m *consoleModel) selectedHistory() []domain.OperationRecord {
	var out []domain.OperationRecord
	for _, e := range m.journal() {
		if e.product == m.selected {
			out = append(out, e.rec)
		}
	}
	return out
}

// about is a cost the journal measured, as §5.5 writes one: ~8 s, ~2:40.
func about(d time.Duration) string { return "~" + clock(d, true) }

// clock is a time into a run: 0:00, 4:15; under a minute as 8 s where short
// says so.
func clock(d time.Duration, short bool) string {
	d = d.Round(time.Second)
	if short && d < time.Minute {
		return fmt.Sprintf("%d s", int(d.Seconds()))
	}
	if d >= time.Hour {
		return fmt.Sprintf("%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
	}
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}
