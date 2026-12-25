package tty

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ui"
)

// A value of many lines is edited in the operator's editor (spec 0087 row 27): the
// console gives it the terminal, on a file of the value alone, and what it saved is
// reviewed as any other change. Which editor is one of the console's own settings (row
// 28), a row of the Settings place.

// ConsoleEditor is the editor, as the CLI reads, keeps and runs it.
type ConsoleEditor struct {
	// Default is the one used where none is chosen, and From the variable that names
	// it, "" for the one `config edit` falls back to.
	Default, From string
	// Found are those the console offers, in its order, that this machine has.
	Found []string
	// Load reads the one chosen, "" where none is; Save keeps one, "" for none.
	Load func() (string, error)
	Save func(editor string) error
	// Check says why a command typed cannot be an editor.
	Check func(editor string) error
	// Open puts a parameter's value in a file of its own, for editor to open.
	Open func(ctx context.Context, product, name, editor string) (EditedFile, error)
}

// EditedFile is a parameter's value in a file, and the editor to give the terminal to.
type EditedFile struct {
	Path string
	// Was is the value put there, and Read what is there now, as the parameter takes
	// it.
	Was  string
	Edit HandOverCommand
	Read func() (string, error)
	// Remove takes the file away. A run of the command that reads it does, once it has
	// ended.
	Remove func()
}

// chosenEditor is the editor as this console has it.
type chosenEditor struct {
	ConsoleEditor
	// kept is the one chosen, "" for none, and err why what is kept is not used.
	kept, err string
	// out is a value being opened, or edited.
	out   bool
	saves keeper
}

// keeper counts a setting's choices, so that only the last is written, and once: a
// choice is written off the update loop, and a later one may be first.
type keeper struct {
	n     atomic.Int64
	saved int64
}

// keep writes the n-th choice of k with save, and says whether it was the one to write.
// One at a time: what they are kept in is one file.
func (m *consoleModel) keep(k *keeper, n int64, save func() error) (bool, error) {
	m.saving.Lock()
	defer m.saving.Unlock()
	if k.n.Load() != n || k.saved == n {
		return false, nil // a later choice keeps its own, or the way out kept this
	}
	k.saved = n
	return true, save()
}

type editorSavedMsg struct {
	n    int64
	said string
	err  error
}

type openedMsg struct {
	product string
	value   configValue
	file    EditedFile
	err     error
}

type editedMsg struct {
	openedMsg
	now string
}

// closed is what is in the file once its editor has ended.
func (msg openedMsg) closed(err error) tea.Msg {
	done := editedMsg{openedMsg: msg}
	if done.err = err; err == nil {
		done.now, done.err = msg.file.Read()
	}
	return done
}

// editorKey is the Editor's row in Settings.
const editorKey = "editor"

// startEditor reads the editor chosen before.
func (m *consoleModel) startEditor(e ConsoleEditor) {
	m.editor.ConsoleEditor = e
	if e.Load == nil {
		return
	}
	kept, err := e.Load()
	if m.editor.kept = kept; err != nil {
		m.editor.kept, m.editor.err = "", oneLine(err.Error())
	}
}

// editorNow is the editor a value is opened in, and where that is from.
func (m *consoleModel) editorNow() (editor, from string) {
	switch e := &m.editor; {
	case e.kept != "":
		return e.kept, "set here"
	case e.From != "":
		return e.Default, "from " + e.From
	default:
		return e.Default, "default"
	}
}

