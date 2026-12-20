//go:build !windows

package scm

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/scm/runner"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

var ctx = context.Background()

// passing answers every check as passed.
type passing struct{}

func (passing) WaitReady(_ context.Context, specs []ports.CheckSpec) ([]ports.HealthResult, error) {
	out := make([]ports.HealthResult, len(specs))
	for i, s := range specs {
		out[i] = ports.HealthResult{Name: s.Check.Name, OK: true}
	}
	return out, nil
}

func (p passing) CheckOnce(ctx context.Context, specs []ports.CheckSpec) ([]ports.HealthResult, error) {
	return p.WaitReady(ctx, specs)
}

const serviceFile = `services:
  killswitch:
    program: {release: bin/killswitch.exe}
    user: LocalSystem
    restart: always
  app:
    program: {release: bin/app.exe}
    depends_on: [killswitch]
    stop_timeout: 30s
    health:
      - type: tcp
        address: 127.0.0.1:1080
  migrate:
    program: {release: bin/app.exe}
    args: [migrate]
    oneshot: true
`

type rig struct {
	r     *Runtime
	f     *fakeSCM
	paths domain.Paths
	cfg   ports.RuntimeConfig
	sum   string
}

// newRig is the "demo" installation on a fake SCM, its release at 1.0.0.
// Off Windows alone: there a tree under the user's profile is one the
// payload guard refuses, and test/scm runs the adapter against SCM itself.
func newRig(t *testing.T) *rig {
	t.Helper()
	root := t.TempDir()
	paths := domain.PathsUnder(root, "demo")
	f := newFakeSCM()
	r := New(WithHost(paths, passing{}))
	r.host = f
	r.poll, r.grace = time.Millisecond, 50*time.Millisecond
	h := &rig{r: r, f: f, paths: paths, sum: "aaaa"}
	self := filepath.Join(root, "morzer.exe")
	require.NoError(t, os.WriteFile(self, []byte("morzer"), 0o755))
	r.self = func() (program, error) { return program{path: self, sum: h.sum}, nil }
	dir := paths.ReleaseDir("1.0.0")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "bin"), 0o755))
	for _, name := range []string{"bin/killswitch.exe", "bin/app.exe"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(name), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "services.yaml"), []byte(serviceFile), 0o644))
	h.cfg = ports.RuntimeConfig{
		Product: "demo", WorkingDir: dir, Files: []string{filepath.Join(dir, "services.yaml")},
		EnvFiles: map[string]string{"app": filepath.Join(paths.RunDir, "env", "app.env")},
	}
	return h
}

func (h *rig) up(t *testing.T) []string {
	t.Helper()
	require.NoError(t, h.r.Up(ctx, h.cfg, ports.UpOptions{RemoveOrphans: true}))
	return h.f.took()
}

func (h *rig) definition(t *testing.T, service string) runner.Definition {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(h.paths.VarDir, "scm", service+".json"))
	require.NoError(t, err)
	var d runner.Definition
	require.NoError(t, json.Unmarshal(data, &d))
	return d
}

// An Up registers each service to run the runner's copy on its definition,
// as its own virtual account unless it names LocalSystem, starting at boot
// only when it depends on nothing and reads no secret; joins each virtual
// account to the installation's group; gives each log folder to the
// service's and its runs' accounts; and registers no one-shot task. A second
// Up changes nothing.
func TestUpRegistersEachService(t *testing.T) {
	h := newRig(t)
	calls := h.up(t)
	app, ks := serviceSID("Morzer.demo.app"), serviceSID("Morzer.demo.killswitch")
	assert.Equal(t, []string{
		"Create Morzer.demo.killswitch", "Start Morzer.demo.killswitch",
		"Create Morzer.demo.app", "Group Morzer.demo", "Join " + app, "Start Morzer.demo.app",
	}, calls)
	assert.NotContains(t, h.f.groups["Morzer.demo"], ks, "LocalSystem is no account to join")
	assert.Equal(t, map[string]string{filepath.Join(h.paths.VarDir, "scm"): "S-1-5-21-Morzer.demo"}, h.f.shown,
		"the runner checks its definition's folder, as its account")

	copyPath := filepath.Join(h.paths.VarDir, "scm", "bin", "aaaa", "morzer.exe")
	data, err := os.ReadFile(copyPath)
	require.NoError(t, err)
	assert.Equal(t, "morzer", string(data))

	appDef := filepath.Join(h.paths.VarDir, "scm", "app.json")
	c := h.f.services["Morzer.demo.app"].st.Config
	assert.Equal(t, config{Command: `"` + copyPath + `" __service-run "` + appDef + `"`, Start: startDemand,
		Restart: "on-failure"}, c)
	kc := h.f.services["Morzer.demo.killswitch"].st.Config
	assert.Equal(t, localSystem, kc.Account)
	assert.Equal(t, startAuto, kc.Start)
	assert.Equal(t, "always", kc.Restart)

	d := h.definition(t, "app")
	assert.Equal(t, "app", d.Service)
	assert.Equal(t, filepath.Join(h.paths.VarDir, "logs", "app", "app.log"), d.Log)
	assert.Equal(t, h.cfg.EnvFiles["app"], d.EnvFile)
	assert.Equal(t, 30*time.Second, d.StopTimeout)
	assert.Equal(t, exitTimeOut, h.definition(t, "killswitch").StopTimeout, "the default, resolved")
	assert.NotEmpty(t, d.WorkingDir)
	assert.Equal(t, []string{app}, h.f.folders[filepath.Dir(d.Log)], "a run of app could write app's log")
	_, err = os.Stat(filepath.Join(h.paths.VarDir, "scm", "migrate.json"))
	assert.ErrorIs(t, err, os.ErrNotExist, "a task is registered for its run alone")

	assert.Empty(t, h.up(t))
}

