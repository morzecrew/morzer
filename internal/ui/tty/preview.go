package tty

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
)

// previewPane is the preview: what the row under the cursor is, in full, led
// by what needs attention (§5.3). It scrolls on its own, with J and K while the
// list keeps focus (decision 6).
func (m *consoleModel) previewPane(r rect) []string {
	w := max(1, r.w-2)
	head := m.previewHead(w)
	lines := m.previewLines(w)
	rows := max(1, r.h-2-len(head))
	from := max(0, min(m.nav.preview, len(lines)-rows))
	body := append(append([]string{}, head...), lines[min(from, len(lines)):]...)
	title, o := m.previewTitle()
	keys := m.keyHint("J/K", "scroll")
	if m.focused() == panePreview {
		keys = m.keyHint("j/k", "scroll")
	}
	return m.box(r, title, m.focused() == panePreview, body, m.freshness(o, keys))
}

// previewTitle is the pane's title, and the read its footer speaks for.
func (m *consoleModel) previewTitle() (string, *observation) {
	g := m.g()
	switch m.nav.view {
	case viewServices:
		if m.nav.logs {
			return "Logs", m.peek(panelKey{m.selected, panelLogs})
		}
		return "Service", m.peek(panelKey{m.selected, panelStatus})
	case viewReleases:
		return "Release", m.peek(panelKey{"", panelAllReleases})
	case viewBackups:
		return "Backup", m.peek(panelKey{m.selected, panelBackups})
	case viewOperations:
		return "Operation", m.peek(panelKey{"", panelAllHistory})
	case viewFleet:
		return "Fleet row", m.peek(panelKey{m.selected, panelFleet})
	}
	if m.selected == "" {
		return "Installation", &m.inventory
	}
	title := clean(m.selected)
	var facts []string
	if sums := m.summaries(); sums.values != nil {
		if s, ok := sums.values[m.selected]; ok && s.Profile != "" {
			facts = append(facts, clean(s.Profile))
		}
	}
	for _, e := range m.entries {
		if e.Product == m.selected {
			if e.Path != "" {
				facts = append(facts, clean(e.Path))
			}
			if e.Layout != "" {
				facts = append(facts, clean(e.Layout))
			}
		}
	}
	if len(facts) > 0 {
		title += "  " + strings.Join(facts, " "+g.dot+" ")
	}
	return title, m.peek(panelKey{m.selected, tabRead[m.nav.tab]})
}

// previewHead is the part of the preview that does not scroll: the
// installation's tabs, each with a badge for what needs a look in it.
func (m *consoleModel) previewHead(w int) []string {
	if m.nav.view != viewInstallations || m.selected == "" {
		return nil
	}
	labels := m.previewTabLabels()
	from, to := m.tabWindow(labels, w)
	line := strings.Join(labels[from:to], " ")
	if from > 0 {
		line = m.palette.Faint(m.g().more) + " " + line
	}
	if to < len(labels) {
		line += " " + m.palette.Faint(m.g().more)
	}
	return []string{line, ""}
}

// tabWindow is the run of tabs that fits in w columns around the one shown,
// leaving room for the mark that says more are cut off.
func (m *consoleModel) tabWindow(labels []string, w int) (int, int) {
	cur := int(m.nav.tab)
	from, to := cur, cur+1
	used := ui.Width(labels[cur])
	room := w - 2*(ui.Width(m.g().more)+1)
	if total := ui.Width(strings.Join(labels, " ")); total <= w {
		return 0, len(labels)
	}
	for grew := true; grew; {
		grew = false
		if to < len(labels) && used+1+ui.Width(labels[to]) <= room {
			used += 1 + ui.Width(labels[to])
			to, grew = to+1, true
		}
		if from > 0 && used+1+ui.Width(labels[from-1]) <= room {
			from--
			used += 1 + ui.Width(labels[from])
			grew = true
		}
	}
	return from, to
}

