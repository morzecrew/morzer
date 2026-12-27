package ops

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/klauspost/compress/zstd"

	"github.com/morzecrew/morzer/internal/domain"
)

// ChangeDocumentLimit bounds a change document, the bound a piped secret
// already has (RFC 0056 decision 4).
const ChangeDocumentLimit = 1 << 20

// ConfigChange is one change to an installation: settings, parameters and
// secrets to set, and names to return to their absent state (RFC 0056 §5.1).
type ConfigChange struct {
	Settings   map[string]string
	Parameters map[string]string
	Secrets    map[string]domain.Secret
	Unset      ConfigChangeUnset
}

// ConfigChangeUnset names what a change removes, by section.
type ConfigChangeUnset struct {
	Settings   []string
	Parameters []string
	Secrets    []string
}

// IsEmpty reports whether the change names nothing at all.
func (c ConfigChange) IsEmpty() bool {
	return len(c.Settings) == 0 && len(c.Parameters) == 0 && len(c.Secrets) == 0 &&
		len(c.Unset.Settings) == 0 && len(c.Unset.Parameters) == 0 && len(c.Unset.Secrets) == 0
}

// ParseConfigChange reads a change document.
//
// Walked as a syntax tree rather than decoded into a struct, so that a scalar
// keeps the text it was written as: decoded, `9000` becomes a number and
// `1.10` becomes 1.1 before any parameter type sees it. Strict: an unknown
// key, a list or a map where a value goes, a null, a tag, an anchor or an
// alias is refused, each with its line.
func ParseConfigChange(data []byte) (ConfigChange, error) {
	change, _, err := parseChangeDocument(data, nil, false)
	return change, err
}

// ParseDesiredStateBody reads what an authority publishes for one
// installation: a change document's body, which may also name the release
// (RFC 0068 §5.1) and set the intervals (RFC 0070 §5.1), with no envelope,
// since `state publish` writes that. The envelope returned carries only the
// sections.
func ParseDesiredStateBody(data []byte) (DesiredStateEnvelope, ConfigChange, error) {
	var env DesiredStateEnvelope
	change, _, err := parseChangeDocument(data, &env, false)
	return env, change, err
}

// DesiredRelease is a document's `release` section: a version its machine
// installs from its own channel, or a hold on the update timer (RFC 0068
// §5.1). Exactly one of the two.
type DesiredRelease struct {
	Version string
	Hold    bool
}

// DesiredManager is a document's `manager` section: the least morzer its
// machine runs (spec 0089 §5.1).
type DesiredManager struct {
	MinVersion domain.Version
}

// DesiredStateEnvelope is what a desired-state document says about itself,
// around the change it carries (RFC 0057 §5.2).
type DesiredStateEnvelope struct {
	APIVersion   string
	Kind         string
	Product      string
	Installation string
	Serial       int64
	IssuedAt     time.Time
	ExpiresAt    time.Time

	// Release is the document's `release` section, nil when it has none.
	Release *DesiredRelease

	// Manager is the document's `manager` section, nil when it has none.
	Manager *DesiredManager

	// Intervals is the document's `sync` and `fleet` sections, nil when it
	// has neither (RFC 0070 §5.1).
	Intervals *DesiredIntervals

	// FleetSchema is the newest fleet row schema the authority reads, zero
	// when the envelope does not say (#551). Optional, unlike the rest.
	FleetSchema int
}

// DesiredIntervals is what a document's `sync` and `fleet` sections ask of
// the machine's timers (RFC 0070 §5.1): each a positive duration in whole
// seconds, or zero for a key the document leaves out.
type DesiredIntervals struct {
	Interval      time.Duration
	HintInterval  time.Duration
	FleetInterval time.Duration
}

// zstdMagic opens every zstd frame. No YAML document starts with it: 0xb5
// starts no character in UTF-8.
var zstdMagic = []byte{0x28, 0xb5, 0x2f, 0xfd}

// decompressedDocument is a decrypted document as it reads: a zstd frame's
// content, and anything else as it is (#726). The content is held to
// ChangeDocumentLimit, whatever the frame says it holds, as are the window it
// asks for and every byte it inflates to. A document that opens with the
// magic and does not decompress is refused, never read as it stands (RFC 0076
// decision 3).
func decompressedDocument(data []byte) ([]byte, error) {
	if !bytes.HasPrefix(data, zstdMagic) {
		return data, nil
	}
	dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(ChangeDocumentLimit))
	if err != nil {
		return nil, domain.Internal(err, "cannot start a zstd decoder")
	}
	defer dec.Close()
	out, err := dec.DecodeAll(data, nil)
	switch {
	case errors.Is(err, zstd.ErrDecoderSizeExceeded):
		return nil, domain.Usage("the change document is larger than 1 MiB once decompressed")
	case errors.Is(err, zstd.ErrWindowSizeExceeded):
		return nil, domain.Usage("the document is compressed with a window past 1 MiB")
	case err != nil:
		return nil, domain.Usage("the document is compressed and does not decompress: %v", err)
	}
	return out, nil
}

