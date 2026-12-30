package ops

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/lifecycle/preflight"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// InitOptions is what `init` needs to create an installation. Every field has
// a flag equivalent, so the whole command is scriptable without a TTY.
type InitOptions struct {
	Options

	// Product names the installation. When a release bundle is given it
	// defaults to the manifest's metadata.name.
	Product string

	// ReleasePath is an optional bundle to stage during init. Without it,
	// `init` creates the installation and `update` installs a release
	// later.
	ReleasePath string

	// AllowUnencryptedDisk lets `init` go on where the disk is checked and
	// found unencrypted, and records `secrets.allow_unencrypted_disk` (RFC
	// 0055 decision 5). The one flag form of that setting: there is no
	// installation yet to hold it.
	AllowUnencryptedDisk bool

	// Profiles is the selection of deployment profiles to record, checked
	// against the release when one is staged (RFC 0053 decision 15).
	Profiles []string

	// Runtime names the runtime to install with, one the release declares.
	// Required when it declares several, and checked when it declares one
	// (.telltale/logs/quadlet-adapter.md, "The wiring": decision 12 expired).
	Runtime string

	Domains []string

	// Mode declares this machine a sandbox. Empty means production.
	//
	// Only settable here and at `import`, because those are the two ways an
	// installation is created and mode is fixed at creation -- see
	// domain.Installation.Mode. There is no command that changes it later,
	// deliberately and in both directions.
	Mode domain.Mode

	// RecoveryRecipient is the offline age public key. Mandatory unless
	// explicitly waived: a machine that loses its identity with no second
	// recipient has lost its secrets permanently, and the moment to notice
	// that is now, not during a recovery.
	RecoveryRecipient string
	NoRecoveryKey     bool

	// Suite is the suite of the machine key init mints, `--suite` (RFC 0077
	// §5.4). Empty keeps the suite of an identity already at the path, or
	// mints X25519.
	Suite agecrypt.Suite

	// InstallUnits controls systemd unit installation.
	InstallUnits   bool
	BackupSchedule string

	// GenerateSecrets creates every secret the release schema declares a
	// generator for.
	GenerateSecrets bool

	// RequireSignature and SigningKeys are this machine's verification
	// policy. They are set here rather than left to a later edit of
	// installation.yaml because the release staged during init is verified
	// against them too -- a policy that only took effect from the second
	// release would be a policy with a hole in it.
	RequireSignature bool
	SigningKeys      []string

	// SignatureNotRequired is `--require-signature=false`, which unset is
	// not: unset, a signature is required whenever a key is trusted, given
	// or shipped, and this is the operator saying no (RFC 0052 decision 5).
	// It also turns off trusting the key a release ships.
	SignatureNotRequired bool

	// ApprovedKey is the key the wizard showed for a local bundle, zero
	// when it found none there, and nil when no wizard read the bundle.
	// The stage step refuses any other key: the wizard read the bundle
	// where it is, the stage step reads its own copy, and a key that
	// changed in between, or appeared, is not the one approved. The whole
	// key, because its id is eight bytes whoever makes the key chooses.
	ApprovedKey *ports.ShippedKey

	// Repair re-creates missing directories on an existing installation
	// instead of refusing.
	Repair bool

	// Parameters are `--set name=value` assignments, validated against the
	// release's declarations before anything is created. A typo fails
	// before a directory exists rather than after a deployment is running
	// on a default the operator did not intend.
	Parameters map[string]string

	// SyncTarget and SyncAuthority are `sync.target` and `sync.authority`,
	// checked as `config set` checks them (RFC 0057 §5.5). Sync is still
	// off until `sync.enabled` is set, which can wait for the target's
	// credential to be a secret.
	SyncTarget    string
	SyncAuthority string

	// SyncRecipient is `sync.recipient`, the authority's age recipient
	// this machine's facts are encrypted to (RFC 0057 §5.10).
	SyncRecipient string

	// Source is the credential for the HTTPS server ReleasePath names, from
	// `--source-secret-file` (RFC 0038 decision 12): written as the
	// installation's entry, and stored as its secret.
	Source *InitSource

	// ParameterFiles are the paths `--set-file` read values from, by
	// parameter name. Init reads only Parameters, which already holds the
	// values; these are for the wizard's equivalent command, which prints the
	// flag rather than the value (RFC 0054 decision 9).
	ParameterFiles map[string]string
}

