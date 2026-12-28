package tty

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// ConsoleReads are everything the console can do to a machine: read it.
//
// Functions rather than dependencies, as Watch takes its Refresh, so the
// console holds no store, adapter or engine and has nothing it could write
// with (RFC 0073 decision 4). The string is a product name the inventory
// returned; the operator never types one.
type ConsoleReads struct {
	Inventory func(context.Context) ([]ops.InstallationEntry, error)
	// Summary is one installation's row, from its state alone: it is read
	// for every installation, while only the selected one's runtime is
	// polled (RFC 0073 decision 6, RFC 0083 §5.3).
	Summary  func(context.Context, string) (ops.Summary, error)
	Status   func(context.Context, string) (ops.Status, error)
	Releases func(context.Context, string) ([]ops.ReleaseEntry, error)
	Backups  func(context.Context, string) ([]ports.BackupRef, error)
	History  func(context.Context, string) (ops.History, error)
	// Logs is the end of one service's log, or each service's with the
	// service "", bounded and scrubbed. Read only on request, as Doctor is.
	Logs   func(ctx context.Context, product, service string) (string, error)
	Doctor func(context.Context, string) (ops.DoctorReport, error)
	// Config is the configuration's values, from files alone, and Drift what the
	// files on disk and the services are against them, which asks the runtime.
	Config func(context.Context, string) (ConsoleConfig, error)
	Drift  func(context.Context, string) (ops.ConfigDiffReport, error)
	Sync   func(context.Context, string) (ops.SyncStatusReport, error)
	// Fleet reads the rows on the installation's own targets, verified
	// against the roster the console was given (RFC 0073 decision 15).
	Fleet func(context.Context, string) (ops.FleetReport, error)
	// Unset names the secrets the installation's release requires that
	// have no value: names only (spec 0083 p4#4).
	Unset func(context.Context, string) ([]string, error)
	// Manager asks whether a newer morzer is published (spec 0085 row 34):
	// asked, because the operator asked; unasked, at start, only where an
	// installation consented. Nil, and morzer is never checked.
	Manager func(ctx context.Context, asked bool) (ManagerFound, error)
}

// ConsoleOptions configure one console session.
type ConsoleOptions struct {
	Output io.Writer
	Input  io.Reader
	// Theme is the CLI's, for what the console shows of a command; the
	// console's own palette is derived from it.
	Theme *theme.Theme
	Reads ConsoleReads
	// Act hands an action to its command; zero, the console only observes.
	Act ConsoleAct
	// Setup is the setup screen's reads and its command; zero, the console
	// offers no setup (§5.6).
	Setup ConsoleSetup
	// Select is the installation shown first, when the operator named one.
	Select string
	// Host is the header's host strip, one fact a part: what the machine
	// is, as the CLI read it (RFC 0083 §5.3).
	Host []string
	// LoadTheme reads the theme kept for the console, "" where none is; then,
	// and with nil, it starts in dark.
	LoadTheme func() (theme.ConsoleTheme, error)
	// SaveTheme keeps a theme chosen in the palette for the next run; nil, or
	// failing, and the choice holds for this session only, which is said.
	SaveTheme func(theme.ConsoleTheme) error
	// LoadWidth and SaveWidth are the same of the detail's width.
	LoadWidth func() (DetailWidth, error)
	SaveWidth func(DetailWidth) error
	// Editor is what a value of many lines is edited in; zero, none is.
	Editor ConsoleEditor
	// Version is morzer's own, as the morzer row in Releases shows it.
	Version string
	// Path is the morzer that runs, whose commands the console runs.
	Path string
	// Resume is where a console that restarted itself was, as
	// <product>/<tab> (spec 0085 row 35); it opens there.
	Resume string
	// Restart is called, as the console ends, with where it was when the
	// operator chose to restart into the morzer a self-update put in place.
	Restart func(resume string)
}

