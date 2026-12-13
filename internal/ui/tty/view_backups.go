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
		return m.backupColumns(), "select an installation", nil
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
