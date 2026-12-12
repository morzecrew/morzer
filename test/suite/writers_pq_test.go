package suite

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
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

// The statement writers (RFC 0078 P3): a machine that holds an ML-DSA key
// writes a set beside each statement and support archive, and beside its row
// and facts when its authority states schema 9, and the readers 0.25 shipped
// verify what it wrote.

// withPQKey mints the machine's ML-DSA key and records it, as `init` does.
func withPQKey(t *testing.T, h *harness) string {
	t.Helper()
	ctx := context.Background()
	key := mldsasign.New(h.Paths.SigningKeyPQFile(), domain.SuiteMLDSA65)
	_, err := key.Mint(ctx)
	require.NoError(t, err)
	h.Deps.SuiteSigner = key
	public := publicLine(t, key)
	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Signing.PQKey = public
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
	return public
}

// authorityStates records a document applied from authority stating schema.
func authorityStates(t *testing.T, h *harness, authority string, schema int) {
	t.Helper()
	inst := installation(t, h)
	inst.Sync.Applied = &domain.SyncDocument{
		Serial: 1, AuthorityKeyID: domain.MinisignKeyID(authority), FleetSchema: schema,
	}
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
}

func TestAStatementIsSignedWithBothKeysAndItsReaderVerifiesThem(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	h.Deps.Checker = mldsa.NewChecker(signer.NewChecker())
	inst := signingInstallation(t, h)
	pq := withPQKey(t, h)
	applyOnce(t, h)
	files := statementsOnDisk(t, h)
	require.Len(t, files, 1, "the set was taken for a statement")
	require.FileExists(t, files[0]+ports.SignaturesExt)

	raw, err := os.ReadFile(files[0])
	require.NoError(t, err)
	var stmt domain.Statement
	require.NoError(t, json.Unmarshal(raw, &stmt))
	assert.Equal(t, domain.PredicateTypeV5, stmt.PredicateType)
	assert.Equal(t, inst.Signing.PublicKey, stmt.Predicate.Installation.SigningKey)
	assert.Equal(t, []string{inst.Signing.PublicKey, pq}, stmt.Predicate.Installation.SigningKeys)

	report, err := ops.AttestVerify(ctx, h.Deps, ops.VerifyOptions{})
	require.NoError(t, err)
	require.Len(t, report.Statements, 1)
	assert.Equal(t, coverageWith(domain.CoverageVerified), coverageOf(report.Statements[0].Signatures))
	assert.Empty(t, report.Statements[0].SetRefused)
	assert.Zero(t, report.Problems())
}

// A machine with no ML-DSA key writes v5 naming its minisign key, and no set.
func TestAStatementWithoutAnMLDSAKeyHasNoSet(t *testing.T) {
	h := verifyHarness(t)
	inst := signingInstallation(t, h)
	applyOnce(t, h)
	files := statementsOnDisk(t, h)
	require.Len(t, files, 1)
	assert.NoFileExists(t, files[0]+ports.SignaturesExt)

	raw, err := os.ReadFile(files[0])
	require.NoError(t, err)
	var stmt domain.Statement
	require.NoError(t, json.Unmarshal(raw, &stmt))
	assert.Equal(t, domain.PredicateTypeV5, stmt.PredicateType)
	assert.Equal(t, []string{inst.Signing.PublicKey}, stmt.Predicate.Installation.SigningKeys)
}

