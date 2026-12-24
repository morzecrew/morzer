package tty

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
)

// The releases past what an installation keeps (spec 0087 row 31): marked in Releases,
// removed by `release prune`, and what that removes and keeps as its review's plan.

func isPrune(a ConsoleAction) bool {
	return len(a.Args) > 1 && a.Args[0] == "release" && a.Args[1] == "prune"
}

// oldReleases are product's that a prune removes, newest first.
func (m *consoleModel) oldReleases(product string) []string {
	entries, _ := m.installationReleases(product)
	var out []string
	for _, e := range entries {
		if e.Old {
			out = append(out, e.Version.String())
		}
	}
	return out
}

// pruneButton reviews the removal of the old releases, where there are any.
func (m *consoleModel) pruneButton() []button {
	old := m.oldReleases(m.selected)
	if len(old) == 0 {
		return nil
	}
	what := pluralise(len(old), "old release", "old releases")
	return m.commandButton(m.selected, "Remove "+what, "x", "remove "+what, argsAre("release", "prune"))
}

// inWords is names as a sentence has them: 'a, b and c'.
func inWords(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	last := len(names) - 1
	return strings.Join(names[:last], ", ") + " and " + names[last]
}

// oldLines are why a release is old: which stay whatever is kept, how many more do, and
// which do not.
func (m *consoleModel) oldLines(product string) []string {
	p := m.palette
	entries, _ := m.installationReleases(product)
	var kept, roles, old []string
	more := 0
	for _, e := range entries {
		_, state := releaseState(e)
		switch v := clean(e.Version.String()); {
		case e.Exempt():
			kept, roles = append(kept, v), append(roles, state)
		case e.Old:
			old = append(old, v)
		default:
			more++
		}
	}
	out := []string{m.fact("Kept", p.Text(strings.Join(kept, ", "))+p.Secondary("  "+strings.Join(roles, ", ")))}
	if more > 0 {
		out = append(out, m.fact("And", p.Text(fmt.Sprintf("%d more", more))+p.Secondary("  retention.releases")))
	}
	return append(out, m.fact("Old", p.Text(strings.Join(old, ", "))))
}

// pruneLines are what a prune removes, as its dry run has it, and what of the releases
// read for that review stays, each with why.
func (m *consoleModel) pruneLines(res ops.PruneResult, kept []ops.ReleaseEntry) []string {
	p, sym := m.palette, m.palette.Symbols
	wide := 0
	for _, v := range res.Removed {
		wide = max(wide, ui.Width(clean(v)))
	}
	for _, e := range kept {
		wide = max(wide, ui.Width(clean(e.Version.String())))
	}
	line := func(mark, v, why string) string {
		return "  " + mark + "  " + p.Text(fmt.Sprintf("%-*s", wide, clean(v))) + "    " + p.Secondary(why)
	}
	out := []string{"  " + p.Secondary("Removes")}
	for _, v := range res.Removed {
		out = append(out, line(p.Warn(sym.Fail), v, "old"))
	}
	if m.roomy() {
		out = append(out, "")
	}
	out = append(out, "  "+p.Secondary("Keeps"))
	for _, e := range kept {
		_, why := releaseState(e)
		if !e.Exempt() {
			why = fmt.Sprintf("retention.releases keeps %d more", res.Retained)
		}
		out = append(out, line(p.Secondary(sym.OK), e.Version.String(), why))
	}
	return out
}

// pruneFacts are what a prune costs: nothing stops, what goes with the releases, and
// that there is no way back but fetching one again.
func (m *consoleModel) pruneFacts(res ops.PruneResult) []string {
	p := m.palette
	out := []string{m.fact("Down", p.Text("nothing"))}
	name := "Images"
	add := func(value string) {
		out = append(out, m.fact(name, value))
		name = ""
	}
	i := res.Images
	if i.Skipped != "" {
		add(p.Warn("none removed: " + clean(oneLine(i.Skipped))))
	}
	if n := len(i.Removed); n > 0 {
		add(p.Text(fmt.Sprintf("%d removed too", n)) + p.Secondary("  no other release uses them"))
	}
	var whys []string
	count := map[string]int{}
	for _, k := range i.Kept {
		if count[k.Why]++; count[k.Why] == 1 {
			whys = append(whys, k.Why)
		}
	}
	for _, why := range whys {
		add(p.Text(fmt.Sprintf("%d kept", count[why])) + p.Secondary("  "+clean(oneLine(why))))
	}
	return append(out, m.fact("Undo", p.Text("none: fetch the release again to go back to it")))
}

// pruned is what a prune that ended did.
func (r *running) pruned(data json.RawMessage) {
	var res ops.PruneResult
	if json.Unmarshal(data, &res) != nil {
		return
	}
	r.found = "nothing was old"
	if len(res.Removed) > 0 {
		r.found = "removed " + inWords(res.Removed)
	}
	if n := len(res.Images.Removed); n > 0 {
		r.found += ", and " + pluralise(n, "image", "images")
	}
	if why := res.Images.Skipped; why != "" {
		r.warned = lastOf(append(r.warned, "no image was removed: "+why), runSaid)
	}
	for _, k := range res.Images.Kept {
		r.warned = lastOf(append(r.warned, "kept "+k.Ref+": "+k.Why), runSaid)
	}
}
