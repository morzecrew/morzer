package tty

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
)

// installation is everything the table knows about one installation: the
// inventory's entry, its row's state read, and its status: the selected
// one's, or each one's while All installations shows them (row 72).
type installation struct {
	entry      ops.InstallationEntry
	summary    *ops.Summary
	summaryErr error
	status     *ops.Status
}

func (m *consoleModel) installations() []installation {
	sums := m.summaries()
	status, ok := m.status()
	// A status kept after a failed read is drawn in the preview, as of when
	// it was read; the row, whose footer speaks for the inventory, draws
	// none of it as current (§5.3 Freshness).
	ok = ok && m.peek(panelKey{m.selected, panelStatus}).err == nil
	out := make([]installation, 0, len(m.entries))
	for _, e := range m.entries {
		in := installation{entry: e, summaryErr: sums.errs[e.Product]}
		if s, ok := sums.values[e.Product]; ok {
			in.summary = &s
		}
		if ok && e.Product == m.selected && status.Product == e.Product {
			in.status = &status
		}
		if st, ok := m.statusOf(e.Product); ok && m.selected == "" {
			in.status = &st
		}
		out = append(out, in)
	}
	return out
}

// verdict is a row's level and the one phrase that says why, attention first:
// a hold, a failed or restarting service, a failed last operation, a problem,
// what is running, an update ready, a stop (§5.3).
func (in installation) verdict(now time.Time) (level, string) {
	e, s, st := in.entry, in.summary, in.status
	switch {
	case e.Problem != "":
		return levelFail, "unreadable: " + e.Problem
	case e.Skipped:
		return levelWarn, "skipped: not read as an installation"
	case in.summaryErr != nil && s == nil:
		return levelFail, "cannot read its state: " + in.summaryErr.Error()
	case in.summaryErr != nil:
		// Its cells are the last good read's; the verdict says so.
		return levelWarn, "not current: " + in.summaryErr.Error()
	case s != nil && len(s.NeedsAttention) > 0:
		rec := s.NeedsAttention[0]
		return levelFail, fmt.Sprintf("%s held, needs you", rec.Type)
	}
	if st != nil {
		var failed []string
		for _, svc := range st.Services {
			if ui.ServiceCondition(svc, st.Stopped != nil) == ui.ConditionFailed {
				failed = append(failed, svc.Name+" "+serviceVerb(svc.State))
			}
		}
		switch len(failed) {
		case 0:
		case 1:
			return levelFail, failed[0]
		default:
			return levelFail, fmt.Sprintf("%s and %d more", failed[0], len(failed)-1)
		}
	}
	switch {
	case s != nil && s.LastOperation != nil && failedStatus(s.LastOperation.Status):
		return levelFail, fmt.Sprintf("%s %s", s.LastOperation.Type, s.LastOperation.Status)
	case st != nil && len(st.Problems) > 0 && (!st.BackupOverdue || len(st.Problems) > 1):
		// An old backup alone is said as one, beside the rest (row 73).
		return levelWarn, st.Problems[0]
	case s != nil && len(s.Problems) > 0:
		return levelWarn, s.Problems[0]
	case s != nil && s.Running != nil:
		return levelRunning, fmt.Sprintf("%s running", s.Running.Type)
	case s != nil && s.Staged != nil:
		return levelUpdate, "update ready"
	}
	if stop := in.stop(); stop != nil {
		phrase := "stopped"
		if stop.Reason != "" {
			phrase += ": " + stop.Reason
		}
		if !stop.At.IsZero() {
			phrase += ", " + ui.Age(now.Sub(stop.At.Time))
		}
		return levelIdle, phrase
	}
	if s == nil {
		return levelUnknown, ""
	}
	return levelOK, ""
}

func (in installation) stop() *domain.Stop {
	switch {
	case in.status != nil:
		return in.status.Stopped
	case in.summary != nil:
		return in.summary.Stopped
	}
	return in.entry.Stopped
}

