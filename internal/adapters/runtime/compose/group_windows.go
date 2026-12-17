package compose

import (
	"os"
	osexec "os/exec"
	"syscall"

	"github.com/morzecrew/morzer/internal/domain"
)

// Compose is never driven on Windows (RFC 0079 decision 15). A stream is
// refused before it starts: nothing here could end what Compose starts under
// it, and the rest keep the package building.

func setGroup(*osexec.Cmd) error {
	return domain.Internal(nil, "Compose is not driven on Windows (RFC 0079 decision 15)")
}

func signalGroup(pid int, _ syscall.Signal) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}

func groupGone(int) bool { return true }
