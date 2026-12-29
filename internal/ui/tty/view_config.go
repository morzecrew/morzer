package tty

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
)

// Config is an installation's configuration, a row each (spec 0087 §5.5): what
// is on its disk against what its release renders, then the release's parameters
// and the settings. The values are read from files, every ten seconds; comparing
// asks the runtime, so it is done as the place opens and with r (row 19).

// ConsoleConfig is an installation's values, as `config list` and `config
// settings` have them. Without a release, or with a value it refuses, there are
// the settings alone, and ParametersErr says why.
type ConsoleConfig struct {
	Parameters    ops.ConfigReport
	ParametersErr error
	Settings      ops.SettingsReport
	// Command is `config` as an operator types it here, sudo and the
	// installation in it, for the values the console only copies a command for.
	Command string
}

// The rows that are not a parameter's or a setting's, whose key is its name: a name has
// no slash.
const (
	rowFiles      = "files/"
	rowParameters = "parameters/"
	prefixFile    = "file/"
	prefixDrifted = "service/"
	prefixStale   = "stale/"
	prefixWaits   = "waits/"
)

// groupParameters is the parameters' group.
const groupParameters = "Release parameters"

// configChips are Config's filters (row 17).
var configChips = []string{"all", "set here", "parameters", "settings"}

// configGroups are the settings' groups, each with what the names in it begin
// with: a setting is in the first that has it (row 15).
var configGroups = []struct {
	name string
	of   []string
}{
	{"Installation", []string{"installation.", "secrets."}},
	{"Updates", []string{"update.", "manager.", "release.", "retention.releases"}},
	{"Backups", []string{"backup.", "retention.backups", "retention.pre_update_backups"}},
	{"Sync", []string{"sync."}},
	{"Fleet", []string{"fleet."}},
	{"Checks", []string{"doctor.", "metrics."}},
	{"Records", []string{"retention."}},
	{"Other", []string{""}},
}

// configValue is a parameter of the release's or a setting, as Config draws both.
type configValue struct {
	key, name, value, description string
	// def is what it is where it is not set here, nil where that is not known: a
	// parameter the release gives none, or a setting that follows something else.
	def      *string
	typ      domain.ParameterType
	values   []string
	services []string
	set      bool
	setting  bool
	// trust says it decides whom this machine trusts: it is set in a shell.
	trust bool
	// group is what its row stands under.
	group string
}

// stale says it is recorded and the release no longer declares it, and waits that an
// update to a release that does takes it: `config list` has both.
func (v configValue) stale() bool { return strings.HasPrefix(v.key, prefixStale) }
func (v configValue) waits() bool { return strings.HasPrefix(v.key, prefixWaits) }

// configValues are the values last read: the parameters, what is recorded beside
// them, then the settings by group.
func (m *consoleModel) configValues() []configValue {
	c, _ := m.peek(panelKey{m.selected, panelConfig}).value.(ConsoleConfig)
	var out []configValue
	for _, e := range c.Parameters.Parameters {
		out = append(out, configValue{key: e.Name, name: e.Name, value: e.Value, description: e.Description, def: e.Default,
			typ: e.Type, values: e.Values, services: e.Services, set: e.Source == "installation", group: groupParameters})
	}
	for _, name := range c.Parameters.Stale {
		out = append(out, configValue{key: prefixStale + name, name: name, set: true, group: "No longer declared"})
	}
	if w := c.Parameters.Pending; w != nil {
		for _, v := range w.Parameters {
			out = append(out, configValue{key: prefixWaits + v.Name, name: v.Name, value: v.Value, group: "Waiting for " + w.Release})
		}
	}
	groups := make([][]configValue, len(configGroups))
	for _, s := range c.Settings.Settings {
		at := slices.IndexFunc(configGroups, func(g struct {
			name string
			of   []string
		}) bool {
			return slices.ContainsFunc(g.of, func(p string) bool { return strings.HasPrefix(s.Name, p) })
		})
		v := configValue{key: s.Name, name: s.Name, value: s.Value, description: s.Description,
			typ: s.Type, values: s.Values, set: s.Set, setting: true, trust: s.Trust, group: configGroups[at].name}
		if s.Default != "" {
			v.def = &s.Default
		}
		groups[at] = append(groups[at], v)
	}
	return append(out, slices.Concat(groups...)...)
}