// Init creates a new installation.
//
// It does not start the product: `apply` follows. Separating them means a
// half-finished install leaves a machine with directories and keys, not with a
// partially-running deployment.
func Init(ctx context.Context, d *Deps, opts InitOptions) (Result, error) {
	if err := domain.ValidateProductName(opts.Product); err != nil {
		return Result{}, err
	}
	if err := domain.CheckProfileSelection(opts.Profiles); err != nil {
		return Result{}, err
	}

	exists, err := d.State.InstallationExists(ctx)
	if err != nil {
		return Result{}, err
	}
	if exists && !opts.Repair {
		return Result{}, domain.InstallationError(domain.ErrAlreadyInstalled,
			"an installation already exists at %s", d.Paths.EtcDir).
			WithHint("use `morzer init --repair` to restore missing directories, " +
				"or `morzer update` to install a new release")
	}

	// Before any step writes, so no identity is created on a disk FileVault or
	// BitLocker does not encrypt (RFC 0055 and 0079 decision 5). Again under
	// the lock.
	if err := d.refuseInitOnUnencryptedDisk(ctx, d.State, exists, opts); err != nil {
		return Result{}, err
	}

	// Stored as the verifier reads them. A key with whitespace around it --
	// a trailing newline from `$(cat key.pub)` -- still parses, and kept as
	// typed it could never be matched by `release trust remove`, which trims
	// what it is given. Canonical as `release trust add` stores them, so a
	// minisign key named with its suite is stored bare (RFC 0078 D3). A
	// copy, so the caller's slice is left as it was.
	if len(opts.SigningKeys) > 0 {
		trimmed := make([]string, len(opts.SigningKeys))
		for i, key := range opts.SigningKeys {
			trimmed[i] = canonicalKey(key)
		}
		opts.SigningKeys = trimmed
	}

	// An unsatisfiable policy is refused before anything is created, with
	// the same message Installation.Validate would give later. Discovering
	// it after the directories and the machine key exist would mean
	// unwinding a half-built installation over one missing flag.
	//
	// Only without a release. With one, the release may ship the key, and
	// the stage step is where that is known (RFC 0052 decision 6).
	if opts.RequireSignature && len(opts.SigningKeys) == 0 && opts.ReleasePath == "" {
		return Result{}, domain.Usage(
			"--require-signature needs at least one --signing-key").
			WithHint("no bundle could satisfy the policy otherwise; " +
				"pass the vendor's minisign public key")
	}
	// Parsed as well as counted. A key that does not parse used to pass
	// here and surface at the first update, after the installation it
	// belongs to had been built around it.
	if err := d.checkSigningKeys(opts.SigningKeys); err != nil {
		return Result{}, err
	}
	if err := refuseKeysNoRequiredSignatureTakes(opts, exists); err != nil {
		return Result{}, err
	}
	// And the authority to follow, by the same rules `config set` has, so
	// a malformed one is refused before anything exists.
	var follow domain.Installation
	for _, s := range []struct{ name, value string }{
		{"sync.target", opts.SyncTarget}, {"sync.authority", opts.SyncAuthority},
		{"sync.recipient", opts.SyncRecipient},
	} {
		if s.value == "" {
			continue
		}
		if err := settings[s.name].Apply(ctx, d, &follow, s.value); err != nil {
			return Result{}, err
		}
	}
	opts.SyncTarget, opts.SyncAuthority = follow.Sync.Target, follow.Sync.Authority.String()
	opts.SyncRecipient = follow.Sync.Recipient

	// A parameter can only be checked against a release that declares it,
	// and the whole value of declaring one is that setting it wrong is
	// caught. Accepting `--set` unverified would be a free-form map with a
	// flag in front of it.
	if len(opts.Parameters) > 0 && opts.ReleasePath == "" {
		return Result{}, domain.Usage("--set needs a release to validate against").
			WithHint("pass --release <bundle>, whose manifest declares which " +
				"parameters exist and what they accept")
	}
	// And --runtime, which names one of the runtimes a release declares.
	if opts.Runtime != "" && opts.ReleasePath == "" {
		return Result{}, domain.Usage("--runtime needs a release, whose manifest declares the runtimes").
			WithHint("pass --release <bundle> with it, or leave --runtime for `update`'s release to decide")
	}

	// A repair over secret state that already has a recovery recipient has
	// made this choice, and the step that adds one has nothing to do. Asking
	// again made `doctor`'s `init --repair` remedy fail as printed. Secret
	// state without one still needs the operator to say so out loud.
	keepsRecipient := exists && opts.Repair && d.hasRecoveryRecipient(ctx)
	if !opts.NoRecoveryKey && opts.RecoveryRecipient == "" && !keepsRecipient {
		return Result{}, domain.Usage("a recovery recipient is required").
			WithHint("pass --recovery-recipient <age1...>, or --no-recovery-recipient " +
				"if you accept that losing this machine means losing its secrets")
	}
	if opts.RecoveryRecipient != "" {
		// Validated before anything is created: an unusable key
		// discovered after the identity exists would leave a
		// half-configured installation.
		if err := d.Secrets.ValidateRecipient(opts.RecoveryRecipient); err != nil {
			return Result{}, err
		}
	}
	if err := d.checkInitSuite(ctx, opts); err != nil {
		return Result{}, err
	}

	// A repair carries its installation's runtime (decision 3). One naming
	// another would stage and place the release for that runtime under a
	// record of the old one, so it is refused before anything changes.
	if opts.Repair && opts.Runtime != "" && exists {
		existing, err := d.State.LoadInstallation(ctx)
		if err != nil {
			return Result{}, err
		}
		if have := existing.RuntimeName(); opts.Runtime != have {
			return Result{}, domain.Usage("this installation runs on the %s runtime, and a repair keeps it", have).
				WithHint("leave out --runtime, or pass --runtime %s", have)
		}
	}

	// The engine too, for a user installation: on the system's, it would
	// share its project with the system's installation (RFC 0023 row 32).
	// Asked of the runtime the installation will run on: the one --runtime
	// names, the one a repair's installation records and the command was
	// wired with, or with no release the default. A release that leaves
	// the choice to itself is known once it is staged, and asked then,
	// before the installation is written; the CLI names it first.
	if opts.Runtime != "" {
		if err := d.useRuntime(opts.Runtime); err != nil {
			return Result{}, err
		}
	}
	if runtimeKnownUpFront(opts) {
		if err := d.refuseUnfitRuntime(ctx); err != nil {
			return Result{}, err
		}
		if err := d.refuseAnotherTree(ctx); err != nil {
			return Result{}, err
		}
	}

	// The schedule too, and for the same reason: systemd refusing it would
	// surface at unit installation, after everything before it was built.
	// Shape first, so a value with a line break is refused as one rather
	// than handed to a parser.
	if schedule := strings.TrimSpace(opts.BackupSchedule); schedule != "" {
		if err := domain.ValidateBackupSchedule(schedule); err != nil {
			return Result{}, err
		}
		if err := d.checkSchedule(ctx, schedule); err != nil {
			return Result{}, err
		}
	}

	// A plan validates the bundle here, and warns about it, from the bundle
	// at its source -- because the copy inside stepStageRelease is the staged
	// one and a plan stages nothing.
	//
	// Deliberately not moved out of the step for the real path. There it
	// reads the bundle *after* verification, and a bundle whose signature
	// does not check out should not have produced advice about its fields
	// on the way to being refused. A plan has no verified copy to read and
	// is already a statement about the source (RFC 0001 decision 12), so
	// the two paths read different copies for the same reason.
	//
	// Refused here rather than inside a step, so it is a refusal with nothing
	// started: exit 2 naming the manifest, not exit 11 with the reason buried
	// in a compensated operation record. `refuseRuntimeOptionChange` is here
	// for the same reason.
	//
	// `validated` travels to the plan's own output. A plan that could not
	// check the bundle and does not say so is indistinguishable from one that
	// checked it and found nothing wrong.
	//
	// It says *manifest*, deliberately, and not *release*. `stage-release`
	// also verifies the resolved digest against the configured signature
	// policy, and a plan does not: claiming the release was validated would
	// promise a check that only the operation makes.
	// Before anything is created, so a machine without sops, or without its
	// runtime's tools, is refused with what it lacks rather than six steps in
	// with state that a rollback leaves behind (#486). The one exception is a
	// Mac's: VarDir and the manager directory the docker CLI is settled into,
	// created first when missing, since the checks settle the CLI there.
	if !opts.DryRun {
		if err := d.createEngineDirs(); err != nil {
			return Result{}, err
		}
	}
	report := preflight.NewRunner(d.Bus).Run(ctx, d.initToolChecks(ctx, opts))
	if err := interrupted(ctx); err != nil {
		return Result{}, err
	}
	// The runner stops at a deadline, and checks it never ran did not pass.
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Result{}, domain.Preflight(ctx.Err(), "the tool checks did not finish in time").
			WithHint("run `morzer doctor` to see which tool is slow to answer")
	}
	if err := report.Err(); err != nil {
		return Result{}, err
	}

	validated := false
	if opts.DryRun && opts.ReleasePath != "" {
		var err error
		if validated, err = d.checkPlannedRelease(ctx, opts.ReleasePath, opts.Parameters, opts.Profiles, d.requestedRuntime(ctx, opts)); err != nil {
			return Result{}, err
		}
	}

	// A repair verifies against the policy of the installation it finds
	// (RFC 0052 decision 15), which the stage step reads under the lock: a
	// key removed while the repair waited for it is not trusted.
	trust := initTrust(opts, nil)
	if exists {
		trust = releaseTrust{repair: true}
	}

	// A plan reads the key a local bundle ships, as the wizard does, and
	// refuses what the stage step would. It does not fetch a remote one.
	//
	// shortcut: a plan of an archive extracts it twice, here and in
	// checkPlannedRelease; share one copy if plans of large archives slow.
	var planned ports.ShippedKey
	if opts.DryRun && opts.ReleasePath != "" && trust.shipped {
		key, local, err := d.LocalShippedKey(ctx, opts.ReleasePath)
		if err == nil && local {
			err = checkFirstUseKey(key, opts)
		}
		if err != nil {
			return Result{}, err
		}
		switch {
		case !local:
			trust.plan = "trust the key the release ships, if it ships one: it is printed when the release is fetched"
		case key.Key != "":
			planned = key
			trust.plan = fmt.Sprintf("trust the key it ships, %s (%s)", key.ID, key.Key)
		}
	}

	opID := d.newOpID()

	op := engine.Operation{
		ID:          opID,
		Type:        domain.OpTypeInit,
		Description: "initialise " + opts.Product,
		Steps:       initSteps(d, opts, trust),
		Flags:       initFlags(opts),
	}

	var result engine.Result
	runErr := d.withLock(ctx, opID, domain.OpTypeInit, opts.Options, func(ctx context.Context) error {
		// Asked again once the lock is held, as every command that takes
		// it is, so an init that waited behind another is asked about the
		// engine it is about to use. A runtime the staged release chooses
		// is asked when the installation is written instead.
		if runtimeKnownUpFront(opts) {
			if err := d.refuseUnfitRuntime(ctx); err != nil {
				return err
			}
		}
		// Under the lock, a repair's setting as it stands now: a `config
		// set` that withdrew it while this waited is honoured.
		if !opts.DryRun {
			stillExists, err := d.State.InstallationExists(ctx)
			if err != nil {
				return err
			}
			if err := d.refuseInitOnUnencryptedDisk(ctx, d.State, stillExists, opts); err != nil {
				return err
			}
			// A repair that saw an installation creates one if it was
			// removed while this waited.
			if err := refuseKeysNoRequiredSignatureTakes(opts, stillExists); err != nil {
				return err
			}
			if err := d.checkInitSuite(ctx, opts); err != nil {
				return err
			}
		}
		var err error
		result, err = d.Engine.Run(ctx, op, d.engineOptions(opts.Options, "", nil))
		return err
	})

	out := Result{Record: result.Record}
	if runErr != nil {
		return out, runErr
	}

	// A plan populated no state, so there is no installation to read: every
	// step reported what it would do and none of them ran. Reading engine
	// state anyway is what printed "installation  created for " -- two empty
	// slots and a creation claimed in the past tense, directly beneath the
	// line saying nothing was changed.
	//
	// The product was never unknown. The CLI resolves it before the
	// operation, from --product or from the manifest at the bundle's source,
	// because every managed path derives from it -- so it arrives here in
	// opts and the plan can say whose installation it is describing.
	if opts.DryRun {
		out.Summary = fmt.Sprintf("would %s an installation for %s",
			initVerb(opts, "create", "repair"), opts.Product)
		data := map[string]any{
			"installation_id":    "",
			"product":            opts.Product,
			"etc_dir":            d.Paths.EtcDir,
			"manifest_validated": validated,
		}
		addTrustedKey(data, planned)
		out.Data = data
		return out, nil
	}

	inst := engine.MustGet[domain.Installation](result.State, engine.KeyInstallation)
	out.Summary = fmt.Sprintf("installation %s %s for %s",
		inst.ID, initVerb(opts, "created", "repaired"), inst.Product)
	data := map[string]any{
		"installation_id": inst.ID,
		"product":         inst.Product,
		"etc_dir":         d.Paths.EtcDir,
	}
	addTrustedKey(data, engine.MustGet[ports.ShippedKey](result.State, keyTrustedKey))
	out.Data = data
	return out, nil
}

// addTrustedKey reports the key a first use trusted, or would trust, from the
// release (RFC 0052 decision 9). Nothing when it trusted none.
func addTrustedKey(data map[string]any, key ports.ShippedKey) {
	if key.Key == "" {
		return
	}
	data["trusted_key"] = key.Key
	data["trusted_key_id"] = key.ID
	data["trusted_key_source"] = trustedKeySource
}

// initVerb names what this run of `init` is doing.
//
// `--repair` restores an installation that already exists, and the summary said
// "created" for it on both paths -- a claim an operator could act on, since a
// repair on the wrong machine and a first install differ in exactly what this
// line is reporting. The plan half was worse than the operation's: it said
// "would create" beside an empty installation id for a record that was already
// there.
func initVerb(opts InitOptions, create, repair string) string {
	if opts.Repair {
		return repair
	}
	return create
}

func initFlags(opts InitOptions) map[string]string {
	flags := map[string]string{}
	if opts.NoRecoveryKey {
		// Recorded because it is the choice most likely to be regretted
		// during a recovery, and the journal is where that gets traced.
		flags["no_recovery_recipient"] = "true"
	}
	if opts.Repair {
		flags["repair"] = "true"
	}
	if opts.AllowUnencryptedDisk {
		// A downgrade, journalled as `config set` journals it.
		flags["allow_unencrypted_disk"] = "true"
	}
	if len(flags) == 0 {
		return nil
	}
	return flags
}