// compressedDocument is a document as `state publish` writes it to a manager
// that reads one compressed: one zstd frame, written whole, which states its
// content's size and asks for no window past it, the content ParseDesiredState
// has held to ChangeDocumentLimit.
func compressedDocument(plain []byte) ([]byte, error) {
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, domain.Internal(err, "cannot start a zstd encoder")
	}
	defer func() { _ = enc.Close() }()
	return enc.EncodeAll(plain, nil), nil
}

// ParseDesiredState reads a decrypted desired-state document: the envelope,
// and the change, which is a change document's body and is read by the same
// rules. Every envelope field but fleet_schema is required. A document
// compressed before it was encrypted is read once decompressed.
func ParseDesiredState(data []byte) (DesiredStateEnvelope, ConfigChange, error) {
	var env DesiredStateEnvelope
	data, err := decompressedDocument(data)
	if err != nil {
		return env, ConfigChange{}, err
	}
	change, seen, err := parseChangeDocument(data, &env, true)
	if err != nil {
		return env, change, err
	}
	for _, key := range []string{"api_version", "kind", "product", "installation", "serial", "issued_at", "expires_at"} {
		if !seen[key] {
			return env, change, domain.Usage("the desired-state document has no %s", key)
		}
	}
	switch {
	case env.Kind != domain.DesiredStateKind:
		return env, change, domain.Usage("the document is of kind %q, not %s", env.Kind, domain.DesiredStateKind)
	case env.APIVersion != string(domain.APIVersionV1Alpha1):
		return env, change, domain.Usage("the document's api_version %q is not %s", env.APIVersion,
			domain.APIVersionV1Alpha1)
	case !env.ExpiresAt.After(env.IssuedAt):
		return env, change, domain.Usage("the document expires before it was issued")
	}
	return env, change, nil
}

// parseChangeDocument walks a document's top level. With env, a `release`
// section is read into it, and with envelope the envelope keys are too;
// without, each is an unknown section like any other.
func parseChangeDocument(data []byte, env *DesiredStateEnvelope, envelope bool) (ConfigChange, map[string]bool, error) {
	change := ConfigChange{}
	seen := map[string]bool{}
	if len(data) > ChangeDocumentLimit {
		return change, seen, domain.Usage("the change document is larger than 1 MiB")
	}
	file, err := parser.ParseBytes(data, 0)
	if err != nil {
		return change, seen, notYAML(err)
	}
	if len(file.Docs) > 1 {
		return change, seen, domain.Usage("the change document holds %d YAML documents; it is one", len(file.Docs))
	}
	if len(file.Docs) == 0 || file.Docs[0].Body == nil {
		return change, seen, nil
	}
	top, err := mappingOf(file.Docs[0].Body, "the change document")
	if err != nil || top == nil {
		return change, seen, err
	}

	for _, entry := range top.Values {
		key, err := keyOf(entry)
		if err != nil {
			return change, seen, err
		}
		if seen[key] {
			return change, seen, lineError(entry.Key, "%q appears twice", key)
		}
		seen[key] = true
		switch key {
		case "settings":
			change.Settings, err = scalarMap(entry.Value, key)
		case "parameters":
			change.Parameters, err = scalarMap(entry.Value, key)
		case "secrets":
			var values map[string]string
			if values, err = scalarMap(entry.Value, key); err == nil && values != nil {
				change.Secrets = make(map[string]domain.Secret, len(values))
				for name, value := range values {
					// What a piped `secret set` strips, so `|` gives the
					// bytes `printf '%s\n' "$v" | secret set` stores.
					change.Secrets[name] = domain.NewSecret(strings.TrimSuffix(value, "\n"))
				}
			}
		case "unset":
			change.Unset, err = unsetLists(entry.Value)
		case "release":
			if env == nil {
				return change, seen, lineError(entry.Key, "%q is not a section of a change document", key).
					WithHint("a release is named by the authority's desired-state document, " +
						"on a machine whose operator set sync.allow_release")
			}
			env.Release, err = readRelease(entry.Value)
		case "manager":
			if env == nil {
				return change, seen, lineError(entry.Key, "%q is not a section of a change document", key).
					WithHint("the morzer a machine runs is named by the authority's desired-state document, " +
						"on a machine whose operator set sync.allow_manager; locally, `morzer self-update`")
			}
			env.Manager, err = readManager(entry.Value)
		case "sync", "fleet":
			if env == nil {
				return change, seen, lineError(entry.Key, "%q is not a section of a change document", key).
					WithHint("a machine's intervals are set by the authority's desired-state document, "+
						"on a machine whose operator set sync.allow_intervals; locally, `morzer config set %s.interval=...`", key)
			}
			if env.Intervals == nil {
				env.Intervals = &DesiredIntervals{}
			}
			err = readIntervals(env.Intervals, key, entry.Value)
		default:
			if envelope && isEnvelopeKey(key) {
				err = readEnvelope(env, key, entry.Value)
				break
			}
			hint := "the sections are settings, parameters, secrets and unset"
			if env != nil {
				hint = "the sections are settings, parameters, secrets, unset, release, manager, sync and fleet"
			}
			return change, seen, lineError(entry.Key, "%q is not a section of a change document", key).
				WithHint("%s", hint)
		}
		if err != nil {
			return change, seen, err
		}
	}
	return change, seen, nil
}

