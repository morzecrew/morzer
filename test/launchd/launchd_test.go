//go:build launchd && darwin

// Package launchd_test runs the launchd runtime against real LaunchDaemons, as
// root, on a Mac (RFC 0074 §6, row 83): the runtime contract battery, less the
// parts launchd lacks by decision, and §6's launchd cases. `just test-launchd`
// builds it and runs it with sudo; CI runs that on macos-latest.
//
// The program every service runs is this test binary: TestMain reads a role
// from the environment the services file sets, before any test runs
// (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, #660).
package launchd_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/health"
	lctl "github.com/morzecrew/morzer/internal/adapters/launchctl"
	"github.com/morzecrew/morzer/internal/adapters/runtime/launchd"
	"github.com/morzecrew/morzer/internal/domain"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/contract"
)

// The environment a service's role is read from.
const (
	roleVar = "MZC_ROLE"
	portVar = "MZC_PORT"
	exitVar = "MZC_EXIT"
)

// TestMain is the services' program when launchd runs this binary in a role,
// and the tests otherwise.
func TestMain(m *testing.M) {
	switch os.Getenv(roleVar) {
	case "serve":
		serve()
	case "task":
		fmt.Println("ran")
		code, _ := strconv.Atoi(os.Getenv(exitVar))
		os.Exit(code)
	}
	code := m.Run()
	if release != "" {
		_ = os.RemoveAll(release)
	}
	os.Exit(code)
}

// serve prints the value it was given, then listens on its port, which its
// health check reads, until launchd stops it.
func serve() {
	fmt.Printf("started value=%s\n", os.Getenv("VALUE"))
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
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	<-stop
	os.Exit(0)
}

var (
	releaseOnce sync.Once
	release     string
	releaseErr  error
)

// releaseRoot is a release's root holding this binary as bin/lane, made once.
func releaseRoot(t *testing.T) string {
	t.Helper()
	releaseOnce.Do(func() {
		self, err := os.Executable()
		if err != nil {
			releaseErr = err
			return
		}
		data, err := os.ReadFile(self) //nolint:gosec // this test's own binary
		if err != nil {
			releaseErr = err
			return
		}
		if release, releaseErr = os.MkdirTemp("/var/tmp", "mzc-release-"); releaseErr != nil {
			return
		}
		if releaseErr = os.MkdirAll(filepath.Join(release, "bin"), 0o755); releaseErr != nil {
			return
		}
		releaseErr = os.WriteFile(filepath.Join(release, "bin", "lane"), data, 0o755) //nolint:gosec // a program
	})
	require.NoError(t, releaseErr)
	return release
}

// lane is one installation of the fixture: `app`, run as a user the adapter
// creates; `worker`, after it, as `daemon`, which the host already has; and
// `migrate`, a task that exits 3.
type lane struct {
	product, user string
	paths         domain.Paths
	rt            *launchd.Runtime
	cfg           ports.RuntimeConfig
}

// newLane makes an installation of its own: its name, its root under
// /var/tmp, which root owns and nobody else can replace, and its cleanup
// through the adapter (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, #660).
func newLane(t *testing.T) *lane {
	t.Helper()
	suffix := make([]byte, 4)
	_, err := rand.Read(suffix)
	require.NoError(t, err)
	return laneOf(t, "mzc"+hex.EncodeToString(suffix))
}

