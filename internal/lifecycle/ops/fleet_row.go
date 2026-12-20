package ops

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/ports"
)

// Deriving the row (RFC 0026 decision 8: no new state).
//
// Every field below comes from a computation that already existed for another
// command. That is the decision, and it is worth saying why it is a decision
// rather than a nicety: a fleet view whose payload needed the manager to record
// something extra would be a second source of truth about installation state,
// and a second source of truth disagrees with the first exactly when it
// matters. If publishing ever needs a new file on disk, the payload has grown
// into a record and this design is the wrong one.
//
// Two departures, each ruled by the author with this in view: RFC 0057's sync
// block and facts, and RFC 0061's push record, which says what has left the
// machine because nothing `status` computes can (backupPushes).
//
// The other half of decision 8 is what §10.2 measured: `ls` answers without a
// Docker call. That is what lets a publisher report the case where the runtime
// itself is what is broken -- which is the case a fleet view exists for.

// fleetRow assembles this installation's row.
//
// Nothing here returns an error. Every failure is a field on the row saying so,
// because RFC 0026 decision 4 is that a row carries its problems: a publisher
// that refused to publish because the daemon was down would go silent exactly
// when the machine had something to say.
//
// planning suppresses every side effect, which here means exactly one: minting
// the signing key. See fleetSigningKey.
func (d *Deps) fleetRow(ctx context.Context, inst domain.Installation, planning bool) domain.FleetRow {
	in := domain.FleetRowInputs{
		Installation:   inst,
		ManagerVersion: d.ManagerVersion.String(),
		PublishedAt:    domain.NewTime(d.now()),
	}

	// The key that will actually sign, so the row names the key that signed
	// it rather than the one state remembers.
	if key := d.fleetSigningKey(ctx, inst, planning); key != "" {
		in.Installation.Signing.PublicKey = key
	}
	in.Installation.Signing.PQKey = d.pqKeyForDocument(ctx, inst, "publishing", planning)

	current, currentErr := d.State.CurrentRelease(ctx)
	if currentErr == nil && !current.IsZero() {
		in.Version = current.Version.String()
	}
	// What a document may give values for besides the installed release
	// (RFC 0058 §5.4). A record that cannot be read names none, as one that
	// is lost costs only a fetch.
	if candidate, err := d.State.UpdateCandidate(ctx); err == nil && candidate.IsStaged() {
		in.Staged = candidate.Version.String()
	}

	// The installed release, loaded once for the drift count and the
	// block's `expected`: a load digests the whole release directory.
	var rel domain.Release
	relErr := currentErr
	if relErr == nil && !current.IsZero() {
		rel, relErr = d.resolveCurrentReleaseCached(current)
	}

	// One read of the journal for the attention count and the last
	// operation: each read costs what the journal holds, which grows with
	// every operation but the facts runs a trim drops (#573, #719). In the order operations last ran,
	// since a resume keeps its first run's start time (#604).
	lock := d.deploymentLock(ctx) // before the journal, as needingAttention asks
	journal, journalErr := d.State.Operations(ctx, ports.Filter{LastRun: true})

	in.Health = d.fleetHealth(ctx, inst, current, currentErr, journal, journalErr, lock)
	in.Drift = d.fleetDrift(ctx, inst, current, currentErr, rel, relErr)
	in.LastOperation = fleetLastOperation(journal, journalErr)
	in.AgeRecipient = d.machineRecipient(ctx)
	// Named only when the facts it names are here to publish beside it.
	if _, _, ok := d.keptFacts(inst); ok {
		in.FactsDigest = inst.Sync.Facts.Digest
	}
	in.Backup = d.fleetBackup(ctx, inst, rel, relErr)

	return domain.NewFleetRow(in)
}

