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

// The ctrl+p palette (§5.5, decision 8): every command, in three groups (spec
// 0085 row 8): the installation in scope, its commands and reads; Go to, the
// scopes and the tabs; and Everything else. An allowlisted command is
// reviewed and run; any other is offered only as its line, to copy.

type paletteKind int

const (
	paletteView paletteKind = iota
	paletteRead
	paletteRun
	paletteCopy
)

// paletteRow is one thing the palette offers.
type paletteRow struct {
	group string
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

// title is the row as it is drawn: a command as its button says it.
func (r paletteRow) title() string {
	if r.kind == paletteRun || r.kind == paletteCopy {
		return actionTitle(r.label)
	}
	return capital(r.label)
}

// paletteRows are the rows the palette offers, before its filter, in their
// groups.
func (m *consoleModel) paletteRows() []paletteRow {
	var rows []paletteRow
	if a := m.acting; a != nil && (a.product != "" || len(a.actions) > 0) {
		// The scope's commands, or a row's of every installation's after
		// its review failed; every installation's are morzer's alone.
		rows = append(rows, m.actionRows(a, clean(a.product))...)
	}
	if m.reads.Manager != nil {
		r := paletteRow{group: "morzer", kind: paletteRead, label: "check for a newer morzer",
			does: "asks GitHub for the newest morzer; installs nothing", run: func() tea.Cmd { return m.checkManager(true) }}
		if m.nav.view == viewMorzer {
			r.key = "c"
		}
		rows = append(rows, r)
	}
	if scope := clean(m.selected); m.selected != "" {
		rows = append(rows,
			paletteRow{group: scope, kind: paletteRead, label: "run doctor", key: "d", does: "runs doctor's checks, read only",
				run: m.openDoctor},
			paletteRow{group: scope, kind: paletteRead, label: "read the logs", key: "l", does: "reads the end of every service's log, scrubbed",
				run: func() tea.Cmd { return m.readServiceLog(m.selected, "") }},
			paletteRow{group: scope, kind: paletteRead, label: "read the fleet's rows", does: "reads the rows on this installation's own targets",
				run: func() tea.Cmd { m.jumpTo(viewFleet); return m.request(panelFleet) }},
		)
	}
	if m.selected == "" && m.act.Offer != nil && len(m.checkable()) > 0 {
		// Row 8: every installation's own group, which the checks add.
		r := paletteRow{group: "Every installation", kind: paletteRead, label: "check every installation for updates",
			does: "runs update --check for each installation, one after another; installs nothing", run: m.checkEvery}
		if slices.ContainsFunc(m.pressable(), func(b button) bool { return b.key == "c" }) {
			// The key of the button that does it, where it is drawn.
			r.key = "c"
		}
		rows = append(rows, r)
	}
	const goTo = "Go to"
	if m.selected != "" {
		rows = append(rows, paletteRow{group: goTo, kind: paletteView, label: "all installations", key: "esc",
			does: "shows every installation, as :all does",
			run:  func() tea.Cmd { return m.goScope("") }})
	}
	for _, e := range m.entries {
		if e.Product != m.selected {
			rows = append(rows, paletteRow{group: goTo, kind: paletteView, label: clean(e.Product),
				does: "shows " + clean(e.Product), run: func() tea.Cmd { return m.goScope(e.Product) }})
		}
	}
	for i, v := range m.scopeTabs() {
		name := strings.ToLower(viewNames[v])
		rows = append(rows, paletteRow{group: goTo, kind: paletteView, label: name, key: fmt.Sprint(i + 1),
			does: "shows " + viewNames[v] + ", as :" + jumpAliases[v] + " does",
			run:  func() tea.Cmd { m.jumpTo(v); return m.readVisible(false) }})
	}
	rows = append(rows, paletteRow{group: goTo, kind: paletteView, label: "settings",
		does: "shows morzer's own version, and this console's settings, as :settings does",
		run:  func() tea.Cmd { m.jumpTo(viewMorzer); return m.readVisible(false) }})
	if m.run != nil {
		rows = append(rows, paletteRow{group: goTo, kind: paletteView, label: m.run.action.Label,
			does: "shows the command in place, as :run does", run: m.openRun})
	}
	const everything = "Everything"
	if m.canSetUp() {
		rows = append(rows, paletteRow{group: everything, kind: paletteRead, label: "set up another installation",
			does: "opens the setup: init, or rebuilding one from an export or a backup",
			run:  func() tea.Cmd { return m.goTo(place{product: m.selected, view: viewSetup}) }})
	}
	return rows
}

// actionRows are the commands the palette offers for the scope, each with
// the key of the button that reviews it, where one is drawn.
func (m *consoleModel) actionRows(a *acting, group string) []paletteRow {
	var rows []paletteRow
	buttons := m.pressable()
	for i, action := range a.actions {
		r := paletteRow{group: group, kind: paletteRun, label: clean(action.Label), line: clean(action.Line), does: clean(action.Does), action: i}
		if isSelfUpdate(action) {
			if m.managerNewer() == "" {
				// In place already (row 36): nothing left to install.
				continue
			}
			r.group = "morzer"
		}
		if action.CopyOnly {
			r.kind = paletteCopy
		}
		r.cost = m.actionCost(a.product, action)
		for _, b := range buttons {
			if b.want != nil && b.want(action) {
				r.key = b.key
				break
			}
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
		if find == "" || strings.Contains(strings.ToLower(r.group+" "+r.label+" "+r.line), find) {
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
	defer func(was int) {
		if a.cursor != was {
			a.text = 0
		}
	}(a.cursor)
	switch k {
	case "ctrl+c":
		return m.quit()
	case "esc":
		m.closeAct()
		return nil
	case "up", "ctrl+k":
		a.cursor = max(0, a.cursor-1)
		return nil
	case "down", "ctrl+j":
		a.cursor = max(0, min(len(rows)-1, a.cursor+1))
		return nil
	case "pgup":
		a.cursor = max(0, a.cursor-m.height/2)
		return nil
	case "pgdown":
		a.cursor = max(0, min(len(rows)-1, a.cursor+m.height/2))
		return nil
	case "ctrl+d":
		// Every letter is typed, J and K among them.
		m.scrollPreview(1)
		return nil
	case "ctrl+u":
		m.scrollPreview(-1)
		return nil
	case "tab":
		if a.cursor < len(rows) && rows[a.cursor].line != "" {
			return m.copyLine(rows[a.cursor].line)
		}
		return nil
	case "enter":
		if a.cursor >= len(rows) || (a.onActions || a.want != nil) && !a.read {
			// Asked for by a key, its command is still to come.
			return nil
		}
		r := rows[a.cursor]
		switch r.kind {
		case paletteView, paletteRead:
			m.closeAct()
			return r.run()
		case paletteCopy:
			return m.copyLine(r.line)
		default:
			return m.startReview(r.action)
		}
	}
	if typed, ok := typeInto(a.typed, k); ok {
		a.typed, a.cursor, a.text = typed, 0, 0
	}
	return nil
}

// copyLine puts a line on the clipboard, by OSC 52 where the terminal
// takes it, and says so: under what the palette's row does, or above the list.
func (m *consoleModel) copyLine(line string) tea.Cmd { return m.copyAs("copied: "+line, line) }

// copyAs copies text and says so in said's words: a log in full would take the list
// it is said over.
func (m *consoleModel) copyAs(said, text string) tea.Cmd {
	if a := m.held(); a != nil {
		a.note, a.noteWarn = said, false
	} else {
		m.outcome, m.outcomeOK = said, true
	}
	return tea.SetClipboard(text)
}

// paletteLines are the commands in their groups, width wide, and the row each
// line draws, -1 for one that draws none.
func (m *consoleModel) paletteLines(width int) (lines []string, rowOf []int) {
	p, g, a := m.palette, m.g(), m.acting
	add := func(row int, l string) { lines, rowOf = append(lines, l), append(rowOf, row) }
	rows := m.paletteShown()
	a.cursor = max(0, min(a.cursor, len(rows)-1))
	_, going := m.going()
	group := ""
	for i, r := range rows {
		if r.group != group {
			if group = r.group; i > 0 && m.roomy() {
				add(-1, "")
			}
			add(-1, "  "+p.Secondary(clean(group)))
		}
		room := width - 5 - 2 - ui.Width(r.key) - 2
		label := ui.Truncate(r.title(), room, g.more)
		tone := p.Text
		if going && r.kind == paletteRun {
			// One at a time (spec 0085 row 17).
			tone = p.Faint
		}
		line := "     " + tone(label) + strings.Repeat(" ", max(0, room-ui.Width(label))+2) + p.Secondary(r.key)
		if i == a.cursor {
			line = m.chosenRow(line, width, true)
		}
		add(i, line)
	}
	say := func(l string) {
		if len(lines) > 0 && m.roomy() {
			add(-1, "")
		}
		add(-1, "  "+l)
	}
	switch {
	case !a.read:
		say(p.Secondary("reading what may be done" + g.more))
	case a.err != nil:
		say(p.Fail(p.Symbols.Fail + " cannot list the commands: " + clean(oneLine(a.err.Error()))))
	case len(rows) == 0:
		say(p.Secondary("nothing matches"))
	}
	return lines, rowOf
}

// paletteDrawn is the palette in r, its rows scrolled to keep the cursor's in
// view, and the row each line draws. One function, so a click lands on the row
// drawn (spec 0085 row 21).
func (m *consoleModel) paletteDrawn(r rect) (out []string, rowAt []int) {
	out = m.listTop(r)
	if m.outcome != "" {
		// The detail that would say it is this one's, as after a setup.
		out = append(out, "  "+m.outcomeLine())
		if m.roomy() {
			out = append(out, "")
		}
	}
	rowAt = slices.Repeat([]int{-1}, len(out))
	lines, rowOf := m.paletteLines(r.w)
	height := max(1, r.h-len(out))
	at := slices.Index(rowOf, m.acting.cursor)
	first := max(0, min(at+1-height, len(lines)-height))
	last := min(len(lines), first+height)
	return append(out, lines[first:last]...), append(rowAt, rowOf[first:last]...)
}

// paletteDetail is what the row under the cursor does, costs and runs (row 13).
func (m *consoleModel) paletteDetail(width int) (title, right string, lines []string) {
	p, a := m.palette, m.acting
	say := func(tone func(string) string, text string) {
		for _, l := range ui.Wrap(clean(text), width) {
			lines = append(lines, tone(l))
		}
	}
	rows := m.paletteShown()
	if a.cursor >= len(rows) {
		return "Commands", "", m.actNote(width)
	}
	r := rows[a.cursor]
	if r.does != "" {
		say(p.Text, capital(r.does))
	}
	if r.cost != "" {
		say(p.Secondary, r.cost)
	}
	switch r.kind {
	case paletteCopy:
		lines = append(lines, "")
		say(p.Warn, p.Symbols.Warn+" not run from the console: enter copies it")
	case paletteRun:
		lines = append(lines, "")
		if action := a.actions[r.action]; action.Direct {
			say(p.Secondary, "It changes nothing, so it runs at once.")
		} else {
			say(p.Secondary, "You see the plan before anything runs.")
		}
	}
	if r.line != "" {
		// Whole, wrapped: a command cut short is not the one it runs.
		lines = append(lines, "")
		say(p.Secondary, "$ "+r.line)
	}
	return r.title(), "", append(lines, m.actNote(width)...)
}

// actionCost is what an action costs, where the journal says: a restart's
// downtime from its last run, a restore's data age from the newest backup.
func (m *consoleModel) actionCost(product string, a ConsoleAction) string {
	switch {
	case a.Service != "":
		if d, ok := m.lastRestart(product, a.Service); ok {
			return about(d) + " down"
		}
	case len(a.Args) > 0 && a.Args[0] == "restore":
		if st, ok := m.statusOf(product); ok && st.LastBackup != nil {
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

// historyOf is product's journal, as the console's read last had it, whichever
// installation is the scope.
func (m *consoleModel) historyOf(product string) []domain.OperationRecord {
	own, read := m.peek(panelKey{product, panelHistory}).value.(ops.History)
	all, _ := m.peek(panelKey{"", panelAllHistory}).value.(perInstallation[ops.History])
	if h, ok := all.values[product]; ok && (m.selected == "" || !read) {
		return h.Operations
	}
	return own.Operations
}

// about is an estimate: a time some earlier run took.
func about(d time.Duration) string {
	if d < time.Second {
		return clock(d)
	}
	return "~" + clock(d)
}

// clock is a time as the console writes every one of them (spec 0086 row 11):
// '<1 s', whole seconds, m:ss, then '2 h 10 m'.
func clock(d time.Duration) string {
	if d < time.Second {
		return "<1 s"
	}
	switch d = d.Round(time.Second); {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%d h %d m", int(d.Hours()), int(d.Minutes())%60)
}
