// Package mldsa implements ports.SuiteSigner with one ML-DSA key (RFC 0078
// §5.3).
//
// The key is kept as its 32-byte seed in a file of morzer's own: one line,
// `mldsa65-seed:<base64>` for a vendor's, a machine's or an authority's key and
// `mldsa87-seed:<base64>` for the manager's root, the line tools/rootkey
// writes (decisions 6 and 40). No public key starts with a seed's prefix, so a
// seed pasted where a public key goes is refused rather than read as one.
//
// Signing is Go's crypto/mldsa, hedged, with the purpose's context: no ML-DSA
// code of morzer's own (decision 3). Minting is Mint's and a rotation's, never
// a side effect of signing.
package mldsa

import (
	"context"
	"crypto/mldsa"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// keyMode is the key file's permissions, the minisign key's (§5.3).
const keyMode fs.FileMode = 0o400

// seedSuffix ends a key file's suite name: `mldsa65` + `-seed:`.
const seedSuffix = "-seed:"

// Signer signs with the key of one suite kept at one path.
type Signer struct {
	keyPath string
	suite   domain.SignatureSuite
}

// New returns a signer for the suite's key at keyPath. A file there of another
// suite is refused when it is read, not taken as this suite's.
func New(keyPath string, suite domain.SignatureSuite) *Signer {
	return &Signer{keyPath: keyPath, suite: suite}
}

var (
	_ ports.SuiteSigner     = (*Signer)(nil)
	_ ports.SuiteKeyRotator = (*Signer)(nil)
)

// Mint writes a new key to the signer's path and returns its public half. A
// path that holds a file already is refused and left as it was: a key
// replaced is every signature it made broken.
func (s *Signer) Mint(ctx context.Context) (domain.PublicKey, error) {
	key, created, err := s.mint(s.keyPath)
	if err == nil && !created {
		err = domain.SecretsError(fs.ErrExist, "%s already holds a key", s.keyPath).
			WithHint("a key is never replaced; name a path that does not exist")
	}
	return key, err
}

// mint writes a new key to path unless a file is already there, and reports
// whether it was the one that wrote it, as the minisign signer's mint does.
func (s *Signer) mint(path string) (domain.PublicKey, bool, error) {
	params, err := parameters(s.suite)
	if err != nil {
		return domain.PublicKey{}, false, err
	}
	sk, err := mldsa.GenerateKey(params)
	if err != nil {
		return domain.PublicKey{}, false, domain.SecretsError(err, "cannot generate an %s key", s.suite)
	}
	if err := atomicfs.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return domain.PublicKey{}, false, err
	}
	seed := sk.Bytes()
	defer clear(seed)
	line := []byte(string(s.suite) + seedSuffix + base64.StdEncoding.EncodeToString(seed) + "\n")
	defer clear(line)
	created, err := atomicfs.CreateExclusive(path, line, keyMode)
	switch {
	case err != nil:
		return domain.PublicKey{}, false, domain.SecretsError(err, "cannot write the signing key to %s", path)
	case !created:
		return domain.PublicKey{}, false, nil
	}
	return publicOf(s.suite, sk), true, nil
}

// stagedPath is where a rotation keeps the successor until it is recorded:
// beside the key, so moving it into place is a rename within one directory.
func (s *Signer) stagedPath() string { return s.keyPath + ".next" }

// StageKey mints the key a rotation will move into place, or returns the one
// an interrupted rotation already staged.
func (s *Signer) StageKey(ctx context.Context) (domain.PublicKey, error) {
	if key, err := s.publicKeyAt(s.stagedPath()); !errors.Is(err, domain.ErrNoSigningKey) {
		return key, err
	}
	key, created, err := s.mint(s.stagedPath())
	if err != nil || created {
		return key, err
	}
	return s.publicKeyAt(s.stagedPath())
}

// ActivateStagedKey moves the staged key over the current one. With nothing
// staged it does nothing, so a resumed rotation can call it again.
func (s *Signer) ActivateStagedKey(ctx context.Context) error {
	if err := atomicfs.Rename(s.stagedPath(), s.keyPath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return domain.SecretsError(err, "cannot move the new signing key into %s", s.keyPath)
	}
	atomicfs.SyncDir(filepath.Dir(s.keyPath))
	return nil
}