func failedStatus(s domain.OperationStatus) bool {
	return s == domain.StatusFailed || s == domain.StatusCompensated || s == domain.StatusInterrupted
}

// serviceVerb is how a failed service is named in a phrase.
func serviceVerb(state string) string {
	switch state {
	case "restarting":
		return "restarting"
	case "running":
		return "unhealthy"
	}
	return "down"
}

// installationColumns are the matrix of every installation (row 26), then
// its state in one phrase, as the rail's second line says it (p3).
// The matrix's columns the rail draws its state line from (row 3).
const (
	colRelease = 1
	colStaged  = 2
	colState   = 7
)

func (m *consoleModel) installationColumns() []column {
	return []column{{title: "NAME"}, {title: "RELEASE"}, {title: "READY TO INSTALL"}, {title: "SERVICES"},
		{title: "HEALTH", flex: true}, {title: "LAST BACKUP", flex: true}, {title: "INSTALLED"}, {title: "STATE", flex: true}}
}

// installationRows are the table's rows, in the order the operator chose.
func (m *consoleModel) installationRows() []row {
	now := m.now()
	ins := m.installations()
	rows := make([]row, 0, len(ins))
	for _, in := range ins {
		lvl, state := in.verdict(now)
		r := row{key: in.entry.Product, product: in.entry.Product, label: in.entry.Product, level: lvl}
		if s := in.summary; s != nil && s.LastOperation != nil {
			r.when = s.LastOperation.StartedAt.Time
		}
		installed := m.none()
		if s := in.summary; s != nil && s.Current != nil {
			installed = m.palette.Secondary(m.when(s.Current.InstalledAt.Time))
		}
		r.cells = []string{clean(in.entry.Product), m.releaseCell(in), m.stagedCell(in), m.servicesCell(in.status),
			m.healthCell(in.status), m.backupCell(in), installed, m.tone(lvl)(clean(oneLine(state)))}
		rows = append(rows, r)
	}
	return rows
}

func (m *consoleModel) none() string { return m.palette.Faint(m.g().none) }

// releaseCell is the release installed.
func (m *consoleModel) releaseCell(in installation) string {
	switch s := in.summary; {
	case s == nil:
		return m.none()
	case s.Current == nil:
		return m.palette.Secondary("none")
	default:
		return m.palette.Text(clean(s.Current.Version.String()))
	}
}

// stagedCell is the release ready to install.
func (m *consoleModel) stagedCell(in installation) string {
	if s := in.summary; s != nil && s.Staged != nil {
		return m.palette.Accent(m.g().arrow + " " + clean(s.Staged.Version.String()))
	}
	return m.none()
}

// servicesCell is each service's mark and how many are up.
func (m *consoleModel) servicesCell(s *ops.Status) string {
	switch {
	case s == nil:
		return m.none()
	case len(s.Services) == 0:
		return m.palette.Secondary("none running")
	}
	up := 0
	for _, svc := range s.Services {
		if ui.ServiceCondition(svc, s.Stopped != nil) == ui.ConditionUp {
			up++
		}
	}
	return m.pips(s) + " " + m.palette.Text(fmt.Sprintf("%d of %d up", up, len(s.Services)))
}

// healthCell is the health checks: how many pass, or the first that fails.
func (m *consoleModel) healthCell(s *ops.Status) string {
	if s == nil || len(s.Health) == 0 {
		return m.none()
	}
	p, sym := m.palette, m.palette.Symbols
	for _, h := range s.Health {
		if !h.OK {
			return p.Fail(sym.Fail + " " + clean(h.Name))
		}
	}
	return p.OK(fmt.Sprintf("%s %d of %d", sym.OK, len(s.Health), len(s.Health)))
}

func (m *consoleModel) pips(s *ops.Status) string {
	var b strings.Builder
	for _, svc := range s.Services {
		b.WriteString(m.pip(ui.ServiceCondition(svc, s.Stopped != nil)))
	}
	return b.String()
}

