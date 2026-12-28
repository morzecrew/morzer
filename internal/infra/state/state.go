// Package state persists the manager's own knowledge: the installation, the
// current and previous release pointers, and the operation journal.
//
// Every file carries a schema_version and every write is atomic. The journal
// is append-only JSONL: a running operation writes a record at start and at
// each transition, and the last record for an ID wins. That shape survives a
// crash mid-write -- a truncated final line is discarded on read, and the
// previous complete record still describes a known position.
package state

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/coldlog"
	"github.com/morzecrew/morzer/internal/ports"
)

// maxJournalLine bounds a single record. A line longer than this is corrupt
// rather than large: records hold step summaries, not payloads.
const maxJournalLine = 1 << 20

// Store is the filesystem implementation of ports.StateStore.
type Store struct {
	paths domain.Paths

	// mu guards journal, the operation journal as far as it was last read.
	mu      sync.Mutex
	journal journalCache
}

func New(paths domain.Paths) *Store {
	return &Store{paths: paths}
}

var _ ports.StateStore = (*Store)(nil)

// installationEnvelope wraps the installation with the schema version, kept
// separate from the domain type so domain stays free of persistence concerns.
type installationEnvelope struct {
	SchemaVersion int                 `json:"schema_version"`
	Installation  domain.Installation `json:"installation"`
}

func (s *Store) InstallationExists(ctx context.Context) (bool, error) {
	return atomicfs.Exists(s.paths.InstallationState())
}

func (s *Store) LoadInstallation(ctx context.Context) (domain.Installation, error) {
	path := s.paths.InstallationState()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return domain.Installation{}, domain.InstallationError(domain.ErrInstallation,
				"no installation state at %s", path).
				WithHint("run `morzer init` to create an installation")
		}
		return domain.Installation{}, domain.InstallationError(err, "cannot read %s", path)
	}

	var env installationEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return domain.Installation{}, domain.InstallationError(err,
			"installation state at %s is not valid JSON", path).
			WithHint("restore it from a backup, or re-run `morzer init` against a clean directory")
	}

	inst := env.Installation
	if inst.SchemaVersion == 0 {
		inst.SchemaVersion = env.SchemaVersion
	}

	migrated, err := migrateInstallation(inst)
	if err != nil {
		return domain.Installation{}, err
	}
	if err := migrated.Validate(); err != nil {
		// What was wrong with it, and the remedy the inner error
		// carried. Without both, an installation written by a newer
		// manager reported "installation state at /var/lib/demo/... is
		// invalid" -- which reads as corruption, sends an operator to
		// look for a backup, and loses the one sentence that says the
		// file is fine and the binary is old.
		return domain.Installation{}, domain.InstallationError(err,
			"installation state at %s is invalid: %s", path, domain.AsError(err).Message).
			WithHintFrom(err)
	}
	return migrated, nil
}

func (s *Store) SaveInstallation(ctx context.Context, i domain.Installation) error {
	if i.SchemaVersion == 0 {
		i.SchemaVersion = domain.InstallationSchemaVersion
	}
	if err := i.Validate(); err != nil {
		return err
	}
	if err := s.checkModeUnchanged(ctx, i); err != nil {
		return err
	}
	env := installationEnvelope{SchemaVersion: i.SchemaVersion, Installation: i}
	data, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return domain.Internal(err, "cannot serialise installation state")
	}
	return atomicfs.WriteFile(s.paths.InstallationState(), append(data, '\n'), 0o640)
}

// checkModeUnchanged enforces that `mode` is fixed when an installation is
// created.
//
// Here rather than in a command, because the claim is about *every* surface: not
// `config set`, not `import`, not any command that writes installation state.
// One chokepoint is also the only version of this rule that a command added
// later cannot forget to honour.
//
// Both directions are refused, which took a correction to get right. The first
// draft allowed dev → production on the reasoning that only the reverse was
// dangerous. It is not: production → dev puts real data under relaxed rules
// immediately, and dev → production presents untrusted history as trustworthy --
// you find out at rollback time that `previous` was pruned and no pre-update
// backup was ever taken. The second is quieter and lands when it costs most.
//
// A machine with no installation yet is *creating* one, which is when the choice
// is made. That is why `init --mode dev` and `import --mode dev` work and
// nothing else does.
func (s *Store) checkModeUnchanged(ctx context.Context, next domain.Installation) error {
	// Absence is creation, and absence is asked about on its own terms
	// rather than inferred from a load failing. A state file that exists and
	// will not parse still says something about what this machine is, and
	// the caller is about to replace it with valid content -- so "it fails
	// at the next read" is not true of it: the next read succeeds and
	// reports whatever mode was written over it.
	exists, err := s.InstallationExists(ctx)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	current, err := s.LoadInstallation(ctx)
	if err != nil {
		return domain.InstallationError(err,
			"cannot confirm this installation's mode before writing").
			WithHint("mode is fixed when an installation is created, so the existing "+
				"state must be readable to know this is not a transition; repair %s, "+
				"or move it aside if you are rebuilding this machine from an export",
				s.paths.InstallationState())
	}
	if current.Mode == next.Mode {
		return nil
	}

	refusal := domain.ValidationError(nil,
		"mode is fixed when an installation is created: this one is %s",
		current.Mode.Describe())
	if next.Mode == domain.ModeDev {
		return refusal.WithHint("a production machine cannot be demoted to a sandbox; " +
			"its data would immediately be under relaxed rules")
	}
	return refusal.WithHint("a sandbox cannot be promoted to production -- its history is " +
		"not trustworthy, and you would find that out at rollback time. " +
		"Promotion is backup, fresh `init`, restore")
}

