package cli

import (
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui/views"
)

// `morzer fleet` — RFC 0026, whole.
//
// Three verbs and, by decision 2, none that acts on a machine. `forget`
// deletes one gone machine's objects from a target, and refuses a row that is
// still published (#726). There is no `fleet
// update`, no `fleet exec` and no fan-out, and the fact that updating ten
// machines therefore means ten `morzer update`s over ssh is load-bearing rather
// than an omission: it keeps the destructive path per-machine, per-decision and
// locally journalled. Every user of this will ask for that to be relaxed within
// a week. The refusal is the product.

func newFleetCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "fleet",
		Short: "See several machines without running a control plane",
		Long: "Each installation publishes one small document at a stable key on a\n" +
			"target it already uses, and a stateless command reads them back. No\n" +
			"agent, no listener, no database, and no inbound connection to a\n" +
			"managed machine — which is the point rather than a limitation.\n\n" +
			"The read is the valuable half, and it is the only half. There is no\n" +
			"command here that acts on a remote machine, and there will not be:\n" +
			"a console that can act needs to know who may act, and that is the\n" +
			"authorisation model this project exists without.\n\n" +
			"Docs: https://morzecrew.github.io/morzer/latest/reference/fleet/",
	}
	cmd.AddCommand(
		installationScope(newFleetPublishCommand(app)),
		machineScope(newFleetListCommand(app)),
		machineScope(newFleetForgetCommand(app)),
	)
	return cmd
}

func newFleetForgetCommand(app *App) *cobra.Command {
	var (
		targetURL       string
		credentialsFile string
		proxy           proxyFlags
		product         string
		staleAfter      time.Duration
	)

	cmd := &cobra.Command{
		Use:   "forget <installation-id>",
		Short: "Delete a gone machine's row, facts and signatures from a target",
		Long: "Deletes one installation's fleet row from a target, then the row's\n" +
			"signatures, its facts with theirs, and its identity object: what a\n" +
			"machine that is gone left there, and every `fleet ls` reads again. A\n" +
			"rebuilt machine gets a new id, so nothing replaces them. The row goes\n" +
			"first, on its own, so a target that refuses keeps a whole row.\n\n" +
			"It acts on no machine. It refuses, unless --force, an installation of\n" +
			"that id on this machine, whose own removal deletes its row; a record\n" +
			"of the product's here that it cannot read, which may be that\n" +
			"installation; a row published within --stale-after, whose machine may\n" +
			"still publish; and a row it cannot read, since then it cannot tell. A\n" +
			"row that is not there or does not say when it was published is\n" +
			"forgotten: what a crash or a one-off publish leaves.",
		Example: "  morzer fleet forget inst_01... --product demo --target s3://acme-fleet/demo\n" +
			"  morzer fleet forget inst_01... --product demo --target git+ssh://git@host/acme/fleet.git --dry-run\n" +
			"  morzer fleet forget inst_01... --product demo --target s3://acme-fleet/demo --json | jq -r '.data.keys[]'",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			creds, err := readCredentialsFile(credentialsFile)
			if err != nil {
				return err
			}
			target, err := proxy.options(ops.TargetOptions{
				Options: app.operationOptions(), URL: targetURL, Credentials: creds,
			})
			if err != nil {
				return err
			}
			report, err := ops.FleetForget(cmd.Context(), app.Deps, ops.FleetForgetOptions{
				TargetOptions: target, Product: product, InstallationID: args[0], StaleAfter: staleAfter,
			})
			if err != nil {
				return err
			}
			verb := "forgot"
			if report.DryRun {
				verb = "would forget"
			}
			app.finish(ops.Result{
				Summary: fmt.Sprintf("%s %s %s on %s: %d objects", verb, report.Product, report.InstallationID,
					report.Target, len(report.Keys)),
				Data: report,
			})
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&targetURL, "target", "", "target the installation published its fleet row to, a git repository among them")
	f.StringVar(&credentialsFile, "credentials-file", "", "YAML file holding the target's credentials")
	proxy.bind(f, "reach --target")
	f.StringVar(&product, "product", "", "the installation's product")
	f.DurationVar(&staleAfter, "stale-after", 0,
		"forget a row only once it is this old, or its heartbeat if longer (default 24h)")
	return cmd
}

