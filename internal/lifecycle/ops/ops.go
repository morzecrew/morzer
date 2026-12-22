// Package ops implements the operations the CLI exposes, each as a sequence
// of engine steps.
//
// An operation here is a plan, not a procedure: it assembles steps that close
// over ports and hands them to the engine, which owns ordering, journaling and
// compensation. That separation is what makes adding a stage to `apply` a
// matter of adding a step rather than editing a monolith, and what lets the
// whole thing be tested against in-memory adapters with no Docker and no root.
package ops

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/oklog/ulid/v2"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/infra/tools"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// Deps is everything an operation needs. It is one struct rather than a
// parameter list because the set is stable and long, and because assembling it
// in exactly one place -- the CLI's wiring -- is what keeps adapters out of
// the lifecycle layer.
//
// Not every operation uses every field: `status` needs no BackupEngine, and
// `doctor` tolerates a nil Supervisor on a host without systemd. Operations
// check what they need.
type Deps struct {
	Paths domain.Paths

	State  ports.StateStore
	Locker ports.Locker

	// StateFor opens the state of *another* installation on this machine.
	//
	// A function rather than a second store, because the set is not known
	// until the machine is read: `ls` derives one layout per product it
	// finds. It stays a seam rather than a direct constructor call so the
	// adapter is still named in exactly one place -- and so a test can
	// answer for an installation that has no files at all.
	//
	// Nil in a build that never lists: every use checks, and the one
	// operation that needs it refuses by name rather than reporting an
	// unreadable machine.
	StateFor func(domain.Paths) ports.StateStore

	// LockerFor opens the locks of another installation, for the one
	// command that holds every installation's at once: `self-update`
	// (RFC 0046 decision 7). Nil in a build that never does.
	LockerFor func(domain.Paths) ports.Locker

	// SupervisorFor opens the supervisor of another installation, for
	// `self-update`'s catch-up on Windows: Task Scheduler's adapter reads
	// the stamps and writes the logs of the installation it was opened for.
	// Nil in a build that never catches another installation up.
	SupervisorFor func(domain.Paths) ports.Supervisor

	// Runtime is the adapter for the runtime the installation in hand is
	// fixed to: SelectRuntime points it there from the installation's
	// state, and `init` and `installation import` when they learn it.
	Runtime ports.Runtime

	// Runtimes are every runtime adapter this manager can drive on this
	// host, the default first (.telltale/logs/quadlet-adapter.md, "The wiring").
	// Nil means Runtime alone.
	Runtimes []ports.Runtime

	// KnownRuntimes are every runtime adapter this build has, inert,
	// whichever this host or user can drive: what `init` learns the
	// platforms each declared runtime runs on from, so the count is the
	// same for root and for a user (RFC 0084 decisions 2 and 12). Nil
	// counts every declared runtime wherever the release runs it.
	KnownRuntimes []ports.Runtime

	Secrets ports.SecretStore
	Backup  ports.BackupEngine

	// Signer is this machine's own signing identity.
	//
	// Nil in a build or a test that signs nothing, and every use checks --
	// the same discipline as Targets and Supervisor. An installation that
	// has never signed must keep working exactly as it did before signing
	// existed, which is every installation that reached schema 6 by
	// migration (RFC 0028 decision 9).
	Signer ports.Signer

	// SuiteSigner is this machine's ML-DSA-65 key, beside Signer's minisign
	// key (RFC 0078 P3). Nil in a build or a test that signs with minisign
	// alone, which mints and rotates the minisign key as before.
	SuiteSigner ports.SuiteSigner

	// Checker verifies a detached signature against a public key. Separate
	// from Signer because verification needs no private key: `attest
	// verify` must work on a machine that cannot produce new statements.
	Checker ports.SignatureChecker

	// Targets is the registry of places a backup can be kept that are not
	// this machine. Nil in a build or a test that configures none, which is
	// why every use checks: an installation with no targets must keep
	// working exactly as it did before they existed.
	Targets ports.BackupTarget

	// Objects is the same registry seen through the half of it that holds
	// things which are not backups -- attestations, and fleet rows.
	//
	// A second field rather than a type assertion on Targets, so that a
	// build which wires one and not the other is a wiring decision somebody
	// made rather than an interface check failing at three in the morning.
	// Nil in a build that pushes nothing, like every field around it.
	Objects ports.ObjectStore

	Source     ports.ReleaseSource
	Verifier   ports.Verifier
	Health     ports.HealthWaiter
	Supervisor ports.Supervisor
	Renderer   ports.Renderer
	Notifier   ports.Notifier

	Hooks ports.HookRunner

	// Hints reads a sync hint (#482). Without one, a hint is unreadable.
	Hints ports.HintResolver
	Tools *tools.Registry

	Bus    *events.Bus
	Engine *engine.Engine

	ManagerVersion domain.Version

	// FleetSchema is the newest fleet row schema this manager reads, and
	// states in the documents it publishes (#551). Zero is
	// domain.FleetReadSchema; only a test sets it, to stand in for an
	// authority on an older release. What a machine writes never reads it.
	FleetSchema int

	// ManagerFeed says which manager releases are published. Nil in a build
	// that asks nobody.
	ManagerFeed ports.ManagerFeed

	// ManagerUnpacker decides whether a downloaded manager is one this
	// project published. Nil in a build that never replaces itself.
	ManagerUnpacker ports.ManagerUnpacker

	// Redactor receives secret values as they are loaded, so the log
	// handler and the exec runner scrub them from that point on.
	Redactor *logging.Redactor

	// NewOpID generates operation IDs. Injectable so tests get stable
	// journal output.
	NewOpID func(time.Time) string

	// Now is the clock. Injectable for the same reason.
	Now func() time.Time

	// Sleep waits d or until ctx ends; nil is a real wait.
	Sleep func(ctx context.Context, d time.Duration) error

	// FreeSpace reports the bytes available on the filesystem holding a
	// path. Injectable for the same reason as the clock: a diagnostic whose
	// verdict depends on the host's real disk is a diagnostic whose test
	// passes or fails on which machine ran it.
	FreeSpace func(string) (int64, error)

	// ReplaceableByNonRoot says who other than root, and the user the
	// units run as, could replace a file. Injectable for the same reason: a
	// test cannot make a file root's.
	ReplaceableByNonRoot func(string) (string, error)

	// EngineUser is who the engine reads the host's files as, where that is
	// one user rather than root: on a Mac, the user who runs Docker Desktop
	// (RFC 0055 decision 19). That user is given DataDir before services
	// start, and the store, built with the same function, gives it the
	// rendered secrets. Nil where the engine reads as root, as on Linux.
	EngineUser func() (uid, gid int, err error)

	// DiskEncrypted reports whether the disk under the rendered secrets and
	// the age identity is encrypted: FileVault, on a Mac (RFC 0055 decision
	// 5), and BitLocker on Windows (RFC 0079 decision 5). Nil where the disk
	// is not checked, as on Linux, whose secrets render to a tmpfs.
	DiskEncrypted func(context.Context) (bool, error)

	// RunDirWriters lists who other than root can write a directory, for
	// the one RunDir's own entry sits in where that is not root's alone: a
	// Mac's /private/var/run, which its group can write (.telltale/logs/macos-host.md).
	// Nil where it is not checked, as on Linux, whose /run is root's.
	RunDirWriters func(ctx context.Context, dir string) ([]string, error)

	// InitrdNetwork says why this host's initrd brings up the network, or
	// nothing: a before-network step starts after it (RFC 0075 §9). Nil where
	// it is not asked, as on a Mac.
	InitrdNetwork func(context.Context) string

	// EngineCLI settles the docker CLI root runs: on a Mac, a checked copy of
	// Docker Desktop's, or the one on PATH only root can replace (RFC 0055
	// decisions 18 and 21). Nil where root runs the CLI on PATH, as on Linux.
	EngineCLI func(context.Context) (ports.EngineCLI, error)

	// Platform is the GOOS the platform gates compare a release with (RFC
	// 0055 decisions 2 and 3). Empty is this binary's own. Injectable for the
	// same reason again: the refusals on a Mac are tested on Linux.
	Platform string

	// ManagerPath is the absolute path of this binary, embedded in the
	// supervisor units so they do not depend on PATH.
	ManagerPath string

	// TargetPrefix relocates the absolute paths a manifest declares --
	// configuration targets above all -- underneath a prefix.
	//
	// It backs the hidden --root flag. Manifest targets are required to be
	// absolute, so without this a "relocated" installation would still
	// write its configuration to the real /etc, and --root would be a flag
	// that only half works. Empty in production, where configTarget puts a
	// target under the machine's root instead.
	TargetPrefix string

	// MachineProducts is every product with installation state on this
	// machine, as the caller found it, sorted. Empty means either a bare
	// machine or a caller that did not look -- an embedder, a test -- and
	// both take the same branch below, because "run init" is the right
	// answer to the first and a harmless one to the second.
	//
	// ProductNamed says whether the installation this Deps points at was
	// chosen by the operator (`--product`, `--config`) or inferred.
	//
	// The pair exists for one refusal. A lookup that finds no installation
	// *here* means several different things, and neither layer can tell them
	// apart alone: the caller knows what the machine holds and what the
	// operator asked for, this layer knows the lookup failed. Without
	// ProductNamed the refusal told an operator who had just typed
	// `--product` that `--product` was required.
	MachineProducts []string
	ProductNamed    bool
}

// configTarget resolves a manifest configuration target under the tree it
// belongs to: --root's prefix, or else the machine's root. That is "" on Linux
// and a Mac, and %ProgramData%\morzer on Windows, where a target used as
// written would land in \etc on the current drive, outside the tree's
// protection, in a folder any user may make first (#895).
//
// Under a root the target is cleaned as a rooted path first, with a backslash
// read as the separator it is on Windows, so no spelling of it climbs out:
// "/../../etc/x" is "/etc/x" under the root, not beside it.
func (d *Deps) configTarget(target string) string {
	prefix := cmp.Or(d.TargetPrefix, domain.MachineRoot())
	if prefix == "" {
		return target
	}
	return filepath.Join(prefix, filepath.FromSlash(path.Clean("/"+filepath.ToSlash(target))))
}

