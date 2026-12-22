package domain

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// APIVersion identifies the manifest schema. It is the first of the three
// independently versioned contracts in the spec: what the manager can read.
type APIVersion string

const (
	APIVersionV1Alpha1 APIVersion = "selfhost/v1alpha1"
)

// SupportedAPIVersions is embedded in `morzer version --json` so a bundle
// author can check compatibility without trial and error. Ordered oldest
// first.
var SupportedAPIVersions = []APIVersion{APIVersionV1Alpha1}

// DeprecatedAPIVersions maps a still-readable but stale api_version to the
// warning shown when it is encountered. The spec requires reading every
// previously published version until explicit deprecation; this is where that
// promise is kept.
var DeprecatedAPIVersions = map[APIVersion]string{}

// DeprecationWarning reports whether this manifest's api_version is
// deprecated, and the message to show the operator when it is.
//
// Computed on demand rather than at parse time so every consumer that meets a
// manifest -- update resolving a bundle, `release verify` in a vendor's CI --
// asks the same question of the same map, and none of them can forget to look
// at a field the loader forgot to fill.
func (m Manifest) DeprecationWarning() (string, bool) {
	warning, deprecated := DeprecatedAPIVersions[m.APIVersion]
	return warning, deprecated
}

// RuntimesMinManagerVersion is the manager release that added `runtimes:`.
//
// A bundle written with it is refused outright by anything older, because
// strict decoding makes an unknown field fatal -- so a manifest using it has to
// declare this as its `compatibility.min_manager_version` or the vendor's
// customer gets a report about a typo instead of an upgrade requirement (RFC
// 0018 decision 1). Kept beside FieldRemovalRelease so the whole migration's
// clock reads in one place: the new spelling arrives here and the old one stops
// being read there.
const RuntimesMinManagerVersion = "0.3.0"

// FieldRemovalRelease is the release that stops reading the fields
// DeprecatedFields reports.
//
// A deprecation without one is a word in a document: it tells a vendor that
// something will happen and gives them nothing to plan against.
//
// **DeprecatedFields currently reports none**, so this names no live
// deprecation: `runtime:` was its only member and stopped being read in 0.3.0
// (RFC 0023 decision 23), which is one release earlier than this constant ever
// said, because the grace period it promised turned out never to have existed.
// The value is what the next deprecated field would target.
//
// That there is one value for all of them is a single-member design, and it is
// only visibly so now that the member is gone: two fields deprecated in
// different releases cannot share it. Left as it is deliberately -- the shape
// to choose is the next deprecation's to force, and guessing it with nothing to
// deprecate is how a mechanism gets built for a caller that never arrives.
const FieldRemovalRelease = "0.4.0"

// FieldDeprecation is a manifest field this manager still reads and will stop
// reading at FieldRemovalRelease.
//
// Separate from DeprecatedAPIVersions because a field cannot be a map key: an
// api_version is deprecated by its value, and a field is deprecated by being
// written at all, which only the manifest itself can answer.
type FieldDeprecation struct {
	// Field is spelled the way the vendor spelled it, for the same reason
	// Validate's paths are: naming `runtimes.compose.files` to somebody
	// whose manifest says `runtime.files` sends them looking for a block
	// that is not there.
	Field string

	// Replacement is what to write instead. Nothing here enforces that it
	// is set -- the type cannot -- but a deprecation naming no successor is
	// a complaint rather than an instruction, and the tests that read
	// Message assert it is there.
	Replacement string
}

// Message is the sentence shown to whoever met the manifest. One sentence,
// carrying all three things they need: what is deprecated, when it stops being
// read, and what to write instead.
func (f FieldDeprecation) Message() string {
	return fmt.Sprintf("`%s` is deprecated and will stop being read in %s; use %s",
		f.Field, FieldRemovalRelease, f.Replacement)
}

// DeprecatedFields reports the deprecated fields this manifest actually uses.
//
// **There are none.** `runtime:` was the only one and is no longer read at all
// (RFC 0023 decision 23) -- a field that is refused is not deprecated, it is
// gone, and reporting it here would offer a vendor a grace period the loader
// will not honour.
//
// The mechanism is kept rather than deleted with its member. It is RFC 0018's,
// it is the only field-level deprecation machinery this manifest has, and the
// next field to need one would otherwise rebuild it -- differently, which is
// how one manifest comes to have two ways of saying the same thing. What keeps
// it honest with nothing to report is the test that drives it with a synthetic
// deprecation; without that, an empty registry is an untested one.
func (m Manifest) DeprecatedFields() []FieldDeprecation {
	return nil
}

// UndeclaredSchemaWarning reports a release that migrates with a service and
// declares no database_schema_produces (RFC 0033 decision 4).
//
// A container has no descriptor to report a schema on, so the declaration is
// the only way the installed schema becomes known; without it every schema
// check on the installation is skipped. A warning and never a refusal: the
// bundle installs, and refusing it would fail bundles that install today.
func (m Manifest) UndeclaredSchemaWarning() (string, bool) {
	if m.Compatibility.DatabaseSchemaProduces > 0 {
		return "", false
	}
	for _, step := range m.Operations[OpMigrate] {
		if step.Kind == OperationKindRuntimeService {
			return fmt.Sprintf("migrate runs the service %q, which cannot report the "+
				"schema it leaves, and compatibility.database_schema_produces is not "+
				"declared: the installed schema stays unknown, so rollback and update "+
				"skip their schema checks", step.Service), true
		}
	}
	return "", false
}

// UnknownProviders reports each provider name this manager has no
// implementation of, one sentence per field.
//
// The names were never read: one implementation of each capability exists, and
// it ran whatever the manifest said, so `secrets: {name: vault}` ran sops-age.
// The authoring commands refuse what this reports and `init` and `update` only
// warn, because a release already installed has run on that implementation all
// along, and refusing it at load would strand a running installation over a
// word. The runtime is not here: which runtimes a manager drives is the wired
// adapter's answer, checked against the installation rather than the bundle.
func (m Manifest) UnknownProviders() []string {
	var problems []string
	for _, p := range []struct{ field, name, have string }{
		{"secrets", m.Providers.Secrets.Name, "sops-age"},
		{"backup", m.Providers.Backup.Name, "hooks"},
		{"health", m.Providers.Health.Name, "http"},
	} {
		if p.name != "" && p.name != p.have {
			problems = append(problems, fmt.Sprintf(
				"providers.%s.name is %q, and this manager has only %s", p.field, p.name, p.have))
		}
	}
	return problems
}

const KindApplicationRelease = "application-release"

// Manifest is the typed release contract. Field order follows the spec's
// document order so the struct reads like the YAML it decodes.
type Manifest struct {
	APIVersion APIVersion `yaml:"api_version" json:"api_version"`
	Kind       string     `yaml:"kind" json:"kind"`

	Metadata  Metadata  `yaml:"metadata" json:"metadata"`
	Providers Providers `yaml:"providers" json:"providers"`

	// Runtime is the Compose-shaped block, and it is deprecated.
	//
	// Kept readable rather than replaced. RFC 0023 §4.1 specified a
	// replacement and argued it on the strength of landing "before the
	// first tag"; 0.1.0 and 0.2.0 are cut, and under strict decoding a
	// replacement makes `runtime:` an unknown field -- so every bundle
	// already built would stop parsing to buy a tidier surface.
	// DeclaredRuntimes folds it into Runtimes[LegacyRuntimeName] on read.
	//
	// Carries no `omitempty`, which would be the obvious way to stop a
	// `runtimes:`-only release announcing an empty `"runtime": {}`: it does
	// nothing on a struct field. Backup and Bundle below reach for
	// `omitzero` for exactly that reason, and this one does not follow them
	// because a deprecated block that disappears from `release show --json`
	// is harder to notice than one that shows up empty.
	Runtime RuntimeSpec `yaml:"runtime" json:"runtime"`

	// Runtimes is the runtime dimension: which runtimes this release
	// supports, and what each is declared with.
	//
	// A release declaring one installs only where that runtime is present,
	// and a release declaring two carries both sets with the vendor owning
	// their equivalence -- the manager asserts nothing about it and must
	// not pretend to (RFC 0023 decision 4).
	Runtimes      Runtimes                  `yaml:"runtimes" json:"runtimes,omitempty"`
	Requirements  Requirements              `yaml:"requirements" json:"requirements"`
	Parameters    map[string]ParameterSpec  `yaml:"parameters" json:"parameters,omitempty"`
	Images        map[string]ImageSpec      `yaml:"images" json:"images"`
	Configuration []ConfigurationFile       `yaml:"configuration" json:"configuration"`
	Secrets       SecretsSpec               `yaml:"secrets" json:"secrets"`
	Operations    map[string]OperationSteps `yaml:"operations" json:"operations"`

	// Tasks are commands an operator runs by name, as distinct from the
	// operations above, which the manager runs at points in the lifecycle
	// (RFC 0035). omitempty, so a release without any announces nothing in
	// `release show --json`.
	Tasks map[string]TaskSpec `yaml:"tasks" json:"tasks,omitempty"`

	// Preflight are checks the release ships, run beside the manager's own
	// before an operation changes the deployment, and in `doctor` (RFC 0045).
	Preflight map[string]PreflightCheck `yaml:"preflight" json:"preflight,omitempty"`

	// Boot are commands the release runs at a named stage of host boot, in
	// the order each stage runs them (RFC 0075). A list, since that order
	// means something (decision 6).
	Boot []BootStepSpec `yaml:"boot" json:"boot,omitempty"`

	// omitzero rather than omitempty: omitempty does not omit an empty
	// struct, so every release -- including the ones written before this
	// section existed -- grew a `"backup": {}` in `release show --json`,
	// announcing a section the manifest never declared to whatever parses
	// that output. omitzero keeps the struct (a pointer would make
	// `m.Backup.Volumes` a nil dereference for every caller) and omits it
	// when the vendor declared nothing.
	Backup BackupSpec `yaml:"backup" json:"backup,omitzero"`

	// Bundle describes the *artefact*, not the host it installs on.
	//
	// A separate block from `requirements` deliberately: everything in that
	// one -- architectures, OS, tools, memory, disk -- says what the machine
	// must provide. This says what the bundle itself is, and a reader
	// looking for "how big is this thing" should not have to find it among
	// the host's obligations.
	//
	// omitzero for the same reason Backup carries it: an empty struct is not
	// omitted by omitempty, so every release without one would announce a
	// `"bundle": {}` in `release show --json`.
	Bundle BundleSpec `yaml:"bundle" json:"bundle,omitzero"`

	// Managed names what a desired-state document an authority publishes
	// may change (RFC 0057 §5.6). Absent, nothing is: a release opts in
	// name by name, because only the vendor knows which values are safe to
	// take from elsewhere.
	//
	// A pointer, so a block written empty is still a block: an older
	// manager refuses `managed: {}` as it refuses a full one, so the floor
	// applies to it too.
	Managed *ManagedSpec `yaml:"managed" json:"managed,omitempty"`

	// Published names the task whose output is this machine's facts,
	// published to the authority it follows (RFC 0057 §5.10). Absent,
	// nothing is. A pointer for the reason Managed is one.
	Published *PublishedSpec `yaml:"published" json:"published,omitempty"`

	Health        HealthSpec                `yaml:"health" json:"health"`
	Compatibility Compatibility             `yaml:"compatibility" json:"compatibility"`
	Retention     Retention                 `yaml:"retention" json:"retention"`
	Extensions    map[string]map[string]any `yaml:"extensions" json:"extensions,omitempty"`
}

// DeclaredRuntimes returns the runtimes this release supports.
//
// It no longer reads the deprecated `runtime:` block: that block stopped being
// read in 0.3.0 (RFC 0023 decision 23), and Validate refuses a manifest
// carrying it, so a legacy bundle is answered by a refusal naming the
// migration rather than by a fold nothing announces.
//
// Derived on every call rather than normalised once into a field, and that is
// worth keeping now that there is nothing to fold. The first version of this
// stored the synthesis in ApplyDefaults, which made it a snapshot: anything
// that touched the block afterwards was silently ignored, and `Validate`
// called without ApplyDefaults checked an empty map -- so a `runtime.files`
// entry of `/etc/passwd` passed validation. A path-escape check that holds
// only when another method ran first is not a check.
func (m Manifest) DeclaredRuntimes() Runtimes {
	return m.Runtimes
}

// ProfileNames is every deployment profile this release declares, sorted and
// deduplicated across its runtimes.
//
// One implementation because there are three callers -- the `init` wizard's
// question, `release show`, and the synthetic profile `release verify
// --render-check` renders with -- and each of them read
// `Manifest.Runtime.Profiles` directly. That field stopped being read in 0.3.0
// (decision 23), so all three silently answered "no profiles" for every bundle
// written in the current spelling: an empty list is also what a release with no
// profiles looks like, so none of them failed, they just stopped being right.
//
// A union across runtimes rather than one runtime's, because a profile is the
// operator's choice of topology and the manifest is what says which exist. A
// release whose runtimes disagree about profiles is the vendor's to reconcile,
// and offering the smaller set would hide the disagreement rather than surface
// it.
func (m Manifest) ProfileNames() []string {
	seen := map[string]bool{}
	for _, decl := range m.DeclaredRuntimes() {
		for name := range decl.Profiles {
			seen[name] = true
		}
	}
	out := slices.Sorted(maps.Keys(seen))
	return out
}

// ProfileNamesOn is ProfileNames less the profiles a runtime narrows away from
// platform, for a question that should offer only what it will accept (RFC
// 0055 decision 3).
func (m Manifest) ProfileNamesOn(platform string) []string {
	declared := m.DeclaredRuntimes()
	return slices.DeleteFunc(m.ProfileNames(), func(name string) bool {
		for _, decl := range declared {
			if runs, _ := decl.ProfileRunsOn(name, platform); !runs {
				return true
			}
		}
		return false
	})
}

// Narrowing is one runtime narrowing a profile to some platforms.
type Narrowing struct {
	Runtime   string
	Platforms []Platform
}

// ProfileNarrowing is every runtime that narrows the profile name, in sorted
// order, for the commands that show a release: two runtimes may narrow one
// name differently, and showing the first would hide the other.
func (m Manifest) ProfileNarrowing(name string) []Narrowing {
	declared := m.DeclaredRuntimes()
	var out []Narrowing
	for _, runtime := range declared.Names() {
		if only, ok := declared[runtime].Platforms[name]; ok {
			out = append(out, Narrowing{Runtime: runtime, Platforms: slices.Clone(only)})
		}
	}
	return out
}

// CombinableNames is every profile a runtime of this release lets run beside
// others, for `release show`, `release diff` and the synthetic render context.
//
// The runtimes in sorted order and each one's names in its own order, a name
// already seen skipped: with one runtime, exactly its `combinable`. Runtimes
// that disagree are not refused (RFC 0053 decision 18), as ProfileNames does
// not refuse them, and a selection is checked against the installation's own
// runtime.
func (m Manifest) CombinableNames() []string {
	declared := m.DeclaredRuntimes()
	var out []string
	for _, name := range declared.Names() {
		for _, profile := range declared[name].Combinable {
			if !slices.Contains(out, profile) {
				out = append(out, profile)
			}
		}
	}
	return out
}

type Metadata struct {
	Name        string  `yaml:"name" json:"name"`
	Version     Version `yaml:"version" json:"version"`
	Description string  `yaml:"description" json:"description,omitempty"`
	Vendor      string  `yaml:"vendor" json:"vendor,omitempty"`

	// ReleaseNotes is a bundle-relative path to what changed in this
	// release.
	//
	// Declared rather than found by convention, because every other path a
	// bundle ships is declared and existence-checked -- a declared-but-
	// missing file is a validation error. There is deliberately no fallback
	// to looking for RELEASE.md: a convention layered under a declaration
	// reintroduces exactly the ambiguity the declaration removes.
	ReleaseNotes string `yaml:"release_notes" json:"release_notes,omitempty"`

	// SupportURL is where an operator goes when something is wrong.
	//
	// The operator of a self-hosted product is not its vendor, and "where
	// do I get help" otherwise has no home. Surfaced by `status` and by a
	// failing `doctor` check -- deliberately not appended to every error
	// hint, which would put a vendor URL in every log line.
	SupportURL string `yaml:"support_url" json:"support_url,omitempty"`
}

