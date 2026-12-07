package views

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// The four listings that were four hand-rolled printf tables.
//
// `%-28s %-14s %6s` in `secret list`, `%-24s` in `backup list`, `%-12s` in
// `release list`, `%-20s %-10s %-16s` in `config list`: four people's idea of a
// table, four hard-coded widths, and a 30-character secret name silently
// breaking the alignment of every row after it. The widths now come from the
// data, in one implementation.
//
// Registered against the slice types the commands already produce, so `--json`
// is byte-for-byte what it was: the value is the contract, and a view that
// reshaped it would turn a presentation change into a breaking one.

// stamp is the timestamp format every listing uses.
//
// One format, because a report an operator pastes into a ticket should not have
// two ways of writing the same instant.
const stamp = "2006-01-02 15:04:05Z"

func init() {
	ui.Register(ui.View[[]ports.SecretMetadata]{
		Rich: func(w io.Writer, t *theme.Theme, v []ports.SecretMetadata) {
			emit(w, secretsDoc(doc(w, t), v, domain.SecretSchema{}))
		},
		Plain: func(w io.Writer, v []ports.SecretMetadata) {
			emit(w, secretsDoc(plainDoc(w), v, domain.SecretSchema{}))
		},
	})
	ui.Register(ui.View[DescribedSecrets]{
		Rich: func(w io.Writer, t *theme.Theme, v DescribedSecrets) {
			emit(w, secretsDoc(doc(w, t), v.Secrets, v.Schema))
		},
		Plain: func(w io.Writer, v DescribedSecrets) { emit(w, secretsDoc(plainDoc(w), v.Secrets, v.Schema)) },
	})
	ui.Register(ui.View[[]ops.ReleaseEntry]{
		Rich: func(w io.Writer, t *theme.Theme, v []ops.ReleaseEntry) {
			emit(w, releasesDoc(doc(w, t), v))
		},
		Plain: func(w io.Writer, v []ops.ReleaseEntry) { emit(w, releasesDoc(plainDoc(w), v)) },
	})
	ui.Register(ui.View[[]ports.BackupRef]{
		Rich: func(w io.Writer, t *theme.Theme, v []ports.BackupRef) {
			emit(w, backupsDoc(doc(w, t), v))
		},
		Plain: func(w io.Writer, v []ports.BackupRef) { emit(w, backupsDoc(plainDoc(w), v)) },
	})
	ui.Register(ui.View[ports.BackupManifest]{
		Rich: func(w io.Writer, t *theme.Theme, v ports.BackupManifest) {
			emit(w, backupDoc(doc(w, t), v))
		},
		Plain: func(w io.Writer, v ports.BackupManifest) { emit(w, backupDoc(plainDoc(w), v)) },
	})
	ui.Register(ui.View[[]ports.Recipient]{
		Rich: func(w io.Writer, t *theme.Theme, v []ports.Recipient) {
			emit(w, recipientsDoc(doc(w, t), v))
		},
		Plain: func(w io.Writer, v []ports.Recipient) { emit(w, recipientsDoc(plainDoc(w), v)) },
	})
}

// DescribedSecrets is `secret list --describe`: the listing, and the installed
// release's secret schema to describe it from.
//
// Never encoded: the command draws it and hands `--json` the listing alone, so
// the array a script reads is the same whether or not it was asked for.
type DescribedSecrets struct {
	Secrets []ports.SecretMetadata
	Schema  domain.SecretSchema
}

// secretsDoc lists secret names and metadata — never values — and beneath the
// table, as `config list --describe` draws a parameter's, what schema says
// about each secret listed, shown rather than obeyed. A secret it does not
// declare says nothing.
func secretsDoc(d *ui.Doc, metadata []ports.SecretMetadata, schema domain.SecretSchema) *ui.Doc {
	rows := make([][]string, 0, len(metadata))
	for _, m := range metadata {
		changed := "unknown"
		if !m.LastChanged.IsZero() {
			changed = m.LastChanged.Format(stamp)
		}
		rows = append(rows, []string{
			m.Name, m.Fingerprint, fmt.Sprint(m.Length), changed,
		})
	}

	d.Table(0, ui.Table{
		Columns: []ui.Column{
			{Header: "name", Essential: true},
			{Header: "fingerprint", Essential: true},
			{Header: "length", Right: true},
			{Header: "last changed"},
		},
		Rows:  rows,
		Empty: "no secrets are set",
	})

	for _, m := range metadata {
		if decl, ok := schema.Declaration(m.Name); ok && decl.Description != "" {
			d.Blank()
			d.Text(0, "%s", d.Theme().Bold(m.Name))
			d.Text(2, "%s", shown(strings.TrimSpace(decl.Description)))
		}
	}
	return d
}

