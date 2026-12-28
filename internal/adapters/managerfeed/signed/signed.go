// Package signed implements ports.ManagerUnpacker: it decides whether a
// downloaded manager release is one this project published, and only then
// hands out the binary inside it (RFC 0046 §5.3).
//
// The key is a copy of `morzer.pub` compiled into the binary, the one
// `install.sh` embeds, and it is the only key: no flag, setting or environment
// variable replaces it or makes the signature optional (decision 6). A test
// asserts the copy is the repository's file byte for byte. The signature is
// checked in-process, so unlike `install.sh` this needs no `minisign` tool and
// has no branch that skips it.
package signed

import (
	"archive/zip"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	gominisign "github.com/jedisct1/go-minisign"

	"github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

//go:embed morzer.pub
var releaseKey string

// ReleaseKey is `morzer.pub`, the key the release pipeline signs with. A
// string, and unexported behind this, so nothing in the program can change
// the key a self-update trusts.
func ReleaseKey() string { return releaseKey }

//go:embed morzer.mldsa87.pub
var rootKey string

// root is `morzer.mldsa87.pub`, the manager's post-quantum root, compiled in
// beside `morzer.pub` and, like it, replaced by nothing (RFC 0078 P2,
// decision 4). A test parses it, so a copy that does not parse never ships.
var root = func() domain.PublicKey {
	key, err := domain.ParsePublicKey(rootKey)
	if err != nil {
		panic("morzer.mldsa87.pub: " + err.Error())
	}
	return key
}()

// RootKey is the post-quantum root a release's signature set is verified
// against, the caller's own copy. Nothing requires a set until P4: one absent
// changes nothing, and one present is refused when it carries ML-DSA-87
// signatures none of which verify against the root.
func RootKey() domain.PublicKey {
	return domain.PublicKey{Suite: root.Suite, Bytes: slices.Clone(root.Bytes)}
}

// versionTimeout bounds asking a binary its version, which reads no state.
const versionTimeout = 30 * time.Second

// proofTimeout bounds a binary's proof. The proof bounds itself at 5 minutes
// and answers then; this ends one that does not. A variable for the test.
var proofTimeout = 5*time.Minute + 30*time.Second

// Bounds on what a `--from` directory can hand this package, which reads it
// before anything in it is verified. A release's SHA256SUMS is a few lines and
// its archive a few tens of megabytes.
const (
	maxSums      = 1 << 20
	maxSignature = 64 << 10
	maxArchive   = 256 << 20
)

// Unpacker verifies manager releases against one key.
type Unpacker struct {
	key    string
	runner exec.Runner

	// roots are the ML-DSA keys a release's signature set is verified
	// against: RootKey, in every build but a test's.
	roots []domain.PublicKey

	// goos is the platform whose archive is read: this binary's, in every
	// build but a test's.
	goos string
}

// New verifies against ReleaseKey and RootKey.
func New(runner exec.Runner) *Unpacker { return ForKey(releaseKey, runner, root) }

// ForKey verifies against another key, and roots in place of RootKey, which is
// what tests sign with. Nothing outside tests calls it: decision 6 is that a
// self-update trusts the one key this binary was built with.
func ForKey(key string, runner exec.Runner, roots ...domain.PublicKey) *Unpacker {
	return &Unpacker{key: key, runner: runner, roots: roots, goos: runtime.GOOS}
}

var _ ports.ManagerUnpacker = (*Unpacker)(nil)

// Keys implements ports.ManagerUnpacker.
func (u *Unpacker) Keys() []string {
	keys := []string{strings.TrimSpace(lastLine(u.key))}
	for _, root := range u.roots {
		keys = append(keys, root.String())
	}
	return keys
}

// Target implements ports.ManagerUnpacker.
func (u *Unpacker) Target(dir string) (domain.Version, error) {
	lines, err := sums(dir)
	if err != nil {
		return domain.Version{}, err
	}
	suffix := "_" + u.goos + "_" + runtime.GOARCH + ports.ManagerArchiveExt(u.goos)
	var found []domain.Version
	for name := range lines {
		middle, ok := strings.CutPrefix(name, "morzer_")
		if !ok {
			continue
		}
		if middle, ok = strings.CutSuffix(middle, suffix); !ok {
			continue
		}
		// Build metadata compares equal to the release it decorates, so a
		// name carrying it does not say which release it is.
		if v, err := domain.ParseVersion(middle); err == nil && v.Metadata() == "" && u.archive(v) == name {
			found = append(found, v)
		}
	}
	switch len(found) {
	case 0:
		return domain.Version{}, domain.ValidationError(nil,
			"%s names no morzer archive for %s/%s", filepath.Join(dir, ports.SumsFileName), u.goos, runtime.GOARCH).
			WithHint("download the release's morzer_<version>%s, %s and %s into one directory",
				suffix, ports.SumsFileName, ports.SignatureFileName)
	case 1:
		return found[0], nil
	default:
		return domain.Version{}, domain.ValidationError(nil,
			"%s names more than one morzer archive for %s/%s, so it is not one release's",
			filepath.Join(dir, ports.SumsFileName), u.goos, runtime.GOARCH).
			WithHint("use the %s published with the release", ports.SumsFileName)
	}
}

// Unpack implements ports.ManagerUnpacker.
func (u *Unpacker) Unpack(ctx context.Context, dir string, v domain.Version, dst string) error {
	// Read once, and the bytes the signature covers are the bytes the
	// archive is checked against: dir may be one somebody else can write.
	signed, err := u.verifiedSums(dir)
	if err != nil {
		return err
	}

	archive := u.archive(v)
	// The archive's own line, never the whole file: SHA256SUMS covers every
	// platform's archive, and only this one was fetched.
	want, ok := parseSums(signed)[archive]
	if !ok {
		return domain.ValidationError(nil, "%s has no line for %s", ports.SumsFileName, archive).
			WithHint("the release does not carry an archive for %s/%s", u.goos, runtime.GOARCH)
	}

	work, err := os.MkdirTemp("", "morzer-self-update-")
	if err != nil {
		return domain.Internal(err, "cannot make a directory to unpack %s into", archive)
	}
	defer func() { _ = os.RemoveAll(work) }()

	// Copied before it is checked, for the same reason: what is unpacked is
	// the copy that was checked, not whatever is in dir by then.
	private := filepath.Join(work, archive)
	if err := copyFile(filepath.Join(dir, archive), private, 0o600, maxArchive); err != nil {
		return err
	}
	if err := interrupted(ctx); err != nil {
		return err
	}
	got, err := atomicfs.DigestFile(private)
	if err != nil {
		return err
	}
	if !atomicfs.SameDigest(got, want) {
		return domain.ValidationError(domain.ErrDigestMismatch, "%s does not match its line in %s", archive, ports.SumsFileName).
			WithHint("do not install it; download the release again from https://github.com/morzecrew/morzer/releases")
	}

	if err := interrupted(ctx); err != nil {
		return err
	}
	unpacked := filepath.Join(work, "unpacked")
	binary := filepath.Join(unpacked, "morzer")
	if u.goos == "windows" {
		binary += ".exe"
		err = unzipOne(private, filepath.Base(binary), binary, maxArchive)
	} else {
		err = atomicfs.ExtractTarZst(private, unpacked, atomicfs.DefaultExtractLimits())
	}
	if err != nil {
		return err
	}
	if _, err := os.Stat(binary); err != nil {
		return domain.ValidationError(err, "the archive does not contain a morzer binary")
	}
	return copyFile(binary, dst, 0o755, maxArchive)
}

func (u *Unpacker) archive(v domain.Version) string {
	return ports.ManagerArchiveFor(v, u.goos, runtime.GOARCH)
}

// unzipOne writes the entry of the zip at src named name, at the archive's
// top level, to dst, no larger than any release file. Only that entry is read:
// the binary is the one file the manager needs from its archive.
func unzipOne(src, name, dst string, limit int64) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return domain.ValidationError(err, "%s is not a zip archive", filepath.Base(src))
	}
	defer func() { _ = zr.Close() }()
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		in, err := f.Open()
		if err != nil {
			return domain.ValidationError(err, "cannot read %s in %s", name, filepath.Base(src))
		}
		defer func() { _ = in.Close() }()
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return domain.Internal(err, "cannot make a directory to unpack into")
		}
		return writeBounded(in, dst, 0o600, limit, name)
	}
	return nil
}