func initSteps(d *Deps, opts InitOptions, trust releaseTrust) []engine.Step {
	steps := []engine.Step{
		stepCreateDirectories(d),
		stepCreateIdentity(d, opts.Suite),
		// Before the installation is written, because the write records
		// the public half. The other order would leave state claiming
		// no key on a machine that has one.
		stepCreateSigningKey(d, opts.Repair),
	}

	// Staging puts the bundle on disk and the release into the engine's
	// state, and it runs *before* the installation is written.
	//
	// That order used to be the other way round, and the reason it changed
	// is worth keeping: the installation records which runtime it is fixed
	// to, and the only place that fact exists is the release's manifest. A
	// write that ran first could not read it, so every installation recorded
	// an empty runtime -- which `Installation.RuntimeName` reads as the
	// legacy one, quietly resolving a release declared for another runtime
	// against the wrong adapter.
	//
	// Nothing is lost by the swap. The old order was justified by a `--set`
	// the manifest does not declare failing during staging, so the engine
	// unwound the installation the previous step had written; staging first
	// means there is no installation to unwind, which is the same outcome
	// reached earlier.
	if opts.ReleasePath != "" {
		steps = append(steps, stepStageRelease(d, opts, trust))
	}

	steps = append(steps, stepWriteInstallation(d, opts))

	if opts.ReleasePath != "" {
		// Ingest reads the release back out of engine state, because
		// this list is built before anything has been resolved.
		steps = append(steps, stepIngestImages(d, stagedRelease()))
	}

	steps = append(steps, stepInitSecrets(d, opts))
	if opts.Source != nil {
		steps = append(steps, stepStoreSourceCredential(d, opts.Source))
	}
	steps = append(steps, stepAddRecoveryRecipient(d, opts))

	if opts.InstallUnits {
		// EnableAll, unlike the reconciliation, and the pair is the
		// whole of RFC 0030 row 1. `init` has nothing to overrule;
		// `init --repair` is a command somebody runs *because* they
		// found this machine wrong, so reversing a `systemctl disable`
		// is a legitimate thing for it to do -- and the only place it
		// happens.
		steps = append(steps, stepInstallUnits(d, opts.Product, ports.EnableAll))
	}
	return steps
}

// stepCreateDirectories builds the managed layout with the right permissions.
func stepCreateDirectories(d *Deps) engine.Step {
	return engine.Step{
		ID:          "create-directories",
		Description: "create system directories",
		Idempotent:  true,
		OnFailure:   engine.Abort,
		Timeout:     time.Minute,
		Check: func(ctx context.Context, st *engine.State) (bool, error) {
			for _, dir := range d.withSecretsDirMode(d.Paths.ManagedDirs()) {
				info, err := os.Stat(dir.Path)
				if err != nil || !info.IsDir() {
					return false, nil
				}
				if uint32(info.Mode().Perm()) != dir.Mode {
					return false, nil
				}
			}
			return true, nil
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			for _, dir := range d.withSecretsDirMode(d.Paths.ManagedDirs()) {
				// MkdirExact, not MkdirAll: the modes are a
				// security property. The 0700 secret directory
				// created under a permissive umask would be a
				// 0755 secret directory.
				if err := atomicfs.MkdirExact(dir.Path, os.FileMode(dir.Mode)); err != nil {
					return err
				}
			}
			st.Detail("%d directories", len(d.Paths.ManagedDirs()))
			return nil
		},
	}
}

// stepCreateIdentity generates the machine's age key, in suite, or X25519 when
// suite is empty. An identity already at the path is kept, whatever its suite;
// init and import refuse one of another suite before anything is created.
//
// Not compensable on purpose: deleting an identity is how secret state becomes
// permanently unreadable, and a compensation that did it automatically would
// be a footgun aimed at the one file that cannot be regenerated.
func stepCreateIdentity(d *Deps, suite agecrypt.Suite) engine.Step {
	if suite == "" {
		suite = agecrypt.SuiteX25519
	}
	return engine.Step{
		ID:          "create-identity",
		Description: "create machine age identity",
		Idempotent:  true,
		OnFailure:   engine.Abort,
		Timeout:     time.Minute,
		Check: func(ctx context.Context, st *engine.State) (bool, error) {
			return atomicfs.Exists(d.Paths.AgeIdentityFile())
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			pub, err := d.Secrets.EnsureIdentity(ctx, string(suite))
			if err != nil {
				return err
			}
			st.Detail("public key %s", pub)
			return nil
		},
		Verify: func(ctx context.Context, st *engine.State) error {
			ok, detail, err := atomicfs.CheckMode(d.Paths.AgeIdentityFile(), 0o400)
			if err != nil {
				return err
			}
			if !ok {
				return domain.SecretsError(nil,
					"the age identity at %s is not 0400: %s", d.Paths.AgeIdentityFile(), detail)
			}
			return nil
		},
	}
}

// checkInitSuite holds init to one suite before anything is created (RFC 0077
// §5.4, log E4 and E5). The machine key's suite is the one --suite names, or
// that of an identity create-identity keeps, or X25519. An identity of another
// suite than --suite names is refused rather than kept under a flag that said
// otherwise, and so is a recovery recipient of another suite than the machine
// key's: add-recovery-recipient would refuse the mixed set after the identity
// exists (log, E4 of P1). A key's shape never chooses the suite.
//
// Asked before the lock and again under it, since a command this one waited
// behind can have made an identity (log, P2 review). The probe follows the
// suite init ends with, asked for or kept.
func (d *Deps) checkInitSuite(ctx context.Context, opts InitOptions) error {
	pub, _ := d.Secrets.IdentityPublicKey(ctx)
	machine, kept, err := InitMachineSuite(pub, d.Paths.AgeIdentityFile(), opts.Suite)
	if err != nil {
		return err
	}
	if opts.RecoveryRecipient != "" {
		if err := d.checkRecoverySuite(machine, kept, opts, opts.RecoveryRecipient); err != nil {
			return err
		}
	}
	return CheckSOPSForSuite(ctx, d, machine)
}

// InitMachineSuite is the suite of the machine key init keeps or mints, given
// identity, the public key of the identity at path, empty when none parses:
// that identity's, else the one asked for, or X25519. An identity of another
// suite than asked is refused, since init keeps the identity it finds.
// Exported for the wizard, which settles it before it writes a recovery key.
func InitMachineSuite(identity, path string, asked agecrypt.Suite) (suite agecrypt.Suite, kept bool, err error) {
	suite = asked
	if suite == "" {
		suite = agecrypt.SuiteX25519
	}
	_, own, err := agecrypt.ParseRecipient(identity)
	if err != nil {
		return suite, false, nil
	}
	if asked != "" && own != asked {
		return "", false, domain.Usage("--suite %s asks for a machine key of %s, and the identity at %s is %s",
			SuiteFlag(asked), asked, path, own).
			WithHint("init keeps the identity it finds; leave out --suite to keep it, " +
				"or move it aside so init mints one")
	}
	return own, true, nil
}

// checkRecoverySuite refuses a recovery recipient of another suite than the
// machine key's.
func (d *Deps) checkRecoverySuite(machine agecrypt.Suite, kept bool, opts InitOptions, recipient string) error {
	_, recovery, err := agecrypt.ParseRecipient(recipient)
	if err != nil || recovery == machine {
		return err
	}
	refusal := domain.Usage("the recovery recipient is %s and this machine's age key is %s; "+
		"one set of recipients holds keys of one suite", recovery, machine)
	switch {
	case kept:
		return refusal.WithHint("pass a recovery key of the identity's suite, or move the identity at %s "+
			"aside so init mints one", d.Paths.AgeIdentityFile())
	case opts.Suite == "":
		return refusal.WithHint("pass --suite hybrid to start a hybrid installation, or an X25519 recovery key, " +
			"such as one `morzer secret recipients generate-recovery-key` makes")
	default:
		return refusal.WithHint("pass a %s recovery key, such as one "+
			"`morzer secret recipients generate-recovery-key --suite %s` makes", machine, SuiteFlag(machine))
	}
}

// CheckSOPSForSuite refuses a hybrid suite on a host whose sops fails the
// probe, before anything is created (RFC 0077 §5.3, log E5): init's and the
// wizard's, before it writes a recovery key, and a hybrid import's. A store
// that does not write with sops has nothing to probe.
func CheckSOPSForSuite(ctx context.Context, d *Deps, suite agecrypt.Suite) error {
	prober, ok := d.Secrets.(ports.SOPSProber)
	if suite != agecrypt.SuiteHybrid || !ok {
		return nil
	}
	if probe := prober.ProbeHybrid(ctx); !probe.Verified {
		return domain.IncompatibleError(nil, "this host's sops does not round-trip a hybrid age key: %s",
			probe.Problem).
			WithHint("install sops %s or later, the version hybrid age keys are tested with", sopsFloor)
	}
	return nil
}

// suiteFlags is what --suite takes (RFC 0077 decision 7, log E4).
var suiteFlags = map[string]agecrypt.Suite{"x25519": agecrypt.SuiteX25519, "hybrid": agecrypt.SuiteHybrid}

// ParseSuite reads a --suite value.
func ParseSuite(v string) (agecrypt.Suite, error) {
	if s, ok := suiteFlags[v]; ok {
		return s, nil
	}
	return "", domain.Usage("--suite takes x25519 or hybrid, not %q", v)
}

// SuiteFlag is the --suite value naming s.
func SuiteFlag(s agecrypt.Suite) string {
	for flag, suite := range suiteFlags {
		if suite == s {
			return flag
		}
	}
	return string(s)
}

