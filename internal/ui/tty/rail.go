package tty

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// The rail (spec 0085 §5.1, row 3): every installation on the machine with
// its state in a line, and the setup. Its choice is the console's scope, the
// selected installation, "" for every installation.

// railW is the rail's width, borders included.
const railW = 34

// railFits says the rail has room beside the main panes; where it does not,
// it is drawn alone while it has focus (p1#3).
func (m *consoleModel) railFits() bool { return m.width >= consoleWide }

// railItem is one of the rail's choices: every installation (product ""),
// one of them, or the setup.
type railItem struct {
	product string
	setup   bool
}

func (m *consoleModel) railItems() []railItem {
	items := []railItem{{}}
	for _, e := range m.entries {
		items = append(items, railItem{product: e.Product})
	}
	if m.canSetUp() {
		items = append(items, railItem{setup: true})
	}
	return items
}

// railAt is the index of the rail's choice among items.
func (m *consoleModel) railAt(items []railItem) int {
	return max(0, slices.IndexFunc(items, func(it railItem) bool {
		if m.settingUp != nil {
			return it.setup
		}
		return !it.setup && it.product == m.selected
	}))
}

// railMove chooses the item step from the one chosen.
func (m *consoleModel) railMove(step int) tea.Cmd {
	items := m.railItems()
	return m.railChoose(items[max(0, min(len(items)-1, m.railAt(items)+step))])
}

// railChoose shows what it names: the setup in the main panes' place, or a
// scope. With no installation, the setup stays the screen.
func (m *consoleModel) railChoose(it railItem) tea.Cmd {
	if it.setup {
		if m.settingUp != nil {
			return nil
		}
		return m.openSetup()
	}
	if !m.leaveSetup() {
		return nil
	}
	return m.choose(it.product)
}

// choose makes product the scope, "" every installation. The tab shown stays
// where the new scope has it, and is the Overview where it has not.
func (m *consoleModel) choose(product string) tea.Cmd {
	if product == m.selected {
		// The rail held at its end, or the row chosen clicked again: what
		// is open stays, and the choice is the operator's, so a later
		// inventory of one installation does not take it back.
		m.chosen = true
		return nil
	}
	n := &m.nav
	n.crumbs, n.opened, n.logs, n.service = nil, false, false, ""
	if product == "" {
		maps.Copy(n.filter, n.aside)
		n.aside = nil
	}
	if !slices.Contains(tabsOf(product), n.view) {
		focus := n.focus
		m.setView(viewOverview)
		if focus == paneRail {
			n.focus = focus
		}
	}
	return m.selectProduct(product)
}

// railClick chooses the item drawn on the rail's line y, its border's
// counted.
func (m *consoleModel) railClick(y int) tea.Cmd {
	r := m.layout().rail
	_, of := m.railLines(r.w-2, r.h-2)
	if y < 1 || y > min(len(of), r.h-2) || of[y-1] < 0 {
		// The borders, a line not drawn, or the rule.
		return nil
	}
	return m.railChoose(m.railItems()[of[y-1]])
}

// railPane is the rail in its pane.
func (m *consoleModel) railPane(r rect) []string {
	lines, _ := m.railLines(r.w-2, r.h-2)
	return m.box(r, "Installations", m.focused() == paneRail, lines, "")
}

// railLines are the rail's lines that fit in height, from where the choice
// shows, and the item each draws, -1 for the rule.
func (m *consoleModel) railLines(width, height int) ([]string, []int) {
	p, g := m.palette, m.g()
	items := m.railItems()
	at := m.railAt(items)
	rows := m.installationRows()
	var lines []string
	var of []int
	add := func(i int, ls ...string) {
		for _, l := range ls {
			if i == at {
				// On the selected ground only the text role meets 4.5:1.
				l = paint(m.fit([]string{p.Accent(p.Symbols.Bar) + p.Text(stripped(l))}, width, 1)[0], p.Selected())
			} else {
				l = " " + l
			}
			lines, of = append(lines, l), append(of, i)
		}
	}
	all := "≡"
	if !p.Unicode {
		all = "="
	}
	add(0, p.Bold(all+" All installations")+"  "+p.Secondary(fmt.Sprint(len(m.entries))), "  "+m.railAttention(rows))
	lines, of = append(lines, p.Rule(strings.Repeat(g.h, width))), append(of, -1)
	for i, it := range items[1:] {
		if it.setup {
			add(i+1, p.Accent("+ set up another"))
			continue
		}
		r := rows[i]
		state := r.cells[colRelease]
		if staged := stripped(r.cells[colStaged]); staged != g.none {
			state += " " + r.cells[colStaged]
		}
		if needs := stripped(r.cells[colState]); needs != "" {
			state += p.Secondary(" "+g.dot+" ") + r.cells[colState]
		}
		if run := m.run; run != nil && !run.ended && run.product == it.product {
			state = m.runRail()
		}
		add(i+1, m.symbol(r.level)+" "+p.Text(clean(it.product)), "  "+state)
	}
	// From the line that keeps the choice on screen.
	first, last := slices.Index(of, at), slices.Index(of, at)
	for last+1 < len(of) && of[last+1] == at {
		last++
	}
	offset := max(0, min(first, last-height+1))
	return lines[offset:], of[offset:]
}

// railAttention is what needs a look across the machine, in one line.
func (m *consoleModel) railAttention(rows []row) string {
	p, g := m.palette, m.g()
	n := map[level]int{}
	for _, r := range rows {
		n[r.level]++
	}
	var parts []string
	for _, c := range []struct {
		l         level
		one, many string
	}{
		{levelFail, "needs you", "need you"}, {levelWarn, "to look at", "to look at"},
		{levelRunning, "running", "running"}, {levelUpdate, "update ready", "updates ready"},
	} {
		if n[c.l] > 0 {
			parts = append(parts, m.tone(c.l)(pluralise(n[c.l], c.one, c.many)))
		}
	}
	if old := m.backupsOverdue(); old > 0 {
		parts = append(parts, m.tone(levelWarn)(pluralise(old, "old backup", "old backups")))
	}
	if len(parts) == 0 {
		return p.Secondary("nothing needs you")
	}
	return strings.Join(parts, p.Secondary(" "+g.dot+" "))
}