// The set travels with its statement, and `attest push` sends it again when a
// target lost it, as it does a lost `.minisig`.
func TestAStatementsSetIsPushedWithIt(t *testing.T) {
	h := verifyHarness(t)
	_, offsite := h.withAttestationTarget(t)
	withPQKey(t, h)
	applyOnce(t, h)
	name := filepath.Base(statementsOnDisk(t, h)[0])
	assert.ElementsMatch(t, []string{name, name + ports.SignaturesExt, name + ".minisig"}, pushedStatements(t, offsite))

	require.NoError(t, os.Remove(filepath.Join(statementsDir(offsite), name+ports.SignaturesExt)))
	report, err := ops.AttestPush(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Contains(t, report.Summary, "pushed", "a statement missing its set was taken as on the target")
	assert.FileExists(t, filepath.Join(statementsDir(offsite), name+ports.SignaturesExt))
}

// Retention removes a statement's set with it, on the machine and on a
// target, each companion before its statement (#703).
func TestRetentionRemovesASetWithItsStatement(t *testing.T) {
	h := retentionHarness(t)
	h.Deps.Checker = mldsa.NewChecker(signer.NewChecker())
	inst, store, fake := onTarget(t, h, "memory", false)
	withPQKey(t, h)
	keepAttestations(t, h, installation(t, h), 2)
	for range 3 {
		applyOnce(t, h)
	}
	setBound(t, h, 2)
	applyOnce(t, h)

	local := statementsOnDisk(t, h)
	require.Len(t, local, 2)
	for _, file := range local {
		assert.FileExists(t, file+ports.SignaturesExt)
	}
	dir := filepath.Dir(local[0])
	sets, err := filepath.Glob(filepath.Join(dir, "*"+ports.SignaturesExt))
	require.NoError(t, err)
	assert.Len(t, sets, 2, "a set outlived its statement on the machine")

	own := ownPrefix(t, inst)
	held := underPrefix(store.keys(t), own)
	var removed []string
	for _, key := range fake.Deletes() {
		removed = append(removed, filepath.Base(key))
	}
	for _, name := range removed {
		if filepath.Ext(name) != ".json" {
			continue
		}
		assert.NotContains(t, held, name+ports.SignaturesExt, "a set outlived its statement on the target")
		set, doc := slices.Index(removed, name+ports.SignaturesExt), slices.Index(removed, name)
		require.NotEqual(t, -1, set, "the prune did not remove %s's set", name)
		assert.Less(t, set, doc, "a statement went before its set")
	}
	assert.Len(t, held, 2*3, "the target does not hold each kept statement with both signatures")
	report, err := ops.AttestVerify(context.Background(), h.Deps, ops.VerifyOptions{})
	require.NoError(t, err)
	assert.Zero(t, report.Problems(), "what retention left does not verify")
}

// For an authority that states schema 9, the row and the facts beside it carry
// a set, and `fleet list` and `state facts` verify both against a roster naming
// the machine's ML-DSA key (RFC 0078 decisions 47 and 48).
func TestARowAndItsFactsAreSignedWithBothKeysForAnAuthorityThatReadsThem(t *testing.T) {
	ctx := context.Background()
	f := newFactsRig(t)
	f.h.Deps.Checker = mldsa.NewChecker(signer.NewChecker())
	pq := withPQKey(t, f.h)
	authorityStates(t, f.h, f.key, domain.FleetSetsSchema)

	row := f.publishRow(t)
	assert.Equal(t, 9, row.Schema)
	assert.Equal(t, f.inst.Signing.PublicKey, row.SigningKey)
	assert.Equal(t, []string{f.inst.Signing.PublicKey, pq}, row.SigningKeys)

	f.roster = pqRoster(f.inst, pq)
	list, err := ops.FleetList(ctx, f.h.Deps, ops.FleetListOptions{Roster: f.roster})
	require.NoError(t, err)
	listed := rowAt(t, list, f.inst.ID)
	assert.Empty(t, listed.Problem)
	assert.Equal(t, ops.FleetVerified, listed.Signature)
	assert.Equal(t, coverageWith(domain.CoverageVerified), coverageOf(listed.Signatures))

	facts, err := f.facts(t)
	require.NoError(t, err)
	assert.Equal(t, relayFacts, facts.Facts)
}

// An authority that states 8 gets a row of 8 and no set beside it or its
// facts, from a machine that holds an ML-DSA key.
func TestNoSetIsPublishedForAnAuthorityThatStatesLess(t *testing.T) {
	f := newFactsRig(t)
	withPQKey(t, f.h)
	authorityStates(t, f.h, f.key, 8)

	row := f.publishRow(t)
	assert.Equal(t, 8, row.Schema)
	assert.Empty(t, row.SigningKeys)
	rowKey, err := domain.FleetKey(f.inst.Product, f.inst.ID)
	require.NoError(t, err)
	docKey, _, err := domain.FactsKeys(f.inst.Product, f.inst.ID)
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(f.offsite, filepath.FromSlash(docKey)))
	assert.NoFileExists(t, filepath.Join(f.offsite, filepath.FromSlash(rowKey+ports.SignaturesExt)))
	assert.NoFileExists(t, filepath.Join(f.offsite, filepath.FromSlash(docKey+ports.SignaturesExt)))
}

