package cli

import (
	"context"
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/views"
)

// newListCommand builds the machine listing, which is registered twice.
//
// `morzer ls` is what somebody types after logging into a machine they do not
// know; `morzer installation list` is where the noun hierarchy puts it. Both,
// because the cost is this parameter -- and one constructor rather than a cobra
// alias because an alias is a second name at the *same* level, and the whole
// point of the short one is that it is at the top.
func newListCommand(app *App, use string) *cobra.Command {
	var status bool

	cmd := machineScope(&cobra.Command{
		Use:   use,
		Short: "List the installations on this machine",
		Long: "A machine may hold several installations: every path, every systemd\n" +
			"unit and every lock is keyed by product name, so two of them never\n" +
			"share anything the manager owns.\n\n" +
			"Read from the state files alone — no Docker call, no lock, no network —\n" +
			"so it answers on a machine whose daemon is down, which is when somebody\n" +
			"is usually asking what is on the box. --status adds what is running, at\n" +
			"the cost of one runtime query per installation.\n\n" +
			"An installation whose state will not load is listed with the reason\n" +
			"rather than left out: the moment its state breaks is the moment it must\n" +
			"not look absent. Each installation is then operated on its own terms —\n" +
			"there is no --all, because three deployments have three releases,\n" +
			"three gates and three windows of downtime.",
		Example: "  morzer ls\n" +
			"  morzer ls --status\n" +
			"  morzer ls --json | jq -r '.data[] | select(.problem) | .product'",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			entries, err := ops.ListInstallations(cmd.Context(), app.Deps,
				ops.ListOptions{Status: status})
			if err != nil {
				return err
			}
			// --status selects a second view of the same listing,
			// the way `doctor --verbose` does: the extra column is a
			// presentation of what was asked for, and `--json`
			// carries the same array either way -- with a `services`
			// key on each row when it was asked for, absent when it
			// was not.
			if status {
				return app.render(views.WithServices(entries))
			}
			return app.render(entries)
		},
	})

	cmd.Flags().BoolVar(&status, "status", false,
		"ask each installation's runtime what is running (one Docker call per row)")

	return cmd
}

func newInstallationCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "installation",
		Short: "List, export, rebuild and remove installations on this machine",
		Long: "A machine may hold several installations, keyed by product name. `list`\n" +
			"says which — `morzer ls` is the same command, at the top level where\n" +
			"somebody on an unfamiliar host will look for it.\n\n" +
			"An installation export carries the identity of a deployment and its\n" +
			"encrypted secret state, so a lost machine can be rebuilt from an offline\n" +
			"recovery key. It carries no application data: `morzer backup` owns that.\n\n" +
			"`describe` is the other export: plaintext, readable, and safe to commit,\n" +
			"because it holds the names of secrets rather than their values.\n\n" +
			"`remove` takes one installation off the machine and keeps its data unless\n" +
			"told to --purge it. `rotate-signing-key` replaces the key the machine signs\n" +
			"its own statements with.\n\n" +
			"Docs: https://morzecrew.github.io/morzer/latest/reference/installation-commands/",
	}

	cmd.AddCommand(
		newListCommand(app, "list"),
		// `export` reads this installation and so needs one chosen.
		// `import` chooses its own: the product comes out of the export
		// file, and the graph is rebuilt around it mid-run.
		installationScope(newInstallationExportCommand(app)),
		installationScope(newInstallationDescribeCommand(app)),
		machineScope(newInstallationImportCommand(app)),
		installationScope(newInstallationRemoveCommand(app)),
		installationScope(newInstallationRotateSigningKeyCommand(app)),
	)
	return cmd
}

