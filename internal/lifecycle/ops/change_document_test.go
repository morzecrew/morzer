package ops_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// A scalar keeps the text it was written as, and the parameter's own type
// decides what it means (RFC 0056 decision 4). Decoded into Go values first,
// `1.10` would reach a string parameter as 1.1 and `0x1F` as 31.
func TestAChangeKeepsEachScalarAsWritten(t *testing.T) {
	change, err := ops.ParseConfigChange([]byte(`
settings:
  installation.profile: xdns,openvpn
parameters:
  http_port: 9000
  quoted: "9000"
  word: yes
  flag: true
  version: 1.10
  hex: 0x1F
  empty: ''
  rules: |
    allow a
    allow b
secrets:
  upstream_openvpn: |
    client
    remote vpn.example 1194
  token: abc
unset:
  settings: [update.channel]
  parameters: [legacy_proxy]
  secrets: []
`))
	require.NoError(t, err)

	assert.Equal(t, map[string]string{"installation.profile": "xdns,openvpn"}, change.Settings)
	assert.Equal(t, map[string]string{
		"http_port": "9000", "quoted": "9000", "word": "yes", "flag": "true",
		"version": "1.10", "hex": "0x1F", "empty": "", "rules": "allow a\nallow b\n",
	}, change.Parameters)
	assert.Equal(t, "client\nremote vpn.example 1194", change.Secrets["upstream_openvpn"].Reveal(),
		"a secret loses exactly one trailing newline, as a piped `secret set` value does")
	assert.Equal(t, "abc", change.Secrets["token"].Reveal())
	assert.Equal(t, ops.ConfigChangeUnset{
		Settings: []string{"update.channel"}, Parameters: []string{"legacy_proxy"},
	}, change.Unset)
	assert.False(t, change.IsEmpty())
}

func TestAChangeSecretKeepsAllButOneTrailingNewline(t *testing.T) {
	change, err := ops.ParseConfigChange([]byte("secrets:\n  key: |+\n    value\n\n"))
	require.NoError(t, err)
	assert.Equal(t, "value\n", change.Secrets["key"].Reveal())
}

func TestAnEmptyChangeDocumentChangesNothing(t *testing.T) {
	for _, doc := range []string{"", "# nothing\n", "settings:\nparameters: {}\nunset:\n"} {
		change, err := ops.ParseConfigChange([]byte(doc))
		require.NoError(t, err, "%q", doc)
		assert.True(t, change.IsEmpty(), "%q", doc)
	}
}

func TestAChangeDocumentIsStrict(t *testing.T) {
	for doc, want := range map[string]string{
		"settngs:\n  a: b\n":                `line 1: "settngs" is not a section`,
		"parameters:\n  a: [1, 2]\n":        "line 2: parameters.a is not a single value",
		"parameters:\n  a: {b: c}\n":        "parameters.a is not a single value",
		"parameters:\n  a:\n":               "parameters.a has no value",
		"parameters:\n  a: ~\n":             "parameters.a has no value",
		"parameters:\n  a: !!str 5\n":       "parameters.a is not a single value",
		"parameters:\n  a: &x v\n":          "parameters.a is not a single value",
		"parameters:\n  a: 1\n  a: 2\n":     "not valid YAML at line 3, column 3",
		"secrets: [a]\n":                    "secrets is a mapping",
		"unset:\n  parameters: a\n":         "unset.parameters is a list of names",
		"unset:\n  params: [a]\n":           "unset.params is not a list unset takes",
		"unset:\n  secrets: [a, a]\n":       `unset.secrets names "a" twice`,
		"- a\n":                             "the change document is a mapping",
		"settings: {}\n---\nsettings: {}\n": "holds 2 YAML documents",
		"parameters: {a: b\n":               "not valid YAML",
	} {
		_, err := ops.ParseConfigChange([]byte(doc))
		require.Error(t, err, "%q was accepted", doc)
		assert.Contains(t, err.Error(), want, "%q", doc)
		assert.Equal(t, domain.ExitUsage, domain.ExitCode(err), "%q", doc)
	}
}

