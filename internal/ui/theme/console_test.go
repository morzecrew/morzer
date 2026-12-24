package theme

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// luminance is WCAG 2's relative luminance of a #RRGGBB colour.
func luminance(t *testing.T, hex string) float64 {
	t.Helper()
	require.Len(t, hex, 7)
	var l float64
	for i, weight := range []float64{0.2126, 0.7152, 0.0722} {
		v, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		require.NoError(t, err)
		c := float64(v) / 255
		if c <= 0.04045 {
			c /= 12.92
		} else {
			c = math.Pow((c+0.055)/1.055, 2.4)
		}
		l += weight * c
	}
	return l
}

func contrast(t *testing.T, a, b string) float64 {
	t.Helper()
	la, lb := luminance(t, a), luminance(t, b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

func TestEveryRoleThatCarriesTextMeetsItsContrastOnTheGround(t *testing.T) {
	// T11: body text meets 4.5:1 on the ground in both variants. Faint is
	// the one role under it, which is why it never carries text a reader
	// needs (§5.7).
	for name, values := range map[string]map[ConsoleRole]string{"dark": ConsoleDark, "light": ConsoleLight} {
		ground := values[RoleGround]
		for _, role := range []ConsoleRole{RoleText, RoleSecondary, RoleAccent, RoleOK, RoleWarn, RoleFail} {
			assert.GreaterOrEqual(t, contrast(t, values[role], ground), 4.5, "%s %s", name, role)
		}
		for _, role := range []ConsoleRole{RoleButton, RoleOver} {
			assert.GreaterOrEqual(t, contrast(t, values[RoleText], values[role]), 4.5, "%s text on %s", name, role)
		}
		assert.Less(t, contrast(t, values[RoleFaint], ground), 4.5,
			"%s faint meets 4.5:1: §5.7 then lets it carry text", name)
	}
}

func TestTheConsoleSymbolsTellEveryStateApart(t *testing.T) {
	for _, set := range []ConsoleSymbols{UnicodeConsoleSymbols, ASCIIConsoleSymbols} {
		seen := map[string]string{}
		for name, symbol := range map[string]string{
			"OK": set.OK, "Fail": set.Fail, "Active": set.Active, "Pending": set.Pending,
			"Skipped": set.Skipped, "Warn": set.Warn, "Compensated": set.Compensated,
			"Update": set.Update, "Up": set.Up,
		} {
			assert.Equal(t, 1, ansi.StringWidth(symbol), "%s is one cell", name)
			if other, clash := seen[symbol]; clash {
				t.Errorf("%s and %s share the symbol %q", name, other, symbol)
			}
			seen[symbol] = name
		}
	}
	// Not running and pending share `·` and `.` as §5.7 draws them: both
	// say nothing is happening.
	assert.Equal(t, ASCIIConsoleSymbols.Pending, ASCIIConsoleSymbols.Down)
}

func TestTheBrandIsTheMarkAndTheNameOrTheNameAlone(t *testing.T) {
	assert.Equal(t, "▬ ▬ morzer", newConsole(false, true, true, colorprofile.NoTTY).Brand())
	assert.Equal(t, "morzer", newConsole(false, false, true, colorprofile.NoTTY).Brand(),
		"under ASCII `- -` would read as a flag")

	coloured := newConsole(true, true, true, colorprofile.TrueColor).Brand()
	assert.Equal(t, "▬ ▬ morzer", ansi.Strip(coloured))
	assert.NotEqual(t, "▬ ▬ morzer", coloured)
}

func TestWithoutColourTheConsoleDrawsNoColour(t *testing.T) {
	c := newConsole(false, true, true, colorprofile.NoTTY)
	for _, s := range []string{c.Text("a"), c.Accent("a"), c.Fail("a"), c.Faint("a"), c.Border("a"), c.Bold("a")} {
		assert.Equal(t, "a", s)
	}
	assert.Nil(t, c.Ground())
	assert.Nil(t, c.Selected())
}

func TestASixteenColourTerminalGetsEachRoleBySlot(t *testing.T) {
	dark := newConsole(true, true, true, colorprofile.ANSI)
	assert.Equal(t, "\x1b[91mx\x1b[m", dark.Fail("x"))
	assert.Equal(t, "x", dark.Text("x"), "text is the terminal's own")
	assert.Nil(t, dark.Ground(), "a 16-colour slot is not the ground")

	light := newConsole(true, true, false, colorprofile.ANSI)
	assert.Equal(t, "\x1b[31mx\x1b[m", light.Fail("x"))

	// A faint button's label is in the slot a button's ground is there:
	// drawn on no ground, as wide as a button.
	for _, c := range []*Console{dark, light} {
		faint := c.PressFaint("Back up  b")
		assert.Equal(t, c.Faint(" Back up  b "), faint, "faint text, on no ground")
		assert.Equal(t, ansi.StringWidth(c.Press("Back up  b", false)), ansi.StringWidth(faint))
	}
}

// hexOf is a colour as #rrggbb.
func hexOf(t *testing.T, c interface{ RGBA() (r, g, b, a uint32) }) string {
	t.Helper()
	require.NotNil(t, c)
	r, g, b, _ := c.RGBA()
	return "#" + strconv.FormatInt(int64(r>>8)<<16|int64(g>>8)<<8|int64(b>>8)|1<<24, 16)[1:]
}

// Dark and light paint their own ground whatever the terminal's is; system
// draws on the terminal's, in the variant its background asks for.
func TestEachThemeTakesItsPaletteAndPaintsItsGround(t *testing.T) {
	dark := NewConsole(ThemeDark, true, false, colorprofile.TrueColor)
	assert.True(t, dark.Painted)
	assert.True(t, dark.Dark, "dark on a light terminal")
	assert.Equal(t, "#171728", hexOf(t, dark.Ground()))
	assert.Equal(t, "#e2e1ed", hexOf(t, dark.TextColor()))

	light := NewConsole(ThemeLight, true, true, colorprofile.TrueColor)
	assert.True(t, light.Painted)
	assert.False(t, light.Dark, "light on a dark terminal")
	assert.Equal(t, "#f7f7fb", hexOf(t, light.Ground()))
	assert.Equal(t, "#1e1d33", hexOf(t, light.TextColor()))
	assert.Equal(t, "#e3e2f8", hexOf(t, light.Selected()), "the selection is the light palette's")

	on256 := NewConsole(ThemeDark, true, false, colorprofile.ANSI256)
	assert.True(t, on256.Painted, "256 colours are enough")
	assert.Equal(t, hexOf(t, colorprofile.ANSI256.Convert(lipgloss.Color("#171728"))), hexOf(t, on256.Ground()))
}

// Fewer than 256 colours have no ground to paint (row 43), and no colour
// paints nothing: either way the palette is the terminal's own variant.
func TestDarkAndLightNeed256Colours(t *testing.T) {
	for _, profile := range []colorprofile.Profile{colorprofile.ANSI, colorprofile.ASCII, colorprofile.NoTTY} {
		for _, th := range []ConsoleTheme{ThemeDark, ThemeLight} {
			c := NewConsole(th, true, false, profile)
			assert.False(t, c.Painted, "%s on %s", th, profile)
			assert.False(t, c.Dark, "%s on %s keeps the terminal's variant", th, profile)
			assert.Nil(t, c.Ground())
		}
	}
	assert.False(t, NewConsole(ThemeDark, true, true, colorprofile.NoTTY).Colour)
	assert.True(t, NewConsole(ThemeDark, true, true, colorprofile.ANSI).Colour)
}

func TestAConsoleThemeIsReadByItsName(t *testing.T) {
	for _, th := range ConsoleThemes {
		got, ok := ParseConsoleTheme(string(th))
		assert.True(t, ok)
		assert.Equal(t, th, got)
	}
	for _, s := range []string{"", "Dark", "paint", "auto", "system"} {
		_, ok := ParseConsoleTheme(s)
		assert.False(t, ok, s)
	}
	assert.Equal(t, []ConsoleTheme{ThemeDark, ThemeLight}, ConsoleThemes)
}

// Spec 0085 row 20: bars for words, the lines and blocks as they are, a cell for a
// cell; blank without the colour or the block to draw it.
func TestTheShadeDrawsBarsForWords(t *testing.T) {
	c := NewConsoleOn(true, true, colorprofile.TrueColor)
	assert.Equal(t, "│▌▄▄▄▄▄ ▄▄▄▄ ▄ ██░ ──╮", ansi.Strip(c.Shade("│▌hello 世界 ● ██░ ──╮")))
	assert.Equal(t, "           ", NewConsoleOn(false, true, colorprofile.TrueColor).Shade("| hello   |"))
	assert.Equal(t, "           ", NewConsoleOn(true, true, colorprofile.ANSI).Shade("│ hello   │"))
}

// A button under the pointer is told apart on every terminal that draws a
// button's ground, 16 colours among them.
func TestAButtonUnderThePointerIsToldApart(t *testing.T) {
	for _, p := range []colorprofile.Profile{colorprofile.ANSI, colorprofile.ANSI256, colorprofile.TrueColor} {
		for _, dark := range []bool{true, false} {
			c := NewConsoleOn(true, dark, p)
			assert.NotEqual(t, c.Press("Cancel", false), c.PressOver("Cancel"), "%v dark=%v", p, dark)
		}
	}
}

// Spec 0086 rows 2 and 3: what carries text reads on all three columns, and on
// each number of colours the columns, a button on the detail and a bar are
// told apart.
func TestTheColumnsAreToldApartAndRead(t *testing.T) {
	for _, dark := range []bool{true, false} {
		values := ConsoleLight
		if dark {
			values = ConsoleDark
		}
		for _, p := range []colorprofile.Profile{colorprofile.ANSI256, colorprofile.TrueColor} {
			c := NewConsoleOn(true, dark, p)
			grounds := map[string]bool{hexOf(t, c.Ground()): true, hexOf(t, c.Places()): true, hexOf(t, c.Detail()): true}
			assert.Len(t, grounds, 3, "%v dark=%v", p, dark)
			for g := range grounds {
				for name, s := range map[string]string{"text": c.Text("x"), "secondary": c.Secondary("x"), "accent": c.Accent("x"),
					"ok": c.OK("x"), "warn": c.Warn("x"), "fail": c.Fail("x")} {
					assert.GreaterOrEqual(t, contrast(t, drawnIn(t, s, "38"), g), 4.5, "%v dark=%v %s on %s", p, dark, name, g)
				}
			}
			button := drawnIn(t, c.Press("x", false), "48")
			assert.GreaterOrEqual(t, contrast(t, button, hexOf(t, c.Detail())), 1.12, "%v dark=%v: a button on the detail", p, dark)
			selected := hexOf(t, c.Selected())
			assert.GreaterOrEqual(t, contrast(t, hexOf(t, c.Field()), selected), 1.12, "%v dark=%v: a field in an open row", p, dark)
			assert.GreaterOrEqual(t, contrast(t, drawnIn(t, c.PressOn("x"), "48"), selected), 1.12, "%v dark=%v: a button in one", p, dark)
			needed := drawnIn(t, c.PressNeeded("x"), "38")
			assert.GreaterOrEqual(t, contrast(t, needed, button), 4.5, "%v dark=%v: the button that settles it", p, dark)
			assert.NotEqual(t, drawnIn(t, c.Press("x", false), "38"), needed, "%v dark=%v", p, dark)
			assert.NotContains(t, grounds, drawnIn(t, c.Shade("x"), "38"), "%v dark=%v: a bar", p, dark)
		}
		assert.GreaterOrEqual(t, contrast(t, values[RoleText], values[RoleSelected]), 4.5)
	}
	assert.Nil(t, NewConsoleOn(true, true, colorprofile.ANSI).Detail(), "16 colours have none")
}

// drawnIn is the colour, #rrggbb, that s, one styled run, sets with which: 38
// its text, 48 its ground.
func drawnIn(t *testing.T, s, which string) string {
	t.Helper()
	m := regexp.MustCompile(`(?:^\x1b\[|;)` + which + `;(?:5;(\d+)|2;(\d+);(\d+);(\d+))`).FindStringSubmatch(s)
	require.NotNil(t, m, "%q", s)
	if m[1] != "" {
		return hexOf(t, lipgloss.Color(m[1]))
	}
	n := make([]int, 3)
	for i := range n {
		n[i], _ = strconv.Atoi(m[i+2])
	}
	return fmt.Sprintf("#%02x%02x%02x", n[0], n[1], n[2])
}
