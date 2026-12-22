package ops

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/release"
)

// RollbackOptions configures a rollback.
type RollbackOptions struct {
	Options

	// To selects an installed release other than the immediate previous
	// one.
	//
	// Without it a second rollback bounces back to where it started, because
	// each one promotes the release it displaced to previous. Reaching a
	// release two steps back is only possible by naming it.
	To string

	// Restore returns with a backup taken on the release returned to, for
	// when the database has moved past what that release reads (#806):
	// a restore, so destructive, and confirmed as one.
	Restore bool

	// BackupID is the backup a return restores; empty means the newest
	// taken on the release returned to.
	BackupID string

	// ConfirmedInstallationID is the id typed to confirm a return.
	ConfirmedInstallationID string

	// IdentityFile decrypts the backup a return uses, as restore's does;
	// empty is this machine's own key.
	IdentityFile string
}

// RollbackReport is what `rollback` answers before it acts, and what it
// returns to the caller either way.
//
// The three questions are reported separately because they fail independently
// and an operator needs to know which one blocked them. Collapsing them into
// one boolean would hide the difference between "your migrations are
// irreversible" and "your schema has moved on", which have different remedies.
type RollbackReport struct {
	From domain.Version `json:"from"`
	To   domain.Version `json:"to"`

	Assessment domain.RollbackAssessment `json:"assessment"`

	// SchemaVersion is the database schema the assessment was made against,
	// or 0 when no release reported one.
	SchemaVersion int `json:"schema_version"`

	// SuggestedBackup is the most recent backup, named in a refusal so the
	// operator does not have to go looking for the alternative.
	SuggestedBackup string `json:"suggested_backup,omitempty"`

	// ReturnBackup is the newest backup taken on the release returned to,
	// which `rollback --restore` returns with (#806).
	ReturnBackup string `json:"return_backup,omitempty"`
}

