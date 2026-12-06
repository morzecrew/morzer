package ops

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

// pruneStatements removes the oldest statements past retention.attestations
// (RFC 0049). It runs after a statement is filed and pushed, and nothing it
// does fails the operation (decision 5).
func pruneStatements(ctx context.Context, d *Deps, inst domain.Installation) {
	limit := inst.Policy.RetainAttestations
	// Below zero only by a hand edit that validation refuses; a slice bound
	// past the list would panic after the operation has run.
	if limit <= 0 {
		return
	}
	// The lock a statement is written and signed under, so no statement this
	// reads is still waiting for its signature.
	release, err := d.lockAttestations(ctx, "")
	if err != nil {
		d.warnf("cannot take the attestation lock, so no attestation is removed: %s", domain.AsError(err).Message)
		return
	}
	defer release()

	dir := d.Paths.AttestationsDir()
	local, err := localStatements(dir)
	if err != nil {
		d.warnf("cannot prune the attestations in %s: %s", dir, domain.AsError(err).Message)
		return
	}
	if len(local) <= limit {
		return
	}
	ordered := oldestFirst(local, d.Paths.AttestationOrderFile())
	keep, err := d.statementsToKeep(ctx, inst, ordered)
	if err != nil {
		d.warnf("cannot tell which attestations have left this machine, so none is removed: %s",
			domain.AsError(err).Message)
		return
	}

	// Oldest first, and only a prefix: a statement removed from between two
	// kept ones would read to `attest verify` as a release installed by
	// something that filed no statement (decision 4).
	removed := 0
	for _, s := range ordered[:len(ordered)-limit] {
		if keep[s.file] {
			break
		}
		if err := removeStatement(s.file); err != nil {
			d.warnf("cannot remove %s: %v", s.file, err)
			break
		}
		removed++
	}
	if removed > 0 && d.Bus != nil {
		d.Bus.Publish(events.Message(events.LevelInfo,
			"removed the %d oldest attestation(s) in %s: retention.attestations keeps %d", removed, dir, limit))
	}
}

// filedStatement is a statement on disk, read if it could be. Of what it
// says, it holds only the operation's id, start and outcome, which is what
// the index keeps: a caller needing more reads the file.
type filedStatement struct {
	file string
	stmt domain.Statement
	read bool
}

// oldestFirst orders statements as `attest verify` does, by when their
// operation started and then by id (newer). Not by name: an id is minted before
// the deployment lock, so a command that waited for the lock can start after
// one with a later id. A statement that cannot be read has no start, and sorts
// first in name order.
//
// A statement is read only when the index has no entry for it with the size
// and modification time it has now, so an operation reads the one it filed
// rather than every statement the machine keeps (#576). Stat before read: a
// statement that changes after the stat is read again next time. The ceiling
// is a statement changed in place keeping both, damage on the disk say, which
// keeps the place it was read with until it is the oldest.
func oldestFirst(local []string, index string) []filedStatement {
	known := readOrderIndex(index, len(local))
	next := make(map[string]orderEntry, len(local))
	out := make([]filedStatement, 0, len(local))
	for _, file := range local {
		info, err := os.Stat(file)
		if err != nil {
			out = append(out, readStatement(file))
			continue
		}
		name := filepath.Base(file)
		e, ok := known[name]
		if !ok || e.Size != info.Size() || e.ModTime != info.ModTime().UnixNano() {
			s := readStatement(file)
			e = orderEntry{Size: info.Size(), ModTime: info.ModTime().UnixNano(), Read: s.read,
				ID: s.stmt.Predicate.Operation.ID, Started: s.stmt.Predicate.Operation.Started,
				Outcome: s.stmt.Predicate.Operation.Outcome}
		}
		next[name] = e
		s := filedStatement{file: file, read: e.Read}
		s.stmt.Predicate.Operation = domain.AttestedOperation{ID: e.ID, Started: e.Started, Outcome: e.Outcome}
		out = append(out, s)
	}
	// Every prune reads at least the statement just filed, so it always
	// writes, and an entry for a statement gone goes with it.
	writeOrderIndex(index, next)
	slices.SortStableFunc(out, func(a, b filedStatement) int {
		switch {
		case a.read != b.read:
			if a.read {
				return 1
			}
			return -1
		case !a.read:
			return 0
		case newer(b.stmt, a.stmt):
			return -1
		case newer(a.stmt, b.stmt):
			return 1
		}
		return 0
	})
	return out
}

func readStatement(file string) filedStatement {
	s := filedStatement{file: file}
	if body, err := os.ReadFile(file); err == nil && json.Unmarshal(body, &s.stmt) == nil {
		s.read = true
	}
	return s
}

// orderEntry is what the prune read of one statement, and the size and
// modification time it had then.
type orderEntry struct {
	Size    int64       `json:"size"`
	ModTime int64       `json:"mtime_ns"`
	Read    bool        `json:"read"`
	ID      string      `json:"id,omitempty"`
	Started domain.Time `json:"started,omitzero"`
	Outcome string      `json:"outcome,omitempty"`
}

// maxOrderEntry bounds what the index may take per statement on disk. An
// entry is under 250 bytes.
const maxOrderEntry = 1024

// readOrderIndex is the index by statement name, or nothing when it is absent,
// past its bound or not JSON: every statement is then read, as before it
// existed.
func readOrderIndex(path string, statements int) map[string]orderEntry {
	body, err := readBoundedFile(path, int64(statements+1)*maxOrderEntry)
	if err != nil {
		return nil
	}
	var index map[string]orderEntry
	if json.Unmarshal(body, &index) != nil {
		return nil
	}
	return index
}

// writeOrderIndex replaces the index with the statements on disk now. Not
// written is not wrong: the next prune reads each statement again.
func writeOrderIndex(path string, index map[string]orderEntry) {
	if body, err := json.Marshal(index); err == nil {
		_ = atomicfs.WriteFile(path, body, 0o640)
	}
}

// statementsToKeep names what the prune must not remove: every statement a
// backup target is missing, all of them when a target cannot be listed, and the
// newest successful one, which `attest verify --against-live` compares the
// deployment with (decision 4).
func (d *Deps) statementsToKeep(
	ctx context.Context, inst domain.Installation, ordered []filedStatement,
) (map[string]bool, error) {
	keep := map[string]bool{}
	// The last that succeeded, in the order newestSucceeded uses.
	for i := len(ordered) - 1; i >= 0; i-- {
		if s := ordered[i]; s.read && s.stmt.Predicate.Operation.Outcome == string(domain.StatusSucceeded) {
			keep[s.file] = true
			break
		}
	}
	if !inst.Backup.HasTargets() {
		return keep, nil
	}
	if d.Objects == nil {
		// A build with no object store pushes nothing (attestationTargets),
		// and cannot tell what a target holds.
		return nil, domain.Internal(nil, "this build cannot read the backup targets")
	}
	state, err := d.attestationPushState(ctx, inst)
	if err != nil {
		return nil, err
	}
	for _, target := range state.Targets {
		if target.Error != "" {
			// Nothing can be known about what it holds.
			for _, s := range ordered {
				keep[s.file] = true
			}
			return keep, nil
		}
		for _, s := range ordered {
			if target.missing[filepath.Base(s.file)] {
				keep[s.file] = true
			}
		}
	}
	return keep, nil
}

// removeStatement removes the signature, then the statement, so an interrupted
// prune leaves an unsigned statement rather than a signature for nothing
// (decision 8).
func removeStatement(file string) error {
	for _, path := range []string{file + minisigExt, file} {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