func TestAChangeDocumentIsBounded(t *testing.T) {
	big := "secrets:\n  a: " + strings.Repeat("x", ops.ChangeDocumentLimit) + "\n"
	_, err := ops.ParseConfigChange([]byte(big))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "larger than 1 MiB")
}

// The parser's own message quotes the document around the fault, and a change
// document holds secret values, so a syntax error names only the position.
func TestABrokenChangeDocumentQuotesNoValue(t *testing.T) {
	_, err := ops.ParseConfigChange([]byte("secrets:\n  key: \"hunter2-MUST-NOT-PRINT\n  other: [\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not valid YAML")
	assert.NotContains(t, err.Error(), "hunter2-MUST-NOT-PRINT")
	assert.NotContains(t, domain.AsError(err).Hint, "hunter2-MUST-NOT-PRINT")
}

const envelope = `api_version: selfhost/v1alpha1
kind: desired-state
product: demo
installation: inst_01
serial: 1794310000123
issued_at: 2026-11-10T12:00:00Z
expires_at: 2026-11-17T12:00:00Z
`

// A desired-state document is a change document's body inside an envelope,
// which ParseDesiredState reads and ParseConfigChange refuses.
func TestADesiredStateDocumentCarriesAnEnvelope(t *testing.T) {
	env, change, err := ops.ParseDesiredState([]byte(envelope + "parameters:\n  site: example.com\n"))
	require.NoError(t, err)
	assert.Equal(t, "demo", env.Product)
	assert.Equal(t, "inst_01", env.Installation)
	assert.Equal(t, int64(1794310000123), env.Serial)
	assert.Equal(t, "2026-11-17T12:00:00Z", env.ExpiresAt.UTC().Format(time.RFC3339))
	assert.Equal(t, map[string]string{"site": "example.com"}, change.Parameters)

	_, err = ops.ParseConfigChange([]byte(envelope))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"api_version" is not a section of a change document`)
}

func TestADesiredStateEnvelopeIsComplete(t *testing.T) {
	for _, tc := range []struct{ drop, replace, want string }{
		{drop: "serial: 1794310000123\n", want: "has no serial"},
		{drop: "expires_at: 2026-11-17T12:00:00Z\n", want: "has no expires_at"},
		{replace: "kind: desired-state", want: `of kind "other"`},
		{replace: "serial: 1794310000123", want: `serial "-5" is not a positive whole number`},
		{replace: "expires_at: 2026-11-17T12:00:00Z", want: `expires_at "next week" is not an RFC 3339 time`},
		{replace: "api_version: selfhost/v1alpha1", want: `api_version "selfhost/v9"`},
	} {
		doc := envelope
		if tc.drop != "" {
			doc = strings.Replace(doc, tc.drop, "", 1)
		}
		if tc.replace != "" {
			key := strings.SplitN(tc.replace, ":", 2)[0]
			value := map[string]string{
				"kind": "other", "serial": "-5", "expires_at": "next week", "api_version": "selfhost/v9",
			}[key]
			doc = strings.Replace(doc, tc.replace, key+": "+value, 1)
		}
		_, _, err := ops.ParseDesiredState([]byte(doc))
		require.Error(t, err, "%q", doc)
		assert.Contains(t, err.Error(), tc.want)
	}
}

// The envelope may state the newest fleet row schema the authority reads, a
// positive whole number (#551). A document without it says nothing, and a body
// `state publish` takes, which carries no envelope, may not carry it.
func TestADesiredStateEnvelopeMayStateTheFleetSchema(t *testing.T) {
	env, _, err := ops.ParseDesiredState([]byte(envelope))
	require.NoError(t, err)
	assert.Zero(t, env.FleetSchema)

	env, _, err = ops.ParseDesiredState([]byte(envelope + "fleet_schema: 7\n"))
	require.NoError(t, err)
	assert.Equal(t, 7, env.FleetSchema)

	for _, bad := range []string{"0", "-1", "7.0", "seven", "''", "[7]"} {
		_, _, err := ops.ParseDesiredState([]byte(envelope + "fleet_schema: " + bad + "\n"))
		require.Error(t, err, "fleet_schema: %s", bad)
		assert.Contains(t, err.Error(), "fleet_schema", "fleet_schema: %s", bad)
	}
	_, _, err = ops.ParseDesiredStateBody([]byte("fleet_schema: 7\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"fleet_schema" is not a section of a change document`)

	// A value no int32 holds is refused, so no platform's int can cut it
	// down to a schema nobody stated: 4294967302 is 6 in 32 bits.
	env, _, err = ops.ParseDesiredState([]byte(envelope + "fleet_schema: 4294967302\n"))
	require.Error(t, err, "read as %d", env.FleetSchema)
	assert.Contains(t, err.Error(), `fleet_schema "4294967302"`)
}

