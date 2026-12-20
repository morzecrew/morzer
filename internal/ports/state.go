package ports

import (
	"context"

	"github.com/morzecrew/morzer/internal/domain"
)

// StateStore persists everything the manager knows between invocations: the
// installation, which release is current, and the operation journal.
//
// Every write is atomic (temp, fsync, rename, fsync of the directory). A
// crash must never leave a half-written state file, because the next command
// would then refuse to run against state it cannot parse.
type StateStore interface {
	LoadInstallation(ctx context.Context) (domain.Installation, error)
	SaveInstallation(ctx context.Context, i domain.Installation) error

	// InstallationExists reports whether state has been initialised. `init`
	// checks it to refuse overwriting; every other command checks it to
	// produce a useful error instead of a parse failure.
	InstallationExists(ctx context.Context) (bool, error)

	CurrentRelease(ctx context.Context) (domain.ReleaseRecord, error)
	PreviousRelease(ctx context.Context) (domain.ReleaseRecord, error)

	// SetCurrentRelease promotes r to current and demotes the existing
	// current to previous, in that order and atomically enough that a
	// crash leaves one of the two consistent states, never a third.
	SetCurrentRelease(ctx context.Context, r domain.ReleaseRecord) error

	// ClearCurrentRelease forgets the current release, which is what undoing
	// the first one an installation staged means. Previous is left as it is.
	ClearCurrentRelease(ctx context.Context) error

	// UpdateCandidate reads what a followed channel last pointed at, or the
	// zero value when nothing is being followed. A missing record is a
	// normal state, not an error.
	UpdateCandidate(ctx context.Context) (domain.UpdateCandidate, error)

	// SetUpdateCandidate records a poll's outcome -- staged or refused.
	// Refusals are recorded too, so the next poll does not re-fetch a
	// bundle it has already decided against.
	SetUpdateCandidate(ctx context.Context, c domain.UpdateCandidate) error

	// ClearUpdateCandidate forgets it, which is what installing it means.
	ClearUpdateCandidate(ctx context.Context) error

	// AppendOperation writes one journal record. Records are appended, not
	// updated: a running operation is written once at start and once at
	// each transition, and the last record for an ID wins.
	AppendOperation(ctx context.Context, rec domain.OperationRecord) error

	// Operations reads the journal newest-first.
	Operations(ctx context.Context, filter Filter) ([]domain.OperationRecord, error)

	// LastOperation returns the most recent record, or false when the
	// journal is empty.
	LastOperation(ctx context.Context) (domain.OperationRecord, bool, error)

	// UnfinishedOperations returns the records that hold the next operation
	// back (domain.OperationRecord.Unfinished), which is what --resume acts
	// on and what doctor reports.
	UnfinishedOperations(ctx context.Context) ([]domain.OperationRecord, error)
}

// Filter selects journal records.
type Filter struct {
	// Type limits to one operation type; empty means all.
	Type domain.OperationType

	// Status limits to one status; empty means all.
	Status domain.OperationStatus

	// ID selects a single operation.
	ID string

	// IDPrefix keeps the operations whose id starts with it, for shell
	// completion. With Archived, the archive is read only for the months an
	// id with that prefix can have been minted in, and not at all when the
	// prefix pins more than two: a key press is no reason to read a year of
	// facts runs (#720).
	IDPrefix string

	// Limit caps the number of records returned. Zero means no cap.
	Limit int

	// LastRun orders the records newest first by when each operation last
	// wrote to the journal, instead of by when it started. That is the
	// order operations last ran in, which a resume moves: it keeps the ID
	// and start time of its first run. For a check of what ran since an
	// operation began (#600), and for what reports the last operation:
	// status, the metrics export and the fleet row (#604).
	LastRun bool

	// Archived reads the operations a trim moved to the journal's archive
	// as well (#720), placed before every operation the journal holds. A
	// listing gives each without its steps, which only one operation's
	// view shows; with ID, that operation is given whole. Only when asked:
	// the archive grows with every facts run.
	Archived bool
}

// Locker provides the deployment lock. Two concurrent mutating operations on
// one installation is the race the whole design assumes away, so acquiring
// this is the first step of every mutating command.
type Locker interface {
	// Acquire takes the named lock. The returned function releases it and
	// must be called even on the error paths of the caller -- defer it.
	//
	// A held lock returns an error wrapping domain.ErrLocked carrying the
	// current owner, so the operator learns which operation is in the way
	// rather than "resource busy".
	Acquire(ctx context.Context, name string, opts LockOptions) (release func() error, err error)

	// Owner reports who holds the lock without attempting to take it --
	// what `status` and `doctor` use.
	//
	// When nobody does, the owner returned is the record a holder left
	// behind if that holder is provably gone -- killed before it could let
	// the lock go -- and zero otherwise.
	Owner(ctx context.Context, name string) (LockOwner, bool, error)
}

type LockOptions struct {
	// Wait blocks until the lock is free instead of failing immediately.
	Wait bool

	// Owner is recorded in the lock file so a blocked operator can see
	// what holds it.
	Owner LockOwner

	// Abandoned, when set, is given the record of the holder the lock was
	// taken over from, when that holder is provably gone: what it was
	// running is what it left unfinished (#574). Left alone otherwise.
	Abandoned *LockOwner
}

// LockOwner is the metadata written into the lock file.
type LockOwner struct {
	PID         int         `json:"pid"`
	OperationID string      `json:"operation_id"`
	Type        string      `json:"type"`
	StartedAt   domain.Time `json:"started_at"`
	Host        string      `json:"host,omitempty"`

	// PIDStart distinguishes the process that took the lock from whatever
	// now happens to wear its PID.
	//
	// A holder killed with SIGKILL releases its flock and leaves this record
	// behind; the kernel is then free to hand that PID to something else, and
	// a liveness probe answers "still running" about a process that has
	// nothing to do with this deployment. The kernel's own start time for the
	// PID settles it: recycled PIDs get a new one.
	//
	// Zero on a record written before this field existed, and on any platform
	// that cannot report it -- both fall back to the PID alone, which is the
	// behaviour that came before.
	PIDStart uint64 `json:"pid_start,omitempty"`

	// Resumes is the journal record a resume continues: it keeps that
	// record's id and locks under a new one, so without this a reader
	// outside the lock could not tell the record it runs from one of its
	// type a crash left running (#856). Empty for an operation that resumes
	// nothing.
	Resumes string `json:"resumes,omitempty"`
}
