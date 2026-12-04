# RFC 0066 — Reaching a backup target through a proxy

- **Status:** ✅ Complete — P1 built 2026-11-30. Decisions 19–23 record what
  the plan and the build settled, and 24–32 what the review of #472 added,
  from [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md).
  ~~📝 Draft —~~ Amended 2026-11-30 after #465 was updated: a target
  may name several proxies, tried in order, and the fleet row says which one
  carried the last fetch (§5.8, §5.9, decisions 13–18, ~~recommended for the
  author's ruling~~ accepted as recommended when the author merged #469 on
  2026-11-30). Proposed 2026-11-30 from #465, and ruled by the author the
  same day: decisions 1–7 as recommended. ~~One PR builds it.~~
- **Scope:** A proxy a backup target is reached through, and one for
  `sync.target`, so that every request to an `s3://` target goes through it
  and the object store never sees the machine's address. That covers the
  reachability check, push, prune, list, verify, fetch, fleet rows, facts,
  attestations and the desired-state fetch. Contract changes: one field on a
  backup target's configuration and one setting, an installation schema
  change, and a field on `ports.TargetRef`. No change to what is stored on a
  target, to `file://` or `ssh://` targets, or to anything else the manager
  connects to.
- **Related:** [`internal/adapters/target/s3/s3.go`](../internal/adapters/target/s3/s3.go)
  (`sharedTransport`, `client`);
  [`internal/ports/target.go`](../internal/ports/target.go) (`TargetRef`);
  [`internal/lifecycle/ops/targets.go`](../internal/lifecycle/ops/targets.go)
  (`resolveTarget`, `targetsFor`, `TargetAdd`);
  [`internal/lifecycle/ops/sync.go`](../internal/lifecycle/ops/sync.go)
  (`fetchDesiredState`);
  [`internal/domain/installation.go`](../internal/domain/installation.go)
  (`BackupTargetConfig`, `SyncConfig`);
  [`internal/cli/commands.go`](../internal/cli/commands.go) (`remoteRead`);
  [0062](0062-backups-of-each-installation-under-a-prefix-of-its-own.md)
  (`prefix_only`, the last setting added to a target);
  [0057](0057-desired-state-an-installation-pulls-and-applies-to-itself.md)
  (`sync.target`).
- **Discussion:** #465.
- **Origin:** a fleet whose object store is its control plane, where every
  relay polls its documents every 15 minutes and must not be linkable by the
  store's operator (#465).

---

## 1. Summary

A backup target, and `sync.target`, can name a proxy:

```sh
morzer backup target add s3://bucket/backups/relay1 --credentials sync_target \
    --proxy socks5h://127.0.0.1:1080
morzer config set sync.proxy=socks5h://127.0.0.1:1080
```

Every request to that target goes through the proxy, and the store sees the
proxy's exit address. A target may name several proxies, tried in order, so
a second independent path carries the traffic when the first is down
(§5.8). When none answers, the operation fails and names each one. Nothing falls back to connecting directly, and the process's
`HTTPS_PROXY` and `NO_PROXY` never decide the route to a target that names a
proxy.

## 2. Motivation

Every request to a backup target goes straight from the machine to the
object store: `backup target add`'s check, push and prune, `fleet publish`,
and the desired-state fetch from `sync.target`. The store therefore sees each
machine's source address at every sync interval, and with it which machines
share a bucket, whatever the objects hold. Encrypting the objects doesn't
help with that.

In #465 the store is a fleet's control plane, and its relays exist so that
their addresses stay unknown to the party they hide from. Such a machine
already runs a tunnel to a trusted machine and can expose a local proxy into
it. morzer needs to use that proxy, for this target and nothing else, and
never route around it.

## 3. Current state

- **The S3 transport.** `sharedTransport` builds the client's transport from
  `minio.DefaultTransport` (`s3.go:238-250`), which takes the proxy from the
  environment. So `HTTPS_PROXY` in morzer's environment works by accident. It
  is undocumented, `sudo` resets it for the CLI, the timers' units carry none,
  and it applies to everything the process connects to, OCI registries and
  notification webhooks included. A `NO_PROXY` that matches the store's host
  quietly sends the requests direct.
