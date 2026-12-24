package tty

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// Nothing floats (spec 0086 rows 13 to 15, 21): what used to be drawn over the
// console is drawn in its columns, one thing at a time. A column it keeps out of
// reach is drawn as bars.

// sceneKind is what the list and the detail hold in place of the place's own.
type sceneKind int

const (
	sceneNone sceneKind = iota
	// sceneCommands is ctrl+p's: the commands, and what the chosen one does.
	sceneCommands
	// sceneReview is a command's plan and what it costs.
	sceneReview
	// sceneField is a restore's: the installation's id, typed.
	sceneField
	// sceneQuit is q's question while a command runs.
	sceneQuit
	// sceneKeys is ?'s.
	sceneKeys
	// sceneLog is a log over the list and the detail together.
	sceneLog
)

func (m *consoleModel) scene() sceneKind {
	a := m.held()
	switch {
	case m.run != nil && m.run.asking:
		return sceneQuit
	case m.nav.log != nil:
		return sceneLog
	case a != nil && a.stage == actMenu:
		return sceneCommands
	case a != nil && a.stage == actTyping:
		return sceneField
	case a != nil && (a.stage != actChecking || !a.review.Action.Direct):
		// A command with no review has none to draw while it starts.
		return sceneReview
	case m.nav.help:
		return sceneKeys
	}
	return sceneNone
}

// asks says the scene is a question: its detail holds the keys, and its buttons
// answer the pointer (row 15).
func (s sceneKind) asks() bool { return s == sceneReview || s == sceneField || s == sceneQuit }

// barred says which columns a scene keeps out of reach.
func (m *consoleModel) barred() (places, list, detail bool) {
	switch m.scene() {
	case sceneCommands, sceneReview:
		return true, false, false
	case sceneLog:
		// The dry run's, read before the review is answered.
		return m.held() != nil, false, false
	case sceneField, sceneQuit:
		return true, true, false
	case sceneKeys:
		return true, false, true
	}
	return false, false, false
}

// barLines are a column's lines as bars, on its own ground.
func (m *consoleModel) barLines(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = m.palette.Shade(stripped(l))
	}
	return out
}

// quitDetail asks whether to quit while a command runs (spec 0085 row 19).
func (m *consoleModel) quitDetail() (title, right string, lines []string) {
	r, p := m.run, m.palette
	return "Quit while it runs?", "", []string{
		p.Text(actionTitle(clean(r.action.Label)) + " is running in " + clean(r.where()) + "."),
		"",
		p.Secondary("Left running, it goes on without this console, and Activity shows how it ended."),
	}
}

func (m *consoleModel) quitButtons() []button {
	r := m.run
	return []button{
		{label: "Wait for it", press: func() tea.Cmd {
			// The console stays, on the run, until it ends; q then quits at
			// once (spec 0085 row 59). What it was asked over is closed.
			r.asking = false
			m.closeAct()
			m.nav.help = false
			return m.openRun()
		}},
		{label: "Leave it running", key: "q", press: func() tea.Cmd { return tea.Quit }},
	}
}

// askKey is a key while a question holds them: along its buttons, to press one,
// or one of theirs.
func (m *consoleModel) askKey(k string) (tea.Cmd, bool) {
	bs, at := m.buttons(), m.litButton()
	switch k {
	case "tab", "right", "shift+tab", "left":
		if at < 0 && m.scene() == sceneField {
			// Nothing typed lights nothing, and its Cancel is still reached.
			at = m.buttonAt()
		}
		if at < 0 {
			return nil, true
		}
		step := 1
		if k == "shift+tab" || k == "left" {
			step = len(bs) - 1
		}
		*m.lightAt() = (at + step) % len(bs)
		return nil, true
	case "up":
		return nil, m.buttonRow(-1)
	case "down":
		return nil, m.buttonRow(1)
	case "enter":
		if at < 0 || !m.fits() {
			return nil, true
		}
		return bs[at].press(), true
	}
	for _, b := range bs {
		if b.key == k || b.unlit != "" && b.unlit == k {
			return b.press(), true
		}
	}
	return nil, false
}

// lightAt is where the light is among the buttons drawn: a question's own, so the
// place's is as it was once the question closes.
func (m *consoleModel) lightAt() *int {
	switch m.scene() {
	case sceneReview, sceneField:
		return &m.acting.button
	case sceneQuit:
		return &m.run.button
	}
	return &m.nav.button
}

// textAt is how far the detail drawn is scrolled, or the log over it.
func (m *consoleModel) textAt() *int {
	switch m.scene() {
	case sceneCommands, sceneReview, sceneField:
		return &m.acting.text
	case sceneLog:
		return &m.nav.log.scroll
	}
	return &m.nav.preview
}

