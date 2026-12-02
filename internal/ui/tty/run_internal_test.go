package tty

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/ui/plain"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// screen is a terminal two programs, or a program and a fallback, write in
// turn.
type screen struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *screen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// seen records the events a sink was handed.
type seen struct {
	mu     sync.Mutex
	events []events.Event
}

func (s *seen) Handle(e events.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
}

func (s *seen) has(kind events.Kind, text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.events {
		if e.Kind == kind && (strings.Contains(e.Description, text) || strings.Contains(e.Message, text)) {
			return true
		}
	}
	return false
}

func idleInput(t *testing.T) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return r
}

// A view that fails while it shuts down, after its operation finished, opens no
// view for the next operation, and what it did not draw is handed on (#496).
func TestAViewThatFailsHandsOnWhatItDidNotDraw(t *testing.T) {
	var programs atomic.Int32
	release := make(chan struct{})
	runProgram = func(p *tea.Program) (tea.Model, error) {
		m, err := p.Run()
		if programs.Add(1) == 1 {
			<-release
			return m, errors.New("the terminal went away")
		}
		return m, err
	}
	t.Cleanup(func() { runProgram = (*tea.Program).Run })

	bus := events.NewBus()
	var out screen
	var fallback seen

	Run(Options{
		Output:           &out,
		Input:            idleInput(t),
		Theme:            theme.New(false, false),
		Subscribe:        func(s events.Sink) func() { return bus.Subscribe(s) },
		Fallback:         &fallback,
		OnDisplayFailure: func(error) {},
	}, func() {
		bus.Publish(events.OperationStarted("op-1", domain.OpTypeApply, "apply demo", []string{"a"}, false))
		bus.Publish(events.OperationFinished("op-1", domain.OpTypeApply, domain.StatusSucceeded, time.Millisecond, nil))
		bus.Publish(events.OperationStarted("op-2", domain.OpTypeTask, "run task facts", []string{"b"}, false))
		bus.Publish(events.Message(events.LevelWarn, "facts: the facts task exited 3; the previous facts stay"))
		bus.Publish(events.OperationFinished("op-2", domain.OpTypeTask, domain.StatusFailed, time.Millisecond, nil))
		close(release)
	})

	if n := programs.Load(); n != 1 {
		t.Errorf("%d views opened; after a failure none should", n)
	}
	if strings.Contains(out.String(), "run task facts") {
		t.Errorf("a view drew the next operation beside plain output:\n%s", out.String())
	}
	want := []events.Event{
		{Kind: events.KindOperationStarted, OpID: "op-2", Description: "run task facts"},
		{Kind: events.KindMessage, Message: "facts: the facts task exited 3; the previous facts stay"},
		{Kind: events.KindOperationFinished, OpID: "op-2"},
	}
	fallback.mu.Lock()
	got := fallback.events
	fallback.mu.Unlock()
	if len(got) != len(want) {
		t.Fatalf("handed on %d events, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Kind != w.Kind || g.OpID != w.OpID || g.Description != w.Description || g.Message != w.Message {
			t.Errorf("event %d handed on is %s %q %q %q, want %s %q %q %q", i,
				g.Kind, g.OpID, g.Description, g.Message, w.Kind, w.OpID, w.Description, w.Message)
		}
	}
}

