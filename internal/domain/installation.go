package domain

import (
	"fmt"
	"maps"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// InstallationSchemaVersion is the second of the three versioned contracts:
// what the manager can migrate. Bumped only when the on-disk shape changes in
// a way a previous manager would misread.
// Bumped to 2 when `settings` became `parameters`. encoding/json ignores
// unknown fields, so without the bump an older manager would read a newer
// state file, see no `settings`, and silently run the whole deployment on
// default parameters -- a wrong port rather than a refusal.
//
// Bumped to 3 when `backup.targets` arrived, for exactly the same reason and a
// worse consequence: an older manager reads the state, sees no targets, takes a
// backup, reports success, and leaves it on the machine the operator configured
// a target to survive. A refusal naming the manager version is the only honest
// answer, because the failure is otherwise invisible until the disaster.
//
// Bumped to 4 when `notify.targets` arrived, which is the same shape once more:
// an older manager sees no targets, runs an operation, reports success, and the
// operator who configured a way to be told is never told. Schema 4 names this
// shape and no other -- a second field set under one version would let a
// manager implementing only one of them rewrite the state and silently drop
// the other's fields.
//
// Bumped to 5 when `mode` arrived, and this one is about the *write* path
// rather than the read. Reading is the safe direction: an older binary that
// sees no mode treats the machine as production, which is stricter. Writing is
// not -- `config set` rewrites the state, unknown fields are dropped on the way
// through, and a dev sandbox touched once by an older binary would silently
// present as production ever after. Refusing a state file from the future is
// what prevents that, and it needs a version of its own: two field sets both
// called schema 4 would let a manager implementing only one of them rewrite a
// file written by the other, dropping fields it had never heard of.
// Bumped to 6 when `signing` arrived (RFC 0028). The read direction is safe --
// an older binary that sees no signing block behaves as it always did -- and
// the bump is for the write path, the same shape as 5: `config set` rewrites
// the state, unknown fields are dropped on the way through, and one pass by an
// older binary would silently discard the public key and the whole succession
// record. Losing `previous_keys` is the expensive half: it is the only thing
// that lets a verifier say "signed by a predecessor of this installation"
// rather than "unknown signer", and nothing regenerates it.
// Bumped to 7 when `policy.backup_schedule` arrived, and for the write path
// again: an older manager's `config set` rewrites the whole state, drops the
// field on the way through, and the next reconciliation renders the default --
// which is the exact defect persisting the schedule was meant to fix, arriving
// from the other direction.
// Bumped to 8 for `policy.skip_scheduled_backups` (RFC 0030 row 4). The write
// path again, and this one is the sharpest of the four: *without* the bump an
// older manager drops the field on its next `config set`, and its reconciliation
// does not merely render a default -- it installs a backup timer on a machine
// that declared it wanted none, on hardware the operator may have arranged to
// snapshot at the storage layer.
//
// What the bump actually does, in both directions, is refuse. `Validate`
// rejects a schema from the future, so an older manager does not read this
// state and ignore the field: it declines the installation and says which
// manager version wrote it. That is the intended outcome and it is worth being
// exact about, because "an older binary just ignores the new field" is what the
// paragraphs above describe happening *without* a bump, and it is the reading
// somebody troubleshooting a rollback will otherwise take from them.
// Bumped to 9 for `runtime` (RFC 0023 P2), and this one is the read direction
// rather than the write — the first of the bumps that is. An older manager
// reading a state file that names a runtime it has never heard of does not
// merely lose a field: it has exactly one adapter, so it would take an
// installation created against Quadlet and drive it with Compose. That is not
// a wrong default or a dropped setting, it is the manager operating the wrong
// substrate while reporting success, which is the failure decision 5 exists to
// refuse. Refusing the state file is the only answer that holds, and the
// refusal is what the bump buys.
// Bumped to 10 for `runtime_options`, and the read direction again -- the
// second bump that is, for a sharper version of schema 9's reason. The options
// decide what a runtime names durable things: under Compose the project is the
// prefix on every volume, network and container. An older manager reading a
// state file that records them does not merely lose a field, it operates the
// deployment under whatever the release currently says -- and if that differs,
// Compose creates a fresh, empty set of volumes beside the real ones and brings
// the product up against them, reporting success. Measured:
// `--project-name alpha` resolves a volume named `alpha_data` and `beta`
// resolves `beta_data`. Refusing the file is the only answer that keeps the
// data attached to the deployment.
// Bumped to 11 for `update.schedule`, and the write path again -- schema 7's
// reason exactly, for the other timer. With the bump an older manager refuses
// the state file outright. Without it, that manager would read the file, and
// its `config set` would rewrite the whole state, drop the field on the way
// through, and let the next reconciliation put the update timer back on 03:30:
// a dev VM that followed a channel within minutes would start following it
// once a night, and nothing would say so.
// Bumped to 12 for `update.randomized_delay` and
// `policy.retain_pre_update_backups`, for the write path once more. An older
// manager's `config set` would drop both: a production machine set to no delay
// would go back to half an hour, and one keeping three pre-update backups would
// go back to keeping every one, which is the disk filling up again.
// Bumped to 13 for the release record's `signature_verified`, for the write
// path, and for the reason schema 6 was: the record of a past check is
// provenance nothing regenerates. Release records carry no version check of
// their own, so this is what stops an older manager: without the bump its next
// `apply` would rewrite current-release.json without the field, and every later
// attestation would say nothing of a signature the machine did verify.
// Bumped to 14 for `stopped` (RFC 0040 decision 6). An older manager would drop
// the record on its next write, and the boot-time `apply` would then start a
// product an operator had taken down on purpose.
// Bumped to 16 for `policy.metrics_textfile` (RFC 0047 decision 17). An older
// manager's `config set` would drop it, and the next reconciliation would
// remove the metrics timer an operator's alerts depend on.
// Bumped to 17 for `policy.retain_attestations` (RFC 0049 decision 7), for the
// write path, as every field added to the state has been.
// Bumped to 18 for `profiles`, which replaces `profile` (RFC 0053 decision 2).
// An older manager would ignore the list, deploy the base files and remove the
// overlays' services.
// Bumped to 21 for `pending` (RFC 0058 decision 11). An older manager would
// drop the values on its next write, and the update they wait for would then
// stay refused for want of them.
// Bumped to 22 for `policy.allow_unencrypted_disk` (RFC 0055 decision 5), for
// the write path, as every field added to the state has been.
// Bumped to 23 for `sources` (RFC 0038 decision 17). An older manager would
// drop the entries on its next write, and the next fetch from a server that
// wants a credential would be refused.
// Bumped to 24 for `backup.targets[].prefix_only` (RFC 0062 decision 14). An
// older manager would drop it on its next write, and every read of the target
// would then list its root, which a credential limited to the prefix refuses.
// Bumped to 25 for `backup.targets[].proxies`, `sync.proxy` and their
// credentials (RFC 0066 decision 1). An older manager would drop them on its
// next write, and every request would then go straight to the store. 25 also
// carries `policy.fleet_schedule` (#470); one release's fields share its bump.
// Bumped to 26 for `sync.hint`, its interval and spread, and `sync.hint_seen`
// (#482). An older manager would drop them on its next write, and the timer it
// rewrote would list the target on every tick of the hint interval. 26 also
// carries `sync.hint_resolver` (#484), and `sync.allow_release` and
// `sync.release` (RFC 0068); one release's fields share its bump.
// Bumped to 27 for `sync.ref_seen` (RFC 0069 decision 6). An older manager
// would drop it on its next write, and refuses a git sync.target anyway. 27
// also carries `policy.fleet_interval` and its bounds, `sync.allow_intervals`
// and its bounds, `sync.intervals` and `sync.units_pending` (RFC 0070
// decision 21); one release's fields share its bump.
// Bumped to 28 for `sync.applied.fleet_schema` (#551), for the write path, as
// every field added to the state has been. An older manager would drop it on
// its next write, and the row would be written in the newest fleet schema until
// the authority's next document.
// Bumped to 29 for `policy.retain_attestations_remote` (RFC 0082 decision 6),
// for the write path, as every field added to the state has been. An older
// manager's `config set` would drop it, and the targets would keep every
// statement again.
// Bumped to 30 for `crypto` (RFC 0076 decision 5), whose first writer is the
// migration to hybrid keys (RFC 0077 §5.5). Here the read path matters as much
// as the write: an older manager would read past the floor and write the
// secret state to whatever keys it was given, so it refuses the state instead.
// 30 also carries `sync.authority` as a list, one key per suite (RFC 0078 D1),
// which an older manager cannot read as the one key it expects; one release's
// fields share its bump.
// Bumped to 31 for `signing.pq_key`, the machine's ML-DSA-65 key, and a
// `signing.previous_keys` entry of that suite (RFC 0078 decision 32). An older
// manager would drop the key on its next write and take a retired one for a
// malformed minisign key, so it refuses the state instead. 31 also carries
// the `repair` retirement reason, which a manager before it would refuse as
// unknown, and `update.prune_releases` (#718), `policy.retain_operations`
// (#719) and `policy.retain_operations_archive` (#720), which an older
// manager's `config set` would drop; one release's fields share its bump.
// Bumped to 32 for `policy.fleet_heartbeat` (#723), for the write path, as
// every field added to the state has been. An older manager's `config set`
// would drop it, and the machine would write its row at every run again.
// Bumped to 33 for `sync.allow_manager` and `sync.manager` (spec 0089 row 11),
// for the write path, as every field added to the state has been. An older
// manager's `config set` would drop the switch, and the machine would refuse
// the next morzer its authority names.
const InstallationSchemaVersion = 33

// profilesSchemaVersion is the schema `profiles` replaced `profile` at.
const profilesSchemaVersion = 18

// Signing is this installation's signing identity: the public half of the key
// the machine signs its own statements with, and the keys it used to.
//
// State rather than only a file on disk, because it has to reach `status
// --json`, the export and an attestation without any of them opening a key
// file (RFC 0028 decision 6).
//
// **Every field here may legitimately be empty.** An installation that has
// never signed anything has no key, and RFC 0028 decision 9 makes that the
// normal state of every machine that existed before schema 6: the migration
// bumps the number and mints nothing. A consumer that treats PublicKey as
// always populated produces an artifact claiming a signer that is the empty
// string.
type Signing struct {
	// PublicKey is the minisign public key line for the current key, as
	// `minisign -P` accepts it. Empty means this machine has never minted
	// one, which is not an error.
	PublicKey string `yaml:"public_key" json:"public_key,omitempty"`

	// PQKey is the machine's ML-DSA-65 key, typed (`mldsa65:<base64>`),
	// beside the minisign key (RFC 0078 P3). Empty on a machine minted
	// before 0.26, which gets one by rotating both keys (decision 45).
	PQKey string `yaml:"pq_key,omitempty" json:"pq_key,omitempty"`

	// PreviousKeys are the keys this installation signed with before,
	// newest first. A retired ML-DSA key keeps its suite's prefix; a bare
	// line is minisign's.
	PreviousKeys []RetiredKey `yaml:"previous_keys" json:"previous_keys,omitempty"`
}

// RetiredKey is a public key this installation used to sign with.
type RetiredKey struct {
	// Key is the retired public key, in the same form as
	// Signing.PublicKey.
	Key string `yaml:"key" json:"key"`

	// RetiredAt is when this machine stopped signing with the key.
	//
	// **History for an operator reading their own timeline, and
	// deliberately not a check.** A verifier must not reject a signature
	// for being dated after this: the date would come from the artifact,
	// and the artifact is what a forger writes. Enforcing it would stop
	// only an attacker who neglected to set a timestamp -- a defence in
	// appearance and not in fact. RFC 0028 §5.3 and decision 11.
	RetiredAt Time `yaml:"retired_at" json:"retired_at,omitempty"`

	// Reason is why the key was retired: RetiredByRebuild,
	// RetiredByRotation or RetiredByRepair.
	Reason RetirementReason `yaml:"reason" json:"reason,omitempty"`
}

// RetirementReason says why a key stopped being this machine's.
type RetirementReason string

const (
	// RetiredByRebuild is a key inherited from the installation an export
	// came from. The predecessor is a *different machine* that held the
	// same installation identity; its private key did not travel.
	RetiredByRebuild RetirementReason = "rebuild"

	// RetiredByRotation is a key this machine replaced deliberately. P2 of
	// RFC 0028 -- named here so the field has both its values from the
	// start and a reader is not left wondering what else can appear.
	RetiredByRotation RetirementReason = "rotation"

	// RetiredByRepair is a key `init --repair` replaced: its file was lost
	// and a new key minted, or the file holds another key, which the repair
	// recorded. Kept rather than forgotten, so what it signed still
	// verifies as a predecessor's (the author's ruling of 2026-12-11; see
	// .telltale/logs/repair-retires-key.md).
	RetiredByRepair RetirementReason = "repair"
)

// Valid reports whether a retirement reason is one this manager writes.
func (r RetirementReason) Valid() bool {
	return r == RetiredByRebuild || r == RetiredByRotation || r == RetiredByRepair
}

// HasKey reports whether this installation has a current signing key.
//
// The predicate exists so consumers ask the question in one place rather than
// each comparing against "" and each deciding what an empty string means.
func (s Signing) HasKey() bool { return strings.TrimSpace(s.PublicKey) != "" }

// SetKeys are the keys a signature set beside what this installation signed is
// judged against: current and retired, of every suite but minisign's, which
// VerifySignature judges (RFC 0078 decision 24). A retired key keeps its suite,
// so a statement signed before a rotation still verifies as its own. A key the
// record holds and this manager cannot parse is an error: left out, a set it
// should refuse would read as unverified.
func (s Signing) SetKeys() ([]PublicKey, error) {
	raw := []string{s.PublicKey, s.PQKey}
	for _, prev := range s.PreviousKeys {
		raw = append(raw, prev.Key)
	}
	var out []PublicKey
	for _, line := range raw {
		if strings.TrimSpace(line) == "" || KeySuite(line) == SuiteMinisign {
			continue
		}
		key, err := ParsePublicKey(line)
		if err != nil {
			return nil, ValidationError(err, "the installation's signing record holds a key this "+
				"manager cannot check: %s", AsError(err).Message)
		}
		out = append(out, key)
	}
	return out, nil
}

// Mode declares what a machine is for.
//
// Absent means production. That is the rule SkipBackupBeforeUpdate learned the
// hard way, quoted in Policy below: the one place a missing value decides
// something is the one place it must not decide the dangerous thing.
type Mode string

// ModeDev marks a sandbox: a machine whose data is disposable and whose whole
// purpose is rehearsing what will happen to a real one.
const ModeDev Mode = "dev"

// Modes is every value `mode` may take, for validation and for error messages.
//
// Production is spelled by absence rather than by a value, so it is not in this
// list -- a machine that says nothing about what it is gets the strict
// treatment.
var Modes = []Mode{ModeDev}

// ParseMode reads a mode an operator typed.
//
// "production" is accepted and means the absent value. Absence is how production
// is *stored* -- that is what makes a hand-edited file default to the strict
// reading -- but refusing the word at a flag would be a manager insisting an
// operator spell the safe choice by saying nothing, and `import --mode
// production` from a dev export is a request that has to be understood before it
// can be refused for the right reason.
func ParseMode(s string) (Mode, error) {
	switch trimmed := Mode(strings.TrimSpace(s)); trimmed {
	case "", "production":
		return "", nil
	default:
		if trimmed.Valid() {
			return trimmed, nil
		}
		return "", Usage("unknown mode %q", s).
			WithHint("modes: %s, or production (the default)", joinModes())
	}
}

// Valid reports whether a non-empty mode is one this manager knows.
func (m Mode) Valid() bool { return slices.Contains(Modes, m) }

func joinModes() string {
	out := make([]string, len(Modes))
	for i, m := range Modes {
		out[i] = string(m)
	}
	return strings.Join(out, ", ")
}

// Describe renders a mode for an operator, including the one spelled by
// absence.
//
// One implementation, because two of them is how a refusal comes to say
// "mode is fixed: this one is " with nothing after the colon.
func (m Mode) Describe() string {
	if m == "" {
		return "production"
	}
	return string(m)
}

// IsDev reports whether this installation is a sandbox.
//
// Asked as a question about the installation rather than by comparing the field
// at each call site, so "absent means production" is stated once. A call site
// spelling it `inst.Mode != "production"` would read as correct and invert the
// default for every value nobody thought of.
func (i Installation) IsDev() bool { return i.Mode == ModeDev }

// PendingValues are parameter values waiting for a release (RFC 0058 §5.2).
type PendingValues struct {
	// Release is the staged release the values were checked against.
	// Reported, not binding: an update checks them again against the
	// release it installs.
	Release Version `yaml:"release" json:"release"`

	// Parameters are stored as written, as Installation.Parameters are.
	Parameters map[string]string `yaml:"parameters" json:"parameters"`
}

// PendingParameters is a copy of the values pending holds, nil when none.
func (i Installation) PendingParameters() map[string]string {
	if i.Pending == nil {
		return nil
	}
	return maps.Clone(i.Pending.Parameters)
}

// RuntimeName is the runtime this installation runs on.
//
// Empty means an installation created before the field existed, and those
// machines ran the legacy runtime because it was the only one. Read through
// this rather than off the field, so the pre-schema-9 case is answered in one
// place instead of at every call site — the shape where one caller forgets and
// resolves a runtime named "" against a release that declares two.
func (i Installation) RuntimeName() string {
	if i.Runtime == "" {
		return LegacyRuntimeName
	}
	return i.Runtime
}

// ProfileSetting is the selection as `installation.profile` reads and takes
// it: the names comma-joined, identical to schema 17's field for none or one.
func (i Installation) ProfileSetting() string {
	return strings.Join(i.Profiles, ",")
}

// Installation is the machine-specific state of one deployment. It is the
// only place operator intent is recorded; everything else is derived from it
// plus the release.
type Installation struct {
	SchemaVersion int `yaml:"schema_version" json:"schema_version"`

	// ID identifies this deployment across backups and restores. It is
	// generated once at init and never changes -- restore confirms against
	// it, so a typo here would defeat that check.
	ID string `yaml:"id" json:"id"`

	Product   string `yaml:"product" json:"product"`
	CreatedAt Time   `yaml:"created_at" json:"created_at"`

	// Mode declares this machine a sandbox. Absent means production.
	//
	// On the installation rather than in Policy, and deliberately: Policy is
	// what `morzer config` may change, and this may not be. It is fixed when
	// the installation is created and never transitions -- not one-way, *no*
	// way. Both directions are dangerous in different shapes: production →
	// dev puts real data under relaxed rules immediately, and dev →
	// production presents untrusted history as trustworthy and surfaces
	// during an incident, when someone discovers that `previous` was pruned
	// and no pre-update backup was ever taken.
	//
	// The claim is about the manager's own surfaces. `mode` is a field in a
	// JSON file and root can edit it; defending one boolean against an
	// operator who can equally edit the recipient list, the backup targets
	// or the installation id would be defending the wrong thing.
	Mode Mode `yaml:"mode" json:"mode,omitempty"`

	// Profiles is the selection of deployment profiles the release is
	// rendered and started with, in layering order; none means the base
	// files (RFC 0053 decision 2).
	Profiles []string `yaml:"profiles,omitempty" json:"profiles,omitempty"`

	// Profile is the single profile schema 17 and earlier recorded. Decoded
	// and never written: the migration to 18 moves it into Profiles and
	// empties it, and Validate refuses it at 18 and later.
	Profile string `yaml:"profile,omitempty" json:"profile,omitempty"`

	// Runtime is which runtime this installation was created against, and
	// it never transitions (RFC 0023 decision 3).
	//
	// Not a setting. The state directory records volume names, image
	// references and -- once a second adapter exists -- unit names, all of
	// which are runtime-specific, so changing this is a migration of
	// everything the manager knows rather than an edit. `config` may not
	// touch it, for the same reason and by the same mechanism as Mode.
	//
	// Empty on every installation created before schema 9, which is read as
	// the legacy runtime: those machines were created when there was one,
	// and it was that one. Deliberately not defaulted on write -- an empty
	// value means "predates the field", and filling it in would erase the
	// distinction on the first `config set`.
	//
	// A field of its own rather than `Providers.Runtime`, which was the
	// obvious home and is why that field is now gone. It was declared,
	// serialised, and never written or read by anything, and it was
	// documented four incompatible ways -- "declared by the release
	// manifest", "from the flags", "which adapters to use", and excluded
	// from the describe document as the release's to declare. Recording the
	// runtime there would have given it a fifth meaning that was also the
	// only real one, and an older manager reading it would have found a
	// name it understood and no reason to stop. RFC 0023 decision 11
	// settled that; wave 36 removed the field the decision was avoiding.
	Runtime string `yaml:"runtime" json:"runtime,omitempty"`

	// RuntimeOptions is what the runtime was told when this installation was
	// created -- the manifest's per-runtime options, verbatim and
	// uninterpreted.
	//
	// Recorded because these name things that outlive an operation. The
	// compose runtime's `project` is the prefix on every volume, network and
	// container it creates, so a release that changes it points the
	// deployment at storage that does not exist yet, and the old data stays
	// on the disk with nothing referring to it. The manager cannot tell
	// which options are like that -- only the adapter knows what any of them
	// mean -- so it treats all of them as durable and refuses a change,
	// which fails safe in the direction that keeps data attached.
	//
	// **No `omitempty`, deliberately, and it is load-bearing.** An empty map
	// means "this release declared no options", and nil means "created
	// before the field existed". Those lead to different answers: a release
	// that now sets `project` is a change from the first and an unknown
	// baseline from the second. omitempty would serialise both as absent and
	// erase the distinction on the first write.
	RuntimeOptions map[string]string `yaml:"runtime_options" json:"runtime_options"`

	// Domains are the public names the product is served under. The first
	// is canonical and becomes the public URL in `status`.
	Domains []string `yaml:"domains" json:"domains,omitempty"`

	Policy Policy `yaml:"policy" json:"policy"`

	// Parameters are the operator's choices among what the release
	// declares, stored as written and validated against the declaration on
	// load. Storing the raw text means a release that changes a
	// parameter's type surfaces a validation error rather than silently
	// reinterpreting the value.
	//
	// This replaces the `settings` free-form map, which reached the
	// template context but had no writer, no schema, no documentation and
	// no test -- it was never settable, so nothing can depend on it.
	Parameters map[string]string `yaml:"parameters" json:"parameters,omitempty"`

	// Pending is what a desired-state document gave the release the channel
	// staged, for parameters the installed release does not manage (RFC
	// 0058). Apart from Parameters, which every consumer validates whole
	// against the installed release, and rendered by nothing. The next update
	// takes the values its release declares as if given with --set, and
	// clears it.
	Pending *PendingValues `yaml:"pending,omitempty" json:"pending,omitempty"`

	// Update is how this deployment learns that a release exists.
	Update UpdateConfig `yaml:"update" json:"update,omitempty"`

	// Notify is where this deployment reports outcomes.
	//
	// In the installation for the same reason Backup is: a vendor cannot
	// know whether their customer runs Slack, a webhook receiver or
	// nothing, and a manifest that named one would be a vendor deciding
	// where an operator's alerts go.
	Notify NotifyConfig `yaml:"notify" json:"notify,omitempty"`

	// Backup is where this deployment's backups go besides this disk.
	//
	// In the installation rather than the release manifest, and deliberately:
	// a vendor cannot know whether their customer has a second VM, a NAS or a
	// bucket, and a manifest that named one would be a vendor deciding where
	// an operator's data is kept.
	Backup BackupConfig `yaml:"backup" json:"backup,omitempty"`

	// Sync is how this installation follows desired-state documents an
	// authority publishes for it, and what it last did with one (RFC 0057).
	Sync SyncConfig `yaml:"sync" json:"sync,omitempty"`

	// Sources is how the manager authenticates to the servers it fetches
	// release bundles from: one credential, by secret name, per HTTPS host
	// (RFC 0038).
	Sources SourcesConfig `yaml:"sources,omitempty" json:"sources,omitzero"`

	// Signing is this machine's signing identity. Every field in it may be
	// empty on a real installation -- see Signing.
	Signing Signing `yaml:"signing" json:"signing,omitempty"`

	// AttestationSalt makes the attestation's rendered-configuration digest
	// resistant to being brute-forced back to its inputs.
	//
	// Minted at `init` and preserved across a rebuild by `installation
	// import`, because a re-minted salt breaks the chain continuity on
	// exactly the machine that most needs it -- the same failure RFC 0017
	// found for the installation id (RFC 0025 decision 10).
	//
	// The consequence is deliberate and worth stating where the field is:
	// the digest detects drift on **one machine over time**, which is the
	// audit question, and is not comparable across machines. An unsalted
	// digest would be comparable and would also be brute-forceable, since
	// the input is a handful of ports and booleans.
	AttestationSalt string `yaml:"attestation_salt" json:"attestation_salt,omitempty"`

	// Stopped is the operator's `morzer stop`, and nil while the product is
	// meant to run (RFC 0040). State rather than a file in /run, because a
	// reboot is the one event it has to survive: boot and the update timer
	// read it and leave the product down until `morzer start` clears it.
	Stopped *Stop `yaml:"stopped,omitempty" json:"stopped,omitempty"`

	// Crypto is the floor of each cryptographic purpose (RFC 0076 §5.3),
	// nil while every purpose is in its lowest mode.
	Crypto *Crypto `yaml:"crypto,omitempty" json:"crypto,omitempty"`
}

// Stop is when and why an operator took the product down, and which release
// was current then.
type Stop struct {
	At          Time    `yaml:"at" json:"at"`
	Reason      string  `yaml:"reason,omitempty" json:"reason,omitempty"`
	OperationID string  `yaml:"operation_id" json:"operation_id"`
	Release     Version `yaml:"release" json:"release"`
}

// Describe is the line every reader of a stop prints:
// "stopped by the operator since <time>: <reason>".
func (s Stop) Describe() string {
	line := "stopped by the operator since " + s.At.UTC().Format(time.RFC3339)
	if s.Reason != "" {
		line += ": " + s.Reason
	}
	return line
}

// BackupSinceStop reports whether a backup taken at at was taken since the
// operator's stop: stopped, at a known time, and taken at or after it. One that
// also holds the product's data holds it as the stop left it, so its age is not
// staleness: the backup timer skips a stopped product (RFC 0040 decision 4) and
// the services it captures have not run since. Anything else -- no stop, a stop
// with no time, a backup before it -- is false.
//
// ponytail: a `config set` or `secret set` stored during the stop is newer than
// the backup and not counted; compare with the state's last write if it matters.
func (i Installation) BackupSinceStop(at Time) bool {
	return i.Stopped != nil && !i.Stopped.At.IsZero() && !at.Before(i.Stopped.At.Time)
}

// UpdateConfig is the operator's arrangement for learning about releases.
type UpdateConfig struct {
	// Check enables *unprompted* update checking -- the `doctor` check and
	// the `status` line. Default false, and absent means false.
	//
	// Off by default because a check contacts the vendor's registry, which
	// reveals an IP, a timestamp and by inference an installed version. For
	// a product whose customers chose self-hosting, turning that on for
	// them would be a phone-home nobody agreed to.
	//
	// It does *not* gate `morzer update --check`. An operator typing that
	// command is the consent, and refusing a direct instruction because a
	// persisted flag is false would be the manager arguing with the person
	// running it. See CheckAllowed.
	Check bool `yaml:"check" json:"check,omitempty"`

	// ManagerCheck enables the unprompted check for a newer *manager* --
	// the `manager.version` doctor check -- and is the `manager.check`
	// setting (RFC 0046 decision 2). Its own consent rather than Check's,
	// because it asks GitHub, a party other than the vendor Check consents
	// to. Absent means false, and an older manager reads past it.
	ManagerCheck bool `yaml:"manager_check,omitempty" json:"manager_check,omitempty"`

	// PruneReleases ends every update that succeeds with the release prune
	// a sandbox runs, honouring retention.releases, and is the
	// `update.prune_releases` setting (#718). Off by default: on a
	// production machine retention is the operator's decision, and this is
	// how one who made it has it applied unattended.
	PruneReleases bool `yaml:"prune_releases,omitempty" json:"prune_releases,omitempty"`

	// Channel is a mutable reference this deployment follows.
	//
	// A different operation from checking, not a spelling of it: a check
	// enumerates version tags and picks the highest admissible one, which is
	// what an operator wants from a stable repository. A channel is one
	// reference that moves -- `oci://registry.example/demo/bundle:dev` --
	// and enumeration structurally cannot follow one, because the tag is not
	// a version and the versions behind it are not tags anybody lists.
	//
	// Empty means no channel, which is the default and the only state a
	// machine reaches without someone saying otherwise.
	Channel string `yaml:"channel" json:"channel,omitempty"`

	// AutoApply installs what the channel offers, without a human.
	//
	// Only what passes the gate: the release must declare that a failure
	// cannot end needing a database restore, and the installation must
	// require signatures. Everything else is fetched, staged and notified
	// rather than silently skipped -- see domain.AssessUnattended.
	//
	// Absent means off, and the refusal that enforces the signature
	// requirement lives in Installation.Validate, so it fires wherever the
	// state is written rather than at the tick that would have acted.
	AutoApply bool `yaml:"auto_apply" json:"auto_apply,omitempty"`

	// Schedule is when the update timer ticks, as the supervisor's own
	// expression -- a systemd `OnCalendar` line. Empty takes the
	// supervisor's default, a daily tick at a quiet hour.
	//
	// **This is the maintenance window** (RFC 0016 decision 12, refined by
	// 25). An operator who wants updates only on Sunday mornings writes
	// that expression here; a sandbox that should follow `main` within
	// minutes writes `*:0/5`. Stored verbatim and rendered verbatim, so
	// systemd is still the thing expressing the window -- what decision 12
	// rejected was a second mechanism translated into this one.
	//
	// A drop-in is not an equivalent: `OnCalendar=` in a drop-in adds a
	// trigger rather than replacing one, so it widens the window it was
	// meant to narrow. That was the documented route before this field.
	Schedule string `yaml:"schedule" json:"schedule,omitempty"`

	// RandomizedDelay is the update timer's spread: each tick waits a random
	// time up to this long. Nil takes the mode's default, 1800 seconds in
	// production and none on a sandbox (RFC 0016 decision 26); a pointer,
	// because an operator's `0` means none and is not the same as unset
	// (decision 31).
	RandomizedDelay *Duration `yaml:"randomized_delay,omitempty" json:"randomized_delay,omitempty"`
}

// DefaultUpdateRandomizedDelay is the update timer's spread in production
// when the installation sets none.
const DefaultUpdateRandomizedDelay = 30 * time.Minute

// UpdateRandomizedDelay resolves the update timer's spread.
func (i Installation) UpdateRandomizedDelay() time.Duration {
	switch {
	case i.Update.RandomizedDelay != nil:
		return i.Update.RandomizedDelay.Duration()
	case i.IsDev():
		return 0
	default:
		return DefaultUpdateRandomizedDelay
	}
}

// FollowsChannel reports whether a channel is configured.
func (u UpdateConfig) FollowsChannel() bool { return strings.TrimSpace(u.Channel) != "" }

// CheckAllowed reports whether an update check may contact the registry.
//
// explicit is true when an operator asked for one by name. The distinction is
// the whole of the phone-home policy: unprompted paths honour the setting,
// and a typed command is its own authorisation.
func (u UpdateConfig) CheckAllowed(explicit bool) bool { return explicit || u.Check }

// NotifyConfig is where operation outcomes are reported off the machine.
type NotifyConfig struct {
	// Targets each receive every forwarded event. A failure to deliver
	// never changes an operation's outcome -- see ports.Notifier.
	Targets []NotifyTargetConfig `yaml:"targets" json:"targets,omitempty"`
}

// HasTargets reports whether anything is configured to be told.
func (n NotifyConfig) HasTargets() bool { return len(n.Targets) > 0 }

// NotifyTargetConfig is one endpoint that receives events.
//
// The shape mirrors BackupTargetConfig, with one addition it needs and backup
// targets do not: a target's endpoint may *be* its credential. A Slack or Teams
// incoming-webhook URL is a bearer token spelled as a path, so putting it in
// URL would leak it into this file, into `doctor` output, and into an
// installation export beside a recovery key.
type NotifyTargetConfig struct {
	// Name identifies the target in diagnostics. Required when URLSecret is
	// used, because there is then nothing else safe to print.
	Name string `yaml:"name,omitempty" json:"name,omitempty"`

	// URL is the endpoint, when the endpoint carries no credential.
	// Exclusive with URLSecret.
	URL string `yaml:"url,omitempty" json:"url,omitempty"`

	// URLSecret names a secret holding the whole endpoint URL, for
	// services that spell the credential as a path. Exclusive with URL.
	URLSecret string `yaml:"url_secret,omitempty" json:"url_secret,omitempty"`

	// Credentials names a secret holding a credential document, whose
	// header value is sent with the request. A name rather than the value,
	// for the reason BackupTargetConfig.Credentials records.
	Credentials string `yaml:"credentials,omitempty" json:"credentials,omitempty"`

	// MinLevel is the lowest check severity this target receives, one of
	// "warn" or "error". Empty means "error".
	//
	// Per target and defaulting to the quiet end because warnings fire on
	// every `doctor` run until they are fixed, and deduplication is
	// deliberately out of scope. An operator who wants rotation reminders
	// asks for them on the target that should carry them.
	MinLevel string `yaml:"min_level,omitempty" json:"min_level,omitempty"`
}

// Endpoint reports how this target's URL is obtained, and validates that
// exactly one of the two forms is used.
func (t NotifyTargetConfig) Endpoint() (secretName string, direct string, err error) {
	hasURL := strings.TrimSpace(t.URL) != ""
	hasSecret := strings.TrimSpace(t.URLSecret) != ""

	switch {
	case hasURL && hasSecret:
		return "", "", ValidationError(nil,
			"a notify target sets both url and url_secret").
			WithHint("use url_secret when the URL itself is a credential, url otherwise")
	case hasSecret:
		// Trimmed, not raw. The presence check above trims, so
		// `url_secret: " chat "` passed validation and was then looked
		// up under a name with spaces in it -- a target silently
		// dropped for a secret that exists.
		return strings.TrimSpace(t.URLSecret), "", nil
	case hasURL:
		return "", strings.TrimSpace(t.URL), nil
	default:
		return "", "", ValidationError(nil,
			"a notify target sets neither url nor url_secret")
	}
}

// Validate reports what is wrong with this target, if anything.
//
// Checked when the installation is loaded or saved rather than only at wiring
// time. A target that fails to build is *dropped* with a log line, so an
// installation carrying a contradictory one would keep reporting itself
// healthy while the notifications an operator arranged silently never arrive.
func (t NotifyTargetConfig) Validate() error {
	if _, _, err := t.Endpoint(); err != nil {
		return err
	}
	if strings.TrimSpace(t.URLSecret) != "" && strings.TrimSpace(t.Name) == "" {
		return ValidationError(nil,
			"a notify target using url_secret must set a name").
			WithHint("diagnostics cannot print the URL in that case, so the " +
				"name is the only thing left to identify it by")
	}
	switch strings.ToLower(strings.TrimSpace(t.MinLevel)) {
	case "", "warn", "warning", "error":
	default:
		return ValidationError(nil,
			"notify target %q has min_level %q", t.Label(), t.MinLevel).
			WithHint("use warn or error; empty means error")
	}
	return nil
}

// Label is what diagnostics may print about this target.
//
// Never the URL when it came from a secret: the whole reason that form exists
// is that the URL is the credential.
//
// Nor a password in the URL: `notify target add` refuses one, but a target
// written by hand before the command existed may carry it, and every message
// that names a target names it by this.
func (t NotifyTargetConfig) Label() string {
	if t.Name != "" {
		return t.Name
	}
	if strings.TrimSpace(t.URLSecret) != "" {
		return "(url from secret " + t.URLSecret + ")"
	}
	return RedactURLCredentials(t.URL)
}

// UnparseableURL stands in for a URL RedactURLCredentials cannot vouch for.
const UnparseableURL = "(a reference that does not parse, withheld in case it carries a password)"

// RedactURLCredentials removes the password from a URL's userinfo, keeping the
// username. ports.RedactRefCredentials says why and where it runs; it lives
// here so a domain type can name itself safely.
//
// A URL that does not parse and has an @ in it comes back as UnparseableURL,
// and so does one with a scheme and no host whose first segment holds an @:
// `https:////user:pass@host`, `https:/user:pass@host` and
// `https:user:pass@host` all parse with no userinfo and the password in the
// path.
func RedactURLCredentials(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.Contains(trimmed, "@") {
		return trimmed
	}
	u, err := url.Parse(trimmed)
	switch {
	case err != nil:
		return UnparseableURL
	case u.User != nil:
		u.User = url.User(u.User.Username())
		return u.String()
	case u.Scheme != "" && u.Host == "":
		rest := strings.TrimLeft(trimmed[len(u.Scheme)+1:], "/")
		if first, _, _ := strings.Cut(rest, "/"); strings.Contains(first, "@") {
			return UnparseableURL
		}
	}
	return trimmed
}

// BackupConfig is the operator's backup arrangement beyond the local disk.
type BackupConfig struct {
	// Targets are pushed to, in order, after every backup is verified.
	//
	// Several are allowed and each is pushed to. An operator who configured
	// two targets wants two copies, so one of them failing fails the backup
	// -- see the push step, which is where that is enforced.
	Targets []BackupTargetConfig `yaml:"targets" json:"targets,omitempty"`
}

// BackupTargetConfig is one place backups are kept.
type BackupTargetConfig struct {
	// URL is where, as file://, ssh:// or s3://.
	URL string `yaml:"url" json:"url"`

	// Credentials names a secret holding the credential document for this
	// target. Empty for file://, which needs none.
	//
	// A name rather than the values: this file is a report an operator reads
	// and `morzer doctor` prints, and a bucket key in it would be a bucket
	// key in every support ticket. The values live in the encrypted secret
	// state, which is also what carries them into an export -- and therefore
	// to the rebuilt machine that has to reach the target to recover.
	Credentials string `yaml:"credentials,omitempty" json:"credentials,omitempty"`

	// PrefixOnly says the target is never read at its root, only under the
	// installation's prefix (RFC 0062 decision 3). A credential limited to
	// that prefix cannot list the root, and the backups an older manager
	// left there are then not read or pruned.
	PrefixOnly bool `yaml:"prefix_only,omitempty" json:"prefix_only,omitempty"`

	// Proxies are what every request to the target goes through, tried in
	// order, each the first to carry a connection keeping it (RFC 0066).
	// Never connected to directly once one is set.
	Proxies []string `yaml:"proxies,omitempty" json:"proxies,omitempty"`

	// ProxyCredentials names, for the proxy at the same position, a secret
	// holding `user:password`. An empty entry, or none, means that proxy
	// takes no login.
	ProxyCredentials []string `yaml:"proxy_credentials,omitempty" json:"proxy_credentials,omitempty"`
}

// HasTargets reports whether any off-machine copy is configured.
func (b BackupConfig) HasTargets() bool { return len(b.Targets) > 0 }

// Policy is operator-set behaviour that overrides release defaults. These are
// decisions about *this machine*, so they live with the installation rather
// than the release.
type Policy struct {
	// RequireSignature refuses any bundle that is not signed. Checksum
	// verification always happens; this raises the bar.
	RequireSignature bool `yaml:"require_signature" json:"require_signature"`

	// AllowUnencryptedDisk lets secrets render where the disk is checked and
	// found unencrypted: a Mac with FileVault off (RFC 0055 decision 5), or
	// Windows with BitLocker off (RFC 0079 decision 5). A
	// setting, not a flag, because the renders that matter run with nobody
	// there to pass one; setting it is a journalled downgrade.
	AllowUnencryptedDisk bool `yaml:"allow_unencrypted_disk,omitempty" json:"allow_unencrypted_disk,omitempty"`

	// SigningKeys are the public keys a bundle's signatures must verify
	// against: a bare line is a minisign key, and `<suite>:<base64>` a key
	// of that suite (RFC 0078 row 17). Each suite is checked over its own
	// keys, and require_signature means a minisign one.
	//
	// They live with the installation rather than with the release for the
	// obvious reason: a bundle naming the key that may sign it would be a
	// bundle authorising itself. This is the operator saying whose releases
	// this machine will install.
	SigningKeys []string `yaml:"signing_keys" json:"signing_keys,omitempty"`

	// RetainReleases and RetainBackups override manifest retention when
	// non-zero. An operator with a small disk should not have to edit a
	// vendor's manifest.
	RetainReleases int `yaml:"retain_releases" json:"retain_releases,omitempty"`
	RetainBackups  int `yaml:"retain_backups" json:"retain_backups,omitempty"`

	// RetainPreUpdateBackups is how many of the newest pre-update backups
	// retention keeps past RetainBackups. Zero is the default, 3. They were
	// all kept, forever, until a machine updating every ten minutes kept a
	// full backup per update (RFC 0001 decision 21).
	RetainPreUpdateBackups int `yaml:"retain_pre_update_backups" json:"retain_pre_update_backups,omitempty"`

	// RetainAttestations is how many of the newest statements this machine
	// keeps. Zero keeps them all, as before it existed (RFC 0049).
	RetainAttestations int `yaml:"retain_attestations" json:"retain_attestations,omitempty"`

	// RetainAttestationsRemote is how many of its newest statements this
	// installation keeps on each backup target. Zero removes nothing from
	// any target, as before it existed (RFC 0082 decision 6).
	RetainAttestationsRemote int `yaml:"retain_attestations_remote" json:"retain_attestations_remote,omitempty"`

	// RetainOperations is how many finished facts runs the operation
	// journal keeps. Zero keeps DefaultRetentionOperations; every other
	// operation is kept whatever it says (#719).
	RetainOperations int `yaml:"retain_operations" json:"retain_operations,omitempty"`

	// RetainOperationsArchive is how many months back from the current one
	// the journal's archive keeps: a segment of an earlier month is removed.
	// Zero keeps the whole archive (#720).
	RetainOperationsArchive int `yaml:"retain_operations_archive" json:"retain_operations_archive,omitempty"`

	// SkipBackupBeforeUpdate turns off the pre-update backup for every
	// update on this installation.
	//
	// Named for the unsafe direction on purpose. It was BackupBeforeUpdate,
	// where the zero value -- a field absent from a hand-edited file, a
	// record written before the field existed -- meant "do not back up",
	// and the one place a missing bool decides something is the one place
	// it must not decide that. Now absence means the backup is taken.
	//
	// Recorded in the journal when it applies, so an incident review can
	// see the choice was made rather than defaulted into.
	SkipBackupBeforeUpdate bool `yaml:"skip_backup_before_update" json:"skip_backup_before_update,omitempty"`

	// StaleBackupAfter is when `doctor` starts warning that the last
	// backup is too old.
	//
	// Zero means unset, not "never warn", and every reader resolves it
	// through DefaultStaleBackupAfter. `status` used to read it directly
	// and skip the problem when it was zero, so the two commands gave
	// different answers about the same backup on any installation that
	// predates the field -- migrations do not fill defaults in.
	StaleBackupAfter Duration `yaml:"stale_backup_after" json:"stale_backup_after,omitempty"`

	// BackupSchedule is when scheduled backups run, as the supervisor's own
	// expression -- a systemd `OnCalendar` line. Empty takes the
	// supervisor's default.
	//
	// **Here rather than nowhere, which is where it used to live.** It
	// arrived as an `init` flag and was written straight into a unit file,
	// so nothing on the machine remembered it: every later reconciliation
	// rendered the default, and an unrelated `config set` silently moved an
	// operator's maintenance window. A value the manager re-renders has to
	// be a value the manager stores.
	//
	// In Policy because that is what Policy is -- the operator's
	// arrangement with the manager, as opposed to what the vendor
	// declared -- and it puts the schedule beside StaleBackupAfter, which
	// is the same kind of decision about the same subject. It also makes it
	// settable, which it never was.
	BackupSchedule string `yaml:"backup_schedule" json:"backup_schedule,omitempty"`

	// SkipScheduledBackups says this machine's backups are not this
	// manager's job (RFC 0030 row 4). The backup service and timer are then
	// not generated at all, and a reconciliation removes them.
	//
	// Named for the unsafe direction, as SkipBackupBeforeUpdate is, and for
	// the same reason: absence must mean the backups happen. A field missing
	// from a hand-edited file, or from a record written before it existed,
	// is a machine that gets a backup timer.
	//
	// **Not a second spelling of `systemctl disable`, which RFC 0030 row 1
	// made durable in the same change.** This decides whether the unit
	// exists; disabling decides whether an existing unit runs. An
	// installation that declares this is reproduced by `init --repair` and
	// travels in `installation describe`, which is what the host's own
	// tools cannot do -- and it is why answering row 1 first mattered:
	// while `disable` was being silently undone, this would have been a
	// second switch with different behaviour and no way to tell which was
	// in force.
	//
	// It does not mean "take no backups". `morzer backup` still works, and
	// a backup that exists is still expected to reach a target.
	SkipScheduledBackups bool `yaml:"skip_scheduled_backups" json:"skip_scheduled_backups,omitempty"`

	// DoctorSchedule is when the scheduled `doctor` runs, as the
	// supervisor's own calendar expression (RFC 0043 §5.4). Empty means the
	// supervisor's default. Rendered into `OnCalendar=` as BackupSchedule
	// is, and bounded the same way.
	DoctorSchedule string `yaml:"doctor_schedule" json:"doctor_schedule,omitempty"`

	// SkipScheduledDoctor removes the doctor timer, which otherwise exists
	// whenever a notify target is configured (RFC 0043 decision 4).
	// Negative for the reason SkipScheduledBackups is: a field missing from
	// a hand-edited state file must mean the timer runs.
	SkipScheduledDoctor bool `yaml:"skip_scheduled_doctor" json:"skip_scheduled_doctor,omitempty"`

	// FleetSchedule is when the fleet row is published, and the facts
	// refreshed before it, as the supervisor's own calendar expression
	// (#470). Empty means DefaultFleetSchedule. Rendered into `OnCalendar=`
	// as DoctorSchedule is, and bounded the same way.
	FleetSchedule string `yaml:"fleet_schedule" json:"fleet_schedule,omitempty"`

	// FleetInterval is the fleet timer's period, as a Go duration of at
	// least MinFleetInterval, in place of FleetSchedule: never both (RFC
	// 0070 decision 20). Empty means the timer runs on the calendar.
	FleetInterval string `yaml:"fleet_interval" json:"fleet_interval,omitempty"`

	// FleetIntervalMin and FleetIntervalMax hold a document's fleet.interval
	// (§5.4); empty is the default. They never bound FleetInterval.
	FleetIntervalMin string `yaml:"fleet_interval_min" json:"fleet_interval_min,omitempty"`
	FleetIntervalMax string `yaml:"fleet_interval_max" json:"fleet_interval_max,omitempty"`

	// FleetHeartbeat is the longest an unchanged fleet row is left on a
	// target, as a Go duration of at least MinFleetInterval (#723). Empty
	// is the interval: every run writes the row. A machine's own, which no
	// document sets.
	FleetHeartbeat string `yaml:"fleet_heartbeat,omitempty" json:"fleet_heartbeat,omitempty"`

	// MetricsTextfile is the node exporter's textfile directory, which the
	// metrics timer and the scheduled `doctor` write into (RFC 0047). Empty
	// means no export. It is written into a unit's ExecStart= line, so
	// ValidateMetricsTextfile bounds what it may hold.
	MetricsTextfile string `yaml:"metrics_textfile" json:"metrics_textfile,omitempty"`
}

// ValidateMetricsTextfile refuses a directory that could not be written into a
// unit as one argument: it must be absolute and clean, and hold no whitespace,
// quote or backslash, no `%`, which systemd reads as a specifier, and no `$`,
// which it expands as a variable. Whether it
// exists is the setting's question, at the moment it is set.
func ValidateMetricsTextfile(raw string) error {
	if raw == "" {
		return nil
	}
	if !filepath.IsAbs(raw) || filepath.Clean(raw) != raw {
		return ValidationError(nil, "the metrics directory %q is not an absolute, clean path", raw).
			WithHint("name the node exporter's textfile directory, such as /var/lib/prometheus/node-exporter")
	}
	// Windows separates a path with backslashes, and its task's arguments
	// carry them as written; Task Scheduler expands a %VAR% in them as
	// systemd does a % specifier (RFC 0079 p4#11).
	forbidden, unit, job, chars := "\"'\\%$", "a systemd unit", "unit", "whitespace, quotes, backslashes, % or $"
	if filepath.Separator == '\\' {
		forbidden, unit, job, chars = "\"'%$", "a scheduled task", "task", "whitespace, quotes, % or $"
	}
	if strings.ContainsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(forbidden, r)
	}) {
		return ValidationError(nil, "the metrics directory %q holds a character %s cannot carry", raw, unit).
			WithHint("it is written into the metrics %s's command line; choose a path without %s", job, chars)
	}
	return nil
}

