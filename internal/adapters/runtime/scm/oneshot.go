package scm

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// RunOneShot runs a service's program once, as an account of the run's own,
// through SCM: a service Morzer.<installation>.<service>.run, registered to
// start on demand with restart no, started, and read until it has stopped
// (p6#11). Its account reads what the service's reads. The program's two
// streams go to files of the run's own (p6#12). What a run before this one
// left is removed first, and what this one made once it is read. A timeout
// above zero bounds the run, which is stopped when it is spent.
func (r *Runtime) RunOneShot(ctx context.Context, cfg ports.RuntimeConfig, service string, opts ports.RunOptions) (_ ports.ExitResult, err error) {
	started := time.Now()
	if err := r.onWindows(); err != nil {
		return ports.ExitResult{}, err
	}
	p, err := r.plan(cfg)
	if err != nil {
		return ports.ExitResult{}, err
	}
	def, err := p.OneShot(service, cfg.Env, r.locate(cfg), opts)
	if err != nil {
		return ports.ExitResult{}, err
	}
	m := r.manager(cfg)
	if err := m.refuseHeld(p, service); err != nil {
		return ports.ExitResult{}, err
	}
	if err := p.Prepare(ctx, m, r.health, cfg, r.locate(cfg), service); err != nil {
		return ports.ExitResult{}, err
	}
	// A service declared to restart would otherwise run again and again.
	def.Restart, def.AtBoot = "no", false

	name := runName(m.product, service)
	what := "the one-shot " + service
	path, files := m.runFiles(service)
	clean := func(ctx context.Context) error {
		return m.drop(ctx, name, def.StopTimeout, path, files.Stdout, files.Stderr, files.Log)
	}
	// What a run before this one left, from a manager that stopped mid-run.
	if err := clean(ctx); err != nil {
		return ports.ExitResult{}, err
	}
	// Cancelled, failed or not, what the run made goes. A run that did not
	// finish says why it could not be taken away too; one that finished is
	// reported as it finished, since what it changed is done, and what it
	// left is taken away by the next run or the installation's removal.
	finished := false
	defer func() {
		if cerr := clean(context.WithoutCancel(ctx)); cerr != nil && !finished {
			err = errors.Join(err, cerr)
		}
	}()
	if _, err := m.register(ctx, name, def, path, files, startDemand); err != nil {
		return ports.ExitResult{}, err
	}
	if ctx.Err() != nil {
		return ports.ExitResult{}, domain.Interrupted("%s was cancelled", what)
	}
	if err := m.host.Start(name); err != nil {
		return ports.ExitResult{}, err
	}
	st, err := r.waitRun(ctx, m, name, what, opts.Timeout)
	// Finished is a program that ran and exited, with a code of its own.
	finished = err == nil && (st.Win32 == 0 || st.Win32 == errServiceSpecific)
	if err != nil {
		// A run stopped part way, out of time or cancelled, keeps what it
		// printed until then (RFC 0035 decision 21), read once it has
		// stopped, so nothing writes the streams while they are read.
		_ = m.stop(context.WithoutCancel(ctx), name, def.StopTimeout)
	}
	out := nativehost.ReadOutput(files.Stdout, files.Stderr, r.redact)
	out.Duration = time.Since(started)
	if err != nil {
		return out, err
	}
	switch st.Win32 {
	case 0:
		return out, nil
	case errServiceSpecific:
		out.ExitCode = int(st.Specific)
		return out, nil
	case errOperationAborted:
		return out, domain.Interrupted("%s was stopped through SCM before it finished", what)
	}
	// The runner ended the service before the program ran, or ended itself:
	// not a run that failed. Its own lines say why.
	_, said, _ := nativehost.ReadStream(files.Log, r.redact)
	why := ""
	if len(said) > 0 {
		why = ": " + strings.Join(said, "; ")
	}
	return out, domain.RuntimeError(nil, "SCM could not run %s, Windows error %d%s", what, st.Win32, why).
		WithHint("`sc.exe qc %s` while it is registered shows how SCM runs it", name)
}

// waitRun reads name until the run Start started has stopped. A timeout
// above zero bounds it.
func (r *Runtime) waitRun(ctx context.Context, m *manager, name, what string, timeout time.Duration) (status, error) {
	wait, cancel := ctx, context.CancelFunc(func() {})
	if timeout > 0 {
		wait, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()
	for {
		st, ok, err := m.host.Query(name)
		if err != nil {
			return status{}, err
		}
		if !ok {
			return status{}, domain.RuntimeError(nil, "SCM deleted %s before it ended", what)
		}
		if st.State == stateStopped {
			return st, nil
		}
		select {
		case <-wait.Done():
			if ctx.Err() != nil {
				return status{}, domain.Interrupted("%s was cancelled", what)
			}
			return status{}, domain.RuntimeError(nil, "%s did not finish within %s", what, timeout)
		case <-time.After(r.poll):
		}
	}
}
