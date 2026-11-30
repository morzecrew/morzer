package s3

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"golang.org/x/net/proxy"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// A target that names proxies is reached through them alone (RFC 0066).
//
// The transport never reads HTTPS_PROXY or NO_PROXY, and has no way to dial
// the store directly: the plaintext dial refuses, and the TLS dial tunnels
// through each proxy in turn. The next proxy is tried only while no request has
// been sent -- the proxy unreachable or refusing, its handshake failing, its
// connection to the store failing, TLS through it failing, or all of it taking
// longer than proxyAttempt -- so a request that went out is never moved to
// another path.

// proxyAttempt bounds one proxy's attempt: its tunnel and the TLS handshake
// through it. The transport's own handshake timeout does not apply to a dial
// that does its own TLS, and a proxy that accepts and never answers would
// otherwise hold the connection with the next proxy never tried.
var proxyAttempt = 30 * time.Second

// proxiedConn is a TLS connection to the store and the proxy carrying it.
type proxiedConn struct {
	net.Conn
	position int
	url      string
}

// proxiesFailed is every proxy tried for one connection, and why each failed.
type proxiesFailed struct {
	addr   string
	failed []string
}

func (e *proxiesFailed) Error() string {
	return fmt.Sprintf("no proxy reached %s: %s", e.addr, strings.Join(e.failed, "; "))
}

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
		return dialProxied(ctx, routes, base, addr)
	}

	rt := observing{inner: tr}
	if t.proxied == nil {
		t.proxied = map[string]proxied{}
	}
	t.proxied[key] = proxied{routes: slices.Clone(routes), rt: rt}
	return rt, nil
}

// dialProxied opens a TLS connection to addr through the first proxy that
// carries one, trying them in order.
func dialProxied(ctx context.Context, routes []ports.ProxyRoute, base *tls.Config, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	failed := make([]string, 0, len(routes))
	for n, route := range routes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		conn, err := attempt(ctx, route, base, host, addr)
		if err == nil {
			return &proxiedConn{Conn: conn, position: n + 1, url: route.URL}, nil
		}
		failed = append(failed, fmt.Sprintf("%s: %v", route.URL, err))
	}
	return nil, &proxiesFailed{addr: addr, failed: failed}
}

// attempt opens a TLS connection to addr through one proxy within
// proxyAttempt. The bound covers the attempt only: the connection it returns
// carries no deadline, and one that failed is closed.
func attempt(ctx context.Context, route ports.ProxyRoute, base *tls.Config, host, addr string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, proxyAttempt)
	defer cancel()
	conn, err := dialThrough(ctx, route, addr)
	if err != nil {
		return nil, err
	}
	cfg := base.Clone()
	cfg.ServerName = host
	secured := tls.Client(conn, cfg)
	if err := secured.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return secured, nil
}

// dialThrough opens a tunnel to addr through one proxy. addr's host is handed
// to the proxy as a name, so the proxy resolves it and no lookup is made here.
func dialThrough(ctx context.Context, route ports.ProxyRoute, addr string) (net.Conn, error) {
	u, err := domain.ParseProxy(route.URL)
	if err != nil {
		return nil, err
	}
	forward := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	login := route.Username != "" || route.Password != ""

	if u.Scheme != "http" {
		var auth *proxy.Auth
		if login {
			auth = &proxy.Auth{User: route.Username, Password: route.Password}
		}
		dialer, err := proxy.SOCKS5("tcp", u.Host, auth, forward)
		if err != nil {
			return nil, err
		}
		contextual, ok := dialer.(proxy.ContextDialer)
		if !ok {
			return nil, errors.New("the SOCKS5 dialer cannot be cancelled")
		}
		return contextual.DialContext(ctx, "tcp", addr)
	}

	conn, err := forward.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, err
	}
	if err := connect(ctx, conn, route, login, addr); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// connect asks an HTTP proxy for a tunnel to addr.
func connect(ctx context.Context, conn net.Conn, route ports.ProxyRoute, login bool, addr string) error {
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()

	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: addr},
		Host:   addr,
		Header: http.Header{},
	}
	if login {
		req.Header.Set("Proxy-Authorization", "Basic "+
			base64.StdEncoding.EncodeToString([]byte(route.Username+":"+route.Password)))
	}
	if err := req.Write(conn); err != nil {
		return err
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the proxy answered %s", resp.Status)
	}
	if reader.Buffered() > 0 {
		return errors.New("the proxy sent data before the tunnel opened")
	}
	return nil
}

// observing tells a request's ProxyObserver which proxy carried it.
type observing struct {
	inner http.RoundTripper
}

func (o observing) RoundTrip(req *http.Request) (*http.Response, error) {
	if observe := ports.ProxyObserverFrom(req.Context()); observe != nil {
		trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
			if conn, ok := info.Conn.(*proxiedConn); ok {
				observe(conn.position, conn.url, info.Reused)
			}
		}}
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	}
	return o.inner.RoundTrip(req)
}
