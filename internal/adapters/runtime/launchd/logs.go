package launchd

import (
	"context"
	"io"
	"slices"

	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Logs streams each service's log file, every line framed with the service's
// name where the port puts a container, padded to the longest (§5.5). launchd
// writes a line with no instant, so a request for one, by Timestamps or by
// Since, is refused (decision 24, and its entry for Since). Closing the
// reader ends a followed stream. A failed first start's logs are read though
// its services are gone (nativehost.SelectLogs).
func (r *Runtime) Logs(ctx context.Context, cfg ports.RuntimeConfig, opts ports.LogOptions) (io.ReadCloser, error) {
	if opts.Timestamps || !opts.Since.IsZero() {
		return nil, domain.RuntimeError(domain.ErrUnsupported,
			"launchd writes a service's output with no times, so its log lines carry no instant")
	}
	m := r.manager(cfg)
	installed, err := m.Installed(ctx)
	if err != nil {
		return nil, err
	}
	p, _ := r.plan(cfg) // a release that does not read adds no service
	names, err := nativehost.SelectLogs(installed, opts.Services, Name, p, m.logPath)
	if err != nil {
		return nil, err
	}
	if len(opts.Services) == 0 {
		slices.Reverse(names)
	}
	return nativehost.Logs{Path: m.logPath, Poll: r.poll}.Open(ctx, names, opts), nil
}