func (m *consoleModel) previewTabLabels() []string {
	p, sym := m.palette, m.palette.Symbols
	s, haveStatus := m.status()
	out := make([]string, tabCount)
	for t := range tabCount {
		label := tabNames[t]
		switch {
		case t == tabServices && haveStatus:
			for _, svc := range s.Services {
				if ui.ServiceCondition(svc, s.Stopped != nil) == ui.ConditionFailed {
					label += " " + p.Fail(sym.Fail)
					break
				}
			}
		case t == tabReleases:
			if sum, ok := m.summaries().values[m.selected]; ok && sum.Staged != nil {
				label += " " + p.Accent(sym.Update)
			}
		case t == tabDoctor:
			if d, ok := m.peek(panelKey{m.selected, panelDoctor}).value.(ops.DoctorReport); ok && d.Summary.Fail > 0 {
				label += " " + p.Fail(sym.Fail)
			}
		}
		if t == m.nav.tab {
			if !p.Colour {
				label = "[" + label + "]"
			} else {
				label = " " + p.Accent(p.Bold(label)) + " "
			}
		} else {
			label = " " + p.Secondary(label) + " "
		}
		out[t] = label
	}
	return out
}

// previewTabSpans are the columns each tab takes, for a click.
func (m *consoleModel) previewTabSpans(r rect) [tabCount][2]int {
	var out [tabCount][2]int
	labels := m.previewTabLabels()
	from, to := m.tabWindow(labels, r.w-2)
	x := r.x + 1
	if from > 0 {
		x += ui.Width(m.g().more) + 1
	}
	for t := from; t < to; t++ {
		w := ui.Width(labels[t])
		out[t] = [2]int{x, x + w}
		x += w + 1
	}
	return out
}

// previewLines are the preview's scrolled lines, each wrapped to its width:
// a line cut off at the border would hide the end of an error or a hint.
func (m *consoleModel) previewLines(width int) []string {
	var out []string
	for _, line := range m.previewContent(width) {
		if ui.Width(line) <= width {
			out = append(out, line)
			continue
		}
		out = append(out, strings.Split(lipgloss.Wrap(line, width, ""), "\n")...)
	}
	return out
}

// previewContent is what the preview shows, a line each.
func (m *consoleModel) previewContent(width int) []string {
	p := m.palette
	var lines []string
	if m.outcome != "" {
		if m.outcomeOK {
			lines = append(lines, p.OK(clean(m.outcome)), "")
		} else {
			lines = append(lines, p.Fail(clean(m.outcome)), "")
		}
	}
	if m.selected == "" && m.nav.view != viewReleases && m.nav.view != viewOperations {
		if m.inventory.value == nil && m.inventory.err != nil {
			return append(lines, p.Fail(p.Symbols.Fail+" cannot list the installations: "+clean(oneLine(m.inventory.err.Error()))))
		}
		return append(lines, p.Secondary("select an installation"))
	}
	switch m.nav.view {
	case viewServices:
		return append(lines, m.serviceLines(width)...)
	case viewReleases:
		return append(lines, m.releaseLines()...)
	case viewBackups:
		if row, ok := m.currentRow(int(viewBackups)); ok {
			return append(lines, m.backupLines(m.backups(), row.key)...)
		}
		return lines
	case viewOperations:
		if row, ok := m.currentRow(int(viewOperations)); ok {
			for _, e := range m.journal() {
				if e.product+"/"+e.rec.ID == row.key {
					return append(lines, m.operationLines(e)...)
				}
			}
		}
		return lines
	case viewFleet:
		return append(lines, m.fleetLines()...)
	}
	return append(lines, m.tabLines()...)
}

