package suite

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/backup/hookbackup"
	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// What the release's backup and restore hooks are told and when they run,
// through `morzer backup` and `morzer restore` as an operator runs them: the
// real engine, wired as the CLI wires it, running the example bundle's hooks.

// hookedHarness is an applied installation of the example bundle, edited first
// by edit, whose backups go through the real engine with one named volume.
func hookedHarness(t *testing.T, edit func(t *testing.T, bundleDir string)) (*harness, domain.Installation) {
	t.Helper()
	return hookedHarnessAs(t, "demo", edit)
}

// hookedHarnessAs is hookedHarness for an installation of the example bundle
// that `init --product` named product.
func hookedHarnessAs(t *testing.T, product string, edit func(t *testing.T, bundleDir string)) (*harness, domain.Installation) {
	t.Helper()
	h := newHarness(t)
	h.Deps.Now = steppingClock()
	if edit != nil {
		edit(t, h.Release.Root)
		var err error
		h.Release, err = release.Load(h.Release.Root)
		require.NoError(t, err)
	}
	inst := h.install()
	if product != inst.Product {
		inst.Product = product
		require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
	}
	h.setHookEnv()
	applyBaseline(t, h)

	h.Runtime.Storage = ports.ProjectStorage{Volumes: []ports.NamedVolume{
		{Name: "uploads", Actual: "demo_uploads", Services: []string{"app"}},
	}}
	h.Runtime.VolumeContents = map[string]string{"demo_uploads": "the-quarterly-report.pdf"}

	public, err := sopsage.GenerateIdentity(h.Paths.AgeIdentityFile())
	require.NoError(t, err)
	cfg, err := h.Deps.RuntimeConfigFor(h.Release, inst)
	require.NoError(t, err)
	h.Deps.Backup = hookbackup.New(hookbackup.Config{
		Hooks:          h.Deps.Hooks,
		Release:        h.Release,
		Installation:   inst,
		Paths:          h.Paths,
		ManagerVersion: "1.0.0",
		Runtime:        h.Runtime,
		RuntimeConfig:  cfg,
		AllowDowntime:  true,
		Now:            h.Deps.Now,
		Recipients:     func(context.Context) ([]string, error) { return []string{public}, nil },
		// The disk's own unless a test sets h.Deps.FreeSpace after the
		// harness is built.
		FreeSpace: func(dir string) (int64, error) {
			if h.Deps.FreeSpace != nil {
				return h.Deps.FreeSpace(dir)
			}
			return atomicfs.FreeSpace(dir)
		},
	})
	return h, inst
}

// probeHook makes one of the bundle's hooks write line's output to
// $DEMO_DATA_DIR/<file> as it starts.
func probeHook(t *testing.T, bundleDir, hook, file, command string) {
	t.Helper()
	path := filepath.Join(bundleDir, "hooks", hook)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	probed := strings.Replace(string(raw), "set -eu\n",
		"set -eu\n"+command+` > "${DEMO_DATA_DIR:?}/`+file+"\"\n", 1)
	require.NotEqual(t, string(raw), probed, "hooks/%s no longer starts with set -eu", hook)
	require.NoError(t, os.WriteFile(path, []byte(probed), 0o755))
}

func probed(t *testing.T, h *harness, file string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(h.Paths.DataDir(), file))
	require.NoError(t, err, "the hook never wrote %s, so it did not run", file)
	return string(raw)
}

func restoreAll(h *harness, inst domain.Installation, components ...ports.Component) (ops.Result, error) {
	return ops.Restore(context.Background(), h.Deps, ops.RestoreOptions{
		Options:                 ops.Options{Force: true},
		ConfirmedInstallationID: inst.ID,
		Components:              components,
	})
}

// Backup and restore hooks read `<PRODUCT>_COMPOSE_PROJECT` like every other
// hook (hooks.md, "What the runtime adds"). The engine set the variable in the
// environment it built and then replaced that map with the backup's own
// variables, so neither hook ever saw it. Asked of the hook processes, not of
// the environment builder, because the builder always had it.
func TestBackupAndRestoreHooksAreToldTheComposeProject(t *testing.T) {
	t.Setenv("DEMO_COMPOSE_PROJECT", "")
	h, inst := hookedHarness(t, func(t *testing.T, dir string) {
		probeHook(t, dir, "backup", ".project-backup", `printf '%s' "${DEMO_COMPOSE_PROJECT:-unset}"`)
		probeHook(t, dir, "restore", ".project-restore", `printf '%s' "${DEMO_COMPOSE_PROJECT:-unset}"`)
	})

	_, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	_, err = restoreAll(h, inst)
	require.NoError(t, err)

	require.Equal(t, "demo", probed(t, h, ".project-backup"), "the backup hook was not told the Compose project")
	require.Equal(t, "demo", probed(t, h, ".project-restore"), "the restore hook was not told the Compose project")
}

// The backup engine builds its hooks' environment itself, so it is told the
// host with each call and reads the runtime from its installation
// (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, where the backup engine gets the platform).
func TestABackupAndARestoreHookAreToldTheHost(t *testing.T) {
	const host = `printf '%s/%s/%s' "${DEMO_PLATFORM:-unset}" "${DEMO_ARCHITECTURE:-unset}" "${DEMO_RUNTIME:-unset}"`
	h, inst := hookedHarness(t, func(t *testing.T, dir string) {
		madeForDarwin(t, dir)
		probeHook(t, dir, "backup", ".host-backup", host)
		probeHook(t, dir, "restore", ".host-restore", host)
	})
	h.Deps.Platform = "darwin"

	_, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	_, err = restoreAll(h, inst)
	require.NoError(t, err)

	want := "darwin/" + runtime.GOARCH + "/compose"
	assert.Equal(t, want, probed(t, h, ".host-backup"), "the backup hook")
	assert.Equal(t, want, probed(t, h, ".host-restore"), "the restore hook")
}

// backupVarsProbe writes every backup or restore variable the hook process
// holds, one NAME=value line each, as env lists them.
const backupVarsProbe = `{ env | grep -E '^[A-Z0-9_]+_BACKUP_(ID|COMPONENTS|REASON|RELEASE_VERSION)=' || true; } | sort`

