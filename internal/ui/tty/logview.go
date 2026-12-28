package tty

import (
	"errors"
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
)

// The log view (spec 0086 row 21): what is read line by line, over the list and
// the detail together, the places beside it. Esc is back where it was opened.

type logKind int

const (
	// logService is a service's log, or with no service every one's of an
	// installation.
	logService logKind = iota
	// logRun is what the command in place printed.
	logRun
	// logDryRun is the dry run as it was printed.
	logDryRun
	// logDoctor is doctor's whole report.
	logDoctor
)

type logView struct {
	kind             logKind
	product, service string
	// run is the command a run's log is of: another may take its place.
	run    *running
	scroll int
	// end keeps the last line in sight as lines are added, until it is
	// scrolled away from.
	end bool
}

// openLog shows a log in full, at its end where that is what is new.
func (m *consoleModel) openLog(v logView) tea.Cmd {
	v.end = v.kind == logService || v.kind == logRun
	m.nav.log, m.nav.search, m.outcome = &v, "", ""
	return m.readLogAgain()
}

// readServiceLog opens service's log in product, "" every service's: asking for a
// log is the request it is read on. Product need not be the scope.
func (m *consoleModel) readServiceLog(product, service string) tea.Cmd {
	if product == "" {
		return nil
	}
	return m.openLog(logView{kind: logService, product: product, service: service})
}

// readLogAgain reads what the log view shows again, where that is a read.
func (m *consoleModel) readLogAgain() tea.Cmd {
	switch v := m.nav.log; v.kind {
	case logService:
		return m.requestOf(v.product, panelLogs)
	case logDoctor:
		if _, ok := m.peek(panelKey{v.product, panelDoctor}).value.(ops.DoctorReport); !ok {
			return m.requestOf(v.product, panelDoctor)
		}
	}
	return nil
}

func (m *consoleModel) closeLog() { m.nav.log, m.nav.search = nil, "" }

// logHeld is the read of the service's log v shows, without what is kept of another
// service's, its error too.
func (m *consoleModel) logHeld(v *logView) observation {
	o := *m.peek(panelKey{v.product, panelLogs})
	if o.service != v.service {
		o.value, o.err = nil, nil
	}
	return o
}

// readShownLog reads the service's log shown where no read of it stands: it was
// refused, as on a terminal too small to draw it, or for want of a place. One that
// failed is left to r.
func (m *consoleModel) readShownLog() tea.Cmd {
	v := m.nav.log
	if v == nil || v.kind != logService {
		return nil
	}
	o := m.logHeld(v)
	if o.value != nil || o.err != nil && !errors.Is(o.err, errReadsOut) {
		return nil
	}
	return m.requestOf(v.product, panelLogs)
}

// logText is what the log view shows: its title, what its read says of itself,
// and its lines, as they were printed.
func (m *consoleModel) logText(width int) (title, right string, lines []string) {
	p, v := m.palette, m.nav.log
	text := func(ls []string) {
		for _, l := range ls {
			lines = append(lines, p.Text(clean(l)))
		}
	}
	switch v.kind {
	case logRun:
		title = "What " + clean(v.run.action.Label) + " printed"
		if v.run.product != m.selected && v.run.product != "" {
			title += " in " + clean(v.run.product)
		}
		text(v.run.log.all())
	case logDryRun:
		title = "The dry run, as printed"
		text(strings.Split(strings.TrimRight(m.acting.review.Plan, "\n"), "\n"))
	case logDoctor:
		title = "Doctor's report"
		o := m.peek(panelKey{v.product, panelDoctor})
		right = m.freshness(o, "")
		lines = m.state(o, "not run yet")
		if d, ok := o.value.(ops.DoctorReport); ok {
			lines = append(lines, m.doctorLines(d, width, true)...)
		}
	default:
		title = "Every service's log"
		if v.service != "" {
			title = clean(v.service) + "'s log"
		}
		if v.product != m.selected {
			title += " in " + clean(v.product)
		}
		o := m.logHeld(v)
		tail, ok := o.value.(logTail)
		if ok {
			// Of the read itself: a copy of it has no time.
			right = m.freshness(m.peek(panelKey{v.product, panelLogs}), "")
		}
		lines = m.state(&o, "not read yet")
		if ok && strings.TrimSpace(tail.text) == "" {
			lines = append(lines, p.Secondary("no lines in the log"))
		} else if ok {
			st, _ := m.statusOf(v.product)
			text(unprefixed(v.service, containersOf(st.Services, v.service), strings.Split(strings.TrimRight(clean(tail.text), "\n"), "\n")))
		}
	}
	return title, right, lines
}

// logLines are the log view's lines, each wrapped to width.
func (m *consoleModel) logLines(width int) []string {
	_, _, lines := m.logText(width)
	return wrapped(lines, width)
}

