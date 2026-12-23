package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// A console opened with --config shows that installation and no other, whether
// or not the machine's listing finds it (RFC 0073 §5.1).
func TestAConfigScopeIsNeverWidenedToTheMachine(t *testing.T) {
	machine := []ops.InstallationEntry{{Product: "demo", Path: "/etc/demo"}, {Product: "wiki", Path: "/etc/wiki"}}

	assert.Equal(t, []ops.InstallationEntry{{Product: "wiki", Path: "/etc/wiki"}},
		onlyScope(machine, "wiki", "/srv/wiki/etc"))
	assert.Equal(t, []ops.InstallationEntry{{Product: "edge", Path: "/srv/edge/etc"}},
		onlyScope(machine, "edge", "/srv/edge/etc"), "found nowhere, it is still the one shown")
}

// The machine's listing only marks the row --config named; a listing that
// fails leaves the row, unmarked, rather than nothing to open.
func TestAConfigScopeKeepsItsRowWhenTheMachineCannotBeListed(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "etc"), nil, 0o600))
	paths := domain.PathsUnder(root, "wiki")
	c := &consoleScopes{only: "wiki", machine: &ops.Deps{
		Paths:    paths,
		StateFor: func(p domain.Paths) ports.StateStore { return state.New(p) },
	}}

	got, err := c.reads().Inventory(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []ops.InstallationEntry{{Product: "wiki", Path: paths.EtcDir}}, got)
}

// Bubble Tea returns without waiting for the reads still out, and the command
// then reads a.Deps on its way out. Once the console is closed no read swaps
// it: one building waits for close, and a later one is refused. Run under
// -race, a swap after close is a reported race as well as a failed assertion.
func TestNoReadSwapsTheDependenciesOnceTheConsoleIsClosed(t *testing.T) {
	app := &App{Deps: &ops.Deps{}}
	app.Flags.root, app.Flags.product = t.TempDir(), "demo"
	logger, redactor := logging.New(logging.Options{})
	require.NoError(t, app.wire(t.Context(), events.NewBus(), redactor, logger))
	c := newConsoleScopes(app)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 20 {
			_, _ = c.scope(t.Context(), "demo", true)
		}
	}()
	c.close()
	deps := app.Deps
	<-done
	assert.Same(t, deps, app.Deps)

	_, err := c.scope(t.Context(), "demo", true)
	assert.ErrorIs(t, err, context.Canceled)
	_, err = c.backupEngine(t.Context(), &consoleScope{deps: deps})
	assert.ErrorIs(t, err, context.Canceled)
}

// Spec 0085 row 23: the header says a release as v and its number, since the
// brand already names morzer; a dev build as it is.
func TestTheConsoleHostSaysAReleaseAsVAndItsNumber(t *testing.T) {
	host := consoleHost("0.26.0")
	assert.Equal(t, "v0.26.0", host[len(host)-1])
	host = consoleHost("dev")
	assert.Equal(t, "dev", host[len(host)-1])
}

// A summary that finds another installation under the name wires it again, as a
// status does: what is read next, as its logs, is read from the one there now.
func TestASummaryOfAReplacedInstallationWiresItAgain(t *testing.T) {
	app := &App{Deps: &ops.Deps{}}
	app.Flags.root, app.Flags.product = t.TempDir(), "demo"
	logger, redactor := logging.New(logging.Options{})
	require.NoError(t, app.wire(t.Context(), events.NewBus(), redactor, logger))
	store := state.New(domain.PathsUnder(app.Flags.root, "demo"))
	initialised := func(id string) {
		require.NoError(t, store.SaveInstallation(t.Context(), domain.Installation{Product: "demo", ID: id}))
	}
	c := newConsoleScopes(app)
	summarised := func() *consoleScope {
		s, err := c.reads().Summary(t.Context(), "demo")
		require.NoError(t, err)
		got, err := c.scope(t.Context(), "demo", false)
		require.NoError(t, err)
		assert.Equal(t, s.InstallationID, got.id)
		return got
	}

	initialised("inst_1")
	first := summarised()
	assert.Same(t, first, summarised(), "the same installation is wired once")
	initialised("inst_2")
	assert.NotSame(t, first.deps, summarised().deps)
}
