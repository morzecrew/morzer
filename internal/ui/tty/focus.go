package tty

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/ui"
)

// The views are the open scope's places (spec 0086 row 7): one installation's,
// or the machine's, which scopeTabs lists; and morzer's own.
type viewKind int

const (
	viewOverview viewKind = iota
	viewServices
	viewReleases
	viewBackups
	viewActivity
	viewFleet
	viewMorzer
	viewCount
)

var viewNames = [viewCount]string{"Overview", "Services", "Releases", "Backups", "Activity", "Fleet", "morzer"}

// scopeTabs are the scope's tabs, on keys 1 up (row 4).
func (m *consoleModel) scopeTabs() []viewKind { return tabsOf(m.selected) }

// tabsOf are the tabs of the scope product, "" every installation.
func tabsOf(product string) []viewKind {
	if product == "" {
		return []viewKind{viewOverview, viewServices, viewReleases, viewBackups, viewActivity}
	}
	return []viewKind{viewOverview, viewServices, viewReleases, viewBackups, viewActivity, viewFleet}
}

// paneKind is the column the arrows are in (spec 0086 row 5).
type paneKind int

const (
	paneTable paneKind = iota
	// panePreview is the detail, and its buttons.
	panePreview
	// paneRail is the places.
	paneRail
)

// previewTab is what an installation's Overview reads for the row its cursor is
// on: its status, or one of the reads made only for their own row.
type previewTab int

const (
	tabStatus previewTab = iota
	tabConfig
	tabDoctor
	tabSync
	tabCount
)

// tabRead is what each tab draws from.
var tabRead = [tabCount]panelKind{panelStatus, panelConfig, panelDoctor, panelSync}

// listState is where one list is: the row under the cursor, by its key so a
// refresh that reorders the rows keeps it, and the first row drawn.
type listState struct {
	cursor int
	key    string
	offset int
	// follow keeps the cursor on screen. The wheel scrolls without moving
	// the cursor, and stops it.
	follow bool
}

// crumb is one level drilled into, and what Esc goes back to.
type crumb struct {
	view    viewKind
	focus   paneKind
	service string
	logs    bool
	item    string
	// opsFilter is the Operations filter a drill-in from the journal set
	// aside, given back on Esc; chip, the Activity chip set aside with it.
	opsFilter *string
	chip      int
}

type inputKind int

const (
	inputNone inputKind = iota
	inputFilter
	inputSearch
	inputHelp
	inputJump
)

type sortKind int

const (
	sortAttention sortKind = iota
	sortName
	sortAge
	sortCount
	// sortAsRead is a list's order before s is pressed on it, where the
	// report's own order is the list's.
	sortAsRead sortKind = -1
)

var sortNames = [sortCount]string{"attention", "name", "age"}

// navigation is everything the keys move.
type navigation struct {
	view  viewKind
	focus paneKind
	lists map[int]*listState
	// preview is how far the detail is scrolled, and button which of its
	// buttons the light is on while the arrows are there.
	preview int
	button  int
	// service is the service drilled into, and logs its log shown; a log
	// with no service is every service's. logRow is the row of the Services
	// list the log was opened on or followed to.
	service string
	logs    bool
	logRow  string
	crumbs  []crumb

	help bool
	// helpAt is how far the help overlay is scrolled.
	helpAt int
	input  inputKind
	typed  string
	// jumpMiss is why the : bar's text went nowhere, said until it changes.
	jumpMiss string
	// filter is each list's, by list.
	filter map[int]string
	search string
	// sorts is each list's order, by list, once s has changed it.
	sorts map[int]sortKind
	// chip is Activity's filter chip.
	chip int
	// aside is the filter a row opened from All installations set aside,
	// given back when All installations is chosen again.
	aside map[int]string
}

func newNavigation() navigation {
	return navigation{lists: map[int]*listState{}, filter: map[int]string{}, sorts: map[int]sortKind{}}
}

func (n *navigation) list(id int) *listState {
	l, ok := n.lists[id]
	if !ok {
		l = &listState{follow: true}
		n.lists[id] = l
	}
	return l
}

// keyMap is every binding, so the status bar and the ? overlay are built from
// the keys themselves and cannot drift from them (§5.4).
type keyMap struct {
	move, page, half, ends, focus, open, back, scroll, tabs binding
	filter, next, sort, views, help, quit                   binding
	refresh, logs, doctor, palette, jump, restart           binding
	update, backup, rollback, copy, fleet                   binding
	check, restore, verify, hideRun, openRun                binding

	// One direction each: what a key is matched against. Each pair above,
	// which the help and the hints name, is the union of two of these.
	up, down, pageUp, pageDown, halfUp, halfDown, top, bottom   binding
	nextPane, prevPane, scrollDown, scrollUp, tabLeft, tabRight binding
	nextMatch, prevMatch                                        binding
}

