package tty

import (
	"context"
	"encoding/json"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// morzer's own update (spec 0085 §5.8): what this console's check found, the
// morzer row first in every installation's Releases, and the restart into the
// release a self-update put in place.

// ManagerFound is what a check for a newer morzer found.
type ManagerFound struct {
	// Newer is the release newer than the one running, "" for none.
	Newer string
	// NotAsked is a check at start that nobody consented to (row 34):
	// nothing was asked.
	NotAsked bool
}

// manager is morzer as this console knows it.
type manager struct {
	checking bool
	// askAfter is c pressed while the check at start was going: asked
	// for, it is asked again once that one answers.
	askAfter bool
	// checked is a check that answered: newer is then what it found.
	checked bool
	newer   string
	// err is why the last check asked for failed; one at start that
	// fails draws nothing (row 34).
	err string
	// notAsked is a start without manager.check's consent: nothing asked.
	notAsked bool
	// installed is the release a self-update put in place while this
	// console runs the one before (row 36).
	installed string
}

type managerMsg struct {
	found ManagerFound
	err   error
	asked bool
}

// managerKey is the morzer row's: no product's name has a slash.
const managerKey = "/morzer"

func isSelfUpdate(a ConsoleAction) bool { return len(a.Args) > 0 && a.Args[0] == "self-update" }

// checkManager asks whether a newer morzer is published. Unasked, at start,
// it asks only where an installation consented, which the reader decides.
func (m *consoleModel) checkManager(asked bool) tea.Cmd {
	read := m.reads.Manager
	if read == nil {
		return nil
	}
	if m.manager.checking {
		m.manager.askAfter = m.manager.askAfter || asked
		return nil
	}
	m.manager.checking = true
	ctx := m.ctx
	return func() tea.Msg {
		c, cancel := context.WithTimeout(ctx, consoleTimeout)
		defer cancel()
		found, err := read(c, asked)
		return managerMsg{found: found, err: err, asked: asked}
	}
}

func (m *consoleModel) managerUpdate(msg managerMsg) tea.Cmd {
	m.manager.checking = false
	if m.manager.askAfter && !msg.asked {
		// The answer to a check nobody asked for is not the one c
		// asked for: ask that one now.
		m.manager.askAfter = false
		return m.checkManager(true)
	}
	m.manager.askAfter = false
	switch {
	case msg.err != nil && msg.asked:
		m.manager.err = oneLine(msg.err.Error())
		m.outcome, m.outcomeOK = "cannot check for a newer morzer: "+m.manager.err, false
	case msg.found.NotAsked:
		m.manager.notAsked = true
	case msg.err != nil:
		// Row 34: a failed check at start draws nothing.
	default:
		m.manager.checked, m.manager.newer, m.manager.err = true, msg.found.Newer, ""
		switch {
		case !msg.asked:
		case msg.found.Newer == "":
			m.outcome, m.outcomeOK = "morzer is up to date", true
		default:
			m.outcome, m.outcomeOK = "morzer "+clean(msg.found.Newer)+" is published", true
		}
	}
	return nil
}

// managerNewer is the release Update morzer installs: what the check found,
// unless a self-update put it in place already.
func (m *consoleModel) managerNewer() string {
	if m.manager.installed != "" && m.manager.installed == m.manager.newer {
		return ""
	}
	return m.manager.newer
}

// versionMark is what the header says beside morzer's version (rows 34, 36).
func (m *consoleModel) versionMark() string {
	p := m.palette
	switch {
	case m.manager.installed != "":
		return p.Secondary("restart for " + clean(m.manager.installed))
	case m.managerNewer() != "":
		return p.Accent(p.Symbols.Update + " " + clean(m.managerNewer()))
	}
	return ""
}

// managerRow is morzer's row, first in every installation's Releases.
func (m *consoleModel) managerRow() row {
	p := m.palette
	running := m.none()
	if m.version != "" {
		running = p.Text(clean(m.version))
	}
	return row{key: managerKey, label: "morzer", level: levelIdle,
		cells: []string{p.Text("morzer"), running, m.none(), m.managerCell(), m.none()}}
}

// managerCell is the morzer row's NEWEST FOUND.
func (m *consoleModel) managerCell() string {
	p := m.palette
	switch {
	case m.manager.checking:
		return p.Secondary("checking" + m.g().more)
	case m.manager.installed != "":
		return p.Secondary("restart for " + clean(m.manager.installed))
	case m.manager.err != "":
		return p.Fail("cannot check")
	case !m.manager.checked:
		return p.Secondary("not checked")
	case m.manager.newer != "":
		return p.Accent(m.g().arrow + " " + clean(m.manager.newer))
	}
	return p.Secondary("up to date")
}

// managerLines are the morzer row's preview.
func (m *consoleModel) managerLines() []string {
	p := m.palette
	lines := []string{p.Bold("morzer " + clean(m.version))}
	switch {
	case m.manager.installed != "":
		lines = append(lines, p.Text(clean(m.manager.installed)+" is in place; this console runs "+clean(m.version)))
	case m.manager.err != "":
		lines = append(lines, p.Fail("cannot check: "+clean(m.manager.err)))
	case m.manager.checking:
		lines = append(lines, p.Secondary("checking"+m.g().more))
	case !m.manager.checked && m.manager.notAsked:
		lines = append(lines, p.Secondary("not checked: no installation here has manager.check on"))
	case !m.manager.checked:
		lines = append(lines, p.Secondary("not checked"))
	case m.manager.newer != "":
		lines = append(lines, p.Accent(clean(m.manager.newer)+" is published"))
	default:
		lines = append(lines, p.Secondary("up to date"))
	}
	return append(lines, "", m.keyHint("c", "ask GitHub for the newest morzer"))
}

// updateMorzer is the review of self-update to the release found.
func (m *consoleModel) updateMorzer() tea.Cmd {
	v := m.managerNewer()
	if v == "" {
		return nil
	}
	return m.reviewOf("", "update morzer to "+v, argsAre("self-update", "--to="+v))
}

// selfUpdated is what a self-update that ended found: the release it put in
// place, or none newer.
func (m *consoleModel) selfUpdated(r *running, data json.RawMessage) {
	var res ops.ManagerUpdate
	if json.Unmarshal(data, &res) != nil {
		return
	}
	// What it could not protect or record (§5.8): an installation whose
	// locks it could not take, a journal that does not record it.
	for _, w := range res.Warnings {
		r.warned = lastOf(append(r.warned, w), runSaid)
	}
	in := res.To
	switch {
	case res.Updated:
		r.found = "installed " + in
	case res.From != "" && res.From != strings.TrimPrefix(m.version, "v"):
		// Another self-update put it in place first: the binary that
		// answered is not the one this console runs.
		in = res.From
		r.found = in + " is in place already"
	default:
		r.found = "up to date"
		return
	}
	r.installed, m.manager.installed = in, in
}

// restartButtons are the panel's after a self-update that put a release in
// place (§5.8): restart into it, or keep this console on the one before.
func (m *consoleModel) restartButtons() []button {
	r := m.run
	v := r.installed
	mark := "↻ "
	if !m.palette.Unicode {
		mark = "@ "
	}
	return []button{
		{label: mark + "Restart into " + v, key: "enter", main: true, press: func() tea.Cmd {
			m.restartInto = m.resumeAt()
			return tea.Quit
		}},
		{label: "Later", key: "esc", press: func() tea.Cmd { m.run = nil; return nil }},
	}
}

// resumeAt is where a restarted console opens (row 35): the scope and the
// tab, as <product>/<tab>, "" before the slash for every installation.
func (m *consoleModel) resumeAt() string {
	return m.selected + "/" + jumpAliases[m.nav.view]
}

// resume opens on where a console that restarted itself was.
func (m *consoleModel) resume(at string) {
	product, tab, ok := strings.Cut(at, "/")
	if !ok {
		return
	}
	// Every installation ("" before the slash) is a choice too, kept over
	// --product's and over an inventory of one.
	m.selected, m.chosen = product, true
	for v, alias := range jumpAliases {
		if alias == tab {
			m.setView(viewKind(v))
		}
	}
}
