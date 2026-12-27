package ops

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"syscall"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/lifecycle/preflight"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// FollowChannelOptions are the inputs to one poll of a channel.
type FollowChannelOptions struct {
	Options

	// Ref overrides the configured channel. Empty follows what the
	// installation records.
	Ref string

	// Explicit marks a poll an operator asked for by name, which is its own
	// authorisation -- the same rule `update --check` follows. A timer
	// leaves it false and is gated by `update.check`.
	Explicit bool

	// ForgetIndex forgets the channel's accepted index before the poll, for
	// a vendor who stopped publishing one (RFC 0037 decision 25).
	ForgetIndex bool
}

// FollowChannelResult is what one poll found.
type FollowChannelResult struct {
	// Ref is the channel that was read.
	Ref string `json:"ref"`

	// UpstreamDigest is what it points at now.
	UpstreamDigest string `json:"upstream_digest"`

	// Moved is true when that differs from what was last seen. False is the
	// overwhelmingly common answer and the cheap one: a peek and nothing
	// else.
	Moved bool `json:"moved"`

	// Candidate is what the poll left behind: a staged release, or a
	// recorded refusal. Zero when the channel had not moved.
	Candidate domain.UpdateCandidate `json:"candidate,omitzero"`

	// Notes are the incoming release's notes, when it ships any. Read from
	// the staged bundle, so they exist only once something was staged.
	Notes string `json:"-"`

	// Index is what the poll found of the channel's signed index. Absent
	// when the channel has none and never had.
	Index *ChannelIndexView `json:"index,omitempty"`

	// ForgotIndex is the sequence of the accepted index `--forget-index`
	// forgot, zero when it forgot none.
	ForgotIndex int64 `json:"forgot_index,omitempty"`

	// WouldForgetIndex is the sequence a plan with `--forget-index` would
	// forget: the plan forgets nothing, and polls as if it had.
	WouldForgetIndex int64 `json:"would_forget_index,omitempty"`

	// runs is the release this machine runs, where the channel turned out to
	// point at that one: nothing moved, but the summary says why.
	runs domain.Version
}

// Summary renders the outcome for a human.
func (r FollowChannelResult) Summary() string {
	switch {
	case r.ForgotIndex != 0:
		return fmt.Sprintf("forgot the index accepted under sequence %d; %s", r.ForgotIndex, r.outcome())
	case r.WouldForgetIndex != 0:
		return fmt.Sprintf("would forget the index accepted under sequence %d; %s", r.WouldForgetIndex, r.outcome())
	}
	return r.outcome()
}

func (r FollowChannelResult) outcome() string {
	switch {
	case !r.runs.IsZero():
		return fmt.Sprintf("%s points at %s, which is installed; nothing to stage", r.Ref, r.runs)
	case !r.Moved:
		return fmt.Sprintf("%s is unchanged; nothing to stage", r.Ref)
	case r.Candidate.IsZero():
		// Moved, with no candidate: a plan. The version is unknown
		// because finding it out is the download a plan declines.
		return fmt.Sprintf("%s has moved; a real run would fetch and stage it", r.Ref)
	case r.Candidate.IsStaged():
		return fmt.Sprintf("staged %s, not installed -- `morzer update --to %s` applies it",
			r.Candidate, r.Candidate.Version)
	default:
		return fmt.Sprintf("%s moved, and its bundle was refused: %s",
			r.Ref, r.Candidate.Refused)
	}
}

