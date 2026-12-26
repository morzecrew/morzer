package tty

import (
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// Options configure one live run.
type Options struct {
	// Output is where the view is drawn. stderr, always: stdout carries the
	// command's result, and a spinner in it would break the first pipeline
	// anyone wrote.
	Output io.Writer

	// Input is the terminal the program reads keys from, or nil when there
	// is no terminal to read from -- a redirected stdin, an embedder's
	// buffer. Nil is not a degraded mode by accident: Bubble Tea subscribes
	// to input only when it has some, so nothing tries to put a pipe into
	// raw mode, and ctrl-C stays an ordinary signal because nothing
	// suppressed it. Only Ctrl-C means
	// anything.
	Input io.Reader

	// OnCancel is invoked on the first Ctrl-C. Raw mode turns ISIG off, so
	// the keystroke is the only form a ^C takes at a live view -- without
	// this callback the footer's "ctrl-c to cancel" is a lie and the
	// operation runs to completion. A second Ctrl-C force-quits.
	OnCancel func()

	Theme *theme.Theme

	// Subscribe attaches a sink to the event bus and returns the
	// unsubscribe function. Passed in rather than taking a *events.Bus so
	// this package needs no knowledge of how the bus is assembled.
	Subscribe func(events.Sink) func()

	// OnDisplayFailure is called when the program cannot start, or dies
	// mid-run, and with nil once Run is done otherwise.
	//
	// It is not an error return, because a rendering fault is not an
	// operation fault and must never reach an exit code.
	OnDisplayFailure func(error)

	// Fallback is handed every event no view drew, in order, from the
	// moment a view failed: the queued ones as well as those that come
	// after, so nothing is lost between the failure and the caller's next
	// presenter, and nothing reaches both (#496).
	Fallback events.Sink
}

// Run attaches the live view to the bus, runs work, and tears the view down.
//
// A program lives for one operation and no longer. Everything outside one --
// `status`, an error raised before the engine is reached -- is plain output,
// and there is no state worth keeping between operations anyway. An operation
// that starts after the previous one finished, as the facts run follows an
// apply, gets a program of its own, once the finished one has drawn its last
// frame (#490).
//
// The bus is the engine's and delivers on its goroutine, so events are queued
// and drawn from a goroutine of their own: a terminal that is slow to take
// output never holds the operation (#496). Run returns once every queued
// event is drawn.
//
// This function is why internal/cli does not import Bubble Tea: the whole
// terminal-program lifecycle lives here, behind an interface made of the
// event bus and a closure.
func Run(opts Options, work func()) {
	var once sync.Once
	handOver := func(err error) {
		once.Do(func() {
			if opts.OnDisplayFailure != nil {
				opts.OnDisplayFailure(err)
			}
		})
	}

	q := newQueue()
	shown := make(chan struct{})
	go func() {
		defer close(shown)
		show(opts, q, handOver)
	}()

	// The only coupling between the engine's event stream and this package,
	// and it points one way.
	unsubscribe := opts.Subscribe(events.SinkFunc(q.push))
	work()
	unsubscribe()
	q.close()
	<-shown

	handOver(nil)
}

// runProgram runs a view's program: a variable so a test can make one fail
// when it chooses, which Bubble Tea gives no way to do from outside.
var runProgram = (*tea.Program).Run

// show draws the queued events, a program for each operation, until the queue
// is closed and empty.
func show(opts Options, q *queue, handOver func(error)) {
	var (
		program *tea.Program
		done    chan struct{}
		// Set by a program that could not run: plain output has taken
		// over from there.
		failed atomic.Bool
	)
	start := func() {
		opts.Theme.Resolve()
		p := tea.NewProgram(
			New(opts.Theme, opts.OnCancel),
			tea.WithOutput(opts.Output),
			tea.WithInput(opts.Input),
			// The model's own 80x24. A terminal's real size replaces it; a
			// writer that is not one has none, and Bubble Tea v2 draws
			// nothing at 0x0.
			tea.WithWindowSize(80, 24),
		)
		d := make(chan struct{})
		program, done = p, d
		go func() {
			defer close(d)
			final, err := runProgram(p)
			if err != nil {
				failed.Store(true)
				handOver(err)
				return
			}
			if m, ok := final.(*Model); ok && m.forceQuit {
				os.Exit(domain.ExitInterrupted)
			}
		}()
	}

	// late are the warnings published after the view drew its last frame,
	// which no program is left to draw; drawn as the view draws one, once
	// no view is on the screen.
	var late []string
	flush := func() {
		if opts.Output != nil && opts.Theme != nil {
			for _, msg := range late {
				_, _ = fmt.Fprintln(opts.Output, opts.Theme.Warn(opts.Theme.Symbols.Warn+" "+msg))
			}
		}
		late = nil
	}

	// active is the start of the operation a view is drawing, once the
	// view took it. Plain output numbers steps from an operation's start,
	// so a failed view's is handed on first.
	var active *events.Event
	handOn := func(e events.Event) {
		if opts.Fallback == nil {
			return
		}
		if active != nil {
			opts.Fallback.Handle(*active)
			active = nil
		}
		opts.Fallback.Handle(e)
	}
	// send hands e to the view and reports whether the view took it.
	// Send returns without delivering once the view's context is
	// cancelled, which its shutdown does before its failure is known, so
	// that is settled once the view has ended rather than by a check made
	// before sending.
	send := func(e events.Event) bool {
		taken := make(chan struct{})
		program.Send(eventMsg{event: e, taken: taken})
		select {
		case <-taken:
			return true
		case <-done:
			select {
			case <-taken:
				return true
			default:
				return false
			}
		}
	}

	start()
	finished := false // the current program's operation has finished
	for e, ok := q.pop(); ok; e, ok = q.pop() {
		if failed.Load() {
			handOn(e)
			continue
		}
		if finished && e.Kind == events.KindMessage && (e.Level == events.LevelWarn || e.Level == events.LevelError) {
			late = append(late, e.Message)
			continue
		}
		if e.Kind == events.KindOperationStarted && finished {
			// The finished view draws its last frame first, so the two
			// never share the screen. Send returned once the view took
			// the finish, so it may fail while shutting down: no view
			// opens after one that failed.
			<-done
			flush()
			if failed.Load() {
				handOn(e)
				continue
			}
			start()
			finished = false
		}
		if e.Kind == events.KindOperationFinished {
			finished = true
		}
		if !send(e) {
			if failed.Load() {
				handOn(e)
			}
			continue
		}
		switch e.Kind {
		case events.KindOperationStarted:
			started := e
			active = &started
		case events.KindOperationFinished:
			active = nil
		}
	}
	// Send, not Quit: Bubble Tea v2's Quit does nothing to a program that
	// has not started yet, and an operation can end before its view does.
	program.Send(tea.Quit())
	<-done
	// Whether or not the view failed: plain output was muted when these
	// were published, so nothing else has shown them.
	flush()
}

// maxQueuedOutput is how many step output lines the queue holds for a view
// that has fallen behind. The view shows a step's last outputTail lines and a
// step boundary clears them, so the oldest are lines it would only have
// scrolled past.
const maxQueuedOutput = 256

// queue holds the events the view has yet to draw. A push never waits. Every
// line a subprocess prints is an event, so output lines past
// maxQueuedOutput go oldest first, and a step's progress keeps its newest
// reading alone; every other event is kept (#496).
type queue struct {
	mu     sync.Mutex
	more   *sync.Cond
	events []events.Event
	output int // the step output lines among events
	closed bool
}

func newQueue() *queue {
	q := &queue{}
	q.more = sync.NewCond(&q.mu)
	return q
}

func (q *queue) push(e events.Event) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	switch e.Kind {
	case events.KindStepProgress:
		for i := range q.events {
			if p := &q.events[i]; p.Kind == e.Kind && p.OpID == e.OpID && p.StepID == e.StepID {
				*p = e
				return
			}
		}
	case events.KindStepOutput:
		if q.output == maxQueuedOutput {
			i := slices.IndexFunc(q.events, func(e events.Event) bool { return e.Kind == events.KindStepOutput })
			q.events = slices.Delete(q.events, i, i+1)
			q.output--
		}
		q.output++
	}
	q.events = append(q.events, e)
	q.more.Signal()
}

func (q *queue) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	q.more.Signal()
}

// pop waits for the next event, and reports false once the queue is closed
// and empty.
func (q *queue) pop() (events.Event, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.events) == 0 && !q.closed {
		q.more.Wait()
	}
	if len(q.events) == 0 {
		return events.Event{}, false
	}
	e := q.events[0]
	q.events = q.events[1:]
	if e.Kind == events.KindStepOutput {
		q.output--
	}
	return e, true
}
