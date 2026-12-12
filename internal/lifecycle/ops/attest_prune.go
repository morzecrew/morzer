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
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// pruneStatements removes the oldest statements past retention.attestations
// on this machine (RFC 0049), and past retention.attestations_remote on each
// backup target (RFC 0082), from one reading of the targets, taken only when a
// prune could be due (#721). It runs after a statement is filed and pushed,
// and nothing it does fails the operation (RFC 0049 decision 5, RFC 0025
// decision 6).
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
	var failed []string
	for _, target := range state.Targets {
		if !pruneTarget(ctx, d, target, state.prefix, bound, stamps) {
			failed = append(failed, target.URL)
		}
	}
	// So the next operation starts again from the oldest there (decision 12).
	if len(failed) > 0 {
		d.listAgain(ctx, inst, failed)
	}
}

// pruneLocal reads the targets and removes this machine's statements past
// limit, under the attestations lock, and returns the reading the remote
// prune acts on, none when it could not be taken, with this machine's
// statements as they stood when it was taken.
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

	var listings attestationListings
	if remote {
		listings = d.readListings(inst, d.now())
	}
	// No prune due: count the statement just filed, and read nothing else,
	// on a target or, with no local bound, here (#721).
	idle := func() (AttestPushReport, map[string]os.FileInfo) {
		if remote {
			listings.filed(nil)
			d.writeListings(listings)
		}
		return AttestPushReport{}, nil
	}
	if limit <= 0 && !listings.due(inst, false) {
		return idle()
	}

	dir := d.Paths.AttestationsDir()
	local, err := localStatements(dir)
	if err != nil {
		d.warnf("cannot prune the attestations in %s: %s", dir, domain.AsError(err).Message)
		return AttestPushReport{}, nil
	}
	due := limit > 0 && len(local) > limit
	if !due && !listings.due(inst, false) {
		return idle()
	}
	read := stateRead{write: true}
	if remote {
		read.skip, read.prefixOnly = listings.plan(inst, due)
	}
	// Before the targets are read: an operation that gave up waiting for the
	// lock may file a statement again while they are (#710).
	stamps := map[string]os.FileInfo{}
	for _, file := range local {
		if info, err := os.Stat(file); err == nil {
			stamps[filepath.Base(file)] = info
		}
	}
	read.ordered = oldestFirst(local, d.Paths.AttestationOrderFile(), true)
	state, keep, err := d.statementsToKeep(ctx, inst, read)
	if remote {
		listings.filed(state.Targets)
		d.writeListings(listings)
	}
	if err != nil {
		d.warnf("cannot tell which attestations have left this machine, so none is removed: %s",
			domain.AsError(err).Message)
		return AttestPushReport{}, nil
	}
	if !due {
		return state, stamps
	}
	ordered := read.ordered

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
	return state, stamps
}

// listingEvery is the longest the remote prune goes without listing a target,
// however few statements were filed since (#721).
const listingEvery = 24 * time.Hour

// maxListingsFile bounds attestation-listings.json: an entry per target is
// under 300 bytes.
const maxListingsFile = 1 << 20

// listingSlack is how many statements are filed between two of the remote
// prune's listings of a target: a tenth of its window, at least one (#721).
func listingSlack(bound int) int {
	return max(bound/10, 1)
}

// attestationListings is manager/attestation-listings.json: per backup
// target, by URL, what the remote prune's last listing of it found. The prune
// lists a target once listingSlack statements were filed since, or a day
// after, so it removes a tenth of the window at a time instead of one
// statement an operation, and between listings reads nothing on this machine
// or the target (#721). A target may hold the slack past the window meanwhile.
type attestationListings struct {
	// What the entries were recorded under: an import over another
	// installation forgets them, and a new bound lists every target again.
	Prefix  string                   `json:"prefix"`
	Bound   int                      `json:"bound"`
	Targets map[string]targetListing `json:"targets"`

	now   time.Time
	whole map[string]bool // targets this pass reads in both layouts
}

type targetListing struct {
	// When the prune last read the target, and how many statements were
	// filed since.
	Listed time.Time `json:"listed,omitzero"`
	Filed  int       `json:"filed,omitempty"`
	// When a listing of both layouts last found none of this installation's
	// statements directly below attestations/. For a day after, the prune
	// lists only its prefix there; the next listing reads both again, so
	// flat reading never ends (RFC 0082 decision 4).
	Clean time.Time `json:"clean,omitzero"`
}