// configRows are Config's, those the filter chosen has.
func (m *consoleModel) configRows() []row {
	p, chip := m.palette, configChips[m.nav.configChip]
	c, ok := m.peek(panelKey{m.selected, panelConfig}).value.(ConsoleConfig)
	if !ok {
		return nil
	}
	var rows []row
	add := func(key string, lvl level, label, value, note string) {
		rows = append(rows, row{key: key, product: m.selected, label: label, level: lvl, cells: []string{p.Text(clean(label)), value, note}})
	}
	// found is a row of what was found: what is said of it stands with it, and leaves
	// the last column to where the values are from.
	found := func(key string, lvl level, label, value, note string) {
		add(key, lvl, label, join(value, note, ""), "")
	}
	group := func(name string) {
		if len(rows) == 0 {
			rows = append(rows, row{blank: true, head: name})
			return
		}
		rows = append(rows, m.gap(name)...)
	}
	st, read := m.status()
	none := read && st.CurrentRelease == nil
	if chip == "all" {
		m.driftRow(found, rowFiles, "Files on disk")
		m.driftedRows(found)
	}
	values := slices.DeleteFunc(m.configValues(), func(v configValue) bool {
		return chip == "set here" && !v.set || chip == "parameters" && v.setting || chip == "settings" && !v.setting
	})
	if len(c.Parameters.Parameters) == 0 && !none && (chip == "all" || chip == "parameters") {
		if len(rows) > 0 {
			rows = append(rows, m.gap("")...)
		}
		if err := c.ParametersErr; err != nil {
			found(rowParameters, levelWarn, groupParameters, p.Warn("not read"), p.Secondary(clean(oneLine(err.Error()))))
		} else {
			add(rowParameters, levelIdle, groupParameters, p.Secondary("none"), "")
		}
	}
	for i, v := range values {
		if i == 0 || v.group != values[i-1].group {
			group(clean(v.group))
		}
		if v.stale() {
			add(v.key, levelWarn, v.name, p.Warn("not in "+clean(c.Parameters.Release)), m.setHere(v))
			continue
		}
		add(v.key, levelIdle, v.name, m.shortValue(v.value, v.typ), m.setHere(v))
		rows[len(rows)-1].mark = noMark
	}
	return rows
}

// shortValue is a value on one line (row 16).
func (m *consoleModel) shortValue(value string, typ domain.ParameterType) string {
	p := m.palette
	switch {
	case value == "":
		return m.none()
	case typ == domain.ParamBool && value == "true":
		return p.Text("on")
	case typ == domain.ParamBool && value == "false":
		return p.Text("off")
	case domain.LineCount(value) > 1:
		// The start of its first line, so how many there are is drawn too.
		first := ui.Truncate(clean(oneLine(domain.FirstLine(value))), 24, m.g().more)
		return p.Text(first) + p.Secondary(" ...  "+domain.Lines(domain.LineCount(value)))
	}
	return p.Text(clean(oneLine(value)))
}

// setHere says where a value is from.
func (m *consoleModel) setHere(v configValue) string {
	switch {
	case v.set:
		return m.palette.Text("set here")
	case v.waits():
		return m.palette.Secondary("waits")
	case v.def == nil && !v.setting:
		return m.palette.Secondary("not set")
	}
	return m.palette.Secondary("default")
}

// takes is what a value may be (row 18).
func (v configValue) takes() string {
	switch v.typ {
	case domain.ParamPort:
		return "a port, 1 to 65535"
	case domain.ParamBool:
		return "on or off"
	case domain.ParamEnum:
		said, between := slices.Clone(v.values), ", "
		for i, one := range said {
			if one == "" {
				said[i] = noChoice
			}
			if strings.Contains(one, ",") {
				between = "; " // a selection of several has commas of its own
			}
		}
		return "one of " + strings.Join(said, between)
	case domain.ParamInt:
		return "a whole number"
	case domain.ParamDuration:
		return "a duration, as 30m"
	case domain.ParamBytes:
		return "a size, as 512MB"
	}
	if len(v.values) > 0 {
		return "any of " + strings.Join(v.values, ", ") + ", with commas between them"
	}
	return "text"
}

