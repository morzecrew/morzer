package tty

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ui"
)

// The review (RFC 0073 §5.8, spec 0086 rows 16 and 17): the command's own dry
// run as a plan in the list, and in the detail what the console can read for
// itself. Only a dry run that passed offers the command, and it checks everything
// again in its own run.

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

// The phases of a run, as its plan's groups.
const (
	phaseServing = iota
	phaseDown
	phaseChecks
)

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
// plan with no down step, or a step after one that it cannot name, has no groups
// rather than a guess (spec 0085 p3#4).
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
	case len(args) >= 2 && args[0] == "release" && args[1] == "prune":
		return "removal"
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

// reviewButtons are the review's (spec 0086 row 17): the command, where its
// review passed, then Cancel, the dry run as printed, and the command's line. A
// narrow terminal's has the plan too, which its facts leave no room for.
func (m *consoleModel) reviewButtons() []button {
	a := m.acting
	var out []button
	if reading := a.stage == actReviewing || a.reviewNext; reading || a.stage == actReview && a.review.Passed && a.err == nil {
		label := actionTitle(a.review.Action.Label)
		if c := a.review.Action.Change; c != nil {
			// Its name is the title over it.
			if label = "Change now"; c.Unset {
				label = "Reset now"
			}
		}
		if isPrune(a.review.Action) {
			label = "Remove now"
		}
		// While its dry run is read there is nothing to press yet.
		out = append(out, button{label: label, key: "enter", unlit: "y", press: m.confirm, faint: reading})
	}
	if !m.launching() {
		// Starting, it can no longer be cancelled.
		out = append(out, button{label: "Cancel", key: "esc", press: m.cancelAct})
	}
	if a.stage == actReview && a.review.Plan != "" && (m.drawn() || !m.placesFit()) {
		// Where the list does not show it already.
		out = append(out, button{label: "Show dry run", key: "s", press: func() tea.Cmd { return m.openLog(logView{kind: logDryRun}) }})
	}
	if a.review.Action.Line != "" {
		out = append(out, button{label: "Copy command", key: "c", press: func() tea.Cmd { return m.copyLine(a.review.Action.Line) }})
	}
	if a.stage == actReview && !m.placesFit() && m.drawn() {
		label := "Show plan"
		if a.plan {
			label = "Show facts"
		}
		out = append(out, button{label: label, key: "p", press: func() tea.Cmd { a.plan = !a.plan; return nil }})
	}
	return out
}

