package tty

import (
	"errors"
	"fmt"
	"image/color"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ui"
)

// glyphs are the shell's lines and marks, with an ASCII form of each, so a
// screen under the ASCII theme holds no rune above U+007F (T11).
type glyphs struct {
	h, v, tl, tr, bl, br, sep, crumb, more, none, arrow, dot, input string
}

var (
	unicodeGlyphs = glyphs{"─", "│", "╭", "╮", "╰", "╯", "│", "›", "…", "—", "→", "·", "▏"}
	asciiGlyphs   = glyphs{"-", "|", "+", "+", "+", "+", "|", ">", "~", "-", "->", "-", "_"}
)

func (m *consoleModel) g() glyphs {
	if m.palette.Unicode {
		return unicodeGlyphs
	}
	return asciiGlyphs
}

// rect is a pane's place on the screen.
type rect struct{ x, y, w, h int }

func (r rect) contains(x, y int) bool { return x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h }

// layout is where each pane is, for drawing and for the mouse: one function,
// so a click lands where the pane was drawn.
type layout struct {
	top              int
	table, ops, prev rect
}

func (l layout) rect(p paneKind) rect {
	switch p {
	case paneOps:
		return l.ops
	case panePreview:
		return l.prev
	}
	return l.table
}

func (m *consoleModel) wide() bool { return m.width >= consoleWide }

func (m *consoleModel) fits() bool { return m.width >= consoleMinW && m.height >= consoleMinH }

// previewShown says the preview is on screen: beside the list, or in its place
// on a narrow terminal, and not under the help or an action.
func (m *consoleModel) previewShown() bool {
	return m.fits() && !m.nav.help && m.acting == nil && (m.wide() || m.nav.opened)
}

func (m *consoleModel) layout() layout {
	top := 2
	if m.headStrip() != "" {
		top = 3
	}
	l := layout{top: top}
	bodyH := max(0, m.height-top-m.bottom())
	full := rect{0, top, m.width, bodyH}
	switch {
	case !m.wide() && m.nav.opened:
		l.prev = full
	case !m.wide() && m.nav.view == viewInstallations:
		l.table, l.ops = m.splitList(full)
	case !m.wide():
		l.table = full
	default:
		pw := max(46, m.width*2/5)
		left := rect{0, top, m.width - pw, bodyH}
		l.prev = rect{m.width - pw, top, pw, bodyH}
		if m.nav.view == viewInstallations {
			l.table, l.ops = m.splitList(left)
		} else {
			l.table = left
		}
	}
	return l
}

// splitList puts the installations table over the operations pane, the table
// as tall as its rows and no taller than leaves the pane six rows.
func (m *consoleModel) splitList(r rect) (rect, rect) {
	th := max(5, min(len(m.listRows(int(viewInstallations)))+3, r.h-6, r.h*3/5))
	th = min(th, r.h)
	return rect{r.x, r.y, r.w, th}, rect{r.x, r.y + th, r.w, r.h - th}
}

// paneRows is how many rows of a pane its list or scrolled text has.
func (m *consoleModel) paneRows(p paneKind) int {
	r := m.layout().rect(p)
	switch p {
	case panePreview:
		return max(1, r.h-2-len(m.previewHead(r.w-2)))
	}
	return max(1, r.h-3-len(m.listHead(p)))
}

func (m *consoleModel) previewWidth() int { return max(1, m.layout().prev.w-2) }

// View is the console's frame, drawn on the alternate screen with the mouse on
// (decision 13).
func (m *consoleModel) View() tea.View {
	v := tea.NewView(m.content())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	if !m.wide() && len(m.host) > 0 {
		// The host strip has no room in the header (§5.3).
		v.WindowTitle = clean(m.hostStrip())
	}
	if m.palette.Painted {
		v.BackgroundColor = m.palette.Ground()
		v.ForegroundColor = m.palette.TextColor()
	}
	return v
}

