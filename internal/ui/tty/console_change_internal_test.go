package tty

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// A value changed in its row, its review and its run (spec 0087 rows 20 to 26).

// reviewedChanges keeps what m's CLI is asked to review.
func reviewedChanges(m *consoleModel) *[]ConfigChange {
	var asked []ConfigChange
	review := m.act.Review
	m.act.Review = func(ctx context.Context, product string, a ConsoleAction) (ConsoleReview, error) {
		asked = append(asked, *a.Change)
		return review(ctx, product, a)
	}
	return &asked
}

// rowWords is the list in one line, without the mark down an open row's side.
func rowWords(m *consoleModel) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(columnText(m, paneTable), "▌", " ")), " ")
}

// Row 20: Enter opens a value where it stands, its rows moved down and still there, the
// places as bars and nothing to press beside it; Esc closes it and changes nothing.
func TestAValueOpensInItsRow(t *testing.T) {
	m := goldenChange(t, "http_port")
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 40})
	list := columnText(m, paneTable)
	assert.Regexp(t, `http_port +\[8080 +\] +now 8080`, list, "the value there is, to be changed")
	assert.Contains(t, list, "a port, 1 to 65535")
	assert.Contains(t, list, "[› Review  enter]  [  Cancel    esc]")
	assert.Less(t, lineIndex(t, list, "Review"), lineIndex(t, list, "motto"), "the next row is under it")
	assert.Contains(t, typing(m), "8080▏")
	assert.NotContains(t, shown(m), "Overview", "the places are bars")
	assert.Empty(t, m.drawDetail(m.layout().detail).spans)
	assert.Contains(t, previewText(m), "Nothing changes until you have seen the plan.")
	assertFits(t, m)
	for _, k := range []string{"7", "q", "?"} {
		send(m, tea.KeyPressMsg{Code: rune(k[0]), Text: k})
	}
	assert.Contains(t, typing(m), "80807q?▏", "every letter is typed")
	send(m, esc)
	assert.Equal(t, sceneNone, m.scene())
	assert.Regexp(t, `http_port +8080 +set here`, tableLine(t, m, "http_port"))
	assert.Equal(t, []string{"Change  e", "Reset to 80  x", "Copy value  y"}, buttonsOf(m))
	press(m, "e")
	assert.Equal(t, sceneValue, m.scene(), "as its button's key does")
	m.goTo(place{product: "demo", view: viewOverview})
	press(m, "7")
	assert.Equal(t, sceneNone, m.scene(), "it does not wait elsewhere")
}

// The block is on the screen whole, whichever row it is of and however short the list.
func TestAnOpenRowIsOnTheScreenWhole(t *testing.T) {
	for _, size := range [][2]int{{170, 27}, {120, 40}, {120, 24}, {110, 20}, {80, 24}, {60, 16}} {
		for _, key := range []string{"exit_country", "tracing", "installation.profile", "update.check", "sync.enabled", "fleet.interval"} {
			m := goldenConfig(t)
			m.act = changing(t)
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m.goRow(int(viewConfig), key)
			m.key("enter")
			require.Equal(t, sceneValue, m.scene())
			list := columnText(m, paneTable)
			b, top, ok := m.blockAt(m.layout().list)
			require.True(t, ok)
			assert.Contains(t, strings.Split(shown(m), "\n")[top], key[:6], "%v %s", size, key)
			for _, btn := range m.buttons() {
				assert.Contains(t, list, strings.TrimSpace(btn.label), "%v %s", size, key)
			}
			assert.LessOrEqual(t, top+len(b.lines), m.layout().list.y+m.layout().list.h, "%v %s", size, key)
			assertFits(t, m)
		}
	}
}

