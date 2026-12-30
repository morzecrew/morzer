package ops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/lifecycle/preflight"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// Apply converges the system to the state described by the current release and
// the installation.
//
// It is idempotent: every step has a Check that reports whether its
// postcondition already holds, so a second `apply` on an unchanged system runs
// nothing and says so. That property is what lets systemd call it at every
// boot without it being a deployment.
func Apply(ctx context.Context, d *Deps, opts Options) (Result, error) {
	if opts.Startup && d.holdsStartup() {
		if reason, held := d.startupHeld(); held {
			return Result{Summary: d.heldSummary(reason)}, nil
		}
	}
	var (
		res Result
		err error
	)
	if opts.Startup && !opts.DryRun && d.platform() == "windows" {
		// --timeout bounds the start at boot's attempts and the waits
		// between them. The catch-up after it is not bounded, as on a Mac:
		// it waits on each job it starts, and no job has a time limit.
		rctx := ctx
		if opts.Timeout > 0 {
			var cancel context.CancelFunc
			rctx, cancel = context.WithTimeout(ctx, opts.Timeout)
			defer cancel()
		}
		res, err = retryStartup(rctx, d, func() (Result, error) { return apply(rctx, d, opts, domain.OpTypeApply) })
	} else {
		res, err = apply(ctx, d, opts, domain.OpTypeApply)
	}
	if err == nil && opts.Startup && !opts.DryRun && res.Record.Status == domain.StatusSucceeded {
		res.Summary += d.catchUp(ctx)
	}
	return res, err
}

// apply is `apply` and `start`, which is `apply` and then clears the stop
// record (RFC 0040 §5.2).
func apply(ctx context.Context, d *Deps, opts Options, opType domain.OperationType) (Result, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return Result{}, err
	}
	// Boot leaves a stopped product down and says so, with no runtime call
	// and nothing journalled; an operator's `apply` is refused rather than
	// undoing their stop (decisions 2 and 3). `start` is the way back.
	if opType == domain.OpTypeApply && inst.Stopped != nil {
		if opts.Startup {
			return leftDown(inst.Product, *inst.Stopped), nil
		}
		return Result{}, refuseWhileStopped(inst, "`morzer apply`")
	}

	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return Result{}, err
	}

	rel, err := d.resolveCurrentRelease(ctx, current)
	if err != nil {
		return Result{}, err
	}

	// What this deployment is running under, carried on the in-memory copy
	// so every later check -- including the one inside runtimeConfig -- asks
	// the same question the refusal below asked. `apply` converges the
	// release it is already on, so the baseline and the candidate are the
	// same manifest and this can only refuse a hand-edited record.
	baseline := runtimeBaseline(inst, rel)
	inst.RuntimeOptions = baseline
	if err := d.refuseRuntimeOptionChange(inst, rel); err != nil {
		return Result{}, err
	}
	d.warnOneRunProfile(inst, opts.Profiles)

	// Before anything is brought up, the boot job's included.
	if err := d.refuseHeldAtApply(ctx, inst, rel, opts, false); err != nil {
		return Result{}, err
	}

	if opts.Startup && d.platform() == "darwin" {
		if err := d.engineAnswers(ctx, rel, inst, opts.Profiles); err != nil {
			return Result{}, err
		}
	}

	opID := d.newOpID()
	var prior *domain.OperationRecord
	if opts.Resume {
		if prior, err = d.findResumable(ctx, opType); err != nil {
			return Result{}, err
		}
	}
	if err := d.gateUnfinished(ctx, excludeID(prior)); err != nil {
		return Result{}, err
	}

	steps := applySteps(d, inst, rel, opts)
	if opType == domain.OpTypeStart {
		steps = append(steps, stepClearStop(d))
	}
	op := engine.Operation{
		ID:          opID,
		Type:        opType,
		Description: describe(opType, domain.Version{}, rel.Version()),
		To:          rel.Version(),
		Steps:       steps,
		Flags:       carryReplaced(applyFlags(opts), prior),
	}

	var (
		result  engine.Result
		stopped *domain.Stop
	)
	runErr := d.withResumeLock(ctx, opID, prior, opType, opts, func(ctx context.Context) error {
		// Again under the lock: a `stop` can land while this waits for it.
		if opType == domain.OpTypeApply {
			now, err := d.State.LoadInstallation(ctx)
			if err != nil {
				return err
			}
			if now.Stopped != nil && opts.Startup {
				stopped = now.Stopped
				return nil
			}
			if err := refuseWhileStopped(now, "`morzer apply`"); err != nil {
				return err
			}
		}
		// Again too: a hold step restarted while this waited can have failed.
		if err := d.refuseHeldAtApply(ctx, inst, rel, opts, true); err != nil {
			return err
		}
		if err := d.refuseChangedInstallation(ctx, inst, rel.Manifest.Parameters); err != nil {
			return err
		}
		// Under the lock, because it is a read-modify-write of a record
		// `config set` and `init --repair` also write.
		if !opts.DryRun {
			if err := d.persistRuntimeBaseline(ctx, baseline); err != nil {
				return err
			}
		}
		// Re-checked under the lock: with --wait, another process can
		// journal a wreck between the early check and this acquisition,
		// then die -- and the whole point of the gate is not driving
		// over exactly that. A resume additionally re-reads its record:
		// the lock holder we waited behind may have been resuming the
		// same operation, and finishing it.
		if opts.Resume {
			if prior, err = d.refreshResumable(ctx, opType, prior); err != nil {
				return err
			}
		}
		if err := d.gateUnfinished(ctx, excludeID(prior)); err != nil {
			return err
		}
		if err := d.refuseMovedRelease(ctx, current); err != nil {
			return err
		}
		result, err = d.Engine.Run(ctx, op, d.engineOptions(opts, inst.ID, prior))
		if err == nil && result.Record.Status == domain.StatusSucceeded && !opts.DryRun && !opts.Startup {
			d.reconcileUnitsAfterConverge(ctx)
		}
		// Under the lock, so the record is of this run: an operator's run
		// that succeeds after it is not undone by it.
		d.recordStartup(opts, err)
		return err
	})

	if stopped != nil {
		return leftDown(inst.Product, *stopped), nil
	}
	out := Result{Record: result.Record, Summary: applySummary(result.Record, rel, opts.DryRun)}
	if opType == domain.OpTypeStart {
		out.Summary = startSummary(result.Record, inst, rel, opts.DryRun)
	}
	d.notifyFinished(ctx, opID, opType, result.Record, runErr)
	out.Facts = d.refreshFactsAfter(ctx, opts, result.Record, runErr)

	// After the operation, never inside it. A statement is a record *of*
	// what happened, so it cannot be a step whose own failure changes what
	// happened -- and emitAttestation warns rather than returning for the
	// same reason (RFC 0025 decision 6).
	//
	// **Before the error is returned, not after.** A successful update is
	// the least interesting event to an auditor; the failed one that rolled
	// back is what they ask about, and a system that attests only its
	// successes attests nothing. The record already carries `failed` or
	// `compensated` and a step list that stops where the failure did, so
	// the statement needs nothing the success path does not have.
	if !opts.DryRun {
		emitAttestation(ctx, d, result.Record,
			attestationInputs(inst, rel, current, domain.Version{}, renderedConfigFor(result.State)))
	}

	if runErr != nil {
		return out, runErr
	}
	return out, nil
}

// renderedConfigFor pulls the rendered configuration out of engine state so the
// attestation can digest it.
//
// Returns nil when the operation rendered nothing, which is a real case rather
// than a defect -- and produces an empty digest instead of a digest over
// nothing, which would be a constant that looks like evidence.
func renderedConfigFor(st *engine.State) []byte {
	if st == nil {
		return nil
	}
	// The encoding lives in the domain, because `attest verify` re-derives
	// this digest from the files on disk and a second encoder here would be
	// a second chance for the two to disagree.
	return domain.CanonicalConfig(
		engine.MustGet[map[string][]byte](st, engine.KeyRenderedConfig))
}

func applyFlags(opts Options) map[string]string {
	flags := map[string]string{}
	if opts.Startup {
		flags["startup"] = "true"
	}
	if len(opts.Profiles) > 0 {
		flags["profile"] = strings.Join(opts.Profiles, ",")
	}
	if len(flags) == 0 {
		return nil
	}
	return flags
}

// applySummary says what happened, or what would, and the difference is the
// whole reason it takes dryRun.
//
// A plan runs no steps, so a summary that does not ask prints a completed
// operation in the past tense directly beneath the line saying nothing was
// changed. `init` grew `initVerb` when that was found there; the fix stopped at
// the command it was found in, and this is the same defect two commands over.
func applySummary(rec domain.OperationRecord, rel domain.Release, dryRun bool) string {
	// An operation that did not succeed gets no summary, which is what
	// `updateSummary` has always done and this one never did: asking only
	// what the steps did, it printed "demo 1.2.0 applied" between "earlier
	// changes were rolled back" and the error saying why.
	if rec.Status != domain.StatusSucceeded {
		return ""
	}

	skipped := 0
	for _, s := range rec.Steps {
		if s.Status == domain.StepSkipped {
			skipped++
		}
	}
	if skipped == len(rec.Steps) && len(rec.Steps) > 0 {
		if dryRun {
			return fmt.Sprintf("%s %s is already applied; there would be nothing to change",
				rel.Name(), rel.Version())
		}
		return fmt.Sprintf("%s %s is already applied; nothing changed", rel.Name(), rel.Version())
	}
	if dryRun {
		return fmt.Sprintf("would apply %s %s", rel.Name(), rel.Version())
	}
	return fmt.Sprintf("%s %s applied", rel.Name(), rel.Version()) + replacedNote(rec.Flags)
}

// applySteps is the apply pipeline from the spec, one step per stage.
//
// Every step is idempotent, which is what makes the whole operation resumable.
// The mutating ones carry a Compensate where undoing is meaningful; the ones
// that only read do not, because there is nothing to undo.
func applySteps(d *Deps, inst domain.Installation, rel domain.Release, opts Options) []engine.Step {
	return []engine.Step{
		stepPreflight(d, inst, rel, opts),
		stepLoadSecrets(d, inst, rel),
		stepRenderSecrets(d, inst, rel, opts),
		stepRenderConfiguration(d, inst, rel, opts),
		stepValidateRuntime(d, inst, rel, opts),
		stepPullImages(d, inst, rel, opts),
		stepMigrate(d, inst, rel, opts),
		stepStartServices(d, inst, rel, opts),
		stepHealthChecks(d, inst, rel, opts.Profiles),
		stepSmokeTest(d, inst, rel, opts),
		stepRecordState(d, inst, rel, opts),
	}
}