// DiscardStagedKey removes a staged key that was never moved into place.
func (s *Signer) DiscardStagedKey(ctx context.Context) error {
	if err := os.Remove(s.stagedPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return domain.SecretsError(err, "cannot remove the staged signing key %s", s.stagedPath())
	}
	return nil
}

// PublicKeys returns the key's public half without minting one.
func (s *Signer) PublicKeys(ctx context.Context) ([]domain.PublicKey, error) {
	key, err := s.publicKeyAt(s.keyPath)
	if err != nil {
		return nil, err
	}
	return []domain.PublicKey{key}, nil
}

// SignSet signs data for purpose: one entry, by the key at the signer's path.
func (s *Signer) SignSet(ctx context.Context, data []byte, purpose domain.SignaturePurpose) ([]domain.SignatureEntry, error) {
	sk, err := s.load(s.keyPath)
	if err != nil {
		return nil, err
	}
	// Hedged (§5.3): Sign draws its own randomness, and ignores the reader.
	sig, err := sk.Sign(nil, data, &mldsa.Options{Context: purpose.Context()})
	if err != nil {
		return nil, domain.SecretsError(err, "cannot sign with the %s key at %s", s.suite, s.keyPath)
	}
	return []domain.SignatureEntry{{Suite: s.suite, KeyID: publicOf(s.suite, sk).ID(), Bytes: sig}}, nil
}

func (s *Signer) publicKeyAt(path string) (domain.PublicKey, error) {
	sk, err := s.load(path)
	if err != nil {
		return domain.PublicKey{}, err
	}
	return publicOf(s.suite, sk), nil
}

// load reads the key at path, translating "no file" into the sentinel that
// says there is no key, and refusing a file that is not a seed of the
// signer's suite.
func (s *Signer) load(path string) (*mldsa.PrivateKey, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the key path the caller names
	if errors.Is(err, fs.ErrNotExist) {
		return nil, domain.NoSigningKey(nil, "no %s key at %s", s.suite, path)
	}
	if err != nil {
		return nil, domain.SecretsError(err, "cannot read the signing key at %s", path)
	}
	defer clear(raw)
	suite, seed, err := decodeSeed(raw)
	if err != nil {
		return nil, domain.SecretsError(nil, "%s is not an ML-DSA key file: %s", path, err).
			WithHint("a key file is one line, `mldsa65-seed:<base64>` or `mldsa87-seed:<base64>`")
	}
	defer clear(seed)
	if suite != s.suite {
		return nil, domain.SecretsError(nil, "the key at %s is an %s key, and this signs with %s",
			path, suite, s.suite)
	}
	params, err := parameters(suite)
	if err != nil {
		return nil, err
	}
	sk, err := mldsa.NewPrivateKey(params, seed)
	if err != nil {
		return nil, domain.SecretsError(err, "cannot read the signing key at %s", path)
	}
	return sk, nil
}

// decodeSeed reads a key file's one line, ended by a newline or not.
func decodeSeed(raw []byte) (domain.SignatureSuite, []byte, error) {
	line := strings.TrimSuffix(string(raw), "\n")
	name, encoded, ok := strings.Cut(line, seedSuffix)
	suite := domain.SignatureSuite(name)
	if _, err := parameters(suite); !ok || err != nil {
		return "", nil, errors.New("it does not start with `mldsa65-seed:` or `mldsa87-seed:`")
	}
	// The decoder skips line breaks, so a seed split over lines would
	// otherwise read as one.
	if strings.ContainsAny(encoded, " \t\r\n") {
		return "", nil, errors.New("it is not one line")
	}
	seed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(seed) != mldsa.PrivateKeySize {
		return "", nil, fmt.Errorf("its seed is not %d bytes of base64", mldsa.PrivateKeySize)
	}
	return suite, seed, nil
}

func publicOf(suite domain.SignatureSuite, sk *mldsa.PrivateKey) domain.PublicKey {
	return domain.PublicKey{Suite: suite, Bytes: sk.PublicKey().Bytes()}
}

func parameters(suite domain.SignatureSuite) (mldsa.Parameters, error) {
	switch suite {
	case domain.SuiteMLDSA65:
		return mldsa.MLDSA65(), nil
	case domain.SuiteMLDSA87:
		return mldsa.MLDSA87(), nil
	}
	return mldsa.Parameters{}, domain.ValidationError(nil, "%q is not an ML-DSA suite", string(suite))
}
