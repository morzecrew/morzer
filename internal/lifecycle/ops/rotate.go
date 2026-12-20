package ops

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
)

// RotationReport is what a signing-key rotation did, or would do.
type RotationReport struct {
	// Retired is the key this machine stopped signing with, now the newest
	// entry of signing.previous_keys.
	Retired   string `json:"retired_key"`
	RetiredID string `json:"retired_key_id"`

	// Current is the key the machine signs with from now on. Empty in a
	// plan, which mints nothing.
	Current   string `json:"current_key,omitempty"`
	CurrentID string `json:"current_key_id,omitempty"`

	// RetiredPQ and CurrentPQ are the machine's ML-DSA-65 keys, which rotate
	// with it (RFC 0078 decision 18). RetiredPQ is empty on a machine that
	// had none, whose first is minted by this rotation (decision 45).
	RetiredPQ string `json:"retired_pq_key,omitempty"`
	CurrentPQ string `json:"current_pq_key,omitempty"`

	DryRun bool `json:"dry_run"`
}

// stepActivatePQKey is the step that moves the new ML-DSA key into place.
const stepActivatePQKey = "activate-pq-signing-key"

// keyRotatedFrom is the installation as it stood before record-signing-key
// changed it, so the step can put it back.
const keyRotatedFrom = "rotation-previous-installation"

// The journal flags naming the key a rotation retires.
const (
	flagRetiringKey   = "retiring_key"
	flagRetiringKeyID = "retiring_key_id"
	flagRetiringPQKey = "retiring_pq_key"
)

