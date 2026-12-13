package ports

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/morzecrew/morzer/internal/domain"
)

// HookRunner executes the product-specific executables a release ships.
//
// Hooks are the only way to add product logic without changing the manager, so
// the ABI is a public contract. The types describing it live here rather than
// in the adapter because the lifecycle layer builds hook environments and reads
// hook results on every operation -- if they lived in the adapter, the layer
// that composes ports would depend on one.
type HookRunner interface {
	// Run executes a hook from a verified release. A non-zero exit that the
	// ABI gives a meaning to -- "nothing to do" -- is reported through the
	// outcome rather than as an error.
	Run(ctx context.Context, rel domain.Release, command []string, env HookEnv, timeout time.Duration) (HookOutcome, error)
}

// HookPhase is the lifecycle point a hook is invoked at.
type HookPhase string

const (
	PhasePreflight   HookPhase = "preflight"
	PhasePreUpdate   HookPhase = "pre-update"
	PhasePostUpdate  HookPhase = "post-update"
	PhaseMigrate     HookPhase = "migrate"
	PhaseSmokeTest   HookPhase = "smoke-test"
	PhaseBackup      HookPhase = "backup"
	PhaseRestore     HookPhase = "restore"
	PhaseHealthCheck HookPhase = "health-check"

	// PhaseTask is a release-declared task. No hook runs in it: a task is a
	// container, and this is what its PHASE says (RFC 0035).
	PhaseTask HookPhase = "task"

	// PhaseBoot is a boot step, which systemd runs at host boot with no
	// manager process as its parent (RFC 0075 decision 24).
	PhaseBoot HookPhase = "boot"
)

// HookOperationBoot is what OPERATION_TYPE says to a boot step: no operation,
// as `doctor`'s is none (RFC 0075 decision 24).
const HookOperationBoot = "boot"

// HookOperationDoctor is what OPERATION_TYPE says when `doctor` runs a preflight
// check (RFC 0045 decision 10), so a check can tell a diagnosis from an
// operation about to change the machine. Untyped, because it is not one of the
// domain's operation types: `doctor` takes no lock and journals nothing.
const HookOperationDoctor = "doctor"

// HookEnv is everything a hook is told about the world it runs in.
//
// The field set is the stable part of the ABI: adding a variable is a minor
// change, removing or repurposing one is not.
type HookEnv struct {
	// Product is the installation's name, which its paths and units take,
	// and what PRODUCT says.
	Product string

	// Namespace is the prefix every variable takes: the release's
	// metadata.name, which its files and hooks were written against, so an
	// installation named otherwise reads them under the name their author
	// used (#298). Empty takes Product.
	Namespace string

	InstallationID string
	OperationID    string
	OperationType  domain.OperationType
	Phase          HookPhase

	ReleaseVersion  domain.Version
	ReleaseDir      string
	PreviousVersion domain.Version

	// Domains are the installation's public names, the canonical first,
	// and URL its public address: what a Compose file reads as DOMAIN and a
	// template as `.Installation.Domains` and `.URL`. A smoke test asking
	// whether the product answers on its name needs them (#288).
	Domains []string
	URL     string

	DataDir    string
	BackupDir  string
	SecretsDir string
	ConfigFile string

	DryRun   bool
	LogLevel string

	// BootStage is the stage a boot step runs at, and empty for anything
	// else (RFC 0075 decision 24).
	BootStage domain.BootStage

	// Platform and Architecture are the host's, as a template reads them in
	// `.Host`, and Runtime the one the installation runs under (RFC 0080
	// decisions 1 to 3). A hook runs under every runtime, so it is told
	// which; a Compose file is read by one, and is not.
	Platform     string
	Architecture string
	Runtime      string

	// Parameters are the release's declared knobs, resolved for this
	// installation. Delivered as <PRODUCT>_PARAM_<NAME>, the same names the
	// Compose files interpolate, so a hook and a topology file refer to a
	// port the same way.
	Parameters map[string]string

	// Extra carries variables the core ABI does not define, already fully
	// named: operation-specific ones, and whatever the runtime supplies.
	//
	// `COMPOSE_PROJECT` arrives this way now. It was a field here until RFC
	// 0023 P2 -- a core promise to every hook, naming Compose's grouping
	// primitive, which a runtime without projects cannot mean. The variable
	// is unchanged on a Compose installation and absent elsewhere; what
	// changed is that the runtime supplies it (ports.HookVarSupplier).
	Extra map[string]string
}

