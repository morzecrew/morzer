package proxydial

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/proxylab"
)

// connectAnswered runs connect against a proxy that answers status.
func connectAnswered(t *testing.T, status string) error {
	t.Helper()
	client, proxy := net.Pipe()
	t.Cleanup(func() { _ = client.Close(); _ = proxy.Close() })
	go func() {
		req, err := http.ReadRequest(bufio.NewReader(proxy))
		if err != nil {
			return
		}
		_ = req.Body.Close()
		_, _ = io.WriteString(proxy, "HTTP/1.1 "+status+"\r\n\r\n")
	}()
	return connect(context.Background(), client, ports.ProxyRoute{URL: "http://proxy.test:3128"}, false, "store.test:443")
}

// Any 2xx opens the tunnel, as RFC 9110 has it; anything else does not
// (#487).
func TestATunnelOpensOnAny2xx(t *testing.T) {
	for _, status := range []string{"200 Connection established", "204 No Content", "201 Created"} {
		assert.NoError(t, connectAnswered(t, status), status)
	}
	for _, status := range []string{"302 Found", "407 Proxy Authentication Required", "502 Bad Gateway"} {
		assert.Error(t, connectAnswered(t, status), status)
	}
}

// An https:// proxy is reached over TLS, verified for its own name, and the
// CONNECT with its login goes inside that session (RFC 0072). One that can't
// be verified, or doesn't speak TLS, fails before any login is sent, and the
// next proxy carries the connection (decisions 4, 9 and 12).
func TestAnHTTPSProxyIsReachedOverTLS(t *testing.T) {
	far := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(far.Close)
	roots := x509.NewCertPool()
	roots.AddCert(far.Certificate()) // httptest's certificate, the proxy's too
	base := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	addr := far.Listener.Addr().String()

	good := proxylab.Start(t, proxylab.HTTPS, "relay", "pw", nil)
	conn, err := Dial(context.Background(), []ports.ProxyRoute{{URL: good.URL(), Username: "relay", Password: "pw"}}, base, addr)
	require.NoError(t, err)
	_ = conn.Close()
	assert.Equal(t, []string{addr}, good.Targets(), "the proxy did not open the tunnel over TLS with its login")

	// Its certificate names 127.0.0.1 and example.com, not localhost.
	misnamed := proxylab.Start(t, proxylab.HTTPS, "relay", "pw", nil)
	misnamedURL := "https://localhost:" + strings.TrimPrefix(misnamed.URL(), "https://127.0.0.1:")
	plain := proxylab.Start(t, proxylab.HTTP, "relay", "pw", nil)
	plainURL := "https://" + strings.TrimPrefix(plain.URL(), "http://")
	routes := []ports.ProxyRoute{
		{URL: misnamedURL, Username: "relay", Password: "pw"},
		{URL: plainURL, Username: "relay", Password: "pw"},
		{URL: good.URL(), Username: "relay", Password: "pw"},
	}
	conn, err = Dial(context.Background(), routes, base, addr)
	require.NoError(t, err)
	_ = conn.Close()
	carried, ok := conn.(*Conn)
	require.True(t, ok)
	assert.Equal(t, 3, carried.Position, "the proxies that failed TLS were not passed over")
	assert.Empty(t, misnamed.Targets(), "a proxy that could not be verified got the CONNECT")
	assert.Empty(t, plain.Targets(), "a proxy that does not speak TLS got the CONNECT")

	_, err = Dial(context.Background(), routes[:2], base, addr)
	var failed *Failed
	require.ErrorAs(t, err, &failed)
	require.Len(t, failed.Failed, 2)
	assert.Contains(t, failed.Failed[0], misnamedURL+": TLS with the proxy: ")
	assert.Contains(t, failed.Failed[0], "localhost")
	assert.Contains(t, failed.Failed[1], plainURL+": TLS with the proxy: ")
}

// A proxy that offers nothing newer than TLS 1.1 is refused, as the far end
// would be (decision 5).
func TestAnHTTPSProxyBelowTLS12IsRefused(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.StartTLS()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	cfg := srv.TLS.Clone()
	srv.Close()
	cfg.MinVersion, cfg.MaxVersion = tls.VersionTLS10, tls.VersionTLS11
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				_, _ = io.Copy(io.Discard, conn)
			}()
		}
	}()

	base := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	_, err = Dial(context.Background(), []ports.ProxyRoute{{URL: "https://" + ln.Addr().String()}}, base, "store.test:443")
	var failed *Failed
	require.ErrorAs(t, err, &failed)
	require.Len(t, failed.Failed, 1)
	assert.Contains(t, failed.Failed[0], "TLS with the proxy: ", "a proxy below TLS 1.2 got past the handshake")
}
