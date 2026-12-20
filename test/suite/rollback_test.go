package suite

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// updatedHarness brings a harness to a converged 1.3.0 deployment with 1.2.0 as
// previous, which is the only state rollback is meaningful from.
func updatedHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)

	_, err := ops.Update(context.Background(), h.Deps,
		ops.UpdateOptions{Ref: stageUpgradeSource(t, h)})
	require.NoError(t, err)
	return h
}

// setSchema puts the database at a schema version.
//
// It writes both the recorded value and the marker file the demo bundle's
// migrate hook reads, because those two disagreeing is not a state the system
// can be in: the hook is the authority on what the database holds, and a test
// that set only the record would be asserting against a fiction.
func setSchema(t *testing.T, h *harness, schema int) {
	t.Helper()
	ctx := context.Background()

	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	current.SchemaAtInstall = schema
	require.NoError(t, h.Deps.State.SetCurrentRelease(ctx, current))

	require.NoError(t, os.WriteFile(
		filepath.Join(h.Paths.DataDir(), ".schema"),
		[]byte(strconv.Itoa(schema)+"\n"), 0o644))
}

func TestRollbackReturnsToThePreviousRelease(t *testing.T) {
	h := updatedHarness(t)
	ctx := context.Background()

	// Schema 12 is inside 1.2.0's range (10-12), so the return is safe.
	setSchema(t, h, 12)

	result, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.NoError(t, err)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	assert.Equal(t, domain.OpTypeRollback, result.Record.Type)
	assert.Equal(t, "1.3.0", result.Record.From.String())
	assert.Equal(t, "1.2.0", result.Record.To.String())

	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", current.Version.String())

	link, err := os.Readlink(h.Paths.CurrentLink())
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(h.Paths.ReleasesDir(), "1.2.0"), link)
}

func TestRollbackRefusesWhenTheSchemaHasMovedOn(t *testing.T) {
	h := updatedHarness(t)
	ctx := context.Background()

	// 1.3.0 migrated the database to 14. 1.2.0 reads at most 12, so
	// swapping the containers back would leave the old code reading a
	// schema it does not understand.
	setSchema(t, h, 14)

	h.Runtime.Calls = nil

	result, rollbackErr := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.Error(t, rollbackErr)
	assert.Equal(t, domain.ExitIncompatible, domain.ExitCode(rollbackErr))

	// Nothing ran, and nothing moved.
	assert.Empty(t, h.Runtime.Calls, "a refused rollback must not touch the runtime")
	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.3.0", current.Version.String())

	// The three answers reach the caller even on the refusal path: the
	// assessment is the point of the command.
	report, ok := result.Data.(ops.RollbackReport)
	require.True(t, ok, "the assessment must be returned even when refused")
	assert.True(t, report.Assessment.ContainersReversible,
		"the containers themselves could still be swapped; the schema is what blocks")
	assert.False(t, report.Assessment.SchemaCompatible)
	assert.True(t, report.Assessment.RestoreRequired)

	// And the refusal names the alternative rather than leaving the operator
	// to find it.
	assert.Contains(t, domain.AsError(rollbackErr).Hint, "restore")
}

// A retained release from before the product declared schema fields reads a
// schema nothing says it can (#789): the rollback is refused as for a max that
// is too low, and names the backup to restore from.
func TestRollbackRefusesAReleaseThatDeclaresNoSchemaMax(t *testing.T) {
	h := updatedHarness(t)
	ctx := context.Background()
	setSchema(t, h, 12)

	manifestPath := filepath.Join(h.Paths.ReleasesDir(), "1.2.0", "manifest.yaml")
	data, err := os.ReadFile(manifestPath)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(manifestPath,
		[]byte(replaceOnce(string(data), "  database_schema_max: 12\n", "")), 0o644))
	h.Runtime.Calls = nil

	result, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.Error(t, err)
	assert.Equal(t, domain.ExitIncompatible, domain.ExitCode(err))
	assert.Empty(t, h.Runtime.Calls, "a refused rollback must not touch the runtime")

	report, ok := result.Data.(ops.RollbackReport)
	require.True(t, ok, "the assessment must be returned even when refused")
	assert.False(t, report.Assessment.SchemaCompatible)
	assert.Contains(t, report.Assessment.Reason, "declares no database_schema_max")
	require.NotEmpty(t, report.SuggestedBackup)
	assert.Contains(t, domain.AsError(err).Hint, report.SuggestedBackup)

	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.3.0", current.Version.String())
}

