//go:build unix

package preflight

import "syscall"

// setReuseAddr sets SO_REUSEADDR on a socket about to be bound.
func setReuseAddr(fd uintptr) error {
	return syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
}