// verifiedSums reads SumsFileName and checks SignatureFileName over it with
// the one key. Never skipped: a release without a signature is refused.
func (u *Unpacker) verifiedSums(dir string) ([]byte, error) {
	key, err := gominisign.NewPublicKey(strings.TrimSpace(lastLine(u.key)))
	if err != nil {
		return nil, domain.Internal(err, "the release key this binary carries does not parse")
	}
	sigPath := filepath.Join(dir, ports.SignatureFileName)
	encoded, err := readBounded(sigPath, "the signature at "+sigPath, maxSignature)
	if err != nil {
		return nil, domain.AsError(err).WithHint("a release carries %s beside %s; a self-update never installs without it",
			ports.SignatureFileName, ports.SumsFileName)
	}
	sig, err := gominisign.DecodeSignature(string(encoded))
	if err != nil {
		return nil, domain.ValidationError(err, "cannot read the signature at %s", sigPath).
			WithHint("a release carries %s beside %s; a self-update never installs without it",
				ports.SignatureFileName, ports.SumsFileName)
	}
	sumsPath := filepath.Join(dir, ports.SumsFileName)
	signed, err := readBounded(sumsPath, sumsPath, maxSums)
	if err != nil {
		return nil, err
	}
	if ok, err := key.Verify(signed, sig); !ok || err != nil {
		return nil, domain.ValidationError(domain.ErrValidation,
			"%s is not signed by the key this manager carries", ports.SumsFileName).
			WithHint("do not install it. The release was signed by a different key, or the files were " +
				"changed; check the release page before installing anything: https://github.com/morzecrew/morzer/releases")
	}
	if err := u.checkSignatureSet(dir, signed); err != nil {
		return nil, err
	}
	return signed, nil
}