// RotateSigningKey replaces the machine's signing key (RFC 0028 P2).
//
// What it does is narrow, and what it does not do is the part to read before
// running it after a suspected compromise: the old key's public half moves to
// signing.previous_keys, so everything it signed still verifies -- as "signed
// by a predecessor", never as current (decision 10) -- and nothing it signed is
// repaired. A stolen key signs back-dated statements as easily as current ones,
// so the retirement time is history and not a check (decision 11).
func RotateSigningKey(ctx context.Context, d *Deps, opts Options) (Result, error) {
	inst, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return Result{}, err
	}
	rotator, ok := d.Signer.(ports.SigningKeyRotator)
	if !ok {
		return Result{}, domain.Usage("this build cannot rotate a signing key")
	}
	// Nil in a build that signs with minisign alone, which rotates only it.
	pqRotator, _ := d.SuiteSigner.(ports.SuiteKeyRotator)

	var prior *domain.OperationRecord
	if opts.Resume {
		if prior, err = d.findResumable(ctx, domain.OpTypeRotateSigningKey); err != nil {
			return Result{}, err
		}
		if id := prior.Flags[flagAbandons]; id != "" {
			return Result{}, domain.Usage("%s, which abandons the rotation %s, stopped before it finished", prior.ID, id).
				WithHint("run `morzer installation rotate-signing-key --abandon` to finish abandoning it")
		}
	}
	// A rotation killed part-way is finished with --resume, never run
	// over: a fresh one would leave the old record unfinished, blocking
	// every later operation with nothing left to resume. Asked before the
	// keys, which a stopped rotation leaves disagreeing with the record.
	if err := d.gateUnfinished(ctx, excludeID(prior)); err != nil {
		return Result{}, err
	}
	if err := d.refuseOverStoppedRotation(ctx, opts); err != nil {
		return Result{}, err
	}
	// Refused before anything is journaled, and asked again under the lock.
	if _, err := d.keyToRetire(ctx, prior); err != nil {
		return Result{}, err
	}
	if _, err := d.pqKeyToRetire(ctx, prior); err != nil {
		return Result{}, err
	}

	opID := d.newOpID()
	var (
		old         ports.PublicSigningKey
		oldPQ       string
		successor   ports.PublicSigningKey
		successorPQ domain.PublicKey
		result      engine.Result
	)
	runErr := d.withResumeLock(ctx, opID, prior, domain.OpTypeRotateSigningKey, opts, func(ctx context.Context) error {
		var err error
		if opts.Resume {
			if prior, err = d.refreshResumable(ctx, domain.OpTypeRotateSigningKey, prior); err != nil {
				return err
			}
		}
		if err := d.gateUnfinished(ctx, excludeID(prior)); err != nil {
			return err
		}
		if err := d.refuseOverStoppedRotation(ctx, opts); err != nil {
			return err
		}
		// A rotation an older manager stopped journaled no ML-DSA step,
		// and the engine resumes only the step list it journaled: it is
		// finished as that manager planned it, and the next rotation
		// gives the machine its ML-DSA key.
		pqRotator := pqRotator
		if prior != nil && !slices.ContainsFunc(prior.Steps, func(s domain.StepRecord) bool {
			return s.ID == stepActivatePQKey
		}) {
			pqRotator = nil
		}
		// Under the lock, so a rotation queued behind another retires the
		// key the other one minted rather than the one it read before
		// waiting -- which would be gone, and the steps would then find
		// nothing to do and report a rotation that did not happen.
		if old, err = d.keyToRetire(ctx, prior); err != nil {
			return err
		}
		if oldPQ, err = d.pqKeyToRetire(ctx, prior); err != nil {
			return err
		}
		// A plan that moves no ML-DSA key retires none: the one on disk
		// stays, and stays recorded.
		if pqRotator == nil {
			oldPQ = ""
		}
		// Public halves only. Journaled so a resume retires the key
		// this run named rather than whatever is on disk by then.
		flags := map[string]string{flagRetiringKey: old.Line, flagRetiringKeyID: old.KeyID}
		if oldPQ != "" {
			flags[flagRetiringPQKey] = oldPQ
		}
		op := engine.Operation{
			ID:          opID,
			Type:        domain.OpTypeRotateSigningKey,
			Description: "rotate the signing key " + old.KeyID,
			Steps:       rotationSteps(d, rotator, pqRotator, old, oldPQ, prior != nil),
			Flags:       flags,
		}
		result, err = d.Engine.Run(ctx, op, d.engineOptions(opts, inst.ID, prior))
		if err != nil || opts.DryRun {
			return err
		}
		// Read under the lock, so a rotation queued behind this one
		// cannot pair its key with this one's in the report.
		successor, _ = d.Signer.PublicKey(ctx)
		if pqRotator != nil {
			if keys, kerr := d.SuiteSigner.PublicKeys(ctx); kerr == nil {
				successorPQ = keys[0]
			}
		}
		return nil
	})
	if result.Record.ID == "" {
		// Refused under the lock before a step ran: nothing to announce
		// and nothing to attest.
		return Result{}, runErr
	}

	report := RotationReport{Retired: old.Line, RetiredID: old.KeyID, RetiredPQ: oldPQ, DryRun: opts.DryRun}
	out := Result{Record: result.Record, Data: report}
	if opts.DryRun {
		out.Summary = "would rotate the signing key " + old.KeyID
		return out, runErr
	}

	// The record's id rather than opID: a resume continues the record it
	// found, and the journal and the statement both carry that id.
	d.notifyFinished(ctx, result.Record.ID, domain.OpTypeRotateSigningKey, result.Record, runErr)

	// Read back rather than assumed, so a statement filed after a failed
	// rotation describes the installation as it stands. Signed by whatever
	// key is on disk now: the new one after a rotation, the old one after
	// a failure. Not countersigned by the old key -- a key retired for a
	// suspected compromise vouching for its successor proves nothing.
	after, err := d.State.LoadInstallation(ctx)
	if err != nil {
		after = inst
	}
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		current = domain.ReleaseRecord{}
	}
	emitAttestation(ctx, d, result.Record,
		attestationInputs(after, domain.Release{}, current, domain.Version{}, nil))

	if runErr != nil {
		return out, runErr
	}
	report.Current, report.CurrentID = successor.Line, successor.KeyID
	out.Summary = "rotated the signing key: " + old.KeyID + " is retired, " +
		report.CurrentID + " signs from now on"
	if successorPQ.Suite != "" {
		report.CurrentPQ = successorPQ.String()
		out.Summary += ", with " + string(successorPQ.Suite) + " key " + successorPQ.ID() + " beside it"
	}
	out.Data = report
	return out, nil
}

