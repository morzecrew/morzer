package theme

import (
	"image/color"
	"strings"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

// Console is the console's palette: the roles of RFC 0083 §5.7, modelled on
// gh-dash's default theme, with a light variant. The CLI keeps the Theme above
// and its colours: this palette is the console's alone (decision 10).
//
// Like Theme, every style is the identity when colour is off, and every state
// it draws carries a symbol as well as a colour.
type Console struct {
	// Colour, Unicode and Dark are what it was resolved for.
	Colour, Unicode, Dark bool
	Symbols               ConsoleSymbols
	// Spinner is the running symbol's frames: braille, or `| / - \` under
	// ASCII (decision 20).
	Spinner []string
	// Painted says the console paints Ground as the terminal's background:
	// the dark or light theme, on 256 colours or more.
	Painted bool

	text, bold, secondary, faint, accent, brand lipgloss.Style
	ok, warn, fail, border, rule, shade         lipgloss.Style
	button, buttonMain, buttonOver, buttonFaint lipgloss.Style
	buttonNeeded                                lipgloss.Style
	ground, selected, textColor, places, detail color.Color
	accentColor                                 color.Color
	// shaded says shade has a colour and a block to draw with: not on 16
	// colours or none, nor in ASCII.
	shaded bool
	// grounded says a button's ground can be drawn: not without colours, as
	// under NO_COLOR.
	grounded bool
}

// ConsoleSymbols are the console's state markers: the step list's, and the
// three it adds (§5.7).
type ConsoleSymbols struct {
	Symbols
	// Update marks a release that can be updated to (decision 20), and
	// Download one fetched from a channel (spec 0085 row 38).
	Update, Download string
	// Up and Down are a service's pip: up, or not running.
	Up, Down string
	// Bar marks the selected row's left edge.
	Bar string
}

// UnicodeConsoleSymbols is the preferred set.
var UnicodeConsoleSymbols = ConsoleSymbols{Symbols: UnicodeSymbols, Update: "↑", Download: "↓", Up: "●", Down: "○", Bar: "▌"}

// ASCIIConsoleSymbols is the set for a terminal without Unicode.
var ASCIIConsoleSymbols = ConsoleSymbols{Symbols: ASCIISymbols, Update: "^", Download: "v", Up: "o", Down: ".", Bar: ">"}

// ConsoleRole names one of the palette's roles.
type ConsoleRole string

// The roles of §5.7. Ground is what the others are measured against; border
// and rule draw lines, selected is a row's background, and faint is the one
// text role under 4.5:1, so it never carries what a reader needs.
const (
	RoleGround    ConsoleRole = "ground"
	RoleText      ConsoleRole = "text"
	RoleSecondary ConsoleRole = "secondary"
	RoleFaint     ConsoleRole = "faint"
	RoleBorder    ConsoleRole = "border"
	RoleRule      ConsoleRole = "rule"
	RoleSelected  ConsoleRole = "selected"
	RoleAccent    ConsoleRole = "accent"
	RoleOK        ConsoleRole = "ok"
	RoleWarn      ConsoleRole = "warn"
	RoleFail      ConsoleRole = "fail"
	// RoleShade draws the screen behind an overlay, its own colours
	// stripped (spec 0085 row 20); RoleButton is a button's ground (p1#6),
	// and RoleOver one's under the pointer.
	RoleShade  ConsoleRole = "shade"
	RoleButton ConsoleRole = "button"
	RoleOver   ConsoleRole = "over"
	// RolePlaces and RoleDetail are the grounds of the console's outer
	// columns; its list is on RoleGround (spec 0086 row 2).
	RolePlaces ConsoleRole = "places"
	RoleDetail ConsoleRole = "detail"
)

// ConsoleDark and ConsoleLight are §5.7's values, decision 19's for light.
var (
	ConsoleDark = map[ConsoleRole]string{
		RoleGround: "#171728", RoleText: "#E2E1ED", RoleSecondary: "#A3A5BF", RoleFaint: "#5D6190",
		RoleBorder: "#383B5B", RoleRule: "#2A2C48", RoleSelected: "#39386B", RoleAccent: "#A6A3FF",
		RoleOK: "#3DF294", RoleWarn: "#F2C94C", RoleFail: "#FF6B81",
		RoleShade: "#2B2D48", RoleButton: "#2C2D4A", RoleOver: "#45467A",
		RolePlaces: "#11111E", RoleDetail: "#1F2036",
	}
	ConsoleLight = map[ConsoleRole]string{
		RoleGround: "#F7F7FB", RoleText: "#1E1D33", RoleSecondary: "#54588F", RoleFaint: "#767AA3",
		RoleBorder: "#CFD0E3", RoleRule: "#E1E2EE", RoleSelected: "#E3E2F8", RoleAccent: "#5B57D6",
		RoleOK: "#0A7A45", RoleWarn: "#8A5D00", RoleFail: "#C01D39",
		RoleShade: "#DCDDE9", RoleButton: "#E7E7F2", RoleOver: "#CFCEF0",
		RolePlaces: "#ECECF4", RoleDetail: "#FFFFFF",
	}
)

// consoleSixteen is each role on a 16-colour terminal, dark then light: the
// nearest hex there lands on whatever the terminal's scheme puts in that slot,
// so the slot is chosen by meaning instead. Text is the terminal's own.
var consoleSixteen = map[ConsoleRole][2]string{
	RoleSecondary: {"7", "8"}, RoleFaint: {"8", "7"}, RoleBorder: {"8", "7"}, RoleRule: {"8", "7"},
	RoleSelected: {"8", "7"}, RoleAccent: {"12", "4"}, RoleOK: {"10", "2"}, RoleWarn: {"11", "3"},
	RoleFail: {"9", "1"}, RoleButton: {"8", "7"}, RoleOver: {"8", "7"},
}

// console256 is the roles whose nearest of 256 colours is another role's or
// another hue, or too faint on the light columns, dark then light: the dark
// detail and its buttons both became #00005F, and light's fail a grey.
var console256 = map[ConsoleRole][2]string{
	RolePlaces: {"233", "254"}, RoleDetail: {"235", "255"}, RoleButton: {"238", "189"}, RoleOver: {"60", "146"},
	RoleShade: {"237", "252"}, RoleFail: {"204", "124"}, RoleAccent: {"147", "56"}, RoleOK: {"84", "22"},
}

// ConsoleTheme is the console's theme, as the operator chose it: the dark or
// the light palette, on its own ground. Only the choice between them is the
// operator's; their values are not.
type ConsoleTheme string

// The themes; dark is the console's until one is chosen.
const (
	ThemeDark  ConsoleTheme = "dark"
	ThemeLight ConsoleTheme = "light"
)

// ConsoleThemes are the themes, in the order they are offered.
var ConsoleThemes = []ConsoleTheme{ThemeDark, ThemeLight}

// ParseConsoleTheme is the theme a name names.
func ParseConsoleTheme(s string) (ConsoleTheme, bool) {
	for _, t := range ConsoleThemes {
		if string(t) == s {
			return t, true
		}
	}
	return "", false
}

// ConsoleTerminal is the terminal the console draws on, asked as New asks it:
// whether its background is dark, and its colour profile; NoTTY with colour
// off, as ui.UseColor decides it.
func ConsoleTerminal(colour bool) (dark bool, profile colorprofile.Profile) {
	if !colour {
		return true, colorprofile.NoTTY
	}
	return terminal()
}

// NewConsole is the console's palette in theme t, on a terminal whose
// background and profile ConsoleTerminal read. A theme paints its own ground,
// so it needs 256 colours: on fewer, and with colour off, the palette is the
// variant for the terminal's own background, and Painted says which it is.
func NewConsole(t ConsoleTheme, unicode, dark bool, profile colorprofile.Profile) *Console {
	paint := profile >= colorprofile.ANSI256
	if paint {
		dark = t == ThemeDark
	}
	c := newConsole(profile > colorprofile.NoTTY, unicode, dark, profile)
	c.Painted = paint
	return c
}

// NewConsoleOn is the coloured palette for a terminal whose background and
// colour profile are known rather than asked, as a test draws.
func NewConsoleOn(unicode, dark bool, profile colorprofile.Profile) *Console {
	return newConsole(true, unicode, dark, profile)
}

func newConsole(colour, unicode, dark bool, profile colorprofile.Profile) *Console {
	c := &Console{Colour: colour, Unicode: unicode, Dark: dark, Symbols: ASCIIConsoleSymbols, Spinner: ASCIISpinner}
	if unicode {
		c.Symbols, c.Spinner = UnicodeConsoleSymbols, UnicodeSpinner
	}
	c.bold = lipgloss.NewStyle()
	if !colour {
		return c
	}
	values, variant := ConsoleDark, 0
	if !dark {
		values, variant = ConsoleLight, 1
	}
	pick := func(role ConsoleRole) color.Color {
		if profile == colorprofile.ANSI {
			if s, ok := consoleSixteen[role]; ok {
				return lipgloss.Color(s[variant])
			}
			return nil
		}
		if s, ok := console256[role]; ok && profile == colorprofile.ANSI256 {
			return lipgloss.Color(s[variant])
		}
		return profile.Convert(lipgloss.Color(values[role]))
	}
	fg := func(role ConsoleRole) lipgloss.Style {
		if c := pick(role); c != nil {
			return lipgloss.NewStyle().Foreground(c)
		}
		return lipgloss.NewStyle()
	}
	c.text, c.secondary, c.faint, c.accent = fg(RoleText), fg(RoleSecondary), fg(RoleFaint), fg(RoleAccent)
	c.ok, c.warn, c.fail = fg(RoleOK), fg(RoleWarn), fg(RoleFail)
	c.border, c.rule, c.shade = fg(RoleBorder), fg(RoleRule), fg(RoleShade)
	c.shaded = unicode && profile > colorprofile.ANSI
	c.bold = c.text.Bold(true)
	c.brand = c.accent.Bold(true)
	c.ground, c.selected, c.textColor = pick(RoleGround), pick(RoleSelected), pick(RoleText)
	c.accentColor = pick(RoleAccent)
	c.places, c.detail = pick(RolePlaces), pick(RoleDetail)
	c.button, c.buttonOver, c.buttonFaint, c.buttonNeeded = c.text, c.text, c.faint, c.brand
	if bg := pick(RoleButton); bg != nil {
		c.button, c.buttonFaint, c.grounded = c.text.Background(bg), c.faint.Background(bg), true
		c.buttonNeeded = c.brand.Background(bg)
		over := pick(RoleOver)
		// On few colours the two grounds can be one: the label says it.
		c.buttonOver = c.text.Background(over).Underline(over == bg)
		if profile == colorprofile.ANSI {
			// The faint slot is the button's ground there: the label
			// keeps the button's width, on no ground.
			c.buttonFaint = c.faint
			// The accent's slot does not read there: bold alone says it.
			c.buttonNeeded = c.button.Bold(true)
		}
	}
	// Reversed: the accent is the ground, the terminal's ground the text.
	c.buttonMain = c.accent.Bold(true).Reverse(true)
	return c
}

// Style accessors: the identity when colour is off.

func (c *Console) Text(s string) string      { return c.text.Render(s) }
func (c *Console) Bold(s string) string      { return c.bold.Render(s) }
func (c *Console) Secondary(s string) string { return c.secondary.Render(s) }
func (c *Console) Faint(s string) string     { return c.faint.Render(s) }
func (c *Console) Accent(s string) string    { return c.accent.Render(s) }
func (c *Console) OK(s string) string        { return c.ok.Render(s) }
func (c *Console) Warn(s string) string      { return c.warn.Render(s) }
func (c *Console) Fail(s string) string      { return c.fail.Render(s) }
func (c *Console) Border(s string) string    { return c.border.Render(s) }
func (c *Console) Rule(s string) string      { return c.rule.Render(s) }

// Shade is s, plain text, as the screen behind an overlay draws it: a bar for
// each word, the lines and blocks as they are, in the shade role, or blank where there
// is no colour or no block to draw it in (spec 0085 row 20). Not the words in a
// dark colour: a terminal with a least contrast, VS Code's 4.5:1 by default,
// lifts them back to it. Such a terminal leaves lines and blocks alone, U+2500
// to U+259F, and so does this.
func (c *Console) Shade(s string) string {
	if !c.shaded {
		return strings.Repeat(" ", lipgloss.Width(s))
	}
	var b strings.Builder
	for s != "" {
		cluster, w := ansi.FirstGraphemeCluster(s, ansi.GraphemeWidth)
		s = s[len(cluster):]
		switch r, _ := utf8.DecodeRuneInString(cluster); {
		case r == ' ' || r >= 0x2500 && r <= 0x259F:
			b.WriteString(cluster)
		default:
			b.WriteString(strings.Repeat("▄", w))
		}
	}
	return c.shade.Render(b.String())
}

// Ground and Selected are the backgrounds: the console's own, and a selected
// row's. Nil when colour is off, or the ground on a 16-colour terminal.
func (c *Console) Ground() color.Color   { return c.ground }
func (c *Console) Selected() color.Color { return c.selected }

// Places and Detail are the grounds of the outer columns. Nil on 16 colours
// and with colour off, where a line stands between the columns.
func (c *Console) Places() color.Color { return c.places }
func (c *Console) Detail() color.Color { return c.detail }

// Field is the ground of what is typed into on the selected one, an open row's (spec
// 0087 row 20): the darker of the outer columns' on dark, the lighter on light, as the
// other is all but the selected ground. Nil where none can be drawn.
func (c *Console) Field() color.Color {
	if c.Dark {
		return c.places
	}
	return c.detail
}

// PressOn draws s as a button on the selected ground: light's own button ground does not
// show there.
func (c *Console) PressOn(s string) string {
	if !c.grounded || c.Dark || c.detail == nil {
		return c.Press(s, false)
	}
	return c.text.Background(c.detail).Render(" " + s + " ")
}

// Lit is s, plain text, as the row Enter acts on: on the accent, the terminal's
// ground its text (spec 0086 row 4).
func (c *Console) Lit(s string) string { return c.buttonMain.Render(s) }

// Press draws s as a button: on the button ground, or the accent's where
// main, the tab's own action (row 6); bracketed where no ground can be drawn.
func (c *Console) Press(s string, main bool) string {
	switch {
	case !c.grounded:
		return "[" + s + "]"
	case main:
		return c.buttonMain.Render(" " + s + " ")
	}
	return c.button.Render(" " + s + " ")
}

// PressNeeded draws s as the button that settles what needs a look: its label on the
// accent's colour, on the button ground.
func (c *Console) PressNeeded(s string) string {
	if !c.grounded {
		return c.Press(s, false)
	}
	return c.buttonNeeded.Render(" " + s + " ")
}

// PressOver draws s as a button under the pointer.
func (c *Console) PressOver(s string) string {
	if !c.grounded {
		return c.Press(s, false)
	}
	return c.buttonOver.Render(" " + s + " ")
}

// PressFaint draws s as a button that does nothing now: in the faint role
// (spec 0085 row 17).
func (c *Console) PressFaint(s string) string {
	if !c.grounded {
		return c.faint.Render("[" + s + "]")
	}
	return c.buttonFaint.Render(" " + s + " ")
}

// AccentColor is the accent's, the cursor's too. Nil when colour is off.
func (c *Console) AccentColor() color.Color { return c.accentColor }

// TextColor is the text role's colour, the foreground a painted ground is
// drawn with. Nil when colour is off.
func (c *Console) TextColor() color.Color { return c.textColor }

// Brand is the header's first word: `▬ ▬ morzer`, the letter M in Morse and
// the name, in the accent with the name bold (decision 21). Under ASCII it is
// `morzer` alone, because `- -` would read as a flag.
func (c *Console) Brand() string {
	if !c.Unicode {
		return c.brand.Render("morzer")
	}
	return c.accent.Render("▬ ▬") + " " + c.brand.Render("morzer")
}
