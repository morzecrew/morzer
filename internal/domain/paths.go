package domain

import (
	"path/filepath"
	"regexp"
	"strings"
)

// productNamePattern constrains what may appear in a filesystem path derived
// from a manifest. The manifest is release-supplied input, and its name lands
// in /etc, /var/lib and /run -- so it is validated as a path component, not
// merely as a string.
//
// The name must also start with a letter, because it is not only a path
// component: uppercased, it is the environment-variable namespace every hook
// and every Compose interpolation reads (ports.HookEnv.Prefix). A product
// called "3cx" would produce ${3CX_PARAM_...}, which no POSIX shell and no
// Compose file can reference -- every parameter would silently resolve to its
// `:-` fallback, which is a working deployment configured with none of the
// operator's values.
var productNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// ValidateProductName rejects names that would escape or collide with the
// directories the manager owns, or that cannot be an environment-variable
// prefix.
func ValidateProductName(name string) error {
	if !productNamePattern.MatchString(name) {
		return ValidationError(nil, "invalid product name %q", name).
			WithHint("names are lowercase alphanumeric with dashes, 1-63 characters, " +
				"starting with a letter -- the name is also the environment-variable " +
				"prefix hooks read, and a variable cannot start with a digit")
	}
	return nil
}

// Paths is the on-disk layout for one product. Every directory the manager
// touches is derived here, so relocating the layout (for tests, for a
// rootless install) is a single constructor call rather than a grep.
type Paths struct {
	Product string

	// EtcDir holds machine-specific configuration and the encrypted secret
	// state. Persistent, backed up, operator-editable.
	EtcDir string

	// VarDir holds persistent runtime state: application data, backups, and
	// the manager's own journal.
	VarDir string

	// RunDir is ephemeral and expected to be tmpfs. Cleared on reboot;
	// decrypted secrets live here and nowhere else. On a Mac it is
	// /var/run/<product>, on a disk (RFC 0055 decision 16).
	RunDir string

	// OptDir holds unpacked releases and the current/previous symlinks.
	OptDir string
}

// DefaultPaths returns the production layout for a product: the layout under
// the machine's root, which is "" on Linux and a Mac, and
// `%ProgramData%\morzer` on Windows (RFC 0079 decision 1).
func DefaultPaths(product string) Paths { return PathsUnder(machineRoot, product) }

// PathsUnder returns the same layout rooted at an arbitrary prefix. This is
// what makes every operation testable without root: the tests run the real
// code against a temp directory, not against a mock filesystem.
func PathsUnder(root, product string) Paths {
	return Paths{
		Product: product,
		EtcDir:  filepath.Join(root, "/etc", product),
		VarDir:  filepath.Join(root, "/var/lib", product),
		RunDir:  filepath.Join(root, runRoot, product),
		OptDir:  filepath.Join(root, "/opt", product),
	}
}

// SystemLayout reports whether p is the machine's own layout, the one
// DefaultPaths gives, rather than a tree under --root. Its Root is the
// machine's root: "" on Linux and a Mac, and `%ProgramData%\morzer` on
// Windows, whose layout lives under a root like any tree does.
func (p Paths) SystemLayout() bool { return sameRoot(p.Root(), machineRoot) }

// MachineRoot is the root DefaultPaths puts every installation under: "" on
// Linux and a Mac, and `%ProgramData%\morzer` on Windows.
func MachineRoot() string { return machineRoot }

// UserTree is the user layout's root under a data home, `$XDG_DATA_HOME/morzer`
// (RFC 0023 row 30). Namespaced, because a product may be named after anything
// else that lives there.
func UserTree(dataHome string) string { return filepath.Join(dataHome, "morzer") }

