package ops

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
)

// ExportOptions configures `installation export`.
type ExportOptions struct {
	Options

	// Path is the file to write. It is not defaulted: an export is a file
	// an operator has to deliberately put somewhere off this machine, and a
	// default location would be one they forget to move.
	Path string
}

// Export writes everything a rebuilt machine needs to become this one.
//
// Read-only, so it takes no lock and writes no journal entry -- for the same
// reason `status` does not. It is also the only operation an operator can run
// safely at any time, which matters: an export is worth nothing if taking one
// is something they hesitate over.
//
// What it produces is not a backup. It carries identity and secrets, never
// data; see domain.InstallationExport.
func Export(ctx context.Context, d *Deps, opts ExportOptions) (Result, error) {
	if strings.TrimSpace(opts.Path) == "" {
		return Result{}, domain.Usage("no destination given").
			WithHint("run `morzer installation export <path>`")
	}

	exists, err := atomicfs.Exists(opts.Path)
	if err != nil {
		return Result{}, err
	}
	if exists && !opts.Force {
		return Result{}, domain.Usage("%s already exists", opts.Path).
			WithHint("choose another path, or pass --force to overwrite it")
	}

	export, err := BuildExport(ctx, d)
	if err != nil {
		return Result{}, err
	}
	inst := export.Installation

	data, err := yaml.Marshal(export)
	if err != nil {
		return Result{}, domain.Internal(err, "cannot serialise the installation export")
	}

	header := "# morzer installation export.\n" +
		"# Contains the installation identity and the ENCRYPTED secret state.\n" +
		"# It carries no application data -- that is what `morzer backup` is for.\n" +
		"# Store it somewhere the machine it came from cannot reach.\n"

	if opts.DryRun {
		return Result{
			Summary: fmt.Sprintf("would write an export of %s to %s", inst.ID, opts.Path),
			Data:    exportSummary(export, opts.Path),
		}, nil
	}

	// 0600: the ciphertext is useless without a key, but the installation
	// record inside names domains, policy and the layout of a production
	// deployment. There is no reason for it to be world-readable.
	if err := atomicfs.WriteFile(opts.Path, append([]byte(header), data...), 0o600); err != nil {
		return Result{}, err
	}

	return Result{
		Summary: fmt.Sprintf("exported installation %s to %s", inst.ID, opts.Path),
		Data:    exportSummary(export, opts.Path),
	}, nil
}

func exportSummary(e domain.InstallationExport, path string) map[string]any {
	kinds := make([]string, 0, len(e.Secrets.Recipients))
	for _, r := range e.Secrets.Recipients {
		kinds = append(kinds, r.Kind)
	}
	out := map[string]any{
		"path":            path,
		"installation_id": e.Installation.ID,
		"product":         e.Installation.Product,
		"recipients":      kinds,
	}
	if !e.Release.IsZero() {
		out["release"] = e.Release
	}
	return out
}

// BuildExport assembles the document `installation export` writes.
//
// Exported because a backup carries the same document, and RFC 0017 decision 2
// makes that the *same* document rather than a second one that resembles it.
// Two producers of a recovery payload is the situation that RFC was written to
// fix: the backup used to copy the operator-facing `installation.yaml`, which
// this codebase already ships a `doctor` check for because it drifts from the
// authoritative state.
//
// So there is one builder, and the equivalence is pinned by a test that
// decrypts a backup's component and compares it against this function's output
// on the same machine at the same moment.
//
// It validates before returning. An export that only turns out to be unusable
// during a recovery is worse than no export at all, because the operator
// stopped looking for alternatives — and a backup is the artifact least likely
// to be checked before it is needed.
func BuildExport(ctx context.Context, d *Deps) (domain.InstallationExport, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return domain.InstallationExport{}, err
	}

	store, err := d.recoverableSecrets()
	if err != nil {
		return domain.InstallationExport{}, err
	}

	state, err := store.ExportState(ctx)
	if err != nil {
		return domain.InstallationExport{}, err
	}

	recipients, err := store.Recipients(ctx)
	if err != nil {
		return domain.InstallationExport{}, err
	}

	export := domain.InstallationExport{
		APIVersion:     domain.APIVersionV1Alpha1,
		Kind:           domain.KindInstallationExport,
		ExportedAt:     domain.NewTime(d.now()),
		ManagerVersion: d.ManagerVersion,
		SourceHost:     hostname(),
		Installation:   inst,
		Secrets: domain.ExportedSecrets{
			State:      string(state),
			Recipients: exportRecipients(recipients),
		},
		Release:        currentExportedRelease(ctx, d),
		ChannelMarks:   exportedChannelMarks(ctx, d),
		ChannelIndexes: exportedChannelIndexes(ctx, d),
	}

	if err := export.Validate(); err != nil {
		return domain.InstallationExport{}, err
	}
	return export, nil
}

