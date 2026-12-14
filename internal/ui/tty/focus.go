package tty

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
)

// The views are tabs (RFC 0083 decision 7): what spans the machine's
// installations reads its state, and what polls the runtime follows the
// selected installation.
type viewKind int

const (
	viewInstallations viewKind = iota
	viewServices
	viewReleases
	viewBackups
	viewOperations
	viewFleet
	viewCount
)

var viewNames = [viewCount]string{"Installations", "Services", "Releases", "Backups", "Operations", "Fleet"}

// paneKind is one pane of the focus ring (decision 6).
type paneKind int

const (
	paneTable paneKind = iota
	paneOps
	panePreview
)

// previewTab is one tab of the installation's preview.
type previewTab int

const (
	tabOverview previewTab = iota
	tabServices
	tabReleases
	tabBackups
	tabHistory
	tabConfig
	tabDoctor
	tabSync
	tabCount
)

var tabNames = [tabCount]string{"Overview", "Services", "Releases", "Backups", "History", "Config", "Doctor", "Sync"}

// tabRead is what each tab draws from.
var tabRead = [tabCount]panelKind{panelStatus, panelStatus, panelReleases, panelBackups, panelHistory, panelConfig, panelDoctor, panelSync}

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
	// aside, given back on Esc.
	opsFilter *string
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
	refresh, logs, doctor, act, palette, jump, restart      binding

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
	km.tabs = pair(km.tabLeft, km.tabRight, lr, "the preview's tabs", "[ ]")
	km.next = pair(km.nextMatch, km.prevMatch, "n N", "next and previous match", "")
	km.open = help(newBinding("enter"), "enter", "open", "")
	km.back = help(newBinding("esc"), "esc", "back along the breadcrumb", "")
	km.filter = help(newBinding("/"), "/", "filter this list, or search the preview", "")
	km.sort = help(newBinding("s"), "s", "sort by attention, name or age", "")
	km.views = help(newBinding("1", "2", "3", "4", "5", "6"), "1 to 6", "the six views", "")
	km.help = help(newBinding("?"), "?", "this list", "")
	km.quit = help(newBinding("q", "ctrl+c"), "q", "quit", "")
	km.refresh = help(newBinding("r"), "r", "read everything again now", "")
	km.logs = help(newBinding("l"), "l", "logs", "")
	km.doctor = help(newBinding("d"), "d", "run doctor", "")
	km.act = help(newBinding("a"), "a", "the commands for the selection, as ctrl+p", "")
	km.palette = help(newBinding("ctrl+p"), "ctrl+p", "every command, view and read, each with what it runs", "ctrl+p")
	km.jump = help(newBinding(":"), ":", "jump to a view by name: :inst :svc :rel :bak :ops :fleet :doc :cfg", "")
	what := "restart the service under the cursor in Services"
	if svc := m.cursorServiceName(); svc != "" {
		what = "restart " + svc
		if d, ok := m.lastRestart(svc); ok {
			what += " " + m.g().dot + " " + about(d) + " down"
		}
	}
	km.restart = help(newBinding("R"), "R", what, "")
	if m.act.Offer == nil {
		km.act.SetEnabled(false)
		km.restart.SetEnabled(false)
	}
	return km
}

func matches(k string, b binding) bool { return b.Enabled() && slices.Contains(b.Keys(), k) }

func (m *consoleModel) key(k string) tea.Cmd {
	if m.acting != nil {
		return m.actKey(k)
	}
	if m.settingUp != nil {
		return m.setupKey(k)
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
			return tea.Quit
		}
		return nil
	}
	switch {
	case matches(k, km.quit):
		return tea.Quit
	case matches(k, km.help):
		m.nav.help, m.nav.typed, m.nav.helpAt = true, "", 0
	case matches(k, km.act):
		if m.selected == "" || !m.selectionShown() {
			// Nothing shown to act on.
			return nil
		}
		cmd := m.openAct()
		m.acting.onActions = true
		return cmd
	case matches(k, km.palette):
		return m.openAct()
	case matches(k, km.jump):
		m.nav.input, m.nav.typed, m.nav.jumpMiss = inputJump, "", ""
	case matches(k, km.restart):
		return m.restartService()

	case matches(k, km.views):
		m.nav.crumbs, m.nav.opened, m.nav.logs, m.nav.service = nil, false, false, ""
		m.setView(viewKind(k[0] - '1'))
		return m.readVisible(false)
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
		m.back()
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
	case matches(k, km.logs):
		return m.openLogs()
	case matches(k, km.doctor):
		return m.openDoctor()
	}
	return nil
}