// tabLines are the installation preview's tab, under what its read is doing.
func (m *consoleModel) tabLines() []string {
	tab := m.nav.tab
	o := m.peek(panelKey{m.selected, tabRead[tab]})
	never := "not read"
	if tab == tabDoctor {
		never = "not run: d or r runs doctor here"
	}
	lines := m.state(o, never)
	if o.value == nil {
		return lines
	}
	switch v := o.value.(type) {
	case ops.Status:
		if tab == tabServices {
			return append(lines, m.servicesTabLines(v)...)
		}
		return append(lines, m.overviewLines(v)...)
	case []ops.ReleaseEntry:
		return append(lines, m.releasesTabLines(v)...)
	case []ports.BackupRef:
		return append(lines, m.backupsTabLines(v)...)
	case ops.History:
		return append(lines, m.historyLines(v)...)
	case ConsoleConfig:
		return append(lines, m.configLines(v)...)
	case ops.DoctorReport:
		return append(lines, m.doctorLines(v)...)
	case ops.SyncStatusReport:
		return append(lines, m.syncLines(v)...)
	}
	return lines
}

// overviewLines lead with what needs attention and the keys that act on it,
// then the release, the services, the backup and the rest (§5.3).
func (m *consoleModel) overviewLines(s ops.Status) []string {
	p, sym, g := m.palette, m.palette.Symbols, m.g()
	now := m.now()
	var lines []string
	failed := false
	for _, svc := range s.Services {
		if ui.ServiceCondition(svc, s.Stopped != nil) == ui.ConditionFailed {
			failed = true
			lines = append(lines, p.Fail(sym.Fail+" "+clean(svc.Name)+" "+serviceVerb(svc.State))+p.Secondary("  "+clean(ui.ServiceStateText(svc))))
		}
	}
	for _, rec := range s.NeedsAttention {
		line := sym.Fail + " " + string(rec.Type) + " needs you"
		if rec.Error != nil {
			line += ": " + rec.Error.Message
		}
		lines = append(lines, p.Fail(clean(oneLine(line))))
	}
	for _, problem := range s.Problems {
		lines = append(lines, p.Warn(sym.Warn+" "+clean(oneLine(problem))))
	}
	read := m.peek(panelKey{m.selected, panelUnset})
	if unset, _ := read.value.([]string); len(unset) > 0 {
		// What init could not generate: apply refuses until each is set.
		names := make([]string, len(unset))
		for i, n := range unset {
			names[i] = clean(n)
		}
		stale := ""
		if read.err != nil {
			// Kept from the read before, which the last could not repeat.
			stale = "not current " + g.dot + " "
		}
		lines = append(lines, p.Warn(sym.Warn+" "+stale+"not set yet: "+strings.Join(names, ", ")),
			p.Accent("ctrl+p")+p.Secondary(" copies `secret set` for each"))
	} else if read.err != nil {
		lines = append(lines, p.Warn(sym.Warn+" cannot read which secrets are set: "+clean(oneLine(read.err.Error()))))
	}
	if s.Stopped != nil {
		line := sym.Pending + " stopped " + ago(now.Sub(s.Stopped.At.Time))
		if s.Stopped.Reason != "" {
			line += ": " + s.Stopped.Reason
		}
		lines = append(lines, p.Secondary(clean(line)))
	}
	if failed {
		lines = append(lines, p.Accent("l")+p.Secondary(" logs   ")+p.Accent("d")+p.Secondary(" doctor"))
	}
	if len(lines) > 0 {
		lines = append(lines, "")
	}

	switch {
	case s.CurrentRelease == nil && s.StagedRelease == nil:
		lines = append(lines, p.Bold("Release")+"  "+p.Secondary("none installed"))
	default:
		head := p.Bold("Release")
		if s.StagedRelease != nil {
			head += "  " + p.Accent(sym.Update+" "+clean(s.StagedRelease.Version.String())+" ready")
		}
		lines = append(lines, head)
		if c := s.CurrentRelease; c != nil {
			line := "installed  " + clean(c.Version.String())
			if !c.InstalledAt.IsZero() {
				line += " " + g.dot + " " + ui.Age(now.Sub(c.InstalledAt.Time))
			}
			if s.PreviousRelease != nil {
				line += " " + g.dot + " can roll back to " + clean(s.PreviousRelease.Version.String())
			}
			lines = append(lines, p.Text(line))
		}
		if s.StagedRelease != nil {
			lines = append(lines, p.Text("available  "+clean(s.StagedRelease.Version.String())))
		}
	}

	lines = append(lines, "")
	if len(s.Services) == 0 {
		lines = append(lines, p.Bold("Services")+"  "+p.Secondary("none running"))
	} else {
		up := 0
		for _, svc := range s.Services {
			if ui.ServiceCondition(svc, s.Stopped != nil) == ui.ConditionUp {
				up++
			}
		}
		lines = append(lines, p.Bold("Services")+"  "+m.pips(&s)+" "+p.Text(fmt.Sprintf("%d of %d up", up, len(s.Services))))
		var names []string
		for _, svc := range s.Services {
			names = append(names, m.pip(ui.ServiceCondition(svc, s.Stopped != nil))+" "+p.Text(clean(svc.Name)))
		}
		lines = append(lines, strings.Join(names, "  "))
	}

	lines = append(lines, "")
	if b := s.LastBackup; b != nil {
		line := p.Bold("Backup") + "  " + p.Text(clean(b.ID)+" "+m.g().dot+" "+ago(now.Sub(b.At.Time)))
		if b.Size > 0 {
			line += p.Text(" " + g.dot + " " + domain.ByteSize(b.Size).String())
		}
		lines = append(lines, line)
	} else {
		lines = append(lines, p.Bold("Backup")+"  "+p.Secondary("none taken"))
	}
	if len(s.Health) > 0 {
		lines = append(lines, "", p.Bold("Health checks"))
		for _, h := range s.Health {
			mark := p.OK(sym.OK)
			if !h.OK {
				mark = p.Fail(sym.Fail)
			}
			lines = append(lines, mark+" "+p.Text(clean(h.Name))+p.Secondary("  "+clean(oneLine(h.Message))))
		}
	}

	var facts []string
	add := func(name, v string) {
		if v != "" {
			facts = append(facts, p.Secondary(fmt.Sprintf("%-9s", name))+p.Text(clean(oneLine(v))))
		}
	}
	add("id", s.InstallationID)
	if s.LockHeldBy != nil {
		add("lock", fmt.Sprintf("held by %s %s, pid %d", s.LockHeldBy.Type, s.LockHeldBy.OperationID, s.LockHeldBy.PID))
	}
	if s.Following != nil {
		add("channel", s.Following.Channel)
	}
	add("url", s.PublicURL)
	add("mode", s.Mode)
	if len(s.Pending) > 0 {
		add("pending", strings.Join(s.Pending, ", "))
	}
	if s.LastOperation != nil {
		add("last", string(s.LastOperation.Type)+" "+string(s.LastOperation.Status)+", "+m.when(s.LastOperation.StartedAt.Time))
	}
	if len(facts) > 0 {
		lines = append(append(lines, ""), facts...)
	}
	return lines
}

