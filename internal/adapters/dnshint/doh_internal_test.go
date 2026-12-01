package dnshint

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/proxylab"
)

const (
	dohName  = "doh.test"
	hintName = "_hint.example.org"
)

// doh is a DNS over HTTPS server that answers with answer, and counts the
// requests it was sent.
type doh struct {
	port  string
	roots *x509.CertPool
	hits  atomic.Int32
}

// answerTXT writes a DNS response to q holding one TXT record per entry.
func answerTXT(t *testing.T, w http.ResponseWriter, q dnsmessage.Message, rcode dnsmessage.RCode, records ...[]string) {
	t.Helper()
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: q.ID, Response: true, RCode: rcode, RecursionAvailable: true})
	b.EnableCompression()
	require.NoError(t, b.StartQuestions())
	for _, question := range q.Questions {
		require.NoError(t, b.Question(question))
	}
	require.NoError(t, b.StartAnswers())
	for _, txt := range records {
		require.NoError(t, b.TXTResource(dnsmessage.ResourceHeader{
			Name: q.Questions[0].Name, Type: dnsmessage.TypeTXT, Class: dnsmessage.ClassINET, TTL: 60,
		}, dnsmessage.TXTResource{TXT: txt}))
	}
	msg, err := b.Finish()
	require.NoError(t, err)
	w.Header().Set("Content-Type", "application/dns-message")
	_, _ = w.Write(msg)
}

// validAnswer is a successful response to q holding one TXT record.
func validAnswer(t *testing.T, q dnsmessage.Message) []byte {
	t.Helper()
	rec := httptest.NewRecorder()
	answerTXT(t, rec, q, dnsmessage.RCodeSuccess, []string{"serial=1"})
	return rec.Body.Bytes()
}

func startDoH(t *testing.T, handler func(w http.ResponseWriter, q dnsmessage.Message)) *doh {
	t.Helper()
	cert, certPEM, _ := proxylab.Cert(t, dohName, "127.0.0.1")
	d := &doh{roots: x509.NewCertPool()}
	require.True(t, d.roots.AppendCertsFromPEM(certPEM))
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.hits.Add(1)
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "application/dns-message", r.Header.Get("Accept"))
		raw, err := base64.RawURLEncoding.DecodeString(r.URL.Query().Get("dns"))
		require.NoError(t, err)
		var q dnsmessage.Message
		require.NoError(t, q.Unpack(raw))
		assert.Equal(t, uint16(0), q.ID, "RFC 8484 asks for ID 0, for caching")
		assert.True(t, q.RecursionDesired)
		require.Len(t, q.Questions, 1)
		assert.Equal(t, dnsmessage.TypeTXT, q.Questions[0].Type)
		assert.Equal(t, hintName+".", q.Questions[0].Name.String())
		handler(w, q)
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	_, d.port, _ = net.SplitHostPort(srv.Listener.Addr().String())
	return d
}

func (d *doh) direct() string { return "https://127.0.0.1:" + d.port + "/dns-query" }
func (d *doh) named() string  { return "https://" + dohName + ":" + d.port + "/dns-query" }

func (d *doh) resolver() *Resolver {
	r := New()
	r.roots = d.roots
	return r
}

func TestAHintIsReadOverHTTPS(t *testing.T) {
	d := startDoH(t, func(w http.ResponseWriter, q dnsmessage.Message) {
		answerTXT(t, w, q, dnsmessage.RCodeSuccess, []string{"serial=", "42"}, []string{"at=noon"})
	})
	got, err := d.resolver().LookupTXT(context.Background(), hintName, ports.HintLookup{Resolver: d.direct()})
	require.NoError(t, err)
	// Each record's strings joined, as the system resolver joins them.
	assert.ElementsMatch(t, []string{"serial=42", "at=noon"}, got)
}

func TestAnAnswerThatIsNoHintIsAnError(t *testing.T) {
	for name, handler := range map[string]func(http.ResponseWriter, dnsmessage.Message){
		"NXDOMAIN": func(w http.ResponseWriter, q dnsmessage.Message) {
			answerTXT(t, w, q, dnsmessage.RCodeNameError)
		},
		// A valid answer in both, so the cap and the type are what refuse it.
		"a body past the cap": func(w http.ResponseWriter, q dnsmessage.Message) {
			w.Header().Set("Content-Type", "application/dns-message")
			_, _ = w.Write(append(validAnswer(t, q), make([]byte, maxAnswer)...))
		},
		"not a DNS message": func(w http.ResponseWriter, q dnsmessage.Message) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write(validAnswer(t, q))
		},
		"not 200": func(w http.ResponseWriter, q dnsmessage.Message) {
			w.Header().Set("Content-Type", "application/dns-message")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write(validAnswer(t, q))
		},
		"garbage": func(w http.ResponseWriter, _ dnsmessage.Message) {
			w.Header().Set("Content-Type", "application/dns-message")
			_, _ = io.WriteString(w, "nonsense")
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := startDoH(t, handler)
			_, err := d.resolver().LookupTXT(context.Background(), hintName, ports.HintLookup{Resolver: d.direct()})
			require.Error(t, err)
		})
	}
}

// Nine strings come back as read; the bounds that make them no hint are the
// lifecycle's, as for the system resolver.
func TestTooManyStringsAreReturnedForTheBoundsToRefuse(t *testing.T) {
	var nine [][]string
	for n := range 9 {
		nine = append(nine, []string{strings.Repeat("x", n+1)})
	}
	d := startDoH(t, func(w http.ResponseWriter, q dnsmessage.Message) {
		answerTXT(t, w, q, dnsmessage.RCodeSuccess, nine...)
	})
	got, err := d.resolver().LookupTXT(context.Background(), hintName, ports.HintLookup{Resolver: d.direct()})
	require.NoError(t, err)
	_, err = domain.HintDigest(got)
	assert.Error(t, err)
}