// Rollback returns to the previous release.
//
// It is not "update in reverse": it assesses first and refuses when the answers
// do not permit a safe return. A rollback that leaves an old binary reading a
// new schema corrupts data quietly, and the operator's real option -- a restore
// from the pre-update backup -- is one command away and named in the refusal.
func Rollback(ctx context.Context, d *Deps, opts RollbackOptions) (Result, error) {
	if opts.Restore {
		return rollbackWithBackup(ctx, d, opts)
	}
	if opts.IdentityFile != "" {
		return Result{}, domain.Usage("--identity decrypts the backup a return uses, so it needs --restore")
	}
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return Result{}, err
	}
	if err := refuseWhileStopped(inst, "`morzer rollback`"); err != nil {
		return Result{}, err
	}

	current, previous, err := d.rollbackEndpoints(ctx, opts.To)
	if err != nil {
		return Result{}, err
	}

	currentRel, err := release.Load(current.Root)
	if err != nil {
		return Result{}, err
	}
	// From the release being rolled *off*, for the reason update takes it
	// from the one being updated *from*: the target is what might differ.
	//
	// Derived rather than written here, so a `--dry-run` compares the same
	// baseline the real rollback will. Skipping the derivation on a plan left
	// the comparison with nothing to compare, and the plan reported a
	// rollback that would then be refused.
	baseline := runtimeBaseline(inst, currentRel)
	inst.RuntimeOptions = baseline

	previousRel, err := release.Load(previous.Root)
	if err != nil {
		return Result{}, domain.InstallationError(err,
			"the previous release at %s cannot be read", previous.Root).
			WithHint("it may have been pruned; restore from a backup instead")
	}

	// The release being rolled back *to*: an older bundle can carry an older
	// project just as a newer one can carry a new one.
	if err := d.refuseRuntimeOptionChange(inst, previousRel); err != nil {
		return Result{}, err
	}
	if err := previousRel.PlatformRefusal(d.platform()); err != nil {
		return Result{}, err
	}
	if err := refuseUndeclaredProfile(inst, previousRel, nil, d.platform()); err != nil {
		return Result{}, err
	}

	report := RollbackReport{
		From:          current.Version,
		To:            previous.Version,
		SchemaVersion: current.SchemaAtInstall,
		Assessment: domain.AssessRollback(
			currentRel.Manifest.EffectiveCompatibility(inst.RuntimeName()),
			previousRel.Manifest.EffectiveCompatibility(inst.RuntimeName()),
			current.SchemaAtInstall,
		),
	}
	report.SuggestedBackup = d.latestBackupID(ctx)
	// A return goes only back: to a newer previous release, as after one,
	// `rollback --to` refuses.
	if previous.Version.LessThan(current.Version) {
		if ref, ok := d.backupTakenOn(ctx, previous.Version, inst.ID); ok {
			report.ReturnBackup = ref.ID
		}
	}

	// The assessment runs before the engine rather than as a step.
	//
	// A refused rollback is not an operation that failed -- it is one that
	// never started, and journaling it as a failure would put a record of
	// work that did not happen next to records of work that did. Checking
	// here also means the assessment is available to --dry-run, which runs
	// no Execute at all.
	d.reportRollback(report)

	if err := rollbackRefusal(report); err != nil {
		return Result{Data: report}, err
	}

	// Rollback does not resume, so the gate is unconditional: a rollback
	// over a state a human has not acknowledged is still driving over it.
	// The assessment stays in the result either way -- `rollback --json`
	// promises the report on every refusal path.
	if err := d.gateUnfinished(ctx, ""); err != nil {
		return Result{Data: report}, err
	}

	opID := d.newOpID()
	op := engine.Operation{
		ID:          opID,
		Type:        domain.OpTypeRollback,
		Description: describe(domain.OpTypeRollback, current.Version, previous.Version),
		From:        current.Version,
		To:          previous.Version,
		Steps:       rollbackSteps(d, inst, current, previous, previousRel, opts),
		Flags:       rollbackFlags(previous, opts),
		// Before it records the older release, an interrupted rollback
		// puts the newer one back, as a failed one does: left
		// interrupted, the newer release would run over the older one's
		// rendered files, and nothing resumes a rollback (#855). Once it
		// has recorded it, it stays, as the pointer then says.
		CompensateInterrupted: true,
	}

	var result engine.Result
	runErr := d.withLock(ctx, opID, domain.OpTypeRollback, opts.Options, func(ctx context.Context) error {
		if err := d.refuseIfStoppedNow(ctx, "`morzer rollback`"); err != nil {
			return err
		}
		// It starts the previous release's services, so a failed hold
		// step refuses it as it refuses an update: the running release's
		// step, whose failed unit is the one on disk (RFC 0075 decision 23).
		if err := d.refuseHeldByBootStep(ctx, inst, currentRel, false); err != nil {
			return err
		}
		// Under the lock, because it is a read-modify-write of a record
		// `config set` and `init --repair` also write.
		if !opts.DryRun {
			if err := d.persistRuntimeBaseline(ctx, baseline); err != nil {
				return err
			}
		}
		// Re-checked under the lock; see the same recheck in Apply.
		if err := d.gateUnfinished(ctx, ""); err != nil {
			return err
		}
		if err := d.refuseMovedRelease(ctx, current); err != nil {
			return err
		}
		if err := d.refuseChangedInstallation(ctx, inst, previousRel.Manifest.Parameters); err != nil {
			return err
		}
		// Without --to, the target came from the previous pointer, which
		// an update and a rollback back move while leaving the installed
		// release where it was.
		if opts.To == "" {
			now, err := d.State.PreviousRelease(ctx)
			if err != nil {
				return err
			}
			if err := refuseMoved("previous", previous, now); err != nil {
				return err
			}
		}
		var err error
		result, err = d.Engine.Run(ctx, op, d.engineOptions(opts.Options, inst.ID, nil))
		// Going back is deliberate, so the followed channel's history
		// restarts at the release returned to; see lowerFollowedMark.
		if err == nil && result.Record.Status == domain.StatusSucceeded && !opts.DryRun {
			// The release returned to may declare other boot steps
			// than the one left, so its units are rewritten as after
			// an apply or an update (RFC 0075 decision 11).
			d.reconcileUnitsAfterConverge(ctx)
			d.lowerFollowedMarkOrWarn(ctx, previous.Version)
		}
		return err
	})

	out := Result{Record: result.Record, Data: report}
	if result.Record.Status == domain.StatusSucceeded {
		out.Summary = fmt.Sprintf("rolled %s back from %s to %s",
			previousRel.Name(), current.Version, previous.Version) +
			replacedNote(result.Record.Flags) + d.keptCopiesNote(previousRel)
	}
	d.notifyFinished(ctx, opID, domain.OpTypeRollback, result.Record, runErr)
	out.Facts = d.refreshFactsAfter(ctx, opts.Options, result.Record, runErr)

	// The other version-moving operation, and the one an auditor asks about
	// most: a rollback is what happened when something went wrong.
	if !opts.DryRun {
		emitAttestation(ctx, d, result.Record,
			attestationInputs(attestedInstallation(inst, previousRel, result.Record), previousRel, previous, current.Version,
				renderedConfigFor(result.State)))
	}

	if runErr != nil {
		return out, runErr
	}
	return out, nil
}