// binding is a key.Binding and its keys as the status bar names them, where
// the help's are too long; both are defined with the keys they match, so the
// hints, the help and what a key does cannot drift (§5.4).
type binding struct {
	key.Binding
	short string
}

func (b binding) hint() string {
	if b.short != "" {
		return b.short
	}
	return b.Help().Key
}

func newBinding(keys ...string) binding {
	return binding{Binding: key.NewBinding(key.WithKeys(keys...))}
}

// pair is a and b's keys as one binding, with the help's keys and words.
func pair(a, b binding, keys, what, short string) binding {
	return binding{
		Binding: key.NewBinding(key.WithKeys(append(a.Keys(), b.Keys()...)...), key.WithHelp(keys, what)),
		short:   short,
	}
}

func help(b binding, keys, what, short string) binding {
	b.SetHelp(keys, what)
	b.short = short
	return b
}

func (m *consoleModel) keys() keyMap {
	arrows, lr, short, sides := "↑ ↓ j k", "← → tab", "↑↓", "← →"
	if !m.palette.Unicode {
		arrows, lr, short, sides = "up down j k", "left right tab", "up/down", "left/right"
	}
	km := keyMap{
		up: newBinding("up", "k"), down: newBinding("down", "j"),
		pageUp: newBinding("pgup"), pageDown: newBinding("pgdown"),
		halfUp: newBinding("ctrl+u"), halfDown: newBinding("ctrl+d"),
		top: newBinding("g", "home"), bottom: newBinding("G", "end"),
		nextPane: newBinding("right", "tab"), prevPane: newBinding("left", "shift+tab"),
		scrollDown: newBinding("J"), scrollUp: newBinding("K"),
		tabLeft: newBinding("["), tabRight: newBinding("]"),
		nextMatch: newBinding("n"), prevMatch: newBinding("N"),
	}
	km.move = pair(km.up, km.down, arrows, "a row, or a line of the detail", short)
	km.page = pair(km.pageDown, km.pageUp, "PgDn PgUp", "a page", "")
	km.half = pair(km.halfDown, km.halfUp, "ctrl+d ctrl+u", "half a page", "")
	km.ends = pair(km.top, km.bottom, "g G", "top and bottom", "")
	km.focus = pair(km.nextPane, km.prevPane, lr, "places, list, buttons", sides)
	km.scroll = pair(km.scrollDown, km.scrollUp, "J K", "scroll the detail from the list", "J/K")
	km.tabs = pair(km.tabLeft, km.tabRight, "[ ]", "Activity's filters", "[ ]")
	km.next = pair(km.nextMatch, km.prevMatch, "n N", "next and previous match", "")
	km.open = help(newBinding("enter"), "enter", "a row's buttons, then the lit one", "")
	km.back = help(newBinding("esc"), "esc", "back: the list, the places, all installations", "")
	km.filter = help(newBinding("/"), "/", "find in the list, or in the detail", "")
	km.sort = help(newBinding("s"), "s", "sort by attention, name or age", "")
	km.views = help(newBinding("1", "2", "3", "4", "5", "6"), fmt.Sprintf("1 to %d", len(m.scopeTabs())), "a place", "")
	km.help = help(newBinding("?"), "?", "this list", "")
	km.quit = help(newBinding("q", "ctrl+c"), "q", "quit", "")
	km.refresh = help(newBinding("r"), "r", "read everything again now", "")
	km.logs = help(newBinding("l"), "l", "logs", "")
	km.doctor = help(newBinding("d"), "d", "run doctor", "")
	km.palette = help(newBinding("ctrl+p"), "ctrl+p", "every command", "ctrl+p")
	km.jump = help(newBinding(":"), ":", "go to a place or an installation by name", "")
	km.update = help(newBinding("u"), "u", "the row's next release: update or roll back", "")
	km.backup = help(newBinding("b"), "b", "back up now", "")
	km.check = help(newBinding("c"), "c", "check for updates; every installation's under all of them", "")
	km.restore = help(newBinding("e"), "e", "restore the chosen backup, once its installation id is typed", "")
	km.verify = help(newBinding("v"), "v", "verify the chosen backup", "")
	km.rollback = help(newBinding("z"), "z", "roll back to the previous release", "")
	km.copy = help(newBinding("y"), "y", "copy the row's image, id or line", "")
	km.fleet = help(newBinding("f"), "f", "read the fleet's rows", "")
	km.hideRun = help(newBinding("h"), "h", "hide the run; the console is yours again", "")
	km.openRun = help(newBinding("o"), "o", "open the run again; with none, the row's installation", "")
	what := "restart the service under the cursor in Services"
	if svc := m.cursorServiceName(); svc != "" {
		what = "restart " + svc
		product := m.selected
		if row, ok := m.currentRow(int(viewServices)); ok && product == "" {
			product = row.product
		}
		if d, ok := m.lastRestart(product, svc); ok {
			what += " " + m.g().dot + " " + about(d) + " down"
		}
	}
	km.restart = help(newBinding("R"), "R", what, "")
	if m.act.Offer == nil {
		for _, b := range []*binding{&km.restart, &km.update, &km.backup, &km.rollback, &km.check, &km.restore, &km.verify} {
			b.SetEnabled(false)
		}
	}
	return km
}

