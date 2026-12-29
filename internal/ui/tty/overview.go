package tty

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
)

// One installation's Overview is a list (spec 0086 row 8): what needs a look,
// its release, its services, its health checks, then the rest. The row's detail
// is what the Overview's sub-tabs showed.

// overviewList is that list, beside each view's own.
const overviewList = int(viewCount)

// The rows that are always there. A service's, a check's, a held operation's
// and a problem's keys carry what they are of after a prefix.
const (
	rowRelease = "release"
	rowBackup  = "backup"
	rowConfig  = "config"
	rowDoctor  = "doctor"
	rowChannel = "channel"
	rowSync    = "sync"
	rowAbout   = "installation"
	rowStopped = "stopped"
	rowUnset   = "unset"
	// rowStatus stands for the rows its status gives, while it is not read.
	rowStatus = "status"

	prefixService = "service/"
	prefixCheck   = "check/"
	prefixHeld    = "held/"
	prefixProblem = "problem/"
)

// overviewKind is what a row is of: its key, or its key's prefix.
func overviewKind(key string) string {
	if i := strings.IndexByte(key, '/'); i >= 0 {
		return key[:i+1]
	}
	return key
}

// overviewRow is the row the Overview's cursor is on, "" while none is read.
func (m *consoleModel) overviewRow() string {
	if m.selected == "" || m.nav.view != viewOverview {
		return ""
	}
	r, _ := m.currentRow(overviewList)
	return r.key
}

// The settings the Channel row changes.
const (
	updateChannel = "update.channel"
	updateCheck   = "update.check"
)

// overviewRows are the rows, in groups with their names.
func (m *consoleModel) overviewRows() []row {
	s, ok := m.status()
	p, now := m.palette, m.now()
	var rows []row
	add := func(key string, lvl level, label, value, note string) {
		rows = append(rows, row{key: key, product: m.selected, label: label, level: lvl,
			cells: []string{p.Text(clean(label)), value, note}})
	}
	gap := func(name string) { rows = append(rows, m.gap(name)...) }

	if !ok {
		m.unreadRows(add)
		gap("Upkeep")
		m.driftRow(add, rowConfig, "Config")
		m.doctorRow(add)
		add(rowChannel, levelUnknown, "Channel", p.Secondary("not read"), m.checkedNote())
		// Its report has a read of its own, which needs no service.
		m.syncRow(add)
		m.aboutRow(add)
		return rows
	}

	for _, rec := range s.NeedsAttention {
		why := ""
		if rec.Error != nil {
			why = rec.Error.Message
		}
		add(prefixHeld+rec.ID, levelFail, capital(string(rec.Type)), p.Fail("needs you"), p.Secondary(clean(oneLine(why))))
	}
	if s.Stopped != nil {
		add(rowStopped, levelIdle, "Stopped", p.Text(ago(now.Sub(s.Stopped.At.Time))), p.Secondary(clean(s.Stopped.Reason)))
	}
	for i, problem := range s.Problems {
		add(fmt.Sprintf("%s%d", prefixProblem, i), levelWarn, "To look at", "", p.Warn(clean(oneLine(problem))))
	}
	read := m.peek(panelKey{m.selected, panelUnset})
	if unset, _ := read.value.([]string); len(unset) > 0 {
		stale := ""
		if read.err != nil {
			// Kept from the read before, which the last could not repeat.
			stale = "not current: "
		}
		add(rowUnset, levelWarn, "Secrets", p.Warn(fmt.Sprintf("%d not set", len(unset))), p.Secondary(stale+clean(strings.Join(unset, ", "))))
	} else if read.err != nil {
		add(rowUnset, levelWarn, "Secrets", p.Warn("not read"), p.Secondary(clean(oneLine(read.err.Error()))))
	}

	if len(rows) > 0 {
		rows = append([]row{{blank: true, head: "Needs you"}}, rows...)
		gap("")
	}
	switch c := s.CurrentRelease; {
	case c == nil && s.StagedRelease == nil:
		add(rowRelease, levelIdle, "Release", p.Secondary("none"), p.Secondary("nothing is installed"))
	default:
		runs, note, lvl := p.Secondary("none"), "", levelOK
		if c != nil {
			runs = p.Text(clean(c.Version.String()))
		}
		if v, ok := m.newerFound(m.selected, s.StagedRelease); ok {
			lvl, note = levelUpdate, p.Accent(clean(v)+" is out")
		} else if st := s.StagedRelease; st != nil {
			lvl, note = levelUpdate, p.Accent(clean(st.Version.String())+" is ready")
		}
		add(rowRelease, lvl, "Release", runs, note)
	}

	if len(s.Services) > 0 {
		gap("Services")
	} else {
		gap("")
	}
	for _, svc := range s.Services {
		c := ui.ServiceCondition(svc, s.Stopped != nil)
		add(prefixService+serviceKey(svc), conditionLevel(c), svc.Name, m.tone(conditionLevel(c))(clean(ui.ServiceStateText(svc))),
			p.Secondary(clean(svc.Status)))
		rows[len(rows)-1].mark = m.pip(c)
	}
	if len(s.Services) == 0 {
		add(prefixService, levelIdle, "Services", p.Secondary("none running"), "")
	}

	if len(s.Health) > 0 {
		gap("Checks")
	}
	for i, h := range s.Health {
		lvl, says := levelOK, p.Text("passes")
		if !h.OK {
			lvl, says = levelFail, p.Fail("fails")
		}
		add(fmt.Sprintf("%s%d/%s", prefixCheck, i, h.Name), lvl, h.Name, says, p.Secondary(clean(oneLine(h.Message))))
	}

	gap("Upkeep")
	switch b := s.LastBackup; {
	case b == nil:
		add(rowBackup, levelIdle, "Backup", p.Secondary("none taken"), "")
	case s.BackupOverdue:
		add(rowBackup, levelWarn, "Backup", p.Text(m.when(b.At.Time)), p.Warn("older than its policy allows"))
	default:
		note := ""
		if b.Size > 0 {
			note = p.Secondary(stripped(m.size(b.Size)))
		}
		add(rowBackup, levelOK, "Backup", p.Text(m.when(b.At.Time)), note)
	}
	m.driftRow(add, rowConfig, "Config")
	m.doctorRow(add)
	switch f := s.Following; {
	case f != nil && f.Channel != "":
		lvl, note := levelOK, m.checkedNote()
		if !f.Polled {
			// A channel set alone is followed by nothing.
			lvl, note = levelIdle, join(p.Secondary("checks are off"), note, p.Faint(m.g().dot))
		}
		add(rowChannel, lvl, "Channel", p.Text(clean(domain.ChannelName(f.Channel))), note)
	default:
		add(rowChannel, levelIdle, "Channel", p.Secondary("none"), m.checkedNote())
	}
	m.syncRow(add)
	m.aboutRow(add)
	return rows
}

