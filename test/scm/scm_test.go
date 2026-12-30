//go:build scm && windows

// Package scm_test runs the scm runtime against the real Service Control
// Manager, elevated, on Windows (RFC 0074 P6): the runtime contract battery,
// less the parts scm lacks by decision, and the cases of scm's own. `just
// test-scm` builds it and runs it; CI runs that on windows-latest.
//
// The program every service runs is this test binary, and so is the runner
// SCM starts it through: TestMain hands the runner's subcommand over, and
// reads a role from the environment the services file sets, before any test
// runs.
package scm_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/morzecrew/morzer/internal/adapters/health"
	"github.com/morzecrew/morzer/internal/adapters/runtime/scm"
	"github.com/morzecrew/morzer/internal/adapters/runtime/scm/runner"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/contract"
)

// The environment a service's role is read from.
const (
	roleVar = "MZC_ROLE"
	portVar = "MZC_PORT"
	exitVar = "MZC_EXIT"
	readVar = "MZC_READ"
)

// base is the lanes' tree, which the templates take for the machine's, so
// what the adapter writes is SYSTEM's and Administrators' alone, as under
// %ProgramData%\morzer; release is a release's root holding this binary as
// bin\lane.exe.
var base, release string

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == runner.Command {
		os.Exit(runner.Main(os.Args[2:], os.Stderr))
	}
	switch os.Getenv(roleVar) {
	case "serve":
		serve()
		return
	case "task":
		fmt.Println("ran")
		fmt.Fprintln(os.Stderr, "warned")
		code, _ := strconv.Atoi(os.Getenv(exitVar))
		os.Exit(code)
	}
	if err := setUp(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(base)
	os.Exit(code)
}

func setUp() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return fmt.Errorf("the scm lane registers services, which needs an elevated prompt: `just test-scm`")
	}
	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	// Under %ProgramData%, as the machine's tree is: nothing on the way to a
	// program may be replaceable by a user (RFC 0074 §5.3).
	base = filepath.Join(os.Getenv("ProgramData"), "mzc-scm-"+hex.EncodeToString(suffix))
	if err := atomicfs.EnsureProtectedRoot(base); err != nil {
		return err
	}
	atomicfs.UseMachineRoot(base)
	self, err := os.Executable()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(self) //nolint:gosec // this test's own binary
	if err != nil {
		return err
	}
	release = filepath.Join(base, "release")
	return atomicfs.WriteFile(filepath.Join(release, "bin", "lane.exe"), data, 0o755)
}

// serve prints what it was given and what it could read, then listens on its
// port, which its health check reads, until the runner's Ctrl+Break.
func serve() {
	fmt.Printf("started value=%s token=%s\n", os.Getenv("VALUE"), os.Getenv("TOKEN"))
	for _, entry := range strings.Split(os.Getenv(readVar), ";") {
		name, path, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if _, err := os.ReadFile(path); err != nil { //nolint:gosec // a file the test names
			fmt.Printf("read %s=denied\n", name)
		} else {
			fmt.Printf("read %s=ok\n", name)
		}
	}
	l, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv(portVar))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	<-stop
	os.Exit(0)
}

// lane is one installation of the fixture: `app`, as its own virtual
// account; `worker`, after it, as LocalSystem; and `migrate`, a task that
// exits 3.
type lane struct {
	product string
	paths   domain.Paths
	rt      *scm.Runtime
	cfg     ports.RuntimeConfig
	file    string
	fixture string
}

func newLane(t *testing.T) *lane {
	t.Helper()
	suffix := make([]byte, 4)
	_, err := rand.Read(suffix)
	require.NoError(t, err)
	product := "mzc" + hex.EncodeToString(suffix)
	return laneOf(t, product, filepath.Join(base, product))
}

