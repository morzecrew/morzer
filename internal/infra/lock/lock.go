// Package lock implements the manager's named locks: the deployment lock, and
// the lock every write to the secret state takes.
//
// Two concurrent mutating operations on one installation is the race the whole
// design assumes away, so acquiring this is the first step of every mutating
// command. The lock is advisory flock(2) plus an owner record, because
// "resource busy" is a useless thing to tell an operator: they need to know
// which operation holds it and since when.
package lock

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// defaultPollInterval is how often a blocking acquisition retries. Operations
// run for minutes, so a half-second poll costs nothing and keeps cancellation
// responsive.
const defaultPollInterval = 500 * time.Millisecond

// Locker is the flock-backed implementation of ports.Locker.
type Locker struct {
	dir string

	// above is the directory above an installation's layout, if the lock
	// files are an installation's: the first lock on a machine creates it
	// and its parents listable, as a Mac's Docker Desktop user needs on the
	// way to a bind (RFC 0055 decision 16), before the layout's own at 0750.
	above string

	// pollInterval is the gap between attempts while waiting. A test that
	// has to observe a waiter actually waiting would otherwise pay the
	// production interval in real seconds on every run.
	pollInterval time.Duration
}

// New returns a Locker storing lock files in dir.
func New(dir string) *Locker {
	return &Locker{dir: dir, pollInterval: defaultPollInterval}
}

// ForLayout returns a Locker storing lock files in the installation's LockDir.
func ForLayout(paths domain.Paths) *Locker {
	l := New(paths.LockDir())
	l.above = filepath.Dir(paths.VarDir)
	return l
}

// WithPollInterval overrides the wait poll interval. Tests use it to avoid
// real waits, as health.Waiter.WithInterval does.
func (l *Locker) WithPollInterval(d time.Duration) *Locker {
	l.pollInterval = d
	return l
}

var _ ports.Locker = (*Locker)(nil)

func (l *Locker) path(name string) string {
	return filepath.Join(l.dir, name+".lock")
}

// ownerPath is a sidecar rather than the lock file's own contents.
//
// Writing owner metadata into the flocked file itself would mean truncating a
// file another process may be reading, and would make the "who holds this"
// query require taking the very lock it is asking about.
func (l *Locker) ownerPath(name string) string {
	return filepath.Join(l.dir, name+".owner.json")
}

// Acquire takes the named lock, returning a release function that must be
// deferred by the caller.
func (l *Locker) Acquire(ctx context.Context, name string, opts ports.LockOptions) (func() error, error) {
	if l.above != "" {
		if err := atomicfs.MkdirListable(l.above); err != nil {
			return nil, err
		}
	}
	if err := atomicfs.MkdirAll(l.dir, 0o750); err != nil {
		return nil, err
	}

	fl, locked, err := l.tryAcquire(ctx, name, opts)
	if err != nil {
		return nil, err
	}
	if !locked {
		owner, found, _ := l.Owner(ctx, name)
		return nil, lockedError(name, owner, found)
	}

	// Read before it is overwritten: the record a killed holder left is the
	// only word on what it was running.
	if opts.Abandoned != nil {
		if prev, ok, _ := l.readOwner(name); ok && gone(prev) {
			*opts.Abandoned = prev
		}
	}

	// The owner record is best-effort: failing to write it must not fail an
	// operation that legitimately holds the lock. A missing record degrades
	// diagnostics, nothing more.
	l.writeOwner(name, opts.Owner)

	released := false
	return func() error {
		if released {
			return nil
		}
		released = true
		_ = os.Remove(l.ownerPath(name))
		if err := fl.Unlock(); err != nil {
			return domain.Internal(err, "cannot release the %s lock", name)
		}
		return nil
	}, nil
}

// fileLock is an exclusive advisory lock on a file, held for as long as the
// descriptor stays open.
//
// flock(2) directly rather than a library wrapping it: the whole of what this
// package needs is one non-blocking attempt, and the polling that makes waiting
// cancellable is written out below anyway.
type fileLock struct{ f *os.File }

// tryFlock takes the lock without waiting.
//
// A false with no error is somebody else holding it, which is the ordinary
// answer and not a failure. The file is created if absent and never removed:
// unlinking it would let a second process create a new inode and lock that
// instead, which is exclusion against nothing.
func tryFlock(path string) (*fileLock, bool, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o640)
	if err != nil {
		return nil, false, err
	}
	held, err := tryLockFile(f)
	if err != nil || !held {
		_ = f.Close()
		return nil, false, err
	}
	return &fileLock{f: f}, true, nil
}