// wrapped is lines, each on as many rows as it needs: one cut off would hide the
// end of an error or a hint. The rest of a fact's value stands under its start.
func wrapped(lines []string, width int) []string {
	var out []string
	for _, l := range lines {
		l, fact := strings.CutPrefix(l, factMark)
		if ui.Width(l) <= width {
			out = append(out, l)
			continue
		}
		if value := ansi.Cut(l, factW, ui.Width(l)); fact && width >= 3*factW {
			for i, part := range strings.Split(lipgloss.Wrap(value, width-factW, ""), "\n") {
				label := strings.Repeat(" ", factW)
				if i == 0 {
					label = ansi.Cut(l, 0, factW)
				}
				out = append(out, label+part)
			}
			continue
		}
		out = append(out, strings.Split(lipgloss.Wrap(l, max(1, width), ""), "\n")...)
	}
	return out
}

// logCopy is what y copies: the log as it was printed.
func (m *consoleModel) logCopy() string {
	switch v := m.nav.log; v.kind {
	case logRun:
		return strings.Join(v.run.log.all(), "\n")
	case logDryRun:
		return m.acting.review.Plan
	case logService:
		tail, _ := m.logHeld(v).value.(logTail)
		return tail.text
	}
	_, _, lines := m.logText(1 << 10)
	return stripped(strings.Join(lines, "\n"))
}

// logRows are the rows the log's lines have.
func (m *consoleModel) logRows() int {
	lay := m.layout()
	return max(1, lay.list.h-len(m.listTop(lay.list)))
}

// logColumn is the log in r, from where it is scrolled to.
func (m *consoleModel) logColumn(r rect) []string {
	out := m.listTop(r)
	lines, v := m.logLines(r.w-4), m.nav.log
	height := max(0, r.h-len(out))
	// Held to its end where it is drawn, and not in the view: a match on the last
	// page is past that, and the next one is after it.
	at := v.scroll
	if v.end {
		at = len(lines)
	}
	for _, l := range scrolled(lines, &at, height) {
		out = append(out, "  "+l)
	}
	return out
}

// scrollLog moves the log by step lines, and lets go of its end, or takes it again.
func (m *consoleModel) scrollLog(step int) {
	v := m.nav.log
	last := max(0, len(m.logLines(m.layout().list.w-4))-m.logRows())
	at := min(last, v.scroll)
	if v.end {
		at = last
	}
	v.scroll = max(0, min(last, at+step))
	v.end = v.scroll == last && (v.kind == logService || v.kind == logRun)
}

// logKey is a key while a log is shown. Those that go somewhere else close it.
func (m *consoleModel) logKey(k string) tea.Cmd {
	km := m.keys()
	switch {
	case matches(k, km.up):
		m.scrollLog(-1)
	case matches(k, km.down):
		m.scrollLog(1)
	case matches(k, km.pageUp):
		m.scrollLog(-m.logRows())
	case matches(k, km.pageDown):
		m.scrollLog(m.logRows())
	case matches(k, km.halfUp):
		m.scrollLog(-max(1, m.logRows()/2))
	case matches(k, km.halfDown):
		m.scrollLog(max(1, m.logRows()/2))
	case matches(k, km.top):
		m.scrollLog(-1 << 20)
	case matches(k, km.bottom):
		m.scrollLog(1 << 20)
	case matches(k, km.filter):
		m.nav.input, m.nav.typed = inputSearch, ""
	case matches(k, km.nextMatch):
		m.jumpMatch(1)
	case matches(k, km.prevMatch):
		m.jumpMatch(-1)
	case matches(k, km.copy):
		if text := m.logCopy(); text != "" {
			said := "copied the log"
			switch m.nav.log.kind {
			case logDryRun:
				said = "copied the dry run"
			case logDoctor:
				said = "copied doctor's report"
			}
			return m.copyAs(said, text)
		}
	case matches(k, km.refresh), matches(k, km.logs) && m.nav.log.kind == logService:
		if m.nav.log.kind == logDoctor {
			return m.requestOf(m.nav.log.product, panelDoctor)
		}
		return m.readLogAgain()
	case matches(k, km.back):
		m.closeLog()
	case matches(k, km.quit):
		return m.quit()
	case m.held() == nil && (matches(k, km.views) || matches(k, km.doctor) || matches(k, km.palette) || matches(k, km.jump) || matches(k, km.help)):
		m.closeLog()
		return m.key(k)
	}
	return nil
}

// logTitle is the log's name, with what a search in it found.
func (m *consoleModel) logTitle() (left, right string) {
	p := m.palette
	title, right, _ := m.logText(1 << 10)
	left = p.Bold(title)
	if m.nav.search != "" {
		left += "   " + p.Secondary("/"+clean(m.nav.search)+"  "+m.searchWhere())
	}
	if a := m.held(); a != nil && a.note != "" {
		left += "   " + p.OK(clean(a.note))
	} else if m.outcome != "" {
		left += "   " + m.outcomeLine()
	}
	if n := len(m.logLines(max(1, m.layout().list.w-4))); right == "" && n > 0 {
		right = p.Secondary(fmt.Sprintf("%d lines", n))
	}
	return left, right
}

// logOf says k is the read of the log shown, which no selection owns.
func (m *consoleModel) logOf(k panelKey) bool {
	v := m.nav.log
	return v != nil && v.kind == logService && k.panel == panelLogs && k.product == v.product
}