// The refresh cadence of RFC 0073 §5.4. Defaults, not settings.
const (
	consoleTick    = 2 * time.Second  // the selected installation's status, as Watch
	consoleSlow    = 10 * time.Second // the inventory, the rows, and a shown view's list
	consoleTimeout = 10 * time.Second // one read
	// doctor's read: a bundle's own checks may take five minutes together, and
	// doctor's probes up to two more (the registry 30 s, images 60 s, health 30 s)
	consoleDoctor  = domain.MaxPreflightTotal + 2*time.Minute
	consoleFleet   = 2 * time.Minute  // the fleet's read: every row on every target
	consoleGrace   = 10 * time.Second // past its deadline, a read gives back its place
	consoleMaxRead = 4                // at most this many reads at once
	consoleMinW    = 60
	consoleMinH    = 16
)

// panelKind is one read the console makes.
type panelKind int

const (
	panelStatus panelKind = iota
	panelReleases
	panelBackups
	panelHistory
	panelLogs
	panelDoctor
	panelConfig
	panelDrift
	panelSync
	panelFleet
	panelUnset
	// The machine's reads, of every installation, keyed by no product.
	panelSummaries
	panelAllReleases
	panelAllHistory
	// Every installation's status, its runtime's: read one after another,
	// each given consoleTimeout (spec 0085 row 72).
	panelAllStatus
)

// onRequest says a read is made only when the operator asks: never on showing
// it, a tick or a selection (RFC 0073 §5.4). Opening Config asks for its
// comparison (spec 0087 row 19).
func onRequest(kind panelKind) bool {
	return kind == panelLogs || kind == panelDoctor || kind == panelFleet || kind == panelDrift
}

// Console runs the operator console until the operator quits.
//
// The second alt-screen program, beside Watch and for the same reason: an
// observation has no scrollback worth keeping. Its reads change nothing; an
// action is a command it runs as its child and draws in place, or for a setup
// hands the terminal to, which takes the lock and journals.
func Console(ctx context.Context, opts ConsoleOptions) error {
	// Cut from the root's cancellation. A command given the terminal runs in
	// the console's process group, so an operator's Ctrl+C reaches both, and
	// the command owns it: the signal that cancels the root must not end the
	// console under it. Bubble Tea ignores signals while a command has the
	// terminal, and outside that ends the program on SIGINT and SIGTERM
	// itself, once it listens: one the root caught before then, or caught
	// alongside, ends it through endOnSignal.
	if ctx.Err() != nil {
		// Caught before anything was drawn.
		return nil
	}
	run := context.WithoutCancel(ctx)
	opts.Theme.Resolve()
	model := newConsoleModel(run, opts)
	model.root = ctx
	defer model.cancel()
	program := tea.NewProgram(model,
		tea.WithOutput(opts.Output),
		tea.WithInput(opts.Input),
		tea.WithContext(run),
	)
	done := make(chan struct{})
	defer close(done)
	// Send, not Quit: Quit is dropped before Run starts, and the root may be
	// cancelled before then. A Send waits for Run, or for it to end.
	go endOnSignal(ctx, done, model.commandOwnsSignal, func() { program.Send(tea.Quit()) })
	_, err := program.Run()
	model.flushChoices()
	if model.restartInto != "" && opts.Restart != nil {
		opts.Restart(model.restartInto)
	}
	if err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

// endOnSignal ends the console when the root is cancelled, by a SIGINT or
// SIGTERM it caught, unless that came while a command had the terminal: a
// Ctrl+C there reaches the root too, and is the command's to answer.
func endOnSignal(ctx context.Context, done <-chan struct{}, commands func() bool, quit func()) {
	select {
	case <-ctx.Done():
		if !commands() {
			quit()
		}
	case <-done:
	}
}

// commandOwnsSignal says the root's cancellation came while a command had
// the terminal. It answers the same once the command is done, because the
// watcher may look only after the console has the terminal back.
func (m *consoleModel) commandOwnsSignal() bool {
	return m.handing.Load() || m.signalled.Load()
}

// observation is what one read knows: its last good reading and when it was
// taken, kept apart from the last attempt and its error, so a failed refresh
// shows as stale rather than replacing what was known (RFC 0073 decision 7).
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
	// service is whose log it is of, "" for every service's.
	service string
	// from is the installation its product was when it was asked for, or was
	// first said to be since, and names how many times one had been named by
	// then.
	from  string
	names int
}

