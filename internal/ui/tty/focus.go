package tty

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
)

// The views are the tabs of the rail's scope (spec 0085 row 4): one
// installation's, or the machine's, which scopeTabs lists.
type viewKind int

const (
	viewOverview viewKind = iota
	viewServices
	viewReleases
	viewBackups
	viewActivity
	viewFleet
	viewCount
)

var viewNames = [viewCount]string{"Overview", "Services", "Releases", "Backups", "Activity", "Fleet"}

// scopeTabs are the scope's tabs, on keys 1 up (row 4).
func (m *consoleModel) scopeTabs() []viewKind { return tabsOf(m.selected) }

// tabsOf are the tabs of the scope product, "" every installation.
func tabsOf(product string) []viewKind {
	if product == "" {
		return []viewKind{viewOverview, viewServices, viewReleases, viewBackups, viewActivity}
	}
	return []viewKind{viewOverview, viewServices, viewReleases, viewBackups, viewActivity, viewFleet}
}

// paneKind is one pane of the focus ring (decision 6).
type paneKind int

const (
	paneTable paneKind = iota
	paneOps
	panePreview
	// paneRail is the installations on the left, the scope's chooser (row 3).
	paneRail
	// paneNeeds is Needs you, under every installation's matrix (row 74).
	paneNeeds
)

// previewTab is one tab of an installation's Overview: what has no tab of
// its own among the scope's (p1#2).
type previewTab int

const (
	tabStatus previewTab = iota
	tabConfig
	tabDoctor
	tabSync
	tabCount
)

var tabNames = [tabCount]string{"Status", "Config", "Doctor", "Sync"}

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
	opened  bool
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
	// preview is how far the preview is scrolled, tab which tab it shows
	// on the Installations view.
	preview int
	tab     previewTab
	// opened is the preview at full width on a narrow terminal.
	opened bool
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
	// chip is Activity's filter chip with All installations chosen.
	chip int
	// aside is the filter a row opened from All installations set aside,
	// given back when All installations is chosen again.
	aside map[int]string
}

