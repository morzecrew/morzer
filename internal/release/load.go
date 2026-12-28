// Package release loads release bundles from disk into domain types.
//
// It exists as a separate package because domain is restricted to stdlib and
// semver: a YAML decoder does not belong there. Domain owns the types and the
// validation rules; this package owns turning bytes into those types and
// turning decoder errors into messages a bundle author can act on.
package release

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// ManifestFileName is the manifest at the root of every bundle.
const ManifestFileName = "manifest.yaml"

// VersionFileName is an optional convenience file. When present it must agree
// with the manifest: a bundle whose two version statements disagree is one
// nobody can reason about.
const VersionFileName = "VERSION"

// ReleaseNotesFileName is what `release new` writes and declares as
// `metadata.release_notes`.
//
// A convention for the author, not a fallback for the reader: Notes reads the
// declaration and nothing else, so this name has no meaning to a bundle that
// does not point at it.
const ReleaseNotesFileName = "RELEASE.md"

// Load reads and validates a release from an unpacked bundle directory.
//
// The digest is computed over the whole tree, so identity is content-based
// rather than trusting what the manifest claims about itself.
func Load(dir string) (domain.Release, error) {
	return loadFrom(dir, "", atomicfs.DigestTree)
}

// LoadWithDigest is Load with the tree's digest taken by digest, which is
// handed the directory's absolute path: a caller that keeps the digest of a
// release it already hashed passes one that reuses it (#724).
func LoadWithDigest(dir string, digest func(string) (string, error)) (domain.Release, error) {
	return loadFrom(dir, "", digest)
}

// LoadAs is Load naming `source` in whatever it refuses, instead of the
// directory it actually read.
//
// For the same reason LoadManifestAs exists, one level up: a source that has to
// unpack an archive before it can read the bundle reads an extracted copy, and
// naming that copy points the operator at a directory they never chose and
// which is removed on the way out. The archive is the shape a vendor publishes,
// so that is the install path most operators take.
//
// An empty `source` means "name what you read", which is what Load passes. The
// distinction from LoadManifestAs is deliberate: that one is handed a source by
// a caller that has decided to override, and an empty string there is a bug,
// while here the empty case is the un-overridden default and has a caller.
func LoadAs(dir, source string) (domain.Release, error) {
	return loadFrom(dir, source, atomicfs.DigestTree)
}

func loadFrom(dir, source string, digestTree func(string) (string, error)) (domain.Release, error) {
	named := func(real string) string {
		if source != "" {
			return source
		}
		return real
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		return domain.Release{}, domain.ValidationError(err, "cannot resolve %s", named(dir))
	}

	info, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return domain.Release{}, domain.ValidationError(domain.ErrReleaseNotFound,
				"no release bundle at %s", named(abs)).
				WithHint("check the path, or run `morzer release list` to see installed releases")
		}
		return domain.Release{}, domain.ValidationError(err, "cannot read %s", named(abs))
	}
	if !info.IsDir() {
		return domain.Release{}, domain.ValidationError(nil,
			"%s is not a directory", named(abs)).
			WithHint("a bundle is a directory containing %s, or a tar.zst archive of one, "+
				"which `morzer release archive` writes", ManifestFileName)
	}

	manifestPath := filepath.Join(abs, ManifestFileName)
	manifest, err := LoadManifestAs(manifestPath, named(manifestPath))
	if err != nil {
		return domain.Release{}, err
	}

	if err := checkVersionFile(abs, manifest.Metadata.Version); err != nil {
		return domain.Release{}, err
	}

	digest, err := digestTree(abs)
	if err != nil {
		return domain.Release{}, err
	}

	rel := domain.Release{Manifest: manifest, Root: abs, Digest: digest}

	if err := checkReferencedFiles(rel); err != nil {
		return domain.Release{}, err
	}
	if err := checkDerivedValuesFloor(rel); err != nil {
		return domain.Release{}, err
	}
	if err := checkPlatformValuesFloor(rel); err != nil {
		return domain.Release{}, err
	}

	// After the declared paths, because a bundle missing its templates is a
	// more basic problem than one whose image layout disagrees with its
	// manifest, and reporting the smaller problem first sends an author down
	// the wrong road.
	if err := checkBundledImages(rel); err != nil {
		return domain.Release{}, err
	}

	return rel, nil
}

