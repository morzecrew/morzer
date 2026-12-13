# RFC 0072 — A proxy reached over TLS, so its login never crosses in the clear

- **Status:** ✅ Complete — shipped 2026-12-03 in #517, for 0.22.0. Proposed
  2026-12-03 from #512, and ruled by the author the same day: decisions 3 to
  6 and 14 as recommended. Decisions 15 and 16 record what execution added,
  from [.telltale/specs/0072-a-proxy-reached-over-tls-so-its-login-never-crosses-in-the-clear/logs/rfc-0072-https-proxy.md](logs/rfc-0072-https-proxy.md),
  accepted by the author 2026-12-04.
- **Scope:** Adds an `https://` proxy scheme beside `http://`, `socks5://`
  and `socks5h://`. morzer opens TLS to the proxy itself, sends the HTTP
  CONNECT and its `Proxy-Authorization` inside that session, then opens TLS
  to the far end through the tunnel as it does today. It is accepted wherever
  a proxy is: a backup target's `--proxy`, `sync.proxy`, and the authority
  commands' `--proxy`. So it reaches `s3://` and `git+https://` targets and
  the DNS hint read that goes through sync's proxies. RFC 0066's attempt,
  fallback order and "never bypassed" rules are unchanged, and a failed TLS
  handshake with the proxy is one more way a proxy fails before anything is
  sent. Contract changes: none. The installation schema holds proxy URLs as
  strings, the fleet row reports a proxy's position and never its address,
  and the journal is untouched. Out of scope: certificate pinning, SOCKS over
  TLS, and any warning about a login sent to a cleartext proxy.
- **Related:** [`internal/adapters/proxydial/proxydial.go`](../../../internal/adapters/proxydial/proxydial.go)
  (`Dial`, `attempt`, `dialThrough`, `connect`);
  [`internal/domain/backuptarget.go`](../../../internal/domain/backuptarget.go)
  (`ProxySchemes`, `ParseProxy`, `proxyShown`, `checkProxies`);
  [`internal/lifecycle/ops/targets.go`](../../../internal/lifecycle/ops/targets.go)
  (`proxyRoutes`, `proxyLogin`);
  [`internal/cli/proxy_flags.go`](../../../internal/cli/proxy_flags.go);
  [`internal/adapters/target/s3/proxy.go`](../../../internal/adapters/target/s3/proxy.go);
  [`internal/adapters/target/gitrepo/remote.go`](../../../internal/adapters/target/gitrepo/remote.go);
  [`internal/adapters/dnshint/dnshint.go`](../../../internal/adapters/dnshint/dnshint.go);
  [`test/proxylab/proxylab.go`](../../../test/proxylab/proxylab.go);
  [0066](../0066-reaching-a-backup-target-through-a-proxy/design.md) (proxies, tried in
  order and never bypassed; decision 3 refused `https://` "for now");
  [0069](../0069-a-git-repository-a-machine-syncs-and-publishes-through/design.md)
  (the git target shares the dial).
- **Discussion:** #512.
- **Origin:** a proxy of the project's own for machines' target traffic,
  with one login per machine, which should not cross the network readable.

---

## 1. Summary

A proxy URL may be `https://host:port`. morzer dials the proxy over TCP,
completes a TLS handshake with it, verified against the system's roots for
the proxy's host name, and sends the CONNECT with its login inside that
session. Then it opens TLS to the target through the tunnel, as for
`http://`. A proxy whose TLS fails, whether its certificate is not trusted
or it does not speak TLS, has failed before anything was sent, so the next
proxy is tried, as for any other proxy failure. Nothing else changes: the
SOCKS schemes stay as they are, and the route, its order and its logins are
recorded as today.

## 2. Motivation

Every scheme a proxy may have today reaches it in cleartext
(`dialThrough`, `proxydial.go:96-129`). The SOCKS5 username and password go
in the clear (`golang.org/x/net/proxy`, called at `proxydial.go:105-117`),
and the HTTP login goes as `Proxy-Authorization: Basic`, base64 and nothing
more (`proxydial.go:142-145`). Anyone on the path can read them: the
machine's own network, which for a relay may be a filtered one, and the
proxy's provider. The target's traffic itself stays private, since
`attempt` handshakes TLS with the target through the tunnel
(`proxydial.go:84-90`). The login does not, and neither does the CONNECT
line, which names the target and so says what the machine is doing.

