package ops

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
)

// The journal flags that tie an abandonment to the rotation it ends: on the
// abandonment, the rotation; on the rotation, the abandonment.
const (
	flagAbandons    = "abandons"
	flagAbandonedBy = "abandoned_by"
)

// AbandonReport is what abandoning a stopped rotation did, or would do.
type AbandonReport struct {
	// Abandoned is the rotation the operation ended.
	Abandoned string `json:"abandoned_operation"`

	// Current and CurrentPQ are the keys installation state names
	// afterwards. Empty in a plan.
	Current   string `json:"current_key,omitempty"`
	CurrentPQ string `json:"current_pq_key,omitempty"`

	DryRun bool `json:"dry_run"`
}

// AbandonRotation ends a signing-key rotation that stopped before it finished,
// for one `--resume` cannot finish, as when a staged key it recorded is gone.
//
// It runs as a rotate-signing-key operation of its own, so it is the newest
// record of the type, which is what `--resume` and the guards on a fresh
// rotation and on `init --repair` read: once it succeeds, none of them sees a
// rotation waiting. Each new key that moved into place may have signed, so it
// stays current; for a key that never moved, the predecessor the rotation
// retired is current again, and the successor, which never signed, is dropped.
// A lost key is not recovered (RFC 0028 decision 7): a key on disk that the
// record does not name afterwards is `init --repair`'s, as any such key is.
func AbandonRotation(ctx context.Context, d *Deps, opts Options) (Result, error) {
	if opts.Resume {
		return Result{}, domain.Usage("--abandon ends a stopped rotation and --resume finishes it: pass one of them")
	}
	inst, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return Result{}, err
	}
	// Gated under the lock alone: an abandonment a killed process left
	// running holds back the gate until the lock proves it dead, and is
	// closed there before the gate is asked.
	stopped, _, err := d.stoppedRotation(ctx)
	if err != nil {
		return Result{}, err
	}

	opID := d.newOpID()
	var (
		result  engine.Result
		after   = inst
		inPlace bool
	)
	runErr := d.withLock(ctx, opID, domain.OpTypeRotateSigningKey, opts, func(ctx context.Context) error {
		fresh, newest, err := d.stoppedRotation(ctx)
		if err != nil {
			return err
		}
		if fresh.ID != stopped.ID {
			return domain.Usage("the stopped rotation changed while waiting for the deployment lock: "+
				"found %s, was abandoning %s", fresh.ID, stopped.ID).
				WithHint("run the command again to abandon %s", fresh.ID)
		}
		stopped = fresh
		// Under the lock, so its process is gone: left running, it would
		// hold back this retry and every later operation.
		if newest.ID != stopped.ID && !opts.DryRun && newest.Status == domain.StatusRunning {
			if err := d.State.AppendOperation(ctx, closeAbandoned(*newest, opID, d.now())); err != nil {
				return err
			}
		}
		if err := d.gateUnfinished(ctx, stopped.ID); err != nil {
			return err
		}
		op := engine.Operation{
			ID:          opID,
			Type:        domain.OpTypeRotateSigningKey,
			Description: "abandon the rotation " + stopped.ID,
			Steps:       []engine.Step{abandonStep(d, *stopped)},
			Flags:       map[string]string{flagAbandons: stopped.ID},
		}
		result, err = d.Engine.Run(ctx, op, d.engineOptions(opts, inst.ID, nil))
		if opts.DryRun {
			return err
		}
		// Read under the lock, so a rotation queued behind this one cannot
		// change what the report and the statement describe.
		if read, lerr := d.State.LoadInstallation(ctx); lerr == nil {
			after, inPlace = read, d.keysInPlace(ctx, read.Signing)
		}
		return err
	})
	if result.Record.ID == "" {
		return Result{}, runErr
	}

	report := AbandonReport{Abandoned: stopped.ID, DryRun: opts.DryRun}
	out := Result{Record: result.Record, Data: report}
	if opts.DryRun {
		out.Summary = "would abandon the rotation " + stopped.ID
		return out, runErr
	}
	d.notifyFinished(ctx, result.Record.ID, domain.OpTypeRotateSigningKey, result.Record, runErr)

	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		current = domain.ReleaseRecord{}
	}
	emitAttestation(ctx, d, result.Record,
		attestationInputs(after, domain.Release{}, current, domain.Version{}, nil))
	if runErr != nil {
		return out, runErr
	}

	report.Current, report.CurrentPQ = after.Signing.PublicKey, after.Signing.PQKey
	out.Data = report
	out.Summary = "abandoned the rotation " + stopped.ID + "; installation state names the keys in place"
	if !inPlace {
		out.Summary = "abandoned the rotation " + stopped.ID +
			"; a signing key on disk is not the one installation state names, so run `morzer init --repair`"
	}
	return out, nil
}

// stoppedRotation is the rotation --abandon ends: the one --resume would find,
// or the one an abandonment that did not finish names. newest is the record
// --resume would find, that abandonment when there is one.
func (d *Deps) stoppedRotation(ctx context.Context) (rotation, newest *domain.OperationRecord, err error) {
	rec, err := d.latestResumable(ctx, domain.OpTypeRotateSigningKey)
	if err != nil {
		return nil, nil, err
	}
	if rec == nil {
		return nil, nil, domain.Usage("no stopped rotation to abandon")
	}
	id := rec.Flags[flagAbandons]
	if id == "" {
		return rec, rec, nil
	}
	recs, err := d.State.Operations(ctx, ports.Filter{ID: id})
	if err != nil {
		return nil, nil, err
	}
	if len(recs) == 0 {
		return nil, nil, domain.InstallationError(nil, "the rotation %s, which %s abandons, is not in the journal", id, rec.ID)
	}
	return &recs[0], rec, nil
}

