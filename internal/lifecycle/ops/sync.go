package ops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// Following an authority's desired state (RFC 0057 §5.8).
//
// One cycle: list this installation's prefix on `sync.target`, take the newest
// complete pair, verify its signature against `sync.authority` before anything
// else reads it, decrypt it with this machine's age identity, and apply it as
// one `config apply` operation within the release's `managed` names. Each
// cycle's outcome is recorded in state, where the fleet row, `doctor` and
// `sync status` read it.
//
// **Only an authenticated serial is ever recorded as refused.** The serial in
// an object's name is anybody's who can write to the bucket, so a pair that
// fails its signature, or whose signed comment names another installation,
// leaves the watermark alone: recording it would let a writer with no key
// refuse a serial on the authority's behalf.

// SyncOptions are `sync now`'s.
type SyncOptions struct {
	Options

	// Tick is the timer's `sync now --unattended`, the only cycle that reads
	// sync.hint (#483). Apart from Options.Unattended, which changes how an
	// applied document's render treats a file it does not own.
	Tick bool
}

// SyncReport is what one cycle did, and the `--json` shape.
type SyncReport struct {
	Result domain.SyncOutcome `json:"result"`

	// Serial is the document the cycle considered, when it got as far as
	// one.
	Serial int64 `json:"serial,omitempty"`

	// OperationID is the operation that applied or refused it, when one
	// ran.
	OperationID string `json:"operation_id,omitempty"`

	// Step, Class and Names say where and why a document was refused, and
	// which names it involved (decision 23).
	Step  string   `json:"step,omitempty"`
	Class string   `json:"class,omitempty"`
	Names []string `json:"names,omitempty"`

	// NoChange says the document was applied and changed nothing: its
	// values were already in force.
	NoChange bool `json:"no_change,omitempty"`

	// DryRun says the document was planned and not applied.
	DryRun bool `json:"dry_run,omitempty"`

	// Skipped is why the cycle did not run, when it did not.
	Skipped string `json:"skipped,omitempty"`

	// Facts is the facts run that followed the document's change, which
	// the envelope carries beside the report.
	Facts *FactsRun `json:"-"`

	// Release is what became of the release the document in force names,
	// when it names one and the cycle judged it (RFC 0068).
	Release *domain.SyncRelease `json:"release,omitempty"`

	// Manager is what became of the morzer the document names, when it
	// names one (spec 0089 §5.5).
	Manager *domain.SyncManager `json:"manager,omitempty"`

	// managerNews is Manager unlike what state held before the cycle.
	managerNews bool

	// Intervals is what became of the document's `sync` and `fleet`
	// sections, when it had either (RFC 0070 §5.7).
	Intervals *domain.FleetSyncIntervals `json:"intervals,omitempty"`
}

// errSyncStale stops a document a concurrent cycle has applied first.
var errSyncStale = errors.New("the document was applied while this cycle waited for the lock")

// syncRefusal is a document refused by this cycle, before or by its operation.
type syncRefusal struct {
	result domain.SyncOutcome
	step   string
	class  string
	names  []string
	err    error
}

func (r *syncRefusal) Error() string { return r.err.Error() }
func (r *syncRefusal) Unwrap() error { return r.err }

// fetchedDocument is a document that passed every check this side of the
// operation.
type fetchedDocument struct {
	serial    int64
	digest    string
	expiresAt time.Time // as written, for the comparison; recorded to the second
	change    ConfigChange
	release   *DesiredRelease
	manager   *DesiredManager
	intervals *DesiredIntervals

	// fleetSchema is the newest fleet row schema the authority reads, zero
	// when the document does not say (#551).
	fleetSchema int
}

// SyncNow runs one cycle, and publishes the fleet row when its outcome is news
// (§5.8 step 5): a document applied or refused, or a result unlike the last
// cycle's. One that found what the last one found writes nothing.
func SyncNow(ctx context.Context, d *Deps, opts SyncOptions) (SyncReport, error) {
	if opts.Tick {
		ctx = withinSyncJob(ctx)
	}
	var last domain.SyncOutcome
	if inst, err := d.loadInstallation(ctx); err == nil && inst.Sync.LastFetch != nil {
		last = inst.Sync.LastFetch.Result
	}
	d.settleIntervals(ctx, opts)
	report, err := syncCycle(ctx, d, opts)
	// A release the document in force left pending is tried on every tick,
	// one the hint skipped included, unless this cycle judged one already.
	// Not after one that ended at the document's `manager`: this process is
	// the morzer that was replaced, or one a newer document waits past.
	releaseNews := false
	if err == nil && report.Release == nil && report.Result != domain.SyncManagerFirst {
		report.Release, releaseNews, err = d.retryRelease(ctx, opts)
	}
	// A failure of the machine's own records nothing, so it changes no row.
	recorded := report.Result != domain.SyncFailed || report.Step != ""
	// Every `ok` applied a new serial, even one whose values were in force.
	news := report.Result != last || report.Step != "" || report.Result == domain.SyncOK
	news = news && recorded && report.Result != "" && report.Skipped == "" && report.Result != domain.SyncManagerFirst
	if (news || releaseNews || report.managerNews) && !opts.DryRun {
		d.publishSyncOutcome(ctx)
	}
	return report, err
}

// publishSyncOutcome publishes this installation's row to the targets it
// already publishes to. A row that did not leave fails nothing, as `fleet
// publish` does not.
func (d *Deps) publishSyncOutcome(ctx context.Context) {
	inst, err := d.loadInstallation(ctx)
	if err != nil || (!inst.Backup.HasTargets() && !inst.Sync.Git()) {
		return
	}
	if _, err := FleetPublish(ctx, d, FleetPublishOptions{afterOperation: true}); err != nil {
		d.warnf("cannot publish the fleet row: %s", domain.AsError(err).Message)
	}
}

