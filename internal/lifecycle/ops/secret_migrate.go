package ops

import (
	"context"
	"crypto/subtle"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// SecretMigrateOptions is `secret recipients migrate` (RFC 0077 §5.5).
type SecretMigrateOptions struct {
	Options

	// To is the suite the state moves to, by --suite's name: only hybrid,
	// since nothing lowers a floor (log, PR 2a).
	To string

	// Recovery and Operator are the new set's keys besides the machine's,
	// which the migration mints. Nothing is carried from the old set.
	Recovery []string
	Operator []string

	// RecoveryAnswers answer the challenges --dry-run prints, in the order
	// of Recovery.
	RecoveryAnswers []string

	// Finish removes the old identity and state a committed migration kept,
	// once a backup taken since it verifies (row 8; log, PR 2b).
	Finish bool
}

// SecretMigrateReport is what a migration did, or would do, and the --json
// shape. Keys are whole here, as JSON carries them.
type SecretMigrateReport struct {
	To string `json:"to"`

	// Machine is the new machine key. Empty in a plan, which mints nothing.
	Machine  string   `json:"machine_key,omitempty"`
	Recovery []string `json:"recovery_keys"`
	Operator []string `json:"operator_keys,omitempty"`

	// Dropped is the old set, every key of it classical (§5.5, step 2).
	Dropped []string `json:"dropped_keys"`

	// Secrets is how many values are re-encrypted. None is printed.
	Secrets int `json:"secrets"`

	// Challenges are encrypted to each recovery key, for --recovery-answer.
	// Only in a plan.
	Challenges []RecoveryChallenge `json:"challenges,omitempty"`

	// Rotate and Reset are the secrets whose old ciphertext stays readable by
	// the old keys (§5.8): generated ones `secret rotate` replaces, and ones
	// an operator set, which only the operator can change.
	Rotate []string `json:"rotate,omitempty"`
	Reset  []string `json:"reset,omitempty"`

	DryRun bool `json:"dry_run"`
}

// RecoveryChallenge is a challenge encrypted to one recovery key, as
// ASCII-armored age (log, PR 2a).
type RecoveryChallenge struct {
	RecoveryKey string `json:"recovery_key"`
	Challenge   string `json:"challenge"`
}

// The journal flags naming the set a migration moves to: public keys only, so
// a resume moves to the set this run named (log, PR 2a).
const (
	flagMigrateTo       = "to"
	flagMigrateRecovery = "recovery_keys"
	flagMigrateOperator = "operator_keys"

	// What the summary lists, by name, for a resume that finds the files
	// half moved and cannot read the state to list them again.
	flagMigrateSecrets = "secrets"
	flagMigrateRotate  = "rotate"
	flagMigrateReset   = "reset"
)

// The engine state keys the migration's steps share.
const (
	keyRecoveryProved = "migrate-recovery-proved"
)

const stepProveRecovery = "prove-recovery"

// migrationBackupReason is the reason the backup to the new set records.
const migrationBackupReason = "secret-migrate"

// migrationPlan is what the refusals found, read again under the lock.
type migrationPlan struct {
	inst    domain.Installation
	rel     domain.Release
	schema  domain.SecretSchema
	current []ports.Recipient
	keep    []ports.Recipient
	opts    SecretMigrateOptions

	// proved is when an interrupted run proved the recovery keys; zero
	// when it had not, and the answers are asked again.
	proved time.Time

	// prior is the run a resume finishes; nil for a fresh one.
	prior *domain.OperationRecord

	report SecretMigrateReport
}

// SecretMigrate moves the whole recipient set, machine identity included, to
// hybrid post-quantum age keys, and records the floor (RFC 0077 §5.5, RFC 0076
// §5.3). After it, nothing routine moves the state back.
func SecretMigrate(ctx context.Context, d *Deps, opts SecretMigrateOptions) (Result, error) {
	migrator, ok := d.Secrets.(ports.SecretSuiteMigrator)
	if !ok {
		return Result{}, domain.Usage("this build's secret store cannot move its keys to another suite")
	}
	if opts.Finish {
		return secretMigrateFinish(ctx, d, migrator, opts)
	}

	var (
		prior *domain.OperationRecord
		err   error
	)
	if opts.Resume {
		if prior, err = d.findResumable(ctx, domain.OpTypeSecretMigrate); err != nil {
			return Result{}, err
		}
	}
	// Refused before anything is journaled, and asked again under the lock.
	if _, err := d.planMigration(ctx, migrator, opts, prior); err != nil {
		return Result{}, err
	}
	if err := d.gateUnfinishedOperations(ctx, excludeID(prior)); err != nil {
		return Result{}, err
	}

	opID := d.newOpID()
	var (
		plan   migrationPlan
		result engine.Result
	)
	runErr := d.withResumeLock(ctx, opID, prior, domain.OpTypeSecretMigrate, opts.Options, func(ctx context.Context) error {
		var err error
		if opts.Resume {
			if prior, err = d.refreshResumable(ctx, domain.OpTypeSecretMigrate, prior); err != nil {
				return err
			}
		}
		if err := d.gateUnfinishedOperations(ctx, excludeID(prior)); err != nil {
			return err
		}
		// The secrets lock before the plan: a value written between the
		// two would be staged and missing from the summary's lists.
		var migration ports.SecretMigration
		if !opts.DryRun {
			m, unlock, err := migrator.BeginMigration(ctx)
			if err != nil {
				return err
			}
			defer unlock()
			migration = m
		}
		if plan, err = d.planMigration(ctx, migrator, opts, prior); err != nil {
			return err
		}
		op := engine.Operation{
			ID:          opID,
			Type:        domain.OpTypeSecretMigrate,
			Description: "move the secret state to hybrid keys",
			Steps:       migrationSteps(d, plan, migrator, migration),
			Flags: map[string]string{
				flagMigrateTo:       plan.opts.To,
				flagMigrateRecovery: strings.Join(plan.opts.Recovery, ","),
				flagMigrateOperator: strings.Join(plan.opts.Operator, ","),
				flagMigrateSecrets:  strconv.Itoa(plan.report.Secrets),
				flagMigrateRotate:   strings.Join(plan.report.Rotate, ","),
				flagMigrateReset:    strings.Join(plan.report.Reset, ","),
			},
		}
		result, err = d.Engine.Run(ctx, op, d.engineOptions(opts.Options, plan.inst.ID, prior))
		return err
	})
	if result.Record.ID == "" {
		// Refused under the lock before a step ran.
		return Result{}, runErr
	}

	report := plan.report
	out := Result{Record: result.Record, Data: report}
	if opts.DryRun {
		out.Summary = migrationPlanSummary(report)
		return out, runErr
	}
	report.Challenges = nil

	d.notifyFinished(ctx, result.Record.ID, domain.OpTypeSecretMigrate, result.Record, runErr)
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
		out.Data = report
		return out, runErr
	}
	if key, err := d.Secrets.IdentityPublicKey(ctx); err == nil {
		report.Machine = key
	}
	out.Data = report
	out.Summary = migrationSummary(report)
	for _, s := range result.Record.Steps {
		if (s.ID == "create-backup" || s.ID == "verify-backup" || s.ID == "push-backup") && s.Status == domain.StepFailed {
			out.Summary += "\nThe backup to the new keys failed at " + s.ID + "; take one with `morzer backup`: " +
				"until one is verified, an old backup is the newest that restores this installation."
			break
		}
	}
	return out, nil
}

