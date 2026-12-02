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
}

// remoteFor builds the transport per call, never through go-git's global
// protocol table, so this target's proxies and pinned host key are the only
// ones it can use.
func (t *Target) remoteFor(ref ports.TargetRef) (*remote, error) {
	switch ref.Scheme {
	case "git+https":
		ep, err := transport.NewEndpoint("https://" + ref.Host + ref.Path)
		if err != nil {
			return nil, domain.Usage("%s is not a repository URL", ref)
		}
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
		ep, err := transport.NewEndpoint("ssh://" + user + "@" + ref.Host + ref.Path)
		if err != nil {
			return nil, domain.Usage("%s is not a repository URL", ref)
		}
		cfg, signer, err := sftp.ClientConfig(ref)
		if err != nil {
			return nil, err
		}
		auth := &gitssh.PublicKeys{User: user, Signer: signer}
		auth.HostKeyCallback = cfg.HostKeyCallback
		return &remote{endpoint: ep, transport: gitssh.NewClient(cfg), auth: auth}, nil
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
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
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
	sess, err := r.transport.NewUploadPackSession(r.endpoint, r.auth)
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
		if strings.HasPrefix(name, prefix) {
			if _, err := refFor(strings.TrimPrefix(name, "refs/heads/")); err == nil {
				out = append(out, plumbing.ReferenceName(name))
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// fetchBatched fetches refs in batches of listBatch, splitting a batch that
// passes a bound in half; a single ref past one is a snapshot that reads as
// too large, and the rest are fetched (decision 17).
func (t *Target) fetchBatched(ctx context.Context, ref ports.TargetRef, names []plumbing.ReferenceName) (map[plumbing.ReferenceName]*snapshot, error) {
	out := map[plumbing.ReferenceName]*snapshot{}
	var fetch func(batch []plumbing.ReferenceName) error
	fetch = func(batch []plumbing.ReferenceName) error {
		got, err := t.fetchRefs(ctx, ref, batch)
		switch {
		case err == nil:
			for n, s := range got {
				out[n] = s
			}
			return nil
		case !errors.Is(err, ErrTooLarge):
			return err
		case len(batch) == 1:
			out[batch[0]] = &snapshot{err: err}
			return nil
		}
		half := len(batch) / 2
		if err := fetch(batch[:half]); err != nil {
			return err
		}
		return fetch(batch[half:])
	}
	for start := 0; start < len(names); start += listBatch {
		if err := fetch(names[start:min(start+listBatch, len(names))]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// fetchRefs fetches the tips of names at depth 1 in one request, held to the
// bounds, and returns each ref's files. A ref the repository does not have is
// a snapshot with no tip and no files: no document, or a first publish.
func (t *Target) fetchRefs(ctx context.Context, ref ports.TargetRef, names []plumbing.ReferenceName) (map[plumbing.ReferenceName]*snapshot, error) {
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
		return nil, unreachable(ref, err, "cannot read what %s sent", ref)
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
// zero, if it exists (decisions 13, 21).
func (t *Target) push(
	ctx context.Context, ref ports.TargetRef, name plumbing.ReferenceName, old plumbing.Hash,
	files map[string][]byte, installation string,
) (plumbing.Hash, error) {
	r, err := t.remoteFor(ref)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	built, err := buildCommit(files, installation, time.Now())
	if err != nil {
		return plumbing.ZeroHash, err
	}
	sess, err := r.transport.NewReceivePackSession(r.endpoint, r.auth)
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

	req := packp.NewReferenceUpdateRequestFromCapabilities(caps)
	req.Commands = []*packp.Command{{Name: name, Old: old, New: built.commit}}
	req.Packfile = io.NopCloser(bytes.NewReader(built.pack))
	status, err := sess.ReceivePack(ctx, req)
	if err != nil {
		return plumbing.ZeroHash, unreachable(ref, err, "cannot push %s to %s", name, ref)
	}
	if status != nil {
		if err := status.Error(); err != nil {
			return plumbing.ZeroHash, domain.BackupError(nil, "%s refused the update of %s: %s",
				ref, name, ref.Redact(err.Error())).
				WithHint("a host that protects %s must let this credential replace it", name)
		}
	}
	return built.commit, nil
}

// moved is the lease refused: someone else wrote the ref since it was read.
func moved(ref ports.TargetRef, name plumbing.ReferenceName) error {
	return domain.ValidationError(nil, "%s moved on %s while this ran", name, ref).
		WithHint("run it again: it reads the ref afresh")
}