func (m *consoleModel) servicesTabLines(s ops.Status) []string {
	p := m.palette
	if len(s.Services) == 0 {
		return []string{p.Secondary("no services: nothing installed, or nothing running")}
	}
	var lines []string
	for _, svc := range s.Services {
		c := ui.ServiceCondition(svc, s.Stopped != nil)
		lines = append(lines, m.pip(c)+" "+p.Text(clean(svc.Name))+"  "+m.tone(conditionLevel(c))(clean(ui.ServiceStateText(svc))))
	}
	return append(lines, "", p.Secondary("2 opens them, enter a service's log"))
}

func (m *consoleModel) releasesTabLines(entries []ops.ReleaseEntry) []string {
	p := m.palette
	if len(entries) == 0 {
		return []string{p.Secondary("no release installed")}
	}
	var lines []string
	for _, e := range entries {
		lvl, state := releaseState(e)
		lines = append(lines, m.symbol(lvl)+" "+p.Text(clean(e.Version.String()))+"  "+m.tone(lvl)(state)+p.Secondary("  "+clean(e.Root)))
	}
	return lines
}

func (m *consoleModel) backupsTabLines(refs []ports.BackupRef) []string {
	p, g := m.palette, m.g()
	if len(refs) == 0 {
		return []string{p.Secondary("no backup taken yet")}
	}
	var lines []string
	for _, b := range refs {
		line := m.symbol(levelOK) + " " + p.Text(clean(b.ID)) + p.Secondary("  "+ago(m.now().Sub(b.At.Time)))
		if b.Size > 0 {
			line += p.Secondary(" " + g.dot + " " + domain.ByteSize(b.Size).String())
		}
		lines = append(lines, line)
	}
	return lines
}