// planMigration refuses what the migration cannot do before anything is
// journaled (log, PR 2a), and works out the plan. On a resume the keys come
// from the interrupted run's journal, never the command.
func (d *Deps) planMigration(ctx context.Context, migrator ports.SecretSuiteMigrator, opts SecretMigrateOptions,
	prior *domain.OperationRecord) (migrationPlan, error) {
	if prior != nil {
		opts.To = prior.Flags[flagMigrateTo]
		opts.Recovery = splitKeys(prior.Flags[flagMigrateRecovery])
		opts.Operator = splitKeys(prior.Flags[flagMigrateOperator])
	}
	plan := migrationPlan{opts: opts, prior: prior}
	if opts.To != SuiteFlag(agecrypt.SuiteHybrid) {
		return plan, domain.Usage("--to takes hybrid, not %q", opts.To).
			WithHint("a migration only raises the floor; nothing moves the secret state back to X25519 keys")
	}

	var err error
	if plan.inst, err = d.loadInstallation(ctx); err != nil {
		return plan, err
	}
	if plan.current, err = d.Secrets.Recipients(ctx); err != nil {
		return plan, err
	}
	pending, err := migrator.MigrationPending()
	if err != nil {
		return plan, err
	}
	if prior == nil {
		if plan.inst.Crypto.SecretsMode() == domain.CryptoHybrid || allOfSuite(plan.current, agecrypt.SuiteHybrid) {
			return plan, domain.Usage("the secret state is already on hybrid keys").
				WithHint("`morzer secret recipients list` shows them")
		}
		if pending {
			return plan, domain.Usage("a migration of the secret state did not finish").
				WithHint("run `morzer secret recipients migrate --resume` to finish it")
		}
	}

	if !plan.inst.Backup.HasTargets() {
		return plan, domain.Usage("this installation has no backup target, and a migration ends in a backup to the new keys").
			WithHint("add one with `morzer backup target add file:///mnt/backups`; a local directory is enough")
	}
	if d.Backup == nil {
		return plan, domain.Usage("no backup engine is configured, and a migration ends in a backup to the new keys")
	}
	record, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return plan, err
	}
	if record.IsZero() {
		return plan, domain.Usage("no release is installed, and a migration ends in a backup, which needs one").
			WithHint("install one with `morzer update <bundle>`, then migrate")
	}
	if plan.rel, err = d.resolveCurrentRelease(ctx, record); err != nil {
		return plan, err
	}
	if plan.schema, err = release.LoadSecretSchema(plan.rel); err != nil {
		return plan, err
	}

	if plan.keep, err = migrationKeys(opts); err != nil {
		return plan, err
	}
	if err := CheckSOPSForSuite(ctx, d, agecrypt.SuiteHybrid); err != nil {
		return plan, err
	}
	if err := d.recoveryProof(ctx, migrator, &plan, prior); err != nil {
		return plan, err
	}
	return plan, d.migrationReport(ctx, &plan, pending)
}

