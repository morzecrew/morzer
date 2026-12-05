package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui/views"
)

func newConfigCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Read and change the release parameters",
		Long: "A release declares which parameters exist, what each accepts and which\n" +
			"services depend on it. This reads and changes the values for this\n" +
			"installation.\n\n" +
			"Parameters are not secrets: their values are visible in `docker inspect`,\n" +
			"in `status --json` and in the journal. Use `morzer secret` for anything\n" +
			"that must not be.\n\n" +
			"Docs: https://morzecrew.github.io/morzer/latest/operating/changing-configuration/",
	}
	cmd.AddCommand(
		newConfigListCommand(app),
		newConfigGetCommand(app),
		newConfigApplyCommand(app),
		newConfigEditCommand(app),
		newConfigSetCommand(app),
		newConfigUnsetCommand(app),
		newConfigSettingsCommand(app),
		newConfigDiffCommand(app),
	)
	return cmd
}

// newConfigDiffCommand shows where the files on disk differ from what the
// release renders, before an `apply` replaces them (RFC 0044 §5.1).
func newConfigDiffCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "diff",
		Short: "Show where the configuration files differ from the release",
		Long: "Renders every configuration file from the installed release and the\n" +
			"recorded parameters, read-only, and prints a unified diff for each file\n" +
			"on disk that differs. `apply`, `update`, `rollback` and `config set`\n" +
			"replace those files, so a hand edit shown here is lost at the next one;\n" +
			"a change meant to last belongs in a parameter.\n\n" +
			"A file that cannot be read is listed apart and not compared. Every diff\n" +
			"is scrubbed of this installation's secret values, and when they cannot\n" +
			"be loaded only the file names are shown.\n\n" +
			"It also lists the services whose containers were created from another\n" +
			"definition than the release declares, which the next `apply` re-creates.\n\n" +
			"Exits 0 whether or not anything differs; `morzer doctor` warns about it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			report, err := ops.ConfigDiff(cmd.Context(), app.Deps)
			if err != nil {
				return err
			}
			if err := app.render(report); err != nil {
				return err
			}
			// The summary is narration, so stderr: what is piped to a file or
			// a pager is the diffs alone.
			if app.json == nil && !app.Flags.quiet {
				fmt.Fprintln(app.Stream.Err, report.Summary())
			}
			return nil
		},
	}
}

func newConfigListCommand(app *App) *cobra.Command {
	var describe bool
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "Show every parameter the release declares",
		Long: "Every parameter, its effective value, and where that value came from --\n" +
			"`installation` when an operator set it, `release` when it is the\n" +
			"declared default. Values are parsed rather than echoed, so what is shown\n" +
			"is what the deployment will actually receive.\n\n" +
			"--describe adds, beneath the table, what the release says about each\n" +
			"parameter, the values it accepts and the services a change re-creates.\n" +
			"--json carries all of it either way.\n\n" +
			"A value recorded for a parameter the current release no longer declares\n" +
			"is reported as stale rather than hidden: dropping a parameter is the\n" +
			"vendor's decision, and `config unset` is what clears the leftovers.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			report, err := ops.ConfigList(cmd.Context(), app.Deps)
			if err != nil {
				return err
			}
			// A second view of the same report, as `doctor --verbose`
			// is: the wrapper embeds it, so --json is unchanged.
			if describe {
				return app.render(views.DescribedConfig{ConfigReport: report})
			}
			return app.render(report)
		},
	}
	cmd.Flags().BoolVar(&describe, "describe", false,
		"show what the release says about each parameter beneath the table")
	return cmd
}

func newConfigGetCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "get <name>",
		Short: "Print one parameter's effective value",
		Long: "Prints the value alone, so it can be used directly:\n\n" +
			"    port=$(morzer config get http_port)",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: onlyFirst(app.completeValues(configNames(""))),
		RunE: func(cmd *cobra.Command, args []string) error {
			// The same dispatch `set` makes, and for the same reason:
			// a dotted name is never a parameter, so reporting it as
			// an undeclared one sends the reader to the manifest.
			if ops.IsSettingName(args[0]) {
				setting, err := ops.GetSetting(cmd.Context(), app.Deps, args[0])
				if err != nil {
					return err
				}
				if app.json != nil {
					// The setting, not just its value: `config
					// get update.channel --json` has always
					// answered with the whole entry, and a
					// script reading .description would break.
					app.jsonData = setting
					return nil
				}
				return app.render(views.Value{Value: setting.Value})
			}

			entry, err := ops.ConfigGet(cmd.Context(), app.Deps, args[0])
			if err != nil {
				return err
			}
			if app.json != nil {
				app.jsonData = entry
				return nil
			}
			// The value alone on stdout: this is the form a script
			// substitutes, and decoration would break every one.
			return app.render(views.Value{Value: entry.Value})
		},
	}
}

