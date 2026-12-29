package tty

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui/plain"
)

// A run in place (spec 0085 §5.4): the reviewed command as the console's
// child, its event stream read as it grows and drawn on a place of its own (spec
// 0086 rows 18 to 20). The console never signals the child; it reads two files
// the child writes, and removes them once it has read them at the end.

const (
	// runTail is how often the stream is read while a run goes.
	runTail = 100 * time.Millisecond
	// runLogLines is how much of a run's log is kept, once its files are
	// gone (p2#5).
	runLogLines = 2000
	// runRead bounds one read of the stream, and a line held until it ends.
	runRead = 1 << 20
	// runResult bounds the envelope read at the end.
	runResult = 8 << 20
	// runSaid is how many lines the stream carried that are not events are
	// kept, to say why a command that wrote no envelope failed.
	runSaid = 5
	// runPrinted is how many of the last lines printed its detail shows.
	runPrinted = 5
)

// LogLine is a log record on a command's standard error, beside the JSONL
// events --verbose streams there.
var LogLine = regexp.MustCompile(`^(time=\S+ )?level=(DEBUG|INFO|WARN|ERROR) msg=`)

// running is the one run in place (row 17): from its start until it is closed
// after it ended.
type running struct {
	product string
	action  ConsoleAction
	plan    []ReviewStep
	// steps folds the stream's events as the live view does.
	steps   *Model
	started time.Time
	files   ConsoleRun
	offset  int64
	partial []byte
	// at is the plan's index of the latest step started, from 1 (row 13), and
	// stepAt when it did.
	at     int
	stepAt time.Time
	// said is what the stream carried that is not an event or a log
	// record: sudo's refusal, a crash.
	said []string
	// log is the run as plain mode prints it, the last runLogLines lines.
	log   logLines
	print *plain.Presenter
	// warned are the stream's warnings and errors not tied to a step, the
	// last runSaid of them: plain mode prints them, so the panel shows them.
	warned []string

	exited  bool
	exitErr error
	ended   bool
	endedAt time.Time
	ok      bool
	failure *domain.Error
	took    time.Duration
	// found is what a check or a download found, as its panel ends
	// (row 33); queued is a check of every installation's, after which
	// the next is checked (row 29).
	found  string
	queued bool
	// id is the installation it runs on, as known when it started.
	id string
	// installed is the morzer release a self-update put in place, which
	// the panel offers to restart into (§5.8).
	installed string

	// asking is the question q asks while it goes, and button the one of its
	// buttons the light is on.
	asking bool
	button int
	// scroll is how far its steps are scrolled, following the one it is on
	// until freed by the arrows.
	scroll int
	freed  bool
	// from is where the console was when it was asked for, on the row on, and goes
	// back to once it is closed.
	from place
	on   string
	// quiet is one that opens no place (spec 0088 §5.2). staged is the release a
	// download put here, and goesOn says its update is reviewed next.
	quiet, goesOn bool
	staged        string
}

// logLines keeps the last runLogLines lines written to it.
type logLines struct {
	lines []string
	part  string
}

func (l *logLines) Write(b []byte) (int, error) {
	parts := strings.Split(l.part+string(b), "\n")
	l.part = parts[len(parts)-1]
	l.lines = append(l.lines, parts[:len(parts)-1]...)
	if over := len(l.lines) - runLogLines; over > 0 {
		l.lines = slices.Clone(l.lines[over:])
	}
	return len(b), nil
}

func (l *logLines) all() []string {
	if l.part != "" {
		return append(slices.Clip(l.lines), l.part)
	}
	return l.lines
}

type elevateMsg struct {
	gen int
	cmd HandOverCommand
	err error
}

type elevatedMsg struct {
	gen int
	err error
}

type startedMsg struct {
	gen     int
	queued  bool
	goesOn  bool
	from    place
	on      string
	product string
	review  ConsoleReview
	run     ConsoleRun
	err     error
}

type runTailMsg struct {
	run     *running
	offset  int64
	partial []byte
	got     bool
	events  []events.Event
	said    []string
}

type runExitedMsg struct {
	run *running
	err error
}

