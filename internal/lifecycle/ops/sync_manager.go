package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// The morzer a document names (spec 0089).
//
// A cycle judges the document's `manager` before anything else of it. A
// machine on an older morzer, whose every installation allows it, updates to
// exactly that version through self-update, after the new binary has proved it
// can carry on from this machine's state. The cycle that swaps it ends there,
// as one whose update waits does, and the next sync applies the document
// whole. A refused `manager` refuses that section alone.

// managerCycle is what becomes of a document's `manager`, recorded: nil when
// it names none, or when the document has expired. The rest of the document is
// applied only over one installed or refused. An error is this machine's own
// failure: nothing is recorded, and the next tick tries again. news is an
// outcome state did not hold.
func (d *Deps) managerCycle(
	ctx context.Context, inst domain.Installation, opts SyncOptions, doc fetchedDocument, keyID string, now domain.Time,
) (outcome *domain.SyncManager, news bool, err error) {
	if doc.manager == nil || !now.Before(doc.expiresAt) {
		return nil, false, nil
	}
	want := doc.manager.MinVersion
	out := domain.SyncManager{
		Serial: doc.serial, AuthorityKeyID: keyID, ExpiresAt: domain.NewTime(doc.expiresAt),
		Version: want.String(), State: domain.ManagerPending, At: now,
	}
	recorded := false
	if err := d.judgeManager(ctx, inst, want, &out); err != nil {
		return nil, false, err
	}
	// Only a hint has the timer tick more often than sync.interval.
	if m := inst.Sync.Manager; m != nil && opts.Tick && inst.Sync.Hint != "" && out.State == domain.ManagerPending &&
		m.Serial == out.Serial && m.AuthorityKeyID == out.AuthorityKeyID &&
		m.State == domain.ManagerPending && now.Before(m.RetryAt.Time) {
		out = *m
	} else if out.State == domain.ManagerPending && !opts.DryRun {
		recorded, err = d.updateManager(ctx, inst, opts, want, &out)
		if err != nil {
			return nil, false, err
		}
	}
	news = !sameManager(inst.Sync.Manager, out)
	switch {
	case opts.DryRun || recorded:
		return &out, news, nil
	case !news && out.RetryAt == inst.Sync.Manager.RetryAt:
		// As a tick that read nothing does: the target answered, and
		// doctor hears it.
		d.recordReached(ctx, inst, opts, now)
		return &out, false, nil
	case !news:
		out.At = inst.Sync.Manager.At
	}
	_, err = d.updateSync(ctx, inst.Sync.Authority, opts, func(s *domain.SyncConfig) { s.Manager, s.LastReached = &out, now })
	if errors.Is(err, domain.ErrLocked) && out.Cause == domain.ManagerLocked {
		// The lock it waits for is this installation's own, which state
		// is written under too: reported, and recorded by a later tick.
		return &out, false, nil
	}
	return &out, news, err
}

// sameManager reports an outcome state already holds: a retry that found the
// same does not move when it was reached.
func sameManager(before *domain.SyncManager, now domain.SyncManager) bool {
	return before != nil && before.Serial == now.Serial && before.AuthorityKeyID == now.AuthorityKeyID &&
		before.State == now.State && before.Class == now.Class && before.Cause == now.Cause
}

// judgeManager decides what needs no download: a morzer new enough, a switch
// left off, a build that is not a release, and an update this serial already
// tried. Otherwise out stays pending, to be updated.
func (d *Deps) judgeManager(ctx context.Context, inst domain.Installation, want domain.Version, out *domain.SyncManager) error {
	refuse := func(class, why string) error {
		out.State, out.Class, out.Message = domain.ManagerRefused, class, why
		return nil
	}
	running := d.ManagerVersion
	if !running.LessThan(want) {
		out.State = domain.ManagerInstalled
		return nil
	}
	_, off, err := d.managerMachine(ctx, inst.Product)
	if err != nil {
		return err
	}
	if len(off) > 0 {
		return refuse(domain.ManagerNotAllowed, "sync.allow_manager is not on for "+domain.JoinAnd(off))
	}
	if !running.GreaterThan(domain.MustParseVersion("0.0.0")) || release.IsUntaggedBuild(running) {
		return refuse(domain.ManagerDevBuild, fmt.Sprintf("this morzer, %s, is not a release", running))
	}
	if m := inst.Sync.Manager; m != nil && m.Serial == out.Serial && m.AuthorityKeyID == out.AuthorityKeyID &&
		m.State == domain.ManagerRefused && m.Class != domain.ManagerNotAllowed && m.Class != domain.ManagerDevBuild {
		// Tried once per serial, though the document was not recorded
		// since: another operation held the lock, say.
		*out = *m
	}
	return nil
}

