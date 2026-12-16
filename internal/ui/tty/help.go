package tty

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
	"github.com/morzecrew/morzer/internal/ui/views"
)

// badge is a tab's count of what needs a look in it, by its symbol: `✗1`
// failed, `!1` warned, `↑2` updates ready, `⠹1` running (§5.3).
type badge struct {
	kind level
	n    int
}

func (b badge) symbol(sym theme.ConsoleSymbols) string {
	switch b.kind {
	case levelFail:
		return sym.Fail
	case levelWarn:
		return sym.Warn
	case levelUpdate:
		return sym.Update
	}
	return sym.Active
}

func (b badge) style(p *theme.Console) func(string) string {
	switch b.kind {
	case levelFail:
		return p.Fail
	case levelWarn:
		return p.Warn
	}
	return p.Accent
}

// tabCounts is a tab's count, -1 where none is cheap, and its badges, for
// the rail's scope.
func (m *consoleModel) tabCounts(v viewKind) (int, []badge) {
	var badges []badge
	add := func(kind level, n int) {
		if n > 0 {
			badges = append(badges, badge{kind, n})
		}
	}
	sums := m.summaries()
	if m.selected != "" {
		// The scope's own row only.
		one, ok := sums.values[m.selected]
		sums.values = map[string]ops.Summary{}
		if ok {
			sums.values[m.selected] = one
		}
	}
	switch v {
	case viewOverview:
		if m.inventory.value == nil || m.selected != "" {
			return -1, nil
		}
		levels := map[level]int{}
		for _, r := range m.installationRows() {
			levels[r.level]++
		}
		add(levelFail, levels[levelFail])
		add(levelWarn, levels[levelWarn])
		return len(m.entries), badges
	case viewServices:
		shown := m.shownStatuses()
		if len(shown) == 0 {
			return -1, nil
		}
		count, failed := 0, 0
		for _, s := range shown {
			count += len(s.Services)
			for _, svc := range s.Services {
				if ui.ServiceCondition(svc, s.Stopped != nil) == ui.ConditionFailed {
					failed++
				}
			}
		}
		add(levelFail, failed)
		return count, badges
	case viewReleases:
		staged := 0
		for _, s := range sums.values {
			if s.Staged != nil {
				staged++
			}
		}
		add(levelUpdate, staged)
		return -1, badges
	case viewBackups:
		// Overdue by the installation's own policy (rows 56, 73).
		add(levelWarn, m.backupsOverdue())
		if m.selected == "" {
			return -1, badges
		}
		refs, ok := m.peek(panelKey{m.selected, panelBackups}).value.([]ports.BackupRef)
		if !ok {
			return -1, badges
		}
		return len(refs), badges
	case viewActivity:
		running, held := 0, 0
		for _, s := range sums.values {
			if s.Running != nil {
				running++
			}
			held += len(s.NeedsAttention)
		}
		add(levelFail, held)
		add(levelRunning, running)
		return -1, badges
	case viewFleet:
		r, ok := m.peek(panelKey{m.selected, panelFleet}).value.(ops.FleetReport)
		if !ok {
			return -1, nil
		}
		failed := 0
		for _, row := range views.FleetOf(r).Rows {
			if fleetLevel(row) == levelFail {
				failed++
			}
		}
		add(levelFail, failed)
		return len(r.Rows), badges
	}
	return -1, nil
}

// helpGroup is one group of the ? overlay.
type helpGroup struct {
	name     string
	bindings []binding
}

// helpGroups are the keys in row 25's groups.
func (m *consoleModel) helpGroups() []helpGroup {
	km := m.keys()
	return []helpGroup{
		{"Move", []binding{km.move, km.page, km.half, km.ends, km.focus, km.views, km.tabs, km.open, km.back, km.scroll}},
		{"Act on the row", []binding{km.update, km.backup, km.rollback, km.restart, km.check, km.restore, km.verify, km.copy}},
		{"Read", []binding{km.refresh, km.logs, km.doctor, km.fleet}},
		{"Find", []binding{km.filter, km.next, km.jump, km.sort}},
		{"While it runs", []binding{km.hideRun, km.openRun}},
		{"Anywhere", []binding{km.palette, km.help, km.quit}},
	}
}