// BackupRecipients answers who a backup is encrypted for: whoever can already
// read this deployment's secrets, read at backup time so a key added this
// morning can read a backup taken this afternoon.
//
// Before any secret state exists, that is the key the first write would
// encrypt the state for, which is the machine's own. A release that declares
// no secrets, installed with no recovery key, never creates the state, and its
// every backup was refused for want of a recipient, so it could never update
// (#363). State that exists and names nobody is another matter: it is
// unreadable, and the empty answer lets the backup engine refuse it and say so.
//
// Whether the state exists is read first. A first write landing between the
// two reads then leaves either its recipients or the machine's key, both
// right; read the other way round, it read as state naming nobody.
func BackupRecipients(ctx context.Context, d *Deps) ([]string, error) {
	initialized, err := d.Secrets.Initialized(ctx)
	if err != nil {
		return nil, err
	}
	recipients, err := d.Secrets.Recipients(ctx)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(recipients))
	for _, r := range recipients {
		keys = append(keys, r.PublicKey)
	}
	if len(keys) > 0 || initialized {
		return keys, nil
	}
	machine, err := d.Secrets.IdentityPublicKey(ctx)
	if err != nil {
		return nil, err
	}
	return []string{machine}, nil
}

// ExportForBackup builds the export a backup carries, or reports that this
// installation has none to carry.
//
// The second return is not an error because it is not a failure. An
// installation created with `--no-recovery-recipient` has no offline key to
// encrypt an identity bundle to, and RFC 0017 decision 11 says such a backup
// gets no export component rather than one encrypted to the machine's own key
// -- which would be readable by exactly the key that dies with the machine,
// the appearance of a recovery path with none of the substance.
//
// The check is made on the recipients, before the document is assembled,
// because BuildExport *refuses* an export whose only recipient is the
// exporting machine. Letting that refusal reach the backup engine would turn a
// deliberate operator choice into a failed backup, on every backup, for ever.
//
// A secret provider that cannot export at all is the same shape of answer: it
// is a property of the configuration rather than a fault, and a deployment
// using one still takes backups.
func ExportForBackup(ctx context.Context, d *Deps) (domain.InstallationExport, bool, error) {
	store, err := d.recoverableSecrets()
	if err != nil {
		return domain.InstallationExport{}, false, nil
	}

	recipients, err := store.Recipients(ctx)
	if err != nil {
		return domain.InstallationExport{}, false, err
	}
	if !hasRecoveryRecipient(recipients) {
		return domain.InstallationExport{}, false, nil
	}

	export, err := BuildExport(ctx, d)
	if err != nil {
		return domain.InstallationExport{}, false, err
	}
	return export, true, nil
}

func hasRecoveryRecipient(in []ports.Recipient) bool {
	return slices.ContainsFunc(in, func(r ports.Recipient) bool {
		return r.Kind == ports.RecipientRecovery
	})
}

// exportRecipients converts port recipients into the document's own
// vocabulary. The kinds are identical strings; the conversion exists because
// domain cannot import ports.
func exportRecipients(in []ports.Recipient) []domain.ExportedRecipient {
	out := make([]domain.ExportedRecipient, 0, len(in))
	for _, r := range in {
		// A key no parser accepts is the export's validation to refuse,
		// not this display field's.
		_, suite, _ := agecrypt.ParseRecipient(r.PublicKey)
		out = append(out, domain.ExportedRecipient{
			PublicKey: r.PublicKey,
			Kind:      string(r.Kind),
			Comment:   r.Comment,
			Suite:     string(suite),
		})
	}
	return out
}

// currentExportedRelease records what was running, tolerating nothing being
// installed. An installation with no release is a legitimate state -- `init`
// without `--release` produces one -- and is not a reason to refuse an export.
func currentExportedRelease(ctx context.Context, d *Deps) domain.ExportedRelease {
	current, err := d.State.CurrentRelease(ctx)
	if err != nil || current.IsZero() {
		return domain.ExportedRelease{}
	}
	return domain.ExportedRelease{
		Name:    current.Name,
		Version: current.Version,
		Digest:  current.Digest,
	}
}

// exportedChannelMarks is what the channels delivered, or none when the record
// cannot be read: an export is taken when a machine may be failing, and
// refusing it over the marks would cost the recovery to keep a refusal.
func exportedChannelMarks(ctx context.Context, d *Deps) domain.ChannelMarks {
	marks, err := d.channelMarks()
	if err != nil {
		logging.FromContext(ctx).Warn("the export carries no channel marks", "error", err)
		return nil
	}
	return marks
}

func hostname() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	return name
}

// LoadExport reads and validates an export file.
//
// Exported because the CLI needs the product name before it can build the
// managed paths: every directory the manager touches derives from it, and on a
// rebuilt machine the export is the only place it is written down.
func LoadExport(path string) (domain.InstallationExport, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return domain.InstallationExport{}, domain.ValidationError(err,
			"cannot read the export at %s", path)
	}

	var export domain.InstallationExport
	if err := yaml.Unmarshal(data, &export); err != nil {
		return domain.InstallationExport{}, domain.ValidationError(err,
			"%s is not a valid installation export", path).
			WithHint("it should begin with `api_version: %s`", domain.APIVersionV1Alpha1)
	}
	if err := export.Validate(); err != nil {
		return domain.InstallationExport{}, err
	}
	return export, nil
}

