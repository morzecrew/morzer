# Spec 0089 — A desired-state document names the morzer a machine runs

- **Status:** ✅ Implemented. Proposed 2026-12-27 from #930, and agreed by the
  author the same day in #932. P1, the proof, was built in #933,
  P2 in #934, and the writer of fleet row schema 11 after it (row 24), all in
  0.31.0. The update by document was then checked with the published 0.31.0 on
  Linux, Windows 11 and macOS (row 32).
- **Scope:** Lets an authority's desired-state document carry a `manager`
  section naming the least morzer its machine runs. A machine on an older one,
  whose operator allowed it, updates itself to exactly that version through
  `self-update --to`, before it applies anything else the document says, and
  applies the document at the next sync, on the new morzer. The new binary
  first proves, changing nothing, that it can carry on from where the old one
  stands. Contract changes: the document gains `manager`; a machine setting
  `sync.allow_manager`; installation state and the fleet row's `sync` block
  record the outcome; a hidden command the old binary runs on the new one.
  Amends [0046](../0046-updating-the-manager-itself/design.md) decision 10 and
  its non-goal "Updating the manager without a human". No change to how a
  morzer release is signed, fetched, verified or swapped in. Out of scope:
  going back, naming a source or a digest, following the newest release,
  ordering machines against each other.
- **Related:** [`self_update.go`](../../../internal/lifecycle/ops/self_update.go)
  (`SelfUpdate`, `lockEveryInstallation`);
  [`sync.go`](../../../internal/lifecycle/ops/sync.go) (`listCycle`,
  `fetchDesiredState`);
  [`sync_release.go`](../../../internal/lifecycle/ops/sync_release.go)
  (`judgeRelease`, `retryRelease`);
  [`change_document.go`](../../../internal/lifecycle/ops/change_document.go)
  (`parseChangeDocument`);
  [`load.go`](../../../internal/release/load.go) (`checkManagerVersion`);
  [0057](../0057-desired-state-an-installation-pulls-and-applies-to-itself/design.md)
  (the document);
  [0068](../0068-a-desired-state-document-names-the-release-a-machine-installs/design.md)
  and
  [0070](../0070-a-desired-state-document-sets-how-often-a-machine-syncs-and-reports/design.md)
  (the same shape, for releases and intervals).
- **Discussion:** #930.

---

## 1. Summary

```yaml
manager:
  min_version: 0.32.0
release:
  version: 1.4.0
```

A machine on 0.32.0 or newer has nothing to do for `manager`, and applies the
document. One on an older morzer, with `sync.allow_manager` on, downloads
0.32.0, checks its signature, has it prove itself, swaps it in and ends the
cycle. The next sync runs on 0.32.0 and applies the whole document, the release
included. The row says which of these happened, so an authority can send the
next wave of machines or stop.

## 2. Motivation

An authority can name the release a machine installs, and not the morzer that
release needs. When a vendor raises `compatibility.min_manager_version`, each
machine on an older morzer refuses the release until somebody runs
`morzer self-update` there: one shell per machine, for the same step on each.

0046 kept unattended updates of morzer out because "a broken one would land on
every machine at once", and nothing described a morzer release's own risk. Both
halves have moved. An authority sequences machines in waves already, as it does
with releases, since each row reports `manager_version`. And §5.4 has the new
binary show, on the machine itself, that it reads what the old one left.

## 3. Current state

Verified against `main` at 12f49b9b:

- **`self-update` is an operator's command.** It verifies the archive against
  the embedded key, runs the new binary once with `version --json`, takes every
  installation's locks without waiting, and swaps with one rename, two on
  Windows (`selfUpdate`). A target that is not newer is never swapped. `--to`
  downloads from the release's own address and asks GitHub's API nothing
  (`Feed.Download`).
- **The locks are free when a cycle ends.** `listCycle` takes the deployment
  lock only inside `runChange` and the update it starts, so a self-update can
  take every installation's from within a cycle.
- **An unknown section refuses the document whole**, as `invalid`
  (`parseChangeDocument`; 0068 decision 36). So does a value only the named
  release declares, when that release could not be staged: it is
  `unmanageable`. A document written for a newer morzer therefore cannot be
  applied in part by an older one and finished later.