// ValidateBackupSchedule refuses a schedule that could not safely be rendered.
//
// **Not a calendar parser.** Whether `Mon *-*-* 04:00:00` is a valid expression
// is the supervisor's question, and answering it here would mean this package
// carrying systemd's grammar and disagreeing with it at the first version that
// extends it. So the supervisor is asked instead, at the doors an operator
// types into (`ports.Supervisor.ValidateSchedule`, from `config set` and
// `init`), and this bounds only what any value must be to be rendered at all.
//
// What this refuses is the shape that is not a schedule at all. The value is
// rendered into `OnCalendar=` in a root-owned unit file, and it used to arrive
// only from argv at `init`. Persisting it means every later reconciliation
// reads it back out of the manager's state file instead -- so it is rendered
// again and again by a path that never revisits the door it came in through,
// and a value that got into that file by any means at all (an older binary, a
// restored or migrated state, an edit of the file itself) is rendered as it
// stands. A newline in it is a second directive in that unit, and `Unit=` in a
// [Timer] section names what the timer starts: a way to schedule something as
// root from a configuration field. Bounding it at the boundary is the same rule
// every other value that leaves this manager follows.
func ValidateBackupSchedule(raw string) error { return validateSchedule("a backup schedule", raw) }

// ValidateUpdateSchedule is ValidateBackupSchedule for the update timer, and
// for the same reason: it is the other value rendered into `OnCalendar=` from
// the state file.
func ValidateUpdateSchedule(raw string) error { return validateSchedule("an update schedule", raw) }

