package atomicfs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
)

// randomSuffix names temporary files. crypto/rand rather than math/rand
// because these land in shared directories where a predictable name is a
// symlink-attack invitation.
func randomSuffix() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// rand.Read does not fail on any supported platform; if it
		// somehow did, a constant suffix still works because creation
		// uses O_EXCL and would simply retry at a higher level.
		return "fallback"
	}
	return hex.EncodeToString(b[:])
}

// ExtractLimits bounds what may come out of an archive or a copied tree.
// Without them, a bundle can exhaust the disk or the inode table before
// anything validates it.
type ExtractLimits struct {
	// MaxEntries bounds the entries an archive holds and, apart from
	// them, the files and directories extraction makes. A directory
	// counts once, whether the archive lists it or only implies it as an
	// entry's parent (#577), as CopyTree counts a tree's.
	MaxEntries   int
	MaxTotalSize int64
	MaxFileSize  int64

	// FirstEntry, when set, is the archive entry that must come first, and
	// Budget reads a declared uncompressed size out of its bytes.
	//
	// Together they turn ExtractTarZst from an extractor of arbitrary
	// archives into an extractor of *release bundles*, which is the only
	// thing it is used for -- but the knowledge of what a release bundle's
	// manifest is called and how to parse it belongs to the release
	// package, which depends on this one. Passing it in is what keeps the
	// dependency pointing the one way it can.
	//
	// Budget returns the declared size, or 0 for a manifest that declares
	// none. An error refuses the archive: a manifest this cannot read is
	// not one whose budget can be trusted.
	FirstEntry string
	Budget     func(manifest []byte) (int64, error)
}

// DefaultExtractLimits are generous for a real product bundle and still far
// below what it takes to fill a disk.
//
// They are also what a bundle carrying container images cannot live within: a
// single `postgres` layout is 115 M with a 110 M dominant blob, and a
// self-contained stack lands in the low gigabytes. Such a bundle raises its own
// ceiling by declaring `bundle.uncompressed_size`, bounded by the hard caps
// below -- see negotiateLimits.
func DefaultExtractLimits() ExtractLimits {
	return ExtractLimits{
		MaxEntries:   20_000,
		MaxTotalSize: 2 << 30, // 2 GiB
		MaxFileSize:  1 << 30, // 1 GiB
	}
}

// Hard caps on what a declared budget may ask for.
//
// Extraction happens *before* the signature is verified, so these limits are
// the only thing standing between a hostile archive and the disk, and the
// signature cannot be the mitigation because it is checked afterwards. A
// declaration read out of those same unverified bytes may therefore only ever
// *lower* the ceiling: an attacker who could raise it would simply declare
// whatever they needed.
//
// A bundle above these is refused and says so, which is the correct answer for
// a limit that exists to bound unverified input. Raising them is a change to
// the manager, made once, in the open -- not something a bundle can request.
const (
	HardMaxTotalSize = 50 << 30 // 50 GiB
	HardMaxFileSize  = 5 << 30  // 5 GiB
)