// Provider selects a port implementation by name. New capabilities arrive as
// new provider names, never as changes to the core.
type Provider struct {
	Name    string     `yaml:"name" json:"name"`
	Version Constraint `yaml:"version" json:"version,omitempty"`
}

type Providers struct {
	Runtime Provider `yaml:"runtime" json:"runtime"`
	Secrets Provider `yaml:"secrets" json:"secrets"`
	Backup  Provider `yaml:"backup" json:"backup"`
	Health  Provider `yaml:"health" json:"health"`
}

type RuntimeSpec struct {
	Project  string              `yaml:"project" json:"project"`
	Files    []string            `yaml:"files" json:"files"`
	Profiles map[string][]string `yaml:"profiles" json:"profiles,omitempty"`
}

// ComposeFiles returns the file list for a deployment profile: the base files
// plus the profile's additions. An unknown profile is an error rather than a
// silent fallback to base -- deploying the wrong topology quietly is worse
// than refusing.
func (r RuntimeSpec) ComposeFiles(profile string) ([]string, error) {
	files := append([]string(nil), r.Files...)
	if profile == "" {
		return files, nil
	}
	extra, ok := r.Profiles[profile]
	if !ok {
		known := slices.Sorted(maps.Keys(r.Profiles))
		return nil, ValidationError(nil, "unknown deployment profile %q", profile).
			WithHint("profiles declared by this release: %s", strings.Join(known, ", "))
	}
	// A profile file already listed in `files` must not be passed twice:
	// Compose would merge it with itself and the operator would see
	// confusing duplicate-key diagnostics.
	for _, f := range extra {
		if !slices.Contains(files, f) {
			files = append(files, f)
		}
	}
	return files, nil
}

// RuntimeDecl is what one runtime needs from the bundle: the files it is
// declared with, and the extra files each deployment profile adds.
//
// One `files` field, not a differently named key per runtime. RFC 0023 §4.1
// sketched `units:` for Quadlet beside `files:` for Compose, and that sketch
// cannot be validated here: deciding which key is legal means asking which
// runtime this is, and a branch on a runtime's name above `internal/adapters`
// is what decision 7 forbids and `tools/runtimecheck` fails the build over.
// What the files *mean* is the adapter's to know -- a `.container` unit and a
// `compose.yaml` are both paths into the bundle from here.
type RuntimeDecl struct {
	// Files and each profile's are layered in order, and an entry may name
	// the platforms it is layered on (RFC 0080 decision 5).
	Files    []RuntimeFile            `yaml:"files" json:"files"`
	Profiles map[string][]RuntimeFile `yaml:"profiles" json:"profiles,omitempty"`

	// Combinable names the profiles that may run together, and the order
	// their files are layered in (RFC 0053 decisions 1 and 3). A selection
	// holds any of them plus at most one profile outside the list, so
	// alternatives such as `embedded` and `external-db` never deploy
	// together, and a release that declares none runs one profile at a
	// time, as before. The order is the vendor's: they know which overlay
	// should win a scalar two of them set.
	Combinable []string `yaml:"combinable,omitempty" json:"combinable,omitempty"`

	// Platforms narrows single profiles to the platforms they run on (RFC
	// 0055 decision 3). A profile listed here is refused on a platform it
	// does not name, wherever a selection is made or checked; one not listed
	// runs wherever the release does. It is for a profile such as a TUN one,
	// which on a Mac would route the engine's VM and look like success
	// (decision 10).
	Platforms map[string][]Platform `yaml:"platforms,omitempty" json:"platforms,omitempty"`

	// RunsOn narrows the platforms this runtime runs on (RFC 0084 decision
	// 1), for a release that runs Compose on Linux and launchd on a Mac.
	// Absent, it runs wherever its adapter and the release do. Not
	// `platforms`, which the profile map above holds, and not `on`, which
	// YAML 1.1 reads as true.
	RunsOn []Platform `yaml:"runs_on,omitempty" json:"runs_on,omitempty"`

	// Backup says what this runtime's installations keep (RFC 0084 decision
	// 7): `data: none` where the runtime holds no data, such as launchd
	// beside a Compose runtime that keeps a volume. The release-wide backup
	// keys do not apply to such a runtime.
	Backup *RuntimeBackup `yaml:"backup,omitempty" json:"backup,omitempty"`

	// Requirements holds the tools this runtime's installations need beside
	// the release-wide ones, such as the docker and compose a Compose
	// runtime was tested with, which launchd beside it never runs
	// (.telltale/logs/issue-697.md).
	Requirements *RuntimeRequirements `yaml:"requirements,omitempty" json:"requirements,omitempty"`

	// Options are settings this runtime understands and the manager does
	// not. They are carried, bounded and compared here, and never
	// interpreted: what `project` means is Compose's business, and a
	// manager that knew would be branching on a runtime's name to find out
	// (decision 7).
	//
	// Opaque rather than a field per setting, and that is the whole design.
	// A `project:` key beside `files:` would be one runtime's vocabulary in
	// the shape every runtime shares -- exactly what decision 10 took
	// `units:` out of -- and Quadlet's equivalent question ("what do the
	// units get called") has a different answer with a different name.
	//
	// The manager bounds the *shape*: keys are identifiers, values are one
	// line and short, because these reach an adapter's argv. Whether a key
	// is one this runtime has heard of is the adapter's answer, given by
	// Validate, because nothing up here can know the list.
	Options map[string]string `yaml:"options,omitempty" json:"options,omitempty"`
}

// FilesFor returns this runtime's files for a selection of deployment
// profiles on platform: the base files, then the one profile outside
// `combinable` if any, then the combinable ones in `combinable` order, less
// each file restricted to other platforms. A file already in the list is not
// added again.
//
// The same rule RuntimeSpec.ComposeFiles applies, and deliberately the same
// text: an unknown profile refuses rather than falling back to base, because
// deploying the wrong topology quietly is worse than stopping.
func (d RuntimeDecl) FilesFor(profiles []string, platform string) ([]string, error) {
	return d.filesFor(profiles, platform, "this release")
}

func (d RuntimeDecl) filesFor(profiles []string, platform, release string) ([]string, error) {
	// The selection is checked against no platform, so reading, stopping and
	// removing what runs work whatever the selection is. The files are the
	// host's: a file left out on this platform never made a service here,
	// so stopping and removing need nothing from it (RFC 0080 decision 10).
	selected, err := d.selection(profiles, "", release)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, f := range d.Files {
		if f.On(platform) {
			files = append(files, f.File)
		}
	}
	for _, profile := range selected {
		for _, f := range d.Profiles[profile] {
			if f.On(platform) && !slices.Contains(files, f.File) {
				files = append(files, f.File)
			}
		}
	}
	return files, nil
}

// Selection checks names against this declaration and returns them in the
// order FilesFor layers them (RFC 0053 decisions 3 and 4). The order names
// are given in does not count: two installations with the same parts deploy
// the same merge. A profile not made for platform, the GOOS the manager runs
// on, is refused here too (RFC 0055 decision 3); an empty platform checks
// none.
func (d RuntimeDecl) Selection(names []string, platform string) ([]string, error) {
	return d.selection(names, platform, "this release")
}

// selection is Selection with the release named in the hint on names that
// cannot run together, as `release 1.4.0` where the caller knows the version.
func (d RuntimeDecl) selection(names []string, platform, release string) ([]string, error) {
	if err := CheckProfileSelection(names); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(names))
	var outside []string
	for _, name := range names {
		seen[name] = true
		// Today's message and hint, unchanged (decision 4).
		if _, ok := d.Profiles[name]; !ok {
			known := slices.Sorted(maps.Keys(d.Profiles))
			return nil, ValidationError(nil, "unknown deployment profile %q", name).
				WithHint("profiles declared by this release: %s", strings.Join(known, ", "))
		}
		if runs, only := d.ProfileRunsOn(name, platform); platform != "" && !runs {
			return nil, ValidationError(nil, "profile %q does not run on %s", name, platform).
				WithHint("%s runs it on %s only", release, JoinPlatforms(only))
		}
		if !slices.Contains(d.Combinable, name) {
			outside = append(outside, name)
		}
	}
	if len(outside) > 1 {
		refusal := ValidationError(nil, "profiles %s cannot be deployed together", JoinAnd(outside))
		if len(d.Combinable) == 0 {
			return nil, refusal.WithHint("%s declares no profile combinable", release)
		}
		return nil, refusal.WithHint("%s lets these run beside one other profile: %s",
			release, strings.Join(d.Combinable, ", "))
	}
	out := outside
	for _, name := range d.Combinable {
		if seen[name] {
			out = append(out, name)
		}
	}
	return out, nil
}

// ProfileRunsOn reports whether the profile name runs on platform, and when it
// does not, the platforms runtimes.<name>.platforms narrows it to.
func (d RuntimeDecl) ProfileRunsOn(name, platform string) (bool, []Platform) {
	only, narrowed := d.Platforms[name]
	if !narrowed || slices.Contains(only, Platform(platform)) {
		return true, nil
	}
	return false, slices.Clone(only)
}

// Selections is every selection of profiles Selection accepts on platform,
// each in the order FilesFor layers it: none or one profile outside
// `combinable`, with each set of the combinable ones. A profile not made for
// platform is in none. Past limit selections it is instead each profile
// outside `combinable` with every combinable one, or the combinable ones alone
// when none is outside, and all is false (RFC 0074 decision 84).
func (d RuntimeDecl) Selections(platform string, limit int) (out [][]string, total int, all bool) {
	var outside, combinable []string
	for _, name := range slices.Sorted(maps.Keys(d.Profiles)) {
		if runs, _ := d.ProfileRunsOn(name, platform); runs && !slices.Contains(d.Combinable, name) {
			outside = append(outside, name)
		}
	}
	for _, name := range d.Combinable {
		if runs, _ := d.ProfileRunsOn(name, platform); runs {
			combinable = append(combinable, name)
		}
	}
	total = len(outside) + 1
	for range combinable {
		if total > math.MaxInt/2 {
			break // a count no release reaches, kept from overflowing
		}
		total *= 2
	}
	if total > limit {
		if len(outside) == 0 {
			return [][]string{combinable}, total, false
		}
		for _, name := range outside {
			out = append(out, append([]string{name}, combinable...))
		}
		return out, total, false
	}
	for _, first := range append([]string{""}, outside...) {
		for set := range 1 << len(combinable) {
			var s []string
			if first != "" {
				s = append(s, first)
			}
			for i, name := range combinable {
				if set&(1<<i) != 0 {
					s = append(s, name)
				}
			}
			out = append(out, s)
		}
	}
	return out, total, true
}

// CheckProfileSelection refuses what no release accepts: an empty entry, as in
// `xdns,`, or a name selected twice. Selection applies it too; `init` without
// a release has nothing else to check against.
func CheckProfileSelection(names []string) error {
	for i, name := range names {
		switch {
		case name == "":
			return ValidationError(nil, "an empty profile name in the selection")
		case slices.Contains(names[:i], name):
			return ValidationError(nil, "profile %q is selected twice", name)
		}
	}
	return nil
}

// JoinAnd names a list in a sentence: `a`, `a and b`, `a, b and c`.
func JoinAnd(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// LegacyRuntimeName is the runtime a manifest declares when it uses the old
// `runtime:` block and says nothing else.
//
// This is RFC 0023 §2.1's second expensive leak, and it is deliberately still
// here: `tools/runtimecheck` carries it in the inventory because the statement
// it makes is about history rather than about dispatch. A manifest written
// before `runtimes:` existed does declare Compose -- that is what the block
// meant -- and a manager that would not say so could not read a released
// bundle at all. It leaves when the legacy block does, and not before.
const LegacyRuntimeName = "compose"

// isZero reports whether the legacy block was written at all.
//
// Files and profiles rather than every field: a manifest may set `project:`
// alone -- that was the only way to name one before `runtimes.<name>.options`
// existed -- and reading that as "the legacy block was written" would refuse a
// release that declares `runtimes:` and nothing else. What it costs is that
// `runtime: {project: x}` beside `runtimes:` is ignored rather than refused,
// which the both-declared message cannot help with because there is no file
// list to move.
// isAbsent reports whether the deprecated block was written at all.
//
// Every field, not only the ones that declare a runtime. There used to be an
// isZero beside this asking the narrower question -- files or profiles -- back
// when the block was read and the question was what it declared. Decision 23
// refuses what a vendor wrote instead, and a block carrying only `project`
// declares nothing and still decides the namespace every volume lives in.
func (r RuntimeSpec) isAbsent() bool {
	return r.Project == "" && len(r.Files) == 0 && len(r.Profiles) == 0
}

// Runtimes maps a runtime's name to what that runtime is declared with.
//
// The keys are the declaration (RFC 0023 decision 8). `providers.runtime.name`
// is not the selector and cannot be: it is a single `Provider` beside
// `secrets` and `backup`, so it holds one value, and §4.1 requires a bundle to
// be able to declare two runtimes at once -- which decision 4's
// `--render-check` then renders both of.
type Runtimes map[string]RuntimeDecl

// Names returns the declared runtimes, sorted, so every message that lists
// them lists them in the same order.
func (r Runtimes) Names() []string {
	names := slices.Sorted(maps.Keys(r))
	return names
}

type OSRequirement struct {
	ID      string     `yaml:"id" json:"id"`
	Version Constraint `yaml:"version" json:"version,omitempty"`
}

type Requirements struct {
	Architectures []string `yaml:"architectures" json:"architectures,omitempty"`

	// Platforms are the operating systems the release has been made for
	// (RFC 0055 decision 2). Absent means Linux alone, so a release published
	// before the key existed is refused on a Mac until its vendor opts in:
	// the permissive side is the one enumerated (RFC 0010). A key of its own
	// rather than a value of OS, which lists the distributions a release was
	// tested on, only warns, and passes when empty.
	Platforms []Platform `yaml:"platforms" json:"platforms,omitempty"`

	OS     []OSRequirement       `yaml:"os" json:"os,omitempty"`
	Tools  map[string]Constraint `yaml:"tools" json:"tools,omitempty"`
	Memory ByteSize              `yaml:"memory" json:"memory,omitempty"`
	Disk   ByteSize              `yaml:"disk" json:"disk,omitempty"`

	// CPUs is the number of logical CPUs the release wants.
	//
	// Logical rather than physical cores, and a cgroup quota is honoured
	// where one is in force: those are the three things a machine can mean
	// by "how many CPUs", and the one that matters is how much parallelism
	// the product will actually get.
	CPUs int `yaml:"cpus" json:"cpus,omitempty"`

	// Ports are strings so one field covers both a literal `18080` and a
	// `"{{ .Parameters.http_port }}"`. Resolve them with
	// Manifest.ResolvePorts; reading them raw gives a template, not a
	// number.
	Ports []PortSpec `yaml:"ports" json:"ports,omitempty"`
}

// PortSpec is a port requirement: a literal, or a parameter reference.
//
// A distinct type rather than a bare string so YAML's `[18080]` decodes without
// quoting -- an existing manifest keeps working, and a vendor does not have to
// learn that a number must now be a string.
//
// Accepting the integer means accepting YAML's bases with it: `010` is octal
// and becomes port 8, `0x10` is hex and becomes port 16. Left alone for the
// same reason as ByteSize -- a zero-padded port is not a real spelling, and
// refusing integers would undo exactly what this type exists for -- and pinned
// by test so it is recorded rather than discovered.
type PortSpec string

func (p *PortSpec) UnmarshalYAML(unmarshal func(any) error) error {
	var n int
	if err := unmarshal(&n); err == nil {
		*p = PortSpec(strconv.Itoa(n))
		return nil
	}
	var s string
	if err := unmarshal(&s); err != nil {
		return fmt.Errorf("must be a port number or a {{ .Parameters.<name> }} reference")
	}
	*p = PortSpec(s)
	return nil
}

func (p PortSpec) MarshalJSON() ([]byte, error) { return json.Marshal(string(p)) }

func (p *PortSpec) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*p = PortSpec(s)
		return nil
	}
	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return fmt.Errorf("must be a port number or a {{ .Parameters.<name> }} reference")
	}
	*p = PortSpec(strconv.Itoa(n))
	return nil
}