// stepPreflight runs the checks that must pass before anything mutates: the
// manager's, then the release's own (RFC 0045), in one report.
func stepPreflight(d *Deps, inst domain.Installation, rel domain.Release, opts Options) engine.Step {
	return engine.Step{
		ID:          "preflight",
		Description: "preflight checks",
		Idempotent:  true,
		OnFailure:   engine.Abort,
		// The release's checks get their declared time on top, never a
		// share of the manager's.
		Timeout: 3*time.Minute + rel.Manifest.PreflightTotal(),
		Execute: func(ctx context.Context, st *engine.State) error {
			checks := []preflight.Check{
				preflight.Architecture(rel.Manifest.Requirements),
				preflight.Platform(rel.Manifest.Requirements, d.platform()),
				preflight.OperatingSystem(rel.Manifest.Requirements),
			}
			checks = append(checks, preflight.Tools(d.Tools, rel.Manifest.ToolsFor(inst.RuntimeName()))...)
			checks = append(checks,
				preflight.Disk(d.Paths.VarDir, rel.Manifest.Requirements.Disk),
				preflight.Memory(rel.Manifest.Requirements.Memory),
				preflight.CPUs(rel.Manifest.Requirements.CPUs),
				preflight.RequiredParameters(rel.Manifest.Parameters, inst.Parameters),
				preflight.Directories(d.withSecretsDirMode(d.Paths.ManagedDirs())),
				preflight.BundledImages(rel.Manifest.BundledImageRefs(), d.imagePresence()),
			)
			if prober, ok := d.Runtime.(ports.FileSharingProber); ok && d.SelectedEngineUser() != nil {
				checks = append(checks, d.checkFileSharing(prober, true))
			}

			// The port check only makes sense when the project is not
			// already running: on a converged system the product's
			// own listeners would be reported as conflicts. A runtime
			// that cannot answer gets the check.
			if running, _ := d.projectRunning(ctx, inst, rel, opts); !running {
				// Resolved, not read raw: `requirements.ports`
				// may name a parameter, and checking 18080
				// while the deployment publishes 9000 is the
				// incoherence this closes.
				params, err := d.parameters(rel, inst)
				if err != nil {
					return err
				}
				profiles, err := d.selection(rel, inst, opts.Profiles)
				if err != nil {
					return err
				}
				required, err := rel.Manifest.ResolvePorts(params, profiles)
				if err != nil {
					return err
				}
				checks = append(checks, preflight.Ports(required))
			}

			// Boot, `start`, `rollback` and a return bring back a
			// release that already ran, so a fatal check of the
			// vendor's only warns there (RFC 0045 decision 4).
			refuse := !opts.Startup && !opts.BringsBack &&
				st.OpType != domain.OpTypeStart && st.OpType != domain.OpTypeRollback
			env := d.preflightEnv(inst, rel, opts.PreviousVersion, st.OpID, st.OpType)
			checks = append(checks, d.vendorChecks(rel, env, refuse)...)

			report := preflight.NewRunner(d.Bus).Run(ctx, checks)
			if err := interrupted(ctx); err != nil {
				return err
			}
			return report.Err()
		},
	}
}

// projectRunning reports whether any service of the project is up. An error
// leaves that unknown, and each caller decides which way unknown counts.
func (d *Deps) projectRunning(ctx context.Context, inst domain.Installation, rel domain.Release, opts Options) (bool, error) {
	cfg, err := d.runtimeConfig(rel, inst, opts.Profiles)
	if err != nil {
		return false, err
	}
	states, err := d.Runtime.Status(ctx, cfg)
	if err != nil {
		return false, err
	}
	return anyRunning(states), nil
}

// stepLoadSecrets decrypts the secret state into memory.
//
// It also registers every value with the redactor, so from this point on the
// log handler and the exec runner scrub them. Doing it here rather than at
// each use means a secret cannot leak through a code path that forgot.
func stepLoadSecrets(d *Deps, inst domain.Installation, rel domain.Release) engine.Step {
	return engine.Step{
		ID:          "load-secrets",
		Description: "decrypt secrets",
		Idempotent:  true,
		OnFailure:   engine.Abort,
		Timeout:     2 * time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			schema, err := release.LoadSecretSchema(rel)
			if err != nil {
				return err
			}
			st.Set(engine.KeySecretSchema, schema)

			set, err := d.Secrets.Load(ctx)
			if err != nil {
				return err
			}
			if d.Redactor != nil {
				d.Redactor.RegisterSet(set)
			}
			st.Set(engine.KeySecrets, set)

			// Failing here, before anything is rendered or started,
			// is the whole reason this is a separate step from
			// rendering.
			if missing := schema.Missing(set); len(missing) > 0 {
				return domain.SecretsError(domain.ErrSecretNotFound,
					"required secret(s) not set: %s", strings.Join(missing, ", ")).
					WithHint("run `morzer secret set <name>` for each, " +
						"or `morzer secret generate <name>` where the release declares a generator")
			}

			st.Detail("%d secret(s) loaded", set.Len())
			return nil
		},
	}
}

// stepRenderSecrets writes decrypted secrets to tmpfs.
//
// Compensation removes them while no container reads them. If a later step
// fails, leaving plaintext credentials nothing uses on a filesystem that may
// not be tmpfs on every host is not a state to walk away from; removing them
// from under a running container only breaks its next restart.
func stepRenderSecrets(d *Deps, inst domain.Installation, rel domain.Release, opts Options) engine.Step {
	return engine.Step{
		ID:          "render-secrets",
		Description: "render secrets to " + d.Paths.SecretsRenderDir(),
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			schema := engine.MustGet[domain.SecretSchema](st, engine.KeySecretSchema)

			files, err := d.RenderSecrets(ctx, schema)
			if err != nil {
				return err
			}
			st.Set(engine.KeyRenderedFiles, files)
			st.Detail("%d secret file(s)", len(files))
			return nil
		},
		Verify: func(ctx context.Context, st *engine.State) error {
			// The permissions are the security property, so they are
			// verified rather than assumed: a 0644 secret file is a
			// leak whether or not the write reported success. Under
			// launchd the directory lets every user through, and the
			// owner checks below keep each file its reader's alone.
			mode := d.SecretsDirMode()
			ok, detail, err := atomicfs.CheckMode(d.Paths.SecretsRenderDir(), os.ModeDir|mode)
			if err != nil {
				return err
			}
			if !ok {
				return domain.SecretsError(nil,
					"the secret directory %s is not %04o: %s", d.Paths.SecretsRenderDir(), mode, detail)
			}
			// The directory too, since a container lists it on the way
			// to the file (RFC 0055 decision 16).
			if user := d.SelectedEngineUser(); user != nil {
				uid, gid, err := user()
				if err != nil {
					return err
				}
				ok, detail, err := atomicfs.CheckOwner(d.Paths.SecretsRenderDir(), uid, gid)
				if err != nil {
					return err
				}
				if !ok {
					return domain.SecretsError(nil,
						"the secret directory %s has the wrong owner: %s", d.Paths.SecretsRenderDir(), detail)
				}
			}

			files := engine.MustGet[[]ports.RenderedFile](st, engine.KeyRenderedFiles)
			schema := engine.MustGet[domain.SecretSchema](st, engine.KeySecretSchema)
			for _, f := range files {
				// Read by the accounts the render named, on Windows.
				decl, declared := schema.Declaration(f.Name)
				readers, err := d.SecretReaders(ctx, decl.Services)
				if err != nil {
					return err
				}
				ok, detail, err := atomicfs.CheckMode(f.Path, 0o400, readers...)
				if err != nil {
					return err
				}
				if !ok {
					return domain.SecretsError(nil,
						"rendered secret %s is not 0400: %s", f.Name, detail)
				}

				// The owner is the same property since RFC 0032: it
				// decides which one user a container can read the file
				// as. Undeclared, the file stays the manager's. Where
				// the engine reads as one user, every file is that
				// user's (RFC 0055 decision 17).
				uid, gid := os.Geteuid(), -1
				if declared && decl.Owner.Set {
					uid, gid = decl.Owner.IDs()
				}
				if user := d.SelectedEngineUser(); user != nil {
					if uid, gid, err = user(); err != nil {
						return err
					}
				}
				ok, detail, err = atomicfs.CheckOwner(f.Path, uid, gid)
				if err != nil {
					return err
				}
				if !ok {
					return domain.SecretsError(nil,
						"rendered secret %s has the wrong owner: %s", f.Name, detail)
				}
			}
			return nil
		},
		// Removed only while nothing was started from them, which the
		// runtime is asked rather than this operation remembering:
		// containers an earlier apply started read these files too, and
		// a start-services that failed may have started some or none. A
		// runtime that cannot answer may have them up. An apply has
		// nothing earlier to put back. An update renders the previous
		// release's secrets over the ones kept here on restore, which
		// prunes whatever that release does not declare
		// (restorePreviousRuntime).
		Compensate: func(ctx context.Context, st *engine.State) error {
			if running, err := d.projectRunning(ctx, inst, rel, opts); running || err != nil {
				st.Set(keySecretsKept, true)
				return nil
			}
			return atomicfs.RemoveAll(d.Paths.SecretsRenderDir())
		},
	}
}

// renderTemplates renders rel's configuration templates with data, keyed by
// the file each is written to. Apply, its plan, drift and the support bundle
// all render through it, so all of them refuse what it refuses.
func renderTemplates(ctx context.Context, d *Deps, rel domain.Release, data ports.TemplateData) (map[string][]byte, error) {
	// The entries this host renders: one restricted to another platform
	// is neither rendered, compared, claimed nor attested here (RFC 0080
	// decision 11), so two entries writing one file on disjoint
	// platforms are not a duplicate.
	entries := rel.Manifest.ConfigurationOn(d.platform())
	out := make(map[string][]byte, len(entries))
	// One file declared twice, however it is spelled, is refused before
	// anything is written (RFC 0048 decision 14). Keyed by target, the
	// second render would replace the first unseen; spelled two ways,
	// the file would be written, kept and put back twice, and the
	// second copy would hold the first render, not the file it replaced.
	// Compared as the manifest spells them, since under a root both
	// spellings are already the one path.
	files := make(map[string]string, len(entries))
	for _, cfg := range entries {
		target := d.configTarget(cfg.Target)
		switch other, ok := files[filepath.Clean(target)]; {
		case ok && other == cfg.Target:
			return nil, domain.ValidationError(nil, "configuration target %s is declared twice", target).
				WithHint("the release's manifest declares that file twice; its vendor can fix the release")
		case ok:
			return nil, domain.ValidationError(nil,
				"configuration targets %s and %s are the same file", other, cfg.Target).
				WithHint("the release's manifest declares that file twice; its vendor can fix the release")
		}
		files[filepath.Clean(target)] = cfg.Target
		// Checked here as well as inside the renderer: this refuses
		// the "../" spelling with a message about the manifest,
		// while os.Root refuses what only an open can see.
		if _, err := rel.Path(cfg.Template); err != nil {
			return nil, err
		}
		rendered, err := d.Renderer.Render(ctx,
			ports.TemplateRef{Root: rel.Root, Name: cfg.Template}, data)
		if err != nil {
			return nil, err
		}
		out[target] = rendered
	}
	return out, nil
}