// releasesDoc lists what is installed, newest first.
//
// The marker column is essential and stays at every width: `prune` refuses to
// remove a current, previous or staged release, and a listing that showed no
// reason for that leaves an operator arguing with the retention policy about a
// release it cannot see.
func releasesDoc(d *ui.Doc, entries []ops.ReleaseEntry) *ui.Doc {
	t := d.Theme()

	rows := make([][]string, 0, len(entries))
	for _, e := range entries {
		marker, note, style := " ", "", func(s string) string { return s }
		switch {
		case e.Current:
			marker, note, style = "*", "current", t.Highlight
		case e.Previous:
			marker, note, style = "-", "previous", t.Dim
		case e.Staged:
			marker, note, style = "+", "staged", t.Active
		}
		rows = append(rows, []string{
			style(marker), style(e.Version.String()), t.Dim(note), e.Root,
		})
	}

	d.Table(0, ui.Table{
		Columns: []ui.Column{
			{Essential: true},
			{Header: "version", Essential: true},
			{Header: "role"},
			{Header: "root"},
		},
		Rows:     rows,
		Empty:    "no releases are installed",
		NoHeader: true,
	})
	return d
}

// backupsDoc lists what this machine holds.
//
// SIZE is what each backup is stored at, which is what this disk holds and what
// pruning frees. LOGICAL is what it holds before compression, nearer what a
// restore needs room for, and is empty for a backup that compressed nothing, as every one
// before RFC 0081 is. It is last and inessential because scripts read this
// table: no column may move, and the first to go on a narrow screen is the new
// one (RFC 0081 decision 13).
func backupsDoc(d *ui.Doc, backups []ports.BackupRef) *ui.Doc {
	rows := make([][]string, 0, len(backups))
	for _, b := range backups {
		logical := ""
		if b.LogicalSize > 0 {
			logical = domain.ByteSize(b.LogicalSize).String()
		}
		rows = append(rows, []string{
			b.ID, b.At.Format(stamp), domain.ByteSize(b.Size).String(), logical,
		})
	}

	d.Table(0, ui.Table{
		Columns: []ui.Column{
			{Header: "id", Essential: true},
			{Header: "taken", Essential: true},
			{Header: "size", Right: true},
			{Header: "logical", Right: true},
		},
		Rows:  rows,
		Empty: "no backups",
	})
	return d
}

// backupDoc is `backup inspect`: which backup this is, then each component as
// stored and before compression, then what it did not capture and why (RFC 0081
// decision 14). Where per-volume sizes are shown, and so which volume made a
// backup large.
//
// The manifest as found, with nothing checked: this only reads, and a figure no
// manager wrote is shown rather than refused, since `backup verify` is what
// refuses it. A record that is not compressed has no logical size to show,
// whatever it carries (decision 24).
func backupDoc(d *ui.Doc, m ports.BackupManifest) *ui.Doc {
	// A manifest may come from a backup fetched from elsewhere, so what it
	// names is quoted where a terminal would obey it.
	identity := fmt.Sprintf("backup %s of %s %s, taken %s on release %s (schema %d",
		shown(m.ID), shown(m.Product), shown(m.InstallationID), m.CreatedAt.Format(stamp),
		shown(m.ReleaseVersion.String()), m.SchemaVersion)
	if m.Reason != "" {
		identity += ", reason " + shown(m.Reason)
	}
	d.Text(0, "%s", identity+")")
	d.Blank()

	rows := make([][]string, 0, len(m.Components))
	for _, c := range m.Components {
		logical := ""
		if c.Compression != ports.CompressionNone && c.LogicalSize != nil {
			logical = domain.ByteSize(*c.LogicalSize).String()
		}
		volume, consistency := "", ""
		if c.Volume != nil {
			volume, consistency = shown(c.Volume.Volume), shown(string(c.Volume.Consistency))
		}
		rows = append(rows, []string{
			shown(c.Path), domain.ByteSize(c.Size).String(), logical, shown(string(c.Compression)), volume, consistency,
		})
	}
	d.Table(0, ui.Table{
		Columns: []ui.Column{
			{Header: "path", Essential: true},
			{Header: "stored", Essential: true, Right: true},
			{Header: "logical", Essential: true, Right: true},
			{Header: "compression"},
			{Header: "volume"},
			{Header: "consistency"},
		},
		Rows:  rows,
		Empty: "the backup records no components",
	})

	if len(m.Uncaptured) == 0 {
		return d
	}
	d.Heading("not captured")
	uncaptured := make([][]string, 0, len(m.Uncaptured))
	for _, u := range m.Uncaptured {
		uncaptured = append(uncaptured, []string{shown(u.Volume), shown(u.Kind), shown(u.Reason)})
	}
	d.Table(2, ui.Table{
		Columns:  []ui.Column{{Header: "volume", Essential: true}, {Header: "kind"}, {Header: "reason", Essential: true}},
		Rows:     uncaptured,
		NoHeader: true,
	})
	return d
}

