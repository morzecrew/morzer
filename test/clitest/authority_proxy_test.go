package clitest

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/morzecrew/morzer/test/proxylab"
)

// authorityStore is an S3 store over TLS, counting the requests it serves, and
// a credential document naming it. Its name resolves without a proxy too, so a
// request that went around its proxies would reach it and be counted.
func authorityStore(t *testing.T) (creds string, resolve map[string]string, served *atomic.Int32) {
	t.Helper()
	const store = "localhost"
	cert, certPEM, _ := proxylab.Cert(t, store)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", ca)
	served = &atomic.Int32{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		served.Add(1)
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
	creds = filepath.Join(t.TempDir(), "creds.yaml")
	if err := os.WriteFile(creds, []byte("access_key_id: AKIAEXAMPLE\nsecret_access_key: s3kr3t\n"+
		"region: us-east-1\nendpoint: https://"+net.JoinHostPort(store, port)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return creds, map[string]string{store: "127.0.0.1"}, served
}

func loginFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "login")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// An authority, with no installation, reaches the target only through its
// proxies, and --json names the one that carried the request by position
// (#492).
func TestTheAuthorityReachesTheTargetThroughItsProxy(t *testing.T) {
	r := New(t)
	creds, resolve, served := authorityStore(t)
	dead := proxylab.Start(t, proxylab.SOCKS5, "", "", resolve)
	dead.Close()
	live := proxylab.Start(t, proxylab.HTTP, "", "", resolve)

	for name, args := range map[string][]string{
		"fleet ls": {"fleet", "ls", "s3://bucket/fleet"},
		"state ls": {"state", "ls", "--target", "s3://bucket/fleet"},
	} {
		t.Run(name, func(t *testing.T) {
			r.Run(append(args, "--credentials-file", creds, "--json",
				"--proxy", dead.URL(), "--proxy", live.URL())...).
				ExitCode(0).
				FieldEquals("proxy", float64(2))

			// fleet ls fails on a target it cannot read; state ls reports
			// it in the target's row. Neither goes direct.
			before := served.Load()
			res := r.Run(append(args, "--credentials-file", creds, "--proxy", dead.URL())...)
			if name == "fleet ls" {
				res.Failed()
			} else {
				res.OutputContains("no proxy of the backup target s3://bucket/fleet answered")
			}
			if served.Load() != before {
				t.Error("with its only proxy down, the store was reached anyway")
			}
		})
	}
}

// Reached directly, the target is said to be reached through no proxy:
// neither the envelope nor the verbose log names one (#492).
func TestTheAuthorityReachesTheTargetDirectlyWithNoProxyNamed(t *testing.T) {
	r := New(t)
	creds, _, served := authorityStore(t)
	args := []string{"fleet", "ls", "s3://bucket/fleet", "--credentials-file", creds}

	if _, named := r.Run(append(args, "--json")...).ExitCode(0).JSON()["proxy"]; named {
		t.Error("the envelope named a proxy for a request made directly")
	}
	r.Run(append(args, "--verbose")...).ExitCode(0).NoOutputContains("through a proxy")
	if served.Load() == 0 {
		t.Error("the store was not reached directly")
	}
}

// A proxy's login is read from a file, one per --proxy, and never printed.
func TestTheAuthorityLogsInToItsProxyFromAFile(t *testing.T) {
	r := New(t)
	creds, resolve, _ := authorityStore(t)
	const password = "relay-pw1a2b"
	p := proxylab.Start(t, proxylab.SOCKS5, "relay", password, resolve)
	args := []string{"fleet", "ls", "s3://bucket/fleet", "--credentials-file", creds, "--proxy", p.URL()}

	r.Run(append(args, "--verbose", "--proxy-credentials-file", loginFile(t, "relay:"+password+"\n"))...).
		ExitCode(0).
		NoOutputContains(password)
	r.Run(append(args, "--proxy-credentials-file", loginFile(t, "relay:wrong\n"))...).
		Failed().
		NoOutputContains("wrong", password)
	r.Run(append(args, "--proxy-credentials-file", loginFile(t, "relay"+password))...).
		ExitCode(2).
		NoOutputContains(password)
	r.Run(append(args, "--proxy", p.URL(), "--proxy-credentials-file", loginFile(t, ""))...).
		ExitCode(2).
		StderrContains("1 proxy login files for 2 proxies")
}

// Every command an authority reaches a target with offers a route and a login
// for it.
func TestEveryAuthorityCommandTakesAProxy(t *testing.T) {
	r := New(t)
	for _, command := range [][]string{
		{"state", "publish"}, {"state", "ls"}, {"state", "facts"}, {"fleet", "ls"}, {"fleet", "publish"},
	} {
		r.Run(append(command, "--help")...).ExitCode(0).OutputContains("--proxy ", "--proxy-credentials-file")
	}
}
