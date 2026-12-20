package launchd

import "github.com/morzecrew/morzer/internal/adapters/launchctl"

// WithRoot says whether the manager is root, which a test is not.
var WithRoot = withRoot

// WithClock sets the catch-up's clock and how it waits.
var WithClock = withClock

// WithLaunchctl points the adapter at another launchctl, so Available can be
// asked where there is no /bin/launchctl.
func WithLaunchctl(path string) Option {
	return func(s *Supervisor) { s.ctl = launchctl.New(s.runner, path) }
}