// Options are the flags an operation honours. They come from the CLI layer and
// are recorded in the journal where they are consequential.
type Options struct {
	DryRun bool
	Resume bool

	// Yes is non-interactive confirmation. It does not by itself authorise
	// a destructive action; Force does.
	Yes bool

	// Force authorises destructive operations. Every use is journaled.
	Force bool

	// Startup marks the run as systemd's boot-time apply, which skips
	// pulls when images are already local and skips migrations when the
	// schema is current.
	Startup bool

	// BringsBack marks a run that brings back a release that already ran,
	// as `rollback --restore` does under a restore: a fatal check of the
	// vendor's only warns there, as under `rollback` (RFC 0045 decision 4).
	BringsBack bool

	// Wait blocks on the deployment lock rather than failing when it is
	// held.
	Wait bool

	// Timeout bounds the whole operation.
	Timeout time.Duration

	// SkipBackup omits the pre-update backup. Requires Force, and is
	// journaled so an incident review can see the choice.
	SkipBackup bool

	// Profiles overrides the installation's selection of deployment
	// profiles for this run; none means the recorded one.
	Profiles []string

	// ForceRecreate replaces every container when the services start, even
	// one whose definition did not change. Set by a profile change alone: a
	// service that reads `.Profile` through a rendered file bind-mounted
	// into it keeps the old contents across a plain `up` (#239).
	ForceRecreate bool

	// SourceRef is where the release being installed came from. Set by
	// `update`, which introduces one; `init` records its own when it stages
	// the release. `apply` re-converges what is already installed and
	// `rollback` returns to a release that arrived earlier, so neither
	// changes the answer.
	SourceRef string

	// PreviousVersion is the release this run replaces, which a migrate
	// step and the smoke test receive as PREVIOUS_VERSION. Set by `update`
	// and `rollback`; `apply` replaces nothing, a first install included.
	PreviousVersion domain.Version

	// Leaving is the installed release when the pointer has moved off it
	// before the render, as `rollback` moves it. The render counts a file
	// against it (RFC 0048 decision 1); zero reads the current release.
	Leaving domain.ReleaseRecord

	// NoGenerateSecrets stops `update` generating the secrets the release
	// it installs adds, as `init --generate-secrets=false` does at init.
	// Journaled. Nothing else generates (RFC 0036).
	NoGenerateSecrets bool

	// Unattended is an update the timer started with nobody watching. Its
	// render refuses a file at a new target rather than keep a copy and
	// replace it (RFC 0048 decision 4): the tick checked before the update,
	// and a file can appear while the backup runs.
	Unattended bool

	// undo is the operation whose render keeps on disk what it replaces,
	// for its own undo and a resumed run's (#813): the ID of its first run,
	// which a resume keeps. Empty keeps it in memory alone.
	undo string
}

// NewOperationID returns a ULID: lexicographically sortable and
// timestamp-prefixed, which is what makes the journal readable in file order.
func NewOperationID(t time.Time) string {
	return "op_" + ulid.MustNew(ulid.Timestamp(t), rand.Reader).String()
}

// newInstallationID returns the id an installation keeps for its life. A ULID
// like an operation's, under its own prefix: minted by NewOperationID, it read
// `op_…` beside the journal's operation ids. Installations created before the
// change keep their `op_` id; nothing parses the prefix.
func newInstallationID(t time.Time) string {
	return "inst_" + ulid.MustNew(ulid.Timestamp(t), rand.Reader).String()
}

// freeSpace reports the bytes available where backups are written.
func (d *Deps) freeSpace(path string) (int64, error) {
	if d.FreeSpace != nil {
		return d.FreeSpace(path)
	}
	return atomicfs.FreeSpace(path)
}

// RefuseUnencryptedDisk is the disk-encryption gate, FileVault on a Mac (RFC
// 0055 decision 5) and BitLocker on Windows (RFC 0079 decision 5): where the
// disk is checked and found unencrypted, plaintext is refused unless this
// installation set `secrets.allow_unencrypted_disk`. The store asks it first in
// every render, and every command that stores a secret before it renders asks
// it before it stores, so a refused change leaves the stored value as it was.
func (d *Deps) RefuseUnencryptedDisk(ctx context.Context) error {
	if d.DiskEncrypted == nil {
		return nil
	}
	allowed := false
	if inst, err := d.State.LoadInstallation(ctx); err == nil {
		allowed = inst.Policy.AllowUnencryptedDisk
	}
	return d.refuseUnencryptedDisk(ctx, allowed)
}

// refuseUnencryptedDisk is RefuseUnencryptedDisk with the override given, for
// `init`, which has no installation yet to hold it.
func (d *Deps) refuseUnencryptedDisk(ctx context.Context, allowed bool) error {
	if d.DiskEncrypted == nil || allowed {
		return nil
	}
	enc := d.encryption()
	on, err := d.DiskEncrypted(ctx)
	if err != nil {
		return domain.SecretsError(err, "cannot tell whether %s is on, so no secret is decrypted to disk", enc.name).
			WithHint("%s", enc.status)
	}
	if on {
		return nil
	}
	return domain.SecretsError(nil,
		"%s is off, and decrypted secrets would be written to an unencrypted disk", enc.name).
		WithHint("%s; or, accepting that anyone with this disk can read every secret, run "+
			"`morzer config set secrets.allow_unencrypted_disk=true`", enc.remedy)
}

// encryption is what encrypts the disk under the rendered secrets on this
// platform: its name, how to see what it reports, and how to turn it on.
type encryption struct{ name, status, remedy string }

func (d *Deps) encryption() encryption {
	if d.platform() != "windows" {
		return encryption{
			name:   "FileVault",
			status: "run `fdesetup status` to see what it reports",
			remedy: "turn FileVault on in System Settings, Privacy & Security",
		}
	}
	// The volumes RunDir and the age identity are on, which the gate asks
	// about, C: for the machine's tree. Enable-BitLocker refuses while
	// install media is in a drive (0x80310030), and a volume setup encrypted
	// with no key protector stays at ProtectionStatus 0 until
	// Resume-BitLocker (RFC 0079 decision 5, spike S4).
	system := driveOf(os.Getenv("SystemDrive"))
	if system == "" {
		system = "C:"
	}
	var steps []string
	var volumes []string
	for _, p := range []string{d.Paths.RunDir, d.Paths.AgeIdentityFile()} {
		vol := driveOf(p)
		if vol == "" {
			vol = system
		}
		if slices.Contains(volumes, vol) {
			continue
		}
		volumes = append(volumes, vol)
		steps = append(steps, bitLockerSteps(vol, system))
	}
	remedy := steps[0]
	if len(steps) > 1 {
		remedy = fmt.Sprintf("for %s, %s; and for %s, %s", volumes[0], steps[0], volumes[1], steps[1])
	}
	return encryption{
		name:   "BitLocker",
		status: "run `Get-BitLockerVolume` in an elevated PowerShell to see what it reports",
		remedy: "with any install media out of the drives, in an elevated PowerShell run " + remedy,
	}
}

// driveOf is the drive a Windows path names, "D:" say, read from its text
// whatever host this runs on, or "".
func driveOf(path string) string {
	if len(path) < 2 || path[1] != ':' {
		return ""
	}
	return strings.ToUpper(path[:2])
}

// bitLockerSteps turns BitLocker on for vol: with the TPM on the system
// volume, and on a data volume, which a TPM protector cannot be, with a
// recovery password and unlocked at boot through the system volume's.
func bitLockerSteps(vol, system string) string {
	if vol == system {
		return fmt.Sprintf("`Enable-BitLocker -MountPoint %[1]s -TpmProtector`, then "+
			"`Add-BitLockerKeyProtector -MountPoint %[1]s -RecoveryPasswordProtector`, keeping the "+
			"recovery password it prints somewhere other than this machine, then `Resume-BitLocker -MountPoint %[1]s`", vol)
	}
	return fmt.Sprintf("`Enable-BitLocker -MountPoint %[1]s -RecoveryPasswordProtector`, keeping the "+
		"recovery password it prints somewhere other than this machine, then "+
		"`Enable-BitLockerAutoUnlock -MountPoint %[1]s`, which needs the system volume protected first", vol)
}

// RenderSecrets renders the release's secrets into the secrets directory,
// RunDir prepared first. Every render goes through here.
func (d *Deps) RenderSecrets(ctx context.Context, schema domain.SecretSchema) ([]ports.RenderedFile, error) {
	// Another tree's services would read them: they share the group, or
	// the users, that the files are given to (#871). Asked once an
	// operation that brings the product up has not asked already.
	if ctx.Value(treesProbed{}) == nil {
		if err := d.refuseAnotherTree(ctx); err != nil {
			return nil, err
		}
	}
	if err := d.PrepareRunDir(ctx); err != nil {
		return nil, err
	}
	files, err := d.Secrets.Render(ctx, d.Paths.SecretsRenderDir(), schema)
	if err != nil {
		return nil, err
	}
	// After the files, so a value the file render refuses is never written
	// into an env file first.
	if err := d.renderEnvFiles(ctx, schema); err != nil {
		return nil, err
	}
	return files, nil
}

// renderEnvFiles writes an env file for each service that takes a secret as
// an environment variable, one line per secret sorted by variable, in the form
// the installation's runtime reads back byte for byte (RFC 0064). An optional
// secret that is unset has no line, so the image's own default applies. A
// file no service takes any longer is removed.
//
// 0400 and the manager's, whatever the declaration's owner: Compose and
// Podman read an env file before the container exists, and nothing mounts it.
func (d *Deps) renderEnvFiles(ctx context.Context, schema domain.SecretSchema) error {
	byService := schema.EnvByService()
	dir := d.Paths.EnvDir()
	if err := pruneEnvFiles(dir, byService); err != nil || len(byService) == 0 {
		return err
	}

	inst, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return err
	}
	rt := d.runtimeNamed(inst.RuntimeName())
	if rt == nil {
		rt = d.Runtime
	}
	format, ok := rt.(ports.EnvFileFormatter)
	if !ok {
		return domain.SecretsError(nil,
			"the %s runtime cannot deliver a secret as an environment variable", inst.RuntimeName())
	}

	set, err := d.Secrets.Load(ctx)
	if err != nil {
		return err
	}
	if err := atomicfs.MkdirExactNoFollow(dir, 0o700); err != nil {
		return err
	}
	for _, service := range slices.Sorted(maps.Keys(byService)) {
		var b strings.Builder
		for _, decl := range byService[service] {
			value, ok := set.Get(decl.Name)
			if !ok || value.IsEmpty() {
				continue
			}
			if err := domain.CheckEnvValue(decl.Name, value.Reveal()); err != nil {
				return err
			}
			b.WriteString(format.EnvFileLine(decl.Env, value.Reveal()) + "\n")
		}
		path, err := d.Paths.EnvFile(service)
		if err != nil {
			return err
		}
		readers, err := d.SecretReaders(ctx, []string{service})
		if err != nil {
			return err
		}
		if err := atomicfs.WriteFile(path, []byte(b.String()), 0o400, readers...); err != nil {
			return domain.SecretsError(err, "cannot write the env file for %s", service)
		}
	}
	return nil
}

// pruneEnvFiles removes the env files of services that take no secret as a
// variable any longer, so a value removed from a release does not stay on
// the tmpfs.
func pruneEnvFiles(dir string, keep map[string][]domain.SecretDeclaration) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return domain.SecretsError(err, "cannot read %s", dir)
	}
	for _, e := range entries {
		service, isEnv := strings.CutSuffix(e.Name(), ".env")
		if _, kept := keep[service]; isEnv && kept {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return domain.SecretsError(err, "cannot remove %s", e.Name())
		}
	}
	return nil
}