// backupVarName is a name backupVarsProbe reports.
var backupVarName = regexp.MustCompile(`^[A-Z0-9_]+_BACKUP_(ID|COMPONENTS|REASON|RELEASE_VERSION)$`)

// withoutInheritedBackupVars unsets, for the test, every variable the probe
// would report that the test process already holds. A hook inherits the
// manager's environment, so one left in a shell or set by a CI runner would
// read as the manager's.
func withoutInheritedBackupVars(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		if name, value, _ := strings.Cut(kv, "="); backupVarName.MatchString(name) {
			t.Setenv(name, value) // restores it after the test
			require.NoError(t, os.Unsetenv(name))
		}
	}
}

// backupVars reads what backupVarsProbe wrote to file, refusing a name that
// appears twice.
func backupVars(t *testing.T, h *harness, file string) map[string]string {
	t.Helper()
	vars := map[string]string{}
	for line := range strings.Lines(probed(t, h, file)) {
		name, value, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		_, twice := vars[name]
		require.False(t, twice, "the hook holds %s twice", name)
		vars[name] = value
	}
	return vars
}

// Managers to 0.22.0 named a backup's own variables after the installation,
// so a backup or restore hook written then for an installation `init
// --product other` named reads OTHER_BACKUP_ID. They take the release's
// prefix now, as every other variable does, and keep the installation's too
// while it is deprecated, with the same values: a hook reading the old name
// found nothing, in a restore as well. The manager's value replaces one the
// operator's shell happens to hold.
func TestBackupAndRestoreHooksOfAnInstallationNamedOtherwiseReadBothPrefixes(t *testing.T) {
	ctx := context.Background()
	withoutInheritedBackupVars(t)
	t.Setenv("OTHER_BACKUP_ID", "a-value-left-in-the-shell")
	h, inst := hookedHarnessAs(t, "other", func(t *testing.T, dir string) {
		probeHook(t, dir, "backup", ".vars-backup", backupVarsProbe)
		probeHook(t, dir, "restore", ".vars-restore", backupVarsProbe)
	})

	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	_, err = restoreAll(h, inst, ports.ComponentDatabase)
	require.NoError(t, err)

	for file, suffixes := range map[string][]string{
		".vars-backup":  {"ID", "COMPONENTS", "REASON"},
		".vars-restore": {"ID", "COMPONENTS", "RELEASE_VERSION"},
	} {
		vars := backupVars(t, h, file)
		require.Len(t, vars, 2*len(suffixes), "%s: the hook holds %v", file, vars)
		for _, suffix := range suffixes {
			current, ok := vars["DEMO_BACKUP_"+suffix]
			require.True(t, ok, "%s: no DEMO_BACKUP_%s under the release's prefix", file, suffix)
			old, ok := vars["OTHER_BACKUP_"+suffix]
			require.True(t, ok, "%s: no OTHER_BACKUP_%s under the installation's prefix", file, suffix)
			assert.Equal(t, current, old, "%s: the two names of BACKUP_%s disagree", file, suffix)
		}
		assert.Equal(t, refs[0].ID, vars["DEMO_BACKUP_ID"], "%s: the hook was told another backup", file)
	}
	assert.Equal(t, "manual", backupVars(t, h, ".vars-backup")["OTHER_BACKUP_REASON"])
	assert.Equal(t, "database", backupVars(t, h, ".vars-restore")["OTHER_BACKUP_COMPONENTS"])
}

// An installation named as its release has one prefix, so its hooks hold one
// set of the backup's variables.
func TestBackupAndRestoreHooksOfAnInstallationNamedAsItsReleaseHoldOneSet(t *testing.T) {
	ctx := context.Background()
	withoutInheritedBackupVars(t)
	h, inst := hookedHarness(t, func(t *testing.T, dir string) {
		probeHook(t, dir, "backup", ".vars-backup", backupVarsProbe)
		probeHook(t, dir, "restore", ".vars-restore", backupVarsProbe)
	})

	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	_, err = restoreAll(h, inst, ports.ComponentDatabase)
	require.NoError(t, err)

	for file, suffixes := range map[string][]string{
		".vars-backup":  {"COMPONENTS", "ID", "REASON"},
		".vars-restore": {"COMPONENTS", "ID", "RELEASE_VERSION"},
	} {
		var want []string
		for _, suffix := range suffixes {
			want = append(want, "DEMO_BACKUP_"+suffix)
		}
		vars := backupVars(t, h, file)
		assert.ElementsMatch(t, want, slices.Collect(maps.Keys(vars)), "%s: the hook holds %v", file, vars)
	}
}

// The example bundle's backup hook names its dump `database`, as the docs show
// it, and the manager filed it as `files`: it called an artifact the database
// only when its name contained "db".
func TestTheExampleBundlesDatabaseArtifactIsRecordedAsTheDatabase(t *testing.T) {
	ctx := context.Background()
	h, _ := hookedHarness(t, nil)

	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	manifest, err := h.Deps.Backup.Inspect(ctx, refs[0])
	require.NoError(t, err)

	recorded := map[string]ports.Component{}
	for _, c := range manifest.Components {
		recorded[c.Path] = c.Component
	}
	require.Equal(t, ports.ComponentDatabase, recorded["database.sql.zst.age"], "the artifact named database was filed as %v", recorded)
	require.Equal(t, ports.ComponentFiles, recorded["files.tar.zst.age"], "the artifact named files was filed as %v", recorded)
}

// withoutRestoreHook is the bundle as an older release would ship it: a backup
// hook, and no restore operation.
func withoutRestoreHook(t *testing.T, dir string) {
	patchManifest(t, dir, "  restore:\n    kind: hook\n    command: [\"hooks/restore\"]\n    timeout: 120m\n", "")
}