func rollbackFlags(previous domain.ReleaseRecord, opts RollbackOptions) map[string]string {
	flags := map[string]string{"to": previous.Version.String()}
	if opts.To != "" {
		// Recorded because a targeted rollback skipped over releases an
		// incident review may want to know about.
		flags["to_explicit"] = "true"
	}
	return flags
}

// rollbackEndpoints resolves what is running and what to return to.
//
// `to` names an installed release; empty means the immediate previous one.
func (d *Deps) rollbackEndpoints(ctx context.Context, to string) (current, previous domain.ReleaseRecord, err error) {
	if current, err = d.State.CurrentRelease(ctx); err != nil {
		return current, previous, err
	}
	if current.IsZero() {
		return current, previous, domain.InstallationError(domain.ErrReleaseNotFound,
			"no release is installed, so there is nothing to roll back").
			WithHint("run `morzer update <bundle>` to install one")
	}

	if to != "" {
		target, err := d.resolveInstalled(to)
		if err != nil {
			return current, previous, err
		}
		// Moving to a newer release is an update, not a rollback. They
		// differ in what they check -- an update gates on upgrade_from
		// and takes a backup -- so silently doing one when asked for the
		// other would skip those.
		if target.Version().GreaterThan(current.Version) {
			return current, previous, domain.Usage(
				"%s is newer than the installed %s", target.Version(), current.Version).
				WithHint("use `morzer update --to %s` to move forward", target.Version())
		}
		// The same check the default path makes: rolling back to what is
		// already running would stop and restart the product for nothing.
		if target.Version().Equal(current.Version) {
			return current, previous, domain.Usage(
				"%s is already the installed release", target.Version()).
				WithHint("run `morzer apply` to reconverge to it, " +
					"or `morzer release list` to see what else is installed")
		}
		record := domain.ReleaseRecord{
			SchemaVersion:   domain.InstallationSchemaVersion,
			Name:            target.Name(),
			Version:         target.Version(),
			Digest:          target.Digest,
			Root:            target.Root,
			SchemaAtInstall: current.SchemaAtInstall,
		}
		// The release store keeps no record of how a release was
		// verified or where it came from, but the previous-release record
		// does for the one release it names, and naming that release is
		// a common --to. Any other target has neither on record.
		//
		// An unreadable record has nothing to give, and is not a reason
		// to refuse: --to names its own target, and a damaged metadata
		// file must not hold up the recovery an operator aimed. The
		// demotion that follows replaces it.
		prev, err := d.State.PreviousRelease(ctx)
		switch {
		case err != nil:
			logging.FromContext(ctx).Warn("cannot read the previous-release record, so the "+
				"release's signature check and source are not carried with it", "error", err)
		case prev.Digest == target.Digest:
			record.SignatureVerified = prev.SignatureVerified
			record.SourceRef = prev.SourceRef
		}
		return current, record, nil
	}

	if previous, err = d.State.PreviousRelease(ctx); err != nil {
		return current, previous, err
	}
	if previous.IsZero() {
		return current, previous, domain.InstallationError(domain.ErrReleaseNotFound,
			"no previous release to roll back to").
			WithHint("only one release has ever been installed; " +
				"to undo its effects, restore from a backup")
	}
	if previous.Version.Equal(current.Version) {
		return current, previous, domain.InstallationError(nil,
			"the previous release is the same version as the current one (%s)", current.Version).
			WithHint("there is nothing to roll back to; restore from a backup instead")
	}

	return current, previous, nil
}

// latestBackupID names the most recent backup, or empty when there is none or
// no backup engine is wired. Best effort: a refusal message is more useful with
// it and still correct without.
func (d *Deps) latestBackupID(ctx context.Context) string {
	if d.Backup == nil {
		return ""
	}
	backups, err := d.Backup.List(ctx)
	if err != nil || len(backups) == 0 {
		return ""
	}
	return backups[0].ID
}

