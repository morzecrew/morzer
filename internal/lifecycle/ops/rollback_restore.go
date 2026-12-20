package ops

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// flagReturnTo journals the release a restore returns to, so a resume returns
// to the same one (#806).
const flagReturnTo = "return_to"

// flagReturnSchema journals the schema of the backup a return uses.
const flagReturnSchema = "return_schema"

// rollbackWithBackup is `rollback --restore`: the way back once a rollback is
// refused because the database has moved past what the release returned to
// reads (#806). A plain restore cannot be it, since it puts the backup back
// under the release installed now and runs that release's migrations again.
func rollbackWithBackup(ctx context.Context, d *Deps, opts RollbackOptions) (Result, error) {
	if opts.Resume {
		return Result{}, domain.Usage("a return with a backup is resumed as the restore it is journaled as").
			WithHint("run `morzer restore --resume --force --confirm <installation-id>`")
	}
	_, target, err := d.rollbackEndpoints(ctx, opts.To)
	if err != nil {
		return Result{}, err
	}
	return Restore(ctx, d, RestoreOptions{
		Options:                 opts.Options,
		BackupID:                opts.BackupID,
		ConfirmedInstallationID: opts.ConfirmedInstallationID,
		IdentityFile:            opts.IdentityFile,
		ReturnTo:                target.Version.String(),
	})
}

