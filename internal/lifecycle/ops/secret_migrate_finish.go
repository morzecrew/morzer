package ops

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
)

// SecretMigrateFinishReport is what --finish removed, or would, and the backup
// it verified first; the --json shape.
type SecretMigrateFinishReport struct {
	// Backup is the backup taken since the migration that was verified.
	// Empty when nothing was left to remove.
	Backup string `json:"backup,omitempty"`

	// Removed are the old identity, state and sidecar.
	Removed []string `json:"removed"`

	DryRun bool `json:"dry_run"`
}

// finishPlan is what --finish found, read again under the lock.
type finishPlan struct {
	inst   domain.Installation
	left   []string
	backup ports.BackupRef
}

// secretMigrateFinish removes the old identity, state and sidecar a committed
// migration kept, once a backup taken since it verifies (RFC 0077 §5.5, step
// 7, row 8; log, PR 2b).
func secretMigrateFinish(ctx context.Context, d *Deps, migrator ports.SecretSuiteMigrator,
	opts SecretMigrateOptions) (Result, error) {
	if opts.To != "" || len(opts.Recovery)+len(opts.Operator)+len(opts.RecoveryAnswers) > 0 {
		return Result{}, domain.Usage("--finish takes none of the flags that start a migration")
	}
	// With --resume, a --finish that stopped, even one killed outright, whose
	// record would otherwise refuse the next run.
	var prior *domain.OperationRecord
	if opts.Resume {
		var err error
		if prior, err = d.findResumable(ctx, domain.OpTypeSecretMigrateFinish); err != nil {
			return Result{}, err
		}
	}
	plan, err := d.planFinish(ctx, migrator)
	if err != nil {
		return Result{}, err
	}
	report := SecretMigrateFinishReport{Removed: []string{}, DryRun: opts.DryRun}
	// A resumed run with nothing left still runs, so its record is closed.
	if len(plan.left) == 0 && prior == nil {
		return Result{Data: report, Summary: "nothing to finish: the migration kept no old identity or state, " +
			"or they were removed before"}, nil
	}
	if err := d.gateUnfinished(ctx, excludeID(prior)); err != nil {
		return Result{}, err
	}

	opID := d.newOpID()
	var result engine.Result
	runErr := d.withResumeLock(ctx, opID, prior, domain.OpTypeSecretMigrateFinish, opts.Options, func(ctx context.Context) error {
		if opts.Resume {
			if prior, err = d.refreshResumable(ctx, domain.OpTypeSecretMigrateFinish, prior); err != nil {
				return err
			}
		}
		if err := d.gateUnfinished(ctx, excludeID(prior)); err != nil {
			return err
		}
		if plan, err = d.planFinish(ctx, migrator); err != nil {
			return err
		}
		op := engine.Operation{
			ID:          opID,
			Type:        domain.OpTypeSecretMigrateFinish,
			Description: "remove the identity and secret state the migration kept",
			Steps:       finishSteps(d, plan, migrator),
		}
		// The backup that let the old keys go, for whoever audits it; a
		// resume with nothing left verified none.
		if !plan.backup.IsZero() {
			op.Flags = map[string]string{"backup": plan.backup.ID}
		}
		result, err = d.Engine.Run(ctx, op, d.engineOptions(opts.Options, plan.inst.ID, prior))
		return err
	})
	if result.Record.ID == "" {
		return Result{}, runErr
	}
	// Removed only once they are: a run that failed removed nothing it can
	// vouch for, and a plan's list is what it would remove.
	report.Backup = plan.backup.ID
	if runErr == nil {
		report.Removed = plan.left
	}
	out := Result{Record: result.Record, Data: report}
	if opts.DryRun {
		out.Summary = fmt.Sprintf("would verify backup %s, taken since the migration, then remove %d files: %s",
			plan.backup.ID, len(plan.left), strings.Join(plan.left, ", "))
		return out, runErr
	}

	d.notifyFinished(ctx, result.Record.ID, domain.OpTypeSecretMigrateFinish, result.Record, runErr)
	after, err := d.State.LoadInstallation(ctx)
	if err != nil {
		after = plan.inst
	}
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		current = domain.ReleaseRecord{}
	}
	emitAttestation(ctx, d, result.Record, attestationInputs(after, domain.Release{}, current, domain.Version{}, nil))
	if runErr != nil {
		return out, runErr
	}
	if len(plan.left) == 0 {
		out.Summary = "closed the --finish that stopped: nothing was left to remove"
		return out, nil
	}
	out.Summary = fmt.Sprintf("verified backup %s and removed the old identity and secret state: %s\n"+
		"Keep the old recovery keys offline while a backup taken before the migration is retained: "+
		"the new keys do not open it.", plan.backup.ID, strings.Join(plan.left, ", "))
	return out, nil
}

