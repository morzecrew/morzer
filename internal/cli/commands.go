package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	goruntime "runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/morzecrew/morzer/internal/adapters/managerfeed/signed"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/views"
)

func newInitCommand(app *App) *cobra.Command {
	var (
		product          string
		releasePath      string
		profiles         []string
		runtimeName      string
		domains          []string
		recoveryKey      string
		noRecoveryKey    bool
		suite            string
		allowUnencrypted bool
		installUnits     bool
		backupSchedule   string
		generate         bool
		repair           bool
		requireSig       bool
		signingKeys      []string
		syncTarget       string
		syncAuthority    string
		syncRecipient    string
		set              []string
		setFiles         []string
		mode             string
		sourceAuth       string
		sourceSecret     string
		sourceFile       string
	)

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create a new installation",
		Long: "Creates the directory layout, the machine's age identity, the\n" +
			"installation configuration, the encrypted secret state and, optionally,\n" +
			"the init system's units: systemd's, or launchd's jobs on a Mac.\n\n" +
			"It never overwrites an existing installation, and it does not start the\n" +
			"product: run `morzer apply` afterwards.\n\n" +
			"A release may ship its vendor's signing key. Given no --signing-key, init\n" +
			"trusts that key once the release's signature verifies against it, prints it,\n" +
			"and requires every later release to be signed by it. That first release is\n" +
			"checked only against the key it came with: compare the printed key with the\n" +
			"one the vendor publishes, or pass it as --signing-key.",
		Example: "  morzer init --release ./bundle --profile embedded --domain example.com \\\n" +
			"      --recovery-recipient age1…\n" +
			"  morzer init --release ./demo-1.2.0.tar.zst --mode dev --no-recovery-recipient",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			// The root's --product is persistent, so `morzer
			// --product demo init` is a spelling operators use and
			// documentation shows. This local flag shadowed it: the
			// name was silently ignored, and init went on to take
			// the name from the manifest or ask for it again.
			if product == "" {
				product = app.Flags.product
			}
			// Before any fetch, so one that fails still says so.
			ops.WarnPasswordInRef(app.Deps, releasePath)
			// Before the first fetch, which may be the one below:
			// the server may want its credential for that one too
			// (RFC 0038 decision 12).
			source, err := app.initSource(cmd, releasePath, repair, sourceAuth, sourceSecret, sourceFile)
			if err != nil {
				return err
			}
			// The product name may come from the bundle, so it is
			// resolved before the paths are finalised.
			//
			// So is the runtime a release leaves to itself: `init` asks
			// its engine before it creates anything, which needs to
			// know which runtime that is. A remote one named by
			// --product is fetched for it too, into the command's cache
			// the staging step reads, except by a plan, which fetches
			// nothing. A manifest that does not read is left to the
			// steps that report it, and `init` then asks once the
			// staged release has chosen. A repair keeps the runtime its
			// installation records.
			needRuntime := runtimeName == "" && !repair
			if product == "" && releasePath != "" {
				manifest, err := app.releaseManifest(cmd.Context(), releasePath)
				if err != nil {
					return err
				}
				product = manifest.Metadata.Name
				if needRuntime {
					if runtimeName, err = ops.RuntimeForManifest(manifest, goruntime.GOOS, app.bundleRuntimes); err != nil {
						return err
					}
				}
			} else if needRuntime && releasePath != "" {
				if ref, err := ports.ParseRef(releasePath); err == nil && (ref.IsLocal() || !app.Flags.dryRun) {
					if manifest, err := app.releaseManifest(cmd.Context(), releasePath); err == nil {
						if runtimeName, err = ops.RuntimeForManifest(manifest, goruntime.GOOS, app.bundleRuntimes); err != nil {
							return err
						}
					}
				}
			}
			// A repair is about an installation that exists, so it
			// finds it the way every other command does: the one this
			// machine has, or the one --config or the environment
			// named. `doctor` prints `morzer init --repair` as a
			// remedy, and it refused as printed by asking for a name
			// nothing else needed. Two installations and no name is
			// still refused, naming them.
			if product == "" && repair {
				if err := app.Deps.RequireInstallationChosen(); err != nil {
					return err
				}
				if app.Deps.ProductNamed || len(app.machineProducts) == 1 {
					product = app.Deps.Paths.Product
				}
			}
			// A missing product name is not fatal at a terminal: the
			// wizard below asks for it. It is fatal everywhere else,
			// and the check moved after the wizard for that reason.
			if product == "" && !app.interactive() {
				return domain.Usage("a product name is required").
					WithHint("pass --product <name>, or --release <bundle> to take it from the manifest")
			}

			// --config selected a layout during the pre-run, before
			// any of this ran. Checked *here*, after the name has
			// been resolved from wherever it came -- the flag, the
			// bundle's manifest -- because the rewiring below would
			// otherwise answer a disagreement silently. The wizard's
			// answer is checked separately, where it lands.
			if err := app.confirmProductMatchesConfig(product); err != nil {
				return err
			}

			// Rebuild the layout now that the name is known. Every
			// managed path derives from it, and the adapters wired
			// during the pre-run captured the placeholder paths --
			// so they are rebuilt too, not merely re-pointed.
			if product != "" {
				app.Flags.product = product
				if err := app.rewireForProduct(cmd.Context(), product); err != nil {
					return err
				}
			}

			parsedMode, err := domain.ParseMode(mode)
			if err != nil {
				return err
			}
			var keySuite agecrypt.Suite
			if suite != "" {
				if keySuite, err = ops.ParseSuite(suite); err != nil {
					return err
				}
			}

			opts := ops.InitOptions{
				Options:              app.operationOptions(),
				Mode:                 parsedMode,
				Product:              product,
				ReleasePath:          releasePath,
				Profiles:             profileFlag(profiles),
				Runtime:              runtimeName,
				Domains:              domains,
				RecoveryRecipient:    recoveryKey,
				NoRecoveryKey:        noRecoveryKey,
				Suite:                keySuite,
				AllowUnencryptedDisk: allowUnencrypted,
				InstallUnits:         installUnits,
				BackupSchedule:       backupSchedule,
				GenerateSecrets:      generate,
				RequireSignature:     requireSig,
				SigningKeys:          signingKeys,
				SyncTarget:           syncTarget,
				SyncAuthority:        syncAuthority,
				SyncRecipient:        syncRecipient,
				Repair:               repair,
				// Unset and false differ: unset requires a signature
				// whenever a key is trusted, false says not to.
				SignatureNotRequired: cmd.Flags().Changed("require-signature") && !requireSig,
				Source:               source,
			}

			// Parsed before anything is created, so a typo fails
			// with nothing on disk rather than after a deployment
			// is running on a default the operator did not intend.
			params, err := domain.ParseAssignments(set)
			if err != nil {
				return err
			}
			params, paths, err := app.readParameterFiles(params, setFiles)
			if err != nil {
				return err
			}
			opts.Parameters = params
			opts.ParameterFiles = paths

			// Only at a terminal, only without --yes, and only when
			// something it collects is actually missing. Everything
			// else -- CI, a systemd unit, a provisioning script --
			// runs the flags it was given, untouched.
			if wizardApplies(app, opts) {
				filled, err := runInitWizard(cmd.Context(), app, opts)
				if err != nil {
					return err
				}
				opts = filled

				// Printed every time: it is what stops the
				// wizard becoming the only way anyone knows how
				// to do this.
				fmt.Fprintf(app.Stream.Err, "\nequivalent to:\n  %s\n\n",
					EquivalentCommand(opts))

				// The product may have been chosen just now, and
				// every managed path derives from it. The
				// disagreement with --config is caught inside the
				// wizard, before it can write a recovery key.
				if opts.Product != product {
					app.Flags.product = opts.Product
					if err := app.rewireForProduct(cmd.Context(), opts.Product); err != nil {
						return err
					}
				}
			} else if opts, err = askTrust(cmd.Context(), app, opts); err != nil {
				return err
			}

			var result ops.Result
			err = app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				result, err = ops.Init(ctx, app.Deps, opts)
				return result, err
			})
			// The key came from the release, so it is worth exactly what
			// the channel the release came through is worth. Printed for
			// the operator to compare with the vendor's (RFC 0052 §5.4).
			if data, ok := result.Data.(map[string]any); err == nil && !opts.DryRun && ok && data["trusted_key"] != nil {
				app.notice(ui.Callout{
					Title: "check this",
					Body: []string{
						fmt.Sprintf("Trusted the signing key the release ships: %s (%s).",
							data["trusted_key"], data["trusted_key_id"]),
						"Every release after this one must be signed by it. This one was checked " +
							"only against the key it came with, so compare the key with the one " +
							"the vendor publishes.",
					},
				})
			}
			// Init starts nothing, which the help says and a first-time
			// operator at a fresh prompt has not read. A plan and a repair
			// created nothing to start. Without a release `apply` refuses, so
			// the next step is the command that installs one.
			if err == nil && !opts.DryRun && !opts.Repair && app.json == nil && !app.Flags.quiet {
				// Named, because a machine with a second installation refuses a
				// command that does not say which.
				next := fmt.Sprintf("nothing runs yet: `morzer --product %[1]s apply --dry-run` shows "+
					"what would happen, `morzer --product %[1]s apply` starts it", opts.Product)
				if opts.ReleasePath == "" {
					next = fmt.Sprintf("nothing is installed yet: `morzer --product %s update <bundle>` "+
						"installs a release and starts it", opts.Product)
				}
				fmt.Fprintln(app.Stream.Err, next)
			}
			return err
		},
	}

	f := cmd.Flags()
	f.StringArrayVar(&set, "set", nil,
		"set a release parameter, as name=value; repeat for several")
	f.StringArrayVar(&setFiles, "set-file", nil,
		"read a release parameter's value from a file, as name=path; - is standard input; repeat for several")
	f.StringVar(&product, "product", "", "product name; taken from the release manifest when --release is given")
	f.StringVar(&releasePath, "release", "", "release bundle to stage during init")
	f.StringSliceVar(&profiles, "profile", nil,
		"deployment profile from the release manifest; repeat, or separate with commas, for several")
	f.StringVar(&runtimeName, "runtime", "",
		"runtime to install with, one the release declares; required when it declares several, and fixed for good")
	f.StringSliceVar(&domains, "domain", nil, "public domain; repeat for several, the first is canonical")
	f.StringVar(&recoveryKey, "recovery-recipient", "", "offline age public key that can decrypt the secret state")
	f.BoolVar(&noRecoveryKey, "no-recovery-recipient", false,
		"proceed without an offline recovery key (losing this machine then loses its secrets)")
	f.StringVar(&suite, "suite", "",
		"the machine key's suite: x25519, or hybrid to start on post-quantum keys; default x25519")
	f.BoolVar(&allowUnencrypted, "allow-unencrypted-disk", false,
		"on a Mac with FileVault off or Windows with BitLocker off, go on, recording secrets.allow_unencrypted_disk: "+
			"anyone with the disk can then read every secret")
	f.BoolVar(&installUnits, "install-units", true, "install the init system's units, systemd's or a Mac's launchd jobs, when it is available; "+
		"a tree under --root gets none")
	f.StringVar(&backupSchedule, "backup-schedule", "", "systemd OnCalendar expression for scheduled backups")
	f.BoolVar(&generate, "generate-secrets", true, "generate every secret the release declares a generator for")
	f.StringArrayVar(&signingKeys, "signing-key", nil,
		"public key a release signature must verify against, minisign's line, mldsa65:<base64> or mldsa87:<base64>; "+
			"repeat for several, and a required signature needs a minisign one. "+
			"Without one, init trusts the key the release ships. On a repair it is checked "+
			"beside the installation's keys and not recorded, and requires a signature only "+
			"with --require-signature")
	f.BoolVar(&requireSig, "require-signature", false,
		"refuse any release that is not signed by a trusted key; on whenever a key is trusted, "+
			"and =false turns it off and trusts no key the release ships")
	f.StringVar(&syncTarget, "sync-target", "",
		"target URL an authority publishes this installation's desired state to; "+
			"sync stays off until sync.enabled is set")
	f.StringVar(&syncAuthority, "sync-authority", "",
		"public keys a desired-state document must be signed with, comma-separated: minisign, and mldsa65 once the authority has one")
	f.StringVar(&syncRecipient, "sync-recipient", "",
		"the authority's age recipient, which this machine's facts are encrypted to")
	f.StringVar(&sourceFile, "source-secret-file", "",
		"a file holding the credential the https:// --release's server wants: a token, or user:password; "+
			"stored as a secret, and sent to that server from now on")
	f.StringVar(&sourceAuth, "source-auth", string(domain.SourceAuthBearer),
		"how --source-secret-file's credential is sent: bearer or basic")
	f.StringVar(&sourceSecret, "source-secret", "",
		"the secret --source-secret-file's credential is stored as (default source_ and the server's name)")
	f.BoolVar(&repair, "repair", false, "restore missing directories on an existing installation")
	f.StringVar(&mode, "mode", "",
		"what this machine is for: dev for a sandbox, or production (the default). "+
			"Fixed at creation and never changeable afterwards")

	return cmd
}

