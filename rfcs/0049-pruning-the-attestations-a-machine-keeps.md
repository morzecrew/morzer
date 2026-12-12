# RFC 0049 — Pruning the attestations a machine keeps

- **Status:** ✅ Complete — proposed 2026-11-05, and ruled by the author
  2026-11-05: §11's `OPEN` rows as recommended. **Built 2026-11-05** in #276;
  the entries its build and review wrote in
  [logs/attestation-retention.md](../logs/attestation-retention.md) are decisions 9–12.
  Decision 14 records what #739 changed for #727, from
  [logs/issue-727.md](../logs/issue-727.md), accepted by the author in #740.
  Decisions 15 to 19 record what #742 changed for #721's second part, from
  [logs/issue-720.md](../logs/issue-720.md), accepted by the author in #745.
- **Scope:** A retention setting for the signed statements under
  `<VarDir>/attestations/`, which nothing prunes today. It covers what the
  limit counts, when the prune runs, which statements it never removes, and
  what `attest verify` and `attest log` read after a prune. Not covered:
  where statements are pushed (RFC 0025 decision 5), a target list of their
  own, and fetching a target's copies to verify them. No change to the
  statement format or the predicate type. The installation schema moves to
  17.
- **Related:** [0025](0025-attesting-an-installation.md) (the statements;
  §10's volume risk and the status line's "no retention on the attestation
  directory"); [0042](0042-settings-an-operator-changes-after-init.md)
  (`retention.releases` and `retention.backups` as settings);
  [`internal/lifecycle/ops/attest.go`](../internal/lifecycle/ops/attest.go)
  (`emitAttestation`, `fileAttestation`);
  [`internal/lifecycle/ops/attest_push.go`](../internal/lifecycle/ops/attest_push.go)
  (`attestationPushState`, `localStatements`);
  [`internal/domain/attest_verify.go`](../internal/domain/attest_verify.go)
  (`VerifyChain`);
  [`internal/lifecycle/ops/settings.go`](../internal/lifecycle/ops/settings.go)
  (the retention settings);
  [`pages/docs/reference/attestations.md`](../pages/docs/reference/attestations.md)
  ("What this does not do yet").

---

## 1. Summary

An operator sets `retention.attestations`, and after each statement is filed
and pushed, the oldest statements past the limit are removed from this
machine with their signatures. A statement that has not reached every backup
target is never removed, nor is the newest successful one, which
`attest verify --against-live` compares the deployment with. Copies on the
targets are not touched. Unset, nothing is pruned, which is today's
behaviour.

The author ruled §11's three questions as recommended: the limit is a count
(decision 1), there is no default (decision 2), and the targets' copies are
not pruned (decision 3).

## 2. Motivation

Every lifecycle operation files one statement (RFC 0025 §4.1), and nothing
ever removes one. The reference page says so under "What this does not do
yet" (`attestations.md:337-341`): "a machine applying at every boot
accumulates one per boot." RFC 0025 §10 named it as a risk: "Retention
policy mirrors backups', and the local directory needs a prune the way
releases do."

The volume is small but has no bound. Measured 2026-11-05, an unsigned
statement for the test bundle's `apply` is 2,700 bytes; a signature adds a
`.minisig` beside it. A product with more services and images writes a few
times that. A machine that applies at boot and takes a `config set` a day
writes about a thousand statements a year: a few megabytes, and a thousand
files that `attest verify` and `attest log` read and parse on every run
(`attest_verify.go:91-191`).

Releases and backups have had retention from the start, and RFC 0042 made
both counts settings. Attestations are the one store under `<VarDir>` that
only grows.

## 3. Current state

- **Where statements live.** `fileAttestation` writes
  `<VarDir>/attestations/<operation id>.json`, mode 0644, and `sign` writes
  `<file>.minisig` beside it when this machine can sign
  (`attest.go:96-110`, `attest.go:190`). Operation ids are `op_` plus a ULID
  (`ops.go:246-248`), so sorting the names orders the statements by when
  their operations started, to the millisecond. `localStatements` already
  lists them in that order (`attest_push.go:332-351`). *(2026-11-05: it does
  not: an id is minted before the deployment lock, so a command that waited
  for it can start after one with a later id; see decision 11.)*
- **When they are written.** `emitAttestation` files the statement, then
  pushes it to every backup target (`attest.go:45-53`). Callers emit after
  the deployment lock is released (for example `apply.go:170`, after the
  `withLock` that starts at `apply.go:103`), so two operations' emissions
  can overlap. *(2026-11-05: writing a statement and the prune now hold a
  lock of their own; see decision 10.)*
- **What has left the machine.** `attestationPushState` lists each target's
  `attestations/` prefix and counts, per target, the local statements whose
  document or signature is missing there (`attest_push.go:259-326`). `doctor`
  reports the result as `backup.attestations-pushed` (`doctor.go:641-650`),
  and `morzer attest push` sends what is missing.
- **What reads them.** `attest verify` parses every statement in the
  directory, checks each signature, and runs `VerifyChain` over the
  version-moving ones (`attest_verify.go:91-191`). `VerifyChain` orders them
  by start time and carries forward the version the installation was left
  at (`domain/attest_verify.go:135-200`); the first statement it sees starts
  the chain, so removing the oldest statements creates no break, while
  removing one from the middle can. `--against-live` compares the deployment
  with the newest successful statement (`attest_verify.go:348`).
- **How the other stores are pruned.** Release retention resolves the
  installation's `policy.retain_releases`, then the manifest's
  `retention.releases`, then a default of 3 (`installation.go:1017-1027`);
  backups do the same with 7. Both are settings, at least 1
  (`settings.go:337-363`, `retentionCount` at `settings.go:386-393`). Backup
  retention also prunes the copies on the targets, in a step of its own that
  continues on failure (`backup.go:439`).

## 4. Goals / Non-goals

**Goals**

- An operator can bound the attestation directory.
- No statement is removed while it is the only copy of itself.
- `attest verify`, with and without `--against-live`, still works on what
  is left.

**Non-goals**

- Pruning by the vendor. Retention of an audit record is the operator's
  decision, or their auditor's, so the manifest gains no field (decision 6).
- Compaction, archiving or rotating statements into one file. A statement
  is a signed document; anything that rewrites it is not that document.
- Verifying a target's copies. That is RFC 0025's remaining gap and its own
  design.

## 5. Design

### 5.1 The setting

One setting in RFC 0042's registry, recorded as
`policy.retain_attestations`:

```console
$ morzer config set retention.attestations=500
$ morzer config unset retention.attestations
```

Its unit is decision 1's. The recommendation is a count, as releases and
backups have, read by the same `retentionCount` (at least 1). The
alternative is an age in days, `retention.attestations_days`, which is how
audit retention is usually stated: "keep a year". A count is what RFC 0025
§10 assumed and what the other two stores use. An age is what an auditor
asks for, and the right count depends on how often the machine operates.

Unset, decision 2 decides. The recommendation is that nothing is pruned, as
today. A default would start deleting audit records on the first operation
after an upgrade, on machines whose operators never asked for it, to save a
few megabytes a year.

The installation schema moves to 17 (decision 7), as it has for every field
added to the state since 2 -> 3 (`state.go:190-388`), including
`retain_pre_update_backups` at 11 -> 12. The bump is for the write path: an
older manager refuses the state rather than rewriting it without the field.
Dropped, the field would only mean keeping everything, the safe direction,
but the refusal is the convention every other field follows, and the
unreleased changes already move the schema to 16 (RFC 0047), so a release
that carries this asks nothing more of an operator going back.

### 5.2 When the prune runs

After `emitAttestation` has filed and pushed a statement: the end of every
operation that attests. It is a step of the emission path, not of the
engine, and it follows RFC 0025 decision 6. Nothing it does fails the
operation; a failure is a warning, and the next operation tries again.

It runs after the lock is released, as the emission does, so two
operations' prunes can overlap. A statement already gone is not an error,
and neither prune can remove the statement the other just wrote, since the
newest statements are the ones kept. *(2026-11-05: they no longer overlap.
Writing a statement with its signature, the prune and `attest push` each
hold the `attestations` lock, waiting at most 30 seconds for it; see
decisions 10 and 12. A prune that removed statements says how many; see
decision 9.)*

No command of its own. An operator who sets the limit sees it applied at
the next operation; one who wants it now runs any operation that attests.
A `morzer attest prune` is §8's.

### 5.3 What is never removed

The oldest statements past the limit are candidates, in name order. A
candidate is kept when either holds: *(2026-11-05: in the order `attest
verify` uses, the operation's start and then its id; see decision 11.)*

- **It has not reached every backup target.** With targets configured, the
  prune reads `attestationPushState` once and keeps every statement any
  target is missing, document or signature. A target that cannot be listed
  keeps everything, since nothing can be known about it. This is the same
  answer `doctor` gives (`backup.attestations-pushed`), so a statement
  `doctor` says has not left the machine is never the one that goes. With no
  targets, the local copy is the only copy by the operator's own
  configuration, and the limit applies.
- **It is the newest successful statement.** `--against-live` compares the
  deployment with it (`attest_verify.go:348`). A run of failed operations
  longer than the limit would otherwise leave nothing to compare against.

Only a prefix is removed: the prune stops at the first candidate it must
keep, so it never removes a statement newer than one it kept. A hole in the
middle would be a chain break (`VerifyChain`), reported to an auditor as a
release installed by something that filed no statement. Stopping at the
first kept statement means one statement stuck on an unreachable target
holds back the prune behind it, which is the price of never reporting a
false break. Decision 4.

Each statement goes with its `.minisig`, the signature first, so an
interrupted prune leaves a statement without a signature rather than a
signature without a statement. A statement with no signature already reads
as unsigned to `verify`; an orphaned `.minisig` reads as nothing at all.

### 5.4 What `verify` and `log` read afterwards

Unchanged. The oldest statement left starts the chain, as the first
statement does on an installation that began attesting after an upgrade.
The targets still hold the whole history, and an auditor who wants it
fetches it and runs `attest verify <path>` (`attestations.md:341-343`).

No marker records that a prune happened. A file saying "statements before
X were removed" would be an unsigned claim on the machine the audit is
about, and anyone able to delete the oldest statements could write it.

### 5.5 Copies on the targets

Decision 3. The recommendation is that the prune never touches them. A
target is where a record survives this machine, and the case for keeping it
there is strongest exactly when the machine is the one being audited.
Object stores have lifecycle rules for an archive's age, and an operator
who wants the targets pruned sets one there.

The alternative is to prune them as backup retention prunes backups
(`backup.go:439`), with the same limit, after the local prune. It bounds
the targets without a lifecycle rule, at the cost of a machine deleting its
own off-site evidence.

### 5.6 Alternatives considered

- **Prune by the journal's operation records instead of the directory.**
  The journal has its own life; a statement whose operation record was
  compacted would be orphaned, or kept forever. The directory is the store
  being bounded.
- **Keep every statement that is part of the version chain, prune only
  `apply` and `config`.** These are the frequent ones, so this would bound
  most of the volume and keep the chain whole. It also makes the limit
  mean something no operator can predict, and an `apply` that failed is
  part of what an audit reads.
- **A hard cap with no exceptions.** Simpler, and it removes the only copy
  of a statement that could not be pushed, which is the loss RFC 0025 §1 is
  about.

## 6. Tests

- A limit below the number of statements removes the oldest, with their
  signatures, and keeps the newest up to the limit.
- A statement a target is missing is kept, and so is every statement newer
  than it; an unreachable target keeps everything.
- With no targets, the limit applies to every statement.
- The newest successful statement survives a run of failures longer than
  the limit, and `--against-live` still runs.
- `attest verify` reports no chain break after a prune.
- A failed prune warns and the operation succeeds.
- Unset, nothing is removed.
- Two overlapping prunes leave the same directory one would.

## 7. Docs

- `pages/docs/reference/attestations.md`: replace "Nothing prunes them"
  under "What this does not do yet" with a section on the setting, what is
  never removed, and that the targets keep everything.
- The settings list in `pages/docs/operating/changing-configuration.md`,
  beside `retention.backups`.
- The changelog.

## 8. Out of scope

- **`morzer attest prune`.** A command that prunes now, with `--dry-run`.
  Worth adding if operators set the limit and then ask why nothing changed
  until their next operation.
- **A vendor default in the manifest.** Decision 6.
- **Fetching a target's copies for `verify`.** RFC 0025's remaining gap.

## 9. Risks

- **An operator sets a limit to clean up and loses evidence an auditor
  wanted.** The targets keep everything (decision 3's recommendation), and
  a statement that has not reached them is never removed. With no targets
  configured, the local directory is the only copy, and the limit means
  what it says.
- **One unpushed statement holds back every prune.** Accepted: `doctor`
  already warns about it, and `attest push` clears it.
- **Going back to an older manager.** It refuses a state at schema 17, as it
  refuses 16 already. Accepted: the bump rides the release that carries 16.

## 10. Unresolved questions

None. Decisions 1–3 were ruled by the author 2026-11-05.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `ASSUMED` | **What the limit counts.** Recommended: statements, as `retention.attestations=N`, at least 1, as releases and backups count, and as RFC 0025 §10 assumed. Alternative: an age in days, `retention.attestations_days=N`, measured from each statement's operation start, which is how audit retention is usually stated and does not depend on how often the machine operates. Was `OPEN`; ruled by the author 2026-11-05: as recommended. |
| 2 | `ASSUMED` | **Whether there is a default.** Recommended: no; unset prunes nothing, as today, so no machine starts deleting audit records because its manager was upgraded. Alternative: a default (1,000 statements, or 365 days under decision 1's alternative) that every installation gets, so the directory is bounded without anyone asking. Was `OPEN`; ruled by the author 2026-11-05: as recommended. |
| 3 | `ASSUMED` | **Whether the targets' copies are pruned.** Recommended: no; a target is where a record survives this machine, and its own lifecycle rules can bound it. Alternative: prune them as backup retention prunes backups, with the same limit, after the local prune. Was `OPEN`; ruled by the author 2026-11-05: as recommended. *(Superseded by decision 13.)* |
| 4 | `ASSUMED` | Only the oldest statements are removed, in name order, and the prune stops at the first one it must keep: one that a backup target is missing (document or signature), every statement when a target cannot be listed, and the newest successful statement. A hole in the middle would read as a chain break. |
| 5 | `ASSUMED` | The prune runs after `emitAttestation` has filed and pushed a statement, outside the engine and the lock. A failure warns and never fails the operation (RFC 0025 decision 6), and a statement already gone is not an error. |
| 6 | `ASSUMED` | The setting is the installation's only. The manifest gains no `retention.attestations`: how long an audit record is kept is the operator's decision, not the vendor's. |
| 7 | `ASSUMED` | The installation schema moves to 17 for `policy.retain_attestations`, as every field added to the state has moved it, so an older manager refuses the state rather than rewriting it without the field. Nothing to convert: absent means unset, which keeps everything. |
| 8 | `ASSUMED` | A statement's `.minisig` is removed before the statement, so an interrupted prune leaves an unsigned statement and never an orphaned signature. No marker records a prune. |
| 9 | `ASSUMED` | *(2026-11-05, from the build; accepted 2026-11-05)* A prune that removed statements publishes one informational message naming how many and the setting that asked for it. A prune that removed nothing says nothing. See [logs/attestation-retention.md](../logs/attestation-retention.md) (unlisted, attempt 1, 10:05). |
| 10 | `ASSUMED` | *(2026-11-05, from the review; accepted 2026-11-05)* **Refines decision 5.** Writing a statement with its signature, the prune, and `attest push` each hold the installation's `attestations` lock, so none sees a statement before its signature exists. The statement is written before its signature, so a write that fails leaves an earlier pair as it was: a resume files its statement under the interrupted run's id. A signature that is not written removes the earlier one beside the new statement. Without the lock the statement is written anyway and the prune removes nothing. See [logs/attestation-retention.md](../logs/attestation-retention.md) (unlisted, attempt 3, 10:35, which supersedes attempt 2, 10:14: signing first broke that earlier pair). |
| 11 | `ASSUMED` | *(2026-11-05, from the review; accepted 2026-11-05)* **Refines decision 4.** "Oldest" is the order `attest verify` uses, the operation's start and then its id, not the file name: an id is minted before the deployment lock, so a command that waited for it can start after one with a later id. A statement that cannot be read has no start and sorts first. See [logs/attestation-retention.md](../logs/attestation-retention.md) (decision 4, attempt 4, 10:57). |
| 12 | `ASSUMED` | *(2026-11-05, from the review; accepted 2026-11-05)* **Refines decision 10.** The wait for the `attestations` lock is bounded at 30 seconds, since `attest push` holds it across calls to targets that may not answer. On timeout the statement is written without the lock, which the holder cannot see because it chose its files first; the prune removes nothing; and `attest push` fails. See [logs/attestation-retention.md](../logs/attestation-retention.md) (unlisted, attempt 4, 10:57). |
| 13 | `ASSUMED` | **Supersedes decision 3, and refines decision 4's "a statement a backup target is missing".** From [RFC 0082](0082-pruning-the-attestations-a-machine-pushes-to-its-backup-targets.md)'s P2, `retention.attestations_remote` prunes this installation's copies on its targets; unset, they are not touched, as decision 3 had it, and a store's own lifecycle rules still apply. A statement older than what a target is expected to hold under that bound is retired from it: it is not missing there, so it neither holds this prune back nor is pushed again (RFC 0082 decision 8). Added 2026-12-05. |
| 14 | `ASSUMED` | *(2026-12-12, from #739, for #727; accepted 2026-12-12)* **Refines decision 12.** A statement written without the lock is not pushed without it. The operation waits for the lock once more, as long again, files the statement again under it, and pushes; if the lock is still held, the statement stays on this machine, with a warning naming `morzer attest push`. Decision 12 says what the prune and `attest push` do once the wait runs out, and not what happens to the push: the operation pushed without the lock, so a remote prune could remove keys it had just put (#727, RFC 0082 decision 43) (`internal/lifecycle/ops/attest.go:130-141`). See [logs/issue-727.md](../logs/issue-727.md) (decision 12, attempt 1, 2026-12-12T02:49:10Z). |
| 15 | `ASSUMED` | *(2026-12-12, from #742, for #721; see `logs/issue-720.md`, the build, the fifth unlisted entry at 2026-12-12T14:18:39Z; recorded as proposed on the author's ruling, 2026-12-12)* **A missing `manager/facts-statements.json` is derived from the journal, hot and archived: the facts runs' statements on this machine, in the order the runs were journalled.** #721 records each facts run's statement in a derived ring as it is filed, but a machine upgraded to this already holds every facts run's statement since it started, and a ring that started empty would bound only the new ones. The journal holds every facts run until #719's first trim, which ships with this and archives what it drops (`internal/lifecycle/ops/attest_facts.go:207`). |
| 16 | `ASSUMED` | *(2026-12-12, from #742, for #721; see `logs/issue-720.md`, the build, the entries on decision 4 at 2026-12-12T14:18:39Z (attempt 1) and 14:35:42Z (attempt 2), whose proposal replaced the first's; recorded as proposed on the author's ruling, 2026-12-12)* **Refines decision 4: a finished facts run's statement that leaves the newest retention.operations of them is removed from this machine wherever it is in the history, and whether or not a target holds it, unless it is the newest facts run's that succeeded.** Decision 4 removes only the oldest, since a hole would read as a chain break, and keeps one a target lacks. A facts run's statement carries no `from_version`, so `VerifyChain` never breaks on its absence; it only stops masking a break an out-of-band install made. One a target lacks would be deleted from the target the moment it arrived. The newest that succeeded stays, because `attest verify --against-live` compares the deployment with it (`internal/domain/attest_verify.go:135-175`; `internal/lifecycle/ops/attest_facts.go:272-274`). |
| 17 | `ASSUMED` | *(2026-12-12, from #742, for #721; see `logs/issue-720.md`, the build, the entry on decision 2 at 2026-12-12T14:18:39Z; recorded as proposed on the author's ruling, 2026-12-12)* **Refines decision 2: the statements of finished facts runs are bounded by default, to the newest retention.operations of them; no other statement is.** Decision 2 has no default, so that no machine starts deleting audit records because its manager was upgraded. #721, accepted as the spec, bounds the facts runs' statements by `retention.operations`, 1000 unless set, so an upgraded machine removes all but the newest thousand of them, here and on its targets. They say only that the facts task ran, and the journal keeps each run's record, archived. Every other statement stays under `retention.attestations` and `retention.attestations_remote`, with no default (`internal/domain/installation.go:1380`). |
| 18 | `ASSUMED` | *(2026-12-12, from #742, for #721; see `logs/issue-720.md`, the build, the seventh unlisted entry at 2026-12-12T14:18:39Z and the unlisted entry at 14:45:21Z (attempt 2), which kept it on the measured cost; recorded as proposed on the author's ruling, 2026-12-12)* **A facts run's statement that leaves the ring is not archived; the run's journal record is.** Nothing reads a statement out of a segment: `attest verify` reads files, and an archived statement keeps its signature only as bytes no tool checks. On a machine with an ML-DSA key a statement is 9,292 bytes, 4,873 of them signatures that do not compress, so a year of them would keep about 500 MB in the archive (`internal/lifecycle/ops/attest_verify.go:103`). |
| 19 | `ASSUMED` | *(2026-12-12, from #742, for #721; see `logs/issue-720.md`, the build, the unlisted entries at 2026-12-12T15:26:43Z (attempt 2), 16:31:27Z (attempt 3, the second) and 17:09:56Z (attempt 4, the second), whose proposal replaced the earlier ones'; recorded as proposed on the author's ruling, 2026-12-12)* **The facts runs' record, with what each target is owed, is written before any statement is removed, and a run that cannot write it removes nothing. Each facts run adds to it, in the journal's order, the finished facts runs the journal holds and it lacks whose statements are on this machine, reading the archive too when the newest it lists has left the journal, and takes the newest that succeeded among them if it is newer.** Review of #742 found that a record not written after a removal lost what the targets were owed, and that an older record left standing lacked the run that failed to write it, whose statement was then never removed. A record written and not followed through keeps the names, and the next run removes them again, each owed once. The catch-up keeps the journal's order so the bound removes the oldest; in steady state the newest it lists is the run before, which the trim keeps, so the archive is read only after a gap (`internal/lifecycle/ops/attest_facts.go:111-121`, `:238`). |

## 12. Phasing

One phase, one PR: the setting, the prune in the emission path, tests and
docs. *(2026-11-05: built in #276.)*
