package domain

import "time"

// OperationType names a mutating command. It is part of the journal contract,
// so values are stable.
type OperationType string

const (
	OpTypeInit     OperationType = "init"
	OpTypeApply    OperationType = "apply"
	OpTypeUpdate   OperationType = "update"
	OpTypeRollback OperationType = "rollback"
	OpTypeBackup   OperationType = "backup"
	OpTypeRestore  OperationType = "restore"
	OpTypeSecret   OperationType = "secret"
	OpTypeConfig   OperationType = "config"
	OpTypeRelease  OperationType = "release"

	// OpTypeExec is a command an operator ran inside a running service.
	//
	// The one journalled operation that mutates nothing on its own: what it
	// records is that a human was inside the deployment and what they asked
	// it to do, which is the fact an incident review needs and the one
	// nothing else in the journal would carry.
	OpTypeExec OperationType = "exec"

	// OpTypeImport rebuilds a machine from an installation export. It is
	// its own type rather than a flavour of init because an incident review
	// needs to see, at a glance, that this machine's identity was assumed
	// rather than created.
	OpTypeImport OperationType = "import"

	// OpTypeTask is a command the release declares and an operator ran by
	// name (RFC 0035). Its own type rather than exec, because it runs under
	// the deployment lock as the vendor's statement of what the command is,
	// where exec is an operator's command the manager knows nothing about.
	OpTypeTask OperationType = "task"

	// OpTypeRemove takes an installation off the machine (RFC 0034). Its
	// record is the last one the installation's journal holds, and the
	// journal is renamed after it so a later `init` starts with none.
	OpTypeRemove OperationType = "remove"

	// OpTypeStop and OpTypeStart take the product down on purpose and bring
	// it back (RFC 0040). Their own types, because "down since the operator
	// said so" is what an incident review needs to tell from a crash.
	OpTypeStop  OperationType = "stop"
	OpTypeStart OperationType = "start"

	// OpTypeRestart re-creates named services from the installed release
	// (RFC 0050). Its own type, so a service bounced by hand is told apart
	// from one a change re-created.
	OpTypeRestart OperationType = "restart"

	// OpTypeRotateSigningKey replaces the machine's signing key (RFC 0028
	// P2). Its own type because an auditor reading the journal after a
	// suspected compromise needs to see when the key changed, and why
	// signatures before that point now verify as a predecessor's.
	OpTypeRotateSigningKey OperationType = "rotate-signing-key"

	// OpTypeManagerUpdate is `self-update` replacing the manager binary
	// (RFC 0046 decision 11). Written into every installation's journal,
	// though it changes none of them, because when the program that runs
	// an installation changed is what an incident review asks first.
	OpTypeManagerUpdate OperationType = "manager-update"

	// OpTypeSecretMigrate moves the secret state to hybrid post-quantum age
	// keys (RFC 0077 §5.5). Its own type, because it raises a floor nothing
	// routine lowers, and the journal is where an auditor reads when.
	OpTypeSecretMigrate OperationType = "secret-migrate"

	// OpTypeSecretMigrateFinish removes the old identity and secret state a
	// migration kept (RFC 0077 row 8), journaled apart from the move so
	// history tells when the old keys left the machine.
	OpTypeSecretMigrateFinish OperationType = "secret-migrate-finish"
)

// OperationStatus is the lifecycle of one operation.
//
// The distinction that matters: `failed` means the system is where it started,
// `compensated` means the engine successfully undid partial work, and
// `requires-manual-intervention` means it could not -- an operator must look.
// Collapsing these would hide exactly the case that needs a human.
type OperationStatus string

const (
	StatusRunning            OperationStatus = "running"
	StatusSucceeded          OperationStatus = "succeeded"
	StatusFailed             OperationStatus = "failed"
	StatusCompensated        OperationStatus = "compensated"
	StatusInterrupted        OperationStatus = "interrupted"
	StatusManualIntervention OperationStatus = "requires-manual-intervention"
)

