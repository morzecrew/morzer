//go:build windows

package runner

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/ui"
)

// Neither is in golang.org/x/sys/windows.
var (
	allocConsole    = windows.NewLazySystemDLL("kernel32.dll").NewProc("AllocConsole")
	ntResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")
)

// Main runs, under SCM, the service whose definition args names, and returns
// the process's exit code. What SCM is told of the service is reported through
// the service protocol, not the exit code.
func Main(args []string, stderr io.Writer) int {
	if len(args) != 1 {
		_, _ = fmt.Fprintf(stderr, "usage: morzer %s DEFINITION\n", Command)
		return 2
	}
	if ok, err := svc.IsWindowsService(); err != nil || !ok {
		_, _ = fmt.Fprintf(stderr, "morzer %s runs a service's program when the Service Control Manager starts it, and only then\n", Command)
		return 2
	}
	if err := svc.Run("morzer", &service{path: args[0]}); err != nil {
		return 1
	}
	return 0
}

// service is the handler SCM drives.
type service struct{ path string }

// Execute starts the program, then waits for it to end or for SCM to ask it
// to. A failure before the program runs ends the service with a Windows error
// code, which SCM records, written to the service's log when it is open.
func (s *service) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	d, err := load(s.path)
	if err != nil {
		return failed(nil, err)
	}
	log, err := logging.OpenRotated(d.Log)
	if err != nil {
		return failed(nil, err)
	}
	defer func() { _ = log.Close() }()
	out := ui.StampLines(lossy{log}, time.Now)
	stdout, stderr, closeStreams, err := streams(d, out)
	if err != nil {
		return failed(out, err)
	}
	defer closeStreams()
	p, err := start(d, stdout, stderr)
	if err != nil {
		return failed(out, err)
	}
	// Whatever the program left running goes with the job's last handle.
	defer func() { _ = windows.CloseHandle(p.job) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown | svc.AcceptPreShutdown}
	for {
		select {
		case <-p.done:
			// A stop SCM sent as the program ended is still a stop.
			if stopping(req, status) {
				_, _ = fmt.Fprintln(out, "morzer: the program ended as it was asked to stop")
				return Report(true, d.Stdout != "", d.Restart, 0)
			}
			code := p.cmd.ProcessState.ExitCode()
			_, _ = fmt.Fprintf(out, "morzer: the program exited by itself, with code %d\n", code)
			return Report(false, d.Stdout != "", d.Restart, code)
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown, svc.PreShutdown:
				p.stop(d.StopTimeout, status, out)
				return Report(true, d.Stdout != "", d.Restart, 0)
			}
		}
	}
}

// stopping reports whether SCM has a stop, a shutdown or a preshutdown waiting
// to be received, answering an interrogation it finds before it.
func stopping(req <-chan svc.ChangeRequest, status chan<- svc.Status) bool {
	for {
		select {
		case c := <-req:
			switch c.Cmd {
			case svc.Stop, svc.Shutdown, svc.PreShutdown:
				return true
			case svc.Interrogate:
				status <- c.CurrentStatus
			}
		default:
			return false
		}
	}
}

// lossy drops what its log cannot take, so the program's output pipe never
// breaks over its log: the program matters more than its log, as a task's
// run does (RFC 0079 p4#15), and os/exec copies nothing more once a write
// has failed.
type lossy struct{ w io.Writer }

func (l lossy) Write(p []byte) (int, error) {
	_, _ = l.w.Write(p)
	return len(p), nil
}

// streams is where the program's output goes: the stamped log, or the two
// files a task's run names, each created empty (p6#12).
func streams(d Definition, out io.Writer) (stdout, stderr io.Writer, closeAll func(), err error) {
	if d.Stdout == "" {
		return out, out, func() {}, nil
	}
	so, err := os.Create(d.Stdout)
	if err != nil {
		return nil, nil, nil, domain.Internal(err, "cannot create %s", d.Stdout)
	}
	se, err := os.Create(d.Stderr)
	if err != nil {
		_ = so.Close()
		return nil, nil, nil, domain.Internal(err, "cannot create %s", d.Stderr)
	}
	return so, se, func() { _ = so.Close(); _ = se.Close() }, nil
}