// laneOf is newLane for an installation of product, which another lane may
// be too, under root.
func laneOf(t *testing.T, product, root string) *lane {
	t.Helper()
	l := &lane{product: product}
	l.paths = domain.PathsUnder(root, l.product)
	l.file = root + "-services.yaml"
	l.fixture = strings.NewReplacer(
		"ROLE", roleVar, "PORT", portVar, "EXIT", exitVar,
		"APP_AT", strconv.Itoa(freePort(t)), "WORKER_AT", strconv.Itoa(freePort(t)),
	).Replace(`services:
  app:
    program: {release: bin/lane.exe}
    environment: {ROLE: serve, PORT: "APP_AT", VALUE: "${APP_VALUE:-unset}"}
    health:
      - {name: port, type: tcp, address: "127.0.0.1:APP_AT"}
  worker:
    program: {release: bin/lane.exe}
    user: LocalSystem
    depends_on: [app]
    environment: {ROLE: serve, PORT: "WORKER_AT", VALUE: "${LANE_VALUE:-unset}"}
    health:
      - {name: port, type: tcp, address: "127.0.0.1:WORKER_AT"}
  migrate:
    program: {release: bin/lane.exe}
    oneshot: true
    environment: {ROLE: task, EXIT: "3"}
`)
	l.write(t, l.fixture)
	runner := infraexec.New()
	l.rt = scm.New(scm.WithHost(l.paths, health.NewWaiter(
		health.NewHTTP(), health.NewTCP(), health.NewCommand(runner, nil))))
	l.cfg = ports.RuntimeConfig{
		Product: l.product, Files: []string{l.file}, WorkingDir: release, Env: map[string]string{},
	}
	t.Cleanup(func() {
		ctx := context.Background()
		if err := l.rt.Down(ctx, l.cfg, ports.DownOptions{}); err != nil {
			// A failed Down is the adapter's defect, and on a machine that
			// is not a throwaway runner it would leave services
			// registered: fail, then take them away here without it.
			t.Errorf("cleanup: down: %v", err)
			for _, name := range l.registered(t) {
				_, _ = sc("stop", name)
				_, _ = sc("delete", name)
			}
		}
		if err := l.rt.ReleaseHost(ctx, l.product); err != nil {
			t.Errorf("cleanup: releasing the host: %v", err)
		}
	})
	return l
}

func (l *lane) write(t *testing.T, services string) {
	t.Helper()
	require.NoError(t, os.WriteFile(l.file, []byte(services), 0o600))
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	addr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok)
	return addr.Port
}

func (l *lane) name(service string) string { return "Morzer." + l.product + "." + service }

// registered is each service SCM holds for the lane's installation.
func (l *lane) registered(t *testing.T) []string {
	t.Helper()
	m, err := mgr.Connect()
	require.NoError(t, err)
	defer func() { _ = m.Disconnect() }()
	names, err := m.ListServices()
	require.NoError(t, err)
	var out []string
	for _, name := range names {
		if strings.HasPrefix(strings.ToLower(name), strings.ToLower("Morzer."+l.product+".")) {
			out = append(out, name)
		}
	}
	return out
}

// displayName is the name SCM shows for service.
func (l *lane) displayName(t *testing.T, service string) string {
	t.Helper()
	out, err := sc("getdisplayname", l.name(service))
	require.NoError(t, err, out)
	_, name, ok := strings.Cut(out, "Name = ")
	require.True(t, ok, out)
	return strings.TrimSpace(name)
}

// check is what doctor's check id finds wrong.
func (l *lane) check(t *testing.T, id string) []string {
	t.Helper()
	for _, c := range l.rt.HostChecks(l.cfg, false) {
		if c.ID == id {
			_, problems, _ := c.Run(context.Background())
			return problems
		}
	}
	t.Fatalf("no check %s", id)
	return nil
}

func sc(args ...string) (string, error) {
	out, err := exec.Command("sc.exe", args...).CombinedOutput() //nolint:gosec // the test's own arguments
	return string(out), err
}

// state is service's state as Status reports it.
func (l *lane) state(t *testing.T, service string) ports.ServiceState {
	t.Helper()
	states, err := l.rt.Status(context.Background(), l.cfg)
	require.NoError(t, err)
	for _, s := range states {
		if s.Name == service {
			return s
		}
	}
	return ports.ServiceState{}
}