// helpLines are the overlay's lines: every binding, found by name or by what
// it does, then every symbol beside its ASCII form, then the mouse (§5.4).
func (m *consoleModel) helpLines() []string {
	p, g := m.palette, m.g()
	find := strings.ToLower(m.nav.typed)
	var lines []string
	if m.nav.input == inputHelp {
		lines = append(lines, p.Accent("/ ")+p.Text(clean(m.nav.typed))+p.Accent(g.input))
	} else {
		lines = append(lines, p.Secondary("/ find a key by name or by what it does"))
	}
	for _, grp := range m.helpGroups() {
		var rows []string
		for _, b := range grp.bindings {
			h := b.Help()
			// Found by every key it answers to, as Home is under g G.
			said := strings.ToLower(h.Key + " " + strings.Join(b.Keys(), " ") + " " + h.Desc)
			if !b.Enabled() || (find != "" && !strings.Contains(said, find)) {
				continue
			}
			rows = append(rows, "  "+p.Accent(fmt.Sprintf("%-16s", h.Key))+p.Text(h.Desc))
		}
		if len(rows) > 0 {
			lines = append(append(lines, "", p.Bold(grp.name)), rows...)
		}
	}
	if find != "" {
		return lines
	}
	sym := p.Symbols
	ascii := theme.ASCIIConsoleSymbols
	symbols := []struct{ u, a, what string }{
		{sym.OK, ascii.OK, "healthy, done"}, {sym.Fail, ascii.Fail, "failed"}, {sym.Warn, ascii.Warn, "needs a look"},
		{sym.Update, ascii.Update, "update ready"}, {p.Spinner[2%len(p.Spinner)], "|", "running"},
		{sym.Active, ascii.Active, "current step"}, {sym.Pending, ascii.Pending, "pending, stopped"},
		{sym.Skipped, ascii.Skipped, "skipped"}, {sym.Compensated, ascii.Compensated, "rolled back"},
		{sym.Up, ascii.Up, "up: a service, a fresh read"}, {sym.Down, ascii.Down, "not running"},
		{"?", "?", "not known yet: health starting, or not read"},
	}
	lines = append(lines, "", p.Bold("Symbols"))
	for _, s := range symbols {
		if p.Unicode {
			lines = append(lines, fmt.Sprintf("  %s  %s  %s", s.u, p.Secondary(s.a), p.Text(s.what)))
		} else {
			lines = append(lines, fmt.Sprintf("  %s  %s", s.a, p.Text(s.what)))
		}
	}
	return append(lines, "", p.Bold("Mouse"),
		"  "+p.Text("a click chooses an installation, a tab or a row, and presses a button"),
		"  "+p.Text("the wheel scrolls what is under it"),
		"  "+p.Text("shift+drag selects text"))
}

// helpBox is the overlay's pane.
func (m *consoleModel) helpBox() rect {
	w := min(m.width-4, 76)
	h := min(m.height-2, len(m.helpLines())+2)
	return rect{(m.width - w) / 2, (m.height - h) / 2, w, h}
}

// overlay draws the help over the console, shaded beneath it.
func (m *consoleModel) overlay(screen []string, r rect) []string {
	lines := m.helpLines()
	// The search line stays; the rest scrolls, never past its end.
	rows := max(1, r.h-3)
	m.nav.helpAt = max(0, min(m.nav.helpAt, len(lines)-1-rows))
	footer := "esc closes"
	if len(lines)-1 > rows {
		footer = "j/k scroll " + m.g().dot + " " + footer
	}
	return m.overlayBox(screen, r, m.box(r, "Keys", true, append(lines[:1:1], lines[1+m.nav.helpAt:]...), m.palette.Secondary(footer)))
}

// overlayBox draws box over the console at r, the console beneath it in the
// shade role, its own colours stripped, or blank where there is no shade
// (row 20).
func (m *consoleModel) overlayBox(screen []string, r rect, box []string) []string {
	p := m.palette
	out := make([]string, len(screen))
	for i, line := range screen {
		plain := ansi.Strip(line)
		if i < r.y || i >= r.y+r.h {
			out[i] = p.Shade(plain)
			continue
		}
		left := ansi.Cut(plain, 0, r.x)
		right := ansi.Cut(plain, r.x+r.w, m.width)
		out[i] = p.Shade(left) + box[i-r.y] + p.Shade(right)
	}
	return out
}
