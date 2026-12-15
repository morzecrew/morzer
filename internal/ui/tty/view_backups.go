package tty

import (
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
)

// The Backups view is the selected installation's backups: listing them asks
// the backup engine, which may be a remote target, so it follows the selection
// rather than spanning the machine (decision 7).

func (m *consoleModel) backupColumns() []column {
	return []column{{title: "BACKUP", flex: true}, {title: "TAKEN"}, {title: "AGE"}, {title: "SIZE"}, {title: "DATA"}}
}

func (m *consoleModel) backups() []ports.BackupRef {
	refs, _ := m.peek(panelKey{m.selected, panelBackups}).value.([]ports.BackupRef)
	return refs
}

func (m *consoleModel) backupRows() []row {
	if m.selected == "" {
		return m.newestBackupRows()
	}
	p := m.palette
	refs := m.backups()
	rows := make([]row, 0, len(refs))
	for _, b := range refs {
		rows = append(rows, row{
			key: b.ID, product: m.selected, label: b.ID, level: levelOK, when: b.At.Time,
			cells: []string{
				p.Text(clean(b.ID)), p.Secondary(m.when(b.At.Time)), p.Text(ui.Age(m.now().Sub(b.At.Time))),
				m.size(b.Size), m.size(b.LogicalSize),
			},
		})
	}
	return rows
}

// size is a size, or a faint dash for one not recorded.
func (m *consoleModel) size(n int64) string {
	if n <= 0 {
		return m.none()
	}
	return m.palette.Text(domain.ByteSize(n).String())
}

func (m *consoleModel) backupsTable() ([]column, string, *observation) {
	if m.selected == "" {
		cols := []column{{title: "INSTALLATION"}, {title: "NEWEST BACKUP", flex: true}, {title: "AGE"}, {title: "SIZE"}}
		return cols, "none on this machine", m.peek(panelKey{"", panelAllStatus})
	}
	return m.backupColumns(), "no backup taken yet", m.peek(panelKey{m.selected, panelBackups})
}

func (m *consoleModel) backupLines(refs []ports.BackupRef, key string) []string {
	p := m.palette
	for _, b := range refs {
		if b.ID != key {
			continue
		}
		lines := []string{
			m.symbol(levelOK) + " " + p.Bold(clean(b.ID)),
			p.Secondary("taken  ") + p.Text(m.when(b.At.Time)+", "+ago(m.now().Sub(b.At.Time))),
			p.Secondary("size   ") + m.size(b.Size),
		}
		if b.LogicalSize > 0 {
			lines = append(lines, p.Secondary("data   ")+m.size(b.LogicalSize))
		}
		if b.Path != "" {
			lines = append(lines, p.Secondary("path   ")+p.Text(clean(b.Path)))
		}
		return lines
	}
	return nil
}

// newestBackupRows are every installation's newest backup, from its status:
// one row each, its backups read from its engine once it is opened (row 28).
func (m *consoleModel) newestBackupRows() []row {
	p := m.palette
	var rows []row
	for _, e := range m.entries {
		s, ok := m.statusOf(e.Product)
		if !ok {
			continue
		}
		r := row{key: e.Product, product: e.Product, label: e.Product, level: levelIdle,
			cells: []string{p.Text(clean(e.Product)), p.Secondary("none listed"), m.none(), m.none()}}
		if b := s.LastBackup; b != nil {
			age := ui.Age(m.now().Sub(b.At.Time))
			r.level, r.when = levelOK, b.At.Time
			if s.BackupOverdue {
				// Older than its policy allows (row 73).
				r.level, age = levelWarn, p.Symbols.Warn+" "+age
			}
			r.cells = []string{p.Text(clean(e.Product)), p.Text(clean(b.ID)), m.tone(r.level)(age), m.size(b.Size)}
		}
		rows = append(rows, r)
	}
	return rows
}

// newestBackupLines are one installation's newest backup, from its status.
func (m *consoleModel) newestBackupLines(product string) []string {
	s, ok := m.statusOf(product)
	if !ok {
		return nil
	}
	p := m.palette
	lines := []string{p.Bold(clean(product))}
	if b := s.LastBackup; b != nil {
		lines = append(lines,
			p.Secondary("newest ")+p.Text(clean(b.ID)),
			p.Secondary("taken  ")+p.Text(m.when(b.At.Time)+", "+ago(m.now().Sub(b.At.Time))),
			p.Secondary("size   ")+m.size(b.Size))
		if s.BackupOverdue {
			lines = append(lines, p.Warn(p.Symbols.Warn+" older than its policy allows"))
		}
	} else {
		lines = append(lines, p.Secondary("none listed"))
	}
	return append(lines, "", m.keyHint("enter", "list its backups"))
}

// backupsOverdue counts the installations shown whose newest backup is older
// than their policy allows, as status says (row 73).
func (m *consoleModel) backupsOverdue() int {
	n := 0
	for _, in := range m.installations() {
		if in.status != nil && in.status.BackupOverdue {
			n++
		}
	}
	return n
}
