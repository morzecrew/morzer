package tty

import (
	"context"
	"encoding/json"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// morzer itself, a place (spec 0086 row 22): what this console's check found,
// its update (spec 0085 §5.8) and the restart into the release a self-update put
// in place, and the console's theme.

// ManagerFound is what a check for a newer morzer found.
type ManagerFound struct {
	// Newer is the release newer than the one running, "" for none.
	Newer string
	// NotAsked is a check at start that nobody consented to (row 34):
	// nothing was asked.
	NotAsked bool
	// AskedBy are the installations with manager.check on: that consent. Unread are
	// those whose setting could not be read, and Partial says there may be others,
	// where this user cannot look. All are told beside an error too.
	AskedBy, Unread []string
	Partial         bool
	// TurnOn is the installation to consent for: "" with none here, and where one has it
	// on.
	TurnOn string
}

// manager is morzer as this console knows it.
type manager struct {
	checking bool
	// askAfter is c pressed while the check at start was going: asked
	// for, it is asked again once that one answers.
	askAfter bool
	// reread is who consents changed while the check was going: it is read again.
	reread bool
	// checked is a check that answered: newer is then what it found.
	checked bool
	newer   string
	// err is why the last check asked for failed; one at start that
	// fails draws nothing (row 34).
	err string
	// notAsked is a start without manager.check's consent: nothing asked.
	notAsked bool
	// asked is what the last check read of who consents; known, there was one.
	asked ManagerFound
	known bool
	// installed is the release a self-update put in place while this
	// console runs the one before (row 36).
	installed string
}

type managerMsg struct {
	found ManagerFound
	err   error
	asked bool
}

// managerCheck is the setting that consents to a check as the console opens.
const managerCheck = "manager.check"

// The Settings place's rows.
const (
	managerKey = "version"
	themeKey   = "theme"
	checksKey  = "checks"
	pathKey    = "path"
)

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
	m.manager.asked, m.manager.known = msg.found, true
	if m.manager.askAfter && !msg.asked {
		// The answer to a check nobody asked for is not the one c
		// asked for: ask that one now.
		m.manager.askAfter, m.manager.reread = false, false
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
	if m.manager.reread {
		return m.rereadConsent()
	}
	return nil
}

// rereadConsent asks again who has manager.check on, once one of them changed: with it
// on, that is a check, as when the console opens.
func (m *consoleModel) rereadConsent() tea.Cmd {
	m.manager.reread = m.manager.checking
	return m.checkManager(false)
}

// managerNewer is the release Update morzer installs: what the check found,
// unless a self-update put it in place already.
func (m *consoleModel) managerNewer() string {
	if m.manager.installed != "" && m.manager.installed == m.manager.newer {
		return ""
	}
	return m.manager.newer
}

// managerMark is morzer's version beside its name, with its mark (spec 0087 row 1).
func (m *consoleModel) managerMark() string {
	out := m.palette.Secondary(strings.TrimPrefix(clean(m.version), "v"))
	if mark := m.newerMark(); mark != "" {
		return mark + " " + out
	}
	return out
}

// newerMark says a newer morzer is published, or is in place and waits for a
// restart (spec 0085 rows 34, 36), "" where neither.
func (m *consoleModel) newerMark() string {
	switch p := m.palette; {
	case m.manager.installed != "":
		return p.Accent(m.restartMark())
	case m.managerNewer() != "":
		return p.Accent(p.Symbols.Update)
	}
	return ""
}

func (m *consoleModel) restartMark() string {
	if m.palette.Unicode {
		return "↻"
	}
	return "@"
}

// managerRows are the Settings place's, morzer's own and this console's.
func (m *consoleModel) managerRows() []row {
	p := m.palette
	lvl, note := levelIdle, ""
	switch {
	case m.manager.checking:
		lvl, note = levelRunning, p.Secondary("checking"+m.g().more)
	case m.manager.installed != "":
		lvl, note = levelUpdate, p.Accent("restart for "+clean(m.manager.installed))
	case m.manager.err != "":
		lvl, note = levelWarn, p.Fail("cannot check")
	case !m.manager.checked:
		note = p.Secondary("not checked")
	case m.managerNewer() != "":
		lvl, note = levelUpdate, p.Accent(clean(m.managerNewer())+" is out")
	default:
		lvl, note = levelOK, p.Secondary("up to date")
	}
	held := ""
	if m.themeHeld() != "" {
		// Why is in its detail.
		held = "needs 256 colours"
	}
	out := []row{
		{blank: true, head: "morzer"},
		{key: managerKey, label: "Version", level: lvl, cells: []string{p.Text("Version"), p.Text(clean(m.version)), note}},
	}
	if m.reads.Manager != nil {
		says, by := m.checksFor()
		out = append(out, row{key: checksKey, label: "Automatic checks", level: levelIdle, cells: []string{p.Text("Automatic checks"), p.Text(says), p.Secondary(by)}})
	}
	if m.path != "" {
		out = append(out, row{key: pathKey, label: "Runs from", level: levelIdle, cells: []string{p.Text("Runs from"), p.Text(clean(m.path)), ""}})
	}
	out = append(out, m.gap("This console")...)
	out = append(out, row{key: themeKey, label: "Theme", level: levelIdle, cells: []string{p.Text("Theme"), p.Text(string(m.choice)), p.Secondary(held)}}, m.widthRow())
	if m.editor.Open != nil {
		out = append(out, m.editorRow())
	}
	return out
}

// checksFor says whether this console checks for a newer morzer as it opens, and for
// which installations: one whose setting could not be read is not one with it off.
func (m *consoleModel) checksFor() (says, by string) {
	switch g := m.manager.asked; {
	case len(g.AskedBy) > 0:
		return "on", "for " + clean(strings.Join(g.AskedBy, ", "))
	case len(g.Unread) > 0:
		return "not read", "for " + clean(strings.Join(g.Unread, ", "))
	case g.Partial:
		return "not read", "for every installation, as this user"
	case m.manager.known:
		return "off", ""
	}
	return "reading" + m.g().more, ""
}

// managerDetail is the detail of a row of the morzer place.
func (m *consoleModel) managerDetail(r row) (title, right string, lines []string) {
	p := m.palette
	switch r.key {
	case themeKey:
		if held := m.themeHeld(); held != "" {
			lines = append(lines, p.Secondary(held))
		}
		lines = append(lines, "")
		for _, t := range theme.ConsoleThemes {
			lines = append(lines, m.fact(capital(string(t)), p.Text(themeDoes[t])))
		}
		return r.label, "", append(lines, "", p.Secondary("The one chosen is kept for the next run."))
	case checksKey:
		says, by := m.checksFor()
		lines = []string{p.Text(strings.TrimSpace(says + " " + by)), "",
			p.Text("Asks GitHub for a newer morzer as this console opens. It only tells you: installing it stays your click."), ""}
		if on := m.manager.asked.TurnOn; on != "" {
			return r.label, "", append(lines, m.fact("Sets", p.Text(managerCheck)+p.Secondary("  on "+clean(on))))
		}
		return r.label, "", append(lines, m.fact("Set by", p.Text(managerCheck)+p.Secondary("  on any installation here")))
	case detailKey:
		return r.label, "", m.widthLines()
	case editorKey:
		return r.label, "", m.editorLines()
	case pathKey:
		return r.label, "", []string{p.Text(clean(m.path)), "",
			m.fact("Runs", p.Text("the commands of this console too")),
			m.fact("Updates", p.Text("Update morzer puts the newer one there"))}
	}
	says := ""
	switch {
	case m.manager.installed != "":
		says = p.Text(clean(m.manager.installed) + " is in place; this console runs " + clean(m.version))
	case m.manager.err != "":
		says = p.Fail("cannot check: " + clean(m.manager.err))
	case m.manager.checking:
		says = p.Secondary("checking" + m.g().more)
	case !m.manager.checked && m.manager.notAsked:
		says = p.Secondary("not checked: no installation here has manager.check on")
		if read, by := m.checksFor(); by != "" {
			says = p.Secondary("not checked: manager.check was " + read + " " + by)
		}
	case !m.manager.checked:
		says = p.Secondary("not checked")
	case m.managerNewer() != "":
		says = p.Accent(clean(m.managerNewer()) + " is published")
	default:
		says = p.Secondary("up to date")
	}
	lines = []string{says, "", m.fact("Runs", p.Text(clean(m.version)))}
	if m.managerNewer() != "" && m.manager.installed == "" {
		lines = append(lines, m.fact("Services", p.Text("keep running")), m.fact("Then", p.Text("this console starts again where it is")))
	}
	return r.label, "", lines
}

// managerButtons are the buttons of a row of the morzer place.
func (m *consoleModel) managerButtons(r row) []button {
	var out []button
	if r.key == themeKey {
		for _, t := range theme.ConsoleThemes {
			label := capital(string(t))
			if t == m.choice {
				label += ", in use"
			}
			out = append(out, button{label: label, press: func() tea.Cmd { return m.useTheme(t) }})
		}
		return out
	}
	check := button{label: "Check for updates", key: "c", press: func() tea.Cmd { return m.checkManager(true) }}
	switch r.key {
	case checksKey:
		return append(m.checksButtons(), check)
	case detailKey:
		return m.widthButtons()
	case editorKey:
		return m.editorButtons()
	case pathKey:
		return m.copyButton("Copy path", m.path)
	}
	if m.manager.installed != "" {
		_, going := m.going()
		out = append(out, button{label: "Restart into " + m.manager.installed, faint: going, press: func() tea.Cmd {
			if m.oneAtATime() {
				return nil
			}
			m.restartInto = m.resumeAt()
			return tea.Quit
		}})
	}
	if m.managerNewer() != "" && m.act.Offer != nil {
		b := button{label: "Update morzer", key: "u", want: isSelfUpdate, command: "update morzer to " + m.managerNewer(), press: m.updateMorzer}
		_, b.faint = m.going()
		out = append(out, b)
	}
	if m.reads.Manager != nil {
		out = append(out, check)
	}
	return append(out, button{label: "Copy version", key: "y", press: func() tea.Cmd { return m.copyLine(m.version) }})
}

// checksButtons turn the check on, for the installation its detail names, or off for each
// that has it on (spec 0087 row 29).
func (m *consoleModel) checksButtons() []button {
	if m.act.Review == nil || m.act.Run == nil {
		return nil
	}
	g := m.manager.asked
	if g.TurnOn != "" {
		return []button{m.switchButton("", g.TurnOn, managerCheck, true)}
	}
	var out []button
	for _, product := range g.AskedBy {
		of := product
		if len(g.AskedBy) == 1 {
			of = ""
		}
		out = append(out, m.switchButton(of, product, managerCheck, false))
	}
	return out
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

// restartButtons are the run's after a self-update that put a release in place
// (spec 0085 §5.8): restart into it, or keep this console on the one before.
func (m *consoleModel) restartButtons() []button {
	r := m.run
	v := r.installed
	mark := m.restartMark() + " "
	return []button{
		{label: mark + "Restart into " + v, press: func() tea.Cmd {
			m.restartInto = m.resumeAt()
			return tea.Quit
		}},
		{label: "Later", key: "esc", press: m.closeRun},
	}
}

// resumeAt is where a restarted console opens (row 35): the scope and the
// tab, as <product>/<tab>, "" before the slash for every installation.
func (m *consoleModel) resumeAt() string {
	at := place{product: m.selected, view: m.nav.view}
	if at.view == viewRun {
		// Which the next console has not.
		at = m.run.from
	}
	return at.product + "/" + jumpAliases[at.view]
}

// resume opens on where a console that restarted itself was.
func (m *consoleModel) resume(at string) {
	product, tab, ok := strings.Cut(at, "/")
	if !ok {
		return
	}
	// Every installation ("" before the slash) is a choice too, kept over
	// --product's.
	m.selected = product
	if tab == "morzer" {
		// As a console before 0.30 names it, restarting into this one.
		tab = jumpAliases[viewMorzer]
	}
	for v, alias := range jumpAliases {
		if alias == tab && viewKind(v) != viewRun && viewKind(v) != viewSetup {
			m.setView(viewKind(v))
		}
	}
}
