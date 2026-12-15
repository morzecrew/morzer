package tty

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/ui"
)

// level is how much a row needs a look, in the order attention sorts by
// (§5.3): a failure first, a row not yet read and a stopped one last.
type level int

const (
	levelFail level = iota
	levelWarn
	levelUpdate
	levelRunning
	levelOK
	levelUnknown
	levelIdle
)

// symbol is a level's mark, in its colour.
func (m *consoleModel) symbol(l level) string {
	p, sym := m.palette, m.palette.Symbols
	switch l {
	case levelFail:
		return p.Fail(sym.Fail)
	case levelWarn:
		return p.Warn(sym.Warn)
	case levelUpdate:
		return p.Accent(sym.Update)
	case levelRunning:
		return p.Accent(m.spinner())
	case levelOK:
		return p.OK(sym.OK)
	case levelIdle:
		return p.Secondary(sym.Pending)
	}
	// Not known yet, which is never drawn as healthy.
	return p.Secondary("?")
}

// tone is the colour a row's NEEDS phrase takes: its symbol's.
func (m *consoleModel) tone(l level) func(string) string {
	p := m.palette
	switch l {
	case levelFail:
		return p.Fail
	case levelWarn:
		return p.Warn
	case levelUpdate, levelRunning:
		return p.Accent
	}
	return p.Secondary
}

// spinner is the running symbol's frame for now.
func (m *consoleModel) spinner() string {
	frames := m.palette.Spinner
	return frames[int(m.now().UnixMilli()/consoleTick.Milliseconds())%len(frames)]
}

// row is one line of a list: what identifies it across a refresh, the
// installation it belongs to, and its cells.
type row struct {
	key, product, label string
	level               level
	when                time.Time
	cells               []string
}

// column is a table's column. A flexible one gives up its width first.
type column struct {
	title string
	flex  bool
}

func rowIndex(rows []row, key string, fallback int) int {
	if i := slices.IndexFunc(rows, func(r row) bool { return r.key == key }); i >= 0 && key != "" {
		return i
	}
	return max(0, min(fallback, len(rows)-1))
}

// listRows are a list's rows, filtered by what was typed into its filter and,
// for the installations, sorted as chosen.
func (m *consoleModel) listRows(id int) []row {
	rows := m.allRows(id)
	q := strings.ToLower(m.nav.filter[id])
	if q == "" {
		return rows
	}
	return slices.DeleteFunc(rows, func(r row) bool {
		return !strings.Contains(strings.ToLower(stripped(strings.Join(r.cells, " "))), q)
	})
}

// allRows are a list's rows before its filter.
func (m *consoleModel) allRows(id int) []row {
	var rows []row
	switch id {
	case int(viewOverview):
		rows = m.installationRows()
	case int(viewServices):
		rows = m.serviceRows()
	case int(viewReleases):
		rows = m.releaseRows()
	case int(viewBackups):
		rows = m.backupRows()
	case int(viewActivity):
		rows = m.operationRows(m.selected == "")
	case opsList:
		rows = m.operationRows(false)
	case needsList:
		rows = m.needRows()
	case int(viewFleet):
		rows = m.fleetRows()
	}
	switch m.sortOf(id) {
	case sortName:
		slices.SortStableFunc(rows, func(a, b row) int { return strings.Compare(a.label+"\x00"+a.key, b.label+"\x00"+b.key) })
	case sortAge:
		slices.SortStableFunc(rows, func(a, b row) int { return b.when.Compare(a.when) })
	case sortAttention:
		slices.SortStableFunc(rows, func(a, b row) int { return int(a.level) - int(b.level) })
	}
	return rows
}

// drawnOffset is the first of a list's rows drawn in visible rows: the
// list's offset, held inside the list, and moved to keep the cursor on
// screen while it follows. Drawing and a click both resolve rows through it.
func (m *consoleModel) drawnOffset(id int, rows []row, visible int) int {
	l := m.nav.list(id)
	offset := min(l.offset, max(0, len(rows)-visible))
	if l.follow {
		offset = keepOnScreen(offset, rowIndex(rows, l.key, l.cursor), visible)
	}
	return offset
}

// sortOf is a list's order: the one s chose, or the list's own. The
// installations list puts what needs you first, the journal and the backups
// are newest first, and the other lists keep the order their report gives.
func (m *consoleModel) sortOf(id int) sortKind {
	if k, ok := m.nav.sorts[id]; ok {
		return k
	}
	switch id {
	case int(viewOverview):
		return sortAttention
	case int(viewActivity), opsList, int(viewBackups):
		return sortAge
	}
	return sortAsRead
}

