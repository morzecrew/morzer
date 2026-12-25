package tty

import (
	"fmt"
	"image/color"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/morzecrew/morzer/internal/ui"
)

// The console's columns (spec 0086 §5.1): the places on the left, a list, and
// the detail of the row the list is on, with its buttons. No borders: each has
// its own ground, or a line between them where none can be drawn.

const (
	// placesW is the places' width.
	placesW = 28
	// threeWide is the width from which the detail is beside the list, and
	// placesWide the one from which the places are drawn beside both.
	threeWide  = 150
	placesWide = 110
	detailMinW = 56
	// stripH is the detail under the list where the places are not drawn,
	// from shortH rows; below that the list is alone.
	stripH = 7
	shortH = 20
	// roomyH is the height from which a column opens with a blank row.
	roomyH = 24
)

// layout is where each column is, for drawing and for the mouse: one function,
// so a click lands on what was drawn there. A rect of no width is not drawn.
type layout struct {
	// bar is the first row where the places are not drawn: the brand, the
	// installation and the place. strip is what runs on the machine, and
	// keys the last row.
	bar, places, list, detail, strip, keys rect
}

// placesFit says the places have room beside the list.
func (m *consoleModel) placesFit() bool { return m.width >= placesWide }

func (m *consoleModel) layout() layout {
	var l layout
	x, y, bottom := 0, 0, 1
	if m.placesFit() {
		l.places, x = rect{0, 0, placesW, m.height}, placesW
	} else {
		l.bar, y = rect{0, 0, m.width, 1}, 1
	}
	w := m.width - x
	l.keys = rect{x, m.height - 1, w, 1}
	if m.stripLine() != "" {
		l.strip, bottom = rect{x, m.height - 2, w, 1}, 2
	}
	area := rect{x, y, w, max(0, m.height-y-bottom)}
	scene := m.scene()
	switch focus := m.focused(); {
	case scene == sceneLog, scene == sceneNone && m.empty():
		l.list = area
	case scene == sceneKeys:
		// The symbols and the mouse in the detail, where it holds them whole.
		l.list = area
		if dw := max(detailMinW, w*45/100); m.width >= threeWide && len(m.symbolLines(dw-4))+4 <= area.h {
			l.list.w, l.detail = w-dw, rect{x + w - dw, y, dw, area.h}
		} else if h := len(m.symbolLines(w-4)) + 3; m.width < threeWide && m.placesFit() && h <= area.h*45/100 {
			l.list.h, l.detail = area.h-h, rect{x, y + area.h - h, w, h}
		}
	case m.width >= threeWide:
		dw := max(detailMinW, w*45/100)
		l.list = rect{x, y, w - dw, area.h}
		l.detail = rect{x + w - dw, y, dw, area.h}
	case !m.placesFit() && focus == panePreview && !m.inRow() && (scene != sceneReview || !m.acting.plan):
		// The whole detail, in the list's place.
		l.detail = area
	case !m.placesFit() && (m.height < shortH || m.answering()) && scene != sceneCommands:
		// A question of the setup's is asked in the list whole, with what it asks
		// and what it makes under it.
		l.list = area
	default:
		h := stripH
		if m.placesFit() {
			h = area.h * 45 / 100
			if scene == sceneField || scene == sceneQuit {
				// A question is drawn whole, its title, a row of buttons and
				// the blanks around them with it: the list over it is bars.
				h = min(area.h-1, max(h, len(m.detailText(max(1, w-4)))+6))
			}
		}
		l.list = rect{x, y, w, area.h - h}
		l.detail = rect{x, y + area.h - h, w, h}
	}
	if !m.placesFit() && m.focused() == paneRail {
		// Over the left of the screen, the rest as bars.
		l.places = rect{0, 0, placesW, m.height}
	}
	return l
}

// roomy says a column has the height for blank rows around its title.
func (m *consoleModel) roomy() bool { return m.height >= roomyH }