// Row 21: a value of a fixed set is chosen on a button each, the light on the first that
// is not in use; the one in use closes the row.
func TestAChoiceIsAButtonEach(t *testing.T) {
	m := goldenChange(t, "exit_country")
	asked := reviewedChanges(m)
	assert.Equal(t, []string{"de, in use", "nl", "se"}, buttonsOf(m))
	assert.Equal(t, "nl enter", litOff(m)[0].text)
	press(m, "right")
	land(m, m.key("enter"))
	assert.Equal(t, []ConfigChange{{Name: "exit_country", Value: "se", Old: "de", Type: domain.ParamEnum}}, *asked)
	require.Equal(t, sceneReview, m.scene())
	press(m, "esc")
	require.Equal(t, sceneValue, m.scene(), "cancelled, the row is as it was")
	presses(m, "left", "left")
	assert.Equal(t, "de, in use enter", litOff(m)[0].text)
	press(m, "enter")
	assert.Equal(t, sceneNone, m.scene())
	assert.Len(t, *asked, 1, "what is in use is not set again")

	m.goRow(int(viewConfig), "tracing")
	m.key("enter")
	assert.Equal(t, []string{"Off, in use", "On"}, buttonsOf(m))
	b, top, _ := m.blockAt(m.layout().list)
	land(m, m.click(tea.Mouse{X: m.layout().list.x + b.spans[1][1] + 1, Y: top + b.spans[1][0], Button: tea.MouseLeft}))
	assert.Equal(t, "true", (*asked)[1].Value, "a click presses it")
}

// Rows 24 and 26: what is typed is reviewed by its own dry run, which says what it
// changes from and to, how to undo it and what it restarts, and runs as reviewed.
func TestAChangeIsReviewedThenRun(t *testing.T) {
	m := goldenChange(t, "http_port")
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 40})
	var ran []ConsoleReview
	dir := t.TempDir()
	m.act.Run = func(_ context.Context, _ string, r ConsoleReview) (ConsoleRun, error) {
		ran = append(ran, r)
		return ConsoleRun{Stream: filepath.Join(dir, "stream"), Result: filepath.Join(dir, "result"), Wait: func() error { return nil }}, nil
	}
	m.nav.edit.input.SetValue("8443")
	land(m, m.key("enter"))
	require.Equal(t, sceneReview, m.scene())
	says := columnText(m, panePreview)
	assert.Contains(t, says, "Change http_port")
	assert.Contains(t, says, "8080 → 8443")
	assert.Regexp(t, `Restarts +web`, says)
	assert.Regexp(t, `Undo +set it back to 8080`, says)
	assert.Contains(t, says, "$ morzer --product=demo config set -- http_port=8443")
	assert.Contains(t, columnText(m, paneTable), "re-create web")
	assert.Equal(t, "Change now enter", litOff(m)[0].text)
	land(m, m.key("y"))
	require.Len(t, ran, 1)
	assert.Equal(t, []string{"config", "set", "--", "http_port=8443"}, ran[0].Action.Args)
	require.Equal(t, viewRun, m.nav.view)
	assert.Regexp(t, `Change `, columnText(m, paneRail), "a place of its own name, beside Config")
	ended(t, m, `{"ok":true}`, nil)
	assert.Contains(t, columnText(m, panePreview), "Changed http_port")
	assert.NotContains(t, buttonsOf(m), "Roll back to 1.1.0  z", "which would not undo it")
	press(m, "esc")
	assert.Equal(t, viewConfig, m.nav.view)
	assert.Equal(t, sceneNone, m.scene())
	r, _ := m.currentRow(int(viewConfig))
	assert.Equal(t, "http_port", r.key, "back on its row")
}

// A setting's dry run has no steps: the list says no service is touched.
func TestASettingsReviewTouchesNoService(t *testing.T) {
	m := goldenChange(t, "update.check")
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 40})
	land(m, m.key("enter"))
	require.Equal(t, sceneReview, m.scene())
	assert.Contains(t, columnText(m, paneTable), "No service is touched.")
	assert.Contains(t, columnText(m, panePreview), "on → off")
	assert.NotContains(t, columnText(m, panePreview), "Restarts")
}

