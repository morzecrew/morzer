package tty

import (
	"fmt"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui/views"
)

// The Fleet view is the rows on the selected installation's own targets,
// verified against the roster, read only on request (RFC 0073 decision 15).
// Each cell is formatted as `fleet ls` formats it, so a missing, stale,
// unsigned, forged or unreadable row is never drawn as a healthy one.

func (m *consoleModel) fleetReport() (views.Fleet, bool) {
	r, ok := m.peek(panelKey{m.selected, panelFleet}).value.(ops.FleetReport)
	if !ok {
		return views.Fleet{}, false
	}
	return views.FleetOf(r), true
}

func fleetLevel(r views.FleetRow) level {
	switch {
	case r.Absent, r.Problem != "", ops.FleetSignature(r.Signature).Finding():
		return levelFail
	case r.Stale:
		return levelWarn
	case r.Signature == string(ops.FleetVerified):
		// The signature says who wrote the row, not that what it says
		// is well: the health decides, and health not known is not OK.
		return fleetHealthLevel(r)
	}
	return levelUnknown
}

func fleetHealthLevel(r views.FleetRow) level {
	if r.Row == nil {
		return levelUnknown
	}
	h := r.Row.Health
	switch {
	case h.Problem != "", h.Attention > 0:
		return levelFail
	case h.Running == nil || h.Services == nil:
		return levelUnknown
	case *h.Running < *h.Services:
		return levelWarn
	}
	return levelOK
}

// fleetKey is a row's identity: one key can be on two targets, each its own
// row.
func fleetKey(r views.FleetRow) string {
	key := r.Key
	if key == "" {
		key = r.InstallationID
	}
	return r.Target + "\x00" + key
}

func (m *consoleModel) fleetColumns() []column {
	// The installation and its health keep their width: a row cut to an
	// unknown name, or a stale mark cut off its health, reads as another.
	// The problem gives way; the preview has it in full.
	return []column{{title: "INSTALLATION"}, {title: "RELEASE"}, {title: "HEALTH"}, {title: "PUBLISHED"},
		{title: "SIGNATURE", flex: true}, {title: "BACKUP", flex: true}, {title: "PROBLEM", flex: true}}
}

func (m *consoleModel) fleetRows() []row {
	f, ok := m.fleetReport()
	if !ok {
		return nil
	}
	p := m.palette
	rows := make([]row, 0, len(f.Rows))
	for _, r := range f.Rows {
		lvl := fleetLevel(r)
		health := views.FleetHealthCell(r)
		if r.Stale {
			// Beside the health, so no width that hides a column hides
			// that the health is old.
			health = "(stale) " + health
		}
		rows = append(rows, row{
			key: fleetKey(r), product: m.selected, label: views.FleetNameCell(r), level: lvl,
			cells: []string{
				p.Text(clean(views.FleetNameCell(r))), p.Text(clean(views.FleetVersionCell(r))), m.tone(lvl)(clean(health)),
				p.Secondary(clean(views.FleetPublishedCell(r))), p.Secondary(clean(views.FleetSignatureCell(r))),
				p.Secondary(clean(views.FleetBackupCell(r))), m.tone(lvl)(clean(oneLine(r.Problem))),
			},
		})
	}
	return rows
}

func (m *consoleModel) fleetTable() ([]column, string, *observation) {
	if m.selected == "" {
		return m.fleetColumns(), "select an installation", nil
	}
	return m.fleetColumns(), "no row on this installation's targets", m.peek(panelKey{m.selected, panelFleet})
}

// fleetHead is what the read says of itself: what it could not establish, and
// how many installations the roster expects.
func (m *consoleModel) fleetHead() []string {
	f, ok := m.fleetReport()
	if !ok {
		if o := m.peek(panelKey{m.selected, panelFleet}); o.value == nil && o.err == nil && !o.pending && o.tried.IsZero() {
			return []string{m.palette.Secondary("not read: r reads the fleet's rows off this installation's targets")}
		}
		return nil
	}
	var lines []string
	for _, l := range f.Limitations {
		lines = append(lines, m.palette.Warn(m.palette.Symbols.Warn+" "+clean(oneLine(l))))
	}
	if f.Expected > 0 {
		lines = append(lines, m.palette.Secondary(fmt.Sprintf("the roster expects %d", f.Expected)))
	}
	return lines
}

func (m *consoleModel) fleetLines() []string {
	row, ok := m.currentRow(int(viewFleet))
	if !ok {
		return nil
	}
	p := m.palette
	f, _ := m.fleetReport()
	for _, r := range f.Rows {
		if fleetKey(r) != row.key {
			continue
		}
		lvl := fleetLevel(r)
		lines := []string{m.symbol(lvl) + " " + p.Bold(clean(views.FleetNameCell(r)))}
		add := func(name, v string) {
			if v != "" {
				lines = append(lines, p.Secondary(fmt.Sprintf("%-11s", name))+p.Text(clean(oneLine(v))))
			}
		}
		add("target", r.Target)
		add("key", r.Key)
		add("id", r.InstallationID)
		add("release", views.FleetVersionCell(r))
		add("health", views.FleetHealthCell(r))
		add("published", views.FleetPublishedCell(r))
		add("signature", views.FleetSignatureCell(r))
		add("backup", views.FleetBackupCell(r))
		add("drift", views.FleetDriftCell(r))
		if r.Row != nil && r.Row.Health.Problem != "" {
			lines = append(lines, "", p.Fail(p.Symbols.Fail+" health: "+clean(oneLine(r.Row.Health.Problem))))
		}
		if r.Problem != "" {
			lines = append(lines, "", p.Fail(p.Symbols.Fail+" "+clean(oneLine(r.Problem))))
		}
		return lines
	}
	return nil
}
