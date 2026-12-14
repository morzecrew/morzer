// Package mldsa verifies post-quantum signature sets with Go's crypto/mldsa
// (RFC 0078 §5.1 and §5.3, rows 3 and 5).
//
// It is a verifier beside minisign, never in place of it: inside a product
// bundle it checks PQSUMS.sigs over PQSUMS's bytes, and the checksum verifier
// holds PQSUMS to SHA256SUMS. Elsewhere its CheckSet checks the `.sigs` beside
// a signed artifact for whoever holds the artifact's bytes.
//
// No ML-DSA code of morzer's own (row 3): every verification is the standard
// library's. Policy, which suites are required and what a set that does not
// verify means, is domain.JudgeSignatureSet's.
package mldsa

import (
	"context"
	"crypto/mldsa"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/morzecrew/morzer/internal/adapters/verify"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Name identifies this verifier in journal records and doctor output.
const Name = "mldsa"

// Verifier checks a product bundle's post-quantum signature set.
type Verifier struct{}

func New() *Verifier { return &Verifier{} }

var (
	_ ports.Verifier         = (*Verifier)(nil)
	_ ports.CoverageReporter = (*Verifier)(nil)
	_ ports.KeyChecker       = (*Verifier)(nil)
)

func (v *Verifier) Name() string { return Name }

// Verify checks PQSUMS.sigs, when the bundle carries one, against the trusted
// ML-DSA keys among expect.PublicKeys.
func (v *Verifier) Verify(ctx context.Context, bundle ports.BundlePath, expect ports.Expectation) error {
	_, err := v.VerifyCoverage(ctx, bundle, expect)
	return err
}

// VerifyCoverage is Verify, reporting what it found for each ML-DSA suite.
// An absent PQSUMS.sigs changes nothing (RFC 0078 §5.4) unless a signature is
// required and a key of the suite is trusted: named by a vendor with
// --signing-key (D11), or by an installation that requires a signature
// (#776). A present one is decided by domain.JudgeSignatureSet (D2).
func (v *Verifier) VerifyCoverage(_ context.Context, bundle ports.BundlePath, expect ports.Expectation) ([]domain.SuiteCoverage, error) {
	trusted, err := domain.ParseTrustedKeys(expect.PublicKeys)
	if err != nil {
		return nil, err
	}
	dir := string(bundle)
	sigsPath := filepath.Join(dir, ports.PQSignatureFileName)
	raw, err := verify.ReadBounded(sigsPath, domain.MaxSignatureFileSize)
	var entries []domain.SignatureEntry
	var results []domain.KeyResult
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case errors.Is(err, verify.ErrPastBound):
		return nil, domain.ValidationError(nil,
			"%s is not a signature file this manager reads: it is larger than %d bytes",
			sigsPath, domain.MaxSignatureFileSize).
			WithHint("do not install this bundle")
	case err != nil:
		return nil, domain.ValidationError(err, "cannot read %s", sigsPath)
	default:
		entries, err = domain.ParseSignatureFile(ports.PQSignatureFileName, raw, domain.PurposeRelease)
		if err != nil {
			return nil, err
		}
		manifestPath := filepath.Join(dir, ports.PQSumsFileName)
		manifest, err := verify.ReadBounded(manifestPath, verify.MaxSumsSize)
		switch {
		case errors.Is(err, verify.ErrPastBound):
			return nil, domain.ValidationError(nil,
				"%s is larger than %d bytes, which no bundle's list is", manifestPath, verify.MaxSumsSize).
				WithHint("do not install this bundle")
		case err != nil:
			return nil, domain.ValidationError(err,
				"the bundle has %s but cannot read %s, which it signs", ports.PQSignatureFileName, manifestPath)
		}
		results = CheckSet(manifest, domain.PurposeRelease, entries, trusted)
	}
	coverage, err := domain.JudgeSignatureSet(ports.PQSignatureFileName, domain.PurposeRelease,
		entries, trusted, results, expect.Required && expect.Authoring)
	if err != nil || !expect.Required || expect.Authoring {
		return coverage, err
	}
	// An installation that requires a signature requires one of each suite
	// it trusts a key of, or whoever forges minisign's strips this one (#776).
	for _, c := range coverage {
		if c.Result != domain.CoverageAbsent ||
			!slices.ContainsFunc(trusted, func(k domain.PublicKey) bool { return k.Suite == c.Suite }) {
			continue
		}
		missing := "there is no " + ports.PQSignatureFileName
		if entries != nil {
			missing = fmt.Sprintf("%s carries no %s signature", ports.PQSignatureFileName, c.Suite)
		}
		return nil, domain.ValidationError(nil,
			"a signature is required and a %s release key is trusted, but %s", c.Suite, missing).
			WithHint("the release was not signed with that key, or its signature was removed: do not install it. "+
				"If the vendor no longer signs with a %s key, remove it with `morzer release trust remove <key>`, "+
				"or leave it out of --signing-key", c.Suite)
	}
	return coverage, nil
}

