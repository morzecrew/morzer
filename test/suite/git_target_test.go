package suite

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/morzecrew/morzer/internal/adapters/target/gitrepo"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/proxylab"
)

// A git repository a machine syncs and publishes through (RFC 0069), served
// by git itself: `git http-backend` through the standard library's CGI
// handler, and git-upload-pack and git-receive-pack behind an in-process SSH
// server. The adapter is tested against git's own server, not its library's.

// gitServer is one bare repository behind git http-backend over TLS.
type gitServer struct {
	dir   string // the bare repository
	srv   *httptest.Server
	roots *x509.CertPool

	mu       sync.Mutex
	requests []gitRequest
	v0Only   bool // strip Git-Protocol, as a server that speaks only v0
	failAll  bool // answer 503 to everything
	v2Only   bool // answer 503 to every request not asking for protocol v2

	// afterLsRefs runs once, after the first ls-refs is answered.
	afterLsRefs func()
	token       string // required as the basic-auth password, when set
}

// gitRequest is what one request asked for.
type gitRequest struct {
	method, path string
	lsRefs       bool // a protocol v2 ls-refs command
	wants        bool // a fetch naming objects
	size         int  // the bytes it sent
}

func newGitServer(t *testing.T) *gitServer {
	t.Helper()
	backend := filepath.Join(gitExecPath(t), "git-http-backend")
	root := t.TempDir()
	g := &gitServer{dir: filepath.Join(root, "fleet.git")}
	gitRun(t, root, "init", "--quiet", "--bare", "-b", "main", g.dir)
	gitRun(t, g.dir, "config", "http.receivepack", "true")
	// Strict, as the hosts that serve repositories are: a pack git would
	// not accept from its own client is refused here too.
	gitRun(t, g.dir, "config", "receive.fsckObjects", "true")

	handler := &cgi.Handler{
		Path: backend,
		Env:  []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"},
	}
	g.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		g.mu.Lock()
		g.requests = append(g.requests, gitRequest{
			method: r.Method, path: r.URL.Path,
			lsRefs: bytes.Contains(body, []byte("command=ls-refs")),
			wants:  bytes.Contains(body, []byte("want ")),
			size:   len(body),
		})
		v0, fail, token := g.v0Only, g.failAll, g.token
		fail = fail || (g.v2Only && r.Header.Get("Git-Protocol") == "")
		g.mu.Unlock()
		if fail {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		if token != "" {
			if _, pass, ok := r.BasicAuth(); !ok || pass != token {
				w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
				http.Error(w, "unauthorised", http.StatusUnauthorized)
				return
			}
		}
		if v0 {
			r.Header.Del("Git-Protocol")
		}
		handler.ServeHTTP(w, r)
		if bytes.Contains(body, []byte("command=ls-refs")) {
			g.mu.Lock()
			hook := g.afterLsRefs
			g.afterLsRefs = nil
			g.mu.Unlock()
			if hook != nil {
				hook()
			}
		}
	}))
	t.Cleanup(g.srv.Close)
	g.roots = x509.NewCertPool()
	g.roots.AddCert(g.srv.Certificate())
	return g
}

func gitExecPath(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skip("git is not installed: the git target is tested against git's own server")
	}
	return strings.TrimSpace(string(out))
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

func (g *gitServer) url() string {
	return "git+https://" + strings.TrimPrefix(g.srv.URL, "https://") + "/fleet.git"
}

func (g *gitServer) ref() ports.TargetRef {
	ref, err := ports.SyncTargetURL(g.url())
	if err != nil {
		panic(err)
	}
	return ref
}

func (g *gitServer) adapter() *gitrepo.Target { return gitrepo.New(gitrepo.WithRootCAs(g.roots)) }

func (g *gitServer) reset() []gitRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := g.requests
	g.requests = nil
	return out
}

func (g *gitServer) set(change func(*gitServer)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	change(g)
}