// Directory takes an exclusive lock on a directory itself, without waiting,
// for the lock that must leave no file behind: the manager binary's
// directory, inside which `self-update` swaps the binary with a rename. A lock
// on the binary would be on the inode the rename replaces; the directory's
// survives it. A held lock is domain.ErrLocked.
//
// On Windows a directory handle cannot be locked, so a lock file inside the
// directory stands for it (RFC 0079 decision 12).
func Directory(dir string) (func() error, error) {
	f, err := openDirectoryLock(dir)
	if err != nil {
		return nil, domain.Internal(err, "cannot open %s to lock it", dir)
	}
	held, err := tryLockFile(f)
	if err != nil {
		_ = f.Close()
		return nil, domain.Internal(err, "cannot lock %s", dir)
	}
	if !held {
		_ = f.Close()
		return nil, domain.Locked("%s is locked by another process", dir)
	}
	return (&fileLock{f: f}).Unlock, nil
}

// Exclusive takes an exclusive lock on an open file, waiting for it, for the
// files that are their own lock: a journal its appends and its compression
// both take. It is released when the file is closed, or with Unlock.
func Exclusive(f *os.File) error { return lockFileWait(f) }

// OpenFile opens a file Exclusive is to lock, as os.OpenFile does. On Windows
// it shares delete, so the file can be replaced or removed while it is held,
// as on Unix, and it always has the read access LockFileEx needs, which an
// append-only handle lacks. Writes to one opened with O_APPEND still only
// append.
func OpenFile(path string, flag int, perm os.FileMode) (*os.File, error) {
	return openFile(path, flag, perm)
}

// Unlock releases the lock and closes the descriptor.
//
// The explicit LOCK_UN before the close is not redundant in the way it looks:
// a descriptor duplicated by a fork would keep the lock alive past this close,
// and an operation that has released its lock must not still hold it.
func (l *fileLock) Unlock() error {
	err := unlockFile(l.f)
	if cerr := l.f.Close(); err == nil {
		err = cerr
	}
	return err
}

// tryAcquire takes the lock, waiting only if asked to.
//
// Waiting polls rather than blocking in the kernel, which is what makes ctrl-c
// work at the prompt: a descriptor parked in a blocking flock(2) is not woken
// by a cancelled context.
func (l *Locker) tryAcquire(ctx context.Context, name string, opts ports.LockOptions) (*fileLock, bool, error) {
	path := l.path(name)
	// Cancellation is checked before the first attempt, not only in the poll
	// below.
	//
	// The lock being *free* is what makes the ordering matter. A waiter
	// blocked on a held lock reaches the select and is answered there, which
	// is why the other cancellation test passes either way; a first attempt
	// that succeeds returns a held lock, and a command the operator has
	// already interrupted would go on to mutate the installation.
	//
	// The waiting path only. A non-waiting acquisition never consulted the
	// context: it is one syscall that either succeeds or names the holder,
	// and there is nothing to interrupt.
	if opts.Wait && ctx.Err() != nil {
		return nil, false, domain.Interrupted("gave up waiting for the %s lock", name)
	}

	fl, locked, err := tryFlock(path)
	if err != nil {
		return nil, false, domain.Internal(err, "cannot acquire the %s lock", name)
	}
	if locked || !opts.Wait {
		return fl, locked, nil
	}

	interval := l.pollInterval
	if interval <= 0 {
		interval = defaultPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil, false, domain.Interrupted("gave up waiting for the %s lock", name)
		case <-ticker.C:
			fl, locked, err := tryFlock(path)
			if err != nil {
				return nil, false, domain.Internal(err, "cannot acquire the %s lock", name)
			}
			if locked {
				return fl, true, nil
			}
		}
	}
}

func lockedError(name string, owner ports.LockOwner, found bool) error {
	if !found {
		return domain.Locked("the %s lock is held by another process", name).
			WithHint("wait for the running operation to finish, or re-run with --wait")
	}
	held := ""
	if !owner.StartedAt.IsZero() {
		held = " (running for " + time.Since(owner.StartedAt.Time).Round(time.Second).String() + ")"
	}
	return domain.Locked("the %s lock is held by %s operation %s, pid %d%s",
		name, owner.Type, owner.OperationID, owner.PID, held).
		WithHint("wait for it to finish, or re-run with --wait. " +
			"If that process is gone, the lock is released automatically when it exits.")
}

func (l *Locker) writeOwner(name string, owner ports.LockOwner) {
	if owner.PID == 0 {
		owner.PID = os.Getpid()
	}
	if owner.PIDStart == 0 {
		owner.PIDStart = pidStart(owner.PID)
	}
	if owner.StartedAt.IsZero() {
		owner.StartedAt = domain.NewTime(time.Now())
	}
	if owner.Host == "" {
		if h, err := os.Hostname(); err == nil {
			owner.Host = h
		}
	}
	data, err := json.MarshalIndent(owner, "", "  ")
	if err != nil {
		return
	}
	_ = atomicfs.WriteFile(l.ownerPath(name), append(data, '\n'), 0o640)
}

