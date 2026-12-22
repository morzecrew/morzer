package tty

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ui"
)

// The review (§5.5, RFC 0073 §5.8): the command's own dry run, drawn over the
// dimmed console beside what the console can read for itself. Only a dry run
// that passed offers Run, and the command checks everything again in its own
// run.

// lastRestart is how long service was down in its last restart, from the
// journal: the step that re-created it, or the whole restart where the
// record has no such step.
func (m *consoleModel) lastRestart(product, service string) (time.Duration, bool) {
	for _, rec := range m.historyOf(product) {
		if rec.Type != domain.OpTypeRestart || rec.Status != domain.StatusSucceeded || rec.DryRun ||
			rec.Flags["services"] != service || rec.FinishedAt.IsZero() {
			continue
		}
		for _, s := range rec.Steps {
			if s.ID == "recreate-services" && s.Status == domain.StepSucceeded {
				return time.Duration(s.DurationMS) * time.Millisecond, true
			}
		}
		return rec.FinishedAt.Sub(rec.StartedAt.Time), true
	}
	return 0, false
}

// stepTook is how long step id took in the last successful run of the same
// operation type, from the journal (row 64); of a restart, the last of the
// same service's, as lastRestart reads it. A run that failed or still goes
// says nothing of a whole run's steps.
func (m *consoleModel) stepTook(product string, opType domain.OperationType, service, id string) (time.Duration, bool) {
	for _, rec := range m.historyOf(product) {
		if rec.Type != opType || rec.Status != domain.StatusSucceeded || rec.DryRun ||
			opType == domain.OpTypeRestart && rec.Flags["services"] != service {
			continue
		}
		for _, s := range rec.Steps {
			if s.ID == id && s.Status == domain.StepSucceeded {
				return time.Duration(s.DurationMS) * time.Millisecond, true
			}
		}
	}
	return 0, false
}

// The phases of a run, as the review's bar draws them.
const (
	phaseServing = iota
	phaseDown
	phaseChecks
	phaseCount
)

var phaseNames = [phaseCount]string{"serving", "down", "checks"}

// downSteps are the steps during which the services are down; checkSteps those
// that run after them. A step before the first down step serves.
var (
	downSteps  = map[string]bool{"migrate": true, "start-services": true, "recreate-services": true}
	afterSteps = map[string]bool{
		"health-checks": true, "smoke-test": true, "record-state": true, "record-parameters": true,
		"retire-parameters": true, "prune-releases": true,
	}
)

// phases places each step that will run in its phase, or says it cannot: a
// plan with no down step, or a step after one that it cannot name, has no bar
// rather than a guess (p3#4).
func phases(steps []ReviewStep) ([]int, bool) {
	out := make([]int, len(steps))
	phase, down := phaseServing, false
	for i, s := range steps {
		switch {
		case downSteps[s.ID]:
			if phase == phaseChecks {
				return nil, false
			}
			phase, down = phaseDown, true
		case phase == phaseServing:
		case afterSteps[s.ID]:
			phase = phaseChecks
		default:
			return nil, false
		}
		out[i] = phase
	}
	return out, down
}

// opTypeOf is the operation an action's command journals.
func opTypeOf(args []string) domain.OperationType {
	switch {
	case len(args) == 0 || unjournaled(args) != "":
		return ""
	case args[0] == "self-update":
		// Journalled on every installation as the manager's update.
		return domain.OpTypeManagerUpdate
	}
	return domain.OperationType(args[0])
}

// unjournaled is what a command that is no operation of its first word's
// type does: a check and a download are no update, a verify no backup.
func unjournaled(args []string) string {
	switch {
	case len(args) == 2 && args[0] == "update" && args[1] == "--check":
		return "check"
	case len(args) == 2 && args[0] == "update" && args[1] == "--stage":
		return "download"
	case len(args) >= 2 && args[0] == "backup" && args[1] == "verify":
		return "verify"
	}
	return ""
}

// runKind is a run named in a word: its operation's type, or what it does.
func runKind(args []string) string {
	if k := unjournaled(args); k != "" {
		return k
	}
	return string(opTypeOf(args))
}