// UserPaths is a user installation's layout: PathsUnder over UserTree, with the
// render directory moved to the user's tmpfs, `$XDG_RUNTIME_DIR/morzer/<product>`
// (RFC 0023 row 30). It is the one directory outside the tree, because
// decrypted secrets live there and nowhere else.
func UserPaths(dataHome, runtimeDir, product string) Paths {
	p := PathsUnder(UserTree(dataHome), product)
	p.RunDir = filepath.Join(runtimeDir, "morzer", product)
	return p
}

// UserLayout reports whether p is a user installation's layout: one whose
// render directory is not where PathsUnder puts it. Derived, as Root is, so it
// cannot disagree with the directories (.telltale/logs/quadlet-adapter.md, U2).
func (p Paths) UserLayout() bool {
	return p.Product != "" && p.RunDir != filepath.Join(p.Root(), runRoot, p.Product)
}

// For is the same layout for another product: the same root, and a render
// directory beside this one. PathsUnder(p.Root(), product) would put a user
// layout's render directory in its tree, on disk (.telltale/logs/quadlet-adapter.md, U8).
func (p Paths) For(product string) Paths {
	q := PathsUnder(p.Root(), product)
	q.RunDir = filepath.Join(filepath.Dir(p.RunDir), product)
	return q
}

// Root is the prefix PathsUnder was given: the machine's root for the
// production layout, which is "" on Linux and a Mac.
//
// The inverse of the constructor above, and derived rather than stored so it
// cannot disagree with the directories it describes -- a Paths built by either
// constructor answers this correctly, including one that arrived through
// --config, where the root was never a flag at all.
//
// It exists because a layout knows which *product* it belongs to and one
// question needs the other half: what else this machine holds. Every other
// caller wants the four directories, which is why this is the only accessor
// that looks upwards.
func (p Paths) Root() string {
	return strings.TrimSuffix(p.EtcDir, filepath.Join("/etc", p.Product))
}

// Configuration and secret state.

// InstallationFileName is the operator-facing state file inside EtcDir. Named
// rather than repeated: --config identifies an installation by this path, and
// the CLI has to recognise the same name the layout produces.
const InstallationFileName = "installation.yaml"

func (p Paths) InstallationFile() string { return filepath.Join(p.EtcDir, InstallationFileName) }
func (p Paths) ApplicationFile() string  { return filepath.Join(p.EtcDir, "application.yaml") }
func (p Paths) SecretsFile() string      { return filepath.Join(p.EtcDir, "secrets.sops.yaml") }
func (p Paths) AgeDir() string           { return filepath.Join(p.EtcDir, "age") }
func (p Paths) AgeIdentityFile() string  { return filepath.Join(p.EtcDir, "age", "identity") }

// The signing identity, in its own directory rather than under age/.
//
// That directory's name states what is in it, and a signing key is not an age
// key: one encrypts and one signs, and they are not interchangeable in either
// direction. A reader grepping for how this machine's secrets are protected
// should not have to know that "age" grew a second meaning. RFC 0028 §5.1.

func (p Paths) SigningDir() string     { return filepath.Join(p.EtcDir, "signing") }
func (p Paths) SigningKeyFile() string { return filepath.Join(p.SigningDir(), "identity.key") }

// SigningKeyPQFile is the machine's ML-DSA-65 key, beside the minisign one
// (RFC 0078 decision 50).
func (p Paths) SigningKeyPQFile() string {
	return filepath.Join(p.SigningDir(), "identity.mldsa65.key")
}

// AttestationsDir holds the signed statements this machine has emitted,
// newest last. Under VarDir rather than EtcDir: they are records the manager
// produces, not configuration an operator edits.
func (p Paths) AttestationsDir() string { return filepath.Join(p.VarDir, "attestations") }

// Persistent state.

// BootDir holds what a release's boot step units read at boot, beside the
// release: each step's environment file and the stop marker (RFC 0075
// decisions 8 and 12). On disk, since the steps run before anything renders.
func (p Paths) BootDir() string { return filepath.Join(p.VarDir, "boot") }

// BootEnvFile is the environment file a boot step's unit names.
func (p Paths) BootEnvFile(step string) string { return filepath.Join(p.BootDir(), step+".env") }

