package suite

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/backup/hookbackup"
	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// `morzer rollback --restore` (#806): where a rollback is refused because the
// database has moved past what the older release reads, the way back is the
// backup taken on that release, put back by its own restore hook, with the
// older release brought up over it.

// returnHarness is a 1.2.0 deployment updated to 1.3.0, whose migrations went
// to schema 14, past what 1.2.0 reads. The backups are real, encrypted to this
// machine's key and taken by each release's own hook, and 1.3.0's restore hook
// fails: a return that used it instead of 1.2.0's is caught.
//
// rebind attaches a backup engine to the installed release, as every command
// does when it starts.
func returnHarness(t *testing.T) (h *harness, inst domain.Installation, rebind func()) {
	t.Helper()
	return returnHarnessWith(t, nil, nil)
}

// returnHarnessWith is returnHarness with 1.3.0 changed by edit before the
// update installs it, with set as its parameters.
//
// rebind resolves the configuration of the release the pointer names, as
// every command that moves data refuses to start without one.
func returnHarnessWith(
	t *testing.T, edit func(src string), set map[string]string,
) (h *harness, inst domain.Installation, rebind func()) {
	t.Helper()
	return returnHarnessOver(t, nil, edit, set)
}

// returnHarnessOver is returnHarnessWith with base changing the harness, and
// so 1.2.0, before anything is installed.
func returnHarnessOver(
	t *testing.T, base func(h *harness), edit func(src string), set map[string]string,
) (h *harness, inst domain.Installation, rebind func()) {
	t.Helper()
	h = newHarness(t)
	if base != nil {
		base(h)
	}
	h.Deps.Now = steppingClock()
	inst = h.install()
	h.setHookEnv()
	applyBaseline(t, h)

	key := h.Paths.AgeIdentityFile()
	require.NoError(t, os.MkdirAll(filepath.Dir(key), 0o700))
	public, err := sopsage.GenerateIdentity(key)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(h.Paths.BackupsDir(), 0o700))
	at := time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC)
	rebind = func() {
		ctx := context.Background()
		current, err := h.Deps.State.CurrentRelease(ctx)
		require.NoError(t, err)
		rel, err := release.Load(current.Root)
		require.NoError(t, err)
		installed, err := h.Deps.State.LoadInstallation(ctx)
		require.NoError(t, err)
		_, err = h.Deps.RuntimeConfigFor(rel, installed)
		require.NoError(t, err, "a command started now could not resolve %s's configuration", rel.Version())
		h.Deps.Backup = hookbackup.New(hookbackup.Config{
			Hooks: h.Deps.Hooks, Release: rel, Installation: installed, Paths: h.Paths,
			ManagerVersion: "1.0.0",
			// A minute apart, so two backups never share an id.
			Now:        func() time.Time { at = at.Add(time.Minute); return at },
			Recipients: func(context.Context) ([]string, error) { return []string{public}, nil },
		})
	}
	rebind()

	src := stageUpgradeSource(t, h)
	require.NoError(t, os.WriteFile(filepath.Join(src, "hooks", "restore"),
		[]byte("#!/bin/sh\necho 'the newer release restored this' >&2\nexit 1\n"), 0o755))
	if edit != nil {
		edit(src)
	}
	_, err = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src, Parameters: set})
	require.NoError(t, err)
	rebind()
	require.Equal(t, "14", readSchemaMarker(t, h), "1.3.0 did not migrate past what 1.2.0 reads")
	return h, inst, rebind
}

func readSchemaMarker(t *testing.T, h *harness) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(h.Paths.DataDir(), ".schema"))
	require.NoError(t, err)
	return strings.TrimSpace(string(raw))
}

func returnWith(ctx context.Context, h *harness, inst domain.Installation, backupID string) (ops.Result, error) {
	return ops.Rollback(ctx, h.Deps, ops.RollbackOptions{
		Options: ops.Options{Force: true}, Restore: true, BackupID: backupID,
		ConfirmedInstallationID: inst.ID,
	})
}

func installedVersion(ctx context.Context, t *testing.T, h *harness) string {
	t.Helper()
	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	return current.Version.String()
}

