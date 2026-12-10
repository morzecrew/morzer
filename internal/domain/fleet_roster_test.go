package domain_test

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// The roster is the trust anchor, so every refusal here is one an operator
// meets when they write the file -- the only moment it is cheap to fix. A
// roster that parses and is wrong reports an installation absent forever, which
// is the exact failure it was added to detect, arriving as a false positive
// that trains somebody to ignore the column.

// Keys of the shape minisign prints: standard base64 of exactly 42 bytes.
// Fake, but validly shaped, because a key that is *not* validly shaped is now
// a refusal -- it could never verify anything, and a roster carrying one
// reports every row from that machine exactly the way a forgery reports.
const (
	fixtureKey      = "RWT6zgAAAAAAAXRoaXMga2V5IGlzIGEgZml4dHVyZSBub3QgYSByZWFs"
	otherFixtureKey = "RWT6zgAAAAAAAWEgc2Vjb25kIGZpeHR1cmUga2V5LCBhbHNvIG5vdCBy"
)

func validRoster() domain.FleetRoster {
	return domain.FleetRoster{
		Schema: domain.FleetRosterSchemaVersion,
		Installations: []domain.FleetRosterEntry{
			{Product: "demo", ID: "inst_01A", PublicKey: fixtureKey},
		},
	}
}

func TestARosterValidatesWhatItCanCheck(t *testing.T) {
	require.NoError(t, validRoster().Validate())
	typed := validRoster()
	typed.Installations[0].PublicKey = "minisign-ed25519:" + fixtureKey
	require.NoError(t, typed.Validate(), "a minisign key written with its suite is the same key")

	cases := map[string]struct {
		roster domain.FleetRoster
		says   string
	}{
		"no schema": {
			roster: domain.FleetRoster{Installations: validRoster().Installations},
			says:   "no schema version",
		},
		"a newer schema": {
			roster: domain.FleetRoster{
				Schema:        domain.FleetRosterSchemaVersion + 1,
				Installations: validRoster().Installations,
			},
			says: "newer manager",
		},
		"nobody": {
			roster: domain.FleetRoster{Schema: domain.FleetRosterSchemaVersion},
			says:   "names no installations",
		},
		"a product no key could be built from": {
			roster: domain.FleetRoster{
				Schema: domain.FleetRosterSchemaVersion,
				Installations: []domain.FleetRosterEntry{
					{Product: "../etc", ID: "inst_01A"},
				},
			},
			says: "is not an installation",
		},
		"an id no key could be built from": {
			roster: domain.FleetRoster{
				Schema: domain.FleetRosterSchemaVersion,
				Installations: []domain.FleetRosterEntry{
					{Product: "demo", ID: "../../etc/passwd"},
				},
			},
			says: "is not an installation",
		},
		"one installation twice": {
			roster: domain.FleetRoster{
				Schema: domain.FleetRosterSchemaVersion,
				Installations: []domain.FleetRosterEntry{
					{Product: "demo", ID: "inst_01A", PublicKey: fixtureKey},
					{Product: "demo", ID: "inst_01A", PublicKey: otherFixtureKey},
				},
			},
			says: "both name demo/inst_01A",
		},
		"a whole public-key file pasted in": {
			roster: domain.FleetRoster{
				Schema: domain.FleetRosterSchemaVersion,
				Installations: []domain.FleetRosterEntry{
					{
						Product:   "demo",
						ID:        "inst_01A",
						PublicKey: "untrusted comment: minisign public key\nRWQfaKe000",
					},
				},
			},
			says: "not usable",
		},
		// A version below the first one there has ever been. Distinct from
		// zero, which is the field being absent, and it must not be told to
		// upgrade the manager -- there is nothing newer to go and get.
		"a schema version below the first": {
			roster: domain.FleetRoster{
				Schema: -1,
				Installations: []domain.FleetRosterEntry{
					{Product: "demo", ID: "inst_01A", PublicKey: fixtureKey},
				},
			},
			says: "not a version",
		},
		// The shapes that survive the single-line check and still verify
		// nothing. Both would report the installation they name as
		// unverifiable on every run, which is what a forged row looks like.
		"a key that is not base64": {
			roster: domain.FleetRoster{
				Schema: domain.FleetRosterSchemaVersion,
				Installations: []domain.FleetRosterEntry{
					{Product: "demo", ID: "inst_01A", PublicKey: "not-a-minisign-key"},
				},
			},
			says: "not base64",
		},
		"a key that is base64 and the wrong length": {
			roster: domain.FleetRoster{
				Schema: domain.FleetRosterSchemaVersion,
				Installations: []domain.FleetRosterEntry{
					// Decodes cleanly, to eight bytes rather than 42.
					{Product: "demo", ID: "inst_01A", PublicKey: "RWQfaKe0000="},
				},
			},
			says: "minisign public key is 42",
		},
		// A schema 1 entry holds one key, and fleet rows are verified with
		// the machine's minisign key; a key per suite is schema 2's (RFC
		// 0078 P3), so an ML-DSA key here could only replace the key rows
		// are checked with.
		"an ML-DSA key in a schema 1 entry": {
			roster: domain.FleetRoster{
				Schema: 1,
				Installations: []domain.FleetRosterEntry{
					{Product: "demo", ID: "inst_01A", PublicKey: "mldsa65:" + base64.StdEncoding.EncodeToString(make([]byte, 1952))},
				},
			},
			says: "roster schema 2",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := tc.roster.Validate()
			require.Error(t, err, "a roster that cannot do its job was accepted")
			assert.Contains(t, domain.AsError(err).Message, tc.says)
		})
	}
}