func (m *consoleModel) content() string {
	p := m.palette
	if m.width == 0 {
		return "\n  " + p.Secondary("reading the machine"+m.g().more) + "\n"
	}
	if !m.fits() {
		return fmt.Sprintf("\n  %s\n", p.Warn(fmt.Sprintf(
			"the console needs %dx%d; this terminal is %dx%d", consoleMinW, consoleMinH, m.width, m.height)))
	}
	lay := m.layout()
	screen := []string{m.headerRow(), m.secondRow()}
	switch {
	case m.settingUp != nil && len(m.entries) > 0:
		screen = []string{m.withHost(p.Brand() + " " + p.Border(m.g().sep) + " " + p.Secondary("set up another installation")), ""}
	case m.empty() || m.settingUp != nil:
		// Nothing to switch between or filter yet (§5.6).
		screen = []string{m.withHost(p.Brand() + " " + p.Border(m.g().sep) + " " + p.Secondary("no installation on this machine yet")), ""}
	}
	if s := m.headStrip(); s != "" {
		screen = append(screen, s)
	}
	bodyH := m.height - lay.top - m.bottom()
	var body []string
	switch {
	case m.settingUp != nil:
		body = m.fit(m.setupLines(m.width), m.width, bodyH)
	case m.empty():
		body = m.fit(m.emptyLines(), m.width, bodyH)
	default:
		body = m.drawBody(lay, bodyH)
	}
	screen = append(screen, body...)
	if s := m.stripLine(); s != "" {
		screen = append(screen, s)
	}
	screen = append(screen, m.statusBar())
	for i, line := range screen {
		screen[i] = m.fit([]string{line}, m.width, 1)[0]
	}
	switch {
	case m.acting != nil:
		screen = m.actOverlay(screen)
	case m.nav.help:
		screen = m.overlay(screen, m.helpBox())
	}
	return strings.Join(screen, "\n")
}

// bottom is how many rows the status bar and the strip take.
func (m *consoleModel) bottom() int {
	if m.stripLine() != "" {
		return 2
	}
	return 1
}

// actOverlay draws the palette or the review over the dimmed console.
func (m *consoleModel) actOverlay(screen []string) []string {
	a := m.acting
	w := min(m.width-4, 100)
	inner := w - 2
	var lines []string
	dot := " " + m.g().dot + " "
	title, footer := "Commands", "type to filter"+dot+"enter"+dot+"tab copies"+dot+"esc closes"
	if a.product != "" {
		title += " for " + clean(a.product)
	}
	var head, tail []string
	if a.stage == actMenu {
		head, lines, tail = m.paletteLines(inner, m.height-4)
	} else {
		title = "Review: " + clean(a.product)
		if a.setup {
			title = "Review: " + clean(a.review.Action.Label)
		}
		lines = m.reviewLines(inner)
		footer = "c copies" + dot + "esc cancels"
		if a.stage == actReview && a.review.Passed && a.err == nil {
			footer = "y runs it, with the terminal" + dot + footer
		}
	}
	h := min(m.height-2, len(head)+len(lines)+len(tail)+2)
	rows := max(1, h-2)
	if a.stage == actMenu {
		// The rows scroll around the cursor; the filter line and the
		// selected command's details stay in view.
		if room := max(1, rows-len(head)-len(tail)); len(lines) > room {
			first := max(0, min(a.cursor+1-room, len(lines)-room))
			lines = lines[first : first+room]
		}
		lines = append(append(head, lines...), tail...)
	} else {
		// The review scrolls, never past its end.
		a.scroll = max(0, min(a.scroll, len(lines)-rows))
		lines = lines[a.scroll:]
		if len(lines) > rows {
			footer = "j/k scroll " + m.g().dot + " " + footer
		}
	}
	return m.overlayBox(screen, rect{(m.width - w) / 2, (m.height - h) / 2, w, h}, m.box(rect{0, 0, w, h}, title, true, lines, m.palette.Secondary(footer)))
}

func (m *consoleModel) drawBody(lay layout, bodyH int) []string {
	body := make([]string, bodyH)
	draw := func(r rect, lines []string) {
		for i, l := range lines {
			y := r.y - lay.top + i
			if y < 0 || y >= bodyH {
				continue
			}
			if r.x == 0 {
				body[y] = l
			} else {
				body[y] = m.fit([]string{body[y]}, r.x, 1)[0] + l
			}
		}
	}
	for _, p := range m.panes() {
		r := lay.rect(p)
		if r.w == 0 || r.h == 0 {
			continue
		}
		switch p {
		case paneTable:
			draw(r, m.tablePane(r))
		case paneOps:
			draw(r, m.opsPane(r))
		case panePreview:
			draw(r, m.previewPane(r))
		}
	}
	return body
}

// ago is how long ago something was read, "just now" under a second.
func ago(d time.Duration) string {
	if a := ui.Age(d); a != "now" {
		return a + " ago"
	}
	return "just now"
}

