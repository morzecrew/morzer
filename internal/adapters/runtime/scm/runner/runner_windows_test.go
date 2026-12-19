//go:build scm

// These register real services that run as LocalSystem, so they run only when
// asked for, with -tags scm, as the Task Scheduler's run with -tags tasksched,
// and only from an elevated shell. The test binary is both the runner SCM
// starts and the program it runs.

package runner_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/morzecrew/morzer/internal/adapters/runtime/scm/runner"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case runner.Command:
			os.Exit(runner.Main(os.Args[2:], os.Stderr))
		case "__child":
			os.Exit(child(os.Args[2]))
		}
	}
	os.Exit(m.Run())
}

// child is the program a test service runs.
func child(mode string) int {
	if mode == "sleep" {
		time.Sleep(time.Hour)
		return 0
	}
	if mode == "streams" {
		fmt.Println("to stdout")
		fmt.Fprintln(os.Stderr, "to stderr")
		return 4
	}
	if code, ok := strings.CutPrefix(mode, "exit"); ok {
		fmt.Println("up", os.Getpid())
		time.Sleep(time.Second)
		n, _ := strconv.Atoi(code)
		return n
	}
	fmt.Println("up", os.Getpid())
	self, _ := os.Executable()
	// A helper the program leaves behind: out of the break's reach in a
	// group of its own, and holding the runner's pipe, so only the job ends
	// it and only WaitDelay lets the runner see the program end.
	g := exec.Command(self, "__child", "sleep")
	g.Stdout = os.Stdout
	g.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	if err := g.Start(); err == nil {
		fmt.Println("grandchild", g.Process.Pid)
	}
	if mode == "env" {
		wd, _ := os.Getwd()
		fmt.Printf("env TOKEN=%s A=%s wd=%s\n", os.Getenv("TOKEN"), os.Getenv("A"), wd)
	}
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt)
	for range c {
		if mode == "ignore" {
			fmt.Println("ignored")
			continue
		}
		fmt.Println("got interrupt")
		return 0
	}
	return 0
}

// harness is one test's service: its protected folder, definition and log.
type harness struct {
	t    *testing.T
	name string
	dir  string
	def  runner.Definition
	s    *mgr.Service
}

func newHarness(t *testing.T, mode string) *harness {
	t.Helper()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("registering a service needs an elevated token")
	}
	dir := filepath.Join(t.TempDir(), "svc")
	require.NoError(t, atomicfs.EnsureProtectedRoot(dir))
	self, err := os.Executable()
	require.NoError(t, err)
	name := fmt.Sprintf("MorzerRunnerTest.%s.%d", strings.ReplaceAll(t.Name(), "/", "."), os.Getpid())
	return &harness{t: t, name: name, dir: dir, def: runner.Definition{
		Service: name, Program: self, Args: []string{"__child", mode},
		Log: filepath.Join(dir, "service.log"), Restart: "on-failure", StopTimeout: 10 * time.Second,
	}}
}

// definition writes the definition into folder, and gives its path.
func (h *harness) definition(folder string) string {
	h.t.Helper()
	data, err := json.Marshal(h.def)
	require.NoError(h.t, err)
	path := filepath.Join(folder, "definition.json")
	require.NoError(h.t, os.WriteFile(path, data, 0o600))
	return path
}

// register writes the definition into folder and registers the service,
// with a restart one second after a failure when recovery is set.
func (h *harness) register(folder string, recovery bool) {
	t := h.t
	t.Helper()
	path := h.definition(folder)
	m, err := mgr.Connect()
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Disconnect() })
	self, err := os.Executable()
	require.NoError(t, err)
	h.s, err = m.CreateService(h.name, self, mgr.Config{StartType: mgr.StartManual}, runner.Command, path)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = h.s.Control(svc.Stop)
		h.wait(svc.Stopped, 30*time.Second)
		_ = h.s.Delete()
		_ = h.s.Close()
	})
	if recovery {
		require.NoError(t, h.s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: time.Second}}, 0))
		require.NoError(t, h.s.SetRecoveryActionsOnNonCrashFailures(true))
	}
}

