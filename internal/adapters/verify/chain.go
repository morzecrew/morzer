// Package verify composes verifiers.
//
// A bundle has to satisfy several independent claims -- it is the artifact that
// was pinned, its own checksum manifest matches its contents, and a key the
// operator trusts signed that manifest -- and each is a different adapter
// answering a different question. Composing them means adding a fourth claim is
// adding a verifier, not editing the one that already exists.
package verify

import (
	"context"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Chain runs every verifier and refuses if any of them does.
//
// There is no "any one passing is enough" variant and there should not be: the
// verifiers answer different questions, so satisfying one says nothing about
// the others. A bundle whose digest matches but whose signature does not is
// exactly the bundle this exists to refuse.
type Chain struct {
	verifiers []ports.Verifier
}

var _ ports.Verifier = (*Chain)(nil)

func NewChain(verifiers ...ports.Verifier) *Chain {
	out := make([]ports.Verifier, 0, len(verifiers))
	for _, v := range verifiers {
		if v != nil {
			out = append(out, v)
		}
	}
	return &Chain{verifiers: out}
}

// Name joins the members, so a journal record says what was actually checked
// rather than the word "chain".
func (c *Chain) Name() string {
	names := make([]string, 0, len(c.verifiers))
	for _, v := range c.verifiers {
		names = append(names, v.Name())
	}
	return strings.Join(names, "+")
}

// Verify runs every member in order, stopping at the first refusal.
//
// Stopping rather than collecting: unlike manifest validation, where an author
// wants every problem at once, a failed verification means "do not install
// this" and the remaining answers do not change that.
func (c *Chain) Verify(ctx context.Context, bundle ports.BundlePath, expect ports.Expectation) error {
	_, err := c.VerifySigned(ctx, bundle, expect)
	return err
}

var _ ports.SignatureReporter = (*Chain)(nil)

// VerifySigned is Verify, passing on the key a member reports a signature
// verified against. A member that cannot report one is run for its refusal
// alone.
func (c *Chain) VerifySigned(ctx context.Context, bundle ports.BundlePath, expect ports.Expectation) (string, error) {
	if len(c.verifiers) == 0 {
		// An empty chain would verify everything by verifying nothing,
		// which is the one failure mode a verification step must not
		// have.
		return "", domain.Internal(nil, "no verifiers are configured")
	}

	var signedBy string
	for _, v := range c.verifiers {
		if r, ok := v.(ports.SignatureReporter); ok {
			key, err := r.VerifySigned(ctx, bundle, expect)
			if err != nil {
				return "", err
			}
			if key != "" {
				signedBy = key
			}
			continue
		}
		if err := v.Verify(ctx, bundle, expect); err != nil {
			return "", err
		}
	}
	return signedBy, nil
}

var _ ports.KeyChecker = (*Chain)(nil)

// suiteJudge is a KeyChecker that judges the keys of some suites only. One
// that is not one is asked about every key.
type suiteJudge interface {
	Judges(suite domain.SignatureSuite) bool
}

// CheckKey asks every member that can judge a key of its suite, and refuses if
// any refuses (RFC 0078 D3): a minisign member is not asked about an ML-DSA
// key, which it would refuse as a malformed minisign one. A key no member
// judges is refused, since no bundle could ever be checked against it. A
// chain with no member that judges keys at all accepts, which is what the
// manager did before any member could judge one.
func (c *Chain) CheckKey(key string) error {
	suite := domain.KeySuite(key)
	checkers, judged := 0, false
	for _, v := range c.verifiers {
		kc, ok := v.(ports.KeyChecker)
		if !ok {
			continue
		}
		checkers++
		if j, ok := v.(suiteJudge); ok && !j.Judges(suite) {
			continue
		}
		judged = true
		if err := kc.CheckKey(key); err != nil {
			return err
		}
	}
	if checkers > 0 && !judged {
		why := "no verifier here checks them"
		if _, err := domain.ParsePublicKey(key); err != nil {
			why = domain.AsError(err).Message
		}
		return domain.ValidationError(nil, "the %s key cannot be trusted: %s", suite, why).
			WithHint("a key is minisign's base64 line, or %s:<base64> or %s:<base64>",
				domain.SuiteMLDSA65, domain.SuiteMLDSA87)
	}
	return nil
}

var _ ports.ShippedKeyReader = (*Chain)(nil)

// ShippedKey asks the first member that can read a key a bundle ships. A chain
// with no such member reads none, which is what the manager did before any
// member could.
func (c *Chain) ShippedKey(bundle ports.BundlePath) (ports.ShippedKey, error) {
	for _, v := range c.verifiers {
		if r, ok := v.(ports.ShippedKeyReader); ok {
			return r.ShippedKey(bundle)
		}
	}
	return ports.ShippedKey{}, nil
}

var _ ports.CoverageReporter = (*Chain)(nil)

// VerifyCoverage is Verify, collecting what each member that reports coverage
// found, in member order. A member that cannot report coverage is run for its
// refusal alone. The key a release record names is not taken from here: it is
// VerifySigned's, so a post-quantum member never replaces the minisign key
// there (RFC 0078 D8).
func (c *Chain) VerifyCoverage(ctx context.Context, bundle ports.BundlePath, expect ports.Expectation) ([]domain.SuiteCoverage, error) {
	if len(c.verifiers) == 0 {
		return nil, domain.Internal(nil, "no verifiers are configured")
	}
	var out []domain.SuiteCoverage
	for _, v := range c.verifiers {
		if r, ok := v.(ports.CoverageReporter); ok {
			coverage, err := r.VerifyCoverage(ctx, bundle, expect)
			if err != nil {
				return nil, err
			}
			out = append(out, coverage...)
			continue
		}
		if err := v.Verify(ctx, bundle, expect); err != nil {
			return nil, err
		}
	}
	return out, nil
}