// PrepareRunDir recreates RunDir and the managed directories under it with
// their own modes. A boot clears RunDir, and the store would recreate it as the
// secrets directory's parent at that directory's 0700, which on a Mac no
// container's mount passes through (.telltale/logs/macos-host.md).
//
// Without following a link, and refused, where RunDir's parent is checked,
// while RunDir could be moved aside or is someone else's: on a Mac, RunDir's
// own entry is in a directory its group can write, and an account that could
// write there, or had made RunDir, could redirect where root writes decrypted
// secrets between two of these steps. Linux's /run is root's alone.
func (d *Deps) PrepareRunDir(ctx context.Context) error {
	if d.RunDirWriters != nil {
		parent := filepath.Dir(d.Paths.RunDir)
		writers, err := d.RunDirWriters(ctx, parent)
		if err != nil {
			return domain.SecretsError(err, "cannot tell who can write %s, where %s sits", parent, d.Paths.RunDir)
		}
		if len(writers) > 0 {
			return domain.SecretsError(nil,
				"%s can write %s, where %s sits, and so could redirect where decrypted secrets are written",
				strings.Join(writers, ", "), parent, d.Paths.RunDir).
				WithHint("take %s out of the group that owns %s; `ls -ld %s` names it", strings.Join(writers, ", "), parent, parent)
		}
	}
	for _, dir := range d.withSecretsDirMode(d.Paths.EphemeralDirs()) {
		mkdir := atomicfs.MkdirExactNoFollow
		if dir.Path == d.Paths.RunDir && d.RunDirWriters != nil {
			mkdir = atomicfs.MkdirMineNoFollow
		}
		if err := mkdir(dir.Path, os.FileMode(dir.Mode)); err != nil {
			return err
		}
	}
	return nil
}

// up starts services through the runtime, DataDir given to the engine's user
// first.
func (d *Deps) up(ctx context.Context, cfg ports.RuntimeConfig, opts ports.UpOptions) error {
	if err := d.giveDataDir(ctx); err != nil {
		return err
	}
	return d.Runtime.Up(ctx, cfg, opts)
}

// RestartServices restarts services through the runtime, DataDir given to the
// engine's user first, as up gives it: a restart starts processes that write
// there too.
//
// A service that takes a secret as an environment variable is re-created
// instead: a restarted container keeps the environment it was created with
// (RFC 0064 decision 4).
func (d *Deps) RestartServices(ctx context.Context, cfg ports.RuntimeConfig, services []string) error {
	if err := d.giveDataDir(ctx); err != nil {
		return err
	}
	var recreate, restart []string
	for _, s := range services {
		if _, env := cfg.EnvFiles[s]; env {
			recreate = append(recreate, s)
		} else {
			restart = append(restart, s)
		}
	}
	if len(recreate) > 0 {
		if err := d.Runtime.Up(ctx, cfg, ports.UpOptions{Services: recreate, ForceRecreate: true}); err != nil {
			return err
		}
	}
	if len(restart) == 0 && len(recreate) > 0 {
		return nil
	}
	return d.Runtime.Restart(ctx, cfg, restart)
}

// runOneShot runs a service to completion through the runtime, DataDir given to
// the engine's user first: a migration or a task starts its service and what it
// depends on, a database among them, before services start.
func (d *Deps) runOneShot(ctx context.Context, cfg ports.RuntimeConfig, service string, opts ports.RunOptions) (ports.ExitResult, error) {
	if err := d.giveDataDir(ctx); err != nil {
		return ports.ExitResult{}, err
	}
	return d.Runtime.RunOneShot(ctx, cfg, service, opts)
}

// SelectedEngineUser is EngineUser where the selected runtime's engine reads
// the host's files as that one user, and nil otherwise. A runtime with no
// engine, launchd on a Mac, leaves secrets and directories root's, or as RFC
// 0032's owner says (RFC 0074 decision 15; .telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, U1).
func (d *Deps) SelectedEngineUser() func() (uid, gid int, err error) {
	if _, ok := d.Runtime.(ports.FileSharingProber); !ok {
		return nil
	}
	return d.EngineUser
}

// RenderOwner is who the secret store gives each rendered file to: the
// engine's user where SelectedEngineUser has one, and -1, -1, nobody, where
// it does not.
func (d *Deps) RenderOwner() (uid, gid int, err error) {
	if user := d.SelectedEngineUser(); user != nil {
		return user()
	}
	return -1, -1, nil
}

// SecretReaders is the accounts, as SIDs, that may read a rendered file the
// services take, or every service when none is named, where the selected
// runtime's services read theirs as accounts no uid names (scm); nil
// elsewhere, where the file's owner is its reader.
func (d *Deps) SecretReaders(ctx context.Context, services []string) ([]string, error) {
	accounts, ok := d.Runtime.(ports.SecretAccounts)
	if !ok {
		return nil, nil
	}
	return accounts.SecretReaders(ctx, d.Paths.Product, services)
}

// SecretsDirMode is the secrets directory's mode: 0700, or 0711 where the
// selected runtime's services read their files on the host, each as its own
// user, passing through the directory to a file only its owner can read. Any
// local user can then learn a secret file's size and time from its name, and
// never what it holds (RFC 0055 S2; .telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, decision 15 attempt 2).
func (d *Deps) SecretsDirMode() fs.FileMode {
	if _, ok := d.Runtime.(ports.HostSecretReader); ok {
		return 0o711
	}
	return 0o700
}

// withSecretsDirMode is dirs with the secrets directory at SecretsDirMode.
func (d *Deps) withSecretsDirMode(dirs []domain.ManagedDir) []domain.ManagedDir {
	for i := range dirs {
		if dirs[i].Path == d.Paths.SecretsRenderDir() {
			dirs[i].Mode = uint32(d.SecretsDirMode())
		}
	}
	return dirs
}

// giveDataDir gives DataDir to the user the engine reads the host as, where
// that is not root, so a container can write what a hook running as root left
// there (.telltale/logs/macos-host.md).
func (d *Deps) giveDataDir(ctx context.Context) error {
	user := d.SelectedEngineUser()
	if user == nil {
		return nil
	}
	uid, gid, err := user()
	if err != nil {
		return err
	}
	return atomicfs.GiveTree(ctx, d.Paths.DataDir(), uid, gid)
}

// platform is the GOOS the platform gates compare a release with.
func (d *Deps) platform() string {
	if d.Platform != "" {
		return d.Platform
	}
	return runtime.GOOS
}

// host is what a release is told about this machine: the platform the gates
// compare it with, and the architecture this manager was built for (RFC 0080
// decision 2).
func (d *Deps) host() ports.HostInfo {
	return ports.HostInfo{Platform: d.platform(), Architecture: runtime.GOARCH}
}

// replaceableByOthers says who other than root and uid could replace the file
// at path, or "" when nobody could.
func (d *Deps) replaceableByOthers(path string, uid int) (string, error) {
	if d.ReplaceableByNonRoot != nil {
		return d.ReplaceableByNonRoot(path)
	}
	return atomicfs.ReplaceableByOthers(path, uid)
}

// unitsRun reports whether a supervisor runs this layout's units: the system's
// and a user's own do, and under --root they are files in a tree nothing runs.
func (d *Deps) unitsRun() bool { return d.Paths.SystemLayout() || d.Paths.UserLayout() }

// unitUser is who the units run as: root, or for a user installation the user
// who manages it (RFC 0023 row 26), with how a message names them.
func (d *Deps) unitUser() (int, string) {
	switch {
	case d.Paths.UserLayout():
		return os.Geteuid(), fmt.Sprintf("uid %d", os.Geteuid())
	case d.platform() == "windows":
		return 0, "SYSTEM"
	}
	return 0, "root"
}

// systemctl is the command that asks about this installation's units: the
// user's own manager's for a user installation.
func (d *Deps) systemctl() string {
	if d.Paths.UserLayout() {
		return "systemctl --user"
	}
	return "systemctl"
}

// managerInstallHint is where to install a manager only the units' user and
// root can replace, then what to run with it.
func (d *Deps) managerInstallHint(then string) string {
	if d.platform() == "windows" {
		return fmt.Sprintf("install the manager where only SYSTEM and Administrators can replace it, "+
			"such as %%ProgramFiles%%\\morzer, then %s with that copy", then)
	}
	if d.Paths.UserLayout() {
		return fmt.Sprintf("install the manager where only you and root can replace it with "+
			"`curl -fsSL https://morzecrew.github.io/morzer/install.sh | sh -s -- --version %s "+
			"--dir ~/.local/bin`, then %s with that copy", d.ManagerVersion, then)
	}
	return ""
}

