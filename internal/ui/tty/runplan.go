package tty

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/ui"
)

// A command's plan as a list (spec 0086 rows 16 and 19): its steps in the groups
// they fall in, each with its time and a bar of it. A review draws it, and the run
// that follows keeps every step on its row.

const (
	// planCells is a bar's cells a second, planBar the longest one.
	planCells = 3
	planBar   = 30
)

// planStep is a step as the list draws it.
type planStep struct {
	id, name string
	state    stepState
	// took is how long it took, or is taking; last what it took in the last
	// run of the same action, where timed says the journal has it.
	took, last time.Duration
	timed      bool
	// says is what stands in its time's place.
	says     string
	progress float64
}

// planGroup is the steps of one phase.
type planGroup struct {
	name, note string
	down       bool
	steps      []planStep
}

type planList struct {
	groups []planGroup
	// idle is how many steps have nothing to do.
	idle int
	// at is the step chosen, "" in a review: the one running, the one that
	// failed, or the last.
	at string
	// over says its run ended, and ok that it did what it was asked.
	over, ok bool
}

// planGroups are the phases as groups; a plan phases cannot place is one, with no
// name.
func planGroups(placed bool) []planGroup {
	if !placed {
		return []planGroup{{}}
	}
	return []planGroup{
		{name: "Prepare", note: "services stay up"},
		{name: "Switch", note: "services down", down: true},
		{name: "Check"},
	}
}

// phaseOf is the phase of a step no plan placed, after the ones before it.
func phaseOf(id string) int {
	switch {
	case downSteps[id]:
		return phaseDown
	case afterSteps[id]:
		return phaseChecks
	}
	return phaseServing
}

// reviewPlan is the plan under review.
func (m *consoleModel) reviewPlan() planList {
	a := m.acting
	r := a.review
	place, ok := phases(r.Steps)
	pl := planList{groups: planGroups(ok)}
	for i, s := range r.Steps {
		if !s.WillRun {
			pl.idle++
			continue
		}
		st := planStep{id: s.ID, name: s.Description, progress: -1}
		st.last, st.timed = m.stepTook(a.product, opTypeOf(r.Action.Args), r.Action.Service, s.ID)
		g := 0
		if ok {
			g = place[i]
		}
		pl.groups[g].steps = append(pl.groups[g].steps, st)
	}
	return pl
}

// runPlan is the plan of the run in place, each step as its stream has it. A step
// the plan did not list goes at the end of its group.
func (m *consoleModel) runPlan() planList {
	r := m.run
	place, ok := phases(r.plan)
	pl := planList{groups: planGroups(ok), over: r.ended, ok: r.ok}
	now := m.now()
	if r.ended {
		// One its stream never ended took no longer than the run.
		now = r.endedAt
	}
	add := func(g int, st planStep, v *stepView) {
		st.progress = -1
		st.last, st.timed = m.stepTook(r.product, opTypeOf(r.action.Args), r.action.Service, st.id)
		if v != nil {
			st.state, st.took, st.progress = v.state, v.duration, v.progress
			if v.state == stateActive {
				st.took = now.Sub(r.stepAt)
			}
			if v.state == stateSkipped {
				// Planned, so it keeps the row the review gave it.
				st.says = "nothing to do"
			}
		}
		if r.ended && (st.state == statePending || st.state == stateActive) {
			switch {
			case st.state == statePending && r.ok:
				st.says = " " // its stream did not say
			case st.state == statePending:
				st.says = "not reached"
			case r.ok:
				st.state = stateDone
			default:
				st.state = stateFailed
			}
		}
		pl.groups[g].steps = append(pl.groups[g].steps, st)
	}
	seen := map[string]bool{}
	for i, s := range r.plan {
		v := r.steps.step(s.ID)
		if !s.WillRun && (v == nil || v.state == stateSkipped || v.state == statePending) {
			pl.idle++
			seen[s.ID] = true
			continue
		}
		if !s.WillRun {
			continue // it ran after all: added below
		}
		seen[s.ID] = true
		g := 0
		if ok {
			g = place[i]
		}
		add(g, planStep{id: s.ID, name: s.Description}, v)
	}
	for i := range r.steps.steps {
		v := &r.steps.steps[i]
		if seen[v.id] && v.id != "" || len(r.plan) > 0 && v.id == "" {
			// Drawn already, or announced under the plan's own words.
			continue
		}
		if v.state == stateSkipped {
			pl.idle++
			continue
		}
		g := 0
		if ok {
			g = phaseOf(v.id)
		}
		add(g, planStep{id: v.id, name: v.description}, v)
	}
	if len(r.plan) == 0 && len(r.steps.steps) == 0 {
		// Its stream carries no step (spec 0085 row 41): it is one.
		st := planStep{id: "run", name: actionTitle(r.action.Label), state: stateActive, progress: -1, took: now.Sub(r.started)}
		if r.ended {
			st.took, st.state = r.took, stateDone
			if !r.ok {
				st.state = stateFailed
			}
		}
		pl.groups[0].steps = append(pl.groups[0].steps, st)
	}
	pl.at = pl.chosen()
	return pl
}