// A backup holding a database, restored under a release with no restore hook --
// after a rollback to an older one, say -- put the volumes back, skipped the
// database and reported success. It is refused before anything stops, naming
// what would be left behind, and the refusal is not journaled as a restore.
// Naming the components restores the volumes alone.
func TestARestoreThatWouldSkipTheDatabaseIsRefusedBeforeAnythingChanges(t *testing.T) {
	ctx := context.Background()
	h, inst := hookedHarness(t, withoutRestoreHook)
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	h.Runtime.VolumeContents["demo_uploads"] = "written-since-the-backup"
	h.Runtime.Calls = nil

	result, err := restoreAll(h, inst)

	require.Error(t, err, "the restore put the volumes back, skipped the database and reported success")
	refusal := domain.AsError(err)
	assert.Contains(t, refusal.Message, "holds the database and files components")
	assert.Contains(t, refusal.Message, "declares no restore operation")
	assert.Contains(t, refusal.Hint, "--component volumes")
	assert.Empty(t, result.Record.ID, "the refusal was journaled as a restore")
	records, err := h.Deps.State.Operations(ctx, ports.Filter{})
	require.NoError(t, err)
	for _, rec := range records {
		assert.NotEqual(t, domain.OpTypeRestore, rec.Type, "the refusal left a restore record")
	}
	assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a restore that was refused")
	assert.Equal(t, "written-since-the-backup", h.Runtime.VolumeContents["demo_uploads"], "a volume was written")

	_, err = restoreAll(h, inst, ports.ComponentVolumes)
	require.NoError(t, err, "the volumes alone could not be restored")
	assert.Equal(t, "the-quarterly-report.pdf", h.Runtime.VolumeContents["demo_uploads"])
}

// Under a release with no restore operation a restore puts back the volumes
// alone, and `--component volumes` out of a backup that holds none puts back
// nothing. The backup engine refused it only as it began to restore, with the
// services stopped. It is refused before anything stops, naming what the
// backup holds, and the refusal is not journaled as a restore (#814).
func TestARestoreOfVolumesFromABackupWithNoneIsRefusedBeforeAnythingStops(t *testing.T) {
	ctx := context.Background()
	h, inst := hookedHarness(t, withoutRestoreHook)
	h.Runtime.Storage = ports.ProjectStorage{}
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	manifest, err := h.Deps.Backup.Inspect(ctx, refs[0])
	require.NoError(t, err)
	require.Empty(t, manifest.VolumeRecords(), "the backup holds a volume")
	require.True(t, manifest.HoldsProductData(), "the backup holds nothing to restore at all")
	h.Runtime.Calls = nil

	result, err := restoreAll(h, inst, ports.ComponentVolumes)

	require.Error(t, err, "a restore that put back nothing went ahead")
	refusal := domain.AsError(err)
	assert.Contains(t, refusal.Message, "backup "+refs[0].ID+" holds no volumes, and release "+
		h.Release.Version().String()+" declares no restore operation to put back the rest")
	assert.Contains(t, refusal.Hint, "declares a `restore` operation")
	assert.NotContains(t, refusal.Hint, "--component volumes", "the refusal named a restore that puts back nothing")
	assert.Empty(t, result.Record.ID, "the refusal was journaled as a restore, so it came from a step")
	records, err := h.Deps.State.Operations(ctx, ports.Filter{})
	require.NoError(t, err)
	for _, rec := range records {
		assert.NotEqual(t, domain.OpTypeRestore, rec.Type, "the refusal left a restore record")
	}
	assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a restore that was refused")
}

// The same restore journaled before that refusal existed and cut off before it
// stopped anything is refused on `--resume` as a fresh one is, before the
// services stop. Its remedy is the refusal's own: only a release with a
// restore operation puts the backup back, and the fresh restore a resume
// would name, of the volumes again, puts back nothing (#814).
func TestAResumeOfVolumesFromABackupWithNoneIsRefusedBeforeAnythingStops(t *testing.T) {
	ctx := context.Background()
	h, inst := hookedHarness(t, withoutRestoreHook)
	h.Runtime.Storage = ports.ProjectStorage{}
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
		ID: "op-earlier", Type: domain.OpTypeRestore, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now().Add(time.Hour)), InstallationID: inst.ID,
		To: h.Release.Version(), Flags: map[string]string{"backup_id": refs[0].ID, "components": "volumes"},
		Steps: []domain.StepRecord{
			{ID: "verify-backup", Status: domain.StepInterrupted, Restartable: true},
			{ID: "stop-services", Status: domain.StepPending, Restartable: true},
		},
	}))
	h.Runtime.Calls = nil

	_, err = ops.Restore(ctx, h.Deps, ops.RestoreOptions{
		Options: ops.Options{Force: true, Resume: true}, ConfirmedInstallationID: inst.ID,
	})

	require.Error(t, err, "a resume that put back nothing went ahead")
	assert.Contains(t, err.Error(), "holds no volumes")
	assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a resume that was refused")
	hint := domain.AsError(err).Hint
	assert.Contains(t, hint, "declares a `restore` operation")
	assert.NotContains(t, hint, "volumes alone", "the refusal named a restore that puts back nothing")
}

