package ops

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
)

// FleetForgetOptions names one installation's objects on one target.
type FleetForgetOptions struct {
	TargetOptions

	Product        string
	InstallationID string

	// StaleAfter is how long after its row was published a machine is taken
	// for gone: DefaultFleetStaleAfter when not positive. A row that names a
	// longer heartbeat is given that long.
	StaleAfter time.Duration
}

// FleetForgetReport is what `fleet forget` deleted, or on a dry run would.
type FleetForgetReport struct {
	Target         string `json:"target"`
	Product        string `json:"product"`
	InstallationID string `json:"installation_id"`

	// RowPublishedAt is the row's published_at as it read, unverified: nil
	// when there was no row, or none that said when.
	RowPublishedAt *domain.Time `json:"row_published_at,omitempty"`

	// Keys are the objects deleted, the row first, whether each was there or
	// not.
	Keys   []string `json:"keys"`
	DryRun bool     `json:"dry_run,omitempty"`
}

// FleetForget deletes one installation's fleet row from a target, in a call
// of its own, and then its signatures, facts and identity object, as a
// removal does (RFC 0034 row 18; #726). It is the authority's way to remove a
// gone machine's objects, and acts on no machine (RFC 0026 decision 2).
//
// Without Force it refuses an installation of that id on this machine, a
// record of the product's here that it cannot read, a row published within
// StaleAfter, and a row it cannot read: each may be a
// machine that still publishes, which would put its row back and lose its
// facts until then. The row is read unverified: its time is reported, and
// used only to refuse. Nothing is locked or attested, and nothing on this
// machine changes.
func FleetForget(ctx context.Context, d *Deps, opts FleetForgetOptions) (FleetForgetReport, error) {
	report := FleetForgetReport{Product: opts.Product, InstallationID: opts.InstallationID, DryRun: opts.DryRun}
	switch {
	case d.Objects == nil:
		return report, domain.Internal(nil, "fleet forget needs a target registry")
	case opts.URL == "":
		return report, domain.Usage("fleet forget needs --target, where the row is")
	case opts.Product == "":
		return report, domain.Usage("fleet forget needs --product, the installation's product")
	}
	row, rest, err := fleetObjectKeys(opts.Product, opts.InstallationID)
	if err != nil {
		return report, err
	}
	report.Keys = append([]string{row}, rest...)
	if !opts.Force {
		here, record, err := d.installedHere(ctx, opts.Product, opts.InstallationID)
		switch {
		case err != nil:
			reason := domain.AsError(err).Message
			if pe := (*fs.PathError)(nil); errors.As(err, &pe) {
				reason += ": " + pe.Err.Error()
			}
			return report, domain.Usage("cannot tell whether %s %s is installed on this machine: %s",
				opts.Product, opts.InstallationID, reason).
				WithHint("this machine's record is %s; if that installation is gone, --force forgets the row", record)
		case here:
			return report, domain.Usage("%s %s is installed on this machine", opts.Product, opts.InstallationID).
				WithHint("`morzer installation remove` deletes its row with it; --force forgets the row and leaves the installation, whose next publish writes it again")
		}
	}

	// The target may be a git repository (RFC 0069 decision 1).
	opts.Sync = true
	targets, err := d.targetsFor(ctx, opts.TargetOptions)
	if err != nil {
		return report, err
	}
	target := targets[0]
	report.Target = target.String()

	data, err := d.Objects.GetObject(ctx, target, row)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// What a crash or a stray publish leaves: the rest, without a row.
	case err != nil:
		if !opts.Force {
			return report, domain.Usage("cannot read the row of %s %s on %s, so cannot tell whether its machine still publishes: %s",
				opts.Product, opts.InstallationID, target, domain.AsError(err).Message).
				WithHint("--force forgets it unread")
		}
	default:
		// Any schema's: published_at and heartbeat are read alike by every
		// manager, and a row that names neither is not a machine's.
		var seen domain.FleetRow
		_ = json.Unmarshal(data, &seen)
		if !seen.PublishedAt.IsZero() {
			report.RowPublishedAt = &seen.PublishedAt
			staleAfter := opts.StaleAfter
			if staleAfter <= 0 {
				staleAfter = DefaultFleetStaleAfter
			}
			if !opts.Force && !seen.Stale(d.now(), staleAfter) {
				return report, domain.Usage("the row of %s %s on %s was published at %s, so its machine may still publish",
					opts.Product, opts.InstallationID, target, seen.PublishedAt.Format(time.RFC3339)).
					WithHint("a machine that is gone stops publishing: run it once the row is older than --stale-after (%s), or with --force", staleAfter)
			}
		}
	}
	if opts.DryRun {
		return report, nil
	}

	if _, err := d.Objects.DeleteObjects(ctx, target, []string{row}); err != nil {
		return report, domain.BackupError(err, "%s refused to delete the row of %s %s, and nothing was deleted: %s",
			target, opts.Product, opts.InstallationID, domain.AsError(err).Message)
	}
	if _, err := d.Objects.DeleteObjects(ctx, target, rest); err != nil {
		return report, domain.BackupError(err, "the row of %s %s is gone from %s, and its signatures, facts and identity object may stay: %s",
			opts.Product, opts.InstallationID, target, domain.AsError(err).Message).
			WithHint("run it again: with the row gone, it deletes the rest")
	}
	return report, nil
}

// installedHere is whether this machine holds product's installation with
// id, and the record it read. A record that is there and does not read is an
// error, never absence: it may be that installation.
func (d *Deps) installedHere(ctx context.Context, product, id string) (bool, string, error) {
	if d.StateFor == nil {
		return false, "", nil
	}
	scoped := d.forInstallation(product)
	record := scoped.Paths.InstallationState()
	if there, err := scoped.State.InstallationExists(ctx); err != nil || !there {
		if err == nil {
			err = linkToNothing(record, scoped.Paths.VarDir)
		}
		return false, record, err
	}
	inst, err := scoped.State.LoadInstallation(ctx)
	if err != nil {
		return false, record, err
	}
	return inst.ID == id, record, nil
}

// linkToNothing is an error when path, or a directory above it up to root, is
// a symbolic link to nothing: a record on a volume that is not mounted reads
// as absent, and may be a live installation's.
func linkToNothing(path, root string) error {
	for p := path; ; p = filepath.Dir(p) {
		if info, err := os.Lstat(p); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
				return domain.InstallationError(domain.ErrInstallation, "%s is a link to nothing", p)
			}
		}
		if p == root || p == filepath.Dir(p) {
			return nil
		}
	}
}