// migrateInstallation runs forward-only state migrations.
//
// The spec's rule is that a new manager must work with an old installation,
// and an old manager must refuse a new one clearly. The second half is handled
// by Installation.Validate, which rejects a schema version from the future.
func migrateInstallation(i domain.Installation) (domain.Installation, error) {
	for i.SchemaVersion < domain.InstallationSchemaVersion {
		// Where the loop was before this guard: a case that does not
		// raise the version spins forever, because the condition it is
		// tested against never changes. Found by sabotage -- the
		// mutation that stopped `case 8` advancing did not fail a test,
		// it hung the run until the timeout killed it.
		//
		// The failure that matters is not the developer's test run. It
		// is that every load of installation state goes through here, so
		// a mistyped case number is a manager that stops responding on a
		// machine rather than one that says what is wrong. Refusing
		// costs one comparison and turns a hang into a sentence.
		before := i.SchemaVersion
		switch i.SchemaVersion {
		case 2:
			// 2 -> 3 added backup.targets. There is nothing to
			// convert: an installation written before targets
			// existed has none, and the zero value is the correct
			// reading of that. The bump is entirely for the other
			// direction -- an older manager must refuse a state
			// whose targets it would ignore, take a backup, report
			// success, and leave it on the machine the operator
			// configured a target to survive.
			//
			// TestASchemaTwoInstallationStillLoads pins this half.
			i.SchemaVersion = 3
		case 3:
			// 3 -> 4 added notify.targets. Nothing to convert, for the
			// same reason as 2 -> 3: an installation written before
			// notification existed has no targets, and the zero value
			// reads that correctly. The bump is entirely for the other
			// direction -- an older manager must refuse a state whose
			// targets it would ignore while reporting success to an
			// operator who arranged to be told about failures.
			//
			// One line, and the loop's default returns "no migration
			// path" without it, which would fail every schema-3
			// installation on disk. TestASchemaThreeInstallationStillLoads
			// pins it.
			i.SchemaVersion = 4
		case 4:
			// 4 -> 5 added `mode`. Nothing to convert: an installation
			// written before modes existed is a production machine, and
			// the absent value reads that correctly.
			//
			// The bump is for the write path rather than the read one,
			// which is what distinguishes it from the two above. An
			// older manager reading a dev sandbox would treat it as
			// production -- stricter, and therefore safe -- but `config
			// set` rewrites the whole state, unknown fields are dropped
			// on the way through, and the sandbox would silently stop
			// being one. Refusing a state file from the future is the
			// only thing that prevents it.
			i.SchemaVersion = 5
		case 5:
			// 5 -> 6 added `signing` and `attestation_salt`.
			// Nothing to convert, and -- the part worth reading --
			// nothing to *mint*.
			//
			// The tempting version of this migration generates the
			// signing key, so that every installation reaching
			// schema 6 can sign. It does not fit here and should
			// not be made to. This function is
			// `func(domain.Installation) (domain.Installation,
			// error)`: a pure value-to-value transform, called on
			// the load path. Minting needs a CSPRNG, a directory
			// that may not exist, and a file created at 0400 by a
			// write that must not half-happen. Threading a
			// filesystem in here to get them would make *loading
			// state* a thing that can write to disk, in every
			// future migration as well as this one.
			//
			// So a migrated installation is at schema 6 with an
			// empty signing block, which states the truth: this
			// machine has never had a signing key. It acquires one
			// the first time it needs to sign, from the idempotent
			// step that `init` also runs -- an installation
			// acquires a key when somebody asks for a signed
			// artifact, not on the upgrade that made keys
			// possible. RFC 0028 §5.6 and decision 9.
			//
			// The same applies to attestation_salt, which is
			// minted beside it.
			i.SchemaVersion = 6
		case 6:
			// 6 -> 7 added `policy.backup_schedule`. Nothing to
			// convert, and the absent value reads correctly: an
			// installation written before the field existed took
			// the supervisor's default schedule, and an empty
			// value still means exactly that.
			//
			// The bump is for the write path, like 5 and 6. An
			// older manager reading this state ignores the field
			// harmlessly -- it renders the default, which is what
			// it did before the field existed -- but `config set`
			// rewrites the whole document, unknown fields are
			// dropped on the way through, and one pass by an older
			// binary would silently move an operator's maintenance
			// window back to nightly. That is the exact defect this
			// field was added to fix, so shipping it without the
			// bump would leave a second way to reproduce it.
			i.SchemaVersion = 7
		case 7:
			// 7 -> 8 added `policy.skip_scheduled_backups`. Nothing
			// to convert, and the absent value reads correctly in
			// the only direction that is safe: a machine written
			// before the field existed had a backup timer, and
			// `false` is a machine with a backup timer.
			//
			// The write path is why the number moves, and this one
			// is the sharpest of the four bumps that were made for
			// it. An older manager does not merely ignore the
			// field -- it drops it on the next `config set` and
			// then *installs a backup timer* on a machine whose
			// operator declared it wanted none, having arranged
			// their backups at the storage layer instead. The
			// field's whole purpose is to be durable across the
			// reconciliations that would otherwise put the unit
			// back.
			i.SchemaVersion = 8
		case 8:
			// 8 -> 9 added `runtime` (RFC 0023 P2). Nothing to
			// convert, and nothing to fill in: a machine written
			// before the field existed ran the only runtime there
			// was, and `Installation.RuntimeName` reads an empty
			// value as exactly that.
			//
			// Deliberately not written here. Filling it in during
			// migration would be indistinguishable, ever after,
			// from a machine that was created against that runtime
			// on purpose -- and the difference is what lets a later
			// manager tell "predates the field" from "chose this",
			// which is the question a runtime transition would have
			// to ask.
			//
			// The bump is for the *read* path, which none of 5
			// through 8 were. An older manager meeting a state file
			// that names a runtime it has never heard of has one
			// adapter and would drive the installation with it --
			// operating the wrong substrate while reporting
			// success. Refusing the file is the only answer that
			// holds.
			i.SchemaVersion = 9
		case 9:
			// 9 -> 10 added `runtime_options` (RFC 0023 P2), and
			// leaving it nil is the whole of the migration.
			//
			// There is nothing here to fill it from: the options
			// live in a release manifest, and a migration runs on a
			// state file with no release in hand. Writing an empty
			// map would be worse than writing nothing, because
			// empty is a *claim* -- "this deployment was created
			// with no options declared" -- and the next release to
			// set one would be refused as a change from a baseline
			// nobody established. Nil says "created before the
			// field", which is true, and the first operation that
			// knows both the installation and the release it is
			// running records what it is actually running under.
			//
			// The read-path argument is schema 9's, one degree
			// sharper: an older manager ignoring these does not
			// lose a label, it deploys under a different namespace
			// and brings the product up against empty volumes.
			i.SchemaVersion = 10
		case 10:
			// 10 -> 11 added `update.schedule`. Nothing to convert:
			// an installation written before the field existed took
			// the supervisor's default tick, and an empty value
			// still means exactly that. The bump is for the write
			// path, as 6 -> 7 was for the backup timer's schedule.
			i.SchemaVersion = 11
		case 11:
			// 11 -> 12 added `update.randomized_delay` and
			// `policy.retain_pre_update_backups`. Nothing to convert:
			// absent, each takes the default it took before, the mode's
			// spread and three pre-update backups. The last is a change
			// of behaviour, from keeping every one, and it is the one
			// RFC 0001 decision 21 asks for. The bump is for the write
			// path, as 10 -> 11 was.
			i.SchemaVersion = 12
		case 12:
			// 12 -> 13 added the release record's
			// `signature_verified`. Nothing to convert, and nothing
			// in this file at all: the field lives in the release
			// record, absent there means no check was recorded, and a
			// record written before it truthfully recorded none. The
			// bump is for the write path, so an older manager refuses
			// this state rather than rewriting the record without it.
			i.SchemaVersion = 13
		case 13:
			// 13 -> 14 added `stopped` (RFC 0040). Nothing to
			// convert: an installation written before the field
			// existed was never stopped by morzer. The bump is for
			// the write path, so an older manager refuses a stopped
			// machine's state instead of dropping the record and
			// starting the product at boot.
			i.SchemaVersion = 14
		case 14:
			// 14 -> 15 added `policy.doctor_schedule` and
			// `policy.skip_scheduled_doctor` (RFC 0043). Nothing to
			// convert: absent means the default schedule, and a timer
			// whenever a notify target is configured. The bump is for
			// the write path, so an older manager refuses this state
			// rather than rewriting it without them.
			i.SchemaVersion = 15
		case 15:
			// 15 -> 16 added `policy.metrics_textfile` (RFC 0047).
			// Nothing to convert: absent means no export. The bump is
			// for the write path, so an older manager refuses this
			// state rather than dropping the directory and, with it,
			// the metrics timer.
			i.SchemaVersion = 16
		case 16:
			// 16 -> 17 added `policy.retain_attestations` (RFC 0049).
			// Nothing to convert: absent keeps every statement, as
			// before. The bump is for the write path, as every other
			// field's was.
			i.SchemaVersion = 17
		case 17:
			// 17 -> 18 replaced `profile` with `profiles` (RFC 0053
			// decision 2), the first migration that converts a value.
			// A profile becomes a one-element selection, a name with a
			// comma included: it keeps deploying what it deployed.
			if i.Profile != "" {
				i.Profiles = []string{i.Profile}
				i.Profile = ""
			}
			i.SchemaVersion = 18
		case 18:
			// 18 -> 19 added `sync` (RFC 0057). Nothing to convert:
			// absent follows no authority, as before.
			i.SchemaVersion = 19
		case 19:
			// 19 -> 20 added `sync.recipient` and the facts record (RFC
			// 0057 §5.10). Nothing to convert: absent publishes no facts.
			i.SchemaVersion = 20
		case 20:
			// 20 -> 21 added `pending` (RFC 0058). Nothing to convert:
			// absent holds no values for a staged release.
			i.SchemaVersion = 21
		case 21:
			// 21 -> 22 added `policy.allow_unencrypted_disk` (RFC 0055).
			// Nothing to convert: absent allows no unencrypted disk.
			i.SchemaVersion = 22
		case 22:
			// 22 -> 23 added `sources` (RFC 0038). Nothing to convert:
			// absent configures no credential.
			i.SchemaVersion = 23
		case 23:
			// 23 -> 24 added `backup.targets[].prefix_only` (RFC 0062).
			// Nothing to convert: absent reads the root, as before.
			i.SchemaVersion = 24
		case 24:
			// 24 -> 25 added proxies on a target and on sync (RFC
			// 0066) and `policy.fleet_schedule` (#470). Nothing to
			// convert: absent reaches the store directly and publishes
			// on the hour, as before.
			i.SchemaVersion = 25
		case 25:
			// 25 -> 26 added the sync hint (#482). Nothing to convert:
			// absent lists the target on every tick, as before.
			i.SchemaVersion = 26
		case 26:
			// 26 -> 27 added `sync.ref_seen` (RFC 0069), and the
			// intervals a document may set with their bounds and
			// record (RFC 0070). Nothing to convert: absent reads a
			// git target's ref on the next tick, and lets no document
			// set an interval.
			i.SchemaVersion = 27
		case 27:
			// 27 -> 28 added `sync.applied.fleet_schema` (#551).
			// Nothing to convert: absent writes the newest fleet row
			// schema, as before.
			i.SchemaVersion = 28
		case 28:
			// 28 -> 29 added `policy.retain_attestations_remote`
			// (RFC 0082). Nothing to convert: absent removes nothing
			// from a target, as before.
			i.SchemaVersion = 29
		case 29:
			// 29 -> 30 added `crypto` (RFC 0076 decision 5). Nothing
			// to convert: absent is every purpose in its lowest mode,
			// as before.
			i.SchemaVersion = 30
		case 30:
			// 30 -> 31 added `signing.pq_key` (RFC 0078 P3). Nothing
			// to convert: absent is a machine with no ML-DSA key, which
			// gets one by rotating (decision 45). It also added
			// `policy.retain_operations` (#719), absent keeping 1000,
			// and `policy.retain_operations_archive` (#720), absent
			// keeping the whole archive.
			i.SchemaVersion = 31
		case 31:
			// 31 -> 32 added `policy.fleet_heartbeat` (#723). Nothing
			// to convert: absent writes the row at every run, as
			// before.
			i.SchemaVersion = 32
		case 32:
			// 32 -> 33 added `sync.allow_manager` and `sync.manager`
			// (spec 0089). Nothing to convert: absent refuses a morzer a
			// document names, as it was refused before.
			i.SchemaVersion = 33
		// case 1: there is no 1 -> 2 path. Schema 1 predates any
		// released manager, so nothing on disk is at it.
		default:
			return i, domain.InstallationError(nil,
				"no migration path from installation schema %d to %d",
				i.SchemaVersion, domain.InstallationSchemaVersion)
		}
		if i.SchemaVersion <= before {
			return i, domain.Internal(nil,
				"installation schema migration from %d made no progress", before)
		}
	}
	return i, nil
}

