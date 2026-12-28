package tty

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// The detail's buttons (spec 0086 row 9): what can be done with the row under
// the cursor, each with its key. A command is reviewed as the palette reviews
// it; a button with nothing to act on is not drawn.

// button is one button: what it says, its key, and what pressing it does. want
// is the command a button reviews, so the palette can name the key beside it.
// main is the one Enter presses, drawn on the accent. unlit is that one's key in
// a box while Enter presses another; over is the pointer on it.
type button struct {
	label, key        string
	unlit             string
	main, faint, over bool
	// inRow is one on an open row's ground.
	inRow bool
	// needed is the one that settles what its row needs a look for.
	needed bool
	press  func() tea.Cmd
	want   func(ConsoleAction) bool
	// command is the one it reviews, with what it acts on: 'restore bkp_1'.
	command string
}

// argsAre is the allowlisted command whose arguments are args.
func argsAre(args ...string) func(ConsoleAction) bool {
	return func(a ConsoleAction) bool { return !a.CopyOnly && slices.Equal(a.Args, args) }
}

// buttons are those the detail draws: a question's, or the row's.
func (m *consoleModel) buttons() []button {
	switch m.scene() {
	case sceneReview:
		return m.reviewButtons()
	case sceneField:
		return m.fieldButtons()
	case sceneQuit:
		return m.quitButtons()
	case sceneValue:
		return m.valueButtons()
	case sceneCommands, sceneKeys:
		return nil
	}
	return m.placeButtons()
}

// placeButtons are those of the row under the cursor.
func (m *consoleModel) placeButtons() []button {
	if m.nav.view == viewRun {
		return m.runButtons()
	}
	r, ok := m.currentRow(m.listID())
	if !ok {
		return m.viewButtons()
	}
	switch m.nav.view {
	case viewMorzer:
		return m.managerButtons(r)
	case viewConfig:
		return m.configButtons(r)
	case viewSetup:
		return m.setupButtons()
	case viewOverview:
		if m.selected == "" {
			return m.installationButtons(r.product)
		}
		return m.overviewButtons(r)
	}
	return m.viewButtons()
}

// pressable are the buttons a key presses from any column: the row's, and on an
// installation's Overview its release's too, whatever row is chosen, so u, b, z
// and c do there what they always did.
func (m *consoleModel) pressable() []button {
	if !m.fits() || !m.placesFit() && m.focused() == paneRail {
		// Not drawn: the console needs more room, or the places are over
		// the row they act on.
		return nil
	}
	out := append(slices.Clip(m.placeButtons()), m.readyButton()...)
	if m.nav.view != viewOverview || m.selected == "" {
		return out
	}
	more := m.releaseButtons()
	if st, ok := m.status(); ok {
		if svc := onlyService(st); svc != "" {
			more = append(more, m.restartButton(svc)...)
		}
	}
	return append(slices.Clone(out), more...)
}

// commandButton is a button that reviews the one command want names, none where
// the installation has no release or the console only observes. One at a time
// (spec 0085 row 17): faint while a run goes, and pressed, reviewOf says which.
func (m *consoleModel) commandButton(product, label, key, filter string, want func(ConsoleAction) bool) []button {
	if m.act.Offer == nil || !m.hasRelease(product) {
		return nil
	}
	b := button{label: label, key: key, want: want, command: filter, press: func() tea.Cmd { return m.reviewOf(product, filter, want) }}
	_, b.faint = m.going()
	return []button{b}
}

// hasRelease says product runs one, as its status or its summary has it.
func (m *consoleModel) hasRelease(product string) bool {
	if product != "" && product == m.selected {
		st, ok := m.status()
		return ok && st.CurrentRelease != nil
	}
	s, ok := m.summaries().values[product]
	return ok && s.Current != nil
}

func (m *consoleModel) copyButton(label, line string) []button {
	return []button{{label: label, key: "y", press: func() tea.Cmd { return m.copyLine(line) }}}
}

func (m *consoleModel) restartButton(svc string) []button {
	return m.commandButton(m.selected, "Restart", "R", "restart "+svc, func(a ConsoleAction) bool { return a.Service == svc })
}

func (m *consoleModel) checkButton() []button {
	return m.commandButton(m.selected, "Check for updates", "c", "check for updates", argsAre("update", "--check"))
}

func (m *consoleModel) backupButton(product string) []button {
	return m.commandButton(product, "Back up now", "b", "backup", argsAre("backup"))
}

// newerButton updates product to the newer release it holds, or downloads what
// its channel points at.
func (m *consoleModel) newerButton(product string) []button {
	here, held := m.newerRelease(product)
	if v, ok := m.newestFound(product); ok && (!held || here.LessThan(v)) {
		if bs := m.fetchButton(product, v.String()); len(bs) > 0 {
			return bs
		}
	}
	if held {
		v := here.String()
		return m.commandButton(product, "Update to "+v, "u", "update to "+v, argsAre("update", "--to="+v))
	}
	return m.downloadButton(product)
}