// hostStrip is the host's facts, a dot apart.
func (m *consoleModel) hostStrip() string {
	return strings.Join(m.host, " "+m.g().dot+" ")
}

// headerRow is the brand, the view tabs and the host strip (§5.3).
func (m *consoleModel) headerRow() string {
	p, g := m.palette, m.g()
	line := p.Brand() + " " + p.Border(g.sep)
	for _, tab := range m.tabLabels() {
		line += " " + tab
	}
	return m.withHost(line)
}

// withHost puts the host strip at the right of a header row that has room
// for it.
func (m *consoleModel) withHost(line string) string {
	if m.wide() && len(m.host) > 0 {
		host := m.palette.Secondary(clean(m.hostStrip()))
		if gap := m.width - ui.Width(line) - ui.Width(host) - 1; gap >= 2 {
			line += strings.Repeat(" ", gap) + host
		}
	}
	return line
}

func (m *consoleModel) tabLabel(v viewKind, label string, tight bool) string {
	p := m.palette
	pad := " "
	if tight {
		pad = ""
	}
	if v != m.nav.view {
		return pad + p.Secondary(label) + pad
	}
	if !p.Colour {
		// Bracketed as well as highlighted: with colour off, the brackets
		// are what says which view this is.
		return "[" + label + "]"
	}
	return pad + p.Accent(p.Bold(label)) + pad
}

// tabLabels are the view tabs, each with a count where a count is cheap and a
// badge for what needs a look in it. A narrow terminal drops the counts.
//
// They are drawn as the first of four that fits: the names padded, the short
// names padded, the short names alone, then without their badges, before
// anything is cut off the right: every view stays named.
func (m *consoleModel) tabLabels() [viewCount]string {
	brand := ui.Width(m.palette.Brand() + " " + m.g().sep)
	var out [viewCount]string
	fits := [][3]bool{{false, false, true}, {true, false, true}, {true, true, true}, {true, true, false}}
	for i, mode := range fits {
		width := brand
		for v, label := range m.labels(mode[0], mode[2]) {
			out[v] = m.tabLabel(viewKind(v), label, mode[1])
			width += 1 + ui.Width(out[v])
		}
		if width <= m.width || i == len(fits)-1 {
			break
		}
	}
	return out
}

// shortNames are the views' names where the header has no room for them.
var shortNames = [viewCount]string{"Installs", "Services", "Releases", "Backups", "Ops", "Fleet"}

func (m *consoleModel) labels(short, badged bool) [viewCount]string {
	p, sym := m.palette, m.palette.Symbols
	var out [viewCount]string
	wide := m.wide()
	for v := range viewCount {
		name := viewNames[v]
		if short {
			name = shortNames[v]
		} else if !wide && v == viewOperations {
			name = "Ops"
		}
		count, badges := m.tabCounts(v)
		if wide && count >= 0 {
			name += fmt.Sprintf(" %d", count)
		}
		for _, b := range badges {
			if badged {
				name += " " + b.style(p)(b.symbol(sym)+fmt.Sprint(b.n))
			}
		}
		out[v] = name
	}
	return out
}

// tabSpans are the columns each view tab takes on the header row.
func (m *consoleModel) tabSpans() [viewCount][2]int {
	p, g := m.palette, m.g()
	x := ui.Width(p.Brand() + " " + g.sep)
	var out [viewCount][2]int
	for i, tab := range m.tabLabels() {
		w := ui.Width(tab)
		out[i] = [2]int{x + 1, x + 1 + w}
		x += 1 + w
	}
	return out
}