func (s *Store) CurrentRelease(ctx context.Context) (domain.ReleaseRecord, error) {
	return s.readRelease(s.paths.CurrentReleaseFile())
}

func (s *Store) PreviousRelease(ctx context.Context) (domain.ReleaseRecord, error) {
	return s.readRelease(s.paths.PreviousReleaseFile())
}

func (s *Store) readRelease(path string) (domain.ReleaseRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// No release installed yet is a normal state, not an
			// error: `status` on a fresh install must still work.
			return domain.ReleaseRecord{}, nil
		}
		return domain.ReleaseRecord{}, domain.InstallationError(err, "cannot read %s", path)
	}
	var rec domain.ReleaseRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return domain.ReleaseRecord{}, domain.InstallationError(err,
			"release record at %s is not valid JSON", path)
	}
	return rec, nil
}

// SetCurrentRelease promotes r to current, demoting the existing current to
// previous.
//
// Ordering matters: previous is written first. A crash between the two writes
// then leaves previous duplicating current, which is harmless and
// self-correcting. Writing current first would leave a window where the
// release being replaced is recorded nowhere, and rollback would have nothing
// to return to.
func (s *Store) SetCurrentRelease(ctx context.Context, r domain.ReleaseRecord) error {
	if r.SchemaVersion == 0 {
		r.SchemaVersion = domain.InstallationSchemaVersion
	}

	current, err := s.CurrentRelease(ctx)
	if err != nil {
		return err
	}

	// Re-applying the same release must not clobber the previous pointer:
	// after `apply` runs twice, rollback should still reach the release
	// before this one, not this one.
	if !current.IsZero() && !current.Version.Equal(r.Version) {
		if err := s.writeRelease(s.paths.PreviousReleaseFile(), current); err != nil {
			return err
		}
	}
	return s.writeRelease(s.paths.CurrentReleaseFile(), r)
}

