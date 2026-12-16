package cli

import (
	"context"
	"os"
	osexec "os/exec"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// A Windows host as RFC 0079's P1 builds it: no container engine of its own
// to settle, no container runtime (decision 15), no user layout, and a
// service supervisor that refuses every change until P4 builds it.

func engineRunner(runner exec.Runner, _ domain.Paths) (
	exec.Runner, func(context.Context) (ports.EngineCLI, error), func(context.Context, bool) error,
) {
	return runner, nil, nil
}

func ingestRelay(domain.Paths) compose.Option { return func(*compose.Runtime) {} }

var engineUser func() (uid, gid int, err error)

func diskEncryption(exec.Runner) func(context.Context) (bool, error) { return nil }

func runDirWriters(exec.Runner) func(context.Context, string) ([]string, error) { return nil }

func userTree() string { return "" }

func isUserTree(string) bool { return false }

func userPaths(product string) (domain.Paths, error) {
	return domain.Paths{}, domain.Internal(nil, "there is no user layout for %s on Windows", product)
}

func hostRuntimes(exec.Runner, func(exec.Line), []string, int, domain.Paths, ports.HealthWaiter) []ports.Runtime {
	return nil
}

func newSupervisor(exec.Runner, domain.Paths) ports.Supervisor { return unbuiltSupervisor{} }

func initrdNetwork(exec.Runner) func(context.Context) string { return nil }

func supervisedProducts(string, bool) []string { return nil }

// unbuiltSupervisor is the Windows service supervisor until P4: never
// available, and every change refused.
type unbuiltSupervisor struct{}

func errUnbuilt() error {
	return domain.Internal(nil, "Windows services are not managed yet (RFC 0079 P4)")
}

func (unbuiltSupervisor) Available(context.Context) bool { return false }
func (unbuiltSupervisor) InstallUnits(context.Context, []ports.Unit, ports.EnableScope) error {
	return errUnbuilt()
}
func (unbuiltSupervisor) RemoveUnits(context.Context, []string) error { return errUnbuilt() }
func (unbuiltSupervisor) Enable(context.Context, string) error        { return errUnbuilt() }
func (unbuiltSupervisor) Disable(context.Context, string) error       { return errUnbuilt() }
func (unbuiltSupervisor) Start(context.Context, string) error         { return errUnbuilt() }
func (unbuiltSupervisor) Stop(context.Context, string) error          { return errUnbuilt() }
func (unbuiltSupervisor) Status(context.Context, string) (ports.UnitState, error) {
	return ports.UnitState{}, errUnbuilt()
}
func (unbuiltSupervisor) ValidateSchedule(context.Context, string) error { return errUnbuilt() }
func (unbuiltSupervisor) SchedulePeriod(context.Context, string) (time.Duration, error) {
	return 0, errUnbuilt()
}
func (unbuiltSupervisor) Units(ports.UnitParams) ([]ports.Unit, error) { return nil, errUnbuilt() }
func (unbuiltSupervisor) ManagedUnitNames(string) []string             { return nil }
func (unbuiltSupervisor) InstalledUnits(context.Context, string) ([]string, error) {
	return nil, errUnbuilt()
}
func (unbuiltSupervisor) UnitsManagerPaths(context.Context, string) ([]string, error) {
	return nil, errUnbuilt()
}

// terminalKeys are the signals the console's keys raise.
var terminalKeys = []os.Signal{os.Interrupt}

// detach starts a command in a process group of its own, so Ctrl+C at the
// console reaches the console and not the command, and on a console of its
// own with no window: one attached to the console's would be ended with it
// when its window closes. Whatever it starts shares that hidden console, so
// no window opens for it either.
func detach(cmd *osexec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
}

// quietTerminal turns the console's echo off and returns what turns it back
// on: line input and Ctrl+C processing stay, as x/term.ReadPassword leaves
// them.
func quietTerminal(fd int) (restore func() error, err error) {
	h := windows.Handle(fd)
	var saved uint32
	if err := windows.GetConsoleMode(h, &saved); err != nil {
		return nil, domain.Internal(err, "cannot read the terminal state")
	}
	mode := saved&^windows.ENABLE_ECHO_INPUT | windows.ENABLE_PROCESSED_INPUT | windows.ENABLE_LINE_INPUT
	if err := windows.SetConsoleMode(h, mode); err != nil {
		return nil, domain.Internal(err, "cannot prepare the terminal")
	}
	return func() error { return windows.SetConsoleMode(h, saved) }, nil
}

// treeFree are the commands that never open the machine's tree, and run on
// Windows as anywhere (RFC 0079 row 31): of the release commands, only those
// that work on a bundle or a key the operator names. The others read or
// change the installed release store or its trust.
var treeFree = []string{
	"morzer version", "morzer help", "morzer completion", "morzer __complete",
	"morzer release new", "morzer release verify", "morzer release pack", "morzer release build",
	"morzer release sign", "morzer release archive", "morzer release push", "morzer release index",
	"morzer release key",
}

// refuseUnprotectedTree refuses a command that would open %ProgramData%\morzer.
// Nothing protects that tree on Windows until RFC 0079 P2, and decision 2
// forbids writing to it before it is protected.
func refuseUnprotectedTree(command string, paths domain.Paths) error {
	if !paths.SystemLayout() || command == "morzer" {
		return nil
	}
	for _, free := range treeFree {
		if command == free || strings.HasPrefix(command, free+" ") {
			return nil
		}
	}
	return domain.Preflight(nil, "%s would use %s, which morzer does not protect on Windows yet", command, paths.Root()).
		WithHint("this build installs nothing on Windows; pass --root to use a tree elsewhere")
}
