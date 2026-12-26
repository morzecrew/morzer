// Package schema generates the JSON Schema for the release manifest from the Go
// types that enforce it.
//
// A hand-written schema is a second description of one contract, and two
// descriptions of one contract disagree -- usually quietly, and usually in the
// direction where the editor a vendor validates against is more permissive than
// the loader that will reject their bundle. Generating it means the schema
// cannot drift; the checked-in copy is compared against fresh output by a test,
// so forgetting to regenerate fails the build rather than shipping a lie.
//
// What it deliberately does not express: the rules that are not shape. Images
// must be pinned by digest, paths must not escape the release root, an unknown
// field is an error -- those live in Manifest.Validate and are checked by
// `morzer release verify`. The schema catches a typo in an editor; the loader
// catches everything.
package schema

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
)

// Dir is where the generated schemas live, relative to the repository root.
const Dir = "schemas"

// File names, exported so the drift test names the same files.
const (
	ManifestSchemaFile = "selfhost-v1alpha1-manifest.json"
	SecretSchemaFile   = "selfhost-v1alpha1-secrets.json"

	// The document `installation describe` writes (RFC 0027). Generated
	// from the same types for the same reason as the others: a
	// hand-written schema is a second description of one contract, and the
	// two disagree quietly.
	InstallationDocumentSchemaFile = "selfhost-v1alpha1-installation.json"

	// The in-toto statement emitted after a lifecycle operation (RFC 0025).
	//
	// Named for the predicate's own version rather than the manifest API
	// version the other three carry: this document's contract is the
	// predicateType URI inside it, and it can move independently of the
	// manifest surface. Coupling its filename to `v1alpha1` would promise a
	// lockstep that does not exist.
	AttestationSchemaFile = "morzer-attestation-v5.json"

	// AttestationV4SchemaFile, AttestationV3SchemaFile,
	// AttestationV2SchemaFile and AttestationV1SchemaFile are the schemas
	// statements written before v5 validate against. Published and kept,
	// never regenerated: they describe documents already on machines and in
	// buckets, and those do not change.
	AttestationV4SchemaFile = "morzer-attestation-v4.json"
	AttestationV3SchemaFile = "morzer-attestation-v3.json"
	AttestationV2SchemaFile = "morzer-attestation-v2.json"
	AttestationV1SchemaFile = "morzer-attestation-v1.json"
)

const schemaBase = "https://morzecrew.github.io/morzer/schemas/"

// Manifest returns the generated manifest schema as formatted JSON.
func Manifest() ([]byte, error) { return render(manifestSchema()) }

// Secrets returns the generated schema for a bundle's secret schema.
func Secrets() ([]byte, error) { return render(secretSchema()) }

// InstallationDocument returns the generated schema for the document
// `morzer installation describe` writes.
func InstallationDocument() ([]byte, error) { return render(installationDocumentSchema()) }

// Attestation returns the generated schema for the signed statement emitted
// after a lifecycle operation.
func Attestation() ([]byte, error) { return render(attestationSchema()) }