// ValidateDoctorSchedule is ValidateBackupSchedule for the doctor timer
// (RFC 0043 decision 8), the third value rendered into `OnCalendar=` from the
// state file.
func ValidateDoctorSchedule(raw string) error { return validateSchedule("a doctor schedule", raw) }

// ValidateFleetSchedule is ValidateBackupSchedule for the fleet timer, the
// fourth value rendered into `OnCalendar=` from the state file.
func ValidateFleetSchedule(raw string) error { return validateSchedule("a fleet schedule", raw) }

// DefaultFleetSchedule publishes on the hour. A fleet row reports it as the
// schedule of a machine that sets none, so an absent value never reads as
// unknown (#470).
const DefaultFleetSchedule = "*-*-* *:00:00"

// EffectiveFleetSchedule is the schedule the fleet timer runs on.
func (p Policy) EffectiveFleetSchedule() string {
	if s := strings.TrimSpace(p.FleetSchedule); s != "" {
		return s
	}
	return DefaultFleetSchedule
}

// LocalFleetInterval is the machine's own fleet.interval, zero when the timer
// runs on the calendar or the value is not one Validate takes.
func (p Policy) LocalFleetInterval() time.Duration {
	if d, err := time.ParseDuration(p.FleetInterval); err == nil && d >= MinFleetInterval {
		return d
	}
	return 0
}

