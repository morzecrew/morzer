//go:build linux || darwin

package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/supervisor/launchd"
	"github.com/morzecrew/morzer/internal/adapters/supervisor/systemd"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/test/fakes"
)

// A tree under --root gets no units: the supervisor says it is not available,
// and refuses to install any (#821). The machine's tree, and on Linux the
// user's, get theirs as before.
func TestOnlyATreeUnderRootGetsNoUnits(t *testing.T) {
	ctx := context.Background()
	runner := fakes.NewScripted()
	under := newSupervisor(runner, domain.PathsUnder(t.TempDir(), "demo"))
	assert.True(t, underRoot(under))
	assert.False(t, under.Available(ctx))
	err := under.InstallUnits(ctx, nil, ports.EnableAll)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "a tree under --root gets no ")
	assert.Empty(t, runner.Calls())

	assert.False(t, underRoot(newSupervisor(runner, domain.DefaultPaths("demo"))), "the machine's tree")
	if runtime.GOOS == "linux" {
		user := domain.UserPaths(t.TempDir(), t.TempDir(), "demo")
		assert.False(t, underRoot(newSupervisor(runner, user)), "the user's tree")
	}
}

// underRoot reads whether newSupervisor gave the adapter its UnderRoot option,
// which nothing but the adapter's own behaviour shows.
func underRoot(s ports.Supervisor) bool {
	return reflect.ValueOf(s).Elem().FieldByName("underRoot").Bool()
}

// A tree under --root claims none of the machine's units, so its removal
// leaves those an earlier version wrote for it, and names them: recognised by
// the installation file the boot unit names, so neither the machine's own
// installation's nor another tree's is named (#821).
func TestARemovalNamesTheUnitsAnEarlierVersionWroteForItsTree(t *testing.T) {
	tree := domain.PathsUnder("/srv/test", "demo")
	other, machine := t.TempDir(), t.TempDir()
	writeBootUnit(t, other, domain.PathsUnder("/srv/other", "demo"))
	writeBootUnit(t, machine, domain.DefaultPaths("demo"))
	assert.Empty(t, unitsWrittenForTree(other, tree), "another tree's")
	assert.Empty(t, unitsWrittenForTree(machine, tree), "the machine's installation's")
	assert.Empty(t, unitsWrittenForTree(machine, domain.DefaultPaths("demo")), "the machine's tree claims its own")
	if runtime.GOOS == "linux" {
		user := domain.UserPaths(t.TempDir(), t.TempDir(), "demo")
		mine := t.TempDir()
		writeBootUnit(t, mine, user)
		assert.Empty(t, unitsWrittenForTree(mine, user), "the user's tree claims its own")
	}

	dir := t.TempDir()
	writeBootUnit(t, dir, tree)
	unit := unitsWrittenForTree(dir, tree)
	require.NotEmpty(t, unit, "the unit an earlier version wrote for the tree")
	assert.Equal(t, dir, filepath.Dir(unit))

	for dryRun, title := range map[bool]string{false: "left in place", true: "would leave in place"} {
		var said bytes.Buffer
		app := &App{Stream: ui.Streams{Out: &bytes.Buffer{}, Err: &said}, Mode: ui.ModePlain, Deps: &ops.Deps{Paths: tree}}
		printUnitsLeftForTree(app, unit, dryRun)
		// Wrapped to the screen, and its title in capitals.
		squash := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), "")) }
		assert.Contains(t, squash(said.String()), squash(title))
		assert.Contains(t, squash(said.String()), squash(unit))
		assert.Contains(t, squash(said.String()), squash("`morzer init --repair --install-units`"))

		said.Reset()
		printUnitsLeftForTree(app, "", dryRun)
		assert.Empty(t, said.String(), "said with no unit left")
	}
}

// writeBootUnit writes the units an installation's manager renders for paths
// in dir, as this platform's supervisor names them.
func writeBootUnit(t *testing.T, dir string, paths domain.Paths) {
	t.Helper()
	p := ports.UnitParams{Product: paths.Product, ManagerPath: "/usr/local/bin/morzer", ConfigPath: paths.InstallationFile()}
	if runtime.GOOS == "darwin" {
		units, err := launchd.New(nil, paths, launchd.WithDaemonDir(dir)).Units(p)
		require.NoError(t, err)
		for _, u := range units {
			require.NoError(t, os.WriteFile(filepath.Join(dir, u.Name+".plist"), u.Contents, 0o644))
		}
		return
	}
	units, err := systemd.New(nil, systemd.WithUnitDir(dir)).Units(p)
	require.NoError(t, err)
	for _, u := range units {
		require.NoError(t, os.WriteFile(filepath.Join(dir, u.Name), u.Contents, 0o644))
	}
}