// syncCycle reads the hint first on the timer's tick, when there is one, and
// lists the target only when its set of strings changed or the last listing
// is older than sync.interval (#482). A hint carries no content: a forged or
// replayed change costs at most one listing per change, and a hint that
// cannot be read costs latency.
func syncCycle(ctx context.Context, d *Deps, opts SyncOptions) (SyncReport, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return SyncReport{}, err
	}
	cfg := inst.Sync
	if cfg.Enabled && cfg.Git() && opts.Tick && !opts.DryRun {
		return gitCycle(ctx, d, opts, inst)
	}
	// Only the timer's tick: an operator's sync now, or a dry run, lists
	// whatever the hint says (#483).
	if !cfg.Enabled || cfg.Hint == "" || !opts.Tick || opts.DryRun {
		return listCycle(ctx, d, opts)
	}
	now := d.now()
	state, digest := d.readHint(ctx, cfg)
	seen := domain.SyncHint{}
	if cfg.HintSeen != nil {
		seen = *cfg.HintSeen
	}
	if seen.State != state {
		seen.State, seen.Since = state, domain.NewTime(now)
	}
	changed := state == domain.HintOK && digest != seen.Digest
	if last := cfg.LastFetch; !changed && !cfg.ManagerWaits(now) && last != nil && now.Sub(last.At.Time) < cfg.SyncInterval() {
		word := "unchanged"
		if state != domain.HintOK {
			word = "unreadable"
		}
		report := SyncReport{Skipped: fmt.Sprintf("hint %s; last list %s ago",
			word, now.Sub(last.At.Time).Round(time.Second))}
		d.recordHint(ctx, inst, opts, seen)
		return report, nil
	}
	if spread := cfg.SyncHintSpread(); changed && spread > 0 {
		// Before anything takes the lock, so a waiting machine holds no
		// operator up.
		if err := d.sleep(ctx, rand.N(spread)); err != nil { //nolint:gosec // a spread, not a secret
			return SyncReport{}, err
		}
	}
	report, err := listCycle(ctx, d, opts)
	// Taken as seen only once the target answered: a change it did not
	// answer is listed again on the next tick.
	reached := err == nil && report.concluded()
	if changed && reached {
		seen.Digest, seen.Changed = digest, domain.NewTime(now)
	}
	d.recordHint(ctx, inst, opts, seen)
	return report, err
}

// gitCycle asks a git target where the machine's state ref is, and reads it
// only when it moved since the last read that concluded, or when that read
// left a release to retry (RFC 0069 §5.4, decision 6). The tip is recorded
// only after a read concludes, and is the one asked for before it: a ref that
// moved meanwhile is read again at the next tick, never skipped.
func gitCycle(ctx context.Context, d *Deps, opts SyncOptions, inst domain.Installation) (SyncReport, error) {
	cfg := inst.Sync
	tips, ok := d.Objects.(ports.RefTips)
	if !ok {
		return listCycle(ctx, d, opts)
	}
	target, err := d.resolveSyncTarget(ctx, syncTargetConfig(cfg))
	if err != nil {
		return listCycle(ctx, d, opts)
	}
	tip, err := tips.PrefixTip(ctx, target, domain.DesiredStatePrefix(inst.Product, inst.ID))
	if err != nil {
		// The read records the target as unreachable, as any cycle does.
		return listCycle(ctx, d, opts)
	}
	now := domain.NewTime(d.now())
	if seen := cfg.RefSeen; seen != nil && seen.Tip == tip && !mustReadAgain(cfg, now) {
		d.recordReached(ctx, inst, opts, now)
		return SyncReport{Skipped: "ref unchanged"}, nil
	}
	report, err := listCycle(ctx, d, opts)
	concluded := err == nil && report.concluded()
	// A ref that was there when asked and gone when read moved meanwhile;
	// recording the tip would skip it if it came back to the same commit.
	vanished := report.Result == domain.SyncAbsent && tip != ""
	if concluded && !vanished && (report.Release == nil || report.Release.State != domain.ReleasePending) {
		seen := domain.SyncRef{Tip: tip, At: now}
		if _, werr := d.updateSync(ctx, cfg.Authority, opts, func(s *domain.SyncConfig) {
			if s.Target == cfg.Target {
				s.RefSeen = &seen
			}
		}); werr != nil {
			d.warnf("cannot record where the sync ref is: %s", domain.AsError(werr).Message)
		}
	}
	return report, err
}

// concluded reports a cycle that is done with what the target holds now: one
// that did not reach it, failed here, or ended at the document's `manager`
// reads it again.
func (r SyncReport) concluded() bool {
	return !slices.Contains([]domain.SyncOutcome{
		"", domain.SyncUnreachable, domain.SyncFailed, domain.SyncManagerFirst,
	}, r.Result)
}

// mustReadAgain says an unchanged ref is read anyway (§5.4, decision 6):
// the last read did not conclude, as an outage leaves it; the document in
// force left a named release pending, which RFC 0068 retries at every tick;
// or the applied document has expired and no cycle has said so yet. One that
// waits for morzer needs no word here: its cycle did not conclude, so the ref
// it read was never recorded as seen (spec 0089 row 10).
func mustReadAgain(cfg domain.SyncConfig, now domain.Time) bool {
	if last := cfg.LastFetch; last == nil || last.Result == domain.SyncUnreachable || last.Result == domain.SyncFailed {
		return true
	}
	if cfg.Release != nil && cfg.Release.State == domain.ReleasePending && cfg.ReleaseInForce(now.Time) {
		return true
	}
	// One cycle after the expiry is enough, whatever it found: a newer
	// document refused then is current, and never reports expired.
	a := cfg.Applied
	return a != nil && !a.ExpiresAt.IsZero() && !now.Before(a.ExpiresAt.Time) && cfg.LastFetch.At.Before(a.ExpiresAt.Time)
}

// recordReached keeps LastReached fresh across ticks that read nothing, at
// most once a minute, so doctor hears the target answer without a state write
// on every ten-second tick (.telltale/specs/0069-a-git-repository-a-machine-syncs-and-publishes-through/logs/rfc-0069-git-target.md).
func (d *Deps) recordReached(ctx context.Context, inst domain.Installation, opts SyncOptions, now domain.Time) {
	if !inst.Sync.LastReached.IsZero() && now.Sub(inst.Sync.LastReached.Time) < domain.MinSyncInterval {
		return
	}
	if _, err := d.updateSync(ctx, inst.Sync.Authority, opts, func(s *domain.SyncConfig) {
		if s.Target == inst.Sync.Target {
			s.LastReached = now
		}
	}); err != nil {
		d.warnf("cannot record that the sync target answered: %s", domain.AsError(err).Message)
	}
}