// ImportOptions configures `installation import`.
type ImportOptions struct {
	Options

	// SourcePath is where the export came from, for messages.
	SourcePath string

	// Export is the parsed document. The CLI loads it before this runs,
	// because the product name inside it determines every managed path.
	Export domain.InstallationExport

	// IdentityFile is the offline key that can decrypt the export. There is
	// no default: the whole point is that this key was not on the machine
	// that was lost, so it cannot be somewhere the manager already looks.
	IdentityFile string

	// Mode declares the rebuilt machine a sandbox.
	//
	// Import is a creation, and mode is fixed at creation -- so this is one
	// of exactly two places it can be chosen. It exists because the export
	// is reproduced wholesale, so a production export would otherwise
	// rebuild as a production machine and block the workflow that most
	// wants a sandbox: RFC 0003's import → update → restore is how a vendor
	// tests a customer's backup.
	//
	// You may demote at creation and never promote at all. See
	// modeForImport.
	Mode domain.Mode

	// ModeSet distinguishes "--mode production" from no flag at all, which
	// Mode alone cannot: production is stored as the absent value, so the
	// two would otherwise be the same request. They are not -- an operator
	// rebuilding a lost sandbox from its own export gets a sandbox, and one
	// who types --mode production is asking for a promotion and is refused
	// by name.
	ModeSet bool

	// InstallUnits writes the systemd units, as `init --install-units`
	// does. An import is how a lost machine comes back, and a rebuilt host
	// whose service and timers are missing until somebody thinks of `init
	// --repair` has not finished coming back.
	InstallUnits bool

	// LowerFloor names the purpose whose floor this import may lower:
	// "secrets", or empty. It lets an export of a lower secrets floor
	// replace the installation here, and moves a machine identity of
	// another suite than the export's aside first (RFC 0076 decision 8;
	// RFC 0077 rows 20 and 22).
	LowerFloor string
}

// lowerFloorSecrets is the one purpose an import can lower.
const lowerFloorSecrets = "secrets"