// pastStaging reports a resume whose run got past staging: its commit wrote
// the intent, or committed and settled. Staging again would then stage over a
// state half moved or already new.
func pastStaging(ctx context.Context, d *Deps, migrator ports.SecretSuiteMigrator) (bool, error) {
	pending, err := migrator.MigrationPending()
	if err != nil || pending {
		return pending, err
	}
	inst, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return false, err
	}
	return inst.Crypto.SecretsMode() == domain.CryptoHybrid, nil
}

// migrationKeys checks the new set besides the machine key (§5.5, step 2): at
// least one recovery key, every key hybrid, none given twice.
func migrationKeys(opts SecretMigrateOptions) ([]ports.Recipient, error) {
	if len(opts.Recovery) == 0 {
		return nil, domain.Usage("a migration needs at least one --recovery key").
			WithHint("make one on the offline host with `morzer secret recipients generate-recovery-key --suite hybrid <path>`")
	}
	seen := map[string]bool{}
	var keep []ports.Recipient
	add := func(flag string, kind ports.RecipientKind, keys []string) error {
		for _, key := range keys {
			key = strings.TrimSpace(key)
			_, suite, err := agecrypt.ParseRecipient(key)
			if err != nil {
				return domain.Usage("--%s is not an age public key: %s", flag, domain.AsError(err).Message)
			}
			if suite != agecrypt.SuiteHybrid {
				return domain.Usage("--%s %s is an X25519 key, and the migration moves every key to hybrid",
					flag, domain.DisplayKey(key)).
					WithHint("make a hybrid one with `morzer secret recipients generate-recovery-key --suite hybrid <path>`")
			}
			if seen[key] {
				return domain.Usage("the key %s is given twice", domain.DisplayKey(key))
			}
			seen[key] = true
			keep = append(keep, ports.Recipient{PublicKey: key, Kind: kind})
		}
		return nil
	}
	if err := add("recovery", ports.RecipientRecovery, opts.Recovery); err != nil {
		return nil, err
	}
	if err := add("operator", ports.RecipientOperator, opts.Operator); err != nil {
		return nil, err
	}
	return keep, nil
}