func TestARefusedRollbackReturnsWithThePreUpdateBackup(t *testing.T) {
	h, inst, _ := returnHarness(t)
	ctx := context.Background()
	// The newest backup is 1.3.0's, which the default passes over.
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	// It follows a channel whose mark is 1.3.0: going back on purpose lowers it,
	// as a rollback does.
	const channel = "oci://registry.example/demo/bundle:stable"
	marks, err := json.Marshal(domain.ChannelMarks{
		channel: {Version: domain.MustParseVersion("1.3.0"), At: domain.NewTime(h.Deps.Now())},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(h.Paths.ChannelMarksFile(), marks, 0o640))
	following, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	following.Update.Channel = channel
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, following))

	result, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.Error(t, err)
	assert.Equal(t, domain.ExitIncompatible, domain.ExitCode(err))
	report, ok := result.Data.(ops.RollbackReport)
	require.True(t, ok)
	require.NotEmpty(t, report.ReturnBackup, "the refusal does not name a backup taken on 1.2.0")
	assert.NotEqual(t, refs[0].ID, report.ReturnBackup, "the newest backup, taken on 1.3.0, was named")
	assert.Equal(t, refs[0].ID, report.SuggestedBackup)
	assert.Contains(t, domain.AsError(err).Hint,
		"`morzer rollback --to 1.2.0 --restore="+report.ReturnBackup+" --force --confirm <installation-id>`")

	h.Runtime.DownConfigs, h.Runtime.UpConfigs = nil, nil
	result, err = returnWith(ctx, h, inst, "")
	require.NoError(t, err)
	assert.Equal(t, domain.OpTypeRestore, result.Record.Type)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	assert.Equal(t, "1.2.0", result.Record.Flags["return_to"])
	assert.Equal(t, report.ReturnBackup, result.Record.Flags["backup_id"], "the default is not the pre-update backup")

	assert.Equal(t, "1.2.0", installedVersion(ctx, t, h))
	assert.Equal(t, "12", readSchemaMarker(t, h), "the data is not the pre-update backup's")
	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, 12, current.SchemaAtInstall, "the schema recorded is not the database's")
	link, err := os.Readlink(h.Paths.CurrentLink())
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(h.Paths.ReleasesDir(), "1.2.0"), link)

	// Back where an update can start from.
	previous, err := h.Deps.State.PreviousRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.3.0", previous.Version.String())
	assert.Equal(t, "1.2.0", h.marks()[channel].Version.String(), "the followed mark stayed above")

	// What stopped is the release left, and what came up the one returned to.
	require.Len(t, h.Runtime.DownConfigs, 1)
	assert.Equal(t, filepath.Join(h.Paths.ReleasesDir(), "1.3.0"), h.Runtime.DownConfigs[0].WorkingDir)
	require.NotEmpty(t, h.Runtime.UpConfigs)
	for _, cfg := range h.Runtime.UpConfigs {
		assert.Equal(t, filepath.Join(h.Paths.ReleasesDir(), "1.2.0"), cfg.WorkingDir)
	}
}

// The backup must be one the release returned to can read, and the return is
// confirmed as a restore is: each refused before anything stops.
func TestAReturnRefusesWhatItCannotReturnWith(t *testing.T) {
	h, inst, _ := returnHarness(t)
	ctx := context.Background()
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	newerID, preUpdate := refs[0].ID, refs[1].ID
	h.Deps.Backup = withoutData{h.Deps.Backup, preUpdate}
	h.Runtime.Calls = nil

	for name, tc := range map[string]struct {
		opts ops.RollbackOptions
		code int
		says string
	}{
		"without --force": {
			ops.RollbackOptions{Restore: true, ConfirmedInstallationID: inst.ID},
			domain.ExitUsage, "requires --force",
		},
		"without the installation id": {
			ops.RollbackOptions{Options: ops.Options{Force: true}, Restore: true, ConfirmedInstallationID: "inst_other"},
			domain.ExitUsage, "confirming the installation id",
		},
		"a backup taken on the newer release": {
			ops.RollbackOptions{Options: ops.Options{Force: true}, Restore: true, BackupID: newerID,
				ConfirmedInstallationID: inst.ID},
			domain.ExitIncompatible, "taken on 1.3.0, newer than 1.2.0",
		},
		"a backup with nothing of the product's": {
			ops.RollbackOptions{Options: ops.Options{Force: true}, Restore: true, BackupID: preUpdate,
				ConfirmedInstallationID: inst.ID},
			domain.ExitUsage, "holds no product data",
		},
		"as a resume": {
			ops.RollbackOptions{Options: ops.Options{Force: true, Resume: true}, Restore: true,
				ConfirmedInstallationID: inst.ID},
			domain.ExitUsage, "resumed as the restore",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ops.Rollback(ctx, h.Deps, tc.opts)
			require.Error(t, err)
			assert.Equal(t, tc.code, domain.ExitCode(err))
			assert.Contains(t, err.Error(), tc.says)
			assert.Empty(t, h.Runtime.Calls, "a refused return touched the runtime")
			assert.Equal(t, "1.3.0", installedVersion(ctx, t, h))
			assert.Equal(t, "14", readSchemaMarker(t, h))
		})
	}
}

// Killed before the pointer moves, or cut off after, `restore --resume`
// finishes the return, from either release. Cut off before the data, it is
// rolled back instead (#813).
func TestAnInterruptedReturnIsFinishedByRestoreResume(t *testing.T) {
	for _, at := range []string{"Down", "Up"} {
		t.Run("at "+at, func(t *testing.T) {
			h, inst, rebind := returnHarness(t)
			if at == "Down" {
				crashAt(t, h, at, func() { _, _ = returnWith(context.Background(), h, inst, "") })
			} else {
				cancelAt(h, at, func(ctx context.Context) {
					result, err := returnWith(ctx, h, inst, "")
					require.Error(t, err)
					require.Equal(t, domain.StatusInterrupted, result.Record.Status)
					assert.Contains(t, domain.AsError(err).Hint, "morzer restore --resume")
				})
			}

			// A new command, so a new engine, bound to wherever the
			// pointer was left.
			rebind()
			result, err := ops.Restore(context.Background(), h.Deps, ops.RestoreOptions{
				Options: ops.Options{Force: true, Resume: true}, ConfirmedInstallationID: inst.ID,
			})
			require.NoError(t, err)
			assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
			assert.Equal(t, "1.2.0", installedVersion(context.Background(), t, h))
			assert.Equal(t, "12", readSchemaMarker(t, h))
		})
	}
}