// Import rebuilds a machine from an export and an offline recovery key.
//
// It restores the installation's original ID. That looks wrong and is
// deliberate: backups are stamped with it and `restore` checks against it, so a
// rebuilt machine with a fresh ID could not restore its own backups -- which is
// the entire point of having got this far. The consequence is stated back to
// the operator: the source machine must be decommissioned, because two live
// machines sharing an installation ID is a genuine problem.
//
// It leaves the release uninstalled. `update` and `apply` follow, then
// `restore`. Bundles are not carried in an export -- they are content-addressed
// and fetchable -- and pretending otherwise would make an export enormous for
// no gain.
func Import(ctx context.Context, d *Deps, opts ImportOptions) (Result, error) {
	export := opts.Export
	if err := export.Validate(); err != nil {
		return Result{}, err
	}
	if opts.LowerFloor != "" && opts.LowerFloor != lowerFloorSecrets {
		return Result{}, domain.Usage("--lower-floor %q names no floor an import holds", opts.LowerFloor).
			WithHint("the one an import can lower is `secrets`")
	}
	// The id an import keeps reaches a key, a path and every one-line
	// rendering of the installation, so it is held to the shape a minted
	// one has (#596). Here rather than in the export's own validation,
	// which building one runs too: a machine imported with such an id
	// before this keeps its backups, and doctor names the id.
	if err := domain.ValidateInstallationID(export.Installation.ID); err != nil {
		return Result{}, err
	}

	// First of the two refusals about what this machine can be, and first
	// because it is the one nothing can work around: an installation fixed
	// to a runtime this manager does not drive is a machine where `apply`,
	// `update`, `status` and `restore` all fail, each with a message about
	// the operation they were attempting. RFC 0023 decision 3 makes the
	// runtime immutable, so importing it would produce a record that can
	// only ever be deleted.
	//
	// The one refusal an import makes about the *manager* rather than about
	// the export, and the distinction is why ManagerVersion next to it is
	// deliberately never enforced: a version that differs still leaves an
	// operator with a working machine, and refusing on it would be a refusal
	// at the worst possible moment. This one is not that -- proceeding here
	// hands them a rebuilt machine that cannot run, discovered one command
	// later, during the same incident.
	//
	// Incompatible rather than an installation error, which is the kind the
	// same comparison raises during an operation. The subject here is not a
	// broken installation on this machine -- there is none yet -- it is a
	// document written for a manager this binary is not, which is exactly
	// what the schema-from-the-future refusal a few lines up in
	// export.Validate already exits 9 for. Two spellings of "wrong manager"
	// leaving Import with two exit codes is what an operator's script would
	// trip over.
	//
	// Asked of every runtime this manager drives here, not only the one the
	// command happened to be wired with, and the import goes on with the
	// export's own.
	if d.canDrive(export.Installation.RuntimeName()) != nil {
		return Result{}, domain.IncompatibleError(nil,
			"this export is from an installation on the %s runtime and this manager "+
				"is configured for %s", export.Installation.RuntimeName(), d.runtimeNames()).
			WithHint("the runtime is fixed when an installation is created and does " +
				"not transition, so importing it here would rebuild a machine " +
				"nothing could operate; import it with a manager built for that " +
				"runtime, or `init` a new installation and `restore` into it")
	}
	d.selectRuntimeFor(export.Installation)

	// Before the directories, the key check and the lock: a refusal about
	// what this machine is for should arrive with nothing created.
	imported, dropped, err := modeForImport(export.Installation, opts.Mode, opts.ModeSet)
	if err != nil {
		return Result{}, err
	}

	// The machine this export came from is gone, and its signing key did
	// not travel with it. Record it as a predecessor and clear the current
	// key, so this machine does not claim to sign with a key it does not
	// hold -- which is the disagreement `doctor` refuses. The new key is
	// minted by init's step, which runs below.
	//
	// The attestation salt is preserved by carrying the installation
	// through unchanged (RFC 0025 decision 10): re-minting it would break
	// the configuration-digest chain on exactly the machine that most needs
	// its history to line up.
	imported = imported.SucceedSigning(domain.NewTime(d.now()), domain.RetiredByRebuild)

	// The old machine's stop, not this one's: nothing runs here yet, and the
	// `apply` an operator runs after the import is what starts the product.
	// Carried over, it would refuse that `apply` on a machine where nothing
	// was ever stopped.
	imported.Stopped = nil

	export.Installation = imported

	store, err := d.recoverableSecrets()
	if err != nil {
		return Result{}, err
	}

	suite, lowered, err := d.checkImportTarget(ctx, store, export, opts)
	if err != nil {
		return Result{}, err
	}
	// A hybrid export's machine key is hybrid, and adoption is the first
	// sops run, after the record, the ciphertext and the key exist (RFC 0077
	// decision 21).
	if err := CheckSOPSForSuite(ctx, d, suite); err != nil {
		return Result{}, err
	}

	// The recovery identity is checked against the export's recipients
	// before anything is created. The alternative is discovering, after the
	// directories and a new machine key exist, that the key in the
	// operator's hand cannot open the file -- at the worst possible moment,
	// with the least useful error.
	recoveryStore := store.WithIdentity(opts.IdentityFile)
	recoveryKey, err := recoveryStore.IdentityPublicKey(ctx)
	if err != nil {
		return Result{}, domain.SecretsError(err,
			"cannot use the recovery identity at %s", opts.IdentityFile).
			WithHint("pass --identity <file>, pointing at the private key " +
				"printed by `morzer secret recipients generate-recovery-key`")
	}
	if err := checkRecoveryKey(export, recoveryKey, opts.IdentityFile); err != nil {
		return Result{}, err
	}

	if opts.DryRun {
		summary := fmt.Sprintf("would import installation %s (%s) from %s",
			export.Installation.ID, export.Installation.Product, opts.SourcePath)
		if what := domain.DescribeSandboxDrops(dropped); what != "" {
			// A plan that omitted this would be planning a different
			// import from the one it would perform, and the omitted
			// part is the one an operator would want to know before
			// agreeing.
			summary += "; it " + what
		}
		if lowered != "" {
			summary += "; it " + lowered
		}
		return Result{Summary: summary, Data: importSummary(export, recoveryKey, "")}, nil
	}

	opID := d.newOpID()
	op := engine.Operation{
		ID:          opID,
		Type:        domain.OpTypeImport,
		Description: "import installation " + export.Installation.ID,
		Steps:       importSteps(d, export, opts, recoveryStore, suite),
		Flags:       importFlags(opts),
		// No --resume continues an import (prior is nil below), and the
		// files its steps keep to put back live only in this process (#759).
		CompensateInterrupted: true,
	}

	var result engine.Result
	after := export.Installation
	runErr := d.withLock(ctx, opID, domain.OpTypeImport, opts.Options, func(ctx context.Context) error {
		// Asked again once the lock is held: a command this one waited
		// behind can have made an installation or an identity.
		if _, _, err := d.checkImportTarget(ctx, store, export, opts); err != nil {
			return err
		}
		var err error
		result, err = d.Engine.Run(ctx, op, d.engineOptions(opts.Options, export.Installation.ID, nil))
		// Read under the lock, so the attestation is of this import's
		// installation and not of one a command after it wrote.
		if inst, loadErr := d.State.LoadInstallation(ctx); loadErr == nil {
			after = inst
		}
		return err
	})

	out := Result{Record: result.Record}
	// A lowering is break-glass, and attested whatever its outcome (RFC
	// 0076 §5.3): the statement's steps say whether the identity moved.
	if opts.LowerFloor != "" && result.Record.ID != "" {
		emitAttestation(ctx, d, result.Record, attestationInputs(after, domain.Release{}, domain.ReleaseRecord{}, domain.Version{}, nil))
	}
	if runErr != nil {
		return out, runErr
	}

	machineKey, _ := d.Secrets.IdentityPublicKey(ctx)
	out.Summary = fmt.Sprintf("imported installation %s for %s",
		export.Installation.ID, export.Installation.Product)
	if what := domain.DescribeSandboxDrops(dropped); what != "" {
		// Reported, never silent. An operator who believes their sandbox
		// is still backing up -- or still paging them -- is an operator
		// who finds out during a recovery that it was not.
		out.Summary += "; " + what
	}
	out.Data = importSummary(export, recoveryKey, machineKey)
	return out, nil
}