func newApplyCommand(app *App) *cobra.Command {
	var (
		startup  bool
		profiles []string
	)

	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Converge the system to the installed release",
		Long: "Renders configuration and secrets, pulls images, runs migrations,\n" +
			"starts services and waits for health.\n\n" +
			"Idempotent: applying an unchanged system runs nothing and says so.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts := app.operationOptions()
			opts.Startup = startup
			opts.Profiles = profileFlag(profiles)

			return app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				return ops.Apply(ctx, app.Deps, opts)
			})
		},
	}

	f := cmd.Flags()
	f.BoolVar(&startup, "startup", false,
		"boot-time mode: skip pulls when images are local, skip migrations when the schema is current")
	f.StringSliceVar(&profiles, "profile", nil,
		"override the installation's deployment profiles for this run; repeat, or separate with commas, for several")

	return cmd
}

func newUpdateCommand(app *App) *cobra.Command {
	var (
		check       bool
		stage       bool
		unattended  bool
		forgetIndex bool
	)

	var (
		skipBackup bool
		generate   bool
		digest     string
		profiles   []string
		to         string
		allowOlder bool
		set        []string
		setFiles   []string
	)

	cmd := &cobra.Command{
		Use:   "update [bundle]",
		Short: "Install a new release over the current one",
		Long: "Verifies the bundle, checks it against the compatibility the manifest\n" +
			"declares, takes a pre-update backup, stages the release and converges\n" +
			"to it.\n\n" +
			"A failed update rolls back to the release that was running. The database\n" +
			"is never rolled back automatically: when a migration cannot be undone the\n" +
			"release says so, and the answer is a restore from the backup taken here.\n\n" +
			"Takes a bundle path, or --to <version> for a release already fetched into\n" +
			"the release store.",
		Example: "  morzer update ./demo-1.3.0.tar.zst\n" +
			"  morzer update oci://registry.example/demo/bundle:1.3.0 --digest sha256:…\n" +
			"  morzer update --check\n" +
			"  morzer update --to 1.2.0\n" +
			"  morzer update --to 1.1.4 --allow-older",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts := app.operationOptions()
			opts.Profiles = profileFlag(profiles)
			opts.SkipBackup = skipBackup
			opts.NoGenerateSecrets = !generate

			// Three flags turn `update` into a different operation, and
			// each stops short of installing in a different way.
			// Refused together rather than resolved by precedence: an
			// operator who typed two of them meant one, and silently
			// picking would tell them the machine did what they asked.
			if err := oneUpdateMode(check, stage, unattended, to); err != nil {
				return err
			}
			// Going back past what the machine has seen is an
			// operator's decision for one install (RFC 0037 decision
			// 4); a check or a stage installs nothing, and a tick has
			// nobody to make it.
			// Forgetting a channel's index is a stage's preamble: the
			// poll that follows is what reads the channel afresh.
			if forgetIndex && !stage {
				return domain.Usage("--forget-index applies to --stage").
					WithHint("`morzer update --stage --forget-index` forgets the followed channel's " +
						"index and polls it again")
			}
			if allowOlder && (check || stage || unattended) {
				return domain.Usage("--allow-older applies to an install").
					WithHint("pass it with a bundle or --to; --check, --stage and " +
						"--unattended never install an older release")
			}
			// Values for the release an install puts in place (#346);
			// a check or a stage records nothing they could go with, and
			// a tick installs the channel's release, which nobody chose
			// a value for.
			if (len(set) > 0 || len(setFiles) > 0) && (check || stage || unattended) {
				return domain.Usage("--set and --set-file apply to an install").
					WithHint("pass them with a bundle or --to; --check and --stage " +
						"install nothing to record a value with, and --unattended " +
						"leaves a release that needs one staged for update --to <version> --set")
			}
			// Parsed before anything is fetched, so a typo fails with
			// nothing on disk, as `init` parses them.
			params, err := domain.ParseAssignments(set)
			if err != nil {
				return err
			}
			if params, _, err = app.readParameterFiles(params, setFiles); err != nil {
				return err
			}

			// Before everything else an update needs and a check does
			// not: the --skip-backup/--force rule below, the backup
			// engine, the lock and every confirmation. Asking what
			// exists installs nothing, so `update --check
			// --skip-backup` must not fail for a backup option the
			// check never uses.
			if check {
				checkRef := ""
				if len(args) == 1 {
					checkRef = args[0]
				}
				res, err := ops.CheckForUpdate(cmd.Context(), app.Deps,
					ops.UpdateCheckOptions{
						Options: opts, Ref: checkRef, Explicit: true,
					})
				if err != nil {
					return err
				}
				if app.json != nil {
					app.jsonData = res
					return nil
				}
				app.finish(ops.Result{Summary: res.Summary()})
				// After the summary, because the notes are what an
				// operator reads to decide and the summary is what
				// they read to know there is a decision.
				printStagedNotes(cmd.Context(), app)
				return nil
			}
			if unattended {
				// Refused rather than ignored. `--check` and
				// `--stage` both take a reference, so an operator
				// has every reason to expect this one does --
				// and a tick that silently polled the configured
				// channel instead would report success for an
				// operation nobody asked for.
				if len(args) == 1 {
					return domain.Usage(
						"--unattended follows the configured channel and takes no bundle").
						WithHint("`morzer update %s` installs that bundle; "+
							"`--stage %s` fetches it without installing",
							args[0], args[0])
				}
				return runUnattendedTick(cmd, app, opts)
			}
			if stage {
				stageRef := ""
				if len(args) == 1 {
					stageRef = args[0]
				}
				res, err := ops.FollowChannel(cmd.Context(), app.Deps,
					ops.FollowChannelOptions{
						Options: opts, Ref: stageRef, Explicit: true,
						ForgetIndex: forgetIndex,
					})
				if err != nil {
					return err
				}
				if app.json != nil {
					app.jsonData = res
					return nil
				}
				if forgetIndex && res.ForgotIndex == 0 {
					fmt.Fprintf(app.Stream.Err, "no index was accepted from %s, so none was forgotten\n", res.Ref)
				}
				for _, line := range res.Index.Lines(time.Now()) {
					fmt.Fprintf(app.Stream.Err, "warning: %s\n", line)
				}
				app.finish(ops.Result{Summary: res.Summary()})
				if notes := strings.TrimSpace(res.Notes); notes != "" {
					fmt.Fprintf(app.Stream.Err, "\n%s\n", notes)
				}
				return nil
			}

			// Skipping the backup is the one choice here that removes
			// a safety net rather than adding a risk, so it needs the
			// same explicit authorisation a destructive action does.
			//
			// A sandbox is the exception, and the only one: its data is
			// disposable, which is what it is for, and requiring --force
			// on every iteration of a rebuild loop is ceremony that
			// teaches an operator to type --force without reading.
			if skipBackup && !opts.Force && !app.installationIsDev(cmd.Context()) {
				return domain.Usage("--skip-backup also requires --force").
					WithHint("the pre-update backup is what a failed update is recovered from")
			}

			// The backup engine is built from the *current* release,
			// which is what is being backed up. Its absence is only
			// fatal when a backup is actually going to be taken, so
			// the error is left to the step.
			_ = app.attachBackupEngine(cmd.Context())

			ref := ""
			if len(args) == 1 {
				ref = args[0]
			}

			var result ops.Result
			err = app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				var err error
				result, err = ops.Update(ctx, app.Deps, ops.UpdateOptions{
					Options:      opts,
					Ref:          ref,
					To:           to,
					ExpectDigest: digest,
					AllowOlder:   allowOlder,
					Parameters:   params,
				})
				return result, err
			})
			if err == nil {
				app.printUpdatePreview(result)
			}
			return err
		},
	}

	f := cmd.Flags()
	f.BoolVar(&skipBackup, "skip-backup", false,
		"skip the pre-update backup; requires --force and is recorded in the journal")
	f.BoolVar(&generate, "generate-secrets", true,
		"generate the secrets the new release adds with a generator; false leaves them to you")
	f.StringVar(&digest, "digest", "",
		"expected bundle content digest; a mismatch refuses the update")
	f.StringSliceVar(&profiles, "profile", nil,
		"override the installation's deployment profiles for this run; repeat, or separate with commas, for several")
	f.StringVar(&to, "to", "", "install a version already in the release store, instead of a bundle path")
	f.BoolVar(&allowOlder, "allow-older", false,
		"install a release older than the one running, which is otherwise refused; recorded in the journal")
	f.StringArrayVar(&set, "set", nil,
		"set a parameter of the release being installed, as name=value; recorded only if the update succeeds; repeat for several")
	f.StringArrayVar(&setFiles, "set-file", nil,
		"read such a parameter's value from a file, as name=path; - is standard input; repeat for several")
	// Flags are parsed before a completion runs, so --allow-older already
	// read here offers the older releases it would admit.
	_ = cmd.RegisterFlagCompletionFunc("to", app.completeValues(releasesWhere(
		func(v, installed domain.Version) bool {
			return v.GreaterThan(installed) || allowOlder && v.LessThan(installed)
		})))
	f.BoolVar(&check, "check", false,
		"report whether a newer release exists, without installing anything")
	f.BoolVar(&stage, "stage", false,
		"follow the configured channel: fetch and verify what it points at, "+
			"without installing it")
	f.BoolVar(&forgetIndex, "forget-index", false,
		"with --stage: forget the index accepted from the channel, for a vendor who stopped "+
			"publishing one; recorded in the journal")
	f.BoolVar(&unattended, "unattended", false,
		"one scheduled tick: follow the channel, stage, and install only what "+
			"declares a failure cannot need a database restore")

	return cmd
}