func (m *consoleModel) historyLines(h ops.History) []string {
	p := m.palette
	if len(h.Operations) == 0 {
		return []string{p.Secondary("nothing in the journal")}
	}
	var lines []string
	for _, rec := range h.Operations {
		lvl := opLevel(rec)
		lines = append(lines, m.symbol(lvl)+" "+p.Text(string(rec.Type))+"  "+m.tone(lvl)(clean(oneLine(m.opResult(rec))))+p.Secondary("  "+m.when(rec.StartedAt.Time)))
	}
	if h.Total > len(h.Operations) {
		lines = append(lines, "", p.Secondary(fmt.Sprintf("the last %d of %d; `morzer history` lists them all", len(h.Operations), h.Total)))
	}
	return lines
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
		lines = append(lines, p.OK(sym.OK)+" "+p.Text("no drift"))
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

func (m *consoleModel) doctorLines(d ops.DoctorReport) []string {
	p, sym, g := m.palette, m.palette.Symbols, m.g()
	lines := []string{p.OK(fmt.Sprintf("%s %d pass", sym.OK, d.Summary.OK)) + p.Secondary(" "+g.dot+" ") +
		p.Warn(fmt.Sprintf("%s %d warn", sym.Warn, d.Summary.Warn)) + p.Secondary(" "+g.dot+" ") +
		p.Fail(fmt.Sprintf("%s %d fail", sym.Fail, d.Summary.Fail))}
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
			mark, tone := p.OK(sym.OK), p.Secondary
			switch r.Status {
			case events.CheckFail:
				mark, tone = p.Fail(sym.Fail), p.Fail
			case events.CheckWarn:
				mark, tone = p.Warn(sym.Warn), p.Warn
			}
			lines = append(lines, mark+" "+p.Text(clean(r.ID))+"  "+tone(clean(oneLine(r.Message))))
			if r.Remedy != "" && r.Status != events.CheckOK {
				lines = append(lines, "    "+p.Secondary(clean(oneLine(r.Remedy))))
			}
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
			lines = append(lines, p.Secondary(fmt.Sprintf("%-10s", name))+p.Text(clean(oneLine(v))))
		}
	}
	add("target", s.Target)
	add("every", s.Interval)
	if f := s.LastFetch; f != nil {
		add("fetched", fmt.Sprintf("%s, %s", m.when(f.At.Time), f.Result))
	}
	if a := s.Applied; a != nil {
		add("applied", fmt.Sprintf("serial %d, %s", a.Serial, m.when(a.At.Time)))
	}
	if r := s.Refused; r != nil {
		add("refused", fmt.Sprintf("serial %d: %s", r.Serial, r.Message))
	}
	add("releases", s.AllowRelease)
	add("intervals", s.AllowIntervals)
	if s.UnitsPending {
		add("units", "a change waits to be written to the timers")
	}
	return lines
}