type panelKey struct {
	product string
	panel   panelKind
}

// logTail is the end of the log of a service, or of every service.
type logTail struct{ text string }

// perInstallation is a machine read: one answer, or one error, for each
// installation the inventory listed when it was asked.
type perInstallation[T any] struct {
	values map[string]T
	errs   map[string]error
}

// over is p with what before read of each installation p could not read:
// kept with p's error, which says it is not current, as a panel keeps its
// last good value beside a failed read.
func (p perInstallation[T]) over(before any) any {
	b, ok := before.(perInstallation[T])
	if !ok {
		return p
	}
	for name := range p.errs {
		if v, ok := b.values[name]; ok {
			p.values[name] = v
		}
	}
	return p
}

type consoleModel struct {
	// statusing holds each installation whose status read, left past its
	// time, has not ended: it is not asked again until it has.
	statusing *sync.Map
	ctx       context.Context
	cancel    context.CancelFunc
	theme     *theme.Theme
	palette   *theme.Console
	reads     ConsoleReads
	act       ConsoleAct
	now       func() time.Time
	host      []string
	// version is morzer's; manager what this console's check found of a
	// newer one; restartInto, set, ends the console to restart it there. path is
	// the file it runs from.
	version     string
	path        string
	manager     manager
	restartInto string

	// dark and profile are the terminal as last reported, choice the theme
	// drawn on it, and saveTheme where a choice is kept. notice is said
	// under the header until the operator's next key or click. A save runs
	// off the update loop: saving holds one at a time, the editor's too, which
	// is kept beside the theme.
	dark      bool
	profile   colorprofile.Profile
	choice    theme.ConsoleTheme
	themeNote string // what came of the last choice, and whether it was kept
	themeKept bool
	saveTheme func(theme.ConsoleTheme) error
	saving    sync.Mutex
	themes    keeper
	editor    chosenEditor
	notice    string
	// detailW is the detail's width beside the list, and saveWidth where it is kept.
	detailW   DetailWidth
	saveWidth func(DetailWidth) error
	widths    keeper

	width, height int
	// pointer is where the mouse is, as a box asks for its motion.
	pointer [2]int

	inventory observation
	entries   []ops.InstallationEntry

	// selected is the installation shown, and gen counts selections, and
	// installations replaced under the selected name, so a read for the
	// previous one is discarded when it lands (RFC 0073 decision 5).
	selected string
	gen      int
	// handovers counts commands handed the terminal: a read asked for
	// before one is dropped when it lands, and read again. handing is set
	// while one has it, and signalled once the root was cancelled while one
	// had it; both are read off the update loop by endOnSignal. root is the
	// context the console is cut from.
	handovers int
	handing   atomic.Bool
	signalled atomic.Bool
	root      context.Context
	selCtx    context.Context
	selStop   context.CancelFunc

	panels map[panelKey]*observation
	// ids is the installation each product is, by the newest read to say so,
	// named the count of names it was given at, and names that count.
	ids   map[string]string
	named map[string]int
	names int
	// slots are the reads counted against the four, by number. A read
	// leaves when it returns, or when it outlives its deadline by
	// consoleGrace (RFC 0073 decision 23).
	slots    map[int]bool
	nextSlot int

	nav navigation
	// opened is the place last read for, and compare says what Config compares has
	// still to be read since it opened.
	opened  place
	compare bool

	// acting is an action being chosen or reviewed, and outcome how the
	// last command handed the terminal ended.
	acting    *acting
	actGen    int
	outcome   string
	outcomeOK bool
	// aside is what the last quiet command came to.
	aside aside
	// run is the one command running in place, until its panel is closed
	// after it ended (spec 0085 §5.4).
	run *running
	// quitting is q pressed while a run was starting: asked once it runs.
	quitting bool
	// checks are what this console's update checks found, by installation
	// (row 29); toCheck the installations c has still to check.
	checks  map[string]checked
	toCheck []string

	// settingUp is the setup as answered so far, shown or not.
	setup     ConsoleSetup
	settingUp *setupState
	// madeBy is the setup's command last handed the terminal, until what it made is
	// listed.
	madeBy *setupRun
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
	th := opts.Theme
	if th == nil {
		th = theme.New(false, false)
	}
	dark, profile := theme.ConsoleTerminal(th.Colour)
	m := &consoleModel{
		statusing: &sync.Map{},
		ctx:       ctx,
		cancel:    cancel,
		theme:     th,
		palette:   theme.NewConsole(theme.ThemeDark, th.Symbols == theme.UnicodeSymbols, dark, profile),
		reads:     opts.Reads,
		act:       opts.Act,
		setup:     opts.Setup,
		now:       time.Now,
		host:      opts.Host,
		version:   opts.Version,
		path:      opts.Path,
		dark:      dark,
		profile:   profile,
		saveTheme: opts.SaveTheme,
		saveWidth: opts.SaveWidth,
		panels:    map[panelKey]*observation{},
		slots:     map[int]bool{},
		ids:       map[string]string{},
		named:     map[string]int{},
		nav:       newNavigation(),
		settingUp: newSetup(),
	}
	m.startTheme(opts.LoadTheme)
	m.startWidth(opts.LoadWidth)
	m.startEditor(opts.Editor)
	if opts.Select != "" {
		m.selected = opts.Select
	}
	if opts.Resume != "" {
		m.resume(opts.Resume)
	}
	m.selCtx, m.selStop = context.WithCancel(ctx)
	return m
}

