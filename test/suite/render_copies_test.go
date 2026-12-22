package suite

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// #813: an update or a return keeps on disk what its render replaced, and
// puts it back when it is interrupted before its point of no return, or when
// a run resumed after a crash fails.

// crash is what the runtime panics with to stand for the process dying.
type crash struct{}

// crashAt runs fn in a process that dies as the runtime is asked for call, as
// on a SIGKILL or a power cut: nothing is undone, and the record stays
// running for --resume.
func crashAt(t *testing.T, h *harness, call string, fn func()) {
	t.Helper()
	h.Runtime.OnCall = func(method string) {
		if method == call {
			panic(crash{})
		}
	}
	defer func() {
		h.Runtime.OnCall = nil
		if r := recover(); r != nil && r != (crash{}) {
			panic(r)
		}
	}()
	fn()
	t.Fatalf("the operation finished without calling %s", call)
}

// cancelAt runs fn under a context cancelled as the runtime is asked for
// call, as ctrl-C, a SIGTERM or --timeout stop an operation. That call fails
// as cancelled, and a later one, an undo's, runs.
func cancelAt(h *harness, call string, fn func(ctx context.Context)) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.Runtime.OnCall = func(method string) {
		if method == call && ctx.Err() == nil {
			cancel()
			delete(h.Runtime.Fail, call)
		}
	}
	h.Runtime.Fail[call] = context.Canceled
	defer func() {
		h.Runtime.OnCall = nil
		delete(h.Runtime.Fail, call)
	}()
	fn(ctx)
}

func readConfig(t *testing.T, h *harness) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(h.Root, "etc", "demo", "application.yaml"))
	require.NoError(t, err)
	return string(raw)
}

// undoCopies is every operation's copies under the manager's directory.
func undoCopies(t *testing.T, h *harness) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(h.Paths.ManagerDir(), "undo", "*", "configuration.json"))
	require.NoError(t, err)
	return found
}

// Interrupted before its point of no return, an update puts back what it
// rendered at once, as a failed one does, so the release still serving never
// runs over the new one's files. Nothing is left to resume: the operator runs
// the update again.
func TestAnUpdateInterruptedBeforeThePointPutsBackWhatItRendered(t *testing.T) {
	// Once the files are rendered: as the runtime checks them, and as the
	// services start.
	for _, call := range []string{"Validate", "Up"} {
		t.Run("at "+call, func(t *testing.T) {
			h := newHarness(t)
			h.install()
			h.Secrets.Seed(map[string]string{"smtp_password": "a-real-smtp-password"})
			h.setHookEnv()
			applyBaseline(t, h)
			src := stageRecoverableUpgradeSource(t, h)
			// A secret 1.3.0 drops, which its render prunes from under
			// 1.2.0's containers. No copy is kept of it: the undo renders
			// 1.2.0's secrets again from the encrypted state.
			schemaPath := filepath.Join(src, "secrets.schema.yaml")
			raw, err := os.ReadFile(schemaPath)
			require.NoError(t, err)
			at := strings.Index(string(raw), "  - name: smtp_password")
			require.Positive(t, at, "1.3.0 no longer declares smtp_password last")
			require.NoError(t, os.WriteFile(schemaPath, raw[:at], 0o644))
			before := readConfig(t, h)

			var result ops.Result
			cancelAt(h, call, func(ctx context.Context) {
				result, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
			})

			require.Error(t, err)
			assert.Equal(t, domain.ExitInterrupted, domain.ExitCode(err))
			assert.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)
			assert.Equal(t, before, readConfig(t, h), "the serving release was left over the new one's configuration")
			assert.FileExists(t, filepath.Join(h.Paths.SecretsRenderDir(), "smtp_password"),
				"the serving release was left without a secret only it declares")
			assert.Equal(t, "1.2.0", h.current())
			assert.Empty(t, undoCopies(t, h), "the copies outlived the undo")

			_, err = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Options: ops.Options{Resume: true}, Ref: src})
			require.Error(t, err, "an update put back was resumed")
			assert.Contains(t, err.Error(), "no interrupted update")
		})
	}
}

