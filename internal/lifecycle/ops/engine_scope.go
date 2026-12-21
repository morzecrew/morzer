package ops

import (
	"context"
	"errors"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/preflight"
	"github.com/morzecrew/morzer/internal/ports"
)

// checkEngineScope fails a user installation whose engine is not the user's
// own (RFC 0023 row 32): there it would share a project, its containers and its
// named volumes, with the system's installation of the same product. A probe
// that cannot run warns, since the runtime checks say why the engine does not
// answer.
func (d *Deps) checkEngineScope(prober ports.EngineScopeProber) preflight.Check {
	return preflight.Check{
		ID:          "runtime.engine-scope",
		Category:    preflight.CategoryRuntime,
		Description: "the container engine of a user installation is the user's own",
		Fatal:       true,
		Run: func(ctx context.Context) events.CheckResult {
			err := prober.ProbeEngineScope(ctx)
			e := domain.AsError(err)
			switch {
			case err == nil:
				return preflight.OK("the engine is this user's own")
			case errors.Is(err, domain.ErrPreflight):
				return preflight.Fail(e.Hint, "%s", e.Message)
			}
			return preflight.Warn(e.Hint, "%s; nothing was probed", e.Message)
		},
	}
}

// engineScopeProber is the runtime's probe when this is a user installation
// and the runtime has one.
func (d *Deps) engineScopeProber() (ports.EngineScopeProber, bool) {
	prober, ok := d.Runtime.(ports.EngineScopeProber)
	return prober, ok && d.Paths.UserLayout()
}

// refuseAnotherTree refuses an installation whose product the runtime runs on
// this host for another tree, naming it: a runtime that names what it makes by
// the product alone gives a tree under --root and the machine's installation
// one group, one set of labels and their disables, one project, so a host
// runs a product from one tree only (#871 to #874). Asked by `init` before
// anything is created, by each command that brings the product up or runs its
// task before it journals anything, and by every render of the secrets before
// a file is written; never by what takes the product down, which is the way
// out. A probe that cannot run does not refuse, as refuseUnfitRuntime's does
// not, whatever it wraps: on a Mac, the docker CLI is refused as unsettled
// until `init` creates the directory it is kept in.
func (d *Deps) refuseAnotherTree(ctx context.Context) error {
	prober, ok := d.Runtime.(ports.TreeProber)
	if !ok {
		return nil
	}
	if err := prober.ProbeTrees(ctx, d.Paths); err != nil && domain.AsError(err).Code == domain.CodePreflight {
		return err
	}
	return nil
}

// bringsUp are the operations refuseAnotherTree refuses before they take the
// deployment lock: each registers the product's services or runs a task.
var bringsUp = map[domain.OperationType]bool{
	domain.OpTypeApply: true, domain.OpTypeStart: true, domain.OpTypeUpdate: true,
	domain.OpTypeRollback: true, domain.OpTypeRestore: true, domain.OpTypeTask: true,
}

// treesProbed marks the context of an operation refuseAnotherTree has asked
// about, so its render of the secrets does not ask again.
type treesProbed struct{}

// refuseUnfitRuntime refuses a command on a runtime this host cannot run the
// installation with, before it changes anything: a tool older than the runtime
// can drive (refuseOldTools), or, for a user installation, an engine that is
// not the user's own (RFC 0023 row 32). `init`, before anything is created,
// every command that takes the deployment lock, once it holds it, and `exec`.
// Each asks in its own environment, so a unit's command is asked about the
// daemon the unit reaches, whatever the shell that ran `init` reached. A probe
// that cannot run does not refuse: a command that needs the engine fails when
// it is not answered, an installation with no release needs none yet, and
// doctor reports why.
func (d *Deps) refuseUnfitRuntime(ctx context.Context) error {
	if err := d.refuseOldTools(ctx); err != nil {
		return err
	}
	prober, ok := d.engineScopeProber()
	if !ok {
		return nil
	}
	if err := prober.ProbeEngineScope(ctx); errors.Is(err, domain.ErrPreflight) {
		return err
	}
	return nil
}