func (m *consoleModel) Init() tea.Cmd {
	return tea.Batch(m.readInventory(), m.readVisible(true), m.tick(), m.askTruecolor(), m.checkManager(false))
}

func (m *consoleModel) tick() tea.Cmd {
	return tea.Tick(consoleTick, func(t time.Time) tea.Msg { return consoleTickMsg(t) })
}

// start runs one read off the update loop, unless that read is already in
// flight or four are. A read that ignores its deadline keeps its in-flight mark
// until it returns, so a wedged daemon is never asked twice, but gives back its
// place among the four consoleGrace after the deadline, so four of them cannot
// stop every other read (RFC 0073 decision 23).
func (m *consoleModel) start(o *observation, bound time.Duration, read func(slot int) tea.Msg) tea.Cmd {
	if o.pending || len(m.slots) >= consoleMaxRead {
		return nil
	}
	m.nextSlot++
	slot := m.nextSlot
	m.slots[slot] = true
	o.pending, o.tried, o.slot, o.bound, o.asked, o.names = true, m.now(), slot, bound, m.handovers, m.names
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

// readPanel reads one thing about the selected installation.
func (m *consoleModel) readPanel(kind panelKind) tea.Cmd {
	if m.selected == "" {
		return nil
	}
	return m.readPanelOf(m.selected, kind, m.selCtx)
}

// readPanelOf is readPanel for product, under ctx: the selection's, or the
// console's for a read no selection owns.
func (m *consoleModel) readPanelOf(product string, kind panelKind, ctx context.Context) tea.Cmd {
	if kind >= panelSummaries {
		return nil
	}
	k := panelKey{product, kind}
	gen, reads, service := m.gen, m.reads, ""
	if v := m.nav.log; v != nil && v.kind == logService && kind == panelLogs && v.product == product {
		service = v.service
	}
	if o := m.observation(k); !o.pending {
		if o.service != service {
			// What is kept is another service's.
			o.value, o.err = nil, nil
		}
		o.service, o.from = service, m.ids[product]
	}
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
		case panelStatus:
			v, err = reads.Status(c, k.product)
		case panelReleases:
			v, err = reads.Releases(c, k.product)
		case panelBackups:
			v, err = reads.Backups(c, k.product)
		case panelHistory:
			v, err = reads.History(c, k.product)
		case panelLogs:
			// The runtime picks the service's lines before it takes
			// their end, so a quiet service's are not crowded out.
			var text string
			text, err = reads.Logs(c, k.product, service)
			v = logTail{text: text}
		case panelDoctor:
			v, err = reads.Doctor(c, k.product)
		case panelConfig:
			v, err = reads.Config(c, k.product)
		case panelDrift:
			v, err = reads.Drift(c, k.product)
		case panelSync:
			v, err = reads.Sync(c, k.product)
		case panelFleet:
			v, err = reads.Fleet(c, k.product)
		case panelUnset:
			v, err = reads.Unset(c, k.product)
		}
		if err == nil {
			// A timeout is a failed read, even when a report came
			// back: status records an unreachable runtime as one of its
			// problems.
			err = c.Err()
		}
		return panelMsg{slot: slot, key: k, gen: gen, value: v, err: err, at: time.Now()}
	})
}