func (h *harness) start() {
	h.t.Helper()
	require.NoError(h.t, h.s.Start())
}

// wait waits for the service to reach state, and gives its status.
func (h *harness) wait(state svc.State, within time.Duration) svc.Status {
	h.t.Helper()
	var st svc.Status
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		var err error
		if st, err = h.s.Query(); err == nil && st.State == state {
			return st
		}
		time.Sleep(200 * time.Millisecond)
	}
	return st
}

// stop asks SCM to stop the service and waits for it to.
func (h *harness) stop() svc.Status {
	h.t.Helper()
	_, err := h.s.Control(svc.Stop)
	require.NoError(h.t, err)
	st := h.wait(svc.Stopped, 30*time.Second)
	require.Equal(h.t, svc.Stopped, st.State)
	return st
}

func (h *harness) log() string {
	data, _ := os.ReadFile(h.def.Log)
	return string(data)
}

// logs waits until the log matches re count times, and gives it.
func (h *harness) logs(re *regexp.Regexp, count int, within time.Duration) string {
	h.t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if l := h.log(); len(re.FindAllString(l, -1)) >= count {
			return l
		}
		time.Sleep(200 * time.Millisecond)
	}
	require.Failf(h.t, "the log never matched", "%s %d times in:\n%s", re, count, h.log())
	return ""
}

var (
	up         = regexp.MustCompile(`(?m) up \d+$`)
	grandchild = regexp.MustCompile(`grandchild (\d+)`)
)

// gone checks the process the program started ended with the service.
func gone(t *testing.T, log string) {
	t.Helper()
	m := grandchild.FindStringSubmatch(log)
	require.NotNil(t, m, "the program started no process:\n%s", log)
	pid, _ := strconv.Atoi(m[1])
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return // no such process
	}
	require.NoError(t, err, "cannot ask whether process %d, which the program started, still runs", pid)
	defer func() { _ = windows.CloseHandle(h) }()
	// The job's last handle closes as the service stops; its members end
	// just after.
	ended, err := windows.WaitForSingleObject(h, 5000)
	require.NoError(t, err)
	assert.Equal(t, uint32(windows.WAIT_OBJECT_0), ended, "process %d, which the program started, still runs", pid)
}

// A stop reaches the program as Ctrl+Break, which a Go program reads as an
// interrupt; it ends cleanly, the service stops with 0, and what the program
// started ends with it (p5#3, p5#4).
func TestAStopReachesTheProgramAsCtrlBreak(t *testing.T) {
	h := newHarness(t, "interrupt")
	h.register(h.dir, false)
	h.start()
	h.logs(grandchild, 1, 30*time.Second)
	st := h.stop()
	assert.Equal(t, uint32(0), st.Win32ExitCode)
	log := h.log()
	assert.Contains(t, log, "got interrupt")
	assert.NotContains(t, log, "terminated")
	assert.Regexp(t, `(?m)^\d{4}-\d\d-\d\dT\S+ up \d+$`, log, "each line stamped")
	gone(t, log)
}

