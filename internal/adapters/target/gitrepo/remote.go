package gitrepo

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/sideband"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	gitssh "github.com/go-git/go-git/v5/plumbing/transport/ssh"

	"github.com/morzecrew/morzer/internal/adapters/proxydial"
	"github.com/morzecrew/morzer/internal/adapters/target/sftp"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// remote is one repository as go-git reaches it: its endpoint, the transport
// built for this target's proxies and credentials, and how it logs in.
type remote struct {
	endpoint  *transport.Endpoint
	transport transport.Transport
	auth      transport.AuthMethod
	http      *http.Client // git+https only, for the tick's own ls-refs
	ssh       bool
}

// remoteFor builds the transport per call, never through go-git's global
// protocol table, so this target's proxies and pinned host key are the only
// ones it can use.
func (t *Target) remoteFor(ref ports.TargetRef) (*remote, error) {
	switch ref.Scheme {
	case "git+https":
		ep, err := transport.NewEndpoint((&url.URL{Scheme: "https", Host: ref.Host, Path: ref.Path}).String())
		if err != nil {
			return nil, domain.Usage("%s is not a repository URL", ref)
		}
		// go-git writes an endpoint's path into every request URL as it
		// holds it, so it holds the escaped form: a # in a repository's
		// path would otherwise end the path there.
		ep.Path = (&url.URL{Path: ref.Path}).EscapedPath()
		client := httpClient(ref, t.roots)
		r := &remote{endpoint: ep, transport: githttp.NewClient(client), http: client}
		if ref.Credentials.Token != "" {
			r.auth = &githttp.BasicAuth{Username: username(ref), Password: ref.Credentials.Token}
		}
		return r, nil
	case "git+ssh":
		if len(ref.Proxies) > 0 {
			return nil, domain.Usage("%s is reached directly: a proxy is only for s3:// and git+https:// targets", ref)
		}
		user := ref.User
		if user == "" {
			user = "git"
		}
		ref.User = user
		ep, err := transport.NewEndpoint((&url.URL{Scheme: "ssh", User: url.User(user), Host: ref.Host, Path: ref.Path}).String())
		if err != nil {
			return nil, domain.Usage("%s is not a repository URL", ref)
		}
		cfg, signer, err := sftp.ClientConfig(ref)
		if err != nil {
			return nil, err
		}
		auth := &gitssh.PublicKeys{User: user, Signer: signer}
		auth.HostKeyCallback = cfg.HostKeyCallback
		return &remote{endpoint: ep, transport: gitssh.NewClient(cfg), auth: auth, ssh: true}, nil
	}
	return nil, domain.Internal(nil, "%s is not a git repository", ref)
}

func username(ref ports.TargetRef) string {
	if u := strings.TrimSpace(ref.Credentials.Username); u != "" {
		return u
	}
	return "git"
}

// httpClient reaches the repository over TLS checked against the system's
// roots, with no way to turn that off (decision 10). With proxies of its own
// it is reached through them alone, as an s3 target is (decision 12); every
// response body is bounded, the advertisement's as well as the pack's.
func httpClient(ref ports.TargetRef, roots *x509.CertPool) *http.Client {
	// HTTP/1.1 only: a connection through a proxy is not a *tls.Conn, so
	// the transport could not see HTTP/2 negotiated on it, and git's smart
	// protocol needs nothing more.
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	tr.ResponseHeaderTimeout = 60 * time.Second
	if routes := ref.Proxies; len(routes) > 0 {
		tr.Proxy = nil
		tr.DialContext = func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("a target reached through a proxy is never dialled directly")
		}
		base := tr.TLSClientConfig
		tr.DialTLSContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
			return proxydial.Dial(ctx, routes, base, addr)
		}
	}
	return &http.Client{
		Transport: bounded{inner: proxydial.Observing(tr), limit: MaxPackBytes + 1<<20},
		Timeout:   5 * time.Minute,
		// The login goes with every request, so a redirect may not take it
		// off HTTPS or to another host.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("the repository redirected too many times")
			}
			if req.URL.Scheme != "https" || req.URL.Host != via[0].URL.Host {
				return fmt.Errorf("the repository redirected to %s://%s, off its own HTTPS host", req.URL.Scheme, req.URL.Host)
			}
			return nil
		},
	}
}

