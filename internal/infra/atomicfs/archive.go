package atomicfs

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/klauspost/compress/zstd"

	"github.com/morzecrew/morzer/internal/domain"
)

// TarZstExtensions are the archive suffixes recognised as a release bundle.
//
// Deliberately short. Every additional container format is another parser
// reading attacker-influenced bytes, and one is enough: zstd compresses a
// bundle of text and small binaries about as well as anything and decompresses
// faster than all of them.
var TarZstExtensions = []string{".tar.zst", ".tzst"}

// IsTarZst reports whether a path names a zstd-compressed tar archive.
func IsTarZst(path string) bool {
	lower := strings.ToLower(path)
	return slices.ContainsFunc(TarZstExtensions, func(ext string) bool {
		return strings.HasSuffix(lower, ext)
	})
}

// decoderMaxMemory bounds the zstd window a single frame may ask for.
//
// The format lets an archive declare its own window size, so without a cap a
// 200-byte file can make the decoder allocate gigabytes before a single byte is
// extracted -- a denial of service that never reaches the size limits below,
// because nothing has been written yet.
const decoderMaxMemory = 64 << 20

// ExtractTarZst extracts a zstd-compressed tar archive into dst.
//
// This is the largest attack surface in the manager: it reads a format chosen
// by whoever produced the bundle and writes files onto the host as root. Every
// rule CopyTree applies to a directory applies here, enforced by the same
// ExtractLimits and the same rejection of anything that is not a regular file
// or a directory -- restating them would mean two places to review and one of
// them going stale.
//
// The rules, and why each is not merely defensive:
//
//   - Extraction goes through an os.Root on dst, so `../etc/passwd` fails at
//     the syscall rather than at a string check somebody has to get right.
//   - Limits are enforced *during* the copy, not after. A decompression bomb
//     has to be refused while it is being written; discovering it once the disk
//     is full is discovering it too late.
//   - A declared entry size is a claim, not a fact. Copies are bounded by a
//     limited reader, so an archive whose header lies about a file's length
//     cannot write more than the limit permits.
//   - Symlinks, hardlinks, device nodes, FIFOs and sockets are refused rather
//     than skipped. A bundle containing one is broken or hostile, and
//     extracting "most of" it would produce a release that differs from the one
//     that was verified.
func ExtractTarZst(src, dst string, limits ExtractLimits) error {
	f, err := os.Open(src)
	if err != nil {
		return domain.ValidationError(err, "cannot open the archive %s", src)
	}
	defer func() { _ = f.Close() }()

	zr, err := zstd.NewReader(f, zstd.WithDecoderMaxMemory(decoderMaxMemory))
	if err != nil {
		return domain.ValidationError(err, "%s is not a valid zstd archive", src).
			WithHint("release archives are tar.zst; check the file was downloaded completely")
	}
	defer zr.Close()

	if err := MkdirAll(dst, 0o755); err != nil {
		return err
	}
	root, err := OpenRoot(dst)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	tr := tar.NewReader(zr)

	// The budget is read from the stream before the rest of it is
	// committed to. It cannot be read from the extracted tree, because
	// extracting the tree is what it bounds.
	negotiated := limits.FirstEntry != "" && limits.Budget != nil
	limits, err = negotiateLimits(tr, root, dst, src, limits)
	if err != nil {
		return err
	}

	rules := &tarRules{limits: limits, windows: windowsNames}
	if negotiated && rules.windows {
		// The manifest negotiation already wrote counts among the names
		// the rest may not fold onto.
		if err := rules.windowsName(limits.FirstEntry); err != nil {
			return err
		}
	}
	return rules.extract(tr, root, src)
}

// ExtractTarGzLayers extracts a native payload's gzip tar layers, in order,
// into dst (RFC 0074 §5.3).
//
// The release extractor's rules, shared rather than restated: the os.Root,
// the limits, and the refusal of links, device nodes, absolute paths and `..`.
// One budget spans the layers, since a limit a payload could reset by
// splitting itself in two would bound nothing. A payload only adds files, so
// two refusals are its own: a whiteout, which has nothing to remove, and a
// path two entries both write, unless both make it a directory.
//
// The caller checks each layer file against its digest first, so that the
// gzip and tar readers here see only bytes the release pins.
func ExtractTarGzLayers(layers []string, dst string, limits ExtractLimits) error {
	if err := MkdirAll(dst, 0o755); err != nil {
		return err
	}
	root, err := OpenRoot(dst)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	rules := &tarRules{limits: limits, payload: true, windows: windowsNames}
	for _, layer := range layers {
		if err := rules.extractGz(layer, root); err != nil {
			return err
		}
	}
	return nil
}