// pid is the process SCM runs service as, the runner's, or 0.
func (l *lane) pid(t *testing.T, service string) int {
	t.Helper()
	_, after, ok := strings.Cut(l.state(t, service).Status, "pid ")
	if !ok {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(after))
	return n
}

func (l *lane) up(t *testing.T) {
	t.Helper()
	require.NoError(t, l.rt.Up(context.Background(), l.cfg, ports.UpOptions{Wait: true, WaitTimeout: 2 * time.Minute}))
	require.NotZero(t, l.pid(t, "app"), "app is not running after Up")
	require.NotZero(t, l.pid(t, "worker"), "worker is not running after Up")
}

// log is what service wrote, through the port.
func (l *lane) log(t *testing.T, service string, opts ports.LogOptions) string {
	t.Helper()
	opts.Services = []string{service}
	r, err := l.rt.Logs(context.Background(), l.cfg, opts)
	require.NoError(t, err)
	defer func() { _ = r.Close() }()
	body, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(body)
}

// The battery, less what scm lacks by decision, each part reported as
// skipped with it.
func TestSCMRuntimeContract(t *testing.T) {
	contract.RunRuntimeSuite(t, func(t *testing.T) (ports.Runtime, ports.RuntimeConfig) {
		l := newLane(t)
		return l.rt, l.cfg
	},
		contract.Declined{Part: contract.PartOneShotImages,
			Reason: "a native service runs a program, not an image, and RFC 0074 decision 8 adds no port for it"},
		contract.Declined{Part: contract.PartVolumes,
			Reason: "a native runtime takes only releases that keep no data (RFC 0074 decision 5)"},
		contract.Declined{Part: contract.PartStats,
			Reason: "the program runs in a job only its runner holds (RFC 0074 p6#7)"},
	)
}

// A crash of a service's process is restarted by SCM's recovery action, and
// the other service keeps its process.
func TestSCMRestartsACrashedServiceAlone(t *testing.T) {
	l := newLane(t)
	l.up(t)
	app, worker := l.pid(t, "app"), l.pid(t, "worker")

	// taskkill, as an operator would: Go's os.FindProcess asks for a
	// duplicate handle, which a service's process does not give an
	// administrator.
	out, err := exec.Command("taskkill.exe", "/F", "/PID", strconv.Itoa(app)).CombinedOutput() //nolint:gosec // the service's own pid
	require.NoError(t, err, string(out))
	require.Eventually(t, func() bool {
		now := l.pid(t, "app")
		return now != 0 && now != app
	}, time.Minute, 500*time.Millisecond, "SCM did not start app again after its process was killed")
	assert.Equal(t, worker, l.pid(t, "worker"), "worker was restarted with app")
}

// A program that exits with a failure is not a crash: its runner reports the
// service stopped with the program's code, and SCM restarts it only under the
// flag that has failure actions taken on such a stop, which takes effect as
// it is set, with no reboot between (row 21).
func TestSCMRestartsAServiceWhoseProgramFailed(t *testing.T) {
	l := newLane(t)
	l.up(t)
	runner := l.pid(t, "app")
	out, err := exec.Command("powershell.exe", "-NoProfile", "-Command", //nolint:gosec // the service's own pid
		fmt.Sprintf("(Get-CimInstance Win32_Process -Filter \"ParentProcessId=%d AND Name='lane.exe'\").ProcessId", runner)).Output()
	require.NoError(t, err)
	program := strings.TrimSpace(string(out))
	require.NotEmpty(t, program, "app's runner started no program")
	out, err = exec.Command("taskkill.exe", "/F", "/PID", program).CombinedOutput() //nolint:gosec // the service's own program
	require.NoError(t, err, string(out))
	require.Eventually(t, func() bool {
		now := l.pid(t, "app")
		return now != 0 && now != runner
	}, time.Minute, 500*time.Millisecond, "SCM did not start app again after its program failed")
}

