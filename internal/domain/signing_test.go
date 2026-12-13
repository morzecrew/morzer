package domain_test

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

func at(s string) domain.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return domain.NewTime(t)
}

// A rebuilt machine is a different signer, and the whole value of recording the
// predecessor is that a verifier can tell "signed by a predecessor of this
// installation" from "unknown signer". These pin the transform that makes that
// possible.

func TestARebuiltMachineRecordsItsPredecessorAndClaimsNoKey(t *testing.T) {
	before := domain.Installation{
		ID:      "inst-1",
		Signing: domain.Signing{PublicKey: "RWQoriginal"},
	}

	after := before.SucceedSigning(at("2026-08-13T09:14:00Z"), domain.RetiredByRebuild)

	require.Len(t, after.Signing.PreviousKeys, 1)
	assert.Equal(t, "RWQoriginal", after.Signing.PreviousKeys[0].Key)
	assert.Equal(t, domain.RetiredByRebuild, after.Signing.PreviousKeys[0].Reason)
	assert.Equal(t, at("2026-08-13T09:14:00Z"), after.Signing.PreviousKeys[0].RetiredAt)

	// The load-bearing half. Leaving the predecessor's key here would
	// produce a machine claiming to sign with a key it does not hold --
	// which is exactly the disagreement doctor refuses, manufactured by the
	// import path itself.
	assert.Empty(t, after.Signing.PublicKey,
		"the imported installation still claims the dead machine's key")
}

func TestSuccessionKeepsTheWholeChainNewestFirst(t *testing.T) {
	before := domain.Installation{
		Signing: domain.Signing{
			PublicKey: "RWQsecond",
			PreviousKeys: []domain.RetiredKey{
				{Key: "RWQfirst", Reason: domain.RetiredByRebuild},
			},
		},
	}

	after := before.SucceedSigning(at("2026-08-13T09:14:00Z"), domain.RetiredByRebuild)

	require.Len(t, after.Signing.PreviousKeys, 2)
	assert.Equal(t, "RWQsecond", after.Signing.PreviousKeys[0].Key, "newest first")
	assert.Equal(t, "RWQfirst", after.Signing.PreviousKeys[1].Key)
}

// A machine rebuilt from an export that never signed has no key to retire. The
// case matters because it is the normal one for every installation created
// before schema 6, and an empty predecessor entry would be a row a verifier has
// to skip and an operator has to interpret.
func TestSuccessionFromAMachineThatNeverSignedRecordsNothing(t *testing.T) {
	before := domain.Installation{Signing: domain.Signing{}}

	after := before.SucceedSigning(at("2026-08-13T09:14:00Z"), domain.RetiredByRebuild)

	assert.Empty(t, after.Signing.PreviousKeys)
	assert.False(t, after.Signing.HasKey())
}

// And it must not drop a chain it inherited. A machine rebuilt twice, whose
// middle incarnation never signed, still has predecessors worth keeping -- and
// the early return in SucceedSigning is exactly where that would be lost.
func TestSuccessionThroughAMachineThatNeverSignedKeepsTheOlderChain(t *testing.T) {
	before := domain.Installation{
		Signing: domain.Signing{
			PreviousKeys: []domain.RetiredKey{{Key: "RWQancestor"}},
		},
	}

	after := before.SucceedSigning(at("2026-08-13T09:14:00Z"), domain.RetiredByRebuild)

	require.Len(t, after.Signing.PreviousKeys, 1)
	assert.Equal(t, "RWQancestor", after.Signing.PreviousKeys[0].Key)
}

// The no-key path detaches too.
//
// This test exists because a sabotage found the gap: deleting the defensive
// copy from that branch left every other test in this file passing. The
// with-key path builds a fresh slice on its way to prepending, so it detaches
// as a side effect of doing its job -- the early return has nothing else going
// on, and is the only place the aliasing can actually happen.
func TestSuccessionDetachesTheChainEvenWhenThereIsNoKeyToRetire(t *testing.T) {
	before := domain.Installation{
		Signing: domain.Signing{
			PreviousKeys: []domain.RetiredKey{{Key: "RWQancestor"}},
		},
	}

	after := before.SucceedSigning(at("2026-08-13T09:14:00Z"), domain.RetiredByRebuild)
	require.Len(t, after.Signing.PreviousKeys, 1)
	after.Signing.PreviousKeys[0].Key = "mutated"

	assert.Equal(t, "RWQancestor", before.Signing.PreviousKeys[0].Key,
		"the returned chain shares its array with the installation it came from")
}

// The transform is value-to-value, and a shared backing array is that promise
// being false in the one case nobody looks at.
func TestSuccessionDoesNotMutateTheInstallationItWasGiven(t *testing.T) {
	before := domain.Installation{
		Signing: domain.Signing{
			PublicKey:    "RWQcurrent",
			PreviousKeys: []domain.RetiredKey{{Key: "RWQold"}},
		},
	}

	after := before.SucceedSigning(at("2026-08-13T09:14:00Z"), domain.RetiredByRotation)
	after.Signing.PreviousKeys[0].Key = "mutated"

	assert.Equal(t, "RWQcurrent", before.Signing.PublicKey)
	require.Len(t, before.Signing.PreviousKeys, 1)
	assert.Equal(t, "RWQold", before.Signing.PreviousKeys[0].Key,
		"mutating the result reached into the input")
}