// pqFixtureKey is an ML-DSA-65 key of the right length, never used to verify.
var pqFixtureKey = "mldsa65:" + base64.StdEncoding.EncodeToString(make([]byte, domain.MLDSA65PublicKeySize))

// Roster schema 2 binds a key per suite (RFC 0078 decision 26): `keys`, the
// minisign key among them, or `key` as before. Schema 1 is still read.
func TestARosterOfSchema2BindsAKeyPerSuite(t *testing.T) {
	entry := domain.FleetRosterEntry{Product: "demo", ID: "inst_01A", Keys: []string{pqFixtureKey, fixtureKey}}
	roster := domain.FleetRoster{Schema: 2, Installations: []domain.FleetRosterEntry{entry}}
	require.NoError(t, roster.Validate())
	assert.Equal(t, fixtureKey, entry.MinisignKey())
	pq := entry.PostQuantumKeys()
	require.Len(t, pq, 1)
	assert.Equal(t, domain.SuiteMLDSA65, pq[0].Suite)
	assert.Empty(t, roster.Unkeyed())

	one := validRoster()
	one.Schema = 1
	require.NoError(t, one.Validate(), "a schema 1 roster is still read")
	assert.Equal(t, fixtureKey, one.Installations[0].MinisignKey())
	assert.Empty(t, one.Installations[0].PostQuantumKeys())

	with := func(schema int, e domain.FleetRosterEntry) domain.FleetRoster {
		e.Product, e.ID = "demo", "inst_01A"
		return domain.FleetRoster{Schema: schema, Installations: []domain.FleetRosterEntry{e}}
	}
	for name, tc := range map[string]struct {
		roster domain.FleetRoster
		says   string
	}{
		"keys in a schema 1 roster": {with(1, domain.FleetRosterEntry{Keys: []string{fixtureKey}}), "roster schema 2"},
		"key and keys":              {with(2, domain.FleetRosterEntry{PublicKey: fixtureKey, Keys: []string{pqFixtureKey}}), "both `key` and `keys`"},
		"two keys of one suite":     {with(2, domain.FleetRosterEntry{Keys: []string{fixtureKey, otherFixtureKey}}), "two minisign-ed25519 keys"},
		"no minisign key":           {with(2, domain.FleetRosterEntry{Keys: []string{pqFixtureKey}}), "names no minisign key"},
		"an ML-DSA key alone":       {with(2, domain.FleetRosterEntry{PublicKey: pqFixtureKey}), "names no minisign key"},
		"a key that does not parse": {with(2, domain.FleetRosterEntry{Keys: []string{fixtureKey, "mldsa65:AAAA"}}), "not usable"},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.roster.Validate()
			require.Error(t, err)
			assert.Contains(t, domain.AsError(err).Message, tc.says)
		})
	}
}

