package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/views"
)

func newSecretCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "secret",
		Short: "Manage the encrypted secret state",
		Long: "Secrets live encrypted in secrets.sops.yaml and are rendered to tmpfs\n" +
			"for the product to read. Values are never printed, never passed in argv,\n" +
			"and never written to the journal.\n\n" +
			"Docs: https://morzecrew.github.io/morzer/latest/reference/secret-commands/",
	}

	cmd.AddCommand(
		newSecretListCommand(app),
		newSecretSetCommand(app),
		newSecretGenerateCommand(app),
		newSecretRemoveCommand(app),
		newSecretRotateCommand(app),
		newSecretEditCommand(app),
		newSecretRenderCommand(app),
		newSecretRecipientsCommand(app),
	)
	return cmd
}

func newSecretListCommand(app *App) *cobra.Command {
	var describe bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List secret names, fingerprints and metadata — never values",
		Long: "Names, fingerprints, lengths and when each was last changed. Never a\n" +
			"value: the fingerprint is a truncated hash, which is what lets two\n" +
			"installations be compared without either of them printing a secret.\n\n" +
			"--describe adds, beneath the table, what the installed release says\n" +
			"about each secret listed. --json is the same either way.\n\n" +
			"There is no flag that prints a value. `secret render` writes them to the\n" +
			"tmpfs directory the product reads, and that is the only way out.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			metadata, err := app.Deps.Secrets.Metadata(cmd.Context())
			if err != nil {
				return err
			}
			// --json is the listing alone, whichever was asked: the
			// descriptions are in no secret listing's contract, and a
			// release that cannot be read must not fail a script that
			// never wanted them.
			if !describe || app.json != nil {
				return app.render(metadata)
			}
			schema, _, err := app.installedSecretSchema(cmd.Context())
			if err != nil {
				return err
			}
			return app.render(views.DescribedSecrets{Secrets: metadata, Schema: schema})
		},
	}
	cmd.Flags().BoolVar(&describe, "describe", false,
		"show what the release says about each secret beneath the table")
	return cmd
}

func newSecretSetCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "set <name>",
		Short: "Set a secret, reading the value from the terminal or stdin",
		Long: "The value is read without echo from the terminal, or from stdin when it\n" +
			"is piped. There is no flag for the value: argv is world-readable through\n" +
			"/proc, so a credential passed that way is a credential published.\n\n" +
			"At a terminal it then says how many characters it read and asks before\n" +
			"storing them, so a paste that landed twice or not at all is caught before\n" +
			"any service restarts. --yes stores without asking.",
		Example: "  morzer secret set db_password                  # prompts, without echo\n" +
			"  printf %s \"$PASSWORD\" | morzer secret set db_password",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]

			// Before the value is asked for or stored: the render after
			// would refuse, leaving the stored value changed and the
			// services on the old one (RFC 0055 decision 5).
			if err := app.Deps.RefuseUnencryptedDisk(cmd.Context()); err != nil {
				return err
			}
			value, err := app.readSecretValue(cmd.Context(), fmt.Sprintf("value for %s: ", name))
			if err != nil {
				return err
			}
			if value.IsEmpty() {
				return domain.Usage("the value is empty").
					WithHint("use `morzer secret remove %s` to delete a secret", name)
			}
			if err := app.refuseEnvValue(cmd.Context(), name, value.Reveal()); err != nil {
				return err
			}
			// And again: the prompt may have been open while it changed.
			if err := app.Deps.RefuseUnencryptedDisk(cmd.Context()); err != nil {
				return err
			}

			if err := app.Deps.Secrets.Set(cmd.Context(), name, value); err != nil {
				return err
			}

			// Only the services that declare a dependency on this
			// secret are restarted. Restarting the whole project
			// would turn a credential rotation into a full outage.
			restarted, err := app.restartDependents(cmd.Context(), []string{name})
			if err != nil {
				return err
			}

			app.finish(ops.Result{Summary: secretChangeSummary("set", name, restarted)})
			return nil
		},
	}
}

