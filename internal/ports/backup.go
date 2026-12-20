package ports

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
)

// BackupEngine coordinates backup and restore. It does not implement either:
// the actual dump and the actual file copy belong to pg_dump, restic, or a
// release's own hooks.
//
// Invariants:
//   - every backup is self-describing (release version, schema version,
//     installation ID, timestamp, component list, checksums);
//   - plaintext secrets are never included -- the encrypted SOPS file is,
//     the rendered /run files are not;
//   - nothing in a backup is readable without a key except its manifest, so a
//     backup that leaves the machine carries no credential and no data with
//     it;
//   - restore requires explicit confirmation from the CLI layer.
type BackupEngine interface {
	Create(ctx context.Context, scope Scope, labels map[string]string) (BackupRef, error)
	List(ctx context.Context) ([]BackupRef, error)
	Inspect(ctx context.Context, ref BackupRef) (BackupManifest, error)

	// Verify re-reads the backup and checks its checksums. A backup that
	// has never been verified is a hope, not a backup.
	Verify(ctx context.Context, ref BackupRef) error

	Restore(ctx context.Context, ref BackupRef, opts RestoreOptions) error

	// CheckStagingSpace refuses a restore of opts.Part whose staging will not
	// fit where it stages: the check Restore makes before it stages, made with
	// nothing staged, so a caller can make it before it stops the services
	// (RFC 0081 decision 26). Like Restore, it first removes what a killed
	// restore left staged, so it is called under the deployment lock.
	CheckStagingSpace(ctx context.Context, ref BackupRef, opts RestoreOptions) error

	// CheckIdentity refuses a restore of opts.Part whose identity --
	// opts.IdentityFile, or this machine's key -- cannot open a component
	// it stages. It reads each one's header and none of its content, so a
	// caller can ask it before it stops the services (#815).
	CheckIdentity(ctx context.Context, ref BackupRef, opts RestoreOptions) error

	// Prune removes backups beyond the retention policy, never the most
	// recent one regardless of policy.
	Prune(ctx context.Context, policy RetentionPolicy) ([]BackupRef, error)
}

// FetchStagingSuffix is what a fetch appends to a backup id while it downloads.
//
// It is here because two layers have to agree on it and neither owns the other:
// the lifecycle layer writes under that name, outside the deployment lock, and
// an engine's reclamation of manifest-less directories has to leave those
// alone. A download in progress has no manifest yet and is not debris.
const FetchStagingSuffix = ".fetching"

// Component names a part of a backup. They are separable because restore
// sometimes needs only one of them.
type Component string

const (
	ComponentDatabase Component = "database"
	ComponentFiles    Component = "files"
	ComponentManifest Component = "manifest"

	// ComponentConfig is the operator-facing files as they stood:
	// installation.yaml and application.yaml.
	//
	// **Forensic, not recoverable.** `installation.yaml` is the file an
	// operator edits and `doctor` watches for drift -- the authoritative
	// state is installation.json, and the two can legitimately disagree.
	// That makes this useful in an incident review precisely *because* it
	// may differ from what the manager believed, and useless for rebuilding
	// a machine. ComponentExport is what rebuilds a machine.
	ComponentConfig Component = "config"

	// ComponentExport is the full InstallationExport document: the
	// authoritative installation, the encrypted secret state, the
	// recipients with their roles, and the release by version *and* digest.
	//
	// It is what makes a backup sufficient to rebuild identity, so that
	// recovery is a recovery key plus any backup rather than a recovery key
	// plus an export nothing schedules and no check reports on.
	//
	// Encrypted to the *recovery* recipients only, unlike every other
	// component (RFC 0017 decision 11): a running machine never reads the
	// export out of its own backup, so giving it that ability buys nothing
	// and widens the blast radius. The property that buys is worth stating
	// plainly -- the machine that wrote the backup cannot read this part of
	// it, so compromising the live host yields the data and not the
	// identity.
	ComponentExport Component = "export"

	// ComponentSecrets was the encrypted SOPS file and its recipient
	// sidecar, and is **retired**: ComponentExport carries the same state
	// byte for byte, plus the recipient roles the sidecar existed to
	// preserve. Keeping both would put the secret state in one backup
	// twice.
	//
	// The constant stays because restores read backups this manager did not
	// write. Nothing produces it any more.
	ComponentSecrets Component = "secrets"

	// ComponentVolumes is the contents of the project's named volumes,
	// read by the manager rather than produced by a hook.
	//
	// Distinct from ComponentFiles, which is whatever the hook chose to
	// write: the two have different consistency stories, and a restore has
	// to tell them apart. A `files` artifact is a file the hook produced
	// deliberately and can put back; a `volumes` tarball is a copy of
	// storage the manager took, and putting it back means writing into a
	// volume that nothing may have open.
	ComponentVolumes Component = "volumes"
)

