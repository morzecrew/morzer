package tty

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ui"
)

// What is typed is typed in its row (spec 0087 §5.6): a value of Config's, or a
// question of the setup's, opens where it stands. The row grows into a block with the
// field, what it takes and its buttons, and the rows after it move down.

// openRow is a row opened, as it is drawn.
type openRow struct {
	key, name string
	// field is what is typed and at the cursor in it, where it is typed; else value
	// stands in its place.
	typed bool
	field string
	at    int
	value string
	// right is said at the row's end: the value it has now.
	right string
	// says is under it: what it takes, or what is wrong with what was typed.
	says    string
	wrong   bool
	buttons []button
	lit     int
}

// rowOpen is the row open, if one is.
func (m *consoleModel) rowOpen() (openRow, bool) {
	switch {
	case m.scene() == sceneValue:
		return m.openValueRow()
	case m.answering():
		return m.openQuestionRow()
	}
	return openRow{}, false
}

// inRow says the buttons of the place are in the list, not in the detail: a question of
// the setup's always, and a value's while it is open.
func (m *consoleModel) inRow() bool {
	s := m.scene()
	return s == sceneValue || s == sceneNone && m.nav.view == viewSetup
}

// rowBlock is an open row's lines, width wide, and the line and the columns each of its
// buttons takes.
type rowBlock struct {
	key   string
	lines []string
	spans [][3]int
}

// fieldMax is a field's width at the most, and fieldMin the least it is drawn with;
// saysMax is how many lines what is said under it takes.
const (
	fieldMax = 58
	fieldMin = 16
	saysMax  = 2
)

// block is the open row among rows, laid out in the columns of their table.
func (m *consoleModel) block(rows []row, width int) (rowBlock, bool) {
	o, ok := m.rowOpen()
	if !ok || !slices.ContainsFunc(rows, func(r row) bool { return r.key == o.key }) {
		return rowBlock{}, false
	}
	p, g := m.palette, m.g()
	cols, _, _ := m.viewColumns()
	widths := m.columnWidths(cols, rows, width)
	// at is where the values start, and room what is left of the row from there.
	at := 5 + widths[0] + 2
	room := max(fieldMin, width-at-2)
	line := func(from int, text string) string {
		return strings.Repeat(" ", from) + text
	}
	first := line(5, p.Bold(ui.Truncate(clean(o.name), widths[0], g.more)))
	first += strings.Repeat(" ", max(0, at-1-ui.Width(first)))
	switch {
	case o.typed:
		field := min(room, fieldMax)
		if o.right != "" {
			field = max(fieldMin, min(field, room-ui.Width(o.right)-3))
		}
		first += m.inputLine(o.field, o.at, field)
	default:
		first += " " + p.Text(ui.Truncate(o.value, room, g.more))
	}
	out := rowBlock{key: o.key, lines: []string{m.sides(first, p.Text(o.right), width)}}
	says := clean(o.says)
	if o.wrong {
		says = p.Symbols.Fail + " " + says
	}
	said := ui.Wrap(says, room)
	if len(said) > saysMax && !o.wrong {
		// The detail has it whole; the buttons stay near.
		said = append(said[:saysMax-1], ui.Truncate(strings.Join(said[saysMax-1:], " "), room, g.more))
	}
	for _, l := range said {
		out.lines = append(out.lines, line(at, p.Text(l)))
	}
	bs := m.lit(o.buttons, o.lit)
	for i := range bs {
		bs[i].inRow = true
	}
	grid, spans := m.buttonGrid(bs, room+1, false)
	if len(grid) > 1 && len(grid) < 4 && m.roomy() {
		grid, spans = m.buttonGrid(bs, room+1, true)
	}
	if len(grid) > 0 {
		out.lines = append(out.lines, "")
		for _, s := range spans {
			out.spans = append(out.spans, [3]int{len(out.lines) + s[0], at - 1 + s[1], at - 1 + s[2]})
		}
		for _, l := range grid {
			out.lines = append(out.lines, line(at-1, l))
		}
	}
	out.lines = append(out.lines, "")
	for i, l := range out.lines {
		l = m.fit([]string{l}, width, 1)[0]
		if !p.Colour {
			mark := p.Symbols.Bar
			if !p.Unicode {
				mark = g.v
			}
			l = mark + strings.TrimPrefix(l, " ")
		}
		out.lines[i] = paint(l, p.Selected())
	}
	return out, true
}

// inputLine is a field width wide on a ground of its own, the cursor on its rune at, none
// at -1: the end of a text too long for it, or what is around the cursor.
func (m *consoleModel) inputLine(text string, at, width int) string {
	return m.fieldOn(text, at, width, func(s string) string {
		p := m.palette
		if p.Field() == nil {
			return "[" + p.Text(s) + "]"
		}
		return paint(" "+p.Text(s)+" ", p.Field())
	})
}