type ConfigurationFile struct {
	Template string   `yaml:"template" json:"template"`
	Target   string   `yaml:"target" json:"target"`
	Mode     FileMode `yaml:"mode" json:"mode,omitempty"`

	// Platforms are the platforms the entry is rendered on, absent every one
	// the release runs on (RFC 0080 decision 11). Load and `release verify`
	// read the template whatever its platforms.
	Platforms []Platform `yaml:"platforms,omitempty" json:"platforms,omitempty"`
}

type SecretsSpec struct {
	Source   string `yaml:"source" json:"source"`
	RenderTo string `yaml:"render_to" json:"render_to"`
	Schema   string `yaml:"schema" json:"schema"`
}

// OperationKind distinguishes how a manifest-declared operation is executed.
// The two kinds have different failure semantics, which is why they are not
// collapsed into one "command" field.
type OperationKind string

const (
	// OperationKindRuntimeService runs a one-shot container from the
	// Compose project -- it sees the application network and secrets.
	OperationKindRuntimeService OperationKind = "runtime-service"
	// OperationKindHook runs an executable from the release directory on
	// the host, under the hook ABI.
	OperationKindHook OperationKind = "hook"
)

type OperationSpec struct {
	Kind    OperationKind `yaml:"kind" json:"kind"`
	Service string        `yaml:"service" json:"service,omitempty"`
	Command []string      `yaml:"command" json:"command,omitempty"`
	Timeout Duration      `yaml:"timeout" json:"timeout,omitempty"`

	// Restartable is the vendor's word that the restore hook, cut off
	// part way, may be run again from the start: it replaces what it
	// restores rather than adding to it. `restore --resume` then runs it
	// again instead of refusing. `restore` alone may declare it (RFC 0051
	// decisions 1 and 12).
	//
	// A pointer, because declared is not the same as absent: a manager
	// before RestartableRestoreMinManagerVersion refuses the key whatever
	// it holds, so `restartable: false` needs the floor too.
	Restartable *bool `yaml:"restartable" json:"restartable,omitempty"`

	// Platforms are the platforms the step runs on, absent every one the
	// release runs on. A hook runs on no Windows host yet, so a release
	// that runs there narrows its hooks off it (RFC 0079 decision 6).
	Platforms []Platform `yaml:"platforms" json:"platforms,omitempty"`
}

// IsRestartable is whether the step declares itself restartable.
func (o OperationSpec) IsRestartable() bool { return o.Restartable != nil && *o.Restartable }

// OperationSteps is one named operation: a single step, or, for `migrate`
// alone, several run in order.
//
// A first install that needs its migrations and then the application's own
// bootstrap -- system catalogues, a first administrator -- has two steps that
// must run in that order, before services start, on every install and update.
// A list is the shape rather than a second operation name such as
// `post_migrate`, because `operations` is a map an older manager decodes
// without complaint: it would accept the new key and never run it. A list under
// `migrate` is something it cannot decode, so declaring
// MigrateStepsMinManagerVersion makes it say so instead (RFC 0018 decision 1).
type OperationSteps []OperationSpec

// UnmarshalYAML accepts a mapping, one step, or a sequence of them.
//
// The shape is read first and only that shape decoded, so a typo inside a
// mapping arrives as the strict decoder's own "unknown field" with its
// position, not as the error from trying the other spelling.
func (o *OperationSteps) UnmarshalYAML(unmarshal func(any) error) error {
	var shape any
	if err := unmarshal(&shape); err != nil {
		return err
	}
	if _, isList := shape.([]any); isList {
		var many []OperationSpec
		if err := unmarshal(&many); err != nil {
			return err
		}
		*o = many
		return nil
	}
	var one OperationSpec
	if err := unmarshal(&one); err != nil {
		return err
	}
	*o = OperationSteps{one}
	return nil
}

// MarshalJSON writes one step as the object it always was, and several as a
// list, so `release show --json` is unchanged for every bundle that declares
// one.
func (o OperationSteps) MarshalJSON() ([]byte, error) {
	if len(o) == 1 {
		return json.Marshal(o[0])
	}
	return json.Marshal([]OperationSpec(o))
}

// MigrateStepsMinManagerVersion is the manager release that runs a list under
// `operations.migrate`. A bundle using one declares it as its
// `compatibility.min_manager_version`, so an older manager refuses it as too
// old rather than as a malformed operation.
const MigrateStepsMinManagerVersion = "0.4.0"

// RestartableRestoreMinManagerVersion is the manager release that reads
// `operations.restore.restartable`, which an older one refuses as an unknown
// field (RFC 0051 decision 12).
const RestartableRestoreMinManagerVersion = "0.14.0"

// CombinableProfilesMinManagerVersion is the manager release that reads
// `runtimes.<name>.combinable`, which an older one refuses as an unknown field
// (RFC 0053 decision 11).
const CombinableProfilesMinManagerVersion = "0.15.0"

// TextParametersMinManagerVersion is the manager release that reads a
// parameter of type `text`, which an older one refuses as an unknown type
// (RFC 0054 decision 12).
const TextParametersMinManagerVersion = "0.15.0"

// DesiredStateMinManagerVersion is the manager release that reads `managed`,
// which an older one refuses as an unknown field: the manifest is decoded
// strictly, so it is not ignored as RFC 0057 §5.6 supposed.
const DesiredStateMinManagerVersion = "0.16.0"

// FactsRefreshMinManagerVersion is the manager release that reads
// `published.refresh`, which an older one refuses as an unknown field (#353).
const FactsRefreshMinManagerVersion = "0.17.0"

// FactsRefreshEveryMinManagerVersion is the manager release that reads
// `published.refresh_every`, which an older one refuses as an unknown field
// (#647).
const FactsRefreshEveryMinManagerVersion = "0.24.0"

// Platform is an operating system a release can be made for, by the name Go
// gives it, which is what a manager compares it with.
type Platform string

const (
	PlatformLinux   Platform = "linux"
	PlatformDarwin  Platform = "darwin"
	PlatformWindows Platform = "windows"
)

// KnownPlatforms is every value `platforms` takes. `windows` joined in RFC
// 0079 decision 14; a release still runs on Linux alone unless it names
// another.
var KnownPlatforms = []Platform{PlatformLinux, PlatformDarwin, PlatformWindows}

// WindowsMinManagerVersion is the manager release that knows the `windows`
// platform, which an older one refuses as not a platform (RFC 0079 decision
// 14).
const WindowsMinManagerVersion = "0.27.0"

// StampLinesEnv is the variable that, set to 1, puts its time on every line the
// manager writes. A launchd job's plist sets it: launchd writes the output to
// the job's log as it comes, and nothing times a line there, as journald does
// on Linux (.telltale/logs/macos-host.md). A log record carries the time in its own
// field, so a JSON record stays one parseable line; every other line starts
// with it.
const StampLinesEnv = "MORZER_STAMP_LINES"

// PlatformsMinManagerVersion is the manager release that reads
// `requirements.platforms` and `runtimes.<name>.platforms`, which an older one
// refuses as unknown fields. RFC 0055 decision 15 named 0.16.0, the next minor
// then; 0.16 and 0.17 shipped first (.telltale/logs/macos-host.md).
const PlatformsMinManagerVersion = "0.18.0"

// DerivedValuesMinManagerVersion is the manager release whose configuration
// templates have `hash`, `pick`, `shuffle` and `intRange` (RFC 0065). An older
// one fails at the render, partway through `apply`; the floor makes it refuse
// the bundle as too new instead.
const DerivedValuesMinManagerVersion = "0.20.0"

// PlatformValuesMinManagerVersion is the manager release that gives a release
// the host's platform and architecture and the installation's runtime: in a
// configuration template, as `.Host` and `.Installation.Runtime`, and in a
// runtime file, as <PRODUCT>_PLATFORM and <PRODUCT>_ARCHITECTURE (RFC 0080
// decision 7). An older one fails a template at the render and leaves a
// variable unset; the floor makes it refuse the bundle as too new instead.
const PlatformValuesMinManagerVersion = "0.24.0"

// PlatformFilesMinManagerVersion is the manager release that reads a runtime
// file restricted to platforms, `{file: …, platforms: […]}`, and `platforms` on
// a configuration entry, which an older one cannot decode (RFC 0080 decision
// 16). P1's and P2's minor when both ship in one.
const PlatformFilesMinManagerVersion = "0.24.0"

// HookPlatformsMinManagerVersion is the manager release that reads `platforms`
// on an operation's step, a health check and a preflight check (RFC 0079
// decision 6).
const HookPlatformsMinManagerVersion = "0.27.0"

// NativeRuntimesMinManagerVersion is the first manager that reads a native
// runtime's service files and knows which platforms each runtime runs on (RFC
// 0074 decision 7). A native adapter reports it through what it reads of a
// bundle, since this package names no runtime. A release declaring it is
// refused a runtime that runs on none of its platforms, where one declaring
// less is judged as before (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, a runtime the release cannot
// run).
const NativeRuntimesMinManagerVersion = "0.24.0"

// RuntimePlatformsMinManagerVersion is the manager release that reads
// `runtimes.<name>.runs_on`, which an older one refuses as an unknown field,
// and counts a release's runtimes by platform at `init` (RFC 0084 decision
// 11).
const RuntimePlatformsMinManagerVersion = "0.25.0"

// RuntimeDataMinManagerVersion is the manager release that reads
// `runtimes.<name>.backup`, which an older one refuses as an unknown field
// (RFC 0084 decision 11). P1's minor, as both phases ship in one.
const RuntimeDataMinManagerVersion = "0.25.0"

// RuntimeToolsMinManagerVersion is the manager release that reads
// `runtimes.<name>.requirements`, which an older one refuses as an unknown
// field (.telltale/logs/issue-697.md).
const RuntimeToolsMinManagerVersion = "0.26.0"

// UnnamedRuntimesMinManagerVersion is the manager release that takes three or
// more runtimes with no `providers.runtime.name`, which an older one requires
// of any count but two (#899).
const UnnamedRuntimesMinManagerVersion = "0.28.0"

// RuntimeRequirements is what one runtime's installations need.
type RuntimeRequirements struct {
	// Tools add to the release's requirements.tools, and one of the same
	// name replaces the release's constraint for this runtime.
	Tools map[string]Constraint `yaml:"tools" json:"tools,omitempty"`
}

// RuntimeBackup is what one runtime's installations keep.
type RuntimeBackup struct {
	// Data is backup.data's one value, for this runtime alone.
	Data BackupData `yaml:"data" json:"data,omitempty"`
}

// ManagerBuilds is every platform/architecture a manager is released for: what
// `self-update` can fetch, and what `release verify --render-check` renders a
// template for (RFC 0080 decision 6). No Intel Mac (RFC 0055 decision 12);
// Windows on amd64 alone, for now (RFC 0079 decision 21).
var ManagerBuilds = []string{"linux/amd64", "linux/arm64", "darwin/arm64", "windows/amd64"}

// JoinPlatforms names platforms in a sentence, in the order given.
func JoinPlatforms(platforms []Platform) string {
	names := make([]string, len(platforms))
	for i, p := range platforms {
		names[i] = string(p)
	}
	return strings.Join(names, ", ")
}

// RunsOn is the platforms the release has been made for: what it declares, or
// Linux alone when it declares none.
func (r Requirements) RunsOn() []Platform {
	if len(r.Platforms) == 0 {
		return []Platform{PlatformLinux}
	}
	return slices.Clone(r.Platforms)
}

// PlatformRefusal is why release cannot run on platform, the GOOS the manager
// runs on, or nil. Its hint names the vendor's step, so a release nobody has
// opted in does not read as the manager's bug (RFC 0055 §9).
func (r Requirements) PlatformRefusal(platform, release string) error {
	if slices.Contains(r.RunsOn(), Platform(platform)) {
		return nil
	}
	declares := "it declares no requirements.platforms, which means linux alone"
	if len(r.Platforms) > 0 {
		declares = "its requirements.platforms lists " + JoinPlatforms(r.Platforms)
	}
	return IncompatibleError(nil, "%s is not made for %s", release, platform).
		WithHint("%s. Its vendor adds %s to that list once the release runs there", declares, platform)
}

// RuntimePlatforms is the platforms the release runs runtime on by its own
// word, in the release's order: requirements.platforms, narrowed by the
// runtime's runs_on when it writes one (RFC 0084 §5.1). Whether the runtime
// runs there at all is its adapter's answer, which this package does not know.
func (m Manifest) RuntimePlatforms(runtime string) []Platform {
	platforms := m.Requirements.RunsOn()
	only := m.DeclaredRuntimes()[runtime].RunsOn
	if only == nil {
		return platforms
	}
	return slices.DeleteFunc(platforms, func(p Platform) bool { return !slices.Contains(only, p) })
}

// RuntimeRefusal is why this release cannot run runtime on platform, the GOOS
// the manager runs on, or nil: its runs_on leaves the platform out (RFC 0084
// decision 6). For an installation's runtime, which never moves (RFC 0023
// decision 3), so it is called beside PlatformRefusal, which answers for
// requirements.platforms. The adapter's own platforms are not asked: an
// installation exists here only where its runtime's adapter runs.
func (m Manifest) RuntimeRefusal(runtime, platform string) error {
	only := m.DeclaredRuntimes()[runtime].RunsOn
	if only == nil || slices.Contains(only, Platform(platform)) {
		return nil
	}
	return IncompatibleError(nil, "release %s runs the %s runtime on %s only, not on %s",
		m.Metadata.Version, runtime, JoinPlatforms(only), platform).
		WithHint("its runtimes.%s.runs_on narrows it. An installation's runtime is fixed when it is "+
			"created and never moves, so this one stays on the release it runs", runtime)
}

// keepsNoDataOn says every runtime the release runs on platform by its own
// word keeps no data, and that it runs one there: no data operation runs on
// that platform. This package names no runtime, so a runtime the release does
// not narrow off platform with runs_on counts, whether or not its adapter
// runs there (RFC 0079 row 81).
func (m Manifest) keepsNoDataOn(platform Platform) bool {
	runs := false
	for runtime := range m.DeclaredRuntimes() {
		if !slices.Contains(m.RuntimePlatforms(runtime), platform) {
			continue
		}
		if !m.KeepsNoData(runtime) {
			return false
		}
		runs = true
	}
	return runs
}

// declaresRunsOn reports whether a runtime writes runs_on, empty included: an
// older manager refuses the key, not its contents.
func (m Manifest) declaresRunsOn() bool {
	for _, decl := range m.DeclaredRuntimes() {
		if decl.RunsOn != nil {
			return true
		}
	}
	return false
}

// declaresRuntimeRequirements reports whether a runtime writes requirements,
// empty included: an older manager refuses the key, not its contents.
func (m Manifest) declaresRuntimeRequirements() bool {
	for _, decl := range m.DeclaredRuntimes() {
		if decl.Requirements != nil {
			return true
		}
	}
	return false
}

// declaresRuntimeBackup reports whether a runtime writes backup, empty
// included: an older manager refuses the key, not its contents.
func (m Manifest) declaresRuntimeBackup() bool {
	for _, decl := range m.DeclaredRuntimes() {
		if decl.Backup != nil {
			return true
		}
	}
	return false
}

// declaresPlatforms reports whether the manifest writes either platforms key,
// empty included: an older manager refuses the key, not its contents.
// namesWindows reports whether the release names the windows platform. Every
// other list of platforms narrows requirements.platforms, so a release that
// names it anywhere names it there.
func (m Manifest) namesWindows() bool {
	return slices.Contains(m.Requirements.Platforms, PlatformWindows)
}