// readMachine reads one thing about every installation listed, one after
// another in one of the four places: state reads, so the whole machine is
// read in what one runtime read may take.
func (m *consoleModel) readMachine(kind panelKind) tea.Cmd {
	if len(m.entries) == 0 {
		return nil
	}
	products := make([]string, 0, len(m.entries))
	unreadable := map[string]error{}
	for _, e := range m.entries {
		switch {
		case e.Problem != "":
			unreadable[e.Product] = errors.New(e.Problem)
		case e.Skipped:
			unreadable[e.Product] = errors.New("skipped: not read as an installation")
		default:
			products = append(products, e.Product)
		}
	}
	k := panelKey{"", kind}
	ctx, reads, statusing := m.ctx, m.reads, m.statusing
	bound := consoleTimeout
	if kind == panelAllStatus {
		bound *= time.Duration(max(1, len(products)))
	}
	return m.start(m.observation(k), bound, func(slot int) tea.Msg {
		c, cancel := context.WithTimeout(ctx, bound)
		defer cancel()
		var v any
		switch kind {
		case panelAllStatus:
			v = readEach(c, products, unreadable, func(c context.Context, p string) (ops.Status, error) {
				c, cancel := context.WithTimeout(c, consoleTimeout)
				defer cancel()
				type read struct {
					s   ops.Status
					err error
				}
				// A read that outlives its time, a check's process still
				// closing, is left to end alone: the next installation is
				// not kept waiting for it.
				if _, busy := statusing.LoadOrStore(p, true); busy {
					return ops.Status{}, errors.New("its last status read has not ended")
				}
				done := make(chan read, 1)
				go func() {
					defer statusing.Delete(p)
					s, err := reads.Status(c, p)
					done <- read{s, err}
				}()
				select {
				case r := <-done:
					if r.err == nil {
						// As readPanelOf: a timeout is a failed read.
						r.err = c.Err()
					}
					return r.s, r.err
				case <-c.Done():
					return ops.Status{}, c.Err()
				}
			})
		case panelSummaries:
			v = readEach(c, products, unreadable, reads.Summary)
		case panelAllReleases:
			v = readEach(c, products, unreadable, reads.Releases)
		case panelAllHistory:
			v = readEach(c, products, unreadable, reads.History)
		}
		// Out of time, the installations read are kept, and readEach
		// gives each it did not reach the deadline as its error.
		return panelMsg{slot: slot, key: k, value: v, at: time.Now()}
	})
}

// readEach reads each product, and names the installations the inventory
// could not read with why.
func readEach[T any](ctx context.Context, products []string, unreadable map[string]error, read func(context.Context, string) (T, error)) perInstallation[T] {
	out := perInstallation[T]{values: map[string]T{}, errs: maps.Clone(unreadable)}
	for _, p := range products {
		if read == nil {
			break
		}
		if err := ctx.Err(); err != nil {
			out.errs[p] = err
			continue
		}
		v, err := read(ctx, p)
		if err != nil {
			out.errs[p] = err
			continue
		}
		out.values[p] = v
	}
	return out
}

// due says a read has never been tried, or its slow interval has passed.
func (m *consoleModel) due(k panelKey, force bool) bool {
	o := m.observation(k)
	return force || o.tried.IsZero() || m.now().Sub(o.tried) >= consoleSlow
}