// Nor for a machine whose authority has stated nothing.
func TestNoSetIsPublishedWithoutADocument(t *testing.T) {
	h := fleetHarness(t)
	inst, offsite := h.withFleetTarget(t)
	withPQKey(t, h)
	_, err := ops.FleetPublish(context.Background(), h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)

	row, _ := publishedRow(t, offsite, inst)
	assert.Equal(t, 8, row.Schema)
	assert.Empty(t, row.SigningKeys)
	rowKey, err := domain.FleetKey(inst.Product, inst.ID)
	require.NoError(t, err)
	assert.NoFileExists(t, filepath.Join(offsite, filepath.FromSlash(rowKey+ports.SignaturesExt)))
}

func TestASupportArchiveIsSignedWithBothKeysAndItsReaderVerifiesThem(t *testing.T) {
	ctx := context.Background()
	h := signingSupportHarness(t)
	h.Deps.Checker = mldsa.NewChecker(signer.NewChecker())
	pq := withPQKey(t, h)
	written := bundleInto(t, h, t.TempDir())
	require.True(t, written.Signed)
	require.Equal(t, written.Path+ports.SignaturesExt, written.SignatureSetPath)
	require.FileExists(t, written.SignatureSetPath)
	recordSigningKey(t, h, written.SigningKey)

	// Against the record, on the machine.
	read, err := ops.SupportInspect(ctx, h.Deps, ops.SupportInspectOptions{Path: written.Path})
	require.NoError(t, err)
	assert.Equal(t, coverageWith(domain.CoverageVerified), coverageOf(read.Signatures))
	assert.Empty(t, read.SignatureSetRefused)

	// Against the keys a vendor was given, a key per suite.
	vendor := newHarness(t)
	vendor.Deps.Checker = mldsa.NewChecker(signer.NewChecker())
	read, err = ops.SupportInspect(ctx, vendor.Deps,
		ops.SupportInspectOptions{Path: written.Path, ExpectedKeys: []string{written.SigningKey, pq}})
	require.NoError(t, err)
	assert.Equal(t, domain.SignedByCurrentKey, read.Signature.Result.Outcome)
	assert.Equal(t, coverageWith(domain.CoverageVerified), coverageOf(read.Signatures))
}

// A machine with no ML-DSA key writes the archive and its `.minisig` alone.
func TestASupportArchiveWithoutAnMLDSAKeyHasNoSet(t *testing.T) {
	h := signingSupportHarness(t)
	h.Deps.SuiteSigner = mldsasign.New(h.Paths.SigningKeyPQFile(), domain.SuiteMLDSA65)
	written := bundleInto(t, h, t.TempDir())
	require.True(t, written.Signed)
	assert.Empty(t, written.SignatureSetPath)
	assert.NoFileExists(t, written.Path+ports.SignaturesExt)
}

// A set beside a statement that cannot be looked at, a link to itself or to
// nothing, is not taken for no set: the statement counts as missing from a
// target that lacks one, so `attest push` tries it and says why it failed rather
// than calling it already there -- as `attest verify` refuses the same link.
func TestASetThatCannotBeStattedIsNotTakenForNone(t *testing.T) {
	links := map[string]func(file string) string{
		"to_itself":  func(file string) string { return filepath.Base(file) + ports.SignaturesExt },
		"to_nothing": func(string) string { return "gone" + ports.SignaturesExt },
	}
	for name, link := range links {
		t.Run(name, func(t *testing.T) {
			h := verifyHarness(t)
			h.withAttestationTarget(t)
			applyOnce(t, h)
			file := statementsOnDisk(t, h)[0]
			require.NoError(t, os.Symlink(link(file), file+ports.SignaturesExt))

			result, err := ops.AttestPush(context.Background(), h.Deps, ops.Options{})
			require.NoError(t, err)
			assert.NotContains(t, result.Summary, "already on", "a statement whose set could not be checked was called pushed")
			report, ok := result.Data.(ops.AttestPushReport)
			require.True(t, ok)
			require.Len(t, report.Targets, 1)
			assert.Contains(t, report.Targets[0].Error, "signature set", "the target's failure does not say why")
		})
	}
}