// BootStopMarker is present while the product is kept down, and skips every
// boot step at boot.
func (p Paths) BootStopMarker() string { return filepath.Join(p.BootDir(), "stopped") }

// LogsDir holds the logs of a runtime and a supervisor that write their own
// rather than an engine's or the system journal: each service's, and the start
// at boot's (RFC 0074 decision 141).
func (p Paths) LogsDir() string { return filepath.Join(p.VarDir, "logs") }

func (p Paths) DataDir() string    { return filepath.Join(p.VarDir, "data") }
func (p Paths) BackupsDir() string { return filepath.Join(p.VarDir, "backups") }
func (p Paths) ManagerDir() string { return filepath.Join(p.VarDir, "manager") }

// InputsDir holds the files operators pass to tasks, one directory per
// operation, removed when it ends (RFC 0041). On disk rather than under /run:
// an input can be gigabytes, and /run is memory.
func (p Paths) InputsDir() string { return filepath.Join(p.ManagerDir(), "inputs") }

// FactsFile holds facts this machine made for the authority it follows,
// encrypted, with their signature by the machine key (RFC 0057 §5.10). Named
// by the digest of their ciphertext, so new facts are written beside the ones
// the record names and replace them only once the record does.
func (p Paths) FactsFile(digest string) string {
	return filepath.Join(p.ManagerDir(), "facts-"+strings.TrimPrefix(digest, "sha256:")+".json")
}

// FactsFilePattern matches every FactsFile, for removing those no record names.
func (p Paths) FactsFilePattern() string { return filepath.Join(p.ManagerDir(), "facts-*.json") }

// NotifyOutboxDir holds the notifications a target has still to accept
// (RFC 0043 §5.2).
func (p Paths) NotifyOutboxDir() string { return filepath.Join(p.ManagerDir(), "notify", "outbox") }
func (p Paths) StagingDir() string      { return filepath.Join(p.VarDir, "manager", "staging") }
func (p Paths) InstallationState() string {
	return filepath.Join(p.ManagerDir(), "installation.json")
}
func (p Paths) CurrentReleaseFile() string {
	return filepath.Join(p.ManagerDir(), "current-release.json")
}
func (p Paths) PreviousReleaseFile() string {
	return filepath.Join(p.ManagerDir(), "previous-release.json")
}

// UpdateCandidateFile records what a followed channel last pointed at.
//
// Beside the release pointers rather than in the installation state, because it
// is derived: a poll writes it, `status` reads it, and deleting it costs one
// fetch. Nothing about what is deployed depends on it.
func (p Paths) UpdateCandidateFile() string {
	return filepath.Join(p.ManagerDir(), "update-candidate.json")
}

// ChannelMarksFile records, per channel, the newest release this installation
// fetched and verified from it (RFC 0037 §5.1). Unlike the candidate it is not
// derived: deleting it forgets what a channel already delivered, so an export
// carries it.
func (p Paths) ChannelMarksFile() string {
	return filepath.Join(p.ManagerDir(), "channel-marks.json")
}

// BackupPushesFile records, per backup target, the newest backup it took whole
// (RFC 0061 §5.2). Derived, like the candidate: deleting it costs a fleet row
// without `pushed_at` until the next push, so an export does not carry it.
func (p Paths) BackupPushesFile() string {
	return filepath.Join(p.ManagerDir(), "backup-pushes.json")
}

// BackupRootsFile records, per backup target, when a listing of its root last
// found none of this installation's backups an older manager left there
// (#721). Derived: deleting it costs one listing of each root, and an export
// does not carry it.
func (p Paths) BackupRootsFile() string {
	return filepath.Join(p.ManagerDir(), "backup-roots.json")
}

