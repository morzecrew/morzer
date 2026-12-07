// Package launchd is the launchd runtime: a release's services run as native
// programs under macOS's own service manager, with no container (RFC 0074).
//
// As P2 builds it, it reads a release's service files, for the release
// commands, and names the platform it runs on. Every other method is P3's,
// which writes the plists and drives `launchctl`, and returns
// domain.ErrUnsupported until then. No host registers it yet, so `init
// --runtime launchd` is refused before any of them could be reached
// (logs/rfc-0074.md, what P2 registers).
package launchd

import (
	"context"
	"io"
	"time"

	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Name is the runtime's name, as a manifest declares it under `runtimes`.
const Name = "launchd"

// rules is what launchd makes of a service file: a service runs as the user it
// names, and an `env` secret cannot reach it, since a plist is readable by
// every local user (decision 15).
var rules = nativeplan.Rules{
	RequireUser: true,
	EnvSecrets:  false,
	Floor:       domain.NativeRuntimesMinManagerVersion,
}

var (
	_ ports.Runtime       = (*Runtime)(nil)
	_ ports.BundleReader  = (*Runtime)(nil)
	_ ports.PlatformNamer = (*Runtime)(nil)
)

// Runtime is the launchd adapter.
type Runtime struct{}

// New returns the launchd adapter.
func New() *Runtime { return &Runtime{} }

func (r *Runtime) Name() string { return Name }

// Platforms is macOS alone.
func (r *Runtime) Platforms() []domain.Platform { return []domain.Platform{domain.PlatformDarwin} }

// ReadBundle reads the service files as a deployment would, for `release
// verify`. The product is not needed: a service file names its services as
// keys.
func (r *Runtime) ReadBundle(_, root string, files []string) (ports.BundleFiles, error) {
	return nativeplan.ReadBundle(root, files, rules)
}

func unsupported() error {
	return domain.RuntimeError(domain.ErrUnsupported,
		"this manager reads launchd service files but cannot run them yet")
}

func (r *Runtime) Validate(context.Context, ports.RuntimeConfig) (ports.Rendered, error) {
	return ports.Rendered{}, unsupported()
}

func (r *Runtime) Pull(context.Context, ports.RuntimeConfig, []string) error { return unsupported() }

func (r *Runtime) Up(context.Context, ports.RuntimeConfig, ports.UpOptions) error {
	return unsupported()
}

func (r *Runtime) Down(context.Context, ports.RuntimeConfig, ports.DownOptions) error {
	return unsupported()
}

func (r *Runtime) Restart(context.Context, ports.RuntimeConfig, []string) error { return unsupported() }

func (r *Runtime) Stop(context.Context, ports.RuntimeConfig, []string, time.Duration) error {
	return unsupported()
}

func (r *Runtime) Start(context.Context, ports.RuntimeConfig, []string) error { return unsupported() }

func (r *Runtime) RunOneShot(context.Context, ports.RuntimeConfig, string, ports.RunOptions) (ports.ExitResult, error) {
	return ports.ExitResult{}, unsupported()
}

func (r *Runtime) Exec(context.Context, ports.RuntimeConfig, string, []string) (ports.ExitResult, error) {
	return ports.ExitResult{}, unsupported()
}

func (r *Runtime) ExecInteractive(context.Context, ports.RuntimeConfig, string, []string, ports.ExecIO) (int, error) {
	return 0, unsupported()
}

func (r *Runtime) Status(context.Context, ports.RuntimeConfig) ([]ports.ServiceState, error) {
	return nil, unsupported()
}

func (r *Runtime) Logs(context.Context, ports.RuntimeConfig, ports.LogOptions) (io.ReadCloser, error) {
	return nil, unsupported()
}

func (r *Runtime) Stats(context.Context, ports.RuntimeConfig) ([]ports.ServiceStats, error) {
	return nil, unsupported()
}
