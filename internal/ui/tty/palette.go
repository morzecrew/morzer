package tty

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
)

// The ctrl+p palette (§5.5, decision 8): every command, one row for each thing to
// do (spec 0087 rows 9 to 12). Untyped they are in groups: what needs a look, the
// installation in scope, and morzer itself. A command with several targets is one row
// that opens them; typing finds the targets, and the places, by name. An allowlisted
// command is reviewed and run; any other is offered only as its line, to copy.

type paletteKind int

const (
	paletteView paletteKind = iota
	paletteRead
	paletteRun
	paletteCopy
	// paletteOpen lists the targets of its command.
	paletteOpen
)

// The commands' groups. What is in goTo is found by typing alone (row 9).
const (
	groupNeeds  = "Needs you"
	groupMorzer = "morzer"
	goTo        = "Go to"
)

// targetsShown is how many targets of one command typing finds before the rest
// share a row (spec 0087 row 11).
const targetsShown = 3

// paletteRow is one thing the palette offers.
type paletteRow struct {
	group string
	kind  paletteKind
	name  string // as it is drawn
	note  string // beside it: what it costs, or how many it opens
	where string // beside it where typing found it and it has no note
	also  string // what else typing finds it by
	line  string // the command it runs or copies, "" for a view or a read
	cost  string // what it costs, where the console can read it
	key   string // the key bound to it, if any
	does  string // what it does, spelled out under the list
	// run is what Enter does for a view or a read.
	run    func() tea.Cmd
	action int // the action's index, for a command
	// command is the one it is a target of, or that it opens, and target what it is
	// there: 'Restore', 'today 07:14'. cells are the target in the columns of its list.
	command, target string
	cells           []string
	// needed says it settles what needs a look, and asks that Enter asks for a review,
	// in an installation other than the scope.
	needed, asks bool
}

// paletteCommand is what is said of a command with several targets.
type paletteCommand struct{ one, many, does, field string }

const (
	commandCopied = "Stop, start"
	commandSecret = "Set the secret"
	// commandConfig is no command: it stands for the names in Config.
	commandConfig = "Config"
)

var paletteCommands = map[string]paletteCommand{
	"Update":      {"release", "releases", "Installs a newer release this installation already has.", "type a version"},
	"Restart":     {"service", "services", "Stops a service and starts it again.", "type a service"},
	"Roll back":   {"release", "releases", "Goes back to an older release this installation still has.", "type a version"},
	"Restore":     {"backup", "backups", "Puts a backup back over what is there now.", "type a date or an id"},
	commandCopied: {"command", "commands", "Run in a shell: the console only copies them.", "type a command"},
	commandSecret: {"secret", "secrets", "Run in a shell, which asks for the value: the console takes no secret.", "type a name"},
	commandConfig: {"name", "names", "What the installation is set to, each with what it may be.", "type a name"},
}

// commandOf is the command an action is a target of, "" for one with none, and where
// it stands among the scope's.
func commandOf(a ConsoleAction) (string, int) {
	arg := func(i int) string {
		if i < len(a.Args) {
			return a.Args[i]
		}
		return ""
	}
	const last = 9
	switch {
	case a.CopyOnly && arg(0) == "secret":
		return commandSecret, last
	case a.CopyOnly && slices.Contains([]string{"stop", "start", "restart"}, arg(0)):
		return commandCopied, last
	case a.CopyOnly:
		return "", last
	case a.Service != "":
		return "Restart", 3
	case arg(0) == "rollback":
		return "Roll back", 4
	case a.Confirm != "":
		return "Restore", 5
	case arg(0) == "update" && arg(1) == "--check":
		return "", 6
	case arg(0) == "update" && arg(1) == "--stage":
		return "", 2
	case arg(0) == "update":
		return "Update", 1
	case isPrune(a):
		return "", 7
	}
	return "", 0
}

