package tty

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/morzecrew/morzer/internal/ui/theme"
)

// The console's theme (RFC 0083 decision 10, as amended): a dark or a light
// background the console paints, chosen on morzer's place and kept for the next run
// where the console can write.

// startTheme starts the console in the theme load reads, and in dark where none was
// chosen or what is kept cannot be read, which is said above the list. So is one
// chosen that this terminal cannot paint: of dark nobody chose there is nothing to say.
func (m *consoleModel) startTheme(load func() (theme.ConsoleTheme, error)) {
	m.choice = theme.ThemeDark
	chosen := false
	if load != nil {
		switch t, err := load(); {
		case err != nil:
			m.notice = "can't read the saved theme: " + oneLine(err.Error())
		case t != "":
			m.choice, chosen = t, true
		}
	}
	m.repaint()
	if held := m.themeHeld(); held != "" && chosen {
		m.notice = held
	}
}

// repaint draws the console in its theme, on the terminal as last reported.
func (m *consoleModel) repaint() {
	m.palette = theme.NewConsole(m.choice, m.palette.Unicode, m.dark, m.profile)
}

// themeHeld is why the theme is not painted, which needs 256 colours: "" when it is.
func (m *consoleModel) themeHeld() string {
	if m.palette.Painted {
		return ""
	}
	why := "colour is off"
	if m.profile > colorprofile.ASCII {
		why = "this terminal has 16"
	}
	return fmt.Sprintf("the %s theme needs 256 colours; %s, so the console draws on the terminal's own background", m.choice, why)
}

// themeSavedMsg is what came of keeping the theme chosen n-th.
type themeSavedMsg struct {
	theme theme.ConsoleTheme
	n     int64
	err   error
}

// useTheme draws the console in t at once and keeps it for the next run, off
// the update loop: the write waits on the disk. The palette says what came
// of it once it is done.
func (m *consoleModel) useTheme(t theme.ConsoleTheme) tea.Cmd {
	m.choice, m.notice = t, ""
	m.repaint()
	n := m.themes.n.Add(1)
	if m.saveTheme == nil {
		m.themeSaid(fmt.Sprintf("theme: %s for this session only", t), false)
		return nil
	}
	m.themeSaid("theme: "+string(t), true)
	save := m.saveTheme
	return func() tea.Msg {
		if done, err := m.keep(&m.themes, n, func() error { return save(t) }); done {
			return themeSavedMsg{theme: t, n: n, err: err}
		}
		return nil
	}
}

// flushChoices keeps the last theme, detail width and editor chosen when the console has ended
// before their save ran: Bubble Tea does not wait for a command on its way out. Called
// once the program has returned, so the choice is no longer changing.
func (m *consoleModel) flushChoices() {
	// Nobody is left to tell.
	if m.saveTheme != nil {
		_, _ = m.keep(&m.themes, m.themes.n.Load(), func() error { return m.saveTheme(m.choice) })
	}
	if m.saveWidth != nil {
		_, _ = m.keep(&m.widths, m.widths.n.Load(), func() error { return m.saveWidth(m.detailW) })
	}
	if m.editor.Save != nil {
		_, _ = m.keep(&m.editor.saves, m.editor.saves.n.Load(), func() error { return m.editor.Save(m.editor.kept) })
	}
}

// themeSaved says whether a theme was kept, while what is said is still that
// choice's: a later one, or anything done since, keeps its own.
func (m *consoleModel) themeSaved(msg themeSavedMsg) {
	if m.themes.n.Load() != msg.n || !strings.HasPrefix(m.outcome, themeWord) {
		return
	}
	if msg.err != nil {
		m.themeSaid(fmt.Sprintf("theme: %s for this session only: %s", msg.theme, oneLine(msg.err.Error())), false)
		return
	}
	m.themeSaid(fmt.Sprintf("theme: %s, kept for the next run", msg.theme), true)
}

const themeWord = "theme: "

// themeSaid says what came of a choice, and why it is not painted where it is not.
func (m *consoleModel) themeSaid(said string, ok bool) {
	m.themeNote, m.themeKept = said, ok
	if held := m.themeHeld(); held != "" {
		said, ok = said+"; "+held, false
	}
	m.outcome, m.outcomeOK = said, ok
}

// askTruecolor asks the terminal itself whether it takes 24-bit colour, when
// its environment said less: ssh drops COLORTERM, and a terminal that
// answers is drawn in its own colours, not the nearest of 256.
func (m *consoleModel) askTruecolor() tea.Cmd {
	if m.profile <= colorprofile.NoTTY || m.profile >= colorprofile.TrueColor {
		return nil
	}
	return tea.Batch(tea.RequestCapability("RGB"), tea.RequestCapability("Tc"))
}

// capability takes the terminal's answer to askTruecolor. Bubble Tea upgrades
// on a bare RGB or Tc only, and xterm, among others, answers RGB with its
// bits, RGB=8/8/8: the console tells the program, whose renderer takes the
// profile as the console does.
func (m *consoleModel) capability(content string) tea.Cmd {
	name, _, _ := strings.Cut(content, "=")
	if name != "RGB" && name != "Tc" || m.profile <= colorprofile.NoTTY || m.profile >= colorprofile.TrueColor {
		return nil
	}
	return func() tea.Msg { return tea.ColorProfileMsg{Profile: colorprofile.TrueColor} }
}

// colourProfile takes the profile the program reports, when it is more than
// the console drew for: never less, and never colour where it was off.
func (m *consoleModel) colourProfile(p colorprofile.Profile) {
	if m.profile <= colorprofile.NoTTY || p <= m.profile {
		return
	}
	held := m.themeHeld()
	m.profile = p
	m.repaint()
	if m.notice == held {
		m.notice = m.themeHeld()
	}
	if strings.HasPrefix(m.outcome, themeWord) {
		// Said again of the terminal as it is now.
		m.themeSaid(m.themeNote, m.themeKept)
	}
}

// heard drops the notice once the operator has acted: after the key or click,
// so a click lands on the rows it was aimed at.
func (m *consoleModel) heard() { m.notice = "" }

// themeDoes is what each theme draws, as its row spells it out.
var themeDoes = map[theme.ConsoleTheme]string{
	theme.ThemeDark:  "paints a dark background",
	theme.ThemeLight: "paints a light background",
}