// UpdateCandidate reads what the channel last pointed at.
//
// A missing file is the ordinary state -- most machines follow no channel --
// and it is the only one read as "nothing is staged". A file that exists and
// cannot be read is not disposable in the way it first looks: `release prune`
// consults this record to decide that a release in the store is exempt, so
// answering "no candidate" for a corrupt one removes the bundle a poll fetched
// and then re-downloads it. Callers report the failure; they do not paper over
// it.
func (s *Store) UpdateCandidate(ctx context.Context) (domain.UpdateCandidate, error) {
	data, err := os.ReadFile(s.paths.UpdateCandidateFile())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return domain.UpdateCandidate{}, nil
		}
		return domain.UpdateCandidate{}, domain.InstallationError(err,
			"cannot read %s", s.paths.UpdateCandidateFile())
	}

	var rec domain.UpdateCandidate
	if err := json.Unmarshal(data, &rec); err != nil {
		return domain.UpdateCandidate{}, domain.InstallationError(err,
			"the update candidate at %s is not valid JSON",
			s.paths.UpdateCandidateFile())
	}
	return rec, nil
}

func (s *Store) SetUpdateCandidate(ctx context.Context, c domain.UpdateCandidate) error {
	if c.SchemaVersion == 0 {
		c.SchemaVersion = domain.UpdateCandidateSchemaVersion
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return domain.Internal(err, "cannot serialise the update candidate")
	}
	return atomicfs.WriteFile(s.paths.UpdateCandidateFile(), append(data, '\n'), 0o640)
}

// ClearCurrentRelease forgets the current release, leaving previous as it is.
func (s *Store) ClearCurrentRelease(ctx context.Context) error {
	if err := os.Remove(s.paths.CurrentReleaseFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return domain.InstallationError(err, "cannot remove %s", s.paths.CurrentReleaseFile())
	}
	return nil
}

// ClearUpdateCandidate forgets the candidate, which is what applying it means.
func (s *Store) ClearUpdateCandidate(ctx context.Context) error {
	if err := os.Remove(s.paths.UpdateCandidateFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return domain.InstallationError(err, "cannot remove %s",
			s.paths.UpdateCandidateFile())
	}
	return nil
}

func (s *Store) writeRelease(path string, r domain.ReleaseRecord) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return domain.Internal(err, "cannot serialise release record")
	}
	return atomicfs.WriteFile(path, append(data, '\n'), 0o640)
}

