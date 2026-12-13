package theme

import (
	"os"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEveryStateIsDistinguishableWithoutColour(t *testing.T) {
	// The property that makes NO_COLOR a supported target rather than a
	// degraded one: if two states share a symbol, a monochrome terminal
	// cannot tell "done" from "failed".
	for _, set := range []Symbols{UnicodeSymbols, ASCIISymbols} {
		seen := map[string]string{}
		for name, symbol := range map[string]string{
			"OK": set.OK, "Fail": set.Fail, "Active": set.Active,
			"Pending": set.Pending, "Skipped": set.Skipped,
			"Compensated": set.Compensated,
		} {
			assert.NotEmpty(t, symbol, "%s has no symbol", name)
			if other, clash := seen[symbol]; clash {
				t.Errorf("%s and %s share the symbol %q", name, other, symbol)
			}
			seen[symbol] = name
		}
	}
}

func TestStylesAreTheIdentityWithoutColour(t *testing.T) {
	plain := New(false, true)
	require.False(t, plain.Colour)

	// Views always call the style and let it decide, rather than branching
	// on colour themselves. That only works if the uncoloured style is
	// exactly the identity -- otherwise the monochrome path grows escapes
	// nobody notices until a log file is unreadable.
	for name, render := range map[string]func(string) string{
		"OK": plain.OK, "Fail": plain.Fail, "Warn": plain.Warn,
		"Active": plain.Active, "Dim": plain.Dim, "Bold": plain.Bold,
		"Detail": plain.Detail, "Added": plain.Added,
		"Removed": plain.Removed, "Highlight": plain.Highlight,
	} {
		assert.Equal(t, "text", render("text"), "%s added markup with colour off", name)
	}
}

func TestUnicodeIsDecidedConservatively(t *testing.T) {
	env := func(pairs map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) { v, ok := pairs[k]; return v, ok }
	}

	cases := []struct {
		name string
		vars map[string]string
		want bool
	}{
		{"a UTF-8 locale", map[string]string{"TERM": "xterm-256color", "LANG": "en_GB.UTF-8"}, true},
		{"spelled utf8", map[string]string{"TERM": "xterm", "LC_ALL": "C.utf8"}, true},
		{"LC_ALL wins over LANG", map[string]string{
			"TERM": "xterm", "LC_ALL": "C", "LANG": "en_GB.UTF-8"}, false},
		{"the C locale", map[string]string{"TERM": "xterm", "LANG": "C"}, false},
		{"no locale at all", map[string]string{"TERM": "xterm"}, false},

		// The Linux virtual console renders a fixed 512-glyph font with
		// no braille and no check mark, whatever the locale claims.
		{"the linux console", map[string]string{"TERM": "linux", "LANG": "en_GB.UTF-8"}, false},
		{"a dumb terminal", map[string]string{"TERM": "dumb", "LANG": "en_GB.UTF-8"}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Unicode(env(tc.vars)))
		})
	}

	assert.False(t, Unicode(nil), "no way to look up means no assumption")
}

func TestSymbolSetsShareAWidth(t *testing.T) {
	// A step changing state must not shift the line it is on, and the two
	// sets are chosen so a column stays aligned in either.
	for _, set := range []Symbols{UnicodeSymbols, ASCIISymbols} {
		for _, s := range []string{set.OK, set.Fail, set.Active, set.Pending} {
			assert.Equal(t, 1, len([]rune(s)), "%q is not one cell", s)
		}
	}
	for _, frames := range [][]string{UnicodeSpinner, ASCIISpinner} {
		for _, f := range frames {
			assert.Equal(t, 1, len([]rune(f)), "spinner frame %q is not one cell", f)
		}
	}
}

// A 16-colour terminal draws the colours Lip Gloss v1 drew there: a warning
// stays yellow, apart from a failure's red, and the other profiles are
// converted as before.
func TestASixteenColourTerminalKeepsTheColoursItHad(t *testing.T) {
	assert.Equal(t, ansi.BrightYellow, resolve("130", "214", true, colorprofile.ANSI), "the dark warning")
	assert.Equal(t, ansi.BrightRed, resolve("130", "214", false, colorprofile.ANSI), "the light warning")
	assert.Equal(t, ansi.BrightRed, resolve("160", "203", true, colorprofile.ANSI), "the dark failure")
	assert.Equal(t, ansi.BrightBlack, resolve("247", "243", false, colorprofile.ANSI), "the light dim")
	assert.Equal(t, ansi.IndexedColor(214), resolve("130", "214", true, colorprofile.ANSI256))
	assert.Nil(t, resolve("130", "214", true, colorprofile.NoTTY))
}

func TestTheBackgroundIsAskedOnlyWhereAskingIsSafe(t *testing.T) {
	// Not a terminal at all, so whatever is asked, nothing can answer: what
	// matters is which path is taken, and that the guards keep the query
	// away from a background job and a multiplexer (RFC 0083 P1 review).
	f, err := os.CreateTemp(t.TempDir(), "out")
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	asked := false
	inForeground := func(*os.File) bool { asked = true; return false }
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	assert.True(t, darkBackground(f, env(map[string]string{"TERM": "xterm"}), inForeground),
		"in the background with nothing said, the background is dark")
	assert.True(t, asked)
	assert.False(t, darkBackground(f, env(map[string]string{"TERM": "xterm", "COLORFGBG": "0;15"}), inForeground),
		"COLORFGBG says light")

	for _, term := range []string{"screen-256color", "tmux", "dumb"} {
		t.Run(term, func(t *testing.T) {
			asked = false
			assert.False(t, darkBackground(f, env(map[string]string{"TERM": term, "COLORFGBG": "0;7"}), inForeground))
			assert.False(t, asked, "a multiplexer or a dumb terminal is never asked")
		})
	}
}

func TestCOLORFGBGIsReadAsTermenvReadIt(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		dark        bool
	}{
		{"unset", "", true},
		{"foreground only", "15", true},
		{"black", "15;0", true},
		{"cyan", "15;6", true},
		{"white", "0;7", false},
		{"grey", "0;8", false},
		{"bright white", "0;15", false},
		{"three fields", "7;default;0", true},
		{"not a number", "0;x", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.dark, colorFGBGDark(tc.value), "%q", tc.value)
		})
	}
}

func TestAThemeAsksNothingUntilItDraws(t *testing.T) {
	// Lip Gloss v1 asked when it first drew an adaptive colour; a theme
	// built for a run that draws none must not ask either.
	asked := 0
	was := terminal
	terminal = func() (bool, colorprofile.Profile) { asked++; return true, colorprofile.ANSI256 }
	t.Cleanup(func() { terminal = was })

	th := New(true, true)
	assert.Zero(t, asked, "building the theme asked the terminal")
	assert.NotEqual(t, "x", th.OK("x"))
	assert.Positive(t, asked)

	// A live view asks before its program reads the terminal's input,
	// which would otherwise take the answer; its draws ask nothing more.
	asked = 0
	early := New(true, true)
	early.Resolve()
	resolved := asked
	assert.Positive(t, resolved)
	early.Bold("x")
	early.OK("x")
	assert.Equal(t, resolved, asked, "a draw after Resolve asked the terminal")
}

func TestTheZeroThemeDrawsEveryStringAsItIs(t *testing.T) {
	var th Theme
	assert.Equal(t, "x", th.OK("x"))
	assert.Equal(t, "x", th.Highlight("x"))
	th.Resolve()
	var none *Theme
	none.Resolve()
}
