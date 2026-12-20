package ops

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// newestFeed answers 1.3.0, and keeps the platform it was asked for.
type newestFeed struct {
	ports.ManagerFeed
	asked *string
}

func (f newestFeed) Newest(_ context.Context, goos, goarch string) (newest, installable ports.ManagerRelease, err error) {
	*f.asked = goos + "/" + goarch
	r := ports.ManagerRelease{Version: domain.MustParseVersion("1.3.0")}
	return r, r, nil
}

// An outdated manager is told to run the installer its platform has:
// install.ps1 on Windows, install.sh elsewhere, into the folder it runs from,
// to the newest release that platform has an archive for.
func TestTheUpgradeNamesThePlatformsInstaller(t *testing.T) {
	// The folder is read with this host's separators, so one path serves both.
	// PowerShell writes the apostrophe twice inside single quotes.
	dir := filepath.Join("opt", "o'brien")
	for _, c := range []struct{ platform, path, want string }{
		{"windows", filepath.Join(dir, "morzer.exe"),
			"install.ps1 -Version 1.3.0 -RequireSignature -Dir '" + filepath.Join("opt", "o''brien") + "'"},
		// install.ps1 writes morzer.exe alone, so a manager by another name
		// is moved by its own self-update, which keeps the name.
		{"windows", filepath.Join(dir, "morzer-dev.exe"),
			"& '" + filepath.Join("opt", "o''brien", "morzer-dev.exe") + "' self-update --to 1.3.0"},
		{"linux", filepath.Join(dir, "morzer"),
			"install.sh --version 1.3.0 --require-signature --dir " + domain.ShellQuote(dir)},
	} {
		var asked string
		d := &Deps{Platform: c.platform, ManagerFeed: newestFeed{asked: &asked}, ManagerVersion: domain.MustParseVersion("1.2.0"),
			ManagerPath: c.path}
		got, err := CheckManager(context.Background(), d)
		require.NoError(t, err)
		assert.Equal(t, c.want, got.Upgrade, c.path)
		assert.Equal(t, c.platform+"/"+runtime.GOARCH, asked, "the feed is asked for the platform the upgrade is for")
	}
}