// fleetBackup is the row's backup block (RFC 0061 §5.1), from local state
// only: no target is listed, so a publish costs nothing per target. A read
// that fails leaves its field out and says why in Problem (decision 7).
//
// rel is the installed release, zero when none is; relErr is why it could not
// be read.
func (d *Deps) fleetBackup(ctx context.Context, inst domain.Installation, rel domain.Release, relErr error) *domain.FleetBackup {
	block := &domain.FleetBackup{Targets: len(inst.Backup.Targets), Attestations: &domain.FleetAttestations{
		Kept: keptCount(inst.Policy.RetainAttestations), KeptRemote: keptCount(inst.Policy.RetainAttestationsRemote),
	}}
	var problems []string

	if inst.Policy.SkipScheduledBackups {
		off := false
		block.Scheduled = &off
	}

	if relErr != nil {
		// Left out alone, `expected` would read as a product that
		// expects nothing.
		problems = append(problems, "cannot read the installed release, so whether it expects "+
			"off-machine backups is unknown")
	} else {
		block.Expected = rel.Manifest.ExpectsOffMachine(inst.RuntimeName())
	}

	if d.Backup == nil {
		// Never wired: no release resolves. Unread, so said, rather
		// than a row that reads as no backup taken.
		problems = append(problems, "cannot list backups: no backup engine is configured")
	} else if backups, err := d.Backup.List(ctx); err != nil {
		problems = append(problems, "cannot list backups: "+domain.AsError(err).Message)
	} else if len(backups) > 0 {
		at := backups[0].At
		block.LastAt = &at
	}

	if record, err := d.backupPushes(); err != nil {
		problems = append(problems, "cannot read the backup push record")
	} else if at, ok := record.PushedAt(configuredPushKeys(inst)); ok {
		block.PushedAt = &at
	}

	if d.Secrets != nil {
		if recipients, err := d.Secrets.Recipients(ctx); err != nil {
			problems = append(problems, "cannot read recipients: "+domain.AsError(err).Message)
		} else {
			has := slices.ContainsFunc(recipients, func(r ports.Recipient) bool {
				return r.Kind == ports.RecipientRecovery
			})
			block.RecoveryRecipient = &has
		}
	}

	block.Problem = strings.Join(problems, "; ")
	return block
}

// keptCount is a retention count as the row reports it: nil when unset, which
// keeps everything (RFC 0082 decision 14).
func keptCount(n int) *int {
	if n <= 0 {
		return nil
	}
	return &n
}

// configuredPushKeys names the configured targets as the push record does. A
// target whose URL does not parse gets a key no entry has, so the row carries
// no `pushed_at` rather than one that skips it.
func configuredPushKeys(inst domain.Installation) []string {
	keys := make([]string, 0, len(inst.Backup.Targets))
	for _, cfg := range inst.Backup.Targets {
		ref, err := ports.TargetURL(cfg.URL)
		if err != nil {
			keys = append(keys, "unparsed:"+strconv.Itoa(len(keys)))
			continue
		}
		keys = append(keys, domain.BackupPushKey(ref.Canonical()))
	}
	return keys
}

// machineRecipient is this machine's own age recipient, or empty when the
// store cannot say. Published on every row, so an authority can address a
// machine before it follows anything (RFC 0057 §5.4).
//
// A key of either suite, whole: a hybrid key keeps the row at schema 8, whose
// readers take it whole, so an authority reading an older schema refuses the
// row by version rather than cutting the key (RFC 0077 decision 23).
func (d *Deps) machineRecipient(ctx context.Context) string {
	if d.Secrets == nil {
		return ""
	}
	recipients, err := d.Secrets.Recipients(ctx)
	if err != nil {
		return ""
	}
	for _, r := range recipients {
		if r.Kind != ports.RecipientMachine {
			continue
		}
		if _, _, err := agecrypt.ParseRecipient(r.PublicKey); err == nil {
			return r.PublicKey
		}
		return ""
	}
	return ""
}

// fleetSigningKey resolves the key that will sign the row, minting one only
// when this run is actually going to publish.
//
// The distinction exists because `EnsureKey` has a side effect: on a machine
// that has never signed it writes the identity file, and that file is what
// every later signature is attributed to. `--dry-run` is documented as "plan
// only, make no changes", so a planning run that generated cryptographic
// material would be the flag's contract being false in the one way an operator
// could not see -- the command prints a row and says nothing about the key it
// just created.
//
// A dry run therefore asks `PublicKey`, which is the read-only question and
// returns ErrNoSigningKey on a machine with no key. That is also the honest
// answer for the report: this machine has no key *yet*, so the row it would
// publish today is unsigned.
func (d *Deps) fleetSigningKey(ctx context.Context, inst domain.Installation, planning bool) string {
	if !planning {
		return d.signingKeyForDocument(ctx, inst, "publishing")
	}
	if d.Signer == nil {
		return ""
	}
	key, err := d.Signer.PublicKey(ctx)
	if err != nil {
		// Silent, unlike the publishing path. A machine with no key is
		// the ordinary case here and a warning would fire on every dry
		// run; the report's `signed: false` already carries it.
		return ""
	}
	return key.Line
}