- **How a target is resolved.** `resolveTarget` turns a configured target into
  a `ports.TargetRef` with its credentials (`targets.go:51-64`). The
  desired-state fetch builds one from `sync.target` and `sync.credentials`
  through the same function (`sync.go:233`), so the sync target is read
  through the same adapter as a backup target.
- **A target's configuration.** `BackupTargetConfig` holds `url`,
  `credentials` and `prefix_only` (`installation.go:763-779`), and the
  installation schema is at 24 (`installation.go:133`). `sync.target` and
  `sync.credentials` are settings (`settings.go:446`, `settings.go:465`).
- **A target named on the command line.** Every command that reads a target
  takes `--target`, `--credentials-file`, `--installation` and
  `--prefix-only` through one binder (`commands.go:1117`).
- **Go's transport.** With a proxy URL set, `net/http` supports `http`,
  `https`, `socks5` and `socks5h`, and treats `socks5` as `socks5h`: names are
  resolved by the proxy (`net/http/transport.go:121-123`).

## 4. Goals / Non-goals

**Goals**

- A machine can reach its targets so that the store sees only a proxy's
  address, with no name lookup for the store made locally.
- The route is part of the target's configuration: the same for the CLI under
  `sudo`, for the timers, and on a rebuilt machine.
- A proxy that is down fails the operation. It is never routed around.

**Non-goals**

- A proxy for anything else the manager connects to: registries, manager
  updates, notification webhooks.
- `ssh://` targets in this RFC (§8).
- Hiding a machine's traffic from its own network. The proxy is the
  operator's; this RFC only uses it.

## 5. Design

### 5.1 Where the proxy is set

A backup target's configuration gains `proxy`, set by `backup target add
--proxy <url>`, shown by `backup target list`, and carried by the export, so a
rebuilt machine reads its targets as the lost one did.
`InstallationSchemaVersion` moves to 25. `sync.proxy` is a setting beside
`sync.credentials`, for the desired-state fetch.

### 5.2 Schemes

`http://` (CONNECT), `socks5://` and `socks5h://`. Go resolves names through
the proxy for both SOCKS forms, so the store's name is not looked up locally;
the docs recommend `socks5h`, which says so. `https://` proxies and anything
else are refused when the target is added or the setting is set.

The store's endpoint must use TLS when a proxy is set. Through a proxy, a
plain `http://` endpoint lets the proxy read every request, and answer a
write it never forwarded with a success the client cannot tell from the
store's. Over TLS the proxy only carries bytes it cannot read or forge. So a
target, or `sync.target`, whose credentials name an `http://` endpoint is
refused with a proxy, when it is added and when it is read.

### 5.3 Proxy credentials

`--proxy-credentials <secret>`, and `sync.proxy_credentials`, name a secret
holding `user:password`. A proxy URL with credentials in it is refused: the
URL is stored in the installation's plain state and shown by `backup target
list`. A proxy on loopback, the case in #465, usually needs none.

### 5.4 The route

`ports.TargetRef` gains `Proxy`, beside `Credentials`, because the adapter
reads it. `resolveTarget` copies it from the configuration, so every reader,
writer and check that resolves a target gets it, the sync fetch included. The
`s3://` adapter builds a transport per proxy whose `Proxy` function returns
that URL and nothing else. It never reads the environment, so neither
`HTTPS_PROXY` nor `NO_PROXY` changes the route. A target with no proxy keeps
today's transport.

A request the proxy refuses, or cannot be made because the proxy does not
answer, fails with a message naming the proxy and the target. It is never
retried without it.

### 5.5 Targets named on the command line

Every command that takes `--target` takes `--proxy` and `--proxy-credentials`,
through the binder that already gives it `--prefix-only`, for a target no
installation records. A configured target matched by its URL uses its stored
proxy, as it does its credentials. Without `--target`, `--proxy` is refused.

`--proxy-credentials` names a secret, and a machine with no installation has
no secret store: `installation import --from-backup` runs before one exists.
There, the document `--credentials-file` reads, the target's own credentials,
may also carry `proxy_username` and `proxy_password`, and `--proxy` uses them.
The file is read once and never stored, as it is today.