func newInstallationRotateSigningKeyCommand(app *App) *cobra.Command {
	var abandon bool
	cmd := &cobra.Command{
		Use:   "rotate-signing-key",
		Short: "Replace the key this machine signs its own statements with",
		Long: "Mints a new signing key and retires the current one into\n" +
			"signing.previous_keys, so everything it signed still verifies -- as\n" +
			"signed by a predecessor, never as the current key.\n\n" +
			"Rotation protects the future and repairs nothing. After a suspected\n" +
			"compromise, everything the old key signed stays suspect, including what\n" +
			"looks old: whoever holds it can back-date a statement. The retirement time\n" +
			"is history for you, not a check any verifier makes.\n\n" +
			"An operation like any other: journaled, attested with the new key, and\n" +
			"planned by --dry-run. --resume finishes one that was interrupted;\n" +
			"--abandon ends one that cannot finish, as when a staged key is gone,\n" +
			"keeping each new key that moved into place.",
		Example: "  morzer installation rotate-signing-key --dry-run\n" +
			"  morzer installation rotate-signing-key\n" +
			"  morzer installation rotate-signing-key --abandon",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				if abandon {
					return ops.AbandonRotation(ctx, app.Deps, app.operationOptions())
				}
				return ops.RotateSigningKey(ctx, app.Deps, app.operationOptions())
			})
		},
	}
	cmd.Flags().BoolVar(&abandon, "abandon", false,
		"end a stopped rotation with the keys in place, rather than finish it")
	return cmd
}

func newInstallationRemoveCommand(app *App) *cobra.Command {
	var (
		purge, backup bool
		confirm       string
	)

	cmd := &cobra.Command{
		Use:   "remove",
		Short: "Take an installation off this machine",
		Long: "Removes the systemd units, the containers, the releases and the images\n" +
			"only they named, the rendered secrets, the configuration, the signing key\n" +
			"and the manager's record of the installation.\n\n" +
			"Keeps the data and what unlocks it: the named volumes of a Compose or\n" +
			"Quadlet project, the data and backup directories, the attestations, the\n" +
			"journal, the secret state and the machine key, and the services' logs\n" +
			"under launchd or scm. --purge removes those too. Nothing on a backup\n" +
			"target is removed either way; the removal's own attestation is pushed\n" +
			"there.\n\n" +
			"--backup takes the backup `morzer backup` takes first, verified and\n" +
			"pushed to every configured target, under the removal's lock; if it\n" +
			"fails, nothing is removed. With --purge it needs a backup target\n" +
			"outside the installation and a recipient other than the machine key,\n" +
			"since --purge removes the local backups and the machine key.\n\n" +
			"Destructive: requires --force, and on a production installation\n" +
			"--confirm <installation-id> as well. A machine left by a failed first\n" +
			"install, with no installation record, is cleaned with --product. A plan\n" +
			"is confirmed like the removal, so --dry-run takes the same flags.",
		Example: "  morzer installation remove --dry-run --force --confirm inst_01K2Z9X7QK\n" +
			"  morzer installation remove --force --confirm inst_01K2Z9X7QK\n" +
			"  morzer installation remove --product demo --force --purge\n" +
			"  morzer installation remove --force --confirm inst_01K2Z9X7QK --backup --purge",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			// As `morzer backup` attaches it, and refused the same way: a
			// removal asked to back up first does not start without the
			// means to.
			// A resume past the backup has no release left to build an
			// engine from, and needs none; the removal says whether it does.
			if backup {
				if err := app.attachBackupEngine(cmd.Context(), withDowntime(true)); err != nil && !app.Flags.resume {
					return err
				}
			}
			var report ops.RemoveReport
			err := app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				res, err := ops.Remove(ctx, app.Deps, ops.RemoveOptions{
					Options:                 app.operationOptions(),
					Purge:                   purge,
					ConfirmedInstallationID: confirm,
					Backup:                  backup,
				})
				report, _ = res.Data.(ops.RemoveReport)
				return res, err
			})
			if err != nil {
				return err
			}
			printRemovalKept(app, report)
			printUnitsLeftForTree(app, unitsWrittenForTree(machineUnitDir, app.Deps.Paths), report.DryRun)
			return nil
		},
	}

	cmd.Flags().BoolVar(&purge, "purge", false,
		"also remove the named volumes, data, backups, logs, attestations, secret "+
			"state and machine key")
	cmd.Flags().StringVar(&confirm, "confirm", "",
		"the installation id, typed to confirm removing a production installation")
	cmd.Flags().BoolVar(&backup, "backup", false,
		"take a backup first, as morzer backup does, and remove nothing if it fails")
	return cmd
}