// unreadRows are the Overview's while its status is not read, or cannot be: what
// its state files say, so that doctor, which may say why, is still a row away.
func (m *consoleModel) unreadRows(add func(key string, lvl level, label, value, note string)) {
	p := m.palette
	if s, ok := m.summaries().values[m.selected]; ok && m.summaries().errs[m.selected] == nil && s.Current != nil {
		lvl, note := levelOK, ""
		if s.Staged != nil {
			lvl, note = levelUpdate, p.Accent(clean(s.Staged.Version.String())+" is ready")
		}
		add(rowRelease, lvl, "Release", p.Text(clean(s.Current.Version.String())), note)
	}
	if o := m.peek(panelKey{m.selected, panelStatus}); o.err != nil {
		add(rowStatus, levelFail, "Status", p.Fail("not read"), p.Secondary(clean(oneLine(o.err.Error()))))
		return
	}
	add(rowStatus, levelUnknown, "Status", p.Secondary("reading"+m.g().more), "")
}

func (m *consoleModel) aboutRow(add func(key string, lvl level, label, value, note string)) {
	profile, path := m.installationFacts(m.selected)
	add(rowAbout, levelIdle, "Installation", m.palette.Text(profile), m.palette.Secondary(path))
}

// orNotCurrent is add for the row of a report whose last read failed: why, or
// that what it found before is not current, which is never drawn as passing.
func (m *consoleModel) orNotCurrent(o *observation, add func(key string, lvl level, label, value, note string)) func(key string, lvl level, label, value, note string) {
	if o.err == nil {
		return add
	}
	p := m.palette
	return func(key string, lvl level, label, value, _ string) {
		if o.value == nil {
			add(key, levelWarn, label, p.Warn("not read"), p.Secondary(clean(oneLine(o.err.Error()))))
			return
		}
		add(key, min(lvl, levelWarn), label, value, p.Warn("not current"))
	}
}