// helpKey is a key while the keys are shown: typing finds one, the arrows scroll,
// esc goes back (row 14).
func (m *consoleModel) helpKey(k string) tea.Cmd {
	n := &m.nav
	page := max(1, m.height/2)
	switch k {
	case "ctrl+c":
		return m.quit()
	case "esc":
		n.help, n.typed = false, ""
	case "up":
		n.helpAt--
	case "down":
		n.helpAt++
	case "pgup":
		n.helpAt -= page
	case "pgdown":
		n.helpAt += page
	case "ctrl+u":
		n.helpAt -= max(1, page/2)
	case "ctrl+d":
		n.helpAt += max(1, page/2)
	case "?":
		if n.typed == "" {
			n.help = false
		}
	default:
		if typed, ok := typeInto(n.typed, k); ok {
			n.typed, n.helpAt = typed, 0
		}
	}
	return nil
}

// typeInto is text with key k typed into it, or its last rune taken off.
func typeInto(text, k string) (string, bool) {
	r := []rune(k)
	switch {
	case k == "backspace":
		if t := []rune(text); len(t) > 0 {
			text = string(t[:len(t)-1])
		}
	case k == "space":
		text += " "
	case len(r) == 1 && r[0] >= 0x20:
		text += k
	default:
		return text, false
	}
	return text, true
}

// keyBlock is one group of the keys: its name, and a line for each.
type keyBlock []string

// keyBlocks are the keys in their groups, found by name or by what each does,
// then every symbol beside its ASCII form, and the mouse.
func (m *consoleModel) keyBlocks() []keyBlock {
	p := m.palette
	find := strings.ToLower(m.nav.typed)
	var out []keyBlock
	for _, grp := range m.helpGroups() {
		b := keyBlock{p.Bold(grp.name)}
		for _, k := range grp.bindings {
			h := k.Help()
			// Found by every key it answers to, as Home is under g G.
			said := strings.ToLower(h.Key + " " + strings.Join(k.Keys(), " ") + " " + h.Desc)
			if k.Enabled() && (find == "" || strings.Contains(said, find)) {
				b = append(b, p.Accent(fmt.Sprintf("%-13s", h.Key))+" "+p.Text(h.Desc))
			}
		}
		if len(b) > 1 {
			out = append(out, b)
		}
	}
	if find != "" {
		return out
	}
	sym, ascii := p.Symbols, theme.ASCIIConsoleSymbols
	marks := keyBlock{p.Bold("Symbols")}
	for _, s := range []struct{ u, a, what string }{
		{sym.OK, ascii.OK, "healthy, done"}, {sym.Fail, ascii.Fail, "failed"}, {sym.Warn, ascii.Warn, "needs a look"},
		{sym.Update, ascii.Update, "update ready"}, {p.Spinner[2%len(p.Spinner)], "|", "running"},
		{sym.Pending, ascii.Pending, "pending, stopped"}, {sym.Skipped, ascii.Skipped, "skipped"},
		{sym.Compensated, ascii.Compensated, "rolled back"}, {sym.Up, ascii.Up, "a service that is up"},
		{sym.Down, ascii.Down, "one that is not"}, {"?", "?", "not known yet, or not read"},
	} {
		if p.Unicode {
			marks = append(marks, s.u+"  "+p.Secondary(s.a)+"  "+p.Text(s.what))
		} else {
			marks = append(marks, s.a+"  "+p.Text(s.what))
		}
	}
	return append(out, marks, keyBlock{p.Bold("Mouse"),
		p.Text("a click opens or presses"), p.Text("the wheel scrolls"), p.Text("shift+drag selects text")})
}

// keyLines are the keys in two columns of groups, or in one where two do not fit.
func (m *consoleModel) keyLines(width int) []string {
	blocks := m.keyBlocks()
	total := 0
	for _, b := range blocks {
		total += len(b) + 1
	}
	half := (width - 4) / 2
	var left, right []string
	for _, b := range blocks {
		side := &left
		if half >= 34 && len(left) > 0 && 2*len(left)+len(b) > total {
			side = &right
		}
		if len(right) > 0 {
			side = &right
		}
		if len(*side) > 0 {
			*side = append(*side, "")
		}
		*side = append(*side, b...)
	}
	if len(right) == 0 {
		return left
	}
	out := make([]string, max(len(left), len(right)))
	for i := range out {
		if i < len(left) {
			out[i] = ui.Truncate(left[i], half, m.g().more)
		}
		if i < len(right) {
			out[i] += strings.Repeat(" ", half+2-ui.Width(out[i])) + right[i]
		}
	}
	return out
}

// scrolled is lines from at, height rows of them, at held to what there is.
func scrolled(lines []string, at *int, height int) []string {
	*at = max(0, min(*at, len(lines)-height))
	return lines[*at:min(len(lines), *at+max(0, height))]
}