// stepCreateSigningKey mints the machine's signing identity.
//
// Beside stepCreateIdentity and not inside it: one key encrypts and one signs,
// they live in different directories, and a step that did both would report a
// single outcome for two things that fail for different reasons.
//
// Not compensable, for the same reason the age identity is not. Deleting a
// signing key is not as catastrophic -- old signatures stay verifiable against
// the recorded public key, and only the ability to make new ones is lost (RFC
// 0028 decision 7) -- but a compensation that removed it would still be
// automatic destruction of key material in response to an unrelated failure
// later in the operation.
//
// Idempotent through the port: EnsureKey reads before it mints, so this step
// running a second time on a machine that already signed returns the same key
// rather than orphaning every artifact that machine has emitted.
//
// The ML-DSA-65 key is minted here too (RFC 0078 decision 45), except by a
// repair: pqKeyForInit says when.
func stepCreateSigningKey(d *Deps, repair bool) engine.Step {
	return engine.Step{
		ID:          "create-signing-key",
		Description: "create machine signing key",
		Idempotent:  true,
		OnFailure:   engine.Abort,
		Timeout:     time.Minute,
		Check: func(ctx context.Context, st *engine.State) (bool, error) {
			// No signer configured is "nothing to do", not a
			// failure. A build or a test that signs nothing must
			// still be able to create an installation -- and an
			// installation without a signing key is a state this
			// design already has to support, because every machine
			// that reaches schema 6 by migration is in it (RFC 0028
			// decision 9). Refusing here would make the absent case
			// unreachable through the one path that creates it.
			if d.Signer == nil {
				return true, nil
			}

			// Deliberately *not* "the key file exists". Execute is
			// what publishes the public key for the installation
			// record, so skipping it on file-existence alone left
			// `init --repair` unable to record a key that is on
			// disk and missing from state -- which is exactly the
			// state `doctor` reports with the remedy "run `morzer
			// init --repair` to record it". The remedy did not
			// work, and the warning survived the repair.
			//
			// EnsureKey reads before it mints, so running Execute
			// against an existing key is safe and returns that
			// same key. Never reporting done is the simpler
			// correct answer than a Check that has to know what
			// state records.
			return false, nil
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			// Asked before any key is written. A rotation waiting for
			// --resume owns the record and the key files: a key minted
			// here for a lost one would be neither the key it retires
			// nor the one it moves into place.
			if repair {
				rotating, err := d.latestResumable(ctx, domain.OpTypeRotateSigningKey)
				if err != nil {
					return err
				}
				if rotating != nil {
					st.Detail("kept: rotation %s waits for --resume", rotating.ID)
					return nil
				}
			}
			key, err := d.Signer.EnsureKey(ctx)
			if err != nil {
				return err
			}
			// Into engine state so stepWriteInstallation records it,
			// rather than each of them asking the port separately
			// and risking two answers.
			st.Set(engine.KeySigningKey, key.Line)
			pq, err := d.pqKeyForInit(ctx, repair)
			if err != nil {
				return err
			}
			if pq.Suite == "" {
				st.Detail("key %s", key.KeyID)
				return nil
			}
			st.Set(engine.KeyPQSigningKey, pq.String())
			st.Detail("key %s, and %s key %s", key.KeyID, pq.Suite, pq.ID())
			return nil
		},
		Verify: func(ctx context.Context, st *engine.State) error {
			// Nothing written: no signer, or a rotation keeps the keys.
			if d.Signer == nil || engine.MustGet[string](st, engine.KeySigningKey) == "" {
				return nil
			}
			files := []string{d.Paths.SigningKeyFile()}
			if engine.MustGet[string](st, engine.KeyPQSigningKey) != "" {
				files = append(files, d.Paths.SigningKeyPQFile())
			}
			for _, file := range files {
				ok, detail, err := atomicfs.CheckMode(file, 0o400)
				if err != nil {
					return err
				}
				if !ok {
					return domain.SecretsError(nil,
						"the signing key at %s is not 0400: %s", file, detail)
				}
			}
			return nil
		},
	}
}

// pqKeyForInit is the machine's ML-DSA key for init to record: the one on
// disk, or one minted now. A repair of an installation that exists records the
// key on disk and mints none: minting would change the record outside the
// rotation, which is what `doctor` names to a machine without one, and which
// also retires a recorded key whose file is gone rather than forget it (RFC
// 0078 decision 45). The zero key when there is none to record.
func (d *Deps) pqKeyForInit(ctx context.Context, repair bool) (domain.PublicKey, error) {
	if d.SuiteSigner == nil {
		return domain.PublicKey{}, nil
	}
	keys, err := d.SuiteSigner.PublicKeys(ctx)
	switch {
	case err == nil:
		return keys[0], nil
	case !errors.Is(err, domain.ErrNoSigningKey):
		return domain.PublicKey{}, err
	}
	if repair {
		exists, err := d.State.InstallationExists(ctx)
		if err != nil || exists {
			return domain.PublicKey{}, err
		}
	}
	minter, ok := d.SuiteSigner.(ports.SuiteKeyRotator)
	if !ok {
		return domain.PublicKey{}, nil
	}
	return minter.Mint(ctx)
}

// RefuseInitOnUnencryptedDisk is init's disk-encryption gate for what runs before
// Init and writes: the wizard, which can write a recovery key. It reads the
// installation in st, which is the one for the product the wizard chose, and
// not always d.State's.
func RefuseInitOnUnencryptedDisk(ctx context.Context, d *Deps, st ports.StateStore, opts InitOptions) error {
	if d.DiskEncrypted == nil {
		return nil
	}
	exists, err := st.InstallationExists(ctx)
	if err != nil {
		return err
	}
	return d.refuseInitOnUnencryptedDisk(ctx, st, exists, opts)
}

// refuseInitOnUnencryptedDisk is the disk-encryption gate for init. A repair is held
// to what its installation set, unless the flag says otherwise; a first init has
// only the flag.
func (d *Deps) refuseInitOnUnencryptedDisk(ctx context.Context, st ports.StateStore, exists bool, opts InitOptions) error {
	allowed := opts.AllowUnencryptedDisk
	if exists && !allowed {
		if inst, err := st.LoadInstallation(ctx); err == nil {
			allowed = inst.Policy.AllowUnencryptedDisk
		}
	}
	return d.refuseUnencryptedDisk(ctx, allowed, allowDiskByFlag)
}

// keyInstallationExisted is whether write-installation found an installation
// already there, which its compensation leaves.
const keyInstallationExisted = "installation-existed"

// keyReleaseDirExisted is whether a repair's stage-release found the release's
// directory already there, which its compensation leaves.
const keyReleaseDirExisted = "release-dir-existed"

// keyReplacedRelease is the current release, in another directory, that a
// repair's stage-release replaced, which its compensation makes current again.
const keyReplacedRelease = "replaced-release"

// keyReplacedInstallation is the installation a repair's write-installation
// replaced, which its compensation saves back.
const keyReplacedInstallation = "replaced-installation"

// stepWriteInstallation writes installation.yaml and the state file.
func stepWriteInstallation(d *Deps, opts InitOptions) engine.Step {
	return engine.Step{
		ID:          "write-installation",
		Description: "write installation configuration",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			existed, err := d.State.InstallationExists(ctx)
			if err != nil {
				return err
			}
			st.Set(keyInstallationExisted, existed)
			if existed {
				if replaced, err := d.State.LoadInstallation(ctx); err == nil {
					st.Set(keyReplacedInstallation, replaced)
				}
			}
			inst, err := d.buildInstallation(ctx, st, opts)
			if err != nil {
				return err
			}
			st.Set(engine.KeyInstallation, inst)

			return d.saveInstallation(ctx, inst)
		},
		// Only what this step created is removed. A repair finds the
		// installation there, and one it refused, a selection the release
		// will not run included, removed the installation it was asked to
		// repair. What a repair replaced is saved back instead, as
		// stage-release makes the release it replaced current again, so
		// the two still agree.
		Compensate: func(ctx context.Context, st *engine.State) error {
			existed, known := st.Get(keyInstallationExisted)
			if was, ok := existed.(bool); !known || !ok || was {
				if replaced, ok := st.Get(keyReplacedInstallation); ok {
					if inst, ok := replaced.(domain.Installation); ok {
						return d.saveInstallation(ctx, inst)
					}
				}
				return nil
			}
			_ = os.Remove(d.Paths.InstallationFile())
			_ = os.Remove(d.Paths.InstallationState())
			return nil
		},
	}
}