func (m Manifest) declaresPlatforms() bool {
	if m.Requirements.Platforms != nil {
		return true
	}
	for _, decl := range m.DeclaredRuntimes() {
		if decl.Platforms != nil {
			return true
		}
	}
	return false
}

// PublishedSpec is what a machine tells the authority it follows.
type PublishedSpec struct {
	// Task is a task the release declares, run without arguments or
	// inputs; its stdout is the facts.
	Task string `yaml:"task" json:"task,omitempty"`

	// Refresh asks for the task to run at another time than after an
	// operation, for facts that change while the installation does not.
	// Absent, it runs after operations only (#353). A pointer, so a field
	// written empty is still one an older manager refuses, and needs the
	// floor.
	Refresh *FactsRefresh `yaml:"refresh" json:"refresh,omitempty"`

	// RefreshEvery bounds the runs `refresh: publish` asks for: a publish
	// runs the task only once the facts the machine keeps are older than
	// this, and every row between carries the ones it has. Absent, every
	// publish runs it (#647). A pointer, so a field written zero is still
	// one an older manager refuses, and needs the floor.
	RefreshEvery *Duration `yaml:"refresh_every" json:"refresh_every,omitempty"`
}

// RefreshesBeforePublish reports whether the release asks for its facts before
// every `fleet publish`.
func (p *PublishedSpec) RefreshesBeforePublish() bool {
	return p != nil && p.Refresh != nil && *p.Refresh == FactsRefreshPublish
}

// FactsRefresh is when else the facts task runs.
type FactsRefresh string

// FactsRefreshPublish runs it before every `fleet publish`, the fleet timer's
// and an operator's, and not before a sync's.
const FactsRefreshPublish FactsRefresh = "publish"

// IsZero reports whether the release publishes no facts.
func (p *PublishedSpec) IsZero() bool { return p == nil || p.Task == "" }

// ManagedSpec is what a desired-state document may change.
type ManagedSpec struct {
	Parameters []string `yaml:"parameters" json:"parameters,omitempty"`
	Secrets    []string `yaml:"secrets" json:"secrets,omitempty"`
	Settings   []string `yaml:"settings" json:"settings,omitempty"`
}

// IsZero reports whether the release lets nothing be managed.
func (s *ManagedSpec) IsZero() bool {
	return s == nil || len(s.Parameters) == 0 && len(s.Secrets) == 0 && len(s.Settings) == 0
}

// Allows reports whether a document may change name in section, which is
// "parameters", "secrets" or "settings".
func (s *ManagedSpec) Allows(section, name string) bool {
	if s == nil {
		return false
	}
	switch section {
	case "parameters":
		return slices.Contains(s.Parameters, name)
	case "secrets":
		return slices.Contains(s.Secrets, name)
	case "settings":
		return slices.Contains(s.Settings, name) && IsManageableSetting(name)
	}
	return false
}

// ManagedSecretsUndeclared is every managed secret the schema does not
// declare. Checked where the release is loaded with its schema, which the
// manifest alone cannot see.
func (m Manifest) ManagedSecretsUndeclared(schema SecretSchema) []string {
	if m.Managed == nil {
		return nil
	}
	var out []string
	for _, name := range m.Managed.Secrets {
		if _, ok := schema.Declaration(name); !ok {
			out = append(out, name)
		}
	}
	return out
}

func validateManaged(m *Manifest, v *validationErrors) {
	if m.Managed == nil {
		return
	}
	for _, list := range []struct {
		field string
		names []string
	}{
		{"managed.parameters", m.Managed.Parameters},
		{"managed.secrets", m.Managed.Secrets},
		{"managed.settings", m.Managed.Settings},
	} {
		seen := map[string]bool{}
		for _, name := range list.names {
			if seen[name] {
				v.add(list.field, "names %q twice", name)
			}
			seen[name] = true
		}
	}
	for _, name := range m.Managed.Parameters {
		if _, ok := m.Parameters[name]; !ok {
			v.add("managed.parameters", "names %q, which the release does not declare", name)
		}
	}
	for _, name := range m.Managed.Settings {
		if !IsManageableSetting(name) {
			v.add("managed.settings", "names %q; a document may change only %s",
				name, strings.Join(ManageableSettings, " and "))
		}
	}
	if minimum := MustParseVersion(DesiredStateMinManagerVersion); m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because the release declares managed, which an older "+
				"manager refuses as an unknown field", minimum)
	}
}

// validatePublished checks the facts task: declared, runnable as it stands,
// and under the floor an older manager needs to read the field at all.
func validatePublished(m *Manifest, v *validationErrors) {
	if m.Published == nil {
		return
	}
	task, ok := m.Tasks[m.Published.Task]
	switch {
	case m.Published.Task == "":
		v.add("published.task", "is required: it names the task whose output is the facts")
	case !ok:
		v.add("published.task", "names %q, which the release does not declare as a task", m.Published.Task)
	case len(task.Inputs) > 0:
		// Run after every operation with nobody to pass a file.
		v.add("published.task", "names %q, which takes inputs; the facts task runs without any", m.Published.Task)
	default:
		// The facts task runs on whatever machine the release is on, so
		// a task some modes may not run would fail on those machines
		// after every operation.
		for _, mode := range append([]Mode{""}, Modes...) {
			if !task.AllowedOn(mode) {
				v.add("published.task", "names %q, which may not run on %s machines; the facts task runs on every machine",
					m.Published.Task, mode.Describe())
			}
		}
	}
	if minimum := MustParseVersion(DesiredStateMinManagerVersion); m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because the release declares published, which an older "+
				"manager refuses as an unknown field", minimum)
	}
	if refresh := m.Published.Refresh; refresh != nil {
		if minimum := MustParseVersion(FactsRefreshMinManagerVersion); m.Compatibility.MinManagerVersion.LessThan(minimum) {
			v.add("compatibility.min_manager_version",
				"must be at least %s, because the release declares published.refresh, which an older "+
					"manager refuses as an unknown field", minimum)
		}
		if *refresh != FactsRefreshPublish {
			v.add("published.refresh", "is %q; the one value is %q, or leave it out to run the task after operations only",
				*refresh, FactsRefreshPublish)
		}
	}
	if every := m.Published.RefreshEvery; every != nil {
		if minimum := MustParseVersion(FactsRefreshEveryMinManagerVersion); m.Compatibility.MinManagerVersion.LessThan(minimum) {
			v.add("compatibility.min_manager_version",
				"must be at least %s, because the release declares published.refresh_every, which an older "+
					"manager refuses as an unknown field", minimum)
		}
		switch {
		case !m.Published.RefreshesBeforePublish():
			v.add("published.refresh_every", "bounds the runs `refresh: publish` asks for, and the release does not "+
				"ask for them; set refresh: publish, or leave refresh_every out")
		case every.Duration() <= 0:
			v.add("published.refresh_every", "is %s; it must be longer than zero, or left out to run the task "+
				"before every publish", every)
		}
	}
}

// Named manifest operations the lifecycle layer looks up by convention.
const (
	OpMigrate   = "migrate"
	OpSmokeTest = "smoke_test"
	OpBackup    = "backup"
	OpRestore   = "restore"
)

// OperationNames are the only operations a manifest may declare. Any other
// name would load and never run, so Validate refuses it.
var OperationNames = []string{OpMigrate, OpSmokeTest, OpBackup, OpRestore}

// TaskSpec is one command a release ships for an operator to run by name: a
// one-shot container of a release service (RFC 0035).
//
// Only a service, never a hook. A host-side command is the release's lifecycle,
// not an operator's menu, and a `kind` added later defaults to this one so a
// bundle written now keeps its meaning.
type TaskSpec struct {
	Description string `yaml:"description" json:"description,omitempty"`
	Service     string `yaml:"service" json:"service"`

	// Command replaces the service's own command. The image's entrypoint
	// still runs, which is the point: a wrapper that loads `*_FILE`
	// secrets is what `docker exec` skips and an operator has to know to
	// name.
	Command []string `yaml:"command" json:"command"`

	// Args lets an operator append arguments after `--`. Off by default,
	// because whatever is typed reaches the vendor's command verbatim and
	// only the vendor knows whether that is safe.
	Args bool `yaml:"args" json:"args,omitempty"`

	// Modes are the machine modes the task may run on, spelled as an
	// operator types them: `dev`, `production`. Absent means every mode.
	Modes []string `yaml:"modes" json:"modes,omitempty"`

	Timeout Duration `yaml:"timeout" json:"timeout,omitempty"`

	// Inputs are the files an operator passes with `task run --input
	// <name>=<path>` (RFC 0041). Each is copied for the operation and
	// mounted read-only at TaskInputPath(name), where the command finds it
	// through `{inputs.<name>}` or the variable TaskInputEnv(name). Every
	// declared input is required.
	Inputs map[string]TaskInput `yaml:"inputs" json:"inputs,omitempty"`
}

// TaskInput is one file a task accepts.
type TaskInput struct {
	Description string `yaml:"description" json:"description,omitempty"`

	// MaxSize bounds the file, checked before the lock and again while it is
	// copied. Absent means only the free disk space bounds it.
	MaxSize ByteSize `yaml:"max_size" json:"max_size,omitempty"`
}

// TaskInputNamePattern is an input's name, which becomes part of a path in the
// container and of an environment variable. Exported for the JSON Schema.
const TaskInputNamePattern = `^[a-z][a-z0-9_]*$`

var taskInputName = regexp.MustCompile(TaskInputNamePattern)

// TaskInputDir is where a task's inputs appear in its container: a path the
// manager chooses, so the operator's file name never reaches the container.
const TaskInputDir = "/morzer/inputs"

// TaskInputPath is where the input named name appears in the container.
func TaskInputPath(name string) string { return TaskInputDir + "/" + name }

// TaskInputEnv is the variable that carries an input's path into the
// container, for a command that reads its environment (RFC 0041 decision 2).
func TaskInputEnv(name string) string { return "MORZER_INPUT_" + strings.ToUpper(name) }

// InputNames returns the declared input names in order.
func (t TaskSpec) InputNames() []string {
	return slices.Sorted(maps.Keys(t.Inputs))
}

// inputPlaceholder is `{inputs.<name>}` anywhere inside an argument, so
// `--file={inputs.snapshot}` works as well as a bare path argument.
var inputPlaceholder = regexp.MustCompile(`\{inputs\.([^{}]*)\}`)

// CommandWithInputs is the declared command with each `{inputs.<name>}`
// replaced by the input's path in the container. Only the release's own
// command: an operator's `--` arguments are never templated.
func (t TaskSpec) CommandWithInputs() []string {
	out := make([]string, len(t.Command))
	for i, arg := range t.Command {
		out[i] = inputPlaceholder.ReplaceAllStringFunc(arg, func(m string) string {
			return TaskInputPath(inputPlaceholder.FindStringSubmatch(m)[1])
		})
	}
	return out
}

// AllowedOn reports whether the task may run on a machine of this mode.
//
// Asked through Mode.Describe, so production -- stored as the absent value --
// is matched by the word a vendor writes for it.
func (t TaskSpec) AllowedOn(mode Mode) bool {
	return len(t.Modes) == 0 || slices.Contains(t.Modes, mode.Describe())
}

// TaskNames returns the declared task names in order, so a listing and a
// refusal naming them do not shuffle between runs.
func (m *Manifest) TaskNames() []string {
	return slices.Sorted(maps.Keys(m.Tasks))
}

// TasksMinManagerVersion is the manager release that reads `tasks:`. A bundle
// declaring tasks declares it as its `compatibility.min_manager_version`:
// strict decoding makes the field fatal to an older manager, which would
// otherwise report a typo instead of an upgrade requirement (RFC 0018
// decision 1).
const TasksMinManagerVersion = "0.8.0"

// TaskInputsMinManagerVersion is the manager release that reads a task's
// `inputs`, for the same reason (RFC 0041 decision 3).
const TaskInputsMinManagerVersion = "0.11.0"

// TaskNamePattern is a task's name: what an operator types after `task run`,
// so nothing on a command line needs quoting. Exported for the JSON Schema.
const TaskNamePattern = `^[a-z][a-z0-9-]{0,62}$`

var taskName = regexp.MustCompile(TaskNamePattern)

// maxTaskDescriptionLen bounds a task's description, which `task list` prints
// as one table cell.
const maxTaskDescriptionLen = 200

// BootStage is when a release's boot step runs at host boot (RFC 0075 §5.2).
// The vocabulary is morzer's and fixed: a step names a stage and the
// supervisor maps it to its own ordering, so the manifest carries no directive
// of the init system's (decision 15). A stage added later is a new value
// (decision 30).
type BootStage string

const (
	// BootBeforeNetwork runs before the real root's network stack configures
	// an interface, and never blocks boot (decision 17).
	BootBeforeNetwork BootStage = "before-network"

	// BootBeforeServices runs after the network and the engine, before the
	// installation's own start at boot.
	BootBeforeServices BootStage = "before-services"
)

// BootStages is every stage a step may name, in the order a boot reaches them.
var BootStages = []BootStage{BootBeforeNetwork, BootBeforeServices}

// BootOnFailure is what a boot step's failure does (RFC 0075 §5.4).
type BootOnFailure string

const (
	// BootContinue logs the failure and lets boot go on: the default
	// (decision 26).
	BootContinue BootOnFailure = "continue"

	// BootHoldServices keeps the release's own services down while the step
	// has failed at this boot, at before-services alone (decision 28).
	BootHoldServices BootOnFailure = "hold-services"
)

// BootStepSpec is one boot step a release declares (RFC 0075 §5.1): a command
// from the release, run once per boot at the stage it names.
type BootStepSpec struct {
	Name    string    `yaml:"name" json:"name"`
	Stage   BootStage `yaml:"stage" json:"stage"`
	Command []string  `yaml:"command" json:"command"`

	// Profiles installs the step only while the selection holds one of
	// them; absent, under every selection (decision 27).
	Profiles []string `yaml:"profiles" json:"profiles,omitempty"`

	// Platforms narrows the release's platforms for the step; absent, the
	// release's own. Linux is the only one a step can run on today.
	Platforms []Platform `yaml:"platforms" json:"platforms,omitempty"`

	Timeout   Duration      `yaml:"timeout" json:"timeout,omitempty"`
	OnFailure BootOnFailure `yaml:"on_failure" json:"on_failure,omitempty"`

	// Undo is a command from the release, run when the step's unit stops:
	// when it is removed, when stop keeps the product down, after a start
	// that failed, and before the step runs again on a restart (decision 13).
	Undo []string `yaml:"undo" json:"undo,omitempty"`
}

// BootMinManagerVersion is the manager release that installs boot steps. A
// release declaring one declares it as its compatibility.min_manager_version,
// so an older manager refuses the release as too old rather than install it
// without its steps (decision 14).
const BootMinManagerVersion = "0.23.0"

// A step's timeout, and what one stage's steps may declare between them,
// counting each step's twice: its start and its stop are each bounded by it
// (decisions 7 and 39). Preflight's numbers: a before-network step holds the
// whole host's network for as long as it runs, at every boot.
const (
	DefaultBootTimeout = 30 * time.Second
	MaxBootTimeout     = 2 * time.Minute
	MaxBootStageTotal  = 5 * time.Minute
)

// EffectiveTimeout is the step's declared timeout, or the default.
func (s BootStepSpec) EffectiveTimeout() time.Duration { return s.Timeout.Or(DefaultBootTimeout) }

// EffectiveOnFailure is the step's declared on_failure, or continue.
func (s BootStepSpec) EffectiveOnFailure() BootOnFailure {
	if s.OnFailure == "" {
		return BootContinue
	}
	return s.OnFailure
}

// CommandLine is the command as one line that keeps its argument boundaries.
func (s BootStepSpec) CommandLine() string { return PreflightCheck{Command: s.Command}.CommandLine() }

