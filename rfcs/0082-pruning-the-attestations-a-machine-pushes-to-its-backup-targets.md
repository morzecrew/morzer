# RFC 0082 — Pruning the attestations a machine pushes to its backup targets

- **Status:** ✅ Complete — P1 shipped in #593, and P2 and P3 in #612.
  Proposed 2026-12-05 for #567 and ruled by the author the same day:
  decisions 5, 9, 12, 14 and 16, each its lean. Decisions 24 to 38 record
  what the builds and #612's review added, from
  [logs/rfc-0082.md](../logs/rfc-0082.md), accepted by the author in #595 and
  #615. Decisions 39 to 41 record what #703 changed for #701, from
  [logs/issue-701.md](../logs/issue-701.md), accepted by the author in #705.
  Decision 42 records what #716 changed for #710, from
  [logs/issue-710.md](../logs/issue-710.md), accepted by the author in
  #730. Decisions 43 to 46 record what #739 changed for #727 and for
  #721's third part, from [logs/issue-727.md](../logs/issue-727.md) and
  [logs/issue-721-prune-listing.md](../logs/issue-721-prune-listing.md),
  and decisions 47 to 52 what #736 changed for #719, from
  [logs/issue-719.md](../logs/issue-719.md), all accepted by the author
  in #740.
  Decisions 53 to 57 record what #742 changed for #720 and #721's second
  part, from [logs/issue-720.md](../logs/issue-720.md), accepted by the
  author in #745. Decisions 58 and 59 record what #746 changed for
  #720, from [logs/issue-720-followups.md](../logs/issue-720-followups.md),
  accepted by the author in #750.
  Decision 18 stays `OPEN` for spike S1, which gates nothing: the build
  lists `attestations/` recursively, as the row leans, and S1's outcome is a
  follow-up if it says so.
- **Scope:** Bounds the signed statements a machine pushes to its backup
  targets, which nothing removes today. It covers a key prefix per
  installation, so a machine can list and delete its own statements and
  nothing else; how a machine proves which of the old flat keys are its own,
  and how long it reads them; a remote bound, its unit and its setting; which
  side decides that a statement is missing from a target, so a statement the
  machine pruned there is not sent back; what a target keeps past the bound;
  the order and failure semantics of a removal; what it costs per push; the
  fleet row's report of both bounds; `doctor`; and the role table and example
  S3 policy. **Contract changes:** where a statement lands on a target
  (`attestations/<product>/<installation-id>/`); a setting,
  `retention.attestations_remote`, and an installation schema bump for it; a
  `backup.attestations` object in the fleet row at the next fleet schema; a
  target marked prefix-only (RFC 0062) no longer lists the shared
  `attestations/`. The statement format, its predicate, the target port and
  the adapters are unchanged: `ObjectStore` already lists and deletes.
  **Out of scope:** a desired-state document setting either bound (decision
  16); removing flat keys a machine cannot name; an age as the bound; fetching
  a target's copies to verify them; the authority pruning anything.
