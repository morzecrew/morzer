package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/morzecrew/morzer/internal/adapters/render/gotemplate"
	"github.com/morzecrew/morzer/internal/adapters/source/local"
	"github.com/morzecrew/morzer/internal/adapters/verify/checksum"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/internal/ui/views"
)

func newReleaseCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "release",
		Short: "Inspect and manage release bundles",
		Long: "A release is a signed, digest-pinned bundle: a manifest, the Compose\n" +
			"files, the templates, and optionally the container images themselves.\n" +
			"These commands inspect the ones installed on this machine, fetch new\n" +
			"ones, and build and publish bundles.\n\n" +
			"None of them changes what is deployed. `morzer update` does that.\n\n" +
			"Docs: https://morzecrew.github.io/morzer/latest/reference/release-commands/",
	}
	// The one subtree that is split down the middle. `list`, `fetch`,
	// `ingest` and `prune` read or write *this* installation's release
	// store, so they need to know which installation that is; the seven
	// authoring commands act on a directory or an archive named on the
	// command line, `index` on a registry reference and `key` on a file, and
	// would work on a laptop with no installation at all.
	//
	// `release list` is why the split is declared rather than inherited: it
	// read the store without loading the installation, so on a machine with
	// three of them it answered about the placeholder layout -- "no releases
	// are installed" -- and looked like a bare machine.
	//
	// `show` and `diff` are both, which is why they are machine-scoped here
	// and refuse inside releaseRoot instead: `release show ./bundle` inspects a
	// directory and needs no installation, while `release show` and `release
	// show 1.4.0` read the store and do. A scope asked before the argument
	// is parsed cannot tell those apart.
	cmd.AddCommand(
		installationScope(newReleaseListCommand(app)),
		machineScope(newReleaseShowCommand(app)),
		machineScope(newReleaseDiffCommand(app)),
		machineScope(newReleaseNewCommand(app)),
		machineScope(newReleaseVerifyCommand(app)),
		machineScope(newReleasePackCommand(app)),
		machineScope(newReleaseBuildCommand(app)),
		machineScope(newReleaseSignCommand(app)),
		machineScope(newReleaseArchiveCommand(app)),
		machineScope(newReleasePushCommand(app)),
		machineScope(newReleaseIndexCommand(app)),
		machineScope(newReleaseKeyCommand(app)),
		installationScope(newReleaseFetchCommand(app)),
		installationScope(newReleaseIngestCommand(app)),
		installationScope(newReleasePruneCommand(app)),
		installationScope(newReleaseTrustCommand(app)),
		installationScope(newReleaseSourceCommand(app)),
	)
	return cmd
}

// newReleaseTrustCommand builds `morzer release trust`.
//
// Under `release` because what it governs is which releases this machine will
// install. Not `config set`: the keys are a list, and rotating one is two steps
// a single assignment cannot express.
func newReleaseTrustCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "trust",
		Short: "Manage the keys a release must be signed with",
		Long: "The minisign public keys this installation accepts a release signature\n" +
			"from. To rotate a vendor key, trust the new one, install a release it\n" +
			"signed, then remove the old one: while both are trusted, a release\n" +
			"signed with either installs.\n\n" +
			"The last key cannot be removed while a signature is required, which\n" +
			"update.auto_apply also needs.",
	}

	add := &cobra.Command{
		Use:     "add <minisign-public-key>",
		Short:   "Trust release signatures made with a key",
		Long:    "Parses the key before recording it. Adding a key already trusted changes nothing.",
		Example: "  morzer release trust add RWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := ops.TrustAdd(cmd.Context(), app.Deps, app.operationOptions(), args[0])
			if err != nil {
				return err
			}
			app.finish(result)
			return nil
		},
	}

	remove := &cobra.Command{
		Use:   "remove <minisign-public-key>",
		Short: "Stop trusting release signatures made with a key",
		Long: "A release already installed stays installed. One signed only with this\n" +
			"key is refused from the next update on, including one already staged.\n\n" +
			"Removing the last key, which only a machine that requires no signature\n" +
			"may do, turns signature checking off.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := ops.TrustRemove(cmd.Context(), app.Deps, app.operationOptions(), args[0])
			if err != nil {
				return err
			}
			app.finish(result)
			return nil
		},
	}

	list := &cobra.Command{
		Use:   "list",
		Short: "List the trusted release signing keys",
		Long: "The keys a release signature is checked against, and whether a\n" +
			"signature is required at all. With none required, a signed release is\n" +
			"still checked and an unsigned one is installed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			report, err := ops.TrustList(cmd.Context(), app.Deps)
			if err != nil {
				return err
			}
			return app.render(report)
		},
	}

	cmd.AddCommand(add, remove, list)
	return cmd
}

func newReleaseListCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List installed releases, newest first",
		Long: "What is on this machine, with the role of each: the current release, the\n" +
			"previous one that `rollback` returns to, and any staged release fetched\n" +
			"but not installed.\n\n" +
			"Those three are marked because `prune` refuses to remove them. A listing\n" +
			"that showed no reason for the refusal leaves an operator arguing with\n" +
			"the retention policy about a release they can see and cannot delete.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			entries, err := app.installedReleases(cmd.Context())
			if err != nil {
				return err
			}

			return app.render(entries)
		},
	}
}

// installedReleases reads the store through the lifecycle layer.
//
// The listing and the retention pass share one implementation because they share
// one definition of what a release *is*: a directory whose manifest loads, with
// the roles that make it unprunable. Two readers of the same directory is how
// `release list` and `release prune` come to disagree about what is there.
//
// The entries are passed through rather than copied into a second struct. The
// copy is what let `release list` drop the staged role while `release prune`
// enforced it -- the disagreement this function exists to prevent, reintroduced
// one field at a time.
func (a *App) installedReleases(ctx context.Context) ([]ops.ReleaseEntry, error) {
	return ops.InstalledReleases(ctx, a.Deps)
}

func newReleaseShowCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "show [version]",
		Short: "Show a release manifest; the installed one when no version is given",
		Long: "The manifest as the manager reads it: images, profiles, the digest and\n" +
			"the compatibility declarations that `update` and `rollback` gate on.\n\n" +
			"Reads what is installed, or the bundle a path names: its directory, or\n" +
			"the tar.zst archive `release archive` writes.",
		Example: "  morzer release show\n" +
			"  morzer release show 1.4.0\n" +
			"  morzer release show ./demo-1.4.0.tar.zst\n" +
			"  morzer release show --json | jq .manifest.compatibility",
		Args: cobra.MaximumNArgs(1),
		// A directory is accepted too, so a name no version matches falls back
		// to the file names.
		ValidArgsFunction: onlyFirst(func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
			out, _ := app.completeValues(releasesWhere(anyRelease))(cmd, args, toComplete)
			return out, cobra.ShellCompDirectiveDefault
		}),
		RunE: func(cmd *cobra.Command, args []string) error {
			// A file is a bundle or nothing: an archive, which names
			// itself as the root because the directory it was read
			// from is removed before the command returns, or a file
			// openBundle says is not one.
			if len(args) == 1 && isFile(args[0]) {
				rel, cleanup, err := openBundle(args[0])
				if err != nil {
					return err
				}
				defer cleanup()
				return app.render(views.Release{Manifest: rel.Manifest, Root: args[0], Digest: rel.Digest})
			}

			root, err := app.releaseRoot(cmd.Context(), args)
			if err != nil {
				return err
			}

			rel, err := release.Load(root)
			if err != nil {
				return err
			}

			return app.render(views.Release{
				Manifest: rel.Manifest,
				Root:     rel.Root,
				Digest:   rel.Digest,
			})
		},
	}
}

func newReleaseDiffCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "diff <from> <to>",
		Short: "Show what changed between two releases",
		Long: "Compares two releases: the images, parameters, secrets, compatibility\n" +
			"declarations, tasks and profiles their manifests declare, and their\n" +
			"files by checksum. Only what differs is listed; `--json` adds each\n" +
			"changed file's checksums.\n\n" +
			"Each release is a bundle directory, the tar.zst archive `release archive`\n" +
			"writes, or an installed version.\n\n" +
			"Exits 0 whether or not anything differs.",
		Example: "  morzer release diff 1.3.0 ./demo-1.4.0.tar.zst\n" +
			"  morzer release diff ./build/1.3.0 ./build/1.4.0\n" +
			"  morzer release diff 1.3.0 1.4.0 --json | jq .data.parameters",
		Args: cobra.ExactArgs(2),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if len(args) >= 2 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			out, _ := app.completeValues(releasesWhere(anyRelease))(cmd, args, toComplete)
			return out, cobra.ShellCompDirectiveDefault
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			from, cleanupFrom, err := app.loadRelease(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			defer cleanupFrom()
			to, cleanupTo, err := app.loadRelease(cmd.Context(), args[1])
			if err != nil {
				return err
			}
			defer cleanupTo()

			diff, err := ops.DiffReleases(from, to)
			if err != nil {
				return err
			}
			return app.render(diff)
		},
	}
}

func newReleaseVerifyCommand(app *App) *cobra.Command {
	var (
		expectDigest string
		signingKeys  []string
		renderCheck  bool
	)

	cmd := &cobra.Command{
		Use:   "verify <path>",
		Short: "Validate a bundle's manifest and check its integrity",
		Long: "Loads and validates the manifest, checks every referenced file exists,\n" +
			"parses every template it declares and refuses one naming a secret, a\n" +
			"parameter or a field nothing declares, checks the runtime files' image\n" +
			"and parameter variables and the services secrets restart against the\n" +
			"manifest, refuses a template or runtime file reading the host's platform,\n" +
			"architecture or runtime below the manager version that sets them,\n" +
			"refuses a runtime the release runs on no platform of, or one given\n" +
			"what it cannot hold, checks that each image a native service runs\n" +
			"has a payload marked for every platform and architecture it runs on,\n" +
			"reading the image's index from the bundle or its registry,\n" +
			"computes the content digest, and verifies SHA256SUMS when the bundle\n" +
			"ships one.\n\n" +
			"The path is a bundle directory, or the tar.zst archive `release archive`\n" +
			"writes, unpacked under the same limits `init` applies.\n\n" +
			"Pass --signing-key to check the bundle's signature too. This is the\n" +
			"command a bundle vendor runs in their own CI, so it needs no\n" +
			"installation on the machine.\n\n" +
			"A bundle that ships its public key as minisign.pub must be signed by\n" +
			"that key. Without --signing-key, that proves only that the bundle and\n" +
			"its key agree; with it, the shipped key must also be the given key that\n" +
			"signed.\n\n" +
			"--render-check additionally renders each template against a synthetic\n" +
			"context, once for each runtime, platform and architecture a manager\n" +
			"runs the release on, and names the ones a failure happened on. It is a\n" +
			"smoke test, not a guarantee: the values are invented, so a template that\n" +
			"branches on them exercises only the branch they choose. What it adds is\n" +
			"what only executing finds: a field used through a dot range or with\n" +
			"moved, and a function given the wrong type.",
		Example: "  morzer release verify ./bundle\n" +
			"  morzer release verify ./demo-1.4.0.tar.zst --signing-key RWQ…\n" +
			"  morzer release verify ./bundle --signing-key RWQ… --render-check",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rel, cleanup, err := openBundle(args[0])
			if err != nil {
				return err
			}
			defer cleanup()

			// The vendor's CI is the one place a deprecation warning
			// can still change the bundle before anyone installs it.
			if warning, deprecated := rel.Manifest.DeprecationWarning(); deprecated {
				fmt.Fprintf(app.Stream.Err,
					"warning: api_version %s is deprecated: %s\n",
					rel.Manifest.APIVersion, warning)
			}
			// Warnings, not failures, and deliberately: `verify`
			// answers "is this bundle installable", and a deprecated
			// field still is until the release that stops reading it.
			// A vendor who wants the clock enforced has the exit code
			// of their own CI to spend on it.
			for _, f := range rel.Manifest.DeprecatedFields() {
				fmt.Fprintf(app.Stream.Err, "warning: %s\n", f.Message())
			}
			// Here alone: it asks the vendor to change the bundle,
			// which an operator running `init` or `update` cannot.
			if warning, ok := rel.Manifest.UndeclaredSchemaWarning(); ok {
				fmt.Fprintf(app.Stream.Err, "warning: %s\n", warning)
			}
			for _, p := range scaffoldPlaceholders(rel.Manifest) {
				fmt.Fprintf(app.Stream.Err, "warning: %s; `release build` refuses it\n", p)
			}

			needs, err := bundleIntegrity(rel, app.bundleRuntimes, app.Stream.Err)
			if err != nil {
				return err
			}
			// Verify's alone, since it reads a registry, which the
			// commands that produce a bundle need not reach.
			if err := checkNativePayloads(cmd.Context(), rel, needs); err != nil {
				return err
			}
			// A warning, since an image that reads its password from the
			// environment alone leaves nothing better, and the vendor is
			// the one who can choose a file instead (RFC 0064 decision 5).
			if schema, err := release.LoadSecretSchema(rel); err == nil {
				for _, d := range schema.Secrets {
					if d.Env != "" {
						fmt.Fprintf(app.Stream.Err, "warning: secret %s reaches %s as the variable %s, "+
							"which `docker inspect` and `podman inspect` print; prefer a file "+
							"wherever the image reads one\n", d.Name, strings.Join(d.Services, ", "), d.Env)
					}
				}
			}

			// After integrity, not before: a bundle whose SHA256SUMS
			// disagrees with its contents has a more fundamental
			// problem than a template, and rendering the file that
			// is not the file the vendor signed would report on the
			// wrong bytes.
			if renderCheck {
				if err := checkTemplatesRender(rel, app.bundleRuntimes); err != nil {
					return err
				}
			}

			// The signature check is opt-in here rather than driven by
			// policy: `release verify` runs on a build machine with no
			// installation, so there is no policy to read. Coverage is
			// reported either way, each suite as found (RFC 0078 §5.4):
			// without a key, a signature present is unverified.
			expect := ports.Expectation{}
			if len(signingKeys) > 0 {
				expect = ports.Expectation{PublicKeys: signingKeys, Required: true, Authoring: true}
			}
			var coverage []domain.SuiteCoverage
			if reporter, ok := app.Deps.Verifier.(ports.CoverageReporter); ok {
				if coverage, err = reporter.VerifyCoverage(cmd.Context(), ports.BundlePath(rel.Root), expect); err != nil {
					return err
				}
			} else if len(signingKeys) > 0 {
				if err := app.Deps.Verifier.Verify(cmd.Context(), ports.BundlePath(rel.Root), expect); err != nil {
					return err
				}
			}
			// After the given keys: the vendor's own key is the stronger
			// claim, and with it a shipped key that fails here is stale.
			shippedKeyID, err := checkShippedKey(app, rel.Root)
			if err != nil {
				return err
			}

			if expectDigest != "" && !atomicfs.SameDigest(rel.Digest, expectDigest) {
				return domain.ValidationError(domain.ErrDigestMismatch,
					"bundle digest is %s, expected %s", rel.Digest, expectDigest).
					WithHint("the bundle does not match the digest it was published with")
			}

			if err := app.render(views.Verified{
				Valid:        true,
				Name:         rel.Name(),
				VersionInfo:  rel.Version(),
				Digest:       rel.Digest,
				RenderCheck:  renderCheck,
				ShippedKeyID: shippedKeyID,
				Signatures:   coverage,
			}); err != nil {
				return err
			}
			// The summary says which check ran. "bundle is valid" after
			// a render check and after a parse check would be the same
			// sentence for two different claims, and the stronger one is
			// the one a vendor would quote.
			summary := "bundle is valid"
			if renderCheck {
				summary = "bundle is valid; templates render against a synthetic context"
			}
			// A key checked against the signature it came with proves
			// only that the two agree. Said here because "valid" next to
			// a key id reads as more.
			if shippedKeyID != "" && len(signingKeys) == 0 {
				summary += fmt.Sprintf("; its signature verifies against the key it ships, %s, "+
					"which proves only that the two agree: pass --signing-key to check it is yours",
					shippedKeyID)
			}
			app.finish(ops.Result{Summary: summary})
			return nil
		},
	}

	cmd.Flags().StringVar(&expectDigest, "digest", "", "expected content digest; a mismatch is an error")
	cmd.Flags().StringArrayVar(&signingKeys, "signing-key", nil,
		"public key the bundle's signatures must verify against, minisign's line or mldsa65:<base64>; "+
			"each suite named needs a signature by one of its keys; repeat for several")
	cmd.Flags().BoolVar(&renderCheck, "render-check", false,
		"also render each template against a synthetic context, for each runtime, platform and "+
			"architecture the release runs on; a smoke test, not a promise about a real installation")
	return cmd
}