// A restore whose selected components put back nothing of the backup stopped
// the services, started them again and exited 0: the volumes out of a backup
// that holds none, or only components no restore puts back. It is refused
// before anything stops, as a backup error, naming what the backup holds and
// the `--component` that puts it back, which then gets through (#860).
func TestARestoreThatPutsBackNothingIsRefusedBeforeAnythingStops(t *testing.T) {
	for name, tc := range map[string]struct {
		edit      func(t *testing.T, dir string)
		volumes   bool
		selected  ports.Component
		holds     string
		remedy    ports.Component
		hookAside bool
	}{
		"the volumes, out of a backup with none": {
			selected: ports.ComponentVolumes, holds: "holds the database and the files",
			remedy: "database,files",
		},
		"the config, under a release with a restore operation": {
			volumes: true, selected: ports.ComponentConfig, holds: "holds the volumes, the database and the files",
			remedy: "volumes,database,files",
		},
		"the config, under a release with none": {
			edit: withoutRestoreHook, volumes: true, selected: ports.ComponentConfig,
			holds: "holds the volumes, the database and the files", remedy: ports.ComponentVolumes, hookAside: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			h, inst := hookedHarness(t, tc.edit)
			if !tc.volumes {
				h.Runtime.Storage = ports.ProjectStorage{}
			}
			_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
			require.NoError(t, err)
			refs, err := h.Deps.Backup.List(ctx)
			require.NoError(t, err)
			h.Runtime.Calls = nil

			result, err := restoreAll(h, inst, tc.selected)

			require.Error(t, err, "a restore that put back nothing went ahead")
			refusal := domain.AsError(err)
			assert.Equal(t, domain.ExitBackup, domain.ExitCode(err), "refused as another kind of mistake")
			assert.Contains(t, refusal.Message, "backup "+refs[0].ID+" "+tc.holds+", and `--component "+
				string(tc.selected)+"` puts back none of it under release "+h.Release.Version().String())
			assert.Contains(t, refusal.Hint, "`--component "+string(tc.remedy)+"`")
			if tc.hookAside {
				assert.Contains(t, refusal.Hint, "only a release that declares a `restore` operation puts back the database and the files")
			} else {
				assert.NotContains(t, refusal.Hint, "declares a `restore` operation")
			}
			assert.Empty(t, result.Record.ID, "the refusal was journaled as a restore, so it came from a step")
			records, err := h.Deps.State.Operations(ctx, ports.Filter{})
			require.NoError(t, err)
			for _, rec := range records {
				assert.NotEqual(t, domain.OpTypeRestore, rec.Type, "the refusal left a restore record")
			}
			assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a restore that was refused")

			var remedy []ports.Component
			for _, c := range strings.Split(string(tc.remedy), ",") {
				remedy = append(remedy, ports.Component(c))
			}
			_, err = restoreAll(h, inst, remedy...)
			require.NoError(t, err, "the restore the refusal named does not get through")
		})
	}
}

// The same restore journaled before that refusal existed and cut off before it
// stopped anything is refused on `--resume` as a fresh one is, before the
// services stop, pointing at the fresh restore of what the backup holds: a
// resume keeps the components it was started with. Out of a backup that holds
// nothing a restore puts back, no fresh restore is named, since none would put
// anything back either (#860).
func TestAResumeThatPutsBackNothingIsRefusedBeforeAnythingStops(t *testing.T) {
	for name, tc := range map[string]struct {
		withoutData bool
		holds       string
		fresh       string
	}{
		"out of a backup with no volumes": {
			holds: "holds the database and the files", fresh: " --component database,files",
		},
		"out of a backup with none of the product's data": {
			withoutData: true, holds: "holds none of the product's data",
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			h, inst := hookedHarness(t, nil)
			h.Runtime.Storage = ports.ProjectStorage{}
			_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
			require.NoError(t, err)
			refs, err := h.Deps.Backup.List(ctx)
			require.NoError(t, err)
			if tc.withoutData {
				h.Deps.Backup = withoutData{BackupEngine: h.Deps.Backup, id: refs[0].ID}
			}
			steps := []domain.StepRecord{{ID: "verify-backup", Status: domain.StepInterrupted, Restartable: true}}
			for _, id := range []string{"check-compatibility", "check-space", "stop-services", "restore-volumes",
				"restore-data", "reapply-release", "smoke-test"} {
				steps = append(steps, domain.StepRecord{ID: id, Status: domain.StepPending, Restartable: true})
			}
			require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
				ID: "op-earlier", Type: domain.OpTypeRestore, Status: domain.StatusInterrupted,
				StartedAt: domain.NewTime(time.Now().Add(time.Hour)), InstallationID: inst.ID,
				To: h.Release.Version(), Flags: map[string]string{"backup_id": refs[0].ID, "components": "volumes"},
				Steps: steps,
			}))
			h.Runtime.Calls = nil

			_, err = ops.Restore(ctx, h.Deps, ops.RestoreOptions{
				Options: ops.Options{Force: true, Resume: true}, ConfirmedInstallationID: inst.ID,
			})

			require.Error(t, err, "a resume that put back nothing went ahead")
			assert.Equal(t, domain.ExitBackup, domain.ExitCode(err))
			assert.Contains(t, err.Error(), tc.holds+", and `--component volumes` puts back none of it")
			assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a resume that was refused")
			hint := domain.AsError(err).Hint
			if tc.fresh != "" {
				assert.Contains(t, hint,
					"`morzer restore --backup "+refs[0].ID+tc.fresh+" --force --confirm "+inst.ID+"`",
					"the refusal named a way through a resume cannot take")
			} else {
				assert.NotContains(t, hint, "morzer restore", "the refusal named a restore that puts back nothing")
			}
			records, err := h.Deps.State.Operations(ctx, ports.Filter{})
			require.NoError(t, err)
			for _, rec := range records {
				if rec.Type != domain.OpTypeRestore {
					continue
				}
				assert.Equal(t, "op-earlier", rec.ID, "the refusal journaled a restore of its own")
				assert.Equal(t, domain.StepPending, stepStatuses(rec)["stop-services"], "the resume reached the stop")
			}
		})
	}
}

// otherKey is an age identity no backup in a test was encrypted to.
func otherKey(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "other.key")
	_, err := sopsage.GenerateIdentity(path)
	require.NoError(t, err)
	return path
}

// stepStatuses is a record's steps by id.
func stepStatuses(rec domain.OperationRecord) map[string]domain.StepStatus {
	out := map[string]domain.StepStatus{}
	for _, step := range rec.Steps {
		out[step.ID] = step.Status
	}
	return out
}

