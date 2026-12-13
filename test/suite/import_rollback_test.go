package suite

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// keptFile is a file as a test found it: its bytes and mode, or absent.
type keptFile struct {
	Data   string
	Mode   fs.FileMode
	Absent bool
}

// importTouches is every file `installation import` writes or removes before
// install-units, and the keys it keeps rather than writes. Not the boot
// directory install-units rewrites: the release these tests import over
// declares no boot step, so it has none, and
// TestAFailedInstallPutsBackTheBootFilesItRewrote puts that step's files back.
func importTouches(p domain.Paths) []string {
	return []string{
		p.InstallationFile(), p.InstallationState(),
		p.ChannelMarksFile(), p.ChannelIndexesFile(), p.BackupPushesFile(),
		p.SecretsFile(), filepath.Join(p.EtcDir, "secrets.recipients.yaml"),
		p.SigningKeyFile(), p.SigningKeyPQFile(), p.AgeIdentityFile(),
	}
}

func snapshotFiles(t *testing.T, paths []string) map[string]keptFile {
	t.Helper()
	out := make(map[string]keptFile, len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			out[path] = keptFile{Absent: true}
			continue
		}
		require.NoError(t, err)
		info, err := os.Stat(path)
		require.NoError(t, err)
		out[path] = keptFile{Data: string(data), Mode: info.Mode().Perm()}
	}
	return out
}

// forcedImportOverALiveInstallation is a live installation, with channel
// marks, indexes and pushes of its own, and the export of another one to
// import over it with --force.
func forcedImportOverALiveInstallation(t *testing.T) (live *machine, opts ops.ImportOptions) {
	t.Helper()
	ctx := context.Background()
	recoveryPath, recoveryPub := generateRecoveryKey(t)
	origin := initOriginMachine(t, ctx, recoveryPub)
	exportPath := filepath.Join(t.TempDir(), "demo.export.yaml")
	_, err := ops.Export(ctx, origin.Deps, ops.ExportOptions{Path: exportPath})
	require.NoError(t, err)
	export, err := ops.LoadExport(exportPath)
	require.NoError(t, err)

	live = initOriginMachine(t, ctx, recoveryPub)
	for _, path := range []string{live.Paths.ChannelMarksFile(), live.Paths.ChannelIndexesFile(), live.Paths.BackupPushesFile()} {
		require.NoError(t, os.WriteFile(path, []byte("the live installation's "+filepath.Base(path)+"\n"), 0o640))
	}
	return live, ops.ImportOptions{
		SourcePath: exportPath, Export: export, IdentityFile: recoveryPath,
		Options: ops.Options{Force: true}, InstallUnits: true,
	}
}

// A forced import that fails leaves the installation it would have replaced as
// it found it: its record, its state, the channels' marks and indexes, what it
// pushed, its secret state and its keys, byte for byte (#759). The import's
// compensation used to delete the record and the secret state, which were the
// live installation's by then.
func TestAFailedForcedImportLeavesTheInstallationItWouldReplace(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	live, opts := forcedImportOverALiveInstallation(t)
	before := snapshotFiles(t, importTouches(live.Paths))
	for _, path := range []string{live.Paths.InstallationFile(), live.Paths.SecretsFile(), live.Paths.SigningKeyFile()} {
		require.False(t, before[path].Absent, "%s is not part of the live installation", path)
	}

	supervisor := fakes.NewSupervisor()
	supervisor.Present = true
	supervisor.Fail["InstallUnits"] = errors.New("the units cannot be written")
	live.Deps.Supervisor = supervisor
	_, err := ops.Import(ctx, live.Deps, opts)
	require.ErrorContains(t, err, `at step "install-units"`)

	assert.Equal(t, before, snapshotFiles(t, importTouches(live.Paths)))
	exists, err := live.Deps.State.InstallationExists(ctx)
	require.NoError(t, err)
	assert.True(t, exists, "a failed import left no installation")
	_, err = live.Deps.Secrets.Load(ctx)
	assert.NoError(t, err, "the live installation cannot read its own secret state")
}

// unreadableToTheMachine is a secret store this machine cannot read with, so
// adopt-secret-state fails in its check after it re-encrypted the state.
type unreadableToTheMachine struct{ *sopsage.Store }

func (unreadableToTheMachine) Load(context.Context) (domain.SecretSet, error) {
	return domain.SecretSet{}, domain.SecretsError(nil, "this machine cannot read the state")
}

// The same when it fails at re-encrypting, after the secret state was
// rewritten twice.
func TestAForcedImportThatFailsToAdoptTheSecretStateLeavesItAsItWas(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	live, opts := forcedImportOverALiveInstallation(t)
	before := snapshotFiles(t, importTouches(live.Paths))

	live.Deps.Secrets = unreadableToTheMachine{live.Secrets}
	_, err := ops.Import(ctx, live.Deps, opts)
	require.ErrorContains(t, err, `at step "adopt-secret-state"`)

	assert.Equal(t, before, snapshotFiles(t, importTouches(live.Paths)))
	_, err = live.Secrets.Load(ctx)
	assert.NoError(t, err, "the live installation cannot read its own secret state")
}