// checkShippedKey checks the key a bundle ships against the bundle's own
// signature, and returns its id, or "" when it ships none.
//
// It is the check a first-use `init` makes before trusting the key (RFC 0052),
// run where the vendor can still fix the bundle. `verify`, `archive` and `push`
// make it, after the signature is written; `build` runs before, when a key with
// no signature is what a bundle is meant to have.
func checkShippedKey(app *App, root string) (string, error) {
	reader, ok := app.Deps.Verifier.(ports.ShippedKeyReader)
	if !ok {
		return "", nil
	}
	shipped, err := reader.ShippedKey(ports.BundlePath(root))
	return shipped.ID, err
}

// checkBundleIntegrity runs the checks every command that blesses a bundle
// shares: `verify`, and the two commands that produce one.
//
// Shared rather than restated so `archive` cannot come to accept a bundle
// `verify` refuses. A vendor whose CI runs `verify` and whose release step runs
// `archive` would otherwise be gated by two rules that drift apart, and the
// direction they drift in is always the same one -- the producing command grows
// lenient, because that is the one somebody is fighting at the time.
//
// warn takes what it says without refusing: the runtime files it could not
// follow, below the floor that sets the host's variables.
func checkBundleIntegrity(rel domain.Release, runtimes []ports.Runtime, warn io.Writer) error {
	_, err := bundleIntegrity(rel, runtimes, warn)
	return err
}

// bundleIntegrity is checkBundleIntegrity, returning the native payloads the
// runtime files need, which `verify` alone goes on to look for.
func bundleIntegrity(rel domain.Release, runtimes []ports.Runtime, warn io.Writer) (payloadNeeds, error) {
	if err := checkProviders(rel.Manifest); err != nil {
		return nil, err
	}

	// Every declared template must at least parse. Checking it here rather
	// than in Load is deliberate: Load also runs during an operator's
	// `apply`, and a parse failure there is the failure this moves earlier,
	// not a place to add work.
	if err := checkTemplatesParse(rel); err != nil {
		return nil, err
	}

	// Before anything is blamed for naming a secret in it, a schema that
	// cannot be read is reported as itself.
	schema, err := release.LoadSecretSchema(rel)
	if err != nil {
		return nil, err
	}
	if undeclared := rel.Manifest.ManagedSecretsUndeclared(schema); len(undeclared) > 0 {
		return nil, domain.ValidationError(nil,
			"managed.secrets names %s, which the secret schema does not declare",
			strings.Join(undeclared, ", "))
	}
	if err := checkTemplateReferences(rel, schema); err != nil {
		return nil, err
	}
	needs, err := checkRuntimeFiles(rel, schema, runtimes, warn)
	if err != nil {
		return nil, err
	}

	// A per-file sums list is what a third party can check with sha256sum,
	// independently of this tool.
	return needs, checksum.VerifySumsFile(rel.Root)
}

// checkProviders refuses a provider name this manager does not have, where the
// vendor can still change it; `init` and `update` only warn about one
// (Manifest.UnknownProviders says why).
//
// Separate from checkBundleIntegrity because it needs only the manifest: `build`
// and `pack` call it before they write anything, so a refused build does not
// leave the tree stamped and summed.
func checkProviders(m domain.Manifest) error {
	if problems := m.UnknownProviders(); len(problems) > 0 {
		return domain.ValidationError(nil, "the manifest names a provider this manager does not have: %s",
			strings.Join(problems, "; ")).
			WithHint("leave the name out, or name the provider this manager has")
	}
	return nil
}

// checkEveryTemplate runs one check over every declared template and collects
// what it says.
//
// The walk is shared because the two checks differ only in what they do with the
// bytes: both label the problem `configuration[i].template`, both read through
// the release root, and both report every template rather than the first. What
// they must *not* share is the error and the hint, so the caller keeps those --
// a parse failure and a render failure send an author to different places.
//
// Reading through the release root is the part that must not be duplicated by
// accident: os.ReadFile would follow a symlink out of the bundle, so a template
// pointing at a host file would check clean here and be refused at apply, which
// is verifying something other than what installs.
func checkEveryTemplate(rel domain.Release, check func(name string, raw []byte) error) []string {
	var problems []string
	for i, c := range rel.Manifest.Configuration {
		field := fmt.Sprintf("configuration[%d].template", i)

		raw, err := gotemplate.ReadTemplate(rel.Root, c.Template)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %s", field, domain.AsError(err).Message))
			continue
		}
		if err := check(c.Template, raw); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %s", field, domain.AsError(err).Message))
		}
	}
	return problems
}

