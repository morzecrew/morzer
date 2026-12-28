package views

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// `sync status`: the same lines in both modes, as the command always printed
// them, and the view the console's sync panel draws with (RFC 0073 decision 20).
func init() {
	ui.Register(ui.View[ops.SyncStatusReport]{
		Rich:  func(w io.Writer, _ *theme.Theme, r ops.SyncStatusReport) { syncStatus(w, r) },
		Plain: syncStatus,
	})
}

func syncStatus(w io.Writer, r ops.SyncStatusReport) {
	at := func(t domain.Time) string { return t.Format(time.RFC3339) }
	state := "off"
	if r.Enabled {
		state = "enabled"
	}
	// Every value is written here. A refusal's text comes from outside -- a
	// document's value, a remote's or git's error -- so what a terminal acts
	// on rather than prints is dropped, as the console's clean drops it, and
	// each value stays on its line: a newline in one would print a line that
	// reads as this command's.
	put := func(label, value string) {
		fmt.Fprintf(w, "%-12s %s\n", label, release.OneLine(value))
	}
	line := func(label, value string) { put(label+":", value) }
	line("sync", state)
	if r.Target != "" {
		line("target", r.Target)
	}
	if r.AuthorityKeyID != "" {
		line("authority", "key "+r.AuthorityKeyID)
	}
	// Each interval a timer reads, and where it came from once a document
	// may set it (RFC 0070 decision 10).
	if len(r.InForce) == 0 {
		line("interval", r.Interval)
	}
	labels := map[string]string{"sync.interval": "interval", "sync.hint_interval": "hint every", "fleet.interval": "fleet every"}
	for _, in := range r.InForce {
		value := in.Value
		if r.AllowIntervals == domain.AllowIntervalsBounded || in.Source == "document" {
			value = in.Describe()
		}
		line(labels[in.Name], value)
	}
	if v := r.Intervals; v != nil && v.State == domain.IntervalsRefused {
		line("intervals", "the document's refused ("+v.Class+")")
	}
	if r.UnitsPending {
		line("units", "not yet rewritten for the intervals in force; "+r.Rewrite+" from a shell rewrites them")
	}
	if a := r.Applied; a != nil {
		value := fmt.Sprintf("document %d at %s", a.Serial, at(a.At))
		if !a.ExpiresAt.IsZero() {
			value += ", expires " + at(a.ExpiresAt)
		}
		line("applied", value)
	}
	if f := r.Refused; f != nil {
		value := fmt.Sprintf("document %d at %s, at %s: %s", f.Serial, at(f.At), f.Step, f.Class)
		if len(f.Names) > 0 {
			value += " (" + strings.Join(f.Names, ", ") + ")"
		}
		line("refused", value)
		if f.Message != "" {
			put("", f.Message)
		}
	}
	if f := r.LastFetch; f != nil {
		line("last fetch", fmt.Sprintf("%s at %s", f.Result, at(f.At)))
	}
	if !r.LastReached.IsZero() {
		line("reached", at(r.LastReached))
	}
	if r.AllowRelease != "" && r.AllowRelease != domain.AllowReleaseOff {
		line("releases", "may be named by the authority ("+r.AllowRelease+")")
	}
	if rel := r.Release; rel != nil {
		line("release", fmt.Sprintf("document %d at %s: %s", rel.Serial, at(rel.At), rel.Describe()))
		if rel.Message != "" {
			put("", rel.Message)
		}
	}
	if r.AllowManager == domain.AllowManagerOn {
		line("morzer", "may be updated by the authority, once every installation here allows it")
	}
	if m := r.Manager; m != nil {
		line("manager", fmt.Sprintf("document %d at %s: %s", m.Serial, at(m.At), m.Describe()))
		if m.Message != "" {
			put("", m.Message)
		}
	}
	if f := r.FleetRow; f != nil {
		lines := f.Lines()
		line("fleet row", lines[0])
		for _, why := range lines[1:] {
			put("", why)
		}
	}
}
