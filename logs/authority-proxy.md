# authority-proxy · #492, `--proxy` for the authority's commands

On branch `authority-proxy` from `main` at `0279b3a2`. Implements #492: the
commands an authority runs against a target, `state publish`, `state ls`,
`state facts` and `fleet ls` among them, connect directly, so the object store
sees the authority's own address on every round once the machines reach it
through proxies (#465, RFC 0066). No RFC governs it beyond RFC 0066's proxy
rules; the decisions it needs were put to the author with the plan and ruled
on 2026-12-02.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-12-02

1. A repeatable `--proxy` on `state publish`, `state ls`, `state facts`,
   `fleet ls`, and every other command that reaches a target with `--target`
   and `--credentials-file`, with the backup readers' semantics: tried in
   order, never direct, `socks5h://`, `socks5://` or `http://`, through the
   shared `proxydial`.
2. Logins: `--proxy-credentials-file <path>`, repeated once per `--proxy`, each
   holding `user:password`, empty for none, so `/proc/self/fd/N` keeps a
   password out of argv.
3. `--json` names the proxy that carried a request by its position, never its
   address.

### Decisions this plan needs

1. Which commands. Lean: every command that takes `--target` with
   `--credentials-file`, enumerated in the build.
2. The login file. Lean: `user:password` on one line.
3. Pairing. Lean: as many `--proxy-credentials-file` as `--proxy`, or none;
   anything else refused.
4. Without `--proxy`. Lean: the direct path unchanged, honouring `HTTPS_PROXY`
   as the store's does.

### Rulings, 2026-12-02

The author ruled "record leans" on 2026-12-02, so each lean stands.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T22:27:42Z
attempt: 1
claim: the authority's commands reach a target directly whatever proxies the machines use, so the store's log names the authority's own address on every round
evidence: internal/cli/state.go:142
action: decided
proposal: ASSUMED — every command that reaches a target with --target and --credentials-file takes a repeatable --proxy with RFC 0066's rules, tried in order and never direct; --proxy-credentials-file, one per --proxy or none, each user:password on one line, an empty file for no login; --json names the proxy by position, never its address; without --proxy the direct path is unchanged
```

**Drift count: 0.**

## Build, attempt 1, before the code

The commands that reach a target named with `--target` and a
`--credentials-file`: `state publish`, `state ls`, `state facts`,
`fleet publish` and `fleet ls` have no `--proxy`; `backup list`,
`backup fetch`, `backup verify` and `installation import --from-backup`
have `--proxy` with `--proxy-credentials`, logins named as secrets. All of
them resolve the target through `targetsFor`.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T22:35:00Z
attempt: 1
claim: the backup readers and installation import already take --proxy with --proxy-credentials, logins named as secrets, which an authority with no installation cannot read; the authority's commands take neither
evidence: internal/cli/commands.go:1139
action: decided
proposal: ASSUMED — state publish, state ls, state facts and fleet ls take --proxy and --proxy-credentials-file; fleet publish, the backup readers and installation import, which run on a machine with an installation, take --proxy-credentials-file beside --proxy-credentials, and the two together are refused
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T22:35:00Z
attempt: 1
claim: a credentials file can already hold one proxy login, proxy_username and proxy_password, which goes to every proxy; a login file per --proxy is a second source for the same route
evidence: internal/lifecycle/ops/targets.go:97
action: decided
proposal: ASSUMED — with --proxy-credentials-file, each file's login replaces the credentials file's for its position, an empty file meaning none; a file is read like --credentials-file, its first line split at the first colon, and one with no colon is refused naming the file and its position, never what it holds
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T22:35:00Z
attempt: 1
claim: each command's --json result is its own type, and the ruling has every one of them name the proxy that carried its requests
evidence: internal/cli/root.go:591
action: decided
proposal: ASSUMED — the --json envelope carries proxy, the position of the --proxy, or of the target's configured proxy, that carried the command's last request to a target, present only when one did; never its address
```

**Drift count: 0.**

## Built, 2026-12-01

- `ops.TargetOptions.ProxyLogins` and `ops.ProxyLogin`: logins read from files,
  applied in `targetsFor` after the routes are resolved, each replacing the
  credentials file's login at its position, an empty one none; a count that
  does not pair, files without proxies, or files beside `--proxy-credentials`
  are refused before the target is reached. Passwords are registered with the
  redactor.
- `internal/cli/proxy_flags.go`: `--proxy` and `--proxy-credentials-file` on
  `state publish`, `state ls`, `state facts` and `fleet ls`; `fleet publish`
  also takes `--proxy-credentials`; `backup list`, `backup fetch`,
  `backup verify` and `installation import --from-backup` take
  `--proxy-credentials-file` beside their `--proxy-credentials`. A file is
  read with `os.ReadFile`, so `/proc/self/fd/N` works; its first line is
  split at the first colon; one that is not a login is named with its
  position, never what it holds.
- The `--json` envelope carries `proxy`, the position, from 1, of the proxy
  that carried the last request to a target, from the proxy observer.
- Red first: the suite tests did not compile before `ProxyLogins` existed;
  `TestTheAuthorityReachesTheTargetThroughItsProxy` read no `proxy` in the
  envelope. `TestTheAuthorityLogsInToItsProxyFromAFile` was written after the
  flags and proven by sabotage.
- `state ls` through a dead proxy reports the target's row as "no proxy …
  answered" and exits 0, as it reports any unreachable target; `fleet ls`
  fails. Neither reaches the store directly.
- Twelve sabotage runs, each red, each file restored: the login files not
  applied; any count of files pairing; a file beside a secret allowed; each of
  the three state commands without its flags (green until
  `TestEveryAuthorityCommandTakesAProxy` was added); `fleet ls` dropping its
  proxies; the envelope naming no proxy; the login not split; a bad login file
  quoted; files not counted against the proxies.
- `go vet` with no tag, `docker` and `podman`, `go test ./...`, golangci-lint
  (0 issues), runtimecheck (19, 0 branches), `just docs-check` (52 pages, 184
  checks), `just log-check`, the changelog validator (220) and, with the
  `docker` tag, `TestAStoreReachedOnlyThroughAProxy` pass.

**Drift count: 0.**

## Review of #497, round 1, 2026-12-01

Times in this log's entries are UTC: the plan and the ruling came on the
evening of 2026-12-01 UTC, 2026-12-02 by the author's clock, which is the date
the ruling's heading gives, and the build's entries follow the ruling. The
decisions made while building are the executor's to decide and log, as
`UNLISTED` decisions are; their grade stands.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T23:27:14Z
attempt: 2
claim: a login file whose first line is blank and whose next line is user:password was read as no login, so the proxy was asked without one; and a file was read whole, however large
evidence: internal/cli/proxy_flags.go:65
action: decided
proposal: ASSUMED — a login file is no login only when it is empty or all whitespace; otherwise, its trailing whitespace aside, it must be exactly one line, user:password, and anything else is refused naming its position, never what it holds; it is read through a 64 KiB limit and refused when larger, still by position, so a /proc/self/fd path still works
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T23:27:14Z
attempt: 2
claim: the proxy observer hears only requests that went through a proxy, so after a proxied request a direct one leaves the envelope's proxy naming the earlier proxy, though the ruling has it name the one that carried the last request
evidence: internal/adapters/target/s3/s3.go:255
action: decided
proposal: ASSUMED — the s3 adapter reports every request, a direct one at position 0; the envelope's proxy is then absent when the last request to an s3 target went directly, the verbose log names only proxied connections, and sync's last fetch already reads 0 as none; ssh:// and file:// targets, which no proxy reaches, report nothing
```

Corrections, appended rather than edited:

- The plan's entry cites `internal/cli/state.go:142`, a line that has since
  moved. Pinned: `git show 0279b3a2:internal/cli/state.go | sed -n 125,128p`
  is `state publish`'s call of `ops.StatePublish`, its target options naming
  no proxy.
- The third attempt-1 entry cites `internal/cli/root.go:591`, which has since
  moved. Pinned: `git show 0279b3a2:internal/cli/root.go | sed -n 566,573p`
  is the only proxy observer before this branch, under `--verbose`, and
  `git show 0279b3a2:internal/ui/jsonout/jsonout.go | sed -n 30,59p` the
  envelope, with no field for a proxy.
- The first attempt-1 entry's proposal leaves `--proxy` out of `fleet publish`:
  `fleet publish` takes `--proxy`, `--proxy-credentials` and
  `--proxy-credentials-file`, as built.
- "Twelve sabotage runs" in the Built section lists eleven; it was eleven.

**Drift count: 0.**

## Built, round 1, 2026-12-01

- Red before each fix: a login file with a blank or whitespace first line, a
  second line, or more than 64 KiB was read (four cases); `fleet publish`
  with unpaired login files stamped its scheduled run before refusing; a
  direct request was not heard by the s3 target's observer; the envelope said
  `"proxy": 0` after a direct request.
- The fail-closed test's weakness was shown before it was fixed: with the s3
  target sabotaged to dial directly when every proxy failed, `fleet ls`
  through a dead proxy still passed, its direct dial failing on a name only
  the proxies resolved. With the store at `localhost` the same sabotage
  turns `fleet ls` and the wrong-login case red.
- Eight sabotage runs, each red, each file restored: the check for a second
  line removed; the read limit without its extra byte; the size check at
  `>=`; a blank first line alone taken for no login; the line's `\r` kept;
  the direct transport left unobserved; only proxied requests reported; and
  the verbose log's guard removed, which a direct `fleet ls` caught.
- `readCredentialsFile` reads `--credentials-file` without a limit, as it
  did before this branch; left as it is, outside this round.

**Drift count: 0.**