// drift is the comparison last made, and whether one was.
func (m *consoleModel) drift() (ops.ConfigDiffReport, bool) {
	d, ok := m.peek(panelKey{m.selected, panelDrift}).value.(ops.ConfigDiffReport)
	return d, ok
}

// driftRow is what the comparison last found, in Config and on the Overview.
func (m *consoleModel) driftRow(add func(key string, lvl level, label, value, note string), key, label string) {
	p := m.palette
	o := m.peek(panelKey{m.selected, panelDrift})
	d, ok := m.drift()
	if st, read := m.status(); read && st.CurrentRelease == nil {
		add(key, levelIdle, label, p.Secondary("none"), p.Secondary("nothing is installed"))
		return
	}
	if !ok && o.pending {
		add(key, levelRunning, label, p.Text("comparing"), "")
		return
	}
	add = m.orNotCurrent(o, add)
	files := pluralise(d.Targets, "file", "files")
	switch n := len(d.Drift) + len(d.Services); {
	case !ok:
		add(key, levelIdle, label, "", p.Secondary("open it to compare"))
	case n > 0:
		add(key, levelFail, label, p.Fail(countOf(n, -1)+" drifted"), "")
	case len(d.Unreadable) > 0:
		add(key, levelWarn, label, p.Warn(countOf(len(d.Unreadable), -1)+" not read"), "")
	case !d.ServicesCompared:
		add(key, levelWarn, label, p.Text("no drift"), p.Secondary(files+" only"))
	default:
		add(key, levelOK, label, p.Text("no drift"), p.Secondary(files+" and services"))
	}
}

// driftedRows are what the comparison found, a row each.
func (m *consoleModel) driftedRows(add func(key string, lvl level, label, value, note string)) {
	p := m.palette
	d, _ := m.drift()
	for _, t := range d.Drift {
		add(prefixFile+t.Target, levelFail, t.Target, p.Fail("drifted"), "")
	}
	for _, u := range d.Unreadable {
		add(prefixFile+u.Target, levelWarn, u.Target, p.Warn("not read"), p.Secondary(clean(oneLine(u.Error))))
	}
	for _, s := range d.Services {
		add(prefixDrifted+s.Service, levelFail, s.Service, p.Fail("drifted"), p.Secondary("a service"))
	}
}

// configTable is Config's columns, what it says with no row, and its read.
func (m *consoleModel) configTable() ([]column, string, *observation) {
	empty := "the release declares no parameter"
	if configChips[m.nav.configChip] == "set here" {
		empty = "nothing is set here: every value is its default"
	}
	return []column{{least: firstCol, flex: true}, {least: secondCol, flex: true}, {right: true}}, empty, m.peek(panelKey{m.selected, panelConfig})
}

// configRelease is whose parameters they are, at the title's right.
func (m *consoleModel) configRelease() string {
	c, _ := m.peek(panelKey{m.selected, panelConfig}).value.(ConsoleConfig)
	if c.Parameters.Release == "" {
		return ""
	}
	return m.palette.Secondary("of " + clean(c.Parameters.Release))
}