// Terminal reports whether the status is final. A non-terminal record in the
// journal is what `--resume` looks for and what `doctor` flags.
//
// The finished states are enumerated rather than derived from "not running",
// so a status this build does not recognise -- a record written by a newer
// manager, a damaged line -- is not finished. Deriving it the other way made
// every unknown status silently complete and invisible.
func (s OperationStatus) Terminal() bool {
	switch s {
	case StatusSucceeded, StatusFailed, StatusCompensated,
		StatusInterrupted, StatusManualIntervention:
		return true
	default:
		return false
	}
}

// NeedsAttention reports whether the status should keep surfacing in `status`
// and `doctor` until an operator clears it explicitly.
//
// Fail-safe in the same direction, and by enumerating the negative: the states
// that do *not* need a human are listed, so an unrecognised one gets looked at.
// A record this manager cannot interpret is exactly the case a human should
// see, and `--clear-intervention` can acknowledge it.
func (s OperationStatus) NeedsAttention() bool {
	switch s {
	case StatusSucceeded, StatusFailed, StatusCompensated,
		StatusInterrupted, StatusRunning:
		return false
	default:
		return true
	}
}

// StepStatus is the per-step outcome.
type StepStatus string

const (
	StepPending     StepStatus = "pending"
	StepRunning     StepStatus = "running"
	StepPlanned     StepStatus = "planned" // A dry run listed it; it was never going to run
	StepSucceeded   StepStatus = "succeeded"
	StepSkipped     StepStatus = "skipped" // Check reported the postcondition already held
	StepFailed      StepStatus = "failed"
	StepCompensated StepStatus = "compensated"
	StepInterrupted StepStatus = "interrupted"
)

// OperationSchemaVersion versions the journal record shape.
const OperationSchemaVersion = 1

// OperationRecord is one line of the operation journal. It is the source of
// truth for --resume, status, and audit.
//
// It contains no secrets: redaction happens before writing, not at display
// time, because a journal that must be redacted on read is a journal that
// leaks the moment someone cats it.
type OperationRecord struct {
	SchemaVersion int             `json:"schema_version"`
	ID            string          `json:"id"`
	Type          OperationType   `json:"type"`
	Status        OperationStatus `json:"status"`

	From Version `json:"from,omitempty"`
	To   Version `json:"to,omitempty"`

	StartedAt  Time `json:"started_at"`
	FinishedAt Time `json:"finished_at,omitempty"`

	Steps []StepRecord `json:"steps,omitempty"`

	ManagerVersion string `json:"manager_version"`
	InstallationID string `json:"installation_id,omitempty"`
	DryRun         bool   `json:"dry_run,omitempty"`

	// Flags records consequential choices the operator made, so an
	// incident review can see that e.g. --skip-backup was used.
	Flags map[string]string `json:"flags,omitempty"`

	Error *Error `json:"error,omitempty"`
}

// Duration is the wall-clock time the operation took, or time so far when it
// is still running.
//
// The clock read is the only one in this package, and it is confined to this
// wrapper so the arithmetic stays pure and testable: DurationAt is what a test
// -- or anything holding its own clock -- calls.
func (r OperationRecord) Duration() time.Duration {
	return r.DurationAt(time.Now().UTC())
}

// FinishedFactsRun reports whether r is a facts run (RFC 0057) that finished
// and needs nobody's attention: what retention.operations bounds, in the
// journal and among the statements (#719, #721).
func (r OperationRecord) FinishedFactsRun() bool {
	return r.Type == OpTypeTask && r.Flags["facts"] == "true" &&
		r.Status.Terminal() && !r.Status.NeedsAttention()
}

// PointOfNoReturn is the reason the first step that closed the way back gave
// for it, as the journal records it, or empty when no step did.
func (r OperationRecord) PointOfNoReturn() string {
	for _, s := range r.Steps {
		if s.NoReturn != "" {
			return s.NoReturn
		}
	}
	return ""
}

