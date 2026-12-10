package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	"github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	"github.com/morzecrew/morzer/internal/adapters/verify/checksum"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// releaseSignReport is what `release sign` wrote, and the `--json` shape.
type releaseSignReport struct {
	Root       string      `json:"root"`
	Written    []string    `json:"written"`
	Signatures []signedKey `json:"signatures"`
	DryRun     bool        `json:"dry_run,omitempty"`
}

// signedKey names a key that signed: its suite and its id.
type signedKey struct {
	File  string                `json:"file"`
	Suite domain.SignatureSuite `json:"suite"`
	KeyID string                `json:"key_id"`
}

func newReleaseSignCommand(app *App) *cobra.Command {
	var keyPaths []string
	cmd := &cobra.Command{
		Use:   "sign <bundle-dir>",
		Short: "Sign a built bundle with your post-quantum key, and with minisign's",
		Long: "Writes PQSUMS, a second checksum list of every file but the lists and\n" +
			"their signatures, then PQSUMS.sigs, ML-DSA signatures over it, then\n" +
			"SHA256SUMS again, now listing both, and last SHA256SUMS.minisig when a\n" +
			"minisign key is given. A manager before 0.24 checksums the two new\n" +
			"files like any other and reads the bundle as it always has.\n\n" +
			"Run it after `release build`, on the tree it built: a bundle whose\n" +
			"SHA256SUMS does not match its files is refused. Without a minisign\n" +
			"key, a bundle already carrying SHA256SUMS.minisig is refused, since\n" +
			"the new list would leave that signature over the old one; without\n" +
			"one, sign SHA256SUMS by hand afterwards.\n\n" +
			"--key is given once per key, and each file says which kind it is: a\n" +
			"minisign secret key, unencrypted, or an ML-DSA key from `release key\n" +
			"generate`. One ML-DSA key or more is needed. The result is verified\n" +
			"with the keys' public halves before the command returns, and a\n" +
			"refusal puts every file back as it was.",
		Example: "  morzer release sign ./bundle --key ./release.mldsa65.key --key ./release.key",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := args[0]
			if len(keyPaths) == 0 {
				return domain.Usage("release sign needs --key, your ML-DSA key").
					WithHint("`morzer release key generate ./release.mldsa65.key` makes one")
			}
			ctx := cmd.Context()
			keys, err := loadVendorKeys(ctx, keyPaths)
			if err != nil {
				return err
			}
			if len(keys.pq) == 0 {
				return domain.Usage("release sign needs an ML-DSA key, and %s names only a minisign one",
					strings.Join(keyPaths, ", ")).
					WithHint("`morzer release key generate ./release.mldsa65.key` makes one")
			}

			if _, err := release.Load(dir); err != nil {
				return err
			}
			if err := checkBuilt(dir); err != nil {
				return err
			}
			if err := release.CheckSignable(dir, keys.minisign != nil); err != nil {
				return err
			}

			report := releaseSignReport{
				Root:    dir,
				Written: []string{ports.PQSumsFileName, ports.PQSignatureFileName, ports.SumsFileName},
				DryRun:  app.Flags.dryRun,
			}
			if keys.minisign != nil {
				report.Written = append(report.Written, ports.SignatureFileName)
			}
			if app.Flags.dryRun {
				report.Signatures = keys.named()
				app.finish(ops.Result{Summary: releaseSignSummary(report, keys), Data: report})
				return nil
			}

			putBack, err := putBackOnRefusal(dir, report.Written...)
			if err != nil {
				return err
			}
			// The timestamp and file minisign's own CLI writes, so the
			// signature reads as one made by hand would.
			comment := fmt.Sprintf("timestamp:%d\tfile:%s\thashed", time.Now().Unix(), ports.SumsFileName)
			if _, err := release.Sign(ctx, dir, keys.suiteSigners(), keys.classic(), comment); err != nil {
				return putBack(err)
			}
			// Verified as `release verify --signing-key` would, with every
			// key that signed: what is written is what a vendor's CI and a
			// customer's manager will check.
			expect := ports.Expectation{PublicKeys: keys.publicLines(), Required: true, Authoring: true}
			if err := app.Deps.Verifier.Verify(ctx, ports.BundlePath(dir), expect); err != nil {
				return putBack(err)
			}
			if keys.minisign != nil {
				if _, err := checkShippedKey(app, dir); err != nil {
					return putBack(err)
				}
			}
			report.Signatures = keys.named()
			app.finish(ops.Result{Summary: releaseSignSummary(report, keys), Data: report})
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&keyPaths, "key", nil,
		"a key to sign with: an ML-DSA key from 'release key generate', or the minisign secret key, "+
			"unencrypted; repeat for each")
	return cmd
}

// checkBuilt refuses a bundle whose SHA256SUMS is missing or does not match
// its files, with PQSUMS when there is one: what is signed must be what
// `release build` checked.
func checkBuilt(dir string) error {
	sums := filepath.Join(dir, ports.SumsFileName)
	if _, err := os.Lstat(sums); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return domain.ValidationError(domain.ErrNotFound, "the bundle has no %s to sign", ports.SumsFileName).
				WithHint("run `morzer release build %s` first", dir)
		}
		return domain.ValidationError(err, "cannot read %s", sums)
	}
	if err := checksum.VerifySumsFile(dir); err != nil {
		return domain.AsError(err).WithHint("run `morzer release build %s` again, then sign", dir)
	}
	return nil
}

