package tty

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// ConsoleAct is how the console hands an operator's intent to an existing
// command (RFC 0073 §5.8, decision 31). Every function is the CLI's: the
// console holds no engine, adapter or write port, and the command, in its own
// invocation, keeps every gate (decisions 13 and 14). With Offer nil the
// console only observes.
type ConsoleAct struct {
	// Offer is what may be asked of an installation, from the allowlist.
	Offer func(ctx context.Context, product string) ([]ConsoleAction, error)
	// Review runs the action's own dry run and notes the installation it
	// was planned against.
	Review func(ctx context.Context, product string, action ConsoleAction) (ConsoleReview, error)
	// HandOver is a setup's command, init or installation import, to give the
	// terminal to (spec 0085 row 42): init asks its trust question there.
	HandOver func(ctx context.Context, product string, review ConsoleReview) (HandOverCommand, error)
	// Run reads the installation again and, when it is still the one
	// reviewed, starts the command as the console's child (spec 0085 §5.4).
	// An error voids the review.
	Run func(ctx context.Context, product string, review ConsoleReview) (ConsoleRun, error)
	// Elevate is a command that needs root's first two steps (§5.5): nil
	// when sudo -n already has credentials, or sudo -v to give the terminal
	// to, so that sudo asks for the password as it does typed.
	Elevate func(ctx context.Context) (HandOverCommand, error)
}

// ConsoleRun is a command started as the console's child: the files its
// standard error, the JSONL event stream, and its standard output, the
// envelope, are written to, and Wait, which returns once it has exited.
type ConsoleRun struct {
	Stream, Result string
	Wait           func() error
}

// HandOverCommand is a command the console gives its terminal to: Bubble
// Tea's exec command, named here so the CLI builds one without importing the
// terminal stack.
type HandOverCommand interface {
	Run() error
	SetStdin(io.Reader)
	SetStdout(io.Writer)
	SetStderr(io.Writer)
}

// ConsoleAction is one command for one installation: an allowlisted one,
// or one offered only as its command line, to copy (decision 8).
type ConsoleAction struct {
	Label string   // what the operator chooses: "update to 1.3.0"
	Args  []string // the command's arguments, after the console's scope
	Line  string   // the whole command line, as it is shown
	Does  string   // what it does: "stops and starts worker only"
	// Service is the one service a restart re-creates, "" for any other.
	Service string
	// CopyOnly is a command the allowlist does not name: it is never
	// reviewed or run from the console, only copied.
	CopyOnly bool
	// Sudo is a command that needs root the console does not have: its
	// line and its argv start with sudo, which asks on the normal screen
	// after the hand-over (decision 12).
	Sudo bool
	// Setup is init or installation import, from the setup screen: it is
	// planned against the machine, for no installation yet (§5.6).
	Setup bool
	// Direct is a command that changes nothing, update --check and backup
	// verify: it runs without a review (spec 0085 row 32).
	Direct bool
	// Backup is the backup a restore or a verify is of, "" for any other, and Of
	// that backup as its engine lists it.
	Backup string
	Of     ports.BackupRef
	// Confirm is the installation id a restore asks to have typed before
	// its review (row 37). Typed is what was typed: the command is given it
	// as --confirm and compares it, never the console.
	Confirm, Typed string
	// Change is the one value a config set or unset is of (spec 0087 row 24),
	// nil for any other.
	Change *ConfigChange
	// Removes are the versions a prune takes, and Keeps the releases that stay, as they
	// were when it was offered (spec 0087 row 31).
	Removes []string
	Keeps   []ops.ReleaseEntry
	// SudoReview is a dry run that needs root too: self-update's, where the
	// console's user cannot write the binary's directory, which its dry run
	// checks (spec 0085 row 39). sudo -v asks before the review.
	SudoReview bool
}

// ConfigChange is one parameter or setting given a value, or with Unset returned to
// what it is where it is not set. The console names it, and the CLI makes the command
// and reads Old, what it was, which the review shows and the run compares.
type ConfigChange struct {
	Name, Value, Old string
	Unset            bool
	// WasSet says Old was set here, which an empty one does not say itself.
	WasSet bool
	// File is where an editor left the value, for one of many lines (row 27): the
	// command reads it there, and Value is what it held for the review.
	File string
	// Type is what its value takes, and Services what the release restarts for it.
	Type     domain.ParameterType
	Services []string
}