// readListings reads the record for inst's targets, as it stands or empty, for
// a pass at now.
func (d *Deps) readListings(inst domain.Installation, now time.Time) attestationListings {
	var l attestationListings
	body, err := readBoundedFile(d.Paths.AttestationListingsFile(), maxListingsFile)
	if err != nil || json.Unmarshal(body, &l) != nil {
		l = attestationListings{}
	}
	prefix, _ := domain.AttestationPrefix(inst.Product, inst.ID)
	if l.Prefix != prefix {
		l = attestationListings{Prefix: prefix}
	}
	bound := inst.Policy.RetainAttestationsRemote
	kept := make(map[string]targetListing, len(inst.Backup.Targets))
	for _, cfg := range inst.Backup.Targets {
		t := l.Targets[cfg.URL]
		if l.Bound != bound {
			t.Listed = time.Time{}
		}
		kept[cfg.URL] = t
	}
	l.Bound, l.Targets, l.now = bound, kept, now
	return l
}

// due reports whether this pass lists any of inst's targets: all of them when
// a local prune is, as it keeps whatever one lacks. None when no target has an
// entry, which is the remote bound unset.
func (l *attestationListings) due(inst domain.Installation, local bool) bool {
	for _, cfg := range inst.Backup.Targets {
		if l.lists(cfg.URL, local) {
			return true
		}
	}
	return false
}

// lists reports whether this pass lists the target at url.
func (l *attestationListings) lists(url string, local bool) bool {
	t, ok := l.Targets[url]
	return ok && (local || t.Filed+1 >= listingSlack(l.Bound) || !within(t.Listed, l.now))
}

// plan names the targets this pass leaves unread, and those it reads under
// the installation's prefix alone.
func (l *attestationListings) plan(inst domain.Installation, local bool) (skip, prefixOnly map[string]bool) {
	l.whole = map[string]bool{}
	skip, prefixOnly = map[string]bool{}, map[string]bool{}
	for _, cfg := range inst.Backup.Targets {
		t := l.Targets[cfg.URL]
		if !l.lists(cfg.URL, local) {
			skip[cfg.URL] = true
			continue
		}
		switch {
		case cfg.PrefixOnly:
		case within(t.Clean, l.now):
			prefixOnly[cfg.URL] = true
		default:
			l.whole[cfg.URL] = true
		}
	}
	return skip, prefixOnly
}

// within reports whether at is under a day before now, and not after it: a
// clock set back lists again.
func within(at, now time.Time) bool {
	return !at.IsZero() && !at.After(now) && now.Sub(at) < listingEvery
}

// filed counts the statement just filed for every target, and records what
// this pass found on those it read.
func (l *attestationListings) filed(read []AttestTargetStatus) {
	for url, t := range l.Targets {
		t.Filed++
		l.Targets[url] = t
	}
	for _, status := range read {
		t, ok := l.Targets[status.URL]
		if !ok || status.Error != "" {
			continue
		}
		t.Listed, t.Filed = l.now, 0
		if l.whole[status.URL] {
			t.Clean = time.Time{}
			if status.flat == 0 {
				t.Clean = l.now
			}
		}
		l.Targets[status.URL] = t
	}
}

// writeListings records l. Not written is not wrong: the next operation lists
// every target.
func (d *Deps) writeListings(l attestationListings) {
	if body, err := json.Marshal(l); err == nil {
		_ = atomicfs.WriteFile(d.Paths.AttestationListingsFile(), body, 0o640)
	}
}

// listAgain has the next operation list the targets whose prune stopped
// short, so it starts again from the oldest there (RFC 0082 decision 12).
func (d *Deps) listAgain(ctx context.Context, inst domain.Installation, urls []string) {
	release, err := d.lockAttestations(ctx, "")
	if err != nil {
		return
	}
	defer release()
	l := d.readListings(inst, d.now())
	for _, url := range urls {
		t := l.Targets[url]
		t.Listed = time.Time{}
		l.Targets[url] = t
	}
	d.writeListings(l)
}

// chosenName is the statement a target's keys belong to.
func chosenName(keys []string) string {
	name, _ := statementName(path.Base(keys[0]))
	return name
}

// filedAgain reports whether a file at a chosen statement's name is not the
// one stamped before its keys were chosen: only a resumed operation files a
// statement again under its first name, and pushes it after. One removed
// since, as the local prune does, was not filed again.
func filedAgain(dir string, stamps map[string]os.FileInfo, keys []string) bool {
	name := chosenName(keys)
	now, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		return false
	}
	was := stamps[name]
	return was == nil || !os.SameFile(was, now) || !was.ModTime().Equal(now.ModTime()) || was.Size() != now.Size()
}