// A value its dry run refuses is mended in its row, where why is said until it is typed
// over.
func TestARefusedValueIsMendedInItsRow(t *testing.T) {
	m := goldenChange(t, "http_port")
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 40})
	typed(m, "0")
	cmd := m.key("enter")
	assert.Equal(t, sceneValue, m.scene(), "the row stays while it is read")
	assert.Contains(t, columnText(m, paneTable), "reading what it would do")
	assert.Empty(t, litOff(m), "with nothing to press meanwhile")
	typed(m, "9")
	land(m, cmd)
	require.Equal(t, sceneValue, m.scene())
	list := rowWords(m)
	assert.Contains(t, list, "[80800 ]", "what was typed, and nothing of what was typed since")
	assert.Contains(t, list, "✗ 80800 is not a port, 1 to 65535")
	send(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	typed(m, "1")
	assert.NotContains(t, columnText(m, paneTable), "is not")

	m.act.Review = func(context.Context, string, ConsoleAction) (ConsoleReview, error) {
		return ConsoleReview{Plan: "error: fleet.interval and fleet.schedule are both set\nhint:  unset one first\n"}, nil
	}
	land(m, m.key("enter"))
	assert.Contains(t, rowWords(m), "✗ fleet.interval and fleet.schedule are both set. unset one first")
	m.act.Review = func(context.Context, string, ConsoleAction) (ConsoleReview, error) {
		return ConsoleReview{}, &domain.Error{Message: "the lock is held", Hint: "wait for it"}
	}
	land(m, m.key("enter"))
	assert.Contains(t, rowWords(m), "✗ the lock is held. Wait for it")
	cmd = m.key("enter")
	press(m, "esc")
	assert.Nil(t, m.acting, "esc stops the reading")
	assert.Equal(t, sceneValue, m.scene())
	land(m, cmd)
	assert.Nil(t, m.acting, "and what it answers late is dropped")
}

// Reset returns a value to what it is where it is not set here, and is offered only for
// one that is.
func TestAResetIsReviewed(t *testing.T) {
	m := goldenConfig(t)
	m.act = changing(t)
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 40})
	asked := reviewedChanges(m)
	on := func(key string) []string { m.goRow(int(viewConfig), key); return buttonsOf(m) }
	assert.Equal(t, []string{"Change  e", "Copy value  y"}, on("exit_country"))
	assert.Contains(t, stripped(m.hints()), "enter change it")
	on(rowFiles)
	assert.Contains(t, stripped(m.hints()), "enter buttons")
	assert.Equal(t, []string{"Change  e", "Copy name  y"}, on("motto"))
	assert.Equal(t, []string{"Change  e", "Unset  x", "Copy value  y"}, on("retention.backups"), "what it is then is not known")
	assert.Equal(t, []string{"Change  e", "Reset to off  x", "Copy value  y"}, on("update.check"))
	land(m, m.key("x"))
	assert.Equal(t, []ConfigChange{{Name: "update.check", Unset: true, Old: "true", Type: domain.ParamBool}}, *asked)
	says := columnText(m, panePreview)
	assert.Contains(t, says, "Reset update.check")
	assert.Contains(t, says, "on → off")
	assert.Equal(t, "Reset now enter", litOff(m)[0].text)
	press(m, "esc")
	assert.Equal(t, sceneNone, m.scene(), "no row was open")

	long := strings.Repeat("a", 17)
	answer(m, panelConfig, ConsoleConfig{Parameters: ops.ConfigReport{Parameters: []ops.ConfigEntry{
		{Name: "motto", Type: domain.ParamString, Value: "b", Default: &long, Source: "installation"}}}}, nil)
	assert.Equal(t, []string{"Change  e", "Reset to default  x", "Copy value  y"}, on("motto"), "a long one is beside it already")
}

// Row 25: what decides whom this machine trusts is said and copied, and never typed.
func TestWhatDecidesTrustIsOnlyCopied(t *testing.T) {
	c := settingsOf(ops.SettingEntry{Name: "release.require_signature", Type: domain.ParamBool, Value: "true", Set: true, Trust: true},
		ops.SettingEntry{Name: "sync.authority", Type: domain.ParamString, Trust: true})
	c.Command = "sudo morzer --product=demo config"
	m := configConsole(t, c)
	m.act = changing(t)
	for key, line := range map[string]string{"sync.authority": "sudo morzer --product=demo config set sync.authority=<keys>",
		"release.require_signature": "sudo morzer --product=demo config set release.require_signature=false"} {
		m.goRow(int(viewConfig), key)
		assert.Contains(t, previewText(m), "you set it in a shell: $ "+line)
		assert.Equal(t, "Copy command  y", buttonsOf(m)[0])
		assert.NotContains(t, strings.Join(buttonsOf(m), " "), "Change")
		assert.NotContains(t, strings.Join(buttonsOf(m), " "), "Reset")
		assert.Equal(t, tea.SetClipboard(line)(), m.key("y")())
		m.key("e")
		m.key("x")
		assert.Equal(t, sceneNone, m.scene())
		press(m, "enter")
		assert.Equal(t, sceneNone, m.scene())
		assert.Equal(t, panePreview, m.focused(), "Enter goes to its buttons")
		press(m, "esc")
	}
}

