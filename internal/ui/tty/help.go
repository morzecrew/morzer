package tty

import (
	"fmt"
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
	"github.com/morzecrew/morzer/internal/ui/views"
)

// badge is a tab's count of what needs a look in it, by its symbol: `✗1`
// failed, `!1` warned, `↑2` updates ready, `⠹1` running (§5.3).
type badge struct {
	kind level
	n    int
}

func (b badge) symbol(sym theme.ConsoleSymbols) string {
	switch b.kind {
	case levelFail:
		return sym.Fail
	case levelWarn:
		return sym.Warn
	case levelUpdate:
		return sym.Update
	}
	return sym.Active
}

func (b badge) style(p *theme.Console) func(string) string {
	switch b.kind {
	case levelFail:
		return p.Fail
	case levelWarn:
		return p.Warn
	}
	return p.Accent
}

// tabCounts is a tab's count, -1 where none is cheap, and its badges, for
// the rail's scope.
func (m *consoleModel) tabCounts(v viewKind) (int, []badge) {
	var badges []badge
	add := func(kind level, n int) {
		if n > 0 {
			badges = append(badges, badge{kind, n})
		}
	}
	sums := m.summaries()
	if m.selected != "" {
		// The scope's own row only.
		one, ok := sums.values[m.selected]
		sums.values = map[string]ops.Summary{}
		if ok {
			sums.values[m.selected] = one
		}
	}
	switch v {
	case viewOverview:
		if m.inventory.value == nil || m.selected != "" {
			return -1, nil
		}
		levels := map[level]int{}
		for _, r := range m.installationRows() {
			levels[r.level]++
		}
		add(levelFail, levels[levelFail])
		add(levelWarn, levels[levelWarn])
		return len(m.entries), badges
	case viewServices:
		shown := m.shownStatuses()
		if len(shown) == 0 {
			return -1, nil
		}
		count, failed := 0, 0
		for _, s := range shown {
			count += len(s.Services)
			for _, svc := range s.Services {
				if ui.ServiceCondition(svc, s.Stopped != nil) == ui.ConditionFailed {
					failed++
				}
			}
		}
		add(levelFail, failed)
		return count, badges
	case viewReleases:
		staged := 0
		for _, s := range sums.values {
			if s.Staged != nil {
				staged++
			}
		}
		add(levelUpdate, staged)
		return -1, badges
	case viewBackups:
		// Overdue by the installation's own policy (rows 56, 73).
		add(levelWarn, m.backupsOverdue())
		if m.selected == "" {
			return -1, badges
		}
		refs, ok := m.peek(panelKey{m.selected, panelBackups}).value.([]ports.BackupRef)
		if !ok {
			return -1, badges
		}
		return len(refs), badges
	case viewActivity:
		running, held := 0, 0
		for _, s := range sums.values {
			if s.Running != nil {
				running++
			}
			held += len(s.NeedsAttention)
		}
		add(levelFail, held)
		add(levelRunning, running)
		return -1, badges
	case viewConfig:
		d, _ := m.drift()
		add(levelFail, len(d.Drift)+len(d.Services))
		add(levelWarn, len(d.Unreadable))
		return -1, badges
	case viewFleet:
		r, ok := m.peek(panelKey{m.selected, panelFleet}).value.(ops.FleetReport)
		if !ok {
			return -1, nil
		}
		failed := 0
		for _, row := range views.FleetOf(r).Rows {
			if fleetLevel(row) == levelFail {
				failed++
			}
		}
		add(levelFail, failed)
		return len(r.Rows), badges
	}
	return -1, nil
}

// keyHelp is one thing a key does, and how the keys draw it: what it is pressed by,
// what it does, and the other keys that do it, which typing finds too.
type keyHelp struct {
	keys []string
	what string
	also string
}

// helpGroup is one group of the keys.
type helpGroup struct {
	name string
	keys []keyHelp
}

// keyOf is what a binding does, drawn as the keys its help names.
func keyOf(b binding, what string) keyHelp {
	h := b.Help()
	return keyHelp{keys: strings.Fields(h.Key), what: what, also: strings.Join(b.Keys(), " ") + " " + h.Desc}
}