// configDetail is a row of Config's in full.
func (m *consoleModel) configDetail(r row, width int) (right string, lines []string) {
	p := m.palette
	o := m.peek(panelKey{m.selected, panelDrift})
	d, _ := m.drift()
	switch r.key {
	case rowFiles:
		return m.freshness(o, ""), m.driftLines()
	case rowParameters:
		c, _ := m.peek(panelKey{m.selected, panelConfig}).value.(ConsoleConfig)
		if err := c.ParametersErr; err != nil {
			return "", append([]string{p.Warn(clean(oneLine(err.Error())))}, m.why(err)...)
		}
		return "", []string{p.Secondary("The release declares none.")}
	}
	for _, t := range d.Drift {
		if r.key == prefixFile+t.Target {
			lines = append(lines, p.Fail("differs from what "+clean(d.Release)+" renders"), "")
			if t.Diff == "" {
				lines = append(lines, p.Text("Its lines are not shown: the secret values could not be loaded to take them out."))
			}
			for _, l := range strings.Split(strings.TrimRight(clean(t.Diff), "\n"), "\n") {
				tone := p.Secondary
				if strings.HasPrefix(l, "+") || strings.HasPrefix(l, "-") {
					tone = p.Text
				}
				lines = append(lines, tone(strings.ReplaceAll(l, "\t", "    ")))
			}
			return m.freshness(o, ""), append(lines, "", p.Secondary("`morzer apply` replaces it; a change meant to last belongs in a parameter."))
		}
	}
	for _, u := range d.Unreadable {
		if r.key == prefixFile+u.Target {
			return m.freshness(o, ""), []string{p.Warn("could not be read, so it was not compared"), "", p.Text(clean(u.Error))}
		}
	}
	for _, s := range d.Services {
		if r.key == prefixDrifted+s.Service {
			return m.freshness(o, ""), []string{p.Fail("created from another definition"), "",
				m.fact("Declared", p.Text(clean(s.Declared))), m.fact("Running", p.Text(clean(strings.Join(s.Running, ", ")))),
				"", p.Secondary("The next `morzer apply` creates it again.")}
		}
	}
	for _, v := range m.configValues() {
		if v.key == r.key {
			return "", m.valueLines(v, width)
		}
	}
	return "", nil
}

// valueLines are what a value is for, what it is, and what it may be (row 18). What it is
// for stands whole at the end where it is longer than its line, out of the way of the rest.
func (m *consoleModel) valueLines(v configValue, width int) []string {
	p := m.palette
	many := domain.LineCount(v.value) > 1
	now := m.shortValue(v.value, v.typ)
	if many {
		now = p.Text(domain.Lines(domain.LineCount(v.value)))
	}
	says := p.Secondary(capital(clean(oneLine(v.description))))
	switch {
	case v.stale():
		return []string{p.Warn("the release no longer declares it"), "", p.Text("Its value is kept and does nothing. `morzer config unset " + clean(v.name) + "` clears it.")}
	case v.waits():
		says = p.Secondary("an update to a release that declares it takes this")
	}
	lines := []string{ui.Truncate(says, width, m.g().more), "", m.fact("Now", now+"  "+p.Secondary(stripped(m.setHere(v))))}
	if v.def != nil {
		lines = append(lines, m.fact("Default", m.shortValue(*v.def, v.typ)))
	}
	if !v.waits() {
		takes := p.Text(clean(v.takes()))
		if v.typ == domain.ParamBool {
			// As a command has them.
			takes += p.Secondary("  true or false in a shell")
		}
		lines = append(lines, m.fact("Takes", takes))
	}
	switch {
	case len(v.services) > 0:
		lines = append(lines, m.fact("Restarts", p.Text(clean(strings.Join(v.services, ", ")))+p.Secondary("  when it changes")))
	case v.group == groupParameters:
		lines = append(lines, m.fact("Restarts", p.Secondary("nothing: a change waits for the next `morzer apply`")))
	}
	switch {
	case v.trust:
		lines = append(lines, "", p.Text("It decides whom this machine trusts, so you set it in a shell:"), "", p.Secondary("$ "+clean(m.trustLine(v))))
	case v.typ == domain.ParamText && !v.waits() && !m.canEdit(v):
		lines = append(lines, "", p.Text("It can have many lines: `morzer config edit "+clean(v.name)+"` changes it."))
	case m.scene() == sceneValue:
		lines = append(lines, "", p.Secondary("Nothing changes until you have seen the plan."))
	}
	if many {
		lines = append(append(lines, ""), m.numbered(v.value, width)...)
	}
	if ui.Width(says) > width {
		lines = append(lines, "", says)
	}
	return lines
}

// chosenValue is the value of Config's under the cursor.
func (m *consoleModel) chosenValue() (configValue, bool) {
	if m.nav.view != viewConfig {
		return configValue{}, false
	}
	r, _ := m.currentRow(int(viewConfig))
	for _, v := range m.configValues() {
		if v.key == r.key {
			return v, true
		}
	}
	return configValue{}, false
}