func (d *Deps) sleep(ctx context.Context, wait time.Duration) error {
	if d.Sleep != nil {
		return d.Sleep(ctx, wait)
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (d *Deps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d *Deps) fleetSchema() int {
	if d.FleetSchema != 0 {
		return d.FleetSchema
	}
	return domain.FleetReadSchema
}

func (d *Deps) newOpID() string {
	if d.NewOpID != nil {
		return d.NewOpID(d.now())
	}
	return NewOperationID(d.now())
}

// warnDeprecations announces what the bundle being installed is written with
// that this manager will stop reading.
//
// Called from `init` and `update` and from nowhere else, which is the whole of
// the decision. A deprecation warning is only useful at the moment somebody is
// choosing this bundle -- they can decline it, or ask the vendor for one
// written the new way. Every other operator command meets the same manifest
// again and again with no such choice available, and `release.Load` says why it
// refuses to be the place this happens: a warning about a file the operator did
// not write and cannot change is how a project teaches people to ignore its
// warnings.
//
// Both kinds are published here. The api_version warning used to be on the
// update path alone, so a *first install* of a deprecated bundle said nothing
// at all -- found while adding the second kind, and fixed rather than
// reproduced.
//
// A provider name this manager does not have is warned about here for the same
// reason, though it is not a deprecation: `release verify` refuses it, and an
// operator choosing the bundle is the one other person who can act on it.
func (d *Deps) warnDeprecations(m domain.Manifest) {
	if d.Bus == nil {
		return
	}
	if warning, deprecated := m.DeprecationWarning(); deprecated {
		d.Bus.Publish(events.Message(events.LevelWarn,
			"this bundle's api_version %s is deprecated: %s", m.APIVersion, warning))
	}
	for _, f := range m.DeprecatedFields() {
		// Published bare. Message() already opens with the field name,
		// so a subject clause in front of it composes "this bundle uses
		// `runtime` is deprecated" -- two verbs in one clause. `release
		// verify` printed the same message bare all along and read
		// correctly, which is what located the defect in the join.
		d.Bus.Publish(events.Message(events.LevelWarn, "%s", f.Message()))
	}
	for _, problem := range m.UnknownProviders() {
		d.Bus.Publish(events.Message(events.LevelWarn,
			"this bundle names a provider this manager does not have: %s", problem))
	}
}

// warnPlannedDeprecations announces what a bundle is written with, read from
// the source rather than from a staged copy.
//
// Only a plan uses it, and only because a plan stages nothing.
//
// It goes through the source rather than reading a path, because `--release`
// names a directory *or* a `tar.zst`, and joining a filename onto an archive
// produces a path that does not exist. The first version of this did exactly
// that and swallowed the error, so a plan over an archive silently said nothing
// while the operation warned -- the two disagreeing about the same bundle,
// which is the defect this function exists to remove rather than relocate.
//
// Local references only. For a directory Fetch copies and for an archive it
// extracts, both of them cheap and neither of them leaving the machine; a
// registry would mean a plan pulling a bundle over the network to phrase an
// advisory, which is a cost nobody asked a plan for. A remote reference gets no
// warning, and that is a real gap rather than a tidy one -- see the log.
//
// The temporary directory is not a write in the sense a plan is forbidden:
// nothing outside it is touched and it is gone before this returns. The local
// source already does the same thing inside Resolve, for the same reason.
func (d *Deps) checkPlannedRelease(ctx context.Context, releasePath string,
	set map[string]string, profiles []string, requested string) (bool, error) {
	ref, err := ports.ParseRef(releasePath)
	if err != nil {
		return false, err
	}
	if ref.Scheme != "file" {
		// The one case that declines to look, and it says so. Fetching a
		// remote bundle to phrase a plan is a cost nobody asked a plan for.
		d.noteBundleNotValidated(ref)
		return false, nil
	}

	dir, mkErr := os.MkdirTemp("", "morzer-plan-")
	if mkErr != nil {
		return false, domain.Internal(mkErr,
			"cannot create a temporary directory to read the bundle")
	}
	defer func() { _ = os.RemoveAll(dir) }()

	bundle, err := d.Source.Fetch(ctx, ref, dir)
	if err != nil {
		return false, err
	}
	// LoadManifest validates: the answer this plan needs is already computed
	// here, and used to be discarded with a bare return.
	//
	// Named for what the operator passed, not for the copy above. The real
	// path names the source without trying, because Resolve reads a local
	// bundle in place -- so a plan that named its own scratch directory
	// disagreed with the run about a path they were both refusing.
	m, err := release.LoadManifestAs(
		filepath.Join(bundle.String(), release.ManifestFileName), releasePath)
	if err != nil {
		return false, err
	}
	d.warnDeprecations(m)

	// The same checks `stage-release` makes before the release is adopted,
	// and all are pure functions over the manifest just loaded and the flags
	// already in hand -- so a plan makes them for free, and one that skipped
	// them approved an invocation the operation refuses. That is D-055
	// arriving through the parameters instead of the manifest.
	if err := m.Requirements.PlatformRefusal(d.platform(), "release "+m.Metadata.Version.String()); err != nil {
		return false, err
	}
	// And the runtime and the selection, as the write-installation step
	// checks them against the staged release, platform included.
	rel := domain.Release{Manifest: m}
	runtime, err := runtimeForRelease(rel, requested, d.platform(), d.KnownRuntimes)
	if err != nil {
		return false, err
	}
	if err := d.canDrive(runtime); err != nil {
		return false, err
	}
	if len(profiles) > 0 {
		if _, err := rel.Selection(runtime, profiles, d.platform()); err != nil {
			return false, err
		}
	}
	if err := d.refuseUnrunnableBootSteps(rel, profiles); err != nil {
		return false, err
	}
	if _, err := domain.ResolveParameters(m.Parameters, set); err != nil {
		return false, err
	}
	if missing := domain.MissingValues(m.Parameters, set); len(missing) > 0 {
		return false, domain.Usage(
			"release %s declares no default for %s",
			m.Metadata.Version, strings.Join(missing, ", ")).
			WithHint("pass --set %s=<value> (repeat --set for several)", missing[0])
	}
	return true, nil
}

// noteBundleNotValidated says a plan described a bundle it did not check.
//
// The alternative was silence, which reads as a clean bill of health: the plan
// prints its steps and "would create an installation" whether it checked
// anything or not, and nothing in that output distinguishes the two.
func (d *Deps) noteBundleNotValidated(ref ports.Ref) {
	if d.Bus == nil {
		return
	}
	d.Bus.Publish(events.Message(events.LevelWarn,
		"this plan did not validate the bundle's manifest: a %s reference is "+
			"not fetched for a plan, so it is read when the operation runs", ref.Scheme))
}

// engineOptions translates operation options into engine options.
func (d *Deps) engineOptions(opts Options, installationID string, prior *domain.OperationRecord) engine.Options {
	return engine.Options{
		DryRun:         opts.DryRun,
		Resume:         opts.Resume,
		Prior:          prior,
		ManagerVersion: d.ManagerVersion.String(),
		InstallationID: installationID,
		Timeout:        opts.Timeout,
	}
}

// withLock takes the deployment lock for the duration of fn, and trims the
// journal before letting it go (#719).
//
// Every mutating command goes through here, and a user installation's is
// refused here on an engine that is not the user's own. A dry run does not:
// planning mutates nothing, and making `--dry-run` wait on a running update would
// defeat the point of being able to inspect a plan while one is in flight.
func (d *Deps) withLock(ctx context.Context, opID string, opType domain.OperationType, opts Options, fn func(context.Context) error) error {
	return d.withResumeLock(ctx, opID, nil, opType, opts, fn)
}

// withResumeLock is withLock for an operation that may continue prior: its
// lock names the record it resumes, which keeps its id while the lock takes a
// new one, so status can tell that record from a crash's (#856).
func (d *Deps) withResumeLock(ctx context.Context, opID string, prior *domain.OperationRecord, opType domain.OperationType, opts Options, fn func(context.Context) error) error {
	// Before the lock, which another tree's commands do not take, and before
	// a plan, which would plan what the run refuses.
	if bringsUp[opType] {
		if err := d.refuseAnotherTree(ctx); err != nil {
			return err
		}
		ctx = context.WithValue(ctx, treesProbed{}, true)
	}
	if opts.DryRun {
		return fn(ctx)
	}

	var abandoned ports.LockOwner
	release, err := d.Locker.Acquire(ctx, "deployment", ports.LockOptions{
		Wait: opts.Wait,
		Owner: ports.LockOwner{
			PID:         os.Getpid(),
			OperationID: opID,
			Type:        string(opType),
			StartedAt:   domain.NewTime(d.now()),
			Resumes:     excludeID(prior),
		},
		Abandoned: &abandoned,
	})
	if err != nil {
		return err
	}
	defer func() {
		if err := release(); err != nil {
			logging.FromContext(ctx).Error("cannot release the deployment lock", "error", err)
		}
	}()
	// First, whatever follows: taking the lock over replaced the only
	// record of what its dead holder was running.
	d.interruptAbandonedTask(ctx, d.State, abandoned)
	// Last before the lock goes, whatever the operation did, refused
	// included (#719).
	defer d.trimJournal(ctx)

	// A user installation's command on a daemon not the user's own would
	// change the system's installation of the same product (RFC 0023 row
	// 32). Asked once the lock is held, so a command that waited behind
	// another is asked about the daemon it is about to use. Not `init`'s:
	// it may not know its runtime yet, and asks under the lock itself once
	// it does.
	if opType != domain.OpTypeInit {
		if err := d.refuseUnfitRuntime(ctx); err != nil {
			return err
		}
	}

	return fn(ctx)
}

// NotifyDeadline bounds the whole fan-out, not one request.
//
// Notifiers delivers sequentially, so a per-target timeout alone lets N
// unreachable targets add N × that timeout to every operation while each
// individual request looks well behaved. What an operator experiences is the
// sum, so the sum is what is bounded.
const NotifyDeadline = 15 * time.Second

// forwardedKinds is the allowlist of events that may leave the machine.
//
// An allowlist rather than a denylist, so a Kind added later is not forwarded
// until somebody decides it should be. The two here are the outcome an operator
// wants and the diagnostics nobody has looked at.
//
// KindStepOutput is the reason this is a list at all. It carries raw
// subprocess output -- hook stdout, compose stderr, whatever a vendor's
// migration script prints -- and the engine's claim that events carry no
// secrets rests on a redaction handler that has been wrong once already. The
// terminal and the JSONL log get everything; the network gets two kinds.
// Every kind is classified explicitly, including the ones that stay. A map
// holding only the true entries cannot tell "decided against" from "never
// considered", so a Kind added later would default to not-forwarded and look
// deliberate. TestEveryEventKindIsClassified fails until someone chooses.
var forwardedKinds = map[events.Kind]bool{
	events.KindOperationFinished: true,
	events.KindCheck:             true,

	// A staged release is the one event here that is not an outcome, and it
	// is forwarded for that reason: it is a decision waiting for a person,
	// and the person is not at the terminal where the timer ran.
	events.KindUpdateStaged: true,

	// The scheduled `doctor`'s findings, one per run and only when a check
	// is not ok (RFC 0043 decision 6): the reason that timer exists.
	events.KindDoctorFinished: true,

	// A refused desired-state document, and one in force that expired:
	// what an operator learns from a failed update, for a change made from
	// elsewhere (RFC 0057 §5.9).
	events.KindSyncRefused: true,
	events.KindSyncExpired: true,
	// A channel's index gone stale: the freeze signal, sent once.
	events.KindChannelIndexExpired: true,

	events.KindOperationStarted: false, // the outcome is the news, not the start
	events.KindStepStarted:      false, // narration
	events.KindStepProgress:     false, // narration
	events.KindStepFinished:     false, // narration
	events.KindPlan:             false, // a dry run is not an event to wake up for
	events.KindMessage:          false, // engine narration
	events.KindStepOutput:       false, // see above: raw vendor-controlled output
}

// notifyFinished reports an operation's outcome, whatever the outcome was.
//
// Every call site used to sit *after* the `if runErr != nil { return }` guard,
// so the only operations ever reported were the ones that succeeded — which is
// the half nobody needs to be told about. A channel that goes quiet exactly
// when something breaks is worse than no channel, because silence reads as
// "nothing happened".
//
// The status comes from the record where the engine set one: a compensated
// update and an interrupted one are different things to wake up for, and
// flattening both to "failed" would throw that away.
func (d *Deps) notifyFinished(
	ctx context.Context,
	opID string,
	opType domain.OperationType,
	rec domain.OperationRecord,
	runErr error,
) {
	// A plan is not an outcome. Every operation reaches here, including
	// `--dry-run`, which mutates nothing and whose "finished" would be a
	// webhook announcing that somebody looked. Checked on the record rather
	// than on Options because this is the value the engine actually wrote.
	if rec.DryRun {
		return
	}

	status := rec.Status
	var failure *domain.Error
	if runErr != nil {
		failure = domain.AsError(runErr)
		if status == "" || status == domain.StatusRunning {
			status = domain.StatusFailed
		}
	}
	d.notify(ctx, events.OperationFinished(opID, opType, status, rec.Duration(), failure))
}

// notify sends an event to the configured notifier, if the allowlist admits it.
//
// Failures are logged and dropped. A webhook being down must never change the
// outcome of a deployment, and an operator must not learn about a Slack outage
// by way of a rolled-back update.
func (d *Deps) notify(ctx context.Context, ev events.Event) {
	if d.Notifier == nil || !forwardedKinds[ev.Kind] {
		return
	}
	if ev.ID == "" {
		// Monotonic within the process, so two events in one millisecond
		// still sort as they happened: the outbox sends in id order.
		ev.ID = "evt_" + ulid.MustNew(ulid.Timestamp(d.now()), ulid.DefaultEntropy()).String()
	}

	// Bounded, and *not* detached from the operation's context.
	//
	// Detaching was the first instinct -- a failed operation is exactly when
	// the notification matters, and a cancelled parent drops it. But the
	// contexts that are cancelled here are the ones an operator just
	// cancelled: Ctrl-C would then leave the CLI apparently wedged for the
	// whole deadline while it posted to an endpoint nobody is waiting for.
	// Fifteen seconds of unresponsiveness after Ctrl-C is a worse failure
	// than a missing message about a run the operator watched themselves
	// interrupt.
	//
	// The case that matters is unaffected: an operation that *fails* has a
	// live context, so its notification goes out. What is lost is the
	// cancelled and timed-out runs, and the journal is the record for those
	// -- which is what at-most-once delivery already meant.
	ctx, cancel := context.WithTimeout(ctx, NotifyDeadline)
	defer cancel()

	if err := d.Notifier.Notify(ctx, ev); err != nil {
		logging.FromContext(ctx).Warn("notifier failed",
			"notifier", d.Notifier.Name(), "error", err)
		// Kept for the scheduled doctor and `notify flush` to send, where
		// a target could accept it later (RFC 0043 §5.2). Never sent from
		// here: an operation must not wait on a target that is down.
		d.keepUndelivered(ctx, ev, err)
	}
}

// loadInstallation reads the installation, producing an actionable error when
// there is none.
func (d *Deps) loadInstallation(ctx context.Context) (domain.Installation, error) {
	if err := d.noSelection(); err != nil {
		return domain.Installation{}, err
	}
	exists, err := d.State.InstallationExists(ctx)
	if err != nil {
		return domain.Installation{}, err
	}
	if !exists {
		return domain.Installation{}, d.noInstallation()
	}
	return d.State.LoadInstallation(ctx)
}

// noSelection refuses to act on a machine whose installations nobody chose
// between.
//
// Asked before the state is read rather than after the read fails, because the
// product path resolution falls back to when nothing selected one is `morzer` --
// the manager's own name, and so the likeliest name for a real installation. Two
// installations where one is called `morzer` made the placeholder a silent
// choice: `status` loaded it and reported on it, having asked nobody. Refusing
// only when the read *fails* cannot catch that, because the read succeeds.
//
// It stays inside the lookup rather than moving to path resolution: `version`,
// `release verify` and `init` never reach here, and they are the commands an
// operator needs on exactly this machine.
func (d *Deps) noSelection() error {
	if len(d.MachineProducts) < 2 || d.ProductNamed {
		return nil
	}
	// The config path is derived from the layout this command actually
	// resolved, not from the production one: under a relocated root the
	// hint named a file that is not there, which is advice an operator
	// cannot follow.
	first := d.Paths.For(d.MachineProducts[0])
	return domain.Usage("this machine has %d installations, so --product is required",
		len(d.MachineProducts)).
		WithHint("%s — pass `--product %s`, or `--config %s`; `morzer ls` lists them",
			strings.Join(d.MachineProducts, ", "),
			d.MachineProducts[0],
			first.InstallationFile())
}

// RequireInstallationChosen exposes the ambiguity refusal to the CLI layer,
// which asks it once per command rather than once per lookup.
//
// The lookup keeps asking too. This is the same question at two altitudes: the
// command layer knows which commands are about one installation, and the lookup
// knows when one is about to be read -- and an embedder that assembles Deps
// itself only passes the second.
func (d *Deps) RequireInstallationChosen() error { return d.noSelection() }

// noInstallation explains a lookup that found nothing here.
//
// Two answers, because there are two situations and they need opposite advice.
// A machine with no installation is a machine to run `init` on. A machine that
// has installations, none of them the one that was named, is a machine where
// `init` would create one more -- and the operator is not missing an
// installation, they are missing the right name. Reporting the second as the
// first is advice that makes the problem worse, which is what this manager did
// until now.
//
// Nothing here answers the unnamed ambiguous machine: noSelection has already
// refused it, before the read that got us here.
//
// The refusal is a usage error rather than an installation one: nothing about
// the machine is wrong, and the fix is on the command line.
func (d *Deps) noInstallation() error {
	missing := domain.InstallationError(domain.ErrInstallation,
		"no installation found at %s", d.Paths.EtcDir).
		WithHint("run `morzer init` to create one")

	switch {
	case len(d.MachineProducts) == 0:
		// Nothing on the machine, or nobody looked. `init` either way.
		return missing

	case slices.Contains(d.MachineProducts, d.Paths.Product):
		// This installation is the one being asked for and discovery
		// saw its configuration, so what is missing is its recorded
		// state -- a half-created or half-removed installation rather
		// than an absent one. The message is unchanged from before this
		// pair existed; diagnosing the difference is a separate job.
		return missing

	default:
		// Named, and nobody has it. Only a name reaches here: an
		// unnamed product is either the machine's single installation,
		// which the case above matched, or an ambiguity noSelection
		// refused before the state was read.
		return domain.Usage("this machine has no installation named %q", d.Paths.Product).
			WithHint("it has %s", strings.Join(d.MachineProducts, ", "))
	}
}

// hookEnv builds the hook ABI environment for an operation.
func (d *Deps) hookEnv(
	inst domain.Installation,
	rel domain.Release,
	previous domain.Version,
	opID string,
	opType domain.OperationType,
	phase ports.HookPhase,
	dryRun bool,
) ports.HookEnv {
	return ports.HookEnv{
		Product:         inst.Product,
		Namespace:       rel.Name(),
		InstallationID:  inst.ID,
		OperationID:     opID,
		OperationType:   opType,
		Phase:           phase,
		ReleaseVersion:  rel.Version(),
		ReleaseDir:      rel.Root,
		PreviousVersion: previous,
		Domains:         inst.Domains,
		URL:             inst.PublicURL(),
		DataDir:         d.Paths.DataDir(),
		BackupDir:       d.Paths.BackupsDir(),
		SecretsDir:      d.Paths.SecretsRenderDir(),
		ConfigFile:      d.Paths.ApplicationFile(),
		DryRun:          dryRun,
		LogLevel:        "info",
		Platform:        d.host().Platform,
		Architecture:    d.host().Architecture,
		Runtime:         inst.RuntimeName(),
		// Best effort: a hook environment is built on paths that do
		// not fail, and a parameter that cannot resolve is already
		// refused by the steps that matter -- render, apply, health.
		// Failing here would turn a bad parameter into a crash in the
		// middle of building a log line.
		Parameters: d.parametersOrEmpty(rel, inst),
		Extra:      d.runtimeHookVars(rel, inst),
	}
}

// runtimeHookVars asks the runtime what it adds to the hook ABI.
//
// `<PRODUCT>_COMPOSE_PROJECT` comes from here now rather than from a field on
// HookEnv. The variable is unchanged for a Compose installation; what changed
// is that a runtime with no project supplies nothing instead of the core ABI
// promising a value it cannot mean (RFC 0023 §2.2).
//
// Best effort, like the parameters beside it: a hook environment is built for a
// log line as often as for an execution, and a release whose files cannot be
// resolved is already refused by the steps that matter. Returning nothing here
// costs a variable; failing would cost the diagnostic that says why.
func (d *Deps) runtimeHookVars(rel domain.Release, inst domain.Installation) map[string]string {
	supplier, ok := d.Runtime.(ports.HookVarSupplier)
	if !ok {
		return nil
	}
	cfg, err := d.runtimeConfig(rel, inst, nil)
	if err != nil {
		return nil
	}
	supplied := supplier.HookVars(cfg)
	if len(supplied) == 0 {
		return nil
	}
	// Namespaced here, because the namespace is the manager's. An adapter
	// that built `DEMO_COMPOSE_PROJECT` itself would be a second
	// implementation of HookEnv.Var, and the two would drift the first time
	// a product name needed a character escaped.
	named := make(map[string]string, len(supplied))
	for suffix, value := range supplied {
		named[envName(rel.Name(), suffix)] = value
	}
	return named
}

// parametersOrEmpty resolves parameters, returning nothing on failure.
func (d *Deps) parametersOrEmpty(rel domain.Release, inst domain.Installation) map[string]string {
	params, err := d.parameters(rel, inst)
	if err != nil {
		return nil
	}
	return params
}

// saveInstallation records operator intent in both places it lives.
//
// installation.yaml is the operator-facing report and the JSON state file is
// what the manager reads. One writer, because two of them is how the file an
// operator looks at stops matching the deployment they are looking at.
func (d *Deps) saveInstallation(ctx context.Context, inst domain.Installation) error {
	data, err := yaml.Marshal(inst)
	if err != nil {
		return domain.Internal(err, "cannot serialise the installation")
	}

	// The header says what the file is. It used to claim edits took
	// effect, which was never true: nothing reads it back. `config` is the
	// editor, and `doctor` reports when the two disagree.
	const header = "# Managed by morzer. This file is a report, not a control:\n" +
		"# the manager reads its own state, so editing this changes nothing.\n" +
		"# Change parameters with `morzer config set name=value`.\n"

	// State first, report second, and the order is the point.
	//
	// Both writes can fail, and `doctor` reads the report back and reports the
	// two disagreeing either way -- so what the order decides is not whether a
	// disagreement is noticed but which of the two files is the wrong one.
	//
	// Report first let it run *ahead* of state: a refused state write left an
	// installation.yaml describing a change the manager never recorded, and
	// `hookbackup` copies that file into backups, so the fiction outlived the
	// failure. State first can only leave the report *behind* -- stale, still
	// describing the installation as it actually stands, and reproduced by the
	// next successful save.
	if err := d.State.SaveInstallation(ctx, inst); err != nil {
		return err
	}

	// A report that cannot be written is a warning, not a failed operation.
	//
	// The record is committed by the line above, and callers guard on it:
	// `persistRuntimeBaseline` returns early once RuntimeOptions is set, so
	// writing the record first puts that guard *in front of* the step that can
	// still fail. Returning an error here would tell an operator the operation
	// did not happen -- it did -- and invite a re-run that the guard turns into
	// a no-op, leaving the report missing with nothing left to say so.
	//
	// So the operation stands, the gap is named, and the remedy is named with
	// it. `doctor` reports the same disagreement on every subsequent run.
	if err := atomicfs.WriteFile(d.Paths.InstallationFile(),
		append([]byte(header), data...), 0o640); err != nil {
		d.warnReportNotWritten(ctx, err)
	}
	return nil
}

// warnReportNotWritten reports a committed record whose report did not land.
//
// Both channels, because they answer different questions: the log is what an
// operator reads afterwards while working out how the file went missing, and
// the bus is what puts it in front of them during the run that caused it.
func (d *Deps) warnReportNotWritten(ctx context.Context, cause error) {
	logging.FromContext(ctx).Warn("installation report not written",
		"path", d.Paths.InstallationFile(), "error", cause)
	if d.Bus == nil {
		return
	}
	d.Bus.Publish(events.Message(events.LevelWarn,
		"the installation is recorded, but %s could not be written (%v); "+
			"run `morzer init --repair` to rewrite it from the recorded state",
		d.Paths.InstallationFile(), cause))
}

// parameters resolves the release's declarations against the operator's
// choices.
//
// One resolution point, because every consumer -- Compose, the templates, the
// hooks, the port preflight, the health probes -- must see the same values.
// Resolving twice is how the published port and the probed port drift apart,
// which is the defect this closes.
func (d *Deps) parameters(rel domain.Release, inst domain.Installation) (domain.Parameters, error) {
	return domain.ResolveParameters(rel.Manifest.Parameters, inst.Parameters)
}

// drivesRuntime reports whether the wired adapter is the runtime an
// installation is fixed to, and which runtimes this manager drives when it is
// not.
//
// Two values compared, neither of which this layer has to recognise: one comes
// out of installation state, the other out of the adapter (decision 7). One
// implementation, because the comparison is now asked in three places -- every
// operation, `doctor`, and `installation import` -- and three spellings of it
// is how one of them comes to disagree.
//
// No runtime wired is not a mismatch. A Deps without one cannot contradict
// anything, and the paths that need a runtime fail on their own terms; deciding
// here that they cannot proceed would make `installation import` refuse on a
// machine that has yet to be given an adapter.
func (d *Deps) drivesRuntime(inst domain.Installation) (drives string, ok bool) {
	if d.Runtime == nil {
		return "", true
	}
	if inst.RuntimeName() == d.Runtime.Name() {
		return d.Runtime.Name(), true
	}
	return d.runtimeNames(), false
}

// EveryRuntime lists the runtimes this manager can drive on this host, the
// default first.
func (d *Deps) EveryRuntime() []ports.Runtime {
	if len(d.Runtimes) > 0 {
		return d.Runtimes
	}
	if d.Runtime != nil {
		return []ports.Runtime{d.Runtime}
	}
	return nil
}

// runtimeNamed is the adapter that drives the named runtime here, or nil.
// Compared by the adapters' own names, never by one spelled here (decision 7).
func (d *Deps) runtimeNamed(name string) ports.Runtime {
	for _, r := range d.EveryRuntime() {
		if r.Name() == name {
			return r
		}
	}
	return nil
}

// runtimeNames joins the names of the runtimes this manager drives, for a
// message about one it does not.
func (d *Deps) runtimeNames() string {
	var names []string
	for _, r := range d.EveryRuntime() {
		names = append(names, r.Name())
	}
	return strings.Join(names, " and ")
}

// selectRuntimeFor points Runtime at the adapter for inst's runtime. With no
// adapter for it Runtime is left as it was, and drivesRuntime reports the
// mismatch where the operation refuses.
func (d *Deps) selectRuntimeFor(inst domain.Installation) {
	if r := d.runtimeNamed(inst.RuntimeName()); r != nil {
		d.Runtime = r
	}
}

// SelectRuntime points Runtime at the runtime the installation this command
// is on records, which is how the composition root picks between its adapters
// (RFC 0023 G5). Without a readable installation the default stays: there is
// nothing to be fixed to yet, and a state that will not load is reported by
// whatever reads it next, not here.
func (d *Deps) SelectRuntime(ctx context.Context) {
	if d.State == nil {
		return
	}
	if ok, err := d.State.InstallationExists(ctx); err != nil || !ok {
		return
	}
	inst, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return
	}
	d.selectRuntimeFor(inst)
}

// useRuntime fixes Runtime to the named runtime for an installation being
// created, and refuses one this host has no adapter for: refused here, before
// anything is written, rather than by the first operation after it.
func (d *Deps) useRuntime(name string) error {
	if err := d.canDrive(name); err != nil || name == "" {
		return err
	}
	d.Runtime = d.runtimeNamed(name)
	return nil
}

// canDrive refuses a runtime this host has no adapter for. Nothing named is
// the legacy runtime, and a Deps with no runtime wired refuses nothing, as
// drivesRuntime does not.
func (d *Deps) canDrive(name string) error {
	if name == "" || len(d.EveryRuntime()) == 0 || d.runtimeNamed(name) != nil {
		return nil
	}
	return domain.ValidationError(nil,
		"this manager cannot drive the %s runtime on this host; it drives %s",
		name, d.runtimeNames())
}

// runtimeBaseline resolves what this installation is running under: the options
// it recorded, or -- for one created before schema 10, which recorded none --
// the ones the release it is currently running declares.
//
// Derived and persisted separately, and the split is the point. Three findings
// came out of doing both at once. A plan must not write, so a dry run that
// skipped the write also skipped the baseline and then accepted a target it
// would refuse for real. The write happened before the deployment lock, so it
// could clobber a concurrent `config set`. And a release that could not be
// resolved silently produced *no* baseline, which reads as "created before
// schema 10" and waves the change through -- on the update path, which is how a
// rename actually arrives.
//
// So this answers the question and nothing else. `running` is the release the
// deployment is on, never the one being introduced: adopting from a candidate
// would record the change as the baseline and refuse nothing.
func runtimeBaseline(inst domain.Installation, running domain.Release) map[string]string {
	if inst.RuntimeOptions != nil {
		return inst.RuntimeOptions
	}
	declared := running.Manifest.DeclaredRuntimes()

	baseline := map[string]string{}
	for key, value := range declared[inst.RuntimeName()].Options {
		baseline[key] = value
	}
	return baseline
}

// persistRuntimeBaseline writes a derived baseline into installation state.
//
// Called under the deployment lock and nowhere else, because it is a
// read-modify-write of a record other operations also write: `config set` and
// `init --repair` change fields this one does not, and a save built on a copy
// read minutes earlier would put them back as they were.
//
// Re-reads under the lock and writes only when the field is still absent, so
// two operations racing to adopt the same installation agree rather than
// overwrite. Never called on a dry run: a plan that writes is not a plan.
//
// It is also where options recorded for a runtime that takes none are cleared,
// once, with a warning naming them (RFC 0023 decision 16). An installation made
// at 0.25.0 or before recorded whatever its release declared, and a runtime
// that refuses every option could otherwise reach no release: one keeping them
// fails Validate, one dropping them fails the comparison. Cleared to an empty
// map, never nil, which would read as a record from before schema 10.
func (d *Deps) persistRuntimeBaseline(ctx context.Context, baseline map[string]string) error {
	inst, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return err
	}
	if d.takesNoOptions() && len(inst.RuntimeOptions) > 0 {
		cleared := slices.Sorted(maps.Keys(inst.RuntimeOptions))
		inst.RuntimeOptions = map[string]string{}
		if err := d.saveInstallation(ctx, inst); err != nil {
			return err
		}
		d.warnf("cleared the runtime options recorded for %s, which takes none: %s",
			inst.RuntimeName(), strings.Join(cleared, ", "))
		return nil
	}
	if inst.RuntimeOptions != nil {
		return nil
	}
	if d.takesNoOptions() {
		// What the running release declared for it is no baseline either.
		baseline = map[string]string{}
	}
	inst.RuntimeOptions = baseline
	return d.saveInstallation(ctx, inst)
}

