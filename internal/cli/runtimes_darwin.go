package cli

import (
	launchdruntime "github.com/morzecrew/morzer/internal/adapters/runtime/launchd"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// hostRuntimes is runtimes_linux.go's counterpart: a Mac runs launchd beside
// the incumbent, Quadlet needing systemd. The manager runs as root on a Mac
// (RFC 0055 decision 13), so launchd is offered whatever the euid, and a
// launchctl call made without root says so.
func hostRuntimes(runner exec.Runner, _ func(exec.Line), redact []string, _ int,
	paths domain.Paths, health ports.HealthWaiter) []ports.Runtime {
	return []ports.Runtime{launchdruntime.New(
		launchdruntime.WithHost(runner, paths, health),
		launchdruntime.WithRedaction(redact),
	)}
}
