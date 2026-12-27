package tty

import (
	"fmt"
	"strings"

	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
)

// detail is what the row under the cursor is, in full: its title, what its read
// says of itself, and its text, whose first line stands right under the title
// (spec 0086 row 9).
func (m *consoleModel) detail(width int) (title, right string, lines []string) {
	switch m.scene() {
	case sceneCommands:
		return m.paletteDetail(width)
	case sceneKeys:
		if m.width >= threeWide {
			lines = append(lines, "")
		}
		return symbolsTitle, "", append(lines, m.symbolLines(width)...)
	case sceneReview:
		return m.reviewDetail(width)
	case sceneField:
		return m.fieldDetail(width)
	case sceneQuit:
		return m.quitDetail()
	}
	p := m.palette
	defer func() {
		if lay := m.layout(); lay.list.w == 0 {
			// A narrow terminal's whole detail has no list above it to
			// say what the last thing pressed did, or a read that failed.
			if head := m.listHead(width, max(1, lay.detail.h/3)); len(head) > 0 {
				lines = append(append(head, ""), lines...)
			}
		}
	}()
	if m.nav.view == viewRun {
		return m.runDetail(width)
	}
	r, ok := m.currentRow(m.listID())
	if !ok {
		return "", "", nil
	}
	title = clean(r.label)
	switch m.nav.view {
	case viewSetup:
		return m.setupDetail(width)
	case viewOverview:
		if m.selected != "" {
			return m.overviewDetail(width)
		}
		return title, "", m.installationLines(r.product)
	case viewServices:
		return title, "", m.serviceLines()
	case viewReleases:
		t, lines := m.releaseLines(r)
		return t, "", lines
	case viewBackups:
		if m.selected == "" {
			return title, "", m.newestBackupLines(r.product)
		}
		return title, "", m.backupLines(m.backups(), r.key)
	case viewActivity:
		if r.key == runRowKey {
			steps, _ := m.planLines(m.runPlan(), width+2, false)
			lines := []string{p.Accent("running now"), ""}
			for _, l := range steps {
				lines = append(lines, strings.TrimPrefix(l, "  "))
			}
			return title, "", lines
		}
		for _, e := range m.journal() {
			if e.product+"/"+e.rec.ID == r.key {
				return capital(string(e.rec.Type)), m.tone(opLevel(e.rec))(string(e.rec.Status)), m.operationLines(e, width)
			}
		}
	case viewFleet:
		return title, "", m.fleetLines()
	case viewConfig:
		right, lines = m.configDetail(r, width)
		return title, right, lines
	case viewMorzer:
		return m.managerDetail(r)
	}
	return title, "", nil
}

// outcomeLine is how the last thing pressed ended.
func (m *consoleModel) outcomeLine() string {
	if m.outcomeOK {
		return m.palette.OK(clean(oneLine(m.outcome)))
	}
	return m.palette.Fail(clean(oneLine(m.outcome)))
}

// checkCounts is how checks ended: '1 failed, 2 to look at, 9 passed'.
func (m *consoleModel) checkCounts(fail, warn, ok int) string {
	p := m.palette
	var parts []string
	for _, c := range []struct {
		n    int
		what string
		tone func(string) string
	}{{fail, "failed", p.Fail}, {warn, "to look at", p.Warn}, {ok, "passed", p.Secondary}} {
		if c.n > 0 {
			parts = append(parts, c.tone(fmt.Sprintf("%d %s", c.n, c.what)))
		}
	}
	return strings.Join(parts, p.Secondary(", "))
}

