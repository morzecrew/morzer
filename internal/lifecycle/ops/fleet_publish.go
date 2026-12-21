package ops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/ports"
)

// Publishing one row per installation (RFC 0026 P1).
//
// The whole feature in one sentence: after this runs, a stable key on a target
// this installation already uses holds a small document saying what is deployed
// here and whether it is working. Nothing listens, nothing is polled, and no
// machine accepts an inbound connection -- which is decision 1, and the reason
// the RFC exists at all.
//
// **A failed publish does not fail anything**, on the same reasoning that makes
// a failed attestation push a warning: a row that did not leave is a gap in a
// view whose subject -- the deployment -- is fine, and the local machine is
// still the source of truth for everything the row would have said. This
// command reports per target instead, which is what makes it usable from cron.

// fleetSigExt is the suffix of the detached signature published beside a row.
//
// The same extension attestations use, and the same detached shape, so
// `minisign -Vm status.json -P <key>` is the check -- one gesture for both
// artifacts rather than a second thing to learn.
const fleetSigExt = minisigExt

// FleetPublishOptions selects where this installation's row goes.
type FleetPublishOptions struct {
	TargetOptions

	// afterOperation is a sync's publish. It carries the facts kept from the
	// last run, as every row does (RFC 0057 decision 31): its own operation's,
	// when it applied a document, or the last publish's, when it only records
	// what it fetched. Every other publish, `fleet publish` by the fleet
	// timer or an operator, runs the task first when the release asks for it
	// before every publish (#353).
	afterOperation bool
}

// FleetPublishReport is what `fleet publish` returns, and the `--json` shape.
type FleetPublishReport struct {
	// Row is exactly what was published, so `--dry-run` shows the document
	// that would leave rather than a description of it.
	Row domain.FleetRow `json:"row"`

	// Key is where it goes on every target.
	Key string `json:"key"`

	// Signed says a signature was published beside it. False on a machine
	// that has never minted a key, which is a state and not a failure.
	Signed bool `json:"signed"`

	Targets []FleetPublishTarget `json:"targets"`
}

// FleetPublishTarget is one target's share of it.
type FleetPublishTarget struct {
	URL string `json:"url"`

	// Published says the row reached this target.
	Published bool `json:"published"`

	// Declined is why this run left what was already there, when it did.
	// A newer row must not be replaced by an older one.
	Declined string `json:"declined,omitempty"`

	// Unchanged is why this run left the row already there, when it did:
	// it is the one this machine last wrote to this target, published_at
	// aside, and its heartbeat has not passed (#723). Not an error.
	Unchanged string `json:"unchanged,omitempty"`

	// Unchecked is why the ordering could not be established, when it could
	// not. **Not an error**: RFC 0026 §9 wants the credential on a managed
	// machine to be write-only, and a credential that cannot read is
	// exactly what that looks like from here. The row is published and the
	// reader is told the check did not happen.
	Unchecked string `json:"unchecked,omitempty"`

	// Error is why the row did not reach this target.
	Error string `json:"error,omitempty"`

	// FactsError is why the facts did not, in which case the row was not
	// written either: a row must never name facts its target does not
	// hold, and the row already there stays consistent with the facts
	// beside it.
	FactsError string `json:"facts_error,omitempty"`
}

// Unreachable reports whether any target refused the row.
func (r FleetPublishReport) Unreachable() bool {
	return slices.ContainsFunc(r.Targets, func(t FleetPublishTarget) bool { return t.Error != "" || t.FactsError != "" })
}