// interruptedAtInstallUnits is the operator's Ctrl-C, landing while
// install-units writes the units: the last step, so every step before it has
// something to undo.
type interruptedAtInstallUnits struct {
	*fakes.Supervisor
	interrupt context.CancelFunc
}

func (s interruptedAtInstallUnits) InstallUnits(ctx context.Context, _ []ports.Unit, _ ports.EnableScope) error {
	s.interrupt()
	return ctx.Err()
}

// The same when the import is interrupted, by a signal or its --timeout: no
// --resume continues an import, so what it replaced is put back rather than
// left half-imported, and it still exits as interrupted.
func TestAnInterruptedForcedImportLeavesTheInstallationItWouldReplace(t *testing.T) {
	requireSOPS(t)
	live, opts := forcedImportOverALiveInstallation(t)
	before := snapshotFiles(t, importTouches(live.Paths))

	ctx, interrupt := context.WithCancel(context.Background())
	defer interrupt()
	supervisor := fakes.NewSupervisor()
	supervisor.Present = true
	live.Deps.Supervisor = interruptedAtInstallUnits{supervisor, interrupt}
	_, err := ops.Import(ctx, live.Deps, opts)
	require.ErrorContains(t, err, `cancelled during step "install-units"`)
	assert.Equal(t, domain.ExitInterrupted, domain.ExitCode(err))

	assert.Equal(t, before, snapshotFiles(t, importTouches(live.Paths)))
	_, err = live.Secrets.Load(context.Background())
	assert.NoError(t, err, "the live installation cannot read its own secret state")
}

// noIdentityWritten is a secret store that cannot write this machine's key,
// as over an age directory it cannot write to.
type noIdentityWritten struct{ *sopsage.Store }

func (noIdentityWritten) EnsureIdentity(context.Context, string) (string, error) {
	return "", domain.SecretsError(nil, "the identity cannot be written")
}

// The same when an identity step fails with an ordinary error, before any
// identity moved (#763): create-identity, where the live installation's key is
// missing, and move-identity-aside, refused by an identity already kept under
// the name it would move this one to.
func TestAForcedImportThatFailsAtAnIdentityStepLeavesTheInstallationAsItWas(t *testing.T) {
	requireSOPS(t)
	for _, tc := range []struct {
		step    string
		arrange func(t *testing.T, live *machine, opts *ops.ImportOptions)
	}{
		{"create-identity", func(t *testing.T, live *machine, _ *ops.ImportOptions) {
			require.NoError(t, os.Remove(live.Paths.AgeIdentityFile()))
			live.Deps.Secrets = noIdentityWritten{live.Secrets}
		}},
		{"move-identity-aside", func(t *testing.T, live *machine, opts *ops.ImportOptions) {
			identity := live.Paths.AgeIdentityFile()
			require.NoError(t, os.Remove(identity))
			placeHybridIdentity(t, identity)
			now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
			live.Deps.Now = func() time.Time { return now }
			kept := identity + ".lowered-" + now.Format("20060102T150405Z")
			require.NoError(t, os.WriteFile(kept, []byte("an identity kept before\n"), 0o400))
			opts.LowerFloor = "secrets"
		}},
	} {
		t.Run(tc.step, func(t *testing.T) {
			ctx := context.Background()
			live, opts := forcedImportOverALiveInstallation(t)
			tc.arrange(t, live, &opts)
			before := snapshotFiles(t, importTouches(live.Paths))

			_, err := ops.Import(ctx, live.Deps, opts)
			require.Error(t, err)
			assert.ErrorContains(t, err, `at step "`+tc.step+`"`)
			assert.Equal(t, domain.ExitCompensated, domain.ExitCode(err))

			assert.Equal(t, before, snapshotFiles(t, importTouches(live.Paths)))
			exists, err := live.Deps.State.InstallationExists(ctx)
			require.NoError(t, err)
			assert.True(t, exists, "a failed import left no installation")
		})
	}
}

// On a host with no installation, a failed import leaves nothing of the
// installation behind: no record, no state, no secret state, no recipients'
// roles. The keys it minted stay, as init's do.
func TestAFailedImportOnAFreshHostLeavesNoInstallation(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	_, opts := forcedImportOverALiveInstallation(t)
	fresh := newMachine(t, t.TempDir())
	supervisor := fakes.NewSupervisor()
	supervisor.Present = true
	supervisor.Fail["InstallUnits"] = errors.New("the units cannot be written")
	fresh.Deps.Supervisor = supervisor
	opts.Force = false

	_, err := ops.Import(ctx, fresh.Deps, opts)
	require.ErrorContains(t, err, `at step "install-units"`)

	for _, path := range importTouches(fresh.Paths)[:7] {
		assert.NoFileExists(t, path)
	}
	exists, err := fresh.Deps.State.InstallationExists(ctx)
	require.NoError(t, err)
	assert.False(t, exists)
}
