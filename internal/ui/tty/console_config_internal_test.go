package tty

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// Config as a place, and Sync's own row (spec 0087 rows 14 to 19).

// configConsole is demo's Config with c read, and nothing compared yet.
func configConsole(t *testing.T, c ConsoleConfig) *consoleModel {
	t.Helper()
	m := overviewWith(t, &fakeAct{}, demoStatus())
	press(m, "7")
	require.Equal(t, viewConfig, m.nav.view)
	answer(m, panelConfig, c, nil)
	return m
}

func settingsOf(entries ...ops.SettingEntry) ConsoleConfig {
	return ConsoleConfig{Settings: ops.SettingsReport{Settings: entries}}
}

// Row 15: every setting there is stands in the group its name says, once, and none is
// left over.
func TestEverySettingIsInItsGroup(t *testing.T) {
	var all []ops.SettingEntry
	for _, name := range ops.SettingNames() {
		all = append(all, ops.SettingEntry{Name: name})
	}
	m := configConsole(t, settingsOf(all...))
	in, group := map[string]string{}, ""
	for _, r := range m.listRows(int(viewConfig)) {
		if r.head != "" {
			group = r.head
			require.NotContains(t, in, group, "a group is named once")
		}
		if !r.blank {
			assert.Empty(t, in[r.key], "%s is drawn twice", r.key)
			in[r.key] = group
		}
	}
	for _, s := range all {
		require.NotEmpty(t, in[s.Name], s.Name)
		assert.NotEqual(t, "Other", in[s.Name], "%s has no group", s.Name)
	}
	for name, want := range map[string]string{
		"installation.profile": "Installation", "secrets.allow_unencrypted_disk": "Installation",
		"manager.check": "Updates", "release.require_signature": "Updates", "retention.releases": "Updates", "update.channel": "Updates",
		"backup.schedule": "Backups", "retention.backups": "Backups", "retention.pre_update_backups": "Backups",
		"sync.enabled": "Sync", "fleet.interval": "Fleet", "doctor.schedule": "Checks", "metrics.textfile": "Checks",
		"retention.operations": "Records", "retention.attestations_remote": "Records",
	} {
		assert.Equal(t, want, in[name], name)
	}
	answer(m, panelConfig, settingsOf(ops.SettingEntry{Name: "brand.new"}), nil)
	assert.Contains(t, columnText(m, paneTable), "Other", "one no group names is not lost")
}

// Row 16: a value on one line, and where it is from.
func TestAConfigRowIsAValueOnOneLine(t *testing.T) {
	str := func(s string) *string { return &s }
	m := configConsole(t, ConsoleConfig{Parameters: ops.ConfigReport{Release: "1.2.0", Parameters: []ops.ConfigEntry{
		{Name: "a_bool", Type: domain.ParamBool, Value: "true", Default: str("false"), Source: "installation"},
		{Name: "b_string", Type: domain.ParamString, Value: "true", Default: str("true"), Source: "release"},
		{Name: "c_empty", Type: domain.ParamString, Default: str(""), Source: "release"},
		{Name: "d_unset", Type: domain.ParamPort, Source: "release"},
		{Name: "e_text", Type: domain.ParamText, Value: strings.Repeat("long ", 30) + "\nb\nc", Default: str(""), Source: "installation"},
		{Name: "f_one", Type: domain.ParamText, Value: "one line", Default: str(""), Source: "installation"},
		{Name: "g_wild", Type: domain.ParamString, Value: "\x1b[2Jaway\ttab", Default: str(""), Source: "installation"},
	}}})
	for name, want := range map[string]string{
		"a_bool": `a_bool +on +set here`, "b_string": `b_string +true +default`, "c_empty": `c_empty +— +default`, "d_unset": `d_unset +— +not set`,
		"e_text": `e_text +long long long long lon… \.\.\.  3 lines +set here`, "f_one": `f_one +one line +set here`, "g_wild": `g_wild +away tab +set here`,
	} {
		assert.Regexp(t, want, tableLine(t, m, name))
	}
	assert.Contains(t, columnText(m, paneTable), "of 1.2.0")
	assertFits(t, m)
	assert.NotContains(t, m.View().Content, "\x1b[2J", "a release's value moves no cursor")
	m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
	for _, r := range m.tableRows([]column{{}, {}, {}}, m.listRows(int(viewConfig)), 100) {
		if strings.Contains(stripped(r), "b_string") {
			assert.Contains(t, r, m.palette.Text("true"), "a value is not a thing that is well: it stays readable")
		}
	}
}