// planFinish refuses what --finish cannot do and finds the backup it verifies.
func (d *Deps) planFinish(ctx context.Context, migrator ports.SecretSuiteMigrator) (finishPlan, error) {
	var plan finishPlan
	var err error
	if plan.inst, err = d.loadInstallation(ctx); err != nil {
		return plan, err
	}
	// First: a commit cut before it recorded the floor is still a migration.
	pending, err := migrator.MigrationPending()
	if err != nil {
		return plan, err
	}
	if pending {
		return plan, domain.Usage("a migration of the secret state did not finish").
			WithHint("run `morzer secret recipients migrate --resume` to finish it")
	}
	if plan.inst.Crypto.SecretsMode() != domain.CryptoHybrid || plan.inst.Crypto.Secrets == nil {
		return plan, domain.Usage("no migration to finish: the secret state was not moved to hybrid keys").
			WithHint("`morzer secret recipients migrate --to hybrid --recovery age1pq1… --dry-run` plans the move")
	}
	if plan.left, err = migrator.PreviousLeft(); err != nil || len(plan.left) == 0 {
		return plan, err
	}
	since := plan.inst.Crypto.Secrets.Since
	backup, taken, err := d.backupSince(ctx, since)
	if err != nil {
		return plan, err
	}
	at := since.UTC().Format(time.RFC3339)
	if !taken {
		return plan, domain.Usage("no backup has been taken since the migration on %s, and the old keys "+
			"go only once one verifies", at).
			WithHint("take one with `morzer backup`, then run --finish again")
	}
	if backup.IsZero() {
		return plan, domain.Usage("no backup taken since the migration on %s carries the installation export, "+
			"and the old keys go only once one that does verifies", at).
			WithHint("take one with `morzer backup`, with no --component, then run --finish again")
	}
	plan.backup = backup
	return plan, nil
}

// backupSince is the newest local backup taken since the migration that
// carries the installation export: one encrypted to the keys of its moment,
// the new set, and holding the migrated state. A backup can leave the export
// out, and one that does holds no state to recover from. since is kept to
// the second, so a backup in that same second may predate the commit: there
// only the migration's own backup, which follows the commit, counts. taken
// says whether any backup at all was taken since.
func (d *Deps) backupSince(ctx context.Context, since domain.Time) (ref ports.BackupRef, taken bool, err error) {
	if d.Backup == nil {
		return ports.BackupRef{}, false, domain.BackupError(domain.ErrUnsupported, "no backup engine is configured").
			WithHint("the engine is built from the installed release; `morzer doctor` says why it does not load")
	}
	refs, err := d.Backup.List(ctx)
	if err != nil {
		return ports.BackupRef{}, false, err
	}
	var newer []ports.BackupRef
	for _, ref := range refs {
		if !ref.At.Before(since.Time) {
			newer = append(newer, ref)
		}
	}
	slices.SortFunc(newer, func(a, b ports.BackupRef) int { return b.At.Compare(a.At.Time) })
	for _, ref := range newer {
		m, err := d.Backup.Inspect(ctx, ref)
		if err != nil {
			return ports.BackupRef{}, true, err
		}
		if ref.At.Equal(since.Time) && m.Reason != migrationBackupReason {
			continue
		}
		taken = true
		if _, ok := exportRecord(m); ok {
			return ref, true, nil
		}
	}
	return ports.BackupRef{}, taken, nil
}

func finishSteps(d *Deps, plan finishPlan, migrator ports.SecretSuiteMigrator) []engine.Step {
	return []engine.Step{
		{
			ID:          "verify-backup",
			Description: "verify the backup taken since the migration",
			Idempotent:  true,
			OnFailure:   engine.Abort,
			Timeout:     time.Hour,
			PlanDetail: func(context.Context, *engine.State) (string, string) {
				return "backup " + plan.backup.ID, ""
			},
			Execute: func(ctx context.Context, st *engine.State) error {
				if len(plan.left) == 0 {
					st.Detail("nothing left to remove")
					return nil
				}
				if err := d.Backup.Verify(ctx, plan.backup); err != nil {
					return domain.BackupError(err, "backup %s, taken since the migration, does not verify: %s",
						plan.backup.ID, domain.AsError(err).Message).
						WithHint("take another with `morzer backup`, then run --finish again")
				}
				st.Detail("backup %s", plan.backup.ID)
				return nil
			},
		},
		{
			ID:          "remove-previous",
			Description: "remove the identity and secret state the migration kept",
			Idempotent:  true,
			OnFailure:   engine.Abort,
			Timeout:     time.Minute,
			PlanDetail: func(context.Context, *engine.State) (string, string) {
				return strings.Join(plan.left, ", "), ""
			},
			Execute: func(ctx context.Context, st *engine.State) error {
				if err := migrator.FinishMigration(ctx); err != nil {
					return err
				}
				st.Detail("%d files", len(plan.left))
				return nil
			},
		},
	}
}