// takesNoOptions reports whether the wired runtime reads no options
// (ports.OptionlessRuntime).
func (d *Deps) takesNoOptions() bool {
	_, ok := d.Runtime.(ports.OptionlessRuntime)
	return ok
}

// refuseRuntimeOptionChange is checkRuntimeOptions asked about a whole release,
// before an operation begins.
//
// The same comparison runs inside runtimeConfig, which is what makes it
// unbypassable -- every path that touches the runtime goes through it. This one
// exists because a precondition discovered *inside* a step is reported as a
// step failure: the engine compensates, the operation exits 11 ("back where it
// started"), and the exit code and remedy that say what is actually wrong are
// buried in a record. Asked here, it is a refusal with nothing started.
func (d *Deps) refuseRuntimeOptionChange(inst domain.Installation, rel domain.Release) error {
	declared := rel.Manifest.DeclaredRuntimes()
	return d.checkRuntimeOptions(inst, declared[inst.RuntimeName()].Options)
}

// refuseProfilesOffPlatform refuses to start or re-create a release or a
// selection this platform does not run (RFC 0055 decisions 2 and 3). runtimeConfig checks none, so
// that what runs can be read, stopped and replaced; this is the check for the
// paths that start services, whether or not they render configuration first.
// Compensation and restore put back what ran, and do not ask it.
func (d *Deps) refuseProfilesOffPlatform(inst domain.Installation, rel domain.Release, profiles []string) error {
	if err := rel.PlatformRefusal(d.platform()); err != nil {
		return err
	}
	if err := rel.Manifest.RuntimeRefusal(inst.RuntimeName(), d.platform()); err != nil {
		return err
	}
	if len(profiles) == 0 {
		profiles = inst.Profiles
	}
	selection, err := rel.Selection(inst.RuntimeName(), profiles, d.platform())
	if err != nil {
		return err
	}
	return d.refuseUnrunnableBootSteps(rel, selection)
}