func newFleetPublishCommand(app *App) *cobra.Command {
	var (
		targetURL       string
		credentialsFile string
		proxy           proxyFlags
	)

	cmd := &cobra.Command{
		Use:   "publish",
		Short: "Write this installation's row to the targets it already uses",
		Long: "Publishes one small document saying what is deployed here, whether it\n" +
			"is running, whether its configuration has drifted and what it last\n" +
			"did — to the same targets this installation keeps its backups on, or to\n" +
			"its git sync.target in their place, at a key derived from the product\n" +
			"and the installation id.\n\n" +
			"What it never carries: parameter values, hostnames, container logs,\n" +
			"configuration content. Drift is published as a *count* of targets\n" +
			"that differ, because the number is the signal and the files are on\n" +
			"this machine for whoever is allowed to look.\n\n" +
			"An installation with a target publishes on an hourly timer, and\n" +
			"running this by hand is safe at any time and safe to repeat: it\n" +
			"reads what is already at the key first and declines to replace a\n" +
			"newer row with an older one, or one a newer manager wrote.\n" +
			"`--force` overrides both, which is the way back when a stray\n" +
			"document is sitting at the key. That check is best effort — a\n" +
			"write-only credential cannot perform it, which is the credential this\n" +
			"design wants, so the report says when it was skipped rather than\n" +
			"refusing to publish.\n\n" +
			"A failed publish fails nothing. A row that did not leave is a gap in\n" +
			"a view whose subject is fine, and this machine still knows everything\n" +
			"the row would have said.",
		Example: "  morzer fleet publish\n" +
			"  morzer fleet publish --dry-run\n" +
			"  morzer fleet publish --json | jq -r '.data.key'",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			creds, err := readCredentialsFile(credentialsFile)
			if err != nil {
				return err
			}
			// For the row's `last_at`. Best effort, as for `status`: a
			// machine with no release still publishes, and the row
			// says the backups were not listed.
			_ = app.attachBackupEngine(cmd.Context())

			target, err := proxy.options(ops.TargetOptions{
				Options:     app.operationOptions(),
				URL:         targetURL,
				Credentials: creds,
			})
			if err != nil {
				return err
			}
			result, err := ops.FleetPublish(cmd.Context(), app.Deps, ops.FleetPublishOptions{
				TargetOptions: target,
			})
			if err != nil {
				return err
			}
			app.finish(result)

			// Non-zero when a target did not answer, so a cron job finds
			// out. A row declined because something newer was already
			// there is not a failure: that is the check working.
			if report, ok := result.Data.(ops.FleetPublishReport); ok && report.Unreachable() {
				return domain.Preflight(nil, "some targets did not answer")
			}
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&targetURL, "target", "",
		"target URL to publish to, a git repository among them; when omitted, a git sync.target, or else the installation's backup targets")
	f.StringVar(&credentialsFile, "credentials-file", "",
		"YAML file holding the target's credentials")
	proxy.bindWithSecrets(f, "reach --target")
	return cmd
}