func matches(k string, b binding) bool { return b.Enabled() && slices.Contains(b.Keys(), k) }

func (m *consoleModel) key(k string) tea.Cmd {
	if r := m.run; r != nil && r.asking {
		return m.runKey(k)
	}
	if m.acting != nil {
		return m.actKey(k)
	}
	if m.runShown() {
		return m.runKey(k)
	}
	if m.nav.input != inputNone {
		return m.inputKey(k)
	}
	km := m.keys()
	if m.nav.help {
		switch {
		case matches(k, km.back), matches(k, km.help):
			m.nav.help = false
		case matches(k, km.filter):
			m.nav.input, m.nav.typed, m.nav.helpAt = inputHelp, "", 0
		case matches(k, km.down):
			m.nav.helpAt++
		case matches(k, km.up):
			m.nav.helpAt--
		case matches(k, km.page), matches(k, km.half):
			step := m.helpBox().h - 2
			if matches(k, km.half) {
				step = max(1, step/2)
			}
			if matches(k, km.pageUp) || matches(k, km.halfUp) {
				step = -step
			}
			m.nav.helpAt += step
		case matches(k, km.quit):
			return m.quit()
		}
		return nil
	}
	if m.settingUp != nil {
		// The setup's own keys, but for the rail and what works anywhere
		// (row 22). From the rail, enter and tab reach the setup, which a
		// narrow screen draws only once the rail has let go.
		switch {
		case m.focused() == paneRail && (matches(k, km.up) || matches(k, km.down) || matches(k, km.open) || matches(k, km.focus)):
		case matches(k, km.help), matches(k, km.palette):
		case matches(k, km.openRun) && m.run != nil:
			// A run hidden under the setup (row 16); in a field, o is
			// typed, and esc leaves the field.
		default:
			return m.setupKey(k)
		}
	}
	switch {
	case matches(k, km.quit):
		return m.quit()
	case matches(k, km.openRun) && m.run != nil && m.run.hidden:
		return m.openRun()
	case matches(k, km.help):
		m.nav.help, m.nav.typed, m.nav.helpAt = true, "", 0
	case matches(k, km.palette):
		return m.openAct()
	case matches(k, km.jump):
		m.nav.input, m.nav.typed, m.nav.jumpMiss = inputJump, "", ""

	case matches(k, km.views):
		if tabs := m.scopeTabs(); int(k[0]-'1') < len(tabs) {
			m.jumpTo(tabs[k[0]-'1'])
			return m.readVisible(false)
		}
	case matches(k, km.nextPane):
		m.moveColumn(1)
	case matches(k, km.prevPane):
		m.moveColumn(-1)
	case matches(k, km.up):
		return m.move(-1)
	case matches(k, km.down):
		return m.move(1)
	case matches(k, km.pageDown):
		return m.move(m.paneRows(m.focused()))
	case matches(k, km.pageUp):
		return m.move(-m.paneRows(m.focused()))
	case matches(k, km.halfDown):
		return m.move(max(1, m.paneRows(m.focused())/2))
	case matches(k, km.halfUp):
		return m.move(-max(1, m.paneRows(m.focused())/2))
	case matches(k, km.top):
		return m.move(-1 << 20)
	case matches(k, km.bottom):
		return m.move(1 << 20)
	case matches(k, km.scrollDown):
		m.scrollPreview(1)
	case matches(k, km.scrollUp):
		m.scrollPreview(-1)
	case matches(k, km.open):
		return m.enter()
	case matches(k, km.back):
		return m.back()
	case matches(k, km.tabLeft), matches(k, km.tabRight):
		if m.nav.view == viewActivity {
			m.moveChip(map[bool]int{true: 1, false: -1}[matches(k, km.tabRight)])
		}
	case matches(k, km.filter):
		m.nav.typed = ""
		m.nav.input = inputFilter
		if m.focused() == panePreview {
			m.nav.input = inputSearch
		}
	case matches(k, km.nextMatch):
		m.jumpMatch(1)
	case matches(k, km.prevMatch):
		m.jumpMatch(-1)
	case matches(k, km.sort):
		if id := m.listID(); id != overviewList && id != int(viewMorzer) {
			m.nav.sorts[id] = (m.sortOf(id) + 1) % sortCount // as read, then attention
		}
	case matches(k, km.refresh):
		return m.refresh()
	case matches(k, km.doctor):
		return m.openDoctor()
	default:
		// A button's key presses it from any column; l and R do what
		// they do where no button names them.
		for _, b := range m.pressable() {
			if b.key == k {
				return b.press()
			}
		}
		switch {
		case matches(k, km.logs):
			return m.openLogs()
		case matches(k, km.restart):
			return m.restartService()
		}
	}
	return nil
}