func newSecretGenerateCommand(app *App) *cobra.Command {
	var (
		length   int
		kind     string
		alphabet string
	)

	cmd := &cobra.Command{
		Use:   "generate <name>",
		Short: "Generate a secret using the release's declared generator",
		Long: "Generates a value of the kind, length and alphabet the release declares\n" +
			"for this secret, and restarts only the services that depend on it.\n\n" +
			"The flags override the declaration for one run. Overriding the length of\n" +
			"a secret whose consumer expects a fixed width is how a deployment starts\n" +
			"failing on a value that looks correct.",
		Example: "  morzer secret generate db_password\n" +
			"  morzer secret generate api_token --kind hex --length 32",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]

			// Before the value is asked for or stored: the render after
			// would refuse, leaving the stored value changed and the
			// services on the old one (RFC 0055 decision 5).
			if err := app.Deps.RefuseUnencryptedDisk(cmd.Context()); err != nil {
				return err
			}
			gen, err := app.generatorFor(cmd.Context(), name, kind, length, alphabet)
			if err != nil {
				return err
			}

			if err := app.Deps.Secrets.Generate(cmd.Context(), name,
				ports.GenSpec{Generator: gen}); err != nil {
				return err
			}

			restarted, err := app.restartDependents(cmd.Context(), []string{name})
			if err != nil {
				return err
			}

			app.finish(ops.Result{Summary: secretChangeSummary("generated", name, restarted)})
			return nil
		},
	}

	f := cmd.Flags()
	f.IntVar(&length, "length", 0, "override the declared length")
	f.StringVar(&kind, "kind", "", "override the generator: password, hex, base64, uuid, age-key, age-hybrid-key")
	f.StringVar(&alphabet, "alphabet", "", "override the password alphabet")

	return cmd
}

func newSecretRotateCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "rotate <name>",
		Short: "Replace a secret with a freshly generated value",
		Long: "Generates a new value of the same shape and restarts only the services\n" +
			"the release declares as depending on it.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]

			// Before the value is asked for or stored: the render after
			// would refuse, leaving the stored value changed and the
			// services on the old one (RFC 0055 decision 5).
			if err := app.Deps.RefuseUnencryptedDisk(cmd.Context()); err != nil {
				return err
			}
			gen, err := app.generatorFor(cmd.Context(), name, "", 0, "")
			if err != nil {
				return err
			}

			if err := app.Deps.Secrets.Rotate(cmd.Context(), name,
				ports.GenSpec{Generator: gen, Overwrite: true}); err != nil {
				return err
			}

			restarted, err := app.restartDependents(cmd.Context(), []string{name})
			if err != nil {
				return err
			}

			app.finish(ops.Result{Summary: secretChangeSummary("rotated", name, restarted)})
			return nil
		},
	}
}

func newSecretRemoveCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Delete a secret",
		Long: "Removes the value from the encrypted state, then renders the secrets\n" +
			"again and restarts the services that declare it, as `secret set` does.\n" +
			"An optional secret's file is left empty.\n\n" +
			"Refuses when the installed release declares the secret required, because\n" +
			"the next `apply` would fail on a machine that was working a moment ago.\n" +
			"`--force` is how you say you mean it. A required secret is not rendered\n" +
			"without a value, so then nothing is rendered or restarted, and the\n" +
			"services that read it keep the old value until it is set again.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]

			// Removing a secret the release requires would make the
			// next `apply` fail, so it needs an explicit --force.
			schema, _, err := app.installedSecretSchema(cmd.Context())
			if err != nil {
				return err
			}
			decl, declared := schema.Declaration(name)
			required := declared && decl.Required
			if required && !app.Flags.force {
				return domain.Usage(
					"secret %q is required by the installed release", name).
					WithHint("removing it will make the next `apply` fail; pass --force if you mean to")
			}
			// Before anything is removed: the render after would refuse,
			// leaving the services on the old value (RFC 0055 decision 5).
			if err := app.Deps.RefuseUnencryptedDisk(cmd.Context()); err != nil {
				return err
			}

			if err := app.Deps.Secrets.Remove(cmd.Context(), name); err != nil {
				return err
			}

			if required {
				// The render refuses a required secret with no value, and
				// would fail with the removal already stored (#454).
				app.notice(ui.Callout{Title: "not restarted", Body: []string{
					fmt.Sprintf("The installed release requires %s, and a required secret is not "+
						"rendered without a value, so nothing was rendered or restarted.", name),
					fmt.Sprintf("The services that read it keep the old value until `morzer secret set %s` "+
						"stores a new one. Until then the next `apply` fails.", name),
				}})
				app.finish(ops.Result{Summary: "removed secret " + name})
				return nil
			}

			restarted, err := app.restartDependents(cmd.Context(), []string{name})
			if err != nil {
				return err
			}
			app.finish(ops.Result{Summary: secretChangeSummary("removed", name, restarted)})
			return nil
		},
	}
}

func newSecretRenderCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "render",
		Short: "Render secrets to the directory the product reads",
		Long: "Decrypts the secret state and writes each value to its own file in the\n" +
			"secrets directory under the run directory, with the mode the release\n" +
			"declares. This is the only path by which a secret leaves the encrypted\n" +
			"state. On Linux the run directory is /run, a tmpfs. On a Mac it is\n" +
			"/var/run, on a disk FileVault must encrypt. Both are cleared at boot.\n\n" +
			"Run by `apply` before the deployment starts. Running it by hand is for\n" +
			"diagnosing a service that cannot read what it expects.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			schema, err := app.secretSchema(cmd.Context())
			if err != nil {
				return err
			}

			files, err := app.Deps.RenderSecrets(cmd.Context(), schema)
			if err != nil {
				return err
			}

			return app.render(files)
		},
	}
}

func newSecretRecipientsCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "recipients",
		Short: "Manage who can decrypt the secret state",
		Long: "Every recipient is an age public key that can decrypt this installation's\n" +
			"secrets: the machine's own key, any offline recovery key, and whichever\n" +
			"operator keys have been added.\n\n" +
			"Adding a recipient re-encrypts the state; removing one re-encrypts it\n" +
			"without them. Neither reaches a copy of the state that has already been\n" +
			"taken, so a removed recipient can still read yesterday's backup.",
	}

	list := &cobra.Command{
		Use:   "list",
		Short: "List recipients",
		Long: "The public keys that can decrypt this installation's secrets, and what\n" +
			"each one is for. An empty list means the secret state has not been\n" +
			"created yet, not that nobody can read it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			recipients, err := app.Deps.Secrets.Recipients(cmd.Context())
			if err != nil {
				return err
			}

			return app.render(recipients)
		},
	}

	var (
		kind    string
		comment string
	)
	add := &cobra.Command{
		Use:   "add <age-public-key>",
		Short: "Add a recipient and re-encrypt the state for it",
		Long: "Re-encrypts the secret state so this key can decrypt it too.\n\n" +
			"Takes effect from now on and not before: a backup taken yesterday was\n" +
			"encrypted for yesterday's recipients, so adding a key does not make an\n" +
			"older backup readable by it.",
		Example: "  morzer secret recipients add age1... --kind operator --comment \"alice\"",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			recipientKind := ports.RecipientKind(kind)
			switch recipientKind {
			case ports.RecipientRecovery, ports.RecipientOperator:
			case "":
				recipientKind = ports.RecipientOperator
			case ports.RecipientMachine:
				return domain.Usage("the machine recipient is managed by `morzer init`").
					WithHint("use --kind recovery or --kind operator")
			default:
				return domain.Usage("unknown recipient kind %q", kind).
					WithHint("valid kinds: recovery, operator")
			}

			if err := app.Deps.Secrets.AddRecipient(cmd.Context(), ports.Recipient{
				PublicKey: strings.TrimSpace(args[0]),
				Kind:      recipientKind,
				Comment:   comment,
			}); err != nil {
				return err
			}

			app.finish(ops.Result{Summary: "added " + string(recipientKind) + " recipient"})
			return nil
		},
	}
	add.Flags().StringVar(&kind, "kind", "operator", "recipient kind: recovery or operator")
	add.Flags().StringVar(&comment, "comment", "", "note recorded alongside the key")

	remove := &cobra.Command{
		Use:   "remove <age-public-key>",
		Short: "Remove a recipient and re-encrypt without it",
		Long: "Re-encrypts the secret state without this key.\n\n" +
			"Not a revocation of what the holder has already seen, and not of any\n" +
			"backup they could already read. Rotate the secrets themselves when a key\n" +
			"is removed because it was compromised.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := app.Deps.Secrets.RemoveRecipient(cmd.Context(),
				ports.Recipient{PublicKey: strings.TrimSpace(args[0])}); err != nil {
				return err
			}
			app.finish(ops.Result{Summary: "removed recipient"})
			return nil
		},
	}

	var keySuite string
	keygen := &cobra.Command{
		Use:   "generate-recovery-key <path>",
		Short: "Create an offline recovery identity; show its public key",
		Long: "Writes a new age identity to <path> with 0400 permissions and prints its\n" +
			"public key. Move the file off this machine: a recovery key stored on the\n" +
			"machine it is meant to recover protects nothing.\n\n" +
			"--suite hybrid makes a hybrid post-quantum key, for an installation\n" +
			"`init --suite hybrid` makes.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := args[0]
			suite, err := ops.ParseSuite(keySuite)
			if err != nil {
				return err
			}
			if _, err := os.Stat(path); err == nil {
				return domain.Usage("%s already exists", path).
					WithHint("refusing to overwrite an existing identity")
			}

			pub, err := sopsage.GenerateSuiteIdentity(path, suite)
			if err != nil {
				return err
			}

			if err := app.render(views.KeyPair{PublicKey: pub, Path: path, Suite: string(suite)}); err != nil {
				return err
			}
			// On stderr, and after the key: stdout belongs to the
			// value a script substitutes.
			app.notice(views.RecoveryKeyCallout(path))
			return nil
		},
	}

	// `generate-recovery-key` writes a keypair to a path you name and reads
	// no installation at all -- it is what you run *before* `init`, so
	// inheriting `secret`'s installation scope refused it on exactly the
	// machine where a recovery key is being prepared. The other three
	// re-encrypt or read this installation's secret state.
	keygen.Flags().StringVar(&keySuite, "suite", "x25519", "the key's suite: x25519, or hybrid for a post-quantum one")
	cmd.AddCommand(list, add, remove, machineScope(keygen), newSecretRecipientsMigrateCommand(app))
	return cmd
}

