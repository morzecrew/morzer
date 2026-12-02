package tty

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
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
	if !fallback.has(events.KindOperationStarted, "run task facts") ||
		!fallback.has(events.KindMessage, "the previous facts stay") ||
		!fallback.has(events.KindOperationFinished, "") {
		t.Errorf("what the view did not draw was not handed on: %+v", fallback.events)
	}
}
