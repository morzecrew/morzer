package tty

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// The : bar (§5.4, §5.5): a tab, the Overview's Doctor or Config, every
// installation, or one, by name or alias, with tab completion.

// jumpAliases are each tab's alias, in view order.
var jumpAliases = [viewCount]string{"over", "svc", "rel", "bak", "act", "fleet", "settings", "setup", "run"}

// jumpName is a name the bar takes and where it goes.
type jumpName struct{ name, to string }

// jumpViews are the views the bar goes to: the setup and a run where there is one.
func (m *consoleModel) jumpViews() []viewKind {
	var out []viewKind
	for v := range viewCount {
		if v == viewSetup && !m.canSetUp() || v == viewRun && m.run == nil {
			continue
		}
		out = append(out, v)
	}
	return out
}

// jumpNames are every name the bar takes, aliases first, so tab completes to
// the short one, then the installations.
func (m *consoleModel) jumpNames() []jumpName {
	var out []jumpName
	views := m.jumpViews()
	for _, v := range views {
		out = append(out, jumpName{jumpAliases[v], viewNames[v]})
	}
	out = append(out, jumpName{"all", "all installations"}, jumpName{"doc", "doctor"}, jumpName{"cfg", "config"})
	for _, v := range views {
		out = append(out, jumpName{strings.ToLower(viewNames[v]), viewNames[v]})
	}
	// Its name before 0.30.
	out = append(out, jumpName{"doctor", "doctor"}, jumpName{"config", "config"}, jumpName{"morzer", viewNames[viewMorzer]})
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

// jumpTo shows tab v with its list focused, as its number key does.
func (m *consoleModel) jumpTo(v viewKind) {
	if !m.mayShow(v) {
		return
	}
	m.nav.crumbs = nil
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
	if product, ok := strings.CutPrefix(to[0], "installation "); ok {
		return m.goScope(product), ""
	}
	if to[0] == "all installations" {
		return m.goScope(""), ""
	}
	if m.selected == "" && (to[0] == "doctor" || to[0] == "config") {
		return nil, "choose an installation first"
	}
	switch to[0] {
	case "doctor":
		m.jumpTo(viewOverview)
		return m.openDoctor(), ""
	case "config":
		m.jumpTo(viewOverview)
		m.goRow(overviewList, rowConfig)
		return m.readVisible(false), ""
	}
	for v := range viewCount {
		if to[0] != viewNames[v] {
			continue
		}
		if !scopeless(v) && !slices.Contains(m.scopeTabs(), v) {
			return nil, viewNames[v] + " is one installation's: choose one first"
		}
		if v == viewSetup {
			return m.openSetup(), ""
		}
		m.jumpTo(v)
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
		if r := m.run; r != nil && !r.ended && r.product == product {
			// The places say it already.
			continue
		}
		parts = append(parts, m.symbol(levelRunning)+" "+stale+p.Text(string(rec.Type)+" "+clean(product))+
			p.Secondary(step+" "+g.dot+" "+clock(rec.DurationAt(m.now()))))
	}
	if st, ok := m.status(); ok && st.LockHeldBy != nil && !running[m.selected] {
		l := st.LockHeldBy
		parts = append(parts, m.symbol(levelWarn)+" "+p.Text(clean(m.selected)+" locked by "+l.Type)+
			p.Secondary(fmt.Sprintf(" %s pid %d", g.dot, l.PID)))
	}
	return strings.Join(parts, "   ")
}
