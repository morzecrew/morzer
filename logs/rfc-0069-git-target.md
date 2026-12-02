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
