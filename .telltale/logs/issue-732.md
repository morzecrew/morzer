# issue-732 · a restore without the volume helper refuses before it stops the product

On branch `fix-release-prune-fetch-staging-restore-helper` from `main` at
`81d15e47`, executing [#732](https://github.com/morzecrew/morzer/issues/732)
directly. The issue is the spec. The helper image is RFC 0010's (decision 7).
Its decision table carries no grades, so decision 7 is treated as `LOCKED`
here, as .telltale/logs/issue-712.md did.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

1. Both adapters export `RequireHelper`, the check every volume operation
   already makes; Compose's was unexported.
2. `internal/lifecycle/ops/backup.go`: `stepCheckStagingSpace` asks it after
   the pull, when the restore writes a volume.
3. `test/fakes/fakes.go`: the fake answers as the adapters do.
4. `pages/docs/operating/backups.md`.

## The build

```divergence
decision: 7
grade: LOCKED
kind: resolved
at: 2026-12-12T14:30:00Z
attempt: 1
claim: decision 7 holds as written: the helper stays pinned, checked locally before use, and refused with the pull command when absent. The restore now asks that same check, RequireHelper, in its check-space step, before the product stops, rather than first at restore-volumes after it did
evidence: internal/adapters/runtime/compose/volumes.go:838 — LocalHelperImage, which RequireHelper asks; internal/lifecycle/ops/backup.go:1229 — the restore asks it
action: decided
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:32:00Z
attempt: 1
claim: the issue proposes that a helper still missing after the pull refuses the restore before anything stops, and keeps the cases that skip the pull. A skipped pull is not a skipped check: an override that is not pinned by digest is refused by the same RequireHelper, as the volume step would refuse it, and so is an image store that cannot answer. All refuse here, before the stop, with the adapter's hint; a restore that writes no volume asks nothing. Both adapters already had LocalHelperImage, so the issue's new answer was only exporting RequireHelper, which carries each adapter's own pull hint
evidence: internal/adapters/runtime/compose/volumes.go:847 — an unpinned override refused; internal/adapters/runtime/quadlet/volumes.go:210 — Quadlet's RequireHelper; `go test ./test/suite -run TestARestoreThatCannotPullTheHelperRefusesBeforeStopping` — failed on main: the product went Down and the record needed manual intervention
action: decided
proposal: ASSUMED — "A restore that writes volumes asks, after its pull and before it stops anything, whether the helper image is on the machine as the volume operations ask, and refuses with the adapter's pull hint when it is not, or when its override is not pinned by digest."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T03:35:00Z
attempt: 2
claim: the entry above asked only in the check-space step, and a resume does not run that step again once it finished. A helper removed between an interrupted restore and its resume went unasked until restore-volumes, past the point of no return. A resume now asks again, under the lock, whenever its record has not begun restore-volumes, whether or not the services already stopped: refused there, the record stays resumable and the pull is the fix. The refusal's hint no longer says it refuses before anything stops, which a resume after the stop cannot say
evidence: internal/lifecycle/ops/backup.go:843 — the resume asks; `go test ./test/suite -run TestAResumedRestoreAsksForTheHelperAgainBeforeStopping` — failed before it: the resume went Down and the record needed manual intervention
action: decided
proposal: ASSUMED — "A restore that writes volumes asks, after its pull and before it stops anything, whether the helper image is on the machine as the volume operations ask, and a resume of one that has not begun writing volumes asks again before it runs a step; either refuses with the adapter's pull hint when it is not, or when its override is not pinned by digest."
```
