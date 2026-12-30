package domain_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// The repository's own release key, and the id minisign prints for it
// (install.sh carries both).
const (
	releaseKey   = "RWRS3ZHbN8tEYuF9Se2e+JzQMiUCoLbABbJtzSxBThI/U4Bhw+AR+IbQ"
	releaseKeyID = "6244CB37DB91DD52"
)

func typed(suite domain.SignatureSuite, raw []byte) string {
	return string(suite) + ":" + base64.StdEncoding.EncodeToString(raw)
}

// A key of n bytes, each b: what matters to a parser is the length.
func keyBytes(n int, b byte) []byte { return bytes.Repeat([]byte{b}, n) }

// A bare line is minisign, as every setting, roster and flag already holds it,
// and its id is the one minisign prints.
func TestABareKeyLineIsMinisign(t *testing.T) {
	key, err := domain.ParsePublicKey("  " + releaseKey + "\n")
	require.NoError(t, err)
	assert.Equal(t, domain.SuiteMinisign, key.Suite)
	assert.Len(t, key.Bytes, 42)
	assert.Equal(t, releaseKeyID, key.ID())
	assert.Equal(t, domain.MinisignKeyID(releaseKey), key.ID(), "the two ids of one key disagree")
	assert.Equal(t, releaseKey, key.String(), "a minisign key is written bare, as a 0.23 manager reads it")

	prefixed, err := domain.ParsePublicKey("minisign-ed25519:" + releaseKey)
	require.NoError(t, err)
	assert.Equal(t, key, prefixed)
	assert.Equal(t, releaseKey, prefixed.String())
	assert.Equal(t, releaseKeyID, domain.MinisignKeyID("minisign-ed25519:"+releaseKey))
}

func TestTypedMLDSAKeysParseAtTheirExactLength(t *testing.T) {
	for _, c := range []struct {
		suite domain.SignatureSuite
		size  int
	}{{domain.SuiteMLDSA65, 1952}, {domain.SuiteMLDSA87, 2592}} {
		text := typed(c.suite, keyBytes(c.size, 7))
		key, err := domain.ParsePublicKey(text)
		require.NoError(t, err, c.suite)
		assert.Equal(t, c.suite, key.Suite)
		assert.Len(t, key.Bytes, c.size)
		assert.Equal(t, text, key.String())
		assert.Empty(t, domain.MinisignKeyID(text), "an ML-DSA key has no minisign id")

		_, err = domain.ParsePublicKey(typed(c.suite, keyBytes(c.size-1, 7)))
		require.Error(t, err, "a key one byte short")
		assert.Contains(t, domain.AsError(err).Message, fmt.Sprint(c.size))
	}
}

func TestAKeyThatIsNotOneIsRefusedAndNeverGuessed(t *testing.T) {
	for name, text := range map[string]string{
		"empty":            "",
		"unknown suite":    typed("ed448", keyBytes(57, 1)),
		"no provider yet":  typed(domain.SuiteSLHDSA, keyBytes(64, 1)),
		"two lines":        releaseKey + "\n" + releaseKey,
		"a space inside":   "mldsa65: " + base64.StdEncoding.EncodeToString(keyBytes(1952, 1)),
		"bad base64":       "mldsa65:not*base64",
		"bare, wrong size": base64.StdEncoding.EncodeToString(keyBytes(41, 1)),
		"the whole file":   "untrusted comment: minisign public key\n" + releaseKey,
		"upper-case suite": typed("MLDSA65", keyBytes(1952, 1)),
	} {
		_, err := domain.ParsePublicKey(text)
		assert.Error(t, err, name)
	}

	_, err := domain.ParsePublicKey(typed(domain.SuiteSLHDSA, keyBytes(64, 1)))
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "no verifier")
}

// minisign 2 makes SLH-DSA keys by default, as long as its Ed25519 ones, and
// morzer has no reviewed provider for them (RFC 0078 decisions 3 and 7).
func TestAMinisignSLHDSAKeyIsRefusedAndSaysWhichToMake(t *testing.T) {
	// The key minisign 2.0.0 is signed with, from its release notes.
	const key = "U0ydTozIP3s57PgrY/1q9ZDA1h28+6Yg2Omth5KCXI18cSA/YcLZe3ks"
	for _, text := range []string{key, string(domain.SuiteMinisign) + ":" + key} {
		_, err := domain.ParsePublicKey(text)
		require.Error(t, err, text)
		assert.Contains(t, domain.AsError(err).Message, "no verifier")
		assert.Contains(t, domain.AsError(err).Hint, "minisign -G -E")
	}
}