// A failure once the data is written needs a person: nothing puts the newer
// release back over the older data, whose migrations would carry it forward
// again.
func TestAReturnThatFailsOverTheDataNeedsAPerson(t *testing.T) {
	h, inst, _ := returnHarness(t)
	h.Runtime.Fail["Up"] = errors.New("the daemon went away")
	h.Runtime.Calls = nil

	result, err := returnWith(context.Background(), h, inst, "")
	require.Error(t, err)
	assert.Equal(t, domain.StatusManualIntervention, result.Record.Status)
	assert.Equal(t, domain.ExitManualIntervention, domain.ExitCode(err))
	assert.Contains(t, domain.AsError(err).Hint, "`morzer restore --resume --force --confirm "+inst.ID+"`")

	assert.Equal(t, "1.2.0", installedVersion(context.Background(), t, h), "the pointer was put back on the release left")
	assert.Equal(t, "12", readSchemaMarker(t, h))
	current, err := h.Deps.State.CurrentRelease(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 12, current.SchemaAtInstall, "the pointer recorded the schema of the release left")
	ups := 0
	for _, call := range h.Runtime.Calls {
		if call == "Up" {
			ups++
		}
	}
	assert.Equal(t, 1, ups, "the release left was started again over the older data")
}

// A stopped product stays down: a return would start it.
func TestAReturnIsRefusedWhileStopped(t *testing.T) {
	h, inst, _ := returnHarness(t)
	ctx := context.Background()
	_, err := ops.Stop(ctx, h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	h.Runtime.Calls = nil

	_, err = returnWith(ctx, h, inst, "")
	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	assert.Contains(t, err.Error(), "`morzer rollback --restore` would start it")
	assert.Empty(t, h.Runtime.Calls)
	assert.Equal(t, "1.3.0", installedVersion(ctx, t, h))
}

// A machine from before schema 10 records no runtime options. A return adopts
// what it was running, as a rollback does, so the release it returns to is
// compared against that from then on.
func TestAReturnAdoptsTheBaselineOfTheReleaseItLeaves(t *testing.T) {
	h, inst, _ := returnHarness(t)
	ctx := context.Background()
	bare, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	bare.RuntimeOptions = nil
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, bare))

	_, err = returnWith(ctx, h, inst, "")
	require.NoError(t, err)

	after, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	require.NotNil(t, after.RuntimeOptions, "a return must record the baseline it compared against")
	assert.Equal(t, "demo", after.RuntimeOptions["project"])
}

// forgetsAfterRestore cannot read a backup once it has restored one, as a store
// that went away between the restore and the pointer leaves it.
type forgetsAfterRestore struct {
	ports.BackupEngine
	restored bool
}

func (f *forgetsAfterRestore) Restore(ctx context.Context, ref ports.BackupRef, opts ports.RestoreOptions) error {
	err := f.BackupEngine.Restore(ctx, ref, opts)
	f.restored = true
	return err
}

func (f *forgetsAfterRestore) Inspect(ctx context.Context, ref ports.BackupRef) (ports.BackupManifest, error) {
	if f.restored {
		return ports.BackupManifest{}, errors.New("the backup store is gone")
	}
	return f.BackupEngine.Inspect(ctx, ref)
}

// The pointer records the schema the backup was read at before the stop, not
// one read again after the restore: a backup that cannot be read by then does
// not leave the older release on no known schema, which a later rollback
// would take as nothing to check.
func TestAReturnRecordsTheBackupsSchemaReadBeforeTheStop(t *testing.T) {
	h, inst, _ := returnHarness(t)
	ctx := context.Background()
	previous, err := h.Deps.State.PreviousRelease(ctx)
	require.NoError(t, err)
	// Migrations that report no schema, so what is recorded is what the
	// pointer step wrote.
	require.NoError(t, os.WriteFile(filepath.Join(previous.Root, "hooks", "migrate"),
		[]byte("#!/bin/sh\nexit 2\n"), 0o755))
	h.Deps.Backup = &forgetsAfterRestore{BackupEngine: h.Deps.Backup}

	_, err = returnWith(ctx, h, inst, "")
	require.NoError(t, err)
	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", current.Version.String())
	assert.Equal(t, 12, current.SchemaAtInstall)
}

// restoredWith records the key each restore was asked to decrypt with.
type restoredWith struct {
	ports.BackupEngine
	identities []string
}

func (r *restoredWith) Restore(ctx context.Context, ref ports.BackupRef, opts ports.RestoreOptions) error {
	r.identities = append(r.identities, opts.IdentityFile)
	return r.BackupEngine.Restore(ctx, ref, opts)
}