// inputKey types into the filter, the preview's search or the help's find.
func (m *consoleModel) inputKey(k string) tea.Cmd {
	n := &m.nav
	switch k {
	case "ctrl+c":
		return m.quit()
	case "esc":
		if n.input == inputFilter {
			id := m.focusedList()
			delete(n.filter, id)
			if id == int(viewOverview) {
				// The whole list again, with the cursor on the selection.
				l := n.list(id)
				l.key, l.follow = m.selected, true
			}
		}
		n.input, n.typed = inputNone, ""
		return m.followLog()
	case "enter":
		if n.input == inputJump {
			// Read before jump clears the bar's text.
			typed := n.typed
			n.input, n.typed = inputNone, ""
			cmd, miss := m.jump(typed)
			if miss != "" {
				// Kept open, so the name can be mended.
				n.input, n.typed, n.jumpMiss = inputJump, typed, miss
			}
			return cmd
		}
		if n.input == inputSearch {
			n.search = n.typed
			m.jumpMatch(0)
		}
		n.input = inputNone
		return nil
	case "tab":
		if c := m.complete(n.typed); n.input == inputJump && c != n.typed {
			n.typed, n.jumpMiss = c, ""
		}
		return nil
	case "backspace":
		if r := []rune(n.typed); len(r) > 0 {
			n.typed = string(r[:len(r)-1])
		}
	default:
		if r := []rune(k); len(r) == 1 && r[0] >= 0x20 || k == "space" {
			if k == "space" {
				k = " "
			}
			n.typed += k
		}
	}
	n.jumpMiss = ""
	if n.input == inputFilter {
		n.filter[m.focusedList()] = n.typed
		l := n.list(m.focusedList())
		l.cursor, l.offset, l.follow = 0, 0, true
		l.key = ""
		return m.followCursor()
	}
	return nil
}

// followCursor moves a service's log open to the service a filter left
// under the Services list's cursor.
func (m *consoleModel) followCursor() tea.Cmd {
	if m.focusedList() == int(viewServices) {
		return m.followLog()
	}
	return nil
}

// setView shows v, its list focused. A log open on Services is left: it is
// that view's alone, and showLogs opens it after.
func (m *consoleModel) setView(v viewKind) {
	m.nav.view, m.nav.focus, m.nav.preview, m.nav.button, m.nav.logs = v, paneTable, 0, 0, false
}

// focused is the column the arrows are in.
func (m *consoleModel) focused() paneKind { return m.nav.focus }

// moveColumn goes a column over: from the places to the list, from the list to
// the detail's buttons, along them, and back (spec 0086 row 5).
func (m *consoleModel) moveColumn(step int) {
	n := &m.nav
	switch {
	case m.settingUp != nil:
		if step > 0 {
			n.focus = paneTable
		} else if m.focused() == paneTable {
			n.focus = paneRail
		}
	case n.focus == paneRail && step > 0:
		n.focus = paneTable
	case n.focus == paneTable && step < 0:
		n.focus = paneRail
	case n.focus == paneTable:
		m.enterDetail()
	case n.focus == panePreview:
		if at := m.buttonAt() + step; at < 0 {
			n.focus = paneTable
		} else {
			n.button = min(at, max(0, len(m.buttons())-1))
		}
	}
}

// enterDetail puts the light on the first of the row's buttons, its detail in
// the list's place where the places are not drawn.
func (m *consoleModel) enterDetail() {
	if len(m.buttons()) == 0 {
		return
	}
	m.toButton(0)
}

// toButton puts the arrows on a button of the row, which stays the row chosen:
// the Overview's, not yet moved, is otherwise what needs a look most, and a
// read could change it under its buttons.
func (m *consoleModel) toButton(at int) {
	id := m.listID()
	if r, ok := m.currentRow(id); ok {
		l := m.nav.list(id)
		l.cursor, l.key = m.cursorAt(id, m.listRows(id)), r.key
	}
	m.nav.focus, m.nav.button = panePreview, at
}

// underLight is the row whose buttons the arrows are on, and the one lit.
func (m *consoleModel) underLight() (key string, lit button) {
	r, _ := m.currentRow(m.listID())
	if bs := m.buttons(); len(bs) > 0 {
		lit = bs[m.buttonAt()]
	}
	return r.key, lit
}

