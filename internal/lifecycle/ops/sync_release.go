package ops

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// The release a document names (RFC 0068).
//
// A cycle judges the document's `release` before its configuration is
// applied, and stages the named version then, so the configuration's names
// that only that release manages wait for it as pending values (decision 13).
// The verdict commits with the serial in the configuration's record step,
// and a refused release refuses that section alone (decision 14). An
// accepted one is installed after the configuration, through `update --to`
// naming the channel (decision 5), and what became of it is written under
// the lock. One held back is tried again on every tick while its document is
// in force.
//
// The checks run in one order, which decides the class a release failing two
// of them reports: not-allowed; installed or older; no-backup; staged, then
// not-offered and index-expired; the configuration; then what holds it back
// (stopped, waiting, drift); the gate; upgrade-from; and update's own
// refusals before the engine runs, as preflight.

// releaseRefusal is a named install refused under the update's lock, with the
// class it is reported as.
type releaseRefusal struct {
	class string
	err   error

	// opID is the update the refusal names, as a serial's earlier one.
	opID string
}

func (r *releaseRefusal) Error() string { return r.err.Error() }
func (r *releaseRefusal) Unwrap() error { return r.err }

// judgeRelease is the verdict on a document's `release` before its
// configuration is applied: refused with its class, held, installed already,
// or accepted, which is pending with no cause. Nil when it names none. A dry
// run stages nothing, so it decides only what needs no fetch.
func (d *Deps) judgeRelease(
	ctx context.Context, inst domain.Installation, named *DesiredRelease, opts SyncOptions,
) (*domain.SyncRelease, error) {
	if named == nil {
		return nil, nil
	}
	verdict := &domain.SyncRelease{Version: named.Version, Hold: named.Hold, State: domain.ReleasePending}
	refuse := func(class string, err error) (*domain.SyncRelease, error) {
		verdict.State, verdict.Class = domain.ReleaseRefused, class
		if err != nil {
			verdict.Message = d.redacted(err)
		}
		return verdict, nil
	}
	if !inst.Sync.AllowsRelease() {
		return refuse(domain.ReleaseNotAllowed, nil)
	}
	if named.Hold {
		verdict.State = domain.ReleaseHeld
		return verdict, nil
	}
	want, err := domain.ParseVersion(named.Version)
	if err != nil {
		return nil, err
	}
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return nil, err
	}
	switch {
	case !current.IsZero() && current.Version.Equal(want):
		// Whatever the channel offers now (decision 8).
		verdict.State = domain.ReleaseInstalled
		return verdict, nil
	case !current.IsZero() && want.LessThan(current.Version):
		return refuse(domain.ReleaseOlder, nil)
	case inst.Policy.SkipBackupBeforeUpdate:
		return refuse(domain.ReleaseNoBackup, nil)
	case opts.DryRun:
		return verdict, nil
	}

	// Staged as the timer stages, from the machine's own channel, so the
	// vendor's signature, the index and the digest decide what exists
	// (decision 2). A registry that does not answer is this machine's own
	// failure, and the release waits for the next tick.
	follow, err := FollowChannel(ctx, d, FollowChannelOptions{Options: opts.Options})
	switch {
	case errors.Is(err, domain.ErrLocked):
		return nil, err
	case err != nil && follow.Candidate.Refused == "":
		verdict.Cause, verdict.Message = domain.ReleaseUnreachable, d.redacted(err)
		return verdict, nil
	}
	candidate, cerr := d.State.UpdateCandidate(ctx)
	if cerr != nil {
		return nil, cerr
	}
	switch {
	case !candidate.IsStaged() && candidate.Refused != "" && candidate.IndexSequence != 0:
		return refuse(domain.ReleaseIndexExpired, errors.New(candidate.Refused))
	case !candidate.IsStaged() && candidate.NeedsManager == want.String():
		// Before not-offered: the channel offers it, to a newer manager.
		return refuse(domain.ReleaseUpgradeFrom, errors.New(candidate.Refused))
	case !candidate.IsStaged() || !candidate.Version.Equal(want):
		// Only the channel's current release (decision 16): one it
		// has moved past, one older than staged, or one it never
		// offered. A bundle that does not verify is not offered
		// either, as its refusal says.
		var why error
		if candidate.Refused != "" {
			why = errors.New(candidate.Refused)
		}
		return refuse(domain.ReleaseNotOffered, why)
	}
	if held := d.heldForIndex(inst, candidate); held != "" {
		return refuse(domain.ReleaseIndexExpired, errors.New(held))
	}
	return verdict, nil
}

