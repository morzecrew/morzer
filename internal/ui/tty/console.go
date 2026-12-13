package tty

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// ConsoleReads are everything `morzer tui` can do to a machine: read it.
//
// Functions rather than dependencies, as Watch takes its Refresh, so the
// console holds no store, adapter or engine and has nothing it could write
// with (RFC 0073 decision 4). The string is a product name the inventory
// returned; the operator never types one.
type ConsoleReads struct {
	Inventory func(context.Context) ([]ops.InstallationEntry, error)
	Status    func(context.Context, string) (ops.Status, error)
	Releases  func(context.Context, string) ([]ops.ReleaseEntry, error)
	Backups   func(context.Context, string) ([]ports.BackupRef, error)
	History   func(context.Context, string) (ops.History, error)
	Services  func(context.Context, string) ([]ports.ServiceState, error)
	// Logs is the end of each service's log, bounded and scrubbed. Read
	// only on request, as Doctor is (§5.4).
	Logs   func(context.Context, string) (string, error)
	Doctor func(context.Context, string) (ops.DoctorReport, error)
	Config func(context.Context, string) (ConsoleConfig, error)
	Sync   func(context.Context, string) (ops.SyncStatusReport, error)
	// Fleet reads the rows on the installation's own targets, verified
	// against the roster the console was given (§5.9, decision 15).
	Fleet func(context.Context, string) (ops.FleetReport, error)
}

// ConsoleConfig is the configuration panel: `config diff`, `config list` and
// `config settings`, each drawn by its own view, the drift first because it is
// the finding.
type ConsoleConfig struct {
	Drift      ops.ConfigDiffReport
	Parameters ops.ConfigReport
	Settings   ops.SettingsReport
}

// ConsoleOptions configure one console session.
type ConsoleOptions struct {
	Output io.Writer
	Input  io.Reader
	Theme  *theme.Theme
	Reads  ConsoleReads
	// Act hands an action to its command; zero, the console only observes.
	Act ConsoleAct
	// Select is the installation shown first, when the operator named one.
	Select string
}

// The refresh cadence of RFC 0073 §5.4. Defaults, not settings.
const (
	consoleTick    = 2 * time.Second  // the selected installation's status, as Watch
	consoleSlow    = 10 * time.Second // the inventory, and a visible list panel
	consoleTimeout = 10 * time.Second // one read
	// doctor's read: a bundle's own checks may take five minutes together, and
	// doctor's probes up to two more (the registry 30 s, images 60 s, health 30 s)
	consoleDoctor  = domain.MaxPreflightTotal + 2*time.Minute
	consoleFleet   = 2 * time.Minute  // the fleet's read: every row on every target
	consoleGrace   = 10 * time.Second // past its deadline, a read gives back its place
	consoleMaxRead = 4                // at most this many reads at once
	consoleList    = 26               // the installation list's width
	consoleWide    = 100              // two panes from this width
	consoleMinW    = 60
	consoleMinH    = 16
)

type panelKind int

const (
	panelOverview panelKind = iota
	panelReleases
	panelBackups
	panelHistory
	panelServices
	panelLogs
	panelDoctor
	panelConfig
	panelSync
	panelFleet
)

var panelNames = [...]string{"Overview", "Releases", "Backups", "History", "Services", "Logs", "Doctor", "Config", "Sync", "Fleet"}

// onRequest says a panel is read only when the operator asks, with r while it
// is shown: never on opening it, a tick or a selection (§5.4).
func onRequest(kind panelKind) bool {
	return kind == panelLogs || kind == panelDoctor || kind == panelFleet
}

