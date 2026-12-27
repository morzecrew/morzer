package ops

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// managerProofTimeout bounds the whole proof (spec 0089 row 7): a variable so
// a test need not wait it out.
var managerProofTimeout = 5 * time.Minute

// What the proof makes of one installation.
const (
	// ProofOK is an installation this manager can carry on.
	ProofOK = "ok"

	// ProofUnreachable is one whose sync target did not answer, which says
	// nothing about this manager.
	ProofUnreachable = "unreachable"

	// ProofFailed is one this manager cannot carry on.
	ProofFailed = "failed"
)

// ManagerProof is this manager's answer to the older one that would swap it
// in (spec 0089 §5.4). An older manager reads it, so a field is only ever
// added.
type ManagerProof struct {
	Installations []InstallationProof `json:"installations"`
}

// InstallationProof is one installation's part of it.
type InstallationProof struct {
	Product string `json:"product"`
	Result  string `json:"result"`

	// Message says why, for any result but ok.
	Message string `json:"message,omitempty"`
}

// errProofUnreachable marks a sync target that was asked and did not answer.
var errProofUnreachable = errors.New("unreachable")

// ProveManager says whether this manager can carry on every installation on
// the machine from the state it is in. It writes nothing and takes no lock:
// the manager that runs it is still the machine's.
//
// scoped is the dependencies of one installation, whose secrets and targets
// are its own. A directory discovery cannot read is left out: the caller
// discovers the same ones, and refuses the update for it (row 2).
func ProveManager(
	ctx context.Context, d *Deps, scoped func(ctx context.Context, product string) (*Deps, error),
) (ManagerProof, error) {
	inv, err := DiscoverProducts(d.Paths.Root())
	if err != nil {
		return ManagerProof{}, err
	}
	bounded, cancel := context.WithTimeout(ctx, managerProofTimeout)
	defer cancel()

	// A list, never null, for the manager reading it.
	out := ManagerProof{Installations: []InstallationProof{}}
	for _, product := range inv.Products {
		own, err := scoped(bounded, product)
		if err == nil {
			err = own.proveInstallation(bounded)
			// Its own registry, whose SSH connection nothing else ends.
			if c, ok := own.Targets.(io.Closer); ok {
				_ = c.Close()
			}
		}
		if ctx.Err() != nil {
			return ManagerProof{}, ctx.Err()
		}
		proof := InstallationProof{Product: product, Result: ProofOK}
		switch {
		case bounded.Err() != nil:
			// Whatever the deadline made of the call it cut short, and
			// one that ended well too late: reading files does not stop
			// for it.
			proof.Result = ProofFailed
			proof.Message = "the proof did not finish within " + managerProofTimeout.String()
		case err == nil:
		case errors.Is(err, errProofUnreachable):
			proof.Result, proof.Message = ProofUnreachable, d.redacted(errors.New(domain.AsError(err).Message))
		default:
			proof.Result, proof.Message = ProofFailed, d.redacted(err)
		}
		out.Installations = append(out.Installations, proof)
	}
	return out, nil
}

// proveInstallation reads what the next operation and the next sync would.
func (d *Deps) proveInstallation(ctx context.Context) error {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return err
	}
	if err := d.canDrive(inst.RuntimeName()); err != nil {
		return err
	}
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return err
	}
	// Where apply looks, the current link included, and an installation that
	// has none yet has nothing to load.
	switch _, err := d.currentReleaseRoot(current); {
	case errors.Is(err, domain.ErrReleaseNotFound):
	case err != nil:
		return err
	default:
		if _, err := d.resolveCurrentRelease(ctx, current); err != nil {
			return err
		}
	}
	if !inst.Sync.Enabled {
		return nil
	}
	return d.proveSync(ctx, inst)
}

// proveSync reads the newest document, applied or not, so one this manager
// cannot read is found while the older one is still in place. An expired one
// was read, which is all it is asked; one the installation has recorded as
// refused, or one older than what it applied or refused, says nothing about
// this manager, since no sync would read it, and is not.
func (d *Deps) proveSync(ctx context.Context, inst domain.Installation) error {
	checker, ok := d.Checker.(ports.CommentChecker)
	if !ok || d.Objects == nil {
		return domain.Internal(nil, "sync needs a signature checker and a target registry")
	}
	// Not unreachable, as a cycle records it: nothing was asked yet, so
	// waiting would change nothing.
	target, err := d.resolveSyncTarget(ctx, syncTargetConfig(inst.Sync))
	if err != nil {
		return err
	}
	prefix := domain.DesiredStatePrefix(inst.Product, inst.ID)
	keys, err := d.Objects.ObjectKeys(ctx, target, strings.TrimSuffix(prefix, "/"))
	if err != nil {
		return unreachableProof("cannot list the sync target: %s", domain.AsError(err).Message)
	}
	serial, found := newestCompletePair(prefix, keys)
	applied, refused := syncSerials(inst.Sync, inst.Sync.Authority.KeyID())
	if !found || serial < applied || serial <= refused {
		return nil
	}
	_, outcome, err := d.readDesiredState(ctx, inst, checker, target, serial)
	switch {
	case err != nil:
		return err
	case outcome == domain.SyncUnreachable:
		return unreachableProof("cannot fetch desired-state document %d", serial)
	case outcome == domain.SyncBadSignature:
		return domain.ValidationError(nil, "desired-state document %d is not signed by sync.authority", serial)
	}
	// Absent: removed between the listing and the fetch.
	return nil
}

func unreachableProof(format string, args ...any) error {
	return domain.ValidationError(errProofUnreachable, format, args...)
}