// LoadManifest reads, decodes, defaults and validates one manifest file.
func LoadManifest(path string) (domain.Manifest, error) {
	return LoadManifestAs(path, path)
}

// LoadManifestAs is LoadManifest naming `source` in whatever it refuses,
// instead of the file it actually read.
//
// The two differ only where the bytes came from a copy. A plan stages the
// bundle into a temporary directory to read it, and every message naming that
// directory points the operator at a path they never chose and which is gone
// before they can go and look at it. ParseManifest prefixes the source so an
// author with several bundles open knows which one is being complained about,
// and a temp path answers that question with a path they cannot place.
//
// Callers reading a file the operator named pass LoadManifest and get the two
// arguments equal, which is the honest default: naming the file you read is
// right everywhere except when you read a copy on their behalf.
//
// `source` must not be empty, and there is deliberately no fallback for it. An
// empty one renders as `error: : manifest is invalid:`, which is loud, wrong in
// a way nobody can mistake for intended, and caught by the assertions in
// `TestAFirstInstallRefusesADeprecatedBundle`. Quietly substituting `path`
// would turn a caller's mistake into the exact defect this function exists to
// remove, and leave it to be found by an operator instead of by a test.
func LoadManifestAs(path, source string) (domain.Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return domain.Manifest{}, domain.ValidationError(domain.ErrReleaseNotFound,
				"no manifest at %s", source).
				WithHint("every release bundle must contain a %s at its root", ManifestFileName)
		}
		return domain.Manifest{}, domain.ValidationError(err, "cannot read %s", source)
	}
	return ParseManifest(data, source)
}

// managerVersion is the running manager's own version, recorded once at
// startup so ParseManifest can answer the question in checkManagerVersion.
//
// Package state rather than a parameter because Load and ParseManifest have
// dozens of call sites, almost none of which care -- and because this is a
// build-time constant of the process, not something that varies per call. Zero
// means unknown, which skips the check: the strict decode still runs, so an
// unset version costs the better error message and nothing else.
var managerVersion domain.Version

// SetManagerVersion records the running manager's version. Called once from
// the CLI at startup; tests set it directly.
func SetManagerVersion(v domain.Version) { managerVersion = v }

// ParseManifest decodes manifest bytes.
//
// Decoding is strict: an unknown field is an error, not a silently ignored
// key. A typo in a manifest field would otherwise mean the manager quietly
// uses a default while the author believes they configured something.
//
// That strictness has a cost the manifest's own compatibility block was meant
// to cover and cannot: `min_manager_version` is read by CheckUpgrade, which
// runs on an *already decoded* manifest, so a release using a field this
// manager predates fails here first and reports a typo. checkManagerVersion is
// the lenient pass that lets the release say what it actually needs.
func ParseManifest(data []byte, source string) (domain.Manifest, error) {
	var m domain.Manifest

	// Before the strict decode, or the unknown field wins the race and the
	// operator is told about a typo in a file they did not write.
	if err := checkManagerVersion(data, source); err != nil {
		return domain.Manifest{}, err
	}

	if err := yaml.UnmarshalWithOptions(data, &m,
		yaml.Strict(),
		yaml.DisallowUnknownField(),
		yaml.UseJSONUnmarshaler(),
	); err != nil {
		return domain.Manifest{}, decodeError(err, source, "manifest")
	}

	m.ApplyDefaults()

	// Validate reads the decoded manifest, where a key written as null is
	// absent, so the keys written so are held to their floors apart (#673).
	err := m.Validate()
	if err == nil {
		err = m.CheckNullKeys(nullKeys(data))
	}
	if err != nil {
		// Prefix the source so an author with several bundles open
		// knows which file is being complained about.
		e := domain.AsError(err)
		return domain.Manifest{}, domain.ValidationError(err, "%s: %s", source, e.Message)
	}

	// Deprecation is deliberately not checked here: it is a warning, not a
	// rejection -- the contract promises to read every published version
	// until it is explicitly withdrawn. The consumers that face an operator
	// surface it via Manifest.DeprecationWarning: update when it resolves a
	// bundle, and `release verify` for the vendor's own CI.

	return m, nil
}