// load reads the definition at path, once its folder is one only SYSTEM and
// Administrators can change: what it names runs as the service's account.
//
// ponytail: only the definition's own folder is checked; the folders above it
// are the machine's tree, which every elevated command checks first.
func load(path string) (Definition, error) {
	dir := filepath.Dir(path)
	why, err := atomicfs.ProtectedDiffers(dir)
	if err != nil {
		return Definition{}, err
	}
	if why != "" {
		return Definition{}, domain.Preflight(nil, "%s %s, so the service runner will not run what %s defines", dir, why, path)
	}
	return Load(path)
}

// failed ends the service over err: with its Windows error code when it has
// one, such as a program that is not there, and ERROR_BAD_CONFIGURATION
// otherwise.
func failed(out io.Writer, err error) (bool, uint32) {
	if out != nil {
		_, _ = fmt.Fprintf(out, "morzer: %v\n", err)
	}
	if errno, ok := errors.AsType[syscall.Errno](err); ok {
		return false, uint32(errno)
	}
	return false, uint32(windows.ERROR_BAD_CONFIGURATION)
}

// program is the service's program, running.
type program struct {
	cmd  *exec.Cmd
	job  windows.Handle
	done chan struct{}
}

// start starts the program with no shell, in a process group of its own on a
// console the runner allocates, so Ctrl+Break can reach it alone (p5#3). It
// starts suspended, joins a Job Object that ends every member when the
// runner's handle closes, and only then resumes, so nothing it starts escapes
// the job (p5#4).
func start(d Definition, stdout, stderr io.Writer) (*program, error) {
	env, err := Environ(os.Environ(), d)
	if err != nil {
		return nil, err
	}
	// A failure leaves no console, and a stop then ends the program at once.
	_, _, _ = allocConsole.Call()
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, domain.Internal(err, "cannot create a job object for service %s", d.Service)
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil { //nolint:gosec // a struct's size
		_ = windows.CloseHandle(job)
		return nil, domain.Internal(err, "cannot set up the job object for service %s", d.Service)
	}
	cmd := exec.Command(d.Program, d.Args...) //nolint:gosec // the program the checked definition names
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = d.WorkingDir, env, stdout, stderr
	// A process the program started may hold its output open after it ends.
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_SUSPENDED}
	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	if err := join(job, cmd.Process.Pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = windows.CloseHandle(job)
		return nil, domain.Internal(err, "cannot start the program of service %s in its job", d.Service)
	}
	p := &program{cmd: cmd, job: job, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

// join puts the suspended process pid in job, then resumes it.
func join(job windows.Handle, pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME,
		false, uint32(pid)) //nolint:gosec // a pid is a DWORD
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		return err
	}
	if r, _, _ := ntResumeProcess.Call(uintptr(h)); r != 0 {
		return fmt.Errorf("NtResumeProcess: NTSTATUS %#x", r)
	}
	return nil
}

// stop sends Ctrl+Break to the program's group, reporting progress to SCM
// each second, and terminates the job once timeout has passed, or at once when
// the break cannot be sent (p5#3).
func (p *program) stop(timeout time.Duration, status chan<- svc.Status, out io.Writer) {
	hint := uint32((min(timeout, time.Hour) + 5*time.Second) / time.Millisecond) //nolint:gosec // an hour and 5 s at most
	point := uint32(1)
	status <- svc.Status{State: svc.StopPending, WaitHint: hint, CheckPoint: point}
	// The job ends before the line saying so is written: a write the log
	// holds up must not hold up the end the timeout promises.
	terminate := func(why string) {
		_ = windows.TerminateJobObject(p.job, 1)
		<-p.done
		_, _ = fmt.Fprintf(out, "morzer: %s, so it was terminated\n", why)
	}
	if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(p.cmd.Process.Pid)); err != nil { //nolint:gosec // a pid is a DWORD
		terminate(fmt.Sprintf("Ctrl+Break cannot reach the program: %v", err))
		return
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-tick.C:
			point++
			status <- svc.Status{State: svc.StopPending, WaitHint: hint, CheckPoint: point}
		case <-deadline.C:
			terminate(fmt.Sprintf("the program did not end within %s of Ctrl+Break", timeout))
			return
		}
	}
}
