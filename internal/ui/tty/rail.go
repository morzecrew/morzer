package tty

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/ui"
)

// The places (spec 0086 §5.2, row 7): the open scope's views, every other
// installation, the setup and morzer itself. The scope is the installation
// selected, "" every installation.

// place is one the arrows stop on: a view of a scope. The setup's, morzer's and the
// run's are of whatever scope is open.
type place struct {
	product string
	view    viewKind
}

// products are the installations the places list: the inventory's, and the
// one chosen where the inventory has not answered yet.
func (m *consoleModel) products() []string {
	var out []string
	for _, e := range m.entries {
		out = append(out, e.Product)
	}
	if m.selected != "" && !slices.Contains(out, m.selected) {
		out = append(out, m.selected)
	}
	return out
}

// places are the places in order: the open scope's views, and the Overview of
// each that is closed.
func (m *consoleModel) places() []place {
	var out []place
	scope := func(product string) {
		if product != m.selected {
			out = append(out, place{product: product})
			return
		}
		for _, v := range tabsOf(product) {
			out = append(out, place{product: product, view: v})
		}
	}
	if !m.noInstallation() {
		scope("")
	}
	for _, product := range m.products() {
		scope(product)
	}
	if m.canSetUp() {
		out = append(out, place{product: m.selected, view: viewSetup})
	}
	if m.run != nil {
		out = append(out, place{product: m.selected, view: viewRun})
	}
	return append(out, place{product: m.selected, view: viewMorzer})
}

// noInstallation says the machine was read and has none: there is nothing to
// choose between.
func (m *consoleModel) noInstallation() bool {
	return m.inventory.value != nil && len(m.entries) == 0 && m.selected == ""
}

// placeAt is the index of the place shown, noPlace where it has no line.
func (m *consoleModel) placeAt(places []place) int {
	return slices.Index(places, place{product: m.selected, view: m.nav.view})
}

// placeMove shows the place step from the one shown.
func (m *consoleModel) placeMove(step int) tea.Cmd {
	places := m.places()
	at := m.placeAt(places)
	to := max(0, min(len(places)-1, at+step))
	if to == at {
		return nil
	}
	return m.goTo(places[to])
}

// goTo shows a place, the arrows left in the places where they are there.
func (m *consoleModel) goTo(to place) tea.Cmd {
	focus := m.nav.focus
	if !m.mayShow(to.view) {
		return nil
	}
	cmd := m.choose(to.product)
	if to.view == viewSetup {
		cmd = tea.Batch(cmd, m.openSetup())
	} else {
		m.jumpTo(to.view)
	}
	if focus == paneRail {
		m.nav.focus = focus
	}
	return tea.Batch(cmd, m.readVisible(false))
}

// goScope opens a scope by its name, "" every installation: from the palette, the
// : bar, a click or Esc. The view stays where the scope has it, so one is
// compared with another; walking the places goes through each one's own.
func (m *consoleModel) goScope(product string) tea.Cmd {
	if !m.mayShow(viewOverview) {
		return nil
	}
	if scopeless(m.nav.view) {
		m.setView(viewOverview)
	}
	return tea.Batch(m.choose(product), m.readVisible(false))
}

// choose makes product the scope, "" every installation. The view shown stays
// where the new scope has it, and is the Overview where it has not.
func (m *consoleModel) choose(product string) tea.Cmd {
	if product == m.selected {
		// The row chosen clicked again: what is open stays.
		return nil
	}
	n := &m.nav
	n.crumbs, n.log, n.edit = nil, nil, nil
	if product == "" {
		maps.Copy(n.filter, n.aside)
		n.aside = nil
	}
	if !scopeless(n.view) && !slices.Contains(tabsOf(product), n.view) {
		focus := n.focus
		m.setView(viewOverview)
		if focus == paneRail {
			n.focus = focus
		}
	}
	if n.focus == panePreview && !scopeless(n.view) {
		// Its rows are another scope's now; the setup's and morzer's are not.
		n.focus = paneTable
	}
	// Its Overview opens where it needs a look (row 8).
	delete(n.lists, overviewList)
	return m.selectProduct(product)
}

// placeClick shows the place drawn on line y.
func (m *consoleModel) placeClick(y int) tea.Cmd {
	_, of := m.placeLines(m.layout().places.h)
	if y < 0 || y >= len(of) || of[y] == noPlace {
		return nil
	}
	m.nav.focus = paneRail
	to := m.places()[of[y]]
	if to.product != m.selected {
		return m.goScope(to.product)
	}
	return m.goTo(to)
}

const noPlace = -1

