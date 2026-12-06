package views

import (
	"io"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

func init() {
	ui.Register(ui.View[ops.ConfigReport]{
		Rich:  func(w io.Writer, t *theme.Theme, r ops.ConfigReport) { emit(w, configDoc(doc(w, t), r, false)) },
		Plain: func(w io.Writer, r ops.ConfigReport) { emit(w, configDoc(plainDoc(w), r, false)) },
	})
	ui.Register(ui.View[DescribedConfig]{
		Rich: func(w io.Writer, t *theme.Theme, r DescribedConfig) {
			emit(w, configDoc(doc(w, t), r.ConfigReport, true))
		},
		Plain: func(w io.Writer, r DescribedConfig) { emit(w, configDoc(plainDoc(w), r.ConfigReport, true)) },
	})
	// The diffs as they are, in both modes, so grep and a pager read them as
	// written. Not a patch: the lines are scrubbed of secret values.
	ui.Register(ui.View[ops.ConfigDiffReport]{
		Rich:  func(w io.Writer, _ *theme.Theme, r ops.ConfigDiffReport) { _, _ = io.WriteString(w, r.Text()) },
		Plain: func(w io.Writer, r ops.ConfigDiffReport) { _, _ = io.WriteString(w, r.Text()) },
	})
}

// DescribedConfig is `config list --describe`: the table, and beneath it what
// the release says about each parameter. A wrapper for the reason Verbose is
// one, and embedded as it is, so `--json` is the same document either way.
type DescribedConfig struct{ ops.ConfigReport }

// configDoc draws the release's parameters and their effective values.
//
// A table of the values, then, when described, the sentences beneath it. The
// two used to be one four-column printf whose widths were `%-20s %-10s %-16s`
// -- a 21-character parameter name broke the alignment for every row after it,
// and a description in a column made every row as tall as the longest sentence
// in the release.
func configDoc(d *ui.Doc, report ops.ConfigReport, describe bool) *ui.Doc {
	t := d.Theme()

	if len(report.Parameters) == 0 {
		d.Text(0, "%s", t.Dim(report.Product+" "+report.Release+" declares no parameters"))
		return configStale(configPending(d, report), report)
	}

	d.Title(report.Product + " " + report.Release)

	rows := make([][]string, 0, len(report.Parameters))
	for _, p := range report.Parameters {
		// The operator's own value is highlighted and the release's
		// default is dim, so "what did I change here" is answerable
		// without reading the source column.
		// Quoted when it holds anything a terminal would obey: a value
		// the release or an operator chose is shown, never acted on.
		display := p.Value
		if p.Type == domain.ParamText {
			display = domain.FirstLine(p.Value)
		}
		display = shown(display)
		value := t.Dim(display)
		if p.Source == "installation" {
			value = t.Highlight(display)
		}
		// A text value whole would make its row as tall as the value; the
		// first line and a count say what is set (RFC 0054 decision 10).
		if n := domain.LineCount(p.Value); p.Type == domain.ParamText && n > 0 {
			value += " " + t.Dim("("+domain.Lines(n)+")")
		}
		rows = append(rows, []string{p.Name, value, string(p.Type), p.Source})
	}
	d.Blank()
	d.Table(2, ui.Table{
		Columns: []ui.Column{
			{Header: "name", Essential: true},
			{Header: "value", Essential: true},
			{Header: "type"},
			{Header: "source"},
		},
		Rows: rows,
	})

	if describe {
		configDetail(d, report)
	}

	return configStale(configPending(d, report), report)
}

// configStale warns of values recorded for parameters the release no longer
// declares. Drawn whether or not the release declares any: one that dropped
// them all leaves nothing else to report.
func configStale(d *ui.Doc, report ops.ConfigReport) *ui.Doc {
	if len(report.Stale) == 0 {
		return d
	}
	d.Blank()
	d.Checks(2, []ui.CheckRow{{
		State:       ui.CheckWarned,
		Description: "recorded but no longer declared: " + strings.Join(report.Stale, ", "),
		Message:     "clear with: morzer config unset " + strings.Join(report.Stale, " "),
	}})
	return d
}

// configDetail is what --describe adds beneath the table: per parameter, what
// the release says about it, what it accepts and what a change re-creates.
//
// Below the table rather than in it: these are sentences, and a sentence in a
// column makes every row as tall as the longest one in the release. And only
// when asked for, because a block per parameter is dozens of paragraphs
// beneath a table an operator reads in one glance.
func configDetail(d *ui.Doc, report ops.ConfigReport) {
	t := d.Theme()
	for _, p := range report.Parameters {
		d.Blank()
		d.Text(2, "%s", t.Bold(p.Name))
		if p.Description != "" {
			// The release's text, so shown rather than obeyed, as a
			// value is; trimmed, so a folded block's newline is not
			// what quotes it.
			d.Text(4, "%s", shown(strings.TrimSpace(p.Description)))
		}
		if len(p.Values) > 0 {
			d.Text(4, "%s", t.Dim("one of: "+strings.Join(p.Values, ", ")))
		}
		if len(p.Services) > 0 {
			d.Text(4, "%s", t.Dim("changing it re-creates: "+strings.Join(p.Services, ", ")))
		} else {
			d.Text(4, "%s", t.Dim("changing it takes effect on the next apply"))
		}
	}
}

// configPending draws what a document left for the staged release, apart from
// the values in force: nothing renders them until an update records them (RFC
// 0058 §5.4).
func configPending(d *ui.Doc, report ops.ConfigReport) *ui.Doc {
	p := report.Pending
	if p == nil {
		return d
	}
	t := d.Theme()
	rows := make([][]string, 0, len(p.Parameters))
	for _, v := range p.Parameters {
		value := t.Highlight(shown(domain.FirstLine(v.Value)))
		// A value of several lines as the table above shows a text one:
		// its first line and a count (RFC 0054 decision 10).
		if n := domain.LineCount(v.Value); n > 1 {
			value += " " + t.Dim("("+domain.Lines(n)+")")
		}
		rows = append(rows, []string{v.Name, value})
	}
	d.Blank()
	d.Text(2, "%s", t.Bold("pending for "+p.Release))
	d.Table(2, ui.Table{
		Columns: []ui.Column{{Header: "name", Essential: true}, {Header: "value", Essential: true}},
		Rows:    rows,
	})
	d.Text(2, "%s", t.Dim("the next update to a release that declares them takes them, as --set would"))
	return d
}