// ConsoleReview is an action with its dry run.
type ConsoleReview struct {
	Action ConsoleAction
	// Plan is what the dry run printed, as the command typed prints it.
	Plan string
	// Steps are its plan's steps, in the order the command will run them,
	// where it printed a plan the console can read.
	Steps []ReviewStep
	// Passed is a dry run that exited 0. Only then is there anything to
	// run: a refusal in the plan is the command's gate, shown as it is.
	Passed bool
	// Identity is the installation as it was read for the review.
	Identity string
	// Prune is what a prune's dry run would remove, nil for any other.
	Prune *ops.PruneResult
	// Product is the product the dry run's result names, where the
	// command's words do not: an import's, read from its export or backup.
	Product string
}

// ReviewStep is one step of a dry run's plan.
type ReviewStep struct {
	ID, Description string
	WillRun         bool
}

// consoleReview bounds a dry run, which may plan an update.
const consoleReview = 2 * time.Minute

type actStage int

const (
	actMenu actStage = iota
	// actTyping is a restore's field, before its review (row 37).
	actTyping
	actReviewing
	actReview
	actChecking
)

// acting is an action being chosen, reviewed or confirmed, for one
// installation. It is dropped when closed; gen discards what answers late.
type acting struct {
	product string
	gen     int
	stage   actStage
	actions []ConsoleAction
	read    bool
	err     error
	cursor  int
	// gone says the row chosen among the commands is offered no more: nothing is
	// lit, and Enter does nothing, until another is chosen.
	gone   bool
	scroll int
	// button is the one the light is on, and text how far the facts are
	// scrolled; plan is a narrow terminal's, shown in their place.
	button, text int
	plan         bool
	review       ConsoleReview
	stop         context.CancelFunc
	// reviewNext is a dry run that needs root (row 39), waiting on sudo's
	// credentials; sudoed, it has them.
	reviewNext, sudoed bool
	// typed is the palette's filter, note what it last did; noteWarn when it
	// did less than was asked.
	typed, note string
	noteWarn    bool
	// command is the one whose targets are listed, "" for every command; outer and
	// outerOn are what was typed and the row chosen when it was opened (spec 0087 row
	// 10).
	command, outer string
	outerOn        paletteRow
	// want is the command a key asked for (R): its review opens as
	// soon as the commands are read, if exactly one is offered; otherwise
	// the palette opens filtered by wantFilter.
	want       func(ConsoleAction) bool
	wantFilter string
	// onActions puts the cursor on the first command once they are read,
	// for a; Enter waits for them.
	onActions bool
	// names is the names in Config still to be read, for typing to find.
	names bool
	// unseen is one with nothing to draw yet (hidden), and from and on are the place
	// and the row it was asked in. goesOn is a download of a release a check found,
	// after which its update is reviewed (spec 0088 rows 2, 4, 9).
	unseen, goesOn bool
	from           place
	on             string
	// setup is the setup screen's command, for no installation yet.
	setup bool
	// field is what was typed into a restore's field, for actions[fieldAt].
	field   string
	fieldAt int
	// queued is a check of every installation's (row 29).
	queued bool
	// done clears away what the command was made of, once it is not run or its run
	// has it (spec 0087 row 27).
	done func()
}

type offerMsg struct {
	gen     int
	actions []ConsoleAction
	err     error
}

type reviewMsg struct {
	gen    int
	review ConsoleReview
	err    error
}

type handOverMsg struct {
	gen int
	cmd HandOverCommand
	err error
}

type handedBackMsg struct {
	label string
	err   error
}

// HandOverOutcome says how a command given the terminal ended: in the
// console, after the action's label, and on the normal screen it ran on, after
// its command line.
func HandOverOutcome(what string, err error) (string, bool) {
	var coded interface{ ExitCode() int }
	switch {
	case err == nil:
		return what + " finished", true
	case errors.As(err, &coded) && coded.ExitCode() >= 0:
		return fmt.Sprintf("%s exited with status %d", what, coded.ExitCode()), false
	case errors.As(err, &coded):
		return what + " was ended by a signal", false
	default:
		return fmt.Sprintf("%s did not run: %s", what, err), false
	}
}

// openAct opens the palette and reads the commands for the selection. With
// the console observing only, or nothing selected, the palette holds the views
// and the reads alone.
func (m *consoleModel) openAct() tea.Cmd { return m.openActOf(m.selected) }