func newFleetListCommand(app *App) *cobra.Command {
	var (
		credentialsFile string
		proxy           proxyFlags
		rosterFile      string
		staleAfter      time.Duration
	)

	cmd := &cobra.Command{
		Use:     "ls [target-url]",
		Aliases: []string{"list"},
		Short:   "Read every installation's row off a target",
		Long: "Lists the rows published under a target's `fleet/` prefix, fetches\n" +
			"each one and prints a table. Stateless: no daemon, no database, no\n" +
			"cache, and nothing on this machine is read or written. It runs on a\n" +
			"laptop.\n\n" +
			"A row that will not parse, that a newer manager wrote, or that sits\n" +
			"at a key naming a different installation is printed carrying that\n" +
			"problem. A view that quietly dropped what it could not read would\n" +
			"report health it never observed, which is worse than no view.\n\n" +
			"**Without `--expect` it cannot authenticate anything, and says so\n" +
			"on every run.** The `signature` column then says a signature is\n" +
			"*there*, never that it checks out — and checking one against the key\n" +
			"the row itself carries would establish nothing, because a machine\n" +
			"overwriting its neighbour's row rewrites the payload, the key and\n" +
			"the signature together.\n\n" +
			"`--expect` takes a roster: which installations exist, and the public\n" +
			"key each one signs with. It is the anchor, and it is also the only\n" +
			"way an installation that stopped publishing can appear at all — an\n" +
			"object that was never written cannot announce itself. Both answers\n" +
			"arrive together because both have the same cause.\n\n" +
			"With no target URL, the installation on this machine names them.",
		Example: "  morzer fleet ls s3://bucket/prefix\n" +
			"  morzer fleet ls s3://bucket/prefix --expect ./roster.yaml\n" +
			"  morzer fleet ls s3://bucket/prefix --credentials-file ./read.yaml\n" +
			"  morzer fleet ls --stale-after 2h\n" +
			"  morzer fleet ls --json | jq -r '.data.rows[] | select(.absent) | .installation_id'",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			creds, err := readCredentialsFile(credentialsFile)
			if err != nil {
				return err
			}
			roster, err := readRosterFile(rosterFile)
			if err != nil {
				return err
			}
			var url string
			if len(args) == 1 {
				url = args[0]
			}

			target, err := proxy.options(ops.TargetOptions{
				Options:     app.operationOptions(),
				URL:         url,
				Credentials: creds,
			})
			if err != nil {
				return err
			}
			report, err := ops.FleetList(cmd.Context(), app.Deps, ops.FleetListOptions{
				TargetOptions: target,
				StaleAfter:    staleAfter,
				Roster:        roster,
			})
			if err != nil {
				return err
			}

			if err := app.render(views.FleetOf(report)); err != nil {
				return err
			}

			// Non-zero for a row carrying a problem, so this is usable in
			// a cron job without parsing the output: a row nobody can
			// read, one the roster expects and nothing published, and one
			// signed by a key the roster does not name all count.
			// Staleness does not: it is a judgement against a threshold
			// the reader chose, and a machine deliberately published
			// weekly must not fail a check that defaults to a day.
			if report.Problems() > 0 {
				return domain.Preflight(nil, "%d row(s) carry a problem", report.Problems())
			}
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&credentialsFile, "credentials-file", "",
		"YAML file holding the target's credentials")
	proxy.bind(f, "reach the target")
	f.StringVar(&rosterFile, "expect", "",
		"roster of the installations that should be there, and the key each signs with")
	f.DurationVar(&staleAfter, "stale-after", 0,
		"call a row stale once it is this old (default 24h; a negative value judges nothing)")
	return cmd
}

// readRosterFile reads the roster `--expect` names.
//
// A file rather than repeated flags, and the shape is not a convenience: a
// roster is the trust anchor for every verdict the reader prints, so it wants
// to live in version control beside whatever else describes the fleet, be
// reviewed when a machine joins, and be diffed when one leaves.
func readRosterFile(path string) (domain.FleetRoster, error) {
	if path == "" {
		return domain.FleetRoster{}, nil
	}

	data, err := os.ReadFile(path) //nolint:gosec // a path the operator named
	if err != nil {
		return domain.FleetRoster{}, domain.Usage(
			"cannot read the roster %s: %v", path, err)
	}
	roster, err := ops.ParseFleetRoster(string(data))
	if err != nil {
		return domain.FleetRoster{}, domain.Usage(
			"%s is not a roster: %s", path, domain.AsError(err).Message).
			WithHint("%s", domain.AsError(err).Hint)
	}
	return roster, nil
}