// drawnOn waits, a bounded time, for the view to have drawn want.
func drawnOn(t *testing.T, s *screen, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(s.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("the view never drew %q:\n%s", want, s.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// failingFirstView makes the first view's program quit when told, and then
// keeps its failure from being known until released: the window between a
// view ending and the loop learning it failed.
func failingFirstView(t *testing.T) (quit func(), exited <-chan struct{}, fail func()) {
	t.Helper()
	var programs atomic.Int32
	q, x, f := make(chan struct{}), make(chan struct{}), make(chan struct{})
	runProgram = func(p *tea.Program) (tea.Model, error) {
		if programs.Add(1) != 1 {
			return p.Run()
		}
		go func() {
			<-q
			p.Quit()
		}()
		m, _ := p.Run()
		close(x)
		<-f
		return m, errors.New("the terminal went away")
	}
	t.Cleanup(func() { runProgram = (*tea.Program).Run })
	return func() { close(q) }, x, func() { close(f) }
}

// An event sent as the view fails, after it stopped taking events and before
// its failure is known, is handed on rather than lost (#496).
func TestAnEventSentAsTheViewFailsIsHandedOn(t *testing.T) {
	quit, exited, fail := failingFirstView(t)
	bus := events.NewBus()
	var out screen
	var fallback seen

	Run(Options{
		Output:           &out,
		Input:            idleInput(t),
		Theme:            theme.New(false, false),
		Subscribe:        func(s events.Sink) func() { return bus.Subscribe(s) },
		Fallback:         &fallback,
		OnDisplayFailure: func(error) {},
	}, func() {
		bus.Publish(events.OperationStarted("op-1", domain.OpTypeUpdate, "update demo", []string{"pull", "start"}, false))
		drawnOn(t, &out, "update demo")
		quit()
		<-exited
		bus.Publish(events.Message(events.LevelWarn, "a warning as the view failed"))
		// Time for the loop to reach the warning while the failure is
		// not yet known. The view hands it on whatever the timing; the
		// pause is what lets a loop that checks before sending lose it.
		time.Sleep(50 * time.Millisecond)
		fail()
		bus.Publish(events.OperationFinished("op-1", domain.OpTypeUpdate, domain.StatusSucceeded, time.Millisecond, nil))
	})

	if !fallback.has(events.KindMessage, "a warning as the view failed") {
		t.Errorf("the warning sent as the view failed was lost: %+v", fallback.events)
	}
}

// After a view fails mid-operation, plain output numbers the operation's steps
// as the view did, from the start the view took (#496).
func TestPlainOutputPicksUpTheOperationAViewFailedIn(t *testing.T) {
	quit, exited, fail := failingFirstView(t)
	bus := events.NewBus()
	var out, plainOut screen
	failed := make(chan struct{})

	Run(Options{
		Output:           &out,
		Input:            idleInput(t),
		Theme:            theme.New(false, false),
		Subscribe:        func(s events.Sink) func() { return bus.Subscribe(s) },
		Fallback:         plain.New(&plainOut, false),
		OnDisplayFailure: func(error) { close(failed) },
	}, func() {
		bus.Publish(events.OperationStarted("op-1", domain.OpTypeUpdate, "update demo", []string{"pull", "start"}, false))
		bus.Publish(events.StepStarted("op-1", "pull", "pull images", 0, 2))
		drawnOn(t, &out, "pull images")
		quit()
		<-exited
		fail()
		<-failed
		bus.Publish(events.StepFinished("op-1", "pull", domain.StepSucceeded, time.Millisecond, nil))
		bus.Publish(events.StepStarted("op-1", "start", "start services", 1, 2))
		bus.Publish(events.OperationFinished("op-1", domain.OpTypeUpdate, domain.StatusSucceeded, time.Millisecond, nil))
	})

	printed := plainOut.String()
	if !strings.Contains(printed, "[2/2] start services") {
		t.Errorf("plain output lost the operation's step count:\n%s", printed)
	}
	if !strings.HasPrefix(printed, "update demo (2 steps)") {
		t.Errorf("plain output does not start with the operation it picks up:\n%s", printed)
	}
}

// A view stalled through a step that prints a great deal keeps a bounded
// queue: old output lines go, and every boundary, warning and outcome stays,
// with the newest lines and the newest progress (#496).
func TestTheQueueStaysBoundedThroughAFloodOfOutput(t *testing.T) {
	q := newQueue()
	q.push(events.OperationStarted("op-1", domain.OpTypeUpdate, "update demo", []string{"pull"}, false))
	q.push(events.StepStarted("op-1", "pull", "pull images", 0, 1))
	for i := range 20000 {
		q.push(events.StepOutput("", "", fmt.Sprintf("layer %d", i)))
		if i%100 == 0 {
			q.push(events.StepProgress("op-1", "pull", float64(i)/20000, ""))
		}
	}
	q.push(events.Message(events.LevelWarn, "a warning"))
	q.push(events.StepFinished("op-1", "pull", domain.StepSucceeded, time.Second, nil))
	q.push(events.OperationFinished("op-1", domain.OpTypeUpdate, domain.StatusSucceeded, time.Second, nil))

	q.mu.Lock()
	held := len(q.events)
	q.mu.Unlock()
	if held > 300 {
		t.Fatalf("the queue holds %d events", held)
	}

	q.close()
	var kinds []events.Kind
	var lastLine string
	var progress []float64
	for e, ok := q.pop(); ok; e, ok = q.pop() {
		kinds = append(kinds, e.Kind)
		switch e.Kind {
		case events.KindStepOutput:
			lastLine = e.Message
		case events.KindStepProgress:
			progress = append(progress, e.Progress)
		}
	}
	for _, want := range []events.Kind{events.KindOperationStarted, events.KindStepStarted,
		events.KindMessage, events.KindStepFinished, events.KindOperationFinished} {
		if !slices.Contains(kinds, want) {
			t.Errorf("%s was dropped", want)
		}
	}
	if kinds[0] != events.KindOperationStarted || kinds[len(kinds)-1] != events.KindOperationFinished {
		t.Errorf("the operation's boundaries moved: first %s, last %s", kinds[0], kinds[len(kinds)-1])
	}
	if lastLine != "layer 19999" {
		t.Errorf("the newest line is %q", lastLine)
	}
	if len(progress) != 1 || progress[0] != float64(19900)/20000 {
		t.Errorf("progress readings %v, want the newest alone", progress)
	}
}