// chosen is the step a run is on: running, else failed, else the last done, else
// the first.
func (pl planList) chosen() string {
	first, done := "", ""
	for _, want := range []stepState{stateActive, stateFailed} {
		for _, g := range pl.groups {
			for _, s := range g.steps {
				if s.state == want {
					return s.id
				}
			}
		}
	}
	for _, g := range pl.groups {
		for _, s := range g.steps {
			if first == "" {
				first = s.id
			}
			if s.state == stateDone || s.state == stateCompensated {
				done = s.id
			}
		}
	}
	if done != "" {
		return done
	}
	return first
}

// step is the step the plan is on.
func (pl planList) step() planStep {
	for _, g := range pl.groups {
		for _, s := range g.steps {
			if s.id == pl.at {
				return s
			}
		}
	}
	return planStep{}
}

// planTime is what a step's time says.
func (m *consoleModel) planTime(s planStep) string {
	p := m.palette
	switch s.state {
	case stateDone, stateFailed:
		return p.Text(clock(s.took))
	case stateCompensated:
		return p.Warn("undone")
	case stateActive:
		if s.last >= time.Second {
			return p.Text(clock(s.took)) + p.Secondary(" of "+clock(s.last))
		}
		return p.Text(clock(s.took))
	}
	switch {
	case s.says != "":
		return p.Secondary(s.says)
	case s.timed:
		return p.Secondary(about(s.last))
	}
	return ""
}

// planMark is a step's symbol.
func (m *consoleModel) planMark(s planStep) string {
	p, sym := m.palette, m.palette.Symbols
	switch s.state {
	case stateDone:
		return p.Secondary(sym.OK)
	case stateFailed:
		return p.Fail(sym.Fail)
	case stateCompensated:
		return p.Warn(sym.Compensated)
	case stateActive:
		return p.Accent(m.spinner())
	}
	return p.Faint(sym.Pending)
}

// planBarOf is a step's time as a bar, cells a second long: what is spent of it,
// then what is left, which the lit row's one role cannot tell apart, so there it
// is not drawn. Once the run is over a bar is only what was, and how it ended is what
// there is to see.
func (m *consoleModel) planBarOf(s planStep, down, over bool, cells float64, lit bool) string {
	p, g := m.palette, m.barGlyph()
	size := func(d time.Duration) int { return int(d.Seconds()*cells + 0.5) }
	tone := p.Accent
	switch {
	case over:
		tone = p.Secondary
	case down:
		tone = p.Warn
	}
	switch s.state {
	case stateDone:
		return tone(strings.Repeat(g, size(s.took)))
	case stateFailed:
		return p.Fail(strings.Repeat(g, size(s.took)))
	case stateActive:
		whole := max(size(s.took), size(s.last))
		spent := size(s.took)
		if s.progress >= 0 {
			spent = int(float64(whole) * min(1, s.progress))
		}
		if lit {
			return strings.Repeat(g, spent)
		}
		return tone(strings.Repeat(g, spent)) + m.unspent(whole-spent)
	case stateCompensated:
		return ""
	}
	if s.says != "" {
		return ""
	}
	if m.scene() == sceneReview {
		// Nothing has run: the plan's own times are what there is to see.
		return tone(strings.Repeat(g, size(s.last)))
	}
	return m.unspent(size(s.last))
}

