package suite

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// What attest verify, fleet list and support inspect report of a `.sigs`
// beside what they read (RFC 0078 §5.4, D5): minisign as they found it, and
// the purpose's post-quantum suite present or absent. No key of that suite can
// be trusted for these artifacts before P3, so a set is never read: these
// tests plant one that is not even a signature file, and nothing refuses it.

func coverageOf(cov []domain.SuiteCoverage) map[domain.SignatureSuite]domain.Coverage {
	out := map[domain.SignatureSuite]domain.Coverage{}
	for _, c := range cov {
		out[c.Suite] = c.Result
	}
	return out
}

func coverageWith(set domain.Coverage) map[domain.SignatureSuite]domain.Coverage {
	return map[domain.SignatureSuite]domain.Coverage{
		domain.SuiteMinisign: domain.CoverageVerified, domain.SuiteMLDSA65: set,
	}
}

var notASignatureFile = []byte("not a signature file")

func TestAttestVerifyReportsASignatureSetBesideAStatement(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	attested(t, h)
	files := statementsOnDisk(t, h)
	require.Len(t, files, 1)

	report, err := ops.AttestVerify(ctx, h.Deps, ops.VerifyOptions{})
	require.NoError(t, err)
	assert.Equal(t, coverageWith(domain.CoverageAbsent), coverageOf(report.Statements[0].Signatures))

	require.NoError(t, os.WriteFile(files[0]+ports.SignaturesExt, notASignatureFile, 0o600))
	report, err = ops.AttestVerify(ctx, h.Deps, ops.VerifyOptions{})
	require.NoError(t, err)
	require.Len(t, report.Statements, 1, "the set was read as a statement")
	assert.Equal(t, coverageWith(domain.CoverageUnverified), coverageOf(report.Statements[0].Signatures))
	assert.Empty(t, report.Statements[0].Unreadable)
	assert.Zero(t, report.Problems())

	// A signature that cannot be read is a problem, and the set beside it
	// is still reported.
	require.NoError(t, os.Remove(files[0]+".minisig"))
	require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "gone"), files[0]+".minisig"))
	report, err = ops.AttestVerify(ctx, h.Deps, ops.VerifyOptions{})
	require.NoError(t, err)
	require.Len(t, report.Statements, 1)
	assert.Contains(t, report.Statements[0].Unreadable, "link to nothing")
	assert.Equal(t, map[domain.SignatureSuite]domain.Coverage{
		domain.SuiteMinisign: domain.CoverageUnverified, domain.SuiteMLDSA65: domain.CoverageUnverified,
	}, coverageOf(report.Statements[0].Signatures))
}

// RFC 0078 row 20: `--path` reads whatever directory an auditor was handed.
func TestAttestVerifyReadsAStatementNoFurtherThanTheBound(t *testing.T) {
	h := verifyHarness(t)
	attested(t, h)
	files := statementsOnDisk(t, h)
	require.Len(t, files, 1)
	body, err := os.ReadFile(files[0])
	require.NoError(t, err)
	padded := append(body, bytes.Repeat([]byte(" "), ports.MaxObjectBytes)...)
	require.NoError(t, os.WriteFile(files[0], padded, 0o600))

	report, err := ops.AttestVerify(context.Background(), h.Deps, ops.VerifyOptions{})
	require.NoError(t, err)
	require.Len(t, report.Statements, 1)
	assert.Contains(t, report.Statements[0].Unreadable, "past the")
}