// Row 17: [ and ] go round the filters, and a click chooses one.
func TestConfigsFilters(t *testing.T) {
	m := goldenConfig(t)
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 44})
	names := func() (out []string) {
		for _, r := range m.listRows(int(viewConfig)) {
			if !r.blank {
				out = append(out, r.key)
			}
		}
		return out
	}
	every := names()
	assert.Equal(t, rowFiles, every[0])
	press(m, "]")
	assert.Equal(t, []string{"http_port", "routing_rules", "installation.profile", "update.channel", "update.check", "retention.backups"}, names(), "set here")
	press(m, "]")
	assert.Equal(t, []string{"exit_country", "http_port", "motto", "routing_rules", "tracing"}, names(), "parameters")
	press(m, "]")
	assert.Len(t, names(), len(every)-6, "settings")
	assert.NotContains(t, names(), rowFiles)
	press(m, "]")
	assert.Equal(t, every, names(), "and round")
	press(m, "[")
	assert.Contains(t, columnText(m, paneTable), "[Settings]")
	line := lineIndex(t, columnText(m, paneTable), "[Settings]")
	x := ui.Width(strings.SplitN(strings.Split(columnText(m, paneTable), "\n")[line], "Set here", 2)[0])
	pressAt(m, m.layout().list.x+x+1, line)
	assert.Contains(t, columnText(m, paneTable), "[Set here]")

	answer(m, panelConfig, settingsOf(ops.SettingEntry{Name: "sync.enabled"}), nil)
	assert.Contains(t, columnText(m, paneTable), "nothing is set here")
	assert.Zero(t, m.nav.chip, "Activity's is its own")
	press(m, "s")
	assert.Empty(t, m.nav.sorts, "its groups are its order")
}

// Row 18: what a value is for, what it is and what it may be.
func TestAValuesDetail(t *testing.T) {
	m := goldenConfig(t)
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 44})
	on := func(key string) string { m.goRow(int(viewConfig), key); return previewText(m) }
	assert.Equal(t, "The port the web server answers on Now 8080 set here Default 80 Takes a port, 1 to 65535 Restarts web when it changes", on("http_port"))
	assert.Contains(t, on("exit_country"), "Takes one of de, nl, se")
	assert.Equal(t, "What the first page says Now — not set Takes text Restarts nothing: a change waits for the next `morzer apply`", on("motto"), "no default is known")
	assert.Contains(t, on("backup.scheduled"), "Now on default Default on Takes on or off true or false in a shell")
	assert.Equal(t, "How many of the newest backups retention keeps Now 10 set here Takes a whole number", on("retention.backups"),
		"unset it follows the release, which is no default to say")
	assert.Equal(t, "Now — default Takes a whole number", on("retention.operations"))
	assert.Contains(t, on("fleet.interval"), "Takes a duration, as 30m")
	assert.Equal(t, "a size, as 512MB", configValue{typ: domain.ParamBytes}.takes())
	assert.Contains(t, on("routing_rules"), "Now 7 lines set here Default — Takes text Restarts web when it changes "+
		"It can have many lines: `morzer config edit routing_rules` changes it. 1 # home 2 192.168.0.0/16 direct")

	assert.Equal(t, []string{"Reset to default  x", "Copy value  y"}, buttonsOf(m))
	assert.Equal(t, tea.SetClipboard(m.configValues()[3].value)(), m.key("y")(), "as it is, not as it is drawn")
	assert.Contains(t, shown(m), "copied the value of routing_rules")
	on("motto")
	assert.Equal(t, tea.SetClipboard("motto")(), m.key("y")(), "of nothing, its name")
}