// reviewButtons are the review's (spec 0085 row 9): the command, where its
// review passed, then Copy command and Cancel.
func (m *consoleModel) reviewButtons() []button {
	a := m.acting
	var out []button
	if a.stage == actTyping {
		// Row 37: what was typed is reviewed, not run.
		if a.field != "" {
			out = append(out, button{label: "Review", key: "enter", press: m.typedReview})
		}
		return append(out, button{label: "Cancel", key: "esc", press: func() tea.Cmd { return m.actKey("esc") }})
	}
	if a.stage == actReview && a.review.Passed && a.err == nil {
		out = append(out, button{label: actionTitle(a.review.Action.Label), key: "enter", unlit: "y", press: m.confirm})
	}
	out = append(out, button{label: "Copy command", key: "c", press: func() tea.Cmd { return m.copyLine(a.review.Action.Line) }})
	if m.launching() {
		// Starting, it can no longer be cancelled.
		return out
	}
	return append(out, button{label: "Cancel", key: "esc", press: func() tea.Cmd { return m.actKey("esc") }})
}

// reviewLit is the button the light is on, -1 where Enter presses none: while
// the dry run is read, and over an empty field.
func (m *consoleModel) reviewLit() int {
	if a := m.acting; a.stage == actReview || a.stage == actTyping && a.field != "" {
		return m.reviewButton()
	}
	return -1
}

// reviewButton is the button tab is on: the first, until it moves.
func (m *consoleModel) reviewButton() int {
	return min(m.acting.button, len(m.reviewButtons())-1)
}

// spelled are the commands whose names are not their verbs.
var spelled = map[string]string{"backup": "back up", "rollback": "roll back"}

// actionTitle is an action's label as a button says it: "Roll back to 1.2.0".
func actionTitle(label string) string {
	verb, rest, _ := strings.Cut(label, " ")
	if v, ok := spelled[verb]; ok {
		verb = v
	}
	return capital(strings.TrimSpace(verb + " " + rest))
}

// reviewTitle is the action and the installation (§5.3): "Update
// dotdash-manager to 0.36.0". A setup's names what it sets up.
func (m *consoleModel) reviewTitle() string {
	a := m.acting
	if a.setup {
		return "Review: " + clean(a.review.Action.Label)
	}
	verb, rest, _ := strings.Cut(clean(a.review.Action.Label), " ")
	if verb == "restart" {
		return "Restart " + rest + " in " + clean(a.product)
	}
	if v, ok := spelled[verb]; ok {
		verb = v
	}
	return strings.Join(strings.Fields(capital(verb)+" "+clean(a.product)+" "+rest), " ")
}

// reviewCost is the review's one line of cost (§5.3, 0083 row 47), where the
// journal times every step that will run: "~25 s · manager down ~9 s".
func (m *consoleModel) reviewCost(r ConsoleReview, took []time.Duration, known []bool) string {
	var total, down time.Duration
	hurts := false
	for i, s := range r.Steps {
		if !s.WillRun {
			continue
		}
		if !known[i] {
			return ""
		}
		total += took[i]
		if downSteps[s.ID] {
			down, hurts = down+took[i], true
		}
	}
	if total == 0 {
		return ""
	}
	if !hurts {
		return about(total)
	}
	who := r.Action.Service
	if st, ok := m.status(); ok && who == "" {
		who = onlyService(st)
	}
	if who == "" {
		who = "services"
	}
	return about(total) + " " + m.g().dot + " " + clean(who) + " down " + about(down)
}