// A document names its release with exactly one of a version or a hold (RFC
// 0068 §5.1); anything else is an invalid document, refused whole. A local
// change document never carries one, and the authority's body, which `state
// publish` takes, may.
func TestADesiredStateDocumentNamesItsRelease(t *testing.T) {
	env, _, err := ops.ParseDesiredState([]byte(envelope + "release:\n  version: 1.3.0\n"))
	require.NoError(t, err)
	require.NotNil(t, env.Release)
	assert.Equal(t, "1.3.0", env.Release.Version)
	assert.False(t, env.Release.Hold)

	env, _, err = ops.ParseDesiredState([]byte(envelope + "release:\n  hold: true\n"))
	require.NoError(t, err)
	require.NotNil(t, env.Release)
	assert.True(t, env.Release.Hold)
	assert.Empty(t, env.Release.Version)

	env, _, err = ops.ParseDesiredState([]byte(envelope + "parameters:\n  site: example.com\n"))
	require.NoError(t, err)
	assert.Nil(t, env.Release, "a document without release says nothing about it")

	for _, tc := range []struct{ name, body, want string }{
		{name: "both", body: "release:\n  version: 1.3.0\n  hold: true\n", want: "exactly one of version or hold"},
		{name: "an empty mapping", body: "release: {}\n", want: "exactly one of version or hold"},
		{name: "no value", body: "release:\n", want: "exactly one of version or hold"},
		{name: "another key", body: "release:\n  channel: stable\n", want: `release.channel is not`},
		{name: "hold false", body: "release:\n  hold: false\n", want: "release.hold is only ever true"},
		{name: "hold yes", body: "release:\n  hold: yes\n", want: "release.hold is only ever true"},
		{name: "not a version", body: "release:\n  version: latest\n", want: `release.version "latest" is not a version`},
		{name: "build metadata", body: "release:\n  version: 1.3.0+local\n", want: `release.version "1.3.0+local" carries build metadata`},
		{name: "a list", body: "release:\n  version: [1.3.0]\n", want: "release.version is not a single value"},
		{name: "not a mapping", body: "release: 1.3.0\n", want: "release is a mapping"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ops.ParseDesiredState([]byte(envelope + tc.body))
			require.Error(t, err, "%q", tc.body)
			assert.Contains(t, err.Error(), tc.want, "%q", tc.body)
		})
	}

	_, err = ops.ParseConfigChange([]byte("release:\n  version: 1.3.0\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"release" is not a section of a change document`)
	assert.Contains(t, domain.AsError(err).Hint, "sync.allow_release",
		"the refusal does not say where a release is named")

	_, _, err = ops.ParseDesiredState([]byte(envelope + "channel: stable\n"))
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "unset, release", "a document's hint leaves out release")

	body, change, err := ops.ParseDesiredStateBody([]byte("release:\n  hold: true\nparameters:\n  site: a\n"))
	require.NoError(t, err)
	require.NotNil(t, body.Release)
	assert.True(t, body.Release.Hold)
	assert.Equal(t, map[string]string{"site": "a"}, change.Parameters)
	_, _, err = ops.ParseDesiredStateBody([]byte(envelope))
	require.Error(t, err, "the authority's body is not an envelope")
}

