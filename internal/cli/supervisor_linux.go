package cli

import (
	"context"
	"path/filepath"

	"github.com/morzecrew/morzer/internal/adapters/supervisor/systemd"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// newSupervisor is supervisor_darwin.go's counterpart: systemd's units, the
// user's own for a user installation (RFC 0023 row 26). Those carry the data
// home this command resolved, so they resolve the same tree
// (.telltale/logs/quadlet-adapter.md, U6). A tree under --root gets none
// (#821).
func newSupervisor(runner exec.Runner, paths domain.Paths) ports.Supervisor {
	switch {
	case paths.SystemLayout():
		return systemd.New(runner)
	case !paths.UserLayout():
		return systemd.New(runner, systemd.UnderRoot())
	}
	return systemd.New(runner, systemd.WithUserScope(userUnitDir(),
		"XDG_DATA_HOME="+filepath.Dir(paths.Root())))
}

// initrdNetwork is supervisor_darwin.go's counterpart: doctor asks whether
// the initrd brings up the network before a before-network step (RFC 0075 §9).
func initrdNetwork(runner exec.Runner) func(context.Context) string {
	return systemd.InitrdNetwork(runner, systemd.CmdlinePath)
}

// supervisedProducts names the products whose service unit the manager wrote,
// for a completion that cannot read the installations themselves: the user's
// own units for the user's tree.
func supervisedProducts(root string, user bool) []string {
	if user {
		return unitProducts(userUnitDir(), root)
	}
	return unitProducts(systemd.UnitDir, root)
}

// machineUnitDir is where the machine's units are, and where an earlier
// version wrote a tree under --root's.
const machineUnitDir = systemd.UnitDir

// unitsWrittenForTree is the service unit in dir an earlier version wrote for
// a tree under --root, which the tree claims no longer (#821), or "" where
// there is none, or the tree is the machine's or the user's: recognised by the
// installation file it names, as the completion recognises it.
func unitsWrittenForTree(dir string, paths domain.Paths) string {
	unit := filepath.Join(dir, paths.Product+".service")
	if paths.SystemLayout() || paths.UserLayout() || !startsTheManager(unit, paths) {
		return ""
	}
	return unit
}