// fieldButtons are a restore's field's (spec 0085 row 37): what was typed is
// reviewed, not run.
func (m *consoleModel) fieldButtons() []button {
	return []button{
		{label: "Review", key: "enter", press: m.typedReview, faint: m.acting.field == ""},
		{label: "Cancel", key: "esc", press: m.cancelAct},
	}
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
	if c := a.review.Action.Change; c != nil || isPrune(a.review.Action) {
		title := capital(clean(a.review.Action.Label))
		if a.product != m.selected {
			title += " in " + clean(a.product)
		}
		return title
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

// reviewCost is how long the steps that will run take, and for how long the
// services are down, where the journal times every one of them.
func (m *consoleModel) reviewCost(product string, r ConsoleReview) (total, down time.Duration, ok bool) {
	for _, s := range r.Steps {
		if !s.WillRun {
			continue
		}
		took, known := m.stepTook(product, opTypeOf(r.Action.Args), r.Action.Service, s.ID)
		if !known {
			return 0, 0, false
		}
		total += took
		if downSteps[s.ID] {
			down += took
		}
	}
	return total, down, total > 0
}

// reviewDetail is what a review has to say beside its plan (row 17): each fact
// only where it is known, then the command.
func (m *consoleModel) reviewDetail(width int) (title, right string, lines []string) {
	p, g, a := m.palette, m.g(), m.acting
	r := a.review
	say := func(tone func(string) string, text string) {
		for _, l := range ui.Wrap(clean(text), width) {
			lines = append(lines, tone(l))
		}
	}
	if c := r.Action.Change; c != nil && r.Action.Line != "" {
		say(p.Accent, m.changes(*c))
	}
	if gone := r.Action.Removes; len(gone) > 0 {
		say(p.Accent, inWords(gone))
	}
	if r.Action.Does != "" {
		say(p.Secondary, r.Action.Does)
	}
	lines = append(lines, "")
	switch {
	case a.stage == actReviewing, a.reviewNext:
		lines = append(lines, p.Secondary("running its dry run"+g.more))
	case a.stage == actChecking:
		lines = append(lines, p.Secondary("checking the installation is still the one reviewed"+g.more))
	case a.err != nil:
		say(p.Fail, p.Symbols.Fail+" "+oneLine(a.err.Error()))
	case !r.Passed:
		say(p.Fail, p.Symbols.Fail+" the dry run did not pass, so there is nothing to run")
		say(p.Text, refusal(r.Plan))
	default:
		lines = append(lines, m.reviewFacts(r)...)
		if !m.placesFit() {
			// Its steps are p away: how many, and how long each phase is.
			lines = append(append(lines, ""), m.planSummary(m.reviewPlan(), width)...)
		}
		lines = append(lines, "")
		say(p.Secondary, "Nothing has run yet. The command checks all of this again when it starts.")
	}
	lines = append(lines, "")
	if r.Action.Line != "" {
		say(p.Secondary, "$ "+r.Action.Line)
	}
	return m.reviewTitle(), "", append(lines, m.actNote(width)...)
}

// changes is what a change makes of a value, '1080 → 1443' (spec 0087 row 26).
func (m *consoleModel) changes(c ConfigChange) string {
	to := "its default"
	if !c.Unset {
		to = stripped(m.shortValue(c.Value, c.Type))
	} else if v, ok := m.valueNamed(c.Name); ok && v.def != nil {
		to = stripped(m.shortValue(*v.def, c.Type))
	}
	return stripped(m.shortValue(c.Old, c.Type)) + " " + m.g().arrow + " " + to
}

// refusal is why a dry run did not pass: its error and what follows it, else the
// last thing it printed.
func refusal(plan string) string {
	said := strings.Split(strings.TrimSpace(plan), "\n")
	for i := len(said) - 1; i >= 0; i-- {
		if strings.HasPrefix(said[i], "error") {
			return strings.Join(said[i:], "\n")
		}
	}
	return said[len(said)-1]
}

// actNote is what the palette or a review last did, wrapped: a warning where it
// did less than was asked.
func (m *consoleModel) actNote(width int) []string {
	p, a := m.palette, m.acting
	if a.note == "" {
		return nil
	}
	style, sym := p.OK, p.Symbols.OK
	if a.noteWarn {
		style, sym = p.Warn, p.Symbols.Warn
	}
	out := []string{""}
	for _, l := range ui.Wrap(sym+" "+clean(a.note), width) {
		out = append(out, style(l))
	}
	return out
}

// reviewFacts are how long it takes and for how long the services are down, the
// backup it takes first, what it keeps to go back to, and what to watch, as far as
// the console can read them.
func (m *consoleModel) reviewFacts(r ConsoleReview) []string {
	p := m.palette
	product := m.acting.product
	// A setup's product is "", which has no status: the selected one's lock and
	// services are not its own (spec 0085 row 53).
	st, ok := m.statusOf(product)
	var out []string
	fact := func(label, value string) { out = append(out, m.fact(label, value)) }
	if total, down, timed := m.reviewCost(product, r); timed {
		fact("Takes", p.Text("about "+clock(total)))
		if down > 0 {
			who := r.Action.Service
			if ok && who == "" {
				who = onlyService(st)
			}
			if who == "" {
				who = "services"
			}
			fact("Down", p.Warn("about "+clock(down))+p.Secondary("  "+clean(who)))
		}
	}
	for _, s := range r.Steps {
		if !s.WillRun {
			continue
		}
		if s.ID == "pre-update-backup" {
			fact("Backup", p.Text("taken first"))
			break
		}
		if s.ID == "restore-point" {
			// It takes no backup: it keeps the release that was running, to
			// bring back on failure.
			fact("Keeps", p.Text(clean(s.Description)))
			break
		}
	}
	if res := r.Prune; res != nil {
		out = append(out, m.pruneFacts(*res)...)
	}
	if !ok {
		return out
	}
	if c := r.Action.Change; c != nil {
		if len(c.Services) > 0 {
			fact("Restarts", p.Text(clean(strings.Join(c.Services, ", "))))
		}
		switch {
		case c.Old == "" && c.WasSet:
			fact("Undo", p.Text("set it back to an empty value"))
		case c.Old == "":
			fact("Undo", p.Text("unset it"))
		case domain.LineCount(c.Old) > 1:
			fact("Undo", p.Text("edit it again")+p.Secondary("  what it was is not kept"))
		default:
			fact("Undo", p.Text("set it back to "+stripped(m.shortValue(c.Old, c.Type))))
		}
	}
	if c := st.CurrentRelease; c != nil && opTypeOf(r.Action.Args) == domain.OpTypeUpdate {
		// Kept to return to, not a promise: rollback refuses past a
		// migration the new release says cannot be undone.
		fact("Undo", p.Text(clean(c.Version.String())+" is kept")+p.Secondary("  if the migrations can be undone"))
	}
	if l := st.LockHeldBy; l != nil {
		fact("Lock", p.Warn(fmt.Sprintf("held by %s %s, pid %d", clean(l.Type), clean(l.OperationID), l.PID)))
	}
	for _, svc := range st.Services {
		if ui.ServiceCondition(svc, st.Stopped != nil) == ui.ConditionFailed {
			fact("Now", p.Warn(clean(svc.Name)+" is "+clean(ui.ServiceStateText(svc))))
		}
	}
	return out
}

// fieldLine is a field with text in it, and the cursor on its rune at, none at -1:
// the end of a text too long for it, or what is around the cursor.
func (m *consoleModel) fieldLine(text string, at, width int) string {
	return m.fieldOn(text, at, min(width, fieldMax)-2, func(s string) string { return m.palette.Press(s, false) })
}

// fieldOn is fieldLine as ground draws it, its text two cells less than width.
func (m *consoleModel) fieldOn(text string, at, width int, ground func(string) string) string {
	room := max(1, width-2)
	line, end := clean(text), 0
	if r := []rune(text); at >= 0 {
		// With the cell the next letter goes in.
		end = ui.Width(clean(string(r[:min(at, len(r))]))) + 1
	}
	from := max(0, end-room)
	line = ansi.Cut(line, from, from+room)
	field := ground(line + strings.Repeat(" ", max(0, room-ui.Width(line))))
	if at < 0 {
		return field
	}
	// Past the cell the field opens with.
	x := end - from
	return ansi.Cut(field, 0, x) + caret + ansi.Cut(field, x, ui.Width(field))
}

// fieldDetail asks for the installation's id before a restore over it is reviewed
// (spec 0085 row 37). The console compares nothing: restore does.
func (m *consoleModel) fieldDetail(width int) (title, right string, lines []string) {
	p, a := m.palette, m.acting
	action := a.actions[a.fieldAt]
	say := func(tone func(string) string, text string) {
		for _, l := range ui.Wrap(clean(text), width) {
			lines = append(lines, tone(l))
		}
	}
	// The field and what to type in it come first: a detail too short for all of
	// it draws those.
	if m.roomy() {
		lines = append(lines, "")
	}
	say(p.Text, "Type the installation's id to go on:")
	say(p.Secondary, action.Confirm)
	lines = append(lines, m.fieldLine(a.field, len([]rune(a.field)), width), "")
	if action.Does != "" {
		say(p.Secondary, action.Does)
	}
	if cost := m.actionCost(a.product, action); cost != "" {
		say(p.Warn, cost)
	}
	say(p.Secondary, "restore compares the id; its review shows what it would do")
	lines = append(lines, "")
	say(p.Secondary, "$ "+action.Line)
	return m.reviewTitle(), "", append(lines, m.actNote(width)...)
}