// FleetPublish writes this installation's row to every configured target.
//
// Not an engine operation: it takes no engine lock and journals nothing, for the
// same reason `status` does not -- and because decision 8 says the row is derived
// entirely from what is already computed. If the row ever needed something
// recorded to be built, that would be the signal the payload had grown into a
// record. What it keeps is derived, as RFC 0061's push record is: while a
// heartbeat is in force, the digest of the row it last wrote to each target
// (#723), which no row is built from and whose loss costs one write to each,
// read, cleared and kept under a lock of its own, so one publisher's note that
// a target took its row whole never stands for another's write cut off (#889).
// The facts a release asks for before every publish are refreshed first, as a
// task operation of their own, and the row is built from what that left.
func FleetPublish(ctx context.Context, d *Deps, opts FleetPublishOptions) (Result, error) {
	// Login files that do not pair with the proxies are refused before the
	// scheduled run begins or the facts are refreshed.
	if err := checkProxyLogins(opts.TargetOptions); err != nil {
		return Result{}, err
	}
	// Every publish but a sync's is the fleet job's, an operator's included:
	// `fleet publish` has no --unattended, and its row is fresh either way
	// (RFC 0055 decision 32).
	if !opts.afterOperation {
		if err := d.scheduledRun(ctx, domain.StampFleet, opts.DryRun); err != nil {
			return Result{}, err
		}
	}
	if !opts.afterOperation && !opts.DryRun {
		d.refreshFactsBeforePublish(ctx)
	}
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return Result{}, err
	}
	if d.Objects == nil {
		return Result{}, domain.Internal(nil, "no target registry was wired")
	}

	key, err := domain.FleetKey(inst.Product, inst.ID)
	if err != nil {
		// Built from installation.yaml, and this is the guard before the
		// lookup rather than after it: the key names an object on a
		// target several machines write to, so a hand-edited product or
		// id must be refused here rather than resolved somewhere else.
		return Result{}, err
	}

	targets, err := d.fleetTargets(ctx, opts.TargetOptions)
	if err != nil {
		return Result{}, err
	}

	row := d.fleetRow(ctx, inst, opts.DryRun)
	// From schema 10 the keys go beside the row, in an object of their own
	// written only when it changes (#722).
	written, identity, err := row.WithIdentity()
	if err != nil {
		return Result{}, err
	}
	body, err := json.Marshal(written) // compact: signed as written (#726)
	if err != nil {
		return Result{}, domain.Internal(err, "cannot serialise the fleet row")
	}
	body = append(body, '\n')

	// The row as a reader reads it back, its keys filled in from its
	// identity, so a roster entry is still copied from the report.
	shown := written
	shown.SigningKey, shown.SigningKeys, shown.AgeRecipient = row.SigningKey, row.SigningKeys, row.AgeRecipient
	report := FleetPublishReport{Row: shown, Key: key}

	if opts.DryRun {
		// Not signed, and nothing is written. Signing is not itself a
		// change -- it reads a key and returns bytes -- but resolving
		// the key to sign with is: on a machine that has never signed,
		// that mints the identity every later signature is attributed
		// to. A plan does not create one, so a dry run reports whether
		// the row *would* be signed from the key that is already there.
		report.Signed = row.SigningKey != ""
		for _, target := range targets {
			report.Targets = append(report.Targets,
				FleetPublishTarget{URL: target.String()})
		}
		return Result{Summary: fleetPublishSummary(report, true), Data: report}, nil
	}

	// Signed over the bytes about to be written, never over the row
	// re-serialised by a reader (§3.6). A signature over "the JSON" is a
	// signature over whichever spelling of it the verifier reproduces --
	// key order, whitespace, escaping -- so it would need a canonical form
	// both ends implement identically. This has no such form to disagree
	// about: the publisher signs the bytes, the reader verifies before it
	// parses.
	sig := d.signFleetRow(ctx, inst, body)
	report.Signed = len(sig) > 0
	facts, factsSig, haveFacts := d.keptFacts(inst)
	if haveFacts && row.FactsDigest == "" {
		haveFacts = false
	}
	// The row's set and the facts', only for an authority that states the
	// schema whose readers take them (RFC 0078 decision 47), signed as the
	// row is: at publish, over the bytes written.
	var set, factsSet []byte
	if inst.Sync.AuthorityFleetSchema() >= domain.FleetSetsSchema {
		set = d.signatureSet(ctx, body, domain.PurposeFleet, domain.FleetFileName+ports.SignaturesExt)
		if haveFacts {
			factsSet = d.signatureSet(ctx, facts, domain.PurposeFacts, domain.FactsFileName+ports.SignaturesExt)
		}
	}
	idKey, err := domain.FleetIdentityKey(inst.Product, inst.ID)
	if err != nil {
		return Result{}, err
	}

	// whole is whether this machine's last write to the target finished: only
	// then does the row there name the objects beside it, so only then may the
	// facts and the identity it names be left out (#889).
	publishTo := func(target ports.TargetRef, whole bool) FleetPublishTarget {
		status := FleetPublishTarget{URL: target.String()}

		verdict := d.fleetOrdering(ctx, target, key, written, opts.Force)
		if verdict.declined != "" {
			status.Declined = verdict.declined
			return status
		}
		if domain.IsGitScheme(target.Scheme) {
			// One commit, so the facts, the identity and the row land
			// together or not at all, and only after the prior row was
			// read: a git credential reads, so a failed read is a
			// failure here, never a credential that cannot (RFC 0069
			// decision 21). The identity is in every commit, which costs
			// nothing on the wire once the repository holds it.
			if verdict.unchecked != "" && !opts.Force {
				status.Error = "the row already there could not be read, so it is not replaced: " + verdict.unchecked
			} else if err := d.putFleetCommit(ctx, target, inst, key, signedObject{body, set, sig},
				signedObject{facts, factsSet, factsSig}, haveFacts, identity); err != nil {
				status.Error = domain.AsError(err).Message
			} else {
				status.Published, status.Unchecked = true, verdict.unchecked
			}
			return status
		}
		status.Unchecked = verdict.unchecked

		// The facts and the identity before the row that names their
		// digests, so a row never vouches for objects not beside it (RFC
		// 0057 decision 28). A target that refuses either gets no new row.
		if haveFacts && (!whole || !besideAlreadyThere(verdict.prior, written, rowFacts)) {
			if err := d.putFacts(ctx, target, inst, signedObject{facts, factsSet, factsSig}); err != nil {
				status.FactsError = domain.AsError(err).Message
				return status
			}
		}
		if identity != nil && (!whole || !besideAlreadyThere(verdict.prior, written, rowIdentity)) {
			if err := d.Objects.PutObject(ctx, target, idKey, identity); err != nil {
				status.Error = "the identity object did not reach it, so the row was not written there: " +
					domain.AsError(err).Message
				return status
			}
		}
		published, err := d.putFleetRow(ctx, target, key, signedObject{body, set, sig})
		status.Published = published
		if err != nil {
			status.Error = domain.AsError(err).Message
		}
		return status
	}

	// A row that states a heartbeat is left on each target that took it
	// whole, while nothing in it changed but published_at, until the
	// heartbeat could pass before the next run (#723), which may come an
	// interval and a random delay of up to a third of it later. Judged per
	// target from this machine's record, so one that refused it is written
	// again. Never a row that states none: its readers judge it by the
	// interval. The record is kept for a row with a heartbeat or without one,
	// as it also says which targets this machine last wrote whole.
	beat, every := inst.FleetHeartbeatInForce(), inst.FleetIntervalInForce().Value
	next := every + every/3
	heartbeat := written.Heartbeat != ""
	unlock, err := d.lockFleetRows(ctx)
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	// A record that is there and cannot be read may hold any target's note,
	// so it is taken back as a whole.
	record, read := d.fleetRowWrites()
	content := unchangedRowDigest(written, len(sig) > 0, len(set) > 0)
	statuses := make([]FleetPublishTarget, len(targets))
	left, whole := make([]bool, len(targets)), make([]bool, len(targets))
	forgot := !read
	for i, target := range targets {
		last, ok := record[domain.BackupPushKey(target.Canonical())]
		if !ok {
			continue
		}
		whole[i] = true
		if age := written.PublishedAt.Sub(last.At.Time); heartbeat && !opts.Force && last.Digest == content &&
			age >= 0 && age+next < beat {
			statuses[i], left[i] = FleetPublishTarget{URL: target.String(), Unchanged: fmt.Sprintf(
				"the row there is this one, written %s, and its heartbeat of %s has not passed",
				last.At.Time.UTC().Format("2006-01-02T15:04:05Z"), beat)}, true
			continue
		}
		// Forgotten before the target is written, by a row with a
		// heartbeat or without one: a write cut off part way may leave
		// it holding part of this row beside part of the last.
		delete(record, domain.BackupPushKey(target.Canonical()))
		forgot = true
	}
	if forgot {
		// The notes are taken back by removing the record, which a full disk
		// still allows, and the rest kept again after: a note this run could
		// not take back would read, at the next run, as a write it cut off
		// that finished, or as the row the target holds when deciding to
		// leave it in place, so a target whose note stays is not written,
		// a git target included.
		if err := os.Remove(d.Paths.FleetRowsFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			for i, target := range targets {
				if (whole[i] || !read) && !left[i] {
					statuses[i], left[i] = FleetPublishTarget{URL: target.String(),
						Error: fleetRowsRefused + domain.AsError(err).Message}, true
				}
			}
		} else {
			// Flushed before any target is written, so a power cut cannot
			// bring the notes back when the rest are not kept again.
			atomicfs.SyncDir(filepath.Dir(d.Paths.FleetRowsFile()))
			if err := d.noteFleetRowWrites(record); err != nil {
				logging.FromContext(ctx).Debug("cannot record the fleet rows written", "error", err)
			}
		}
	}
	noted := false
	for i, target := range targets {
		if left[i] {
			continue
		}
		statuses[i] = publishTo(target, whole[i])
		if statuses[i].Published && statuses[i].Error == "" {
			record[domain.BackupPushKey(target.Canonical())] = fleetRowWrite{Digest: content, At: written.PublishedAt}
			noted = true
		}
	}
	if noted {
		if err := d.noteFleetRowWrites(record); err != nil {
			// Best effort: a target not noted is written whole again.
			logging.FromContext(ctx).Debug("cannot record the fleet row written", "error", err)
		}
	}
	report.Targets = append(report.Targets, statuses...)

	return Result{Summary: fleetPublishSummary(report, false), Data: report}, nil
}