// CopyTree copies src into dst, refusing anything that is not a regular file
// or a directory.
//
// Symlinks, device nodes, sockets, and FIFOs are rejected rather than skipped:
// a bundle containing one is either broken or hostile, and copying "most of"
// such a bundle silently would produce a release that behaves differently from
// the one that was verified.
func CopyTree(src, dst string, limits ExtractLimits) error {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return domain.ValidationError(err, "cannot read source directory %s", src)
	}
	if !srcInfo.IsDir() {
		return domain.ValidationError(nil, "%s is not a directory", src)
	}
	if err := MkdirAll(dst, 0o755); err != nil {
		return err
	}

	root, err := OpenRoot(dst)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	// The read side is contained too. The walk decides "regular file" from
	// an lstat, and the copy opened the path again by name: a file swapped
	// for a symlink in between was followed, and the digest computed
	// afterwards blessed whatever came back.
	//
	// os.Root is not enough here. It refuses an *escape* and follows a
	// symlink that stays inside the tree, so a swapped entry pointing at
	// another file in the same bundle would still be opened as its target.
	// The descent below refuses a symlink at every component instead.
	srcDir, err := openDirNoFollow(src)
	if err != nil {
		return domain.ValidationError(err, "cannot read source directory %s", src)
	}
	defer closeDir(srcDir)

	var entries int
	var total int64

	walkErr := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return domain.Internal(err, "cannot walk %s", path)
		}
		rel, relErr := filepath.Rel(src, path)
		if relErr != nil {
			return domain.Internal(relErr, "cannot relativise %s", path)
		}
		if rel == "." {
			return nil
		}
		// The source tree is not the release (RFC 0014 decision 18).
		// The one production caller of this is the local bundle
		// source, so a
		// working copy staged from a directory would otherwise carry
		// `.git` onto the operator's disk as well as into a published
		// archive. Skipped before the entry is counted: a repository's
		// object store is exactly the thing that would spend the
		// bundle's entry budget on files no release contains.
		if domain.IsExcludedFromBundle(filepath.ToSlash(rel)) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		entries++
		if limits.MaxEntries > 0 && entries > limits.MaxEntries {
			return domain.ValidationError(nil,
				"bundle exceeds the entry limit of %d files", limits.MaxEntries).
				WithHint("this bundle is unusually large; verify it came from the vendor you expect")
		}

		switch {
		case d.IsDir():
			return mkdirAllIn(root, rel, 0o755)

		case d.Type()&fs.ModeSymlink != 0:
			return domain.ValidationError(nil,
				"bundle contains a symlink at %q, which is not allowed", rel).
				WithHint("release bundles must contain only regular files and directories")

		case !d.Type().IsRegular():
			return domain.ValidationError(nil,
				"bundle contains a non-regular file at %q (%s), which is not allowed", rel, d.Type())

		default:
			info, infoErr := d.Info()
			if infoErr != nil {
				return domain.Internal(infoErr, "cannot stat %s", path)
			}
			if limits.MaxFileSize > 0 && info.Size() > limits.MaxFileSize {
				return domain.ValidationError(nil,
					"bundle file %q is %d bytes, over the per-file limit of %d",
					rel, info.Size(), limits.MaxFileSize)
			}
			total += info.Size()
			if limits.MaxTotalSize > 0 && total > limits.MaxTotalSize {
				return domain.ValidationError(nil,
					"bundle exceeds the total size limit of %d bytes", limits.MaxTotalSize)
			}
			// The size walked is not the size read: a file can grow once
			// walked, so the copy itself is held to what is left.
			limit := int64(-1)
			if limits.MaxFileSize > 0 {
				limit = limits.MaxFileSize
			}
			if left := limits.MaxTotalSize - (total - info.Size()); limits.MaxTotalSize > 0 && (limit < 0 || left < limit) {
				limit = left
			}
			copied, err := copyFileIn(srcDir, root, rel, info.Mode().Perm(), limit)
			total += copied - info.Size()
			return err
		}
	})

	return walkErr
}

