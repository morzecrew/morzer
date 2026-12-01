package domain_test

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	"github.com/morzecrew/morzer/internal/domain"
)

// A document's objects are found by name alone, so the name parser is what
// stands between a listing and a fetch: only `<digits>.age` and its signature
// directly under the prefix are documents.
func TestOnlySerialNamedPairsUnderThePrefixAreDocuments(t *testing.T) {
	prefix := domain.DesiredStatePrefix("demo", "inst_01")
	doc, sig := domain.DesiredStateKeys("demo", "inst_01", 42)
	assert.Equal(t, "state/demo/inst_01/42.age", doc)
	assert.Equal(t, doc+".minisig", sig)

	for key, want := range map[string]struct {
		serial  int64
		sig, ok bool
	}{
		doc:                                 {serial: 42, ok: true},
		sig:                                 {serial: 42, sig: true, ok: true},
		prefix + "+5.age":                   {},
		prefix + "007.age":                  {},
		prefix + "01.age.minisig":           {},
		prefix + "0.age":                    {},
		prefix + "05x.age":                  {},
		prefix + "7.yaml":                   {},
		prefix + "sub/7.age":                {},
		"state/demo/inst_02/7.age":          {},
		prefix + "99999999999999999999.age": {},
	} {
		serial, isSig, ok := domain.ParseDesiredStateKey(prefix, key)
		assert.Equal(t, want.ok, ok, key)
		if want.ok {
			assert.Equal(t, want.serial, serial, key)
			assert.Equal(t, want.sig, isSig, key)
		}
	}
}

func TestADesiredStateCommentReadsBack(t *testing.T) {
	product, id, serial, ok := domain.ParseDesiredStateComment(domain.DesiredStateComment("demo", "inst_01", 7))
	require.True(t, ok)
	assert.Equal(t, []any{"demo", "inst_01", int64(7)}, []any{product, id, serial})

	for _, comment := range []string{
		"",
		"timestamp:1794310000\tfile:7.age",
		"morzer desired-state product=demo installation=inst_01",
		"morzer desired-state product=demo installation=inst_01 serial=+7",
		"morzer desired-state product=demo installation=inst_01 serial=07",
		"morzer desired-state product=demo installation=inst_01 serial=0",
		"morzer fleet-row product=demo installation=inst_01 serial=7",
		"morzer desired-state product= installation=inst_01 serial=7",
	} {
		_, _, _, ok := domain.ParseDesiredStateComment(comment)
		assert.False(t, ok, "%q", comment)
	}
}

// The id the watermark is kept under is the one the signer prints for the
// same key, so an operator can match `sync status` to `minisign -G`'s output.
func TestMinisignKeyIDIsTheSignersID(t *testing.T) {
	key, err := minisign.New(filepath.Join(t.TempDir(), "authority.key"), "authority").EnsureKey(context.Background())
	require.NoError(t, err)
	assert.Equal(t, key.KeyID, domain.MinisignKeyID(key.Line))
	assert.Empty(t, domain.MinisignKeyID("RWQnot-a-key"))
	assert.Empty(t, domain.MinisignKeyID(""))
}

// State edited by hand meets the rules `config set` keeps: sync on needs a
// target and an authority, as `update.auto_apply` needs a signature
// requirement, and an interval below a minute is refused rather than handed to
// a timer as a period of nothing.
func TestAnInstallationsSyncBlockIsValidated(t *testing.T) {
	base := domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion, ID: "inst_01", Product: "demo",
	}
	require.NoError(t, base.Validate())

	on := base
	on.Sync = domain.SyncConfig{Enabled: true, Target: "file:///srv/state"}
	err := on.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sync.enabled")

	fast := base
	fast.Sync.Interval = "500ms"
	err = fast.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sync.interval")
	assert.Equal(t, domain.DefaultSyncInterval, fast.Sync.SyncInterval(),
		"a reader was handed an interval below the minimum")

	// The hint's values, as the settings take them (#483).
	for field, set := range map[string]func(*domain.SyncConfig){
		"sync.hint":          func(s *domain.SyncConfig) { s.Hint = "has space.example.org" },
		"sync.hint_interval": func(s *domain.SyncConfig) { s.HintInterval = "1s" },
		"sync.hint_spread":   func(s *domain.SyncConfig) { s.HintSpread = "soon" },
	} {
		bad := base
		set(&bad.Sync)
		err = bad.Validate()
		require.Error(t, err, field)
		assert.Contains(t, err.Error(), field)
	}
}