// Prefix is the environment-variable namespace: the release's name, or the
// product's when no release names it.
//
// Variables are namespaced per product rather than under a fixed prefix because
// hooks ship inside a product's own release: the author always knows the name,
// and namespacing keeps two products' hooks from colliding.
func (e HookEnv) Prefix() string {
	p := e.Namespace
	if p == "" {
		p = e.Product
	}
	p = strings.ToUpper(p)
	p = strings.ReplaceAll(p, "-", "_")
	p = strings.ReplaceAll(p, ".", "_")
	if p == "" {
		return "PRODUCT"
	}
	return p
}

// Var builds a namespaced variable name for this product.
func (e HookEnv) Var(key string) string { return e.Prefix() + "_" + key }

// HookEnvVars renders a hook environment as the variable map the ABI defines.
//
// It lives here rather than in the adapter because the same naming is used for
// Compose interpolation and for command health checks, which the lifecycle
// layer sets up directly. One definition means the two cannot drift.
func HookEnvVars(e HookEnv) map[string]string {
	out := make(map[string]string, 16)

	set := func(key, value string) {
		if value != "" {
			out[e.Var(key)] = value
		}
	}
	set("PRODUCT", e.Product)
	set("INSTALLATION_ID", e.InstallationID)
	set("OPERATION_ID", e.OperationID)
	set("OPERATION_TYPE", string(e.OperationType))
	set("PHASE", string(e.Phase))
	set("RELEASE_VERSION", e.ReleaseVersion.String())
	set("RELEASE_DIR", e.ReleaseDir)
	set("PREVIOUS_VERSION", e.PreviousVersion.String())
	set("DATA_DIR", e.DataDir)
	set("BACKUP_DIR", e.BackupDir)
	set("SECRETS_DIR", e.SecretsDir)
	set("CONFIG_FILE", e.ConfigFile)
	set("LOG_LEVEL", e.LogLevel)
	if len(e.Domains) > 0 {
		set("DOMAIN", e.Domains[0])
		set("DOMAINS", strings.Join(e.Domains, ","))
	}
	set("URL", e.URL)
	set("BOOT_STAGE", string(e.BootStage))
	set("PLATFORM", e.Platform)
	set("ARCHITECTURE", e.Architecture)
	set("RUNTIME", e.Runtime)

	// Every declared parameter, an empty one too, as Compose gets them: a
	// hook under `set -u` must find one that defaults to empty.
	for name, value := range e.Parameters {
		out[e.Var("PARAM_"+strings.ToUpper(name))] = value
	}

	// DRY_RUN is always present, including as "0". A hook testing for the
	// variable's existence rather than its value would otherwise mutate
	// during a plan.
	out[e.Var("DRY_RUN")] = "0"
	if e.DryRun {
		out[e.Var("DRY_RUN")] = "1"
	}
	out[e.Var("RESULT_FD")] = strconv.Itoa(HookResultFD)

	for k, v := range e.Extra {
		out[k] = v
	}
	return out
}

// envName is a name an environment file can assign.
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// envQuoted escapes the four characters systemd unescapes inside a
// double-quoted value of an environment file. A newline needs nothing: inside
// the quotes it is part of the value (.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075-s1.md, D-8).
var envQuoted = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "$", `\$`, "`", "\\`")

// BootEnvFile is vars as a boot step's environment file (RFC 0075 decision 8):
// one KEY="value" line per variable, in name order, which carries any value
// systemd can, a newline included. systemd refuses the whole file for one
// value holding a NUL, invalid UTF-8 or a Unicode noncharacter, which its
// UTF-8 check also refuses, and the step would not start, so such a value is
// refused here, naming the variable it came from.
//
// Here rather than in the supervisor, for the reason HookEnvVars is: the
// lifecycle layer builds a step's environment and writes the file.
func BootEnvFile(vars map[string]string) ([]byte, error) {
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(vars)) {
		value := vars[name]
		switch {
		case !envName.MatchString(name):
			return nil, domain.Internal(nil, "%q cannot be a variable in a boot step's environment file", name)
		case strings.ContainsRune(value, 0), !utf8.ValidString(value), strings.ContainsFunc(value, isNoncharacter):
			return nil, domain.ValidationError(nil,
				"the value of %s holds a NUL, invalid UTF-8 or a Unicode noncharacter, "+
					"which systemd refuses in a boot step's environment file", name).
				WithHint("systemd would refuse the whole file and the step would not start; set it to a value without one")
		}
		b.WriteString(name + `="` + envQuoted.Replace(value) + "\"\n")
	}
	return []byte(b.String()), nil
}