// fleetTargets is where the row goes: with a git sync.target and no target
// named on the command, there alone, in place of the backup targets (RFC
// 0069 decision 8), which targetsFor decides for every reader of rows;
// otherwise the targets named or configured, as before.
func (d *Deps) fleetTargets(ctx context.Context, opts TargetOptions) ([]ports.TargetRef, error) {
	opts.Sync = true
	return d.targetsFor(ctx, opts)
}

// signedObject is an object as a machine writes it: its bytes, then its
// post-quantum set, then its minisign signature, each of the two only when
// there is one (RFC 0078 decision 68's order).
type signedObject struct {
	body, set, sig []byte
}

// changes are the object's writes at key, in order.
func (o signedObject) changes(key string) []ports.ObjectChange {
	changes := []ports.ObjectChange{{Key: key, Data: o.body}}
	if len(o.set) > 0 {
		changes = append(changes, ports.ObjectChange{Key: key + ports.SignaturesExt, Data: o.set})
	}
	if len(o.sig) > 0 {
		changes = append(changes, ports.ObjectChange{Key: key + fleetSigExt, Data: o.sig})
	}
	return changes
}

// putFleetCommit writes the facts, the identity, the row and their signatures
// to a git repository as one commit (RFC 0069 decision 4), in the order an
// object store is written.
func (d *Deps) putFleetCommit(
	ctx context.Context, target ports.TargetRef, inst domain.Installation, key string,
	row, facts signedObject, haveFacts bool, identity []byte,
) error {
	var changes []ports.ObjectChange
	if haveFacts {
		doc, _, err := domain.FactsKeys(inst.Product, inst.ID)
		if err != nil {
			return err
		}
		changes = append(changes, facts.changes(doc)...)
	}
	if identity != nil {
		idKey, err := domain.FleetIdentityKey(inst.Product, inst.ID)
		if err != nil {
			return err
		}
		changes = append(changes, ports.ObjectChange{Key: idKey, Data: identity})
	}
	changes = append(changes, row.changes(key)...)
	return d.Objects.PutObjects(ctx, target, changes)
}

