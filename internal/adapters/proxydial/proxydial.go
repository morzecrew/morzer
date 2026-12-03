// Package proxydial opens a TLS connection through a list of proxies, tried
// in order and never bypassed (RFC 0066). The next proxy is tried only while
// nothing has been sent -- the proxy unreachable or refusing, its handshake
// failing (TLS with an https:// proxy included, RFC 0072), its connection to
// the far end failing, TLS through it failing, or all of it taking longer
// than Attempt -- so a request that went out is never moved to another path.
// Nothing here dials the far end directly.
package proxydial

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
	"strings"
	"time"

	"golang.org/x/net/proxy"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Attempt bounds one proxy's attempt: its tunnel and the TLS handshake
// through it. A transport's own handshake timeout does not apply to a dial
// that does its own TLS, and a proxy that accepts and never answers would
// otherwise hold the connection with the next proxy never tried.
var Attempt = 30 * time.Second

// Conn is a TLS connection to the far end and the proxy carrying it: its
// 1-based position in the routes, and its URL.
type Conn struct {
	net.Conn
	Position int
	URL      string
}

// Failed is every proxy tried for one connection, and why each failed.
type Failed struct {
	Addr   string
	Failed []string
}

func (e *Failed) Error() string {
	return fmt.Sprintf("no proxy reached %s: %s", e.Addr, strings.Join(e.Failed, "; "))
}

// Dial opens a TLS connection to addr through the first proxy that carries
// one, trying them in order.
func Dial(ctx context.Context, routes []ports.ProxyRoute, base *tls.Config, addr string) (net.Conn, error) {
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
			return &Conn{Conn: conn, Position: n + 1, URL: route.URL}, nil
		}
		failed = append(failed, fmt.Sprintf("%s: %v", route.URL, err))
	}
	return nil, &Failed{Addr: addr, Failed: failed}
}

// attempt opens a TLS connection to addr through one proxy within
// Attempt. The bound covers the attempt only: the connection it returns
// carries no deadline, and one that failed is closed.
func attempt(ctx context.Context, route ports.ProxyRoute, base *tls.Config, host, addr string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, Attempt)
	defer cancel()
	conn, err := dialThrough(ctx, route, base, addr)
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
// An https:// proxy is verified against base's roots, those the far end is
// verified against (RFC 0072 decision 7).
func dialThrough(ctx context.Context, route ports.ProxyRoute, base *tls.Config, addr string) (net.Conn, error) {
	u, err := domain.ParseProxy(route.URL)
	if err != nil {
		return nil, err
	}
	forward := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	login := route.Username != "" || route.Password != ""

	if u.Scheme != "http" && u.Scheme != "https" {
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
	if u.Scheme == "https" {
		// Built fresh, never cloned from base, which carries the far end's
		// name and ALPN (decision 8). CONNECT is HTTP/1.1, so no ALPN.
		secured := tls.Client(conn, &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    base.RootCAs,
			ServerName: u.Hostname(),
		})
		if err := secured.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("TLS with the proxy: %w", err)
		}
		conn = secured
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
	// Any 2xx opens the tunnel (RFC 9110 §9.3.6).
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("the proxy answered %s", resp.Status)
	}
	if reader.Buffered() > 0 {
		return errors.New("the proxy sent data before the tunnel opened")
	}
	return nil
}

// Observing tells a request's ProxyObserver which of the target's proxies
// carried it, or position 0 when none of them did: the request went directly,
// or, without proxies of the target's own, through one the environment names
// (HTTPS_PROXY), which has no position. The s3 and git targets share it.
func Observing(inner http.RoundTripper) http.RoundTripper { return observing{inner: inner} }

type observing struct {
	inner http.RoundTripper
}

func (o observing) RoundTrip(req *http.Request) (*http.Response, error) {
	if observe := ports.ProxyObserverFrom(req.Context()); observe != nil {
		trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
			position, proxyURL := 0, ""
			if conn, ok := info.Conn.(*Conn); ok {
				position, proxyURL = conn.Position, conn.URL
			}
			observe(position, proxyURL, info.Reused)
		}}
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
	}
	return o.inner.RoundTrip(req)
}