// A return cut off before the data puts the newer release's files back and
// leaves it serving.
func TestAReturnInterruptedBeforeTheDataPutsBackTheNewerReleasesFiles(t *testing.T) {
	for _, call := range []string{"Pull", "Down"} {
		t.Run("at "+call, func(t *testing.T) {
			h, inst, _ := returnHarness(t)
			before := readConfig(t, h)

			var result ops.Result
			var err error
			cancelAt(h, call, func(ctx context.Context) {
				result, err = returnWith(ctx, h, inst, "")
			})

			require.Error(t, err)
			assert.Equal(t, domain.ExitInterrupted, domain.ExitCode(err))
			assert.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)
			assert.Equal(t, before, readConfig(t, h), "1.3.0 serves over 1.2.0's configuration")
			assert.Equal(t, "1.3.0", installedVersion(context.Background(), t, h))
			assert.Equal(t, "14", readSchemaMarker(t, h))
			assert.Empty(t, undoCopies(t, h))
		})
	}
}

// A run resumed after a crash finds the files already rendered. Its render
// runs all the same, from the copies the crashed run kept, so a failure in the
// resumed run puts back the configuration the update replaced, not the one it
// wrote; once that is done, or the update finishes, the copies go.
func TestAResumedUpdateUndoesWhatItsFirstRunReplaced(t *testing.T) {
	for name, tc := range map[string]struct {
		fail    bool
		status  domain.OperationStatus
		version string
	}{
		"a resume that fails":    {true, domain.StatusCompensated, "1.2.0"},
		"a resume that finishes": {false, domain.StatusSucceeded, "1.3.0"},
	} {
		t.Run(name, func(t *testing.T) {
			h := convergedHarness(t)
			src := stageRecoverableUpgradeSource(t, h)
			before := readConfig(t, h)

			crashAt(t, h, "Up", func() {
				_, _ = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src})
			})
			require.NotEqual(t, before, readConfig(t, h), "the crashed run rendered nothing")
			kept := undoCopies(t, h)
			require.Len(t, kept, 1)
			if runtime.GOOS != "windows" {
				info, err := os.Stat(kept[0])
				require.NoError(t, err)
				assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the copies are not the owner's alone")
				info, err = os.Stat(filepath.Dir(kept[0]))
				require.NoError(t, err)
				assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
			}

			// A plan of the resume changes nothing, its copies included.
			_, err := ops.Update(context.Background(), h.Deps,
				ops.UpdateOptions{Options: ops.Options{Resume: true, DryRun: true}, Ref: src})
			require.NoError(t, err)
			require.Len(t, undoCopies(t, h), 1, "a planned resume removed the copies")

			if tc.fail {
				h.Health.FailingWaits = 1
			}
			result, err := ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Options: ops.Options{Resume: true}, Ref: src})

			assert.Equal(t, tc.status, result.Record.Status, "%v", err)
			for _, s := range result.Record.Steps {
				if s.ID == "render-configuration" {
					assert.NotEqual(t, domain.StepSkipped, s.Status, "the resume skipped the render and its undo")
				}
			}
			if tc.fail {
				assert.Equal(t, before, readConfig(t, h), "the failed resume left the new release's configuration")
			}
			assert.Equal(t, tc.version, h.current())
			assert.Empty(t, undoCopies(t, h), "the copies outlived the update")
		})
	}
}

// Past its point of no return an update is resumed, and nothing before the
// point is undone, so the copies stay for whoever repairs it.
func TestAnUpdateInterruptedPastThePointKeepsItsCopies(t *testing.T) {
	h := convergedHarness(t)
	src := stageUpgradeSource(t, h)

	var result ops.Result
	var err error
	cancelAt(h, "Up", func(ctx context.Context) {
		result, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	})
	require.Error(t, err)
	require.Equal(t, domain.StatusInterrupted, result.Record.Status, "%v", err)
	assert.Len(t, undoCopies(t, h), 1)

	h.Health.FailingWaits = 1
	notHeld := notHeldWhileResumed(t, h, result.Record.ID)
	result, err = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Options: ops.Options{Resume: true}, Ref: src})
	require.Error(t, err)
	notHeld()
	assert.Equal(t, domain.StatusManualIntervention, result.Record.Status)
	assert.Len(t, undoCopies(t, h), 1, "the copies went while the update still needs a person")
}