// holdLight keeps the light on button lit of the row key, wherever a read moved
// it among the row's. Where the row or the button is gone, or its command is of
// another release or backup now, the light goes back to the list. A log is its
// service's, whose row may go.
func (m *consoleModel) holdLight(key string, lit button) {
	if m.focused() != panePreview {
		return
	}
	if r, _ := m.currentRow(m.listID()); r.key == key || m.nav.logs {
		at := slices.IndexFunc(m.buttons(), func(b button) bool {
			return b.key == lit.key && b.command == lit.command && (b.key != "" || b.label == lit.label)
		})
		if at >= 0 {
			m.nav.button = at
			return
		}
	}
	m.nav.focus, m.nav.button = paneTable, 0
}

// opens says Enter does something on the list's row: a row has buttons to go to,
// and a run's row one that opens it.
func (m *consoleModel) opens() bool { return len(m.buttons()) > 0 }

// listID is the list the view shows.
func (m *consoleModel) listID() int {
	if m.nav.view == viewOverview && m.selected != "" {
		return overviewList
	}
	return int(m.nav.view)
}

// focusedList is the list a filter narrows and s sorts.
func (m *consoleModel) focusedList() int { return m.listID() }

// paneRows is how many rows of a column its list or scrolled text has.
func (m *consoleModel) paneRows(p paneKind) int {
	lay := m.layout()
	switch {
	case p == panePreview && lay.detail.w > 0:
		return max(1, m.drawDetail(lay.detail).rows)
	case p == paneTable && lay.list.w > 0 && m.settingUp == nil && !m.empty():
		cols, _, _ := m.viewColumns()
		height := lay.list.h - len(m.listTop(lay.list))
		if titled(cols) {
			height--
		}
		return rowsShown(len(m.listRows(m.listID())), height)
	}
	return max(1, m.height/2)
}

// textWidth is the detail's text's.
func (m *consoleModel) textWidth() int {
	if w := m.layout().detail.w; w > 0 {
		return max(1, w-4)
	}
	return max(1, m.width-4)
}

// move moves what has focus by step lines: the cursor of a list, over the blank
// lines between groups, the place, or the detail's scroll.
func (m *consoleModel) move(step int) tea.Cmd {
	switch m.focused() {
	case panePreview:
		m.scrollPreview(step)
		return nil
	case paneRail:
		return m.placeMove(step)
	}
	id := m.listID()
	rows := m.listRows(id)
	if len(rows) == 0 {
		return nil
	}
	at := m.cursorAt(id, rows)
	i := max(0, min(len(rows)-1, at+step))
	way := 1
	if step < 0 {
		way = -1
	}
	for i > 0 && i < len(rows)-1 && rows[i].blank {
		i += way
	}
	return m.putCursor(id, rows, i, -1)
}

// putCursor puts a list's cursor on row i, the list from offset, or from where
// the row shows at -1; and reads what the row's detail alone draws.
func (m *consoleModel) putCursor(id int, rows []row, i, offset int) tea.Cmd {
	if rows[i].blank {
		return nil
	}
	l := m.nav.list(id)
	moved := m.cursorAt(id, rows) != i
	l.cursor, l.key, l.follow = i, rows[i].key, true
	if offset < 0 {
		offset = keepOnScreen(l.offset, i, m.paneRows(paneTable))
	}
	l.offset = offset
	if !moved {
		return nil
	}
	m.nav.preview, m.nav.button = 0, 0
	if id == overviewList {
		return m.readVisible(false)
	}
	return m.followLog()
}

// keepOnScreen is the first row to draw so that row i shows in rows rows.
func keepOnScreen(offset, i, rows int) int {
	rows = max(1, rows)
	switch {
	case i < offset:
		return i
	case i >= offset+rows:
		return i - rows + 1
	}
	return offset
}

func (m *consoleModel) scrollPreview(step int) {
	last := max(0, len(m.detailText(m.textWidth()))-m.paneRows(panePreview))
	// From where it is drawn: a search hit near the end is past the last
	// offset, which the drawing clamps to.
	m.nav.preview = max(0, min(last, min(last, m.nav.preview)+step))
}

// enter acts on what is lit: a place hands the arrows to its list, a row to its
// buttons, and a button is pressed.
func (m *consoleModel) enter() tea.Cmd {
	if !m.fits() {
		return nil // nothing is drawn to act on
	}
	switch m.focused() {
	case paneRail:
		m.nav.focus = paneTable
		return nil
	case panePreview:
		if bs := m.buttons(); len(bs) > 0 {
			return bs[m.buttonAt()].press()
		}
		return nil
	}
	if row, ok := m.currentRow(m.listID()); ok && row.key == runRowKey {
		return m.openRun()
	}
	if m.litButton() == 0 {
		return m.buttons()[0].press()
	}
	m.enterDetail()
	return nil
}

