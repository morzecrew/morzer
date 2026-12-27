package ports

import (
	"context"
	"errors"
	"fmt"
	"runtime"

	"github.com/morzecrew/morzer/internal/domain"
)

// ManagerFeed says which releases of the manager itself are published (RFC
// 0046). It is about this binary, never about a product's releases, which
// come from the vendor's ReleaseSource.
type ManagerFeed interface {
	// Newest is the highest published release that is neither a draft nor
	// a prerelease, the one SECURITY.md supports, and installable the
	// highest of those that publishes an archive for goos/goarch, as
	// ManagerArchiveFor names it: what that platform can update to. A
	// release built without a platform's acceptance record carries none
	// for it, so the two may differ.
	Newest(ctx context.Context, goos, goarch string) (newest, installable ManagerRelease, err error)

	// Download writes the three files of release v that a self-update
	// reads into dir: this platform's archive, SumsFileName and
	// SignatureFileName. It proves nothing about them; ManagerUnpacker
	// does. A release that is not published, or carries no archive for this
	// platform, is ErrManagerNotPublished.
	Download(ctx context.Context, v domain.Version, dir string) error
}

// ErrManagerNotPublished marks a release of the manager that this platform
// cannot install: there is none by that version, or it carries no archive for
// it. A feed that did not answer is any other error.
var ErrManagerNotPublished = errors.New("not published")

// ManagerRelease is one published release of the manager.
type ManagerRelease struct {
	Version domain.Version

	// URL is the release's page, where its notes are.
	URL string
}

// ManagerArchive is the name the release pipeline gives release v's archive
// for the platform this binary was built for.
func ManagerArchive(v domain.Version) string {
	return ManagerArchiveFor(v, runtime.GOOS, runtime.GOARCH)
}

// ManagerArchiveFor is ManagerArchive for another platform: a zip on Windows,
// which a stock Windows opens with Expand-Archive and has no zstd for (RFC 0079
// decision 9), a tar.zst everywhere else.
func ManagerArchiveFor(v domain.Version, goos, goarch string) string {
	return fmt.Sprintf("morzer_%s_%s_%s%s", v, goos, goarch, ManagerArchiveExt(goos))
}

// ManagerArchiveExt is the extension of goos's manager archive.
func ManagerArchiveExt(goos string) string {
	if goos == "windows" {
		return ".zip"
	}
	return ".tar.zst"
}

// ManagerUnpacker turns a manager release's files into a binary this machine
// may run (RFC 0046 §5.3). Everything that decides whether a binary is
// trusted lives behind it, so the one key it checks against cannot be
// replaced by anything an operator or an installation configures (decision 6).
type ManagerUnpacker interface {
	// Target is the version of this platform's archive that dir's
	// SumsFileName names, which is what `self-update --from` installs
	// (decision 14).
	Target(dir string) (domain.Version, error)

	// Unpack verifies dir's SignatureFileName over SumsFileName with the
	// key this binary embeds, then release v's archive against its own
	// line, and writes the binary the archive carries to dst, executable.
	Unpack(ctx context.Context, dir string, v domain.Version, dst string) error

	// Version runs the binary at path and returns the version it reports.
	Version(ctx context.Context, path string) (domain.Version, error)

	// Prove runs the binary at path as `manager-proof --json`, over the
	// installations under root when it is not empty, and returns what it
	// made of each (spec 0089 §5.4). An error is a binary that did not
	// answer.
	Prove(ctx context.Context, path, root string) ([]InstallationProof, error)

	// Keys are the keys a manager release is verified against, as text
	// domain.ParsePublicKey reads: the minisign key this binary embeds,
	// then any ML-DSA root.
	Keys() []string
}

// What a manager's proof makes of one installation.
const (
	// ProofOK is an installation that manager can carry on.
	ProofOK = "ok"

	// ProofUnreachable is one whose sync target did not answer, which says
	// nothing about the manager.
	ProofUnreachable = "unreachable"

	// ProofFailed is one that manager cannot carry on.
	ProofFailed = "failed"
)

// InstallationProof is one installation's part of a manager's proof.
type InstallationProof struct {
	Product string `json:"product"`
	Result  string `json:"result"`

	// Message says why, for any result but ok.
	Message string `json:"message,omitempty"`
}