// secondRow is the filter, or the breadcrumb, on the left, and the sort and
// count on the right.
func (m *consoleModel) secondRow() string {
	p, g, n := m.palette, m.g(), &m.nav
	var left string
	switch {
	case n.input == inputFilter:
		left = p.Accent("/ ") + p.Text(clean(n.typed)) + p.Accent(g.input)
	case n.input == inputSearch:
		left = p.Accent("/ ") + p.Text(clean(n.typed)) + p.Accent(g.input) + p.Secondary("  enter finds, esc cancels")
	case n.input == inputJump:
		left = p.Accent(": ") + p.Text(clean(n.typed)) + p.Accent(g.input)
		if n.jumpMiss != "" {
			left += p.Warn("  " + clean(n.jumpMiss))
		}
		left += p.Secondary("  " + strings.Join(jumpAliases[:], " ") + " doc cfg " + g.dot + " tab completes")
	case len(n.crumbs) > 0 || n.opened:
		parts := []string{viewNames[n.view]}
		if len(n.crumbs) > 0 {
			parts[0] = viewNames[n.crumbs[0].view]
		}
		for _, c := range n.crumbs {
			parts = append(parts, clean(c.item))
		}
		left = p.Text(strings.Join(parts, " "+g.crumb+" ")) + p.Secondary("   esc back")
	case n.filter[m.focusedList()] != "":
		left = p.Accent("/ ") + p.Text(clean(n.filter[m.focusedList()])) + p.Secondary("   / changes it")
	default:
		left = p.Secondary("/ filter " + strings.ToLower(m.listName(m.focusedList())))
	}
	if n.search != "" && n.input == inputNone && m.previewShown() {
		hits := m.searchHits()
		where := "no match"
		switch i := slices.Index(hits, n.preview); {
		case i >= 0:
			where = fmt.Sprintf("match %d of %d %s n/N", i+1, len(hits), g.dot)
		case len(hits) == 1:
			where = "1 match " + g.dot + " n/N"
		case len(hits) > 0:
			where = fmt.Sprintf("%d matches %s n/N", len(hits), g.dot)
		}
		left += p.Secondary("   /" + clean(n.search) + "  " + where)
	}
	shown, total := m.listCounts()
	right := p.Secondary(fmt.Sprintf("%d of %d", shown, total))
	if k := m.sortOf(m.focusedList()); k != sortAsRead {
		right = p.Secondary("sort "+sortNames[k]+" "+g.dot+" ") + right
	}
	gap := m.width - ui.Width(left) - ui.Width(right) - 1
	if gap < 2 {
		return left
	}
	return left + strings.Repeat(" ", gap) + right
}

// failure is the strip under the header when the machine or the selected
// installation cannot be read: what failed, and what is shown instead
// (§5.3). Empty when every read in view is current.
func (m *consoleModel) failure() string {
	o, what := m.failedRead()
	if o == nil {
		return ""
	}
	p := m.palette
	shown := "nothing was read before it"
	if o.value != nil {
		shown = fmt.Sprintf("showing what was read at %s, %s ago", o.ok.Format("15:04:05"), ui.Age(m.now().Sub(o.ok)))
	}
	return p.Fail(m.palette.Symbols.Fail+" can't read "+what) + "  " + p.Text(clean(oneLine(o.err.Error()))) +
		"   " + p.Secondary(shown) + "   " + p.Accent("r") + p.Secondary(" retry")
}

// headStrip is the row under the header: a read that failed, else what the
// console has to say of its theme, until the operator's next key or click.
func (m *consoleModel) headStrip() string {
	if s := m.failure(); s != "" || m.notice == "" {
		return s
	}
	p := m.palette
	return p.Warn(p.Symbols.Warn+" "+clean(m.notice)) + "   " + p.Secondary("ctrl+p theme")
}

// failedRead is the read the strip and the status bar speak for: the
// inventory, then the selected installation's status.
func (m *consoleModel) failedRead() (*observation, string) {
	if m.inventory.err != nil {
		return &m.inventory, "this machine's installations"
	}
	if m.selected != "" {
		if o := m.peek(panelKey{m.selected, panelStatus}); o.err != nil {
			return o, clean(m.selected)
		}
	}
	return nil, ""
}

// statusBar is the focused pane's keys, and when the console last read.
func (m *consoleModel) statusBar() string {
	p, g := m.palette, m.g()
	keys := m.hints()
	var right string
	// On schedule the bar says no time, so nothing in it ticks; a read
	// late past twice its interval says as of when.
	mark := p.OK(m.palette.Symbols.Up)
	if o := m.lastRead(); o != nil && m.late(o) {
		mark = p.Warn("as of " + o.ok.Format("15:04:05"))
	}
	if m.acting != nil {
		// r does nothing while an action is open, so nothing names it.
		if m.lastRead() != nil {
			right = mark
		}
	} else if o, _ := m.failedRead(); o != nil {
		right = p.Fail(m.palette.Symbols.Fail + " read failed " + ago(m.now().Sub(o.tried)))
		if o.value != nil {
			right += p.Secondary(" " + g.dot + " last good " + o.ok.Format("15:04:05"))
		}
		right += "  " + m.keyHint("r", "retry")
	} else if m.lastRead() != nil {
		right = mark + "  " + m.keyHint("r", "refresh")
	}
	gap := m.width - ui.Width(keys) - ui.Width(right)
	if gap < 2 {
		return right
	}
	return keys + strings.Repeat(" ", gap) + right
}