// recipientsDoc lists who can read this installation's secrets.
//
// The public key is essential and the comment is not: the key is what an
// operator compares against the one they hold, and a comment is a label
// somebody chose.
func recipientsDoc(d *ui.Doc, recipients []ports.Recipient) *ui.Doc {
	rows := make([][]string, 0, len(recipients))
	for _, r := range recipients {
		rows = append(rows, []string{domain.DisplayKey(r.PublicKey), string(r.Kind), r.Comment})
	}

	d.Table(0, ui.Table{
		Columns: []ui.Column{
			{Header: "public key", Essential: true},
			{Header: "kind", Essential: true},
			{Header: "comment"},
		},
		Rows:  rows,
		Empty: "no recipients; the secret state has not been created yet",
	})
	return d
}

func init() {
	ui.Register(ui.View[[]ops.NotifyTarget]{
		Rich:  func(w io.Writer, t *theme.Theme, v []ops.NotifyTarget) { emit(w, notifyDoc(doc(w, t), v)) },
		Plain: func(w io.Writer, v []ops.NotifyTarget) { emit(w, notifyDoc(plainDoc(w), v)) },
	})
}

// notifyDoc lists the notify targets by what may be printed about them: a URL
// kept in a secret is named by the secret, never shown.
func notifyDoc(d *ui.Doc, targets []ops.NotifyTarget) *ui.Doc {
	rows := make([][]string, 0, len(targets))
	for _, t := range targets {
		rows = append(rows, []string{t.Target, t.MinLevel, t.URLSecret, t.Credentials})
	}
	d.Table(0, ui.Table{
		Columns: []ui.Column{
			{Header: "target", Essential: true},
			{Header: "min level"},
			{Header: "url secret"},
			{Header: "credentials"},
		},
		Rows:  rows,
		Empty: "no notify targets; nothing is reported off this machine",
	})
	return d
}

func init() {
	ui.Register(ui.View[ops.TrustReport]{
		Rich:  func(w io.Writer, t *theme.Theme, v ops.TrustReport) { emit(w, trustDoc(doc(w, t), v)) },
		Plain: func(w io.Writer, v ops.TrustReport) { emit(w, trustDoc(plainDoc(w), v)) },
	})
}

func init() {
	ui.Register(ui.View[ops.SourcesReport]{
		Rich:  func(w io.Writer, t *theme.Theme, v ops.SourcesReport) { emit(w, sourcesDoc(doc(w, t), v)) },
		Plain: func(w io.Writer, v ops.SourcesReport) { emit(w, sourcesDoc(plainDoc(w), v)) },
	})
}

// sourcesDoc lists the servers sent a credential, by secret name.
func sourcesDoc(d *ui.Doc, r ops.SourcesReport) *ui.Doc {
	rows := make([][]string, 0, len(r.HTTPS))
	for _, s := range r.HTTPS {
		rows = append(rows, []string{"https://" + s.Host, string(s.Auth), s.Secret})
	}
	d.Table(0, ui.Table{
		Columns: []ui.Column{{Header: "server", Essential: true}, {Header: "auth"}, {Header: "secret", Essential: true}},
		Rows:    rows,
		Empty:   "no server is sent a credential",
	})
	return d
}