// A value of many lines keeps its own spaces, is cut and never cropped, and scrolls.
func TestAValueOfManyLinesIsDrawnWhole(t *testing.T) {
	long := strings.Repeat("q", 150)
	var lines []string
	for i := range 120 {
		lines = append(lines, fmt.Sprintf("%d:  a   b", i+1))
	}
	lines[1], lines[2] = long, "# a\tcomment"+strings.Repeat("\t@", 40)
	m := configConsole(t, ConsoleConfig{Parameters: ops.ConfigReport{Parameters: []ops.ConfigEntry{
		{Name: "rules", Type: domain.ParamText, Value: strings.Join(lines, "\n"), Source: "installation"}}}})
	m.goRow(int(viewConfig), "rules")
	for _, w := range []int{180, 120, 80} {
		m.Update(tea.WindowSizeMsg{Width: w, Height: 40})
		text := m.valueLines(m.configValues()[0], m.textWidth())
		drawn := stripped(strings.Join(text, "\n"))
		assert.Contains(t, drawn, "   1  1:  a   b")
		assert.Contains(t, drawn, " 120  120:  a   b")
		assert.Contains(t, drawn, "   3  # a    comment", "a tab has a width")
		assert.Equal(t, 1, strings.Count(drawn, "   2  "), "the rest of a long line has no number")
		assert.Equal(t, 150, strings.Count(drawn, "q"), "all of a long line, at %d", w)
		assert.Equal(t, 40, strings.Count(drawn, "@"), "and of one with tabs, which are four wide, at %d", w)
		for _, l := range text {
			assert.LessOrEqual(t, ui.Width(l), m.textWidth())
		}
		assertFits(t, m)
	}
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 40})
	require.NotContains(t, shown(m), "120:  a")
	for range 200 {
		m.key("J")
	}
	assert.Contains(t, shown(m), "120:  a", "J goes to its end")

	spaced, whole := strings.Repeat("a ", 49)+"a", ""
	for _, l := range m.numbered(spaced, 30) {
		whole += stripped(l)[4:29]
	}
	assert.Equal(t, spaced, strings.TrimRight(whole, " "), "its spaces are its own, at a cut too")

	m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
	text := m.numbered("# why\nvalue", 40)
	ground := strings.TrimSuffix(paint("", m.palette.Places()), "\x1b[m")
	require.NotEmpty(t, ground)
	assert.True(t, strings.HasPrefix(text[0], ground), "on a ground of its own")
	assert.Contains(t, text[0], strings.TrimSuffix(m.palette.Secondary("# why"), "\x1b[m"), "a comment is quiet")
	assert.Contains(t, text[1], strings.TrimSuffix(m.palette.Text("value"), "\x1b[m"))
}