// valueNamed is the parameter or the setting called name.
func (m *consoleModel) valueNamed(name string) (configValue, bool) {
	values := m.configValues()
	i := slices.IndexFunc(values, func(v configValue) bool { return v.key == name })
	if i < 0 {
		return configValue{}, false
	}
	return values[i], true
}

// trustLine is the command that sets a value the console does not (row 25).
func (m *consoleModel) trustLine(v configValue) string {
	c, _ := m.peek(panelKey{m.selected, panelConfig}).value.(ConsoleConfig)
	to := "<keys>"
	if v.typ == domain.ParamBool {
		to = map[string]string{"true": "false", "false": "true"}[v.value]
	}
	return c.Command + " set " + v.name + "=" + to
}

// resetButton returns a value set here to what it is where it is not set.
func (m *consoleModel) resetButton(v configValue) []button {
	if !v.set || v.trust || v.stale() || m.act.Review == nil || m.act.Run == nil {
		return nil
	}
	label := "Unset"
	if v.def != nil {
		label = "Reset to default"
		if to := stripped(m.shortValue(*v.def, v.typ)); *v.def != "" && domain.LineCount(*v.def) == 1 && ui.Width(to) <= 16 {
			label = "Reset to " + to
		}
	}
	return []button{{label: label, key: "x", press: func() tea.Cmd {
		return m.reviewChange(m.selected, ConfigChange{Name: v.name, Old: v.value, Unset: true, Type: v.typ, Services: v.services})
	}}}
}

// numbered is a value of many lines whole, each with its number, on a ground of
// its own.
func (m *consoleModel) numbered(value string, width int) []string {
	p := m.palette
	all := strings.Split(stripped(clean(value)), "\n")
	wide := len(strconv.Itoa(len(all)))
	var out []string
	for i, l := range all {
		tone := p.Text
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			tone = p.Secondary
		}
		number := strconv.Itoa(i + 1)
		add := func(text string) {
			out = append(out, m.on(p.Places(), p.Secondary(fmt.Sprintf(" %*s  ", wide, number))+text, width))
			number = ""
		}
		room, end := max(1, width-wide-4), ""
		// A tab is drawn four wide, which is counted before the cut.
		drawn := strings.ReplaceAll(l, "\t", "    ")
		if text := strings.TrimRight(l, " \t"); text != l && ui.Width(drawn) > room {
			// Blanks at its end would take empty rows: how many there are instead.
			drawn, end = strings.ReplaceAll(text, "\t", "    "), p.Secondary(blanks(l[len(text):]))
		}
		parts := cutLine(drawn, room)
		for i, part := range parts {
			if i == len(parts)-1 && end != "" && ui.Width(part)+2+ui.Width(end) <= room {
				if part != "" {
					part = tone(part) + "  "
				}
				add(part + end)
				end = ""
				continue
			}
			add(tone(part))
		}
		if end != "" {
			add(end)
		}
	}
	return out
}

// blanks says how many spaces and tabs s is.
func blanks(s string) string {
	what := "spaces and tabs"
	switch tabs := strings.Count(s, "\t"); tabs {
	case 0:
		what = "spaces"
	case len(s):
		what = "tabs"
	}
	return fmt.Sprintf("+%d %s", len(s), what)
}

// cutLine is plain text in rows of width, cut after a space where there is one and
// anywhere where there is none. Every space is kept: they are the value's own.
func cutLine(l string, width int) []string {
	var out []string
	// The row there is starts at start and is cells wide; after is what follows its last
	// space, once it has anything but spaces.
	start, cells, after, ink := 0, 0, 0, false
	for i := 0; i < len(l); {
		one, wide := ansi.FirstGraphemeCluster(l[i:], ansi.GraphemeWidth)
		if cells+wide > width && i > start {
			if one != " " && after > start {
				i = after
			}
			out = append(out, l[start:i])
			start, cells, after, ink = i, 0, i, false
			continue
		}
		i += max(1, len(one))
		cells += wide
		if one != " " {
			ink = true
		} else if ink {
			after = i
		}
	}
	return append(out, l[start:])
}

