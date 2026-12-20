package suite

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/render/gotemplate"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/logging"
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

// ProbeFileSharing writes and removes a file in each directory through a
// container, which doctor's runtime.file-sharing does where the runtime can.
func (r readOnlyRuntime) ProbeFileSharing(context.Context, []string, []string) error {
	return r.w.refuse("Runtime.ProbeFileSharing")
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

// valuesWithheld is a secret store that refuses to decrypt the values.
type valuesWithheld struct{ ports.SecretStore }

func (valuesWithheld) Load(context.Context) (domain.SecretSet, error) {
	return domain.SecretSet{}, errors.New("Secrets.Load hands the console every value")
}

type readOnlySecrets struct {
	w *writes
	ports.SecretStore
}

func (r readOnlySecrets) Set(context.Context, string, domain.Secret) error {
	return r.w.refuse("Secrets.Set")
}
func (r readOnlySecrets) Generate(context.Context, string, ports.GenSpec) error {
	return r.w.refuse("Secrets.Generate")
}
func (r readOnlySecrets) Restore(context.Context, string, domain.Secret, time.Time) error {
	return r.w.refuse("Secrets.Restore")
}
func (r readOnlySecrets) Remove(context.Context, string) error { return r.w.refuse("Secrets.Remove") }
func (r readOnlySecrets) Render(context.Context, string, domain.SecretSchema) ([]ports.RenderedFile, error) {
	return nil, r.w.refuse("Secrets.Render")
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
	// Who the engine reads files as, as on a Mac: with it, doctor builds
	// runtime.file-sharing, the check that writes a probe.
	d.EngineUser = func() (int, int, error) { return 501, 20, nil }
	d.Backup = readOnlyBackup{w, fakes.NewBackup()}
	d.Secrets = readOnlySecrets{w, d.Secrets}
	d.Health = fakes.NewHealth()
	d.Redactor = logging.NewRedactor()
	d.Renderer = gotemplate.New()
	// Decision 24: no console read fetches, or reaches a target, the
	// manager feed or a notifier. Each is present, so a nil check does not
	// hide a call, and any call panics with the port's name in the trace.
	d.Source = struct{ ports.ReleaseSource }{}
	d.Targets = struct{ ports.BackupTarget }{}
	d.Objects = struct{ ports.ObjectStore }{}
	d.ManagerFeed = struct{ ports.ManagerFeed }{}
	d.Notifier = struct{ ports.Notifier }{}
	return &d
}

// reachesEverything gives product's installation every setting that makes
// `doctor` reach off the machine: a backup target, a git sync target, and the
// release and manager checks on. Without them the checks that call those ports
// return before calling, and leaving them out would prove nothing.
func (m *host) reachesEverything(product string) {
	m.t.Helper()
	ctx := context.Background()
	store := state.New(domain.PathsUnder(m.Root, product))
	inst, err := store.LoadInstallation(ctx)
	require.NoError(m.t, err)
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "s3://backups.example.invalid/" + product}}
	inst.Sync.Target = "git+ssh://git@git.example.invalid/acme/fleet.git"
	inst.Update.Check = true
	inst.Update.ManagerCheck = true
	require.NoError(m.t, store.SaveInstallation(ctx, inst))
}

