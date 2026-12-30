package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/spf13/cobra"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	"github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/views"
)

// `morzer state` — RFC 0057 P4, the authority's side of desired state.
//
// Commands that need no installation, as `fleet ls` needs none: they run where
// the authority's key is, read the rows the machines publish, and write the
// documents those machines pull.

func newStateCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "state",
		Short: "Publish desired state for installations that follow an authority",
		Long: "The authority's side of desired state. `state publish` encrypts a\n" +
			"document to one installation and signs it with the authority's key,\n" +
			"where that installation pulls it from; `state ls` shows what each\n" +
			"installation applied and refused. A document reaches only a machine\n" +
			"whose fleet row verifies against the key the roster lists for it.\n\n" +
			"Docs: https://morzecrew.github.io/morzer/latest/reference/desired-state/",
	}
	key := &cobra.Command{
		Use:   "key",
		Short: "Make the authority's signing keys",
		Long: "The authority signs every document with a minisign key, and with an\n" +
			"ML-DSA-65 key beside it, and each machine pins their public halves as\n" +
			"sync.authority. A minisign key made with `minisign -G -W`, or with\n" +
			"`minisign -G -E -W` by minisign 2, works too; one with a password does\n" +
			"not, since `state publish` runs without a prompt.",
	}
	key.AddCommand(newStateKeyGenerateCommand(app))
	cmd.AddCommand(key, newStatePublishCommand(app), newStateListCommand(app), newStateFactsCommand(app))
	return cmd
}

func newStateKeyGenerateCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "generate <path>",
		Short: "Write new authority signing keys; show the minisign public key",
		Long: "Writes a new minisign secret key to <path> and a new ML-DSA-65 key to\n" +
			"<path>.mldsa65, unencrypted and readable only by you, and prints the\n" +
			"minisign public key the machines pin as sync.authority; --json adds\n" +
			"both typed public keys. With one of the two there already, only the\n" +
			"other is made, so an authority made before 0.25 gets its ML-DSA key.\n" +
			"Keep the files off the machines they sign for: a key held by a\n" +
			"managed machine lets that machine manage the rest.",
		Example: "  morzer state key generate ./authority.key",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := args[0]
			pqPath := authorityPQKeyPath(path)
			if app.Flags.dryRun {
				// A key cannot be shown without being made, and --dry-run
				// makes nothing.
				return domain.Usage("state key generate has nothing to plan, and --dry-run writes no key").
					WithHint("run it without --dry-run")
			}
			_, minisignErr := os.Lstat(path)
			_, pqErr := os.Lstat(pqPath)
			if minisignErr == nil && pqErr == nil {
				return domain.Usage("%s already exists, and so does %s", path, pqPath).
					WithHint("refusing to overwrite an existing key")
			}
			// The one missing is minted, and the one there is read: a key
			// is never replaced (.telltale/specs/0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations/logs/rfc-0078.md, PR 6).
			pub, err := signer.New(path, "morzer desired-state authority").EnsureKey(cmd.Context())
			if err != nil {
				return err
			}
			pq := mldsa.New(pqPath, domain.SuiteMLDSA65)
			pqKey, err := pq.Mint(cmd.Context())
			if errors.Is(err, fs.ErrExist) {
				// There already, or made by a run beside this one since the
				// check above: read it, as EnsureKey reads the minisign key.
				var keys []domain.PublicKey
				if keys, err = pq.PublicKeys(cmd.Context()); err == nil {
					pqKey = keys[0]
				}
			}
			if err != nil {
				return err
			}
			if err := app.render(views.KeyPair{
				PublicKey: pub.Line, Path: path, PublicKeys: []string{pub.Line, pqKey.String()},
			}); err != nil {
				return err
			}
			// On stderr: stdout is the minisign key, which a script and
			// every machine before 0.25 pins.
			app.notice(ui.Callout{Title: "post-quantum key", Body: []string{
				fmt.Sprintf("Its ML-DSA-65 key is at %s; `state publish --key %s` signs with both.", pqPath, path),
				"Machines on 0.25 or later pin both, comma-separated: sync.authority=" + pub.Line + "," + pqKey.String(),
			}})
			return nil
		},
	}
}