func newSecretRecipientsMigrateCommand(app *App) *cobra.Command {
	var opts ops.SecretMigrateOptions
	cmd := &cobra.Command{
		Use:   "migrate --to hybrid --recovery <key> [--recovery <key>...] [--operator <key>...]",
		Short: "Move the secret state to hybrid post-quantum keys",
		Long: "Moves the whole recipient set in one operation: a new hybrid machine key,\n" +
			"the recovery and operator keys you name, all hybrid, and the secret state\n" +
			"re-encrypted to them. Nothing is carried from the old set, and nothing\n" +
			"routine moves the state back: the installation records the floor.\n\n" +
			"First run it with --dry-run. The plan prints a challenge encrypted to each\n" +
			"recovery key; decrypt each on the host that holds that key with\n" +
			"`age -d -i <recovery key file>`, and pass the answers with --recovery-answer,\n" +
			"in the order of --recovery. Without every answer nothing is changed.\n\n" +
			"The old machine identity and state are kept beside the new ones as\n" +
			".previous. A backup to the new keys follows, so the installation needs a\n" +
			"backup target and an installed release. An old backup, export or copy of\n" +
			"the state stays readable by the old keys. --resume finishes a migration\n" +
			"that was interrupted. --finish removes the .previous files once the\n" +
			"newest backup taken since the migration that carries the installation\n" +
			"export verifies.",
		Example: "  morzer secret recipients migrate --to hybrid --recovery age1pq1… --dry-run\n" +
			"  morzer secret recipients migrate --to hybrid --recovery age1pq1… --recovery-answer abcd-…\n" +
			"  morzer secret recipients migrate --finish",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.Options = app.operationOptions()
			// A migration ends in a backup and --finish verifies one. A
			// --finish with nothing left needs no engine, so a release that
			// will not load refuses it only once one is needed.
			if err := app.attachBackupEngine(cmd.Context()); err != nil && !opts.Finish {
				return err
			}
			return app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				return ops.SecretMigrate(ctx, app.Deps, opts)
			})
		},
	}
	cmd.Flags().StringVar(&opts.To, "to", "", "the suite to move to: hybrid")
	cmd.Flags().StringArrayVar(&opts.Recovery, "recovery", nil, "a hybrid recovery key; repeat for each")
	cmd.Flags().StringArrayVar(&opts.Operator, "operator", nil, "a hybrid operator key; repeat for each")
	cmd.Flags().StringArrayVar(&opts.RecoveryAnswers, "recovery-answer", nil,
		"the answer to a recovery key's challenge, in the order of --recovery")
	cmd.Flags().BoolVar(&opts.Finish, "finish", false,
		"remove the old identity and state once a backup taken since the migration verifies")
	return cmd
}

