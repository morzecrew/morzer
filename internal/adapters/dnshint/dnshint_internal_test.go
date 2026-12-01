package dnshint

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/ports"
)

// A resolver that never answers delays the read by the bound and no more:
// the hint is then unreadable, and the tick goes on (#482).
func TestAResolverThatNeverAnswersIsBoundedInTime(t *testing.T) {
	r := &Resolver{timeout: 100 * time.Millisecond, resolver: &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}}
	start := time.Now()
	_, err := r.LookupTXT(context.Background(), "hint.example.org", ports.HintLookup{})
	elapsed := time.Since(start)
	require.Error(t, err)
	var dnsErr *net.DNSError
	assert.True(t, errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &dnsErr) && dnsErr.IsTimeout),
		"not a timeout: %v", err)
	assert.Less(t, elapsed, time.Second, "the read outlasted its bound")
}

func TestNewReadsThroughTheSystemResolver(t *testing.T) {
	r := New()
	assert.Same(t, net.DefaultResolver, r.resolver)
	assert.Equal(t, 10*time.Second, r.timeout)
}
