//go:build unix

package theme

import (
	"os"

	"golang.org/x/sys/unix"
)

// foreground reports whether this process is in the foreground process group
// of the terminal on f. Not a terminal, or not ours, is not foreground.
func foreground(f *os.File) bool {
	pgrp, err := unix.IoctlGetInt(int(f.Fd()), unix.TIOCGPGRP)
	return err == nil && pgrp == unix.Getpgrp()
}