// laneOf is newLane for an installation of product, which another lane may
// be too, under a root of its own.
func laneOf(t *testing.T, product string) *lane {
	t.Helper()
	require.Zero(t, os.Geteuid(), "the launchd lane runs as root: `just test-launchd`")
	l := &lane{product: product}
	l.user = "_" + l.product

	root, err := os.MkdirTemp("/var/tmp", l.product+"-")
	require.NoError(t, err)
	require.NoError(t, os.Chmod(root, 0o755)) //nolint:gosec // every service user walks through it to its program
	l.paths = domain.PathsUnder(root, l.product)

	files := t.TempDir()
	services := filepath.Join(files, "services.yaml")
	fixture := strings.NewReplacer(
		"USER", l.user, "ROLE", roleVar, "PORT", portVar, "EXIT", exitVar,
		"APP_AT", strconv.Itoa(freePort(t)), "WORKER_AT", strconv.Itoa(freePort(t)),
	).Replace(`services:
  app:
    program: {release: bin/lane}
    user: USER
    environment: {ROLE: serve, PORT: "APP_AT"}
    health:
      - {name: port, type: tcp, address: "127.0.0.1:APP_AT"}
  worker:
    program: {release: bin/lane}
    user: daemon
    depends_on: [app]
    environment: {ROLE: serve, PORT: "WORKER_AT", VALUE: "${LANE_VALUE:-unset}"}
    health:
      - {name: port, type: tcp, address: "127.0.0.1:WORKER_AT"}
  migrate:
    program: {release: bin/lane}
    user: daemon
    oneshot: true
    environment: {ROLE: task, EXIT: "3"}
`)
	require.NoError(t, os.WriteFile(services, []byte(fixture), 0o644)) //nolint:gosec // a release file

	runner := infraexec.New()
	l.rt = launchd.New(launchd.WithHost(runner, l.paths, health.NewWaiter(
		health.NewHTTP(), health.NewTCP(), health.NewCommand(runner, nil))))
	l.cfg = ports.RuntimeConfig{
		Product: l.product, Files: []string{services}, WorkingDir: releaseRoot(t),
		Env: map[string]string{},
	}
	t.Cleanup(func() {
		ctx := context.Background()
		if err := l.rt.Down(ctx, l.cfg, ports.DownOptions{}); err != nil {
			// A failed Down is the adapter's defect, and on a Mac that is not
			// a throwaway runner it would leave daemons loaded: fail, then
			// take them away here without the adapter.
			t.Errorf("cleanup: down: %v", err)
			for _, service := range []string{"app", "worker", "migrate"} {
				_, _ = launchctl("bootout", "system/"+l.label(service))
				_, _ = launchctl("enable", "system/"+l.label(service))
				_ = os.Remove(filepath.Join(launchd.DaemonDir, l.label(service)+".plist"))
			}
		}
		if err := l.rt.ReleaseHost(ctx, l.product); err != nil {
			t.Errorf("cleanup: releasing the host: %v", err)
		}
		_ = os.RemoveAll(root)
	})
	return l
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	addr, ok := l.Addr().(*net.TCPAddr)
	require.True(t, ok)
	return addr.Port
}

func (l *lane) label(service string) string { return launchd.Label(l.product, service) }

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

// pid is service's process, or 0 when it has none.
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

func launchctl(args ...string) (string, error) {
	out, err := infraexec.New().Run(context.Background(), infraexec.Command{
		Argv: append([]string{"/bin/launchctl"}, args...), Timeout: 30 * time.Second, CaptureOutput: true,
	})
	return out.Stdout + out.Stderr, err
}

// The battery, less what launchd lacks by decision, each part reported as
// skipped with it (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, #660).
func TestLaunchdRuntimeContract(t *testing.T) {
	contract.RunRuntimeSuite(t, func(t *testing.T) (ports.Runtime, ports.RuntimeConfig) {
		l := newLane(t)
		return l.rt, l.cfg
	},
		contract.Declined{Part: contract.PartOneShotImages,
			Reason: "a native service runs a program, not an image, and RFC 0074 decision 8 adds no port for it"},
		contract.Declined{Part: contract.PartVolumes,
			Reason: "a native runtime takes only releases that keep no data (RFC 0074 decision 5)"},
		contract.Declined{Part: contract.PartLogInstants,
			Reason: "launchd writes a service's output with no times (RFC 0074 decision 24)"},
	)
}

// A `kill -9` is restarted by launchd, and the other service keeps its pid.
func TestLaunchdRestartsACrashedServiceAlone(t *testing.T) {
	l := newLane(t)
	l.up(t)
	app, worker := l.pid(t, "app"), l.pid(t, "worker")

	require.NoError(t, syscall.Kill(app, syscall.SIGKILL))
	require.Eventually(t, func() bool {
		now := l.pid(t, "app")
		return now != 0 && now != app
	}, time.Minute, 500*time.Millisecond, "launchd did not start app again after a kill -9")
	assert.Equal(t, worker, l.pid(t, "worker"), "worker was restarted with app")
}