// checkTemplatesParse parses every template the manifest declares.
//
// Reports all of them rather than the first: a vendor fixing one broken
// template should not have to run the command again to discover the next, which
// is the same reasoning CompatibilityReport already applies to compatibility
// problems.
//
// Parsing only. A template that parses can still fail to render against a real
// context -- the manifest names no target format and the render context has
// values only an installation can supply -- and reporting "valid" for more than
// was checked is the over-claim this whole check exists to remove.
func checkTemplatesParse(rel domain.Release) error {
	problems := checkEveryTemplate(rel, gotemplate.CheckSyntax)

	if len(problems) > 0 {
		return domain.ValidationError(domain.ErrTemplateSyntax,
			"the bundle declares templates that do not parse:\n  - %s",
			strings.Join(problems, "\n  - ")).
			WithHint("a template that cannot parse cannot render, so this bundle " +
				"would fail during an operator's `apply`")
	}
	return nil
}

// checkTemplateReferences refuses a template naming a secret, a parameter or a
// field that no installation's render context has.
//
// Unconditional, unlike rendering: it reads every branch of the template and
// renders none, so it invents no value and claims only that each name it read
// resolves (RFC 0013 decision 12 is why rendering stays behind a flag).
func checkTemplateReferences(rel domain.Release, schema domain.SecretSchema) error {
	problems := checkEveryTemplate(rel, func(name string, raw []byte) error {
		return gotemplate.CheckReferences(rel, schema, name, raw)
	})

	if len(problems) > 0 {
		return domain.ValidationError(domain.ErrTemplateReference,
			"the bundle declares templates that name what it does not declare:\n  - %s",
			strings.Join(problems, "\n  - ")).
			WithHint("declare the secret in the secret schema or the parameter in "+
				"the manifest, or correct the name. Top-level fields: %s",
				strings.Join(ports.TemplateFields(), ", "))
	}
	return nil
}

