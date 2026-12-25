package tty

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/ui/theme"
)

// themedConsole is a console on a dark terminal of profile, started in the
// theme load reads, keeping a theme chosen with save.
func themedConsole(t *testing.T, profile colorprofile.Profile,
	load func() (theme.ConsoleTheme, error), save func(theme.ConsoleTheme) error,
) *consoleModel {
	t.Helper()
	m := newTestConsole(t, 120, 40, nil)
	listed(m, entries("demo"), nil)
	m.dark, m.profile, m.saveTheme = true, profile, save
	m.startTheme(load)
	return m
}

func saved(th theme.ConsoleTheme) func() (theme.ConsoleTheme, error) {
	return func() (theme.ConsoleTheme, error) { return th, nil }
}

// pressTheme presses the button of the theme named on morzer's place, and is the
// save it asks for.
func pressTheme(m *consoleModel, th theme.ConsoleTheme) tea.Cmd {
	m.jumpTo(viewMorzer)
	m.nav.list(int(viewMorzer)).key = themeKey
	for _, b := range m.buttons() {
		if strings.HasPrefix(strings.ToLower(b.label), string(th)) {
			return b.press()
		}
	}
	return nil
}

// pickTheme takes the theme named and lands its save.
func pickTheme(m *consoleModel, th theme.ConsoleTheme) {
	if cmd := pressTheme(m, th); cmd != nil {
		if msg := cmd(); msg != nil {
			m.Update(msg)
		}
	}
}

// flat is the screen as one line, so a note wrapped above the list still reads
// whole.
func flat(m *consoleModel) string {
	var words []string
	for _, line := range strings.Split(shown(m), "\n") {
		words = append(words, strings.Fields(strings.Trim(line, "│ "))...)
	}
	return strings.Join(words, " ")
}

func TestTheConsoleStartsInTheSavedTheme(t *testing.T) {
	m := themedConsole(t, colorprofile.TrueColor, saved(theme.ThemeLight), nil)
	v := m.View()
	require.NotNil(t, v.BackgroundColor)
	assert.Equal(t, m.palette.Ground(), v.BackgroundColor)
	assert.Equal(t, m.palette.TextColor(), v.ForegroundColor)
	assert.False(t, m.palette.Dark, "light on a dark terminal")
	assert.Empty(t, m.notice)

	for name, load := range map[string]func() (theme.ConsoleTheme, error){"none kept": saved(""), "nothing to read it from": nil} {
		m = themedConsole(t, colorprofile.TrueColor, load, nil)
		assert.Equal(t, theme.ThemeDark, m.choice, name)
		assert.Equal(t, m.palette.Ground(), m.View().BackgroundColor, name)
		assert.True(t, m.palette.Dark, name)
		assert.Empty(t, m.notice, name)
	}
}

// Dark nobody chose is not said to be missing on a terminal that cannot paint it: its
// row on morzer's place says it.
func TestTheDefaultThemeIsNotSaidToBeMissing(t *testing.T) {
	for _, profile := range []colorprofile.Profile{colorprofile.ANSI, colorprofile.NoTTY} {
		m := themedConsole(t, profile, saved(""), nil)
		assert.Empty(t, m.notice, profile)
		assert.Nil(t, m.View().BackgroundColor, profile)
		assert.NotContains(t, shown(m), "needs 256 colours", profile)
		m.jumpTo(viewMorzer)
		m.nav.list(int(viewMorzer)).key = themeKey
		assert.Regexp(t, `Theme +dark +needs 256 colours`, columnText(m, paneTable), profile)
		assert.Contains(t, strings.Join(strings.Fields(columnText(m, panePreview)), " "), "the dark theme needs 256 colours; ", profile)
	}
}