func TestAResolverThatNeverAnswersOverHTTPSIsBounded(t *testing.T) {
	release := make(chan struct{})
	d := startDoH(t, func(http.ResponseWriter, dnsmessage.Message) { <-release })
	// After the server's own cleanup is registered, so it runs first and
	// the server's Close finds the handler gone.
	t.Cleanup(func() { close(release) })
	r := d.resolver()
	r.timeout = 100 * time.Millisecond
	start := time.Now()
	_, err := r.LookupTXT(context.Background(), hintName, ports.HintLookup{Resolver: d.direct()})
	require.Error(t, err)
	assert.Less(t, time.Since(start), time.Second)
	// The request reached the server, so the bound is what ended it.
	assert.Equal(t, int32(1), d.hits.Load(), "the error came before the resolver was asked")
}

// With proxies, the resolver is reached through them, in order, and the
// resolver's name is handed to the proxy, never looked up here.
func TestAHintIsReadThroughTheSyncProxies(t *testing.T) {
	d := startDoH(t, func(w http.ResponseWriter, q dnsmessage.Message) {
		answerTXT(t, w, q, dnsmessage.RCodeSuccess, []string{"serial=1"})
	})
	for _, kind := range []string{proxylab.HTTP, proxylab.SOCKS5} {
		t.Run(kind, func(t *testing.T) {
			p := proxylab.Start(t, kind, "relay", "s3cr3t", map[string]string{dohName: "127.0.0.1"})
			got, err := d.resolver().LookupTXT(context.Background(), hintName, ports.HintLookup{
				Resolver: d.named(),
				Proxies:  []ports.ProxyRoute{{URL: p.URL(), Username: "relay", Password: "s3cr3t"}},
			})
			require.NoError(t, err)
			assert.Equal(t, []string{"serial=1"}, got)
			assert.Equal(t, []string{dohName + ":" + d.port}, p.Targets())
		})
	}
}

// Every proxy down is an error, and nothing reaches the resolver directly.
func TestAHintIsNeverReadDirectlyWhenItsProxiesAreDown(t *testing.T) {
	d := startDoH(t, func(w http.ResponseWriter, q dnsmessage.Message) {
		answerTXT(t, w, q, dnsmessage.RCodeSuccess, []string{"serial=1"})
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	dead := "http://" + ln.Addr().String()
	require.NoError(t, ln.Close())

	_, err = d.resolver().LookupTXT(context.Background(), hintName, ports.HintLookup{
		Resolver: d.direct(), Proxies: []ports.ProxyRoute{{URL: dead}},
	})
	require.Error(t, err)
	assert.Zero(t, d.hits.Load(), "the resolver was reached without its proxy")
}

// A redirect to a plain http:// address is refused before the query is
// sent there; one to https:// is followed (#487).
func TestARedirectIsFollowedOnlyToHTTPS(t *testing.T) {
	var plainHits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { plainHits.Add(1) }))
	t.Cleanup(plain.Close)
	d := startDoH(t, func(w http.ResponseWriter, q dnsmessage.Message) {
		answerTXT(t, w, q, dnsmessage.RCodeSuccess, []string{"serial=1"})
	})
	mux := http.NewServeMux()
	mux.HandleFunc("/plain", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/dns-query?"+r.URL.RawQuery, http.StatusFound)
	})
	mux.HandleFunc("/secure", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, d.direct()+"?"+r.URL.RawQuery, http.StatusFound)
	})
	cert, certPEM, _ := proxylab.Cert(t, "127.0.0.1")
	front := httptest.NewUnstartedServer(mux)
	front.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	front.StartTLS()
	t.Cleanup(front.Close)
	r := d.resolver()
	require.True(t, r.roots.AppendCertsFromPEM(certPEM))

	_, err := r.LookupTXT(context.Background(), hintName, ports.HintLookup{Resolver: front.URL + "/plain"})
	require.Error(t, err, "a redirect to http:// was followed")
	assert.Zero(t, plainHits.Load(), "the query reached a plain http:// address")

	got, err := r.LookupTXT(context.Background(), hintName, ports.HintLookup{Resolver: front.URL + "/secure"})
	require.NoError(t, err, "a redirect to https:// was refused")
	assert.Equal(t, []string{"serial=1"}, got)
}

// A truncated answer may be missing strings, so it is no answer (#487).
func TestATruncatedAnswerIsAnError(t *testing.T) {
	d := startDoH(t, func(w http.ResponseWriter, q dnsmessage.Message) {
		b := dnsmessage.NewBuilder(nil, dnsmessage.Header{Response: true, Truncated: true})
		require.NoError(t, b.StartQuestions())
		require.NoError(t, b.Question(q.Questions[0]))
		msg, err := b.Finish()
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(msg)
	})
	_, err := d.resolver().LookupTXT(context.Background(), hintName, ports.HintLookup{Resolver: d.direct()})
	require.Error(t, err)
}

// A failed request names the resolver's host, never its URL, whose path can
// carry a resolver's account (#487).
func TestAFailedRequestDoesNotPrintTheResolversURL(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())

	_, err = New().LookupTXT(context.Background(), hintName,
		ports.HintLookup{Resolver: "https://" + addr + "/dns-query/acct-s3cr3t"})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "acct-s3cr3t", "the error printed the resolver's path")
	assert.Contains(t, err.Error(), addr, "the error did not name the resolver")
}
