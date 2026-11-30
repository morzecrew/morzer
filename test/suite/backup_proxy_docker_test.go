//go:build docker

package suite

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/proxy"

	"github.com/morzecrew/morzer/internal/adapters/target/s3"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/dockerlab"
	"github.com/morzecrew/morzer/test/proxylab"
)

// RFC 0066 against a real store and real proxies. RustFS serves TLS on a
// Docker network with no route out, under a name only that network resolves,
// so nothing reaches it except through a proxy container attached to it. The
// adapter is handed the name and never an address.

func docker(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	require.NoErrorf(t, err, "docker %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

type proxiedStore struct {
	creds  ports.TargetCredentials
	socks  string // proxy URLs as the host reaches them
	http   string
	cut    string // a SOCKS5 proxy that cuts each connection mid-request
	ca     []byte
	logsOf func(t *testing.T, which string) string
}

func startProxiedStore(t *testing.T) proxiedStore {
	t.Helper()
	dockerlab.Require(t)
	dockerlab.Pull(t, dockerlab.ImageRustFS, dockerlab.ImageBusybox)
	name := dockerlab.Name(t)

	// The store's certificate, trusted by the client through SSL_CERT_FILE,
	// which the transport already reads; production TLS is unchanged.
	_, certPEM, keyPEM := proxylab.Cert(t, "store.internal")
	tlsDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(tlsDir, "rustfs_cert.pem"), certPEM, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(tlsDir, "rustfs_key.pem"), keyPEM, 0o644))
	require.NoError(t, os.Chmod(tlsDir, 0o755))
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(caFile, certPEM, 0o600))
	t.Setenv("SSL_CERT_FILE", caFile)

	binDir := t.TempDir()
	build := exec.Command("go", "build", "-o", filepath.Join(binDir, "mzproxy"), "./test/proxylab/cmd/mzproxy")
	build.Dir = repoRoot(t)
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+runtime.GOARCH)
	out, err := build.CombinedOutput()
	require.NoErrorf(t, err, "cannot build the proxy: %s", out)
	require.NoError(t, os.Chmod(binDir, 0o755))

	network := name + "-net"
	docker(t, "network", "create", "--internal", network)
	t.Cleanup(func() { _ = exec.Command("docker", "network", "rm", network).Run() })

	store := name + "-store"
	docker(t, "run", "-d", "--name", store, "--network", network, "--network-alias", "store.internal",
		"-e", "RUSTFS_ACCESS_KEY="+s3AccessKey, "-e", "RUSTFS_SECRET_KEY="+s3SecretKey,
		"-e", "RUSTFS_TLS_PATH=/tls", "-v", tlsDir+":/tls:ro", dockerlab.ImageRustFS)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", store).Run() })

	deadline := time.Now().Add(90 * time.Second)
	for exec.Command("docker", "exec", store, "curl", "-fsSk", "-o", "/dev/null",
		"https://localhost:9000/health/ready").Run() != nil {
		require.True(t, time.Now().Before(deadline), "the store did not come up over TLS: %s",
			docker(t, "logs", "--tail", "30", store))
		time.Sleep(time.Second)
	}
	docker(t, "exec", store, "curl", "-fsSk", "-X", "PUT", "--aws-sigv4", "aws:amz:us-east-1:s3",
		"--user", s3AccessKey+":"+s3SecretKey, "https://localhost:9000/proxied")

	proxy := func(kind, label string, args ...string) string {
		container := name + "-" + label
		docker(t, append([]string{"run", "-d", "--name", container, "-p", "127.0.0.1::1080", "-v", binDir + ":/opt/proxy:ro",
			dockerlab.ImageBusybox, "/opt/proxy/mzproxy", "-kind", kind, "-listen", ":1080"}, args...)...)
		t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", container).Run() })
		docker(t, "network", "connect", network, container)
		scheme := map[string]string{proxylab.SOCKS5: "socks5h", proxylab.HTTP: "http"}[kind]
		return scheme + "://" + docker(t, "port", container, "1080/tcp")
	}

	return proxiedStore{
		creds: ports.TargetCredentials{
			AccessKeyID: s3AccessKey, SecretAccessKey: s3SecretKey, Region: "us-east-1",
			// A bare host is TLS, and this name exists only on the store's
			// network.
			Endpoint: "store.internal:9000",
		},
		socks:  proxy(proxylab.SOCKS5, proxylab.SOCKS5),
		http:   proxy(proxylab.HTTP, proxylab.HTTP),
		cut:    proxy(proxylab.SOCKS5, "cut", "-cut-after", "16384"),
		ca:     certPEM,
		logsOf: func(t *testing.T, which string) string { return docker(t, "logs", name+"-"+which) },
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	return filepath.Join(dir, "..", "..")
}