// recoveryProof prints the challenges in a plan and checks the answers in a
// run (§5.5, step 3). A resume whose run proved the keys asks nothing again.
func (d *Deps) recoveryProof(ctx context.Context, migrator ports.SecretSuiteMigrator, plan *migrationPlan,
	prior *domain.OperationRecord) error {
	if prior != nil {
		for _, s := range prior.Steps {
			// A step journals no time of its own: the run it
			// resumes started seconds before it proved the keys.
			if s.ID == stepProveRecovery && s.Status == domain.StepSucceeded {
				plan.proved = prior.StartedAt.Time
				return nil
			}
		}
	}
	opts := plan.opts
	if !opts.DryRun && len(opts.RecoveryAnswers) != len(opts.Recovery) {
		return domain.Usage("%d --recovery keys and %d --recovery-answer values: each key needs its answer, in the same order",
			len(opts.Recovery), len(opts.RecoveryAnswers)).
			WithHint("run with --dry-run to print the challenges, then decrypt each on the host that holds its key " +
				"with `age -d -i <recovery key file>`")
	}
	for i, key := range opts.Recovery {
		want, err := migrator.RecoveryChallenge(ctx, plan.inst.ID, key)
		if err != nil {
			return err
		}
		if opts.DryRun {
			challenge, err := agecrypt.EncryptArmored([]byte(want+"\n"), key)
			if err != nil {
				return err
			}
			plan.report.Challenges = append(plan.report.Challenges, RecoveryChallenge{RecoveryKey: key, Challenge: challenge})
			continue
		}
		if subtle.ConstantTimeCompare([]byte(normalAnswer(opts.RecoveryAnswers[i])), []byte(normalAnswer(want))) != 1 {
			return domain.Usage("the answer for recovery key %d, %s, does not match its challenge", i+1, domain.DisplayKey(key)).
				WithHint("answers follow the order of --recovery; run with --dry-run to print the challenges again")
		}
	}
	return nil
}

// normalAnswer is an answer as compared: case, spaces and hyphens are how it
// was copied, not what it says.
func normalAnswer(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, strings.ToLower(s))
}

// migrationReport fills what the plan prints: the old set, and the secrets
// whose old ciphertext stays readable by it (§5.8).
func (d *Deps) migrationReport(ctx context.Context, plan *migrationPlan, pending bool) error {
	r := &plan.report
	r.To, r.DryRun = plan.opts.To, plan.opts.DryRun
	r.Recovery, r.Operator = plan.opts.Recovery, plan.opts.Operator
	r.Dropped = []string{}
	for _, k := range plan.current {
		r.Dropped = append(r.Dropped, k.PublicKey)
	}
	// Half moved, the identity may be the new one and the state the old:
	// the run this resumes listed them, and its commit puts them right.
	if pending && plan.prior != nil {
		r.Secrets, _ = strconv.Atoi(plan.prior.Flags[flagMigrateSecrets])
		r.Rotate = splitKeys(plan.prior.Flags[flagMigrateRotate])
		r.Reset = splitKeys(plan.prior.Flags[flagMigrateReset])
		return nil
	}
	meta, err := d.Secrets.Metadata(ctx)
	if err != nil {
		return err
	}
	r.Secrets = len(meta)
	for _, m := range meta {
		if decl, ok := plan.schema.Declaration(m.Name); ok && decl.Generator.Auto() {
			r.Rotate = append(r.Rotate, m.Name)
		} else {
			r.Reset = append(r.Reset, m.Name)
		}
	}
	sort.Strings(r.Rotate)
	sort.Strings(r.Reset)
	return nil
}