func TestRollbackRefusesAnIrreversibleRelease(t *testing.T) {
	h := updatedHarness(t)
	ctx := context.Background()
	setSchema(t, h, 12)

	// Rewrite the installed release's manifest to declare its migrations
	// irreversible, which is what a release does when it cannot be undone.
	manifestPath := filepath.Join(h.Paths.ReleasesDir(), "1.3.0", "manifest.yaml")
	data, err := os.ReadFile(manifestPath)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(manifestPath,
		[]byte(replaceOnce(string(data), "rollback_safe: true", "rollback_safe: false")), 0o644))

	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.Error(t, err)
	assert.Equal(t, domain.ExitIncompatible, domain.ExitCode(err))
	assert.Contains(t, domain.AsError(err).Message, "irreversible")

	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.3.0", current.Version.String())
}

func TestRollbackForceDoesNotOverrideARefusal(t *testing.T) {
	h := updatedHarness(t)
	setSchema(t, h, 14)

	// --force authorises destructive actions, not incorrect ones. Rolling
	// back onto a schema the old code cannot read is not a thing an operator
	// can consent their way into.
	_, err := ops.Rollback(context.Background(), h.Deps, ops.RollbackOptions{
		Options: ops.Options{Force: true, Yes: true},
	})
	require.Error(t, err)
	assert.Equal(t, domain.ExitIncompatible, domain.ExitCode(err))
}

func TestRollbackNamesTheBackupToRestoreFrom(t *testing.T) {
	h := updatedHarness(t)
	setSchema(t, h, 14)

	// The update took a pre-update backup. A refusal should name it, so the
	// operator does not have to go looking for the alternative.
	result, err := ops.Rollback(context.Background(), h.Deps, ops.RollbackOptions{})
	require.Error(t, err)

	report, ok := result.Data.(ops.RollbackReport)
	require.True(t, ok, "the assessment must be returned even when refused")
	require.NotEmpty(t, report.SuggestedBackup)
	assert.Contains(t, domain.AsError(err).Hint, report.SuggestedBackup)
}

func TestRollbackWithNothingToRollBackTo(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)

	// Only one release has ever been installed.
	_, err := ops.Rollback(context.Background(), h.Deps, ops.RollbackOptions{})
	require.Error(t, err)
	assert.Equal(t, domain.ExitInstallation, domain.ExitCode(err))
	assert.Contains(t, domain.AsError(err).Message, "no previous release")
	assert.Contains(t, domain.AsError(err).Hint, "restore from a backup")
}

// A failed rollback leaves the release that was running as it found it: on
// record, over its own configuration and secrets, and up again (#855). It used
// to put the pointer and the files back and leave the older release's
// containers running over them, without a secret only the newer one declares.
func TestRollbackRestoresThePointerWhenConvergenceFails(t *testing.T) {
	h := rollbackHarnessWithANewSecret(t)
	ctx := context.Background()
	before := readConfig(t, h)

	// The previous release comes up but never becomes ready; 1.3.0, brought
	// back, does.
	h.Health.FailingWaits = 1
	// The release on record as each comes up.
	var upUnder []string
	h.Runtime.OnCall = func(method string) {
		if method == "Up" {
			upUnder = append(upUnder, h.current())
		}
	}

	result, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.Error(t, err)
	assert.Equal(t, domain.ExitCompensated, domain.ExitCode(err))
	require.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)
	assert.Equal(t, "health-checks", result.Record.Error.StepID, "failed somewhere else")

	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.3.0", current.Version.String(),
		"a failed rollback must leave the release that was running current")

	link, err := os.Readlink(h.Paths.CurrentLink())
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(h.Paths.ReleasesDir(), "1.3.0"), link)
	assert.Equal(t, before, readConfig(t, h), "1.3.0 was left over 1.2.0's configuration")
	assert.FileExists(t, filepath.Join(h.Paths.SecretsRenderDir(), "api_token"),
		"1.3.0 was left without a secret only it declares")
	assert.Equal(t, []string{"1.2.0", "1.3.0"}, upUnder,
		"1.3.0 was not brought back up, or before it was back on record")
}