// A long line is cut between words where it has any, and blanks at a line's end, as a
// copy out of a terminal has them, are counted and not drawn as empty rows.
func TestAValueOfManyLinesBreaksWhereItReads(t *testing.T) {
	m := configConsole(t, ConsoleConfig{})
	rows := func(value string) []string { return trimmed(stripped(strings.Join(m.numbered(value, 44), "\n"))) }
	pad := strings.Repeat(" ", 120)
	assert.Equal(t, []string{
		" 1  # One rule per line, without its",
		"    target, such as",
		"    DOMAIN-SUFFIX,ads.example",
		" 2  GEOSITE,win-spy  +120 spaces",
		" 3  GEOSITE,torrent",
		" 4  +120 spaces",
		" 5",
		" 6  GEOSITE,category-ads",
	}, rows("# One rule per line, without its target, such as DOMAIN-SUFFIX,ads.example\nGEOSITE,win-spy"+pad+
		"\nGEOSITE,torrent  \n"+pad+"\n\nGEOSITE,category-ads"))

	full := strings.Repeat("q", 39)
	assert.Equal(t, []string{" 1  " + full, "    +120 spaces", " 2  x"}, rows(full+pad+"\nx"), "on a row of its own where it does not fit")
	assert.Equal(t, []string{" 1    " + full[:37], "    qq", " 2  x"}, rows("  "+full+"\nx"), "an indent is no place to cut")
	assert.Equal(t, []string{"世"}, cutLine("世", 1), "narrower than one character")
	assert.Equal(t, []string{"a世", "界b"}, cutLine("a世界b", 4), "a wide character is not halved")

	tabs := strings.Repeat("\t", 12)
	assert.Equal(t, []string{" 1  x  +12 tabs", " 2  x  +13 spaces and tabs"}, rows("x"+tabs+"\nx "+tabs))

	// No control character of a value's reaches the terminal, spelt in seven bits or eight.
	assert.Equal(t, []string{" 1  ok", " 2  next"}, rows("ok\u009b2J\x1b[2J\nnext"))

	var long strings.Builder
	for i := range 9000 {
		fmt.Fprintf(&long, "%d ", i)
	}
	cut := cutLine(long.String(), 39)
	assert.Equal(t, long.String(), strings.Join(cut, ""), "every space is kept")
	for _, row := range cut {
		require.LessOrEqual(t, ui.Width(row), 39)
	}
}

// The rest of a long fact stands under its start, and where a value is from is quiet.
func TestALongFactStaysUnderItsStart(t *testing.T) {
	m := configConsole(t, ConsoleConfig{Parameters: ops.ConfigReport{Parameters: []ops.ConfigEntry{
		{Name: "rules", Type: domain.ParamText, Value: "a\nb", Source: "installation"}}}})
	m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
	line := m.fact("Default", m.palette.Text("# One rule per line, without its target, such as IP-CIDR,192.168.0.0/16"))
	got := wrapped([]string{line, m.fact("Takes", "text")}, 44)
	assert.Equal(t, []string{
		"Default   # One rule per line, without its",
		"          target, such as IP-",
		"          CIDR,192.168.0.0/16",
		"Takes     text",
	}, trimmed(stripped(strings.Join(got, "\n"))))
	assert.False(t, strings.HasPrefix(got[3], factMark), "the mark is not drawn")

	m.goRow(int(viewConfig), "rules")
	now := strings.Join(m.detailText(60), "\n")
	assert.Contains(t, now, m.palette.Secondary("set here"))
}

// What a value is for is one line above its buttons; longer, it stands whole after what
// the value is and may be, so it never takes their place.
func TestALongDescriptionStandsLast(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("traffic that goes around it ", 30)) + " the last words"
	config := func(description string) *consoleModel {
		m := configConsole(t, ConsoleConfig{Parameters: ops.ConfigReport{Parameters: []ops.ConfigEntry{
			{Name: "bypass", Type: domain.ParamText, Value: "tailscale\nuid:1000", Source: "installation", Description: description}}}})
		m.Update(tea.WindowSizeMsg{Width: 170, Height: 40})
		m.goRow(int(viewConfig), "bypass")
		return m
	}
	m := config(long)
	_, _, state, text := m.detailParts(m.textWidth())
	assert.Regexp(t, `^Traffic that goes around it .*…$`, stripped(state))
	assert.LessOrEqual(t, ui.Width(state), m.textWidth())
	assert.Regexp(t, `^Now +2 lines  set here$`, strings.TrimSpace(stripped(text[0])), "first under the buttons")
	drawn := strings.Join(strings.Fields(stripped(strings.Join(text, " "))), " ")
	assert.Contains(t, drawn, "2 uid:1000 Traffic that goes", "after the value")
	assert.True(t, strings.HasSuffix(drawn, "the last words"), "and whole")

	_, _, state, text = config("What goes around it").detailParts(m.textWidth())
	assert.Equal(t, "What goes around it", stripped(state))
	assert.NotContains(t, stripped(strings.Join(text, " ")), "What goes", "one that fits is not said twice")
}

