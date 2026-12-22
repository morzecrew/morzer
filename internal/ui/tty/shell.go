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
// so a click lands where the pane was drawn. main is the area right of the
// rail: its title, tabs and buttons, then its panes.
type layout struct {
	top                    int
	rail, main             rect
	table, ops, prev, body rect
	needs                  rect
}

// mainChrome is the rows atop the main area: its title, tabs and buttons.
const mainChrome = 3

func (l layout) rect(p paneKind) rect {
	switch p {
	case paneOps:
		return l.ops
	case paneNeeds:
		return l.needs
	case panePreview:
		return l.prev
	case paneRail:
		return l.rail
	}
	return l.table
}

// wide says a list and its detail fit side by side right of the rail (p1#3).
func (m *consoleModel) wide() bool { return m.mainWidth() >= consoleWide }

// mainWidth is the width right of the rail, where the rail fits.
func (m *consoleModel) mainWidth() int {
	if m.railFits() {
		return m.width - railW
	}
	return m.width
}

func (m *consoleModel) fits() bool { return m.width >= consoleMinW && m.height >= consoleMinH }

// previewShown says the preview is on screen, and not under the help or an
// action.
func (m *consoleModel) previewShown() bool {
	return m.fits() && !m.nav.help && m.acting == nil && slices.Contains(m.shown(), panePreview)
}

func (m *consoleModel) layout() layout {
	top := 1
	if m.headStrip() != "" {
		top = 2
	}
	l := layout{top: top}
	bodyH := max(0, m.height-top-m.bottom())
	shown := m.shown()
	switch {
	case m.railFits():
		l.rail = rect{0, top, railW, bodyH}
		l.main = rect{railW, top, m.width - railW, bodyH}
	case slices.Contains(shown, paneRail):
		l.rail = rect{0, top, m.width, bodyH}
		return l
	default:
		l.main = rect{0, top, m.width, bodyH}
	}
	full := rect{l.main.x, top + mainChrome, l.main.w, max(0, bodyH-mainChrome)}
	l.body = full
	switch {
	case slices.Contains(shown, paneOps):
		l.table, l.needs, l.ops = m.splitList(full)
	case !slices.Contains(shown, paneTable):
		l.prev = full
	case !slices.Contains(shown, panePreview):
		l.table = full
	default:
		pw := max(46, full.w*2/5)
		l.table = rect{full.x, full.y, full.w - pw, full.h}
		l.prev = rect{full.x + full.w - pw, full.y, pw, full.h}
	}
	return l
}

