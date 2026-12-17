//go:build unix

package preflight

import (
	"context"
	"syscall"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
)

// The bind errors the port check tells apart.
var (
	errAddrInUse  error = syscall.EADDRINUSE
	errAddrAbsent error = syscall.EADDRNOTAVAIL
)

// hostAnswer is system.os's own answer for a host whose kind the release's OS
// list does not name: none on Linux or a Mac, which read their answer from the
// list.
func hostAnswer() (events.CheckResult, bool) { return events.CheckResult{}, false }

// listening is false: a bind with SO_REUSEADDR already fails beside a
// listener on the wildcard or on both stacks.
func listening(context.Context, domain.PortRequirement) bool { return false }

// setProbeOption sets SO_REUSEADDR on a socket about to be bound.
func setProbeOption(fd uintptr) error {
	return syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
}