// paletteRows are the rows the palette can offer, each target its own, before they
// are put in groups or found by typing.
func (m *consoleModel) paletteRows() []paletteRow {
	var rows, copied []paletteRow
	a := m.acting
	if a != nil && (a.product != "" || len(a.actions) > 0) {
		// The scope's commands, or a row's of every installation's after
		// its review failed; every installation's are morzer's alone.
		rows, copied = m.actionRows(a, clean(a.product))
	}
	if a != nil && a.product == "" && m.selected == "" {
		rows = append(rows, m.neededRows()...)
	}
	if scope := clean(m.selected); m.selected != "" {
		rows = append(rows,
			paletteRow{group: scope, kind: paletteRead, name: "Run doctor", where: scope, key: "d", does: "runs doctor's checks, read only",
				run: m.openDoctor},
			paletteRow{group: scope, kind: paletteRead, name: "Read logs", where: scope, key: "l", does: "reads the end of every service's log, scrubbed",
				run: func() tea.Cmd { return m.readServiceLog(m.selected, "") }},
			paletteRow{group: scope, kind: paletteRead, name: "Read fleet rows", where: scope, does: "reads the rows on this installation's own targets",
				run: func() tea.Cmd { m.jumpTo(viewFleet); return m.request(panelFleet) }},
		)
	}
	rows = append(rows, copied...)
	if m.selected == "" && m.act.Offer != nil && len(m.checkable()) > 0 {
		r := paletteRow{group: "All installations", kind: paletteRead, name: "Check all for updates", where: "every installation",
			does: "runs update --check for each installation, one after another; installs nothing", run: m.checkEvery}
		if slices.ContainsFunc(m.pressable(), func(b button) bool { return b.key == "c" }) {
			// The key of the button that does it, where it is drawn.
			r.key = "c"
		}
		rows = append(rows, r)
	}
	if m.reads.Manager != nil {
		r := paletteRow{group: groupMorzer, kind: paletteRead, name: "Check for updates", where: "of morzer", also: "newer morzer",
			does: "asks GitHub for the newest morzer; installs nothing", run: func() tea.Cmd { return m.checkManager(true) }}
		if m.nav.view == viewMorzer {
			r.key = "c"
		}
		rows = append(rows, r)
	}
	if m.canSetUp() {
		rows = append(rows, paletteRow{group: groupMorzer, kind: paletteRead, name: m.setupTitle(), where: "an installation", also: "setup",
			does: "opens the setup: init, or rebuilding one from an export or a backup",
			run:  func() tea.Cmd { return m.goTo(place{product: m.selected, view: viewSetup}) }})
	}
	rows = append(rows, paletteRow{group: groupMorzer, kind: paletteView, name: viewNames[viewMorzer], where: "a place", also: "morzer theme version",
		does: "shows morzer's own version, and this console's settings, as :settings does",
		run:  func() tea.Cmd { m.jumpTo(viewMorzer); return m.readVisible(false) }})
	rows = append(rows, m.placeRows()...)
	// Morzer's own update is read with the scope's commands.
	at := func(r paletteRow) int { return slices.Index([]string{groupMorzer, goTo}, r.group) }
	slices.SortStableFunc(rows, func(a, b paletteRow) int { return at(a) - at(b) })
	return rows
}

// placeRows are the places and the installations, which typing finds.
func (m *consoleModel) placeRows() []paletteRow {
	var rows []paletteRow
	for i, v := range m.scopeTabs() {
		name := viewNames[v]
		if v == viewOverview && m.selected == "" {
			name = "All installations"
		}
		rows = append(rows, paletteRow{group: goTo, kind: paletteView, name: name, where: "a place", key: fmt.Sprint(i + 1), also: jumpAliases[v],
			does: "shows " + name + ", as :" + jumpAliases[v] + " does",
			run:  func() tea.Cmd { m.jumpTo(v); return m.readVisible(false) }})
	}
	if m.selected != "" {
		rows = append(rows, paletteRow{group: goTo, kind: paletteView, name: "All installations", where: "a place",
			does: "shows every installation, as :all does",
			run:  func() tea.Cmd { return m.goScope("") }})
	}
	for _, e := range m.entries {
		if e.Product != m.selected {
			rows = append(rows, paletteRow{group: goTo, kind: paletteView, name: clean(e.Product), where: "an installation",
				does: "shows " + clean(e.Product), run: func() tea.Cmd { return m.goScope(e.Product) }})
		}
	}
	rows = append(rows, m.configNames()...)
	if m.run != nil {
		rows = append(rows, paletteRow{group: goTo, kind: paletteView, name: actionTitle(clean(m.run.action.Label)), where: "a place",
			does: "shows the command in place, as :run does", run: m.openRun})
	}
	return rows
}