func TestAStoreReachedOnlyThroughAProxy(t *testing.T) {
	ps := startProxiedStore(t)
	ctx := context.Background()
	at, err := ports.TargetURL("s3://proxied/backups")
	require.NoError(t, err)
	at = at.WithCredentials(ps.creds)
	target := s3.New()

	// Nothing reaches it directly: its name resolves nowhere but on its
	// network.
	_, err = target.List(ctx, at)
	require.Error(t, err, "the store was reachable without a proxy, so the test proves nothing")

	for _, kind := range []string{proxylab.SOCKS5, proxylab.HTTP} {
		t.Run(kind, func(t *testing.T) {
			url := map[string]string{proxylab.SOCKS5: ps.socks, proxylab.HTTP: ps.http}[kind]
			ref := at.Under(kind)
			ref.Proxies = []ports.ProxyRoute{{URL: url}}
			everyOperation(t, ctx, target, ref)
			assert.Contains(t, ps.logsOf(t, kind), "store.internal:9000",
				"the proxy was not handed the store's name, so it was looked up here")
		})
	}

	t.Run("the next proxy when the first is down", func(t *testing.T) {
		ref := at.Under("fallback")
		ref.Proxies = []ports.ProxyRoute{{URL: "socks5h://127.0.0.1:1"}, {URL: ps.http}}
		var mu sync.Mutex
		carried := map[int]int{}
		observed := ports.WithProxyObserver(ctx, func(p int, _ string, _ bool) {
			mu.Lock()
			defer mu.Unlock()
			carried[p]++
		})
		everyOperation(t, observed, target, ref)
		assert.NotZero(t, carried[2])
		assert.Equal(t, []int{2}, slices.Collect(maps.Keys(carried)), "a request went through another proxy")
	})

	t.Run("every proxy down names each", func(t *testing.T) {
		ref := at.Under("down")
		const id = "20261130T120000Z"
		seed := ref
		seed.Proxies = []ports.ProxyRoute{{URL: ps.socks}}
		remote, err := target.Push(ctx, seed, writeTestBackup(t, id, map[string]string{"a": "b"}), id)
		require.NoError(t, err)
		down := []ports.ProxyRoute{{URL: "socks5h://127.0.0.1:1"}, {URL: "http://127.0.0.1:2"}}
		ref.Proxies, remote.Target.Proxies = down, down
		for name, op := range map[string]func() error{
			"push":   func() error { _, err := target.Push(ctx, ref, writeTestBackup(t, id, nil), id); return err },
			"list":   func() error { _, err := target.List(ctx, ref); return err },
			"verify": func() error { return target.Verify(ctx, remote) },
			"fetch":  func() error { return target.Fetch(ctx, remote, filepath.Join(t.TempDir(), id)) },
			"prune":  func() error { return target.Remove(ctx, remote) },
			"put":    func() error { return target.PutObject(ctx, ref, "fleet/x", []byte("{}")) },
			"get":    func() error { _, err := target.GetObject(ctx, ref, "fleet/x"); return err },
			"keys":   func() error { _, err := target.ObjectKeys(ctx, ref, "fleet"); return err },
		} {
			err := op()
			require.Error(t, err, name)
			for _, r := range down {
				assert.Contains(t, domain.AsError(err).Message, r.URL, name)
			}
		}
	})

	t.Run("a write that went out is not sent through the next proxy", func(t *testing.T) {
		ref := at.Under("cut")
		ref.Proxies = []ports.ProxyRoute{{URL: ps.cut}, {URL: ps.http}}
		before := strings.Count(ps.logsOf(t, proxylab.HTTP), "\n")
		bounded, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		err := target.PutObject(bounded, ref, "fleet/demo/inst/large", make([]byte, 1<<20))
		require.Error(t, err, "the cut proxy let a whole write through, so this proves nothing")
		assert.Contains(t, ps.logsOf(t, "cut"), "store.internal:9000")
		assert.Equal(t, before, strings.Count(ps.logsOf(t, proxylab.HTTP), "\n"),
			"a write that went out was sent again through the next proxy")
	})

	// What the store offers over ALPN, for the record: the adapter's transport
	// asks for nothing and speaks HTTP/1.1 either way.
	t.Run("the store's ALPN", func(t *testing.T) {
		u, err := url.Parse(ps.socks)
		require.NoError(t, err)
		dialer, err := proxy.SOCKS5("tcp", u.Host, nil, proxy.Direct)
		require.NoError(t, err)
		conn, err := dialer.Dial("tcp", "store.internal:9000")
		require.NoError(t, err)
		defer func() { _ = conn.Close() }()
		pool := x509.NewCertPool()
		require.True(t, pool.AppendCertsFromPEM(ps.ca))
		secured := tls.Client(conn, &tls.Config{
			ServerName: "store.internal", RootCAs: pool, NextProtos: []string{"h2", "http/1.1"}, MinVersion: tls.VersionTLS12,
		})
		require.NoError(t, secured.HandshakeContext(ctx))
		t.Logf("through %s the store negotiated ALPN %q when offered h2 and http/1.1", ps.socks,
			secured.ConnectionState().NegotiatedProtocol)
	})

	t.Run("the environment does not choose the route", func(t *testing.T) {
		t.Setenv("HTTPS_PROXY", "http://127.0.0.1:3")
		t.Setenv("NO_PROXY", "store.internal")
		ref := at.Under("environment")
		ref.Proxies = []ports.ProxyRoute{{URL: ps.socks}}
		_, err := target.List(ctx, ref)
		require.NoError(t, err)
	})
}