// oneUpdateMode refuses a command that asks for two different operations.
//
// `--to` is included because it is the one that installs: pairing it with a flag
// whose whole promise is "this does not install anything" is a contradiction,
// and picking a winner would resolve it in silence.
func oneUpdateMode(check, stage, unattended bool, to string) error {
	named := []string{}
	for _, mode := range []struct {
		on   bool
		flag string
	}{{check, "--check"}, {stage, "--stage"}, {unattended, "--unattended"}} {
		if mode.on {
			named = append(named, mode.flag)
		}
	}
	if to != "" && len(named) > 0 {
		return domain.Usage("%s and --to are alternatives", named[0]).
			WithHint("--to installs a release already in the store; %s stops "+
				"short of installing anything", named[0])
	}
	if len(named) > 1 {
		return domain.Usage("%s are alternatives", strings.Join(named, " and ")).
			WithHint("--check asks what exists, --stage fetches it, and " +
				"--unattended does both and may install; each is one command")
	}
	return nil
}

// runUnattendedTick is what the update timer runs.
//
// Two things make it different from every other command here, and both are
// about being a unit rather than a person.
//
// **A tick that cannot take the lock exits 0.** An operator's backup or apply is
// in the way; the next tick is soon, and queueing would make the start time
// unpredictable. A non-zero exit would also fight `Restart=on-failure` on any
// unit that grew one.
//
// **A staged-but-not-installed release is a success.** That is the configured
// behaviour when the gate refuses or auto-apply is off, and a unit that failed
// every night because a release is waiting would train an operator to ignore it
// -- which is the one outcome worse than not having the timer.
func runUnattendedTick(cmd *cobra.Command, app *App, opts ops.Options) error {
	// A tick that installs takes the same pre-update backup a manual
	// `update` does, so it needs the same engine, wired the same way: from
	// the current release, with its absence left to the backup step.
	_ = app.attachBackupEngine(cmd.Context())

	res, err := ops.RunUnattended(cmd.Context(), app.Deps, ops.UnattendedOptions{Options: opts})

	if errors.Is(err, domain.ErrLocked) {
		// Journalled, because "nothing happened tonight" and "something
		// else was running" are different facts to find at 09:00 --
		// which is equally true of whatever is reading `--json`. An
		// empty payload cannot tell a skipped tick from a tick that
		// found nothing, so the skip is reported in the result's own
		// shape rather than by omission.
		res.Skipped = "another operation holds the lock"
		if app.json != nil {
			app.jsonData = res
			return nil
		}
		fmt.Fprintf(app.Stream.Err,
			"another operation holds the lock; skipping this tick\n")
		return nil
	}
	if err != nil {
		return err
	}

	if app.json != nil {
		app.jsonData = res
		return nil
	}
	app.finish(ops.Result{Summary: res.Summary()})
	return nil
}

