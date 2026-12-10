package release

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// Signed is what Sign wrote: the entries of PQSUMS.sigs, and the minisign
// signature over SHA256SUMS when it was given a minisign key.
type Signed struct {
	Entries  []domain.SignatureEntry
	Minisign *ports.Signature
}

// CheckSignable refuses, before anything is written, a bundle Sign would leave
// with a signature that no longer verifies: one carrying SHA256SUMS.minisig
// when Sign has no minisign key. Re-listing SHA256SUMS invalidates that
// signature, and a manager trusting any minisign key refuses one that does not
// verify, required or not (RFC 0078 decision 9).
func CheckSignable(dir string, minisign bool) error {
	if minisign {
		return nil
	}
	path := filepath.Join(dir, ports.SignatureFileName)
	_, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		// Only a confirmed absence means there is no signature to break.
		return domain.ValidationError(err, "cannot read %s", path)
	}
	return domain.ValidationError(nil,
		"%s carries a %s, and re-listing %s would leave it signing a list that has changed",
		dir, ports.SignatureFileName, ports.SumsFileName).
		WithHint("pass the minisign key too, so it signs the new list; or remove %s "+
			"and sign %s by hand afterwards", ports.SignatureFileName, ports.SumsFileName)
}

// Sign signs the bundle at dir with one post-quantum key or more, and with a
// minisign key when classic is not nil, writing in the order RFC 0078 §5.2
// gives: PQSUMS, PQSUMS.sigs over it, SHA256SUMS listing both, and last
// SHA256SUMS.minisig. Each file is replaced whole, but a failure partway leaves
// the ones before it written; the caller puts them back.
//
// Every signature is made before the first write, except minisign's, which is
// over the list written third.
func Sign(ctx context.Context, dir string, pq []ports.SuiteSigner, classic ports.Signer, trustedComment string) (Signed, error) {
	if len(pq) == 0 {
		return Signed{}, domain.Usage("signing a bundle needs a post-quantum key")
	}
	if err := CheckSignable(dir, classic != nil); err != nil {
		return Signed{}, err
	}

	list, err := pqSumsList(dir)
	if err != nil {
		return Signed{}, err
	}
	var signed Signed
	for _, s := range pq {
		entries, err := s.SignSet(ctx, list, domain.PurposeRelease)
		if err != nil {
			return Signed{}, err
		}
		signed.Entries = append(signed.Entries, entries...)
	}
	set, err := domain.FormatSignatureFile(ports.PQSignatureFileName, domain.PurposeRelease, signed.Entries)
	if err != nil {
		return Signed{}, err
	}

	if err := atomicfs.WriteFile(filepath.Join(dir, ports.PQSumsFileName), list, 0o644); err != nil {
		return Signed{}, err
	}
	if err := atomicfs.WriteFile(filepath.Join(dir, ports.PQSignatureFileName), set, 0o644); err != nil {
		return Signed{}, err
	}
	sums, err := sha256SumsList(dir)
	if err != nil {
		return Signed{}, err
	}
	if err := atomicfs.WriteFile(filepath.Join(dir, ports.SumsFileName), sums, 0o644); err != nil {
		return Signed{}, err
	}
	if classic == nil {
		return signed, nil
	}

	sig, err := classic.Sign(ctx, sums, trustedComment)
	if err != nil {
		return Signed{}, err
	}
	if err := atomicfs.WriteFile(filepath.Join(dir, ports.SignatureFileName), sig.Encoded, 0o644); err != nil {
		return Signed{}, err
	}
	signed.Minisign = &sig
	return signed, nil
}