// checkSignatureSet judges the release's post-quantum signature set over the
// same bytes the minisign signature covered (RFC 0078 D2, D13). Absent, it
// changes nothing; present, a malformed set, or one carrying signatures of a
// root's suite none of which verify against it, refuses the release.
func (u *Unpacker) checkSignatureSet(dir string, sums []byte) error {
	path := filepath.Join(dir, ports.ManagerSignaturesFileName)
	raw, err := ReadSignatureSet(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	}
	if _, err := CheckSignatureSet(sums, raw, u.roots...); err != nil {
		return domain.AsError(err).WithHint("do not install it; check the release page before installing anything: " +
			"https://github.com/morzecrew/morzer/releases")
	}
	return nil
}

// CheckSignatureSet judges raw, a release's `SHA256SUMS.sigs`, over sums
// against roots, as a self-update does, and returns what each suite came to.
// tools/rootkey runs it on the set it signed, so a set that would refuse the
// release is never written, and on a draft's set before it is published.
func CheckSignatureSet(sums, raw []byte, roots ...domain.PublicKey) ([]domain.SuiteCoverage, error) {
	entries, err := domain.ParseSignatureFile(ports.ManagerSignaturesFileName, raw, domain.PurposeManager)
	if err != nil {
		return nil, err
	}
	results := mldsa.CheckSet(sums, domain.PurposeManager, entries, roots)
	return domain.JudgeSignatureSet(ports.ManagerSignaturesFileName, domain.PurposeManager, entries, roots, results, false)
}

