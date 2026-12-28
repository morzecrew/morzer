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
	h, v, crumb, more, none, arrow, dot string
}

var (
	unicodeGlyphs = glyphs{"─", "│", "›", "…", "—", "→", "·"}
	asciiGlyphs   = glyphs{"-", "|", ">", "~", "-", "->", "-"}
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
	content, cursor := m.typedAt(m.content())
	v := tea.NewView(content)
	v.Cursor = cursor
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	if m.scene().asks() {
		// A question's buttons answer the pointer over them.
		v.MouseMode = tea.MouseModeAllMotion
	} else {
		// Nothing says where the pointer goes until the next question.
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

// caret marks in a drawn line where what is typed goes: a sequence no terminal is
// sent, of no width, which clean takes out of anything the console did not write.
const caret = "\x1b_caret\x1b\\"

// typedAt is content without its caret, and the terminal's own cursor there: a
// blinking bar, none where nothing is typed (spec 0087 row 8).
func (m *consoleModel) typedAt(content string) (string, *tea.Cursor) {
	before, after, ok := strings.Cut(content, caret)
	if !ok {
		return content, nil
	}
	line := before[strings.LastIndexByte(before, '\n')+1:]
	c := tea.NewCursor(ansi.StringWidth(line), strings.Count(before, "\n"))
	c.Shape, c.Blink, c.Color = tea.CursorBar, true, m.palette.AccentColor()
	return before + strings.ReplaceAll(after, caret, ""), c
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
	return strings.Join(m.columns(), "\n")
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
	switch kind, ok := m.kindOf(o); {
	case ok && onRequest(kind):
		return 0
	case ok && kind == panelStatus:
		return consoleTick
	}
	return consoleSlow
}

// kindOf is what o is a read of, where it is of an installation.
func (m *consoleModel) kindOf(o *observation) (panelKind, bool) {
	for k, p := range m.panels {
		if p == o {
			return k.panel, true
		}
	}
	return 0, false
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

// hintsNow are the keys that work because of what is on the screen: a read that
// failed.
func (m *consoleModel) hintsNow(say func(keys, what string)) {
	if m.failure() != "" {
		say("r", "read again")
	}
}

// detailLonger says the detail beside or under the list has text below what it
// draws.
func (m *consoleModel) detailLonger() bool {
	lay := m.layout()
	// Without the places, Enter opens the whole detail, but on a command.
	return (m.placesFit() || m.scene() == sceneCommands) && lay.list.w > 0 && lay.detail.w > 0 &&
		*m.textAt() < m.drawDetail(lay.detail).last
}

// hints is the last row: the keys that work now and their verbs, from the same
// bindings the keys are matched against, so they cannot drift (§5.4); those that
// do not fit go, from the end (spec 0086 row 10).
func (m *consoleModel) hints() string {
	km := m.keys()
	var out []string
	say := func(keys, what string) { out = append(out, m.keyHint(keys, what)) }
	bind := func(b binding, what string) { say(b.hint(), what) }
	// With buttons in more than one row up and down go between them.
	rows := m.buttonsAcross() < len(m.buttons())
	question := func(esc string) {
		if m.litButton() >= 0 {
			keys := km.focus.hint()
			if rows {
				keys = km.move.hint() + " " + keys
			}
			say(keys, "button")
			say("enter", "press")
		}
		if esc != "" {
			say("esc", esc)
		}
	}
	switch a, scene := m.held(), m.scene(); {
	case m.nav.input != inputNone && (scene == sceneNone || scene == sceneLog):
		say("enter", map[inputKind]string{inputFilter: "keep it", inputSearch: "find", inputJump: "go"}[m.nav.input])
		say("esc", "cancel")
	case scene == sceneQuit:
		question("back")
	case scene == sceneLog:
		say(km.move.hint(), "scroll")
		bind(km.filter, "find")
		if m.nav.search != "" {
			bind(km.next, "match")
		}
		say("y", "copy it")
		if k := m.nav.log.kind; k == logService || k == logDoctor {
			say("r", "read it again")
		}
		say("esc", "back")
	case scene == sceneKeys:
		// A letter is typed here: only the arrows scroll.
		say(km.move.hint(), "scroll")
		say("esc", "back")
	case scene == sceneCommands:
		// j and k are letters of the filter here: only the arrows move.
		say(km.move.hint(), "row")
		back := "back"
		if a.command != "" {
			back = "all commands"
		}
		rows := m.paletteShown()
		if a.cursor >= len(rows) || a.gone {
			say("esc", back)
			break
		}
		r, what := rows[a.cursor], "open"
		switch {
		case r.kind == paletteOpen:
			what = "pick a " + paletteCommands[r.command].one
		case r.kind == paletteCopy:
			what = "copy it"
		case r.kind == paletteRun && a.actions[r.action].Direct:
			what = "run it"
		case r.kind == paletteRun, r.asks:
			what = "review it"
		}
		say("enter", what)
		say("esc", back)
		if m.detailLonger() {
			say("ctrl+d", "scroll")
		}
		if r.line != "" && r.kind != paletteCopy {
			say("tab", "copy the command")
		}
	case scene == sceneField:
		question("cancel")
	case scene == sceneValue:
		switch {
		case a != nil:
			say("esc", "stop reading")
		case m.typing():
			say("enter", map[bool]string{true: "review it", false: "press"}[m.litButton() == 0])
			say("tab", "button")
			say("esc", "cancel")
		default:
			question("cancel")
		}
		if a == nil && m.detailLonger() {
			say("PgDn", "scroll the detail")
		}
	case a != nil && m.launching():
		return "  " + m.palette.Secondary("starting"+m.g().more)
	case scene == sceneReview:
		question("")
		if m.layout().detail.w == 0 {
			// Too short for its buttons beside the plan.
			say("p", "the facts")
		}
		keys, what, more := km.move.hint(), "scroll the plan", m.planLonger()
		if m.layout().list.w == 0 {
			what, more = "scroll", m.drawDetail(m.layout().detail).last > 0
		}
		if rows {
			keys = "PgDn"
		}
		if more {
			say(keys, what)
		}
		say("esc", "cancel")
		if m.layout().list.w > 0 && m.detailLonger() {
			bind(km.scroll, "scroll the detail")
		}
	case m.typing():
		what := "next"
		if m.unanswered(m.question().key) == "" {
			what = "review it"
		}
		if m.litButton() >= 0 {
			say("enter", what)
		}
		say("shift+tab", "the one before")
		say("esc", "the questions")
		bind(km.palette, "commands")
		say("ctrl+c", "quit")
	case m.focused() == paneRail:
		bind(km.move, "place")
		say("enter", "open")
		if m.selected != "" {
			say("esc", "all installations")
		} else if !m.placesFit() {
			say("esc", "close")
		}
		bind(km.palette, "commands")
		bind(km.help, "keys")
	case m.empty():
		bind(km.quit, "quit")
		bind(km.help, "keys")
	case m.focused() == panePreview:
		question("")
		if m.drawDetail(m.layout().detail).last > 0 {
			if rows {
				bind(km.scroll, "scroll")
			} else {
				bind(km.move, "scroll")
			}
		}
		if m.nav.view == viewRun && m.run.ended {
			say("esc", "close")
		} else {
			say("esc", "back to the list")
		}
		if m.nav.search != "" {
			bind(km.next, "match")
		}
		m.hintsNow(say)
		if m.nav.view != viewRun {
			bind(km.filter, "find")
		}
		bind(km.palette, "commands")
		bind(km.help, "keys")
	default:
		bind(km.focus, "column")
		if m.litButton() == 0 {
			say("enter", "press")
		} else {
			bind(km.move, map[bool]string{true: "scroll", false: "row"}[m.nav.view == viewRun])
			if m.opens() {
				what := "buttons"
				if v, ok := m.chosenValue(); ok && m.canChange(v) || m.onEditor() {
					what = "change it"
				} else if m.nav.view == viewSetup {
					what = "answer it"
				}
				say("enter", what)
			}
		}
		m.hintsNow(say)
		if m.detailLonger() {
			bind(km.scroll, "scroll the detail")
		}
		if _, chip := m.filters(); chip != nil {
			bind(km.tabs, "filter")
		}
		if m.nav.view != viewRun {
			bind(km.filter, "find")
		}
		bind(km.palette, "commands")
		bind(km.help, "keys")
	}
	width := m.layout().keys.w
	if m.focused() == paneRail && !m.placesFit() {
		width = placesW
	}
	if a := m.held(); a == nil && m.scene() == sceneNone && m.nav.input == inputNone && !m.typing() && !m.empty() {
		// What works everywhere, in the corner where there is room for it.
		quit := m.keyHint(km.quit.hint(), "quit")
		ends := []string{m.keyHint(km.refresh.hint(), "refresh") + "   " + quit, quit}
		if m.failure() != "" {
			ends = ends[1:] // hintsNow says r
		}
		for _, end := range ends {
			for _, gap := range []string{"   ", "  "} {
				if l := "  " + strings.Join(out, gap); ui.Width(l)+ui.Width(end)+4 <= width {
					return m.sides(l, end, width)
				}
			}
		}
	}
	line := "  " + strings.Join(out, "   ")
	for len(out) > 1 && ui.Width(line) > width-1 {
		out = out[:len(out)-1]
		line = "  " + strings.Join(out, "   ")
	}
	return line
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

// justRead is how long a read made on request is said to be just made.
const justRead = 10 * time.Second

// freshness is what a read says at its title's right, then keys: nothing of when a
// polled read on schedule was read, as of when one late or failed was, and
// when a read made only on request was (§5.3), which also says that it is being
// made again, and for a moment that it just was: what it found may be the same.
func (m *consoleModel) freshness(o *observation, keys string) string {
	p, g := m.palette, m.g()
	var s string
	switch {
	case o.value == nil && o.err != nil:
		s = p.Warn("not read")
	case o.pending && m.cadence(o) == 0:
		what := "reading"
		if kind, _ := m.kindOf(o); kind == panelDoctor {
			what = "running"
		}
		s = p.Accent(m.spinner()) + " " + p.Text(what) + "  " + p.Secondary(clock(m.now().Sub(o.tried)))
	case o.value == nil && o.pending:
		s = p.Secondary("reading" + g.more)
	case o.value == nil:
		s = p.Secondary("not read")
	case o.err != nil:
		s = p.Warn("as of " + o.ok.Format("15:04:05") + " " + g.dot + " not current")
	case m.cadence(o) == 0:
		s = p.Secondary("read at " + o.ok.Format("15:04:05"))
		if m.now().Sub(o.ok) < justRead {
			s = p.Text("read at "+o.ok.Format("15:04:05")) + p.Secondary(", just now")
		}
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
