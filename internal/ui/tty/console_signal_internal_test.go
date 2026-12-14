package tty

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
		ctx, cancel := context.WithCancel(context.Background())
		var h atomic.Bool
		h.Store(handing)
		quit := make(chan struct{}, 1)
		done := make(chan struct{})
		cancel()
		endOnSignal(ctx, done, &h, func() { quit <- struct{}{} })
		close(done)
		require.Len(t, quit, map[bool]int{false: 1, true: 0}[handing], "handing over: %v", handing)
	}
}