// startRun reads the installation again and starts the reviewed command.
func (m *consoleModel) startRun(ctx context.Context) tea.Cmd {
	a := m.acting
	run, product, review := m.act.Run, a.product, a.review
	msg := startedMsg{gen: a.gen, queued: a.queued, goesOn: a.goesOn, from: a.from, on: a.on, review: review}
	if isSelfUpdate(review.Action) {
		// morzer's, wherever it was asked from: no installation's run.
		product = ""
	}
	return func() tea.Msg {
		msg.product = product
		msg.run, msg.err = run(ctx, product, review)
		return msg
	}
}

// runUpdate is the run's messages: sudo's, its start, its stream and its end.
func (m *consoleModel) runUpdate(msg tea.Msg) tea.Cmd {
	a := m.acting
	ours := func(gen int) bool { return a != nil && a.gen == gen }
	switch msg := msg.(type) {
	case elevateMsg:
		switch {
		case !ours(msg.gen):
		case msg.err != nil:
			return m.notStarted(msg.err)
		case msg.cmd == nil:
			return m.sudoed()
		default:
			m.handing.Store(true)
			gen := msg.gen
			return tea.Exec(msg.cmd, func(err error) tea.Msg { return elevatedMsg{gen: gen, err: err} })
		}
	case elevatedMsg:
		if m.root != nil && m.root.Err() != nil {
			m.signalled.Store(true)
		}
		m.handing.Store(false)
		switch {
		case !ours(msg.gen):
		case msg.err != nil:
			// Row 12: sudo's own message, and nothing runs.
			return m.notStarted(msg.err)
		default:
			return m.sudoed()
		}
	case startedMsg:
		if msg.err != nil {
			if ours(msg.gen) {
				// Void: what was reviewed is not what would run.
				return m.notStarted(msg.err)
			}
			return nil
		}
		if ours(msg.gen) {
			// What it was made of goes with its run now, not with its review.
			a.done = nil
			m.closeAct()
		}
		if msg.queued {
			m.toCheck = slices.DeleteFunc(m.toCheck, func(p string) bool { return p == msg.product })
		}
		// Taken whatever was closed since: the child is running.
		r := &running{product: msg.product, action: msg.review.Action, plan: msg.review.Steps,
			steps: New(m.theme, nil), started: m.now(), files: msg.run, queued: msg.queued, id: m.ids[msg.product],
			from: msg.from, on: msg.on, quiet: !msg.queued && msg.review.Action.quiet(), goesOn: msg.goesOn}
		m.aside = aside{}
		r.print = plain.New(&r.log, true)
		m.run = r
		switch {
		case r.quiet:
			if r.action.Change != nil {
				// The value it sets was open in its row. What is open there as any
				// other starts is none of its.
				m.nav.edit = nil
			}
		case !r.queued || m.nav.view == viewRun && m.scene() == sceneNone:
			// A check of every installation's stays where it was asked:
			// their rows say what each found.
			m.jumpTo(viewRun)
		}
		if m.quitting {
			// q was pressed while it started: asked now.
			m.quitting = false
			r.ask()
		}
		wait := msg.run.Wait
		return tea.Batch(m.tail(r), func() tea.Msg { return runExitedMsg{run: r, err: wait()} })
	case runExitedMsg:
		if r := m.run; r == msg.run {
			r.exited, r.exitErr = true, msg.err
		}
	case runTailMsg:
		r := m.run
		if r == nil || msg.run != r {
			return nil
		}
		r.offset, r.partial = msg.offset, msg.partial
		for _, e := range msg.events {
			r.apply(e, m.now())
		}
		r.said = lastOf(append(r.said, msg.said...), runSaid)
		if r.exited && !msg.got {
			return m.finish()
		}
		return m.tail(r)
	}
	return nil
}

// checking is a fresh bound for reading the installation again: the one the
// review's check had may have run out while sudo asked.
// sudoed goes on once sudo has its credentials: to the review a dry run that
// needs root waited for (row 39), else to the run.
func (m *consoleModel) sudoed() tea.Cmd {
	if a := m.acting; a.reviewNext {
		if m.quitting {
			// q while sudo asked: no review has started, nothing runs.
			m.quitting = false
			return tea.Quit
		}
		a.reviewNext, a.sudoed = false, true
		return m.reviewAction(a.review.Action)
	}
	return m.proceed(m.checking())
}

func (m *consoleModel) checking() context.Context {
	a := m.acting
	a.stop()
	ctx, stop := context.WithTimeout(m.ctx, consoleTimeout)
	a.stop = stop
	return ctx
}

