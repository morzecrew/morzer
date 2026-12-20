package scm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/adapters/runtime/scm/runner"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

// exitTimeOut is how long a stop waits for a service that declares no
// stop_timeout, launchd's ExitTimeOut, so the runner never applies a default
// of its own (row 101).
const exitTimeOut = 20 * time.Second

// manager is one installation's services under SCM: nativeplan.Manager.
type manager struct {
	host     host
	product  string
	dir      string // VarDir\scm: definitions and records (p6#4)
	logs     string // VarDir\logs: a folder of each service's own
	envFiles map[string]string
	// runner is the copy of morzer.exe the services run, written when write
	// and it is absent.
	runner func(write bool) (string, error)
	redact []string // what is scrubbed from a service's log before it is quoted
	poll   time.Duration
	grace  time.Duration
}

// startTimeOut bounds how long a service may take to report itself running
// once SCM has started it: SCM's own bound on a service's start.
const startTimeOut = 30 * time.Second

// record is what Write wrote for a service, beside its definition.
type record struct {
	Digest      string        `json:"digest"`
	DependsOn   []string      `json:"depends_on,omitempty"`
	StopTimeout time.Duration `json:"stop_timeout"`
	Program     string        `json:"program"`
	Account     string        `json:"account,omitempty"`
	AtBoot      bool          `json:"at_boot,omitempty"`
	// Runner is the copy of morzer.exe its command line names, EnvFile the
	// env file its definition names, and Definition the digest of that
	// definition: a change of any is a registration to write again.
	Runner     string `json:"runner"`
	EnvFile    string `json:"env_file,omitempty"`
	Definition string `json:"definition"`
	// Loaded is the digest the service last started with, and StartedAs
	// the registration it started under: once that is not the one written,
	// as after a manager of another version wrote its own copy, what runs
	// is not what is registered (row 89).
	Loaded    string `json:"loaded,omitempty"`
	StartedAs string `json:"started_as,omitempty"`
	// Group is the SID of the installation's group a virtual account was
	// put in: a group made again has another, and what runs with the one
	// before is restarted.
	Group string `json:"group,omitempty"`
}

func (m *manager) name(service string) string { return serviceName(m.product, service) }

// registration names what a service is registered to run: the runner's copy
// and the definition.
func (r record) registration() string { return r.Runner + " " + r.Definition }

func (m *manager) definitionPath(service string) string {
	return filepath.Join(m.dir, service+".json")
}

func (m *manager) recordPath(service string) string {
	return filepath.Join(m.dir, service+".record.json")
}

// logDir is the one folder a service's accounts may write, its own and its
// runs' (row 100).
func (m *manager) logDir(service string) string { return filepath.Join(m.logs, service) }

func (m *manager) logPath(service string) string {
	return filepath.Join(m.logDir(service), service+".log")
}

func (m *manager) read(service string) record {
	var r record
	if data, err := os.ReadFile(m.recordPath(service)); err == nil { //nolint:gosec // the installation's own record
		_ = json.Unmarshal(data, &r) // one that does not read is empty, as missing
	}
	return r
}

func (m *manager) write(service string, r record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return domain.Internal(err, "cannot encode service %q's record", service)
	}
	return atomicfs.WriteFile(m.recordPath(service), append(data, '\n'), 0o600)
}

// unit is an installed service with what SCM said of it.
type unit struct {
	nativeplan.Installed
	st status
}

// units is each installed service, sorted, as SCM reports it. A run's own
// service is not one.
func (m *manager) units() ([]unit, error) {
	names, err := m.host.Services(prefix(m.product))
	if err != nil {
		return nil, err
	}
	var services []string
	for _, name := range names {
		service := name[len(prefix(m.product)):]
		if service != "" && !strings.Contains(service, ".") {
			services = append(services, service)
		}
	}
	slices.Sort(services)
	var out []unit
	for _, service := range services {
		st, ok, err := m.host.Query(m.name(service))
		if err != nil {
			return nil, err
		}
		if !ok {
			continue // deleted since it was listed
		}
		if _, held := m.holder(st); held {
			continue // another installation's (#857)
		}
		r := m.read(service)
		i := nativeplan.Installed{
			Service: service, Digest: r.Digest, DependsOn: r.DependsOn,
			Running: st.State == stateRunning || st.State == stateStarting,
			AtBoot:  r.AtBoot,
			Held:    st.Config.Start == startDisabled && !st.Config.Stopped,
		}
		same := m.registeredAs(service, r, st)
		if !same || !startsAsWritten(r, st) {
			i.Digest = "" // not what Write wrote, so written again
		}
		// What runs may be what an operator registered and started: only a
		// start type changed leaves the running process as Write had it.
		if i.Running && same && r.StartedAs == r.registration() {
			i.Loaded = r.Loaded
		}
		out = append(out, unit{Installed: i, st: st})
	}
	return out, nil
}

