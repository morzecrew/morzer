package ops

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// FetchIntoStore places a verified bundle in the release store without making
// it current.
//
// One implementation for both callers. `release fetch` is an operator typing a
// reference; channel staging is a poll acting on one it resolved itself, and the
// two must land identical bundles under identical rules -- the signature policy
// above all. Two copies of this would drift in the direction they always drift:
// the automated path grows lenient, because that is the one somebody is fighting
// at three in the morning.
//
// The bundle is verified against *this machine's* policy rather than a default.
// A fetch that accepted an unsigned bundle would leave one in the store for
// `update --to` to install later, which is the same compromise arriving by a
// longer route.
func FetchIntoStore(
	ctx context.Context, d *Deps, ref ports.Ref, resolved ports.ResolvedRelease,
) (rel domain.Release, alreadyPresent bool, err error) {
	dest := d.Paths.ReleaseDir(resolved.Version.String())

	// The policy is read before anything is downloaded *or* accepted from
	// the store, and absence is the only policy-free case -- asked about on
	// its own terms rather than inferred from a load that failed. A state
	// file that exists and cannot be parsed says nothing about whether
	// signatures are required, and treating "cannot tell" as "not required"
	// is how a machine with a pinned key ends up admitting a bundle on its
	// content digest alone, which any registry that served those bytes can
	// satisfy.
	expect := ports.Expectation{Digest: resolved.Digest}
	exists, err := d.State.InstallationExists(ctx)
	if err != nil {
		return domain.Release{}, false, err
	}
	if exists {
		inst, err := d.State.LoadInstallation(ctx)
		if err != nil {
			return domain.Release{}, false, err
		}
		expect.Required = inst.Policy.RequireSignature
		expect.PublicKeys = inst.Policy.SigningKeys
	}

	// A version already present with a different digest is a conflict, not
	// something to overwrite: two different bundles claiming one version is
	// exactly what content-addressed identity exists to catch.
	if existing, loadErr := release.Load(dest); loadErr == nil {
		if !atomicfs.SameDigest(existing.Digest, resolved.Digest) {
			return domain.Release{}, false, differentDigest(resolved.Version, existing.Digest, resolved.Digest)
		}
		// Checked against *today's* policy, not against whatever was in
		// force when it arrived. A bundle fetched before an installation
		// existed, or before `require_signature` was turned on, is
		// otherwise reported as present and usable by a machine that
		// would now refuse it -- which is how a poll comes to stage a
		// release, `status` to offer it, and `update --check` to print
		// its notes for something the update itself aborts on.
		//
		// Not removed on failure, unlike a bundle this call fetched. The
		// store entry predates the policy that now rejects it; deleting
		// an operator's release because a rule tightened is a decision
		// they get to make.
		if err := d.Verifier.Verify(ctx, ports.BundlePath(dest), expect); err != nil {
			return domain.Release{}, false, err
		}
		return existing, true, nil
	}

	// Fetched into a directory of its own beside the store, checked there,
	// and moved into place whole. `release fetch` takes no deployment lock,
	// so another fetch of this version may be running: a failure removes
	// only what this one wrote, and the store never holds a version half
	// written. Beside the store rather than in it, which every reader of the
	// store takes to hold only releases, and on its file system, so the move
	// is a rename. One a killed fetch left is removed as staging's are.
	if err := atomicfs.MkdirAll(d.Paths.ReleasesDir(), 0o755); err != nil {
		return domain.Release{}, false, err
	}
	for _, dir := range d.staleFetchStaging() {
		_ = atomicfs.RemoveAll(dir)
	}
	work, err := os.MkdirTemp(d.Paths.OptDir, storeFetchPrefix)
	if err != nil {
		return domain.Release{}, false, domain.Internal(err, "cannot make a directory to fetch release %s into", resolved.Version)
	}
	defer func() { _ = atomicfs.RemoveAll(work) }()
	fetched := filepath.Join(work, "bundle")

	if _, err := d.Source.Fetch(ctx, ref, fetched); err != nil {
		return domain.Release{}, false, err
	}
	// A bundle that failed verification never reaches the store, where it
	// would be one `update --to` away from being installed by an operator
	// who did not see this error.
	if err := d.Verifier.Verify(ctx, ports.BundlePath(fetched), expect); err != nil {
		return domain.Release{}, false, err
	}
	if _, err := release.Load(fetched); err != nil {
		return domain.Release{}, false, err
	}
	// Every directory entry inside the tree before the tree's own, as
	// update's stage step does: file contents were fsynced as they were
	// written, and without the directories a power cut can keep the moved
	// release while losing entries inside it.
	atomicfs.SyncTree(fetched)
	if err := os.Rename(fetched, dest); err != nil {
		existing, err := d.placeOver(ctx, fetched, dest, resolved, err)
		if err != nil {
			return domain.Release{}, false, err
		}
		if existing.Root != "" {
			return existing, true, nil
		}
	}
	atomicfs.SyncDir(d.Paths.ReleasesDir())

	rel, err = release.Load(dest)
	if err != nil {
		return domain.Release{}, false, err
	}
	return rel, false, nil
}