// UndoLine is the undo as CommandLine has the command, or empty.
func (s BootStepSpec) UndoLine() string {
	if len(s.Undo) == 0 {
		return ""
	}
	return PreflightCheck{Command: s.Undo}.CommandLine()
}

// WorstCase is how long the step can hold its stage: its timeout for the start
// and again for the SIGTERM a hung start ignores, and as much again for an
// undo and the undo's SIGTERM (.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075.md, 18:35:30Z).
func (s BootStepSpec) WorstCase() time.Duration {
	if len(s.Undo) > 0 {
		return 4 * s.EffectiveTimeout()
	}
	return 2 * s.EffectiveTimeout()
}

// BootStepsFor is the steps installed for selection on platform, in the
// release's order: those whose platforms, or the release's when it names
// none, hold platform, and whose profiles meet selection, or that name none.
func (m Manifest) BootStepsFor(selection []string, platform string) []BootStepSpec {
	var out []BootStepSpec
	for _, step := range m.Boot {
		platforms := step.Platforms
		if platforms == nil {
			platforms = m.Requirements.RunsOn()
		}
		if !slices.Contains(platforms, Platform(platform)) {
			continue
		}
		if step.Profiles != nil && !slices.ContainsFunc(step.Profiles, func(p string) bool {
			return slices.Contains(selection, p)
		}) {
			continue
		}
		out = append(out, step)
	}
	return out
}

// PreflightCheck is one check a release ships: an executable in the bundle,
// run under the hook ABI's `preflight` phase beside the manager's own checks
// (RFC 0045). It must not change the machine: `doctor` runs it without the
// lock (decision 16).
type PreflightCheck struct {
	Description string   `yaml:"description" json:"description"`
	Command     []string `yaml:"command" json:"command"`

	// Fatal lets a failure refuse `apply` and `update`. Otherwise a failure
	// is a warning, which is all a check can be unless its vendor said more
	// (decision 9).
	Fatal bool `yaml:"fatal" json:"fatal,omitempty"`

	Timeout Duration `yaml:"timeout" json:"timeout,omitempty"`

	// Remedy is shown with a warning or a failure, in the vendor's words.
	Remedy string `yaml:"remedy" json:"remedy,omitempty"`

	// Platforms are the platforms the check runs on, absent every one the
	// release runs on (RFC 0079 decision 6).
	Platforms []Platform `yaml:"platforms" json:"platforms,omitempty"`
}

// A check's timeout, and what all of a bundle's checks may take together
// (decision 18). They run one after another before every operation and in
// every scheduled `doctor`, so without a ceiling a bundle could hold either
// for as long as it liked.
const (
	DefaultPreflightTimeout = 30 * time.Second
	MaxPreflightTimeout     = 2 * time.Minute
	MaxPreflightTotal       = 5 * time.Minute
)

// PreflightMinManagerVersion is the manager release that runs `preflight:`. A
// bundle declaring checks declares it as its `compatibility.min_manager_version`,
// so an older manager refuses it as too old rather than skipping the checks
// (decision 2).
const PreflightMinManagerVersion = "0.12.0"

// EffectiveTimeout is the check's declared timeout, or the default.
func (c PreflightCheck) EffectiveTimeout() time.Duration {
	return c.Timeout.Or(DefaultPreflightTimeout)
}

// CommandLine is the command as one line that keeps its argument boundaries:
// an argument that is empty or holds a space, a quote, a colon or anything a
// terminal acts on is quoted, so two commands that run differently never read
// the same.
func (c PreflightCheck) CommandLine() string {
	args := make([]string, len(c.Command))
	for i, arg := range c.Command {
		args[i] = arg
		if arg == "" || strings.ContainsAny(arg, " \t\"'\\:") ||
			strings.IndexFunc(arg, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			args[i] = strconv.Quote(arg)
		}
	}
	return strings.Join(args, " ")
}

// PreflightNames returns the declared check names in the order they run.
func (m *Manifest) PreflightNames() []string {
	return slices.Sorted(maps.Keys(m.Preflight))
}

// PreflightOn is the names of the checks a host on platform runs, in the order
// they run.
func (m *Manifest) PreflightOn(platform string) []string {
	return slices.DeleteFunc(m.PreflightNames(), func(name string) bool {
		return !onPlatform(m.Preflight[name].Platforms, platform)
	})
}

// HealthChecksOn is the health checks a host on platform runs, in the
// manifest's order.
func (m *Manifest) HealthChecksOn(platform string) []HealthCheck {
	return slices.DeleteFunc(slices.Clone(m.Health.Checks), func(c HealthCheck) bool {
		return !onPlatform(c.Platforms, platform)
	})
}

// PreflightTotal is what the release's checks may take between them.
func (m *Manifest) PreflightTotal() time.Duration {
	var total time.Duration
	for _, c := range m.Preflight {
		total += c.EffectiveTimeout()
	}
	return total
}

// BackupSpec is what the release says about backing up storage the manager can
// reach without a client for whatever wrote it.
//
// It exists because the manager cannot answer the one question that decides
// whether a volume copy is worth anything: is it safe to read this while the
// product is writing to it. The vendor knows. Postgres' data directory is not;
// a directory of uploaded files that are written once and never modified is.
// So the vendor declares, the manager enforces, and the backup manifest
// records which claim was made -- the same shape as parameters, for the same
// reason.
type BackupSpec struct {
	// Volumes classifies the project's named volumes by the key they have
	// in the Compose `volumes:` block.
	//
	// Partial by design: a volume absent from this map is captured cold,
	// which is correct for every volume and slow for some. A vendor
	// declares only where they want something other than the safe default.
	Volumes map[string]VolumeSpec `yaml:"volumes" json:"volumes,omitempty"`

	// OffMachine is the vendor's claim that the product's data cannot be
	// rebuilt, so a machine with no backup target loses it with the machine
	// (RFC 0061 §5.3). `doctor` warns on such a machine, and its fleet row
	// says `expected`. Absent is every other product, and needs no second
	// value (decision 8).
	OffMachine OffMachineExpectation `yaml:"off_machine" json:"off_machine,omitempty"`

	// Data is the vendor's claim that the product keeps no data, so a backup
	// that captured none of it is accepted rather than refused (RFC 0063). It
	// still carries the configuration and, with a recovery key, the export.
	// Absent is every other release, and needs no second value.
	Data BackupData `yaml:"data" json:"data,omitempty"`
}

// BackupData is what a release says about the data its product keeps.
type BackupData string

// BackupDataNone is its one value: the product keeps no data.
const BackupDataNone BackupData = "none"

// BackupNoDataMinManagerVersion is the manager release that reads
// `backup.data` (RFC 0063 decision 5). An older manager refuses the key as
// unknown; the floor makes that one message naming the version.
const BackupNoDataMinManagerVersion = "0.20.0"

// KeepsNoData reports whether the installations of this release on runtime
// keep no data: the release declares `backup.data: none`, or the runtime does
// (RFC 0084 decision 7). Every reader asks about one installation's runtime,
// since the answer differs between runtimes.
func (m Manifest) KeepsNoData(runtime string) bool {
	if m.Backup.Data == BackupDataNone {
		return true
	}
	b := m.DeclaredRuntimes()[runtime].Backup
	return b != nil && b.Data == BackupDataNone
}

// ToolsFor is the tools an installation on runtime needs: the release's
// requirements.tools, with the runtime's own over them (.telltale/logs/issue-697.md).
// A new map, so a caller cannot change the release through it.
func (m Manifest) ToolsFor(runtime string) map[string]Constraint {
	tools := maps.Clone(m.Requirements.Tools)
	if tools == nil {
		tools = map[string]Constraint{}
	}
	if r := m.DeclaredRuntimes()[runtime].Requirements; r != nil {
		maps.Copy(tools, r.Tools)
	}
	return tools
}

// EffectiveCompatibility is the compatibility the gates read for an
// installation on runtime. A product that keeps no data keeps no database
// either, so `backup.data: none` answers the schema questions as
// `compatibility.database: none` does, without the release having to say both
// (RFC 0063 §5.2). A runtime's own `none` also clears the schema bounds and
// the database, which belong to the release's other runtimes (RFC 0084
// decision 8); beside the release-wide key, validation refuses the bounds.
func (m Manifest) EffectiveCompatibility(runtime string) Compatibility {
	c := m.Compatibility
	if !m.KeepsNoData(runtime) {
		return c
	}
	if c.Database == "" || m.Backup.Data != BackupDataNone {
		c.Database = DatabaseNone
	}
	c.DatabaseSchemaMin, c.DatabaseSchemaMax, c.DatabaseSchemaProduces = 0, 0, 0
	return c
}

// OffMachineExpectation is what a product expects of where its backups go.
type OffMachineExpectation string

// OffMachineExpected is its one value: the backups belong off the machine.
const OffMachineExpected OffMachineExpectation = "expected"

// BackupOffMachineMinManagerVersion is the manager release that reads
// `backup.off_machine` (RFC 0061 decision 10). An older manager refuses the
// key as unknown; the floor makes that one message naming the version.
const BackupOffMachineMinManagerVersion = "0.20.0"

// ExpectsOffMachine reports whether the product declares that its backups
// belong off the machine, for an installation on runtime: never for one that
// keeps no data (RFC 0084 decision 9).
func (m Manifest) ExpectsOffMachine(runtime string) bool {
	return m.Backup.OffMachine == OffMachineExpected && !m.KeepsNoData(runtime)
}

// VolumeSpec is one volume's declaration. Listing a volume here means saying
// something about it: the consistency is required, because the way to ask for
// the default is to leave the volume out.
type VolumeSpec struct {
	Consistency VolumeConsistency `yaml:"consistency" json:"consistency,omitempty"`
}

// VolumeConsistency is a vendor's claim about reading one volume live.
type VolumeConsistency string

const (
	// VolumeCold is the default and needs no declaration: the services
	// that mount the volume are stopped for the duration of the copy.
	VolumeCold VolumeConsistency = "cold"

	// VolumeHot claims the volume may be read while its services run.
	//
	// The vendor is promising that a crash-consistent copy of this volume
	// is a usable one -- true for write-once files, false for anything
	// with a write-ahead log or an index it rebuilds on start.
	VolumeHot VolumeConsistency = "hot"

	// VolumeExclude keeps the manager out of a volume entirely, which is
	// the expected declaration for a database's storage: the hook owns it,
	// and a second copy taken by other means invites somebody to restore
	// the wrong one.
	VolumeExclude VolumeConsistency = "exclude"
)

// VolumeConsistencies is every legal value, for validation and for the
// generated schema.
var VolumeConsistencies = []VolumeConsistency{VolumeCold, VolumeHot, VolumeExclude}

// Consistency resolves a volume's declared consistency, defaulting to cold.
//
// The default is the slow one on purpose. A manager that guessed `hot` for an
// undeclared volume would be making the vendor's claim on their behalf, and
// would be wrong exactly where it costs the most -- a database volume nobody
// remembered to exclude.
func (b BackupSpec) Consistency(volume string) VolumeConsistency {
	spec, ok := b.Volumes[volume]
	if !ok || spec.Consistency == "" {
		return VolumeCold
	}
	return spec.Consistency
}

// BundleSpec is what a release says about its own packaging.
type BundleSpec struct {
	// UncompressedSize is what the archive expands to, and it exists to
	// raise the extraction ceiling for a bundle carrying container images.
	//
	// It is read out of the tar stream *before the signature is checked*, so
	// it is attacker-controlled input in the strictest sense: it may only
	// ever **lower** the effective limit, never raise it above the hard cap.
	// A declaration is a request for a smaller budget than the manager
	// allows, not permission to exceed it, and an absent one means the
	// default ceiling rather than "unbounded" -- a missing field must never
	// be the permissive reading of anything that gates untrusted bytes.
	//
	// The clamp lives in the extractor, not in this validation. By the time
	// a manifest validates, the value has already been read from the stream
	// and used.
	UncompressedSize ByteSize `yaml:"uncompressed_size" json:"uncompressed_size,omitempty"`
}

type HealthSpec struct {
	Checks []HealthCheck `yaml:"checks" json:"checks,omitempty"`
}

type HealthCheckType string

const (
	HealthHTTP    HealthCheckType = "http"
	HealthTCP     HealthCheckType = "tcp"
	HealthCommand HealthCheckType = "command"
)

type HealthCheck struct {
	Name    string          `yaml:"name" json:"name"`
	Type    HealthCheckType `yaml:"type" json:"type"`
	URL     string          `yaml:"url" json:"url,omitempty"`
	Address string          `yaml:"address" json:"address,omitempty"`
	Command []string        `yaml:"command" json:"command,omitempty"`
	Timeout Duration        `yaml:"timeout" json:"timeout,omitempty"`

	// StartPeriod is how long this check may keep failing before the
	// failure means anything.
	//
	// Distinct from Timeout, which bounds a single attempt. Without it a
	// product with a slow first boot and a product that is dead are the
	// same observation, and the only lever is a timeout long enough to
	// delay noticing the second. Zero means the waiter keeps trying for as
	// long as the operation allows, which is what it has always done.
	StartPeriod Duration `yaml:"start_period" json:"start_period,omitempty"`

	// Platforms are the platforms the check runs on, absent every one the
	// release runs on. A command check runs under the hook ABI, which no
	// Windows host runs yet (RFC 0079 decision 6).
	Platforms []Platform `yaml:"platforms" json:"platforms,omitempty"`
}

type Retention struct {
	Releases int `yaml:"releases" json:"releases"`
	Backups  int `yaml:"backups" json:"backups"`

	// declared records which fields the manifest actually named.
	//
	// Without it ApplyDefaults cannot tell "absent" from "written as 0",
	// and it runs before Validate -- so `retention: {releases: 0}` became 3
	// and the refusal Validate exists to give was never reached. A vendor
	// who wrote a zero meant something by it, and 3 is not it.
	declared struct{ releases, backups bool }
}

// UnmarshalYAML records presence alongside the values.
func (r *Retention) UnmarshalYAML(unmarshal func(any) error) error {
	var raw struct {
		Releases *int `yaml:"releases"`
		Backups  *int `yaml:"backups"`
	}
	if err := unmarshal(&raw); err != nil {
		return err
	}
	if raw.Releases != nil {
		r.Releases, r.declared.releases = *raw.Releases, true
	}
	if raw.Backups != nil {
		r.Backups, r.declared.backups = *raw.Backups, true
	}
	return nil
}

// Defaults for fields the spec gives a safe default. Applied after decoding
// so an absent field and an explicit zero stay distinguishable during
// validation.
const (
	DefaultRetentionReleases = 3
	DefaultRetentionBackups  = 7
	DefaultOperationTimeout  = 10 * time.Minute
	DefaultHealthTimeout     = 120 * time.Second
	DefaultConfigMode        = FileMode(0o640)
)