// readRelease reads a `release` section: exactly one of a version, which is
// a semver, or `hold: true`. A document without `release` is what lifts a
// hold, so `hold: false` is not a second way to say it.
func readRelease(node ast.Node) (*DesiredRelease, error) {
	m, err := mappingOf(node, "release")
	if err != nil {
		return nil, err
	}
	rel := &DesiredRelease{}
	seen := map[string]bool{}
	var entries []*ast.MappingValueNode
	if m != nil {
		entries = m.Values
	}
	for _, entry := range entries {
		key, err := keyOf(entry)
		if err != nil {
			return nil, err
		}
		if seen[key] {
			return nil, lineError(entry.Key, "release.%s appears twice", key)
		}
		seen[key] = true
		switch key {
		case "version":
			text, ok := scalarText(entry.Value)
			if !ok {
				return nil, lineError(entry.Value, "release.version is not a single value")
			}
			v, err := domain.ParseVersion(text)
			if err != nil {
				return nil, lineError(entry.Value, "release.version %q is not a version", text)
			}
			// Equality ignores build metadata, so 1.3.0+local would
			// read as the installed 1.3.0.
			if v.Metadata() != "" {
				return nil, lineError(entry.Value, "release.version %q carries build metadata", text)
			}
			rel.Version = v.String()
		case "hold":
			if b, ok := entry.Value.(*ast.BoolNode); !ok || !b.Value || b.GetToken().Value != "true" {
				return nil, lineError(entry.Value, "release.hold is only ever true").
					WithHint("a document without release lifts a hold")
			}
			rel.Hold = true
		default:
			return nil, lineError(entry.Key, "release.%s is not a key release takes", key).
				WithHint("release takes version or hold")
		}
	}
	if seen["version"] == seen["hold"] {
		return nil, lineError(node, "release holds exactly one of version or hold")
	}
	return rel, nil
}

// readManager reads a `manager` section: min_version alone, a release's
// version, so neither a prerelease nor one with build metadata.
func readManager(node ast.Node) (*DesiredManager, error) {
	m, err := mappingOf(node, "manager")
	if err != nil {
		return nil, err
	}
	if m == nil || len(m.Values) == 0 {
		return nil, lineError(node, "manager holds no min_version")
	}
	// A key written twice is refused by the parser, before this.
	out := &DesiredManager{}
	for _, entry := range m.Values {
		key, err := keyOf(entry)
		if err != nil {
			return nil, err
		}
		if key != "min_version" {
			return nil, lineError(entry.Key, "manager.%s is not a key manager takes", key).
				WithHint("manager takes min_version")
		}
		text, ok := scalarText(entry.Value)
		if !ok {
			return nil, lineError(entry.Value, "manager.min_version is not a single value")
		}
		if out.MinVersion, ok = managerRelease(text); !ok {
			return nil, lineError(entry.Value, "manager.min_version %q is not a morzer release's version", text).
				WithHint("name a published release, such as 0.32.0")
		}
	}
	return out, nil
}

// managerRelease is text as the version of a morzer release: whole, with no
// prerelease and no build metadata, which compares equal to the release it
// decorates.
func managerRelease(text string) (domain.Version, bool) {
	v, err := domain.ParseVersion(text)
	if err != nil || v.Prerelease() != "" || v.Metadata() != "" || strings.TrimPrefix(text, "v") != v.String() {
		return domain.Version{}, false
	}
	return v, true
}