// putFacts writes the facts beside the row: the ciphertext, then its
// signatures.
func (d *Deps) putFacts(ctx context.Context, target ports.TargetRef, inst domain.Installation, facts signedObject) error {
	doc, _, err := domain.FactsKeys(inst.Product, inst.ID)
	if err != nil {
		return err
	}
	for _, c := range facts.changes(doc) {
		if err := d.Objects.PutObject(ctx, target, c.Key, c.Data); err != nil {
			return err
		}
	}
	return nil
}

// putFleetRow writes the row and then its signatures, and reports the two
// outcomes separately.
//
// The signatures go after the row, on the same reasoning that puts a backup's
// manifest last: a transfer interrupted between them leaves a row somebody
// can read and cannot check, which is honest, rather than a signature over
// bytes that are not there, which is not.
//
// **published is whether the row reached the target, not whether everything
// worked**, and the two come apart in exactly one case. Returning a bare error
// collapsed them: a signature write that failed after the row landed left the
// report saying `published: false` about an object sitting on the target, which
// contradicts that field's own meaning. A `--json` consumer would conclude
// nothing was there, and an operator reading the count would go looking for a
// row they already have.
//
// The error still travels, so the run is not reported as clean and the exit
// status is still non-zero. What changes is that the report describes the
// target's actual state.
func (d *Deps) putFleetRow(
	ctx context.Context, target ports.TargetRef, key string, row signedObject,
) (published bool, err error) {
	for i, c := range row.changes(key) {
		if err := d.Objects.PutObject(ctx, target, c.Key, c.Data); err != nil {
			return i > 0, err
		}
	}
	return true, nil
}