// AllComponents is the default scope of a full backup.
//
// Volumes are in it. A release whose hook dumps its database and forgets the
// uploads volume is the common case rather than the exceptional one, and a
// backup that quietly omits the uploads is one that passes verification and
// does not work.
var AllComponents = []Component{
	ComponentDatabase, ComponentFiles, ComponentConfig, ComponentExport,
	ComponentManifest, ComponentVolumes,
}

// KnownComponents is every component name this manager understands, which is
// deliberately more than it writes.
//
// A restore reads backups this manager did not take, and RFC 0017 decision 10
// requires that retiring a component must not widen into a refusal to restore
// an older backup that has one. So `--component secrets` stays a name the CLI
// accepts and nothing produces: on a schema-4 backup it selects nothing, and
// on an older one it selects exactly what it always did.
var KnownComponents = []Component{
	ComponentDatabase, ComponentFiles, ComponentConfig, ComponentExport,
	ComponentSecrets, ComponentManifest, ComponentVolumes,
}

// Scope selects what a backup covers.
type Scope struct {
	Components []Component

	// Reason records why the backup was taken -- "pre-update", "manual",
	// "scheduled". It lands in the manifest and makes retention decisions
	// explicable.
	Reason string

	// Hook is what the backup hook is told that only the operation knows.
	Hook HookContext
}

// HookContext is what a backup or restore hook is told that the lifecycle
// layer knows and the backup engine does not: the operation running it, and the
// release's parameters resolved for this installation. Every other hook gets
// them (HookEnv), and a backup hook reading a port or a database name from a
// parameter needs them as much (#598).
//
// Host is the machine's platform and architecture, which the engine cannot
// read: a test injects the platform into the lifecycle layer, and every hook
// must be told the same one (RFC 0080 decision 3; .telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md).
type HookContext struct {
	OperationID   string
	OperationType domain.OperationType
	Parameters    map[string]string
	LogLevel      string
	Host          HostInfo
}

// ReasonPreUpdate is the reason of the backup an update takes before it
// changes anything. Retention keeps the newest of these past its own count.
const ReasonPreUpdate = "pre-update"

// BackupRef identifies a backup. It is opaque to the lifecycle layer: only
// the engine that produced it knows how to resolve it.
type BackupRef struct {
	ID   string      `json:"id"`
	Path string      `json:"path,omitempty"`
	At   domain.Time `json:"at"`
	Size int64       `json:"size,omitempty"`

	// LogicalSize is what the backup's components decompress to, summed
	// (RFC 0081 decision 13): what it holds before compression. Absent
	// for a backup that compressed nothing, which every backup before schema
	// 5 is. Size stays the stored bytes: what this disk holds, what pruning
	// frees and what a target is billed for.
	LogicalSize int64 `json:"logical_size,omitempty"`
}

func (r BackupRef) IsZero() bool { return r.ID == "" }

// BackupManifestFileName is the self-describing header inside every backup,
// wherever the backup is.
//
// It lives here rather than with the engine that writes it because it is the
// one name a backup engine and every backup target have to agree on: a target
// enumerates a remote store by reading these and nothing else, which is what
// makes listing a bucket cost no decryption and work from a machine that has
// lost its key.
const BackupManifestFileName = "backup.json"