func TestASavedThemeTheTerminalCannotPaintIsSaidOnce(t *testing.T) {
	m := themedConsole(t, colorprofile.ANSI, saved(theme.ThemeDark), nil)
	assert.Equal(t, theme.ThemeDark, m.choice)
	assert.Nil(t, m.View().BackgroundColor)
	assert.Contains(t, shown(m), "the dark theme needs 256 colours; this terminal has 16")

	m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	assert.NotContains(t, shown(m), "needs 256 colours")

	m = themedConsole(t, colorprofile.NoTTY, saved(theme.ThemeLight), nil)
	assert.Contains(t, shown(m), "the light theme needs 256 colours; colour is off")
	m.Update(tea.MouseClickMsg{X: 1, Y: 10, Button: tea.MouseLeft})
	assert.Empty(t, m.notice, "a click is the operator's too")
}

func TestASavedThemeThatCannotBeReadStartsInDarkAndSaysWhy(t *testing.T) {
	for _, profile := range []colorprofile.Profile{colorprofile.TrueColor, colorprofile.ANSI} {
		m := themedConsole(t, profile, func() (theme.ConsoleTheme, error) {
			return "", errors.New(`/etc/morzer-console.yaml says theme "drak"`)
		}, nil)
		assert.Equal(t, theme.ThemeDark, m.choice)
		assert.Contains(t, shown(m), `can't read the saved theme: /etc/morzer-console.yaml says theme "drak"`, profile)
	}
}

// The themes are buttons of morzer's place, and the palette's no more (spec 0086
// row 22): one is drawn at once and kept.
func TestMorzersPlaceSwitchesTheThemeAtOnceAndKeepsIt(t *testing.T) {
	var kept []theme.ConsoleTheme
	m := themedConsole(t, colorprofile.TrueColor, nil, func(th theme.ConsoleTheme) error {
		kept = append(kept, th)
		return nil
	})
	m.key("ctrl+p")
	for _, r := range m.paletteRows() {
		assert.NotContains(t, r.name, "heme")
	}
	m.key("esc")

	pickTheme(m, theme.ThemeDark)
	assert.Equal(t, []string{"Dark, in use", "Light"}, buttonsOf(m))
	assert.Equal(t, theme.ThemeDark, m.choice)
	assert.True(t, m.palette.Painted)
	assert.Equal(t, m.palette.Ground(), m.View().BackgroundColor, "applied at once")
	assert.Equal(t, []theme.ConsoleTheme{theme.ThemeDark}, kept)
	assert.Contains(t, flat(m), "theme: dark, kept for the next run")

	pickTheme(m, theme.ThemeLight)
	assert.False(t, m.palette.Dark)
	assert.Equal(t, m.palette.Ground(), m.View().BackgroundColor)
	assert.Equal(t, []theme.ConsoleTheme{theme.ThemeDark, theme.ThemeLight}, kept)
}

func TestAThemeThatCannotBeKeptHoldsForTheSession(t *testing.T) {
	m := themedConsole(t, colorprofile.TrueColor, nil, func(theme.ConsoleTheme) error {
		return errors.New("this user cannot write /etc/morzer-console.yaml")
	})
	pickTheme(m, theme.ThemeLight)
	assert.Equal(t, theme.ThemeLight, m.choice)
	assert.True(t, m.palette.Painted)
	assert.Contains(t, flat(m), "theme: light for this session only: this user cannot write /etc/morzer-console.yaml")

	// Nowhere to keep it at all.
	m = themedConsole(t, colorprofile.TrueColor, nil, nil)
	pickTheme(m, theme.ThemeDark)
	assert.True(t, m.palette.Painted)
	assert.Contains(t, flat(m), "theme: dark for this session only")
}

func TestAThemeTheTerminalCannotPaintIsKeptAndSaidSo(t *testing.T) {
	var kept []theme.ConsoleTheme
	m := themedConsole(t, colorprofile.ANSI, nil, func(th theme.ConsoleTheme) error {
		kept = append(kept, th)
		return nil
	})
	pickTheme(m, theme.ThemeDark)
	assert.Equal(t, theme.ThemeDark, m.choice)
	assert.False(t, m.palette.Painted)
	assert.Nil(t, m.View().BackgroundColor)
	assert.Equal(t, []theme.ConsoleTheme{theme.ThemeDark}, kept, "kept for a terminal that can")
	assert.Contains(t, m.outcome, "theme: dark, kept for the next run; the dark theme needs 256 colours; this terminal has 16")
	assert.Contains(t, flat(m), "theme: dark, kept for the next run")
}