// When the release that was running does not come back either, the rollback
// needs a person, with both failures in the error: neither release is known to
// be serving.
func TestARollbackWhoseNewerReleaseDoesNotComeBackNeedsAPerson(t *testing.T) {
	h := updatedHarness(t)
	setSchema(t, h, 12)
	h.Health.Healthy = false

	result, err := ops.Rollback(context.Background(), h.Deps, ops.RollbackOptions{})
	require.Error(t, err)
	assert.Equal(t, domain.ExitManualIntervention, domain.ExitCode(err))
	assert.Equal(t, domain.StatusManualIntervention, result.Record.Status, "%v", err)
	assert.Equal(t, "health-checks", result.Record.Error.StepID, "failed somewhere else")
	assert.Contains(t, err.Error(), "rollback did not complete (restore-point:")
	assert.Equal(t, "1.3.0", h.current())
}

// TestRollbackDoesNotResetTheRecordedSchema is the subtle one. Rolling the
// containers back does not roll the database back, so the recorded schema must
// keep describing what is actually in the database -- otherwise the next
// assessment would be made against a number that is a fiction.
func TestRollbackDoesNotResetTheRecordedSchema(t *testing.T) {
	h := updatedHarness(t)
	ctx := context.Background()
	setSchema(t, h, 12)

	_, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.NoError(t, err)

	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", current.Version.String())
	assert.Equal(t, 12, current.SchemaAtInstall,
		"the schema describes the database, not the release; rolling the containers "+
			"back does not migrate anything, so the recorded value must still be "+
			"what the migrate hook reports the database holds")
}

func TestRollbackDryRunAssessesWithoutActing(t *testing.T) {
	h := updatedHarness(t)
	ctx := context.Background()
	setSchema(t, h, 12)

	h.Runtime.Calls = nil

	result, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{
		Options: ops.Options{DryRun: true},
	})
	require.NoError(t, err)

	// The assessment is available without acting, which is what makes
	// `rollback --dry-run --json` a usable "can I roll back?" query.
	report, ok := result.Data.(ops.RollbackReport)
	require.True(t, ok)
	assert.True(t, report.Assessment.ContainersReversible)
	assert.True(t, report.Assessment.SchemaCompatible)
	assert.Equal(t, "1.3.0", report.From.String())
	assert.Equal(t, "1.2.0", report.To.String())

	assert.Empty(t, h.Runtime.Calls, "a plan must not touch the runtime")
	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.3.0", current.Version.String(), "a plan must not move the pointer")
}

func replaceOnce(s, old, new string) string {
	i := indexOf(s, old)
	if i < 0 {
		return s
	}
	return s[:i] + new + s[i+len(old):]
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// TestRollbackToReachesOlderReleases is the gap --to exists to close.
//
// Each rollback promotes the release it displaced to previous, so a second
// rollback without --to returns to where the first started. Naming the target
// is the only way to reach a release two steps back.
func TestRollbackToReachesOlderReleases(t *testing.T) {
	h := updatedHarness(t) // 1.2.0 -> 1.3.0
	ctx := context.Background()
	setSchema(t, h, 12)

	// Without --to, rollback oscillates.
	_, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.NoError(t, err)
	first, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	require.Equal(t, "1.2.0", first.Version.String())

	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.NoError(t, err)
	second, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.3.0", second.Version.String(),
		"a second rollback without --to returns to where the first started")

	// Landing back on 1.3.0 re-ran its migration, so the schema is at 14
	// again and 1.2.0 genuinely cannot read it. Put the database back within
	// range: --to selects *where* to go, and the assessment still governs
	// whether going there is safe.
	setSchema(t, h, 12)

	// Naming the target reaches it directly.
	result, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{To: "1.2.0"})
	require.NoError(t, err)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)
	assert.Equal(t, "true", result.Record.Flags["to_explicit"],
		"a targeted rollback skipped over releases, which the journal should show")

	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", current.Version.String())
}

func TestRollbackToRefusesAForwardMove(t *testing.T) {
	h := updatedHarness(t)
	ctx := context.Background()
	setSchema(t, h, 12)

	_, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.NoError(t, err) // now on 1.2.0, with 1.3.0 still in the store

	// Moving forward is an update: it gates on upgrade_from and takes a
	// backup, neither of which a rollback does.
	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{To: "1.3.0"})
	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	assert.Contains(t, domain.AsError(err).Hint, "update --to 1.3.0")
}

