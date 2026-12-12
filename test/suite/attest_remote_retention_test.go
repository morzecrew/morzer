package suite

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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/target"
	"github.com/morzecrew/morzer/internal/adapters/target/localdir"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// RFC 0082 P2: a bound on the statements each target keeps, the window it
// sets, and the prune that applies it.

// onTarget is onFakeTarget or onDirectoryTarget by name, with the fake when
// there is one.
func onTarget(t *testing.T, h *harness, adapter string, marked bool) (domain.Installation, attestationStore, *fakes.BackupTarget) {
	t.Helper()
	if adapter == "file" {
		inst, store := onDirectoryTarget(t, h, marked)
		return inst, store, nil
	}
	inst, fake, store := onFakeTarget(t, h, marked)
	return inst, store, fake
}

// setBound records retention.attestations_remote, zero unsetting it.
func setBound(t *testing.T, h *harness, n int) {
	t.Helper()
	inst := installation(t, h)
	inst.Policy.RetainAttestationsRemote = n
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
}

// filedNames are the statements on this machine, oldest first: each name is
// its operation's id, minted from a clock that moves.
func filedNames(t *testing.T, h *harness) []string {
	t.Helper()
	var out []string
	for _, file := range statementsOnDisk(t, h) {
		out = append(out, filepath.Base(file))
	}
	slices.Sort(out)
	return out
}

// pairs are the names and their signatures.
func pairs(names ...string) []string {
	var out []string
	for _, name := range names {
		out = append(out, name, name+".minisig")
	}
	return out
}

// flatPairs are the flat keys of each name and its signature.
func flatPairs(names ...string) []string {
	var out []string
	for _, key := range pairs(names...) {
		out = append(out, path.Join(domain.AttestationsPrefix, key))
	}
	return out
}

// removeLocal takes a statement and its signature off this machine, so only
// a target and the journal still know it.
func removeLocal(t *testing.T, h *harness, name string) {
	t.Helper()
	file := filepath.Join(h.Paths.AttestationsDir(), name)
	require.NoError(t, os.Remove(file))
	require.NoError(t, os.Remove(file+".minisig"))
}

// messages collects what the bus publishes at level.
func messages(h *harness, level events.Level) *[]string {
	var out []string
	h.Deps.Bus.SubscribeFunc(func(e events.Event) {
		if e.Level == level {
			out = append(out, e.Message)
		}
	})
	return &out
}

func containing(all []string, part string) []string {
	var out []string
	for _, m := range all {
		if strings.Contains(m, part) {
			out = append(out, m)
		}
	}
	return out
}

func retainedCheck(t *testing.T, h *harness) checkResult {
	t.Helper()
	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	return findCheck(t, report, "backup.attestations-retained")
}

// journalSpy counts the reads of the operation journal, fails the test on one
// with a Limit, and fails every read once armed.
type journalSpy struct {
	ports.StateStore
	t     *testing.T
	reads *int
	armed *bool
}

func (s journalSpy) Operations(ctx context.Context, f ports.Filter) ([]domain.OperationRecord, error) {
	if f.Limit != 0 {
		s.t.Errorf("the journal was read with a Limit of %d: the oldest statements on a target would look like somebody else's", f.Limit)
	}
	*s.reads++
	if *s.armed {
		return nil, errors.New("the journal is unreadable")
	}
	return s.StateStore.Operations(ctx, f)
}

func spyJournal(t *testing.T, h *harness) journalSpy {
	spy := journalSpy{StateStore: h.Deps.State, t: t, reads: new(int), armed: new(bool)}
	h.Deps.State = spy
	return spy
}

// armingSigner arms the spy once the statement is signed, which is after the
// operation and before the push and the prune.
type armingSigner struct {
	ports.Signer
	armed *bool
}

func (s armingSigner) Sign(ctx context.Context, data []byte, comment string) (ports.Signature, error) {
	*s.armed = true
	return s.Signer.Sign(ctx, data, comment)
}

// TestTheRemoteBoundRemovesTheOldestCompanionsFirst. With the bound below what
// a target holds, the next operation removes this installation's oldest
// statements from it, each signature before its statement (decisions 10 and
// 11), and nothing from this machine. The keys go in batches, each holding one
// key of each statement, so the signatures go in one request and the
// statements in the next (#701).
func TestTheRemoteBoundRemovesTheOldestCompanionsFirst(t *testing.T) {
	for _, adapter := range []string{"memory", "file"} {
		t.Run(adapter, func(t *testing.T) {
			h := retentionHarness(t)
			inst, store, fake := onTarget(t, h, adapter, false)
			for range 3 {
				applyOnce(t, h)
			}
			setBound(t, h, 2)
			told := messages(h, events.LevelInfo)
			applyOnce(t, h)

			filed := filedNames(t, h)
			require.Len(t, filed, 4, "the remote bound removed a statement from this machine")
			assert.Len(t, containing(*told, "removed the 2 oldest attestation(s) from "), 1,
				"the prune did not say once how many it removed: %q", *told)
			assert.NotEmpty(t, containing(*told, "retention.attestations_remote keeps 2"))
			own := ownPrefix(t, inst)
			assert.ElementsMatch(t, pairs(filed[2:]...), underPrefix(store.keys(t), own))
			if fake != nil {
				assert.Equal(t, []string{
					own + "/" + filed[0] + ".minisig", own + "/" + filed[1] + ".minisig",
					own + "/" + filed[0], own + "/" + filed[1],
				}, fake.Deletes())
				assert.Equal(t, 2, fake.DeleteRequests(), "the keys were not removed in batches")
			}
		})
	}
}