// fleetHealth asks the runtime what is running, through the same function `ls
// --status` uses.
//
// The same function and not a copy of it, which is the whole point: two
// computations of "how many services are up" would agree the day they were
// written and disagree on the day a fleet screen and `morzer ls` were both open
// on the same machine. It also brings the per-row timeout with it, so one
// wedged daemon costs this row its counts and nothing else.
func (d *Deps) fleetHealth(
	ctx context.Context,
	inst domain.Installation,
	current domain.ReleaseRecord,
	currentErr error,
	journal []domain.OperationRecord,
	journalErr error,
	lock lockRead,
) domain.FleetHealth {
	attention, counted := d.fleetAttention(ctx, journal, journalErr, lock)
	out := domain.FleetHealth{Attention: attention}

	if currentErr != nil {
		out.Problem = "cannot read the current release: " + domain.AsError(currentErr).Message
		return out
	}

	var entry InstallationEntry
	d.fillServiceCounts(ctx, &entry, inst, current, DefaultStatusTimeout)

	out.Problem = entry.ServicesProblem
	if entry.Services != nil {
		total, running := entry.Services.Total, entry.Services.Running
		out.Services, out.Running = &total, &running
	}

	// A state read that failed is reported when there is room to report it.
	//
	// `Attention` is an int rather than a pointer, so it cannot spell "I
	// could not look" the way Services and Running can -- which made a
	// failed read publish `attention: 0`, indistinguishable from a machine
	// with nothing flagged. The failing machine is the one most likely to
	// have something flagged.
	//
	// Widening the field would change the published schema for a case that
	// is already rare, so the row says it in the one place that exists for
	// saying things: Problem, and only when the runtime has not already
	// claimed it. Two explanations on one line would bury the first, which
	// is the reason this was swallowed in the first place -- that argument
	// holds when Problem is taken and not when it is empty.
	if !counted && out.Problem == "" {
		out.Problem = "the operation journal could not be read, so the attention count is not a count"
	}
	return out
}

// fleetAttention counts the operations that hold the next one back, as
// `status` lists them (#856), and reports whether the count was taken at all.
//
// Read from state files, so it is answerable on a machine whose runtime is
// down -- which is the machine most likely to have one. The bool is what stops
// a failed read from publishing as a confident zero; see fleetHealth for where
// it goes and why it does not always get said.
func (d *Deps) fleetAttention(
	ctx context.Context, journal []domain.OperationRecord, journalErr error, lock lockRead,
) (count int, taken bool) {
	if journalErr != nil {
		return 0, false
	}
	return len(d.needingAttention(ctx, journal, lock)), true
}

// fleetDrift counts the configuration targets that differ from what the release
// renders.
//
// A count, never the diff -- the number is the signal, and the files are on the
// machine for somebody who is allowed to look. `configComparison` is the same
// computation the support bundle's config-diff.txt is built from, so an
// operator holding both cannot be shown two different answers.
//
// Targets that could not be *read* are excluded from the count and named in the
// problem instead. An unreadable `/etc` is a permission fault, and counting it
// as drift would publish "3 targets differ" for a machine where nothing had
// changed at all.
func (d *Deps) fleetDrift(
	ctx context.Context,
	inst domain.Installation,
	current domain.ReleaseRecord,
	currentErr error,
	rel domain.Release,
	relErr error,
) domain.FleetDrift {
	switch {
	case currentErr != nil:
		return domain.FleetDrift{Problem: "cannot read the current release"}
	case current.IsZero():
		return domain.FleetDrift{Problem: "no release is installed, so nothing renders configuration"}
	}

	if relErr != nil {
		return domain.FleetDrift{Problem: domain.AsError(relErr).Message}
	}

	comparison, err := configComparison(ctx, d, inst, rel, nil)
	if err != nil {
		return domain.FleetDrift{Problem: domain.AsError(err).Message}
	}

	count := len(comparison.Diffs)
	out := domain.FleetDrift{Targets: &count}
	if n := len(comparison.Unreadable); n > 0 {
		out.Problem = pluralTargets(n) + " could not be read, so the count is of the rest"
	}
	return out
}

// pluralTargets renders "1 configuration target" or "3 configuration targets".
func pluralTargets(n int) string {
	if n == 1 {
		return "1 configuration target"
	}
	return strconv.Itoa(n) + " configuration targets"
}

// fleetLastOperation is what this installation last did, or nil.
//
// Nil rather than a zero-valued record: an installation that has never finished
// an operation is a real state -- an `init` that has not been followed by an
// `apply` -- and a row carrying an operation with an empty id and no outcome
// would read as a corrupt journal rather than a new machine.
func fleetLastOperation(recs []domain.OperationRecord, journalErr error) *domain.FleetOperation {
	// The newest that is not a facts run: that run follows the operation
	// that triggered it, which is what the row reports. The whole journal,
	// since settings that run no operation of their own still run the
	// facts task, any number of times.
	if journalErr != nil {
		return nil
	}
	i := slices.IndexFunc(recs, func(r domain.OperationRecord) bool { return r.Flags["facts"] != "true" })
	if i < 0 {
		return nil
	}
	rec := recs[i]

	at := rec.FinishedAt
	if at.IsZero() {
		// An operation that never finished. Its start is the honest
		// timestamp, and the outcome it carries says what happened.
		at = rec.StartedAt
	}
	return &domain.FleetOperation{
		ID:      rec.ID,
		Kind:    string(rec.Type),
		Outcome: string(rec.Status),
		At:      at,
	}
}
