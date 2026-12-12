package ops

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// A facts run files a statement like any operation, about 6 KB with its
// signatures, every few minutes on a machine in a fleet, kept forever by
// default (#721). They say only that the facts task ran, and the journal keeps
// each run's record, archived once the trim drops it (#720). So the statements
// of finished facts runs are bounded on their own, by retention.operations,
// as the journal bounds the runs: the newest are kept, here and on the backup
// targets, and every other statement stays under retention.attestations and
// retention.attestations_remote.
//
// One is removed from wherever it is in the history: a facts run carries no
// from_version, so `attest verify` reads no break where it was (RFC 0049
// decision 4, refined). And whether a target holds it or not: it would be
// deleted there the moment it arrived.

// factsStatements is manager/facts-statements.json: this machine's finished
// facts runs' statements, oldest first, and per backup target, by URL, those
// removed here and still to delete there.
type factsStatements struct {
	// What it was recorded under: an import over another installation
	// derives it again, as the statements' prefix on a target changed.
	Prefix     string   `json:"prefix"`
	Statements []string `json:"statements"`
	// The newest of them whose run succeeded, which stays past the bound
	// for `attest verify --against-live`, as RFC 0049 keeps it.
	Succeeded string                   `json:"succeeded,omitempty"`
	Targets   map[string]*factsDeletes `json:"targets,omitempty"`
}

// factsDeletes is what one target has still to delete.
type factsDeletes struct {
	Names []string `json:"names"`
	// When the oldest of Names was added, and when a pass last failed to
	// delete them, which waits a day before it asks again.
	Since  time.Time `json:"since"`
	Failed time.Time `json:"failed,omitzero"`
}

// maxFactsStatementsFile bounds what reading the record takes: its names are
// about 35 bytes, retention.operations of them and maxFactsDeletes a target.
const maxFactsStatementsFile = 16 << 20

// maxFactsRemovals is how many statements one pass removes here, and sends to
// a target: a machine upgraded with a year of them sheds it over a day of
// facts runs instead of in one, under the lock others wait 30 seconds for.
// No more than one request batch, which deleteFactsStatements relies on.
const maxFactsRemovals = maxDeleteBatch

// maxFactsDeletes is the most a target is kept owing. Past it the oldest are
// forgotten, and stay on the target: one gone for good does not grow the
// record without end. A target owes that many only after weeks of failing,
// each day of which warned.
const maxFactsDeletes = 10 * maxDeleteBatch

// boundFactsStatements keeps the statements of the newest retention.operations
// finished facts runs, after rec, one, has filed and pushed its own (#721).
// Nothing it does fails the operation.
func boundFactsStatements(ctx context.Context, d *Deps, inst domain.Installation, rec domain.OperationRecord) {
	if !rec.FinishedFactsRun() {
		return
	}
	prefix, err := domain.AttestationPrefix(inst.Product, inst.ID)
	if err != nil {
		return
	}
	release, err := d.lockAttestations(ctx, rec.ID)
	if err != nil {
		d.warnf("cannot take the attestation lock, so no facts run's attestation is removed: %s",
			domain.AsError(err).Message)
		return
	}
	f, ok := d.readFactsStatements(prefix)
	if ok {
		err = d.catchUpFactsStatements(ctx, &f)
	} else {
		f, err = d.deriveFactsStatements(ctx, prefix)
	}
	if err != nil {
		release()
		d.warnf("cannot read which attestations are facts runs', so none is removed: %s", domain.AsError(err).Message)
		return
	}
	// Derived or not: the journal may not say yet that rec finished.
	f.add(rec)

	keep := inst.RetentionOperations()
	dir := d.Paths.AttestationsDir()
	if d.Objects == nil {
		// A build that wires no object store pushes nothing, so no
		// target holds anything to delete.
		inst.Backup.Targets = nil
	}
	// Owed to the targets before they are removed here, so a record not
	// written loses no delete: it removes nothing. One written and not
	// followed through keeps them in the list, and the next run removes
	// them, a statement already gone included.
	victims := f.past(keep)
	now := d.now()
	f.owe(inst, victims, now)
	due := f.due(inst, keep, now)
	if err := d.writeFactsStatements(f); err != nil {
		release()
		d.warnf("cannot record the facts runs' attestations in %s, so none is removed: %v",
			d.Paths.FactsStatementsFile(), err)
		return
	}
	var gone []string
	removed := map[string]bool{}
	for _, name := range victims {
		if err := removeStatement(filepath.Join(dir, name)); err != nil {
			d.warnf("cannot remove %s: %v", filepath.Join(dir, name), err)
			break
		}
		gone = append(gone, name)
		removed[name] = true
	}
	if len(gone) > 0 {
		f.Statements = slices.DeleteFunc(f.Statements, func(name string) bool { return removed[name] })
		_ = d.writeFactsStatements(f)
	}
	release()

	if len(gone) > 0 && d.Bus != nil {
		d.Bus.Publish(events.Message(events.LevelInfo,
			"removed the %d oldest facts run attestation(s) in %s: retention.operations keeps %d",
			len(gone), dir, keep))
	}
	for _, cfg := range inst.Backup.Targets {
		if names := due[cfg.URL]; len(names) > 0 {
			d.deleteFactsStatements(ctx, cfg, prefix, names, keep)
		}
	}
}