// readHint reads the hint's set of strings and digests it, or says it cannot.
func (d *Deps) readHint(ctx context.Context, cfg domain.SyncConfig) (state, digest string) {
	values, err := d.lookupHint(ctx, cfg)
	if err == nil {
		digest, err = domain.HintDigest(values)
	}
	if err != nil {
		if d.Bus != nil {
			d.Bus.Publish(events.Message(events.LevelDebug, "cannot read the sync hint %s: %v", cfg.Hint, err))
		}
		return domain.HintUnreadable, ""
	}
	return domain.HintOK, digest
}

// lookupHint asks for the hint's TXT strings. Over HTTPS, the resolver is
// reached through the sync proxies, resolved as the store's are; a route that
// cannot be resolved fails the read and is never replaced by a direct path
// (#484). The system resolver cannot go through a proxy, so it is handed none.
func (d *Deps) lookupHint(ctx context.Context, cfg domain.SyncConfig) ([]string, error) {
	if d.Hints == nil {
		return nil, errors.New("no resolver")
	}
	via := ports.HintLookup{Resolver: cfg.HintResolver}
	if cfg.HintResolver != "" && len(cfg.Proxy) > 0 {
		ref, err := ports.TargetURL(cfg.Target)
		if err != nil {
			return nil, err
		}
		if via.Proxies, err = d.proxyRoutes(ctx, ref, cfg.Proxy, cfg.ProxyCredentials, ports.TargetCredentials{}); err != nil {
			return nil, err
		}
	}
	return d.Hints.LookupTXT(ctx, cfg.Hint, via)
}

// recordHint writes what the hint said, and only when that changed, so a tick
// the hint stops writes nothing at all. Only over what this cycle read: a
// newer cycle's record is not put back (#483). A write that fails is warned
// of and fails no cycle, since the next tick lists once more at most.
func (d *Deps) recordHint(ctx context.Context, inst domain.Installation, opts SyncOptions, seen domain.SyncHint) {
	read := inst.Sync.HintSeen
	if opts.DryRun || (read != nil && *read == seen) {
		return
	}
	_, err := d.updateSync(ctx, inst.Sync.Authority, opts, func(s *domain.SyncConfig) {
		stored := s.HintSeen
		if s.Hint == inst.Sync.Hint && (stored == read || (stored != nil && read != nil && *stored == *read)) {
			s.HintSeen = &seen
		}
	})
	if err != nil {
		d.warnf("cannot record what sync.hint said: %s", domain.AsError(err).Message)
	}
}

// listCycle is one cycle against the target, as every cycle was before a hint.
func listCycle(ctx context.Context, d *Deps, opts SyncOptions) (SyncReport, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return SyncReport{}, err
	}
	cfg := inst.Sync
	if !cfg.Enabled {
		return SyncReport{}, domain.Usage("sync is not enabled on this installation").
			WithHint("set sync.target and sync.authority, then `morzer config set sync.enabled=true`")
	}
	checker, ok := d.Checker.(ports.CommentChecker)
	if !ok || d.Objects == nil || d.Targets == nil {
		return SyncReport{}, domain.Internal(nil, "sync needs a signature checker and a target registry")
	}
	keyID := cfg.Authority.KeyID()
	now := domain.NewTime(d.now())

	// The proxy that carried the fetch, not one a backup during the apply
	// used: only the fetch runs under this context (RFC 0066 decision 17).
	fetchCtx, via := withSyncRoute(ctx)
	doc, outcome, err := d.fetchDesiredState(fetchCtx, inst, checker, keyID, now)
	var refusal *syncRefusal
	refused := errors.As(err, &refusal)
	switch {
	case err != nil && !refused:
		return SyncReport{}, err
	case outcome != "":
		report := SyncReport{Result: outcome, Serial: doc.serial}
		return report, d.recordFetch(ctx, inst, opts, now, outcome, via())
	}

	// Before anything else of the document, one this morzer cannot parse
	// included: a newer one may (spec 0089 rows 4 and 6).
	named, news, err := d.managerCycle(ctx, inst, opts, doc, keyID, now)
	switch {
	case errors.Is(err, domain.ErrLocked):
		return SyncReport{}, err
	case err != nil:
		return SyncReport{Result: domain.SyncFailed, Serial: doc.serial}, err
	}
	if named != nil && named.State != domain.ManagerInstalled && named.State != domain.ManagerRefused {
		return SyncReport{
			Result: domain.SyncManagerFirst, Serial: doc.serial, Manager: named, managerNews: news, DryRun: opts.DryRun,
		}, nil
	}
	report, err := d.applyDocument(ctx, inst, opts, doc, refusal, keyID, now, via)
	report.Manager, report.managerNews = named, news
	return report, err
}