// checkRuntimeFiles refuses what the bundle's runtime files depend on and the
// manifest does not declare: an image or parameter variable nothing sets, a
// service a secret's rotation would restart that no file defines, and a named
// volume beside `backup.data: none`; a payload image the manifest does not
// declare, and files below the manager version their adapter says they need
// (RFC 0074 decision 7); and what a runtime cannot hold: data, for one that can
// neither inspect nor capture a volume, and a secret as a variable, for one
// with no env file (decisions 5 and 15).
//
// The files are read by each runtime's adapter, which knows what they mean, and
// a runtime with no adapter here, or one that cannot read its files alone, is
// not checked. Every runtime the release declares is, since an installation may
// be created on any of them (.telltale/logs/quadlet-adapter.md, "The wiring"), and with
// more than one each problem names its runtime. A platform whose files differ
// from another's is read apart, and each problem names the platforms it was
// found on (RFC 0080 decision 18), except a secret's service, which any
// platform's files may define. So is each selection of profiles a deployment
// can make, and a problem some lack names those it was found in (RFC 0074
// decision 84). Only the two variable families
// the manifest names are judged: any other name in the product's namespace
// falls back to its default everywhere, which may be what was meant.
//
// Except the host's two, PLATFORM and ARCHITECTURE, which a manager before
// PlatformValuesMinManagerVersion does not set: a file reading either needs
// the floor (RFC 0080 decision 7). Files the reader could not follow are not
// judged, and below the floor that is said on warn (decision 15).
func checkRuntimeFiles(rel domain.Release, schema domain.SecretSchema, runtimes []ports.Runtime,
	warn io.Writer) (payloadNeeds, error) {
	declaredRuntimes := rel.Manifest.DeclaredRuntimes()
	prefix := ports.HookEnv{Product: rel.Name()}.Prefix() + "_"
	declared := ops.ReleaseVariables(rel.Name(), rel.Manifest)
	floor := domain.MustParseVersion(domain.PlatformValuesMinManagerVersion)
	declaredFloor := rel.Manifest.Compatibility.MinManagerVersion
	belowFloor := declaredFloor.LessThan(floor)
	declaresFloor := "none"
	if !declaredFloor.IsZero() {
		declaresFloor = declaredFloor.String()
	}

	// What one read of a runtime's files says, each problem unlabelled.
	judge := func(runtime string, read ports.BundleFiles) []string {
		var found []string
		for _, v := range read.Variables {
			judged := strings.HasPrefix(v, prefix+"IMAGE_") || strings.HasPrefix(v, prefix+"PARAM_")
			if judged && !declared[v] {
				found = append(found, fmt.Sprintf("%s is interpolated, and no image or parameter in the manifest sets it", v))
			}
			if belowFloor && (v == prefix+"PLATFORM" || v == prefix+"ARCHITECTURE") {
				found = append(found, fmt.Sprintf(
					"%s is interpolated, which a manager before %s does not set, so "+
						"compatibility.min_manager_version must be at least %s, and the manifest declares %s",
					v, floor, floor, declaresFloor))
			}
		}
		if read.MinManagerVersion != "" &&
			declaredFloor.LessThan(domain.MustParseVersion(read.MinManagerVersion)) {
			found = append(found, fmt.Sprintf("the files are read by a manager of %s or later, so "+
				"compatibility.min_manager_version must be at least %s, and the manifest declares %s",
				read.MinManagerVersion, read.MinManagerVersion, declaresFloor))
		}
		for _, image := range read.Payloads {
			if _, ok := rel.Manifest.Images[image]; !ok {
				found = append(found, fmt.Sprintf("a service runs a program of image %q, which images does not declare", image))
			}
		}
		found = append(found, envFileProblems(rel, schema, read, "")...)
		// A named volume is data, and the declaration must not hide it from
		// the backup that would otherwise capture it (RFC 0063 decision 6).
		// Asked of this runtime: another may keep the volume its own files
		// define (RFC 0084 decision 8).
		if rel.Manifest.KeepsNoData(runtime) {
			for _, vol := range read.Volumes {
				found = append(found, fmt.Sprintf(
					"the files define the named volume %q, and backup.data: none says the product keeps no data", vol))
			}
		}
		return found
	}

	var problems []string
	// Where the declared runtimes run, adapterless ones included (RFC 0084
	// decision 5): every platform the release is made for runs one, and a
	// profile narrowed to platforms is narrowed to one its runtime runs on.
	// Judged once the release declares the manager that counts runtimes by
	// platform, and as before while it declares less (.telltale/specs/0084-one-release-for-several-platforms-runtimes-narrowed-to-platforms-and-data-per-runtime/logs/rfc-0084.md).
	if !declaredFloor.LessThan(domain.MustParseVersion(domain.RuntimePlatformsMinManagerVersion)) {
		var covered []domain.Platform
		for _, name := range declaredRuntimes.Names() {
			on := ops.RuntimeRunsOn(name, runtimes, rel.Manifest.RuntimePlatforms(name))
			covered = append(covered, on...)
			narrowed := declaredRuntimes[name].Platforms
			for _, profile := range slices.Sorted(maps.Keys(narrowed)) {
				runsThere := slices.ContainsFunc(narrowed[profile], func(p domain.Platform) bool { return slices.Contains(on, p) })
				if len(on) > 0 && !runsThere {
					problems = append(problems, fmt.Sprintf("%s: profile %q is narrowed to %s, where %s does not run, "+
						"so no installation can select it", name, profile, domain.JoinPlatforms(narrowed[profile]), name))
				}
			}
		}
		for _, p := range rel.Manifest.Requirements.RunsOn() {
			if len(declaredRuntimes) > 0 && !slices.Contains(covered, p) {
				problems = append(problems, fmt.Sprintf(
					"requirements.platforms lists %s, where no runtime the release declares runs", p))
			}
		}
	}
	needs := payloadNeeds{}
	// Every service the runtimes' files define, for a secret's services.
	var services []string
	servicesPartial := false
	for _, runtime := range runtimes {
		reader, ok := runtime.(ports.BundleReader)
		if !ok {
			continue
		}
		decl, ok := declaredRuntimes[runtime.Name()]
		if !ok {
			continue
		}
		named := ""
		if len(declaredRuntimes) > 1 {
			named = runtime.Name()
		}

		// What the runtime cannot hold, whatever its files say: the
		// capability decides, so neither Compose nor Quadlet, which have
		// all three, is asked anything new (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, refusals by
		// capability).
		_, inspects := runtime.(ports.VolumeInspector)
		_, captures := runtime.(ports.VolumeCapturer)
		if !inspects && !captures && !rel.Manifest.KeepsNoData(runtime.Name()) {
			problems = append(problems, fmt.Sprintf("%s keeps no data a backup can capture, so the release "+
				"must declare backup.data: none, for itself or under runtimes.%s", runtime.Name(), runtime.Name()))
		}
		if _, ok := runtime.(ports.EnvFileFormatter); !ok {
			for _, s := range schema.Secrets {
				if s.Env != "" {
					problems = append(problems, fmt.Sprintf("%s cannot give secret %q to a service as the "+
						"variable %s; deliver it as a file", runtime.Name(), s.Name, s.Env))
				}
			}
		}

		// The files each platform the runtime runs on layers for each
		// selection of profiles a deployment there can make, each set read
		// once, and once for every platform when no platform's differ (RFC
		// 0080 decision 18; RFC 0074 decision 84, .telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074-decision-84.md).
		platforms := ops.RuntimeRunsOn(runtime.Name(), runtimes, rel.Manifest.RuntimePlatforms(runtime.Name()))
		if namer, says := runtime.(ports.PlatformNamer); len(platforms) == 0 && says && decl.RunsOn != nil {
			// Narrowed by its runs_on to platforms its adapter does not
			// run on (RFC 0084 decision 5).
			problems = append(problems, fmt.Sprintf("%s is narrowed to %s, where it does not run; it runs on %s",
				runtime.Name(), domain.JoinPlatforms(decl.RunsOn), domain.JoinPlatforms(namer.Platforms())))
			continue
		}
		if len(platforms) == 0 {
			// Ruled out everywhere the release runs: refused once the
			// release declares the manager that knows where each runtime
			// runs, and judged there, as before, while it declares less
			// (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, a runtime the release cannot run).
			namer, says := runtime.(ports.PlatformNamer)
			if says && !declaredFloor.LessThan(domain.MustParseVersion(domain.NativeRuntimesMinManagerVersion)) {
				problems = append(problems, fmt.Sprintf("%s runs on %s, which requirements.platforms does not list",
					runtime.Name(), domain.JoinPlatforms(namer.Platforms())))
				continue
			}
			platforms = rel.Manifest.Requirements.RunsOn()
		}
		label := ""
		if named != "" {
			label = named + ": "
		}
		// The selections that layer the same files, which are read once.
		type layering struct{ with, files []string }
		sets := make([][]layering, len(platforms))
		for i, p := range platforms {
			selections, total, all := decl.Selections(string(p), selectionsRead)
			if !all {
				fmt.Fprintf(warn, "warning: %sthe profiles make %d selections of profiles on %s, more than the %d "+
					"verify reads, so it read each profile outside combinable with every combinable one, "+
					"and no smaller selection\n", label, total, p, selectionsRead)
			}
			for _, selection := range selections {
				files, err := decl.FilesFor(selection, string(p))
				if err != nil {
					return nil, err
				}
				with := selectionName(selection)
				if at := slices.IndexFunc(sets[i], func(l layering) bool { return slices.Equal(l.files, files) }); at >= 0 {
					sets[i][at].with = append(sets[i][at].with, with)
				} else {
					sets[i] = append(sets[i], layering{[]string{with}, files})
				}
			}
		}
		runsOn := platforms
		// Platforms read alike only when the same selections layer the same
		// files, so a problem still names each selection it was found in.
		perPlatform := slices.ContainsFunc(sets, func(set []layering) bool {
			return !slices.EqualFunc(set, sets[0], func(a, b layering) bool {
				return slices.Equal(a.files, b.files) && slices.Equal(a.with, b.with)
			})
		})
		if !perPlatform {
			sets, platforms = sets[:1], nil
		}

		// With profiles, a problem some selection lacks names the selections
		// it was found in, and a file that cannot be read the one it was read
		// for.
		profiled := len(decl.Profiles) > 0
		var messages, readFor []string
		foundOn, foundIn := map[string][]string{}, map[string][]string{}
		partial := false
		for i, layered := range sets {
			for _, l := range layered {
				for _, with := range l.with {
					if !slices.Contains(readFor, with) {
						readFor = append(readFor, with)
					}
				}
				read, err := reader.ReadBundle(rel.Name(), rel.Root, l.files)
				if err != nil {
					// With more than one runtime, which one's files these are.
					whose := named
					if profiled {
						whose = strings.TrimSpace(whose + " " + selectionsNamed(l.with))
					}
					if e := domain.AsError(err); whose != "" {
						labelled := *e
						labelled.Message = whose + ": " + e.Message
						return nil, &labelled
					}
					return nil, err
				}
				on := runsOn
				if platforms != nil {
					on = platforms[i : i+1]
				}
				for _, image := range read.Payloads {
					for _, p := range on {
						if !slices.Contains(needs[image], p) {
							needs[image] = append(needs[image], p)
						}
					}
				}
				partial = partial || read.ServicesPartial || len(read.ExtendsUnread) > 0 || envFileUnread(read, prefix)
				servicesPartial = servicesPartial || read.ServicesPartial
				services = append(services, read.Services...)
				for _, msg := range judge(runtime.Name(), read) {
					if _, seen := foundOn[msg]; !seen {
						messages = append(messages, msg)
						foundOn[msg] = nil
					}
					if platforms != nil && !slices.Contains(foundOn[msg], string(platforms[i])) {
						foundOn[msg] = append(foundOn[msg], string(platforms[i]))
					}
					for _, with := range l.with {
						if !slices.Contains(foundIn[msg], with) {
							foundIn[msg] = append(foundIn[msg], with)
						}
					}
				}
			}
		}
		for _, msg := range messages {
			where := strings.TrimSpace(named + " " + strings.Join(foundOn[msg], ", "))
			if in := foundIn[msg]; profiled && len(in) < len(readFor) {
				where = strings.TrimSpace(where + " " + selectionsNamed(in))
			}
			if where != "" {
				where += ": "
			}
			problems = append(problems, where+msg)
		}

		if belowFloor && partial {
			fmt.Fprintf(warn, "warning: %sthe runtime files include, extend or read env files verify cannot follow, "+
				"which were not checked for %sPLATFORM or %sARCHITECTURE; a manager before %s sets "+
				"neither, so read them with a fallback or declare that version\n", label, prefix, prefix, floor)
		}
	}

	// A secret's service is looked for in every runtime's files, and every
	// platform's, at once: one that only some define is left out elsewhere,
	// as one behind a profile is, since a restart keeps the services its
	// runtime defines (.telltale/logs/issue-697.md). A file that includes others
	// defines services this did not read, and refusing one of those would
	// refuse a correct bundle.
	if !servicesPartial {
		for _, s := range schema.Secrets {
			for _, svc := range s.Services {
				if !slices.Contains(services, svc) {
					problems = append(problems,
						fmt.Sprintf("secret %q restarts service %q, which no runtime file defines", s.Name, svc))
				}
			}
		}
	}

	if len(problems) > 0 {
		return nil, domain.ValidationError(nil,
			"the bundle's runtime files and its manifest disagree:\n  - %s",
			strings.Join(problems, "\n  - ")).
			WithHint("declare the image or parameter, or correct the variable; " +
				"a secret's services must be ones the runtime files define; " +
				"a release declaring backup.data: none defines no named volume; " +
				"a release reading the host's platform or architecture declares the manager that sets them; " +
				"a runtime runs on a platform the release declares, and holds only what it can; " +
				"each platform the release declares runs one of its runtimes")
	}
	return needs, nil
}