// Console runs the operator console until the operator quits.
//
// The second alt-screen program, beside Watch and for the same reason: an
// observation has no scrollback worth keeping. Like Watch it observes and never
// acts. No key starts an operation; those are commands, they take the lock and
// they journal.
func Console(ctx context.Context, opts ConsoleOptions) error {
	// Cut from the root's cancellation. A command given the terminal runs in
	// the console's process group, so an operator's Ctrl+C reaches both, and
	// the command owns it (§5.8): the signal that cancels the root must not
	// end the console under it. Bubble Tea ignores signals while a command
	// has the terminal, and outside that ends the program on SIGINT and
	// SIGTERM itself.
	run := context.WithoutCancel(ctx)
	opts.Theme.Resolve()
	model := newConsoleModel(run, opts)
	defer model.cancel()
	program := tea.NewProgram(model,
		tea.WithOutput(opts.Output),
		tea.WithInput(opts.Input),
		tea.WithContext(run),
	)
	if _, err := program.Run(); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

// observation is what one panel knows: its last good reading and when it was
// taken, kept apart from the last attempt and its error, so a failed refresh
// shows as stale rather than replacing what was known (decision 7).
type observation struct {
	value   any
	ok      time.Time
	err     error
	tried   time.Time
	pending bool
	slot    int
	// bound is how long the read in flight was given, and asked how many
	// commands had been handed the terminal when it was asked for.
	bound time.Duration
	asked int
}

type panelKey struct {
	product string
	panel   panelKind
}

type consoleModel struct {
	ctx    context.Context
	cancel context.CancelFunc
	theme  *theme.Theme
	reads  ConsoleReads
	act    ConsoleAct
	now    func() time.Time

	width, height int

	inventory observation
	entries   []ops.InstallationEntry
	cursor    int

	// selected is the installation shown, and gen counts selections, and
	// installations replaced under the selected name, so a read for the
	// previous one is discarded when it lands (decision 5's "no late result
	// replaces another installation's").
	selected string
	chosen   bool
	gen      int
	// handovers counts commands handed the terminal: a read asked for
	// before one is dropped when it lands, and read again.
	handovers int
	selCtx    context.Context
	selStop   context.CancelFunc

	panel panelKind
	// panelFoc is which pane the keys move, and on a narrow terminal the
	// one shown.
	panelFoc bool
	help     bool
	scroll   int
	panels   map[panelKey]*observation
	ids      map[string]string
	// slots are the reads counted against the four, by number. A read
	// leaves when it returns, or when it outlives its deadline by
	// consoleGrace (decision 23).
	slots    map[int]bool
	nextSlot int

	// acting is an action being chosen or reviewed, and outcome how the
	// last command handed the terminal ended.
	acting    *acting
	actGen    int
	outcome   string
	outcomeOK bool
}

type consoleTickMsg time.Time

// slotExpiredMsg says a read has outlived its deadline by consoleGrace.
type slotExpiredMsg int

type inventoryMsg struct {
	slot    int
	entries []ops.InstallationEntry
	err     error
	at      time.Time
}

type panelMsg struct {
	slot  int
	key   panelKey
	gen   int
	value any
	err   error
	at    time.Time
}

func newConsoleModel(ctx context.Context, opts ConsoleOptions) *consoleModel {
	ctx, cancel := context.WithCancel(ctx)
	m := &consoleModel{
		ctx:    ctx,
		cancel: cancel,
		theme:  opts.Theme,
		reads:  opts.Reads,
		act:    opts.Act,
		now:    time.Now,
		panels: map[panelKey]*observation{},
		slots:  map[int]bool{},
		ids:    map[string]string{},
	}
	if opts.Select != "" {
		m.selected, m.chosen = opts.Select, true
	}
	m.selCtx, m.selStop = context.WithCancel(ctx)
	return m
}

func (m *consoleModel) Init() tea.Cmd {
	return tea.Batch(m.readInventory(), m.readVisible(true), m.tick())
}

func (m *consoleModel) tick() tea.Cmd {
	return tea.Tick(consoleTick, func(t time.Time) tea.Msg { return consoleTickMsg(t) })
}

// start runs one read off the update loop, unless that read is already in
// flight or four are. A read that ignores its deadline keeps its panel's
// in-flight mark until it returns, so a wedged daemon is never asked twice,
// but gives back its place among the four consoleGrace after the deadline, so
// four of them cannot stop every other read (decision 23).
func (m *consoleModel) start(o *observation, bound time.Duration, read func(slot int) tea.Msg) tea.Cmd {
	if o.pending || len(m.slots) >= consoleMaxRead {
		return nil
	}
	m.nextSlot++
	slot := m.nextSlot
	m.slots[slot] = true
	o.pending, o.tried, o.slot, o.bound, o.asked = true, m.now(), slot, bound, m.handovers
	return tea.Batch(
		func() tea.Msg { return read(slot) },
		tea.Tick(bound+consoleGrace, func(time.Time) tea.Msg { return slotExpiredMsg(slot) }),
	)
}

func (m *consoleModel) readInventory() tea.Cmd {
	ctx, read := m.ctx, m.reads.Inventory
	return m.start(&m.inventory, consoleTimeout, func(slot int) tea.Msg {
		c, cancel := context.WithTimeout(ctx, consoleTimeout)
		defer cancel()
		entries, err := read(c)
		return inventoryMsg{slot: slot, entries: entries, err: err, at: time.Now()}
	})
}

func (m *consoleModel) observation(k panelKey) *observation {
	o, ok := m.panels[k]
	if !ok {
		o = &observation{}
		m.panels[k] = o
	}
	return o
}

// readPanel reads one panel of the selected installation.
func (m *consoleModel) readPanel(kind panelKind) tea.Cmd {
	if m.selected == "" {
		return nil
	}
	k := panelKey{m.selected, kind}
	ctx, gen, reads := m.selCtx, m.gen, m.reads
	bound := consoleTimeout
	switch kind {
	case panelDoctor:
		bound = consoleDoctor
	case panelFleet:
		bound = consoleFleet
	}
	return m.start(m.observation(k), bound, func(slot int) tea.Msg {
		c, cancel := context.WithTimeout(ctx, bound)
		defer cancel()
		var (
			v   any
			err error
		)
		switch kind {
		case panelOverview:
			v, err = reads.Status(c, k.product)
		case panelReleases:
			v, err = reads.Releases(c, k.product)
		case panelBackups:
			v, err = reads.Backups(c, k.product)
		case panelHistory:
			v, err = reads.History(c, k.product)
		case panelServices:
			v, err = reads.Services(c, k.product)
		case panelLogs:
			v, err = reads.Logs(c, k.product)
		case panelDoctor:
			v, err = reads.Doctor(c, k.product)
		case panelConfig:
			v, err = reads.Config(c, k.product)
		case panelSync:
			v, err = reads.Sync(c, k.product)
		case panelFleet:
			v, err = reads.Fleet(c, k.product)
		}
		if err == nil {
			// A timeout is a failed read (§5.4), even when a report
			// came back: status records an unreachable runtime as
			// one of its problems.
			err = c.Err()
		}
		return panelMsg{slot: slot, key: k, gen: gen, value: v, err: err, at: time.Now()}
	})
}

// readVisible reads what is on screen: the status every tick, and a panel when
// it has never been read or its slow interval has passed, unless it is read
// only on request.
func (m *consoleModel) readVisible(force bool) tea.Cmd {
	if m.selected == "" {
		return nil
	}
	cmds := []tea.Cmd{m.readPanel(panelOverview)}
	if m.panel != panelOverview && !onRequest(m.panel) {
		o := m.observation(panelKey{m.selected, m.panel})
		if force || o.tried.IsZero() || m.now().Sub(o.tried) >= consoleSlow {
			cmds = append(cmds, m.readPanel(m.panel))
		}
	}
	return tea.Batch(cmds...)
}

func (m *consoleModel) selectProduct(product string) tea.Cmd {
	if product == m.selected {
		return nil
	}
	m.selStop()
	m.selCtx, m.selStop = context.WithCancel(m.ctx)
	m.selected, m.chosen = product, true
	m.gen++
	m.scroll = 0
	m.outcome = ""
	return m.readVisible(true)
}

func (m *consoleModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil

	case tea.KeyPressMsg:
		return m, m.key(msg.String())

	case offerMsg, reviewMsg, handOverMsg, handedBackMsg:
		return m, m.actUpdate(msg)

	case consoleTickMsg:
		cmds := []tea.Cmd{m.tick(), m.readVisible(false)}
		if m.now().Sub(m.inventory.tried) >= consoleSlow {
			cmds = append(cmds, m.readInventory())
		}
		return m, tea.Batch(cmds...)

	case slotExpiredMsg:
		delete(m.slots, int(msg))
		// The read is failed, and says so; it keeps its in-flight
		// mark until it returns, so it is still never asked twice.
		expired := func(o *observation) {
			if o.pending && o.slot == int(msg) {
				o.err = fmt.Errorf("no answer in %s", o.bound+consoleGrace)
			}
		}
		expired(&m.inventory)
		for _, o := range m.panels {
			expired(o)
		}
		return m, nil

	case inventoryMsg:
		delete(m.slots, msg.slot)
		m.inventory.pending = false
		if m.inventory.asked != m.handovers {
			// Asked before a command the console handed over.
			return m, nil
		}
		if msg.err != nil {
			m.inventory.err = msg.err
			return m, nil
		}
		m.inventory.err, m.inventory.ok, m.inventory.value = nil, msg.at, true
		var under string
		if m.cursor < len(m.entries) {
			under = m.entries[m.cursor].Product
		}
		m.entries = msg.entries
		m.cursor = m.indexOf(under, m.cursor)
		if !m.chosen && len(m.entries) > 0 {
			return m, m.selectProduct(m.entries[0].Product)
		}
		return m, nil

	case panelMsg:
		delete(m.slots, msg.slot)
		o := m.observation(msg.key)
		o.pending = false
		if msg.gen != m.gen || o.asked != m.handovers {
			// Read for an installation no longer selected, under a
			// cancelled context, or before a command the console
			// handed over: either answer may be stale by the time it is
			// looked at. A panel it left with nothing read is unread
			// again, not `reading…`.
			if o.value == nil && o.err == nil {
				o.tried = time.Time{}
			}
			return m, nil
		}
		if msg.err != nil {
			o.err = msg.err
			return m, nil
		}
		if s, ok := msg.value.(ops.Status); ok {
			m.sameInstallation(msg.key.product, s.InstallationID)
			o = m.observation(msg.key)
		}
		o.value, o.ok, o.err = msg.value, msg.at, nil
		return m, nil
	}
	return m, nil
}