// editorName is the editor in a word: 'code' for 'code --wait'.
func (m *consoleModel) editorName() string {
	editor, _ := m.editorNow()
	name, _, _ := strings.Cut(editor, " ")
	return clean(name[strings.LastIndexAny(name, `/\`)+1:])
}

// canEdit says v is changed in an editor.
func (m *consoleModel) canEdit(v configValue) bool {
	return m.editor.Open != nil && m.act.Review != nil && m.act.Run != nil && v.typ == domain.ParamText &&
		!v.setting && !v.stale() && !v.waits()
}

// editButton opens v in the editor.
func (m *consoleModel) editButton(v configValue) button {
	label := "Choose an editor"
	press := func() tea.Cmd { return m.goEditor() }
	if name := m.editorName(); name != "" {
		label, press = "Edit in "+name, func() tea.Cmd { return m.editValue(v) }
	}
	_, going := m.going()
	return button{label: label, key: "e", faint: going || m.editor.out, press: press}
}

// goEditor shows the Editor's row, open.
func (m *consoleModel) goEditor() tea.Cmd {
	cmd := m.goTo(place{product: m.selected, view: viewMorzer})
	m.openEditor()
	return cmd
}

// editValue has v's file made, off the update loop, for the editor.
func (m *consoleModel) editValue(v configValue) tea.Cmd {
	if m.editor.out || m.oneAtATime() {
		return nil
	}
	m.editor.out = true
	open, ctx, product := m.editor.Open, m.ctx, m.selected
	editor, _ := m.editorNow()
	return func() tea.Msg {
		c, cancel := context.WithTimeout(ctx, consoleTimeout)
		defer cancel()
		file, err := open(c, product, v.name, editor)
		return openedMsg{product: product, value: v, file: file, err: err}
	}
}

// editorUpdate is the editor's messages: a choice kept, a file made and what became of
// it.
func (m *consoleModel) editorUpdate(msg tea.Msg) tea.Cmd {
	say := func(ok bool, said string) { m.outcome, m.outcomeOK = said, ok }
	switch msg := msg.(type) {
	case editorSavedMsg:
		if m.editor.saves.n.Load() != msg.n || !strings.HasPrefix(m.outcome, editorWord) {
			return nil
		}
		if msg.err != nil {
			say(false, msg.said+" for this session only: "+oneLine(msg.err.Error()))
			return nil
		}
		say(true, msg.said+", kept for the next run")
	case openedMsg:
		if msg.err != nil {
			m.editor.out = false
			say(false, oneLine(msg.err.Error()))
			return nil
		}
		m.handing.Store(true)
		return tea.Exec(msg.file.Edit, msg.closed)
	case editedMsg:
		if m.root != nil && m.root.Err() != nil {
			// As after any command given the terminal.
			m.signalled.Store(true)
		}
		m.handing.Store(false)
		m.editor.out = false
		v := msg.value
		switch {
		case msg.err != nil:
			say(false, oneLine(msg.err.Error()))
		case msg.now == msg.file.Was:
			say(true, v.name+" is as it was: nothing was changed")
		default:
			cmd := m.reviewChange(msg.product, ConfigChange{Name: v.name, Value: msg.now, Old: msg.file.Was, File: msg.file.Path,
				Type: v.typ, Services: v.services})
			if cmd != nil {
				m.acting.done = msg.file.Remove
				return cmd
			}
		}
		msg.file.Remove()
	}
	return nil
}

// editorValue is the editor as a value that is picked in its row, or with Other typed.
func (m *consoleModel) editorValue() configValue {
	now, _ := m.editorNow()
	v := configValue{key: editorKey, name: "Editor", value: now, typ: domain.ParamEnum, set: m.editor.kept != ""}
	if e := m.nav.edit; e != nil && e.other {
		v.typ = domain.ParamString
		return v
	}
	v.values = slices.Clone(m.editor.Found)
	for _, one := range []string{m.editor.Default, now} {
		if one != "" && !slices.Contains(v.values, one) {
			// The default, or one typed, that is none of those offered.
			v.values = append([]string{one}, v.values...)
		}
	}
	return v
}

// onEditor says the Editor's row is the one chosen.
func (m *consoleModel) onEditor() bool {
	if m.nav.view != viewMorzer {
		return false
	}
	r, ok := m.currentRow(int(viewMorzer))
	return ok && r.key == editorKey
}

// openEditor opens the Editor's row: a button for each there is, or a field where there
// is none.
func (m *consoleModel) openEditor() {
	e := &editing{key: editorKey}
	m.nav.edit, m.nav.focus = e, paneTable
	m.goRow(int(viewMorzer), editorKey)
	v := m.editorValue()
	if len(v.values) == 0 {
		m.typeEditor()
		return
	}
	if e.button = slices.IndexFunc(v.values, func(s string) bool { return s != v.value }); e.button < 0 {
		e.button = len(v.values) // Other
	}
}

// typeEditor turns the open row to a field, with the editor there is.
func (m *consoleModel) typeEditor() {
	now, _ := m.editorNow()
	in := textinput.New()
	in.SetValue(now)
	in.CursorEnd()
	in.Focus()
	m.nav.edit = &editing{key: editorKey, other: true, input: in}
}

// editorChoices are the open row's buttons: one for each editor and Other, or the
// field's.
func (m *consoleModel) editorChoices(v configValue) []button {
	shut := func() tea.Cmd { m.nav.edit = nil; return nil }
	if m.nav.edit.other {
		return []button{
			{label: "Use it", key: "enter", press: func() tea.Cmd { return m.useTyped() }},
			{label: "Cancel", key: "esc", press: shut},
		}
	}
	var out []button
	for _, name := range v.values {
		b := button{label: ui.Truncate(clean(name), 20, m.g().more), press: func() tea.Cmd { return m.useEditor(name) }}
		if name == v.value {
			b.label, b.press = b.label+", in use", shut
		}
		out = append(out, b)
	}
	return append(out, button{label: "Other", press: func() tea.Cmd { m.typeEditor(); return nil }})
}

// useTyped takes the command typed, where there is one to run.
func (m *consoleModel) useTyped() tea.Cmd {
	e := m.nav.edit
	editor := strings.Join(strings.Fields(e.input.Value()), " ")
	if editor == "" {
		e.why = "type its command first"
		return nil
	}
	if check := m.editor.Check; check != nil {
		if err := check(editor); err != nil {
			e.why = oneLine(err.Error())
			return nil
		}
	}
	return m.useEditor(editor)
}

const editorWord = "editor: "

// useEditor takes an editor, or with "" the default again, and keeps it.
func (m *consoleModel) useEditor(editor string) tea.Cmd {
	m.nav.edit = nil
	m.editor.kept, m.editor.err = editor, ""
	now, _ := m.editorNow()
	said := editorWord + clean(now)
	if now == "" {
		said = editorWord + "none"
	}
	n := m.editor.saves.n.Add(1)
	if m.editor.Save == nil {
		m.outcome, m.outcomeOK = said+" for this session only", false
		return nil
	}
	m.outcome, m.outcomeOK = said, true
	return func() tea.Msg {
		if done, err := m.keep(&m.editor.saves, n, func() error { return m.editor.Save(editor) }); done {
			return editorSavedMsg{n: n, said: said, err: err}
		}
		return nil
	}
}

// editorRow is the Editor in Settings.
func (m *consoleModel) editorRow() row {
	p := m.palette
	now, from := m.editorNow()
	value := p.Text(clean(now))
	if now == "" {
		value, from = m.none(), "none found"
	}
	lvl := levelIdle
	if m.editor.err != "" {
		lvl = levelWarn
	}
	return row{key: editorKey, label: "Editor", level: lvl, cells: []string{p.Text("Editor"), value, p.Secondary(from)}}
}

// editorLines are what the editor is for, which it is, and what there is.
func (m *consoleModel) editorLines() []string {
	p := m.palette
	now, from := m.editorNow()
	lines := []string{p.Secondary("What opens a value of many lines."), ""}
	if m.editor.err != "" {
		lines = append(lines, p.Warn(capital(clean(m.editor.err))), "")
	}
	if now == "" {
		lines = append(lines, m.fact("Now", p.Text("none")))
	} else {
		lines = append(lines, m.fact("Now", p.Text(clean(now))+p.Secondary("  "+from)))
	}
	if f := m.editor.Found; len(f) > 0 {
		lines = append(lines, m.fact("Found", p.Text(strings.Join(f, ", "))+p.Secondary("  on this machine")))
	}
	says := "Kept for this console. `morzer config edit` in a shell still follows $VISUAL and $EDITOR."
	return append(lines, "", p.Secondary(says))
}

// editorButtons are the Editor row's.
func (m *consoleModel) editorButtons() []button {
	out := []button{{label: "Change", key: "e", press: func() tea.Cmd { m.openEditor(); return nil }}}
	if m.editor.kept != "" {
		label := "Reset to default"
		if m.editor.From != "" {
			label = fmt.Sprintf("Reset to %s", m.editor.From)
		}
		out = append(out, button{label: label, key: "x", press: func() tea.Cmd { return m.useEditor("") }})
	}
	return out
}
