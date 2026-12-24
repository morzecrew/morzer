package tty

import (
	"strings"
	"unicode"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
)

// The Backups view is the selected installation's backups: listing them asks
// the backup engine, which may be a remote target, so it follows the selection
// rather than spanning the machine (decision 7).

func (m *consoleModel) backupColumns() []column {
	return []column{{title: "Taken", least: firstCol}, {title: "Age", least: secondCol}, {title: "Backup", flex: true}, {title: "Size", right: true}}
}

func (m *consoleModel) backups() []ports.BackupRef {
	refs, _ := m.peek(panelKey{m.selected, panelBackups}).value.([]ports.BackupRef)
	return refs
}

func (m *consoleModel) backupRows() []row {
	if m.selected == "" {
		return m.newestBackupRows()
	}
	refs := m.backups()
	rows := make([]row, 0, len(refs))
	for _, b := range refs {
		rows = append(rows, row{
			key: b.ID, product: m.selected, label: capital(m.when(b.At.Time)), level: levelOK, when: b.At.Time,
			cells: m.backupCells(b),
		})
	}
	return rows
}

// backupCells are a backup in backupColumns.
func (m *consoleModel) backupCells(b ports.BackupRef) []string {
	p := m.palette
	return []string{p.Text(m.when(b.At.Time)), p.Text(ui.Age(m.now().Sub(b.At.Time))), p.Secondary(clean(b.ID)), m.size(b.Size)}
}

// size is a size, or a faint dash for one not recorded.
func (m *consoleModel) size(n int64) string {
	if n <= 0 {
		return m.none()
	}
	s := domain.ByteSize(n).String()
	if i := strings.IndexFunc(s, unicode.IsLetter); i > 0 {
		s = s[:i] + " " + s[i:]
	}
	return m.palette.Text(s)
}

func (m *consoleModel) backupsTable() ([]column, string, *observation) {
	if m.selected == "" {
		cols := []column{{title: "Name", least: firstCol}, {title: "Age", least: secondCol}, {title: "Newest backup", flex: true}, {title: "Size", right: true}}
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
		lines := []string{p.Secondary(ago(m.now().Sub(b.At.Time))), "", m.fact("Size", m.size(b.Size))}
		if b.LogicalSize > 0 {
			lines = append(lines, m.fact("Data", m.size(b.LogicalSize)))
		}
		if b.Path != "" {
			lines = append(lines, m.fact("Where", p.Text(clean(b.Path))))
		}
		return append(lines, "", p.Secondary(clean(b.ID)))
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
			cells: []string{p.Text(clean(e.Product)), m.none(), p.Secondary("none listed"), m.none()}}
		if b := s.LastBackup; b != nil {
			age := ui.Age(m.now().Sub(b.At.Time))
			r.level, r.when = levelOK, b.At.Time
			if s.BackupOverdue {
				// Older than its policy allows (row 73).
				r.level = levelWarn
			}
			r.cells = []string{p.Text(clean(e.Product)), m.tone(r.level)(age), p.Secondary(clean(b.ID)), m.size(b.Size)}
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
	b := s.LastBackup
	if b == nil {
		return []string{p.Secondary("none listed")}
	}
	says := ""
	if s.BackupOverdue {
		says = p.Warn("older than its policy allows")
	}
	return []string{says, "", m.fact("Newest", p.Text(m.when(b.At.Time)+", "+ago(m.now().Sub(b.At.Time)))),
		m.fact("Size", m.size(b.Size)), "", p.Secondary(clean(b.ID))}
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