// copyFileIn copies rel and returns how many bytes it copied: at most limit,
// or any number when limit is negative.
func copyFileIn(srcDir dirHandle, root *os.Root, rel string, mode fs.FileMode, limit int64) (int64, error) {
	in, err := openFileNoFollow(srcDir, rel)
	if err != nil {
		if errors.Is(err, errSymlinkComponent) {
			return 0, domain.ValidationError(nil,
				"bundle contains a symlink at %q, which is not allowed", rel).
				WithHint("release bundles must contain only regular files and directories")
		}
		return 0, domain.Internal(err, "cannot open %s", rel)
	}
	defer func() { _ = in.Close() }()

	// Checked on the open descriptor rather than on the path, which is the
	// other half of the same race: what was walked and what was opened are
	// now provably the same file.
	info, err := in.Stat()
	if err != nil {
		return 0, domain.Internal(err, "cannot stat %s", rel)
	}
	if !info.Mode().IsRegular() {
		return 0, domain.ValidationError(nil,
			"bundle contains a non-regular file at %q (%s), which is not allowed",
			rel, info.Mode().Type())
	}

	if dir := filepath.Dir(rel); dir != "." {
		if err := mkdirAllIn(root, dir, 0o755); err != nil {
			return 0, err
		}
	}

	out, err := root.OpenFile(rel, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return 0, domain.Internal(err, "cannot create %s", rel)
	}
	var src io.Reader = in
	// One byte past the limit tells a file that grew from one that fits;
	// at the largest limit there is no byte past it to read.
	if limit >= 0 && limit < math.MaxInt64 {
		src = io.LimitReader(in, limit+1)
	}
	n, err := io.Copy(out, src)
	if err != nil {
		_ = out.Close()
		return n, domain.Internal(err, "cannot copy %s", rel)
	}
	if limit >= 0 && n > limit {
		_ = out.Close()
		return n, domain.ValidationError(nil,
			"bundle file %q grew past the size limits while it was copied", rel).
			WithHint("copy the bundle from somewhere nothing writes to it")
	}
	if err := chmodFile(out, filepath.Join(root.Name(), rel), mode); err != nil {
		_ = out.Close()
		return n, domain.Internal(err, "cannot set mode on %s", rel)
	}
	// Same reasoning as extractFile: the digest blesses what the cache
	// holds, so the bytes are flushed before anything promotes the tree.
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return n, domain.Internal(err, "cannot flush %s to disk", rel)
	}
	if err := out.Close(); err != nil {
		return n, domain.Internal(err, "cannot close %s", rel)
	}
	return n, nil
}

// errSymlinkComponent marks a path whose descent stopped at a symlink.
//
// The errno alone cannot say so: O_NOFOLLOW on the last component reports
// ELOOP, while O_NOFOLLOW|O_DIRECTORY on an intermediate one reports ENOTDIR --
// which is also what a regular file in the middle of a path reports. The
// descent asks, with a no-follow stat, and says which it was.
var errSymlinkComponent = errors.New("a path component is a symlink")

// treeEntry is one file DigestTree hashes.
type treeEntry struct {
	rel  string
	path string
	info fs.FileInfo
}

// treeEntries lists the regular files DigestTree covers, in sorted path order:
// every file under dir but those a bundle excludes. Anything else that is not
// a directory is refused.
func treeEntries(dir string) ([]treeEntry, error) {
	var entries []treeEntry
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return domain.Internal(err, "cannot walk %s", path)
		}
		if d.IsDir() {
			rel, relErr := filepath.Rel(dir, path)
			if relErr == nil && domain.IsExcludedFromBundle(filepath.ToSlash(rel)) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return domain.ValidationError(nil, "cannot digest non-regular file %s", path)
		}
		rel, relErr := filepath.Rel(dir, path)
		if relErr != nil {
			return domain.Internal(relErr, "cannot relativise %s", path)
		}
		// The same set the enumeration and the copy exclude. Found in
		// review: filtering what a bundle *contains* and not what it
		// *hashes* gives a bundle built in a working copy a digest its
		// own archive cannot reproduce, so a source and the release
		// extracted from it disagree about their identity.
		if domain.IsExcludedFromBundle(filepath.ToSlash(rel)) {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return domain.Internal(infoErr, "cannot stat %s", path)
		}
		entries = append(entries, treeEntry{rel: filepath.ToSlash(rel), path: path, info: info})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })
	return entries, nil
}

