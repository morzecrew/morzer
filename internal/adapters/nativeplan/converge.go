package nativeplan

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Installed is a service of the installation its service manager has: the
// digest and the dependencies its definition records, the digest empty when
// none records one, whether it runs, and the digest of the definition a
// running service was started from, whether its definition is where the
// manager starts it at boot, and whether an operator holds it stopped outside
// morzer. Loaded differs from Digest while a
// written definition waits for a restart, as after one that failed, and is
// empty when the service is not running or the manager cannot tell, which
// restarts it (§5.4).
type Installed struct {
	Service   string
	Digest    string
	DependsOn []string
	Running   bool
	Loaded    string
	AtBoot    bool
	Held      bool
}

// Manager is a native service manager, scoped to one installation's services.
//
// Each method returns once its transition is done, or once the service's stop
// timeout has passed. Installed reports what is on disk and what is loaded,
// and the next Converge reconciles from both rather than from what it last
// did (§5.4).
type Manager interface {
	Installed(ctx context.Context) ([]Installed, error)
	// Write replaces a service's definition, recording its digest and its
	// dependencies where Installed reads them back; a running service keeps
	// the old definition until it is restarted.
	Write(ctx context.Context, def Definition) error
	Start(ctx context.Context, service string) error
	Restart(ctx context.Context, service string) error
	Remove(ctx context.Context, service string) error
}