// FleetIntervalBounds are a document's fleet.interval's bounds.
func (p Policy) FleetIntervalBounds() (lo, hi time.Duration) {
	lo = max(intervalBound(p.FleetIntervalMin, DefaultFleetIntervalMin, MinFleetInterval), MinFleetInterval)
	return lo, intervalBound(p.FleetIntervalMax, DefaultFleetIntervalMax, MinFleetInterval)
}

// FleetIntervalInForce is the fleet timer's period as it holds now: the
// applied document's, held to its bounds, in place of whichever the machine
// sets (RFC 0070 §5.2), and the machine's own fleet.interval otherwise. Zero
// is the calendar.
func (i Installation) FleetIntervalInForce() IntervalInForce {
	lo, hi := i.Policy.FleetIntervalBounds()
	if d, bound, ok := i.Sync.documentInterval(i.Sync.recorded().FleetInterval, lo, hi); ok {
		return IntervalInForce{Name: fleetIntervalName, Value: d, Document: true, Bound: bound}
	}
	return IntervalInForce{Name: fleetIntervalName, Value: i.Policy.LocalFleetInterval()}
}

// FleetHeartbeatInForce is the longest the fleet timer leaves an unchanged row
// on a target (#723): fleet.heartbeat, while the timer runs on an interval
// shorter than it. Zero otherwise, and every run writes the row: on the
// calendar, with no heartbeat set, or with one no longer than the interval.
func (i Installation) FleetHeartbeatInForce() time.Duration {
	beat, err := time.ParseDuration(i.Policy.FleetHeartbeat)
	every := i.FleetIntervalInForce().Value
	if err != nil || !i.FleetTimerExists() || every <= 0 || beat <= every {
		return 0
	}
	return beat
}