// A restore given a key the backup is not encrypted to, or none on a machine
// whose own key is not a recipient -- a rebuilt one -- stopped the services and
// failed as it decrypted the first component, past the point of no return. The
// key is tried on each component's header at check-space, before anything
// stops, and the refusal names --identity; the right key then gets through
// (#815).
func TestARestoreWhoseKeyCannotDecryptTheBackupIsRefusedBeforeAnythingStops(t *testing.T) {
	for name, tc := range map[string]struct {
		// refuse sets the restore up to be refused and returns the key
		// it passes, and the key that gets through.
		refuse func(t *testing.T, h *harness) (given, right string)
	}{
		"--identity names a key that is not a recipient": {func(t *testing.T, h *harness) (string, string) {
			return otherKey(t), ""
		}},
		"the machine's own key is not a recipient": {func(t *testing.T, h *harness) (string, string) {
			old := filepath.Join(t.TempDir(), "old.key")
			raw, err := os.ReadFile(h.Paths.AgeIdentityFile())
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(old, raw, 0o600))
			_, err = sopsage.GenerateIdentity(h.Paths.AgeIdentityFile())
			require.NoError(t, err)
			return "", old
		}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			h, inst := hookedHarness(t, nil)
			_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
			require.NoError(t, err)
			given, right := tc.refuse(t, h)
			h.Runtime.VolumeContents["demo_uploads"] = "written-since-the-backup"
			h.Runtime.Calls = nil

			result, err := ops.Restore(ctx, h.Deps, ops.RestoreOptions{
				Options: ops.Options{Force: true}, ConfirmedInstallationID: inst.ID, IdentityFile: given,
			})

			require.Error(t, err, "a restore whose key cannot decrypt the backup went ahead")
			assert.Contains(t, domain.AsError(err).Hint, "--identity")
			assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a restore that was refused")
			steps := stepStatuses(result.Record)
			assert.Equal(t, domain.StepFailed, steps["check-space"], "the refusal did not come from check-space")
			assert.Equal(t, domain.StepPending, steps["stop-services"], "the services were stopped first")
			assert.Equal(t, "written-since-the-backup", h.Runtime.VolumeContents["demo_uploads"], "a volume was written")

			_, err = ops.Restore(ctx, h.Deps, ops.RestoreOptions{
				Options: ops.Options{Force: true}, ConfirmedInstallationID: inst.ID, IdentityFile: right,
			})
			require.NoError(t, err, "the key the backup is encrypted to was refused")
			assert.Equal(t, "the-quarterly-report.pdf", h.Runtime.VolumeContents["demo_uploads"])
		})
	}
}

// Another installation's backup was refused by the backup engine only as it
// began to restore, with the services stopped. A restore refuses it before
// anything stops, as a return does, and before the journal records a
// restore; --allow-cross-installation still restores it.
func TestARestoreOfAnotherInstallationsBackupIsRefusedBeforeAnythingStops(t *testing.T) {
	ctx := context.Background()
	h, inst := hookedHarness(t, nil)
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	ownedBy(t, refs[0], "inst_other")
	h.Runtime.Calls = nil

	result, err := restoreAll(h, inst)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "belongs to installation inst_other")
	assert.Empty(t, result.Record.ID, "the refusal was journaled as a restore, so it came from a step")
	assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a restore that was refused")

	_, err = ops.Restore(ctx, h.Deps, ops.RestoreOptions{
		Options: ops.Options{Force: true}, ConfirmedInstallationID: inst.ID, AllowCrossInstallation: true,
	})
	require.NoError(t, err, "--allow-cross-installation did not restore it")
}

// ownedBy rewrites a backup's manifest on disk to name another installation.
func ownedBy(t *testing.T, ref ports.BackupRef, installationID string) {
	t.Helper()
	path := filepath.Join(ref.Path, ports.BackupManifestFileName)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var manifest map[string]any
	require.NoError(t, json.Unmarshal(raw, &manifest))
	manifest["installation_id"] = installationID
	raw, err = json.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o600))
}

// A restore of another installation's backup journaled before that refusal
// existed, and cut off before it stopped anything, is refused on `--resume` as
// a fresh one is, pointing at the fresh restore that names the choice, since
// a resume keeps the one it was started with.
func TestAResumeOfAnotherInstallationsBackupIsRefusedBeforeAnythingStops(t *testing.T) {
	ctx := context.Background()
	h, inst := hookedHarness(t, nil)
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	ownedBy(t, refs[0], "inst_other")
	steps := []domain.StepRecord{{ID: "verify-backup", Status: domain.StepInterrupted, Restartable: true}}
	for _, id := range []string{"check-compatibility", "check-space", "stop-services", "restore-volumes",
		"restore-data", "reapply-release", "smoke-test"} {
		steps = append(steps, domain.StepRecord{ID: id, Status: domain.StepPending})
	}
	require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
		ID: "op-earlier", Type: domain.OpTypeRestore, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now().Add(time.Hour)), InstallationID: inst.ID,
		To: h.Release.Version(), Flags: map[string]string{"backup_id": refs[0].ID}, Steps: steps,
	}))
	h.Runtime.Calls = nil

	_, err = ops.Restore(ctx, h.Deps, ops.RestoreOptions{
		Options: ops.Options{Force: true, Resume: true}, ConfirmedInstallationID: inst.ID,
	})

	require.Error(t, err, "a resume of another installation's backup went ahead")
	assert.Contains(t, err.Error(), "belongs to installation inst_other")
	assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a resume that was refused")
	assert.Contains(t, domain.AsError(err).Hint,
		"`morzer restore --backup "+refs[0].ID+" --allow-cross-installation --force --confirm "+inst.ID+"`")
}

// A restore cut off after its check and before it stopped anything asks about
// the key again when it resumes: the key's path is not journaled, and the one
// the resume is given may not be the one the restore was (#815).
func TestAResumeThatStoppedNothingChecksTheKeyAgain(t *testing.T) {
	ctx := context.Background()
	h, inst := hookedHarness(t, nil)
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	var steps []domain.StepRecord
	for _, id := range []string{"verify-backup", "check-compatibility", "check-space"} {
		steps = append(steps, domain.StepRecord{ID: id, Status: domain.StepSucceeded, Restartable: true})
	}
	for _, id := range []string{"stop-services", "restore-volumes", "restore-data", "reapply-release", "smoke-test"} {
		steps = append(steps, domain.StepRecord{ID: id, Status: domain.StepPending})
	}
	require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
		ID: "op-earlier", Type: domain.OpTypeRestore, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now().Add(time.Hour)), InstallationID: inst.ID,
		To: h.Release.Version(), Flags: map[string]string{"backup_id": refs[0].ID}, Steps: steps,
	}))
	h.Runtime.Calls = nil

	_, err = ops.Restore(ctx, h.Deps, ops.RestoreOptions{
		Options: ops.Options{Force: true, Resume: true}, ConfirmedInstallationID: inst.ID, IdentityFile: otherKey(t),
	})

	require.Error(t, err, "a resume whose key cannot decrypt the backup went ahead")
	assert.Contains(t, domain.AsError(err).Hint, "--identity")
	assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a resume that was refused")

	resumed, err := ops.Restore(ctx, h.Deps, ops.RestoreOptions{
		Options: ops.Options{Force: true, Resume: true}, ConfirmedInstallationID: inst.ID,
	})
	require.NoError(t, err, "the resume with the machine's key was refused")
	assert.Equal(t, "op-earlier", resumed.Record.ID)
}

