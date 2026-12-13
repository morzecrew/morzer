package nativepayload

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

// Program is a copy of a `release:` program: the file, the directory it is in,
// and the digest of its bytes.
type Program struct {
	Path   string
	Root   string
	Digest string
}

// CopyProgram copies the release file at src under dir, keyed by its digest,
// as `<dir>/sha256-<hex>/<name>`, root's and 0755. A service runs the copy, not
// the release's file, since a release's root is pruned once no longer kept
// while launchd reads a plist only when it loads it (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, a
// release program and the release root). A copy already there is the
// postcondition; a new one is written under a staging name and renamed.
func CopyProgram(dir, src string) (Program, error) {
	out, err := ProgramAt(dir, src)
	if err != nil {
		return Program{}, err
	}
	sum, name, root, path := strings.TrimPrefix(out.Digest, "sha256:"), filepath.Base(src), out.Root, out.Path

	if err := atomicfs.MkdirAll(dir, 0o755); err != nil {
		return Program{}, err
	}
	if err := trusted(dir); err != nil {
		return Program{}, err
	}
	if have, err := fileDigest(path); err == nil && have == sum {
		return out, trusted(root)
	}

	staging, err := os.MkdirTemp(dir, ".staging-")
	if err != nil {
		return Program{}, domain.Internal(err, "cannot stage a copy of %s", src)
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if err := os.Chmod(staging, 0o755); err != nil { //nolint:gosec // a program's directory, which every service user reads
		return Program{}, domain.Internal(err, "cannot set %s to 0755", staging)
	}
	if err := copyFile(src, filepath.Join(staging, name), sum); err != nil {
		return Program{}, err
	}
	if err := os.Rename(staging, root); err == nil {
		return out, nil
	}
	// The digest's directory is there, from another copy of the same bytes
	// under another name: the file goes into it.
	if err := trusted(root); err != nil {
		return Program{}, err
	}
	if err := os.Rename(filepath.Join(staging, name), path); err != nil {
		return Program{}, domain.Internal(err, "cannot place the copy of %s", src)
	}
	return out, nil
}

// ProgramAt is where CopyProgram puts a copy of the release file at src under
// dir, read without writing anything.
func ProgramAt(dir, src string) (Program, error) {
	info, err := os.Lstat(src)
	if err != nil {
		return Program{}, domain.ValidationError(err, "cannot read the program %s", src)
	}
	if !info.Mode().IsRegular() {
		return Program{}, domain.ValidationError(nil, "the program %s is not a regular file", src)
	}
	sum, err := fileDigest(src)
	if err != nil {
		return Program{}, err
	}
	root := filepath.Join(dir, "sha256-"+sum)
	return Program{Path: filepath.Join(root, filepath.Base(src)), Root: root, Digest: "sha256:" + sum}, nil
}

func fileDigest(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // a release file, or a copy under the store
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", domain.Internal(err, "cannot read %s", path)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// copyFile writes src's bytes to dst at 0755, and refuses them unless their
// digest is still sum: a release file changed between the two reads is not
// the program the definition names.
func copyFile(src, dst, sum string) error {
	in, err := os.Open(src) //nolint:gosec // a release file
	if err != nil {
		return domain.ValidationError(err, "cannot read the program %s", src)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755) //nolint:gosec // a program, run by its service's user
	if err != nil {
		return domain.Internal(err, "cannot create %s", dst)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, h), in); err != nil {
		_ = out.Close()
		return domain.Internal(err, "cannot copy %s", src)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return domain.Internal(err, "cannot write %s", dst)
	}
	if err := out.Close(); err != nil {
		return domain.Internal(err, "cannot write %s", dst)
	}
	if hex.EncodeToString(h.Sum(nil)) != sum {
		return domain.ValidationError(nil, "the program %s changed while it was copied", src)
	}
	return os.Chmod(dst, 0o755) //nolint:gosec // a program, run by its service's user
}

// CollectPrograms removes each copy under dir whose digest keep does not
// hold, and any staging directory a copy left. A copy removed that a kept
// release still names is copied again from that release when it is next
// deployed.
func CollectPrograms(dir string, keep map[string]bool) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return domain.Internal(err, "cannot list %s", dir)
	}
	for _, e := range entries {
		hexSum, isCopy := strings.CutPrefix(e.Name(), "sha256-")
		staging := strings.HasPrefix(e.Name(), ".staging-")
		if (!isCopy || keep["sha256:"+hexSum]) && !staging {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return domain.Internal(err, "cannot remove %s", filepath.Join(dir, e.Name()))
		}
	}
	return nil
}
