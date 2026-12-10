package suite

import (
	"context"
	"crypto/mldsa"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	mldsaverify "github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// The fleet's post-quantum readers (RFC 0078 P3): a roster of schema 2 binds a
// key per suite, and the set beside a row and beside its facts is judged
// against the entry's keys, never the row's. An entry naming a key of a suite
// says the machine signs with it, so a row without that signature is refused.

// pqRoster is a schema 2 roster binding inst's minisign key and pq.
func pqRoster(inst domain.Installation, pq string) domain.FleetRoster {
	return domain.FleetRoster{Schema: 2, Installations: []domain.FleetRosterEntry{{
		Product: inst.Product, ID: inst.ID, Keys: []string{inst.Signing.PublicKey, pq},
	}}}
}

// plantAt writes body at key on the directory target.
func plantAt(t *testing.T, offsite, key string, body []byte) {
	t.Helper()
	path := filepath.Join(offsite, filepath.FromSlash(key))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, body, 0o600))
}

// pqSet is a signature file by sk over data for purpose.
func pqSet(t *testing.T, sk *mldsa.PrivateKey, data []byte, purpose domain.SignaturePurpose) []byte {
	t.Helper()
	return sigsFile(string(purpose), pqEntry(t, sk, data, purpose.Context()))
}

func TestARowsSignatureSetIsJudgedAgainstTheRoster(t *testing.T) {
	ctx := context.Background()
	h := fleetHarness(t)
	h.Deps.Checker = mldsaverify.NewChecker(signer.NewChecker())
	inst, offsite := h.withFleetTarget(t)
	_, err := ops.FleetPublish(ctx, h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	inst, err = h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	rowKey, err := domain.FleetKey(inst.Product, inst.ID)
	require.NoError(t, err)
	_, body := publishedRow(t, offsite, inst)

	sk, pq := pqKeypair(t, 1)
	other, _ := pqKeypair(t, 2)
	list := func(roster domain.FleetRoster) ops.FleetRowStatus {
		t.Helper()
		report, err := ops.FleetList(ctx, h.Deps, ops.FleetListOptions{Roster: roster})
		require.NoError(t, err)
		return rowAt(t, report, inst.ID)
	}

	// The entry names the machine's ML-DSA key, and the row carries no
	// signature by it: refused, the payload not shown.
	row := list(pqRoster(inst, pq))
	assert.Equal(t, ops.FleetMissingSignature, row.Signature)
	assert.Contains(t, row.Problem, "names a mldsa65 key")
	assert.Nil(t, row.Row)

	plant := func(set []byte) { plantAt(t, offsite, rowKey+ports.SignaturesExt, set) }

	plant(pqSet(t, sk, body, domain.PurposeFleet))
	row = list(pqRoster(inst, pq))
	assert.Empty(t, row.Problem)
	assert.Equal(t, ops.FleetVerified, row.Signature)
	assert.Equal(t, coverageWith(domain.CoverageVerified), coverageOf(row.Signatures))
	require.NotNil(t, row.Row)

	for name, set := range map[string][]byte{
		"by a key the roster does not name": pqSet(t, other, body, domain.PurposeFleet),
		"made for the facts":                sigsFile("fleet", pqEntry(t, sk, body, domain.PurposeFacts.Context())),
		"over other bytes":                  pqSet(t, sk, append(append([]byte(nil), body...), ' '), domain.PurposeFleet),
		"not a signature file":              notASignatureFile,
	} {
		t.Run(name, func(t *testing.T) {
			plant(set)
			row := list(pqRoster(inst, pq))
			assert.Equal(t, ops.FleetUnverifiable, row.Signature)
			assert.NotEmpty(t, row.Problem)
			assert.Nil(t, row.Row, "a row whose set is refused was shown")
		})
	}

	// An entry with no key of the set's suite trusts none to check it: the
	// set is noted unverified and the row stands on minisign, as P1 did.
	plant(pqSet(t, other, body, domain.PurposeFleet))
	row = list(rosterFor(inst))
	assert.Empty(t, row.Problem)
	assert.Equal(t, ops.FleetVerified, row.Signature)
	assert.Equal(t, coverageWith(domain.CoverageUnverified), coverageOf(row.Signatures))

	// Malformed beside a row the roster's key checked is refused (decision
	// 24); beside a row nothing anchors it is only noted.
	plant(notASignatureFile)
	row = list(rosterFor(inst))
	assert.Equal(t, ops.FleetUnverifiable, row.Signature)
	report, err := ops.FleetList(ctx, h.Deps, ops.FleetListOptions{})
	require.NoError(t, err)
	row = rowAt(t, report, inst.ID)
	assert.Equal(t, ops.FleetSigned, row.Signature)
	assert.Empty(t, row.Problem)

	// A row the minisign key does not verify is refused for that, whatever
	// the set says.
	plant(pqSet(t, sk, body, domain.PurposeFleet))
	plantAt(t, offsite, rowKey+".minisig", []byte("not a signature"))
	row = list(pqRoster(inst, pq))
	assert.Equal(t, ops.FleetUnverifiable, row.Signature)
	assert.Contains(t, row.Problem, "no key the roster names")
}

// A row of schema 9, as a machine signing with both keys writes it from 0.26,
// is read here, `signing_keys` and all (RFC 0076 decision 2).
func TestARowOfSchema9IsListed(t *testing.T) {
	ctx := context.Background()
	h := fleetHarness(t)
	inst, offsite := h.withFleetTarget(t)
	_, err := ops.FleetPublish(ctx, h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	inst, err = h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	rowKey, err := domain.FleetKey(inst.Product, inst.ID)
	require.NoError(t, err)

	_, body := publishedRow(t, offsite, inst)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(body, &fields))
	_, pq := pqKeypair(t, 1)
	fields["schema"] = 9
	fields["signing_keys"] = []string{inst.Signing.PublicKey, pq}
	body, err = json.Marshal(fields)
	require.NoError(t, err)
	sig, err := h.Deps.Signer.Sign(ctx, body, fmt.Sprintf("morzer fleet %s %s", inst.Product, inst.ID))
	require.NoError(t, err)
	plantAt(t, offsite, rowKey, body)
	plantAt(t, offsite, rowKey+".minisig", sig.Encoded)

	report, err := ops.FleetList(ctx, h.Deps, ops.FleetListOptions{Roster: rosterFor(inst)})
	require.NoError(t, err)
	row := rowAt(t, report, inst.ID)
	require.Empty(t, row.Problem)
	require.NotNil(t, row.Row)
	assert.Equal(t, 9, row.Row.Schema)
	assert.Equal(t, []string{inst.Signing.PublicKey, pq}, row.Row.SigningKeys)
}

// Facts carry no installation of their own; under ML-DSA the verified row
// binds them by digest, and their set is judged for purpose facts against the
// roster's key (RFC 0078 decision 19, D2).
func TestFactsUnderAPostQuantumKeyAreJudgedAgainstTheRoster(t *testing.T) {
	f := newFactsRig(t)
	f.h.Deps.Checker = mldsaverify.NewChecker(signer.NewChecker())
	f.publishRow(t)
	sk, pq := pqKeypair(t, 1)
	f.roster = pqRoster(f.inst, pq)

	rowKey, err := domain.FleetKey(f.inst.Product, f.inst.ID)
	require.NoError(t, err)
	docKey, _, err := domain.FactsKeys(f.inst.Product, f.inst.ID)
	require.NoError(t, err)
	_, row := publishedRow(t, f.offsite, f.inst)
	sealed, err := os.ReadFile(filepath.Join(f.offsite, filepath.FromSlash(docKey)))
	require.NoError(t, err)

	// The row itself carries no ML-DSA signature, so nothing it names is
	// believed.
	_, err = f.facts(t)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "names a mldsa65 key")

	plantAt(t, f.offsite, rowKey+ports.SignaturesExt, pqSet(t, sk, row, domain.PurposeFleet))
	_, err = f.facts(t)
	require.Error(t, err, "facts with no ML-DSA signature were read")
	assert.Contains(t, err.Error(), "names a mldsa65 key")

	plantAt(t, f.offsite, docKey+ports.SignaturesExt, pqSet(t, sk, sealed, domain.PurposeFleet))
	_, err = f.facts(t)
	require.Error(t, err, "facts signed for the fleet row's purpose were read")

	plantAt(t, f.offsite, docKey+ports.SignaturesExt, pqSet(t, sk, sealed, domain.PurposeFacts))
	report, err := f.facts(t)
	require.NoError(t, err)
	assert.Equal(t, relayFacts, report.Facts)
}

// A roster of schema 2 is read from YAML, `keys` and all, and one stating a
// schema this manager does not know is refused by its version.
func TestARosterOfSchema2IsReadFromYAML(t *testing.T) {
	_, pq := pqKeypair(t, 1)
	roster, err := ops.ParseFleetRoster("schema: 2\ninstallations:\n  - product: demo\n    id: inst_01A\n" +
		"    keys:\n      - " + fixtureKey + "\n      - " + pq + "\n")
	require.NoError(t, err)
	entry := roster.Installations[0]
	assert.Equal(t, fixtureKey, entry.MinisignKey())
	require.Len(t, entry.PostQuantumKeys(), 1)
	assert.Equal(t, pq, entry.PostQuantumKeys()[0].String())

	_, err = ops.ParseFleetRoster("schema: 3\ninstallations:\n  - product: demo\n    id: inst_01A\n")
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "newer manager")
}