// A resume stopped before its render runs again is left as the crash left
// it, for the next resume, copies and all: rolled back there, nothing in it
// put back what the first run rendered, and the copies went with it.
func TestAnInterruptedResumeKeepsWhatItsFirstRunReplaced(t *testing.T) {
	h := convergedHarness(t)
	src := stageRecoverableUpgradeSource(t, h)
	before := readConfig(t, h)
	crashAt(t, h, "Up", func() {
		_, _ = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src})
	})

	var result ops.Result
	var err error
	cancelAt(h, "Status", func(ctx context.Context) {
		result, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{Options: ops.Options{Resume: true}, Ref: src})
	})
	require.Error(t, err)
	assert.Equal(t, domain.ExitInterrupted, domain.ExitCode(err))
	require.Equal(t, domain.StatusInterrupted, result.Record.Status, "%v", err)
	require.Len(t, undoCopies(t, h), 1, "the copies went with a resume that put nothing back")

	h.Health.FailingWaits = 1
	result, err = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Options: ops.Options{Resume: true}, Ref: src})
	require.Error(t, err)
	assert.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)
	assert.Equal(t, before, readConfig(t, h), "the last resume did not put back what the first run replaced")
	assert.Empty(t, undoCopies(t, h))
}

// So is a resumed return stopped before its render runs again.
func TestAnInterruptedResumedReturnKeepsWhatItsFirstRunReplaced(t *testing.T) {
	h, inst, rebind := returnHarness(t)
	crashReturnAt(t, h, inst, rebind, "Down")

	resume := func(ctx context.Context) (ops.Result, error) {
		return ops.Restore(ctx, h.Deps, ops.RestoreOptions{
			Options: ops.Options{Force: true, Resume: true}, ConfirmedInstallationID: inst.ID,
		})
	}
	var result ops.Result
	var err error
	cancelAt(h, "Status", func(ctx context.Context) { result, err = resume(ctx) })
	require.Error(t, err)
	require.Equal(t, domain.StatusInterrupted, result.Record.Status, "%v", err)
	require.Len(t, undoCopies(t, h), 1, "the copies went with a resume that put nothing back")

	rebind()
	result, err = resume(context.Background())
	require.NoError(t, err)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	assert.Empty(t, undoCopies(t, h))
}

// renderFailsOnce fails the first secret render it is asked for.
type renderFailsOnce struct {
	ports.SecretStore
	failed bool
}

func (s *renderFailsOnce) Render(ctx context.Context, dir string, schema domain.SecretSchema) ([]ports.RenderedFile, error) {
	if !s.failed {
		s.failed = true
		return nil, domain.SecretsError(nil, "injected: the render failed")
	}
	return s.SecretStore.Render(ctx, dir, schema)
}

// A resume that fails before its own render runs again still puts back what
// the first run replaced, from the copies: the restore point's undo does,
// before the files' copies go.
func TestAResumeRolledBackBeforeItsRenderPutsBackTheFirstRunsFiles(t *testing.T) {
	h := convergedHarness(t)
	src := stageRecoverableUpgradeSource(t, h)
	before := readConfig(t, h)
	crashAt(t, h, "Up", func() {
		_, _ = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src})
	})
	require.NotEqual(t, before, readConfig(t, h), "the crashed run rendered nothing")

	h.Deps.Secrets = &renderFailsOnce{SecretStore: h.Deps.Secrets}
	result, err := ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Options: ops.Options{Resume: true}, Ref: src})
	require.Error(t, err)
	assert.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)
	assert.Equal(t, "render-secrets", result.Record.Error.StepID, "the resume failed somewhere else")
	assert.Equal(t, before, readConfig(t, h), "the first run's files were left under 1.2.0")
	assert.Empty(t, undoCopies(t, h))
}