// AppendOperation writes one journal record.
//
// The append is a plain O_APPEND write rather than an atomic replace: JSONL
// exists precisely so that adding a record does not require rewriting the
// file. It holds the journal's lock, which a trim takes too (#719): `exec`
// appends without the deployment lock, and an append to the file a trim has
// just read would be lost with it.
func (s *Store) AppendOperation(ctx context.Context, rec domain.OperationRecord) error {
	if rec.SchemaVersion == 0 {
		rec.SchemaVersion = domain.OperationSchemaVersion
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return domain.Internal(err, "cannot serialise operation record")
	}
	if len(data) > maxJournalLine {
		// Truncate the step list rather than dropping the record: a
		// journal entry that says "this happened, details elided" is
		// far more useful than a missing one.
		rec.Steps = nil
		rec.Flags = map[string]string{"truncated": "step details exceeded the journal line limit"}
		data, err = json.Marshal(rec)
		if err != nil {
			return domain.Internal(err, "cannot serialise operation record")
		}
	}

	// The first record on a machine creates the directories above the
	// layout listable, as a Mac's Docker Desktop user needs on the way to a
	// bind (RFC 0055 decision 16), before the layout's own at 0750.
	if err := atomicfs.MkdirListable(filepath.Dir(s.paths.VarDir)); err != nil {
		return err
	}
	if err := atomicfs.MkdirAll(s.paths.ManagerDir(), 0o750); err != nil {
		return err
	}

	f, err := lockJournal(s.paths.JournalFile(), os.O_CREATE|os.O_WRONLY|os.O_APPEND)
	if err != nil {
		return domain.Internal(err, "cannot open the operation journal")
	}
	defer func() { _ = f.Close() }()

	if _, err := f.Write(append(data, '\n')); err != nil {
		return domain.Internal(err, "cannot append to the operation journal")
	}
	// The journal is the source of truth for --resume after a crash, so it
	// is worth an fsync on every record -- and of the directory holding it
	// plus that directory's own entry in the parent: a fsynced file whose
	// entry chain was lost to the same power cut is a journal that never
	// existed. Both unconditionally: creation cannot be observed from here
	// (lock acquisition creates the manager directory before the first
	// append ever runs), and an append interrupted between fsyncs must not
	// leave later appends believing the chain is already durable.
	if err := f.Sync(); err != nil {
		return domain.Internal(err, "cannot flush the operation journal")
	}
	atomicfs.SyncDir(s.paths.ManagerDir())
	atomicfs.SyncDir(filepath.Dir(s.paths.ManagerDir()))
	return nil
}

// Operations reads the journal newest-first, collapsing records so each
// operation ID appears once with its latest state.
func (s *Store) Operations(ctx context.Context, filter ports.Filter) ([]domain.OperationRecord, error) {
	records, last, err := s.readJournal()
	if err != nil {
		return nil, err
	}
	if filter.Archived {
		if records, last, err = s.withArchived(records, last, filter.ID, filter.IDPrefix); err != nil {
			return nil, err
		}
	}
	if filter.LastRun {
		// By each operation's last record instead of its first, which a
		// resume moves and the start time does not (#600).
		order := make([]int, len(records))
		for i := range order {
			order[i] = i
		}
		sort.Slice(order, func(i, j int) bool { return last[order[i]] < last[order[j]] })
		byLast := make([]domain.OperationRecord, len(records))
		for i, at := range order {
			byLast[i] = records[at]
		}
		records = byLast
	}

	out := records[:0]
	for _, rec := range records {
		if filter.ID != "" && rec.ID != filter.ID {
			continue
		}
		if !strings.HasPrefix(rec.ID, filter.IDPrefix) {
			continue
		}
		if filter.Type != "" && rec.Type != filter.Type {
			continue
		}
		if filter.Status != "" && rec.Status != filter.Status {
			continue
		}
		out = append(out, rec)
	}

	// Newest first, by start time, and within one second by when the
	// operation first reached the journal. Not by ID: an ID is minted before
	// the deployment lock is taken, so one minted first can run second. An
	// operation the engine runs writes its first record once it holds that
	// lock, so for those the journal's order is the order the lock was taken.
	// A record written whole after the fact, as `exec` and `self-update`
	// write theirs, takes its place from that write instead. readJournal
	// keeps each operation where its first record was, so reversed and then
	// sorted stably, the one that came later wins a tie.
	slices.Reverse(out)
	if !filter.LastRun {
		sort.SliceStable(out, func(i, j int) bool {
			return out[i].StartedAt.After(out[j].StartedAt.Time)
		})
	}

	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	// Filtered in place, so the space past the end holds the records left
	// out. A shorter result is copied, or it would keep them all reachable.
	if len(out) < len(records) {
		out = append(make([]domain.OperationRecord, 0, len(out)), out...)
	}
	for i := range out {
		out[i] = detached(out[i])
	}
	return out, nil
}