// columns is the screen, a line a row, with nothing over it.
func (m *consoleModel) columns() []string {
	lay, p := m.layout(), m.palette
	var out []string
	if lay.bar.w > 0 {
		out = append(out, m.on(p.Places(), m.barLine(lay.bar.w), lay.bar.w))
	}
	beside := lay.list.w > 0 && lay.detail.w > 0 && lay.list.y == lay.detail.y
	barPlaces, barList, barDetail := m.barred()
	list, detail := m.listColumn(lay.list), []string(nil)
	if barList {
		list = m.barLines(list)
	}
	if lay.detail.w > 0 {
		detail = m.drawDetail(lay.detail).lines
		if barDetail {
			detail = m.barLines(detail)
		}
		for i, l := range detail {
			detail[i] = m.edged(l, lay.detail.w, beside, !beside && i == 0 && lay.list.w > 0)
		}
	}
	if beside {
		for i := range list {
			out = append(out, list[i]+detail[i])
		}
	} else {
		out = append(append(out, list...), detail...)
	}
	if lay.strip.w > 0 {
		out = append(out, m.on(p.Places(), "  "+m.stripLine(), lay.strip.w))
	}
	keys := m.on(p.Places(), m.hints(), lay.keys.w)
	out = append(out, keys)
	if lay.places.w == 0 {
		return out
	}
	places, _ := m.placeLines(lay.places.h)
	if barPlaces {
		places = m.barLines(places)
	}
	for i, l := range places {
		if p.Places() == nil {
			l = ansi.Truncate(m.fit([]string{l}, lay.places.w, 1)[0], lay.places.w-1, "") + p.Border(m.g().v)
		}
		l = m.on(p.Places(), l, lay.places.w)
		switch {
		case m.placesFit():
			out[i] = l + out[i]
		case i == len(places)-1:
			// What the keys do here stays readable.
			out[i] = m.on(p.Places(), m.hints(), lay.places.w) + p.Shade(ansi.Cut(stripped(out[i]), lay.places.w, m.width))
		default:
			out[i] = l + p.Shade(ansi.Cut(stripped(out[i]), lay.places.w, m.width))
		}
	}
	return out
}

// on is line cut to width on ground bg, or on none.
func (m *consoleModel) on(bg color.Color, line string, width int) string {
	return paint(m.fit([]string{line}, width, 1)[0], bg)
}

// edged is a row of the detail on its ground; where no ground can be drawn, a
// line stands between it and the list: at its left beside it, on its first row
// under it.
func (m *consoleModel) edged(line string, width int, beside, rule bool) string {
	p, g := m.palette, m.g()
	if p.Detail() == nil {
		switch {
		case rule:
			return p.Border(strings.Repeat(g.h, width))
		case beside && strings.HasPrefix(line, " "):
			line = p.Border(g.v) + line[1:]
		}
	}
	return m.on(p.Detail(), line, width)
}

// sides is left and right on one line width wide, two cells kept free at its
// right end; right goes where both do not fit.
func (m *consoleModel) sides(left, right string, width int) string {
	gap := width - ui.Width(left) - ui.Width(right) - 2
	if right == "" || gap < 2 {
		return left
	}
	return left + strings.Repeat(" ", gap) + right
}

// titled is a title with what stands at its right, width wide. What a quiet command says
// there gives up its end where both do not fit; anything else goes.
func (m *consoleModel) titled(left, right string, width int) string {
	room := width - ui.Width(left) - 4
	if m.quietRight() == right && room >= fieldMin && ui.Width(right) > room {
		right = ui.Truncate(right, room, m.g().more)
	}
	return m.sides(left, right, width)
}

// barLine is the first row where the places are not drawn.
func (m *consoleModel) barLine(width int) string {
	p, g := m.palette, m.g()
	left := "  " + p.Brand() + "  "
	scene := m.scene()
	if m.nav.input == inputNone && m.selected != "" && (scene != sceneNone || !scopeless(m.nav.view)) {
		left += " " + p.Secondary(clean(m.selected)) + " " + p.Secondary(g.crumb)
	}
	right := m.titleRight()
	switch {
	case m.run != nil && m.nav.view != viewRun && scene == sceneNone && m.quietRight() == "":
		right = m.runChip()
	case right == "" && m.version != "":
		right = m.managerMark()
	}
	name := m.titleLeft()
	switch {
	case scene.asks() && m.layout().list.w == 0:
		name = p.Bold(map[sceneKind]string{sceneReview: "Review", sceneField: "Restore", sceneQuit: "Quit"}[scene])
	}
	if strings.Contains(name, caret) && ui.Width(left+" "+name) >= width {
		// What is typed goes before the installation's name.
		left = "  " + p.Brand() + "  "
	}
	return m.titled(left+" "+name, right, width)
}

