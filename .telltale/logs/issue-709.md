# issue-709 · doctor's backup coverage leaves out morzer's own bind mounts

On branch `fix-709-own-bind-mounts` from `main` at `f10a3339`, executing
[#709](https://github.com/morzecrew/morzer/issues/709) directly. The issue is
the spec. `backup.volume-coverage` comes from RFC 0010, whose decision 2 says
bind mounts are reported and never captured (its table carries no grades, so
it is read as `LOCKED`), and RFC 0063 decisions 4 and 9 (`ASSUMED`) say what
the check reports for a release that keeps no data.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

1. `internal/lifecycle/ops/doctor.go`: `ownBindSource(rel)`, true for a source
   that is a file `rel` renders on this platform, or a path under the release
   store or the rendered secrets, compared after `..` and links are resolved;
   `checkVolumeCoverage` leaves those out of its warning and says how many it
   left out.
2. The adapters' `ProjectStorage.Binds` and the backup plan's uncaptured list
   keep every bind mount.
3. A test, `pages/docs/operating/backups.md`, `CHANGELOG.md`.

## The build

```divergence
decision: 2
grade: LOCKED
kind: resolved
at: 2026-12-12T09:40:00Z
attempt: 1
claim: every bind mount is still reported and none captured. The runtimes still list every bind in `ProjectStorage.Binds`, and the backup plan still records each one as uncaptured in its manifest; only `doctor`'s warning leaves out the ones morzer puts back itself
evidence: .telltale/specs/0010-compose-volume-capture/design.md:356 — decision 2; internal/adapters/backup/hookbackup/volumes.go:129 — every bind recorded as uncaptured
action: decided
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T09:40:01Z
attempt: 1
claim: neither RFC says which bind mounts `backup.volume-coverage` warns about, and it warned about every one, so a release that mounts a rendered file warned on every machine and the warning stopped being read. It now leaves out a source that is a file the installed release renders on this platform, or a path under the release store (`<opt>/releases`) or the rendered secrets (`<run>/secrets`), each written again by an apply or a restore, and says how many it left out so the count adds up. Paths are compared after `..` and links are resolved (`resolvedPath`, as `installation remove` does), so a link inside the release store that leads out of it still warns. A bind of morzer's other directories (`/etc/<product>` itself, `<run>/generated`) still warns: the issue named these three, and `/etc/<product>` also holds the operator's own files
evidence: internal/lifecycle/ops/doctor.go:2916 — ownBindSource; internal/lifecycle/ops/doctor.go:2989 — the check leaves those out
action: decided
proposal: ASSUMED — "`backup.volume-coverage` leaves out a bind mount whose source, after `..` and links are resolved, is a file the installed release renders on this platform or a path under the release store or the rendered secrets, and says how many it left out. Every other bind mount still warns; the backup manifest still records every bind as uncaptured."
```
