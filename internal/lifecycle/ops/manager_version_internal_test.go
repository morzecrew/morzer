package ops

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

type newestFeed struct{ ports.ManagerFeed }

func (newestFeed) Newest(context.Context) (ports.ManagerRelease, error) {
	return ports.ManagerRelease{Version: domain.MustParseVersion("1.3.0")}, nil
}

// An outdated manager is told to run the installer its platform has:
// install.ps1 on Windows, install.sh elsewhere, into the folder it runs from.
func TestTheUpgradeNamesThePlatformsInstaller(t *testing.T) {
	// The folder is read with this host's separators, so one path serves both.
	// PowerShell writes the apostrophe twice inside single quotes.
	path := filepath.Join("opt", "o'brien", "morzer")
	for platform, want := range map[string]string{
		"windows": "install.ps1 -Version 1.3.0 -RequireSignature -Dir '" + filepath.Join("opt", "o''brien") + "'",
		"linux":   "install.sh --version 1.3.0 --require-signature --dir " + domain.ShellQuote(filepath.Dir(path)),
	} {
		d := &Deps{Platform: platform, ManagerFeed: newestFeed{}, ManagerVersion: domain.MustParseVersion("1.2.0"),
			ManagerPath: path}
		got, err := CheckManager(context.Background(), d)
		require.NoError(t, err)
		assert.Equal(t, want, got.Upgrade, platform)
	}
}