// typedTail is text typed into the first row as it is drawn there: its end, where it is
// longer than half the list or, beside the brand, a third of the bar, so the cursor
// after it is always on the screen.
func (m *consoleModel) typedTail(text string) string {
	text = clean(text)
	lay := m.layout()
	room := lay.list.w / 2
	if lay.bar.w > 0 {
		room = lay.bar.w / 3
	}
	if over := ui.Width(text) - room; over > 0 {
		more := m.g().more
		return more + ansi.TruncateLeft(text, over+ui.Width(more), "")
	}
	return text
}

// titleLeft is what the list is: the filter, the : bar or a search being typed,
// what a scene puts there, else its name, or the way back to where a row was
// opened from.
func (m *consoleModel) titleLeft() string {
	p, g, n := m.palette, m.g(), &m.nav
	typed := func(text, empty string) string {
		if text != "" {
			empty = ""
		}
		return p.Accent("/ ") + p.Text(m.typedTail(text)) + caret + p.Secondary(empty)
	}
	switch m.scene() {
	case sceneCommands:
		if a := m.acting; a.command != "" {
			return p.Bold(a.command) + "   " + typed(a.typed, paletteCommands[a.command].field)
		}
		return typed(m.acting.typed, "type a command, a place or a name")
	case sceneKeys:
		return p.Bold(keysTitle) + "   " + typed(n.typed, "type what you want to do")
	case sceneReview:
		if a := m.acting; a.stage == actReview && !m.drawn() {
			return p.Bold("The dry run")
		}
		return p.Bold("The plan")
	case sceneLog:
		if n.input == inputNone {
			left, _ := m.logTitle()
			return left
		}
	}
	if n.view == viewRun && n.input == inputNone {
		return p.Bold(actionTitle(clean(m.run.action.Label)))
	}
	switch n.input {
	case inputFilter, inputSearch:
		return typed(n.typed, "")
	case inputJump:
		out := p.Accent(": ") + p.Text(m.typedTail(n.typed)) + caret
		if n.jumpMiss != "" {
			return out + p.Warn("  "+clean(n.jumpMiss))
		}
		names := "  "
		for _, v := range m.jumpViews() {
			names += jumpAliases[v] + " "
		}
		return out + p.Secondary(names+"all doc")
	}
	name := viewNames[n.view]
	switch {
	case n.view == viewSetup:
		name = m.setupTitle()
	case n.view == viewOverview && m.selected == "":
		name = "All installations"
	}
	out := p.Bold(name)
	if len(n.crumbs) > 0 {
		parts := []string{viewNames[n.crumbs[0].view]}
		for _, c := range n.crumbs {
			parts = append(parts, clean(c.item))
		}
		out = p.Bold(strings.Join(parts, " "+g.crumb+" "))
	}
	if f := n.filter[m.focusedList()]; f != "" {
		out += "   " + p.Accent("/ ") + p.Text(clean(f))
	}
	if n.search != "" && m.focused() == panePreview {
		out += "   " + p.Secondary("/"+clean(n.search)+"  "+m.searchWhere())
	}
	return out
}