// FollowChannel reads a channel and stages what it points at.
//
// The shape of the operation is the point: **peek, then decide, then fetch**.
// A channel is watched on a timer, so the common case -- nothing has changed --
// must cost one manifest request and no bundle. RFC 0016 §5.2 originally priced
// a tick at "one Resolve"; resolving an OCI reference downloads the layer to
// compute a content digest, so a poll built that way would pull the whole
// release every tick to find out it already had it. ports.ChannelPeeker exists
// for that reason and the difference is measured, not asserted.
//
// It stages and stops. Installing is a separate decision with downtime attached,
// and moving the network, the credentials and the verification off the human's
// critical path is most of the value here while carrying nearly none of the
// risk.
func FollowChannel(ctx context.Context, d *Deps, opts FollowChannelOptions) (FollowChannelResult, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return FollowChannelResult{}, err
	}

	ref := opts.Ref
	if ref == "" {
		ref = inst.Update.Channel
	}
	if ref == "" {
		return FollowChannelResult{}, domain.ValidationError(domain.ErrNotFound,
			"this installation follows no channel").
			WithHint("set one with `morzer config set update.channel=" +
				"oci://registry.example/demo/bundle:stable`, or pass a reference")
	}

	// The same consent rule the check follows: an operator typing the
	// command is the authorisation, and an unprompted run needs the setting.
	// A poll contacts the vendor's registry, which for a self-hosted product
	// is a phone-home nobody agreed to.
	if !inst.Update.CheckAllowed(opts.Explicit) {
		return FollowChannelResult{}, domain.ValidationError(domain.ErrUnsupported,
			"update checking is not enabled on this installation").
			WithHint("following a channel contacts the vendor's registry; enable it " +
				"with `morzer config set update.check=true`")
	}

	parsed, err := ports.ParseRef(ref)
	if err != nil {
		return FollowChannelResult{}, err
	}
	peeker, ok := d.Source.(ports.ChannelPeeker)
	if !ok {
		return FollowChannelResult{}, domain.Internal(nil,
			"the configured release source cannot follow a channel")
	}

	channel := ports.RedactRefCredentials(ref)
	var forgot, wouldForget int64
	if opts.ForgetIndex {
		if forgot, err = d.forgetChannelIndex(ctx, opts.Options, inst, channel); err != nil {
			return FollowChannelResult{Ref: channel}, err
		}
		if opts.DryRun {
			forgot, wouldForget = 0, forgot
		}
	}

	state, err := peeker.Peek(ctx, parsed)
	if err != nil {
		return FollowChannelResult{}, err
	}

	result := FollowChannelResult{
		Ref:            channel,
		UpstreamDigest: state.UpstreamDigest,
		ForgotIndex:    forgot,

		WouldForgetIndex: wouldForget,
	}

	// The index on every poll, before the unmoved return: a frozen channel
	// is one that never moves, so a check made only when it moves would
	// never see one (RFC 0037 decision 17).
	record, err := d.pollChannelIndex(ctx, opts.Options, inst, parsed, channel, state.UpstreamDigest,
		wouldForget != 0)
	if err != nil {
		return result, err
	}
	result.Index = channelIndexView(record, d.now())

	seen, err := d.lastSeenUpstream(ctx, judgedIndex(inst, record, d.now()))
	if err != nil {
		return FollowChannelResult{}, err
	}
	if state.UpstreamDigest == seen {
		// The assertion that makes a five-minute cadence affordable:
		// an unmoved tag ends here, having transferred a manifest.
		return result, nil
	}
	result.Moved = true

	// A plan stops here. Staging fetches a bundle into the release store and
	// writes a record the next tick reads -- both are changes to the
	// machine, and a --dry-run that made them would be the one command in
	// this program that lies about what it does.
	//
	// What it can honestly report is that the channel has moved. The version
	// behind it is not knowable without the download this is declining to
	// do.
	if opts.DryRun {
		return result, nil
	}

	// Everything past this point writes to the machine -- a bundle into the
	// release store, a record the next tick reads -- so it happens under the
	// deployment lock, like every other operation that does. The peek above
	// deliberately stays outside it: the overwhelmingly common tick finds
	// nothing and must never queue behind a running apply.
	//
	// The seen check is made again inside, because the answer can have
	// changed while the lock was being waited on. Without it an operator's
	// `update --stage` and a timer tick that peeked at the same moment both
	// fetch the same bundle and each overwrite the other's record.
	var staged domain.Release
	err = d.withLock(ctx, d.newOpID(), domain.OpTypeRelease, opts.Options,
		func(ctx context.Context) error {
			// Read again, as the seen check is: another poll may have
			// accepted a newer index while this one waited.
			records, err := d.channelIndexRecords()
			if err != nil {
				return err
			}
			judged := judgedIndex(inst, records[channel], d.now())
			seen, err := d.lastSeenUpstream(ctx, judged)
			if err != nil {
				return err
			}
			if state.UpstreamDigest == seen {
				result.Moved = false
				return nil
			}
			staged, err = d.stageUnderLock(ctx, state, &result, judged)
			return err
		})
	if err != nil {
		return result, err
	}
	if !result.Moved || result.Candidate.IsZero() {
		return result, nil
	}

	result.Notes = release.Notes(staged)
	d.notify(ctx, events.UpdateStaged(staged.Name(), staged.Version().String(),
		result.Ref, release.NotesSummary(result.Notes)))
	return result, nil
}

