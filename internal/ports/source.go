package ports

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
)

// ReleaseSource fetches release bundles. One adapter per scheme; the core
// never learns a new transport.
//
// v1: local directory. Later: tar.zst, HTTPS, OCI artifact, GitHub Releases.
// Container images always come from an OCI registry regardless of the bundle
// source -- the bundle carries digests, not layers.
type ReleaseSource interface {
	// Schemes are the reference schemes this source handles: "file",
	// "https", "oci".
	//
	// Plural because a registry of sources is itself a source -- it
	// dispatches on the ref and answers for everything registered in it, so
	// one scheme per implementation would have made the composite lie about
	// what it can do. It is also what builds the "this build supports: ..."
	// half of a refusal, which is the only reason a caller ever asks.
	Schemes() []string

	// Resolve turns a reference into concrete facts -- what version it is,
	// what it hashes to -- without installing anything.
	//
	// It is not necessarily cheap. This doc comment used to say "without
	// downloading the payload", which is true of a directory and false of a
	// registry: the OCI source computes a *content* digest, and a content
	// digest is a property of the bytes, so it pulls the layer to get one.
	// A poll loop that called Resolve every tick would download the whole
	// bundle every tick. Anything watching a reference for change wants
	// ChannelPeeker instead.
	Resolve(ctx context.Context, ref Ref) (ResolvedRelease, error)

	// Fetch places the bundle at destDir and returns the resulting path.
	// Implementations extract into destDir through a traversal-proof root.
	Fetch(ctx context.Context, ref Ref, destDir string) (BundlePath, error)

	// List enumerates available versions. Returning domain.ErrUnsupported
	// is acceptable: a plain directory has nothing to enumerate.
	List(ctx context.Context, ref Ref) ([]domain.Version, error)
}

// BundlePath is the filesystem location of a fetched bundle.
type BundlePath string

func (b BundlePath) String() string { return string(b) }

// Ref is a normalized release reference. Every source consumes this one type,
// so adding a scheme never changes a call site.
type Ref struct {
	// Scheme selects the adapter: file, https, oci.
	Scheme string

	// Location is the scheme-specific body: a path, a URL, a registry
	// reference.
	Location string

	// Version is the requested version when the reference does not itself
	// pin one. Zero means "whatever the reference resolves to".
	Version domain.Version

	// Digest, when set, is the expected content digest. A mismatch is a
	// hard failure -- that is the whole point of pinning.
	Digest string
}

// IsLocal reports whether the reference is a path on this machine, which is
// what ParseRef makes of anything without a scheme.
func (r Ref) IsLocal() bool { return r.Scheme == "file" }

func (r Ref) String() string {
	if r.IsLocal() {
		return r.Location
	}
	return r.Scheme + "://" + strings.TrimPrefix(r.Location, "//")
}

// FilePath is the path on this machine that a file:// URL's path names.
//
// They differ only on Windows, where the slash before a drive letter belongs
// to the URL: file:///C:/backups has the path /C:/backups and names
// C:/backups. A drive with nothing after it is its root, not the directory
// this process is in on that drive, which is what a bare `C:` means.
func FilePath(urlPath string) string {
	p, ok := strings.CutPrefix(urlPath, "/")
	if !ok || len(filepath.VolumeName(p)) != len("C:") {
		return urlPath
	}
	switch rest := p[len("C:"):]; {
	case rest == "":
		return p + "/"
	case os.IsPathSeparator(rest[0]):
		return p
	}
	return urlPath
}