// ID is SHA-256(suite || 0x00 || bytes), the first 16 hex digits. The value is
// `printf 'mldsa65\0' ; head -c 1952 /dev/zero | tr '\0' '\7'` through
// sha256sum, so the separator byte is part of what is pinned.
func TestAnMLDSAKeyIDIsItsSuiteAndBytesHashed(t *testing.T) {
	key, err := domain.ParsePublicKey(typed(domain.SuiteMLDSA65, keyBytes(1952, 7)))
	require.NoError(t, err)
	assert.Equal(t, "faada7f4f7dec83d", key.ID())

	other, err := domain.ParsePublicKey(typed(domain.SuiteMLDSA87, keyBytes(2592, 7)))
	require.NoError(t, err)
	assert.NotEqual(t, key.ID(), other.ID())
	assert.Regexp(t, `^[0-9a-f]{16}$`, other.ID())
}

// A fingerprint is the whole digest the ID is cut from, so one key's two
// values cannot disagree, and the 64 digits are what an operator compares
// out of band (RFC 0078 decision 12; .telltale/specs/0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations/logs/rfc-0078.md, P2).
func TestAKeyFingerprintIsTheWholeDigestItsIDIsCutFrom(t *testing.T) {
	key, err := domain.ParsePublicKey(typed(domain.SuiteMLDSA65, keyBytes(1952, 7)))
	require.NoError(t, err)
	assert.Equal(t, "faada7f4f7dec83d4700087d0ad9be1b6735f436266feb38ee3efd5f09316102", key.Fingerprint())
	assert.True(t, strings.HasPrefix(key.Fingerprint(), key.ID()))
}

func sigFile(t *testing.T, purpose string, entries ...string) []byte {
	t.Helper()
	return fmt.Appendf(nil, `{"format":"morzer.signatures/v1","purpose":%q,"signatures":[%s]}`,
		purpose, strings.Join(entries, ","))
}

func entry(suite domain.SignatureSuite, keyID string, n int) string {
	return fmt.Sprintf(`{"suite":%q,"key_id":%q,"signature":%q}`,
		suite, keyID, base64.StdEncoding.EncodeToString(keyBytes(n, 3)))
}

func TestASignatureFileIsReadStrictly(t *testing.T) {
	good := entry(domain.SuiteMLDSA65, "0123456789abcdef", 3309)
	entries, err := domain.ParseSignatureFile("PQSUMS.sigs", sigFile(t, "release", good,
		entry(domain.SuiteMLDSA87, "fedcba9876543210", 4627),
		entry(domain.SuiteSLHDSA, "00112233445566ff", 29792)), domain.PurposeRelease)
	require.NoError(t, err)
	require.Len(t, entries, 3)
	assert.Equal(t, domain.SignatureEntry{Suite: domain.SuiteMLDSA65, KeyID: "0123456789abcdef",
		Bytes: keyBytes(3309, 3)}, entries[0])
	assert.Equal(t, domain.SuiteSLHDSA, entries[2].Suite, "a suite named in §5.1 without a verifier is kept, to be reported")

	five := []string{good,
		entry(domain.SuiteMLDSA65, "1123456789abcdef", 3309), entry(domain.SuiteMLDSA65, "2123456789abcdef", 3309),
		entry(domain.SuiteMLDSA65, "3123456789abcdef", 3309), entry(domain.SuiteMLDSA65, "4123456789abcdef", 3309)}
	for name, c := range map[string]struct {
		raw  []byte
		says string
	}{
		"five entries":  {sigFile(t, "release", five...), "at most 4"},
		"none":          {sigFile(t, "release"), "no signatures"},
		"unknown suite": {sigFile(t, "release", entry("ed448", "0123456789abcdef", 114)), "ed448"},
		// An unknown suite has no length to hold its signature to, so an
		// empty one is refused by the suite, not by a length of zero.
		"unknown suite, empty": {sigFile(t, "release", entry("ed448", "0123456789abcdef", 0)), "does not know"},
		"minisign entry":       {sigFile(t, "release", entry(domain.SuiteMinisign, "0123456789abcdef", 64)), "minisign"},
		"mldsa65 short":        {sigFile(t, "release", entry(domain.SuiteMLDSA65, "0123456789abcdef", 3308)), "3309"},
		"mldsa87 long":         {sigFile(t, "release", entry(domain.SuiteMLDSA87, "0123456789abcdef", 4628)), "4627"},
		"slhdsa short":         {sigFile(t, "release", entry(domain.SuiteSLHDSA, "0123456789abcdef", 29791)), "29792"},
		"duplicate key":        {sigFile(t, "release", good, good), "more than once"},
		"other purpose":        {sigFile(t, "manager", good), `"manager"`},
		"key id upper":         {sigFile(t, "release", entry(domain.SuiteMLDSA65, "0123456789ABCDEF", 3309)), "key_id"},
		"key id short":         {sigFile(t, "release", entry(domain.SuiteMLDSA65, "0123", 3309)), "key_id"},
		"wrong format":         {[]byte(`{"format":"morzer.signatures/v2","purpose":"release","signatures":[` + good + `]}`), "v2"},
		"unknown field":        {[]byte(`{"format":"morzer.signatures/v1","purpose":"release","extra":1,"signatures":[` + good + `]}`), "extra"},
		"entry field":          {sigFile(t, "release", `{"suite":"mldsa65","key_id":"0123456789abcdef","signature":"AAAA","at":1}`), "at"},
		"bad base64":           {sigFile(t, "release", `{"suite":"mldsa65","key_id":"0123456789abcdef","signature":"*"}`), "base64"},
		"trailing data":        {append(sigFile(t, "release", good), []byte(` {}`)...), "after"},
		"not json":             {[]byte("untrusted comment: minisign"), "PQSUMS.sigs"},
		"past the bound":       {append(sigFile(t, "release", good), bytes.Repeat([]byte(" "), 64<<10)...), "65536"},
	} {
		_, err := domain.ParseSignatureFile("PQSUMS.sigs", c.raw, domain.PurposeRelease)
		if assert.Error(t, err, name) {
			assert.Contains(t, domain.AsError(err).Message, c.says, name)
			assert.Contains(t, domain.AsError(err).Message, "PQSUMS.sigs", name)
		}
	}
}