// After Stop, SCM refuses to start the service, as at boot, and Start starts
// it (row 20). Status says stopped, not absent.
func TestSCMStopHoldsUntilStart(t *testing.T) {
	l := newLane(t)
	l.up(t)
	ctx := context.Background()
	require.NoError(t, l.rt.Stop(ctx, l.cfg, []string{"app"}, 30*time.Second))
	assert.Equal(t, "stopped", l.state(t, "app").Status, "a stopped service read as absent")
	assert.Equal(t, l.name("app")+" (stopped by morzer)", l.displayName(t, "app"), "the stop left no mark in SCM")

	out, err := sc("start", l.name("app"))
	require.Error(t, err, "SCM started a stopped service: %s", out)
	assert.Zero(t, l.pid(t, "app"))

	require.NoError(t, l.rt.Start(ctx, l.cfg, []string{"app"}))
	require.Eventually(t, func() bool { return l.pid(t, "app") != 0 }, time.Minute, 500*time.Millisecond,
		"Start did not start the stopped service")
	assert.Equal(t, l.name("app"), l.displayName(t, "app"), "Start left the stop's mark")
}

// `morzer start` is an apply: an Up after Stop enables what the stop
// disabled and starts it, and leaves a service the operator disabled before
// the stop as it is (row 27).
func TestSCMAnUpAfterStopStartsWhatTheStopDisabled(t *testing.T) {
	l := newLane(t)
	l.up(t)
	ctx := context.Background()
	out, err := sc("config", l.name("worker"), "start=", "disabled")
	require.NoError(t, err, out)
	require.NoError(t, l.rt.Stop(ctx, l.cfg, nil, 30*time.Second))
	assert.Equal(t, l.name("worker"), l.displayName(t, "worker"), "the stop marked the operator's disable as its own")

	require.NoError(t, l.rt.Up(ctx, l.cfg, ports.UpOptions{Wait: true, WaitTimeout: 2 * time.Minute}))
	assert.NotZero(t, l.pid(t, "app"), "Up did not start what the stop disabled")
	assert.Zero(t, l.pid(t, "worker"), "Up started a service the operator disabled")
}

// An update that changes one service leaves the other running, on the same
// process.
func TestSCMUpdateRestartsOnlyWhatChanged(t *testing.T) {
	l := newLane(t)
	l.up(t)
	app, worker := l.pid(t, "app"), l.pid(t, "worker")

	l.cfg.Env = map[string]string{"LANE_VALUE": "changed"}
	l.up(t)
	assert.Equal(t, app, l.pid(t, "app"), "app was restarted, and nothing of it changed")
	assert.NotEqual(t, worker, l.pid(t, "worker"), "worker's value changed and it was not restarted")
	assert.Contains(t, l.log(t, "worker", ports.LogOptions{}), "started value=changed")
}

// Replacing a dependency leaves what depends on it running, on the same
// process: SCM holds no dependency between them, under which it would stop
// the dependant first (row 21).
func TestSCMReplacesADependencyUnderItsRunningDependant(t *testing.T) {
	l := newLane(t)
	l.up(t)
	app, worker := l.pid(t, "app"), l.pid(t, "worker")

	l.cfg.Env = map[string]string{"APP_VALUE": "changed"}
	l.up(t)
	assert.NotEqual(t, app, l.pid(t, "app"), "app's value changed and it was not restarted")
	assert.Equal(t, worker, l.pid(t, "worker"), "worker was stopped with the service it depends on")
	assert.Contains(t, l.log(t, "app", ports.LogOptions{}), "started value=changed")
}