// BackupManifest is the self-describing header every backup carries. It is
// what makes a restore onto a different VM safe: the manager can check
// compatibility before touching anything.
type BackupManifest struct {
	SchemaVersion  int               `json:"schema_version"`
	ID             string            `json:"id"`
	InstallationID string            `json:"installation_id"`
	Product        string            `json:"product"`
	ReleaseVersion domain.Version    `json:"release_version"`
	SchemaAtBackup int               `json:"schema_at_backup,omitempty"`
	CreatedAt      domain.Time       `json:"created_at"`
	Components     []ComponentRecord `json:"components"`
	Labels         map[string]string `json:"labels,omitempty"`
	ManagerVersion string            `json:"manager_version"`
	Reason         string            `json:"reason,omitempty"`

	// Uncaptured names the project storage this backup did not include and
	// why. Empty when everything in scope was captured.
	Uncaptured []UncapturedVolume `json:"uncaptured,omitempty"`
}

// HoldsProductData reports whether the backup holds any of the product's own
// data -- a database, files or a volume -- rather than only the parts the
// manager owns, as a backup of a release that keeps no data does (RFC 0063).
func (m BackupManifest) HoldsProductData() bool {
	for _, c := range m.Components {
		switch c.Component {
		case ComponentDatabase, ComponentFiles, ComponentVolumes:
			return true
		}
	}
	return false
}

// VolumeRecords returns the volume components of a backup, in manifest order.
//
// A record with no volume metadata is skipped rather than reported, because
// this is the accessor that only ever *reads*: `backup inspect` and the summary
// line after a backup. A listing that is one volume short is a poorer answer
// than it should be; a listing that refuses to render is no answer at all.
//
// Anything that acts on the result calls CheckVolumeRecords first, so the
// narrowing here is never what a restore proceeds on.
func (m BackupManifest) VolumeRecords() []ComponentRecord {
	var out []ComponentRecord
	for _, c := range m.Components {
		if c.Component == ComponentVolumes && c.Volume != nil {
			out = append(out, c)
		}
	}
	return out
}

// CheckVolumeRecords refuses a manifest whose volume components do not say
// which volume they hold.
//
// The metadata is everything a restore needs: the volume to write into and the
// services that must be out of the way first. Without it there is nothing to
// restore *to* -- and because VolumeRecords narrows silently, such a manifest
// restored the database, skipped the volume entirely, and reported success. An
// operator would learn about it from the application, not from the manager.
//
// It lives beside VolumeRecords rather than in the engine because it is the
// same invariant seen from the writing side, and keeping the pair together is
// what makes the narrowing above safe to read.
func (m BackupManifest) CheckVolumeRecords() error {
	for _, c := range m.Components {
		if c.Component != ComponentVolumes || c.Volume != nil {
			continue
		}
		return domain.BackupError(domain.ErrValidation,
			"backup %s records %q as a volume but does not say which volume it holds",
			m.ID, c.Path).
			WithHint("this manifest is damaged and the volume in it cannot be put " +
				"back; restore the rest with `--component database,config,secrets` " +
				"and take a fresh backup")
	}
	return nil
}

// CheckStorage refuses a manifest that records a component the way no manager
// writes one (RFC 0081 decision 2): an encryption outside the closed set, a
// compression outside it, compression outside age encryption, or compression
// with no logical size or one no restore can bound. include selects the
// components the caller reads, as the filter verifyComponents takes does; nil
// reads them all, which is what `backup verify`, and so the step before every
// restore, asks for.
//
// Here rather than in the engine because every keyless reader of a manifest
// owes the same answer, the fetch's own verifier included.
func (m BackupManifest) CheckStorage(include func(Component) bool) error {
	for _, c := range m.Components {
		if include != nil && !include(c.Component) {
			continue
		}
		var problem string
		switch {
		// stage decrypts age alone and skips any other value, so such a
		// record would restore as though it were not in the backup, or be
		// read in place as plaintext: unknown format is not plaintext (RFC
		// 0076 decision 3).
		case c.Encryption != EncryptionNone && c.Encryption != EncryptionAge:
			problem = fmt.Sprintf("records the %s component %s as encrypted with %q, which this manager does not read",
				c.Component, c.Path, c.Encryption)
		case c.Compression == CompressionNone:
			continue
		case c.Compression != CompressionZstd:
			problem = fmt.Sprintf("records %s compressed as %q, which this manager does not read",
				c.Path, c.Compression)
		case c.Encryption != EncryptionAge:
			problem = fmt.Sprintf("records %s as compressed but not encrypted with age, and a "+
				"manager only ever compresses inside age", c.Path)
		case c.LogicalSize == nil:
			problem = fmt.Sprintf("records %s as compressed with no logical_size", c.Path)
		case *c.LogicalSize < 0 || *c.LogicalSize == math.MaxInt64:
			problem = fmt.Sprintf("records a logical_size of %d for %s, which no restore can bound",
				*c.LogicalSize, c.Path)
		default:
			continue
		}
		return domain.BackupError(domain.ErrValidation, "backup %s %s", m.ID, problem).
			WithHint("this manifest is damaged or was not written by a manager; nothing " +
				"has been read from the component. Restore another backup, or take a fresh one")
	}
	return nil
}

