package s3

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/proxydial"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/proxylab"
)

// storeName is resolvable only by the test proxies, so a request that reached
// the store went through one: there is no address here to dial directly.
const storeName = "store.test"

// store is a TLS server for storeName that counts the requests it was sent.
type store struct {
	addr string
	mu   sync.Mutex
	seen int
}

func startStore(t *testing.T, http2 bool, handler http.HandlerFunc) *store {
	t.Helper()
	cert, certPEM, _ := proxylab.Cert(t, storeName)
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(caFile, certPEM, 0o600))
	t.Setenv("SSL_CERT_FILE", caFile)

	s := &store{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.seen++
		s.mu.Unlock()
		if handler != nil {
			handler(w, r)
			return
		}
		_, _ = io.WriteString(w, r.Proto)
	}))
	srv.EnableHTTP2 = http2
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	s.addr = net.JoinHostPort(storeName, port)
	return s
}

func resolveStore() map[string]string { return map[string]string{storeName: "127.0.0.1"} }

// deadProxy is a proxy URL nothing listens on.
func deadProxy(t *testing.T, scheme string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	return scheme + "://" + addr
}

type observed struct {
	mu    sync.Mutex
	calls []string
}

func (o *observed) observe(ctx context.Context) context.Context {
	return ports.WithProxyObserver(ctx, func(position int, url string, reused bool) {
		o.mu.Lock()
		defer o.mu.Unlock()
		o.calls = append(o.calls, map[bool]string{false: "new", true: "reused"}[reused]+" "+url+" "+string(rune('0'+position)))
	})
}

// get sends one request and returns the protocol the answer came in.
func get(t *testing.T, rt http.RoundTripper, ctx context.Context, method, url string, body io.Reader) (string, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	require.NoError(t, err)
	resp, err := (&http.Client{Transport: rt}).Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.Proto, nil
}

// RFC 0066 §5.8: the first proxy that carries the connection keeps it, the
// store's name is handed to the proxy rather than looked up here, and the
// observer hears which proxy carried each request.
func TestAProxiedTargetGoesThroughItsFirstProxy(t *testing.T) {
	for _, kind := range []string{proxylab.SOCKS5, proxylab.HTTP} {
		t.Run(kind, func(t *testing.T) {
			s := startStore(t, false, nil)
			first := proxylab.Start(t, kind, "", "", resolveStore())
			second := proxylab.Start(t, kind, "", "", resolveStore())
			rt, err := New().proxiedTransport([]ports.ProxyRoute{{URL: first.URL()}, {URL: second.URL()}})
			require.NoError(t, err)

			var seen observed
			ctx := seen.observe(context.Background())
			for range 2 {
				_, err := get(t, rt, ctx, http.MethodGet, "https://"+s.addr+"/", nil)
				require.NoError(t, err)
			}
			assert.Equal(t, []string{s.addr}, first.Targets(), "the proxy was not handed the store's name")
			assert.Empty(t, second.Targets())
			assert.Equal(t, []string{"new " + first.URL() + " 1", "reused " + first.URL() + " 1"}, seen.calls)
		})
	}
}

// The next proxy is tried only before a request is sent: one that isn't
// there, and one that refuses the login.
func TestTheNextProxyCarriesWhenTheFirstCannot(t *testing.T) {
	s := startStore(t, false, nil)
	locked := proxylab.Start(t, proxylab.SOCKS5, "relay", "right", resolveStore())
	working := proxylab.Start(t, proxylab.HTTP, "relay", "right", resolveStore())
	rt, err := New().proxiedTransport([]ports.ProxyRoute{
		{URL: deadProxy(t, "socks5h")},
		{URL: locked.URL(), Username: "relay", Password: "wrong"},
		{URL: working.URL(), Username: "relay", Password: "right"},
	})
	require.NoError(t, err)

	var seen observed
	_, err = get(t, rt, seen.observe(context.Background()), http.MethodGet, "https://"+s.addr+"/", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"new " + working.URL() + " 3"}, seen.calls)
}