// retired_at is history for an operator, not a check a verifier may enforce
// (RFC 0028 decision 11). Nothing in the domain may grow a comparison against
// it: the date would come from the artifact, and the artifact is what a forger
// writes.
//
// Written as a test so a later reader who assumes the timestamp is enforced
// finds out here rather than from an incident.
func TestARetiredKeyRecordsWhenAndNeverDecidesWhether(t *testing.T) {
	key := domain.RetiredKey{
		Key:       "RWQold",
		RetiredAt: at("2026-08-13T09:14:00Z"),
		Reason:    domain.RetiredByRotation,
	}

	// The type carries no predicate over its own timestamp, and adding one
	// is the change this test exists to make somebody justify.
	assert.Equal(t, domain.RetiredByRotation, key.Reason)
	assert.True(t, key.Reason.Valid())
	assert.False(t, domain.RetirementReason("expired").Valid())
}

// An installation whose signing block is empty is legitimate, not invalid: it
// is every machine that reached schema 6 by migration. Validation must not have
// learned to require a key.
func TestAnInstallationWithNoSigningKeyIsValid(t *testing.T) {
	inst := domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion,
		ID:            "inst-1",
		Product:       "demo",
	}
	require.NoError(t, inst.Validate())
}

// A recorded predecessor with no key names a signer nobody can check against.
func TestARecordedPredecessorNeedsItsKey(t *testing.T) {
	inst := domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion,
		ID:            "inst-1",
		Product:       "demo",
		Signing: domain.Signing{
			PreviousKeys: []domain.RetiredKey{{Reason: domain.RetiredByRebuild}},
		},
	}

	err := inst.Validate()
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "signing.previous_keys[0].key")
}

func TestAnUnknownRetirementReasonIsRefused(t *testing.T) {
	inst := domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion,
		ID:            "inst-1",
		Product:       "demo",
		Signing: domain.Signing{
			PreviousKeys: []domain.RetiredKey{{Key: "RWQold", Reason: "expired"}},
		},
	}

	err := inst.Validate()
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "signing.previous_keys[0].reason")
}

// testPQKey is an ML-DSA-65 public key line of the right size.
func testPQKey(fill byte) string {
	raw := make([]byte, domain.MLDSA65PublicKeySize)
	raw[0] = fill
	return "mldsa65:" + base64.StdEncoding.EncodeToString(raw)
}

// The ML-DSA key retires with the minisign key, after it and at the same time,
// and neither stays current (RFC 0078 decision 18).
func TestSuccessionRetiresBothKeysMinisignFirst(t *testing.T) {
	pq := testPQKey(1)
	before := domain.Installation{Signing: domain.Signing{
		PublicKey:    "RWQcurrent",
		PQKey:        pq,
		PreviousKeys: []domain.RetiredKey{{Key: "RWQolder", Reason: domain.RetiredByRebuild}},
	}}

	after := before.SucceedSigning(at("2026-12-11T09:00:00Z"), domain.RetiredByRotation)

	require.Len(t, after.Signing.PreviousKeys, 3)
	assert.Equal(t, "RWQcurrent", after.Signing.PreviousKeys[0].Key)
	assert.Equal(t, pq, after.Signing.PreviousKeys[1].Key)
	assert.Equal(t, "RWQolder", after.Signing.PreviousKeys[2].Key)
	for _, prev := range after.Signing.PreviousKeys[:2] {
		assert.Equal(t, domain.RetiredByRotation, prev.Reason)
		assert.Equal(t, at("2026-12-11T09:00:00Z"), prev.RetiredAt)
	}
	assert.Empty(t, after.Signing.PublicKey)
	assert.Empty(t, after.Signing.PQKey, "the successor claims the predecessor's ML-DSA key")
}

// A set is judged against the current ML-DSA key as well as the retired ones.
func TestTheSigningRecordsSetKeysIncludeTheCurrentMLDSAKey(t *testing.T) {
	keys, err := domain.Signing{
		PublicKey:    "RWQcurrent",
		PQKey:        testPQKey(1),
		PreviousKeys: []domain.RetiredKey{{Key: testPQKey(2)}},
	}.SetKeys()
	require.NoError(t, err)
	require.Len(t, keys, 2)
	assert.Equal(t, testPQKey(1), keys[0].String())
	assert.Equal(t, testPQKey(2), keys[1].String())
}