// commitBlobs writes files to ref with git itself, as somebody else's writer
// would, and returns the commit.
func (g *gitServer) commitBlobs(t *testing.T, ref string, files map[string][]byte) string {
	t.Helper()
	work := t.TempDir()
	for name, data := range files {
		path := filepath.Join(work, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, data, 0o644))
	}
	idx := filepath.Join(t.TempDir(), "index")
	env := func(cmd *exec.Cmd) *exec.Cmd {
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir(),
			"GIT_DIR="+g.dir, "GIT_WORK_TREE="+work, "GIT_INDEX_FILE="+idx,
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
		return cmd
	}
	out, err := env(exec.Command("git", "add", "-A", ".")).CombinedOutput()
	require.NoError(t, err, "%s", out)
	tree, err := env(exec.Command("git", "write-tree")).Output()
	require.NoError(t, err)
	commit, err := env(exec.Command("git", "commit-tree", strings.TrimSpace(string(tree)), "-m", "planted")).Output()
	require.NoError(t, err)
	gitRun(t, g.dir, "update-ref", ref, strings.TrimSpace(string(commit)))
	return strings.TrimSpace(string(commit))
}

const (
	gitFleetKey = "fleet/demo/inst_01GITTARGET/status.json"
	gitStateKey = "state/demo/inst_01GITTARGET/100.age"
	gitFleetRef = "refs/heads/fleet/demo/inst_01GITTARGET"
	gitStateRef = "refs/heads/state/demo/inst_01GITTARGET"
)

// A write is one parentless commit of the files at the keys an object store
// uses, by morzer with the installation for an address, and a fresh reader
// finds them (decisions 3 and 15).
func TestAGitTargetWritesOneParentlessCommitAReaderFinds(t *testing.T) {
	g := newGitServer(t)
	ctx := context.Background()
	require.NoError(t, g.adapter().PutObjects(ctx, g.ref(), []ports.ObjectChange{
		{Key: "fleet/demo/inst_01GITTARGET/facts.age", Data: []byte("sealed")},
		{Key: gitFleetKey, Data: []byte(`{"schema":6}`)},
		{Key: gitFleetKey + ".minisig", Data: []byte("signature")},
	}))

	parents := gitRun(t, g.dir, "log", "--format=%P|%an|%ae", gitFleetRef)
	assert.Equal(t, "|morzer|inst_01GITTARGET", parents, "the commit has a parent, or names somebody other than morzer")
	assert.ElementsMatch(t, []string{
		"fleet/demo/inst_01GITTARGET/facts.age", gitFleetKey, gitFleetKey + ".minisig",
	}, strings.Split(gitRun(t, g.dir, "ls-tree", "-r", "--name-only", gitFleetRef), "\n"))

	fresh := g.adapter()
	keys, err := fresh.ObjectKeys(ctx, g.ref(), "fleet/demo/inst_01GITTARGET")
	require.NoError(t, err)
	assert.Len(t, keys, 3)
	got, err := fresh.GetObject(ctx, g.ref(), gitFleetKey)
	require.NoError(t, err)
	assert.Equal(t, `{"schema":6}`, string(got))

	// A second write replaces the ref: still one commit, with no history.
	require.NoError(t, fresh.PutObjects(ctx, g.ref(), []ports.ObjectChange{{Key: gitFleetKey, Data: []byte(`{"schema":7}`)}}))
	assert.Equal(t, "1", gitRun(t, g.dir, "rev-list", "--count", gitFleetRef), "the ref keeps history")
}

// A ref the repository does not have is nothing there, not an error, in an
// empty repository as in one holding other refs (decision 16).
func TestAMissingRefOnAGitTargetIsEmpty(t *testing.T) {
	g := newGitServer(t)
	ctx := context.Background()
	for _, when := range []string{"empty repository", "another ref present"} {
		t.Run(when, func(t *testing.T) {
			a := g.adapter()
			keys, err := a.ObjectKeys(ctx, g.ref(), "state/demo/inst_01GITTARGET")
			require.NoError(t, err)
			assert.Empty(t, keys)
			_, err = a.GetObject(ctx, g.ref(), gitStateKey)
			assert.ErrorIs(t, err, fs.ErrNotExist)
			tip, err := a.PrefixTip(ctx, g.ref(), "state/demo/inst_01GITTARGET")
			require.NoError(t, err)
			assert.Empty(t, tip)
			g.commitBlobs(t, "refs/heads/fleet/demo/inst_01OTHER", map[string][]byte{"fleet/demo/inst_01OTHER/status.json": []byte("{}")})
		})
	}
}