#512 wants a proxy of the project's own for machines' target traffic: CONNECT
and SOCKS5, one login per machine, refusing everything but the bucket and git
hosts on 443. An allowlist on the proxy limits what a leaked login can reach,
but it does not stop the leak. A WireGuard tunnel to the proxy works, but
puts a moving part on every machine for what one TLS handshake covers. A
relay's own tunnel (`sync.proxy=http://127.0.0.1:10811`) is right for
relays, whose loopback never leaves the machine, but not for servers or
machines with no tunnel of their own.

## 3. Current state

**The schemes.** `ProxySchemes` is `http`, `socks5` and `socks5h`
(`backuptarget.go:229`). `ParseProxy` (`backuptarget.go:234-252`) requires
one of them, a host and an explicit port, and refuses a login, a path, a
query or a fragment. A login is refused because the URL is stored in the
installation's plain state. `proxyShown` prints a refused URL with nothing
before its `@` (`backuptarget.go:257-266`).

**Where a proxy URL is read.** Every path goes through `ParseProxy`:

- `checkProxies` (`backuptarget.go:268-293`), which validates a backup
  target's `proxies` and sync's `proxy` in the installation
  (`installation.go:1410`, `:1417`);
- the `sync.proxy` setting (`settings.go:500-509`);
- `proxyRoutes` (`targets.go:102-149`), which builds the routes from the
  configuration or the command line.

Proxies are allowed only for `s3://` and `git+https://` targets
(`backuptarget.go:276-280`, `targets.go:112-115`). A login comes from a
secret named by `proxy_credentials`, read as `user:password`
(`targets.go:151-162`). On a machine with no installation it comes from
`--proxy-credentials-file` (`proxy_flags.go:56-60`) or the credentials
file's `proxy_username` and `proxy_password` (`ports/target.go:371-374`).
The help text names the schemes in two places (`proxy_flags.go:27`,
`commands.go:1146`).

**The dial.** `Dial` (`proxydial.go:55-72`) tries each route in order and
returns the first connection that works. Otherwise it fails with every proxy
and its error (`Failed`, `proxydial.go:44-51`). `attempt`
(`proxydial.go:77-92`) bounds one proxy to `Attempt`, 30 seconds
(RFC 0066 decision 27), calls `dialThrough`, then handshakes TLS with the
target on a clone of the caller's `base` configuration. `dialThrough` sends
anything that isn't `http` to SOCKS5. For `http` it dials TCP and calls
`connect`, which writes the CONNECT and its login and requires a 2xx with
nothing buffered behind it (`proxydial.go:131-163`).

**The callers.** All three set `DialTLSContext` to `proxydial.Dial`, set
`Proxy` to nil, and refuse a plain dial:

