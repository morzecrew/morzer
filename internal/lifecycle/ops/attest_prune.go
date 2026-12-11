package ops

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// pruneStatements removes the oldest statements past retention.attestations
// on this machine (RFC 0049), and past retention.attestations_remote on each
// backup target (RFC 0082), from one reading of the targets. It runs after a
// statement is filed and pushed, and nothing it does fails the operation
// (RFC 0049 decision 5, RFC 0025 decision 6).
func pruneStatements(ctx context.Context, d *Deps, inst domain.Installation) {
	limit, bound := inst.Policy.RetainAttestations, inst.Policy.RetainAttestationsRemote
	// Below zero only by a hand edit that validation refuses; a slice bound
	// past the list would panic after the operation has run.
	remote := bound > 0 && inst.Backup.HasTargets()
	if limit <= 0 && !remote {
		return
	}
	state, stamps := pruneLocal(ctx, d, inst, limit, remote)
	// Past the lock: the keys were chosen under it, and are older than the
	// window, which a statement filed since only moves newer. Each delete
	// request takes it again, so another operation waits one request, not
	// the whole prune (#701), and none removes a key of a statement a
	// resumed operation has filed again since (#710).
	for _, target := range state.Targets {
		pruneTarget(ctx, d, target, state.prefix, bound, stamps)
	}
}