// applyDocument applies a document whose `manager` holds nothing up, or
// records why it is refused.
func (d *Deps) applyDocument(
	ctx context.Context, inst domain.Installation, opts SyncOptions, doc fetchedDocument, refusal *syncRefusal,
	keyID string, now domain.Time, via func() int,
) (SyncReport, error) {
	cfg := inst.Sync
	if refusal != nil {
		return d.refuseDocument(ctx, inst, opts, keyID, now, doc.serial, refusal, via())
	}

	// Judged, and staged, before the configuration, so names only the
	// named release manages wait for it as pending values (RFC 0068
	// decision 13).
	verdict, err := d.judgeRelease(ctx, inst, doc.release, opts)
	if err != nil {
		return SyncReport{}, err
	}
	if verdict != nil {
		stamp(verdict, domain.SyncRelease{Serial: doc.serial, AuthorityKeyID: keyID, Digest: doc.digest}, now)
	}

	run, err := d.runChange(ctx, opts.Options, doc.change, changeExtras{
		sort: func(ctx context.Context, rel domain.Release, hasRel bool) (*stagedNames, error) {
			return d.sortManaged(ctx, rel, hasRel, doc.change)
		},
		record: func(after *domain.Installation) error {
			// Under the lock, from the installation as it stands: a
			// cycle that waited may find the document applied, the
			// authority re-pinned, the target moved or sync turned off
			// while it did, and what it fetched is no longer this
			// machine's to apply (RFC 0070 decision 12).
			if !slices.Equal(after.Sync.Authority, cfg.Authority) || after.Sync.Target != cfg.Target || !after.Sync.Enabled {
				return errSyncStale
			}
			if applied, _ := syncSerials(after.Sync, keyID); doc.serial <= applied {
				return errSyncStale
			}
			after.Sync.Applied = &domain.SyncDocument{
				Serial: doc.serial, AuthorityKeyID: keyID, At: now, ExpiresAt: domain.NewTime(doc.expiresAt),
				FleetSchema: doc.fleetSchema,
			}
			after.Sync.LastFetch = &domain.SyncFetch{At: now, Result: domain.SyncOK, Proxy: via()}
			after.Sync.LastReached = now
			// What the document says of the release commits with its
			// serial; one without `release` lifts what an earlier one
			// said (decision 21).
			after.Sync.Release = nil
			if verdict != nil {
				v := *verdict
				if !after.Sync.AllowsRelease() && v.Class != domain.ReleaseNotAllowed {
					v.State, v.Class, v.Cause, v.Message = domain.ReleaseRefused, domain.ReleaseNotAllowed, "", ""
				}
				// What commits is what the cycle reports and installs.
				verdict = &v
				recorded := v
				after.Sync.Release = &recorded
			}
			if doc.manager == nil {
				after.Sync.Manager = nil
			}
			// What it asks of the timers, judged against the machine's
			// switch as it stands; one without either section hands
			// them back (RFC 0070 decision 7).
			after.Sync.Intervals = intervalsRecord(doc.intervals, doc.serial, keyID, now, after.Sync.AllowsIntervals())
			return nil
		},
		desiredState: &domain.AttestedDesiredState{
			Serial: doc.serial, Digest: doc.digest, AuthorityKeyID: keyID,
		},
	})
	report := SyncReport{Result: domain.SyncOK, Serial: doc.serial, OperationID: run.record.ID, Facts: run.facts}
	switch {
	case errors.Is(err, errSyncStale):
		return SyncReport{Result: domain.SyncCurrent, Serial: doc.serial}, nil
	case errors.Is(err, domain.ErrLocked):
		return SyncReport{}, err
	case errors.As(err, &refusal):
		return d.refuseDocument(ctx, inst, opts, keyID, now, doc.serial, refusal, via())
	case err != nil && run.record.Status == domain.StatusSucceeded:
		// Applied: the operation succeeded and its serial committed with
		// it, and what failed came after, such as reconciling the units.
		// Reported, and not recorded as a refusal the state contradicts.
		return SyncReport{Result: domain.SyncOK, Serial: doc.serial, OperationID: run.record.ID}, err
	case err != nil:
		ran := run.record.ID != ""
		failure := &syncRefusal{
			result: domain.SyncFailed, step: failedStep(err), class: failureClass(err),
			names: run.names.list(), err: err,
		}
		if !ran && failure.class != "invalid" {
			// This machine's own failure before anything ran, such as
			// a store it cannot read: not the document's doing, so it
			// is not refused, and the next tick tries it again.
			return SyncReport{Result: domain.SyncFailed, Serial: doc.serial}, err
		}
		if failure.class == "invalid" {
			failure.result = domain.SyncInvalid
		}
		if failure.names == nil {
			failure.names = documentNames(doc.change)
		}
		report, recordErr := d.refuseDocument(ctx, inst, opts, keyID, now, doc.serial, failure, via())
		report.OperationID = run.record.ID
		if !ran {
			// Refused for what it says, as a refusal before the
			// operation is: reported, and not a failed command.
			return report, recordErr
		}
		return report, errors.Join(err, recordErr)
	}
	report.NoChange, report.DryRun = run.noChange, opts.DryRun
	report.Release = verdict
	report.Intervals = run.after.IntervalsVerdict()
	installed, err := d.releaseCycle(ctx, opts, verdict)
	if installed != nil && installed != verdict {
		report.Release = installed
		if _, recordErr := d.recordRelease(ctx, cfg.Authority, opts, *installed); recordErr != nil {
			err = errors.Join(err, recordErr)
		}
	}
	return report, err
}

// fetchDesiredState is §5.8's steps 1 to 3: the newest complete pair, verified,
// decrypted and parsed. It returns either a document to apply, an outcome
// that ends the cycle, or a refusal of an authenticated document.
func (d *Deps) fetchDesiredState(
	ctx context.Context, inst domain.Installation, checker ports.CommentChecker, keyID string, now domain.Time,
) (fetchedDocument, domain.SyncOutcome, error) {
	var doc fetchedDocument
	cfg := inst.Sync
	target, err := d.resolveSyncTarget(ctx, syncTargetConfig(cfg))
	if err != nil {
		// Recorded as a target this machine cannot reach, which is what
		// `doctor` reports, rather than a tick failing where nobody looks.
		d.warnf("cannot reach the sync target: %s", domain.AsError(err).Message)
		return doc, domain.SyncUnreachable, nil
	}
	// Listed without the trailing slash, which an object key may not end
	// in, and filtered by the slashed prefix, so a neighbouring id that
	// shares the characters is not read as this one's.
	prefix := domain.DesiredStatePrefix(inst.Product, inst.ID)
	keys, err := d.Objects.ObjectKeys(ctx, target, strings.TrimSuffix(prefix, "/"))
	if err != nil {
		d.warnf("cannot list the sync target: %s", domain.AsError(err).Message)
		return doc, domain.SyncUnreachable, nil
	}

	serial, found := newestCompletePair(prefix, keys)
	if !found {
		return doc, domain.SyncAbsent, nil
	}
	doc.serial = serial
	applied, refused := syncSerials(cfg, keyID)
	switch {
	case serial == applied || serial == refused:
		return doc, currentOrExpired(cfg, keyID, serial, now), nil
	case serial < applied || serial < refused:
		// Only a serial newer than both is considered (§5.7): one the
		// authority has since superseded, or one older than a refusal,
		// is not applied in their place.
		return doc, domain.SyncReplay, nil
	}

	doc, outcome, err := d.readDesiredState(ctx, inst, checker, target, serial)
	if outcome != "" || err != nil {
		return doc, outcome, err
	}
	if !now.Before(doc.expiresAt) {
		return doc, "", &syncRefusal{
			result: domain.SyncExpired, step: "check", class: string(domain.SyncExpired),
			names: documentNames(doc.change),
			err:   domain.Usage("the document expired at %s", domain.NewTime(doc.expiresAt).Format("2006-01-02T15:04:05Z07:00")),
		}
	}
	return doc, "", nil
}