// A manager of another version runs a copy of its own: the next Up
// registers each service again on it, restarting it (row 89).
func TestUpMovesEachServiceToTheManagersCopy(t *testing.T) {
	h := newRig(t)
	h.up(t)
	h.sum = "bbbb"
	calls := h.up(t)
	assert.Contains(t, calls, "Update Morzer.demo.app")
	assert.Contains(t, calls, "Stop Morzer.demo.app")
	assert.Contains(t, h.f.services["Morzer.demo.app"].st.Config.Command, filepath.Join("bbbb", "morzer.exe"))
}

// Stop disables each service and marks it, and the next Up enables it
// again; one an operator disabled is held, and Up leaves it as it is.
func TestStopHoldsUntilTheNextUp(t *testing.T) {
	h := newRig(t)
	h.up(t)
	require.NoError(t, h.r.Stop(ctx, h.cfg, []string{"app"}, 0))
	assert.Equal(t, startDisabled, h.f.services["Morzer.demo.app"].st.Config.Start)
	assert.Equal(t, stateStopped, h.f.services["Morzer.demo.app"].st.State)
	installed, err := h.r.manager(h.cfg).Installed(ctx)
	require.NoError(t, err)
	assert.False(t, installed[0].Held, "morzer's own stop holds nothing")

	h.f.took()
	h.up(t)
	assert.Equal(t, startDemand, h.f.services["Morzer.demo.app"].st.Config.Start)
	assert.Equal(t, stateRunning, h.f.services["Morzer.demo.app"].st.State)

	h.f.services["Morzer.demo.app"].st.Config.Start = startDisabled
	installed, err = h.r.manager(h.cfg).Installed(ctx)
	require.NoError(t, err)
	assert.True(t, installed[0].Held, "an operator's")
}

// Down stops and deletes every service, takes each account out of the group,
// and removes the definitions and the copies of morzer.exe they ran, which
// nothing runs once no service is left; SCM may hold a deleted service a
// while.
func TestDownRemovesEverything(t *testing.T) {
	h := newRig(t)
	h.up(t)
	require.DirExists(t, binDir(h.paths), "Up wrote the copy the services run")
	h.f.lingers = 3
	require.NoError(t, h.r.Down(ctx, h.cfg, ports.DownOptions{}))
	assert.Empty(t, h.f.services)
	assert.Empty(t, h.f.groups["Morzer.demo"])
	entries, err := os.ReadDir(filepath.Join(h.paths.VarDir, "scm"))
	require.NoError(t, err)
	assert.Empty(t, entries)
}

// A run is a service of its own, as its own account, which reads what the
// service reads: its streams come back apart, its code is the program's, and
// nothing of it is left; one a crashed run left is removed first (p6#11, p6#12).
func TestRunOneShotRunsAServiceOfItsOwn(t *testing.T) {
	h := newRig(t)
	h.f.task = fakeTask{stdout: "migrated\n", stderr: "a warning\n", win32: errServiceSpecific, specific: 3}
	h.f.services["Morzer.demo.migrate.run"] = &fakeService{st: status{State: stateRunning}, deleted: -1}
	res, err := h.r.RunOneShot(ctx, h.cfg, "migrate", ports.RunOptions{Env: map[string]string{"X": "1"}})
	require.NoError(t, err)
	assert.Equal(t, 3, res.ExitCode)
	assert.Equal(t, "migrated", res.Stdout)
	assert.Equal(t, "a warning", res.Stderr)
	assert.Equal(t, "migrated\na warning", res.Output)

	calls := h.f.took()
	run := "Morzer.demo.migrate.run"
	assert.Equal(t, []string{"Stop " + run, "Delete " + run, "Create " + run, "Group Morzer.demo",
		"Join " + serviceSID(run), "Start " + run, "Leave " + serviceSID(run), "Delete " + run}, calls)
	assert.Empty(t, h.f.services)
	entries, err := os.ReadDir(filepath.Join(h.paths.VarDir, "logs", "migrate.run"))
	require.NoError(t, err)
	assert.Empty(t, entries)
}

// A run the runner ended before the program ran is not a run that failed.
func TestRunOneShotRefusesWhatSCMCouldNotRun(t *testing.T) {
	h := newRig(t)
	h.f.task = fakeTask{win32: 1610}
	_, err := h.r.RunOneShot(ctx, h.cfg, "migrate", ports.RunOptions{})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "Windows error 1610")
}

// A run past its timeout is stopped, and keeps what it wrote.
func TestRunOneShotIsBounded(t *testing.T) {
	h := newRig(t)
	h.f.task = fakeTask{hangs: true}
	_, err := h.r.RunOneShot(ctx, h.cfg, "migrate", ports.RunOptions{Timeout: 20 * time.Millisecond})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "did not finish within")
	assert.Empty(t, h.f.services, "stopped and deleted")
}

// A service file under scm names no user but LocalSystem, no group, and no
// program but an .exe, refused on any host before anything is registered.
func TestWhatSCMCannotRunIsRefused(t *testing.T) {
	h := newRig(t)
	file := filepath.Join(t.TempDir(), "services.yaml")
	require.NoError(t, os.WriteFile(file, []byte(`services:
  app:
    program: {release: bin/app.exe}
    user: _app
    group: staff
  script:
    program: {release: bin/run.sh}
`), 0o644))
	cfg := h.cfg
	cfg.Files = []string{file}
	_, err := h.r.Validate(ctx, cfg)
	require.Error(t, err)
	msg := domain.AsError(err).Message
	assert.Contains(t, msg, `service "app" runs as user "_app"`)
	assert.Contains(t, msg, `NT SERVICE\Morzer.<installation>.app`)
	assert.Contains(t, msg, `names group "staff"`)
	assert.Contains(t, msg, `service "script" runs "bin/run.sh", and under scm a program is an .exe`)
}

// A secret its services name is read by their accounts and their runs'; one
// naming none by the installation's group.
func TestSecretReaders(t *testing.T) {
	h := newRig(t)
	got, err := h.r.SecretReaders(ctx, "demo", []string{"app"})
	require.NoError(t, err)
	assert.Equal(t, []string{serviceSID("Morzer.demo.app"), serviceSID("Morzer.demo.app.run")}, got)
	got, err = h.r.SecretReaders(ctx, "demo", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"S-1-5-21-Morzer.demo"}, got)
	require.NoError(t, h.r.ReleaseHost(ctx, "demo"))
	assert.Empty(t, h.f.groups)
}