func (r *tarRules) extractGz(src string, root *os.Root) error {
	f, err := os.Open(src)
	if err != nil {
		return domain.ValidationError(err, "cannot open the layer %s", src)
	}
	defer func() { _ = f.Close() }()

	zr, err := gzip.NewReader(f)
	if err != nil {
		return domain.ValidationError(err, "%s is not a gzip layer", src)
	}
	defer func() { _ = zr.Close() }()

	return r.extract(tar.NewReader(zr), root, src)
}

// maxManifestSize bounds the one entry read before any limit is settled.
//
// A manifest is a few kilobytes; a megabyte is four hundred times generous.
// The bound exists because this read happens *before* the negotiated ceiling
// is known, so without it an archive could declare its budget in a file large
// enough to be the attack.
const maxManifestSize = 1 << 20

// negotiateLimits reads the archive's first entry and settles the ceiling.
//
// Three rules, and each of them is the answer to a way of getting this wrong:
//
//   - The first entry must be the one the caller named. RFC 0014 makes
//     `manifest.yaml` a property of the archive format precisely so this read
//     is possible, and an archive that does not honour it is **refused** rather
//     than quietly given the default ceiling. A fallback would make the
//     ordering advisory, and an advisory guarantee is one that decays.
//   - A declared budget may only *lower* the ceiling, never raise it past the
//     hard caps. The declaration is made by the same unverified bytes the
//     guard bounds.
//   - No declaration means the default ceiling, not "unbounded". A missing
//     field must never be the permissive reading of anything gating untrusted
//     bytes.
//
// The manifest entry is written out here as well as read, because the stream
// moves forward: rewinding a decompressor to re-read the first entry means
// decompressing it twice, and the caller wants that file on disk regardless.
func negotiateLimits(
	tr *tar.Reader, root *os.Root, dst, src string, limits ExtractLimits,
) (ExtractLimits, error) {
	if limits.FirstEntry == "" || limits.Budget == nil {
		return limits, nil
	}

	hdr, err := tr.Next()
	if errors.Is(err, io.EOF) {
		return limits, domain.ValidationError(nil, "%s contains no entries", src)
	}
	if err != nil {
		return limits, domain.ValidationError(err, "cannot read %s", src).
			WithHint("the archive is truncated or corrupt")
	}

	rel, err := archiveEntryPath(hdr.Name)
	if err != nil {
		return limits, err
	}
	if rel != limits.FirstEntry {
		// hdr.Name rather than the cleaned path: `tar -C dir .` -- the
		// commonest way to produce a wrong archive -- opens with "./",
		// which cleans to the empty string. Reporting that reads as
		// though the archive has a nameless first entry.
		return limits, domain.ValidationError(domain.ErrValidation,
			"%s does not begin with %s (its first entry is %.120q)",
			src, limits.FirstEntry, hdr.Name).
			WithHint("a release archive states its size in the manifest, which has to " +
				"arrive before the bytes it bounds. Repack it with " +
				"`morzer release archive`")
	}
	if hdr.Typeflag != tar.TypeReg {
		return limits, domain.ValidationError(domain.ErrValidation,
			"%s in %s is not a regular file", limits.FirstEntry, src)
	}
	if hdr.Size > maxManifestSize {
		return limits, domain.ValidationError(domain.ErrValidation,
			"%s in %s declares %d bytes, which is not a manifest",
			limits.FirstEntry, src, hdr.Size)
	}

	manifest, err := io.ReadAll(io.LimitReader(tr, maxManifestSize))
	if err != nil {
		return limits, domain.ValidationError(err, "cannot read %s from %s",
			limits.FirstEntry, src)
	}

	declared, err := limits.Budget(manifest)
	if err != nil {
		return limits, err
	}

	limits = clampToBudget(limits, declared)
	// Against the *effective* ceiling rather than the declaration: a bundle
	// declaring more than the hard cap can still only write up to the cap,
	// and demanding the declared figure be free would refuse an install that
	// would have succeeded.
	if err := checkFreeSpace(dst, limits, declared); err != nil {
		return limits, err
	}

	// Charged before it is written, so a declaration too small to hold its
	// own manifest is refused with nothing on disk.
	limits, err = chargeForManifest(limits, int64(len(manifest)))
	if err != nil {
		return limits, err
	}

	if err := writeManifestEntry(root, rel, manifest, hdr); err != nil {
		return limits, err
	}

	return limits, nil
}