// printRemovalKept says what a removal left and where, because the operator
// who asked for one cannot be expected to know the layout (#158).
func printRemovalKept(app *App, report ops.RemoveReport) {
	body := slices.Clone(report.Kept)
	if report.VolumesKept {
		body = append(body, "the named volumes of the runtime's project")
	}
	if len(body) == 0 {
		return
	}
	title := "kept"
	if report.DryRun {
		title = "would keep"
	}
	app.notice(ui.Callout{Title: title, Body: body})
}

// printUnitsLeftForTree names the unit an earlier version wrote for a tree
// under --root in the machine's directory, which the removal leaves: it, and
// the units beside it, carry the names the machine's installation of the
// product uses, so the tree claims none of them (#821). Said, since nothing
// else tells the operator they still name the tree the removal took away.
func printUnitsLeftForTree(app *App, unit string, dryRun bool) {
	if unit == "" {
		return
	}
	title := "left in place"
	if dryRun {
		title = "would leave in place"
	}
	product := app.Deps.Paths.Product
	app.notice(ui.Callout{Title: title, Body: []string{
		unit + " names this tree's installation file: an earlier morzer wrote it, and the units beside it, " +
			"for this tree under the names the machine's installation of " + product + " uses, " +
			"and a tree under --root claims none of them",
		"remove them by hand, or, where the machine holds an installation of " + product +
			", run `morzer init --repair --install-units` for it, which writes its own back",
	}})
}

func newInstallationExportCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "export <path>",
		Short: "Write the installation identity and secret state to a file",
		Long: "The export contains the installation record, the encrypted secret state\n" +
			"and the list of who can decrypt it. It contains no plaintext secret and\n" +
			"no application data.\n\n" +
			"Store it somewhere the machine it came from cannot reach. An export kept\n" +
			"only on the host it describes protects nothing.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				return ops.Export(ctx, app.Deps, ops.ExportOptions{
					Options: app.operationOptions(),
					Path:    args[0],
				})
			})
		},
	}
}