// The writer's file is the one the reader reads, and what the reader would
// refuse is refused before it is written (RFC 0078 decision 29).
func TestASignatureFileWrittenIsTheOneRead(t *testing.T) {
	set := []domain.SignatureEntry{
		{Suite: domain.SuiteMLDSA65, KeyID: "0123456789abcdef", Bytes: keyBytes(3309, 1)},
		{Suite: domain.SuiteMLDSA87, KeyID: "fedcba9876543210", Bytes: keyBytes(4627, 2)},
	}
	raw, err := domain.FormatSignatureFile("index.json.sigs", domain.PurposeChannelIndex, set)
	require.NoError(t, err)
	read, err := domain.ParseSignatureFile("index.json.sigs", raw, domain.PurposeChannelIndex)
	require.NoError(t, err)
	assert.Equal(t, set, read)
	_, err = domain.ParseSignatureFile("index.json.sigs", raw, domain.PurposeRelease)
	assert.Error(t, err, "written for one purpose, read as another")

	one := set[0]
	other := func(id string) domain.SignatureEntry { e := one; e.KeyID = id; return e }
	slh := domain.SignatureEntry{Suite: domain.SuiteSLHDSA, KeyID: "00112233445566ff", Bytes: keyBytes(29792, 4)}
	slh2 := slh
	slh2.KeyID = "10112233445566ff"
	for name, c := range map[string]struct {
		entries []domain.SignatureEntry
		says    string
	}{
		"none":           {nil, "no signatures"},
		"five":           {[]domain.SignatureEntry{one, other("1123456789abcdef"), other("2123456789abcdef"), other("3123456789abcdef"), other("4123456789abcdef")}, "at most 4"},
		"minisign":       {[]domain.SignatureEntry{{Suite: domain.SuiteMinisign, KeyID: "0123456789abcdef", Bytes: keyBytes(64, 1)}}, "minisign"},
		"short":          {[]domain.SignatureEntry{{Suite: domain.SuiteMLDSA65, KeyID: "0123456789abcdef", Bytes: keyBytes(3308, 1)}}, "3309"},
		"twice":          {[]domain.SignatureEntry{one, one}, "more than once"},
		"key id upper":   {[]domain.SignatureEntry{other("0123456789ABCDEF")}, "key_id"},
		"past the bound": {[]domain.SignatureEntry{slh, slh2}, "65536"},
	} {
		raw, err := domain.FormatSignatureFile("index.json.sigs", domain.PurposeChannelIndex, c.entries)
		assert.Nil(t, raw, name)
		if assert.Error(t, err, name) {
			assert.Contains(t, err.Error(), c.says, name)
			assert.Contains(t, domain.AsError(err).Message, "index.json.sigs", name)
		}
	}
}

