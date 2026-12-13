# issue-697 · requirements.tools and a secret's services, per runtime

On branch `fix-697-runtime-scope` from `main` at `8160c555`, executing
[#697](https://github.com/morzecrew/morzer/issues/697) directly. The issue is
the spec. A release that runs on several runtimes is RFC 0084's, whose §8 left
"narrowing operations, parameters or secrets per runtime" out of scope until a
release needs it; #697 is that release. RFC 0084's decisions 8, 11 and 16 set
the patterns followed here.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

1. `internal/domain/manifest.go`: `RuntimeDecl.Requirements`, a block holding
   `tools` alone; `RuntimeToolsMinManagerVersion`, required while any runtime
   writes the key; an empty block refused; `Manifest.ToolsFor(runtime)`, the
   release-wide map with the runtime's entries over it. `null_keys.go` floors
   `runtimes.*.requirements`.
2. `internal/lifecycle/preflight/preflight.go`: `Tools` takes the map, not the
   whole `Requirements`.
3. `internal/lifecycle/ops/apply.go` and `doctor.go`: check
   `ToolsFor(inst.RuntimeName())`.
4. `internal/cli/release.go`: a secret's `services` judged across every
   runtime's files at once, as RFC 0080 already judges them across one
   runtime's platforms.
5. `internal/schema/schema.go` and `schemas/`: the block's bounds, regenerated.
6. Docs and `CHANGELOG.md`.

Nothing changes where a secret's services are restarted: `secret set` keeps the
services the installation's runtime defines (`internal/cli/secret.go:705-713`),
and a `config set` those its configuration starts
(`internal/lifecycle/ops/config_apply.go:643-648`). The refusal in `release
verify` is the only place the issue's release is stopped.

## The build

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-11T13:36:00Z
attempt: 1
claim: RFC 0084 §8 left narrowing per runtime to the release that needs it, and #697's does: a release that pins docker and compose for its Compose installations fails preflight on a Mac under launchd, where neither is used. A runtime now declares `runtimes.<name>.requirements.tools`. The release-wide map still applies to every runtime; a runtime's entries add to it, and one of the same name replaces the release-wide constraint for that runtime alone. `apply` and `doctor` check the merged map for the installation's runtime, through `Manifest.ToolsFor(runtime)`, which takes the runtime as decision 8's accessors do. Inferring which tools a runtime uses was declined: a release may name any tool, and only the vendor knows which runtime needs it
evidence: .telltale/specs/0084-one-release-for-several-platforms-runtimes-narrowed-to-platforms-and-data-per-runtime/design.md:431-433 — out of scope until a release needs it; internal/lifecycle/ops/apply.go:316 — the release-wide map checked on every runtime; internal/lifecycle/ops/doctor.go:307 — likewise
action: decided
proposal: ASSUMED — "A runtime declares `runtimes.<name>.requirements.tools`. It adds to the release-wide `requirements.tools`, and an entry of the same name replaces the release-wide constraint for that runtime; `apply` and `doctor` check `Manifest.ToolsFor(runtime)` for the installation's runtime."
```

```divergence
decision: 11
grade: ASSUMED
class: spec-gap
at: 2026-12-11T13:36:01Z
attempt: 1
claim: decision 11 gives each phase's key a floor that `Validate` requires while the key is present. The new key gets its own, `RuntimeToolsMinManagerVersion`, 0.26.0, the minor that ships it, since a 0.25 manager decodes `runtimes.<name>` strictly and refuses `requirements` there. The key is floored when written as null too, as `runs_on` and `backup` are (#673). An empty block, or one whose `tools` names nothing, is refused, as decision 16 refuses `backup: {}`: it says nothing
evidence: internal/domain/manifest.go:957-966 — the two floors decision 11 named; internal/domain/null_keys.go:20-21 — the keys floored when null
action: departed
proposal: ASSUMED — "`runtimes.<name>.requirements` needs `RuntimeToolsMinManagerVersion`, the minor that ships it, and names at least one tool."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-11T13:36:02Z
attempt: 1
claim: `release verify` required a secret's services to exist in every runtime's files, so #697's release needed a placeholder launchd service that only exits. RFC 0080 already looks for a secret's service in all of one runtime's platforms at once, since one only some platforms define is left out elsewhere. Runtimes now get the same rule: a service any runtime's files define passes, a name no runtime defines is still refused, once and naming no runtime, and the check is skipped while any runtime's files include ones verify could not follow. Each runtime already restarts only the services it defines, so verify was the only place this release was stopped
evidence: internal/cli/release.go:867-882 — judged once, after every runtime, where it was judged in each; test/clitest/platform_files_test.go:62-77 — the rule across one runtime's platforms; internal/cli/secret.go:705-713 — the restart keeps the runtime's services
action: decided
proposal: ASSUMED — "A secret's `services` must name services some declared runtime defines. Each runtime restarts only those it defines, and a secret naming none of a runtime's services restarts nothing there."
```

**Drift count: 0.**