// openActOf is openAct for product: the scope's, or a row's of every
// installation's.
func (m *consoleModel) openActOf(product string) tea.Cmd {
	// Every installation's commands are morzer's own, once a check found
	// it newer.
	if m.act.Offer == nil || product == "" && m.managerNewer() == "" {
		m.closeAct()
		m.acting = &acting{product: product, read: true, stop: func() {}}
		return nil
	}
	m.closeAct()
	m.actGen++
	ctx, stop := context.WithTimeout(m.ctx, consoleTimeout)
	a := &acting{product: product, gen: m.actGen, stop: stop}
	a.from, a.on = m.here()
	m.acting = a
	offer, product, gen := m.act.Offer, a.product, a.gen
	return func() tea.Msg {
		actions, err := offer(ctx, product)
		return offerMsg{gen: gen, actions: actions, err: err}
	}
}

func (m *consoleModel) closeAct() {
	a := m.acting
	if a == nil {
		return
	}
	if v := m.nav.log; v != nil && v.kind == logDryRun {
		m.closeLog()
	}
	if a.queued {
		// The operator opened something over it: it waits, and is checked
		// once that is closed.
		m.toCheck = slices.Insert(m.toCheck, 0, a.product)
	}
	a.stop()
	if a.done != nil {
		a.done()
	}
	m.acting = nil
}

// held is what the operator has open: one that is hidden holds neither the screen nor
// the keys.
func (m *consoleModel) held() *acting {
	if a := m.acting; a != nil && !a.hidden() {
		return a
	}
	return nil
}

func (m *consoleModel) startReview(i int) tea.Cmd {
	a := m.acting
	if a.stage != actMenu || i < 0 || i >= len(a.actions) || a.actions[i].CopyOnly {
		return nil
	}
	if label, ok := m.going(); ok {
		a.note, a.noteWarn = "one at a time: "+label, true
		return nil
	}
	if a.actions[i].Confirm != "" {
		// Row 37: the installation id typed first; the review is of the
		// command that carries it.
		a.stage, a.field, a.fieldAt, a.err, a.button, a.text = actTyping, "", i, nil, 0, 0
		a.review = ConsoleReview{Action: a.actions[i]}
		return nil
	}
	if isStage(a.actions[i]) {
		_, a.goesOn = m.newestFound(a.product)
	}
	return m.reviewAction(a.actions[i])
}

// reviewAction runs action's dry run, or, for one that changes nothing,
// starts it (row 32).
func (m *consoleModel) reviewAction(action ConsoleAction) tea.Cmd {
	a := m.acting
	a.stop()
	if isSelfUpdate(action) {
		// Morzer's own, whichever installation's palette offered it
		// (row 105): reviewed and run in no installation's name.
		a.product = ""
	}
	if action.Direct {
		a.stage, a.review, a.unseen = actReview, ConsoleReview{Action: action, Passed: true}, true
		return m.confirm()
	}
	if action.SudoReview && !a.sudoed && m.act.Elevate != nil {
		// Row 39: sudo -n true, or sudo -v given the terminal, first.
		ctx, stop := context.WithTimeout(m.ctx, consoleTimeout)
		a.stage, a.stop, a.err, a.reviewNext = actChecking, stop, nil, true
		a.review = ConsoleReview{Action: action}
		elevate, gen := m.act.Elevate, a.gen
		return func() tea.Msg {
			cmd, err := elevate(ctx)
			return elevateMsg{gen: gen, cmd: cmd, err: err}
		}
	}
	ctx, stop := context.WithTimeout(m.ctx, consoleReview)
	a.stage, a.stop, a.err, a.scroll, a.button, a.text = actReviewing, stop, nil, 0, 0, 0
	a.review = ConsoleReview{Action: action}
	review, product, gen := m.act.Review, a.product, a.gen
	return func() tea.Msg {
		r, err := review(ctx, product, action)
		return reviewMsg{gen: gen, review: r, err: err}
	}
}

// confirm checks the installation is still the one reviewed and starts the
// command; a setup's is handed the terminal, on the answer, from the update
// loop. A command that needs root has sudo's credentials first.
func (m *consoleModel) confirm() tea.Cmd {
	a := m.acting
	if a.stage != actReview || !a.review.Passed {
		return nil
	}
	if label, ok := m.going(); ok {
		a.note, a.noteWarn = "one at a time: "+label, true
		return nil
	}
	a.stop()
	ctx, stop := context.WithTimeout(m.ctx, consoleTimeout)
	a.stage, a.stop, a.err, a.note = actChecking, stop, nil, ""
	if a.review.Action.Sudo && m.act.Elevate != nil {
		// sudo asks on the terminal given to sudo -v alone, a setup's
		// too (spec 0085 row 2); the command then runs as sudo -n.
		elevate, gen := m.act.Elevate, a.gen
		return func() tea.Msg {
			cmd, err := elevate(ctx)
			return elevateMsg{gen: gen, cmd: cmd, err: err}
		}
	}
	return m.proceed(ctx)
}

