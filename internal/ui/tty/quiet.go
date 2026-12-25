package tty

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
)

// A command that stops no service is quiet (spec 0088 §5.2): it runs where it was asked
// for and opens no place. Its row has the spinner, the title's right says what goes and
// then what came of it, and its place in the left column is there for its log.

// quiet says no service stops for a.
func (a ConsoleAction) quiet() bool {
	if a.Change != nil {
		return len(a.Change.Services) == 0
	}
	return isCheck(a) || isStage(a) || isPrune(a) || len(a.Args) > 0 && a.Args[0] == "backup"
}

// actionOf is what a command's label tells of it, before what is offered is read: enough
// to draw its review's title and buttons, or to say what goes.
func actionOf(label string) ConsoleAction {
	a := ConsoleAction{Label: label}
	verb, of, _ := strings.Cut(label, " ")
	switch verb {
	case "check":
		a.Args, a.Direct = []string{"update", "--check"}, true
	case "download":
		a.Args, a.Direct = []string{"update", "--stage"}, true
	case "verify":
		a.Args, a.Direct = []string{"backup", "verify", "--", of}, true
	case "restore":
		a.Args, a.Confirm = []string{"restore"}, of
	case "remove":
		a.Args = []string{"release", "prune"}
	default:
		a.Args = []string{verb}
	}
	return a
}

// aside is what a quiet command came to, said at the right of the title until another
// starts or another place is shown.
type aside struct {
	text string
	ok   bool
	// product has the release ready, which u reviews the update to from any place
	// while this is said (row 9).
	product, ready string
}

// hidden says an action holds neither the screen nor the keys: one with nothing to draw
// until it starts, or until a restore's question is there (row 2).
func (a *acting) hidden() bool {
	return a.queued || a.unseen && a.err == nil && (!a.read || a.review.Action.Direct)
}

// here is the place shown, and its row under the cursor.
func (m *consoleModel) here() (place, string) {
	p := place{product: m.selected, view: m.nav.view}
	if m.nav.view == viewRun && m.run != nil {
		// Started from the one before, whose place it takes.
		return m.run.from, m.run.on
	}
	r, _ := m.currentRow(m.listID())
	return p, r.key
}

// at says the operator is in the place p, with nothing open or typed over it.
func (m *consoleModel) at(p place) bool {
	return p == place{product: m.selected, view: m.nav.view} && m.scene() == sceneNone && m.nav.input == inputNone &&
		m.held() == nil && !m.typing()
}

// quietly is what goes and stops nothing: a run, or one being started, with the row it
// was asked on.
func (m *consoleModel) quietly() (action ConsoleAction, from place, on string, ok bool) {
	if r := m.run; r != nil && !r.ended && (r.quiet || r.queued) {
		return r.action, r.from, r.on, true
	}
	if a := m.acting; a != nil && a.unseen && a.hidden() {
		return a.review.Action, a.from, a.on, true
	}
	return ConsoleAction{}, place{}, "", false
}

// busy says r is the row a quiet command is at work on, which has the spinner while it
// goes (row 4): the one it was asked on, or, on an installation's Overview, whose keys
// work from any row, the one it is of.
func (m *consoleModel) busy(r row) bool {
	action, from, on, ok := m.quietly()
	if !ok || r.key == "" || from != (place{product: m.selected, view: m.nav.view}) {
		return false
	}
	if from.product != "" && from.view == viewOverview {
		switch {
		case isCheck(action), isStage(action):
			on = rowRelease
		case len(action.Args) > 0 && action.Args[0] == "backup":
			on = rowBackup
		}
	}
	return r.key == on
}

