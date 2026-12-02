package tty_test

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/ui/theme"
	"github.com/morzecrew/morzer/internal/ui/tty"
)

// Run is the whole terminal-program lifecycle, and the reason internal/cli
// does not import Bubble Tea. What it has to get right is not the drawing --
// the model tests cover that -- but the handover: a display that cannot start
// must not take the operation with it, and work must run either way.

// pipeInput is a real *os.File that is not a terminal and never delivers a
// key, which is what a redirected run gives Bubble Tea.
//
// A pipe rather than /dev/null: bubbletea's cancel reader registers the input
// with epoll, and /dev/null cannot be registered -- the program then fails to
// start for a reason that has nothing to do with what is under test.
func pipeInput(t *testing.T) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	// Only the write end is closed. Bubble Tea's read loop is a goroutine
	// that outlives Run -- it sits in epoll on the descriptor it was given
	// and is not joined at teardown -- so closing the read end here is a
	// race on the file, which the detector duly found. Letting the read end
	// be collected leaks one descriptor per test and races with nothing.
	t.Cleanup(func() { _ = w.Close() })
	return r
}

func TestRunExecutesTheWorkAndTearsTheViewDown(t *testing.T) {
	bus := events.NewBus()
	var out bytes.Buffer

	var (
		mu        sync.Mutex
		ran       bool
		failure   error
		failureOK bool
	)

	tty.Run(tty.Options{
		Output:    &out,
		Input:     pipeInput(t),
		Theme:     theme.New(false, false),
		Subscribe: func(s events.Sink) func() { return bus.Subscribe(s) },
		OnDisplayFailure: func(err error) {
			mu.Lock()
			defer mu.Unlock()
			failure, failureOK = err, true
		},
	}, func() {
		mu.Lock()
		ran = true
		mu.Unlock()

		bus.Publish(events.OperationStarted("op-1", domain.OpTypeUpdate,
			"update demo", []string{"a", "b"}, false))
		bus.Publish(events.StepStarted("op-1", "a", "first step", 0, 2))
		bus.Publish(events.StepFinished("op-1", "a", domain.StepSucceeded, time.Millisecond, nil))
	})

	mu.Lock()
	defer mu.Unlock()

	if !ran {
		t.Fatal("the work never ran, so attaching a display can stop an operation")
	}
	// The handover is called exactly once, with nil on a clean run: the
	// caller uses it to decide whether the plain presenter takes over.
	if !failureOK {
		t.Error("the caller was never told the display finished, so it cannot " +
			"know whether to print the summary itself")
	}
	if failure != nil {
		t.Errorf("a clean run reported a display failure: %v", failure)
	}
}

// TestWorkRunsEvenWhenTheDisplayCannotStart. A rendering fault is not an
// operation fault and must never reach an exit code.
func TestWorkRunsEvenWhenTheDisplayCannotStart(t *testing.T) {
	bus := events.NewBus()

	var (
		mu  sync.Mutex
		ran bool
	)

	tty.Run(tty.Options{
		// A writer that refuses everything, which is what a closed
		// terminal looks like from inside the program.
		Output:           brokenWriter{},
		Input:            pipeInput(t),
		Theme:            theme.New(false, false),
		Subscribe:        func(s events.Sink) func() { return bus.Subscribe(s) },
		OnDisplayFailure: func(error) {},
	}, func() {
		mu.Lock()
		ran = true
		mu.Unlock()
	})

	mu.Lock()
	defer mu.Unlock()
	if !ran {
		t.Fatal("a display that could not draw stopped the operation, which turns " +
			"a cosmetic problem into an outage")
	}
}

// TestTheSubscriptionIsRemovedAfterwards. A sink left attached would keep a
// dead program's channel in the bus for the life of the process.
func TestTheSubscriptionIsRemovedAfterwards(t *testing.T) {
	bus := events.NewBus()

	var (
		mu         sync.Mutex
		subscribed int
		removed    int
	)

	tty.Run(tty.Options{
		Output: &bytes.Buffer{},
		Input:  pipeInput(t),
		Theme:  theme.New(false, false),
		Subscribe: func(s events.Sink) func() {
			mu.Lock()
			subscribed++
			mu.Unlock()
			unsub := bus.Subscribe(s)
			return func() {
				mu.Lock()
				removed++
				mu.Unlock()
				unsub()
			}
		},
		OnDisplayFailure: func(error) {},
	}, func() {})

	mu.Lock()
	defer mu.Unlock()
	if subscribed != 1 || removed != 1 {
		t.Errorf("subscribed %d times and unsubscribed %d; the bus keeps a dead "+
			"program's sink", subscribed, removed)
	}
}