// Of two writers that read the same tip, the second is refused rather than
// writing over the first: the push names the tip it read (decisions 13, 21).
func TestASecondWriterToAGitRefIsRefusedNotMerged(t *testing.T) {
	g := newGitServer(t)
	ctx := context.Background()
	require.NoError(t, g.adapter().PutObject(ctx, g.ref(), gitFleetKey, []byte("first")))

	a, b := g.adapter(), g.adapter()
	_, err := a.GetObject(ctx, g.ref(), gitFleetKey)
	require.NoError(t, err)
	_, err = b.GetObject(ctx, g.ref(), gitFleetKey)
	require.NoError(t, err)

	require.NoError(t, a.PutObject(ctx, g.ref(), gitFleetKey, []byte("from a")))
	err = b.PutObject(ctx, g.ref(), gitFleetKey, []byte("from b, older"))
	require.Error(t, err, "a write over a ref that moved since it was read was accepted")
	assert.Contains(t, err.Error(), "moved")

	got, err := g.adapter().GetObject(ctx, g.ref(), gitFleetKey)
	require.NoError(t, err)
	assert.Equal(t, "from a", string(got), "the refused write replaced the ref anyway")
}

// The tick asks for its one ref with protocol v2's ls-refs, and fetches
// nothing; against a server that speaks only v0 it reads the advertisement
// and keeps its own ref (decision 5).
func TestTheTickAsksForOneRefAndFetchesNothing(t *testing.T) {
	g := newGitServer(t)
	ctx := context.Background()
	commit := g.commitBlobs(t, gitStateRef, map[string][]byte{gitStateKey: []byte("doc")})
	g.commitBlobs(t, "refs/heads/state/demo/inst_01GITTARGETX", map[string][]byte{"state/demo/inst_01GITTARGETX/1.age": []byte("x")})

	for _, v0 := range []bool{false, true} {
		t.Run(fmt.Sprintf("v0=%v", v0), func(t *testing.T) {
			g.set(func(g *gitServer) { g.v0Only = v0 })
			g.reset()
			tip, err := g.adapter().PrefixTip(ctx, g.ref(), "state/demo/inst_01GITTARGET")
			require.NoError(t, err)
			assert.Equal(t, commit, tip, "the tip is another ref's, or not the ref's")
			requests := g.reset()
			var lsRefs, wants int
			for _, r := range requests {
				if r.lsRefs {
					lsRefs++
				}
				if r.wants {
					wants++
				}
			}
			assert.Zero(t, wants, "the tick fetched objects")
			if v0 {
				assert.Zero(t, lsRefs, "a v0 server was sent a v2 command")
				assert.Len(t, requests, 1, "a v0 answer took more than the advertisement")
			} else {
				assert.Equal(t, 1, lsRefs, "the tick did not ask with ls-refs")
			}
		})
	}
}

// A ref holding more than a manager reads is refused, whatever the wire
// carried: one object past MaxObjectBytes by its declared size, and files
// each under it that inflate past the total from a pack far smaller
// (decision 14).
func TestAGitRefPastTheBoundsIsRefused(t *testing.T) {
	g := newGitServer(t)
	ctx := context.Background()
	t.Run("one object past MaxObjectBytes", func(t *testing.T) {
		g.commitBlobs(t, gitStateRef, map[string][]byte{gitStateKey: bytes.Repeat([]byte{0}, ports.MaxObjectBytes+1)})
		_, err := g.adapter().GetObject(ctx, g.ref(), gitStateKey)
		require.Error(t, err)
		assert.ErrorIs(t, err, ports.ErrObjectTooLarge)
	})
	t.Run("a small pack that inflates past the total", func(t *testing.T) {
		files := map[string][]byte{}
		for n := range 20 {
			files[fmt.Sprintf("state/demo/inst_01GITTARGET/%d.age", n)] = bytes.Repeat([]byte{byte(n)}, ports.MaxObjectBytes-1)
		}
		g.commitBlobs(t, gitStateRef, files)
		_, err := g.adapter().GetObject(ctx, g.ref(), gitStateKey)
		require.Error(t, err)
		assert.True(t, errors.Is(err, ports.ErrObjectTooLarge), "%v", err)
	})
}