func TestRollbackToAnUninstalledVersion(t *testing.T) {
	h := updatedHarness(t)
	setSchema(t, h, 12)

	_, err := ops.Rollback(context.Background(), h.Deps, ops.RollbackOptions{To: "9.9.9"})
	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	// The error names what is available rather than leaving the operator to
	// go looking.
	assert.Contains(t, domain.AsError(err).Hint, "1.3.0")
	assert.Contains(t, domain.AsError(err).Hint, "1.2.0")
}

func TestRollbackToStillAssesses(t *testing.T) {
	h := updatedHarness(t)
	ctx := context.Background()

	// A named target gets the same three-question assessment as the default
	// one: --to selects where to go, not whether it is safe.
	setSchema(t, h, 14)

	_, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{To: "1.2.0"})
	require.Error(t, err)
	assert.Equal(t, domain.ExitIncompatible, domain.ExitCode(err))
}

func TestRollbackToTheRunningReleaseIsRefused(t *testing.T) {
	h := updatedHarness(t)
	setSchema(t, h, 12)

	// Rolling back to what is already running would stop and restart the
	// product for nothing.
	_, err := ops.Rollback(context.Background(), h.Deps, ops.RollbackOptions{To: "1.3.0"})
	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	assert.Contains(t, domain.AsError(err).Hint, "apply")
}

// A rollback returns to a release together with where it came from. Without
// the recorded source, `update --check` on the machine afterwards has no
// reference to ask about, and says so instead of checking.
func TestRollbackKeepsWhereTheReleaseCameFrom(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	ctx := context.Background()

	const source = "https://bundles.example/demo-1.2.0.tar.zst"
	installed, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	installed.SourceRef = source
	require.NoError(t, h.Deps.State.SetCurrentRelease(ctx, installed))

	_, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: stageUpgradeSource(t, h)})
	require.NoError(t, err)
	previous, err := h.Deps.State.PreviousRelease(ctx)
	require.NoError(t, err)
	require.Equal(t, source, previous.SourceRef, "the update did not keep 1.2.0's source, so this proves nothing")

	setSchema(t, h, 12)
	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.NoError(t, err)

	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", current.Version.String())
	assert.Equal(t, source, current.SourceRef, "the rollback forgot where 1.2.0 came from")
}

// `--to` naming the previous release is the same return by another route, and
// keeps the same record of where it came from.
func TestRollbackToThePreviousReleaseKeepsWhereItCameFrom(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	ctx := context.Background()

	const source = "https://bundles.example/demo-1.2.0.tar.zst"
	installed, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	installed.SourceRef = source
	require.NoError(t, h.Deps.State.SetCurrentRelease(ctx, installed))

	_, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: stageUpgradeSource(t, h)})
	require.NoError(t, err)

	setSchema(t, h, 12)
	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{To: "1.2.0"})
	require.NoError(t, err)

	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", current.Version.String())
	assert.Equal(t, source, current.SourceRef, "rollback --to forgot where 1.2.0 came from")
}

// An unreadable previous-release record has no source or signature check to
// give, and a `--to` naming its own target does not need it. The rollback goes
// ahead -- a damaged metadata file must not hold up the recovery an operator
// aimed -- and the warning says what was not carried.
func TestRollbackToPastAnUnreadablePreviousRecordWarns(t *testing.T) {
	h := updatedHarness(t)
	setSchema(t, h, 12)
	require.NoError(t, os.WriteFile(h.Paths.PreviousReleaseFile(), []byte("{not json"), 0o640))

	var logs bytes.Buffer
	ctx := logging.WithLogger(context.Background(), slog.New(slog.NewTextHandler(&logs, nil)))
	_, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{To: "1.2.0"})
	require.NoError(t, err, "a damaged previous-release record held up a rollback that names its target")

	current, err := h.Deps.State.CurrentRelease(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", current.Version.String())
	assert.Contains(t, logs.String(), "previous-release record", "nothing said what was not carried")
}