// FleetRowsFile records, per target, the digest of the fleet row this machine
// last wrote there, published_at aside, and when, so a publish leaves an
// unchanged row in place until its heartbeat (#723). Derived: deleting it
// costs one write of the row to each target, and an export does not carry it.
func (p Paths) FleetRowsFile() string {
	return filepath.Join(p.ManagerDir(), "fleet-rows.json")
}

// ReleaseDigestFile keeps the installed release's digest beside a fingerprint of
// its files' sizes and times, so a fleet publish hashes the release again only
// when a file changed (#724). Derived: deleting it costs one full hash, and an
// export does not carry it.
func (p Paths) ReleaseDigestFile() string {
	return filepath.Join(p.ManagerDir(), "release-digest.json")
}

// AttestationOrderFile records the place of each statement under
// AttestationsDir, so the prune reads only the statements it has not read as
// they are now (#576). Derived: deleting it costs one reading of each
// statement, and an export does not carry it.
func (p Paths) AttestationOrderFile() string {
	return filepath.Join(p.ManagerDir(), "attestation-order.json")
}

// AttestationListingsFile records when the remote prune last listed each
// backup target, how many statements were filed since, and whether the
// target held any of this installation's statements in the flat layout, so it
// lists a target only when a prune there could be due (#721). Derived:
// deleting it costs one listing of every target in full.
func (p Paths) AttestationListingsFile() string {
	return filepath.Join(p.ManagerDir(), "attestation-listings.json")
}

// FactsStatementsFile records the statements of this machine's finished facts
// runs, oldest first, which retention.operations bounds, and per backup target
// those it has removed here and has still to delete there (#721). Derived:
// deleting it costs one reading of the journal.
func (p Paths) FactsStatementsFile() string {
	return filepath.Join(p.ManagerDir(), "facts-statements.json")
}

// ChannelIndexesFile records, per channel, the signed index this installation
// accepted from it and what the last poll found (RFC 0037 §5.2). Like the
// marks it is not derived, since forgetting a sequence admits a replay, so an
// export carries what it accepted.
func (p Paths) ChannelIndexesFile() string {
	return filepath.Join(p.ManagerDir(), "channel-indexes.json")
}

// The scheduled runs that stamp when they reach the engine: the four systemd
// catches up with Persistent= (RFC 0055 decision 29). A supervisor that does
// not catch up by itself reads the stamps at boot; Linux reads none.
const (
	StampBackup = "backup"
	StampUpdate = "update"
	StampFleet  = "fleet"
	StampDoctor = "doctor"
)

// StampFile is a scheduled run's stamp, whose modification time is when it last
// reached the engine, as a systemd timer's stamp is. Derived: deleting one costs
// at most a run caught up at boot.
func (p Paths) StampFile(job string) string { return filepath.Join(p.ManagerDir(), "stamps", job) }

func (p Paths) JournalFile() string { return filepath.Join(p.ManagerDir(), "operations.jsonl") }
func (p Paths) LockDir() string     { return filepath.Join(p.ManagerDir(), "locks") }
func (p Paths) LockFile(name string) string {
	return filepath.Join(p.LockDir(), name+".lock")
}

// RemovedJournalFile is where `installation remove` moves the journal once it
// has finished, named after the removal, so a later `init` starts with an empty
// one and the history stays on disk under a name that says what happened to it
// (RFC 0034 decision 8). It is then compressed, to this name with ".zst", in
// the archive's format (#720).
func (p Paths) RemovedJournalFile(opID string) string {
	return filepath.Join(p.ManagerDir(), "operations-removed-"+opID+".jsonl")
}

// JournalArchive is the base the journal's archive is named from: a trim
// moves the records it drops to <manager>/operations-<YYYY-MM>.jsonl.zst, the
// month each operation's id was minted in (#720).
func (p Paths) JournalArchive() string { return filepath.Join(p.ManagerDir(), "operations") }

// RemovedJournalArchive is the base `installation remove` renames the archive
// to, beside RemovedJournalFile.
func (p Paths) RemovedJournalArchive(opID string) string {
	return filepath.Join(p.ManagerDir(), "operations-removed-"+opID)
}

