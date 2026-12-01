package suite

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

const hintName = "_hint.example.org"

// countingObjects counts the listings a cycle makes, and fails them with
// list while it is set.
type countingObjects struct {
	ports.ObjectStore
	lists atomic.Int32
	list  error
}

func (c *countingObjects) ObjectKeys(ctx context.Context, ref ports.TargetRef, prefix string) ([]string, error) {
	c.lists.Add(1)
	if c.list != nil {
		return nil, c.list
	}
	return c.ObjectStore.ObjectKeys(ctx, ref, prefix)
}

// hintRig is a sync rig whose machine reads a hint before it lists (#482).
type hintRig struct {
	*syncRig
	hints   *fakes.Hints
	objects *countingObjects
}

func newHintRig(t *testing.T) *hintRig {
	t.Helper()
	r := &hintRig{syncRig: newSyncRig(t), hints: fakes.NewHints()}
	r.objects = &countingObjects{ObjectStore: r.h.Deps.Objects}
	r.h.Deps.Objects, r.h.Deps.Hints = r.objects, r.hints
	r.inst.Sync.Hint, r.inst.Sync.HintSpread = hintName, "0s"
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), r.inst))
	return r
}

func (r *hintRig) lists() int { return int(r.objects.lists.Load()) }

// tick is the timer's cycle, the only one the hint can stop.
func (r *hintRig) tick(t *testing.T) ops.SyncReport {
	t.Helper()
	report, err := ops.SyncNow(context.Background(), r.h.Deps, ops.SyncOptions{Tick: true})
	require.NoError(t, err)
	return report
}

// An unchanged hint, with a listing younger than sync.interval, makes no
// request to the target at all.
func TestAnUnchangedHintListsNothing(t *testing.T) {
	r := newHintRig(t)
	r.hints.Set(hintName, "serial=1")

	r.tick(t)
	require.Equal(t, 1, r.lists(), "the first read of a hint did not list")

	report := r.tick(t)
	assert.Equal(t, 1, r.lists(), "an unchanged hint listed the target")
	assert.Contains(t, report.Skipped, "hint unchanged")
	assert.Contains(t, report.Summary(), "last list")
}

// A changed hint lists, and the change is recorded with its time.
func TestAChangedHintLists(t *testing.T) {
	r := newHintRig(t)
	r.hints.Set(hintName, "serial=1")
	r.tick(t)
	first := r.state(t).HintSeen
	require.NotNil(t, first)
	assert.Equal(t, domain.HintOK, first.State)

	r.hints.Set(hintName, "serial=2")
	r.tick(t)
	assert.Equal(t, 2, r.lists(), "a changed hint did not list")
	assert.NotEqual(t, first.Digest, r.state(t).HintSeen.Digest, "the new set was not recorded")
}

// Once the last listing is older than sync.interval, the target is listed
// whatever the hint says: the safety poll.
func TestTheSafetyPollListsWhateverTheHintSays(t *testing.T) {
	r := newHintRig(t)
	r.hints.Set(hintName, "serial=1")
	r.tick(t)

	inst := installation(t, r.h)
	inst.Sync.LastFetch.At = domain.NewTime(r.h.Deps.Now().Add(-domain.DefaultSyncInterval - time.Second))
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	r.tick(t)
	assert.Equal(t, 2, r.lists(), "a listing older than sync.interval was not repeated")
}

// A hint that cannot be read counts as unchanged: no listing until the safety
// poll, no failure, and its state recorded once.
func TestAnUnreadableHintWaitsForTheSafetyPoll(t *testing.T) {
	r := newHintRig(t)
	r.hints.Set(hintName, "serial=1")
	r.tick(t)

	r.hints.Err = errors.New("lookup _hint.example.org: no such host")
	report := r.tick(t)
	assert.Equal(t, 1, r.lists(), "an unreadable hint listed the target")
	assert.NotEmpty(t, report.Skipped)
	seen := r.state(t).HintSeen
	assert.Equal(t, domain.HintUnreadable, seen.State)
	assert.Equal(t, r.h.Deps.Now().UTC(), seen.Since.UTC())
}

// A set past the bounds is no hint at all.
func TestAnOversizedHintIsUnreadable(t *testing.T) {
	r := newHintRig(t)
	r.hints.Set(hintName, "1", "2", "3", "4", "5", "6", "7", "8", "9")
	r.tick(t)
	assert.Equal(t, 1, r.lists(), "a machine that never listed waited for a hint")
	assert.Equal(t, domain.HintUnreadable, r.state(t).HintSeen.State)
	r.tick(t)
	assert.Equal(t, 1, r.lists(), "an oversized hint counted as a change")
}