func attestationSchema() map[string]any {
	s := schemaFor(reflect.TypeFor[domain.Statement]())
	s["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	s["$id"] = schemaBase + AttestationSchemaFile
	s["title"] = "morzer deployment attestation"
	s["description"] = "An in-toto Statement describing what the manager did " +
		"during one lifecycle operation, signed with the installation's own key. " +
		"Generated from the Go types that produce it; do not edit by hand."

	// Pinned by value, not merely by shape. A schema generated from struct
	// shape alone accepts any string here, so it would validate a SLSA
	// provenance document -- which is the confusion the predicate type
	// exists to prevent, since that describes how an artifact was *built*
	// and this describes how one was *deployed*.
	props, _ := s["properties"].(map[string]any)
	props["_type"] = withEnum(props["_type"], []string{domain.StatementType})
	props["predicateType"] = withEnum(props["predicateType"], []string{domain.PredicateType})

	// The four the writer emits unconditionally. `bound` is in the required
	// set on purpose: a statement without it is one whose reader was never
	// told what the signature does and does not prove, and that is the
	// failure the field exists to prevent rather than a cosmetic omission.
	s["required"] = []string{"_type", "subject", "predicateType", "predicate"}

	predicate, _ := props["predicate"].(map[string]any)
	if predicate != nil {
		predicate["required"] = []string{"bound", "operation", "installation"}
	}

	return s
}

func installationDocumentSchema() map[string]any {
	s := schemaFor(reflect.TypeFor[domain.InstallationDocument]())
	s["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	s["$id"] = schemaBase + InstallationDocumentSchemaFile
	s["title"] = "morzer installation document"
	s["description"] = "An installation as a file, written by " +
		"`morzer installation describe`. Nothing reads it back: it documents " +
		"a machine rather than configuring one. Generated from the Go types " +
		"that produce it; do not edit by hand."

	// The same two constraints the manifest and secret schemas carry, and
	// for the same reason: struct shape says a field may appear, never that
	// it must, so a schema generated from shape alone validates `{}` and
	// validates a document from another contract entirely. The writer emits
	// all six of these unconditionally -- none carries omitempty -- so an
	// object missing one did not come from this command.
	props, _ := s["properties"].(map[string]any)
	props["api_version"] = withEnum(props["api_version"], apiVersions())
	props["kind"] = withEnum(props["kind"], []string{domain.KindInstallationDocument})
	s["required"] = []string{"api_version", "kind", "id", "product", "release", "policy"}

	// A source's scheme is one of two, and an entry has all three fields,
	// as domain.HTTPSSource.Validate requires: shape alone would accept a
	// `digest` the manager refuses.
	items, _ := nested(props, "sources", "https")["items"].(map[string]any)
	fields, _ := items["properties"].(map[string]any)
	if fields == nil {
		panic("installation schema: no sources.https entries; a pinned property was renamed or removed")
	}
	fields["auth"] = withEnum(fields["auth"],
		[]string{string(domain.SourceAuthBearer), string(domain.SourceAuthBasic)})
	items["required"] = []string{"host", "auth", "secret"}

	return s
}

func render(s map[string]any) ([]byte, error) {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func manifestSchema() map[string]any {
	s := schemaFor(reflect.TypeOf(domain.Manifest{}))
	s["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	s["$id"] = schemaBase + ManifestSchemaFile
	s["title"] = "morzer release manifest"
	s["description"] = "The release contract for api_version " +
		string(domain.APIVersionV1Alpha1) + ". Generated from the Go types " +
		"that enforce it; do not edit by hand."

	// Enumerations and required fields the struct shape cannot carry.
	props, _ := s["properties"].(map[string]any)
	props["api_version"] = withEnum(props["api_version"], apiVersions())
	props["kind"] = withEnum(props["kind"], []string{domain.KindApplicationRelease})

	// `images` accepts two spellings and reflection can only see one. The
	// Go type is the mapping; the scalar arm exists in UnmarshalYAML, which
	// no amount of struct-walking reveals. Stated here rather than left out,
	// because an editor validating against this schema would otherwise
	// underline every manifest written the ordinary way.
	props["images"] = imagesSchema(props["images"])
	props["operations"] = operationsSchema(props["operations"])
	props["tasks"] = tasksSchema(props["tasks"])
	props["preflight"] = preflightSchema(props["preflight"])
	props["boot"] = bootSchema(props["boot"])

	// `runtime:` is still a field so the loader can refuse it by name
	// (RFC 0023 decision 23), and a refused field is not one to offer. Kept
	// in the properties, an editor accepted the block the manager rejects.
	delete(props, "runtime")
	s["required"] = []string{"api_version", "kind", "metadata", "runtimes", "images"}

	// Required and present is still `runtimes: {}`, which the loader refuses
	// as declaring no runtime; likewise `images: {}`, and a runtime whose
	// `files` is empty. The bounds say what `required` cannot.
	atLeastOne(props["runtimes"], "minProperties")
	atLeastOne(props["images"], "minProperties")
	if req, ok := props["requirements"].(map[string]any); ok {
		if fields, ok := req["properties"].(map[string]any); ok {
			atLeastOne(fields["platforms"], "minItems")
		}
	}
	// A health check narrowed to platforms names at least one (RFC 0079
	// decision 6).
	if health, ok := props["health"].(map[string]any); ok {
		if fields, ok := health["properties"].(map[string]any); ok {
			if checks, ok := fields["checks"].(map[string]any); ok {
				if check, ok := checks["items"].(map[string]any); ok {
					if fields, ok := check["properties"].(map[string]any); ok {
						atLeastOne(fields["platforms"], "minItems")
					}
				}
			}
		}
	}
	if runtimes, ok := props["runtimes"].(map[string]any); ok {
		if entry, ok := runtimes["additionalProperties"].(map[string]any); ok {
			if fields, ok := entry["properties"].(map[string]any); ok {
				atLeastOne(fields["files"], "minItems")
				runtimeFilesSchema(fields["files"])
				if profiles, ok := fields["profiles"].(map[string]any); ok {
					runtimeFilesSchema(profiles["additionalProperties"])
				}
				// A platforms map and each of its lists, which the
				// loader refuses empty (RFC 0055 decision 3).
				atLeastOne(fields["platforms"], "minProperties")
				// runs_on, which the loader refuses empty (RFC 0084
				// decision 5).
				atLeastOne(fields["runs_on"], "minItems")
				if narrowed, ok := fields["platforms"].(map[string]any); ok {
					atLeastOne(narrowed["additionalProperties"], "minItems")
				}
				// A runtime's backup says data: none, which the loader
				// refuses written empty (RFC 0084 decision 7). Its own
				// description, since the release-wide one names another
				// floor and other neighbours.
				if backup, ok := fields["backup"].(map[string]any); ok {
					backup["required"] = []string{"data"}
					if data, ok := backup["properties"].(map[string]any)["data"].(map[string]any); ok {
						data["description"] = "Whether installations on this runtime keep data. " +
							"`none` says they keep none, while the release's other runtimes keep " +
							"theirs: they run no backup, restore or migrate operation, expect no " +
							"off-machine backups and meet no schema gate. Refused beside the " +
							"release's own backup.data: none. Needs " +
							"compatibility.min_manager_version " + domain.RuntimeDataMinManagerVersion + "."
					}
				}
				// A runtime's requirements name a tool, which the loader
				// refuses written empty (.telltale/logs/issue-697.md).
				if req, ok := fields["requirements"].(map[string]any); ok {
					req["required"] = []string{"tools"}
					if tools, ok := req["properties"].(map[string]any)["tools"].(map[string]any); ok {
						atLeastOne(tools, "minProperties")
						tools["description"] = "Tools this runtime's installations need, beside " +
							"requirements.tools: an entry of the same name replaces the release's " +
							"constraint for this runtime. Needs compatibility.min_manager_version " +
							domain.RuntimeToolsMinManagerVersion + "."
					}
				}
			}
		}
	}

	// An entry restricted to platforms names at least one, which the loader
	// refuses empty (RFC 0080 decision 12).
	if configuration, ok := props["configuration"].(map[string]any); ok {
		if entry, ok := configuration["items"].(map[string]any); ok {
			if fields, ok := entry["properties"].(map[string]any); ok {
				atLeastOne(fields["platforms"], "minItems")
			}
		}
	}

	return s
}

// runtimeFilesSchema widens a generated list of runtime files to both
// spellings of an entry: a path, which reflection cannot see because the Go
// type is the mapping, and the mapping, which names its platforms
// (RFC 0080 decision 4; .telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, a mapping with no platforms). It
// panics on a node that is not a list, as atLeastOne does and for its reason.
func runtimeFilesSchema(node any) {
	list, ok := node.(map[string]any)
	mapping, isObject := list["items"].(map[string]any)
	if !ok || !isObject {
		panic(fmt.Sprintf("runtimeFilesSchema: %T is not a list of mappings", node))
	}
	mapping["required"] = []string{"file", "platforms"}
	if fields, ok := mapping["properties"].(map[string]any); ok {
		atLeastOne(fields["platforms"], "minItems")
	}
	list["items"] = map[string]any{
		"description": "A path into the release, layered on every platform it runs on, or a mapping " +
			"with `file` and the `platforms` it is layered on.",
		"oneOf": []any{map[string]any{"type": "string"}, mapping},
	}
}

func secretSchema() map[string]any {
	s := schemaFor(reflect.TypeOf(domain.SecretSchema{}))
	s["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	s["$id"] = schemaBase + SecretSchemaFile
	s["title"] = "morzer secret schema"
	s["description"] = "The declaration of what secrets a release needs, " +
		"conventionally secrets.schema.yaml at the bundle root, though the manifest " +
		"names the path. Generated from the Go types; do not edit by hand."

	props, _ := s["properties"].(map[string]any)
	props["api_version"] = withEnum(props["api_version"], apiVersions())
	s["required"] = []string{"api_version", "secrets"}

	return s
}

func apiVersions() []string {
	out := make([]string, 0, len(domain.SupportedAPIVersions))
	for _, v := range domain.SupportedAPIVersions {
		out = append(out, string(v))
	}
	return out
}

// withEnum pins a property to a fixed set of values.
//
// It panics on a node that is not a schema object, and that is deliberate. The
// callers pass `props["some_field"]`, and a missing key yields nil -- which the
// permissive version returned unchanged, so the caller's assignment wrote a
// `null` property into the schema and generation succeeded. The result
// validates nothing and looks fine, and the only symptom is an editor that
// stops complaining. A field renamed without updating its pin is a build
// failure now instead.
func withEnum(node any, values []string) any {
	m, ok := node.(map[string]any)
	if !ok {
		panic(fmt.Sprintf("withEnum: not a schema object (%T); "+
			"a pinned property was renamed or removed", node))
	}
	m["enum"] = values
	return m
}

// imagesSchema widens the generated `images` map to both spellings.
//
// The mapping arm comes from the Go type by reflection; the scalar arm is the
// one ImageSpec.UnmarshalYAML accepts and reflection cannot see.
func imagesSchema(generated any) any {
	mapping, ok := generated.(map[string]any)
	if !ok {
		return generated
	}
	entry := mapping["additionalProperties"]
	mapping["additionalProperties"] = map[string]any{
		"description": "A digest-pinned image reference, or a mapping with " +
			"`ref` and optionally `from`.",
		"oneOf": []any{
			map[string]any{
				"type":        "string",
				"description": "A digest-pinned reference; the image is pulled.",
			},
			entry,
		},
	}
	return mapping
}

// atLeastOne bounds a map or list node below by one, under the keyword its
// type uses. It panics on a node that is not a schema object, as withEnum does
// and for its reason: a renamed field must fail generation, not drop a bound.
func atLeastOne(node any, keyword string) {
	m, ok := node.(map[string]any)
	if !ok {
		panic(fmt.Sprintf("atLeastOne: %T is not a schema object", node))
	}
	m[keyword] = 1
}

// operationsSchema states the two spellings of an operation: one step as a
// mapping, which is how every operation was written before `migrate` could list
// several, and a list of them. Reflection sees only the list, which is the Go
// type, and would underline every manifest written the ordinary way.
//
// The names are closed, as the loader closes them (domain.OperationNames).
// Which of them may list several is stated in the description rather than
// encoded per name, so the two spellings stay one definition.
func operationsSchema(generated any) any {
	mapping, ok := generated.(map[string]any)
	if !ok {
		return generated
	}
	list, ok := mapping["additionalProperties"].(map[string]any)
	if !ok {
		return generated
	}
	step := list["items"]
	// Per name in words, as which operation may list several is.
	if spec, ok := step.(map[string]any); ok {
		if fields, ok := spec["properties"].(map[string]any); ok {
			if restartable, ok := fields["restartable"].(map[string]any); ok {
				restartable["description"] = "restore only: its hook, cut off part way, may be run " +
					"again from the start, so `restore --resume` runs it again rather than refusing. " +
					"Needs compatibility.min_manager_version " +
					domain.RestartableRestoreMinManagerVersion + " or later."
			}
			atLeastOne(fields["platforms"], "minItems")
		}
	}
	mapping["additionalProperties"] = map[string]any{
		"description": "One step, or, for `migrate` only, a list of steps run in order.",
		"oneOf": []any{
			step,
			map[string]any{"type": "array", "items": step, "minItems": 1},
		},
	}
	mapping["propertyNames"] = map[string]any{"enum": domain.OperationNames}
	return mapping
}

// tasksSchema closes what Validate closes about a task and reflection cannot
// see: the name's shape, the two fields every task needs, and the modes a
// machine can be in, production spelled as a vendor writes it.
func tasksSchema(generated any) any {
	mapping, ok := generated.(map[string]any)
	if !ok {
		panic(fmt.Sprintf("tasksSchema: %T is not a schema object", generated))
	}
	task, ok := mapping["additionalProperties"].(map[string]any)
	if !ok {
		panic("tasksSchema: a task is not a schema object")
	}
	fields, _ := task["properties"].(map[string]any)
	modes := []string{domain.Mode("").Describe()}
	for _, m := range domain.Modes {
		modes = append(modes, m.Describe())
	}
	if list, ok := fields["modes"].(map[string]any); ok {
		list["items"] = withEnum(list["items"], modes)
	}
	atLeastOne(fields["command"], "minItems")
	atLeastOne(fields["service"], "minLength")
	if inputs, ok := fields["inputs"].(map[string]any); ok {
		inputs["propertyNames"] = map[string]any{"pattern": domain.TaskInputNamePattern}
	}
	task["required"] = []string{"service", "command"}
	mapping["propertyNames"] = map[string]any{"pattern": domain.TaskNamePattern}
	return mapping
}

// preflightSchema closes what Validate closes about a preflight check and
// reflection cannot see: the name's shape and the two fields every check needs.
// The timeout ceilings stay with Validate, since a duration is a string here.
func preflightSchema(generated any) any {
	mapping, ok := generated.(map[string]any)
	if !ok {
		panic(fmt.Sprintf("preflightSchema: %T is not a schema object", generated))
	}
	check, ok := mapping["additionalProperties"].(map[string]any)
	if !ok {
		panic("preflightSchema: a check is not a schema object")
	}
	fields, _ := check["properties"].(map[string]any)
	atLeastOne(fields["command"], "minItems")
	atLeastOne(fields["description"], "minLength")
	atLeastOne(fields["platforms"], "minItems")
	// One line of at most 200 characters, as Validate holds them. The
	// formatting characters it also refuses have no portable pattern.
	for _, text := range []string{"description", "remedy"} {
		if f, ok := fields[text].(map[string]any); ok {
			f["maxLength"] = 200
			f["pattern"] = `^[^\x00-\x1f\x7f-\x9f]*$`
		}
	}
	check["required"] = []string{"description", "command"}
	mapping["propertyNames"] = map[string]any{"pattern": domain.TaskNamePattern}
	return mapping
}

// bootSchema closes what Validate closes about a boot step and reflection
// cannot see: the name's shape, the two vocabularies and the fields every step
// needs (RFC 0075 §5.1). The timeout ceilings, the platforms a step may name and
// hold-services' stage stay with Validate.
func bootSchema(generated any) any {
	list, ok := generated.(map[string]any)
	if !ok {
		panic(fmt.Sprintf("bootSchema: %T is not a schema object", generated))
	}
	step, ok := list["items"].(map[string]any)
	if !ok {
		panic("bootSchema: a step is not a schema object")
	}
	fields, _ := step["properties"].(map[string]any)
	if name, ok := fields["name"].(map[string]any); ok {
		name["pattern"] = domain.TaskNamePattern
	}
	stages := make([]string, len(domain.BootStages))
	for i, stage := range domain.BootStages {
		stages[i] = string(stage)
	}
	fields["stage"] = withEnum(fields["stage"], stages)
	fields["on_failure"] = withEnum(fields["on_failure"],
		[]string{string(domain.BootContinue), string(domain.BootHoldServices)})
	atLeastOne(fields["command"], "minItems")
	atLeastOne(fields["undo"], "minItems")
	atLeastOne(fields["profiles"], "minItems")
	atLeastOne(fields["platforms"], "minItems")
	step["required"] = []string{"name", "stage", "command"}
	return list
}

// scalarSchemas maps the domain's wrapper types onto what they serialise as.
//
// Each of these marshals to a string with its own syntax -- a duration, a size,
// an octal mode, a semver range -- so reflecting into their unexported fields
// would describe the Go representation rather than the YAML a vendor writes.
var scalarSchemas = map[reflect.Type]map[string]any{
	reflect.TypeOf(domain.Version{}): {
		"type":        "string",
		"pattern":     `^v?\d+\.\d+\.\d+(?:[-+].*)?$`,
		"description": "A semantic version, e.g. 1.2.0.",
		"examples":    []string{"1.2.0"},
	},
	reflect.TypeOf(domain.Constraint{}): {
		"type":        "string",
		"description": "A semantic version constraint, e.g. \">=1.0.0 <2.0.0\".",
		"examples":    []string{">=1.0.0 <2.0.0"},
	},
	reflect.TypeOf(domain.Duration(0)): {
		"type":        "string",
		"pattern":     `^\d+(?:\.\d+)?(?:ns|us|ms|s|m|h)(?:\d+(?:\.\d+)?(?:ns|us|ms|s|m|h))*$`,
		"description": "A duration, e.g. 30s or 10m.",
		"examples":    []string{"30s", "10m"},
	},
	reflect.TypeOf(domain.ByteSize(0)): {
		"type":        "string",
		"description": "A byte size, e.g. 2GiB.",
		"examples":    []string{"2GiB", "512MiB"},
	},
	reflect.TypeOf(domain.SecretOwner{}): {
		"type":     "string",
		"pattern":  `^\d{1,10}(?::\d{1,10})?$`,
		"examples": []string{"65532", "65532:65532"},
		"description": "The numeric uid, or uid:gid, the rendered file is given to, each from 0 " +
			"to 4294967294. A name is refused: the user that reads the file is the image's, " +
			"not this host's. Needs compatibility.min_manager_version " +
			domain.SecretOwnerMinManagerVersion + " or later.",
	},
	reflect.TypeOf(domain.DatabaseKind("")): {
		"type": "string",
		"enum": []string{string(domain.DatabaseNone)},
		"description": "none: the release keeps no database, so it has no migrate step and no " +
			"database_schema_* field, and the unattended gate has no schema to ask of it. Absent " +
			"says nothing. Needs compatibility.min_manager_version " +
			domain.NoDatabaseMinManagerVersion + " or later.",
	},
	reflect.TypeOf(domain.FileMode(0)): {
		"type":        "string",
		"pattern":     `^0?[0-7]{3,4}$`,
		"description": "An octal file mode, quoted, e.g. \"0640\".",
		"examples":    []string{"0640"},
	},
	reflect.TypeOf(domain.Time{}): {
		"type":        "string",
		"format":      "date-time",
		"description": "An RFC3339 timestamp in UTC.",
	},
}

// requiredFields lists, per struct type, the keys the loader refuses to see
// missing. Nothing in the Go shape carries that -- an absent string and an
// empty one decode alike -- so it is stated here, next to the type it
// constrains.
//
// backup.volumes is the case: a volume listed with no consistency is refused
// by Manifest.Validate, because leaving the volume out of the map is already
// how a vendor asks for the default. Without this the editor would accept an
// entry the manager rejects.
var requiredFields = map[reflect.Type][]string{
	reflect.TypeOf(domain.VolumeSpec{}): {"consistency"},

	// A signature check in an attestation is its key, its operation and
	// its time, and the writer never omits one. Without them required, `{}`
	// validates as a check that names nothing.
	reflect.TypeOf(domain.SignatureCheck{}): {"key_id", "operation_id", "at"},

	// An input in an attestation is its name, size and digest, all three
	// always written: one without the digest says a file was used and not
	// which.
	reflect.TypeOf(domain.AttestedInput{}): {"name", "size", "sha256"},
	// A sync's document is named by all three, always: a serial without the
	// digest says a document was applied and not which bytes.
	reflect.TypeOf(domain.AttestedDesiredState{}): {"serial", "digest", "authority_key_id"},
}

// schemaFor renders a Go type as a JSON Schema node.
func schemaFor(t reflect.Type) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if s, ok := scalarSchemas[t]; ok {
		return clone(s)
	}

	switch t.Kind() {
	case reflect.String:
		return stringSchema(t)

	case reflect.Bool:
		return map[string]any{"type": "boolean"}

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}

	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}

	case reflect.Slice, reflect.Array:
		return map[string]any{"type": "array", "items": schemaFor(t.Elem())}

	case reflect.Map:
		// A map of anything is a map of anything: `settings` and a
		// vendor's `extensions` block are deliberately unconstrained,
		// and pretending otherwise in the schema would reject data the
		// loader accepts.
		if isAny(t.Elem()) {
			return map[string]any{"type": "object"}
		}
		return map[string]any{"type": "object", "additionalProperties": schemaFor(t.Elem())}

	case reflect.Struct:
		return structSchema(t)

	case reflect.Interface:
		return map[string]any{}

	default:
		return map[string]any{}
	}
}

// stringSchema renders a string, adding an enum for the named string types
// whose values are a closed set.
func stringSchema(t reflect.Type) map[string]any {
	out := map[string]any{"type": "string"}

	switch t {
	case reflect.TypeOf(domain.OperationKindHook):
		out["enum"] = []string{
			string(domain.OperationKindHook),
			string(domain.OperationKindRuntimeService),
		}
	case reflect.TypeOf(domain.HealthHTTP):
		out["enum"] = []string{
			string(domain.HealthHTTP), string(domain.HealthTCP), string(domain.HealthCommand),
		}
	case reflect.TypeOf(domain.ParamPort):
		values := make([]string, len(domain.ParameterTypes))
		for i, pt := range domain.ParameterTypes {
			values[i] = string(pt)
		}
		out["enum"] = values
	case reflect.TypeOf(domain.PlatformLinux):
		values := make([]string, len(domain.KnownPlatforms))
		for i, p := range domain.KnownPlatforms {
			values[i] = string(p)
		}
		out["enum"] = values
	case reflect.TypeOf(domain.FactsRefreshPublish):
		out["enum"] = []string{string(domain.FactsRefreshPublish)}
		out["description"] = "When else the facts task runs. `publish` runs it " +
			"before every `fleet publish`; absent, it runs after operations only."
	case reflect.TypeOf(domain.OffMachineExpected):
		out["enum"] = []string{string(domain.OffMachineExpected)}
		out["description"] = "Whether the product's backups belong off the machine. " +
			"`expected` says its data cannot be rebuilt, so `doctor` warns on a machine " +
			"with no backup target; absent, it does not. Needs " +
			"compatibility.min_manager_version " + domain.BackupOffMachineMinManagerVersion + "."
	case reflect.TypeOf(domain.BackupDataNone):
		out["enum"] = []string{string(domain.BackupDataNone)}
		out["description"] = "Whether the product keeps data. `none` says it keeps none, " +
			"so a backup that captured no product data is accepted; it still holds the " +
			"configuration and, with a recovery key, the export. Refused beside a backup, " +
			"restore or migrate operation, backup.volumes, off_machine or the database " +
			"schema keys. Needs compatibility.min_manager_version " +
			domain.BackupNoDataMinManagerVersion + "."
	case reflect.TypeOf(domain.VolumeCold):
		values := make([]string, len(domain.VolumeConsistencies))
		for i, c := range domain.VolumeConsistencies {
			values[i] = string(c)
		}
		out["enum"] = values
		out["description"] = "How this volume may be read. `cold` is the default " +
			"and needs no declaration: the services mounting it are stopped for " +
			"the copy. `hot` claims a copy taken while they run is usable. " +
			"`exclude` keeps the manager out of it entirely."
	case reflect.TypeOf(domain.ImageFromRegistry):
		values := make([]string, len(domain.ImageSources))
		for i, src := range domain.ImageSources {
			values[i] = string(src)
		}
		out["enum"] = values
		out["description"] = "Where the image's bytes come from. `registry` is " +
			"the default and needs no declaration: the runtime pulls it. " +
			"`bundle` means the image travels inside the bundle, under images/."
	case reflect.TypeOf(domain.PortSpec("")):
		out["description"] = "A port the release needs free, as [address:]port[/protocol]: " +
			"Compose's spelling of a published port without the container side. The address is " +
			"an IP literal, IPv6 in brackets, and empty or absent means every address; the protocol " +
			"is tcp or udp, tcp when absent. A template may read .Parameters and .Profiles, with has, " +
			"and one that renders empty requires nothing. An address, a protocol or .Profiles needs " +
			"compatibility.min_manager_version " + domain.PortsMinManagerVersion + "."
		out["examples"] = []string{
			"18080", "{{ .Parameters.http_port }}", "8447/udp", "203.0.113.11:443",
			"{{ .Parameters.listen }}:443", `{{ if has "xdns" .Profiles }}53/udp{{ end }}`,
		}
	case reflect.TypeOf(domain.GeneratorPassword):
		out["enum"] = []string{
			string(domain.GeneratorPassword), string(domain.GeneratorHex),
			string(domain.GeneratorBase64), string(domain.GeneratorAgeKey),
			string(domain.GeneratorAgeHybridKey), string(domain.GeneratorUUID),
		}
	}
	return out
}

// structSchema renders a struct from its yaml tags.
//
// The yaml tags rather than the json ones: the schema describes the file a
// vendor writes, and that file is YAML. They agree today, and taking the yaml
// tags means the schema follows the format it documents if they ever stop.
func structSchema(t reflect.Type) map[string]any {
	props := map[string]any{}
	var names []string

	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		// yaml first, json as the fallback. Most of what this
		// generator describes is a file an operator edits, so the yaml
		// tag is the field's real name -- but the attestation is a JSON
		// document that is never YAML, and giving its types yaml tags
		// to satisfy a generator would be a lie in the struct about
		// what the format is.
		name := strings.Split(f.Tag.Get("yaml"), ",")[0]
		if name == "" {
			name = strings.Split(f.Tag.Get("json"), ",")[0]
		}
		if name == "" || name == "-" {
			continue
		}
		props[name] = schemaFor(f.Type)
		names = append(names, name)
	}
	slices.Sort(names)

	out := map[string]any{
		"type":       "object",
		"properties": props,
		// The loader rejects an unknown field outright, so the schema
		// says so too -- an editor that accepted a typo the manager
		// refuses would be worse than no editor support at all.
		"additionalProperties": false,
	}
	if req, ok := requiredFields[t]; ok {
		out["required"] = req
	}
	return out
}

func isAny(t reflect.Type) bool {
	return t.Kind() == reflect.Interface && t.NumMethod() == 0
}

func clone(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// nested walks object properties by name, nil where one is missing.
func nested(props map[string]any, path ...string) map[string]any {
	var node map[string]any
	for i, name := range path {
		next, ok := props[name].(map[string]any)
		if !ok {
			return nil
		}
		node = next
		if i < len(path)-1 {
			if props, ok = node["properties"].(map[string]any); !ok {
				return nil
			}
		}
	}
	return node
}
