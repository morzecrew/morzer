package tty

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
)

// The button row under the tabs (spec 0085 §5.2, rows 6 and 7): what the
// tab and its chosen row can do, each with its key. A command is reviewed
// as the palette reviews it; a button with nothing to act on is not drawn.

// button is one button: what it says, its key and the verb the status bar
// gives that key, and what pressing it does. want is the command a button
// reviews, so the palette can name the key beside it. main is the one drawn on
// the accent: the tab's own action, or in a box the one Enter presses. unlit is
// that one's key in a box while Enter presses another; over is the pointer on it.
type button struct {
	label, key, verb  string
	unlit             string
	main, faint, over bool
	press             func() tea.Cmd
	want              func(ConsoleAction) bool
}

// argsAre is the allowlisted command whose arguments are args.
func argsAre(args ...string) func(ConsoleAction) bool {
	return func(a ConsoleAction) bool { return !a.CopyOnly && slices.Equal(a.Args, args) }
}

// buttons are the shown tab's buttons, ctrl+p's last.
func (m *consoleModel) buttons() []button {
	if m.settingUp != nil {
		return nil
	}
	var out []button
	sym := m.palette.Symbols
	st, ok := m.status()
	installed := ok && st.CurrentRelease != nil && m.selected != ""
	product := m.selected
	row, chosen := m.currentRow(int(m.nav.view))
	if every := m.selected == "" && chosen; every && m.nav.view != viewOverview && m.nav.view != viewActivity {
		// A row of every installation's acts on its own.
		product = row.product
		s, ok := m.summaries().values[product]
		installed = ok && s.Current != nil
	}
	// review is a button that reviews the one command want names.
	review := func(label, key, verb, filter string, want func(ConsoleAction) bool) {
		if !installed || m.act.Offer == nil {
			return
		}
		b := button{label: label, key: key, verb: verb, want: want,
			press: func() tea.Cmd { return m.reviewOf(product, filter, want) }}
		if _, ok := m.going(); ok {
			// One at a time (row 17): drawn faint, and pressed, reviewOf
			// says which runs.
			b.faint = true
		}
		out = append(out, b)
	}
	other := func(label, key, verb string, press func() tea.Cmd) {
		out = append(out, button{label: label, key: key, verb: verb, press: press})
	}
	copyOf := func(label, line string) {
		other(label, "y", "copy", func() tea.Cmd { return m.copyLine(line) })
	}
	switch m.nav.view {
	case viewOverview:
		if !installed {
			break
		}
		if s := st.StagedRelease; s != nil {
			v := s.Version.String()
			review(sym.Update+" Update to "+v, "u", "update", "update to "+v, argsAre("update", "--to="+v))
		}
		review("Back up now", "b", "back up", "backup", argsAre("backup"))
		if r := st.PreviousRelease; r != nil {
			v := r.Version.String()
			review("Roll back to "+v, "z", "roll back", "rollback to "+v, argsAre("rollback", "--to="+v))
		}
		if svc := onlyService(st); svc != "" {
			review("Restart "+svc, "R", "restart", "restart "+svc, func(a ConsoleAction) bool { return a.Service == svc })
		}
	case viewServices:
		svc, ok := m.cursorService()
		if !ok || svc.OneOff {
			break
		}
		name := svc.Name
		review("Restart "+name, "R", "restart", "restart "+name, func(a ConsoleAction) bool { return a.Service == name })
		if m.selected == "" {
			other("Full log", "l", "log", func() tea.Cmd { return m.openLogIn(svc) })
		} else {
			other("Full log", "l", "log", m.openServiceLog)
		}
		if svc.Image != "" {
			copyOf("Copy image", svc.Image)
		}
	case viewReleases:
		if chosen && row.key == managerKey {
			// morzer's own (row 34, §5.8).
			if m.managerNewer() != "" && m.act.Offer != nil {
				b := button{label: sym.Update + " Update morzer", key: "u", verb: "update", want: isSelfUpdate, press: m.updateMorzer}
				_, b.faint = m.going()
				out = append(out, b)
			}
			if m.reads.Manager != nil {
				other("Check for a newer morzer", "c", "check", func() tea.Cmd { return m.checkManager(true) })
			}
			break
		}
		download := func() {
			if ch := m.channelOf(product); ch != "" {
				review(sym.Download+" Download "+ch, "u", "download", "download "+ch, argsAre("update", "--stage"))
			}
		}
		switch v, newer := m.newerRelease(product); {
		case m.selected != "":
			if chosen && row.key == foundKey(product) {
				download()
			}
		case newer:
			review(sym.Update+" Update to "+v, "u", "update", "update to "+v, argsAre("update", "--to="+v))
		case chosen:
			download()
		}
		if e, ok := m.chosenRelease(); ok && installed {
			switch v, current := e.Version.String(), st.CurrentRelease.Version; {
			case current.LessThan(e.Version):
				review(sym.Update+" Update to "+v, "u", "update", "update to "+v, argsAre("update", "--to="+v))
			case e.Version.LessThan(current):
				review("Roll back to "+v, "u", "roll back", "rollback to "+v, argsAre("rollback", "--to="+v))
			}
		}
		if m.selected != "" {
			review("Check for updates", "c", "check", "check for updates", argsAre("update", "--check"))
		} else if m.act.Offer != nil && len(m.checkable()) > 0 {
			other("Check every installation", "c", "check", m.checkEvery)
			if _, going := m.going(); going {
				// One at a time (row 17), drawn as every button that
				// would start a run is.
				out[len(out)-1].faint = true
			}
		}
	case viewBackups:
		review("Back up now", "b", "back up", "backup", argsAre("backup"))
		id := ""
		switch s, ok := m.statusOf(row.product); {
		case chosen && m.selected != "":
			id = row.key
		case chosen && ok && s.LastBackup != nil:
			// Every installation's: its newest backup.
			id = s.LastBackup.ID
		}
		if id != "" {
			// Row 7: e restores the chosen backup, once its field is
			// typed (row 37); v verifies it, with no review (row 32).
			review("Restore", "e", "restore", "restore "+id, func(a ConsoleAction) bool { return a.Backup == id && a.Confirm != "" })
			review("Verify", "v", "verify", "verify "+id, func(a ConsoleAction) bool { return a.Backup == id && a.Direct })
			copyOf("Copy id", id)
		}
	case viewActivity:
		row, ok := m.currentRow(int(viewActivity))
		switch {
		case ok && row.key == runRowKey:
			other("Open the run", "o", "open", m.openRun)
		case ok:
			_, id, _ := strings.Cut(row.key, "/")
			copyOf("Copy id", id)
		}
	case viewFleet:
		if m.selected != "" {
			other("Read the rows again", "f", "read", func() tea.Cmd { return m.request(panelFleet) })
		}
		if row, ok := m.currentRow(int(viewFleet)); ok {
			copyOf("Copy row", stripped(strings.Join(row.cells, "  ")))
		}
	}
	// The tab's own action is its first, but a copy or one that waits.
	if len(out) > 0 && out[0].key != "y" && !out[0].faint {
		out[0].main = true
	}
	more := "⋯ More"
	if !m.palette.Unicode {
		more = "... More"
	}
	out = append(out, button{label: more, key: "ctrl+p", verb: "commands", press: m.openAct})
	// What does not fit goes, the last first; More stays, with every
	// command behind it.
	for len(out) > 1 && buttonsWidth(m, out) > m.mainWidth() {
		out = slices.Delete(out, len(out)-2, len(out)-1)
	}
	return out
}