// syncRow is whether this machine follows its authority, and what the last fetch
// found where that needs a look (spec 0087 row 19).
func (m *consoleModel) syncRow(add func(key string, lvl level, label, value, note string)) {
	p := m.palette
	o := m.peek(panelKey{m.selected, panelSync})
	s, ok := o.value.(ops.SyncStatusReport)
	add = m.orNotCurrent(o, add)
	f := s.LastFetch
	switch {
	case !ok:
		add(rowSync, levelUnknown, "Sync", p.Secondary("not read"), "")
	case !s.Enabled:
		add(rowSync, levelIdle, "Sync", p.Secondary("off"), "")
	case f == nil:
		add(rowSync, levelIdle, "Sync", p.Text("on"), p.Secondary("not fetched yet"))
	case !fetched(f.Result):
		add(rowSync, levelWarn, "Sync", p.Text("on"), p.Warn(clean(string(f.Result))+", "+m.when(f.At.Time)))
	default:
		add(rowSync, levelOK, "Sync", p.Text("on"), p.Secondary("fetched "+m.when(f.At.Time)))
	}
}

// syncMissing says what sync lacks before it can be on (spec 0087 row 30).
func (m *consoleModel) syncMissing() (target, authority bool) {
	s, ok := m.peek(panelKey{m.selected, panelSync}).value.(ops.SyncStatusReport)
	if !ok || s.Enabled {
		return false, false
	}
	return s.Target == "", s.AuthorityKeyID == ""
}

// syncButtons turn sync on or off, or get what it lacks: the target typed in its row,
// the authority's command to copy, since whom to trust is not typed here.
func (m *consoleModel) syncButtons() []button {
	open := button{label: "Open config", press: func() tea.Cmd { return m.openConfig("sync.enabled") }}
	s, ok := m.peek(panelKey{m.selected, panelSync}).value.(ops.SyncStatusReport)
	if !ok || m.act.Review == nil || m.act.Run == nil {
		return []button{open}
	}
	target, authority := m.syncMissing()
	if !target && !authority {
		return []button{m.switchButton("", m.selected, "sync.enabled", !s.Enabled), open}
	}
	var out []button
	if target {
		out = append(out, m.typeButton("Set target", "sync.target"))
	}
	if v, ok := m.valueNamed("sync.authority"); ok && authority {
		out = append(out, m.copyButton("Copy command", m.trustLine(v))...)
	}
	return out
}

// typeButton opens the setting called name in Config, to be typed there.
func (m *consoleModel) typeButton(label, name string) button {
	return button{label: label, key: "e", press: func() tea.Cmd {
		cmd := m.openConfig(name)
		if v, ok := m.valueNamed(name); ok {
			m.openValue(v)
		}
		return cmd
	}}
}

// checksOn says whether the installation chosen looks for a newer release by itself.
func (m *consoleModel) checksOn() (on, known bool) {
	if s, ok := m.status(); ok && s.Following != nil {
		return s.Following.Polled, true
	}
	v, ok := m.valueNamed(updateCheck)
	return v.value == "true", ok
}

// checksFact is whether it does, and when.
func (m *consoleModel) checksFact() string {
	p := m.palette
	on, known := m.checksOn()
	switch s, _ := m.status(); {
	case !known:
		return m.fact("Checks", p.Secondary("not read"))
	case !on:
		return m.fact("Checks", p.Text("off"))
	case s.Following != nil && s.Following.Schedule != "":
		return m.fact("Checks", p.Text("on, "+clean(s.Following.Schedule)))
	case s.Following != nil:
		return m.fact("Checks", p.Text("on, daily"))
	}
	return m.fact("Checks", p.Text("on"))
}

// channelButtons set what the installation follows and turn its checks on or off, first
// what it lacks, and check for updates now.
func (m *consoleModel) channelButtons() []button {
	check := m.checkButton()
	if _, ok := m.status(); !ok || m.act.Review == nil || m.act.Run == nil {
		if len(check) == 0 {
			return m.commandsButton()
		}
		return check
	}
	var turn []button
	on, known := m.checksOn()
	if known {
		b := m.switchButton("", m.selected, updateCheck, !on)
		b.label += " checks"
		turn = []button{b}
	}
	switch {
	case m.channelOf(m.selected) == "":
		return slices.Concat([]button{m.typeButton("Set channel", updateChannel)}, turn, check)
	case known && !on:
		return slices.Concat(turn, check, []button{m.typeButton("Change channel", updateChannel)})
	}
	return slices.Concat(check, []button{m.typeButton("Change channel", updateChannel)}, turn)
}

