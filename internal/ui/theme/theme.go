// Package theme holds the symbols and styles the terminal views draw with.
//
// Two rules shape everything here, and both come from the same place -- the
// terminals this runs on are not all the one on your desk.
//
// **Symbols carry state; colour reinforces it.** Every state is distinguishable
// with colour switched off entirely, because `NO_COLOR`, a monochrome terminal
// and a pipe into `less` are supported targets rather than degraded ones. If a
// reader can only tell "failed" from "done" by hue, the view is broken for more
// people than you think.
//
// **The colours are not configurable.** One theme, adapting to a light or dark
// background. Configurable colour is a maintenance surface, a support burden and
// a source of unreadable combinations. The console's one setting is its ground
// (ConsoleTheme): the terminal's own, or the dark or light palette's, each
// checked for contrast here. It chooses between those palettes and edits
// neither.
package theme

import (
	"image/color"
	"os"
	"strconv"
	"strings"
	"sync"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

// Symbols are the state markers a step list draws.
//
// The ASCII set is not a lesser version: it is what a Linux virtual console, a
// terminal without a Unicode locale, and half the world's CI log viewers will
// actually render. Both sets are padded to the same display width so a column
// of them stays aligned whichever is in use.
type Symbols struct {
	OK          string
	Fail        string
	Active      string
	Pending     string
	Skipped     string
	Warn        string
	Compensated string
}

// UnicodeSymbols is the preferred set.
var UnicodeSymbols = Symbols{
	OK:          "✓",
	Fail:        "✗",
	Active:      "▸",
	Pending:     "·",
	Skipped:     "»",
	Warn:        "!",
	Compensated: "↺",
}

// ASCIISymbols is what a terminal that cannot render the above gets.
var ASCIISymbols = Symbols{
	OK:          "+",
	Fail:        "x",
	Active:      ">",
	Pending:     ".",
	Skipped:     "-",
	Warn:        "!",
	Compensated: "<",
}

// SpinnerFrames are the frames of the active-step spinner, per symbol set.
//
// The braille frames are one cell wide and animate smoothly; the ASCII ones are
// the classic four. Both are the same width as the static symbols they replace,
// so a step changing state does not shift the line.
var (
	UnicodeSpinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	ASCIISpinner   = []string{"|", "/", "-", "\\"}
)

// Theme is the resolved styling for one run.
type Theme struct {
	Symbols Symbols
	Spinner []string

	// Colour reports whether styles do anything. Kept so a caller can skip
	// work that only matters when styled.
	Colour bool

	// styles are resolved when the first one draws, as Lip Gloss v1
	// resolved an adaptive colour, so a run that draws none never asks the
	// terminal about its background.
	styles func() *styles
}

type styles struct {
	ok        lipgloss.Style
	fail      lipgloss.Style
	warn      lipgloss.Style
	active    lipgloss.Style
	dim       lipgloss.Style
	bold      lipgloss.Style
	detail    lipgloss.Style
	added     lipgloss.Style
	removed   lipgloss.Style
	highlight lipgloss.Style
}

// New resolves a theme.
//
// `colour` comes from ui.UseColor, which has already considered NO_COLOR,
// CLICOLOR, the terminal type and whether the stream is a terminal at all.
// `unicode` comes from Unicode below.
func New(colour, unicode bool) *Theme {
	t := &Theme{Colour: colour, Symbols: ASCIISymbols, Spinner: ASCIISpinner}
	if unicode {
		t.Symbols, t.Spinner = UnicodeSymbols, UnicodeSpinner
	}

	t.styles = sync.OnceValue(func() *styles {
		if !colour {
			// Every style is the identity function. The views do not
			// branch on colour; they always call the style and the style
			// decides, which is what keeps a monochrome path from rotting
			// unnoticed.
			return &styles{}
		}
		// Adaptive pairs, so the same theme reads on a light or dark
		// background without the operator configuring anything.
		return &styles{
			ok:        lipgloss.NewStyle().Foreground(adaptive("28", "42")),
			fail:      lipgloss.NewStyle().Foreground(adaptive("160", "203")),
			warn:      lipgloss.NewStyle().Foreground(adaptive("130", "214")),
			active:    lipgloss.NewStyle().Foreground(adaptive("26", "39")),
			dim:       lipgloss.NewStyle().Foreground(adaptive("247", "243")),
			bold:      lipgloss.NewStyle().Bold(true),
			detail:    lipgloss.NewStyle().Foreground(adaptive("245", "245")),
			added:     lipgloss.NewStyle().Foreground(adaptive("28", "42")),
			removed:   lipgloss.NewStyle().Foreground(adaptive("160", "203")),
			highlight: lipgloss.NewStyle().Bold(true).Foreground(adaptive("26", "39")),
		}
	})
	return t
}

// terminal is what the first colour drawn reads about the terminal on stdout:
// whether its background is dark, and how many colours it draws. Read once and
// only when colour is on, so a run without colour never queries the terminal.
var terminal = sync.OnceValues(func() (bool, colorprofile.Profile) {
	return darkBackground(os.Stdout, os.Getenv, foreground), colorprofile.Detect(os.Stdout, os.Environ())
})

// darkBackground asks the terminal on f for its background as termenv asked it
// for Lip Gloss v1: on f, so a piped stdin neither hides the answer nor has its
// bytes read; never under screen, tmux or dumb, which cannot answer for the
// terminal behind them; and only from the terminal's foreground process group,
// because asking puts the terminal in raw mode, and a background job doing that
// is stopped by SIGTTOU. When it cannot ask, COLORFGBG says, and with nothing
// said the background is dark.
func darkBackground(f *os.File, getenv func(string) string, inForeground func(*os.File) bool) bool {
	term := getenv("TERM")
	quiet := strings.HasPrefix(term, "screen") || strings.HasPrefix(term, "tmux") || strings.HasPrefix(term, "dumb")
	if !quiet && inForeground(f) {
		return lipgloss.HasDarkBackground(f, f)
	}
	return colorFGBGDark(getenv("COLORFGBG"))
}

// colorFGBGDark reads COLORFGBG ("15;0": foreground, then background) as
// termenv did: the background's ANSI colour is dark when its lightness is under
// a half, which of the sixteen is 0 to 6. Unset or unreadable, it is black.
func colorFGBGDark(v string) bool {
	parts := strings.Split(v, ";")
	if len(parts) < 2 {
		return true
	}
	bg, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil {
		return true
	}
	return bg >= 0 && bg <= 6
}

// adaptive is one of two 256-colour indexes, by the terminal's background,
// converted to the colours the terminal draws: Lip Gloss v2 no longer
// downsamples in Render, so a 16-colour terminal would otherwise be sent
// 256-colour sequences.
func adaptive(light, dark string) color.Color {
	isDark, profile := terminal()
	return resolve(light, dark, isDark, profile)
}

func resolve(light, dark string, isDark bool, profile colorprofile.Profile) color.Color {
	c := light
	if isDark {
		c = dark
	}
	if s, ok := sixteen[c]; ok && profile == colorprofile.ANSI {
		c = s
	}
	return profile.Convert(lipgloss.Color(c))
}

// sixteen is each colour above as Lip Gloss v1 drew it on a 16-colour
// terminal. v2 converts by another distance, and draws 214, the dark warning,
// in the red of a failure.
var sixteen = map[string]string{
	"28": "2", "42": "10", "160": "9", "203": "9", "130": "9", "214": "11",
	"26": "12", "39": "12", "247": "8", "243": "8", "245": "8",
}

// Style accessors. Each is the identity when colour is off, so callers never
// branch.

// unstyled is the styles of a theme that has none, the zero Theme's: every
// string drawn as it is.
var unstyled = &styles{}

// style is the theme's styles, resolved at the first draw.
func (t *Theme) style() *styles {
	if t.styles == nil {
		return unstyled
	}
	return t.styles()
}

// Resolve asks the terminal what the theme draws with now, rather than at its
// first draw. A program that reads the terminal's input calls it before it
// starts: once it reads, it would take the terminal's answer for a key.
func (t *Theme) Resolve() {
	if t != nil {
		t.style()
	}
}

func (t *Theme) OK(s string) string        { return t.style().ok.Render(s) }
func (t *Theme) Fail(s string) string      { return t.style().fail.Render(s) }
func (t *Theme) Warn(s string) string      { return t.style().warn.Render(s) }
func (t *Theme) Active(s string) string    { return t.style().active.Render(s) }
func (t *Theme) Dim(s string) string       { return t.style().dim.Render(s) }
func (t *Theme) Bold(s string) string      { return t.style().bold.Render(s) }
func (t *Theme) Detail(s string) string    { return t.style().detail.Render(s) }
func (t *Theme) Added(s string) string     { return t.style().added.Render(s) }
func (t *Theme) Removed(s string) string   { return t.style().removed.Render(s) }
func (t *Theme) Highlight(s string) string { return t.style().highlight.Render(s) }

// Unicode reports whether the terminal can be expected to render the symbols
// above.
//
// Decided from the locale, which is the only signal available without probing
// the terminal and reading a response -- and probing means writing bytes to a
// stream that may not be a terminal at all. A false negative gives ASCII, which
// is always readable; a false positive gives replacement characters, which are
// not. So the test is deliberately conservative: it wants to see UTF-8 named.
func Unicode(lookup func(string) (string, bool)) bool {
	if lookup == nil {
		return false
	}

	// The Linux virtual console renders a fixed 512-glyph font that has no
	// braille and no check mark, whatever the locale claims.
	if term, _ := lookup("TERM"); term == "linux" || term == "dumb" || term == "" {
		return false
	}

	// Highest-precedence locale variable first, as POSIX defines it.
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		value, set := lookup(name)
		if !set || value == "" {
			continue
		}
		normalised := strings.ToUpper(strings.ReplaceAll(value, "-", ""))
		return strings.Contains(normalised, "UTF8")
	}
	return false
}
