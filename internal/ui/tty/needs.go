package tty

import (
	"slices"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/ui"
)

// needsList is Overview's Needs you list, with All installations chosen,
// beside each view's own and the operations pane's.
const needsList = opsList + 1

// need is one thing to act on: its row, and its button.
type need struct {
	row
	button string
	press  func() tea.Cmd
}

// needs are what to act on across the machine, one line per installation per
// thing, in the matrix's order (row 74).
func (m *consoleModel) needs() []need {
	var out []need
	if v := m.managerNewer(); v != "" {
		// morzer's own first (row 34): its update holds every
		// installation's lock.
		var press func() tea.Cmd
		if m.act.Offer != nil {
			press = m.updateMorzer
		}
		out = append(out, need{row: row{key: managerKey, label: "morzer", level: levelUpdate,
			cells: []string{m.palette.Text("morzer"), m.tone(levelUpdate)(clean(v) + " is published")}},
			button: "Update morzer", press: press})
	}
	ins := m.installations()
	order := map[string]int{}
	for i, r := range m.allRows(int(viewOverview)) {
		order[r.product] = i
	}
	slices.SortStableFunc(ins, func(a, b installation) int { return order[a.entry.Product] - order[b.entry.Product] })
	for _, in := range ins {
		product, s, st := in.entry.Product, in.summary, in.status
		if in.summaryErr != nil {
			// Its last read failed: what it read before is not current, and
			// the matrix says so.
			s = nil
		}
		add := func(key string, lvl level, what, button string, press func() tea.Cmd) {
			out = append(out, need{row: row{key: product + "/" + key, product: product, label: product, level: lvl,
				cells: []string{m.palette.Text(clean(product)), m.tone(lvl)(clean(oneLine(what)))}}, button: button, press: press})
		}
		// A review is drawn where one can be asked for: an installation
		// with a release, in a console that acts.
		review := func(filter string, want func(ConsoleAction) bool) func() tea.Cmd {
			if m.act.Offer == nil || s == nil || s.Current == nil {
				return nil
			}
			return func() tea.Cmd { return m.reviewOf(product, filter, want) }
		}
		if s != nil {
			for _, rec := range s.NeedsAttention {
				add("held/"+rec.ID, levelFail, string(rec.Type)+" held, needs you", "Open",
					func() tea.Cmd { return m.openIn(product, viewOverview) })
			}
		}
		if st != nil {
			for _, svc := range st.Services {
				if ui.ServiceCondition(svc, st.Stopped != nil) == ui.ConditionFailed {
					add("service/"+serviceKey(svc), levelFail, svc.Name+" "+serviceVerb(svc.State), "Open services",
						func() tea.Cmd { return m.openIn(product, viewServices) })
				}
			}
		}
		if s != nil && s.Staged != nil {
			v := s.Staged.Version.String()
			add("staged", levelUpdate, v+" ready to install", "Review update",
				review("update to "+v, argsAre("update", "--to="+v)))
		}
		if st != nil && st.BackupOverdue && st.LastBackup != nil {
			add("backup", levelWarn, "newest backup "+ui.Age(m.now().Sub(st.LastBackup.At.Time))+" old", "Back up now",
				review("backup", argsAre("backup")))
		}
	}
	return out
}

// needRows are Needs you's lines, each with its button: the chosen line's
// says enter presses it (row 74).
func (m *consoleModel) needRows() []row {
	needs := m.needs()
	l := m.nav.list(needsList)
	rows := make([]row, 0, len(needs))
	for _, n := range needs {
		rows = append(rows, n.row)
	}
	cursor := rowIndex(rows, l.key, l.cursor)
	_, going := m.going()
	for i, n := range needs {
		if n.press == nil {
			continue
		}
		b := button{label: n.button, faint: going && n.button != "Open" && n.button != "Open services"}
		if i == cursor && m.focused() == paneNeeds {
			b.key = "enter"
		}
		rows[i].cells = append(rows[i].cells, m.press(b))
	}
	return rows
}

// pressNeed presses the button of the line under Needs you's cursor.
func (m *consoleModel) pressNeed() tea.Cmd {
	row, ok := m.currentRow(needsList)
	if !ok {
		return nil
	}
	for _, n := range m.needs() {
		if n.key == row.key && n.press != nil {
			return n.press()
		}
	}
	return nil
}

// needButton says x, on Needs you's line, is on its button: the last cell,
// where drawTable put it.
func (m *consoleModel) needButton(r rect, row row, x int) bool {
	rows := m.listRows(needsList)
	widths := m.columnWidths(needsColumns(), rows, r.w-2)
	if len(row.cells) < 3 || len(widths) < 3 {
		return false
	}
	from := r.x + 1 + 3 + widths[0] + 2 + widths[1] + 2
	return x >= from && x < from+ui.Width(row.cells[2])
}

func needsColumns() []column {
	return []column{{title: "INSTALLATION"}, {title: "NEEDS", flex: true}, {title: ""}}
}

// needsPane is Needs you, between the matrix and the activity.
func (m *consoleModel) needsPane(r rect) []string {
	rows := m.listRows(needsList)
	var body []string
	switch {
	case len(rows) > 0:
		body = m.drawTable(needsColumns(), rows, needsList, r.w-2, r.h-2)
	case len(m.allRows(needsList)) > 0:
		body = []string{m.palette.Secondary("no row matches the filter")}
	case slices.ContainsFunc(m.installations(), func(in installation) bool { return in.summary != nil }):
		body = []string{m.palette.Secondary("nothing needs you")}
	default:
		body = m.state(&m.inventory, "reading"+m.g().more)
	}
	return m.box(r, "Needs you", m.focused() == paneNeeds, body, "")
}

// openIn chooses product in the rail and shows its tab v.
func (m *consoleModel) openIn(product string, v viewKind) tea.Cmd {
	n := &m.nav
	if f, ok := n.filter[int(v)]; ok && m.selected == "" {
		// Matched on every installation's rows; set aside until All
		// installations is chosen again.
		n.aside = map[int]string{int(v): f}
		delete(n.filter, int(v))
	}
	cmd := m.choose(product)
	if m.nav.view != v {
		m.setView(v)
	}
	return tea.Batch(cmd, m.readVisible(false))
}