// A theme is drawn at once and saved off the update loop; of saves run out
// of turn, the last choice is the one kept.
func TestAThemeIsSavedOffTheUpdateLoopAndTheLastChoiceKept(t *testing.T) {
	var kept []theme.ConsoleTheme
	m := themedConsole(t, colorprofile.TrueColor, nil, func(th theme.ConsoleTheme) error {
		kept = append(kept, th)
		return nil
	})
	choose := func(th theme.ConsoleTheme) tea.Cmd { return pressTheme(m, th) }
	dark := choose(theme.ThemeDark)
	require.NotNil(t, dark, "the save is a command")
	assert.Empty(t, kept, "nothing written in Update")
	assert.True(t, m.palette.Painted, "drawn at once")
	light := choose(theme.ThemeLight)
	m.Update(light())
	assert.Nil(t, dark(), "a choice made since keeps its own")
	assert.Equal(t, []theme.ConsoleTheme{theme.ThemeLight}, kept)
	assert.Contains(t, flat(m), "theme: light, kept for the next run")
}

// A save that lands late says what came of it only while its choice is still what
// is said: a copy since keeps its own.
func TestALateSaveLeavesNewerFeedbackAlone(t *testing.T) {
	m := themedConsole(t, colorprofile.TrueColor, nil, func(theme.ConsoleTheme) error { return nil })
	choose := func(th theme.ConsoleTheme) tea.Cmd { return pressTheme(m, th) }
	save := choose(theme.ThemeDark)
	m.copyLine("morzer status")
	m.Update(save())
	assert.Contains(t, flat(m), "copied: morzer status")
	assert.NotContains(t, flat(m), "theme: dark, kept")
}

// Bubble Tea does not wait for a command when it ends: the last choice is
// kept on the way out if its save had not run, and once if it had.
func TestTheLastChoiceIsKeptWhenTheConsoleEndsBeforeItsSave(t *testing.T) {
	var kept []theme.ConsoleTheme
	m := themedConsole(t, colorprofile.TrueColor, nil, func(th theme.ConsoleTheme) error {
		kept = append(kept, th)
		return nil
	})
	m.flushChoices()
	assert.Empty(t, kept, "nothing chosen, nothing written")

	save := pressTheme(m, theme.ThemeDark)
	m.flushChoices()
	assert.Equal(t, []theme.ConsoleTheme{theme.ThemeDark}, kept, "kept on the way out")
	assert.Nil(t, save(), "and not again by the command, if it runs")
	m.flushChoices()
	assert.Len(t, kept, 1)
}