// ApplyDefaults fills in absent optional fields. Called by the loader before
// Validate, never by callers directly.
func (m *Manifest) ApplyDefaults() {
	// Absent, not merely zero: an explicit `releases: 0` is a value
	// Validate refuses, and defaulting it here would answer a vendor's
	// mistake by silently keeping three releases instead.
	if !m.Retention.declared.releases {
		m.Retention.Releases = DefaultRetentionReleases
	}
	if !m.Retention.declared.backups {
		m.Retention.Backups = DefaultRetentionBackups
	}
	// Derived, not stored: DeclaredRuntimes folds the legacy block in on
	// every call, so nothing here can go stale against a later edit.
	declared := m.DeclaredRuntimes()
	if m.Providers.Runtime.Name == "" && len(declared) == 1 {
		// Derived rather than hardcoded. A single-runtime release
		// leaves the field meaning what it always meant; a
		// two-runtime release leaves it empty, because there is no
		// one value it could take that would not be a lie about the
		// other one.
		m.Providers.Runtime.Name = declared.Names()[0]
	}
	if m.Providers.Secrets.Name == "" {
		m.Providers.Secrets.Name = "sops-age"
	}
	if m.Providers.Backup.Name == "" {
		m.Providers.Backup.Name = "hooks"
	}
	// The project is deliberately *not* defaulted here any more. It used to
	// become the product name for every manifest, including ones that never
	// wrote a `runtime:` block -- so a release on the new spelling was
	// silently grouped by a field on the deprecated one, and nothing said so.
	// What a runtime calls its grouping, and what it falls back to, is the
	// adapter's answer now; RuntimeConfig carries the product name so it has
	// something to fall back to.
	for i := range m.Configuration {
		if m.Configuration[i].Mode == 0 {
			m.Configuration[i].Mode = DefaultConfigMode
		}
	}
	for _, steps := range m.Operations {
		for i := range steps {
			if steps[i].Timeout == 0 {
				steps[i].Timeout = Duration(DefaultOperationTimeout)
			}
		}
	}
	for name, task := range m.Tasks {
		if task.Timeout == 0 {
			task.Timeout = Duration(DefaultOperationTimeout)
			m.Tasks[name] = task
		}
	}
	for name, check := range m.Preflight {
		if check.Timeout == 0 {
			check.Timeout = Duration(DefaultPreflightTimeout)
			m.Preflight[name] = check
		}
	}
	for i := range m.Health.Checks {
		if m.Health.Checks[i].Timeout == 0 {
			m.Health.Checks[i].Timeout = Duration(DefaultHealthTimeout)
		}
	}
	if m.Secrets.RenderTo == "" && m.Secrets.Source != "" {
		m.Secrets.RenderTo = DefaultPaths(m.Metadata.Name).SecretsRenderDir()
	}
}

// digestRef matches an image reference pinned by digest. Anything else -- a
// bare tag, a floating `latest` -- is rejected: an unpinned image makes a
// release mutable, and a mutable release makes rollback meaningless. Control
// and format characters are refused too: the reference reaches the terminal as
// the bundle wrote it.
var digestRef = regexp.MustCompile(`^[^\s@\p{Cc}\p{Cf}]+@sha256:[a-f0-9]{64}$`)

// runtimeName is the grammar of a runtime's name. It is deliberately not a list
// of them.
//
// What this can check and what it cannot is the whole point. It rejects a name
// that is empty, padded, capitalised, or carrying anything a terminal would
// interpret -- and that matters, because this value is read out of a file
// somebody may have hand-edited and then printed in error messages. It cannot
// reject `quadlt`, and nothing at this layer could: whether a runtime exists is
// not a fact the domain has, and a list of known names here would be the
// runtime catalogue above `internal/adapters` that decision 7 exists to
// prevent.
//
// The name that is well-formed and wrong is caught where the knowledge is: the
// adapter reports its own name, and an installation whose runtime disagrees is
// refused before any operation runs. Two checks, each at the layer that can
// actually make it.
//
// Shaped after productNamePattern, which answers the same question about a
// different identifier.
var runtimeName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// optionName is the grammar for a runtime option's key.
//
// Underscores rather than hyphens, matching parameter names: these are settings
// somebody writes in YAML beside parameters, and two spellings of "identifier"
// in one file is a rule nobody remembers. The manager checks the shape and
// stops -- which keys exist is the adapter's answer.
var optionName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// maxRuntimeOptionLen bounds a runtime option's value. Generous against any
// real setting -- a project name, a unit prefix -- and far short of a payload.
const maxRuntimeOptionLen = 200

// ValidateSingleLine refuses a value that could not safely be handed to
// something that renders or executes it.
//
// The rule every value leaving this manager follows, in one place: no newline,
// no carriage return, no control character, and a length bound. A newline in a
// value that reaches argv or a unit file is a second argument or a second
// directive, and the shape is identical whether the value came from a manifest,
// a hand-edited state file, or a restored backup.
//
// It says nothing about meaning. A well-formed value that is wrong is the
// adapter's refusal, not this one.
func ValidateSingleLine(raw string, max int) error {
	for _, r := range raw {
		if r == '\n' || r == '\r' || unicode.IsControl(r) {
			return ValidationError(nil, "must be one line, with no control characters")
		}
	}
	if utf8.RuneCountInString(raw) > max {
		return ValidationError(nil, "must be at most %d characters", max)
	}
	return nil
}

// ValidRuntimeName reports whether a name is well-formed. Exported because both
// the manifest's keys and the installation's recorded runtime are the same kind
// of token and must agree about what one looks like -- two spellings of this
// rule would let a manifest declare a name the state could not record.
func ValidRuntimeName(name string) bool { return runtimeName.MatchString(name) }