func lastOf(lines []string, n int) []string {
	if len(lines) > n {
		return slices.Clone(lines[len(lines)-n:])
	}
	return lines
}

// tail reads what the stream has grown by, a moment from now.
func (m *consoleModel) tail(r *running) tea.Cmd {
	path, offset, partial := r.files.Stream, r.offset, r.partial
	return tea.Tick(runTail, func(time.Time) tea.Msg { return readStream(r, path, offset, partial) })
}

// readStream reads the stream from offset: whole lines, each an event or,
// where it is not a log record either, something the command said.
func readStream(r *running, path string, offset int64, partial []byte) runTailMsg {
	msg := runTailMsg{run: r, offset: offset, partial: partial}
	f, err := os.Open(path) // the file the console made for this run
	if err != nil {
		return msg
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, runRead)
	n, _ := f.ReadAt(buf, offset)
	msg.offset, msg.got = offset+int64(n), n > 0
	data := append(slices.Clone(partial), buf[:n]...)
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		msg.line(data[:i])
		data = data[i+1:]
	}
	if len(data) > runRead {
		// A line longer than a read is not an event the console draws.
		data = nil
	}
	msg.partial = slices.Clone(data)
	return msg
}

func (msg *runTailMsg) line(b []byte) {
	b = bytes.TrimSpace(b)
	var e events.Event
	switch {
	case len(b) == 0, LogLine.Match(b):
	case b[0] == '{':
		if json.Unmarshal(b, &e) == nil && slices.Contains(events.AllKinds, e.Kind) {
			msg.events = append(msg.events, e)
		}
	default:
		msg.said = append(msg.said, string(b))
	}
}

func (r *running) apply(e events.Event, now time.Time) {
	r.steps.apply(e)
	r.print.Handle(e)
	if e.Kind == events.KindMessage && (e.Level == events.LevelWarn || e.Level == events.LevelError) {
		r.warned = lastOf(append(r.warned, e.Message), runSaid)
	}
	if e.Kind == events.KindStepStarted {
		r.stepAt = now
		if i := slices.IndexFunc(r.plan, func(s ReviewStep) bool { return s.ID == e.StepID }); i >= 0 {
			r.at = i + 1
		}
	}
}

// finish is the run's end: its envelope read, both files removed, and every
// view read again, as after a command handed the terminal.
func (m *consoleModel) finish() tea.Cmd {
	r := m.run
	var last runTailMsg
	last.line(r.partial)
	for _, e := range last.events {
		r.apply(e, m.now())
	}
	r.said, r.partial = lastOf(append(r.said, last.said...), runSaid), nil
	// A question about quitting while it runs has no subject now.
	r.ended, r.endedAt, r.took, r.asking = true, m.now(), m.now().Sub(r.started), false
	if d := r.steps.duration; d > 0 {
		r.took = d
	}
	var data json.RawMessage
	r.ok, r.failure, data = resultOf(r.files.Result, r.exitErr, r.said, r.action.Label)
	m.found(r, data)
	_ = os.Remove(r.files.Stream)
	_ = os.Remove(r.files.Result)
	if m.nav.view == viewRun {
		// What it came to, from its start, and what to do now.
		m.nav.preview = 0
		if m.nav.focus == paneTable {
			m.nav.focus, m.nav.button = panePreview, 0
		}
	}
	if strings.HasPrefix(m.outcome, oneAtATime) {
		m.outcome = "" // it is over
	}
	if r.queued {
		// One that failed does not stop the rest: its row says so.
		return tea.Batch(m.readAgain(r.product), m.checkNext())
	}
	var next []tea.Cmd
	if r.quiet {
		next = append(next, m.quietEnd(r))
	}
	if c := r.action.Change; c != nil && c.Name == managerCheck {
		// Who asks for it is read by the check itself. A change that failed too: it may
		// have been saved before what failed after it.
		next = append(next, m.rereadConsent())
	}
	return tea.Batch(append(next, m.readAgain(r.product))...)
}