// bounded caps every response body: a server cannot make a read hold more
// than limit bytes of anything it sends.
type bounded struct {
	inner http.RoundTripper
	limit int64
}

func (b bounded) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := b.inner.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = &capped{ReadCloser: resp.Body, left: b.limit}
	return resp, nil
}

// capped fails a read past its bound rather than truncating it, so a pack
// cut short is never taken for a whole one.
type capped struct {
	io.ReadCloser
	left int64
}

func (c *capped) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, ErrTooLarge
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.ReadCloser.Read(p)
	c.left -= int64(n)
	return n, err
}

// opTimeout bounds one listing, fetch or push, as the HTTPS client's own
// timeout does: go-git reads an SSH session through the context it is
// given and closes the session when that ends, and a tick's context has no
// deadline of its own, so without this a host that stalls mid-answer would
// hold the tick.
const opTimeout = 5 * time.Minute

// unreachable is the error a read or write that did not get through gives,
// scrubbed of the target's secrets.
func unreachable(ref ports.TargetRef, err error, format string, args ...any) error {
	if errors.Is(err, ErrTooLarge) {
		return domain.ValidationError(ErrTooLarge, "%s answered with more than this manager reads", ref)
	}
	return domain.BackupError(nil, "%s: %s", fmt.Sprintf(format, args...), ref.Redact(err.Error()))
}

// advertised is the repository's refs and capabilities, as upload-pack
// advertises them. An empty repository has none.
func (r *remote) advertised(ctx context.Context, ref ports.TargetRef) (transport.UploadPackSession, *packp.AdvRefs, error) {
	sess, err := openSession(ctx, r.ssh, func() (transport.UploadPackSession, error) {
		return r.transport.NewUploadPackSession(r.endpoint, r.auth)
	})
	if err != nil {
		return nil, nil, unreachable(ref, err, "cannot reach %s", ref)
	}
	adv, err := sess.AdvertisedReferencesContext(ctx)
	if errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return sess, nil, nil
	}
	if err != nil {
		_ = sess.Close()
		return nil, nil, unreachable(ref, err, "cannot list %s", ref)
	}
	return sess, adv, nil
}

// listRefs names every ref under prefix, from the upload-pack advertisement.
func (t *Target) listRefs(ctx context.Context, ref ports.TargetRef, prefix string) ([]plumbing.ReferenceName, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	r, err := t.remoteFor(ref)
	if err != nil {
		return nil, err
	}
	sess, adv, err := r.advertised(ctx, ref)
	if err != nil {
		return nil, err
	}
	_ = sess.Close()
	if adv == nil {
		return nil, nil
	}
	var out []plumbing.ReferenceName
	for name := range adv.References {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		// A writer's own ref exactly: one below it, such as
		// refs/heads/fleet/demo/<id>/experiment, is nobody's row.
		if own, err := refFor(strings.TrimPrefix(name, "refs/heads/")); err == nil && own.String() == name {
			out = append(out, plumbing.ReferenceName(name))
		}
	}
	slices.Sort(out)
	return out, nil
}

// fetchBatched fetches refs in batches of listBatch, splitting a batch that
// passes a bound in half; a single ref past one is a snapshot that reads as
// too large, and the rest are fetched (decision 17).
func (t *Target) fetchBatched(ctx context.Context, ref ports.TargetRef, names []plumbing.ReferenceName) (map[plumbing.ReferenceName]*snapshot, error) {
	return inBatches(names, listBatch, maxListingBytes, func(batch []plumbing.ReferenceName) (map[plumbing.ReferenceName]*snapshot, error) {
		return t.fetchRefs(ctx, ref, batch)
	})
}

