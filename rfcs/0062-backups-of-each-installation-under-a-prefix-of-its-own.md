# RFC 0062 — Backups of each installation under a prefix of its own

- **Status:** ✅ Complete — P3, #437's docs, written 2026-11-29, after the S3
  bucket check was fixed for a credential limited to the prefix (decision 33,
  from [logs/rfc-0062-s3-probe.md](../logs/rfc-0062-s3-probe.md)). Decisions
  34–35 record what P3 found, from
  [logs/rfc-0062-p3.md](../logs/rfc-0062-p3.md). Decision 37 records what
  #738 changed for #721, from [logs/issue-721.md](../logs/issue-721.md),
  accepted by the author in #740. ~~🚧 In progress —~~ P1 built
  2026-11-28 in #453, and P2 the same day in #455. Decisions 18–24 record what
  P1 added, from [logs/rfc-0062-p1.md](../logs/rfc-0062-p1.md), and 25–32 what
  P2 added, from [logs/rfc-0062-p2.md](../logs/rfc-0062-p2.md). ~~📝 Draft —~~
  Proposed 2026-11-28 from #436 and #437, and ruled by the author the same day:
  §11's `OPEN` rows as recommended, with decision 7 left to the build. ~~P1 is
  built first.~~ ~~P2 is next.~~ ~~P3, #437's docs, is next.~~
- **Scope:** Where an installation's backups go on a backup target, and which
  of a target's backups each command reads. Covers a layout that puts every
  new backup under `backups/<product>/<installation-id>/`, reading the backups
  older managers left at the target's root, a target setting by which nothing
  above that prefix is read, and how a machine with no installation picks one.
  Contract changes: where a backup lands on a target, and an installation
  schema change for the setting. No change to the backup port, to a backup's
  contents or its id, or to where desired state, fleet rows and attestations
  go.
