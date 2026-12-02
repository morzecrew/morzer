package s3

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"

	"github.com/morzecrew/morzer/internal/adapters/proxydial"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// A target that names proxies is reached through them alone (RFC 0066).
//
// The transport never reads HTTPS_PROXY or NO_PROXY, and has no way to dial
// the store directly: the plaintext dial refuses, and the TLS dial tunnels
// through each proxy in turn (internal/adapters/proxydial), so a request that
// went out is never moved to another path.

// proxied is a cached transport and the routes it was built for. The cache is
// keyed on the proxies' URLs; their logins live only in the value, as they do
// in the client that uses it.
type proxied struct {
	routes []ports.ProxyRoute
	rt     http.RoundTripper
}

func proxyKey(routes []ports.ProxyRoute) string {
	urls := make([]string, len(routes))
	for n, r := range routes {
		urls[n] = r.URL
	}
	return strings.Join(urls, "\x00")
}

// proxiedTransport is the connection pool for one list of proxies.
func (t *Target) proxiedTransport(routes []ports.ProxyRoute) (http.RoundTripper, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	key := proxyKey(routes)
	if cached, ok := t.proxied[key]; ok && slices.Equal(cached.routes, routes) {
		return cached.rt, nil
	}
	tr, err := minio.DefaultTransport(true)
	if err != nil {
		return nil, domain.BackupError(err, "cannot build the http transport for a backup target")
	}
	tr.ResponseHeaderTimeout = 60 * time.Second
	tr.IdleConnTimeout = 90 * time.Second
	tr.Proxy = nil
	tr.DialContext = func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("a target reached through a proxy is never dialled directly")
	}
	base := tr.TLSClientConfig
	if base == nil {
		base = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	tr.DialTLSContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
		return proxydial.Dial(ctx, routes, base, addr)
	}

	rt := observing{inner: tr}
	if t.proxied == nil {
		t.proxied = map[string]proxied{}
	}
	t.proxied[key] = proxied{routes: slices.Clone(routes), rt: rt}
	return rt, nil
}

// observing tells a request's ProxyObserver which of the target's proxies
// carried it, or position 0 when none of them did: the request went directly,
// or, without proxies of the target's own, through one the environment names
// (HTTPS_PROXY), which has no position.
type observing struct {
	inner http.RoundTripper
}

func (o observing) RoundTrip(req *http.Request) (*http.Response, error) {
	if observe := ports.ProxyObserverFrom(req.Context()); observe != nil {
		trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
			position, proxyURL := 0, ""
			if conn, ok := info.Conn.(*proxydial.Conn); ok {
				position, proxyURL = conn.Position, conn.URL
			}
			observe(position, proxyURL, info.Reused)
		}}
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	}
	return o.inner.RoundTrip(req)
}
