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
	viewConfig
	viewMorzer
	viewSetup
	// viewRun is the command in place, while there is one (spec 0086 row 18).
	viewRun
	viewCount
)

var viewNames = [viewCount]string{"Overview", "Services", "Releases", "Backups", "Activity", "Fleet", "Config", "Settings", "setup", "run"}

// scopeTabs are the scope's tabs, on keys 1 up (row 4).
func (m *consoleModel) scopeTabs() []viewKind { return tabsOf(m.selected) }

// tabsOf are the tabs of the scope product, "" every installation.
func tabsOf(product string) []viewKind {
	if product == "" {
		return []viewKind{viewOverview, viewServices, viewReleases, viewBackups, viewActivity}
	}
	return []viewKind{viewOverview, viewServices, viewReleases, viewBackups, viewActivity, viewFleet, viewConfig}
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
	view  viewKind
	focus paneKind
	item  string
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
	crumbs  []crumb
	// log is the log shown over the list and the detail, if one is.
	log *logView

	help bool
	// helpAt is how far the keys are scrolled.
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
	// chip is Activity's filter chip, and configChip Config's.
	chip, configChip int
	// edit is the value of Config's opened in its row, if one is.
	edit *editing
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
	copy, width                                             binding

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
	km.move = pair(km.up, km.down, arrows, "a row, in a list or of buttons", short)
	km.page = pair(km.pageDown, km.pageUp, "PgDn PgUp", "a page", "")
	km.half = pair(km.halfDown, km.halfUp, "ctrl+d ctrl+u", "half a page", "")
	km.ends = pair(km.top, km.bottom, "g G", "top and bottom", "")
	km.focus = pair(km.nextPane, km.prevPane, lr, "places, list, buttons", sides)
	km.scroll = pair(km.scrollDown, km.scrollUp, "J K", "scroll the detail", "J/K")
	km.tabs = pair(km.tabLeft, km.tabRight, "[ ]", "the list's filters", "[ ]")
	km.next = pair(km.nextMatch, km.prevMatch, "n N", "next, previous match", "")
	km.open = help(newBinding("enter"), "enter", "the buttons, or press", "")
	km.back = help(newBinding("esc"), "esc", "back", "")
	km.filter = help(newBinding("/"), "/", "find", "")
	km.sort = help(newBinding("s"), "s", "change the order", "")
	km.views = help(newBinding("1", "2", "3", "4", "5", "6", "7"), fmt.Sprintf("1 to %d", len(m.scopeTabs())), "a place", "")
	km.help = help(newBinding("?"), "?", "these keys", "")
	km.quit = help(newBinding("q", "ctrl+c"), "q", "quit", "")
	km.refresh = help(newBinding("r"), "r", "read it all again", "")
	km.width = help(newBinding("w"), "w", "the detail's width", "")
	km.logs = help(newBinding("l"), "l", "the log", "")
	km.doctor = help(newBinding("d"), "d", "run doctor", "")
	km.palette = help(newBinding("ctrl+p"), "ctrl+p", "commands", "ctrl+p")
	km.jump = help(newBinding(":"), ":", "go somewhere by name", "")
	km.copy = help(newBinding("y"), "y", "copy", "")
	km.restart = help(newBinding("R"), "R", "restart the service", "")
	km.restart.SetEnabled(m.act.Offer != nil)
	return km
}

func matches(k string, b binding) bool { return b.Enabled() && slices.Contains(b.Keys(), k) }