func newInstallationImportCommand(app *App) *cobra.Command {
	var (
		identity        string
		fromBackup      bool
		targetURL       string
		credentialsFile string
		installation    string
		prefixOnly      bool
		proxies         []string
		proxyLogins     []string
		proxyLoginFiles []string
		mode            string
		installUnits    bool
		lowerFloor      string
	)

	cmd := &cobra.Command{
		Use:   "import [<path> | --from-backup [<id>]]",
		Short: "Rebuild this machine from an export and a recovery key",
		Long: "Restores the installation with its ORIGINAL id, so backups taken by the\n" +
			"machine that was lost remain restorable. Generates a new machine key for\n" +
			"this host and revokes the old one, and installs the init system's units,\n" +
			"systemd's or launchd's jobs on a Mac, as `init` does, unless\n" +
			"--install-units=false.\n\n" +
			"The identity comes from an export file, or with --from-backup out of a\n" +
			"backup you already have — every backup carries one, encrypted to the\n" +
			"recovery keys alone, so a recovery key and a backup are enough.\n\n" +
			"It does not install a release and does not restore data. The sequence is:\n" +
			"import, then `morzer update <bundle>`, then `morzer restore`.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// With --from-backup the argument is a backup id; without
			// it, the path of an export file. One positional, two
			// meanings, disambiguated by the flag that is already
			// there — which is what keeps `--from-backup` usable with
			// no id at all, the case the design treats as ordinary.
			if !fromBackup && len(args) == 0 {
				return domain.Usage("no export was given").
					WithHint("pass the path to an export file, or --from-backup to " +
						"read the identity out of a backup you already have")
			}
			// Refused rather than ignored. An operator who mistyped
			// this during a recovery has to learn it from the
			// command, not from an import that quietly read a
			// different artifact than the one they named.
			if !fromBackup && (targetURL != "" || credentialsFile != "") {
				return domain.Usage(
					"--target and --credentials-file need --from-backup").
					WithHint("they say which *backup* to read the identity out of; " +
						"an export file is read from the path you gave")
			}
			if prefixOnly && targetURL == "" {
				return domain.Usage("--prefix-only needs --target").
					WithHint("it says how to read the target the backup is on")
			}
			if (len(proxies) > 0 || len(proxyLogins) > 0 || len(proxyLoginFiles) > 0) && targetURL == "" {
				return domain.Usage("--proxy needs --target").
					WithHint("it says how to reach the target the backup is on")
			}
			if installation != "" && targetURL == "" {
				// Whose backups to read on a target. The backups
				// on this machine are its own, so there is nothing
				// for it to choose between without one.
				return domain.Usage("--installation needs --target").
					WithHint("name the target holding that installation's backups, e.g. " +
						"--target s3://backups.example/demo")
			}
			if credentialsFile != "" && targetURL == "" {
				// An empty URL means "every target the installation
				// configures", and a machine being rebuilt has no
				// installation to read them from -- so this would
				// fail with a message about targets rather than
				// about the flag that is missing.
				return domain.Usage("--credentials-file needs --target").
					WithHint("name the target the credentials are for, e.g. " +
						"--target s3://backups.example/demo")
			}

			if identity == "" {
				return domain.Usage("an offline recovery identity is required").
					WithHint("pass --identity <file>, the private key printed by " +
						"`morzer secret recipients generate-recovery-key`")
			}

			// The export is read before the paths are rebuilt: every
			// managed directory derives from the product name, and
			// on a rebuilt machine the export is the only place it
			// is written down.
			var (
				export domain.InstallationExport
				source string
				notes  []string
			)
			if fromBackup {
				id := ""
				if len(args) == 1 {
					id = args[0]
				}
				found, err := readBackupIdentity(cmd.Context(), app, id, identity, remoteRead{
					target: targetURL, credentialsFile: credentialsFile,
					installation: installation, prefixOnly: prefixOnly,
					proxies: proxies, proxyCredentials: proxyLogins, proxyLoginFiles: proxyLoginFiles,
				})
				if err != nil {
					return err
				}
				export, source = found.Export, "backup "+found.Backup.ID
				notes = ops.DescribeBackupExport(found)
			} else {
				var err error
				if export, err = ops.LoadExport(args[0]); err != nil {
					return err
				}
				source = args[0]
			}

			app.Flags.product = export.Installation.Product
			if err := app.rewireForProduct(cmd.Context(), export.Installation.Product); err != nil {
				return err
			}

			parsedMode, err := domain.ParseMode(mode)
			if err != nil {
				return err
			}

			err = app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				return ops.Import(ctx, app.Deps, ops.ImportOptions{
					Options:      app.operationOptions(),
					SourcePath:   source,
					Export:       export,
					IdentityFile: identity,
					Mode:         parsedMode,
					ModeSet:      cmd.Flags().Changed("mode"),
					InstallUnits: installUnits,
					LowerFloor:   lowerFloor,
				})
			})
			if err != nil {
				return err
			}

			// Where the identity came from, on stderr in every mode.
			//
			// Not gated on plain output: the staleness note is a
			// warning, `--json` puts the result on stdout, and a
			// warning an operator loses by asking for machine-
			// readable output is a warning that disappears exactly
			// where a script cannot notice it either.
			if !app.Flags.quiet {
				for _, note := range notes {
					fmt.Fprintf(app.Stream.Err, "%s\n", note)
				}
			}
			if app.json == nil && !app.Flags.quiet {
				printImportNextSteps(app, export)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&identity, "identity", "",
		"private age identity that can decrypt the export")
	cmd.Flags().BoolVar(&fromBackup, "from-backup", false,
		"read the identity out of a backup rather than an export file; "+
			"with no id, the newest backup that carries one")
	cmd.Flags().StringVar(&targetURL, "target", "",
		"read the backup from this target rather than from this machine")
	cmd.Flags().StringVar(&credentialsFile, "credentials-file", "",
		"credentials for --target, when the secret store that held them is gone")
	cmd.Flags().StringVar(&installation, "installation", "",
		"read this installation's backups on --target, when it holds several")
	cmd.Flags().BoolVar(&prefixOnly, "prefix-only", false,
		"read --target only under the installation's prefix, for a credential limited to it")
	bindProxies(cmd.Flags(), &proxies, &proxyLogins, "reach --target")
	bindProxyLoginFiles(cmd.Flags(), &proxyLoginFiles)
	cmd.Flags().StringVar(&mode, "mode", "",
		"dev rebuilds as a sandbox, which also drops the export's backup "+
			"targets. Omitted keeps whatever the export was; a sandbox can never "+
			"be imported as production")
	cmd.Flags().BoolVar(&installUnits, "install-units", true,
		"install the init system's units, systemd's or a Mac's launchd jobs, when it is available; "+
			"a tree under --root gets none")
	cmd.Flags().StringVar(&lowerFloor, "lower-floor", "",
		"secrets lets an export of a lower secrets floor replace the installation here, moving "+
			"a machine identity of another suite aside; journaled and attested")
	return cmd
}

