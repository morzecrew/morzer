# rfc-0069-git-target · RFC 0069, a git repository a machine syncs and publishes through

On branch `rfc-0069-build` from `main` at `24978a8b` (#505, the RFC with its
rulings), executing
[RFC 0069](../rfcs/0069-a-git-repository-a-machine-syncs-and-publishes-through.md)
in full, as its §12 phases it: one PR, for 0.22.0. Decisions 7, 8, 9, 11 and
19 were ruled by the author 2026-12-03. The four decisions the plan needs and
the RFC does not make were put to the author with a lean each, and ruled
2026-12-03: as leaned.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-12-03

| File | Change | Rows |
|---|---|---|
| `go.mod`, `go.sum` | `github.com/go-git/go-git/v5` v5.19.4 (Apache-2.0, outside `dependency-review.yml`'s deny list). | 9 |
| `internal/domain/backuptarget.go` | `ParseBackupTarget` refuses `git+https` and `git+ssh` by name; `ParseSyncTarget` accepts them and everything `ParseBackupTarget` accepts. A git URL carrying a password is refused. | 1, 10 |
| `internal/ports/target.go` | `SyncTargetURL`; `ObjectChange`; `PutObjects` on `ObjectStore`; `TargetCredentials.Username` and `.Token`. | 1, 4, 10 |
| `internal/adapters/target/blob/delegate.go` | `PutObjects` as sequential puts and deletes, in the order given. | 4 |
| `internal/adapters/target/registry.go` | `PutObjects` dispatch. The registry is built twice: `Objects` with git, `Targets` without. | 1, 4 |
| `internal/adapters/target/git/` (new) | Keys routed to refs, a depth-1 single-ref fetch into memory, a per-command ref cache, `PutObjects` as one parentless commit pushed with a lease, listings in batches of 64 that split around an oversized ref, the wire and inflated bounds, HTTPS through `proxydial`, SSH through the SSH target's host-key check. | 3, 5, 12–17, 21 |
| `internal/adapters/target/git/lsrefs.go` (new) | The tick's check: protocol v2 `ls-refs` with `ref-prefix` over HTTPS and SSH, falling back to go-git's v0 list; only its own ref kept either way. | 5 |
| `internal/cli/root.go` | Wire the two registries. | 1 |
| `internal/domain/sync.go` | `SyncConfig.RefSeen`; a 10s interval floor for a git target; `SyncInterval` and `TimerInterval` by target kind. | 6, 7 |
| `internal/domain/installation.go` | Schema 27. Validation: the git interval floor, `sync.hint*` refused with a git target, proxies on `git+https` only. | 6, 7, 12 |
| `internal/lifecycle/ops/settings.go` | `sync.target` through `SyncTargetURL` and the `Objects` schemes; the interval floor and hint refusals; `FleetTimer` with a backup target or a git `sync.target`. | 7, 8 |
| `internal/lifecycle/ops/sync.go` | The git tick: check the ref, skip when unchanged and the last read concluded with nothing to retry, record the tip only after; the outcome published with a backup target or a git `sync.target`. | 6, 8 |
| `internal/lifecycle/ops/fleet_publish.go` | The git `sync.target`, and no backup target, when the sync target is git; a failed read of the prior row fails a git publish; writes through `PutObjects`. | 8, 21 |
| `internal/lifecycle/ops/state.go` | `--target` through `SyncTargetURL`; `state publish` writes the newest three pairs through `PutObjects`; a moved ref refused. | 13 |
| `internal/lifecycle/ops/targets.go`, `fleet_row.go` | Sync and `--target` resolution through `SyncTargetURL`; backup paths keep `TargetURL`. | 1 |
| `internal/lifecycle/ops/doctor.go` | Reachability by ls-refs for git; a warning when the fleet ref has not moved in two `fleet.schedule` periods. | 19 |
| `internal/cli` | Help text names the git schemes; `sync status` shows a skip. | 1, 6 |
| `test/suite/git_target_test.go` (new) | Against the real `git http-backend` through `net/http/cgi`, and `git-upload-pack` and `git-receive-pack` behind the in-process SSH lab server. | §6 |
| Docs | `desired-state.md`, `fleet.md`, a GitHub how-to, the reference pages. | §7 |
| `CHANGELOG.md` | `### Added`, under Unreleased. | §7 |

## Rulings, 2026-12-03

Each decision below was put to the author with its lean before any code and
ruled 2026-12-03 as leaned.

```divergence
decision: 9
grade: ASSUMED
class: spec-gap
at: 2026-12-03T03:05:00Z
attempt: 1
claim: Decision 9 chose go-git, and decision 5 relies on protocol v2's ref-prefix for a small tick. go-git v5.19.4, the stable line, speaks no protocol v2: the module has no ls-refs and no Git-Protocol header anywhere, and v2 arrives in v6, still a beta. Under v5 alone every tick downloads the whole ref advertisement on every host. Ruled: go-git v5 for fetch and push, and a client of our own for the tick's ls-refs only, over HTTPS and SSH, falling back to go-git's v0 list. It carries no packfile, which is the reason decision 9 gave for not writing a client, so it departs from the letter of decision 9 and keeps its reason.
evidence: `grep -rln -e ls-refs -e Git-Protocol ~/go/pkg/mod/github.com/go-git/go-git/v5@v5.19.4` prints nothing
action: departed
proposal: ASSUMED — go-git v5 fetches and pushes; the tick's "has the ref moved" is a protocol v2 ls-refs of our own, falling back to the v0 advertisement
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-03T03:05:00Z
attempt: 1
claim: Protocol v2 covers fetch only. receive-pack advertises every ref of the repository before every push, on every host and with every client, git's own included, so each publish downloads bytes in proportion to the number of refs. The RFC names the v0 cost for a tick and is silent on push. Ruled: accepted, and named in the docs beside the v0 note; it is per publish, not per tick.
evidence: rfcs/0069-a-git-repository-a-machine-syncs-and-publishes-through.md:562
action: decided
proposal: UNLISTED — a publish downloads the whole ref advertisement, as every git push does; the docs say so
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-03T03:05:00Z
attempt: 1
claim: Decision 3 puts the row and facts in one commit, and go-git v5 has no partial-clone filter, so fleet ls and state ls download every machine's facts with its row. Facts are bounded at 64 KiB and are usually far smaller. Ruled: accepted, and noted in the docs; the layout stands.
evidence: internal/lifecycle/ops/facts.go:316
action: decided
proposal: UNLISTED — a listing downloads each machine's facts with its row, since one commit carries both (decision 3 stands)
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-03T03:05:00Z
attempt: 1
claim: Decision 10 keeps the token out of argv, the journal and error messages, and is silent on the target URL itself, which settings, the journal and the fleet row record. A URL such as git+https://user:token@host/repo would carry it there. Ruled: a git URL carrying a password is refused, as a proxy URL carrying a login is; a user with no password, git+ssh://git@host, stays allowed.
evidence: internal/domain/backuptarget.go:194
action: decided
proposal: UNLISTED — a git target URL carrying a password is refused, naming the credentials document as where a token goes
```

## Building, 2026-12-03

The URL refusal ruled under U4 needed no code: `ParseSyncTarget` shares
`ParseBackupTarget`'s grammar, which already refuses a URL carrying a password
(`internal/domain/backuptarget.go:101`).

```divergence
decision: UNLISTED
grade: UNLISTED
class: discovery
at: 2026-12-03T05:10:00Z
attempt: 1
claim: The adapter remembers each ref it read within a command, so a key listed and then read is fetched once and a write leases the tip the read saw. A process that runs more than one cycle, as the suite does, then read a state ref's stale snapshot after the ref moved: the tick saw the new tip and the read served the old files, reporting current. Decided: the tick's ls-refs answer outranks the snapshot, and a cached ref whose tip differs is dropped before the read.
evidence: internal/adapters/target/gitrepo/gitrepo.go:361
action: decided
proposal: UNLISTED — a git ref's snapshot is dropped when the server reports a different tip
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-03T05:10:00Z
attempt: 1
claim: doctor's sync.authority check warns once the target has not answered for three sync intervals, by LastReached. With a 10s git interval that is 30s, and a tick that skips writes nothing, so every skip would have to write state to keep doctor quiet. Decided: a skipped tick refreshes LastReached at most once a minute, and doctor's window is three times the larger of sync.interval and one minute, for every target.
evidence: internal/lifecycle/ops/doctor.go:875
action: decided
proposal: UNLISTED — a git tick that reads nothing records that the target answered at most once a minute; doctor's silence window never drops under three minutes
```

```divergence
decision: 15
grade: ASSUMED
class: spec-gap
at: 2026-12-03T05:10:00Z
attempt: 1
claim: Decision 15 gives a fleet commit the row's published_at as its time. The adapter writes keys and knows nothing of a row, and a state ref's commit has no row at all. Built: the commit's time is the moment of the push, in whole seconds, which for a fleet publish is the row's own moment within the command; author and committer stay morzer with the installation for an address, and nothing else rides in the commit.
evidence: internal/adapters/target/gitrepo/pack.go:307
action: departed
proposal: ASSUMED — a commit's time is the push's, in whole seconds; it carries nothing the files do not
```

```divergence
decision: 4
grade: ASSUMED
class: spec-gap
at: 2026-12-03T05:10:00Z
attempt: 1
claim: Decision 4 has fleet publish call PutObjects on every store. On an object store PutObjects is the same puts in the same order, but fleet publish reports a row that landed apart from a signature that did not, and the facts apart from the row, which one call returning one error cannot. Built: fleet publish calls PutObjects for a git target, where all four files land in one commit or none do, and keeps its separate puts for an object store, whose writes are unchanged.
evidence: internal/lifecycle/ops/fleet_publish.go:195
action: departed
proposal: ASSUMED — PutObjects is called where it makes one change; an object store's fleet publish keeps its per-object report
```

```divergence
decision: 19
grade: ASSUMED
class: spec-gap
at: 2026-12-03T05:10:00Z
attempt: 1
claim: Decision 19 warns when the fleet ref has not moved in two fleet.schedule periods. A ref's movement has no time of its own short of reading its commit, whose time decision 15 makes the push's. Built: doctor reads this machine's row from the repository and warns when its published_at is older than two periods, which measures the same thing through the row the authority reads; the check is network.sync_repository, beside the ls-refs that proves the repository answers.
evidence: internal/lifecycle/ops/doctor.go:1401
action: departed
proposal: ASSUMED — doctor warns when the row on a git target is older than two fleet.schedule periods
```

```divergence
decision: 12
grade: ASSUMED
class: discovery
at: 2026-12-03T05:10:00Z
attempt: 1
claim: Decision 12 refuses a proxy on git+ssh, and that holds. With none configured, go-git's SSH transport dials through golang.org/x/net/proxy, which reads ALL_PROXY from the environment, where the ssh:// target and the tick's own ls-refs dial directly. A machine's units set no ALL_PROXY. Decided: accepted, and the docs say a git+ssh fetch or push honours ALL_PROXY in the manager's environment; no configured proxy is ever bypassed.
evidence: `grep -n 'proxy.Dial(ctx' $(go env GOMODCACHE)/github.com/go-git/go-git/v5@v5.19.4/plumbing/transport/ssh/common.go` prints 192
action: departed
proposal: ASSUMED — git+ssh takes no configured proxy; its fetch and push honour ALL_PROXY in the environment, as go-git dials
```

## Review, 2026-12-03

PR #506's first review round. The plan above names the adapter's package
`internal/adapters/target/git/`; it was built as
`internal/adapters/target/gitrepo/`, so that the package and go-git's own
`git` do not share a name.

```divergence
decision: 6
grade: ASSUMED
class: drift
at: 2026-12-03T08:20:00Z
attempt: 1
claim: §5.4 reads a ref when "the tip moved, or no read concluded since it was recorded". The skip as built compared only the tip and a pending release, so after an outage the tick skipped an unchanged ref with LastFetch still unreachable, and the recovery was never recorded. The spec covered it and it was built otherwise. Fixed: an unchanged ref is read again while the last fetch is unreachable or failed.
evidence: internal/lifecycle/ops/sync.go:257
action: departed
proposal: ASSUMED — an unchanged ref is read again while the last read did not conclude, as §5.4 says
```

**Drift count: 1.**

```divergence
decision: 6
grade: ASSUMED
class: spec-gap
at: 2026-12-03T08:20:00Z
attempt: 1
claim: Decision 6's invariant names RFC 0068's pending release and nothing else, and is silent on four cases review found. A pending release counts only while ReleaseInForce, or an expired one would read every tick. An applied document's expiry under an unchanged ref was never found, so no expired outcome or notice. A ref present when asked and gone when read recorded the tip it no longer had, skipping it if it came back to that commit. A re-pinned authority kept the tip a read under the old key recorded, so a document refused then was not read again until the ref moved. Decided: each is read again or forgotten: mustReadAgain covers the first two, an absent result over a sampled tip records nothing, and sync.authority and sync.target clear RefSeen when they change.
evidence: internal/lifecycle/ops/sync.go:239
action: departed
proposal: ASSUMED — an unchanged ref is read again for a pending release in force and an unrecorded expiry; a vanished ref is not recorded; changing the authority or the target forgets the tip
```

```divergence
decision: 9
grade: ASSUMED
class: discovery
at: 2026-12-03T08:20:00Z
attempt: 1
claim: The ruling on decision 9 falls back to go-git's v0 list where a server speaks no v2. A v0 server answers the same discovery request with its whole advertisement, so the client parses it from that response, keeping its one ref, rather than opening a second connection through go-git. Packet kinds are told apart: only a flush ends an answer, so a delimiter or a response end is a protocol error rather than an absent ref.
evidence: internal/adapters/target/gitrepo/lsrefs.go:236
action: departed
proposal: ASSUMED — the tick parses a v0 advertisement from the same response, and accepts only a flush as an answer's end
```

```divergence
decision: 12
grade: ASSUMED
class: spec-gap
at: 2026-12-03T08:20:00Z
attempt: 2
claim: Correcting attempt 1: its class was discovery, but go-git v5.19.4's SSH dialer read ALL_PROXY in the pinned source before any code existed, and the RFC was silent, so it is spec-gap. And the tick's own ls-refs dialled directly while fetch and push honoured ALL_PROXY, two routes for one target. Built: the tick dials through golang.org/x/net/proxy too, as go-git does, so a git+ssh target takes one route, direct or ALL_PROXY's. No configured proxy is ever bypassed.
evidence: internal/adapters/target/gitrepo/lsrefs.go:132
action: departed
proposal: ASSUMED — git+ssh takes no configured proxy; its tick, fetch and push all honour ALL_PROXY in the environment
```

```divergence
decision: 14
grade: ASSUMED
class: spec-gap
at: 2026-12-03T08:20:00Z
attempt: 1
claim: Decision 14 bounds a fetch's pack, objects and inflated bytes, and review found three more ways to make a reader hold too much. A tree may name one subtree thousands of times at no cost on the wire, so walking it yields millions of paths. A listing keeps each batch's files, so its batches add up with no bound. And a write may push a ref past what a reader fetches, after which nothing reads or rewrites it. Decided: the walk counts entries (8192) and returned bytes; a listing keeps at most 256 MiB, past which refs read as too large; a write whose files pass the inflated bound less a mebibyte is refused before it leaves.
evidence: internal/adapters/target/gitrepo/gitrepo.go:336
action: departed
proposal: ASSUMED — a fetch's tree walk, a listing's total and a write's size are bounded, as a fetch is
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: discovery
at: 2026-12-03T08:20:00Z
attempt: 1
claim: go-git v5.19.4's SSH sessions dial and shake hands before the command's context reaches them, and decode the ref advertisement from the session with no bound. The host key is pinned, so only the authenticated host can send one. Decided: a session's setup runs under the command's context with a two-minute cap, giving up and closing a late session; the SSH advertisement's size is accepted as go-git's, on a host whose key the machine pinned, where HTTPS caps every response body.
evidence: internal/adapters/target/gitrepo/remote.go:413
action: decided
proposal: UNLISTED — a git+ssh session's setup is bounded by the command and two minutes; its advertisement is as large as the pinned host sends
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-03T08:20:00Z
attempt: 1
claim: The RFC says what the transport refuses and is silent on four things review found. A push to a host that does not advertise report-status would be taken for done. HTTP/2 negotiated through a proxy cannot be seen by the transport, whose connection is not a *tls.Conn. A redirect could carry the login off the HTTPS host. And a token written into a git+https:// URL as the login passed U4's password check. Decided: a push requires report-status and a status; the transport speaks HTTP/1.1; a redirect off the repository's HTTPS host is refused; a git+https:// URL with any login is refused, git+ssh:// keeping its git@.
evidence: internal/adapters/target/gitrepo/remote.go:126
action: decided
proposal: UNLISTED — a git push needs report-status; HTTPS is HTTP/1.1 with redirects kept on the host; a git+https:// URL carries no login
```

```divergence
decision: 8
grade: ASSUMED
class: spec-gap
at: 2026-12-03T08:20:00Z
attempt: 1
claim: Decision 8 sends the row to a git sync.target and is silent on who reads it there. fleet ls with no target read only the backup targets, which no longer receive the row, and a URL named on the command that was the sync.target got none of sync.credentials or sync.proxy, while an unreadable installation let a git+https target named without --proxy go direct. Decided: a reader of rows or documents with no target named reads a git sync.target; a named URL that is the sync.target keeps its credential and route; the unreadable-installation guard covers git+https as it covers s3.
evidence: internal/lifecycle/ops/targets.go:891
action: departed
proposal: ASSUMED — every reader of rows and documents finds a git sync.target as fleet publish does, with its credential and route
```

```divergence
decision: 13
grade: ASSUMED
class: spec-gap
at: 2026-12-03T08:50:00Z
attempt: 1
claim: Decision 13 keeps the newest three pairs, and the prune it reuses keeps a lone object above the serial just published, since on an object store it may be another publish in flight. A git ref is replaced whole under a lease, so no publish is ever half there, and the exception only let a stray object outlive every publish. Built: the git path prunes lone objects at any serial.
evidence: internal/lifecycle/ops/state.go:432
action: departed
proposal: ASSUMED — a publish through git prunes every pair past the newest three and every lone object, the ref being written whole
```

## Review, second round, 2026-12-03

```divergence
decision: UNLISTED
grade: UNLISTED
class: discovery
at: 2026-12-03T10:15:00Z
attempt: 2
claim: Correcting attempt 1's evidence, which pointed at the push's status handling once later edits moved the file: the bounded session setup is openSession. The decision stands as attempt 1 states it.
evidence: internal/adapters/target/gitrepo/remote.go:430
action: decided
proposal: UNLISTED — a git+ssh session's setup is bounded by the command and two minutes; its advertisement is as large as the pinned host sends
```

```divergence
decision: 14
grade: ASSUMED
class: spec-gap
at: 2026-12-03T10:15:00Z
attempt: 2
claim: Attempt 1 held a write to the bytes a reader fetches. A reader also refuses a pack past 8192 objects and a walk past 8192 tree entries, and a ref grown past either by ordinary publishes could be neither read nor rewritten. Built: a write is held to all three before it leaves (fitsAReader).
evidence: internal/adapters/target/gitrepo/gitrepo.go:352
action: departed
proposal: ASSUMED — a git write is held to every bound a fetch enforces: bytes, tree entries and objects
```

```divergence
decision: 6
grade: ASSUMED
class: spec-gap
at: 2026-12-03T10:30:00Z
attempt: 2
claim: Attempt 1 read an unchanged ref again until a cycle recorded the expiry. A newer document refused after the expiry is current, never expired, so the ref was read every tick. Built: one cycle after the expiry is enough, whatever it found.
evidence: internal/lifecycle/ops/sync.go:267
action: departed
proposal: ASSUMED — an unchanged ref is read once after the applied document expires
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: discovery
at: 2026-12-03T11:05:00Z
attempt: 3
claim: Attempts 1 and 2 bounded a git+ssh session's setup. go-git then reads the advertisement and the pack through the command's context, closing the session when it ends, and a tick's context has no deadline, so a host that stalled mid-answer could hold the tick where HTTPS's client times out after five minutes. Built: every listing, fetch and push runs under a five-minute deadline of its own, over either transport.
evidence: internal/adapters/target/gitrepo/remote.go:178
action: decided
proposal: UNLISTED — a git+ssh session's setup is bounded by the command and two minutes, and each listing, fetch and push by five; its advertisement is as large as the pinned host sends
```