// modeForImport decides what the rebuilt machine is, and refuses a promotion.
//
// Demotion at creation is allowed and promotion never is, which is the same
// asymmetry the whole design rests on: a sandbox's history is untrusted --
// releases pruned aggressively, pre-update backups skipped -- and presenting it
// as a production machine's history means somebody discovers the difference at
// rollback time.
//
// **Demoting drops the backup targets, and that is not optional.** An import
// keeps the original installation id, deliberately, so a lost machine's backups
// stay restorable; RFC 0009 puts the targets *and their credentials* in the
// export, because a rebuilt machine has to reach them. A sandbox rebuilt from a
// production export would therefore hold the customer's bucket, the customer's
// credentials, and a matching installation id -- and would push throwaway
// backups straight into them. A sandbox that can write to production's backup
// target is worse than no sandbox.
func modeForImport(
	inst domain.Installation, requested domain.Mode, requestedSet bool,
) (domain.Installation, []domain.SandboxDropped, error) {
	// No flag reproduces the export, which is what import does with
	// everything else. A sandbox rebuilt from its own export is still a
	// sandbox; silently making it production would be the deferred-risk
	// transition arriving by omission.
	if !requestedSet || requested == inst.Mode {
		return inst, nil, nil
	}
	if requested != domain.ModeDev {
		return domain.Installation{}, nil, domain.ValidationError(nil,
			"this export is from a %s installation and cannot be imported as production",
			inst.Mode.Describe()).
			WithHint("a sandbox's history is not trustworthy -- releases pruned, " +
				"pre-update backups skipped -- and you would find that out at " +
				"rollback time. Build the production machine with `morzer init`")
	}

	// The list rather than the two lines it used to be. RFC 0026 decision 7:
	// the second thing to drop was the same field as the first, by luck, and
	// this is where a third stops depending on somebody remembering.
	sandbox, dropped := inst.Sandboxed()
	return sandbox, dropped, nil
}

func importFlags(opts ImportOptions) map[string]string {
	flags := map[string]string{"source": opts.SourcePath}
	if opts.Force {
		// Recorded because it means an existing installation's identity
		// was replaced, which an incident review will want to see.
		flags["force"] = "true"
	}
	if opts.LowerFloor != "" {
		flags["lower_floor"] = opts.LowerFloor
	}
	return flags
}

func importSummary(e domain.InstallationExport, recoveryKey, machineKey string) map[string]any {
	out := map[string]any{
		"installation_id": e.Installation.ID,
		"product":         e.Installation.Product,
		"recovery_key":    recoveryKey,
		"source_host":     e.SourceHost,
		"exported_at":     e.ExportedAt,
	}
	if machineKey != "" {
		out["machine_key"] = machineKey
	}
	if !e.Release.IsZero() {
		out["release"] = e.Release
	}
	return out
}

// checkImportTarget refuses a target the import would clobber or mix, and
// answers the suite create-identity mints in: an installation there without
// --force, one whose secrets floor the export would lower unnamed, or an
// identity checkImportSuites refuses. It also says what a named lowering
// does, for the dry run: the floor it lowers, the identity it moves aside, or
// nothing.
func (d *Deps) checkImportTarget(
	ctx context.Context, store ports.RecoverableSecretStore, export domain.InstallationExport, opts ImportOptions,
) (agecrypt.Suite, string, error) {
	exists, err := d.State.InstallationExists(ctx)
	if err != nil {
		return "", "", err
	}
	if exists && !opts.Force {
		return "", "", domain.InstallationError(domain.ErrAlreadyInstalled,
			"an installation already exists at %s", d.Paths.EtcDir).
			WithHint("importing would replace its identity and secret state; " +
				"pass --force if that is what you mean")
	}
	lower := opts.LowerFloor == lowerFloorSecrets
	var does []string
	if exists {
		floor, err := d.checkImportFloor(ctx, export, lower)
		if err != nil {
			return "", "", err
		}
		if floor != "" {
			does = append(does, "lowers the secrets floor "+floor)
		}
	}
	suite, aside, err := checkImportSuites(ctx, store, export, d.Paths.AgeIdentityFile(), lower)
	if err != nil {
		return "", "", err
	}
	// At the same floor too: a P2 hybrid identity records no crypto section.
	if aside != "" {
		does = append(does, fmt.Sprintf("moves this machine's %s identity aside", aside))
	}
	return suite, strings.Join(does, " and "), nil
}

// checkImportFloor refuses an export whose secrets floor is below that of the
// installation it replaces, unless the lowering is named (RFC 0076 decision
// 8). State it cannot read is refused as write-installation would refuse it,
// before anything is created.
func (d *Deps) checkImportFloor(ctx context.Context, export domain.InstallationExport, lower bool) (string, error) {
	target, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return "", err
	}
	from, to := target.Crypto.SecretsMode(), export.Installation.Crypto.SecretsMode()
	// Two modes, so below is hybrid over compatible.
	if from != domain.CryptoHybrid || to == domain.CryptoHybrid {
		return "", nil
	}
	if !lower {
		return "", domain.SecretsError(nil,
			"this export's secrets floor is %s and the installation it replaces holds %s", to, from).
			WithHint("an import that lowers a floor is break-glass: pass --lower-floor secrets to name it, "+
				"or export the installation again from a machine at %s", from)
	}
	return fmt.Sprintf("from %s to %s", from, to), nil
}

