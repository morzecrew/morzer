package suite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/backup/hookbackup"
	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	"github.com/morzecrew/morzer/internal/domain"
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
	h := newHarness(t)
	h.Deps.Now = steppingClock()
	if edit != nil {
		edit(t, h.Release.Root)
		var err error
		h.Release, err = release.Load(h.Release.Root)
		require.NoError(t, err)
	}
	inst := h.install()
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
	require.Equal(t, ports.ComponentDatabase, recorded["database.sql.age"], "the artifact named database was filed as %v", recorded)
	require.Equal(t, ports.ComponentFiles, recorded["files.tar.age"], "the artifact named files was filed as %v", recorded)
}