// orderingVerdict is what the read-before-write concluded.
type orderingVerdict struct {
	// declined is why the existing row was left alone, when it was.
	declined string

	// unchecked is why no comparison was possible, when none was.
	unchecked string

	// prior is the row already at the key, when one was read and this one
	// may replace it.
	prior *domain.FleetRow
}

// besideAlreadyThere reports whether the row already on a target names the
// same object beside it as this one, by the digest named reads, written by the
// same schema in the same UTC hour, so the object need not be sent again: the
// facts (#721) and the identity (#722). The first publish of each hour sends
// it regardless, which bounds how long one deleted by hand, or by a bucket's
// lifecycle rule, stays missing; a row this publish could not read, or one
// --force skipped, never counts. A row names an object only once it was
// written whole beside it, by this publish or by the first of its hour.
func besideAlreadyThere(prior *domain.FleetRow, row domain.FleetRow, named func(domain.FleetRow) string) bool {
	return prior != nil && named(*prior) != "" && named(*prior) == named(row) &&
		prior.Schema == row.Schema &&
		prior.PublishedAt.UTC().Truncate(time.Hour).Equal(row.PublishedAt.UTC().Truncate(time.Hour))
}

func rowFacts(r domain.FleetRow) string    { return r.FactsDigest }
func rowIdentity(r domain.FleetRow) string { return r.IdentityDigest }

// fleetRowWrite is the row this machine last wrote whole to one target: its
// digest, published_at aside, and when.
type fleetRowWrite struct {
	Digest string      `json:"digest"`
	At     domain.Time `json:"at"`
}

// unchangedRowDigest is the digest of the row's bytes as they are written,
// published_at aside, and of which of its signatures went with them: two rows
// with the same one differ in nothing else, and a row that went without a
// signature because signing failed is written again once it can be signed.
func unchangedRowDigest(row domain.FleetRow, signed, set bool) string {
	row.PublishedAt = domain.Time{}
	body, _ := json.Marshal(row) // a row always serialises; FleetPublish just did
	sum := sha256.New()
	sum.Write(body)
	fmt.Fprintf(sum, "\x00signed=%t set=%t", signed, set)
	return "sha256:" + hex.EncodeToString(sum.Sum(nil))
}

