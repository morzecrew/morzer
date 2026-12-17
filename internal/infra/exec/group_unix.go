//go:build unix

package exec

import (
	osexec "os/exec"
	"syscall"
)

// group is the tree a child runs in: a process group whose id is the
// child's pid, so the whole tree can be signalled at once.
type group struct{ c *osexec.Cmd }

func newGroup(c *osexec.Cmd) (*group, error) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return &group{c: c}, nil
}

func (g *group) attach() error { return nil }

func (g *group) release() {}

// stop asks the group to end: SIGTERM, to the leader alone when the group is
// already gone, so the signal is never silently a no-op.
func (g *group) stop() error { return g.signal(syscall.SIGTERM) }

// kill ends the group.
func (g *group) kill() { _ = g.signal(syscall.SIGKILL) }

func (g *group) signal(sig syscall.Signal) error {
	if g.c.Process == nil {
		return nil
	}
	// The negative pid is the kernel's convention for "this process group".
	if err := syscall.Kill(-g.c.Process.Pid, sig); err != nil {
		return g.c.Process.Signal(sig)
	}
	return nil
}

// envName is an environment variable's name as Unix compares it: exactly.
func envName(name string) string { return name }