- **Related:** [`internal/lifecycle/ops/attest_push.go`](../internal/lifecycle/ops/attest_push.go)
  (`attestationPrefix`, `pushOne`, `objectKeyFor`, `attestationPushState`,
  `AttestPush`); [`internal/lifecycle/ops/attest_prune.go`](../internal/lifecycle/ops/attest_prune.go)
  (`pruneStatements`, `oldestFirst`, `statementsToKeep`, `removeStatement`);
  [`internal/lifecycle/ops/attest.go`](../internal/lifecycle/ops/attest.go)
  (`emitAttestation`, `lockAttestations`);
  [`internal/lifecycle/ops/doctor.go`](../internal/lifecycle/ops/doctor.go)
  (`checkAttestationsPushed`);
  [`internal/lifecycle/ops/settings.go`](../internal/lifecycle/ops/settings.go)
  (`retention.attestations`, `retentionCount`);
  [`internal/domain/fleet.go`](../internal/domain/fleet.go) (`FleetBackup`,
  `fleetSchemaFields`, `InSchema`);
  [`internal/domain/backuptarget.go`](../internal/domain/backuptarget.go)
  (`BackupPrefix`, `isPathSegment`);
  [`internal/ports/target.go`](../internal/ports/target.go) (`ObjectStore`);
  [`internal/adapters/target/blob/blob.go`](../internal/adapters/target/blob/blob.go)
  (`Push`, `Remove`); [`internal/adapters/target/blob/object.go`](../internal/adapters/target/blob/object.go);
  [`internal/adapters/target/s3/s3.go`](../internal/adapters/target/s3/s3.go)
  (`Keys`, `Delete`);
  [`pages/docs/reference/objects-on-a-target.md`](../pages/docs/reference/objects-on-a-target.md);
  [`pages/docs/reference/attestations.md`](../pages/docs/reference/attestations.md);
  [0025](0025-attesting-an-installation.md) (the statements; decisions 5 and
  6, both `LOCKED`); [0049](0049-pruning-the-attestations-a-machine-keeps.md)
  (local retention; decision 3, which this supersedes);
  [0062](0062-backups-of-each-installation-under-a-prefix-of-its-own.md)
  (the same move for backups, `prefix_only`, and decision 35);
  [0061](0061-backup-state-a-fleet-can-see.md) (the row's `backup` block;
  decision 5, `LOCKED`); [0026](0026-fleet-as-a-read-model.md) (the fleet row;
  decision 8, `LOCKED`); [0057](0057-desired-state-an-installation-pulls-and-applies-to-itself.md)
  (decision 5, `LOCKED`); [0070](0070-a-desired-state-document-sets-how-often-a-machine-syncs-and-reports.md)
  (bounds a machine sets on a document's values);
  [0077](0077-secret-state-and-recovery-keys-on-hybrid-post-quantum-age-recipients.md)
  (row 18, which also claims the next fleet schema);
  [0078](0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations.md)
  (decision 8, a `.sigs` file beside each statement);
  [logs/issue-551.md](../logs/issue-551.md) (#563: a machine writes its row in
  the schema its authority reads).
- **Discussion:** #567.
- **Origin:** dotdash, whose manager runs a fleet of servers, relays and probe
  machines that all push to one target, on a store that cannot scope a
  lifecycle rule to a prefix.

---

## 1. Summary

Each installation's statements go under a prefix of their own, the shape
`backups/`, `state/` and `fleet/` already have:

```text
attestations/<product>/<installation-id>/<operation-id>.json
attestations/<product>/<installation-id>/<operation-id>.json.minisig
```

An operator sets `retention.attestations_remote=<n>`, and after each
operation pushes its statement, the machine removes from each target its own
oldest statements past that count, signature first. The newest successful
statement stays, and so does everything newer than it. Unset, nothing is
removed, as today.

The remote bound also decides what counts as missing from a target. A
statement older than the newest `n` is retired from that target: the machine
does not push it there again, does not keep it locally on that target's
account, and `doctor` does not report it. That ends the fight #567 describes,
in which a statement a store expired came back with the next `attest push`.

Statements older managers wrote at the flat `attestations/` are still read,
and pruned where this installation's journal names them, until the operator
marks the target prefix-only. A credential limited to the installation's
prefixes can then push, list and prune its statements, which RFC 0062
decision 35 says it cannot today. The fleet row reports both bounds, so an
authority can find a machine whose statements pile up. A desired-state
document sets neither.

## 2. Motivation

Every lifecycle operation files a statement (RFC 0025 §4.1), and
`emitAttestation` pushes it to every backup target
(`attest.go:50-61`). No command deletes one from a target. RFC 0049 decision 3
left them there on purpose, and the reference page tells the operator to
"bound it with the storage's own lifecycle rules" (`attestations.md:369-370`).
#567 gives three reasons that answer is not enough.

- **The prefix grows without bound.** A machine whose facts are refreshed
  before every hourly fleet publish files at least 24 statements a day, plus
  syncs, backups and updates: about 50, each a statement and a signature. A
  fleet of ten writes about 1,000 objects a day into one prefix, 60,000 after
  two months, and it never stops.
- **Many stores cannot scope a lifecycle rule to a prefix.** Some have no
  lifecycle rules, others only bucket-wide ones. A bucket-wide expiry would
  take the backups, desired state and fleet rows that share the target.
- **Where a prefix rule exists, it fights local retention.** RFC 0049 keeps
  any statement a target lacks (`attest_prune.go:134-151`), and `attest push`
  sends everything a target lacks (`attest_push.go:243-262`). A statement the
  store expired while the machine still holds it is sent again. The operator
  has to keep `retention.attestations` shorter than the store's window by
  hand, and nothing reports either value.

The listing is a cost of its own. Every reader of what a target holds lists
the whole shared `attestations/` (`attest_push.go:301`), so with 60,000 keys
it is 60 requests on S3, which returns at most 1,000 keys a page. A machine
with `retention.attestations` set pays it on every operation once it is past
its count, because the prune asks which statements have left
(`attest_prune.go:44`, `:134`).

The shared prefix also blocks least privilege. RFC 0062 decision 35 records
that a machine's credential needs `PutObject` on `attestations/`, "which
every installation shares and which cannot be narrowed to one", and the
example policy says that with it "the machine can overwrite any
installation's statement" (`objects-on-a-target.md:248-251`). Granting
delete there to let a machine prune would let it delete every neighbour's
record.

## 3. Current state

Verified against `9cac6fdc`.

### 3.1 How a statement leaves the machine

- `fileAttestation` writes `<VarDir>/attestations/<operation-id>.json`, then
  its `.minisig` when the machine can sign, under the `attestations` lock
  (`attest.go:69-130`, `lockAttestations` at `:240`, a 30-second wait at
  `:235`). Operation ids are `op_` and a ULID.
- `emitAttestation` then calls `pushStatement`, which resolves the targets and
  puts the pair on each, and `pruneStatements` (`attest.go:50-61`). A failed
  push warns and never fails the operation (RFC 0025 decision 6, `LOCKED`;
  `attest_push.go:62-74`). This path lists nothing.
- `pushOne` writes the statement, then the signature: "a transfer interrupted
  between the two leaves a statement somebody can read and cannot check, which
  is honest, rather than a signature over bytes that are not there"
  (`attest_push.go:76-106`). The key is `attestations/` and the file's base
  name, the same for every installation (`attest_push.go:45`, `:112-114`).
- `attestationPushState` lists `attestations/` on each target and counts a
  local statement as missing when the target lacks its document, or its
  signature while the machine holds one (`attest_push.go:269-335`). A target
  whose listing fails reports an error, and nothing about what it holds.
  `AttestPush` sends what is missing (`:201-266`); `doctor`'s
  `backup.attestations-pushed` reports it (`doctor.go:744`).

### 3.2 What prunes, and what does not

- `retention.attestations` is a count, at least 1, recorded as
  `policy.retain_attestations`, and unset keeps everything
  (`settings.go:453-467`, `installation.go:861-863`). It was installation
  schema 17; the schema is 28 now (`installation.go:151`).
- `pruneStatements` orders the local statements as `attest verify` does, by
  the operation's start and then its id, an unreadable statement first
  (`attest_prune.go:83-109`, RFC 0049 decision 11). It keeps every statement
  any target is missing, all of them when a target cannot be listed, and the
  newest successful one (`statementsToKeep`, `:115-153`), and removes only a
  prefix, stopping at the first it keeps (`:51-64`). Each goes signature first
  (`removeStatement`, `:158-165`, RFC 0049 decision 8).
- Nothing removes a statement from a target. No reader reads one back from a
  target either: `attest verify` reads the local directory, or a path given
  (`objects-on-a-target.md:71-74`).

### 3.3 What a target can list and delete

- A backup target is `file://`, `ssh://` or `s3://`. The registry refuses a
  backup target that cannot also hold objects, and a git repository holds
  objects and never backups (`registry.go:157-205`), so it is never an
  attestation target.
- `ports.ObjectStore` already has `ObjectKeys` and `DeleteObject`
  (`target.go:117-161`). `DeleteObject` on a key already absent is not an
  error, "a prune that stopped part way is run again" (`:150-153`). The three
  adapters share `blob/object.go`, which refuses a key that is empty, absolute,
  or holds `..` before it lists, reads or deletes (`object.go:30-44`,
  `:88-107`). `state publish` already prunes through `DeleteObject`
  (`ops/state.go:407-438`).
- **Listings are recursive and match by string.** S3 lists with
  `Recursive: true` and keeps keys that start with the prefix, iterating every
  page (`s3.go:394-423`); `file://` walks the whole target root and filters by
  `strings.HasPrefix` (`localdir.go:331-372`). So a listing of
  `attestations/demo/inst_X` also returns `attestations/demo/inst_X2/…`. The
  sync loop already handles it: it lists "without the trailing slash, which an
  object key may not end in, and filtered by the slashed prefix, so a
  neighbouring id that shares the characters is not read as this one's"
  (`ops/sync.go:513-517`).
- A listing that fails is an error, never a shorter list: S3 returns the
  first error its pages meet (`s3.go:405-407`).
- `BackupPrefix` refuses a product or installation id that is not one path
  segment, since "an imported installation keeps the id its export carried"
  (`backuptarget.go:205-224`, RFC 0062 decision 20).

### 3.4 How a pair is written and removed

Every pair on a target is written in one order and removed in the reverse:

| Object | Written | Removed |
| --- | --- | --- |
| A backup | components, then `backup.json` (`blob.go:146-158`) | `backup.json`, then the components (`blob.go:401-425`) |
| A desired-state document | `<serial>.age`, then `.minisig` (RFC 0057 decision 26) | `.minisig`, then `.age`: "each pair loses its signature first, so a pair half removed is not a document" (`ops/state.go:412`, `:428-433`) |
| A statement, locally | `.json`, then `.minisig` (`attest.go:124`, `:222`) | `.minisig`, then `.json` (`attest_prune.go:155-165`) |
| A statement, on a target | `.json`, then `.minisig` (`attest_push.go:87-105`) | never |

`backup.json` is unsigned. It is the object written last, the one whose
presence makes the rest a backup to every reader (`blob.go:7-13`), so it is
deleted first. For a statement the last write is its signature, which is what
makes the statement checkable, and the other two rows already delete it first.

### 3.5 The credential today

RFC 0062 marks a target `prefix_only` (`installation.go:806-810`), and no
backup reader lists its root. It "changes nothing but where backups are
read": the machine still writes every statement flat to it, and lists
`attestations/` (`objects-on-a-target.md:148-154`). The example machine policy grants
`s3:ListBucket` on the prefix `attestations` and `s3:PutObject` on
`attestations/*` (`objects-on-a-target.md:173-219`).

### 3.6 The fleet row and its schemas

`FleetSchemaVersion` is 7 (`fleet.go:49`). The `backup` block carries counts,
times and booleans only (`fleet.go:396-440`, RFC 0061 decision 5, `LOCKED`).
Since #563, each schema from 7 on lists its fields in `fleetSchemaFields`,
each saying whether a value in it needs that schema (`fleet.go:555-598`). A
machine writes its row in the schema its authority's document states when
nothing in the row needs a newer one (`InSchema`, `:613-640`;
`NewFleetRow`, `:550`); `state publish` stamps that schema only for a row
from a manager later than 0.22.0 ([logs/issue-551.md](../logs/issue-551.md)).
Rows are decoded with `json.Unmarshal` and refused whole above the reader's
schema (`fleet_list.go:670-680`, `fleet.go:838-845`). RFC 0077 row 18 also
defines a next schema, in its P1.

### 3.7 What a document may set

`ManageableSettings` is `installation.domains` and `installation.profile`;
"trust, update, sync, policy, recipients and targets are never among them"
(`domain/sync.go:642-648`). That is RFC 0057 decision 5 (`LOCKED`). RFC 0068 and RFC
0070 each amended it with a `LOCKED` row of their own, for `release` and for
three intervals held within bounds the machine sets.

### 3.8 The journal

The operation journal is append-only and never compacted. `Operations` reads
every record, and caps them only when given a `Limit`
(`infra/state/state.go:647-690`, `ports/state.go:77-78`). The
unfinished-operation gate already reads every record before `apply`,
`update`, `rollback`, `stop`, `restart`, a task and a key rotation
(`apply.go:1502`, `infra/state/state.go:704-705`), so one more read in the
prune is no new kind of cost. Every statement is named by the id of
the operation record it attests.

## 4. Goals / Non-goals

**Goals**

- An operator bounds the statements each target holds, on a store with no
  lifecycle rules.
- A machine lists, counts and deletes only its own statements, and a
  credential limited to its own prefixes is enough.
- A statement removed from a target is not sent back to it, and the local
  prune is not held back by it.
- An upgrade re-pushes nothing and warns about nothing on a target not
  marked prefix-only, and on one already marked, needs one `attest push`.
- An authority can see what each machine keeps.

**Non-goals**

- **Moving or copying the flat keys.** A move on a target is a copy and a
  delete, needs delete rights on the shared prefix, and a failure between the
  two strands a statement (RFC 0062's non-goal, for the same reason).
- **Removing a flat key the machine cannot prove is its own.** That would
  need reading every statement on a shared prefix.
- **Pruning by the authority.** It never touches attestations; they are each
  machine's record (#567).
- **Changing the statement, its predicate or its signature.**
- **Verifying a target's copies.** RFC 0025's remaining gap.

## 5. Design

### 5.1 The layout

A statement and every file beside it go under the installation's prefix:

```text
attestations/<product>/<installation-id>/<operation-id>.json
attestations/<product>/<installation-id>/<operation-id>.json.minisig
attestations/<product>/<installation-id>/<operation-id>.json.sigs     (RFC 0078, when built)
```

The prefix is built as `BackupPrefix` builds its own: a product or id that is
not one path segment is refused before any key is built from it. New
statements go there only, never to the flat `attestations/` as well: a
second copy would double the objects this RFC exists to bound (decision 1).

A file beside a statement is a *companion*: any key that is the statement's
key, a dot, and more. The prune treats them as one statement, so RFC 0078's
`.sigs` needs nothing here.

### 5.2 Which keys are this installation's

The machine reads two shapes as its own, and nothing else (decision 2):

1. **Under its prefix:** keys exactly one level below
   `attestations/<product>/<installation-id>/`. The listing asks for the
   prefix without a slash and keeps only keys that start with it plus `/`, as
   the sync loop does, since every adapter matches by string (§3.3). A key
   deeper than one level, or one that is neither a statement nor a companion,
   is left alone.
2. **Flat:** a key `attestations/<name>.json`, exactly one level below
   `attestations/`, whose `<name>` is the id of an operation in this
   installation's journal or of a statement in its directory, and the
   companions of that key.

The flat proof needs no read of any target object (decision 3). A name the
journal holds was minted by this installation, so the key is at a name it
minted. A neighbour able to write the shared prefix could have overwritten
the bytes there, as it can today, and removing them removes nothing of the
neighbour's. Reading each flat statement for its installation id would cost a
request per key, from every machine, on a prefix the whole fleet shares, and
would need `GetObject` on it, which the narrowed policy never grants. The
journal is read whole, with no `Limit` (§3.8): a capped read would make the
oldest flat keys look like somebody else's and stop pruning them, silently.

Flat keys the machine cannot name are never read, counted or removed. They
are the predecessor's, on a machine rebuilt with `installation import`, whose
journal starts empty, and anything another installation wrote. The docs show
the operator how to remove them once with the store's own tools.

Names read off a listing are chosen by whoever can write the prefix. They are
compared with names the machine minted and otherwise ignored: never rendered,
never parsed for anything but that comparison and the companion suffix, and
every delete goes through the key guard in `blob/object.go` (decision 22).

### 5.3 Reading both layouts, and when the flat one stops

On a target **not** marked prefix-only, the machine lists `attestations/`
once, recursively. That one listing holds both shapes, since the prefix is
inside it, and it is the listing every reader makes today. On a target marked
prefix-only, it lists only `attestations/<product>/<installation-id>`, and
flat keys there are neither read nor removed (decision 4).

The raw listing is a superset, every installation's keys in both layouts. It
is filtered once, by §5.2, into this installation's statements on that
target, and every consumer reads only the filtered set: the push state, the
local prune, the remote prune and `doctor`.

A statement counts as on a target in either layout, once, as RFC 0062
decision 11 counts a backup in both layouts. So on the first operation after
the upgrade, on a target not marked prefix-only, every statement an older
manager pushed flat is already there, nothing is re-pushed, and `doctor` warns
about nothing. The prune removes a statement from both layouts when it removes
it.

A target **already** marked prefix-only when P1 lands is the exception
(decision 23). Today's managers push every statement flat, to every target,
prefix-only or not (§3.5), and P1 no longer lists the flat prefix there. So
the statements the machine still holds count as missing under its prefix:
`doctor` reports them, the local prune keeps them, and one `attest push`,
once the credential can list the prefix (§9), copies them under it. The
changelog and the upgrade page say to run it. The flat copies stay where they
are, never read or removed by the machine, as RFC 0062 decision 2 leaves old
backups; the credential the docs
gave such a target never had delete on `attestations/` anyway
(`objects-on-a-target.md:213-218`), and the operator removes them with the
store's tools. Listing the flat prefix on a prefix-only target as well would
avoid the copy, at the price prefix-only exists to stop paying: a recursive
listing of every installation's statements on every operation, or with a
narrowed credential a refused request on every operation.

Flat reading ends on a target when its operator marks it prefix-only. RFC
0062 §9 already tells operators to mark a target once its old-layout backups
have aged out, and with a remote bound set, an installation's flat statements
are its oldest, so they go first; `doctor` says when none is left (§5.10). No
release ends flat reading for everybody: on a target not marked, the listing
is the one every reader makes today, so continuing costs nothing new, and
ending it by release would strand statements the machine still counts. No
state records it either: a per-target "no flat statements left" mark would be
new state, which RFC 0026 decision 8 (`LOCKED`) keeps out, and the
prefix-only flag already says it.

This extends `prefix_only` from backups to attestations, and refines RFC 0062
decision 3: a prefix-only target is read only under the installation's
prefixes, for both.

### 5.4 The setting

```console
$ morzer config set retention.attestations_remote=500
$ morzer config unset retention.attestations_remote
```

A count, at least 1, read by `retentionCount` like `retention.attestations`,
and recorded as `policy.retain_attestations_remote` (decisions 5, 6). It
counts this installation's statements on each target, by name, once each,
across both layouts. Unset, nothing is removed from any target. There is no
default, for RFC 0049 decision 2's reason: an upgrade must not start deleting
an audit record nobody asked to delete. It is the installation's setting
only, with no manifest field (RFC 0049 decision 6), one value for every
target, and the installation schema moves to 29, or the next free, as every
field added to the state has moved it.

A count rather than an age (decision 5). A count bounds exactly what #567
wants bounded, the objects on the target and so what each listing costs. An
age does not bound a machine that operates often: a reconcile loop filing a
statement a minute would hold 1,440 a day under any window. A count is also
the unit `retention.attestations` uses, so the row can compare the two.

### 5.5 Which side decides: a target's window

Each bound decides its own side. The local bound decides what the machine
keeps; the remote bound decides what each target keeps; and **a statement is
missing from a target only when the remote bound says the target should hold
it** (decision 8).

For a target T with the bound R:

1. Take every statement the machine knows of for T: those in its directory,
   and its statements on T in both layouts (§5.2), by name, once each.
2. Order them as `attest verify` does: the operation's start, then the id
   (decision 7). A statement held locally gives its own start. A key on T the
   machine no longer holds takes its start from the journal. A key the machine
   cannot place sorts oldest, as an unreadable statement already does (RFC
   0049 decision 11).
3. T's **window** is the newest R. T **keeps** the window and the newest
   successful statement (§5.6), whose outcome is the statement's own or, for a
   key the machine no longer holds, the journal's, and, because only a prefix is ever removed,
   every statement newer than the oldest it keeps. Call that run T's
   *expected* set.
4. A local statement is **missing** from T when it is in T's expected set
   and T lacks its document, or its signature while the machine holds one: the
   rule of §3.1, now inside the expected set. A local statement older than
   the expected set is **retired** from T.

A retired statement is not pushed to T by `attest push`, does not hold the
local prune back on T's account, and is not counted by `doctor`. `attest
push`'s summary keeps its shape, and a run that left retired statements
unsent says how many in a clause after it; `--json` gains `retired` per
target. With R unset, the window is everything and every rule above is
today's.

An example, with R = 3 and `retention.attestations` = 3. The machine holds
`f g h`, T holds `c d e f g h`. T's window is `f g h`, so the prune removes `c
d e` from T. The next operation files `i`: T's window is `g h i`, so `f` goes
from T, and `f` is retired from T, so the local prune may remove it too.
Nothing comes back.

Consequences, stated rather than discovered:

- **Raising R** makes statements the machine still holds expected again, so
  `doctor` reports them and `attest push` sends them. **Unsetting R** makes
  every local statement expected, as today.
- **A statement older than every target's window is not sent**, even when it
  never reached one: after a target was unreachable for longer than R
  operations, the oldest statements it missed are retired without being
  pushed, and the local prune may then remove them. Pushing them would only
  have had the next prune remove them. RFC 0049's goal that "no statement is
  removed while it is the only copy of itself" now reads: while a target is
  expected to hold it.
- **A store's own lifecycle rule shorter than the window** still fights, as
  #567 describes, since the machine expects what the rule removed. The docs
  say to use the bound instead, or a rule longer than the window.

### 5.6 What a target keeps past its window

Only the newest successful statement, and with it every statement newer than
it (decision 9). The same rule as locally (RFC 0049 decision 4): a run of
failed operations longer than R would otherwise leave a target with no record
of what was last deployed successfully, which is what a rebuild or an auditor
reaches for once the machine is gone. What it costs is bounded by the
failures since the last success.

Nothing else is kept. The fleet row's `last_operation` names the newest
statement, which every window holds. A desired-state document names no
statement; a sync's statement names its document (RFC 0025 decision 11). The
newest statement of each kind is not kept: a `restore` run once years ago
would then be held for ever, the bound would stop meaning a number an
operator can predict (RFC 0049 §5.6), and an auditor verifying a chain needs
an unbroken run, not a sample.

### 5.7 The prune

**When.** In the emission path, after the push and in the same pass as the
local prune, under the `attestations` lock with its 30-second wait (RFC 0049
decisions 10 and 12). One listing per target serves the push state, the local
prune and the remote prune. The remote prune runs on every operation while R
is set, since each operation adds a statement. Not in `attest push`, which
closes gaps and removes nothing, and not in `installation remove`, whose
statement is the last record of an installation and is pushed with targets
resolved before its secrets go (RFC 0034 §5.4) (decision 11).

**What.** For each target the machine could list, the statements outside its
expected set, oldest first. For each, every companion, then the statement,
in both layouts, so an interrupted prune leaves an unsigned statement, as a
transfer interrupted between the two writes does, and never a signature over
nothing (§3.4; decision 10). The next prune removes that statement, which is
outside the expected set and so not missing. A target whose listing failed is
not pruned.

**When a delete fails or is refused.** No probe first: there is no read-only
way to ask a store whether a delete would be allowed, and a probe delete is a
write. The first failed delete on a target ends that target's prune for this
run. It warns once, naming the target, `retention.attestations_remote`, and
the store's words, and the other targets carry on. The operation never fails:
RFC 0025 decision 6 (`LOCKED`). The next operation starts again from the
oldest. A credential that refuses deletes costs one request per target per
operation, and a warning each time, which stops when the operator grants
delete on the prefix or unsets the bound; both are named in the hint
(decision 12). Adapters report a refusal and an unreachable store alike (RFC
0062 decision 26), so the message is the store's.

**Listing consistency** needs no measurement, because every inconsistency
errs toward keeping (decision 13). A listing that misses a key the machine
wrote makes it push again, an idempotent overwrite, or keep more locally. A
listing that still shows a key already deleted makes it delete again, which is
not an error (`target.go:150-153`). Neither can move the window back: the
window is the newest names the machine knows, and the newest are always in its
own directory or its journal. A listing that fails is an error and never a
short list (§3.3). Nothing here caps a listing; a cap added later would have
to fail, not truncate, since the push state infers absence from what came
back.

### 5.8 What it costs

Per operation, per target, with R set:

| Request | Count |
| --- | --- |
| Listing | 1, which is ⌈keys ÷ 1,000⌉ requests on S3 |
| PUT | 2: the statement and its signature (3 with RFC 0078's `.sigs`) |
| DELETE | 2 in steady state, one statement past R (3 with `.sigs`) |

On a **prefix-only** target the listing holds about 2 × (R + the statements
held back by §5.6) keys, so R up to about 499 is one request per operation.
On a target **not** marked, it is the whole `attestations/`: every
installation's statements in both layouts. dotdash's ten machines at R = 500
hold about 10,000 keys, 10 requests per operation, plus the flat keys still
there. A machine with `retention.attestations` set makes that listing on
every operation today, unbounded; with the fleet pruning, it shrinks to what
the bounds allow.
On `file://`, every listing walks the whole target, backups included
(`localdir.go:331-372`); RFC 0062 decision 22 measured 26 ms for 12,000
objects. S3 has not been measured, and spike S1 does (decision 18).

No batched delete. S3's DeleteObjects would make the two requests one, behind
a port method each adapter would need. It is §8's, if S1 shows the deletes
matter.

### 5.9 The fleet row

The `backup` block gains one object (decision 14):

```json
"backup": {
  "targets": 2,
  "last_at": "2026-12-05T10:00:00Z",
  "pushed_at": "2026-12-05T10:00:00Z",
  "attestations": { "kept": 500, "kept_remote": null }
}
```

`kept` is `retention.attestations`, `kept_remote` is
`retention.attestations_remote`, each the count or `null` when unset, which
keeps everything. The object is absent from a row of an older manager, or one
written in an older schema. An object rather than #567's flat
`attestations_kept` and `attestations_kept_remote`: the row is Go's JSON with
`omitempty`, so a flat field can be absent or `null` but not both without a
marshaller of its own, and the reader needs all three states. Counts only,
under RFC 0061 decision 5 (`LOCKED`): never a target, and never how many
statements are held.

The object raises the fleet schema to the next free, 8 unless RFC 0077's P1
takes it first (decision 15). Its entry in `fleetSchemaFields` is
`backup.attestations` with `needs: false`, so a machine whose authority states
7 writes a schema 7 row without the object, as a schema 7 manager did, and
the object never forces an authority to upgrade. An authority that reads the
new schema stamps it, and gets the object. One that states nothing, from
before #563, gets the machine's newest schema and refuses it by version, as
it refuses any newer row (RFC 0061 decision 4): #563's rule, unchanged. The
values come from the installation's policy, as `doctor` and `sync status`
need of a row they judge from the installation alone (`fleet.go:570-573`).

### 5.10 `doctor`

- **`backup.attestations-pushed`** counts, per target, only statements in its
  expected set, so nothing the bound retired is reported as having not left
  the machine. Its message names `retention.attestations_remote` when it is
  set.
- **A new check, `backup.attestations-retained`.** Per target, how many of
  this installation's statements it holds, and the bound. It **warns** when
  the prune would remove any, which means the last prune failed or was
  refused, or no operation has run since the bound was lowered; the hint
  names delete on the installation's prefix, and that the next operation
  prunes. On a target not marked prefix-only it reports, as information, how
  many of this installation's statements are still flat, and once there are
  none, that flat reading can end with `--prefix-only` when the old-layout
  backups have aged out too. With R unset it is OK, with the count. Read-only:
  it compares what is there with what the bound allows, an outcome rather
  than whether a setting is set, and never probes or deletes (decision 17).

### 5.11 The role table and the example policy

On `objects-on-a-target.md`, the attestations row of the role table becomes:

| Object | The machine | The authority |
| --- | --- | --- |
| Attestations | writes its own under `attestations/<product>/<installation-id>/`; lists that prefix, or `attestations/` on a target not marked prefix-only; deletes its own past `retention.attestations_remote`, flat ones only where its journal names them | never touches them |

The example machine policy narrows to the installation (decision 19):

```json
{
  "Sid": "List",
  "Effect": "Allow",
  "Action": "s3:ListBucket",
  "Resource": "arn:aws:s3:::acme-fleet",
  "Condition": {
    "StringLike": {
      "s3:prefix": [
        "backups/demo/inst_01M72B61SSWFT54B6KTJC26YD0",
        "backups/demo/inst_01M72B61SSWFT54B6KTJC26YD0/*",
        "state/demo/inst_01M72B61SSWFT54B6KTJC26YD0",
        "attestations/demo/inst_01M72B61SSWFT54B6KTJC26YD0"
      ]
    }
  }
},
{
  "Sid": "Attestations",
  "Effect": "Allow",
  "Action": ["s3:PutObject", "s3:DeleteObject"],
  "Resource": "arn:aws:s3:::acme-fleet/attestations/demo/inst_01M72B61SSWFT54B6KTJC26YD0/*"
}
```

`s3:DeleteObject` is the remote prune alone; without it, leave the bound
unset. The bullet saying the statement "cannot be narrowed to one
installation" goes. With this policy the target must be prefix-only, which it
already is for the backups. The authority's policy is unchanged.

### 5.12 What a desired-state document sets

Neither bound (decision 16). RFC 0057 decision 5 (`LOCKED`) keeps `policy`
out of a document's reach, and this RFC leaves it there:

- The statements record what an authority's documents made a machine do
  (RFC 0025 decision 11). An authority that sets how long they are kept bounds
  the record of its own instructions, which is #567's own rejected
  alternative from another side: "the authority never touches attestations,
  and it shouldn't".
- Retention is set once per kind of machine, at install or take-over, where
  dotdash already sets things, unlike an interval an incident changes, which
  is what RFC 0070 was for.
- The row (§5.9) already lets an authority find each machine that keeps its
  statements unbounded, and the operator who can reach it sets the bound.

What would reopen it: an authority with machines its operators cannot reach
to set it. It would then be built as RFC 0070 was: a `retention` section,
off unless a local switch allows it, held at or above a floor the machine
sets for each bound, never able to unset a bound, amending RFC 0057 decision
5 with a `LOCKED` row as RFC 0068 and RFC 0070 did.

### 5.13 Alternatives considered

- **A lifecycle rule on the store** (#567). Impossible on stores without
  prefix-scoped rules; a bucket-wide rule expires backups and desired state
  too; and where it works it fights local retention unless the operator keeps
  two windows apart by hand.
- **Pruning from the authority** (#567). The authority never touches
  attestations; they are each machine's record, and the authority would need
  delete on every installation's prefix.
- **`retention.attestations` on every machine** (#567). It bounds the local
  directory only, and the target keeps everything.
- **Pruning the flat prefix without a layout change.** A machine cannot tell
  its own keys from a neighbour's without its journal, and could not be
  granted delete on its own alone, so every machine would hold a key that
  deletes the fleet's records.
- **Proving flat ownership by reading each statement.** A request per key per
  machine on a shared prefix, and `GetObject` there, which the narrowed
  policy never grants.
- **Writing new statements to both layouts during a window.** Doubles the
  objects this exists to bound, and the old layout was read only by the
  machine that wrote it.
- **Ending flat reading by release.** Strands statements the machine still
  counts, so local statements they cover would be pushed again under the
  prefix, and saves no listing, since a target not marked is listed whole
  either way.
- **The target decides what is missing by its own listing** (presence as
  today, R applied only by deleting). That is #567's fight, moved from the
  store to the machine: the next `attest push` sends back what the prune just
  removed.
- **One bound for both sides.** The machine and the target answer different
  questions, how long this disk keeps a record and how long the record
  outlives it, and RFC 0049 decision 3's reasoning about the target being the
  copy that survives the machine stands.

## 6. Tests

- **Layout.** A statement and its signature land under
  `attestations/<product>/<installation-id>/`, and nothing is written flat. A
  product or id that is not one path segment is refused before a key is
  built.
- **The neighbour whose id starts with ours.** With installations
  `inst_X` and `inst_X2` on one target (an imported id can be any segment), the
  prune of `inst_X` neither counts nor removes a key of `inst_X2`. Run against
  the `file://` and `s3://` adapters, since both match by string, as well as
  the fake object store, whose matching may differ.
- **The flat proof.** A flat key named by the journal counts as present and is
  pruned; one it does not name is never listed as this installation's, never
  counted, never removed. A journal longer than any cap: reading it with a
  `Limit` fails the test.
- **The upgrade.** On a target not marked prefix-only, statements pushed flat
  by an older manager count as on the target: the first operation after the
  upgrade pushes nothing but its own statement, and `doctor` reports nothing
  missing. On a target already marked, `doctor` reports the statements the
  machine holds as missing, one `attest push` copies them under the prefix,
  and a second reports nothing to push; the flat copies are untouched.
- **Prefix-only.** Only the installation's prefix is listed; a store refusing a
  listing of `attestations/` passes; flat keys there are untouched.
- **The window, on the second run.** With R below the count, the oldest leave
  the target, companions first. A second operation after that prune pushes
  nothing back, and the local prune is not held back by what was removed:
  the guard is reachable only on the second run, so the test runs two. `attest
  push` sends nothing retired and its summary says how many. Raising R makes
  the newly expected statements missing; unsetting it makes every local one
  expected.
- **What a target keeps.** The newest successful statement survives a run of
  failures longer than R, with everything newer; only a prefix is removed.
- **A refused delete.** A store refusing the first delete: that target's
  prune stops after one request, the warning names the target and the
  setting, the other target prunes, and the operation's result is success,
  asserted in that order. The next operation tries again.
- **An interrupted prune.** A statement whose signature is gone and which is
  outside the window is removed at the next prune, and never counted missing.
- **Order.** A key under the prefix whose id the journal does not hold sorts
  oldest, so one planted with a far-future id is removed first and pushes no
  real statement out of the window.
- **Unset.** Nothing is removed from any target.
- **The row.** The object carries a count and `null`; a machine whose authority
  states 7 writes 7 without it, one whose authority states the new schema
  writes it.
- **`doctor`.** `backup.attestations-retained` warns when a prune would remove
  something, reports flat statements as information, and is OK unset.

## 7. Docs

- `reference/objects-on-a-target.md`: the layout, the kinds table, the role
  table, the command tables (the statement each operation files; `attest
  push`, `doctor` and both prunes), "What prefix-only changes", and the
  example policy and its bullets, as §5.11.
- `reference/attestations.md`: "Getting them off the machine" with the new
  keys, and the paragraph saying the prefix is not per installation removed;
  "Keeping fewer of them" gains the remote bound, the window and what is
  never removed, replacing "The copies on the targets are never removed".
- `reference/backup-targets.md`: a prefix-only target covers attestations.
- `reference/fleet.md`: the backup block's `attestations`, and a row in the
  schema table: the new schema, needed for nothing, `backup.attestations` left
  out of an older row.
- `operating/changing-configuration.md`: `retention.attestations_remote`,
  beside `retention.attestations`.
- `operating/upgrading-the-manager.md` and the changelog: a credential that
  follows the old example policy on a prefix-only target needs
  `attestations/<product>/<installation-id>` added to its `List`, or `attest
  push` and `doctor` cannot list there; on a target already marked
  prefix-only, run `morzer attest push` once after upgrading (decision 23);
  how to remove the flat keys no machine reads.

## 8. Out of scope

- **A document setting either bound.** Decision 16; §5.12 says what would
  reopen it and how it would be built.
- **Removing flat keys no installation's journal names.** The operator's,
  once, with the store's tools. A command for it would need delete on the
  shared prefix, which is the credential this RFC removes.
- **An age as the bound, or an age beside the count.** Decision 5's
  alternative. Worth adding if an auditor's "keep a year" is asked for by an
  operator who cannot translate it into a count.
- **`morzer attest prune`.** RFC 0049 §8's, and the same for targets: worth it
  if operators set a bound and ask why nothing changed before the next
  operation.
- **Batched deletes.** A port method for S3's DeleteObjects, if S1 shows the
  per-operation deletes matter.
- **Fetching a target's copies for `attest verify`.** RFC 0025's gap; the
  per-installation prefix makes it simpler, since the copies are no longer
  mixed with the fleet's.
- **A target list for attestations of their own.** `attestations.md`'s "What
  this does not do yet".

## 9. Risks

- **An old policy on a prefix-only target stops listing after P1.** A
  credential granting `List` on `attestations` alone cannot list the new
  prefix. Its pushes still go, since `PutObject` on `attestations/*` covers
  them; the local prune keeps everything, as for any target it cannot list;
  `doctor` warns that it cannot tell. The changelog, the upgrade page and the
  error's hint name the line to add. Accepted: the failure keeps everything.
- **A target already prefix-only holds two copies** of each statement the
  machine still held at the upgrade, flat and under the prefix, once `attest
  push` has run (decision 23). Accepted: the copies are the same signed
  bytes, the count is bounded by the local directory, and only the operator's
  credential can remove the flat ones.
- **A statement older than every window is not sent** (§5.5). Accepted, and
  documented: it is what the bound says.
- **Two machines with one installation id**, a clone or a predecessor still
  running after an import, each read the other's statements as keys they
  cannot place, and prune them first. Accepted: such a pair is already
  broken, and the oldest go first either way.
- **A manager moved back after P1** pushes its local statements flat again.
  Harmless duplicates, which the newer manager counts once. After P2 the
  installation schema refuses an older manager anyway.
- **A warning on every operation while deletes are refused.** Accepted: it is
  the bound not being applied, and one of two settings ends it.
- **A target not marked prefix-only lists the whole shared prefix** on every
  operation with R set. It is today's listing, and it shrinks as the fleet
  prunes; S1 measures it.
- **RFC 0077's P1 may define the next fleet schema first.** Whichever lands
  second takes the number after, and adds its own entry to
  `fleetSchemaFields`.
- **Read as "the target keeps everything".** The reference page says so
  today; P2 rewrites that section, not just appends to it.

## 10. Unresolved questions

Decision 18, the listing on a target not marked prefix-only, waits for spike
S1's measurement. Decisions 5, 9, 12, 14 and 16 were `OPEN` and are ruled as
leaned; none rests on a measurement, and none contradicts a `LOCKED` row here
or in another RFC. None blocks P1.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `LOCKED` | **The layout.** A statement and its companions go under `attestations/<product>/<installation-id>/<operation-id>.json`, the shape `backups/`, `state/` and `fleet/` have; a product or id that is not one path segment is refused, as `BackupPrefix` refuses one (`backuptarget.go:205-224`). New statements go there only, never flat as well. Locked because statements written under it are stored data every later manager reads and prunes, and the role table, the example policy and decision 2 rest on it: a second change is a third layout to read for ever. |
| 2 | `LOCKED` | **What the machine reads as its own, and may delete.** Keys exactly one level below its prefix, listed without the slash and filtered with it, since every adapter matches by string (§3.3); and flat keys exactly one level below `attestations/` whose name is an operation id in its journal or a statement in its directory, with their companions. Nothing else is counted or removed, ever: not a deeper key, not another installation's prefix, not a flat key it cannot name. Locked because the policy's delete grant, and the claim that a machine cannot remove a neighbour's record, depend on it. |
| 3 | `ASSUMED` | **The flat proof is the journal.** A flat key is this installation's when the journal, read whole with no `Limit`, or the local directory names it. No target object is read: reading each would cost a request per key per machine on a shared prefix and need `GetObject` there. Flat keys it cannot name, such as a predecessor's after `installation import`, are never touched, and the docs show the operator how to remove them. |
| 4 | `ASSUMED` | **Both layouts are read until the target is prefix-only.** On a target not marked prefix-only, one recursive listing of `attestations/` serves both layouts; on a prefix-only one, only the installation's prefix is listed, and flat keys there are neither read nor removed. A statement counts as on a target in either layout, once, and the prune removes both. No release ends flat reading, and no state records it (RFC 0026 decision 8, `LOCKED`). **Refines RFC 0062 decision 3:** a prefix-only target is read only under the installation's prefixes, for backups and attestations both. *(Refined by decisions 23 and 45.)* |
| 5 | `ASSUMED` | **What the remote bound counts.** **Lean:** a count, `retention.attestations_remote=N`, at least 1, of this installation's statements on each target, by name, across both layouts. A count bounds the objects and so each listing's cost, which is #567's problem; an age does not bound a machine that operates often; and it is `retention.attestations`'s unit, so the row compares them. Alternatives: an age measured from the operation's start in the journal; or both, the stricter winning, which is two settings for one question. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 6 | `ASSUMED` | **The setting.** Recorded as `policy.retain_attestations_remote`, read by `retentionCount`; unset removes nothing from any target, with no default (RFC 0049 decision 2's reason); one value for every target; the installation's only, with no manifest field (RFC 0049 decision 6); inert with no target. The installation schema moves to the next free, 29 today, for the write path. |
| 7 | `ASSUMED` | **The order on a target.** The operation's start, then the id, as `attest verify` and the local prune order (RFC 0049 decision 11): a statement held locally gives its own start, a key it no longer holds takes the journal's, and a key it cannot place sorts oldest. Not the name, which misorders operations that waited for the lock; and not "unknown sorts newest", which would let a key planted under the prefix with a far-future id push real statements out of the window. |
| 8 | `ASSUMED` | **Which side decides.** The local bound decides what the machine keeps; the remote bound decides what each target keeps; a statement is missing from a target only when that target's expected set holds it (§5.5): the newest R of the statements the machine knows of for it, plus what §5.6 keeps. One older than that is retired from the target: never pushed there by `attest push` or the emission, never held locally on its account, not counted by `doctor`. `attest push --json` gains `retired` per target, and its summary a clause. With R unset, today's rule. Ends the re-push loop of #567, at the cost §5.5 states. *(Refined by decisions 30 and 31.)* |
| 9 | `ASSUMED` | **What a target keeps past its window.** **Lean:** the newest successful statement, and, since only a prefix is removed, everything newer than it; nothing else. The fleet row's `last_operation` is the newest statement, inside any window; a document names no statement (RFC 0025 decision 11). Alternative: also the newest of each kind, rejected because it holds a years-old `restore` for ever, makes the bound unpredictable (RFC 0049 §5.6), and samples the chain an auditor needs whole. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 10 | `ASSUMED` | **The order of a removal.** Oldest first, a prefix only, stopping at the first statement kept; for each, every companion (`.minisig`, RFC 0078's `.sigs`, any `<statement key>.<suffix>`), then the statement, in both layouts. The reverse of the write, as `backup.json` is written last and deleted first (`blob.go:7-13`), and as the local prune and `state publish` remove a signature first (`attest_prune.go:155-165`, `ops/state.go:412`). An interrupted prune leaves an unsigned statement outside the window, which the next removes. *(Refined by decision 39.)* |
| 11 | `ASSUMED` | **When the remote prune runs.** In the emission path, after the push and in the same pass as the local prune, under the `attestations` lock and its 30-second wait (RFC 0049 decisions 10 and 12), with one listing per target for the push state and both prunes. Not in `attest push`, and not in `installation remove`. A target whose listing failed is not pruned. *(Refined by decisions 40 and 44.)* |
| 12 | `ASSUMED` | **A delete that fails or is refused.** **Lean:** no probe; the first failed delete on a target ends its prune for the run with one warning naming the target, `retention.attestations_remote` and the store's words; other targets carry on; the operation never fails (RFC 0025 decision 6, `LOCKED`); the next operation retries from the oldest. Alternatives: a probe, which needs a permission of its own, and for a delete is itself a write; remembering a refusal to stop trying, which is new state and hides that the bound is not applied. Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(Refined by decision 34.)* |
| 13 | `ASSUMED` | **Listing consistency needs no spike.** Every inconsistency errs toward keeping: a missed key is pushed again or kept, a key already deleted is deleted again, which is not an error (`target.go:150-153`), and the window is computed from names the newest of which are always in the machine's directory or journal. A listing that fails is an error, never a short list; no listing is capped, and a cap added later must fail rather than truncate, since absence is inferred from it. |
| 14 | `ASSUMED` | **The fleet row's report.** **Lean:** `backup.attestations`, an object with `kept` and `kept_remote`, each the count or `null` for unset; the object absent from an older manager's row or an older schema. An object rather than #567's flat `attestations_kept` and `attestations_kept_remote`, because Go's `omitempty` cannot give a flat field both absence and `null`. Counts only (RFC 0061 decision 5, `LOCKED`), and not how many statements are held. Alternative: the flat names with a marshaller of their own. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 15 | `ASSUMED` | **The fleet schema.** The object raises it to the next free, 8 unless RFC 0077's P1 takes it first, and its `fleetSchemaFields` entry is `backup.attestations` with `needs: false`. A machine whose authority states an older schema writes that schema without the object (#563), so the object never forces an authority upgrade; an authority stating nothing gets the newest and refuses it by version, as today (RFC 0061 decision 4). |
| 16 | `ASSUMED` | **Whether a desired-state document may set the bounds.** **Lean:** no. RFC 0057 decision 5 (`LOCKED`) keeps policy out of reach, and this RFC leaves it: the statements record what the authority's documents made a machine do, retention is set once per kind of machine, and the row lets an authority find what to fix. Reopened by an authority with machines nobody can reach; then built as RFC 0070 was, off unless a local switch allows it, at or above a floor the machine sets per bound, never unsetting one, amending RFC 0057 decision 5 with a `LOCKED` row (§5.12). Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 17 | `ASSUMED` | **`doctor`.** `backup.attestations-pushed` counts only statements in each target's expected set and names the bound when set. A new `backup.attestations-retained` reports, per target, this installation's statements and the bound; warns when a prune would remove any, with a hint naming delete on the prefix; reports flat statements as information on a target not marked prefix-only; is OK unset. Read-only, an outcome check, never a probe. *(Refined by decisions 35 and 46.)* |
| 18 | `OPEN` | **The listing on a target not marked prefix-only.** One recursive listing of `attestations/` (every installation's statements, both layouts), or a one-level listing for the flat keys beside a listing of the installation's prefix (a delimiter on S3, a directory read on `file://` and `ssh://`, a method on `ObjectStore`, which RFC 0025 decision 5 allows). **Lean:** recursive, as RFC 0062 decision 22 settled for the backups' root, unless spike S1 shows it costs more than an operation should. Left `OPEN` for S1. |
| 19 | `ASSUMED` | **The role table and the example policy.** The machine: `List` on `attestations/<product>/<installation-id>`, `PutObject` on that prefix, and `DeleteObject` there for the remote bound, and nothing on `attestations/` itself; such a target must be prefix-only, as it already is for backups. The authority: unchanged. Closes RFC 0062 decision 35's "cannot be narrowed to one". |
| 20 | `ASSUMED` | **Rows this adds elsewhere.** RFC 0049 gains decision 13, superseding decision 3 and refining decision 4's "missing"; RFC 0062 gains decision 36, refining decision 35. Each is marked and cites this RFC; nothing in either is rewritten. |
| 21 | `ASSUMED` | **Phasing.** P1, the layout and both readings; P2, the remote bound; P3, the fleet row; spike S1 apart, gating nothing (§12). P1 alone narrows the credential; P2 needs P1's filter; P3 needs P2's setting. *(Refined by decisions 24, 25 and 29.)* |
| 22 | `ASSUMED` | **Names off a listing are data.** Whoever can write the prefix chooses them. They are compared with names the machine minted, split for a companion suffix, and otherwise ignored: never rendered, never parsed for meaning, and every delete passes `blob/object.go`'s key guard. `doctor` reports counts, never names. *(Refined by decision 33.)* |
| 23 | `ASSUMED` | *(2026-12-05, from the review of #571)* **Refines decision 4.** A target already marked prefix-only when P1 lands holds this installation's earlier statements flat, since today's managers push flat to every target (§3.5), and P1 no longer lists the flat prefix there. The statements the machine still holds count as missing under its prefix: `doctor` reports them, the local prune keeps them, and one `attest push`, once the credential can list the prefix, copies them under it, which the changelog and the upgrade page say to run. The flat copies stay, never read or removed by the machine, as RFC 0062 decision 2 leaves old backups; the credential the docs gave such a target never had delete on `attestations/` (`objects-on-a-target.md:213-218`). Not chosen: listing the flat prefix on a prefix-only target too, which is the recursive listing of every installation's statements that prefix-only exists to avoid, and with a narrowed credential a refused request on every operation. |
| 24 | `ASSUMED` | *(2026-12-06, from P1's build; see `logs/rfc-0082.md`, decision 21, entries at 2026-12-05T21:40:03Z and 21:42:06Z)* **Refines decision 21: what P1 builds of §5.2.** Presence by name in both layouts: a statement the machine holds is on a target when the target holds its pair at `<prefix>/<name>` or, on a target not marked prefix-only, at `attestations/<name>`. Two exact lookups, which count only keys inside decision 2's set. Every P1 consumer (the push state, the local prune's keep set, `doctor`'s `backup.attestations-pushed`) asks only whether a target holds a statement the machine holds, so a general filter in front of the lookups would change no answer and could be tested only through itself. Ruled by the author 2026-12-06: the journal half on the plan, the rest of the filter on the build's evidence. |
| 25 | `ASSUMED` | *(2026-12-06, from P1's build; same entries)* **Refines decision 21: what P2 adds.** §5.2's general filter (grouping companions, counting the names under the prefix that the machine does not hold), decision 3's journal proof, read whole with no `Limit`, and decision 22's suffix split, together with the window and the remote prune, their first consumers, which count and delete keys the machine does not hold. P2 still needs P1. |
| 26 | `ASSUMED` | *(2026-12-06, from P1's build; see `logs/rfc-0082.md`, unlisted entry at 2026-12-05T21:38:07Z)* **A pair split across the layouts is missing.** A statement is on a target when one layout holds its document and, if the machine holds a signature, its signature in that same layout. A document in one layout and its signature in the other counts as missing, and `attest push` writes the pair under the prefix. A reader of either layout could not otherwise check it, and a split pair arises only from an interrupted push. |
| 27 | `ASSUMED` | *(2026-12-06, from P1's build; see `logs/rfc-0082.md`, unlisted entry at 2026-12-05T21:38:08Z)* **A journal that cannot be read fails the pass.** When a listing holds a flat statement key the local directory does not name and the journal cannot be read, that pass fails as one whose local directory cannot be read fails: the local prune keeps everything, `doctor` reports the error, `attest push` refuses. Never a shorter set. Governs P2's journal read (decision 25); P1 reads no journal. *(Refined by decision 32.)* |
| 28 | `ASSUMED` | *(2026-12-06, from P1's build; see `logs/rfc-0082.md`, unlisted entry at 2026-12-05T21:38:11Z)* **`backup target add` probes backups only.** A prefix-only target whose credential cannot list `attestations/<product>/<installation-id>` is still added, and `doctor`'s `backup.attestations-pushed` names the line to add. A refused attestation listing keeps every statement, while probing it would refuse a credential that is complete for backups (RFC 0062 decision 28 probes a target the way it reads backups). |
| 29 | `ASSUMED` | *(2026-12-07, from P2's plan; see `logs/rfc-0082.md`, decision 21, entry at 2026-12-06T17:20:00Z)* **Refines decision 21: P2 and P3 ship as one PR.** Neither phase's content moves, and P3 still lands with P2's setting. Built so in #612. |
| 30 | `ASSUMED` | *(2026-12-07, from P2's build and #612's review; see `logs/rfc-0082.md`, decision 8, entries at 2026-12-06T17:22:00Z, 17:47:00Z and 19:22:38Z)* **Refines decision 8: what `retired` counts, and how it is said.** `retired` counts the local statements older than a target's expected set that the target lacks, so `missing` plus `retired` is what `missing` counted before the bound, and it is always present. `attest push`'s clause appears only when a statement is retired, and a run that has nothing to push and leaves retired statements unsent says "nothing to push", not that every one is already there. `doctor`'s `backup.attestations-pushed` says how many the bound retired, rather than calling them pushed. |
| 31 | `ASSUMED` | *(2026-12-07, from P2's plan; see `logs/rfc-0082.md`, decision 8, entry at 2026-12-06T17:22:30Z)* **Refines decision 8: the emission may push a statement it then prunes.** `attest push` never pushes a retired statement. The emission pushes the statement it filed before it lists, so one already outside a window, such as a resume's, which keeps its first run's start, is pushed and removed in the same pass, at the cost of its puts and deletes. |
| 32 | `ASSUMED` | *(2026-12-07, from P2's plan; see `logs/rfc-0082.md`, decision 27, entry at 2026-12-06T17:23:00Z)* **Refines decision 27: with the remote bound set, any name the directory lacks needs the journal.** The window takes a key's start and outcome from the journal (decision 7), and a key it cannot place sorts oldest, which could remove the newest success decision 9 keeps. So with `retention.attestations_remote` set, a listed name the directory lacks, in either layout, needs the journal, and a journal that cannot be read fails the pass: nothing is removed from a target or locally, `doctor` reports the error, `attest push` refuses. |
| 33 | `ASSUMED` | *(2026-12-07, from both builds; see `logs/rfc-0082.md`, decision 22, entries at 2026-12-05T21:38:09Z and 2026-12-06T17:23:30Z)* **Refines decision 22: where a name splits.** A statement is the name up to its first `.json` that ends it or is followed by a dot, so `op_X.json.minisig` is a companion of `op_X.json`, and a name with no such `.json` is neither and is left alone. A name counts once on a target whether its document, a companion or both are listed, in either layout, so a lone signature outside the window is removed and one inside it is counted. |
| 34 | `ASSUMED` | *(2026-12-07, from P2's plan; see `logs/rfc-0082.md`, decisions 22 and 12, entries at 2026-12-06T17:24:00Z and 17:24:30Z)* **Refines decision 12: the refusal's words and its hint.** The store's words are bounded as a fleet row's problem is, since the first delete is the oldest key, which may be one somebody planted, and a store may quote it. The hint names the layout of the key refused: delete under the installation's prefix; or, for a flat key, delete directly below `attestations/`, or the target added again with `--prefix-only` once its old-layout backups have aged out; and in both, unsetting `retention.attestations_remote`. *(Refined by decision 41.)* |
| 35 | `ASSUMED` | *(2026-12-07, from P2's plan and #612's review; see `logs/rfc-0082.md`, decision 17, entries at 2026-12-06T17:21:30Z, 17:25:00Z and 19:22:37Z)* **Refines decision 17: what the checks write, and when they warn.** Ordering for the window writes nothing: `doctor` and `attest push --dry-run` read the order index without writing it, and only the prune and `attest push`, under the attestations lock, write it. `backup.attestations-retained` runs only on an installation with targets. While the bound is set, it warns that it cannot tell what a target it cannot list holds, and names that target whatever another target holds; unset, it stays OK and counts what it could list. On a target not marked prefix-only that has no flat statement left, it says the target can be added again with `--prefix-only` once its old-layout backups have aged out. |
| 36 | `ASSUMED` | *(2026-12-07, from P2's plan; see `logs/rfc-0082.md`, unlisted entry at 2026-12-06T17:26:00Z)* **The remote prune removes in one run every statement outside a target's expected set,** the newest R and what decision 9 keeps past them, as the local prune removes everything past its count in one, under the attestations lock. The first run after the bound is set or lowered may take a while, and the docs say so. A cap would need a number of its own and leave `doctor` warning until the prune converged. A refused delete still ends that target's prune for the run (decision 12). |
| 37 | `ASSUMED` | *(2026-12-07, from P2's plan; see `logs/rfc-0082.md`, unlisted entry at 2026-12-06T17:26:30Z)* **A remote prune that removed statements says so,** once for each target that lost any, naming how many and `retention.attestations_remote`, as RFC 0049 decision 9 has the local prune do. One that removed none says nothing. |
| 38 | `ASSUMED` | *(2026-12-07, from P3's plan; see `logs/rfc-0082.md`, unlisted entry at 2026-12-06T17:27:00Z)* **`backup.attestations` is in `fleet ls --json` only.** The table's backup column is unchanged. An authority looking for the machines whose statements pile up filters the JSON, and a column added later breaks nothing that parses the table today. |
| 39 | `ASSUMED` | *(2026-12-11, from #703, for #701; see `logs/issue-701.md`, the entry on decision 10 at 2026-12-11T18:57:00Z; recorded as proposed on the author's ruling, 2026-12-11)* **Refines decision 10: a target's statements are removed in requests the store batches (S3's DeleteObjects), over chunks of at most 1,000 statements, oldest chunk first, each request holding at most one key of each statement in its removal order, so a companion still goes before its statement.** At 100k objects, one request a key took many fleet periods (#701). Keys of one request go in no order, so a request that fails part way may leave an older statement's key beside a newer one removed; all of it is outside the window, and the next prune removes it. A store with no batch delete removes them one by one, in order: a file or SFTP target, and an S3 endpoint answering `NotImplemented` (`internal/lifecycle/ops/attest_prune.go:97-98`, `internal/adapters/target/blob/object.go:58-67`). |
| 40 | `ASSUMED` | *(2026-12-11, from #703, for #701; see `logs/issue-701.md`, the entry on decision 11 at 2026-12-11T18:57:01Z; recorded as proposed on the author's ruling, 2026-12-11)* **Refines decision 11: the targets are listed, the keys to remove chosen and the local prune run under the `attestations` lock; the remote deletes run after it is released, so removing the keys, however long it takes, never makes another operation wait for the lock or write its statement without it.** The lock keeps a statement from being read before it is signed and gives the order index one writer, both about the machine's own directory. The keys chosen are older than this pass's window and a statement filed later is newer still, so a remote delete removes nothing inside a window, and `attest push` never pushes a statement older than its window (decision 8). The exception is a resumed operation, which files its statement again under its first start time and ID: a key chosen from its earlier statement can be removed as the resume pushes it again, which can leave on the target that statement's signature without it, or it without its signature, outside the window either way. The listing stays under the lock, since the local prune's keep set is read from it, so a listing longer than the lock's 30-second wait still can (`internal/lifecycle/ops/attest_prune.go:31-37`). *(Refined by decision 42.)* |
| 41 | `ASSUMED` | *(2026-12-11, from #703, for #701; see `logs/issue-701.md`, the entry on decision 34 at 2026-12-11T18:57:02Z; recorded as proposed on the author's ruling, 2026-12-11)* **Refines decision 34: the delete hint follows only a refusal (S3's `AccessDenied`, a permission error on a file or SFTP target). Any other failed delete gives the store's words and says that the next operation starts again from the oldest.** A transport failure, a timeout or throttling sent the operator to change a policy that already allowed the delete (#701). A refusal is an error satisfying `errors.Is(err, fs.ErrPermission)`, which the S3 adapter now gives `AccessDenied`; its `InvalidAccessKeyId` and `SignatureDoesNotMatch` still read as refused credentials, and an unreachable target as one that could not be reached, neither with the policy hint; decision 12's single warning, naming the target, the setting and the store's bounded words, is unchanged (`internal/lifecycle/ops/attest_prune.go:140-144`, `internal/adapters/target/s3/s3.go:332-334`). |
| 42 | `ASSUMED` | *(2026-12-12, from #716, for #710; see `logs/issue-710.md`, the entry on decision 40 at 2026-12-11T21:25:00Z; recorded as proposed on the author's ruling, 2026-12-12)* **Refines decision 40: each remote delete request is sent under the `attestations` lock, after dropping from the prune every statement filed again since the local pass stamped it, which only a resumed operation does, so the target never keeps one of a statement's keys without the other. Another operation waits for the lock at most one request: one round trip on a store that batches deletes, up to 1,000 single deletes on one that does not.** A resumed operation keeps its first ID and start time, files its statement again under the lock and pushes it after, so with the deletes past the lock a prune could remove some of its keys after the resume pushed them, leaving the statement's signature on the target without it (#710). The local pass stamps each statement under the lock, before the targets are read, and a statement whose file is no longer the one stamped is dropped from the rest of the prune; one removed since, as the local prune removes them, was not filed again. A writer that gives up waiting for the lock after 30 seconds files and pushes without it, which this does not cover (#727) (`internal/lifecycle/ops/attest_prune.go:66-72`, `:114-128`, `:163-168`). *(Refined by decision 43.)* |
| 43 | `ASSUMED` | *(2026-12-12, from #739, for #727; see `logs/issue-727.md`, the build, the entry on decision 42 at 2026-12-12T02:49:09Z; recorded as proposed on the author's ruling, 2026-12-12)* **Refines decision 42: no statement's keys are put on a target without the `attestations` lock. An operation pushes its statement under the hold it files and signs it under, so a remote prune's listing and each of its delete requests fall wholly before or after the push. One that filed without the lock files the statement again under it before pushing, so a prune that stamped the earlier file drops it, and pushes nothing if it cannot take the lock: the target never keeps a statement's signature without the statement, however long any holder keeps the lock.** Decision 42 leaves out a writer that gave up waiting for the lock (#727), and that writer is not the only one it misses: an operation released the lock between filing and pushing, so a prune that took the lock in that gap stamped the new file, listed the target's earlier keys, and removed the new ones the writer pushed between two of its requests, leaving the statement's signature on the target without it, as #710 did. Shorter lock holds, a mark on a statement filed without the lock, a check after the push, and a conditional delete were rejected: the first two leave the race one request or one file over, the third converges only if someone waits for the lock, and SFTP, a directory and git have no conditional delete. On the common path the lock is held for the push too, one put per key per target, and no credential needs a new permission (`internal/lifecycle/ops/attest.go:50-56`, `:130-141`). |
| 44 | `ASSUMED` | *(2026-12-12, from #739, for #721; see `logs/issue-721-prune-listing.md`, the build, the entry on decision 11 at 2026-12-12T02:54:26Z; recorded as proposed on the author's ruling, 2026-12-12)* **Refines decision 11: with only the remote bound acting, the targets are listed for the prune once max(bound/10, 1) statements have been filed since the last listing, or a day after it, kept in the derived `manager/attestation-listings.json`; between listings an operation counts its statement there and reads nothing else. A target may hold up to the slack past the bound meanwhile. When `retention.attestations` is due, the targets are listed as before.** Decision 11 lists every target on every operation once the remote bound is set, after a stat of every local statement and a rewrite of the order index, for a prune that removes about one statement an operation: 81 ms an operation at 20,000 local statements (#721). A local bound that is due lists as before, since the local prune keeps what a target lacks. Deleting the file means a full listing next time (`internal/lifecycle/ops/attest_prune.go:155`, `:216-252`). |
| 45 | `ASSUMED` | *(2026-12-12, from #739, for #721; see `logs/issue-721-prune-listing.md`, the build, the entry on decision 4 at 2026-12-12T02:54:27Z; recorded as proposed on the author's ruling, 2026-12-12)* **Refines decision 4: on a target not marked prefix-only, the prune's listings read only the installation's prefix for a day after a full listing that found none of its statements directly below `attestations/`, recorded in `manager/attestation-listings.json`; the next listing after that day reads both layouts again. `doctor` and `attest push` read both layouts whenever they list.** Decision 4 reads both layouts on every listing, and records no state about when flat reading ends, citing RFC 0026 decision 8; that row is about what the fleet publishes, and nothing here is published. What is recorded is a cache, and deleting it means a full listing next time. The listing decision 4 keeps on every prune covers every installation's statements on a shared target. Flat reading never ends: a flat statement an older manager writes later is read within a day (`internal/lifecycle/ops/attest_prune.go:233-252`). |
| 46 | `ASSUMED` | *(2026-12-12, from #739, for #721; see `logs/issue-721-prune-listing.md`, the build, the entry on decision 17 at 2026-12-12T02:54:28Z; recorded as proposed on the author's ruling, 2026-12-12)* **Refines decision 17: `backup.attestations-retained` warns when a target holds max(bound/10, 1) or more statements past the bound; fewer, which the prune removes at its next listing, it reports without a warning.** With listings spaced by that slack (decision 44), a target holds up to the slack less one past the bound between listings, which no prune would remove yet, and a warning about them would come every day on every machine (`internal/lifecycle/ops/doctor.go:953`). |
| 47 | `ASSUMED` | *(2026-12-12, from #736, for #719; see `logs/issue-719.md`, the build, the first unlisted entry at 2026-12-12T02:42:13Z; recorded as proposed on the author's ruling, 2026-12-12)* **The compacted journal holds each kept operation's latest record at the position of its first record and of its latest, written once when they are adjacent, so the default and last-run reads give the same operations in the same order before and after a trim.** #719 bounds the operation journal, which decision 2 reads as the proof that a flat statement on a target is this installation's and which no RFC shapes; a trim leaves decision 2's rule as it is and shrinks what the journal names. #719 asked for one final record per operation in last-run order and for both reads to stay identical, which cannot both hold: a start time has one-second precision, and the default read breaks a tie by where an operation first reached the journal, so one record in last-run order reorders a tie whenever an operation resumed past another. Under the deployment lock that is one line for nearly every operation; only interleaved ones, a resume or an `exec` inside another's span, take two (`internal/infra/state/journal_trim.go:162`). |
| 48 | `ASSUMED` | *(2026-12-12, from #736, for #719; see `logs/issue-719.md`, the build, the second unlisted entry at 2026-12-12T02:42:13Z; recorded as proposed on the author's ruling, 2026-12-12)* **A truncated operation keeps its last record with steps at its first position and its truncated final record at its latest. A trim copies records byte for byte.** #719 keeps the last line that still has steps for an operation whose final record was truncated, without saying where. So the record a reader is given stays the truncated one and the step details stay in the file, and a field a newer manager wrote survives a trim by this one (`internal/infra/state/journal_trim.go:162`). |
| 49 | `ASSUMED` | *(2026-12-12, from #736, for #719; see `logs/issue-719.md`, the build, the third unlisted entry at 2026-12-12T02:42:13Z; recorded as proposed on the author's ruling, 2026-12-12)* **A trim renames its candidate into place only after reading it back as the reader does and finding the kept operations unchanged in both orders; a temporary file a crash left is removed by the next trim.** The journal is what `--resume` reads after a crash. A candidate that does not read back the same is not used: the trim warns and leaves the journal alone. The candidate keeps the old file's mode, and readers never open a temporary file (`internal/infra/state/journal_trim.go:247`, `:291`, `:337`). |
| 50 | `ASSUMED` | *(2026-12-12, from #736, for #719; see `logs/issue-719.md`, the build, the fourth unlisted entry at 2026-12-12T02:42:13Z; recorded as proposed on the author's ruling, 2026-12-12)* **`retention.operations` counts finished facts runs, newest by their last record; unset keeps 1000. The trim runs after every operation under the deployment lock, failed ones included, never after a dry run, and not when the installation cannot be read.** Finished is a terminal status that needs no attention, and an installation cannot be read after `installation remove`. Like `retention.attestations`, the setting has no manifest field and no desired-state key, and it rides installation schema 31, still unreleased (`internal/infra/state/journal_trim.go:96`, `internal/lifecycle/ops/journal_trim.go:29`, `internal/lifecycle/ops/settings.go:501`). |
| 51 | `ASSUMED` | *(2026-12-12, from #736, for #719; see `logs/issue-719.md`, the build, the fifth unlisted entry at 2026-12-12T02:42:13Z; recorded as proposed on the author's ruling, 2026-12-12)* **Appends and the trim lock the journal file itself; an append that waited on a file a trim replaced opens the new one.** No lock file sits beside the journal: the trim locks a read-only descriptor, and an append creates the file as an append always has, so an append after `installation remove` moved the journal aside still starts a new one (RFC 0034 decision 8) (`internal/infra/state/journal_trim.go:347`, `internal/infra/state/state.go:616`). |
| 52 | `ASSUMED` | *(2026-12-12, from #736, for #719; see `logs/issue-719.md`, the build, the unlisted entry at 2026-12-12T03:28:11Z; recorded as proposed on the author's ruling, 2026-12-12)* **A cleared intervention is known by `intervention_cleared_at` on the operation's record; a trim drops the record the flag replaced.** `clear-intervention` journals its resolution as a new record of the same operation and kept the old one, so that the fact that intervention was needed is not lost. The fact survives in the latest record, `failed` with `intervention_cleared_at`, which every read already takes; only the raw file loses the earlier line (`internal/lifecycle/ops/status.go:520`). |
| 53 | `ASSUMED` | *(2026-12-12, from #742, for #720; see `logs/issue-720.md`, the build, the first unlisted entry at 2026-12-12T14:18:39Z and the unlisted entries on the segment's walk at 15:26:26Z (attempt 2), 16:31:27Z (attempt 3, the first), 17:09:56Z (attempt 4, the first), 17:41:02Z (attempt 5), 18:13:28Z (attempt 6), 18:49:19Z (attempt 7) and 19:24:30Z (attempt 8), whose proposal replaced the earlier ones'; recorded as proposed on the author's ruling, 2026-12-12)* **A segment is a run of entries, each a zstd skippable frame holding the length of the zstd frame that follows it. An entry is whole when that length is the frame's own, as its header and blocks' headers say. A line holds no newline and not the byte 0x18, which every header holds, so no line stored as it is holds a header. A reader decodes each entry on its own and passes over damage to the next header, so damage costs only its own entry; an append cuts only a torn tail, after the last whole entry.** #720 appends zstd frames to a segment and never rewrites it, but a zstd reader stops at the first frame it cannot decode, so a frame an interrupted append tore would have made every later frame unreadable. Review of #742 found five ways a damaged header or length, or a line shaped like a header, made the walk miss a whole entry or the next append cut it. Checking the bytes cannot tell a stored line from an entry, so the frame's own headers say where an entry ends, and the writer refuses the one byte every header holds; the journal's lines are JSON, which holds no raw 0x18 (`internal/infra/coldlog/coldlog.go:148-153`, `:223`, `:263`). |
| 54 | `ASSUMED` | *(2026-12-12, from #742, for #720; see `logs/issue-720.md`, the build, the second unlisted entry at 2026-12-12T14:18:39Z; recorded as proposed on the author's ruling, 2026-12-12)* **An archived record goes to the segment of the month, in UTC, its operation's id was minted in.** #720 names segments by month and dates an operation by its ULID, without saying which month a record goes to. Read from the ULID, `history <id>` opens one segment; an id that is not a ULID, which this manager never writes, is looked for in every segment, and a trim that drops operations of several months writes one entry to each month's segment (`internal/infra/state/journal_trim.go:159-165`). |
| 55 | `ASSUMED` | *(2026-12-12, from #742, for #720; see `logs/issue-720.md`, the build, the third unlisted entry at 2026-12-12T14:18:39Z; recorded as proposed on the author's ruling, 2026-12-12)* **A listing of every operation gives the archived ones without their steps; `history <id>` gives an archived operation whole. Completion and the support bundle read only the hot journal.** The archive grows by about a hundred thousand facts runs a year at one every five minutes, hundreds of megabytes held with their steps, and a listing shows no steps. A TAB press should not decode a year of archive, and a bundle is for what happened lately. `journalOperations` reads the archive too, so a flat statement of an archived operation is still this installation's under decision 2 (`internal/lifecycle/ops/history.go:25`, `:38`; `internal/lifecycle/ops/attest_push.go:701-702`). *(Refined by decision 58.)* |
| 56 | `ASSUMED` | *(2026-12-12, from #742, for #720; see `logs/issue-720.md`, the build, the fourth unlisted entry at 2026-12-12T14:18:39Z; recorded as proposed on the author's ruling, 2026-12-12)* **`installation remove` keeps the journal's segments with it and renames them beside it; `--purge` removes them.** #720 notes that `installation remove` kept only the journal and would delete the segments, without saying what it should do. Each segment is renamed beside the journal it renames, so an installation made later on the machine never reads the removed one's archive as its own (`internal/lifecycle/ops/remove.go:886`, `:928`; `internal/domain/paths.go:319`). |
| 57 | `ASSUMED` | *(2026-12-12, from #742, for #721; see `logs/issue-720.md`, the build, the sixth unlisted entry at 2026-12-12T14:18:39Z and the unlisted entries at 14:26:38Z (attempt 1) and 14:46:35Z (attempt 2), whose proposal replaced the earlier ones'; recorded as proposed on the author's ruling, 2026-12-12)* **The statements a ring removed are deleted from each target in the installation's prefix only, by their known keys, in the remote prune's order: once a target's list holds a tenth of retention.operations or its oldest is a day old, at most a thousand a pass. A target that fails keeps its list, warns, and is not asked again for a day; one owing more than ten thousand forgets the oldest, which stay there.** The ring is RFC 0049's record of the facts runs' statements (its decisions 15 to 19). Pushes run under the `attestations` lock (decision 43), so under it no push is in flight. Only a manager before this RFC pushed flat keys, so no statement the ring records was pushed flat, and a credential that may not delete flat keys would refuse every request. On by default, a facts run every five minutes would otherwise send three delete requests a run, a commit each on a git target, and a credential that may only write would be refused and warn every run. A target owing ten thousand has warned each day for weeks already. #719 already leaves an archived facts run's flat statement on the target, and that stands (`internal/lifecycle/ops/attest_facts.go:71`, `:155`, `:310-356`). |
| 58 | `ASSUMED` | *(2026-12-13, from #746, for #720; see `logs/issue-720-followups.md`, the unlisted entry at 2026-12-12T20:30:19Z, and review round 1's third fix; recorded as proposed on the author's ruling, 2026-12-13)* **Refines decision 55: `history`'s argument completes from the journal, and from the archive's segments of the months an id with the typed prefix can have been minted in once there are at most two, which `op_` and four characters of the id always pin. A shorter prefix completes from the journal alone, as does one whose months cannot be read.** Decision 55 kept completion to the hot journal so that a TAB press decodes no year of archive. Read whole, a year of archive took 506 ms against 9.4 ms for the journal alone. Four characters of an id leave about twelve days open, and reading those months took 32 ms at p50 and 50 ms at most for the 3,579 runs such a prefix names, in a simulated year of facts runs every five minutes (`internal/infra/state/state.go:822`, `:826`; `internal/cli/complete_values.go:211-222`). |
| 59 | `ASSUMED` | *(2026-12-13, from #746, for #720; see `logs/issue-720-followups.md`, the unlisted entry at 2026-12-12T20:36:07Z, and review round 1's second fix; recorded as proposed on the author's ruling, 2026-12-13)* **`retention.operations_archive=<months>`, at least 1, removes the journal archive's segments of months more than that many before the current UTC month, by the month each id was minted in, as an operation lets the deployment lock go. Unset keeps the whole archive. Not a desired-state setting.** #720 asks for the cap in months, unset keeping everything, without saying what a month counts from. Segments are named by the month an id was minted in (decision 54), so the cap counts the same way, after the trim, and that many whole months stay beside the current one. Each segment's age is counted in months, so no count wraps. `policy.retain_operations_archive` joins schema 31, which no release has shipped, so the version does not move, and RFC 0057 decision 5 keeps it out of desired state (`internal/lifecycle/ops/journal_trim.go:39`, `:50`; `internal/lifecycle/ops/settings.go:517`; `internal/domain/installation.go:949`). |

## 12. Phasing

- **P1 — the layout and both readings.** Statements pushed under the prefix;
  the filter of §5.2; one listing per target, both layouts on a target not
  marked prefix-only and the prefix alone on one that is; presence across
  both. The role table, the example policy's `List` and `PutObject`, the
  attestations and backup-targets references, the upgrade note and a
  changelog entry. Decisions 1–4, 13, 19 (without `DeleteObject`), 20 (RFC
  0062's row), 22 and 23. No setting and no schema change.
- **P2 — the remote bound.** `retention.attestations_remote` and the
  installation schema bump; the window and the retired set in the push
  state, `attest push` and the local prune; the remote prune with its order
  and failure handling; both `doctor` checks; `DeleteObject` in the example
  policy; the "Keeping fewer of them" rewrite. Decisions 5–12, 17, 20 (RFC
  0049's row) and decision 2's deletes. Needs P1.
- **P3 — the fleet row.** `backup.attestations`, the next fleet schema and its
  `fleetSchemaFields` entry, `fleet.md`. Decisions 14 and 15. Needs P2's
  setting for `kept_remote`.
- **Spike S1 — the cost of the listing.** On an S3-compatible store with a
  populated shared prefix (ten installations at R = 500 and 60,000 flat keys),
  the requests and time of one recursive listing of `attestations/` against a
  one-level listing plus the installation's prefix, and of an operation's
  prune. Decides decision 18. Gates nothing: P1 builds today's recursive
  listing, and S1's outcome is a follow-up if it says so.

None is scheduled. Decision 16's document section is not phased.