// Validate checks every rule in the manifest contract and reports all
// violations at once. Bundle authors iterate faster when one run surfaces
// every problem instead of the first.
func (m *Manifest) Validate() error {
	var v validationErrors

	// api_version and kind gate everything else: if the schema is unknown,
	// field-level complaints would be noise.
	if m.APIVersion == "" {
		v.add("api_version", "is required")
	} else if !isSupportedAPIVersion(m.APIVersion) {
		return IncompatibleError(ErrUnknownAPIVersion, "manifest api_version %q is not supported", m.APIVersion).
			WithHint("this manager reads: %s. Upgrade the manager, or use a bundle built for this version.",
				joinAPIVersions(SupportedAPIVersions))
	}
	if m.Kind != KindApplicationRelease {
		v.add("kind", "must be %q, got %q", KindApplicationRelease, m.Kind)
	}

	// metadata
	if m.Metadata.Name == "" {
		v.add("metadata.name", "is required")
	} else if err := ValidateProductName(m.Metadata.Name); err != nil {
		v.add("metadata.name", "%s", AsError(err).Message)
	}
	if m.Metadata.Version.IsZero() {
		v.add("metadata.version", "is required and must be a semantic version")
	} else if meta := m.Metadata.Version.Metadata(); meta != "" {
		// Build metadata is a silent bypass of the guard that makes
		// version identity mean anything. String() retains it, so the
		// release store -- keyed by the string -- puts two
		// metadata-differing builds in different directories; Compare
		// ignores it, so the "already installed with a different
		// digest" check never compares them at all. Two different
		// bundles then claim one version and nothing notices.
		//
		// Constraints keep accepting metadata: `upgrade_from:
		// ">=1.0.0+build.7"` is a range, not an identity, and metadata
		// already decides nothing there.
		v.add("metadata.version", "must not carry build metadata, and this carries %q", "+"+meta)
	}
	if m.Metadata.ReleaseNotes != "" {
		v.checkRelPath("metadata.release_notes", m.Metadata.ReleaseNotes)
	}
	if u := m.Metadata.SupportURL; u != "" {
		// Parsed rather than prefix-matched. A prefix check accepts
		// `https://` and `https:///help`, which have no host to reach,
		// and it accepts a value carrying terminal escape sequences --
		// this string is printed by `status` and by a failing `doctor`,
		// so it reaches a terminal at the worst possible moment. Parsing
		// answers all three: url.Parse refuses ASCII control characters
		// outright, and scheme and host are then checkable facts rather
		// than the first eight bytes of a string.
		//
		// https only, matching every other URL this project accepts from
		// a bundle. A support link is shown to an operator who is
		// already in trouble, which is the worst moment to send them
		// somewhere over plaintext.
		switch parsed, err := url.Parse(u); {
		case err != nil:
			v.add("metadata.support_url", "is not a URL: %s", err)
		case parsed.Scheme != "https":
			v.add("metadata.support_url", "must be an https URL, got scheme %q", parsed.Scheme)
		case parsed.Host == "":
			v.add("metadata.support_url", "names no host, got %q", u)
		}
	}

	// Computed before the providers block below, which needs to know how
	// many runtimes are declared to know whether one name can be true.
	declaredRuntimes := m.DeclaredRuntimes()

	// providers
	//
	// Required only where a single value can be true. ApplyDefaults derives
	// this field from a single declared runtime and deliberately leaves it
	// empty for a release declaring several, because no one name is honest
	// about the others -- so requiring it unconditionally made every
	// two-runtime manifest unvalidatable, and the shape decision 8 settled
	// unreachable. The field stays required for the single-runtime case, where
	// it is what it has always been.
	//
	// Three were refused as one was until 0.28.0 (#899), so a release that
	// names none of its three states the manager that takes it.
	if m.Providers.Runtime.Name == "" {
		minimum := MustParseVersion(UnnamedRuntimesMinManagerVersion)
		switch {
		case len(declaredRuntimes) < 2:
			v.add("providers.runtime.name", "is required")
		case len(declaredRuntimes) > 2 && m.Compatibility.MinManagerVersion.LessThan(minimum):
			v.add("compatibility.min_manager_version",
				"must be at least %s, because the release declares %d runtimes and "+
					"providers.runtime.name names none, which an older manager refuses",
				minimum, len(declaredRuntimes))
		}
	}

	// runtimes
	//
	// `runtime:` is no longer read (RFC 0023 decision 23), and a manifest
	// carrying it is refused rather than folded. This replaces two narrower
	// rules the removal subsumes -- one for a manifest carrying both
	// spellings, one for a `project` left behind by a half-finished
	// migration -- because with the block refused outright, both are the
	// same manifest seen from different sides.
	//
	// Refused rather than deleted from the struct. The manifest is
	// strict-decoded (`yaml.Strict()`, `yaml.DisallowUnknownField()` in
	// internal/release/load.go), so removing the field would answer a vendor
	// with "unknown field runtime" -- true, useless, and naming nothing they
	// can act on.
	//
	// Every field of the block, not only the ones isZero measures. A
	// project-only block declares no runtime and still decides the namespace
	// Compose puts volumes, networks and containers in; ignoring it renames
	// all of them and brings the deployment up against empty storage with
	// the old data unreferenced on the disk. Measured: `--project-name
	// alpha` resolves a volume named `alpha_data`, `beta` resolves
	// `beta_data`.
	if !m.Runtime.isAbsent() {
		v.add("runtime", "is no longer read: move the files under `runtimes."+
			LegacyRuntimeName+".files`, any `runtime.project` under `runtimes."+
			LegacyRuntimeName+".options.project`, and delete `runtime:`")
	}
	if len(declaredRuntimes) == 0 && m.Runtime.isAbsent() {
		// One spelling named, because there is only one. This used to
		// name the deprecated block too -- with nothing declared there
		// was no signal for which one the vendor was writing -- and
		// pointing anybody at `runtime.files` now sends them to a block
		// the refusal above exists to move them off.
		//
		// Silent when the legacy block is present, which is the case
		// that reads worst: a vendor who wrote `runtime:` declared a
		// runtime, and telling them they declared none is a second
		// error contradicting the first. The refusal above is the whole
		// answer, and it names the migration.
		v.add("runtimes", "must declare at least one runtime, each listing at least one file")
	}
	for _, name := range declaredRuntimes.Names() {
		decl := declaredRuntimes[name]
		// An empty key is the sharp one. It validates, `runtimeForRelease`
		// records "", and `Installation.RuntimeName` reads "" as the
		// legacy runtime -- so a release that declared something else
		// entirely installs as Compose, and every later message agrees
		// with the wrong answer. Named as a key rather than a value,
		// because that is what the vendor has to go and find.
		if !ValidRuntimeName(name) {
			if strings.TrimSpace(name) == "" {
				v.add("runtimes", "declares a runtime with an empty name")
			} else {
				v.add("runtimes."+name,
					"is not a usable runtime name: lower-case letters, digits and "+
						"hyphens, starting with a letter, at most 32 characters")
			}
			continue
		}
		// The field path a vendor can search for in their own file.
		// Always the new spelling: the old one is refused above, so no
		// manifest reaching here was written in it.
		base := "runtimes." + name
		if len(decl.Files) == 0 {
			v.add(base+".files", "must list at least one file")
		}
		// A runtime's files are judged on the platforms it runs on: its
		// runs_on, when it writes one (RFC 0084 §5.1).
		within, withinField := m.Requirements.RunsOn(), "requirements.platforms"
		if decl.RunsOn != nil {
			within, withinField = m.RuntimePlatforms(name), base+".runs_on"
		}
		v.checkRuntimeFiles(base, decl, within, withinField)
		// The runtime-name pattern, and only for names listed here, so no
		// profile name that loads today is refused. A name that matches
		// holds no comma, which is what a selection is written with.
		for i, profile := range decl.Combinable {
			field := fmt.Sprintf("%s.combinable[%d]", base, i)
			_, declared := decl.Profiles[profile]
			switch {
			case !runtimeName.MatchString(profile):
				v.add(field, "%q is not a usable name for a combinable profile: lower-case letters, "+
					"digits and hyphens, starting with a letter, at most 32 characters", profile)
			case slices.Contains(decl.Combinable[:i], profile):
				v.add(field, "lists %q twice", profile)
			case !declared:
				v.add(field, "names %q, which %s.profiles does not declare", profile, base)
			}
		}
		if decl.RunsOn != nil {
			v.checkPlatforms(base+".runs_on", decl.RunsOn)
			for _, p := range decl.RunsOn {
				if slices.Contains(KnownPlatforms, p) && !slices.Contains(m.Requirements.RunsOn(), p) {
					v.add(base+".runs_on", "lists %s, which requirements.platforms does not", p)
				}
			}
		}
		if decl.Backup != nil {
			switch {
			case decl.Backup.Data != BackupDataNone:
				v.add(base+".backup.data", "must be %q, got %q", BackupDataNone, decl.Backup.Data)
			case m.Backup.Data == BackupDataNone:
				v.add(base+".backup.data", "must not be declared beside backup.data: none, "+
					"which says it for every runtime")
			}
		}
		// Written, it says something, as a runtime's backup must.
		if decl.Requirements != nil && len(decl.Requirements.Tools) == 0 {
			v.add(base+".requirements.tools", "must name at least one tool")
		}
		if decl.Platforms != nil && len(decl.Platforms) == 0 {
			v.add(base+".platforms", "must narrow at least one profile")
		}
		for _, profile := range slices.Sorted(maps.Keys(decl.Platforms)) {
			field := base + ".platforms." + profile
			if _, declared := decl.Profiles[profile]; !declared {
				v.add(field, "names %q, which %s.profiles does not declare", profile, base)
				continue
			}
			v.checkPlatforms(field, decl.Platforms[profile])
			for _, p := range decl.Platforms[profile] {
				if slices.Contains(KnownPlatforms, p) && !slices.Contains(m.Requirements.RunsOn(), p) {
					v.add(field, "lists %s, which requirements.platforms does not", p)
				}
			}
		}
		for _, key := range sortedStringKeys(decl.Options) {
			field := base + ".options." + key
			if !optionName.MatchString(key) {
				v.add(base+".options",
					"%q is not a usable option name: lower-case letters, digits "+
						"and underscores, starting with a letter, at most 32 characters", key)
				continue
			}
			// The value's shape, never its meaning. It is handed to an
			// adapter that puts it in argv, so the bound is the same one
			// every value that leaves this manager gets: one line, no
			// control characters, and short enough not to be a payload.
			// Whether the adapter has heard of the key is its own answer,
			// given by Validate -- there is no list up here to check
			// against, and inventing one would be this layer deciding
			// what a runtime understands.
			if err := ValidateSingleLine(decl.Options[key], maxRuntimeOptionLen); err != nil {
				v.add(field, "%s", AsError(err).Message)
			}
		}
	}
	if minimum := MustParseVersion(CombinableProfilesMinManagerVersion); len(m.CombinableNames()) > 0 &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because a runtime declares combinable profiles, which an older "+
				"manager refuses as an unknown field", minimum)
	}
	if m.Requirements.Platforms != nil {
		v.checkPlatforms("requirements.platforms", m.Requirements.Platforms)
	}
	if minimum := MustParseVersion(PlatformsMinManagerVersion); m.declaresPlatforms() &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because the release declares platforms, which an older "+
				"manager refuses as an unknown field", minimum)
	}
	if minimum := MustParseVersion(WindowsMinManagerVersion); m.namesWindows() &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because the release names the windows platform, which an older "+
				"manager refuses", minimum)
	}
	if minimum := MustParseVersion(RuntimePlatformsMinManagerVersion); m.declaresRunsOn() &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because a runtime declares runs_on, which an older "+
				"manager refuses as an unknown field", minimum)
	}
	if every := m.DeclaredRuntimes(); len(every) > 0 && m.Backup.Data != BackupDataNone &&
		!slices.ContainsFunc(every.Names(), func(name string) bool { return !m.KeepsNoData(name) }) {
		v.add("backup.data", "must be declared once, as backup.data: none, since every runtime "+
			"declares runtimes.<name>.backup.data: none")
	}
	if minimum := MustParseVersion(RuntimeDataMinManagerVersion); m.declaresRuntimeBackup() &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because a runtime declares backup, which an older "+
				"manager refuses as an unknown field", minimum)
	}
	if minimum := MustParseVersion(RuntimeToolsMinManagerVersion); m.declaresRuntimeRequirements() &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because a runtime declares requirements, which an older "+
				"manager refuses as an unknown field", minimum)
	}
	if minimum := MustParseVersion(HookPlatformsMinManagerVersion); m.declaresHookPlatforms() &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because an operation, a health check or a preflight check names its "+
				"platforms, which an older manager refuses as an unknown field", minimum)
	}
	if minimum := MustParseVersion(PlatformFilesMinManagerVersion); m.declaresPlatformFiles() &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because a runtime file or a configuration entry names its platforms, "+
				"which an older manager cannot decode", minimum)
	}

	// parameters
	ValidateParameters(m.Parameters, &v)
	if minimum := MustParseVersion(TextParametersMinManagerVersion); m.declaresTextParameter() &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because a parameter has type %q, which an older "+
				"manager refuses as an unknown type", minimum, ParamText)
	}

	validateManaged(m, &v)
	validatePublished(m, &v)

	if m.Bundle.UncompressedSize < 0 {
		v.add("bundle.uncompressed_size", "must not be negative, got %s",
			m.Bundle.UncompressedSize)
	}

	if m.Requirements.CPUs < 0 {
		v.add("requirements.cpus", "must not be negative, got %d", m.Requirements.CPUs)
	}

	// requirements.ports -- an entry in the grammar, or a template that
	// parses, never junk
	for i, port := range m.Requirements.Ports {
		field := fmt.Sprintf("requirements.ports[%d]", i)
		text := strings.TrimSpace(string(port))
		switch {
		case text == "":
			v.add(field, "is empty")
		case strings.Contains(text, "{{"):
			// Resolvability is checked against the installation's
			// values; here only that it parses at all, so a
			// malformed template fails at `release verify` rather
			// than midway through an apply.
			if _, err := parseField(field, text); err != nil {
				v.add(field, "%s", AsError(err).Message)
			}
		default:
			if _, err := ParsePortEntry(text); err != nil {
				v.add(field, "must be [address:]port[/protocol], got %q: %s", text, err)
			}
		}
	}
	m.checkTemplateParameters(&v)
	if minimum := MustParseVersion(PortsMinManagerVersion); m.Compatibility.MinManagerVersion.LessThan(minimum) {
		if why := m.newPortsGrammar(); why != "" {
			v.add("compatibility.min_manager_version",
				"must be at least %s, because %s, which an older manager refuses", minimum, why)
		}
	}

	// images -- the pinning rule, and where the bytes come from
	if len(m.Images) == 0 {
		v.add("images", "must declare at least one image")
	}
	for _, name := range sortedImageNames(m.Images) {
		spec := m.Images[name]
		field := "images." + name
		if !imageName.MatchString(name) {
			v.add(field, "must be lowercase letters, digits and hyphens, "+
				"starting and ending with a letter or digit")
			continue
		}
		if !digestRef.MatchString(spec.Ref) {
			v.add(field, "must be pinned by digest (name@sha256:...), got %q", spec.Ref)
		}
		// A misspelled source is refused rather than defaulted. Both
		// plausible typos -- `bundled`, and `from` under the wrong image
		// -- fail towards a release the vendor believes ships its own
		// bytes and does not, which surfaces as a credential failure on
		// a customer's machine.
		switch spec.From {
		case ImageFromRegistry, ImageFromBundle, "":
		default:
			v.add(field+".from", "must be %s, got %q",
				joinImageSources(ImageSources), spec.From)
		}
	}

	// configuration
	for i, c := range m.Configuration {
		field := fmt.Sprintf("configuration[%d]", i)
		v.checkRelPath(field+".template", c.Template)
		if c.Target == "" {
			v.add(field+".target", "is required")
		} else if !path.IsAbs(c.Target) {
			v.add(field+".target", "must be an absolute path, got %q", c.Target)
		}
		v.checkFilePlatforms(field+".platforms", c.Platforms, m.Requirements.RunsOn(), "requirements.platforms")
	}
	m.checkTargetOverlap(&v)

	// secrets
	if m.Secrets.Schema != "" {
		v.checkRelPath("secrets.schema", m.Secrets.Schema)
	}
	if m.Secrets.Source != "" && !path.IsAbs(m.Secrets.Source) {
		v.add("secrets.source", "must be an absolute path, got %q", m.Secrets.Source)
	}
	if m.Secrets.RenderTo != "" && !path.IsAbs(m.Secrets.RenderTo) {
		v.add("secrets.render_to", "must be an absolute path, got %q", m.Secrets.RenderTo)
	}

	// operations
	for name, steps := range m.Operations {
		switch {
		case !slices.Contains(OperationNames, name):
			v.add("operations."+name, "is not an operation the manager runs; the operations are %s",
				strings.Join(OperationNames, ", "))
			continue
		case len(steps) == 0:
			v.add("operations."+name, "must declare at least one step")
		case len(steps) > 1 && name != OpMigrate:
			v.add("operations."+name, "may list several steps only for %s", OpMigrate)
		}
		for i, op := range steps {
			field := "operations." + name
			if len(steps) > 1 {
				field = fmt.Sprintf("operations.%s[%d]", name, i)
			}
			v.checkOperation(field, op)
			// A data operation's hook runs on no host whose runtime keeps
			// no data, Windows' included (RFC 0079 row 81).
			skipped := slices.Contains(dataOperations, name) && m.keepsNoDataOn(PlatformWindows)
			v.checkHookPlatforms(field, op.Platforms, op.Kind == OperationKindHook && !skipped, m)
			// Only migrate dispatches on the kind. The others hand the
			// step's command to the hook runner, and a runtime-service
			// step has none.
			if op.Kind == OperationKindRuntimeService && name != OpMigrate {
				v.add(field+".kind", "must be %q; only %s runs a %q",
					OperationKindHook, OpMigrate, OperationKindRuntimeService)
			}
			// Either value: an older manager refuses the key itself.
			if op.Restartable != nil && name != OpRestore {
				v.add(field+".restartable", "may be declared only on %s, whose hook a "+
					"`restore --resume` runs again", OpRestore)
			}
		}
	}
	if minimum := MustParseVersion(RestartableRestoreMinManagerVersion); slices.ContainsFunc(
		m.Operations[OpRestore], func(op OperationSpec) bool { return op.Restartable != nil }) &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because operations.%s declares restartable, which an older "+
				"manager refuses as an unknown field", minimum, OpRestore)
	}
	// A list is what an older manager cannot decode, which is the point
	// (OperationSteps), and the preamble pass turns that into "this needs
	// a newer manager" only when the manifest says so. Without the
	// declaration the vendor's customer is told their manifest has a
	// malformed operation instead.
	if minimum := MustParseVersion(MigrateStepsMinManagerVersion); len(m.Operations[OpMigrate]) > 1 &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because operations.%s lists several steps and an older "+
				"manager cannot read them", minimum, OpMigrate)
	}

	// tasks
	for _, name := range m.TaskNames() {
		v.checkTask("tasks."+name, name, m.Tasks[name])
	}
	if minimum := MustParseVersion(TasksMinManagerVersion); len(m.Tasks) > 0 &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because the release declares tasks and an older "+
				"manager cannot read them", minimum)
	}
	if minimum := MustParseVersion(TaskInputsMinManagerVersion); m.taskInputsDeclared() &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because a task declares inputs and an older "+
				"manager cannot read them", minimum)
	}

	// preflight
	for _, name := range m.PreflightNames() {
		v.checkPreflight("preflight."+name, name, m.Preflight[name])
		v.checkHookPlatforms("preflight."+name, m.Preflight[name].Platforms, true, m)
	}
	if total := m.PreflightTotal(); total > MaxPreflightTotal {
		v.add("preflight", "may take at most %s between its checks, and their timeouts add up to %s",
			MaxPreflightTotal, total)
	}
	if minimum := MustParseVersion(PreflightMinManagerVersion); len(m.Preflight) > 0 &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because the release declares preflight checks and an "+
				"older manager cannot read them", minimum)
	}

	// boot
	stageTotal := map[BootStage]time.Duration{}
	for i, step := range m.Boot {
		v.checkBootStep(fmt.Sprintf("boot[%d]", i), step, m, m.Boot[:i])
		stageTotal[step.Stage] += step.WorstCase()
	}
	for _, stage := range BootStages {
		if total := stageTotal[stage]; total > MaxBootStageTotal {
			v.add("boot", "may take at most %s at %s, each step's timeout counted twice for its start and "+
				"its stop, and twice more for an undo, and its steps there add up to %s", MaxBootStageTotal, stage, total)
		}
	}
	if minimum := MustParseVersion(BootMinManagerVersion); len(m.Boot) > 0 &&
		m.Compatibility.MinManagerVersion.LessThan(minimum) {
		v.add("compatibility.min_manager_version",
			"must be at least %s, because the release declares boot steps and an "+
				"older manager does not install them", minimum)
	}

	// backup.volumes
	//
	// A misspelled consistency is refused here rather than defaulted. The
	// two plausible typos -- `warm`, and `hot` under the wrong volume name
	// -- both fail towards a backup the vendor believes is fast and
	// correct, and silently defaulting to cold would hide the first while
	// silently accepting the second.
	for name, spec := range m.Backup.Volumes {
		field := "backup.volumes." + name
		if name == "" {
			v.add("backup.volumes", "has an entry with an empty volume name")
		}
		switch spec.Consistency {
		case VolumeCold, VolumeHot, VolumeExclude:
		case "":
			// An entry that declares nothing is refused rather than
			// defaulted to cold, and the generated schema requires
			// the key for the same reason. Leaving a volume out of
			// this map is already how a vendor asks for the default,
			// so a volume listed with no consistency is a
			// half-finished edit or a value that templated away to
			// empty -- both leave the vendor believing they declared
			// something they did not.
			//
			// The schema said this from the start: its enum is the
			// three values, so `consistency: ""` failed in an editor
			// and passed here. A loader more permissive than the
			// published schema is the disagreement this repository
			// generates the schema to avoid, and the strict side is
			// the right one to settle on.
			v.add(field+".consistency", "is required (%s); omit the volume entirely for the default",
				joinConsistencies(VolumeConsistencies))
		default:
			v.add(field+".consistency", "must be %s, got %q",
				joinConsistencies(VolumeConsistencies), spec.Consistency)
		}
	}

	// backup.off_machine
	switch m.Backup.OffMachine {
	case "":
	case OffMachineExpected:
		if minimum := MustParseVersion(BackupOffMachineMinManagerVersion); m.Compatibility.MinManagerVersion.LessThan(minimum) {
			v.add("compatibility.min_manager_version",
				"must be at least %s, because the release declares backup.off_machine and an "+
					"older manager refuses it", minimum)
		}
	default:
		v.add("backup.off_machine", "must be %q, or absent, got %q", OffMachineExpected, m.Backup.OffMachine)
	}

	// backup.data. Anything that says the product does keep data contradicts
	// it, and which of the two the vendor meant is theirs to say.
	switch m.Backup.Data {
	case "":
	case BackupDataNone:
		const keepsNone = "must not be declared beside backup.data: none, which says the product keeps no data"
		for _, op := range dataOperations {
			if len(m.Operations[op]) > 0 {
				v.add("operations."+op, keepsNone)
			}
		}
		if len(m.Backup.Volumes) > 0 {
			v.add("backup.volumes", keepsNone)
		}
		if m.Backup.OffMachine != "" {
			v.add("backup.off_machine", keepsNone)
		}
		for _, f := range []struct {
			name  string
			value int
		}{
			{"database_schema_min", m.Compatibility.DatabaseSchemaMin},
			{"database_schema_max", m.Compatibility.DatabaseSchemaMax},
			{"database_schema_produces", m.Compatibility.DatabaseSchemaProduces},
		} {
			if f.value != 0 {
				v.add("compatibility."+f.name, keepsNone)
			}
		}
		if minimum := MustParseVersion(BackupNoDataMinManagerVersion); m.Compatibility.MinManagerVersion.LessThan(minimum) {
			v.add("compatibility.min_manager_version",
				"must be at least %s, because the release declares backup.data and an "+
					"older manager refuses it", minimum)
		}
	default:
		v.add("backup.data", "must be %q, or absent, got %q", BackupDataNone, m.Backup.Data)
	}

	// health
	seenCheck := map[string]bool{}
	for i, c := range m.Health.Checks {
		field := fmt.Sprintf("health.checks[%d]", i)
		if c.Name == "" {
			v.add(field+".name", "is required")
		} else if seenCheck[c.Name] {
			v.add(field+".name", "duplicate health check name %q", c.Name)
		} else {
			seenCheck[c.Name] = true
		}
		switch c.Type {
		case HealthHTTP:
			if c.URL == "" {
				v.add(field+".url", "is required for type %q", HealthHTTP)
			}
		case HealthTCP:
			if c.Address == "" {
				v.add(field+".address", "is required for type %q", HealthTCP)
			} else if _, port, err := net.SplitHostPort(c.Address); err != nil || port == "" {
				// The prober dials it as written, so with no port it could
				// never pass.
				v.add(field+".address", "must be host:port, got %q", c.Address)
			}
		case HealthCommand:
			if len(c.Command) == 0 {
				v.add(field+".command", "is required for type %q", HealthCommand)
			} else {
				v.checkRelPath(field+".command[0]", c.Command[0])
			}
		case "":
			v.add(field+".type", "is required (%q, %q or %q)", HealthHTTP, HealthTCP, HealthCommand)
		default:
			v.add(field+".type", "unknown health check type %q", c.Type)
		}
		if c.StartPeriod < 0 {
			v.add(field+".start_period", "must not be negative")
		}
		v.checkHookPlatforms(field, c.Platforms, c.Type == HealthCommand, m)
	}

	// compatibility
	//
	// Negative schema numbers are refused by name rather than ignored.
	// Every check that reads one is guarded by `> 0` so that an *absent*
	// declaration decides nothing -- which means a negative one decides
	// nothing either, while looking to a vendor like a declaration they
	// made. For database_schema_produces that is the difference between a
	// release being refused by the unattended gate and passing its schema
	// half without being looked at.
	for _, f := range []struct {
		name  string
		value int
	}{
		{"database_schema_min", m.Compatibility.DatabaseSchemaMin},
		{"database_schema_max", m.Compatibility.DatabaseSchemaMax},
		{"database_schema_produces", m.Compatibility.DatabaseSchemaProduces},
	} {
		if f.value < 0 {
			v.add("compatibility."+f.name,
				"must not be negative, and is %d", f.value)
		}
	}
	switch m.Compatibility.Database {
	case "":
	case DatabaseNone:
		// A schema number or a migrate step beside it contradicts it, and
		// which of the two the vendor meant is theirs to say.
		for _, f := range []struct {
			name  string
			value int
		}{
			{"database_schema_min", m.Compatibility.DatabaseSchemaMin},
			{"database_schema_max", m.Compatibility.DatabaseSchemaMax},
			{"database_schema_produces", m.Compatibility.DatabaseSchemaProduces},
		} {
			if f.value != 0 {
				v.add("compatibility."+f.name,
					"must not be declared beside database: none, which says the release keeps no database")
			}
		}
		if len(m.Operations[OpMigrate]) > 0 {
			v.add("operations.migrate",
				"must not be declared beside compatibility.database: none, which says the release keeps no database")
		}
		if minimum := MustParseVersion(NoDatabaseMinManagerVersion); m.Compatibility.MinManagerVersion.LessThan(minimum) {
			v.add("compatibility.min_manager_version",
				"must be at least %s, because the release declares compatibility.database and an "+
					"older manager cannot read it", minimum)
		}
	default:
		v.add("compatibility.database", "must be none, or absent, and is %q", m.Compatibility.Database)
	}
	if m.Compatibility.DatabaseSchemaMin > 0 && m.Compatibility.DatabaseSchemaMax > 0 &&
		m.Compatibility.DatabaseSchemaMin > m.Compatibility.DatabaseSchemaMax {
		v.add("compatibility", "database_schema_min (%d) exceeds database_schema_max (%d)",
			m.Compatibility.DatabaseSchemaMin, m.Compatibility.DatabaseSchemaMax)
	}

	// retention
	if m.Retention.Releases < 1 {
		v.add("retention.releases", "must keep at least 1 release")
	}
	if m.Retention.Backups < 1 {
		v.add("retention.backups", "must keep at least 1 backup")
	}

	// extensions -- namespaced keys only, so a typo'd core field cannot
	// hide inside a vendor block
	for ns := range m.Extensions {
		if !strings.Contains(ns, ".") && !strings.Contains(ns, "/") {
			v.add("extensions."+ns, "must be namespaced, e.g. example.com/%s", ns)
		}
	}

	return v.err()
}