// withArchived adds to the journal's operations those of its archive it does
// not hold, before them all, as they left it first, each by the first record
// the archive holds of it (#720). With id, only that operation, looked for in
// the segment of the month the id was minted in, and given whole. With prefix,
// only the months an id with it can have been minted in, and none when it
// pins more than maxPrefixMonths.
func (s *Store) withArchived(records []domain.OperationRecord, last []int, id, prefix string) ([]domain.OperationRecord, []int, error) {
	hot := make(map[string]bool, len(records))
	for _, rec := range records {
		hot[rec.ID] = true
	}
	if id != "" && hot[id] {
		return records, last, nil
	}
	paths, err := coldlog.Segments(s.paths.JournalArchive())
	if err != nil {
		return nil, nil, domain.InstallationError(err, "cannot read the operation journal's archive")
	}
	if t, ok := mintedAt(id); ok {
		month := coldlog.Name(s.paths.JournalArchive(), t)
		paths = slices.DeleteFunc(paths, func(p string) bool { return p != month })
	}
	if prefix != "" {
		months, ok := mintedMonths(prefix)
		if !ok {
			return records, last, nil
		}
		names := make([]string, len(months))
		for k, m := range months {
			names[k] = coldlog.Name(s.paths.JournalArchive(), m)
		}
		paths = slices.DeleteFunc(paths, func(p string) bool { return !slices.Contains(names, p) })
	}
	var archived []domain.OperationRecord
	// Once each, by the first record that decodes: a trim stopped between
	// its archive and its rename may append one twice.
	seen := map[string]bool{}
	err = coldlog.Each(paths, func(line []byte) bool {
		at, ok := recordID(line)
		if !ok || hot[at] || seen[at] || (id != "" && at != id) || !strings.HasPrefix(at, prefix) {
			return true
		}
		rec, ok := decodeRecord(line)
		if !ok || rec.ID != at {
			return true
		}
		seen[at] = true
		if id == "" {
			rec.Steps = nil
		}
		archived = append(archived, rec)
		return id == ""
	})
	if err != nil {
		return nil, nil, domain.InstallationError(err, "cannot read the operation journal's archive")
	}
	if len(archived) == 0 {
		return records, last, nil
	}
	// Lines before the journal's first, in the order the archive holds them.
	at := make([]int, len(archived), len(archived)+len(last))
	for k := range at {
		at[k] = k - len(archived)
	}
	return append(archived, records...), append(at, last...), nil
}

// maxPrefixMonths is how many of the archive's months a prefix may pin and
// still be read for: two, which an id's first four characters after "op_"
// always pin, as they leave about twelve days of its time open.
const maxPrefixMonths = 2

// mintedMonths is the months, first days in UTC, an operation id starting with
// prefix can have been minted in, if there are at most maxPrefixMonths.
func mintedMonths(prefix string) ([]time.Time, bool) {
	rest, ok := strings.CutPrefix(prefix, "op_")
	if !ok || rest == "" {
		return nil, false
	}
	rest = rest[:min(len(rest), 10)] // a ULID's time is its first ten
	lo, errLo := ulid.ParseStrict(rest + strings.Repeat("0", 26-len(rest)))
	hi, errHi := ulid.ParseStrict(rest + strings.Repeat("Z", 10-len(rest)) + strings.Repeat("0", 16))
	if errLo != nil || errHi != nil {
		return nil, false
	}
	from, to := ulid.Time(lo.Time()).UTC(), ulid.Time(hi.Time()).UTC()
	var months []time.Time
	for m := time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, time.UTC); !m.After(to); m = m.AddDate(0, 1, 0) {
		if len(months) == maxPrefixMonths {
			return nil, false
		}
		months = append(months, m)
	}
	return months, true
}

// recordID is the operation a journal line is a record of.
func recordID(line []byte) (string, bool) {
	if id, ok := leadingID(line); ok {
		return id, true
	}
	rec, ok := decodeRecord(line)
	return rec.ID, ok && rec.ID != ""
}

// mintedAt is when the operation id was minted, if it is one this manager
// writes: "op_" and a ULID.
func mintedAt(id string) (time.Time, bool) {
	rest, ok := strings.CutPrefix(id, "op_")
	if !ok {
		return time.Time{}, false
	}
	u, err := ulid.ParseStrict(rest)
	if err != nil {
		return time.Time{}, false
	}
	return ulid.Time(u.Time()), true
}

func (s *Store) LastOperation(ctx context.Context) (domain.OperationRecord, bool, error) {
	recs, err := s.Operations(ctx, ports.Filter{Limit: 1})
	if err != nil || len(recs) == 0 {
		return domain.OperationRecord{}, false, err
	}
	return recs[0], true, nil
}

// UnfinishedOperations returns the records that hold the next operation back
// (OperationRecord.Unfinished). These are what --resume acts on and what
// doctor and status keep surfacing until cleared.
func (s *Store) UnfinishedOperations(ctx context.Context) ([]domain.OperationRecord, error) {
	all, err := s.Operations(ctx, ports.Filter{})
	if err != nil {
		return nil, err
	}
	var out []domain.OperationRecord
	for _, rec := range all {
		if rec.Unfinished() {
			out = append(out, rec)
		}
	}
	return out, nil
}

// readJournal parses the JSONL file into the latest record of each operation,
// in the order the operations first appear, tolerating a corrupt final line.
// last holds, for each, the line its latest record was read from.
//
// A crash during the last append leaves a partial line. Discarding it is
// correct: the operation it described is, by definition, one that did not
// finish, and the record before it still tells the resume logic where things
// stood.
//
// Reduced while reading, so the memory a read takes is bounded by the
// operations the journal names rather than by its lines. An operation writes
// about a dozen, one at each change of status, and the file is compacted only
// once it holds three lines an operation (#719); holding every line made each
// command cost more the longer the machine had run (#573). Each line is a whole record, so the latest one that
// parses is everything any reader is given.
//
// Decoding every line was the rest of that cost (#646), so a line is first
// told apart by the ID it starts with, and only the lines that decide what a
// reader is given are decoded. What was read is kept: a command that reads the
// journal again, as a task does before its lock and under it, reads only what
// was appended since. The slices returned are the caller's own.
func (s *Store) readJournal() (records []domain.OperationRecord, last []int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.Open(s.paths.JournalFile())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			s.journal = journalCache{}
			return nil, nil, nil
		}
		return nil, nil, domain.InstallationError(err, "cannot read the operation journal")
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, domain.InstallationError(err, "cannot read the operation journal")
	}

	c := &s.journal
	if !c.continues(f, info) {
		*c = journalCache{file: info, at: map[string]int{}}
	}
	trailing := c.reduce(f)

	records, last = slices.Clone(c.records), slices.Clone(c.last)
	// A final line with no newline is either torn or an append still being
	// written, so it is given to this read and not kept: the next read reads
	// it again, whole by then or still not a record.
	if rec, ok := decodeRecord(trailing); ok {
		if i, seen := c.at[rec.ID]; seen {
			records[i], last[i] = rec, c.lines+1
		} else {
			records, last = append(records, rec), append(last, c.lines+1)
		}
	}
	return records, last, nil
}