// switchButton reviews `config set` of a setting of product's to on, or to off, and
// names of, where there are several.
func (m *consoleModel) switchButton(of, product, name string, on bool) button {
	label, was, now := "Turn off", "true", "false"
	if on {
		label, was, now = "Turn on", now, was
	}
	if of != "" {
		label += " for " + clean(of)
	}
	_, going := m.going()
	return button{label: label, faint: going, press: func() tea.Cmd {
		return m.reviewChange(product, ConfigChange{Name: name, Value: now, Old: was, Type: domain.ParamBool})
	}}
}

// fetched says a fetch found nothing wrong: a document to apply, the one applied, or
// none published yet.
func fetched(r domain.SyncOutcome) bool {
	return r == domain.SyncOK || r == domain.SyncCurrent || r == domain.SyncAbsent
}

// doctorRow is what doctor last said: it runs only when asked.
func (m *consoleModel) doctorRow(add func(key string, lvl level, label, value, note string)) {
	p := m.palette
	o := m.peek(panelKey{m.selected, panelDoctor})
	d, ok := o.value.(ops.DoctorReport)
	if !o.pending {
		add = m.orNotCurrent(o, add)
	}
	when := ""
	if ok {
		when = p.Secondary("run " + m.when(o.ok))
	}
	switch {
	case o.pending:
		add(rowDoctor, levelRunning, "Doctor", p.Text("running"), when)
	case !ok:
		add(rowDoctor, levelIdle, "Doctor", p.Secondary("not run"), "")
	case d.Summary.Fail > 0:
		add(rowDoctor, levelFail, "Doctor", p.Fail(countOf(d.Summary.Fail, -1)+" failed"), when)
	case d.Summary.Warn > 0:
		add(rowDoctor, levelWarn, "Doctor", p.Warn(pluralise(d.Summary.Warn, "warning", "warnings")), when)
	default:
		add(rowDoctor, levelOK, "Doctor", p.Text("passes"), when)
	}
}

// checkedNote is when this console last checked the installation for updates.
func (m *consoleModel) checkedNote() string {
	c, ok := m.checkOf(m.selected)
	switch {
	case !ok:
		return ""
	case c.err != "":
		return m.palette.Fail("cannot check")
	}
	return m.palette.Secondary("checked " + ago(m.now().Sub(c.at)))
}

// installationFacts are an installation's profile and path.
func (m *consoleModel) installationFacts(product string) (profile, path string) {
	if s, ok := m.summaries().values[product]; ok {
		profile = clean(s.Profile)
	}
	for _, e := range m.entries {
		if e.Product == product {
			path = clean(e.Path)
		}
	}
	return profile, path
}