// A return decrypts with the key it is given, as restore does: a rebuilt
// machine has a new key of its own, and the backup needs the old one.
func TestAReturnDecryptsWithTheKeyItIsGiven(t *testing.T) {
	h, inst, _ := returnHarness(t)
	ctx := context.Background()
	old := filepath.Join(t.TempDir(), "old.key")
	raw, err := os.ReadFile(h.Paths.AgeIdentityFile())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(old, raw, 0o600))
	engine := &restoredWith{BackupEngine: h.Deps.Backup}
	h.Deps.Backup = engine

	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{
		Options: ops.Options{Force: true}, Restore: true, ConfirmedInstallationID: inst.ID, IdentityFile: old,
	})
	require.NoError(t, err)
	require.NotEmpty(t, engine.identities)
	for _, id := range engine.identities {
		assert.Equal(t, old, id)
	}

	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{IdentityFile: old})
	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err), "--identity without --restore decrypts nothing")
}

// A return given a key the backup is not encrypted to stopped the release it
// leaves and failed as it decrypted the backup, past the point of no return.
// The key is tried on the backup at check-space, while that release still
// serves, and the refusal names --identity (#815).
func TestAReturnWhoseKeyCannotDecryptTheBackupIsRefusedBeforeTheStop(t *testing.T) {
	h, inst, _ := returnHarness(t)
	ctx := context.Background()
	h.Runtime.Calls = nil

	result, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{
		Options: ops.Options{Force: true}, Restore: true, ConfirmedInstallationID: inst.ID, IdentityFile: otherKey(t),
	})

	require.Error(t, err, "a return whose key cannot decrypt the backup went ahead")
	assert.Contains(t, domain.AsError(err).Hint, "--identity")
	assert.NotContains(t, h.Runtime.Calls, "Down", "the release being left was stopped first")
	steps := stepStatuses(result.Record)
	assert.Equal(t, domain.StepFailed, steps["check-space"], "the refusal did not come from check-space")
	assert.Equal(t, domain.StepPending, steps["stop-services"], "the release being left was stopped first")
	assert.Equal(t, "1.3.0", installedVersion(ctx, t, h))
	assert.Equal(t, "14", readSchemaMarker(t, h), "the backup was put back")
}

// interruptReturnAt cuts a return off as it makes a runtime call, past the
// point of no return, and hands back a fresh engine as the next command would
// have.
func interruptReturnAt(t *testing.T, h *harness, inst domain.Installation, rebind func(), call string) ops.Result {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.Runtime.OnCall = func(method string) {
		if method == call {
			cancel()
		}
	}
	h.Runtime.Fail[call] = context.Canceled
	result, err := returnWith(ctx, h, inst, "")
	require.Error(t, err)
	require.Equal(t, domain.StatusInterrupted, result.Record.Status)
	h.Runtime.OnCall = nil
	delete(h.Runtime.Fail, call)
	rebind()
	return result
}

// crashReturnAt is interruptReturnAt for a process that dies as it makes the
// call: an interruption there, before the data, would be rolled back (#813).
func crashReturnAt(t *testing.T, h *harness, inst domain.Installation, rebind func(), call string) {
	t.Helper()
	crashAt(t, h, call, func() { _, _ = returnWith(context.Background(), h, inst, "") })
	rebind()
}

func resumeReturn(h *harness, inst domain.Installation) (ops.Result, error) {
	return ops.Restore(context.Background(), h.Deps, ops.RestoreOptions{
		Options: ops.Options{Force: true, Resume: true}, ConfirmedInstallationID: inst.ID,
	})
}