// helpGroups are the keys as they work where they were asked for (spec 0087 row 13):
// the row's buttons, by their own labels, what works anywhere in the installation, and
// what works everywhere. more are the ones named on one line under them.
func (m *consoleModel) helpGroups() (groups []helpGroup, more []keyHelp) {
	km := m.keys()
	seen := map[string]bool{}
	press := func(bs []button) (out []keyHelp) {
		for _, b := range bs {
			if b.key != "" && !seen[b.key] {
				seen[b.key] = true
				out = append(out, keyHelp{keys: []string{b.key}, what: clean(b.label)})
			}
		}
		return out
	}
	// A key the row's buttons have does what its button says.
	rest := func(ks ...keyHelp) []keyHelp {
		return slices.DeleteFunc(ks, func(k keyHelp) bool { return seen[k.keys[0]] })
	}
	row := press(m.placeButtons())
	in, scope := "In all installations", press(m.pressable())
	if m.selected != "" {
		in = "In " + clean(m.selected)
		scope = append(scope, rest(keyOf(km.doctor, "Run doctor"), keyOf(km.logs, "Read logs"))...)
	}
	if _, chip := m.filters(); chip != nil {
		scope = append(scope, keyOf(km.tabs, viewNames[m.nav.view]+"'s filters"))
	}
	if m.sortable() {
		scope = append(scope, keyOf(km.sort, "Change the order"))
	}
	scope = append(scope, keyHelp{keys: []string{fmt.Sprintf("1-%d", len(m.scopeTabs()))}, what: "Go to a place", also: "1 2 3 4 5 6 7"})

	sides, rows := []string{"←", "→"}, []string{"↑", "↓"}
	if !m.palette.Unicode {
		sides, rows = []string{"left", "right"}, []string{"up", "down"}
	}
	// bound are the names of all the keys bs match, which typing finds too.
	bound := func(bs ...binding) string {
		var names strings.Builder
		for _, b := range bs {
			names.WriteString(strings.Join(b.Keys(), " ") + " ")
		}
		return names.String()
	}
	groups = []helpGroup{
		{"On this row", row},
		{in, scope},
		{"Moving", rest(
			keyHelp{sides, "Between columns", bound(km.focus) + "places, list, buttons"},
			keyHelp{rows, "Between rows", bound(km.move) + "a row, in a list or of buttons"},
			keyHelp{[]string{"enter"}, "Open, or press", ""},
			keyHelp{[]string{"esc"}, "Back", ""},
		)},
		{"Anywhere", rest(
			keyOf(km.palette, "Commands"), keyOf(km.filter, "Find in the list"),
			keyOf(km.refresh, "Refresh"), keyOf(km.quit, "Quit"),
		)},
	}
	if anywhere := &groups[3]; m.width >= threeWide {
		// Where the detail is under the list, w changes nothing here.
		anywhere.keys = append(anywhere.keys, rest(keyOf(km.width, "Detail width"))...)
	}
	more = []keyHelp{
		{strings.Fields("j k g G ctrl+d ctrl+u PgDn PgUp"), "move", bound(km.move, km.ends, km.half, km.page) + "top bottom half a page"},
		{strings.Fields("J K"), "scroll the detail", ""},
		{strings.Fields("n N"), "next and previous match", "find"},
		{[]string{":"}, "goes somewhere by name", ""},
		{[]string{"?"}, "these keys", "help"},
	}
	return slices.DeleteFunc(groups, func(g helpGroup) bool { return len(g.keys) == 0 }), more
}

// keysTitle is the keys' name in the list, and symbolsTitle that of what is beside them.
const (
	keysTitle    = "Keys"
	symbolsTitle = "Symbols"
)

// chips are the keys a thing is pressed by, each on the button ground.
func (m *consoleModel) chips(keys []string) string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = m.palette.Press(k, false)
	}
	return strings.Join(out, " ")
}

// chipsWide is the widest keys of groups, which all their words stand after.
func (m *consoleModel) chipsWide(groups []helpGroup) int {
	wide := 0
	for _, g := range groups {
		for _, k := range g.keys {
			wide = max(wide, ui.Width(m.chips(k.keys)))
		}
	}
	return wide
}

// keyBlock is one group of the keys as drawn, its name first: the keys end where the
// words begin, after wide cells, so each stands against its own.
func (m *consoleModel) keyBlock(g helpGroup, wide int, apart bool) []string {
	p := m.palette
	out := []string{strings.Repeat(" ", wide+1) + p.Secondary(g.name)}
	for i, k := range g.keys {
		if i > 0 && apart {
			out = append(out, "")
		}
		chips := m.chips(k.keys)
		out = append(out, strings.Repeat(" ", wide-ui.Width(chips))+chips+" "+p.Text(k.what))
	}
	return out
}

