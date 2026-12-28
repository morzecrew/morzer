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

// sync.allow_release takes its three values, and anything but off needs a
// pinned key, the channel and update.check (RFC 0068 decision 4).
func TestAllowReleaseNeedsAKeyTheChannelAndConsent(t *testing.T) {
	inst := func(mutate func(*domain.Installation)) domain.Installation {
		i := domain.Installation{
			SchemaVersion: domain.InstallationSchemaVersion, ID: "inst_01", Product: "demo",
			Policy: domain.DefaultPolicy(),
		}
		i.Policy.RequireSignature, i.Policy.SigningKeys = true, []string{"RWQfakekey"}
		i.Update.Channel, i.Update.Check = "oci://registry.example/demo/bundle:stable", true
		i.Sync.AllowRelease = domain.AllowReleaseGated
		mutate(&i)
		return i
	}
	require.NoError(t, inst(func(*domain.Installation) {}).Validate())
	require.NoError(t, inst(func(i *domain.Installation) { i.Sync.AllowRelease = domain.AllowReleaseOff }).Validate())
	for name, mutate := range map[string]func(*domain.Installation){
		"another value":       func(i *domain.Installation) { i.Sync.AllowRelease = "sometimes" },
		"no signature":        func(i *domain.Installation) { i.Policy.RequireSignature = false },
		"no key":              func(i *domain.Installation) { i.Policy.SigningKeys = nil },
		"no channel":          func(i *domain.Installation) { i.Update.Channel = "" },
		"no consent to check": func(i *domain.Installation) { i.Update.Check = false },
	} {
		t.Run(name, func(t *testing.T) {
			err := inst(mutate).Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "sync.allow_release")
		})
	}
}

// The authority owns the release only while the applied document that named
// it is in force, on a machine that allows it (decisions 15 and 21).
func TestAReleaseIsInForceOnlyWithItsDocument(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	cfg := domain.SyncConfig{
		AllowRelease: domain.AllowReleaseGated,
		Applied: &domain.SyncDocument{Serial: 40, AuthorityKeyID: "K",
			ExpiresAt: domain.NewTime(now.Add(time.Hour))},
		Release: &domain.SyncRelease{Serial: 40, AuthorityKeyID: "K", Hold: true, State: domain.ReleaseHeld},
	}
	assert.True(t, cfg.ReleaseInForce(now))
	assert.False(t, cfg.ReleaseInForce(now.Add(2*time.Hour)), "an expired document still owns the release")

	off := cfg
	off.AllowRelease = ""
	assert.False(t, off.ReleaseInForce(now), "a machine that does not allow it is owned")
	refused := cfg
	refused.Release = &domain.SyncRelease{Serial: 40, AuthorityKeyID: "K", Hold: true,
		State: domain.ReleaseRefused, Class: domain.ReleaseNotAllowed}
	assert.False(t, refused.ReleaseInForce(now), "a release refused as not-allowed owns the machine")
	other := cfg
	other.Applied = &domain.SyncDocument{Serial: 41, AuthorityKeyID: "K", ExpiresAt: cfg.Applied.ExpiresAt}
	assert.False(t, other.ReleaseInForce(now), "a release another document named owns the machine")
}

// The row's release block is built field by field: never the refusal's text,
// which can quote what the release refused.
func TestTheRowCarriesTheReleaseAndNeverItsMessage(t *testing.T) {
	inst := domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion, ID: "inst_01", Product: "demo",
		Sync: domain.SyncConfig{Target: "s3://b/p", Authority: domain.AuthorityKeys{"RWQfakekey"}, Release: &domain.SyncRelease{
			Serial: 40, Version: "1.3.0", State: domain.ReleaseRefused, Class: domain.ReleaseGate,
			Digest: "sha256:abc", Message: "the release reads pw1a2b",
		}},
	}
	assert.Equal(t, "release 1.3.0 refused (gate)", inst.Sync.Release.Describe())
	assert.Equal(t, "hold in force", domain.SyncRelease{Hold: true, State: domain.ReleaseHeld}.Describe())
	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: inst})
	require.NotNil(t, row.Sync)
	require.NotNil(t, row.Sync.Release)
	assert.Equal(t, domain.FleetSyncRelease{Version: "1.3.0", State: domain.ReleaseRefused, Class: domain.ReleaseGate},
		*row.Sync.Release)
}

// A hand-edited git sync.target is held to its own floor, takes no hint, and
// moving to an object store brings the minute floor back (RFC 0069 decision 7).
func TestAGitSyncTargetIsValidatedByItsKind(t *testing.T) {
	base := domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion, ID: "inst_01", Product: "demo",
	}
	git := base
	git.Sync = domain.SyncConfig{Target: "git+https://git.example.invalid/acme/fleet.git", Interval: "10s"}
	require.NoError(t, git.Validate(), "a 10s interval was refused on a git target")
	assert.Equal(t, 10*time.Second, git.Sync.SyncInterval())

	git.Sync.Interval = "5s"
	require.Error(t, git.Validate(), "an interval under 10s was accepted on a git target")

	bucket := base
	bucket.Sync = domain.SyncConfig{Target: "s3://bucket/state", Interval: "10s"}
	require.Error(t, bucket.Validate(), "a 10s interval was accepted on an object store")

	for _, tc := range []struct {
		name string
		set  func(*domain.SyncConfig)
	}{
		{"sync.hint", func(s *domain.SyncConfig) { s.Hint = "sync.example.org" }},
		{"sync.hint_interval", func(s *domain.SyncConfig) { s.HintInterval = "30s" }},
		{"sync.hint_spread", func(s *domain.SyncConfig) { s.HintSpread = "5s" }},
		{"sync.hint_resolver", func(s *domain.SyncConfig) { s.HintResolver = "https://dns.example.org/dns-query" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hinted := base
			hinted.Sync = domain.SyncConfig{Target: "git+ssh://git@git.example.invalid/acme/fleet.git"}
			tc.set(&hinted.Sync)
			err := hinted.Validate()
			require.Error(t, err, "%s was accepted beside a git target", tc.name)
			assert.Contains(t, err.Error(), tc.name)
		})
	}
}