// proceed starts what was reviewed: a setup's command is handed the terminal,
// any other runs in place.
func (m *consoleModel) proceed(ctx context.Context) tea.Cmd {
	a := m.acting
	if !a.setup {
		return m.startRun(ctx)
	}
	handOver, product, review, gen := m.act.HandOver, a.product, a.review, a.gen
	return func() tea.Msg {
		cmd, err := handOver(ctx, product, review)
		return handOverMsg{gen: gen, cmd: cmd, err: err}
	}
}

// oneAtATime begins what is said of a command that waits for the one that goes.
const oneAtATime = "one at a time: "

// oneAtATime says a command goes, and that another waits for it.
func (m *consoleModel) oneAtATime() bool {
	label, going := m.going()
	if going {
		m.outcome, m.outcomeOK = oneAtATime+label, false
	}
	return going
}

// reviewOf is a button's: the review of the one command offered that want names, whose
// label is filter, or the palette filtered to them where there are several, or none. The
// review is drawn at once, and filled in as it is read; one with nothing to review, and a
// restore's question, are not there until they are (spec 0088 §5.1).
func (m *consoleModel) reviewOf(product, filter string, want func(ConsoleAction) bool) tea.Cmd {
	if m.act.Offer == nil || product == "" && m.managerNewer() == "" {
		return nil
	}
	if m.oneAtATime() {
		return nil
	}
	cmd := m.openActOf(product)
	a := m.acting
	a.want, a.wantFilter, a.review.Action = want, filter, actionOf(filter)
	if a.unseen = a.review.Action.Direct || a.review.Action.Confirm != ""; !a.unseen {
		a.stage = actReviewing
	}
	return cmd
}

// restartService is R: the review of restarting the service under the cursor
// (decision 18). Every other restart is the palette's.
func (m *consoleModel) restartService() tea.Cmd {
	svc := m.cursorServiceName()
	if svc == "" {
		return nil
	}
	row, _ := m.currentRow(int(viewServices))
	return m.reviewOf(row.product, "restart "+svc, func(a ConsoleAction) bool { return a.Service == svc })
}

func (m *consoleModel) actKey(k string) tea.Cmd {
	a := m.acting
	switch a.stage {
	case actMenu:
		return m.paletteKey(k)
	case actTyping:
		return m.fieldKey(k)
	}
	switch k {
	case "q", "ctrl+c":
		return m.quit()
	case "up", "k":
		if m.scene() == sceneReview && m.buttonRow(-1) {
			return nil
		}
		m.scrollReview(-1)
		return nil
	case "down", "j":
		if m.scene() == sceneReview && m.buttonRow(1) {
			return nil
		}
		m.scrollReview(1)
		return nil
	case "pgup":
		m.scrollReview(-m.height / 2)
		return nil
	case "pgdown":
		m.scrollReview(m.height / 2)
		return nil
	case "J":
		m.scrollPreview(1)
		return nil
	case "K":
		m.scrollPreview(-1)
		return nil
	case "w":
		return m.nextWidth()
	case "ctrl+p":
		// The palette again, after a review that failed: anywhere else a
		// stray key would throw away the review.
		if a.stage == actReview && a.err != nil && !a.setup {
			cmd := m.openActOf(a.product)
			m.acting.onActions = true
			return cmd
		}
		return nil
	}
	if m.scene() != sceneReview {
		return nil // a command with no review, starting
	}
	cmd, _ := m.askKey(k)
	return cmd
}

// scrollReview scrolls the plan, or where a narrow terminal shows the facts in
// its place, those.
func (m *consoleModel) scrollReview(step int) {
	if m.scene() != sceneReview {
		return
	}
	if m.layout().list.w == 0 {
		m.scrollPreview(step)
		return
	}
	// Held to its end where it is drawn.
	m.acting.scroll = max(0, m.acting.scroll+step)
}

// cancelAct closes a review, or a restore's field, a setup's going back to its
// form.
func (m *consoleModel) cancelAct() tea.Cmd {
	m.closeAct()
	return nil
}

// typeable is pasted text as the field takes it: on one line, with no
// escape sequence or other control character.
func typeable(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r >= 0x80 && r <= 0x9f {
			return -1
		}
		return r
	}, ansi.Strip(s))
}

// fieldKey is a restore's field (spec 0085 row 37): every letter is typed, tab
// and the arrows move along its buttons, enter presses the lit one. The console
// compares nothing: restore does.
func (m *consoleModel) fieldKey(k string) tea.Cmd {
	a := m.acting
	switch k {
	case "ctrl+c":
		return m.quit()
	case "esc":
		return m.cancelAct()
	case "tab", "shift+tab", "left", "right", "up", "down", "enter":
		cmd, _ := m.askKey(k)
		return cmd
	}
	if typed, ok := typeInto(a.field, k); ok {
		a.field = typed
	}
	return nil
}

