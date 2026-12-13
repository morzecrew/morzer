package launchd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/morzecrew/morzer/internal/adapters/launchctl"
	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.DefinitionDrifter = (*Runtime)(nil)

// Status reports each installed service from `launchctl print`, in the order
// they start (§5.5). A plist launchd has not loaded reads as stopped, so a
// stopped service is never taken for an absent one. Each service is its own
// instance, named as the service (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, what Status reports), and
// a running one's checks are run once (.telltale/logs/issue-737.md).
func (r *Runtime) Status(ctx context.Context, cfg ports.RuntimeConfig) ([]ports.ServiceState, error) {
	jobs, err := r.manager(cfg).jobs(ctx)
	if err != nil {
		return nil, err
	}
	var services map[string]nativeplan.Service
	if p, err := r.plan(cfg); err == nil {
		services = p.Services
	}
	out := make([]ports.ServiceState, 0, len(jobs))
	for _, j := range startOrder(jobs) {
		st := ports.ServiceState{Name: j.Service, Container: j.Service, Health: ports.HealthNone}
		if len(services[j.Service].Health) > 0 {
			st.Health = ports.HealthUnknown
		}
		last := j.props["last exit code"]
		code, exited := exitStatus(j.props)
		switch {
		case !j.loaded && j.Held:
			st.State, st.Status = ports.StateExited, "stopped"
		case !j.loaded:
			st.State, st.Status = ports.StateExited, "not loaded"
		case j.props["state"] == "running":
			st.State, st.Status = ports.StateRunning, "running, pid "+j.props["pid"]
		case j.props["state"] == "spawn scheduled":
			st.State, st.ExitCode, st.Status = ports.StateRestarting, code, "waiting to start again, last exit code = "+last
		case j.props["job state"] == "spawn failed":
			st.State, st.ExitCode, st.Status = ports.StateExited, code, "could not start, last exit code = "+last
		case !exited:
			st.State, st.Status = ports.StateCreated, "loaded, not started"
		default:
			st.State, st.ExitCode, st.Status = ports.StateExited, code, "exited, last exit code = "+last
		}
		out = append(out, st)
	}
	r.probe(ctx, services, out)
	return out, nil
}

// probeBound is how long Status waits on the checks it runs, together: the
// bound a status read's probes have (RFC 0073 §5.4).
const probeBound = 15 * time.Second

// probe runs once, together, the checks of each running service in out, and
// reads its health from them: healthy when every one passes, unhealthy when
// one fails. A tcp or http check reads no working directory, so nothing is
// written. Any other may, and for a release program that is a copy Status must
// not write, so it is not run and its service stays unknown. So does a check
// the bound or the caller cut short, since its failure may be the bound's.
func (r *Runtime) probe(ctx context.Context, services map[string]nativeplan.Service, out []ports.ServiceState) {
	if r.health == nil {
		return
	}
	// The worst a service's checks found: healthy, then unknown, then unhealthy.
	rank := map[ports.ServiceHealth]int{ports.HealthHealthy: 0, ports.HealthUnknown: 1, ports.HealthUnhealthy: 2}
	found := map[int]ports.ServiceHealth{}
	worse := func(i int, h ports.ServiceHealth) {
		if was, ok := found[i]; !ok || rank[h] > rank[was] {
			found[i] = h
		}
	}
	var specs []ports.CheckSpec
	var owner []int
	for i, st := range out {
		if st.State != ports.StateRunning {
			continue
		}
		for n, c := range services[st.Name].Health {
			if c.Type != domain.HealthTCP && c.Type != domain.HealthHTTP {
				worse(i, ports.HealthUnknown)
				continue
			}
			if c.Name == "" {
				c.Name = fmt.Sprintf("%s.health[%d]", st.Name, n)
			}
			specs, owner = append(specs, ports.CheckSpec{Check: c}), append(owner, i)
		}
	}
	// Each check alone, all at once, so whether the bound had passed when a
	// check failed is known for that check, not for the slowest beside it.
	probeCtx, cancel := context.WithTimeout(ctx, probeBound)
	defer cancel()
	got := make([]ports.ServiceHealth, len(specs))
	var wg sync.WaitGroup
	for k, spec := range specs {
		wg.Go(func() {
			res, err := r.health.CheckOnce(probeCtx, []ports.CheckSpec{spec})
			switch {
			case err == nil && len(res) == 1 && res[0].OK:
				got[k] = ports.HealthHealthy
			case err != nil || len(res) != 1 || probeCtx.Err() != nil:
				got[k] = ports.HealthUnknown
			default:
				got[k] = ports.HealthUnhealthy
			}
		})
	}
	wg.Wait()
	for k, h := range got {
		worse(owner[k], h)
	}
	for i, h := range found {
		out[i].Health = h
	}
}