// unspent is the part of a bar still to come: faint, and with colour off, which
// cannot tell it from the rest, not drawn.
func (m *consoleModel) unspent(cells int) string {
	if !m.palette.Colour {
		return strings.Repeat(" ", cells)
	}
	return m.palette.Faint(strings.Repeat(m.barGlyph(), cells))
}

// planLines are the plan's lines, width wide, and the one of the step it is on,
// -1 in a review.
func (m *consoleModel) planLines(pl planList, width int, lit bool) (lines []string, on int) {
	p, g := m.palette, m.g()
	on = -1
	name, clockW, longest := 0, 0, time.Duration(0)
	for _, gr := range pl.groups {
		for _, s := range gr.steps {
			name = max(name, ui.Width(clean(s.name)))
			clockW = max(clockW, ui.Width(m.planTime(s)))
			longest = max(longest, s.took, s.last)
		}
	}
	// The mark and its cells, the name, its time, and what is left a bar.
	room := width - 5 - 2 - clockW - 2 - 2
	name = min(name, max(12, room))
	bar := min(planBar, room-name-2)
	cells := 0.0
	if longest >= time.Second && bar >= 6 {
		cells = min(planCells, float64(bar)/longest.Seconds())
	}
	for _, gr := range pl.groups {
		if len(gr.steps) == 0 {
			continue
		}
		if gr.name != "" {
			if len(lines) > 0 && m.roomy() {
				lines = append(lines, "")
			}
			says, tone := gr.note, p.Secondary
			switch {
			case gr.down && pl.over && pl.ok:
				says = "services were down"
			case gr.down && !pl.over:
				tone = p.Warn
			}
			head := "  " + p.Secondary(gr.name)
			if says != "" {
				at := 5 + name + 2 + clockW + 2
				if at+ui.Width(says) > width-2 {
					at = 0
				}
				head += strings.Repeat(" ", max(3, at-ui.Width(head))) + tone(says)
			}
			lines = append(lines, head)
		}
		for _, s := range gr.steps {
			label := ui.Truncate(clean(s.name), name, g.more)
			label += strings.Repeat(" ", name-ui.Width(label))
			tone := p.Text
			if s.state == statePending && m.scene() != sceneReview {
				tone = p.Secondary
			}
			took := m.planTime(s)
			line := "  " + m.planMark(s) + "  " + tone(label) + "  " + strings.Repeat(" ", clockW-ui.Width(took)) + took
			tail, chosen := "", s.id == pl.at && pl.at != ""
			if cells > 0 {
				tail = "  " + m.planBarOf(s, gr.down, pl.over, cells, chosen && lit)
			}
			if chosen {
				on = len(lines)
				lines = append(lines, m.chosenStep(line, tail, width, lit))
			} else {
				lines = append(lines, line+tail)
			}
		}
	}
	if pl.idle > 0 {
		if m.roomy() && len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, "     "+p.Secondary(idleSteps(pl.idle)))
	}
	return lines, on
}

// chosenStep is the row of the step a run is on, its bar in its own colours where
// it is not lit: it is what moves.
func (m *consoleModel) chosenStep(line, bar string, width int, lit bool) string {
	if lit || !m.palette.Colour {
		return m.chosenRow(line+bar, width, lit)
	}
	lead := ui.Width(line)
	bar += strings.Repeat(" ", max(0, width-lead-ui.Width(bar)))
	return m.chosenRow(line, lead, false) + paint(bar, m.palette.Selected())
}

// planColumn is a plan in r under its title, scrolled to at, or to where the step
// it is on shows while at follows it.
func (m *consoleModel) planColumn(r rect, pl planList, at *int, follow bool) []string {
	out := m.listTop(r)
	lines, on := m.planLines(pl, r.w, m.focused() == paneTable)
	height := max(0, r.h-len(out))
	if follow && on >= 0 {
		// With what it says under it.
		*at = keepOnScreen(keepOnScreen(*at, on, height), min(on+1, len(lines)-1), height)
	}
	return append(out, scrolled(lines, at, height)...)
}

