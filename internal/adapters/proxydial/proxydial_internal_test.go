package proxydial

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/ports"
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