// A row's set is accounted for by its row, as its .minisig is; one with no
// row beside it is a finding; and the set beside a machine's facts is the
// facts', not a row. The set beside the row is well formed and by a key the
// schema 1 roster cannot name, so it is unverified: from P3 a malformed one
// beside a row the roster checked is refused (fleet_pq_test.go).
func TestFleetListReportsASignatureSetBesideARow(t *testing.T) {
	ctx := context.Background()
	h := fleetHarness(t)
	inst, offsite := h.withFleetTarget(t)
	_, err := ops.FleetPublish(ctx, h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)

	plant := func(key string) {
		path := filepath.Join(offsite, filepath.FromSlash(key))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, notASignatureFile, 0o600))
	}
	rowKey, err := domain.FleetKey(inst.Product, inst.ID)
	require.NoError(t, err)
	factsKey, _, err := domain.FactsKeys(inst.Product, inst.ID)
	require.NoError(t, err)
	orphanKey, err := domain.FleetKey(inst.Product+"x", inst.ID)
	require.NoError(t, err)

	report, err := ops.FleetList(ctx, h.Deps, ops.FleetListOptions{Roster: rosterFor(inst)})
	require.NoError(t, err)
	assert.Equal(t, coverageWith(domain.CoverageAbsent), coverageOf(rowAt(t, report, inst.ID).Signatures))

	sk, _ := pqKeypair(t, 1)
	_, body := publishedRow(t, offsite, inst)
	plantAt(t, offsite, rowKey+ports.SignaturesExt, pqSet(t, sk, body, domain.PurposeFleet))
	plant(factsKey + ports.SignaturesExt)
	plant(orphanKey + ports.SignaturesExt)
	report, err = ops.FleetList(ctx, h.Deps, ops.FleetListOptions{Roster: rosterFor(inst)})
	require.NoError(t, err)

	var orphan bool
	for _, row := range report.Rows {
		switch row.Key {
		case orphanKey + ports.SignaturesExt:
			orphan = true
			assert.Contains(t, row.Problem, "no row beside it")
		case rowKey:
			assert.Empty(t, row.Problem)
			assert.Equal(t, ops.FleetVerified, row.Signature)
			assert.Equal(t, coverageWith(domain.CoverageUnverified), coverageOf(row.Signatures))
		default:
			t.Errorf("%s was read as a row: %s", row.Key, row.Problem)
		}
	}
	assert.True(t, orphan, "a set with no row beside it was not reported")
	assert.Equal(t, 1, report.Problems())

	// A row the listing shows and the fetch cannot read still carries the
	// set the listing found beside it.
	h.Deps.Objects = getMissing{ObjectStore: h.Deps.Objects, suffix: "/status.json"}
	report, err = ops.FleetList(ctx, h.Deps, ops.FleetListOptions{Roster: rosterFor(inst)})
	require.NoError(t, err)
	row := rowAt(t, report, inst.ID)
	assert.NotEmpty(t, row.Problem)
	assert.Equal(t, domain.CoverageUnverified, coverageOf(row.Signatures)[domain.SuiteMLDSA65])
}

func TestSupportInspectReportsASignatureSetBesideAnArchive(t *testing.T) {
	ctx := context.Background()
	h := signingSupportHarness(t)
	written := bundleInto(t, h, t.TempDir())
	recordSigningKey(t, h, written.SigningKey)

	read, err := ops.SupportInspect(ctx, h.Deps, ops.SupportInspectOptions{Path: written.Path})
	require.NoError(t, err)
	assert.Equal(t, coverageWith(domain.CoverageAbsent), coverageOf(read.Signatures))

	require.NoError(t, os.WriteFile(written.Path+ports.SignaturesExt, notASignatureFile, 0o600))
	read, err = ops.SupportInspect(ctx, h.Deps, ops.SupportInspectOptions{Path: written.Path})
	require.NoError(t, err)
	assert.Equal(t, coverageWith(domain.CoverageUnverified), coverageOf(read.Signatures))
}

// --key holds one key, and an archive is signed with the machine's minisign
// key until RFC 0078's P3 (D4): an ML-DSA key checks nothing, so the archive
// is reported unchecked rather than as signed by somebody else. A minisign key
// named with its suite is the same key as its bare line.
func TestSupportInspectTakesOnlyAMinisignKey(t *testing.T) {
	producer := signingSupportHarness(t)
	written := bundleInto(t, producer, t.TempDir())
	vendor := newHarness(t)
	vendor.Deps.Checker = signer.NewChecker()
	inspect := func(key string) ops.SupportSignature {
		read, err := ops.SupportInspect(context.Background(), vendor.Deps,
			ops.SupportInspectOptions{Path: written.Path, ExpectedKey: key})
		require.NoError(t, err)
		return read.Signature
	}

	pq := inspect("mldsa65:" + base64.StdEncoding.EncodeToString(make([]byte, domain.MLDSA65PublicKeySize)))
	assert.Equal(t, ops.SignatureSourceNone, pq.Source)
	assert.NotEqual(t, domain.Unverifiable, pq.Result.Outcome)

	typed := inspect("minisign-ed25519:" + strings.TrimSpace(written.SigningKey))
	assert.Equal(t, ops.SignatureSourceExpectedKey, typed.Source)
	assert.Equal(t, domain.SignedByCurrentKey, typed.Result.Outcome)

	// Encrypted, with no identity: the key checked nothing, so nothing was
	// established and the archive is refused, as it is with no key at all.
	_, public := vendorIdentity(t)
	declareRecipients(t, producer, public)
	encrypted := bundleInto(t, producer, t.TempDir())
	require.True(t, encrypted.Encrypted)
	_, err := ops.SupportInspect(context.Background(), vendor.Deps, ops.SupportInspectOptions{
		Path:        encrypted.Path,
		ExpectedKey: "mldsa65:" + base64.StdEncoding.EncodeToString(make([]byte, domain.MLDSA65PublicKeySize)),
	})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "encrypted")
	assert.Contains(t, domain.AsError(err).Hint, "--identity")
}