// What is said of a choice is of the terminal as it is now: a truecolor reply that
// lifts the sixteen-colour fallback lifts it from there too.
func TestATruecolorReplyLiftsTheFallbackFromWhatIsSaid(t *testing.T) {
	m := themedConsole(t, colorprofile.ANSI, nil, func(theme.ConsoleTheme) error { return nil })
	pickTheme(m, theme.ThemeDark)
	require.Contains(t, flat(m), "needs 256 colours")
	m.Update(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	assert.NotContains(t, flat(m), "needs 256 colours")
	assert.Contains(t, flat(m), "theme: dark, kept for the next run")
	assert.True(t, m.outcomeOK)
}

func TestATruecolorReplyRepaintsTheConsole(t *testing.T) {
	m := themedConsole(t, colorprofile.ANSI256, saved(theme.ThemeDark), nil)
	before := m.View().BackgroundColor
	m.Update(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	assert.Equal(t, colorprofile.TrueColor, m.profile)
	assert.NotEqual(t, before, m.View().BackgroundColor)
	assert.Equal(t, theme.NewConsole(theme.ThemeDark, true, true, colorprofile.TrueColor).Ground(), m.View().BackgroundColor)

	m.Update(tea.ColorProfileMsg{Profile: colorprofile.ANSI})
	assert.Equal(t, colorprofile.TrueColor, m.profile, "never down")
}

func TestATruecolorReplyLiftsASixteenColourFallback(t *testing.T) {
	m := themedConsole(t, colorprofile.ANSI, saved(theme.ThemeDark), nil)
	require.NotEmpty(t, m.notice)
	m.Update(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	assert.True(t, m.palette.Painted)
	assert.Empty(t, m.notice)
}

func TestColourOffIsNeverUpgraded(t *testing.T) {
	m := themedConsole(t, colorprofile.NoTTY, saved(theme.ThemeDark), nil)
	m.Update(tea.ColorProfileMsg{Profile: colorprofile.TrueColor})
	assert.Equal(t, colorprofile.NoTTY, m.profile)
	assert.False(t, m.palette.Colour)
}

func TestTheConsoleAsksTheTerminalForTruecolorBelowIt(t *testing.T) {
	asked := func(p colorprofile.Profile) []string {
		m := themedConsole(t, p, nil, nil)
		cmd := m.askTruecolor()
		if cmd == nil {
			return nil
		}
		batch, ok := cmd().(tea.BatchMsg)
		require.True(t, ok)
		var out []string
		for _, c := range batch {
			out = append(out, fmt.Sprint(c()))
		}
		return out
	}
	assert.Equal(t, []string{"RGB", "Tc"}, asked(colorprofile.ANSI256))
	assert.Equal(t, []string{"RGB", "Tc"}, asked(colorprofile.ANSI))
	assert.Nil(t, asked(colorprofile.TrueColor))
	assert.Nil(t, asked(colorprofile.NoTTY), "colour off asks nothing")
}

// ctrl+p opens on the first command.
func TestThePaletteOpensOnTheFirstCommand(t *testing.T) {
	m := actingConsole(t, &fakeAct{actions: []ConsoleAction{backup}})
	press(m, "ctrl+p")
	rows := m.paletteShown()
	require.Less(t, m.acting.cursor, len(rows))
	assert.Equal(t, "Back up now", rows[m.acting.cursor].name)
}

// Bubble Tea upgrades only on a bare RGB or Tc; a terminal that answers RGB
// with its bits, as xterm does, is upgraded by the console, which tells the
// program so its renderer draws the colours too.
func TestATruecolorAnswerWithItsBitsCounts(t *testing.T) {
	for _, content := range []string{"RGB=8/8/8", "RGB", "Tc"} {
		m := themedConsole(t, colorprofile.ANSI256, saved(theme.ThemeDark), nil)
		_, cmd := m.Update(tea.CapabilityMsg{Content: content})
		require.NotNil(t, cmd, content)
		msg := cmd()
		assert.Equal(t, tea.ColorProfileMsg{Profile: colorprofile.TrueColor}, msg, content)
		m.Update(msg)
		assert.Equal(t, theme.NewConsole(theme.ThemeDark, true, true, colorprofile.TrueColor).Ground(), m.View().BackgroundColor, content)
	}
	m := themedConsole(t, colorprofile.ANSI256, nil, nil)
	_, cmd := m.Update(tea.CapabilityMsg{Content: "Ms=\\E]52;%p1%s;%p2%s\\007"})
	assert.Nil(t, cmd, "another capability")
	m = themedConsole(t, colorprofile.NoTTY, nil, nil)
	_, cmd = m.Update(tea.CapabilityMsg{Content: "RGB=8/8/8"})
	assert.Nil(t, cmd, "colour off stays off")
	m = themedConsole(t, colorprofile.TrueColor, nil, nil)
	_, cmd = m.Update(tea.CapabilityMsg{Content: "Tc"})
	assert.Nil(t, cmd, "already there")
}