// reviewLines are the review's lines, for a box width wide.
func (m *consoleModel) reviewLines(width int) []string {
	p, g, a := m.palette, m.g(), m.acting
	r := a.review
	var lines []string
	for _, l := range ui.Wrap("$ "+clean(r.Action.Line), width) {
		lines = append(lines, p.Bold(l))
	}
	if r.Action.Does != "" {
		for _, l := range ui.Wrap(clean(r.Action.Does), width) {
			lines = append(lines, p.Secondary(l))
		}
	}
	switch {
	case a.stage == actTyping:
		action := a.actions[a.fieldAt]
		cursor := "▏"
		if !p.Unicode {
			cursor = "_"
		}
		lines = append(lines, "")
		for _, l := range ui.Wrap("type "+clean(action.Confirm)+" to restore over it", width) {
			lines = append(lines, p.Text(l))
		}
		lines = append(lines, p.Accent("> ")+p.Bold(clean(a.field))+p.Accent(cursor))
		for _, l := range ui.Wrap("restore compares it; its review shows what it would do", width) {
			lines = append(lines, p.Secondary(l))
		}
		return lines
	case a.stage == actReviewing:
		return append(lines, "", p.Secondary("running its dry run"+g.more))
	case a.stage == actChecking && r.Action.Direct:
		// Row 32: no review was read, so nothing was checked against one.
		return append(lines, "", p.Secondary("starting"+g.more))
	}
	opType := opTypeOf(r.Action.Args)
	took := make([]time.Duration, len(r.Steps))
	known := make([]bool, len(r.Steps))
	for i, s := range r.Steps {
		took[i], known[i] = m.stepTook(a.product, opType, r.Action.Service, s.ID)
	}
	if cost := m.reviewCost(r, took, known); cost != "" && !r.Action.Setup {
		lines = append([]string{p.Secondary(cost), ""}, lines...)
	}
	// What the dry run printed, as it printed it (RFC 0073 decision 41),
	// with the time the journal gives a step beside the line that numbers it.
	lines = append(lines, "", p.Bold("The plan"))
	for _, l := range strings.Split(strings.TrimRight(clean(r.Plan), "\n"), "\n") {
		cost := ""
		for i, s := range r.Steps {
			if s.WillRun && known[i] && strings.Contains(l, fmt.Sprintf("[%d/%d] ", i+1, len(r.Steps))) {
				cost = p.Secondary(about(took[i]))
			}
		}
		if cost == "" {
			for _, w := range ui.Wrap(l, width) {
				lines = append(lines, p.Text(w))
			}
			continue
		}
		// Wrapped whole, as an untimed line is, its time beside the first.
		for i, w := range ui.Wrap(l, width-ui.Width(cost)-1) {
			text := p.Text(w)
			if i == 0 {
				text += strings.Repeat(" ", max(1, width-ui.Width(text)-ui.Width(cost))) + cost
			}
			lines = append(lines, text)
		}
	}
	lines = append(lines, m.phaseBar(r.Steps, took, known, width)...)
	lines = append(lines, m.reviewSafety(r)...)
	lines = append(lines, "")
	switch {
	case a.stage == actChecking:
		lines = append(lines, p.Secondary("checking the installation is still the one reviewed"+g.more))
	case a.err != nil:
		lines = append(lines, p.Warn(p.Symbols.Warn+" "+clean(oneLine(a.err.Error()))))
	case r.Passed:
		lines = append(lines, p.Secondary("The command checks everything again in its own run; a review is not authorization."))
	default:
		lines = append(lines, p.Warn(p.Symbols.Warn+" the dry run did not pass, so there is nothing to run"))
	}
	if a.note != "" {
		lines = append(lines, p.OK(p.Symbols.OK+" "+clean(a.note)))
	}
	return lines
}