// IntervalsInForce are the three intervals a document may set, as they hold
// now, in the order the row names them.
func (i Installation) IntervalsInForce() []IntervalInForce {
	return []IntervalInForce{i.Sync.SyncIntervalInForce(), i.Sync.SyncHintIntervalInForce(), i.FleetIntervalInForce()}
}

// FleetTimerExists is whether the fleet timer is installed: while a backup
// target, or a git sync.target, gives the row somewhere to go (RFC 0069
// decision 8).
func (i Installation) FleetTimerExists() bool { return i.Backup.HasTargets() || i.Sync.Git() }

// tooLongForATask lists the interval fields set longer than MaxTaskInterval:
// each one a timer ticks on, or the most a document may set it to.
func tooLongForATask(i Installation) []string {
	var out []string
	for _, f := range []struct{ field, value string }{
		{"policy.fleet_interval", i.Policy.FleetInterval},
		{"policy.fleet_interval_max", i.Policy.FleetIntervalMax},
		{"sync.interval", i.Sync.Interval},
		{"sync.interval_max", i.Sync.IntervalMax},
	} {
		if d, err := time.ParseDuration(f.value); err == nil && d > MaxTaskInterval {
			out = append(out, f.field)
		}
	}
	return out
}

// ValidateIntervalBounds checks each bound a document's intervals are held
// within, as `config set` and Validate both ask it of a whole installation:
// a duration, a minimum no lower than its floor for the target kind
// (decision 6), and no higher than its maximum. One problem per field.
func ValidateIntervalBounds(i Installation) map[string]string {
	problems := map[string]string{}
	for _, b := range []struct {
		min, max, minName, maxName string
		floor                      time.Duration
		defMin, defMax             time.Duration
		floorFor                   string
	}{
		{i.Sync.IntervalMin, i.Sync.IntervalMax, "sync.interval_min", "sync.interval_max", i.Sync.MinInterval(),
			DefaultSyncIntervalMin, DefaultSyncIntervalMax, "the floor for this sync.target"},
		{i.Sync.HintIntervalMin, i.Sync.HintIntervalMax, "sync.hint_interval_min", "sync.hint_interval_max",
			MinSyncHintInterval, DefaultSyncHintIntervalMin, DefaultSyncHintIntervalMax, "sync.hint_interval's floor"},
		{i.Policy.FleetIntervalMin, i.Policy.FleetIntervalMax, "fleet.interval_min", "fleet.interval_max",
			MinFleetInterval, DefaultFleetIntervalMin, DefaultFleetIntervalMax, "fleet.interval's floor"},
	} {
		lo, hi := b.defMin, b.defMax
		if b.min != "" {
			d, err := time.ParseDuration(b.min)
			switch {
			case err != nil:
				problems[b.minName] = "is not a duration"
				continue
			case d < b.floor:
				problems[b.minName] = fmt.Sprintf("is shorter than %s, %s", b.floor, b.floorFor)
				continue
			}
			lo = d
		}
		if b.max != "" {
			d, err := time.ParseDuration(b.max)
			if err != nil {
				problems[b.maxName] = "is not a duration"
				continue
			}
			hi = d
		}
		if lo > hi {
			problems[b.minName] = fmt.Sprintf("%s is longer than %s %s", lo, b.maxName, hi)
		}
	}
	return problems
}