// selectionsRead is the most selections of one runtime's profiles on one
// platform verify reads each of; past it, it reads each alternative with
// every combinable profile (RFC 0074 decision 84).
const selectionsRead = 256

// selectionName names a selection of profiles in a problem found in it.
func selectionName(profiles []string) string {
	switch len(profiles) {
	case 0:
		return "with no profile"
	case 1:
		return "with profile " + profiles[0]
	default:
		return "with profiles " + domain.JoinAnd(profiles)
	}
}

// selectionsNamed names the first of the selections a problem was found in,
// and counts the others.
func selectionsNamed(with []string) string {
	switch len(with) {
	case 1:
		return with[0]
	case 2:
		return with[0] + " and 1 other selection"
	default:
		return fmt.Sprintf("%s and %d other selections", with[0], len(with)-1)
	}
}

// envFileUnread reports whether a service reads an env file the reader could
// not, which Compose interpolates: one whose path is interpolated or outside
// the bundle, and not `format: raw`. The one the manager writes for a secret,
// named by its <PRODUCT>_ENV_FILE_ variable alone, holds the secret's values
// and is not one (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, review of #620).
func envFileUnread(read ports.BundleFiles, prefix string) bool {
	for _, entries := range read.EnvFiles {
		for _, entry := range entries {
			managed := len(entry.Variables) == 1 && strings.HasPrefix(entry.Variables[0], prefix+"ENV_FILE_") &&
				namesEnvFile(entry, entry.Variables[0])
			if !entry.Read && !entry.Raw && !managed {
				return true
			}
		}
	}
	return false
}

// envFileProblems is what a runtime's files get wrong about the secrets they
// take as variables (RFC 0064 decisions 1, 11 and 14). On either runtime, a
// service whose own environment would shadow the variable: Compose's
// `environment:`, and Quadlet's Environment=, which Podman applies over the
// env file. On Compose alone, a service whose env file the files never name,
// two services one variable would name, and an ENV_FILE variable no secret
// sets; Quadlet needs none of those, since morzer's own drop-in names the file,
// and its reader says so through NamesEnvFiles.
func envFileProblems(rel domain.Release, schema domain.SecretSchema, read ports.BundleFiles, label string) []string {
	var problems []string
	byService := schema.EnvByService()
	var managedEnvFiles []string
	for _, service := range slices.Sorted(maps.Keys(byService)) {
		managedEnvFiles = append(managedEnvFiles, ops.EnvFileVariable(rel.Name(), service))
	}
	named := map[string]string{}
	for _, service := range slices.Sorted(maps.Keys(byService)) {
		// One the read files do not define is either behind a file this
		// could not follow or reported as undefined below; either way,
		// nothing here is known about it.
		if !slices.Contains(read.Services, service) {
			continue
		}
		// What it inherits could set a delivered variable and win, and is
		// not known: refused rather than accepted unread.
		if slices.Contains(read.ExtendsUnread, service) {
			problems = append(problems, fmt.Sprintf(
				"%sservice %q extends a service in a file verify cannot read, outside the bundle, absolute or "+
					"interpolated, whose environment could override the secrets it takes as variables",
				label, service))
		}
		for _, decl := range byService[service] {
			if slices.Contains(read.Environment[service], decl.Env) {
				problems = append(problems, fmt.Sprintf(
					"%sservice %q sets %s in its environment, which wins over the env file that delivers secret %q",
					label, service, decl.Env, decl.Name))
			}
		}
		if !read.NamesEnvFiles {
			continue
		}
		variable := ops.EnvFileVariable(rel.Name(), service)
		if other, taken := named[variable]; taken {
			problems = append(problems, fmt.Sprintf(
				"%sservices %q and %q would both read %s", label, other, service, variable))
			continue
		}
		named[variable] = service
		reads := false
		for _, entry := range read.EnvFiles[service] {
			reads = reads || namesEnvFile(entry, variable)
			// Any managed env file, the service's own or another's: raw
			// keeps the quotes the manager writes for Compose, and an
			// optional file starts the service without the secrets in it
			// while it is missing (RFC 0064 decisions 1 and 6).
			for _, managed := range managedEnvFiles {
				if !namesEnvFile(entry, managed) {
					continue
				}
				if entry.Raw {
					problems = append(problems, fmt.Sprintf(
						"%sservice %q reads %s with format: raw, which keeps the quotes the env file is written with",
						label, service, managed))
				}
				if entry.Optional {
					problems = append(problems, fmt.Sprintf(
						"%sservice %q reads %s with required: false, which starts it without its secret "+
							"while the file is missing", label, service, managed))
				}
			}
		}
		if !reads {
			problems = append(problems, fmt.Sprintf(
				"%sservice %q takes a secret as a variable, and no Compose file names %s as its env_file",
				label, service, variable))
			continue
		}
		problems = append(problems, laterEnvFileProblems(rel, byService, read.EnvFiles[service], service, label)...)
	}
	if !read.NamesEnvFiles {
		return problems
	}
	prefix := ops.EnvFileVariable(rel.Name(), "")
	for _, v := range read.Variables {
		if _, ok := named[v]; strings.HasPrefix(v, prefix) && !ok {
			problems = append(problems, fmt.Sprintf(
				"%s%s is interpolated, and no secret delivers a variable to that service", label, v))
		}
	}
	return problems
}

