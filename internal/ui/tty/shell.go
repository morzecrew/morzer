package tty

import (
	"errors"
	"fmt"
	"image/color"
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

func (m *consoleModel) fits() bool { return m.width >= consoleMinW && m.height >= consoleMinH }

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
	if !m.placesFit() && len(m.host) > 0 {
		// Where the places, which name the host, are not drawn.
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
	screen := m.columns()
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

// failure is said above the list when the machine or the selected installation
// cannot be read: what failed, and what is shown instead. Empty when every read
// in view is current.
func (m *consoleModel) failure() string {
	o, what := m.failedRead()
	if o == nil {
		return ""
	}
	p := m.palette
	shown := "nothing was read before it"
	if o.value != nil {
		shown = fmt.Sprintf("showing what was read at %s, %s", o.ok.Format("15:04:05"), ago(m.now().Sub(o.ok)))
	}
	return p.Fail(m.palette.Symbols.Fail+" can't read "+what) + "  " + p.Text(clean(oneLine(o.err.Error()))) +
		"   " + p.Secondary(shown)
}

// headStrip is said above the list: a read that failed, else what the console
// has to say of its theme, until the operator's next key or click.
func (m *consoleModel) headStrip() string {
	if s := m.failure(); s != "" || m.notice == "" {
		return s
	}
	p := m.palette
	return p.Warn(p.Symbols.Warn + " " + clean(m.notice))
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

// keyHint is a key and what it does (spec 0086 row 10).
func (m *consoleModel) keyHint(keys, what string) string {
	return m.palette.Text(keys) + " " + m.palette.Secondary(what)
}

// hintsNow are the keys that work because of what is on the screen: a run to
// open again, and a read that failed.
func (m *consoleModel) hintsNow(say func(keys, what string)) {
	if m.run != nil && m.run.hidden {
		say("o", "open the run")
	}
	if m.failure() != "" {
		say("r", "read again")
	}
}

// detailLonger says the detail beside or under the list has text below what it
// draws.
func (m *consoleModel) detailLonger() bool {
	lay := m.layout()
	return m.placesFit() && lay.list.w > 0 && lay.detail.w > 0 &&
		m.nav.preview+m.paneRows(panePreview) < len(m.detailText(m.textWidth()))
}

// hints is the last row: the keys that work now and their verbs, from the same
// bindings the keys are matched against, so they cannot drift (§5.4); those that
// do not fit go, from the end (spec 0086 row 10).
func (m *consoleModel) hints() string {
	km := m.keys()
	var out []string
	say := func(keys, what string) { out = append(out, m.keyHint(keys, what)) }
	bind := func(b binding, what string) { say(b.hint(), what) }
	switch r, a, s := m.run, m.acting, m.settingUp; {
	case m.nav.input != inputNone && !m.nav.help:
		say("enter", map[inputKind]string{inputFilter: "keep it", inputSearch: "find", inputJump: "go"}[m.nav.input])
		say("esc", "cancel")
	case r != nil && (r.asking || a == nil && m.runShown()):
		// The panel's buttons, which its keys press, and z where it
		// rolls back, which a short panel may cut.
		for _, b := range m.runBox().buttons {
			say(strings.TrimSpace(b.key), strings.TrimSpace(strings.ToLower(b.label)))
		}
		if v, ok := m.rollbackTo(); ok && !r.asking {
			say("z", "roll back to "+v)
		}
	case a != nil && a.stage == actMenu:
		// j and k are letters of the filter here: only the arrows move.
		say(km.move.hint(), "row")
		say("enter", "do it")
		say("tab", "copy the command")
		say("esc", "back")
	case a != nil && a.stage == actTyping:
		say("enter", "review")
		say("esc", "cancel")
	case a != nil && m.launching():
		return "  " + m.palette.Secondary("starting"+m.g().more)
	case a != nil:
		if m.reviewLit() >= 0 {
			say(km.focus.hint(), "button")
			say("enter", "press")
		}
		say(km.move.hint(), "scroll")
		say("esc", "cancel")
	case s != nil && s.inForm:
		say("enter", "next")
		say("shift+tab", "the one before")
		say("esc", "the kinds of setup")
		bind(km.palette, "commands")
		say("ctrl+c", "quit")
	case m.focused() == paneRail:
		bind(km.move, "place")
		say("enter", "open")
		if m.selected != "" && m.severalScopes() {
			say("esc", "all installations")
		} else if !m.placesFit() {
			say("esc", "close")
		}
		bind(km.palette, "commands")
		bind(km.help, "keys")
	case s != nil:
		say(km.focus.hint(), "kind")
		say("enter", "start")
		if len(m.entries) > 0 {
			say("esc", "leave it")
		}
		bind(km.palette, "commands")
		bind(km.help, "keys")
		bind(km.quit, "quit")
	case m.empty():
		bind(km.quit, "quit")
		bind(km.help, "keys")
	case m.focused() == panePreview:
		say(km.focus.hint(), "button")
		say("enter", "press")
		bind(km.move, "scroll")
		say("esc", "back to the list")
		if m.nav.search != "" {
			bind(km.next, "match")
		}
		m.hintsNow(say)
		bind(km.filter, "find")
		bind(km.palette, "commands")
		bind(km.help, "keys")
	default:
		bind(km.focus, "column")
		if m.litButton() == 0 {
			say("enter", "press")
		} else {
			bind(km.move, "row")
			if m.opens() {
				say("enter", "buttons")
			}
		}
		m.hintsNow(say)
		if m.detailLonger() {
			bind(km.scroll, "scroll the detail")
		}
		if m.nav.view == viewActivity {
			bind(km.tabs, "filter")
		}
		bind(km.filter, "find")
		bind(km.palette, "commands")
		bind(km.help, "keys")
	}
	width := m.layout().keys.w
	if m.focused() == paneRail && !m.placesFit() {
		width = placesW
	}
	line := "  " + strings.Join(out, "   ")
	for len(out) > 1 && ui.Width(line) > width-1 {
		out = out[:len(out)-1]
		line = "  " + strings.Join(out, "   ")
	}
	return line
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

// freshness is what a read says at its title's right, then keys: nothing of when a
// polled read on schedule was read, as of when one late or failed was, and
// when a read made only on request was (§5.3).
func (m *consoleModel) freshness(o *observation, keys string) string {
	p, g := m.palette, m.g()
	var s string
	switch {
	case o.value == nil && o.err != nil:
		s = p.Warn("not read")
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