// migrationSteps are §5.5's steps 1 to 8. migration is nil in a plan, which
// runs no step.
func migrationSteps(d *Deps, plan migrationPlan, migrator ports.SecretSuiteMigrator,
	migration ports.SecretMigration) []engine.Step {
	hybrid := string(agecrypt.SuiteHybrid)
	steps := []engine.Step{
		{
			ID:          "probe-sops",
			Description: "check that sops round-trips a hybrid key",
			Idempotent:  true,
			OnFailure:   engine.Abort,
			Timeout:     time.Minute,
			Execute: func(ctx context.Context, st *engine.State) error {
				return CheckSOPSForSuite(ctx, d, agecrypt.SuiteHybrid)
			},
		},
		{
			ID:          "validate-recipients",
			Description: "check the new keys",
			Idempotent:  true,
			OnFailure:   engine.Abort,
			Timeout:     time.Minute,
			PlanDetail: func(context.Context, *engine.State) (string, string) {
				return fmt.Sprintf("a new machine key, %d recovery and %d operator keys, all %s",
					len(plan.opts.Recovery), len(plan.opts.Operator), hybrid), ""
			},
			Execute: func(ctx context.Context, st *engine.State) error {
				_, err := migrationKeys(plan.opts)
				return err
			},
		},
		{
			ID:          stepProveRecovery,
			Description: "prove the recovery keys",
			// Restartable, not idempotent: the engine re-runs a
			// completed idempotent step on resume, and a resume
			// carries no answers. Its proof is the journal's.
			Restartable: true,
			OnFailure:   engine.Abort,
			Timeout:     time.Minute,
			PlanDetail: func(context.Context, *engine.State) (string, string) {
				return fmt.Sprintf("a challenge is encrypted to each of %d recovery keys; answer with --recovery-answer",
					len(plan.opts.Recovery)), ""
			},
			Execute: func(ctx context.Context, st *engine.State) error {
				// Asked again under the lock: planMigration checked
				// the answers before it.
				if err := d.recoveryProof(ctx, migrator, &plan, nil); err != nil {
					return err
				}
				st.Set(keyRecoveryProved, d.now())
				st.Detail("%d recovery keys", len(plan.opts.Recovery))
				return nil
			},
		},
		{
			ID:          "stage-secret-state",
			Description: "mint a hybrid machine key and re-encrypt the secret state to the new keys",
			// Run again on a resume, over the same staged identity: a
			// write may have landed since it ran, and the commit must
			// move the state as it is (log, PR 2a review).
			Idempotent: true,
			OnFailure:  engine.Compensate,
			Timeout:    5 * time.Minute,
			PlanDetail: func(context.Context, *engine.State) (string, string) {
				return fmt.Sprintf("%d values re-encrypted with a fresh data key to %d keys; none printed",
					plan.report.Secrets, len(plan.keep)+1), ""
			},
			Execute: func(ctx context.Context, st *engine.State) error {
				if past, err := pastStaging(ctx, d, migrator); err != nil || past {
					return err
				}
				machine, err := migration.Stage(ctx, hybrid, plan.keep)
				if err != nil {
					return err
				}
				st.Detail("machine key %s", domain.DisplayKey(machine))
				return nil
			},
			Compensate: func(ctx context.Context, st *engine.State) error {
				return migration.Discard(ctx)
			},
		},
		{
			ID:          "verify-secret-state",
			Description: "verify the staged secret state",
			Idempotent:  true,
			OnFailure:   engine.Compensate,
			Timeout:     5 * time.Minute,
			Execute: func(ctx context.Context, st *engine.State) error {
				if past, err := pastStaging(ctx, d, migrator); err != nil || past {
					return err
				}
				if err := d.PrepareRunDir(ctx); err != nil {
					return err
				}
				scratch := filepath.Join(d.Paths.RunDir, "secrets-migrate")
				if err := atomicfs.RemoveWithOverwrite(scratch); err != nil {
					return err
				}
				if err := atomicfs.MkdirExactNoFollow(scratch, 0o700); err != nil {
					return err
				}
				return migration.Verify(ctx, hybrid, plan.schema, scratch)
			},
		},
		{
			ID:          "commit-secret-state",
			Description: "move the new keys and secret state into place and record the floor",
			Idempotent:  true,
			// Not compensated, and no point of no return: an abort
			// undoes nothing, so a moved file stays moved, and the
			// record stays failed, which --resume finishes by the
			// intent record. A point of no return would hold it for a
			// person and refuse that resume (log, PR 2a review).
			OnFailure: engine.Abort,
			Timeout:   5 * time.Minute,
			PlanDetail: func(context.Context, *engine.State) (string, string) {
				return "keep the old identity and state beside the new ones as .previous; record crypto.secrets.mode: hybrid", ""
			},
			Execute: func(ctx context.Context, st *engine.State) error {
				pending, err := migrator.MigrationPending()
				if err != nil {
					return err
				}
				if inst, err := d.State.LoadInstallation(ctx); err != nil {
					return err
				} else if !pending && inst.Crypto.SecretsMode() == domain.CryptoHybrid {
					// The run this resumes committed and settled.
					return nil
				}
				if err := migration.Commit(ctx); err != nil {
					return err
				}
				inst, err := d.State.LoadInstallation(ctx)
				if err != nil {
					return err
				}
				if inst.Crypto.SecretsMode() != domain.CryptoHybrid {
					proved := plan.proved
					if at, err := engine.GetTyped[time.Time](st, keyRecoveryProved); err == nil {
						proved = at
					}
					if inst.Crypto == nil {
						inst.Crypto = &domain.Crypto{}
					}
					inst.Crypto.Secrets = &domain.CryptoSecrets{
						Mode: domain.CryptoHybrid, Since: domain.NewTime(d.now()), RecoveryProved: domain.NewTime(proved),
					}
					if err := d.saveInstallation(ctx, inst); err != nil {
						return err
					}
				}
				return migration.Settle(ctx)
			},
		},
	}
	// After commit (§5.5, step 8): a backup to the new set, and the row with
	// the new recipient. Each continues past a failure: past the commit the
	// engine would hold any failure for a person and refuse a resume, and
	// the migration has done its own work (log, PR 2a). The summary names a
	// backup that failed.
	done := backupStepsDone(plan.prior)
	for _, step := range backupSteps(d, plan.inst, plan.rel, BackupOptions{
		Reason: migrationBackupReason, Components: ports.AllComponents, Verify: true, Push: true,
	}) {
		step.OnFailure = engine.Continue
		// Taken again on a resume: the reference verify and push read
		// is not journaled. Not again once the run this resumes took
		// it whole.
		step.Idempotent = true
		if done {
			step = engine.Step{
				ID: step.ID, Description: step.Description, Idempotent: true, OnFailure: engine.Continue,
				Execute: func(_ context.Context, st *engine.State) error {
					st.Detail("taken by the run this resumes")
					return nil
				},
			}
		}
		steps = append(steps, step)
	}
	return append(steps, engine.Step{
		ID:          "publish-fleet-row",
		Description: "publish the fleet row with the new machine key",
		Idempotent:  true,
		// A row that did not leave fails nothing, as `fleet publish`
		// does not: the fleet timer publishes it again.
		OnFailure: engine.Continue,
		Timeout:   5 * time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			_, err := FleetPublish(ctx, d, FleetPublishOptions{afterOperation: true})
			return err
		},
	})
}