// holder is the root of another installation's tree whose definition SCM runs
// by the registration st, and false where none is: a tree under --root keeps
// the names the machine's installation uses (#857), and a command line names
// the definition its runner reads, last: quoted, as Write renders it, or bare,
// as an operator's `sc.exe config` may leave it.
func (m *manager) holder(st status) (string, bool) {
	last := strings.TrimRight(st.Config.Command, " \t")
	if quoted, ok := strings.CutSuffix(last, `"`); ok {
		last = quoted[strings.LastIndex(quoted, `"`)+1:]
	} else {
		last = last[strings.LastIndexAny(last, " \t")+1:]
	}
	return nativehost.Elsewhere(last, filepath.Dir(m.dir), m.product)
}

// refuseHeld refuses, before anything is written, a service of p, or the run
// of each of runs, that SCM runs for another installation (#857).
func (m *manager) refuseHeld(p nativeplan.Plan, runs ...string) error {
	names := make([]string, 0, len(p.Services)+len(runs))
	for _, service := range slices.Sorted(maps.Keys(p.Services)) {
		names = append(names, m.name(service))
	}
	for _, service := range runs {
		names = append(names, runName(m.product, service))
	}
	for _, name := range names {
		st, ok, err := m.host.Query(name)
		if err != nil {
			return err
		}
		if root, held := m.holder(st); ok && held {
			return nativehost.Held("SCM", name, root, m.product, "delete it with `sc.exe delete "+name+"`")
		}
	}
	return nil
}

// registeredAs says SCM runs the service as its record says Write registered
// it: its definition the one recorded, run by the copy recorded, as the
// account recorded.
func (m *manager) registeredAs(service string, r record, st status) bool {
	data, err := os.ReadFile(m.definitionPath(service)) //nolint:gosec // the installation's own definition
	return err == nil && digest(data) == r.Definition && r.Program != "" &&
		st.Config.Command == command(r.Runner, m.definitionPath(service)) && st.Config.Account == r.Account
}

// startsAsWritten says SCM starts the service as Write registered it, or not
// at all, as a hold has it.
func startsAsWritten(r record, st status) bool {
	start := startDemand
	if r.AtBoot {
		start = startAuto
	}
	return st.Config.Start == start || st.Config.Start == startDisabled
}

// Installed is each service SCM holds for the installation. A service
// disabled is held unless morzer's stop disabled it: an Up enables those
// before it converges, so every other one is the operator's (row 27, p6#9).
//
// One registered other than this manager would register it now, run by
// another version's copy of morzer.exe or naming another env file, is written
// again and restarted (row 89).
func (m *manager) Installed(context.Context) ([]nativeplan.Installed, error) {
	units, err := m.units()
	if err != nil || len(units) == 0 {
		return nil, err
	}
	copyPath, err := m.runner(false)
	if err != nil {
		return nil, err
	}
	out := make([]nativeplan.Installed, len(units))
	for i, u := range units {
		out[i] = u.Installed
		if r := m.read(u.Service); r.Runner != copyPath || r.EnvFile != m.envFiles[u.Service] {
			out[i].Digest, out[i].Loaded = "", ""
		}
	}
	return out, nil
}

// Write registers a service as its definition says, and records it.
func (m *manager) Write(ctx context.Context, def nativeplan.Definition) error {
	start := startDemand
	if def.AtBoot {
		start = startAuto
	}
	written, err := m.register(ctx, m.name(def.Service), def, m.definitionPath(def.Service), runner.Definition{
		Log: m.logPath(def.Service), EnvFile: m.envFiles[def.Service],
	}, start)
	if err != nil {
		return err
	}
	r := m.read(def.Service)
	r.Digest, r.DependsOn, r.StopTimeout, r.Program = def.Digest, def.DependsOn, def.StopTimeout, def.Program
	r.Account, r.AtBoot, r.Runner, r.EnvFile, r.Definition = written.account, def.AtBoot, written.runner,
		m.envFiles[def.Service], written.digest
	if written.group != "" {
		r.Group = written.group
	}
	return m.write(def.Service, r)
}