// A console that only observes opens no value; and what is only recorded, or has many
// lines, is not opened either.
func TestWhatTheConsoleDoesNotChange(t *testing.T) {
	m := goldenConfig(t)
	m.act = ConsoleAct{}
	m.goRow(int(viewConfig), "http_port")
	assert.Equal(t, []string{"Copy value  y"}, buttonsOf(m))
	press(m, "enter")
	assert.Equal(t, sceneNone, m.scene())

	c := ConsoleConfig{Parameters: ops.ConfigReport{Release: "1.2.0", Stale: []string{"old"},
		Pending: &ops.ConfigPending{Release: "1.3.0", Parameters: []ops.ConfigPendingValue{{Name: "p", Value: "1"}}}}}
	answer(m, panelConfig, c, nil)
	m.act = changing(t)
	for _, key := range []string{prefixStale + "old", prefixWaits + "p"} {
		m.goRow(int(viewConfig), key)
		assert.NotContains(t, strings.Join(buttonsOf(m), " "), "Change", key)
		assert.Len(t, buttonsOf(m), 1, "%s: to copy, not to reset: %v", key, buttonsOf(m))
	}
}

// A value that goes while it is open closes its row, and one that a run holds opens none.
func TestAnOpenValueThatGoesIsClosed(t *testing.T) {
	m := goldenChange(t, "http_port")
	answer(m, panelConfig, settingsOf(ops.SettingEntry{Name: "update.check"}), nil)
	assert.Equal(t, sceneNone, m.scene())
	assert.NotPanics(t, func() { shown(m); m.key("enter") })

	m, _ = runningConsole(t, backupPlan)
	m.jumpTo(viewConfig)
	answer(m, panelConfig, settingsOf(ops.SettingEntry{Name: "update.check", Type: domain.ParamBool, Value: "true"}), nil)
	m.goRow(int(viewConfig), "update.check")
	press(m, "enter")
	assert.Equal(t, sceneNone, m.scene())
	assert.Contains(t, m.outcome, oneAtATime)
}

// The block is on the selected ground, its field on the places', in both themes.
func TestAnOpenRowsGrounds(t *testing.T) {
	for _, dark := range []bool{true, false} {
		m := goldenChange(t, "http_port")
		m.palette = theme.NewConsoleOn(true, dark, colorprofile.TrueColor)
		b, _, ok := m.blockAt(m.layout().list)
		require.True(t, ok)
		on := strings.TrimSuffix(paint("", m.palette.Selected()), "\x1b[m")
		for _, l := range b.lines {
			assert.True(t, strings.HasPrefix(l, on))
		}
		assert.Contains(t, b.lines[0], strings.TrimSuffix(paint("", m.palette.Field()), "\x1b[m")+" ")
		cancel, _, _ := strings.Cut(m.palette.PressOn("x"), "x")
		assert.Contains(t, strings.Join(b.lines, ""), cancel+"Cancel", "dark %t", dark)
	}
}

// What a refusal of the CLI's own says is said whole.
func TestARefusalOfTheCLIIsSaid(t *testing.T) {
	m := goldenChange(t, "http_port")
	m.act.Review = func(context.Context, string, ConsoleAction) (ConsoleReview, error) {
		return ConsoleReview{}, errors.New("not run: http_port is not declared")
	}
	typed(m, "1")
	land(m, m.key("enter"))
	assert.Contains(t, rowWords(m), "✗ not run: http_port is not declared")
}