// TestNoOptionsAtAllStillRunsTheWork covers the zero value, which a caller
// that only wants the work reaches by accident.
func TestNoOptionsAtAllStillRunsTheWork(t *testing.T) {
	var ran bool
	tty.Run(tty.Options{
		Output:    &bytes.Buffer{},
		Input:     pipeInput(t),
		Theme:     theme.New(false, false),
		Subscribe: func(events.Sink) func() { return func() {} },
	}, func() { ran = true })

	if !ran {
		t.Error("the work did not run with no failure handler configured")
	}
}

// brokenWriter is a terminal that has gone away.
type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("terminal closed") }

// An operation that starts after the previous one finished, as the facts run
// follows an apply, is drawn in a view of its own rather than lost (#490).
func TestAnOperationThatFollowsAnotherIsShown(t *testing.T) {
	bus := events.NewBus()
	var out lockedBuffer

	tty.Run(tty.Options{
		Output:    &out,
		Input:     pipeInput(t),
		Theme:     theme.New(false, false),
		Subscribe: func(s events.Sink) func() { return bus.Subscribe(s) },
	}, func() {
		bus.Publish(events.OperationStarted("op-1", domain.OpTypeApply, "apply demo", []string{"a"}, false))
		bus.Publish(events.StepStarted("op-1", "a", "start services", 0, 1))
		bus.Publish(events.StepFinished("op-1", "a", domain.StepSucceeded, time.Millisecond, nil))
		bus.Publish(events.OperationFinished("op-1", domain.OpTypeApply, domain.StatusSucceeded, time.Millisecond, nil))

		bus.Publish(events.OperationStarted("op-2", domain.OpTypeTask, "run task facts", []string{"b"}, false))
		bus.Publish(events.StepStarted("op-2", "b", "run the facts task", 0, 1))
		bus.Publish(events.StepFinished("op-2", "b", domain.StepSucceeded, time.Millisecond, nil))
		bus.Publish(events.OperationFinished("op-2", domain.OpTypeTask, domain.StatusSucceeded, time.Millisecond, nil))
	})

	drawn := out.String()
	if !bytes.Contains([]byte(drawn), []byte("apply demo")) {
		t.Fatalf("the first operation was not drawn:\n%s", drawn)
	}
	if !bytes.Contains([]byte(drawn), []byte("run task facts")) {
		t.Errorf("the operation that followed was not drawn:\n%s", drawn)
	}
}

// lockedBuffer is a buffer two programs can write in turn.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// A warning published after an operation's view drew its last frame, as the
// facts run's is, still reaches the screen (#490).
func TestAWarningAfterTheViewIsShown(t *testing.T) {
	bus := events.NewBus()
	var out lockedBuffer

	tty.Run(tty.Options{
		Output:    &out,
		Input:     pipeInput(t),
		Theme:     theme.New(false, false),
		Subscribe: func(s events.Sink) func() { return bus.Subscribe(s) },
	}, func() {
		bus.Publish(events.OperationStarted("op-1", domain.OpTypeTask, "run task facts", []string{"a"}, false))
		bus.Publish(events.StepStarted("op-1", "a", "run the facts task", 0, 1))
		bus.Publish(events.StepFinished("op-1", "a", domain.StepFailed, time.Millisecond, nil))
		bus.Publish(events.OperationFinished("op-1", domain.OpTypeTask, domain.StatusFailed, time.Millisecond, nil))
		// The facts are signed and recorded before the warning, and the
		// view has drawn its last frame by then: the outcome in its footer.
		waitFor(t, &out, "failed")
		bus.Publish(events.Message(events.LevelWarn, "facts: the facts task exited 3; the previous facts stay"))
	})

	if drawn := out.String(); !strings.Contains(drawn, "the previous facts stay") {
		t.Errorf("the warning after the view was dropped:\n%s", drawn)
	}
}