// LoadSecretSchema reads the secret schema a manifest declares.
//
// A release without a secret schema is valid -- not every product has
// secrets -- and yields an empty schema rather than an error.
func LoadSecretSchema(rel domain.Release) (domain.SecretSchema, error) {
	if rel.Manifest.Secrets.Schema == "" {
		return domain.SecretSchema{}, nil
	}

	path, err := rel.Path(rel.Manifest.Secrets.Schema)
	if err != nil {
		return domain.SecretSchema{}, err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return domain.SecretSchema{}, domain.ValidationError(domain.ErrNotFound,
				"the manifest declares secrets.schema %q but the file is missing",
				rel.Manifest.Secrets.Schema).
				WithHint("a declared-but-missing schema is a broken bundle; " +
					"remove the declaration or ship the file")
		}
		return domain.SecretSchema{}, domain.ValidationError(err, "cannot read %s", path)
	}

	var schema domain.SecretSchema
	if err := yaml.UnmarshalWithOptions(data, &schema,
		yaml.Strict(),
		yaml.DisallowUnknownField(),
		yaml.UseJSONUnmarshaler(),
	); err != nil {
		return domain.SecretSchema{}, decodeError(err, path, "secret schema")
	}

	if err := schema.Validate(); err != nil {
		e := domain.AsError(err)
		return domain.SecretSchema{}, domain.ValidationError(err, "%s: %s", path, e.Message)
	}
	// An older manager decodes the schema strictly and would call `owner` an
	// unknown field. Declaring the floor makes the manifest preamble refuse
	// the bundle as needing a newer manager first (RFC 0032 decision 8).
	if minimum := domain.MustParseVersion(domain.SecretOwnerMinManagerVersion); schema.DeclaresOwner() &&
		rel.Manifest.Compatibility.MinManagerVersion.LessThan(minimum) {
		declared := "none"
		if v := rel.Manifest.Compatibility.MinManagerVersion; !v.IsZero() {
			declared = v.String()
		}
		return domain.SecretSchema{}, domain.ValidationError(nil,
			"%s: a secret declares owner, so compatibility.min_manager_version must be at least %s, "+
				"and the manifest declares %s", path, minimum, declared).
			WithHint("an older manager cannot read owner; the floor makes it say it is too old instead")
	}
	if minimum := domain.MustParseVersion(domain.SecretEnvMinManagerVersion); schema.DeclaresEnv() &&
		rel.Manifest.Compatibility.MinManagerVersion.LessThan(minimum) {
		declared := "none"
		if v := rel.Manifest.Compatibility.MinManagerVersion; !v.IsZero() {
			declared = v.String()
		}
		return domain.SecretSchema{}, domain.ValidationError(nil,
			"%s: a secret declares env, so compatibility.min_manager_version must be at least %s, "+
				"and the manifest declares %s", path, minimum, declared).
			WithHint("an older manager cannot read env; the floor makes it say it is too old instead")
	}
	if minimum := domain.MustParseVersion(domain.AgeHybridKeyMinManagerVersion); schema.DeclaresHybridKey() &&
		rel.Manifest.Compatibility.MinManagerVersion.LessThan(minimum) {
		declared := "none"
		if v := rel.Manifest.Compatibility.MinManagerVersion; !v.IsZero() {
			declared = v.String()
		}
		return domain.SecretSchema{}, domain.ValidationError(nil,
			"%s: a secret is generated as age-hybrid-key, so compatibility.min_manager_version must be "+
				"at least %s, and the manifest declares %s", path, minimum, declared).
			WithHint("an older manager cannot generate age-hybrid-key; the floor makes it say it is too old instead")
	}
	// A key written as null decodes as absent, past the checks above (#673).
	if err := rel.Manifest.CheckSecretSchemaNullKeys(nullKeys(data)); err != nil {
		return domain.SecretSchema{}, domain.ValidationError(err, "%s: %s", path, domain.AsError(err).Message)
	}
	// A migrate or a task runs with the manager's own variables applied
	// over the env file, so a secret by one of those names would be
	// replaced in that run silently. Only the names the manager sets: an
	// image may read others under its product's prefix (RFC 0064).
	oneShot := ports.ServiceEnvNames(rel.Name())
	for _, d := range schema.Secrets {
		if d.Env != "" && (slices.Contains(oneShot, d.Env) || strings.HasPrefix(d.Env, domain.TaskInputEnv(""))) {
			return domain.SecretSchema{}, domain.ValidationError(nil,
				"%s: secret %q is delivered as %s, which the manager sets in every migrate and task run, "+
					"over the env file", path, d.Name, d.Env).
				WithHint("deliver it under another name; the manager sets %s",
					strings.Join(append(oneShot, domain.TaskInputEnv("")+"*"), ", "))
		}
	}
	return schema, nil
}