// reportRollback tells the operator all three answers, whether or not the
// rollback proceeds. An operator who is about to be refused should see the same
// assessment as one who is not.
func (d *Deps) reportRollback(r RollbackReport) {
	if d.Bus == nil {
		return
	}
	a := r.Assessment

	d.Bus.Publish(events.Message(events.LevelInfo,
		"rollback %s → %s: containers reversible: %s, schema compatible: %s, restore required: %s",
		r.From, r.To, yesNo(a.ContainersReversible), yesNo(a.SchemaCompatible), yesNo(a.RestoreRequired)))

	if r.SchemaVersion == 0 {
		d.Bus.Publish(events.Message(events.LevelWarn,
			"database schema version is unknown, so schema compatibility was not checked"))
	}
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// rollbackRefusal turns a blocking assessment into the error that stops the
// operation.
//
// It refuses rather than warning, and `--force` is deliberately not consulted:
// force authorises destructive actions, not incorrect ones. A warning that can
// be scrolled past is not a safety mechanism when the failure mode is quiet
// data corruption.
func rollbackRefusal(r RollbackReport) error {
	a := r.Assessment
	if !a.RestoreRequired {
		return nil
	}

	restore := "restore from a backup: `morzer restore --force --confirm <installation-id>`"
	switch {
	case r.ReturnBackup != "":
		restore = fmt.Sprintf(
			"return with the backup taken on %s, which puts its data back under %s: "+
				"`morzer rollback --to %s --restore=%s --force --confirm <installation-id>`",
			r.To, r.To, r.To, r.ReturnBackup)
	case r.SuggestedBackup != "":
		restore = fmt.Sprintf(
			"restore from a backup instead, most recently %s: "+
				"`morzer restore --backup %s --force --confirm <installation-id>`",
			r.SuggestedBackup, r.SuggestedBackup)
	}

	var blockers []string
	if !a.ContainersReversible {
		blockers = append(blockers, "the installed release declares its migrations irreversible")
	}
	if !a.SchemaCompatible {
		blockers = append(blockers, fmt.Sprintf(
			"the database schema is at %d, past what %s can read", r.SchemaVersion, r.To))
	}

	return domain.IncompatibleError(domain.ErrIrreversible,
		"cannot roll back %s to %s: %s", r.From, r.To, strings.Join(blockers, "; ")).
		WithHint("%s", restore)
}

// rollbackSteps moves the pointer, then converges to the previous release using
// apply's pipeline.
//
// A failure or an interruption before record-state is undone as an update's
// is (#855): the configuration's undo puts back the files it replaced, the
// pointer's puts the newer release back on record, and the restore point,
// undone last, renders the newer release's secrets again and, once the older
// release's services began to start, brings the newer one back up. The
// render's copies stay in memory: a rollback is never resumed, so no later
// process reads them, and on disk they would name the record point-to-previous
// writes, which record-state writes again (keptUndo).
func rollbackSteps(
	d *Deps,
	inst domain.Installation,
	current, previous domain.ReleaseRecord,
	previousRel domain.Release,
	opts RollbackOptions,
) []engine.Step {
	// A value recorded for a parameter only the release being left declares
	// is retired as update retires one a new release dropped: out of the
	// resolution now, durably by the last step. Every consumer validates the
	// whole recorded map, so one such name refused the return.
	retired := domain.Parameters(inst.Parameters).ValidateAgainst(previousRel.Manifest.Parameters)
	if len(retired) > 0 {
		inst = withoutParameters(inst, retired)
	}

	converge := opts.Options
	converge.PreviousVersion = current.Version
	// The pointer moves before the render, which would otherwise count
	// files against the release it returns to.
	converge.Leaving = current
	apply := applySteps(d, inst, previousRel, converge)

	// Preflight and load-secrets, the steps before the render, run before the
	// pointer moves. They abort rather than compensate, because they are meant
	// to run before anything mutates; behind the move, a refusal left the
	// pointer on the previous release while the current one's containers kept
	// running.
	//
	// The restore point before the move, so it is undone after it: the newer
	// release comes back up with the pointer already on it.
	render := stepIndex(apply, "render-secrets")
	steps := append(apply[:render:render],
		stepRestorePoint(d, d.State.LoadInstallation, current, false, ""),
		stepPointToPrevious(d, current, previous, previousRel))
	steps = append(steps, apply[render:]...)
	return append(steps, stepRetireParameters(d, previousRel))
}

// stepPointToPrevious swaps the release pointer and the current symlink.
//
// It runs before convergence rather than after so that the compensation, which
// runs newest-first and therefore after the converge's, has something to undo:
// a failed rollback must leave the pointer where the operation found it. The
// final apply step writes the same pointer again, which is idempotent.
func stepPointToPrevious(d *Deps, current, previous domain.ReleaseRecord, previousRel domain.Release) engine.Step {
	return engine.Step{
		ID:          "point-to-previous",
		Description: "point at " + previousRel.Version().String(),
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			record := domain.ReleaseRecord{
				SchemaVersion: domain.InstallationSchemaVersion,
				Name:          previousRel.Name(),
				Version:       previousRel.Version(),
				Digest:        previousRel.Digest,
				Root:          previousRel.Root,
				InstalledAt:   domain.NewTime(d.now()),
				OperationID:   st.OpID,
				// Carried forward rather than reset. The migrate hook
				// overwrites this at the end of the pipeline with what
				// the database actually reports; preserving it here
				// means a failure between the two steps still leaves a
				// record that describes the database rather than one
				// implying the rollback migrated it back.
				SchemaAtInstall: current.SchemaAtInstall,
			}
			// The check made when the release was first staged travels
			// with it, so the statements after a rollback can still say
			// it was verified, and by which operation. So does where it
			// came from: the converge records the source it finds on the
			// current record, which is this one, and `update --check`
			// asks that source.
			if previous.Digest == previousRel.Digest {
				record.SignatureVerified = previous.SignatureVerified
				record.SourceRef = previous.SourceRef
			}
			if err := d.State.SetCurrentRelease(ctx, record); err != nil {
				return err
			}
			return atomicfs.ReplaceSymlink(previousRel.Root, d.Paths.CurrentLink())
		},
		Compensate: func(ctx context.Context, st *engine.State) error {
			if err := d.State.SetCurrentRelease(ctx, current); err != nil {
				return err
			}
			return atomicfs.ReplaceSymlink(current.Root, d.Paths.CurrentLink())
		},
	}
}

