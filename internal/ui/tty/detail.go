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

// configLines are the drift first, because it is the finding, then the
// parameters and the settings, as their reports carry them: redacted.
func (m *consoleModel) configLines(c ConsoleConfig) []string {
	p, sym := m.palette, m.palette.Symbols
	d := c.Drift
	lines := []string{p.Bold("Drift")}
	switch {
	case len(d.Drift) > 0 || len(d.Unreadable) > 0 || len(d.Services) > 0:
	case d.ServicesCompared:
		lines = append(lines, p.Secondary(sym.OK)+" "+p.Text("no drift"))
	default:
		// The files only: the summary below says why the services were not.
		lines = append(lines, p.Warn(sym.Warn)+" "+p.Text("no drift in the files; the services were not compared"))
	}
	for _, t := range d.Drift {
		lines = append(lines, p.Fail(sym.Fail)+" "+p.Text(clean(t.Target))+p.Secondary("  drifted"))
		for _, l := range strings.Split(strings.TrimRight(clean(t.Diff), "\n"), "\n") {
			if l != "" {
				lines = append(lines, "    "+p.Secondary(l))
			}
		}
	}
	for _, u := range d.Unreadable {
		lines = append(lines, p.Warn(sym.Warn)+" "+p.Text(clean(u.Target))+p.Secondary("  "+clean(oneLine(u.Error))))
	}
	for _, s := range d.Services {
		lines = append(lines, p.Fail(sym.Fail)+" "+p.Text(clean(s.Service))+p.Secondary("  declared "+clean(s.Declared)+", running "+clean(strings.Join(s.Running, ", "))))
	}
	if sum := strings.TrimSpace(d.Summary()); sum != "" {
		for _, l := range strings.Split(clean(sum), "\n") {
			lines = append(lines, p.Secondary(l))
		}
	}
	lines = append(lines, "", p.Bold("Parameters"))
	if len(c.Parameters.Parameters) == 0 {
		lines = append(lines, p.Secondary("none"))
	}
	for _, e := range c.Parameters.Parameters {
		lines = append(lines, p.Text(clean(e.Name))+" = "+p.Text(clean(oneLine(e.Value)))+p.Secondary("  "+clean(e.Source)))
	}
	if len(c.Settings.Settings) > 0 {
		lines = append(lines, "", p.Bold("Settings"))
		for _, s := range c.Settings.Settings {
			lines = append(lines, p.Text(clean(s.Name))+" = "+p.Text(clean(oneLine(s.Value))))
		}
	}
	return lines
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
	if !s.Enabled {
		return []string{p.Secondary("sync is off for this installation")}
	}
	var lines []string
	add := func(name, v string) {
		if v != "" {
			lines = append(lines, m.fact(name, p.Text(clean(oneLine(v)))))
		}
	}
	add("Target", s.Target)
	add("Every", s.Interval)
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
	if s.UnitsPending {
		add("Units", "a change waits to be written to the timers")
	}
	return lines
}