// splitList puts the installations table over Needs you over the operations
// pane: the table as tall as its rows and no taller than leaves the others
// nine rows, Needs you as tall as its lines and no taller than leaves the
// operations six.
func (m *consoleModel) splitList(r rect) (rect, rect, rect) {
	th := min(r.h, max(5, min(len(m.listRows(int(viewOverview)))+3, r.h-9, r.h*3/5)))
	// With a line to act on, room for its box, the header and that line.
	least := 3
	if len(m.listRows(needsList)) > 0 {
		least = 4
	}
	nh := min(r.h-th, max(least, min(len(m.listRows(needsList))+3, r.h-th-6)))
	// On a short console the activity, focused, takes from Needs you the
	// room for its box, its head lines, its header and a row Enter can open.
	if lack := 4 + len(m.listHead(paneOps)) - (r.h - th - nh); m.focused() == paneOps && lack > 0 && len(m.listRows(opsList)) > 0 {
		nh -= min(lack, nh-2)
	}
	return rect{r.x, r.y, r.w, th}, rect{r.x, r.y + th, r.w, nh}, rect{r.x, r.y + th + nh, r.w, r.h - th - nh}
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
	if m.acting != nil || m.runShown() {
		// A box's buttons answer the pointer over them.
		v.MouseMode = tea.MouseModeAllMotion
	} else {
		// Nothing says where the pointer goes until the next box.
		m.pointer = [2]int{-1, -1}
	}
	if !m.railFits() && len(m.host) > 0 {
		// The host strip may have no room in the header (§5.3).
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
	screen := []string{m.headerRow()}
	if s := m.headStrip(); s != "" {
		screen = append(screen, s)
	}
	bodyH := m.height - lay.top - m.bottom()
	var body []string
	switch {
	case m.empty() && m.settingUp == nil:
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
	case m.run != nil && m.run.asking, m.acting == nil && m.runShown():
		d := m.runBox()
		screen = m.overlayBox(screen, d.at, d.lines)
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

// actOverlay draws the palette or the review over the shaded console.
func (m *consoleModel) actOverlay(screen []string) []string {
	a := m.acting
	dot := " " + m.g().dot + " "
	title, footer := "Commands", "type to filter"+dot+"enter runs"+dot+"tab copies"+dot+"esc closes"
	if a.product != "" {
		title += " for " + clean(a.product)
	}
	if a.stage == actMenu {
		r, body, _ := m.paletteDrawn()
		return m.overlayBox(screen, r, m.box(rect{0, 0, r.w, r.h}, title, true, body, m.palette.Secondary(footer)))
	}
	d := m.reviewBox()
	return m.overlayBox(screen, d.at, d.lines)
}

// reviewBox is the review: its plan, which scrolls, and its buttons, which
// stay (row 9), the light on the one tab is on.
func (m *consoleModel) reviewBox() drawnBox {
	a, dot := m.acting, " "+m.g().dot+" "
	w := min(m.width-4, 100)
	lines := m.reviewLines(w - 2)
	bs := m.lit(m.reviewButtons(), m.reviewLit())
	h := min(m.height-2, len(lines)+4)
	rows := max(1, h-4)
	// The plan scrolls, never past its end.
	a.scroll = max(0, min(a.scroll, len(lines)-rows))
	lines = lines[a.scroll:]
	footer := ""
	if m.reviewLit() >= 0 {
		footer = "tab moves"
	}
	if len(lines) > rows {
		footer = strings.TrimSuffix("j/k scroll"+dot+footer, dot)
	}
	return m.boxed(w, m.reviewTitle(), true, append(m.fit(lines, w-2, rows), "", ""), bs, m.palette.Secondary(footer))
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
	// The rail first: what is drawn at column 0 takes the whole line.
	if r := lay.rail; r.w > 0 {
		draw(r, m.railPane(r))
	}
	if r := lay.main; r.w > 0 && m.settingUp != nil {
		draw(r, m.fit(m.setupLines(r.w), r.w, r.h))
	} else if r.w > 0 {
		tabs, _ := m.tabLine(r)
		buttons, _ := m.buttonLine()
		draw(r, m.fit([]string{m.mainTitle(r.w), tabs, buttons}, r.w, mainChrome))
	}
	for _, p := range m.shown() {
		r := lay.rect(p)
		if r.w == 0 || r.h == 0 || p == paneRail || m.settingUp != nil {
			continue
		}
		switch p {
		case paneTable:
			draw(r, m.tablePane(r))
		case paneOps:
			draw(r, m.opsPane(r))
		case paneNeeds:
			draw(r, m.needsPane(r))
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

// headerLeft is the brand and the host strip.
func (m *consoleModel) headerLeft() string {
	p, g := m.palette, m.g()
	line, mark := p.Brand(), m.versionMark()
	if mark != "" {
		mark = "  " + mark
	}
	if len(m.host) > 0 {
		// The host strip gives way to the mark, which says what to do.
		room := m.width - 1 - ui.Width(line) - 5 - ui.Width(mark)
		line += "  " + p.Border(g.sep) + "  " + p.Secondary(ui.Truncate(clean(m.hostStrip()), max(0, room), g.more))
	}
	// Beside the version, the host strip's last (rows 34, 36).
	return line + mark
}

// chipAt is the column the hidden run's chip starts at, where the header has
// room to draw it.
func (m *consoleModel) chipAt() (int, bool) {
	r := m.run
	if r == nil || !r.hidden {
		return 0, false
	}
	chip := m.runChip()
	if m.width-ui.Width(m.headerLeft())-ui.Width(chip)-1 < 2 {
		return 0, false
	}
	return m.width - 1 - ui.Width(chip), true
}

// headerRow is the brand and the host strip, and at its right how current
// the reads are (row 23, §5.1).
func (m *consoleModel) headerRow() string {
	line := m.headerLeft()
	right := m.readState()
	if r := m.run; r != nil && r.hidden {
		// The hidden run, where the reads' state was (row 16).
		right = m.runChip()
	}
	if gap := m.width - ui.Width(line) - ui.Width(right) - 1; gap >= 2 {
		return line + strings.Repeat(" ", gap) + right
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

// tabLine is the scope's tabs, each with a count where a count is cheap and
// a badge for what needs a look in it, and the columns each takes on screen.
// It is the first of three that fits in r: padded, tight, then without the
// counts and badges, before anything is cut off its right.
func (m *consoleModel) tabLine(r rect) (string, [][2]int) {
	tabs := m.scopeTabs()
	var (
		line  string
		spans [][2]int
	)
	for _, mode := range [][2]bool{{false, true}, {true, true}, {true, false}} {
		var b strings.Builder
		spans = spans[:0]
		x := r.x
		for i, v := range tabs {
			if i > 0 {
				b.WriteString(" ")
				x++
			}
			label := m.tabLabel(v, m.tabName(v, mode[1]), mode[0])
			w := ui.Width(label)
			spans = append(spans, [2]int{x, x + w})
			x += w
			b.WriteString(label)
		}
		if line = b.String(); x-r.x <= r.w {
			break
		}
	}
	return line, spans
}

// tabSpans are the columns each of the scope's tabs takes, in its order.
func (m *consoleModel) tabSpans(r rect) [][2]int {
	_, spans := m.tabLine(r)
	return spans
}

// tabName is a tab's name and, counted, its count and badges.
func (m *consoleModel) tabName(v viewKind, counted bool) string {
	p, sym := m.palette, m.palette.Symbols
	name := viewNames[v]
	if !counted {
		return name
	}
	count, badges := m.tabCounts(v)
	if count >= 0 {
		name += fmt.Sprintf(" %d", count)
	}
	for _, b := range badges {
		name += " " + b.style(p)(b.symbol(sym)+fmt.Sprint(b.n))
	}
	return name
}

// scopeTitle is what the main area shows for: the installation, with its
// profile, path and layout, or every installation (§5.1).
func (m *consoleModel) scopeTitle() string {
	p, g := m.palette, m.g()
	mark := p.Accent(p.Symbols.Active) + " "
	if m.selected == "" {
		count := fmt.Sprint(len(m.entries))
		if len(m.host) > 0 {
			count += " on " + clean(m.host[0])
		}
		return mark + p.Bold("All installations") + "  " + p.Secondary(count)
	}
	var facts []string
	if sums := m.summaries(); sums.values != nil {
		if s, ok := sums.values[m.selected]; ok && s.Profile != "" {
			facts = append(facts, clean(s.Profile))
		}
	}
	for _, e := range m.entries {
		if e.Product == m.selected {
			if e.Path != "" {
				facts = append(facts, clean(e.Path))
			}
			if e.Layout != "" {
				facts = append(facts, clean(e.Layout))
			}
		}
	}
	title := mark + p.Bold(clean(m.selected))
	if len(facts) > 0 {
		title += "  " + p.Secondary(strings.Join(facts, " "+g.dot+" "))
	}
	return title
}

// mainTitle is the main area's first row: the filter, the breadcrumb or the
// : bar where one is open, else the scope, on the left; the list's sort and
// count on the right.
func (m *consoleModel) mainTitle(width int) string {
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
		left += p.Secondary("  " + strings.Join(jumpAliases[:], " ") + " all doc cfg " + g.dot + " tab completes")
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
		left = m.scopeTitle()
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
	if !slices.Contains(m.shown(), paneTable) {
		return left
	}
	shown, total := m.listCounts()
	right := p.Secondary(fmt.Sprintf("%d of %d", shown, total))
	if k := m.sortOf(m.focusedList()); k != sortAsRead {
		right = p.Secondary("sort "+sortNames[k]+" "+g.dot+" ") + right
	}
	gap := width - ui.Width(left) - ui.Width(right) - 1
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

// statusBar is the focused pane's keys and their verbs (row 24).
func (m *consoleModel) statusBar() string { return m.hints() }

// readState is when the console last read, or that a read failed: the
// header's right (§5.1).
func (m *consoleModel) readState() string {
	p, g := m.palette, m.g()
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
	return right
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
	if r := m.run; r != nil && (r.asking || m.acting == nil && m.runShown()) {
		// The panel's buttons, which its keys press, and z where it
		// rolls back, which a short panel may cut.
		var b strings.Builder
		for _, bt := range m.runBox().buttons {
			b.WriteString(" " + m.keyHint(bt.key, strings.ToLower(bt.label)) + " ")
		}
		if v, ok := m.rollbackTo(); ok && !r.asking {
			b.WriteString(" " + m.keyHint("z", "roll back to "+v) + " ")
		}
		return b.String()
	}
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
		if a.stage == actTyping {
			return p.Secondary(" type the installation id" + dot + "enter review" + dot + "esc cancel")
		}
		if m.launching() {
			return p.Secondary(" starting" + m.g().more)
		}
		return p.Secondary(" tab move" + dot + "enter press" + dot + "j/k scroll" + dot + "esc close")
	}
	if s := m.settingUp; s != nil {
		dot := " " + m.g().dot + " "
		if s.inForm {
			return p.Secondary(" enter next" + dot + "shift+tab back" + dot + "esc tabs" + dot + "ctrl+p commands" + dot + "ctrl+c quit")
		}
		out := " ←→ choose" + dot + "enter start"
		switch {
		case m.focused() == paneRail:
			// Enter and tab let the rail go to the setup (row 22).
			out = " " + km.move.hint() + " installation" + dot + "enter open" + dot + "tab next pane"
		case !p.Unicode:
			out = " left/right choose" + dot + "enter start"
		}
		if len(m.entries) > 0 {
			out += dot + "esc close"
		}
		return p.Secondary(out + dot + "ctrl+p commands" + dot + "? all keys" + dot + "q quit")
	}
	shown := []struct{ keys, what string }{}
	bind := func(b binding, what string) { shown = append(shown, struct{ keys, what string }{b.hint(), what}) }
	switch {
	case m.empty():
		bind(km.quit, "quit")
	case m.focused() == paneRail:
		bind(km.move, "installation")
		bind(km.open, "open")
		bind(km.focus, "next pane")
	case m.focused() == panePreview:
		bind(km.move, "scroll")
		if m.nav.view == viewOverview && m.selected != "" {
			bind(km.tabs, "tab")
		}
		bind(km.filter, "search")
		bind(km.focus, "next pane")
	case m.focused() == paneNeeds:
		bind(km.move, "line")
		bind(km.open, "press")
		bind(km.focus, "next pane")
	default:
		bind(km.move, "row")
		if row, ok := m.currentRow(int(m.nav.view)); !ok || row.key != managerKey {
			// morzer's row opens nothing.
			bind(km.open, "open")
		}
		if m.nav.view == viewActivity && m.selected == "" {
			bind(km.tabs, "chip")
		}
		bind(km.focus, "next pane")
		bind(km.filter, "filter")
	}
	if !m.empty() {
		if bs := m.buttons(); m.buttonsDrawn() && bs[0].main {
			// Second, after the move keys, as §5.10 has it.
			shown = slices.Insert(shown, min(1, len(shown)), struct{ keys, what string }{bs[0].key, bs[0].verb})
		}
		tabs := fmt.Sprintf("1%s%d", "–", len(m.scopeTabs()))
		if !p.Unicode {
			tabs = fmt.Sprintf("1-%d", len(m.scopeTabs()))
		}
		shown = append(shown, struct{ keys, what string }{tabs, "tabs"})
		if m.selected != "" {
			shown = append(shown, struct{ keys, what string }{"esc", "all"})
		}
		bind(km.palette, "commands")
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
		if read, ok := o.value.(interface{ failures() map[string]error }); ok && len(m.inScope(read.failures())) > 0 {
			// The rest are kept from before, or missing: named above.
			s = join(s, p.Warn(fmt.Sprintf("%d not current", len(m.inScope(read.failures())))), p.Faint(g.dot))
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