// chargeForManifest deducts the already-extracted manifest from the budget.
//
// The subtlety that makes this worth its own function: the extractor reads a
// **non-positive limit as no limit at all**, so a subtraction that lands on
// zero converts an exhausted budget into an unlimited one. A bundle declaring
// one megabyte with a one-megabyte manifest would then have extracted every
// remaining entry unbounded -- twenty thousand of them, at the per-file
// ceiling, which is four orders of magnitude past what it declared.
//
// So an exhausted budget is not represented at all: a declaration that does not
// leave room for the rest of the archive is refused outright. That is the same
// rule the budget already carries -- an archive exceeding its own declaration
// is refused -- applied to the one entry that had to be read before the rule
// could be enforced.
func chargeForManifest(limits ExtractLimits, size int64) (ExtractLimits, error) {
	if limits.MaxTotalSize > 0 {
		if size >= limits.MaxTotalSize {
			return limits, domain.ValidationError(domain.ErrValidation,
				"the manifest alone is %s and the bundle declares %s in total",
				domain.ByteSize(size), domain.ByteSize(limits.MaxTotalSize)).
				WithHint("bundle.uncompressed_size is what the whole archive expands to, " +
					"including the manifest")
		}
		limits.MaxTotalSize -= size
	}
	if limits.MaxEntries > 0 {
		if limits.MaxEntries <= 1 {
			return limits, domain.ValidationError(domain.ErrValidation,
				"the archive may hold %d entries and the manifest is one of them",
				limits.MaxEntries)
		}
		limits.MaxEntries--
	}
	return limits, nil
}

// writeManifestEntry writes the one entry that was read before the limits were
// settled.
//
// Deliberately not WriteFileIn, which finishes with a directory fsync whose
// failure it propagates. That is right where it is used -- a state file whose
// directory entry never landed is a file that never existed -- and wrong here:
// every *other* entry in this archive is written by extractFile, which fsyncs
// the file and not its directory. Using the stricter helper for exactly one
// entry made a filesystem that cannot fsync a directory reject an otherwise
// valid bundle, and made the manifest the odd one out in its own extraction.
func writeManifestEntry(root *os.Root, rel string, data []byte, hdr *tar.Header) error {
	mode := normalizeArchiveMode(hdr.FileInfo().Mode())

	out, err := root.OpenFile(rel, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return domain.ValidationError(err, "cannot create %.120q from the archive", rel)
	}
	defer func() { _ = out.Close() }()

	if _, err := out.Write(data); err != nil {
		return domain.ValidationError(err, "cannot write %.120q from the archive", rel)
	}
	if err := chmodFile(out, filepath.Join(root.Name(), rel), mode); err != nil {
		return domain.Internal(err, "cannot set mode on %.120q", rel)
	}
	// The same reason extractFile gives: the digest is verified against
	// what the page cache holds, and a power cut after promotion would
	// otherwise leave `current` durably pointing at a truncated file the
	// verification blessed.
	if err := out.Sync(); err != nil {
		return domain.Internal(err, "cannot flush %.120q to disk", rel)
	}
	if err := out.Close(); err != nil {
		return domain.Internal(err, "cannot finish writing %.120q", rel)
	}
	return nil
}