// What a signature set means in P1 (decision D2), one case per outcome.
func TestASignatureSetIsJudgedPerSuite(t *testing.T) {
	trusted, err := domain.ParsePublicKey(typed(domain.SuiteMLDSA65, keyBytes(1952, 7)))
	require.NoError(t, err)
	other, err := domain.ParsePublicKey(typed(domain.SuiteMLDSA65, keyBytes(1952, 9)))
	require.NoError(t, err)
	byTrusted := domain.SignatureEntry{Suite: domain.SuiteMLDSA65, KeyID: trusted.ID(), Bytes: keyBytes(3309, 1)}
	byOther := domain.SignatureEntry{Suite: domain.SuiteMLDSA65, KeyID: other.ID(), Bytes: keyBytes(3309, 1)}
	slh := domain.SignatureEntry{Suite: domain.SuiteSLHDSA, KeyID: "00112233445566ff", Bytes: keyBytes(29792, 1)}
	keys := []domain.PublicKey{trusted}
	judge := func(entries []domain.SignatureEntry, trusted []domain.PublicKey, results []domain.KeyResult, required bool) ([]domain.SuiteCoverage, error) {
		return domain.JudgeSignatureSet("PQSUMS.sigs", domain.PurposeRelease, entries, trusted, results, required)
	}

	t.Run("absent changes nothing", func(t *testing.T) {
		cov, err := judge(nil, keys, nil, false)
		require.NoError(t, err)
		assert.Equal(t, []domain.SuiteCoverage{{Suite: domain.SuiteMLDSA65, Result: domain.CoverageAbsent}}, cov)

		cov, err = judge(nil, nil, nil, false)
		require.NoError(t, err)
		assert.Equal(t, []domain.SuiteCoverage{{Suite: domain.SuiteMLDSA65, Result: domain.CoverageAbsent}}, cov,
			"the purpose's own suite is reported even with nothing trusted")
	})

	t.Run("no trusted key of the suite is unverified", func(t *testing.T) {
		cov, err := judge([]domain.SignatureEntry{byOther, slh}, nil, nil, false)
		require.NoError(t, err)
		assert.Equal(t, []domain.SuiteCoverage{
			{Suite: domain.SuiteMLDSA65, Result: domain.CoverageUnverified},
			{Suite: domain.SuiteSLHDSA, Result: domain.CoverageUnavailable},
		}, cov)
	})

	t.Run("a trusted entry that verifies", func(t *testing.T) {
		cov, err := judge([]domain.SignatureEntry{byOther, byTrusted}, keys,
			[]domain.KeyResult{{Key: trusted, Verified: true}}, true)
		require.NoError(t, err)
		assert.Equal(t, []domain.SuiteCoverage{
			{Suite: domain.SuiteMLDSA65, Result: domain.CoverageVerified, KeyID: trusted.ID()},
		}, cov)
	})

	t.Run("a trusted entry that fails is refused", func(t *testing.T) {
		_, err := judge([]domain.SignatureEntry{byTrusted}, keys,
			[]domain.KeyResult{{Key: trusted, Verified: false}}, false)
		require.Error(t, err)
		assert.Contains(t, domain.AsError(err).Message, "does not verify against any trusted mldsa65 key")
		assert.Contains(t, domain.AsError(err).Message, "PQSUMS.sigs")
	})

	t.Run("entries only by untrusted keys while one is trusted are refused", func(t *testing.T) {
		_, err := judge([]domain.SignatureEntry{byOther}, keys,
			[]domain.KeyResult{{Key: trusted, Verified: false}}, false)
		require.Error(t, err)
		assert.Contains(t, domain.AsError(err).Message, "does not verify against any trusted mldsa65 key")
	})

	t.Run("required and absent is refused, naming the file", func(t *testing.T) {
		_, err := judge(nil, keys, nil, true)
		require.Error(t, err)
		assert.Contains(t, domain.AsError(err).Message, "PQSUMS.sigs")
		assert.Contains(t, domain.AsError(err).Message, "mldsa65")
	})

	t.Run("required and present with none of the suite is refused, naming the suite", func(t *testing.T) {
		k87, err := domain.ParsePublicKey(typed(domain.SuiteMLDSA87, keyBytes(2592, 7)))
		require.NoError(t, err)
		_, err = judge([]domain.SignatureEntry{byTrusted}, []domain.PublicKey{k87}, nil, true)
		require.Error(t, err)
		assert.Contains(t, domain.AsError(err).Message, "carries no mldsa87 signature")
	})

	t.Run("a result for a key of another suite verifies nothing here", func(t *testing.T) {
		k87, err := domain.ParsePublicKey(typed(domain.SuiteMLDSA87, keyBytes(2592, 7)))
		require.NoError(t, err)
		_, err = judge([]domain.SignatureEntry{byTrusted}, []domain.PublicKey{trusted, k87},
			[]domain.KeyResult{{Key: k87, Verified: true}}, false)
		require.Error(t, err)
	})
}