func TestTheConsolesReadsWriteNothing(t *testing.T) {
	m := newHost(t, "demo", "wiki", "bare")
	m.install("demo", 18081)
	m.install("wiki", 18082)
	m.reachesEverything("demo")
	m.Runtime.Running = map[string]int{"demo": 1}
	m.Runtime.Total = map[string]int{"demo": 2, "wiki": 1}
	ctx := context.Background()
	w := &writes{}
	// What no port sees: a read that writes a file of its own.
	before := filesUnder(t, m.Root)

	entries, err := ops.ListInstallations(ctx, m.readOnlyFor("demo", w), ops.ListOptions{})
	require.NoError(t, err)
	assert.Len(t, entries, 3)

	for _, product := range []string{"demo", "wiki", "bare"} {
		d := m.readOnlyFor(product, w)

		status, err := ops.GetStatus(ctx, d)
		require.NoError(t, err, product)
		assert.Equal(t, "inst_"+product, status.InstallationID)

		// The installations table's row is read for every installation,
		// so from state alone: a runtime, backup engine or health port it
		// called would panic with the port's name (RFC 0083 §5.3).
		stateOnly := *d
		stateOnly.Runtime = struct{ ports.Runtime }{}
		stateOnly.Backup = struct{ ports.BackupEngine }{}
		stateOnly.Health = struct{ ports.HealthWaiter }{}
		summary, err := ops.Summarize(ctx, &stateOnly)
		require.NoError(t, err, product)
		assert.Equal(t, "inst_"+product, summary.InstallationID)
		assert.Empty(t, summary.Problems, product)
		assert.Equal(t, product != "bare", summary.Current != nil, product)

		_, err = ops.InstalledReleases(ctx, d)
		require.NoError(t, err, product)
		_, err = d.Backup.List(ctx)
		require.NoError(t, err, product)
		_, err = ops.ListHistory(ctx, d, 20)
		require.NoError(t, err, product)

		// P2's. An installation with no release has no services, logs
		// or configuration to read, and says so; what matters for it
		// is that nothing was written or reached on the way.
		installed := product != "bare"
		check := func(err error) {
			if installed {
				require.NoError(t, err, product)
			} else {
				require.Error(t, err, "a read of an installation with no release passed")
			}
		}
		_, err = ops.ListServices(ctx, d)
		check(err)
		_, err = ops.LogTail(ctx, d, 100)
		check(err)
		_, err = ops.ConfigList(ctx, d)
		check(err)
		_, err = ops.ListSettings(ctx, d)
		require.NoError(t, err, product)
		_, err = ops.ConfigDiff(ctx, d)
		check(err)
		_, err = ops.SyncStatus(ctx, d)
		require.NoError(t, err, product)
		// Spec 0083 P4: the secrets init left to set, by name, from a
		// store that will not hand the console a value (decision 3).
		sealed := *d
		sealed.Secrets = valuesWithheld{d.Secrets}
		_, err = ops.UnsetSecrets(ctx, &sealed)
		require.NoError(t, err, product)
		report, err := ops.LocalDoctor(ctx, d)
		require.NoError(t, err, product)
		if product == "demo" {
			assert.Subset(t, report.NotRun, []string{
				"release.update-available", "manager.version",
				"backup.target-reachable", "backup.target-freshness",
				"backup.attestations-pushed", "backup.attestations-retained",
				"network.sync_repository",
				"runtime.file-sharing",
			})
			// The crypto report reads local state alone, so the console
			// shows it (RFC 0076 P1).
			ran := map[string]bool{}
			for _, r := range report.Results {
				ran[r.ID] = true
			}
			for _, id := range cryptoIDs {
				assert.True(t, ran[id], "the console's doctor left out %s", id)
			}
		}
	}

	// The setup screen's reads, for an installation not made yet (spec 0083
	// T8): the runtimes, and init's tool checks as the answers change.
	next := m.readOnlyFor("next", w)
	found := ops.RuntimesFound(ctx, next)
	require.NotEmpty(t, found)
	assert.NotEmpty(t, ops.InitToolChecks(ctx, next, ops.InitOptions{Product: "next", Runtime: found[0].Name}))
	assert.NotEmpty(t, ops.InitToolChecks(ctx, next, ops.InitOptions{Product: "next", ReleasePath: "./bundle"}))
	_, err = os.Stat(domain.PathsUnder(m.Root, "next").EtcDir)
	assert.ErrorIs(t, err, os.ErrNotExist, "setup's reads made the installation's directory")

	assert.Empty(t, w.seen(), "a read attempted a write")
	assert.Equal(t, before, filesUnder(t, m.Root), "a read wrote a file")
}

// filesUnder is every file under root, with its size and when it changed.
func filesUnder(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	require.NoError(t, filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if !e.IsDir() {
			out = append(out, fmt.Sprintf("%s %d %s", path, info.Size(), info.ModTime()))
		}
		return nil
	}))
	return out
}

