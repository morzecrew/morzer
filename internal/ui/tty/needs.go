package tty

import (
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
)

// need is one thing to act on in an installation, and the buttons that act on
// it (spec 0086 row 23).
type need struct {
	level   level
	what    string
	buttons []button
}

// needsOf are what to act on in one installation, the worst first: a held
// operation, a service that failed, a backup older than its policy allows, and a
// release ready to install.
func (m *consoleModel) needsOf(in installation) []need {
	product, s, st := in.entry.Product, in.summary, in.status
	if in.summaryErr != nil {
		// Its last read failed: what it read before is not current.
		s = nil
	}
	var out []need
	review := func(label, key, filter string, want func(ConsoleAction) bool) []button {
		// Offered where one can be asked for: an installation with a
		// release, in a console that acts.
		if m.act.Offer == nil || s == nil || s.Current == nil {
			return nil
		}
		_, going := m.going()
		return []button{{label: label, key: key, faint: going, want: want,
			press: func() tea.Cmd { return m.reviewOf(product, filter, want) }}}
	}
	if s != nil {
		for _, rec := range s.NeedsAttention {
			out = append(out, need{level: levelFail, what: string(rec.Type) + " held, needs you"})
		}
	}
	if st != nil {
		for _, svc := range st.Services {
			if ui.ServiceCondition(svc, st.Stopped != nil) != ui.ConditionFailed {
				continue
			}
			out = append(out, need{level: levelFail, what: svc.Name + " " + serviceVerb(svc.State),
				buttons: append([]button{{label: "Read " + svc.Name + "'s log", key: "l", press: func() tea.Cmd { return m.readLogIn(product, svc) }}},
					review("Restart "+svc.Name, "R", "restart "+svc.Name, func(a ConsoleAction) bool { return a.Service == svc.Name })...)})
		}
	}
	if st != nil && st.BackupOverdue && st.LastBackup != nil {
		out = append(out, need{level: levelWarn, what: "its newest backup is " + ui.Age(m.now().Sub(st.LastBackup.At.Time)) + " old",
			buttons: review("Back up now", "b", "backup", argsAre("backup"))})
	}
	if s != nil && s.Staged != nil {
		v := s.Staged.Version.String()
		out = append(out, need{level: levelUpdate, what: v + " is ready to install",
			buttons: review("Update to "+v, "u", "update to "+v, argsAre("update", "--to="+v))})
	}
	return out
}

// installationOf is what the console knows of product.
func (m *consoleModel) installationOf(product string) (installation, bool) {
	for _, in := range m.installations() {
		if in.entry.Product == product {
			return in, true
		}
	}
	return installation{}, false
}

// installationLines are an installation's in the detail: what needs you there,
// then what it is.
func (m *consoleModel) installationLines(product string) []string {
	in, ok := m.installationOf(product)
	if !ok {
		return nil
	}
	p := m.palette
	lvl, says := in.verdict(m.now())
	lines := []string{m.tone(lvl)(clean(oneLine(says)))}
	for i, n := range slices.DeleteFunc(m.needsOf(in), func(n need) bool { return n.what == says }) {
		if i == 0 {
			lines = append(lines, "")
		}
		lines = append(lines, m.symbol(n.level)+"  "+p.Text(clean(oneLine(n.what))))
	}
	lines = append(lines, "")
	if s := in.summary; s != nil {
		runs := p.Secondary("none")
		if c := s.Current; c != nil {
			runs = p.Text(clean(c.Version.String()))
			if !c.InstalledAt.IsZero() {
				runs += p.Secondary("  since " + m.day(c.InstalledAt.Time))
			}
		}
		lines = append(lines, m.fact("Runs", runs))
		if s.Staged != nil {
			lines = append(lines, m.fact("Ready", p.Accent(clean(s.Staged.Version.String()))))
		}
	}
	if st := in.status; st != nil {
		for _, svc := range st.Services {
			c := ui.ServiceCondition(svc, st.Stopped != nil)
			if c == ui.ConditionFailed {
				lines = append(lines, m.fact("Service", p.Text(clean(svc.Name))+"  "+p.Fail(clean(ui.ServiceStateText(svc)))))
			}
		}
		lines = append(lines, m.fact("Services", m.servicesCell(st)))
		for _, h := range st.Health {
			if !h.OK {
				lines = append(lines, m.fact("Fails", p.Text(clean(h.Name))+"  "+p.Secondary(clean(oneLine(h.Message)))))
			}
		}
	}
	lines = append(lines, m.fact("Backup", m.backupCell(in)))
	if path := clean(in.entry.Path); path != "" {
		lines = append(lines, m.fact("Path", p.Text(path)))
	}
	return lines
}

// installationButtons act on what needs you in product, then open it.
func (m *consoleModel) installationButtons(product string) []button {
	var out []button
	in, ok := m.installationOf(product)
	if !ok {
		return nil
	}
	keys := map[string]bool{}
	for _, n := range m.needsOf(in) {
		for _, b := range n.buttons {
			if !keys[b.key] {
				// A second service down has the same keys: the first's.
				keys[b.key], out = true, append(out, b)
			}
		}
	}
	return append(out, button{label: "Open it", key: m.openKey(), press: func() tea.Cmd { return m.openIn(product, viewOverview) }})
}

// openKey is the key that opens a row's installation, none while it opens the
// run put away with h.
func (m *consoleModel) openKey() string {
	if m.run != nil && m.run.hidden {
		return ""
	}
	return "o"
}

// readLogIn is a failed service's log, in its installation's Services.
func (m *consoleModel) readLogIn(product string, svc ports.ServiceState) tea.Cmd {
	cmd := m.openIn(product, viewServices)
	m.nav.list(int(viewServices)).key = serviceKey(svc)
	logs := m.showLogs(svc.Name, svc.Name)
	m.nav.logRow = serviceKey(svc)
	return tea.Batch(cmd, logs)
}

// lately are the last operations of every installation, under the list of them
// where there is room (row 23).
func (m *consoleModel) lately(width, height int) []string {
	rows := m.operationRows(false)
	if height < 5 || len(rows) == 0 {
		return nil
	}
	p := m.palette
	out := []string{"", "  " + p.Secondary("Lately")}
	cols := m.operationColumns()
	body := m.tableRows(cols, rows[:min(len(rows), height-2)], width)
	return append(out, body...)
}

// openIn makes product the scope and shows its view v.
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
	m.nav.focus = paneTable
	return tea.Batch(cmd, m.readVisible(false))
}

// needYou is how many of the installations need a look, as the list says it.
func (m *consoleModel) needYou() string {
	n := 0
	for _, in := range m.installations() {
		if l, _ := in.verdict(m.now()); l <= levelWarn {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("%d of %d %s you", n, len(m.entries), map[bool]string{true: "needs", false: "need"}[n == 1])
}
