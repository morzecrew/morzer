// Package proxylab runs the proxies a target can be reached through, for tests:
// SOCKS5, HTTP CONNECT, and HTTP CONNECT over TLS, each recording the address it
// was asked to reach and
// resolving names itself, as a real proxy does. The same code runs in-process
// for unit tests and, built into a container, between the test and a store it
// cannot reach directly.
package proxylab

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
)

// Kinds a proxy can be.
const (
	SOCKS5 = "socks5"
	HTTP   = "http"
	// HTTPS is the HTTP proxy behind TLS, with httptest's certificate, so a
	// test that trusts an httptest server trusts it too.
	HTTPS = "https"
)

// Proxy is one running proxy.
type Proxy struct {
	Kind           string
	User, Password string

	// Resolve maps a host name to the address to dial instead, as the
	// proxy's own resolver would: a host, keeping the port asked for, or a
	// host and port. A name it doesn't map is dialled as is.
	Resolve map[string]string

	// CutAfter, when above zero, closes each connection once that many
	// bytes have gone to the store: a request that went out and never got
	// its answer.
	CutAfter int64

	ln      net.Listener
	mu      sync.Mutex
	targets []string
}

// Start runs a proxy on loopback until the test ends.
func Start(t testing.TB, kind, user, password string, resolve map[string]string) *Proxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("cannot listen for a %s proxy: %v", kind, err)
	}
	if kind == HTTPS {
		ln = tls.NewListener(ln, testTLS())
	}
	p := &Proxy{Kind: kind, User: user, Password: password, Resolve: resolve, ln: ln}
	go p.Serve(ln, nil)
	t.Cleanup(p.Close)
	return p
}

// URL is the proxy's address as a target names it.
func (p *Proxy) URL() string {
	scheme := "socks5h"
	if p.Kind == HTTP || p.Kind == HTTPS {
		scheme = p.Kind
	}
	return scheme + "://" + p.ln.Addr().String()
}

// testTLS is httptest's own server certificate: valid for 127.0.0.1, ::1 and
// example.com, and for no other name.
func testTLS() *tls.Config {
	srv := httptest.NewUnstartedServer(nil)
	srv.StartTLS()
	defer srv.Close()
	return &tls.Config{Certificates: srv.TLS.Certificates, MinVersion: tls.VersionTLS12}
}

// Targets are the addresses the proxy was asked to reach, as asked.
func (p *Proxy) Targets() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.targets...)
}

// Close stops accepting connections.
func (p *Proxy) Close() { _ = p.ln.Close() }

// Serve accepts connections on ln until it closes, logging each target to
// log when it isn't nil.
func (p *Proxy) Serve(ln net.Listener, log io.Writer) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go p.handle(conn, log)
	}
}

func (p *Proxy) handle(conn net.Conn, log io.Writer) {
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	var target string
	var ok func() error
	var refuse func()
	var err error
	if p.Kind == HTTP || p.Kind == HTTPS {
		target, ok, refuse, err = p.connect(reader, conn)
	} else {
		target, ok, refuse, err = p.socks(reader, conn)
	}
	if err != nil {
		return
	}
	p.mu.Lock()
	p.targets = append(p.targets, target)
	p.mu.Unlock()
	if log != nil {
		_, _ = fmt.Fprintf(log, "%s %s\n", p.Kind, target)
	}

	dial := target
	if host, port, splitErr := net.SplitHostPort(target); splitErr == nil {
		if mapped, found := p.Resolve[host]; found {
			dial = net.JoinHostPort(mapped, port)
			if _, _, err := net.SplitHostPort(mapped); err == nil {
				dial = mapped
			}
		}
	}
	upstream, err := net.Dial("tcp", dial)
	if err != nil {
		refuse()
		return
	}
	defer func() { _ = upstream.Close() }()
	if ok() != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() {
		if p.CutAfter > 0 {
			_, _ = io.CopyN(upstream, reader, p.CutAfter)
		} else {
			_, _ = io.Copy(upstream, reader)
		}
		done <- struct{}{}
	}()
	go func() { _, _ = io.Copy(conn, upstream); done <- struct{}{} }()
	<-done
}