// TestARetiredStatementIsNotSentBackOnTheSecondRun. A statement older than the
// window is retired from the target: `attest push` does not send it and says
// how many it left, the next operation pushes nothing back after its prune,
// and the local prune is not held back by it (decision 8). The guard is
// reachable only on the second run, so the test runs two.
func TestARetiredStatementIsNotSentBackOnTheSecondRun(t *testing.T) {
	ctx := context.Background()
	h := retentionHarness(t)
	inst, store := onDirectoryTarget(t, h, false)
	own := ownPrefix(t, inst)
	attestedWithoutTarget(t, h, inst, 3)
	setBound(t, h, 2)
	applyOnce(t, h)
	filed := filedNames(t, h)
	require.Len(t, filed, 4)
	require.ElementsMatch(t, pairs(filed[3]), underPrefix(store.keys(t), own))

	dry, err := ops.AttestPush(ctx, h.Deps, ops.Options{DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, "would push 1 attestation(s) to 1 target; "+
		"would leave 2 past retention.attestations_remote unsent", dry.Summary)
	report, ok := dry.Data.(ops.AttestPushReport)
	require.True(t, ok)
	assert.Equal(t, 1, report.Targets[0].Missing)
	assert.Equal(t, 2, report.Targets[0].Retired)
	encoded, err := json.Marshal(report)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"retired":2`)

	pushed, err := ops.AttestPush(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Equal(t, "pushed 1 attestation(s) to 1 target; left 2 past retention.attestations_remote unsent",
		pushed.Summary)
	assert.ElementsMatch(t, pairs(filed[2:]...), underPrefix(store.keys(t), own))

	// "Every one is already there" is not true of what the bound left.
	again, err := ops.AttestPush(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Equal(t, "nothing to push to 1 target; left 2 past retention.attestations_remote unsent", again.Summary)
	again, err = ops.AttestPush(ctx, h.Deps, ops.Options{DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, "nothing to push to 1 target; would leave 2 past retention.attestations_remote unsent", again.Summary)
	// Nor is doctor's "all pushed", of the statements the bound retired.
	assert.Contains(t, pushedCheck(t, h).Message,
		"4 attestation(s), all pushed but the 2 past retention.attestations_remote;")

	// The second run: the window moves on, the prune removes the third,
	// nothing comes back, and the local prune removes what the target
	// retired.
	keepAttestations(t, h, installation(t, h), 2)
	applyOnce(t, h)
	now := filedNames(t, h)
	assert.Equal(t, []string{filed[3]}, now[:1], "the local prune was held back by statements the target retired")
	require.Len(t, now, 2)
	assert.ElementsMatch(t, pairs(now...), underPrefix(store.keys(t), own), "a retired statement was sent back")
	assert.Empty(t, flatKeys(store.keys(t)))
}

// TestRaisingTheBoundMakesStatementsExpectedAgain. Raising the bound makes the
// statements the machine still holds expected on the target again, so doctor
// reports them and `attest push` sends them; unsetting it makes every one
// expected, as before the bound (§5.5).
func TestRaisingTheBoundMakesStatementsExpectedAgain(t *testing.T) {
	ctx := context.Background()
	h := retentionHarness(t)
	inst, store := onDirectoryTarget(t, h, false)
	attestedWithoutTarget(t, h, inst, 3)
	setBound(t, h, 1)
	applyOnce(t, h)

	check := pushedCheck(t, h)
	assert.Equal(t, string(events.CheckOK), check.Status, check.Message)
	assert.Contains(t, check.Message, "retention.attestations_remote keeps 1")

	setBound(t, h, 3)
	check = pushedCheck(t, h)
	assert.Equal(t, string(events.CheckWarn), check.Status)
	assert.Contains(t, check.Message, "2 of 4 attestation(s) are only on this machine")
	result, err := ops.AttestPush(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Equal(t, "pushed 2 attestation(s) to 1 target; left 1 past retention.attestations_remote unsent",
		result.Summary)

	setBound(t, h, 0)
	check = pushedCheck(t, h)
	assert.Contains(t, check.Message, "1 of 4 attestation(s) are only on this machine")
	result, err = ops.AttestPush(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Equal(t, "pushed 1 attestation(s) to 1 target", result.Summary)
	assert.ElementsMatch(t, pairs(filedNames(t, h)...), underPrefix(store.keys(t), ownPrefix(t, inst)))
}

// TestATargetKeepsTheNewestSuccessfulStatement. A run of failures longer than
// the bound keeps the newest success on the target, and everything newer
// (decision 9): first held on this machine, then known only to the journal.
func TestATargetKeepsTheNewestSuccessfulStatement(t *testing.T) {
	h := retentionHarness(t)
	inst, store := onDirectoryTarget(t, h, false)
	own := ownPrefix(t, inst)
	setBound(t, h, 2)
	applyOnce(t, h)
	for range 3 {
		failingApply(t, h)
	}
	filed := filedNames(t, h)
	require.Len(t, filed, 4)
	assert.ElementsMatch(t, pairs(filed...), underPrefix(store.keys(t), own),
		"the newest success, or a statement newer than it, left the target")

	// The machine no longer holds the success; the journal says it was one.
	removeLocal(t, h, filed[0])
	failingApply(t, h)
	held := append([]string{filed[0]}, filedNames(t, h)...)
	assert.ElementsMatch(t, pairs(held...), underPrefix(store.keys(t), own),
		"a success only the journal knows of left the target")

	applyOnce(t, h)
	now := filedNames(t, h)
	assert.ElementsMatch(t, pairs(now[len(now)-2:]...), underPrefix(store.keys(t), own))
}

// TestARefusedDeleteStopsOneTargetAndFailsNothing. A store refusing the first
// delete ends that target's prune after one request, with one warning naming
// the target and the setting; the next target prunes; and the operation
// succeeds (decision 12, RFC 0025 decision 6). The next operation asks again.
func TestARefusedDeleteStopsOneTargetAndFailsNothing(t *testing.T) {
	ctx := context.Background()
	h := retentionHarness(t)
	inst, offsite := h.withAttestationTarget(t)
	refusing := fakes.NewBackupTarget()
	registry, err := target.NewRegistry(localdir.New(), refusing)
	require.NoError(t, err)
	h.Deps.Targets, h.Deps.Objects = registry, registry
	inst.Backup.Targets = append([]domain.BackupTargetConfig{{URL: "memory:///offsite"}}, inst.Backup.Targets...)
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
	applyOnce(t, h)
	applyOnce(t, h)

	refusing.FailDeleteWith = domain.BackupError(fs.ErrPermission, "AccessDenied: deletes are not allowed here\x1b[2J")
	setBound(t, h, 1)
	warned := messages(h, events.LevelWarn)
	_, applyErr := ops.Apply(ctx, h.Deps, ops.Options{})
	filed := filedNames(t, h)
	require.Len(t, filed, 3)

	// In the order the prune ran them.
	assert.Len(t, refusing.Deletes(), 1, "the refusing target was asked for more than its first delete")
	about := containing(*warned, "retention.attestations_remote")
	require.Len(t, about, 1, "the refused delete was not warned about exactly once: %q", *warned)
	assert.Contains(t, about[0], "memory:///offsite")
	assert.Contains(t, about[0], "AccessDenied")
	assert.NotContains(t, about[0], "\x1b", "the store's words reached the terminal unbounded")
	assert.Contains(t, about[0], "let its credential delete under attestations/demo/inst_01TESTINSTALLATION")
	assert.ElementsMatch(t, pairs(filed[2]), pushedStatements(t, offsite), "the second target did not prune")
	assert.NoError(t, applyErr, "a refused delete failed the operation")

	applyOnce(t, h)
	assert.Len(t, refusing.Deletes(), 2, "the next operation did not try again")
}

// TestADeleteThatFailsUnrefusedNamesNoPolicy. A store that could not be
// reached, timed out or throttled the prune did not refuse it: the warning
// says the next operation starts again from the oldest, and sends nobody to a
// policy that already grants the delete (#701).
func TestADeleteThatFailsUnrefusedNamesNoPolicy(t *testing.T) {
	h := retentionHarness(t)
	_, fake, _ := onFakeTarget(t, h, false)
	applyOnce(t, h)
	applyOnce(t, h)

	fake.FailDeleteWith = domain.BackupError(errors.New("503 SlowDown"), "cannot reach the backup target memory:///offsite")
	setBound(t, h, 1)
	warned := messages(h, events.LevelWarn)
	applyOnce(t, h)

	about := containing(*warned, "retention.attestations_remote")
	require.Len(t, about, 1, "the failed delete was not warned about exactly once: %q", *warned)
	assert.Contains(t, about[0], "cannot reach the backup target memory:///offsite")
	assert.Contains(t, about[0], "the next operation starts again from the oldest")
	assert.NotContains(t, about[0], "let its credential", "a delete the store did not refuse was blamed on its policy")
}

// countedLock counts the takings of the attestations lock, and how many are
// held, so a delete can tell whether it was sent under a taking of its own.
type countedLock struct {
	ports.Locker
	taken, held *int
}

func (l countedLock) Acquire(ctx context.Context, name string, opts ports.LockOptions) (func() error, error) {
	release, err := l.Locker.Acquire(ctx, name, opts)
	if err != nil || name != "attestations" {
		return release, err
	}
	*l.taken++
	*l.held++
	return func() error {
		*l.held--
		return release()
	}, nil
}

// lockedDeletes notes, at each delete request, which taking of the lock it
// was sent under and how many were held.
type lockedDeletes struct {
	*fakes.BackupTarget
	lock  countedLock
	under *[][2]int
}

func (d lockedDeletes) DeleteObjects(ctx context.Context, ref ports.TargetRef, keys []string) (int, error) {
	*d.under = append(*d.under, [2]int{*d.lock.taken, *d.lock.held})
	return d.BackupTarget.DeleteObjects(ctx, ref, keys)
}

// TestEachRemoteDeleteRequestTakesTheLockAlone. The keys are chosen under the
// attestations lock, and each delete request is sent under a taking of its
// own, released before the next: another operation waits for one request,
// never the whole prune (#701), and a statement filed again between two
// requests is seen by the next (#710).
func TestEachRemoteDeleteRequestTakesTheLockAlone(t *testing.T) {
	h := retentionHarness(t)
	inst, fake, store := onFakeTarget(t, h, false)
	for range 3 {
		applyOnce(t, h)
	}
	lock := countedLock{Locker: h.Deps.Locker, taken: new(int), held: new(int)}
	under := new([][2]int)
	h.Deps.Locker = lock
	h.Deps.Objects = lockedDeletes{BackupTarget: fake, lock: lock, under: under}
	setBound(t, h, 1)
	applyOnce(t, h)

	assert.ElementsMatch(t, pairs(filedNames(t, h)[3]), underPrefix(store.keys(t), ownPrefix(t, inst)))
	require.Len(t, *under, 2, "the keys were not removed in two requests")
	for i, at := range *under {
		assert.Equal(t, 1, at[1], "request %d was not sent under the lock alone", i)
		if i > 0 {
			assert.Greater(t, at[0], (*under)[i-1][0], "request %d shared a taking of the lock with the one before", i)
		}
	}
	assert.Zero(t, *lock.held, "the prune kept the lock")
}

// refusedAfterListing refuses the attestations lock with err once a target
// has been listed, as when another operation holds it past the wait.
type refusedAfterListing struct {
	ports.Locker
	listed *bool
	err    error
}

func (l refusedAfterListing) Acquire(ctx context.Context, name string, opts ports.LockOptions) (func() error, error) {
	if name == "attestations" && *l.listed {
		return nil, l.err
	}
	return l.Locker.Acquire(ctx, name, opts)
}

type listedTarget struct {
	*fakes.BackupTarget
	listed *bool
}

func (t listedTarget) ObjectKeys(ctx context.Context, ref ports.TargetRef, prefix string) ([]string, error) {
	*t.listed = true
	return t.BackupTarget.ObjectKeys(ctx, ref, prefix)
}

// TestARemotePruneThatCannotRetakeTheLockStops. A delete request the lock
// cannot be taken for is not sent: the prune stops for the run with one
// warning, and the next operation starts again from the oldest (decision 12).
// A lock file it may not open is not the target's refusal: the warning does
// not send the operator to the target's credential.
func TestARemotePruneThatCannotRetakeTheLockStops(t *testing.T) {
	for _, refusal := range []error{
		errors.New("gave up waiting for the attestations lock"),
		&fs.PathError{Op: "open", Path: "attestations.lock", Err: fs.ErrPermission},
	} {
		t.Run(refusal.Error(), func(t *testing.T) {
			h := retentionHarness(t)
			_, fake, _ := onFakeTarget(t, h, false)
			for range 3 {
				applyOnce(t, h)
			}
			listed := new(bool)
			h.Deps.Locker = refusedAfterListing{Locker: h.Deps.Locker, listed: listed, err: refusal}
			h.Deps.Objects = listedTarget{BackupTarget: fake, listed: listed}
			setBound(t, h, 1)
			warned := messages(h, events.LevelWarn)
			applyOnce(t, h)

			assert.Empty(t, fake.Deletes(), "a key was removed without the lock")
			about := containing(*warned, "cannot remove attestations past retention.attestations_remote")
			require.Len(t, about, 1, "%q", *warned)
			assert.Contains(t, about[0], "the next operation starts again from the oldest")
			assert.NotContains(t, about[0], "credential")
		})
	}
}

// refiledMidPrune stands in for a resumed operation that files its statement
// again, under its first name, and pushes it with its signature (#710): once
// the prune's first delete request is done or, with onList, while the prune
// lists the target under the lock, as one that gave up waiting for it does.
type refiledMidPrune struct {
	*fakes.BackupTarget
	after  func()
	calls  *int
	onList bool
}

func (d refiledMidPrune) ObjectKeys(ctx context.Context, ref ports.TargetRef, prefix string) ([]string, error) {
	keys, err := d.BackupTarget.ObjectKeys(ctx, ref, prefix)
	if d.onList && strings.HasPrefix(prefix, domain.AttestationsPrefix) {
		d.refile()
	}
	return keys, err
}

func (d refiledMidPrune) DeleteObjects(ctx context.Context, ref ports.TargetRef, keys []string) (int, error) {
	n, err := d.BackupTarget.DeleteObjects(ctx, ref, keys)
	if !d.onList {
		d.refile()
	}
	return n, err
}

func (d refiledMidPrune) refile() {
	if *d.calls++; *d.calls == 1 {
		d.after()
	}
}

// TestAStatementFiledAgainMidPruneKeepsItsSignature. A resumed operation files
// its statement again under its first start time and id, so the prune may
// already have chosen its keys. Once it is filed again the prune removes none
// of them, and the target holds the statement with its signature rather than
// a signature for nothing (#710). That holds too for one filed again while
// the prune still holds the lock it chooses keys under.
func TestAStatementFiledAgainMidPruneKeepsItsSignature(t *testing.T) {
	for _, onList := range []bool{false, true} {
		t.Run(map[bool]string{false: "after a delete request", true: "while the target is listed"}[onList], func(t *testing.T) {
			h := retentionHarness(t)
			inst, fake, store := onFakeTarget(t, h, false)
			own := ownPrefix(t, inst)
			for range 3 {
				applyOnce(t, h)
			}
			resumed := filedNames(t, h)[0]
			dir := h.Deps.Paths.AttestationsDir()
			h.Deps.Objects = refiledMidPrune{BackupTarget: fake, calls: new(int), onList: onList, after: func() {
				for _, name := range []string{resumed, resumed + ".minisig"} {
					data, err := os.ReadFile(filepath.Join(dir, name))
					require.NoError(t, err)
					again := filepath.Join(dir, ".again")
					require.NoError(t, os.WriteFile(again, data, 0o644))
					require.NoError(t, os.Rename(again, filepath.Join(dir, name)))
					store.put(t, own+"/"+name, data)
				}
			}}
			setBound(t, h, 1)
			applyOnce(t, h)

			filed := filedNames(t, h)
			assert.ElementsMatch(t, pairs(resumed, filed[len(filed)-1]), underPrefix(store.keys(t), own),
				"a statement filed again during the prune lost a key")
		})
	}
}

// TestAnInterruptedPruneIsFinishedByTheNext. A prune interrupted between a
// signature and its statement leaves an unsigned statement outside the
// window, which doctor does not count as missing and the next prune removes
// (decision 10).
func TestAnInterruptedPruneIsFinishedByTheNext(t *testing.T) {
	h := retentionHarness(t)
	inst, _, store := onFakeTarget(t, h, false)
	own := ownPrefix(t, inst)
	for range 3 {
		applyOnce(t, h)
	}
	filed := filedNames(t, h)
	store.del(t, own+"/"+filed[0]+".minisig")
	require.Equal(t, string(events.CheckWarn), pushedCheck(t, h).Status,
		"with no bound, a statement whose signature is gone is missing")

	setBound(t, h, 2)
	check := pushedCheck(t, h)
	assert.Equal(t, string(events.CheckOK), check.Status, "a statement outside the window was counted missing: %s", check.Message)

	applyOnce(t, h)
	now := filedNames(t, h)
	assert.ElementsMatch(t, pairs(now[2:]...), underPrefix(store.keys(t), own))
}

// TestAKeyTheJournalCannotPlaceGoesFirst. A key under the prefix whose id the
// journal does not hold sorts oldest, so one planted with a far-future id is
// removed first and pushes no real statement out of the window (decision 7).
func TestAKeyTheJournalCannotPlaceGoesFirst(t *testing.T) {
	h := retentionHarness(t)
	inst, fake, store := onFakeTarget(t, h, false)
	own := ownPrefix(t, inst)
	applyOnce(t, h)
	applyOnce(t, h)
	planted := own + "/op_7ZZZZZZZZZZZZZZZZZZZZZZZZZ.json"
	store.put(t, planted, []byte("{}"))

	setBound(t, h, 2)
	applyOnce(t, h)
	filed := filedNames(t, h)
	assert.ElementsMatch(t, pairs(filed[1:]...), underPrefix(store.keys(t), own))
	require.NotEmpty(t, fake.Deletes())
	assert.Equal(t, planted, fake.Deletes()[0], "the key nobody can place was not removed first")
}

// TestAFlatStatementTheJournalNamesIsPruned. On a target not marked
// prefix-only, a flat key only the journal names is this installation's: it is
// counted and removed. One nobody names is never touched (decisions 2 and 3).
// The journal is read whole, once per pass.
func TestAFlatStatementTheJournalNamesIsPruned(t *testing.T) {
	ctx := context.Background()
	h := retentionHarness(t)
	inst, store := onDirectoryTarget(t, h, false)
	attestedWithoutTarget(t, h, inst, 3)
	pushFlat(t, h, store)
	filed := filedNames(t, h)
	nobody := path.Join(domain.AttestationsPrefix, "op_01NOBODYNAMESTHIS00000000.json")
	store.put(t, nobody, []byte("{}"))
	removeLocal(t, h, filed[0])
	removeLocal(t, h, filed[1])
	setBound(t, h, 2)

	spy := spyJournal(t, h)
	dry, err := ops.AttestPush(ctx, h.Deps, ops.Options{DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, 1, *spy.reads, "the journal was not read exactly once for the pass")
	assert.Equal(t, "every one of 1 attestation(s) is already on 1 target", dry.Summary)

	applyOnce(t, h)
	assert.ElementsMatch(t, append(flatPairs(filed[2]), nobody), flatKeys(store.keys(t)),
		"a flat key the journal names stayed, or one nobody names went")
}

// TestAnUnreadableJournalPrunesNothing. With the bound set and a name on the
// target the machine no longer holds, the window needs the journal; one that
// cannot be read fails the pass: nothing is removed from the target or this
// machine, doctor reports it, and `attest push` refuses (decision 27).
func TestAnUnreadableJournalPrunesNothing(t *testing.T) {
	ctx := context.Background()
	h := retentionHarness(t)
	inst, store := onDirectoryTarget(t, h, false)
	own := ownPrefix(t, inst)
	for range 3 {
		applyOnce(t, h)
	}
	filed := filedNames(t, h)
	removeLocal(t, h, filed[0])
	setBound(t, h, 1)
	keepAttestations(t, h, installation(t, h), 1)

	spy := spyJournal(t, h)
	h.Deps.Signer = armingSigner{Signer: h.Deps.Signer, armed: spy.armed}
	warned := messages(h, events.LevelWarn)
	applyOnce(t, h)
	now := filedNames(t, h)
	require.Len(t, now, 3, "the local prune removed a statement it could not place")
	assert.ElementsMatch(t, pairs(append([]string{filed[0]}, now...)...), underPrefix(store.keys(t), own),
		"the remote prune removed a statement it could not place")
	assert.NotEmpty(t, containing(*warned, "none is removed"), "%q", *warned)

	// Warned, as every failure of a check that is never fatal is.
	check := pushedCheck(t, h)
	assert.Equal(t, string(events.CheckWarn), check.Status)
	assert.Contains(t, check.Message, "journal is unreadable")
	check = retainedCheck(t, h)
	assert.Equal(t, string(events.CheckWarn), check.Status)
	assert.Contains(t, check.Message, "journal is unreadable")
	_, err := ops.AttestPush(ctx, h.Deps, ops.Options{})
	assert.Error(t, err, "attest push went ahead without the journal")
}

// TestAFlatKeyNobodyNamedNeedsTheJournal. A flat key the directory does not
// name can be proved this installation's only by the journal, so with the
// journal unreadable the pass fails rather than count the key as somebody
// else's: the prune removes nothing, and doctor's count says why. Decision
// 27's own case, beside the window's.
func TestAFlatKeyNobodyNamedNeedsTheJournal(t *testing.T) {
	h := retentionHarness(t)
	inst, store := onDirectoryTarget(t, h, false)
	own := ownPrefix(t, inst)
	applyOnce(t, h)
	applyOnce(t, h)
	store.put(t, path.Join(domain.AttestationsPrefix, "op_01ANOTHERINSTALLATION0000.json"), []byte("{}"))
	setBound(t, h, 1)

	spy := spyJournal(t, h)
	h.Deps.Signer = armingSigner{Signer: h.Deps.Signer, armed: spy.armed}
	warned := messages(h, events.LevelWarn)
	applyOnce(t, h)
	assert.ElementsMatch(t, pairs(filedNames(t, h)...), underPrefix(store.keys(t), own),
		"the remote prune went ahead without the journal")
	assert.NotEmpty(t, containing(*warned, "journal is unreadable"), "%q", *warned)

	check := retainedCheck(t, h)
	assert.Equal(t, string(events.CheckWarn), check.Status)
	assert.Contains(t, check.Message, "journal is unreadable")
}

// TestANeighbourWhoseIdExtendsOursIsNeverPruned. Every adapter lists by
// string, so inst_X's listing holds inst_X2's keys; its prune neither counts
// nor deletes one (decision 2).
func TestANeighbourWhoseIdExtendsOursIsNeverPruned(t *testing.T) {
	for _, adapter := range []string{"memory", "file"} {
		t.Run(adapter, func(t *testing.T) {
			h := retentionHarness(t)
			inst, store, _ := onTarget(t, h, adapter, true)
			own := ownPrefix(t, inst)
			applyOnce(t, h)
			applyOnce(t, h)
			// And under the prefix, a key one level too deep and one
			// that is neither a statement nor a companion.
			neighbour := []string{
				own + "2/op_00000000000000000000000001.json",
				own + "2/op_00000000000000000000000001.json.minisig",
				own + "/deeper/op_00000000000000000000000001.json",
				own + "/notes.txt",
			}
			for _, key := range neighbour {
				store.put(t, key, []byte("{}"))
			}

			setBound(t, h, 1)
			applyOnce(t, h)
			filed := filedNames(t, h)
			keys := store.keys(t)
			assert.Subset(t, keys, neighbour, "a key that is not this installation's statement was removed")
			assert.ElementsMatch(t, append(pairs(filed[2]), "deeper/op_00000000000000000000000001.json", "notes.txt"),
				underPrefix(keys, own))
			assert.True(t, strings.HasPrefix(retainedCheck(t, h).Message, "1 attestation(s) on "),
				"a key that is not this installation's statement was counted")
		})
	}
}

// TestAPrefixOnlyTargetPrunesOnlyItsPrefix. The flat copies decision 23 leaves
// on a prefix-only target are never listed, counted or deleted.
func TestAPrefixOnlyTargetPrunesOnlyItsPrefix(t *testing.T) {
	h := retentionHarness(t)
	inst, fake, store := onFakeTarget(t, h, true)
	own := ownPrefix(t, inst)
	attestedWithoutTarget(t, h, inst, 2)
	flat := pushFlat(t, h, store)
	_, err := ops.AttestPush(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)

	setBound(t, h, 1)
	applyOnce(t, h)
	keys := store.keys(t)
	assert.ElementsMatch(t, flat, flatKeys(keys), "a flat copy on a prefix-only target was touched")
	assert.ElementsMatch(t, pairs(filedNames(t, h)[2]), underPrefix(keys, own))
	for _, key := range fake.Deletes() {
		assert.True(t, strings.HasPrefix(key, own+"/"), "%s was asked for outside the prefix", key)
	}
}

// TestUnsetRemovesNothingFromATarget. With no bound, no delete is asked for,
// however many statements there are, even while the local prune lists the
// target on every operation (decision 6).
func TestUnsetRemovesNothingFromATarget(t *testing.T) {
	h := retentionHarness(t)
	inst, fake, store := onFakeTarget(t, h, false)
	keepAttestations(t, h, installation(t, h), 1)
	for range 4 {
		applyOnce(t, h)
	}
	assert.Empty(t, fake.Deletes())
	assert.Len(t, underPrefix(store.keys(t), ownPrefix(t, inst)), 8)
}

// TestDoctorSaysWhatTheBoundWouldRemove. backup.attestations-retained counts
// this installation's statements on each target against the bound, warns when
// a prune would remove any with a hint for where the oldest is, reports the
// flat ones as information, and is OK unset (decision 17).
func TestDoctorSaysWhatTheBoundWouldRemove(t *testing.T) {
	t.Run("flat", func(t *testing.T) {
		h := retentionHarness(t)
		inst, store := onDirectoryTarget(t, h, false)
		attestedWithoutTarget(t, h, inst, 2)
		pushFlat(t, h, store)
		applyOnce(t, h)

		check := retainedCheck(t, h)
		assert.Equal(t, string(events.CheckOK), check.Status, check.Message)
		assert.Contains(t, check.Message, "3 attestation(s) on file://")
		assert.Contains(t, check.Message, "2 of them directly below attestations/")
		assert.Contains(t, check.Message, "retention.attestations_remote is unset")

		setBound(t, h, 1)
		check = retainedCheck(t, h)
		assert.Equal(t, string(events.CheckWarn), check.Status, check.Message)
		assert.Contains(t, check.Message, "2 past retention.attestations_remote=1")
		assert.Contains(t, check.Remedy, "directly below attestations/")
		assert.Contains(t, check.Remedy, "--prefix-only")
		assert.Contains(t, check.Remedy, "unset retention.attestations_remote")
		pushed := pushedCheck(t, h)
		assert.Contains(t, pushed.Message, "retention.attestations_remote keeps 1")

		applyOnce(t, h)
		check = retainedCheck(t, h)
		assert.Equal(t, string(events.CheckOK), check.Status, check.Message)
		assert.Contains(t, check.Message, "none left directly below attestations/")
		assert.Contains(t, check.Message, "--prefix-only")
	})

	t.Run("under the prefix", func(t *testing.T) {
		h := retentionHarness(t)
		inst, _, _ := onFakeTarget(t, h, true)
		for range 3 {
			applyOnce(t, h)
		}
		setBound(t, h, 1)
		check := retainedCheck(t, h)
		assert.Equal(t, string(events.CheckWarn), check.Status, check.Message)
		assert.Contains(t, check.Remedy, "delete under "+ownPrefix(t, inst))
		assert.NotContains(t, check.Message, "directly below attestations/", "a prefix-only target has no flat statements to count")
	})
}

// TestDoctorCannotTellWhatAnUnreachableTargetHolds. With the bound set, a
// target that cannot be listed is not pruned, so backup.attestations-retained
// warns that the bound is not applied there; unset, nothing is due anywhere and
// it stays OK (decision 17, as built).
func TestDoctorCannotTellWhatAnUnreachableTargetHolds(t *testing.T) {
	h := retentionHarness(t)
	_, fake, _ := onFakeTarget(t, h, false)
	applyOnce(t, h)
	fake.FailWith = domain.BackupError(nil, "the target is down")

	check := retainedCheck(t, h)
	assert.Equal(t, string(events.CheckOK), check.Status, check.Message)
	setBound(t, h, 1)
	check = retainedCheck(t, h)
	assert.Equal(t, string(events.CheckWarn), check.Status, check.Message)
	assert.Contains(t, check.Message,
		"cannot tell what memory:///offsite holds, so retention.attestations_remote is not applied there")
}

// downAt fails the listing of one target and answers for the rest.
type downAt struct {
	*fakes.BackupTarget
	path string
}

func (d downAt) ObjectKeys(ctx context.Context, ref ports.TargetRef, prefix string) ([]string, error) {
	if strings.Trim(ref.Path, "/") == d.path {
		return nil, domain.BackupError(nil, "the target is down")
	}
	return d.BackupTarget.ObjectKeys(ctx, ref, prefix)
}

// TestDoctorNamesAnUnreachableTargetBesideOneToPrune. A target with
// statements past the bound does not hide another the bound cannot reach.
func TestDoctorNamesAnUnreachableTargetBesideOneToPrune(t *testing.T) {
	h := retentionHarness(t)
	_, fake, _ := onFakeTarget(t, h, true)
	for range 3 {
		applyOnce(t, h)
	}
	inst := installation(t, h)
	inst.Backup.Targets = append(inst.Backup.Targets, domain.BackupTargetConfig{URL: "memory:///down", PrefixOnly: true})
	inst.Policy.RetainAttestationsRemote = 1
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
	h.Deps.Objects = downAt{BackupTarget: fake, path: "down"}

	check := retainedCheck(t, h)
	assert.Equal(t, string(events.CheckWarn), check.Status, check.Message)
	assert.Contains(t, check.Message, "past retention.attestations_remote=1")
	assert.Contains(t, check.Message,
		"cannot tell what memory:///down holds, so retention.attestations_remote is not applied there")
	assert.Contains(t, check.Remedy, "the next operation removes them")
}

// TestDoctorOrdersWithoutWritingTheIndex. The window orders statements through
// the order index, which only the prune and `attest push` write; doctor and a
// dry run read it (decision 17).
func TestDoctorOrdersWithoutWritingTheIndex(t *testing.T) {
	h := retentionHarness(t)
	onDirectoryTarget(t, h, false)
	applyOnce(t, h)
	applyOnce(t, h)
	index := h.Paths.AttestationOrderFile()
	require.NoFileExists(t, index, "no prune has run, so nothing has written the index")

	setBound(t, h, 1)
	assert.Equal(t, string(events.CheckWarn), retainedCheck(t, h).Status, "doctor did not order the statements")
	_, err := ops.AttestPush(context.Background(), h.Deps, ops.Options{DryRun: true})
	require.NoError(t, err)
	assert.NoFileExists(t, index, "a read wrote the order index")
}

func TestRetentionAttestationsRemoteIsASetting(t *testing.T) {
	h := newHarness(t)
	h.install()

	_, err := setSetting(t, h, false, map[string]string{"retention.attestations_remote": "0"})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "removes nothing from a target")

	_, err = setSetting(t, h, false, map[string]string{"retention.attestations_remote": "500"})
	require.NoError(t, err)
	assert.Equal(t, 500, installation(t, h).Policy.RetainAttestationsRemote)

	_, err = ops.SetSettings(context.Background(), h.Deps,
		ops.SetSettingsOptions{Unset: []string{"retention.attestations_remote"}})
	require.NoError(t, err)
	assert.Zero(t, installation(t, h).Policy.RetainAttestationsRemote)
}
