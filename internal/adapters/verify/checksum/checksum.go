// Package checksum implements ports.Verifier using SHA-256.
//
// This is the v1 verifier. It answers "is this the bundle I was told to
// expect", not "did the vendor sign this" -- signature verification arrives as
// a second Verifier behind the same port, and installation policy decides
// whether one is required.
package checksum

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/adapters/verify"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// Name identifies this verifier in journal records and doctor output.
const Name = "sha256"

// SumsFileName is the checksum file a bundle may ship alongside itself. It is
// named in ports because the signature verifier reads the same file, and
// because a vendor's pipeline and `sha256sum -c` both depend on the name.
const SumsFileName = ports.SumsFileName

type Verifier struct{}

func New() *Verifier { return &Verifier{} }

var _ ports.Verifier = (*Verifier)(nil)

func (v *Verifier) Name() string { return Name }

// Verify checks a bundle against an expectation.
//
// Signatures are not this verifier's concern. It used to refuse when one was
// required, because nothing else could -- now the minisign verifier answers
// that question and this one answers only "is this the artifact I was told to
// expect". Keeping a policy decision in two adapters would mean two places
// could disagree about it.
func (v *Verifier) Verify(ctx context.Context, bundle ports.BundlePath, expect ports.Expectation) error {
	path := string(bundle)

	// A bundle that ships its own per-file checksums is checked against
	// them whether or not a digest was pinned. It is the link between a
	// signature -- which covers this file -- and the contents.
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		if err := VerifySumsFile(path); err != nil {
			return err
		}
	}

	actual, err := digestOf(path)
	if err != nil {
		return err
	}

	if expect.Digest == "" {
		// Nothing to compare against. The digest is still computed and
		// recorded by the caller, so a future run can detect a change
		// even though this one had no baseline.
		return nil
	}

	if !atomicfs.SameDigest(actual, expect.Digest) {
		return domain.ValidationError(domain.ErrDigestMismatch,
			"bundle verification failed: expected %s, got %s",
			shortDigest(expect.Digest), shortDigest(actual)).
			WithHint("the bundle does not match the digest it was published with. " +
				"Do not install it; re-download from the vendor and check the source.")
	}
	return nil
}

// digestOf hashes a bundle, whether it is a directory or a single archive.
func digestOf(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", domain.ValidationError(err, "cannot read %s for verification", path)
	}
	if info.IsDir() {
		return atomicfs.DigestTree(path)
	}
	return atomicfs.DigestFile(path)
}

// VerifySumsFile checks a bundle directory against a SHA256SUMS file it ships.
//
// This complements the tree digest: the sums file lets a vendor publish
// per-file checksums that a third party can verify with `sha256sum -c`,
// without needing the manager at all.
//
// The list must also be complete -- see unlisted. A sums file that names only
// some of the bundle proves only that those files are unmodified, which is not
// the claim the signature chain is documented to make.
//
// Both lists are read to verify.MaxSumsSize, and only one that does not exist
// is absent: one that cannot be read, its bound included, is refused, since
// reading it as absent would let an oversized file switch the check off (RFC
// 0078 D1). A bundle carrying PQSUMS must have the two lists agree; see agree.
func VerifySumsFile(dir string) error {
	sumsPath := filepath.Join(dir, SumsFileName)
	data, err := verify.ReadBounded(sumsPath, verify.MaxSumsSize)
	if errors.Is(err, fs.ErrNotExist) {
		// Absent is fine: the file is optional. The second list is not
		// without it, since SHA256SUMS is what lists the second.
		for _, name := range []string{ports.PQSumsFileName, ports.PQSignatureFileName} {
			if _, statErr := os.Lstat(filepath.Join(dir, name)); statErr == nil {
				return domain.ValidationError(nil,
					"the bundle has %s but no %s to list it", name, SumsFileName).
					WithHint("%s is written last and lists every other file, %s included",
						SumsFileName, ports.PQSumsFileName)
			}
		}
		return nil
	}
	if err != nil {
		return unreadableList(err, sumsPath)
	}
	pq, hasPQ, err := readPQSums(dir)
	if err != nil {
		return err
	}

	listed := make(map[string]string)
	var problems []string
	for _, line := range strings.Split(string(data), "\n") {
		name, want, problem := parseLine(line)
		if problem != "" {
			problems = append(problems, problem)
		}
		if name == "" {
			continue
		}
		listed[name] = want

		// PQSUMS was read once, bounded; its digest is of those bytes.
		var got string
		if hasPQ && name == ports.PQSumsFileName {
			got = ports.DigestString("sha256", sha256Sum(pq))
		} else if got, err = atomicfs.DigestFile(filepath.Join(dir, name)); err != nil {
			problems = append(problems, name+": missing or unreadable")
			continue
		}
		if !atomicfs.SameDigest(got, want) {
			problems = append(problems, name+": checksum mismatch")
		}
	}

	problems = append(problems, unlisted(dir, listed)...)
	if hasPQ {
		problems = append(problems, agree(listed, pq)...)
	}

	if len(problems) > 0 {
		return domain.ValidationError(domain.ErrDigestMismatch,
			"%s does not match the bundle contents:\n  - %s",
			SumsFileName, strings.Join(problems, "\n  - ")).
			WithHint("every file in the bundle must be listed in %s and match it; "+
				"a file the list does not cover is a file the signature does not cover",
				SumsFileName)
	}
	return nil
}