// checkDerivedValuesFloor refuses a configuration template that calls a
// function whose value derives from the installation under a manifest
// declaring an older manager (RFC 0065 decision 4). That manager has none of
// them and would fail at the render, partway through `apply`; the floor makes
// it refuse the bundle as too new instead. Checked when a bundle loads, so
// `release verify` and every manager that has the functions refuse it too.
func checkDerivedValuesFloor(rel domain.Release) error {
	return checkTemplateFloor(rel, domain.DerivedValuesMinManagerVersion, "calls", domain.DerivedValueCalls,
		"an older manager has none of hash, pick, shuffle or intRange; the floor makes it say it is too old instead")
}

// checkPlatformValuesFloor is checkDerivedValuesFloor for `.Host` and
// `.Installation.Runtime` (RFC 0080 decision 7), found at any dot (decision
// 20).
func checkPlatformValuesFloor(rel domain.Release) error {
	return checkTemplateFloor(rel, domain.PlatformValuesMinManagerVersion, "reads", domain.PlatformValueFields,
		"an older manager has neither .Host nor .Installation.Runtime and fails at the render; "+
			"the floor makes it say it is too old instead")
}

// checkTemplateFloor refuses a configuration template in which find finds
// something, under a manifest declaring a manager older than floor.
func checkTemplateFloor(rel domain.Release, floor, verb string, find func(name string, raw []byte) []string, hint string) error {
	minimum := domain.MustParseVersion(floor)
	declaredVersion := rel.Manifest.Compatibility.MinManagerVersion
	if !declaredVersion.LessThan(minimum) || len(rel.Manifest.Configuration) == 0 {
		return nil
	}
	root, err := os.OpenRoot(rel.Root)
	if err != nil {
		return domain.ValidationError(err, "cannot read the release at %s", rel.Root)
	}
	defer func() { _ = root.Close() }()

	var problems []string
	for i, c := range rel.Manifest.Configuration {
		// One that cannot be read here is the renderer's to report, with
		// the reason; this check is about what a file uses.
		raw, err := root.ReadFile(filepath.FromSlash(c.Template))
		if err != nil {
			continue
		}
		if found := find(c.Template, raw); len(found) > 0 {
			problems = append(problems, fmt.Sprintf("configuration[%d].template: %s %s %s",
				i, c.Template, verb, strings.Join(found, ", ")))
		}
	}
	if len(problems) == 0 {
		return nil
	}
	declared := "none"
	if !declaredVersion.IsZero() {
		declared = declaredVersion.String()
	}
	return domain.ValidationError(nil,
		"%s, so compatibility.min_manager_version must be at least %s, and the manifest declares %s",
		strings.Join(problems, "; "), minimum, declared).
		WithHint("%s", hint)
}