// everyOperation is each request a machine makes of a target, in the order a
// backup's life makes them: push, list, verify, fetch, the fleet row and
// attestation objects, then prune.
func everyOperation(t *testing.T, ctx context.Context, target *s3.Target, ref ports.TargetRef) {
	t.Helper()
	const id = "20261130T120000Z"
	remote, err := target.Push(ctx, ref, writeTestBackup(t, id, map[string]string{"database.sql.age": "ciphertext"}), id)
	require.NoError(t, err)
	listed, err := target.List(ctx, ref)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.NoError(t, target.Verify(ctx, remote))
	require.NoError(t, target.Fetch(ctx, remote, filepath.Join(t.TempDir(), id)))
	require.NoError(t, target.PutObject(ctx, ref, "fleet/demo/inst/status.json", []byte(`{"schema":5}`)))
	got, err := target.GetObject(ctx, ref, "fleet/demo/inst/status.json")
	require.NoError(t, err)
	assert.JSONEq(t, `{"schema":5}`, string(got))
	keys, err := target.ObjectKeys(ctx, ref, "fleet")
	require.NoError(t, err)
	assert.Contains(t, keys, "fleet/demo/inst/status.json")
	require.NoError(t, target.DeleteObject(ctx, ref, "fleet/demo/inst/status.json"))
	require.NoError(t, target.Remove(ctx, remote))
}
