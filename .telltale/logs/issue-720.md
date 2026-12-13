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
evidence: .telltale/specs/0082-pruning-the-attestations-a-machine-pushes-to-its-backup-targets/design.md:863 — decision 2; internal/lifecycle/ops/attest_push.go:700 — journalOperations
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

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:26:38Z
attempt: 1
claim: the entry at 14:18:39 on what a target is owed was wrong in two places, found reading the remote prune before writing the ring's. Flat keys: only a manager before RFC 0082 pushed them, so no statement this ring records was ever pushed flat, and a credential that may not delete flat keys would refuse every request. Pace: the ring is on by default, and a facts run every five minutes would send three delete requests a run, a commit each on a git target, and a target whose credential may only write, as backup credentials often are, would be refused and warn every run. So the ring deletes only in the installation's prefix; a target's list is sent once it holds a tenth of retention.operations or a day after its oldest was added; and a target that failed is not asked again for a day, so it warns once a day. #719 already leaves an archived facts run's flat statement on the target, and that stands
evidence: internal/lifecycle/ops/attest_prune.go:153-157 — the remote prune's slack, a tenth of its bound; internal/lifecycle/ops/attest_prune.go:410-418 — a flat key needs a credential that deletes below attestations/
action: decided
proposal: ASSUMED — "The statements a ring removed are deleted from each target in the installation's prefix only, by their known keys, in the remote prune's order: once a target's list holds a tenth of retention.operations or its oldest is a day old, at most a thousand a pass. A target that fails keeps its list and is not asked again for a day; one holding more than ten thousand to delete forgets the oldest with a warning."
```

```divergence
decision: 4
grade: ASSUMED
class: discovery
at: 2026-12-12T14:35:42Z
attempt: 2
claim: the departure at 14:18:39 dropped one of decision 4's stops it had no reason to drop: the newest statement that succeeded, which `attest verify --against-live` compares the deployment with. With retention.operations at 1, a succeeded facts run followed by a failed one would leave the failed one alone, and a machine whose other statements retention.attestations removed would have nothing to compare against. The ring keeps the newest succeeded facts run's statement past the bound, one statement at most
evidence: internal/lifecycle/ops/attest_verify.go:409-438 — newestSucceeded picks any operation that succeeded, a facts run included; internal/lifecycle/ops/attest_facts_internal_test.go — TestTheNewestSucceededFactsStatementStays
action: departed
proposal: ASSUMED — "Refines decision 4: a finished facts run's statement that leaves the newest retention.operations of them is removed from this machine wherever it is in the history, and whether or not a target holds it, unless it is the newest facts run's that succeeded."
```

## Measurements

On this branch, ext4 on NVMe, from a simulated year of facts runs every five
minutes, 105,120 of them, appended through the store as the engine appends
and trimmed as each one ends, with `retention.operations` at its default 1000.
The record is a real facts run's last record from the suite, 729 bytes; the
simulation varies only its ID and times, so the compression is if anything
generous. The harness was a throwaway test, not committed.

| What | Measured |
| --- | --- |
| Trims in the year | 1,030, one every 8.5 hours: a trim waits for a tenth past the bound |
| One trim, whole (#719's rewrite and the archive) | mean 30 ms, p50 27 ms, p95 48 ms, max 163 ms |
| The archive's part: one entry of 100 records, compressed, written, fsynced | p50 1.6 ms, p95 2.3 ms |
| A month's segment | 189 to 215 KB |
| The year's archive | 2.5 MB for 104,120 records, 24 bytes a record; the journal beside it 796 KB |
| `history <id>` for an archived ID, store read (journal and one segment) | p50 16 to 18 ms, max 32 ms, oldest, middle and newest months alike |
| `history --limit 0`, the year listed | 641 ms for 105,120 operations; the journal alone, 6.5 ms for 1,090 |

A facts run's statement, measured in the suite: 2,129 bytes on a machine
signing with minisign alone (1,804 the statement, 325 the `.minisig`), 9,292
with an ML-DSA key (4,419 the statement, 325 the `.minisig`, 4,548 the
`.sigs`). Over the year, per machine and per backup target:

| | Statements | minisign alone | with ML-DSA |
| --- | --- | --- | --- |
| Before, kept for ever | 105,120 | 224 MB | 977 MB |
| After, the ring | 1,001 at most | 2.1 MB | 9.3 MB |

The ring holds 1,000 and, when it is older, the newest that succeeded. A
machine upgraded with that year behind it sheds it at 1,000 statements a facts
run, so in 105 runs, about nine hours.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:45:21Z
attempt: 2
claim: the entry at 14:18:39 on archiving the facts runs' statements called the cost small, from #721's 44 times over a day of minisign statements. Measured, a statement on a machine with an ML-DSA key is 9,292 bytes, of which the `.sigs` and `.minisig`, 4,873 bytes, are signatures that do not compress; a year of them would keep about 500 MB in the archive however well the rest compresses. The decision stands, now on the cost too: they are not archived
evidence: `go test ./test/suite/ -run TestZZMeasurePQStatement -v` — a throwaway test over the facts rig with `withPQKey`, printing 4419, 325 and 4548 bytes
action: decided
proposal: ASSUMED — "A facts run's statement that leaves the ring is not archived; the run's journal record is."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:46:35Z
attempt: 2
claim: the entry at 14:26:38 has a target owing more than ten thousand forget the oldest with a warning. As built it forgets them without one: a target owes that many only after weeks of failing, and each of those days warned already, naming the target and what lets its credential delete. A second warning about the same target would say nothing the first did not
evidence: internal/lifecycle/ops/attest_facts.go:235-237 — owe drops the oldest past maxFactsDeletes, without a warning; internal/lifecycle/ops/attest_facts_internal_test.go:77 — TestWhatATargetOwesIsBounded
action: decided
proposal: ASSUMED — "The statements a ring removed are deleted from each target in the installation's prefix only, by their known keys, in the remote prune's order: once a target's list holds a tenth of retention.operations or its oldest is a day old, at most a thousand a pass. A target that fails keeps its list, warns, and is not asked again for a day; one owing more than ten thousand forgets the oldest, which stay there."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T15:26:26Z
attempt: 2
claim: the entry at 14:18:39 on the segment format has a damaged entry cost only its own records, and that held for a damaged frame but not for a damaged header: the walk stopped there, so the entries after it went unread, and the next append cut the segment back to the damage, deleting them. Review found it (#742). A header that is not one, or whose length runs past the end, now has the walk go on from the next header after it, found by its first eight bytes, the skippable frame's magic and size; what follows the last whole entry is a torn append, and only that is cut. Separately, the archive's reader kept the first copy of a record by its id before decoding it, so a copy that did not decode hid a later one that did; the store now keeps the first that decodes, and the package gives every line
evidence: internal/infra/coldlog/coldlog.go:216-264 — wholeEntries and nextHeader; internal/infra/coldlog/coldlog_test.go:106 — TestADamagedHeaderInTheMiddleKeepsWhatFollows, which fails with the walk stopping at the damage
action: decided
proposal: ASSUMED — "A segment is a run of entries, each a zstd skippable frame holding the length of the zstd frame that follows it. A reader decodes each entry on its own and passes over a damaged header to the next, so damage costs only its own entry; an append cuts only a torn tail, after the last whole entry."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T15:26:43Z
attempt: 2
claim: the ring as first built removed statements here and then wrote the record, ignoring a write that failed. Review found two losses (#742): a record not written after a removal lost what the targets were owed, and an older record left standing lacked the run that failed to write it, whose statement was then never removed. The record is now written, with the names owed to each target, before anything is removed; a record that cannot be written removes nothing, with a warning. A record written and not followed through keeps the names, and the next run removes them again, a statement already gone included, each owed once. And each facts run catches the record up from the journal: a finished facts run the journal holds and the record lacks, whose statement is here, is added where the journal places it
evidence: internal/lifecycle/ops/attest_facts.go:111-140 — owed and written before the removal; internal/lifecycle/ops/attest_facts.go:236 — catchUpFactsStatements; test/suite/facts_statements_test.go:110 and test/suite/facts_statements_test.go:145 — each fails against the first build
action: decided
proposal: ASSUMED — "The facts runs' record, with what each target is owed, is written before any statement is removed, and a run that cannot write it removes nothing. Each facts run adds to it the finished facts runs the journal holds and it lacks, whose statements are on this machine."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T16:31:27Z
attempt: 3
claim: the walk at 15:26:26 still trusted a length damaged longer that stayed within the segment: it ran over the next header, so the entry after it went unread and, the last, was overwritten by the next append. Review found it (#742). A whole entry now ends at a header or the end; one whose frame holds the start of a header is damage, and the walk goes on from that header. And a reader told a size its segment no longer has, an append having cut a torn tail meanwhile, looped on the short read: a read short of what was asked now ends the walk
evidence: internal/infra/coldlog/coldlog.go:217-298 — wholeEntries, runsOver and nextHeader; internal/infra/coldlog/coldlog_test.go:137 and internal/infra/coldlog/coldlog_test.go:162 — each fails against the walk before it
action: decided
proposal: ASSUMED — "A segment is a run of entries, each a zstd skippable frame holding the length of the zstd frame that follows it, which ends at the next entry or the end. A reader decodes each entry on its own and passes over damage to the next header, so damage costs only its own entry; an append cuts only a torn tail, after the last whole entry."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T16:31:27Z
attempt: 3
claim: the catch-up at 15:26:43 sorted what it recovered newest first, numbering the journal's operations from the wrong end, so the bound then chose the newest statements to remove; and it left the newest success where the record had it, older than a success it recovered. Review found both (#742). The journal's oldest operation is now first and the archived ones before it, and the newest success the journal holds among the record's statements replaces an older one, never a newer
evidence: internal/lifecycle/ops/attest_facts.go:236 — catchUpFactsStatements; internal/lifecycle/ops/attest_facts_internal_test.go:156 — TestACaughtUpRecordKeepsTheJournalsOrderAndNewestSuccess, which fails against the first catch-up on order, success and what the bound removes
action: decided
proposal: ASSUMED — "The facts runs' record, with what each target is owed, is written before any statement is removed, and a run that cannot write it removes nothing. Each facts run adds to it, in the journal's order, the finished facts runs the journal holds and it lacks whose statements are on this machine, and takes the newest that succeeded among them if it is newer."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T17:09:56Z
attempt: 4
claim: the check at 16:31:27 that a whole entry ends at a header skipped a frame ending within a header's length of the end, so a length damaged to end there still ran over the last entry, and the next append cut it. Review found it (#742). A frame that ends anywhere but the end or a header is now searched for a header inside it, whatever is left after it. The row's wording at 16:31:27 stands
evidence: internal/infra/coldlog/coldlog.go:256 — runsOver; internal/infra/coldlog/coldlog_test.go:138 — TestALengthDamagedLongerKeepsTheEntryItRunsOver, whose cases ending one and four bytes before the end fail against the earlier check
action: decided
proposal: ASSUMED — "A segment is a run of entries, each a zstd skippable frame holding the length of the zstd frame that follows it, which ends at the next entry or the end. A reader decodes each entry on its own and passes over damage to the next header, so damage costs only its own entry; an append cuts only a torn tail, after the last whole entry."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T17:09:56Z
attempt: 4
claim: the catch-up at 16:31:27 read the journal alone, so a record that stood stale long enough for the trim to archive the runs it missed could not catch them up, and their statements stayed past the bound. Review found it (#742). When the newest statement the record lists has left the journal, the catch-up reads the archive too. In steady state the newest it lists is the run before, which the trim keeps, so the archive is read only after such a gap
evidence: internal/lifecycle/ops/attest_facts.go:238 — catchUpFactsStatements; internal/lifecycle/ops/attest_facts_internal_test.go:184 — TestARecordStaleAcrossATrimCatchesUpFromTheArchive, which fails against the journal alone
action: decided
proposal: ASSUMED — "The facts runs' record, with what each target is owed, is written before any statement is removed, and a run that cannot write it removes nothing. Each facts run adds to it, in the journal's order, the finished facts runs the journal holds and it lacks whose statements are on this machine, reading the archive too when the newest it lists has left the journal, and takes the newest that succeeded among them if it is newer."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T17:41:02Z
attempt: 5
claim: the search at 17:09:56 took a header's first eight bytes inside a frame as a header, but a line may hold those bytes, and the encoder stores a short line as it is, so a whole entry with such a line before a torn tail was passed over and the next append cut it. Review found it (#742). A header found inside a frame now counts only when its length fits what is left of the file; one that does not is passed over and the search goes on. The row's wording at 16:31:27 stands
evidence: internal/infra/coldlog/coldlog.go:258 — runsOver, and at :282 the length check; internal/infra/coldlog/coldlog_test.go:176 — TestALineLikeAHeaderIsNotOne, which fails against the search at 17:09:56
action: decided
proposal: ASSUMED — "A segment is a run of entries, each a zstd skippable frame holding the length of the zstd frame that follows it, which ends at the next entry or the end. A reader decodes each entry on its own and passes over damage to the next header, so damage costs only its own entry; an append cuts only a torn tail, after the last whole entry."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T18:13:28Z
attempt: 6
claim: the check at 17:41:02 still took a header-like run of bytes inside a frame as a header when its length fit, and a line may hold such a run whole, so a whole entry before a torn tail could still be passed over and cut. Review found it (#742). Searching a frame for headers cannot tell a line from a header, so the walk no longer searches it: a zstd frame says where it ends by its header and its blocks' headers, and an entry is whole when its length is that of the frame after it. A length damaged either way disagrees with the frame, and the walk goes on from where the frame ends. Walking a month's segment of 8,800 lines takes 2.2 ms, as before. This changes the row's wording at 16:31:27
evidence: internal/infra/coldlog/coldlog.go:255 — frameEnd; internal/infra/coldlog/coldlog.go:236 — an entry whose length is not its frame's is damage; internal/infra/coldlog/coldlog_test.go:194 — TestALineLikeAHeaderWithAFittingLengthIsNotOne, which fails against the check at 17:41:02; internal/infra/coldlog/coldlog_test.go:139 — TestALengthDamagedLongerKeepsTheEntryItRunsOver still passes
action: decided
proposal: ASSUMED — "A segment is a run of entries, each a zstd skippable frame holding the length of the zstd frame that follows it. An entry is whole when that length is the frame's own, as its header and blocks' headers say. A reader decodes each entry on its own and passes over damage to the next header, so damage costs only its own entry; an append cuts only a torn tail, after the last whole entry."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T18:49:19Z
attempt: 7
claim: the walk at 18:13:28 went on from where the frame said it ended when the frame and its length disagreed, but either may be the damaged one: a block's size damaged longer put that end past the next entry's header, which was missed and then cut by the next append. And a length past what an int64 holds compared equal to a frame that was not there, and the walk read at a negative offset. Review found both (#742). The two are compared only when the frame is one, and when they disagree the next header is looked for from the entry's start, each one found checked against its own frame. The row's wording at 18:13:28 stands
evidence: internal/infra/coldlog/coldlog.go:238 — the comparison and the search from the entry's start; internal/infra/coldlog/coldlog_test.go:219 — TestALengthAndFrameThatDisagreeKeepWhatFollows, both of whose cases fail against the walk at 18:13:28
action: decided
proposal: ASSUMED — "A segment is a run of entries, each a zstd skippable frame holding the length of the zstd frame that follows it. An entry is whole when that length is the frame's own, as its header and blocks' headers say. A reader decodes each entry on its own and passes over damage to the next header, so damage costs only its own entry; an append cuts only a torn tail, after the last whole entry."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T19:24:30Z
attempt: 8
claim: the walk at 18:49:19, looking for the next header past damage, checks each one found against its own frame, but a line could hold a header and a whole frame after it, stored as they are in a raw block, which pass that check and cover the entry after: the walk then skips it. Review found it (#742). No check on the bytes can tell such a line from an entry, so the writer refuses the line: one holding the byte 0x18, which every header holds, is refused, and a line stored as it is then holds no header. The journal's lines are JSON, which holds no such byte, and a line the trim archives is one that decoded. The row's wording at 18:13:28 changes
evidence: internal/infra/coldlog/coldlog.go:152 — Add refuses the byte; internal/infra/coldlog/coldlog_test.go:178 — TestALineHoldingAHeaderByteIsRefused, which fails against the writer at 18:49:19; internal/infra/state/state.go:1220 — a journal line is a record only when encoding/json decodes it, which a raw 0x18 fails
action: decided
proposal: ASSUMED — "A segment is a run of entries, each a zstd skippable frame holding the length of the zstd frame that follows it. An entry is whole when that length is the frame's own, as its header and blocks' headers say. A line holds no newline and not the byte 0x18, which every header holds, so no line stored as it is holds a header. A reader decodes each entry on its own and passes over damage to the next header, so damage costs only its own entry; an append cuts only a torn tail, after the last whole entry."
```