// DeclaredBundleSize reads `bundle.uncompressed_size` out of manifest bytes.
//
// Lenient about the *document*, strict about the *field*, and the split matters.
//
// This runs on the first entry of an archive that has not been verified, and it
// must succeed against a manifest written for a newer manager -- so YAML it
// cannot parse at all is left to the strict decode, which reports it properly,
// with a position, once the archive is on disk.
//
// But a `bundle.uncompressed_size` that is present and unreadable is refused
// rather than treated as absent. Absent means the default ceiling; unreadable
// would mean extracting under that ceiling on the strength of a declaration
// nobody could parse, which is the permissive reading of the one field that
// gates untrusted bytes.
func DeclaredBundleSize(manifest []byte) (int64, error) {
	var p struct {
		Bundle struct {
			UncompressedSize string `yaml:"uncompressed_size"`
		} `yaml:"bundle"`
	}
	if err := yaml.Unmarshal(manifest, &p); err != nil {
		return 0, nil
	}
	raw := strings.TrimSpace(p.Bundle.UncompressedSize)
	if raw == "" {
		return 0, nil
	}

	var size domain.ByteSize
	if err := size.UnmarshalText([]byte(raw)); err != nil {
		// A value that is there and unreadable is not the same as one
		// that is absent. Reading it as absent would extract under the
		// default ceiling on the strength of a declaration nobody could
		// parse, which is the permissive reading of a field that gates
		// untrusted bytes.
		return 0, domain.ValidationError(err,
			"the bundle declares an uncompressed size of %q, which is not a size", raw).
			WithHint("bundle.uncompressed_size looks like 12GiB or 512MiB")
	}
	if size < 0 {
		return 0, domain.ValidationError(domain.ErrValidation,
			"the bundle declares an uncompressed size of %s", size).
			WithHint("bundle.uncompressed_size is a size such as 12GiB")
	}
	return size.Bytes(), nil
}

// manifestPreamble is the little of a manifest that must be readable before
// the rest is judged.
//
// Every field is a string, deliberately: this decode has to succeed against a
// manifest written for a *newer* manager, so it must not depend on any
// UnmarshalYAML the current build happens to have. Parsing is done afterwards,
// by hand, on values this build understands.
type manifestPreamble struct {
	APIVersion string `yaml:"api_version"`
	Metadata   struct {
		Version string `yaml:"version"`
	} `yaml:"metadata"`
	Compatibility struct {
		MinManagerVersion string `yaml:"min_manager_version"`
	} `yaml:"compatibility"`
}

// untaggedBuild matches the prerelease `git describe --tags` produces on a
// commit that is not itself a tag: the number of commits since the tag, the
// abbreviated object name, and `-dirty` when the tree has uncommitted changes.
//
// Written as the exact shape rather than "has any prerelease" because the two
// are different claims. This one means "this stamp is derived, and understates
// the build"; a prerelease like `rc.1` means "this build really is older than
// the release it names", which a version floor must still be allowed to refuse.
var untaggedBuild = regexp.MustCompile(`^[0-9]+-g[0-9a-f]{7,}(-dirty)?$`)

// IsUntaggedBuild reports whether this manager's own version came from a commit
// between tags, and so cannot be honestly compared against anything.
func IsUntaggedBuild(v domain.Version) bool {
	return untaggedBuild.MatchString(v.Prerelease())
}

// NeedsManagerError is the cause of a refusal by min_manager_version, and names
// the release refused by its version, as Version.String writes it.
type NeedsManagerError struct{ Version string }