// backupHookElsewhere narrows the backup hook to a platform this host is not,
// so a backup taken here holds the volumes and nothing the hook wrote.
func backupHookElsewhere(t *testing.T, dir string) {
	other := "darwin"
	if runtime.GOOS == "darwin" {
		other = "linux"
	}
	madeForDarwin(t, dir)
	patchManifest(t, dir, "    command: [\"hooks/backup\"]\n", "    command: [\"hooks/backup\"]\n    platforms: ["+other+"]\n")
	patchManifest(t, dir, `min_manager_version: "`+domain.PlatformsMinManagerVersion+`"`,
		`min_manager_version: "`+domain.HookPlatformsMinManagerVersion+`"`)
}

// A backup taken where the release's backup hook does not run holds no dump.
// The restore hook, run over it on a host where the hook does run, found none
// and failed after the volumes went back. It is refused before anything stops,
// and the volumes alone can still be restored.
func TestARestoreHookIsNotRunOverABackupItsHookNeverWrote(t *testing.T) {
	ctx := context.Background()
	h, inst := hookedHarness(t, backupHookElsewhere)
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	h.Runtime.VolumeContents["demo_uploads"] = "written-since-the-backup"
	h.Runtime.Calls = nil

	result, err := restoreAll(h, inst)

	require.Error(t, err, "the restore hook ran over a backup that holds no dump")
	refusal := domain.AsError(err)
	assert.Contains(t, refusal.Message, "holds no database or files for the restore hook to put back")
	assert.Contains(t, refusal.Hint, "--component volumes")
	assert.Empty(t, result.Record.ID, "the refusal was journaled as a restore")
	assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a restore that was refused")
	assert.Equal(t, "written-since-the-backup", h.Runtime.VolumeContents["demo_uploads"], "a volume was written")

	_, err = restoreAll(h, inst, ports.ComponentVolumes)
	require.NoError(t, err, "the volumes alone could not be restored")
	assert.Equal(t, "the-quarterly-report.pdf", h.Runtime.VolumeContents["demo_uploads"])
}

// The engine refuses the same, whichever part of the restore it is asked for,
// so a caller that reaches it another way -- a resume of a restore journaled
// before the refusal existed -- cannot skip the database either. The volumes
// part refuses before it writes a volume.
func TestTheEngineRefusesToRestoreADatabaseWithNoRestoreHook(t *testing.T) {
	ctx := context.Background()
	h, inst := hookedHarness(t, withoutRestoreHook)
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	require.NoError(t, h.Runtime.Down(ctx, ports.RuntimeConfig{}, ports.DownOptions{}))
	h.Runtime.VolumeContents["demo_uploads"] = "written-since-the-backup"

	for _, part := range []ports.RestorePart{ports.RestoreEverything, ports.RestoreVolumes, ports.RestoreHook} {
		err := h.Deps.Backup.Restore(ctx, refs[0], ports.RestoreOptions{
			TargetInstallationID: inst.ID, Part: part,
		})
		require.Error(t, err, "the %q part skipped the database and reported success", part)
		assert.Contains(t, err.Error(), "declares no restore operation", "the %q part failed for another reason", part)
		assert.Equal(t, "written-since-the-backup", h.Runtime.VolumeContents["demo_uploads"], "the %q part wrote a volume", part)
	}
}

// A restore journaled before that refusal existed and cut off before it stopped
// anything is refused on `--resume` as a fresh one is: before the services
// stop, pointing at the fresh restore that gets through. Resumed, it stopped
// them and the engine refused over the data, leaving the product down until a
// person cleared it. One cut off once the data was back still resumes, and
// brings the product up: refusing it would leave it down for nothing.
func TestAResumeThatStoppedNothingIsRefusedAsAFreshRestoreIs(t *testing.T) {
	ids := []string{"verify-backup", "check-compatibility", "check-space", "stop-services", "restore-volumes",
		"restore-data", "reapply-release", "smoke-test"}
	for name, tc := range map[string]struct {
		cutOff  string
		refused bool
	}{
		"verifying the backup":      {"verify-backup", true},
		"checking its release":      {"check-compatibility", true},
		"checking the space":        {"check-space", true},
		"bringing the product back": {"reapply-release", false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			h, inst := hookedHarness(t, withoutRestoreHook)
			_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
			require.NoError(t, err)
			refs, err := h.Deps.Backup.List(ctx)
			require.NoError(t, err)
			var steps []domain.StepRecord
			status := domain.StepSucceeded
			for _, id := range ids {
				step := domain.StepRecord{ID: id, Status: status, Restartable: true}
				if id == tc.cutOff {
					step.Status, status = domain.StepInterrupted, domain.StepPending
				}
				steps = append(steps, step)
			}
			require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
				ID: "op-earlier", Type: domain.OpTypeRestore, Status: domain.StatusInterrupted,
				StartedAt: domain.NewTime(time.Now().Add(time.Hour)), InstallationID: inst.ID,
				To: h.Release.Version(), Flags: map[string]string{"backup_id": refs[0].ID}, Steps: steps,
			}))
			h.Runtime.Calls = nil

			_, err = ops.Restore(ctx, h.Deps, ops.RestoreOptions{
				Options: ops.Options{Force: true, Resume: true}, ConfirmedInstallationID: inst.ID,
			})

			if !tc.refused {
				require.NoError(t, err, "a resume past the data was refused, leaving the product down")
				assert.Contains(t, h.Runtime.Calls, "Up")
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "declares no restore operation")
			assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a resume that was refused")
			assert.Contains(t, domain.AsError(err).Hint,
				"`morzer restore --backup "+refs[0].ID+" --force --confirm "+inst.ID+"`",
				"the refusal named a way through a resume cannot take")
			_, err = restoreAll(h, inst, ports.ComponentVolumes)
			require.NoError(t, err, "the fresh restore the refusal named does not get through")
		})
	}
}

