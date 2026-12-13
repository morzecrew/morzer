# issue-725 · a killed update leaves manager/staging/fetch-* behind

On branch `fix-release-prune-fetch-staging-restore-helper` from `main` at
`81d15e47`, executing [#725](https://github.com/morzecrew/morzer/issues/725)
directly. The issue is the spec. No RFC row governs the fetch's staging
directory.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

1. `internal/lifecycle/ops/update.go`: `materialiseSource` removes stale
   `fetch-*` before creating its own.
2. `internal/lifecycle/ops/doctor.go`: `storage.fetch-staging` names what is
   left, with its size.
3. Test in `test/suite/update_test.go`.

## The build

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:20:00Z
attempt: 1
claim: the issue proposes removing every fetch-* under the deployment lock, or only those older than a day if another holder could be mid-fetch. One can: `Update` resolves the target, fetch included, before it takes the lock, and a dry run fetches and takes no lock at all, so under the lock a second update's fetch in progress is not this one's debris. So the sweep removes only fetch-* older than a day (fetchStagingMaxAge), at the start of materialiseSource, where every fetch starts, without taking the lock; doctor names the same ones as a warning, since one under a day old may be a fetch doctor cannot see is running
evidence: internal/lifecycle/ops/update.go:147 — the fetch, before the lock at :270; internal/lifecycle/ops/ops.go:891 — a dry run takes no lock; internal/lifecycle/ops/update.go:410 — the sweep; internal/lifecycle/ops/doctor.go:1615 — the check; `go test ./test/suite -run TestAFetchLeftByAKilledUpdateIsRemovedByTheNext` — failed on main
action: decided
proposal: ASSUMED — "A fetch removes the `manager/staging/fetch-*` directories older than a day before it creates its own, without the deployment lock, which a fetch runs ahead of; `doctor` warns of the same ones with their size. A younger one may be another command's fetch."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T03:35:00Z
attempt: 2
claim: the entry above was wrong about what a day old means. A directory's own time moves when an entry is added to it, not when a file in it grows, so a download that began over a day ago and is still writing looked a day old and would have been removed under its fetch. The age is now the newest time of anything under the directory, and what cannot be read counts as changed, so it is kept
evidence: internal/lifecycle/ops/update.go:452 — touchedSince; `go test ./test/suite -run TestAFetchLeftByAKilledUpdateIsRemovedByTheNext` — failed before it on a fetch-downloading directory a day old with a file a minute old
action: decided
proposal: ASSUMED — "A fetch removes the `manager/staging/fetch-*` directories nothing under which changed for a day before it creates its own, without the deployment lock, which a fetch runs ahead of; `doctor` warns of the same ones with their size. One that changed within the day may be another command's fetch."
```
