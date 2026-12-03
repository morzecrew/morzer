package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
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
