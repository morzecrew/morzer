package logging

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"

	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

// RotateLimit is the size past which a rotated log is moved aside to .1, and
// RotateKept how many of those are kept: a scheduled task's log on Windows
// (RFC 0079 p4#2), and a service's under the SCM runner (RFC 0074 p5#8).
const (
	RotateLimit = 10 << 20
	RotateKept  = 5
)

// Rotated is a log appended to that is moved to .1, each older one up to
// .RotateKept and the oldest dropped, once it is past RotateLimit: when it is
// opened, and as it is written, for a writer that never opens it again.
type Rotated struct {
	mu     sync.Mutex
	path   string
	f      *os.File
	size   int64
	retry  int64 // the size at which a rotation is next tried
	closed bool
}

// OpenRotated opens the log at path for appending, rotating it first when it
// is past RotateLimit. A rotation refused, as Windows refuses to rename a log
// a reader holds, leaves the log to be appended to and rotated later.
func OpenRotated(path string) (*Rotated, error) {
	r := &Rotated{path: path, retry: RotateLimit}
	if err := r.open(); err != nil {
		return nil, err
	}
	if err := r.roll(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Rotated) open() error {
	f, err := os.OpenFile(r.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600) //nolint:gosec // a log in a tree its caller checked
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	r.f, r.size = f, info.Size()
	return nil
}

// roll moves the log aside once it is past the size a rotation is next tried
// at, and opens a new one. A rotation refused leaves the log where it is, to
// be tried again once it has grown another tenth of the limit, so a reader
// slows no write for long.
func (r *Rotated) roll() error {
	if r.size <= r.retry {
		return nil
	}
	_ = r.f.Close()
	r.f = nil
	if err := rotate(r.path); err != nil {
		r.retry = r.size + RotateLimit/10
	} else {
		r.retry = RotateLimit
	}
	return r.open()
}

// Write appends p, then rotates once the log is past RotateLimit. A log that
// could not be opened again after a rotation is opened at the next write.
func (r *Rotated) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, os.ErrClosed
	}
	if r.f == nil {
		if err := r.open(); err != nil {
			return 0, err
		}
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	if err != nil {
		return n, err
	}
	return n, r.roll()
}

// Close closes the log.
func (r *Rotated) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}

// rotate moves path to .1 and each older one up; the oldest is dropped. The
// log moves first, to a name of its own, so a reader holding it refuses the
// rotation before anything kept has moved. The kept ones then move up only
// as far as the first missing one, so a rotation a reader of a kept log
// stopped halfway ages nothing twice when it is tried again; that one is put
// back.
//
// ponytail: a crash between the moves leaves the log at path.rotating, which
// the next rotation replaces.
func rotate(path string) error {
	staged := path + ".rotating"
	if err := atomicfs.Rename(path, staged); err != nil {
		return err
	}
	name := func(n int) string { return fmt.Sprintf("%s.%d", path, n) }
	gap := RotateKept
	for n := 1; n < RotateKept; n++ {
		if _, err := os.Stat(name(n)); errors.Is(err, fs.ErrNotExist) {
			gap = n
			break
		}
	}
	for n := gap - 1; n >= 1; n-- {
		if err := atomicfs.Rename(name(n), name(n+1)); err != nil {
			_ = atomicfs.Rename(staged, path)
			return err
		}
	}
	if err := atomicfs.Rename(staged, name(1)); err != nil {
		_ = atomicfs.Rename(staged, path)
		return err
	}
	return nil
}