// waitFor waits, a bounded time, for the view to have drawn want.
func waitFor(t *testing.T, out *lockedBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(out.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("the view never drew %q:\n%s", want, out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// stuckWriter is a terminal that takes no output until released.
type stuckWriter struct{ release chan struct{} }

func (w stuckWriter) Write(p []byte) (int, error) {
	<-w.release
	return len(p), nil
}

// A terminal that stops taking output does not stop the operation: the event
// bus is the engine's, and publishing never waits on the screen (#496).
func TestASlowTerminalDoesNotHoldTheOperation(t *testing.T) {
	bus := events.NewBus()
	out := stuckWriter{release: make(chan struct{})}

	tty.Run(tty.Options{
		Output:    out,
		Input:     pipeInput(t),
		Theme:     theme.New(false, false),
		Subscribe: func(s events.Sink) func() { return bus.Subscribe(s) },
	}, func() {
		published := make(chan struct{})
		go func() {
			defer close(published)
			bus.Publish(events.OperationStarted("op-1", domain.OpTypeApply, "apply demo", []string{"a"}, false))
			bus.Publish(events.OperationFinished("op-1", domain.OpTypeApply, domain.StatusSucceeded, time.Millisecond, nil))
			bus.Publish(events.OperationStarted("op-2", domain.OpTypeTask, "run task facts", []string{"b"}, false))
			bus.Publish(events.OperationFinished("op-2", domain.OpTypeTask, domain.StatusSucceeded, time.Millisecond, nil))
		}()
		select {
		case <-published:
		case <-time.After(2 * time.Second):
			t.Error("publishing waited on a terminal that took no output")
		}
		close(out.release)
		<-published
	})
}

// A Ctrl-C reaches the view on screen, not one that has quit (#496).
func TestCtrlCReachesTheViewThatFollowed(t *testing.T) {
	bus := events.NewBus()
	var out lockedBuffer
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	cancelled := make(chan struct{}, 1)

	tty.Run(tty.Options{
		Output:    &out,
		Input:     r,
		Theme:     theme.New(false, false),
		OnCancel:  func() { cancelled <- struct{}{} },
		Subscribe: func(s events.Sink) func() { return bus.Subscribe(s) },
	}, func() {
		bus.Publish(events.OperationStarted("op-1", domain.OpTypeApply, "apply demo", []string{"a"}, false))
		bus.Publish(events.OperationFinished("op-1", domain.OpTypeApply, domain.StatusSucceeded, time.Millisecond, nil))
		bus.Publish(events.OperationStarted("op-2", domain.OpTypeTask, "run task facts", []string{"b"}, false))
		waitFor(t, &out, "run task facts")

		if _, err := w.Write([]byte{0x03}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-cancelled:
		case <-time.After(5 * time.Second):
			t.Error("the Ctrl-C did not reach the view on screen")
		}
		bus.Publish(events.OperationFinished("op-2", domain.OpTypeTask, domain.StatusInterrupted, time.Millisecond, nil))
	})
}

// stalledScreen takes no output until released, and keeps it from then on.
// entered is closed at the first write, once the view is stuck on it.
type stalledScreen struct {
	release chan struct{}
	entered chan struct{}
	once    sync.Once
	lockedBuffer
}

func (s *stalledScreen) Write(p []byte) (int, error) {
	s.once.Do(func() { close(s.entered) })
	<-s.release
	return s.lockedBuffer.Write(p)
}

// A terminal stalled through a step that prints a great deal still shows the
// operation, its warning and its outcome once it takes output again (#496).
func TestAStalledTerminalStillShowsWhatMatters(t *testing.T) {
	bus := events.NewBus()
	out := &stalledScreen{release: make(chan struct{}), entered: make(chan struct{})}

	tty.Run(tty.Options{
		Output:    out,
		Input:     pipeInput(t),
		Theme:     theme.New(false, false),
		Subscribe: func(s events.Sink) func() { return bus.Subscribe(s) },
	}, func() {
		bus.Publish(events.OperationStarted("op-1", domain.OpTypeUpdate, "update demo", []string{"pull"}, false))
		bus.Publish(events.StepStarted("op-1", "pull", "pull images", 0, 1))
		// The flood comes only once the view is stuck on the terminal.
		select {
		case <-out.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("the view never wrote to the terminal")
		}
		for range 20000 {
			bus.Publish(events.StepOutput("", "", "pulling a layer"))
		}
		bus.Publish(events.Message(events.LevelWarn, "a warning worth reading"))
		bus.Publish(events.StepFinished("op-1", "pull", domain.StepFailed, time.Millisecond, nil))
		bus.Publish(events.OperationFinished("op-1", domain.OpTypeUpdate, domain.StatusFailed, time.Millisecond, nil))
		close(out.release)
	})

	drawn := out.String()
	for _, want := range []string{"update demo", "a warning worth reading", "failed"} {
		if !strings.Contains(drawn, want) {
			t.Errorf("%q was lost:\n%s", want, drawn)
		}
	}
}
