package suite

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// The reads `morzer tui` is built from, held to RFC 0073 decision 4: opening
// the console writes nothing.
//
// Each port the reads are handed refuses every method that changes something,
// so a read that writes fails here by name rather than passing because the
// write happened to land somewhere nobody looked. The CLI half of the same
// proof, through the wiring the console uses in production, compares the
// installation's tree before and after (internal/cli).

var errWrite = errors.New("the console wrote")

// writes records every write a read attempted, because a read may swallow the
// error a refused write returns -- `status` tolerates a failed lock query -- and
// a refusal nobody sees proves nothing.
type writes struct {
	mu    sync.Mutex
	calls []string
}

func (w *writes) refuse(method string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, method)
	return errWrite
}

func (w *writes) seen() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.calls...)
}

type readOnlyState struct {
	w *writes
	ports.StateStore
}

func (r readOnlyState) SaveInstallation(context.Context, domain.Installation) error {
	return r.w.refuse("State.SaveInstallation")
}
func (r readOnlyState) SetCurrentRelease(context.Context, domain.ReleaseRecord) error {
	return r.w.refuse("State.SetCurrentRelease")
}
func (r readOnlyState) ClearCurrentRelease(context.Context) error {
	return r.w.refuse("State.ClearCurrentRelease")
}
func (r readOnlyState) SetUpdateCandidate(context.Context, domain.UpdateCandidate) error {
	return r.w.refuse("State.SetUpdateCandidate")
}
func (r readOnlyState) ClearUpdateCandidate(context.Context) error {
	return r.w.refuse("State.ClearUpdateCandidate")
}
func (r readOnlyState) AppendOperation(context.Context, domain.OperationRecord) error {
	return r.w.refuse("State.AppendOperation")
}

type readOnlyLocker struct {
	w *writes
	ports.Locker
}

func (r readOnlyLocker) Acquire(context.Context, string, ports.LockOptions) (func() error, error) {
	return nil, r.w.refuse("Locker.Acquire")
}

type readOnlyRuntime struct {
	w *writes
	ports.Runtime
}

func (r readOnlyRuntime) Pull(context.Context, ports.RuntimeConfig, []string) error {
	return r.w.refuse("Runtime.Pull")
}
func (r readOnlyRuntime) Up(context.Context, ports.RuntimeConfig, ports.UpOptions) error {
	return r.w.refuse("Runtime.Up")
}
func (r readOnlyRuntime) Down(context.Context, ports.RuntimeConfig, ports.DownOptions) error {
	return r.w.refuse("Runtime.Down")
}
func (r readOnlyRuntime) Restart(context.Context, ports.RuntimeConfig, []string) error {
	return r.w.refuse("Runtime.Restart")
}
func (r readOnlyRuntime) Stop(context.Context, ports.RuntimeConfig, []string, time.Duration) error {
	return r.w.refuse("Runtime.Stop")
}
func (r readOnlyRuntime) Start(context.Context, ports.RuntimeConfig, []string) error {
	return r.w.refuse("Runtime.Start")
}
func (r readOnlyRuntime) RunOneShot(context.Context, ports.RuntimeConfig, string, ports.RunOptions) (ports.ExitResult, error) {
	return ports.ExitResult{}, r.w.refuse("Runtime.RunOneShot")
}
func (r readOnlyRuntime) Exec(context.Context, ports.RuntimeConfig, string, []string) (ports.ExitResult, error) {
	return ports.ExitResult{}, r.w.refuse("Runtime.Exec")
}
func (r readOnlyRuntime) ExecInteractive(context.Context, ports.RuntimeConfig, string, []string, ports.ExecIO) (int, error) {
	return 0, r.w.refuse("Runtime.ExecInteractive")
}

type readOnlyBackup struct {
	w *writes
	ports.BackupEngine
}