// registered is what register wrote.
type registered struct {
	account, runner, digest, group string
}

// register writes the definition of def to path, with the log and streams
// files gives, readable by the service's account, and registers SCM's service
// name to run it with start (rows 21, 100). A service of its own account
// joins the installation's group, once SCM has made that account.
func (m *manager) register(ctx context.Context, name string, def nativeplan.Definition, path string, files runner.Definition,
	start startType) (registered, error) {
	account, sid := "", serviceSID(name)
	if def.User == localSystem {
		account, sid = localSystem, ""
	}
	if err := atomicfs.MkdirAll(m.dir, 0o700); err != nil {
		return registered{}, err
	}
	copyPath, err := m.runner(true)
	if err != nil {
		return registered{}, err
	}
	// The folder of its log is the account's own: a run's output, read as
	// its result, is written by nothing else.
	if err := m.host.GiveFolder(filepath.Dir(files.Log), serviceSID(name)); err != nil {
		return registered{}, err
	}
	data, err := render(def, files)
	if err != nil {
		return registered{}, err
	}
	var readers []string
	if sid != "" {
		readers = []string{sid}
	}
	c := config{Command: command(copyPath, path), Account: account, Start: start, Restart: def.Restart}
	st, exists, err := m.host.Query(name)
	if err != nil {
		return registered{}, err
	}
	if exists && st.Config.Start == startDisabled {
		// A service SCM has disabled stays disabled: Up enables what
		// morzer's own stop disabled before it writes, so one still
		// disabled is held by an operator (row 27). Read where it is
		// written, so a hold made since is kept.
		c.Start = startDisabled
	}
	// SCM starts what the definition says as the account it has, so the
	// two change in the order that never runs a definition as more than it
	// was written for: an account given up for one of its own is registered
	// before the definition, and any other change after it.
	first := exists && st.Config.Account == localSystem && account != localSystem
	if first {
		if err := m.host.Update(name, c); err != nil {
			return registered{}, err
		}
	}
	// A runner reads its definition as it starts, as the account SCM
	// started it with, which a registration changed since does not change:
	// one still starting is waited out before the definition changes, on
	// every write, so a write that failed after SCM took the account waits
	// it out too. One running has read its definition, and runs on.
	if exists {
		if err := m.settled(ctx, name); err != nil {
			return registered{}, err
		}
		// A hold made during the wait is read where it is written, as
		// the one before it was (row 27).
		now, _, err := m.host.Query(name)
		if err != nil {
			return registered{}, err
		}
		if now.Config.Start == startDisabled {
			c.Start = startDisabled
		}
	}
	if err := atomicfs.WriteFile(path, data, 0o600, readers...); err != nil {
		return registered{}, err
	}
	switch {
	case first:
	case exists:
		err = m.host.Update(name, c)
	default:
		err = m.host.Create(name, c)
	}
	if err != nil {
		return registered{}, err
	}
	if sid != "" {
		// A virtual account reads its definition through its own access,
		// and the folder's access list, which the runner checks, through
		// the installation's group (p6#13).
		group, err := m.host.Group(groupName(m.product), true)
		if err != nil {
			return registered{}, err
		}
		if err := m.host.Join(groupName(m.product), sid); err != nil {
			return registered{}, err
		}
		if err := m.host.ShowFolder(m.dir, group); err != nil {
			return registered{}, err
		}
		return registered{account: account, runner: copyPath, digest: digest(data), group: group}, nil
	}
	return registered{account: account, runner: copyPath, digest: digest(data)}, nil
}