// readBackupIdentity gets an export out of a backup, here or on a target.
//
// The remote path exists because of a circle RFC 0009 named: on a rebuilt
// machine the bucket credentials are in the secret state, the secret state is
// in the backup, and the backup is in the bucket. `--credentials-file` is how
// an operator breaks it from outside — and the whole point of fetching one
// named file is that breaking it costs kilobytes rather than the archive.
func readBackupIdentity(
	ctx context.Context, app *App, backupID, identity string, read remoteRead,
) (ops.BackupExport, error) {
	if read.target == "" && read.credentialsFile == "" {
		return ops.ExportFromBackup(app.Deps.Paths, ops.ExportFromBackupOptions{
			BackupID:     backupID,
			IdentityFile: identity,
		})
	}

	creds, err := readCredentialsFile(read.credentialsFile)
	if err != nil {
		return ops.BackupExport{}, err
	}
	target, err := app.remoteOptions(read, creds)
	if err != nil {
		return ops.BackupExport{}, err
	}
	return ops.ExportFromRemoteBackup(ctx, app.Deps, target, backupID, identity)
}

// printImportNextSteps says what an operator must do next, and the one thing
// they must not forget.
//
// A recovery is the moment an operator is least able to reconstruct a sequence
// from documentation, so the sequence is printed where they already are.
func printImportNextSteps(app *App, export domain.InstallationExport) {
	step := "1. morzer update <bundle>   # no release was recorded"
	if !export.Release.IsZero() {
		step = fmt.Sprintf("1. morzer update <bundle>   # %s %s was running",
			export.Release.Name, export.Release.Version)
	}

	app.notice(ui.Callout{
		Title: "next",
		Body: []string{
			fmt.Sprintf("The installation id %s was assumed from %s. Decommission "+
				"that machine: two live hosts sharing an installation id will "+
				"confuse every backup you take.", export.Installation.ID, hostLabel(export)),
			step,
			fmt.Sprintf("2. morzer restore --force --confirm %s", export.Installation.ID),
			"3. morzer doctor",
		},
	})
}

func hostLabel(export domain.InstallationExport) string {
	if export.SourceHost == "" {
		return "the exported installation"
	}
	return export.SourceHost
}
