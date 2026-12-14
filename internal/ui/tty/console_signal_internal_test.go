package tty

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/ui/theme"
)

// lockedWriter is the console's output, read while the console draws.
type lockedWriter struct {
	mu sync.Mutex
	n  int
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.n += len(p)
	return len(p), nil
}

func (w *lockedWriter) written() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.n
}

// consoleEnded runs the console until ctx is cancelled by cancelAt, and says
// whether it returned within five seconds of that.
func consoleEnded(t *testing.T, cancelAt func(cancel context.CancelFunc, out *lockedWriter)) bool {
	t.Helper()
	in, keys := io.Pipe()
	t.Cleanup(func() { _ = keys.Close() })
	out := &lockedWriter{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ended := make(chan error, 1)
	start := func() {
		go func() {
			ended <- Console(ctx, ConsoleOptions{Output: out, Input: in, Theme: theme.New(false, true), Reads: fakeReads()})
		}()
	}
	cancelAt(func() { cancel() }, out)
	start()
	select {
	case err := <-ended:
		assert.NoError(t, err)
		return true
	case <-time.After(5 * time.Second):
		return false
	}
}

// A SIGTERM or SIGINT the root catches before the console has drawn, before
// Bubble Tea listens for its own, ends the console rather than being lost.
func TestASignalBeforeTheConsoleDrawsEndsIt(t *testing.T) {
	assert.True(t, consoleEnded(t, func(cancel context.CancelFunc, _ *lockedWriter) { cancel() }))
}

// One the root catches while the console runs ends it too.
func TestASignalWhileTheConsoleRunsEndsIt(t *testing.T) {
	assert.True(t, consoleEnded(t, func(cancel context.CancelFunc, out *lockedWriter) {
		go func() {
			deadline := time.Now().Add(3 * time.Second)
			for out.written() == 0 && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			cancel()
		}()
	}))
}

// While a command has the terminal, the root's cancellation is the
// operator's Ctrl+C, which the command owns: the console stays.
func TestASignalWhileACommandHasTheTerminalLeavesTheConsole(t *testing.T) {
	for _, handing := range []bool{false, true} {
		m := newTestConsole(t, 140, 30, nil)
		ctx, cancel := context.WithCancel(context.Background())
		m.root = ctx
		m.handing.Store(handing)
		quit := make(chan struct{}, 1)
		done := make(chan struct{})
		cancel()
		endOnSignal(ctx, done, m.commandOwnsSignal, func() { quit <- struct{}{} })
		close(done)
		require.Len(t, quit, map[bool]int{false: 1, true: 0}[handing], "handing over: %v", handing)
	}
}

// A Ctrl+C during a hand-over is the command's even when the console has
// the terminal back before the watcher looks.
func TestACommandsCtrlCLeavesTheConsoleWhenTheWatcherIsLate(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	ctx, cancel := context.WithCancel(context.Background())
	m.root = ctx
	m.handing.Store(true)
	cancel()
	m.Update(handedBackMsg{label: "update", err: errors.New("interrupted")})
	quit := make(chan struct{}, 1)
	endOnSignal(ctx, make(chan struct{}), m.commandOwnsSignal, func() { quit <- struct{}{} })
	assert.Empty(t, quit)
}

// The watcher may fire before Bubble Tea runs, and Console's quit must still
// end it then: a Quit sent is waited for, where program.Quit is dropped.
func TestAQuitSentBeforeBubbleTeaRunsEndsIt(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	in, keys := io.Pipe()
	t.Cleanup(func() { _ = keys.Close() })
	program := tea.NewProgram(m, tea.WithOutput(&lockedWriter{}), tea.WithInput(in))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fired := make(chan struct{})
	go func() {
		endOnSignal(ctx, make(chan struct{}), m.commandOwnsSignal, func() { program.Send(tea.Quit()) })
		close(fired)
	}()
	time.Sleep(50 * time.Millisecond) // the watcher has fired, the program not yet run
	ended := make(chan struct{})
	go func() {
		_, _ = program.Run()
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the program ran on past a Quit sent before it started")
	}
	<-fired
}