// A service starts though the logs' directory was root's alone, as the
// scheduled jobs that init installs first made it up to 0.31.0: launchd opens
// the service's log as the service's user, and ends it with EX_CONFIG when it
// cannot reach it.
func TestLaunchdStartsAServiceWhoseLogDirectoryWasClosed(t *testing.T) {
	l := newLane(t)
	require.NoError(t, os.MkdirAll(l.paths.VarDir, 0o755)) //nolint:gosec // every service user walks through it
	require.NoError(t, os.Mkdir(l.paths.LogsDir(), 0o700))
	job := filepath.Join(l.paths.LogsDir(), "job.log")
	require.NoError(t, os.WriteFile(job, nil, 0o644)) //nolint:gosec // as launchd creates a job's log

	l.up(t)

	assert.Contains(t, l.log(t, "app"), "started")
	info, err := os.Stat(job)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "a job's log was opened to everyone")
}

// Status runs a running service's tcp check against the port it listens on
// and reads it healthy, and a stopped one's not at all (#737).
func TestLaunchdStatusRunsAServicesChecks(t *testing.T) {
	l := newLane(t)
	l.up(t)
	assert.Equal(t, ports.HealthHealthy, l.state(t, "app").Health)
	assert.Equal(t, ports.HealthHealthy, l.state(t, "worker").Health)

	require.NoError(t, l.rt.Stop(context.Background(), l.cfg, []string{"worker"}, 30*time.Second))
	assert.Equal(t, ports.HealthUnknown, l.state(t, "worker").Health)
}

// After Stop, a bootstrap of the plist, as at boot, does not start the
// service, and Start does (decisions 20 and 28). Status says stopped, not
// absent.
func TestLaunchdStopSurvivesABootstrapAsAtBoot(t *testing.T) {
	l := newLane(t)
	l.up(t)
	ctx := context.Background()
	plist := filepath.Join(launchd.DaemonDir, l.label("app")+".plist")
	require.FileExists(t, plist, "app reads no secret and depends on nothing, so boot loads it")

	require.NoError(t, l.rt.Stop(ctx, l.cfg, []string{"app"}, 30*time.Second))
	assert.Equal(t, "stopped", l.state(t, "app").Status, "a stopped service read as absent")

	// Boot skips a label listed disabled, which is what holds the stop
	// across a reboot (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, M1).
	overrides, err := launchctl("print-disabled", "system")
	require.NoError(t, err)
	assert.Contains(t, overrides, `"`+l.label("app")+`" => disabled`, "Stop left the label enabled")

	// launchd refuses the bootstrap of a disabled label. Start loads this
	// same plist below, so a refusal here is the label's, not the plist's.
	out, err := launchctl("bootstrap", "system", plist)
	t.Logf("bootstrap of a stopped service's plist: %v %s", err, out)
	time.Sleep(3 * time.Second)
	assert.Zero(t, l.pid(t, "app"), "a bootstrap, as at boot, started a stopped service")

	require.NoError(t, l.rt.Start(ctx, l.cfg, []string{"app"}))
	require.Eventually(t, func() bool { return l.pid(t, "app") != 0 }, time.Minute, 500*time.Millisecond,
		"Start did not start the stopped service from the same plist")
}

// `morzer start` is an apply: an Up after Stop enables the labels the stop
// disabled and starts them, and leaves a label the operator disabled before
// the stop as it is (#775).
func TestLaunchdAnUpAfterStopStartsWhatTheStopDisabled(t *testing.T) {
	l := newLane(t)
	l.up(t)
	ctx := context.Background()
	_, err := launchctl("disable", "system/"+l.label("worker"))
	require.NoError(t, err)
	require.NoError(t, l.rt.Stop(ctx, l.cfg, nil, 30*time.Second))

	require.NoError(t, l.rt.Up(ctx, l.cfg, ports.UpOptions{Wait: true, WaitTimeout: 2 * time.Minute}))
	assert.NotZero(t, l.pid(t, "app"), "Up did not start what the stop disabled")
	assert.Zero(t, l.pid(t, "worker"), "Up started a service the operator disabled")
	overrides, err := launchctl("print-disabled", "system")
	require.NoError(t, err)
	assert.Contains(t, overrides, `"`+l.label("worker")+`" => disabled`)
	assert.NotContains(t, overrides, `"`+l.label("app")+`" => disabled`)
}