// LogicalTotal is what the backup's components decompress to, summed, as
// BackupRef.LogicalSize carries it (RFC 0081 decision 13), and whether any of
// them was compressed at all: a backup that compressed nothing has no figure
// before compression. Summed saturating, since the manifest it is read from
// has not been checked.
func (m BackupManifest) LogicalTotal() (total int64, compressed bool) {
	for _, c := range m.Components {
		compressed = compressed || c.Compression == CompressionZstd
		size := c.LogicalBytes()
		if total > math.MaxInt64-size {
			total = math.MaxInt64
			continue
		}
		total += size
	}
	return total, compressed
}

// SelectsHookData reports whether a restore of the selected components puts
// back anything only a release's restore hook can: the database or the files.
// An empty selection is everything.
func SelectsHookData(selected []Component) bool {
	return len(selected) == 0 ||
		slices.Contains(selected, ComponentDatabase) || slices.Contains(selected, ComponentFiles)
}

// CheckRestoreHook refuses a restore of the selected components that needs a
// restore hook the installed release does not declare.
//
// The backup's database and files are what its backup hook wrote, and only a
// restore hook puts them back. Without one -- after a rollback to an older
// release, say -- a restore put back the volumes, left the database as it was,
// and reported success. declared is whether the release has the hook, and
// version is the release's, for the refusal to name.
//
// Without one, the volumes are all a restore puts back, so a backup that holds
// none is refused too, whatever is selected: the backup engine refused it
// only as it began to restore, with the services already stopped (#814). The
// remedy names `--component volumes` only for a backup that holds some.
func (m BackupManifest) CheckRestoreHook(selected []Component, version domain.Version, declared bool) error {
	if declared {
		return nil
	}
	volumes := slices.ContainsFunc(m.Components, func(c ComponentRecord) bool { return c.Component == ComponentVolumes })
	hint := "restore under a release that declares a `restore` operation"
	if volumes {
		hint += ", or name what to restore with `--component`: `--component volumes` puts back the volumes alone"
	}
	var held []string
	for _, c := range m.Components {
		if SelectsHookData(selected) && (c.Component == ComponentDatabase || c.Component == ComponentFiles) &&
			!slices.Contains(held, string(c.Component)) {
			held = append(held, string(c.Component))
		}
	}
	switch {
	case len(held) > 0:
		noun := "component"
		if len(held) > 1 {
			noun = "components"
		}
		return domain.BackupError(domain.ErrUnsupported,
			"backup %s holds the %s %s, which only a restore hook puts back, and release %s declares no restore operation",
			m.ID, strings.Join(held, " and "), noun, version).WithHint("%s", hint)
	case !volumes:
		return domain.BackupError(domain.ErrUnsupported,
			"backup %s holds no volumes, and release %s declares no restore operation to put back the rest",
			m.ID, version).WithHint("%s", hint)
	}
	return nil
}

// Restorable is what a restore under a release puts back of the backup, in the
// order `--component` would name it: the volumes it holds, and the database and
// files it holds where the release declares a restore operation. declared is
// whether it does.
func (m BackupManifest) Restorable(declared bool) []Component {
	var out []Component
	for _, want := range []Component{ComponentVolumes, ComponentDatabase, ComponentFiles} {
		if (want == ComponentVolumes || declared) &&
			slices.ContainsFunc(m.Components, func(c ComponentRecord) bool { return c.Component == want }) {
			out = append(out, want)
		}
	}
	return out
}