// typedReview is the field's Enter: the review of the restore with what was
// typed, once something was.
func (m *consoleModel) typedReview() tea.Cmd {
	a := m.acting
	if a.stage != actTyping || a.field == "" {
		return nil
	}
	action := a.actions[a.fieldAt]
	action.Typed = a.field
	return m.reviewAction(action)
}

// readNames reads the names in Config for the commands, which typing finds there too,
// once: on a later tick, where all four places are taken now.
func (m *consoleModel) readNames() tea.Cmd {
	a := m.acting
	if a == nil || !a.names {
		return nil
	}
	cmd := m.readPanel(panelConfig)
	a.names = !m.peek(panelKey{m.selected, panelConfig}).pending
	return cmd
}

func (m *consoleModel) actUpdate(msg tea.Msg) tea.Cmd {
	a := m.acting
	switch msg := msg.(type) {
	case offerMsg:
		if a == nil || msg.gen != a.gen {
			return nil
		}
		moved := a.unseen && !m.at(a.from)
		a.actions, a.err, a.read = msg.actions, msg.err, true
		if a.want != nil {
			a.stage = actMenu
			var found []int
			for i, action := range a.actions {
				if !action.CopyOnly && a.want(action) {
					found = append(found, i)
				}
			}
			if len(found) == 1 && (!moved || a.actions[found[0]].Direct) {
				return m.startReview(found[0])
			}
			if moved && !a.queued {
				// Its question is not asked over what was opened since, and why it
				// cannot be is said beside that.
				switch {
				case msg.err != nil:
					m.asideLost(a, msg.err.Error())
				case len(found) == 0:
					m.asideLost(a, "it is not offered now")
				default:
					m.acting = nil
					a.stop()
				}
				return nil
			}
			a.unseen = false
			if a.queued {
				// Not offered to check after all: its row says why, and
				// the rest wait for c.
				why := "the console offers no check for it now"
				if msg.err != nil {
					why = oneLine(msg.err.Error())
				}
				m.endRound(why)
				return nil
			}
			a.typed = a.wantFilter
		}
		if a.onActions {
			a.cursor = slices.IndexFunc(m.paletteShown(), func(r paletteRow) bool { return r.kind == paletteRun || r.kind == paletteCopy || r.kind == paletteOpen })
			a.cursor = max(0, a.cursor)
		}
		a.names = m.selected != "" && m.due(panelKey{m.selected, panelConfig}, false)
		return m.readNames()
	case reviewMsg:
		if a == nil || msg.gen != a.gen {
			return nil
		}
		if m.refused(msg.review, msg.err) {
			return nil
		}
		a.stage, a.button, a.scroll = actReview, 0, 0
		if msg.err != nil {
			a.err, a.review.Passed = msg.err, false
			return nil
		}
		a.review = msg.review
	case handOverMsg:
		if a == nil || msg.gen != a.gen {
			return nil
		}
		if msg.err != nil {
			// Void: what was reviewed is not what would run.
			a.stage, a.err, a.review.Passed = actReview, msg.err, false
			return nil
		}
		label := a.review.Action.Label
		if a.setup {
			// What is listed now, to open on what the command makes.
			m.madeBy = &setupRun{before: map[string]bool{}, fields: m.settingUp.fields}
			for _, e := range m.entries {
				m.madeBy.before[e.Product] = true
			}
		}
		m.closeAct()
		m.handing.Store(true)
		return tea.Exec(msg.cmd, func(err error) tea.Msg { return handedBackMsg{label: label, err: err} })
	case handedBackMsg:
		if m.root != nil && m.root.Err() != nil {
			// Cancelled while the command had the terminal: before handing
			// is cleared, so endOnSignal never finds both unset.
			m.signalled.Store(true)
		}
		m.handing.Store(false)
		m.outcome, m.outcomeOK = HandOverOutcome(msg.label, msg.err)
		if m.madeBy != nil && !m.madeBy.finished {
			// Done, the list read next opens on what it made; failed, the
			// answers are there to change. Finished already, this is a later
			// command's end, which says nothing of the setup's.
			if m.madeBy.finished = m.outcomeOK; !m.outcomeOK {
				m.madeBy = nil
			}
		}
		// What the command changed is not what the views show.
		return m.readAgain(m.selected)
	}
	return nil
}
