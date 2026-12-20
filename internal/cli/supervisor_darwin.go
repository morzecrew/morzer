package cli

import (
	"context"

	"github.com/morzecrew/morzer/internal/adapters/supervisor/launchd"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// newSupervisor writes a Mac's LaunchDaemons, which log under the
// installation's VarDir (RFC 0055 §5.6). A tree under --root gets none (#821).
func newSupervisor(runner exec.Runner, paths domain.Paths) ports.Supervisor {
	if !paths.SystemLayout() {
		return launchd.New(runner, paths, launchd.UnderRoot())
	}
	return launchd.New(runner, paths)
}

// initrdNetwork is nil on a Mac, which runs no boot step (RFC 0075
// decision 27).
func initrdNetwork(exec.Runner) func(context.Context) string { return nil }

// supervisedProducts names the products whose boot job the manager wrote, for a
// completion that cannot read the installations themselves.
func supervisedProducts(root string, _ bool) []string {
	return launchd.BootJobProducts(launchd.DaemonDir, root)
}