func TestTheManagerPurposeReportsItsOwnSuite(t *testing.T) {
	cov, err := domain.JudgeSignatureSet("SHA256SUMS.sigs", domain.PurposeManager, nil, nil, nil, false)
	require.NoError(t, err)
	assert.Equal(t, []domain.SuiteCoverage{{Suite: domain.SuiteMLDSA87, Result: domain.CoverageAbsent}}, cov)
	assert.Equal(t, "morzer-manager", domain.PurposeManager.Context())
	assert.Equal(t, "morzer-channel-index", domain.PurposeChannelIndex.Context())
}

func TestCoverageReadsAsOneLine(t *testing.T) {
	assert.Equal(t, "minisign ✓, mldsa65 ✓", domain.CoverageLine([]domain.SuiteCoverage{
		{Suite: domain.SuiteMinisign, Result: domain.CoverageVerified, KeyID: releaseKeyID},
		{Suite: domain.SuiteMLDSA65, Result: domain.CoverageVerified, KeyID: "faada7f4f7dec83d"},
	}))
	assert.Equal(t, "minisign ✓, mldsa65 absent, slhdsa-sha2-256s unavailable", domain.CoverageLine([]domain.SuiteCoverage{
		{Suite: domain.SuiteMinisign, Result: domain.CoverageVerified},
		{Suite: domain.SuiteMLDSA65, Result: domain.CoverageAbsent},
		{Suite: domain.SuiteSLHDSA, Result: domain.CoverageUnavailable},
	}))
}

// require_signature, and what needs it, means a minisign signature until P4
// (RFC 0078 D3): an installation trusting only an ML-DSA key could satisfy
// none of them, so it is refused where it is written.
func TestARequiredSignatureNeedsAMinisignKey(t *testing.T) {
	mldsa := typed(domain.SuiteMLDSA65, keyBytes(1952, 7))
	inst := func(keys ...string) domain.Installation {
		i := domain.Installation{
			SchemaVersion: domain.InstallationSchemaVersion, ID: "inst_01", Product: "demo",
			Policy: domain.DefaultPolicy(),
		}
		i.Policy.RequireSignature, i.Policy.SigningKeys = true, keys
		i.Update.Channel, i.Update.Check, i.Update.AutoApply = "oci://registry.example/demo/bundle:stable", true, true
		i.Sync.AllowRelease = domain.AllowReleaseGated
		return i
	}
	require.NoError(t, inst(releaseKey, mldsa).Validate())
	require.NoError(t, inst("minisign-ed25519:"+releaseKey).Validate())

	err := inst(mldsa).Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "policy.require_signature")
	assert.Contains(t, err.Error(), "minisign")
	assert.Contains(t, err.Error(), "sync.allow_release")
}

// A set is judged against the signing record's keys of every suite but
// minisign's, current and retired; one the manager cannot parse is an error,
// never left out (RFC 0078 decision 24).
func TestTheSigningRecordsSetKeys(t *testing.T) {
	pq := "mldsa65:" + base64.StdEncoding.EncodeToString(make([]byte, domain.MLDSA65PublicKeySize))

	keys, err := domain.Signing{
		PublicKey:    releaseKey,
		PreviousKeys: []domain.RetiredKey{{Key: "minisign-ed25519:" + releaseKey}, {Key: pq}},
	}.SetKeys()
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.Equal(t, domain.SuiteMLDSA65, keys[0].Suite)

	_, err = domain.Signing{PreviousKeys: []domain.RetiredKey{{Key: "mldsa65:AAAA"}}}.SetKeys()
	assert.Error(t, err)
}

// A signature file is written as compact JSON, one line and a newline (#726).
func TestASignatureFileIsCompact(t *testing.T) {
	raw, err := domain.FormatSignatureFile("index.json.sigs", domain.PurposeChannelIndex,
		[]domain.SignatureEntry{{Suite: domain.SuiteMLDSA65, KeyID: "0123456789abcdef", Bytes: keyBytes(3309, 1)}})
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(raw), "\n"), "the signature file is indented")
}