// readVisible reads what is on screen: the selected installation's status
// every tick, and what the view shows when it has never been read or its slow
// interval has passed, unless it is read only on request.
func (m *consoleModel) readVisible(force bool) tea.Cmd {
	var cmds []tea.Cmd
	machine := func(kind panelKind) {
		if m.due(panelKey{"", kind}, force) {
			cmds = append(cmds, m.readMachine(kind))
		}
	}
	if m.nav.view == viewOverview && m.checkFound() {
		// What a check just found is said once this is read.
		machine(panelAllReleases)
	}
	// The selected installation's first: what the preview shows comes
	// before the machine's rows when the four places are short.
	if m.selected != "" {
		cmds = append(cmds, m.readPanel(panelStatus), m.readNames())
		if m.reads.Unset != nil && m.due(panelKey{m.selected, panelUnset}, force) {
			// What the preview keeps as attention until it is set.
			cmds = append(cmds, m.readPanel(panelUnset))
		}
		if at := (place{m.selected, m.nav.view}); at != m.opened {
			m.opened, m.compare = at, true
		}
		for _, kind := range m.shownReads() {
			k := panelKey{m.selected, kind}
			switch {
			case kind == panelDrift && m.compare:
				cmds = append(cmds, m.readPanel(kind))
				// Until it starts: all four places may be taken as Config opens.
				m.compare = !m.peek(k).pending
			case kind == panelSync && !force && len(m.slots) >= consoleMaxRead-1:
				// It can wait for a tick: a place is left for the machine's
				// rows, or for what the operator asks for.
			case kind != panelStatus && !onRequest(kind) && m.due(k, force):
				cmds = append(cmds, m.readPanel(kind))
			}
		}
	}
	machine(panelSummaries)
	switch m.nav.view {
	case viewOverview, viewActivity:
		if m.selected == "" {
			// One installation's journal is its own read (shownReads).
			machine(panelAllHistory)
		}
	case viewReleases:
		machine(panelAllReleases)
	}
	if m.allStatusShown() {
		// Asked on every tick and refused while one is out: again on the
		// first tick after it ends (row 72).
		cmds = append(cmds, m.readMachine(panelAllStatus))
	}
	return tea.Batch(cmds...)
}

func (m *consoleModel) selectProduct(product string) tea.Cmd {
	if product == m.selected {
		return nil
	}
	m.selStop()
	m.selCtx, m.selStop = context.WithCancel(m.ctx)
	m.selected = product
	m.gen++
	m.nav.preview, m.nav.edit = 0, nil
	m.outcome, m.aside = "", aside{}
	return m.readVisible(false)
}

// Update takes a message. A key or a click moves the light; what anything else
// changes under it does not.
func (m *consoleModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg.(type) {
	case tea.KeyPressMsg, tea.MouseClickMsg:
		return m.take(msg)
	}
	switch msg.(type) {
	case tea.MouseWheelMsg, tea.PasteMsg:
		// The operator's own: it moves the commands' cursor.
	default:
		a, on := m.underCursor()
		defer func() { m.holdCursor(a, on) }()
	}
	if m.nav.focus != panePreview {
		return m.take(msg)
	}
	row, b := m.underLight()
	model, cmd := m.take(msg)
	m.holdLight(row, b)
	return model, cmd
}