// Version implements ports.ManagerUnpacker.
func (u *Unpacker) Version(ctx context.Context, path string) (domain.Version, error) {
	res, err := u.runner.Run(ctx, exec.Command{
		Argv:          []string{path, "version", "--json"},
		Timeout:       versionTimeout,
		CaptureOutput: true,
	})
	if err != nil {
		return domain.Version{}, domain.ValidationError(err, "%s does not run on this machine", path)
	}
	var out struct {
		Data struct {
			Version string `json:"version"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(res.Stdout), &out); err != nil {
		return domain.Version{}, domain.ValidationError(err, "%s does not answer `version --json`", path)
	}
	v, err := domain.ParseVersion(out.Data.Version)
	if err != nil {
		return domain.Version{}, domain.ValidationError(err, "%s reports %q, which is not a release version", path, out.Data.Version)
	}
	return v, nil
}

// Prove implements ports.ManagerUnpacker.
func (u *Unpacker) Prove(ctx context.Context, path, root string) ([]ports.InstallationProof, error) {
	argv := []string{path, "manager-proof", "--json"}
	if root != "" {
		argv = append(argv, "--root", root)
	}
	res, err := u.runner.Run(ctx, exec.Command{Argv: argv, Timeout: proofTimeout, CaptureOutput: true})
	if err != nil {
		// Never path: it is a temporary name, gone before anyone reads this.
		return nil, domain.ValidationError(err, "the new morzer did not prove that it can carry on from this machine's state")
	}
	var out struct {
		Data struct {
			Installations []ports.InstallationProof `json:"installations"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(res.Stdout), &out); err != nil {
		return nil, domain.ValidationError(err, "the new morzer does not answer `manager-proof --json`")
	}
	return out.Data.Installations, nil
}

// sums reads dir's SumsFileName, unverified, which is enough to name a
// version that Unpack then verifies.
func sums(dir string) (map[string]string, error) {
	path := filepath.Join(dir, ports.SumsFileName)
	data, err := readBounded(path, path, maxSums)
	if err != nil {
		return nil, err
	}
	return parseSums(data), nil
}

// ReadSums reads a release's SHA256SUMS within the bound a self-update
// reads it with.
func ReadSums(path string) ([]byte, error) {
	return readBounded(path, path, maxSums)
}

// ReadSignatureSet reads a release's SHA256SUMS.sigs within the bound a
// self-update reads it with.
func ReadSignatureSet(path string) ([]byte, error) {
	return readBounded(path, "the signature set at "+path, domain.MaxSignatureFileSize)
}

// readBounded reads a file no larger than limit; what names it in an error.
func readBounded(path, what string, limit int64) ([]byte, error) {
	f, err := os.Open(path) // the release directory this command was given
	if err != nil {
		return nil, domain.ValidationError(err, "cannot read %s", what)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	switch {
	case err != nil:
		return nil, domain.ValidationError(err, "cannot read %s", what)
	case int64(len(data)) > limit:
		return nil, domain.ValidationError(nil, "%s is larger than any release's, %d bytes", what, limit)
	}
	return data, nil
}

// parseSums reads `sha256sum` output as name to digest.
func parseSums(data []byte) map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		// "<hash>  <name>" in text mode, "<hash> *<name>" in binary mode.
		out[strings.TrimPrefix(fields[1], "*")] = fields[0]
	}
	return out
}

// interrupted stops between the stages of unpacking once the command is
// cancelled or out of time; each stage is bounded, the whole is not.
func interrupted(ctx context.Context) error {
	// Read once: a cancellation landing between two reads would be
	// reported as running out of time.
	err := ctx.Err()
	switch {
	case errors.Is(err, context.Canceled):
		return domain.Interrupted("the self-update was cancelled")
	case err != nil:
		return domain.ValidationError(err, "the self-update ran out of time")
	}
	return nil
}

// lastLine is the key line of a `.pub` file, past its untrusted comment.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

// copyFile writes src, no larger than limit, to dst, which must not exist,
// and syncs it.
func copyFile(src, dst string, mode os.FileMode, limit int64) error {
	in, err := os.Open(src) // a release file this command was given, or one this package unpacked
	if err != nil {
		return domain.ValidationError(err, "cannot read %s", src)
	}
	defer func() { _ = in.Close() }()
	return writeBounded(in, dst, mode, limit, src)
}

// writeBounded writes r, no larger than limit, to dst, which must not exist,
// and syncs it; src names what r reads, for a message.
func writeBounded(in io.Reader, dst string, mode os.FileMode, limit int64, src string) error {
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode) // the binary is an executable, which is the point
	if err != nil {
		return domain.Internal(err, "cannot write %s", dst)
	}
	// The umask applied to the mode above; a root shell's 077 would leave a
	// manager nobody else can run.
	if err := out.Chmod(mode); err != nil {
		_ = out.Close()
		return domain.Internal(err, "cannot set the mode of %s", dst)
	}
	n, err := io.Copy(out, io.LimitReader(in, limit+1))
	if err != nil {
		_ = out.Close()
		return domain.Internal(err, "cannot write %s", dst)
	}
	if n > limit {
		_ = out.Close()
		return domain.ValidationError(nil, "%s is larger than any release file, %d bytes", src, limit)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return domain.Internal(err, "cannot write %s", dst)
	}
	return out.Close()
}