// sameInstallation drops what was read about a product when the installation
// answering to its name is a different one: removed and initialised again.
func (m *consoleModel) sameInstallation(product, id string) {
	if prev, seen := m.ids[product]; seen && prev != id {
		for k, o := range m.panels {
			switch {
			case k.product != product:
			case o.pending:
				// A read still out keeps its place, so the panel is
				// not asked twice; the new gen discards it on landing.
				m.panels[k] = &observation{pending: true, slot: o.slot, bound: o.bound}
			default:
				delete(m.panels, k)
			}
		}
		m.gen++
		m.scroll = 0
	}
	m.ids[product] = id
}

func (m *consoleModel) indexOf(product string, fallback int) int {
	for i, e := range m.entries {
		if e.Product == product {
			return i
		}
	}
	return max(0, min(fallback, len(m.entries)-1))
}

func (m *consoleModel) wide() bool { return m.width >= consoleWide }

// panelShown says the panel is on screen: beside the list, or in its place on
// a narrow terminal, and not under the help or a terminal too small to draw it.
func (m *consoleModel) panelShown() bool {
	fits := m.width >= consoleMinW && m.height >= consoleMinH
	return fits && !m.help && (m.wide() || m.panelFoc)
}

func (m *consoleModel) key(k string) tea.Cmd {
	if m.acting != nil {
		return m.actKey(k)
	}
	switch k {
	case "q", "ctrl+c":
		return tea.Quit
	case "a":
		return m.openAct()
	case "?":
		m.help = !m.help
		return nil
	case "esc":
		switch {
		case m.help:
			m.help = false
		case m.panelFoc:
			m.panelFoc = false
		}
		return nil
	case "r":
		var request tea.Cmd
		if onRequest(m.panel) && m.panelShown() && m.selected != "" {
			// The request: doctor, or the logs, for the installation
			// shown. Started first, so the refreshes r also asks for
			// cannot take its place among the four; with every place
			// held by a read already out, the panel says why nothing ran.
			request = m.readPanel(m.panel)
			switch o := m.observation(panelKey{m.selected, m.panel}); {
			case request != nil:
				o.err = nil // what the last request met is not this one's
			case !o.pending:
				o.err = fmt.Errorf("%d reads are out; r again once one returns", consoleMaxRead)
			}
		}
		return tea.Batch(request, m.readInventory(), m.readVisible(true))
	case "tab", "shift+tab":
		m.panelFoc = !m.panelFoc
		return nil
	case "enter":
		if len(m.entries) == 0 {
			return nil
		}
		cmd := m.selectProduct(m.entries[m.cursor].Product)
		if !m.wide() {
			m.panelFoc = true
		}
		return cmd
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		m.panel, m.scroll = panelKind(k[0]-'1'), 0
		return m.readVisible(false)
	case "0":
		m.panel, m.scroll = panelFleet, 0
		return nil
	case "up", "k", "down", "j":
		step := 1
		if k == "up" || k == "k" {
			step = -1
		}
		if m.panelFoc {
			m.scroll = max(0, min(len(m.panelBody(m.panelWidth()))-1, m.scroll+step))
			return nil
		}
		if len(m.entries) == 0 {
			return nil
		}
		m.cursor = max(0, min(len(m.entries)-1, m.cursor+step))
	}
	return nil
}

