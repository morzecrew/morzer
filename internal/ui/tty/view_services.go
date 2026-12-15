package tty

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
)

// The Services view is the selected installation's services, read with its
// status: the one runtime the console polls (RFC 0073 decision 6).

func conditionLevel(c ui.Condition) level {
	switch c {
	case ui.ConditionUp:
		return levelOK
	case ui.ConditionFailed:
		return levelFail
	case ui.ConditionDown:
		return levelIdle
	}
	return levelUnknown
}

// shownStatuses are the statuses Services lists: the selected
// installation's, or each installation's in the inventory's order (row 27).
func (m *consoleModel) shownStatuses() []ops.Status {
	if m.selected != "" {
		if s, ok := m.status(); ok {
			return []ops.Status{s}
		}
		return nil
	}
	var out []ops.Status
	for _, e := range m.entries {
		if s, ok := m.statusOf(e.Product); ok {
			out = append(out, s)
		}
	}
	return out
}

func (m *consoleModel) serviceRows() []row {
	p := m.palette
	shown := m.shownStatuses()
	images := slices.ContainsFunc(shown, func(s ops.Status) bool { return anyImage(s.Services) })
	var rows []row
	for _, s := range shown {
		for _, svc := range s.Services {
			lvl := conditionLevel(ui.ServiceCondition(svc, s.Stopped != nil))
			cells := []string{p.Text(clean(svc.Name)), m.tone(lvl)(clean(ui.ServiceStateText(svc)))}
			if m.selected == "" {
				// Under its installation's name (row 27).
				cells = append([]string{p.Text(clean(s.Product))}, cells...)
			}
			if images {
				// Its name and tag: the preview keeps the digest.
				name, _, _ := strings.Cut(svc.Image, "@")
				cells = append(cells, p.Secondary(clean(name)))
			}
			rows = append(rows, row{
				key: m.serviceRowKey(s.Product, svc), product: s.Product, label: svc.Name, level: lvl,
				cells: append(cells, p.Secondary(clean(svc.Status))),
			})
		}
	}
	return rows
}

// serviceRowKey is a service's row: its installation's name before it where
// every installation's are listed, as two may each have a service app-1.
func (m *consoleModel) serviceRowKey(product string, svc ports.ServiceState) string {
	if m.selected == "" {
		return product + "/" + serviceKey(svc)
	}
	return serviceKey(svc)
}

// anyImage says a service has an image: a native runtime's have none, and
// then the table draws no IMAGE column.
func anyImage(services []ports.ServiceState) bool {
	for _, svc := range services {
		if svc.Image != "" {
			return true
		}
	}
	return false
}

// serviceKey is a service's row: its container, since two replicas of one
// service are two rows with one name.
func serviceKey(svc ports.ServiceState) string {
	if svc.Container != "" {
		return svc.Container
	}
	return svc.Name
}

func (m *consoleModel) servicesTable() ([]column, string, *observation) {
	cols := []column{{title: "SERVICE"}, {title: "STATE"}, {title: "IMAGE", flex: true}, {title: "STATUS", flex: true}}
	if !slices.ContainsFunc(m.shownStatuses(), func(s ops.Status) bool { return anyImage(s.Services) }) {
		cols = slices.Delete(cols, 2, 3)
	}
	if m.selected == "" {
		cols = append([]column{{title: "INSTALLATION"}}, cols...)
		return cols, "no services on any installation", m.peek(panelKey{"", panelAllStatus})
	}
	return cols, "no services: nothing installed, or nothing running", m.peek(panelKey{m.selected, panelStatus})
}

