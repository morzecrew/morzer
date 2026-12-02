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

	"github.com/morzecrew/morzer/internal/adapters/target/sftp"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// The tick's "has the ref moved" is asked with protocol v2's ls-refs, naming
// the one ref with ref-prefix, so an unchanged tick costs one small answer
// however many installations share the repository (RFC 0069 decision 5).
// go-git v5 speaks no v2, so this is a client of its own: pkt-lines and no
// packfile (logs/rfc-0069-git-target.md, decision 9). A server that answers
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
	line, err := pr.next()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	// Smart HTTP may open with the service line and a flush.
	if strings.HasPrefix(string(line), "# service=") {
		if _, err := pr.next(); err != nil {
			return plumbing.ZeroHash, err
		}
		if line, err = pr.next(); err != nil {
			return plumbing.ZeroHash, err
		}
	}
	if strings.TrimSpace(string(line)) != "version 2" {
		return findV0(pr, line, name)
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
		addr = net.JoinHostPort(addr, "22")
	}
	dialer := net.Dialer{Timeout: 30 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return plumbing.ZeroHash, err
	}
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
	line, err := pr.next()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	if strings.TrimSpace(string(line)) != "version 2" {
		tip, err := findV0(pr, line, name)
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
	writePkt(&b, "agent=morzer\n")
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
		line, err := pr.next()
		if err != nil {
			return plumbing.ZeroHash, err
		}
		if line == nil {
			return tip, nil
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
func findV0(pr *pktReader, first []byte, name plumbing.ReferenceName) (plumbing.Hash, error) {
	var tip plumbing.Hash
	line := first
	for line != nil {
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
		if line, err = pr.next(); err != nil {
			return plumbing.ZeroHash, err
		}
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

// pktReader reads pkt-lines: four hex digits of length, then the data. A
// flush (0000) or a delimiter (0001) reads as nil.
type pktReader struct{ r *bufio.Reader }

func newPktReader(r io.Reader) *pktReader { return &pktReader{r: bufio.NewReader(r)} }

const maxPktLen = 65520

var errPkt = errors.New("the repository's answer is not pkt-lines")

func (p *pktReader) next() ([]byte, error) {
	var head [4]byte
	if _, err := io.ReadFull(p.r, head[:]); err != nil {
		return nil, err
	}
	n, err := strconv.ParseUint(string(head[:]), 16, 16)
	if err != nil {
		return nil, errPkt
	}
	switch {
	case n == 0, n == 1, n == 2:
		return nil, nil
	case n < 4 || n > maxPktLen:
		return nil, errPkt
	}
	line := make([]byte, n-4)
	if _, err := io.ReadFull(p.r, line); err != nil {
		return nil, err
	}
	if strings.HasPrefix(string(line), "ERR ") {
		return nil, domain.BackupError(nil, "the repository refused: %s", strings.TrimSpace(string(line[4:])))
	}
	return bytes.TrimSuffix(line, []byte("\n")), nil
}

func (p *pktReader) skipToFlush() error {
	for {
		line, err := p.next()
		if err != nil {
			return err
		}
		if line == nil {
			return nil
		}
	}
}