func newStatePublishCommand(app *App) *cobra.Command {
	var (
		targetURL       string
		credentialsFile string
		proxy           proxyFlags
		rosterFile      string
		product         string
		installation    string
		file            string
		keyPath         string
		serial          int64
		validFor        time.Duration
		recipients      []string
	)
	cmd := &cobra.Command{
		Use:   "publish",
		Short: "Encrypt and sign a document for one installation, where it pulls it",
		Long: "Reads the installation's fleet row from the target and uses it only\n" +
			"when it verifies against the key the roster lists for it. The document\n" +
			"is encrypted to the age recipient that row carries, stamped with a\n" +
			"serial and an expiry, and signed with the authority's key. The\n" +
			"ciphertext is written first and its signature last, and all but the\n" +
			"newest three documents are removed.\n\n" +
			"The document is a change document: settings, parameters, secrets and\n" +
			"unset. It is cumulative, every value the authority manages for this\n" +
			"installation, since a machine applies only the newest it finds.\n" +
			"`--file -` reads it from stdin.",
		Example: "  morzer state publish --target s3://acme-state/demo --expect ./roster.yaml \\\n" +
			"      --product demo --installation inst_01... --file ./demo.yaml --key ./authority.key\n" +
			"  morzer state publish ... --dry-run --json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			creds, err := readCredentialsFile(credentialsFile)
			if err != nil {
				return err
			}
			roster, err := readRosterFile(rosterFile)
			if err != nil {
				return err
			}
			doc, err := readStateDocument(cmd, app, file)
			if err != nil {
				return err
			}
			if keyPath == "" {
				return domain.Usage("state publish needs --key, the authority's signing key").
					WithHint("`morzer state key generate ./authority.key` makes one")
			}
			target, err := proxy.options(ops.TargetOptions{
				Options: app.operationOptions(), URL: targetURL, Credentials: creds,
			})
			if err != nil {
				return err
			}
			setSigner, err := authorityPQSigner(keyPath)
			if err != nil {
				return err
			}
			report, err := ops.StatePublish(cmd.Context(), app.Deps, ops.StatePublishOptions{
				TargetOptions: target,
				Roster:        roster, Product: product, InstallationID: installation,
				Document: doc, Signer: signer.New(keyPath, "authority"), SetSigner: setSigner,
				Serial: serial, ValidFor: validFor, Recipients: recipients,
			})
			if err != nil {
				return err
			}
			app.finish(ops.Result{Summary: statePublishSummary(report), Data: report})
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&targetURL, "target", "", "target the installation publishes its fleet row to and pulls from: a backup target URL, or a git+https:// or git+ssh:// repository")
	f.StringVar(&credentialsFile, "credentials-file", "", "YAML file holding the target's credentials")
	proxy.bind(f, "reach --target")
	f.StringVar(&rosterFile, "expect", "", "roster of the installations, and the key each signs its row with")
	f.StringVar(&product, "product", "", "the installation's product")
	f.StringVar(&installation, "installation", "", "the installation's id")
	f.StringVar(&file, "file", "", "the document to publish, or - for stdin")
	f.StringVar(&keyPath, "key", "", "the authority's minisign secret key, unencrypted; its ML-DSA key beside it, <key>.mldsa65, signs too")
	f.Int64Var(&serial, "serial", 0, "the document's serial (default: the time in milliseconds)")
	f.DurationVar(&validFor, "valid-for", 0, "how long the document stays valid, at least 1m (default 168h)")
	f.StringArrayVar(&recipients, "recipient", nil,
		"age recipient to encrypt to as well as the machine, such as the authority's own; repeat for several")
	return cmd
}

// authorityPQKeyPath is where the authority's ML-DSA key sits beside its
// minisign key (RFC 0078 D8).
func authorityPQKeyPath(keyPath string) string { return keyPath + ".mldsa65" }

// authorityPQSigner signs with the authority's ML-DSA key when it has one, and
// is nil when it has none.
func authorityPQSigner(keyPath string) (ports.SuiteSigner, error) {
	path := authorityPQKeyPath(keyPath)
	switch _, err := os.Lstat(path); {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, domain.SecretsError(err, "cannot read the authority's ML-DSA key at %s", path)
	}
	return mldsa.New(path, domain.SuiteMLDSA65), nil
}