// checkImportSuites judges the suites of an export before anything is created,
// and answers the one create-identity mints the machine key in (RFC 0077 rows
// 16 and 17).
//
// On the union of the export's two lists: the recipients adoption keeps, and
// the keys its SOPS header names, which restore writes first (log, E13). A
// mixed union is refused, and so is one over a machine identity of the other
// suite, which would leave adoption writing a mixed set: create-identity keeps
// the identity it finds. aside is the suite of an identity a named lowering
// moves out of its way, or empty.
func checkImportSuites(
	ctx context.Context, store ports.RecoverableSecretStore, export domain.InstallationExport, identityPath string,
	lower bool,
) (suite, aside agecrypt.Suite, err error) {
	keys, err := store.StateRecipients([]byte(export.Secrets.State))
	if err != nil {
		return "", "", err
	}
	for _, r := range export.Secrets.Recipients {
		keys = append(keys, r.PublicKey)
	}
	suite, err = agecrypt.ValidateSet(agecrypt.Unique(keys))
	if err != nil {
		if errors.Is(err, agecrypt.ErrMixedSuites) {
			return "", "", domain.AsError(err).WithHint("the installation it came from holds a set of recipients " +
				"of two suites, which no release imports; make its recipients one suite there and export again")
		}
		return "", "", err
	}
	machine, err := store.IdentityPublicKey(ctx)
	if errors.Is(err, domain.ErrNotFound) {
		// No identity yet, which create-identity mints in the export's
		// suite.
		return suite, "", nil
	}
	if err != nil {
		// One it cannot read, create-identity passes over, since the file
		// exists, and adoption fails on after the writes (log, P2 review).
		return "", "", domain.AsError(err).WithHint("an import keeps the identity it finds, and needs to read it; "+
			"restore it, or move the identity at %s aside to import onto a new one", identityPath)
	}
	// With the lowering named, move-identity-aside takes the identity out of
	// create-identity's way (RFC 0077 row 20).
	_, own, perr := agecrypt.ParseRecipient(machine)
	if perr != nil || own == suite {
		return suite, "", nil
	}
	if !lower {
		return "", "", domain.SecretsError(nil,
			"this machine's age identity is %s and this export's keys are %s", own, suite).
			WithHint("an import keeps the identity it finds, and one set of recipients holds keys of one "+
				"suite; move the identity at %s aside to import onto a new one, or name the lowering "+
				"with --lower-floor secrets", identityPath)
	}
	return suite, own, nil
}

// checkRecoveryKey refuses an identity the export was not encrypted for.
func checkRecoveryKey(export domain.InstallationExport, key, path string) error {
	for _, r := range export.Secrets.Recipients {
		if strings.TrimSpace(r.PublicKey) == strings.TrimSpace(key) {
			return nil
		}
	}

	known := make([]string, 0, len(export.Secrets.Recipients))
	for _, r := range export.Secrets.Recipients {
		known = append(known, fmt.Sprintf("%s (%s)", domain.DisplayKey(r.PublicKey), r.Kind))
	}
	return domain.SecretsError(nil,
		"the identity at %s is not a recipient of this export", path).
		WithHint("its public key is %s; the export can be opened by: %s",
			domain.DisplayKey(key), strings.Join(known, ", "))
}

// hasRecoveryRecipient reports whether this machine's secret state can already
// be opened by an offline key. Unreadable answers false, the strict reading.
func (d *Deps) hasRecoveryRecipient(ctx context.Context) bool {
	recipients, err := d.Secrets.Recipients(ctx)
	return err == nil && hasRecoveryRecipient(recipients)
}

// recoverableSecrets asserts the configured provider supports recovery.
//
// A provider that cannot be re-opened under another identity cannot participate
// in export or import at all, and saying so by name is better than failing
// three steps in with a message about age keys.
func (d *Deps) recoverableSecrets() (ports.RecoverableSecretStore, error) {
	store, ok := d.Secrets.(ports.RecoverableSecretStore)
	if !ok {
		return nil, domain.Usage(
			"the configured secret provider does not support export or import").
			WithHint("this needs a provider whose state can be re-opened with an " +
				"offline key; sops-age is the one that can")
	}
	return store, nil
}

// importSteps rebuilds the machine.
//
// The order is the design: directories, then the installation record, then the
// state the recovery key can still read, then a new machine key, and only then
// the re-encryption that grants this host access and revokes the old one's.
// Doing the re-encryption earlier would mean re-encrypting for a machine key
// that does not exist yet.
func importSteps(
	d *Deps,
	export domain.InstallationExport,
	opts ImportOptions,
	recoveryStore ports.SecretStore,
	suite agecrypt.Suite,
) []engine.Step {
	steps := []engine.Step{
		stepCreateDirectories(d),
		// Before the installation is written, for the reason it is in
		// `init`: the write records the public half. Without it the
		// first signature minted a key that state never heard of,
		// which `doctor` then reported (RFC 0028 §5.3: a rebuilt
		// machine is a new signer).
		stepCreateSigningKey(d, false),
		stepWriteImportedInstallation(d, export),
		stepRestoreSecretState(d, export),
	}
	if opts.LowerFloor != "" {
		steps = append(steps, stepMoveIdentityAside(d, suite))
	}
	// In the suite of the export's set, so the set adopted is one suite
	// (RFC 0077 decision 17). Its failure puts back what the steps before
	// it replaced, as any other of the import's does (#763); init's aborts.
	// The step still has no undo, so no rollback touches the identity.
	identity := stepCreateIdentity(d, suite)
	identity.OnFailure = engine.Compensate
	steps = append(steps, identity, stepAdoptSecretState(d, export, opts, recoveryStore))
	if opts.InstallUnits {
		// EnableNew, not init's EnableAll. On the fresh host an import
		// is for, every unit is new and both enable the lot; over an
		// installation `--force` replaces, a `systemctl disable` the
		// operator made stays theirs (RFC 0030 row 1).
		steps = append(steps, stepInstallUnits(d, export.Installation.Product, ports.EnableNew))
	}
	return steps
}

