package tty

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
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

// ConsoleAction is one allowlisted command for one installation.
type ConsoleAction struct {
	Label string   // what the operator chooses: "update to 1.3.0"
	Args  []string // the command's arguments, after the console's scope
	Line  string   // the whole command line, as it is shown
}

// ConsoleReview is an action with its dry run.
type ConsoleReview struct {
	Action ConsoleAction
	Plan   string // what the dry run printed
	// Passed is a dry run that exited 0. Only then is there anything to
	// run: a refusal in the plan is the command's gate, shown as it is.
	Passed bool
	// Identity is the installation as it was read for the review.
	Identity string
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

func (m *consoleModel) openAct() tea.Cmd {
	if m.act.Offer == nil || m.selected == "" || !m.selectionShown() {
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
	if a.stage != actMenu || i < 0 || i >= len(a.actions) {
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

func (m *consoleModel) actKey(k string) tea.Cmd {
	a := m.acting
	switch k {
	case "q", "ctrl+c":
		return tea.Quit
	case "esc":
		m.closeAct()
		return nil
	case "up", "k", "down", "j":
		step := 1
		if k == "up" || k == "k" {
			step = -1
		}
		if a.stage == actMenu {
			a.cursor = max(0, min(len(a.actions)-1, a.cursor+step))
		} else {
			a.scroll = max(0, min(strings.Count(a.review.Plan, "\n"), a.scroll+step))
		}
		return nil
	case "enter":
		return m.startReview(a.cursor)
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		return m.startReview(int(k[0] - '1'))
	case "y":
		return m.confirm()
	case "a":
		// Only where the lines name it, after a review that failed: anywhere
		// else a stray a would throw away the review or the menu.
		if a.stage == actReview && a.err != nil {
			return m.openAct()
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
		m.closeAct()
		return tea.Exec(msg.cmd, func(err error) tea.Msg { return handedBackMsg{label: label, err: err} })
	case handedBackMsg:
		m.outcome, m.outcomeOK = HandOverOutcome(msg.label, msg.err)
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
		return tea.Batch(m.readInventory(), m.readVisible(true))
	}
	return nil
}

func (m *consoleModel) actLines() []string {
	t, a := m.theme, m.acting
	lines := []string{t.Bold("ACT ON " + clean(a.product)), ""}
	switch a.stage {
	case actMenu:
		switch {
		case !a.read:
			return append(lines, t.Dim("reading what may be done…"))
		case a.err != nil:
			return append(lines, t.Fail(t.Symbols.Fail+" cannot list the actions: "+clean(a.err.Error())))
		case len(a.actions) == 0:
			return append(lines, t.Dim("nothing the console delegates applies to this installation"))
		}
		for i, action := range a.actions {
			cursor := "  "
			if i == a.cursor {
				cursor = t.Active(t.Symbols.Active) + " "
			}
			key := " "
			if i < 9 {
				key = fmt.Sprint(i + 1)
			}
			lines = append(lines, fmt.Sprintf("%s%s  %-24s %s", cursor, key, clean(action.Label), t.Dim(clean(action.Line))))
		}
		return append(lines, "", t.Dim("Enter or a number reviews it with the command's own dry run · Esc closes"))
	case actReviewing:
		return append(lines, t.Dim("running `"+clean(a.review.Action.Line)+" --dry-run`…"))
	}

	lines = append(lines, t.Highlight(clean(a.review.Action.Line)), "")
	var foot []string
	switch {
	case a.stage == actChecking:
		foot = []string{t.Dim("checking the installation is still the one reviewed…")}
	case a.err != nil:
		foot = []string{t.Warn(clean(a.err.Error())), t.Dim("a reviews again · Esc closes")}
	case a.review.Passed:
		foot = []string{
			t.OK("y runs it, with the terminal") + t.Dim(" · Esc cancels"),
			t.Dim("The command checks everything again in its own run, and its exit is its own."),
		}
	default:
		foot = []string{t.Warn("the dry run did not pass, so there is nothing to run") + t.Dim(" · Esc closes")}
	}
	plan := strings.Split(strings.TrimRight(a.review.Plan, "\n"), "\n")
	room := max(1, m.height-2-len(lines)-len(foot)-1)
	first := min(a.scroll, max(0, len(plan)-1))
	for _, l := range plan[first:min(len(plan), first+room)] {
		lines = append(lines, "  "+clean(l))
	}
	return append(append(lines, ""), foot...)
}