func (m *consoleModel) downloadButton(product string) []button {
	ch := m.channelOf(product)
	if ch == "" {
		return nil
	}
	return m.commandButton(product, "Download "+ch, "u", "download "+ch, argsAre("update", "--stage"))
}

// releaseButtons are the Release row's of the installation chosen.
func (m *consoleModel) releaseButtons() []button {
	st, ok := m.status()
	if !ok {
		return nil
	}
	var out []button
	if v, found := m.newerFound(m.selected, st.StagedRelease); found {
		out = m.fetchButton(m.selected, v)
	} else if s := st.StagedRelease; s != nil {
		v := s.Version.String()
		out = m.commandButton(m.selected, "Update to "+v, "u", "update to "+v, argsAre("update", "--to="+v))
	}
	if r := st.PreviousRelease; r != nil {
		v := r.Version.String()
		out = append(out, m.commandButton(m.selected, "Roll back to "+v, "z", "rollback to "+v, argsAre("rollback", "--to="+v))...)
	}
	out = append(out, m.checkButton()...)
	return append(out, m.backupButton(m.selected)...)
}

// overviewButtons are those of a row of an installation's Overview.
func (m *consoleModel) overviewButtons(r row) []button {
	other := func(label, key string, press func() tea.Cmd) []button {
		return []button{{label: label, key: key, press: press}}
	}
	logs := other("Read logs", "l", func() tea.Cmd { return m.readServiceLog(m.selected, "") })
	doctor := other("Run doctor", "d", m.openDoctor)
	doctor[0].faint = m.peek(panelKey{m.selected, panelDoctor}).pending
	st, _ := m.status()
	_, of, _ := strings.Cut(r.key, "/")
	switch overviewKind(r.key) {
	case rowRelease:
		if bs := m.releaseButtons(); len(bs) > 0 {
			return bs
		}
		return m.commandsButton()
	case prefixService:
		for _, svc := range st.Services {
			if serviceKey(svc) == of {
				return m.serviceButtons(m.selected, svc)
			}
		}
		return logs
	case prefixCheck:
		return append(logs, doctor...)
	case rowStatus:
		return append(doctor, button{label: "Read again", key: "r", press: m.refresh})
	case prefixHeld:
		for _, rec := range st.NeedsAttention {
			if rec.ID == of && rec.Remedy != "" {
				logs = append(logs, m.copyButton("Copy what clears it", rec.Remedy)...)
			}
		}
		return append(other("Show what it did", "", func() tea.Cmd {
			m.push(r.label)
			m.drillToOperation(m.selected + "/" + of)
			return m.readVisible(false)
		}), logs...)
	case prefixProblem:
		return append(doctor, logs...)
	case rowStopped, rowUnset:
		return m.commandsButton()
	case rowBackup:
		out := m.backupButton(m.selected)
		if b := st.LastBackup; b != nil {
			out = append(out, m.backupButtons(b.ID)...)
		}
		return out
	case rowConfig:
		return append(other("Open config", "", func() tea.Cmd { return m.openConfig(rowFiles) }),
			button{label: "Compare again", key: "r", press: m.refresh})
	case rowSync:
		return m.syncButtons()
	case rowDoctor:
		if _, ok := m.peek(panelKey{m.selected, panelDoctor}).value.(ops.DoctorReport); ok {
			doctor[0].label = "Run again"
			return append(doctor, button{label: "Read in full", press: func() tea.Cmd { return m.openLog(logView{kind: logDoctor, product: m.selected}) }})
		}
		return doctor
	case rowChannel:
		return m.channelButtons()
	case rowAbout:
		if st.InstallationID == "" {
			return m.copyButton("Copy name", m.selected)
		}
		return m.copyButton("Copy ID", st.InstallationID)
	}
	return nil
}

// commandsButton opens the palette, where a row's own commands are typed.
func (m *consoleModel) commandsButton() []button {
	return []button{{label: "Commands", key: "ctrl+p", press: m.openAct}}
}

// serviceButtons are a service's of product, in Services and on the Overview.
func (m *consoleModel) serviceButtons(product string, svc ports.ServiceState) []button {
	var out []button
	if !svc.OneOff {
		name := svc.Name
		out = m.commandButton(product, "Restart", "R", "restart "+name, func(a ConsoleAction) bool { return a.Service == name })
		out = append(out, button{label: "Read log", key: "l", press: func() tea.Cmd { return m.readServiceLog(product, name) }})
	}
	if svc.Image != "" {
		out = append(out, m.copyButton("Copy image", svc.Image)...)
	}
	if len(out) == 0 {
		out = m.copyButton("Copy name", svc.Name)
	}
	return out
}