// refuseOverStoppedRotation refuses a fresh rotation while one that stopped is
// waiting for --resume. gateUnfinished does not hold back a failed or
// interrupted record, and run over, the new rotation would take the stopped
// one's staged keys for its own and record them as both current and retired.
func (d *Deps) refuseOverStoppedRotation(ctx context.Context, opts Options) error {
	if opts.Resume {
		return nil
	}
	stopped, err := d.latestResumable(ctx, domain.OpTypeRotateSigningKey)
	if err != nil {
		return err
	}
	if stopped != nil {
		return domain.Preflight(errUnfinishedOperation, "rotation %s stopped before it finished", stopped.ID).
			WithHint("run `morzer installation rotate-signing-key --resume` to finish it, or " +
				"`morzer installation rotate-signing-key --abandon` to end it with the keys in place")
	}
	return nil
}

// pqKeyToRetire is the ML-DSA key a rotation retires: the one the interrupted
// run journaled, on a resume; else the one on disk, which the record must name
// if it names one, as keyToRetire holds the minisign key; else the one the
// record names, whose file is gone. Empty on a machine that has none, which
// the rotation gives its first (RFC 0078 decision 45).
func (d *Deps) pqKeyToRetire(ctx context.Context, prior *domain.OperationRecord) (string, error) {
	if prior != nil {
		return prior.Flags[flagRetiringPQKey], nil
	}
	inst, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return "", err
	}
	if d.SuiteSigner == nil {
		return inst.Signing.PQKey, nil
	}
	keys, err := d.SuiteSigner.PublicKeys(ctx)
	switch {
	case errors.Is(err, domain.ErrNoSigningKey):
		return inst.Signing.PQKey, nil
	case err != nil:
		return "", err
	}
	if onDisk := keys[0].String(); inst.Signing.PQKey == "" || inst.Signing.PQKey == onDisk {
		return onDisk, nil
	}
	return "", domain.SecretsError(nil,
		"the %s signing key on disk is not the one installation state records, so it is not clear which key to retire",
		keys[0].Suite).
		WithHint("run `morzer init --repair` to record the key on disk, then rotate")
}

// keyToRetire is the key a rotation retires, or why there is none to.
//
// On a resume it is the key the interrupted run journaled, not the one on disk
// now: a run killed after its move left the new key there, and retiring that
// would be a second rotation. Otherwise it is the key on disk, which state must
// either record or not record at all. A key state has never recorded -- a
// machine migrated to schema 6 that minted one before anything recorded it
// (RFC 0028 §5.6) -- is absence of a record, and is retired like a recorded
// one. A key state records differently is disagreement (§5.4), and retiring it
// would put a stranger in previous_keys and drop the key state knows.
func (d *Deps) keyToRetire(ctx context.Context, prior *domain.OperationRecord) (ports.PublicSigningKey, error) {
	if prior != nil && prior.Flags[flagRetiringKey] != "" {
		return ports.PublicSigningKey{Line: prior.Flags[flagRetiringKey], KeyID: prior.Flags[flagRetiringKeyID]}, nil
	}
	key, err := d.Signer.PublicKey(ctx)
	if errors.Is(err, domain.ErrNoSigningKey) {
		return key, domain.Usage("this machine has never minted a signing key, so there is nothing to rotate").
			WithHint("one is minted the first time the machine signs something, or by `morzer init`")
	}
	if err != nil {
		return key, err
	}
	inst, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return key, err
	}
	if inst.Signing.HasKey() && inst.Signing.PublicKey != key.Line {
		return key, domain.SecretsError(nil,
			"the signing key on disk is not the one installation state records, so it is not clear which key to retire").
			WithHint("if a rotation was interrupted, `morzer installation rotate-signing-key --resume` " +
				"finishes it; otherwise run `morzer init --repair` to record the key on disk, then rotate")
	}
	return key, nil
}