// pq_key holds the machine's ML-DSA key and nothing else.
func TestTheRecordedMLDSAKeyMustBeOne(t *testing.T) {
	inst := func(pq string) domain.Installation {
		return domain.Installation{
			SchemaVersion: domain.InstallationSchemaVersion,
			ID:            "inst-1",
			Product:       "demo",
			Signing:       domain.Signing{PQKey: pq},
		}
	}
	require.NoError(t, inst(testPQKey(1)).Validate())
	for name, pq := range map[string]string{
		"a minisign key": "RWQcurrent",
		"too short":      "mldsa65:AAAA",
		// Parsed alike, and compared as written: doctor and the
		// rotation would take it for another key than the one on disk.
		"space around it": " " + testPQKey(1) + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			err := inst(pq).Validate()
			require.Error(t, err)
			assert.Contains(t, domain.AsError(err).Message, "signing.pq_key")
		})
	}
}

// A v5 statement names the machine's key of each suite in signing_keys, keeps
// signing_key the minisign line, and names its predecessors of every suite,
// each typed or a bare minisign line (RFC 0078 decisions 49 and 57).
func TestAV5StatementNamesTheKeysOfEverySuite(t *testing.T) {
	const minisign = "RWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3"
	stmt := domain.Attest(domain.OperationRecord{ID: "op_1", Type: domain.OpTypeApply}, domain.AttestationInputs{
		Installation: domain.Installation{Signing: domain.Signing{
			PublicKey: minisign,
			PQKey:     testPQKey(1),
			PreviousKeys: []domain.RetiredKey{
				{Key: "RWQold", Reason: domain.RetiredByRotation},
				{Key: testPQKey(2), Reason: domain.RetiredByRotation},
			},
		}},
	})
	assert.Equal(t, domain.PredicateTypeV5, stmt.PredicateType)
	assert.Equal(t, minisign, stmt.Predicate.Installation.SigningKey)
	assert.Equal(t, []string{minisign, testPQKey(1)}, stmt.Predicate.Installation.SigningKeys)
	require.Len(t, stmt.Predicate.Installation.PreviousKeys, 2)
	assert.Equal(t, "RWQold", stmt.Predicate.Installation.PreviousKeys[0].Key)
	assert.Equal(t, testPQKey(2), stmt.Predicate.Installation.PreviousKeys[1].Key)

	// A machine before its first ML-DSA key names its minisign key alone.
	stmt = domain.Attest(domain.OperationRecord{ID: "op_2", Type: domain.OpTypeApply}, domain.AttestationInputs{
		Installation: domain.Installation{Signing: domain.Signing{PublicKey: minisign}},
	})
	assert.Equal(t, []string{minisign}, stmt.Predicate.Installation.SigningKeys)
}

// A key `init --repair` replaces is kept as retired, so what it signed still
// verifies as this installation's predecessor (the author's ruling of
// 2026-12-11; .telltale/logs/repair-retires-key.md). Both suites, minisign's first.
func TestARepairRetiresTheKeysItReplaces(t *testing.T) {
	before := domain.Signing{
		PublicKey:    "RWQlost",
		PQKey:        testPQKey(1),
		PreviousKeys: []domain.RetiredKey{{Key: "RWQolder", Reason: domain.RetiredByRotation}},
	}
	after := domain.Signing{
		PublicKey:    "RWQminted",
		PQKey:        testPQKey(2),
		PreviousKeys: before.PreviousKeys,
	}

	got := after.RetireReplaced(before, at("2026-12-11T20:00:00Z"))

	assert.Equal(t, "RWQminted", got.PublicKey)
	assert.Equal(t, testPQKey(2), got.PQKey)
	require.Len(t, got.PreviousKeys, 3)
	assert.Equal(t, "RWQlost", got.PreviousKeys[0].Key)
	assert.Equal(t, testPQKey(1), got.PreviousKeys[1].Key)
	assert.Equal(t, "RWQolder", got.PreviousKeys[2].Key)
	for _, prev := range got.PreviousKeys[:2] {
		assert.Equal(t, domain.RetiredByRepair, prev.Reason)
		assert.Equal(t, at("2026-12-11T20:00:00Z"), prev.RetiredAt)
	}
	assert.True(t, domain.RetiredByRepair.Valid())
	require.Len(t, before.PreviousKeys, 1, "the input was changed")

	inst := domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion,
		ID:            "inst-1",
		Product:       "demo",
		Signing:       got,
	}
	require.NoError(t, inst.Validate())
}

// A repair that records the keys already recorded, or a first key where none
// was, replaces nothing and retires nothing.
func TestARepairThatKeepsOrAddsAKeyRetiresNone(t *testing.T) {
	for name, before := range map[string]domain.Signing{
		"same keys": {PublicKey: "RWQsame", PQKey: testPQKey(1)},
		"none yet":  {},
	} {
		t.Run(name, func(t *testing.T) {
			after := domain.Signing{PublicKey: "RWQsame", PQKey: testPQKey(1)}
			got := after.RetireReplaced(before, at("2026-12-11T20:00:00Z"))
			assert.Empty(t, got.PreviousKeys)
		})
	}
}