// installationIsDev reports whether this machine declared itself a sandbox.
//
// Read here rather than passed down because it gates a *flag check*, before any
// operation is built. An unreadable installation answers false, which is the
// strict reading: a machine whose state cannot be read is not one to relax a
// safety rule for.
func (a *App) installationIsDev(ctx context.Context) bool {
	inst, err := a.Deps.State.LoadInstallation(ctx)
	return err == nil && inst.IsDev()
}

// printStagedNotes shows what a waiting release changes.
//
// Printed by `update --check` because that is where an operator asks whether
// there is anything to do, and the answer "yes, and it is already downloaded"
// is incomplete without the part they are deciding on. Silent when nothing is
// staged, and silent when the bundle ships no notes -- neither is a fault.
//
// Failures here are dropped. A release waiting to be installed is a fact worth
// reporting even if the file describing it cannot be read.
func printStagedNotes(ctx context.Context, app *App) {
	candidate, err := app.Deps.State.UpdateCandidate(ctx)
	if err != nil || !candidate.IsStaged() {
		return
	}

	fmt.Fprintf(app.Stream.Err, "\n%s %s is staged and not installed; "+
		"`morzer update --to %s` applies it\n",
		candidate.Name, candidate.Version, candidate.Version)

	rel, err := release.Load(candidate.Root)
	if err != nil {
		return
	}
	// The vendor's Markdown, as written. Nothing here reflows it: a wrap
	// inserted into a fenced block breaks the command an operator is about
	// to copy, and knowing which lines may be wrapped means parsing
	// Markdown -- which is a renderer, which is what this stopped linking.
	if notes := strings.TrimSpace(release.Notes(rel)); notes != "" {
		fmt.Fprintf(app.Stream.Err, "\n%s\n", notes)
	}
}

// printUpdatePreview follows a planned update's summary with what it risks:
// whether a rollback stays possible afterwards, which images move, and the
// release notes. Only a plan carries one, and `--json` carries it as data.
func (a *App) printUpdatePreview(result ops.Result) {
	data, _ := result.Data.(map[string]any)
	preview, ok := data["preview"].(ops.UpdatePreview)
	if !ok || a.json != nil || a.Flags.quiet {
		return
	}
	w := a.Stream.Err
	to := result.Record.To.String()

	if rb := preview.Rollback; rb != nil {
		switch {
		case rb.RestoreRequired:
			fmt.Fprintf(w, "\nrollback: once %s is installed, going back to %s needs a restore: %s\n", to, rb.To, rb.Reason)
		case len(rb.DroppedParameters) > 0:
			fmt.Fprintf(w, "\nrollback: once %s is installed, `morzer rollback` cannot return to %s: "+
				"the update drops %s, which %s requires and %s does not declare\n",
				to, rb.To, strings.Join(rb.DroppedParameters, ", "), rb.To, to)
		case rb.SchemaChecked:
			fmt.Fprintf(w, "\nrollback: once %s is installed, `morzer rollback` returns to %s without a restore, "+
				"as far as the releases declare\n", to, rb.To)
		case rb.NoDatabase:
			fmt.Fprintf(w, "\nrollback: %s declares rollback_safe: true and keeps no database, so "+
				"`morzer rollback` returns to %s without a restore\n", to, rb.To)
		default:
			fmt.Fprintf(w, "\nrollback: %s declares rollback_safe: true; the database schema is not checked, "+
				"since %s does not declare the schema its migrations produce\n", to, to)
		}

		if len(preview.Images) == 0 {
			fmt.Fprintln(w, "images: unchanged")
		} else {
			fmt.Fprintln(w, "images:")
			for _, img := range preview.Images {
				switch {
				case img.From == "":
					fmt.Fprintf(w, "  %s  added: %s\n", img.Name, img.To)
				case img.To == "":
					fmt.Fprintf(w, "  %s  removed: %s\n", img.Name, img.From)
				default:
					fmt.Fprintf(w, "  %s  %s -> %s\n", img.Name, img.From, img.To)
				}
			}
		}
	}

	// Each boot step the update adds, drops or changes, with its stage. None
	// runs during the update: a step it writes runs from the next boot (RFC
	// 0075 decisions 2 and 35).
	if len(preview.BootSteps) > 0 {
		fmt.Fprintln(w, "boot steps:")
		for _, s := range preview.BootSteps {
			if s.Change == ops.ChangeRemoved {
				fmt.Fprintf(w, "  %s  removed from %s\n", s.Name, s.Stage)
				continue
			}
			fmt.Fprintf(w, "  %s  %s at %s, runs from the next boot\n", s.Name, s.Change, s.Stage)
		}
	}

	// As `update --check` prints them, and for the same reason: they are
	// what an operator reads to decide.
	if notes := strings.TrimSpace(preview.Notes); notes != "" {
		fmt.Fprintf(w, "\n%s\n", notes)
	}
}