// lastRead is the read the status bar speaks for, once it has read
// something: the selected installation's status, else the inventory.
func (m *consoleModel) lastRead() *observation {
	if m.selected != "" {
		if o := m.peek(panelKey{m.selected, panelStatus}); !o.ok.IsZero() {
			return o
		}
	}
	if m.inventory.ok.IsZero() {
		return nil
	}
	return &m.inventory
}

// cadence is how often a read is made on its own: the selected status every
// tick, one made only on request never (0), and the rest every slow interval.
func (m *consoleModel) cadence(o *observation) time.Duration {
	for k, p := range m.panels {
		if p != o {
			continue
		}
		switch {
		case onRequest(k.panel):
			return 0
		case k.panel == panelStatus:
			return consoleTick
		}
	}
	return consoleSlow
}

// late says a polled read is older than twice its interval with none out
// for it: what it shows is no longer what the console keeps up to date.
func (m *consoleModel) late(o *observation) bool {
	every := m.cadence(o)
	return every > 0 && !o.pending && !o.ok.IsZero() && m.now().Sub(o.ok) > 2*every
}

// keyHint is a key and what it does, dimmed: the key in the secondary role,
// what it does in faint, since ? lists every key at full contrast.
func (m *consoleModel) keyHint(keys, what string) string {
	return m.palette.Secondary(keys) + " " + m.palette.Faint(what)
}

// hints are the bindings of the pane with focus, from the same bindings the
// keys are matched against, so they cannot drift (§5.4).
func (m *consoleModel) hints() string {
	p, km := m.palette, m.keys()
	if a := m.acting; a != nil {
		// An open palette or review takes only its own keys.
		dot := " " + m.g().dot + " "
		if a.stage == actMenu {
			// j and k are letters of the filter here: only the arrows move.
			arrows := "↑↓"
			if !p.Unicode {
				arrows = "up/down"
			}
			return p.Secondary(" " + arrows + " move" + dot + "esc close")
		}
		return p.Secondary(" j/k scroll" + dot + "esc close")
	}
	if s := m.settingUp; s != nil {
		dot := " " + m.g().dot + " "
		if s.inForm {
			return p.Secondary(" enter next" + dot + "shift+tab back" + dot + "esc tabs" + dot + "ctrl+c quit")
		}
		out := " ←→ choose" + dot + "enter start"
		if !p.Unicode {
			out = " left/right choose" + dot + "enter start"
		}
		if len(m.entries) > 0 {
			out += dot + "esc close"
		}
		return p.Secondary(out + dot + "q quit")
	}
	shown := []struct{ keys, what string }{}
	bind := func(b binding, what string) { shown = append(shown, struct{ keys, what string }{b.hint(), what}) }
	switch {
	case m.empty():
		bind(km.quit, "quit")
	case m.focused() == panePreview:
		bind(km.scroll, "scroll")
		if m.nav.view == viewInstallations {
			bind(km.tabs, "tab")
		}
		bind(km.filter, "search")
		bind(km.back, "back")
	default:
		bind(km.move, "move")
		bind(km.open, "open")
		bind(km.focus, "next pane")
		bind(km.filter, "filter")
	}
	if !m.empty() {
		bind(km.jump, "go to")
		bind(km.palette, "actions")
	}
	bind(km.help, "all keys")
	var b strings.Builder
	for _, s := range shown {
		b.WriteString(" " + m.keyHint(s.keys, s.what) + " ")
	}
	return b.String()
}

// box draws a pane: rounded borders, its title in the top border and its
// footer in the bottom one, focus marked by the border's colour and by the
// active symbol, so not by colour alone (§5.7).
func (m *consoleModel) box(r rect, title string, focused bool, body []string, footer string) []string {
	p, g := m.palette, m.g()
	edge := p.Border
	if focused {
		edge = p.Accent
		title = p.Symbols.Active + " " + title
	}
	inner := max(0, r.w-2)
	title = ansi.Truncate(title, max(0, inner-4), g.more)
	head := edge(g.tl+g.h) + " " + p.Bold(title) + " "
	head += edge(strings.Repeat(g.h, max(0, inner-ui.Width(head)+1))) + edge(g.tr)
	footer = ansi.Truncate(footer, max(0, inner-4), g.more)
	foot := edge(g.bl)
	if footer != "" {
		foot += edge(strings.Repeat(g.h, max(0, inner-ui.Width(footer)-3))) + " " + footer + " " + edge(g.h)
	} else {
		foot += edge(strings.Repeat(g.h, inner))
	}
	foot += edge(g.br)
	out := []string{m.fit([]string{head}, r.w, 1)[0]}
	for _, l := range m.fit(body, inner, max(0, r.h-2)) {
		out = append(out, edge(g.v)+l+edge(g.v))
	}
	return append(out, m.fit([]string{foot}, r.w, 1)[0])
}