// stepMoveIdentityAside moves a machine identity of another suite than the
// export's out of create-identity's way, for an import that names the
// lowering (RFC 0077 rows 20 and 22). It is kept, 0400, under a name of its
// own, never `.previous`, which a migrated installation may still hold, and
// nothing deletes it; doctor reports it. The move passes the point of no
// return: the record and ciphertext it opened are already replaced, so no
// step moves it back, and running the import again finishes it. A failure
// before the move puts back what the steps before it replaced (#763); the
// step has no undo of its own.
func stepMoveIdentityAside(d *Deps, suite agecrypt.Suite) engine.Step {
	return engine.Step{
		ID:          "move-identity-aside",
		Description: "move the machine identity of another suite aside",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			key, err := d.Secrets.IdentityPublicKey(ctx)
			if errors.Is(err, domain.ErrNotFound) {
				st.Detail("no identity here")
				return nil
			}
			if err != nil {
				return err
			}
			if _, own, err := agecrypt.ParseRecipient(key); err == nil && own == suite {
				st.Detail("the identity is %s already", suite)
				return nil
			}
			path := d.Paths.AgeIdentityFile()
			aside := path + ".lowered-" + d.now().UTC().Format("20060102T150405Z")
			// A rename over a kept identity would lose the key it holds.
			if _, err := os.Lstat(aside); !errors.Is(err, fs.ErrNotExist) {
				return domain.SecretsError(err, "%s already exists, and the identity is not moved over it", aside)
			}
			// 0400 before the move, so a stop between the two cannot leave
			// the kept identity looser than promised.
			if err := atomicfs.Chmod(path, 0o400); err != nil {
				return domain.SecretsError(err, "cannot make %s 0400", path)
			}
			if err := os.Rename(path, aside); err != nil {
				return domain.SecretsError(err, "cannot move the identity at %s aside", path)
			}
			st.PassPointOfNoReturn("the machine identity was moved aside to " + aside)
			st.SetFlag("identity_aside", aside)
			st.Detail("moved to %s", aside)
			return nil
		},
	}
}

// replacedFiles is what a step found at the paths it is about to write or
// remove: each file's bytes and mode, or nil where there was none. Under
// `import --force` those files are the live installation's, so the step's undo
// puts them back rather than removing them (#759). Held in the operation's
// state, which nothing writes anywhere, so no copy of them lands on disk.
type replacedFiles map[string]*replacedFile

type replacedFile struct {
	data []byte
	mode fs.FileMode
}

// keepReplaced reads what is at paths before a step replaces it.
func keepReplaced(paths ...string) (replacedFiles, error) {
	kept := make(replacedFiles, len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(path) //nolint:gosec // one of the installation's own files
		if errors.Is(err, fs.ErrNotExist) {
			kept[path] = nil
			continue
		}
		if err != nil {
			return nil, domain.InstallationError(err, "cannot read %s before replacing it", path)
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, domain.InstallationError(err, "cannot read %s before replacing it", path)
		}
		kept[path] = &replacedFile{data: data, mode: info.Mode().Perm()}
	}
	return kept, nil
}

// restore puts back every file as it was found, and removes one that was not
// there, as a step on a host with no installation always did.
func (k replacedFiles) restore() error {
	var errs []error
	for _, path := range slices.Sorted(maps.Keys(k)) {
		if f := k[path]; f != nil {
			errs = append(errs, atomicfs.WriteFile(path, f.data, f.mode))
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, domain.InstallationError(err, "cannot remove %s", path))
		}
	}
	return errors.Join(errs...)
}

// keyReplacedRecord and keyReplacedSecretState are what write-installation
// and restore-secret-state found, for their undo.
const (
	keyReplacedRecord      = "import-replaced-record"
	keyReplacedSecretState = "import-replaced-secret-state"
)

// stepWriteImportedInstallation writes the exported installation verbatim.
func stepWriteImportedInstallation(d *Deps, export domain.InstallationExport) engine.Step {
	return engine.Step{
		ID:          "write-installation",
		Description: "restore installation " + export.Installation.ID,
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			kept, err := keepReplaced(d.Paths.InstallationFile(), d.Paths.InstallationState(),
				d.Paths.ChannelMarksFile(), d.Paths.ChannelIndexesFile(), d.Paths.BackupPushesFile())
			if err != nil {
				return err
			}
			st.Set(keyReplacedRecord, kept)
			inst := export.Installation
			// The key this machine holds, minted by the step before.
			// Import cleared the predecessor's (SucceedSigning), so
			// without this state records no key at all.
			if key := engine.MustGet[string](st, engine.KeySigningKey); key != "" {
				inst.Signing.PublicKey = key
			}
			// Through this manager's migrations before the ML-DSA key
			// is set: at an older export's own schema, a manager that
			// predates the key would read the record and drop the key on
			// its next write. So no write, an interrupted one included,
			// holds the key at a schema older than the key's.
			if err := d.State.SaveInstallation(ctx, inst); err != nil {
				return err
			}
			inst, err = d.State.LoadInstallation(ctx)
			if err != nil {
				return err
			}
			inst.Signing.PQKey = engine.MustGet[string](st, engine.KeyPQSigningKey)
			// The ID and CreatedAt come across untouched. Everything
			// that keys on them -- backups above all -- keeps
			// working, which is the reason to import rather than
			// re-init.
			data, err := yaml.Marshal(inst)
			if err != nil {
				return domain.Internal(err, "cannot serialise the installation")
			}
			header := "# Managed by morzer. Restored by `installation import`.\n" +
				"# The installation ID is the original one, so existing backups remain restorable.\n"
			if err := atomicfs.WriteFile(d.Paths.InstallationFile(),
				append([]byte(header), data...), 0o640); err != nil {
				return err
			}
			st.Set(engine.KeyInstallation, inst)
			st.Detail("id %s", inst.ID)
			// What the channels already delivered, so the rebuilt
			// machine is not offered an older release by one of them
			// again (RFC 0037 decision 5). Replaced, not merged: an
			// import over another installation must not keep that
			// one's history. Keyed again with credentials removed,
			// whatever the export says.
			if err := d.replaceChannelMarks(export.ChannelMarks); err != nil {
				return err
			}
			// And the indexes they accepted, the same way, or the
			// rebuilt machine accepts a replayed older one (RFC 0037
			// decision 31).
			if err := d.replaceChannelIndexes(export.ChannelIndexes); err != nil {
				return err
			}
			// And what was pushed, which names the replaced
			// installation's backups. The export does not carry it,
			// so the imported row has no `pushed_at` until its next
			// push (RFC 0061 §5.2).
			if err := os.Remove(d.Paths.BackupPushesFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return domain.InstallationError(err, "cannot remove %s", d.Paths.BackupPushesFile())
			}
			return d.State.SaveInstallation(ctx, inst)
		},
		Compensate: func(ctx context.Context, st *engine.State) error {
			return engine.MustGet[replacedFiles](st, keyReplacedRecord).restore()
		},
	}
}