// ValidateUpdateRandomizedDelay refuses a spread the timer cannot render. It
// renders whole seconds, so 500ms would run with no delay while `status`
// reported one.
func ValidateUpdateRandomizedDelay(d Duration) error {
	if d.Duration()%time.Second != 0 {
		return ValidationError(nil, "the update delay must be whole seconds, and %s is not", d)
	}
	return nil
}

func validateSchedule(what, raw string) error {
	// The raw value, before any trim. This guard runs on load and on save,
	// where `raw` *is* what gets rendered -- so trimming first and scanning
	// the copy asked the question about a string nobody stores. A leading
	// newline vanished into the trim, passed, and arrived at `OnCalendar=`
	// intact, where it opens a second directive: `Unit=` in a [Timer]
	// section names what the timer starts, so that is a way to schedule
	// something else as root from a hand-edited configuration field.
	//
	// The input doors trim before they call this, so an operator who pastes
	// a value with a stray newline at the end still gets a schedule rather
	// than a refusal. What arrives here untrimmed did not come through them.
	for _, r := range raw {
		if r == '\n' || r == '\r' || unicode.IsControl(r) {
			return ValidationError(nil, "%s is one line", what).
				WithHint("it is rendered into a systemd unit, where a second " +
					"line is a second directive; use an OnCalendar " +
					"expression such as `Mon *-*-* 04:00:00`")
		}
	}

	// Blank is the default, however long, because the renderer trims it and
	// writes the default instead. Anything else is rendered as it stands, so
	// the bound is on `raw`: a trimmed copy let a value padded past it
	// through.
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	if len(raw) > maxScheduleLen {
		return ValidationError(nil, "%s is at most %d characters",
			what, maxScheduleLen).
			WithHint("OnCalendar expressions are short; " +
				"`morzer doctor` reports a unit systemd will not load")
	}
	return nil
}