// startOrder is jobs with each after what it records depending on.
func startOrder(jobs []job) []job {
	installed := make([]nativeplan.Installed, len(jobs))
	byName := map[string]job{}
	for i, j := range jobs {
		installed[i], byName[j.Service] = j.Installed, j
	}
	names := stopOrder(installed)
	slices.Reverse(names)
	out := make([]job, len(names))
	for i, name := range names {
		out[i] = byName[name]
	}
	return out
}

// exitStatus is the status a job's last run ended with: its exit code, or 128
// and the signal that ended it, and false when it has not ended.
func exitStatus(props map[string]string) (int, bool) {
	code, _, _ := strings.Cut(props["last exit code"], ":")
	if n, err := strconv.Atoi(strings.TrimSpace(code)); err == nil {
		return n, true
	}
	// "Terminated: 15", as launchctl names a signal.
	if _, sig, ok := strings.Cut(props["last terminating signal"], ":"); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(sig)); err == nil {
			return 128 + n, true
		}
	}
	return 0, false
}

// psPath is the process status program every macOS has.
const psPath = "/bin/ps"

// Stats samples each running service's process once with `ps`: its CPU
// share and resident memory (decision 8). A service that is not running has
// no process and no row, and one that ends between `print` and `ps` neither.
func (r *Runtime) Stats(ctx context.Context, cfg ports.RuntimeConfig) ([]ports.ServiceStats, error) {
	jobs, err := r.manager(cfg).jobs(ctx)
	if err != nil {
		return nil, err
	}
	byPid := map[string]string{}
	var pids []string
	for _, j := range startOrder(jobs) {
		if pid := j.props["pid"]; j.Running && pid != "" {
			byPid[pid] = j.Service
			pids = append(pids, pid)
		}
	}
	out := []ports.ServiceStats{}
	if len(pids) == 0 {
		return out, nil
	}
	res, err := r.runner.Run(ctx, exec.Command{
		Argv:          []string{psPath, "-o", "pid=,%cpu=,rss=", "-p", strings.Join(pids, ",")},
		Timeout:       30 * time.Second,
		CaptureOutput: true,
	})
	// ps exits 1 when no pid it was given is running.
	gone := launchctl.ExitCode(err) == 1 && strings.TrimSpace(res.Stdout) == ""
	if err != nil && !gone {
		return nil, domain.RuntimeError(err, "cannot read the services' processes with ps")
	}
	for line := range strings.Lines(res.Stdout) {
		f := strings.Fields(line)
		if len(f) != 3 || byPid[f[0]] == "" {
			continue
		}
		cpu, cerr := strconv.ParseFloat(f[1], 64)
		rss, rerr := strconv.ParseInt(f[2], 10, 64)
		if cerr != nil || rerr != nil {
			return nil, domain.RuntimeError(nil, "ps reported %q, which is not a pid, a CPU share and a size", strings.TrimSpace(line))
		}
		out = append(out, ports.ServiceStats{
			Service: byPid[f[0]], Container: byPid[f[0]], CPUPercent: cpu, MemoryBytes: rss * 1024,
		})
	}
	return out, nil
}

// DefinitionDrift compares, for each declared service that has a plist, the
// plist the configuration renders now with the plist on disk, so an
// operator's edit is drift as a release's change is (decision 26). Programs
// are found without writing a copy.
func (r *Runtime) DefinitionDrift(_ context.Context, cfg ports.RuntimeConfig) ([]ports.ServiceDefinition, error) {
	p, err := r.plan(cfg)
	if err != nil {
		return nil, err
	}
	defs, err := p.Resolve(cfg, r.lookup(cfg))
	if err != nil {
		return nil, err
	}
	m := r.manager(cfg)
	installed, err := m.services()
	if err != nil {
		return nil, err
	}
	var out []ports.ServiceDefinition
	for _, name := range p.Start() {
		def, ok := defs[name]
		if !ok || p.Services[name].OneShot {
			continue
		}
		log := m.logPath(name)
		data, err := render(m.label(name), log, log, def)
		if err != nil {
			return nil, err
		}
		d := ports.ServiceDefinition{Service: name, Declared: digest(data)}
		if atBoot, ok := installed[name]; ok {
			path := m.ownPlist(name)
			if atBoot {
				path = m.bootPlist(name)
			}
			onDisk, err := os.ReadFile(path) //nolint:gosec // a plist of the installation's own
			if err != nil {
				return nil, domain.Internal(err, "cannot read %s", path)
			}
			d.Running = []string{digest(onDisk)}
		}
		out = append(out, d)
	}
	return out, nil
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}
