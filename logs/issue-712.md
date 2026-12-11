# issue-712 · a backup pulls a missing volume helper before it captures

On branch `fix-712-backup-pulls-helper` from `main` at `f10a3339`, executing
[#712](https://github.com/morzecrew/morzer/issues/712) directly. The issue is
the spec. The helper image is RFC 0010's (decision 7). Its decision table
carries no grades, so decision 7 is treated as `LOCKED` here.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

1. `internal/lifecycle/ops/backup.go`: `stepCreateBackup` calls
   `pullVolumeHelper` before `Backup.Create` when the backup captures volumes,
   as the pre-update backup in `update.go` already does.
2. `internal/lifecycle/ops/apply.go`: `pullVolumeHelper` bounds its pull by
   `helperPullTimeout`, and its comment no longer says nothing else pulls the
   helper.
3. `pages/docs/operating/backups.md`: "A backup never pulls it" no longer holds.
4. Tests in `test/suite/runtime_config_test.go`.

## The build

```divergence
decision: 7
grade: LOCKED
kind: resolved
at: 2026-12-11T21:50:00Z
attempt: 1
claim: decision 7 holds as written: the helper stays pinned, the capture still checks it locally before use and refuses with the pull command when it is absent (RequireHelper, unchanged), and doctor still reports it. What changes is before the capture: the backup operation fetches a missing, pinned helper first, by the path apply and the pre-update backup already use
evidence: internal/adapters/runtime/compose/volumes.go:810 — RequireHelper, the local check before use; internal/lifecycle/ops/backup.go:554 — the pull before the capture
action: decided
```

```divergence
decision: 7
grade: UNLISTED
class: spec-gap
at: 2026-12-11T21:52:00Z
attempt: 1
claim: no row says whether a backup may fetch the helper. #152 chose not to, in a code comment on `pullVolumeHelper` ("a capture refuses rather than pulls on purpose"), and the backups guide said "A backup never pulls it". The comment's reason is a `docker run` pulling mid-capture and failing with a registry error; a pull before the capture, bounded at two minutes and leaving the capture's refusal in place when it fails, does not reintroduce that. The pre-update backup already pulls this way (`update.go`). A scheduled backup on a machine where `docker image prune -a` removed the unused helper failed every night until something ran apply. A backup scoped away from volumes pulls nothing; an unpinned override and a helper local by its ID alone are skipped as apply skips them
evidence: internal/lifecycle/ops/backup.go:554 — stepCreateBackup pulls first, when the project declares a volume; internal/lifecycle/ops/apply.go:983 — helperPullTimeout
action: decided
proposal: ASSUMED — "A backup that captures volumes pulls a missing, pinned helper image before it captures, as `apply` and the pre-update backup do, giving up after two minutes. A pull that fails leaves the capture to refuse with the command that fixes it; the capture itself never pulls."
```