// journalCache is the journal reduced as far as off: the latest record of
// each operation, in the order the operations first appear, and the lines each
// first and latest record were read from.
type journalCache struct {
	file    os.FileInfo
	off     int64  // the bytes reduced, which end with a newline
	lastAt  int64  // where the last line reduced starts
	head    []byte // the first bytes of the file
	end     []byte // the last line reduced
	lines   int    // the lines reduced
	at      map[string]int
	records []domain.OperationRecord
	first   []int // where a trim places each operation (#719)
	last    []int
}

// continues reports whether f is the file c was reduced from with lines only
// added since. The journal is appended to and nothing else, but `remove` moves
// it aside, and an operation after that starts another. A file written anew
// where it was, as nothing in the manager does, is told apart by its first
// bytes and the last line read, which name operations. A line between them
// changed in place, the size kept, is not: the manager never writes the
// journal so, and `sed -i` writes a new file in its place, which is another.
func (c *journalCache) continues(f *os.File, info os.FileInfo) bool {
	if c.file == nil || !os.SameFile(c.file, info) || info.Size() < c.off {
		return false
	}
	head, end := make([]byte, len(c.head)), make([]byte, len(c.end))
	_, headErr := f.ReadAt(head, 0)
	_, endErr := f.ReadAt(end, c.lastAt)
	return headErr == nil && endErr == nil && bytes.Equal(head, c.head) && bytes.Equal(end, c.end)
}

// lineAt is where a line starts, its length without the newline, and which
// line of the file it is.
type lineAt struct {
	off  int64
	size int
	n    int
}

// placed is an operation a read found first, with where it goes.
type placed struct {
	id          string
	first, last int
	rec         domain.OperationRecord
}

// reduce reads f from c.off to its end, adding every line that ends with a
// newline to c, and returns the line after the last newline, if there is one.
//
// What each operation is given is what decoding every line would give it: the
// latest of its records that decodes, placed where the first one that decodes
// was. Both are found without decoding the lines between: a line is the
// operation's whose ID it starts with, as AppendOperation writes every record.
// An operation's first and latest lines are decoded; the few for whom either
// does not, a torn append or one another ran into, are read again with every
// line of theirs decoded (rescan). A line that starts some other way is
// decoded to find its ID.
//
// One line no manager writes is read otherwise than decoding every line
// would: one whose decoded ID is not the one it starts with names two, and is
// skipped.
func (c *journalCache) reduce(f *os.File) []byte {
	type ends struct{ first, latest lineAt }
	var (
		from   = c.off
		lines0 = c.lines
		ops    = map[string]*ends{}
		order  []string
		// By operation, its latest line if that was decoded to find its ID:
		// one record each, however many such lines a journal holds.
		decoded = map[string]lineRecord{}
	)
	trailing := c.scan(f, math.MaxInt64-c.off, func(line []byte, at lineAt) {
		id, ok := leadingID(line)
		if !ok {
			rec, decodes := decodeRecord(line)
			if !decodes {
				return
			}
			id, decoded[rec.ID] = rec.ID, lineRecord{n: at.n, rec: rec}
		} else if len(decoded) > 0 {
			delete(decoded, id)
		}
		if o, seen := ops[id]; seen {
			o.latest = at
		} else {
			ops[id] = &ends{first: at, latest: at}
			order = append(order, id)
		}
	})

	var (
		fresh []placed
		again = map[string]bool{}
		buf   []byte
	)
	for _, id := range order {
		o := ops[id]
		rec, ok := decodeLine(f, o.latest, id, decoded, &buf)
		if !ok {
			again[id] = true
			continue
		}
		if i, seen := c.at[id]; seen {
			c.records[i], c.last[i] = rec, o.latest.n
			continue
		}
		if o.first != o.latest {
			if _, ok := decodeLine(f, o.first, id, decoded, &buf); !ok {
				again[id] = true
				continue
			}
		}
		fresh = append(fresh, placed{id: id, first: o.first.n, last: o.latest.n, rec: rec})
	}
	if len(again) > 0 {
		fresh = append(fresh, c.rescan(f, from, lines0, again)...)
	}

	sort.Slice(fresh, func(i, j int) bool { return fresh[i].first < fresh[j].first })
	for _, p := range fresh {
		c.at[p.id] = len(c.records)
		c.records = append(c.records, p.rec)
		c.first = append(c.first, p.first)
		c.last = append(c.last, p.last)
	}
	return trailing
}

// rescan reads again what reduce read from off, decoding every line of the
// operations in ids, for those whose first or latest line does not decode:
// a torn append, or a line two appends ran into. It updates those c holds
// already and returns the others. It reads no further than reduce did, which
// ended at a newline, so a line appended since is left for the next read.
func (c *journalCache) rescan(f *os.File, off int64, lines int, ids map[string]bool) []placed {
	end := c.off
	c.off, c.lastAt, c.lines = off, off, lines
	found := map[string]*placed{}
	var order []string
	c.scan(f, end-off, func(line []byte, at lineAt) {
		if id, ok := leadingID(line); ok && !ids[id] {
			return
		}
		rec, ok := decodeRecord(line)
		if !ok || !ids[rec.ID] {
			return
		}
		if p, seen := found[rec.ID]; seen {
			p.rec, p.last = rec, at.n
			return
		}
		found[rec.ID] = &placed{id: rec.ID, first: at.n, last: at.n, rec: rec}
		order = append(order, rec.ID)
	})
	if c.off != end {
		// Cut short, by a read that failed or a journal cut back: the
		// operations reduce placed would be kept ahead of those this did
		// not reach, so the next read reads the journal anew.
		c.file = nil
	}
	var fresh []placed
	for _, id := range order {
		p := found[id]
		if i, seen := c.at[id]; seen {
			c.records[i], c.last[i] = p.rec, p.last
		} else {
			fresh = append(fresh, *p)
		}
	}
	return fresh
}