// pruneLocal reads the targets and removes this machine's statements past
// limit, under the attestations lock, and returns the reading the remote
// prune acts on, none when it could not be taken, with the file at each chosen
// statement's name as it stood then.
func pruneLocal(
	ctx context.Context, d *Deps, inst domain.Installation, limit int, remote bool,
) (AttestPushReport, map[string]os.FileInfo) {
	// The lock a statement is written and signed under, so no statement this
	// reads is still waiting for its signature.
	release, err := d.lockAttestations(ctx, "")
	if err != nil {
		d.warnf("cannot take the attestation lock, so no attestation is removed: %s", domain.AsError(err).Message)
		return AttestPushReport{}, nil
	}
	defer release()

	dir := d.Paths.AttestationsDir()
	local, err := localStatements(dir)
	if err != nil {
		d.warnf("cannot prune the attestations in %s: %s", dir, domain.AsError(err).Message)
		return AttestPushReport{}, nil
	}
	due := limit > 0 && len(local) > limit
	if !due && !remote {
		return AttestPushReport{}, nil
	}
	ordered := oldestFirst(local, d.Paths.AttestationOrderFile(), true)
	state, keep, err := d.statementsToKeep(ctx, inst, ordered)
	if err != nil {
		d.warnf("cannot tell which attestations have left this machine, so none is removed: %s",
			domain.AsError(err).Message)
		return AttestPushReport{}, nil
	}
	if !due {
		return state, stampChosen(dir, state)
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
	return state, stampChosen(dir, state)
}

// stampChosen notes the file at the name of each statement a target's prune
// chose, after the local prune and under the lock every statement is filed
// under, so one filed again before its keys are removed is told apart (#710).
func stampChosen(dir string, state AttestPushReport) map[string]os.FileInfo {
	stamps := map[string]os.FileInfo{}
	for _, t := range state.Targets {
		for _, keys := range t.prune {
			name := chosenName(keys)
			stamps[name], _ = os.Stat(filepath.Join(dir, name))
		}
	}
	return stamps
}

// chosenName is the statement a target's keys belong to.
func chosenName(keys []string) string {
	name, _ := statementName(path.Base(keys[0]))
	return name
}

// filedAgain reports whether the file at a chosen statement's name is not the
// one stamped when its keys were chosen: only a resumed operation files a
// statement again under its first name, and pushes it after.
func filedAgain(dir string, stamps map[string]os.FileInfo, keys []string) bool {
	name := chosenName(keys)
	was := stamps[name]
	now, _ := os.Stat(filepath.Join(dir, name))
	if was == nil || now == nil {
		return (was == nil) != (now == nil)
	}
	return !os.SameFile(was, now) || !was.ModTime().Equal(now.ModTime()) || was.Size() != now.Size()
}

// maxDeleteBatch is how many statements one delete request covers: S3's
// DeleteObjects takes 1,000 keys, and a request holds one key of each.
const maxDeleteBatch = 1000

// pruneTarget removes from one target the statements past its window, oldest
// first and each statement's companions before it, and only keys its listing
// held (RFC 0082 decisions 2, 10 and 11). The store removes the keys of one
// request in no order, so a request holds one key of each statement in a
// batch, in that statement's removal order (#701). Each request is sent under
// the attestations lock, after dropping every statement filed again since its
// keys were chosen, whose keys the resume that filed it pushes after (#710).
// The first request that fails ends this target's prune for the run with one
// warning, and the next operation starts again from the oldest (decision 12).
// A target whose listing failed has nothing to prune.
//
// shortcut: a store with no batch delete holds the lock for up to 1,000 single
// deletes a request; send it smaller requests if a slow SFTP or GCS target
// makes other operations give up waiting for the lock.
func pruneTarget(
	ctx context.Context, d *Deps, t AttestTargetStatus, prefix string, bound int, stamps map[string]os.FileInfo,
) {
	dir := d.Paths.AttestationsDir()
	removed := 0
	var failed error
	var key string
prune:
	for batch := range slices.Chunk(t.prune, maxDeleteBatch) {
		batch = slices.Clone(batch)
		longest := 0
		for _, statement := range batch {
			longest = max(longest, len(statement))
		}
		for i := range longest {
			release, err := d.lockAttestations(ctx, "")
			if err != nil {
				failed = err
				break prune
			}
			batch = slices.DeleteFunc(batch, func(keys []string) bool { return filedAgain(dir, stamps, keys) })
			var keys []string
			for _, statement := range batch {
				if i < len(statement) {
					keys = append(keys, statement[i])
				}
			}
			n := 0
			if len(keys) > 0 {
				n, err = d.Objects.DeleteObjects(ctx, t.ref, keys)
			}
			release()
			if err != nil {
				failed, key = err, keys[min(n, len(keys)-1)]
				break prune
			}
		}
		removed += len(batch)
	}
	if removed > 0 && d.Bus != nil {
		d.Bus.Publish(events.Message(events.LevelInfo,
			"removed the %d oldest attestation(s) from %s: retention.attestations_remote keeps %d",
			removed, t.URL, bound))
	}
	if failed == nil {
		return
	}
	// Only a refusal is the policy's: a store that could not be reached,
	// timed out or throttled would refuse nothing the next time. A key is set
	// only when the store failed, not the local lock.
	next := "the next operation starts again from the oldest"
	if key != "" && errors.Is(failed, fs.ErrPermission) {
		next = deleteHint(t.ref, prefix, key)
	}
	// The store's words are bounded: one may quote the key it refused,
	// and the oldest key may be one somebody planted.
	d.warnf("cannot remove attestations past retention.attestations_remote from %s: %s; %s",
		t.URL, domain.BoundedText(domain.AsError(failed).Message), next)
}

// deleteHint says what lets a target's credential remove key, by the layout it
// is in, or how to stop asking (RFC 0082 decision 12, as built). On a target
// not marked prefix-only an installation's flat statements are its oldest and
// go first, so delete on the prefix alone does not cure a refusal there.
func deleteHint(target ports.TargetRef, prefix, key string) string {
	if strings.HasPrefix(key, prefix+"/") {
		return "let its credential delete under " + policyLine(target, prefix) +
			", or unset retention.attestations_remote"
	}
	return "let its credential delete directly below " + policyLine(target, domain.AttestationsPrefix) +
		"/, or, once its old-layout backups have aged out, remove the target and add it again with " +
		"--prefix-only; or unset retention.attestations_remote"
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
//
// The index is rewritten only when write is set, by a caller holding the
// attestations lock: `doctor` and a dry run order without writing it (RFC 0082
// decision 17, as built).
func oldestFirst(local []string, index string, write bool) []filedStatement {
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
	if write {
		writeOrderIndex(index, next)
	}
	slices.SortStableFunc(out, olderFirst)
	return out
}

// olderFirst compares two statements by when their operation started and then
// by id. One that cannot be read or placed has no start, and sorts first.
func olderFirst(a, b filedStatement) int {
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
}

// succeeded reports whether s is a statement of an operation that succeeded.
func succeeded(s filedStatement) bool {
	return s.read && s.stmt.Predicate.Operation.Outcome == string(domain.StatusSucceeded)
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

// statementsToKeep names what the local prune must not remove: every statement
// a backup target is missing, which with retention.attestations_remote set is
// one inside its window (RFC 0082 decision 8), all of them when a target cannot
// be listed, and the newest successful one, which `attest verify
// --against-live` compares the deployment with (decision 4). It returns the
// reading of the targets it judged from, which the remote prune acts on.
func (d *Deps) statementsToKeep(
	ctx context.Context, inst domain.Installation, ordered []filedStatement,
) (AttestPushReport, map[string]bool, error) {
	keep := map[string]bool{}
	// The last that succeeded, in the order newestSucceeded uses.
	for i := len(ordered) - 1; i >= 0; i-- {
		if succeeded(ordered[i]) {
			keep[ordered[i].file] = true
			break
		}
	}
	if !inst.Backup.HasTargets() {
		return AttestPushReport{}, keep, nil
	}
	if d.Objects == nil {
		// A build with no object store pushes nothing (attestationTargets),
		// and cannot tell what a target holds.
		return AttestPushReport{}, nil, domain.Internal(nil, "this build cannot read the backup targets")
	}
	state, err := d.attestationPushState(ctx, inst, stateRead{ordered: ordered})
	if err != nil {
		return AttestPushReport{}, nil, err
	}
	for _, target := range state.Targets {
		if target.Error != "" {
			// Nothing can be known about what it holds.
			for _, s := range ordered {
				keep[s.file] = true
			}
			return state, keep, nil
		}
		for _, s := range ordered {
			if target.missing[filepath.Base(s.file)] {
				keep[s.file] = true
			}
		}
	}
	return state, keep, nil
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