// isNoncharacter is a code point Unicode reserves never to interchange:
// U+FDD0 to U+FDEF, and the last two of every plane.
func isNoncharacter(r rune) bool { return unicode.Is(unicode.Noncharacter_Code_Point, r) }

// ServiceEnvVars is the part of the hook ABI a migration service receives: what
// means the same inside a container. Host paths name the manager's filesystem,
// the result descriptor is not open in there, parameters reach a service the
// way the vendor's Compose file wires them, and the runtime's own variables
// describe the host's view of the project.
//
// The domains are left out too, though they mean the same in there: the set a
// container receives is RFC 0018 decision 18's, and a service reads the domain
// through its Compose file already.
//
// So are the host and the runtime: on a Mac a container is a Linux process in
// Docker Desktop's VM, where the host's platform is the wrong answer (RFC 0080
// decision 9).
func ServiceEnvVars(e HookEnv) map[string]string {
	e.ReleaseDir, e.DataDir, e.BackupDir, e.SecretsDir, e.ConfigFile = "", "", "", "", ""
	e.Parameters, e.Extra = nil, nil
	e.Domains, e.URL = nil, ""
	e.Platform, e.Architecture, e.Runtime = "", "", ""
	out := HookEnvVars(e)
	delete(out, e.Var("RESULT_FD"))
	return out
}

// ServiceEnvNames is every name ServiceEnvVars can set under namespace,
// whatever the values: what a migrate or a task run gets from the manager.
func ServiceEnvNames(namespace string) []string {
	e := HookEnv{
		Namespace: namespace, Product: "p", InstallationID: "i", OperationID: "o",
		OperationType: "t", Phase: "p", ReleaseVersion: domain.MustParseVersion("1.0.0"),
		PreviousVersion: domain.MustParseVersion("1.0.0"), LogLevel: "info",
	}
	return slices.Sorted(maps.Keys(ServiceEnvVars(e)))
}

// HookResultFD is the descriptor a hook writes its structured result to.
//
// Not stdout: stdout goes to the log and the live view, and a hook forced to
// keep its human output free of JSON would be one whose logging is constrained
// by the manager's parsing.
const HookResultFD = 3

// Hook exit codes. Anything not listed is a failure.
const (
	// HookExitSuccess means the hook did its work.
	HookExitSuccess = 0
	// HookExitSkipped means there was nothing to do. Distinct from success
	// so `apply` can report "migrations: nothing to run" rather than
	// implying work happened.
	HookExitSkipped = 2
)

// HookResult is what a hook may report through its result descriptor. Every
// field is optional: a hook that writes nothing is not in error.
type HookResult struct {
	// Message is a one-line summary for the operator.
	Message string `json:"message,omitempty"`

	// Skipped lets a hook say it did nothing while still exiting zero.
	Skipped bool `json:"skipped,omitempty"`

	// SchemaVersion is how a migrate hook reports the database schema it
	// left behind. Rollback needs it, and asking the product later would
	// mean running its tooling to pose a question it already answered.
	SchemaVersion int `json:"schema_version,omitempty"`

	// Artifacts are files the hook produced, e.g. a database dump.
	Artifacts []HookArtifact `json:"artifacts,omitempty"`

	// Data is free-form output for hooks with something else to say.
	Data map[string]any `json:"data,omitempty"`
}

// HookArtifact is a file a hook produced, with its checksum so a backup
// manifest can be self-describing.
type HookArtifact struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Size   int64  `json:"size,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

// HookOutcome is the full result of running a hook.
type HookOutcome struct {
	ExitCode int
	Skipped  bool
	Result   HookResult
	Stdout   string
	Stderr   string
	Duration time.Duration
}