- **An older morzer already reads a newer manifest's floor.**
  `checkManagerVersion` reads `min_manager_version` leniently before the strict
  decode. #930 supposed it could not.
- **A document already applied is not fetched again.** `fetchDesiredState`
  answers `current` from the listing when the newest serial is the applied one,
  before it downloads, verifies or decrypts.
- **State is migrated in memory.** `Store.LoadInstallation` writes nothing, so
  a newer binary can read an installation's state without a copy of it. Once
  the newer one saves it in a newer schema, the older refuses it.
- **Who the scheduled sync runs as.** Root on Linux (a system unit with no
  `User=`) and on a Mac (a LaunchDaemon); SYSTEM on Windows. A rootless
  installation's units run as its user, and a binary root owns is not that
  user's to replace: `self-update` refuses (0046 decision 9).
- **A refused release was remembered past a self-update.** Fixed apart from
  this spec, in #931, which this design needs: without it the release stays
  refused on the new morzer until its channel moves.

## 4. Goals / Non-goals

**Goals**

- One signed document brings a machine to a morzer and then to a release that
  needs it, with no shell on the machine.
- An authority learns from the row that a machine is through, waiting or
  refused, and why.
- A new morzer that cannot carry on from this machine's state is not swapped in.

**Non-goals**

- **Going back.** State moves forward only, so an older morzer refuses what a
  newer one saved.
- **Following the newest release.** Machines in one wave would end on different
  versions, and a later wave on one the first never tried.
- **Ordering machines.** Each acts on its own document, as for releases (0068
  decision 22).
- **An operator's one-time trigger.** `morzer self-update` is that.

## 5. Design

### 5.1 The section

`manager` is a mapping with one key, `min_version`, a release version
(`0.32.0`). A prerelease, a missing key, another key or an empty section makes
the document invalid. It names no URL, digest or source.

It is read before the rest of the document, and leniently, as the manifest's
preamble is: a morzer that cannot parse a newer section still learns that it
must be updated first. Without that, the feature would stop working at the next
section a document gains.

### 5.2 The switch

`sync.allow_manager` is `off` or `on`, off by default, local, and never set by
a document. One binary serves every installation on the machine, so every
installation discovery finds must have it on; the refusal names those that do
not. An installation that does not sync says yes with the same setting. A
directory that cannot be read counts as not allowing it.

It needs no `policy.require_signature`: a morzer release is always verified
with the embedded key (0046 decision 6), whatever the installation's policy.

### 5.3 The cycle

1. Fetch, verify and decrypt the newest document, as today.
2. Read `manager` (§5.1). Absent, or satisfied by the running morzer: go on, as
   today, with the outcome `installed` recorded when the section is present.
3. Otherwise judge it, in this order: `not-allowed`; `dev-build`, for a morzer
   with no release version or built between two tags, whose version reads as
   older than the release it came after (`isUntaggedBuild`); `failed`, when this serial's attempt already
   failed.
4. Accepted: run the self-update with the target `min_version`, the proof of
   §5.4 between its `run` and `lock` steps.
5. Swapped: record `updated`, publish the row and end the cycle. The document
   is not applied and its serial not recorded, so the next sync, on the new
   morzer, reads it again and applies it whole.
6. Pending: record why, publish the row and end the cycle. Nothing else of the
   document is applied, at most until it expires (row 9), so nothing lands in
   the wrong order.
7. Refused: go on and apply the rest of the document on the running morzer. One
   it cannot parse is refused whole, as today.

The process that swaps the binary never applies the document. What it would
write, the old schema, is what the new one is about to migrate.

### 5.4 The proof

The old binary runs the new one, staged beside it and not yet swapped, as
`morzer manager-proof --json`, once, as the same user. It changes nothing and
takes no lock. For each installation on the machine it:

- loads the state, migrated in memory;
- loads the installed release's bundle and checks it as an operation does, where
  one is installed: an installation with none yet has nothing to load;
- for one that syncs, reaches its target, and fetches, verifies, decrypts and
  parses the newest document, whether or not it was applied already.

It does not judge the document's values against a release: the named one is not
staged yet, and only the new morzer may be able to stage it. It answers per
installation `ok`, `unreachable` or `failed` with a message. One `failed`
refuses the update; one `unreachable` leaves it pending, since the network says
nothing about the binary. It is bounded at 5 minutes; past that it `failed`.

