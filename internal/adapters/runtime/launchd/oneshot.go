package launchd

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// outputTailLines is how many of a run's last lines Output keeps, and
// lineLimit how much of each.
const (
	outputTailLines = 20
	lineLimit       = 4096
)

// RunOneShot runs a service's program once, as its user, through launchd: a
// job of the run's own, labelled `<label>.run`, never kept alive, bootstrapped
// and kickstarted, then read with `print` until the run it started has ended
// (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, the task run). Its two streams go to files of the run's
// own, created empty for its user before it starts, and removed with its
// plist once it is read. A timeout above zero bounds the run, which is booted
// out when it is spent.
func (r *Runtime) RunOneShot(ctx context.Context, cfg ports.RuntimeConfig, service string, opts ports.RunOptions) (ports.ExitResult, error) {
	started := time.Now()
	p, err := r.plan(cfg)
	if err != nil {
		return ports.ExitResult{}, err
	}
	def, err := p.OneShot(service, cfg.Env, r.locate(cfg), opts)
	if err != nil {
		return ports.ExitResult{}, err
	}
	// A task may run before the first Up, as a migration does.
	if err := r.identities(ctx, cfg.Product, p, true); err != nil {
		return ports.ExitResult{}, err
	}
	if err := p.Prepare(ctx, r.manager(cfg), r.health, cfg, r.locate(cfg), service); err != nil {
		return ports.ExitResult{}, err
	}
	// A service declared to restart would otherwise run forever under
	// KeepAlive, and a run is never loaded at boot.
	def.Restart, def.AtBoot = "no", false

	m := r.manager(cfg)
	label := m.label(service) + ".run"
	what := "the one-shot " + service
	plist := filepath.Join(m.ownDir, label+".plist")
	stdout, stderr := filepath.Join(m.logDir, label+".out"), filepath.Join(m.logDir, label+".err")
	data, err := render(label, stdout, stderr, def)
	if err != nil {
		return ports.ExitResult{}, err
	}
	// What a run before this one left, from a manager that stopped mid-run.
	if err := m.bootout(ctx, label, what, def.StopTimeout); err != nil {
		return ports.ExitResult{}, err
	}
	defer func() {
		// Cancelled, failed or not, what the run made and loaded goes.
		clean := context.WithoutCancel(ctx)
		_ = m.bootout(clean, label, what, def.StopTimeout)
		for _, path := range []string{plist, stdout, stderr} {
			_ = os.Remove(path)
		}
	}()
	for _, name := range []string{filepath.Base(stdout), filepath.Base(stderr)} {
		if err := m.logFile(ctx, def.User, def.Group, name, true); err != nil {
			return ports.ExitResult{}, err
		}
	}
	if err := atomicfs.WriteFile(plist, data, 0o644); err != nil {
		return ports.ExitResult{}, err
	}

	if err := m.ctl.Bootstrap(ctx, plist); err != nil {
		return ports.ExitResult{}, err
	}
	if err := m.ctl.Kickstart(ctx, label, false); err != nil {
		return ports.ExitResult{}, err
	}
	props, err := r.waitRun(ctx, m.ctl.Print, label, what, opts.Timeout)
	if err != nil {
		// A run stopped part way, out of time or cancelled, keeps what it
		// printed until then (RFC 0035 decision 21). Read once launchd has
		// stopped it, as the deferred bootout would anyway, so nothing
		// writes the streams while they are read.
		_ = m.bootout(context.WithoutCancel(ctx), label, what, def.StopTimeout)
	}

	out := ports.ExitResult{Duration: time.Since(started)}
	var outTail, errTail []string
	var cut bool
	out.Stdout, outTail, cut = readStream(stdout)
	out.Truncated = cut
	out.Stderr, errTail, cut = readStream(stderr)
	out.Truncated = out.Truncated || cut
	tail := append(outTail, errTail...)
	if len(tail) > outputTailLines {
		tail = tail[len(tail)-outputTailLines:]
	}
	out.Output = strings.Join(tail, "\n")
	// Read from files rather than through the runner, so scrubbed here as
	// the runner scrubs what it captures.
	out.Stdout = exec.Redact(r.redact, out.Stdout)
	out.Stderr = exec.Redact(r.redact, out.Stderr)
	out.Output = exec.Redact(r.redact, out.Output)
	if err != nil {
		return out, err
	}

	// A program launchd could not start is not a run that failed: an
	// unsigned binary, a missing user or working directory read alike.
	if props["job state"] == "spawn failed" {
		return out, domain.RuntimeError(nil, "launchd could not start %s: last exit code = %s", what, props["last exit code"]).
			WithHint("run `launchctl print system/%s` while it runs, or check the program is signed and its user exists",
				m.label(service))
	}
	n, ok := exitStatus(props)
	if !ok {
		return out, domain.RuntimeError(nil, "launchd reported no exit status for %s: %q", what, props["last exit code"])
	}
	out.ExitCode = n
	return out, nil
}

// waitRun reads label until the run kickstart started has ended: `runs` at
// least 1 and `state` not running. A timeout above zero bounds it.
func (r *Runtime) waitRun(ctx context.Context, print func(context.Context, string) (map[string]string, bool, error),
	label, what string, timeout time.Duration) (map[string]string, error) {
	wait, cancel := ctx, context.CancelFunc(func() {})
	if timeout > 0 {
		wait, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()
	for {
		props, loaded, err := print(wait, label)
		if err != nil && wait.Err() == nil {
			return nil, err
		}
		if err == nil && !loaded {
			return nil, domain.RuntimeError(nil, "launchd unloaded %s before it ended", what)
		}
		// A spawn that failed may count no run.
		if runs, _ := strconv.Atoi(props["runs"]); err == nil &&
			(runs >= 1 && props["state"] == "not running" || props["job state"] == "spawn failed") {
			return props, nil
		}
		select {
		case <-wait.Done():
			if ctx.Err() != nil {
				return nil, domain.Interrupted("%s was cancelled", what)
			}
			return nil, domain.RuntimeError(nil, "%s did not finish within %s", what, timeout)
		case <-time.After(r.poll):
		}
	}
}

// readStream is a run's stream as written, its head kept up to the runner's
// bound, and its last non-blank lines, each kept to lineLimit bytes, so a
// stream of any size is read in bounded memory.
func readStream(path string) (text string, tail []string, truncated bool) {
	f, err := os.Open(path) //nolint:gosec // a file of the run's own, under the installation's log directory
	if err != nil {
		return "", nil, false
	}
	defer func() { _ = f.Close() }()
	var head, line strings.Builder
	rd := bufio.NewReader(f)
	for {
		frag, err := rd.ReadSlice('\n')
		if room := exec.DefaultMaxCapture - head.Len(); room < len(frag) {
			truncated = true
			head.Write(frag[:max(room, 0)])
		} else {
			head.Write(frag)
		}
		if room := lineLimit - line.Len(); room > 0 {
			line.Write(frag[:min(room, len(frag))])
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if s := strings.TrimRight(line.String(), "\r\n"); strings.TrimSpace(s) != "" {
			tail = append(tail, s)
			if len(tail) > outputTailLines {
				tail = tail[1:]
			}
		}
		line.Reset()
		if err != nil {
			truncated = truncated || !errors.Is(err, io.EOF)
			break
		}
	}
	return strings.TrimSuffix(head.String(), "\n"), tail, truncated
}