// stageUnderLock fetches what the channel points at and records the outcome.
//
// Split out so the lock's scope is one statement rather than the body of
// FollowChannel: what must be serialised is the fetch and the record, and a
// reader should be able to see where that begins and ends.
func (d *Deps) stageUnderLock(
	ctx context.Context, state ports.ChannelState, result *FollowChannelResult, judged *domain.AcceptedIndex,
) (domain.Release, error) {
	candidate := domain.UpdateCandidate{
		SchemaVersion:  domain.UpdateCandidateSchemaVersion,
		SourceRef:      result.Ref,
		UpstreamDigest: state.UpstreamDigest,
		SeenAt:         domain.NewTime(d.now()),
	}

	// Read before staging, and returned rather than recorded: a marks file
	// this machine cannot read is not the channel refusing anything, and a
	// recorded refusal would keep the release out after the file is fixed.
	marks, err := d.channelMarks()
	if err != nil {
		return domain.Release{}, err
	}
	rel, stageErr := d.stageCandidate(ctx, state.Pinned, result.Ref, marks, judged)
	if errors.Is(stageErr, errRunsAlready) {
		// Nothing is refused: a machine installed from a file learns what
		// its release is upstream, or a vendor pushed the same bundle again.
		return domain.Release{}, d.adoptUpstream(ctx, state.UpstreamDigest, result)
	}
	if stageErr != nil && transientStaging(stageErr) {
		// The transport's failure or this machine's, not the artifact's:
		// the next attempt need not repeat it, so nothing is recorded and
		// the next poll fetches again (#502).
		return domain.Release{}, stageErr
	}
	if stageErr != nil {
		// A refusal is recorded, not merely returned. The tag will still
		// point here on the next tick, and a poll that remembered only
		// its successes would re-download this bundle every tick forever
		// to reach the same refusal.
		candidate.Refused = domain.AsError(stageErr).Message
		candidate.RefusedBy = d.ManagerVersion.String()
		if needs, ok := errors.AsType[*release.NeedsManagerError](stageErr); ok {
			candidate.NeedsManager = needs.Version
		}
		if errors.Is(stageErr, errIndexDisagrees) {
			// Looked at again once another index is accepted, as a
			// vendor who moved the tag before re-signing will do
			// (RFC 0037 decision 29).
			candidate.IndexSequence = judged.Sequence
		}
		if err := d.State.SetUpdateCandidate(ctx, candidate); err != nil {
			return domain.Release{}, err
		}
		result.Candidate = candidate
		return domain.Release{}, stageErr
	}

	// The mark first: a crash between the two writes leaves a raised mark
	// and no candidate, which the next poll restages, and never a staged
	// candidate whose channel forgot it delivered it (RFC 0037 decision 15).
	if err := d.raiseChannelMark(result.Ref, rel.Version()); err != nil {
		return domain.Release{}, err
	}

	candidate.Name = rel.Name()
	candidate.Version = rel.Version()
	candidate.Digest = rel.Digest
	candidate.Root = rel.Root
	if err := d.State.SetUpdateCandidate(ctx, candidate); err != nil {
		return domain.Release{}, err
	}

	result.Candidate = candidate
	return rel, nil
}

// errRunsAlready marks a channel that points at the very release this machine runs.
var errRunsAlready = errors.New("the channel points at the installed release")

// adoptUpstream records, on the release that runs, what the channel calls it, so the
// next poll finds the tag unmoved and fetches nothing. A release staged before is what
// the vendor took back, and is no longer offered.
func (d *Deps) adoptUpstream(ctx context.Context, digest string, result *FollowChannelResult) error {
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return err
	}
	current.UpstreamDigest = digest
	if current.SourceRef == "" {
		current.SourceRef = result.Ref
	}
	if err := d.State.SetCurrentRelease(ctx, current); err != nil {
		return err
	}
	// Second: a crash between the two leaves the old candidate, and the poll
	// comes back here.
	if err := d.State.ClearUpdateCandidate(ctx); err != nil {
		return err
	}
	result.Moved, result.runs = false, current.Version
	return nil
}

// refusedWhatRuns says a recorded refusal is what 0.29.0 and older made of a channel
// that points at the installed release, which refuses nothing.
func refusedWhatRuns(refused string) bool {
	return strings.HasPrefix(refused, "the channel now points at ") && strings.HasSuffix(refused, ", which is already installed")
}

// transientStaging reports a staging failure that is the transport's or this
// machine's own: a registry that could not be reached or answered with a
// server error, a download cut off, retries spent on either (the HTTPS
// source keeps the cause), a download cancelled, a store this machine could
// not write, whether atomicfs says so or the extraction's own write failed
// on a full, read-only or failing disk, or a context that ended. Every other
// failure is the artifact's, and recorded. Enumerated this way round so a
// kind nobody listed keeps the refusal it always had, rather than a bundle
// downloaded every tick.
func transientStaging(err error) bool {
	for _, kind := range []error{
		domain.ErrRuntime, domain.ErrInternal, domain.ErrInstallation, domain.ErrInterrupted,
		context.Canceled, context.DeadlineExceeded,
		syscall.ENOSPC, syscall.EDQUOT, syscall.EROFS, syscall.EIO,
	} {
		if errors.Is(err, kind) {
			return true
		}
	}
	return false
}