// titleRight is what the list says of itself: how many rows a filter kept, the
// order s chose, and a read that is late, failed or still out.
func (m *consoleModel) titleRight() string {
	p, dot := m.palette, " "+m.g().dot+" "
	switch m.scene() {
	case sceneLog:
		_, right := m.logTitle()
		return right
	case sceneReview:
		if _, _, ok := m.reviewCost(m.acting.product, m.acting.review); ok && m.planned() {
			return p.Secondary("times from the last run")
		}
		return ""
	case sceneCommands:
		if _, n := m.paletteFound(); n > 0 && m.acting.typed != "" {
			return p.Secondary(fmt.Sprintf("%d found", n))
		}
		return ""
	case sceneKeys:
		return ""
	}
	if m.nav.view == viewRun {
		when := m.run.started
		return p.Secondary("started " + when.Format("15:04"))
	}
	if quiet := m.quietRight(); quiet != "" && (m.scene() == sceneNone || m.scene() == sceneValue) {
		return quiet
	}
	var parts []string
	id := m.listID()
	if m.nav.filter[id] != "" {
		shown, total := m.listCounts()
		parts = append(parts, p.Secondary(countOf(shown, total)))
	}
	if k, chosen := m.nav.sorts[id]; chosen && k != sortAsRead {
		parts = append(parts, p.Secondary("by "+sortNames[k]))
	}
	says := m.tableKeys()
	if _, _, o := m.viewColumns(); o != nil && o.value != nil {
		// Not read yet, or not read at all, the list itself says.
		says = m.freshness(o, says)
	}
	if says != "" {
		parts = append(parts, says)
	}
	return strings.Join(parts, p.Secondary(dot))
}

// listTop is what the list's column draws above its table: its title, where no
// bar says it, and what its reads could not do.
func (m *consoleModel) listTop(r rect) []string {
	var out []string
	roomy := m.roomy()
	own := m.scene() == sceneNone || m.scene() == sceneValue || m.scene().asks() && m.scene() != sceneReview
	if m.placesFit() {
		if roomy {
			out = append(out, "")
		}
		left := "  " + m.titleLeft()
		if chips := m.chipLine(); own && chips != "" && m.nav.input == inputNone {
			left += "   " + chips
		}
		out = append(out, m.titled(left, m.titleRight(), r.w))
	}
	if roomy {
		out = append(out, "")
	}
	if !own {
		return out
	}
	if chips := m.chipLine(); !m.placesFit() && chips != "" {
		out = append(out, "  "+chips)
		if roomy {
			out = append(out, "")
		}
	}
	head := m.listHead(r.w-4, max(1, (r.h-len(out))/3))
	for _, l := range head {
		out = append(out, "  "+l)
	}
	if len(head) > 0 && roomy {
		out = append(out, "")
	}
	return out
}

// listColumn is the list, its title above it.
func (m *consoleModel) listColumn(r rect) []string {
	if r.w == 0 {
		return nil
	}
	switch m.scene() {
	case sceneCommands:
		lines, _ := m.paletteDrawn(r)
		return m.fit(lines, r.w, r.h)
	case sceneReview:
		return m.fit(m.reviewColumn(r), r.w, r.h)
	case sceneLog:
		return m.fit(m.logColumn(r), r.w, r.h)
	case sceneKeys:
		out := m.listTop(r)
		height := max(0, r.h-len(out))
		for _, l := range scrolled(m.keyLines(r.w-4, height), &m.nav.helpAt, height) {
			out = append(out, "  "+l)
		}
		return m.fit(out, r.w, r.h)
	}
	switch {
	case m.nav.view == viewRun:
		return m.fit(m.runColumn(r), r.w, r.h)
	case m.empty():
		return m.fit(m.emptyLines(), r.w, r.h)
	}
	out := m.listTop(r)
	return m.fit(append(out, m.listBody(r.w, r.h-len(out))...), r.w, r.h)
}