// refuseUndeclaredProfile refuses, before an operation begins, a release that
// does not declare the installation's profile or the one `--profile` asks for.
// Inside a step it would fail the render, after a backup and a staging.
//
// The stored profile whatever the flag says (#286): a run under an override
// leaves the next plain `apply`, the boot unit's included, rendering the stored
// one against a release with no profile of that name.
//
// A recorded selection the release declares and will not run together is
// refused the same way (RFC 0053 decision 10), with no fallback, so a topology
// never changes as a side effect of an update: RFC 0042 decision 17 applied to
// a set. So is a recorded profile the release does not run on platform (RFC
// 0055 decision 3).
func refuseUndeclaredProfile(inst domain.Installation, rel domain.Release, override []string, platform string) error {
	decl, ok := rel.Manifest.DeclaredRuntimes()[inst.RuntimeName()]
	if !ok {
		return nil // runtimeConfig refuses an undeclared runtime with its own error
	}
	declares := "it declares none"
	if names := slices.Sorted(maps.Keys(decl.Profiles)); len(names) > 0 {
		declares = "it declares " + strings.Join(names, ", ")
	}
	for _, name := range inst.Profiles {
		if _, ok := decl.Profiles[name]; !ok {
			return domain.IncompatibleError(nil,
				"release %s does not declare the profile %q this installation uses", rel.Version(), name).
				WithHint("%s. Change the installation's first, with `morzer config set installation.profile=<name>` "+
					"to one both releases declare, or `morzer config unset installation.profile` for the base files",
					declares)
		}
	}
	for _, name := range inst.Profiles {
		if runs, only := decl.ProfileRunsOn(name, platform); !runs {
			return domain.IncompatibleError(nil,
				"release %s does not run the profile %q this installation uses on %s", rel.Version(), name, platform).
				WithHint("it runs it on %s only. Change the installation's first, with `morzer config set "+
					"installation.profile=<names>` to a selection without it, or `morzer config unset "+
					"installation.profile` for the base files", domain.JoinPlatforms(only))
		}
	}
	if _, err := decl.Selection(inst.Profiles, platform); err != nil {
		together := "it runs one of them at a time"
		if len(decl.Combinable) > 0 {
			together = "of those, only " + strings.Join(decl.Combinable, ", ") + " run beside one other"
		}
		return domain.IncompatibleError(nil,
			"release %s does not let %s run together", rel.Version(), domain.JoinAnd(inst.Profiles)).
			WithHint("%s, and %s. Change the installation's first, with `morzer config set "+
				"installation.profile=<names>` to a selection both releases accept, or `morzer config unset "+
				"installation.profile` for the base files", declares, together)
	}
	for _, name := range override {
		if _, ok := decl.Profiles[name]; name != "" && !ok {
			return domain.IncompatibleError(nil,
				"release %s does not declare the profile %q", rel.Version(), name).
				WithHint("%s", declares)
		}
	}
	_, err := rel.Selection(inst.RuntimeName(), override, platform)
	return err
}