func newRollbackCommand(app *App) *cobra.Command {
	var to, restore, confirm, identity string

	cmd := &cobra.Command{
		Use:   "rollback",
		Short: "Return to the previous release",
		Long: "Reports three things separately before acting: whether the containers\n" +
			"can be reversed, whether the current database schema is compatible with\n" +
			"the previous release, and whether a restore is required.\n\n" +
			"Refuses when the answers do not permit a safe return, naming the backup\n" +
			"to restore from instead. The database is never rolled back automatically,\n" +
			"and --force does not override a refusal: it authorises destructive\n" +
			"actions, not incorrect ones.\n\n" +
			"Returns to the immediate previous release by default. Use --to to reach\n" +
			"an older one: each rollback promotes the release it displaced, so a\n" +
			"second rollback without --to returns to where the first started.\n\n" +
			"Where a rollback is refused, --restore returns with a backup taken on the\n" +
			"release returned to, the update's pre-update backup by default: it stops\n" +
			"the release, puts the backup back with the older release's restore hook,\n" +
			"and brings the older release up over it. Destructive, as a restore is:\n" +
			"requires --force and --confirm <installation-id>, and an interrupted one\n" +
			"is finished with `morzer restore --resume --force --confirm <installation-id>`.",
		Example: "  morzer rollback --dry-run\n" +
			"  morzer rollback --to 1.1.0\n" +
			"  morzer rollback --restore --force --confirm inst_01…",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			returning := cmd.Flags().Changed("restore")
			if returning {
				// It reads a backup back, so a missing engine refuses it
				// as it refuses `restore`.
				app.returnsData = true
				if err := app.attachBackupEngine(cmd.Context()); err != nil {
					return err
				}
			} else {
				// Wired so a refusal can name the most recent backup. Its
				// absence only costs the operator a more specific hint.
				_ = app.attachBackupEngine(cmd.Context())
			}

			return app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				result, err := ops.Rollback(ctx, app.Deps, ops.RollbackOptions{
					Options:                 app.operationOptions(),
					To:                      to,
					Restore:                 returning,
					BackupID:                returnBackupID(restore),
					ConfirmedInstallationID: confirm,
					IdentityFile:            identity,
				})

				// The assessment is the point of the command, so
				// it reaches --json output on the refusal path
				// too.
				if app.json != nil {
					app.jsonData = result.Data
				}
				return result, err
			})
		},
	}

	cmd.Flags().StringVar(&to, "to", "",
		"roll back to this installed version rather than the immediate previous one")
	cmd.Flags().StringVar(&restore, "restore", "",
		"return with this backup, taken on the release returned to (the newest such when bare)")
	cmd.Flags().Lookup("restore").NoOptDefVal = " "
	_ = cmd.RegisterFlagCompletionFunc("restore", app.completeValues(backups))
	cmd.Flags().StringVar(&confirm, "confirm", "", "the installation id, typed to confirm --restore")
	cmd.Flags().StringVar(&identity, "identity", "",
		"age identity that can decrypt the backup --restore uses; defaults to this machine's own key")
	_ = cmd.RegisterFlagCompletionFunc("to", app.completeValues(releasesWhere(
		func(v, installed domain.Version) bool { return v.LessThan(installed) })))

	return cmd
}

func newStatusCommand(app *App) *cobra.Command {
	var (
		clearIntervention string
		watch             bool
		interval          time.Duration
	)

	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show what is deployed and whether it is working",
		Long: "Reads the installation, the release pointer, the runtime and the last\n" +
			"backup, and reports them together. Every section degrades on its own: a\n" +
			"Docker daemon that is down costs you the service table and nothing else,\n" +
			"because the question \"what is installed here\" still has an answer.\n\n" +
			"Refuses nothing and changes nothing. `--watch` redraws until interrupted\n" +
			"and needs a terminal, since a redraw in a systemd unit is a log filling\n" +
			"up with copies of one table.",
		Example: "  morzer status\n" +
			"  morzer status --watch --interval 5s\n" +
			"  morzer status --json | jq -e '.data.services[] | select(.state != \"running\")'",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("clear-intervention") {
				// The bare form arrives as NoOptDefVal, a single
				// space (pflag treats "" as "value required").
				// Trimming maps it onto the documented "empty
				// acknowledges the first one held" contract.
				id := strings.TrimSpace(clearIntervention)
				result, err := ops.ClearIntervention(cmd.Context(), app.Deps, id)
				app.finish(result)
				return err
			}

			// A missing backup engine must not make status fail:
			// the command has to work on a machine with no release
			// installed.
			_ = app.attachBackupEngine(cmd.Context())

			if watch {
				return app.watchStatus(cmd.Context(), interval)
			}

			status, err := ops.GetStatus(cmd.Context(), app.Deps)
			if err != nil {
				return err
			}
			return app.render(status)
		},
	}

	f := cmd.Flags()
	f.StringVar(&clearIntervention, "clear-intervention", "",
		"acknowledge an operation that holds the next one back, named as =<id> (empty: the first one the journal holds)")
	f.Lookup("clear-intervention").NoOptDefVal = " "
	f.BoolVar(&watch, "watch", false,
		"refresh the status until interrupted; requires a terminal")
	f.DurationVar(&interval, "interval", 2*time.Second,
		"how often --watch refreshes")

	return cmd
}

func newDoctorCommand(app *App) *cobra.Command {
	var unattended bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Run read-only diagnostics",
		Long: "Checks the host, the tools, the installation, secrets, the runtime and\n" +
			"backups. Every non-ok result carries a suggested remedy.\n\n" +
			"Reports what is wrong: a category with nothing to say is one line, and\n" +
			"--verbose expands every check it ran. Refuses nothing and changes\n" +
			"nothing -- every check is read-only, which is what makes this safe to\n" +
			"run on a machine mid-incident.\n\n" +
			"Exits 3 when any check fails; warnings exit 0, so it works as a\n" +
			"monitoring probe.\n\n" +
			"--unattended is the scheduled run: it sends the notification outbox\n" +
			"first, and notifies one doctor.finished naming the checks that warn or\n" +
			"fail. A run where every check passes notifies nothing.",
		Example: "  morzer doctor\n" +
			"  morzer doctor --verbose            # every check, not just the interesting ones\n" +
			"  morzer doctor --json | jq .summary",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_ = app.attachBackupEngine(cmd.Context())

			run := ops.Doctor
			if unattended {
				run = ops.DoctorUnattended
			}
			report, err := run(cmd.Context(), app.Deps)
			if err != nil {
				return err
			}

			// The plain presenter already streamed each check as it
			// ran; this is the summary. --verbose selects a second
			// view of the same report rather than a flag inside it:
			// a presentation choice has no business travelling
			// through the lifecycle layer and into --json. It is the
			// global flag: a local one shadowed it and dropped its -v.
			var rendered error
			if app.Flags.verbose {
				rendered = app.render(views.Verbose{DoctorReport: report})
			} else {
				rendered = app.render(report)
			}
			if rendered != nil {
				return rendered
			}

			// The exit code reflects the worst result, which is what
			// makes `doctor` usable as a monitoring probe.
			if report.Worst == "fail" {
				return domain.Preflight(nil, "%d diagnostic check(s) failed", report.Summary.Fail).
					WithHint("see the remedies above")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&unattended, "unattended", false,
		"the scheduled run: send the notification outbox, and notify what warns or fails")
	return cmd
}

