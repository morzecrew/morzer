package tty

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/plain"
)

// A run in place (spec 0085 §5.4): the reviewed command as the console's
// child, its event stream read as it grows and drawn as a panel over the
// console, which h hides and o opens again. The console never signals the
// child; it reads two files the child writes, and removes them once it has
// read them at the end.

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
)

// LogLine is a log record on a command's standard error, beside the JSONL
// events --verbose streams there.
var LogLine = regexp.MustCompile(`^(time=\S+ )?level=(DEBUG|INFO|WARN|ERROR) msg=`)

// running is the one run in place (row 17): from its start until its panel is
// closed after it ended.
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
	// at is the plan's index of the latest step started, from 1 (row 13).
	at int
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

	// hidden is the panel put away with h; reading is the log in the
	// panel's place, scrolled to scroll; asking is the question q asks
	// while it goes.
	hidden, reading, asking bool
	scroll                  int
	// lit is the key of the button the arrows moved to, "" until they do.
	lit string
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
	run, product, review, gen, queued := m.act.Run, a.product, a.review, a.gen, a.queued
	if isSelfUpdate(review.Action) {
		// morzer's, wherever it was asked from: no installation's run.
		product = ""
	}
	return func() tea.Msg {
		started, err := run(ctx, product, review)
		return startedMsg{gen: gen, queued: queued, product: product, review: review, run: started, err: err}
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
			m.closeAct()
		}
		// Taken whatever was closed since: the child is running.
		r := &running{product: msg.product, action: msg.review.Action, plan: msg.review.Steps,
			steps: New(m.theme, nil), started: m.now(), files: msg.run, queued: msg.queued, id: m.idOf(msg.product)}
		r.print = plain.New(&r.log, true)
		m.run = r
		if m.quitting {
			// q was pressed while it started: asked now.
			m.quitting, r.asking, r.lit = false, true, ""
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
			r.apply(e)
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
	f, err := os.Open(path) //nolint:gosec // the file the console made for this run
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

func (r *running) apply(e events.Event) {
	r.steps.apply(e)
	r.print.Handle(e)
	if e.Kind == events.KindMessage && (e.Level == events.LevelWarn || e.Level == events.LevelError) {
		r.warned = lastOf(append(r.warned, e.Message), runSaid)
	}
	if e.Kind == events.KindStepStarted {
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
		r.apply(e)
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
	if r.queued {
		// One that failed does not stop the rest: its row says so.
		return tea.Batch(m.readAgain(r.product), m.checkNext())
	}
	return m.readAgain(r.product)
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
	if f, err := os.Open(path); err == nil { //nolint:gosec // the file the console made for this run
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
	if _, ok := m.heldNow(); ok {
		return nil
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
		r.asking, r.lit = true, ""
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
	a.stage, a.err, a.review.Passed = actReview, err, false
	if a.queued {
		// A check of every installation's that did not start ends the
		// round, as sudo refused would refuse the rest: its row says why.
		if m.checks == nil {
			m.checks = map[string]checked{}
		}
		m.checks[a.product], m.toCheck = checked{at: m.now(), err: oneLine(err.Error()), id: m.idOf(a.product)}, nil
	}
	if m.quitting {
		m.quitting = false
		return tea.Quit
	}
	return nil
}

// runShown says the run's panel, or its question, is over the console.
func (m *consoleModel) runShown() bool {
	r := m.run
	return r != nil && (!r.hidden || r.asking)
}

// openRun is o: the panel again, which an ended run is drawn with until it is
// closed.
func (m *consoleModel) openRun() tea.Cmd {
	if r := m.run; r != nil {
		r.hidden = false
	}
	return nil
}

// runKey is a key while the panel, or its question, is over the console.
func (m *consoleModel) runKey(k string) tea.Cmd {
	r := m.run
	bs := m.runButtons()
	at := m.runButton(bs)
	switch k {
	case "tab", "right":
		r.lit = bs[(at+1)%len(bs)].key
		return nil
	case "shift+tab", "left":
		r.lit = bs[(max(at, 0)-1+len(bs))%len(bs)].key
		return nil
	case "enter":
		if at >= 0 {
			return bs[at].press()
		}
		return nil
	}
	for _, b := range bs {
		if b.key == k {
			return b.press()
		}
	}
	if r.asking {
		switch k {
		case "ctrl+c":
			return tea.Quit
		case "esc":
			r.asking = false
		}
		return nil
	}
	if r.reading {
		switch k {
		case "up", "k":
			r.scroll--
		case "down", "j":
			r.scroll++
		case "pgup":
			r.scroll -= m.height / 2
		case "pgdown":
			r.scroll += m.height / 2
		case "l":
			r.reading, r.lit = false, ""
		case "q", "ctrl+c":
			return m.quit()
		}
		return nil
	}
	switch k {
	case "q", "ctrl+c":
		return m.quit()
	case "z":
		return m.runRollback()
	}
	return nil
}

// runButton is the button of bs the light is on: where the arrows moved it,
// else the main one; -1 for none, as while a run goes, so the Enter that
// started it does not press a second thing.
func (m *consoleModel) runButton(bs []button) int {
	if i := slices.IndexFunc(bs, func(b button) bool { return b.key == m.run.lit }); i >= 0 {
		return i
	}
	return slices.IndexFunc(bs, func(b button) bool { return b.main })
}

// runButtons are the panel's (row 15). No button stops a run.
func (m *consoleModel) runButtons() []button {
	r := m.run
	hide := button{label: "Hide", key: "h", press: func() tea.Cmd { r.hidden = true; return nil }}
	read := button{label: "Read the log", key: "l", press: func() tea.Cmd {
		// At its end: runBox holds the scroll to the rows drawn.
		r.reading, r.scroll, r.lit = true, math.MaxInt/2, ""
		return nil
	}}
	copyLog := button{label: "Copy log", key: "y", press: m.copyLog}
	closer := func(key string, main bool) button {
		return button{label: "Close", key: key, main: main, press: func() tea.Cmd { m.run = nil; return nil }}
	}
	switch {
	case r.asking:
		return []button{
			{label: "Wait", key: "enter", main: true, press: func() tea.Cmd {
				// The console stays, the run shown, until it ends; q then
				// quits at once (row 59). The palette it was asked over is
				// closed, so the run is what is shown.
				r.asking, r.hidden, r.lit = false, false, ""
				if m.acting != nil {
					m.closeAct()
				}
				return nil
			}},
			{label: "Leave it running", key: "q", press: func() tea.Cmd { return tea.Quit }},
		}
	case r.reading:
		return []button{{label: "Back", key: "esc", main: true, press: func() tea.Cmd { r.reading, r.lit = false, ""; return nil }}, copyLog}
	case !r.ended:
		return []button{hide, copyLog}
	case r.ok && r.installed != "":
		return append(m.restartButtons(), read, copyLog)
	case r.ok:
		return []button{closer("enter", true), read, copyLog}
	}
	read.main = true
	copyErr := button{label: "Copy error", key: "y", press: func() tea.Cmd { return m.copyLine(m.runError()) }}
	return []button{read, copyErr, closer("esc", false)}
}

func (m *consoleModel) copyLog() tea.Cmd {
	return m.copyLine(strings.Join(m.run.log.all(), "\n"))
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

// runRollback is z on an ended run's panel: the review of rolling back to the
// release the run kept, as the button row's z.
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
	if !r.ended || !r.ok || r.reading || !ok || st.PreviousRelease == nil || m.selected != "" && m.selected != r.product {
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
}

// where is what the run runs on: its installation, or morzer itself.
func (r *running) where() string {
	if r.product == "" {
		return "morzer"
	}
	return r.product
}

func (r *running) words() [3]string {
	if w, ok := runWords[domain.OperationType(runKind(r.action.Args))]; ok {
		return w
	}
	return [3]string{"Running " + r.action.Label, capital(r.action.Label) + " finished", capital(r.action.Label) + " failed"}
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

// runChip is the header's right side while the panel is hidden (row 16).
func (m *consoleModel) runChip() string {
	r, p, g := m.run, m.palette, m.g()
	took := r.took
	if !r.ended {
		took = m.now().Sub(r.started)
	}
	what := runKind(r.action.Args)
	if n := r.counted(); n != "" && !r.ended {
		what += " " + n
	}
	return m.runSymbol() + " " + p.Text(clean(r.where())+" "+g.dot+" "+what+" "+g.dot+" "+clock(took, false)) +
		"  " + m.keyHint("o", "open")
}

// runRail is what the run's installation's rail row says while it goes.
func (m *consoleModel) runRail() string {
	r := m.run
	what := strings.ToLower(r.words()[0])
	if n := r.counted(); n != "" {
		what += " " + m.g().dot + " " + n
	}
	return m.palette.Accent(m.spinner()) + " " + m.palette.Text(what)
}

// runRow is the run as Activity's first row while it goes (row 16).
func (m *consoleModel) runRow() (row, bool) {
	r := m.run
	if r == nil || r.ended || (m.selected != "" && m.selected != r.product) {
		return row{}, false
	}
	p := m.palette
	what := runKind(r.action.Args) + " " + clean(r.where())
	state := clock(m.now().Sub(r.started), false)
	if n := r.counted(); n != "" {
		state = "step " + n + " " + m.g().dot + " " + state
	}
	cells := []string{p.Text(what)}
	if m.selected == "" {
		cells = []string{p.Text(runKind(r.action.Args)), p.Text(clean(r.where()))}
	}
	return row{key: runRowKey, product: r.product, label: what, level: levelRunning, when: r.started,
		cells: append(cells, p.Accent(state), p.Secondary("now"))}, true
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

// drawnBox is an overlay as drawn: where, its lines, and its buttons with the
// row and the columns each takes, for a click.
type drawnBox struct {
	at      rect
	lines   []string
	buttons []button
	// spans are each button's row, and its first column and the one after
	// its last.
	spans [][3]int
}

// pressAt presses the button drawn at x, y, if one is.
func (d drawnBox) pressAt(x, y int) tea.Cmd {
	for i, s := range d.spans {
		if y == s[0] && x >= s[1] && x < s[2] {
			return d.buttons[i].press()
		}
	}
	return nil
}

// boxed is lines in a box w wide, centred, its buttons on its last rows: as
// many as they take, so none is cut where the box is narrow. The last of
// lines is the place of the buttons' first row.
func (m *consoleModel) boxed(w int, title string, focused bool, lines []string, bs []button, footer string) drawnBox {
	rows, spans := m.pressRows(bs, w-2)
	h := min(m.height-2, len(lines)+len(rows)+1)
	at := rect{(m.width - w) / 2, (m.height - h) / 2, w, h}
	top := at.y + h - 1 - len(rows)
	for i := range spans {
		spans[i][0] += top
		spans[i][1] += at.x + 1
		spans[i][2] += at.x + 1
		if s := spans[i]; m.pointer[1] == s[0] && m.pointer[0] >= s[1] && m.pointer[0] < s[2] {
			bs[i].over = true
			rows, _ = m.pressRows(bs, w-2)
		}
	}
	body := append(m.fit(lines[:len(lines)-1], w-2, h-2-len(rows)), rows...)
	return drawnBox{at: at, lines: m.box(rect{0, 0, w, h}, title, focused, body, footer), buttons: bs, spans: spans}
}

// pressRows is buttons a cell apart, wrapped to width: each row, and for each
// button its row and the columns it takes.
func (m *consoleModel) pressRows(bs []button, width int) ([]string, [][3]int) {
	var rows []string
	var spans [][3]int
	var b strings.Builder
	x := 0
	for _, bt := range bs {
		s := m.press(bt)
		w := ui.Width(s)
		if x > 0 && x+1+w > width {
			rows, x = append(rows, b.String()), 0
			b.Reset()
		}
		if x > 0 {
			b.WriteString(" ")
			x++
		}
		spans = append(spans, [3]int{len(rows), x, x + w})
		b.WriteString(s)
		x += w
	}
	return append(rows, b.String()), spans
}

// runBox is the panel, or the question q asks while it runs.
func (m *consoleModel) runBox() drawnBox {
	r, p, g := m.run, m.palette, m.g()
	w := min(m.width-4, 100)
	inner := w - 2
	words := r.words()
	state := words[0]
	tone := p.Accent
	switch {
	case r.ended && r.ok:
		state, tone = words[1], p.OK
	case r.ended:
		state, tone = words[2], p.Fail
	}
	title := m.runSymbol() + " " + tone(state)
	if r.product != "" {
		// morzer's own says so in its words already.
		title += p.Secondary(" " + g.dot + " " + clean(r.product))
	}
	if r.asking {
		title = p.Warn(p.Symbols.Warn) + " " + p.Text("Quit while it runs?")
	}
	head := []string{m.runStatus(), m.runBar(inner), ""}
	var body []string
	switch {
	case r.asking:
		head = []string{p.Text(capital(r.action.Label) + " is running in " + clean(r.where()) + "."),
			p.Secondary("Left running, it goes on; Activity shows how it ended.")}
	case r.reading:
		head = nil
		title = p.Text("Log") + p.Secondary(" "+g.dot+" "+clean(r.where()))
		for _, l := range r.log.all() {
			body = append(body, ui.Wrap(clean(l), inner)...)
		}
	default:
		// room: the most rows of body a panel the screen's height shows.
		body = m.runBody(inner, max(1, m.height-6-len(head)))
	}
	bs := m.runButtons()
	bs = m.lit(bs, m.runButton(bs))
	h := min(m.height-2, len(head)+len(body)+2+2)
	rows := max(0, h-2-len(head)-2)
	footer := ""
	switch {
	case r.reading:
		r.scroll = max(0, min(r.scroll, len(body)-rows))
		if len(body) > rows {
			footer = p.Secondary("j/k scroll")
		}
		body = body[r.scroll:]
	case len(body) > rows:
		// The lines that must show, the step running and what it
		// says, kept in sight; once ended, the top, where the result is.
		at := min(len(body), max(rows, m.runFocus))
		body = body[at-rows : at]
	}
	return m.boxed(w, title, false, append(append(head, m.fit(body, inner, rows)...), "", ""), bs, footer)
}

// pressLine is buttons a cell apart, and the columns each takes.
func (m *consoleModel) pressLine(bs []button) (string, [][2]int) {
	var b strings.Builder
	var spans [][2]int
	x := 0
	for i, bt := range bs {
		if i > 0 {
			b.WriteString(" ")
			x++
		}
		s := m.press(bt)
		spans = append(spans, [2]int{x, x + ui.Width(s)})
		x += ui.Width(s)
		b.WriteString(s)
	}
	return b.String(), spans
}

// runStatus is the panel's status line (row 14).
func (m *consoleModel) runStatus() string {
	r, p, g := m.run, m.palette, m.g()
	dot := " " + g.dot + " "
	switch {
	case !r.ended:
		parts := []string{clock(m.now().Sub(r.started), false)}
		switch n := r.counted(); {
		case n != "":
			parts = append([]string{"step " + n}, parts...)
		case len(r.plan) > 0:
			parts = append([]string{"starting"}, parts...)
		}
		if left, ok := m.runLeft(); ok {
			parts = append(parts, about(left)+" left")
		}
		return p.Secondary(strings.Join(parts, dot))
	case r.ok:
		out := clock(r.took, true)
		if down, ok := r.down(); ok {
			out += dot + m.downWho() + " down " + clock(down, true)
		}
		return p.Secondary(out)
	}
	out := "failed"
	if r.at > 0 {
		out = fmt.Sprintf("failed at step %d", r.at)
	}
	if r.failure != nil {
		out += dot + clean(oneLine(r.failure.Message))
	}
	return p.Fail(out)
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

// runBar is the plan's steps finished, out of all of them.
func (m *consoleModel) runBar(width int) string {
	r, p := m.run, m.palette
	if len(r.plan) == 0 {
		return ""
	}
	done := 0
	for _, s := range r.plan {
		if v := r.steps.step(s.ID); v != nil && v.state != stateActive && v.state != statePending {
			done++
		}
	}
	full, empty := "▰", "▱"
	if !p.Unicode {
		full, empty = "#", "-"
	}
	n := width * done / len(r.plan)
	tone := p.Accent
	if r.ended && !r.ok {
		tone = p.Fail
	}
	return tone(strings.Repeat(full, n)) + p.Faint(strings.Repeat(empty, width-n))
}

// runBody is the steps, and beside them what the run's state gives: its
// output while it goes, what now holds once done, its error once failed.
// Where they do not fit side by side, the output is under the step running
// and the result above the steps. It sets runFocus, the line a panel too
// short for all of it shows down to.
func (m *consoleModel) runBody(width, room int) []string {
	r := m.run
	steps := m.runSteps()
	beside := m.runBeside()
	active := max(0, min(len(steps)-1, r.steps.active))
	if width < 80 || len(beside) == 0 {
		var out []string
		if r.ended {
			lines := steps
			if len(beside) > 0 {
				lines = append(append(beside, ""), steps...)
			}
			for _, l := range lines {
				out = append(out, ui.Wrap(l, width)...)
			}
			m.runFocus = 0
			return out
		}
		// The output under the step running: its newest rows, as many as
		// leave that step in sight of a panel room rows high.
		var said []string
		for _, l := range steps[:active+1] {
			out = append(out, ui.Wrap(l, width)...)
		}
		for _, l := range beside {
			said = append(said, ui.Wrap(l, width)...)
		}
		keep := max(1, room-len(ui.Wrap(steps[active], width))-2)
		out = append(out, said[max(0, len(said)-keep):]...)
		m.runFocus = len(out) + 2
		for _, l := range steps[active+1:] {
			out = append(out, ui.Wrap(l, width)...)
		}
		return out
	}
	m.runFocus = active + 3
	if r.ended {
		m.runFocus = 0
	}
	left := width * 3 / 5
	right := width - left - 2
	var wrapped []string
	for _, l := range beside {
		wrapped = append(wrapped, ui.Wrap(l, right)...)
	}
	steps = m.fit(steps, left, max(len(steps), len(wrapped)))
	for i := range steps {
		if i < len(wrapped) {
			steps[i] += "  " + wrapped[i]
		}
	}
	return steps
}

// runSteps are the run's steps (row 14), or the run as one step where its
// stream carries none (row 41).
func (m *consoleModel) runSteps() []string {
	r, p, g := m.run, m.palette, m.g()
	sym := p.Symbols
	if len(r.steps.steps) == 0 && len(r.plan) > 0 && !r.ended {
		// The plan reviewed, until the stream lists the steps it runs.
		var out []string
		for _, s := range r.plan {
			out = append(out, p.Faint(sym.Pending+" "+clean(s.Description)))
		}
		return out
	}
	if len(r.steps.steps) == 0 {
		mark, took := m.runSymbol(), clock(m.now().Sub(r.started), true)
		if r.ended {
			took = clock(r.took, true)
		}
		return []string{mark + " " + p.Text(actionTitle(r.action.Label)) + "  " + p.Secondary(took)}
	}
	var out []string
	for _, s := range r.steps.steps {
		desc := clean(s.description)
		switch s.state {
		case stateDone:
			out = append(out, p.OK(sym.OK)+" "+p.Text(desc)+"  "+p.Secondary(clock(s.duration, true)))
		case stateSkipped:
			out = append(out, p.Secondary(sym.Skipped+" "+desc+" "+g.dot+" skipped"))
		case stateCompensated:
			out = append(out, p.Warn(sym.Compensated)+" "+p.Text(desc)+"  "+p.Secondary("undone"))
		case stateFailed:
			out = append(out, p.Fail(sym.Fail)+" "+p.Text(desc))
			if s.detail != "" {
				out = append(out, "  "+p.Fail(clean(oneLine(s.detail))))
			}
		case stateActive:
			line := p.Accent(m.spinner()) + " " + p.Bold(desc)
			if s.progress >= 0 {
				cells := int(min(1, s.progress) * 10)
				full, empty := "▰", "▱"
				if !p.Unicode {
					full, empty = "#", "-"
				}
				line += "  " + p.Accent(strings.Repeat(full, cells)) + p.Faint(strings.Repeat(empty, 10-cells))
			}
			if s.detail != "" {
				line += " " + p.Secondary(clean(oneLine(s.detail)))
			}
			out = append(out, line)
		default:
			out = append(out, p.Faint(sym.Pending+" "+desc))
		}
	}
	return out
}

// runBeside is what is drawn beside the steps (row 14): the stream's warnings
// first, as plain mode prints them, then what the run's state gives.
func (m *consoleModel) runBeside() []string {
	r, p, g := m.run, m.palette, m.g()
	var warned []string
	for _, w := range r.warned {
		warned = append(warned, p.Warn(p.Symbols.Warn)+" "+p.Text(clean(oneLine(w))))
	}
	switch {
	case !r.ended:
		out := warned
		for _, l := range r.steps.output.all() {
			out = append(out, p.Secondary(clean(oneLine(l))))
		}
		return out
	case !r.ok:
		out := warned
		if r.failure != nil {
			out = append(out, p.Fail(clean(oneLine(r.failure.Message))))
			if r.failure.Hint != "" {
				out = append(out, p.Secondary(clean(oneLine(r.failure.Hint))))
			}
		}
		return out
	}
	if r.found != "" {
		// Row 33: what it found first, whatever is read after.
		warned = append(warned, p.Bold(capital(clean(oneLine(r.found)))), "")
	}
	if r.product == "" {
		// morzer's: what holds is what it said, and this console still
		// runs the one before.
		if r.installed != "" {
			warned = append(warned, p.Secondary("this console runs "+clean(m.version)+" until it restarts"))
		}
		return warned
	}
	st, ok := m.heldNow()
	if !ok {
		if o := m.peek(panelKey{r.product, panelStatus}); o.err != nil && !o.tried.Before(r.endedAt) {
			// Read since it ended, and failed: said, until a read works.
			return append(warned, p.Fail("cannot read what now holds: "+clean(oneLine(o.err.Error()))))
		}
		return append(warned, p.Secondary("reading what now holds"+g.more))
	}
	out := append(warned, p.Bold("What now holds"))
	if c := st.CurrentRelease; c != nil {
		out = append(out, p.Text("release "+c.Version.String()))
	}
	if b := st.LastBackup; b != nil {
		out = append(out, p.Text("backup "+ago(m.now().Sub(b.At.Time))))
	}
	if v, ok := m.rollbackTo(); ok {
		out = append(out, m.keyHint("z", "roll back to "+v))
	}
	// The services last: a long list is what a short panel cuts.
	for _, svc := range st.Services {
		if svc.OneOff {
			continue
		}
		out = append(out, m.pip(ui.ServiceCondition(svc, st.Stopped != nil))+" "+p.Text(clean(svc.Name))+" "+p.Secondary(clean(ui.ServiceStateText(svc))))
	}
	return out
}
