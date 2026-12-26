// Package dnshint reads a sync hint (#482): through the system resolver, or
// with DNS over HTTPS (RFC 8484), through the sync proxies when there are any
// (#484).
package dnshint

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/morzecrew/morzer/internal/adapters/proxydial"
	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.HintResolver = (*Resolver)(nil)

// maxAnswer caps a DNS over HTTPS answer. A hint is at most 8 strings of 255
// bytes; anything near this is not a hint.
const maxAnswer = 64 << 10

// Resolver reads TXT strings, bounded in time so a resolver that does not
// answer delays a tick and fails nothing.
type Resolver struct {
	resolver *net.Resolver
	timeout  time.Duration
	// roots verify a DNS over HTTPS resolver; nil is the system's.
	roots *x509.CertPool
}

// New is the system's resolver, waiting at most ten seconds.
func New() *Resolver { return &Resolver{resolver: net.DefaultResolver, timeout: 10 * time.Second} }

// LookupTXT reads the TXT strings at name, one per record: through via's
// resolver over HTTPS when it names one, else through the system resolver.
func (r *Resolver) LookupTXT(ctx context.Context, name string, via ports.HintLookup) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	if via.Resolver == "" {
		return r.resolver.LookupTXT(ctx, name)
	}
	return r.overHTTPS(ctx, name, via)
}

// overHTTPS asks via's resolver for name's TXT records with an RFC 8484 GET.
func (r *Resolver) overHTTPS(ctx context.Context, name string, via ports.HintLookup) ([]string, error) {
	fqdn, err := dnsmessage.NewName(strings.TrimSuffix(name, ".") + ".")
	if err != nil {
		return nil, err
	}
	// ID 0, as RFC 8484 asks, so the answer can be cached.
	query, err := (&dnsmessage.Message{
		Header:    dnsmessage.Header{RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: fqdn, Type: dnsmessage.TypeTXT, Class: dnsmessage.ClassINET}},
	}).Pack()
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(via.Resolver)
	if err != nil {
		return nil, err
	}
	params := u.Query()
	params.Set("dns", base64.RawURLEncoding.EncodeToString(query))
	u.RawQuery = params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/dns-message")
	client := &http.Client{Transport: r.transport(via.Proxies), CheckRedirect: httpsOnly}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		// Never the URL, whose path can carry a resolver's account.
		if failed, ok := errors.AsType[*url.Error](err); ok {
			return nil, fmt.Errorf("%s to %s: %w", failed.Op, u.Host, failed.Err)
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the resolver answered %s", resp.Status)
	}
	if media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); media != "application/dns-message" {
		return nil, fmt.Errorf("the resolver answered %q, not a DNS message", media)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxAnswer {
		return nil, fmt.Errorf("the resolver's answer is over %d bytes", maxAnswer)
	}
	return txtAnswers(body)
}

// httpsOnly follows a redirect only to an https:// address, so the query never
// crosses the network in the clear.
func httpsOnly(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return errors.New("the resolver redirected to a plain http:// address")
	}
	if len(via) >= 10 {
		return errors.New("the resolver redirected ten times")
	}
	return nil
}

// txtAnswers reads the TXT records of a DNS response's answer section, each
// record's strings joined as the system resolver joins them.
func txtAnswers(msg []byte) ([]string, error) {
	var p dnsmessage.Parser
	header, err := p.Start(msg)
	if err != nil {
		return nil, err
	}
	if !header.Response || header.RCode != dnsmessage.RCodeSuccess {
		return nil, fmt.Errorf("the resolver answered %s", header.RCode)
	}
	// A truncated answer may be missing records.
	if header.Truncated {
		return nil, errors.New("the resolver's answer is truncated")
	}
	if err := p.SkipAllQuestions(); err != nil {
		return nil, err
	}
	var out []string
	for {
		h, err := p.AnswerHeader()
		if errors.Is(err, dnsmessage.ErrSectionDone) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if h.Type != dnsmessage.TypeTXT {
			if err := p.SkipAnswer(); err != nil {
				return nil, err
			}
			continue
		}
		txt, err := p.TXTResource()
		if err != nil {
			return nil, err
		}
		out = append(out, strings.Join(txt.TXT, ""))
	}
}

// transport reaches the resolver directly, or through routes alone, in order,
// and never directly then (proxydial).
func (r *Resolver) transport(routes []ports.ProxyRoute) http.RoundTripper {
	base := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: r.roots}
	if len(routes) == 0 {
		tr, _ := http.DefaultTransport.(*http.Transport)
		direct := tr.Clone()
		direct.TLSClientConfig = base
		return direct
	}
	return &http.Transport{
		Proxy: nil,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("a hint read through proxies is never read directly")
		},
		DialTLSContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return proxydial.Dial(ctx, routes, base, addr)
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}
}