// clampToBudget applies a declared size to the limits.
//
// min in both directions: a declaration larger than the hard cap is cut down to
// it, and one smaller than the default is honoured as the stricter bound the
// vendor asked for -- an archive that exceeds its own declaration is refused,
// which is the other half of the budget being meaningful.
func clampToBudget(limits ExtractLimits, declared int64) ExtractLimits {
	if declared <= 0 {
		return limits
	}
	limits.MaxTotalSize = min(declared, int64(HardMaxTotalSize))
	// A single file cannot exceed the whole archive, and an image layout is
	// usually one dominant blob rather than an even spread -- 110 M of
	// postgres's 115 M is a single layer -- so the per-file bound has to
	// track the total rather than stay at its default.
	limits.MaxFileSize = min(limits.MaxTotalSize, int64(HardMaxFileSize))
	return limits
}

// checkFreeSpace refuses a bundle the disk cannot hold, before writing any of
// it.
//
// Only against a declared budget: without one the default ceiling applies, and
// demanding two gigabytes free to extract a two-megabyte bundle would refuse
// every ordinary install on a small disk. A clean refusal beats a full
// filesystem, but only where there is a claim to check.
func checkFreeSpace(dst string, limits ExtractLimits, declared int64) error {
	if declared <= 0 {
		return nil
	}
	free, err := freeSpace(dst)
	if err != nil {
		// Not fatal: a filesystem whose free space cannot be read is not
		// evidence of a full one, and the extraction limits still bound
		// what gets written.
		return nil
	}
	if free < limits.MaxTotalSize {
		// ENOSPC as the cause: a disk without room is this machine's, which
		// a channel poll fetches again once there is room (#502).
		return domain.ValidationError(syscall.ENOSPC,
			"the bundle needs up to %s and %s is free on %s",
			domain.ByteSize(limits.MaxTotalSize), domain.ByteSize(free), dst).
			WithHint("free some space, or install to a filesystem that has room")
	}
	return nil
}

// freeSpace is FreeSpace unless a test replaced it.
//
// Injectable for the reason Deps.FreeSpace already records: a check whose
// verdict depends on the host's real disk is a check whose test passes or fails
// on which machine ran it.
var freeSpace = FreeSpace

// tarRules is one extraction: its limits, what it has used of them, and
// whether it is a native payload's, which refuses two things more.
type tarRules struct {
	limits  ExtractLimits
	entries int // headers read
	made    int // files and directories made, each directory once
	total   int64
	payload bool

	// windows refuses what NTFS cannot hold as named (RFC 0079 decision
	// 23); folded maps each path seen, folded to lower case, to its name.
	windows bool
	folded  map[string]string
}