// returnWithBackup is a restore that returns to an older release: one
// journaled restore, so `restore --resume` finishes it. Restore has already
// asked for --force and the typed id, and read a resumed record's flags.
func returnWithBackup(
	ctx context.Context, d *Deps, inst domain.Installation, opts RestoreOptions, prior *domain.OperationRecord,
) (Result, error) {
	if err := refuseWhileStopped(inst, "`morzer rollback --restore`"); err != nil {
		return Result{}, err
	}
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return Result{}, err
	}
	leaving, target, err := d.returnEndpoints(ctx, current, opts.ReturnTo, prior)
	if err != nil {
		return Result{}, err
	}
	leavingRel, err := release.Load(leaving.Root)
	if err != nil {
		return Result{}, err
	}
	targetRel, err := release.Load(target.Root)
	if err != nil {
		return Result{}, domain.InstallationError(err, "release %s at %s cannot be read", target.Version, target.Root).
			WithHint("it may have been pruned; `morzer restore` puts the backup back under the installed release")
	}

	// Rollback's own refusals, but not its assessment: going past that is
	// what the backup is for.
	baseline := runtimeBaseline(inst, leavingRel)
	inst.RuntimeOptions = baseline
	if err := d.refuseRuntimeOptionChange(inst, targetRel); err != nil {
		return Result{}, err
	}
	if err := targetRel.PlatformRefusal(d.platform()); err != nil {
		return Result{}, err
	}
	if err := refuseUndeclaredProfile(inst, targetRel, nil, d.platform()); err != nil {
		return Result{}, err
	}

	var ref ports.BackupRef
	if prior != nil {
		// The id alone, as a plain restore's resume takes it.
		ref = ports.BackupRef{ID: opts.BackupID}
	} else {
		if ref, err = d.returnBackup(ctx, opts.BackupID, target.Version, inst.ID); err != nil {
			return Result{}, err
		}
		manifest, err := d.Backup.Inspect(ctx, ref)
		if err != nil {
			return Result{}, err
		}
		if !manifest.HoldsProductData() {
			return Result{}, domain.Usage("backup %s holds no product data, so there is nothing to return with", ref.ID).
				WithHint("`morzer rollback --to %s` returns without a backup when the releases allow it", target.Version)
		}
		if err := refuseNewerBackup(manifest, ref, target.Version); err != nil {
			return Result{}, err
		}
		opts.returnSchema = strconv.Itoa(manifest.SchemaAtBackup)
		// Asked here as well as where the backup is written: there it is
		// past the stop, and the release being left would stay down.
		if err := refuseOtherInstallationsBackup(manifest, inst.ID, opts.AllowCrossInstallation); err != nil {
			return Result{}, err
		}
		// Which part of a backup holds the database is the hook's to know,
		// not morzer's, but what the backup left out is on record. Said
		// before anything stops, where the database is past what the older
		// release reads: if it lives in what was left out, the older release
		// runs over the newer one's.
		if skipped := uncapturedNames(manifest.Uncaptured); skipped != "" && domain.AssessRollback(
			leavingRel.Manifest.EffectiveCompatibility(inst.RuntimeName()),
			targetRel.Manifest.EffectiveCompatibility(inst.RuntimeName()),
			current.SchemaAtInstall,
		).RestoreRequired {
			d.Bus.Publish(events.Message(events.LevelWarn,
				"backup %s did not capture %s, so %s runs over what %s left there; "+
					"if the database is kept there, return with a backup that captured it",
				ref.ID, skipped, target.Version, leaving.Version))
		}
		_, declared := targetRel.Manifest.Operation(inst.RuntimeName(), domain.OpRestore, d.platform())
		if err := manifest.CheckRestoreHook(opts.Components, target.Version, declared); err != nil {
			return Result{}, err
		}
		if err := manifest.CheckHookCapture(opts.Components, declared, targetRel.Manifest.NarrowsOperation(domain.OpBackup)); err != nil {
			return Result{}, domain.AsError(err).WithHint(
				"its release runs the backup hook only on some platforms, so the backup was taken where it did not run; " +
					"name a backup the hook wrote into with `--restore=<backup>`")
		}
		if len(opts.Components) == 0 || slices.Contains(opts.Components, ports.ComponentVolumes) {
			if err := manifest.CheckVolumeRecords(); err != nil {
				return Result{}, err
			}
		}
	}

	opID := d.newOpID()
	opts.undo = cmp.Or(excludeID(prior), opID)
	op := engine.Operation{
		ID:   opID,
		Type: domain.OpTypeRestore,
		Description: fmt.Sprintf("return %s from %s to %s with backup %s",
			inst.Product, leaving.Version, target.Version, ref.ID),
		From:  leaving.Version,
		To:    target.Version,
		Flags: restoreFlags(ref.ID, opts),
		Steps: returnSteps(d, inst, leaving, target, leavingRel, targetRel, ref, opts),
		// As an update's: before the data, an interruption puts the newer
		// release's files back and leaves it serving (#813), unless it
		// interrupts a resume.
		CompensateInterrupted: prior == nil,
	}

	var result engine.Result
	runErr := d.withResumeLock(ctx, opID, prior, domain.OpTypeRestore, opts.Options, func(ctx context.Context) error {
		var err error
		if prior != nil {
			if prior, err = d.refreshResumable(ctx, domain.OpTypeRestore, prior); err != nil {
				return err
			}
			if err := d.refuseStaleRestore(ctx, *prior, current, inst.ID); err != nil {
				return err
			}
		} else {
			// No gate on unfinished operations, as for a restore: it is
			// the recovery from one.
			if err := d.refuseIfStoppedNow(ctx, "`morzer rollback --restore`"); err != nil {
				return err
			}
			if err := d.refuseHeldByBootStep(ctx, inst, leavingRel, false); err != nil {
				return err
			}
			if err := d.refuseChangedInstallation(ctx, inst, targetRel.Manifest.Parameters); err != nil {
				return err
			}
			if !opts.DryRun {
				if err := d.persistRuntimeBaseline(ctx, baseline); err != nil {
					return err
				}
			}
		}
		if err := d.refuseMovedRelease(ctx, current); err != nil {
			return err
		}
		// As a restore's resume asks again: space and the helper can go
		// while it waits, and the key is the resume's own.
		if prior != nil && stillServes(*prior) && !opts.DryRun {
			if err := checkStaging(ctx, d, returning(inst, targetRel), targetRel, ref, opts); err != nil {
				return err
			}
		}
		if prior != nil && volumesNotBegun(*prior) && !opts.DryRun && d.restoresAVolume(ctx, ref, opts) {
			if err := requireRestoreHelper(ctx, d); err != nil {
				return err
			}
		}
		result, err = d.Engine.Run(ctx, op, d.engineOptions(opts.Options, inst.ID, prior))
		d.dropUndo(opts.Options, result.Record)
		if err == nil && result.Record.Status == domain.StatusSucceeded && !opts.DryRun {
			// As after a rollback: the release returned to may declare
			// other boot steps, and the followed channel's history
			// restarts at it.
			d.reconcileUnitsAfterConverge(ctx)
			d.lowerFollowedMarkOrWarn(ctx, target.Version)
		}
		return err
	})

	out := Result{Record: result.Record}
	d.notifyFinished(ctx, opID, domain.OpTypeRestore, result.Record, runErr)
	out.Facts = d.refreshFactsAfter(ctx, opts.Options, result.Record, runErr)
	if !opts.DryRun {
		emitAttestation(ctx, d, result.Record,
			attestationInputs(attestedInstallation(inst, targetRel, result.Record), targetRel, target, leaving.Version,
				renderedConfigFor(result.State)))
	}
	if runErr != nil {
		return out, restoreLeftBehind(result.Record, runErr, inst.ID, false)
	}
	verb := "returned"
	if opts.DryRun {
		verb = "would return"
	}
	out.Summary = fmt.Sprintf("%s %s from %s to %s with backup %s",
		verb, targetRel.Name(), leaving.Version, target.Version, ref.ID) + d.keptCopiesNote(targetRel)
	return out, nil
}