// renderConfigurationStep is stepRenderConfiguration's id in the journal, which
// everConverged reads.
const renderConfigurationStep = "render-configuration"

// stepRenderConfiguration renders the release's configuration templates.
//
// The previous contents are captured before writing, so compensation can put
// them back: a failed apply must not leave the product configured for a
// release that is not running.
func stepRenderConfiguration(d *Deps, inst domain.Installation, rel domain.Release, opts Options) engine.Step {
	renderAll := func(ctx context.Context, st *engine.State) (map[string][]byte, error) {
		// The schema is normally left in state by the load-secrets step.
		// During a dry run that step never executes, so it is loaded
		// here instead -- the schema is release metadata, not secret
		// values, so reading it has no side effects and reveals nothing.
		// Without this the plan could not show a configuration diff,
		// which is most of what a plan is for.
		schema, err := engine.GetTyped[domain.SecretSchema](st, engine.KeySecretSchema)
		if err != nil {
			if schema, err = release.LoadSecretSchema(rel); err != nil {
				return nil, err
			}
		}
		data, err := d.templateData(inst, rel, opts.Profiles, schema)
		if err != nil {
			return nil, err
		}

		return renderTemplates(ctx, d, rel, data)
	}

	return engine.Step{
		ID:          renderConfigurationStep,
		Description: "render configuration",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     time.Minute,
		Check: func(ctx context.Context, st *engine.State) (bool, error) {
			if len(rel.Manifest.Configuration) == 0 {
				return true, nil
			}
			// A resume of a run that replaced files renders again, though
			// they hold what it wrote: skipped, the step would undo nothing,
			// and what the copies hold would be put back by nobody (#813).
			if kept, err := d.keptUndo(ctx, opts.undo); err != nil || len(kept) > 0 {
				return false, err
			}
			rendered, err := renderAll(ctx, st)
			if err != nil {
				return false, err
			}
			// Published from Check as well as Execute. A converged
			// apply skips Execute entirely, and an attestation
			// that read the configuration only from the executing
			// path digested nothing on exactly the runs where
			// nothing changed -- so two applies of identical
			// configuration produced two different digests, and a
			// drift detector with that property reports drift
			// every second run.
			st.Set(engine.KeyRenderedConfig, rendered)

			// Byte-identical output means there is nothing to do.
			// Rewriting an unchanged file would churn its mtime and
			// make `apply` look like it changed something.
			for target, want := range rendered {
				got, err := os.ReadFile(target)
				if err != nil || string(got) != string(want) {
					return false, nil
				}
				// Nor are the same bytes at a mode a container
				// cannot read them at, where the engine reads the
				// host as one user (RFC 0055 decision 16).
				if d.SelectedEngineUser() != nil {
					if info, err := os.Stat(target); err != nil || info.Mode().Perm()&0o004 == 0 {
						return false, nil
					}
				}
			}
			return true, nil
		},
		// The comparison `config diff` shows, scrubbed the same way, so a
		// plan and that command cannot disagree about a file (RFC 0044
		// §5.5) and a value pasted into one is not printed by either.
		PlanDetail: func(ctx context.Context, st *engine.State) (string, string) {
			comparison, err := configComparison(ctx, d, inst, rel, opts.Profiles)
			if err != nil {
				return "cannot render: " + domain.AsError(err).Message, ""
			}
			comparison, shown := d.scrubbed(ctx, comparison)
			detail := fmt.Sprintf("%d file(s)", comparison.Targets)
			// Ahead of the diff, which shows such a file as one more
			// change: it is one no installed release rendered (RFC 0048).
			switch existing, err := d.existingTargetsFor(ctx, inst, rel, opts.Profiles); {
			case err != nil:
				detail += "; cannot tell whether a file the release adds is already there: " +
					domain.AsError(err).Error()
			case existing.any():
				detail += "; " + strings.Join(existing.lines(rel.Version().String(), false), "; ")
			}
			return detail, comparison.text(shown)
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			rendered, err := renderAll(ctx, st)
			if err != nil {
				return err
			}
			// Into state for the attestation, which digests it
			// under the installation's salt. The bytes stay here;
			// only the digest travels.
			st.Set(engine.KeyRenderedConfig, rendered)

			// Kept past the operation, unlike the backups below, which
			// go with it (RFC 0048 decision 3).
			owned, err := d.ownedTargetsFor(ctx, rel, opts.Leaving)
			if err != nil {
				return err
			}

			// What an earlier run of this operation replaced, which the
			// files it wrote no longer hold: its copies, not what is there
			// now.
			backups, err := d.keptUndo(ctx, opts.undo)
			if err != nil {
				return err
			}
			if backups == nil {
				backups = make(map[string]configBackup, len(rendered))
			}
			modes := make(map[string]uint32, len(rendered))
			for _, cfg := range rel.Manifest.ConfigurationOn(d.platform()) {
				modes[d.configTarget(cfg.Target)] = cfg.Mode.Perm()
			}

			// Recorded before the first write, not after the last: a
			// write that fails part way leaves the files before it
			// replaced, and this step's own compensator, which runs
			// for the step that failed, has to find their backups.
			// The map is shared, so what the loop adds is seen.
			st.Set(keyConfigBackups, backups)

			// In a fixed order, so which files a failure leaves
			// replaced does not depend on map iteration.
			for _, target := range slices.Sorted(maps.Keys(rendered)) {
				_, kept := backups[target]
				switch existing, err := os.ReadFile(target); {
				case kept:
				case err == nil:
					backup := configBackup{Content: existing, Mode: os.FileMode(domain.DefaultConfigMode.Perm())}
					if info, err := os.Stat(target); err == nil {
						backup.Mode = info.Mode().Perm()
					}
					backups[target] = backup
					// Decided from the bytes about to be replaced, not from
					// an earlier scan, which a file written since would
					// have missed.
					if !owned.owns(target) && !bytes.Equal(existing, rendered[target]) {
						if opts.Unattended {
							return domain.Preflight(nil,
								"%s appeared after the update was checked, and the installed release "+
									"does not render it; an unattended update does not replace it", target).
								WithHint("`morzer update --to %s` installs it and keeps a copy of the file; "+
									"`--dry-run` shows it first", rel.Version())
						}
						if err := d.keepReplaced(st, target, backup); err != nil {
							return err
						}
					}
				case errors.Is(err, fs.ErrNotExist):
					// Created by this render, so putting it back
					// means removing it.
					backups[target] = configBackup{Created: true}
				default:
					// What Docker leaves for a bind mount whose file was
					// missing when a container started (#300).
					if info, statErr := os.Stat(target); statErr == nil && info.IsDir() {
						return domain.InstallationError(nil,
							"%s is a directory, where the release renders a file", target).
							WithHint("Docker makes one for a bind mount whose file is missing when a "+
								"container starts. Once nothing mounts it, which `morzer stop` sees to, "+
								"remove it with `rmdir %s` and apply again", target)
					}
					// A file that exists and cannot be read would be
					// replaced with no backup, and nothing could put
					// it back: refused before it is touched.
					return domain.InstallationError(err,
						"cannot read %s to keep a copy before replacing it", target)
				}
				mode := modes[target]
				if mode == 0 {
					mode = domain.DefaultConfigMode.Perm()
				}
				// Where the engine reads the host as one user, a container
				// reads a file only when that user can, and no group holds
				// that user alone, so every account may read it (RFC 0055
				// decision 16).
				if d.SelectedEngineUser() != nil {
					mode |= 0o004
				}
				// With what is about to be written over it, so a later run
				// can tell whether the write landed (keptUndo).
				backups[target] = backups[target].writing(rendered[target])
				if err := d.keepUndo(ctx, opts.undo, backups); err != nil {
					return err
				}
				if err := atomicfs.WriteFile(target, rendered[target], os.FileMode(mode)); err != nil {
					return err
				}
			}

			st.Detail("%d file(s)", len(rendered))
			return nil
		},
		Compensate: func(ctx context.Context, st *engine.State) error {
			// Before the files go, after every later step's undo:
			// left, what a first start created restarts over the files
			// this removes (#300).
			downErr := d.downFirstStart(ctx, st)
			if downErr != nil {
				// Then it may still run, and restart over a file removed
				// here as a directory: the files the render created stay,
				// and nothing is started against them.
				st.Set(keyConfigNotRestored, true)
			}
			kept := d.replacedDir(st.OpID)
			if err := restoreConfigBackups(st, downErr != nil); err != nil {
				// In the message, not a hint: the engine reports only a
				// compensator's message.
				msg := domain.AsError(err).Message
				if _, statErr := os.Stat(kept); statErr == nil {
					msg += "; the files the update replaced where no release rendered one are kept under " + kept
				}
				if downErr != nil {
					msg = domain.AsError(downErr).Message + "; " + msg
				}
				return domain.InstallationError(nil, "%s", msg)
			}
			// Every file is back, so a copy would only be a second,
			// stale one. Removed after the files, never before: until
			// then it may be the only copy. Failing to remove it is
			// not a failed undo.
			if err := os.RemoveAll(kept); err != nil {
				st.Warn("could not remove the copies under %s, which are no longer needed: %v", kept, err)
			}
			return downErr
		},
	}
}

// keyConfigBackups holds the files the render replaced, for the steps that
// have to put them back.
const keyConfigBackups = "config-backups"

// restoreConfigBackups puts back what the render replaced. The render step's
// compensator, and recreate-services', which the engine undoes first and which
// must not re-create the services against the new files. Idempotent, so the
// second call writes the same bytes again. keepCreated leaves the files the
// render created where there were none.
func restoreConfigBackups(st *engine.State, keepCreated bool) error {
	backups, ok := st.Get(keyConfigBackups)
	if !ok {
		return nil
	}
	previous, ok := backups.(map[string]configBackup)
	if !ok {
		return nil
	}
	var failed []string
	for target, backup := range previous {
		// Every file is attempted, so one that fails
		// does not strand the rest.
		//
		// In the file's own mode. Every restored file
		// used to come back 0640, and a failed update
		// now restarts the previous release, whose
		// containers may run as a user that only a
		// wider mode let read it.
		var err error
		if backup.Created {
			if keepCreated {
				continue
			}
			if err = os.Remove(target); errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
		} else {
			err = atomicfs.WriteFile(target, backup.Content, backup.Mode)
		}
		if err != nil {
			failed = append(failed, target)
		}
	}
	if len(failed) == 0 {
		return nil
	}
	// Reported rather than swallowed, and remembered: the
	// previous release is brought back up after this, and
	// must not be started against the new release's files.
	st.Set(keyConfigNotRestored, true)
	slices.Sort(failed)
	return domain.InstallationError(nil,
		"could not put back %s", strings.Join(failed, ", "))
}