// fleetRowWrites reads the record noteFleetRowWrites keeps, keyed by the
// target's canonical URL hashed, as RFC 0061's push record is. A record that
// cannot be read is empty: every target is written to.
// It reports whether the record could be read: one that is there and cannot
// be, or cannot be decoded, holds notes nobody can see.
func (d *Deps) fleetRowWrites() (map[string]fleetRowWrite, bool) {
	record := map[string]fleetRowWrite{}
	data, err := os.ReadFile(d.Paths.FleetRowsFile())
	if errors.Is(err, fs.ErrNotExist) {
		return record, true
	}
	// A fault can leave the entries decoded before it: none of them count.
	if err != nil || json.Unmarshal(data, &record) != nil || record == nil {
		return map[string]fleetRowWrite{}, false
	}
	return record, true
}

// fleetRowsRefused begins the error of a target not written because the
// record of rows written could not be updated, so the summary can name the
// record rather than the target.
const fleetRowsRefused = "the record of the rows this machine wrote could not be updated, so the row was not written there: "

// noteFleetRowWrites keeps the record.
func (d *Deps) noteFleetRowWrites(record map[string]fleetRowWrite) error {
	data, err := json.Marshal(record)
	if err != nil {
		return domain.Internal(err, "cannot serialise the record of fleet rows written")
	}
	return atomicfs.WriteFile(d.Paths.FleetRowsFile(), append(data, '\n'), 0o640)
}

// fleetRowsLockWait bounds how long a publish waits for another to finish with
// the record of rows written.
var fleetRowsLockWait = 30 * time.Second

// lockFleetRows holds the record of rows written for one publisher, from its
// read to its last note.
func (d *Deps) lockFleetRows(ctx context.Context) (func(), error) {
	if d.Locker == nil {
		return func() {}, nil
	}
	wait, cancel := context.WithTimeout(ctx, fleetRowsLockWait) // bounds the wait only
	defer cancel()
	release, err := d.Locker.Acquire(wait, "fleet-rows", ports.LockOptions{
		Wait:  true,
		Owner: ports.LockOwner{PID: os.Getpid(), Type: "fleet-rows", StartedAt: domain.NewTime(d.now())},
	})
	if err != nil {
		return nil, err
	}
	return func() {
		if err := release(); err != nil {
			d.warnf("cannot release the fleet rows lock: %v", err)
		}
	}, nil
}

// fleetOrdering reads the row already at the key and decides whether to replace
// it.
//
// The key is stable and the write replaces in place, so without this a slow
// publisher finishing after a fast one silently installs stale state as
// current. That is not hypothetical once P4's timer exists beside an operator
// typing `fleet publish`.
//
// **Every failure to read is a publish that happens anyway**, and that is the
// deliberate part. RFC 0026 §9 asks for a write-only, prefix-scoped credential
// on every managed machine, and a credential that cannot read is exactly what
// that looks like from inside this function. Refusing to publish would make the
// safer credential the one that breaks the feature, so the check is best-effort
// and the report says when it did not happen.
func (d *Deps) fleetOrdering(
	ctx context.Context, target ports.TargetRef, key string, row domain.FleetRow, force bool,
) orderingVerdict {
	if force {
		return orderingVerdict{unchecked: "--force was given, so nothing was compared"}
	}

	existing, err := d.Objects.GetObject(ctx, target, key)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// Nothing there. The state before a first publish, and the
		// state the whole feature starts in.
		return orderingVerdict{}
	case err != nil:
		return orderingVerdict{unchecked: domain.AsError(err).Message}
	}

	var prior domain.FleetRow
	if err := json.Unmarshal(existing, &prior); err != nil {
		// Not a row. This is *this installation's own key*, so whatever
		// is there is an older format, a truncated write, or somebody
		// else's bytes -- and in all three cases the current truth
		// about this machine is the better thing to have at this key.
		return orderingVerdict{unchecked: "what was there is not a fleet row"}
	}

	switch {
	case prior.Schema > domain.FleetSchemaVersion:
		// A newer manager published here and this one is older -- an
		// upgrade that was rolled back. Overwriting would silently
		// downgrade what a newer reader can see, so it is refused by
		// the same rule that refuses a future installation whole.
		return orderingVerdict{declined: fmt.Sprintf(
			"a row written by a newer manager is already there (schema %d, "+
				"this manager writes %d); re-run with --force to replace it",
			prior.Schema, domain.FleetSchemaVersion)}

	case prior.PublishedAt.After(row.PublishedAt.Time):
		return orderingVerdict{declined: fmt.Sprintf(
			"a newer row is already there (published %s, this one %s); "+
				"re-run with --force to replace it",
			prior.PublishedAt.Time.UTC().Format("2006-01-02T15:04:05Z"),
			row.PublishedAt.Time.UTC().Format("2006-01-02T15:04:05Z"))}
	}
	return orderingVerdict{prior: &prior}
}

