package cli

import (
	"context"
	"errors"

	"github.com/spf13/cobra"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// `morzer sync` — RFC 0057 P3, the machine's side of desired state.

func newSyncCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Follow the desired state an authority publishes",
		Long: "An authority publishes documents for this installation to a target this\n" +
			"machine reads: each one signed with the authority's key and encrypted to\n" +
			"this machine. Each cycle fetches the newest, verifies its signature\n" +
			"before reading it, and applies it as one `config apply`, within the\n" +
			"names the release lets be managed from elsewhere. Nothing listens here:\n" +
			"the machine pulls, on a timer, while sync.enabled is on.\n\n" +
			"Configured with the sync.* settings, and only locally: a document can\n" +
			"never change who this machine follows.\n\n" +
			"Docs: https://morzecrew.github.io/morzer/latest/operating/managing-from-elsewhere/",
	}
	cmd.AddCommand(newSyncNowCommand(app), newSyncStatusCommand(app))
	return cmd
}

func newSyncNowCommand(app *App) *cobra.Command {
	var unattended bool
	cmd := &cobra.Command{
		Use:   "now",
		Short: "Run one sync cycle",
		Long: "Fetches the newest document, verifies and decrypts it, and applies it\n" +
			"as one operation. A document that is not the authority's, is older than\n" +
			"the one applied, has expired, or names what the release does not let\n" +
			"be managed changes nothing, and is reported. A refused document is not\n" +
			"tried again; a newer one is.\n\n" +
			"Exits non-zero when a document's operation failed and was undone.\n" +
			"`--unattended` is the timer's tick: when another operation holds the\n" +
			"lock it exits 0, and the next tick tries again.",
		Example: "  morzer sync now\n" +
			"  morzer sync now --dry-run",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// For the `last_at` of the row a cycle publishes, as `fleet
			// publish` attaches it.
			_ = app.attachBackupEngine(cmd.Context())
			return app.runOperation(cmd.Context(), func(ctx context.Context) (ops.Result, error) {
				report, err := ops.SyncNow(ctx, app.Deps, ops.SyncOptions{
					Options: app.operationOptions(), Tick: unattended,
				})
				if unattended && errors.Is(err, domain.ErrLocked) {
					// As the update tick: a queued tick would start at
					// an unpredictable time, and the next one is soon.
					report.Skipped = "another operation holds the lock"
					err = nil
				}
				return syncNowResult(report, err)
			})
		},
	}
	cmd.Flags().BoolVar(&unattended, "unattended", false,
		"one scheduled tick: exit 0 when another operation holds the lock")
	return cmd
}

// syncNowResult is a cycle's report as the operation's result: the report as
// its data, and the facts run the document's change was followed by beside
// it, for the envelope.
func syncNowResult(report ops.SyncReport, err error) (ops.Result, error) {
	if err != nil && report.Result == "" {
		return ops.Result{}, err
	}
	return ops.Result{Summary: report.Summary(), Data: report, Facts: report.Facts}, err
}

func newSyncStatusCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show what sync last applied, refused and fetched",
		Long: "Prints the authority this installation follows, the last document\n" +
			"applied and the last refused, with the step and the reason, and what the\n" +
			"last cycle found. The reason's full text is printed here and kept on\n" +
			"this machine: the fleet row carries the step and class only, since the\n" +
			"text can quote the value refused.",
		Example: "  morzer sync status\n" +
			"  morzer sync status --json | jq '.data.refused'",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			report, err := ops.SyncStatus(cmd.Context(), app.Deps)
			if err != nil {
				return err
			}
			return app.render(report)
		},
	}
}