// returnEndpoints resolves the release a return leaves and the one it returns
// to. A fresh one asks what rollback asks; a resume may find the pointer
// already moved, which rollback would refuse as nothing to return to.
func (d *Deps) returnEndpoints(
	ctx context.Context, current domain.ReleaseRecord, to string, prior *domain.OperationRecord,
) (leaving, target domain.ReleaseRecord, err error) {
	if prior == nil || current.Version.String() != to {
		return d.rollbackEndpoints(ctx, to)
	}
	rel, err := d.resolveInstalled(prior.From.String())
	if err != nil {
		return leaving, target, err
	}
	return domain.ReleaseRecord{Name: rel.Name(), Version: rel.Version(), Digest: rel.Digest, Root: rel.Root}, current, nil
}

// returnBackup picks the backup a return restores: the one named, or the newest
// taken on the release returned to, which is the update's pre-update backup.
func (d *Deps) returnBackup(ctx context.Context, id string, to domain.Version, instID string) (ports.BackupRef, error) {
	if id != "" {
		return d.resolveBackupRef(ctx, id)
	}
	if ref, ok := d.backupTakenOn(ctx, to, instID); ok {
		return ref, nil
	}
	return ports.BackupRef{}, domain.BackupError(domain.ErrNotFound, "no backup was taken on %s", to).
		WithHint("run `morzer backup list` and name one with `--restore=<id>`")
}

// backupTakenOn is the newest backup of this installation taken on a release
// that holds product data, best effort: a backup that cannot be read is passed
// over, and so is one with nothing to return with or another installation's.
//
// ponytail: inspects backups newest first until one matches; the pre-update
// backup is near the top, so the scan stops early.
func (d *Deps) backupTakenOn(ctx context.Context, v domain.Version, instID string) (ports.BackupRef, bool) {
	if d.Backup == nil {
		return ports.BackupRef{}, false
	}
	backups, err := d.Backup.List(ctx)
	if err != nil {
		return ports.BackupRef{}, false
	}
	for _, b := range backups {
		if m, err := d.Backup.Inspect(ctx, b); err == nil && m.ReleaseVersion.Equal(v) &&
			m.HoldsProductData() && (instID == "" || m.InstallationID == instID) {
			return b, true
		}
	}
	return ports.BackupRef{}, false
}

// refuseNewerBackup refuses a backup taken on a release newer than the one
// returned to: its data may hold what that release never wrote, whatever its
// schema says.
func refuseNewerBackup(m ports.BackupManifest, ref ports.BackupRef, to domain.Version) error {
	if !m.ReleaseVersion.GreaterThan(to) {
		return nil
	}
	return domain.IncompatibleError(nil, "backup %s was taken on %s, newer than %s", ref.ID, m.ReleaseVersion, to).
		WithHint("return with a backup taken on %s or earlier; `morzer backup list` shows each one's release", to)
}

// refuseOtherInstallationsBackup refuses a backup that does not name this
// installation unless the operator allowed it, as the backup engine does where
// it writes: one that names none included.
func refuseOtherInstallationsBackup(m ports.BackupManifest, instID string, allowed bool) error {
	if allowed || instID == "" || m.InstallationID == instID {
		return nil
	}
	owner := "belongs to installation " + m.InstallationID
	if m.InstallationID == "" {
		owner = "names no installation"
	}
	return domain.BackupError(nil, "backup %s %s, but this machine is %s", m.ID, owner, instID).
		WithHint("if this machine is a rebuild of that one, run " +
			"`morzer installation import <export> --identity <key>` first, which " +
			"restores the original id. Otherwise pass --allow-cross-installation " +
			"to restore another deployment's data on purpose.")
}

// returning is the installation as the release returned to sees it: without
// the parameters only the newer release declares, which that release's
// configuration would refuse.
func returning(inst domain.Installation, targetRel domain.Release) domain.Installation {
	if retired := domain.Parameters(inst.Parameters).ValidateAgainst(targetRel.Manifest.Parameters); len(retired) > 0 {
		return withoutParameters(inst, retired)
	}
	return inst
}