// A shutdown and a preshutdown stop the program as a stop does, a clean stop
// that ends what it started. SCM sends neither on request, so the test drives
// the handler as SCM would.
func TestAShutdownStopsTheProgram(t *testing.T) {
	for _, cmd := range []svc.Cmd{svc.Shutdown, svc.PreShutdown} {
		t.Run(fmt.Sprint(cmd), func(t *testing.T) {
			h := newHarness(t, "interrupt")
			path := h.definition(h.dir)
			req := make(chan svc.ChangeRequest)
			status := make(chan svc.Status, 100)
			type result struct {
				specific bool
				code     uint32
			}
			done := make(chan result, 1)
			go func() {
				specific, code := runner.Handler(path).Execute(nil, req, status)
				done <- result{specific, code}
			}()
			// send asks the handler, unless it has ended, and waits for it.
			var ended *result
			send := func(c svc.Cmd) {
				if ended != nil {
					return
				}
				select {
				case req <- svc.ChangeRequest{Cmd: c}:
				case r := <-done:
					ended = &r
					return
				case <-time.After(30 * time.Second):
					require.Fail(t, "the handler took no request", h.log())
				}
				select {
				case r := <-done:
					ended = &r
				case <-time.After(30 * time.Second):
					require.Fail(t, "the program still runs", h.log())
				}
			}
			t.Cleanup(func() { send(svc.Stop) })
			h.logs(grandchild, 1, 30*time.Second)
			send(cmd)
			require.NotNil(t, ended)
			assert.Equal(t, result{false, 0}, *ended)
			var states []svc.State
			for len(status) > 0 {
				states = append(states, (<-status).State)
			}
			assert.Equal(t, []svc.State{svc.StartPending, svc.Running, svc.StopPending}, states[:3])
			gone(t, h.log())
		})
	}
}

