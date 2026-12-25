package tty

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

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

// symbol is a level's mark, in its colour: none for what is well, so that a
// coloured one is one to look at (spec 0087 row 4).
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
		return p.Secondary(sym.OK)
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
	// mark is drawn in place of the level's symbol, where a row has its own; a row
	// with noMark is a value, not a thing that is well or not.
	mark string
	// blank is a line between groups, which the cursor steps over: empty, or
	// the name of the group under it.
	blank bool
	head  string
	// line is which line of the open row's block this is, from 1; 0 for none.
	line int
}

// noMark is the mark of a row that has none.
const noMark = " "

// gap is what stands between two groups of a list, the second called name: a blank
// line and its name, or its name alone where rows are few.
func (m *consoleModel) gap(name string) []row {
	if name == "" {
		return []row{{blank: true}}
	}
	named := row{blank: true, head: name}
	if m.placesFit() && m.roomy() {
		return []row{{blank: true}, named}
	}
	return []row{named}
}

// column is a table's column. A flexible one gives up its width first; one at
// the right ends where the list does, with those after it. least is its width
// at the least, so what follows starts at one cell on every list.
type column struct {
	title       string
	flex, right bool
	least       int
}

// firstCol and secondCol are the least widths of a list's first two columns:
// the second starts at one cell on every list, and so does the third.
const (
	firstCol  = 18
	secondCol = 14
)

func rowIndex(rows []row, key string, fallback int) int {
	if i := slices.IndexFunc(rows, func(r row) bool { return r.key == key }); i >= 0 && key != "" {
		return i
	}
	at := max(0, min(fallback, len(rows)-1))
	for at > 0 && rows[at].blank {
		at--
	}
	for at < len(rows)-1 && rows[at].blank {
		at++ // the first row is a group's name
	}
	return at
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
		return r.blank || !strings.Contains(strings.ToLower(stripped(strings.Join(r.cells, " "))), q)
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
		rows = m.operationRows(true)
	case overviewList:
		// In its own groups, never sorted.
		return m.overviewRows()
	case int(viewConfig):
		return m.configRows()
	case int(viewMorzer):
		return m.managerRows()
	case int(viewSetup):
		return m.setupRows()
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
	if l.follow && len(rows) > 0 {
		at := m.cursorAt(id, rows)
		offset = rowOnScreen(offset, rows, at, visible)
		if rows[at:][0].line == 1 {
			// A block longer than the list shows where its light is.
			b, _ := m.block(m.listRows(id), m.layout().list.w)
			if lit := m.litButton(); lit >= 0 && lit < len(b.spans) {
				offset = keepOnScreen(offset, at+b.spans[lit][0], visible)
			}
		}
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
	case int(viewActivity), int(viewBackups):
		return sortAge
	}
	return sortAsRead
}

// listCounts are how many rows the focused list shows, of how many it has.
func (m *consoleModel) listCounts() (int, int) {
	id, n := m.listID(), 0
	for _, r := range m.allRows(id) {
		if !r.blank {
			n++
		}
	}
	return len(m.listRows(id)), n
}

func (m *consoleModel) currentRow(id int) (row, bool) {
	rows := m.listRows(id)
	if len(rows) == 0 {
		return row{}, false
	}
	r := rows[m.cursorAt(id, rows)]
	return r, !r.blank
}

// cursorAt is the row a list's cursor is on: the one it was moved to, else the
// first; one installation's Overview, not yet moved, opens on what needs a look,
// or on its release (spec 0086 row 8).
func (m *consoleModel) cursorAt(id int, rows []row) int {
	l := m.nav.list(id)
	if id == overviewList && l.key == "" {
		if i := slices.IndexFunc(rows, func(r row) bool { return !r.blank && r.level <= levelWarn }); i >= 0 {
			return i
		}
		return max(0, slices.IndexFunc(rows, func(r row) bool { return r.key == rowRelease }))
	}
	return rowIndex(rows, l.key, l.cursor)
}

