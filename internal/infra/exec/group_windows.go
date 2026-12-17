package exec

import (
	osexec "os/exec"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// group is the tree a child runs in: a Job Object that ends every process in
// it when it is closed (RFC 0079 decision 10). The child starts suspended and
// is resumed only once it is in the job, so nothing it starts escapes.
//
// mu guards job: the escalation can fire as Run releases the job, and a
// closed handle's value is handed to the next one opened, so a kill after
// release would end somebody else's job.
type group struct {
	c   *osexec.Cmd
	mu  sync.Mutex
	job windows.Handle
}

func newGroup(c *osexec.Cmd) (*group, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil { //nolint:gosec // the job's limit structure
		_ = windows.CloseHandle(job)
		return nil, err
	}
	// A process group of its own, which CTRL_BREAK is sent to, and
	// suspended until it is in the job.
	c.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_SUSPENDED,
	}
	return &group{c: c, job: job}, nil
}

var procNtResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// attach puts the started child in the job, then lets it run.
func (g *group) attach() error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME,
		false, uint32(g.c.Process.Pid)) //nolint:gosec // a started child's pid
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if err := windows.AssignProcessToJobObject(g.job, h); err != nil {
		return err
	}
	if status, _, _ := procNtResumeProcess.Call(uintptr(h)); status != 0 {
		return windows.NTStatus(status) //nolint:gosec // an NTSTATUS is 32 bits
	}
	return nil
}

// release closes the job, which ends whatever the child left running.
func (g *group) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job != 0 {
		_ = windows.CloseHandle(g.job)
		g.job = 0
	}
}

// stop sends CTRL_BREAK to the child's process group, which a console
// program can handle to end cleanly. A child with no console to send it
// through is ended outright.
func (g *group) stop() error {
	if g.c.Process == nil {
		return nil
	}
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(g.c.Process.Pid)); err != nil { //nolint:gosec // a started child's pid
		g.kill()
	}
	return nil
}

// kill ends every process in the job.
func (g *group) kill() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job != 0 {
		_ = windows.TerminateJobObject(g.job, 1)
	}
}

// envName is an environment variable's name as Windows compares it: PATH and
// Path are one variable.
func envName(name string) string { return strings.ToUpper(name) }