// An update that changes one service leaves the other running, on the same
// pid (#529).
func TestLaunchdUpdateRestartsOnlyWhatChanged(t *testing.T) {
	l := newLane(t)
	l.up(t)
	app, worker := l.pid(t, "app"), l.pid(t, "worker")

	l.cfg.Env = map[string]string{"LANE_VALUE": "changed"}
	l.up(t)
	assert.Equal(t, app, l.pid(t, "app"), "app was restarted, and nothing of it changed")
	assert.NotEqual(t, worker, l.pid(t, "worker"), "worker's value changed and it was not restarted")
	assert.Contains(t, l.log(t, "worker"), "started value=changed")
}

// Start loads the plist on disk without rendering it again, so a value changed
// since Up is not what comes back (decision 20; the start-keeps-values
// battery reads it through Exec, which launchd has not).
func TestLaunchdStartKeepsTheValuesAServiceWasCreatedWith(t *testing.T) {
	l := newLane(t)
	ctx := context.Background()
	l.cfg.Env = map[string]string{"LANE_VALUE": "before"}
	l.up(t)

	changed := l.cfg
	changed.Env = map[string]string{"LANE_VALUE": "after"}
	require.NoError(t, l.rt.Stop(ctx, changed, nil, 30*time.Second))
	require.NoError(t, l.rt.Start(ctx, changed, nil))
	require.Eventually(t, func() bool {
		return strings.Count(l.log(t, "worker"), "started value=before") == 2
	}, time.Minute, 500*time.Millisecond, "worker did not start again: %s", l.log(t, "worker"))
	assert.NotContains(t, l.log(t, "worker"), "value=after", "Start applied a value the service was not created with")
}

// log is what service wrote, through the port.
func (l *lane) log(t *testing.T, service string) string {
	t.Helper()
	r, err := l.rt.Logs(context.Background(), l.cfg, ports.LogOptions{Services: []string{service}})
	require.NoError(t, err)
	defer func() { _ = r.Close() }()
	body, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(body)
}

// Logs refuses a request for instants with a reason, and answers without it
// (decision 24).
func TestLaunchdLogsRefuseInstantsAndAnswerWithout(t *testing.T) {
	l := newLane(t)
	l.up(t)
	_, err := l.rt.Logs(context.Background(), l.cfg, ports.LogOptions{Timestamps: true})
	require.ErrorIs(t, err, domain.ErrUnsupported)
	assert.Contains(t, err.Error(), "no instant")
	assert.Contains(t, l.log(t, "app"), "started")
}

