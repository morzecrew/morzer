package theme

import (
	"math"
	"strconv"
	"testing"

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
}