// quietRight is what the title's right says of a quiet command, "" for nothing.
func (m *consoleModel) quietRight() string {
	p := m.palette
	if action, _, _, ok := m.quietly(); ok {
		out := p.Accent(m.spinner()) + " " + p.Text(action.words()[0])
		if r := m.run; r != nil && !r.ended {
			out += "  " + p.Secondary(clock(m.now().Sub(r.started)))
		}
		return out
	}
	switch a := m.aside; {
	case a.text == "":
		return ""
	case a.ok:
		said, key := a.text, ""
		if a.ready != "" && m.selected != a.product {
			said = a.product + " " + said
		}
		if m.scene() == sceneNone && len(m.readyButton()) > 0 {
			// Where a value is typed, u is a letter of it.
			key = "  " + p.Text("u") + " " + p.Secondary("review")
		}
		return p.OK(p.Symbols.OK+" "+clean(said)) + key
	default:
		return p.Fail(p.Symbols.Fail + " " + clean(a.text))
	}
}

// quietEnd is a quiet run's end (rows 5, 6 and 9): what came of it, its place gone where
// there is nothing left to read, or opened where it failed.
func (m *consoleModel) quietEnd(r *running) tea.Cmd {
	from := m.at(r.from)
	if !r.ok {
		if from {
			m.jumpTo(viewRun)
			m.nav.focus = panePreview
		}
		m.aside = aside{text: r.words()[2]}
		return nil
	}
	m.aside = aside{text: r.came(), ok: true}
	if len(r.warned) == 0 && m.nav.view != viewRun {
		m.run = nil
	}
	if r.staged == "" || !r.goesOn {
		return nil
	}
	if !from {
		m.aside.product, m.aside.ready = r.product, r.staged
		return nil
	}
	return m.reviewOf(r.product, "update to "+r.staged, argsAre("update", "--to="+r.staged))
}

// came is what a run that did what it was asked came to, in a few words.
func (r *running) came() string {
	switch v, out := strings.CutPrefix(r.found, newestIs); {
	case isCheck(r.action) && out:
		return v + " is out"
	case r.staged != "":
		return r.staged + " is ready"
	case r.found != "" && (isCheck(r.action) || isStage(r.action)):
		return capital(r.found)
	}
	return r.words()[1] + " in " + clock(r.took)
}

// leaveRun closes a run that ended well as another place is shown (row 7), but for a
// self-update's, whose place has the restart into what it installed.
func (m *consoleModel) leaveRun() {
	if r := m.run; r != nil && r.ok && len(r.warned) == 0 && r.installed == "" {
		m.run = nil
	}
}

// checkFound says a check found a release, which only the releases on the machine can
// tell from one that is here (row 8).
func (m *consoleModel) checkFound() bool {
	return slices.ContainsFunc(m.products(), func(product string) bool {
		c, ok := m.checkOf(product)
		return ok && c.available
	})
}

// asideLost says that a command asked for in a place now left did not start.
func (m *consoleModel) asideLost(a *acting, why string) {
	m.aside = aside{text: a.review.Action.words()[2] + ": " + oneLine(why)}
	a.stop()
	m.acting = nil
}

// readyButton reviews the update the title says is ready, from wherever it says so. A
// button drawn with the same key does what it says instead.
func (m *consoleModel) readyButton() []button {
	if m.aside.ready == "" || slices.ContainsFunc(m.placeButtons(), func(b button) bool { return b.key == "u" }) {
		return nil
	}
	return m.commandButton(m.aside.product, "Update to "+m.aside.ready, "u", "update to "+m.aside.ready, argsAre("update", "--to="+m.aside.ready))
}

// newerFound is the release a check found for product, where it is newer than the one
// downloaded: that is the one to go on to.
func (m *consoleModel) newerFound(product string, staged *domain.UpdateCandidate) (string, bool) {
	v, ok := m.newestFound(product)
	return v.String(), ok && (staged == nil || staged.Version.LessThan(v) && m.channelOf(product) != "")
}

// fetchButton downloads the release a check found, and goes on to its update (row 9).
func (m *consoleModel) fetchButton(product, version string) []button {
	bs := m.downloadButton(product)
	for i := range bs {
		bs[i].label = "Update to " + version
	}
	return bs
}