// buildInstallation constructs the installation, reusing the existing ID on a
// repair.
//
// Regenerating the ID would be silently destructive: backups are stamped with
// it, and restore checks against it, so a new ID would make every existing
// backup look like it belongs to a different machine.
func (d *Deps) buildInstallation(ctx context.Context, st *engine.State, opts InitOptions) (domain.Installation, error) {
	// Trimmed once, here, because both branches below store it and the
	// validator refuses what it is given rather than a tidied copy. An
	// untrimmed value means the guard checked one string and the unit file
	// received another; a whitespace-only one is *non-empty*, so it slips
	// past the supervisor's fallback to the nightly default and renders an
	// `OnCalendar=` with nothing after it. `config set` has always trimmed.
	backupSchedule := strings.TrimSpace(opts.BackupSchedule)

	inst := domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion,
		Product:       opts.Product,
		CreatedAt:     domain.NewTime(d.now()),
		Mode:          opts.Mode,
		Profiles:      opts.Profiles,
		Domains:       opts.Domains,
		Policy:        domain.DefaultPolicy(),
		Parameters:    opts.Parameters,
		Sync: domain.SyncConfig{
			Target: opts.SyncTarget, Authority: domain.ParseAuthorityKeys(opts.SyncAuthority), Recipient: opts.SyncRecipient,
		},
	}
	if opts.Source != nil {
		inst.Sources.HTTPS = []domain.HTTPSSource{opts.Source.Entry}
	}
	runtime, err := d.runtimeForNewInstallation(ctx, st, opts)
	if err != nil {
		return domain.Installation{}, err
	}
	if err := d.useRuntime(runtime); err != nil {
		return domain.Installation{}, err
	}
	if !runtimeKnownUpFront(opts) {
		if err := d.refuseUnfitRuntime(ctx); err != nil {
			return domain.Installation{}, err
		}
		if err := d.refuseAnotherTree(ctx); err != nil {
			return domain.Installation{}, err
		}
	}
	inst.Runtime = runtime
	// Checked against the staged release and kept in its layering order, as
	// `config set` stores it (RFC 0053 decisions 3 and 15). Until now a
	// selection was recorded unchecked and refused by the first `apply`;
	// refused here, no installation state is written.
	if rel, ok := st.Get(engine.KeyRelease); ok {
		if r, ok := rel.(domain.Release); ok {
			if len(inst.Profiles) > 0 {
				if inst.Profiles, err = r.Selection(inst.RuntimeName(), inst.Profiles, d.platform()); err != nil {
					return domain.Installation{}, err
				}
			}
			// Before any state is written, as the selection is
			// (RFC 0075 decision 4).
			if err := d.refuseUnrunnableBootSteps(r, inst.Profiles); err != nil {
				return domain.Installation{}, err
			}
		}
	}
	// What the runtime was told, recorded beside which runtime it is. These
	// name the volumes, so a later release that changes them is a release
	// pointing this deployment at storage it has never written to -- and the
	// refusal that catches it needs a baseline, which is this.
	//
	// An empty map when the release declared none, never nil: empty is the
	// claim "nothing was declared", which is a fact about this installation,
	// and nil means "created before schema 10", which is a fact about the
	// manager that wrote it.
	inst.RuntimeOptions = runtimeOptionsFor(st, runtime)

	// What the stage step verified against, so the release staged during
	// init and every one after it are held to the same policy. A key the
	// release shipped and the stage step trusted replaces none, and is
	// required (RFC 0052 decision 1).
	trust := initTrust(opts, nil)
	inst.Policy.RequireSignature = trust.required
	inst.Policy.SigningKeys = trust.keys
	if shipped := engine.MustGet[ports.ShippedKey](st, keyTrustedKey); shipped.Key != "" {
		inst.Policy.RequireSignature = true
		inst.Policy.SigningKeys = []string{shipped.Key}
	}
	inst.Policy.BackupSchedule = backupSchedule

	// The key the minting step just produced, so state records what is
	// actually on disk rather than what a second call to the port would
	// return. Empty when this init did not mint one, which is why the
	// repair branch below preserves whatever was already recorded.
	if key := engine.MustGet[string](st, engine.KeySigningKey); key != "" {
		inst.Signing.PublicKey = key
	}
	inst.Signing.PQKey = engine.MustGet[string](st, engine.KeyPQSigningKey)

	salt, err := newAttestationSalt()
	if err != nil {
		return domain.Installation{}, err
	}
	inst.AttestationSalt = salt

	inst.Policy.AllowUnencryptedDisk = opts.AllowUnencryptedDisk
	if existing, err := d.State.LoadInstallation(ctx); err == nil && existing.ID != "" {
		inst.ID = existing.ID
		inst.CreatedAt = existing.CreatedAt

		// The runtime is carried, never rebuilt (RFC 0023 decision 3).
		//
		// Rebuilding it from the release looks harmless and is the
		// transition the decision forbids, arriving by the back door: a
		// vendor who moved from one runtime to another between releases
		// would have `init --repair` silently re-point an installation
		// whose volumes and image references belong to the old one.
		// Carried even when empty, because empty is what a machine
		// created before schema 9 records and rewriting it would erase
		// the difference between "predates the field" and "chose this".
		inst.Runtime = existing.Runtime

		// And what it was told, carried for the same reason and with a
		// sharper consequence. Rebuilding the options from the release
		// during a repair would adopt a renamed project in the one
		// command an operator runs *because* something is already
		// wrong, and the deployment would come up against empty
		// volumes with the real ones still on the disk.
		inst.RuntimeOptions = existing.RuntimeOptions

		// A repair keeps the signing identity and the salt. Both are
		// carried rather than regenerated for the same reason the
		// installation id is: re-minting the salt breaks the digest
		// chain on the machine that most needs it, and re-recording a
		// key would let `init --repair` disagree with the key file
		// this run did not touch.
		//
		// PreviousKeys always, PublicKey only when this run did not
		// mint -- an operator repairing a machine whose key file was
		// lost gets the new key recorded, not the stale one. The stale
		// one is retired as `repair` rather than forgotten, so what it
		// signed still verifies as a predecessor's.
		inst.Signing.PreviousKeys = existing.Signing.PreviousKeys
		if inst.Signing.PublicKey == "" {
			inst.Signing.PublicKey = existing.Signing.PublicKey
		}
		if inst.Signing.PQKey == "" {
			inst.Signing.PQKey = existing.Signing.PQKey
		}
		inst.Signing = inst.Signing.RetireReplaced(existing.Signing, domain.NewTime(d.now()))
		// A rotation waiting for --resume recorded the keys it staged,
		// and the keys on disk are the ones it retires: recorded here,
		// they would sit under the staged keys the resume moves into
		// place.
		rotating, err := d.latestResumable(ctx, domain.OpTypeRotateSigningKey)
		if err != nil {
			return domain.Installation{}, err
		}
		if rotating != nil {
			inst.Signing = existing.Signing
		}
		if existing.AttestationSalt != "" {
			inst.AttestationSalt = existing.AttestationSalt
		}
		// A repair is not a start: an operator repairing a machine they
		// stopped still wants it down until `morzer start` (RFC 0040).
		inst.Stopped = existing.Stopped
		// A floor only a named operation raises, and nothing routine
		// lowers (RFC 0076 §5.3): a repair is routine.
		inst.Crypto = existing.Crypto
		// Values a document left for a staged release, which the next
		// update takes (RFC 0058): a record, not this command's to drop.
		inst.Pending = existing.Pending
		if len(opts.Profiles) == 0 {
			inst.Profiles = existing.Profiles
		}
		if len(opts.Domains) == 0 {
			inst.Domains = existing.Domains
		}
		inst.Policy = existing.Policy
		// Carried, and the flag can only add to it: a repair that passes
		// it means to allow what the record may not have.
		inst.Policy.AllowUnencryptedDisk = existing.Policy.AllowUnencryptedDisk || opts.AllowUnencryptedDisk
		if backupSchedule != "" {
			// The one field of Policy this command can set, so it
			// outranks the carried block when it was given -- the
			// same rule as Profile and Domains above. Tested on the
			// trimmed value, so `--backup-schedule "   "` is "not
			// given" rather than an instruction to blank the window
			// an operator already had.
			inst.Policy.BackupSchedule = backupSchedule
		}

		// Everything an operator arranged *after* `init`, carried
		// because this command did not create it and has no business
		// removing it.
		//
		// It used to rebuild all three from a fresh struct, so a repair
		// -- run precisely because something was already wrong --
		// silently dropped the backup targets, the notification targets
		// and the update channel. An operator found out at the next
		// backup, during a recovery, or never. `--repair` re-creates a
		// layout; it is not a second `init`, and the fields below are the
		// difference.
		inst.Update = existing.Update
		inst.Notify = existing.Notify
		inst.Backup = existing.Backup
		inst.Sources = existing.Sources

		// And the authority this machine follows, with its serials. The
		// flags outrank it when given, as --backup-schedule outranks the
		// carried Policy, and a new authority clears the serials, as
		// `config set sync.authority` does (RFC 0057 decision 27).
		target, authority, recipient := inst.Sync.Target, inst.Sync.Authority, inst.Sync.Recipient
		inst.Sync = existing.Sync
		if target != "" {
			inst.Sync.Target = target
		}
		if recipient != "" && recipient != existing.Sync.Recipient {
			inst.Sync.Recipient, inst.Sync.Facts = recipient, nil
		}
		if len(authority) > 0 {
			repinAuthority(&inst.Sync, authority)
		}

		// A repair inherits the mode rather than resetting it. `init
		// --repair` on a sandbox is re-creating directories, not
		// deciding what the machine is for -- and the state store
		// refuses the change anyway, so without this an operator
		// repairing a sandbox would meet a refusal about modes when
		// they asked about a missing directory.
		if opts.Mode == "" {
			inst.Mode = existing.Mode
		}
	} else {
		inst.ID = newInstallationID(d.now())
	}

	return inst, nil
}

// newAttestationSalt mints the per-installation salt for the attestation's
// rendered-configuration digest.
//
// 32 bytes from crypto/rand, hex. The digest it salts is over a handful of
// ports, hostnames and booleans, so an unsalted one would be brute-forceable
// back to its inputs by anybody holding an attestation -- which is the point of
// RFC 0025 decision 4, and the reason parameter *values* never appear in the
// document at all.
func newAttestationSalt() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", domain.Internal(err, "cannot generate an attestation salt")
	}
	return hex.EncodeToString(b[:]), nil
}