// drawnRows are a list's rows as they are drawn: the open one's block takes as many as
// it has lines, which the cursor steps over.
func (m *consoleModel) drawnRows(id int) []row {
	rows := m.listRows(id)
	b, ok := m.block(rows, m.layout().list.w)
	if !ok {
		return rows
	}
	i := slices.IndexFunc(rows, func(r row) bool { return r.key == b.key })
	rows = slices.Clone(rows)
	rows[i].line = 1
	for n := range b.lines[1:] {
		rows = slices.Insert(rows, i+1+n, row{blank: true, line: n + 2})
	}
	return rows
}

// editing is a value of Config's opened in its row (row 20).
type editing struct {
	key    string
	input  textinput.Model
	button int
	// other is the editor typed, not picked.
	other bool
	// why is what is wrong with the last value typed, as its dry run said.
	why string
}

// edited is the value open in its row: one that went from Config closes with it. So is
// Settings' editor.
func (m *consoleModel) edited() (configValue, bool) {
	e := m.nav.edit
	if e != nil && e.key == editorKey && m.nav.view == viewMorzer {
		return m.editorValue(), true
	}
	if e == nil || m.nav.view != viewConfig {
		return configValue{}, false
	}
	values := m.configValues()
	i := slices.IndexFunc(values, func(v configValue) bool { return v.key == e.key })
	if i < 0 || !m.canChange(values[i]) {
		return configValue{}, false
	}
	return values[i], true
}

// canChange says the console can change v: not one that is only recorded, one of many
// lines, which an editor changes, nor one that decides whom this machine trusts.
func (m *consoleModel) canChange(v configValue) bool {
	return m.act.Review != nil && m.act.Run != nil && !v.stale() && !v.waits() && !v.trust &&
		v.typ != domain.ParamText && domain.LineCount(v.value) < 2
}

// noChoice is the empty value where it is one of a fixed set.
const noChoice = "none"

// choices are the values of a fixed set, and none where the value is typed (row 21).
func (v configValue) choices() []string {
	switch v.typ {
	case domain.ParamBool:
		return []string{"false", "true"}
	case domain.ParamEnum:
		return v.values
	}
	return nil
}

// openValue opens a value in its row, the light on Review, or on the first choice that
// is not the one in use.
func (m *consoleModel) openValue(v configValue) tea.Cmd {
	if !m.canChange(v) || m.oneAtATime() {
		return nil
	}
	e := &editing{key: v.key}
	if set := v.choices(); len(set) > 0 {
		e.button = max(0, slices.IndexFunc(set, func(s string) bool { return s != v.value }))
	} else {
		e.input = textinput.New()
		e.input.SetValue(v.value)
		e.input.CursorEnd()
		e.input.Focus()
	}
	m.nav.edit, m.nav.focus = e, paneTable
	m.goRow(int(viewConfig), v.key)
	return nil
}

// valueButtons are the open value's: a choice each, or Review and Cancel.
func (m *consoleModel) valueButtons() []button {
	v, ok := m.edited()
	if !ok || m.held() != nil {
		// Its dry run is read: there is nothing to press but esc.
		return nil
	}
	if v.key == editorKey && m.nav.view == viewMorzer {
		return m.editorChoices(v)
	}
	shut := func() tea.Cmd { m.nav.edit = nil; return nil }
	change := func(value string) func() tea.Cmd {
		return func() tea.Cmd {
			if value == v.value && v.set {
				return shut()
			}
			return m.reviewChange(m.selected, ConfigChange{Name: v.name, Value: value, Old: v.value, Type: v.typ, Services: v.services})
		}
	}
	var out []button
	for _, c := range v.choices() {
		b := button{label: stripped(m.shortValue(c, v.typ)), press: change(c)}
		if c == "" {
			b.label = noChoice
		}
		if v.typ == domain.ParamBool {
			b.label = capital(b.label)
		}
		if c == v.value {
			// Pressed, it changes nothing: the row closes.
			b.label, b.press = b.label+", in use", shut
		}
		out = append(out, b)
	}
	if len(out) > 0 {
		return out
	}
	return []button{
		{label: "Review", key: "enter", press: change(m.nav.edit.input.Value())},
		{label: "Cancel", key: "esc", press: shut},
	}
}