// A stop SCM sends as the program ends by itself is still a stop, so a
// requested stop is never reported as a failure that recovery restarts; an
// interrogation waiting instead is answered, and is no stop.
func TestAStopRacingTheProgramsEndIsAStop(t *testing.T) {
	for name, c := range map[string]struct {
		cmd      *svc.Cmd
		stopping bool
	}{
		"stop":          {ptr(svc.Stop), true},
		"shutdown":      {ptr(svc.Shutdown), true},
		"interrogation": {ptr(svc.Interrogate), false},
		"nothing":       {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			req := make(chan svc.ChangeRequest)
			status := make(chan svc.Status, 1)
			sent := make(chan struct{})
			go func() {
				defer close(sent)
				if c.cmd != nil {
					req <- svc.ChangeRequest{Cmd: *c.cmd, CurrentStatus: svc.Status{State: svc.Running}}
				}
			}()
			time.Sleep(100 * time.Millisecond) // the request waits to be received
			assert.Equal(t, c.stopping, runner.Stopping(req, status))
			<-sent
			if c.cmd != nil && *c.cmd == svc.Interrogate {
				assert.Equal(t, svc.Running, (<-status).State)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

// A program that does not end on Ctrl+Break is terminated, with everything it
// started, once its stop timeout has passed; the stop is still a clean one.
func TestAProgramThatIgnoresTheBreakIsTerminated(t *testing.T) {
	h := newHarness(t, "ignore")
	h.def.StopTimeout = 2 * time.Second
	h.register(h.dir, false)
	h.start()
	h.logs(grandchild, 1, 30*time.Second)
	began := time.Now()
	st := h.stop()
	assert.GreaterOrEqual(t, time.Since(began), 2*time.Second)
	assert.Equal(t, uint32(0), st.Win32ExitCode)
	log := h.log()
	assert.Contains(t, log, "ignored")
	assert.Contains(t, log, "did not end within 2s of Ctrl+Break, so it was terminated")
	gone(t, log)
}

// A program that exits by itself with a code SCM records as the service's
// own, and its recovery actions restart it (p5#5).
func TestACrashIsTheServicesOwnErrorAndIsRestarted(t *testing.T) {
	t.Run("recorded", func(t *testing.T) {
		h := newHarness(t, "exit3")
		h.register(h.dir, false)
		h.start()
		st := h.wait(svc.Stopped, 30*time.Second)
		require.Equal(t, svc.Stopped, st.State, h.log())
		assert.Equal(t, uint32(windows.ERROR_SERVICE_SPECIFIC_ERROR), st.Win32ExitCode)
		assert.Equal(t, uint32(3), st.ServiceSpecificExitCode)
		assert.Contains(t, h.log(), "exited by itself, with code 3")
	})
	t.Run("restarted", func(t *testing.T) {
		h := newHarness(t, "exit3")
		h.register(h.dir, true)
		h.start()
		h.logs(up, 2, 30*time.Second)
	})
}

// A program that exits 0 by itself is restarted under restart always, and
// not under on-failure, where the service stops cleanly (p5#5).
func TestACleanExitIsRestartedOnlyUnderAlways(t *testing.T) {
	t.Run("always", func(t *testing.T) {
		h := newHarness(t, "exit0")
		h.def.Restart = "always"
		h.register(h.dir, true)
		h.start()
		h.logs(up, 2, 30*time.Second)
	})
	t.Run("on-failure", func(t *testing.T) {
		h := newHarness(t, "exit0")
		h.register(h.dir, true)
		h.start()
		st := h.wait(svc.Stopped, 30*time.Second)
		require.Equal(t, svc.Stopped, st.State, h.log())
		assert.Equal(t, uint32(0), st.Win32ExitCode)
		time.Sleep(3 * time.Second)
		assert.Len(t, up.FindAllString(h.log(), -1), 1, "not restarted:\n%s", h.log())
	})
}

// A task's run takes the program's two streams apart, as written and with no
// stamp, into the files its definition names; the log keeps the runner's own
// lines alone (p6#12).
func TestARunsStreamsGoToTheirOwnFiles(t *testing.T) {
	h := newHarness(t, "streams")
	h.def.Restart = "no"
	h.def.Stdout, h.def.Stderr = filepath.Join(h.dir, "run.out"), filepath.Join(h.dir, "run.err")
	h.register(h.dir, false)
	h.start()
	st := h.wait(svc.Stopped, 30*time.Second)
	require.Equal(t, svc.Stopped, st.State, h.log())
	assert.Equal(t, uint32(4), st.ServiceSpecificExitCode)
	out, err := os.ReadFile(h.def.Stdout)
	require.NoError(t, err)
	assert.Equal(t, "to stdout\n", string(out))
	errOut, err := os.ReadFile(h.def.Stderr)
	require.NoError(t, err)
	assert.Equal(t, "to stderr\n", string(errOut))
	assert.NotContains(t, h.log(), "to std")
	assert.Contains(t, h.log(), "morzer: the program exited by itself, with code 4")
}

// The program gets the definition's environment, the env file's secret and
// its working directory (decision 22).
func TestTheProgramGetsItsEnvironment(t *testing.T) {
	h := newHarness(t, "env")
	h.def.Environment = map[string]string{"A": "from the definition"}
	h.def.EnvFile = filepath.Join(h.dir, "service.env")
	h.def.WorkingDir = h.dir
	require.NoError(t, os.WriteFile(h.def.EnvFile, []byte(`TOKEN=s3cr=t "q"`+"\n"), 0o400))
	h.register(h.dir, false)
	h.start()
	log := h.logs(regexp.MustCompile(`env TOKEN=`), 1, 30*time.Second)
	assert.Contains(t, log, `env TOKEN=s3cr=t "q" A=from the definition wd=`+h.dir)
	h.stop()
}

// A definition in a folder another account could write is refused before
// anything runs, and SCM records why as a Windows error.
func TestADefinitionInAnUnprotectedFolderIsRefused(t *testing.T) {
	h := newHarness(t, "interrupt")
	open := t.TempDir()
	h.def.Log = filepath.Join(open, "service.log")
	h.register(open, false)
	h.start()
	st := h.wait(svc.Stopped, 30*time.Second)
	require.Equal(t, svc.Stopped, st.State)
	assert.Equal(t, uint32(windows.ERROR_BAD_CONFIGURATION), st.Win32ExitCode)
	assert.NoFileExists(t, h.def.Log)
}

// A program that is not there ends the service with Windows's own error,
// written to the service's log.
func TestAMissingProgramIsWindowsOwnError(t *testing.T) {
	h := newHarness(t, "interrupt")
	h.def.Program = filepath.Join(h.dir, "absent.exe")
	h.register(h.dir, false)
	h.start()
	st := h.wait(svc.Stopped, 30*time.Second)
	require.Equal(t, svc.Stopped, st.State)
	assert.Equal(t, uint32(windows.ERROR_FILE_NOT_FOUND), st.Win32ExitCode)
	assert.Contains(t, h.log(), "morzer: ")
}