// A rollback the previous release's preflight refuses must refuse before it
// moves anything. Preflight aborts rather than compensates, because it is
// meant to run before anything mutates; a pointer moved ahead of it stayed
// moved, on the older release, while the newer one's containers kept running.
func TestARollbackPreflightRefusesLeavesThePointerAlone(t *testing.T) {
	h := updatedHarness(t)
	ctx := context.Background()
	setSchema(t, h, 12)

	// The previous release can no longer run here: a fatal preflight check.
	manifest := filepath.Join(h.Paths.ReleasesDir(), "1.2.0", "manifest.yaml")
	raw, err := os.ReadFile(manifest)
	require.NoError(t, err)
	patched := strings.Replace(string(raw), "architectures: [amd64, arm64]", "architectures: [s390x]", 1)
	require.NotEqual(t, string(raw), patched)
	require.NoError(t, os.WriteFile(manifest, []byte(patched), 0o644))

	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.Error(t, err)
	assert.Equal(t, domain.ExitPreflight, domain.ExitCode(err))

	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.3.0", current.Version.String(),
		"a rollback refused at preflight moved the release pointer")

	link, err := os.Readlink(h.Paths.CurrentLink())
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(h.Paths.ReleasesDir(), "1.3.0"), link)
}

// A value recorded for a parameter only the newer release declares is retired
// on the way back, as `update` retires one the new release stopped declaring.
// Otherwise every resolve against the older release refuses it, and the
// rollback with it.
func TestARollbackRetiresAParameterOnlyTheNewerReleaseDeclares(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	ctx := context.Background()

	_, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: upgradeDeclaringAPIKey(t, h)})
	require.NoError(t, err)
	_, err = ops.ConfigSet(ctx, h.Deps, ops.ConfigSetOptions{Set: map[string]string{"api_key": "k-123"}})
	require.NoError(t, err)

	setSchema(t, h, 12)
	result, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.NoError(t, err, "a value only 1.3.0 declares held up the rollback to 1.2.0")
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)

	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.NotContains(t, inst.Parameters, "api_key")

	_, err = ops.ConfigList(ctx, h.Deps)
	require.NoError(t, err, "config refuses after the rollback")
}

// upgradeDeclaringAPIKey is the 1.3.0 fixture with one more parameter,
// `api_key`, that 1.2.0 does not declare.
func upgradeDeclaringAPIKey(t *testing.T, h *harness) string {
	t.Helper()
	src := stageUpgradeSource(t, h)
	manifest := filepath.Join(src, "manifest.yaml")
	raw, err := os.ReadFile(manifest)
	require.NoError(t, err)
	patched := strings.Replace(string(raw), "parameters:\n",
		"parameters:\n  api_key:\n    type: string\n    default: none\n    description: Key for the upstream API\n    services: [app]\n", 1)
	require.NotEqual(t, string(raw), patched)
	require.NoError(t, os.WriteFile(manifest, []byte(patched), 0o644))
	return src
}

// upgradeDroppingLogLevel is the 1.3.0 fixture without `log_level`, which
// 1.2.0 declares and 1.3.0's compose file defaults on its own.
func upgradeDroppingLogLevel(t *testing.T, h *harness) string {
	t.Helper()
	src := stageUpgradeSource(t, h)
	manifest := filepath.Join(src, "manifest.yaml")
	raw, err := os.ReadFile(manifest)
	require.NoError(t, err)
	patched := strings.Replace(string(raw), "  log_level:\n    type: enum\n    values: [debug, info, warn, error]\n"+
		"    default: info\n    description: Application log verbosity\n    services: [app]\n", "", 1)
	require.NotEqual(t, string(raw), patched, "the fixture no longer declares log_level as this expects")
	require.NoError(t, os.WriteFile(manifest, []byte(patched), 0o644))
	return src
}

// configSetBeforeTheLock lands a `config set` in the window between what the
// next operation read and the deployment lock it then takes, which is where a
// second operator's command arrives.
func configSetBeforeTheLock(t *testing.T, h *harness, name, value string) {
	t.Helper()
	h.Locker.BeforeAcquire = func() {
		h.Locker.BeforeAcquire = nil
		_, err := ops.ConfigSet(context.Background(), h.Deps,
			ops.ConfigSetOptions{Set: map[string]string{name: value}})
		require.NoError(t, err)
	}
}

