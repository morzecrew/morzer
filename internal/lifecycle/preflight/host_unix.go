//go:build unix

package preflight

import (
	"context"
	"syscall"

	"github.com/morzecrew/morzer/internal/domain"
)

// The bind errors the port check tells apart.
var (
	errAddrInUse  error = syscall.EADDRINUSE
	errAddrAbsent error = syscall.EADDRNOTAVAIL
)

// listening is false: a bind with SO_REUSEADDR already fails beside a
// listener on the wildcard or on both stacks.
func listening(context.Context, domain.PortRequirement) bool { return false }

// setProbeOption sets SO_REUSEADDR on a socket about to be bound.
func setProbeOption(fd uintptr) error {
	return syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
}