// openServiceLog reads the log of the service under the cursor: every
// replica's lines, each under its own prefix. A one-off run has none there.
func (m *consoleModel) openServiceLog() tea.Cmd {
	row, ok := m.currentRow(int(viewServices))
	if !ok {
		return nil
	}
	svc, ok := m.cursorService()
	switch {
	case ok && svc.OneOff:
		return nil
	case ok && m.selected == "":
		return m.openLogIn(svc)
	}
	cmd := m.showLogs(row.label, row.label)
	m.nav.logRow = row.key
	return cmd
}

// followLog shows the log of the service under the Services list's cursor
// when another service's log is shown: the preview follows the table, and
// the breadcrumb names the service shown. Every service's log stays as it is.
func (m *consoleModel) followLog() tea.Cmd {
	n := &m.nav
	if n.view != viewServices || !n.logs || n.service == "" {
		return nil
	}
	row, ok := m.currentRow(int(viewServices))
	if !ok || row.key == n.logRow {
		return nil
	}
	if k := len(n.crumbs) - 1; k >= 0 && n.crumbs[k].item == n.service {
		n.crumbs[k].item = row.label
	}
	n.service, n.logRow, n.preview = row.label, row.key, 0
	return m.request(panelLogs)
}

// oneOffShown is a one-off run's row in a service's log: its output is not in
// that log, so no log is read for it.
func (m *consoleModel) oneOffShown() bool {
	n := &m.nav
	if n.view != viewServices || !n.logs || n.service == "" {
		return false
	}
	svc, ok := m.cursorService()
	return ok && svc.OneOff && svc.Name == n.service
}

// drillToOperation opens the Operations view on the operation key. A filter
// or a chip there that would hide it is set aside until Esc, so the operation
// shown is the one chosen.
func (m *consoleModel) drillToOperation(key string) {
	n := &m.nav
	if f, ok := n.filter[int(viewActivity)]; ok && len(n.crumbs) > 0 {
		n.crumbs[len(n.crumbs)-1].opsFilter = &f
		delete(n.filter, int(viewActivity))
	}
	n.chip = 0
	m.setView(viewActivity)
	l := n.list(int(viewActivity))
	l.key, l.follow = key, true
}

// push remembers where the operator is before drilling into item.
func (m *consoleModel) push(item string) {
	n := &m.nav
	n.crumbs = append(n.crumbs, crumb{view: n.view, focus: m.focused(), service: n.service, logs: n.logs, item: item, chip: n.chip})
}

// back is Esc (spec 0086 row 6): what was opened from a row, then the buttons,
// then the list, then the installation. Where the places are not drawn, the last
// closes them.
func (m *consoleModel) back() tea.Cmd {
	n := &m.nav
	switch {
	case len(n.crumbs) > 0:
		c := n.crumbs[len(n.crumbs)-1]
		n.crumbs = n.crumbs[:len(n.crumbs)-1]
		n.view, n.focus, n.service, n.logs = c.view, c.focus, c.service, c.logs
		n.preview, n.button = 0, 0
		if c.opsFilter != nil {
			n.filter[int(viewActivity)] = *c.opsFilter
		}
		n.chip = c.chip
		if tail, _ := m.peek(panelKey{m.selected, panelLogs}).value.(logTail); n.logs && tail.service != n.service {
			// Another log was read since: the one returned to is read
			// again, not left reading.
			return m.request(panelLogs)
		}
	case n.focus == panePreview:
		n.focus = paneTable
	case n.focus == paneTable:
		n.focus = paneRail
	case m.selected != "" && m.severalScopes():
		return m.goScope("")
	case !m.placesFit():
		n.focus = paneTable
	}
	return nil
}

// showLogs drills into a service's log, or every service's with service "",
// and reads it: asking for a log is the request it is read on.
func (m *consoleModel) showLogs(service, item string) tea.Cmd {
	if m.selected == "" {
		return nil
	}
	n := &m.nav
	m.push(item)
	if n.view != viewServices {
		m.setView(viewServices)
	}
	n.service, n.logs, n.preview, n.button, n.focus = service, true, 0, 0, panePreview
	return m.request(panelLogs)
}

func (m *consoleModel) openLogs() tea.Cmd {
	if m.nav.view == viewServices && !m.nav.logs {
		if _, ok := m.currentRow(int(viewServices)); ok {
			return m.openServiceLog()
		}
	}
	if m.nav.logs {
		return m.request(panelLogs)
	}
	return m.showLogs("", "logs")
}