// Something that ran after the return began, or the room to stage it gone, and
// the resume is refused before anything stops, pointing at the return to run
// again rather than at a plain restore.
func TestAReturnIsResumedOnlyWhereItLeftOff(t *testing.T) {
	t.Run("after an apply", func(t *testing.T) {
		h, inst, rebind := returnHarness(t)
		crashReturnAt(t, h, inst, rebind, "Down")
		_, err := ops.ClearIntervention(context.Background(), h.Deps, "")
		require.NoError(t, err)
		_, err = ops.Apply(context.Background(), h.Deps, ops.Options{})
		require.NoError(t, err)
		h.Runtime.Calls = nil

		_, err = resumeReturn(h, inst)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ran after it began")
		assert.Regexp(t, "`morzer rollback --to 1.2.0 --restore=[^ ]+ --force --confirm "+inst.ID+"`",
			domain.AsError(err).Hint)
		assert.Empty(t, h.Runtime.Calls)
	})
	// Back on the older release, a fresh return to it would be refused as a
	// rollback to the installed release: the backup is restored under it.
	// Past the point of no return, the apply runs once the return is
	// cleared (#810).
	t.Run("after an apply, once back on the release returned to", func(t *testing.T) {
		h, inst, rebind := returnHarness(t)
		interruptReturnAt(t, h, inst, rebind, "Up")
		require.Equal(t, "1.2.0", installedVersion(context.Background(), t, h))
		_, err := ops.ClearIntervention(context.Background(), h.Deps, "")
		require.NoError(t, err)
		_, err = ops.Apply(context.Background(), h.Deps, ops.Options{})
		require.NoError(t, err)
		h.Runtime.Calls = nil

		_, err = resumeReturn(h, inst)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ran after it began")
		hint := domain.AsError(err).Hint
		assert.NotContains(t, hint, "rollback --to")
		assert.Regexp(t, "`morzer restore --backup [^ ]+ --force --confirm "+inst.ID+"`", hint)
		assert.Empty(t, h.Runtime.Calls)
	})
	// Out of band: no operation ran, and a release neither end of the return
	// is installed.
	t.Run("onto a release it was not between", func(t *testing.T) {
		h, inst, rebind := returnHarness(t)
		crashReturnAt(t, h, inst, rebind, "Pull")
		ctx := context.Background()
		current, err := h.Deps.State.CurrentRelease(ctx)
		require.NoError(t, err)
		current.Version = domain.MustParseVersion("1.4.0")
		require.NoError(t, h.Deps.State.SetCurrentRelease(ctx, current))
		h.Runtime.Calls = nil

		_, err = resumeReturn(h, inst)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "it restored onto 1.2.0, and")
		assert.Empty(t, h.Runtime.Calls)
	})
	t.Run("with no room to stage it", func(t *testing.T) {
		h, inst, rebind := returnHarness(t)
		// Before the stop: a resume past it has stopped the product,
		// and the step that stages asks again itself.
		crashReturnAt(t, h, inst, rebind, "Pull")
		h.Deps.Backup = noRoom{h.Deps.Backup}
		h.Runtime.Calls = nil

		_, err := resumeReturn(h, inst)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no room")
		assert.Empty(t, h.Runtime.Calls)
		assert.Equal(t, "14", readSchemaMarker(t, h))
	})
}

// withoutData is a backup engine on which one backup holds nothing of the
// product's.
type withoutData struct {
	ports.BackupEngine
	id string
}

func (w withoutData) Inspect(ctx context.Context, ref ports.BackupRef) (ports.BackupManifest, error) {
	m, err := w.BackupEngine.Inspect(ctx, ref)
	if ref.ID == w.id {
		m.Components = []ports.ComponentRecord{{Component: ports.ComponentConfig}}
	}
	return m, err
}

// noRoom is a backup engine on a disk that has filled up.
type noRoom struct{ ports.BackupEngine }

func (noRoom) CheckStagingSpace(context.Context, ports.BackupRef, ports.RestoreOptions) error {
	return domain.BackupError(nil, "no room to stage the backup")
}

// A planned return lists its steps and changes nothing: not the release, not
// the data, not the runtime, and not the journal.
func TestAPlannedReturnChangesNothing(t *testing.T) {
	h, inst, _ := returnHarness(t)
	ctx := context.Background()
	before, err := h.Deps.State.Operations(ctx, ops.OperationFilterAll())
	require.NoError(t, err)
	h.Runtime.DownConfigs, h.Runtime.UpConfigs = nil, nil

	result, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{
		Options: ops.Options{Force: true, DryRun: true}, Restore: true,
		ConfirmedInstallationID: inst.ID,
	})
	require.NoError(t, err)
	var planned []string
	for _, step := range result.Record.Steps {
		planned = append(planned, step.ID)
	}
	for _, id := range []string{"stop-services", "restore-volumes", "restore-data", "point-to-previous", "migrate"} {
		assert.Contains(t, planned, id)
	}

	assert.Equal(t, "would return demo from 1.3.0 to 1.2.0 with backup "+result.Record.Flags["backup_id"],
		strings.SplitN(result.Summary, "\n", 2)[0])
	assert.Equal(t, "1.3.0", installedVersion(ctx, t, h))
	assert.Equal(t, "14", readSchemaMarker(t, h))
	assert.Empty(t, h.Runtime.DownConfigs)
	assert.Empty(t, h.Runtime.UpConfigs)
	after, err := h.Deps.State.Operations(ctx, ops.OperationFilterAll())
	require.NoError(t, err)
	assert.Len(t, after, len(before), "a plan was journaled")
}

// editFile replaces one string in a file of a release being staged.
func editFile(t *testing.T, path, old, replacement string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	patched := strings.Replace(string(raw), old, replacement, 1)
	require.NotEqual(t, string(raw), patched, "%s no longer says %q", path, old)
	require.NoError(t, os.WriteFile(path, []byte(patched), 0o644))
}