// rotationSteps stage the new key, record the old one as retired, and only then
// move the new one into place.
//
// The order is what makes a crash survivable. Moving the key first and
// recording it second leaves a machine whose old public key is in neither the
// key file nor state, and `init --repair` -- the remedy `doctor` names for a key
// file state does not record -- would then record the new key with no
// predecessor, so everything the old key signed reads as an unknown signer.
// This way round the old public key is recorded before its private key is gone,
// and `--resume` finishes the move.
//
// The ML-DSA key is staged and recorded beside the minisign key, so one
// rotation has one undo (RFC 0078 decision 18), and moves into place after it.
// pqRotator is nil in a build that signs with minisign alone; oldPQ is empty on
// a machine that had none.
//
// A resume's move aborts rather than compensates: the record it would put back
// may be one the interrupted run wrote, which this run has no copy of, and a
// rotation ended compensated is one nothing can resume.
func rotationSteps(d *Deps, rotator ports.SigningKeyRotator, pqRotator ports.SuiteKeyRotator,
	old ports.PublicSigningKey, oldPQ string, resume bool,
) []engine.Step {
	activateOnFailure := engine.Compensate
	if resume {
		activateOnFailure = engine.Abort
	}
	steps := []engine.Step{
		{
			ID:          "stage-signing-key",
			Description: "mint the new signing key",
			Idempotent:  true,
			// Abort: a failure here has changed nothing in state, and
			// on a resume the keys staged are the ones the record names.
			// The run stays resumable, and a later step's failure still
			// discards what was staged, once the record step has put the
			// old record back.
			OnFailure: engine.Abort,
			Timeout:   time.Minute,
			// Done when the key on disk is no longer the one this
			// rotation set out to retire: a resumed run whose key was
			// already moved into place must not mint a second one.
			//
			// Or when the record names a successor: the interrupted run
			// staged and recorded the keys and did not move them. Staged
			// again, they would only be read back, and a failure reading
			// them would discard keys the record names.
			//
			// The activation steps confirm the key they leave in place
			// is the one the record names, so neither inference is
			// taken on trust.
			Check: func(ctx context.Context, st *engine.State) (bool, error) {
				key, err := d.Signer.PublicKey(ctx)
				switch {
				case errors.Is(err, domain.ErrNoSigningKey):
					// The old key's file is gone: the record says
					// whether the keys to move are staged.
				case err != nil:
					return false, err
				case key.Line != old.Line:
					return true, nil
				}
				inst, err := d.State.LoadInstallation(ctx)
				if err != nil {
					return false, err
				}
				return inst.Signing.PublicKey != "" && inst.Signing.PublicKey != old.Line, nil
			},
			Execute: func(ctx context.Context, st *engine.State) error {
				if err := journalHolds(st); err != nil {
					return err
				}
				key, err := rotator.StageKey(ctx)
				if err != nil {
					return err
				}
				st.Set(engine.KeySigningKey, key.Line)
				if pqRotator == nil {
					st.Detail("key %s", key.KeyID)
					return nil
				}
				pq, err := pqRotator.StageKey(ctx)
				if err != nil {
					return err
				}
				st.Set(engine.KeyPQSigningKey, pq.String())
				st.Detail("key %s, and %s key %s", key.KeyID, pq.Suite, pq.ID())
				return nil
			},
			Compensate: func(ctx context.Context, st *engine.State) error {
				// Kept while the record names them, as it does when the
				// record step could not put the old one back: discarded,
				// they would leave it naming keys nobody holds.
				inst, err := d.State.LoadInstallation(ctx)
				if err != nil {
					return err
				}
				if staged := engine.MustGet[string](st, engine.KeySigningKey); staged != "" && inst.Signing.PublicKey == staged {
					return domain.SecretsError(nil, "the staged signing keys are kept, as installation state names them")
				}
				err = rotator.DiscardStagedKey(ctx)
				if pqRotator != nil {
					err = errors.Join(err, pqRotator.DiscardStagedKey(ctx))
				}
				return err
			},
		},
		{
			ID:          "record-signing-key",
			Description: "retire the old key in installation state",
			Idempotent:  true,
			OnFailure:   engine.Compensate,
			Timeout:     time.Minute,
			PlanDetail: func(ctx context.Context, st *engine.State) (string, string) {
				if key, err := domain.ParsePublicKey(oldPQ); err == nil {
					return "retire " + old.KeyID + " and " + string(key.Suite) + " key " + key.ID() +
						"; they stay in previous_keys", ""
				}
				return "retire " + old.KeyID + "; it stays in previous_keys", ""
			},
			Execute: func(ctx context.Context, st *engine.State) error {
				next, err := engine.GetTyped[string](st, engine.KeySigningKey)
				if err != nil {
					// Nothing staged this run: the key was moved into
					// place by the run this one resumes.
					return nil
				}
				inst, err := d.State.LoadInstallation(ctx)
				if err != nil {
					return err
				}
				if inst.Signing.PublicKey == next {
					return nil
				}
				st.Set(keyRotatedFrom, inst)
				// The ML-DSA key a plan without its move leaves in place.
				kept := inst.Signing.PQKey
				// The key on disk, which is also the recorded one, or the
				// key a migrated machine minted before anything recorded
				// it (§5.6): either way the one this machine signed with.
				inst.Signing.PublicKey = old.Line
				inst.Signing.PQKey = oldPQ
				inst = inst.SucceedSigning(domain.NewTime(d.now()), domain.RetiredByRotation)
				inst.Signing.PublicKey = next
				inst.Signing.PQKey = engine.MustGet[string](st, engine.KeyPQSigningKey)
				if pqRotator == nil {
					inst.Signing.PQKey = kept
				}
				return d.saveInstallation(ctx, inst)
			},
			Compensate: func(ctx context.Context, st *engine.State) error {
				before, err := engine.GetTyped[domain.Installation](st, keyRotatedFrom)
				if err != nil {
					return nil
				}
				return d.saveInstallation(ctx, before)
			},
		},
		{
			ID:          "activate-signing-key",
			Description: "sign with the new key from now on",
			Idempotent:  true,
			OnFailure:   activateOnFailure,
			Timeout:     time.Minute,
			Execute: func(ctx context.Context, st *engine.State) error {
				return rotator.ActivateStagedKey(ctx)
			},
			// A staged file that is gone moves nothing and is no error,
			// which is right only when the record's key is in place.
			Verify: func(ctx context.Context, st *engine.State) error {
				inst, err := d.State.LoadInstallation(ctx)
				if err != nil {
					return err
				}
				key, err := d.Signer.PublicKey(ctx)
				if err != nil && !errors.Is(err, domain.ErrNoSigningKey) {
					return err
				}
				return activated(key.Line, inst.Signing.PublicKey, "minisign")
			},
		},
	}
	if pqRotator == nil {
		return steps
	}
	return append(steps, engine.Step{
		ID:          stepActivatePQKey,
		Description: "sign with the new ML-DSA key from now on",
		Idempotent:  true,
		// Abort, not Compensate: the minisign key has moved, and its
		// predecessor's private half is gone, so putting the old record
		// back would name a key the machine no longer holds. The run
		// ends failed with both new keys recorded, and `--resume`
		// finishes this move: the stage step finds the minisign key
		// moved and stages nothing.
		OnFailure: engine.Abort,
		Timeout:   time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			return pqRotator.ActivateStagedKey(ctx)
		},
		Verify: func(ctx context.Context, st *engine.State) error {
			inst, err := d.State.LoadInstallation(ctx)
			if err != nil {
				return err
			}
			var onDisk string
			keys, err := d.SuiteSigner.PublicKeys(ctx)
			switch {
			case err == nil:
				onDisk = keys[0].String()
			case !errors.Is(err, domain.ErrNoSigningKey):
				return err
			}
			return activated(onDisk, inst.Signing.PQKey, "ML-DSA")
		},
	})
}

// activated is nil when the key in place is the one installation state
// records, which a rotation's move has to leave there.
func activated(onDisk, recorded, kind string) error {
	if onDisk == recorded {
		return nil
	}
	return domain.SecretsError(nil,
		"the %s signing key in place is not the one this rotation recorded: the staged key it records is gone", kind).
		WithHint("the rotation cannot finish; `morzer installation rotate-signing-key --abandon` ends it " +
			"with the keys in place")
}

// journalHolds refuses a fresh rotation the journal has not taken whole: one
// whose move failed could not be found by --resume, and the engine takes a
// journal write that fails, or does not reach the disk, as a warning. A resume
// was found there.
func journalHolds(st *engine.State) error {
	if st.Resumed {
		return nil
	}
	if err := st.JournalErr(); err != nil {
		return domain.InstallationError(err,
			"the operation journal did not take this rotation, which --resume could then not finish")
	}
	return nil
}