func (e *NeedsManagerError) Error() string {
	return "release " + e.Version + " needs a newer manager"
}

// checkManagerVersion refuses a manifest that declares it needs a newer
// manager than this one, before strict decoding gets a chance to blame a typo.
//
// Everything it cannot answer, it declines to answer: unparseable YAML, an
// absent or malformed min_manager_version, an unknown manager version. In each
// case it returns nil and the strict decode reports whatever is really wrong,
// with the position information it is good at. The check only ever *replaces*
// a confusing error with a clear one -- it never rejects a manifest the strict
// pass would have accepted, which is what makes running it first safe.
func checkManagerVersion(data []byte, source string) error {
	if managerVersion.IsZero() {
		return nil
	}
	// A build between tags cannot be compared against a floor, because its
	// stamp understates by construction: `git describe` derives it from the
	// *last* tag, so the build that first understood a new field reports
	// itself as a prerelease of the release before the one that ships it.
	// Measured: this tree, which added `runtimes:`, describes as
	// 0.2.0-N-g<sha>, and semver reads that as older than the 0.3.0 floor --
	// so the manager refused the bundle its own scaffold had just written,
	// and `release new` reported it as a bug in the scaffold.
	//
	// Only that shape. A deliberately versioned prerelease -- 0.2.0-rc.1 --
	// says what it is and really is older than a 0.3.0 floor, and exempting
	// it would be a real hole rather than a lost error message: a vendor may
	// raise the floor for a behavioural reason, in which case the manifest
	// parses on the old manager and this check is the only thing that
	// refuses it.
	if IsUntaggedBuild(managerVersion) {
		return nil
	}

	var p manifestPreamble
	if err := yaml.Unmarshal(data, &p); err != nil {
		return nil
	}
	if strings.TrimSpace(p.Compatibility.MinManagerVersion) == "" {
		return nil
	}
	required, err := domain.ParseVersion(p.Compatibility.MinManagerVersion)
	if err != nil {
		return nil
	}
	if !managerVersion.LessThan(required) {
		return nil
	}

	// Written one way, so it compares with the version a document names.
	version := strings.TrimSpace(p.Metadata.Version)
	if v, err := domain.ParseVersion(version); err == nil {
		version = v.String()
	}
	return domain.IncompatibleError(&NeedsManagerError{Version: version},
		"%s requires morzer %s or newer, and this is %s",
		source, required, managerVersion).
		WithHint("upgrade the manager, or install a release built for this version. " +
			"A newer release may use manifest fields this build does not know")
}

// decodeError turns a YAML decoder error into a domain error carrying line,
// column, and the offending source line.
//
// goccy/go-yaml is used specifically for this: its errors point at a position
// in the file, which is the difference between "fix line 34" and "something in
// this 200-line manifest is wrong".
func decodeError(err error, source, what string) error {
	formatted := yaml.FormatError(err, false, true)

	hint := "check the field names and indentation against the published schema"
	if strings.Contains(err.Error(), "unknown field") {
		hint = "unknown fields are rejected deliberately, so a typo cannot silently " +
			"fall back to a default. Vendor-specific keys belong under extensions.<namespace>."
	}

	return domain.ValidationError(err, "%s is not a valid %s:\n%s", source, what, indent(formatted, "  ")).
		WithHint("%s", hint)
}

func indent(s, prefix string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}

