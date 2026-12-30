package cli

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ui/views"
)

func newReleaseKeyCommand(app *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "key",
		Short: "Make the post-quantum key your bundles are signed with",
		Long: "Your bundles carry ML-DSA signatures beside minisign's, made by\n" +
			"`release sign` and `release index`. The minisign key is still the\n" +
			"minisign CLI's to make, with `minisign -G`, or `minisign -G -E` with\n" +
			"minisign 2.",
	}
	cmd.AddCommand(newReleaseKeyGenerateCommand(app))
	return cmd
}

func newReleaseKeyGenerateCommand(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "generate <path>",
		Short: "Write a new ML-DSA-65 signing key; show its public key",
		Long: "Writes a new ML-DSA-65 key to <path>, readable only by you, and prints\n" +
			"its public key, the line your users give `release trust add` and you\n" +
			"give `release verify --signing-key`. A path that exists is refused: a\n" +
			"key replaced is every signature it made broken. Keep the file where\n" +
			"your release pipeline signs, and nowhere else.",
		Example: "  morzer release key generate ./release.mldsa65.key",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := args[0]
			if app.Flags.dryRun {
				// A key cannot be shown without being made, and --dry-run
				// makes nothing.
				return domain.Usage("release key generate has nothing to plan, and --dry-run writes no key").
					WithHint("run it without --dry-run")
			}
			if _, err := os.Lstat(path); err == nil {
				return domain.Usage("%s already exists", path).
					WithHint("refusing to overwrite an existing key")
			}
			pub, err := mldsa.New(path, domain.SuiteMLDSA65).Mint(cmd.Context())
			if err != nil {
				return err
			}
			return app.render(views.KeyPair{PublicKey: pub.String(), Path: path, Suite: string(pub.Suite)})
		},
	}
}