// trustDoc lists the release signing keys, and whether a signature is required
// at all: a key trusted on a machine that requires none is a key nothing
// insists on, which is the line an operator rotating keys needs to see.
func trustDoc(d *ui.Doc, r ops.TrustReport) *ui.Doc {
	required := "not required: unsigned releases are installed"
	if r.RequireSignature {
		required = "required"
	}
	d.Fields(0, []ui.Field{{Label: "signature", Value: required}})
	rows := make([][]string, 0, len(r.Keys))
	for _, k := range r.Keys {
		rows = append(rows, []string{k})
	}
	d.Table(0, ui.Table{
		Columns: []ui.Column{{Header: "trusted key", Essential: true}},
		Rows:    rows,
		Empty:   "no release signing key is trusted",
	})
	return d
}

func init() {
	ui.Register(ui.View[[]ops.TaskEntry]{
		Rich:  func(w io.Writer, t *theme.Theme, v []ops.TaskEntry) { emit(w, tasksDoc(doc(w, t), v)) },
		Plain: func(w io.Writer, v []ops.TaskEntry) { emit(w, tasksDoc(plainDoc(w), v)) },
	})
}

// tasksDoc lists the release's tasks with whether this machine may run each,
// so the refusal `task run` would give is visible before anybody types it.
func tasksDoc(d *ui.Doc, tasks []ops.TaskEntry) *ui.Doc {
	// Only when some task takes a file: a column of nothing on every other
	// release is width spent on a question nobody asked.
	inputs := slices.ContainsFunc(tasks, func(t ops.TaskEntry) bool { return len(t.Inputs) > 0 })
	rows := make([][]string, 0, len(tasks))
	for _, t := range tasks {
		modes := "any"
		if len(t.Modes) > 0 {
			modes = strings.Join(t.Modes, ", ")
		}
		here, args := "no", "no"
		if t.Allowed {
			here = "yes"
		}
		if t.Args {
			args = "yes"
		}
		row := []string{t.Name, t.Service, modes, here, args}
		if inputs {
			names := make([]string, 0, len(t.Inputs))
			for _, in := range t.Inputs {
				names = append(names, in.Name)
			}
			row = append(row, strings.Join(names, ", "))
		}
		rows = append(rows, append(row, t.Description))
	}
	columns := []ui.Column{
		{Header: "task", Essential: true},
		{Header: "service"},
		{Header: "modes"},
		{Header: "allowed here", Essential: true},
		{Header: "args"},
	}
	if inputs {
		columns = append(columns, ui.Column{Header: "inputs", Essential: true})
	}
	d.Table(0, ui.Table{
		Columns: append(columns, ui.Column{Header: "description"}),
		Rows:    rows,
		Empty:   "the installed release declares no tasks",
	})

	// What each input is, under the table rather than in a cell: a
	// description is a sentence, and the --input it belongs to is what an
	// operator copies.
	if inputs {
		d.Blank()
		for _, t := range tasks {
			for _, in := range t.Inputs {
				line := fmt.Sprintf("%s --input %s=<path>", t.Name, in.Name)
				if in.Description != "" {
					line += ": " + in.Description
				}
				if in.MaxSize > 0 {
					line += fmt.Sprintf(" (at most %s)", in.MaxSize)
				}
				d.Text(0, "%s", line)
			}
		}
	}
	return d
}

func init() {
	ui.Register(ui.View[[]ports.RenderedFile]{
		Rich: func(w io.Writer, t *theme.Theme, v []ports.RenderedFile) {
			emit(w, renderedDoc(doc(w, t), v))
		},
		Plain: func(w io.Writer, v []ports.RenderedFile) { emit(w, renderedDoc(plainDoc(w), v)) },
	})
	ui.Register(ui.View[[]ops.RemoteBackup]{
		Rich: func(w io.Writer, t *theme.Theme, v []ops.RemoteBackup) {
			emit(w, remoteBackupsDoc(doc(w, t), v))
		},
		Plain: func(w io.Writer, v []ops.RemoteBackup) { emit(w, remoteBackupsDoc(plainDoc(w), v)) },
	})
	ui.Register(ui.View[[]ops.TargetStatus]{
		Rich: func(w io.Writer, t *theme.Theme, v []ops.TargetStatus) {
			emit(w, targetsDoc(doc(w, t), v))
		},
		Plain: func(w io.Writer, v []ops.TargetStatus) { emit(w, targetsDoc(plainDoc(w), v)) },
	})
}

