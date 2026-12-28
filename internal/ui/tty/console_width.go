package tty

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// How wide the detail is where it is beside the list: one of three, chosen in Settings
// or gone through with w, and kept for the next run beside the theme.

// DetailWidth is the detail's width, as the operator chose it.
type DetailWidth string

// The widths; normal is the console's until one is chosen.
const (
	DetailNarrow DetailWidth = "narrow"
	DetailNormal DetailWidth = "normal"
	DetailWide   DetailWidth = "wide"
)

// DetailWidths are the widths, in the order they are offered and w goes through them.
var DetailWidths = []DetailWidth{DetailNarrow, DetailNormal, DetailWide}

// detailShare is what each takes of the columns beside the places: a percentage, and
// the least it is.
var detailShare = map[DetailWidth]struct{ percent, least int }{
	DetailNarrow: {32, 44},
	DetailNormal: {45, 56},
	DetailWide:   {60, 56},
}

var detailDoes = map[DetailWidth]string{
	DetailNarrow: "more room for the list",
	DetailNormal: "a little less than the list",
	DetailWide:   "more room for the detail",
}

// detailKey is the Detail width's row in Settings.
const detailKey = "detail"

// beside is how much of w the detail takes beside the list.
func (m *consoleModel) beside(w int) int {
	share := detailShare[m.detailW]
	return max(share.least, w*share.percent/100)
}

// startWidth starts the console at the width load reads, and at normal where none was
// chosen or what is kept is none, which is said unless something is already.
func (m *consoleModel) startWidth(load func() (DetailWidth, error)) {
	m.detailW = DetailNormal
	if load == nil {
		return
	}
	switch kept, err := load(); {
	case err != nil && m.notice == "":
		m.notice = "can't read the saved detail width: " + oneLine(err.Error())
	case err == nil && slices.Contains(DetailWidths, kept):
		m.detailW = kept
	}
}

const widthWord = "detail: "

type widthSavedMsg struct {
	width DetailWidth
	n     int64
	err   error
}

// useWidth draws the detail at width at once, and keeps it off the update loop. The
// screen shows what it did, so only where it does not is anything said: a line above
// the list would move every row.
func (m *consoleModel) useWidth(width DetailWidth) tea.Cmd {
	m.detailW = width
	n := m.widths.n.Add(1)
	m.outcome, m.outcomeOK = "", true
	if m.width < threeWide {
		m.outcome = fmt.Sprintf("%s%s, seen from %d columns", widthWord, width, threeWide)
	}
	if m.saveWidth == nil {
		m.outcome, m.outcomeOK = fmt.Sprintf("%s%s for this session only", widthWord, width), false
		return nil
	}
	save := m.saveWidth
	return func() tea.Msg {
		if done, err := m.keep(&m.widths, n, func() error { return save(width) }); done {
			return widthSavedMsg{width: width, n: n, err: err}
		}
		return nil
	}
}

// nextWidth is w: the width after the one there is.
func (m *consoleModel) nextWidth() tea.Cmd {
	at := slices.Index(DetailWidths, m.detailW)
	return m.useWidth(DetailWidths[(at+1)%len(DetailWidths)])
}

// widthSaved says a width was not kept, unless something done since has its own to say.
func (m *consoleModel) widthSaved(msg widthSavedMsg) {
	if msg.err == nil || m.widths.n.Load() != msg.n || m.outcome != "" && !strings.HasPrefix(m.outcome, widthWord) {
		return
	}
	m.outcome = fmt.Sprintf("%s%s for this session only: %s", widthWord, msg.width, oneLine(msg.err.Error()))
	m.outcomeOK = false
}

// widthRow is the Detail width in Settings.
func (m *consoleModel) widthRow() row {
	p, note := m.palette, ""
	if m.width < threeWide {
		note = fmt.Sprintf("from %d columns", threeWide)
	}
	return row{key: detailKey, label: "Detail width", level: levelIdle, cells: []string{p.Text("Detail width"), p.Text(string(m.detailW)), p.Secondary(note)}}
}

func (m *consoleModel) widthLines() []string {
	p := m.palette
	lines := []string{p.Secondary("How wide this column is beside the list."), ""}
	for _, w := range DetailWidths {
		lines = append(lines, m.fact(capital(string(w)), p.Text(detailDoes[w])))
	}
	says := "w goes through them from any place. The one chosen is kept for the next run."
	if m.width < threeWide {
		says = fmt.Sprintf("Under %d columns it is under the list instead. ", threeWide) + says
	}
	return append(lines, "", p.Secondary(says))
}

func (m *consoleModel) widthButtons() []button {
	var out []button
	for _, w := range DetailWidths {
		label := capital(string(w))
		if w == m.detailW {
			label += ", in use"
		}
		out = append(out, button{label: label, press: func() tea.Cmd { return m.useWidth(w) }})
	}
	return out
}