// TreeFingerprint summarises what a stat of each file DigestTree covers says:
// its path, size, modification time to the nanosecond and mode. Equal
// fingerprints of one directory mean DigestTree would very likely return the
// digest it did when the first was taken, at the cost of a stat per file
// rather than a read of every byte (#724). It cannot see a change that keeps
// a file's size and modification time, which takes root to make.
func TreeFingerprint(dir string) (string, error) {
	entries, err := treeEntries(dir)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, e := range entries {
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00%d\x00%o\x00", e.rel, e.info.Size(), e.info.ModTime().UnixNano(), e.info.Mode())
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// DigestTree computes a content digest over a directory tree.
//
// The digest covers every file's relative path, permission bits, and contents,
// hashed in sorted path order so it is stable across filesystems and machines.
// Paths are included because moving a file changes the release even when no
// byte of content does; the executable bit is included because whether a hook
// can run is part of what the bundle is.
func DigestTree(dir string) (string, error) {
	entries, err := treeEntries(dir)
	if err != nil {
		return "", err
	}

	h := sha256.New()
	for _, e := range entries {
		// The separators keep the hash unambiguous: without them, a file
		// named "a" with content "bc" and one named "ab" with content
		// "c" would hash identically.
		_, _ = h.Write([]byte(e.rel))
		_, _ = h.Write([]byte{0})
		// Only the executable bit is recorded. Group and world bits vary
		// with the umask of whoever unpacked the bundle, and folding
		// them in would make the digest depend on the unpacking
		// environment rather than on the bundle.
		if e.info.Mode().Perm()&0o100 != 0 {
			_, _ = h.Write([]byte("x"))
		}
		_, _ = h.Write([]byte{0})

		f, openErr := os.Open(e.path)
		if openErr != nil {
			return "", domain.Internal(openErr, "cannot open %s", e.path)
		}
		if _, copyErr := io.Copy(h, f); copyErr != nil {
			_ = f.Close()
			return "", domain.Internal(copyErr, "cannot read %s", e.path)
		}
		_ = f.Close()
		_, _ = h.Write([]byte{0})
	}

	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// MatchModes gives each file and directory under dst the permission bits of
// its counterpart under src, in place: the bits DigestTree leaves out, on a
// tree whose digest already matches. What dst lacks, or holds as another type,
// is left alone.
func MatchModes(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return domain.Internal(err, "cannot walk %s", path)
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return domain.Internal(err, "cannot relativise %s", path)
		}
		want, err := d.Info()
		if err != nil {
			return domain.Internal(err, "cannot stat %s", path)
		}
		target := filepath.Join(dst, rel)
		have, err := os.Lstat(target)
		if err != nil || have.Mode().Type() != want.Mode().Type() {
			return nil
		}
		// What the host checks a mode by: its bits, or on Windows the
		// access list it names, which bits that match do not show.
		if why, err := modeDiffers(target, have, want.Mode().Perm()); err != nil {
			return err
		} else if why == "" {
			return nil
		}
		err = os.Chmod(target, want.Mode().Perm())
		if err == nil {
			err = applyTemplate(target, want.Mode().Perm(), want.IsDir())
		}
		if err != nil {
			return domain.Internal(err, "cannot set the mode of %s", target)
		}
		return nil
	})
}

// DigestFile computes the SHA-256 of a single file.
func DigestFile(path string) (string, error) {
	return digestFile(path, func(r io.Reader) io.Reader { return r })
}

// DigestFileContext is DigestFile checking ctx before every read, so a
// cancelled caller stops within one read rather than hashing the rest of a
// large file (#672). The error then wraps the context's.
func DigestFileContext(ctx context.Context, path string) (string, error) {
	return digestFile(path, func(r io.Reader) io.Reader { return ctxReader{ctx, r} })
}

func digestFile(path string, wrap func(io.Reader) io.Reader) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", domain.Internal(err, "cannot open %s", path)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, wrap(f)); err != nil {
		return "", domain.Internal(err, "cannot read %s", path)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// ctxReader fails a read once ctx is done. Between reads, not during one: a
// read already blocked stays blocked.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// SameDigest compares two digests, tolerating a missing "sha256:" prefix on
// either side so a checksum pasted from `sha256sum` output compares equal to
// one the manager produced.
func SameDigest(a, b string) bool {
	norm := func(s string) string {
		s = strings.TrimSpace(strings.ToLower(s))
		if i := strings.IndexByte(s, ':'); i >= 0 {
			s = s[i+1:]
		}
		return s
	}
	na, nb := norm(a), norm(b)
	return na != "" && na == nb
}

// FingerprintSecret produces a short, non-reversible identifier for a secret
// value, so two installations can be compared without either printing one.
func FingerprintSecret(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])[:12]
}

// DirSize sums the regular files under a path. Used by doctor's disk checks.
func DirSize(path string) (int64, error) {
	var total int64
	err := filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // an unreadable subtree should not fail a diagnostic
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total, err
}