// ParseRef normalizes the reference forms the CLI accepts:
//
//	./path            file
//	/abs/path         file
//	file:///abs/path  file
//	file:///C:/path   file, on Windows
//	https://host/x    https
//	oci://registry/x  oci
//
// A bare relative path is the common case at the terminal, so it is the
// default rather than an error.
func ParseRef(s string) (Ref, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Ref{}, domain.Usage("release reference is empty").
			WithHint("pass a path, an https:// URL, or an oci:// reference")
	}

	if !strings.Contains(s, "://") {
		return Ref{Scheme: "file", Location: s}, nil
	}

	// Every refusal below quotes the reference, and the update timer writes
	// refusals to the journal, so the quote never carries a password.
	shown := RedactRefCredentials(s)
	u, err := url.Parse(s)
	if err != nil {
		// What does not parse may be inside the userinfo, where the
		// parser's complaint quotes part of the password.
		if shown == UnparseableRef {
			return Ref{}, domain.Usage("invalid release reference %s", shown).
				WithHint("check it for a %% that does not start an escape, or a character that needs one")
		}
		// url.Error repeats the whole reference; its inner error names
		// only what does not parse.
		if uerr, ok := errors.AsType[*url.Error](err); ok {
			err = uerr.Err
		}
		return Ref{}, domain.Usage("invalid release reference %q: %v", shown, err)
	}

	switch u.Scheme {
	case "file":
		// file://relative/path parses with its first segment as a URL
		// host. Dropping it silently -- resolving to a different path
		// than the operator wrote -- is worse than refusing, so this
		// mirrors the backup-target parser's rule. URL hosts are
		// case-insensitive, so LOCALHOST is localhost; localhost:8080
		// carries a port and is not.
		if host := strings.ToLower(u.Host); host != "" && host != "localhost" {
			return Ref{}, domain.Usage(
				"file references are local paths, but %q names the host %q", shown, u.Host).
				WithHint("write file:///absolute/path -- three slashes")
		}
		return Ref{Scheme: "file", Location: FilePath(u.Path)}, nil
	case "oci":
		// A registry takes its credentials from `docker login`. The
		// source reads userinfo as part of the repository, so a password
		// here authenticated nothing and reached only error messages.
		if u.User != nil {
			return Ref{}, domain.Usage("oci reference %q carries credentials", shown).
				WithHint("remove them from the reference and run `docker login` for the registry")
		}
		return Ref{Scheme: u.Scheme, Location: afterScheme(s, u.Scheme)}, nil
	case "https":
		return Ref{Scheme: u.Scheme, Location: afterScheme(s, u.Scheme)}, nil
	case "http":
		return Ref{}, domain.Usage("refusing plaintext http reference %q", shown).
			WithHint("use https, or fetch the bundle out of band and pass a path")
	default:
		return Ref{}, domain.Usage("unsupported release reference scheme %q", u.Scheme).
			WithHint("supported schemes: file, https, oci")
	}
}

// afterScheme is s without its `scheme://`, which url.Parse reads in any case
// and reports lower-cased: `HTTPS://host/b` is `host/b`, not itself.
func afterScheme(s, scheme string) string {
	prefix := scheme + "://"
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):]
	}
	return s
}

// ChannelPeeker asks what a mutable reference points at, without fetching what
// it points at.
//
// An optional capability rather than a method on ReleaseSource, because only a
// transport with a server-side identity for its content can answer: a registry
// has a manifest digest, a directory has nothing that changes when a file does
// not. A source that does not implement it is not following channels, and the
// caller says so rather than falling back to Resolve -- which would silently
// turn a five-minute poll into a five-minute download.
//
// This is what makes channel following affordable. RFC 0016 §5.2 priced a tick
// at "one Resolve", which was wrong by the size of the bundle.
type ChannelPeeker interface {
	// Peek reports what the reference currently addresses. The cost is one
	// manifest request; nothing the manifest points at is fetched.
	Peek(ctx context.Context, ref Ref) (ChannelState, error)
}

// SourceCredentials is the credential each HTTPS server is configured with
// (RFC 0038). The HTTPS source asks per request, each hop of a redirect
// included, so a server is only ever sent its own (decision 7).
type SourceCredentials interface {
	// SourceFor returns the entry configured for an authority in
	// domain.SourceAuthority's form, and found=false when there is none,
	// as on a machine with no installation. It reads no secret.
	SourceFor(ctx context.Context, authority string) (entry domain.HTTPSSource, found bool, err error)

	// RevealSource returns the value of the secret an entry names. A secret
	// that is not set is an error naming it, never an empty credential.
	RevealSource(ctx context.Context, entry domain.HTTPSSource) (string, error)
}

// ChannelIndexReader reads the signed index a vendor publishes beside a channel
// (RFC 0037 §5.2). Optional, like ChannelPeeker: only a registry has a channel
// to publish one beside.
type ChannelIndexReader interface {
	// FetchIndex reads what is published under the index tag of the
	// channel ref names. found is false when nothing is, and for a
	// reference with no tag, which names no channel. An artifact there
	// that is not a readable index is found, with its Problem set; err is
	// a registry that could not be reached or refused the read.
	FetchIndex(ctx context.Context, ref Ref) (index PublishedIndex, found bool, err error)
}