// parseLine reads one `sha256sum` line as a clean name and its digest. A
// blank line or a comment is neither; a line that is not one, or names a path
// outside the bundle, is a problem.
func parseLine(line string) (name, digest, problem string) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", ""
	}

	// Format: "<hex>  <path>", the second space possibly a "*" for
	// binary mode, as produced by sha256sum.
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return "", "", "malformed line: " + truncate(line, 60)
	}
	raw := strings.TrimPrefix(strings.Join(fields[1:], " "), "*")

	// A checksum entry pointing outside the bundle would have the
	// verifier reading host files on the bundle's instruction.
	clean := filepath.Clean(raw)
	if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
		return "", "", raw + ": path escapes the bundle"
	}
	return clean, strings.ToLower(fields[0]), ""
}

// readPQSums reads the bundle's second list, when it has one. Its signature
// set without it is refused: there is nothing for the set to have signed.
func readPQSums(dir string) (data []byte, present bool, err error) {
	path := filepath.Join(dir, ports.PQSumsFileName)
	data, err = verify.ReadBounded(path, verify.MaxSumsSize)
	if errors.Is(err, fs.ErrNotExist) {
		if _, statErr := os.Lstat(filepath.Join(dir, ports.PQSignatureFileName)); statErr == nil {
			return nil, false, domain.ValidationError(nil,
				"the bundle has %s but no %s for it to sign", ports.PQSignatureFileName, ports.PQSumsFileName).
				WithHint("the signature set covers %s; do not install a bundle that lost it",
					ports.PQSumsFileName)
		}
		return nil, false, nil
	}
	if err != nil {
		return nil, false, unreadableList(err, path)
	}
	return data, true, nil
}

// agree holds the bundle's two lists to each other (RFC 0078 row 11):
// SHA256SUMS with its PQSUMS and PQSUMS.sigs lines set aside must name exactly
// PQSUMS's files, with the same digests, so neither list vouches for a file
// the other does not. SHA256SUMS is complete and checked against the files, so
// a PQSUMS that agrees with it is too.
func agree(sums map[string]string, pq []byte) []string {
	var problems []string
	pqListed := make(map[string]string)
	for _, line := range strings.Split(string(pq), "\n") {
		name, digest, problem := parseLine(line)
		switch {
		case problem != "":
			problems = append(problems, ports.PQSumsFileName+": "+problem)
		case name == "":
		case manifestFiles[name]:
			problems = append(problems, fmt.Sprintf("%s lists %s, which it cannot", ports.PQSumsFileName, name))
		case pqListed[name] != "":
			problems = append(problems, fmt.Sprintf("%s lists %s more than once", ports.PQSumsFileName, name))
		default:
			pqListed[name] = digest
		}
	}
	for name, digest := range sums {
		if name == ports.PQSumsFileName || name == ports.PQSignatureFileName {
			continue
		}
		switch got, ok := pqListed[name]; {
		case !ok:
			problems = append(problems, fmt.Sprintf("%s: listed in %s but not in %s", name, SumsFileName, ports.PQSumsFileName))
		case got != digest:
			problems = append(problems, fmt.Sprintf("%s: %s and %s disagree on its digest", name, ports.PQSumsFileName, SumsFileName))
		}
	}
	for name := range pqListed {
		if _, ok := sums[name]; !ok {
			problems = append(problems, fmt.Sprintf("%s: listed in %s but not in %s", name, ports.PQSumsFileName, SumsFileName))
		}
	}
	slices.Sort(problems)
	return problems
}