// installNamed installs an accepted release, or says what held it back or
// refused it. Nil when the lock was held by another operation: nothing is
// recorded, and the next tick tries again.
func (d *Deps) installNamed(
	ctx context.Context, opts SyncOptions, accepted domain.SyncRelease,
) (*domain.SyncRelease, error) {
	out := accepted
	out.Class, out.Cause, out.Message, out.OperationID = "", "", "", ""
	hold := func(cause, why string) (*domain.SyncRelease, error) {
		out.State, out.Cause, out.Message = domain.ReleasePending, cause, why
		return &out, nil
	}
	refuse := func(class string, err error) (*domain.SyncRelease, error) {
		out.State, out.Class = domain.ReleaseRefused, class
		if err != nil {
			out.Message = d.redacted(err)
		}
		return &out, nil
	}

	inst, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return nil, err
	}
	candidate, err := d.State.UpdateCandidate(ctx)
	if err != nil {
		return nil, err
	}
	// Held back as the timer's own install is (decision 7).
	if inst.Stopped != nil {
		return hold(domain.ReleaseStopped, inst.Stopped.Describe())
	}
	if err := d.refuseOpenIntervention(ctx); err != nil {
		return hold(domain.ReleaseWaiting, d.redacted(err))
	}
	if held := d.heldForDrift(ctx, inst); held != "" {
		return hold(domain.ReleaseDrift, held)
	}
	if candidate.IsStaged() {
		if held := d.heldForExisting(ctx, inst, candidate.Root); held != "" {
			return hold(domain.ReleaseDrift, held)
		}
	}
	if !candidate.IsStaged() || candidate.Version.String() != accepted.Version {
		// Replaced since the cycle staged it, by another poll.
		return refuse(domain.ReleaseNotOffered, nil)
	}

	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return nil, err
	}
	target, err := release.Load(candidate.Root)
	if err != nil {
		return nil, err
	}
	if !current.IsZero() {
		installed, err := d.resolveCurrentRelease(ctx, current)
		if err != nil {
			return nil, err
		}
		// The timer's gate, unless the operator lifted it (decision 6).
		// The signature half holds by sync.allow_release's own rule, and
		// the backup half was refused as no-backup already.
		if inst.Sync.AllowRelease != domain.AllowReleaseUngated {
			gate := domain.AssessUnattended(installed.Manifest.EffectiveCompatibility(inst.RuntimeName()),
				target.Manifest.EffectiveCompatibility(inst.RuntimeName()), inst)
			if !gate.OK {
				return refuse(domain.ReleaseGate, errors.New(strings.Join(gate.Reasons, "; ")))
			}
		}
		if report := domain.CheckUpgrade(current.Version, target.Version(),
			target.Manifest.EffectiveCompatibility(inst.RuntimeName()),
			d.ManagerVersion, current.SchemaAtInstall); !report.OK {
			return refuse(domain.ReleaseUpgradeFrom, errors.New(strings.Join(report.Problems, "; ")))
		}
	}

	unattended := opts.Options
	unattended.Unattended = true
	result, err := Update(ctx, d, UpdateOptions{
		Options: unattended, To: accepted.Version, Channel: channelKey(inst.Update.Channel),
		named: &domain.AttestedDesiredState{
			Serial: accepted.Serial, Digest: accepted.Digest, AuthorityKeyID: accepted.AuthorityKeyID,
		},
		namedMode: inst.Sync.AllowRelease,
	})
	out.OperationID = result.Record.ID
	var refusal *releaseRefusal
	switch {
	case err == nil:
		out.State = domain.ReleaseInstalled
		return &out, nil
	case errors.Is(err, domain.ErrLocked), errors.Is(err, errNamedSuperseded):
		// Nothing to record: the lock is another operation's, or a newer
		// document owns the release now and has its own outcome.
		return nil, nil
	case errors.As(err, &refusal):
		if refusal.opID != "" {
			out.OperationID = refusal.opID
		}
		return refuse(refusal.class, err)
	case result.Record.ID == "":
		return refuse(domain.ReleasePreflight, err)
	}
	// Ran and did not finish: rolled back, or waiting for a person. Not
	// tried again under this serial (decision 9).
	return refuse(domain.ReleaseFailed, err)
}