// generatorFor resolves the generator for a secret: the release's declaration,
// overridden by any flags.
func (a *App) generatorFor(ctx context.Context, name, kind string, length int, alphabet string) (domain.Generator, error) {
	gen := domain.Generator{Kind: domain.GeneratorPassword}

	schema, _, err := a.installedSecretSchema(ctx)
	if err != nil {
		return domain.Generator{}, err
	}
	if decl, ok := schema.Declaration(name); ok {
		gen = decl.Generator
		if !decl.Generator.Auto() && kind == "" {
			return domain.Generator{}, domain.Usage(
				"the release declares no generator for secret %q", name).
				WithHint("supply the value with `morzer secret set %s`, "+
					"or pass --kind to generate one anyway", name)
		}
	}

	if kind != "" {
		gen.Kind = domain.GeneratorKind(kind)
	}
	if length > 0 {
		gen.Length = length
	}
	if alphabet != "" {
		gen.Alphabet = alphabet
	}
	// The flags can produce a generator the manifest never could: --length 4
	// is below the redaction floor, so the value would be handed over and
	// then printed by the first tool that echoes it.
	if err := gen.Validate(); err != nil {
		return domain.Generator{}, err
	}
	// The flags can also give an env secret an alphabet whose values no env
	// file can carry, and generate and rotate store before anything renders.
	if decl, ok := schema.Declaration(name); ok && decl.Env != "" {
		if err := domain.CheckEnvGenerator(name, gen); err != nil {
			return domain.Generator{}, err
		}
	}
	return gen, nil
}

// refuseEnvValue refuses, before it is stored, a value no env file can carry
// on one line, for a secret the installed release delivers as an environment
// variable (RFC 0064 decision 3).
func (a *App) refuseEnvValue(ctx context.Context, name, value string) error {
	schema, _, err := a.installedSecretSchema(ctx)
	if err != nil {
		return err
	}
	if decl, ok := schema.Declaration(name); ok && decl.Env != "" {
		return domain.CheckEnvValue(name, value)
	}
	return nil
}

// secretSchema loads the installed release's secret declarations.
func (a *App) secretSchema(ctx context.Context) (domain.SecretSchema, error) {
	schema, installed, err := a.installedSecretSchema(ctx)
	if err == nil && !installed {
		return domain.SecretSchema{}, domain.InstallationError(domain.ErrReleaseNotFound,
			"no release is installed, so no secret schema is known")
	}
	return schema, err
}