// overviewDetail is the detail of the row under the cursor.
func (m *consoleModel) overviewDetail(width int) (title, right string, lines []string) {
	p, now := m.palette, m.now()
	s, ok := m.status()
	r, _ := m.currentRow(overviewList)
	if r.key == "" {
		return clean(m.selected), "", nil
	}
	title = clean(r.label)
	line := func(ls ...string) { lines = append(lines, ls...) }
	read := func(kind panelKind, never string, draw func(any) []string) {
		// What it read, under what its read is doing.
		o := m.peek(panelKey{m.selected, kind})
		right = m.freshness(o, "")
		line(m.state(o, never)...)
		if o.value != nil {
			line(append([]string{""}, draw(o.value)...)...)
		}
	}
	_, of, _ := strings.Cut(r.key, "/")
	switch overviewKind(r.key) {
	case rowStatus:
		o := m.peek(panelKey{m.selected, panelStatus})
		line(m.state(o, "not read")...)
	case rowRelease:
		if !ok {
			// Its state files' word, until its status is read.
			if sum := m.summaries().values[m.selected]; sum.Current != nil {
				s.CurrentRelease, s.StagedRelease, s.PreviousRelease = sum.Current, sum.Staged, nil
			}
		}
		line(m.releaseFacts(m.selected, s)...)
	case prefixService:
		for _, svc := range s.Services {
			if serviceKey(svc) == of {
				line(m.serviceFacts(svc, s.Stopped != nil)...)
				line(m.restartFact(m.selected, svc.Name)...)
			}
		}
	case prefixCheck:
		for i, h := range s.Health {
			if fmt.Sprintf("%d/%s", i, h.Name) != of {
				continue
			}
			says := p.Secondary("passes")
			if !h.OK {
				says = p.Fail("fails")
			}
			line(says)
			if h.Message != "" {
				line("", p.Text(clean(h.Message)))
			}
		}
	case prefixHeld:
		for _, rec := range s.NeedsAttention {
			if rec.ID != of {
				continue
			}
			line(p.Fail("needs you, " + m.when(rec.StartedAt.Time)))
			line(append([]string{""}, m.operationError(rec.Error)...)...)
			if rec.Remedy != "" {
				line("", m.fact("Clears it", p.Text(clean(rec.Remedy))))
			}
			line("", p.Secondary(clean(rec.ID)))
		}
	case prefixProblem:
		for i, problem := range s.Problems {
			if fmt.Sprint(i) == of {
				line(p.Warn(clean(oneLine(problem))))
			}
		}
	case rowStopped:
		line(p.Secondary(m.when(s.Stopped.At.Time)+", "+ago(now.Sub(s.Stopped.At.Time))), "")
		if s.Stopped.Reason != "" {
			line(p.Text(clean(s.Stopped.Reason)), "")
		}
		line(p.Secondary("Its services stay down until `morzer start`."))
	case rowUnset:
		o := m.peek(panelKey{m.selected, panelUnset})
		if o.err != nil {
			line(p.Warn(clean(oneLine(o.err.Error()))), "")
		}
		unset, _ := o.value.([]string)
		line("", p.Text("The release needs these and none has a value:"), "")
		for _, n := range unset {
			line(p.Text("  " + clean(n)))
		}
		line("", p.Secondary("Commands copies `secret set` for each."))
	case rowBackup:
		b := s.LastBackup
		if b == nil {
			line("", p.Secondary("No backup has been taken yet."))
			break
		}
		if s.BackupOverdue {
			line(p.Warn("older than its policy allows"))
		}
		line("", m.fact("Taken", p.Text(m.when(b.At.Time)+", "+ago(now.Sub(b.At.Time)))), m.fact("Size", m.size(b.Size)), "", p.Secondary(clean(b.ID)))
	case rowConfig:
		right, lines = m.freshness(m.peek(panelKey{m.selected, panelDrift}), ""), m.driftLines()
	case rowDoctor:
		read(panelDoctor, "not run yet", func(v any) []string { d, _ := v.(ops.DoctorReport); return m.doctorLines(d, width, false) })
	case rowChannel:
		switch f := s.Following; {
		case !ok:
			line(m.state(m.peek(panelKey{m.selected, panelStatus}), "not read")...)
		case f != nil && f.Channel != "":
			line(m.checkedNote(), "", m.fact("Follows", p.Text(clean(f.Channel))), m.checksFact())
			if !f.Polled {
				line("", p.Secondary("With its checks off nothing newer is found by itself."))
			}
		default:
			line(p.Secondary("it follows no channel"), "", m.checksFact())
			if c, ok := m.checkOf(m.selected); ok && c.err == "" {
				line(m.fact("Checked", p.Text(clean(c.ref))), m.fact("Found", m.foundCell(m.selected)))
			}
			line("", p.Secondary("A channel is where newer releases come from: a tag their vendor moves, such as oci://registry.example/demo:stable. "+
				"With one set and its checks on, this machine finds and downloads them by itself."))
		}
	case rowSync:
		o := m.peek(panelKey{m.selected, panelSync})
		right = m.freshness(o, "")
		line(m.state(o, "not read")...)
		if r, ok := o.value.(ops.SyncStatusReport); ok {
			line(m.syncLines(r)...)
		}
	case rowAbout:
		line(append([]string{""}, m.aboutLines(s)...)...)
	}
	return title, right, lines
}

// factW is where every fact's value starts, and factMark what begins a fact, so that
// wrapped has the rest of a long value start there too: a style's reset, which draws
// nothing.
const (
	factW    = 10
	factMark = "\x1b[m"
)