// PublishedIndex is what a registry holds under a channel's index tag, not yet
// trusted: its signature and its fields are the caller's to check.
type PublishedIndex struct {
	// Channel is the tag the index sits beside: the channel it must name.
	Channel string

	Index     []byte
	Signature []byte

	// Signatures is the index's post-quantum signature set, the optional
	// third layer (RFC 0078 D7); nil when the artifact has none.
	Signatures []byte

	// Problem says why the artifact under the tag is not an index, when it
	// is not one: no such layer, a layer over the bound, bytes that do not
	// match their digest. Index, Signature and Signatures are then empty.
	Problem string
}

// ChannelState is what a mutable reference points at right now.
type ChannelState struct {
	// UpstreamDigest identifies the artefact *at the registry*: the
	// manifest digest, not the bundle's content digest.
	//
	// The two are different values for the same thing, and only this one is
	// knowable without a download. It is an opaque change token: compare it
	// with the one recorded last time, never with a content digest.
	UpstreamDigest string

	// Pinned addresses exactly what was seen, immutably.
	//
	// A channel is a tag that exists to move, so the tag may point
	// somewhere else by the time a decision made from this peek is acted
	// on. Fetching Pinned rather than the tag closes that window, and it is
	// built here because reference syntax belongs to the transport.
	Pinned Ref
}

// ResolvedRelease is what a source can say about a reference before fetching.
type ResolvedRelease struct {
	Ref     Ref
	Version domain.Version
	Digest  string
	Size    int64

	// Manifest is the one the resolution read, so `init` can name an
	// installation after a remote release and offer its profiles without
	// fetching it twice (#297).
	Manifest domain.Manifest
}

// Verifier checks a fetched bundle against an expectation before anything in
// it is read as configuration or executed as a hook.
//
// v1: SHA-256. Later: minisign, cosign.
type Verifier interface {
	// Name identifies the verifier in journal records and doctor output.
	Name() string

	Verify(ctx context.Context, bundle BundlePath, expect Expectation) error
}

// KeyChecker is a Verifier that can say whether a public key is one it could
// ever check a signature against, before any bundle exists to check.
//
// Optional, because the checksum verifier has no keys to judge. Asked where a
// key is written -- `init`, `release trust add` -- so a malformed one is a
// configuration error at the terminal rather than every later bundle refused as
// unsigned.
type KeyChecker interface {
	CheckKey(key string) error
}

// SignatureReporter is a Verifier that can say which key a bundle's signature
// verified against.
//
// Optional, like KeyChecker: the checksum verifier checks no signature, and a
// verifier that does not report one is read as having verified none. Verify
// alone cannot answer it, because a nil error is also what a verifier returns
// when it had no keys to check against, or a bundle that carried no signature
// and did not need one.
type SignatureReporter interface {
	// VerifySigned is Verify, returning the id of the key a signature
	// verified against, or "" when no signature was verified.
	VerifySigned(ctx context.Context, bundle BundlePath, expect Expectation) (keyID string, err error)
}

// CoverageReporter is a Verifier that can say, per signature suite, what it
// found (RFC 0078 D8): a signature verified against a trusted key, present
// with no trusted key to check it against, absent, or of a suite this manager
// cannot verify.
//
// Optional, like SignatureReporter and apart from it: the key a release
// record names stays the one a SignatureReporter reports.
type CoverageReporter interface {
	// VerifyCoverage is Verify, returning what was found for each suite it
	// checks.
	VerifyCoverage(ctx context.Context, bundle BundlePath, expect Expectation) ([]domain.SuiteCoverage, error)
}

// ShippedKeyReader is a Verifier that can read the public key a bundle ships
// as PublicKeyFileName, and check the bundle's signature against it.
//
// Optional, like KeyChecker. What it returns is the bundle's claim about
// itself: a key that verifies proves that the bundle and its key agree, never
// who made either. Whether to trust it is the caller's policy (RFC 0052).
type ShippedKeyReader interface {
	// ShippedKey returns the key the bundle ships, or a zero ShippedKey
	// when it ships none. A key file that does not parse, a bundle that
	// ships a key with no signature, and a signature that does not verify
	// against the shipped key are refused.
	ShippedKey(bundle BundlePath) (ShippedKey, error)
}

// ShippedKey is a public key a bundle carries, which its signature verified
// against.
type ShippedKey struct {
	// Key is the key line, in the form policy.signing_keys holds.
	Key string

	// ID is the key id the way minisign prints it.
	ID string
}