// Status reads SCM's state and last exit code, in start order.
func TestStatusReadsSCM(t *testing.T) {
	h := newRig(t)
	h.up(t)
	ks := h.f.services["Morzer.demo.killswitch"]
	ks.st.State, ks.st.Win32, ks.st.Specific = stateStopped, errServiceSpecific, 2
	states, err := h.r.Status(ctx, h.cfg)
	require.NoError(t, err)
	require.Len(t, states, 2)
	assert.Equal(t, "killswitch", states[0].Name)
	assert.Equal(t, ports.StateExited, states[0].State)
	assert.Equal(t, 2, states[0].ExitCode)
	assert.Equal(t, ports.StateRunning, states[1].State)
	assert.Equal(t, ports.HealthHealthy, states[1].Health)
}

// Prune removes the runner copies no registration names.
func TestCollectRemovesOldRunnerCopies(t *testing.T) {
	h := newRig(t)
	h.up(t)
	h.sum = "bbbb"
	h.up(t)
	require.NoError(t, h.r.CollectPayloads(ctx, nil))
	entries, err := os.ReadDir(filepath.Join(h.paths.VarDir, "scm", "bin"))
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "bbbb", entries[0].Name())
}

// Off Windows the adapter reads a release's files and drives nothing.
func TestOffWindowsItReadsFilesAlone(t *testing.T) {
	r := New()
	h := newRig(t)
	_, err := r.Validate(ctx, h.cfg)
	require.NoError(t, err)
	err = r.Up(ctx, h.cfg, ports.UpOptions{})
	require.ErrorIs(t, err, domain.ErrUnsupported)
}

// A service an operator disabled stays disabled when its registration is
// written again, as a manager of another version writes it, and keeps
// running the copy it started from, which prune does not take away from it.
func TestARegistrationWrittenAgainKeepsAnOperatorsHold(t *testing.T) {
	h := newRig(t)
	h.up(t)
	app := h.f.services["Morzer.demo.app"]
	app.st.Config.Start = startDisabled // sc config ... start= disabled; it runs on
	h.sum = "bbbb"
	calls := h.up(t)
	assert.Contains(t, calls, "Update Morzer.demo.app", "moved to the new copy")
	assert.NotContains(t, calls, "Stop Morzer.demo.app", "held, so not restarted")
	assert.Equal(t, startDisabled, app.st.Config.Start, "the operator's hold was lifted")

	err := h.r.CollectPayloads(ctx, nil)
	require.Error(t, err, "app runs the old copy")
	assert.Contains(t, domain.AsError(err).Message, `"app"`)
	assert.DirExists(t, filepath.Join(h.paths.VarDir, "scm", "bin", "aaaa"))
}

// A service given an env file, as when a secret starts naming it, is written
// again to read it, and restarted.
func TestAnEnvFileGivenIsWrittenAndRestarts(t *testing.T) {
	h := newRig(t)
	h.up(t)
	env := filepath.Join(h.paths.RunDir, "env", "killswitch.env")
	h.cfg.EnvFiles = map[string]string{"app": h.cfg.EnvFiles["app"], "killswitch": env}
	calls := h.up(t)
	assert.Contains(t, calls, "Update Morzer.demo.killswitch")
	assert.Contains(t, calls, "Stop Morzer.demo.killswitch")
	assert.Equal(t, env, h.definition(t, "killswitch").EnvFile)
}

// An operator's change to what SCM runs is drift, as an edit of the
// definition is; a service they disabled is not, which scm.held reports
// (row 26).
func TestDriftReadsTheRegistration(t *testing.T) {
	h := newRig(t)
	h.up(t)
	drifted := func() []string {
		defs, err := h.r.DefinitionDrift(ctx, h.cfg)
		require.NoError(t, err)
		var out []string
		for _, d := range defs {
			if len(d.Running) != 1 || d.Running[0] != d.Declared {
				out = append(out, d.Service)
			}
		}
		return out
	}
	assert.Empty(t, drifted())

	h.f.services["Morzer.demo.app"].st.Config.Start = startDisabled
	assert.Empty(t, drifted(), "a hold is not drift")
	h.f.services["Morzer.demo.app"].st.Config.Command = `C:\elsewhere.exe`
	h.f.services["Morzer.demo.killswitch"].st.Config.Account = `.\someone`
	assert.Equal(t, []string{"killswitch", "app"}, drifted())
}

// A service that stops as it starts fails the Up with SCM's code, and what
// depends on it is not started: SCM accepting a start is not the program
// running (review of #832).
func TestUpWaitsForAServiceToRun(t *testing.T) {
	h := newRig(t)
	h.f.fails["Morzer.demo.killswitch"] = 2
	err := h.r.Up(ctx, h.cfg, ports.UpOptions{})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "service Morzer.demo.killswitch stopped as it started, Windows error 2")
	assert.NotContains(t, h.f.took(), "Start Morzer.demo.app")
}

// A registration an operator changed and started is not what Write started:
// the next Up writes it again and restarts it.
func TestAnOperatorsRegistrationIsRestartedAway(t *testing.T) {
	h := newRig(t)
	h.up(t)
	app := h.f.services["Morzer.demo.app"]
	app.st.Config.Command, app.st.PID = `C:\elsewhere.exe`, 999 // sc config, then sc start
	calls := h.up(t)
	assert.Contains(t, calls, "Update Morzer.demo.app")
	assert.Contains(t, calls, "Stop Morzer.demo.app", "the operator's program was left running")
}

// A start type changed alone leaves what runs, and the account an operator
// set, as they are.
func TestStopChangesTheStartTypeAlone(t *testing.T) {
	h := newRig(t)
	h.up(t)
	app := h.f.services["Morzer.demo.app"]
	app.st.Config.Account = `.\someone`
	require.NoError(t, h.r.Stop(ctx, h.cfg, []string{"app"}, 0))
	assert.Equal(t, `.\someone`, app.st.Config.Account)
	assert.Equal(t, startDisabled, app.st.Config.Start)
}