// A change met by an unreachable target is not taken as seen: the next tick
// lists again.
func TestAChangeTheTargetDidNotAnswerIsListedAgain(t *testing.T) {
	r := newHintRig(t)
	r.hints.Set(hintName, "serial=1")
	r.tick(t)

	r.hints.Set(hintName, "serial=2")
	r.objects.list = errors.New("connection refused")
	assert.Equal(t, domain.SyncUnreachable, r.tick(t).Result)
	r.objects.list = nil
	r.tick(t)
	assert.Equal(t, 3, r.lists(), "a change the target did not answer was taken as seen")
}

// Without a hint, every tick lists, as before.
func TestWithoutAHintEveryTickLists(t *testing.T) {
	r := newHintRig(t)
	inst := installation(t, r.h)
	inst.Sync.Hint = ""
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	r.tick(t)
	r.tick(t)
	assert.Equal(t, 2, r.lists())
	assert.Zero(t, r.hints.Reads(), "a machine with no hint read one")
}

// The timer's cycle waits out a random spread before it lists a changed hint,
// so machines do not all list in the same second; an operator's does not.
func TestAChangedHintIsSpreadOnlyOnTheTimersTick(t *testing.T) {
	r := newHintRig(t)
	inst := installation(t, r.h)
	inst.Sync.HintSpread = "45s"
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	var slept []time.Duration
	r.h.Deps.Sleep = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}

	r.hints.Set(hintName, "serial=1")
	r.syncOK(t)
	assert.Empty(t, slept, "an operator's sync waited")

	r.hints.Set(hintName, "serial=2")
	_, err := ops.SyncNow(context.Background(), r.h.Deps, ops.SyncOptions{Tick: true})
	require.NoError(t, err)
	require.Len(t, slept, 1, "the timer's tick did not spread a changed hint")
	assert.LessOrEqual(t, slept[0], 45*time.Second)
}

// The settings, validated at the door; clearing the hint clears what it said.
func TestTheSyncHintSettings(t *testing.T) {
	r := newHintRig(t)
	r.hints.Set(hintName, "serial=1")
	r.tick(t)
	require.NotNil(t, r.state(t).HintSeen)

	for name, value := range map[string]string{
		"sync.hint": "not a name", "sync.hint_interval": "5s", "sync.hint_spread": "-1s",
		"sync.hint_resolver": "https://dns.example/dns-query",
	} {
		err := setSettings(t, r.h, map[string]string{name: value})
		require.Error(t, err, "%s=%s was taken", name, value)
	}
	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.hint_interval": "30s", "sync.hint_spread": "10s"}))
	assert.Equal(t, 30*time.Second, r.state(t).TimerInterval())

	_, err := ops.SetSettings(context.Background(), r.h.Deps, ops.SetSettingsOptions{Unset: []string{"sync.hint"}})
	require.NoError(t, err)
	s := r.state(t)
	assert.Empty(t, s.Hint)
	assert.Nil(t, s.HintSeen, "clearing the hint kept what it said")
}

// With a hint, the sync timer ticks every hint interval, with a third of it
// as its delay.
func TestTheSyncTimerTicksAtTheHintInterval(t *testing.T) {
	h, unitDir := followingMachine(t, "")
	require.NoError(t, setSettings(t, h, map[string]string{
		"sync.enabled": "true", "sync.authority": authorityKey, "sync.target": "file:///srv/state",
		"sync.hint": hintName, "sync.hint_interval": "30s",
	}))
	body, err := os.ReadFile(filepath.Join(unitDir, "demo-sync.timer"))
	require.NoError(t, err)
	timer := string(body)
	assert.Contains(t, timer, "OnUnitActiveSec=30\n")
	assert.Contains(t, timer, "RandomizedDelaySec=10\n")
}

// doctor warns when the hint has not been readable for three intervals, in a
// check of its own, so a target that has failed as long hides nothing (#483).
func TestDoctorWarnsOfAHintUnreadableForThreeIntervals(t *testing.T) {
	r := newHintRig(t)
	inst := installation(t, r.h)
	now := r.h.Deps.Now()
	long := domain.NewTime(now.Add(-3*domain.DefaultSyncInterval - time.Minute))
	inst.Sync.LastFetch = &domain.SyncFetch{At: domain.NewTime(now), Result: domain.SyncUnreachable}
	inst.Sync.LastReached = long
	inst.Sync.HintSeen = &domain.SyncHint{State: domain.HintUnreadable, Since: long}
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))

	report, err := ops.Doctor(context.Background(), r.h.Deps)
	require.NoError(t, err)
	byID := map[string]events.CheckResult{}
	for _, res := range report.Results {
		byID[res.ID] = res
	}
	require.Contains(t, byID, "sync.hint", "no check reports the hint")
	assert.Equal(t, events.CheckWarn, byID["sync.hint"].Status)
	assert.Contains(t, byID["sync.hint"].Message, hintName)
	assert.True(t, strings.Contains(byID["sync.hint"].Remedy, "TXT"), byID["sync.hint"].Remedy)
	assert.Equal(t, events.CheckWarn, byID["sync.authority"].Status, "the target's silence went unreported")
	assert.Contains(t, byID["sync.authority"].Message, "has not answered")
}