// placeOver is the move of a checked bundle into place when the rename found
// something at dest. A release there, another fetch's copy of this version, is
// returned if it is the same bundle. A tree that will not load, which a fetch
// killed while it wrote straight into the store leaves, is moved aside as
// stage-release moves one, and the bundle moved in: the version is fetched
// again without anyone removing a directory by hand. A zero Release with no
// error means the bundle is at dest.
func (d *Deps) placeOver(ctx context.Context, fetched, dest string, resolved ports.ResolvedRelease, renameErr error) (domain.Release, error) {
	kept := func() (domain.Release, error) {
		existing, err := release.Load(dest)
		if err != nil {
			return domain.Release{}, domain.Internal(renameErr, "cannot move release %s into the store", resolved.Version)
		}
		if !atomicfs.SameDigest(existing.Digest, resolved.Digest) {
			return domain.Release{}, differentDigest(resolved.Version, existing.Digest, resolved.Digest)
		}
		return existing, nil
	}
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return domain.Release{}, err
	}
	found, aside, err := d.clearUnreadable(ctx, dest, current.Root)
	if err != nil {
		return domain.Release{}, err
	}
	if found {
		return kept()
	}
	if err := os.Rename(fetched, dest); err != nil {
		return kept()
	}
	if aside != "" {
		d.warnf("moved an unreadable tree at %s aside as %s; it is kept until the next tree needs moving aside",
			dest, filepath.Base(aside))
	}
	return domain.Release{}, nil
}

// storeLock serialises what moves a tree aside from the release store, a
// fetch and an update's stage step: `release fetch` takes no deployment lock.
const storeLock = "release-store"

// clearUnreadable moves the tree at root aside when it will not load, as
// moveAsDebris does, and reports whether a release is there instead. Read
// under the store lock, so a tree is never moved once another fetch or an
// update has moved a release in. The installed release, by its record (live)
// or by what `current` names, is never moved: a record a partial restore
// left without a root still has the link.
func (d *Deps) clearUnreadable(ctx context.Context, root, live string) (found bool, aside string, err error) {
	if d.Locker != nil {
		unlock, err := d.Locker.Acquire(ctx, storeLock, ports.LockOptions{
			Wait:  true,
			Owner: ports.LockOwner{PID: os.Getpid(), Type: storeLock, StartedAt: domain.NewTime(d.now())},
		})
		if err != nil {
			return false, "", err
		}
		defer func() { _ = unlock() }()
	}
	if _, err := release.Load(root); err == nil {
		return true, "", nil
	}
	if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
		return false, "", nil
	}
	if link, _ := os.Readlink(d.Paths.CurrentLink()); root == live || root == link {
		return false, "", unreadableLiveRelease(root)
	}
	aside, err = moveAsDebris(root)
	return false, aside, err
}

// differentDigest is the refusal of a bundle claiming a version the store
// holds with other content.
func differentDigest(version domain.Version, installed, incoming string) error {
	return domain.ValidationError(domain.ErrDigestMismatch,
		"release %s is already installed with a different digest", version).
		WithHint("installed %s, incoming %s — these are different bundles "+
			"claiming the same version. A vendor iterating on a release "+
			"should publish a prerelease (1.4.1-dev.7.gabc1234) rather "+
			"than republishing one",
			shortDigest(installed), shortDigest(incoming))
}