// Rendering the older release's secrets prunes what only the newer declares,
// while the newer still runs or is about to run again. A return that fails
// before the data is touched renders the newer release's again, and once its
// stop has begun brings it back up over them, as a failed update does.
func TestAFailedReturnPutsBackTheSecretsOfTheReleaseItLeaves(t *testing.T) {
	for _, at := range []string{"Pull", "Down"} {
		t.Run("at "+at, func(t *testing.T) {
			h, inst, _ := returnHarnessWith(t, func(src string) {
				editFile(t, filepath.Join(src, "secrets.schema.yaml"), "secrets:\n",
					"secrets:\n  - name: api_token\n    description: only 1.3.0 reads it\n"+
						"    required: false\n    services: [app]\n\n")
			}, nil)
			h.Secrets.Seed(map[string]string{"api_token": "a-real-api-token"})
			_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
			require.NoError(t, err)
			token := filepath.Join(h.Paths.SecretsRenderDir(), "api_token")
			require.FileExists(t, token, "1.3.0 declares api_token, so applying it renders one")
			ctx := context.Background()
			current, err := h.Deps.State.CurrentRelease(ctx)
			require.NoError(t, err)

			h.Runtime.Fail[at] = domain.RuntimeError(nil, "injected: %s", at)
			h.Runtime.UpConfigs = nil
			result, err := returnWith(ctx, h, inst, "")
			require.Error(t, err)
			assert.Equal(t, domain.StatusCompensated, result.Record.Status)
			assert.Equal(t, "1.3.0", installedVersion(ctx, t, h))
			assert.FileExists(t, token, "1.3.0 is left without a secret only it declares")
			if at == "Down" {
				require.NotEmpty(t, h.Runtime.UpConfigs, "the release left was not brought back up")
				assert.Equal(t, current.Root, h.Runtime.UpConfigs[len(h.Runtime.UpConfigs)-1].WorkingDir)
			}
		})
	}
}

// The newer release need not declare a restore hook for a return to put back
// what the older one's took: the older release is asked, before anything
// stops and as the data goes back.
func TestAReturnAsksTheReleaseItReturnsToForItsRestoreHook(t *testing.T) {
	h, inst, _ := returnHarnessWith(t, func(src string) {
		editFile(t, filepath.Join(src, "manifest.yaml"),
			"  restore:\n    kind: hook\n    command: [\"hooks/restore\"]\n    timeout: 120m\n", "")
	}, nil)
	ctx := context.Background()

	result, err := returnWith(ctx, h, inst, "")
	require.NoError(t, err)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	assert.Equal(t, "1.2.0", installedVersion(ctx, t, h))
	assert.Equal(t, "12", readSchemaMarker(t, h))
}

// A value only the newer release declares is retired before the pointer moves
// to the older one, whose configuration refuses it: otherwise the command
// that finishes the return could not start. Cut off before the stop, the
// resume checks the space again with the older release's configuration, which
// refuses it too.
func TestAnInterruptedReturnCanBeFinishedWithAParameterOnlyTheNewerDeclares(t *testing.T) {
	for at, left := range map[string]string{"Pull": "1.3.0", "Up": "1.2.0"} {
		t.Run("at "+at, func(t *testing.T) {
			h, inst, rebind := returnHarnessWith(t, func(src string) {
				editFile(t, filepath.Join(src, "manifest.yaml"), "parameters:\n",
					"parameters:\n  beta:\n    type: enum\n    values: [on, off]\n    default: \"off\"\n"+
						"    description: only 1.3.0 reads it\n    services: [app]\n")
			}, map[string]string{"beta": "on"})
			installed, err := h.Deps.State.LoadInstallation(context.Background())
			require.NoError(t, err)
			require.Equal(t, "on", installed.Parameters["beta"])

			// Before the data, killed: cut off there, it is rolled back
			// (#813).
			if at == "Pull" {
				crashAt(t, h, at, func() { _, _ = returnWith(context.Background(), h, inst, "") })
			} else {
				cancelAt(h, at, func(ctx context.Context) {
					result, err := returnWith(ctx, h, inst, "")
					require.Error(t, err)
					require.Equal(t, domain.StatusInterrupted, result.Record.Status)
				})
			}
			require.Equal(t, left, installedVersion(context.Background(), t, h))

			rebind()
			result, err := ops.Restore(context.Background(), h.Deps, ops.RestoreOptions{
				Options: ops.Options{Force: true, Resume: true}, ConfirmedInstallationID: inst.ID,
			})
			require.NoError(t, err)
			assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
			assert.Equal(t, "1.2.0", installedVersion(context.Background(), t, h))
		})
	}
}