// lastSeenUpstream is what this machine has already decided about.
//
// The candidate first and the installed release second, because the candidate is
// the more recent decision: a staged 1.4.0 and an installed 1.3.0 both came from
// this channel, and the question a poll asks is "is there anything I have not
// seen", not "is there anything newer than what is running".
//
// An empty answer means unknown -- a release installed from a path, or from
// before this was recorded -- and unknown is treated as moved. That costs one
// fetch and then records an answer, which is the right direction: the
// alternative is a machine that never notices its channel again.
//
// judged is the channel index the tag is judged against now. A refusal judged
// against another one, or against one that no longer judges, is looked at
// again (RFC 0037 decision 29).
func (d *Deps) lastSeenUpstream(ctx context.Context, judged *domain.AcceptedIndex) (string, error) {
	candidate, err := d.State.UpdateCandidate(ctx)
	if err != nil {
		return "", err
	}
	if !candidate.IsZero() {
		outdated, err := d.refusalOutdated(candidate)
		if err != nil {
			return "", err
		}
		if outdated || indexRefusalOutdated(candidate, judged) || refusedWhatRuns(candidate.Refused) {
			// Unknown, so the channel is looked at again.
			return "", nil
		}
		return candidate.UpstreamDigest, nil
	}

	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return "", err
	}
	return current.UpstreamDigest, nil
}

// indexRefusalOutdated reports a refusal made against a channel index that no
// longer judges the tag: a newer one was accepted, or it expired or was
// forgotten.
func indexRefusalOutdated(candidate domain.UpdateCandidate, judged *domain.AcceptedIndex) bool {
	if candidate.Refused == "" || candidate.IndexSequence == 0 {
		return false
	}
	return judged == nil || judged.Sequence != candidate.IndexSequence
}

// adoptStagedCandidate carries the channel's facts onto the release record.
//
// This is the only place a release acquires an upstream digest, and it is here
// rather than in the update options because `update --to 1.4.0` on a staged
// candidate is an operator installing what the poll fetched -- the ref and the
// digest are already recorded, and asking them to re-supply what the machine
// knows would be the manager forgetting on purpose.
//
// A failure to read the candidate is not a failure to record the release. The
// candidate is derived state whose whole cost of loss is one fetch; the release
// pointer is what the deployment is.
func (d *Deps) adoptStagedCandidate(ctx context.Context, record *domain.ReleaseRecord) {
	candidate, err := d.State.UpdateCandidate(ctx)
	if err != nil || !candidate.IsStaged() || !candidate.Version.Equal(record.Version) {
		return
	}
	record.UpstreamDigest = candidate.UpstreamDigest
	if record.SourceRef == "" {
		record.SourceRef = candidate.SourceRef
	}
}

// retireStagedCandidate forgets a candidate that is no longer waiting.
//
// Installed is the obvious case. Superseded is the one worth stating: an
// operator who installs 1.5.0 by hand while 1.4.0 sits staged has answered the
// question the candidate was asking, and leaving it would have `status` offering
// an older release as though it were the next one.
//
// A candidate *newer* than what just became current survives -- that is a
// rollback, or an update to something else while the newer one still waits.
func (d *Deps) retireStagedCandidate(ctx context.Context, record domain.ReleaseRecord) error {
	candidate, err := d.State.UpdateCandidate(ctx)
	if err != nil {
		// Returned rather than swallowed, and the caller decides what it
		// is worth: mid-converge it is a warning, because the record it
		// could not read cannot be allowed to outrank the release that
		// was just installed.
		return err
	}
	if candidate.IsZero() {
		return nil
	}

	// A *refusal* is not retired by anything an operator installs. It
	// records which upstream digest was already judged unusable, and
	// clearing it would have the next poll re-download that bundle to reach
	// the same refusal -- which is the whole reason refusals are recorded.
	// Its Version is zero, so without this it would look like a candidate
	// older than everything and be cleared by every `apply`.
	if !candidate.IsStaged() {
		return nil
	}
	if candidate.Version.GreaterThan(record.Version) {
		return nil
	}
	return d.State.ClearUpdateCandidate(ctx)
}