// CheckRestoresSomething refuses a restore of the selected components that puts
// back nothing of the backup: the volumes out of one that holds none, or only
// components no restore puts back, such as the config. Such a restore stopped
// the services, started them again and reported success (#860). declared is
// whether the release declares a restore operation, and version is the
// release's, for the refusal to name.
//
// The restore hook is handed every artifact whatever its label, so a
// selection of the database or the files puts back either. Callers ask
// CheckRestoreHook first, which names the database a release without the
// operation would leave behind.
func (m BackupManifest) CheckRestoresSomething(selected []Component, version domain.Version, declared bool) error {
	restorable := m.Restorable(declared)
	for _, c := range restorable {
		if c == ComponentVolumes && (len(selected) == 0 || slices.Contains(selected, c)) ||
			c != ComponentVolumes && SelectsHookData(selected) {
			return nil
		}
	}
	flag := func(cs []Component) string {
		names := make([]string, len(cs))
		for i, c := range cs {
			names[i] = string(c)
		}
		return "`--component " + strings.Join(names, ",") + "`"
	}
	var held, back, aside []string
	for _, c := range m.Restorable(true) {
		held = append(held, "the "+string(c))
		if slices.Contains(restorable, c) {
			back = append(back, "the "+string(c))
		} else {
			aside = append(aside, "the "+string(c))
		}
	}
	holds := "holds none of the product's data"
	if len(held) > 0 {
		holds = "holds " + domain.JoinAnd(held)
	}
	selection := "a restore of everything"
	if len(selected) > 0 {
		selection = flag(selected)
	}
	err := domain.BackupError(domain.ErrUnsupported, "backup %s %s, and %s puts back none of it under release %s",
		m.ID, holds, selection, version)
	if len(restorable) == 0 {
		return err
	}
	hint := flag(restorable) + " puts back " + domain.JoinAnd(back)
	if len(aside) > 0 {
		hint += ", and only a release that declares a `restore` operation puts back " + domain.JoinAnd(aside)
	}
	return err.WithHint("%s", hint)
}

// CheckHookCapture refuses a restore that would run the restore hook over a
// backup holding nothing a backup hook wrote, where the release narrows its
// backup hook to some platforms: such a backup was taken where the hook did
// not run, and the restore hook, finding no dump, would fail after the
// volumes went back. Refused before anything is written. declared is whether
// the release runs a restore hook here, and narrowed whether it narrows its
// backup hook.
//
// ponytail: inferred from the release, not recorded in the backup; record the
// platform a backup was taken on if a release that narrows its backup hook
// must also restore a backup its hook wrote nothing into.
func (m BackupManifest) CheckHookCapture(selected []Component, declared, narrowed bool) error {
	if !declared || !narrowed || !SelectsHookData(selected) {
		return nil
	}
	for _, c := range m.Components {
		if c.Component == ComponentDatabase || c.Component == ComponentFiles {
			return nil
		}
	}
	return domain.BackupError(domain.ErrUnsupported,
		"backup %s holds no database or files for the restore hook to put back", m.ID).
		WithHint("its release runs the backup hook only on some platforms, so the backup was taken where it did " +
			"not run; `--component volumes` puts back its volumes alone")
}

// ComponentRecord is one part of a backup with its checksum.
type ComponentRecord struct {
	Component Component `json:"component"`
	Path      string    `json:"path"`
	Size      int64     `json:"size"`

	// SHA256 is the digest of the file *as stored*, so `backup verify` can
	// detect rot without holding a key. Tampering is caught separately and
	// more strongly: the encryption is authenticated, so an altered
	// ciphertext fails to decrypt rather than producing altered plaintext.
	SHA256 string `json:"sha256"`

	// Encryption names how the stored file is protected, empty for a
	// component written before this was recorded.
	//
	// A field rather than an inference from the extension: a restore has to
	// know what to do with a file it did not write, and reading that off a
	// filename is how a renamed artifact becomes an unreadable backup.
	Encryption Encryption `json:"encryption,omitempty"`

	// Compression names what the stored file was compressed with before it
	// was encrypted, empty for none (RFC 0081). A field for the reason
	// Encryption is one, and a closed set: a value this manager does not
	// know is refused, never read as plaintext.
	Compression Compression `json:"compression,omitempty"`

	// LogicalSize is the bytes a compressed component decompresses to,
	// which is what a restore stages. Set on every compressed record and on
	// no other; a pointer because an empty component compresses to a
	// logical size of 0, and that has to read differently from a record
	// that carries none.
	LogicalSize *int64 `json:"logical_size,omitempty"`

	// Volume describes the volume this component holds, set only on
	// ComponentVolumes records.
	Volume *VolumeRecord `json:"volume,omitempty"`
}