// readDesiredState reads the pair at serial: fetched, verified, decrypted,
// parsed, and its envelope checked against the signature's. Whether it has
// expired is the caller's to judge.
func (d *Deps) readDesiredState(
	ctx context.Context, inst domain.Installation, checker ports.CommentChecker, target ports.TargetRef, serial int64,
) (fetchedDocument, domain.SyncOutcome, error) {
	doc := fetchedDocument{serial: serial}
	cfg := inst.Sync
	docKey, sigKey := domain.DesiredStateKeys(inst.Product, inst.ID, serial)
	sig, err := d.Objects.GetObject(ctx, target, sigKey)
	var body []byte
	if err == nil {
		body, err = d.Objects.GetObject(ctx, target, docKey)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// Removed between the listing and the fetch, which a publish
		// pruning old pairs does.
		return doc, domain.SyncAbsent, nil
	case errors.Is(err, ports.ErrObjectTooLarge):
		// Too large to be a document the authority published, which
		// refuses one a machine cannot read (decision 20).
		return doc, domain.SyncBadSignature, nil
	case err != nil:
		d.warnf("cannot fetch desired-state document %d: %s", serial, domain.AsError(err).Message)
		return doc, domain.SyncUnreachable, nil
	}

	comment, verified := checker.CheckComment(body, sig, cfg.Authority.Minisign())
	if !verified {
		return doc, domain.SyncBadSignature, nil
	}
	product, id, signed, ok := domain.ParseDesiredStateComment(comment)
	if !ok || product != inst.Product || id != inst.ID || signed != serial {
		// Signed by the authority, and not this pair: another
		// installation's document copied here, or a name that is not
		// the serial signed.
		return doc, domain.SyncBadSignature, nil
	}
	// With a post-quantum key pinned, its signature too, over the same
	// ciphertext, before anything is decrypted (RFC 0078 D1).
	if outcome := d.judgeAuthoritySet(ctx, target, docKey, serial, body, cfg.Authority); outcome != "" {
		return doc, outcome, nil
	}

	// The serial is the authority's from here, so a refusal is recorded.
	sum := sha256.Sum256(body)
	doc.digest = "sha256:" + hex.EncodeToString(sum[:])
	var plain bytes.Buffer
	if err := agecrypt.Decrypt(&plain, bytes.NewReader(body), d.Paths.AgeIdentityFile()); err != nil {
		if errors.Is(err, agecrypt.ErrIdentityUnreadable) {
			// This machine's own key, not the document: the cycle
			// fails, and the next tries the document again.
			return doc, "", err
		}
		return doc, "", &syncRefusal{
			result: domain.SyncUndecryptable, step: "decrypt", class: string(domain.SyncUndecryptable), err: err,
		}
	}
	doc.manager, doc.expiresAt = peekManager(plain.Bytes(), inst, serial)
	env, change, err := ParseDesiredState(plain.Bytes())
	if err != nil {
		return doc, "", &syncRefusal{result: domain.SyncInvalid, step: "parse", class: "invalid", err: err}
	}
	if env.Product != inst.Product || env.Installation != inst.ID || env.Serial != serial {
		doc.manager = nil
		return doc, "", &syncRefusal{
			result: domain.SyncInvalid, step: "parse", class: "invalid",
			err: domain.Usage("the document names product %q, installation %q and serial %d, not its signature's",
				env.Product, env.Installation, env.Serial),
		}
	}
	doc.change, doc.expiresAt, doc.release, doc.manager = change, env.ExpiresAt, env.Release, env.Manager
	doc.intervals, doc.fleetSchema = env.Intervals, env.FleetSchema
	return doc, "", nil
}

// judgeAuthoritySet is what the document's signature set makes of it, or empty
// when it passes. A set that is present is judged, as every set is (RFC 0078
// decision 24): one malformed or too large refuses the document. With a
// post-quantum key pinned beside the minisign one, the set must also carry a
// signature by each pinned key that verifies over the ciphertext, or the
// document is refused as a bad signature, as one whose minisign signature
// fails is: pinning the key is what raises the authority purpose (§5.4;
// .telltale/specs/0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations/logs/rfc-0078.md, PR 6).
func (d *Deps) judgeAuthoritySet(
	ctx context.Context, target ports.TargetRef, docKey string, serial int64, body []byte, keys domain.AuthorityKeys,
) domain.SyncOutcome {
	pinned := keys.PostQuantum()
	name := docKey[strings.LastIndex(docKey, "/")+1:] + ports.SignaturesExt
	refuse := func(format string, args ...any) domain.SyncOutcome {
		d.warnf("desired-state document %d is refused: %s", serial, fmt.Sprintf(format, args...))
		return domain.SyncBadSignature
	}
	raw, err := d.Objects.GetObject(ctx, target, docKey+ports.SignaturesExt)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if len(pinned) == 0 {
			return ""
		}
		return refuse("sync.authority pins a post-quantum key, and no %s is beside it", name)
	case errors.Is(err, ports.ErrObjectTooLarge):
		return refuse("%s is larger than a signature file is", name)
	case err != nil:
		d.warnf("cannot fetch %s: %s", name, domain.AsError(err).Message)
		return domain.SyncUnreachable
	}
	entries, err := domain.ParseSignatureFile(name, raw, domain.PurposeDesiredState)
	if err != nil {
		return refuse("%s", domain.AsError(err).Message)
	}
	if len(pinned) == 0 {
		// Signatures of a suite with no key pinned change nothing.
		return ""
	}
	trusted, err := domain.ParseTrustedKeys(pinned)
	checker, ok := d.Checker.(ports.SetChecker)
	if err != nil || !ok {
		return refuse("this manager cannot check the post-quantum key sync.authority pins")
	}
	results := checker.CheckSet(body, domain.PurposeDesiredState, entries, trusted)
	if _, err := domain.JudgeSignatureSet(name, domain.PurposeDesiredState, entries, trusted, results, false); err != nil {
		return refuse("%s", domain.AsError(err).Message)
	}
	for _, key := range trusted {
		if !slices.ContainsFunc(results, func(r domain.KeyResult) bool { return r.Verified && r.Key.Equal(key) }) {
			return refuse("%s carries no %s signature by the key sync.authority pins", name, key.Suite)
		}
	}
	return ""
}