// openDoctor shows the Overview's Doctor row and runs doctor.
func (m *consoleModel) openDoctor() tea.Cmd {
	if m.selected == "" {
		return nil
	}
	if m.nav.view != viewOverview {
		m.push("doctor")
		m.setView(viewOverview)
	}
	m.goRow(overviewList, rowDoctor)
	return m.request(panelDoctor)
}

// goRow puts a list's cursor on the row key names, and drops the list's filter
// where it leaves that row out.
func (m *consoleModel) goRow(id int, key string) {
	l := m.nav.list(id)
	l.key, l.follow, m.nav.preview, m.nav.button = key, true, 0, 0
	if m.nav.filter[id] != "" && !slices.ContainsFunc(m.listRows(id), func(r row) bool { return r.key == key }) {
		delete(m.nav.filter, id)
	}
}

// request asks for a read made only on request, when the terminal can show
// it. With every place held by a read already out, it says why nothing ran.
// errReadsOut is a request refused for want of a free slot.
var errReadsOut = fmt.Errorf("%d reads are out; r again once one returns", consoleMaxRead)

func (m *consoleModel) request(kind panelKind) tea.Cmd {
	if m.selected == "" || !m.fits() || kind == panelLogs && m.oneOffShown() {
		return nil
	}
	cmd := m.readPanel(kind)
	switch o := m.observation(panelKey{m.selected, kind}); {
	case cmd != nil:
		// A refusal was not a read, and is not this one's. A read that
		// failed is kept until one succeeds, so a report kept from before
		// it is still drawn as not current while the retry runs.
		if o.value == nil || errors.Is(o.err, errReadsOut) {
			o.err = nil
		}
	case !o.pending && o.err == nil:
		// A read that failed stays what the pane says: the refusal is
		// not news about the report.
		o.err = errReadsOut
	}
	return cmd
}

// refresh is r: read everything shown again now, and run the on-request read
// shown, first, so the refreshes cannot take its place among the four
// (decision 18).
func (m *consoleModel) refresh() tea.Cmd {
	var request tea.Cmd
	if kind, ok := m.requestShown(); ok && !m.nav.help {
		request = m.request(kind)
	}
	return tea.Batch(request, m.readInventory(), m.readVisible(true))
}

// requestShown is the on-request read on screen, if one is.
func (m *consoleModel) requestShown() (panelKind, bool) {
	wide, focus := m.placesFit(), m.focused()
	switch {
	case m.overviewRow() == rowDoctor && (wide || focus != paneRail):
		return panelDoctor, true
	case m.nav.view == viewServices && m.nav.logs && (wide || focus == panePreview):
		return panelLogs, true
	case m.nav.view == viewFleet:
		return panelFleet, true
	}
	return 0, false
}

// shownReads are the selected installation's reads what is on screen draws:
// the view's own, and on every tab the journal, which Activity lists and
// whose costs the buttons, the palette and a review say.
func (m *consoleModel) shownReads() []panelKind {
	var kinds []panelKind
	switch m.nav.view {
	case viewOverview:
		kinds = []panelKind{tabRead[m.tab()]}
	case viewServices:
		kinds = []panelKind{panelStatus}
		if m.nav.logs {
			kinds = append(kinds, panelLogs)
		}
	case viewBackups:
		kinds = []panelKind{panelBackups}
	case viewFleet:
		kinds = []panelKind{panelFleet}
	}
	return append(kinds, panelHistory)
}

// jumpMatch moves the preview to the next line holding the search after the
// one it is on, the previous one before it, or with step 0 the first. The
// match drawn is the hit the preview is on, so a change of tab or of what the
// preview shows cannot leave the count pointing past its hits.
func (m *consoleModel) jumpMatch(step int) {
	hits := m.searchHits()
	if len(hits) == 0 {
		return
	}
	at, i := m.nav.preview, 0
	switch {
	case step > 0:
		if i, _ = slices.BinarySearch(hits, at+1); i == len(hits) {
			i = 0
		}
	case step < 0:
		i, _ = slices.BinarySearch(hits, at)
		if i--; i < 0 {
			i = len(hits) - 1
		}
	}
	m.nav.preview = hits[i]
}

// searchHits are the preview's lines holding the search, case aside.
func (m *consoleModel) searchHits() []int {
	q := strings.ToLower(m.nav.search)
	if q == "" {
		return nil
	}
	var hits []int
	for i, l := range m.detailText(m.textWidth()) {
		if strings.Contains(strings.ToLower(stripped(l)), q) {
			hits = append(hits, i)
		}
	}
	return hits
}