// What is there already, set here, is not set again: the row closes.
func TestAnUnchangedValueIsNotReviewed(t *testing.T) {
	m := goldenChange(t, "http_port")
	asked := reviewedChanges(m)
	land(m, m.key("enter"))
	assert.Empty(t, *asked)
	assert.Equal(t, sceneNone, m.scene())

	m = goldenChange(t, "retention.releases")
	asked = reviewedChanges(m)
	land(m, m.key("enter"))
	assert.Equal(t, "3", (*asked)[0].Value, "its default, set here so that it stays")
}

// The profile is chosen of the selections the release accepts, none among them, and where
// they are too many it is typed, with the names said.
func TestTheProfileIsChosen(t *testing.T) {
	open := func(e ops.SettingEntry) *consoleModel {
		e.Name = "installation.profile"
		m := configConsole(t, ConsoleConfig{Settings: ops.SettingsReport{Settings: []ops.SettingEntry{e}}})
		m.act = changing(t)
		m.goRow(int(viewConfig), e.Name)
		return m
	}
	m := open(ops.SettingEntry{Type: domain.ParamEnum, Values: []string{"", "tun", "xdns", "tun,xdns"}})
	assert.Contains(t, previewText(m), "Takes one of none; tun; xdns; tun,xdns")
	m.key("enter")
	asked := reviewedChanges(m)
	assert.Equal(t, []string{"none, in use", "tun", "xdns", "tun,xdns"}, buttonsOf(m))
	presses(m, "right", "right")
	land(m, m.key("enter"))
	assert.Equal(t, []ConfigChange{{Name: "installation.profile", Value: "tun,xdns", Type: domain.ParamEnum}}, *asked)

	m = open(ops.SettingEntry{Type: domain.ParamEnum, Value: "tun", Set: true, Values: []string{"", "tun"}})
	m.key("enter")
	asked = reviewedChanges(m)
	assert.Equal(t, []string{"none", "tun, in use"}, buttonsOf(m))
	land(m, m.key("enter"))
	assert.Equal(t, []ConfigChange{{Name: "installation.profile", Old: "tun", Type: domain.ParamEnum}}, *asked)

	m = open(ops.SettingEntry{Type: domain.ParamString, Values: []string{"a", "b"}})
	assert.Contains(t, previewText(m), "Takes any of a, b, with commas between them")
	m.key("enter")
	assert.Equal(t, []string{"Review  enter", "Cancel  esc"}, buttonsOf(m))
	assert.Contains(t, columnText(m, paneTable), "any of a, b, with commas between them")
}

// A block longer than the list shows the line its light is on, and what does not fit
// beside it is scrolled with PgDn and the wheel.
func TestAnOpenRowFollowsItsLight(t *testing.T) {
	c := ConsoleConfig{Parameters: ops.ConfigReport{Parameters: []ops.ConfigEntry{{Name: "region", Type: domain.ParamEnum, Source: "release",
		Description: strings.Repeat("where it is served from ", 30)}}}}
	for i := range 14 {
		c.Parameters.Parameters[0].Values = append(c.Parameters.Parameters[0].Values, fmt.Sprintf("region-no-%02d", i))
	}
	m := configConsole(t, c)
	m.act = changing(t)
	m.goRow(int(viewConfig), "region")
	m.key("enter")
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 16})
	assert.Regexp(t, `▌ +region +—`, columnText(m, paneTable), "its first line, while the light is near it")
	assert.Regexp(t, `where it is served from \S.*\n▌ +\S.*…`, columnText(m, paneTable), "two lines of what it is for, which its detail has whole")
	for i := range 14 {
		assert.Contains(t, litOff(m)[0].text, fmt.Sprintf("no-%02d", i), shown(m))
		assertFits(t, m)
		m.key("right")
	}
	assert.Contains(t, litOff(m)[0].text, "no-00", "round to the first")

	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	assert.Contains(t, stripped(m.hints()), "PgDn scroll the detail")
	require.Zero(t, m.nav.preview)
	m.key("pgdown")
	assert.Equal(t, 1, m.nav.preview)
	d := m.layout().detail
	wheel(m, d.x+2, d.y+2, tea.MouseWheelDown)
	assert.Equal(t, 4, m.nav.preview)
	offset := m.nav.list(int(viewConfig)).offset
	wheel(m, m.layout().list.x+2, m.layout().list.y+4, tea.MouseWheelDown)
	assert.Equal(t, offset, m.nav.list(int(viewConfig)).offset, "the list stays under what is asked")
	m.key("pgup")
	assert.Equal(t, 3, m.nav.preview)
}