// actionRows are the commands the palette offers for the scope, each with the key of
// the button that reviews it, where one is drawn; those that are only copied apart.
func (m *consoleModel) actionRows(a *acting, group string) (rows, copied []paletteRow) {
	buttons := m.pressable()
	needed := m.settling()
	order := map[int]int{}
	for i, action := range a.actions {
		if action.Direct && action.Backup != "" {
			// A backup is verified in Backups (spec 0087 row 12).
			continue
		}
		r := paletteRow{group: group, kind: paletteRun, name: actionTitle(clean(action.Label)), where: group, line: clean(action.Line),
			also: clean(action.Label + " " + strings.Join(action.Args, " ")), does: clean(action.Does), action: i, needed: needed(action)}
		r.command, order[i] = commandOf(action)
		r.target = strings.TrimPrefix(strings.TrimPrefix(r.name, r.command+" "), "to ")
		r.cost = m.actionCost(a.product, action)
		switch {
		case r.name == "Back up":
			r.name = "Back up now" // as its button says it
		case action.Service != "":
			r.note = r.cost
		case isStage(action):
			if v, ok := m.newestFound(a.product); ok {
				// As its button does (spec 0088 row 9).
				r.name, r.does = "Update to "+clean(v.String()), "downloads it, then shows what the update would do"
			}
		}
		if b := action.Of; !b.IsZero() && r.command == "Restore" {
			r.target, r.cells = m.when(b.At.Time), m.backupCells(b)
			r.name, r.note = "Restore "+r.target, stripped(m.size(b.Size))
		}
		if isSelfUpdate(action) {
			if m.managerNewer() == "" {
				// In place already (row 36): nothing left to install.
				continue
			}
			r.group, r.where, r.command = groupMorzer, "", ""
		}
		for _, b := range buttons {
			if b.want != nil && b.want(action) {
				r.key = b.key
				break
			}
		}
		if action.CopyOnly {
			r.kind, r.note = paletteCopy, "copied, not run"
			copied = append(copied, r)
			continue
		}
		rows = append(rows, r)
	}
	slices.SortStableFunc(rows, func(a, b paletteRow) int { return order[a.action] - order[b.action] })
	st, _ := m.status()
	for _, r := range m.overviewRows() {
		for _, rec := range st.NeedsAttention {
			if r.key == prefixHeld+rec.ID {
				rows = append(rows, paletteRow{group: group, kind: paletteRead, name: "Show the held " + clean(string(rec.Type)), where: group, also: clean(rec.ID),
					does: clean(oneLine(rec.Remedy)), needed: true, run: m.overviewButtons(r)[0].press})
			}
		}
	}
	return rows, copied
}

// settling says which actions settle what needs a look in the installation in scope:
// those its rows' coloured buttons review, a start where it is stopped, and the secrets
// not set.
func (m *consoleModel) settling() func(ConsoleAction) bool {
	var wants []func(ConsoleAction) bool
	copies := func(arg string) func(ConsoleAction) bool {
		return func(a ConsoleAction) bool { return a.CopyOnly && len(a.Args) > 0 && a.Args[0] == arg }
	}
	for _, r := range m.overviewRows() {
		switch {
		case r.blank:
		case r.key == rowStopped:
			wants = append(wants, copies("start"))
		case r.key == rowUnset:
			wants = append(wants, copies("secret"))
		default:
			if bs := m.overviewButtons(r); r.level <= levelUpdate {
				if i := settles(bs); i >= 0 {
					wants = append(wants, bs[i].want)
				}
			}
		}
	}
	return func(a ConsoleAction) bool {
		return slices.ContainsFunc(wants, func(want func(ConsoleAction) bool) bool { return want(a) })
	}
}