// peekManager reads a document's `manager` and its expiry before anything
// else of it, and leniently, as a manifest's min_manager_version is read
// (spec 0089 row 4): a section this morzer does not know must not hide that
// the document asks for a newer one. Nil when it cannot tell, or when the
// document names another installation or serial than its signature does:
// what is really wrong is reported once the whole of it is parsed.
func peekManager(data []byte, inst domain.Installation, serial int64) (*DesiredManager, time.Time) {
	data, err := decompressedDocument(data)
	if err != nil || len(data) > ChangeDocumentLimit {
		return nil, time.Time{}
	}
	var p struct {
		Product      string `yaml:"product"`
		Installation string `yaml:"installation"`
		Serial       int64  `yaml:"serial"`
		ExpiresAt    string `yaml:"expires_at"`
		Manager      struct {
			MinVersion string `yaml:"min_version"`
		} `yaml:"manager"`
	}
	if err := yaml.Unmarshal(data, &p); err != nil {
		return nil, time.Time{}
	}
	if p.Product != inst.Product || p.Installation != inst.ID || p.Serial != serial {
		return nil, time.Time{}
	}
	v, ok := managerRelease(p.Manager.MinVersion)
	expires, err := time.Parse(time.RFC3339, p.ExpiresAt)
	if !ok || err != nil {
		return nil, time.Time{}
	}
	return &DesiredManager{MinVersion: v}, expires
}

// readIntervals reads a `sync` section, which takes interval and
// hint_interval, or a `fleet` section, which takes interval. Each value is a
// Go duration, positive and in whole seconds. An empty section is invalid: a
// document without the section is what hands its timers back.
func readIntervals(out *DesiredIntervals, section string, node ast.Node) error {
	m, err := mappingOf(node, section)
	if err != nil {
		return err
	}
	if m == nil || len(m.Values) == 0 {
		return lineError(node, "%s holds no interval", section).
			WithHint("a document without %s leaves those timers to the machine's own settings", section)
	}
	keys := map[string]*time.Duration{"interval": &out.Interval, "hint_interval": &out.HintInterval}
	if section == "fleet" {
		keys = map[string]*time.Duration{"interval": &out.FleetInterval}
	}
	// A key written twice is refused by the parser, before this.
	for _, entry := range m.Values {
		key, err := keyOf(entry)
		if err != nil {
			return err
		}
		field, ok := keys[key]
		if !ok {
			takes := "interval and hint_interval"
			if section == "fleet" {
				takes = "interval"
			}
			return lineError(entry.Key, "%s.%s is not a key %s takes", section, key, section).
				WithHint("%s takes %s", section, takes)
		}
		text, ok := scalarText(entry.Value)
		if !ok {
			return lineError(entry.Value, "%s.%s is not a single value", section, key)
		}
		d, err := time.ParseDuration(text)
		if err != nil || d <= 0 || d%time.Second != 0 {
			return lineError(entry.Value, "%s.%s %q is not a positive duration in whole seconds", section, key, text).
				WithHint("a Go duration such as 90s, 2m or 1h")
		}
		*field = d
	}
	return nil
}

func isEnvelopeKey(key string) bool {
	return slices.Contains([]string{
		"api_version", "kind", "product", "installation", "serial", "issued_at", "expires_at", "fleet_schema",
	}, key)
}

func readEnvelope(env *DesiredStateEnvelope, key string, node ast.Node) error {
	text, ok := scalarText(node)
	if !ok || text == "" {
		return lineError(node, "%s is not a single value", key)
	}
	switch key {
	case "api_version":
		env.APIVersion = text
	case "kind":
		env.Kind = text
	case "product":
		env.Product = text
	case "installation":
		env.Installation = text
	case "serial", "fleet_schema":
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil || n <= 0 || strings.TrimLeft(text, "0123456789") != "" {
			return lineError(node, "%s %q is not a positive whole number", key, text)
		}
		switch {
		case key == "serial":
			env.Serial = n
		case n > math.MaxInt32:
			// Past any schema, and past what an int holds on every
			// platform, so the conversion below is exact.
			return lineError(node, "%s %q is past any fleet row schema", key, text)
		default:
			env.FleetSchema = int(n)
		}
	case "issued_at", "expires_at":
		t, err := time.Parse(time.RFC3339, text)
		if err != nil {
			return lineError(node, "%s %q is not an RFC 3339 time", key, text)
		}
		if key == "issued_at" {
			env.IssuedAt = t
		} else {
			env.ExpiresAt = t
		}
	}
	return nil
}