// A value that can have many lines is an editor's, though it has one now, and so is one
// that has many.
func TestAValueOfManyLinesOpensNoRow(t *testing.T) {
	m := configConsole(t, ConsoleConfig{Parameters: ops.ConfigReport{Parameters: []ops.ConfigEntry{
		{Name: "rules", Type: domain.ParamText, Value: "one", Source: "installation"},
		{Name: "words", Type: domain.ParamString, Value: "a\nb", Source: "installation"}}}})
	m.act = changing(t)
	for _, key := range []string{"rules", "words"} {
		m.goRow(int(viewConfig), key)
		assert.Equal(t, []string{"Unset  x", "Copy value  y"}, buttonsOf(m), key)
	}
	m.goRow(int(viewConfig), "rules")
	assert.Contains(t, previewText(m), "`morzer config edit rules` changes it")
}

// A value open is of its installation: another's is not opened by its going.
func TestAnOpenValueIsOfItsInstallation(t *testing.T) {
	m := goldenChange(t, "http_port")
	values := m.peek(panelKey{"demo", panelConfig}).value
	m.selectProduct("wiki")
	answer(m, panelConfig, values, nil)
	assert.Equal(t, viewConfig, m.nav.view)
	assert.Equal(t, sceneNone, m.scene())
}

// A list a filter emptied has no row to follow: the wheel over it scrolls nothing, and
// it does not end the console.
func TestTheWheelOverAnEmptiedListScrollsNothing(t *testing.T) {
	m := goldenConfig(t)
	presses(m, "/", "z", "z", "z", "enter")
	require.Empty(t, m.listRows(int(viewConfig)))
	r := m.layout().list
	assert.NotPanics(t, func() { wheel(m, r.x+2, r.y+4, tea.MouseWheelDown); shown(m) })
}

// A click lands on what is drawn: a choice past the list's end is not pressed through
// the detail under it, nor through the line that says how many more there are.
func TestAClickPressesNoHiddenChoice(t *testing.T) {
	c := ConsoleConfig{Parameters: ops.ConfigReport{Parameters: []ops.ConfigEntry{{Name: "region", Type: domain.ParamEnum, Source: "release"}}}}
	for i := range 40 {
		c.Parameters.Parameters[0].Values = append(c.Parameters.Parameters[0].Values, fmt.Sprintf("region-no-%02d", i))
	}
	m := configConsole(t, c)
	m.act = changing(t)
	asked := reviewedChanges(m)
	m.goRow(int(viewConfig), "region")
	m.key("enter")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	r := m.layout().list
	b, first, ok := m.blockAt(r)
	require.True(t, ok)
	screen := strings.Split(shown(m), "\n")
	hidden, drawn := 0, 0
	for i, s := range b.spans {
		y := first + s[0]
		if y >= m.height {
			break
		}
		seen := strings.Contains(screen[y], fmt.Sprintf("no-%02d", i))
		m.nav.edit.button = 0
		land(m, m.click(tea.Mouse{X: r.x + s[1] + 1, Y: y, Button: tea.MouseLeft}))
		if seen {
			drawn++
		} else {
			hidden++
		}
		assert.Len(t, *asked, drawn, "%d at %d: %s", i, y, screen[y])
		m.closeAct()
		m.nav.edit.button = 0
	}
	assert.NotZero(t, hidden)
	assert.NotZero(t, drawn)
}

// A draft is of the installation it was typed for, not of another made under its name.
func TestADraftGoesWithItsInstallation(t *testing.T) {
	m := goldenChange(t, "http_port")
	values := m.peek(panelKey{"demo", panelConfig}).value
	typed(m, "9")
	st := demoStatus()
	st.InstallationID = "inst_new"
	clear(m.slots)
	m.readPanel(panelStatus)
	answer(m, panelStatus, st, nil)
	answer(m, panelConfig, values, nil)
	assert.Equal(t, sceneNone, m.scene())
	assert.Nil(t, m.nav.edit)
}