The command is hidden, and its answer is a contract between two versions: an
older binary reads what a newer one writes. Fields are only added.

### 5.5 Outcomes

Installation state gains `sync.manager`, and the row the same without the
message:

| `state` | `class` or `cause` | Why |
| --- | --- | --- |
| `installed` | | the machine runs `min_version` or newer |
| `updated` | | the binary was swapped; the next sync applies the document |
| `pending` | `locked` | an operation held an installation's lock |
| `pending` | `unreachable` | the release, or a target the proof needs, could not be reached |
| `refused` | `not-allowed` | an installation on the machine has `sync.allow_manager` off |
| `refused` | `dev-build` | the running morzer is not a release, and its version reads as older than `min_version` |
| `refused` | `not-writable` | the user the sync runs as cannot replace the binary |
| `refused` | `not-published` | that version has no archive for this platform |
| `refused` | `bad-signature` | the download did not verify |
| `refused` | `proof` | the new binary did not run, or could not carry on from this machine's state |
| `refused` | `failed` | the swap failed |

A pending update is tried at every tick while its document has not expired, and
an `updated` one has its document read at the next. Both on a tick that would
otherwise skip the target: `syncCycle` skips the listing while the hint is
unchanged, and `gitCycle` the read while the ref is, so each reads on while
`sync.manager` is `pending` or `updated`, as `mustReadAgain` does for a pending
release. A
refused one is not tried again under its serial; a newer document is a new
decision, as for a release (0068 decision 9).

### 5.6 Alternatives considered

- **Read `min_manager_version` from the staged release, with no field.** It
  can be read (§3), and saves a line. The authority would no longer choose the
  version, could not update morzer without a release, and the machine would
  have to download a bundle it cannot use to learn that it cannot.
- **Apply the rest of the document first, then update.** This is #930's rule 5.
  A document with a value only the new release declares is refused whole on the
  old morzer (§3), and one applied is not read again, so the proof would have
  nothing to verify.
- **Swap back when the next sync fails.** Once the new morzer has saved state
  in a newer schema, the old one refuses it, and the machine is worse off.

## 6. Tests

- The order: a document with a value only the new release declares ends with
  the release installed after two cycles, and with nothing applied after one.
- Each class and cause of §5.5, with the binary unchanged for every one but
  `updated`.
- While the update is pending, no value of the document is applied; once it
  expires, nothing is.
- The lenient read: a document with a section this morzer does not know is
  accepted for `manager`, and refused whole once `manager` is refused.
- The proof: a binary that cannot read the state, one that hangs, one that
  answers with fields the old one does not know, and one that writes nothing
  under the root.
- With an unchanged hint, and with an unchanged git ref: a pending update is
  tried again, and the document is applied after the swap.
- An installation with no release yet passes the proof, and a build between two
  tags is refused as `dev-build` for the release it came after, and is
  `installed` for an older one.
- Two installations, one without the switch, one with another authority.
- On each system, a scheduled sync that replaces the binary it runs from.

Not tested: a published morzer that passes the proof and cannot sync. §8
accepts it.

## 7. Out of scope

- **Rolling morzer back** (§4).
- **An upper bound**, such as `max_version`. No authority has asked to hold
  morzer back, and an operator's own `self-update` would have to obey it.

## 8. Risks

- **A morzer that passes the proof and still cannot sync** puts the machine out
  of the authority's reach, and needs a shell. The proof and waves make it
  unlikely; nothing rules it out.
- **A compromised authority key** can move machines to any newer published
  morzer, on machines that allow it. It cannot choose what that binary holds.
- **Each machine needs one last update by hand**, to the release that ships
  this: an older one refuses a document with `manager` whole. An authority
  leaves the section out until the row's `manager_version` reads it.
- **A blocked download holds the document up** while the update is pending
  (row 9). An authority that cannot wait publishes one without `manager`.

## 9. Decisions

The decision rows are in [decisions.yaml](decisions.yaml).

## 10. Phasing

- **P1 — the proof.** The hidden command and its answer. Nothing calls it yet:
  a P2 machine only updates forward, to releases that all answer it.
- **P2 — the section, the switch and the cycle**, with the outcomes in state
  and in the row, the docs, and 0046 decision 10 amended. Needs #931.