// View is the console's frame, drawn on the alternate screen.
func (m *consoleModel) View() tea.View {
	v := tea.NewView(m.content())
	v.AltScreen = true
	return v
}

func (m *consoleModel) content() string {
	t := m.theme
	if m.width == 0 {
		return "\n  " + t.Dim("reading the machine…") + "\n"
	}
	if m.width < consoleMinW || m.height < consoleMinH {
		return fmt.Sprintf("\n  %s\n", t.Warn(fmt.Sprintf(
			"the console needs %dx%d; this terminal is %dx%d", consoleMinW, consoleMinH, m.width, m.height)))
	}

	bodyH := m.height - 2
	var body []string
	switch {
	case m.acting != nil:
		body = fit(m.actLines(), m.width, bodyH)
	case m.help:
		body = fit(m.helpLines(), m.width, bodyH)
	case m.wide():
		left := fit(m.listLines(bodyH), consoleList, bodyH)
		right := fit(m.panelLines(m.panelWidth()), m.panelWidth(), bodyH)
		body = make([]string, bodyH)
		for i := range body {
			body[i] = left[i] + " " + t.Dim("│") + " " + right[i]
		}
	case m.panelFoc:
		body = fit(m.panelLines(m.width), m.width, bodyH)
	default:
		body = fit(m.listLines(bodyH), m.width, bodyH)
	}

	header := t.Bold(" morzer") + t.Dim(" · installations")
	mode := t.Dim("OBSERVE ")
	if m.acting != nil {
		mode = t.Warn("ACT ")
	}
	header += strings.Repeat(" ", max(1, m.width-ui.Width(header)-ui.Width(mode))) + mode
	keys := " j/k move · Tab focus · Enter select · 0-9 panel · r refresh"
	if m.act.Offer != nil {
		keys += " · a act"
	}
	keys += " · ? help"
	if m.acting != nil {
		// An open action takes only its own keys, which it names itself.
		keys = " j/k move · Esc close"
	}
	footer := t.Dim(keys + " · q quit")
	return header + "\n" + strings.Join(body, "\n") + "\n" + fit([]string{footer}, m.width, 1)[0]
}