// A document sets the intervals in two sections of durations (RFC 0070 §5.1):
// positive, whole seconds, each key once, and never an empty section, since a
// document without one is what hands its timers back. A local change document
// never carries them, and the authority's body may.
func TestADesiredStateDocumentSetsTheIntervals(t *testing.T) {
	env, _, err := ops.ParseDesiredState([]byte(envelope +
		"sync:\n  interval: 2m\n  hint_interval: 90s\nfleet:\n  interval: 1h\n"))
	require.NoError(t, err)
	require.NotNil(t, env.Intervals)
	assert.Equal(t, ops.DesiredIntervals{Interval: 2 * time.Minute, HintInterval: 90 * time.Second, FleetInterval: time.Hour},
		*env.Intervals)

	env, _, err = ops.ParseDesiredState([]byte(envelope + "fleet:\n  interval: 5m\n"))
	require.NoError(t, err)
	require.NotNil(t, env.Intervals)
	assert.Equal(t, ops.DesiredIntervals{FleetInterval: 5 * time.Minute}, *env.Intervals,
		"a section the document leaves out is zero, the machine's own")

	env, _, err = ops.ParseDesiredState([]byte(envelope + "parameters:\n  site: example.com\n"))
	require.NoError(t, err)
	assert.Nil(t, env.Intervals, "a document without either section says nothing about the timers")

	for _, tc := range []struct{ name, body, want string }{
		{name: "an unknown key", body: "sync:\n  spread: 1m\n", want: "sync.spread is not a key sync takes"},
		{name: "a fleet hint", body: "fleet:\n  hint_interval: 1m\n", want: "fleet.hint_interval is not a key fleet takes"},
		{name: "a calendar", body: "fleet:\n  schedule: hourly\n", want: "fleet.schedule is not a key fleet takes"},
		{name: "twice", body: "sync:\n  interval: 1m\n  interval: 2m\n", want: "is not valid YAML"},
		{name: "not a duration", body: "sync:\n  interval: often\n", want: `sync.interval "often" is not a positive duration`},
		{name: "no unit", body: "sync:\n  interval: 60\n", want: `sync.interval "60" is not a positive duration`},
		{name: "zero", body: "sync:\n  interval: 0s\n", want: `sync.interval "0s" is not a positive duration`},
		{name: "negative", body: "fleet:\n  interval: -1m\n", want: `fleet.interval "-1m" is not a positive duration`},
		{name: "a fraction", body: "sync:\n  hint_interval: 1500ms\n", want: `sync.hint_interval "1500ms" is not a positive duration in whole seconds`},
		{name: "a list", body: "sync:\n  interval: [1m]\n", want: "sync.interval is not a single value"},
		{name: "empty", body: "sync: {}\n", want: "sync holds no interval"},
		{name: "null", body: "fleet:\n", want: "fleet holds no interval"},
		{name: "not a mapping", body: "sync: 2m\n", want: "sync is a mapping"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ops.ParseDesiredState([]byte(envelope + tc.body))
			require.Error(t, err, "%q", tc.body)
			assert.Contains(t, err.Error(), tc.want, "%q", tc.body)
		})
	}

	for _, section := range []string{"sync", "fleet"} {
		_, err = ops.ParseConfigChange([]byte(section + ":\n  interval: 2m\n"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), `"`+section+`" is not a section of a change document`)
		assert.Contains(t, domain.AsError(err).Hint, "sync.allow_intervals",
			"the refusal does not say where the intervals are set")
	}

	body, _, err := ops.ParseDesiredStateBody([]byte("sync:\n  interval: 2m\n"))
	require.NoError(t, err, "`state publish` refused a body setting the intervals")
	require.NotNil(t, body.Intervals)
	assert.Equal(t, 2*time.Minute, body.Intervals.Interval)
}