// phaseBar is §5.5's "when it hurts": the run as a bar of three phases, each
// with when it starts where every step in it has a time the journal holds.
func (m *consoleModel) phaseBar(steps []ReviewStep, took []time.Duration, known []bool, width int) []string {
	place, ok := phases(steps)
	if !ok {
		return nil
	}
	p, g := m.palette, m.g()
	var total [phaseCount]time.Duration
	timed := [phaseCount]bool{true, true, true}
	present := [phaseCount]bool{}
	for i, s := range steps {
		if !s.WillRun {
			continue
		}
		present[place[i]] = true
		if known[i] {
			total[place[i]] += took[i]
		} else {
			timed[place[i]] = false
		}
	}
	var shown []int
	for ph := range phaseCount {
		if present[ph] {
			shown = append(shown, ph)
		}
	}
	if len(shown) == 0 {
		return nil
	}
	allTimed, sum := true, time.Duration(0)
	for _, ph := range shown {
		allTimed = allTimed && timed[ph] && total[ph] > 0
		sum += total[ph]
	}
	barW := max(len(shown)*8, width-2)
	widths := make([]int, len(shown))
	// Each phase has room first, and the rest goes by time: what one long
	// phase takes cannot leave the last a negative width.
	const least = 4
	rest := barW - least*len(shown)
	used := 0
	for i, ph := range shown {
		switch {
		case i == len(shown)-1:
			widths[i] = barW - used
		case allTimed:
			widths[i] = least + int(int64(rest)*int64(total[ph])/int64(sum))
		default:
			// Without every time, the phases are drawn alike: a width
			// would be a guess.
			widths[i] = barW / len(shown)
		}
		used += widths[i]
	}
	style := [phaseCount]func(string) string{p.OK, p.Fail, p.Accent}
	var bar, times, legend strings.Builder
	at, startKnown := time.Duration(0), true
	for i, ph := range shown {
		bar.WriteString(style[ph](strings.Repeat(g.h, widths[i])))
		label := ""
		if startKnown {
			label = "0"
			if at > 0 {
				label = clock(at)
			}
		}
		times.WriteString(label + strings.Repeat(" ", max(1, widths[i]-ui.Width(label))))
		name := phaseNames[ph]
		if timed[ph] && total[ph] > 0 {
			name += " " + about(total[ph])
		}
		legend.WriteString(style[ph](g.h+g.h) + " " + p.Secondary(name) + "   ")
		at += total[ph]
		startKnown = startKnown && timed[ph]
	}
	return []string{"", p.Bold("When it hurts"), bar.String(), p.Secondary(strings.TrimRight(times.String(), " ")), strings.TrimRight(legend.String(), " ")}
}

// reviewSafety is what keeps the operator safe and what to watch, as far as
// the console can read it: the backup the plan takes first, the release a
// rollback returns to, the lock, and services not well now.
func (m *consoleModel) reviewSafety(r ConsoleReview) []string {
	p, sym := m.palette, m.palette.Symbols
	var safe, warn []string
	for _, s := range r.Steps {
		if s.WillRun && (s.ID == "pre-update-backup" || s.ID == "restore-point") {
			line := clean(s.Description)
			// A restore point takes no backup: it keeps the release
			// that was running, to bring back on failure.
			if s.ID == "pre-update-backup" {
				line = "a backup is taken first: " + line
			}
			safe = append(safe, p.OK(sym.OK)+" "+p.Text(line))
			break
		}
	}
	// A setup acts on no installation yet: the selected one's lock and
	// services are not its own (row 53).
	st, ok := m.statusOf(m.acting.product)
	ok = ok && !r.Action.Setup
	if ok && st.CurrentRelease != nil && opTypeOf(r.Action.Args) == domain.OpTypeUpdate {
		// Kept to return to, not a promise: rollback refuses past a
		// migration the new release says cannot be undone.
		safe = append(safe, p.OK(sym.OK)+" "+p.Text("it keeps "+st.CurrentRelease.Version.String()+
			" to roll back to, if the migrations can be undone"))
	}
	if ok {
		if l := st.LockHeldBy; l != nil {
			warn = append(warn, p.Warn(sym.Warn)+" "+p.Text(fmt.Sprintf("the lock is held by %s %s, pid %d", l.Type, clean(l.OperationID), l.PID)))
		} else {
			safe = append(safe, p.OK(sym.OK)+" "+p.Text("the lock is free; the command takes it"))
		}
		for _, svc := range st.Services {
			if c := ui.ServiceCondition(svc, st.Stopped != nil); c == ui.ConditionFailed {
				warn = append(warn, p.Warn(sym.Warn)+" "+p.Text(clean(svc.Name)+" is "+clean(ui.ServiceStateText(svc))+" now"))
			}
		}
	}
	var out []string
	if len(safe) > 0 {
		out = append(append(out, "", p.Bold("What keeps you safe")), safe...)
	}
	if len(warn) > 0 {
		out = append(append(out, ""), warn...)
	}
	return out
}
