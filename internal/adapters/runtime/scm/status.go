package scm

import (
	"context"
	"fmt"
	"os"
	"slices"

	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/adapters/runtime/scm/runner"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.DefinitionDrifter = (*Runtime)(nil)

// Status reports each installed service from SCM's state and last exit code,
// in the order they start (§5.5, p6#9). Each service is its own instance,
// named as the service, and a running one's checks are run once.
func (r *Runtime) Status(ctx context.Context, cfg ports.RuntimeConfig) ([]ports.ServiceState, error) {
	if err := r.onWindows(); err != nil {
		return nil, err
	}
	units, err := r.manager(cfg).units()
	if err != nil {
		return nil, err
	}
	var services map[string]nativeplan.Service
	if p, err := r.plan(cfg); err == nil {
		services = p.Services
	}
	out := make([]ports.ServiceState, 0, len(units))
	for _, u := range startOrder(units) {
		st := ports.ServiceState{Name: u.Service, Container: u.Service, Health: ports.HealthNone}
		if len(services[u.Service].Health) > 0 {
			st.Health = ports.HealthUnknown
		}
		code := u.st.exitCode()
		switch {
		case u.st.State == stateRunning:
			st.State, st.Status = ports.StateRunning, fmt.Sprintf("running, pid %d", u.st.PID)
		case u.st.State == stateStarting:
			st.State, st.Status = ports.StateCreated, "starting"
		case u.st.State == stateStopping:
			st.State, st.Status = ports.StateExited, "stopping"
		case u.st.Config.Start == startDisabled:
			st.State, st.ExitCode, st.Status = ports.StateExited, code, "stopped"
		case u.st.Win32 == errServiceNeverStarted:
			st.State, st.Status = ports.StateCreated, "registered, not started"
		default:
			st.State, st.ExitCode, st.Status = ports.StateExited, code, fmt.Sprintf("exited, last exit code = %d", code)
		}
		out = append(out, st)
	}
	nativehost.Probe(ctx, r.health, services, out)
	return out, nil
}

// startOrder is units with each after what it records depending on.
func startOrder(units []unit) []unit {
	installed := make([]nativeplan.Installed, len(units))
	byName := map[string]unit{}
	for i, u := range units {
		installed[i], byName[u.Service] = u.Installed, u
	}
	names := nativehost.StopOrder(installed)
	slices.Reverse(names)
	out := make([]unit, len(names))
	for i, name := range names {
		out[i] = byName[name]
	}
	return out
}

// DefinitionDrift compares, for each declared service that has a definition,
// the definition the configuration renders now with the one on disk, so an
// operator's edit is drift as a release's change is (row 26). Programs are
// found without writing a copy.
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
	var out []ports.ServiceDefinition
	for _, name := range p.Start() {
		def, ok := defs[name]
		if !ok || p.Services[name].OneShot {
			continue
		}
		data, err := render(def, runner.Definition{Log: m.logPath(name), EnvFile: m.envFiles[name]})
		if err != nil {
			return nil, err
		}
		d := ports.ServiceDefinition{Service: name, Declared: digest(data)}
		onDisk, err := os.ReadFile(m.definitionPath(name))
		switch {
		case err == nil:
			d.Running = []string{digest(onDisk)}
		case !os.IsNotExist(err):
			return nil, domain.Internal(err, "cannot read %s", m.definitionPath(name))
		}
		out = append(out, d)
	}
	return out, nil
}