// LogicalBytes is what the component holds before it was stored, as a reader
// that has not checked the record counts it: its logical size when it is
// compressed and that size is zero or more, its stored size otherwise, never
// below zero. A figure below zero, which no manager writes, would otherwise
// lower whatever it is summed into (RFC 0081 decision 28).
func (c ComponentRecord) LogicalBytes() int64 {
	if c.Compression == CompressionZstd && c.LogicalSize != nil && *c.LogicalSize >= 0 {
		return *c.LogicalSize
	}
	return max(c.Size, 0)
}

// Consistency is what a volume copy is worth.
//
// It is recorded per volume rather than per backup because one backup holds
// both kinds: an uploads volume the vendor declared safe to read live, and a
// queue spool the manager stopped a service to read.
type Consistency string

const (
	// ConsistencyCold means nothing was writing to the volume: every
	// service that mounts it was stopped for the duration of the copy.
	// This is what an undeclared volume gets.
	ConsistencyCold Consistency = "cold"

	// ConsistencyHot means the volume was read while its services ran, so
	// the copy is crash-consistent -- byte-for-byte what a power cut would
	// have left, not what a clean shutdown would have.
	//
	// It is only ever set because the release manifest declared it. The
	// manager does not decide that a volume is safe to read live; the
	// vendor claims it, and this field records the claim so an incident
	// review can see who made it.
	ConsistencyHot Consistency = "hot"
)

// VolumeRecord is what a restore needs in order to be safe, and what an
// operator needs in order to know what they have.
type VolumeRecord struct {
	// Volume is the Compose volume name, as the project's configuration
	// spells it.
	Volume string `json:"volume"`

	// Actual is the volume's real name in the container runtime, normally
	// the project name and the volume name joined. It is what a restore
	// writes into.
	Actual string `json:"actual,omitempty"`

	// Services are the services that mount it, from the resolved
	// configuration.
	//
	// Not decoration. It is what lets a restore refuse to write into a
	// volume a container has open, and what lets an operator see from the
	// manifest alone which services were stopped to take this copy.
	Services []string `json:"services,omitempty"`

	Consistency Consistency `json:"consistency"`
}

// UncapturedVolume is storage the backup deliberately did not include.
//
// A backup that silently omits a volume is the failure this whole component
// exists to prevent, so what was left out is recorded beside what was taken
// in. An operator reading a manifest after an incident can see that the
// uploads volume was excluded by the vendor, or that a bind mount was never a
// candidate, rather than inferring it from an absence.
type UncapturedVolume struct {
	// Volume is the volume name, or the host path for a bind mount.
	Volume string `json:"volume"`

	// Kind is "volume" or "bind".
	Kind string `json:"kind"`

	// Services are the services that mount it.
	Services []string `json:"services,omitempty"`

	// Reason is why it was not captured, in words an operator can act on.
	Reason string `json:"reason"`
}

const (
	// VolumeKindNamed is a named volume the runtime manages.
	VolumeKindNamed = "volume"

	// VolumeKindBind is a host path mounted into a container. Never
	// captured: it is an arbitrary path that may be enormous, may be
	// shared, and may be outside anything the manager manages.
	VolumeKindBind = "bind"

	// VolumeKindAnonymous is a volume a service mounts without naming.
	// Never captured, and unlike a bind mount no declaration could change
	// that: the runtime renames it whenever the container is recreated, so
	// a restore would have nowhere to put the contents back.
	VolumeKindAnonymous = "anonymous"
)

// Encryption is how one component is stored.
type Encryption string