// signFleetRow signs the bytes as published, or returns nothing.
//
// Nothing is a state rather than a failure, and the row is published anyway:
// a machine that has never minted a key produces exactly the row that most
// needs to be visible, and withholding it for want of a signature would hide
// the installations with the least evidence. `fleet ls` reports an unsigned row
// as unsigned, which is the honest outcome.
func (d *Deps) signFleetRow(ctx context.Context, inst domain.Installation, body []byte) []byte {
	if d.Signer == nil {
		return nil
	}
	sig, err := d.Signer.Sign(ctx, body,
		fmt.Sprintf("morzer fleet %s %s", inst.Product, inst.ID))
	if err != nil {
		d.warnf("this row is published unsigned: %s", domain.AsError(err).Message)
		return nil
	}
	return sig.Encoded
}

// fleetPublishSummary says what happened, in the tense it happened in.
func fleetPublishSummary(r FleetPublishReport, dry bool) string {
	if len(r.Targets) == 0 {
		return "this installation configures no targets, so the row went nowhere"
	}

	if dry {
		return fmt.Sprintf("would publish %s to %s",
			r.Key, describeTargetCount(len(r.Targets)))
	}

	// A target that took the row and refused its signature is counted as
	// published *and* named as a problem. The two are independent -- see
	// putFleetRow -- and a switch that treated any error as "not published"
	// would put the summary back at odds with the field it is summarising.
	var published, declined, unchanged int
	var silent, unsigned, noFacts, unrecorded []string

	for _, t := range r.Targets {
		switch {
		case t.Declined != "":
			declined++
		case t.Unchanged != "":
			unchanged++
		case t.Published:
			published++
		}

		switch {
		case t.FactsError != "":
			noFacts = append(noFacts, t.URL)
		case t.Error != "" && t.Published:
			unsigned = append(unsigned, t.URL)
		case strings.HasPrefix(t.Error, fleetRowsRefused):
			unrecorded = append(unrecorded, t.URL)
		case t.Error != "":
			silent = append(silent, t.URL)
		}
	}

	// The count that leads is the one an operator acts on. A run that
	// published nothing because every target already held something newer
	// is a different sentence from one that published nothing because
	// nothing answered, and reading the second as the first is how a fleet
	// view quietly stops updating.
	summary := fmt.Sprintf("published to %d of %s", published, describeTargetCount(len(r.Targets)))
	if declined > 0 {
		summary += fmt.Sprintf("; %d already held a row this one must not replace", declined)
	}
	if unchanged > 0 {
		summary += fmt.Sprintf("; %d already held this row, unchanged within its heartbeat", unchanged)
	}
	if len(unsigned) > 0 {
		summary += "; the row reached " + strings.Join(unsigned, ", ") +
			" and its signature did not"
	}
	if len(silent) > 0 {
		summary += "; " + strings.Join(silent, ", ") + " did not answer"
	}
	if len(noFacts) > 0 {
		summary += "; " + strings.Join(noFacts, ", ") + " refused the facts, so the row was not written there"
	}
	if len(unrecorded) > 0 {
		summary += "; the record of the rows this machine wrote could not be updated, so the row was not written to " +
			strings.Join(unrecorded, ", ")
	}
	return summary
}