// What the cut-off run read from the backup stands when the backup has gone
// by the time the return is finished: the older release is not recorded as
// running on no known schema.
func TestAResumedReturnKeepsTheSchemaItRecordedWhenTheBackupHasGone(t *testing.T) {
	h, inst, rebind := returnHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.Runtime.OnCall = func(method string) {
		if method == "Up" {
			cancel()
		}
	}
	h.Runtime.Fail["Up"] = context.Canceled
	_, err := returnWith(ctx, h, inst, "")
	require.Error(t, err)
	h.Runtime.OnCall = nil
	delete(h.Runtime.Fail, "Up")
	current, err := h.Deps.State.CurrentRelease(context.Background())
	require.NoError(t, err)
	require.Equal(t, 12, current.SchemaAtInstall, "the cut-off run did not record the backup's schema")

	entries, err := os.ReadDir(h.Paths.BackupsDir())
	require.NoError(t, err)
	for _, e := range entries {
		require.NoError(t, os.RemoveAll(filepath.Join(h.Paths.BackupsDir(), e.Name())))
	}
	// Migrations that report no schema, so what is recorded is what the
	// pointer step wrote.
	require.NoError(t, os.WriteFile(filepath.Join(current.Root, "hooks", "migrate"),
		[]byte("#!/bin/sh\nexit 2\n"), 0o755))
	rebind()
	result, err := ops.Restore(context.Background(), h.Deps, ops.RestoreOptions{
		Options: ops.Options{Force: true, Resume: true}, ConfirmedInstallationID: inst.ID,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	current, err = h.Deps.State.CurrentRelease(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 12, current.SchemaAtInstall)
}

// Once a return has moved the pointer, what is recorded there since stands on a
// resume: the migrations the cut-off run went on to may have moved the schema
// past the backup's, and a second run of them need not report it again.
func TestAResumedReturnKeepsTheSchemaRecordedSinceItMovedThePointer(t *testing.T) {
	h, inst, rebind := returnHarness(t)
	interruptReturnAt(t, h, inst, rebind, "Up")
	ctx := context.Background()
	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	require.Equal(t, 12, current.SchemaAtInstall)
	// As the converge's last step leaves it when 1.2.0's migrations
	// reported 13 and the journal's last write was lost.
	current.SchemaAtInstall = 13
	require.NoError(t, h.Deps.State.SetCurrentRelease(ctx, current))
	require.NoError(t, os.WriteFile(filepath.Join(current.Root, "hooks", "migrate"),
		[]byte("#!/bin/sh\nexit 2\n"), 0o755))
	rebind()

	result, err := resumeReturn(h, inst)
	require.NoError(t, err)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	current, err = h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, 13, current.SchemaAtInstall)
}

// A resume past the stop does not stop the release left again. The run cut off
// stopped it before the restore began, nothing has run since, and the
// parameters only it declares are retired by then: stopping it again resolved
// its Compose files without them.
func TestAResumedReturnDoesNotStopTheReleaseItLeftAgain(t *testing.T) {
	h, inst, rebind := returnHarness(t)
	interrupted := interruptReturnAt(t, h, inst, rebind, "Up")
	h.Runtime.DownConfigs = nil

	notHeld := notHeldWhileResumed(t, h, interrupted.Record.ID)
	result, err := resumeReturn(h, inst)
	require.NoError(t, err)
	notHeld()
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	for _, cfg := range h.Runtime.DownConfigs {
		assert.NotEqual(t, filepath.Join(h.Paths.ReleasesDir(), "1.3.0"), cfg.WorkingDir,
			"the resume stopped 1.3.0 again")
	}
}

// Once returned, the previous release is the newer one left. A rollback to it
// that is refused does not point at a return with a backup taken on it: a
// return goes only to an older release.
func TestARefusedRollbackToANewerReleaseNamesNoReturn(t *testing.T) {
	h, inst, rebind := returnHarness(t)
	ctx := context.Background()
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	_, err = returnWith(ctx, h, inst, "")
	require.NoError(t, err)
	rebind()
	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	current.SchemaAtInstall = 99
	require.NoError(t, h.Deps.State.SetCurrentRelease(ctx, current))

	result, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.Error(t, err)
	report, ok := result.Data.(ops.RollbackReport)
	require.True(t, ok)
	require.Equal(t, "1.3.0", report.To.String())
	assert.Empty(t, report.ReturnBackup)
	assert.NotContains(t, domain.AsError(err).Hint, "--restore=")
}

// What the backup engine would refuse only once the release being left is
// down is refused before anything stops, so that release keeps serving.
func TestAReturnRefusesBeforeTheStopWhatTheRestoreWouldRefuseAfter(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*ports.BackupManifest)
		code int
		says string
	}{
		"another installation's backup": {
			func(m *ports.BackupManifest) { m.InstallationID = "inst_other" },
			domain.ExitBackup, "belongs to installation inst_other",
		},
		"a backup that names no installation": {
			func(m *ports.BackupManifest) { m.InstallationID = "" },
			domain.ExitBackup, "names no installation, but this machine is",
		},
		"a backup whose volume record names no volume": {
			func(m *ports.BackupManifest) {
				m.Components = append(m.Components,
					ports.ComponentRecord{Component: ports.ComponentVolumes, Path: "volumes/data.tar.age"})
			},
			domain.ExitBackup, "does not say which volume it holds",
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, inst, _ := returnHarness(t)
			ctx := context.Background()
			refs, err := h.Deps.Backup.List(ctx)
			require.NoError(t, err)
			preUpdate := refs[0].ID
			h.Deps.Backup = rewritten{h.Deps.Backup, preUpdate, tc.edit}
			h.Runtime.Calls = nil

			_, err = returnWith(ctx, h, inst, preUpdate)
			require.Error(t, err)
			assert.Equal(t, tc.code, domain.ExitCode(err))
			assert.Contains(t, err.Error(), tc.says)
			assert.Empty(t, h.Runtime.Calls, "the release being left was stopped first")
			assert.Equal(t, "1.3.0", installedVersion(ctx, t, h))
		})
	}
}