// refuseNamedMoved is the named install's check under the update's lock: the
// machine still lets a document name its release, and the staged candidate is
// still the named version, from the channel followed now (decision 5). The
// cycle's own poll is what the channel offered; one that landed while the
// install waited for the lock has the last word.
//
// It is also where a serial is tried once (decision 9), from the journal, so
// an outcome a crash lost does not run the update again, nor does a second
// cycle that judged it alongside the first; and where a gate decided under
// another sync.allow_release than now's sends the release back to the next
// cycle.
func (d *Deps) refuseNamedMoved(
	ctx context.Context, staged domain.Release, channel string, doc domain.AttestedDesiredState, mode string,
) error {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return err
	}
	if !inst.Sync.AllowsRelease() {
		return &releaseRefusal{class: domain.ReleaseNotAllowed, err: domain.ValidationError(nil,
			"sync.allow_release was turned off, so the release the authority named is not installed")}
	}
	if r := inst.Sync.Release; r == nil || r.Serial != doc.Serial || r.AuthorityKeyID != doc.AuthorityKeyID ||
		r.Version != staged.Version().String() || !inst.Sync.ReleaseInForce(d.now()) ||
		inst.Sync.AllowRelease != mode {
		return errNamedSuperseded
	}
	// The pre-update backup is required on this path (decision 23), and
	// skipping it may have been set since the release was judged.
	if inst.Policy.SkipBackupBeforeUpdate {
		return &releaseRefusal{class: domain.ReleaseNoBackup, err: domain.ValidationError(nil,
			"policy.skip_backup_before_update was set, so the release the authority named is not installed")}
	}
	ran, err := d.namedUpdateRan(ctx, doc)
	if err != nil {
		return err
	}
	if ran != nil {
		return &releaseRefusal{class: domain.ReleaseFailed, opID: ran.ID, err: domain.ValidationError(nil,
			"%s, the update document %d named, ended %s, and a serial is tried once", ran.ID, doc.Serial, ran.Status)}
	}
	candidate, err := d.State.UpdateCandidate(ctx)
	if err != nil {
		return err
	}
	if !candidate.IsStaged() || !candidate.Version.Equal(staged.Version()) ||
		candidate.SourceRef != channel || channelKey(inst.Update.Channel) != channel {
		return &releaseRefusal{class: domain.ReleaseNotOffered, err: domain.ValidationError(nil,
			"the channel no longer offers %s, so the release the authority named is not installed", staged.Version())}
	}
	return nil
}

// errNamedSuperseded stops a named install whose document no longer owns the
// release by the time the update holds the lock: a newer one replaced or
// lifted it, or it expired; or whose gate was decided under another
// sync.allow_release, which the next cycle judges again.
var errNamedSuperseded = errors.New("the document that named the release no longer owns it")

// refuseAuthorityOwned refuses the update timer's install, under the update's
// lock, while the authority owns the release: a document applied while the
// tick staged has the last word, as the index has (RFC 0068 decision 15).
func (d *Deps) refuseAuthorityOwned(ctx context.Context, staged domain.Release) error {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return err
	}
	if inst.Sync.ReleaseInForce(d.now()) {
		return domain.ValidationError(nil,
			"the authority this installation follows took its release while the tick ran, so %s is not installed",
			staged.Version())
	}
	return nil
}