// backupButtons are a backup's of the installation chosen: verify it, with no
// review (spec 0085 row 32), and restore it, once its field is typed (row 37).
func (m *consoleModel) backupButtons(id string) []button {
	out := m.commandButton(m.selected, "Verify", "v", "verify "+id, func(a ConsoleAction) bool { return a.Backup == id && a.Direct })
	out = append(out, m.commandButton(m.selected, "Restore", "e", "restore "+id, func(a ConsoleAction) bool { return a.Backup == id && a.Confirm != "" })...)
	return append(out, m.copyButton("Copy ID", id)...)
}

// openButton opens a row of every installation's in its installation.
func (m *consoleModel) openButton() []button {
	return []button{{label: "Open", key: "o", press: m.openRow}}
}

// viewButtons are the buttons of a row of Services, Releases, Backups, Activity
// or Fleet, or of the view where it has none.
func (m *consoleModel) viewButtons() []button {
	row, chosen := m.currentRow(m.listID())
	every := m.selected == ""
	switch m.nav.view {
	case viewServices:
		svc, ok := m.cursorService()
		if !ok {
			return nil
		}
		out := m.serviceButtons(row.product, svc)
		if every {
			out = append(out, m.openButton()...)
		}
		return out
	case viewReleases:
		if every {
			var out []button
			if chosen {
				out = m.newerButton(row.product)
			}
			if m.act.Offer != nil && len(m.checkable()) > 0 {
				_, going := m.going()
				out = append(out, button{label: "Check all", key: "c", press: m.checkEvery, faint: going})
			}
			if chosen {
				out = append(out, m.openButton()...)
			}
			return out
		}
		var out []button
		st, _ := m.status()
		if e, ok := m.chosenRelease(); ok && st.CurrentRelease != nil {
			switch v, current := e.Version.String(), st.CurrentRelease.Version; {
			case current.LessThan(e.Version):
				out = m.commandButton(m.selected, "Update to "+v, "u", "update to "+v, argsAre("update", "--to="+v))
			case e.Version.LessThan(current):
				out = m.commandButton(m.selected, "Roll back to "+v, "u", "rollback to "+v, argsAre("rollback", "--to="+v))
			}
		} else if v, found := m.newestFound(m.selected); found && chosen && row.key == foundKey(m.selected) {
			out = m.fetchButton(m.selected, v.String())
		}
		// First where it is what the row says, and on x from any other.
		old, _ := m.chosenRelease()
		if old.Old {
			out = append(m.pruneButton(), out...)
		}
		out = append(out, m.checkButton()...)
		if !old.Old {
			out = append(out, m.pruneButton()...)
		}
		if chosen {
			out = append(out, m.copyButton("Copy version", clean(strings.TrimPrefix(row.label, row.product+" ")))...)
		}
		return out
	case viewBackups:
		if every {
			// Its installation's, and its newest backup's.
			if !chosen {
				return nil
			}
			out := m.backupButton(row.product)
			if s, ok := m.statusOf(row.product); ok && s.LastBackup != nil {
				id := s.LastBackup.ID
				out = append(out, m.commandButton(row.product, "Verify", "v", "verify "+id, func(a ConsoleAction) bool { return a.Backup == id && a.Direct })...)
				out = append(out, m.commandButton(row.product, "Restore", "e", "restore "+id, func(a ConsoleAction) bool { return a.Backup == id && a.Confirm != "" })...)
				out = append(out, m.copyButton("Copy ID", id)...)
			}
			return append(out, m.openButton()...)
		}
		if !chosen {
			return m.backupButton(m.selected)
		}
		bs := m.backupButtons(row.key)
		last := len(bs) - 1
		return append(append(bs[:last:last], m.backupButton(m.selected)...), bs[last])
	case viewActivity:
		switch {
		case !chosen:
			return nil
		case row.key == runRowKey:
			return []button{{label: "Open", press: m.openRun}}
		}
		_, id, _ := strings.Cut(row.key, "/")
		return m.copyButton("Copy ID", id)
	case viewFleet:
		out := []button{{label: "Read rows", key: "f", press: func() tea.Cmd { return m.request(panelFleet) }}}
		if chosen {
			out = append(out, m.copyButton("Copy row", stripped(strings.Join(row.cells, "  ")))...)
		}
		return out
	}
	return nil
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
	if b.needed && !b.main {
		return m.palette.PressNeeded(label)
	}
	if b.inRow && !b.main {
		return m.palette.PressOn(label)
	}
	return m.palette.Press(label, b.main)
}

// lit is the detail's buttons with the light on the one at is, or on none at -1:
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