// planned says a review has a plan to draw as a list: a dry run that passed, with
// steps that will run.
func (m *consoleModel) planned() bool {
	r := m.acting.review
	return r.Passed && slices.ContainsFunc(r.Steps, func(s ReviewStep) bool { return s.WillRun })
}

// drawn says the console draws the plan itself: its steps, or what a prune removes.
func (m *consoleModel) drawn() bool {
	r := m.acting.review
	return m.planned() || r.Passed && r.Prune != nil
}

// reviewColumn is the plan of a review, or what the dry run printed where there is
// no plan to draw: a command with none, or one refused.
func (m *consoleModel) reviewColumn(r rect) []string {
	a := m.acting
	if m.planned() {
		return m.planColumn(r, m.reviewPlan(), &a.scroll, false)
	}
	out := m.listTop(r)
	var lines []string
	if a.review.Passed && a.review.Action.Change != nil {
		// A setting's dry run has no step to list (spec 0087 row 26).
		return append(out, "  "+m.palette.Text("No service is touched."))
	}
	if res := a.review.Prune; a.review.Passed && res != nil {
		return append(out, scrolled(m.pruneLines(*res, a.review.Action.Keeps), &a.scroll, max(0, r.h-len(out)))...)
	}
	for _, l := range wrapped(strings.Split(strings.TrimRight(clean(a.review.Plan), "\n"), "\n"), r.w-4) {
		lines = append(lines, "  "+m.palette.Text(l))
	}
	return append(out, scrolled(lines, &a.scroll, max(0, r.h-len(out)))...)
}

// planLonger says a review's plan has more than the list has room for.
func (m *consoleModel) planLonger() bool {
	r, a := m.layout().list, m.acting
	if r.w == 0 {
		return false
	}
	at := a.scroll
	defer func() { a.scroll = at }()
	a.scroll = 1 << 20
	m.reviewColumn(r) // holds it to the last row there is
	return a.scroll > 0
}

// planSummary is the plan as one line a phase, where there is no room beside the
// facts for its steps: how long each takes, and a bar of it.
func (m *consoleModel) planSummary(pl planList, width int) []string {
	p := m.palette
	run := 0
	for _, g := range pl.groups {
		run += len(g.steps)
	}
	if run == 0 {
		return nil
	}
	var out []string
	if len(pl.groups) > 1 {
		totals := make([]time.Duration, len(pl.groups))
		longest := time.Duration(0)
		for i, g := range pl.groups {
			for _, s := range g.steps {
				totals[i] += s.last
			}
			if slices.ContainsFunc(g.steps, func(s planStep) bool { return !s.timed }) {
				// Not timed whole: a bar would be a guess.
				totals[i] = -1
			}
			longest = max(longest, totals[i])
		}
		bar := min(planBar, width-20-15)
		for i, g := range pl.groups {
			if len(g.steps) == 0 {
				continue
			}
			line, took := p.Text(fmt.Sprintf("%-8s", g.name)), ""
			if totals[i] >= 0 {
				took = about(totals[i])
			}
			line += p.Secondary(fmt.Sprintf(" %7s", took))
			tone := p.Accent
			if g.down {
				tone = p.Warn
			}
			if n := barCells(totals[i], longest, bar); n > 0 && longest >= time.Second {
				line += "  " + tone(strings.Repeat(m.barGlyph(), max(1, n)))
			}
			if g.down {
				line += "  " + p.Warn(g.note)
			}
			out = append(out, line)
		}
		out = append(out, "")
	}
	says := pluralise(run, "step runs.", "steps run.")
	if pl.idle > 0 {
		says += " " + idleSteps(pl.idle) + "."
	}
	return append(out, p.Secondary(says))
}

// idleSteps says how many steps will not run.
func idleSteps(n int) string {
	return pluralise(n, "more has nothing to do", "more have nothing to do")
}