// manifestFiles are the four files PQSUMS cannot list: the two lists and the
// signatures over them.
var manifestFiles = map[string]bool{
	SumsFileName: true, ports.SignatureFileName: true,
	ports.PQSumsFileName: true, ports.PQSignatureFileName: true,
}

func unreadableList(err error, path string) error {
	if errors.Is(err, verify.ErrPastBound) {
		return domain.ValidationError(nil,
			"%s is larger than %d bytes, which no bundle's list is", path, verify.MaxSumsSize).
			WithHint("do not install this bundle; a list of every file in the " +
				"largest bundle the extractor admits is smaller")
	}
	return domain.ValidationError(err, "cannot read %s", path).
		WithHint("the file should be sha256sum output; check the bundle arrived complete")
}

func sha256Sum(data []byte) []byte {
	sum := sha256.Sum256(data)
	return sum[:]
}

// unlisted reports bundle files that SHA256SUMS does not mention.
//
// Checking only the listed files makes the sums file prove something much
// weaker than the documented chain -- signature → SHA256SUMS → every file. A
// mirror that *adds* a file rather than editing one passes every other check:
// the signature covers the sums file and still verifies, the listed files all
// match, and in the default posture the digest "expectation" is the bundle's
// own self-computed digest. The added file can be the manifest naming a
// root-run hook.
//
// So completeness is enforced, and enforced fail-closed. It only binds bundles
// that ship a sums file at all -- publishing one is the vendor's claim that it
// covers the bundle, and the publishing documentation has always described
// producing it over everything.
//
// Directories carry no content of their own and are not listed by `sha256sum`;
// everything else in the tree must appear, symlinks included, because a symlink
// is read through by whatever opens it.
func unlisted(dir string, listed map[string]string) []string {
	var problems []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		// Excluded directories are not descended into, which the other
		// three walks over a bundle already did and this one did not.
		// Two reasons, and the second is the one that matters: an object
		// store is large, and it is **being rewritten while this runs**.
		// The first sighting of the leak this exclusion exists for was a
		// build failing on a git lock file that existed when the walk
		// saw it and not when the open came, so a verifier that still
		// descends keeps that race for itself. Found in review, outside
		// the diff.
		if domain.IsExcludedFromBundle(filepath.ToSlash(rel)) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		// The list cannot list itself, and the signature over it is
		// what makes the list trustworthy in the first place.
		if rel == SumsFileName || rel == ports.SignatureFileName {
			return nil
		}
		// And the source tree is not the release (RFC 0014 decision 18).
		// Symmetry with release.ArchiveEntries is forced rather than
		// chosen: `build` writes in place, so a vendor runs `verify`
		// against the working copy they built in. A producer that stops
		// listing `.git` and a verifier that keeps walking it means every
		// vendor's own bundle fails its own check.
		//
		// It does open a hole in the completeness rule this function is:
		// a mirror could add files under an excluded path and they would
		// not be reported. Named rather than left implicit. What bounds
		// it is that nothing on a deployment host reads any of these --
		// no git runs there -- so an added `.git/hooks/pre-commit` is
		// inert in a way an added `compose.yaml` is not.
		if _, ok := listed[filepath.Clean(rel)]; !ok {
			problems = append(problems, filepath.ToSlash(rel)+
				": present in the bundle but not listed")
		}
		return nil
	})
	if err != nil {
		// An unreadable tree cannot be shown to be covered, which is the
		// same answer as not being covered.
		problems = append(problems, "the bundle cannot be read in full: "+err.Error())
	}
	return problems
}

func shortDigest(d string) string {
	d = strings.TrimPrefix(d, "sha256:")
	if len(d) <= 16 {
		return d
	}
	return "sha256:" + d[:16] + "…"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