// driftLines are what the comparison found: how it ended, then its report's own
// words, then what drifted.
func (m *consoleModel) driftLines() []string {
	p, sym := m.palette, m.palette.Symbols
	o := m.peek(panelKey{m.selected, panelDrift})
	d, ok := m.drift()
	if st, read := m.status(); read && st.CurrentRelease == nil {
		return []string{p.Secondary("nothing is installed, so nothing renders a file")}
	}
	lines := m.state(o, "not compared yet")
	if !ok {
		return lines
	}
	switch n := len(d.Drift) + len(d.Services); {
	case n > 0:
		lines = append(lines, p.Fail(countOf(n, -1)+" drifted"), "")
	case len(d.Unreadable) > 0:
		lines = append(lines, p.Warn(countOf(len(d.Unreadable), -1)+" not read"), "")
	default:
		lines = append(lines, p.Secondary("no drift"), "")
	}
	for _, l := range strings.Split(clean(strings.TrimSpace(d.Summary())), "\n") {
		lines = append(lines, p.Text(l))
	}
	var found []string
	for _, t := range d.Drift {
		found = append(found, p.Fail(sym.Fail)+"  "+p.Text(clean(t.Target)))
	}
	for _, u := range d.Unreadable {
		found = append(found, p.Warn(sym.Warn)+"  "+p.Text(clean(u.Target)))
	}
	for _, s := range d.Services {
		found = append(found, p.Fail(sym.Fail)+"  "+p.Text(clean(s.Service)))
	}
	if len(found) > 0 {
		lines = append(append(lines, ""), found...)
	}
	return lines
}

// configButtons are a row's of Config.
func (m *consoleModel) configButtons(r row) []button {
	again := button{label: "Compare again", key: "r", press: m.refresh}
	switch {
	case r.key == rowFiles:
		return []button{again}
	case r.key == rowParameters:
		return []button{{label: "Read again", key: "r", press: m.refresh}}
	case strings.HasPrefix(r.key, prefixFile):
		return append([]button{again}, m.copyButton("Copy path", r.label)...)
	case strings.HasPrefix(r.key, prefixDrifted):
		return append([]button{again}, m.copyButton("Copy name", r.label)...)
	}
	v, ok := m.chosenValue()
	if !ok {
		return nil
	}
	var out []button
	if m.canChange(v) {
		out = append(out, button{label: "Change", key: "e", press: func() tea.Cmd { return m.openValue(v) }})
	} else if m.canEdit(v) {
		out = append(out, m.editButton(v))
	}
	out = append(out, m.resetButton(v)...)
	value := button{label: "Copy value", key: "y", press: func() tea.Cmd { return m.copyAs("copied the value of "+v.name, v.value) }}
	switch {
	case v.trust:
		out = append(out, m.copyButton("Copy command", m.trustLine(v))...)
		value.key = ""
		if v.value != "" {
			out = append(out, value)
		}
	case v.value != "":
		out = append(out, value)
	default:
		out = append(out, m.copyButton("Copy name", v.name)...)
	}
	return out
}

// openConfig shows Config with its cursor on key.
func (m *consoleModel) openConfig(key string) tea.Cmd {
	m.jumpTo(viewConfig)
	m.nav.configChip = 0
	m.goRow(int(viewConfig), key)
	return m.readVisible(false)
}

// configNames are the names in Config, which typing finds among the commands (row
// 9). Beside each in their own list is its value.
func (m *consoleModel) configNames() []paletteRow {
	if m.selected == "" {
		return nil
	}
	var rows []paletteRow
	for _, v := range m.configValues() {
		value := m.shortValue(v.value, v.typ)
		r := paletteRow{group: goTo, kind: paletteView, name: clean(v.name), where: "in Config", command: commandConfig, target: clean(v.name),
			does: clean(oneLine(v.description)), cost: "Now " + stripped(value) + ", " + stripped(m.setHere(v)),
			run: func() tea.Cmd { return m.openConfig(v.key) }}
		if a := m.acting; a != nil && a.command == commandConfig {
			r.note = stripped(value)
		}
		rows = append(rows, r)
	}
	return rows
}
