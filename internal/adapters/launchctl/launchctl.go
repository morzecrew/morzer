// Package launchctl runs launchctl in the system domain, for the two
// adapters that drive launchd: the supervisor of morzer's own jobs and the
// runtime of a release's services (RFC 0074, .telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, U9). Each
// reads launchctl the same way, so a quirk of its output is handled once.
package launchctl

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
)

// Path is where macOS keeps launchctl.
const Path = "/bin/launchctl"

// Client runs one launchctl binary through a runner.
type Client struct {
	runner exec.Runner
	path   string
}

// New is a client of the launchctl at path.
func New(runner exec.Runner, path string) Client { return Client{runner: runner, path: path} }

// Path is the binary the client runs.
func (c Client) Path() string { return c.path }

// Run runs launchctl with args. A failure names the subcommand and the first
// line launchctl wrote, and wraps the *exec.ExitError, whose code a caller can
// read: launchd answers several states with an exit code alone.
func (c Client) Run(ctx context.Context, args ...string) error {
	_, err := c.runner.Run(ctx, exec.Command{
		Argv:          append([]string{c.path}, args...),
		Timeout:       2 * time.Minute,
		CaptureOutput: true,
	})
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return domain.Internal(err, "launchctl %s failed: %s",
				strings.Join(args, " "), firstLine(exitErr.Stderr)).
				WithHint("this usually means the manager is not running as root")
		}
		return domain.Internal(err, "cannot run launchctl %s", strings.Join(args, " "))
	}
	return nil
}

// ExitCode is the code launchctl exited with under err, or -1 when err is not
// an exit.
func ExitCode(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode
	}
	return -1
}

// Bootstrap loads the plist at path into the system domain.
func (c Client) Bootstrap(ctx context.Context, path string) error {
	return c.Run(ctx, "bootstrap", "system", path)
}

// Bootout takes label out of the system domain. It returns at once; the
// process may outlive it until it exits (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, the third spike).
func (c Client) Bootout(ctx context.Context, label string) error {
	return c.Run(ctx, "bootout", "system/"+label)
}

// Enable lets launchd load label again.
func (c Client) Enable(ctx context.Context, label string) error {
	return c.Run(ctx, "enable", "system/"+label)
}

// Disable keeps launchd from loading label, across a reboot too.
func (c Client) Disable(ctx context.Context, label string) error {
	return c.Run(ctx, "disable", "system/"+label)
}

// Kickstart starts label; with kill, it restarts one already running.
func (c Client) Kickstart(ctx context.Context, label string, kill bool) error {
	if kill {
		return c.Run(ctx, "kickstart", "-k", "system/"+label)
	}
	return c.Run(ctx, "kickstart", "system/"+label)
}

// Print reads `launchctl print system/<label>`'s own properties, the lines one
// tab in; those deeper describe the job's endpoints and the like. A job
// launchd does not have exits non-zero, which is an answer, not a failure.
func (c Client) Print(ctx context.Context, label string) (map[string]string, bool, error) {
	res, err := c.runner.Run(ctx, exec.Command{
		Argv:          []string{c.path, "print", "system/" + label},
		Timeout:       30 * time.Second,
		CaptureOutput: true,
	})
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil, false, nil
		}
		return nil, false, domain.Internal(err, "cannot ask launchd about %s", label)
	}
	props := map[string]string{}
	for line := range strings.Lines(res.Stdout) {
		rest, ok := strings.CutPrefix(line, "\t")
		if !ok || strings.HasPrefix(rest, "\t") {
			continue
		}
		if k, v, ok := strings.Cut(strings.TrimSpace(rest), " = "); ok {
			if _, seen := props[k]; !seen {
				props[k] = v
			}
		}
	}
	return props, true, nil
}

// Labels is every job the system domain has, by `launchctl list`'s last
// column.
func (c Client) Labels(ctx context.Context) ([]string, error) {
	res, err := c.runner.Run(ctx, exec.Command{
		Argv:          []string{c.path, "list"},
		Timeout:       30 * time.Second,
		CaptureOutput: true,
	})
	if err != nil {
		return nil, domain.Internal(err, "cannot ask launchd which jobs it has")
	}
	var out []string
	for line := range strings.Lines(res.Stdout) {
		if f := strings.Fields(line); len(f) == 3 && f[2] != "Label" {
			out = append(out, f[2])
		}
	}
	return out, nil
}

// Disabled is the system domain's jobs switched off, which stay off across
// boots until enabled. Older releases print `=> true` for a disabled one,
// newer `=> disabled`.
func (c Client) Disabled(ctx context.Context) (map[string]bool, error) {
	res, err := c.runner.Run(ctx, exec.Command{
		Argv:          []string{c.path, "print-disabled", "system"},
		Timeout:       30 * time.Second,
		CaptureOutput: true,
	})
	if err != nil {
		return nil, domain.Internal(err, "cannot ask launchd which jobs are disabled")
	}
	out := map[string]bool{}
	for line := range strings.Lines(res.Stdout) {
		name, state, ok := strings.Cut(strings.TrimSpace(line), "=>")
		if !ok {
			continue
		}
		state = strings.TrimSpace(state)
		out[strings.Trim(strings.TrimSpace(name), `"`)] = state == "disabled" || state == "true"
	}
	return out, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}
