package ops

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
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
// Without Force it refuses an installation of that id on this machine, a row
// published within StaleAfter, and a row it cannot read: each may be a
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
	if !opts.Force && d.installedHere(ctx, opts.Product, opts.InstallationID) {
		return report, domain.Usage("%s %s is installed on this machine", opts.Product, opts.InstallationID).
			WithHint("`morzer installation remove` deletes its row with it; --force forgets the row and leaves the installation, whose next publish writes it again")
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
// id. One it cannot read is not taken for it.
func (d *Deps) installedHere(ctx context.Context, product, id string) bool {
	if d.StateFor == nil {
		return false
	}
	inst, err := d.forInstallation(product).State.LoadInstallation(ctx)
	return err == nil && inst.ID == id
}
