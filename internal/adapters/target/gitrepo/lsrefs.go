package gitrepo

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"golang.org/x/crypto/ssh"
	"golang.org/x/net/proxy"

	"github.com/morzecrew/morzer/internal/adapters/target/sftp"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// The tick's "has the ref moved" is asked with protocol v2's ls-refs, naming
// the one ref with ref-prefix, so an unchanged tick costs one small answer
// however many installations share the repository (RFC 0069 decision 5).
// go-git v5 speaks no v2, so this is a client of its own: pkt-lines and no
// packfile (.telltale/specs/0069-a-git-repository-a-machine-syncs-and-publishes-through/logs/rfc-0069-git-target.md, decision 9). A server that answers
// in v0 sends its whole advertisement, from which only this ref is kept.

// lsRef is name's tip, or zero when the repository does not have it.
func (t *Target) lsRef(ctx context.Context, ref ports.TargetRef, name plumbing.ReferenceName) (plumbing.Hash, error) {
	r, err := t.remoteFor(ref)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	var tip plumbing.Hash
	switch ref.Scheme {
	case "git+https":
		tip, err = r.lsRefHTTP(ctx, ref, name)
	default:
		tip, err = lsRefSSH(ctx, ref, name)
	}
	if err != nil {
		return plumbing.ZeroHash, unreachable(ref, err, "cannot ask %s for %s", ref, name)
	}
	return tip, nil
}

func (r *remote) lsRefHTTP(ctx context.Context, ref ports.TargetRef, name plumbing.ReferenceName) (plumbing.Hash, error) {
	base := strings.TrimSuffix(r.endpoint.String(), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/info/refs?service=git-upload-pack", nil)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	r.decorate(req, ref)
	resp, err := r.http.Do(req)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return plumbing.ZeroHash, fmt.Errorf("the repository answered %s", resp.Status)
	}
	pr := newPktReader(resp.Body)
	line, kind, err := pr.next()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	// Smart HTTP may open with the service line and a flush.
	if strings.HasPrefix(string(line), "# service=") {
		if _, kind, err := pr.next(); err != nil || kind != pktFlush {
			return plumbing.ZeroHash, errors.Join(err, errPkt)
		}
		if line, kind, err = pr.next(); err != nil {
			return plumbing.ZeroHash, err
		}
	}
	if strings.TrimSpace(string(line)) != "version 2" {
		return findV0(pr, line, kind, name)
	}
	if err := pr.skipToFlush(); err != nil {
		return plumbing.ZeroHash, err
	}

	body := lsRefsRequest(name)
	post, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/git-upload-pack", bytes.NewReader(body))
	if err != nil {
		return plumbing.ZeroHash, err
	}
	r.decorate(post, ref)
	post.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	post.Header.Set("Accept", "application/x-git-upload-pack-result")
	answer, err := r.http.Do(post)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	defer func() { _ = answer.Body.Close() }()
	if answer.StatusCode != http.StatusOK {
		return plumbing.ZeroHash, fmt.Errorf("the repository answered %s", answer.Status)
	}
	return findV2(newPktReader(answer.Body), name)
}

func (r *remote) decorate(req *http.Request, ref ports.TargetRef) {
	req.Header.Set("Git-Protocol", "version=2")
	req.Header.Set("User-Agent", "morzer")
	if ref.Credentials.Token != "" {
		req.SetBasicAuth(username(ref), ref.Credentials.Token)
	}
}

// lsRefSSH runs git-upload-pack over SSH, asking for v2 through the
// environment; a server that refuses the variable answers in v0.
func lsRefSSH(ctx context.Context, ref ports.TargetRef, name plumbing.ReferenceName) (plumbing.Hash, error) {
	if ref.User == "" {
		ref.User = "git"
	}
	cfg, _, err := sftp.ClientConfig(ref)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	addr := ref.Host
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(strings.TrimSuffix(strings.TrimPrefix(addr, "["), "]"), "22")
	}
	// Dialled as go-git dials a fetch or a push, so the tick and the read
	// after it take one route: direct, or ALL_PROXY where the environment
	// names one (.telltale/specs/0069-a-git-repository-a-machine-syncs-and-publishes-through/logs/rfc-0069-git-target.md).
	dialCtx, cancelDial := context.WithTimeout(ctx, 30*time.Second)
	conn, err := proxy.Dial(dialCtx, "tcp", addr)
	cancelDial()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	// A stall is bounded by the deadline, and a cancelled command closes
	// the connection under whatever is blocked on it.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(2 * time.Minute))
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		_ = conn.Close()
		return plumbing.ZeroHash, err
	}
	client := ssh.NewClient(c, chans, reqs)
	defer func() { _ = client.Close() }()
	sess, err := client.NewSession()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	defer func() { _ = sess.Close() }()
	_ = sess.Setenv("GIT_PROTOCOL", "version=2")
	stdin, err := sess.StdinPipe()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if err := sess.Start("git-upload-pack " + shellQuote(ref.Path)); err != nil {
		return plumbing.ZeroHash, err
	}
	pr := newPktReader(io.LimitReader(stdout, MaxPackBytes))
	line, kind, err := pr.next()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if strings.TrimSpace(string(line)) != "version 2" {
		tip, err := findV0(pr, line, kind, name)
		_, _ = stdin.Write([]byte("0000")) // wants nothing
		return tip, err
	}
	if err := pr.skipToFlush(); err != nil {
		return plumbing.ZeroHash, err
	}
	if _, err := stdin.Write(lsRefsRequest(name)); err != nil {
		return plumbing.ZeroHash, err
	}
	tip, err := findV2(pr, name)
	_ = stdin.Close()
	return tip, err
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// lsRefsRequest asks for refs starting with name; findV2 keeps name alone.
func lsRefsRequest(name plumbing.ReferenceName) []byte {
	var b bytes.Buffer
	writePkt(&b, "command=ls-refs\n")
	b.WriteString("0001")
	writePkt(&b, "ref-prefix "+name.String()+"\n")
	b.WriteString("0000")
	return b.Bytes()
}