// doctorLines are a report's: how many checks ended each way, then what failed and
// what to look at. A pass is counted alone, but for what it states of this machine;
// every one is listed in the report read in full.
func (m *consoleModel) doctorLines(d ops.DoctorReport, width int, every bool) []string {
	p, sym := m.palette, m.palette.Symbols
	lines := []string{m.checkCounts(d.Summary.Fail, d.Summary.Warn, d.Summary.OK)}
	// What doctor could not check here, before what it found: a pass is
	// worth less when a check that would have failed never ran.
	if len(d.NotRun) > 0 {
		lines = append(lines, p.Secondary("not run here: "+clean(strings.Join(d.NotRun, ", "))))
	}
	lines = append(lines, "")
	for _, want := range []events.CheckStatus{events.CheckFail, events.CheckWarn, events.CheckOK} {
		for _, r := range d.Results {
			if r.Status != want {
				continue
			}
			if want == events.CheckOK && !every && !r.Stated {
				continue
			}
			if want == events.CheckOK {
				// A pass is its name, and what it states of this machine.
				line := p.Secondary(sym.OK) + "  " + p.Text(clean(r.ID))
				if r.Stated {
					line += "  " + p.Secondary(clean(oneLine(r.Message)))
				}
				lines = append(lines, line)
				continue
			}
			mark, tone := p.Fail(sym.Fail), p.Fail
			if want == events.CheckWarn {
				mark, tone = p.Warn(sym.Warn), p.Warn
			}
			lines = append(lines, mark+"  "+p.Bold(clean(r.ID)))
			for _, l := range ui.Wrap(clean(oneLine(r.Message)), max(20, width-3)) {
				lines = append(lines, "   "+tone(l))
			}
			if r.Remedy != "" {
				for _, l := range ui.Wrap(clean(oneLine(r.Remedy)), max(20, width-3)) {
					lines = append(lines, "   "+p.Secondary(l))
				}
			}
			lines = append(lines, "")
		}
	}
	return lines
}

func (m *consoleModel) syncLines(s ops.SyncStatusReport) []string {
	p := m.palette
	says := p.Secondary("off: this machine follows no authority")
	switch {
	case !s.Enabled:
	case s.LastFetch != nil && !fetched(s.LastFetch.Result):
		says = p.Warn("the last fetch ended " + clean(string(s.LastFetch.Result)))
	default:
		says = p.Secondary("this machine follows what its authority signs")
	}
	target, authority := m.syncMissing()
	// A narrow terminal has this line alone, so it says what is missing.
	switch {
	case target && authority:
		says = p.Secondary("It needs a target and an authority before it can be on.")
	case target:
		says = p.Secondary("It needs a target before it can be on.")
	case authority:
		says = p.Secondary("It needs an authority before it can be on.")
	}
	lines := []string{says, ""}
	add := func(name, v string) {
		if v != "" {
			lines = append(lines, m.fact(name, p.Text(clean(oneLine(v)))))
		}
	}
	missing := func(name, what string) {
		lines = append(lines, m.fact(name, p.Fail(p.Symbols.Fail)+" "+p.Secondary(what)))
	}
	add("Target", s.Target)
	if target {
		missing("Target", "where the documents are")
	}
	add("Key", s.AuthorityKeyID)
	if authority {
		missing("Authority", "whose keys may change this machine")
		lines = append(lines, "", p.Text("You type the authority's keys in a shell, never here: they decide who controls this machine."))
		if v, ok := m.valueNamed("sync.authority"); ok {
			lines = append(lines, "", p.Secondary("$ "+clean(m.trustLine(v))))
		}
	}
	// Shown with sync off too: one installation without it holds every
	// document's update of morzer back.
	add("Morzer", s.AllowManager)
	if target || authority {
		return lines
	}
	add("Every", s.Interval)
	if !s.Enabled {
		return lines
	}
	if f := s.LastFetch; f != nil {
		add("Fetched", fmt.Sprintf("%s, %s", m.when(f.At.Time), f.Result))
	}
	if a := s.Applied; a != nil {
		add("Applied", fmt.Sprintf("serial %d, %s", a.Serial, m.when(a.At.Time)))
	}
	if r := s.Refused; r != nil {
		add("Refused", fmt.Sprintf("serial %d: %s", r.Serial, r.Message))
	}
	add("Releases", s.AllowRelease)
	add("Intervals", s.AllowIntervals)
	if u := s.Manager; u != nil {
		value := u.Describe()
		if u.Message != "" {
			value += ": " + u.Message
		}
		add("Update", value)
	}
	if s.UnitsPending {
		add("Units", "a change waits to be written to the timers")
	}
	return lines
}