func (m *consoleModel) take(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil

	case tea.ColorProfileMsg:
		m.colourProfile(msg.Profile)
		return m, nil

	case themeSavedMsg:
		m.themeSaved(msg)
		return m, nil

	case widthSavedMsg:
		m.widthSaved(msg)
		return m, nil

	case tea.CapabilityMsg:
		return m, m.capability(msg.Content)

	case tea.PasteMsg:
		// Row 37: the installation id, pasted into the restore field; a
		// paste goes otherwise where a key would, a question of the setup's.
		if a := m.acting; a != nil && a.stage == actTyping {
			a.field += typeable(msg.Content)
			return m, nil
		}
		if m.typing() {
			return m, m.typeIn(msg)
		}
		return m, nil

	case tea.KeyPressMsg:
		defer m.heard()
		if m.typing() {
			return m, m.typeIn(msg)
		}
		return m, m.key(msg.String())

	case tea.MouseClickMsg:
		defer m.heard()
		return m, m.click(msg.Mouse())

	case tea.MouseWheelMsg:
		m.wheel(msg.Mouse())
		return m, nil

	case tea.MouseMotionMsg:
		m.pointer = [2]int{msg.X, msg.Y}
		return m, nil

	case setupRuntimesMsg, setupReleaseMsg, setupChecksMsg:
		return m, m.setupUpdate(msg)

	case editorSavedMsg, openedMsg, editedMsg:
		return m, m.editorUpdate(msg)
	case offerMsg, reviewMsg, handOverMsg, handedBackMsg:
		return m, m.actUpdate(msg)

	case elevateMsg, elevatedMsg, startedMsg, runExitedMsg, runTailMsg:
		return m, m.runUpdate(msg)

	case managerMsg:
		return m, m.managerUpdate(msg)

	case consoleTickMsg:
		// The list first: it is one read, and what every row stands on.
		cmds := []tea.Cmd{m.tick()}
		if m.now().Sub(m.inventory.tried) >= consoleSlow {
			cmds = append(cmds, m.readInventory())
		}
		return m, tea.Batch(append(cmds, m.readVisible(false), m.readHeld(), m.readShownLog(), m.checkNext())...)

	case slotExpiredMsg:
		delete(m.slots, int(msg))
		// The read is failed, and says so; it keeps its in-flight mark
		// until it returns, so it is still never asked twice.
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
		m.entries = msg.entries
		var cmds []tea.Cmd
		switch {
		case m.madeBy != nil && m.madeBy.finished:
			cmds = append(cmds, m.setupMade())
		case len(m.entries) == 0 && !scopeless(m.nav.view):
			// No installation: the setup is the console, but for
			// morzer's own place.
			cmds = append(cmds, m.openSetup())
		}
		if m.selected != "" && !slices.ContainsFunc(m.entries, func(e ops.InstallationEntry) bool { return e.Product == m.selected }) {
			// The installation chosen is gone: every installation is the
			// scope, as the rail then marks, a tab only it had the
			// Overview and what it had open closed (p1#31).
			cmds = append(cmds, m.choose(""))
		}
		if l := m.nav.list(int(viewOverview)); l.key == "" {
			// A list not yet moved starts on the installation previewed,
			// opened with --product or --config as it may be on any row.
			for _, r := range m.allRows(int(viewOverview)) {
				if r.product == m.selected {
					l.key, l.follow = r.key, true
				}
			}
		}
		// What the rows show is read for the installations listed now.
		cmds = append(cmds, m.readMachine(panelSummaries))
		return m, tea.Batch(cmds...)

	case panelMsg:
		delete(m.slots, msg.slot)
		o := m.observation(msg.key)
		o.pending = false
		machine := msg.key.product == ""
		wanted := machine || msg.gen == m.gen || m.heldRead(msg.key) || m.logOf(msg.key)
		current := wanted && (o.from == "" || o.from == m.ids[msg.key.product])
		if !current || o.asked != m.handovers {
			// Read for an installation no longer selected, under a
			// cancelled context, or before a command the console
			// handed over: either answer may be stale by the time it is
			// looked at. A read it left with nothing read is unread
			// again, not `reading…`.
			if o.value == nil && o.err == nil {
				o.tried = time.Time{}
			}
			if wanted && onRequest(msg.key.panel) && (msg.key.product == m.selected || m.logOf(msg.key)) {
				// Asked for, and only stale, or the log shown: asked again
				// now its slot is free, as no tick reads it.
				return m, m.requestOf(msg.key.product, msg.key.panel)
			}
			return m, nil
		}
		if m.logOf(msg.key) && o.service != m.nav.log.service {
			// Another service's log, asked for before this one was
			// opened: read or failed, it is not the one shown, which is
			// read now that its slot is free.
			return m, m.requestOf(msg.key.product, panelLogs)
		}
		if msg.err != nil {
			o.err = msg.err
			return m, nil
		}
		var again []tea.Cmd
		switch read := msg.value.(type) {
		case ops.Status:
			again = append(again, m.name(o, msg.key.product, read.InstallationID))
			o = m.observation(msg.key)
		case perInstallation[ops.Status]:
			for product, s := range read.values {
				again = append(again, m.name(o, product, s.InstallationID))
			}
		case perInstallation[ops.Summary]:
			for product, s := range read.values {
				again = append(again, m.name(o, product, s.InstallationID))
			}
		}
		if read, ok := msg.value.(interface{ over(any) any }); ok {
			msg.value = read.over(o.value)
		}
		o.value, o.ok, o.err = msg.value, msg.at, nil
		return m, tea.Batch(again...)

	default:
		// The field's own: what ctrl+v read from the clipboard.
		if m.typing() {
			return m, m.typeIn(msg)
		}
	}
	return m, nil
}