// buttonsWidth is the cells bs take on their line, a cell apart.
func buttonsWidth(m *consoleModel, bs []button) int {
	w := len(bs) - 1
	for _, b := range bs {
		w += ui.Width(m.press(b))
	}
	return w
}

// press is b drawn: faint, the tab's own on the accent, or on the button
// ground.
func (m *consoleModel) press(b button) string {
	label := clean(b.label)
	if b.key != "" {
		label += "  " + b.key
	}
	if b.faint {
		return m.palette.PressFaint(label)
	}
	if b.over && !b.main {
		return m.palette.PressOver(label)
	}
	return m.palette.Press(label, b.main)
}

// lit is a box's buttons with the light on the one at is, or on none at -1:
// it is on the accent and alone says enter, since Enter presses it (row 61).
// Every key takes the same cells, so nothing shifts as the light moves. With
// colour off a mark stands for the light.
func (m *consoleModel) lit(bs []button, at int) []button {
	bs = slices.Clone(bs)
	for i := range bs {
		b, mark := &bs[i], "  "
		b.main = i == at
		switch {
		case b.main:
			b.key, mark = "enter", "› "
			if !m.palette.Unicode {
				mark = "> "
			}
		case b.key == "enter":
			b.key = b.unlit
		}
		b.key = fmt.Sprintf("%5s", b.key)
		if !m.palette.Colour {
			b.label = mark + b.label
		}
	}
	return bs
}

// buttonsDrawn says the button row is on screen, so its keys press it: not
// under the setup, nor while the rail alone is drawn, nor below the least
// size, where only that the console needs more is.
func (m *consoleModel) buttonsDrawn() bool {
	return m.fits() && m.settingUp == nil && m.layout().main.w > 0
}

// onlyService is an installation's one service, where it has only one.
func onlyService(st ops.Status) string {
	var names []string
	for _, svc := range st.Services {
		if !svc.OneOff && !slices.Contains(names, svc.Name) {
			names = append(names, svc.Name)
		}
	}
	if len(names) == 1 {
		return names[0]
	}
	return ""
}

// chosenRelease is the scope's release under the Releases list's cursor.
func (m *consoleModel) chosenRelease() (ops.ReleaseEntry, bool) {
	row, ok := m.currentRow(int(viewReleases))
	if !ok || row.product != m.selected {
		return ops.ReleaseEntry{}, false
	}
	for _, r := range m.machineReleases() {
		if r.product == row.product && row.key == r.product+"/"+r.entry.Version.String() {
			return r.entry, true
		}
	}
	return ops.ReleaseEntry{}, false
}

// buttonLine is the buttons, a cell apart, and the columns each takes from
// the line's start, for a click.
func (m *consoleModel) buttonLine() (string, [][2]int) {
	return m.pressLine(m.buttons())
}