// stepStageRelease copies a bundle into the release store.
func stepStageRelease(d *Deps, opts InitOptions, trust releaseTrust) engine.Step {
	return engine.Step{
		ID:          "stage-release",
		Description: "stage release bundle",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     10 * time.Minute,
		PlanDetail: func(context.Context, *engine.State) (string, string) {
			return trust.plan, ""
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			ref, err := ports.ParseRef(opts.ReleasePath)
			if err != nil {
				return err
			}

			resolved, err := d.Source.Resolve(ctx, ref)
			if err != nil {
				return err
			}

			dest := d.Paths.ReleaseDir(resolved.Version.String())
			// A placement a crash cut short on Windows is undone first,
			// so dest names a whole release again (RFC 0079 decision 27).
			// What it replaced is kept for a repair, and a first init's
			// leftover, which runs nothing, is removed.
			if kept, err := atomicfs.RecoverSwap(dest); err != nil {
				return err
			} else if kept != "" && !opts.Repair {
				_ = atomicfs.RemoveAll(kept)
			} else if kept != "" {
				st.Warn("kept the release a placement replaced at %s, for the services still running from it; "+
					"it can go once they are re-created", kept)
			}
			// On a repair, the installed release's own directory; on a
			// first init, a directory there is a leftover to clear.
			_, statErr := os.Stat(dest)
			st.Set(keyReleaseDirExisted, opts.Repair && statErr == nil)
			// Fetched beside it and checked there, then moved into
			// place: fetched into dest, a bundle refused below had
			// already rewritten the installed release a repair names.
			staged, err := stageBeside(dest)
			if err != nil {
				return err
			}
			defer func() { _ = atomicfs.RemoveAll(staged) }()
			if _, err := d.Source.Fetch(ctx, ref, staged); err != nil {
				return err
			}

			// Verified before it is trusted for anything: hooks run
			// only from a verified release.
			var signed *domain.SignatureCheck
			if d.Verifier != nil {
				// State that exists and cannot be read has no policy
				// to verify against, and is refused rather than read
				// as none.
				trust := trust
				if trust.repair {
					existing, err := d.State.LoadInstallation(ctx)
					if err != nil {
						return err
					}
					trust = initTrust(opts, &existing.Policy)
				}
				expect := ports.Expectation{
					Digest:     resolved.Digest,
					Required:   trust.required,
					PublicKeys: trust.keys,
				}
				// The refusal a script that passed a key and no
				// --require-signature now meets, so it names the way
				// back to installing an unsigned release.
				if trust.implied && !isSigned(staged) {
					return domain.Usage(
						"--signing-key was given, so a signature is required, and release %s is not signed",
						resolved.Version).
						WithHint("pass --require-signature=false to install it with checksums only")
				}
				// A first use reads the key from this copy, the one
				// that is verified and installed, never from the
				// bundle at its source.
				var shipped ports.ShippedKey
				if trust.shipped {
					if shipped, err = d.shippedKey(staged); err != nil {
						return err
					}
					if err := checkFirstUseKey(shipped, opts); err != nil {
						return err
					}
					if shipped.Key != "" {
						expect.Required, expect.PublicKeys = true, []string{shipped.Key}
					}
				}
				key, err := d.verifyBundle(ctx, ports.BundlePath(staged), expect)
				if err != nil {
					return err
				}
				if key != "" {
					signed = &domain.SignatureCheck{KeyID: key, OperationID: st.OpID, At: domain.NewTime(d.now())}
				}
				if trust.shipped {
					d.noteFirstUse(st, staged, resolved.Version, shipped)
				}
			}

			rel, err := release.Load(staged)
			if err != nil {
				return err
			}
			d.warnDeprecations(rel.Manifest)

			// Before the release is adopted, as the parameter checks
			// below are: nothing is configured yet for a release this
			// machine cannot run (RFC 0055 decision 2).
			if err := rel.PlatformRefusal(d.platform()); err != nil {
				return err
			}
			// A repair keeps the installation's runtime, which never
			// moves, so a release that narrows it away from this
			// platform is refused as an update would refuse it (RFC
			// 0084 decision 6).
			if opts.Repair {
				if err := rel.Manifest.RuntimeRefusal(d.requestedRuntime(ctx, opts), d.platform()); err != nil {
					return err
				}
			}

			// Before the release is adopted: a `--set` the manifest
			// does not declare fails here, and no installation has
			// been written yet -- so there is nothing configured
			// with a value that decides nothing, and nothing for the
			// engine to unwind.
			if _, err := domain.ResolveParameters(rel.Manifest.Parameters, opts.Parameters); err != nil {
				return err
			}

			// A declaration with no default is the manifest saying
			// "you must choose this", and `init` is the one command
			// that can be told. Refused here rather than inside
			// ResolveParameters, which every later operation calls:
			// an apply reading months-old state cannot supply a
			// value, and taking a deployment down over a knob
			// nobody touched would be worse than the empty string.
			if missing := domain.MissingValues(rel.Manifest.Parameters, opts.Parameters); len(missing) > 0 {
				return domain.Usage(
					"release %s declares no default for %s",
					rel.Version(), strings.Join(missing, ", ")).
					WithHint("pass --set %s=<value> (repeat --set for several)", missing[0])
			}

			// The runtime and the selection too, as buildInstallation
			// checks them, so a release this manager will not run
			// refuses a repair before the installed release is
			// replaced.
			runtime, err := runtimeForRelease(rel, d.requestedRuntime(ctx, opts), d.platform(), d.KnownRuntimes)
			if err != nil {
				return err
			}
			if len(opts.Profiles) > 0 {
				if _, err := rel.Selection(domain.Installation{Runtime: runtime}.RuntimeName(), opts.Profiles, d.platform()); err != nil {
					return err
				}
			}

			// MkdirTemp creates 0700; the release store is 0755, as
			// CopyTree and ExtractTarZst would have made dest themselves.
			if err := atomicfs.ChmodDir(staged, 0o755); err != nil {
				return domain.Internal(err, "cannot set mode on the staged release")
			}
			// The installed release's own bundle again replaces nothing:
			// running containers mount files from its directory. The
			// modes the digest leaves out are put back on it in place.
			if installed, err := release.Load(dest); err == nil && atomicfs.SameDigest(installed.Digest, rel.Digest) {
				if err := atomicfs.MatchModes(staged, dest); err != nil {
					return err
				}
			} else {
				kept, err := placeRelease(staged, dest, opts.Repair)
				if err != nil {
					return err
				}
				if kept != "" {
					st.Warn("kept the release it replaced at %s, for the services still running from it; "+
						"it can go once they are re-created", kept)
				}
			}
			rel.Root = dest
			st.Set(engine.KeyRelease, rel)

			// Another release's directory is untouched and can be made
			// current again; the installed one's now holds this bundle,
			// which the record has to go on describing.
			if current, err := d.State.CurrentRelease(ctx); err == nil && opts.Repair && current.Root != dest {
				st.Set(keyReplacedRelease, current)
			}
			if err := atomicfs.ReplaceSymlink(dest, d.Paths.CurrentLink()); err != nil {
				return err
			}
			// A repair that re-stages the installed release and verified
			// nothing -- no keys passed to it -- keeps the check the
			// release was installed with, rather than erasing it.
			if signed == nil {
				if current, err := d.State.CurrentRelease(ctx); err == nil && current.Digest == rel.Digest {
					signed = current.SignatureVerified
				}
			}
			// The ref is recorded here, as `update` records its own, because
			// this is where the release becomes current (RFC 0016 decisions
			// 15 and 21). Without it a machine installed from a registry
			// refused `update --check` until its first update, and the
			// first `apply` carried forward an empty source.
			return d.State.SetCurrentRelease(ctx, domain.ReleaseRecord{
				SchemaVersion: domain.InstallationSchemaVersion,
				Name:          rel.Name(),
				Version:       rel.Version(),
				Digest:        rel.Digest,
				Root:          dest,
				InstalledAt:   domain.NewTime(d.now()),
				OperationID:   st.OpID,
				SourceRef:     ports.RedactRefCredentials(opts.ReleasePath),

				SignatureVerified: signed,
			})
		},
		// The release a repair replaced is made current again, and only a
		// release directory this step created is removed. A repair
		// re-stages the installed release into the directory it already
		// has, and removing that, or leaving the link on another release
		// whose directory goes, left the current release pointing at
		// nothing.
		Compensate: func(ctx context.Context, st *engine.State) error {
			if replaced, ok := st.Get(keyReplacedRelease); ok {
				if r, ok := replaced.(domain.ReleaseRecord); ok {
					if err := atomicfs.ReplaceSymlink(r.Root, d.Paths.CurrentLink()); err != nil {
						return err
					}
					if err := d.State.SetCurrentRelease(ctx, r); err != nil {
						return err
					}
				}
			}
			if existed, known := st.Get(keyReleaseDirExisted); !known || existed != false {
				return nil
			}
			rel, ok := st.Get(engine.KeyRelease)
			if !ok {
				return nil
			}
			if r, ok := rel.(domain.Release); ok {
				// The step made this release current, and with its
				// directory gone nothing is: the link and the record go
				// with it, so a refused first init leaves no release
				// pointing at nothing.
				if target, err := os.Readlink(d.Paths.CurrentLink()); err == nil && target == r.Root {
					if err := os.Remove(d.Paths.CurrentLink()); err != nil {
						return err
					}
				}
				if current, err := d.State.CurrentRelease(ctx); err == nil && current.Root == r.Root {
					if err := d.State.ClearCurrentRelease(ctx); err != nil {
						return err
					}
				}
				return atomicfs.RemoveAll(r.Root)
			}
			return nil
		},
	}
}

// stageBeside creates an empty directory beside dest, in the release store,
// for a bundle to be fetched into and checked before it is moved to dest.
func stageBeside(dest string) (string, error) {
	parent := filepath.Dir(dest)
	if err := atomicfs.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	staged, err := os.MkdirTemp(parent, ".staging-")
	if err != nil {
		return "", domain.Internal(err, "cannot create a staging directory in %s", parent)
	}
	return staged, nil
}

// placeRelease moves a checked bundle from staged to dest, replacing what is
// there, the installed release a repair re-stages or a first init's leftover,
// and returns where a repair's is kept.
//
// Swapped in one step, so dest names a whole release at every moment, through
// a crash too. What a repair replaced is kept rather than removed: a running
// container mounts files from the release's directory, and the one it mounts
// is the one swapped out. Named as update names a tree it moves aside, which
// its staging cleanup leaves, before the exchange, so no failure or crash
// after it leaves the replaced release under a name that is cleaned up. A
// first init's leftover runs nothing, and is left at staged for the caller to
// remove.
func placeRelease(staged, dest string, keep bool) (kept string, err error) {
	return placeReleaseWith(staged, dest, keep, atomicfs.SwapDirs)
}

