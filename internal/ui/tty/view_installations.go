package tty

import (
	"fmt"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
)

// installation is everything the table knows about one installation: the
// inventory's entry, its row's state read, and for the selected one its
// status.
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
	case st != nil && len(st.Problems) > 0:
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

func (m *consoleModel) installationColumns() []column {
	return []column{{title: "NAME"}, {title: "PROFILE", flex: true}, {title: "RELEASE"}, {title: "HEALTH"},
		{title: "BACKUP", flex: true}, {title: "NEEDS", flex: true}}
}

// installationRows are the table's rows, in the order the operator chose.
func (m *consoleModel) installationRows() []row {
	now := m.now()
	ins := m.installations()
	rows := make([]row, 0, len(ins))
	for _, in := range ins {
		lvl, needs := in.verdict(now)
		r := row{key: in.entry.Product, product: in.entry.Product, label: in.entry.Product, level: lvl}
		if s := in.summary; s != nil && s.LastOperation != nil {
			r.when = s.LastOperation.StartedAt.Time
		}
		name := clean(in.entry.Product)
		if in.entry.Product == m.selected {
			name = m.palette.Bold(name)
		}
		r.cells = []string{name, m.profileCell(in), m.releaseCell(in), m.healthCell(in), m.backupCell(in), m.tone(lvl)(clean(oneLine(needs)))}
		rows = append(rows, r)
	}
	return rows
}

func (m *consoleModel) none() string { return m.palette.Faint(m.g().none) }

func (m *consoleModel) profileCell(in installation) string {
	if in.summary == nil || in.summary.Profile == "" {
		return m.none()
	}
	return m.palette.Secondary(clean(in.summary.Profile))
}

// releaseCell is the release installed, and the one ready to install after it.
func (m *consoleModel) releaseCell(in installation) string {
	p, g := m.palette, m.g()
	s := in.summary
	switch {
	case s == nil:
		return m.none()
	case s.Current == nil && s.Staged == nil:
		return p.Secondary("none")
	}
	var out string
	if s.Current != nil {
		out = p.Text(clean(s.Current.Version.String()))
	}
	if s.Staged != nil {
		out += " " + p.Accent(g.arrow+" "+clean(s.Staged.Version.String()))
	}
	return strings.TrimSpace(out)
}

// healthCell is one pip per service, for the selected installation, whose
// runtime alone is read; every other row is a faint dash (decision p2#2).
func (m *consoleModel) healthCell(in installation) string {
	if in.status == nil || len(in.status.Services) == 0 {
		return m.none()
	}
	return m.pips(in.status)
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
	return m.inventory.value != nil && m.inventory.err == nil && len(m.entries) == 0 && m.nav.view == viewInstallations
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