func (r readOnlyBackup) Create(context.Context, ports.Scope, map[string]string) (ports.BackupRef, error) {
	return ports.BackupRef{}, r.w.refuse("Backup.Create")
}
func (r readOnlyBackup) Verify(context.Context, ports.BackupRef) error {
	return r.w.refuse("Backup.Verify")
}
func (r readOnlyBackup) Restore(context.Context, ports.BackupRef, ports.RestoreOptions) error {
	return r.w.refuse("Backup.Restore")
}
func (r readOnlyBackup) Prune(context.Context, ports.RetentionPolicy) ([]ports.BackupRef, error) {
	return nil, r.w.refuse("Backup.Prune")
}

// readOnlyFor is the host's dependencies scoped to product, with every port the
// console's reads touch refusing writes.
func (m *host) readOnlyFor(product string, w *writes) *ops.Deps {
	paths := domain.PathsUnder(m.Root, product)
	d := *m.Deps
	d.Paths = paths
	d.State = readOnlyState{w, state.New(paths)}
	d.StateFor = func(p domain.Paths) ports.StateStore { return readOnlyState{w, state.New(p)} }
	d.Locker = readOnlyLocker{w, fakes.NewLocker()}
	d.Runtime = readOnlyRuntime{w, m.Runtime}
	d.Backup = readOnlyBackup{w, fakes.NewBackup()}
	d.Health = fakes.NewHealth()
	// Decision 24: no console read fetches, or reaches a target, the
	// manager feed or a notifier. Each is present, so a nil check does not
	// hide a call, and any call panics with the port's name in the trace.
	d.Source = struct{ ports.ReleaseSource }{}
	d.Targets = struct{ ports.BackupTarget }{}
	d.ManagerFeed = struct{ ports.ManagerFeed }{}
	d.Notifier = struct{ ports.Notifier }{}
	return &d
}

func TestTheConsolesReadsWriteNothing(t *testing.T) {
	m := newHost(t, "demo", "wiki", "bare")
	m.install("demo", 18081)
	m.install("wiki", 18082)
	m.Runtime.Running = map[string]int{"demo": 1}
	m.Runtime.Total = map[string]int{"demo": 2, "wiki": 1}
	ctx := context.Background()
	w := &writes{}

	entries, err := ops.ListInstallations(ctx, m.readOnlyFor("demo", w), ops.ListOptions{})
	require.NoError(t, err)
	assert.Len(t, entries, 3)

	for _, product := range []string{"demo", "wiki", "bare"} {
		d := m.readOnlyFor(product, w)

		status, err := ops.GetStatus(ctx, d)
		require.NoError(t, err, product)
		assert.Equal(t, "inst_"+product, status.InstallationID)

		_, err = ops.InstalledReleases(ctx, d)
		require.NoError(t, err, product)
		_, err = d.Backup.List(ctx)
		require.NoError(t, err, product)
		_, err = ops.ListHistory(ctx, d, 20)
		require.NoError(t, err, product)
	}
	assert.Empty(t, w.seen(), "a read attempted a write")
}

// TestTheConsolesReadsRunTogether is decision 5's premise: once each product's
// dependencies are built, reading several at once through them is safe. Run
// under the race detector by `just ci`.
func TestTheConsolesReadsRunTogether(t *testing.T) {
	m := newHost(t, "demo", "wiki")
	m.install("demo", 18081)
	m.install("wiki", 18082)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	w := &writes{}
	deps := map[string]*ops.Deps{"demo": m.readOnlyFor("demo", w), "wiki": m.readOnlyFor("wiki", w)}
	errs := make(chan error, 8)
	for range 4 {
		for product, d := range deps {
			go func() {
				s, err := ops.GetStatus(ctx, d)
				if err == nil && s.Product != product {
					err = errors.New("status for " + product + " named " + s.Product)
				}
				errs <- err
			}()
		}
	}
	for range 8 {
		require.NoError(t, <-errs)
	}
	assert.Empty(t, w.seen(), "a read attempted a write")
}