// renderedDoc lists where the secrets were written, with what mode, and whose
// they are: the owner is the one user a container can read the file as.
//
// Never a value: this command exists to put secrets on tmpfs for the product to
// read, and printing one here would put it in the operator's scrollback.
func renderedDoc(d *ui.Doc, files []ports.RenderedFile) *ui.Doc {
	rows := make([][]string, 0, len(files))
	for _, f := range files {
		rows = append(rows, []string{f.Name, f.Path, fmt.Sprintf("%04o", f.Mode),
			fmt.Sprintf("%d:%d", f.UID, f.GID)})
	}

	d.Table(0, ui.Table{
		Columns: []ui.Column{
			{Header: "name", Essential: true},
			{Header: "path", Essential: true},
			{Header: "mode", Right: true},
			{Header: "owner", Right: true},
		},
		Rows:  rows,
		Empty: "the release declares no secret files",
	})
	return d
}

// remoteBackupsDoc lists what is on the targets rather than on this machine.
//
// The target column is essential: the whole reason to run this is that the
// copies are somewhere else, and a listing that dropped where would answer a
// different question.
func remoteBackupsDoc(d *ui.Doc, backups []ops.RemoteBackup) *ui.Doc {
	// Whose each backup is, once a listing holds more than one
	// installation's, as one on a machine with none can (RFC 0062
	// decision 12). A machine's own listing only ever holds its own.
	owners := map[string]bool{}
	for _, b := range backups {
		owners[b.Manifest.Product+"/"+b.Manifest.InstallationID] = true
	}
	several := len(owners) > 1

	rows := make([][]string, 0, len(backups))
	for _, b := range backups {
		row := []string{
			b.Manifest.ID,
			b.Manifest.CreatedAt.Format(stamp),
			b.Manifest.ReleaseVersion.String(),
		}
		if several {
			row = append(row, b.Manifest.Product+" "+b.Manifest.InstallationID)
		}
		rows = append(rows, append(row, b.Target))
	}

	columns := []ui.Column{
		{Header: "id", Essential: true},
		{Header: "taken"},
		{Header: "release"},
	}
	if several {
		columns = append(columns, ui.Column{Header: "installation", Essential: true})
	}
	d.Table(0, ui.Table{
		Columns: append(columns, ui.Column{Header: "target", Essential: true}),
		Rows:    rows,
		Empty:   "no backups on the target",
	})
	return d
}

// targetsDoc lists the configured targets and whether they answer.
func targetsDoc(d *ui.Doc, statuses []ops.TargetStatus) *ui.Doc {
	t := d.Theme()

	rows := make([][]string, 0, len(statuses))
	for _, s := range statuses {
		state := t.OK(fmt.Sprintf("%d backup(s)", s.Backups))
		if !s.Reachable {
			state = t.Fail("unreachable: " + s.Error)
		}
		target := s.URL
		if s.PrefixOnly {
			// Read only under this installation's prefix (RFC 0062
			// decision 3), so what it holds at its root is not counted.
			target += " (prefix only)"
		}
		if len(s.Proxies) > 0 {
			target += " (through a proxy)"
		}
		rows = append(rows, []string{target, state, s.Latest})
	}

	d.Table(0, ui.Table{
		Columns: []ui.Column{
			{Header: "target", Essential: true},
			{Header: "state", Essential: true},
			// The newest backup the target holds. Inessential because
			// a target that cannot be reached has none to name, and
			// "can I reach it" is the question this command answers.
			{Header: "latest"},
		},
		Rows:  rows,
		Empty: "no backup targets: every copy of this deployment's data is on this machine",
	})
	// What to do about a target that did not answer, when its failure says:
	// a root its credential cannot list names --prefix-only.
	for _, s := range statuses {
		if !s.Reachable && s.Hint != "" {
			d.Text(0, "%s: %s", s.URL, s.Hint)
		}
	}
	// Which proxies, in the order they are tried (RFC 0066).
	for _, s := range statuses {
		if len(s.Proxies) > 0 {
			d.Text(0, "%s goes through %s", s.URL, strings.Join(s.Proxies, ", then "))
		}
	}
	return d
}