// fact is a label and its value, every value starting at one cell.
func (m *consoleModel) fact(label, value string) string {
	line := m.palette.Secondary(fmt.Sprintf("%-*s ", factW-1, label)) + value
	if ui.Width(label) >= factW {
		return line
	}
	return factMark + line
}

// releaseFacts are what runs, what is ready and what a rollback goes back to,
// then what the last update took.
func (m *consoleModel) releaseFacts(product string, s ops.Status) []string {
	p := m.palette
	lines := []string{""}
	found, newer := m.newerFound(product, s.StagedRelease)
	if newer {
		lines[0] = p.Accent(clean(found) + " is out, not downloaded yet")
	} else if st := s.StagedRelease; st != nil {
		lines[0] = p.Accent(clean(st.Version.String()) + " is ready to install")
	}
	if c := s.CurrentRelease; c != nil {
		runs := p.Text(clean(c.Version.String()))
		if !c.InstalledAt.IsZero() {
			runs += p.Secondary("  since " + m.day(c.InstalledAt.Time))
		}
		lines = append(lines, m.fact("Runs", runs))
	} else {
		lines = append(lines, m.fact("Runs", p.Secondary("none")))
	}
	if st := s.StagedRelease; st != nil {
		lines = append(lines, m.fact("Ready", p.Accent(clean(st.Version.String()))))
	}
	if newer {
		lines = append(lines, m.fact("Newest", p.Accent(clean(found))+p.Secondary("  not downloaded")))
	}
	if r := s.PreviousRelease; r != nil {
		lines = append(lines, m.fact("Before", p.Text(clean(r.Version.String()))))
	}
	if took, down, ok := m.updateCost(product); ok {
		lines = append(lines, "", m.fact("Takes", p.Text("about "+clock(took))))
		if down > 0 {
			lines = append(lines, m.fact("Down", p.Text("about "+clock(down))))
		}
	}
	return lines
}

// updateCost is how long the last update took, and its services were down.
func (m *consoleModel) updateCost(product string) (took, down time.Duration, ok bool) {
	for _, rec := range m.historyOf(product) {
		if rec.Type != domain.OpTypeUpdate || rec.Status != domain.StatusSucceeded || rec.DryRun || rec.FinishedAt.IsZero() {
			continue
		}
		for _, s := range rec.Steps {
			if downSteps[s.ID] {
				down += time.Duration(s.DurationMS) * time.Millisecond
			}
		}
		return rec.FinishedAt.Sub(rec.StartedAt.Time), down, true
	}
	return 0, 0, false
}

// restartFact is how long restarting a service had it down, where the journal
// says.
func (m *consoleModel) restartFact(product, service string) []string {
	if d, ok := m.lastRestart(product, service); ok {
		return []string{m.fact("Restart", m.palette.Text("down for about "+clock(d)))}
	}
	return nil
}

// aboutLines are the installation's own facts.
func (m *consoleModel) aboutLines(s ops.Status) []string {
	p := m.palette
	var lines []string
	add := func(name, v string) {
		if v != "" {
			lines = append(lines, m.fact(name, p.Text(clean(oneLine(v)))))
		}
	}
	profile, path := m.installationFacts(m.selected)
	add("Profile", profile)
	add("Path", path)
	if i := slices.IndexFunc(m.entries, func(e ops.InstallationEntry) bool { return e.Product == m.selected }); i >= 0 {
		add("Layout", m.entries[i].Layout)
	}
	add("Address", s.PublicURL)
	add("Mode", s.Mode)
	if s.LockHeldBy != nil {
		add("Lock", fmt.Sprintf("held by %s %s, pid %d", s.LockHeldBy.Type, s.LockHeldBy.OperationID, s.LockHeldBy.PID))
	}
	if len(s.Pending) > 0 {
		add("Pending", strings.Join(s.Pending, ", "))
	}
	if s.LastOperation != nil {
		add("Last", string(s.LastOperation.Type)+" "+string(s.LastOperation.Status)+", "+m.when(s.LastOperation.StartedAt.Time))
	}
	if s.InstallationID != "" {
		lines = append(lines, "", p.Secondary(clean(s.InstallationID)))
	}
	return lines
}

// countOf is n, or n of total where a total is given.
func countOf(n, total int) string {
	if total < 0 {
		return fmt.Sprint(n)
	}
	return fmt.Sprintf("%d of %d", n, total)
}