// The runner stamps each line, so Logs give its instant when asked, and
// Since drops what came before (p6#8).
func TestSCMLogsGiveInstants(t *testing.T) {
	l := newLane(t)
	l.up(t)
	stamped := l.log(t, "app", ports.LogOptions{Timestamps: true})
	_, rest, ok := strings.Cut(strings.Split(stamped, "\n")[0], "| ")
	require.True(t, ok, stamped)
	stamp, text, _ := strings.Cut(rest, " ")
	_, err := time.Parse(time.RFC3339, stamp)
	require.NoError(t, err, stamped)
	assert.Contains(t, text, "started")
	assert.Contains(t, l.log(t, "app", ports.LogOptions{}), "app | started")
	assert.Empty(t, l.log(t, "app", ports.LogOptions{Since: time.Now().Add(time.Hour)}))
}

// A task's run is a service of its own, as an account of its own: its two
// streams come back apart, its code is the program's, and nothing of the
// run is left registered (p6#11, p6#12).
func TestSCMRunsATaskAsAServiceOfItsOwn(t *testing.T) {
	l := newLane(t)
	res, err := l.rt.RunOneShot(context.Background(), l.cfg, "migrate", ports.RunOptions{Timeout: 2 * time.Minute})
	require.NoError(t, err)
	assert.Equal(t, 3, res.ExitCode)
	assert.Equal(t, "ran", strings.TrimSpace(res.Stdout))
	assert.Equal(t, "warned", strings.TrimSpace(res.Stderr))
	assert.Empty(t, l.registered(t))
}

// Each service's account reads the secrets its service takes, and those
// every service takes through the installation's group, and no other's: an
// env secret reaches app's program, and a secret only worker takes does not
// (row 11, row 100, p6#3).
func TestSCMSecretsReachTheirServicesAlone(t *testing.T) {
	l := newLane(t)
	ctx := context.Background()
	secrets := filepath.Join(l.paths.RunDir, "secrets")
	write := func(name, value string, services ...string) string {
		readers, err := l.rt.SecretReaders(ctx, l.product, services)
		require.NoError(t, err)
		path := filepath.Join(secrets, name)
		require.NoError(t, atomicfs.WriteFile(path, []byte(value), 0o400, readers...))
		return path
	}
	everyone, workers := write("shared", "s"), write("workers", "w", "worker")
	env := write("app.env", "TOKEN=from-the-env-file\n", "app")
	l.write(t, strings.Replace(l.fixture, "environment: {"+roleVar+": serve,",
		"environment: {"+readVar+": 'shared="+everyone+";workers="+workers+"', "+roleVar+": serve,", 1))
	l.cfg.EnvFiles = map[string]string{"app": env}
	l.up(t)
	got := l.log(t, "app", ports.LogOptions{})
	assert.Contains(t, got, "token=from-the-env-file")
	assert.Contains(t, got, "read shared=ok")
	assert.Contains(t, got, "read workers=denied")
}