func (m *consoleModel) key(k string) tea.Cmd {
	scene := m.scene()
	if !m.fits() && k != "ctrl+c" && k != "q" {
		// Only that it needs more room is drawn: nothing starts unseen.
		return nil
	}
	switch {
	case scene == sceneQuit:
		return m.quitKey(k)
	case m.nav.input != inputNone && (scene == sceneLog || scene == sceneNone && m.held() == nil):
		return m.inputKey(k)
	case scene == sceneLog:
		return m.logKey(k)
	case scene == sceneKeys:
		return m.helpKey(k)
	case scene == sceneValue:
		return m.valueKey(k)
	case m.held() != nil:
		return m.actKey(k)
	}
	km := m.keys()
	if (matches(k, km.jump) || matches(k, km.filter)) && !m.placesFit() && m.focused() == paneRail {
		// What is typed is drawn in the row the places are over: they close.
		m.nav.focus = paneTable
	}
	switch {
	case matches(k, km.quit):
		return m.quit()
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
	case k == "shift+tab" && m.typing():
		return m.questionBefore()
	case matches(k, km.prevPane):
		m.moveColumn(-1)
	case matches(k, km.up), matches(k, km.down):
		step := 1
		if matches(k, km.up) {
			step = -1
		}
		if m.focused() == panePreview && m.buttonRow(step) {
			return nil
		}
		return m.move(step)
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
		m.moveChip(map[bool]int{true: 1, false: -1}[matches(k, km.tabRight)])
	case matches(k, km.filter) && m.nav.view != viewRun:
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
		if id := m.listID(); m.sortable() {
			m.nav.sorts[id] = (m.sortOf(id) + 1) % sortCount // as read, then attention
		}
	case matches(k, km.refresh):
		return m.refresh()
	case matches(k, km.doctor):
		return m.openDoctor()
	case matches(k, km.width):
		return m.nextWidth()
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

// inputKey types into the filter, a search or the : bar.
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
		return nil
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
	default:
		n.typed, _ = typeInto(n.typed, k)
	}
	n.jumpMiss = ""
	if n.input == inputFilter {
		n.filter[m.focusedList()] = n.typed
		l := n.list(m.focusedList())
		l.cursor, l.offset, l.follow = 0, 0, true
		l.key = ""
	}
	return nil
}

// setView shows v, its list focused.
func (m *consoleModel) setView(v viewKind) {
	if m.nav.view == viewRun && v != viewRun {
		m.leaveRun()
	}
	m.nav.view, m.nav.focus, m.nav.preview, m.nav.button, m.nav.log, m.nav.edit = v, paneTable, 0, 0, nil, nil
	// What was typed there, and what the last thing pressed did, are not its.
	m.nav.input, m.nav.typed, m.outcome, m.aside = inputNone, "", "", aside{}
}

// scopeless says a view is of no installation: morzer's own, the setup's, or the
// run's.
func scopeless(v viewKind) bool { return v == viewMorzer || v == viewSetup || v == viewRun }

// sortable says s orders the list shown: one in groups keeps its own order.
func (m *consoleModel) sortable() bool {
	return m.listID() != overviewList && m.nav.view != viewConfig && !scopeless(m.nav.view)
}

// focused is the column the arrows are in: a question's buttons, or the list that
// stands in for the place's.
func (m *consoleModel) focused() paneKind {
	switch s := m.scene(); {
	case s.asks():
		return panePreview
	case s != sceneNone:
		return paneTable
	}
	return m.nav.focus
}