// A value set while an update was reading, for a parameter the new release
// drops, is retired with the rest. The retired set was decided from what the
// update read before its lock, so the late value stayed recorded.
func TestAnUpdateRetiresAValueSetBeforeItsLock(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	ctx := context.Background()

	configSetBeforeTheLock(t, h, "log_level", "debug")
	_, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: upgradeDroppingLogLevel(t, h)})
	require.NoError(t, err)
	require.Nil(t, h.Locker.BeforeAcquire, "the config set never ran")

	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.NotContains(t, inst.Parameters, "log_level", "the update left a value 1.3.0 does not declare")
}

// And an update that fails after such a value landed brings the running
// release back with it: what is recorded, not what the update read before its
// lock.
func TestAFailedUpdateRestoresAValueSetBeforeItsLock(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	ctx := context.Background()
	src := stageRecoverableUpgradeSource(t, h)
	dropParameter(t, src, "log_level")

	h.Locker.BeforeAcquire = func() {
		h.Locker.BeforeAcquire = nil
		_, err := ops.ConfigSet(ctx, h.Deps, ops.ConfigSetOptions{Set: map[string]string{"log_level": "debug"}})
		require.NoError(t, err)
		h.Health.FailingWaits = 1
	}
	result, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.Error(t, err)
	require.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)
	require.Nil(t, h.Locker.BeforeAcquire, "the config set never ran")

	cfg, _ := lastUp(t, h)
	assert.Equal(t, "1.2.0", cfg.Env["DEMO_VERSION"])
	assert.Equal(t, "debug", cfg.Env["DEMO_PARAM_LOG_LEVEL"], "the restore undid a value recorded while the update waited")
	assert.Equal(t, "debug", installation(t, h).Parameters["log_level"])
}

// The same for a rollback, and a value only the release it leaves declares.
func TestARollbackRetiresAValueSetBeforeItsLock(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	ctx := context.Background()

	_, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: upgradeDeclaringAPIKey(t, h)})
	require.NoError(t, err)
	setSchema(t, h, 12)

	configSetBeforeTheLock(t, h, "api_key", "k-late")
	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.NoError(t, err)
	require.Nil(t, h.Locker.BeforeAcquire, "the config set never ran")

	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.NotContains(t, inst.Parameters, "api_key", "the rollback left a value 1.2.0 does not declare")
}

// #855: a rollback stopped by ctrl-C, a SIGTERM or --timeout before it records
// the older release puts the newer one back, as a failed one does: its
// configuration, its secrets, the pointer, and its services once the older
// release's had begun to start. Nothing is left over: the operator runs the
// rollback again.
func TestARollbackInterruptedBeforeItRecordsPutsTheNewerReleaseBack(t *testing.T) {
	for _, tc := range []struct {
		name, step string
		interrupt  func(h *harness, fn func(ctx context.Context))
	}{
		// The pointer has moved and 1.2.0's secrets are rendered, its
		// configuration not yet.
		{"before the render", "render-configuration", cancelAsSecretsRender},
		// The configuration is rendered: as the runtime checks it, and as
		// 1.2.0's services start.
		{"after the render", "validate-runtime", func(h *harness, fn func(context.Context)) {
			cancelAt(h, "Validate", fn)
		}},
		{"as the services start", "start-services", func(h *harness, fn func(context.Context)) {
			cancelAt(h, "Up", fn)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := rollbackHarnessWithANewSecret(t)
			ctx := context.Background()
			before := readConfig(t, h)
			h.Runtime.Calls = nil

			var result ops.Result
			var err error
			tc.interrupt(h, func(ctx context.Context) {
				result, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
			})

			require.Error(t, err)
			assert.Equal(t, domain.ExitInterrupted, domain.ExitCode(err))
			require.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)
			assert.Equal(t, tc.step, result.Record.Error.StepID, "interrupted somewhere else")
			assert.Equal(t, before, readConfig(t, h), "1.3.0 was left over 1.2.0's configuration")
			assert.FileExists(t, filepath.Join(h.Paths.SecretsRenderDir(), "api_token"),
				"1.3.0 was left without a secret only it declares")
			assert.Equal(t, "1.3.0", h.current())
			link, err := os.Readlink(h.Paths.CurrentLink())
			require.NoError(t, err)
			assert.Equal(t, filepath.Join(h.Paths.ReleasesDir(), "1.3.0"), link)
			previous, err := h.Deps.State.PreviousRelease(ctx)
			require.NoError(t, err)
			assert.Equal(t, "1.2.0", previous.Version.String())
			if tc.step == "start-services" {
				assert.Equal(t, 2, countCalls(h.Runtime.Calls, "Up"), "1.3.0 was not brought back up")
			}
			assert.Empty(t, undoCopies(t, h))

			_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
			require.NoError(t, err, "the rollback could not be run again")
			assert.Equal(t, "1.2.0", h.current())
		})
	}
}