// placeLines are the places' lines, height of them, from where the one shown
// is on screen, and the index in places each draws.
func (m *consoleModel) placeLines(height int) ([]string, []int) {
	p := m.palette
	places := m.places()
	at := m.placeAt(places)
	levels := map[string]level{}
	for _, in := range m.installations() {
		levels[in.entry.Product], _ = in.verdict(m.now())
	}
	const inner = placesW - 2
	var lines []string
	var of []int
	add := func(i int, left, right string) {
		line := m.sides(left, right, placesW)
		if i == at && i != noPlace {
			line = m.chosenRow(line, placesW, m.focused() == paneRail)
		}
		lines, of = append(lines, line), append(of, i)
	}
	var top []string
	if m.roomy() {
		top = append(top, "")
	}
	brand := "  " + p.Brand()
	// Its mark first: a long version gives up its end, not what it is marked with.
	top = append(top, m.sides(brand, ui.Truncate(m.managerMark(), placesW-ui.Width(brand)-4, m.g().more), placesW))
	if len(m.host) > 0 {
		top = append(top, "  "+p.Secondary(ui.Truncate(clean(m.host[0]), inner-2, m.g().more)))
	}
	if m.roomy() {
		top = append(top, "")
	}
	// mark is an installation's where it needs a look, and nothing where not.
	mark := func(product string) string {
		if l, ok := levels[product]; ok && l <= levelRunning {
			return m.symbol(l)
		}
		return ""
	}
	i := 0
	scope := func(product, name, right string) {
		name = ui.Truncate(clean(name), inner-6, m.g().more)
		if product != m.selected {
			lead := "  "
			if s := mark(product); product != "" {
				if s == "" {
					s = m.symbol(levels[product])
				}
				lead = "  " + s + " "
			}
			add(i, lead+p.Secondary(name), right)
			i++
			return
		}
		add(noPlace, "  "+p.Bold(name), right)
		for _, v := range tabsOf(product) {
			add(i, "    "+p.Secondary(viewNames[v]), m.placeCount(v))
			i++
		}
	}
	if !m.noInstallation() {
		scope("", "All installations", p.Secondary(fmt.Sprint(len(m.entries))))
		add(noPlace, "", "")
	}
	for _, product := range m.products() {
		right := ""
		if product == m.selected {
			right = mark(product)
		}
		scope(product, product, right)
	}
	if i > 0 {
		add(noPlace, "", "")
	}
	if m.canSetUp() {
		add(i, "  "+p.Accent("+")+" "+p.Text(m.setupTitle()), "")
		i++
	}
	if m.run != nil {
		add(noPlace, "", "")
		add(i, "  "+m.runSymbol()+" "+p.Text(m.runName()), p.Secondary(m.runState()))
		i++
	}
	// Apart from what scrolls, and over the row the keys are on beside it.
	settings := m.sides("  "+p.Secondary(viewNames[viewMorzer]), m.newerMark(), placesW)
	if i == at {
		settings = m.chosenRow(settings, placesW, m.focused() == paneRail)
	}
	// From the line that keeps the place shown on screen.
	room := max(0, height-len(top)-2)
	offset := 0
	if len(lines) > room {
		shown := max(0, slices.Index(of, at))
		if i == at {
			shown = len(lines) // Settings, under the last of them
		}
		offset = max(0, min(shown-room/2, len(lines)-room))
	}
	end := min(len(lines), offset+room)
	out := append(slices.Clone(top), lines[offset:end]...)
	idx := append(slices.Repeat([]int{noPlace}, len(top)), of[offset:end]...)
	for len(out) < height-2 {
		out, idx = append(out, ""), append(idx, noPlace)
	}
	out, idx = append(out, settings, ""), append(idx, i, noPlace)
	return out[:height], idx[:height]
}

// placeCount is a view's count, and the mark of what needs a look in it.
func (m *consoleModel) placeCount(v viewKind) string {
	p := m.palette
	count, badges := m.tabCounts(v)
	var parts []string
	for _, b := range badges {
		parts = append(parts, b.style(p)(b.symbol(p.Symbols)))
	}
	if count > 0 {
		parts = append(parts, p.Secondary(fmt.Sprint(count)))
	}
	return strings.Join(parts, " ")
}

// chosenRow is a chosen row, width wide: lit, where Enter acts on it, or on the
// selected ground. With colour off a mark says which (spec 0086 row 4). Its
// text is one role, the only one that reads on either ground.
func (m *consoleModel) chosenRow(line string, width int, lit bool) string {
	p := m.palette
	line = m.fit([]string{stripped(line)}, width, 1)[0]
	if !p.Colour {
		mark := m.g().crumb
		if !lit {
			mark = p.Symbols.Bar
			if !p.Unicode {
				mark = m.g().v
			}
		}
		return mark + strings.TrimPrefix(line, " ")
	}
	if lit {
		return p.Lit(line)
	}
	return paint(p.Text(line), p.Selected())
}
