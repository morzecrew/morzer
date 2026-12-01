package tty

import (
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"

	tea "github.com/charmbracelet/bubbletea"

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
	// mid-run. It is how the caller hands the rest of the operation back to
	// the plain presenter.
	//
	// It is not an error return, because a rendering fault is not an
	// operation fault and must never reach an exit code.
	OnDisplayFailure func(error)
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

	var (
		mu       sync.Mutex
		program  *tea.Program
		done     chan struct{}
		finished bool // the current program's operation has finished
		// late are the warnings published after the view drew its last
		// frame, which no program is left to draw.
		late []string
	)
	// Set by a program that could not run, without the lock: the sink may
	// be holding it while it waits for that program to end.
	var failed atomic.Bool
	start := func() {
		program = tea.NewProgram(
			New(opts.Theme, opts.OnCancel),
			tea.WithOutput(opts.Output),
			tea.WithInput(opts.Input),
		)
		done = make(chan struct{})
		p, d := program, done
		go func() {
			defer close(d)
			final, err := p.Run()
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
	start()
	// Drawn as the view draws a warning, once no view is on the screen.
	flush := func() {
		if opts.Output != nil && opts.Theme != nil {
			for _, msg := range late {
				_, _ = fmt.Fprintln(opts.Output, opts.Theme.Warn(opts.Theme.Symbols.Warn+" "+msg))
			}
		}
		late = nil
	}

	sink := events.SinkFunc(func(e events.Event) {
		mu.Lock()
		defer mu.Unlock()
		if failed.Load() {
			return
		}
		if finished && e.Kind == events.KindMessage && (e.Level == events.LevelWarn || e.Level == events.LevelError) {
			late = append(late, e.Message)
			return
		}
		if e.Kind == events.KindOperationStarted && finished {
			// The finished view draws its last frame first, so the two
			// never share the screen.
			<-done
			flush()
			start()
			finished = false
		}
		if e.Kind == events.KindOperationFinished {
			finished = true
		}
		Subscribe(program).Handle(e)
	})
	unsubscribe := opts.Subscribe(sink)
	work()
	unsubscribe()

	mu.Lock()
	p, d := program, done
	mu.Unlock()
	p.Quit()
	<-d
	mu.Lock()
	if !failed.Load() {
		flush()
	}
	mu.Unlock()

	handOver(nil)
}