// opsList is the operations pane's list, beside each view's own.
const opsList = int(viewCount)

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
	arrows, lr, short := "↑ ↓ j k", "[ ] ← →", "↑↓"
	if !m.palette.Unicode {
		arrows, lr, short = "up down j k", "[ ] left right", "j/k"
	}
	km := keyMap{
		up: newBinding("up", "k"), down: newBinding("down", "j"),
		pageUp: newBinding("pgup"), pageDown: newBinding("pgdown"),
		halfUp: newBinding("ctrl+u"), halfDown: newBinding("ctrl+d"),
		top: newBinding("g", "home"), bottom: newBinding("G", "end"),
		nextPane: newBinding("tab"), prevPane: newBinding("shift+tab"),
		scrollDown: newBinding("J"), scrollUp: newBinding("K"),
		tabLeft: newBinding("[", "left"), tabRight: newBinding("]", "right"),
		nextMatch: newBinding("n"), prevMatch: newBinding("N"),
	}
	km.move = pair(km.up, km.down, arrows, "one line", short)
	km.page = pair(km.pageDown, km.pageUp, "PgDn PgUp", "a page", "")
	km.half = pair(km.halfDown, km.halfUp, "ctrl+d ctrl+u", "half a page", "")
	km.ends = pair(km.top, km.bottom, "g G", "top and bottom", "")
	km.focus = pair(km.nextPane, km.prevPane, "tab shift+tab", "next and previous pane", "tab")
	km.scroll = pair(km.scrollDown, km.scrollUp, "J K", "scroll the preview", "J/K")
	km.tabs = pair(km.tabLeft, km.tabRight, lr, "the overview's tabs, or every installation's activity chips", "[ ]")
	km.next = pair(km.nextMatch, km.prevMatch, "n N", "next and previous match", "")
	km.open = help(newBinding("enter"), "enter", "open", "")
	km.back = help(newBinding("esc"), "esc", "back, then all installations", "")
	km.filter = help(newBinding("/"), "/", "filter this list, or search the preview", "")
	km.sort = help(newBinding("s"), "s", "sort by attention, name or age", "")
	km.views = help(newBinding("1", "2", "3", "4", "5", "6"), fmt.Sprintf("1 to %d", len(m.scopeTabs())), "the tabs", "")
	km.help = help(newBinding("?"), "?", "this list", "")
	km.quit = help(newBinding("q", "ctrl+c"), "q", "quit", "")
	km.refresh = help(newBinding("r"), "r", "read everything again now", "")
	km.logs = help(newBinding("l"), "l", "logs", "")
	km.doctor = help(newBinding("d"), "d", "run doctor", "")
	km.palette = help(newBinding("ctrl+p"), "ctrl+p", "every command", "ctrl+p")
	km.jump = help(newBinding(":"), ":", "go to a tab or an installation by name", "")
	km.update = help(newBinding("u"), "u", "the row's next release: update or roll back", "")
	km.backup = help(newBinding("b"), "b", "back up now", "")
	km.check = help(newBinding("c"), "c", "check for updates; every installation's under all of them", "")
	km.restore = help(newBinding("e"), "e", "restore the chosen backup, once its installation id is typed", "")
	km.verify = help(newBinding("v"), "v", "verify the chosen backup", "")
	km.rollback = help(newBinding("z"), "z", "roll back to the previous release", "")
	km.copy = help(newBinding("y"), "y", "copy the row's image, id or line", "")
	km.fleet = help(newBinding("f"), "f", "read the fleet's rows", "")
	km.hideRun = help(newBinding("h"), "h", "hide the run; the console is yours again", "")
	km.openRun = help(newBinding("o"), "o", "open the run again", "")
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
	case matches(k, km.openRun):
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
		m.cycleFocus(1)
	case matches(k, km.prevPane):
		m.cycleFocus(-1)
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
	case matches(k, km.tabLeft):
		return m.switchTab(-1)
	case matches(k, km.tabRight):
		return m.switchTab(1)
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
		id := m.focusedList()
		m.nav.sorts[id] = (m.sortOf(id) + 1) % sortCount // as read, then attention
	case matches(k, km.refresh):
		return m.refresh()
	case matches(k, km.doctor):
		return m.openDoctor()
	default:
		// A button's key presses it, where it is drawn (row 6); l and R
		// do what they did where no button names them.
		for _, b := range m.buttons() {
			if b.key == k && m.buttonsDrawn() {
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
	m.nav.view, m.nav.focus, m.nav.preview, m.nav.logs = v, paneTable, 0, false
}

// mainPanes are the panes right of the rail: one installation's Overview
// alone; the machine's over its journal, with no detail (p1#7); else a list
// and its detail, side by side where they fit, the detail in the list's
// place once opened where they do not (p1#3).
func (m *consoleModel) mainPanes() []paneKind {
	switch {
	case m.nav.view == viewOverview && m.selected != "":
		return []paneKind{panePreview}
	case m.nav.view == viewOverview:
		return []paneKind{paneTable, paneNeeds, paneOps}
	case !m.wide() && m.nav.opened:
		return []paneKind{panePreview}
	case !m.wide():
		return []paneKind{paneTable}
	default:
		return []paneKind{paneTable, panePreview}
	}
}

// panes is the focus ring: the main panes, then the rail.
func (m *consoleModel) panes() []paneKind {
	return append(m.mainPanes(), paneRail)
}

// shown are the panes drawn: the rail beside the main panes where it fits,
// and where it does not, the rail alone while it has focus (p1#3).
func (m *consoleModel) shown() []paneKind {
	switch {
	case m.railFits():
		return m.panes()
	case m.focused() == paneRail:
		return []paneKind{paneRail}
	}
	return m.mainPanes()
}

func (m *consoleModel) cycleFocus(step int) {
	ring := m.panes()
	i := slices.Index(ring, m.focused())
	m.nav.focus = ring[((i+step)%len(ring)+len(ring))%len(ring)]
}

// focused is the pane with focus, of those in the ring.
func (m *consoleModel) focused() paneKind {
	if slices.Contains(m.panes(), m.nav.focus) {
		return m.nav.focus
	}
	return m.mainPanes()[0]
}

// focusedList is the list the keys move: the view's, or another pane's.
func (m *consoleModel) focusedList() int { return m.listOf(m.focused()) }

// listOf is the list pane p shows.
func (m *consoleModel) listOf(p paneKind) int {
	switch p {
	case paneOps:
		return opsList
	case paneNeeds:
		return needsList
	}
	return int(m.nav.view)
}

// move moves what has focus by step lines: the cursor of a list, or the
// preview's scroll.
func (m *consoleModel) move(step int) tea.Cmd {
	switch m.focused() {
	case panePreview:
		m.scrollPreview(step)
		return nil
	case paneRail:
		return m.railMove(step)
	}
	id := m.focusedList()
	rows := m.listRows(id)
	if len(rows) == 0 {
		return nil
	}
	l := m.nav.list(id)
	i := rowIndex(rows, l.key, l.cursor)
	i = max(0, min(len(rows)-1, i+step))
	l.cursor, l.key, l.follow = i, rows[i].key, true
	l.offset = keepOnScreen(l.offset, i, m.paneRows(m.focused()))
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
	last := max(0, len(m.previewLines(m.previewWidth()))-m.paneRows(panePreview))
	// From where it is drawn: a search hit near the end is past the last
	// offset, which the drawing clamps to.
	m.nav.preview = max(0, min(last, min(last, m.nav.preview)+step))
}

// enter drills one level (decision 6): an installation in the machine's list
// is chosen in the rail (p1#7), a service opens its log, a journal entry the
// Activity tab on it. The rail hands the keys to what it chose. Where a list
// and its detail do not fit side by side, the first Enter shows the detail in
// the list's place.
func (m *consoleModel) enter() tea.Cmd {
	n := &m.nav
	focus := m.focused()
	if row, ok := m.currentRow(int(viewActivity)); ok && row.key == runRowKey && n.view == viewActivity && focus == paneTable {
		return m.openRun()
	}
	switch {
	case focus == paneRail:
		m.nav.focus = m.mainPanes()[0]
		return nil
	case focus == paneTable && n.view == viewOverview:
		row, ok := m.currentRow(int(viewOverview))
		if !ok {
			return nil
		}
		return m.choose(row.product)
	case focus == paneNeeds:
		return m.pressNeed()
	}
	if !m.wide() && !n.opened && focus != panePreview {
		row, ok := m.currentRow(m.focusedList())
		if !ok {
			return nil
		}
		m.push(row.label)
		n.opened, n.preview = true, 0
		if focus == paneOps {
			// The operation, in the Operations view, as Enter shows it on
			// a wide terminal; Esc comes back to the journal pane.
			m.drillToOperation(row.key)
			n.opened = true
			return m.readVisible(false)
		}
		return nil
	}
	if focus == panePreview && m.wide() {
		return nil
	}
	switch {
	case n.view == viewOverview && focus == paneOps:
		row, ok := m.currentRow(opsList)
		if !ok {
			return nil
		}
		m.push(row.label)
		m.drillToOperation(row.key)
		n.opened = false
		return m.readVisible(false)
	case m.selected == "" && (n.view == viewServices || n.view == viewReleases || n.view == viewBackups):
		// A row of every installation's opens in its installation, on the
		// same tab: a narrow one once its detail is read.
		return m.openRow()
	case n.view == viewServices && !n.logs:
		return m.openServiceLog()
	}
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
	n.crumbs = append(n.crumbs, crumb{view: n.view, focus: m.focused(), opened: n.opened, service: n.service, logs: n.logs, item: item, chip: n.chip})
}

// back pops one level: the breadcrumb, then the detail opened in the list's
// place, then the scope, to every installation (row 5), then the focus, back
// to the list.
func (m *consoleModel) back() tea.Cmd {
	n := &m.nav
	switch {
	case len(n.crumbs) > 0:
		c := n.crumbs[len(n.crumbs)-1]
		n.crumbs = n.crumbs[:len(n.crumbs)-1]
		n.view, n.focus, n.opened, n.service, n.logs = c.view, c.focus, c.opened, c.service, c.logs
		n.preview = 0
		if c.opsFilter != nil {
			n.filter[int(viewActivity)] = *c.opsFilter
		}
		n.chip = c.chip
		if tail, _ := m.peek(panelKey{m.selected, panelLogs}).value.(logTail); n.logs && tail.service != n.service {
			// Another log was read since: the one returned to is read
			// again, not left reading.
			return m.request(panelLogs)
		}
	case n.opened:
		n.opened = false
	case m.selected != "":
		return m.choose("")
	case n.focus != paneTable:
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
	n.service, n.logs, n.preview = service, true, 0
	if m.wide() {
		n.focus = panePreview
	} else {
		n.opened = true
	}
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

// openDoctor shows the Overview's Doctor tab and runs doctor.
func (m *consoleModel) openDoctor() tea.Cmd {
	if m.selected == "" {
		return nil
	}
	if m.nav.view != viewOverview {
		m.push("doctor")
		m.setView(viewOverview)
	}
	m.nav.tab, m.nav.preview = tabDoctor, 0
	return m.request(panelDoctor)
}

func (m *consoleModel) switchTab(step int) tea.Cmd {
	if m.nav.view == viewActivity && m.selected == "" {
		m.moveChip(step)
		return nil
	}
	if m.nav.view != viewOverview || m.selected == "" {
		return nil
	}
	m.nav.tab = previewTab((int(m.nav.tab) + step + int(tabCount)) % int(tabCount))
	m.nav.preview = 0
	return m.readVisible(false)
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
	switch {
	case m.nav.view == viewOverview && m.nav.tab == tabDoctor && m.previewShown():
		return panelDoctor, true
	case m.nav.view == viewServices && m.nav.logs && m.previewShown():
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
		kinds = []panelKind{tabRead[m.nav.tab]}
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
	for i, l := range m.previewLines(m.previewWidth()) {
		if strings.Contains(strings.ToLower(stripped(l)), q) {
			hits = append(hits, i)
		}
	}
	return hits
}

// click focuses the pane under the pointer and selects the row under it,
// chooses in the rail, opens a tab, or presses a button (decision 13, row 6).
// In the palette it runs the row under it, and outside it closes it (row 21).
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
	if x, ok := m.chipAt(); ok && at.Y == 0 && at.X >= x && at.X < m.width-1 {
		// The chip (row 16), where it is drawn.
		return m.openRun()
	}
	lay := m.layout()
	if m.settingUp != nil && lay.main.contains(at.X, at.Y) {
		return m.setupClick(at.X-lay.main.x, at.Y-lay.main.y)
	}
	if lay.main.w > 0 && m.settingUp == nil && at.X >= lay.main.x {
		switch at.Y {
		case lay.main.y + 1:
			for i, span := range m.tabSpans(lay.main) {
				if at.X >= span[0] && at.X < span[1] {
					m.jumpTo(m.scopeTabs()[i])
					return m.readVisible(false)
				}
			}
			return nil
		case lay.main.y + 2:
			_, spans := m.buttonLine()
			for i, b := range m.buttons() {
				if x := at.X - lay.main.x; x >= spans[i][0] && x < spans[i][1] {
					return b.press()
				}
			}
			return nil
		}
	}
	for _, p := range m.shown() {
		r := lay.rect(p)
		if !r.contains(at.X, at.Y) {
			continue
		}
		m.nav.focus = p
		if p == paneRail {
			return m.railClick(at.Y - r.y)
		}
		if p == panePreview {
			if at.Y == r.y+1 && m.nav.view == viewOverview {
				for t, span := range m.previewTabSpans(r) {
					if at.X >= span[0] && at.X < span[1] {
						m.nav.tab, m.nav.preview = previewTab(t), 0
						return m.readVisible(false)
					}
				}
			}
			return nil
		}
		if y := at.Y - r.y - 1; p == paneTable && y == 0 && m.nav.view == viewActivity && m.selected == "" {
			return m.chipClick(r, at.X)
		}
		id := m.listOf(p)
		rows := m.listRows(id)
		l := m.nav.list(id)
		// The pane's border, what it says above its table, the table's
		// header row, then the rows drawn.
		y := at.Y - r.y - 2 - len(m.listHead(p))
		visible := m.paneRows(p)
		if y < 0 || y >= visible {
			return nil
		}
		offset := m.drawnOffset(id, rows, visible)
		i := offset + y
		if i >= len(rows) {
			return nil
		}
		// The list stays where it was drawn.
		l.cursor, l.key, l.follow, l.offset = i, rows[i].key, true, offset
		if p == paneNeeds && m.needButton(r, rows[i], at.X) {
			return m.pressNeed()
		}
		return m.followLog()
	}
	return nil
}

// wheel scrolls the pane under the pointer, without moving focus; in the
// palette it moves along the rows, which scroll around it (row 21).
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
		// Nothing under the setup scrolls: its panes are not drawn.
		return
	}
	lay := m.layout()
	for _, p := range m.shown() {
		if p == paneRail || !lay.rect(p).contains(at.X, at.Y) {
			continue
		}
		if p == panePreview {
			m.scrollPreview(step)
			return
		}
		id := m.listOf(p)
		l := m.nav.list(id)
		last := max(0, len(m.listRows(id))-m.paneRows(p))
		l.offset, l.follow = max(0, min(last, l.offset+step)), false
		return
	}
}