// render is the runner's definition of def, with the files given, its stop
// timeout resolved (row 101).
func render(def nativeplan.Definition, files runner.Definition) ([]byte, error) {
	files.Service, files.Program, files.Args, files.WorkingDir = def.Service, def.Program, def.Args, def.WorkingDir
	files.Environment, files.Restart, files.StopTimeout = def.Environment, def.Restart, def.StopTimeout
	if files.StopTimeout <= 0 {
		files.StopTimeout = exitTimeOut
	}
	data, err := json.MarshalIndent(files, "", "  ")
	if err != nil {
		return nil, domain.Internal(err, "cannot encode service %q's definition", def.Service)
	}
	return append(data, '\n'), nil
}

// command is the command line SCM runs a service by: the runner's copy, its
// hidden subcommand, and the definition, each quoted, as no path holds a quote.
func command(copyPath, definition string) string {
	return `"` + copyPath + `" ` + runner.Command + ` "` + definition + `"`
}

// Start starts a service that is not running.
func (m *manager) Start(ctx context.Context, service string) error { return m.load(ctx, service) }

// Restart stops a running service and starts it again, from the definition
// on disk.
func (m *manager) Restart(ctx context.Context, service string) error { return m.load(ctx, service) }

// load stops the service, when SCM has it running, then starts it and
// records the digest it started with.
func (m *manager) load(ctx context.Context, service string) error {
	r := m.read(service)
	// A hold an operator made since the Up chose this start is kept: the
	// service stays as they left it, running or not, and the Up stops
	// there, so nothing that depends on it starts beside it (row 27). One
	// morzer's stop disabled was enabled as the Up began, so one disabled
	// now is held.
	st, ok, err := m.host.Query(m.name(service))
	if err != nil {
		return err
	}
	if ok && st.Config.Start == startDisabled {
		return domain.RuntimeError(nil, "service %s was disabled while this Up ran, and is left as it is", service).
			WithHint("run it again to converge around the hold, or enable the service")
	}
	// What ran is not what runs once the stop begins: a start cut short
	// leaves a record that says nothing started, and the next Up starts it
	// again and waits for it.
	if r.Loaded != "" || r.StartedAs != "" {
		r.Loaded, r.StartedAs = "", ""
		if err := m.write(service, r); err != nil {
			return err
		}
	}
	if err := m.stop(ctx, m.name(service), r.StopTimeout); err != nil {
		return err
	}
	if err := m.host.Start(m.name(service)); err != nil {
		return err
	}
	if err := m.running(ctx, service); err != nil {
		return err
	}
	r.Loaded, r.StartedAs = r.Digest, r.registration()
	return m.write(service, r)
}

// settled waits until SCM has no runner of name still starting.
func (m *manager) settled(ctx context.Context, name string) error {
	wait, cancel := context.WithTimeout(ctx, startTimeOut)
	defer cancel()
	for {
		st, ok, err := m.host.Query(name)
		switch {
		case err != nil:
			return err
		case !ok:
			return domain.RuntimeError(nil, "SCM deleted service %s as it was written", name)
		case st.State != stateStarting:
			return nil
		}
		select {
		case <-wait.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return domain.RuntimeError(nil, "service %s is still starting after %s", name, startTimeOut)
		case <-time.After(m.poll):
		}
	}
}

// running waits until a service SCM has started reports itself running,
// which its runner does once the program has started: until then SCM has it
// start-pending, and what depends on it must not start (row 21). One that
// stops first is refused with SCM's code and its runner's last lines.
func (m *manager) running(ctx context.Context, service string) error {
	name := m.name(service)
	wait, cancel := context.WithTimeout(ctx, startTimeOut)
	defer cancel()
	for {
		st, ok, err := m.host.Query(name)
		switch {
		case err != nil:
			return err
		case !ok:
			return domain.RuntimeError(nil, "SCM deleted service %s as it started", name)
		case st.State == stateRunning:
			return nil
		case st.State == stateStopped:
			_, said, _ := nativehost.ReadStream(m.logPath(service), m.redact)
			why := ""
			if len(said) > 0 {
				why = ": " + strings.Join(said, "; ")
			}
			return domain.RuntimeError(nil, "service %s stopped as it started, Windows error %d%s", name, st.exitCode(), why).
				WithHint("`morzer logs %s` shows what it wrote", service)
		}
		select {
		case <-wait.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return domain.RuntimeError(nil, "service %s did not report itself running within %s", name, startTimeOut)
		case <-time.After(m.poll):
		}
	}
}