// warnOneRunProfile says that a `--profile` other than the installation's lasts
// this run (#286). Never persisted: rehearsing a topology once is what the flag
// is for.
func (d *Deps) warnOneRunProfile(inst domain.Installation, override []string) {
	if len(override) == 0 || sameProfiles(override, inst.Profiles) {
		return
	}
	setting := strings.Join(override, ",")
	d.warnf("--profile %s is for this run only: the installation keeps %s, which the next "+
		"`morzer apply` renders. `morzer config set installation.profile=%s` keeps it",
		setting, profileName(inst.Profiles), setting)
}

// profileName names a selection in a sentence, the empty one included.
func profileName(profiles []string) string {
	switch len(profiles) {
	case 0:
		return "the base files"
	case 1:
		return "the profile " + profiles[0]
	}
	return "the profiles " + domain.JoinAnd(profiles)
}

// sameProfiles compares two selections as sets: the release decides the
// order, so a reordering is no change (RFC 0053 decision 3).
func sameProfiles(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// resolveRuntimeOptions returns options as the runtime will actually read them.
//
// The adapter's answer when it has one, and the map unchanged when it does not.
// Declining is a supported answer (ports.OptionResolver): a runtime with no
// defaults to fill in leaves the comparison exactly where it was before this
// existed, which over-refuses rather than under-refuses.
//
// Both sides of the comparison go through here, and that is the whole trick.
// The recorded baseline stays as the vendor declared it -- no schema change, no
// migration, and `installation describe` keeps publishing what was written --
// while the values actually compared are the ones the runtime will use.
// The map handed to the adapter is a copy. ports.OptionResolver forbids writing
// into it, but one of the maps passed here is the installation's own recorded
// baseline and persistRuntimeBaseline writes that map back -- so a resolver that
// broke the rule would not corrupt a comparison, it would declare a default onto
// disk from a check that only asked a question. Copying costs a map per call and
// removes the whole class.
func (d *Deps) resolveRuntimeOptions(inst domain.Installation, options map[string]string) map[string]string {
	resolver, ok := d.Runtime.(ports.OptionResolver)
	if !ok {
		return options
	}
	return resolver.ResolveOptions(ports.RuntimeConfig{
		Product: inst.Product,
		Options: maps.Clone(options),
	})
}

// checkRuntimeOptions refuses a release that would change what the runtime was
// told when this installation was created.
//
// The options name durable things. Under Compose, `project` is the prefix on
// every volume, network and container — measured: `--project-name alpha`
// resolves a volume named `alpha_data`, and `beta` resolves `beta_data`. So a
// release that changes one does not reconfigure a deployment, it points it at
// storage nothing has ever written to, brings the product up empty, and leaves
// the real data on the disk with nothing referring to it. Nothing else in this
// manager would notice: the backup that runs afterwards captures the new empty
// volumes, and `doctor` reports them covered.
//
// Every option is treated as durable, because the manager cannot tell which are
// — only the adapter knows what any of them mean, and asking it "is this one
// dangerous" would be a second question with a second wrong answer available.
// Refusing a harmless change costs a message; permitting a harmful one costs
// the data.
//
// A nil record means the installation predates schema 10, and there is nothing
// to compare against: those adopt on the next operation that knows both halves
// rather than being refused for a baseline nobody wrote down.
//
// Both maps are resolved through the adapter before they meet, so what is
// compared is what the runtime will read rather than what the vendor typed. A
// release that writes out a value already in force -- `project: demo` on a
// deployment whose product is `demo` -- changes nothing and is applied; the
// same key with a different value is the rename this exists to stop.
func (d *Deps) checkRuntimeOptions(inst domain.Installation, declared map[string]string) error {
	if inst.RuntimeOptions == nil {
		return nil
	}

	// A runtime that takes none never had any to keep, whatever was recorded
	// before persistRuntimeBaseline cleared it (decision 16). Anything the
	// release declares is still a change here, and refused by Validate.
	recorded := inst.RuntimeOptions
	if d.takesNoOptions() {
		recorded = map[string]string{}
	}
	was := d.resolveRuntimeOptions(inst, recorded)
	now := d.resolveRuntimeOptions(inst, declared)

	changed := make([]string, 0, len(now)+len(was))
	for key, before := range was {
		if after, ok := now[key]; !ok || after != before {
			changed = append(changed, key)
		}
	}
	for key := range now {
		if _, ok := was[key]; !ok {
			changed = append(changed, key)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	sort.Strings(changed)

	return domain.IncompatibleError(nil,
		"this release changes runtime options this installation was created with: %s",
		strings.Join(changed, ", ")).
		WithHint("these name what the runtime creates -- under compose the project is the " +
			"prefix on every volume -- so applying this would deploy against storage " +
			"that does not exist yet and leave the current data unreferenced. Either " +
			"the release restores the values, or take a backup, `init` a fresh " +
			"installation and `restore` into it")
}

// runtimeConfig builds the runtime configuration for a release and a selection
// of profiles, none meaning the installation's.
// selection is the profiles an installation runs with, in layering order:
// those given for one run, or else its own. The configuration templates and the
// manifest's both read it (RFC 0059 decision 6).
func (d *Deps) selection(rel domain.Release, inst domain.Installation, profiles []string) ([]string, error) {
	if len(profiles) == 0 {
		profiles = inst.Profiles
	}
	return rel.Selection(inst.RuntimeName(), profiles, d.platform())
}

// readSelection is selection without the platform check, for reading what an
// installation runs: its health URLs and its port claims follow what is
// deployed, whatever this platform would refuse to deploy, as runtimeConfig
// reads it (RFC 0055 decision 3).
func (d *Deps) readSelection(rel domain.Release, inst domain.Installation, profiles []string) ([]string, error) {
	if len(profiles) == 0 {
		profiles = inst.Profiles
	}
	return rel.Selection(inst.RuntimeName(), profiles, "")
}

// refuseUndrivenRuntime refuses an installation whose runtime this manager
// cannot drive (decision 5), never quietly driving it with the adapter that
// happens to be wired. Without this the recorded runtime is a label -- `init`
// would store "quadlet", every later operation would hand `.container` files
// to Compose, and the deployment would fail somewhere far away from the
// sentence explaining why.
func (d *Deps) refuseUndrivenRuntime(inst domain.Installation) error {
	if have, ok := d.drivesRuntime(inst); !ok {
		return domain.InstallationError(nil,
			"this installation runs on the %s runtime and this manager is configured for %s",
			inst.RuntimeName(), have).
			WithHint("the runtime is fixed when an installation is created and does not " +
				"transition; a manager built for a different runtime cannot operate it")
	}
	return nil
}

func (d *Deps) runtimeConfig(rel domain.Release, inst domain.Installation, profiles []string) (ports.RuntimeConfig, error) {
	if len(profiles) == 0 {
		profiles = inst.Profiles
	}

	if err := d.refuseUndrivenRuntime(inst); err != nil {
		return ports.RuntimeConfig{}, err
	}

	// In layering order, which is what `<PRODUCT>_PROFILE` joins. Checked
	// against no platform: reading, stopping and removing what runs has to
	// work whatever the selection is, and replacing a selection this platform
	// does not run reads the old one through here. Deploying one is refused
	// where the configuration is rendered (templateData), and at update,
	// rollback, init and config set (RFC 0055 decision 3). The files are
	// this host's: one restricted to another platform never made a service
	// here, so stopping and removing need nothing from it (RFC 0080 decision
	// 10).
	profiles, err := rel.Selection(inst.RuntimeName(), profiles, "")
	if err != nil {
		return ports.RuntimeConfig{}, err
	}
	files, err := rel.RuntimeFilePaths(inst.RuntimeName(), profiles, d.platform())
	if err != nil {
		return ports.RuntimeConfig{}, err
	}

	// The variables Compose files may interpolate. The names are declared in
	// ports.ComposeVars, which is the published contract and what
	// `just docs-check` gates; a test asserts this builder produces exactly
	// that set.
	//
	// Secrets are absent by design: they reach containers as files under
	// /run, never as environment, so that `docker inspect` cannot print
	// them.
	values := map[string]string{
		"DATA_DIR":    d.Paths.DataDir(),
		"SECRETS_DIR": d.Paths.SecretsRenderDir(),
		"CONFIG_FILE": d.Paths.ApplicationFile(),
		"RELEASE_DIR": rel.Root,
		"VERSION":     rel.Version().String(),
		"PROFILE":     strings.Join(profiles, ","),
		// The host's, and not the runtime, which a file read by one runtime
		// always knows (RFC 0080 decision 3).
		"PLATFORM":     d.host().Platform,
		"ARCHITECTURE": d.host().Architecture,
	}
	if len(inst.Domains) > 0 {
		values["DOMAIN"] = inst.Domains[0]
	}

	env := make(map[string]string, len(values))
	for suffix, value := range values {
		env[envName(rel.Name(), suffix)] = value
	}

	// Every declared parameter, as <PRODUCT>_PARAM_<NAME>, defaulted when
	// the operator has not set it.
	//
	// PARAM_ rather than a flat <PRODUCT>_<NAME>: the flat form lets a
	// parameter named `data_dir` shadow <PRODUCT>_DATA_DIR and take the
	// deployment's storage with it.
	params, err := d.parameters(rel, inst)
	if err != nil {
		return ports.RuntimeConfig{}, err
	}
	for name, value := range params {
		env[envName(rel.Name(), "PARAM_"+parameterVarName(name))] = value
	}

	// Every image the manifest declares, as <PRODUCT>_IMAGE_<NAME>.
	//
	// This is what connects the two halves of a release: the manifest says
	// which images, pinned by digest, and the Compose file says which
	// services. Without it a Compose file's `${DEMO_IMAGE_APP:-...}` falls
	// back to whatever default it carries, and the manifest's pinning -- the
	// rule that makes a release immutable and rollback meaningful -- decides
	// nothing at all.
	// The reference the *daemon* can resolve, which for an image travelling
	// in the bundle is not the one the manifest pins. Nothing can make a
	// local store answer to a digest reference for a repository it never
	// pulled from -- measured, and recorded as RFC 0011 decision 19 -- so a
	// bundled image is deployed under the alias ingest leaves behind.
	//
	// `ref` remains the identity: it is what the signature covers, what
	// `release show` reports, and what the alias is derived from. This is
	// the one place the two part company, because this is the only place
	// the value is handed to something that has to look it up.
	images := make(map[string]string, len(rel.Manifest.Images))
	for name, spec := range rel.Manifest.Images {
		env[envName(rel.Name(), "IMAGE_"+imageVarName(name))] = spec.RuntimeRef()
		images[name] = spec.Ref
	}

	// Every service that takes a secret as a variable, as
	// <PRODUCT>_ENV_FILE_<SERVICE>: the path of its env file, which the
	// Compose file names as its env_file (RFC 0064 decision 1). The path
	// only; the values are in the file.
	schema, err := release.LoadSecretSchema(rel)
	if err != nil {
		return ports.RuntimeConfig{}, err
	}
	var envFiles map[string]string
	var envVariables map[string][]string
	for service, decls := range schema.EnvByService() {
		if envFiles == nil {
			envFiles, envVariables = map[string]string{}, map[string][]string{}
		}
		path, err := d.Paths.EnvFile(service)
		if err != nil {
			return ports.RuntimeConfig{}, err
		}
		envFiles[service] = path
		env[EnvFileVariable(rel.Name(), service)] = path
		for _, decl := range decls {
			envVariables[service] = append(envVariables[service], decl.Env)
		}
	}

	readers, allRead := schema.Readers()

	declared := rel.Manifest.DeclaredRuntimes()

	if err := d.checkRuntimeOptions(inst, declared[inst.RuntimeName()].Options); err != nil {
		return ports.RuntimeConfig{}, err
	}

	return ports.RuntimeConfig{
		// The product this deployment is, and the settings the vendor
		// declared for this runtime -- carried, never read. What the
		// adapter names things is its own decision from these two.
		Product:    inst.Product,
		Options:    declared[inst.RuntimeName()].Options,
		Files:      files,
		WorkingDir: rel.Root,
		Env:        env,
		EnvFiles:   envFiles,

		EnvFileVariables: envVariables,
		SecretReaders:    readers,
		AllReadSecrets:   allRead,
		Images:           images,
	}, nil
}

// ReleaseVariables are the variables a release's manifest adds to what its
// runtime files may interpolate: one per image and one per parameter, named as
// the configuration above names them, so `release verify` and a deployment
// cannot disagree about what a file may use.
func ReleaseVariables(product string, m domain.Manifest) map[string]bool {
	out := make(map[string]bool, len(m.Images)+len(m.Parameters))
	for name := range m.Images {
		out[envName(product, "IMAGE_"+imageVarName(name))] = true
	}
	for name := range m.Parameters {
		out[envName(product, "PARAM_"+parameterVarName(name))] = true
	}
	return out
}

// EnvFileVariable is the Compose variable that names service's env file,
// <PRODUCT>_ENV_FILE_<SERVICE> (RFC 0064 decision 11).
func EnvFileVariable(release, service string) string {
	return envName(release, "ENV_FILE_"+imageVarName(service))
}

// envName builds a variable name under a release's namespace, matching the
// hook ABI. The release's metadata.name, never the installation's: a release's
// files read the names their author wrote (#298).
func envName(release, key string) string {
	return ports.HookEnv{Namespace: release}.Var(key)
}

// parameterVarName turns a parameter name into its variable suffix. Names are
// already constrained to lowercase, digits and underscores, so this is only an
// upcase -- but going through a named function keeps the mapping in one place
// alongside imageVarName.
func parameterVarName(name string) string { return strings.ToUpper(name) }

// imageVarName turns a manifest image key into the variable suffix a Compose
// file interpolates: `app` becomes APP, `web-ui` becomes WEB_UI.
func imageVarName(name string) string {
	upper := strings.ToUpper(name)
	upper = strings.ReplaceAll(upper, "-", "_")
	return strings.ReplaceAll(upper, ".", "_")
}

// templateData assembles the documented render context.
func (d *Deps) templateData(
	inst domain.Installation,
	rel domain.Release,
	profiles []string,
	schema domain.SecretSchema,
) (ports.TemplateData, error) {
	// Secret *references*: a name to the path of its rendered file. The
	// values never enter the render context, so a configuration file
	// cannot accidentally embed one.
	secretPaths := make(map[string]string, len(schema.Secrets))
	for _, decl := range schema.Secrets {
		secretPaths[decl.Name] = d.Paths.SecretsRenderDir() + "/" + decl.FileName()
	}

	profiles, err := d.selection(rel, inst, profiles)
	if err != nil {
		return ports.TemplateData{}, err
	}

	params, err := d.parameters(rel, inst)
	if err != nil {
		return ports.TemplateData{}, err
	}

	return ports.TemplateData{
		Installation: inst,
		Release: ports.ReleaseInfo{
			Name:    rel.Name(),
			Version: rel.Version(),
			Digest:  rel.Digest,
			Root:    rel.Root,
			Vendor:  rel.Manifest.Metadata.Vendor,
		},
		Profiles: profiles,
		Paths: ports.PathInfo{
			Etc:       d.Paths.EtcDir,
			Var:       d.Paths.VarDir,
			Run:       d.Paths.RunDir,
			Opt:       d.Paths.OptDir,
			Data:      d.Paths.DataDir(),
			Backups:   d.Paths.BackupsDir(),
			Secrets:   d.Paths.SecretsRenderDir(),
			Generated: d.Paths.GeneratedDir(),
		},
		Secrets:    secretPaths,
		Domains:    inst.Domains,
		Parameters: params,
		Host:       d.host(),
	}, nil
}

// RuntimeConfigFor exposes runtime configuration assembly to the CLI layer,
// which needs it for the few commands that touch the runtime directly --
// restarting the services that depend on a rotated secret, above all.
func (d *Deps) RuntimeConfigFor(rel domain.Release, inst domain.Installation) (ports.RuntimeConfig, error) {
	return d.runtimeConfig(rel, inst, nil)
}

// ResolveBackup exposes backup selection to the CLI layer.
func (d *Deps) ResolveBackup(ctx context.Context, id string) (ports.BackupRef, error) {
	return d.resolveBackupRef(ctx, id)
}

// Result is what an operation returns to the CLI layer.
type Result struct {
	Record domain.OperationRecord `json:"operation"`

	// Summary is a one-line human outcome.
	Summary string `json:"summary,omitempty"`

	// Data is operation-specific payload for --json.
	Data any `json:"data,omitempty"`

	// Facts is the facts run that followed, when this machine makes facts.
	Facts *FactsRun `json:"facts,omitempty"`
}

// describe builds the operation title shown in the live view.
func describe(opType domain.OperationType, from, to domain.Version) string {
	switch {
	case !from.IsZero() && !to.IsZero() && !from.Equal(to):
		return fmt.Sprintf("%s %s → %s", opType, from, to)
	case !to.IsZero():
		return fmt.Sprintf("%s %s", opType, to)
	default:
		return string(opType)
	}
}

// OperationFilterAll returns a filter matching every journal record. It exists
// so callers outside this package can read the journal without importing
// ports for one zero value.
func OperationFilterAll() ports.Filter { return ports.Filter{} }

// installedVersions lists the releases present in the release store, newest
// first.
//
// A directory whose manifest will not load is skipped rather than reported: the
// store accumulates half-fetched directories, and a stray one must not make
// `--to` unusable.
func (d *Deps) installedVersions() []domain.Version {
	entries, err := os.ReadDir(d.Paths.ReleasesDir())
	if err != nil {
		return nil
	}

	var out []domain.Version
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		rel, err := release.Load(filepath.Join(d.Paths.ReleasesDir(), e.Name()))
		if err != nil {
			continue
		}
		out = append(out, rel.Version())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].GreaterThan(out[j]) })
	return out
}