// A program directory another user can write is refused before a plist is
// written (§5.3).
func TestLaunchdRefusesAProgramDirectoryOthersCanWrite(t *testing.T) {
	l := newLane(t)
	require.NoError(t, os.MkdirAll(l.paths.OptDir, 0o755))
	require.NoError(t, os.Chmod(l.paths.OptDir, 0o777)) //nolint:gosec // the condition under test

	err := l.rt.Up(context.Background(), l.cfg, ports.UpOptions{Wait: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "writable by every user")
	for _, service := range []string{"app", "worker"} {
		assert.NoFileExists(t, filepath.Join(launchd.DaemonDir, l.label(service)+".plist"))
		left, _ := filepath.Glob(filepath.Join(l.paths.VarDir, "launchd", l.label(service)+"*"))
		assert.Empty(t, left, "a plist was written for %s", service)
	}
}

// A missing user and group are created; removing the installation leaves no
// plist, record, created identity or disabled label behind, and never
// removes an identity the host had (decision 19). Its logs are under the
// installation's own directory, which `installation remove` deletes.
func TestLaunchdRemoveLeavesNothingOnTheHost(t *testing.T) {
	l := newLane(t)
	l.up(t)
	ctx := context.Background()
	_, err := dscl("-read", "/Users/"+l.user)
	require.NoError(t, err, "the adapter did not create app's user")
	_, err = dscl("-read", "/Groups/"+l.user)
	require.NoError(t, err, "the adapter did not create app's group")
	logs, err := filepath.Glob(filepath.Join(l.paths.VarDir, "logs", "*"))
	require.NoError(t, err)
	require.NotEmpty(t, logs, "the services wrote no log under the installation's own directory")

	require.NoError(t, l.rt.Down(ctx, l.cfg, ports.DownOptions{}))
	assert.Contains(t, l.log(t, "app"), "started", "a service taken down leaves its log to read")
	require.NoError(t, l.rt.ReleaseHost(ctx, l.product))

	for _, service := range []string{"app", "worker", "migrate"} {
		assert.NoFileExists(t, filepath.Join(launchd.DaemonDir, l.label(service)+".plist"))
		out, _ := launchctl("print", "system/"+l.label(service))
		assert.NotContains(t, out, "state =", "launchd still has %s", service)
	}
	left, err := filepath.Glob(filepath.Join(l.paths.VarDir, "launchd", "*"))
	require.NoError(t, err)
	assert.Empty(t, left, "Down left plists or records behind")
	// launchd keeps a label it was told to enable listed `=> enabled`, and no
	// launchctl verb takes the entry away (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, the disabled
	// flag). What must not outlive the installation is a disabled one, which
	// would keep a later installation of the same name down.
	overrides, err := launchctl("print-disabled", "system")
	require.NoError(t, err)
	for _, service := range []string{"app", "worker", "migrate"} {
		assert.NotContains(t, overrides, `"`+l.label(service)+`" => disabled`,
			"a disabled override outlived the installation")
	}
	_, err = dscl("-read", "/Users/"+l.user)
	assert.Error(t, err, "the created user outlived the installation")
	_, err = dscl("-read", "/Groups/"+l.user)
	assert.Error(t, err, "the created group outlived the installation")
	_, err = dscl("-read", "/Users/daemon")
	assert.NoError(t, err, "removing the installation removed a user the host had")
}

func dscl(args ...string) (string, error) {
	out, err := infraexec.New().Run(context.Background(), infraexec.Command{
		Argv: append([]string{"/usr/bin/dscl", "."}, args...), Timeout: 30 * time.Second, CaptureOutput: true,
	})
	return out.Stdout, err
}

// Another installation of the product, under a root of its own, as a tree
// under --root beside the machine's is, keeps the labels launchd holds for the
// first: its Up is refused naming the first's tree, a job loaded from the
// first's directory says so in its path, and its Down leaves the first's jobs
// running (#857).
func TestLaunchdAnInstallationLeavesAnothersJobsAlone(t *testing.T) {
	ctx := context.Background()
	first := newLane(t)
	first.up(t)
	app, worker := first.pid(t, "app"), first.pid(t, "worker")
	props, loaded, err := lctl.New(infraexec.New(), lctl.Path).Print(ctx, first.label("worker"))
	require.NoError(t, err)
	require.True(t, loaded)
	loadedFrom, err := os.Stat(props["path"])
	require.NoError(t, err, "launchd does not say which plist a job was loaded from")
	written, err := os.Stat(filepath.Join(first.paths.VarDir, "launchd", first.label("worker")+".plist"))
	require.NoError(t, err)
	assert.True(t, os.SameFile(loadedFrom, written), "launchd says worker was loaded from %s", props["path"])

	second := laneOf(t, first.product)
	// A Mac runs a product from one tree only, so the second is refused
	// before it is created (#872); its own jobs refuse the first nothing.
	err = second.rt.ProbeTrees(ctx, second.paths)
	require.ErrorIs(t, err, domain.ErrPreflight)
	assert.Equal(t, "launchd runs "+first.label("app")+" for the installation of "+first.product+" under "+
		first.paths.Root()+", and a host runs "+first.product+" from one tree only", domain.AsError(err).Message)
	require.NoError(t, first.rt.ProbeTrees(ctx, first.paths))
	err = second.rt.Up(ctx, second.cfg, ports.UpOptions{Wait: true, WaitTimeout: time.Minute})
	require.Error(t, err)
	assert.Equal(t, "launchd holds "+first.label("app")+" for the installation of "+first.product+" under "+
		first.paths.Root()+", and this installation would replace it", domain.AsError(err).Message)
	require.NoError(t, second.rt.Down(ctx, second.cfg, ports.DownOptions{}))
	assert.Equal(t, app, first.pid(t, "app"), "the second installation's removal touched the first's app")
	assert.Equal(t, worker, first.pid(t, "worker"), "the second installation's removal touched the first's worker")
	assert.FileExists(t, filepath.Join(launchd.DaemonDir, first.label("app")+".plist"))
	require.NoError(t, second.rt.ReleaseHost(ctx, second.product))
	_, err = dscl("-read", "/Users/"+first.user)
	require.NoError(t, err, "the second installation's removal deleted the user the first's app runs as")
	_, err = dscl("-read", "/Groups/"+first.user)
	require.NoError(t, err, "the second installation's removal deleted the group the first's app runs as")
	assert.Equal(t, app, first.pid(t, "app"))
}