// installedSecretSchema is the installed release's secret schema. installed
// is false with no error only when no release is recorded: one that is
// recorded and cannot be read is an error, never a release that declares
// nothing, which would make a required secret optional (#456).
func (a *App) installedSecretSchema(ctx context.Context) (schema domain.SecretSchema, installed bool, err error) {
	current, err := a.Deps.State.CurrentRelease(ctx)
	if err != nil || current.IsZero() {
		return domain.SecretSchema{}, false, err
	}
	rel, err := release.Load(current.Root)
	if err != nil {
		return domain.SecretSchema{}, false, err
	}
	schema, err = release.LoadSecretSchema(rel)
	return schema, err == nil, err
}

// restartDependents restarts only the services that declare a dependency on
// the changed secrets.
//
// The alternative -- restarting everything -- turns a credential rotation into
// a full outage, which is why the release declares the dependency in the first
// place.
func (a *App) restartDependents(ctx context.Context, names []string) (restarted []string, err error) {
	// Every caller has written the change before calling this, so a failure
	// here must not read as though it had not been: exit 6 alone tells a
	// script under `set -e` the value was not saved. The cause's code is
	// kept, so the exit status still says whether the render or the runtime
	// failed.
	defer func() {
		if err != nil {
			e := *domain.AsError(err)
			e.Message = fmt.Sprintf("the change to %s was stored, and the services "+
				"that read it were not restarted: %s", strings.Join(names, ", "), e.Message)
			err = &e
		}
	}()

	schema, installed, err := a.installedSecretSchema(ctx)
	if err != nil || !installed {
		// No release installed: nothing is running to restart.
		return nil, err
	}

	services := schema.ServicesFor(names)

	current, err := a.Deps.State.CurrentRelease(ctx)
	if err != nil {
		return nil, err
	}
	rel, err := release.Load(current.Root)
	if err != nil {
		return nil, err
	}
	inst, err := a.Deps.State.LoadInstallation(ctx)
	if err != nil {
		return nil, err
	}
	cfg, err := a.Deps.RuntimeConfigFor(rel, inst)
	if err != nil {
		return nil, err
	}

	// No container at all, as before the first apply, is nothing to restart
	// -- and the render would refuse over every required secret not set yet,
	// which an operator setting them one at a time has not. Whatever creates
	// the containers renders first. Any container counts, not only a healthy
	// running one: an unhealthy service is the one an operator is likeliest
	// to be changing a credential for, and a stopped or paused one reads the
	// files when it comes back. A runtime that cannot answer may have them
	// up, as render-secrets' compensator assumes, so it gets the restart.
	if states, err := a.Deps.Runtime.Status(ctx, cfg); err == nil && len(states) == 0 {
		return nil, nil
	}

	// The rendered files must be updated before the restart, or the
	// services would come back holding the old value. Rendered whether or
	// not a service declares the secret: a template or a container may read
	// the file without the release saying so (#238).
	files, err := a.Deps.RenderSecrets(ctx, schema)
	if err != nil {
		return nil, err
	}

	if len(services) == 0 {
		// Only the names a file was rendered for: one the release does not
		// declare is stored and never rendered, and one `secret edit`
		// removed has had its file pruned.
		// Only a removed optional secret renders empty: no command stores
		// an empty value.
		var written, emptied []string
		for _, f := range files {
			switch {
			case !slices.Contains(names, f.Name):
			case f.Size == 0:
				emptied = append(emptied, f.Name)
			default:
				written = append(written, f.Name)
			}
		}
		if len(written)+len(emptied) > 0 {
			// Not "the next apply": a template holds the secret's path,
			// so no configuration file changes, and a container that
			// mounts the file holds the replaced one until it restarts,
			// or through Docker Desktop's file sharing finds none. A value
			// set to what it was leaves the file in place, unless its mode
			// or owner had changed.
			var body []string
			for _, group := range []struct {
				names []string
				holds string
			}{{written, "has the new value"}, {emptied, "is empty now"}} {
				if len(group.names) > 0 {
					body = append(body, fmt.Sprintf("No service declares %s, so none was restarted. Its file under %s %s.",
						strings.Join(group.names, ", "), a.Deps.Paths.SecretsRenderDir(), group.holds))
				}
			}
			a.notice(ui.Callout{Title: "nothing restarted", Body: append(body,
				"Whatever opens the file reads the new value. Where the file was replaced, as it is "+
					"whenever the value changes, a container that mounts it reads the old one until it "+
					"restarts, and on a Mac no file at all.",
			)})
		}
		return nil, nil
	}

	// Only the services the active profiles define. Compose refuses to
	// restart one it does not know, and one behind an inactive profile reads
	// the rendered file when the profile is turned on and it is created. Left
	// out quietly, not refused by name as `morzer restart` refuses it: the
	// operator named a secret, not the service (#324).
	configured, validateErr := a.Deps.Runtime.Validate(ctx, cfg)
	if validateErr == nil {
		services = slices.DeleteFunc(services, func(s string) bool {
			return !slices.Contains(configured.Services, s)
		})
		if len(services) == 0 {
			return nil, nil
		}
	}

	// Rendered, and nothing restarted: a restart starts a stopped container,
	// and an operator who ran `morzer stop` asked for the product to stay
	// down until `morzer start`, which brings it back with the new value.
	// Checked before the runtime's answer is needed: the engine may be down
	// along with the product, and then every declared service is named.
	if inst.Stopped != nil {
		a.notice(ui.Callout{Title: "not restarted", Body: []string{
			fmt.Sprintf("%s is %s.", inst.Product, inst.Stopped.Describe()),
			"`morzer start` brings " + strings.Join(services, ", ") + " back with the new value.",
		}})
		return nil, nil
	}
	if validateErr != nil {
		return nil, validateErr
	}
	// Before anything is re-created: one handed something else in place of
	// its secret would run on it (RFC 0067).
	if err := a.Deps.CheckEnvDelivery(ctx, schema, configured); err != nil {
		return nil, err
	}

	if err := a.Deps.RestartServices(ctx, cfg, services); err != nil {
		return nil, err
	}
	return services, nil
}