// listLines is the list for a pane height rows tall.
func (m *consoleModel) listLines(height int) []string {
	t := m.theme
	lines := []string{m.heading("INSTALLATIONS", !m.panelFoc)}
	switch {
	case m.inventory.value == nil && m.inventory.err != nil:
		return append(lines, t.Fail(t.Symbols.Fail+" cannot list"))
	case m.inventory.value == nil:
		return append(lines, t.Dim("reading…"))
	}
	// A failed refresh first, where no length of list pushes it off.
	if m.inventory.err != nil {
		lines = append(lines, t.Warn("stale: "+clean(m.inventory.err.Error())))
	}
	if len(m.entries) == 0 {
		return append(lines, t.Dim("none on this machine"))
	}
	// The rows that fit, from where the cursor is still among them, so the
	// installation Enter opens is on screen.
	room := max(1, height-len(lines))
	first := max(0, m.cursor-room+1)
	for i := first; i < min(len(m.entries), first+room); i++ {
		e := m.entries[i]
		cursor := "  "
		if i == m.cursor {
			cursor = t.Active(t.Symbols.Active) + " "
		}
		name := clean(e.Product)
		if e.Product == m.selected {
			name = t.Bold(name)
		}
		var mark string
		switch {
		case e.Skipped:
			mark = " " + t.Warn("? skipped")
		case e.Problem != "":
			mark = " " + t.Fail(t.Symbols.Fail+" unreadable")
		case e.Stopped != nil:
			mark = " " + t.Dim("stopped")
		}
		lines = append(lines, cursor+name+mark)
	}
	return lines
}

