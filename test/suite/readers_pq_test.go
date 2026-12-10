package suite

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	mldsasign "github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	"github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// What attest verify, fleet list and support inspect report of a `.sigs`
// beside what they read (RFC 0078 §5.4). Fleet list notes one present or
// absent and never reads it (D5, until roster schema 2 trusts a key of its
// suite). Attest verify and support inspect read and judge it from P3
// (decision 28): against the keys their minisign signature is checked against,
// and refused when malformed, or when a trusted key of its suite verifies none
// of its signatures (decision 24).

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

// mldsaKey mints an ML-DSA-65 key nothing else holds.
func mldsaKey(t *testing.T) *mldsasign.Signer {
	t.Helper()
	key := mldsasign.New(filepath.Join(t.TempDir(), "identity.mldsa65.key"), domain.SuiteMLDSA65)
	_, err := key.Mint(context.Background())
	require.NoError(t, err)
	return key
}

func publicLine(t *testing.T, key *mldsasign.Signer) string {
	t.Helper()
	public, err := key.PublicKeys(context.Background())
	require.NoError(t, err)
	require.Len(t, public, 1)
	return public[0].String()
}

// signBeside writes beside file the set key makes over its bytes.
func signBeside(t *testing.T, file string, key *mldsasign.Signer, purpose domain.SignaturePurpose) {
	t.Helper()
	body, err := os.ReadFile(file)
	require.NoError(t, err)
	entries, err := key.SignSet(context.Background(), body, purpose)
	require.NoError(t, err)
	raw, err := domain.FormatSignatureFile(filepath.Base(file)+ports.SignaturesExt, purpose, entries)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file+ports.SignaturesExt, raw, 0o600))
}

// retire records key as one this installation signed with before, as a
// rotation of both keys will (decision 18).
func retire(t *testing.T, h *harness, key string) {
	t.Helper()
	ctx := context.Background()
	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Signing.PreviousKeys = append(inst.Signing.PreviousKeys,
		domain.RetiredKey{Key: key, Reason: domain.RetiredByRotation})
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
}

func TestAttestVerifyJudgesTheSignatureSetBesideAStatement(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	h.Deps.Checker = mldsa.NewChecker(signer.NewChecker())
	attested(t, h)
	files := statementsOnDisk(t, h)
	require.Len(t, files, 1)
	verify := func() ops.StatementReport {
		t.Helper()
		report, err := ops.AttestVerify(ctx, h.Deps, ops.VerifyOptions{})
		require.NoError(t, err)
		require.Len(t, report.Statements, 1, "the set was read as a statement")
		return report.Statements[0]
	}
	problems := func() int {
		t.Helper()
		report, err := ops.AttestVerify(ctx, h.Deps, ops.VerifyOptions{})
		require.NoError(t, err)
		return report.Problems()
	}

	assert.Equal(t, coverageWith(domain.CoverageAbsent), coverageOf(verify().Signatures))

	// No key of its suite is trusted: present and unverified, no problem.
	machine := mldsaKey(t)
	signBeside(t, files[0], machine, domain.PurposeAttestation)
	got := verify()
	assert.Equal(t, coverageWith(domain.CoverageUnverified), coverageOf(got.Signatures))
	assert.Empty(t, got.SetRefused)
	assert.Zero(t, problems())

	// Malformed: refused, whatever the minisign signature says.
	require.NoError(t, os.WriteFile(files[0]+ports.SignaturesExt, notASignatureFile, 0o600))
	got = verify()
	assert.Contains(t, got.SetRefused, "not a signature file")
	assert.Equal(t, domain.SignedByCurrentKey, got.Signature.Outcome)
	assert.Equal(t, 1, problems())

	// The installation's record holds the key: verified against it.
	retire(t, h, publicLine(t, machine))
	signBeside(t, files[0], machine, domain.PurposeAttestation)
	got = verify()
	assert.Equal(t, coverageWith(domain.CoverageVerified), coverageOf(got.Signatures))
	assert.Empty(t, got.SetRefused)
	assert.Zero(t, problems())

	// Signed by a key the record does not hold, or for another purpose:
	// refused, and never accepted on the minisign signature alone.
	signBeside(t, files[0], mldsaKey(t), domain.PurposeAttestation)
	got = verify()
	assert.Contains(t, got.SetRefused, "does not verify against any trusted mldsa65 key")
	assert.Equal(t, domain.SignedByCurrentKey, got.Signature.Outcome)
	assert.Equal(t, 1, problems())

	signBeside(t, files[0], machine, domain.PurposeSupport)
	assert.NotEmpty(t, verify().SetRefused, "a set made for another purpose was accepted")

	// A set that cannot be read is refused, as a .minisig that cannot be
	// read is: a link to nothing is not an absent set.
	require.NoError(t, os.Remove(files[0]+ports.SignaturesExt))
	require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "gone"), files[0]+ports.SignaturesExt))
	assert.Contains(t, verify().SetRefused, "link to nothing")
	assert.Equal(t, 1, problems())
}

