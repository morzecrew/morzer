# issue-719 · keep the operation journal bounded

On branch `feat-bounded-operation-journal` from `main` at `81d15e47`, executing
[#719](https://github.com/morzecrew/morzer/issues/719) directly. The author
accepted the issue as the spec (2026-12-12). No RFC governs the journal's
shape; RFC 0082 decisions 2 and 3 read it as the proof that a flat-layout
statement on a target is this installation's.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

- `internal/infra/state/journal_trim.go`, new: `Store.TrimJournal`, the trigger,
  compaction, the bound, and the shared lock on the journal file.
- `internal/infra/state/state.go`: `AppendOperation` takes the journal's lock
  and reopens a file a trim replaced; the reader's cache also keeps where each
  operation's first record is, which the compaction places it by.
- `internal/lifecycle/ops/ops.go`: `withLock` trims after the operation, as a
  best effort.
- `internal/domain/installation.go`, `internal/lifecycle/ops/settings.go`,
  `doctor.go`: `policy.retain_operations` as `retention.operations`, carried by
  the unreleased schema 31.
- Docs and comments the issue names, `objects-on-a-target.md`, the settings
  reference, the CHANGELOG. The issue's `attest_push.go:651` is `:684` now.

Decisions the issue does not settle are the entries below.

## The build

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T02:42:13Z
attempt: 1
claim: the issue writes one final record per operation in LastRun order and asks that the default and LastRun reads stay identical. They cannot both hold that way. A start time has one-second precision, and the default read breaks a tie by where an operation first reached the journal, so one record in last-run order reorders a tie whenever an operation resumed past another. The trim keeps each kept operation's latest record at the line its first record was on and at the line its latest was on, in file order, and writes it once when no other kept operation's line falls between the two. With the deployment lock that is one line for nearly every operation; only interleaved ones, a resume or an `exec` inside another's span, take two
evidence: internal/domain/installation.go:1655 — `NewTime` truncates to the second; internal/infra/state/state.go:714-719 — the default read reverses first-appearance order and sorts stably by start
action: decided
proposal: ASSUMED — "The compacted journal holds each kept operation's latest record at the position of its first record and of its latest, written once when they are adjacent, so the default and last-run reads give the same operations in the same order before and after a trim."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T02:42:13Z
attempt: 1
claim: the issue keeps "the last line that still has steps" for an operation whose final record was truncated, without saying where. It goes at the operation's first position, and the truncated final record at its latest, so the record a reader is given stays the truncated one and the step details stay in the file. Records are copied as the bytes they were written, never re-encoded, so a field a newer manager wrote survives a trim by this one
evidence: internal/infra/state/state.go:622-632 — a record over the line limit loses its steps; internal/infra/state/state.go:808-814 — the reader gives the latest record that decodes
action: decided
proposal: ASSUMED — "A truncated operation keeps its last record with steps at its first position and its truncated final record at its latest. A trim copies records byte for byte."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T02:42:13Z
attempt: 1
claim: the issue rewrites the file atomically but does not say what proves the rewrite right. The journal is what `--resume` reads after a crash, so the trim writes the candidate to a temporary file, reads it back with the reader's own code, and renames it into place only when the kept operations read identically in both orders. Otherwise it warns and leaves the journal alone. The candidate keeps the old file's mode. A temporary file a crash left behind is removed by the next trim, under the journal's lock; readers never open it
evidence: internal/infra/atomicfs/atomicfs.go:33-84 — the same temp, fsync, rename and directory sync, written out here so the candidate can be read before the rename
action: decided
proposal: ASSUMED — "A trim renames its candidate into place only after reading it back as the reader does and finding the kept operations unchanged in both orders; a temporary file a crash left is removed by the next trim."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T02:42:13Z
attempt: 1
claim: the issue does not say which facts runs are the newest N, what finished means, or when a trim is skipped. Newest is by the line each run was last written; finished is a terminal status that needs no attention. The trim runs after every operation that took the deployment lock, a failed one included, and not after a dry run. It is skipped when the installation cannot be read, as after `remove`. `retention.operations` unset keeps 1000, and like `retention.attestations` it has no manifest field and no desired-state key
evidence: internal/lifecycle/ops/ops.go:890-931 — withLock; internal/lifecycle/ops/settings.go:453-467 — retention.attestations, the installation's only
action: decided
proposal: ASSUMED — "`retention.operations` counts finished facts runs, newest by their last record; unset keeps 1000. The trim runs after every operation under the deployment lock, failed ones included, never after a dry run, and not when the installation cannot be read."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T02:42:13Z
attempt: 1
claim: the issue names one flock shared by `AppendOperation` and the trim but not what is locked. It is the journal file itself, with no lock file beside it: the trim locks a read-only descriptor; an appender that waited and finds the path is now another file closes and opens it again, creating it as an append always has, so an append after `remove` moved the journal aside still starts a new one
evidence: internal/infra/state/state.go:644 — the append opens with O_CREATE; internal/lifecycle/ops/remove.go:883 — remove renames the journal aside
action: decided
proposal: ASSUMED — "Appends and the trim lock the journal file itself; an append that waited on a file a trim replaced opens the new one."
```

```divergence
decision: 0082 D-2
grade: LOCKED
kind: resolved
at: 2026-12-12T02:42:13Z
attempt: 1
claim: decision 2 counts and removes a flat key only when the journal or the local directory names it. A trim leaves the rule as it is and shrinks what the journal names. A flat statement of a facts run the trim dropped is claimed while the local directory still holds it, and otherwise is left on the target, never removed by mistake. Under decision 7, a key in the prefix layout that the machine no longer holds and the journal no longer names sorts oldest, which a dropped facts run already is among the runs kept
evidence: .telltale/specs/0082-pruning-the-attestations-a-machine-pushes-to-its-backup-targets/design.md:858 — decision 2; internal/lifecycle/ops/attest_push.go:684 — the journal's names
action: decided
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T03:28:11Z
attempt: 1
claim: `clear-intervention` journals its resolution as a new record of the same operation and keeps the old one, its comment says, so the fact that intervention was needed is not lost. Compaction keeps only that operation's latest record, as the issue says of every operation. The fact survives in it: the resolution is `failed` with `intervention_cleared_at`, and no reader ever saw the earlier record, since every read takes the latest. Only the raw file loses the line, and whether that line said `requires-manual-intervention` or `running`
evidence: internal/lifecycle/ops/status.go:519 — the resolution keeps the record and adds `intervention_cleared_at`; internal/infra/state/state.go — every read collapses to the latest record
action: decided
proposal: ASSUMED — "A cleared intervention is known by `intervention_cleared_at` on the operation's record; a trim drops the record the flag replaced."
```