// inputKey types into the filter, the preview's search or the help's find.
func (m *consoleModel) inputKey(k string) tea.Cmd {
	n := &m.nav
	switch k {
	case "ctrl+c":
		return tea.Quit
	case "esc":
		if n.input == inputFilter {
			id := m.focusedList()
			delete(n.filter, id)
			if id == int(viewInstallations) {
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

// followCursor selects the installation a filter left under the cursor, so
// the preview and a are the row the list shows, and in the Services list
// moves a service's log open to the service left there.
func (m *consoleModel) followCursor() tea.Cmd {
	if m.focusedList() == int(viewServices) {
		return m.followLog()
	}
	if m.focusedList() != int(viewInstallations) {
		return nil
	}
	row, ok := m.currentRow(int(viewInstallations))
	if !ok || row.product == m.selected {
		return nil
	}
	return m.selectProduct(row.product)
}

// selectionShown says the selected installation is a row the list shows: a
// filter that hides it leaves nothing for a to act on.
func (m *consoleModel) selectionShown() bool {
	if m.nav.view != viewInstallations || m.nav.filter[int(viewInstallations)] == "" {
		return true
	}
	return slices.ContainsFunc(m.listRows(int(viewInstallations)), func(r row) bool { return r.product == m.selected })
}

func (m *consoleModel) setView(v viewKind) {
	m.nav.view, m.nav.focus, m.nav.preview = v, paneTable, 0
}

// panes is the focus ring of what is on screen.
func (m *consoleModel) panes() []paneKind {
	switch {
	case !m.wide() && m.nav.opened:
		return []paneKind{panePreview}
	case !m.wide() && m.nav.view == viewInstallations:
		return []paneKind{paneTable, paneOps}
	case !m.wide():
		return []paneKind{paneTable}
	case m.nav.view == viewInstallations:
		return []paneKind{paneTable, paneOps, panePreview}
	default:
		return []paneKind{paneTable, panePreview}
	}
}

func (m *consoleModel) cycleFocus(step int) {
	ring := m.panes()
	i := slices.Index(ring, m.nav.focus)
	m.nav.focus = ring[((i+step)%len(ring)+len(ring))%len(ring)]
}

// focused is the pane with focus, of those on screen.
func (m *consoleModel) focused() paneKind {
	ring := m.panes()
	if slices.Contains(ring, m.nav.focus) {
		return m.nav.focus
	}
	return ring[0]
}

// focusedList is the list the keys move: the view's, or the operations pane's.
func (m *consoleModel) focusedList() int {
	if m.focused() == paneOps {
		return opsList
	}
	return int(m.nav.view)
}

// move moves what has focus by step lines: the cursor of a list, or the
// preview's scroll.
func (m *consoleModel) move(step int) tea.Cmd {
	if m.focused() == panePreview {
		m.scrollPreview(step)
		return nil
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
	if id == int(viewInstallations) {
		return m.selectProduct(rows[i].product)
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
	last := max(0, len(m.previewLines(m.previewWidth()))-m.paneRows(panePreview))
	// From where it is drawn: a search hit near the end is past the last
	// offset, which the drawing clamps to.
	m.nav.preview = max(0, min(last, min(last, m.nav.preview)+step))
}

// enter drills one level (decision 6): an installation opens its services, a
// service its log, a journal entry the Operations view on it. On a narrow
// terminal the first Enter shows the preview, at full width.
func (m *consoleModel) enter() tea.Cmd {
	n := &m.nav
	focus := m.focused()
	if !m.wide() && !n.opened {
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
	case n.view == viewInstallations && focus == paneOps:
		row, ok := m.currentRow(opsList)
		if !ok {
			return nil
		}
		m.push(row.label)
		m.drillToOperation(row.key)
		n.opened = false
		return m.readVisible(false)
	case n.view == viewInstallations:
		row, ok := m.currentRow(int(viewInstallations))
		if !ok {
			return nil
		}
		m.push(row.label)
		m.setView(viewServices)
		n.opened = false
		return tea.Batch(m.selectProduct(row.product), m.readVisible(false))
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
	if svc, ok := m.cursorService(); ok && svc.OneOff {
		return nil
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
// there that would hide it is set aside until Esc, so the operation shown is
// the one chosen.
func (m *consoleModel) drillToOperation(key string) {
	n := &m.nav
	if f, ok := n.filter[int(viewOperations)]; ok && len(n.crumbs) > 0 {
		n.crumbs[len(n.crumbs)-1].opsFilter = &f
		delete(n.filter, int(viewOperations))
	}
	m.setView(viewOperations)
	l := n.list(int(viewOperations))
	l.key, l.follow = key, true
}

// push remembers where the operator is before drilling into item.
func (m *consoleModel) push(item string) {
	n := &m.nav
	n.crumbs = append(n.crumbs, crumb{view: n.view, focus: m.focused(), opened: n.opened, service: n.service, logs: n.logs, item: item})
}

// back pops one level: the breadcrumb, then the preview opened at full width,
// then the focus, back to the list.
func (m *consoleModel) back() {
	n := &m.nav
	switch {
	case len(n.crumbs) > 0:
		c := n.crumbs[len(n.crumbs)-1]
		n.crumbs = n.crumbs[:len(n.crumbs)-1]
		n.view, n.focus, n.opened, n.service, n.logs = c.view, c.focus, c.opened, c.service, c.logs
		n.preview = 0
		if c.opsFilter != nil {
			n.filter[int(viewOperations)] = *c.opsFilter
		}
	case n.opened:
		n.opened = false
	case n.focus != paneTable:
		n.focus = paneTable
	}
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

// openDoctor shows the Doctor tab and runs doctor.
func (m *consoleModel) openDoctor() tea.Cmd {
	if m.selected == "" {
		return nil
	}
	if m.nav.view != viewInstallations {
		m.push("doctor")
		m.setView(viewInstallations)
	}
	m.nav.tab, m.nav.preview = tabDoctor, 0
	if !m.wide() {
		m.nav.opened = true
	}
	return m.request(panelDoctor)
}

func (m *consoleModel) switchTab(step int) tea.Cmd {
	if m.nav.view != viewInstallations || m.selected == "" {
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
	case m.nav.view == viewInstallations && m.nav.tab == tabDoctor && m.previewShown():
		return panelDoctor, true
	case m.nav.view == viewServices && m.nav.logs && m.previewShown():
		return panelLogs, true
	case m.nav.view == viewFleet:
		return panelFleet, true
	}
	return 0, false
}

// shownReads are the selected installation's reads what is on screen draws.
func (m *consoleModel) shownReads() []panelKind {
	switch m.nav.view {
	case viewInstallations:
		return []panelKind{tabRead[m.nav.tab]}
	case viewServices:
		if m.nav.logs {
			return []panelKind{panelStatus, panelLogs}
		}
		return []panelKind{panelStatus}
	case viewBackups:
		return []panelKind{panelBackups}
	case viewFleet:
		return []panelKind{panelFleet}
	}
	return nil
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

// click focuses the pane under the pointer and selects the row under it, or
// opens the view or the preview's tab clicked in the header (decision 13).
func (m *consoleModel) click(at tea.Mouse) tea.Cmd {
	if m.acting != nil || m.nav.help || at.Button != tea.MouseLeft {
		return nil
	}
	lay := m.layout()
	if at.Y == 0 {
		for v, span := range m.tabSpans() {
			if at.X >= span[0] && at.X < span[1] {
				m.nav.crumbs, m.nav.opened, m.nav.logs, m.nav.service = nil, false, false, ""
				m.setView(viewKind(v))
				return m.readVisible(false)
			}
		}
		return nil
	}
	for _, p := range m.panes() {
		r := lay.rect(p)
		if !r.contains(at.X, at.Y) {
			continue
		}
		m.nav.focus = p
		if p == panePreview {
			if at.Y == r.y+1 && m.nav.view == viewInstallations {
				for t, span := range m.previewTabSpans(r) {
					if at.X >= span[0] && at.X < span[1] {
						m.nav.tab, m.nav.preview = previewTab(t), 0
						return m.readVisible(false)
					}
				}
			}
			return nil
		}
		id := int(m.nav.view)
		if p == paneOps {
			id = opsList
		}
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
		if id == int(viewInstallations) {
			return m.selectProduct(rows[i].product)
		}
		return m.followLog()
	}
	return nil
}

// wheel scrolls the pane under the pointer, without moving focus.
func (m *consoleModel) wheel(at tea.Mouse) {
	if m.acting != nil || m.nav.help {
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
	lay := m.layout()
	for _, p := range m.panes() {
		if !lay.rect(p).contains(at.X, at.Y) {
			continue
		}
		if p == panePreview {
			m.scrollPreview(step)
			return
		}
		id := int(m.nav.view)
		if p == paneOps {
			id = opsList
		}
		l := m.nav.list(id)
		last := max(0, len(m.listRows(id))-m.paneRows(p))
		l.offset, l.follow = max(0, min(last, l.offset+step)), false
		return
	}
}