// The run that kept the copies may have rendered the new release's secrets
// and started its services before it died, and nothing in a resume's own state
// says it did not. A resume rolled back before its render puts the previous
// release's secrets back and brings it up, with the files it puts back.
func TestAResumeRolledBackBeforeItsRenderBringsThePreviousReleaseBack(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Secrets.Seed(map[string]string{"smtp_password": "a-real-smtp-password"})
	h.setHookEnv()
	applyBaseline(t, h)
	src := stageRecoverableUpgradeSource(t, h)
	// A secret 1.3.0 drops, which the first run's render prunes.
	schemaPath := filepath.Join(src, "secrets.schema.yaml")
	raw, err := os.ReadFile(schemaPath)
	require.NoError(t, err)
	at := strings.Index(string(raw), "  - name: smtp_password")
	require.Positive(t, at, "1.3.0 no longer declares smtp_password last")
	require.NoError(t, os.WriteFile(schemaPath, raw[:at], 0o644))
	before := readConfig(t, h)
	crashAt(t, h, "Up", func() {
		_, _ = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src})
	})
	require.NoFileExists(t, filepath.Join(h.Paths.SecretsRenderDir(), "smtp_password"))

	h.Runtime.Calls = nil
	h.Deps.Secrets = &renderFailsOnce{SecretStore: h.Deps.Secrets}
	result, err := ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Options: ops.Options{Resume: true}, Ref: src})
	require.Error(t, err)
	assert.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)
	assert.Equal(t, "render-secrets", result.Record.Error.StepID, "the resume failed somewhere else")
	assert.Equal(t, before, readConfig(t, h))
	assert.FileExists(t, filepath.Join(h.Paths.SecretsRenderDir(), "smtp_password"),
		"1.2.0 was left without a secret only it declares")
	assert.Contains(t, h.Runtime.Calls, "Up", "1.2.0 was not brought back up")
}

// cancelOnRecord stops the operation as the update records its release, so
// the step after it is the one interrupted.
type cancelOnRecord struct {
	ports.StateStore
	cancel func()
}

func (s cancelOnRecord) SetCurrentRelease(ctx context.Context, r domain.ReleaseRecord) error {
	err := s.StateStore.SetCurrentRelease(ctx, r)
	if r.Version.String() == "1.3.0" {
		s.cancel()
	}
	return err
}

// Once the update has recorded the new release, an interruption is left for
// --resume: undoing the rest would leave the record naming a release that no
// longer runs.
func TestAnUpdateInterruptedAfterRecordingItsReleaseIsNotRolledBack(t *testing.T) {
	h := convergedHarness(t)
	src := stageRecoverableUpgradeSource(t, h)
	before := readConfig(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.Deps.State = cancelOnRecord{StateStore: h.Deps.State, cancel: cancel}

	result, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.Error(t, err)
	assert.Equal(t, domain.ExitInterrupted, domain.ExitCode(err))
	require.Equal(t, domain.StatusInterrupted, result.Record.Status, "%v", err)
	assert.Equal(t, "retire-parameters", result.Record.Error.StepID, "interrupted somewhere else")
	assert.Equal(t, "1.3.0", h.current())
	assert.NotEqual(t, before, readConfig(t, h), "1.3.0 is recorded over 1.2.0's configuration")
	assert.Empty(t, undoCopies(t, h), "copies of 1.2.0's files outlived the release they undo")
}

// A resume of an update that recorded its release, rolled back, keeps the
// recorded release's files: what the first run replaced is no undo for it.
func TestAResumeAfterTheReleaseWasRecordedKeepsItsFiles(t *testing.T) {
	h := convergedHarness(t)
	src := stageRecoverableUpgradeSource(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	state := h.Deps.State
	h.Deps.State = cancelOnRecord{StateStore: state, cancel: cancel}
	_, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.Error(t, err)
	h.Deps.State = state
	recorded := readConfig(t, h)

	h.Deps.Secrets = &renderFailsOnce{SecretStore: h.Deps.Secrets}
	result, err := ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Options: ops.Options{Resume: true}, Ref: src})
	require.Error(t, err)
	assert.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)
	assert.Equal(t, "render-secrets", result.Record.Error.StepID, "the resume failed somewhere else")
	assert.Equal(t, "1.3.0", h.current())
	assert.Equal(t, recorded, readConfig(t, h), "1.3.0 was left over 1.2.0's configuration")
}

// crashOnRecord dies as the update records its release, once the pointer is
// written and before anything after it runs.
type crashOnRecord struct{ ports.StateStore }

func (s crashOnRecord) SetCurrentRelease(ctx context.Context, r domain.ReleaseRecord) error {
	if err := s.StateStore.SetCurrentRelease(ctx, r); err != nil {
		return err
	}
	if r.Version.String() == "1.3.0" {
		panic(crash{})
	}
	return nil
}