// managerMachine reads every installation on the machine, this one always
// among them: what a swap must find unchanged, by product, and which do not
// allow a document to update morzer (row 2). One that cannot be read is among
// those: nothing says it does.
func (d *Deps) managerMachine(ctx context.Context, product string) (seen map[string]string, off []string, err error) {
	inv, err := DiscoverProducts(d.Paths.Root())
	if err != nil {
		return nil, nil, err
	}
	products := inv.Products
	if !slices.Contains(products, product) {
		products = append(slices.Clone(products), product)
	}
	seen = map[string]string{}
	for _, name := range products {
		state := d.State
		if name != product {
			if d.StateFor == nil {
				return nil, nil, domain.Internal(nil, "this build cannot read another installation's state")
			}
			state = d.StateFor(d.Paths.For(name))
		}
		inst, err := state.LoadInstallation(ctx)
		if err == nil && inst.Sync.AllowsManager() {
			seen[name], err = managerFingerprint(ctx, state, inst)
		} else if err == nil {
			err = errManagerSwitchOff
		}
		switch {
		case ctx.Err() != nil:
			return nil, nil, ctx.Err()
		case errors.Is(err, errManagerSwitchOff):
			off = append(off, name)
		case err != nil:
			off = append(off, name+", which cannot be read")
		}
	}
	for _, name := range inv.Undecidable {
		off = append(off, name+", which cannot be read")
	}
	return seen, off, nil
}

var errManagerSwitchOff = errors.New("sync.allow_manager is off")

// managerFingerprint is an installation's state and current release, but for
// what a sync writes at a tick that applies nothing: another installation may
// tick every ten seconds, and the proof takes longer.
func managerFingerprint(ctx context.Context, state ports.StateStore, inst domain.Installation) (string, error) {
	current, err := state.CurrentRelease(ctx)
	if err != nil {
		return "", err
	}
	s := &inst.Sync
	s.LastFetch, s.LastReached, s.HintSeen, s.RefSeen, s.Manager = nil, domain.Time{}, nil, nil, nil
	raw, err := json.Marshal([]any{inst, current})
	return string(raw), err
}

// documentUpdate is what a self-update a document asked for does beside an
// operator's: the new binary's proof before the locks, a second look under
// them, and the outcome recorded before they are free.
type documentUpdate struct {
	// inst is the installation the document was read for, as it was then:
	// its authority trusted the document, and its operator had sync on.
	inst      domain.Installation
	expiresAt time.Time
	record    func(ctx context.Context) error

	// seen is each installation as it was before the proof.
	seen map[string]string

	// stopped is the step a failed update stopped in, -1 for before any.
	stopped int
}

// errManagerUnreachable marks a proof a sync target did not answer.
var errManagerUnreachable = errors.New("a sync target did not answer")

// errManagerProof marks a new binary that cannot carry on from this machine's
// state.
var errManagerProof = errors.New("the new morzer cannot carry on")

// errManagerMachine marks a failure of this machine's own, which says nothing
// about the document or the release.
var errManagerMachine = errors.New("this machine could not be read")

// prove has the staged binary answer for every installation (row 7). One it
// leaves out, or answers with a word this manager does not know, it did not
// prove.
func (u *documentUpdate) prove(ctx context.Context, d *Deps, staged string, products []string) error {
	seen, off, err := d.managerMachine(ctx, u.inst.Product)
	if err != nil {
		return errors.Join(errManagerMachine, err)
	}
	asked, err := managerFingerprint(ctx, d.State, u.inst)
	switch {
	case err != nil:
		return errors.Join(errManagerMachine, err)
	case len(off) > 0 || seen[u.inst.Product] != asked,
		// products are those the swap locks: one added since they were
		// listed would be proved and never locked.
		!slices.Equal(slices.Sorted(maps.Keys(seen)), slices.Sorted(slices.Values(products))):
		return u.moved()
	}
	u.seen = seen
	root := ""
	if !d.Paths.SystemLayout() && !d.Paths.UserLayout() {
		root = d.Paths.Root()
	}
	answers, err := d.ManagerUnpacker.Prove(ctx, staged, root)
	if err != nil {
		return domain.ValidationError(errors.Join(errManagerProof, err), "%s", domain.AsError(err).Message)
	}
	proofs := map[string]ports.InstallationProof{}
	for _, a := range answers {
		proofs[a.Product] = a
	}
	var failed, unreachable []string
	for _, product := range slices.Sorted(maps.Keys(seen)) {
		switch p := proofs[product]; p.Result {
		case ports.ProofOK:
		case ports.ProofUnreachable:
			unreachable = append(unreachable, product+": "+p.Message)
		case "":
			failed = append(failed, product+": the new morzer did not answer for it")
		default:
			failed = append(failed, product+": "+p.Message)
		}
	}
	switch {
	case len(failed) > 0:
		return domain.ValidationError(errManagerProof, "the new morzer cannot carry on from this machine's state: %s",
			strings.Join(failed, "; "))
	case len(unreachable) > 0:
		return domain.ValidationError(errManagerUnreachable, "the new morzer could not be proved: %s",
			strings.Join(unreachable, "; "))
	}
	return nil
}