// A disable that failed leaves no mark, so a later disable of the operator's
// is not read as morzer's.
func TestAFailedStopLeavesNoMark(t *testing.T) {
	h := newRig(t)
	h.up(t)
	h.f.refuse["SetStart Morzer.demo.app"] = errors.New("access denied")
	require.Error(t, h.r.Stop(ctx, h.cfg, []string{"app"}, 0))
	assert.False(t, h.f.services["Morzer.demo.app"].st.Config.Stopped)
}

// Morzer's stop marks its disable in SCM, in the call that disables the
// service, and nowhere else, so the two cannot part; the next Up takes both
// away together (row 107).
func TestStopMarksItsDisableInSCMAlone(t *testing.T) {
	h := newRig(t)
	h.up(t)
	h.f.took()
	recordPath := filepath.Join(h.paths.VarDir, "scm", "app.record.json")
	before, err := os.ReadFile(recordPath)
	require.NoError(t, err)
	require.NoError(t, h.r.Stop(ctx, h.cfg, []string{"app"}, 0))
	app := h.f.services["Morzer.demo.app"]
	assert.Equal(t, startDisabled, app.st.Config.Start)
	assert.True(t, app.st.Config.Stopped)
	assert.Equal(t, 1, strings.Count(strings.Join(h.f.took(), ","), "SetStart Morzer.demo.app"), "one call disables and marks")
	after, err := os.ReadFile(recordPath)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "the stop wrote a mark of its own to the record")

	h.up(t)
	assert.Equal(t, startDemand, app.st.Config.Start)
	assert.False(t, app.st.Config.Stopped)
}

// A service an operator disabled before morzer's stop is not marked by it:
// the hold stays theirs through the stop and the Up after it.
func TestAStopLeavesAnOperatorsDisableTheirs(t *testing.T) {
	h := newRig(t)
	h.up(t)
	app := h.f.services["Morzer.demo.app"]
	app.st.Config.Start = startDisabled
	require.NoError(t, h.r.Stop(ctx, h.cfg, []string{"app"}, 0))
	assert.False(t, app.st.Config.Stopped, "morzer's stop marked the operator's disable")
	h.up(t)
	assert.Equal(t, startDisabled, app.st.Config.Start)
}

// An Up of other services leaves the mark of one morzer's stop disabled, so
// a later Up still enables it.
func TestAnUpOfOtherServicesKeepsMorzersMark(t *testing.T) {
	h := newRig(t)
	h.up(t)
	require.NoError(t, h.r.Stop(ctx, h.cfg, nil, 0))
	file := filepath.Join(h.cfg.WorkingDir, "services.yaml")
	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(serviceFile,
		"    restart: always\n", "    restart: always\n    args: [--new]\n", 1)), 0o644))
	require.NoError(t, h.r.Up(ctx, h.cfg, ports.UpOptions{Services: []string{"killswitch"}}))
	app := h.f.services["Morzer.demo.app"]
	assert.True(t, app.st.Config.Stopped, "the mark went with the rewrite")
	h.up(t)
	assert.Equal(t, startDemand, app.st.Config.Start)
}

// An account out of the installation's group, as when the group was made
// again, is put back, and its service restarted to take it.
func TestUpPutsAnAccountBackInTheGroup(t *testing.T) {
	h := newRig(t)
	h.up(t)
	delete(h.f.groups["Morzer.demo"], serviceSID("Morzer.demo.app"))
	// A group made again has a SID of its own, which the definitions'
	// folder does not grant: the runner could not read its access list.
	dir := filepath.Join(h.paths.VarDir, "scm")
	h.f.shown[dir] = "S-1-5-21-a-group-deleted-since"
	calls := h.up(t)
	assert.Contains(t, calls, "Join "+serviceSID("Morzer.demo.app"))
	assert.Contains(t, calls, "Stop Morzer.demo.app", "its process runs without the group")
	assert.NotContains(t, calls, "Stop Morzer.demo.killswitch")
	assert.Equal(t, "S-1-5-21-Morzer.demo", h.f.shown[dir], "the folder still grants the group deleted")
}

// Down removes a task's run a manager that stopped mid-run left, and the
// files a removal before it could not.
func TestDownLeavesNoRunAndNoFile(t *testing.T) {
	h := newRig(t)
	h.up(t)
	h.f.services["Morzer.demo.migrate.run"] = &fakeService{st: status{State: stateRunning}, deleted: -1}
	// A removal that deleted the services and could not remove their files.
	for name := range h.f.services {
		if name != "Morzer.demo.migrate.run" {
			delete(h.f.services, name)
		}
	}
	require.NoError(t, h.r.Down(ctx, h.cfg, ports.DownOptions{}))
	assert.Empty(t, h.f.services)
	left, err := filepath.Glob(filepath.Join(h.paths.VarDir, "scm", "*.json"))
	require.NoError(t, err)
	assert.Empty(t, left)
}

// A run whose service could not be removed is not a run that succeeded; one
// stopped through SCM did not finish.
func TestRunOneShotReportsWhatTheRunLeftAndAStop(t *testing.T) {
	h := newRig(t)
	h.f.task = fakeTask{win32: errOperationAborted}
	h.f.refuse["Delete Morzer.demo.migrate.run"] = errors.New("access denied")
	_, err := h.r.RunOneShot(ctx, h.cfg, "migrate", ports.RunOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "access denied", "a run stopped before it finished hid what it left")

	h = newRig(t)
	h.f.task = fakeTask{win32: errServiceSpecific, specific: 2}
	h.f.refuse["Delete Morzer.demo.migrate.run"] = errors.New("access denied")
	out, err := h.r.RunOneShot(ctx, h.cfg, "migrate", ports.RunOptions{})
	require.NoError(t, err, "a run that finished is reported as it finished, its leftovers the next run's")
	assert.Equal(t, 2, out.ExitCode)
	_, err = h.r.RunOneShot(ctx, h.cfg, "migrate", ports.RunOptions{})
	require.Error(t, err, "the next run started over what the last left")
	assert.Contains(t, err.Error(), "access denied")

	h = newRig(t)
	h.f.task = fakeTask{win32: errOperationAborted}
	_, err = h.r.RunOneShot(ctx, h.cfg, "migrate", ports.RunOptions{})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "was stopped through SCM before it finished")
}

