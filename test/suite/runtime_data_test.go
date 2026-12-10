package suite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/backup/hookbackup"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// Data per runtime (RFC 0084 P2): a release keeps a Compose installation's
// volume and backup hook, and a launchd installation of it keeps no data.

// onRuntime declares #656's two runtimes in the fixture's release, launchd
// keeping no data, and puts the installation on runtime.
func onRuntime(runtime string) func(*hookbackup.Config) {
	return func(cfg *hookbackup.Config) {
		cfg.Release.Manifest.Runtimes = domain.Runtimes{
			"compose": {Files: []domain.RuntimeFile{{File: "compose.yaml"}}},
			"launchd": {
				Files:  []domain.RuntimeFile{{File: "services.yaml"}},
				Backup: &domain.RuntimeBackup{Data: domain.BackupDataNone},
			},
		}
		cfg.Installation.Runtime = runtime
	}
}

// A Compose installation backs up its volume and runs the backup hook, as
// before. A launchd installation's backup, with nothing of the product's to
// capture, is accepted, and runs no backup operation.
func TestEachRuntimeIsBackedUpAsItKeepsData(t *testing.T) {
	ctx := context.Background()

	hooks := &recordingHooks{}
	f := newVolumeFixtureWithHook(t, domain.BackupSpec{}, true, hooks, nil, onRuntime("compose"))
	ref, err := f.engine.Create(ctx, ports.Scope{}, nil)
	require.NoError(t, err)
	manifest, err := f.engine.Inspect(ctx, ref)
	require.NoError(t, err)
	assert.True(t, manifest.HoldsProductData())
	assert.NotEmpty(t, manifest.VolumeRecords(), "the Compose installation's volume was not captured")
	assert.Equal(t, 1, hooks.ran, "the Compose installation's backup hook did not run")

	hooks = &recordingHooks{}
	f = newVolumeFixtureWithHook(t, domain.BackupSpec{}, true, hooks, nil, onRuntime("launchd"))
	f.runtime.Storage = ports.ProjectStorage{}
	require.NoError(t, os.MkdirAll(filepath.Dir(f.paths.InstallationFile()), 0o700))
	require.NoError(t, os.WriteFile(f.paths.InstallationFile(), []byte("schema_version: 1\n"), 0o600))
	ref, err = f.engine.Create(ctx, ports.Scope{}, nil)
	require.NoError(t, err, "a launchd installation that keeps no data could not back up")
	manifest, err = f.engine.Inspect(ctx, ref)
	require.NoError(t, err)
	assert.False(t, manifest.HoldsProductData())
	assert.Zero(t, hooks.ran, "a runtime that keeps no data ran the release's backup operation")
}

// The release's backup.volumes is Compose's, not launchd's (decision 9). A
// volume launchd's project defines anyway is captured under the normal
// policy, rather than left out because Compose's policy excludes it.
func TestARuntimeThatKeepsNoDataReadsNoReleaseWideVolumePolicy(t *testing.T) {
	ctx := context.Background()
	f := newVolumeFixtureWithHook(t, domain.BackupSpec{Volumes: map[string]domain.VolumeSpec{
		"pgdata": {Consistency: domain.VolumeExclude},
	}}, true, &recordingHooks{}, nil, onRuntime("launchd"))

	ref, err := f.engine.Create(ctx, ports.Scope{}, nil)
	require.NoError(t, err)
	manifest, err := f.engine.Inspect(ctx, ref)
	require.NoError(t, err)
	assert.Equal(t, ports.ConsistencyCold, volumeRecord(t, manifest, "pgdata").Volume.Consistency,
		"launchd's pgdata was left out under Compose's volume policy")
}

// declareLaunchd adds launchd, keeping no data, beside a bundle's Compose,
// whose migrate, backup and restore operations and schema bounds stay the
// release's; and, for a 1.3.0 bundle, says Compose's backups belong off the
// machine.
func declareLaunchd(t *testing.T, src string) {
	t.Helper()
	patchManifest(t, src, "\nrequirements:\n",
		"  launchd:\n    files: [compose/compose.yaml]\n    profiles:\n      embedded: [compose/compose.embedded.yaml]\n"+
			"    backup:\n      data: none\n\nrequirements:\n")
	patchManifest(t, src, `min_manager_version: "0.0.0"`,
		`min_manager_version: "`+domain.RuntimeDataMinManagerVersion+`"`)
	if strings.HasSuffix(src, "1.3.0") {
		patchManifest(t, src, "backup:\n  volumes:\n", "backup:\n  off_machine: expected\n  volumes:\n")
	}
}