// A hint is compared as a whole set, never read: the same strings in another
// order are the same hint, and one past the bounds is no hint at all (#482).
func TestAHintIsItsSetOfStrings(t *testing.T) {
	a, err := domain.HintDigest([]string{"serial=42", "at=noon"})
	require.NoError(t, err)
	b, err := domain.HintDigest([]string{"at=noon", "serial=42"})
	require.NoError(t, err)
	assert.Equal(t, a, b, "the order of the TXT strings changed the hint")
	c, err := domain.HintDigest([]string{"serial=43", "at=noon"})
	require.NoError(t, err)
	assert.NotEqual(t, a, c)
	assert.NotContains(t, a, "serial", "the digest carries a value")

	nine := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}
	_, err = domain.HintDigest(nine)
	assert.Error(t, err, "nine strings were read")
	long := make([]byte, 256)
	for i := range long {
		long[i] = 'x'
	}
	_, err = domain.HintDigest([]string{string(long)})
	assert.Error(t, err, "a string over 255 bytes was read")
	_, err = domain.HintDigest(nil)
	assert.NoError(t, err, "an empty set is a set")

	// A set holds each string once (#483).
	once, err := domain.HintDigest([]string{"a", "b"})
	require.NoError(t, err)
	twice, err := domain.HintDigest([]string{"a", "b", "a"})
	require.NoError(t, err)
	assert.Equal(t, once, twice, "a repeated string changed the hint")

	// The bound is on the set, so repeats do not push it over (#487).
	repeated := []string{"a", "b", "a", "b", "a", "b", "a", "b", "a"}
	got, err := domain.HintDigest(repeated)
	require.NoError(t, err, "nine strings that are two were refused")
	assert.Equal(t, once, got)

	// A string holding the separator is not two strings (#483).
	joined, err := domain.HintDigest([]string{"a\x00b"})
	require.NoError(t, err)
	split, err := domain.HintDigest([]string{"a", "b"})
	require.NoError(t, err)
	assert.NotEqual(t, joined, split, "two sets hashed alike")
}

// With a hint, the timer ticks at the hint interval and the target is still
// listed at sync.interval; without one, the timer is sync.interval (#482).
func TestTheSyncTimerTicksAtTheHintIntervalWithAHint(t *testing.T) {
	c := domain.SyncConfig{Interval: "1h"}
	assert.Equal(t, time.Hour, c.TimerInterval())
	c.Hint = "_morzer.example.org"
	assert.Equal(t, domain.DefaultSyncHintInterval, c.TimerInterval())
	c.HintInterval = "30s"
	assert.Equal(t, 30*time.Second, c.TimerInterval())
	assert.Equal(t, time.Hour, c.SyncInterval(), "the safety poll moved with the hint")
	assert.Equal(t, domain.DefaultSyncHintSpread, c.SyncHintSpread())
	c.HintSpread = "0s"
	assert.Equal(t, time.Duration(0), c.SyncHintSpread())

	// A hint interval longer than sync.interval would stretch the safety
	// poll: the timer ticks at the shorter, whichever was set first (#483).
	c.Interval, c.HintInterval = "2m", "5m"
	assert.Equal(t, 2*time.Minute, c.TimerInterval(), "the safety poll waited past sync.interval")

	// A spread above sync.interval would delay the safety poll by more
	// than an interval; the largest duration would overflow (#483).
	c.HintSpread = time.Duration(math.MaxInt64).String()
	assert.Equal(t, 2*time.Minute, c.SyncHintSpread(), "the spread outlasted sync.interval")
}

func TestASyncHintIsADNSName(t *testing.T) {
	for _, ok := range []string{"x7k2q.hints.example.org", "_morzer.example.org", "example.org."} {
		assert.NoError(t, domain.ValidateSyncHint(ok), ok)
	}
	// A single label is relative: the resolver would append its search
	// domains (#483).
	for _, bad := range []string{"", "has space.example.org", "https://example.org", "a..b", "-x.example.org", "single", "single."} {
		assert.Error(t, domain.ValidateSyncHint(bad), bad)
	}
}

// A hint's resolver is an https URL with no login: the hint would otherwise
// cross the network in the clear, or a login would sit in the state (#484).
func TestASyncHintResolverIsAnHTTPSURLWithNoLogin(t *testing.T) {
	for _, ok := range []string{"https://cloudflare-dns.com/dns-query", "https://dns.example:8443/q"} {
		assert.NoError(t, domain.ValidateSyncHintResolver(ok), ok)
	}
	for _, bad := range []string{
		"", "http://dns.example/dns-query", "https://user:secret@dns.example/dns-query",
		"https://user@dns.example/", "https:///dns-query", "dns.example", "ftp://dns.example/",
		"https://dns.example/dns-query?token=secret", "https://dns.example/dns-query#secret",
		"https://dns.example:0/dns-query", "https://dns.example:70000/dns-query", "https://dns.example:x/q",
	} {
		err := domain.ValidateSyncHintResolver(bad)
		require.Error(t, err, bad)
		assert.NotContains(t, err.Error(), "secret", "the refusal printed a login")
	}

	inst := domain.Installation{SchemaVersion: domain.InstallationSchemaVersion, ID: "inst_01", Product: "demo"}
	inst.Sync.HintResolver = "http://dns.example/dns-query"
	err := inst.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sync.hint_resolver")
}
