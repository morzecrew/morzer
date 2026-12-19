package logging

import (
	"fmt"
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
	mu    sync.Mutex
	path  string
	f     *os.File
	size  int64
	retry int64 // the size at which a rotation is next tried
}

// OpenRotated opens the log at path for appending, rotating it first when it
// is past RotateLimit.
func OpenRotated(path string) (*Rotated, error) {
	r := &Rotated{path: path}
	if info, err := os.Stat(path); err == nil && info.Size() > RotateLimit {
		if err := rotate(path); err != nil {
			return nil, err
		}
	}
	if err := r.open(); err != nil {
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
	r.f, r.size, r.retry = f, info.Size(), RotateLimit
	return nil
}

// Write appends p, then rotates once the log is past RotateLimit. A rotation
// refused, as Windows refuses to rename a file a reader holds, leaves the log
// where it is and is tried again once it has grown another tenth of the limit,
// so a reader slows no write for long.
func (r *Rotated) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return 0, os.ErrClosed
	}
	n, err := r.f.Write(p)
	r.size += int64(n)
	if err != nil || r.size <= r.retry {
		return n, err
	}
	_ = r.f.Close()
	rotated := rotate(r.path)
	if err := r.open(); err != nil {
		r.f = nil
		return n, err
	}
	if rotated != nil {
		r.retry = r.size + RotateLimit/10
	}
	return n, nil
}

// Close closes the log.
func (r *Rotated) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}

// rotate moves path to .1 and each older one up; the oldest is dropped.
func rotate(path string) error {
	for n := RotateKept - 1; n >= 1; n-- {
		from := fmt.Sprintf("%s.%d", path, n)
		if _, err := os.Stat(from); err == nil {
			if err := atomicfs.Rename(from, fmt.Sprintf("%s.%d", path, n+1)); err != nil {
				return err
			}
		}
	}
	return atomicfs.Rename(path, path+".1")
}
