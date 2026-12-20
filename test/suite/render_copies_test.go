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
	result, err = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Options: ops.Options{Resume: true}, Ref: src})
	require.Error(t, err)
	assert.Equal(t, domain.StatusManualIntervention, result.Record.Status)
	assert.Len(t, undoCopies(t, h), 1, "the copies went while the update still needs a person")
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