// configBackup is a configuration file as it was before a render replaced it.
// Exported for the copy an operation keeps on disk (keepUndo).
type configBackup struct {
	Content []byte      `json:"content,omitempty"`
	Mode    os.FileMode `json:"mode,omitempty"`

	// Created is a file the render wrote where there was none.
	Created bool `json:"created,omitempty"`

	// Wrote is the digests of what the operation's renders write over the
	// file, each kept with the copy before its write.
	Wrote []string `json:"wrote,omitempty"`
}

// writing is the copy with the digest of content, which the render is about
// to write over the file, beside those of earlier runs: a resume may render
// other bytes than the run before it, as a one-run --profile not given again
// makes it, and a crash before its write leaves that run's in the file.
func (b configBackup) writing(content []byte) configBackup {
	b.Wrote = append(slices.Clip(b.Wrote), digestOf(content))
	return b
}

// stepValidateRuntime parses and checks the Compose configuration.
func stepValidateRuntime(d *Deps, inst domain.Installation, rel domain.Release, opts Options) engine.Step {
	return engine.Step{
		ID:          "validate-runtime",
		Description: "validate compose configuration",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     2 * time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			// Every apply, update and rollback passes here before
			// anything starts, configuration or none.
			if err := d.refuseProfilesOffPlatform(inst, rel, opts.Profiles); err != nil {
				return err
			}
			cfg, err := d.runtimeConfig(rel, inst, opts.Profiles)
			if err != nil {
				return err
			}
			st.Set(engine.KeyRuntimeConfig, cfg)

			rendered, err := d.Runtime.Validate(ctx, cfg)
			if err != nil {
				return err
			}
			if err := refuseDataItCannotKeep(d.Runtime, rel); err != nil {
				return err
			}
			// Before a migration or any service starts: one handed
			// something else in place of its secret would run on it
			// (RFC 0067).
			if err := d.checkEnvDeliveryOf(ctx, rel, cfg, rendered); err != nil {
				return err
			}
			// Before a migration or a pull as well: a start that would
			// re-create a network another project's container is on
			// fails half-way (#474).
			if err := d.refuseForeignAttachments(ctx, st, cfg, nil); err != nil {
				return err
			}
			// Kept for a task, which names a service and is refused
			// one the configuration does not define (RFC 0035).
			st.Set(keyRuntimeServices, rendered.Services)
			st.Detail("%d service(s)", len(rendered.Services))
			return nil
		},
	}
}

// refuseDataItCannotKeep refuses a release that keeps data to a runtime that
// can neither inspect nor capture a volume, as `release verify` refuses it:
// the capability decides, naming no runtime (RFC 0074 row 5; .telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md,
// U6). Compose and Quadlet have both.
func refuseDataItCannotKeep(rt ports.Runtime, rel domain.Release) error {
	if hasVolumes(rt) || rel.Manifest.KeepsNoData(rt.Name()) {
		return nil
	}
	return domain.ValidationError(nil, "%s keeps no data a backup can capture, and release %s does not declare "+
		"backup.data: none for it", rt.Name(), rel.Version()).
		WithHint("a release that runs on %s must declare backup.data: none, for the release or under "+
			"runtimes.%s; ask its vendor", rt.Name(), rt.Name())
}

// stepPullImages fetches images by digest.
func stepPullImages(d *Deps, inst domain.Installation, rel domain.Release, opts Options) engine.Step {
	return engine.Step{
		ID:          "pull-images",
		Description: "pull images",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     45 * time.Minute,
		Check: func(ctx context.Context, st *engine.State) (bool, error) {
			// --startup runs at boot, possibly before the network is
			// up. Skipping the pull when images are already local is
			// what lets a machine come back after a reboot without
			// connectivity.
			if opts.Startup {
				return true, nil
			}
			return false, nil
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			cfg, err := engine.GetTyped[ports.RuntimeConfig](st, engine.KeyRuntimeConfig)
			if err != nil {
				return err
			}
			// The images that come from a registry, not every image
			// the release names. A bundled one is already on this
			// machine under an alias, and asking for it here would
			// contact the vendor's registry -- the single thing
			// bundling exists to avoid -- under a reference that no
			// longer resolves anywhere the daemon can see.
			//
			// That its absence is not merely a redundant pull is
			// preflight's job: `images.bundled` refuses before this
			// step runs, so a bundled image missing from the store
			// never reaches here to be quietly pulled.
			images := rel.Manifest.PulledImageRefs()
			st.Detail("%d image(s)", len(images))
			if err := d.Runtime.Pull(ctx, cfg, images); err != nil {
				return err
			}
			// A release pulling nothing may be on a machine with no
			// network, and that one is doctor's to warn about.
			if len(images) > 0 {
				d.pullVolumeHelper(ctx, st, cfg)
			}
			return nil
		},
	}
}

// helperPullTimeout bounds the helper's pull: a few megabytes, so a machine
// that cannot fetch them in this long has no registry to fetch them from.
var helperPullTimeout = 2 * time.Minute

// pullVolumeHelper fetches the image backups read volumes through: in apply's
// pull step, which has just shown the machine can reach a registry (#142), and
// before a backup, the pre-update one included, captures volumes or a restore
// writes them back, which have not shown it (#712).
//
// A capture itself refuses rather than pulls: a `docker run` pulling in the
// middle of a backup at 3am on a flaky link fails with a registry error
// instead of a sentence naming the fix. So the pull happens here, before it,
// bounded by helperPullTimeout, and a capture that still finds no helper
// refuses as before. Without it a networked machine's first backup refused,
// and so did every scheduled one after `docker image prune -a` removed the
// unused helper, until something ran apply.
//
// Best effort. The release's images are what this step is for, and a mirror
// that does not carry the helper is something doctor reports; failing a
// deployment that runs fine over it would be the wrong trade.
func (d *Deps) pullVolumeHelper(ctx context.Context, st *engine.State, cfg ports.RuntimeConfig) {
	capturer, ok := d.Runtime.(ports.VolumeCapturer)
	if !ok {
		return
	}
	ref := capturer.HelperImage()
	// Every capture refuses an override the adapter does not count as
	// pinned, so pulling it would only move a tag the operator chose and
	// warn about it on every apply. Asked as doctor asks: the pinning rule
	// is the adapter's, not the port's.
	if pinner, ok := d.Runtime.(interface{ HelperImagePinned() bool }); ok && !pinner.HelperImagePinned() {
		return
	}
	// One local by its ID alone, loaded from an archive, is what a capture
	// runs, and an offline machine would be warned of it on every apply
	// (.telltale/logs/mac-bundle-relay.md).
	if resolver, ok := d.Runtime.(helperResolver); ok {
		if _, local, err := resolver.LocalHelperImage(ctx); err == nil && local {
			return
		}
	}
	ctx, cancel := context.WithTimeout(ctx, helperPullTimeout)
	defer cancel()
	if err := d.Runtime.Pull(ctx, cfg, []string{ref}); err != nil {
		st.Warn("cannot pull the volume helper image %s, so volumes cannot be backed up or "+
			"restored until it is here: %s", domain.ShortImageRef(ref), domain.AsError(err).Message)
	}
}

// stepMigrate runs the release's migration operation: one step, or several in
// the order the manifest lists them -- migrations, then the application's own
// bootstrap, say.
//
// It is deliberately not compensable. A migration that partially applied
// cannot be undone by re-running anything the manager knows about, so a
// failure here escalates to requires-manual-intervention rather than
// pretending a rollback happened. That holds for every step in the list: the
// steps before a failed one have run, and so has whatever they changed.
func stepMigrate(d *Deps, inst domain.Installation, rel domain.Release, opts Options) engine.Step {
	steps := rel.Manifest.OperationSteps(inst.RuntimeName(), domain.OpMigrate, d.platform())

	// The step's budget is the sum of its parts, each of which also bounds
	// itself, so one slow step cannot spend another's time.
	var budget time.Duration
	for _, spec := range steps {
		budget += spec.Timeout.Or(domain.DefaultOperationTimeout)
	}

	return engine.Step{
		ID:          "migrate",
		Description: "run migrations",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		// A migration that partially applied cannot be undone by
		// anything the manager knows about, so a failure here stops and
		// asks for a human rather than pretending a rollback happened.
		RequiresInterventionOnFailure: true,
		Timeout:                       budget,
		Check: func(ctx context.Context, st *engine.State) (bool, error) {
			return len(steps) == 0, nil
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			env := d.hookEnv(inst, rel, opts.PreviousVersion, st.OpID,
				st.OpType, ports.PhaseMigrate, st.DryRun)
			reported, ranService := 0, false
			for i, spec := range steps {
				// Named by position only when there is more than
				// one, so a single migration reads as it always
				// has.
				which := "the migration"
				if len(steps) > 1 {
					which = fmt.Sprintf("migration step %d of %d", i+1, len(steps))
					st.Detail("%s", which)
				}
				schema, err := d.runMigrateStep(ctx, st, rel, env, spec, which)
				if err != nil {
					return err
				}
				if schema > 0 {
					reported = schema
				}
				ranService = ranService || spec.Kind == domain.OperationKindRuntimeService
			}
			// A container has no descriptor to report on, so a service
			// that succeeded is taken to have left what the release
			// declares (RFC 0033 decision 1). Never over a report: that
			// is a measurement, and the declaration only fills a gap.
			if reported == 0 && ranService {
				reported = rel.Manifest.EffectiveCompatibility(inst.RuntimeName()).DatabaseSchemaProduces
			}
			if reported > 0 {
				// Recorded so rollback can reason about schema
				// compatibility without re-running the product's
				// tooling to ask.
				st.Set(engine.KeySchemaVersion, reported)
			}
			passIfFallbackCannotRead(st, rel, inst.RuntimeName(), reported)
			return nil
		},
	}
}