// laterEnvFileProblems is what the env files a service reads after its own
// managed one set over it: Compose applies them in order, and a later one
// wins. A static file setting a delivered variable, another service's managed
// file delivering one from a different secret, and a file verify cannot read
// are refused, the last since what it sets is unknown (RFC 0064 decision 14).
func laterEnvFileProblems(rel domain.Release, byService map[string][]domain.SecretDeclaration,
	entries []ports.EnvFileEntry, service, label string,
) []string {
	own := ops.EnvFileVariable(rel.Name(), service)
	last := -1
	for i, entry := range entries {
		if namesEnvFile(entry, own) {
			last = i
		}
	}
	delivers := map[string]string{}
	for _, decl := range byService[service] {
		delivers[decl.Env] = decl.Name
	}
	var problems []string
	sets := func(what, name string) {
		problems = append(problems, fmt.Sprintf(
			"%sservice %q reads %s after its env file, and it sets %s, which replaces secret %q",
			label, service, what, name, delivers[name]))
	}
	for _, entry := range entries[last+1:] {
		managed := false
		for _, other := range slices.Sorted(maps.Keys(byService)) {
			if other == service || !namesEnvFile(entry, ops.EnvFileVariable(rel.Name(), other)) {
				continue
			}
			managed = true
			for _, decl := range byService[other] {
				if secret, ok := delivers[decl.Env]; ok && secret != decl.Name {
					sets(ops.EnvFileVariable(rel.Name(), other), decl.Env)
				}
			}
		}
		switch {
		case managed || namesEnvFile(entry, own):
		case !entry.Read:
			problems = append(problems, fmt.Sprintf(
				"%sservice %q reads %s after its env file, which verify cannot read to see whether it sets "+
					"a delivered variable", label, service, entry.Path))
		default:
			for _, name := range entry.Names {
				if _, ok := delivers[name]; ok {
					sets(entry.Path, name)
				}
			}
		}
	}
	return problems
}

// namesEnvFile reports whether an env_file entry is the env file variable
// names: its whole path is the variable, so one built around it, a backup
// beside it, is another file.
func namesEnvFile(entry ports.EnvFileEntry, variable string) bool {
	return entry.Path == "${"+variable+"}" || entry.Path == "$"+variable
}

// checkTemplatesRender renders every declared template against a synthetic
// context.
//
// Opt-in, and permanently so (RFC 0013 decision 12). The context invents its
// values, so a passing render check says the template referred to nothing that
// does not exist -- not that it will render on a customer's machine. Making it
// default would turn "verify passed" into a guarantee it cannot keep, which is
// the failure `verify` parsing templates at all exists to remove.
//
// The bundle's own declarations are not invented: the secret names come from the
// schema the manifest points at, so `{{ secretFile .Secrets "typo" }}` fails
// here. That is the half of this check that carries information a parse cannot.
//
// Each template renders once per runtime, platform and architecture a manager
// runs the release on (RFC 0080 decision 6), and an entry that names its
// platforms on those alone (decision 14). A template's failures with the
// same message are one line naming every pair they happened on, and a release
// rendered for one pair has no label at all (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md).
func checkTemplatesRender(rel domain.Release, runtimes []ports.Runtime) error {
	// A declared-but-broken schema is this function's failure to report,
	// not a reason to render against an empty secret map: every
	// `secretFile` call would then fail with a message about the secret
	// rather than about the schema that could not be read.
	schema, err := release.LoadSecretSchema(rel)
	if err != nil {
		return err
	}
	pairs, err := renderPairs(rel, runtimes)
	if err != nil {
		return err
	}

	var problems []string
	for i, c := range rel.Manifest.Configuration {
		field := fmt.Sprintf("configuration[%d].template", i)
		raw, err := gotemplate.ReadTemplate(rel.Root, c.Template)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %s", field, domain.AsError(err).Message))
			continue
		}
		// An entry renders for the platforms it names alone (RFC 0080
		// decision 14), and one no pair is left for fails rather than
		// passing on nothing, as a release with none does.
		var on []ports.RenderPair
		for _, pair := range pairs {
			if c.On(pair.Host.Platform) {
				on = append(on, pair)
			}
		}
		if len(on) == 0 {
			problems = append(problems, fmt.Sprintf("%s: renders on %s alone, where no manager runs the release, "+
				"so it is never checked; managers are built for %s", field, domain.JoinPlatforms(c.Platforms),
				domain.JoinAnd(domain.ManagerBuilds)))
			continue
		}
		var messages []string
		failedOn := map[string][]string{}
		for _, pair := range on {
			if err := gotemplate.CheckRender(rel, schema, pair, c.Template, raw); err != nil {
				msg := domain.AsError(err).Message
				if failedOn[msg] == nil {
					messages = append(messages, msg)
				}
				failedOn[msg] = append(failedOn[msg], pair.String())
			}
		}
		for _, msg := range messages {
			label := field
			if len(pairs) > 1 {
				label += " (" + strings.Join(failedOn[msg], ", ") + ")"
			}
			problems = append(problems, fmt.Sprintf("%s: %s", label, msg))
		}
	}

	if len(problems) > 0 {
		// The field list is derived from the render context rather than
		// restated, so it cannot come to advertise a field that was
		// renamed -- which is the one thing an author reading this hint
		// would take at face value.
		return domain.ValidationError(domain.ErrTemplateRender,
			"the bundle declares templates that do not render:\n  - %s",
			strings.Join(problems, "\n  - ")).
			WithHint("the context is synthetic, so this is a smoke test -- but a "+
				"template that cannot render against invented values usually "+
				"refers to something no installation defines either. "+
				"Top-level fields: %s", strings.Join(ports.TemplateFields(), ", "))
	}
	return nil
}

func newReleaseFetchCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "fetch <ref>",
		Short: "Fetch a release bundle into the release store",
		Long: "Resolves a reference, verifies it, and copies it into the release store\n" +
			"without making it current. Use `morzer apply` to activate it.\n\n" +
			"Takes a bundle directory, a tar.zst archive, an https:// URL or an oci://\n" +
			"reference. An HTTPS server that wants a credential is sent the one\n" +
			"`morzer release source add` configured for it.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := ports.ParseRef(args[0])
			if err != nil {
				return err
			}
			// Before the fetch, so one that fails still says so.
			ops.WarnPasswordInRef(app.Deps, args[0])
			// No scheme pre-check: the source registry refuses a
			// scheme it has no adapter for, and naming the supported
			// ones is its job rather than every call site's.
			resolved, err := app.Deps.Source.Resolve(cmd.Context(), ref)
			if err != nil {
				return err
			}

			// Shared with channel staging rather than restated here:
			// a poll and an operator must land the same bundle under
			// the same signature policy.
			rel, present, err := ops.FetchIntoStore(cmd.Context(), app.Deps, ref, resolved)
			if err != nil {
				return err
			}

			// Carried on the result rather than assigned beside it:
			// finish is what publishes JSON, and it publishes
			// result.Data -- so a payload written to app.jsonData
			// first is overwritten by this call's empty one, and
			// `release fetch --json` reports nothing about what it
			// fetched.
			data := map[string]any{
				"version": rel.Version(), "digest": rel.Digest, "root": rel.Root,
			}
			if present {
				app.finish(ops.Result{Data: data,
					Summary: fmt.Sprintf("release %s is already present", rel.Version())})
				return nil
			}
			app.finish(ops.Result{Data: data,
				Summary: fmt.Sprintf("fetched %s %s into %s", rel.Name(), rel.Version(), rel.Root)})
			return nil
		},
	}
}

