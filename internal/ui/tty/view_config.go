package tty

import (
	"cmp"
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
}

// The rows that are not a value's, whose key is its name: a name has no slash.
const (
	rowFiles      = "files/"
	rowParameters = "parameters/"
	prefixFile    = "file/"
	prefixDrifted = "service/"
)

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
	name, value, description string
	// def is what it is where it is not set here, nil where the release has none.
	def      *string
	typ      domain.ParameterType
	values   []string
	services []string
	set      bool
	// group is the setting's, "" for a parameter.
	group string
}

// configValues are the values last read: the parameters, then the settings by
// group.
func (m *consoleModel) configValues() []configValue {
	c, _ := m.peek(panelKey{m.selected, panelConfig}).value.(ConsoleConfig)
	var out []configValue
	for _, e := range c.Parameters.Parameters {
		out = append(out, configValue{name: e.Name, value: e.Value, description: e.Description, def: e.Default,
			typ: e.Type, values: e.Values, services: e.Services, set: e.Source == "installation"})
	}
	groups := make([][]configValue, len(configGroups))
	for _, s := range c.Settings.Settings {
		at := slices.IndexFunc(configGroups, func(g struct {
			name string
			of   []string
		}) bool {
			return slices.ContainsFunc(g.of, func(p string) bool { return strings.HasPrefix(s.Name, p) })
		})
		groups[at] = append(groups[at], configValue{name: s.Name, value: s.Value, description: s.Description, def: &s.Default,
			typ: s.Type, values: s.Values, set: s.Set, group: configGroups[at].name})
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
		return chip == "set here" && !v.set || chip == "parameters" && v.group != "" || chip == "settings" && v.group == ""
	})
	if len(c.Parameters.Parameters) == 0 && !none && (chip == "all" || chip == "parameters") {
		if len(rows) > 0 {
			rows = append(rows, m.gap("")...)
		}
		if err := c.ParametersErr; err != nil {
			found(rowParameters, levelWarn, "Release parameters", p.Warn("not read"), p.Secondary(clean(oneLine(err.Error()))))
		} else {
			add(rowParameters, levelIdle, "Release parameters", p.Secondary("none"), "")
		}
	}
	for i, v := range values {
		if i == 0 || v.group != values[i-1].group {
			group(cmp.Or(v.group, "Release parameters"))
		}
		add(v.name, levelIdle, v.name, m.shortValue(v.value, v.typ), m.setHere(v))
		rows[len(rows)-1].mark = noMark
	}
	return rows
}

// shortValue is a value on one line (row 16).
func (m *consoleModel) shortValue(value string, typ domain.ParameterType) string {
	p := m.palette
	first, _, _ := strings.Cut(value, "\n")
	switch {
	case value == "":
		return m.none()
	case typ == domain.ParamBool && value == "true":
		return p.Text("on")
	case typ == domain.ParamBool && value == "false":
		return p.Text("off")
	case lineCount(value) > 1:
		// The start of its first line, so how many there are is drawn too.
		return p.Text(ui.Truncate(clean(oneLine(first)), 24, m.g().more)) + p.Secondary(" ...  "+pluralise(lineCount(value), "line", "lines"))
	}
	return p.Text(clean(oneLine(value)))
}

func lineCount(value string) int { return strings.Count(strings.TrimRight(value, "\n"), "\n") + 1 }

// setHere says where a value is from.
func (m *consoleModel) setHere(v configValue) string {
	switch {
	case v.set:
		return m.palette.Text("set here")
	case v.def == nil:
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
		return "one of " + strings.Join(v.values, ", ")
	case domain.ParamInt:
		return "a whole number"
	case domain.ParamDuration:
		return "a duration, as 30m"
	case domain.ParamBytes:
		return "a size, as 512MB"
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
		if v.name == r.key {
			return "", m.valueLines(v, width)
		}
	}
	return "", nil
}

// valueLines are what a value is for, what it is, and what it may be (row 18).
func (m *consoleModel) valueLines(v configValue, width int) []string {
	p := m.palette
	now := m.shortValue(v.value, v.typ)
	if n := lineCount(v.value); n > 1 {
		now = p.Text(pluralise(n, "line", "lines"))
	}
	lines := []string{p.Secondary(capital(clean(oneLine(v.description)))), "", m.fact("Now", now+"  "+m.setHere(v))}
	if v.def != nil {
		lines = append(lines, m.fact("Default", m.shortValue(*v.def, v.typ)))
	}
	lines = append(lines, m.fact("Takes", p.Text(clean(v.takes()))))
	if len(v.services) > 0 {
		lines = append(lines, m.fact("Restarts", p.Text(clean(strings.Join(v.services, ", ")))+p.Secondary("  when it changes")))
	}
	if lineCount(v.value) > 1 {
		lines = append(append(lines, ""), m.numbered(v.value, width)...)
	}
	return lines
}

// numbered is a value of many lines whole, each with its number, on a ground of
// its own.
func (m *consoleModel) numbered(value string, width int) []string {
	p := m.palette
	all := strings.Split(strings.TrimRight(clean(value), "\n"), "\n")
	wide := len(strconv.Itoa(len(all)))
	var out []string
	for i, l := range all {
		tone := p.Text
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			tone = p.Secondary
		}
		number := strconv.Itoa(i + 1)
		// Cut, not wrapped: its spaces are its own.
		for _, part := range strings.Split(ansi.Hardwrap(strings.ReplaceAll(l, "\t", "    "), max(1, width-wide-4), true), "\n") {
			out = append(out, m.on(p.Places(), p.Secondary(fmt.Sprintf(" %*s  ", wide, number))+tone(part), width))
			number = ""
		}
	}
	return out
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
	for _, v := range m.configValues() {
		if v.name == r.key && v.value != "" {
			return []button{{label: "Copy value", key: "y", press: func() tea.Cmd { return m.copyAs("copied the value of "+v.name, v.value) }}}
		}
	}
	return m.copyButton("Copy name", r.label)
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
			run: func() tea.Cmd { return m.openConfig(v.name) }}
		if a := m.acting; a != nil && a.command == commandConfig {
			r.note = stripped(value)
		}
		rows = append(rows, r)
	}
	return rows
}