// placeReleaseWith is placeRelease with the exchange given, so a test can see
// where each tree is at the moment of it.
func placeReleaseWith(staged, dest string, keep bool, swap func(a, b string) error) (kept string, err error) {
	atomicfs.SyncTree(staged)
	if _, err := os.Stat(dest); err == nil {
		from := staged
		if keep {
			kept = filepath.Join(filepath.Dir(dest), fmt.Sprintf(".staging-debris-%d", time.Now().UnixNano()))
			if err := os.Rename(staged, kept); err != nil {
				return "", domain.Internal(err, "cannot stage the release beside %s", dest)
			}
			from = kept
		}
		if err := swap(from, dest); err != nil {
			// Nothing was exchanged: from holds the bundle, which
			// nothing runs from.
			_ = atomicfs.RemoveAll(from)
			// A refusal says why itself, and what to do, as a
			// Windows placement does over a file held open.
			if errors.Is(err, domain.ErrPreflight) {
				return "", err
			}
			return "", domain.Internal(err, "cannot swap the staged release into place at %s", dest)
		}
	} else if err := os.Rename(staged, dest); err != nil {
		return "", domain.Internal(err, "cannot move the staged release into place")
	}
	atomicfs.SyncDir(filepath.Dir(dest))
	return kept, nil
}

// stepInitSecrets creates the encrypted secret state and generates what it
// can.
func stepInitSecrets(d *Deps, opts InitOptions) engine.Step {
	return engine.Step{
		ID:          "init-secrets",
		Description: "create secret state",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     5 * time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			schema, err := d.secretSchema(st)
			if err != nil {
				return err
			}
			if len(schema.Secrets) == 0 {
				st.Detail("the release declares no secrets")
				return nil
			}

			existing, err := d.Secrets.Load(ctx)
			if err != nil {
				return err
			}

			generated := 0
			var manual []string
			for _, decl := range schema.Secrets {
				if existing.Has(decl.Name) {
					continue
				}
				if !decl.Generator.Auto() {
					if decl.Required {
						manual = append(manual, decl.Name)
					}
					continue
				}
				if !opts.GenerateSecrets {
					manual = append(manual, decl.Name)
					continue
				}
				if err := d.Secrets.Generate(ctx, decl.Name,
					ports.GenSpec{Generator: decl.Generator}); err != nil {
					return err
				}
				generated++
			}

			st.Detail("%d generated", generated)
			if len(manual) > 0 {
				// A warning, not a failure: `init` creating the
				// installation and `apply` refusing to start
				// without the secrets is the right division.
				st.Warn("secret(s) still to be set before `apply`: %v", manual)
			}
			return nil
		},
	}
}

// stepStoreSourceCredential stores the credential `init` fetched the release
// with, under the secret its entry names, so the next update sends it too
// (RFC 0038 decision 12). Refused when the release declares a secret of that
// name, which this would overwrite.
func stepStoreSourceCredential(d *Deps, src *InitSource) engine.Step {
	return engine.Step{
		ID:          "store-source-credential",
		Description: "store the credential for https://" + src.Entry.Host,
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     5 * time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			if schema, err := d.secretSchema(st); err == nil {
				for _, decl := range schema.Secrets {
					if decl.Name == src.Entry.Secret {
						return domain.Usage("the release declares a secret named %s, which the credential "+
							"for https://%s would overwrite", src.Entry.Secret, src.Entry.Host).
							WithHint("name the credential's secret with `--source-secret <name>`")
					}
				}
			}
			if err := d.Secrets.Set(ctx, src.Entry.Secret, domain.NewSecret(src.Value)); err != nil {
				return err
			}
			st.Detail("stored as %s", src.Entry.Secret)
			return nil
		},
	}
}

// runtimeForNewInstallation decides which runtime this installation is fixed
// to, and refuses rather than guessing (RFC 0023 decisions 3 and 5).
//
// A release declaring one runtime fixes the installation to it. One declaring
// several needs the operator to name one: there is no probing, because which
// runtime a machine should run is not something its installed tools answer
// (G5). Decision 12 refused such a release until the second adapter gave the
// manager a way to know what it drives without branching on a name; the
// adapters now answer that themselves, and useRuntime refuses a runtime this
// host has none for.
//
// An installation created with no release at all records nothing, and
// Installation.RuntimeName reads that as the legacy runtime.
func (d *Deps) runtimeForNewInstallation(ctx context.Context, st *engine.State, opts InitOptions) (string, error) {
	rel, ok := st.Get(engine.KeyRelease)
	if !ok {
		return "", nil
	}
	r, ok := rel.(domain.Release)
	if !ok {
		return "", nil
	}
	return runtimeForRelease(r, d.requestedRuntime(ctx, opts), d.platform(), d.KnownRuntimes)
}

// initToolChecks are the tools init needs before it creates anything but, on
// a Mac, the two directories createEngineDirs makes for the docker CLI: the
// runtime it will use, each tool fatal, and sops. Another runtime this manager
// drives may be ready and the installation still cannot run on this one. With
// a release that names no runtime, which one is not known until it is staged,
// and any runtime that is ready will do, as for doctor with no installation.
func (d *Deps) initToolChecks(ctx context.Context, opts InitOptions) []preflight.Check {
	if !runtimeKnownUpFront(opts) {
		return d.installToolChecks()
	}
	r := d.Runtime
	if name := d.requestedRuntime(ctx, opts); name != "" {
		r = d.runtimeNamed(name)
	}
	if r == nil {
		return d.installToolChecks()
	}
	return append(d.runtimeToolChecksFor(r), d.sopsToolCheck())
}

// createEngineDirs creates, where the manager settles the docker CLI root runs
// (a Mac's, RFC 0055 decision 18), VarDir and the manager directory the CLI is
// kept in, with the modes ManagedDirs gives them, and nothing else: the tool
// checks then settle and check the CLI, as the steps' first docker command did.
// Only a missing one: correcting an existing one's mode is a repair's own
// step, and a refused repair leaves what it found. A check that refuses leaves
// the two, and a retry reuses them. A plan does not call it, and its docker
// checks warn instead (.telltale/logs/fix-init-macos.md).
func (d *Deps) createEngineDirs() error {
	if d.EngineCLI == nil {
		return nil
	}
	for _, dir := range d.Paths.ManagedDirs() {
		if dir.Path != d.Paths.VarDir && dir.Path != d.Paths.ManagerDir() {
			continue
		}
		// Any other failure to read either path has refused init already,
		// at InstallationExists, which reads the manager directory's
		// installation.json.
		if _, err := os.Stat(dir.Path); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := atomicfs.MkdirExact(dir.Path, os.FileMode(dir.Mode)); err != nil {
			return err
		}
	}
	return nil
}

// runtimeKnownUpFront reports whether init knows its runtime before it stages
// the release: the one --runtime names, which the CLI also names for a release
// declaring one, a repair's, or with no release the default.
func runtimeKnownUpFront(opts InitOptions) bool {
	return opts.Runtime != "" || opts.ReleasePath == "" || opts.Repair
}

// requestedRuntime is the runtime init is asked for: the one named, or on a
// repair the one the installation runs, which a repair carries (decision 3), so
// the release has to declare it.
func (d *Deps) requestedRuntime(ctx context.Context, opts InitOptions) string {
	if opts.Runtime != "" || !opts.Repair {
		return opts.Runtime
	}
	existing, err := d.State.LoadInstallation(ctx)
	if err != nil || existing.ID == "" {
		return ""
	}
	return existing.RuntimeName()
}

// runtimeOptionsFor reads the staged release's options for one runtime.
//
// Always non-nil for an installation this manager creates, including when the
// release declares nothing: see the field's own documentation for why the empty
// map and the absent one have to stay distinguishable.
func runtimeOptionsFor(st *engine.State, runtime string) map[string]string {
	options := map[string]string{}

	rel, ok := st.Get(engine.KeyRelease)
	if !ok {
		return options
	}
	r, ok := rel.(domain.Release)
	if !ok {
		return options
	}
	declared := r.Manifest.DeclaredRuntimes()
	for key, value := range declared[runtime].Options {
		options[key] = value
	}
	return options
}

// RuntimeForManifest is the runtime a release installs with on platform, for
// `init` to know before it creates anything: empty when it declares none, the
// one it runs on platform, and refused, asking for --runtime, when it runs
// several there. adapters are every runtime adapter this build has, whichever
// this host drives, for the platforms each runs on (RFC 0084 decision 12).
//
// A release not made for platform is refused as such first, as every later
// check refuses it, rather than as one that runs none of its runtimes here.
func RuntimeForManifest(m domain.Manifest, platform string, adapters []ports.Runtime) (string, error) {
	if err := m.Requirements.PlatformRefusal(platform, "release "+m.Metadata.Version.String()); err != nil {
		return "", err
	}
	return runtimeForRelease(domain.Release{Manifest: m}, "", platform, adapters)
}

// RuntimeRunsOn is the platforms of the release's that a runtime runs on, by
// its adapter's own word (RFC 0074 decision 8), in the release's order: every
// one for a runtime this build has no adapter for, or whose adapter is no
// PlatformNamer (ports.PlatformNamer). An adapter naming no platform runs on
// none. platforms is what the release runs the runtime on, Manifest.RuntimePlatforms.
// Compared by the name the adapter reports, so nothing here names a runtime
// (RFC 0023 decisions 7 and 7c).
func RuntimeRunsOn(runtime string, adapters []ports.Runtime, platforms []domain.Platform) []domain.Platform {
	i := slices.IndexFunc(adapters, func(a ports.Runtime) bool { return a.Name() == runtime })
	if i < 0 {
		return platforms
	}
	namer, ok := adapters[i].(ports.PlatformNamer)
	if !ok {
		return platforms
	}
	only := namer.Platforms()
	return slices.DeleteFunc(slices.Clone(platforms), func(p domain.Platform) bool { return !slices.Contains(only, p) })
}