// The refusal carries what is wrong and what to do, not only where.
//
// AsError reports the *outermost* structured error, so a wrap that adds
// context and no hint of its own silently discards the one sentence telling
// the operator what to do -- which is why this repo has WithHintFrom. An
// operator holding twelve machines and the sentence "the key for demo/inst_01A
// is not usable" has been handed the line number and nothing else, for a file
// whose whole purpose is to be got right once.
func TestARosterRefusalCarriesItsReasonAndItsRemedy(t *testing.T) {
	roster := domain.FleetRoster{
		Schema: domain.FleetRosterSchemaVersion,
		Installations: []domain.FleetRosterEntry{
			{Product: "demo", ID: "inst_01A", PublicKey: "not-a-minisign-key"},
		},
	}

	err := roster.Validate()
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "not base64",
		"the refusal names the entry and not what is wrong with it")
	assert.Contains(t, domain.AsError(err).Hint, "fleet publish --dry-run",
		"the wrap discarded the remedy the inner refusal carried")
}

// A roster entry with no key is a roster entry, not a refusal.
//
// The fail-closed reading would require one, and it would make absence
// reporting -- the half an operator wants first -- unavailable until twelve
// public keys have been collected by hand. The reader says what it cannot do
// instead, which is the discipline this feature follows everywhere else.
func TestARosterEntryWithoutAKeyIsAllowedAndNamed(t *testing.T) {
	roster := domain.FleetRoster{
		Schema: domain.FleetRosterSchemaVersion,
		Installations: []domain.FleetRosterEntry{
			{Product: "demo", ID: "inst_01B"},
			{Product: "demo", ID: "inst_01A", PublicKey: fixtureKey},
			{Product: "web", ID: "inst_01C", PublicKey: "   "},
		},
	}
	require.NoError(t, roster.Validate())
	assert.Equal(t, []string{"demo/inst_01B", "web/inst_01C"}, roster.Unkeyed(),
		"an entry binding nothing was not named, so the reader cannot say it")
}

// The zero value is "no roster", unambiguously.
//
// Validate refuses one naming nobody, so an empty file is an operator's mistake
// rather than a fleet of nobody -- which is what makes this test's premise hold
// and what stops a typo silently turning off both answers a roster buys.
func TestAnAbsentRosterIsDistinguishableFromAnEmptyOne(t *testing.T) {
	assert.False(t, domain.FleetRoster{}.Given())
	assert.True(t, validRoster().Given())

	empty := domain.FleetRoster{Schema: domain.FleetRosterSchemaVersion}
	require.Error(t, empty.Validate(),
		"an empty roster parsed as a fleet of nobody, which reads as no roster at all")
}

func TestARosterAnswersForOneInstallation(t *testing.T) {
	roster := validRoster()

	entry, ok := roster.Entry("demo", "inst_01A")
	require.True(t, ok)
	assert.NotEmpty(t, entry.PublicKey)

	_, ok = roster.Entry("demo", "inst_01B")
	assert.False(t, ok, "the roster answered for an installation it does not name")

	// The product is part of the identity, not decoration: two products may
	// legitimately use the same installation id, and a lookup that matched
	// on the id alone would hand one machine's key to the other.
	_, ok = roster.Entry("web", "inst_01A")
	assert.False(t, ok)
}