// keptCopiesNote names the copies an update kept of files at targets the
// release returned to does not render (RFC 0048 decision 6). Rollback leaves
// those files as the newer release rendered them and does not put a copy
// back: it cannot tell whether the operator has changed the file since.
// Found on disk rather than in the journal, since a rollback does not know
// which update it undoes, and an older copy of the same target is one an
// operator looking for the file wants too.
func (d *Deps) keptCopiesNote(rel domain.Release) string {
	root := filepath.Join(d.Paths.VarDir, "replaced")
	declared := map[string]bool{}
	for _, cfg := range rel.Manifest.ConfigurationOn(d.platform()) {
		declared[filepath.Clean(d.configTarget(cfg.Target))] = true
	}
	var notes []string
	var unread error
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil && path == root && errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			// Named rather than skipped: a copy in a directory that
			// could not be listed is one the operator has to look for.
			unread = errors.Join(unread, err)
			return nil
		case entry.IsDir():
			return nil
		}
		rest, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		// The first element is the operation that kept it. A Windows
		// target's drive follows, kept as C$ for C: (keepReplaced); a copy
		// 0.27.0 kept has none, and names a target without one.
		sep := string(filepath.Separator)
		_, target, ok := strings.Cut(rest, sep)
		if drive, tail, cut := strings.Cut(target, sep); cut && len(drive) == 2 && drive[1] == '$' &&
			filepath.VolumeName(drive[:1]+":") != "" {
			target = drive[:1] + ":" + sep + tail
		} else {
			target = sep + target
		}
		if ok && !declared[target] {
			notes = append(notes, fmt.Sprintf("%s, which %s does not render, is left as it is; "+
				"the file that was there is kept at %s", target, rel.Version(), path))
		}
		return nil
	})
	if unread != nil {
		notes = append(notes, fmt.Sprintf("not every copy under %s could be listed (%v); look there for the rest",
			root, unread))
	}
	if len(notes) == 0 {
		return ""
	}
	return "; " + strings.Join(notes, "; ")
}