// A listing reads every ref under its prefix in batches; one ref past the
// bounds is listed and reads as too large, and the rest are read (decision
// 17).
func TestAGitListingReadsAroundAnOversizedRef(t *testing.T) {
	g := newGitServer(t)
	ctx := context.Background()
	for n := range 3 {
		id := fmt.Sprintf("inst_01FLEET%d", n)
		g.commitBlobs(t, "refs/heads/fleet/demo/"+id, map[string][]byte{"fleet/demo/" + id + "/status.json": []byte(id)})
	}
	g.commitBlobs(t, "refs/heads/fleet/demo/inst_01HUGE", map[string][]byte{
		"fleet/demo/inst_01HUGE/status.json": bytes.Repeat([]byte{1}, ports.MaxObjectBytes+1),
	})

	a := g.adapter()
	keys, err := a.ObjectKeys(ctx, g.ref(), "fleet")
	require.NoError(t, err)
	assert.Len(t, keys, 4, "a ref was left out of the listing: %v", keys)
	for n := range 3 {
		id := fmt.Sprintf("inst_01FLEET%d", n)
		got, err := a.GetObject(ctx, g.ref(), "fleet/demo/"+id+"/status.json")
		require.NoError(t, err)
		assert.Equal(t, id, string(got))
	}
	_, err = a.GetObject(ctx, g.ref(), "fleet/demo/inst_01HUGE/status.json")
	assert.ErrorIs(t, err, ports.ErrObjectTooLarge)
}

// A token is sent as basic authentication and never appears in what the
// adapter says when the repository refuses it (decision 10).
func TestAGitTokenLogsInAndIsNeverSaid(t *testing.T) {
	g := newGitServer(t)
	g.set(func(g *gitServer) { g.token = "pw1a2b" })
	ctx := context.Background()

	ref := g.ref()
	_, err := g.adapter().GetObject(ctx, ref, gitFleetKey)
	require.Error(t, err, "the repository let in a request with no token")

	ref.Credentials.Token = "pw1a2b"
	require.NoError(t, g.adapter().PutObject(ctx, ref, gitFleetKey, []byte("row")))

	ref.Credentials.Token = "pw1a2b-wrong"
	_, err = g.adapter().PrefixTip(ctx, ref, "fleet/demo/inst_01GITTARGET")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "pw1a2b", "the token reached an error message")
}

// gitSSHServer serves git-upload-pack and git-receive-pack over SSH, passing
// GIT_PROTOCOL through when the client sets it, as git hosts do.
func gitSSHServer(t *testing.T, host sshKey, authorized ssh.PublicKey, root string) string {
	t.Helper()
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if !bytes.Equal(key.Marshal(), authorized.Marshal()) {
				return nil, errors.New("unknown key")
			}
			return &ssh.Permissions{}, nil
		},
	}
	cfg.AddHostKey(host.signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveGitSSH(conn, cfg, root)
		}
	}()
	return listener.Addr().String()
}

func serveGitSSH(conn net.Conn, cfg *ssh.ServerConfig, root string) {
	defer func() { _ = conn.Close() }()
	_, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "")
			continue
		}
		ch, requests, err := nc.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer func() { _ = ch.Close() }()
			var env []string
			for req := range requests {
				switch req.Type {
				case "env":
					var kv struct{ Name, Value string }
					if ssh.Unmarshal(req.Payload, &kv) == nil && kv.Name == "GIT_PROTOCOL" {
						env = append(env, "GIT_PROTOCOL="+kv.Value)
						_ = req.Reply(true, nil)
						continue
					}
					_ = req.Reply(false, nil)
				case "exec":
					var cmd struct{ Command string }
					_ = ssh.Unmarshal(req.Payload, &cmd)
					verb, path, _ := strings.Cut(cmd.Command, " ")
					path = strings.Trim(path, "'")
					if verb != "git-upload-pack" && verb != "git-receive-pack" {
						_ = req.Reply(false, nil)
						return
					}
					_ = req.Reply(true, nil)
					run := exec.Command("git", strings.TrimPrefix(verb, "git-"), filepath.Join(root, path))
					run.Env = append(os.Environ(), env...)
					run.Stdin, run.Stdout, run.Stderr = ch, ch, ch.Stderr()
					status := 0
					if err := run.Run(); err != nil {
						status = 1
					}
					_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(status)}))
					return
				default:
					_ = req.Reply(false, nil)
				}
			}
		}()
	}
}