// deleteFactsStatements deletes names from one target, in the installation's
// prefix, and records what came of it.
func (d *Deps) deleteFactsStatements(ctx context.Context, cfg domain.BackupTargetConfig, prefix string, names []string, keep int) {
	statements := make([][]string, len(names))
	for i, name := range names {
		key := objectKeyFor(prefix, name)
		statements[i] = removalOrder(name, []string{key, key + minisigExt, key + ports.SignaturesExt})
	}
	key, failed := "", error(nil)
	ref, err := d.resolveTarget(ctx, cfg)
	if err != nil {
		failed = err
	} else {
		// No stamps: a name filed here again since is left on the
		// target, and forgotten with the rest.
		_, key, failed = removeFromTarget(ctx, d, ref, statements, nil)
	}
	// One request batch at most, so it went through whole or not at all.
	var done []string
	if failed == nil {
		done = names
	}
	if len(done) > 0 && d.Bus != nil {
		d.Bus.Publish(events.Message(events.LevelInfo,
			"removed the %d oldest facts run attestation(s) from %s: retention.operations keeps %d",
			len(done), cfg.URL, keep))
	}
	if failed != nil {
		next := "the facts runs try again in a day"
		if key != "" && errors.Is(failed, fs.ErrPermission) {
			next = deleteHint(ref, prefix, key, "the statements stay there; the facts runs ask again in a day")
		}
		d.warnf("cannot remove the facts runs' attestations past retention.operations from %s: %s; %s",
			cfg.URL, domain.BoundedText(domain.AsError(failed).Message), next)
	}

	release, err := d.lockAttestations(ctx, "")
	if err != nil {
		return
	}
	defer release()
	f, ok := d.readFactsStatements(prefix)
	if !ok {
		return
	}
	f.sent(cfg.URL, done, failed != nil, d.now())
	// Not written, what went through is sent again, and absent is not an
	// error on a target.
	_ = d.writeFactsStatements(f)
}

// deriveFactsStatements is the record derived again, from the journal and its
// archive: the statements on this machine of the finished facts runs it holds,
// in the order they started.
func (d *Deps) deriveFactsStatements(ctx context.Context, prefix string) (factsStatements, error) {
	local, err := localStatements(d.Paths.AttestationsDir())
	if err != nil {
		return factsStatements{}, err
	}
	here := make(map[string]bool, len(local))
	for _, file := range local {
		here[filepath.Base(file)] = true
	}
	recs, err := d.State.Operations(ctx, ports.Filter{Type: domain.OpTypeTask, Archived: true})
	if err != nil {
		return factsStatements{}, err
	}
	f := factsStatements{Prefix: prefix}
	for _, rec := range slices.Backward(recs) { // newest first, so oldest first
		if name := rec.ID + ".json"; rec.FinishedFactsRun() && here[name] {
			// Once each: the store reads an operation once.
			f.Statements = append(f.Statements, name)
			if rec.Status == domain.StatusSucceeded {
				f.Succeeded = name
			}
		}
	}
	return f, nil
}

// catchUpFactsStatements adds to f the statements of the finished facts runs the journal
// holds and f lacks, which this machine holds, as a run whose record was not
// written leaves them, each where the journal places it. The journal alone,
// unless the newest f lists has left it: then the record stood stale while a
// trim archived runs it missed, and the archive is read too.
func (d *Deps) catchUpFactsStatements(ctx context.Context, f *factsStatements) error {
	recs, err := d.State.Operations(ctx, ports.Filter{Type: domain.OpTypeTask})
	if err != nil {
		return err
	}
	if n := len(f.Statements); n > 0 && !slices.ContainsFunc(recs, func(rec domain.OperationRecord) bool {
		return rec.ID+".json" == f.Statements[n-1]
	}) {
		if recs, err = d.State.Operations(ctx, ports.Filter{Type: domain.OpTypeTask, Archived: true}); err != nil {
			return err
		}
	}
	listed := make(map[string]bool, len(f.Statements))
	for _, name := range f.Statements {
		listed[name] = true
	}
	at := map[string]int{}
	caught := false
	for i, rec := range recs { // newest first, so the oldest is at 1
		name := rec.ID + ".json"
		at[name] = len(recs) - i
		if !rec.FinishedFactsRun() || listed[name] {
			continue
		}
		if _, err := os.Stat(filepath.Join(d.Paths.AttestationsDir(), name)); err == nil {
			f.Statements = append(f.Statements, name)
			listed[name], caught = true, true
		}
	}
	if !caught {
		return nil
	}
	// Those the journal no longer holds, archived, are older still, at 0.
	slices.SortStableFunc(f.Statements, func(a, b string) int { return cmp.Compare(at[a], at[b]) })
	// The newest that succeeded may be one caught up, never an older one.
	for _, rec := range recs {
		if name := rec.ID + ".json"; rec.FinishedFactsRun() && rec.Status == domain.StatusSucceeded && listed[name] {
			if at[name] > at[f.Succeeded] {
				f.Succeeded = name
			}
			break
		}
	}
	return nil
}