// checkVersionFile enforces that VERSION, when present, agrees with the
// manifest.
func checkVersionFile(dir string, manifestVersion domain.Version) error {
	data, err := os.ReadFile(filepath.Join(dir, VersionFileName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return domain.ValidationError(err, "cannot read %s", VersionFileName)
	}

	raw := strings.TrimSpace(string(data))
	if raw == "" {
		return nil
	}
	fileVersion, err := domain.ParseVersion(raw)
	if err != nil {
		return domain.ValidationError(err, "%s contains %q, which is not a version", VersionFileName, raw)
	}
	if !fileVersion.Equal(manifestVersion) {
		return domain.ValidationError(nil,
			"%s says %s but the manifest says %s", VersionFileName, fileVersion, manifestVersion).
			WithHint("the two must agree; the manifest is authoritative, so fix %s", VersionFileName)
	}
	return nil
}

// checkReferencedFiles verifies that every path the manifest names actually
// exists.
//
// The spec's rule: a declared-but-missing hook is a release validation error,
// an undeclared missing hook is not. Catching this at load time means a broken
// bundle fails before the lock is taken, rather than three steps into an
// update.
func checkReferencedFiles(rel domain.Release) error {
	var missing []string

	check := func(field, relPath string) {
		if relPath == "" {
			return
		}
		abs, err := rel.Path(relPath)
		if err != nil {
			missing = append(missing, fmt.Sprintf("%s: %s", field, domain.AsError(err).Message))
			return
		}
		if _, err := os.Stat(abs); err != nil {
			missing = append(missing, fmt.Sprintf("%s: %s does not exist", field, relPath))
		}
	}

	// Declared like every other path a bundle ships, and checked like
	// every other one: a bundle promising release notes and shipping none
	// fails on the vendor's machine rather than showing an operator
	// nothing at the moment they were told to read something.
	check("metadata.release_notes", rel.Manifest.Metadata.ReleaseNotes)

	// Every declared runtime, not just the deprecated block. Walking only
	// `runtime:` meant a release using `runtimes:` had none of its files
	// checked at all -- so a missing one loaded clean and surfaced three
	// steps into a deployment, which is the failure this function exists to
	// move earlier.
	//
	// The field names follow the spelling the vendor used, for the same
	// reason Validate's do: naming `runtimes.compose.files` to somebody whose
	// manifest says `runtime.files` sends them looking for a block that is
	// not there.
	declared := rel.Manifest.DeclaredRuntimes()
	for _, name := range declared.Names() {
		// Always the new spelling: `runtime:` is refused by Validate, so
		// no manifest reaching here was written in the old one.
		base := "runtimes." + name
		decl := declared[name]
		for i, f := range decl.Files {
			check(fmt.Sprintf("%s.files[%d]", base, i), f.File)
		}
		for profile, files := range decl.Profiles {
			for i, f := range files {
				check(fmt.Sprintf("%s.profiles.%s[%d]", base, profile, i), f.File)
			}
		}
	}
	for i, c := range rel.Manifest.Configuration {
		check(fmt.Sprintf("configuration[%d].template", i), c.Template)
	}
	check("secrets.schema", rel.Manifest.Secrets.Schema)

	for name, steps := range rel.Manifest.Operations {
		for i, op := range steps {
			if op.Kind != domain.OperationKindHook || len(op.Command) == 0 {
				continue
			}
			field := "operations." + name
			if len(steps) > 1 {
				field = fmt.Sprintf("operations.%s[%d]", name, i)
			}
			check(field+".command", op.Command[0])
			checkExecutable(rel, op.Command[0], field, &missing)
		}
	}
	for _, hc := range rel.Manifest.Health.Checks {
		if hc.Type == domain.HealthCommand && len(hc.Command) > 0 {
			check("health.checks."+hc.Name, hc.Command[0])
			checkExecutable(rel, hc.Command[0], "health.checks."+hc.Name, &missing)
		}
	}
	for _, name := range rel.Manifest.PreflightNames() {
		if c := rel.Manifest.Preflight[name]; len(c.Command) > 0 {
			check("preflight."+name+".command", c.Command[0])
			checkExecutable(rel, c.Command[0], "preflight."+name, &missing)
		}
	}
	// Root runs a boot step at every boot with nobody watching, so the file
	// is checked here rather than found missing in the journal (RFC 0075
	// decision 22).
	for i, step := range rel.Manifest.Boot {
		field := fmt.Sprintf("boot[%d]", i)
		if len(step.Command) > 0 {
			check(field+".command", step.Command[0])
			checkExecutable(rel, step.Command[0], field, &missing)
		}
		if len(step.Undo) > 0 {
			check(field+".undo", step.Undo[0])
			checkExecutable(rel, step.Undo[0], field+".undo", &missing)
		}
	}

	if len(missing) > 0 {
		return domain.ValidationError(domain.ErrNotFound,
			"the release manifest references files that are missing or unusable:\n  - %s",
			strings.Join(missing, "\n  - ")).
			WithHint("a declared hook or template must ship with the bundle")
	}
	return nil
}

// checkExecutable verifies a hook carries the executable bit. Discovering this
// at execution time would mean failing halfway through an operation for a
// reason that was knowable before it started.
func checkExecutable(rel domain.Release, relPath, field string, missing *[]string) {
	abs, err := rel.Path(relPath)
	if err != nil {
		return
	}
	info, err := os.Stat(abs)
	if err != nil {
		return // already reported as missing
	}
	if !info.Mode().IsRegular() {
		*missing = append(*missing, fmt.Sprintf("%s: %s is not a regular file", field, relPath))
		return
	}
	// Windows keeps no executable bit, and runs no hook: one that would run
	// there is refused when the manifest is validated (RFC 0079 decision 6).
	if goruntime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		*missing = append(*missing,
			fmt.Sprintf("%s: %s is not executable (mode %04o)", field, relPath, info.Mode().Perm()))
	}
}