// Row 19: the values are read every ten seconds while Config is shown; the comparison,
// which asks the runtime, as it opens and with r.
func TestTheComparisonIsMadeAsConfigOpensAndWithR(t *testing.T) {
	m := newTestConsole(t, 170, 40, nil)
	listed(m, entries("demo"), nil)
	now := consoleClock
	m.now = func() time.Time { return now }
	drift := func() *observation { return m.observation(panelKey{"demo", panelDrift}) }
	tick := func() {
		// Every read out answered, then ten seconds on.
		clear(m.slots)
		for _, o := range m.panels {
			o.pending = false
		}
		now = now.Add(consoleSlow)
		m.Update(consoleTickMsg(now))
	}
	tick()
	require.True(t, drift().tried.IsZero(), "not on the Overview")
	for i := range consoleMaxRead {
		m.slots[1000+i] = true
	}
	press(m, "7")
	require.False(t, drift().pending, "no place was free as it opened")
	tick()
	require.True(t, drift().pending, "so it is made once one is")
	require.True(t, m.observation(panelKey{"demo", panelConfig}).pending)
	first := drift().tried
	for range 3 {
		tick()
	}
	assert.Equal(t, first, drift().tried, "no tick asks the runtime again")
	assert.Equal(t, now, m.observation(panelKey{"demo", panelConfig}).tried, "and each reads the files")
	clear(m.slots)
	m.key("r")
	assert.True(t, drift().pending, "r does")
	tick()
	press(m, "1")
	tick()
	clear(m.slots)
	at := drift().tried
	press(m, "7")
	assert.True(t, drift().pending)
	assert.NotEqual(t, at, drift().tried, "and opening it again")
}

// The values stand while the runtime is asked, and where it does not answer.
func TestConfigsValuesDoNotWaitForTheRuntime(t *testing.T) {
	m := configConsole(t, settingsOf(ops.SettingEntry{Name: "update.check", Type: domain.ParamBool, Value: "true", Set: true}))
	assert.Regexp(t, `Files on disk +comparing`, tableLine(t, m, "Files on disk"))
	assert.Regexp(t, `update.check +on +set here`, tableLine(t, m, "update.check"))
	answer(m, panelDrift, nil, errors.New("cannot connect to the Docker daemon"))
	assert.Regexp(t, `!  Files on disk +not read +cannot connect to the Docker daemon`, tableLine(t, m, "Files on disk"))
	assert.Regexp(t, `update.check +on +set here`, tableLine(t, m, "update.check"))
	assert.Contains(t, previewText(m), "could not read: cannot connect to the Docker daemon")
}

// What drifted stands under the files, a row each, and says so where the place is listed.
func TestWhatDriftedIsARowEach(t *testing.T) {
	m := configConsole(t, ConsoleConfig{})
	answer(m, panelDrift, ops.ConfigDiffReport{Release: "1.2.0", Targets: 3, ServicesCompared: true,
		Drift:      []ops.TargetDiff{{Target: "/etc/demo/app.yaml"}},
		Unreadable: []ops.UnreadableTarget{{Target: "/etc/demo/tls.yaml", Error: "permission denied"}},
		Services:   []ops.ServiceDrift{{Service: "web", Declared: "aa", Running: []string{"bb", "cc"}}}}, nil)
	assert.Regexp(t, `✗  Files on disk +2 drifted`, tableLine(t, m, "Files on disk"))
	on := func(key string) string { m.goRow(int(viewConfig), key); return previewText(m) }
	assert.Contains(t, on(prefixFile+"/etc/demo/app.yaml"), "the secret values could not be loaded", "why it has no lines")
	assert.Equal(t, []string{"Compare again  r", "Copy path  y"}, buttonsOf(m))
	assert.Contains(t, on(prefixFile+"/etc/demo/tls.yaml"), "permission denied")
	assert.Contains(t, on(prefixDrifted+"web"), "Declared aa Running bb, cc")
	assert.Regexp(t, `Config +✗ !`, columnText(m, paneRail))
	press(m, "1")
	assert.Regexp(t, `✗  Config +2 drifted`, tableLine(t, m, "Config"))
	m.goRow(overviewList, rowConfig)
	assert.Contains(t, previewText(m), "/etc/demo/tls.yaml")
	assert.Equal(t, []string{"Open config", "Compare again  r"}, buttonsOf(m))
	presses(m, "right", "enter")
	assert.Equal(t, viewConfig, m.nav.view)

	answer(m, panelDrift, ops.ConfigDiffReport{Release: "1.2.0", Targets: 1, ServicesCompared: true,
		Unreadable: []ops.UnreadableTarget{{Target: "/etc/demo/tls.yaml", Error: "permission denied"}}}, nil)
	assert.Regexp(t, `!  Files on disk +1 not read`, tableLine(t, m, "Files on disk"), "which is not no drift")
}