// Owner reports who holds the lock without attempting to take it.
//
// Without attempting is load-bearing. This used to answer by taking the real
// lock and releasing it again, which makes a *reader* an acquirer: `status
// --watch` refreshes every two seconds, and a mutating command whose
// non-waiting acquisition landed in that window was told the deployment was
// busy by the thing that was only looking at it.
//
// So the answer comes from the sidecar plus the liveness of the process it
// names. That is a report rather than a decision -- exclusion is still the
// flock's job, and Acquire is the only thing that takes one -- which is what
// makes a heuristic acceptable here: a stale record whose PID has been reused
// shows the wrong operation in a status table, where taking the lock to find
// out shows a spurious failure on a command that should have run.
func (l *Locker) Owner(ctx context.Context, name string) (ports.LockOwner, bool, error) {
	owner, ok, err := l.readOwner(name)
	if !ok {
		// Not recorded -- held by a process that did not record itself,
		// or by nobody -- or not readable as a record.
		return ports.LockOwner{}, false, err
	}
	if !ownerAlive(owner) {
		// A process killed with SIGKILL releases its flock and leaves
		// the sidecar behind. Reporting that as held would send an
		// operator after a PID that no longer exists; what it was
		// running is returned when the record proves it gone.
		if gone(owner) {
			return owner, false, nil
		}
		return ports.LockOwner{}, false, nil
	}
	return owner, true, nil
}

// readOwner is the record the lock's last holder left, if one is there and
// reads. Only a file that is there and cannot be read is an error.
func (l *Locker) readOwner(name string) (ports.LockOwner, bool, error) {
	data, err := os.ReadFile(l.ownerPath(name))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ports.LockOwner{}, false, nil
		}
		return ports.LockOwner{}, false, domain.Internal(err, "cannot read lock owner for %s", name)
	}
	var owner ports.LockOwner
	if err := json.Unmarshal(data, &owner); err != nil {
		return ports.LockOwner{}, false, nil
	}
	return owner, true, nil
}

// gone reports whether the record proves its holder has exited: a PID it
// names that is no longer running, or that a later process now wears. A record
// naming no PID proves nothing, and ownerAlive's every doubt -- another host, a
// start time it cannot read -- counts as alive.
func gone(o ports.LockOwner) bool {
	return o.PID > 0 && !ownerAlive(o)
}

// ownerAlive reports whether the recorded holder could still be running.
//
// EPERM counts as alive: the process exists and belongs to another user, which
// is what a root-run operation looks like to an unprivileged `status`.
//
// A record naming another host is reported as held, because nothing here can
// check it. The layout is machine-local by design, so this only arises when
// /var/lib is on shared storage -- where a lock file is not doing what its
// owner thinks anyway, and the honest answer is the record itself.
func ownerAlive(o ports.LockOwner) bool {
	if o.PID <= 0 {
		return false
	}
	if host, err := os.Hostname(); err == nil && o.Host != "" && o.Host != host {
		return true
	}
	if !processAlive(o.PID) {
		return false
	}
	// Something answers to that PID. Whether it is the process that took the
	// lock is a different question, and the one that matters after a SIGKILL:
	// the flock is already gone, this record is not, and the kernel may have
	// handed the number to somebody else. A start time that does not match is
	// a different process wearing the same PID.
	//
	// Only decides when both sides are known. A record written before this
	// field existed, or a platform that cannot report the start time, falls
	// back to the PID alone.
	if o.PIDStart != 0 && startTimeContradicts(o.PIDStart, pidStart(o.PID)) {
		return false
	}
	return true
}

// startTimeContradicts reports whether the live start time *proves* the
// recorded holder is gone.
//
// Split from the call so the branch can be driven directly, which RFC 0029 §8
// requires of P1: when `pidStart` cannot answer, "cannot determine" has to
// mean "assume the holder is live". That is the direction the whole
// guard is asymmetric in -- a stale lock costs an operator a wait, a stolen one
// costs two deployments running against one installation -- and it is not
// reachable from a Linux test any other way, because provoking a `/proc` read
// that fails while `kill(pid, 0)` succeeds means racing a process exit.
//
// Contradiction needs *both* sides known. Either side zero is silence, and
// silence is not evidence.
func startTimeContradicts(recorded, live uint64) bool {
	return recorded != 0 && live != 0 && recorded != live
}