// maxDeleteBatch is how many statements one delete request covers: S3's
// DeleteObjects takes 1,000 keys, and a request holds one key of each.
const maxDeleteBatch = 1000

// pruneTarget removes from one target the statements past its window,
// oldest first and each statement's companions before it, and only keys its
// listing held (RFC 0082 decisions 2, 10 and 11). The first request that
// fails ends this target's prune for the run with one warning, and false, and
// the next operation starts again from the oldest (decision 12). A target
// whose listing failed has nothing to prune.
func pruneTarget(
	ctx context.Context, d *Deps, t AttestTargetStatus, prefix string, bound int, stamps map[string]os.FileInfo,
) bool {
	removed, key, failed := removeFromTarget(ctx, d, t.ref, t.prune, stamps)
	if removed > 0 && d.Bus != nil {
		d.Bus.Publish(events.Message(events.LevelInfo,
			"removed the %d oldest attestation(s) from %s: retention.attestations_remote keeps %d",
			removed, t.URL, bound))
	}
	if failed == nil {
		return true
	}
	// Only a refusal is the policy's: a store that could not be reached,
	// timed out or throttled would refuse nothing the next time. A key is set
	// only when the store failed, not the local lock.
	next := "the next operation starts again from the oldest"
	if key != "" && errors.Is(failed, fs.ErrPermission) {
		next = deleteHint(t.ref, prefix, key, "unset retention.attestations_remote")
	}
	// The store's words are bounded: one may quote the key it refused,
	// and the oldest key may be one somebody planted.
	d.warnf("cannot remove attestations past retention.attestations_remote from %s: %s; %s",
		t.URL, domain.BoundedText(domain.AsError(failed).Message), next)
	return false
}

// removeFromTarget deletes statements from a target, each given by its keys in
// removal order, and returns how many it removed whole, and, if one failed,
// the key it was on, when the store failed, and the failure. The store removes the keys of
// one request in no order, so a request holds one key of each statement in a
// batch, in that statement's removal order (#701). Each request is sent under
// the attestations lock, after dropping every statement filed again since its
// keys were chosen, whose keys the resume that filed it pushes after (#710).
//
// shortcut: a store with no batch delete holds the lock for up to 1,000 single
// deletes a request; send it smaller requests if a slow SFTP or GCS target
// makes other operations give up waiting for the lock.
func removeFromTarget(
	ctx context.Context, d *Deps, ref ports.TargetRef, statements [][]string, stamps map[string]os.FileInfo,
) (removed int, key string, failed error) {
	dir := d.Paths.AttestationsDir()
	for batch := range slices.Chunk(statements, maxDeleteBatch) {
		batch = slices.Clone(batch)
		longest := 0
		for _, statement := range batch {
			longest = max(longest, len(statement))
		}
		for i := range longest {
			release, err := d.lockAttestations(ctx, "")
			if err != nil {
				return removed, "", err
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
				n, err = d.Objects.DeleteObjects(ctx, ref, keys)
			}
			release()
			if err != nil {
				return removed, keys[min(n, len(keys)-1)], err
			}
		}
		removed += len(batch)
	}
	return removed, "", nil
}

// deleteHint says what lets a target's credential remove key, by the layout it
// is in, or how to stop asking: stop, a setting to unset (RFC 0082 decision
// 12, as built). On a target not marked prefix-only an installation's flat
// statements are its oldest and go first, so delete on the prefix alone does
// not cure a refusal there.
func deleteHint(target ports.TargetRef, prefix, key, stop string) string {
	if strings.HasPrefix(key, prefix+"/") {
		return "let its credential delete under " + policyLine(target, prefix) + ", or " + stop
	}
	return "let its credential delete directly below " + policyLine(target, domain.AttestationsPrefix) +
		"/, or, once its old-layout backups have aged out, remove the target and add it again with " +
		"--prefix-only; or " + stop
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
	ctx context.Context, inst domain.Installation, read stateRead,
) (AttestPushReport, map[string]bool, error) {
	ordered := read.ordered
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
	state, err := d.attestationPushState(ctx, inst, read)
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

// removeStatement removes the signature, then the post-quantum set, then the
// statement, so an interrupted prune leaves an unsigned statement rather than a
// signature for nothing (decision 8), in the reverse of the order it was filed
// in.
func removeStatement(file string) error {
	for _, path := range []string{file + minisigExt, file + ports.SignaturesExt, file} {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
