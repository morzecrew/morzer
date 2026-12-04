# backup-target-set · change a backup target's proxies in place

On branch `target-proxy-set` from `main` at `10eb85c5`. A backup target's
`--proxy` and `--proxy-credentials` could only be set at `backup target add`,
and the only way to change them was `remove` then `add`, which left no target
when the new route failed `add`'s check and took the fleet timer away when the
target was the last one. The design was approved by the author with the task:
one command that changes the proxies of an existing target, reaches it through
the new route first, and replaces the old route in one save. RFC 0066 governs
the proxies (decision 1 has them set by `backup target add --proxy`); no row
says how they change afterwards.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-12-03

1. `internal/lifecycle/ops/targets.go`: `TargetSet`, sharing `add`'s
   resolution (`resolveTarget`, so the same scheme, proxy URL and login
   checks), its probe (`probeTarget`, now told what a refusal left unchanged
   and defaulting its own bound), and the lookup by canonical URL
   (`targetIndex`, which `alreadyATarget` became) and `remove`'s refusal
   (`notATarget`).
2. `internal/cli/backup_target.go`: `backup target set <url>` with
   `bindProxies` and `--no-proxy`; a line in `add`'s Long text.
3. Tests in `test/suite/backup_proxy_test.go`, where the target and proxy
   tests and fakes are, and `test/clitest/proxy_test.go` against proxylab.
4. Docs: `reference/commands.md`, `reference/backup-targets.md`, the
   regenerated command index, and a changelog line.

### Decisions this plan needs

1. The verb. `set`: `config set` and `secret set` record a value from flags or
   stdin, `edit` opens `$EDITOR` (`config edit`, `secret edit`), and notify
   targets and release sources have only `add`, `remove` and `list`.
2. Clearing the route. `--no-proxy`, refused beside `--proxy` and
   `--proxy-credentials`.
3. The logins. Replaced with the proxies, since they pair by position (RFC
   0066 decision 16): one not named again is dropped.
4. A command naming nothing to change. Refused.
5. Units. Not reconciled: the unit set reads whether there is a target
   (`FleetTimerExists`), never how one is reached, and `set` never adds or
   removes one.
6. Only the route. `--credentials` and `--prefix-only` keep `remove` then
   `add`; nothing asked for them.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T22:29:30Z
attempt: 1
claim: RFC 0066 decision 1 sets a target's proxies at backup target add and no row says how they change, so the only route was remove then add, which drops the target when the new route fails and removes the fleet timer with the last target
evidence: internal/lifecycle/ops/targets.go:671
action: decided
proposal: ASSUMED — `backup target set <url>` replaces a target's proxies and their logins with `--proxy` and `--proxy-credentials`, resolved and checked as `add` does, or clears both with `--no-proxy`, refused beside them; a command naming neither is refused; the target is read through the new route under the deployment lock, from an installation read inside it, and recorded in the same save only when it answers; every other field is kept; the units are not reconciled, since the target set keeps its members
```

RFC 0057 decision 5 keeps targets out of what a desired-state document may
change. This command touches the target configuration, and documents still
cannot reach it.

```divergence
decision: RFC 0057 decision 5
grade: LOCKED
kind: resolved
at: 2026-12-03T22:29:30Z
attempt: 1
claim: touched the backup target configuration; a document still manages only installation.domains and installation.profile, so it cannot set a target or its proxies, and this command does not touch sync.proxy
evidence: internal/domain/sync.go:628
action: decided
```

**Drift count: 0.**