// underCursor is the row the commands' cursor is on, by what it is: none while they are
// read and the cursor was not moved, as they land over what is there.
func (m *consoleModel) underCursor() (*acting, paletteRow) {
	a := m.acting
	if m.scene() != sceneCommands || a.cursor == 0 && !a.read || a.gone {
		return nil, paletteRow{}
	}
	if rows := m.paletteShown(); a.cursor < len(rows) {
		return a, rows[a.cursor]
	}
	return nil, paletteRow{}
}

// holdCursor keeps the commands' cursor on the row on, wherever a read moved it: what
// needs a look goes first, and Enter does the row chosen, not the one that took its
// place.
func (m *consoleModel) holdCursor(a *acting, on paletteRow) {
	if a == nil || m.acting != a || m.scene() != sceneCommands {
		return
	}
	i := indexOfRow(m.paletteShown(), on)
	if i < 0 {
		// Its place is another's now, of another installation maybe.
		a.gone, a.note, a.noteWarn = true, on.name+" is not there any more", true
		return
	}
	a.cursor = i
}

// id is what a row is, the same in whatever group it stands.
func (r paletteRow) id() string {
	if r.line != "" {
		return r.line
	}
	return fmt.Sprint(int(r.kind), "/", r.name, "/", r.where, "/", r.also)
}

// indexOfRow is where row on stands among rows, or, where it is gone, the first of its
// command's: once each of a command's targets needs a look, no row opens them.
func indexOfRow(rows []paletteRow, on paletteRow) int {
	if i := slices.IndexFunc(rows, func(r paletteRow) bool { return r.id() == on.id() }); i >= 0 || on.command == "" {
		return i
	}
	return slices.IndexFunc(rows, func(r paletteRow) bool { return r.command == on.command })
}

// neededRows are what settles what needs a look in any installation, with every
// installation in scope: its review is asked for as its button there asks. One with
// nothing to run, as an operation held, is opened.
func (m *consoleModel) neededRows() []paletteRow {
	var rows []paletteRow
	for _, in := range m.installations() {
		product := clean(in.entry.Product)
		for _, n := range m.needsOf(in) {
			i := settles(n.buttons)
			if n.level == levelFail && len(n.buttons) == 0 {
				rows = append(rows, paletteRow{group: groupNeeds, kind: paletteView, name: "Open " + product, note: clean(oneLine(n.what)), where: product, needed: true,
					does: "shows " + product + ", with what clears it", run: func() tea.Cmd { return m.openIn(in.entry.Product, viewOverview) }})
			}
			if i >= 0 {
				b := n.buttons[i]
				rows = append(rows, paletteRow{group: groupNeeds, kind: paletteRead, name: clean(b.label), note: product, where: product, needed: true, asks: true,
					does: "in " + product + ": " + clean(oneLine(n.what)), run: b.press})
			}
		}
	}
	return rows
}

// opening is the row that opens command's targets, how many of them beside it.
func (m *consoleModel) opening(command, group string, targets int) paletteRow {
	of := paletteCommands[command]
	r := paletteRow{group: group, kind: paletteOpen, name: command + " ...", command: command, does: of.does,
		note: fmt.Sprintf("%d %s", targets, of.many)}
	switch command {
	case commandCopied:
		r.note = "copied, not run"
	case commandSecret:
		r.note, r.needed = fmt.Sprintf("%d not set", targets), true
	}
	return r
}

// byCommand are the targets of each command.
func byCommand(rows []paletteRow) map[string][]paletteRow {
	out := map[string][]paletteRow{}
	for _, r := range rows {
		if r.command != "" {
			out[r.command] = append(out[r.command], r)
		}
	}
	return out
}