// stepRestoreSecretState writes the exported ciphertext into place.
//
// Undone by putting back what it replaced: the secret state of the
// installation --force replaces, with the recipients' roles beside it, which
// adopt-secret-state rewrites (sopsage's annotationsPath). On a host with no
// installation there was none, and the export still holds every byte.
func stepRestoreSecretState(d *Deps, export domain.InstallationExport) engine.Step {
	return engine.Step{
		ID:          "restore-secret-state",
		Description: "restore encrypted secret state",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			store, err := d.recoverableSecrets()
			if err != nil {
				return err
			}
			kept, err := keepReplaced(d.Paths.SecretsFile(),
				filepath.Join(filepath.Dir(d.Paths.SecretsFile()), "secrets.recipients.yaml"))
			if err != nil {
				return err
			}
			st.Set(keyReplacedSecretState, kept)
			if err := store.ImportState(ctx, []byte(export.Secrets.State)); err != nil {
				return err
			}
			st.Detail("%d recipient(s) from the export", len(export.Secrets.Recipients))
			return nil
		},
		Compensate: func(ctx context.Context, st *engine.State) error {
			return engine.MustGet[replacedFiles](st, keyReplacedSecretState).restore()
		},
	}
}

// stepAdoptSecretState re-encrypts for this machine and revokes the old one.
//
// This is the step the whole feature exists for. It reads through the offline
// recovery identity -- the only key that can still open the file -- and writes
// back a recipient set built around a key that did not exist five seconds ago.
//
// The old machine's key is dropped rather than kept. A decommissioned host must
// not retain the ability to decrypt: if it is being replaced because it was
// compromised, keeping its key would make the rebuild ceremonial.
func stepAdoptSecretState(
	d *Deps,
	export domain.InstallationExport,
	opts ImportOptions,
	recoveryStore ports.SecretStore,
) engine.Step {
	return engine.Step{
		ID:          "adopt-secret-state",
		Description: "re-encrypt for this machine",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     5 * time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			machineKey, err := d.Secrets.IdentityPublicKey(ctx)
			if err != nil {
				return err
			}

			next := []ports.Recipient{{
				PublicKey: machineKey,
				Kind:      ports.RecipientMachine,
				Comment:   "machine key created by `installation import`",
			}}
			for _, r := range export.NonMachineRecipients() {
				next = append(next, ports.Recipient{
					PublicKey: r.PublicKey,
					Kind:      ports.RecipientKind(r.Kind),
					Comment:   r.Comment,
				})
			}

			// Through the recovery identity: this host's brand-new
			// key is not yet a recipient, so its own store cannot
			// read the file it is about to rewrite.
			if err := recoveryStore.ReencryptFor(ctx, next); err != nil {
				return err
			}

			st.Detail("%d recipient(s), machine key %s", len(next), machineKey)
			if dropped := droppedMachineKeys(export, machineKey); len(dropped) > 0 {
				st.Warn("revoked the previous machine key %s; that host can no longer decrypt",
					strings.Join(dropped, ", "))
			}
			return nil
		},
		Verify: func(ctx context.Context, st *engine.State) error {
			// The claim is that *this* machine can now read the
			// state. Nothing short of reading it proves that, and a
			// failure here is far cheaper now than at the next
			// `apply`.
			if _, err := d.Secrets.Load(ctx); err != nil {
				return domain.SecretsError(err,
					"the secret state is still not readable by this machine").
					WithHint("re-run `morzer installation import %s --identity %s --force`",
						opts.SourcePath, opts.IdentityFile)
			}
			return nil
		},
	}
}

// droppedMachineKeys names the machine keys the import revoked.
func droppedMachineKeys(export domain.InstallationExport, machineKey string) []string {
	var out []string
	for _, r := range export.Secrets.Recipients {
		if r.Kind == domain.RecipientKindMachine && r.PublicKey != machineKey {
			out = append(out, r.PublicKey)
		}
	}
	return out
}