func newConfigSetCommand(app *App) *cobra.Command {
	var setFiles []string
	cmd := &cobra.Command{
		Use:   "set [name=value ...] [--set-file name=path ...]",
		Short: "Change one or more parameters, or an installation setting",
		Long: "Validates each value against what the release declares, records it, and\n" +
			"re-creates the services the release says depend on it.\n\n" +
			"Re-creates rather than restarts: a published port is fixed when a\n" +
			"container is created, so restarting one would report success and leave\n" +
			"the old port in place.\n\n" +
			"A parameter that declares no dependent services is recorded and takes\n" +
			"effect on the next `apply`, which the summary says.\n\n" +
			"`--set-file name=path` reads a value from a file, and `-` from standard\n" +
			"input; it is how a multi-line `text` value is set without a terminal.\n" +
			"`morzer config edit <name>` opens one in an editor.\n\n" +
			"A dotted name is an installation setting rather than a release\n" +
			"parameter — `update.check`, `update.channel`. Those are the operator's\n" +
			"arrangement with the manager, change nothing that is running, and are\n" +
			"listed by `morzer config settings`. The exceptions are\n" +
			"`installation.domains`, which renders the configuration and re-creates\n" +
			"every running service, and `installation.profile`, which applies the\n" +
			"release under the new profile when the product is running.",
		Example: "  morzer config set http_port=8443\n" +
			"  morzer config set site_name=\"Demo Corp\" locale=en_GB\n" +
			"  morzer config set update.check=true            # an installation setting\n" +
			"  morzer config set --set-file rules=rules.txt   # a value from a file",
		Args:              cobra.ArbitraryArgs,
		ValidArgsFunction: unnamed(app.completeConfigAssignments),
		RunE: func(cmd *cobra.Command, args []string) error {
			set, err := domain.ParseAssignments(args)
			if err != nil {
				return err
			}
			settings, parameters := splitSettings(set)
			// Refused rather than run as two operations. They have
			// different machinery -- one converges a deployment, one
			// writes a flag -- so a mixed command would half-apply on
			// a failure with no single thing to report.
			//
			// Before any file is read, so the refusal waits for no
			// input: a file only ever carries a parameter.
			if len(settings) > 0 && (len(parameters) > 0 || len(setFiles) > 0) {
				return domain.Usage(
					"parameters and installation settings are set separately").
					WithHint("a setting changes what the manager does; a parameter " +
						"changes what the deployment runs, and re-creates services " +
						"to do it. `morzer config apply` changes both in one operation")
			}
			if parameters, _, err = app.readParameterFiles(parameters, setFiles); err != nil {
				return err
			}
			if len(settings) > 0 {
				return app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
					return ops.SetSettings(ctx, app.Deps, ops.SetSettingsOptions{
						Options: app.operationOptions(),
						Set:     settings,
					})
				})
			}
			return app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				return ops.ConfigSet(ctx, app.Deps, ops.ConfigSetOptions{
					Options: app.operationOptions(),
					Set:     parameters,
				})
			})
		},
	}
	cmd.Flags().StringArrayVar(&setFiles, "set-file", nil,
		"read a parameter's value from a file, as name=path; - is standard input; repeat for several")
	return cmd
}

func newConfigUnsetCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "unset <name> [name ...]",
		Short: "Return parameters or a setting to their defaults",
		Long: "Removes the recorded values, so the release's own defaults apply again,\n" +
			"and re-creates the dependent services.\n\n" +
			"This is also how a value left behind by an older release is cleared:\n" +
			"`config list` reports those as stale.\n\n" +
			"Unsetting an installation setting returns it to its absent state.\n" +
			"Nothing here defaults to on, so that is the conservative state for every\n" +
			"setting but `release.require_signature`, whose unset is refused while\n" +
			"`update.auto_apply` is on.",
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: unnamed(app.completeValues(unsettable)),
		RunE: func(cmd *cobra.Command, args []string) error {
			var settings, parameters []string
			for _, name := range args {
				if ops.IsSettingName(name) {
					settings = append(settings, name)
					continue
				}
				parameters = append(parameters, name)
			}
			if len(settings) > 0 && len(parameters) > 0 {
				return domain.Usage(
					"parameters and installation settings are cleared separately")
			}
			if len(settings) > 0 {
				return app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
					return ops.SetSettings(ctx, app.Deps, ops.SetSettingsOptions{
						Options: app.operationOptions(),
						Unset:   settings,
					})
				})
			}
			return app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				return ops.ConfigSet(ctx, app.Deps, ops.ConfigSetOptions{
					Options: app.operationOptions(),
					Unset:   parameters,
				})
			})
		},
	}
}

// newConfigSettingsCommand lists the installation's own knobs.
//
// A separate subcommand rather than a section of `config list`, because the two
// answer different questions: `list` is "what does this release expose", and a
// vendor's parameters would bury two manager settings at the bottom of it. It is
// also where an operator looks after reading a refusal that names one.
func newConfigSettingsCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "settings",
		Short: "Show the installation settings and their values",
		Long: "Installation settings are the operator's arrangement with the manager,\n" +
			"as opposed to the parameters a release declares. They change nothing\n" +
			"that is running, except `installation.domains` and\n" +
			"`installation.profile`.\n\n" +
			"Set one with `morzer config set update.check=true`.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			report, err := ops.ListSettings(cmd.Context(), app.Deps)
			if err != nil {
				return err
			}
			return app.render(report)
		},
	}
}

// splitSettings separates installation settings from release parameters.
//
// An unknown dotted name goes to the settings side deliberately. It can never be
// a parameter -- parameter names carry no dots -- so reporting it as an
// undeclared parameter would send an operator to the manifest to look for
// something that was never going to be there.
func splitSettings(assignments map[string]string) (settings, parameters map[string]string) {
	settings, parameters = map[string]string{}, map[string]string{}
	for name, value := range assignments {
		if ops.IsSettingName(name) {
			settings[name] = value
			continue
		}
		parameters[name] = value
	}
	return settings, parameters
}