// scan calls fn with each line in the n bytes of f from c.off that ends with a
// newline, advancing c past it, and returns what follows the last newline. A
// line over maxJournalLine is skipped, its memory bounded, and scanning
// carries on.
//
// Read line by line rather than through a bufio.Scanner: a Scanner stops at
// the first line longer than its buffer, which would silently hide every
// record after one overlong or corrupt line -- including the crashed operation
// --resume exists to find.
func (c *journalCache) scan(f *os.File, n int64, fn func(line []byte, at lineAt)) []byte {
	var (
		r       = bufio.NewReaderSize(io.NewSectionReader(f, c.off, n), 64*1024)
		buf     []byte
		tooLong bool
		size    int // the line's bytes so far, kept or not
	)
	for {
		// The reader's own bytes, valid until the next read: a line is
		// gathered into buf only when it is longer than the reader's buffer.
		line, err := r.ReadSlice('\n')
		size += len(line)
		if gather := errors.Is(err, bufio.ErrBufferFull); gather || len(buf) > 0 || tooLong {
			if !tooLong {
				// Room for the newline, CRLF's two bytes included,
				// which the limit leaves out.
				if len(buf)+len(line) > maxJournalLine+2 {
					tooLong, buf = true, buf[:0]
				} else {
					buf = append(buf, line...)
				}
			}
			if gather {
				continue
			}
			line = buf
			tooLong = tooLong || withoutNewline(line) > maxJournalLine
		}
		if err != nil {
			// io.EOF, or a read failure: either way what was read is what
			// there is, the same tolerance as for an unreadable line.
			c.remember(f)
			if !errors.Is(err, io.EOF) {
				// Not the whole file, which a trim must not take it for
				// (#719), nor a read to continue from.
				c.file = nil
			}
			if tooLong {
				return nil
			}
			return bytes.Clone(line)
		}
		c.lines++
		if line := bytes.TrimSpace(line); len(line) > 0 && !tooLong {
			fn(line, lineAt{off: c.off, size: size - 1, n: c.lines})
		}
		c.lastAt = c.off
		c.off += int64(size)
		buf, tooLong, size = buf[:0], false, 0
	}
}

// withoutNewline is how long line is without the LF or CRLF it ends with, if
// it ends with one.
func withoutNewline(line []byte) int {
	n := len(line)
	if n > 0 && line[n-1] == '\n' {
		n--
		if n > 0 && line[n-1] == '\r' {
			n--
		}
	}
	return n
}

// remember keeps the bytes continues compares to tell lines appended from a
// file written anew: the first of the file, and the last line read.
func (c *journalCache) remember(f *os.File) {
	c.head = make([]byte, min(c.off, 128))
	c.end = make([]byte, min(c.off-c.lastAt, maxJournalLine+2))
	_, headErr := f.ReadAt(c.head, 0)
	_, endErr := f.ReadAt(c.end, c.lastAt)
	if headErr != nil || endErr != nil {
		c.file = nil
	}
}

// leadingID is the ID a line starts with, as json.Marshal writes a record:
// schema_version first and the ID after it. A line that starts otherwise, or
// whose ID holds an escape, gives none.
func leadingID(line []byte) (string, bool) {
	rest, ok := bytes.CutPrefix(line, []byte(`{"schema_version":`))
	if !ok {
		return "", false
	}
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	if rest, ok = bytes.CutPrefix(rest[digits:], []byte(`,"id":"`)); !ok || digits == 0 {
		return "", false
	}
	end := bytes.IndexByte(rest, '"')
	if end < 0 || bytes.IndexByte(rest[:end], '\\') >= 0 {
		return "", false
	}
	return string(rest[:end]), true
}

// lineRecord is a record and the line it was decoded from.
type lineRecord struct {
	n   int
	rec domain.OperationRecord
}

// decodeLine decodes the line at at as the record of the operation id,
// reading it again into buf, unless reduce decoded it already.
func decodeLine(f *os.File, at lineAt, id string, decoded map[string]lineRecord, buf *[]byte) (domain.OperationRecord, bool) {
	if d, ok := decoded[id]; ok && d.n == at.n {
		return d.rec, true
	}
	if cap(*buf) < at.size {
		*buf = make([]byte, at.size)
	}
	line := (*buf)[:at.size]
	if _, err := f.ReadAt(line, at.off); err != nil {
		return domain.OperationRecord{}, false
	}
	rec, ok := decodeRecord(line)
	return rec, ok && rec.ID == id
}

// decodeRecord decodes one line of the journal, which may not be a record.
// Unmarshal copies what it keeps, so line may be reused.
func decodeRecord(line []byte) (domain.OperationRecord, bool) {
	var rec domain.OperationRecord
	line = bytes.TrimSpace(line)
	if len(line) == 0 || len(line) > maxJournalLine {
		return rec, false
	}
	return rec, json.Unmarshal(line, &rec) == nil
}

// detached is rec with its own steps, flags and error, so a reader that
// changes them leaves what the store keeps as it read it.
func detached(rec domain.OperationRecord) domain.OperationRecord {
	rec.Steps = slices.Clone(rec.Steps)
	rec.Flags = maps.Clone(rec.Flags)
	if rec.Error != nil {
		e := *rec.Error
		rec.Error = &e
	}
	return rec
}