// fit cuts lines to exactly height rows of exactly width cells.
func (m *consoleModel) fit(lines []string, width, height int) []string {
	out := make([]string, height)
	for i := range out {
		var line string
		if i < len(lines) {
			// One row each: a line break or a tab kept from an error
			// or a report would split the pane across the other's.
			line = ansi.Truncate(rowBreaks.Replace(lines[i]), width, m.g().more)
		}
		out[i] = line + strings.Repeat(" ", max(0, width-ui.Width(line)))
	}
	return out
}

var rowBreaks = strings.NewReplacer("\n", " ", "\t", " ")

// paint lays a background under a whole line, through every reset the line's
// own styles end with.
func paint(line string, bg color.Color) string {
	if bg == nil {
		return line
	}
	seq := ansi.Style{}.BackgroundColor(bg).String()
	line = strings.ReplaceAll(line, "\x1b[m", "\x1b[m"+seq)
	line = strings.ReplaceAll(line, "\x1b[0m", "\x1b[0m"+seq)
	return seq + line + "\x1b[m"
}

// freshness is a pane's footer, styled, then its keys: nothing of when a
// polled read on schedule was read, as of when one late or failed was, and
// when a read made only on request was (§5.3).
func (m *consoleModel) freshness(o *observation, keys string) string {
	p, g := m.palette, m.g()
	var s string
	switch {
	case o.value == nil && o.err != nil:
		s = p.Warn("not read: " + clean(oneLine(o.err.Error())))
	case o.value == nil && o.pending:
		s = p.Secondary("reading" + g.more)
	case o.value == nil:
		s = p.Secondary("not read")
	case o.err != nil:
		s = p.Warn("as of " + o.ok.Format("15:04:05") + " " + g.dot + " not current")
	case m.cadence(o) == 0:
		s = p.Secondary("read at " + o.ok.Format("15:04:05"))
	case m.late(o):
		s = p.Warn("as of " + o.ok.Format("15:04:05"))
	}
	if o.value != nil && o.err == nil {
		if read, ok := o.value.(interface{ failures() map[string]error }); ok && len(read.failures()) > 0 {
			// The rest are kept from before, or missing: named above.
			s = join(s, p.Warn(fmt.Sprintf("%d not current", len(read.failures()))), p.Faint(g.dot))
		}
	}
	return join(s, keys, p.Faint(g.dot))
}

// join puts dot between two parts of a footer, either of which may be empty.
func join(a, b, dot string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + " " + dot + " " + b
}

// state says what a read that has no value to show is doing, or why not,
// as the first line of a pane: never empty, so unread is not empty.
func (m *consoleModel) state(o *observation, never string) []string {
	p, sym := m.palette, m.palette.Symbols
	switch {
	case o.value == nil && o.err != nil:
		return append([]string{p.Fail(sym.Fail + " could not read: " + clean(oneLine(o.err.Error())))}, m.why(o.err)...)
	case o.value == nil && (o.pending || !o.tried.IsZero()):
		return []string{p.Secondary("reading" + m.g().more)}
	case o.value == nil:
		return []string{p.Secondary(never)}
	case o.err != nil:
		return append([]string{p.Warn(sym.Warn + " not current: " + clean(oneLine(o.err.Error())))}, m.why(o.err)...)
	}
	return nil
}

// why is a failed read's hint, where its error carries one: the strip's
// error, explained in the pane that shows it.
func (m *consoleModel) why(err error) []string {
	var de *domain.Error
	if errors.As(err, &de) && de.Hint != "" {
		return []string{m.palette.Secondary("  " + clean(oneLine(de.Hint)))}
	}
	return nil
}

func oneLine(s string) string { return rowBreaks.Replace(strings.TrimSpace(s)) }

func stripped(s string) string { return ansi.Strip(s) }
