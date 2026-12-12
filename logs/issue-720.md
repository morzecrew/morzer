# issue-720 · archive trimmed journal records, and bound the facts runs' statements

On branch `feat-journal-archive-facts-statements` from `main` at `eb22a017`,
executing [#720](https://github.com/morzecrew/morzer/issues/720) and section 2
of [#721](https://github.com/morzecrew/morzer/issues/721) directly. The author
accepted both as the spec (2026-12-12). No RFC governs the journal's shape; RFC
0082 rows 47 to 52 record #719's trim, which this extends, and RFC 0082 decision
2 reads the journal as the proof that a flat-layout statement on a target is
this installation's. RFC 0049 governs the local prune and RFC 0082 the remote
one, which the facts statements' bound sits beside.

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

- `internal/infra/archive`, new: the cold-storage helper #720 asks for. It
  appends one entry to a segment and fsyncs it, streams a segment's lines back
  across entries, names a segment by month and finds a base's segments, and
  says which file names are segments.
- `internal/infra/state/journal_trim.go`: a trim writes the latest record of
  each operation it drops to the segment of the month its id was minted in,
  before it renames the hot file (RFC 0082 row 49 keeps the rename last). A
  segment that cannot be written leaves the journal as it was.
- `internal/infra/state/state.go`, `internal/ports/state.go`:
  `Filter.Archived` adds the archived operations to what `Operations` reads,
  deduplicated by id, the hot file winning. One id is looked for in the hot
  file, then in its month's segment only.
- `internal/lifecycle/ops/history.go`, `internal/cli/history.go`,
  `internal/ui/views/history.go`, `internal/cli/complete_values.go`:
  `history --limit 0` and `history <id>` read the archive; completion and the
  support bundle keep to the hot file.
- `internal/lifecycle/ops/attest_push.go`: `journalOperations` reads the
  archive too, so a flat statement of an archived operation is still this
  installation's (RFC 0082 decision 2, `LOCKED`).
- `internal/lifecycle/ops/remove.go`: forget-installation keeps the segments
  as it keeps the journal, and `finishRemoval` renames them beside it.
- `internal/lifecycle/ops/attest_facts.go`, new, and `attest.go`: the ring of
  facts-run statements in `manager/facts-statements.json`; the statements
  that leave it are removed here and then on every target by their known keys,
  under the `attestations` lock (RFC 0082 row 43), through the remote prune's
  own request loop (RFC 0082 decisions 10 and 12).
- `internal/domain/paths.go`: the ring's and the segments' paths.
- Docs: the step engine, the commands reference, upgrading the manager,
  objects on a target, the parameters reference; the CHANGELOG.

Decisions the issues do not settle are the entries below, written before the
code that acts on them.

## The build

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:18:39Z
attempt: 1
claim: #720 appends zstd frames to a segment and never rewrites it, but says nothing of a frame an interrupted append left torn. A zstd reader stops at the first frame it cannot decode, so every frame appended after a torn one would be unreadable, losslessly written and lost. Each entry is a skippable frame holding the length of the zstd frame after it, then that frame: `zstd -d` still reads the file, a reader walks the entries by their lengths and decodes each on its own, and an append first cuts the segment back to the end of its last whole entry
evidence: internal/infra/state/state.go:663 — every journal append is fsynced, so a power cut mid-write is the case the journal is already built for
action: decided
proposal: ASSUMED — "A segment is a run of entries, each a zstd skippable frame holding the length of the zstd frame that follows it. An append cuts a segment back to its last whole entry before it writes, and a reader decodes each entry on its own, so a torn or damaged entry costs only its own records."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:18:39Z
attempt: 1
claim: #720 names segments by month and dates an operation by its ULID, without saying which month a record goes to. It goes to the month its id was minted in, read from the ULID, so `history <id>` opens one segment, and an id that is not a ULID, which this manager never writes, is looked for in every segment. A trim that drops operations of several months writes one entry to each month's segment
evidence: internal/domain/fleet.go:935 — ids this manager writes are "op_" and a ULID
action: decided
proposal: ASSUMED — "An archived record goes to the segment of the month, in UTC, its operation's id was minted in."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:18:39Z
attempt: 1
claim: `history --limit 0` reads the archive whole, which grows by about a hundred thousand facts runs a year at one every five minutes; held as records with their steps, that is hundreds of megabytes. The listing shows no steps, and `journalOperations` reads only ids, starts and outcomes, so a full listing gives archived records without their steps. `history <id>` gives one whole, and completion and the support bundle read the hot file only, since a TAB press should not decode a year of archive and a bundle is for what happened lately
evidence: internal/ui/views/history.go:92 — steps are shown only for one operation; internal/cli/complete_values.go:212 — completion lists every operation; internal/lifecycle/ops/support.go:1056 — the bundle's journal
action: decided
proposal: ASSUMED — "A listing of every operation gives the archived ones without their steps; `history <id>` gives an archived operation whole. Completion and the support bundle read only the hot journal."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:18:39Z
attempt: 1
claim: #720 says `installation remove` would delete the segments and renames only the journal, without saying what it should do. It keeps them wherever it keeps the journal and renames each beside the journal it renames, `operations-removed-<op>-<YYYY-MM>.jsonl.zst`, so an installation made later on the machine never reads the removed one's archive as its own. `--purge` removes them with the journals
evidence: internal/lifecycle/ops/remove.go:872 — what forget-installation keeps; internal/lifecycle/ops/remove.go:918 — the journal's rename
action: decided
proposal: ASSUMED — "`installation remove` keeps the journal's segments with it and renames them beside it; `--purge` removes them."
```

```divergence
decision: 2
grade: LOCKED
kind: resolved
at: 2026-12-12T14:18:39Z
attempt: 1
claim: RFC 0082 decision 2 claims a flat key whose name is an operation id in the journal. The archive is the journal's records that a trim moved out of the hot file, losslessly, so `journalOperations` reads both, and a flat statement of a facts run #719 drops is claimed as it was before #719. Nothing outside the journal's own records is read as a claim
evidence: rfcs/0082-pruning-the-attestations-a-machine-pushes-to-its-backup-targets.md:863 — decision 2; internal/lifecycle/ops/attest_push.go:700 — journalOperations
action: decided
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:18:39Z
attempt: 1
claim: #721 records each facts run's statement in a derived ring as it is filed, but a machine upgraded to this already holds every facts run's statement since it started, and a ring that starts empty bounds only the new ones. A missing ring is derived again from the journal, hot and archived: the statements on this machine of the finished facts runs it names, in the order they were journalled. The journal holds every facts run until #719's first trim, which ships with this, archives the ones it drops
evidence: internal/lifecycle/ops/task.go:317 — a facts run is flagged in its record; internal/infra/state/journal_trim.go:96 — what a trim drops
action: decided
proposal: ASSUMED — "A missing `manager/facts-statements.json` is derived from the journal, hot and archived: the facts runs' statements on this machine, in the order the runs were journalled."
```

```divergence
decision: 4
grade: ASSUMED
class: discovery
at: 2026-12-12T14:18:39Z
attempt: 1
claim: RFC 0049 decision 4 removes only the oldest statements, since a hole would read as a chain break, and keeps one a target lacks. A facts run's statement carries no `from_version`, so `VerifyChain` never breaks on its absence (#721's evidence); it only stops masking a break an out-of-band install made. And one a target lacks is not worth keeping to push: it leaves the ring, and would be deleted from the target the moment it arrived. The ring removes a facts statement from anywhere in the history, on this machine whether or not a target holds it, and on the targets by its known keys
evidence: internal/domain/attest_verify.go:135-175 — only `from_version` joins the chain; internal/lifecycle/ops/attest_prune.go:128 — the local prune's oldest prefix
action: departed
proposal: ASSUMED — "Refines decision 4: a finished facts run's statement that leaves the newest retention.operations of them is removed from this machine wherever it is in the history, and whether or not a target holds it."
```

```divergence
decision: 2
grade: ASSUMED
class: discovery
at: 2026-12-12T14:18:39Z
attempt: 1
claim: RFC 0049 decision 2 has no default, so no machine starts deleting audit records because its manager was upgraded. #721, accepted as the spec, bounds the facts runs' statements by `retention.operations`, 1000 unless set, so an upgraded machine removes all but the newest thousand of them, here and on its targets. Those statements say only that the facts task ran; the journal keeps each run's record, archived. Every other statement stays under `retention.attestations` and `retention.attestations_remote`, with no default
evidence: internal/domain/installation.go:1380 — RetentionOperations defaults to 1000; internal/domain/installation.go:932-944 — the other bounds
action: departed
proposal: ASSUMED — "Refines decision 2: the statements of finished facts runs are bounded by default, to the newest retention.operations of them; no other statement is."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:18:39Z
attempt: 1
claim: #721 deletes a leaving statement's keys on each target once its push is confirmed, without saying what a target that cannot be reached is owed, or how much one pass sends. Pushes run under the `attestations` lock (RFC 0082 row 43), so under it no push is in flight. The ring keeps, per target, the statements still to delete there, sends at most a thousand of them a pass through the remote prune's own request loop (companions first, one key of each statement a request, each under the lock), and keeps a target's list whole when a request fails, so the next facts run sends it again. A target no longer configured is forgotten. A list past ten thousand drops its oldest with a warning, so a target gone for good does not grow the file without end
evidence: internal/lifecycle/ops/attest_prune.go:345 — pruneTarget, RFC 0082 decisions 10 and 12; internal/ports/target.go:155-162 — an absent key is not an error
action: decided
proposal: ASSUMED — "The statements a ring removed are deleted from each target by their known keys, both layouts on a target not marked prefix-only, at most a thousand a pass and in the remote prune's order; a target that fails keeps them for the next facts run, and one holding more than ten thousand to delete forgets the oldest with a warning."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:18:39Z
attempt: 1
claim: whether a facts statement leaving the ring is archived as #720's helper could, which #721 floats and does not settle. Not archived: the run's record, with its start and outcome, is archived already, and nothing reads a statement out of a segment; `attest verify` reads files, and an archived statement keeps its signature only as bytes no tool checks. One day of them would compress about 44 times (#721), so the cost is small, but a store nothing reads is a store to maintain for nobody
evidence: internal/lifecycle/ops/attest_verify.go:103 — `attest verify` reads the statements' files
action: decided
proposal: ASSUMED — "A facts run's statement that leaves the ring is not archived; the run's journal record is."
```