// stageCandidate resolves, fetches and verifies the bundle a channel points at.
//
// The reference is the pinned one from the peek, never the tag. A channel is a
// tag that exists to move, so a fetch addressed by tag can bring down a
// different bundle from the one the decision was made about -- a window that is
// tolerable when a human typed a reference seconds ago, and not when a loop is
// watching something built to change (RFC 0016 decision 22).
func (d *Deps) stageCandidate(
	ctx context.Context, pinned ports.Ref, channel string, marks domain.ChannelMarks, judged *domain.AcceptedIndex,
) (domain.Release, error) {
	resolved, err := d.Source.Resolve(ctx, pinned)
	if err != nil {
		return domain.Release{}, err
	}

	// The tag and its index, read at different moments, must not combine
	// into a release neither named (RFC 0037 decision 10). Compared by the
	// content digest Resolve computed, never the registry's.
	if judged != nil && !atomicfs.SameDigest(judged.Release.Digest, resolved.Digest) {
		return domain.Release{}, indexDisagrees(resolved, judged)
	}

	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return domain.Release{}, err
	}
	if !current.IsZero() && resolved.Version.LessThan(current.Version) {
		// A channel that moved backwards is a vendor pulling a release,
		// and the answer is not to quietly downgrade a running machine.
		// It has to stop here: `update` only warns about a backwards move
		// (domain.CheckUpgrade), so a candidate staged here would be
		// installed by the next tick allowed to apply.
		return domain.Release{}, domain.ValidationError(nil,
			"the channel points at %s, older than the installed %s",
			resolved.Version, current.Version).
			WithHint("a channel that moved backwards usually means a release was " +
				"withdrawn; `morzer rollback` is how a machine goes back")
	}
	if !current.IsZero() && current.Version.Equal(resolved.Version) {
		if atomicfs.SameDigest(current.Digest, resolved.Digest) {
			// There is nothing to stage, and nothing wrong.
			return domain.Release{}, errRunsAlready
		}
		return domain.Release{}, domain.ValidationError(domain.ErrDigestMismatch,
			"the channel published %s again with different content", resolved.Version).
			WithHint("a version is immutable; a vendor iterating should publish a " +
				"prerelease (1.4.1-dev.7.gabc1234) rather than republishing one")
	}

	// The channel's own history: it delivered something newer than this
	// before, even if that release was never installed here.
	if err := refuseBelowMark(marks, channel, resolved.Version); err != nil {
		return domain.Release{}, err
	}

	if resolved.Version.Prerelease() != "" {
		inst, err := d.loadInstallation(ctx)
		if err != nil {
			return domain.Release{}, err
		}
		if !inst.IsDev() {
			// Not a refusal of the channel, a refusal of this
			// artefact: a vendor whose stable tag briefly points at
			// a build has not reconfigured the customer's machine.
			return domain.Release{}, domain.ValidationError(nil,
				"the channel points at the prerelease %s, and this is not a sandbox",
				resolved.Version).
				WithHint("prerelease versions are admissible on an installation " +
					"created with `--mode dev`")
		}
	}

	rel, _, err := FetchIntoStore(ctx, d, pinned, resolved)
	if err != nil {
		return domain.Release{}, err
	}
	return rel, nil
}

// indexDisagrees is the refusal of a bundle the channel's index does not name.
func indexDisagrees(resolved ports.ResolvedRelease, judged *domain.AcceptedIndex) error {
	what := fmt.Sprintf("the channel points at %s, and its index (sequence %d) names %s",
		resolved.Version, judged.Sequence, judged.Release.Version)
	if resolved.Version.Equal(judged.Release.Version) {
		what = fmt.Sprintf("the channel points at %s with other content than its index (sequence %d) names",
			resolved.Version, judged.Sequence)
	}
	return domain.ValidationError(errIndexDisagrees, "%s", what).
		WithHint("a vendor who moves the tag re-signs the index next, and the release is fetched again " +
			"once they do; a tag that stays apart from its index is what holding a channel back looks like")
}

// UnattendedOptions are the inputs to one scheduled tick.
type UnattendedOptions struct {
	Options
}

// UnattendedResult is what the tick did.
type UnattendedResult struct {
	// Follow is the channel poll that opened it. Reported whatever
	// happened next, because "the tag has not moved" is the answer on most
	// ticks and the one that says the machine is watching at all.
	Follow FollowChannelResult `json:"follow"`

	// Applied is true when a release was installed without a human.
	Applied bool `json:"applied"`

	// Assessment is why not, when a release was staged and left alone. Zero
	// when nothing was waiting.
	Assessment domain.UnattendedAssessment `json:"assessment,omitzero"`

	// Staged is the staged release the tick judged, whether this poll or an
	// earlier one staged it. Zero when nothing was waiting. Follow carries a
	// candidate only when the channel moved, and a release held on an
	// earlier tick is still waiting on every quiet one after it.
	Staged domain.UpdateCandidate `json:"staged,omitzero"`

	// Update is the operation record, when one ran.
	Update *Result `json:"update,omitempty"`

	// Skipped says why the tick did nothing, when something other than the
	// channel decided that -- today, only the deployment lock being held.
	//
	// A field rather than an absence, because absence is what every other
	// quiet tick looks like: a machine reading `--json` cannot otherwise
	// tell "another operation was running" from "the tag has not moved",
	// and those are different facts about the same night.
	Skipped string `json:"skipped,omitempty"`
}