// runMigrateStep runs one step of the migrate operation and returns the schema
// version it reported, or zero.
func (d *Deps) runMigrateStep(
	ctx context.Context, st *engine.State, rel domain.Release, env ports.HookEnv,
	spec domain.OperationSpec, which string,
) (int, error) {
	switch spec.Kind {
	case domain.OperationKindRuntimeService:
		cfg, err := engine.GetTyped[ports.RuntimeConfig](st, engine.KeyRuntimeConfig)
		if err != nil {
			return 0, err
		}
		if err := d.noteFirstStart(ctx, st, cfg); err != nil {
			return 0, err
		}
		// A one-shot starts what it depends on, and on an update
		// recreates a dependency whose configuration changed, so a
		// failure from here on has services to put back, as one after
		// start-services does.
		st.Set(keyServicesTouched, true)
		res, err := d.runOneShot(ctx, cfg, spec.Service, ports.RunOptions{
			Env:     ports.ServiceEnvVars(env),
			Timeout: spec.Timeout.Or(domain.DefaultOperationTimeout),
			Remove:  true,
			Started: validatedServices(st),
		})
		if err != nil {
			return 0, err
		}
		// Exit 2 is "nothing to do", as it is for a hook. The adapter
		// returns it as data for exactly this reading, and treating it
		// as a failure made a migration service that had nothing to
		// migrate stop the deployment for manual intervention.
		if res.ExitCode == 2 {
			st.Detail("schema is already current")
			return 0, nil
		}
		if !res.OK() {
			// Quoted, as a failed hook is, because the error is the
			// only place the output survives: the one-shot is removed
			// when it exits, the journal keeps no output, and the presenters
			// show it only under --verbose, which a unit started by
			// systemd does not pass.
			msg := fmt.Sprintf("%s, the service %q, exited with code %d",
				which, spec.Service, res.ExitCode)
			if tail := domain.LastLines(res.Output, 3); tail != "" {
				msg += ": " + tail
			}
			return 0, domain.RuntimeError(nil, "%s", msg).
				WithHint("the database may be partially migrated; " +
					"the migration's full output is shown only with --verbose")
		}
		return 0, nil

	case domain.OperationKindHook:
		outcome, err := d.Hooks.Run(ctx, rel, spec.Command, env,
			spec.Timeout.Or(domain.DefaultOperationTimeout))
		if err != nil {
			return 0, err
		}
		if outcome.Skipped {
			st.Detail("schema is already current")
		}
		return outcome.Result.SchemaVersion, nil

	default:
		return 0, domain.ValidationError(nil,
			"%s has an unsupported kind %q", which, spec.Kind)
	}
}

// fallbackRelease is what a failed update's compensation would leave current:
// the release that was running when it began.
type fallbackRelease struct {
	Version       domain.Version
	Compatibility domain.Compatibility

	// Known is false when its manifest could not be read. Nothing is then
	// assumed about what it can run against.
	Known bool

	// Secrets are the names it declares, which an update does not generate
	// (RFC 0036 §5.2). Empty when they could not be read.
	Secrets map[string]bool
}

// passIfFallbackCannotRead marks the point of no return once migrations have
// left a database the fallback release cannot run against.
//
// Without it, a failure after `migrate` -- a service that does not start, a
// health check that never passes -- compensated back to the old release over
// the migrated database and reported "earlier changes were rolled back": the
// old release current, recorded at the old schema, reading one it does not
// understand, and the next boot's `apply` running its migrations against it.
// That is the rollback RFC 0001 refuses to perform, performed by compensation.
//
// The judgement is AssessRollback's, as `rollback` and the unattended gate
// make it, so the three cannot disagree about what is recoverable. The schema
// is the one the hook reported, then the one the release declares it produces.
// A skipped migration is judged too: on a resumed update it is the attempt
// before the crash that moved the schema. An operation with no fallback --
// apply, rollback, a first install -- has nothing to protect.
func passIfFallbackCannotRead(st *engine.State, rel domain.Release, runtime string, reported int) {
	fb, err := engine.GetTyped[fallbackRelease](st, engine.KeyFallbackRelease)
	if err != nil {
		return
	}
	if !fb.Known {
		st.PassPointOfNoReturn(fmt.Sprintf("the manifest of %s, which a rollback would "+
			"return to, could not be read, so whether it can run against the migrated "+
			"database is unknown", fb.Version))
		return
	}
	compat := rel.Manifest.EffectiveCompatibility(runtime)
	schema := reported
	if schema <= 0 {
		schema = compat.DatabaseSchemaProduces
	}
	if a := domain.AssessRollback(compat, fb.Compatibility, schema); a.RestoreRequired {
		st.PassPointOfNoReturn(fmt.Sprintf("returning to %s would need a database restore (%s). "+
			"%s's configuration and containers are left in place, and once the cause is fixed "+
			"`morzer update --to %s` finishes the update; restoring the pre-update backup is "+
			"the way back", fb.Version, a.Reason, rel.Version(), rel.Version()))
	}
}

// stepStartServices brings the project up and waits for container health.
func stepStartServices(d *Deps, inst domain.Installation, rel domain.Release, opts Options) engine.Step {
	return engine.Step{
		ID:          "start-services",
		Description: "start services",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     20 * time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			cfg, err := engine.GetTyped[ports.RuntimeConfig](st, engine.KeyRuntimeConfig)
			if err != nil {
				return err
			}
			if err := d.noteFirstStart(ctx, st, cfg); err != nil {
				return err
			}
			// Before Up, not after: a failed Up may still have
			// replaced some of the containers.
			st.Set(keyServicesTouched, true)
			return d.saidOnFirstStart(ctx, st, d.up(ctx, cfg, ports.UpOptions{
				Wait:          true,
				WaitTimeout:   10 * time.Minute,
				RemoveOrphans: true,
				ForceRecreate: opts.ForceRecreate,
			}))
		},
		Verify: func(ctx context.Context, st *engine.State) error {
			cfg, err := engine.GetTyped[ports.RuntimeConfig](st, engine.KeyRuntimeConfig)
			if err != nil {
				return err
			}
			states, err := d.Runtime.Status(ctx, cfg)
			if err != nil {
				return err
			}
			var down []string
			for _, s := range states {
				// A one-shot service that exited cleanly is not
				// a failure: migration containers legitimately
				// finish and stay finished.
				if s.State == "exited" && s.ExitCode == 0 {
					continue
				}
				if !s.Running() {
					down = append(down, fmt.Sprintf("%s (%s)", s.Name, s.State))
				}
			}
			if len(down) > 0 {
				return d.saidOnFirstStart(ctx, st, domain.RuntimeError(nil,
					"service(s) not running after start: %s", strings.Join(down, ", ")).
					WithHint("`morzer logs <service>` says why"))
			}
			return nil
		},
		// No Compensate: stopping the services would take the product
		// down, which on an `apply` over a running deployment is worse
		// than leaving the previous version serving traffic. `update`
		// brings the previous release back up from its restore point's
		// compensator, which runs after configuration and secrets have
		// been put back (restorePreviousRuntime).
	}
}

// keyFirstStart says whether the project had no container before this
// operation started one. True, the configuration's rollback takes down what
// was started before it removes the files: left, the containers restart over
// them, and Docker makes a directory of each missing bind source, which every
// later apply trips on (#300). With containers there before, they are what was
// there, and stay.
const keyFirstStart = "first-start"

// noteFirstStart records keyFirstStart once, before the first thing that can
// start a container: a migration's one-shot starts what it depends on, ahead of
// start-services, which would then find it. Unreadable, nothing starts, since a
// start that could not tell would leave what it made.
func (d *Deps) noteFirstStart(ctx context.Context, st *engine.State, cfg ports.RuntimeConfig) error {
	if _, decided := st.Get(keyFirstStart); decided {
		return nil
	}
	states, err := d.Runtime.Status(ctx, cfg)
	if err != nil {
		return err
	}
	st.Set(keyFirstStart, len(states) == 0)
	return nil
}

// downFirstStart takes down what a first start created, volumes kept.
func (d *Deps) downFirstStart(ctx context.Context, st *engine.State) error {
	v, _ := st.Get(keyFirstStart)
	if first, _ := v.(bool); !first {
		return nil
	}
	cfg, err := engine.GetTyped[ports.RuntimeConfig](st, engine.KeyRuntimeConfig)
	if err != nil {
		return err
	}
	st.Detail("taking down the containers this first start created")
	return d.Runtime.Down(ctx, cfg, ports.DownOptions{RemoveOrphans: true, Timeout: 2 * time.Minute})
}

// keyServicesTouched says start-services began replacing containers, so a
// failed update has more to put back than files.
const keyServicesTouched = "services-touched"

// keySecretsKept says render-secrets' compensator left its directory for the
// containers reading it, so it still holds this operation's secrets.
const keySecretsKept = "secrets-kept"

// keyConfigNotRestored says the configuration compensator could not put every
// file back, so nothing may be started against what is there.
const keyConfigNotRestored = "config-not-restored"

// stepHealthChecks waits for the application to report ready.
func stepHealthChecks(d *Deps, inst domain.Installation, rel domain.Release, profiles []string) engine.Step {
	return engine.Step{
		ID:          "health-checks",
		Description: "wait for health checks",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     15 * time.Minute,
		Check: func(ctx context.Context, st *engine.State) (bool, error) {
			return len(rel.Manifest.HealthChecksOn(d.platform())) == 0, nil
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			// The operation running the check, as every hook is told
			// (hooks.md): `update`, `rollback`, `start` and `restart` run
			// this step too.
			specs, err := d.checkSpecs(inst, rel, profiles, st.OpID, st.OpType)
			if err != nil {
				return err
			}

			results, err := d.Health.WaitReady(ctx, specs)
			st.Set(engine.KeyHealthResults, results)
			if err != nil {
				return d.saidOnFirstStart(ctx, st, err)
			}
			st.Detail("%d check(s) passing", len(results))
			return nil
		},
	}
}

// checkSpecs resolves manifest health checks into runnable specs.
//
// The URL is rendered against the parameters, so a probe follows the port the
// deployment actually publishes. Without this a changed port produces a
// deployment that works and an `apply` that fails at "wait for health".
func (d *Deps) checkSpecs(
	inst domain.Installation, rel domain.Release, profiles []string, opID string, opType domain.OperationType,
) ([]ports.CheckSpec, error) {
	env := d.hookEnv(inst, rel, domain.Version{}, opID, opType, ports.PhaseHealthCheck, false)

	params, err := d.parameters(rel, inst)
	if err != nil {
		return nil, err
	}
	profiles, err = d.readSelection(rel, inst, profiles)
	if err != nil {
		return nil, err
	}
	checks, err := rel.Manifest.ResolveHealthChecks(params, profiles, d.platform())
	if err != nil {
		return nil, err
	}

	specs := make([]ports.CheckSpec, 0, len(checks))
	for _, check := range checks {
		specs = append(specs, ports.CheckSpec{
			Check:      check,
			WorkingDir: rel.Root,
			Env:        ports.HookEnvVars(env),
		})
	}
	return specs, nil
}