// What `config list` says beside the parameters is there: a value the release no longer
// declares, and one an update waits to take.
func TestConfigHasWhatIsRecordedBesideItsParameters(t *testing.T) {
	c := settingsOf(ops.SettingEntry{Name: "update.check", Type: domain.ParamBool, Value: "false"})
	c.Parameters = ops.ConfigReport{Release: "1.2.0", Stale: []string{"old_port"},
		Parameters: []ops.ConfigEntry{{Name: "http_port", Type: domain.ParamPort, Value: "80", Source: "release"}},
		Pending:    &ops.ConfigPending{Release: "1.3.0", Parameters: []ops.ConfigPendingValue{{Name: "http_port", Value: "81"}}}}
	m := configConsole(t, c)
	list := columnText(m, paneTable)
	assert.Contains(t, list, "Waiting for 1.3.0")
	assert.Regexp(t, `!  old_port +not in 1.2.0 +set here`, tableLine(t, m, "old_port"))
	assert.Regexp(t, `http_port +81 +waits`, list)
	on := func(key string) string { m.goRow(int(viewConfig), key); return previewText(m) }
	assert.Contains(t, on(prefixStale+"old_port"), "`morzer config unset old_port` clears it")
	assert.Equal(t, "an update to a release that declares it takes this Now 81 waits", on(prefixWaits+"http_port"))
	assert.Contains(t, on("http_port"), "Now 80", "the one in force is its own")
	presses(m, "]", "]", "]")
	assert.NotContains(t, columnText(m, paneTable), "old_port", "no setting")
}

// With no release there are the settings, and nothing to compare; with a value the
// release refuses, the settings and why.
func TestConfigWithoutItsParameters(t *testing.T) {
	err := domain.InstallationError(nil, "no release is installed").WithHint("install one")
	set := settingsOf(ops.SettingEntry{Name: "update.check", Type: domain.ParamBool, Value: "false"})
	set.ParametersErr = err
	m := configConsole(t, set)
	assert.Regexp(t, `!  Release parameters +not read +no release is installed`, tableLine(t, m, "Release parameters"))
	m.goRow(int(viewConfig), rowParameters)
	assert.Contains(t, previewText(m), "install one")

	st := demoStatus()
	st.CurrentRelease = nil
	answer(m, panelStatus, st, nil)
	answer(m, panelDrift, nil, err)
	assert.Regexp(t, `·  Files on disk +none +nothing is installed`, tableLine(t, m, "Files on disk"), "which needs no look")
	assert.NotContains(t, columnText(m, paneTable), "Release parameters")
	assert.Regexp(t, `update.check +off +default`, tableLine(t, m, "update.check"))

	answer(m, panelStatus, demoStatus(), nil)
	set.ParametersErr = nil
	answer(m, panelConfig, set, nil)
	assert.Regexp(t, `·  Release parameters +none`, tableLine(t, m, "Release parameters"))
}