### 5.6 Other schemes

`--proxy` on a `file://` or `ssh://` target is refused when the target is
added, naming the scheme.

### 5.7 `doctor`

`backup.target-reachable` and `backup.target-freshness` reach each target
through its proxy. When the proxy is the failure, the check says so and names
it.

### 5.8 Several proxies, tried in order

`--proxy` may be given more than once, and `sync.proxy` takes a
comma-separated list. A target's configuration holds the list, `proxies`, in
the order given:

```sh
morzer backup target add s3://bucket/backups/relay1 --credentials sync_target \
    --proxy socks5h://127.0.0.1:1080 --proxy socks5h://127.0.0.1:1081
morzer config set sync.proxy=socks5h://127.0.0.1:1080,socks5h://127.0.0.1:1081
```

Each new connection to the store tries the proxies in that order and keeps
the first that carries it. The next one is tried only on a failure before
any request reaches the store:
- the proxy can't be reached, or refuses;
- its handshake fails;
- it can't connect to the store;
- the TLS handshake with the store through it fails.

A request that was sent is never replayed through another proxy, so a write
is never sent twice. A connection that is already open stays in the pool
and is reused, whichever proxy carries it.

When every proxy fails, the operation fails, naming each proxy and why it
failed. It never falls back to connecting directly. Recovery is manual, as
#465 says: the operator repairs one path, such as the machine's tunnel, and
the next request goes through it. Until then, sync reports the target as
unreachable and `doctor` names each proxy.

Proxy credentials pair with proxies by position. `--proxy-credentials` may be
given once per `--proxy`. `sync.proxy_credentials` is a comma-separated list
aligned with `sync.proxy`, where an empty entry means that proxy needs none.
On a machine with no installation, the login in the `--credentials-file`
document applies to every `--proxy` on that command.

### 5.9 Which proxy answered

`--verbose` names the proxy that carried each operation's connections. That
is a local view, so it shows the proxy's URL.

The fleet row's `sync.last_fetch` gains `proxy`: the 1-based index, in the
configured order, of the proxy that carried the last desired-state fetch.
It's absent when no proxy is set. The address is never published, since a
row is plaintext on the target. The row is strict about its fields, so this
moves `FleetSchemaVersion` to 5 (`fleet.go:20-39`, `fleet.go:548`). As for
every field added to a row, an authority reading the fleet is upgraded first.

## 6. Tests

- **The setting.** `--proxy` is recorded, listed, exported and imported. It
  is refused with an unsupported scheme, with credentials in the URL, on a
  `file://` or `ssh://` target, beside an `http://` endpoint, and without
  `--target` on a reader. The
  23 → 24 → 25 migration loads an older installation. Red today: the flag is
  unknown.
- **Through a real proxy.** A docker test runs RustFS, over TLS, behind a
  SOCKS5 proxy and behind an HTTP CONNECT proxy, on a network where the test process
  cannot reach RustFS directly. Push, list, verify, fetch, prune, a fleet row,
  an attestation and the desired-state fetch all succeed through the proxy.
- **Fail closed.** With the proxy stopped, each of those fails and names the
  proxy, and no request reaches RustFS directly, even with `NO_PROXY` set to
  match it.
- **No local lookup.** With `socks5h://`, the store's host name is resolved by
  the proxy. The test gives it a name only the proxy's network can resolve.
- **Environment ignored.** With `HTTPS_PROXY` pointing elsewhere, a target
  with a proxy uses its own, and one without keeps today's behaviour.
- **Several proxies.** With the first stopped and the second up, every
  operation goes through the second. With both stopped, each operation fails
  and names both. A write whose request reached the store through one proxy
  is not sent again through the next, even if that proxy dies before the
  answer comes back.
- **Which one answered.** `--verbose` names the proxy. The fleet row's
  `sync.last_fetch.proxy` holds its index, the row holds no proxy address,
  and a schema 4 reader refuses a schema 5 row.

## 7. Docs