// Only the timer's tick reads the hint: an operator's sync now, after fixing
// the target's access, and a dry run always list (#483).
func TestAnOperatorsSyncAlwaysLists(t *testing.T) {
	r := newHintRig(t)
	r.hints.Set(hintName, "serial=1")
	r.tick(t)
	require.Equal(t, 1, r.lists())

	report := r.syncOK(t)
	assert.Empty(t, report.Skipped, "an operator's sync was skipped")
	assert.Equal(t, 2, r.lists(), "an operator's sync did not list")
	_, err := ops.SyncNow(context.Background(), r.h.Deps, ops.SyncOptions{Options: ops.Options{DryRun: true}})
	require.NoError(t, err)
	assert.Equal(t, 3, r.lists(), "a dry run did not list")
}

// The largest spread the setting parses neither panics nor waits past
// sync.interval (#483).
func TestTheLargestSpreadWaitsNoLongerThanTheInterval(t *testing.T) {
	r := newHintRig(t)
	inst := installation(t, r.h)
	inst.Sync.HintSpread = time.Duration(math.MaxInt64).String()
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	var slept []time.Duration
	r.h.Deps.Sleep = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}
	r.hints.Set(hintName, "serial=1")
	r.tick(t)
	require.Len(t, slept, 1)
	assert.LessOrEqual(t, slept[0], domain.DefaultSyncInterval)
}

// savesFailing fails every installation save after the first n.
type savesFailing struct {
	ports.StateStore
	n     int
	saves int
}

func (s *savesFailing) SaveInstallation(ctx context.Context, inst domain.Installation) error {
	s.saves++
	if s.saves > s.n {
		return domain.ErrLocked
	}
	return s.StateStore.SaveInstallation(ctx, inst)
}

// A sync that listed and recorded what it found is done: failing to write the
// hint after it warns, and the next tick lists once more (#483).
func TestAHintThatCannotBeRecordedFailsNoCompletedSync(t *testing.T) {
	r := newHintRig(t)
	r.hints.Set(hintName, "serial=1")
	failing := &savesFailing{StateStore: r.h.Deps.State, n: 1}
	r.h.Deps.State = failing
	report, err := ops.SyncNow(context.Background(), r.h.Deps, ops.SyncOptions{Tick: true})
	require.NoError(t, err, "a sync that listed failed on the hint's write")
	assert.NotEmpty(t, report.Result)
	assert.Equal(t, 1, r.lists())

	// The hint was not recorded, so the next tick, the write working again,
	// takes it as changed and lists once more.
	r.h.Deps.State = failing.StateStore
	r.tick(t)
	assert.Equal(t, 2, r.lists(), "the tick after a failed hint write did not list again")
}

// A cycle writes the hint only if it is still what that cycle read, so an
// older cycle cannot put back what a newer one replaced (#483).
func TestAnOlderCycleDoesNotOverwriteANewerHint(t *testing.T) {
	r := newHintRig(t)
	inst := installation(t, r.h)
	inst.Sync.HintSpread = "10s"
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	newer := &domain.SyncHint{Digest: "newer", State: domain.HintOK, Since: domain.NewTime(r.h.Deps.Now())}
	r.h.Deps.Sleep = func(ctx context.Context, _ time.Duration) error {
		// Another cycle finishes while this one waits out its spread.
		now, err := r.h.Deps.State.LoadInstallation(ctx)
		if err != nil {
			return err
		}
		now.Sync.HintSeen = newer
		return r.h.Deps.State.SaveInstallation(ctx, now)
	}
	r.hints.Set(hintName, "serial=1")
	r.tick(t)
	assert.Equal(t, "newer", r.state(t).HintSeen.Digest, "an older cycle overwrote a newer hint")
}

// What the hint's check says when it does not warn: sync off is not "no hint",
// and a hint unreadable for a while still has the target listed (#483).
func TestTheHintCheckSaysWhyItIsQuiet(t *testing.T) {
	r := newHintRig(t)
	check := func() events.CheckResult {
		t.Helper()
		report, err := ops.Doctor(context.Background(), r.h.Deps)
		require.NoError(t, err)
		for _, res := range report.Results {
			if res.ID == "sync.hint" {
				return res
			}
		}
		t.Fatal("no sync.hint check")
		return events.CheckResult{}
	}
	inst := installation(t, r.h)
	inst.Sync.HintSeen = &domain.SyncHint{State: domain.HintUnreadable, Since: domain.NewTime(r.h.Deps.Now())}
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	res := check()
	assert.Equal(t, events.CheckOK, res.Status)
	assert.Contains(t, res.Message, "listed every sync.interval", "a briefly unreadable hint read as fine")

	inst.Sync.Enabled = false
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	assert.NotContains(t, check().Message, "no sync hint is set", "sync off with a hint read as no hint")
}
