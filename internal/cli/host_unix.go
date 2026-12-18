//go:build unix

package cli

import (
	"os"
	osexec "os/exec"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/morzecrew/morzer/internal/domain"
)

// terminalKeys are the signals the terminal's keys raise.
var terminalKeys = []os.Signal{syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTSTP}

// detach starts a command in a process group of its own, so the terminal's
// keys reach the console and not the command.
func detach(cmd *osexec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// quietTerminal turns the terminal's echo off and returns what turns it back
// on. The mode is the one x/term.ReadPassword sets: no echo, canonical line
// assembly in the kernel, signals still delivered -- a Ctrl-C at the prompt
// raises the SIGINT that cancels the prompt's context.
func quietTerminal(fd int) (restore func() error, err error) {
	saved, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		return nil, domain.Internal(err, "cannot read the terminal state")
	}
	noEcho := *saved
	noEcho.Lflag &^= unix.ECHO
	noEcho.Lflag |= unix.ICANON | unix.ISIG
	noEcho.Iflag |= unix.ICRNL
	if err := unix.IoctlSetTermios(fd, setTermios, &noEcho); err != nil {
		return nil, domain.Internal(err, "cannot prepare the terminal")
	}
	return func() error { return unix.IoctlSetTermios(fd, setTermios, saved) }, nil
}

// guardMachineTree refuses nothing: the system layout's directories are
// protected by their modes as they are made, and a command that needs root
// says so where it writes.
func guardMachineTree(string, domain.Paths) error { return nil }

// removeOldManager does nothing: a self-update on Linux or a Mac replaces the
// binary with one rename and leaves nothing aside.
func removeOldManager() {}

// consoleUID is the console's effective uid.
func consoleUID() int { return os.Geteuid() }