// maxScheduleLen bounds what reaches the unit file. Generous against any
// real expression and far short of a payload.
const maxScheduleLen = 200

// DefaultStaleBackupAfter is how old the newest backup may be before it is
// worth telling somebody.
//
// Named rather than repeated, because it was repeated: `DefaultPolicy` wrote it
// and `doctor` fell back to it, and `status` had a third opinion -- no warning
// at all -- for any installation whose value was zero. One constant is what
// makes "the most recent backup is too old" one fact instead of three.
const DefaultStaleBackupAfter = 48 * time.Hour

// DefaultPolicy is what `init` writes. Safe defaults, explicitly opted out of
// rather than silently absent.
func DefaultPolicy() Policy {
	return Policy{
		RequireSignature: false,
		StaleBackupAfter: Duration(DefaultStaleBackupAfter),
	}
}

// PublicURL is the canonical address of the product, or empty when no domain
// was configured.
func (i Installation) PublicURL() string {
	if len(i.Domains) == 0 {
		return ""
	}
	d := i.Domains[0]
	if strings.Contains(d, "://") {
		return d
	}
	return "https://" + d
}

// ValidateDomains checks a domain list as `config set installation.domains`
// takes it (RFC 0042 decision 6): each entry a host name or an `https://` URL,
// none empty, none twice. Not part of Validate, because `init` has always
// accepted any string and an installation created that way must still load.
func ValidateDomains(domains []string) error {
	seen := make(map[string]bool, len(domains))
	for _, d := range domains {
		if err := validateDomain(d); err != nil {
			return err
		}
		// Without case, as DNS compares them.
		key := strings.ToLower(d)
		if seen[key] {
			return Usage("domain %q is listed twice", d)
		}
		seen[key] = true
	}
	return nil
}

func validateDomain(d string) error {
	if d == "" {
		return Usage("a domain in the list is empty").
			WithHint("separate domains with single commas; " +
				"`morzer config unset installation.domains` clears the list")
	}
	if !strings.Contains(d, "://") {
		if !isHostName(d) {
			return Usage("domain %q is not a host name", d).
				WithHint("a port or a path needs the URL form, https://%s", d)
		}
		return nil
	}
	u, err := url.Parse(d)
	if err != nil || u.Scheme != "https" || u.User != nil || !isHostName(u.Hostname()) {
		return Usage("domain %q is not an https:// URL with a host name", d).
			WithHint("give a bare host name, or https://<host>[:port][/path]")
	}
	return nil
}

var hostLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

func isHostName(s string) bool {
	if net.ParseIP(s) != nil {
		return true
	}
	if s == "" || len(s) > 253 {
		return false
	}
	for label := range strings.SplitSeq(s, ".") {
		if !hostLabel.MatchString(label) {
			return false
		}
	}
	return true
}

// RetentionReleases resolves the effective release retention: installation
// policy wins over the manifest, per the precedence rules.
func (i Installation) RetentionReleases(m Manifest) int {
	if i.Policy.RetainReleases > 0 {
		return i.Policy.RetainReleases
	}
	if m.Retention.Releases > 0 {
		return m.Retention.Releases
	}
	return DefaultRetentionReleases
}

// RetentionBackups resolves the effective backup retention.
func (i Installation) RetentionBackups(m Manifest) int {
	if i.Policy.RetainBackups > 0 {
		return i.Policy.RetainBackups
	}
	if m.Retention.Backups > 0 {
		return m.Retention.Backups
	}
	return DefaultRetentionBackups
}

// RetentionPreUpdateBackups resolves how many pre-update backups retention
// keeps. The manifest has no say: what a failed update needs to recover from
// is the operator's arrangement, not the vendor's.
func (i Installation) RetentionPreUpdateBackups() int {
	if i.Policy.RetainPreUpdateBackups > 0 {
		return i.Policy.RetainPreUpdateBackups
	}
	return DefaultRetentionPreUpdateBackups
}

// DefaultRetentionPreUpdateBackups is the number of pre-update backups kept
// when the installation sets none.
const DefaultRetentionPreUpdateBackups = 3

// RetentionOperations is how many finished facts runs the journal keeps.
func (i Installation) RetentionOperations() int {
	if i.Policy.RetainOperations > 0 {
		return i.Policy.RetainOperations
	}
	return DefaultRetentionOperations
}

// DefaultRetentionOperations is the number of finished facts runs the journal
// keeps when the installation sets none: about three and a half days of a run
// every five minutes (#719).
const DefaultRetentionOperations = 1000