// Operation looks up a manifest-declared operation by name, for an
// installation on runtime on a host on platform.
func (m *Manifest) Operation(runtime, name, platform string) (OperationSpec, bool) {
	steps := m.OperationSteps(runtime, name, platform)
	if len(steps) == 0 {
		return OperationSpec{}, false
	}
	return steps[0], true
}

// OperationSteps returns every step of a named operation, in order, for an
// installation on runtime on a host on platform. Only `migrate` may have more
// than one; for the rest this is Operation as a list. A runtime that keeps no
// data finds no `backup`, `restore` or `migrate`, as a release that declared
// none (RFC 0084 decision 9), and a step narrowed off platform is not there
// (RFC 0079 decision 6).
func (m *Manifest) OperationSteps(runtime, name, platform string) []OperationSpec {
	if slices.Contains(dataOperations, name) && m.KeepsNoData(runtime) {
		return nil
	}
	var steps []OperationSpec
	for _, step := range m.Operations[name] {
		if onPlatform(step.Platforms, platform) {
			steps = append(steps, step)
		}
	}
	return steps
}

// NarrowsOperation is whether some step of the named operation is narrowed to
// platforms, so that on some host it does not run.
func (m *Manifest) NarrowsOperation(name string) bool {
	return slices.ContainsFunc(m.Operations[name], func(s OperationSpec) bool { return s.Platforms != nil })
}

// dataOperations are the operations about a product's data, which a release
// that keeps none does not declare (RFC 0063 decision 3).
var dataOperations = []string{OpBackup, OpRestore, OpMigrate}

// ImageRefs returns every image reference in a stable order, so pull plans and
// dry-run output do not shuffle between runs.
//
// Every image, bundled or not, under the reference the manifest pins: this
// answers "what does this release consist of". Two neighbouring questions have
// different answers -- what a deployment fetches from a registry is
// PulledImageRefs, and what the daemon must resolve is RuntimeImageRefs.
func (m *Manifest) ImageRefs() []string {
	names := sortedImageNames(m.Images)
	refs := make([]string, 0, len(names))
	for _, n := range names {
		refs = append(refs, m.Images[n].Ref)
	}
	return refs
}

func isSupportedAPIVersion(v APIVersion) bool { return slices.Contains(SupportedAPIVersions, v) }

func joinAPIVersions(vs []APIVersion) string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = string(v)
	}
	return strings.Join(out, ", ")
}

func joinConsistencies(vs []VolumeConsistency) string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = strconv.Quote(string(v))
	}
	return strings.Join(out, ", ")
}

// validationErrors accumulates field-level complaints so Validate can report
// every problem in one pass.
type validationErrors struct {
	problems []string
}

func (v *validationErrors) add(field, format string, args ...any) {
	p := fmt.Sprintf("%s: %s", field, fmt.Sprintf(format, args...))
	// A map key from the bundle reaches the terminal as written, so a
	// character the terminal would act on is escaped rather than sent.
	if strings.IndexFunc(p, func(r rune) bool { return !strconv.IsPrint(r) }) >= 0 {
		q := strconv.Quote(p)
		p = q[1 : len(q)-1]
	}
	v.problems = append(v.problems, p)
}

// checkRelPath enforces the manifest rule that every bundle-relative path
// stays inside the release root. This is a contract check, not a security
// boundary -- extraction and rendering enforce containment through os.Root.
// checkOperation validates one step of a named operation.
func (v *validationErrors) checkOperation(field string, op OperationSpec) {
	switch op.Kind {
	case OperationKindRuntimeService:
		if op.Service == "" {
			v.add(field+".service", "is required for kind %q", OperationKindRuntimeService)
		}
		if len(op.Command) > 0 {
			v.add(field+".command", "is not allowed for kind %q; use the service's own entrypoint",
				OperationKindRuntimeService)
		}
	case OperationKindHook:
		if len(op.Command) == 0 {
			v.add(field+".command", "is required for kind %q", OperationKindHook)
		} else {
			v.checkRelPath(field+".command[0]", op.Command[0])
		}
		if op.Service != "" {
			v.add(field+".service", "is not allowed for kind %q", OperationKindHook)
		}
	case "":
		v.add(field+".kind", "is required (%q or %q)", OperationKindRuntimeService, OperationKindHook)
	default:
		v.add(field+".kind", "must be %q or %q, got %q",
			OperationKindRuntimeService, OperationKindHook, op.Kind)
	}
	if op.Timeout < 0 {
		v.add(field+".timeout", "must be positive")
	}
}

// checkPreflight validates one declared preflight check.
func (v *validationErrors) checkPreflight(field, name string, c PreflightCheck) {
	if !taskName.MatchString(name) {
		v.add(field, "is not a valid check name; names are lowercase alphanumeric "+
			"with dashes, 1-63 characters, starting with a letter")
	}
	if len(c.Command) == 0 {
		v.add(field+".command", "is required")
	} else {
		v.checkRelPath(field+".command[0]", c.Command[0])
	}
	// Both are printed on the operator's terminal by `doctor`, from a bundle
	// whose signature is optional.
	if strings.TrimSpace(c.Description) == "" {
		v.add(field+".description", "is required")
	} else if err := checkText(c.Description); err != nil {
		v.add(field+".description", "%s", AsError(err).Message)
	}
	if err := checkText(c.Remedy); err != nil {
		v.add(field+".remedy", "%s", AsError(err).Message)
	}
	switch {
	case c.Timeout < 0:
		v.add(field+".timeout", "must be positive")
	case c.Timeout.Duration() > MaxPreflightTimeout:
		v.add(field+".timeout", "must be at most %s", MaxPreflightTimeout)
	}
}

// checkStepCommand checks a step's command or undo: a file of the release, and
// nothing systemd would refuse in the unit's command line, refused where the
// vendor sees it rather than on the host.
func (v *validationErrors) checkStepCommand(field string, command []string) {
	v.checkRelPath(field+"[0]", command[0])
	if strings.ContainsFunc(command[0], func(r rune) bool { return unicode.IsControl(r) || strings.ContainsRune(`"'\`, r) }) {
		v.add(field+"[0]", "must not hold a quote, a backslash or a control character, "+
			"which systemd refuses in a unit's command")
	}
	for i, arg := range command[1:] {
		if strings.ContainsRune(arg, 0) {
			v.add(fmt.Sprintf("%s[%d]", field, i+1), "holds a NUL, which no command's argument can carry")
		}
	}
}

// checkBootStep validates one declared boot step against the release that
// declares it and the steps listed before it.
func (v *validationErrors) checkBootStep(field string, s BootStepSpec, m *Manifest, before []BootStepSpec) {
	switch {
	case !taskName.MatchString(s.Name):
		v.add(field+".name", "%q is not a valid step name; names are lowercase alphanumeric "+
			"with dashes, 1-63 characters, starting with a letter", s.Name)
	case slices.ContainsFunc(before, func(b BootStepSpec) bool { return b.Name == s.Name }):
		v.add(field+".name", "repeats the step %q; each step's name is its unit's, so it must be unique", s.Name)
	}
	switch s.Stage {
	case BootBeforeNetwork, BootBeforeServices:
	case "":
		v.add(field+".stage", "is required (%s or %s)", BootBeforeNetwork, BootBeforeServices)
	default:
		v.add(field+".stage", "must be %s or %s, got %q", BootBeforeNetwork, BootBeforeServices, s.Stage)
	}
	if len(s.Command) == 0 {
		v.add(field+".command", "is required")
	} else {
		v.checkStepCommand(field+".command", s.Command)
	}
	if s.Undo != nil && len(s.Undo) == 0 {
		v.add(field+".undo", "must name a command; omit it for a step with no undo")
	} else if len(s.Undo) > 0 {
		v.checkStepCommand(field+".undo", s.Undo)
	}
	if s.Profiles != nil && len(s.Profiles) == 0 {
		v.add(field+".profiles", "must list at least one profile; omit it for every selection")
	}
	declared := m.ProfileNames()
	for i, p := range s.Profiles {
		switch {
		case slices.Contains(s.Profiles[:i], p):
			v.add(field+".profiles", "lists %q twice", p)
		case !slices.Contains(declared, p):
			v.add(field+".profiles", "names %q, which no runtime's profiles declare", p)
		}
	}
	platforms := m.Requirements.RunsOn()
	if s.Platforms != nil {
		v.checkPlatforms(field+".platforms", s.Platforms)
		for _, p := range s.Platforms {
			if slices.Contains(KnownPlatforms, p) && !slices.Contains(platforms, p) {
				v.add(field+".platforms", "lists %s, which requirements.platforms does not", p)
			}
		}
		platforms = s.Platforms
	}
	// The permissive side enumerated (RFC 0010): a step runs under the
	// system's systemd, so linux is the only platform it can name, and that
	// is also what keeps it away from a native runtime (§5.1).
	if slices.ContainsFunc(platforms, func(p Platform) bool { return p != PlatformLinux }) {
		v.add(field+".platforms", "may name %s alone, since a boot step runs under systemd's system manager; "+
			"the step is for %s, so narrow it with `platforms: [%s]`", PlatformLinux, JoinPlatforms(platforms), PlatformLinux)
	}
	switch {
	case s.Timeout < 0:
		v.add(field+".timeout", "must be positive")
	case s.Timeout.Duration() > MaxBootTimeout:
		v.add(field+".timeout", "must be at most %s; a longer wait belongs in a service", MaxBootTimeout)
	}
	switch s.OnFailure {
	case "", BootContinue:
	case BootHoldServices:
		if s.Stage == BootBeforeNetwork {
			v.add(field+".on_failure", "may be %s only at %s: a %s step never blocks boot",
				BootHoldServices, BootBeforeServices, BootBeforeNetwork)
		}
	default:
		v.add(field+".on_failure", "must be %s or %s, got %q", BootContinue, BootHoldServices, s.OnFailure)
	}
}

// checkText holds a check's description and remedy to one printable line. A
// bidi override is not a control character, and would let a bundle reorder the
// line `doctor` prints.
func checkText(raw string) error {
	if err := ValidateSingleLine(raw, maxTaskDescriptionLen); err != nil {
		return err
	}
	if strings.IndexFunc(raw, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return ValidationError(nil, "must be one line, with no control or formatting characters")
	}
	return nil
}

// checkTask validates one declared task.
func (v *validationErrors) checkTask(field, name string, t TaskSpec) {
	if !taskName.MatchString(name) {
		v.add(field, "is not a valid task name; names are lowercase alphanumeric "+
			"with dashes, 1-63 characters, starting with a letter")
	}
	if t.Service == "" {
		v.add(field+".service", "is required")
	}
	// Required, unlike a migration service's: the service's own command is
	// the deployment's long-running process, and a task that started it
	// again would be a second copy of the product rather than a job.
	switch {
	case len(t.Command) == 0:
		v.add(field+".command", "is required")
	case strings.TrimSpace(t.Command[0]) == "":
		// Compose would be asked to run an executable with no name, and
		// the task would fail only when an operator ran it.
		v.add(field+".command", "must name a program first")
	}
	// One line with no control characters, because `task list` prints it
	// to the operator's terminal as a table cell, and a bundle's signature
	// is optional.
	if err := ValidateSingleLine(t.Description, maxTaskDescriptionLen); err != nil {
		v.add(field+".description", "%s", AsError(err).Message)
	}
	// Compared back to its own spelling, so an empty entry -- which
	// ParseMode reads as production -- and " dev " are refused rather than
	// matched by accident.
	for _, mode := range t.Modes {
		if parsed, err := ParseMode(mode); err != nil || parsed.Describe() != mode {
			v.add(field+".modes", "must list modes as %s or production, got %q",
				joinModes(), mode)
		}
	}
	if t.Timeout < 0 {
		v.add(field+".timeout", "must be positive")
	}
	for _, input := range t.InputNames() {
		at := field + ".inputs." + input
		if !taskInputName.MatchString(input) {
			v.add(at, "is not a valid input name; names are lowercase alphanumeric "+
				"with underscores, starting with a letter")
		}
		if err := ValidateSingleLine(t.Inputs[input].Description, maxTaskDescriptionLen); err != nil {
			v.add(at+".description", "%s", AsError(err).Message)
		}
		if t.Inputs[input].MaxSize < 0 {
			v.add(at+".max_size", "must be positive")
		}
	}
	// Every placeholder names a declared input, and an unterminated one is
	// refused rather than reaching the container as literal text.
	for _, arg := range t.Command {
		matches := inputPlaceholder.FindAllStringSubmatch(arg, -1)
		if strings.Count(arg, "{inputs.") != len(matches) {
			v.add(field+".command", "has an unterminated {inputs.<name>} in %q", arg)
		}
		for _, m := range matches {
			if _, ok := t.Inputs[m[1]]; !ok {
				v.add(field+".command", "names {inputs.%s}, which the task does not declare", m[1])
			}
		}
	}
}

// taskInputsDeclared is any task carrying the `inputs` key, empty included:
// strict decoding refuses the key, not its contents.
func (m *Manifest) taskInputsDeclared() bool {
	for _, t := range m.Tasks {
		if t.Inputs != nil {
			return true
		}
	}
	return false
}

func (v *validationErrors) checkRelPath(field, p string) {
	switch {
	case p == "":
		v.add(field, "is required")
	case path.IsAbs(p):
		v.add(field, "must be relative to the release root, got %q", p)
	case p != path.Clean(p):
		v.add(field, "must be a clean path, got %q (did you mean %q?)", p, path.Clean(p))
	case p == ".." || strings.HasPrefix(p, "../"):
		v.add(field, "must not escape the release root, got %q", p)
	}
}

// checkPlatforms checks one platforms list. Written empty, it would name a
// release or profile that runs nowhere, or read as absent and mean Linux
// alone, so it is refused (.telltale/logs/macos-host.md).
func (v *validationErrors) checkPlatforms(field string, platforms []Platform) {
	if len(platforms) == 0 {
		v.add(field, "must list at least one platform")
	}
	for i, p := range platforms {
		switch {
		case !slices.Contains(KnownPlatforms, p):
			v.add(field, "%q is not a platform: it takes %s", p, JoinPlatforms(KnownPlatforms))
		case slices.Contains(platforms[:i], p):
			v.add(field, "lists %s twice", p)
		}
	}
}

func (v *validationErrors) err() error {
	if len(v.problems) == 0 {
		return nil
	}
	sort.Strings(v.problems)
	return ValidationError(nil, "manifest is invalid:\n  - %s", strings.Join(v.problems, "\n  - "))
}
