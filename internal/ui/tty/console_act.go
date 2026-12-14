package tty

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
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
	// HandOver reads the installation again and, when it is still the one
	// reviewed, returns the command to give the terminal to. An error voids
	// the review.
	HandOver func(ctx context.Context, product string, review ConsoleReview) (HandOverCommand, error)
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
	scroll  int
	review  ConsoleReview
	stop    context.CancelFunc
	// typed is the palette's filter, note what it last did: a copy, or a
	// theme; noteWarn when it did less than was asked. themeNote when the
	// note is a theme's, which the palette follows with why the theme is not
	// painted, as the terminal is now; themeN is the choice it is about, the
	// only one whose save may replace it.
	typed, note string
	noteWarn    bool
	themeNote   bool
	themeN      int64
	// want is the command a key asked for (R): its review opens as
	// soon as the commands are read, if exactly one is offered; otherwise
	// the palette opens filtered by wantFilter.
	want       func(ConsoleAction) bool
	wantFilter string
	// onActions puts the cursor on the first command once they are read,
	// for a; Enter waits for them.
	onActions bool
	// setup is the setup screen's command, for no installation yet.
	setup bool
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
func (m *consoleModel) openAct() tea.Cmd {
	if m.act.Offer == nil || m.selected == "" || !m.selectionShown() {
		m.closeAct()
		m.acting = &acting{product: m.selected, read: true, stop: func() {}}
		return nil
	}
	m.closeAct()
	m.actGen++
	ctx, stop := context.WithTimeout(m.ctx, consoleTimeout)
	a := &acting{product: m.selected, gen: m.actGen, stop: stop}
	m.acting = a
	offer, product, gen := m.act.Offer, a.product, a.gen
	return func() tea.Msg {
		actions, err := offer(ctx, product)
		return offerMsg{gen: gen, actions: actions, err: err}
	}
}

func (m *consoleModel) closeAct() {
	if m.acting != nil {
		m.acting.stop()
		m.acting = nil
	}
}

func (m *consoleModel) startReview(i int) tea.Cmd {
	a := m.acting
	if a.stage != actMenu || i < 0 || i >= len(a.actions) || a.actions[i].CopyOnly {
		return nil
	}
	a.stop()
	ctx, stop := context.WithTimeout(m.ctx, consoleReview)
	a.stage, a.stop, a.err, a.scroll = actReviewing, stop, nil, 0
	a.review = ConsoleReview{Action: a.actions[i]}
	review, product, action, gen := m.act.Review, a.product, a.actions[i], a.gen
	return func() tea.Msg {
		r, err := review(ctx, product, action)
		return reviewMsg{gen: gen, review: r, err: err}
	}
}

// confirm checks the installation is still the one reviewed. The terminal is
// handed over only on the answer, from the update loop.
func (m *consoleModel) confirm() tea.Cmd {
	a := m.acting
	if a.stage != actReview || !a.review.Passed {
		return nil
	}
	a.stop()
	ctx, stop := context.WithTimeout(m.ctx, consoleTimeout)
	a.stage, a.stop, a.err = actChecking, stop, nil
	handOver, product, review, gen := m.act.HandOver, a.product, a.review, a.gen
	return func() tea.Msg {
		cmd, err := handOver(ctx, product, review)
		return handOverMsg{gen: gen, cmd: cmd, err: err}
	}
}

// reviewOf is R: the review of the one command offered that want names, or
// the palette filtered to them where there are several, or none.
func (m *consoleModel) reviewOf(filter string, want func(ConsoleAction) bool) tea.Cmd {
	if m.act.Offer == nil || m.selected == "" || !m.selectionShown() {
		return nil
	}
	cmd := m.openAct()
	m.acting.want, m.acting.wantFilter = want, filter
	return cmd
}

// restartService is R: the review of restarting the service under the cursor
// (decision 18). Every other restart is the palette's.
func (m *consoleModel) restartService() tea.Cmd {
	svc := m.cursorServiceName()
	if svc == "" {
		return nil
	}
	return m.reviewOf("restart "+svc, func(a ConsoleAction) bool { return a.Service == svc })
}

func (m *consoleModel) actKey(k string) tea.Cmd {
	a := m.acting
	if a.stage == actMenu {
		return m.paletteKey(k)
	}
	switch k {
	case "q", "ctrl+c":
		return tea.Quit
	case "esc":
		m.closeAct()
		if a.setup {
			return m.reopenForm()
		}
		return nil
	case "up", "k", "down", "j":
		step := 1
		if k == "up" || k == "k" {
			step = -1
		}
		a.scroll = max(0, a.scroll+step)
		return nil
	case "y":
		// y alone: an Enter meant for the palette must never run a command.
		return m.confirm()
	case "c", "tab":
		return m.copyLine(a.review.Action.Line)
	case "a":
		// Only where the lines name it, after a review that failed: anywhere
		// else a stray a would throw away the review.
		if a.stage == actReview && a.err != nil && !a.setup {
			cmd := m.openAct()
			m.acting.onActions = true
			return cmd
		}
	}
	return nil
}

func (m *consoleModel) actUpdate(msg tea.Msg) tea.Cmd {
	a := m.acting
	switch msg := msg.(type) {
	case offerMsg:
		if a == nil || msg.gen != a.gen {
			return nil
		}
		a.actions, a.err, a.read = msg.actions, msg.err, true
		if a.want != nil {
			var found []int
			for i, action := range a.actions {
				if !action.CopyOnly && a.want(action) {
					found = append(found, i)
				}
			}
			if len(found) == 1 {
				return m.startReview(found[0])
			}
			a.typed = a.wantFilter
		}
		if a.onActions {
			a.cursor = slices.IndexFunc(m.paletteShown(), func(r paletteRow) bool { return r.kind == paletteRun || r.kind == paletteCopy })
			a.cursor = max(0, a.cursor)
		}
	case reviewMsg:
		if a == nil || msg.gen != a.gen {
			return nil
		}
		a.stage = actReview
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
		if s := m.settingUp; a.setup && s != nil {
			// What is listed now, to open on what the command makes.
			s.handed, s.before = true, map[string]bool{}
			for _, e := range m.entries {
				s.before[e.Product] = true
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
		var again tea.Cmd
		if s := m.settingUp; s != nil && s.handed {
			// Done, the list read next opens on what it made; failed,
			// the answers are there to change.
			s.handed, s.waiting, s.failed = false, m.outcomeOK, ""
			if !m.outcomeOK {
				s.failed = m.outcome
				again = m.reopenForm()
			}
		}
		// What the command changed is not what the views show: each is
		// read again, the machine's too, the on-request ones when next
		// asked for. A read
		// still out answers for before the command: it keeps its
		// in-flight mark, so nothing is asked twice, and is dropped when
		// it lands, to be read again.
		m.handovers++
		m.inventory.tried = time.Time{}
		for k, o := range m.panels {
			if k.product == m.selected || k.product == "" {
				o.tried = time.Time{}
			}
		}
		return tea.Batch(m.readInventory(), m.readVisible(true), again)
	}
	return nil
}