// A service that leaves LocalSystem for an account of its own is registered
// under that account before its new definition is written: one SCM starts
// between the two runs the old definition with less, never the new one with
// LocalSystem's.
func TestAnAccountGivenUpIsRegisteredBeforeItsDefinition(t *testing.T) {
	h := newRig(t)
	h.up(t)
	before := h.definition(t, "killswitch")
	file := filepath.Join(h.cfg.WorkingDir, "services.yaml")
	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(serviceFile,
		"    user: LocalSystem\n", "    args: [--new]\n", 1)), 0o644))
	h.f.refuse["Update Morzer.demo.killswitch"] = errors.New("access denied")
	require.Error(t, h.r.Up(ctx, h.cfg, ports.UpOptions{}))
	assert.Equal(t, before, h.definition(t, "killswitch"), "the definition changed before SCM had the account to run it")
}

// A start cut short leaves no record of what started: the next Up starts it
// again and waits for it, rather than read a start-pending service as one
// running what it was given.
func TestAStartCutShortLeavesNothingLoaded(t *testing.T) {
	h := newRig(t)
	h.up(t)
	app := h.f.services["Morzer.demo.app"]
	app.st.State = stateStopped
	h.f.pending["Morzer.demo.app"] = true
	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	require.Error(t, h.r.Up(short, h.cfg, ports.UpOptions{}))
	assert.Empty(t, h.r.manager(h.cfg).read("app").Loaded)
}

// A process that started before its group was made again is restarted even
// when its account is in the group made since, as when the Up that put it
// there stopped before it recorded the restart owed.
func TestAGroupMadeAgainRestartsWhatJoinedTheOneBefore(t *testing.T) {
	h := newRig(t)
	h.up(t)
	m := h.r.manager(h.cfg)
	r := m.read("app")
	require.Equal(t, "S-1-5-21-Morzer.demo", r.Group)
	r.Group = "S-1-5-21-a-group-deleted-since"
	require.NoError(t, m.write("app", r))
	calls := h.up(t)
	assert.Contains(t, calls, "Stop Morzer.demo.app", "its process runs with the group deleted")
	assert.Equal(t, "S-1-5-21-Morzer.demo", m.read("app").Group)
}

// A runner SCM started as LocalSystem before the account changed, and that
// has not read its definition yet, is waited out before the definition is
// replaced, by every Up that writes it: changing the registration does not
// change a process's account.
func TestARunnerOfTheAccountGivenUpIsWaitedOutBeforeTheDefinitionChanges(t *testing.T) {
	h := newRig(t)
	h.up(t)
	before := h.definition(t, "killswitch")
	file := filepath.Join(h.cfg.WorkingDir, "services.yaml")
	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(serviceFile,
		"    user: LocalSystem\n", "    args: [--new]\n", 1)), 0o644))
	ks := h.f.services["Morzer.demo.killswitch"]
	ks.st.State = stateStarting // a runner SCM started as LocalSystem, its definition not read yet
	for range 2 {               // and again, once SCM has the account the first Up gave it
		short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		require.Error(t, h.r.Up(short, h.cfg, ports.UpOptions{}))
		cancel()
		assert.Equal(t, before, h.definition(t, "killswitch"), "the runner can read the definition written since")
	}
	assert.Empty(t, ks.st.Config.Account, "SCM was not given the account first")
}

// A held service whose account changes is written, and left running as the
// operator left it.
func TestAnAccountChangeLeavesAHeldServiceRunning(t *testing.T) {
	h := newRig(t)
	h.up(t)
	h.f.services["Morzer.demo.killswitch"].st.Config.Start = startDisabled // sc config start= disabled
	file := filepath.Join(h.cfg.WorkingDir, "services.yaml")
	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(serviceFile,
		"    user: LocalSystem\n", "", 1)), 0o644))
	calls := h.up(t)
	assert.Contains(t, calls, "Update Morzer.demo.killswitch")
	assert.NotContains(t, calls, "Stop Morzer.demo.killswitch")
	assert.Equal(t, stateRunning, h.f.services["Morzer.demo.killswitch"].st.State)
}

// A run cancelled before its service starts does not start it.
func TestRunOneShotCancelledStartsNothing(t *testing.T) {
	h := newRig(t)
	done, cancel := context.WithCancel(ctx)
	cancel()
	_, err := h.r.RunOneShot(done, h.cfg, "migrate", ports.RunOptions{})
	require.Error(t, err)
	assert.NotContains(t, h.f.took(), "Start Morzer.demo.migrate.run")
}

// A run out of time whose service will not stop fails with the stop's
// error, not the timeout alone.
func TestRunOneShotReportsAStopThatFailed(t *testing.T) {
	h := newRig(t)
	h.f.task = fakeTask{hangs: true}
	h.f.refuse["Stop Morzer.demo.migrate.run"] = errors.New("the stop was refused")
	_, err := h.r.RunOneShot(ctx, h.cfg, "migrate", ports.RunOptions{Timeout: 20 * time.Millisecond})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "did not finish within")
	assert.Contains(t, err.Error(), "the stop was refused")
}

// A run's output is written by the run's account alone: the steady service
// of the same name cannot write what is read as the run's result.
func TestARunWritesItsOutputAlone(t *testing.T) {
	h := newRig(t)
	_, err := h.r.RunOneShot(ctx, h.cfg, "migrate", ports.RunOptions{})
	require.NoError(t, err)
	_, files := h.r.manager(h.cfg).runFiles("migrate")
	assert.Equal(t, []string{serviceSID("Morzer.demo.migrate.run")}, h.f.folders[filepath.Dir(files.Stdout)])
	assert.Equal(t, filepath.Dir(files.Stdout), filepath.Dir(files.Log))
}