- `reference/backup-targets.md`: `--proxy`, `--proxy-credentials`, the
  schemes, fail-closed, and what the store still sees.
- `reference/desired-state.md`: `sync.proxy` and `sync.proxy_credentials`,
  as lists.
- `reference/fleet.md`: `sync.last_fetch.proxy` and row schema 5.
- `reference/objects-on-a-target.md`: a note that the route does not change
  the objects.
- `CHANGELOG.md`: `### Added`.

## 8. Out of scope

- `ssh://` through a proxy, which needs a SOCKS dialer for the SSH client: a
  later phase if a fleet asks for it.
- One process-wide proxy setting. The point is a route per target.
- `https://` proxies, until a fleet needs one.

## 9. Risks

- **A proxy that misreports success.** Over TLS, a proxy that answers but
  does not forward fails each request as an unreachable store would, and
  nothing is lost. Over plain `http://` it could forge a success, which is
  why §5.2 refuses that combination.
- **A target added without the proxy by mistake.** Its requests go direct,
  as they do today. `backup target list` shows the proxy for each target so
  the difference is visible.
- **Timeouts.** A proxy adds a hop. The bounds that exist (the probe's
  `--timeout`, the transport's response-header timeout) apply unchanged.

## 10. Unresolved questions

None. Each was ruled, or is an `ASSUMED` row the build may depart from.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `ASSUMED` | *(Superseded in part by row 13: a list, `proxies`.)* **Where the proxy is stored.** `proxy` on a backup target's configuration, set by `backup target add --proxy`, listed by `backup target list`, carried by the export; installation schema 25. `ports.TargetRef` gains `Proxy` beside `Credentials`, since the adapter reads it. Was `OPEN`; ruled by the author 2026-11-30: as recommended. |
| 2 | `ASSUMED` | **The desired-state fetch.** A setting, `sync.proxy`, beside `sync.credentials`. The alternative, taking the proxy of a backup target with the same URL, is implicit and breaks when the two are configured apart. Was `OPEN`; ruled by the author 2026-11-30: as recommended. |
| 3 | `ASSUMED` | **Schemes.** `http://`, `socks5://` and `socks5h://`. Go resolves names through the proxy for both SOCKS forms; the docs recommend `socks5h`. `https://` proxies are refused for now. Was `OPEN`; ruled by the author 2026-11-30: as recommended. |
| 4 | `ASSUMED` | *(Refined by row 16: one per proxy.)* **Proxy credentials.** `--proxy-credentials <secret>` (and `sync.proxy_credentials`) naming a secret holding `user:password`. Credentials in the proxy URL are refused, since the URL is stored in plain state. Was `OPEN`; ruled by the author 2026-11-30: as recommended. |
| 5 | `ASSUMED` | **Schemes of target.** `s3://` only. `--proxy` on `file://` is refused, and on `ssh://` until a later phase adds a SOCKS dialer. Was `OPEN`; ruled by the author 2026-11-30: as recommended. |
| 6 | `ASSUMED` | **A target named on the command line.** `--proxy` and `--proxy-credentials` on every command that takes `--target`, as `--prefix-only` is, so `installation import --from-backup` reaches the target through the proxy from the start. Was `OPEN`; ruled by the author 2026-11-30: as recommended. |
| 7 | `ASSUMED` | **`doctor`.** Its target checks reach each target through its proxy, and a proxy that is down is reported as such. Was `OPEN`; ruled by the author 2026-11-30: as recommended. |
| 8 | `ASSUMED` | **Fail closed.** A request through a proxy that fails is never retried direct, and the transport for a target with a proxy never reads `HTTPS_PROXY` or `NO_PROXY`. |
| 9 | `ASSUMED` | `--proxy` without `--target` on a reader is refused, as `--prefix-only` and `--credentials-file` are: a configured target carries its own. |
| 10 | `ASSUMED` | **Phasing.** One PR, with its docs and changelog entry. |
| 11 | `ASSUMED` | **Refines decisions 4 and 6.** On a machine with no installation, where no secret store exists, the `--credentials-file` document may carry `proxy_username` and `proxy_password` for `--proxy`, so a rebuild can reach the target through an authenticated proxy. |
| 12 | `ASSUMED` | **Refines decision 3.** With a proxy, the store's endpoint must use TLS: a plain `http://` endpoint is refused when the target is added and when it is read, since the proxy could read the requests and forge a successful write. |
| 13 | `ASSUMED` | *(2026-11-30, from #465's update)* **Supersedes row 1 in part.** A target holds a list, `proxies`, in the order given: `--proxy` may be repeated, and `sync.proxy` is a comma-separated list. Recommended, for the author's ruling. |
| 14 | `ASSUMED` | *(2026-11-30, from #465's update)* **When the next proxy is tried.** Each new connection tries the proxies in order and keeps the first that carries it. The next one is tried only on a failure before any request reaches the store: the proxy unreachable or refusing, its handshake failing, it failing to connect to the store, or the TLS handshake through it failing. A sent request is never replayed through another proxy. Recommended, for the author's ruling. |
| 15 | `ASSUMED` | *(2026-11-30, from #465's update)* **Refines row 8.** With every proxy failing, the operation fails, naming each proxy and why it failed, and never connects directly. Recovery is manual: the operator repairs one path. Recommended, for the author's ruling. |
| 16 | `ASSUMED` | *(2026-11-30, from #465's update)* **Refines rows 4 and 11.** Proxy credentials pair with proxies by position: `--proxy-credentials` once per `--proxy`, and `sync.proxy_credentials` as a comma-separated list aligned with `sync.proxy`, where an empty entry means none. On a machine with no installation, the `--credentials-file` login applies to every `--proxy` on that command. Recommended, for the author's ruling. |
| 17 | `ASSUMED` | *(2026-11-30, from #465's update)* **Which proxy answered.** `--verbose` names it locally. The fleet row's `sync.last_fetch.proxy` holds the 1-based index of the proxy that carried the last fetch, never its address, and the row moves to `FleetSchemaVersion` 5, so an authority reading the fleet is upgraded first. Recommended, for the author's ruling. |
| 18 | `ASSUMED` | *(2026-11-30, from #465's update)* **Phasing.** Still one PR: several proxies are part of P1, not a later phase. Recommended, for the author's ruling. |
| 19 | `ASSUMED` | *(2026-11-30, from the plan of P1)* **Refines decision 17.** Each tunnelled connection remembers its proxy's index, and the caller reads it through `httptrace.GotConn` in the request's context, so a reused connection reports the proxy that opened it. The adapter port is unchanged. See [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md) (decision 17, attempt 1, 2026-11-30T16:06:47Z). |
| 20 | `ASSUMED` | *(2026-11-30, from the plan of P1)* **Refines decision 17.** At the verbose level, one line per new connection names the proxy URL that carried it, from the same trace. See [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md) (decision 17, attempt 1, 2026-11-30T16:06:47Z). |
| 21 | `ASSUMED` | *(2026-11-30, from the plan of P1)* **Refines decision 14.** The TLS dial offers `h2` and `http/1.1` by ALPN as minio's transport does, measured against RustFS, and keeps HTTP/1.1 if the measurement shows a problem. See [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md) (decision 14, attempt 1, 2026-11-30T16:06:47Z). |
| 22 | `ASSUMED` | *(2026-11-30, from the build of P1)* **Refines decision 14.** The proxied dial never moves a request that was sent to the next proxy. The S3 client's own retry of a failed request is idempotent for S3 and the same as on a direct target. It opens a new connection that tries the proxies from the first again. See [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md) (decision 14, attempt 1, 2026-11-30T16:13:58Z). |
| 23 | `ASSUMED` | *(2026-11-30, from the build of P1)* **Refines decision 21.** minio's transport sets a TLS configuration without `ForceAttemptHTTP2`, so it speaks HTTP/1.1 only. The proxied TLS dial does the same, and neither path negotiates HTTP/2, even against RustFS, which offers `h2`. See [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md) (decision 14, attempt 1, 2026-11-30T16:13:58Z). |
| 24 | `ASSUMED` | *(2026-11-30, from the review of #472)* **Refines decision 8.** A target whose configuration names proxies is read only through them. A credentials file replaces its credentials and never its route. A configured target that fails to resolve is refused rather than read at the bare URL, unless `--proxy` names the route on the command line. See [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md) (decision 8, attempt 2, 2026-11-30T17:31:44Z). |
| 25 | `ASSUMED` | *(2026-11-30, from the review of #472)* **Refines decision 16.** A credentials file read against a configured target keeps that target's proxies. A proxy login in the file replaces the configured logins for every proxy, as the file's credentials replace the stored ones. Without one, each configured login is read from its secret. See [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md) (decision 16, attempt 2, 2026-11-30T17:31:44Z). |
| 26 | `ASSUMED` | *(2026-11-30, from the review of #472)* **Refines decision 4.** No refusal of a proxy URL prints what comes before its `@`, whether the URL parses or not. See [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md) (decision 4, attempt 2, 2026-11-30T17:31:44Z). |
| 27 | `ASSUMED` | *(2026-11-30, from the review of #472)* **Refines decision 14.** Each proxy has 30 seconds to open its tunnel and finish TLS through it. One that takes longer has failed before any request was sent, so its connection is closed and the next is tried. See [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md) (decision 14, attempt 3, 2026-11-30T18:20:58Z). |
| 28 | `ASSUMED` | *(2026-11-30, from the review of #472)* **Refines decision 26.** A refusal prints a proxy URL's scheme only when it is one a proxy may have. Otherwise nothing before the `@` is printed, since a malformed login can hold `://`. See [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md) (decision 26, attempt 3, 2026-11-30T18:20:58Z). |
| 29 | `ASSUMED` | *(2026-11-30, from the review of #472)* **Refines decision 16.** Sync's proxies and logins are checked whenever either is set, so `sync.proxy_credentials` with no `sync.proxy` is refused. See [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md) (decision 16, attempt 3, 2026-11-30T18:20:58Z). |
| 30 | `ASSUMED` | *(2026-11-30, from the review of #472)* **Refines decision 24.** `--proxy` replaces a configured target's proxies before it is resolved, so its stored credentials still apply and the replaced proxies' logins are never read. Only when the stored credentials cannot be read is the bare URL used, through the route `--proxy` names. See [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md) (decision 24, attempt 3, 2026-11-30T18:20:58Z). |
| 31 | `ASSUMED` | *(2026-11-30, from the review of #472)* **Messages about a target.** A message logged about a target scrubs every secret the target is reached with, its credentials and each proxy's password, itself, rather than relying on the log handler having seen them. See [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md) (unlisted, attempt 4, 2026-11-30T20:46:15Z). |
| 32 | `ASSUMED` | *(2026-11-30, from the review of #472)* **Refines decision 24.** An installation that exists and cannot be read leaves its targets' proxies unknown, so an s3 target named with `--target` is refused unless `--proxy` names a route. A machine with no installation has no configured proxies, and reads as before. See [logs/rfc-0066-p1.md](../logs/rfc-0066-p1.md) (decision 24, attempt 4, 2026-11-30T20:46:15Z). |
| 33 | `ASSUMED` | *(2026-12-03, from the plan of #523)* **Refines decisions 1 and 16: a target's proxies change in place.** `backup target set <url>` replaces a target's proxies and their logins with `--proxy` and `--proxy-credentials`, resolved and checked as `add` does, or clears both with `--no-proxy`, which is refused beside them; a command naming neither is refused. The target is read through the new route under the deployment lock, from an installation read inside it, and recorded in the same save only when it answers. Every other field is kept, and the units are not reconciled, since no target is added or removed. Before it, the only way was to remove the target and add it again, which left no target when the new route failed `add`'s check. A desired-state document still cannot set a target or its proxies (RFC 0057 decision 5). See [logs/backup-target-set.md](../logs/backup-target-set.md) (unlisted, attempt 1, 2026-12-03T22:29:30Z); accepted by the author 2026-12-04. |

## 12. Phasing

- **P1 — a proxy per `s3://` target and for `sync.target`, with several proxies tried in order.** Decisions 1–18. ✅ Built 2026-11-30; decisions 19–23 record what the build settled.