// Judges says which keys CheckKey is asked about: ML-DSA's (RFC 0078 D3).
func (v *Verifier) Judges(suite domain.SignatureSuite) bool {
	_, ok := parameters(suite)
	return ok
}

// CheckKey parses one ML-DSA key with the parser verification uses, so a key
// accepted here is one Verify can use.
func (v *Verifier) CheckKey(key string) error {
	parsed, err := domain.ParsePublicKey(key)
	if err == nil && !v.Judges(parsed.Suite) {
		err = domain.ValidationError(nil, "it is a %s key", parsed.Suite)
	}
	if err == nil {
		params, _ := parameters(parsed.Suite)
		_, err = mldsa.NewPublicKey(params, parsed.Bytes)
	}
	if err != nil {
		return domain.ValidationError(err, "the key is not a valid ML-DSA public key: %s",
			domain.AsError(err).Message).
			WithHint("an ML-DSA public key is `mldsa65:<base64>` or `mldsa87:<base64>`, on one line")
	}
	return nil
}

// CheckSet verifies entries over data for purpose, and reports for each
// trusted ML-DSA key whether the entry naming its key id verified: at most one
// verification per trusted key, and none for an entry no trusted key names.
// Keys of other suites are not reported.
func CheckSet(data []byte, purpose domain.SignaturePurpose, entries []domain.SignatureEntry,
	trusted []domain.PublicKey,
) []domain.KeyResult {
	out := make([]domain.KeyResult, 0, len(trusted))
	for _, key := range trusted {
		params, ok := parameters(key.Suite)
		if !ok {
			continue
		}
		result := domain.KeyResult{Key: key}
		id := key.ID()
		for _, e := range entries {
			if e.Suite != key.Suite || e.KeyID != id {
				continue
			}
			pk, err := mldsa.NewPublicKey(params, key.Bytes)
			result.Verified = err == nil &&
				mldsa.Verify(pk, data, e.Bytes, &mldsa.Options{Context: purpose.Context()}) == nil
			break
		}
		out = append(out, result)
	}
	return out
}

func parameters(suite domain.SignatureSuite) (mldsa.Parameters, bool) {
	switch suite {
	case domain.SuiteMLDSA65:
		return mldsa.MLDSA65(), true
	case domain.SuiteMLDSA87:
		return mldsa.MLDSA87(), true
	}
	return mldsa.Parameters{}, false
}

// Checker is the machine's signature checker with signature sets added: the
// minisign checker it wraps answers Check and CheckComment, and CheckSet is
// this package's, so one value type-asserts to all three ports.
type Checker struct {
	ports.CommentChecker
}

var _ ports.SetChecker = (*Checker)(nil)

// NewChecker wraps the minisign checker.
func NewChecker(inner ports.CommentChecker) *Checker { return &Checker{CommentChecker: inner} }

// CheckSet is CheckSet.
func (c *Checker) CheckSet(data []byte, purpose domain.SignaturePurpose, entries []domain.SignatureEntry,
	trusted []domain.PublicKey,
) []domain.KeyResult {
	return CheckSet(data, purpose, entries, trusted)
}