// resolveInstalled loads a release from the store by version, naming what is
// available when it is not there.
func (d *Deps) resolveInstalled(version string) (domain.Release, error) {
	parsed, err := domain.ParseVersion(version)
	if err != nil {
		return domain.Release{}, err
	}

	rel, loadErr := release.Load(d.Paths.ReleaseDir(parsed.String()))
	if loadErr == nil {
		return rel, nil
	}

	available := d.installedVersions()
	labels := make([]string, 0, len(available))
	for _, v := range available {
		labels = append(labels, v.String())
	}
	hint := "run `morzer release list` to see what is installed"
	if len(labels) > 0 {
		hint = "installed releases: " + strings.Join(labels, ", ")
	}

	return domain.Release{}, domain.ValidationError(domain.ErrReleaseNotFound,
		"release %s is not in the release store", parsed).WithHint("%s", hint)
}

// recordedSourceRef returns the source ref already stored for a release root.
//
// Checks both pointers because the release being recorded may be either: a
// re-converge records the current one again, and a rollback records the
// previous one. Absent is not an error -- a release installed from a path, or
// before this was recorded, simply has none.
func (d *Deps) recordedSourceRef(ctx context.Context, root string) string {
	if rec, err := d.State.CurrentRelease(ctx); err == nil && rec.Root == root {
		return rec.SourceRef
	}
	if rec, err := d.State.PreviousRelease(ctx); err == nil && rec.Root == root {
		return rec.SourceRef
	}
	return ""
}
