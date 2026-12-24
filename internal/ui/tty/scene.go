package tty

import (
	tea "charm.land/bubbletea/v2"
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
	// sceneValue is a value of Config's, open in its row.
	sceneValue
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
	case a != nil && a.stage == actReviewing && a.review.Action.Change != nil && m.valueOpen():
		// Its dry run is read in its row: what it refuses is said there.
		return sceneValue
	case a != nil && (a.stage != actChecking || !a.review.Action.Direct):
		// A command with no review has none to draw while it starts.
		return sceneReview
	case m.nav.help:
		return sceneKeys
	case m.valueOpen():
		return sceneValue
	}
	return sceneNone
}

// valueOpen says a value of Config's is open in its row.
func (m *consoleModel) valueOpen() bool {
	_, ok := m.edited()
	return ok
}

// asks says the scene is a question: its detail holds the keys, and its buttons
// answer the pointer (row 15).
func (s sceneKind) asks() bool { return s == sceneReview || s == sceneField || s == sceneQuit }

// barred says which columns a scene keeps out of reach.
func (m *consoleModel) barred() (places, list, detail bool) {
	switch m.scene() {
	case sceneCommands, sceneReview, sceneKeys, sceneValue:
		return true, false, false
	case sceneLog:
		// The dry run's, read before the review is answered.
		return m.held() != nil, false, false
	case sceneField, sceneQuit:
		return true, true, false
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
	case sceneValue:
		return &m.nav.edit.button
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

// scrolled is lines from at, height rows of them, at held to what there is.
func scrolled(lines []string, at *int, height int) []string {
	*at = max(0, min(*at, len(lines)-height))
	return lines[*at:min(len(lines), *at+max(0, height))]
}
