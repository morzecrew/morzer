package tty

import (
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

// helpGroup is one group of the keys.
type helpGroup struct {
	name     string
	bindings []binding
}

// helpGroups are the keys in row 25's groups.
func (m *consoleModel) helpGroups() []helpGroup {
	km := m.keys()
	return []helpGroup{
		{"Move", []binding{km.focus, km.move, km.open, km.back, km.views, km.tabs, km.scroll, km.page, km.half, km.ends}},
		{"Do", []binding{km.update, km.backup, km.rollback, km.restart, km.check, km.restore, km.verify}},
		{"Read", []binding{km.logs, km.doctor, km.fleet, km.refresh, km.openIt}},
		{"Anywhere", []binding{km.palette, km.filter, km.next, km.jump, km.sort, km.copy, km.help, km.quit}},
	}
}