// A restore interrupted before it stopped anything holds no update back, so the
// release may narrow its backup hook before the resume. A resume over a backup
// that hook never wrote into is refused before anything stops, as a fresh
// restore is.
func TestAResumeThatStoppedNothingChecksTheBackupHoldsADump(t *testing.T) {
	ctx := context.Background()
	h, inst := hookedHarness(t, backupHookElsewhere)
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
		ID: "op-earlier", Type: domain.OpTypeRestore, Status: domain.StatusInterrupted,
		StartedAt: domain.NewTime(time.Now().Add(time.Hour)), InstallationID: inst.ID,
		To: h.Release.Version(), Flags: map[string]string{"backup_id": refs[0].ID},
		Steps: []domain.StepRecord{
			{ID: "verify-backup", Status: domain.StepInterrupted, Restartable: true},
			{ID: "stop-services", Status: domain.StepPending, Restartable: true},
		},
	}))
	h.Runtime.Calls = nil

	_, err = ops.Restore(ctx, h.Deps, ops.RestoreOptions{
		Options: ops.Options{Force: true, Resume: true}, ConfirmedInstallationID: inst.ID,
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "holds no database or files for the restore hook to put back")
	assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a resume that was refused")
	assert.Contains(t, domain.AsError(err).Hint, "--component volumes")
}

// `restore --component volumes` ran the restore hook too, which reloaded the
// database the operator had left out. The hook runs only for a restore that
// includes the database or the files, and is told which in
// <PRODUCT>_BACKUP_COMPONENTS; the journal says it was skipped.
func TestARestoreOfTheVolumesAloneDoesNotRunTheRestoreHook(t *testing.T) {
	ctx := context.Background()
	h, inst := hookedHarness(t, func(t *testing.T, dir string) {
		probeHook(t, dir, "restore", ".restore-components", `printf '%s' "${DEMO_BACKUP_COMPONENTS-unset}"`)
	})
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	h.Runtime.VolumeContents["demo_uploads"] = "written-since-the-backup"
	probe := filepath.Join(h.Paths.DataDir(), ".restore-components")

	result, err := restoreAll(h, inst, ports.ComponentVolumes)
	require.NoError(t, err)
	assert.Equal(t, "the-quarterly-report.pdf", h.Runtime.VolumeContents["demo_uploads"], "the volumes were not restored")
	_, statErr := os.Stat(probe)
	assert.True(t, os.IsNotExist(statErr), "the restore hook ran for a restore of the volumes alone")
	for _, step := range result.Record.Steps {
		if step.ID == "restore-data" {
			assert.Equal(t, domain.StepSkipped, step.Status, "the journal says the database was restored")
		}
	}

	_, err = restoreAll(h, inst, ports.ComponentFiles)
	require.NoError(t, err)
	assert.Equal(t, "files", probed(t, h, ".restore-components"), "the hook was not told what to restore")
}

// The engine leaves the hook out of a restore of the volumes alone whichever
// part it is asked for, not only when the lifecycle layer skips the step, and
// runs it for one that names the database.
func TestTheEngineRunsTheRestoreHookOnlyForTheDatabaseAndFiles(t *testing.T) {
	hook := &recordingHooks{}
	f := newVolumeFixtureWithHook(t, domain.BackupSpec{}, true, hook, nil)
	ctx := context.Background()
	ref, err := f.engine.Create(ctx, ports.Scope{}, nil)
	require.NoError(t, err)
	require.NoError(t, f.runtime.Stop(ctx, ports.RuntimeConfig{}, nil, 0))

	for _, part := range []ports.RestorePart{ports.RestoreEverything, ports.RestoreHook} {
		require.NoError(t, f.engine.Restore(ctx, ref, ports.RestoreOptions{
			Components: []ports.Component{ports.ComponentVolumes}, Part: part,
			IdentityFile: f.identity, TargetInstallationID: "inst-volumes",
		}))
		assert.Equal(t, 1, hook.ran, "the %q part ran the restore hook for the volumes alone", part)
	}
	// With nothing to run, the hook's part decrypts nothing: a key that
	// cannot be read is never asked for, and the dump never lands in
	// plaintext beside the backup.
	require.NoError(t, f.engine.Restore(ctx, ref, ports.RestoreOptions{
		Components: []ports.Component{ports.ComponentVolumes}, Part: ports.RestoreHook,
		IdentityFile: filepath.Join(t.TempDir(), "no-such.key"), TargetInstallationID: "inst-volumes",
	}), "the hook's part decrypted the database for a restore that does not read it")
	require.NoError(t, f.engine.Restore(ctx, ref, ports.RestoreOptions{
		Components: []ports.Component{ports.ComponentDatabase}, Part: ports.RestoreHook,
		IdentityFile: f.identity, TargetInstallationID: "inst-volumes",
	}))
	assert.Equal(t, 2, hook.ran, "the restore hook did not run for the database")
}

// A backup taken on an older release, at an older schema, restored under this
// one. The compatibility check warned that "migrations will run after the
// restore" and none did: the re-apply only started the services, over a
// database at the backup's schema. It runs the release's migrations first, as
// apply does.
func TestARestoreRunsTheMigrationsItWarnsOfBeforeTheServicesStart(t *testing.T) {
	ctx := context.Background()
	h, inst := hookedHarness(t, nil)
	schema := filepath.Join(h.Paths.DataDir(), ".schema")
	require.NoError(t, os.WriteFile(schema, []byte("7\n"), 0o600))
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	takenOn(t, refs[0].Path, "1.1.0")
	require.NoError(t, os.WriteFile(schema, []byte("12\n"), 0o600))

	var atStart string
	h.Runtime.OnCall = func(method string) {
		if method == "Up" {
			raw, _ := os.ReadFile(schema)
			atStart = strings.TrimSpace(string(raw))
		}
	}
	_, err = restoreAll(h, inst)
	require.NoError(t, err)

	require.Contains(t, messagesOf(h), "migrations will run after the restore")
	require.Equal(t, "12", atStart, "the services started over the backup's schema: the migrations it warned of did not run first")
}