// closeAbandoned is rec ended by the abandonment by: marked with it, and
// failed if a killed process left it running, which would hold back every
// later operation.
func closeAbandoned(rec domain.OperationRecord, by string, now time.Time) domain.OperationRecord {
	rec.Flags = maps.Clone(rec.Flags)
	if rec.Flags == nil {
		rec.Flags = map[string]string{}
	}
	rec.Flags[flagAbandonedBy] = by
	if rec.Status == domain.StatusRunning {
		rec.Status, rec.FinishedAt = domain.StatusFailed, domain.NewTime(now)
	}
	return rec
}

// abandonStep puts the record back to the keys in place, discards the staged
// keys and closes the stopped record. Each part is safe to run again, so an
// abandonment that fails is finished by abandoning again.
func abandonStep(d *Deps, stopped domain.OperationRecord) engine.Step {
	return engine.Step{
		ID:          "abandon-rotation",
		Description: "name the keys in place and discard the staged ones",
		Idempotent:  true,
		OnFailure:   engine.Abort,
		Timeout:     time.Minute,
		PlanDetail: func(ctx context.Context, st *engine.State) (string, string) {
			return "end the rotation " + stopped.ID + ", keeping each new key that moved into place", ""
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			// Journaled like the rotation: a record changed with no
			// operation naming it is one nobody can account for.
			if err := st.JournalErr(); err != nil {
				return domain.InstallationError(err, "the operation journal did not take the abandonment, so nothing is changed")
			}
			inst, err := d.State.LoadInstallation(ctx)
			if err != nil {
				return err
			}
			signing, err := d.abandonedSigning(ctx, inst.Signing, stopped)
			if err != nil {
				return err
			}
			if !signingEqual(signing, inst.Signing) {
				inst.Signing = signing
				if err := d.saveInstallation(ctx, inst); err != nil {
					return err
				}
			}
			if err := d.discardStagedKeys(ctx); err != nil {
				return err
			}
			return d.State.AppendOperation(ctx, closeAbandoned(stopped, st.OpID, d.now()))
		},
	}
}

// abandonedSigning is the signing record once the stopped rotation is
// abandoned, for each key the rotation planned to move: a successor that moved
// into place (on disk now, or its move journaled as done) stays; otherwise the
// predecessor the rotation retired is current again and out of previous_keys.
func (d *Deps) abandonedSigning(ctx context.Context, cur domain.Signing, stopped domain.OperationRecord) (domain.Signing, error) {
	out := cur
	out.PreviousKeys = slices.Clone(cur.PreviousKeys)

	if old := stopped.Flags[flagRetiringKey]; old != "" && cur.PublicKey != old {
		var live string
		key, err := d.Signer.PublicKey(ctx)
		switch {
		case err == nil:
			live = key.Line
		case !errors.Is(err, domain.ErrNoSigningKey):
			return out, err
		}
		if live != cur.PublicKey && !stepSucceeded(stopped, "activate-signing-key") {
			out.PublicKey = old
			out.PreviousKeys = unretire(out.PreviousKeys, old)
		}
	}

	// A rotation that planned no ML-DSA move, as an older manager's or a
	// minisign-only build's, left that key alone.
	if !journalledStep(stopped, stepActivatePQKey) {
		return out, nil
	}
	oldPQ := stopped.Flags[flagRetiringPQKey]
	if cur.PQKey == oldPQ {
		return out, nil
	}
	var live string
	if d.SuiteSigner != nil {
		keys, err := d.SuiteSigner.PublicKeys(ctx)
		switch {
		case err == nil:
			live = keys[0].String()
		case !errors.Is(err, domain.ErrNoSigningKey):
			return out, err
		}
	}
	if live != cur.PQKey && !stepSucceeded(stopped, stepActivatePQKey) {
		// Empty on a machine the rotation was giving its first ML-DSA key.
		out.PQKey = oldPQ
		if oldPQ != "" {
			out.PreviousKeys = unretire(out.PreviousKeys, oldPQ)
		}
	}
	return out, nil
}

// unretire removes the entry a rotation added for key, which never stopped
// signing after all.
func unretire(keys []domain.RetiredKey, key string) []domain.RetiredKey {
	i := slices.IndexFunc(keys, func(k domain.RetiredKey) bool {
		return k.Key == key && k.Reason == domain.RetiredByRotation
	})
	if i < 0 {
		return keys
	}
	return slices.Delete(keys, i, i+1)
}

func signingEqual(a, b domain.Signing) bool {
	return a.PublicKey == b.PublicKey && a.PQKey == b.PQKey && slices.Equal(a.PreviousKeys, b.PreviousKeys)
}

// discardStagedKeys removes the keys a rotation staged, of either suite.
func (d *Deps) discardStagedKeys(ctx context.Context) error {
	var err error
	if r, ok := d.Signer.(ports.SigningKeyRotator); ok {
		err = r.DiscardStagedKey(ctx)
	}
	if r, ok := d.SuiteSigner.(ports.SuiteKeyRotator); ok {
		err = errors.Join(err, r.DiscardStagedKey(ctx))
	}
	return err
}

// keysInPlace reports whether the keys on disk are the ones s names.
func (d *Deps) keysInPlace(ctx context.Context, s domain.Signing) bool {
	key, err := d.Signer.PublicKey(ctx)
	if err != nil || key.Line != s.PublicKey {
		return false
	}
	if d.SuiteSigner == nil {
		return true
	}
	// A key on disk with none recorded is as out of place as a wrong one.
	var live string
	keys, err := d.SuiteSigner.PublicKeys(ctx)
	switch {
	case err == nil:
		live = keys[0].String()
	case !errors.Is(err, domain.ErrNoSigningKey):
		return false
	}
	return live == s.PQKey
}