// rowsShown is how many of n rows a list height rows tall draws: one fewer
// where they do not all fit, whose line says how many more there are.
func rowsShown(n, height int) int {
	if n > height {
		return max(1, height-1)
	}
	return max(1, height)
}

// titled says a table has a line of its columns' names.
func titled(cols []column) bool {
	return slices.ContainsFunc(cols, func(c column) bool { return c.title != "" })
}

// drawTable draws a list's column names and the rows that fit in height, from
// where its cursor is on screen, the cursor's as chosenRow draws it.
func (m *consoleModel) drawTable(cols []column, rows []row, id, width, height int) []string {
	p := m.palette
	line := m.tableLine(cols, rows, width)
	var out []string
	if titled(cols) {
		titles := make([]string, len(cols))
		for i, c := range cols {
			titles[i] = c.title
		}
		out, height = append(out, "     "+p.Secondary(line(titles))), height-1
	}
	cursor, visible := m.cursorAt(id, rows), rowsShown(len(rows), height)
	offset := m.drawnOffset(id, rows, visible)
	block, _ := m.block(m.listRows(id), width)
	for i := offset; i < min(len(rows), offset+visible); i++ {
		text := m.rowText(rows[i], line)
		if n := rows[i].line; n > 0 {
			text = block.lines[n-1]
		} else if i == cursor && !rows[i].blank {
			text = m.chosenRow(text, width, m.focused() == paneTable && m.opens())
		}
		out = append(out, text)
	}
	if below := rows[min(len(rows), offset+visible):]; len(rows) > height && len(below) > 0 {
		left := 0
		for _, r := range below {
			if !r.blank {
				left++
			}
		}
		more := fmt.Sprintf("%d more", left)
		if left == 0 {
			// The rest of an open row.
			more = "more below"
		}
		out = append(out, "     "+p.Secondary(more))
	}
	return out
}

// tableRows are rows as drawTable draws them, with no names and no cursor.
func (m *consoleModel) tableRows(cols []column, rows []row, width int) []string {
	line := m.tableLine(cols, rows, width)
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = m.rowText(r, line)
	}
	return out
}

func (m *consoleModel) rowText(r row, line func([]string) string) string {
	p := m.palette
	switch {
	case r.head != "":
		return "     " + p.Secondary(r.head)
	case r.blank:
		return ""
	}
	mark := r.mark
	if mark == "" {
		mark = m.symbol(r.level)
	}
	if m.busy(r) {
		mark = m.symbol(levelRunning)
	}
	cells := r.cells
	if r.level >= levelOK && r.mark != noMark {
		// Nothing to look at: what it says is as quiet as its mark.
		cells = slices.Clone(cells)
		for i := 1; i < len(cells); i++ {
			if s := stripped(cells[i]); s != "" && cells[i] == p.Text(s) {
				cells[i] = p.Secondary(s)
			}
		}
	}
	return "  " + mark + "  " + line(cells)
}

// tableLine lays cells out in a table's columns, two cells apart; what width is
// left stands before the first that goes at the right.
func (m *consoleModel) tableLine(cols []column, rows []row, width int) func([]string) string {
	g := m.g()
	widths := m.columnWidths(cols, rows, width)
	spare := max(0, tableRoom(cols, width)-sum(widths))
	right := slices.IndexFunc(cols, func(c column) bool { return c.right })
	return func(cells []string) string {
		var b strings.Builder
		for i, c := range cells {
			if i >= len(widths) {
				break
			}
			if i > 0 {
				b.WriteString("  ")
			}
			if i == right {
				b.WriteString(strings.Repeat(" ", spare))
			}
			c = ui.Truncate(c, widths[i], g.more)
			pad := strings.Repeat(" ", max(0, widths[i]-ui.Width(c)))
			if cols[i].right {
				c = pad + c
			} else {
				c += pad
			}
			b.WriteString(c)
		}
		return b.String()
	}
}

// tableRoom is what a table's cells have of width: less the mark and the cells
// around it, two between columns, and two free at the end.
func tableRoom(cols []column, width int) int { return width - 5 - 2 - 2*(len(cols)-1) }