// With every proxy failing, the error names each and why, and nothing went
// to the store.
func TestNoProxyAnsweringNamesEachOne(t *testing.T) {
	s := startStore(t, false, nil)
	routes := []ports.ProxyRoute{{URL: deadProxy(t, "socks5h")}, {URL: deadProxy(t, "http")}}
	rt, err := New().proxiedTransport(routes)
	require.NoError(t, err)

	_, err = get(t, rt, context.Background(), http.MethodGet, "https://"+s.addr+"/", nil)
	require.Error(t, err)
	var none *proxydial.Failed
	require.True(t, errors.As(err, &none), "%v", err)
	require.Len(t, none.Failed, 2)
	for n, r := range routes {
		assert.True(t, strings.HasPrefix(none.Failed[n], r.URL+": "), none.Failed[n])
	}
	message := domain.AsError(New().unreachable(ports.TargetRef{URL: "s3://b/p"}, err)).Message
	for _, r := range routes {
		assert.Contains(t, message, r.URL)
	}
	assert.Zero(t, s.seen)
}

// A request that went out through one proxy is never moved to the next, even
// when that proxy's connection dies before the answer (decision 14).
func TestASentRequestIsNotMovedToTheNextProxy(t *testing.T) {
	s := startStore(t, false, func(w http.ResponseWriter, _ *http.Request) {
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			return
		}
		if conn, _, err := hijacker.Hijack(); err == nil {
			_ = conn.Close()
		}
	})
	first := proxylab.Start(t, proxylab.SOCKS5, "", "", resolveStore())
	second := proxylab.Start(t, proxylab.SOCKS5, "", "", resolveStore())
	rt, err := New().proxiedTransport([]ports.ProxyRoute{{URL: first.URL()}, {URL: second.URL()}})
	require.NoError(t, err)

	_, err = get(t, rt, context.Background(), http.MethodPut, "https://"+s.addr+"/key", strings.NewReader("write"))
	require.Error(t, err)
	assert.Len(t, first.Targets(), 1)
	assert.Empty(t, second.Targets(), "a write that went out was sent again through the next proxy")
	assert.Equal(t, 1, s.seen)
}

// The environment never chooses the route, and nothing dials the store
// directly (decision 8).
func TestAProxiedTargetIgnoresTheEnvironment(t *testing.T) {
	s := startStore(t, false, nil)
	configured := proxylab.Start(t, proxylab.SOCKS5, "", "", resolveStore())
	fromEnv := proxylab.Start(t, proxylab.HTTP, "", "", resolveStore())
	for _, name := range []string{"HTTPS_PROXY", "https_proxy"} {
		t.Setenv(name, fromEnv.URL())
	}
	for _, name := range []string{"NO_PROXY", "no_proxy"} {
		t.Setenv(name, "")
	}
	rt, err := New().proxiedTransport([]ports.ProxyRoute{{URL: configured.URL()}})
	require.NoError(t, err)

	_, err = get(t, rt, context.Background(), http.MethodGet, "https://"+s.addr+"/", nil)
	require.NoError(t, err)
	assert.Len(t, configured.Targets(), 1)
	assert.Empty(t, fromEnv.Targets())

	_, err = get(t, rt, context.Background(), http.MethodGet, "http://127.0.0.1:1/", nil)
	require.ErrorContains(t, err, "never dialled directly")
}

// Decision 12: through a proxy, the store must be reached over TLS.
func TestAPlaintextEndpointIsRefusedBehindAProxy(t *testing.T) {
	ref := ports.TargetRef{Scheme: Scheme, Path: "/b/p", URL: "s3://b/p",
		Credentials: ports.TargetCredentials{Endpoint: "http://minio.lan:9000"},
		Proxies:     []ports.ProxyRoute{{URL: "socks5h://127.0.0.1:1080"}}}
	_, err := New().client(ref)
	require.ErrorContains(t, err, "plain http://")

	ref.Credentials.Endpoint = "https://minio.lan:9000"
	_, err = New().client(ref)
	require.NoError(t, err)
}