func (r *tarRules) extract(tr *tar.Reader, root *os.Root, src string) error {
	limits := r.limits
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return domain.ValidationError(err, "cannot read %s", src).
				WithHint("the archive is truncated or corrupt")
		}

		r.entries++
		if limits.MaxEntries > 0 && r.entries > limits.MaxEntries {
			return r.overLimit()
		}

		// Before the name is cleaned, which on Windows reads '\' as '/':
		// such an entry would land in a folder the archive never named.
		if r.windows && strings.Contains(hdr.Name, `\`) {
			return domain.ValidationError(nil, "archive entry %.120q cannot be unpacked on Windows: "+
				"it holds '\\', which Windows reads as a folder separator", hdr.Name).WithHint(windowsNameHint)
		}
		rel, err := archiveEntryPath(hdr.Name)
		if err != nil {
			return err
		}
		if rel == "" {
			continue // the archive's own root entry
		}
		if r.windows {
			if err := r.windowsName(rel); err != nil {
				return err
			}
		}
		if r.payload && strings.HasPrefix(path.Base(rel), ".wh.") {
			// An OCI whiteout deletes what a lower layer wrote, and a
			// payload's layers only add files (RFC 0074 §5.3).
			return domain.ValidationError(nil,
				"layer contains a whiteout at %.120q, which a native payload may not", rel).
				WithHint("a native payload's layers only add files; rebuild it without deleting any")
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := r.mkdirs(root, rel, true); err != nil {
				return err
			}
			// mkdirs leaves a path that is there alone, so a file an
			// earlier entry wrote would stay where this one declares
			// a directory.
			switch info, err := root.Lstat(rel); {
			case err != nil:
				return domain.Internal(err, "cannot inspect directory %.120q inside %s", rel, root.Name())
			case !info.IsDir():
				return domain.ValidationError(nil,
					"%s makes %.120q a directory where an earlier entry wrote a file, "+
						"which is not a directory", r.short(), rel)
			}

		case tar.TypeReg:
			written, err := r.extractFile(tr, root, rel, hdr)
			if err != nil {
				return err
			}
			r.total += written

		case tar.TypeSymlink, tar.TypeLink:
			// Named separately from the catch-all because it is the
			// one an attacker actually reaches for: a link to
			// /etc/shadow that a later entry then writes through. A
			// payload's link is refused even when its target stays
			// inside (RFC 0074 decision 25).
			return domain.ValidationError(nil,
				"archive contains a link at %.120q, which is not allowed", rel).
				WithHint("%ss must contain only regular files and directories", r.what())

		default:
			return domain.ValidationError(nil,
				"archive contains a non-regular entry at %.120q (tar type %q), which is not allowed",
				rel, string(hdr.Typeflag))
		}
	}
}

// what names what is being extracted, for a hint.
func (r *tarRules) what() string {
	if r.payload {
		return "native payload"
	}
	return "release bundle"
}

// overLimit refuses an archive that holds or makes more than MaxEntries.
func (r *tarRules) overLimit() error {
	return domain.ValidationError(nil,
		"archive exceeds the entry limit of %d files and directories", r.limits.MaxEntries).
		WithHint("this %s is unusually large; verify it came from the vendor you expect", r.short())
}

// short is what's last word.
func (r *tarRules) short() string {
	if r.payload {
		return "payload"
	}
	return "bundle"
}

// mkdirs makes the directories an entry needs: its missing parents, and the
// entry itself when it is a directory. What an archive makes counts against
// MaxEntries apart from its headers: a header names one path, and the
// directories above it are made all the same (#577). Each directory counts
// once, whether it is listed, implied or both, and a file counts as it is
// written. Counted before any is made, so an entry the limit cannot hold
// leaves nothing behind.
func (r *tarRules) mkdirs(root *os.Root, rel string, isDir bool) error {
	dir, files := rel, 0
	if !isDir {
		dir, files = path.Dir(rel), 1
	}
	// Deepest first, stopping at the first path that is there. A file
	// there fails the Mkdir or the open after it, and an Lstat that fails
	// for another reason leaves the Mkdir to report it, as before.
	var missing []string
	for p := dir; p != "."; p = path.Dir(p) {
		if _, err := root.Lstat(p); err == nil {
			break
		}
		missing = append(missing, p)
	}
	if limit := r.limits.MaxEntries; limit > 0 && r.made+len(missing)+files > limit {
		if len(missing) == 0 {
			return r.overLimit()
		}
		return domain.ValidationError(nil,
			"archive entry %.120q needs %d more directories, past the entry limit of %d",
			rel, len(missing), limit).
			WithHint("every directory an entry's path implies counts as an entry; "+
				"verify this %s came from the vendor you expect", r.short())
	}
	r.made += len(missing) + files
	for i := len(missing) - 1; i >= 0; i-- {
		err := root.Mkdir(missing[i], 0o755)
		if err == nil {
			err = applyTemplate(filepath.Join(root.Name(), missing[i]), 0o755, true)
		}
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return domain.Internal(err, "cannot create directory %.120q inside %s", missing[i], root.Name())
		}
	}
	return nil
}

// extractFile writes one entry, bounded twice over. A payload refuses a path
// an earlier entry wrote, where a bundle's later entry replaces it.
func (r *tarRules) extractFile(tr *tar.Reader, root *os.Root, rel string, hdr *tar.Header) (int64, error) {
	limits, totalSoFar := r.limits, r.total
	// The declared size is checked first because it is free, and refusing a
	// 4 GiB file before reading any of it beats refusing it after.
	if limits.MaxFileSize > 0 && hdr.Size > limits.MaxFileSize {
		return 0, domain.ValidationError(nil,
			"archive entry %.120q declares %d bytes, over the per-file limit of %d",
			rel, hdr.Size, limits.MaxFileSize)
	}

	if err := r.mkdirs(root, rel, false); err != nil {
		return 0, err
	}

	mode := normalizeArchiveMode(hdr.FileInfo().Mode())
	flags := os.O_CREATE | os.O_TRUNC | os.O_WRONLY
	if r.payload {
		flags = os.O_CREATE | os.O_EXCL | os.O_WRONLY
	}
	out, err := root.OpenFile(rel, flags, mode)
	// Windows answers an exclusive create over a directory with EISDIR.
	if r.payload && (errors.Is(err, fs.ErrExist) || errors.Is(err, syscall.EISDIR)) {
		return 0, domain.ValidationError(err,
			"%.120q is written twice in the payload's layers", rel).
			WithHint("a native payload's layers may share a directory, never a file")
	}
	if err != nil {
		return 0, domain.ValidationError(err, "cannot create %.120q from the archive", rel)
	}
	defer func() { _ = out.Close() }()

	// The bound the declared size cannot lie past: whichever of the
	// per-file and remaining-total limits is tighter, plus one byte so
	// exceeding it is detectable rather than merely reaching it.
	remaining := int64(-1)
	if limits.MaxFileSize > 0 {
		remaining = limits.MaxFileSize
	}
	if limits.MaxTotalSize > 0 {
		left := limits.MaxTotalSize - totalSoFar
		if remaining < 0 || left < remaining {
			remaining = left
		}
	}

	var reader io.Reader = tr
	if remaining >= 0 {
		reader = io.LimitReader(tr, remaining+1)
	}

	written, err := io.Copy(out, reader)
	if err != nil {
		return 0, domain.ValidationError(err, "cannot write %.120q from the archive", rel)
	}
	if remaining >= 0 && written > remaining {
		// Reached only by an archive that is lying, decompressing to
		// far more than it claims, or both.
		return 0, domain.ValidationError(nil,
			"archive exceeds its size limits while extracting %.120q", rel).
			WithHint("the archive expands to more than %d bytes, which no %s should",
				limits.MaxTotalSize, r.what())
	}
	if err := chmodFile(out, filepath.Join(root.Name(), rel), mode); err != nil {
		return 0, domain.Internal(err, "cannot set mode on %.120q", rel)
	}
	// Fsync before the tree is promoted: the digest is verified against
	// what the page cache holds, and a power cut after promotion would
	// otherwise leave `current` durably pointing at truncated files the
	// verification blessed. Close is checked for the same reason -- it is
	// the last write error this file can report.
	if err := out.Sync(); err != nil {
		return 0, domain.Internal(err, "cannot flush %.120q to disk", rel)
	}
	if err := out.Close(); err != nil {
		return 0, domain.Internal(err, "cannot finish writing %.120q", rel)
	}
	return written, nil
}

// archiveEntryPath validates and normalises an entry name.
//
// os.Root would refuse an escaping path at the syscall, and does; this runs
// first so the operator gets "the archive contains a path that escapes it"
// rather than a permission error from deep inside the extractor.
func archiveEntryPath(name string) (string, error) {
	clean := path.Clean(strings.TrimPrefix(filepath.ToSlash(name), "./"))

	switch {
	case clean == "." || clean == "/":
		return "", nil
	case path.IsAbs(clean):
		return "", domain.ValidationError(domain.ErrPathEscape,
			"archive contains an absolute path %.120q", name).
			WithHint("entries must be relative to the bundle root")
	case clean == ".." || strings.HasPrefix(clean, "../"):
		return "", domain.ValidationError(domain.ErrPathEscape,
			"archive contains a path that escapes the bundle: %.120q", name).
			WithHint("this archive is malformed or hostile; do not install it")
	case strings.ContainsRune(clean, 0):
		return "", domain.ValidationError(domain.ErrPathEscape,
			"archive contains a path with a null byte")
	}
	if depth := strings.Count(clean, "/") + 1; depth > maxArchiveDepth {
		return "", domain.ValidationError(domain.ErrValidation,
			"archive entry %.120q is %d deep, past the limit of %d", name, depth, maxArchiveDepth).
			WithHint("this archive is malformed or hostile; do not install it")
	}
	// Refused here, by name, rather than by the filesystem, whose error
	// would quote all of it: no filesystem a release lands on takes a name
	// longer (#599).
	for c := range strings.SplitSeq(clean, "/") {
		if len(c) > maxNameLength {
			return "", domain.ValidationError(domain.ErrValidation,
				"archive entry %.120q has a name %d bytes long, past the %d a filesystem takes",
				name, len(c), maxNameLength).
				WithHint("this archive is malformed or hostile; do not install it")
		}
	}
	return clean, nil
}

// Every name an archive gives is quoted %.120q in a refusal. A tar name has no
// limit short of the reader's PAX cap of a megabyte, the depth and name limits
// bound it only to 16 KiB, and the first components say all a refusal needs to
// (#599).

// maxNameLength is NAME_MAX on Linux and macOS: the longest path component
// their filesystems take.
const maxNameLength = 255

// CheckEntries refuses a list of archive entries an extraction under limits
// would refuse: more files and the directories they imply than MaxEntries, or
// a path deeper than the extractor takes, or a name longer. For a writer, so a vendor learns from
// the build what an install would otherwise tell an operator (#599). Files
// only, as WriteTarZst writes them; the extractor counts each directory once
// however many entries imply it.
func CheckEntries(entries []string, limits ExtractLimits) error {
	dirs := map[string]bool{}
	for _, e := range entries {
		if depth := strings.Count(e, "/") + 1; depth > maxArchiveDepth {
			return domain.ValidationError(domain.ErrValidation,
				"%.120q is %d deep, past the limit of %d", e, depth, maxArchiveDepth).
				WithHint("every manager refuses to install an archive holding a path this deep")
		}
		// A filesystem that takes a longer name, as APFS does in UTF-8
		// with 255 characters, can hold what no manager extracts.
		for c := range strings.SplitSeq(e, "/") {
			if len(c) > maxNameLength {
				return domain.ValidationError(domain.ErrValidation,
					"%.120q has a name %d bytes long, past the %d a filesystem takes",
					e, len(c), maxNameLength).
					WithHint("every manager refuses to install an archive holding a name this long")
			}
		}
		// Up to the first parent already counted: its own are, too.
		for d := path.Dir(e); d != "." && !dirs[d]; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	if n := len(entries) + len(dirs); limits.MaxEntries > 0 && n > limits.MaxEntries {
		return domain.ValidationError(domain.ErrValidation,
			"the archive would hold %d files and directories, past the limit of %d",
			n, limits.MaxEntries).
			WithHint("every manager refuses to install an archive past this limit")
	}
	return nil
}

// maxArchiveDepth is the most components an entry's path may have.
//
// MaxEntries bounds how many directories an archive makes, not what making
// them costs: each Mkdir resolves its path from the root, so one entry's
// parents cost the square of its depth. One file 16,000 deep took over two
// minutes to extract. The deepest path in fifteen real images, up to 97,000
// entries each, is 14 components; a bundle's image layout is 4.
const maxArchiveDepth = 64

// normalizeArchiveMode reduces a recorded mode to one of two values.
//
// Only the executable bit survives, which is the only permission the content
// digest records and the only one a release depends on: a hook must be
// runnable, and nothing else in a bundle cares. Normalising also means an
// archive cannot ship a world-writable file, or a setuid one -- Perm() already
// drops setuid, and collapsing the rest removes the question entirely.
func normalizeArchiveMode(mode fs.FileMode) fs.FileMode {
	if mode.Perm()&0o111 != 0 {
		return 0o755
	}
	return 0o644
}

// ReadFirstArchiveEntry returns the bytes of an archive's first entry, refusing
// unless it is the file the caller named.
//
// A release archive's first entry is `manifest.yaml` by construction (RFC 0014
// decision 2), which is what makes this possible at all: the manifest can be
// read without extracting the archive, without a temporary directory, and
// without decompressing past a few kilobytes.
//
// Refuses rather than searching, for the reason negotiateLimits refuses: the
// ordering is a guarantee the format makes, and a reader that falls back to
// scanning turns it into a convention. The two readers of the first entry then
// disagree about what an archive has to be, and the one that is lenient is the
// one that lets a non-conforming archive through to the one that is not.
//
// Bounded by maxManifestSize, because this read happens before anything has
// established what the archive is.
func ReadFirstArchiveEntry(src, want string) ([]byte, error) {
	f, err := os.Open(src)
	if err != nil {
		return nil, domain.ValidationError(err, "cannot open the archive %s", src)
	}
	defer func() { _ = f.Close() }()

	zr, err := zstd.NewReader(f, zstd.WithDecoderMaxMemory(decoderMaxMemory))
	if err != nil {
		return nil, domain.ValidationError(err, "%s is not a valid zstd archive", src).
			WithHint("release archives are tar.zst; check the file was downloaded completely")
	}
	defer zr.Close()

	tr := tar.NewReader(zr)
	hdr, err := tr.Next()
	if errors.Is(err, io.EOF) {
		return nil, domain.ValidationError(nil, "%s contains no entries", src)
	}
	if err != nil {
		return nil, domain.ValidationError(err, "cannot read %s", src).
			WithHint("the archive is truncated or corrupt")
	}

	rel, err := archiveEntryPath(hdr.Name)
	if err != nil {
		return nil, err
	}
	if rel != want {
		return nil, domain.ValidationError(nil,
			"%s does not begin with %s (its first entry is %.120q)", src, want, hdr.Name).
			WithHint("a release archive states its size in the manifest, which has to " +
				"arrive before the bytes it bounds. Repack it with `morzer release archive`")
	}

	data, err := io.ReadAll(io.LimitReader(tr, maxManifestSize+1))
	if err != nil {
		return nil, domain.ValidationError(err, "cannot read %s from %s", want, src)
	}
	if int64(len(data)) > maxManifestSize {
		return nil, domain.ValidationError(nil,
			"%s in %s is larger than %d bytes", want, src, maxManifestSize)
	}
	return data, nil
}

// windowsName refuses an entry whose name NTFS cannot hold as the archive
// names it (RFC 0079 decision 23): a reserved device name, a character
// Windows does not allow in a name (':' names an alternate data stream, '\\'
// separates folders), a name ending in a dot or a space, which Windows drops,
// or a path that is another entry's under case folding. A link was refused
// before this, and a tar entry carries no other reparse point.
func (r *tarRules) windowsName(rel string) error {
	if why := windowsNameRefusal(rel); why != "" {
		return domain.ValidationError(nil, "archive entry %.120q cannot be unpacked on Windows: %s", rel, why).
			WithHint(windowsNameHint)
	}
	if r.folded == nil {
		r.folded = map[string]string{}
	}
	// Each folder the path implies, and the path itself: A/x and a/y
	// collide on the folder.
	for p := rel; p != "."; p = path.Dir(p) {
		key := strings.ToLower(p)
		if seen, ok := r.folded[key]; ok && seen != p {
			return domain.ValidationError(nil,
				"archive entries %.120q and %.120q cannot be unpacked on Windows: their names differ only in case", seen, p).
				WithHint("Windows names are not case-sensitive; rename one of them and rebuild the release")
		}
		r.folded[key] = p
	}
	return nil
}

// windowsNameRefusal says why NTFS cannot hold one of rel's names as written,
// or "".
func windowsNameRefusal(rel string) string {
	for name := range strings.SplitSeq(rel, "/") {
		for _, c := range name {
			if c < 0x20 || strings.ContainsRune(`<>:"|?*\`, c) {
				return fmt.Sprintf("%.120q holds %q, which Windows does not allow in a name", name, c)
			}
		}
		if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
			return fmt.Sprintf("%.120q ends in a dot or a space, which Windows drops", name)
		}
		base, _, _ := strings.Cut(name, ".")
		if slices.Contains(reservedNames, strings.ToUpper(strings.TrimRight(base, " "))) {
			return fmt.Sprintf("%.120q is a device name Windows reserves", name)
		}
	}
	return ""
}

// windowsNames says extraction holds names to what NTFS can hold (RFC 0079
// decision 67), a seam for the tests, which check it on every host.
var windowsNames = runtime.GOOS == "windows"

const windowsNameHint = "a release that installs on Windows needs names NTFS can hold; rename the entry and rebuild it"

// reservedNames are the device names Windows reserves in every folder, with
// any extension.
var reservedNames = []string{
	"CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$",
	"COM0", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "COM¹", "COM²", "COM³",
	"LPT0", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9", "LPT¹", "LPT²", "LPT³",
}