// resultOf is how a run ended: its exit, and its envelope's ok and error.
// Without an envelope, the error is what the command said last, or how it
// exited.
func resultOf(path string, exit error, said []string, label string) (bool, *domain.Error, json.RawMessage) {
	var env struct {
		OK    *bool           `json:"ok"`
		Error *domain.Error   `json:"error"`
		Data  json.RawMessage `json:"data"`
	}
	if f, err := os.Open(path); err == nil { // the file the console made for this run
		_ = json.NewDecoder(&limited{f: f, n: runResult}).Decode(&env)
		_ = f.Close()
	}
	if exit == nil && (env.OK == nil || *env.OK) {
		return true, nil, env.Data
	}
	if env.Error != nil {
		return false, env.Error, nil
	}
	if len(said) > 0 {
		return false, &domain.Error{Message: said[len(said)-1]}, nil
	}
	if exit == nil {
		// Exited 0, its envelope not ok, and nothing said why.
		return false, &domain.Error{Message: label + " failed"}, nil
	}
	text, _ := HandOverOutcome(label, exit)
	return false, &domain.Error{Message: text}, nil
}

// limited reads at most n bytes of f.
type limited struct {
	f *os.File
	n int64
}

func (l *limited) Read(b []byte) (int, error) {
	if l.n <= 0 {
		return 0, os.ErrClosed
	}
	if int64(len(b)) > l.n {
		b = b[:l.n]
	}
	n, err := l.f.Read(b)
	l.n -= int64(n)
	return n, err
}

// readAgain is every view read again after a command changed what they show:
// the machine's, product's and the selection's at once, the on-request ones
// when next asked for. A read still out answers for before the command: it
// keeps its in-flight mark, so nothing is asked twice, and is dropped when it
// lands, to be read again.
func (m *consoleModel) readAgain(product string) tea.Cmd {
	m.handovers++
	m.inventory.tried = time.Time{}
	for k, o := range m.panels {
		if k.product == m.selected || k.product == "" || k.product == product {
			o.tried = time.Time{}
		}
	}
	// The run's own installation first: its panel waits on it when the
	// four places are short.
	held := m.readHeld()
	return tea.Batch(held, m.readInventory(), m.readVisible(true))
}

// readHeld reads the ended run's installation where it is not the one
// selected, whose status every tick reads already: what now holds is its own
// (row 14), wherever the rail has moved since.
func (m *consoleModel) readHeld() tea.Cmd {
	r := m.run
	if r == nil || !r.ended || r.product == m.selected || r.product == "" {
		// A self-update's is morzer, no installation's.
		return nil
	}
	if _, ok := m.heldNow(); ok && m.nav.view != viewRun {
		return nil // read again while it is shown
	}
	return m.readPanelOf(r.product, panelStatus, m.ctx)
}

// heldRead says k is the read readHeld asks for, which no selection owns.
func (m *consoleModel) heldRead(k panelKey) bool {
	r := m.run
	return r != nil && r.ended && k.panel == panelStatus && k.product == r.product
}

// going is the label of the run that goes, or is starting, if one is: one
// runs at a time (row 17).
func (m *consoleModel) going() (string, bool) {
	if r := m.run; r != nil && !r.ended {
		return r.action.Label, true
	}
	if m.launching() {
		return m.acting.review.Action.Label, true
	}
	return "", false
}

// launching says a reviewed command is being started in place: checked again,
// sudo asked, its child started, until the console has it or it was refused.
func (m *consoleModel) launching() bool {
	a := m.acting
	return a != nil && a.stage == actChecking && !a.setup
}

// quit is q: at once, unless a run goes, when it asks first (row 19). While
// one starts, the question waits for it: asked once it runs, or the console
// quits if it does not start.
func (m *consoleModel) quit() tea.Cmd {
	if r := m.run; r != nil && !r.ended {
		r.ask()
		return nil
	}
	if m.launching() {
		m.quitting = true
		return nil
	}
	return tea.Quit
}

// notStarted is a launch that ended without a child: the review says why, or
// the console quits, where q was pressed while it started.
func (m *consoleModel) notStarted(err error) tea.Cmd {
	a := m.acting
	moved := a.unseen && !m.at(a.from)
	a.stage, a.err, a.review.Passed, a.reviewNext = actReview, err, false, false
	switch {
	case a.queued:
		// As sudo refused would refuse the rest.
		m.endRound(oneLine(err.Error()))
	case moved:
		m.asideLost(a, err.Error())
	}
	if m.quitting {
		m.quitting = false
		return tea.Quit
	}
	return nil
}

// ask asks whether to quit while it goes.
func (r *running) ask() { r.asking, r.button = true, 0 }