// listBody is the list's table, or why it has no row.
func (m *consoleModel) listBody(width, height int) []string {
	p := m.palette
	cols, empty, o := m.viewColumns()
	id := m.listID()
	rows := m.drawnRows(id)
	say := func(s string) []string { return []string{"  " + p.Secondary(s)} }
	switch {
	case len(rows) > 0:
		body := m.drawTable(cols, rows, id, width, height)
		switch {
		case m.nav.view == viewOverview && m.selected == "":
			body = append(body, m.lately(width, height-len(body))...)
		case m.nav.view == viewSetup:
			if m.layout().detail.w == 0 {
				// No detail says what it asks: here, where there is room for the
				// command and its checks too.
				_, _, about := m.setupDetail(width - 4)
				if about = wrapped(about, width-4); len(body)+1+len(about)+3 <= height {
					body = append(body, "")
					for _, l := range about {
						body = append(body, "  "+l)
					}
				}
			}
			for _, l := range m.setupUnder(width-4, height-len(body)) {
				body = append(body, "  "+l)
			}
		}
		return body
	case len(m.allRows(id)) > 0:
		return say("no row matches the filter")
	case o == nil:
		return say(empty)
	case o.value == nil:
		// Never read is not empty: every list is read as soon as it shows.
		var out []string
		for _, l := range m.state(o, "reading"+m.g().more) {
			out = append(out, "  "+l)
		}
		return out
	case len(m.unread()) > 0:
		// Not empty: what could not be read is named above.
		return nil
	}
	return say(empty)
}

// drawnDetail is the detail as drawn: its lines, and its buttons with the row
// and the columns each takes on the screen, for a click.
type drawnDetail struct {
	drawnBox
	// rows is how many lines of its text show.
	rows int
	// first is which of the row's buttons the first one drawn is.
	first int
	// last is how far its text scrolls, 0 where all of it is drawn.
	last int
	// across is how many of its buttons stand in a row.
	across int
}

// detailText is the detail's text that scrolls, each line wrapped to width: a line
// cut off would hide the end of an error or a hint.
func (m *consoleModel) detailText(width int) []string {
	_, _, _, text := m.detailParts(width)
	return text
}

// asked says the detail is read from its first line: a question, whose buttons stand
// under what it asks (spec 0087 row 7), what a command does, or the symbols.
func (m *consoleModel) asked() bool {
	s := m.scene()
	return s.asks() || s == sceneCommands || s == sceneKeys
}

// detailParts are the detail's title, what is at its right, the one line of its
// state, and the text under them. A state too long for its line is in the text too, and
// one with no line of its own is there alone.
func (m *consoleModel) detailParts(width int) (title, right, state string, text []string) {
	title, right, lines := m.detail(width)
	if len(lines) == 0 || m.asked() {
		return title, right, "", wrapped(lines, width)
	}
	if h := m.layout().detail.h; h == 0 || h >= stateH {
		state = ui.Truncate(lines[0], width, m.g().more)
		if first := wrapped(lines[:1], width); len(first) == 1 {
			lines = lines[1:]
		}
	}
	for len(lines) > 0 && strings.TrimSpace(stripped(lines[0])) == "" {
		lines = lines[1:]
	}
	return title, right, state, wrapped(lines, width)
}

// tightH is the height under which a detail gives up the blank rows around its
// buttons.
const tightH = 12

// stateH is the height from which a detail has a row of its own for its state: below it
// that would leave none to read under the buttons.
const stateH = 7