// stop asks SCM to stop name, once it can take the request, and waits until
// it has, for at most timeout, or exitTimeOut when it is not above zero, and
// the grace after it. A service SCM does not hold is stopped.
func (m *manager) stop(ctx context.Context, name string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = exitTimeOut
	}
	budget := timeout + m.grace
	wait, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	asked := false
	for {
		st, ok, err := m.host.Query(name)
		if err != nil {
			return err
		}
		if !ok || st.State == stateStopped {
			return nil
		}
		// A service still starting cannot take a stop yet.
		if st.State == stateRunning && !asked {
			if err := m.host.Stop(name); err != nil {
				if st, ok, qerr := m.host.Query(name); qerr == nil && (!ok || st.State == stateStopped) {
					return nil // stopped by itself between the two calls
				}
				return err
			}
			asked = true
		}
		select {
		case <-wait.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return domain.RuntimeError(nil, "service %s did not stop within %s", name, budget)
		case <-time.After(m.poll):
		}
	}
}

// setStart gives a service the start type its record names, or disabled,
// and changes nothing else SCM has of it.
func (m *manager) setStart(name string, r record, disabled bool) error {
	_, ok, err := m.host.Query(name)
	if err != nil || !ok {
		return err
	}
	switch {
	case disabled:
		return m.host.SetStart(name, startDisabled)
	case r.AtBoot:
		return m.host.SetStart(name, startAuto)
	}
	return m.host.SetStart(name, startDemand)
}

// rejoin puts each registered virtual account back in the installation's
// group, as when the group was deleted and made again, so it reads the
// secrets that name no service, and grants the group, by the SID it has now,
// the definitions' folder its runner reads. One put back, or put in a group
// other than the one it was, runs on a token without the group, so its
// record no longer says what it started as, and the Up that follows restarts
// it, unless it is held. The restart owed is recorded before the account
// joins, so an Up that stops between the two still owes it.
func (m *manager) rejoin() error {
	units, err := m.units()
	if err != nil {
		return err
	}
	group := ""
	for _, u := range units {
		r := m.read(u.Service)
		if r.Account != "" || r.Program == "" {
			continue // LocalSystem, or never written
		}
		if group == "" {
			if group, err = m.host.Group(groupName(m.product), true); err != nil {
				return err
			}
			if err := m.host.ShowFolder(m.dir, group); err != nil {
				return err
			}
		}
		sid := serviceSID(m.name(u.Service))
		in, err := m.host.Member(groupName(m.product), sid)
		if err != nil {
			return err
		}
		if (r.Group != group || !in) && (r.Group != group || r.StartedAs != "") {
			r.Group, r.StartedAs = group, ""
			if err := m.write(u.Service, r); err != nil {
				return err
			}
		}
		if !in {
			if err := m.host.Join(groupName(m.product), sid); err != nil {
				return err
			}
		}
	}
	return nil
}

// enableStopped enables each service morzer's stop disabled among the
// services in scope, which takes its mark away in the same call. One out of
// scope keeps its mark for a later Up.
func (m *manager) enableStopped(scope map[string]bool) error {
	units, err := m.units()
	if err != nil {
		return err
	}
	for _, u := range units {
		if !u.st.Config.Stopped || !scope[u.Service] {
			continue
		}
		if err := m.setStart(m.name(u.Service), m.read(u.Service), false); err != nil {
			return err
		}
	}
	return nil
}

// Remove stops the service, takes its account out of the installation's
// group, deletes it, and removes its definition and record. Its log folder
// stays, for `installation remove`.
func (m *manager) Remove(ctx context.Context, service string) error {
	return m.drop(ctx, m.name(service), m.read(service).StopTimeout, m.definitionPath(service), m.recordPath(service))
}

// runFiles is where a task's run of service keeps its definition and what
// it writes (p6#11, p6#12).
func (m *manager) runFiles(service string) (path string, files runner.Definition) {
	dir := m.logDir(service + ".run")
	return filepath.Join(m.dir, service+".run.json"), runner.Definition{
		Log: filepath.Join(dir, service+".run.log"), EnvFile: m.envFiles[service],
		Stdout: filepath.Join(dir, service+".run.out"), Stderr: filepath.Join(dir, service+".run.err"),
	}
}