- **Related:** [`internal/adapters/target/blob/blob.go`](../internal/adapters/target/blob/blob.go)
  (`Push`, `List`, `Remove`);
  [`internal/ports/target.go`](../internal/ports/target.go) (`BackupTarget`,
  `ObjectStore`, `TargetRef`);
  [`internal/lifecycle/ops/targets.go`](../internal/lifecycle/ops/targets.go)
  (`remoteRetention`, `TargetStatuses`, `TargetAdd`, `ListRemote`,
  `VerifyRemote`, `FetchRemote`, `findRemote`);
  [`internal/lifecycle/ops/recovery_backup.go`](../internal/lifecycle/ops/recovery_backup.go)
  (`ExportFromRemoteBackup`);
  [`internal/lifecycle/ops/doctor.go`](../internal/lifecycle/ops/doctor.go)
  (`checkBackupTargets`, `checkBackupTargetFreshness`);
  [`internal/domain/installation.go`](../internal/domain/installation.go)
  (`BackupTargetConfig`);
  [0009](0009-backup-targets.md) (targets, and its amendment of 2026-11-26),
  [0026](0026-fleet-as-a-read-model.md) (fleet rows on the same target),
  [0057](0057-desired-state-an-installation-pulls-and-applies-to-itself.md)
  (desired state on the same target),
  [0061](0061-backup-state-a-fleet-can-see.md) (the push record, keyed on a
  target's URL).
- **Discussion:** #436 and #437. #438 fixed retention first.
- **Origin:** a fleet tool that adds one URL as every machine's backup target,
  since desired state already puts every machine's rows and documents on one
  target (#436).

---

## 1. Summary

Every new backup goes under a prefix that names its installation, the shape
`state/` and `fleet/` already have:

```text
<target root>/backups/<product>/<installation-id>/<backup-id>/backup.json
```

Two installations can then no longer write into one directory. Every command
on a machine with an installation reads only that installation's backups. A
credential limited to the prefix can do everything the installation needs,
once the target is marked so that nothing above the prefix is read. Backups
that older managers wrote at the root are still read, are never moved, and age
out under the same retention.

## 2. Motivation

#438 made retention count only the installation's own backups. A target that
several installations share still has three problems, and RFC 0009's
amendment of 2026-11-26 names two of them:

- **Two installations backing up in the same second overwrite each other.** A
  backup id is the second it was taken, with a suffix only for a collision on
  the same machine, and every backup is written at the target's root as
  `<id>/`. The second push replaces the first's manifest and components.
- **Every reader but retention reads every installation's backups.**
  `backup fetch` with no id takes the newest backup on the target, which can
  be another machine's. `backup list --remote`, `backup verify --remote` and
  `backup target list` report all of them. `backup.target-freshness` matches
  the newest local backup by id alone, so another machine's backup with the
  same id clears it while this machine's never left. `installation import
  --from-backup` offers every installation's backups and cannot be told which
  one to take.
- **No credential can be limited to one installation.** Every read lists the
  whole target, and retention deletes at its root. Each machine therefore
  holds a key that can read every neighbour's manifests and delete their
  backups.

The workaround the reference page gives, a target URL with a prefix of its own
for each machine, avoids all three. A fleet tool that hands every machine the
same URL does not use it, and the manager can make it the default.

## 3. Current state

Verified against `a92ee78a`.

- **One layout, at the root.** `blob.Push` writes each component at
  `<id>/<name>`, then the manifest last at `<id>/backup.json` (`blob.go:146`,
  `blob.go:155`). The three adapters, `file://`, `ssh://` and `s3://`, each
  supply a `blob.Store` and share this code. Keys are relative to the target's
  root, which is the URL's path, and each store joins them under a directory
  or a bucket prefix (`blob.go:40-45`, `target.go:181-184`).
- **`List` reads the whole target.** It asks the store for every key under the
  root, recursively, and keeps the manifests exactly one level deep
  (`blob.go:175-195`). Anything nested deeper is skipped: a `state/` or
  `fleet/` object, or a manifest two levels down. A manifest whose id names a
  different directory is skipped too. A manifest that cannot be read fails the
  listing, because a short list cannot be told from a complete one
  (`blob.go:160-174`). A root that does not exist lists as empty on `file://`
  and `ssh://`, as the state before the first push (`localdir.go:335-341`,
  `sftp.go:778-787`).
- **Ids.** `20060102T150405Z`, in UTC (`hookbackup/backup.go:216`), with a
  `-N` suffix only for a collision in the local store. Every manifest names
  its installation and product, as it has since the first commit
  (`ports/backup.go:170`).
- **The readers.** None of these filters by installation:
  - `ListRemote`, behind `backup list --remote` and `doctor`
    (`targets.go:564`).
  - `VerifyRemote`, which with no id verifies every backup on every target
    (`targets.go:596`).
  - `findRemote`, behind `backup fetch`, which with no id takes the newest of
    all (`targets.go:969`).
  - `TargetStatuses`, behind `backup target list` and
    `backup.target-reachable`. It counts every backup and reports the newest
    of any installation as `Latest` (`targets.go:214-240`, `doctor.go:2067`).
  - `ExportFromRemoteBackup`, behind `installation import --from-backup`,
    which keeps every replica of every id (`recovery_backup.go:407`,
    `recovery_backup.go:424-446`).
  - `backup.target-freshness`, which matches by id alone (`doctor.go:2148`).
  - `TargetAdd`, whose reachability probe is a `List` of the root
    (`targets.go:283`).
- **Retention filters.** `remoteRetention` counts and removes only manifests
  naming this installation's id and product, and never one that names none
  (`targets.go:158-170`, #438).
- **A reader may run with no installation.** `--target <url>`, with
  credentials from a file, works on a machine whose installation is
  unreadable, which is how a recovery starts (`targets.go:529-531`).
  `installation import` refuses a machine that has an installation unless
  given `--force` (`recovery.go:463`), and keeps the export's installation id.
- **Other objects on the same target.** `state/<product>/<installation-id>/`
  (`sync.go:153`), `fleet/` (`fleet.go:46`) and `attestations/`
  (`attest_push.go:45`) are written through `ObjectStore`. Its keys share the
  namespace backups live in, "so a caller picks a prefix that cannot collide
  with a backup id" (`target.go:119-121`). The authority's `state` commands
  name an installation with `--product` and `--installation <id>`
  (`cli/state.go:144-145`).
- **A target's configuration** is its URL and the name of its credential
  secret (`installation.go:758-771`), and the export carries it. Every field
  added to the installation state has raised `InstallationSchemaVersion`,
  which is 23 (`installation.go:100-130`).

## 4. Goals / Non-goals

**Goals**

- Two installations on one target never write into one directory.
- On a machine with an installation, every command reads only that
  installation's backups.
- A credential limited to `backups/<product>/<installation-id>/` is enough for
  everything an installation does with its backups.
- A recovery on a machine with no installation can name the installation it
  wants, and is told when it has to.
- Backups that older managers wrote stay readable, and are pruned as they are
  today.

**Non-goals**

- **Moving or copying old-layout backups.** A move on a target is a copy and a
  delete. It needs delete rights at the root, and a failure between the two
  strands a backup.
- **Changing backup ids**, or what a backup contains.
- **Moving `state/`, `fleet/` or `attestations/`.**
- **Making an older manager see the new layout.** Nothing this release does
  reaches an older binary.
- **Writing or checking credential policies.** #437 asks for examples, which
  are docs (P3).

## 5. Design

### 5.1 The layout

A backup is pushed under its installation's prefix:

```text
backups/<product>/<installation-id>/<backup-id>/<component>
backups/<product>/<installation-id>/<backup-id>/backup.json
```

The order of the writes, the manifest's contents and the id are unchanged.
The product comes before the installation id, as in `state/` and `fleet/`, so
one policy can cover a product, and a person browsing a bucket finds a machine
under its product (decision 1).

The prefix is applied above the port. The target handed to the adapter has
`backups/<product>/<installation-id>` appended to its path. `Push`, `List`,
`Fetch`, `Verify` and `Remove` then work under it as they work at a root. The
port, the three adapters and their stores are unchanged, and a listing of the
prefix asks the store for nothing above it. The URL the operator configured
stays the target's identity: in messages, in the push record RFC 0061 keys on
its canonical form, and in `backup.target-freshness` (decision 10).

A prefix that does not exist yet, before the installation's first push, lists
as empty, as a root that does not exist lists today (decision 10).

### 5.2 Reading both layouts

On a machine with an installation, a read of a target is two listings:

1. the installation's prefix;
2. the root, keeping only the manifests that name this installation's id and
   product, as retention does today.

A root listing already skips every new-layout manifest, which sits more than
one level deep. The two lists are merged newest first, in the order `List`
uses.

A backup can be in both layouts: pushed at the root by an older manager, then
again by `backup push`. It counts once. Readers take the copy under the
prefix, `installation import` keeps both as replicas, as it keeps every
replica, and retention removes both (decision 11).

Retention counts the merged list. An old-layout backup is pruned when its turn
comes, so with any keep count the root eventually holds none of this
installation's backups (decision 2).

Every reader on such a machine reads this way: `backup list --remote`,
`backup fetch`, `backup verify --remote`, `backup target list`, both of
`doctor`'s target checks, and retention. `backup.target-freshness` then
compares the newest local backup with this installation's backups only, and
another machine's colliding id no longer clears it (decision 4).

### 5.3 A target read only under the prefix

A credential limited to the prefix cannot list the root, so the second listing
above is refused. A refused root listing is never a shorter list. A command
that reads fails, and retention's step reports it as it reports any retention
failure. Either way, the hint names `--prefix-only`.

```sh
morzer backup target add s3://backups.example/fleet \
    --credentials fleet-key --prefix-only
```

A target added with `--prefix-only` is never read at the root. Its old-layout
backups, if it has any, stay where they are, and are no longer listed, fetched
or pruned. `backup target add` probes the target the way it will be read. With
the flag, a credential limited to the prefix passes the probe. Without it, the
probe lists the root too (decision 3).

The setting is a field of the target's configuration, `prefix_only`. The
installation schema moves to 24, and the export carries the setting to a
rebuilt machine (decision 14). A command reading a target named with
`--target` takes the setting of the configured target it matches, as it takes
its credentials. For a target no installation records, the command takes
`--prefix-only` itself (decision 15).

No command changes the setting of an existing target. `backup target remove`
deletes nothing on the target, and `backup target add` with the flag records
the target again.

### 5.4 A machine with no installation

With no installation there is no prefix to read. The reader lists `backups/`,
or `backups/<product>/` when `--product` is given, to find the installations
the target holds. It reads the root as well, unless given `--prefix-only`.

- **`installation import --from-backup` and `backup fetch`** use the only
  installation when the target holds one. With several, they refuse, list each
  installation's product, id and newest backup, and take `--installation <id>`
  (decision 5).
- **`backup list --remote` and `backup verify --remote`** cover every
  installation, and name each backup's installation (decision 12).
- **`--installation <id>` with `--product <name>`** names the prefix outright,
  so `backups/` is not listed to find it. The root is still read, for that
  installation's old-layout manifests, unless `--prefix-only` is given too.
  With both, nothing above the prefix is listed, and a credential limited to
  it works. Among root-layout manifests, `--installation` selects those
  naming it (decision 13).

`installation import --from-backup` reads this way on a machine that has an
installation too, which `--force` lets it replace. The installation it
replaces does not decide what it reads (decision 17).

### 5.5 Older managers

A manager older than this release reads only the root. It does not see a
backup this release wrote, so a recovery with an older binary finds nothing,
or only the backups taken before the upgrade. The changelog and the recovery
guide say to recover with this release or later. When `installation import`
finds no backups, its hint names both places it looked (decision 6).

### 5.6 What a root listing costs

`Store.Keys` is recursive, so a root listing walks every key on the target to
find the manifests one level down: every installation's new-layout backups,
fleet rows and documents included. On a target several machines share, that
grows with the fleet. Whether each adapter lists one level only, with a
delimiter on S3 and a directory read on `file://` and `ssh://`, is decided by
the build, measured against a populated target (decision 7). A target marked
`--prefix-only` never pays it.

## 6. Tests

- Two installations pushing a backup with the same id to one target keep both,
  each under its own prefix. Red today.
- On a machine with an installation, another installation's backups, at the
  root and under its own prefix, never appear in `backup list --remote`, are
  never the newest that `backup fetch` takes, are not verified by
  `backup verify --remote`, and are not counted by `backup target list`.
- `backup.target-freshness` fails when the newest local backup never left,
  while another installation's backup with the same id is on the target.
  Red today.
- Retention counts both layouts. An installation with backups at the root and
  under its prefix keeps the newest `n` across both, and its root backups age
  out.
- A backup in both layouts is listed once, fetched from the prefix, kept as
  two replicas by `installation import`, and removed from both by retention.
- Against a store that refuses a root listing: with `--prefix-only`, nothing
  reads the root; without it, every reader fails with the hint, and none
  returns a shorter list.
- `backup target add --prefix-only` passes against a store that refuses the
  root, and fails there without the flag.
- With no installation: a target holding one installation's backups is read
  as that installation's. A target holding several makes
  `installation import --from-backup` and `backup fetch` refuse and list them.
  `--installation` with `--product` does not list `backups/`, and with
  `--prefix-only` too lists nothing above the prefix.
- On each adapter, through the contract battery: a prefix that does not exist
  yet lists as empty.
- An export carries `prefix_only`, and an import restores it.

## 7. Docs

- `reference/backup-targets.md`: the layout, the two layouts read together,
  `--prefix-only`, and the section on shared targets, which stops giving a
  prefix per machine as a workaround.
- `reference/commands.md` and `reference/installation-commands.md`:
  `--prefix-only` and `--installation`.
- `operating/recovering-a-lost-machine.md`: recover with this release or
  later, and pass `--installation` when a target holds several.
- P3, for #437: each kind of object on a target, which role reads, writes and
  deletes it, which prefix each command lists, and an example policy per role.

## 8. Out of scope

- **Marking a target prefix-only on its own**, once none of the installation's
  backups is left at the root. Named, not built: a read that changes the
  configuration is a surprise, and retention's step is not where an operator
  looks for one.
- **A command that changes an existing target's settings.** Removing the
  target and adding it again does it.
- **Reading another installation's backups on a machine with an
  installation**, with any command but `installation import`. Decision 4
  leaves it out. Import replaces the installation, so it reads as on a
  machine with none, and is the route (decision 17).

## 9. Risks

- **A recovery with an older manager finds nothing.** Accepted: no change
  reaches an older binary, and the changelog and the recovery guide say so
  (decision 6).
- **An installation re-created with `init` no longer sees its predecessor's
  backups.** It has a new installation id, so a new prefix, and its root
  filter does not match the predecessor's manifests. Its retention already
  ignores them (#438), and now its reads do too. Accepted: the route back is
  `installation import --from-backup --installation <old-id>`, with `--force`
  on a machine that has an installation (decision 17).
- **A target not marked prefix-only lists its whole root on every read**,
  until decision 7 is settled. Accepted: every read costs that today.
- **A credential limited to the prefix fails every read on a target not
  marked.** Accepted: decision 3 chose that over a short list, and the hint
  names the flag.
- **A prefix-only target hides the installation's old-layout backups.**
  Accepted: the operator chose it. The docs say to mark a target once its old
  backups have aged out, or to keep a credential that can list the root until
  then.

## 10. Unresolved questions

Decision 7, the cost of a root listing, which the build settles with a
measurement. The author ruled §11's other `OPEN` rows on 2026-11-28, as
recommended.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `LOCKED` | **The layout.** New backups go under `backups/<product>/<installation-id>/<backup-id>/` beneath the target's root, the shape `state/` and `fleet/` have. Backup ids keep their format: the prefix removes collisions between installations, and the local `-N` suffix handles those within one. Locked because the backups written under it are stored data that every later manager reads, and a second change would be a third layout to read forever. Ruled by the author 2026-11-28. |
| 2 | `ASSUMED` | **Backups older managers left at the root: read them, migrate them, or drop them?** Recommended: read them, and never move them. Readers list the installation's prefix and the root, keep from the root only the manifests naming this installation's id and product, and retention counts both together, so with any keep count the old backups age out. A migration needs delete rights at the root, and a failure part way strands a backup. Was `OPEN`; ruled by the author 2026-11-28: as recommended. |
| 3 | `ASSUMED` | **A credential limited to the prefix cannot list the root. Is that (a) an error, so scoped credentials stay impossible; (b) a warning on every read, with retention skipping the root; or (c) a target setting by which the root is never read?** Recommended (c), `backup target add --prefix-only`. On a target without it, a refused root listing is an error whose hint names the flag. It is explicit and quiet, and hides nothing by accident: (b) is a warning every read prints, over a short list that cannot be told from a whole one (`blob.go:160-174`). Was `OPEN`; ruled by the author 2026-11-28: as recommended. |
| 4 | `ASSUMED` | **What a machine with an installation reads.** Recommended: only that installation's backups, in both layouts, for every reader: `backup list --remote`, `backup fetch`, `backup verify --remote`, `backup target list`, `doctor`'s target checks and retention. No flag to see the others. Was `OPEN`; ruled by the author 2026-11-28: as recommended. |
| 5 | `ASSUMED` | **What `installation import --from-backup` and `backup fetch` take on a machine with no installation.** Recommended: the only installation, when the target holds one. With several, refuse, list them, and take `--installation <id>`. Was `OPEN`; ruled by the author 2026-11-28: as recommended. |
| 6 | `ASSUMED` | **Older managers do not see the new layout.** Recommended: say so in the changelog and the recovery guide, and have the hint `installation import` gives when it finds no backups name both places it looked. Nothing this release does reaches an older binary. Was `OPEN`; ruled by the author 2026-11-28: as recommended. |
| 7 | `OPEN` | **Whether a root listing reads one level only.** `Store.Keys` is recursive, so a root read walks every object on the target. Whether each adapter lists one level, with a delimiter on S3 and a directory read on `file://` and `ssh://`, is decided by the build, measured against a populated target. Ruled by the author 2026-11-28: left to the build. |
| 8 | `ASSUMED` | **Where the design lives.** Recommended: this RFC, with a pointer amendment in RFC 0009's §12 when P1 ships. Was `OPEN`; ruled by the author 2026-11-28: as recommended. |
| 9 | `ASSUMED` | **#437's docs.** Recommended: one docs PR straight after the build (P3), closing #437. It covers each kind of object on a target, which role reads, writes and deletes it, which prefix each command lists, and an example policy per role. Was `OPEN`; ruled by the author 2026-11-28: as recommended. |
| 10 | `ASSUMED` | The prefix is applied above the port, by appending it to the path of the target handed to the adapter. `BackupTarget`, the three adapters and their stores are unchanged, and a listing of the prefix asks the store for nothing above it. The configured URL stays the target's identity: in messages, in RFC 0061's push record and in `backup.target-freshness`. A prefix that does not exist yet lists as empty, as a root that does not exist lists today on `file://` and `ssh://`. |
| 11 | `ASSUMED` | A backup in both layouts counts once. Readers take the copy under the prefix, `installation import` keeps both as replicas (`recovery_backup.go:424-431`), and retention removes both. |
| 12 | `ASSUMED` | **Refines decision 5.** On a machine with no installation, `backup list --remote` and `backup verify --remote` cover every installation on the target, and name each backup's installation. They choose no backup, so there is nothing to refuse. |
| 13 | `ASSUMED` | **Refines decision 5.** With no installation, the reader lists `backups/`, or `backups/<product>/` with `--product`, to find the installations a target holds. `--installation <id>` with `--product <name>` names the prefix outright, so `backups/` is not listed. The root is still read unless `--prefix-only` is given too, and with both a credential limited to the prefix works. `--installation` also selects among root-layout manifests, since each names its installation. |
| 14 | `ASSUMED` | **Refines decision 3.** `--prefix-only` is a field of the target's configuration, `prefix_only`, so `InstallationSchemaVersion` moves to 24 for the write path, as it has for every field added to the state. The export carries it. No command changes it on an existing target: `backup target remove` deletes nothing on the target, and adding it again with the flag records it. |
| 15 | `ASSUMED` | **Refines decision 3.** A command reading a target named with `--target` takes the setting of the configured target it matches, as it takes its credentials (`targets.go:505-509`). For a target no installation records, the command takes `--prefix-only` itself. |
| 16 | `ASSUMED` | **Phasing.** P1, the layout and every reader; P2, `--prefix-only`; P3, #437's docs (§12). P1 alone removes the collisions and the reads across installations, and P2 alone is what scoped credentials need. |
| 17 | `ASSUMED` | **Refines decisions 4 and 5.** `installation import --from-backup` always reads as on a machine with no installation (§5.4), including with `--force` on a machine that has one. It replaces that installation, so the installation being replaced does not decide which backups it reads. It is the one command on such a machine that reads another installation's backups, and the route §9 gives back to a predecessor's. |
| 18 | `ASSUMED` | *(2026-11-28, from the plan of #453)* **Refines decision 4.** On a machine with an installation, `--installation` may only name that installation. Naming another is refused, with a hint naming `installation import --from-backup`, the one command that reads another installation's backups (decision 17). See [logs/rfc-0062-p1.md](../logs/rfc-0062-p1.md) (unlisted, attempt 1, 2026-11-28T21:44:50Z, `--installation` on a machine with one). |
| 19 | `ASSUMED` | *(2026-11-28, from the plan of #453)* **Refines decision 13.** The CLI passes the product to a target reader only when `--product` or `MORZER_PRODUCT` chose it. With neither, the paths fall back to a placeholder, which names no installation's backups. See [logs/rfc-0062-p1.md](../logs/rfc-0062-p1.md) (unlisted, attempt 1, 2026-11-28T21:44:50Z, the product). |
| 20 | `ASSUMED` | *(2026-11-28, from the plan of #453)* **Refines decision 1.** An installation id or product that is not one path segment, being empty, `.` or `..`, or holding a slash or a backslash, is refused before a prefix is built from it. Ids are ULIDs, but an imported installation keeps the id its export carried. See [logs/rfc-0062-p1.md](../logs/rfc-0062-p1.md) (unlisted, attempt 1, 2026-11-28T21:44:50Z, one path segment). |
| 21 | `ASSUMED` | *(2026-11-28, from the plan of #453)* **Departs from decision 5.** With no installation, `backup fetch <id>` and `installation import --from-backup <id>` take the installation that holds that id when exactly one does. They refuse with no id, or with an id several installations hold. See [logs/rfc-0062-p1.md](../logs/rfc-0062-p1.md) (decision 5, attempt 1, 2026-11-28T21:44:50Z, departed). |
| 22 | `ASSUMED` | *(2026-11-28, from the build of #453)* **Settles decision 7.** A root listing stays recursive. On a `file://` target of 12,000 objects it cost about 26 ms, against under a millisecond for one installation's prefix. S3 was not measured. A target marked prefix-only (P2) is never listed at the root. See [logs/rfc-0062-p1.md](../logs/rfc-0062-p1.md) (decision 7, attempt 1, 2026-11-28T22:04:13Z). |
| 23 | `ASSUMED` | *(2026-11-28, from the review of #453)* **Refines decisions 4 and 13.** Only an installation that is not there reads as none. One that is there and cannot be read refuses, unless `--installation` names whose backups to read: read as none, a fetch took a neighbour's backup when it was the only installation on the target. See [logs/rfc-0062-p1.md](../logs/rfc-0062-p1.md) (unlisted, attempt 2, 2026-11-28T22:45:27Z, an installation that cannot be read). |
| 24 | `ASSUMED` | *(2026-11-28, from the review of #453)* **Refines decision 1.** Every push refuses a backup whose manifest names another installation, before anything is written. One taken before an import replaced the installation is still on the machine, and under this installation's prefix it would be a copy no reader offers. See [logs/rfc-0062-p1.md](../logs/rfc-0062-p1.md) (unlisted, attempt 2, 2026-11-28T22:45:27Z, a backup of another installation). |
| 25 | `ASSUMED` | *(2026-11-28, from the plan of #455)* **Refines decision 15.** A reader looks a target's setting up by its canonical URL in the installation's targets, and takes `--prefix-only` for a target none records. `ports.TargetRef` and the adapters are unchanged: no adapter reads the setting. See [logs/rfc-0062-p2.md](../logs/rfc-0062-p2.md) (unlisted, attempt 1, 2026-11-28T23:29:04Z, how a reader knows). |
| 26 | `ASSUMED` | *(2026-11-28, from the plan of #455)* **Refines decision 3.** The adapters report a refusal and an unreachable store alike, so a root listing that fails right after the installation's prefix listed is the error whose hint names `--prefix-only`. See [logs/rfc-0062-p2.md](../logs/rfc-0062-p2.md) (unlisted, attempt 1, 2026-11-28T23:29:04Z, what counts as refused). |
| 27 | `ASSUMED` | *(2026-11-28, from the plan of #455)* **Refines decision 15.** `--prefix-only` on a reader without `--target` is refused, as `--credentials-file` is: every configured target carries its own setting. See [logs/rfc-0062-p2.md](../logs/rfc-0062-p2.md) (unlisted, attempt 1, 2026-11-28T23:29:04Z, the flag without `--target`). |
| 28 | `ASSUMED` | *(2026-11-28, from the plan of #455)* **Refines §5.3.** `backup target add` probes inside the lock, against the installation the target is added to. A dry run probes outside it. The review of #453 found the probe read the installation as loaded before the lock. See [logs/rfc-0062-p2.md](../logs/rfc-0062-p2.md) (unlisted, attempt 1, 2026-11-28T23:29:04Z, the probe). |
| 29 | `ASSUMED` | *(2026-11-28, from the plan of #455)* `prefix_only` is in the JSON of `backup target list`, and the plain table and `doctor`'s target check mark a prefix-only target `(prefix only)`. See [logs/rfc-0062-p2.md](../logs/rfc-0062-p2.md) (unlisted, attempt 1, 2026-11-28T23:29:04Z, showing the setting). |
| 30 | `ASSUMED` | *(2026-11-28, from the build of #455)* **Refines decision 13.** With no installation, a `backups/` listing that fails is an error whose hint names `--installation` and `--product`, which read the prefix outright. Nothing refuses up front: a credential that can list `backups/` reads it as before. See [logs/rfc-0062-p2.md](../logs/rfc-0062-p2.md) (unlisted, attempt 1, 2026-11-28T23:38:01Z). |
| 31 | `ASSUMED` | *(2026-11-29, from the review of #455)* **Refines decision 28.** The probe in `backup target add` is bounded by `--timeout`, or 30 seconds without one, as `doctor` bounds its own per target. It holds the deployment lock, so a silent target would otherwise block every backup. An ssh listing tears its connection down when the bound ends, as a push already did. See [logs/rfc-0062-p2.md](../logs/rfc-0062-p2.md) (unlisted, attempt 2, 2026-11-29T00:21:45Z, the probe's bound). |
| 32 | `ASSUMED` | *(2026-11-29, from the review of #455)* `--credentials-file` needs `--target` on every command that reads a target. Without one, each configured target is read with its own stored credentials, and a file given was never used. See [logs/rfc-0062-p2.md](../logs/rfc-0062-p2.md) (unlisted, attempt 2, 2026-11-29T00:21:45Z, a credentials file with no target). |
| 33 | `ASSUMED` | *(2026-11-29, found writing P3)* **Refines decision 10.** The `s3://` adapter checks the bucket by listing one key under the target's own prefix rather than with a HeadBucket, which S3 authorises by `s3:ListBucket` with no prefix and so refused decision 3's credential limited to the prefix. A missing bucket keeps its refusal; nothing else in the adapters changes. See [logs/rfc-0062-s3-probe.md](../logs/rfc-0062-s3-probe.md) (decision 10, attempt 1, 2026-11-29T15:55:48Z). |
| 34 | `ASSUMED` | *(2026-11-29, from the plan of P3)* **Refines decision 9.** #437's docs are a reference page of their own, [`objects-on-a-target.md`](../pages/docs/reference/objects-on-a-target.md), linked from the backup targets, fleet, desired state and attestations references. See [logs/rfc-0062-p3.md](../logs/rfc-0062-p3.md) (decision 9, attempt 1, 2026-11-29T15:58:15Z). |
| 35 | `ASSUMED` | *(2026-11-29, from the build of P3)* **Refines decision 3.** A credential limited to the installation's prefix covers its backups. The machine's credential also needs its `fleet/<product>/<id>/` prefix, and `PutObject` on `attestations/`, which every installation shares and which cannot be narrowed to one. See [logs/rfc-0062-p3.md](../logs/rfc-0062-p3.md) (decision 3, attempt 1, 2026-11-29T15:58:15Z). *(Its attestations clause is refined by decision 36.)* |
| 36 | `ASSUMED` | **Refines decisions 3 and 35.** From [RFC 0082](0082-pruning-the-attestations-a-machine-pushes-to-its-backup-targets.md)'s P1, a machine's statements go under `attestations/<product>/<installation-id>/`, so its credential needs `List` and `PutObject` on that prefix alone, and `DeleteObject` there once `retention.attestations_remote` is set (RFC 0082 decisions 1 and 19). A prefix-only target is read only under the installation's prefixes, for attestations as for backups, and the shared `attestations/` is not listed there (RFC 0082 decision 4). Added 2026-12-05. |
| 37 | `ASSUMED` | *(2026-12-12, from #738, for #721; accepted 2026-12-12)* **Refines decision 2.** On a machine with an installation, a read skips the target's root for seven days after a listing of it found none of the installation's backups there, recorded in a derived `manager/backup-roots.json` under the installation whose listing found it clean, and lists it again after them. Only that installation's reads skip it, and `doctor`'s daily target check is the weekly re-check. A root that holds one of its backups is listed by every read. The root listing is recursive (decision 22), so on a target not marked prefix-only it walked every object every installation wrote, attestations included, at each backup's retention, `backup list --remote` and `doctor`'s daily check, for backups only managers before 0.20.0 wrote there (#721). A record that cannot be read or written leaves the root listed, and a read that finds the installations a target holds lists it as before. The record was first kept per target alone, which skipped a root found clean of one installation's backups for another's: an import's, or the one `--installation` names (`internal/lifecycle/ops/target_layout.go:97`, `:153-166`). See [logs/issue-721.md](../logs/issue-721.md) (decision 2, attempt 1, 2026-12-12T03:05:00Z, and the unlisted entry, attempt 2, 2026-12-12T04:40:00Z, which refines its proposal). |

## 12. Phasing

- **P1 — the layout and the readers.** Push under the prefix, read both
  layouts, retention across both, and the selection on a machine with no
  installation. Also RFC 0009's pointer amendment, the reference and recovery
  docs, and a changelog entry. Decisions 1, 2, 4–8, 10–13 and 17.
- **P2 — `--prefix-only`.** The target setting, installation schema 24, the
  flag on every command that reads a target, the probe in `backup target add`,
  its docs and a changelog entry. Decisions 3, 14 and 15.
- **P3 — the object layout, for #437.** A docs page on each kind of object on
  a target, and an example policy per role. Decision 9.
  *(2026-11-28: P1 was built in #453.)*
  *(2026-11-28: P2 was built in #455.)*
  *(2026-11-29: P3 was written, after the S3 bucket check was fixed.)*
