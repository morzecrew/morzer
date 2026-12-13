package views

import (
	"fmt"
	"io"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// The fleet view (RFC 0026 §3.2 and §3.4).
//
// A table, and underneath it the sentence saying what the table does not know.
// That sentence is not a footnote: RFC 0026 §8 permits `fleet ls` to ship
// before the roster *only* because the reader states that it cannot
// authenticate a row and cannot show an absent installation. A complete-looking
// table presented as complete is the failure mode of every fleet view ever
// built, and printing the limitation on every run is the one thing that stops
// this from being one.

// Fleet is what `fleet ls` prints, and the published `--json` shape.
type Fleet struct {
	Targets []string   `json:"targets"`
	Rows    []FleetRow `json:"rows"`

	// Expected is how many installations the roster named, zero when none
	// was given.
	Expected int `json:"expected,omitempty"`

	StaleAfter  string   `json:"stale_after,omitempty"`
	Limitations []string `json:"limitations"`
}

// FleetRow is one installation's line.
type FleetRow struct {
	Target         string `json:"target"`
	Key            string `json:"key"`
	Product        string `json:"product,omitempty"`
	InstallationID string `json:"installation_id,omitempty"`

	// Row is the payload as published, nil when it could not be read --
	// and, once a roster names a key for this installation, nil when it
	// could not be authenticated either. A payload here has been checked
	// against the roster; that is what makes the field worth reading.
	Row *domain.FleetRow `json:"row,omitempty"`

	// Signature is what the reader established. Without a roster it says
	// only that a signature is *there*, never that it checks out.
	Signature string `json:"signature"`

	// Signatures is what was found for each signature suite (RFC 0078 §5.4).
	Signatures []domain.SuiteCoverage `json:"signatures,omitempty"`

	// Expected says the roster names this installation.
	Expected bool `json:"expected,omitempty"`

	// Absent says the roster expects it and no target holds a row. The
	// line every other line exists to make legible.
	Absent bool `json:"absent,omitempty"`

	Age   string `json:"age,omitempty"`
	Stale bool   `json:"stale,omitempty"`

	// BackupAge is how long ago the row's `pushed_at` was, rendered. Empty
	// when the row has none.
	BackupAge string `json:"backup_age,omitempty"`

	Problem string `json:"problem,omitempty"`
}

func init() {
	ui.Register(ui.View[Fleet]{
		Rich:  func(w io.Writer, t *theme.Theme, v Fleet) { emit(w, fleetDoc(doc(w, t), v)) },
		Plain: func(w io.Writer, v Fleet) { emit(w, fleetDoc(plainDoc(w), v)) },
	})
}

// The report itself draws as its view, for the console's fleet panel, which
// holds the report and no view (RFC 0073 decisions 20 and 29).
func init() {
	ui.Register(ui.View[ops.FleetReport]{
		Rich:  func(w io.Writer, t *theme.Theme, r ops.FleetReport) { emit(w, fleetDoc(doc(w, t), FleetOf(r))) },
		Plain: func(w io.Writer, r ops.FleetReport) { emit(w, fleetDoc(plainDoc(w), FleetOf(r))) },
	})
}

// FleetOf maps the operation's report onto the view that draws it.
//
// A mapping rather than the same struct twice, the same seam as
// verificationView and for the same reason: the report is what the operation
// computed, the view is the published `--json` shape, and they agree today.
// Keeping the seam means the table can change without moving a monitoring
// contract.
func FleetOf(r ops.FleetReport) Fleet {
	out := Fleet{
		Targets:     r.Targets,
		Expected:    r.Expected,
		StaleAfter:  r.StaleAfter,
		Limitations: r.Limitations,
		Rows:        make([]FleetRow, 0, len(r.Rows)),
	}
	for _, row := range r.Rows {
		out.Rows = append(out.Rows, FleetRow{
			Target:         row.Target,
			Key:            row.Key,
			Product:        row.Product,
			InstallationID: row.InstallationID,
			Row:            row.Row,
			Signature:      string(row.Signature),
			Signatures:     row.Signatures,
			Expected:       row.Expected,
			Absent:         row.Absent,
			Age:            row.Age,
			Stale:          row.Stale,
			BackupAge:      row.BackupAge,
			Problem:        row.Problem,
		})
	}
	return out
}

func fleetDoc(d *ui.Doc, v Fleet) *ui.Doc {
	// Rows that came off a target, which is what the sentence claims. An
	// absent row is synthesised from the roster precisely because no target
	// holds it, so counting it here would make the first line an operator
	// reads say the bucket holds a row that is missing from it. How much of
	// the expected fleet reported is the footer's sentence, and it can say
	// it in words rather than by inflating a total.
	d.Title(fmt.Sprintf("%d row(s) on %s",
		len(v.Rows)-fleetAbsent(v), strings.Join(v.Targets, ", ")))

	// The target column earns its place only when there is more than one.
	// On the ordinary single-target run it would repeat the same string on
	// every line, pushing the columns an operator is reading off the edge of
	// a narrow terminal.
	multi := len(v.Targets) > 1

	columns := []ui.Column{
		{Header: "product", Essential: true},
		{Header: "version", Essential: true},
		{Header: "health", Essential: true},
		{Header: "published"},
		{Header: "drift"},
		{Header: "backup"},
		{Header: "signature"},
	}
	if multi {
		columns = append(columns, ui.Column{Header: "target"})
	}

	rows := make([][]string, 0, len(v.Rows))
	for _, r := range v.Rows {
		cells := []string{
			FleetNameCell(r),
			FleetVersionCell(r),
			FleetHealthCell(r),
			FleetPublishedCell(r),
			FleetDriftCell(r),
			FleetBackupCell(r),
			FleetSignatureCell(r),
		}
		if multi {
			cells = append(cells, r.Target)
		}
		rows = append(rows, cells)
	}

	// The stale mark is the published column's, and a narrow terminal hides
	// that column. A stale row's health is the last one it reported, so once
	// the column is hidden the mark moves into the health cell, or the row
	// reads as current (RFC 0073 §5.5). Ahead of the health, because a screen
	// too narrow even for that cell cuts its end. Only once the column is
	// hidden, so a wide table is drawn as it always was; published is the
	// last column hidden, so a longer health cell cannot bring it back.
	tbl := ui.Table{Columns: columns, Rows: rows, Empty: "no rows have been published here"}
	if d.Hides(2, tbl, 3) {
		for i, r := range v.Rows {
			if r.Stale {
				rows[i][2] = "(stale) " + rows[i][2]
			}
		}
	}
	d.Table(2, tbl)

	// The diagnostics, in full, below the table. They are messages rather
	// than cells: a row that will not parse says why in a sentence, and a
	// sentence squeezed into a column is a sentence nobody reads.
	//
	// Three sources, one table. A row that could not be read at all carries
	// its problem; a row that *was* read can still say the runtime did not
	// answer or that drift could not be measured, and those two were
	// collected by the publisher precisely so somebody could act on them.
	// Rendering only `not checked` in the cell and dropping the sentence
	// left the operator knowing a measurement is missing and not why --
	// which, on a fleet screen, means going to each machine to find out.
	// Sequential rather than a switch, because a row can have more than one
	// thing to say: a row that failed verification carries its problem, and
	// a row that passed can still report that the runtime did not answer.
	var problems [][]string
	for _, r := range v.Rows {
		if r.Problem != "" {
			problems = append(problems, []string{FleetNameCell(r), r.Problem})
		}
		// A note rather than a problem, and deliberately not counted as
		// one: a roster covering three of twelve machines is a legitimate
		// way to adopt this, and reporting the other nine as findings
		// would make it unusable on the way in. It is still worth a line
		// -- an unexpected row is a machine somebody forgot to add, or
		// one somebody added to the bucket.
		if v.Expected > 0 && !r.Expected {
			problems = append(problems, []string{FleetNameCell(r),
				"the roster does not name this installation"})
		}
		if r.Row != nil {
			if p := r.Row.Health.Problem; p != "" {
				problems = append(problems, []string{FleetNameCell(r), "health: " + p})
			}
			if p := r.Row.Drift.Problem; p != "" {
				problems = append(problems, []string{FleetNameCell(r), "drift: " + p})
			}
			if b := r.Row.Backup; b != nil && b.Problem != "" {
				problems = append(problems, []string{FleetNameCell(r), "backup: " + b.Problem})
			}
		}
	}
	if len(problems) > 0 {
		d.Table(2, ui.Table{
			Columns: []ui.Column{
				{Header: "row", Essential: true},
				{Header: "what it says", Essential: true},
			},
			Rows: problems,
		})
	}

	if v.Expected > 0 {
		// The headline number a roster buys, said as a count rather than
		// left for somebody to derive from the table. "3 rows" is a fleet
		// or an incident depending on a denominator only the roster has.
		d.Blank()
		d.Text(2, "the roster expects %d installation(s); %d published a row and %d did not",
			v.Expected, v.Expected-fleetAbsent(v), fleetAbsent(v))
	}

	if v.StaleAfter != "" {
		d.Blank()
		d.Text(2, "a row is called stale once it is older than %s", v.StaleAfter)
	}

	// Every run. See the package comment.
	for _, limitation := range v.Limitations {
		d.Blank()
		d.Text(2, "%s", limitation)
	}
	return d
}

// FleetNameCell is what an operator scans down the left-hand column.
//
// The product, and the installation id only when the row could not be read --
// there the id is the only handle on which machine this is, and it is worth the
// width. A production row is named by its product because that is what somebody
// is looking for.
func FleetNameCell(r FleetRow) string {
	switch {
	case r.Product == "":
		return r.Key
	case r.Row == nil:
		return r.Product + "/" + r.InstallationID
	case r.Row.Mode != "":
		// A sandbox, marked. This is the field somebody scanning twelve
		// rows for "why is that one weird" reads first, and RFC 0016
		// made mode permanently visible for the same reason.
		return r.Product + " (" + string(r.Row.Mode) + ")"
	default:
		return r.Product
	}
}

// FleetVersionCell is the release the row reports, or why there is none.
func FleetVersionCell(r FleetRow) string {
	switch {
	case r.Row == nil:
		return "—"
	case r.Row.Version == "":
		return "none installed"
	default:
		return r.Row.Version
	}
}

// FleetHealthCell renders the running count, or why there is none.
//
// The distinction the pointer in the payload exists for: "0/3" is a deployment
// that is down, and "not checked" is a machine whose runtime did not answer.
// Rendering both as "0/0" would make the second look like the first, which is
// the whole reason the count is nil-able.
func FleetHealthCell(r FleetRow) string {
	if r.Row == nil {
		return "—"
	}

	h := r.Row.Health
	out := "not checked"
	if h.Running != nil && h.Services != nil {
		out = fmt.Sprintf("%d/%d up", *h.Running, *h.Services)
	}
	if h.Attention > 0 {
		// Appended rather than replacing the count: an installation
		// needing manual intervention may also have everything running,
		// and those are different sentences.
		out += fmt.Sprintf(", %d need attention", h.Attention)
	}
	return out
}

// FleetPublishedCell is how old the row is, marked when it is stale.
func FleetPublishedCell(r FleetRow) string {
	switch {
	case r.Age == "":
		return "—"
	case r.Stale:
		return r.Age + " (stale)"
	default:
		return r.Age
	}
}

// fleetAbsent counts the installations the roster expects and no target holds.
func fleetAbsent(v Fleet) int {
	var n int
	for _, r := range v.Rows {
		if r.Absent {
			n++
		}
	}
	return n
}

// FleetSignatureCell renders what the reader established.
//
// An absent row gets a dash rather than `unsigned`: there is no row, so there
// is nothing that could have been signed, and printing the ordinary state of a
// machine with no key next to an installation that has vanished would be the
// most reassuring possible spelling of the most alarming line in the table.
func FleetSignatureCell(r FleetRow) string {
	if r.Absent {
		return "—"
	}
	if note := setNote(r.Signatures); note != "" {
		return r.Signature + ", " + note
	}
	return r.Signature
}

// FleetBackupCell renders the row's backup block in one column (RFC 0061 §5.4):
// how long ago the furthest-behind target took a backup, `behind` when that is
// older than the newest backup, `none left` when nothing is on every target,
// and `elsewhere` for a machine backed up at the storage layer.
//
// `unknown` rather than `none left` when a read failed: the push record may be
// what could not be read, and `none left` would then be a claim nobody
// checked. A row from a manager before schema 4 has no block, and shows `—`.
func FleetBackupCell(r FleetRow) string {
	if r.Row == nil || r.Row.Backup == nil {
		return "—"
	}
	b := r.Row.Backup
	var out string
	switch {
	case b.Scheduled != nil && !*b.Scheduled:
		out = "elsewhere"
	case b.PushedAt == nil && b.Problem != "":
		out = "unknown"
	case b.PushedAt == nil:
		out = "none left"
	case b.LastAt != nil && b.PushedAt.Before(b.LastAt.Time):
		out = r.BackupAge + " (behind)"
	default:
		out = r.BackupAge
	}
	if b.RecoveryRecipient != nil && !*b.RecoveryRecipient {
		out += ", no recovery key"
	}
	return out
}

// FleetDriftCell renders the count, never a diff -- there is none to render.
func FleetDriftCell(r FleetRow) string {
	if r.Row == nil {
		return "—"
	}

	switch drift := r.Row.Drift; {
	case drift.Targets == nil:
		return "not checked"
	case *drift.Targets == 0:
		return "none"
	case *drift.Targets == 1:
		return "1 target"
	default:
		return fmt.Sprintf("%d targets", *drift.Targets)
	}
}