// A hold an operator makes while a write waits out a starting runner is kept.
func TestAHoldMadeWhileARunnerStartsIsKept(t *testing.T) {
	h := newRig(t)
	h.up(t)
	app := h.f.services["Morzer.demo.app"]
	app.st.State = stateStarting
	// The write reads it starting, then waits; by then its runner runs,
	// and the operator has disabled it.
	h.duringTheWait("Morzer.demo.app", func(s *fakeService) { s.st.State, s.st.Config.Start = stateRunning, startDisabled })
	file := filepath.Join(h.cfg.WorkingDir, "services.yaml")
	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(serviceFile,
		"    stop_timeout: 30s\n", "    stop_timeout: 31s\n", 1)), 0o644))
	// The restart planned before the hold is not made: the service runs
	// on as the operator left it, and the Up stops there, saying why.
	err := h.r.Up(ctx, h.cfg, ports.UpOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "service app was disabled while this Up ran")
	assert.NotContains(t, h.f.took(), "Stop Morzer.demo.app", "the restart stopped what the operator holds")
	assert.Equal(t, stateRunning, app.st.State)
	assert.Equal(t, startDisabled, app.st.Config.Start, "the write lifted the operator's hold")
}

// An account put back in the group by an Up that stopped once it had joined
// still has its service restarted by the next.
func TestARestartOwedOutlivesAnUpStoppedAtTheJoin(t *testing.T) {
	h := newRig(t)
	h.up(t)
	sid := serviceSID("Morzer.demo.app")
	delete(h.f.groups["Morzer.demo"], sid)
	h.f.refuse["Join "+sid] = errors.New("the Up stopped here")
	require.Error(t, h.r.Up(ctx, h.cfg, ports.UpOptions{}))
	delete(h.f.refuse, "Join "+sid)
	calls := h.up(t)
	assert.Contains(t, calls, "Stop Morzer.demo.app", "its process runs without the group")
}

// A service SCM deleted while a write waited on it is no service settled: the
// write fails rather than record a registration SCM no longer has.
func TestAServiceDeletedDuringAWaitFailsTheWrite(t *testing.T) {
	h := newRig(t)
	h.up(t)
	h.f.services["Morzer.demo.app"].st.State = stateStarting
	h.duringTheWait("Morzer.demo.app", func(s *fakeService) { s.deleted = 0 })
	file := filepath.Join(h.cfg.WorkingDir, "services.yaml")
	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(serviceFile,
		"    stop_timeout: 30s\n", "    stop_timeout: 31s\n", 1)), 0o644))
	err := h.r.Up(ctx, h.cfg, ports.UpOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "SCM deleted service Morzer.demo.app as it was written")
}

// duringTheWait has then happen to service name as a write's wait first reads
// it: the write gives the service its log folder, reads it, then waits.
func (h *rig) duringTheWait(name string, then func(*fakeService)) {
	h.f.given[serviceSID(name)] = func() {
		h.f.queried[name] = func(*fakeService) { h.f.queried[name] = then }
	}
}

// A dependency held while the Up ran is left as it is, and what depends on
// it is not started beside it.
func TestADependencyHeldDuringAnUpHoldsItsDependants(t *testing.T) {
	h := newRig(t)
	h.up(t)
	ks, app := h.f.services["Morzer.demo.killswitch"], h.f.services["Morzer.demo.app"]
	ks.st.State, app.st.State = stateStopped, stateStopped
	file := filepath.Join(h.cfg.WorkingDir, "services.yaml")
	require.NoError(t, os.WriteFile(file, []byte(strings.Replace(serviceFile,
		"    restart: always\n", "    restart: always\n    args: [--new]\n", 1)), 0o644))
	h.duringTheWait("Morzer.demo.killswitch", func(s *fakeService) { s.st.Config.Start = startDisabled })
	require.Error(t, h.r.Up(ctx, h.cfg, ports.UpOptions{}))
	calls := h.f.took()
	assert.NotContains(t, calls, "Start Morzer.demo.killswitch")
	assert.NotContains(t, calls, "Start Morzer.demo.app", "app started beside a dependency that is held")
}

// Down takes away what a task's run left once SCM had deleted its service,
// folders the run made included, and nothing a link in it leads to.
func TestDownTakesWhatARunLeft(t *testing.T) {
	h := newRig(t)
	h.up(t)
	_, files := h.r.manager(h.cfg).runFiles("migrate")
	dir := filepath.Dir(files.Stdout)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "cache"), 0o700))
	for _, path := range []string{files.Stdout, files.Stderr, files.Log, filepath.Join(dir, "cache", "made")} {
		require.NoError(t, os.WriteFile(path, []byte("left"), 0o600))
	}
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "kept"), []byte("kept"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "link")))

	require.NoError(t, h.r.Down(ctx, h.cfg, ports.DownOptions{}))
	_, err := os.Lstat(dir)
	assert.ErrorIs(t, err, fs.ErrNotExist)
	assert.FileExists(t, filepath.Join(outside, "kept"), "Down followed a link out of the run's folder")
}

