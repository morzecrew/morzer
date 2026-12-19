//go:build !windows

package runner

import (
	"fmt"
	"io"
)

// Main refuses: the runner runs a Windows service's program.
func Main(_ []string, stderr io.Writer) int {
	_, _ = fmt.Fprintf(stderr, "morzer %s runs a Windows service's program, and only on Windows\n", Command)
	return 2
}
