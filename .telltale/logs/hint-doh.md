# hint-doh · #484, the sync hint over DNS over HTTPS, through the sync proxies

On branch `hint-doh` from `main` at `fce8ffa1`. Implements #484, the follow-up
#482 deferred: with `sync.hint_resolver` set, the hint's TXT set is resolved
with DNS over HTTPS (RFC 8484) instead of the system resolver, and with
`sync.proxy` set that request goes through the same proxies as the store,
fail-closed. For 0.21.0, with #483. The decisions it needs were put to the
author with the plan and ruled on 2026-12-01.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-12-01

- `sync.hint_resolver`: an `https://` URL with no login, stored in installation
  state; `http://` refused. Cleared, it is the system resolver again.
- With it set, the hint's TXT set comes from the resolver by RFC 8484, with
  the bounds the system path has (at most 8 strings of 255 bytes), a capped
  response size, and the 10 s bound; any failure is an unreadable hint and
  never fails a cycle.
- With `sync.proxy` set, the request goes through those proxies and their
  logins, in order, never direct; TLS throughout.
- The S3 adapter's proxy dialing moves, unchanged, into a package both use.

| File | Change |
|---|---|
| `internal/adapters/target/s3/proxy.go` → a shared package | The dialer #472 built, moved as it is; the S3 adapter uses it. |
| `internal/adapters/dnshint` | DNS over HTTPS beside the system resolver. |
| `internal/ports/hint.go`, `internal/lifecycle/ops/sync.go`, `settings.go` | The lookup takes the resolver URL and the routes; the setting. |
| `internal/domain/sync.go` | `SyncConfig.HintResolver`, validated. |
| Tests, `pages/docs`, `CHANGELOG.md` | A fake DoH server, the proxy lab, a real resolver by hand; docs; `### Added`. |

### Decisions this plan needs

1. Wire format. Lean: RFC 8484 `application/dns-message` by GET, encoded with
   `golang.org/x/net/dns/dnsmessage` (already in `go.mod`); not the JSON form,
   which is no standard.
2. The proxy dialer. Lean: extracted into a shared package, not copied, so
   the fail-closed rule cannot drift between two copies.
3. The port. Lean: `LookupTXT` takes the resolver URL and the proxy routes the
   lifecycle resolved; the adapter chooses the system resolver or DNS over
   HTTPS; the lifecycle stays free of network code.
4. Schema. Lean: shares installation schema 26 with #483, 0.21.0 being
   unreleased.
5. Without `sync.proxy`. Lean: direct, the resolver seeing the machine's
   address, as the docs say; fail-closed only when proxies are set.
6. The fleet row. Lean: never carries the resolver URL, as it carries no hint
   name.

### Rulings, 2026-12-01