func writePkt(b *bytes.Buffer, s string) {
	fmt.Fprintf(b, "%04x%s", len(s)+4, s)
}

// findV2 reads an ls-refs answer, "<oid> <name>[ attributes]" lines to a
// flush, and keeps the one ref asked for.
func findV2(pr *pktReader, name plumbing.ReferenceName) (plumbing.Hash, error) {
	var tip plumbing.Hash
	for {
		line, kind, err := pr.next()
		if err != nil {
			return plumbing.ZeroHash, err
		}
		switch kind {
		case pktFlush:
			return tip, nil
		case pktDelim, pktEnd:
			// Only a flush ends an answer: anything else read as one
			// would report the ref absent.
			return plumbing.ZeroHash, errPkt
		}
		fields := strings.Fields(string(line))
		if len(fields) >= 2 && fields[1] == name.String() {
			if tip, err = parseHash(fields[0]); err != nil {
				return plumbing.ZeroHash, err
			}
		}
	}
}

// findV0 reads a v0 advertisement from its first line to the flush. The first
// line carries the capabilities after a NUL; an empty repository advertises
// only "capabilities^{}".
func findV0(pr *pktReader, first []byte, kind pktKind, name plumbing.ReferenceName) (plumbing.Hash, error) {
	var tip plumbing.Hash
	line := first
	for kind == pktData {
		text, _, _ := strings.Cut(string(line), "\x00")
		fields := strings.Fields(text)
		if len(fields) >= 2 && fields[1] == name.String() {
			h, err := parseHash(fields[0])
			if err != nil {
				return plumbing.ZeroHash, err
			}
			tip = h
		}
		var err error
		if line, kind, err = pr.next(); err != nil {
			return plumbing.ZeroHash, err
		}
	}
	if kind != pktFlush {
		return plumbing.ZeroHash, errPkt
	}
	return tip, nil
}

func parseHash(s string) (plumbing.Hash, error) {
	if len(s) != 40 {
		return plumbing.ZeroHash, fmt.Errorf("%q is not an object id", s)
	}
	h := plumbing.NewHash(s)
	if h.String() != strings.ToLower(s) {
		return plumbing.ZeroHash, fmt.Errorf("%q is not an object id", s)
	}
	return h, nil
}

// pktReader reads pkt-lines: four hex digits of length, then the data, or a
// flush (0000), a delimiter (0001) or a response end (0002), told apart.
type pktReader struct{ r *bufio.Reader }

type pktKind int

const (
	pktData pktKind = iota
	pktFlush
	pktDelim
	pktEnd
)

func newPktReader(r io.Reader) *pktReader { return &pktReader{r: bufio.NewReader(r)} }

const maxPktLen = 65520

var errPkt = errors.New("the repository's answer is not pkt-lines")

func (p *pktReader) next() ([]byte, pktKind, error) {
	var head [4]byte
	if _, err := io.ReadFull(p.r, head[:]); err != nil {
		return nil, pktData, err
	}
	n, err := strconv.ParseUint(string(head[:]), 16, 16)
	if err != nil {
		return nil, pktData, errPkt
	}
	switch {
	case n == 0:
		return nil, pktFlush, nil
	case n == 1:
		return nil, pktDelim, nil
	case n == 2:
		return nil, pktEnd, nil
	case n < 4 || n > maxPktLen:
		return nil, pktData, errPkt
	}
	line := make([]byte, n-4)
	if _, err := io.ReadFull(p.r, line); err != nil {
		return nil, pktData, err
	}
	if strings.HasPrefix(string(line), "ERR ") {
		return nil, pktData, domain.BackupError(nil, "the repository refused: %s", strings.TrimSpace(string(line[4:])))
	}
	return bytes.TrimSuffix(line, []byte("\n")), pktData, nil
}

// skipToFlush reads a capability advertisement to its flush.
func (p *pktReader) skipToFlush() error {
	for {
		_, kind, err := p.next()
		if err != nil {
			return err
		}
		switch kind {
		case pktFlush:
			return nil
		case pktDelim, pktEnd:
			return errPkt
		}
	}
}