// A rollback that cannot decrypt the secrets stops before it moves the
// pointer, as before anything is rendered: the newer release stays on record
// over its own files, with nothing to undo.
func TestARollbackWhoseSecretsCannotBeLoadedLeavesTheNewerReleaseOnRecord(t *testing.T) {
	h := updatedHarness(t)
	setSchema(t, h, 12)
	before := readConfig(t, h)
	h.Secrets.Fail["Load"] = domain.SecretsError(nil, "injected: the secret state cannot be decrypted")

	result, err := ops.Rollback(context.Background(), h.Deps, ops.RollbackOptions{})
	require.Error(t, err)
	assert.Equal(t, domain.StatusFailed, result.Record.Status, "%v", err)
	assert.Equal(t, "load-secrets", result.Record.Error.StepID, "failed somewhere else")
	assert.Equal(t, "1.3.0", h.current(), "the pointer was left on 1.2.0, which nothing installed")
	link, err := os.Readlink(h.Paths.CurrentLink())
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(h.Paths.ReleasesDir(), "1.3.0"), link)
	assert.Equal(t, before, readConfig(t, h))
}

// Once it has recorded the older release, a rollback stopped is not undone:
// putting the pointer back would leave it naming a release that no longer
// runs. The older release stays, with its files.
func TestARollbackInterruptedOnceItRecordsIsLeftThere(t *testing.T) {
	h := updatedHarness(t)
	setSchema(t, h, 12)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The second record of 1.2.0 is record-state's: point-to-previous
	// writes the first.
	h.Deps.State = &cancelOnRecordOf{StateStore: h.Deps.State, version: "1.2.0", at: 2, cancel: cancel}

	result, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.Error(t, err)
	assert.Equal(t, domain.ExitInterrupted, domain.ExitCode(err))
	require.Equal(t, domain.StatusInterrupted, result.Record.Status, "%v", err)
	assert.Equal(t, "retire-parameters", result.Record.Error.StepID, "interrupted somewhere else")
	assert.Equal(t, "1.2.0", h.current())
	assert.Contains(t, readConfig(t, h), "version: 1.2.0", "1.2.0 is recorded over 1.3.0's configuration")
}

// rollbackHarnessWithANewSecret is a converged 1.3.0 with 1.2.0 as previous,
// the schema within 1.2.0's range, and a secret only 1.3.0 declares, which a
// rollback's render prunes from under 1.3.0's containers.
func rollbackHarnessWithANewSecret(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	src := stageUpgradeSource(t, h)
	schema := filepath.Join(src, "secrets.schema.yaml")
	raw, err := os.ReadFile(schema)
	require.NoError(t, err)
	raw = append(raw, "\n  - name: api_token\n    description: Read by 1.3.0 alone\n    required: true\n"+
		"    generator:\n      kind: hex\n      length: 32\n    services: [app]\n"...)
	require.NoError(t, os.WriteFile(schema, raw, 0o644))
	_, err = ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	require.FileExists(t, filepath.Join(h.Paths.SecretsRenderDir(), "api_token"))
	setSchema(t, h, 12)
	return h
}

// cancelAsSecretsRender runs fn under a context cancelled as the secrets
// begin to render, a render it lets finish: the step after it is the one
// interrupted.
func cancelAsSecretsRender(h *harness, fn func(ctx context.Context)) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.Secrets.RenderGate = func(context.Context) error {
		cancel()
		return nil
	}
	defer func() { h.Secrets.RenderGate = nil }()
	fn(ctx)
}

// cancelOnRecordOf stops the operation as it records a release for the at'th
// time.
type cancelOnRecordOf struct {
	ports.StateStore
	version string
	at      int
	cancel  func()
}

func (s *cancelOnRecordOf) SetCurrentRelease(ctx context.Context, r domain.ReleaseRecord) error {
	err := s.StateStore.SetCurrentRelease(ctx, r)
	if r.Version.String() == s.version {
		if s.at--; s.at == 0 {
			s.cancel()
		}
	}
	return err
}