// Names a bundle may ship its own integrity evidence under. They are part of
// the release contract rather than an adapter's private detail: a vendor's
// publishing pipeline writes them, a third party checks them with `sha256sum
// -c` and `minisign -Vm` without the manager, and two adapters read them.
const (
	// SumsFileName lists a per-file checksum for everything else in the
	// bundle.
	SumsFileName = "SHA256SUMS"

	// SignatureFileName is a detached minisign signature over SumsFileName.
	//
	// The signature covers the sums file rather than each file or the whole
	// tree, which is what makes the chain checkable by hand: the signature
	// proves who wrote the list, and the list proves what the files are.
	// It travels inside the bundle so it survives being packed into an
	// archive and unpacked again -- a sibling file would not.
	SignatureFileName = SumsFileName + ".minisig"

	// PublicKeyFileName is the vendor's minisign public key, the file
	// `minisign -G` writes. SumsFileName lists it like any other file, so
	// the signature covers it. An installation with no trusted key may
	// trust it on first use (RFC 0052); nothing else does.
	PublicKeyFileName = "minisign.pub"

	// MaxSumsSize bounds SumsFileName and PQSumsFileName: a manager reads
	// neither further before anything has vouched for it (RFC 0078 D1),
	// and `release build` refuses to write a longer list, so a bundle it
	// builds is one every manager reads. 20,000 entries, the extraction
	// limit, fit at about 200 bytes a line.
	MaxSumsSize = 4 << 20

	// PQSumsFileName is the bundle's second manifest (RFC 0078 rows 8 and
	// 11), in SumsFileName's format, listing every file except the four
	// manifest and signature files. SumsFileName lists it, and with its
	// line and PQSignatureFileName's set aside must agree with it exactly.
	PQSumsFileName = "PQSUMS"

	// PQSignatureFileName is the post-quantum signature set over
	// PQSumsFileName's bytes.
	PQSignatureFileName = PQSumsFileName + SignaturesExt

	// SignaturesExt is the suffix of a signature set beside the file it
	// signs (RFC 0078 §5.2).
	SignaturesExt = ".sigs"

	// ManagerSignaturesFileName is a manager release's post-quantum
	// signature set over its SumsFileName (RFC 0078 §5.4). A product
	// bundle's is PQSignatureFileName, over PQSUMS.
	ManagerSignaturesFileName = SumsFileName + SignaturesExt
)

// Expectation is what a bundle must satisfy.
type Expectation struct {
	// Digest is the expected content digest, "sha256:...". Empty means the
	// digest is computed and recorded but not compared.
	Digest string

	// SignaturePath is the detached signature, when one accompanies the
	// bundle.
	SignaturePath string

	// PublicKeys are the keys any signature must verify against.
	PublicKeys []string

	// Required makes a missing signature an error. It comes from
	// installation policy (require_signature), or from a vendor's
	// --signing-key on a build machine, never from the bundle -- a bundle
	// asserting it needs no signature would defeat the check. It means a
	// signature of each suite a key is given of: minisign's, and ML-DSA's
	// where a key of it is trusted (RFC 0078 D3 and D11, #776).
	Required bool

	// Authoring marks a check a vendor asked for on a build machine, where
	// Required comes from their --signing-key rather than from an
	// installation. It changes only the wording of a refusal, as there is
	// no require_signature there to point at, and the minisign verifier's
	// reading of a --signing-key that names no minisign key: no opinion of
	// that suite (RFC 0078 D11).
	Authoring bool
}

// DigestString formats a raw hash as a prefixed digest.
func DigestString(algo string, sum []byte) string {
	return fmt.Sprintf("%s:%x", algo, sum)
}

// UnparseableRef stands in for a reference RedactRefCredentials cannot vouch
// for.
const UnparseableRef = domain.UnparseableURL

// RedactRefCredentials strips anything secret from a reference before it is
// written to state or shown to anyone.
//
// A reference is operator input and may carry a credential in two shapes:
// userinfo, as in https://user:token@host/bundle.tar.zst, and a registry
// reference whose path segment is effectively a secret. Only the first is
// mechanically recognisable, so only the first is removed -- the second is a
// judgement no parser can make.
//
// This runs before ReleaseRecord.SourceRef is persisted. That field exists so
// `update --check` has somewhere to look, and it is read back into `status`
// output, `doctor` output and the JSON envelope; a password stored there would
// surface in all three.
//
// A reference that does not parse and has an @ in it comes back as
// UnparseableRef: where its userinfo ends is exactly what the parse could not
// say, so no part of it is known to be safe to show.
func RedactRefCredentials(raw string) string { return domain.RedactURLCredentials(raw) }