// migrationPlanSummary is the plan's human text: the challenges, armored, and
// what the migration does not undo (§5.8).
func migrationPlanSummary(r SecretMigrateReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "would move the secret state to hybrid keys: a new machine key, %d recovery and %d operator keys; "+
		"%d keys dropped; %d values re-encrypted, none printed\n", len(r.Recovery), len(r.Operator), len(r.Dropped), r.Secrets)
	if len(r.Challenges) > 0 {
		b.WriteString("\nDecrypt each challenge on the host that holds its recovery key, with\n" +
			"`age -d -i <recovery key file>`, and pass the answers to --recovery-answer\n" +
			"in this order:\n")
		for _, c := range r.Challenges {
			fmt.Fprintf(&b, "\nrecovery key %s:\n%s", domain.DisplayKey(c.RecoveryKey), c.Challenge)
		}
	}
	b.WriteString(afterMigration(r))
	return strings.TrimRight(b.String(), "\n")
}

// migrationSummary is the human outcome.
func migrationSummary(r SecretMigrateReport) string {
	return strings.TrimRight(fmt.Sprintf("moved the secret state to hybrid keys: machine key %s, %d recovery and %d operator keys; "+
		"the old identity and state are kept beside the new ones as .previous\n", domain.DisplayKey(r.Machine),
		len(r.Recovery), len(r.Operator))+afterMigration(r), "\n")
}

// afterMigration is what the switch does not undo (§5.8).
func afterMigration(r SecretMigrateReport) string {
	var b strings.Builder
	b.WriteString("\nA copy of the old secret state, an old backup or an old export stays readable by the old keys.\n")
	if len(r.Rotate) > 0 {
		fmt.Fprintf(&b, "Generated, so `morzer secret rotate` replaces them: %s\n", strings.Join(r.Rotate, ", "))
	}
	if len(r.Reset) > 0 {
		fmt.Fprintf(&b, "Set by hand, so change them where they are issued: %s\n", strings.Join(r.Reset, ", "))
	}
	return b.String()
}

func allOfSuite(keys []ports.Recipient, suite agecrypt.Suite) bool {
	if len(keys) == 0 {
		return false
	}
	for _, k := range keys {
		if _, got, err := agecrypt.ParseRecipient(k.PublicKey); err != nil || got != suite {
			return false
		}
	}
	return true
}

func splitKeys(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}