// inBatches is fetchBatched's walk, apart from the network: batches of size,
// each split in half while it passes a bound, a single ref past one kept as
// too large, and, once the files kept pass limit, every ref left read as too
// large without being fetched.
func inBatches(
	names []plumbing.ReferenceName, size, limit int,
	fetch func([]plumbing.ReferenceName) (map[plumbing.ReferenceName]*snapshot, error),
) (map[plumbing.ReferenceName]*snapshot, error) {
	out := map[plumbing.ReferenceName]*snapshot{}
	kept := 0
	var walk func(batch []plumbing.ReferenceName) error
	walk = func(batch []plumbing.ReferenceName) error {
		if kept > limit {
			for _, n := range batch {
				out[n] = &snapshot{err: fmt.Errorf("%w: the listing passed %d bytes", ErrTooLarge, limit)}
			}
			return nil
		}
		got, err := fetch(batch)
		switch {
		case err == nil:
			for n, s := range got {
				out[n] = s
				for _, data := range s.files {
					kept += len(data)
				}
			}
			return nil
		case !errors.Is(err, ErrTooLarge):
			return err
		case len(batch) == 1:
			s := &snapshot{err: err}
			if g := got[batch[0]]; g != nil {
				s.tip = g.tip
			}
			out[batch[0]] = s
			return nil
		}
		half := len(batch) / 2
		if err := walk(batch[:half]); err != nil {
			return err
		}
		return walk(batch[half:])
	}
	for start := 0; start < len(names); start += size {
		if err := walk(names[start:min(start+size, len(names))]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// fetchRefs fetches the tips of names at depth 1 in one request, held to the
// bounds, and returns each ref's files. A ref the repository does not have is
// a snapshot with no tip and no files: no document, or a first publish.
func (t *Target) fetchRefs(ctx context.Context, ref ports.TargetRef, names []plumbing.ReferenceName) (map[plumbing.ReferenceName]*snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	r, err := t.remoteFor(ref)
	if err != nil {
		return nil, err
	}
	sess, adv, err := r.advertised(ctx, ref)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sess.Close() }()

	out := make(map[plumbing.ReferenceName]*snapshot, len(names))
	var wants []plumbing.Hash
	for _, n := range names {
		var tip plumbing.Hash
		if adv != nil {
			tip = adv.References[n.String()]
		}
		out[n] = &snapshot{tip: tip, files: map[string][]byte{}}
		if !tip.IsZero() && !slices.Contains(wants, tip) {
			wants = append(wants, tip)
		}
	}
	if len(wants) == 0 {
		return out, nil
	}

	req := packp.NewUploadPackRequestFromCapabilities(adv.Capabilities)
	req.Wants = wants
	req.Depth = packp.DepthCommits(1)
	if err := req.Capabilities.Set(capability.Shallow); err != nil {
		return nil, domain.Internal(err, "cannot ask %s for one commit", ref)
	}
	if adv.Capabilities.Supports(capability.NoProgress) {
		_ = req.Capabilities.Set(capability.NoProgress)
	}
	resp, err := sess.UploadPack(ctx, req)
	if err != nil {
		return nil, unreachable(ref, err, "cannot fetch from %s", ref)
	}
	defer func() { _ = resp.Close() }()

	var pack io.Reader = resp
	switch {
	case req.Capabilities.Supports(capability.Sideband64k):
		pack = sideband.NewDemuxer(sideband.Sideband64k, resp)
	case req.Capabilities.Supports(capability.Sideband):
		pack = sideband.NewDemuxer(sideband.Sideband, resp)
	}
	objects, err := readPack(pack)
	if err != nil {
		// With the tips, so a ref past the bounds is remembered where it is.
		return out, unreachable(ref, err, "cannot read what %s sent", ref)
	}
	for _, n := range names {
		s := out[n]
		if s.tip.IsZero() {
			continue
		}
		if s.files, err = objects.files(s.tip); err != nil {
			return nil, unreachable(ref, err, "cannot read %s from %s", n, ref)
		}
	}
	return out, nil
}

// push replaces name with one parentless commit of files, leasing old: the
// repository refuses the update if name is no longer at old, or, when old is
// zero, if it exists (decisions 13, 21). held is the files at old, which the
// pack leaves out. With no files, it deletes name, on the same lease, and
// returns the zero hash.
func (t *Target) push(
	ctx context.Context, ref ports.TargetRef, name plumbing.ReferenceName, old plumbing.Hash,
	files, held map[string][]byte, installation string,
) (plumbing.Hash, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	r, err := t.remoteFor(ref)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	sess, err := openSession(ctx, r.ssh, func() (transport.ReceivePackSession, error) {
		return r.transport.NewReceivePackSession(r.endpoint, r.auth)
	})
	if err != nil {
		return plumbing.ZeroHash, unreachable(ref, err, "cannot reach %s", ref)
	}
	defer func() { _ = sess.Close() }()
	adv, err := sess.AdvertisedReferencesContext(ctx)
	if err != nil && !errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return plumbing.ZeroHash, unreachable(ref, err, "cannot list %s", ref)
	}
	var current plumbing.Hash
	caps := capability.NewList()
	if adv != nil {
		current = adv.References[name.String()]
		caps = adv.Capabilities
	}
	if current != old {
		return plumbing.ZeroHash, moved(ref, name)
	}
	// Without report-status the host would not say whether the update
	// landed, and a push taken for done is a lease nobody checked.
	if !caps.Supports(capability.ReportStatus) {
		return plumbing.ZeroHash, domain.BackupError(nil, "%s does not report whether a push lands", ref)
	}

	req := packp.NewReferenceUpdateRequestFromCapabilities(caps)
	var built built
	if len(files) == 0 {
		// Nothing left under the ref, so nothing for a listing to fetch:
		// the ref goes, and with it the last commit (#726). A deletion
		// carries no pack.
		req.Commands = []*packp.Command{{Name: name, Old: old, New: plumbing.ZeroHash}}
	} else {
		if built, err = buildCommit(files, held, installation, time.Now()); err != nil {
			return plumbing.ZeroHash, err
		}
		req.Commands = []*packp.Command{{Name: name, Old: old, New: built.commit}}
		req.Packfile = io.NopCloser(bytes.NewReader(built.pack))
	}
	status, err := sess.ReceivePack(ctx, req)
	if err != nil {
		return plumbing.ZeroHash, unreachable(ref, err, "cannot push %s to %s", name, ref)
	}
	if status == nil {
		return plumbing.ZeroHash, domain.BackupError(nil, "%s did not report whether %s was updated", ref, name)
	}
	if err := status.Error(); err != nil {
		return plumbing.ZeroHash, domain.BackupError(nil, "%s refused the update of %s: %s",
			ref, name, ref.Redact(err.Error())).
			WithHint("a host that protects %s must let this credential replace and delete it", name)
	}
	return built.commit, nil
}

// moved is the lease refused: someone else wrote the ref since it was read.
func moved(ref ports.TargetRef, name plumbing.ReferenceName) error {
	return domain.ValidationError(nil, "%s moved on %s while this ran", name, ref).
		WithHint("run it again: it reads the ref afresh")
}

// openSession runs a go-git session constructor, which over SSH dials and
// shakes hands without the command's context, and gives up when ctx ends or
// two minutes pass; a session that opens afterwards is closed. Over HTTPS
// the constructor touches no network, and runs as it is.
func openSession[S io.Closer](ctx context.Context, viaSSH bool, open func() (S, error)) (S, error) {
	if !viaSSH {
		return open()
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	type result struct {
		s   S
		err error
	}
	done := make(chan result, 1)
	go func() {
		s, err := open()
		done <- result{s, err}
	}()
	select {
	case r := <-done:
		return r.s, r.err
	case <-ctx.Done():
		go func() {
			if r := <-done; r.err == nil {
				_ = r.s.Close()
			}
		}()
		var none S
		return none, fmt.Errorf("the repository did not open a session: %w", ctx.Err())
	}
}