// A git target is one whatever case its scheme is written in, as the parser
// reads it; a git+https:// login, where a token would sit, is refused, and so
// is a URL ending in a query or fragment marker.
func TestAGitTargetIsReadAsTheParserReadsIt(t *testing.T) {
	assert.True(t, domain.SyncConfig{Target: "GIT+HTTPS://git.example.invalid/acme/fleet.git"}.Git())
	for _, raw := range []string{
		"git+https://pw1a2b@git.example.invalid/acme/fleet.git",
		"git+https://git.example.invalid/acme/fleet.git?",
		"git+https://git.example.invalid/acme/fleet.git#",
	} {
		_, err := domain.ParseSyncTarget(raw)
		assert.Error(t, err, "%s was accepted", raw)
	}
	_, err := domain.ParseSyncTarget("git+ssh://git@git.example.invalid/acme/fleet.git")
	assert.NoError(t, err, "git+ssh's git@ login was refused")
}

// Refusing a git URL as a backup target names its scheme, never the URL,
// which may carry a token as its login.
func TestARefusedGitBackupTargetIsNotQuoted(t *testing.T) {
	_, err := domain.ParseBackupTarget("git+https://pw1a2b@git.example.invalid/acme/fleet.git")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "pw1a2b", "the refusal quoted a token")
	assert.Contains(t, err.Error(), "never backups")
}

// Only the facts pair beside a row is the machine's own: a facts.age
// anywhere else under fleet/ is somebody else's object, which `fleet ls`
// reports.
func TestIsFactsKeyNamesOnlyThePairBesideARow(t *testing.T) {
	doc, sig, err := domain.FactsKeys("demo", "inst_01M72B61SSWFT54B6KTJC26YD0")
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		key  string
		want bool
	}{
		{"the facts beside a row", doc, true},
		{"their signature", sig, true},
		{"the row itself", "fleet/demo/inst_01M72B61SSWFT54B6KTJC26YD0/status.json", false},
		{"facts one level up", "fleet/demo/facts.age", false},
		{"facts one level down", "fleet/demo/inst_01M72B61SSWFT54B6KTJC26YD0/x/facts.age", false},
		{"facts outside fleet/", "attestations/demo/facts.age", false},
		{"a name ending in facts.age", "fleet/demo/inst_01M72B61SSWFT54B6KTJC26YD0/oldfacts.age", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, domain.IsFactsKey(tc.key))
		})
	}
}

// A document waits for morzer from a pending update, or one swapped in, until
// it is applied, refused or expired, or another authority is pinned (spec 0089
// row 10).
func TestADocumentWaitsForMorzer(t *testing.T) {
	now := time.Date(2026, 8, 11, 12, 0, 0, 0, time.UTC)
	const key = "RWQfakekey"
	keyID := domain.AuthorityKeys{key}.KeyID()
	for name, tc := range map[string]struct {
		change func(*domain.SyncConfig)
		waits  bool
	}{
		"pending":               {func(*domain.SyncConfig) {}, true},
		"updated":               {func(c *domain.SyncConfig) { c.Manager.State = domain.ManagerUpdated }, true},
		"installed":             {func(c *domain.SyncConfig) { c.Manager.State = domain.ManagerInstalled }, false},
		"refused":               {func(c *domain.SyncConfig) { c.Manager.State = domain.ManagerRefused }, false},
		"expired":               {func(c *domain.SyncConfig) { c.Manager.ExpiresAt = domain.NewTime(now) }, false},
		"an older one applied":  {func(c *domain.SyncConfig) { c.Applied = &domain.SyncDocument{Serial: 9, AuthorityKeyID: keyID} }, true},
		"applied":               {func(c *domain.SyncConfig) { c.Applied = &domain.SyncDocument{Serial: 10, AuthorityKeyID: keyID} }, false},
		"refused whole":         {func(c *domain.SyncConfig) { c.Refused = &domain.SyncDocument{Serial: 10, AuthorityKeyID: keyID} }, false},
		"another authority's":   {func(c *domain.SyncConfig) { c.Manager.AuthorityKeyID = "other" }, false},
		"no document named one": {func(c *domain.SyncConfig) { c.Manager = nil }, false},
	} {
		t.Run(name, func(t *testing.T) {
			c := domain.SyncConfig{Authority: domain.AuthorityKeys{key}, Manager: &domain.SyncManager{
				Serial: 10, AuthorityKeyID: keyID, State: domain.ManagerPending, ExpiresAt: domain.NewTime(now.Add(time.Hour)),
			}}
			tc.change(&c)
			assert.Equal(t, tc.waits, c.ManagerWaits(now))
		})
	}
}