func newReleasePruneCommand(app *App) *cobra.Command {
	var keep int

	cmd := &cobra.Command{
		Use:   "prune",
		Short: "Remove old releases beyond the retention policy",
		Long: "Never removes the current or previous release, whatever the retention\n" +
			"setting says: rollback depends on both being present. A release\n" +
			"staged and not yet installed is exempt too, for the same reason:\n" +
			"pruning the candidate a poll just fetched makes staging pointless.\n\n" +
			"The images a pruned release put in the runtime's store go with it, unless\n" +
			"a release left on this machine, in any installation, still names them.\n" +
			"Takes the deployment lock, so it waits for or refuses beside an update.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := ops.PruneReleasesLocked(cmd.Context(), app.Deps, keep, app.operationOptions())
			if err != nil {
				return err
			}

			if app.json != nil {
				app.jsonData = res
				return nil
			}
			app.finish(ops.Result{Summary: pruneSummary(res)})
			return nil
		},
	}

	cmd.Flags().IntVar(&keep, "keep", 0, "number of non-active releases to retain; 0 uses the policy")
	return cmd
}

// pruneSummary is `release prune` for a terminal: the releases, then what
// became of their images, one name to a line.
func pruneSummary(res ops.PruneResult) string {
	if len(res.Removed) == 0 {
		return "nothing to prune"
	}
	removed, kept := "removed", "kept"
	if res.DryRun {
		removed, kept = "would remove", "would keep"
	}

	lines := []string{fmt.Sprintf("%s %d release(s): %v", removed, len(res.Removed), res.Removed)}
	if len(res.Images.Removed) > 0 {
		lines = append(lines, fmt.Sprintf("%s %d image(s):", removed, len(res.Images.Removed)))
		for _, ref := range res.Images.Removed {
			lines = append(lines, "  "+ref)
		}
	}
	if len(res.Images.Kept) > 0 {
		lines = append(lines, fmt.Sprintf("%s %d image(s):", kept, len(res.Images.Kept)))
		for _, k := range res.Images.Kept {
			lines = append(lines, fmt.Sprintf("  %s: %s", k.Ref, k.Why))
		}
	}
	if res.Images.Skipped != "" {
		lines = append(lines, fmt.Sprintf("%s no images: %s", removed, res.Images.Skipped))
	}
	return strings.Join(lines, "\n")
}

// openBundle loads the bundle at path: a directory, or a tar.zst archive of
// one, unpacked into a temporary directory that cleanup removes.
//
// Unpacked by the local source rather than here, so the limits that
// stop a hostile archive are the ones `init` and `update` apply, and an error
// about the contents names the archive rather than a directory that is gone.
func openBundle(path string) (domain.Release, func(), error) {
	if !local.IsArchive(path) {
		rel, err := release.Load(path)
		return rel, func() {}, err
	}
	tmp, err := os.MkdirTemp("", "morzer-bundle-")
	if err != nil {
		return domain.Release{}, func() {}, domain.Internal(err, "cannot create a temporary directory")
	}
	cleanup := func() { _ = atomicfs.RemoveAll(tmp) }
	rel, err := local.New().Unpack(path, tmp)
	if err != nil {
		cleanup()
		return domain.Release{}, func() {}, err
	}
	return rel, cleanup, nil
}

// loadRelease reads a release from a bundle directory, an archive or the
// installed versions, as `release show` resolves its argument.
func (a *App) loadRelease(ctx context.Context, arg string) (domain.Release, func(), error) {
	if isFile(arg) {
		return openBundle(arg)
	}
	root, err := a.releaseRoot(ctx, []string{arg})
	if err != nil {
		return domain.Release{}, func() {}, err
	}
	rel, err := release.Load(root)
	return rel, func() {}, err
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// releaseRoot resolves an optional version argument to a release directory.
func (a *App) releaseRoot(ctx context.Context, args []string) (string, error) {
	if len(args) == 1 {
		// A path takes precedence over a version, so `release show
		// ./bundle` works on a machine with no installation at all.
		info, err := os.Stat(args[0])
		if err == nil && info.IsDir() {
			return args[0], nil
		}
		// A path that could not be looked at is reported as that, unless
		// it reads as a version, which is then what it names.
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			if _, verr := domain.ParseVersion(args[0]); verr != nil {
				// The reason alone: a PathError repeats the path.
				reason := err
				var pathErr *fs.PathError
				if errors.As(err, &pathErr) {
					reason = pathErr.Err
				}
				return "", domain.ValidationError(err, "cannot read %q: %v", args[0], reason)
			}
		}
	}

	// Everything below reads this installation's release store -- the
	// version branch resolves against Paths.ReleaseDir, the bare form reads
	// the current-release record -- so this is where a machine holding
	// several installations has to be told which. Asked here rather than by
	// the command's declared scope, because the scope is resolved before the
	// argument is parsed and the argument is what decides.
	if err := a.Deps.RequireInstallationChosen(); err != nil {
		return "", err
	}

	if len(args) == 1 {
		version, err := domain.ParseVersion(args[0])
		if err != nil {
			return "", domain.Usage("%q is neither a directory nor a version", args[0])
		}
		root := a.Deps.Paths.ReleaseDir(version.String())
		if _, err := os.Stat(root); err != nil {
			return "", domain.ValidationError(domain.ErrReleaseNotFound,
				"release %s is not installed", version).
				WithHint("run `morzer release list` to see what is available")
		}
		return root, nil
	}

	current, err := a.Deps.State.CurrentRelease(ctx)
	if err != nil {
		return "", err
	}
	if current.IsZero() {
		return "", domain.InstallationError(domain.ErrReleaseNotFound,
			"no release is installed").
			WithHint("pass a bundle path, or install one first")
	}
	return current.Root, nil
}

// newReleaseIngestCommand loads the images the installed release carries.
//
// An operator-facing command because the condition it fixes is one an operator
// meets: `apply` refuses to converge while an image marked `from: bundle` is
// not in the local store, and the alternative to this command would be
// re-installing a release to load images it already contains.
//
// It is also what `init` and `update` run, rather than a second implementation
// of the same idea -- RFC 0011 decision 12, which asked for an explicit,
// re-runnable step precisely so that the lifecycle and the operator would not
// be doing two different things.
func newReleaseIngestCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "ingest",
		Short: "Load the images the installed release carries into the local store",
		Long: "Serves the release's OCI layout on loopback and has the container\n" +
			"runtime pull each bundled image out of it, leaving each one named\n" +
			"locally so the deployment can resolve it with no registry.\n\n" +
			"Idempotent: an image already loaded is not read again. Nothing here\n" +
			"touches the network -- the bytes are the ones the bundle shipped, and\n" +
			"the signature that covered them covered these.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				return ops.IngestImages(ctx, app.Deps, app.operationOptions())
			})
		},
	}
}