func newBackupCommand(app *App) *cobra.Command {
	var (
		reason        string
		components    []string
		noVerify      bool
		noPrune       bool
		noPush        bool
		noPruneRemote bool
		noDowntime    bool
		unattended    bool
	)

	cmd := &cobra.Command{
		Use:   "backup",
		Short: "Back up the database, volumes, configuration and secret state",
		Long: "Backs up what the release's hook produces, the project's named\n" +
			"volumes, the configuration and the encrypted secret state.\n\n" +
			"A volume the release has not declared safe to read live is captured\n" +
			"with the services that mount it stopped, because a copy taken while\n" +
			"something is writing is crash-consistent rather than\n" +
			"application-consistent -- what a power cut would have left. Use\n" +
			"--no-downtime to skip those volumes instead; they are then named in\n" +
			"the backup's manifest as uncaptured, so nothing is lost silently.\n\n" +
			"This does not replace the backup hook for anything with a\n" +
			"transaction log. A volume copy of a running database is not a\n" +
			"database backup.\n\n" +
			"Docs: https://morzecrew.github.io/morzer/latest/operating/backups/",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := app.attachBackupEngine(cmd.Context(), withDowntime(!noDowntime)); err != nil {
				return err
			}

			parsed, err := parseComponents(components)
			if err != nil {
				return err
			}

			return app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				return ops.Backup(ctx, app.Deps, ops.BackupOptions{
					Options:     app.operationOptions(),
					Reason:      reason,
					Components:  parsed,
					Verify:      !noVerify,
					Prune:       !noPrune,
					Push:        !noPush,
					PruneRemote: !noPruneRemote,
					Unattended:  unattended,
				})
			})
		},
	}

	f := cmd.Flags()
	f.StringVar(&reason, "reason", "manual", "why this backup was taken; recorded in its manifest")
	f.StringSliceVar(&components, "component", nil,
		"limit the backup to these components: database, files, config, export, manifest, volumes")
	// Named for what it costs, like --no-push: an operator reaching for
	// this is choosing a backup that omits volumes over one that briefly
	// stops services, and the help text should say so rather than leaving
	// them to find out from the manifest afterwards.
	f.BoolVar(&noDowntime, "no-downtime", false,
		"never stop a service to read a volume; volumes that would need it are skipped and reported")
	f.BoolVar(&noVerify, "no-verify", false, "skip re-reading the backup to check its checksums")
	f.BoolVar(&noPrune, "no-prune", false, "skip applying the retention policy afterwards")
	// Named for what it costs rather than for what it does: an operator
	// reaching for this flag should see, in the help text, that they are
	// choosing to leave the backup on the machine it is meant to outlive.
	f.BoolVar(&noPush, "no-push", false,
		"do not copy the backup to the configured targets; it stays only on this machine")
	f.BoolVar(&noPruneRemote, "no-prune-remote", false,
		"skip applying the retention policy on the targets")
	f.BoolVar(&unattended, "unattended", false,
		"the backup timer's run: skipped while the product is stopped by morzer stop")

	cmd.AddCommand(
		newBackupListCommand(app),
		newBackupInspectCommand(app),
		newBackupVerifyCommand(app),
		newBackupTargetCommand(app),
		newBackupPushCommand(app),
		newBackupFetchCommand(app),
	)
	return cmd
}

func newBackupListCommand(app *App) *cobra.Command {
	var (
		remote bool
		read   remoteRead
	)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List backups, newest first",
		Long: "Lists this machine's backups.\n\n" +
			"With --remote, lists what is on the configured targets instead. That\n" +
			"reads only each backup's manifest, which is the one file in a backup\n" +
			"that is not encrypted -- so it works from a machine that has lost every\n" +
			"key it ever had, which is the machine most likely to be running it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireRemoteMode(remote, read); err != nil {
				return err
			}
			if remote || read.target != "" {
				return app.listRemoteBackups(cmd, read)
			}
			if err := app.attachBackupEngine(cmd.Context()); err != nil {
				return err
			}

			backups, err := app.Deps.Backup.List(cmd.Context())
			if err != nil {
				return err
			}

			return app.render(backups)
		},
	}

	f := cmd.Flags()
	f.BoolVar(&remote, "remote", false, "list what is on the configured backup targets")
	f.StringVar(&read.target, "target", "",
		"list one target by URL, whether or not this installation configures it")
	read.bind(f, "list")
	return cmd
}

// requireRemoteMode refuses a credentials file with nothing to apply it to.
//
// Silently ignoring it is the worse failure: an operator who passed credentials
// and got a local listing would reasonably conclude the target holds what this
// machine holds.
func requireRemoteMode(remote bool, read remoteRead) error {
	if read.prefixOnly && read.target == "" {
		// A configured target carries its own setting.
		return domain.Usage("--prefix-only needs --target").
			WithHint("a configured target is read as `backup target add --prefix-only` " +
				"recorded it; name another with --target to read it only under the prefix")
	}
	if (len(read.proxies) > 0 || len(read.proxyCredentials) > 0 || len(read.proxyLoginFiles) > 0) && read.target == "" {
		// A configured target goes through its own proxies.
		return domain.Usage("--proxy needs --target").
			WithHint("a configured target goes through the proxies `backup target add` " +
				"recorded; name another with --target to reach it through a proxy")
	}
	if remote || read.target != "" {
		return nil
	}
	if read.credentialsFile != "" {
		return domain.Usage("--credentials-file needs a target to apply to").
			WithHint("add --remote for the configured targets, or --target <url> for one")
	}
	if read.installation != "" {
		return domain.Usage("--installation needs a target to read").
			WithHint("add --remote for the configured targets, or --target <url> for one")
	}
	return nil
}

// remoteRead is what a command that reads a target was told: which target,
// and whose backups on it (RFC 0062).
type remoteRead struct {
	target          string
	credentialsFile string
	installation    string
	prefixOnly      bool

	// proxies and proxyCredentials reach --target through proxies (RFC
	// 0066 decision 6).
	proxies          []string
	proxyCredentials []string

	// proxyLoginFiles are those proxies' logins read from files, for a
	// machine whose secret state is not readable (#492).
	proxyLoginFiles []string
}

// bind registers the flags every reader shares beside --target, whose help
// differs per command.
func (r *remoteRead) bind(f *pflag.FlagSet, verb string) {
	f.StringVar(&r.credentialsFile, "credentials-file", "",
		"YAML file holding the target's credentials, for a machine whose secret state is not readable yet")
	f.StringVar(&r.installation, "installation", "",
		verb+" one installation's backups, on a machine with no installation")
	f.BoolVar(&r.prefixOnly, "prefix-only", false,
		"read --target only under the installation's prefix, for a credential limited to it")
	bindProxies(f, &r.proxies, &r.proxyCredentials, "reach --target")
	bindProxyLoginFiles(f, &r.proxyLoginFiles)
}

// bindProxies registers --proxy and --proxy-credentials (RFC 0066).
func bindProxies(f *pflag.FlagSet, proxies, logins *[]string, what string) {
	f.StringArrayVar(proxies, "proxy", nil,
		what+" through this proxy (socks5h://, socks5://, http:// or https://); repeat for "+
			"fallbacks, tried in order, never connecting directly")
	f.StringArrayVar(logins, "proxy-credentials", nil,
		"name of a secret holding user:password for the --proxy at the same position; "+
			"repeat once per --proxy, empty for none")
}

// remoteOptions selects a target and whose backups on it a reader reads.
func (a *App) remoteOptions(read remoteRead, creds ports.TargetCredentials) (ops.TargetOptions, error) {
	logins, err := readProxyLogins(read.proxyLoginFiles)
	if err != nil {
		return ops.TargetOptions{}, err
	}
	return ops.TargetOptions{
		Options:      a.operationOptions(),
		URL:          read.target,
		Credentials:  creds,
		Installation: read.installation,
		Product:      a.chosenProduct(),
		PrefixOnly:   read.prefixOnly,

		Proxies:          read.proxies,
		ProxyCredentials: read.proxyCredentials,
		ProxyLogins:      logins,
	}, nil
}

// listRemoteBackups prints what is on a target.
func (a *App) listRemoteBackups(cmd *cobra.Command, read remoteRead) error {
	creds, err := readCredentialsFile(read.credentialsFile)
	if err != nil {
		return err
	}

	target, err := a.remoteOptions(read, creds)
	if err != nil {
		return err
	}
	backups, err := ops.ListRemote(cmd.Context(), a.Deps, target)
	if err != nil {
		return err
	}

	return a.render(backups)
}