// dropRuns stops and deletes each task's run SCM still holds for the
// installation, as one a manager that stopped mid-run leaves, with what it
// wrote.
func (m *manager) dropRuns(ctx context.Context) error {
	names, err := m.host.Services(prefix(m.product))
	if err != nil {
		return err
	}
	for _, name := range names {
		service, ok := strings.CutSuffix(name[len(prefix(m.product)):], ".run")
		if !ok || service == "" || strings.Contains(service, ".") {
			continue
		}
		if st, ok, err := m.host.Query(name); err != nil {
			return err
		} else if _, held := m.holder(st); ok && held {
			continue // another installation's (#857)
		}
		path, files := m.runFiles(service)
		if err := m.drop(ctx, name, m.read(service).StopTimeout, path, files.Stdout, files.Stderr, files.Log); err != nil {
			return err
		}
	}
	return nil
}

// sweep removes every definition and record, the copies of morzer.exe, and
// each task's run folder, once SCM holds no service of the installation: a
// removal that deleted a service and could not remove its files leaves them
// for the next to find. Another tree's services of the product, as on a host
// where both ran before a host ran a product from one tree only, are not this
// installation's (#874).
func (m *manager) sweep() error {
	names, err := m.host.Services(prefix(m.product))
	if err != nil {
		return err
	}
	for _, name := range names {
		st, ok, err := m.host.Query(name)
		if err != nil {
			return err
		}
		if _, held := m.holder(st); ok && !held {
			return nil
		}
	}
	left, err := filepath.Glob(filepath.Join(m.dir, "*.json"))
	if err != nil {
		return domain.Internal(err, "cannot list %s", m.dir)
	}
	for _, path := range left {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return domain.Internal(err, "cannot remove %s", path)
		}
	}
	// The copies of morzer.exe the services ran: with no service left,
	// nothing runs them, and no prune would come for them.
	if err := os.RemoveAll(filepath.Join(m.dir, "bin")); err != nil {
		return domain.Internal(err, "cannot remove the copies of morzer.exe in %s", m.dir)
	}
	// And the folder of each task's run, with what it made there: the
	// run's account may make folders, and links, which RemoveAll removes
	// without following.
	runs, err := filepath.Glob(filepath.Join(m.logs, "*.run"))
	if err != nil {
		return domain.Internal(err, "cannot list %s", m.logs)
	}
	for _, dir := range runs {
		if err := os.RemoveAll(dir); err != nil {
			return domain.Internal(err, "cannot remove %s", dir)
		}
	}
	return nil
}

// drop stops name, takes its account out of the group, deletes it, waits
// until SCM no longer holds it, and removes files.
func (m *manager) drop(ctx context.Context, name string, timeout time.Duration, files ...string) error {
	if err := m.stop(ctx, name, timeout); err != nil {
		return err
	}
	if err := m.host.Leave(groupName(m.product), serviceSID(name)); err != nil {
		return err
	}
	_, exists, err := m.host.Query(name)
	if err != nil {
		return err
	}
	if exists {
		if err := m.host.Delete(name); err != nil {
			return err
		}
		if err := m.gone(ctx, name); err != nil {
			return err
		}
	}
	for _, path := range files {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return domain.Internal(err, "cannot remove %s", path)
		}
	}
	return nil
}

// gone waits, for the grace, until SCM no longer holds name: it removes a
// deleted service once no handle to it is open, and a service of the same
// name cannot be created until then.
func (m *manager) gone(ctx context.Context, name string) error {
	wait, cancel := context.WithTimeout(ctx, m.grace)
	defer cancel()
	for {
		_, exists, err := m.host.Query(name)
		var code syscall.Errno
		switch {
		case errors.As(err, &code) && code == errMarkedForDelete:
			// Held open, and going once it is not.
		case err != nil || !exists:
			return err
		}
		select {
		case <-wait.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return domain.RuntimeError(nil, "SCM still holds service %s %s after it was deleted", name, m.grace).
				WithHint("a program holding the service open, such as services.msc, keeps it; close it and run this again")
		case <-time.After(m.poll):
		}
	}
}

// copies is the runner copies the installation's records name.
func (m *manager) copies() (map[string]bool, error) {
	units, err := m.units()
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, u := range units {
		if r := m.read(u.Service); r.Runner != "" {
			out[r.Runner] = true
		}
	}
	return out, nil
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}