func releaseSignSummary(r releaseSignReport, keys vendorKeys) string {
	verb := "signed"
	if r.DryRun {
		verb = "would sign"
	}
	by := make([]string, 0, len(r.Signatures))
	for _, s := range r.Signatures {
		by = append(by, fmt.Sprintf("%s %s", s.Suite, s.KeyID))
	}
	summary := fmt.Sprintf("%s %s with %s", verb, r.Root, strings.Join(by, " and "))
	if keys.minisign == nil {
		summary += fmt.Sprintf("; %s carries no minisign signature: sign it with `minisign -Sm %s`",
			ports.SumsFileName, filepath.Join(r.Root, ports.SumsFileName))
	}
	return summary
}

// vendorKeys are the keys a vendor's `--key` flags named, sorted by kind.
type vendorKeys struct {
	minisign    *signer.Signer
	minisignPub ports.PublicSigningKey
	minisignAt  string

	pq    []*mldsa.Signer
	pqPub []domain.PublicKey
	pqAt  []string
}

// loadVendorKeys reads each key file, its first line saying which kind it is
// (RFC 0078 P3, D9): a minisign secret key, of which there may be one, or an
// ML-DSA seed, of which there may be as many as a signature file holds.
func loadVendorKeys(ctx context.Context, paths []string) (vendorKeys, error) {
	var keys vendorKeys
	for _, path := range paths {
		suite, err := keyFileSuite(path)
		if err != nil {
			return vendorKeys{}, err
		}
		if suite == domain.SuiteMinisign {
			if keys.minisign != nil {
				return vendorKeys{}, domain.Usage("--key names two minisign keys, %s and %s", keys.minisignAt, path).
					WithHint("a bundle's SHA256SUMS.minisig and an index's signature hold one; pass one minisign key")
			}
			s := signer.New(path, "vendor")
			pub, err := s.PublicKey(ctx)
			if err != nil {
				return vendorKeys{}, vendorKeyError(err, path)
			}
			keys.minisign, keys.minisignPub, keys.minisignAt = s, pub, path
			continue
		}
		s := mldsa.New(path, suite)
		pub, err := s.PublicKeys(ctx)
		if err != nil {
			return vendorKeys{}, vendorKeyError(err, path)
		}
		keys.pq = append(keys.pq, s)
		keys.pqPub = append(keys.pqPub, pub...)
		keys.pqAt = append(keys.pqAt, path)
	}
	if len(keys.pq) > domain.MaxSignatureEntries {
		return vendorKeys{}, domain.Usage("--key names %d ML-DSA keys, and a signature file holds %d",
			len(keys.pq), domain.MaxSignatureEntries)
	}
	return keys, nil
}

// keyFileSuite reads the first line of the key file at path, which says what
// it holds: minisign's `untrusted comment:` header, or an ML-DSA seed's
// `<suite>-seed:` prefix. It reads no further, so a wrong path is not read
// whole.
func keyFileSuite(path string) (domain.SignatureSuite, error) {
	f, err := os.Open(path) //nolint:gosec // the key path the vendor names
	if errors.Is(err, fs.ErrNotExist) {
		return "", domain.Usage("no key at %s", path).
			WithHint("`morzer release key generate %s` makes an ML-DSA key there", path)
	}
	if err != nil {
		return "", domain.SecretsError(err, "cannot read the key at %s", path)
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, 32)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", domain.SecretsError(err, "cannot read the key at %s", path)
	}
	line := string(head[:n])
	if strings.HasPrefix(line, "untrusted comment:") {
		return domain.SuiteMinisign, nil
	}
	for _, suite := range []domain.SignatureSuite{domain.SuiteMLDSA65, domain.SuiteMLDSA87} {
		if strings.HasPrefix(line, string(suite)+"-seed:") {
			return suite, nil
		}
	}
	return "", domain.SecretsError(nil, "%s is neither a minisign secret key nor an ML-DSA key", path).
		WithHint("a minisign secret key starts `untrusted comment:`; " +
			"an ML-DSA key from `release key generate` starts `mldsa65-seed:`")
}

// vendorKeyError puts a key the signers cannot use in a vendor's terms. The
// signers' own hints are an installation's, which mints its key at `init`.
func vendorKeyError(err error, path string) error {
	if errors.Is(err, domain.ErrNoSigningKey) {
		return domain.Usage("no key at %s", path)
	}
	return domain.AsError(err).WithHint("a minisign key with a password signs by hand, " +
		"as the publishing guide shows; an ML-DSA key is the file `release key generate` wrote")
}

func (k vendorKeys) suiteSigners() []ports.SuiteSigner {
	out := make([]ports.SuiteSigner, 0, len(k.pq))
	for _, s := range k.pq {
		out = append(out, s)
	}
	return out
}

// classic is the minisign signer, or a nil interface when there is none.
func (k vendorKeys) classic() ports.Signer {
	if k.minisign == nil {
		return nil
	}
	return k.minisign
}

// publicLines are the public halves, as `--signing-key` takes them.
func (k vendorKeys) publicLines() []string {
	var out []string
	if k.minisign != nil {
		out = append(out, k.minisignPub.Line)
	}
	for _, pub := range k.pqPub {
		out = append(out, pub.String())
	}
	return out
}

// named lists the keys by file, suite and id, the post-quantum ones first,
// in the order their signatures are written.
func (k vendorKeys) named() []signedKey {
	out := make([]signedKey, 0, len(k.pq)+1)
	for i, pub := range k.pqPub {
		out = append(out, signedKey{File: k.pqAt[i], Suite: pub.Suite, KeyID: pub.ID()})
	}
	if k.minisign != nil {
		out = append(out, signedKey{File: k.minisignAt, Suite: domain.SuiteMinisign, KeyID: k.minisignPub.KeyID})
	}
	return out
}