// scm.accounts fails while the installation's group is gone, or a service's
// own account is out of it, which apply puts back; a LocalSystem service
// joins no group (row 118).
func TestDoctorChecksTheAccountsInTheGroup(t *testing.T) {
	h := newRig(t)
	h.up(t)
	accounts := func() []string {
		for _, c := range h.r.HostChecks(h.cfg, false) {
			if c.ID == "scm.accounts" {
				assert.False(t, c.WarnOnly, "a service out of the group cannot read its secrets")
				_, problems, remedy := c.Run(ctx)
				if problems != nil {
					assert.Contains(t, remedy, "morzer apply")
				}
				return problems
			}
		}
		t.Fatal("no scm.accounts check")
		return nil
	}
	assert.Empty(t, accounts())

	delete(h.f.groups["Morzer.demo"], serviceSID("Morzer.demo.app"))
	assert.Equal(t, []string{"service app's account is not in the group Morzer.demo"}, accounts())

	delete(h.f.groups, "Morzer.demo")
	assert.Equal(t, []string{"the group Morzer.demo is gone, so services read no secret that names none"}, accounts())

	// While the installation is stopped, apply is refused: start is the way
	// back, and it puts the accounts back as apply does.
	for _, c := range h.r.HostChecks(h.cfg, true) {
		if c.ID == "scm.accounts" {
			_, _, remedy := c.Run(ctx)
			assert.Contains(t, remedy, "morzer start")
		}
	}

	// A group of the name morzer did not make is named as the refusal names
	// it, with its own remedy.
	h.f.groups["Morzer.demo"] = map[string]bool{}
	h.f.foreign = true
	for _, c := range h.r.HostChecks(h.cfg, false) {
		if c.ID == "scm.accounts" {
			_, problems, remedy := c.Run(ctx)
			assert.Contains(t, strings.Join(problems, ""), "that morzer did not create")
			assert.Equal(t, "rename or remove that group, then run this again", remedy)
		}
	}
}

// A registration written again keeps the mark of morzer's stop: only the call
// that changes the start type sets or clears it (row 107).
func TestARegistrationWrittenAgainKeepsMorzersMark(t *testing.T) {
	h := newRig(t)
	h.up(t)
	require.NoError(t, h.r.Stop(ctx, h.cfg, []string{"app"}, 0))
	p, err := h.r.plan(h.cfg)
	require.NoError(t, err)
	defs, err := p.Resolve(h.cfg, h.r.lookup(h.cfg))
	require.NoError(t, err)
	def := defs["app"]
	def.Args = append(def.Args, "--new")
	h.f.took()
	require.NoError(t, h.r.manager(h.cfg).Write(ctx, def))
	require.Contains(t, h.f.took(), "Update Morzer.demo.app")
	app := h.f.services["Morzer.demo.app"]
	assert.Equal(t, startDisabled, app.st.Config.Start)
	assert.True(t, app.st.Config.Stopped, "the rewrite took the stop's mark away")
}

// otherTree is another installation of "demo", under a root of its own, on
// the same SCM: as a tree under --root and the machine's installation of one
// product are.
func (h *rig) otherTree(t *testing.T) *rig {
	t.Helper()
	o := newRig(t)
	o.r.host, o.f = h.f, h.f
	return o
}

// refusedFor asserts err refuses a service SCM runs for the installation
// under root.
func refusedFor(t *testing.T, err error, name, root string) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, domain.CodePreflight, domain.AsError(err).Code)
	assert.Equal(t, "SCM holds "+name+" for the installation of demo under "+root+
		", and this installation would replace it", domain.AsError(err).Message)
}

// A tree under --root keeps the names the machine's installation of the
// product uses, so neither installation replaces the other's services: an Up
// or a task refuses a service SCM runs for another tree, naming it, before it
// writes anything, and a Down, a stop or the group's release leaves the
// other's services and their group as they are (#857).
func TestAnInstallationLeavesAnothersServicesAlone(t *testing.T) {
	h := newRig(t)
	h.up(t)
	other := h.otherTree(t)
	registered := h.f.services["Morzer.demo.app"].st

	refusedFor(t, other.r.Up(ctx, other.cfg, ports.UpOptions{}), "Morzer.demo.app", h.paths.Root())
	_, err := other.r.RunOneShot(ctx, other.cfg, "migrate", ports.RunOptions{})
	refusedFor(t, err, "Morzer.demo.app", h.paths.Root())
	assert.Empty(t, h.f.took(), "a refusal registered, started or stopped a service")
	assert.NoDirExists(t, filepath.Join(other.paths.VarDir, "scm"))

	installed, err := other.r.manager(other.cfg).Installed(ctx)
	require.NoError(t, err)
	assert.Empty(t, installed, "the other tree's services read as this one's")
	require.NoError(t, other.r.Stop(ctx, other.cfg, nil, 0))
	require.NoError(t, other.r.Restart(ctx, other.cfg, nil))
	require.NoError(t, other.r.Restart(ctx, other.cfg, []string{"app"}))
	require.NoError(t, other.r.Down(ctx, other.cfg, ports.DownOptions{}))
	require.NoError(t, other.r.ReleaseHost(ctx, "demo"))
	assert.Empty(t, h.f.took(), "a stop, a restart, a removal or a release touched the other tree's services or group")
	assert.Equal(t, registered, h.f.services["Morzer.demo.app"].st)
	assert.Contains(t, h.f.groups, "Morzer.demo")
	assert.Empty(t, h.up(t), "the first tree's services are not as it left them")

	// Once it is gone the other tree may run, and then the first refuses.
	require.NoError(t, h.r.Down(ctx, h.cfg, ports.DownOptions{}))
	other.up(t)
	refusedFor(t, h.r.Up(ctx, h.cfg, ports.UpOptions{}), "Morzer.demo.app", other.paths.Root())
}

// runsFor asserts err refuses a tree whose product SCM runs, by name, for the
// installation under root.
func runsFor(t *testing.T, err error, name, root string) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, domain.CodePreflight, domain.AsError(err).Code)
	assert.Equal(t, "SCM runs "+name+" for the installation of demo under "+root+
		", and a host runs demo from one tree only", domain.AsError(err).Message)
}