// The TLS dial through a proxy speaks what the direct transport does: HTTP/1.1,
// even against a store that offers HTTP/2 (.telltale/specs/0066-reaching-a-backup-target-through-a-proxy/phases/p1.yaml).
func TestTheProxiedDialSpeaksHTTP11AsTheDirectOneDoes(t *testing.T) {
	s := startStore(t, true, nil)
	p := proxylab.Start(t, proxylab.SOCKS5, "", "", resolveStore())
	rt, err := New().proxiedTransport([]ports.ProxyRoute{{URL: p.URL()}})
	require.NoError(t, err)
	proto, err := get(t, rt, context.Background(), http.MethodGet, "https://"+s.addr+"/", nil)
	require.NoError(t, err)
	assert.Equal(t, "HTTP/1.1", proto)

	direct, err := New().sharedTransport(true)
	require.NoError(t, err)
	dialer, ok := direct.(*http.Transport)
	require.True(t, ok)
	dialer.Proxy = nil // the machine's own proxy settings are not what this measures
	dialer.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		_, port, _ := net.SplitHostPort(s.addr)
		return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:"+port)
	}
	proto, err = get(t, dialer, context.Background(), http.MethodGet, "https://"+s.addr+"/", nil)
	require.NoError(t, err)
	assert.Equal(t, "HTTP/1.1", proto)
}

// silent accepts connections on addr and never says anything on them.
func silent(t *testing.T, addr string) string {
	t.Helper()
	ln, err := net.Listen("tcp", addr)
	require.NoError(t, err)
	var mu sync.Mutex
	var held []net.Conn
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			held = append(held, conn)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range held {
			_ = conn.Close()
		}
	})
	return ln.Addr().String()
}

// A proxy that accepts and never answers, or a store that never finishes TLS
// through one, has failed before any request was sent: the next proxy carries
// the connection, which stays usable after the attempt's bound (decision 14).
func TestAStalledProxyGivesWayToTheNext(t *testing.T) {
	was := proxydial.Attempt
	proxydial.Attempt = 300 * time.Millisecond
	t.Cleanup(func() { proxydial.Attempt = was })

	s := startStore(t, false, nil)
	quiet := silent(t, "127.0.0.1:0")
	// A proxy whose resolver sends the store's name somewhere silent.
	stallsTLS := proxylab.Start(t, proxylab.SOCKS5, "", "", map[string]string{storeName: quiet})
	working := proxylab.Start(t, proxylab.HTTP, "", "", resolveStore())

	for name, first := range map[string]string{
		"a SOCKS5 proxy that never answers": "socks5h://" + quiet,
		"an HTTP proxy that never answers":  "http://" + quiet,
		"TLS through it that never ends":    stallsTLS.URL(),
	} {
		t.Run(name, func(t *testing.T) {
			rt, err := New().proxiedTransport([]ports.ProxyRoute{{URL: first}, {URL: working.URL()}})
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			var seen observed
			_, err = get(t, rt, seen.observe(ctx), http.MethodGet, "https://"+s.addr+"/", nil)
			require.NoError(t, err, "the stalled proxy held the connection")
			time.Sleep(2 * proxydial.Attempt)
			_, err = get(t, rt, seen.observe(ctx), http.MethodGet, "https://"+s.addr+"/", nil)
			require.NoError(t, err, "the connection did not outlive its attempt's bound")
			assert.Equal(t, []string{"new " + working.URL() + " 2", "reused " + working.URL() + " 2"}, seen.calls)
		})
	}
}

// A request made directly is heard at position 0, so one that follows a
// proxied request is not taken for it (#492).
func TestADirectRequestIsHeardAtPositionZero(t *testing.T) {
	s := startStore(t, false, nil)
	target := New()
	direct, err := target.sharedTransport(true)
	require.NoError(t, err)
	dialer, ok := direct.(*http.Transport)
	require.True(t, ok)
	dialer.Proxy = nil // the machine's own proxy settings are not what this measures
	dialer.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		_, port, _ := net.SplitHostPort(s.addr)
		return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:"+port)
	}
	c, err := target.client(ports.TargetRef{Credentials: ports.TargetCredentials{Endpoint: "https://" + s.addr}})
	require.NoError(t, err)

	var seen observed
	_, _ = c.BucketExists(seen.observe(context.Background()), "bucket")
	assert.Equal(t, 1, s.seen, "the request did not reach the store")
	assert.Equal(t, []string{"new  0"}, seen.calls)
}
