package suite

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/plain"
	"github.com/morzecrew/morzer/test/fakes"
)

// warnings collects the warnings an operation publishes.
type warnings struct {
	mu   sync.Mutex
	seen []string
}

func (w *warnings) Handle(e events.Event) {
	if e.Kind == events.KindMessage && e.Level == events.LevelWarn {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.seen = append(w.seen, e.Message)
	}
}

func (w *warnings) all() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(w.seen, "\n")
}

// An operation that made the facts carries the run's outcome, and plain
// output shows the run as its own operation after the one it followed (#490).
func TestAnOperationCarriesItsFactsRun(t *testing.T) {
	f := newFactsRig(t)
	var out bytes.Buffer
	defer f.h.Deps.Bus.Subscribe(plain.New(&out, false))()
	// A second passes at every reading, so the run takes some.
	var mu sync.Mutex
	now := f.h.Deps.Now()
	f.h.Deps.Now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(time.Second)
		return now
	}

	res, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err)
	require.NotNil(t, res.Facts, "the apply did not say its facts ran")
	assert.True(t, res.Facts.Ran)
	assert.True(t, res.Facts.OK)
	assert.Empty(t, res.Facts.Problem)
	assert.Positive(t, res.Facts.Ms, "the run's time was not measured")

	printed := out.String()
	done := strings.Index(printed, "done in")
	task := strings.Index(printed, "run task entry")
	require.NotEqual(t, -1, done, "the apply's completion was not printed:\n%s", printed)
	require.NotEqual(t, -1, task, "the facts run was not printed:\n%s", printed)
	assert.Less(t, done, task, "the facts run was printed before the apply finished")
}

// A facts task that fails leaves the operation it followed succeeded, and
// says the previous facts stay.
func TestAFailingFactsTaskLeavesTheOperationSucceeded(t *testing.T) {
	f := newFactsRig(t)
	before := f.state(t).Facts.Digest
	f.h.Runtime.OneShotResults["app"] = ports.ExitResult{ExitCode: 3}
	var warned warnings
	defer f.h.Deps.Bus.Subscribe(&warned)()
	var out bytes.Buffer
	defer f.h.Deps.Bus.Subscribe(plain.New(&out, false))()

	res, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err, "a failing facts task failed the apply")
	// The hint a task run gives points at output a facts run never shows,
	// and a terminal shows the warning, not the step's hint.
	assert.Contains(t, out.String(), "`morzer task run entry --output` shows it")
	assert.NotContains(t, out.String(), "under `data` with --json")
	assert.Contains(t, warned.all(), "`morzer task run entry --output`")
	require.NotNil(t, res.Facts)
	assert.True(t, res.Facts.Ran)
	assert.False(t, res.Facts.OK)
	assert.Equal(t, "the facts task exited 3", res.Facts.Problem)
	assert.Contains(t, warned.all(), "the previous facts stay")
	assert.Equal(t, before, f.state(t).Facts.Digest)
}

// A machine that makes no facts gets no field and no extra output.
func TestAnOperationWithNoFactsSaysNothingOfThem(t *testing.T) {
	h := newHarness(t)
	h.install()
	var out bytes.Buffer
	defer h.Deps.Bus.Subscribe(plain.New(&out, false))()

	res, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Nil(t, res.Facts)
	assert.NotContains(t, out.String(), "run task")
}

// A run another refresh holds the way for is skipped, and said so.
func TestASkippedFactsRunIsNotARun(t *testing.T) {
	f := newFactsRig(t)
	release, err := f.h.Deps.Locker.Acquire(context.Background(), "facts", ports.LockOptions{})
	require.NoError(t, err)
	defer func() { _ = release() }()

	res, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err)
	require.NotNil(t, res.Facts)
	assert.False(t, res.Facts.Ran)
}

