//go:build unix

package compose

import (
	"errors"
	osexec "os/exec"
	"syscall"
)

// setGroup puts the child in a process group whose id is its pid.
func setGroup(cmd *osexec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

// signalGroup signals the process group pgid leads.
func signalGroup(pgid int, sig syscall.Signal) error { return syscall.Kill(-pgid, sig) }

// groupGone reports whether no member of the group is left. Only ESRCH proves
// it; any other answer, EPERM above all, means the group exists.
func groupGone(pgid int) bool { return errors.Is(syscall.Kill(-pgid, 0), syscall.ESRCH) }