func secretChangeSummary(verb, name string, restarted []string) string {
	summary := verb + " secret " + name
	switch len(restarted) {
	case 0:
		return summary
	default:
		return summary + "; restarted " + strings.Join(restarted, ", ")
	}
}

// readPassword reads from the terminal without echo.
//
// The reader is passed rather than taken from os.Stdin so that the refusal
// below -- the path every non-interactive caller hits -- is reachable by
// something other than a person at a keyboard. Suppressing the echo still
// needs a real file descriptor, which is why the type assertion is the check.
//
// The read races the context: signal.NotifyContext consumes the SIGINT a
// Ctrl-C raises, so a blocking read would otherwise sit there unaware and the
// prompt could only be left through Enter or an external kill. The echo flip
// is performed *here*, not in the reader goroutine: the one ioctl that
// changes the terminal mode happens before the reader starts, and the restore
// happens where the reader can no longer contradict it -- x/term.ReadPassword
// does its flip inside the reading goroutine, which is exactly the ordering
// race this replaces. The goroutine itself only reads; canonical mode makes
// the kernel assemble the line. An abandoned reader stays blocked on the fd
// until the process exit that follows cancellation releases it.
func readPassword(ctx context.Context, in io.Reader, out io.Writer, prompt string) (string, error) {
	f, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return "", domain.Usage("no terminal available to read the value").
			WithHint("pipe the value on stdin instead: `printf %%s 'value' | morzer secret set <name>`")
	}
	fd := int(f.Fd())

	saved, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		return "", domain.Internal(err, "cannot read the terminal state")
	}
	// The same mode x/term.ReadPassword sets: no echo, canonical line
	// assembly in the kernel, signals still delivered -- a Ctrl-C at the
	// prompt raises the SIGINT that cancels the context handed in.
	noEcho := *saved
	noEcho.Lflag &^= unix.ECHO
	noEcho.Lflag |= unix.ICANON | unix.ISIG
	noEcho.Iflag |= unix.ICRNL
	if err := unix.IoctlSetTermios(fd, setTermios, &noEcho); err != nil {
		return "", domain.Internal(err, "cannot prepare the terminal")
	}
	restore := func() error { return unix.IoctlSetTermios(fd, setTermios, saved) }

	fmt.Fprint(out, prompt)
	type outcome struct {
		line []byte
		err  error
	}
	read := make(chan outcome, 1)
	go func() {
		var line []byte
		buf := make([]byte, 256)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				line = append(line, buf[:n]...)
				if line[len(line)-1] == '\n' {
					read <- outcome{line, nil}
					return
				}
			}
			if err != nil {
				// EOF with content is a completed value typed
				// without a final newline (Ctrl-D); with none it
				// is the error it looks like.
				if errors.Is(err, io.EOF) && len(line) > 0 {
					err = nil
				}
				read <- outcome{line, err}
				return
			}
		}
	}()

	select {
	case <-ctx.Done():
		fmt.Fprintln(out)
		if rerr := restore(); rerr != nil {
			return "", domain.Internal(rerr,
				"cancelled, but the terminal could not be restored").
				WithHint("run `reset` to repair the terminal")
		}
		return "", domain.Interrupted("cancelled at the prompt")
	case r := <-read:
		fmt.Fprintln(out)
		rerr := restore()
		if r.err != nil {
			return "", domain.Internal(r.err, "cannot read the value")
		}
		if rerr != nil {
			return "", domain.Internal(rerr, "the value was read but the terminal could not be restored").
				WithHint("run `reset` to repair the terminal")
		}
		return strings.TrimSpace(string(r.line)), nil
	}
}