const (
	// EncryptionNone is a component written before backups were encrypted.
	// Restores still read them; nothing writes them any more.
	EncryptionNone Encryption = ""

	// EncryptionAge is the deployment's own age recipients: this machine's
	// identity plus whatever offline and operator keys `secret recipients`
	// has been told about.
	EncryptionAge Encryption = "age"
)

// Compression is what one component was compressed with, inside its
// encryption.
type Compression string

const (
	// CompressionNone is a component stored as it was written: the export,
	// and everything a backup before schema 5 holds.
	CompressionNone Compression = ""

	// CompressionZstd is a zstd stream, compressed before it was encrypted.
	CompressionZstd Compression = "zstd"
)

type RestoreOptions struct {
	// Components limits what is restored; empty restores everything the
	// backup contains.
	Components []Component

	// Force is required for a destructive restore and must trace back to a
	// typed confirmation of the installation ID at the CLI layer.
	Force bool

	// TargetInstallationID is checked against the backup's own ID. When
	// they differ the restore is cross-installation and needs Force --
	// restoring one deployment's data over another is almost always a
	// mistake, and occasionally exactly what disaster recovery means.
	TargetInstallationID string

	// IdentityFile decrypts the backup, defaulting to this machine's own
	// age identity.
	//
	// It exists for the case the whole recovery design is for: the machine
	// that took the backup is gone, and the key in hand is the offline one.
	// Without it an encrypted backup would be readable only by the host
	// that no longer exists.
	IdentityFile string

	// Part is the part of the backup this call restores; the zero value
	// restores all of it. A restore runs its volumes and its hook as two
	// steps, so that a resume can start the volumes again without asking
	// the hook to do the same (RFC 0051 decision 7).
	Part RestorePart

	// Hook is what the restore hook is told that only the operation knows.
	Hook HookContext

	// Release, when set, is the release the backup is restored for, in place
	// of the one the engine was built for: a return to an older release
	// restores with that release's hook, and asks that release whether it
	// has one (#806).
	Release *domain.Release

	// RuntimeConfig, when set, is Release's runtime configuration: the
	// project whose volumes a return finds and writes, which is the older
	// release's, since that is the release that will mount them.
	RuntimeConfig *RuntimeConfig
}

// RestorePart names the part of a backup one restore call puts back.
type RestorePart string

const (
	// RestoreEverything is the volumes, then the release's restore hook.
	RestoreEverything RestorePart = ""

	// RestoreVolumes is the volumes alone, which the manager writes itself.
	RestoreVolumes RestorePart = "volumes"

	// RestoreHook is everything else, which the release's restore hook
	// reads.
	RestoreHook RestorePart = "hook"
)

// Includes reports whether a component belongs to this part.
func (p RestorePart) Includes(c Component) bool {
	switch p {
	case RestoreVolumes:
		return c == ComponentVolumes
	case RestoreHook:
		return c != ComponentVolumes
	}
	return true
}

// RetentionPolicy governs pruning.
type RetentionPolicy struct {
	// Keep is the number of backups to retain. The most recent backup is
	// never pruned, whatever Keep says.
	Keep int

	// KeepID is a backup the local engine never prunes: the one an
	// unfinished restore names, which its resume reads again (RFC 0051
	// decision 3). A target's pruning leaves it empty, since a restore
	// reads only this machine's backups.
	KeepID string

	// KeepPreUpdate is how many of the newest pre-update backups are kept
	// whatever Keep says. The newest is never pruned, whatever this says:
	// it is the backup an operator reaches for when the update they just
	// ran went wrong (RFC 0001 decision 3, refined by decision 21).
	KeepPreUpdate int
}

// Prunes reports which entries of a newest-first listing the policy removes,
// given each entry's reason. The local engine and the targets prune by it, so
// the two cannot disagree about what a policy means.
func (p RetentionPolicy) Prunes(reasons []string) []bool {
	keep, keepPreUpdate := max(p.Keep, 1), max(p.KeepPreUpdate, 1)
	out := make([]bool, len(reasons))
	preUpdate := 0
	for i, reason := range reasons {
		if reason == ReasonPreUpdate {
			preUpdate++
			if preUpdate <= keepPreUpdate {
				continue
			}
		}
		out[i] = i >= keep
	}
	return out
}
