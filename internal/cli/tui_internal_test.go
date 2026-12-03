package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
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