// serviceLines are one service in full, and its log when it is shown.
func (m *consoleModel) serviceLines(width int) []string {
	p := m.palette
	s, _ := m.status()
	if row, ok := m.currentRow(int(viewServices)); ok && m.selected == "" {
		s, _ = m.statusOf(row.product)
	}
	var lines []string
	if m.nav.service != "" {
		// The replica the log was opened from, which the cursor stays on.
		key := ""
		if row, ok := m.currentRow(int(viewServices)); ok && row.label == m.nav.service {
			key = row.key
		}
		for _, svc := range s.Services {
			if svc.Name == m.nav.service && (key == "" || serviceKey(svc) == key) {
				lines = m.serviceFacts(svc, s.Stopped != nil)
				if svc.OneOff {
					// The cursor followed to it with a log open.
					return append(lines, "", p.Secondary("a one-off run's output is not in its service's log"))
				}
				break
			}
		}
	} else if svc, ok := m.cursorService(); ok && !m.nav.logs {
		lines = m.serviceFacts(svc, s.Stopped != nil)
		if svc.OneOff {
			// Its container is not the service's, whose log the
			// runtime reads.
			return append(lines, "", p.Secondary("a one-off run's output is not in its service's log"))
		}
	}
	if !m.nav.logs {
		hint := "enter or l reads its log"
		if m.selected == "" {
			hint = "enter opens it in its installation, l reads its log"
		}
		lines = append(lines, "", p.Secondary(hint))
		if km := m.keys(); km.restart.Enabled() && m.cursorServiceName() != "" {
			// Decision 18: the key that acts, with what it costs.
			lines = append(lines, p.Accent("R")+p.Secondary(" "+km.restart.Help().Desc+", reviewed first"))
		}
		return lines
	}
	title := "Log " + clean(m.nav.service)
	if m.nav.service == "" {
		title = "Logs, every service"
	}
	lines = append(lines, "", p.Bold(title))
	o := *m.peek(panelKey{m.selected, panelLogs})
	tail, _ := o.value.(logTail)
	if o.value != nil && tail.service != m.nav.service {
		// Another service's log is not this one's, kept or not.
		o.value = nil
	}
	if st := m.state(&o, "not read: l reads the end of the log"); st != nil {
		lines = append(lines, st...)
	}
	if o.value != nil && strings.TrimSpace(tail.text) == "" {
		return append(lines, p.Secondary("no lines in the log"))
	}
	if o.value != nil {
		for _, l := range unprefixed(m.nav.service, containersOf(s.Services, m.nav.service), strings.Split(strings.TrimRight(clean(tail.text), "\n"), "\n")) {
			lines = append(lines, p.Text(l))
		}
	}
	return lines
}

// unprefixed drops the prefix the runtime puts on each line of one service's
// log (compose's `name-1  | `, launchd's `name | `, Quadlet's container name,
// `systemd-demo-web | `) when every line carries the same one. Replicas keep
// theirs, which tell them apart, even when the lines read are one replica's,
// and so does every service's log (service "").
func unprefixed(service string, containers, lines []string) []string {
	if service == "" || len(containers) > 1 {
		return lines
	}
	names := []string{regexp.QuoteMeta(service)}
	if len(containers) == 0 {
		// No container to say which replica is the service's: any one.
		names[0] += `(?:-[0-9]+)?`
	}
	for _, c := range containers {
		names = append(names, regexp.QuoteMeta(c))
		// Compose's prefix is the container's name less the project's:
		// app-1 of demo-app-1. Another replica's, app-2, is not this one's.
		if i := strings.LastIndex(c, "-"+service+"-"); i >= 0 {
			names = append(names, regexp.QuoteMeta(c[i+1:]))
		}
	}
	re := regexp.MustCompile(`^(?:` + strings.Join(names, "|") + `) *\|`)
	prefix := ""
	for _, l := range lines {
		if l == "" {
			continue
		}
		p := re.FindString(l)
		if p == "" || (prefix != "" && p != prefix) {
			return lines
		}
		prefix = p
	}
	if prefix == "" {
		return lines
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.TrimPrefix(strings.TrimPrefix(l, prefix), " ")
	}
	return out
}

// openLogIn is l on a service of every installation's: its installation's
// Services, on it, its log read.
func (m *consoleModel) openLogIn(svc ports.ServiceState) tea.Cmd {
	cmd := m.openRow()
	logs := m.showLogs(svc.Name, svc.Name)
	m.nav.logRow = serviceKey(svc)
	return tea.Batch(cmd, logs)
}

// cursorService is the service under the Services list's cursor.
func (m *consoleModel) cursorService() (ports.ServiceState, bool) {
	row, ok := m.currentRow(int(viewServices))
	if !ok {
		return ports.ServiceState{}, false
	}
	s, _ := m.statusOf(row.product)
	for _, svc := range s.Services {
		if m.serviceRowKey(row.product, svc) == row.key {
			return svc, true
		}
	}
	return ports.ServiceState{}, false
}

func (m *consoleModel) serviceFacts(svc ports.ServiceState, stopped bool) []string {
	p := m.palette
	c := ui.ServiceCondition(svc, stopped)
	lines := []string{
		m.symbol(conditionLevel(c)) + " " + p.Bold(clean(svc.Name)),
		p.Secondary("state      ") + m.tone(conditionLevel(c))(clean(ui.ServiceStateText(svc))),
	}
	add := func(name, v string) {
		if v != "" {
			lines = append(lines, p.Secondary(fmt.Sprintf("%-11s", name))+p.Text(clean(v)))
		}
	}
	add("image", svc.Image)
	add("container", svc.Container)
	add("status", svc.Status)
	if svc.OneOff {
		add("kind", "one-off run")
	}
	return lines
}

// containersOf are the containers of the service named, whose names a
// runtime may put before its log's lines.
func containersOf(services []ports.ServiceState, name string) []string {
	var out []string
	for _, svc := range services {
		if svc.Name == name && svc.Container != "" {
			out = append(out, svc.Container)
		}
	}
	return out
}