// onLaunchd puts the harness's installation, already written, on launchd: the
// installed release declares it, as its record's digest says, and the fake
// runtime answers to its name.
func onLaunchd(t *testing.T, h *harness) {
	t.Helper()
	ctx := context.Background()
	declareLaunchd(t, h.Release.Root)
	var err error
	h.Release, err = release.Load(h.Release.Root)
	require.NoError(t, err)
	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	current.Digest = h.Release.Digest
	require.NoError(t, h.Deps.State.SetCurrentRelease(ctx, current))
	native := runtimeNamingTools{h.Runtime, "launchd", nil}
	h.Deps.Runtime, h.Deps.Runtimes = native, []ports.Runtime{h.Runtime, native}
	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Runtime = "launchd"
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
}

// recordSchema records the schema an installation's database is at, and
// leaves no marker for the migrate hook, which writes one whenever it runs.
func recordSchema(t *testing.T, h *harness, schema int) {
	t.Helper()
	ctx := context.Background()
	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	current.SchemaAtInstall = schema
	require.NoError(t, h.Deps.State.SetCurrentRelease(ctx, current))
}

// §6: a launchd installation of a release that gives Compose a migrate
// operation, an off-machine expectation and schema bounds. Its update runs no
// migrate step and warns of no unchecked schema, doctor finds no off-machine
// expectation (the fleet row's is internal/lifecycle/ops's to test), and the
// rollback is not held to Compose's
// schema, which would need a restore to go from 14 back to 1.2.0's 12.
func TestALaunchdInstallationTakesNoneOfComposesData(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.install()
	onLaunchd(t, h)
	h.setHookEnv()
	applyBaseline(t, h)
	var unchecked []string
	h.Deps.Bus.SubscribeFunc(func(e events.Event) {
		if e.Level == events.LevelWarn && strings.Contains(e.Message, "schema range was not checked") {
			unchecked = append(unchecked, e.Message)
		}
	})

	src := stageUpgradeSource(t, h)
	declareLaunchd(t, src)
	_, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(h.Paths.DataDir(), ".schema"))
	assert.True(t, os.IsNotExist(err), "the update ran Compose's migrate operation on launchd")
	assert.Empty(t, unchecked, "the update warned of a schema launchd does not have")

	assert.Equal(t, events.CheckOK, doctorCheck(t, h, "backup.target-reachable").Status,
		"doctor held launchd to Compose's off-machine expectation")

	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.NoError(t, err, "the rollback was held to Compose's schema")
	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", current.Version.String())
}

// The unattended gate, CheckUpgrade and `update --check`, on a launchd
// installation recording a schema past Compose's bounds: each would refuse
// or hide 1.3.0 for Compose, and passes it for launchd.
func TestALaunchdInstallationIsNotHeldToComposesSchema(t *testing.T) {
	ctx := context.Background()
	h, _, _, _ := followingHarnessWith(t, declareLaunchd)
	onLaunchd(t, h)
	h.setHookEnv()
	applyBaseline(t, h)
	recordSchema(t, h, 20)
	armAutoApply(t, h)

	res, err := ops.RunUnattended(ctx, h.Deps, ops.UnattendedOptions{})
	require.NoError(t, err)
	assert.True(t, res.Applied, "the unattended update was held: %s", res.Assessment.Why())

	_, err = ops.Rollback(ctx, h.Deps, ops.RollbackOptions{})
	require.NoError(t, err)
	recordSchema(t, h, 20)
	check, err := ops.CheckForUpdate(ctx, h.Deps, ops.UpdateCheckOptions{Explicit: true})
	require.NoError(t, err)
	assert.Equal(t, "1.3.0", check.Latest.String(), "update --check hid a release launchd can take")
}