// columnWidths are a table's columns as drawTable lays them out in width.
func (m *consoleModel) columnWidths(cols []column, rows []row, width int) []int {
	widths := make([]int, len(cols))
	for i, c := range cols {
		widths[i] = max(ui.Width(c.title), c.least)
		for _, r := range rows {
			if i < len(r.cells) {
				widths[i] = max(widths[i], ui.Width(r.cells[i]))
			}
		}
	}
	// What does not fit comes off the widest flexible column a cell at a
	// time, then off the widest of the rest.
	room := tableRoom(cols, width)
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
			least := 4
			if flexOnly {
				least = max(least, cols[i].least)
			}
			if (cols[i].flex || !flexOnly) && widths[i] > least && (best < 0 || widths[i] > widths[best]) {
				best = i
			}
		}
		if best >= 0 {
			return best
		}
	}
	return best
}

// listHead is what a list draws above its table: what the last thing pressed
// did, a read that failed, the fleet's notes, an installation a machine read
// could not read, and a failed read's line while what it read before is kept,
// so nothing read before the failure is drawn as current.
func (m *consoleModel) listHead(width, height int) []string {
	var head []string
	if s := m.headStrip(); s != "" {
		head = append(head, s)
	}
	if m.outcome != "" {
		head = append(head, m.outcomeLine())
	}
	switch {
	case m.nav.view == viewFleet:
		head = append(head, m.fleetHead()...)
	case m.nav.view == viewSetup && m.noInstallation():
		head = append(head, m.palette.Secondary("no installation on this machine yet"))
	}
	_, _, o := m.viewColumns()
	if s := m.peek(panelKey{"", panelSummaries}); m.listID() == int(viewOverview) && s.value != nil && s.err != nil {
		head = append(head, m.palette.Warn(m.palette.Symbols.Warn+" rows not current: "+clean(oneLine(s.err.Error()))))
	}
	head = append(head, m.unread()...)
	if f, _ := m.failedRead(); o != nil && o != f && o.value != nil && o.err != nil {
		head = append(head, m.state(o, "")...)
	}
	var out []string
	for _, l := range head {
		// Whole, on as many rows as it needs.
		if ui.Width(l) > width {
			out = append(out, strings.Split(lipgloss.Wrap(l, max(1, width), ""), "\n")...)
			continue
		}
		out = append(out, l)
	}
	if len(out) > height {
		// Cut, so the rows below keep their place.
		more := m.g().more
		out = append(out[:height-1], ansi.Truncate(out[height-1], max(0, width-ui.Width(more)), "")+more)
	}
	return out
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

// unread is a line for each installation the list's machine read could not
// read, so a list missing its rows says why, and is never drawn as empty.
func (m *consoleModel) unread() []string {
	kind := panelKind(-1)
	switch {
	case m.nav.view == viewActivity && m.selected == "":
		kind = panelAllHistory
	case m.nav.view == viewReleases:
		kind = panelAllReleases
	case m.allStatusShown():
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

// tableKeys is what a list says at its title's right: how many installations
// need a look, or when they were last checked for updates.
func (m *consoleModel) tableKeys() string {
	switch {
	case m.nav.view == viewReleases:
		return m.checkedWhen()
	case m.nav.view == viewConfig:
		return m.configRelease()
	case m.nav.view == viewSetup:
		return m.palette.Secondary(m.setupLeft())
	case m.nav.view == viewOverview && m.selected == "":
		return m.palette.Secondary(m.needYou())
	}
	return ""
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
	case viewConfig:
		return m.configTable()
	case viewMorzer:
		// The path it runs from gives up its end last.
		return []column{{least: firstCol}, {least: secondCol, flex: true}, {flex: true}}, "", nil
	case viewSetup:
		return []column{{least: firstCol}, {flex: true}}, "", nil
	}
	if m.selected != "" {
		// A long service's name gives up its end before what is said of the
		// release does.
		return []column{{least: firstCol, flex: true}, {least: secondCol}, {flex: true}}, "", m.peek(panelKey{m.selected, panelStatus})
	}
	return m.installationsTable()
}