// namedUpdateRan is the update a document's serial already ran, from the
// journal, nil when none did.
func (d *Deps) namedUpdateRan(ctx context.Context, named domain.AttestedDesiredState) (*domain.OperationRecord, error) {
	recs, err := d.State.Operations(ctx, ports.Filter{})
	if err != nil {
		return nil, err
	}
	serial := strconv.FormatInt(named.Serial, 10)
	for _, rec := range recs {
		if rec.Type == domain.OpTypeUpdate && rec.Flags["document_serial"] == serial &&
			rec.Flags["document_authority_key_id"] == named.AuthorityKeyID {
			return &rec, nil
		}
	}
	return nil, nil
}

// documentFromFlags is the document a journalled update names, nil for none.
func documentFromFlags(flags map[string]string) *domain.AttestedDesiredState {
	serial, err := strconv.ParseInt(flags["document_serial"], 10, 64)
	if err != nil {
		return nil
	}
	return &domain.AttestedDesiredState{
		Serial: serial, Digest: flags["document_digest"], AuthorityKeyID: flags["document_authority_key_id"],
	}
}

// releaseCycle judges a release, and installs an accepted one; a dry run
// installs nothing. Returns what to record, nil for nothing.
func (d *Deps) releaseCycle(
	ctx context.Context, opts SyncOptions, verdict *domain.SyncRelease,
) (*domain.SyncRelease, error) {
	if verdict == nil || opts.DryRun || verdict.State != domain.ReleasePending || verdict.Cause != "" {
		return verdict, nil
	}
	return d.installNamed(ctx, opts, *verdict)
}

// recordRelease writes what became of the named release, under the lock, only
// over the document it belongs to: a newer one applied meanwhile has its own.
// Reports whether the record changed.
func (d *Deps) recordRelease(ctx context.Context, authority domain.AuthorityKeys, opts SyncOptions, outcome domain.SyncRelease) (bool, error) {
	changed := false
	_, err := d.updateSync(ctx, authority, opts, func(s *domain.SyncConfig) {
		r := s.Release
		if r == nil || r.Serial != outcome.Serial || r.AuthorityKeyID != outcome.AuthorityKeyID {
			return
		}
		changed = r.State != outcome.State || r.Class != outcome.Class || r.Cause != outcome.Cause
		if !changed {
			// When it reached this state, which a retry that found it
			// unchanged does not move.
			outcome.At = r.At
		}
		s.Release = &outcome
	})
	return changed, err
}

// retryRelease is a tick's second look at a release its document left
// pending, while that document is in force (decision 7): judged again, as
// the channel may have moved, and installed once nothing holds it back.
func (d *Deps) retryRelease(ctx context.Context, opts SyncOptions) (*domain.SyncRelease, bool, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return nil, false, err
	}
	r := inst.Sync.Release
	if !inst.Sync.Enabled || opts.DryRun || r == nil || r.State != domain.ReleasePending ||
		!inst.Sync.ReleaseInForce(d.now()) {
		return nil, false, nil
	}
	verdict, err := d.judgeRelease(ctx, inst, &DesiredRelease{Version: r.Version}, opts)
	if err != nil || verdict == nil {
		return nil, false, err
	}
	stamp(verdict, *r, domain.NewTime(d.now()))
	outcome, err := d.releaseCycle(ctx, opts, verdict)
	if err != nil || outcome == nil {
		return nil, false, err
	}
	changed, err := d.recordRelease(ctx, inst.Sync.Authority, opts, *outcome)
	return outcome, changed, err
}

// stamp gives a verdict the document it belongs to, and when it was reached.
func stamp(verdict *domain.SyncRelease, doc domain.SyncRelease, at domain.Time) {
	verdict.Serial, verdict.AuthorityKeyID, verdict.Digest, verdict.At = doc.Serial, doc.AuthorityKeyID, doc.Digest, at
}

// redacted is an error's text, as kept locally for `sync status`.
func (d *Deps) redacted(err error) string {
	message := err.Error()
	if d.Redactor != nil {
		message = d.Redactor.Apply(message)
	}
	return message
}