// Copies a crash left beside the release recorded after them are no undo
// for it: a resume rolled back, before its render or after, keeps the
// recorded release's files.
func TestCopiesLeftPastTheRecordedReleaseAreNotPutBack(t *testing.T) {
	for name, tc := range map[string]struct {
		fail func(h *harness)
		step string
	}{
		"before the render": {func(h *harness) { h.Deps.Secrets = &renderFailsOnce{SecretStore: h.Deps.Secrets} }, "render-secrets"},
		"after the render":  {func(h *harness) { h.Health.FailingWaits = 1 }, "health-checks"},
	} {
		t.Run(name, func(t *testing.T) {
			h := convergedHarness(t)
			src := stageRecoverableUpgradeSource(t, h)
			state := h.Deps.State
			h.Deps.State = crashOnRecord{StateStore: state}
			func() {
				defer func() {
					if r := recover(); r != (crash{}) {
						panic(r)
					}
				}()
				_, _ = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src})
				t.Fatal("the update finished without recording 1.3.0")
			}()
			h.Deps.State = state
			require.Equal(t, "1.3.0", h.current())
			require.Len(t, undoCopies(t, h), 1, "the crash left no copies")
			recorded := readConfig(t, h)

			tc.fail(h)
			result, err := ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Options: ops.Options{Resume: true}, Ref: src})
			require.Error(t, err)
			assert.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)
			assert.Equal(t, tc.step, result.Record.Error.StepID, "the resume failed somewhere else")
			assert.Equal(t, "1.3.0", h.current())
			assert.Equal(t, recorded, readConfig(t, h), "1.2.0's configuration was put back under 1.3.0")
		})
	}
}

// A copy is kept before the file is written over, so a crash between the two
// leaves the copy of a write that never landed: here, of a target that was
// not there. A file put there since is one the first run never saw, and a
// resume keeps it as a first run would, whatever the resume ends in.
func TestAResumeKeepsAFileItsFirstRunNeverWrote(t *testing.T) {
	const operator = "the operator's own block\n"
	for name, tc := range map[string]struct {
		fail func(h *harness)
		step string
	}{
		"a resume that fails before its render": {func(h *harness) {
			h.Deps.Secrets = &renderFailsOnce{SecretStore: h.Deps.Secrets}
		}, "render-secrets"},
		"a resume that fails after its render": {func(h *harness) { h.Health.FailingWaits = 1 }, "health-checks"},
		"a resume that finishes":               {},
	} {
		t.Run(name, func(t *testing.T) {
			h := convergedHarness(t)
			src := stageRecoverableUpgradeSource(t, h)
			addTarget(t, src)
			target := filepath.Join(h.Root, addedTarget)
			crashAt(t, h, "Up", func() {
				_, _ = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src})
			})
			require.Len(t, undoCopies(t, h), 1)
			writeOperatorFile(t, target, operator)

			if tc.fail != nil {
				tc.fail(h)
			}
			result, err := ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Options: ops.Options{Resume: true}, Ref: src})
			if tc.fail != nil {
				require.Error(t, err)
				assert.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)
				assert.Equal(t, tc.step, result.Record.Error.StepID, "the resume failed somewhere else")
				require.FileExists(t, target, "the undo removed a file it never wrote")
				assert.Equal(t, operator, readFile(t, target))
				return
			}
			require.NoError(t, err)
			assert.Equal(t, proxyRendered, readFile(t, target))
			copies, err := filepath.Glob(filepath.Join(h.Paths.VarDir, "replaced", "*", target))
			require.NoError(t, err)
			require.Len(t, copies, 1, "the file was replaced and not kept")
			assert.Equal(t, operator, readFile(t, copies[0]))
			assert.Contains(t, result.Summary, copies[0], "the summary does not say where the file is")
		})
	}
}

// A rollback that does not complete after an interruption exits 12, not 130:
// what it left needs a person, which a script reading 130 as a clean
// cancellation would not look at.
func TestAnInterruptedUpdateWhoseRollbackFailsNeedsAPerson(t *testing.T) {
	h := convergedHarness(t)
	src := stageRecoverableUpgradeSource(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Every Up fails, the undo's bringing 1.2.0 back included.
	h.Runtime.OnCall = func(method string) {
		if method == "Up" {
			cancel()
		}
	}
	h.Runtime.Fail["Up"] = context.Canceled

	result, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.Error(t, err)
	assert.Equal(t, domain.StatusManualIntervention, result.Record.Status, "%v", err)
	assert.Equal(t, domain.ExitManualIntervention, domain.ExitCode(err))
}