// A group deleted by hand is made again by the next Up, under a SID of its
// own: each virtual account is put back in it, the definitions' folder grants
// it, and the service restarts to run with it.
func TestSCMUpRepairsTheGroup(t *testing.T) {
	l := newLane(t)
	l.up(t)
	before := l.pid(t, "app")
	assert.Empty(t, l.check(t, "scm.accounts"))
	out, err := exec.Command("net.exe", "localgroup", "Morzer."+l.product, "/delete").CombinedOutput() //nolint:gosec // the lane's own group
	require.NoError(t, err, string(out))
	assert.Equal(t, []string{"the group Morzer." + l.product + " is gone, so services read no secret that names none"},
		l.check(t, "scm.accounts"))

	l.up(t)
	assert.Empty(t, l.check(t, "scm.accounts"), "doctor did not see the group made again")
	after := l.pid(t, "app")
	assert.NotZero(t, after, "app did not run again with the group made again")
	assert.NotEqual(t, before, after, "app kept running without the group")
	out, err = exec.Command("net.exe", "localgroup", "Morzer."+l.product).CombinedOutput() //nolint:gosec // the lane's own group
	require.NoError(t, err, string(out))
	assert.Contains(t, string(out), `NT SERVICE\`+l.name("app"))
}

// A local group of the installation's name that morzer did not create is
// refused, since its members would read the installation's secrets, and is
// left in place when the installation goes.
func TestSCMRefusesAGroupItDidNotCreate(t *testing.T) {
	l := newLane(t)
	group := "Morzer." + l.product
	out, err := exec.Command("net.exe", "localgroup", group, "/add").CombinedOutput() //nolint:gosec // the lane's own group
	require.NoError(t, err, string(out))
	t.Cleanup(func() { _ = exec.Command("net.exe", "localgroup", group, "/delete").Run() }) //nolint:gosec // the lane's own group

	err = l.rt.Up(context.Background(), l.cfg, ports.UpOptions{Wait: true, WaitTimeout: 2 * time.Minute})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "that morzer did not create")
	_, err = l.rt.SecretReaders(context.Background(), l.product, nil)
	require.Error(t, err, "a secret naming no service would be granted to it")

	require.NoError(t, l.rt.Down(context.Background(), l.cfg, ports.DownOptions{}))
	require.NoError(t, l.rt.ReleaseHost(context.Background(), l.product))
	_, _, _, err = windows.LookupSID("", group)
	assert.NoError(t, err, "removing the installation deleted a group it did not create")
}

// Removing the installation leaves no service, definition or group behind.
// Its logs are under the installation's own directory, which `installation
// remove` deletes.
func TestSCMRemoveLeavesNothingOnTheHost(t *testing.T) {
	l := newLane(t)
	l.up(t)
	ctx := context.Background()
	require.NoError(t, l.rt.Down(ctx, l.cfg, ports.DownOptions{}))
	assert.Contains(t, l.log(t, "app", ports.LogOptions{}), "started", "a service taken down leaves its log to read")
	require.NoError(t, l.rt.ReleaseHost(ctx, l.product))
	assert.Empty(t, l.registered(t))
	left, err := filepath.Glob(filepath.Join(l.paths.VarDir, "scm", "*.json"))
	require.NoError(t, err)
	assert.Empty(t, left, "Down left definitions or records behind")
	_, _, _, err = windows.LookupSID("", "Morzer."+l.product)
	assert.Error(t, err, "the installation's group outlived it")
}

// Another installation of the product, under a root of its own, as a tree
// under --root beside the machine's is, keeps the names SCM holds for the
// first: its Up is refused naming the first's tree, and its Down and its
// release leave the first's services running and their group (#857).
func TestSCMAnInstallationLeavesAnothersServicesAlone(t *testing.T) {
	ctx := context.Background()
	first := newLane(t)
	first.up(t)
	app, worker := first.pid(t, "app"), first.pid(t, "worker")

	second := laneOf(t, first.product, filepath.Join(base, first.product+"-other"))
	// A machine runs a product from one tree only, so the second is refused
	// before it is created (#871); its own services refuse the first nothing.
	err := second.rt.ProbeTrees(ctx, second.paths)
	require.ErrorIs(t, err, domain.ErrPreflight)
	assert.Equal(t, "SCM runs "+first.name("app")+" for the installation of "+first.product+" under "+
		first.paths.Root()+", and a host runs "+first.product+" from one tree only", domain.AsError(err).Message)
	require.NoError(t, first.rt.ProbeTrees(ctx, first.paths))
	err = second.rt.Up(ctx, second.cfg, ports.UpOptions{Wait: true, WaitTimeout: time.Minute})
	require.Error(t, err)
	assert.Equal(t, "SCM holds "+first.name("app")+" for the installation of "+first.product+" under "+
		first.paths.Root()+", and this installation would replace it", domain.AsError(err).Message)
	require.NoError(t, second.rt.Down(ctx, second.cfg, ports.DownOptions{}))
	require.NoError(t, second.rt.ReleaseHost(ctx, second.product))
	assert.Equal(t, app, first.pid(t, "app"), "the second installation's removal touched the first's app")
	assert.Equal(t, worker, first.pid(t, "worker"), "the second installation's removal touched the first's worker")
	assert.Empty(t, first.check(t, "scm.accounts"), "the second installation's release took the first's group")
}