func (m *consoleModel) panelLines(width int) []string {
	t := m.theme
	if m.selected == "" {
		if m.inventory.value == nil && m.inventory.err != nil {
			return []string{t.Fail(t.Symbols.Fail + " cannot list the installations: " + clean(m.inventory.err.Error()))}
		}
		return []string{t.Dim("select an installation")}
	}
	lines := []string{m.heading(clean(m.selected), m.panelFoc)}
	if m.outcome != "" {
		if m.outcomeOK {
			lines = append(lines, t.OK(clean(m.outcome)))
		} else {
			lines = append(lines, t.Fail(clean(m.outcome)))
		}
	}
	// The tabs, on as many rows as the pane needs, so none is cut off.
	var row string
	for i, name := range panelNames {
		label := fmt.Sprintf("%d %s", (i+1)%10, name)
		if panelKind(i) == m.panel {
			// Bracketed as well as highlighted: with colour off, the
			// brackets are what says which panel this is (§5.6).
			label = "[" + label + "]"
		}
		if row != "" && ui.Width(row)+2+ui.Width(label) > width {
			lines, row = append(lines, row), ""
		}
		if row != "" {
			row += "  "
		}
		if panelKind(i) == m.panel {
			row += t.Highlight(label)
		} else {
			row += t.Dim(label)
		}
	}
	lines = append(lines, row)

	o := m.peek(panelKey{m.selected, m.panel})
	switch {
	case onRequest(m.panel) && o.tried.IsZero() && !o.pending && o.err == nil:
		// Never asked for. A read kept from a replaced installation
		// still shows, and then its expiry: r starts no other while
		// it is out.
		lines = append(lines, t.Dim(map[panelKind]string{
			panelLogs:   "not read: r reads the end of each service's log",
			panelDoctor: "not run: r runs doctor here",
			panelFleet:  "not read: r reads the fleet's rows off this installation's targets",
		}[m.panel]), "")
	default:
		lines = append(lines, m.freshness(o), "")
	}
	body := m.panelBody(width)
	return append(lines, body[min(m.scroll, max(0, len(body)-1)):]...)
}