// drawDetail is the detail in r: its title and its state, its buttons, always on the
// same rows, then as much of its text as fits, from where it is scrolled to (spec
// 0087 row 6). A question's buttons are under its text.
func (m *consoleModel) drawDetail(r rect) drawnDetail {
	p, g := m.palette, m.g()
	inner := max(1, r.w-4)
	title, right, state, text := m.detailParts(inner)
	asked := m.asked()
	under := m.layout().list.w > 0 && r.x == m.layout().list.x
	strip := under && !m.placesFit()

	var lines []string
	if m.roomy() || under {
		lines = append(lines, "")
	}
	bs := []button(nil)
	if !m.inRow() {
		bs = m.lit(m.needed(m.buttons()), m.litButton())
	}
	grid, spans := m.buttonGrid(bs, inner, true)
	room := max(0, r.h-len(lines)-1)
	if m.roomy() && !strip {
		// The last row free, above the keys.
		room = max(0, room-1)
	}
	if strip {
		text = slices.DeleteFunc(append([]string{state}, text...), func(l string) bool { return strings.TrimSpace(stripped(l)) == "" })
	}
	// between is the blank rows between the buttons and the text.
	between := 1
	switch {
	case strip && len(grid) > 0:
		// Its title with its first line beside it, then its buttons.
		first := ""
		if len(text) > 0 {
			first = strings.Join(strings.Fields(stripped(text[0])), " ")
		}
		lines = append(lines, "  "+p.Bold(title)+"   "+p.Secondary(ui.Truncate(first, max(0, inner-ui.Width(title)-3), g.more)), "")
		room--
		text = nil
	case strip || asked:
		lines = append(lines, m.sides("  "+p.Bold(title), right, r.w))
	case r.h < stateH:
		lines = append(lines, m.sides("  "+p.Bold(title), right, r.w))
	default:
		lines = append(lines, m.sides("  "+p.Bold(title), right, r.w), "  "+state)
		room = max(0, room-1)
		if r.h >= tightH {
			lines, room = append(lines, ""), max(0, room-1)
			if len(grid) > 0 {
				between = 2
			}
		}
	}
	// The buttons, then as much text as is left: a line of it at the least, and the one
	// that says how much more there is, before the blank rows among the buttons.
	read := 0
	if !asked && len(grid) > 0 {
		read = min(len(text), 2)
	}
	apart, from := true, 0
	if len(grid) > room || read > 0 && len(grid)+between+read > room {
		apart = false
		grid, spans = m.buttonGrid(bs, inner, apart)
	}
	if len(grid) > room {
		// The rows that hold the light, where not even those fit.
		if at := m.litButton(); at >= 0 {
			from = max(0, spans[at][0]-max(0, room-1))
		}
		grid = grid[from:min(len(grid), from+max(0, room))]
		for i := range spans {
			spans[i][0] -= from
		}
	}
	gap := 0
	if len(text) > 0 && len(grid) > 0 {
		gap = between
		if asked && len(text)+2+len(grid) <= room {
			gap = 2
		}
		if len(grid)+gap+read > room {
			gap = max(0, room-len(grid)-read)
		}
	}
	rows := max(0, room-len(grid)-gap)
	shown, last := text, 0
	if rows == 0 {
		shown, gap = nil, 0
	} else if len(text) > rows {
		// One row says how much more there is.
		rows = max(0, rows-1)
		last = len(text) - rows
		from := max(0, min(*m.textAt(), last))
		shown = append(slices.Clone(text[from:from+rows]), "")
		if left := last - from; left > 0 {
			shown[rows] = p.Secondary(pluralise(left, "more line", "more lines"))
		} else {
			shown[rows] = p.Secondary("the end")
		}
	}
	said := func() {
		for _, l := range shown {
			lines = append(lines, "  "+l)
		}
	}
	blank := func() { lines = append(lines, slices.Repeat([]string{""}, gap)...) }
	if asked {
		said()
		blank()
	}
	top := len(lines)
	for _, l := range grid {
		lines = append(lines, "  "+l)
	}
	if !asked {
		blank()
		said()
	}
	if m.scene().asks() {
		// A question's buttons answer the pointer over them.
		for i, s := range spans {
			if x := m.pointer[0] - r.x - 2; m.pointer[1] == r.y+top+s[0] && x >= s[1] && x < s[2] {
				bs[i].over = true
				over, _ := m.buttonGrid(bs, inner, apart)
				for n := range grid {
					lines[top+n] = "  " + over[from+n]
				}
			}
		}
	}
	across := 0
	for across < len(spans) && spans[across][0] == spans[0][0] {
		across++
	}
	out := drawnDetail{rows: rows, last: last, across: across, drawnBox: drawnBox{at: r, lines: m.fit(lines, r.w, r.h)}}
	for i, s := range spans {
		if s[0] >= 0 && s[0] < len(grid) {
			if len(out.buttons) == 0 {
				out.first = i
			}
			out.buttons = append(out.buttons, bs[i])
			out.spans = append(out.spans, [3]int{r.y + top + s[0], r.x + 2 + s[1], r.x + 2 + s[2]})
		}
	}
	return out
}

// needed is bs with the first that runs a command marked, where the row they are of
// needs a look: it is what settles it.
func (m *consoleModel) needed(bs []button) []button {
	if m.scene() != sceneNone || m.nav.view == viewRun {
		return bs
	}
	r, ok := m.currentRow(m.listID())
	if !ok || r.level > levelUpdate {
		return bs
	}
	if i := settles(bs); i >= 0 {
		bs = slices.Clone(bs)
		bs[i].needed = true
	}
	return bs
}