// searchWhere is which of the search's matches the detail is on.
func (m *consoleModel) searchWhere() string {
	hits := m.searchHits()
	switch i := slices.Index(hits, m.nav.preview); {
	case i >= 0:
		return fmt.Sprintf("match %d of %d", i+1, len(hits))
	case len(hits) == 1:
		return "1 match"
	case len(hits) > 0:
		return fmt.Sprintf("%d matches", len(hits))
	}
	return "no match"
}

// click chooses the place or the row under the pointer, or presses the button
// (decision 13). In the palette it runs the row under it, and outside it closes
// it (spec 0085 row 21).
func (m *consoleModel) click(at tea.Mouse) tea.Cmd {
	if at.Button != tea.MouseLeft || !m.fits() {
		// Below its least size the console draws only that it needs more.
		return nil
	}
	if r := m.run; r != nil && r.asking || m.acting == nil && m.runShown() {
		return m.runBox().pressAt(at.X, at.Y)
	}
	if a := m.acting; a != nil {
		if a.stage != actMenu {
			return m.reviewBox().pressAt(at.X, at.Y)
		}
		r, rowAt := m.paletteBox()
		switch {
		case !r.contains(at.X, at.Y):
			m.closeAct()
		case rowAt[at.Y-r.y] >= 0:
			a.cursor = rowAt[at.Y-r.y]
			return m.paletteKey("enter")
		}
		return nil
	}
	if m.nav.help {
		return nil
	}
	lay := m.layout()
	switch {
	case lay.places.contains(at.X, at.Y):
		return m.placeClick(at.Y)
	case !m.placesFit() && m.focused() == paneRail:
		// Beside the places, on the screen they are over: they close.
		m.nav.focus = paneTable
		return nil
	case m.settingUp != nil && lay.list.contains(at.X, at.Y):
		return m.setupClick(at.X-lay.list.x, at.Y-lay.list.y-m.setupTop())
	case lay.bar.contains(at.X, at.Y) && m.run != nil && m.run.hidden && at.X >= m.width-2-ui.Width(m.runChip()):
		return m.openRun()
	case lay.detail.contains(at.X, at.Y):
		d := m.drawDetail(lay.detail)
		for i, s := range d.spans {
			if at.Y == s[0] && at.X >= s[1] && at.X < s[2] {
				m.toButton(d.first + i)
				return d.buttons[i].press()
			}
		}
		return nil
	case lay.list.contains(at.X, at.Y) && !m.empty():
		return m.listClick(lay.list, at.X, at.Y)
	}
	return nil
}

// listClick chooses the row, or the chip, drawn at x, y.
func (m *consoleModel) listClick(r rect, x, y int) tea.Cmd {
	m.nav.focus = paneTable
	top := m.listTop(r)
	if m.nav.view == viewActivity {
		chips := m.chipLine()
		for i, l := range top {
			if from, _, ok := strings.Cut(l, chips); ok && y == r.y+i {
				return m.chipClick(r.x+ui.Width(from), x)
			}
		}
	}
	cols, _, _ := m.viewColumns()
	first := r.y + len(top)
	if titled(cols) {
		first++
	}
	id := m.listID()
	rows := m.listRows(id)
	visible := m.paneRows(paneTable)
	i := y - first
	if i < 0 || i >= visible {
		return nil
	}
	// The list stays where it was drawn.
	offset := m.drawnOffset(id, rows, visible)
	if offset+i >= len(rows) {
		return nil
	}
	return m.putCursor(id, rows, offset+i, offset)
}

// wheel scrolls the column under the pointer, the arrows left where they are; in
// the palette it moves along the rows, which scroll around it (spec 0085 row 21).
func (m *consoleModel) wheel(at tea.Mouse) {
	if !m.fits() {
		return
	}
	step := 3
	switch at.Button {
	case tea.MouseWheelUp:
		step = -3
	case tea.MouseWheelDown:
	default:
		return
	}
	if r := m.run; r != nil && r.asking {
		// Nothing under the question moves.
		return
	}
	if r := m.run; r != nil && m.acting == nil && m.runShown() {
		if r.reading {
			r.scroll += step
		}
		return
	}
	if a := m.acting; a != nil {
		if a.stage == actMenu {
			a.cursor = max(0, min(len(m.paletteShown())-1, a.cursor+step/3))
		}
		return
	}
	if m.nav.help || m.settingUp != nil {
		// Nothing under the setup scrolls.
		return
	}
	switch lay := m.layout(); {
	case lay.places.contains(at.X, at.Y):
	case lay.detail.contains(at.X, at.Y):
		m.scrollPreview(step)
	case lay.list.contains(at.X, at.Y):
		id := m.listID()
		rows := m.listRows(id)
		l := m.nav.list(id)
		last := max(0, len(rows)-m.paneRows(paneTable))
		l.offset, l.follow = max(0, min(last, m.drawnOffset(id, rows, m.paneRows(paneTable))+step)), false
	}
}