// targetsOf are the rows of command.
func targetsOf(rows []paletteRow, command string) []paletteRow {
	return slices.DeleteFunc(slices.Clone(rows), func(r paletteRow) bool { return r.command != command })
}

// folded are the rows before anything is typed: what needs a look first, then one for
// each command (spec 0087 rows 9 and 10).
func (m *consoleModel) folded(rows []paletteRow) []paletteRow {
	var needs, rest []paletteRow
	opened, of := map[string]bool{}, byCommand(rows)
	for _, r := range rows {
		if r.group == goTo {
			continue
		}
		targets := []paletteRow{r}
		if r.command != "" {
			targets = of[r.command]
		}
		fold := len(targets) > 1
		if r.needed && (!fold || r.command != commandSecret) {
			n := r
			n.group = groupNeeds
			needs = append(needs, n)
		}
		all := !slices.ContainsFunc(targets, func(t paletteRow) bool { return !t.needed })
		switch {
		case fold && all && r.command == commandSecret && !opened[r.command]:
			needs = append(needs, m.opening(r.command, groupNeeds, len(targets)))
		case all || opened[r.command]:
			// Each stands above already.
		case fold:
			rest = append(rest, m.opening(r.command, r.group, len(targets)))
		default:
			rest = append(rest, r)
		}
		opened[r.command] = r.command != ""
	}
	return append(needs, rest...)
}