// Row 9: typing finds the names in Config among the commands, three and how many more,
// and Enter opens Config on the one.
func TestTheCommandsFindTheNamesInConfig(t *testing.T) {
	m := goldenConfig(t)
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 40})
	press(m, "]")
	m.nav.filter[int(viewConfig)] = "http"
	press(m, "1")
	drain(m, m.key("ctrl+p"))
	assert.NotContains(t, columnText(m, paneTable), "in Config", "found by typing alone")
	typed(m, "retention")
	names := func() (out []string) {
		for _, r := range m.paletteShown() {
			out = append(out, r.name+" "+r.note)
		}
		return out
	}
	assert.Equal(t, []string{"retention.releases ", "retention.backups ", "retention.operations "}, names())
	assert.Contains(t, columnText(m, paneTable), "in Config")
	for range len("etention") {
		m.key("backspace")
	}
	i := slices.IndexFunc(names(), func(n string) bool { return strings.HasPrefix(n, "Config ... ") && strings.HasSuffix(n, " more") })
	require.Positive(t, i, "%v", names())
	m.acting.cursor = i
	assert.Contains(t, columnText(m, panePreview), "Config opens on it")
	press(m, "enter")
	assert.Contains(t, names(), "retention.backups 10", "each with its value")
	m.acting.cursor = slices.Index(names(), "retention.releases 3")
	assert.Contains(t, columnText(m, panePreview), "Now 3, default")
	press(m, "enter")
	assert.Equal(t, viewConfig, m.nav.view)
	r, _ := m.currentRow(int(viewConfig))
	assert.Equal(t, "retention.releases", r.key, "whatever its list was filtered to")
}

// The names are read as the commands open, wherever they are opened.
func TestTheNamesInConfigAreReadForTheCommands(t *testing.T) {
	m := overviewWith(t, &fakeAct{}, demoStatus())
	drain(m, m.key("ctrl+p"))
	assert.True(t, m.observation(panelKey{"demo", panelConfig}).pending)

	// With all four places taken it waits for one, while the commands are open.
	m = overviewWith(t, &fakeAct{}, demoStatus())
	taken(m)
	drain(m, m.key("ctrl+p"))
	names := m.observation(panelKey{"demo", panelConfig})
	require.False(t, names.pending)
	m.readVisible(false)
	assert.False(t, names.pending)
	clear(m.slots)
	m.readVisible(false)
	assert.True(t, names.pending)
	answer(m, panelConfig, ConsoleConfig{}, nil)
	names.tried = time.Time{}
	m.readVisible(false)
	assert.False(t, names.pending, "once")
}

// taken is every place for a read taken.
func taken(m *consoleModel) {
	for i := range consoleMaxRead {
		m.slots[-1-i] = true
	}
}