// newBackupInspectCommand is `backup inspect` (RFC 0081 decision 14): each
// component of one local backup, as stored and before compression. A remote
// backup's manifest is what `backup list --remote --json` prints.
func newBackupInspectCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "inspect [backup-id]",
		Short: "Show what each component of a backup holds",
		Long: "Shows one of this machine's backups, the most recent when no id is\n" +
			"given: each component with the size it is stored at and the size it\n" +
			"holds before compression, which is what a restore stages, and\n" +
			"what the backup did not capture and why. Reads only the manifest,\n" +
			"so it needs no key. With --json, the manifest itself.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: onlyFirst(app.completeValues(backups)),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := ""
			if len(args) == 1 {
				id = args[0]
			}
			if err := app.attachBackupEngine(cmd.Context()); err != nil {
				return err
			}
			ref, err := app.Deps.ResolveBackup(cmd.Context(), id)
			if err != nil {
				return err
			}
			manifest, err := app.Deps.Backup.Inspect(cmd.Context(), ref)
			if err != nil {
				return err
			}
			return app.render(manifest)
		},
	}
}

func newBackupVerifyCommand(app *App) *cobra.Command {
	var (
		remote bool
		read   remoteRead
	)

	cmd := &cobra.Command{
		Use:   "verify [backup-id]",
		Short: "Re-read a backup and check its checksums",
		Long: "Re-reads a backup and checks it against the checksums in its manifest.\n\n" +
			"With --remote, checks the copy on a target instead. That is a full\n" +
			"transfer and writes nothing: a backup nobody has read back is a hope,\n" +
			"and copying one to a bucket does not change that. Worth running on a\n" +
			"schedule against your oldest retained backup.",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: onlyFirst(app.completeValues(backups)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := requireRemoteMode(remote, read); err != nil {
				return err
			}
			id := ""
			if len(args) == 1 {
				id = args[0]
			}
			if remote || read.target != "" {
				return app.verifyRemoteBackups(cmd, id, read)
			}
			if err := app.attachBackupEngine(cmd.Context()); err != nil {
				return err
			}

			ref, err := app.Deps.ResolveBackup(cmd.Context(), id)
			if err != nil {
				return err
			}
			if err := app.Deps.Backup.Verify(cmd.Context(), ref); err != nil {
				return err
			}

			app.finish(ops.Result{Summary: "backup " + ref.ID + " verified"})
			return nil
		},
	}

	f := cmd.Flags()
	f.BoolVar(&remote, "remote", false,
		"check the copy on the configured backup targets; a full transfer")
	f.StringVar(&read.target, "target", "",
		"verify on one target by URL, whether or not this installation configures it")
	read.bind(f, "verify")
	return cmd
}

// verifyRemoteBackups checks the copies on a target.
func (a *App) verifyRemoteBackups(cmd *cobra.Command, id string, read remoteRead) error {
	creds, err := readCredentialsFile(read.credentialsFile)
	if err != nil {
		return err
	}

	target, err := a.remoteOptions(read, creds)
	if err != nil {
		return err
	}
	result, err := ops.VerifyRemote(cmd.Context(), a.Deps, ops.FetchOptions{
		TargetOptions: target,
		BackupID:      id,
	})
	if err != nil {
		return err
	}
	a.finish(result)
	return nil
}

func newRestoreCommand(app *App) *cobra.Command {
	var (
		backupID   string
		confirm    string
		components []string
		crossInst  bool
		identity   string
	)

	cmd := &cobra.Command{
		Use:   "restore",
		Short: "Restore from a backup",
		Long: "Verifies the backup, stops writers, restores the volumes and then the\n" +
			"database and files, re-applies the release and runs the smoke test.\n\n" +
			"A restored volume holds exactly what the backup held: anything written\n" +
			"to it since is gone, rather than left beside data restored to an\n" +
			"earlier moment. Writing into a volume is refused while a service that\n" +
			"mounts it is running, which is why the services are stopped first.\n\n" +
			"An interrupted restore is finished with --resume, from the step that was\n" +
			"cut off and with the backup and components it was started with. One that\n" +
			"stopped at the release's restore hook cannot be resumed.\n\n" +
			"Destructive: requires --force and --confirm <installation-id>, a resume too.",
		Example: "  morzer backup list\n" +
			"  morzer restore --backup 20261030T065625Z --force --confirm inst_01…\n" +
			"  morzer restore --component database --force --confirm inst_01…\n" +
			"  morzer restore --resume --force --confirm inst_01…",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := app.attachBackupEngine(cmd.Context()); err != nil {
				return err
			}

			parsed, err := parseComponents(components)
			if err != nil {
				return err
			}

			return app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				return ops.Restore(ctx, app.Deps, ops.RestoreOptions{
					Options:                 app.operationOptions(),
					BackupID:                backupID,
					Components:              parsed,
					ConfirmedInstallationID: confirm,
					AllowCrossInstallation:  crossInst,
					IdentityFile:            identity,
				})
			})
		},
	}

	f := cmd.Flags()
	f.StringVar(&backupID, "backup", "", "backup id; the most recent when omitted")
	_ = cmd.RegisterFlagCompletionFunc("backup", app.completeValues(backups))
	f.StringVar(&confirm, "confirm", "", "the installation id, typed to confirm a destructive restore")
	f.StringSliceVar(&components, "component", nil,
		"limit the restore to these components: database, files, config, manifest, volumes "+
			"(secrets names a retired component, still accepted for older backups)")
	f.StringVar(&identity, "identity", "",
		"age identity that can decrypt the backup; defaults to this machine's own key")
	f.BoolVar(&crossInst, "allow-cross-installation", false,
		"restore a backup belonging to a different installation")

	return cmd
}

func newVersionCommand(app *App) *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print version, commit, and supported manifest API versions",
		Long: "This binary's version and build, and the manifest API versions it can\n" +
			"read. The last is the one worth checking against a bundle: a release\n" +
			"declaring an API version not listed here needs a newer manager.\n\n" +
			"With --check it also asks GitHub for the newest published manager\n" +
			"with an archive for this platform, and says whether this one is still\n" +
			"supported. Asking is the consent: no setting gates it.\n\n" +
			"Needs no installation, which is deliberate -- it answers on a bare\n" +
			"machine and on one whose installation will not load.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return app.renderVersion(cmd.Context(), check)
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "ask GitHub for the newest published manager and compare it with this one")
	return cmd
}

// managerRoot is a compiled-in root as `version` prints it.
func managerRoot(k domain.PublicKey) views.ManagerRoot {
	return views.ManagerRoot{Suite: string(k.Suite), ID: k.ID(), Fingerprint: k.Fingerprint()}
}

// renderVersion is `version`, and with check what `--check` adds; `self-update
// --check` says the same and nothing else.
func (a *App) renderVersion(ctx context.Context, check bool) error {
	v := views.Version{
		Version:              a.Build.Version,
		Commit:               a.Build.Commit,
		Built:                a.Build.Date,
		SupportedAPIVersions: apiVersionStrings(),
		ManagerRoots:         []views.ManagerRoot{managerRoot(signed.RootKey())},
	}
	if check {
		res, err := ops.CheckManager(ctx, a.Deps)
		if err != nil {
			return err
		}
		v.Check = &res
	}
	return a.render(v)
}