// matched are the rows typed names, at most targetsShown of one command, and how many
// it names (spec 0087 row 11).
func (m *consoleModel) matched(rows []paletteRow, typed string) ([]paletteRow, int) {
	rows = slices.DeleteFunc(slices.Clone(rows), func(r paletteRow) bool { return !r.named(typed) })
	// What begins with it first: 'ser' is Services before 'Restart every service'.
	begins := strings.ToLower(strings.TrimSpace(typed))
	later := func(r paletteRow) int {
		if strings.HasPrefix(strings.ToLower(r.name), begins) || strings.HasPrefix(strings.ToLower(r.also), begins) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(rows, func(a, b paletteRow) int { return later(a) - later(b) })
	var out []paletteRow
	seen, of := map[string]int{}, byCommand(rows)
	for _, r := range rows {
		if r.command == "" {
			out = append(out, r)
			continue
		}
		seen[r.command]++
		if seen[r.command] <= targetsShown {
			out = append(out, r)
		}
		if more := len(of[r.command]) - targetsShown; seen[r.command] == targetsShown && more > 0 {
			open := m.opening(r.command, r.group, more)
			open.note = fmt.Sprintf("%d more", more)
			out = append(out, open)
		}
	}
	return out, len(rows)
}

// named says typed finds the row: by its name, or by the command it runs.
func (r paletteRow) named(typed string) bool {
	return strings.Contains(strings.ToLower(r.name+" "+r.also), strings.ToLower(strings.TrimSpace(typed)))
}

// paletteShown are the rows the palette draws: one command's targets where it is
// opened, what was typed finds, or every command in its group.
func (m *consoleModel) paletteShown() []paletteRow {
	rows, _ := m.paletteFound()
	return rows
}

// paletteFound is paletteShown, and how many rows what was typed finds.
func (m *consoleModel) paletteFound() ([]paletteRow, int) {
	a, rows := m.acting, m.paletteRows()
	switch {
	case a.command != "":
		rows = slices.DeleteFunc(targetsOf(rows, a.command), func(r paletteRow) bool { return !r.named(a.typed) })
		return rows, len(rows)
	case strings.TrimSpace(a.typed) != "":
		return m.matched(rows, a.typed)
	}
	return m.folded(rows), 0
}

// openCommand lists the targets of the command r opens in the commands' place, found by
// what was typed.
func (a *acting) openCommand(r paletteRow) {
	a.outer, a.outerOn, a.typed = a.typed, r, typedOf(a.typed, r.command)
	a.command, a.cursor, a.text, a.note = r.command, 0, 0, ""
}

// typedOf is what of the text typed finds a target of command: what is not the
// command's own name.
func typedOf(text, command string) string {
	typed, name := strings.ToLower(strings.TrimSpace(text)), strings.ToLower(command)
	rest, whole := strings.CutPrefix(typed, name)
	switch {
	case whole && (rest == "" || rest[0] == ' '):
		return strings.TrimSpace(rest)
	case strings.HasPrefix(name, typed):
		return ""
	}
	return text
}

// paletteKey is a key while the palette is open: typing filters, the arrows
// move, Enter does the row, tab copies its command.
func (m *consoleModel) paletteKey(k string) tea.Cmd {
	a := m.acting
	rows := m.paletteShown()
	gone := a.gone
	if gone && k != "ctrl+c" {
		a.gone, a.note = false, ""
	}
	defer func(was int) {
		if a.cursor != was {
			a.text = 0
		}
	}(a.cursor)
	switch k {
	case "ctrl+c":
		return m.quit()
	case "esc":
		if a.command != "" {
			a.command, a.typed, a.text, a.note = "", a.outer, 0, ""
			a.cursor = max(0, indexOfRow(m.paletteShown(), a.outerOn))
			return nil
		}
		m.closeAct()
		return nil
	case "up", "ctrl+k":
		a.cursor = max(0, a.cursor-1)
		return nil
	case "down", "ctrl+j":
		a.cursor = max(0, min(len(rows)-1, a.cursor+1))
		return nil
	case "pgup":
		a.cursor = max(0, a.cursor-m.height/2)
		return nil
	case "pgdown":
		a.cursor = max(0, min(len(rows)-1, a.cursor+m.height/2))
		return nil
	case "ctrl+d":
		// Every letter is typed, J and K among them.
		m.scrollPreview(1)
		return nil
	case "ctrl+u":
		m.scrollPreview(-1)
		return nil
	case "tab":
		if a.cursor < len(rows) && rows[a.cursor].line != "" && !gone {
			return m.copyLine(rows[a.cursor].line)
		}
		return nil
	case "enter":
		if gone || a.cursor >= len(rows) || (a.onActions || a.want != nil) && !a.read {
			// Asked for by a key, its command is still to come.
			return nil
		}
		r := rows[a.cursor]
		switch r.kind {
		case paletteView, paletteRead:
			m.closeAct()
			return r.run()
		case paletteCopy:
			return m.copyLine(r.line)
		case paletteOpen:
			a.openCommand(r)
			return nil
		default:
			return m.startReview(r.action)
		}
	}
	if typed, ok := typeInto(a.typed, k); ok {
		a.typed, a.cursor, a.text = typed, 0, 0
	}
	return nil
}

// copyLine puts a line on the clipboard, by OSC 52 where the terminal
// takes it, and says so: under what the palette's row does, or above the list.
func (m *consoleModel) copyLine(line string) tea.Cmd { return m.copyAs("copied: "+line, line) }

// copyAs copies text and says so in said's words: a log in full would take the list
// it is said over.
func (m *consoleModel) copyAs(said, text string) tea.Cmd {
	if a := m.held(); a != nil {
		a.note, a.noteWarn = said, false
	} else {
		m.outcome, m.outcomeOK = said, true
	}
	return tea.SetClipboard(text)
}

// paletteLines are the commands, width wide, and the row each line draws, -1 for one
// that draws none.
func (m *consoleModel) paletteLines(width int) (lines []string, rowOf []int) {
	p, g, a := m.palette, m.g(), m.acting
	add := func(row int, l string) { lines, rowOf = append(lines, l), append(rowOf, row) }
	rows := m.paletteShown()
	a.cursor = max(0, min(a.cursor, len(rows)-1))
	grouped := a.command == "" && strings.TrimSpace(a.typed) == ""
	cols, drawn := m.paletteTable(rows, grouped)
	line := m.tableLine(cols, drawn, width)
	if titled(cols) && len(rows) > 0 {
		titles := make([]string, len(cols))
		for i, c := range cols {
			titles[i] = c.title
		}
		add(-1, "     "+p.Secondary(line(titles)))
	}
	group := ""
	for i, r := range rows {
		if grouped && r.group != group {
			if group = r.group; i > 0 && m.roomy() && m.placesFit() {
				add(-1, "")
			}
			add(-1, "  "+p.Secondary(clean(group)))
		}
		text := "     " + line(drawn[i].cells)
		if i == a.cursor && !a.gone {
			text = m.chosenRow(text, width, true)
		}
		add(i, text)
	}
	say := func(l string) {
		if len(lines) > 0 && m.roomy() {
			add(-1, "")
		}
		add(-1, "  "+l)
	}
	switch {
	case !a.read:
		say(p.Secondary("reading what may be done" + g.more))
	case a.err != nil:
		say(p.Fail(p.Symbols.Fail + " cannot list the commands: " + clean(oneLine(a.err.Error()))))
	case len(rows) == 0:
		say(p.Secondary("nothing matches"))
	case grouped:
		say(p.Secondary("Places and installations come up as you type."))
	}
	return lines, rowOf
}

// paletteTable is how the commands are laid out: a target in the columns its own list
// has, and any other row its name, what is beside it, and its key.
func (m *consoleModel) paletteTable(rows []paletteRow, grouped bool) ([]column, []row) {
	p, a := m.palette, m.acting
	_, going := m.going()
	out := make([]row, len(rows))
	if a.command != "" && !slices.ContainsFunc(rows, func(r paletteRow) bool { return len(r.cells) == 0 }) {
		for i, r := range rows {
			out[i].cells = r.cells
		}
		return m.backupColumns(), out
	}
	for i, r := range rows {
		name, tone := r.name, p.Text
		if a.command != "" {
			name = r.target
		}
		if going && (r.kind == paletteRun || r.asks) {
			// One at a time (spec 0085 row 17).
			tone = p.Faint
		}
		note := r.note
		if note == "" && !grouped && a.command == "" {
			note = r.where
		}
		out[i].cells = []string{tone(clean(name)), p.Secondary(clean(note)), p.Secondary(r.key)}
	}
	return []column{{least: firstCol + 2, flex: true}, {flex: true}, {right: true}}, out
}

// paletteDrawn is the palette in r, its rows scrolled to keep the cursor's in
// view, and the row each line draws. One function, so a click lands on the row
// drawn (spec 0085 row 21).
func (m *consoleModel) paletteDrawn(r rect) (out []string, rowAt []int) {
	out = m.listTop(r)
	if m.outcome != "" {
		// The detail that would say it is this one's, as after a setup.
		out = append(out, "  "+m.outcomeLine())
		if m.roomy() {
			out = append(out, "")
		}
	}
	rowAt = slices.Repeat([]int{-1}, len(out))
	lines, rowOf := m.paletteLines(r.w)
	height := max(1, r.h-len(out))
	at := slices.Index(rowOf, m.acting.cursor)
	if at >= 0 && !slices.ContainsFunc(rowOf[at+1:], func(row int) bool { return row >= 0 }) {
		// On the last row, what is said under it is in view too.
		at = len(lines) - 1
	}
	first := max(0, min(at+1-height, len(lines)-height))
	last := min(len(lines), first+height)
	return append(out, lines[first:last]...), append(rowAt, rowOf[first:last]...)
}

// paletteDetail is what the row under the cursor does, costs and runs (row 13).
func (m *consoleModel) paletteDetail(width int) (title, right string, lines []string) {
	p, a := m.palette, m.acting
	say := func(tone func(string) string, text string) {
		for _, l := range ui.Wrap(clean(text), width) {
			lines = append(lines, tone(l))
		}
	}
	rows := m.paletteShown()
	if a.cursor >= len(rows) || a.gone {
		return "Commands", "", m.actNote(width)
	}
	r := rows[a.cursor]
	if r.does != "" {
		say(p.Text, capital(r.does))
	}
	if r.kind == paletteOpen {
		return r.command, "", append(append(lines, m.openingLines(r, width)...), m.actNote(width)...)
	}
	if r.cost != "" {
		say(p.Secondary, r.cost)
	}
	switch r.kind {
	case paletteRead:
		if r.asks {
			lines = append(lines, "")
			say(p.Secondary, "You see the plan before anything runs.")
		}
	case paletteCopy:
		lines = append(lines, "")
		say(p.Warn, p.Symbols.Warn+" not run from the console: enter copies it")
	case paletteRun:
		lines = append(lines, "")
		if action := a.actions[r.action]; action.Direct {
			say(p.Secondary, "It changes nothing, so it runs at once.")
		} else {
			say(p.Secondary, "You see the plan before anything runs.")
		}
	}
	if r.line != "" {
		// Whole, wrapped: a command cut short is not the one it runs.
		lines = append(lines, "")
		say(p.Secondary, "$ "+r.line)
	}
	return r.name, "", append(lines, m.actNote(width)...)
}

// openingLines are what a row that opens has: how many targets it lists, the first of
// them, and what comes next.
func (m *consoleModel) openingLines(r paletteRow, width int) []string {
	p, of := m.palette, paletteCommands[r.command]
	typed := typedOf(m.acting.typed, r.command)
	targets := slices.DeleteFunc(targetsOf(m.paletteRows(), r.command), func(t paletteRow) bool { return !t.named(typed) })
	names := make([]string, len(targets))
	for i, t := range targets {
		names[i] = clean(t.target)
	}
	what := strings.Join(names, ", ")
	if r.command == "Restore" && len(names) > 0 {
		what = "the newest from " + names[0]
	}
	fact := m.fact(capital(of.many), p.Text(fmt.Sprint(len(targets)))+p.Secondary("  "+what))
	next := "You pick the " + of.one + " next, then see the plan."
	if r.command == commandConfig {
		next = "You pick the name next, and Config opens on it."
	}
	if len(targets) > 0 && targets[0].kind == paletteCopy {
		next = "You pick the " + of.one + " next, and enter copies its command."
	}
	return []string{"", ui.Truncate(fact, width, m.g().more), "", p.Secondary(next)}
}

// actionCost is what an action costs, where the journal says: a restart's
// downtime from its last run, a restore's data age from the newest backup.
func (m *consoleModel) actionCost(product string, a ConsoleAction) string {
	switch {
	case a.Service != "":
		if d, ok := m.lastRestart(product, a.Service); ok {
			return about(d) + " down"
		}
	case !a.Of.IsZero():
		return "data back " + ui.Age(m.now().Sub(a.Of.At.Time))
	case len(a.Args) > 0 && a.Args[0] == "restore":
		if st, ok := m.statusOf(product); ok && st.LastBackup != nil {
			return "data back " + ui.Age(m.now().Sub(st.LastBackup.At.Time))
		}
	}
	return ""
}

// cursorServiceName is the service under the Services list's cursor, where
// that list is shown.
func (m *consoleModel) cursorServiceName() string {
	if m.nav.view != viewServices {
		return ""
	}
	if svc, ok := m.cursorService(); ok && !svc.OneOff {
		return svc.Name
	}
	return ""
}

// historyOf is product's journal, as the console's read last had it, whichever
// installation is the scope.
func (m *consoleModel) historyOf(product string) []domain.OperationRecord {
	own, read := m.peek(panelKey{product, panelHistory}).value.(ops.History)
	all, _ := m.peek(panelKey{"", panelAllHistory}).value.(perInstallation[ops.History])
	if h, ok := all.values[product]; ok && (m.selected == "" || !read) {
		return h.Operations
	}
	return own.Operations
}

// about is an estimate: a time some earlier run took.
func about(d time.Duration) string {
	if d < time.Second {
		return clock(d)
	}
	return "~" + clock(d)
}

// clock is a time as the console writes every one of them (spec 0086 row 11):
// '<1 s', whole seconds, m:ss, then '2 h 10 m'.
func clock(d time.Duration) string {
	if d < time.Second {
		return "<1 s"
	}
	switch d = d.Round(time.Second); {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%d h %d m", int(d.Hours()), int(d.Minutes())%60)
}
