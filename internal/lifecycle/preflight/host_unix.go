//go:build unix

package preflight

import "syscall"

// setProbeOption sets SO_REUSEADDR on a socket about to be bound.
func setProbeOption(fd uintptr) error {
	return syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
}
