// Package dnshint reads a sync hint through the system resolver (#482).
package dnshint

import (
	"context"
	"net"
	"time"

	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.HintResolver = (*Resolver)(nil)

// Resolver reads TXT strings with the system's resolver, bounded in time so a
// resolver that does not answer delays a tick and fails nothing.
type Resolver struct {
	resolver *net.Resolver
	timeout  time.Duration
}

// New is the system's resolver, waiting at most ten seconds.
func New() *Resolver { return &Resolver{resolver: net.DefaultResolver, timeout: 10 * time.Second} }

// LookupTXT reads the TXT strings at name, one per record.
func (r *Resolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	return r.resolver.LookupTXT(ctx, name)
}
