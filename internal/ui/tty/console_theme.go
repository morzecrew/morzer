package tty

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/morzecrew/morzer/internal/ui/theme"
)

// The console's theme (RFC 0083 decision 10, as amended): the terminal's own
// background, or a dark or light one the console paints, chosen in the ctrl+p
// palette and kept for the next run where the console can write.

// startTheme starts the console in the theme load reads: system, and said
// under the header, when it cannot be read or this terminal cannot paint it.
func (m *consoleModel) startTheme(load func() (theme.ConsoleTheme, error)) {
	m.choice = theme.ThemeSystem
	if load != nil {
		t, err := load()
		if err != nil {
			m.notice = "can't read the saved theme: " + oneLine(err.Error())
		} else {
			m.choice = t
		}
	}
	m.repaint()
	if held := m.themeHeld(); held != "" {
		m.notice = held
	}
}

// repaint draws the console in its theme, on the terminal as last reported.
func (m *consoleModel) repaint() {
	m.palette = theme.NewConsole(m.choice, m.palette.Unicode, m.dark, m.profile)
}

// themeHeld is why the theme chosen is not painted: dark and light need 256
// colours. Empty when it is, or is system.
func (m *consoleModel) themeHeld() string {
	if m.choice == theme.ThemeSystem || m.palette.Painted {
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
	n := m.choices.Add(1)
	if m.saveTheme == nil {
		m.themeNoted(n, fmt.Sprintf("theme: %s for this session only", t), true)
		return nil
	}
	m.themeNoted(n, "theme: "+string(t), false)
	save := m.saveTheme
	return func() tea.Msg {
		m.saving.Lock()
		defer m.saving.Unlock()
		if m.choices.Load() != n || m.savedN == n {
			return nil // a later choice keeps its own, or the way out kept this
		}
		m.savedN = n
		return themeSavedMsg{theme: t, n: n, err: save(t)}
	}
}

// flushTheme keeps the last choice when the console has ended before its
// save ran: Bubble Tea does not wait for a command on its way out. Called
// once the program has returned, so the choice is no longer changing.
func (m *consoleModel) flushTheme() {
	m.saving.Lock()
	defer m.saving.Unlock()
	if n := m.choices.Load(); m.saveTheme != nil && n != m.savedN {
		m.savedN = n
		_ = m.saveTheme(m.choice) // nobody is left to tell
	}
}

// themeSaved says whether a theme was kept, where the palette's note is
// still that choice's: a later choice, a copy, or a palette opened since
// keeps its own.
func (m *consoleModel) themeSaved(msg themeSavedMsg) {
	if a := m.acting; a == nil || !a.themeNote || a.themeN != msg.n {
		return
	}
	if msg.err != nil {
		m.themeNoted(msg.n, fmt.Sprintf("theme: %s for this session only: %s", msg.theme, oneLine(msg.err.Error())), true)
		return
	}
	m.themeNoted(msg.n, fmt.Sprintf("theme: %s, kept for the next run", msg.theme), false)
}

// themeNoted puts the note of the n-th choice in the palette, if it is open.
func (m *consoleModel) themeNoted(n int64, note string, warn bool) {
	if a := m.acting; a != nil {
		a.note, a.noteWarn, a.themeNote, a.themeN = note, warn, true, n
	}
}

// askTruecolor asks the terminal itself whether it takes 24-bit colour, when
// its environment said less: sudo and ssh drop COLORTERM, and a terminal that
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
}

// heard drops the notice once the operator has acted: after the key or click,
// so a click lands on the rows it was aimed at.
func (m *consoleModel) heard() { m.notice = "" }