// moveColumn goes a column over: from the places to the list, from the list to
// the detail's buttons, along them, and back (spec 0086 row 5).
func (m *consoleModel) moveColumn(step int) {
	n := &m.nav
	switch {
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

// enterDetail puts the light on the first of the row's buttons, or on a question of
// the setup's answer, its detail in the list's place where the places are not drawn.
func (m *consoleModel) enterDetail() {
	if len(m.buttons()) == 0 {
		return
	}
	at := 0
	if m.nav.view == viewSetup {
		at = m.answerAt()
	}
	m.toButton(at)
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
	if m.nav.view == viewSetup {
		// What is typed changes its row, which a filter could then leave out.
		delete(m.nav.filter, id)
	}
	m.nav.focus, m.nav.button = panePreview, at
}

// underLight is the row whose buttons the arrows are on, and the one lit, or that is
// once what is drawn over them closes.
func (m *consoleModel) underLight() (key string, lit button) {
	r, _ := m.currentRow(m.listID())
	if bs := m.placeButtons(); len(bs) > 0 {
		lit = bs[min(m.nav.button, len(bs)-1)]
	}
	return r.key, lit
}

// holdLight keeps the light on button lit of the row key, wherever a read moved
// it among the row's. Where the row or the button is gone, or its command is of
// another release or backup now, the light goes back to the list.
func (m *consoleModel) holdLight(key string, lit button) {
	if m.nav.focus != panePreview || lit.label == "" {
		// Nothing was lit: a question of the setup that waits for a read.
		return
	}
	if r, _ := m.currentRow(m.listID()); r.key == key {
		at := slices.IndexFunc(m.placeButtons(), func(b button) bool {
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
	case p == paneTable && lay.list.w > 0 && !m.empty():
		cols, _, _ := m.viewColumns()
		height := lay.list.h - len(m.listTop(lay.list))
		if titled(cols) {
			height--
		}
		return rowsShown(len(m.drawnRows(m.listID())), height)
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
// lines between groups, the place, or the detail's scroll. Up and down in the
// detail go to its next row of buttons first, where it has one.
func (m *consoleModel) move(step int) tea.Cmd {
	switch m.focused() {
	case panePreview:
		m.scrollPreview(step)
		return nil
	case paneRail:
		return m.placeMove(step)
	}
	if m.nav.view == viewRun {
		m.scrollRun(step)
		return nil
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
	// Over the names of groups, and back from the end where one stands there.
	for _, way := range []int{way, -way} {
		for i >= 0 && i < len(rows) && rows[i].blank {
			i += way
		}
		i = max(0, min(len(rows)-1, i))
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
		offset = rowOnScreen(l.offset, rows, i, m.paneRows(paneTable))
	}
	l.offset = offset
	if !moved {
		return nil
	}
	m.nav.preview, m.nav.button = 0, 0
	if id == overviewList {
		return m.readVisible(false)
	}
	return nil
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

// rowOnScreen is keepOnScreen for a list's row, with the name of its group over it
// where the row is the group's first, and all of its block where it is open.
func rowOnScreen(offset int, rows []row, i, visible int) int {
	first, last := i, i
	for first > 0 && rows[first-1].blank {
		first--
	}
	for last+1 < len(rows) && rows[last+1].line > 1 {
		last++
	}
	return keepOnScreen(keepOnScreen(keepOnScreen(offset, first, visible), last, visible), i, visible)
}

func (m *consoleModel) scrollPreview(step int) {
	last := m.drawDetail(m.layout().detail).last
	// From where it is drawn: a search hit near the end is past the last
	// offset, which the drawing clamps to.
	at := m.textAt()
	*at = max(0, min(last, min(last, *at)+step))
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
	if m.litButton() == 0 {
		return m.buttons()[0].press()
	}
	if v, ok := m.chosenValue(); ok && m.canChange(v) {
		return m.openValue(v)
	}
	if m.onEditor() {
		m.openEditor()
		return nil
	}
	m.enterDetail()
	return nil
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
	n.crumbs = append(n.crumbs, crumb{view: n.view, focus: m.focused(), item: item, chip: n.chip})
}

// back is Esc (spec 0086 row 6): what was opened from a row, then the buttons,
// then the list, then the installation. An ended run it closes. Where the places
// are not drawn, the last closes them.
func (m *consoleModel) back() tea.Cmd {
	n := &m.nav
	for m.run == nil && len(n.crumbs) > 0 && n.crumbs[len(n.crumbs)-1].view == viewRun {
		// Its run is gone, and its place with it.
		n.crumbs = n.crumbs[:len(n.crumbs)-1]
	}
	switch {
	case len(n.crumbs) > 0:
		c := n.crumbs[len(n.crumbs)-1]
		n.crumbs = n.crumbs[:len(n.crumbs)-1]
		n.view, n.focus = c.view, c.focus
		n.preview, n.button = 0, 0
		if c.opsFilter != nil {
			n.filter[int(viewActivity)] = *c.opsFilter
		}
		n.chip = c.chip
	case n.view == viewRun && m.run != nil && m.run.ended && n.focus != paneRail:
		return m.closeRun()
	case n.focus == panePreview:
		n.focus = paneTable
	case n.focus == paneTable:
		n.focus = paneRail
	case m.selected != "":
		return m.goScope("")
	case !m.placesFit():
		n.focus = paneTable
	}
	return nil
}

// openLogs is l where no button has it: the log of the service under the cursor,
// or of every service of the installation. A one-off run has none: its output is
// not in its service's.
func (m *consoleModel) openLogs() tea.Cmd {
	if m.nav.view == viewServices {
		if row, ok := m.currentRow(int(viewServices)); ok {
			if svc, ok := m.cursorService(); ok && svc.OneOff {
				return nil
			}
			return m.readServiceLog(row.product, m.cursorServiceName())
		}
	}
	return m.readServiceLog(m.selected, "")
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

func (m *consoleModel) request(kind panelKind) tea.Cmd { return m.requestOf(m.selected, kind) }

// requestOf is request of product, the scope or not.
func (m *consoleModel) requestOf(product string, kind panelKind) tea.Cmd {
	if product == "" || !m.fits() {
		return nil
	}
	ctx := m.selCtx
	if product != m.selected {
		ctx = m.ctx
	}
	cmd := m.readPanelOf(product, kind, ctx)
	switch o := m.observation(panelKey{product, kind}); {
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
	case m.nav.view == viewConfig, m.overviewRow() == rowConfig && (wide || focus != paneRail):
		return panelDrift, true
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
		if m.overviewRow() == rowSync {
			// Its detail is on the screen: r reads it first, and then the
			// command it copies for its authority.
			kinds = []panelKind{panelSync}
			if target, authority := m.syncMissing(); target || authority {
				kinds = append(kinds, panelConfig)
			}
			return append(kinds, panelHistory)
		}
		if m.overviewRow() == rowChannel {
			// Whether it checks by itself, which status says of a channel alone.
			return []panelKind{panelConfig, panelHistory, panelSync}
		}
		return []panelKind{panelHistory, panelSync}
	case viewServices:
		kinds = []panelKind{panelStatus}
	case viewBackups:
		kinds = []panelKind{panelBackups}
	case viewFleet:
		kinds = []panelKind{panelFleet}
	case viewConfig:
		kinds = []panelKind{panelConfig, panelDrift}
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
	at, i := *m.textAt(), 0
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
	*m.textAt() = hits[i]
	if m.nav.log != nil {
		m.nav.log.end = false
	}
}

// searchHits are the preview's lines holding the search, case aside.
func (m *consoleModel) searchHits() []int {
	q := strings.ToLower(m.nav.search)
	if q == "" {
		return nil
	}
	var hits []int
	lines := []string(nil)
	if m.nav.log != nil {
		lines = m.logLines(max(1, m.layout().list.w-4))
	} else {
		lines = m.detailText(m.textWidth())
	}
	for i, l := range lines {
		if strings.Contains(strings.ToLower(stripped(l)), q) {
			hits = append(hits, i)
		}
	}
	return hits
}

// searchWhere is which of the search's matches the detail is on.
func (m *consoleModel) searchWhere() string {
	hits := m.searchHits()
	switch i := slices.Index(hits, *m.textAt()); {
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
// (decision 13). In the commands it does the row under it, and outside them it
// closes them (spec 0085 row 21); of a question it presses a button alone.
func (m *consoleModel) click(at tea.Mouse) tea.Cmd {
	if at.Button != tea.MouseLeft || !m.fits() {
		// Below its least size the console draws only that it needs more.
		return nil
	}
	lay := m.layout()
	switch m.scene() {
	case sceneCommands:
		if !lay.list.contains(at.X, at.Y) {
			m.closeAct()
			return nil
		}
		if _, rowAt := m.paletteDrawn(lay.list); at.Y-lay.list.y < len(rowAt) && rowAt[at.Y-lay.list.y] >= 0 {
			m.acting.cursor, m.acting.gone = rowAt[at.Y-lay.list.y], false
			return m.paletteKey("enter")
		}
		return nil
	case sceneReview, sceneField, sceneQuit:
		return m.detailClick(lay.detail, at.X, at.Y)
	case sceneKeys:
		return nil
	case sceneValue:
		cmd, _ := m.blockClick(lay.list, at.X, at.Y)
		return cmd
	case sceneLog:
		if m.held() != nil || !lay.places.contains(at.X, at.Y) {
			return nil
		}
		m.closeLog()
	}
	if m.held() != nil {
		return nil // a command with no review, starting
	}
	switch {
	case lay.places.contains(at.X, at.Y):
		return m.placeClick(at.Y)
	case !m.placesFit() && m.focused() == paneRail:
		// Beside the places, on the screen they are over: they close.
		m.nav.focus = paneTable
		return nil
	case lay.bar.contains(at.X, at.Y) && m.run != nil && m.nav.view != viewRun && at.X >= m.width-2-ui.Width(m.runChip()):
		return m.openRun()
	case lay.detail.contains(at.X, at.Y):
		return m.detailClick(lay.detail, at.X, at.Y)
	case lay.list.contains(at.X, at.Y) && !m.empty():
		return m.listClick(lay.list, at.X, at.Y)
	}
	return nil
}

// detailClick presses the button of the detail drawn at x, y, the light on it.
func (m *consoleModel) detailClick(r rect, x, y int) tea.Cmd {
	d := m.drawDetail(r)
	for i, s := range d.spans {
		if y != s[0] || x < s[1] || x >= s[2] {
			continue
		}
		if m.scene() == sceneNone {
			m.toButton(d.first + i)
		} else {
			*m.lightAt() = d.first + i
		}
		return d.buttons[i].press()
	}
	if m.nav.view == viewSetup && m.scene() == sceneNone {
		// On what it asks: the question is answered in its row.
		m.enterDetail()
	}
	return nil
}

// listFrom is the screen's row the list's first is drawn on.
func (m *consoleModel) listFrom(r rect) int {
	first := r.y + len(m.listTop(r))
	if cols, _, _ := m.viewColumns(); titled(cols) {
		first++
	}
	return first
}

// listClick chooses the row, or the chip, drawn at x, y.
func (m *consoleModel) listClick(r rect, x, y int) tea.Cmd {
	if m.nav.view == viewRun {
		m.nav.focus = paneTable
		return nil
	}
	top := m.listTop(r)
	if chips := m.chipLine(); chips != "" {
		for i, l := range top {
			if from, _, ok := strings.Cut(l, chips); ok && y == r.y+i {
				return m.chipClick(r.x+ui.Width(from), x)
			}
		}
	}
	if m.answering() {
		if cmd, on := m.blockClick(r, x, y); on {
			return cmd
		}
	}
	m.nav.focus = paneTable
	first := m.listFrom(r)
	id := m.listID()
	rows := m.drawnRows(id)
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
	if r := rows[offset+i]; m.nav.view == viewSetup && !r.blank {
		// Its detail has nothing to press: the question is answered there.
		m.toQuestion(r.key)
		return nil
	}
	return m.putCursor(id, rows, offset+i, offset)
}

// wheel scrolls the column under the pointer, the arrows left where they are; in
// the commands it moves along the rows, which scroll around it (spec 0085 row 21).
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
	lay := m.layout()
	switch m.scene() {
	case sceneCommands:
		if lay.detail.contains(at.X, at.Y) {
			m.scrollPreview(step)
			return
		}
		m.acting.cursor, m.acting.text, m.acting.gone = max(0, min(len(m.paletteShown())-1, m.acting.cursor+step/3)), 0, false
		return
	case sceneKeys:
		m.nav.helpAt += step
		return
	case sceneLog:
		m.scrollLog(step)
		return
	case sceneReview:
		if lay.list.contains(at.X, at.Y) {
			m.scrollReview(step)
		} else if lay.detail.contains(at.X, at.Y) {
			m.scrollPreview(step)
		}
		return
	case sceneField, sceneQuit:
		// Nothing under the question moves.
		return
	case sceneValue:
		if lay.detail.contains(at.X, at.Y) {
			m.scrollPreview(step)
		}
		return
	}
	if m.held() != nil {
		return
	}
	switch {
	case lay.places.contains(at.X, at.Y):
	case lay.detail.contains(at.X, at.Y):
		m.scrollPreview(step)
	case lay.list.contains(at.X, at.Y) && m.nav.view == viewRun:
		m.scrollRun(step)
	case lay.list.contains(at.X, at.Y):
		id := m.listID()
		rows := m.drawnRows(id)
		l := m.nav.list(id)
		last := max(0, len(rows)-m.paneRows(paneTable))
		l.offset, l.follow = max(0, min(last, m.drawnOffset(id, rows, m.paneRows(paneTable))+step)), false
	}
}
