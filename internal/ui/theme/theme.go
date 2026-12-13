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
// **Nothing here is configurable.** One theme, adapting to a light or dark
// background. Configurable colour is a maintenance surface, a support burden and
// a source of unreadable combinations, and no operator has asked for it.
package theme

import (
	"image/color"
	"os"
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

	if !colour {
		// Every style is the identity function. The views do not branch
		// on colour; they always call the style and the style decides,
		// which is what keeps a monochrome path from rotting unnoticed.
		return t
	}

	// Adaptive pairs, so the same theme reads on a light or dark
	// background without the operator configuring anything.
	t.ok = lipgloss.NewStyle().Foreground(adaptive("28", "42"))
	t.fail = lipgloss.NewStyle().Foreground(adaptive("160", "203"))
	t.warn = lipgloss.NewStyle().Foreground(adaptive("130", "214"))
	t.active = lipgloss.NewStyle().Foreground(adaptive("26", "39"))
	t.dim = lipgloss.NewStyle().Foreground(adaptive("247", "243"))
	t.bold = lipgloss.NewStyle().Bold(true)
	t.detail = lipgloss.NewStyle().Foreground(adaptive("245", "245"))
	t.added = lipgloss.NewStyle().Foreground(adaptive("28", "42"))
	t.removed = lipgloss.NewStyle().Foreground(adaptive("160", "203"))
	t.highlight = lipgloss.NewStyle().Bold(true).Foreground(adaptive("26", "39"))
	return t
}

// terminal is what the first colour theme reads about the terminal on stdout:
// whether its background is dark, and how many colours it draws. Read once and
// only when colour is on, so a run without colour never queries the terminal.
// The question is asked and answered on stdout, as Lip Gloss v1 asked it, so a
// piped stdin neither hides the answer nor has its bytes read.
var terminal = sync.OnceValues(func() (bool, colorprofile.Profile) {
	return lipgloss.HasDarkBackground(os.Stdout, os.Stdout), colorprofile.Detect(os.Stdout, os.Environ())
})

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

func (t *Theme) OK(s string) string        { return t.ok.Render(s) }
func (t *Theme) Fail(s string) string      { return t.fail.Render(s) }
func (t *Theme) Warn(s string) string      { return t.warn.Render(s) }
func (t *Theme) Active(s string) string    { return t.active.Render(s) }
func (t *Theme) Dim(s string) string       { return t.dim.Render(s) }
func (t *Theme) Bold(s string) string      { return t.bold.Render(s) }
func (t *Theme) Detail(s string) string    { return t.detail.Render(s) }
func (t *Theme) Added(s string) string     { return t.added.Render(s) }
func (t *Theme) Removed(s string) string   { return t.removed.Render(s) }
func (t *Theme) Highlight(s string) string { return t.highlight.Render(s) }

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