// runtimeForRelease is the decision itself, split from the state plumbing above
// so it can be tested without an engine run.
//
// Not a stylistic split: `engine.State` has no exported constructor, so a test
// of the rule would otherwise have to drive a whole operation to reach three
// lines of `switch`. A decision that can only be exercised through the machinery
// around it is a decision that gets exercised once, by the happy path.
//
// requested is what the operator named, or nothing. It is checked against what
// the release declares whatever their number, so a typo is refused rather than
// recorded.
//
// The runtimes counted are those that run on platform, by the release's word
// and each adapter's, never by what this host can drive now (RFC 0084 decision
// 2): root on Linux drives no Quadlet, and counting what it drives would take
// Compose for root where the same command asks a user. A declared runtime with
// no adapter in adapters counts wherever the release runs it (decision 3), and
// canDrive refuses one this host cannot drive after the choice.
func runtimeForRelease(r domain.Release, requested, platform string, adapters []ports.Runtime) (string, error) {
	declared := r.Manifest.DeclaredRuntimes()
	names := declared.Names()
	if len(names) == 0 {
		// Nothing declared runs on the legacy runtime, which naming
		// changes nothing about, and which runs on Linux and a Mac
		// alone: on Windows no adapter drives it (RFC 0079 decision 15).
		legacy := (domain.Installation{}).RuntimeName()
		if !slices.Contains(RuntimeRunsOn(legacy, adapters, r.Manifest.Requirements.RunsOn()), domain.Platform(platform)) {
			return "", domain.IncompatibleError(nil,
				"this release declares no runtime, so it runs on %s, which does not run on %s", legacy, platform).
				WithHint("a release runs on %s only through a runtime that runs there", platform)
		}
		if requested == "" || requested == legacy {
			return "", nil
		}
		return "", domain.ValidationError(nil,
			"this release declares no runtime, so it runs on %s, not %s", legacy, requested)
	}
	runsOn := func(name string) []domain.Platform {
		return RuntimeRunsOn(name, adapters, r.Manifest.RuntimePlatforms(name))
	}
	// "on linux only", for the refusals to name where a runtime runs.
	onWhere := func(name string) string {
		on := runsOn(name)
		switch {
		case len(on) == 0:
			return "nowhere"
		case len(on) < len(r.Manifest.Requirements.RunsOn()):
			return "on " + domain.JoinPlatforms(on) + " only"
		}
		return "on " + domain.JoinPlatforms(on)
	}
	here := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		return !slices.Contains(runsOn(name), domain.Platform(platform))
	})
	if requested != "" {
		if !slices.Contains(names, requested) {
			return "", domain.ValidationError(nil,
				"this release does not declare the %s runtime", requested).
				WithHint("it declares: %s", strings.Join(names, ", "))
		}
		if !slices.Contains(here, requested) {
			err := domain.ValidationError(nil, "this release runs the %s runtime %s, not on %s",
				requested, onWhere(requested), platform)
			if len(here) > 0 {
				return "", err.WithHint("it runs %s on %s", strings.Join(here, ", "), platform)
			}
			return "", err
		}
		return requested, nil
	}
	switch {
	case len(here) == 1:
		return here[0], nil
	case len(here) == 0:
		runs := make([]string, len(names))
		for i, name := range names {
			runs[i] = name + " " + onWhere(name)
		}
		return "", domain.IncompatibleError(nil,
			"this release runs none of the runtimes it declares on %s", platform).
			WithHint("it runs %s", strings.Join(runs, "; "))
	case len(here) < len(names):
		return "", domain.Usage("this release runs %d of the runtimes it declares on %s; choose one with --runtime",
			len(here), platform).
			WithHint("it runs %s here. The runtime is fixed when the installation is created "+
				"and does not transition, so it is never picked for you", strings.Join(here, ", "))
	}
	return "", domain.Usage("this release declares %d runtimes; choose one with --runtime", len(names)).
		WithHint("it declares: %s. The runtime is fixed when the installation is created "+
			"and does not transition, so it is never picked for you", strings.Join(names, ", "))
}

// secretSchema resolves the release's secret schema, tolerating an
// installation created without a release.
func (d *Deps) secretSchema(st *engine.State) (domain.SecretSchema, error) {
	rel, ok := st.Get(engine.KeyRelease)
	if !ok {
		return domain.SecretSchema{}, nil
	}
	r, ok := rel.(domain.Release)
	if !ok {
		return domain.SecretSchema{}, nil
	}
	return release.LoadSecretSchema(r)
}

// stepAddRecoveryRecipient encrypts the state for the offline key.
func stepAddRecoveryRecipient(d *Deps, opts InitOptions) engine.Step {
	return engine.Step{
		ID:          "add-recovery-recipient",
		Description: "add offline recovery recipient",
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     time.Minute,
		Check: func(ctx context.Context, st *engine.State) (bool, error) {
			if opts.RecoveryRecipient == "" {
				return true, nil
			}
			recipients, err := d.Secrets.Recipients(ctx)
			if err != nil {
				return false, err
			}
			// Labelled as well as present: a key whose label a crash
			// lost is one `doctor` cannot count, and adding it again is
			// what writes the label.
			for _, r := range recipients {
				if r.PublicKey == opts.RecoveryRecipient && r.Kind == ports.RecipientRecovery {
					return true, nil
				}
			}
			return false, nil
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			if opts.RecoveryRecipient == "" {
				st.Warn("no recovery recipient: if this machine is lost, its secrets are lost with it")
				return nil
			}

			// Added now even when no secret has been written: the
			// store creates the state for this key and the machine's,
			// and every later write keeps the recipients it finds. Left
			// for the first write, the key would be lost, because that
			// write encrypts for the machine alone.
			return d.Secrets.AddRecipient(ctx, ports.Recipient{
				PublicKey: opts.RecoveryRecipient,
				Kind:      ports.RecipientRecovery,
				Comment:   "offline recovery key added at init",
			})
		},
	}
}

// stepInstallUnits writes the systemd units, a Mac's launchd jobs, or Windows'
// scheduled tasks.
func stepInstallUnits(d *Deps, product string, scope ports.EnableScope) engine.Step {
	description := "install systemd units"
	switch d.platform() {
	case "darwin":
		description = "install launchd jobs"
	case "windows":
		description = "register scheduled tasks"
	}
	return engine.Step{
		ID:          "install-units",
		Description: description,
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		// The install, then the step units the selection no longer
		// declares, stopped one after the other.
		Timeout: 2*time.Minute + stepRemovalBudget,
		Check: func(ctx context.Context, st *engine.State) (bool, error) {
			if d.Supervisor == nil || !d.Supervisor.Available(ctx) {
				// No systemd is not an error: containers and
				// minimal images are legitimate hosts.
				return true, nil
			}
			return false, nil
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			// Through the same computation the reconciliation uses,
			// on the installation this operation just wrote. Two
			// spellings of "which units does this machine want" is
			// how `init --repair` came to install a set that did not
			// match what a later `config set` would install -- and
			// how the remedy `doctor` prints came to be one that
			// could not clear the warning it printed.
			if err := d.checkManagerBinary(); err != nil {
				return err
			}
			inst := engine.MustGet[domain.Installation](st, engine.KeyInstallation)
			// The scope is the caller's: see initSteps and
			// importSteps for why they differ. The release's boot
			// steps are among the units (RFC 0075 §5.5).
			kept, err := d.keepBootFiles()
			if err != nil {
				return err
			}
			st.Set(keyKeptBootFiles, kept)
			units, err := d.installUnits(ctx, inst, scope)
			if err != nil {
				return err
			}
			st.Set(keyUnitsInstalled, true)
			st.Detail("%d unit(s)", len(units))
			return nil
		},
		Compensate: func(ctx context.Context, st *engine.State) error {
			// Only an install that completed. One that failed has
			// already undone its own changes, and removing every managed
			// unit after it took the ones a repair had found installed,
			// the product's service among them. The boot files it
			// rewrote go back with them, so the steps it found read
			// what they read before: under `init --repair` and `import
			// --force` they are a live installation's (#759).
			if _, done := st.Get(keyUnitsInstalled); !done || d.Supervisor == nil {
				return d.restoreBootFiles(engine.MustGet[replacedFiles](st, keyKeptBootFiles))
			}
			if err := d.Supervisor.RemoveUnits(ctx, d.Supervisor.ManagedUnitNames(product)); err != nil {
				return err
			}
			return d.removeAllStepUnits(ctx)
		},
	}
}

// keyUnitsInstalled says install-units completed, so its compensator has
// something of its own to undo.
const keyUnitsInstalled = "units-installed"

// keyKeptBootFiles is the boot directory as install-units found it.
const keyKeptBootFiles = "boot-files-kept"

// refuseKeysNoRequiredSignatureTakes refuses signing keys that could satisfy no
// required signature. A required signature is a minisign one until RFC 0078's
// P4, so keys of another suite alone satisfy no policy that requires one. A
// repair over an installation keeps the keys it trusts beside these; one with
// none to repair creates it, as init does.
func refuseKeysNoRequiredSignatureTakes(opts InitOptions, exists bool) error {
	if (!opts.Repair || !exists) && len(opts.SigningKeys) > 0 && !opts.SignatureNotRequired &&
		!domain.HasMinisignKey(opts.SigningKeys) {
		return domain.Usage(
			"--signing-key names no minisign key, and a required signature is a minisign one").
			WithHint("pass the vendor's minisign key as well, or --require-signature=false " +
				"to check the post-quantum signature without requiring one")
	}
	return nil
}