// stepSmokeTest runs the release's end-to-end check.
func stepSmokeTest(d *Deps, inst domain.Installation, rel domain.Release, opts Options) engine.Step {
	spec, declared := rel.Manifest.Operation(inst.RuntimeName(), domain.OpSmokeTest, d.platform())

	return engine.Step{
		ID:          "smoke-test",
		Description: "smoke test",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     spec.Timeout.Or(domain.DefaultOperationTimeout),
		Check: func(ctx context.Context, st *engine.State) (bool, error) {
			return !declared, nil
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			env := d.hookEnv(inst, rel, opts.PreviousVersion, st.OpID,
				st.OpType, ports.PhaseSmokeTest, st.DryRun)

			outcome, err := d.Hooks.Run(ctx, rel, spec.Command, env, spec.Timeout.Or(domain.DefaultOperationTimeout))
			if err != nil {
				return domain.HealthError(err, "the smoke test failed").
					WithHint("the product started but does not behave correctly; " +
						"the test's output is in the log")
			}
			if outcome.Result.Message != "" {
				st.Detail("%s", outcome.Result.Message)
			}
			return nil
		},
	}
}

// stepRecordState writes the release pointer and the current symlink.
func stepRecordState(d *Deps, inst domain.Installation, rel domain.Release, opts Options) engine.Step {
	return engine.Step{
		ID:          "record-state",
		Description: "record installed release",
		Idempotent:  true,
		OnFailure:   engine.Abort,
		Timeout:     time.Minute,
		// The pointer has no undo: an update interrupted after it is
		// finished by --resume, not rolled back under it (#813).
		Commits: true,
		Execute: func(ctx context.Context, st *engine.State) error {
			record := domain.ReleaseRecord{
				SchemaVersion:   domain.InstallationSchemaVersion,
				Name:            rel.Name(),
				Version:         rel.Version(),
				Digest:          rel.Digest,
				Root:            rel.Root,
				InstalledAt:     domain.NewTime(d.now()),
				OperationID:     st.OpID,
				SchemaAtInstall: engine.MustGet[int](st, engine.KeySchemaVersion),
				SourceRef:       opts.SourceRef,
			}
			// apply and rollback pass none, and must not erase what
			// update recorded: a re-converge does not change where a
			// release came from, and rolling back to one that was
			// fetched from a registry leaves it still from there.
			if record.SourceRef == "" {
				record.SourceRef = d.recordedSourceRef(ctx, rel.Root)
			}
			// A re-converge installs nothing: the release keeps the date it
			// was installed on. An unreadable record would fail the write below.
			installed, err := d.State.CurrentRelease(ctx)
			if err != nil {
				return err
			}
			if installed.Root == rel.Root && atomicfs.SameDigest(installed.Digest, rel.Digest) && !installed.InstalledAt.IsZero() {
				record.InstalledAt = installed.InstalledAt
			}
			// A re-converge whose migrations reported nothing has not
			// moved the schema, and a migration service never reports
			// one (#143). Only the current release's, though: an update
			// whose migrations said nothing may still have moved it, and
			// the old value would claim a schema rollback reads as safe.
			if record.SchemaAtInstall == 0 {
				if current, err := d.State.CurrentRelease(ctx); err == nil && current.Root == rel.Root {
					record.SchemaAtInstall = current.SchemaAtInstall
				}
			}
			// The signature checked when the release was staged: this
			// operation's own when it staged it, else the record's for
			// the same release, carried forward as the schema is.
			if check, err := engine.GetTyped[domain.SignatureCheck](st, keySignatureCheck); err == nil {
				record.SignatureVerified = &check
			} else if current, err := d.State.CurrentRelease(ctx); err == nil &&
				current.Root == rel.Root && current.Digest == rel.Digest {
				record.SignatureVerified = current.SignatureVerified
			}
			d.adoptStagedCandidate(ctx, &record)
			if err := d.State.SetCurrentRelease(ctx, record); err != nil {
				return err
			}
			// Nothing rolls the operation back past the pointer, so the
			// copies of what its render replaced undo nothing now. Left by
			// a crash or a failure to remove them, they are still nobody's:
			// they name the release recorded when they were kept (keptUndo).
			d.removeUndo(opts.undo)
			// Only after the release is recorded as current. A crash
			// between the two leaves a candidate for a release that
			// is already installed, which the next poll resolves by
			// finding the tag unmoved -- the other order would leave
			// a machine that has forgotten what it staged and has not
			// recorded installing it.
			//
			// Reported rather than returned. What follows it is the
			// symlink swap that makes `current` true for anything
			// reading the filesystem, and state has already been
			// written -- so a failure to forget a candidate would
			// leave the deployment naming one release and pointing
			// at another over a bookkeeping file whose entire cost
			// of loss is one fetch. An advisory write must not
			// outrank the outcome it trails.
			if err := d.retireStagedCandidate(ctx, record); err != nil {
				st.Warn("the staged update candidate could not be cleared: %s",
					domain.AsError(err).Message)
			}
			// The symlink swap is what makes `current` atomic for
			// anything reading the filesystem directly.
			return atomicfs.ReplaceSymlink(rel.Root, d.Paths.CurrentLink())
		},
	}
}

// resolveCurrentRelease loads the release the installation points at.
func (d *Deps) resolveCurrentRelease(ctx context.Context, record domain.ReleaseRecord) (domain.Release, error) {
	return d.resolveRelease(record, release.Load)
}

// resolveCurrentReleaseCached is resolveCurrentRelease for what a fleet
// publish runs every minute, its row and its facts task: it reuses the digest
// of a release whose files a stat says are unchanged (#724). Update, rollback,
// `release verify` and doctor hash the whole release every time.
func (d *Deps) resolveCurrentReleaseCached(record domain.ReleaseRecord) (domain.Release, error) {
	return d.resolveRelease(record, func(root string) (domain.Release, error) {
		return release.LoadWithDigest(root, d.cachedDigestTree)
	})
}

// currentReleaseRoot is where the release record points, or failing that the
// current symlink: a state file lost to a partial restore should not make the
// deployment unreadable when /opt still says what is installed.
func (d *Deps) currentReleaseRoot(record domain.ReleaseRecord) (string, error) {
	root := record.Root
	if root == "" {
		target, err := atomicfs.ReadSymlink(d.Paths.CurrentLink())
		if err != nil {
			return "", err
		}
		root = target
	}
	if root == "" {
		return "", domain.InstallationError(domain.ErrReleaseNotFound,
			"no release is installed").
			WithHint("run `morzer update <bundle>` to install one")
	}
	return root, nil
}

func (d *Deps) resolveRelease(record domain.ReleaseRecord, load func(string) (domain.Release, error)) (domain.Release, error) {
	root, err := d.currentReleaseRoot(record)
	if err != nil {
		return domain.Release{}, err
	}
	rel, err := load(root)
	if err != nil {
		return domain.Release{}, err
	}

	// The same version appearing with a different digest is an error, not a
	// warning: it means the release directory was modified after
	// installation, and nothing downstream can be trusted to be what was
	// verified.
	if record.Digest != "" && !atomicfs.SameDigest(rel.Digest, record.Digest) {
		return domain.Release{}, domain.ValidationError(domain.ErrDigestMismatch,
			"the release at %s no longer matches the digest recorded at install time", root).
			WithHint("the release directory has been modified; reinstall the bundle")
	}
	return rel, nil
}

// gateUnfinished refuses to start a new operation while a previous one still
// needs a human, or was left journaled as running by a process that died.
//
// It is the one gate that guards intent rather than capacity -- a reboot's
// `apply --startup` proceeding over a state flagged for manual intervention is
// exactly how a recoverable failure becomes an unrecoverable one. It runs
// before the engine journals anything: a refusal that recorded an operation of
// its own would become the newest record of its type and shadow the very wreck
// `--resume` needs to find. A resume is exempt from exactly one record -- the
// one it is continuing -- and no other: a crashed update must still block an
// `apply --resume` that would mutate over it.
func (d *Deps) gateUnfinished(ctx context.Context, exclude string) error {
	if err := d.gateSecretMigration(); err != nil {
		return err
	}
	return d.gateUnfinishedOperations(ctx, exclude)
}

// gateSecretMigration holds every operation while a secret migration's
// commit is unfinished: its record may say only that it failed, and the
// secret state may be half moved until --resume finishes it (RFC 0077 §5.6).
func (d *Deps) gateSecretMigration() error {
	migrator, ok := d.Secrets.(ports.SecretSuiteMigrator)
	if !ok {
		return nil
	}
	pending, err := migrator.MigrationPending()
	if err != nil {
		return err
	}
	if pending {
		return domain.Preflight(errUnfinishedOperation, "a migration of the secret state did not finish").
			WithHint("run `morzer secret recipients migrate --resume` to finish it")
	}
	return nil
}

// gateUnfinishedOperations is gateUnfinished without the secret migration's
// gate, for the migration itself, which finishes what that gate holds.
func (d *Deps) gateUnfinishedOperations(ctx context.Context, exclude string) error {
	unfinished, err := d.State.UnfinishedOperations(ctx)
	if err != nil {
		return err
	}
	lock := d.deploymentLock(ctx)
	others := make([]domain.OperationRecord, 0, len(unfinished))
	for _, rec := range unfinished {
		// Only a non-empty ID excludes: a corrupt record that
		// unmarshalled without one must still block, not silently match
		// the "nothing to exclude" sentinel.
		if exclude != "" && rec.ID == exclude {
			continue
		}
		if !holdsBack(rec, lock) {
			continue
		}
		others = append(others, rec)
	}
	if len(others) == 0 {
		return nil
	}
	res := preflight.NoUnfinishedOperation(others, d.resumes(ctx, nil, others)).Run(ctx)
	if res.Status != events.CheckFail {
		return nil
	}
	return domain.Preflight(errUnfinishedOperation, "%s", res.Message).WithHint("%s", res.Remedy)
}

// lockRead is the deployment lock as one read of it found it.
type lockRead struct {
	owner ports.LockOwner
	held  bool
}

// deploymentLock reads the deployment lock: zero and not held when it cannot
// be read.
func (d *Deps) deploymentLock(ctx context.Context) lockRead {
	if d.Locker == nil {
		return lockRead{}
	}
	owner, held, err := d.Locker.Owner(ctx, "deployment")
	if err != nil {
		return lockRead{}
	}
	return lockRead{owner: owner, held: held}
}

// live is the id of the record the lock's holder runs: the one it resumes,
// which keeps its id under a lock taken with a new one, or else the id it
// locked with, which a fresh operation journals under. Named, not guessed from
// the type: a holder that journals nothing, as `backup push`, or has not
// journaled yet runs no record of its type left running before it (#856).
// Empty when nobody holds the lock.
func (l lockRead) live() string {
	switch {
	case !l.held:
		return ""
	case l.owner.Resumes != "":
		return l.owner.Resumes
	default:
		return l.owner.OperationID
	}
}

