package tty

import (
	"fmt"
	"strings"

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

func (m *consoleModel) serviceRows() []row {
	s, ok := m.status()
	if !ok {
		return nil
	}
	p := m.palette
	rows := make([]row, 0, len(s.Services))
	for _, svc := range s.Services {
		lvl := conditionLevel(ui.ServiceCondition(svc, s.Stopped != nil))
		rows = append(rows, row{
			key: serviceKey(svc), product: s.Product, label: svc.Name, level: lvl,
			cells: []string{p.Text(clean(svc.Name)), m.tone(lvl)(clean(ui.ServiceStateText(svc))), p.Secondary(clean(svc.Image)), p.Secondary(clean(svc.Status))},
		})
	}
	return rows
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
	if m.selected == "" {
		return cols, "select an installation", nil
	}
	return cols, "no services: nothing installed, or nothing running", m.peek(panelKey{m.selected, panelStatus})
}

// serviceLines are one service in full, and its log when it is shown.
func (m *consoleModel) serviceLines(width int) []string {
	p := m.palette
	s, _ := m.status()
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
				break
			}
		}
	} else if row, ok := m.currentRow(int(viewServices)); ok && !m.nav.logs {
		for _, svc := range s.Services {
			if serviceKey(svc) == row.key {
				lines = m.serviceFacts(svc, s.Stopped != nil)
			}
		}
	}
	if !m.nav.logs {
		return append(lines, "", p.Secondary("enter or l reads its log"))
	}
	title := "Log " + clean(m.nav.service)
	if m.nav.service == "" {
		title = "Logs, every service"
	}
	lines = append(lines, "", p.Bold(title))
	o := m.peek(panelKey{m.selected, panelLogs})
	if st := m.state(o, "not read: l reads the end of the log"); st != nil {
		lines = append(lines, st...)
	}
	text, _ := o.value.(string)
	if o.value != nil && strings.TrimSpace(text) == "" {
		return append(lines, p.Secondary("no lines in the log"))
	}
	for _, l := range strings.Split(strings.TrimRight(clean(text), "\n"), "\n") {
		if m.nav.service == "" || logOf(l, m.nav.service) {
			lines = append(lines, p.Text(l))
		}
	}
	return lines
}

// logOf says a log line is the service's: Compose's prefix, `web-1  | …`, or
// a line carrying no prefix at all.
func logOf(line, service string) bool {
	prefix, _, found := strings.Cut(line, "|")
	if !found {
		return true
	}
	prefix = strings.TrimSpace(prefix)
	return prefix == service || strings.HasPrefix(prefix, service+"-") || strings.HasSuffix(prefix, "-"+service) ||
		strings.Contains(prefix, "-"+service+"-")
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