// Summary renders the tick for a journal a human reads at 09:00.
func (r UnattendedResult) Summary() string {
	switch {
	case r.Skipped != "":
		return r.Skipped + "; skipping this tick"
	case r.Applied && r.Update != nil:
		return r.Update.Summary
	case r.Follow.Candidate.IsStaged():
		return fmt.Sprintf("%s is staged and was not installed: %s",
			r.Follow.Candidate.Version, r.Assessment.Why())
	case !r.Follow.Moved && r.Staged.IsStaged() && len(r.Assessment.Reasons) > 0:
		// "Unchanged" alone would read as nothing waiting.
		return fmt.Sprintf("%s is unchanged; %s is staged and was not installed: %s",
			r.Follow.Ref, r.Staged.Version, r.Assessment.Why())
	case !r.Follow.Moved && r.Staged.IsStaged() && r.Assessment.OK:
		// Passed the gate and not applied: only a plan stops there.
		return fmt.Sprintf("%s is unchanged; %s is staged, and a real run would install it",
			r.Follow.Ref, r.Staged.Version)
	default:
		return r.Follow.Summary()
	}
}

// RunUnattended is one tick of the update timer.
//
// Poll, stage, and install only what declares it cannot end needing a database
// restore. Everything else is left staged and notified rather than silently
// skipped -- which is where most of the value is: the network, the credentials
// and the verification are off the human's critical path, and the only thing
// still waiting for them is the decision that costs downtime.
//
// The promise the gate makes is narrower than it first reads, and the naming
// matters because an operator will rely on it: this does *not* promise no human
// will be needed. An unattended update can still stop at
// requires-manual-intervention through a failed migration hook or a converge
// the engine cannot compensate, and one whose health checks never pass ends
// compensated, back on the old release, which is a failure too. What it bounds
// is the *unrecoverable* failure -- the one that cannot wait until morning.
//
// Either way it is tried once. A tick that finds the same candidate again
// leaves it alone (UpdateCandidate.Failed), and one that finds an operation
// waiting for a person does nothing but say so.
func RunUnattended(ctx context.Context, d *Deps, opts UnattendedOptions) (UnattendedResult, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		d.stampFailure(ctx, domain.StampUpdate, opts.DryRun)
		return UnattendedResult{}, err
	}

	// Nothing at all while an operation waits for a person: no fetch, no
	// install, only the refusal naming it. First, because the skip below
	// would otherwise answer for an install that ended needing
	// intervention, and the machine that most needs looking at would
	// report a quiet night.
	// Before the engine is asked, so the refusal names the operation rather
	// than a login, and stamped, as every failure but the engine's is.
	if err := d.refuseOpenIntervention(ctx); err != nil {
		d.stampFailure(ctx, domain.StampUpdate, opts.DryRun)
		return UnattendedResult{}, err
	}
	if err := d.scheduledRun(ctx, domain.StampUpdate, opts.DryRun); err != nil {
		return UnattendedResult{}, err
	}

	// Explicit is false: a timer is the unprompted path by definition, so
	// it is gated by `update.check` exactly as `doctor` and `status` are.
	follow, err := FollowChannel(ctx, d, FollowChannelOptions{Options: opts.Options})
	out := UnattendedResult{Follow: follow}
	if err != nil {
		return out, err
	}

	candidate, err := d.State.UpdateCandidate(ctx)
	if err != nil {
		return out, err
	}
	if !candidate.IsStaged() {
		return out, nil
	}
	out.Staged = candidate

	// The authority owns the release while its document names one or
	// holds (RFC 0068 decision 15): staged and notified, never installed
	// here, whatever auto_apply says. Its own cycle installs a named one.
	if inst.Sync.ReleaseInForce(d.now()) {
		why := fmt.Sprintf("the authority this installation follows names %s as its release, "+
			"so the sync cycle installs that and the timer installs nothing", inst.Sync.Release.Version)
		if inst.Sync.Release.Hold {
			why = "the authority this installation follows holds its release, so nothing is installed " +
				"unattended until a document without the hold, or its expiry; `morzer update` still runs"
		}
		out.Assessment = domain.UnattendedAssessment{Reasons: []string{why}}
		return out, nil
	}

	if !inst.Update.AutoApply {
		// Not a refusal to report as a failure: staging *is* the
		// configured behaviour here, and a timer that exited non-zero
		// every night because a release is waiting would train an
		// operator to ignore the unit.
		out.Assessment = domain.UnattendedAssessment{
			Reasons: []string{"update.auto_apply is off, so installing is your decision"},
		}
		return out, nil
	}

	// Staged and never installed while stopped, whatever auto_apply says,
	// and reported as the line above is (RFC 0040 decision 9): installing
	// would start the product the operator took down. Read again rather
	// than from inst, because following the channel took time a `stop` may
	// have landed in.
	now, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return out, err
	}
	if now.Stopped != nil {
		out.Assessment = domain.UnattendedAssessment{
			Reasons: []string{now.Stopped.Describe() + ", so the release is staged and not installed; " +
				"the first tick after `morzer start` installs it"},
		}
		return out, nil
	}

	if candidate.Failed != "" {
		out.Skipped = fmt.Sprintf("%s did not install (%s) and is not retried "+
			"until the channel moves; `morzer update --to %s` tries again",
			candidate.Version, candidate.Failed, candidate.Version)
		return out, nil
	}
	// Behind an expired index, or one that names another release (RFC 0037
	// decision 3): nobody is there to judge whether the channel is held back.
	if held := d.heldForIndex(now, candidate); held != "" {
		out.Assessment = domain.UnattendedAssessment{Reasons: []string{held}}
		return out, nil
	}
	// While a configuration file differs from what the installed release
	// renders (RFC 0044 decision 4): the update would replace a hand edit
	// with nobody watching. After the failed check, since a candidate that
	// is not retried replaces nothing, and its reason says how to retry it.
	if held := d.heldForDrift(ctx, now); held != "" {
		out.Assessment = domain.UnattendedAssessment{Reasons: []string{held}}
		return out, nil
	}
	// And while the candidate would replace a file no installed release
	// rendered, which the drift gate cannot see (RFC 0048 decision 4).
	if held := d.heldForExisting(ctx, now, candidate.Root); held != "" {
		out.Assessment = domain.UnattendedAssessment{Reasons: []string{held}}
		return out, nil
	}

	out.Assessment, err = d.assessUnattended(ctx, inst, candidate)
	if err != nil {
		return out, err
	}
	if !out.Assessment.OK {
		return out, nil
	}

	// A dry run stops here on purpose. It has already reported what it
	// would install, and a plan that converged a deployment would be the
	// one command in this program that lies about what it does.
	if opts.DryRun {
		return out, nil
	}

	unattended := opts.Options
	unattended.Unattended = true
	result, err := Update(ctx, d, UpdateOptions{
		Options: unattended, To: candidate.Version.String(), Channel: channelKey(inst.Update.Channel),
	})
	out.Update = &result
	out.Applied = err == nil
	if err != nil && result.Record.ID != "" {
		d.markInstallFailed(ctx, opts.Options, candidate, result.Record)
	}
	return out, err
}