// holdsBack reports whether gateUnfinished holds the next operation back over
// rec, given the deployment lock: an unfinished record, but not a task the
// lock proves abandoned, which is journaled interrupted once the lock is taken
// (withLock) and holds back nothing before then.
func holdsBack(rec domain.OperationRecord, lock lockRead) bool {
	var gone ports.LockOwner
	if !lock.held {
		gone = lock.owner
	}
	return rec.Unfinished() && !abandonedTask(rec, gone)
}

// needingAttention is what status, the metrics export, the fleet row and the
// console list as needing a person: every record gateUnfinished holds the next
// operation back over, but the one running now (#856). Flagged for manual
// intervention, left running by a process that died, or interrupted past its
// point of no return, each stays until its resume or
// `morzer status --clear-intervention` clears it.
//
// recs is the journal, and before the lock as read before it was. The lock is
// read again here: an operation that finished, or started, between the two
// reads was running in one of them, and a record left running while nobody
// held the lock in either is a crash's.
func (d *Deps) needingAttention(ctx context.Context, recs []domain.OperationRecord, before lockRead) []domain.OperationRecord {
	after := d.deploymentLock(ctx)
	then, now := before.live(), after.live()
	var out []domain.OperationRecord
	for _, rec := range recs {
		live := rec.Status == domain.StatusRunning && rec.ID != "" && (rec.ID == then || rec.ID == now)
		if holdsBack(rec, after) && !live {
			out = append(out, rec)
		}
	}
	return out
}

// resumes holds, for each type among held, the record its --resume continues
// (latestResumable). It is the record NoUnfinishedOperation offers a resume
// to: one rule for the gate, status and doctor, so none offers a resume to a
// record it does not continue (#875).
//
// recs is the journal as status read it, in the order operations last ran, or
// nil for a caller that holds only the unfinished records. By start time it
// names the newest record of a type the journal's own order names, which a
// resume reads, but for two that started in the same second, which the
// journal orders by which reached it first and recs does not keep: a clear
// writes the older last. Only then, or without recs, is the journal read.
func (d *Deps) resumes(ctx context.Context, recs, held []domain.OperationRecord) map[domain.OperationType]domain.OperationRecord {
	out := map[domain.OperationType]domain.OperationRecord{}
	for _, rec := range held {
		if _, asked := out[rec.Type]; asked {
			continue
		}
		out[rec.Type] = domain.OperationRecord{}
		// The newest may be one a resume refuses, as it stopped short of
		// nothing: finished, it is held by nothing, and flagged for a
		// person, it is offered no resume (NoUnfinishedOperation).
		next, sure := newestByStart(recs, rec.Type)
		if !sure {
			// Nil when the journal cannot be read: no resume offered,
			// and the clear still is.
			next, _ = d.latestResumable(ctx, rec.Type)
		}
		if next != nil {
			out[rec.Type] = *next
		}
	}
	return out
}

// newestByStart is the record of opType in recs that started last, and whether
// it is the only one that started then; false when recs holds none.
func newestByStart(recs []domain.OperationRecord, opType domain.OperationType) (*domain.OperationRecord, bool) {
	var newest *domain.OperationRecord
	only := false
	for i := range recs {
		switch {
		case recs[i].Type != opType:
		case newest == nil || recs[i].StartedAt.After(newest.StartedAt.Time):
			newest, only = &recs[i], true
		case recs[i].StartedAt.Equal(newest.StartedAt.Time):
			only = false
		}
	}
	return newest, only
}

// errUnfinishedOperation is the cause of gateUnfinished's refusal, for a caller
// that names the refusal rather than repeating it: the facts task's class on
// the fleet row (#574).
var errUnfinishedOperation = errors.New("an operation is unfinished")

// abandonedTask reports whether rec is the facts run left running by the
// process the deployment lock proves gone: gone is the record that holder left,
// zero when there is none.
//
// The facts run by name and nothing else. morzer neither resumes nor
// compensates a task, and RFC 0035 decision 9 flags no failed task for a
// person, but a task's container is the runtime's and outlives a manager killed
// with SIGKILL: an operator's task, a restore or a reindex, may still be at work
// with its manager gone, and its record holds the next operation back until a
// person has looked. The facts run, which nobody is there to clear, only prints.
// Every other kind, one this manager does not know and a record naming none
// keep their --resume or their manual clear (#574).
func abandonedTask(rec domain.OperationRecord, gone ports.LockOwner) bool {
	return rec.Type == domain.OpTypeTask && rec.Flags["facts"] == "true" && rec.Status == domain.StatusRunning &&
		gone.OperationID != "" && rec.ID == gone.OperationID
}

// interruptAbandonedTask journals as interrupted, in the installation state
// names, the task the holder its deployment lock was taken over from left
// running, and says so. Called with the lock held, so nothing else writes the
// record meanwhile; gone is that holder's record, zero when the lock was not
// taken over from a dead one.
func (d *Deps) interruptAbandonedTask(ctx context.Context, state ports.StateStore, gone ports.LockOwner) {
	if gone.OperationID == "" {
		return
	}
	recs, err := state.Operations(ctx, ports.Filter{ID: gone.OperationID})
	if err != nil {
		// Said, since taking the lock spent the holder's record: no later
		// command finds it again.
		d.warnf("operation %s was left running by process %d, which is gone, "+
			"and its record could not be read: %s", gone.OperationID, gone.PID, domain.AsError(err).Message)
		return
	}
	if len(recs) == 0 || !abandonedTask(recs[0], gone) {
		return
	}
	rec, now := recs[0], d.now()
	step := ""
	rec.Steps = slices.Clone(rec.Steps)
	for i := range rec.Steps {
		if rec.Steps[i].Status == domain.StepRunning {
			rec.Steps[i].Status, step = domain.StepInterrupted, rec.Steps[i].ID
		}
	}
	rec.Status = domain.StatusInterrupted
	rec.FinishedAt = domain.NewTime(now)
	ended := domain.Interrupted("the process running it, pid %d, ended before it finished", gone.PID)
	if step != "" {
		ended = domain.Interrupted("the process running it, pid %d, ended during step %q", gone.PID, step)
	}
	rec.Error = ended.WithOp(rec.ID, step)
	rec.Flags = maps.Clone(rec.Flags) // never nil: it says facts
	rec.Flags["abandoned_at"] = now.UTC().Format(time.RFC3339)
	if err := state.AppendOperation(ctx, rec); err != nil {
		d.warnf("operation %s (task) was left running by process %d, which is gone, "+
			"and could not be journaled as interrupted: %s", rec.ID, gone.PID, domain.AsError(err).Message)
		return
	}
	d.warnf("operation %s (task %s) was left running by process %d, which is gone; journaled it as interrupted",
		rec.ID, rec.Flags["task"], gone.PID)
}

// excludeID names the record a resume is continuing, or nothing.
func excludeID(prior *domain.OperationRecord) string {
	if prior == nil {
		return ""
	}
	return prior.ID
}

// refreshResumable re-reads the record a resume is about to continue, under
// the deployment lock.
//
// The record was found before the lock was taken; with --wait, the holder we
// queued behind may have been resuming the same operation -- and finishing
// it. Resuming from the stale snapshot would re-run an operation that already
// completed. The refusal when the record changed identity is deliberate: the
// operator asked to continue a specific wreck, and whatever is unfinished now
// is a different decision.
func (d *Deps) refreshResumable(ctx context.Context, opType domain.OperationType, prior *domain.OperationRecord) (*domain.OperationRecord, error) {
	fresh, err := d.findResumable(ctx, opType)
	if err != nil {
		return nil, domain.AsError(err).
			WithHint("the operation may have finished while waiting for the deployment lock; " +
				"run `morzer status` to see where things stand")
	}
	if prior != nil && fresh.ID != prior.ID {
		return nil, domain.Usage(
			"the resumable %s operation changed while waiting for the deployment lock: "+
				"found %s, was resuming %s", opType, fresh.ID, prior.ID).
			WithHint("re-run `morzer %s --resume` to continue the current one", opType)
	}
	return fresh, nil
}

// refuseMovedRelease refuses to run a plan made for a release that is no longer
// current, under the deployment lock.
//
// Every operation that acts on the current release reads it before the lock is
// taken, and plans against it: the version it journals as "from", the
// compatibility gate, the release whose operations and hooks it runs, the
// PREVIOUS_VERSION those hooks are told. With --wait, the holder we queued
// behind may have been an update or a rollback that moved it. Re-planning here
// is not an option -- a plan's checks ran outside the lock, some against a
// fetched bundle -- so the operator re-runs it against what is installed now.
//
// Not the whole record: an apply rewrites the record of the release it is
// already on, and its time and operation id move nothing a plan read.
func (d *Deps) refuseMovedRelease(ctx context.Context, planned domain.ReleaseRecord) error {
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return err
	}
	return refuseMoved("installed", planned, current)
}

// refuseChangedInstallation is refuseMovedRelease for what the converge renders
// from: a `config set` of the profile, a parameter or the domains that landed
// while this waited for the lock. The steps were built for what was read
// before it, and would deploy that under a record that says otherwise.
//
// Only the parameters the release being converged declares: one it does not
// is rendered by nothing, and retire-parameters decides it when it runs.
func (d *Deps) refuseChangedInstallation(
	ctx context.Context, planned domain.Installation, declared map[string]domain.ParameterSpec,
) error {
	now, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return err
	}
	if !sameProfiles(now.Profiles, planned.Profiles) {
		return domain.Usage(
			"the installation's profile changed while waiting for the deployment lock, from %s to %s",
			profileName(planned.Profiles), profileName(now.Profiles)).
			WithHint("run the same command again to plan against %s", profileName(now.Profiles))
	}
	// By name, never a value, as every refusal about parameters is.
	before, after := declaredValues(planned.Parameters, declared), declaredValues(now.Parameters, declared)
	var changed []string
	for name := range declared {
		was, had := before[name]
		is, has := after[name]
		if had != has || was != is {
			changed = append(changed, name)
		}
	}
	if len(changed) > 0 {
		slices.Sort(changed)
		return domain.Usage("parameters changed while waiting for the deployment lock: %s",
			strings.Join(changed, ", ")).
			WithHint("run the same command again to plan against the values now recorded")
	}
	if !slices.Equal(now.Domains, planned.Domains) {
		// As `config get installation.domains` reads them.
		list := func(domains []string) string {
			if len(domains) == 0 {
				return "none"
			}
			return strings.Join(domains, ",")
		}
		return domain.Usage("the installation's domains changed while waiting for the deployment lock, from %s to %s",
			list(planned.Domains), list(now.Domains)).
			WithHint("run the same command again to plan against them")
	}
	return nil
}