// A statement whose minisign signature cannot be read still has its set
// judged.
func TestAttestVerifyJudgesTheSetBesideAnUnreadableSignature(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	h.Deps.Checker = mldsa.NewChecker(signer.NewChecker())
	attested(t, h)
	files := statementsOnDisk(t, h)
	require.Len(t, files, 1)
	signBeside(t, files[0], mldsaKey(t), domain.PurposeAttestation)

	require.NoError(t, os.Remove(files[0]+".minisig"))
	require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "gone"), files[0]+".minisig"))
	report, err := ops.AttestVerify(ctx, h.Deps, ops.VerifyOptions{})
	require.NoError(t, err)
	require.Len(t, report.Statements, 1)
	assert.Contains(t, report.Statements[0].Unreadable, "link to nothing")
	assert.Equal(t, map[domain.SignatureSuite]domain.Coverage{
		domain.SuiteMinisign: domain.CoverageUnverified, domain.SuiteMLDSA65: domain.CoverageUnverified,
	}, coverageOf(report.Statements[0].Signatures))
	assert.Equal(t, 1, report.Problems(), "one statement, one problem")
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

func TestSupportInspectJudgesTheSignatureSetBesideAnArchive(t *testing.T) {
	ctx := context.Background()
	h := signingSupportHarness(t)
	h.Deps.Checker = mldsa.NewChecker(signer.NewChecker())
	written := bundleInto(t, h, t.TempDir())
	recordSigningKey(t, h, written.SigningKey)
	inspect := func() ops.SupportInspectReport {
		t.Helper()
		read, err := ops.SupportInspect(ctx, h.Deps, ops.SupportInspectOptions{Path: written.Path})
		require.NoError(t, err)
		return read
	}

	assert.Equal(t, coverageWith(domain.CoverageAbsent), coverageOf(inspect().Signatures))

	machine := mldsaKey(t)
	signBeside(t, written.Path, machine, domain.PurposeSupport)
	assert.Equal(t, coverageWith(domain.CoverageUnverified), coverageOf(inspect().Signatures))

	retire(t, h, publicLine(t, machine))
	read := inspect()
	assert.Equal(t, coverageWith(domain.CoverageVerified), coverageOf(read.Signatures))
	assert.Empty(t, read.SignatureSetRefused)

	// Refused, and still listed: the verdict is the refusal, as it is for
	// a minisign signature that does not verify.
	require.NoError(t, os.WriteFile(written.Path+ports.SignaturesExt, notASignatureFile, 0o600))
	read = inspect()
	assert.Contains(t, read.SignatureSetRefused, "not a signature file")
	assert.Equal(t, domain.SignedByCurrentKey, read.Signature.Result.Outcome)
	assert.NotEmpty(t, read.Entries)
}

// --key is given once per suite (decision 26). The minisign signature is
// checked against the minisign key and the set against the others; without a
// minisign key, or with two keys of one suite, the archive is unchecked. A
// minisign key named with its suite is the same key as its bare line.
func TestSupportInspectTakesAKeyPerSuite(t *testing.T) {
	producer := signingSupportHarness(t)
	written := bundleInto(t, producer, t.TempDir())
	machine := mldsaKey(t)
	signBeside(t, written.Path, machine, domain.PurposeSupport)

	vendor := newHarness(t)
	vendor.Deps.Checker = mldsa.NewChecker(signer.NewChecker())
	inspect := func(keys ...string) ops.SupportInspectReport {
		t.Helper()
		read, err := ops.SupportInspect(context.Background(), vendor.Deps,
			ops.SupportInspectOptions{Path: written.Path, ExpectedKeys: keys})
		require.NoError(t, err)
		return read
	}

	pq := inspect(publicLine(t, machine))
	assert.Equal(t, ops.SignatureSourceNone, pq.Signature.Source)
	assert.NotEqual(t, domain.Unverifiable, pq.Signature.Result.Outcome)

	typed := inspect("minisign-ed25519:" + strings.TrimSpace(written.SigningKey))
	assert.Equal(t, ops.SignatureSourceExpectedKey, typed.Signature.Source)
	assert.Equal(t, domain.SignedByCurrentKey, typed.Signature.Result.Outcome)
	assert.Equal(t, domain.CoverageUnverified, coverageOf(typed.Signatures)[domain.SuiteMLDSA65])

	both := inspect(written.SigningKey, publicLine(t, machine))
	assert.Equal(t, domain.SignedByCurrentKey, both.Signature.Result.Outcome)
	assert.Equal(t, coverageWith(domain.CoverageVerified), coverageOf(both.Signatures))

	other := inspect(written.SigningKey, publicLine(t, mldsaKey(t)))
	assert.Equal(t, domain.SignedByCurrentKey, other.Signature.Result.Outcome)
	assert.Contains(t, other.SignatureSetRefused, "does not verify against any trusted mldsa65 key")

	twice := inspect(written.SigningKey, publicLine(t, machine), publicLine(t, mldsaKey(t)))
	assert.Equal(t, ops.SignatureSourceNone, twice.Signature.Source)

	// Encrypted, with no identity: no key checked the minisign signature,
	// so nothing was established and the archive is refused, as it is with
	// no key at all.
	_, public := vendorIdentity(t)
	declareRecipients(t, producer, public)
	encrypted := bundleInto(t, producer, t.TempDir())
	require.True(t, encrypted.Encrypted)
	_, err := ops.SupportInspect(context.Background(), vendor.Deps, ops.SupportInspectOptions{
		Path:         encrypted.Path,
		ExpectedKeys: []string{publicLine(t, machine)},
	})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "encrypted")
	assert.Contains(t, domain.AsError(err).Hint, "--identity")
}