// Unfinished reports whether the record holds the next operation back until
// it is resumed or cleared: left running, needing a person, or interrupted
// past its point of no return. An interruption is otherwise final, but past
// that point it left what nothing may converge over, a restore's half-written
// data or a return's pointer not yet moved, as surely as a crash does (#810).
// One stopped before the point left nothing a converge cannot run over.
func (r OperationRecord) Unfinished() bool {
	return !r.Status.Terminal() || r.Status.NeedsAttention() ||
		r.Status == StatusInterrupted && r.PointOfNoReturn() != ""
}

// DurationAt is Duration as of a given instant. A record that has finished
// ignores it: the answer is a property of the record, not of when it is asked.
func (r OperationRecord) DurationAt(now time.Time) time.Duration {
	if r.StartedAt.IsZero() {
		return 0
	}
	end := r.FinishedAt.Time
	if end.IsZero() {
		end = now
	}
	// A clock stepped back mid-operation ends it before it began; that is
	// no measurement, and a negative one reads as nonsense in every view.
	return max(end.Sub(r.StartedAt.Time), 0)
}

// FirstIncompleteStep returns the index of the step --resume should continue
// from, and whether resuming is possible at all.
//
// The whole list is validated, not only the prefix before the resume point: a
// status this build does not recognise, or a step compensation already
// unwound, poisons the record wherever it sits, because the journal was
// written by a run this manager cannot fully interpret. What happens to the
// steps *before* the returned index is the engine's decision, not this
// record's -- completed idempotent steps re-run to rebuild in-memory step
// state, completed non-idempotent ones keep their journaled credit.
func (r OperationRecord) FirstIncompleteStep() (idx int, resumable bool) {
	idx, resumable = len(r.Steps), false
	for i, s := range r.Steps {
		switch s.Status {
		case StepSucceeded, StepSkipped:
			// Completed; keep scanning.
		case StepPending, StepRunning, StepFailed, StepInterrupted:
			if !resumable {
				idx, resumable = i, true
			}
		case StepCompensated:
			// Compensation already undid work in this record;
			// resuming would race its own cleanup.
			return i, false
		case StepPlanned:
			// A dry run's steps. Unreachable through the journal --
			// the engine returns from plan() before journaling, so
			// no record on disk can carry this -- and refused here
			// anyway, because a plan describes work that was never
			// started and resuming it would run every step while
			// claiming to continue something. Written as its own
			// case rather than left to the default below: that
			// branch means "a status this build does not
			// recognise", and this is one it defines.
			return i, false
		default:
			// A status this build does not recognise: a journal
			// written by a newer manager, or a record that only
			// partially unmarshalled. Refusing is the safe reading --
			// skipping it would treat unknown work as complete.
			return i, false
		}
	}
	return idx, resumable
}

// StepRecord is the journaled state of one step.
type StepRecord struct {
	ID         string     `json:"id"`
	Status     StepStatus `json:"status"`
	DurationMS int64      `json:"duration_ms"`
	Idempotent bool       `json:"idempotent,omitempty"`
	// Restartable is the journaling manager's word that the step may be
	// started again when it did not finish (RFC 0051 decision 5).
	Restartable bool   `json:"restartable,omitempty"`
	Message     string `json:"message,omitempty"`
	Error       string `json:"error,omitempty"`
	// NoReturn is the reason this step closed the way back, as it gave it
	// to the engine's PassPointOfNoReturn. Journaled so a resumed run
	// starts behind the same point: the step that set it may run again
	// and find nothing to say, and the process that knew is gone (#805).
	NoReturn string `json:"no_return,omitempty"`
}

// StartsAgain reports whether a resume may start this step, as far as the
// journal can say: it never started, or the manager that ran it called it safe
// to run again. The engine asks the running code the same question.
func (s StepRecord) StartsAgain() bool {
	return s.Status == StepPending || s.Idempotent || s.Restartable
}