// refuseMoved compares a release record a plan read before the lock with the
// same record read under it.
//
// Root and digest name the release. The schema it recorded is what update and
// rollback check compatibility against, and an apply of the same release whose
// migrations went further records a new one.
func refuseMoved(which string, planned, now domain.ReleaseRecord) error {
	if now.Root != planned.Root || now.Digest != planned.Digest {
		return domain.Usage(
			"the %s release changed from %s to %s while waiting for the deployment lock",
			which, describeRelease(planned), describeRelease(now)).
			WithHint("run the same command again to plan against %s", describeRelease(now))
	}
	if now.SchemaAtInstall != planned.SchemaAtInstall {
		return domain.Usage(
			"the database schema recorded for the %s release %s changed from %d to %d "+
				"while waiting for the deployment lock",
			which, describeRelease(now), planned.SchemaAtInstall, now.SchemaAtInstall).
			WithHint("run the same command again to plan against schema %d", now.SchemaAtInstall)
	}
	return nil
}

// describeRelease names a release record for a message, including the absence
// of one, whose version renders as an empty string.
func describeRelease(r domain.ReleaseRecord) string {
	if r.IsZero() {
		return "none"
	}
	return r.Version.String()
}

// findResumable locates the operation --resume should continue.
//
// The newest record of the type decides. A crashed process leaves `running`,
// an operator's Ctrl-C leaves `interrupted`, an aborting step leaves `failed`
// -- each of those is the engine's definition of resumable. Anything that
// finished otherwise supersedes older wreckage: resuming an operation from
// before the last success would re-apply history. UnfinishedOperations is
// deliberately not the source here -- it carries only what needs *attention*
// (running, manual-intervention), and an interrupted operation is exactly the
// one the operator was told `--resume` would continue.
func (d *Deps) findResumable(ctx context.Context, opType domain.OperationType) (*domain.OperationRecord, error) {
	rec, err := d.latestResumable(ctx, opType)
	if err != nil || rec != nil {
		return rec, err
	}
	return nil, domain.Usage("no interrupted %s operation to resume", opType).
		WithHint("run the command without --resume")
}

// latestResumable is findResumable without the refusal: nil when nothing
// waits for --resume. A journal that cannot be read is an error, never the
// absence of a record.
func (d *Deps) latestResumable(ctx context.Context, opType domain.OperationType) (*domain.OperationRecord, error) {
	all, err := d.State.Operations(ctx, ports.Filter{})
	if err != nil {
		return nil, err
	}
	for _, rec := range all {
		if rec.Type != opType {
			continue
		}
		switch rec.Status {
		case domain.StatusRunning, domain.StatusInterrupted, domain.StatusFailed:
			return &rec, nil
		}
		break
	}
	return nil, nil
}

// replacedFlag prefixes the journal flag that records a kept copy, keyed by
// the target, so a summary can name it after the step has run.
const replacedFlag = "replaced:"

func (d *Deps) replacedDir(opID string) string {
	return filepath.Join(d.Paths.VarDir, "replaced", opID)
}

// keepReplaced copies a file no installed release rendered before the render
// replaces it (RFC 0048 decisions 3 and 5). Under the data directory and not
// beside the file, which a `conf.d/*` include would load. Owner-only, as the
// file may hold a credential; its own mode is in the journal.
func (d *Deps) keepReplaced(st *engine.State, target string, backup configBackup) error {
	// Cleaned, so no spelling of the target climbs out of the directory. A
	// Windows target's drive is kept as a folder named as its share is,
	// C:\x as C$\x, since a path joined under another cannot hold a drive,
	// and rollback names the target on its own drive from it
	// (keptCopiesNote). The $ tells it from a folder of a target 0.27.0
	// kept without a drive, /c/x as c\x.
	// WriteFile creates the missing directories 0700 and makes them durable
	// before the target is replaced.
	clean := filepath.Clean(target)
	vol := filepath.VolumeName(clean)
	drive := ""
	if len(vol) == 2 && vol[1] == ':' {
		drive = vol[:1] + "$"
	}
	kept := filepath.Join(d.replacedDir(st.OpID), drive, clean[len(vol):])
	if err := atomicfs.WriteFile(kept, backup.Content, 0o600); err != nil {
		return err
	}
	st.SetFlag(replacedFlag+target, fmt.Sprintf("%s mode %04o", kept, backup.Mode))
	return nil
}

// undoDir holds, for each operation that keeps them, the files its render
// replaced, where a later process finds them (#813): an interruption's undo
// needs them, and so does a resumed run's, whose render finds the files
// already written. Owner-only, as a file may hold a credential, and under the
// manager's directory rather than beside the files, which a `conf.d/*`
// include would load.
func (d *Deps) undoDir(opID string) string {
	return filepath.Join(d.Paths.ManagerDir(), "undo", opID)
}

// undoCopies is what keepUndo keeps on disk.
type undoCopies struct {
	// RecordedBy is the operation that recorded the release current when the
	// copies were kept. They put the files back under that record and no
	// other, and every record written names the operation that wrote it.
	RecordedBy string                  `json:"recorded_by"`
	Files      map[string]configBackup `json:"files"`
}

func (d *Deps) undoFile(opID string) string {
	return filepath.Join(d.undoDir(opID), "configuration.json")
}

// keepUndo writes the copies of what the render has replaced so far, before
// it replaces the next file. Nothing for an operation that keeps none.
//
// ponytail: rewrites every copy for each file, n(n+1)/2 entries for n files;
// one file per copy if releases come to render hundreds.
func (d *Deps) keepUndo(ctx context.Context, opID string, files map[string]configBackup) error {
	if opID == "" {
		return nil
	}
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return err
	}
	data, err := json.Marshal(undoCopies{RecordedBy: current.OperationID, Files: files})
	if err != nil {
		return domain.Internal(err, "cannot encode the copies of the configuration")
	}
	return atomicfs.WriteFile(d.undoFile(opID), data, 0o600)
}

// keptUndo reads the copies an earlier run of the operation kept that are
// still its undo, nil when it kept none.
//
// None once the release is recorded again: record-state has recorded the
// operation's, past which nothing rolls it back, and a crash before it removed
// them leaves them beside it (#813). And a copy only where the file holds what
// was written over it: a copy is kept before the write, which a crash may have
// cut off, and a file put there since is one the render never replaced, to be
// treated as a first run treats it.
func (d *Deps) keptUndo(ctx context.Context, opID string) (map[string]configBackup, error) {
	if opID == "" {
		return nil, nil
	}
	path := d.undoFile(opID)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var kept undoCopies
	if err == nil {
		err = json.Unmarshal(data, &kept)
	}
	if err != nil {
		return nil, domain.InstallationError(err, "cannot read the copies of the configuration at %s", path).
			WithHint("they are what this operation's undo puts back; run `morzer doctor`")
	}
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return nil, err
	}
	if current.OperationID != kept.RecordedBy {
		return nil, nil
	}
	files := make(map[string]configBackup, len(kept.Files))
	for target, backup := range kept.Files {
		// Gone is what a first run finds too. Unreadable cannot be told
		// written or not, and is refused: passed over, the undo would
		// report success and its copy go with it.
		got, err := os.ReadFile(target)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return nil, domain.InstallationError(err,
				"cannot read %s to tell whether this operation wrote it", target).
				WithHint("the copy of what was there before is kept under %s; run `morzer doctor`", d.undoDir(opID))
		case slices.Contains(backup.Wrote, digestOf(got)):
			files[target] = backup
		}
	}
	return files, nil
}

// digestOf is what keptUndo compares a file's bytes by.
func digestOf(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// putBackKept puts back what an earlier run of the operation replaced, when
// this run's render did not run to do it: a resume that fails or is rolled
// back before it gets there (#813). Nothing when the render ran here, whose
// own undo has put the copies back by now.
func (d *Deps) putBackKept(ctx context.Context, st *engine.State, opID string) error {
	if _, ran := st.Get(keyConfigBackups); ran {
		return nil
	}
	kept, err := d.keptUndo(ctx, opID)
	if err != nil || len(kept) == 0 {
		return err
	}
	st.Set(keyConfigBackups, kept)
	if err := restoreConfigBackups(st, false); err != nil {
		return err
	}
	// The run that kept them may have rendered the new release's secrets
	// and started its services before it stopped, and nothing in this run
	// says it did not: the previous release comes back whole, as after a
	// start that failed here (restorePreviousRuntime).
	st.Set(keyServicesTouched, true)
	return nil
}

// dropUndo removes the copies an operation kept once it has been rolled back:
// nothing resumes it, and nothing is left to put back. On the way to success,
// recording the release removes them (record-state). They stay while it may be
// resumed, or needs a person.
//
// ponytail: an operation that ends failed or needing a person and is never
// resumed leaves its copies, owner-only; sweep the directory if that matters.
func (d *Deps) dropUndo(opts Options, rec domain.OperationRecord) {
	if rec.Status == domain.StatusCompensated {
		d.removeUndo(opts.undo)
	}
}

// removeUndo removes an operation's copies. Failing to is a warning: nothing
// needs them any more.
func (d *Deps) removeUndo(opID string) {
	if opID == "" {
		return
	}
	if err := os.RemoveAll(d.undoDir(opID)); err != nil {
		d.warnf("could not remove the copies under %s, which are no longer needed: %v", d.undoDir(opID), err)
	}
}

// replacedNote names the copies an operation kept, for its summary.
func replacedNote(flags map[string]string) string {
	var notes []string
	for _, key := range slices.Sorted(maps.Keys(flags)) {
		if target, ok := strings.CutPrefix(key, replacedFlag); ok {
			// The last " mode ": a path may hold the text too.
			kept := flags[key]
			if i := strings.LastIndex(kept, " mode "); i >= 0 {
				kept = kept[:i]
			}
			notes = append(notes, fmt.Sprintf("the file that was at %s is kept at %s", target, kept))
		}
	}
	if len(notes) == 0 {
		return ""
	}
	return "; " + strings.Join(notes, "; ")
}

// carryReplaced keeps the copies an interrupted run recorded. A resume is a
// new operation, and its render finds those files already replaced, so
// without them its summary would not say where the old files are.
func carryReplaced(flags map[string]string, prior *domain.OperationRecord) map[string]string {
	if prior == nil {
		return flags
	}
	for key, value := range prior.Flags {
		if strings.HasPrefix(key, replacedFlag) {
			if flags == nil {
				// applyFlags has none to give for a plain apply.
				flags = map[string]string{}
			}
			flags[key] = value
		}
	}
	return flags
}