// quitKey is a key while that is asked: a second ctrl+c quits.
func (m *consoleModel) quitKey(k string) tea.Cmd {
	if k == "ctrl+c" {
		return tea.Quit
	}
	if k == "esc" {
		// Back to what it was asked over.
		m.run.asking = false
		return nil
	}
	cmd, _ := m.askKey(k)
	return cmd
}

// openRun goes to the run's place.
func (m *consoleModel) openRun() tea.Cmd {
	if m.run == nil {
		return nil
	}
	m.jumpTo(viewRun)
	if m.run.ended {
		m.nav.focus = panePreview
	}
	return nil
}

// closeRun takes an ended run's place away, and goes back to where it was started.
func (m *consoleModel) closeRun() tea.Cmd {
	to := m.run.from
	if to.product != "" && !slices.Contains(m.products(), to.product) {
		// Its installation went meanwhile.
		if to.product = m.selected; !scopeless(to.view) && !slices.Contains(tabsOf(to.product), to.view) {
			to.view = viewOverview
		}
	}
	m.run = nil
	m.setView(viewOverview)
	if m.noInstallation() && m.canSetUp() && !scopeless(to.view) {
		// Nothing left to go back to: what the console opens on then.
		to = place{view: viewSetup}
	}
	return m.goTo(to)
}

// runButtons are those of the run's place (row 20): what is first is what Enter
// presses once the arrows are there. No button stops a run.
func (m *consoleModel) runButtons() []button {
	r := m.run
	read := button{label: "Read log", key: "l", press: func() tea.Cmd { return m.openLog(logView{kind: logRun, run: r}) }}
	copyLog := button{label: "Copy log", key: "y", press: m.copyLog}
	closer := button{label: "Close", key: "esc", press: m.closeRun}
	switch {
	case !r.ended:
		return []button{read, copyLog}
	case r.ok && r.installed != "":
		return append(m.restartButtons(), read, copyLog)
	case r.ok:
		out := []button{closer}
		if v, ok := m.rollbackTo(); ok && r.undoneByRollback() {
			out = append(out, button{label: "Roll back to " + v, key: "z", press: m.runRollback})
		}
		return append(out, read, copyLog)
	}
	return []button{read, {label: "Copy error", key: "y", press: func() tea.Cmd { return m.copyAs("copied the error", m.runError()) }}, closer}
}

func (m *consoleModel) copyLog() tea.Cmd {
	return m.copyAs("copied the log", strings.Join(m.run.log.all(), "\n"))
}

// runError is the envelope's error and its hint, one line each.
func (m *consoleModel) runError() string {
	f := m.run.failure
	if f == nil {
		return ""
	}
	if f.Hint != "" {
		return f.Message + "\n" + f.Hint
	}
	return f.Message
}

// undoneByRollback says a rollback may undo what the run did: a value changed and a
// release removed it leaves as they are.
func (r *running) undoneByRollback() bool { return r.action.Change == nil && !isPrune(r.action) }

// runRollback is z on an ended run's place: the review of rolling back to the
// release the run kept, as the Release row's z.
func (m *consoleModel) runRollback() tea.Cmd {
	v, ok := m.rollbackTo()
	if !ok {
		return nil
	}
	// The run stays, under the review, until another starts: a review
	// cancelled or refused leaves it as it was.
	return m.reviewOf(m.run.product, "rollback to "+v, argsAre("rollback", "--to="+v))
}

// rollbackTo is the release z rolls back to, where it does: after a run that
// did what it was asked, its installation read since and still the scope, or
// in every installation's, the release before it kept.
func (m *consoleModel) rollbackTo() (string, bool) {
	r := m.run
	// morzer's own update has no installation's status, so no release kept.
	st, ok := m.heldNow()
	if !r.ended || !r.ok || !ok || st.PreviousRelease == nil || m.selected != "" && m.selected != r.product {
		return "", false
	}
	return st.PreviousRelease.Version.String(), true
}

// runWords are a run's title by state, and what its rail row says it is
// doing, for the commands the allowlist names.
var runWords = map[domain.OperationType][3]string{
	domain.OpTypeUpdate:        {"Updating", "Updated", "Update failed"},
	domain.OpTypeRollback:      {"Rolling back", "Rolled back", "Rollback failed"},
	domain.OpTypeBackup:        {"Backing up", "Backed up", "Backup failed"},
	domain.OpTypeRestart:       {"Restarting", "Restarted", "Restart failed"},
	"check":                    {"Checking for updates", "Checked for updates", "Check failed"},
	"download":                 {"Downloading", "Downloaded", "Download failed"},
	"verify":                   {"Verifying", "Verified", "Verify failed"},
	domain.OpTypeManagerUpdate: {"Updating morzer", "Updated morzer", "Morzer update failed"},
	domain.OpTypeConfig:        {"Changing", "Changed", "Did not finish changing"},
	"removal":                  {"Removing old releases", "Removed old releases", "Removal failed"},
}