// A desired-state document compressed with zstd reads as it would plain, held
// to 1 MiB however it was compressed; one that opens as zstd and does not
// decompress is refused, never read as it stands (#726, RFC 0076 decision 3).
func TestACompressedDesiredStateDocumentReadsWithinItsBound(t *testing.T) {
	doc := "api_version: selfhost/v1alpha1\nkind: desired-state\nproduct: demo\ninstallation: inst_01\n" +
		"serial: 7\nissued_at: 2026-08-03T11:00:00Z\nexpires_at: 2026-08-10T11:00:00Z\n" +
		"parameters:\n  log_level: debug\n"
	whole := func(t *testing.T, data string) []byte {
		t.Helper()
		enc, err := zstd.NewWriter(nil)
		require.NoError(t, err)
		defer func() { _ = enc.Close() }()
		return enc.EncodeAll([]byte(data), nil)
	}
	// A stream, which names no size up front, as a streaming writer's
	// frame does.
	stream := func(t *testing.T, data string) []byte {
		t.Helper()
		var out bytes.Buffer
		enc, err := zstd.NewWriter(&out, zstd.WithWindowSize(1<<20))
		require.NoError(t, err)
		_, err = enc.Write([]byte(data))
		require.NoError(t, err)
		require.NoError(t, enc.Close())
		return out.Bytes()
	}
	pad := strings.Repeat("# padding\n", ops.ChangeDocumentLimit/10)

	for name, tc := range map[string]struct {
		data   []byte
		refuse string
	}{
		"plain":                  {data: []byte(doc)},
		"one frame":              {data: whole(t, doc)},
		"a stream":               {data: stream(t, doc)},
		"one frame past 1 MiB":   {data: whole(t, doc+pad), refuse: "larger than 1 MiB once decompressed"},
		"a stream past 1 MiB":    {data: stream(t, doc+pad), refuse: "larger than 1 MiB once decompressed"},
		"a window past 1 MiB":    {data: func() []byte { b := stream(t, doc); b[4], b[5] = 0x00, 0x70; return b }(), refuse: "a window past 1 MiB"},
		"cut short":              {data: func() []byte { b := whole(t, doc); return b[:len(b)-3] }(), refuse: "does not decompress"},
		"the magic and no frame": {data: []byte{0x28, 0xb5, 0x2f, 0xfd}, refuse: "does not decompress"},
	} {
		t.Run(name, func(t *testing.T) {
			env, change, err := ops.ParseDesiredState(tc.data)
			if tc.refuse != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.refuse)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, int64(7), env.Serial)
			assert.Equal(t, "debug", change.Parameters["log_level"])
		})
	}
}

// A document's `manager` holds min_version alone, a release's version, and is
// no section of a local change (spec 0089 row 3).
func TestADocumentNamesTheLeastMorzer(t *testing.T) {
	const envelope = "api_version: selfhost/v1alpha1\nkind: desired-state\nproduct: demo\ninstallation: inst_01\n" +
		"serial: 7\nissued_at: 2026-08-03T11:00:00Z\nexpires_at: 2026-08-10T11:00:00Z\n"
	env, _, err := ops.ParseDesiredState([]byte(envelope + "manager:\n  min_version: 0.32.0\n"))
	require.NoError(t, err)
	require.NotNil(t, env.Manager)
	assert.Equal(t, "0.32.0", env.Manager.MinVersion.String())

	for _, tc := range []struct{ name, body, want string }{
		{"a prerelease", "manager:\n  min_version: 0.32.0-rc.1\n", `min_version "0.32.0-rc.1" is not a morzer release's version`},
		{"build metadata", "manager:\n  min_version: 0.32.0+local\n", "is not a morzer release's version"},
		{"a minor line", "manager:\n  min_version: 0.32\n", `min_version "0.32" is not`},
		{"not a version", "manager:\n  min_version: latest\n", `min_version "latest" is not`},
		{"a list", "manager:\n  min_version: [0.32.0]\n", "min_version is not a single value"},
		{"another key", "manager:\n  min_version: 0.32.0\n  source: x\n", "manager.source is not a key manager takes"},
		{"empty", "manager: {}\n", "manager holds no min_version"},
		{"null", "manager:\n", "manager holds no min_version"},
		{"not a mapping", "manager: 0.32.0\n", "manager is a mapping"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ops.ParseDesiredState([]byte(envelope + tc.body))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}

	_, err = ops.ParseConfigChange([]byte("manager:\n  min_version: 0.32.0\n"))
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "sync.allow_manager")
}