// Validate checks the installation is internally consistent. Called after
// loading, so a hand-edited installation.yaml fails loudly at the start of an
// operation rather than halfway through it.
func (i Installation) Validate() error {
	var v validationErrors

	if i.SchemaVersion == 0 {
		v.add("schema_version", "is required")
	} else if i.SchemaVersion > InstallationSchemaVersion {
		return IncompatibleError(nil,
			"installation was written by a newer manager (schema %d, this manager reads %d)",
			i.SchemaVersion, InstallationSchemaVersion).
			WithHint("upgrade the manager; state migrations only run forward")
	}
	// Empty is valid and means "created before schema 9"; anything else has
	// to be a well-formed name. This is a grammar check, not an existence
	// check -- the domain cannot know which runtimes exist, and the one that
	// is well-formed and wrong is refused by the adapter before any operation
	// runs.
	//
	// It earns its place on a different argument than tidiness: this value is
	// read out of a file an operator may have hand-edited, and it is printed
	// back in error messages. A name carrying control characters is a terminal
	// escape in a diagnostic, which is the same shape as the bounds on fleet
	// rows and attested text.
	if i.Runtime != "" && !ValidRuntimeName(i.Runtime) {
		v.add("runtime", "is not a usable runtime name: lower-case letters, digits "+
			"and hyphens, starting with a letter, at most 32 characters")
	}
	// Only a hand edit, or code that set the old field, gets here: the
	// migration to 18 empties it. Ignored, it would read as the base files.
	if i.SchemaVersion >= profilesSchemaVersion && i.Profile != "" {
		v.add("profile", "was replaced by `profiles`, a list, at schema %d", profilesSchemaVersion)
	}
	// The same bounds the manifest puts on them, checked again here for the
	// same reason the backup schedule is: this file is hand-editable, and
	// the values reach an adapter's argv. A grammar, never a meaning -- what
	// the keys are for is the adapter's answer.
	for _, key := range sortedStringKeys(i.RuntimeOptions) {
		if !optionName.MatchString(key) {
			v.add("runtime_options",
				"%q is not a usable option name: lower-case letters, digits "+
					"and underscores, starting with a letter, at most 32 characters", key)
			continue
		}
		if err := ValidateSingleLine(i.RuntimeOptions[key], maxRuntimeOptionLen); err != nil {
			v.add("runtime_options."+key, "%s", AsError(err).Message)
		}
	}
	if i.ID == "" {
		v.add("id", "is required")
	}
	if i.Product == "" {
		v.add("product", "is required")
	} else if err := ValidateProductName(i.Product); err != nil {
		v.add("product", "%s", AsError(err).Message)
	}
	validateSources(i.Sources, &v)
	for idx, target := range i.Notify.Targets {
		if err := target.Validate(); err != nil {
			v.add(fmt.Sprintf("notify.targets[%d]", idx), "%s", AsError(err).Message)
		}
	}
	// Checked here as well as at `config set`, and this is the check that
	// matters. The setting path is one way in; the other is somebody
	// editing installation.yaml, which is the path the value's whole reason
	// for being bounded describes -- it is rendered into `OnCalendar=` in a
	// root-owned unit file, where a second line is a second directive. A
	// guard that only covered the command would have been a guard over the
	// door somebody was not coming through.
	if err := ValidateBackupSchedule(i.Policy.BackupSchedule); err != nil {
		v.add("policy.backup_schedule", "%s", AsError(err).Message)
	}
	if err := ValidateUpdateSchedule(i.Update.Schedule); err != nil {
		v.add("update.schedule", "%s", AsError(err).Message)
	}
	if err := ValidateDoctorSchedule(i.Policy.DoctorSchedule); err != nil {
		v.add("policy.doctor_schedule", "%s", AsError(err).Message)
	}
	if err := ValidateFleetSchedule(i.Policy.FleetSchedule); err != nil {
		v.add("policy.fleet_schedule", "%s", AsError(err).Message)
	}
	// The fleet timer runs on one of the two (RFC 0070 decision 20).
	if i.Policy.FleetInterval != "" {
		if d, err := time.ParseDuration(i.Policy.FleetInterval); err != nil || d < MinFleetInterval {
			v.add("policy.fleet_interval", "is not a duration of at least %s", MinFleetInterval)
		}
		if i.Policy.FleetSchedule != "" {
			v.add("policy.fleet_interval", "is set beside policy.fleet_schedule; the fleet timer runs on one")
		}
	}
	if i.Policy.FleetHeartbeat != "" {
		if d, err := time.ParseDuration(i.Policy.FleetHeartbeat); err != nil || d < MinFleetInterval {
			v.add("policy.fleet_heartbeat", "is not a duration of at least %s", MinFleetInterval)
		}
	}
	// Task Scheduler repeats a task at most every 31 days, so on Windows no
	// interval a timer ticks on may be longer (RFC 0079 p4#30).
	if filepath.Separator == '\\' {
		for _, field := range tooLongForATask(i) {
			v.add(field, "is longer than 31 days, the longest Task Scheduler repeats a task at")
		}
	}
	bounds := ValidateIntervalBounds(i)
	for _, field := range sortedStringKeys(bounds) {
		// The state's own path: fleet.interval_min is policy.fleet_interval_min.
		v.add(strings.Replace(field, "fleet.", "policy.fleet_", 1), "%s", bounds[field])
	}
	if err := ValidateMetricsTextfile(i.Policy.MetricsTextfile); err != nil {
		v.add("policy.metrics_textfile", "%s", AsError(err).Message)
	}

	// An unknown mode is refused rather than read as production. A typo --
	// `mode: development` -- would otherwise produce a machine that looks
	// like a sandbox in its own state file and behaves like a production
	// host, which is the one misreading with no visible symptom.
	if i.Mode != "" && !i.Mode.Valid() {
		v.add("mode", "unknown mode %q (%s, or absent for production)",
			i.Mode, joinModes())
	}

	// Unattended apply hands the vendor unattended root: hooks run as root,
	// and an update runs the target bundle's migrate hook. Refused where it
	// is written, in the same shape as require_signature above -- a machine
	// that accepts the setting and then refuses to act on every tick is
	// worse than one that refuses the setting.
	// The rules `config set` keeps, for state edited by hand: sync on
	// with nothing to follow, as auto-apply with no signature required
	// below, and an interval no timer can tick on (RFC 0057 §5.5).
	if i.Sync.Enabled && (i.Sync.Target == "" || len(i.Sync.Authority) == 0) {
		v.add("sync.enabled", "needs sync.target and sync.authority, or there is nothing to follow")
	}
	if err := i.Sync.Authority.Check(); err != nil {
		v.add("sync.authority", "%s", strings.TrimPrefix(AsError(err).Message, "sync.authority "))
	}
	if i.Sync.Interval != "" {
		if d, err := time.ParseDuration(i.Sync.Interval); err != nil || d < i.Sync.MinInterval() {
			v.add("sync.interval", "is not a duration of at least %s", i.Sync.MinInterval())
		}
	}
	// A git target's tick asks the repository whether its ref moved, which
	// is what a hint is for: one that silently did nothing would be worse
	// than a refusal (RFC 0069 decision 7).
	if i.Sync.Git() {
		for _, key := range i.Sync.HintsSet() {
			v.add(key, "is not used with a git sync.target, whose timer checks the repository's ref itself")
		}
	}
	if i.Sync.Hint != "" && ValidateSyncHint(i.Sync.Hint) != nil {
		v.add("sync.hint", "is not a DNS name with at least two labels")
	}
	if i.Sync.HintInterval != "" {
		if d, err := time.ParseDuration(i.Sync.HintInterval); err != nil || d < MinSyncHintInterval {
			v.add("sync.hint_interval", "is not a duration of at least %s", MinSyncHintInterval)
		}
	}
	if i.Sync.HintSpread != "" {
		if d, err := time.ParseDuration(i.Sync.HintSpread); err != nil || d < 0 {
			v.add("sync.hint_spread", "is not a duration of at least 0s")
		}
	}
	if i.Sync.HintResolver != "" && ValidateSyncHintResolver(i.Sync.HintResolver) != nil {
		v.add("sync.hint_resolver", "is not an https:// URL with a host and no login")
	}

	switch i.Sync.AllowRelease {
	case "", AllowReleaseOff:
	case AllowReleaseGated, AllowReleaseUngated:
		// A release moved from elsewhere is only one a pinned key signed,
		// fetched from the channel the operator consented to contact
		// (RFC 0068 decision 4).
		if !i.Policy.RequireSignature || !HasMinisignKey(i.Policy.SigningKeys) {
			v.add("sync.allow_release", "needs policy.require_signature with a minisign signing key")
		}
		if i.Update.Channel == "" || !i.Update.Check {
			v.add("sync.allow_release", "needs update.channel and update.check, which staging a release contacts")
		}
	default:
		v.add("sync.allow_release", "is not off, gated or ungated")
	}
	switch i.Sync.AllowIntervals {
	case "", AllowIntervalsOff, AllowIntervalsBounded:
	default:
		v.add("sync.allow_intervals", "is not off or bounded")
	}
	switch i.Sync.AllowManager {
	case "", AllowManagerOff, AllowManagerOn:
	default:
		v.add("sync.allow_manager", "is not off or on")
	}

	if i.Update.AutoApply && !i.Policy.RequireSignature {
		v.add("update.auto_apply",
			"needs policy.require_signature, because it hands the vendor "+
				"unattended root on this machine")
	}

	// The signing block is validated for shape and never for presence. An
	// installation with no key at all is every machine that predates schema
	// 6, and refusing those would refuse to load the state it is meant to
	// migrate (RFC 0028 §5.6). What is checked is that a *recorded*
	// predecessor is usable: an entry with no key names a signer nobody can
	// check against, and a verifier walking the list would report "unknown
	// signer" for a machine whose history is right there.
	if line := i.Signing.PQKey; line != "" {
		if key, err := ParsePublicKey(line); err != nil {
			v.add("signing.pq_key", "%s", AsError(err).Message)
		} else if key.Suite != SuiteMLDSA65 {
			v.add("signing.pq_key", "is a %s key; the machine's is %s", key.Suite, SuiteMLDSA65)
		} else if key.String() != line {
			// Compared as written by doctor and the rotation, so a
			// key with space around it would read as another key.
			v.add("signing.pq_key", "must be the key alone, `%s:<base64>`", SuiteMLDSA65)
		}
	}
	for idx, prev := range i.Signing.PreviousKeys {
		field := fmt.Sprintf("signing.previous_keys[%d]", idx)
		if strings.TrimSpace(prev.Key) == "" {
			v.add(field+".key", "is required")
		}
		if prev.Reason != "" && !prev.Reason.Valid() {
			v.add(field+".reason", "unknown reason %q (%s, %s or %s)",
				prev.Reason, RetiredByRebuild, RetiredByRotation, RetiredByRepair)
		}
	}

	if i.Policy.RetainReleases < 0 {
		v.add("policy.retain_releases", "must not be negative")
	}
	if i.Policy.RetainBackups < 0 {
		v.add("policy.retain_backups", "must not be negative")
	}
	if i.Policy.RetainPreUpdateBackups < 0 {
		v.add("policy.retain_pre_update_backups", "must not be negative")
	}
	if i.Policy.RetainAttestations < 0 {
		v.add("policy.retain_attestations", "must not be negative")
	}
	if i.Policy.RetainAttestationsRemote < 0 {
		v.add("policy.retain_attestations_remote", "must not be negative")
	}
	if i.Policy.RetainOperations < 0 {
		v.add("policy.retain_operations", "must not be negative")
	}
	if i.Policy.RetainOperationsArchive < 0 {
		v.add("policy.retain_operations_archive", "must not be negative")
	}
	if d := i.Update.RandomizedDelay; d != nil {
		if err := ValidateUpdateRandomizedDelay(*d); err != nil {
			v.add("update.randomized_delay", "%s", AsError(err).Message)
		}
	}

	// An unsatisfiable policy is refused where it is written rather than
	// where it would be enforced. Requiring a signature with no key to check
	// it against would fail every operation with a message about bundles,
	// when the problem is one line of installation.yaml.
	switch {
	case i.Policy.RequireSignature && len(i.Policy.SigningKeys) == 0:
		v.add("policy.require_signature",
			"is set but policy.signing_keys is empty, so no bundle could ever satisfy it")
	case i.Policy.RequireSignature && !HasMinisignKey(i.Policy.SigningKeys):
		// A required signature is a minisign one until RFC 0078's P4: a
		// post-quantum signature is checked beside it, never instead.
		v.add("policy.require_signature",
			"is set but policy.signing_keys holds no minisign key, and a required signature is a minisign one")
	}
	for n, key := range i.Policy.SigningKeys {
		if strings.TrimSpace(key) == "" {
			v.add(fmt.Sprintf("policy.signing_keys[%d]", n), "is empty")
		}
	}

	// A target is checked where it is written, not where it is used. The
	// alternative is a typo that surfaces during the nightly backup weeks
	// later, in the one operation whose whole purpose is to still work.
	seen := make(map[string]bool, len(i.Backup.Targets))
	for n, t := range i.Backup.Targets {
		field := fmt.Sprintf("backup.targets[%d]", n)

		parsed, err := ParseBackupTarget(t.URL)
		if err != nil {
			v.add(field+".url", "%s", AsError(err).Message)
			continue
		}
		if seen[parsed.Canonical()] {
			// Two identical targets would be pushed to twice and
			// pruned twice, and the second pass would report
			// removing what the first already removed.
			v.add(field+".url", "is listed twice")
		}
		seen[parsed.Canonical()] = true
		checkProxies(&v, field, "proxies", parsed.Scheme, t.Proxies, t.ProxyCredentials)
	}
	if i.Sync.Target != "" || len(i.Sync.Proxy) > 0 || len(i.Sync.ProxyCredentials) > 0 {
		scheme := ""
		if parsed, err := ParseSyncTarget(i.Sync.Target); err == nil {
			scheme = parsed.Scheme
		}
		checkProxies(&v, "sync", "proxy", scheme, i.Sync.Proxy, i.Sync.ProxyCredentials)
	}
	i.Crypto.validate(&v)

	return v.err()
}

// Time wraps time.Time to guarantee RFC3339 UTC in every serialised form.
// Mixed timezones in a journal make incident timelines needlessly hard to
// read, and the journal is the artifact an operator reaches for first.
type Time struct {
	time.Time
}

func NewTime(t time.Time) Time { return Time{t.UTC().Truncate(time.Second)} }

func (t Time) MarshalText() ([]byte, error) {
	if t.IsZero() {
		return []byte(""), nil
	}
	return []byte(t.UTC().Format(time.RFC3339)), nil
}

func (t *Time) UnmarshalText(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" {
		*t = Time{}
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return ValidationError(err, "invalid timestamp %q", s).
			WithHint("timestamps are RFC3339, e.g. 2026-08-03T00:00:00Z")
	}
	*t = Time{parsed.UTC()}
	return nil
}