// settles is which of a row's buttons settles what it needs a look for: the first
// that runs a command, or -1.
func settles(bs []button) int {
	return slices.IndexFunc(bs, func(b button) bool { return b.want != nil })
}

// buttonGrid is buttons as wide as the widest of them, two cells apart, as many
// a row as fit in width, a blank row between rows where apart (spec 0086 row 9),
// and the row and the columns each takes.
func (m *consoleModel) buttonGrid(bs []button, width int, apart bool) ([]string, [][3]int) {
	if len(bs) == 0 {
		return nil, nil
	}
	label := 0
	for _, b := range bs {
		label = max(label, ui.Width(clean(b.label)))
	}
	cells := make([]string, len(bs))
	w := 0
	draw := func() {
		w = 0
		for i, b := range bs {
			b.label = ui.Truncate(clean(b.label), label, m.g().more)
			b.label += strings.Repeat(" ", label-ui.Width(b.label))
			cells[i] = m.press(b)
			w = max(w, ui.Width(cells[i]))
		}
	}
	draw()
	if w > width {
		// A long name gives up its end, not the button its key.
		label = max(1, label-(w-width))
		draw()
	}
	n := max(1, (width+2)/(w+2))
	var rows []string
	var spans [][3]int
	for i, c := range cells {
		if i%n == 0 {
			if i > 0 && apart {
				rows = append(rows, "")
			}
			rows = append(rows, "")
		}
		y, x := len(rows)-1, (i%n)*(w+2)
		if i%n > 0 {
			rows[y] += "  "
		}
		rows[y] += c
		spans = append(spans, [3]int{y, x, x + w})
	}
	return rows, spans
}

// litButton is the button Enter presses, -1 while it acts on a place or a row. A
// list with no row has nothing else to light, so its first button is.
func (m *consoleModel) litButton() int {
	switch a := m.acting; m.scene() {
	case sceneNone:
	case sceneReview:
		if a.stage != actReview || m.layout().detail.w == 0 {
			// An Enter typed while its dry run is read presses nothing.
			return -1
		}
		return m.buttonAt()
	case sceneField:
		if a.field == "" && a.button == 0 {
			// Nothing typed: there is nothing to review.
			return -1
		}
		return m.buttonAt()
	case sceneQuit:
		return m.buttonAt()
	case sceneValue:
		return m.buttonAt()
	default:
		return -1
	}
	switch m.focused() {
	case panePreview:
		if len(m.buttons()) > 0 {
			return m.buttonAt()
		}
	case paneTable:
		if m.nav.view != viewRun && m.layout().detail.w > 0 && len(m.listRows(m.listID())) == 0 && len(m.buttons()) > 0 {
			return 0
		}
	}
	return -1
}

// buttonRow moves the light to the row of buttons above, at -1, or below, at 1,
// and says whether there is one. The last row may be short: its last then.
func (m *consoleModel) buttonRow(step int) bool {
	n, last, at := m.buttonsAcross(), len(m.buttons())-1, m.buttonAt()
	if n == 0 || at/n+step < 0 || at/n+step > last/n {
		return false
	}
	*m.lightAt() = min(last, at+step*n)
	return true
}

// buttonsAcross is how many of the detail's buttons stand in a row, 0 where it is
// not drawn or has none.
func (m *consoleModel) buttonsAcross() int {
	if m.inRow() {
		b, _ := m.block(m.listRows(m.listID()), m.layout().list.w)
		n := 0
		for n < len(b.spans) && b.spans[n][0] == b.spans[0][0] {
			n++
		}
		return n
	}
	if lay := m.layout(); lay.detail.w > 0 {
		return m.drawDetail(lay.detail).across
	}
	return 0
}

// buttonAt is the button of the detail the arrows are on.
func (m *consoleModel) buttonAt() int {
	return max(0, min(*m.lightAt(), len(m.buttons())-1))
}