// Over SSH, with the host key pinned: a write, a read and the tick's ask,
// and a target that pins no host key is refused (decision 10).
func TestAGitTargetOverSSH(t *testing.T) {
	gitExecPath(t)
	client, host := newSSHKey(t), newSSHKey(t)
	root := t.TempDir()
	gitRun(t, root, "init", "--quiet", "--bare", "-b", "main", filepath.Join(root, "fleet.git"))
	addr := gitSSHServer(t, host, client.public, root)
	ctx := context.Background()

	ref, err := ports.SyncTargetURL("git+ssh://git@" + addr + "/fleet.git")
	require.NoError(t, err)
	ref.Credentials = ports.TargetCredentials{PrivateKey: client.private, KnownHosts: sshKnownHostsLine(t, addr, host.public)}

	require.NoError(t, gitrepo.New().PutObject(ctx, ref, gitFleetKey, []byte("over ssh")))
	got, err := gitrepo.New().GetObject(ctx, ref, gitFleetKey)
	require.NoError(t, err)
	assert.Equal(t, "over ssh", string(got))
	tip, err := gitrepo.New().PrefixTip(ctx, ref, "fleet/demo/inst_01GITTARGET")
	require.NoError(t, err)
	assert.Equal(t, gitRun(t, filepath.Join(root, "fleet.git"), "rev-parse", gitFleetRef), tip)

	ref.Credentials.KnownHosts = ""
	_, err = gitrepo.New().GetObject(ctx, ref, gitFleetKey)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pins no host key")
}

// connectProxy is an HTTP CONNECT proxy that counts the tunnels it opens.
type connectProxy struct {
	addr    string
	mu      sync.Mutex
	tunnels []string
}

func newConnectProxy(t *testing.T) *connectProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	p := &connectProxy{addr: listener.Addr().String()}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go p.serve(conn)
		}
	}()
	return p
}

func (p *connectProxy) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	br := bufio.NewReader(conn)
	req, err := http.ReadRequest(br)
	if err != nil || req.Method != http.MethodConnect {
		return
	}
	upstream, err := net.Dial("tcp", req.Host)
	if err != nil {
		_, _ = conn.Write([]byte("HTTP/1.1 502 Bad Gateway\r\n\r\n"))
		return
	}
	defer func() { _ = upstream.Close() }()
	p.mu.Lock()
	p.tunnels = append(p.tunnels, req.Host)
	p.mu.Unlock()
	_, _ = conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	go func() { _, _ = io.Copy(upstream, br) }()
	_, _ = io.Copy(conn, upstream)
}

// Through sync.proxy, every request to a git+https target goes through the
// proxy, and one that cannot be reached fails it with nothing made directly
// (decision 12).
func TestAGitTargetIsReachedThroughItsProxyAlone(t *testing.T) {
	g := newGitServer(t)
	p := newConnectProxy(t)
	ctx := context.Background()
	ref := g.ref()
	ref.Proxies = []ports.ProxyRoute{{URL: "http://" + p.addr}}

	require.NoError(t, g.adapter().PutObject(ctx, ref, gitFleetKey, []byte("through the proxy")))
	_, err := g.adapter().PrefixTip(ctx, ref, "fleet/demo/inst_01GITTARGET")
	require.NoError(t, err)
	p.mu.Lock()
	tunnels := len(p.tunnels)
	p.mu.Unlock()
	assert.Positive(t, tunnels, "no request went through the proxy")

	dead, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	deadAddr := dead.Addr().String()
	require.NoError(t, dead.Close())
	ref.Proxies = []ports.ProxyRoute{{URL: "http://" + deadAddr}}
	g.reset()
	_, err = g.adapter().GetObject(ctx, ref, gitFleetKey)
	require.Error(t, err, "a read went through with its proxy unreachable")
	_, err = g.adapter().PrefixTip(ctx, ref, "fleet/demo/inst_01GITTARGET")
	require.Error(t, err)
	assert.Empty(t, g.reset(), "a request reached the repository directly")
}

