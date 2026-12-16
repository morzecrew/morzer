package compose

import (
	"os"
	osexec "os/exec"
	"syscall"
)

// Compose is never driven on Windows (RFC 0079 decision 15): these keep the
// package building there, and act on the leader alone.

func setGroup(*osexec.Cmd) {}

func signalGroup(pid int, _ syscall.Signal) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}

func groupGone(int) bool { return true }