// returnSteps stops the release being left and brings the one returned to up
// over the backup.
//
// Everything that may fail before the data is touched runs first, while the
// newer release still serves: the backup's checks, then the older release's
// secrets, configuration and images. A failure there is undone as an
// update's is: the configuration's own undo puts back the files it replaced,
// and the restore point, undone last, renders the newer release's secrets
// again and, once the stop has begun, brings that release back up over them.
// From the first step that writes the data on, a step passes the point of no
// return and has no undo: putting the pointer back, or the newer release's
// configuration, would start the newer release over the older data, which its
// migrations would carry forward again. A failure there needs a person, and
// `restore --resume` finishes it.
//
// The saved parameters only the newer release declares are retired before
// the pointer moves: a `restore --resume` resolves the configuration of the
// release the pointer names, and the older one refuses those.
func returnSteps(
	d *Deps, inst domain.Installation,
	leaving, target domain.ReleaseRecord, leavingRel, targetRel domain.Release,
	ref ports.BackupRef, opts RestoreOptions,
) []engine.Step {
	leavingInst := inst
	inst = returning(inst, targetRel)
	converge := opts.Options
	converge.PreviousVersion = leaving.Version
	converge.Leaving = leaving
	converge.BringsBack = true
	apply := applySteps(d, inst, targetRel, converge)
	migrate := stepIndex(apply, "migrate")

	steps := []engine.Step{
		apply[0],
		stepVerifyBackupBeforeRestore(d, ref),
		stepCheckRestoreCompatibility(d, inst, targetRel, ref, opts.Components),
		stepCheckStagingSpace(d, inst, targetRel, ref, opts),
	}
	steps = append(steps, stepRestorePoint(d, d.State.LoadInstallation, leaving, false, opts.undo))
	steps = append(steps, apply[1:migrate]...)
	steps = append(steps, stepStopLeaving(d, leavingInst, leavingRel))

	past := []engine.Step{
		stepRestoreVolumes(d, inst, targetRel, ref, opts),
		stepRunRestore(d, inst, targetRel, ref, opts),
		stepRetireParameters(d, targetRel),
		stepPointWithBackupSchema(d, leaving, target, targetRel, ref, opts.returnSchema),
	}
	past = append(past, apply[migrate:]...)
	for _, step := range past {
		step = overTheData(step)
		step.Compensate = nil
		steps = append(steps, step)
	}
	return steps
}

// stillServes reports whether a return was cut off before it stopped the
// release it leaves. Restore's stoppedNothing is no answer here: the steps
// that prepare the older release, before the stop, are not reads.
func stillServes(rec domain.OperationRecord) bool {
	for _, step := range rec.Steps {
		if step.ID == "stop-services" {
			return step.Status == domain.StepPending
		}
	}
	return false
}

// stepIndex is the position of the step with an id; the steps are this
// package's own, so a missing one is a programming error.
func stepIndex(steps []engine.Step, id string) int {
	for i, s := range steps {
		if s.ID == id {
			return i
		}
	}
	panic("no step " + id)
}

// stepStopLeaving stops the release being left. Its undo is the restore
// point's, which runs after the configuration and secrets are put back: the
// stop records that the services were touched, and the restore point brings
// the newer release back up over its own files, as an update's does once its
// start has begun.
func stepStopLeaving(d *Deps, inst domain.Installation, leavingRel domain.Release) engine.Step {
	step := stepStopServices(d, inst, leavingRel)
	// Past the point, the run this resumes stopped it before the restore
	// began, and a resume refuses whatever ran since. Stopping it again
	// would resolve its Compose files with the parameters only it declares
	// retired by then.
	step.Check = func(_ context.Context, st *engine.State) (bool, error) {
		return st.PointOfNoReturn() != "", nil
	}
	step.Execute = func(ctx context.Context, st *engine.State) error {
		cfg, err := d.runtimeConfig(leavingRel, inst, nil)
		if err != nil {
			return err
		}
		st.Set(keyServicesTouched, true)
		// With the orphans: `down` alone leaves a one-off `compose run`
		// container running, holding the volumes the restore writes.
		return d.Runtime.Down(ctx, cfg, ports.DownOptions{RemoveOrphans: true, Timeout: 2 * time.Minute})
	}
	step.Compensate = nil
	return step
}

// stepPointWithBackupSchema moves the pointer to the release returned to,
// recording the schema the backup holds rather than the one the newer release
// migrated to: that is the database the older release now runs on.
func stepPointWithBackupSchema(
	d *Deps, leaving, target domain.ReleaseRecord, targetRel domain.Release, ref ports.BackupRef, schema string,
) engine.Step {
	step := stepPointToPrevious(d, leaving, target, targetRel)
	step.Execute = func(ctx context.Context, st *engine.State) error {
		from := leaving
		from.SchemaAtInstall = 0
		if current, err := d.State.CurrentRelease(ctx); err == nil && current.Root == targetRel.Root {
			// A resume, the pointer moved by the run cut off: what is
			// recorded there stands, the backup's schema or what the
			// migrations after it reported, and the backup may have gone.
			from.SchemaAtInstall = current.SchemaAtInstall
		} else if n, err := strconv.Atoi(schema); err == nil {
			// Read before the stop and journaled: the backup need not
			// still be readable now.
			from.SchemaAtInstall = n
		} else if m, err := d.Backup.Inspect(ctx, ref); err == nil {
			from.SchemaAtInstall = m.SchemaAtBackup
		} else {
			st.Warn("the backup's schema cannot be read (%v), so none is recorded until the migrations report one", err)
		}
		return stepPointToPrevious(d, from, target, targetRel).Execute(ctx, st)
	}
	return step
}