// An https:// proxy carries a git target's requests with its login inside
// TLS to the proxy, verified against the roots the repository is (RFC 0072).
func TestAGitTargetIsReachedThroughAnHTTPSProxy(t *testing.T) {
	g := newGitServer(t)
	p := proxylab.Start(t, proxylab.HTTPS, "relay", "pw", nil)
	ctx := context.Background()
	ref := g.ref()
	ref.Proxies = []ports.ProxyRoute{{URL: p.URL(), Username: "relay", Password: "pw"}}

	require.NoError(t, g.adapter().PutObject(ctx, ref, gitFleetKey, []byte("through TLS to the proxy")))
	got, err := g.adapter().GetObject(ctx, ref, gitFleetKey)
	require.NoError(t, err)
	assert.Equal(t, "through TLS to the proxy", string(got))
	assert.NotEmpty(t, p.Targets(), "no request went through the proxy")
}

// Files git packs as deltas of each other are read whole: the pack's
// deltas are resolved, and checked against the hashes the commit names.
func TestAGitRefPackedAsDeltasReadsWhole(t *testing.T) {
	g := newGitServer(t)
	ctx := context.Background()
	base := bytes.Repeat([]byte("morzer git target delta base line\n"), 4096)
	other := append(bytes.Clone(base[:len(base)-6]), []byte("edit!\n")...)
	g.commitBlobs(t, gitStateRef, map[string][]byte{
		"state/demo/inst_01GITTARGET/1.age": base,
		"state/demo/inst_01GITTARGET/2.age": other,
	})
	a := g.adapter()
	got1, err := a.GetObject(ctx, g.ref(), "state/demo/inst_01GITTARGET/1.age")
	require.NoError(t, err)
	got2, err := a.GetObject(ctx, g.ref(), "state/demo/inst_01GITTARGET/2.age")
	require.NoError(t, err)
	assert.Equal(t, base, got1)
	assert.Equal(t, other, got2)
}

// A tree naming one subtree many times inflates to almost nothing on the
// wire and to millions of paths when walked; the walk is bounded and the ref
// reads as too large (decision 14).
func TestATreeBombIsRefused(t *testing.T) {
	g := newGitServer(t)
	blob := gitPipe(t, g.dir, "x", "hash-object", "-w", "--stdin")
	var leaf, root strings.Builder
	for n := range 100 {
		fmt.Fprintf(&leaf, "100644 blob %s\tf%d\n", blob, n)
	}
	inner := gitPipe(t, g.dir, leaf.String(), "mktree")
	for n := range 100 {
		fmt.Fprintf(&root, "040000 tree %s\td%d\n", inner, n)
	}
	top := gitPipe(t, g.dir, root.String(), "mktree")
	state := gitPipe(t, g.dir, fmt.Sprintf("040000 tree %s\tinst_01GITTARGET\n", top), "mktree")
	demo := gitPipe(t, g.dir, fmt.Sprintf("040000 tree %s\tdemo\n", state), "mktree")
	tree := gitPipe(t, g.dir, fmt.Sprintf("040000 tree %s\tstate\n", demo), "mktree")
	commit := gitPipe(t, g.dir, "", "commit-tree", tree, "-m", "bomb")
	gitRun(t, g.dir, "update-ref", gitStateRef, commit)

	_, err := g.adapter().GetObject(context.Background(), g.ref(), gitStateKey)
	require.Error(t, err)
	assert.ErrorIs(t, err, ports.ErrObjectTooLarge)
}

