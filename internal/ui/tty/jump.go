package tty

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// The : bar (§5.4, §5.5): a view, the Doctor or Config tab, or an
// installation, by name or alias, with tab completion.

// jumpAliases are each view's alias, in view order.
var jumpAliases = [viewCount]string{"inst", "svc", "rel", "bak", "ops", "fleet"}

// jumpName is a name the bar takes and where it goes.
type jumpName struct{ name, to string }

// jumpNames are every name the bar takes, aliases first, so tab completes to
// the short one, then the installations.
func (m *consoleModel) jumpNames() []jumpName {
	var out []jumpName
	for v := range viewCount {
		out = append(out, jumpName{jumpAliases[v], viewNames[v]})
	}
	out = append(out, jumpName{"doc", "doctor"}, jumpName{"cfg", "config"})
	for v := range viewCount {
		out = append(out, jumpName{strings.ToLower(viewNames[v]), viewNames[v]})
	}
	out = append(out, jumpName{"doctor", "doctor"}, jumpName{"config", "config"})
	for _, e := range m.entries {
		out = append(out, jumpName{strings.ToLower(e.Product), "installation " + e.Product})
	}
	// Whole, for an installation named as a view or an alias is: typed
	// alone, that name is the view's.
	for _, e := range m.entries {
		out = append(out, jumpName{"installation " + strings.ToLower(e.Product), "installation " + e.Product})
	}
	return out
}

// jumpTo shows view v with its list focused, as its number key does.
func (m *consoleModel) jumpTo(v viewKind) {
	m.nav.crumbs, m.nav.opened, m.nav.logs, m.nav.service = nil, false, false, ""
	m.setView(v)
}

// jump goes where the bar's text names: a name exactly, or else the one
// place every name it begins goes to. Otherwise it says why it went nowhere.
func (m *consoleModel) jump(typed string) (tea.Cmd, string) {
	typed = strings.ToLower(strings.TrimSpace(typed))
	if typed == "" {
		return nil, "type a view or an installation"
	}
	var to []string
	for _, exact := range []bool{true, false} {
		to = nil
		for _, n := range m.jumpNames() {
			if (n.name == typed || !exact && strings.HasPrefix(n.name, typed)) && !slices.Contains(to, n.to) {
				to = append(to, n.to)
			}
		}
		if exact && len(to) > 1 {
			// A view's name or alias typed whole is the view's.
			if views := slices.DeleteFunc(slices.Clone(to), func(t string) bool {
				return strings.HasPrefix(t, "installation ")
			}); len(views) > 0 {
				to = views
			}
		}
		if len(to) > 0 {
			break
		}
	}
	switch {
	case len(to) == 0:
		return nil, "nothing is called that"
	case len(to) > 1:
		return nil, "that begins " + strings.Join(to, ", ")
	}
	switch to[0] {
	case "doctor":
		m.jumpTo(viewInstallations)
		return m.openDoctor(), ""
	case "config":
		m.jumpTo(viewInstallations)
		m.nav.tab, m.nav.preview = tabConfig, 0
		if !m.wide() {
			// One pane at a time: the tab is the preview's.
			m.nav.opened = true
		}
		return m.readVisible(false), ""
	}
	if product, ok := strings.CutPrefix(to[0], "installation "); ok {
		m.jumpTo(viewInstallations)
		delete(m.nav.filter, int(viewInstallations))
		l := m.nav.list(int(viewInstallations))
		l.key, l.follow = product, true
		return m.selectProduct(product), ""
	}
	for v := range viewCount {
		if to[0] == viewNames[v] {
			m.jumpTo(v)
		}
	}
	return m.readVisible(false), ""
}

// complete is the first name the typed text begins.
func (m *consoleModel) complete(typed string) string {
	typed = strings.ToLower(typed)
	for _, n := range m.jumpNames() {
		if typed != "" && strings.HasPrefix(n.name, typed) {
			return n.name
		}
	}
	return typed
}

// stripLine is §5.5's strip: the operations running on this machine, read from
// the journal, or the selected installation's lock held with none running. A
// step, never a percentage: no step records its progress (decision 9).
func (m *consoleModel) stripLine() string {
	p, g := m.palette, m.g()
	var parts []string
	running := map[string]bool{}
	read := m.peek(panelKey{"", panelSummaries})
	all, _ := read.value.(perInstallation[ops.Summary])
	for product, s := range all.values {
		rec := s.Running
		if rec == nil {
			continue
		}
		running[product] = true
		step := ""
		for _, st := range rec.Steps {
			if st.Status == domain.StepRunning {
				step = " " + g.dot + " " + clean(st.ID)
			}
		}
		stale := ""
		if read.err != nil || all.errs[product] != nil {
			// Kept from a read before the last, which failed: it may
			// have ended since. Said first, since the strip is cut to
			// the terminal and what follows grows with the name.
			stale = p.Warn("not current " + g.dot + " ")
		}
		parts = append(parts, m.symbol(levelRunning)+" "+stale+p.Text(string(rec.Type)+" "+clean(product))+
			p.Secondary(step+" "+g.dot+" "+clock(rec.DurationAt(m.now()), false)))
	}
	if st, ok := m.status(); ok && st.LockHeldBy != nil && !running[m.selected] {
		l := st.LockHeldBy
		parts = append(parts, m.symbol(levelWarn)+" "+p.Text(clean(m.selected)+" locked by "+l.Type)+
			p.Secondary(fmt.Sprintf(" %s pid %d", g.dot, l.PID)))
	}
	return strings.Join(parts, "   ")
}