// The console's logs panel shows only what is scrubbed (RFC 0073 decision 10,
// T09): a secret value a service logs never reaches it, and a log that cannot
// be scrubbed is not shown at all.
func TestTheConsolesLogTailIsScrubbedOrNotShown(t *testing.T) {
	const canary = "console-canary-4b1e9a"
	m := newHost(t, "demo")
	m.install("demo", 18081)
	m.Runtime.LogOutput = "app-1  | connecting with " + canary + "\n"
	ctx := context.Background()

	d := m.readOnlyFor("demo", &writes{})
	secrets := fakes.NewSecretStore()
	require.NoError(t, secrets.Set(ctx, "db_password", domain.NewSecret(canary)))
	d.Secrets = secrets

	text, err := ops.LogTail(ctx, d, 100)
	require.NoError(t, err)
	assert.Contains(t, text, "app-1  | connecting with ")
	assert.NotContains(t, text, canary)
	assert.Equal(t, []ports.LogOptions{{Tail: 100}}, m.Runtime.LogRequests, "a bounded tail, not followed")

	secrets.Fail["Load"] = errors.New("the age identity is missing")
	text, err = ops.LogTail(ctx, d, 100)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot be scrubbed")
	assert.Empty(t, text)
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

// The installations table's row says, from the journal alone, what ran last,
// what is running, the newest backup that succeeded and what needs a person
// (RFC 0083 §5.3).
func TestTheConsolesRowReadsTheJournal(t *testing.T) {
	m := newHost(t, "demo")
	m.install("demo", 18081)
	ctx := context.Background()
	store := state.New(domain.PathsUnder(m.Root, "demo"))
	at := func(h int) domain.Time { return domain.Time{Time: time.Date(2026, 12, 13, h, 0, 0, 0, time.UTC)} }
	for _, rec := range []domain.OperationRecord{
		{ID: "op_backup_old", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, StartedAt: at(1), FinishedAt: at(1)},
		{ID: "op_backup_dry", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded, StartedAt: at(2), FinishedAt: at(2), DryRun: true},
		{ID: "op_backup_failed", Type: domain.OpTypeBackup, Status: domain.StatusFailed, StartedAt: at(3), FinishedAt: at(3)},
		{ID: "op_update_held", Type: domain.OpTypeUpdate, Status: domain.StatusManualIntervention, StartedAt: at(4)},
		{ID: "op_backup_now", Type: domain.OpTypeBackup, Status: domain.StatusRunning, StartedAt: at(5)},
	} {
		rec.SchemaVersion = domain.OperationSchemaVersion
		rec.InstallationID = "inst_demo"
		require.NoError(t, store.AppendOperation(ctx, rec))
	}

	d := m.readOnlyFor("demo", &writes{})
	d.Runtime = struct{ ports.Runtime }{}
	d.Backup = struct{ ports.BackupEngine }{}
	// Running is holding the deployment lock: a record left running with
	// nobody holding it is a dead process's, and needs a person (#856).
	locker, ok := d.Locker.(readOnlyLocker)
	require.True(t, ok)
	release, err := locker.Locker.Acquire(ctx, "deployment", ports.LockOptions{
		Owner: ports.LockOwner{OperationID: "op_backup_now", Type: string(domain.OpTypeBackup)},
	})
	require.NoError(t, err)
	defer func() { _ = release() }()
	s, err := ops.Summarize(ctx, d)
	require.NoError(t, err)
	require.NotNil(t, s.LastOperation)
	assert.Equal(t, "op_backup_now", s.LastOperation.ID)
	require.NotNil(t, s.Running)
	assert.Equal(t, "op_backup_now", s.Running.ID)
	require.NotNil(t, s.LastBackup)
	assert.Equal(t, "op_backup_old", s.LastBackup.ID, "a dry run, a failure or one still running backed nothing up")
	require.Len(t, s.NeedsAttention, 1)
	assert.Equal(t, "op_update_held", s.NeedsAttention[0].ID)
}