// refuseOpenIntervention is the tick's answer while an operation is flagged for
// manual intervention: the same refusal `update` gives, before anything is
// fetched.
//
// Narrower than gateUnfinished on purpose. That also refuses over a record
// that is merely running, and a tick that meets an operator's backup in
// progress is a lock question, answered later as one so the unit exits 0.
func (d *Deps) refuseOpenIntervention(ctx context.Context) error {
	unfinished, err := d.State.UnfinishedOperations(ctx)
	if err != nil {
		return err
	}
	var open []domain.OperationRecord
	for _, rec := range unfinished {
		if rec.Status.NeedsAttention() {
			open = append(open, rec)
		}
	}
	if len(open) == 0 {
		return nil
	}
	res := preflight.NoUnfinishedOperation(open, nil).Run(ctx)
	return domain.Preflight(nil, "%s", res.Message).WithHint("%s", res.Remedy)
}

// markInstallFailed records on the candidate that installing it ran and did
// not finish, so the next tick skips it instead of repeating it.
//
// Only for an operation that ran: a refusal before the engine started -- the
// lock, a preflight -- says nothing about the release, and marking it would
// leave a good release uninstalled until the channel moved.
//
// Read, compared and written under the deployment lock, which every other
// writer of the candidate holds. The update that failed has released it by
// now, so an operator's `update --stage`, or a manual retry that installed the
// release and retired the record, could otherwise land between the read and
// the write and be overwritten by a stale record. The digest comparison is
// what catches either one once the lock is ours.
//
// The update's own error is the one the tick returns. Not marking -- the lock
// is held, the write fails -- costs one retry on the next tick, which is the
// behaviour before this record existed, so it is a warning.
func (d *Deps) markInstallFailed(
	ctx context.Context, opts Options, attempted domain.UpdateCandidate, rec domain.OperationRecord,
) {
	err := d.withLock(ctx, d.newOpID(), domain.OpTypeRelease, opts, func(ctx context.Context) error {
		current, err := d.State.UpdateCandidate(ctx)
		if err != nil || current.UpstreamDigest != attempted.UpstreamDigest {
			return err
		}
		current.Failed = fmt.Sprintf("%s ended %s", rec.ID, rec.Status)
		return d.State.SetUpdateCandidate(ctx, current)
	})
	if err != nil {
		logging.FromContext(ctx).Warn("cannot record the failed install on the update candidate",
			"error", err)
	}
}