// Row 19: Sync is a row of its own, marked where the last fetch found something wrong.
func TestSyncsRow(t *testing.T) {
	fetch := func(r domain.SyncOutcome) *domain.SyncFetch {
		return &domain.SyncFetch{At: at(3 * time.Hour), Result: r}
	}
	m := overviewWith(t, &fakeAct{}, demoStatus())
	m.goRow(overviewList, rowSync)
	assert.Regexp(t, `\?  Sync +not read`, tableLine(t, m, "Sync"))
	for _, tc := range []struct {
		report    ops.SyncStatusReport
		row, says string
	}{
		{ops.SyncStatusReport{Target: "s3://acme", AuthorityKeyID: "A1B2", Interval: "15m0s"}, `·  Sync +off`,
			"off: this machine follows no authority Target s3://acme Key A1B2 Every 15m0s"},
		{ops.SyncStatusReport{Target: "s3://acme", AuthorityKeyID: "A1B2", AllowManager: domain.AllowManagerOff}, `·  Sync +off`, "Morzer off"},
		{ops.SyncStatusReport{AllowManager: domain.AllowManagerOff}, `·  Sync +off`, "Morzer off"},
		{ops.SyncStatusReport{Enabled: true, AllowManager: domain.AllowManagerOn, Manager: &domain.SyncManager{
			Version: "0.32.0", State: domain.ManagerPending, Cause: domain.ManagerLocked, Message: "a backup runs"}},
			`·  Sync +on`, "Update morzer 0.32.0 pending (locked): a backup runs"},
		{ops.SyncStatusReport{Enabled: true}, `·  Sync +on +not fetched yet`, "follows what its authority signs"},
		{ops.SyncStatusReport{Enabled: true, LastFetch: fetch(domain.SyncCurrent), Interval: "15m0s"}, `✓  Sync +on +fetched today 09:31`, "Every 15m0s"},
		{ops.SyncStatusReport{Enabled: true, LastFetch: fetch(domain.SyncAbsent)}, `✓  Sync +on`, "follows what its authority signs"},
		{ops.SyncStatusReport{Enabled: true, LastFetch: fetch(domain.SyncBadSignature), Refused: &domain.SyncDocument{Serial: 4, Message: "another key"}},
			`!  Sync +on +bad-signature, today 09:31`, "the last fetch ended bad-signature"},
	} {
		answer(m, panelSync, tc.report, nil)
		assert.Regexp(t, tc.row, tableLine(t, m, "Sync"))
		assert.Contains(t, previewText(m), tc.says)
	}
	assert.Contains(t, previewText(m), "Refused serial 4: another key")

	m.goRow(overviewList, rowChannel)
	assert.Contains(t, previewText(m), "it follows no channel Checks not read")
	st := demoStatus()
	st.Following = &ops.Following{Channel: "ghcr.io/acme/demo:stable", Polled: true}
	answer(m, panelStatus, st, nil)
	assert.Equal(t, "Follows ghcr.io/acme/demo:stable Checks on, daily", previewText(m), "and no word of sync")
	delete(m.panels, panelKey{"demo", panelStatus})
	assert.NotContains(t, previewText(m), "no channel", "not known, it is not said")
	answer(m, panelStatus, st, nil)
	m.goRow(overviewList, rowSync)
	answer(m, panelSync, ops.SyncStatusReport{Enabled: true}, nil)
	presses(m, "right", "right", "enter")
	answer(m, panelConfig, settingsOf(ops.SettingEntry{Name: "sync.authority"}, ops.SettingEntry{Name: "sync.enabled"}), nil)
	r, _ := m.currentRow(int(viewConfig))
	assert.Equal(t, "sync.enabled", r.key)
	answer(m, panelSync, nil, errors.New("no"))
	press(m, "1")
	assert.Regexp(t, `!  Sync +on +not current`, tableLine(t, m, "Sync"))
}

// On Sync's row r reads it before what is not on the screen, whatever else is asked for.
func TestRReadsSyncOnItsRow(t *testing.T) {
	m := overviewWith(t, &fakeAct{}, demoStatus())
	m.reads.Unset = func(context.Context, string) ([]string, error) { return nil, nil }
	m.goRow(overviewList, rowSync)
	answer(m, panelSync, ops.SyncStatusReport{}, nil)
	clear(m.slots)
	m.key("r")
	assert.True(t, m.observation(panelKey{"demo", panelSync}).pending)
}

// An installation replaced under its name is compared again.
func TestAReplacedInstallationIsComparedAgain(t *testing.T) {
	m := configConsole(t, ConsoleConfig{})
	answer(m, panelDrift, ops.ConfigDiffReport{Targets: 1, ServicesCompared: true}, nil)
	clear(m.slots)
	st := demoStatus()
	st.InstallationID = "inst_new"
	m.readPanel(panelStatus)
	answer(m, panelStatus, st, nil)
	assert.True(t, m.observation(panelKey{"demo", panelDrift}).pending)
	assert.Nil(t, m.observation(panelKey{"demo", panelDrift}).value)

	// With no place for it then, it is compared once there is one.
	m = configConsole(t, ConsoleConfig{})
	answer(m, panelDrift, ops.ConfigDiffReport{Targets: 1, ServicesCompared: true}, nil)
	clear(m.slots)
	m.readPanel(panelStatus)
	taken(m)
	answer(m, panelStatus, st, nil)
	require.False(t, m.observation(panelKey{"demo", panelDrift}).pending)
	clear(m.slots)
	m.readVisible(false)
	assert.True(t, m.observation(panelKey{"demo", panelDrift}).pending)
	assert.NoError(t, m.observation(panelKey{"demo", panelDrift}).err)
}