// readStateDocument reads the document --file names, bounded as a change
// document is.
func readStateDocument(cmd *cobra.Command, app *App, path string) ([]byte, error) {
	var r io.Reader
	switch path {
	case "":
		return nil, domain.Usage("state publish needs --file, the document to publish")
	case "-":
		data, err := readAllCtx(cmd.Context(), app.Stream.In)
		if err != nil {
			return nil, err
		}
		return data, nil
	default:
		f, err := os.Open(path)
		if err != nil {
			return nil, domain.Usage("cannot read %s: %v", path, err)
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	data, err := io.ReadAll(io.LimitReader(r, ops.ChangeDocumentLimit+1))
	if err != nil {
		return nil, domain.Usage("cannot read %s: %v", path, err)
	}
	return data, nil
}

func statePublishSummary(r ops.StatePublishReport) string {
	verb := "published"
	if r.DryRun {
		verb = "would publish"
	}
	line := fmt.Sprintf("%s desired-state document %d for %s %s to %s, valid until %s",
		verb, r.Serial, r.Product, r.InstallationID, r.Target, r.ExpiresAt.Format(time.RFC3339))
	switch {
	case r.PruneProblem != "":
		line += "; pruning stopped: " + r.PruneProblem
	case len(r.Pruned) > 0:
		line += fmt.Sprintf("; removed %d older document(s)", len(r.Pruned))
	}
	return line
}

func newStateListCommand(app *App) *cobra.Command {
	var (
		targetURL       string
		credentialsFile string
		proxy           proxyFlags
		rosterFile      string
	)
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "Show what each installation applied and refused",
		Long: "Reads every fleet row on the target, as `fleet ls` does, with the newest\n" +
			"document published for each installation beside the serials its row\n" +
			"says it applied and refused, and why. A row the roster does not list is\n" +
			"shown as unexpected. Without `--expect`, nothing a row says is\n" +
			"authenticated, and the signature column says so.",
		Example: "  morzer state ls --target s3://acme-state/demo --expect ./roster.yaml\n" +
			"  morzer state ls --target s3://acme-state/demo --expect ./roster.yaml --json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			creds, err := readCredentialsFile(credentialsFile)
			if err != nil {
				return err
			}
			roster, err := readRosterFile(rosterFile)
			if err != nil {
				return err
			}
			if targetURL == "" {
				return domain.Usage("state ls needs --target")
			}
			target, err := proxy.options(ops.TargetOptions{
				Options: app.operationOptions(), URL: targetURL, Credentials: creds,
			})
			if err != nil {
				return err
			}
			report, err := ops.StateList(cmd.Context(), app.Deps, ops.StateListOptions{
				TargetOptions: target,
				Roster:        roster,
			})
			if err != nil {
				return err
			}
			return app.render(stateView(report))
		},
	}
	f := cmd.Flags()
	f.StringVar(&targetURL, "target", "", "target the installations publish their fleet rows to, a git repository among them")
	f.StringVar(&credentialsFile, "credentials-file", "", "YAML file holding the target's credentials")
	proxy.bind(f, "reach --target")
	f.StringVar(&rosterFile, "expect", "", "roster of the installations, and the key each signs its row with")
	return cmd
}

func newStateFactsCommand(app *App) *cobra.Command {
	var (
		targetURL       string
		credentialsFile string
		proxy           proxyFlags
		rosterFile      string
		product         string
		installation    string
		identity        string
	)
	cmd := &cobra.Command{
		Use:   "facts",
		Short: "Print the facts one installation published, once they check out",
		Long: "Reads the facts an installation publishes beside its fleet row, and\n" +
			"prints them only when their signature verifies against the key the\n" +
			"roster lists for it and they are the facts its newest verified row\n" +
			"names. An older pair put back, or facts somebody else encrypted to the\n" +
			"authority's recipient, are refused, and nothing is printed. Then they\n" +
			"are decrypted with the authority's age identity.",
		Example: "  morzer state facts --target s3://acme-state/demo --expect ./roster.yaml \\\n" +
			"      --product demo --installation inst_01... --identity ./authority.age",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			creds, err := readCredentialsFile(credentialsFile)
			if err != nil {
				return err
			}
			roster, err := readRosterFile(rosterFile)
			if err != nil {
				return err
			}
			target, err := proxy.options(ops.TargetOptions{
				Options: app.operationOptions(), URL: targetURL, Credentials: creds,
			})
			if err != nil {
				return err
			}
			report, err := ops.StateFacts(cmd.Context(), app.Deps, ops.StateFactsOptions{
				TargetOptions: target,
				Roster:        roster, Product: product, InstallationID: installation, Identity: identity,
			})
			if err != nil {
				return err
			}
			if app.json != nil {
				app.jsonData = report
				return nil
			}
			if report.Stale {
				fmt.Fprintf(app.Stream.Err, "the row these facts were checked against was published %s, "+
					"more than a day ago\n", report.RowPublishedAt.Format(time.RFC3339))
			}
			// The facts as the task printed them, for a program to read.
			app.passThrough(report.Facts)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&targetURL, "target", "", "target the installation publishes its fleet row and facts to, a git repository among them")
	f.StringVar(&credentialsFile, "credentials-file", "", "YAML file holding the target's credentials")
	proxy.bind(f, "reach --target")
	f.StringVar(&rosterFile, "expect", "", "roster of the installations, and the key each signs its row with")
	f.StringVar(&product, "product", "", "the installation's product")
	f.StringVar(&installation, "installation", "", "the installation's id")
	f.StringVar(&identity, "identity", "", "the authority's age identity, which the facts are encrypted to")
	return cmd
}

// stateView maps the report onto the view that draws it, the seam fleetView
// keeps.
func stateView(r ops.StateReport) views.State {
	out := views.State{Targets: r.Targets, Expected: r.Expected, Limitations: r.Limitations,
		Rows: make([]views.StateRow, 0, len(r.Rows))}
	for _, row := range r.Rows {
		out.Rows = append(out.Rows, views.StateRow{
			Target: row.Target, Product: row.Product, InstallationID: row.InstallationID,
			Signature: string(row.Signature), Expected: row.Expected, Absent: row.Absent,
			Published: row.Published, Sync: row.Sync, Problem: row.Problem,
		})
	}
	return out
}