// A host runs a product from one tree only: while SCM holds a service of the
// product for another tree, stopped or not, a tree is refused, naming that
// tree, so it never gives a secret to the group, or the accounts, the other's
// services run as (#871). Its own services, and one in no tree, refuse
// nothing; asking changes nothing; and once the other is gone, the refusal
// turns round.
func TestATreeIsRefusedWhileAnotherRunsItsProduct(t *testing.T) {
	h := newRig(t)
	other := h.otherTree(t)
	require.NoError(t, other.r.ProbeTrees(ctx, other.paths), "nothing runs the product yet")
	h.up(t)
	h.f.services["Morzer.demo.extra"] = &fakeService{st: status{Config: config{Command: `C:\elsewhere.exe`}}, deleted: -1}
	require.NoError(t, h.r.ProbeTrees(ctx, h.paths), "a tree's own services, and one in no tree")
	runsFor(t, other.r.ProbeTrees(ctx, other.paths), "Morzer.demo.app", h.paths.Root())
	runsFor(t, h.r.ProbeTrees(ctx, other.paths), "Morzer.demo.app", h.paths.Root())
	// What the refusal keeps it from: its secrets for the group would be
	// given to the first tree's.
	group, err := h.r.SecretReaders(ctx, "demo", nil)
	require.NoError(t, err)
	theirs, err := other.r.SecretReaders(ctx, "demo", nil)
	require.NoError(t, err)
	assert.Equal(t, group, theirs)

	require.NoError(t, h.r.Stop(ctx, h.cfg, nil, 0))
	h.f.took()
	runsFor(t, other.r.ProbeTrees(ctx, other.paths), "Morzer.demo.app", h.paths.Root())
	assert.Empty(t, h.f.took(), "asking changed SCM")

	for _, call := range []string{"Services", "Query Morzer.demo.app"} {
		h.f.refuse[call] = errors.New("access denied")
		err = other.r.ProbeTrees(ctx, other.paths)
		require.Error(t, err, call)
		assert.NotErrorIs(t, err, domain.ErrPreflight, "a probe that could not ask SCM refused: %s", call)
		delete(h.f.refuse, call)
	}

	require.NoError(t, h.r.Down(ctx, h.cfg, ports.DownOptions{}))
	require.NoError(t, other.r.ProbeTrees(ctx, other.paths))
	other.up(t)
	runsFor(t, h.r.ProbeTrees(ctx, h.paths), "Morzer.demo.app", other.paths.Root())
}

// A removal sweeps its own definitions, records and runner copies once SCM
// holds none of its services, whatever another tree's of the product it
// holds, as on a host where both ran before one tree per product was the
// rule (#874).
func TestARemovalSweepsItsFilesBesideAnotherTreesServices(t *testing.T) {
	h := newRig(t)
	other := h.otherTree(t)
	other.up(t)
	require.NoError(t, other.r.Down(ctx, other.cfg, ports.DownOptions{}))
	h.up(t)
	// What a removal that deleted its services and could not remove their
	// files leaves for the next to find.
	dir := filepath.Join(other.paths.VarDir, "scm")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "bin", "aaaa"), 0o755))
	for _, name := range []string{"app.json", "app.record.json", filepath.Join("bin", "aaaa", "morzer.exe")} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600))
	}

	require.NoError(t, other.r.Down(ctx, other.cfg, ports.DownOptions{}))
	left, err := filepath.Glob(filepath.Join(dir, "*.json"))
	require.NoError(t, err)
	assert.Empty(t, left, "the removal kept its definitions while the other tree's services were there")
	assert.NoDirExists(t, filepath.Join(dir, "bin"))
	assert.Empty(t, h.f.took(), "the removal touched the other tree's services")

	// Nor does a service SCM listed and then no longer has keep them.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.json"), []byte("{}"), 0o600))
	h.f.services["Morzer.demo.gone"] = &fakeService{deleted: 0}
	require.NoError(t, other.r.manager(other.cfg).sweep())
	assert.NoFileExists(t, filepath.Join(dir, "app.json"), "a service deleted as the removal looked kept its files")

	// While one of its own is there, it keeps them.
	require.NoError(t, os.WriteFile(filepath.Join(h.paths.VarDir, "scm", "stray.json"), []byte("{}"), 0o600))
	require.NoError(t, h.r.manager(h.cfg).sweep())
	assert.FileExists(t, filepath.Join(h.paths.VarDir, "scm", "stray.json"))
}

// A command line names the definition its runner reads last, quoted as Write
// renders it or bare, as an operator's `sc.exe config` may leave it: only a
// definition in another tree's makes a registration that tree's (#857).
func TestAHolderIsReadFromTheLastArgument(t *testing.T) {
	h := newRig(t)
	other := h.otherTree(t)
	m := h.r.manager(h.cfg)
	own := filepath.Join(m.dir, "app.json")
	theirs := filepath.Join(other.r.manager(other.cfg).dir, "app.json")
	for cmd, want := range map[string]string{
		`"x" __service-run "` + own + `"`:     "",
		`"x" __service-run ` + own:            "",
		`"x" __service-run ` + own + " ":      "",
		`"x" __service-run "` + theirs + `"`:  other.paths.Root(),
		`"x" __service-run ` + theirs:         other.paths.Root(),
		`"x" __service-run ` + theirs + "\t":  other.paths.Root(),
		`"x" __service-run "` + theirs + `" `: other.paths.Root(),
		`C:\elsewhere.exe`:                    "",
	} {
		root, held := m.holder(status{Config: config{Command: cmd}})
		assert.Equal(t, want, root, cmd)
		assert.Equal(t, want != "", held, cmd)
	}
}

// A task's run another tree registered is not this tree's to delete, as a run
// a manager that stopped mid-run left is, at the run or at a removal (#857).
func TestATaskLeavesAnotherTreesRunAlone(t *testing.T) {
	h := newRig(t)
	other := h.otherTree(t)
	run := "Morzer.demo.migrate.run"
	path, _ := h.r.manager(h.cfg).runFiles("migrate")
	h.f.services[run] = &fakeService{st: status{State: stateRunning, Config: config{Command: command("x", path)}}, deleted: -1}

	_, err := other.r.RunOneShot(ctx, other.cfg, "migrate", ports.RunOptions{})
	refusedFor(t, err, run, h.paths.Root())
	require.NoError(t, other.r.Down(ctx, other.cfg, ports.DownOptions{}))
	assert.Empty(t, h.f.took())
	assert.Equal(t, stateRunning, h.f.services[run].st.State)
}