// Left to choose, a return passes over newer backups of the release it returns
// to that it cannot return with: one with nothing of the product's, another
// installation's, and one that names no installation.
func TestAReturnChoosesTheNewestBackupItCanReturnWith(t *testing.T) {
	h, inst, _ := returnHarness(t)
	ctx := context.Background()
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	preUpdate := refs[0].ID
	v120 := domain.MustParseVersion("1.2.0")
	h.Deps.Backup = listedFirst{h.Deps.Backup, []ports.BackupManifest{
		{ID: "bk_no_data", ReleaseVersion: v120, InstallationID: inst.ID,
			Components: []ports.ComponentRecord{{Component: ports.ComponentConfig}}},
		{ID: "bk_elsewhere", ReleaseVersion: v120, InstallationID: "inst_other",
			Components: []ports.ComponentRecord{{Component: ports.ComponentDatabase}}},
		{ID: "bk_unnamed", ReleaseVersion: v120,
			Components: []ports.ComponentRecord{{Component: ports.ComponentDatabase}}},
	}}

	result, err := returnWith(ctx, h, inst, "")
	require.NoError(t, err)
	assert.Contains(t, result.Summary, "with backup "+preUpdate)
	assert.Equal(t, "1.2.0", installedVersion(ctx, t, h))
}

// The release being left is taken down with its one-off containers: `down`
// alone leaves a `compose run` running, holding the volumes the restore writes.
// A return brings back a release that already ran, as rollback does, so a
// fatal check of that release's only warns (RFC 0045 decision 4).
func TestAReturnOnlyWarnsOnAFatalCheck(t *testing.T) {
	h, inst, _ := returnHarnessOver(t, func(h *harness) {
		withChecks(t, h.Release.Root, kernelChecks(true), kernelCheck)
		var err error
		h.Release, err = release.Load(h.Release.Root)
		require.NoError(t, err)
		h.kernel(true)
	}, nil, nil)
	h.kernel(false)
	ctx := context.Background()

	_, err := returnWith(ctx, h, inst, "")
	require.NoError(t, err, "the return was refused by the check of the release it returns to")
	assert.Equal(t, "1.2.0", installedVersion(ctx, t, h))
	results := h.vendorResults()
	require.NotEmpty(t, results)
	assert.Equal(t, events.CheckWarn, results[len(results)-1].Status)
}

func TestAReturnTakesDownTheOneOffsOfTheReleaseItLeaves(t *testing.T) {
	h, inst, _ := returnHarness(t)
	h.Runtime.DownOptions = nil
	_, err := returnWith(context.Background(), h, inst, "")
	require.NoError(t, err)
	require.NotEmpty(t, h.Runtime.DownOptions)
	assert.True(t, h.Runtime.DownOptions[0].RemoveOrphans, "the one-offs were left running")
}

// A backup that left storage out is used, but where the database is past what
// the older release reads, what it left out is named before anything stops:
// the older release runs over what the newer one left there.
func TestAReturnNamesWhatTheBackupLeftOut(t *testing.T) {
	h, inst, _ := returnHarness(t)
	ctx := context.Background()
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	preUpdate := refs[0].ID
	h.Deps.Backup = rewritten{h.Deps.Backup, preUpdate, func(m *ports.BackupManifest) {
		m.Uncaptured = []ports.UncapturedVolume{{Volume: "pgdata", Kind: "volume"}}
	}}
	warned := messages(h, events.LevelWarn)
	var stopped bool
	h.Runtime.OnCall = func(method string) {
		if method == "Down" && !stopped {
			stopped = true
			assert.NotEmpty(t, containing(*warned, "did not capture pgdata"), "the left-out volume was named only after the stop")
		}
	}

	_, err = returnWith(ctx, h, inst, "")
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", installedVersion(ctx, t, h))
	var named string
	for _, m := range *warned {
		if strings.Contains(m, "did not capture pgdata") {
			named = m
		}
	}
	require.NotEmpty(t, named, "the left-out volume was not named")
	assert.Contains(t, named, "1.2.0 runs over what 1.3.0 left there")
}

// rewritten is a backup engine on which one backup's manifest reads otherwise.
type rewritten struct {
	ports.BackupEngine
	id   string
	edit func(*ports.BackupManifest)
}

func (w rewritten) Inspect(ctx context.Context, ref ports.BackupRef) (ports.BackupManifest, error) {
	m, err := w.BackupEngine.Inspect(ctx, ref)
	if ref.ID == w.id {
		w.edit(&m)
	}
	return m, err
}

// listedFirst is a backup engine that lists these backups as its newest.
type listedFirst struct {
	ports.BackupEngine
	extra []ports.BackupManifest
}

func (w listedFirst) List(ctx context.Context) ([]ports.BackupRef, error) {
	refs, err := w.BackupEngine.List(ctx)
	head := make([]ports.BackupRef, 0, len(w.extra)+len(refs))
	for _, m := range w.extra {
		head = append(head, ports.BackupRef{ID: m.ID})
	}
	return append(head, refs...), err
}

func (w listedFirst) Inspect(ctx context.Context, ref ports.BackupRef) (ports.BackupManifest, error) {
	for _, m := range w.extra {
		if m.ID == ref.ID {
			return m, nil
		}
	}
	return w.BackupEngine.Inspect(ctx, ref)
}