// confirmLength says how many characters the hidden prompt read and asks
// before the value is used.
//
// The count rather than masked echo: stars need the terminal out of canonical
// mode and a hand-written line editor, the place sudo's pwfeedback overflowed
// (CVE-2019-18634), and they show the length to the same screen, recording or
// scrollback this does. Asking here, before the store and the restart, is
// what makes the count worth printing.
//
// Enter, y or yes stores it. Anything else, an empty read included, leaves
// nothing stored, the same as a Ctrl-C at the prompt. A read that fails rather
// than ends is not an answer at all, whatever arrived before it.
func confirmLength(ctx context.Context, in io.Reader, out io.Writer, chars int) error {
	unit := "characters"
	if chars == 1 {
		unit = "character"
	}
	fmt.Fprintf(out, "read %d %s; store it? [Y/n] ", chars, unit)

	type outcome struct {
		line     string
		answered bool // a newline arrived, rather than EOF or an error
		err      error
	}
	read := make(chan outcome, 1)
	go func() {
		// A byte at a time, up to the newline: in canonical mode the kernel
		// delivers the line whole, and anything past it is not this answer's.
		var line []byte
		b := make([]byte, 1)
		for {
			n, err := in.Read(b)
			if n > 0 && b[0] == '\n' {
				read <- outcome{string(line), true, nil}
				return
			}
			if n > 0 {
				line = append(line, b[0])
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					err = nil
				}
				read <- outcome{string(line), false, err}
				return
			}
		}
	}()

	var r outcome
	select {
	case <-ctx.Done():
		fmt.Fprintln(out)
		return domain.Interrupted("cancelled at the prompt")
	case r = <-read:
	}
	if r.err != nil {
		fmt.Fprintln(out)
		return domain.Internal(r.err, "cannot read the answer, so the value was not stored")
	}

	// Enter alone is yes only when it was pressed: an empty read that ended
	// in EOF is nobody answering.
	switch a := strings.ToLower(strings.TrimSpace(r.line)); {
	case a == "y" || a == "yes", a == "" && r.answered:
		return nil
	}
	return domain.Interrupted("the value was not stored").
		WithHint("run the command again to type or paste it again")
}