// connect reads an HTTP CONNECT request.
func (p *Proxy) connect(reader *bufio.Reader, conn net.Conn) (string, func() error, func(), error) {
	req, err := http.ReadRequest(reader)
	if err != nil {
		return "", nil, nil, err
	}
	if req.Method != http.MethodConnect {
		_, _ = io.WriteString(conn, "HTTP/1.1 405 Method Not Allowed\r\n\r\n")
		return "", nil, nil, errors.New("not CONNECT")
	}
	if p.login() {
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte(p.User+":"+p.Password))
		if req.Header.Get("Proxy-Authorization") != want {
			_, _ = io.WriteString(conn, "HTTP/1.1 407 Proxy Authentication Required\r\n\r\n")
			return "", nil, nil, errors.New("bad login")
		}
	}
	ok := func() error {
		_, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
		return err
	}
	refuse := func() { _, _ = io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\n\r\n") }
	return req.Host, ok, refuse, nil
}

// socks reads a SOCKS5 greeting, login and CONNECT request (RFC 1928, 1929).
func (p *Proxy) socks(reader *bufio.Reader, conn net.Conn) (string, func() error, func(), error) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(reader, head); err != nil || head[0] != 5 {
		return "", nil, nil, errors.New("not SOCKS5")
	}
	methods := make([]byte, head[1])
	if _, err := io.ReadFull(reader, methods); err != nil {
		return "", nil, nil, err
	}
	want := byte(0)
	if p.login() {
		want = 2
	}
	if !contains(methods, want) {
		_, _ = conn.Write([]byte{5, 0xff})
		return "", nil, nil, errors.New("no acceptable method")
	}
	if _, err := conn.Write([]byte{5, want}); err != nil {
		return "", nil, nil, err
	}
	if want == 2 {
		user, pass, err := readLogin(reader)
		if err != nil {
			return "", nil, nil, err
		}
		if user != p.User || pass != p.Password {
			_, _ = conn.Write([]byte{1, 1})
			return "", nil, nil, errors.New("bad login")
		}
		if _, err := conn.Write([]byte{1, 0}); err != nil {
			return "", nil, nil, err
		}
	}

	req := make([]byte, 4)
	if _, err := io.ReadFull(reader, req); err != nil || req[1] != 1 {
		return "", nil, nil, errors.New("not CONNECT")
	}
	var host string
	switch req[3] {
	case 1, 4:
		ip := make([]byte, map[byte]int{1: 4, 4: 16}[req[3]])
		if _, err := io.ReadFull(reader, ip); err != nil {
			return "", nil, nil, err
		}
		host = net.IP(ip).String()
	case 3:
		size, err := reader.ReadByte()
		if err != nil {
			return "", nil, nil, err
		}
		name := make([]byte, size)
		if _, err := io.ReadFull(reader, name); err != nil {
			return "", nil, nil, err
		}
		host = string(name)
	default:
		return "", nil, nil, errors.New("bad address type")
	}
	port := make([]byte, 2)
	if _, err := io.ReadFull(reader, port); err != nil {
		return "", nil, nil, err
	}
	target := net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port))))
	reply := func(code byte) error {
		_, err := conn.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
		return err
	}
	return target, func() error { return reply(0) }, func() { _ = reply(5) }, nil
}

func readLogin(reader *bufio.Reader) (string, string, error) {
	version, err := reader.ReadByte()
	if err != nil || version != 1 {
		return "", "", errors.New("bad login version")
	}
	read := func() (string, error) {
		size, err := reader.ReadByte()
		if err != nil {
			return "", err
		}
		b := make([]byte, size)
		_, err = io.ReadFull(reader, b)
		return string(b), err
	}
	user, err := read()
	if err != nil {
		return "", "", err
	}
	pass, err := read()
	return user, pass, err
}

// login reports whether the proxy asks for one: either half of it set.
func (p *Proxy) login() bool { return p.User != "" || p.Password != "" }

func contains(b []byte, v byte) bool {
	for _, x := range b {
		if x == v {
			return true
		}
	}
	return false
}