// heading names a pane, marked when it is the one the keys move, and not by
// colour alone (RFC 0073 §5.6).
func (m *consoleModel) heading(name string, focused bool) string {
	if focused {
		return m.theme.Highlight(m.theme.Symbols.Active + " " + name)
	}
	return m.theme.Bold("  " + name)
}

// panelBody is the selected panel's reports, each drawn by its registered view
// at the pane's width, or nothing before its first good read. A log is text,
// shown as `logs` prints it.
func (m *consoleModel) panelBody(width int) []string {
	o := m.peek(panelKey{m.selected, m.panel})
	if o.value == nil {
		return nil
	}
	reports := []any{o.value}
	if c, ok := o.value.(ConsoleConfig); ok {
		reports = []any{c.Drift, c.Parameters, c.Settings}
	}
	var lines []string
	for i, report := range reports {
		if i > 0 {
			lines = append(lines, "")
		}
		text, ok := report.(string)
		if !ok {
			buf := &sizedBuffer{width: width}
			if err := ui.Render(buf, ui.ModeRich, m.theme, report); err != nil {
				return []string{m.theme.Fail(err.Error())}
			}
			text = buf.String()
			if d, ok := report.(ops.ConfigDiffReport); ok {
				// And what `config diff` says beneath its diffs, on
				// stderr: whether anything drifted, and why lines
				// are withheld.
				text = strings.TrimPrefix(strings.TrimRight(text, "\n")+"\n"+d.Summary(), "\n")
			}
		} else if text == "" {
			text = m.theme.Dim("no lines in the log")
		}
		lines = append(lines, strings.Split(strings.TrimRight(clean(text), "\n"), "\n")...)
	}
	return lines
}

// peek is a panel's observation for drawing: never stored, so View changes
// nothing it reads.
func (m *consoleModel) peek(k panelKey) *observation {
	if o, ok := m.panels[k]; ok {
		return o
	}
	return &observation{}
}

// panelWidth is how wide the panel is drawn on this terminal.
func (m *consoleModel) panelWidth() int {
	if m.wide() {
		return m.width - consoleList - 3
	}
	return m.width
}

// freshness says how old a panel is, and why, so a failed read never looks like
// a fresh one and an unread panel never looks like an empty one.
func (m *consoleModel) freshness(o *observation) string {
	t := m.theme
	switch {
	case o.value == nil && o.err != nil:
		return t.Fail(t.Symbols.Fail + " could not read: " + clean(o.err.Error()))
	case o.value == nil:
		return t.Dim("reading…")
	case o.err != nil:
		return t.Warn("read "+o.ok.Format("15:04:05")+" · stale: ") + t.Warn(clean(o.err.Error()))
	case o.pending:
		return t.Dim("read " + o.ok.Format("15:04:05") + " · refreshing")
	}
	return t.Dim("read " + o.ok.Format("15:04:05"))
}

func (m *consoleModel) helpLines() []string {
	t := m.theme
	return []string{
		t.Bold("KEYS"),
		"",
		"  ↑/↓, j/k        move in the list, or scroll the panel",
		"  Tab, Shift+Tab  move focus between the list and the panel",
		"  Enter           show the installation under the cursor",
		"  1 to 9, 0       overview, releases, backups, history, services,",
		"                  logs, doctor, configuration, sync, fleet",
		"  r               read what is shown again; on the logs, doctor and",
		"                  fleet panels, the only thing that reads them",
		"  a               choose an update, rollback, backup or restart, review",
		"                  its dry run, and run the command with the terminal",
		"  Esc             close this help, or go back",
		"  q, Ctrl+C       quit",
		"",
		t.Dim("The console observes. Every change is a command: `morzer update`,"),
		t.Dim("`morzer rollback`, `morzer backup`, `morzer restart`, which take the"),
		t.Dim("lock and journal; a lets the console run one for you, as typed."),
		t.Dim("A panel's time is when it was last read; \"stale\" means the latest"),
		t.Dim("read failed and the panel shows the one before it."),
	}
}