// Ephemeral state. Decrypted secrets never leave RunDir.

func (p Paths) SecretsRenderDir() string { return filepath.Join(p.RunDir, "secrets") }

// EditDir holds `secret edit` sessions: plaintext beside the rendered secrets,
// on RunDir's tmpfs, and root's alone. Not inside the secrets directory, which
// on a Mac belongs to the user who runs Docker Desktop, who could otherwise
// swap a session for a link and redirect what root writes (RFC 0055).
func (p Paths) EditDir() string      { return filepath.Join(p.RunDir, "edit") }
func (p Paths) GeneratedDir() string { return filepath.Join(p.RunDir, "generated") }

// EnvDir holds an env file for each service that takes a secret as a
// variable, beside the secrets on RunDir's tmpfs (RFC 0064). The runtime's
// own CLI reads them, so they are the manager's and no container mounts them.
func (p Paths) EnvDir() string { return filepath.Join(p.RunDir, "env") }

// EnvFile is service's env file under EnvDir. A service that is not one path
// segment is refused, so no name can put the file outside EnvDir, whatever
// validated it first.
func (p Paths) EnvFile(service string) (string, error) {
	if !isPathSegment(service) {
		return "", ValidationError(nil, "service %q is not usable as a filename", service)
	}
	return filepath.Join(p.EnvDir(), service+".env"), nil
}

// Release storage.

func (p Paths) ReleasesDir() string { return filepath.Join(p.OptDir, "releases") }
func (p Paths) ReleaseDir(version string) string {
	return filepath.Join(p.OptDir, "releases", version)
}
func (p Paths) CurrentLink() string  { return filepath.Join(p.OptDir, "current") }
func (p Paths) PreviousLink() string { return filepath.Join(p.OptDir, "previous") }

// ManagedDirs enumerates the directories `init` creates and `doctor` audits,
// paired with the mode each must carry. Ordered parent-first so a single pass
// creates them correctly.
func (p Paths) ManagedDirs() []ManagedDir {
	return []ManagedDir{
		{Path: p.EtcDir, Mode: sharedDirMode},
		{Path: p.AgeDir(), Mode: 0o700},
		// 0700 like the age directory: it holds a private key, and the
		// group that may read configuration is not the group that may
		// read the key the machine signs with.
		{Path: p.SigningDir(), Mode: 0o700},
		{Path: p.VarDir, Mode: sharedDirMode},
		{Path: p.DataDir(), Mode: 0o750},
		{Path: p.BackupsDir(), Mode: 0o700},
		// 0755: attestations are audit records that carry no secret by
		// construction, and one an auditor cannot read is one they will
		// not read (RFC 0025 decision 7).
		{Path: p.AttestationsDir(), Mode: 0o755},
		{Path: p.ManagerDir(), Mode: 0o750},
		{Path: p.StagingDir(), Mode: 0o750},
		{Path: p.LockDir(), Mode: 0o750},
		{Path: p.RunDir, Mode: sharedDirMode},
		{Path: p.SecretsRenderDir(), Mode: 0o700},
		{Path: p.GeneratedDir(), Mode: sharedDirMode},
		{Path: p.OptDir, Mode: 0o755},
		{Path: p.ReleasesDir(), Mode: 0o755},
	}
}

// EphemeralDirs is the managed directories under RunDir, parent first: what a
// boot clears and a render has to recreate with their own modes.
func (p Paths) EphemeralDirs() []ManagedDir {
	var out []ManagedDir
	for _, dir := range p.ManagedDirs() {
		if dir.Path == p.RunDir || strings.HasPrefix(dir.Path, p.RunDir+string(filepath.Separator)) {
			out = append(out, dir)
		}
	}
	return out
}

// ManagedDir is a directory the manager owns, with the permissions it must
// have. `doctor` compares reality against this list.
type ManagedDir struct {
	Path string
	Mode uint32
}
