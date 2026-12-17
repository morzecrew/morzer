//go:build unix

package minisign

import (
	"os"
	"syscall"
)

// openKeyFile opens a key file without following a link, and without
// blocking, so a link or a FIFO is refused rather than followed or waited on.
func openKeyFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}