var rowBreaks = strings.NewReplacer("\n", " ", "\t", " ")

// fit cuts lines to exactly height rows of exactly width cells.
func fit(lines []string, width, height int) []string {
	out := make([]string, height)
	for i := range out {
		var line string
		if i < len(lines) {
			// One row each: a line break or a tab kept from an error
			// or a report would split the pane across the other's.
			line = ansi.Truncate(rowBreaks.Replace(lines[i]), width, "…")
		}
		out[i] = line + strings.Repeat(" ", max(0, width-ui.Width(line)))
	}
	return out
}

// sizedBuffer is a pane: a writer that states its width, so a registered view
// draws for the pane rather than for the terminal (decision 20).
type sizedBuffer struct {
	bytes.Buffer
	width int
}

func (b *sizedBuffer) ScreenWidth() int { return b.width }

// clean keeps what a report may put on the console's screen: text, newlines,
// tabs and colour. Every other escape sequence and control character is
// dropped, so a journal entry or an error message carrying one cannot move the
// cursor, clear the screen or retitle the terminal.
func clean(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == 0x1b:
			i += escapeLen(s[i:], &b)
			continue
		case c == '\n' || c == '\t':
			b.WriteByte(c)
		case c < 0x20 || c == 0x7f:
		case c >= utf8.RuneSelf:
			r, size := utf8.DecodeRuneInString(s[i:])
			if r >= 0x80 && r <= 0x9f {
				// A C1 control: the eight-bit spelling of ESC and a
				// letter, so CSI and the string introducers carry a
				// sequence that is dropped with them.
				i += size + c1Len(s[i+size:], r)
				continue
			}
			b.WriteString(s[i : i+size])
			i += size
			continue
		default:
			b.WriteByte(c)
		}
		i++
	}
	return b.String()
}

// c1Len is the length of what follows the C1 control r: a CSI's parameters and
// final byte, or a control string up to its terminator.
func c1Len(s string, r rune) int {
	switch r {
	case 0x9b:
		for j := 0; j < len(s); j++ {
			if s[j] >= 0x40 && s[j] <= 0x7e {
				return j + 1
			}
		}
		return len(s)
	case 0x90, 0x98, 0x9d, 0x9e, 0x9f:
		for j := 0; j < len(s); j++ {
			switch {
			case s[j] == 0x07:
				return j + 1
			case strings.HasPrefix(s[j:], "\u009c"):
				return j + len("\u009c")
			case s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\':
				return j + 2
			}
		}
		return len(s)
	}
	return 0
}

// escapeLen is the length of the escape sequence at the start of s, writing it
// to b only when it sets colour.
func escapeLen(s string, b *strings.Builder) int {
	if len(s) < 2 {
		return len(s)
	}
	switch s[1] {
	case '[':
		for j := 2; j < len(s); j++ {
			switch c := s[j]; {
			case c >= 0x40 && c <= 0x7e:
				if c == 'm' && strings.Trim(s[2:j], "0123456789;:") == "" {
					b.WriteString(s[:j+1])
				}
				return j + 1
			case c < 0x20 || c > 0x7e:
				// A control inside a sequence, which a terminal acts on
				// where it stands: what came before is dropped, and the
				// control is cleaned as the byte it is.
				return j
			}
		}
		return len(s)
	case ']', 'P', '_', '^', 'X':
		for j := 2; j < len(s); j++ {
			if s[j] == 0x07 {
				return j + 1
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
		}
		return len(s)
	}
	return 2
}