// assessUnattended answers whether the staged candidate may install itself.
//
// Two gates, and they are different questions. CheckUpgrade asks whether this
// machine may move to that release at all -- the same gate an operator's
// `update` runs, so a candidate failing it would fail for them too.
// AssessUnattended asks the narrower one: if it goes wrong, can this machine
// get back without a restore decision at three in the morning?
func (d *Deps) assessUnattended(
	ctx context.Context, inst domain.Installation, candidate domain.UpdateCandidate,
) (domain.UnattendedAssessment, error) {
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return domain.UnattendedAssessment{}, err
	}
	if current.IsZero() {
		return domain.UnattendedAssessment{
			Reasons: []string{"no release is installed, so there is nothing to update"},
		}, nil
	}

	installed, err := d.resolveCurrentRelease(ctx, current)
	if err != nil {
		return domain.UnattendedAssessment{}, err
	}
	target, err := release.Load(candidate.Root)
	if err != nil {
		return domain.UnattendedAssessment{}, err
	}

	assessment := domain.AssessUnattended(
		installed.Manifest.EffectiveCompatibility(inst.RuntimeName()),
		target.Manifest.EffectiveCompatibility(inst.RuntimeName()), inst)

	if report := domain.CheckUpgrade(current.Version, target.Version(),
		target.Manifest.EffectiveCompatibility(inst.RuntimeName()), d.ManagerVersion,
		current.SchemaAtInstall); !report.OK {
		assessment.OK = false
		assessment.Reasons = append(assessment.Reasons, report.Problems...)
	}
	// A tick cannot give a value, so a release that needs one, or refuses
	// one recorded, waits for an operator's `update --set` (#346), as
	// `update` would refuse it before anything runs.
	declared := target.Manifest.Parameters
	recorded := declaredValues(inst.Parameters, declared)
	// A value a document left pending counts as given, as the update takes
	// it (RFC 0058 decision 5), and one the release refuses holds it too.
	pending := declaredValues(inst.PendingParameters(), declared)
	maps.Copy(recorded, pending)
	waits := func(why string, names []string) {
		remedy := fmt.Sprintf("`morzer update --to %s --set %s=<value>`", target.Version(), names[0])
		if fromTheAuthority(inst, target, names[0]) {
			remedy = fmt.Sprintf("the authority's next document, or `morzer update --to %s --force --set %s=<value>`",
				target.Version(), names[0])
		}
		assessment.OK = false
		assessment.Reasons = append(assessment.Reasons, fmt.Sprintf(
			"%s %s %s, so it waits for %s", target.Version(), why, strings.Join(names, ", "), remedy))
	}
	var refused, refusedPending []string
	for _, name := range slices.Sorted(maps.Keys(recorded)) {
		if _, err := declared[name].Parse(recorded[name]); err != nil {
			if _, ok := pending[name]; ok {
				refusedPending = append(refusedPending, name)
			} else {
				refused = append(refused, name)
			}
		}
	}
	if len(refused) > 0 {
		waits("does not accept the recorded value of", refused)
	}
	if len(refusedPending) > 0 {
		// The authority's to give again, not the operator's: a --set of
		// it is refused while sync follows that authority (decision 6).
		assessment.OK = false
		assessment.Reasons = append(assessment.Reasons, fmt.Sprintf(
			"%s does not accept the value a document left pending for %s, "+
				"so it waits for the authority's next document",
			target.Version(), strings.Join(refusedPending, ", ")))
	}
	if missing := domain.MissingValues(declared, recorded); len(missing) > 0 {
		waits("declares no default for", missing)
	}
	return assessment, nil
}
