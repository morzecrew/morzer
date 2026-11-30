package clitest

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/morzecrew/morzer/test/proxylab"
)

// proxiedStore is an S3 store over TLS whose name only the returned proxy
// resolves, and the endpoint a credential document names it by.
func proxiedStore(t *testing.T) (string, *proxylab.Proxy) {
	t.Helper()
	const store = "store.test"
	cert, certPEM, _ := proxylab.Cert(t, store)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", ca)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`+
			`<Name>bucket</Name><IsTruncated>false</IsTruncated></ListBucketResult>`)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return "https://" + net.JoinHostPort(store, port),
		proxylab.Start(t, proxylab.SOCKS5, "", "", map[string]string{store: "127.0.0.1"})
}

// RFC 0066 decision 17: --verbose names the proxy a new connection to a target
// went through, and nothing else does.
func TestVerboseNamesTheProxyThatCarriedTheConnection(t *testing.T) {
	r := NewInstalled(t)
	endpoint, p := proxiedStore(t)

	creds := filepath.Join(t.TempDir(), "creds.yaml")
	if err := os.WriteFile(creds, []byte("access_key_id: AKIAEXAMPLE\nsecret_access_key: s3kr3t\n"+
		"region: us-east-1\nendpoint: "+endpoint+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"backup", "list", "--target", "s3://bucket/backups", "--proxy", p.URL(), "--credentials-file", creds}

	r.Run(append(args, "--verbose")...).
		ExitCode(0).
		StderrContains("reached a backup target through a proxy", p.URL())
	r.Run(args...).
		ExitCode(0).
		NoOutputContains(p.URL())
	if len(p.Targets()) != 2 {
		t.Fatalf("the proxy carried %d connections, want one per run: %v", len(p.Targets()), p.Targets())
	}
}

// Decision 7: doctor reaches a target through its proxy, and says so when the
// proxy is down.
func TestDoctorNamesTheProxyThatIsDown(t *testing.T) {
	r := NewInstalled(t)
	endpoint, p := proxiedStore(t)
	r.SetSecret("fleet_s3", `{access_key_id: AKIAEXAMPLE, secret_access_key: s3kr3t, region: us-east-1, endpoint: "`+endpoint+`"}`)

	r.Run("backup", "target", "add", "s3://bucket/backups", "--credentials", "fleet_s3", "--proxy", p.URL()).
		ExitCode(0)
	r.Run("backup", "target", "list").
		StdoutContains("s3://bucket/backups (through a proxy)", p.URL())

	p.Close()
	r.Run("doctor").
		OutputContains("no proxy of the backup target s3://bucket/backups answered", p.URL())
}