// newestCompletePair is the highest serial with both its objects (decision
// 26). A ciphertext whose signature is not written yet is not a document yet.
func newestCompletePair(prefix string, keys []string) (int64, bool) {
	docs, sigs := map[int64]bool{}, map[int64]bool{}
	for _, key := range keys {
		serial, sig, ok := domain.ParseDesiredStateKey(prefix, key)
		switch {
		case !ok:
		case sig:
			sigs[serial] = true
		default:
			docs[serial] = true
		}
	}
	var newest int64
	found := false
	for serial := range docs {
		if sigs[serial] && (!found || serial > newest) {
			newest, found = serial, true
		}
	}
	return newest, found
}

// syncSerials is the watermark kept for the key, and zero for one another key
// signed (decision 27).
func syncSerials(cfg domain.SyncConfig, keyID string) (applied, refused int64) {
	if cfg.Applied != nil && cfg.Applied.AuthorityKeyID == keyID {
		applied = cfg.Applied.Serial
	}
	if cfg.Refused != nil && cfg.Refused.AuthorityKeyID == keyID {
		refused = cfg.Refused.Serial
	}
	return applied, refused
}

// currentOrExpired is a cycle that found nothing newer: current, unless the
// document in force has expired.
func currentOrExpired(cfg domain.SyncConfig, keyID string, serial int64, now domain.Time) domain.SyncOutcome {
	if a := cfg.Applied; a != nil && a.AuthorityKeyID == keyID && a.Serial >= serial &&
		!a.ExpiresAt.IsZero() && !now.Before(a.ExpiresAt.Time) {
		return domain.SyncExpired
	}
	return domain.SyncCurrent
}

// stagedNames is what a sync sorted to the release the channel staged (RFC
// 0058 §5.1): names it manages and the installed release does not. Its
// parameters wait in pending, and its secrets are stored now, for it to find.
type stagedNames struct {
	rel                 domain.Release
	parameters, secrets []string
}

func (s *stagedNames) has(section, name string) bool {
	switch {
	case s == nil:
		return false
	case section == "parameters":
		return slices.Contains(s.parameters, name)
	case section == "secrets":
		return slices.Contains(s.secrets, name)
	}
	return false
}

// sortManaged sorts every name a document mentions by the releases that manage
// it (RFC 0058 §5.1). The installed release's apply now, the staged release's
// wait for the update that installs it, and a document naming one neither
// manages is refused whole, as before (RFC 0057 §5.6). Settings are the
// installed release's alone: no release declares one for its successor. No
// release lets nothing be managed.
func (d *Deps) sortManaged(ctx context.Context, rel domain.Release, hasRel bool, change ConfigChange) (*stagedNames, error) {
	var (
		staged    *stagedNames
		installed domain.SecretSchema
		looked    bool
		refused   []string
	)
	for _, section := range []string{"settings", "parameters", "secrets"} {
		for _, name := range changeSection(change, section) {
			if hasRel && rel.Manifest.Managed.Allows(section, name) {
				continue
			}
			if section != "settings" && !looked {
				// Read only when a name needs it: a staged bundle that
				// does not load holds back no document the installed
				// release takes alone.
				looked = true
				var err error
				if staged, err = d.stagedRelease(ctx); err != nil {
					return nil, err
				}
				if hasRel {
					if installed, err = release.LoadSecretSchema(rel); err != nil {
						return nil, unreadableRelease("installed", rel.Version(), err)
					}
				}
			}
			// A secret has no pending of its own: storing one the
			// installed release declares changes what it runs on.
			_, inUse := installed.Declaration(name)
			switch {
			case section == "settings" || staged == nil || !staged.rel.Manifest.Managed.Allows(section, name),
				section == "secrets" && inUse:
				refused = append(refused, sectionName(section, name))
			case section == "parameters":
				staged.parameters = append(staged.parameters, name)
			default:
				staged.secrets = append(staged.secrets, name)
			}
		}
	}
	if len(refused) > 0 {
		return nil, &syncRefusal{
			result: domain.SyncUnmanageable, step: "validate", class: string(domain.SyncUnmanageable),
			names: refused,
			err:   domain.Usage("the release does not let %d name(s) be managed from elsewhere", len(refused)),
		}
	}
	// Never nil for a sync, even with nothing sorted to a staged release:
	// what it applies now still supersedes what is pending (planPending).
	if staged == nil {
		return &stagedNames{}, nil
	}
	return staged, nil
}

// stagedRelease is the release the channel staged, nil when none is (RFC 0058
// decision 2); `update --stage` writes the same record (decision 3).
func (d *Deps) stagedRelease(ctx context.Context) (*stagedNames, error) {
	candidate, err := d.State.UpdateCandidate(ctx)
	if err != nil || !candidate.IsStaged() {
		return nil, err
	}
	rel, err := release.Load(candidate.Root)
	if err != nil {
		return nil, unreadableRelease("staged", candidate.Version, err)
	}
	return &stagedNames{rel: rel}, nil
}

