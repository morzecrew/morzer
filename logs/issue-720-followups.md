# issue-720 follow-ups · archived ids in completion, compressed removed journals, inputs, and an archive cap

On branch `feat-archive-followups` from `main` at `63935198`, executing the four
follow-ups #742 left for #720, which the author asked for (2026-12-12): shell
completion of archived operation ids, compressing the journal `installation
remove` keeps, compressing or pruning `manager/inputs/<operation-id>/` with the
operation's record, and `retention.operations_archive`. #720's own text is the
spec, as it was for #742. RFC 0082 decision 2 (`LOCKED`) reads the journal as
the proof that a flat-layout statement on a target is this installation's;
RFC 0034 decision 8 names the removed journal; RFC 0041 decision 6 says what
becomes of a task's inputs; RFC 0057 decision 5 (`LOCKED`) keeps policy out of
desired state.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text. The
rows proposed below are put forward for the author to accept or refuse;
execution does not write them into a decision table itself.

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan

- `internal/ports/state.go`, `internal/infra/state/state.go`: `Filter.IDPrefix`
  keeps the operations whose id starts with it. With `Archived`, the archive is
  read only for the months an id with that prefix can have been minted in, and
  not at all for a prefix that pins more than two: a key press is no reason to
  read a year of facts runs (#742's completion comment).
- `internal/cli/complete_values.go`, `internal/cli/history.go`: `history`'s
  argument completes from the journal and, once the typed prefix pins the
  month, from that month's archive.
- `internal/lifecycle/ops/remove.go`, `internal/domain/paths.go`: the journal a
  removal renames is then compressed whole, as one entry, to
  `operations-removed-<operation-id>.jsonl.zst`, and the plain file removed
  once the entry is flushed. One that cannot be compressed stays plain, with a
  warning. `installation remove` keeps both forms of earlier removals.
- `internal/domain/installation.go`, `internal/lifecycle/ops/settings.go`,
  `internal/lifecycle/ops/doctor.go`, `internal/infra/state/state.go`,
  `schemas/selfhost-v1alpha1-installation.json`:
  `policy.retain_operations_archive`, `retention.operations_archive=<months>`,
  in schema 31 with #718's and #719's fields, as one release's fields share
  its bump. Not in desired state (RFC 0057 decision 5).
- `internal/lifecycle/ops/journal_trim.go`: after the trim, under the same
  deployment lock, the archive's segments of months before the cap are
  removed.
- `manager/inputs/`: no change; see below.
- Docs: parameters, changing-configuration, history and remove references, the
  upgrade notes.

Decisions the spec does not settle, none load-bearing past this change:
1. How far completion reads into the archive (decided below).
2. The removed journal's compressed form (decided below).
3. What the cap counts: months back from the current one (decided below).

## The inputs

```divergence
decision: RFC 0041 D-6
grade: ASSUMED
kind: resolved
at: 2026-12-12T20:27:38Z
attempt: 1
claim: #720 lists `manager/inputs/<operation-id>/` as cold state to compress or prune with the operation's record, but RFC 0041 decision 6 already removes an operation's inputs when it ends, and the next `task run` sweeps what a killed run left, which `doctor` names; nothing there outlives its operation to be archived, and archiving it would keep what decision 6 deletes, gigabytes of an operator's files among it
evidence: internal/lifecycle/ops/task.go:243-249 — the copies removed however the task ended; internal/lifecycle/ops/task_inputs.go:284-303 — sweepInputs, run by every task
action: decided
```

**Deliberately not applied:** sweeping a killed run's inputs at the end of
every operation rather than the next `task run`. The deployment lock is the
only thing that keeps a sweep off a live task's files, a dry run takes it too,
and a container of a killed manager may still be reading them; the gain is
disk a doctor warning already names.

## Completion of archived operation ids

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T20:30:19Z
attempt: 1
claim: #720 asks whether completion should reach archived ids without saying how far it may read; a year of archive takes 506 ms to read whole against 9.4 ms for the journal alone, so completion reads the archive only once the typed prefix pins the month an id was minted in, which "op_" and four of its characters always do (they leave about twelve days open), and then only those months' segments: 32 ms at p50 and 50 ms at most for the 3,579 runs such a prefix names in a simulated year of facts runs every five minutes
evidence: internal/infra/state/state.go:817-844 — mintedMonths and maxPrefixMonths; internal/cli/complete_values.go:211-227 — completeOperations; test/clitest/history_test.go:85 — TestHistoryCompletesAnArchivedOperationByItsPrefix, red with the archive unread
action: decided
proposal: ASSUMED — "`history`'s argument completes from the journal, and from the archive's segments of the months an id with the typed prefix can have been minted in once there are at most two, which \"op_\" and four characters of the id always pin. A shorter prefix completes from the journal alone."
```

## The journal a removal keeps

```divergence
decision: RFC 0034 D-8
grade: ASSUMED
kind: departed
class: spec-gap
at: 2026-12-12T20:32:47Z
attempt: 1
claim: decision 8 renames the journal to `operations-removed-<operation-id>.jsonl` and stops there; #720 asks for it compressed on rename, so after the rename it is written whole, every line as it was, as one entry of the archive's format to `operations-removed-<operation-id>.jsonl.zst`, which `zstd -dc` reads back, and the plain file removed once that is flushed; one that cannot be compressed, or holds no line, stays plain with a warning; a bounded journal of 1.79 MB (4,856 lines, synthetic) is 40 KB; decision 8's reason, that a later `init` inherits nothing, holds
evidence: internal/lifecycle/ops/remove.go:933-975 — finishRemoval and compressJournal; internal/lifecycle/ops/remove_journal_internal_test.go:17 — TestARemovedJournalIsCompressedWhole
action: departed
proposal: ASSUMED — "Refines RFC 0034 decision 8: the renamed journal is then compressed whole, one entry of the journal archive's format, to `operations-removed-<operation-id>.jsonl.zst`, and the plain file removed once that is flushed. One that cannot be compressed stays plain, with a warning. A removal keeps earlier removals' journals in either form."
```

Whole and in the removal's file, not by month into the archive's segments
beside it: no reader reads a removed installation's history but a person with
`zstd -dc`, and a journal's lines are its records as the engine wrote them,
several to an operation, which segments read one to an operation would not
give back as they were.

## The archive's cap

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T20:36:07Z
attempt: 1
claim: #720 asks for `retention.operations_archive` in months, unset keeping everything, and does not say what a month counts from; segments are named by the month an id was minted in, so the cap counts the same way: a segment whose month is more than N before the current UTC month is removed as an operation lets the deployment lock go, after the trim, so N whole months stay beside the current one; at least 1 when set, as every retention count; `policy.retain_operations_archive` joins #718's and #719's fields in schema 31, which no release has shipped, so the version does not move
evidence: internal/lifecycle/ops/journal_trim.go:38-62 — the prune after the trim and pruneArchive; internal/lifecycle/ops/settings.go:517-530 — the setting; test/suite/journal_trim_test.go:128 — TestTheArchiveKeepsTheMonthsRetentionAllows, red with the prune off
action: decided
proposal: ASSUMED — "`retention.operations_archive=<months>`, at least 1, removes the journal archive's segments of months more than that many before the current UTC month, by the month each id was minted in, as an operation lets the deployment lock go. Unset keeps the whole archive. Not a desired-state setting."
```

```divergence
decision: RFC 0057 D-5
grade: LOCKED
kind: resolved
at: 2026-12-12T20:36:07Z
attempt: 1
claim: close-out: `retention.operations_archive` is a policy setting, which decision 5 forbids a desired-state document to manage; it is settable by `config set` on the installation only, as `retention.operations` is, and is not added to the manageable names
evidence: internal/domain/sync.go:650 — ManageableSettings, unchanged; internal/lifecycle/ops/settings.go:517 — the setting, under policy
action: decided
```

```divergence
decision: RFC 0082 D-2
grade: LOCKED
kind: resolved
at: 2026-12-12T20:36:07Z
attempt: 1
claim: close-out: decision 2 counts a flat key as this installation's when its name is an operation id its journal holds, which #742 read as the journal and its archive; a cap that removes the archive's oldest months only narrows that set, so a flat statement of a pruned operation is no longer counted or removed, never one more
evidence: internal/lifecycle/ops/attest_push.go:701-711 — journalOperations, unchanged, reads what the archive still holds
action: decided
```

## Review round 1 (#746)

Three fixes, none of which changes a decision above; the evidence there points
at the code as first written.

- The removed journal is compressed under the lock every append takes, held
  from the read until the plain file is removed, so an `exec` that opened the
  journal before the rename is not lost with the plain file:
  `internal/lifecycle/ops/remove.go:947-956`, red first in
  `internal/lifecycle/ops/remove_journal_internal_test.go:61`.
- The cap counts each segment's age in months instead of taking the count from
  the current month, which a count past any calendar wrapped:
  `internal/lifecycle/ops/journal_trim.go:45-50`, red first in
  `internal/lifecycle/ops/journal_trim_internal_test.go:19`.
- Completion falls back to the journal alone when a month cannot be read:
  `internal/cli/complete_values.go:217-222`.