The author ruled "record leans" on 2026-12-01, so each lean stands.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T20:17:41Z
attempt: 1
claim: sync.hint_resolver is refused because #482 deferred DNS over HTTPS, so a hint is always read through the system resolver, which sees the machine's queries whatever sync.proxy says
evidence: internal/lifecycle/ops/settings.go:632
action: decided
proposal: ASSUMED — sync.hint_resolver takes an https URL with no login; with it set the hint's TXT set is resolved by RFC 8484 GET as application/dns-message through golang.org/x/net/dns/dnsmessage, with the system path's bounds, a capped response and a 10 s bound, any failure an unreadable hint; with sync.proxy set it goes through those proxies and logins, never direct; without, direct; the fleet row never carries the URL
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T20:17:41Z
attempt: 1
claim: the proxy dialing #472 built, which tries routes in order and never falls back to a direct connection, lives privately in the S3 adapter, and the hint adapter needs the same dialing
evidence: `git show fce8ffa1:internal/adapters/target/s3/proxy.go | sed -n '111p'` — func dialProxied(ctx context.Context, routes []ports.ProxyRoute, base *tls.Config, addr string) (net.Conn, error) {
action: decided
proposal: ASSUMED — the dialer moves unchanged into a package the S3 and hint adapters share, proven by the existing proxy tests; LookupTXT takes the resolver URL and the routes the lifecycle resolved, so the lifecycle holds no network code; SyncConfig.HintResolver shares installation schema 26 with #483
```

**Drift count: 0.**

## Building, 2026-12-01

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T20:22:16Z
attempt: 1
claim: the rulings say how a hint is resolved over HTTPS but not how the answer is read, how large it may be, what trusts the resolver's certificate, nor what the direct path does with the environment's proxy
evidence: internal/adapters/dnshint/dnshint.go:25
action: decided
proposal: ASSUMED — every TXT record in the answer section is read, CNAMEs followed as the resolver gives them, each record's strings joined as Go's own resolver joins them; the body is capped at 64 KiB; the resolver's certificate is checked against the system's roots; the direct path is Go's default transport, which honours HTTPS_PROXY as the store's direct path does, and the proxied path never reads the environment
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T20:22:16Z
attempt: 1
claim: the hint's routes come from sync.proxy and sync.proxy_credentials, whose logins can fail to resolve, and the system resolver, used with no sync.hint_resolver, cannot go through a proxy at all
evidence: internal/lifecycle/ops/sync.go:192
action: decided
proposal: ASSUMED — the lifecycle resolves the routes only when sync.hint_resolver is set, as it does for the store; a route that cannot be resolved makes the hint unreadable and is never replaced by a direct path; without sync.hint_resolver the system resolver reads the hint and sync.proxy does not apply to it, which the docs say; doctor's hint check says when the hint is read over HTTPS, never the URL
```

**Drift count: 0.**

## Built, 2026-12-01

- The S3 adapter's proxy dialing moved unchanged to
  `internal/adapters/proxydial` (`Dial`, `Conn`, `Failed`, `Attempt`); the
  S3 unit tests and `go test -tags docker ./test/suite -run
  TestAStoreReachedOnlyThroughAProxy` (7 subtests) pass as before, and the
  moved bodies differ only by the renames.
- `SyncConfig.HintResolver` (schema 26, shared), validated in `Validate` and
  by the setting; `ports.HintLookup` carries the resolver and the routes the
  lifecycle resolved from sync.proxy and its logins, only with a resolver;
  the adapter's RFC 8484 GET, through `proxydial.Dial` with routes and never
  directly then, Go's default transport without; doctor says "read over
  HTTPS" and never the URL; the row carries neither.
- Red first: the adapter's and the suite's tests did not compile before the
  port, the field and the setting existed; the #483 test that expected the
  setting refused now leaves it out.
- By hand, through https://cloudflare-dns.com/dns-query: `_dmarc.google.com`
  returned 1 string (`v=DMARC1; p=reject; ...`), and `nothing.morzer.invalid`
  NXDOMAIN, an error.
- Fourteen sabotage runs, each file restored from git. Twelve went red at once.
  Two stayed green: the status check, whose test sent an empty body that also
  failed to parse, which now carries a valid answer and goes red; and the
  setting's own validation, which `Installation.Validate` repeats on the same
  values, so a second guard rather than a gap. Before them, the cap's and the
  type's cases were found to send unparseable bodies too, and now send valid
  answers.
- `go vet` (no tag, docker, podman), `go test ./...`, golangci-lint (0
  issues), runtimecheck (19, 0 runtime branches), `just docs-check` and the
  changelog validator (220) pass.
- `just log-check` fails on two citations of
  `internal/adapters/target/s3/proxy.go` lines the ruled move took away: this
  log's attempt-1 entry (`:111`) and `.telltale/specs/0066-reaching-a-backup-target-through-a-proxy/phases/p1.yaml`'s (`:104-126`).
  The code they cite is now `internal/adapters/proxydial/proxydial.go:54`.
  Both entries are left as written; the log is append-only.

**Drift count: 0.**

## Citation pinned, 2026-12-01

#484 moved the proxy dialer out of `internal/adapters/target/s3/proxy.go`
into `internal/adapters/proxydial`, so a citation above pointed at lines
that file no longer has. By the author's ruling of 2026-12-01, that one
`evidence:` value now names the same lines at the commit the entry saw,
with `git show`; the entry is otherwise as written.

**Drift count: 0.**

## Review of #487, 2026-12-01

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T21:07:06Z
attempt: 2
claim: the DoH client follows every redirect, so a resolver, or anything in front of it, can send the query on to a plain http:// address
evidence: internal/adapters/dnshint/dnshint.go:83
action: decided
proposal: ASSUMED — a redirect is followed only to an https:// address, through the same routes; any other is refused and the hint is unreadable
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T21:07:06Z
attempt: 2
claim: a failed request's error carries the resolver's whole URL into --verbose output, path and query included, where a resolver's token can sit
evidence: internal/domain/sync.go:162
action: decided
proposal: ASSUMED — sync.hint_resolver refuses a query string and a fragment, which the RFC 8484 GET adds its own to; a path, which some resolvers use for an account, stays allowed; a failed request is reported by its operation, the resolver's host and the cause, never the URL
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T21:07:06Z
attempt: 2
claim: the proxy dialer accepts only 200 to CONNECT, where RFC 9110 has any 2xx open the tunnel, so a proxy answering 2xx otherwise is refused on the store's path and the hint's alike
evidence: internal/adapters/proxydial/proxydial.go:154
action: decided
proposal: ASSUMED — CONNECT accepts any 2xx; RFC 0066's store path changes with it, proven by the proxy tests and the docker proxy suite
```

Corrected citations for the attempt-1 entries of 2026-12-01T20:22:16Z, which
stay as written: the decision on how an answer is read is
`internal/adapters/dnshint/dnshint.go:57-141` (`overHTTPS` and `txtAnswers`),
and the decision on routes is `internal/lifecycle/ops/sync.go:210-225`
(`lookupHint`).

**Drift count: 0.**

Built for round 1 of #487, each red first: https-only redirects
(`TestARedirectIsFollowedOnlyToHTTPS`), truncated answers refused
(`TestATruncatedAnswerIsAnError`), a failed request named by host
(`TestAFailedRequestDoesNotPrintTheResolversURL`) and a query or fragment
refused, a resolver port out of range refused, the 8-string bound counted on
the set, the hint's record cleared when the resolver changes, the HTTPS
resolver named in doctor's remedy, CONNECT open on any 2xx
(`TestATunnelOpensOnAny2xx`; the store's proxy tests and the real-store proxy
suite pass), and three tests that could pass on nothing made to check it. The
bound-on-the-set commit broke the too-many-strings test, whose nine strings
were one; it was not run with that commit, and the next commit gives it nine
distinct strings.

**Drift count: 0.**

## Citations pinned, round 2, 2026-12-02

Three round-1 entries were written before their fixes and cite lines the fixes
then changed, so each now shows the code after. Pinned to the code each
entry saw:

- The failed request's error (b66b5d45): `git show b66b5d45^:internal/adapters/dnshint/dnshint.go | sed -n '85,88p'` — `client.Do` returns its error as it is, the `*url.Error` carrying the resolver's URL.
- CONNECT's status (7c26b06c): `git show 7c26b06c^:internal/adapters/proxydial/proxydial.go | sed -n '154,156p'` — `if resp.StatusCode != http.StatusOK`, refusing every other 2xx.
- The redirect policy (1b1ba7c2): `git show 1b1ba7c2^:internal/adapters/dnshint/dnshint.go | sed -n '83p'` — `client := &http.Client{Transport: r.transport(via.Proxies)}`, with no `CheckRedirect`.

**Drift count: 0.**