// unchanged looks again under the locks, which the proof ran without (row 23).
func (u *documentUpdate) unchanged(ctx context.Context, d *Deps) error {
	seen, off, err := d.managerMachine(ctx, u.inst.Product)
	switch {
	case err != nil:
		return errors.Join(errManagerMachine, err)
	case len(off) > 0 || !maps.Equal(seen, u.seen):
		return u.moved()
	case !d.now().Before(u.expiresAt):
		return domain.Locked("the document expired while the new morzer was being downloaded and checked")
	}
	return nil
}

func (u *documentUpdate) moved() error {
	return domain.Locked("an installation on this machine changed while the new morzer was being downloaded and checked")
}

// updateManager runs the update, and says in out what became of it. recorded
// is an outcome the swap wrote under its locks.
func (d *Deps) updateManager(
	ctx context.Context, inst domain.Installation, opts SyncOptions, want domain.Version, out *domain.SyncManager,
) (recorded bool, err error) {
	doc := &documentUpdate{inst: inst, expiresAt: out.ExpiresAt.Time, stopped: -1}
	doc.record = func(ctx context.Context) error {
		done := *out
		done.State = domain.ManagerUpdated
		now, err := d.loadInstallation(ctx)
		if err != nil {
			return err
		}
		now.Sync.Manager = &done
		now.Sync.LastReached = out.At
		return d.saveInstallation(ctx, now)
	}
	res, err := SelfUpdate(ctx, d, SelfUpdateOptions{To: want.String(), document: doc})
	for _, w := range res.Warnings {
		d.warnf("%s", w)
	}
	if err == nil {
		// Not a failure when nothing was swapped either: judged older a
		// moment ago, so only a manager that moved on answers so.
		out.State = domain.ManagerUpdated
		return res.Updated, nil
	}
	if ctx.Err() != nil {
		return false, err
	}
	state, why := managerOutcome(doc.stopped, err)
	switch state {
	case "":
		return false, err
	case domain.ManagerPending:
		out.Cause = why
		if errors.Is(err, errManagerUnreachable) {
			out.RetryAt = domain.NewTime(out.At.Add(inst.Sync.SyncInterval()))
		}
	default:
		out.Class = why
	}
	out.State, out.Message = state, d.redacted(errors.New(domain.AsError(err).Message))
	return false, nil
}

// managerOutcome is a failed update's state, and its class or cause, by the
// error's kind and the step it stopped in, never its text. An empty state is
// this machine's own failure.
func managerOutcome(stopped int, err error) (state, why string) {
	switch {
	case errors.Is(err, errManagerMachine), ownFailure(stopped, err):
		return "", ""
	case errors.Is(err, errManagerNotWritable):
		return domain.ManagerRefused, domain.ManagerNotWritable
	case errors.Is(err, ports.ErrManagerNotPublished):
		return domain.ManagerRefused, domain.ManagerNotPublished
	case errors.Is(err, domain.ErrLocked), errors.Is(err, errManagerMovedOn):
		return domain.ManagerPending, domain.ManagerLocked
	case errors.Is(err, errManagerUnreachable):
		return domain.ManagerPending, domain.ManagerUnreachable
	case errors.Is(err, errManagerProof):
		return domain.ManagerRefused, domain.ManagerProofFailed
	}
	switch stopped {
	case stepDownload:
		return domain.ManagerPending, domain.ManagerUnreachable
	case stepVerify:
		return domain.ManagerRefused, domain.ManagerBadSignature
	case stepRun:
		return domain.ManagerRefused, domain.ManagerProofFailed
	case stepSwap:
		return domain.ManagerRefused, domain.ManagerFailed
	}
	return "", ""
}

// ownFailure reports a failure before the locks that is this machine's own: a
// full disk, or a process it cannot start for want of memory or files. It says
// nothing about the release, so it refuses nothing.
func ownFailure(stopped int, err error) bool {
	switch stopped {
	case stepDownload, stepRun:
		return errors.Is(err, domain.ErrInternal) || slices.ContainsFunc(
			[]error{syscall.ENOSPC, syscall.EDQUOT, syscall.EROFS, syscall.EIO, syscall.ENOMEM, syscall.EMFILE, syscall.ENFILE, syscall.EAGAIN},
			func(short error) bool { return errors.Is(err, short) })
	case stepVerify:
		// Whatever the release holds, the system refuses it nothing: it
		// answers for the directories it is unpacked in. A file the
		// release lacks is the release's.
		var refused syscall.Errno
		return errors.Is(err, domain.ErrInternal) || errors.As(err, &refused) && !errors.Is(err, fs.ErrNotExist)
	}
	return false
}

// managerSummary is a cycle that ended at `manager`, in one line.
func (r SyncReport) managerSummary() string {
	m := r.Manager
	switch {
	case r.DryRun:
		return fmt.Sprintf("would update morzer to %s first; the sync after it applies desired-state document %d", m.Version, r.Serial)
	case m.State == domain.ManagerUpdated:
		return fmt.Sprintf("updated morzer to %s; the next sync applies desired-state document %d", m.Version, r.Serial)
	}
	return fmt.Sprintf("desired-state document %d waits for %s; nothing of it was applied", r.Serial, m.Describe())
}