// keysFound are the keys what was typed finds: by what they do, by their names, and by
// the other keys that do the same.
func (m *consoleModel) keysFound(typed string) []keyHelp {
	groups, more := m.helpGroups()
	find := strings.ToLower(strings.TrimSpace(typed))
	var out []keyHelp
	for _, g := range append(groups, helpGroup{keys: more}) {
		for _, k := range g.keys {
			if strings.Contains(strings.ToLower(strings.Join(k.keys, " ")+" "+k.what+" "+k.also), find) {
				k.what = capital(k.what)
				out = append(out, k)
			}
		}
	}
	return out
}

// keyLines are the keys width wide, a row of them free between two where they fit in
// height so, their groups in two columns where both fit, and what is typed finds alone.
func (m *consoleModel) keyLines(width, height int) []string {
	p := m.palette
	if strings.TrimSpace(m.nav.typed) != "" {
		found := m.keysFound(m.nav.typed)
		if len(found) == 0 {
			return []string{p.Secondary("nothing matches")}
		}
		one := helpGroup{keys: found}
		return m.keyBlock(one, m.chipsWide([]helpGroup{one}), false)[1:]
	}
	groups, more := m.helpGroups()
	var out []string
	for _, apart := range []bool{true, false} {
		// What works here on the left, what works everywhere on the right.
		var side [2][]string
		for i, g := range groups {
			at := 0
			if i >= len(groups)-2 {
				at = 1
			}
			if len(side[at]) > 0 {
				side[at] = append(side[at], "")
			}
			side[at] = append(side[at], m.keyBlock(g, m.chipsWide(groups), apart)...)
		}
		out = besides(side[0], side[1], width)
		var words []string
		for _, k := range more {
			words = append(words, strings.Join(k.keys, " ")+" "+k.what)
		}
		out = append(out, "")
		for _, l := range ui.Wrap("Also: "+strings.Join(words, ", ")+".", width) {
			out = append(out, p.Secondary(l))
		}
		if m.symbolsApart() {
			// The detail has no room for them.
			out = append(append(out, "", p.Bold(symbolsTitle), ""), m.symbolLines(width)...)
		}
		if len(out) <= height {
			break
		}
	}
	return out
}

// besides are left and right in two columns of half the width each where every line
// fits one, or right under left.
func besides(left, right []string, width int) []string {
	half := (width - 4) / 2
	if len(left) == 0 || len(right) == 0 || slices.ContainsFunc(slices.Concat(left, right), func(l string) bool { return ui.Width(l) > half }) {
		if len(left) > 0 && len(right) > 0 {
			left = append(left, "")
		}
		return append(left, right...)
	}
	out := make([]string, max(len(left), len(right)))
	for i := range out {
		if i < len(left) {
			out[i] = left[i]
		}
		if i < len(right) {
			out[i] += strings.Repeat(" ", half+4-ui.Width(out[i])) + right[i]
		}
	}
	return out
}

// symbolLines are the marks the console draws, as it draws them, and the mouse.
func (m *consoleModel) symbolLines(width int) []string {
	p, sym := m.palette, m.palette.Symbols
	marks := []string{}
	for _, s := range []struct{ mark, what string }{
		{m.symbol(levelUpdate), "something newer"},
		{m.symbol(levelWarn), "needs a look"},
		{m.symbol(levelFail), "failed"},
		{m.symbol(levelRunning), "running now"},
		{m.symbol(levelOK), "fine, or done"},
		{m.pip(ui.ConditionUp), "a service that is up"},
		{m.pip(ui.ConditionDown), "a service stopped, or ended"},
		{m.symbol(levelIdle), "off, or not started"},
		{m.symbol(levelUnknown), "not read yet"},
		{p.Warn(sym.Compensated) + " " + p.Secondary(sym.Skipped), "a step put back, or skipped"},
	} {
		marks = append(marks, s.mark+"  "+p.Text(s.what))
	}
	return besides(marks, []string{
		p.Bold("Mouse"), "",
		p.Text("Click a row or a button."), p.Text("The wheel scrolls what is under it."), p.Text("Hold shift to select text."),
	}, width)
}

// symbolsApart says the symbols stand under the keys: the detail, which has them
// beside or under the list, would not hold them whole.
func (m *consoleModel) symbolsApart() bool { return m.layout().detail.w == 0 }