// where is what the run runs on: its installation, or morzer itself.
func (r *running) where() string {
	if r.product == "" {
		return "morzer"
	}
	return r.product
}

func (r *running) words() [3]string { return r.action.words() }

func (a ConsoleAction) words() [3]string {
	if w, ok := runWords[domain.OperationType(runKind(a.Args))]; ok {
		if c := a.Change; c != nil {
			for i := range w {
				w[i] += " " + clean(c.Name)
			}
		}
		return w
	}
	return [3]string{"Running " + a.Label, capital(a.Label) + " finished", capital(a.Label) + " failed"}
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// symbolOf is the run's state as a symbol: running, done or failed.
func (m *consoleModel) runSymbol() string {
	r, p := m.run, m.palette
	switch {
	case !r.ended:
		return p.Accent(m.spinner())
	case r.ok:
		return p.OK(p.Symbols.OK)
	}
	return p.Fail(p.Symbols.Fail)
}

// counted is "N of M" of the reviewed plan, where it has steps (row 13).
func (r *running) counted() string {
	if len(r.plan) == 0 || r.at == 0 {
		return ""
	}
	return fmt.Sprintf("%d of %d", r.at, len(r.plan))
}

// runName is the run as its place names it.
func (m *consoleModel) runName() string {
	if isSelfUpdate(m.run.action) {
		return "Self-update"
	}
	if m.run.action.Change != nil {
		// Not Config: that is a place beside it.
		return "Change"
	}
	return capital(runKind(m.run.action.Args))
}

// runState is how far the run is, as its place says it.
func (m *consoleModel) runState() string {
	switch r := m.run; {
	case !r.ended:
		return r.counted()
	case r.ok:
		return "done"
	}
	return "failed"
}

// runChip is the run where the places are not drawn: at the right of the first
// row.
func (m *consoleModel) runChip() string {
	return m.runSymbol() + " " + m.palette.Text(strings.TrimSpace(m.runName()+" "+m.runState()))
}

// runRow is the run as Activity's first row while it goes (row 16).
func (m *consoleModel) runRow() (row, bool) {
	r := m.run
	if r == nil || r.ended || (m.selected != "" && m.selected != r.product) {
		return row{}, false
	}
	p := m.palette
	what := runKind(r.action.Args) + " " + clean(r.where())
	state := "running"
	if n := r.counted(); n != "" {
		state = "step " + n
	}
	cells := []string{p.Text(what)}
	if m.selected == "" {
		cells = []string{p.Text(runKind(r.action.Args)), p.Text(clean(r.where()))}
	}
	return row{key: runRowKey, product: r.product, label: what, level: levelRunning, when: r.started,
		cells: append(cells, p.Accent(state), p.Secondary(clock(m.now().Sub(r.started))), p.Secondary("now"))}, true
}

// runRowKey is Activity's row of the run in place: no operation id is one.
const runRowKey = "(run)"

// runsOwn says e is the journal's row of the run going (row 66): the one its
// stream names, or, until the stream has named one, the operation running in
// its installation, whose lock the run holds.
func (m *consoleModel) runsOwn(e journalEntry) bool {
	r := m.run
	if r == nil || r.ended || e.product != r.product {
		return false
	}
	if id := r.steps.opID; id != "" {
		return e.rec.ID == id
	}
	return e.rec.Status == domain.StatusRunning
}

// heldNow is the run's installation as read since it ended (p2#4).
func (m *consoleModel) heldNow() (st ops.Status, ok bool) {
	r := m.run
	o := m.peek(panelKey{r.product, panelStatus})
	st, ok = o.value.(ops.Status)
	return st, ok && !o.ok.Before(r.endedAt)
}

// drawnBox is what was drawn with buttons: where, its lines, and its buttons with
// the row and the columns each takes, for a click.
type drawnBox struct {
	at      rect
	lines   []string
	buttons []button
	// spans are each button's row, and its first column and the one after
	// its last.
	spans [][3]int
}

// runTitle is the run in words, by how it went.
func (m *consoleModel) runTitle() string {
	r, words := m.run, m.run.words()
	switch {
	case !r.ended:
		return words[0]
	case r.ok:
		return words[1]
	}
	return words[2]
}

// runDetail is the run beside its steps (row 20): while it goes, the step, how
// long is left and the last lines printed; done, what now holds; failed, why, and
// what now holds.
func (m *consoleModel) runDetail(width int) (title, right string, lines []string) {
	r, p, g := m.run, m.palette, m.g()
	add := func(ls ...string) { lines = append(lines, ls...) }
	dot := " " + g.dot + " "
	var parts []string
	if r.product != "" && (r.product != m.selected || m.selected == "") {
		// morzer's own says so in its words already.
		parts = append(parts, clean(r.product))
	}
	warned := func() {
		// As plain mode prints them.
		for _, w := range r.warned {
			add(p.Warn(p.Symbols.Warn) + " " + p.Text(clean(oneLine(w))))
		}
		if len(r.warned) > 0 {
			add("")
		}
	}
	switch {
	case !r.ended:
		right = p.Secondary(clock(m.now().Sub(r.started)))
		switch n := r.counted(); {
		case n != "":
			parts = append(parts, "step "+n)
		case len(r.plan) > 0:
			parts = append(parts, "starting")
		}
		left, known := m.runLeft()
		if known {
			parts = append(parts, "about "+clock(left)+" left")
		}
		add(p.Secondary(strings.Join(parts, dot)))
		if bar := m.runBar(min(width, 58), left, known); bar != "" {
			add(bar)
		}
		add("")
		warned()
		if a := r.steps.active; a >= 0 && a < len(r.steps.steps) && r.steps.steps[a].state == stateActive {
			add(p.Bold(clean(r.steps.steps[a].description)))
			if d := r.steps.steps[a].detail; d != "" {
				add(p.Text(clean(oneLine(d))))
			}
			add("")
		}
		if printed := lastOf(r.log.all(), runPrinted); len(printed) > 0 {
			add(p.Secondary("Printed last"))
			for _, l := range printed {
				add(p.Text(clean(oneLine(l))))
			}
			add("")
		}
		add(p.Secondary("Go anywhere meanwhile. Quitting does not stop it."))
	case r.ok:
		right = p.OK(p.Symbols.OK + " succeeded")
		took := "in " + clock(r.took)
		if down, ok := r.down(); ok {
			took += ", " + m.downWho() + " down for " + clock(down)
		}
		add(p.Secondary(strings.Join(append(parts, took), dot)), "")
		warned()
		if r.found != "" {
			// What it found first, whatever is read after (spec 0085 row 33).
			add(p.Bold(capital(clean(oneLine(r.found)))), "")
		}
		if r.product == "" {
			// morzer's: what holds is what it said, and this console still
			// runs the one before.
			if r.installed != "" {
				add(p.Secondary("this console runs " + clean(m.version) + " until it restarts"))
			}
			return m.runTitle(), right, lines
		}
		add(m.nowHolds()...)
	default:
		right = p.Fail(p.Symbols.Fail + " failed")
		after := "after " + clock(r.took)
		if s := m.runPlan().step(); r.at > 0 && s.state == stateFailed {
			after = "at " + clean(s.name) + ", " + after
		}
		add(p.Fail(strings.Join(append(parts, after), dot)))
		if i := slices.IndexFunc(r.steps.steps, func(s stepView) bool { return s.state == stateFailed }); i >= 0 {
			// The step's own error, where the command's does not repeat it. Here,
			// not under its row: the rows stay where the review drew them.
			if own := clean(oneLine(r.steps.steps[i].detail)); own != "" && (r.failure == nil || !strings.Contains(oneLine(clean(r.failure.Message)), own)) {
				add(p.Text(own))
			}
		}
		add("")
		if f := r.failure; f != nil {
			for _, l := range strings.Split(clean(f.Message), "\n") {
				add(p.Text(l))
			}
			if f.Hint != "" {
				add(p.Secondary(clean(oneLine(f.Hint))))
			}
			add("")
		}
		warned()
		undone := 0
		for _, s := range r.steps.steps {
			if s.state == stateCompensated {
				undone++
			}
		}
		if undone > 0 {
			add(m.fact("Put back", p.Text("what "+pluralise(undone, "step", "steps")+" had changed")))
		}
		if r.product != "" {
			add(m.nowHolds()...)
		}
	}
	return m.runTitle(), right, lines
}

// nowHolds is the run's installation as read since it ended: what was put back
// after a failure, and what is kept.
func (m *consoleModel) nowHolds() []string {
	r, p, g := m.run, m.palette, m.g()
	st, ok := m.heldNow()
	if !ok {
		if o := m.peek(panelKey{r.product, panelStatus}); o.err != nil && !o.tried.Before(r.endedAt) {
			// Read since it ended, and failed: said, until a read works.
			return []string{p.Fail("cannot read what now holds: " + clean(oneLine(o.err.Error())))}
		}
		return []string{p.Secondary("reading what now holds" + g.more)}
	}
	var out []string
	if c := st.CurrentRelease; c != nil {
		out = append(out, m.fact("Runs", p.Text(clean(c.Version.String()))))
	}
	if len(st.Services) > 0 {
		out = append(out, m.fact("Services", m.servicesCell(&st)))
	}
	if len(st.Health) > 0 {
		passed := 0
		for _, h := range st.Health {
			if h.OK {
				passed++
			}
		}
		tone := p.Text
		if passed < len(st.Health) {
			tone = p.Fail
		}
		out = append(out, m.fact("Checks", tone(fmt.Sprintf("%d of %d pass", passed, len(st.Health)))))
	}
	if b := st.LastBackup; b != nil {
		out = append(out, m.fact("Backup", p.Text(ago(m.now().Sub(b.At.Time)))))
	}
	if c := st.PreviousRelease; c != nil && r.undoneByRollback() {
		out = append(out, m.fact("Undo", p.Text(clean(c.Version.String())+" is kept")))
	}
	return out
}

// runLeft is the time the plan's steps not yet finished took in the journal's
// last run of each (p2#6), where it holds every one.
func (m *consoleModel) runLeft() (time.Duration, bool) {
	r := m.run
	if len(r.plan) == 0 {
		return 0, false
	}
	var left time.Duration
	for _, s := range r.plan {
		if v := r.steps.step(s.ID); !s.WillRun || v != nil && v.state != stateActive && v.state != statePending {
			continue
		}
		took, ok := m.stepTook(r.product, opTypeOf(r.action.Args), r.action.Service, s.ID)
		if !ok {
			return 0, false
		}
		left += took
	}
	return left, true
}

// down is how long the run's down steps took, where it had any.
func (r *running) down() (time.Duration, bool) {
	var d time.Duration
	found := false
	for _, s := range r.steps.steps {
		if downSteps[s.id] && s.state == stateDone {
			d, found = d+s.duration, true
		}
	}
	return d, found
}

// downWho is what a run took down: the one service restarted, the one an
// installation has, or its services.
func (m *consoleModel) downWho() string {
	r := m.run
	if r.action.Service != "" {
		return clean(r.action.Service)
	}
	if st, ok := m.heldNow(); ok {
		if svc := onlyService(st); svc != "" {
			return clean(svc)
		}
	}
	return "services"
}

// runBar is the run as a bar of time, spent of what it takes in all, or where the
// journal does not say how long is left, of the plan's steps finished.
func (m *consoleModel) runBar(width int, left time.Duration, known bool) string {
	r, p := m.run, m.palette
	share := 0.0
	switch spent := m.now().Sub(r.started); {
	case known && spent+left > 0:
		share = spent.Seconds() / (spent + left).Seconds()
	case len(r.plan) > 0:
		done := 0
		for _, s := range r.plan {
			if v := r.steps.step(s.ID); v != nil && v.state != stateActive && v.state != statePending {
				done++
			}
		}
		share = float64(done) / float64(len(r.plan))
	default:
		return ""
	}
	n := max(0, min(width, int(share*float64(width))))
	return p.Accent(strings.Repeat(m.barGlyph(), n)) + m.unspent(width-n)
}

// runColumn is the run's steps in r, kept on the one it is on until the arrows
// scroll them.
func (m *consoleModel) runColumn(r rect) []string {
	return m.planColumn(r, m.runPlan(), &m.run.scroll, !m.run.freed)
}

// scrollRun scrolls the run's steps.
func (m *consoleModel) scrollRun(step int) {
	m.run.freed = true
	m.run.scroll = max(0, m.run.scroll+step)
}