// openValueRow is the value open, as its row draws it.
func (m *consoleModel) openValueRow() (openRow, bool) {
	v, ok := m.edited()
	if !ok {
		return openRow{}, false
	}
	e := m.nav.edit
	now := stripped(m.shortValue(v.value, v.typ))
	o := openRow{key: v.key, name: v.name, typed: len(v.choices()) == 0, value: now, right: stripped(m.setHere(v)),
		says: v.takes(), buttons: m.valueButtons(), lit: m.litButton()}
	if o.typed {
		o.field, o.at = e.input.Value(), e.input.Position()
		o.right = "now " + ui.Truncate(now, 14, m.g().more)
	} else if v.description != "" {
		o.says = oneLine(v.description)
	}
	if m.nav.view == viewMorzer {
		if o.says = "a command, as code --wait"; !o.typed {
			_, from := m.editorNow()
			o.right, o.says = from, "opens values of many lines"
		}
	}
	switch {
	case m.held() != nil:
		o.at, o.says = -1, "reading what it would do"+m.g().more
	case e.why != "":
		o.says, o.wrong = e.why, true
	}
	return o, true
}

// valueKey is a key while a value is open: along its buttons, to press the lit one, or
// esc, which stops its dry run first.
func (m *consoleModel) valueKey(k string) tea.Cmd {
	switch {
	case k == "ctrl+c":
		return m.quit()
	case m.held() != nil:
		if k == "esc" {
			m.closeAct()
		}
		return nil
	case k == "esc":
		m.nav.edit = nil
		return nil
	case k == "pgdown", k == "pgup":
		// Beside it, what does not fit.
		m.scrollPreview(map[string]int{"pgdown": 1, "pgup": -1}[k])
		return nil
	}
	cmd, _ := m.askKey(k)
	return cmd
}

// valueType is a key or a paste in the open value's field.
func (m *consoleModel) valueType(msg tea.Msg) tea.Cmd {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k := k.String(); k {
		case "enter", "esc", "tab", "shift+tab", "up", "down", "pgup", "pgdown", "ctrl+c":
			return m.key(k)
		}
	}
	e := m.nav.edit
	was := e.input.Value()
	in, cmd := e.input.Update(msg)
	if e.input = in; in.Value() != was {
		e.why = ""
	}
	return cmd
}

// reviewChange reviews `config set` or `config unset` of one value of product's by its
// own dry run (row 24). The CLI makes the command and reads what the value was.
func (m *consoleModel) reviewChange(product string, c ConfigChange) tea.Cmd {
	if m.act.Review == nil || m.oneAtATime() {
		return nil
	}
	label := "change " + c.Name
	if c.Unset {
		label = "reset " + c.Name
	}
	m.closeAct()
	m.actGen++
	m.acting = &acting{product: product, gen: m.actGen, read: true, stop: func() {}}
	m.acting.from, m.acting.on = m.here()
	return m.reviewAction(ConsoleAction{Label: label, Change: &c})
}

// refused takes a change's dry run that did not pass back to its row, open still, with
// why: the value is there to be mended.
func (m *consoleModel) refused(review ConsoleReview, err error) bool {
	if m.scene() != sceneValue || err == nil && review.Passed {
		return false
	}
	why := ""
	c := m.acting.review.Action.Change
	var de *domain.Error
	switch {
	case errors.As(err, &de) && de.Hint != "":
		why = de.Message + ". " + capital(de.Hint)
	case err != nil:
		why = err.Error()
	default:
		var parts []string
		for l := range strings.SplitSeq(refusal(review.Plan), "\n") {
			l = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(l, "error:"), "hint:"))
			if l != "" {
				parts = append(parts, l)
			}
		}
		why = strings.Join(parts, ". ")
		if len(parts) > 0 && parts[0] == fmt.Sprintf("parameter %q", c.Name) {
			// The command names no value it refused, since its error can leave
			// the machine: here it is the one just typed.
			why = c.Value + " is not " + configValue{typ: c.Type}.takes()
		}
	}
	m.nav.edit.why = clean(oneLine(why))
	m.closeAct()
	return true
}

// blockAt is the open row's block as the list in r draws it, and the screen's row its
// first line is on.
func (m *consoleModel) blockAt(r rect) (b rowBlock, first int, ok bool) {
	id := m.listID()
	if b, ok = m.block(m.listRows(id), r.w); !ok {
		return b, 0, false
	}
	rows := m.drawnRows(id)
	at := slices.IndexFunc(rows, func(row row) bool { return row.line == 1 })
	return b, m.listFrom(r) + at - m.drawnOffset(id, rows, m.paneRows(paneTable)), true
}

// blockClick presses the open row's button drawn at x, y, and says whether that is on
// the row's block.
func (m *consoleModel) blockClick(r rect, x, y int) (tea.Cmd, bool) {
	b, first, ok := m.blockAt(r)
	if !ok {
		return nil, false
	}
	// What is past the list's end is not drawn, and not there to press.
	if from := m.listFrom(r); y < from || y >= from+m.paneRows(paneTable) {
		return nil, false
	}
	bs := m.buttons()
	for i, s := range b.spans {
		if y == first+s[0] && x >= r.x+s[1] && x < r.x+s[2] && i < len(bs) {
			*m.lightAt() = i
			return bs[i].press(), true
		}
	}
	return nil, y >= first && y < first+len(b.lines)
}