// add records the statement rec, a finished facts run, filed, once.
func (f *factsStatements) add(rec domain.OperationRecord) {
	name := rec.ID + ".json"
	if !slices.Contains(f.Statements, name) {
		f.Statements = append(f.Statements, name)
	}
	if rec.Status == domain.StatusSucceeded {
		f.Succeeded = name
	}
}

// past names the statements past keep, oldest first and at most
// maxFactsRemovals: never the newest that succeeded.
func (f *factsStatements) past(keep int) []string {
	var out []string
	for _, name := range f.Statements[:max(len(f.Statements)-keep, 0)] {
		if name != f.Succeeded && len(out) < maxFactsRemovals {
			out = append(out, name)
		}
	}
	return out
}

// owe adds names, to be removed here, to what each of inst's targets has to
// delete, once each, forgets the targets inst no longer has, and the oldest
// past maxFactsDeletes.
func (f *factsStatements) owe(inst domain.Installation, names []string, now time.Time) {
	targets := make(map[string]*factsDeletes, len(inst.Backup.Targets))
	for _, cfg := range inst.Backup.Targets {
		t := f.Targets[cfg.URL]
		if t == nil {
			t = &factsDeletes{}
		}
		owed := make(map[string]bool, len(t.Names))
		for _, name := range t.Names {
			owed[name] = true
		}
		for _, name := range names {
			if !owed[name] {
				if len(t.Names) == 0 {
					t.Since = now
				}
				t.Names = append(t.Names, name)
			}
		}
		if over := len(t.Names) - maxFactsDeletes; over > 0 {
			t.Names = slices.Delete(t.Names, 0, over)
		}
		if len(t.Names) > 0 {
			targets[cfg.URL] = t
		}
	}
	f.Targets = targets
}

// due names, per target, what a pass sends: once a target owes a tenth of keep,
// or its oldest is a day old, and not within a day of its last failure.
func (f *factsStatements) due(inst domain.Installation, keep int, now time.Time) map[string][]string {
	out := map[string][]string{}
	for _, cfg := range inst.Backup.Targets {
		t := f.Targets[cfg.URL]
		if t == nil || len(t.Names) == 0 || within(t.Failed, now) {
			continue
		}
		if len(t.Names) >= listingSlack(keep) || !within(t.Since, now) {
			out[cfg.URL] = slices.Clone(t.Names[:min(len(t.Names), maxFactsRemovals)])
		}
	}
	return out
}

// sent records that a pass deleted removed from the target at url, and failed
// on the rest if it did.
func (f *factsStatements) sent(url string, removed []string, failed bool, now time.Time) {
	t := f.Targets[url]
	if t == nil {
		return
	}
	done := make(map[string]bool, len(removed))
	for _, name := range removed {
		done[name] = true
	}
	t.Names = slices.DeleteFunc(t.Names, func(name string) bool { return done[name] })
	if failed {
		t.Failed = now
	} else {
		t.Failed = time.Time{}
	}
	if len(t.Names) == 0 {
		delete(f.Targets, url)
	} else if len(removed) > 0 {
		// What is left waits for a tenth again, or a day at most.
		t.Since = now
	}
}

// readFactsStatements reads the record, if it is there and was recorded under
// prefix.
func (d *Deps) readFactsStatements(prefix string) (factsStatements, bool) {
	var f factsStatements
	body, err := readBoundedFile(d.Paths.FactsStatementsFile(), maxFactsStatementsFile)
	if err != nil || body == nil || json.Unmarshal(body, &f) != nil || f.Prefix != prefix {
		return factsStatements{}, false
	}
	return f, true
}

// writeFactsStatements records f.
func (d *Deps) writeFactsStatements(f factsStatements) error {
	body, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return atomicfs.WriteFile(d.Paths.FactsStatementsFile(), body, 0o640)
}