// listCounts are how many rows the focused list shows, of how many it has.
func (m *consoleModel) listCounts() (int, int) {
	id := m.focusedList()
	return len(m.listRows(id)), len(m.allRows(id))
}

func (m *consoleModel) currentRow(id int) (row, bool) {
	rows := m.listRows(id)
	if len(rows) == 0 {
		return row{}, false
	}
	l := m.nav.list(id)
	return rows[rowIndex(rows, l.key, l.cursor)], true
}

// drawTable draws a list's header and the rows that fit, from where its
// cursor is on screen, the row under the cursor on the selected role with
// the accent bar on its left edge (§5.3).
func (m *consoleModel) drawTable(cols []column, rows []row, id, width, height int) []string {
	p, g := m.palette, m.g()
	widths := m.columnWidths(cols, rows, width)
	line := func(cells []string) string {
		var b strings.Builder
		for i, c := range cells {
			if i >= len(widths) {
				break
			}
			if i > 0 {
				b.WriteString("  ")
			}
			c = ui.Truncate(c, widths[i], g.more)
			b.WriteString(c + strings.Repeat(" ", max(0, widths[i]-ui.Width(c))))
		}
		return b.String()
	}
	titles := make([]string, len(cols))
	for i, c := range cols {
		titles[i] = c.title
	}
	out := []string{"   " + p.Secondary(line(titles))}
	if len(rows) == 0 {
		return out
	}
	cursor := rowIndex(rows, m.nav.list(id).key, m.nav.list(id).cursor)
	visible := max(1, height-1)
	offset := m.drawnOffset(id, rows, visible)
	for i := offset; i < min(len(rows), offset+visible); i++ {
		r := rows[i]
		text := m.symbol(r.level) + " " + line(r.cells)
		if i == cursor {
			// On the selected background only the text role meets 4.5:1,
			// so the row is drawn in it; its symbol keeps its shape.
			text = p.Accent(p.Symbols.Bar) + p.Text(stripped(text))
			text = paint(m.fit([]string{text}, width, 1)[0], p.Selected())
		} else {
			text = " " + text
		}
		out = append(out, text)
	}
	return out
}

// columnWidths are a table's columns as drawTable lays them out in width.
func (m *consoleModel) columnWidths(cols []column, rows []row, width int) []int {
	widths := make([]int, len(cols))
	for i, c := range cols {
		widths[i] = ui.Width(c.title)
		for _, r := range rows {
			if i < len(r.cells) {
				widths[i] = max(widths[i], ui.Width(r.cells[i]))
			}
		}
	}
	// The bar, the symbol and a space, then the cells two apart. What does
	// not fit comes off the widest flexible column a cell at a time, then
	// off the widest of the rest.
	room := width - 3 - 2*(len(cols)-1)
	for total := sum(widths); total > room; total-- {
		i := widest(cols, widths)
		if i < 0 {
			break
		}
		widths[i]--
	}
	return widths
}

func sum(xs []int) int {
	var n int
	for _, x := range xs {
		n += x
	}
	return n
}

// widest is the widest flexible column, or the widest of all when none is
// left to give.
func widest(cols []column, widths []int) int {
	best := -1
	for _, flexOnly := range []bool{true, false} {
		for i := range cols {
			if (cols[i].flex || !flexOnly) && widths[i] > 4 && (best < 0 || widths[i] > widths[best]) {
				best = i
			}
		}
		if best >= 0 {
			return best
		}
	}
	return best
}

// tablePane is the view's list in its pane.
func (m *consoleModel) tablePane(r rect) []string {
	cols, empty, o := m.viewColumns()
	rows := m.listRows(int(m.nav.view))
	head := m.listHead(paneTable)
	var body []string
	switch {
	case len(rows) > 0:
		body = m.drawTable(cols, rows, int(m.nav.view), r.w-2, r.h-2-len(head))
	case o == nil:
		body = []string{m.palette.Secondary(empty)}
	case o.value == nil && len(head) > 0:
	case o.value == nil:
		// Never read is not empty: every list is read as soon as it shows.
		body = m.state(o, "reading"+m.g().more)
	case len(m.unread(paneTable)) > 0:
		// Not empty: what could not be read is named above.
	case len(m.allRows(int(m.nav.view))) > 0:
		body = []string{m.palette.Secondary("no row matches the filter")}
	default:
		body = []string{m.palette.Secondary(empty)}
	}
	// The scope is the main area's title.
	title := viewNames[m.nav.view]
	footer := ""
	if o != nil {
		footer = m.freshness(o, m.tableKeys())
	}
	return m.box(r, title, m.focused() == paneTable, append(head, body...), footer)
}

