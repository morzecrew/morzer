package scm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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
// what the configuration registers now with what is there: the definition on
// disk, and the command and account SCM holds, so an operator's edit to
// either is drift as a release's change is (row 26). The start type is left
// out, since a service an operator disabled is scm.held's. Programs are found
// without writing a copy.
func (r *Runtime) DefinitionDrift(_ context.Context, cfg ports.RuntimeConfig) ([]ports.ServiceDefinition, error) {
	if err := r.onWindows(); err != nil {
		return nil, err
	}
	p, err := r.plan(cfg)
	if err != nil {
		return nil, err
	}
	defs, err := p.Resolve(cfg, r.lookup(cfg))
	if err != nil {
		return nil, err
	}
	m := r.manager(cfg)
	copyPath, err := m.runner(false)
	if err != nil {
		return nil, err
	}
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
		account := ""
		if def.User == localSystem {
			account = localSystem
		}
		path := m.definitionPath(name)
		d := ports.ServiceDefinition{Service: name, Declared: driftDigest(data, command(copyPath, path), account)}
		onDisk, err := os.ReadFile(path) // the installation's own definition
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, domain.Internal(err, "cannot read %s", path)
		}
		st, exists, err := m.host.Query(m.name(name))
		if err != nil {
			return nil, err
		}
		if onDisk != nil && exists {
			d.Running = []string{driftDigest(onDisk, st.Config.Command, st.Config.Account)}
		}
		out = append(out, d)
	}
	return out, nil
}

// driftDigest is the digest of a service's definition and the command and
// account SCM runs it with.
func driftDigest(definition []byte, command, account string) string {
	return digest(append(append([]byte{}, definition...), "\x00"+command+"\x00"+account...))
}