// name takes the installation a read says product is. Another than it was, the one
// before was removed and this one initialised under its name: what was read of it goes,
// and doctor's report, the fleet's rows and the files' comparison of the scope are asked
// for again, as no tick reads them. A read asked for before the last was named may be of the one before that:
// it names nothing, and is read again on the next tick.
func (m *consoleModel) name(read *observation, product, id string) tea.Cmd {
	before := m.ids[product]
	if id == "" || id == before {
		return nil
	}
	if read.names < m.named[product] {
		read.tried = time.Time{}
		return nil
	}
	m.names++
	m.ids[product], m.named[product] = id, m.names
	var asked []panelKind
	for k, o := range m.panels {
		switch {
		case k.product != product:
		case before == "":
			// The first to say: what was read is this one's.
			o.from = id
		case o.pending:
			// A read still out keeps its place, so it is not asked
			// twice; it is of the one before, and dropped as it lands.
			o.value, o.err = nil, nil
		default:
			if product == m.selected && (k.panel == panelDoctor || k.panel == panelFleet || k.panel == panelDrift) {
				asked = append(asked, k.panel)
			}
			delete(m.panels, k)
		}
	}
	if before == "" {
		return nil
	}
	// What a check found was the other installation's (spec 0085 §5.7).
	delete(m.checks, product)
	if product == m.selected {
		m.nav.preview, m.nav.edit = 0, nil
	}
	var cmds []tea.Cmd
	for _, kind := range asked {
		if kind == panelDrift {
			// Until it starts, as when Config opens.
			cmds = append(cmds, m.readPanel(kind))
			m.compare = !m.peek(panelKey{product, kind}).pending
			continue
		}
		cmds = append(cmds, m.requestOf(product, kind))
	}
	return tea.Batch(cmds...)
}

// peek is a read's observation for drawing: never stored, so View changes
// nothing it reads.
func (m *consoleModel) peek(k panelKey) *observation {
	if o, ok := m.panels[k]; ok {
		return o
	}
	return &observation{}
}

// status is the selected installation's last good status, if any.
func (m *consoleModel) status() (ops.Status, bool) {
	s, ok := m.peek(panelKey{m.selected, panelStatus}).value.(ops.Status)
	return s, ok
}

// allStatusShown says every installation's status is on screen, and read:
// All installations' Overview, Services or Backups (row 72).
func (m *consoleModel) allStatusShown() bool {
	v := m.nav.view
	return m.selected == "" && (v == viewOverview || v == viewServices || v == viewBackups)
}

// statusOf is product's last good status: the selected installation's own
// read, or, while it is shown, the read of every installation's.
func (m *consoleModel) statusOf(product string) (ops.Status, bool) {
	if product == m.selected {
		return m.status()
	}
	if m.selected != "" {
		return ops.Status{}, false
	}
	// ponytail: kept as read last while a tab that reads none is shown, so
	// the rail does not change with the tab; it ages until Overview,
	// Services or Backups reads it again (row 72).
	o := m.peek(panelKey{"", panelAllStatus})
	all, _ := o.value.(perInstallation[ops.Status])
	if o.err != nil || all.errs[product] != nil {
		// Its last read failed, which the list says: what it read before
		// is not drawn as current.
		return ops.Status{}, false
	}
	s, ok := all.values[product]
	if sum, read := m.summaries().values[product]; ok && read && sum.InstallationID != "" && s.InstallationID != "" &&
		sum.InstallationID != s.InstallationID {
		// Another installation under the same name since: its status is
		// not this one's.
		return ops.Status{}, false
	}
	return s, ok
}

// summaries is the last good machine read of every installation's row.
func (m *consoleModel) summaries() perInstallation[ops.Summary] {
	s, _ := m.peek(panelKey{"", panelSummaries}).value.(perInstallation[ops.Summary])
	return s
}