// listHead is what a list's pane draws above its table: the fleet's notes,
// the operations running now, an installation a machine read could not read,
// and a failed read's line while what it read before is kept, so nothing read
// before the failure is drawn as current.
func (m *consoleModel) listHead(p paneKind) []string {
	var (
		head []string
		o    *observation
	)
	switch p {
	case paneNeeds:
		return nil
	case paneOps:
		head, o = m.opsHead(), m.peek(panelKey{"", panelAllHistory})
	default:
		if m.nav.view == viewActivity && m.selected == "" {
			head = []string{m.chipLine()}
		}
		if m.nav.view == viewFleet {
			head = m.fleetHead()
		}
		_, _, o = m.viewColumns()
		if s := m.peek(panelKey{"", panelSummaries}); m.nav.view == viewOverview && s.value != nil && s.err != nil {
			head = append(head, m.palette.Warn(m.palette.Symbols.Warn+" rows not current: "+clean(oneLine(s.err.Error()))))
		}
	}
	head = append(head, m.unread(p)...)
	if o != nil && o.value != nil && o.err != nil {
		head = append(head, m.state(o, "")...)
	}
	return head
}

// unreadShown is how many installations a machine read missed are named
// with their errors above a list before the rest share one line.
const unreadShown = 3

// failures is what a machine read could not read, by installation.
func (p perInstallation[T]) failures() map[string]error { return p.errs }

// inScope is what of errs the scope shows: every installation's, or the
// chosen one's alone.
func (m *consoleModel) inScope(errs map[string]error) map[string]error {
	if m.selected == "" {
		return errs
	}
	if err, ok := errs[m.selected]; ok {
		return map[string]error{m.selected: err}
	}
	return nil
}

// unread is a line for each installation the pane's machine read could not
// read, so a list missing its rows says why, and is never drawn as empty.
func (m *consoleModel) unread(p paneKind) []string {
	kind := panelKind(-1)
	switch {
	case p == paneOps, m.nav.view == viewActivity && m.selected == "":
		kind = panelAllHistory
	case m.nav.view == viewReleases:
		kind = panelAllReleases
	case p == paneTable && m.allStatusShown():
		kind = panelAllStatus
	}
	if kind < 0 {
		return nil
	}
	read, ok := m.peek(panelKey{"", kind}).value.(interface{ failures() map[string]error })
	if !ok {
		return nil
	}
	errs := m.inScope(read.failures())
	products := slices.Sorted(maps.Keys(errs))
	var lines []string
	for i, product := range products {
		if i == unreadShown && len(products) > unreadShown+1 {
			// Bounded, so the table keeps its room; each name is still
			// said, and the installations list says each one's state.
			rest := make([]string, 0, len(products)-i)
			for _, p := range products[i:] {
				rest = append(rest, clean(p))
			}
			lines = append(lines, m.palette.Warn(fmt.Sprintf("%s could not read %d more: %s", m.palette.Symbols.Warn, len(rest), strings.Join(rest, ", "))))
			break
		}
		lines = append(lines, m.palette.Warn(m.palette.Symbols.Warn+" could not read "+clean(product)+": "+clean(oneLine(errs[product].Error()))))
	}
	return lines
}

// tableKeys is the end of a list's footer: what needs the operator. The
// keys the status bar shows are not said again here.
func (m *consoleModel) tableKeys() string {
	if m.nav.view == viewReleases {
		return m.checkedWhen()
	}
	if m.nav.view != viewOverview {
		return ""
	}
	need := 0
	for _, r := range m.installationRows() {
		if r.level <= levelWarn {
			need++
		}
	}
	if need == 0 {
		return ""
	}
	return m.palette.Secondary(pluralise(need, "needs", "need") + " you")
}

func pluralise(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// viewColumns is the shown view's table, what it says with no row, and the
// read it draws from.
func (m *consoleModel) viewColumns() ([]column, string, *observation) {
	switch m.nav.view {
	case viewServices:
		return m.servicesTable()
	case viewReleases:
		return m.releasesTable()
	case viewBackups:
		return m.backupsTable()
	case viewActivity:
		return m.operationsTable()
	case viewFleet:
		return m.fleetTable()
	}
	return m.installationsTable()
}