| Caller | Location | TLS roots in `base` |
| --- | --- | --- |
| The s3 target | `s3/proxy.go:44-76` | minio's copy of the system's roots, with any CA from `SSL_CERT_FILE` (`s3.go:254`) |
| The git target | `gitrepo/remote.go:97-121` | `t.roots`, nil (the system's) unless a test sets `WithRootCAs` (`gitrepo.go:76-79`) |
| The DNS hint read | `dnshint.go:166-183` | `r.roots`, nil for the system's (`dnshint.go:38-39`) |

`base` always has `MinVersion: tls.VersionTLS12`.

**What gets recorded.** Each tunnelled connection carries its proxy's
position and URL (`Conn`, `proxydial.go:37-41`). The fleet row keeps the
position only (RFC 0066 decision 17). No schema has a pattern for proxy URLs.

**Measured, Go 1.27, on this machine, 2026-12-03.** A spike drove
proxydial's real `Dial` and `connect` (in package, through `go test
-overlay`, so nothing was written to the tree). It used a CONNECT proxy
served over TLS, the same proxy without TLS, and a TLS target:

- **S1:** `http.Transport` with `Proxy` set to an `https://` URL already
  speaks TLS to the proxy. The proxy saw the request over TLS, with its
  login, and the target answered.
- **S2:** with `DialTLSContext` also set, as all three callers set it, the
  transport calls `DialTLSContext` with the *proxy's* address, not the
  target's. The standard library's proxy support therefore can't sit under
  proxydial. It handles one proxy, chosen before the dial, and gives the
  dial hook a different meaning. proxydial has to open TLS to the proxy
  itself.
- **S3:** today `Dial` with an `https://` route fails inside the loop:
  `https://…: a proxy's scheme must be one of http, socks5, socks5h, and
  "https" is not`.
- **S4:** `Dial` with `http://` written for a proxy that serves TLS fails
  with `unexpected EOF`. By then the CONNECT, login included, has been
  written to the wire in the clear. The proxy's handler never sees it, but
  anyone on the path does.
- **S5:** the dial this RFC proposes, built by hand, works: TCP to the
  proxy, `tls.Client` with the proxy's host as `ServerName`, `connect`
  inside it, then TLS to the target. A proxy whose certificate isn't trusted
  fails with `tls: failed to verify certificate: x509: certificate signed by
  unknown authority`. A proxy that doesn't speak TLS fails with `tls: first
  record does not look like a TLS handshake`, and its handler receives no
  login.

## 4. Goals / Non-goals

**Goals**

- A proxy's login, and the CONNECT line naming the target, never cross the
  network readable, when the proxy is named `https://`.
- The proxy is authenticated by its certificate, so a machine on a hostile
  path cannot be tricked into handing its login to an impostor.
- RFC 0066's rules hold unchanged: proxies tried in order, the next one only
  before anything was sent, never a direct connection.

**Non-goals**

- Pinning a proxy's certificate, or trusting a private CA for it
  (decision 3).
- SOCKS over TLS. It has no standard client (decision 6).
- Detecting or refusing a login sent to a cleartext proxy (decision 14).

## 5. Design

### 5.1 The scheme

`ProxySchemes` gains `https`. `ParseProxy` keeps every other rule: a host,
an explicit port, no login, no path, query or fragment. A proxy on 443 is
written `https://proxy.example.org:443`. Since every path reads proxy URLs
through `ParseProxy` (§3), a backup target's `--proxy`, `sync.proxy` and the
authority commands' `--proxy` all accept it, with nothing more to change.
The help text and the refusal's hint name the new scheme.

### 5.2 The dial

`dialThrough` takes the caller's `base` configuration and handles `https`
as `http`, with one step between the TCP dial and `connect`:

```go
case "https":
	conn, err := forward.DialContext(ctx, "tcp", u.Host)
	// ...
	secured := tls.Client(conn, &tls.Config{
		MinVersion: tls.VersionTLS12,  // decision 5
		RootCAs:    base.RootCAs,      // decision 7
		ServerName: u.Hostname(),      // decision 9
	})                                 // no NextProtos: decision 8
	if err := secured.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("TLS with the proxy: %w", err) // decision 12
	}
	if err := connect(ctx, secured, route, login, addr); err != nil { ... }
	return secured, nil
```

`attempt` then handshakes TLS with the target over the returned connection,
exactly as today: two layers, the target's inside the proxy's. The whole of
it stays inside `Attempt`'s 30 seconds, since the context bounds the
proxy's handshake too.

The proxy's configuration is built fresh, never cloned from `base`. A clone
would carry the target's `ServerName` and minio's ALPN list to a server
that is neither.

### 5.3 Failure and fallback

A TLS failure with the proxy happens before the CONNECT, so before the login
or any request leaves the machine. It is a proxy failing, and the next proxy
is tried (decision 4), as RFC 0066 decision 14 already says of "its
handshake failing". With every proxy failing, the error names each one, and
an `https://` one reads, for instance:

```
no proxy reached store.example.org:443: https://proxy.example.org:443: TLS with the proxy: tls: failed to verify certificate: x509: certificate signed by unknown authority
```

The prefix tells this apart from a TLS failure with the target through a
working proxy, which keeps today's bare TLS error.

### 5.4 What doesn't change

- **The environment's proxy.** A target with no proxies of its own may still
  follow `HTTPS_PROXY` (`gitrepo/remote.go:102`, minio's default transport).
  Go already speaks `https://` proxies there (§3, S1). Nothing changes.
- **SOCKS.** `socks5://` and `socks5h://` dial as today (decision 6).
- **Logins.** These are still read from a secret or a login file, still
  paired with proxies by position, and still scrubbed from messages
  (RFC 0066 decisions 16, 25, 31).
- **Records.** The fleet row's position, the verbose line naming the URL,
  and the journal are unchanged. No schema change (decision 10).

## 6. Tests

- **`internal/domain`:** `ParseProxy` accepts `https://host:port`. It
  refuses `https://` with a login, without a port, or with a path, and
  `proxyShown` hides a login in an `https://` URL as in an `http://` one.
- **`internal/adapters/proxydial`:** through a proxylab CONNECT proxy served
  over TLS:
  - an `https://` route reaches the target, and the proxy saw the CONNECT
    and its login over TLS;
  - a first route whose certificate isn't trusted, and a first route that
    doesn't speak TLS, each fail with the `TLS with the proxy:` prefix. The
    second route then carries the connection, reported as position 2, and
    the failed proxy received no login.
- **`test/proxylab`:** an `HTTPS` kind, the `HTTP` proxy behind a TLS
  listener with httptest's certificate, so the s3, git and hint tests can
  trust it through the roots they already inject (decision 7).
- **`test/suite`:** `config set sync.proxy=https://…` and `backup target
  add --proxy https://…` are accepted and recorded. A git sync through an
  `https://` proxy fetches, and the fleet row reports position 1.

No acceptance-lane change. The real-daemon lane doesn't run proxies, and
the container suite's proxy test exercises the same `Dial`.

## 7. Docs

- `pages/docs/reference/backup-targets.md`, the proxy section's
  **Schemes** bullet: `https://`, what it protects (the login and the
  CONNECT line), that the proxy's certificate is verified against the
  system's roots, and that `http://` written for a TLS proxy sends the
  login in the clear before failing (§3, S4).
- `pages/docs/reference/parameters.md`, `sync.proxy`: the scheme list.
- `pages/docs/reference/commands.md` and anywhere else listing the schemes.
- `CHANGELOG.md`: `### Added`.

## 8. Out of scope

- **Pinning, or a private CA for the proxy** (decision 3). A proxy with an
  ACME certificate needs neither. If one is needed later, a fingerprint in
  the URL fragment is the shape that fits: it isn't secret, so it can live
  in plain state beside the route. `ParseProxy` refuses fragments today, so
  adding it is additive.
- **SOCKS over TLS** (decision 6).
- **A warning for a login sent to a cleartext proxy** (decision 14).
- **Proxies for `ssh://` and `git+ssh://` targets**, still refused
  (RFC 0066 decision 5, RFC 0069 decision 12).

## 9. Risks

- **`http://` written for a TLS proxy** sends the login once in the clear
  before the proxy hangs up (§3, S4). morzer can't tell, because the bytes
  are gone before the answer. The docs say it beside the scheme.
- **An older manager** reading an installation whose proxies include an
  `https://` one refuses the installation, since `checkProxies` validates
  every proxy (`installation.go:1410`, `:1417`). This happens only when a
  manager is downgraded after the setting was made. The refusal names the
  scheme, and `config set` puts it back.
- **Two TLS layers** cost one more handshake per new connection. Connections
  are pooled per transport (`s3/proxy.go:44-76`), so this is once per
  connection, not per request.

## 10. Unresolved questions

None the build needs. Pinning is decision 3's follow-up, should a proxy
without a publicly trusted certificate appear.

## 11. Decisions

The decision rows are in [decisions.yaml](decisions.yaml).

## 12. Phasing

One PR (decision 13). It needs nothing from another RFC.
