package tty

import (
	"regexp"
	"slices"
	"strings"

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
				cells: append(cells, p.Secondary(clean(svc.Status))), mark: m.pip(ui.ServiceCondition(svc, s.Stopped != nil)),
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
	cols := []column{{title: "Name", least: firstCol}, {title: "State", least: secondCol}, {title: "Image", flex: true}, {title: "Status", flex: true}}
	if !slices.ContainsFunc(m.shownStatuses(), func(s ops.Status) bool { return anyImage(s.Services) }) {
		cols = slices.Delete(cols, 2, 3)
	}
	if m.selected == "" {
		cols = append([]column{{title: "Installation", least: firstCol}}, cols...)
		cols[1].least = secondCol
		return cols, "no services on any installation", m.peek(panelKey{"", panelAllStatus})
	}
	return cols, "no services: nothing installed, or nothing running", m.peek(panelKey{m.selected, panelStatus})
}

// serviceLines are the service under the cursor: what its runtime says of it, and
// what its last restart took.
func (m *consoleModel) serviceLines() []string {
	row, _ := m.currentRow(int(viewServices))
	s, _ := m.statusOf(row.product)
	svc, ok := m.cursorService()
	if !ok {
		return nil
	}
	lines := m.serviceFacts(svc, s.Stopped != nil)
	if svc.OneOff {
		// Its container is not the service's, whose log the runtime reads.
		return append(lines, "", m.palette.Secondary("a one-off run's output is not in its service's log"))
	}
	return append(lines, m.restartFact(row.product, svc.Name)...)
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
	lines := []string{m.tone(conditionLevel(c))(clean(ui.ServiceStateText(svc))), ""}
	add := func(name, v string) {
		if v != "" {
			lines = append(lines, m.fact(name, p.Text(clean(v))))
		}
	}
	add("Status", svc.Status)
	add("Image", svc.Image)
	add("Container", svc.Container)
	if svc.OneOff {
		add("Kind", "one-off run")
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