// A stopped installation's facts run gives way, and says so.
func TestAStoppedInstallationsFactsRunIsNotARun(t *testing.T) {
	ctx := context.Background()
	f := newFactsRig(t)
	_, err := ops.Stop(ctx, f.h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	runs := len(f.h.Runtime.OneShots)

	identity := filepath.Join(t.TempDir(), "next.age")
	recipient, err := sopsage.GenerateIdentity(identity)
	require.NoError(t, err)
	res, err := ops.SetSettings(ctx, f.h.Deps, ops.SetSettingsOptions{Set: map[string]string{"sync.recipient": recipient}})
	require.NoError(t, err)
	require.NotNil(t, res.Facts, "a stopped machine's run said nothing")
	assert.False(t, res.Facts.Ran)
	assert.Len(t, f.h.Runtime.OneShots, runs, "the facts task ran on a stopped installation")
}

// onFactsTask runs a hook when the facts task starts; an error from it is the
// task's.
type onFactsTask struct {
	*fakes.Runtime
	hook func() error
}

func (r onFactsTask) RunOneShot(
	ctx context.Context, cfg ports.RuntimeConfig, service string, opts ports.RunOptions,
) (ports.ExitResult, error) {
	if slices.Contains(opts.Argv, "relay-entry") {
		if err := r.hook(); err != nil {
			return ports.ExitResult{}, err
		}
	}
	return r.Runtime.RunOneShot(ctx, cfg, service, opts)
}

// onLock runs a hook before each lock is taken; an error from it refuses the
// lock.
type onLock struct {
	ports.Locker
	hook func(name string) error
}

func (l onLock) Acquire(ctx context.Context, name string, opts ports.LockOptions) (func() error, error) {
	if err := l.hook(name); err != nil {
		return func() error { return nil }, err
	}
	return l.Locker.Acquire(ctx, name, opts)
}

// onSign runs a hook when the facts are signed; an error from it is the
// signer's.
type onSign struct {
	ports.Signer
	comment string
	hook    func() error
}

func (s onSign) Sign(ctx context.Context, data []byte, comment string) (ports.Signature, error) {
	if comment == s.comment {
		if err := s.hook(); err != nil {
			return ports.Signature{}, err
		}
	}
	return s.Signer.Sign(ctx, data, comment)
}

// stopNow writes the installation down as stopped, as a `morzer stop` that
// landed then would.
func stopNow(t *testing.T, h *harness) {
	t.Helper()
	inst := installation(t, h)
	inst.Stopped = &domain.Stop{At: domain.NewTime(time.Now()), Reason: "maintenance", OperationID: "op_stop"}
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
}

// An interrupted facts run leaves the operation succeeded, records nothing,
// and says the run was interrupted and the previous facts stay.
func TestAnInterruptedFactsRunSaysSo(t *testing.T) {
	f := newFactsRig(t)
	before := f.state(t).Facts
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.h.Deps.Runtime = onFactsTask{Runtime: f.h.Runtime, hook: func() error {
		cancel()
		return context.Canceled
	}}
	var warned warnings
	defer f.h.Deps.Bus.Subscribe(&warned)()

	res, err := ops.Apply(ctx, f.h.Deps, ops.Options{})
	require.NoError(t, err, "an interrupted facts run failed the apply")
	require.NotNil(t, res.Facts)
	assert.False(t, res.Facts.OK)
	assert.Contains(t, res.Facts.Problem, "interrupted")
	assert.Contains(t, warned.all(), "interrupted")
	assert.Contains(t, warned.all(), "the previous facts stay")
	assert.NotContains(t, warned.all(), "cannot record", "an interrupted run tried to record under the cancelled context")
	assert.Equal(t, 1, strings.Count(warned.all(), "the previous facts stay"), warned.all())
	assert.NotContains(t, warned.all(), "facts task entry", "an interrupted run warned twice")
	assert.Equal(t, before, f.state(t).Facts, "an interrupted run changed the recorded facts")
}

// An unattended sync that applies a document prints the facts run after it,
// as an operator's command does, and its result carries the run.
func TestAnUnattendedSyncShowsItsFactsRun(t *testing.T) {
	f := newFactsRig(t)
	f.publish(t, 100, "parameters:\n  log_level: debug\n")
	var out bytes.Buffer
	defer f.h.Deps.Bus.Subscribe(plain.New(&out, false))()

	report, err := ops.SyncNow(context.Background(), f.h.Deps, ops.SyncOptions{Tick: true})
	require.NoError(t, err)
	require.Equal(t, domain.SyncOK, report.Result)
	require.NotNil(t, report.Facts, "the sync did not say its facts ran")
	assert.True(t, report.Facts.Ran)
	assert.True(t, report.Facts.OK)

	printed := out.String()
	change := strings.Index(printed, "done in")
	task := strings.Index(printed, "run task entry")
	require.NotEqual(t, -1, change, "the change's completion was not in the log:\n%s", printed)
	require.NotEqual(t, -1, task, "the facts run was not in the log:\n%s", printed)
	assert.Less(t, change, task)
}

// factsUpgrade is the 1.3.0 fixture publishing the facts task the rig's
// release does.
func factsUpgrade(t *testing.T, h *harness) string {
	t.Helper()
	src := patchManifest(t, stageUpgradeSource(t, h),
		`min_manager_version: "0.0.0"`, `min_manager_version: "0.16.0"`)
	path := filepath.Join(src, "manifest.yaml")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	raw = append(raw, "\ntasks:\n  entry:\n    service: app\n    command: [relay-entry]\n\npublished:\n  task: entry\n"...)
	require.NoError(t, os.WriteFile(path, raw, 0o644))
	return src
}

// Every operation a facts run follows carries it.
func TestEveryOperationCarriesTheFactsRunThatFollowed(t *testing.T) {
	ctx := context.Background()
	f := newFactsRig(t)
	ran := func(t *testing.T, res ops.Result, err error) {
		t.Helper()
		require.NoError(t, err)
		require.NotNil(t, res.Facts, "no facts run on the result")
		assert.True(t, res.Facts.Ran)
		assert.True(t, res.Facts.OK, res.Facts.Problem)
	}

	res, err := ops.ConfigSet(ctx, f.h.Deps, ops.ConfigSetOptions{Set: map[string]string{"http_port": "9000"}})
	ran(t, res, err)
	res, err = ops.ConfigApply(ctx, f.h.Deps, ops.ConfigApplyOptions{
		Change: ops.ConfigChange{Parameters: map[string]string{"http_port": "9001"}},
	})
	ran(t, res, err)

	identity := filepath.Join(t.TempDir(), "next.age")
	recipient, err := sopsage.GenerateIdentity(identity)
	require.NoError(t, err)
	res, err = ops.SetSettings(ctx, f.h.Deps, ops.SetSettingsOptions{Set: map[string]string{"sync.recipient": recipient}})
	ran(t, res, err)

	res, err = ops.Update(ctx, f.h.Deps, ops.UpdateOptions{Ref: factsUpgrade(t, f.h)})
	ran(t, res, err)
	setSchema(t, f.h, 12)
	res, err = ops.Rollback(ctx, f.h.Deps, ops.RollbackOptions{})
	ran(t, res, err)

	_, err = ops.Stop(ctx, f.h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	res, err = ops.Start(ctx, f.h.Deps, ops.Options{})
	ran(t, res, err)

	f.h.setHookEnv()
	_, err = ops.Backup(ctx, f.h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	res, err = ops.Restore(ctx, f.h.Deps, ops.RestoreOptions{
		Options: ops.Options{Force: true}, ConfirmedInstallationID: f.inst.ID,
	})
	ran(t, res, err)
}

// A stop that lands while the facts run is under way, before its task starts,
// makes it give way: nothing ran, and nothing is recorded (#496).
func TestAStopDuringTheFactsRunIsNotARun(t *testing.T) {
	for _, lock := range []string{"facts", "deployment"} {
		t.Run("as it takes the "+lock+" lock", func(t *testing.T) {
			f := newFactsRig(t)
			before := f.state(t).Facts
			began, stopped := false, false
			f.h.Deps.Locker = onLock{Locker: f.h.Deps.Locker, hook: func(name string) error {
				began = began || name == "facts"
				if began && name == lock && !stopped {
					stopped = true
					stopNow(t, f.h)
				}
				return nil
			}}
			var warned warnings
			defer f.h.Deps.Bus.Subscribe(&warned)()

			res, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
			require.NoError(t, err)
			require.True(t, stopped, "the stop never landed")
			require.NotNil(t, res.Facts)
			assert.False(t, res.Facts.Ran, "a task that never started counted as run")
			assert.Empty(t, res.Facts.Problem)
			assert.Empty(t, warned.all())
			assert.Equal(t, before, f.state(t).Facts, "a run that gave way recorded a problem")
		})
	}
}

// An interrupt after the task, while signing or while waiting to record, is
// one interruption: one warning, nothing recorded (#496).
func TestAnInterruptAfterTheTaskWarnsOnce(t *testing.T) {
	for _, phase := range []string{"signing", "recording"} {
		t.Run(phase, func(t *testing.T) {
			f := newFactsRig(t)
			before := f.state(t).Facts
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			interrupt := func() error {
				cancel()
				return context.Canceled
			}
			if phase == "signing" {
				f.h.Deps.Signer = onSign{Signer: f.h.Deps.Signer,
					comment: domain.FactsComment(f.inst.Product, f.inst.ID), hook: interrupt}
			} else {
				began, taken := false, 0
				f.h.Deps.Locker = onLock{Locker: f.h.Deps.Locker, hook: func(name string) error {
					began = began || name == "facts"
					if began && name == "deployment" {
						if taken++; taken == 2 {
							return interrupt()
						}
					}
					return nil
				}}
			}
			var warned warnings
			defer f.h.Deps.Bus.Subscribe(&warned)()

			res, err := ops.Apply(ctx, f.h.Deps, ops.Options{})
			require.NoError(t, err)
			require.NotNil(t, res.Facts)
			assert.False(t, res.Facts.OK)
			assert.Equal(t, "the facts run was interrupted", res.Facts.Problem)
			assert.Equal(t, 1, strings.Count(warned.all(), "facts:"), warned.all())
			assert.Contains(t, warned.all(), "the facts run was interrupted; the previous facts stay")
			assert.Equal(t, before, f.state(t).Facts)
		})
	}
}

// A record that fails to read the installed release is a failure to record,
// not a recipient or release that changed (#496).
func TestAnUnreadableReleaseAfterTheTaskIsNotTakenForAChange(t *testing.T) {
	f := newFactsRig(t)
	var fail sync.Mutex
	failing := false
	f.h.Deps.State = currentFails{StateStore: f.h.Deps.State, fail: func() bool { fail.Lock(); defer fail.Unlock(); return failing }}
	f.h.Deps.Runtime = onFactsTask{Runtime: f.h.Runtime, hook: func() error {
		fail.Lock()
		failing = true
		fail.Unlock()
		return nil
	}}

	res, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err)
	require.NotNil(t, res.Facts)
	assert.False(t, res.Facts.OK)
	assert.Equal(t, "the facts could not be recorded", res.Facts.Problem,
		"a release that could not be read was reported as one that changed")
}

// currentFails is a state store whose installed release cannot be read once
// fail says so.
type currentFails struct {
	ports.StateStore
	fail func() bool
}

func (c currentFails) CurrentRelease(ctx context.Context) (domain.ReleaseRecord, error) {
	if c.fail() {
		return domain.ReleaseRecord{}, domain.Internal(nil, "the installed release cannot be read")
	}
	return c.StateStore.CurrentRelease(ctx)
}

// Facts made for a recipient that changed while the task ran are not kept,
// and the run says so rather than reading as a success (#496).
func TestFactsMadeForAChangedRecipientAreNotReportedKept(t *testing.T) {
	f := newFactsRig(t)
	next, err := sopsage.GenerateIdentity(filepath.Join(t.TempDir(), "next.age"))
	require.NoError(t, err)
	f.h.Deps.Runtime = onFactsTask{Runtime: f.h.Runtime, hook: func() error {
		inst := installation(t, f.h)
		inst.Sync.Recipient = next
		return f.h.Deps.State.SaveInstallation(context.Background(), inst)
	}}
	var warned warnings
	defer f.h.Deps.Bus.Subscribe(&warned)()

	res, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err)
	require.NotNil(t, res.Facts)
	assert.True(t, res.Facts.Ran)
	assert.False(t, res.Facts.OK, "facts that were not kept read as a success")
	assert.Equal(t, "the recipient or the release changed while the task ran", res.Facts.Problem)
	assert.Contains(t, warned.all(), "these facts were not kept")
}

// onSave runs a hook before each save of the installation; an error from it
// is the store's.
type onSave struct {
	ports.StateStore
	hook func() error
}

func (s onSave) SaveInstallation(ctx context.Context, inst domain.Installation) error {
	if err := s.hook(); err != nil {
		return err
	}
	return s.StateStore.SaveInstallation(ctx, inst)
}

// A good task whose facts cannot be recorded warns once, saying why and that
// the previous facts stay, and leaves the operation succeeded (#496).
func TestAFactsRecordThatFailsWarnsOnce(t *testing.T) {
	f := newFactsRig(t)
	before := f.state(t).Facts
	// New facts, so there is a record to save.
	f.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: relayFacts + "port=4433\n"}
	began, failed := false, false
	f.h.Deps.Locker = onLock{Locker: f.h.Deps.Locker, hook: func(name string) error {
		began = began || name == "facts"
		return nil
	}}
	f.h.Deps.State = onSave{StateStore: f.h.Deps.State, hook: func() error {
		if began && !failed {
			failed = true
			return errors.New("disk full")
		}
		return nil
	}}
	var warned warnings
	defer f.h.Deps.Bus.Subscribe(&warned)()

	res, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err)
	require.True(t, failed, "the record was never saved")
	require.NotNil(t, res.Facts)
	assert.Equal(t, "the facts could not be recorded", res.Facts.Problem)
	assert.Equal(t, 1, strings.Count(warned.all(), "facts"+":"), "the failure did not warn once:\n%s", warned.all())
	assert.Contains(t, warned.all(), "disk full")
	assert.Contains(t, warned.all(), "the previous facts stay")
	assert.Equal(t, before, f.state(t).Facts)
}