// mappingOf returns node as a mapping, or nil for an empty section.
func mappingOf(node ast.Node, what string) (*ast.MappingNode, error) {
	switch n := node.(type) {
	case *ast.MappingNode:
		return n, nil
	case *ast.MappingValueNode:
		// A mapping of one entry parses as the entry itself.
		return &ast.MappingNode{Values: []*ast.MappingValueNode{n}}, nil
	case *ast.NullNode:
		return nil, nil
	}
	return nil, lineError(node, "%s is a mapping of names to values", what)
}

func keyOf(entry *ast.MappingValueNode) (string, error) {
	key, ok := scalarText(entry.Key)
	if !ok || key == "" {
		return "", lineError(entry.Key, "a key is a plain name")
	}
	return key, nil
}

// scalarMap reads one section of names and values.
func scalarMap(node ast.Node, section string) (map[string]string, error) {
	m, err := mappingOf(node, section)
	if err != nil || m == nil {
		return nil, err
	}
	out := make(map[string]string, len(m.Values))
	for _, entry := range m.Values {
		name, err := keyOf(entry)
		if err != nil {
			return nil, err
		}
		if _, dup := out[name]; dup {
			return nil, lineError(entry.Key, "%s.%s appears twice", section, name)
		}
		if _, null := entry.Value.(*ast.NullNode); null {
			return nil, lineError(entry.Value, "%s.%s has no value", section, name).
				WithHint("write '' for an empty value, or list the name under unset.%s to remove it", section)
		}
		value, ok := scalarText(entry.Value)
		if !ok {
			return nil, lineError(entry.Value, "%s.%s is not a single value", section, name).
				WithHint("a value is a scalar or a block scalar (|), not a list, a map, a tag or an anchor")
		}
		out[name] = value
	}
	return out, nil
}

func unsetLists(node ast.Node) (ConfigChangeUnset, error) {
	var unset ConfigChangeUnset
	m, err := mappingOf(node, "unset")
	if err != nil || m == nil {
		return unset, err
	}
	seen := map[string]bool{}
	for _, entry := range m.Values {
		key, err := keyOf(entry)
		if err != nil {
			return unset, err
		}
		if seen[key] {
			return unset, lineError(entry.Key, "unset.%s appears twice", key)
		}
		seen[key] = true
		names, err := nameList(entry.Value, "unset."+key)
		if err != nil {
			return unset, err
		}
		switch key {
		case "settings":
			unset.Settings = names
		case "parameters":
			unset.Parameters = names
		case "secrets":
			unset.Secrets = names
		default:
			return unset, lineError(entry.Key, "unset.%s is not a list unset takes", key).
				WithHint("unset takes settings, parameters and secrets")
		}
	}
	return unset, nil
}

func nameList(node ast.Node, what string) ([]string, error) {
	if _, null := node.(*ast.NullNode); null {
		return nil, nil
	}
	seq, ok := node.(*ast.SequenceNode)
	if !ok {
		return nil, lineError(node, "%s is a list of names", what)
	}
	var names []string
	for _, item := range seq.Values {
		name, ok := scalarText(item)
		if !ok || name == "" {
			return nil, lineError(item, "%s holds something other than a name", what)
		}
		if slices.Contains(names, name) {
			return nil, lineError(item, "%s names %q twice", what, name)
		}
		names = append(names, name)
	}
	return names, nil
}

// scalarText is a scalar's text as written: a quoted string's content, a
// block scalar's content, and every other scalar's own token.
func scalarText(node ast.Node) (string, bool) {
	switch n := node.(type) {
	case *ast.StringNode:
		return n.Value, true
	case *ast.LiteralNode:
		return n.Value.Value, true
	case *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.InfinityNode, *ast.NanNode:
		return node.GetToken().Value, true
	}
	return "", false
}

// notYAML reports where the document stops parsing, and not the parser's own
// message: it quotes the document around the fault, and a change document
// holds secret values.
func notYAML(err error) *domain.Error {
	var syntax *yaml.SyntaxError
	if errors.As(err, &syntax) && syntax.Token != nil && syntax.Token.Position != nil {
		return domain.Usage("the change document is not valid YAML at line %d, column %d",
			syntax.Token.Position.Line, syntax.Token.Position.Column).
			WithHint("the parser's message is left out because it quotes the document, which can hold secret values")
	}
	return domain.Usage("the change document is not valid YAML").
		WithHint("the parser's message is left out because it quotes the document, which can hold secret values")
}

func lineError(node ast.Node, format string, args ...any) *domain.Error {
	message := strings.TrimSpace(fmt.Sprintf(format, args...))
	if tok := node.GetToken(); tok != nil && tok.Position != nil {
		return domain.Usage("change document line %d: %s", tok.Position.Line, message)
	}
	return domain.Usage("change document: %s", message)
}