func gitPipe(t *testing.T, dir, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Env = append(os.Environ(), "GIT_DIR="+dir, "GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

// Two files with the same bytes are one blob in the pushed pack, which git
// accepts; and a write a reader could not fetch back is refused before it
// leaves (decision 14).
func TestAGitWriteHoldsWhatAReaderCanFetch(t *testing.T) {
	g := newGitServer(t)
	ctx := context.Background()
	require.NoError(t, g.adapter().PutObjects(ctx, g.ref(), []ports.ObjectChange{
		{Key: "state/demo/inst_01GITTARGET/1.age", Data: []byte("same")},
		{Key: "state/demo/inst_01GITTARGET/2.age", Data: []byte("same")},
	}), "git refused a pack holding identical files")

	var big []ports.ObjectChange
	for n := range 16 {
		big = append(big, ports.ObjectChange{
			Key: fmt.Sprintf("state/demo/inst_01GITTARGET/%d.age", 10+n), Data: bytes.Repeat([]byte{byte(n)}, ports.MaxObjectBytes),
		})
	}
	before := gitRun(t, g.dir, "rev-parse", gitStateRef)
	err := g.adapter().PutObjects(ctx, g.ref(), big)
	require.Error(t, err, "a ref no reader could fetch was written")
	assert.ErrorIs(t, err, ports.ErrObjectTooLarge)
	assert.Equal(t, before, gitRun(t, g.dir, "rev-parse", gitStateRef))
}

// pushed is the bytes the requests sent to git-receive-pack: the commands and
// the pack.
func pushed(requests []gitRequest) int {
	n := 0
	for _, r := range requests {
		if r.method == http.MethodPost && strings.HasSuffix(r.path, "/git-receive-pack") {
			n += r.size
		}
	}
	return n
}

// A write leaves out of its pack every blob the tip it leases holds (#726): a
// publish whose facts did not change pushes the row, not the facts again, and
// a reader still finds every file.
func TestAGitWriteSendsOnlyWhatItsTipLacks(t *testing.T) {
	g := newGitServer(t)
	ctx := context.Background()
	const factsKey = "fleet/demo/inst_01GITTARGET/facts.age"
	facts := make([]byte, 64<<10)
	_, err := rand.Read(facts)
	require.NoError(t, err)
	publish := func(row string) {
		t.Helper()
		// A new command each time, which reads the ref before it writes.
		require.NoError(t, g.adapter().PutObjects(ctx, g.ref(), []ports.ObjectChange{
			{Key: factsKey, Data: facts},
			{Key: gitFleetKey, Data: []byte(row)},
		}))
	}
	publish(`{"published_at":"2026-12-12T10:00:00Z"}`)
	first := pushed(g.reset())
	require.Greater(t, first, len(facts), "the first publish did not send the facts")

	publish(`{"published_at":"2026-12-12T11:00:00Z"}`)
	assert.Less(t, pushed(g.reset()), len(facts)/16, "a publish sent the facts its tip already holds")
	assert.Equal(t, "1", gitRun(t, g.dir, "rev-list", "--count", gitFleetRef), "the ref keeps history")
	gitRun(t, g.dir, "fsck", "--strict", "--no-dangling")

	fresh := g.adapter()
	got, err := fresh.GetObject(ctx, g.ref(), factsKey)
	require.NoError(t, err)
	assert.Equal(t, facts, got)
	row, err := fresh.GetObject(ctx, g.ref(), gitFleetKey)
	require.NoError(t, err)
	assert.JSONEq(t, `{"published_at":"2026-12-12T11:00:00Z"}`, string(row))
}

// A write that deletes the last file under a ref deletes the ref, leased on
// the tip it read like any write, so a forgotten installation leaves nothing
// a listing reads (#726).
func TestAGitWriteThatLeavesNoFileDeletesTheRef(t *testing.T) {
	g := newGitServer(t)
	ctx := context.Background()
	const factsKey = "fleet/demo/inst_01GITTARGET/facts.age"
	require.NoError(t, g.adapter().PutObjects(ctx, g.ref(), []ports.ObjectChange{
		{Key: factsKey, Data: []byte("sealed")},
		{Key: gitFleetKey, Data: []byte(`{"schema":6}`)},
	}))

	a := g.adapter()
	_, err := a.DeleteObjects(ctx, g.ref(), []string{gitFleetKey})
	require.NoError(t, err)
	assert.Equal(t, factsKey, gitRun(t, g.dir, "ls-tree", "-r", "--name-only", gitFleetRef))

	// Another writer moves the ref: the deletion leases the tip a read,
	// and is refused.
	b := g.adapter()
	_, err = b.ObjectKeys(ctx, g.ref(), "fleet/demo/inst_01GITTARGET")
	require.NoError(t, err)
	require.NoError(t, a.PutObject(ctx, g.ref(), gitFleetKey+".minisig", []byte("signature")))
	_, err = b.DeleteObjects(ctx, g.ref(), []string{factsKey})
	require.Error(t, err, "a deletion over a ref that moved since it was read was accepted")
	assert.Contains(t, err.Error(), "moved")

	_, err = a.DeleteObjects(ctx, g.ref(), []string{factsKey, gitFleetKey + ".minisig"})
	require.NoError(t, err)
	assert.Empty(t, gitRun(t, g.dir, "for-each-ref", "refs/heads/fleet"), "the emptied ref is still there")
	keys, err := g.adapter().ObjectKeys(ctx, g.ref(), "fleet")
	require.NoError(t, err)
	assert.Empty(t, keys)

	// Deleting again is no error, and a write makes the ref again.
	_, err = a.DeleteObjects(ctx, g.ref(), []string{factsKey})
	require.NoError(t, err)
	require.NoError(t, a.PutObject(ctx, g.ref(), gitFleetKey, []byte(`{"schema":7}`)))
	assert.Equal(t, gitFleetKey, gitRun(t, g.dir, "ls-tree", "-r", "--name-only", gitFleetRef))
}

// A ref an older manager emptied, a commit of an empty tree, is deleted by
// the next write that leaves it no file, though that write changes nothing
// in it.
func TestAGitRefLeftEmptyIsDeletedByTheNextDelete(t *testing.T) {
	g := newGitServer(t)
	g.commitBlobs(t, gitFleetRef, map[string][]byte{})
	require.NotEmpty(t, gitRun(t, g.dir, "for-each-ref", gitFleetRef))

	_, err := g.adapter().DeleteObjects(context.Background(), g.ref(), []string{gitFleetKey})
	require.NoError(t, err)
	assert.Empty(t, gitRun(t, g.dir, "for-each-ref", gitFleetRef), "the empty ref is still there")
}

// A redirect off the repository's HTTPS host is refused, so the login it
// carries never leaves over plaintext or to another host.
func TestAGitRedirectOffItsHostIsRefused(t *testing.T) {
	g := newGitServer(t)
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a request followed the redirect to plain HTTP")
	}))
	t.Cleanup(plain.Close)
	redirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(redirect.Close)
	pool := x509.NewCertPool()
	pool.AddCert(redirect.Certificate())
	ref, err := ports.SyncTargetURL("git+https://" + strings.TrimPrefix(redirect.URL, "https://") + "/fleet.git")
	require.NoError(t, err)
	ref.Credentials.Token = "pw1a2b"

	_, err = gitrepo.New(gitrepo.WithRootCAs(pool)).PrefixTip(context.Background(), ref, "fleet/demo/inst_01GITTARGET")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "off its own HTTPS host")
	_ = g
}

// A repository whose path holds an escaped character is asked for at that
// path, not at the part before it: an unescaped # would end the path there.
// (git http-backend itself cuts a path at #, so what is checked is the
// request the server received.)
func TestAGitPathWithAnEscapedCharacterIsAskedForWhole(t *testing.T) {
	g := newGitServer(t)
	ref, err := ports.SyncTargetURL("git+https://" + strings.TrimPrefix(g.srv.URL, "https://") + "/team%23blue/fleet.git")
	require.NoError(t, err)
	g.reset()
	_, _ = g.adapter().PrefixTip(context.Background(), ref, "fleet/demo/inst_01GITTARGET")
	_, _ = g.adapter().GetObject(context.Background(), ref, gitFleetKey)
	requests := g.reset()
	require.NotEmpty(t, requests)
	for _, r := range requests {
		assert.True(t, strings.HasPrefix(r.path, "/team#blue/fleet.git/"), "asked for %q", r.path)
	}
}