// changeSection is every name a change mentions in section, set or unset.
func changeSection(change ConfigChange, section string) []string {
	var names []string
	switch section {
	case "settings":
		names = append(slices.Collect(maps.Keys(change.Settings)), change.Unset.Settings...)
	case "parameters":
		names = append(slices.Collect(maps.Keys(change.Parameters)), change.Unset.Parameters...)
	case "secrets":
		names = append(slices.Collect(maps.Keys(change.Secrets)), change.Unset.Secrets...)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func sectionName(section, name string) string {
	if section == "secrets" {
		return "secret " + name
	}
	return name
}

// documentNames is every name a document mentions.
func documentNames(change ConfigChange) []string {
	var out []string
	for _, section := range []string{"settings", "parameters", "secrets"} {
		for _, name := range changeSection(change, section) {
			out = append(out, sectionName(section, name))
		}
	}
	return out
}

// failedStep is where an operation stopped, or the plan when it stopped
// before any step ran.
func failedStep(err error) string {
	if step := domain.AsError(err).StepID; step != "" {
		return step
	}
	return "plan"
}

// failureClass names why an operation failed, by the error's kind and never
// its text (decision 23).
func failureClass(err error) string {
	switch {
	case errors.Is(err, domain.ErrHealth):
		return "health-check"
	case errors.Is(err, domain.ErrUsage), errors.Is(err, domain.ErrValidation):
		return "invalid"
	case errors.Is(err, domain.ErrManualIntervention):
		return "manual-intervention"
	case errors.Is(err, domain.ErrRuntime):
		return "runtime"
	case errors.Is(err, domain.ErrSecrets):
		return "secrets"
	}
	return "failed"
}

// refuseDocument records an authenticated document as refused, and says so to
// the notify targets once: a refused serial is not tried again.
func (d *Deps) refuseDocument(
	ctx context.Context, inst domain.Installation, opts SyncOptions, keyID string, now domain.Time,
	serial int64, refusal *syncRefusal, via int,
) (SyncReport, error) {
	report := SyncReport{
		Result: refusal.result, Serial: serial,
		Step: refusal.step, Class: refusal.class, Names: refusal.names,
	}
	if opts.DryRun {
		return report, nil
	}
	// The whole chain, which names the value refused: kept locally only.
	message := refusal.err.Error()
	if d.Redactor != nil {
		message = d.Redactor.Apply(message)
	}
	refused := domain.SyncDocument{
		Serial: serial, AuthorityKeyID: keyID, At: now,
		Step: refusal.step, Class: refusal.class, Names: refusal.names,
		OperationID: domain.AsError(refusal.err).OpID, Message: message,
	}
	wrote, err := d.updateSync(ctx, inst.Sync.Authority, opts, func(s *domain.SyncConfig) {
		s.Refused = &refused
		s.LastFetch = &domain.SyncFetch{At: now, Result: refusal.result, Proxy: via}
		s.LastReached = now
	})
	if wrote {
		d.notify(ctx, events.SyncRefused(inst.Product, refused))
	}
	return report, err
}

// recordFetch records an outcome that applied and refused nothing. An expiry
// is notified when a cycle first finds it.
func (d *Deps) recordFetch(
	ctx context.Context, inst domain.Installation, opts SyncOptions, now domain.Time, outcome domain.SyncOutcome,
	via int,
) error {
	if opts.DryRun {
		return nil
	}
	// Read under the lock, from the record as it stands: another cycle
	// may have recorded the expiry, and notified it, while this waited.
	wasExpired := false
	wrote, err := d.updateSync(ctx, inst.Sync.Authority, opts, func(s *domain.SyncConfig) {
		wasExpired = s.LastFetch != nil && s.LastFetch.Result == domain.SyncExpired
		s.LastFetch = &domain.SyncFetch{At: now, Result: outcome, Proxy: via}
		if outcome != domain.SyncUnreachable {
			s.LastReached = now
		}
	})
	if wrote && outcome == domain.SyncExpired && !wasExpired && inst.Sync.Applied != nil {
		d.notify(ctx, events.SyncExpired(inst.Product, *inst.Sync.Applied))
	}
	return err
}

// updateSync changes the sync record under the lock, from the installation as
// it stands, and reports whether it wrote. Nothing is written when the
// authority was re-pinned meanwhile: what this cycle found belongs to the old
// key, and so is nothing to notify about either.
func (d *Deps) updateSync(
	ctx context.Context, authority domain.AuthorityKeys, opts SyncOptions, change func(*domain.SyncConfig),
) (bool, error) {
	wrote := false
	err := d.withLock(ctx, d.newOpID(), domain.OpTypeConfig, opts.Options, func(ctx context.Context) error {
		inst, err := d.loadInstallation(ctx)
		if err != nil || !slices.Equal(inst.Sync.Authority, authority) {
			return err
		}
		change(&inst.Sync)
		if err := d.saveInstallation(ctx, inst); err != nil {
			return err
		}
		wrote = true
		return nil
	})
	return wrote, err
}

// refuseManagedLocally refuses a local change to a name the release lets an
// authority manage, while this installation follows one (decision 6): the
// authority's next document would set it back. --force proceeds.
func refuseManagedLocally(inst domain.Installation, rel domain.Release, hasRel bool, change ConfigChange, force bool) error {
	if force || !inst.Sync.Enabled || !hasRel {
		return nil
	}
	var managed []string
	for _, section := range []string{"settings", "parameters", "secrets"} {
		for _, name := range changeSection(change, section) {
			if rel.Manifest.Managed.Allows(section, name) {
				managed = append(managed, sectionName(section, name))
			}
		}
	}
	if len(managed) == 0 {
		return nil
	}
	return domain.Usage("%s managed by the authority this installation follows (key %s)",
		strings.Join(managed, ", "), inst.Sync.Authority.KeyID()).
		WithHint("change it in what the authority publishes; --force changes it here, " +
			"until the authority's next document sets it back")
}

// SyncStatusReport is what `sync status` prints: the settings, the watermark
// and the last cycle, with a refusal's own text. Local output, so the text is
// here when the row never carries it (decision 23).
type SyncStatusReport struct {
	Enabled        bool                 `json:"enabled"`
	Target         string               `json:"target,omitempty"`
	AuthorityKeyID string               `json:"authority_key_id,omitempty"`
	Interval       string               `json:"interval"`
	Applied        *domain.SyncDocument `json:"applied,omitempty"`
	Refused        *domain.SyncDocument `json:"refused,omitempty"`
	LastFetch      *domain.SyncFetch    `json:"last_fetch,omitempty"`
	LastReached    domain.Time          `json:"last_reached,omitzero"`

	// AllowRelease and Release are whether a document may name the
	// release, and what became of the one the applied document named.
	AllowRelease string              `json:"allow_release"`
	Release      *domain.SyncRelease `json:"release,omitempty"`

	// AllowManager and Manager are whether a document may name the least
	// morzer the machine runs, and what became of the one a document named.
	AllowManager string              `json:"allow_manager"`
	Manager      *domain.SyncManager `json:"manager,omitempty"`

	// AllowIntervals is whether a document may set the intervals, InForce
	// each a timer reads and where it came from, Intervals what became of
	// the applied document's, as the row reports it, and UnitsPending
	// whether the units still wait to be rewritten for them (RFC 0070).
	AllowIntervals string                     `json:"allow_intervals"`
	InForce        []IntervalStatus           `json:"intervals_in_force,omitempty"`
	Intervals      *domain.FleetSyncIntervals `json:"intervals,omitempty"`
	UnitsPending   bool                       `json:"units_pending,omitempty"`

	// Rewrite is the command that rewrites the units while they wait, as
	// doctor names it: with sudo on a Mac, where only root reaches
	// launchd's jobs.
	Rewrite string `json:"-"`

	// FleetRow is the schema the row is written in for the authority, and
	// what needs a newer one, once the applied document stated the schema
	// the authority reads (#551).
	FleetRow *domain.FleetRowSchema `json:"fleet_row,omitempty"`
}

// SyncStatus reads what sync last did. It changes nothing.
func SyncStatus(ctx context.Context, d *Deps) (SyncStatusReport, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return SyncStatusReport{}, err
	}
	s := inst.Sync
	var fleetRow *domain.FleetRowSchema
	if s.AuthorityFleetSchema() != 0 {
		schema := inst.FleetRowSchema(d.machineRecipient(ctx))
		fleetRow = &schema
	}
	manager := s.Manager
	if manager != nil && manager.State == domain.ManagerPending && !s.ManagerWaits(d.now()) {
		// Nothing rewrites the record once its document lapsed.
		lapsed := *manager
		lapsed.Message = "no longer tried: the document has expired"
		if d.now().Before(lapsed.ExpiresAt.Time) {
			lapsed.Message = "no longer tried: the authority published a newer document"
		}
		manager = &lapsed
	}
	return SyncStatusReport{
		Enabled: s.Enabled, Target: s.Target, AuthorityKeyID: s.Authority.KeyID(),
		Interval: s.SyncInterval().String(),
		Applied:  s.Applied, Refused: s.Refused, LastFetch: s.LastFetch, LastReached: s.LastReached,
		AllowRelease: settings["sync.allow_release"].Read(inst), Release: s.Release,
		AllowManager: settings["sync.allow_manager"].Read(inst), Manager: manager,
		AllowIntervals: settings["sync.allow_intervals"].Read(inst), InForce: intervalStatuses(inst),
		Intervals: inst.IntervalsVerdict(), UnitsPending: s.UnitsPending, Rewrite: d.syncNowCommand(),
		FleetRow: fleetRow,
	}, nil
}

// Summary is the cycle's outcome in one line, and the named release's.
//
// `sync now` prints it to the terminal, and a refusal's names are the
// document's own, so what a terminal acts on rather than prints is dropped, as
// `sync status` drops it, and a newline in one cannot print a second line. The
// report `--json` prints keeps them as written.
func (r SyncReport) Summary() string {
	if r.Result == domain.SyncManagerFirst && r.Manager != nil {
		return release.OneLine(r.managerSummary())
	}
	line := r.documentSummary()
	if r.Step == "" && r.Skipped == "" {
		line += intervalsSummary(r.Intervals, r.DryRun)
	}
	switch rel := r.Release; {
	case rel == nil:
	case rel.State == domain.ReleasePending && rel.Cause == "" && r.DryRun:
		line += "; would stage and install release " + rel.Version
	default:
		line += "; " + rel.Describe()
	}
	if m := r.Manager; m != nil && m.State == domain.ManagerRefused {
		line += "; " + m.Describe()
	}
	return release.OneLine(line)
}

func (r SyncReport) documentSummary() string {
	switch {
	case r.Skipped != "":
		return r.Skipped + "; skipping this tick"
	case r.Step != "":
		line := fmt.Sprintf("desired-state document %d was refused at %s: %s", r.Serial, r.Step, r.Class)
		if len(r.Names) > 0 {
			line += " (" + strings.Join(r.Names, ", ") + ")"
		}
		return line + "; `morzer sync status` shows why"
	}
	switch r.Result {
	case domain.SyncOK:
		switch {
		case r.DryRun:
			return fmt.Sprintf("would apply desired-state document %d", r.Serial)
		case r.NoChange:
			return fmt.Sprintf("applied desired-state document %d: every value already matched", r.Serial)
		}
		return fmt.Sprintf("applied desired-state document %d", r.Serial)
	case domain.SyncCurrent:
		return fmt.Sprintf("nothing newer than desired-state document %d is published", r.Serial)
	case domain.SyncAbsent:
		return "no desired-state document is published for this installation"
	case domain.SyncUnreachable:
		return "the sync target did not answer; nothing changed"
	case domain.SyncBadSignature:
		return fmt.Sprintf("the newest pair (%d) is not a document the authority signed for this installation; "+
			"nothing changed", r.Serial)
	case domain.SyncReplay:
		return fmt.Sprintf("the newest document (%d) is older than the one applied; nothing changed", r.Serial)
	case domain.SyncExpired:
		return fmt.Sprintf("desired-state document %d has expired, and nothing newer is published", r.Serial)
	}
	return string(r.Result)
}

// withSyncRoute is ctx with an observer that keeps the 1-based position of
// the last proxy to carry a request, read back by the function it returns.
func withSyncRoute(ctx context.Context) (context.Context, func() int) {
	var position atomic.Int32
	ctx = ports.WithProxyObserver(ctx, func(p int, _ string, _ bool) { position.Store(int32(p)) }) //nolint:gosec // a list of proxies is short
	return ctx, func() int { return int(position.Load()) }
}