// Converge brings the manager to the plan, restarting only what changed
// (decision 4).
//
// In start order, each service in scope is written when its record differs
// from the plan's definition, its depends_on included, so that the order it
// is removed in stays current, and whether it is started at boot, which
// restarts nothing (decision 28). It is started when it is not running, and
// restarted when it runs anything but the plan's definition or when
// ForceRecreate names it; otherwise it is left running. A restart does not
// cascade: a dependant whose own definition is unchanged keeps running while
// its dependency is replaced. Each service it
// starts is waited for, its health checks passing, before the next, and a
// service is started only once each service it depends on is ready, one left
// alone included, so a dependant never starts beside a dependency whose checks
// fail (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, review of #638). Services the plan does not start
// are removed last, once the rest pass their checks, so a renamed guard
// leaves no gap (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, converge), and only by an Up of the whole
// plan.
//
// Nothing is called before the refusals: an `env` secret the adapter cannot
// deliver, and a definition that does not resolve.
func (p Plan) Converge(ctx context.Context, m Manager, health ports.HealthWaiter,
	cfg ports.RuntimeConfig, locate Locate, opts ports.UpOptions) error {
	// One deadline, from the start of the Up, bounds every wait in it, so
	// WaitTimeout is the whole wait however many services start
	// (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, review of #638). Zero leaves the context's.
	waitCtx := ctx
	if opts.WaitTimeout > 0 {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, opts.WaitTimeout)
		defer cancel()
	}
	defs, err := p.Refusals(cfg, locate, opts.Services)
	if err != nil {
		return err
	}
	installed, err := m.Installed(ctx)
	if err != nil {
		return err
	}
	have := make(map[string]Installed, len(installed))
	for _, i := range installed {
		have[i.Service] = i
	}

	// Held is a service an operator stopped outside morzer, or one that
	// depends on such a service, directly or through another: started, it
	// would run without what it depends on (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, decision 27's
	// entry from the review of #641).
	held := map[string]bool{}
	for _, name := range p.start {
		held[name] = have[name].Held ||
			slices.ContainsFunc(p.Services[name].DependsOn, func(d string) bool { return held[d] })
	}

	scope := p.Scope(opts.Services)
	ready := map[string]bool{}
	for _, name := range p.start {
		if !scope[name] {
			continue
		}
		def, now := defs[name], have[name]
		_, known := have[name]
		forced := opts.ForceRecreate && (len(opts.Services) == 0 || slices.Contains(opts.Services, name))
		// What is written and what runs are reconciled apart: a restart that
		// failed leaves the old definition running under the new one (§5.4).
		write := !known || now.Digest != def.Digest || !sameSet(now.DependsOn, def.DependsOn) ||
			now.AtBoot != def.AtBoot
		var run func(context.Context, string) error
		switch {
		case held[name]:
			// An operator stopped it, or what it depends on, outside
			// morzer, and it stays as they left it (decision 27).
		case !now.Running:
			run = m.Start
		case now.Loaded != def.Digest || forced:
			run = m.Restart
		}
		if run == nil {
			if write {
				if err := m.Write(ctx, def); err != nil {
					return err
				}
			}
			continue
		}
		for _, d := range p.Services[name].DependsOn {
			if !ready[d] {
				if err := p.wait(waitCtx, health, defs[d]); err != nil {
					return err
				}
				ready[d] = true
			}
		}
		if write {
			if err := m.Write(ctx, def); err != nil {
				return err
			}
		}
		if err := run(ctx, name); err != nil {
			return err
		}
		if err := p.wait(waitCtx, health, def); err != nil {
			return err
		}
		ready[name] = true
	}

	// What replaces a removed service may lie outside an Up's limit, so
	// only an Up of the whole plan removes (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, review of
	// #638).
	if !opts.RemoveOrphans || len(opts.Services) > 0 {
		return nil
	}
	// A task has no installed definition, so one held under a task's name
	// is what a release that made the service a task left behind
	// (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, review of #640).
	dropped := map[string]Installed{}
	for name, i := range have {
		if s, declared := p.Services[name]; !declared || s.OneShot {
			dropped[name] = i
		}
	}
	// A replacement an earlier Up left running may still fail its checks, so
	// nothing goes until every declared service has passed them in this Up
	// (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, review of #638).
	if len(dropped) > 0 {
		for _, name := range p.start {
			if !ready[name] {
				if err := p.wait(waitCtx, health, defs[name]); err != nil {
					return err
				}
			}
		}
	}
	for _, name := range removalOrder(dropped) {
		if err := m.Remove(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

// removalOrder is the order services a release dropped are removed in:
// dependants first, by what each recorded when it was written, as §5.4 stops
// services in reverse, and by name among those free to go. A cycle, which no
// plan writes, is removed by name.
func removalOrder(dropped map[string]Installed) []string {
	var order []string
	left := maps.Clone(dropped)
	for len(left) > 0 {
		var free []string
		for name := range left {
			needed := false
			for otherName, other := range left {
				if otherName != name && slices.Contains(other.DependsOn, name) {
					needed = true
					break
				}
			}
			if !needed {
				free = append(free, name)
			}
		}
		if len(free) == 0 {
			free = slices.Collect(maps.Keys(left))
		}
		slices.Sort(free)
		for _, name := range free {
			delete(left, name)
		}
		order = append(order, free...)
	}
	return order
}

// sameSet reports whether a and b hold the same names, in any order.
func sameSet(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// Refusals is what Converge refuses before it calls the manager: an `env`
// secret the adapter cannot deliver, a definition that does not resolve, and
// a service named that the plan does not define or only runs as a task. It
// gives the resolved definitions. An adapter that changes anything before
// Converge asks it first, so a refused Up changes nothing.
func (p Plan) Refusals(cfg ports.RuntimeConfig, locate Locate, names []string) (map[string]Definition, error) {
	if len(cfg.EnvFiles) > 0 && !p.rules.EnvSecrets {
		return nil, domain.ValidationError(nil, "the services %s take a secret as an environment variable, "+
			"which this runtime cannot deliver", domain.JoinAnd(slices.Sorted(maps.Keys(cfg.EnvFiles)))).
			WithHint("deliver the secret as a file; a service definition is readable by every local user")
	}
	defs, err := p.Resolve(cfg, locate)
	if err != nil {
		return nil, err
	}
	for _, s := range names {
		svc, ok := p.Services[s]
		if !ok {
			return nil, domain.Usage("the release defines no service %q", s)
		}
		if svc.OneShot {
			return nil, domain.Usage("service %q is a one-shot task, which a task or an operation runs and "+
				"nothing starts", s)
		}
	}
	return defs, nil
}

// Scope is the services an `Up` limited to names converges: those, and what
// they depend on, as Compose starts a service's dependencies. No names is
// every service.
func (p Plan) Scope(names []string) map[string]bool {
	in := map[string]bool{}
	if len(names) == 0 {
		for _, s := range p.start {
			in[s] = true
		}
		return in
	}
	queue := slices.Clone(names)
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		if in[s] {
			continue
		}
		in[s] = true
		queue = append(queue, p.Services[s].DependsOn...)
	}
	return in
}

// wait holds until a started service's health checks pass. A service with no
// check is ready once its manager says it is running, which Start returning
// already means.
func (p Plan) wait(ctx context.Context, health ports.HealthWaiter, def Definition) error {
	checks := p.Services[def.Service].Health
	if len(checks) == 0 {
		return nil
	}
	specs := make([]ports.CheckSpec, len(checks))
	for i, c := range checks {
		if c.Name == "" {
			c.Name = fmt.Sprintf("%s.health[%d]", def.Service, i)
		}
		specs[i] = ports.CheckSpec{Check: c, WorkingDir: def.WorkingDir}
	}
	results, err := health.WaitReady(ctx, specs)
	if err != nil {
		return domain.RuntimeError(err, "service %q did not become healthy: %v", def.Service, err)
	}
	for _, r := range results {
		if !r.OK {
			return domain.RuntimeError(nil, "service %q did not become healthy: %s: %s", def.Service, r.Name, r.Message)
		}
	}
	return nil
}

// Prepare readies what a run of service depends on, as an Up readies a
// dependant's: each is converged, then waited for until its checks pass, so
// a migration finds its database up, as `compose run` and Quadlet's transient
// unit start it (ops.runOneShot). The service itself is not started. One an
// operator stopped, directly or through another, refuses the run and stays
// stopped, as an Up leaves it and its dependants (decision 27).
func (p Plan) Prepare(ctx context.Context, m Manager, health ports.HealthWaiter, cfg ports.RuntimeConfig,
	locate Locate, service string) error {
	deps := p.Services[service].DependsOn
	if len(deps) == 0 {
		return nil
	}
	installed, err := m.Installed(ctx)
	if err != nil {
		return err
	}
	scope := p.Scope(deps)
	for _, i := range installed {
		if i.Held && scope[i.Service] {
			return domain.ValidationError(nil, "service %q, which %q depends on, is stopped, so it was not run",
				i.Service, service).
				WithHint("run `morzer start` to start it again, then run this once more")
		}
	}
	if err := p.Converge(ctx, m, health, cfg, locate, ports.UpOptions{Services: deps}); err != nil {
		return err
	}
	defs, err := p.Resolve(cfg, locate)
	if err != nil {
		return err
	}
	for _, d := range deps {
		if err := p.wait(ctx, health, defs[d]); err != nil {
			return err
		}
	}
	return nil
}

// OneShot is what RunOneShot runs a service by: its program once, with the
// caller's argv in place of its args, and the caller's environment over its
// own. Any declared service may be run so, as Quadlet's row 60 has it. A
// task's input files are refused, since nothing here can put a host file into
// a program's view (§5.4).
func (p Plan) OneShot(service string, env map[string]string, locate Locate, opts ports.RunOptions) (Definition, error) {
	if len(opts.Mounts) > 0 {
		return Definition{}, domain.ValidationError(domain.ErrUnsupported,
			"service %q is a native program, which cannot be given a task's input files", service)
	}
	s, ok := p.Services[service]
	if !ok {
		return Definition{}, domain.Usage("the release defines no service %q", service)
	}
	// What the caller replaces is never read, so it need not resolve.
	if len(opts.Argv) > 0 {
		s.Args = nil
	}
	if len(opts.Env) > 0 {
		s.Environment = maps.Clone(s.Environment)
		for k := range opts.Env {
			delete(s.Environment, k)
		}
	}
	def, err := p.resolve(s, env, locate, false)
	if err != nil {
		return Definition{}, err
	}
	if len(opts.Argv) > 0 {
		def.Args = slices.Clone(opts.Argv)
	}
	if len(opts.Env) > 0 && def.Environment == nil {
		def.Environment = map[string]string{}
	}
	maps.Copy(def.Environment, opts.Env)
	return def, nil
}