func newSelfUpdateCommand(app *App) *cobra.Command {
	var (
		check    bool
		to, from string
	)
	cmd := &cobra.Command{
		Use:   "self-update",
		Short: "Replace this manager with a newer published release",
		Long: "Downloads the newest published manager with an archive for this\n" +
			"platform, or the release --to names, verifies its signed checksums\n" +
			"against the key this binary carries, runs it, and puts it in place of\n" +
			"this binary while it holds every installation's lock. No flag or\n" +
			"setting skips the signature.\n\n" +
			"It only moves forward: an older release is refused, and moving back is a\n" +
			"re-run of install.sh. With --from it reads a release's archive,\n" +
			"SHA256SUMS and SHA256SUMS.minisig from a directory and asks nobody;\n" +
			"a SHA256SUMS.sigs there is read too, and refuses the release if malformed.\n" +
			"--dry-run does everything but take the locks and replace the binary.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if check {
				if to != "" || from != "" {
					return domain.Usage("--check compares this manager with the newest release, and takes neither --to nor --from")
				}
				return app.renderVersion(cmd.Context(), true)
			}
			res, err := ops.SelfUpdate(cmd.Context(), app.Deps, ops.SelfUpdateOptions{
				To: to, From: from, DryRun: app.Flags.dryRun, Timeout: app.Flags.timeout,
			})
			if err != nil {
				return err
			}
			return app.render(res)
		},
	}
	cmd.Flags().StringVar(&to, "to", "", "the release to install instead of the newest")
	cmd.Flags().StringVar(&from, "from", "", "a directory holding the release's archive, SHA256SUMS and SHA256SUMS.minisig, "+
		"and SHA256SUMS.sigs when the release publishes one")
	cmd.Flags().BoolVar(&check, "check", false, "only say whether a newer manager is published, as version --check does")
	return cmd
}

// newManagerProofCommand is what a manager runs on the one that would replace
// it, before the swap (spec 0089 §5.4). Hidden, since no operator has a use
// for it, and its answer is a contract with older managers: fields are only
// ever added.
func newManagerProofCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:    "manager-proof",
		Short:  "Say whether this manager can carry on from this machine's state",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if app.json == nil {
				return domain.Usage("manager-proof answers another manager, and only with --json")
			}
			res, err := ops.ProveManager(cmd.Context(), app.Deps, app.depsFor)
			if err != nil {
				return err
			}
			return app.render(res)
		},
	}
}

// depsFor is what a command pointed at product would hold. This command's own
// are put back after.
func (a *App) depsFor(ctx context.Context, product string) (*ops.Deps, error) {
	saved := a.Deps
	defer func() { a.Deps = saved }()
	if err := a.rewireForProduct(ctx, product); err != nil {
		return nil, err
	}
	a.Deps.ProductNamed = true
	return a.Deps, nil
}

// parseComponents validates --component values, naming what is accepted rather
// than silently ignoring a typo.
func parseComponents(names []string) ([]ports.Component, error) {
	if len(names) == 0 {
		return nil, nil
	}

	// Every name the manager understands, not every name it writes: a
	// restore of an older backup may legitimately name a retired component,
	// and refusing the word would make the retirement a refusal to restore.
	valid := map[string]ports.Component{}
	for _, c := range ports.KnownComponents {
		valid[string(c)] = c
	}

	out := make([]ports.Component, 0, len(names))
	for _, name := range names {
		c, ok := valid[strings.TrimSpace(strings.ToLower(name))]
		if !ok {
			known := slices.Sorted(maps.Keys(valid))
			return nil, domain.Usage("unknown backup component %q", name).
				WithHint("valid components: %s", strings.Join(known, ", "))
		}
		out = append(out, c)
	}
	return out, nil
}

// readSecretValue reads a secret without echoing it and without putting it in
// argv.
//
// stdin is the only supported channel. A --value flag would place the
// credential in the process table, where any local user can read it.
func (a *App) readSecretValue(ctx context.Context, prompt string) (domain.Secret, error) {
	// Not a terminal means piped: read it whole and strip exactly one
	// trailing newline, which is what `echo secret | morzer secret set x`
	// produces.
	//
	// The question used to be asked of `os.Stdin` directly, by way of its
	// mode bits. Asking the App's own reader answers the same question and
	// gives the piped path -- the one every script takes -- something that
	// can drive it.
	if !ui.IsTerminal(a.Stream.In) {
		data, err := readAllCtx(ctx, a.Stream.In)
		if err != nil {
			return domain.Secret{}, err
		}
		return domain.NewSecret(strings.TrimSuffix(string(data), "\n")), nil
	}

	value, err := readPassword(ctx, a.Stream.In, a.Stream.Err, prompt)
	if err != nil {
		return domain.Secret{}, err
	}
	// Echo is off, so a paste that landed twice, from the wrong clipboard or
	// not at all looks the same as one that worked. The count is the one sign
	// of which, and it is asked about before anything is stored or restarted.
	// An empty value is refused by the caller, so there is nothing to confirm.
	if value != "" && !a.Flags.yes {
		if err := confirmLength(ctx, a.Stream.In, a.Stream.Err, utf8.RuneCountInString(value)); err != nil {
			return domain.Secret{}, err
		}
	}
	return domain.NewSecret(value), nil
}

// readAll reads a piped secret, bounded.
//
// The bound is not politeness: without it, `morzer secret set x < /dev/zero`
// is the manager filling its own memory. A secret larger than a megabyte is
// not a secret.
// readAllCtx is readAll racing the context: a pipe that never delivers EOF
// would otherwise hold the first Ctrl-C's cancellation hostage until the
// second one force-kills. The abandoned goroutine stays blocked on the fd;
// the process exit that follows cancellation is what releases it.
func readAllCtx(ctx context.Context, r io.Reader) ([]byte, error) {
	type outcome struct {
		data []byte
		err  error
	}
	read := make(chan outcome, 1)
	go func() {
		d, err := readAll(r)
		read <- outcome{d, err}
	}()
	select {
	case <-ctx.Done():
		return nil, domain.Interrupted("cancelled while reading the value from stdin")
	case res := <-read:
		return res.data, res.err
	}
}

func readAll(r io.Reader) ([]byte, error) {
	const max = 1 << 20

	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, domain.Internal(err, "cannot read the value")
	}
	if len(data) > max {
		return nil, domain.Usage("the value on stdin is unreasonably large")
	}
	return data, nil
}

// releaseManifest is the manifest `--release` names, for an `init` told no
// product and for the wizard's profiles.
//
// A bundle on disk is read where it is, at the location the reference parsed
// to, so `file:///abs/bundle` works as a plain path does: a directory or an
// archive, through ManifestAt, because joining `manifest.yaml` onto whichever
// `--release` named failed for an archive. A reference goes through the
// release source, as staging does, and the source keeps what it downloaded for
// the staging that follows. Read as a path, `oci://` became
// `oci:/…/manifest.yaml` (#297).
func (a *App) releaseManifest(ctx context.Context, releasePath string) (domain.Manifest, error) {
	ref, err := ports.ParseRef(releasePath)
	if err != nil {
		return domain.Manifest{}, err
	}
	if ref.IsLocal() {
		return release.ManifestAt(ref.Location)
	}
	resolved, err := a.Deps.Source.Resolve(ctx, ref)
	if err != nil {
		return domain.Manifest{}, err
	}
	return resolved.Manifest, nil
}

// profileFlag is `--profile` as given, a name, a comma list or the flag
// repeated, with each name trimmed as `config set installation.profile` trims
// it (RFC 0053 decision 8).
func profileFlag(values []string) []string {
	for i := range values {
		values[i] = strings.TrimSpace(values[i])
	}
	return values
}

// returnBackupID is the backup --restore names. The bare form arrives as
// NoOptDefVal, a single space: the newest backup taken on the release returned
// to.
func returnBackupID(flag string) string {
	if flag == " " {
		return ""
	}
	return flag
}