// ManifestAt reads a manifest from a bundle named either as a directory or as
// an archive.
//
// `--release` accepts both, and every caller that needed a manifest before the
// bundle was staged built the path by hand: `releasePath + "/" + manifest.yaml`.
// For a `.tar.zst` that produces `demo-1.2.0.tar.zst/manifest.yaml`, a path that
// cannot exist. Measured 2026-08-19 against a released binary: `morzer init
// --release <bundle>.tar.zst` without `--product` failed with `cannot read
// <archive>/manifest.yaml` on a perfectly good archive -- and the archive is
// the shape a vendor publishes, so that was the primary install path.
//
// One function because the join had been written three times. Two of them were
// fixed a wave apart and the third was found by grepping for the first two,
// which is the argument for there being one.
//
// The archive is not extracted. RFC 0014 decision 2 puts `manifest.yaml` first
// precisely so it can be read from the stream, so this costs a few kilobytes of
// decompression rather than a temporary copy of the whole bundle.
func ManifestAt(path string) (domain.Manifest, error) {
	// What it *is*, then what it is named. IsTarZst reads the suffix, and
	// `--release` takes an arbitrary directory path -- so a bundle
	// directory called `demo-1.2.0.tar.zst` would otherwise be opened as a
	// compressed archive and fail before staging. Found in review.
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return LoadManifest(filepath.Join(path, ManifestFileName))
	}
	if atomicfs.IsTarZst(path) {
		data, err := atomicfs.ReadFirstArchiveEntry(path, ManifestFileName)
		if err != nil {
			return domain.Manifest{}, err
		}
		return ParseManifest(data, path)
	}
	return LoadManifest(filepath.Join(path, ManifestFileName))
}

// nullKeys lists the mapping keys a document writes as null, each as its path
// from the root: a map key by name, a list item as "[]". Nil when the document
// does not decode, which the strict decode has already reported.
func nullKeys(data []byte) [][]string {
	var doc any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil
	}
	var found [][]string
	var walk func(node any, path []string)
	walk = func(node any, path []string) {
		switch node := node.(type) {
		case map[string]any:
			for key, value := range node {
				at := append(slices.Clone(path), key)
				if value == nil {
					found = append(found, at)
					continue
				}
				walk(value, at)
			}
		case []any:
			for _, item := range node {
				walk(item, append(slices.Clone(path), "[]"))
			}
		}
	}
	walk(doc, nil)
	return found
}