// pip is one service's mark: up, failed, not running, or not yet known, which
// is never drawn as up (T4).
func (m *consoleModel) pip(c ui.Condition) string {
	p, sym := m.palette, m.palette.Symbols
	switch c {
	case ui.ConditionUp:
		return p.OK(sym.Up)
	case ui.ConditionFailed:
		return p.Fail(sym.Fail)
	case ui.ConditionDown:
		return p.Secondary(sym.Down)
	}
	return p.Warn("?")
}

// backupCell is the last backup's age, from the journal for every row, and
// for the selected installation its size from its status: where the status's
// backup is the one the journal names or a newer one. A backup the journal saw
// finish after the status was read keeps the journal's age, with no size.
func (m *consoleModel) backupCell(in installation) string {
	p, g := m.palette, m.g()
	var journal time.Time
	if s := in.summary; s != nil && s.LastBackup != nil {
		journal = s.LastBackup.StartedAt.Time
		if !s.LastBackup.FinishedAt.IsZero() {
			journal = s.LastBackup.FinishedAt.Time
		}
	}
	if st := in.status; st != nil && st.LastBackup != nil && !st.LastBackup.At.Before(in.journalBackupStart()) {
		out := ui.Age(m.now().Sub(st.LastBackup.At.Time))
		if st.LastBackup.Size > 0 {
			out += " " + g.dot + " " + domain.ByteSize(st.LastBackup.Size).String()
		}
		if st.BackupOverdue {
			// Older than its policy allows (row 73).
			return p.Warn(p.Symbols.Warn + " " + out)
		}
		return p.Text(out)
	}
	if journal.IsZero() {
		return m.none()
	}
	return p.Text(ui.Age(m.now().Sub(journal)))
}

// journalBackupStart is when the newest backup the journal names started:
// a stored backup at or after it is that one or a newer one.
func (in installation) journalBackupStart() time.Time {
	if s := in.summary; s != nil && s.LastBackup != nil {
		return s.LastBackup.StartedAt.Time
	}
	return time.Time{}
}

// installationsTable is the Installations view's table, what it says with
// no row, and the read it shows.
func (m *consoleModel) installationsTable() ([]column, string, *observation) {
	return m.installationColumns(), "none on this machine", &m.inventory
}

// empty is the machine with no installation: the screen that names `morzer
// init` (§5.1, T2a), where the console offers no setup. Where it does, the
// setup screen opens instead (T2b).
func (m *consoleModel) empty() bool {
	return m.inventory.value != nil && m.inventory.err == nil && len(m.entries) == 0 && m.nav.view == viewOverview
}

func (m *consoleModel) emptyLines() []string {
	p := m.palette
	return []string{
		"",
		"  " + p.Bold("No installation on this machine yet."),
		"",
		"  " + p.Text("`morzer init` sets one up. At a terminal it asks for what it"),
		"  " + p.Text("needs, and prints the command line that would do the same."),
		"",
		"  " + p.Secondary("Run it in another terminal, or quit with q and run it here;"),
		"  " + p.Secondary("this console lists the installation once it exists."),
		"",
		"  " + p.Secondary("`morzer init --help` lists every flag, for a script."),
	}
}

// openRow opens the row under the cursor of every installation's Services,
// Releases or Backups in its installation, on the same tab and the same
// thing: Backups then reads its engine (row 28).
func (m *consoleModel) openRow() tea.Cmd {
	v := m.nav.view
	row, ok := m.currentRow(int(v))
	if !ok || row.key == managerKey {
		// morzer's row is no installation's to open.
		return nil
	}
	svc, isService := m.cursorService()
	cmd := m.openIn(row.product, v)
	l := m.nav.list(int(v))
	switch {
	case v == viewServices && isService:
		l.key = serviceKey(svc)
	case v == viewReleases:
		l.key = ""
		if s, ok := m.summaries().values[row.product]; ok && s.Current != nil {
			l.key = row.product + "/" + s.Current.Version.String()
		}
	default:
		l.key = ""
	}
	l.cursor, l.follow = 0, true
	return cmd
}