// A release that declares no database_schema_max says nothing about reading a
// schema a newer release left, so a backup taken on one is refused (#789). A
// backup it took itself, or an older one, is still restored: that is the way
// back, and its own migrations bring an older schema forward.
func TestARestoreRefusesANewerReleasesBackupUnderAReleaseWithNoSchemaMax(t *testing.T) {
	ctx := context.Background()
	h, inst := hookedHarness(t, func(t *testing.T, dir string) {
		path := filepath.Join(dir, "manifest.yaml")
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path,
			[]byte(replaceOnce(string(raw), "  database_schema_max: 12\n", "")), 0o644))
	})
	require.NoError(t, os.WriteFile(filepath.Join(h.Paths.DataDir(), ".schema"), []byte("7\n"), 0o600))
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	refs, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)

	takenOn(t, refs[0].Path, "1.3.0")
	_, err = restoreAll(h, inst)
	require.Error(t, err)
	assert.Equal(t, domain.ExitIncompatible, domain.ExitCode(err))
	assert.Contains(t, domain.AsError(err).Message, "declares no database_schema_max")

	// The files run the restore hook, which is handed the database dump too.
	_, err = restoreAll(h, inst, ports.ComponentFiles)
	require.Error(t, err, "a files restore reaches the database through the hook")
	assert.Contains(t, domain.AsError(err).Message, "declares no database_schema_max")

	// The volumes alone leave the schema as it is.
	_, err = restoreAll(h, inst, ports.ComponentVolumes)
	require.NoError(t, err, "a restore that puts back no database was refused over its schema")

	takenOn(t, refs[0].Path, "1.2.0")
	_, err = restoreAll(h, inst)
	require.NoError(t, err, "a backup the release took itself must still restore")
}

// A migration that fails stops the re-apply before the services start: they
// would run against a database half way between two schemas. The restore is
// left for a person, its services down, as any failure past the data is.
func TestAMigrationThatFailsInARestoreLeavesTheServicesDown(t *testing.T) {
	ctx := context.Background()
	h, inst := hookedHarness(t, func(t *testing.T, dir string) {
		path := filepath.Join(dir, "hooks", "migrate")
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		failing := strings.Replace(string(raw), "set -eu\n",
			"set -eu\n[ \"${DEMO_OPERATION_TYPE:-}\" != restore ] || exit 1\n", 1)
		require.NotEqual(t, string(raw), failing, "hooks/migrate no longer starts with set -eu")
		require.NoError(t, os.WriteFile(path, []byte(failing), 0o755))
	})
	_, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	h.Runtime.Calls = nil

	result, err := restoreAll(h, inst)

	require.Error(t, err, "the restore finished over a migration that failed")
	assert.Contains(t, err.Error(), "reapply-release", "the restore failed somewhere other than the re-apply")
	assert.NotContains(t, h.Runtime.Calls, "Up", "the services started over a migration that failed")
	assert.Equal(t, domain.StatusManualIntervention, result.Record.Status)
}

// takenOn rewrites the release a backup records it was taken on.
func takenOn(t *testing.T, dir, version string) {
	t.Helper()
	path := filepath.Join(dir, ports.BackupManifestFileName)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var manifest map[string]any
	require.NoError(t, json.Unmarshal(raw, &manifest))
	manifest["release_version"] = version
	edited, err := json.Marshal(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, edited, 0o600))
}

// Backup and restore hooks are told what every other hook is: the release's
// parameters, the operation running them and the log level (#598). The backup
// engine built their environment without them, so a hook reading
// $DEMO_PARAM_HTTP_PORT under `set -u` failed.
func TestBackupAndRestoreHooksGetTheParametersAndTheOperation(t *testing.T) {
	ctx := context.Background()
	const probe = `{ env | grep -E '^DEMO_(PARAM_[A-Z0-9_]+|OPERATION_ID|OPERATION_TYPE|LOG_LEVEL)=' || true; } | sort`
	// A hook inherits the manager's environment, so one the shell running
	// the tests exports would be captured too.
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "DEMO_") {
			t.Setenv(name, "")
			require.NoError(t, os.Unsetenv(name))
		}
	}
	h, inst := hookedHarness(t, func(t *testing.T, dir string) {
		probeHook(t, dir, "backup", ".env-backup", probe)
		probeHook(t, dir, "restore", ".env-restore", probe)
	})

	backup, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	restore, err := restoreAll(h, inst, ports.ComponentDatabase)
	require.NoError(t, err)

	for file, op := range map[string]struct {
		id  string
		typ domain.OperationType
	}{
		".env-backup":  {backup.Record.ID, domain.OpTypeBackup},
		".env-restore": {restore.Record.ID, domain.OpTypeRestore},
	} {
		vars := backupVars(t, h, file)
		assert.Equal(t, map[string]string{
			"DEMO_PARAM_HTTP_PORT": "18080",
			"DEMO_PARAM_LOG_LEVEL": "info",
			"DEMO_OPERATION_ID":    op.id,
			"DEMO_OPERATION_TYPE":  string(op.typ),
			"DEMO_LOG_LEVEL":       "info",
		}, vars, "%s", file)
	}

	// The backup an update takes first runs the installed release's hook,
	// with that release's parameters as recorded: not a value the update
	// sets for the release it installs, which nothing has saved yet.
	update, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{
		Ref:        stageUpgradeSource(t, h),
		Parameters: map[string]string{"http_port": "18081"},
	})
	require.NoError(t, err)
	vars := backupVars(t, h, ".env-backup")
	assert.Equal(t, update.Record.ID, vars["DEMO_OPERATION_ID"])
	assert.Equal(t, string(domain.OpTypeUpdate), vars["DEMO_OPERATION_TYPE"])
	assert.Equal(t, "18080", vars["DEMO_PARAM_HTTP_PORT"], "the installed release's hook got the update's value")
}
