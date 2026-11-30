# RFC 0063 — A release that keeps no data

- **Status:** ✅ Complete — P1 built 2026-11-29. Decisions 13–15 record what
  the build added, and 16–17 what its review added, from
  [logs/rfc-0063-p1.md](../logs/rfc-0063-p1.md).
  ~~📝 Draft —~~ Proposed 2026-11-29 from #445, and ruled by the author the
  same day: decisions 1–5 as recommended. ~~One PR builds it.~~
- **Scope:** A manifest key, `backup.data: none`, by which a release says its
  product keeps no data, and what the backup engine, `release verify`,
  `doctor` and `restore` do for such a release. Contract changes: one manifest
  key, with a minimum manager version. No change to the backup port, to a
  backup's layout or schema, to the installation's state, or to how a release
  with data is backed up.
- **Related:** [`internal/adapters/backup/hookbackup/backup.go`](../internal/adapters/backup/hookbackup/backup.go)
  (`Create`, `Restore`);
  [`internal/lifecycle/ops/update.go`](../internal/lifecycle/ops/update.go)
  (`stepPreUpdateBackup`);
  [`internal/domain/manifest.go`](../internal/domain/manifest.go)
  (`BackupSpec`, the `backup.off_machine` and `compatibility.database` rules);
  [`internal/lifecycle/ops/doctor.go`](../internal/lifecycle/ops/doctor.go)
  (`checkVolumeCoverage`);
  [`internal/adapters/runtime/quadlet/volumes.go`](../internal/adapters/runtime/quadlet/volumes.go);
  [0061](0061-backup-state-a-fleet-can-see.md) (`backup.off_machine`, the
  last key added to `backup:`).
- **Discussion:** #445.
- **Origin:** a stock Gatus bundle with in-memory storage, whose smoke update
  failed at the pre-update backup until the bundle gained a volume nobody
  needed (#445).

---

## 1. Summary

A release declares that its product keeps no data:

```yaml
backup:
  data: none
```

For such a release, a backup that captured no product data is accepted
rather than refused. It still holds the installation's configuration and,
with a recovery key, its export, which carries the secrets and is what a
recovery imports. `update`,
an unattended update, `morzer backup` and the nightly timer then work with no
`--force`. `release verify` refuses the key beside anything that says the
product does keep data, and `doctor` warns when a project defines a named
volume anyway, which is still captured.

## 2. Motivation

A release with no backup hook and no named volume cannot be updated in place.
`update` takes a pre-update backup, and the engine refuses one that captured
nothing:

```text
[n/21] pre-update backup
        failed: this release declares no backup operation and the backup captured nothing
```

The ways through are `update --skip-backup --force` on every update, or an
installation policy that skips the backup before every update. Neither suits
production: the first needs a person at each update, and an unattended update
has none, so it fails every night. The second is set per installation and
outlives the release it was set for, so a later release with data is updated
with no backup too.

The refusal is right for what it was written for: a product whose data sits on
bind mounts, which are never captured, so the backup holds only the
configuration and somebody eventually restores it (`backup.go:375-388`). It is
wrong for a product with nothing to lose. In #445 a Gatus bundle kept its
state in memory; it had to add a volume and switch Gatus to SQLite only so
that a backup captured something, and its CI's smoke update was turned off for
one release to publish that.

## 3. Current state

- **The two refusals.** `Create` refuses up front when the release declares no
  backup operation and no volumes are in scope (`backup.go:279-290`). After the
  hook and the volume copy, it refuses again when there was no hook and no
  volume was captured (`backup.go:382-388`). Both are `ErrUnsupported`.
- **What a backup holds besides product data.** After the second refusal, the
  engine copies the components it owns: `config` is `installation.yaml` and
  `application.yaml` (`backup.go:500-506`). Then the export, encrypted to the
  recovery keys alone (`backup.go:398-407`, `captureExport`). The export
  carries the secret state; the separate `secrets` component is retired
  (`backup.go:507-515`). It is written after the refusal on purpose, so a
  backup that captured nothing never acquires one. It is written only when
  the installation has a recovery recipient: without one, the component is
  skipped rather than encrypted to a key that dies with the machine
  (`backup.go:543-549`).
- **The pre-update backup.** `stepPreUpdateBackup` aborts the update on any
  failure (`update.go:1103-1163`). It is skipped only on a first install, with
  `--skip-backup`, or when the installation's policy sets
  `skip_backup_before_update` (`update.go:1116-1137`).
- **`backup:` in the manifest.** `BackupSpec` holds `volumes`, a consistency
  per named volume, and `off_machine`, RFC 0061's claim that the data cannot
  be rebuilt (`manifest.go:1298-1313`). `off_machine` has a manager floor of
  0.20.0, enforced in the manifest's rules (`manifest.go:2061-2072`). Decoding
  is strict, so an older manager refuses an unknown key under `backup:`.
- **The nearest precedent.** `compatibility.database: none` says a release
  keeps no database. Its rule refuses the schema keys and a `migrate`
  operation beside it, and sets a floor of 0.13.0 (`manifest.go:2132-2160`).
- **Restore.** A backup with no restore hook and no volume records is refused:
  "this release declares no restore operation" (`backup.go:953-962`). Config
  and the export are never restored by `restore`: the export is never staged
  (`backup.go:1028-1041`), and identity comes from `installation import`.
- **Finding named volumes.** At runtime, Compose's come from
  `docker compose config`, which resolves their real names
  (`compose/volumes.go:210-226`), and Quadlet's from the bundle's `.volume`
  units (`quadlet/volumes.go:55-70`). Without Docker, `release verify` reads
  the Compose files themselves through `ReadBundle`, which reports the
  services they define and the variables they interpolate
  (`compose/bundle.go:25-34`). The top-level `volumes:` block it parses past
  is where a named volume is defined.
- **`doctor`.** `backup.volume-coverage` reports bind mounts and anonymous
  volumes no backup captures, and `backup.volumes` entries naming a volume
  the project does not define (`doctor.go:2347-2440`).

## 4. Goals / Non-goals

**Goals**

- A release with nothing to lose updates in place, attended or not, with no
  flag and no policy.
- Its backups still carry what a recovery needs: the configuration and the
  export.
- The declaration cannot hide data: it is refused beside anything that says the
  product keeps some, and named volumes are captured whatever it says.

**Non-goals**

- Skipping the pre-update backup. A backup of a stateless product is small,
  and it holds the export.
- Telling a stateless product from a stateful one by inspecting it. The vendor
  knows; the manager enforces what can be checked, as `backup.volumes` does.
- Any change for a release that does not declare the key.

## 5. Design

### 5.1 The key

`backup.data` takes one value, `none`. Absent is every other release and
needs no second value, as with `off_machine` (RFC 0061 decision 8). A string
rather than a boolean because `backup:` is already a block, and `none` reads
as `compatibility.database: none` does.

### 5.2 What `release verify` refuses

Beside `backup.data: none`, the manifest's rules refuse:

- a `backup` or a `restore` operation;
- any `backup.volumes` entry;
- `backup.off_machine: expected`, which says the data cannot be rebuilt;
- a `migrate` operation, and `compatibility.database_schema_min`, `_max` or
  `_produces`, which describe a database;
- a `compatibility.min_manager_version` below 0.20.0.

`compatibility.database: none` is not required beside it: a product with no
data has no database, but a release that says only `backup.data: none` says
enough.

A named volume the bundle's files define is refused beside the key too: on
Compose a key under a file's top-level `volumes:`, read as `ReadBundle` reads
the files, and on Quadlet a `.volume` unit, or a `Volume=` whose source is a
name rather than a path, which Podman creates as a named volume
(`quadlet/volumes.go:71-90`). Only what the files cannot show, such as a remote
`include`, is left to §5.4.

### 5.3 The backup

The engine reads the key from the installed release, the one whose data is on
the machine. With `backup.data: none`, neither refusal in `Create` applies.
The backup carries the components it owns and, when the installation has a
recovery key, the export, as any backup does, and is accepted with no product
data. With no recovery key it holds the configuration alone, and is still
accepted: `doctor`'s `secrets.recovery-recipient` already reports a machine
with no recovery key (`doctor.go:807-844`),
and refusing the backup would put the update back behind `--force`. `update`, an unattended update,
`morzer backup` and the nightly timer need nothing else.

The backup's manifest gains no field. A backup with no product data is one
whose components hold no `database`, `files` or `volumes` record.

### 5.4 Named volumes anyway

A project of a release declaring `backup.data: none` may still have a named
volume that `release verify` could not see, such as one a remote `include`
defines. It is captured, as it would be without the key: the
declaration must not hide data. `backup.volume-coverage` warns, naming the
volumes and saying the release declares it keeps no data, so the operator has
something to ask the vendor.

With no named volume, the check passes, saying the release keeps no data.
Bind mounts and anonymous volumes are not reported: the vendor has said they
hold nothing to keep.

### 5.5 Restore

`restore` of a backup with no product data restores nothing, and says the
backup holds none. It returns before any service is stopped. It exits 0, so
the recovery guide's import, apply and restore still runs as a script. The
refusal it gives today, "declares no restore operation", names the wrong
cause.

### 5.6 Older managers

An older manager refuses `backup.data` as an unknown key. The floor makes that
one message naming the version, as for `off_machine`. A backup taken under
the key reads on any manager that reads its schema: nothing in it is new.

## 6. Tests

- **Manifest rules.** `backup.data: none` passes alone. Each key in §5.2 beside
  it is refused, naming the key, and so is a floor below 0.20.0 and any value
  but `none`. Red today: the key is unknown.
- **Volumes in the files.** A Compose file with a top-level `volumes:` entry,
  a Quadlet bundle with a `.volume` unit, and one with `Volume=cache:/data`,
  each fail `release verify` beside the key.
- **The engine.** A release with the key, no hook and no named volume gives a
  backup holding `config` and `export`, and `config` alone on an installation
  with no recovery key. Without the key the same project is
  still refused at both points. Red today.
- **The update.** An update from a release with the key takes its pre-update
  backup and proceeds, with no `--skip-backup` and no `--force`. Red today.
- **Volumes anyway.** A named volume the verified files did not define is
  captured, and `backup.volume-coverage` warns naming it.
- **Restore.** `restore` of a backup with no product data exits 0, says why,
  and stops no service.

## 7. Docs

- `reference/manifest.md`: `backup.data`, its refusals and its floor.
- `authoring/backing-up-volumes.md`: a product that keeps no data.
- `operating/backups.md` and `reference/commands.md`: what a backup of such a
  release holds, and what `restore` does with one.
- `CHANGELOG.md`: `### Added`.

## 8. Out of scope

- Skipping the backup, which #445 suggested: it would lose the export, which is
  what a recovery of a stateless product needs.
- A finer claim, such as "keeps data, but only a cache". A product with data
  worth nothing excludes the volume through `backup.volumes`, as today.
- Resolving a Compose project's volumes at `release verify` the way
  `compose config` does, which would need Docker where the vendor verifies.
  Reading the files finds what they define, which is what §5.2 refuses.

## 9. Risks

- **A vendor declares it wrongly.** Data on a bind mount is then never
  captured and nothing refuses: the one case §5.2 cannot see. It is the case
  today for any release with a hook that skips that mount, and `doctor` stops
  reporting bind mounts for it (§5.4). The reference says so plainly.
- **A release gains data later.** Its next version drops the key, and the
  backup taken before updating to it is taken under the old one, which had
  nothing to capture. That is correct: the data does not exist yet.

## 10. Unresolved questions

None. Each was ruled, or is an `ASSUMED` row the build may depart from.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `ASSUMED` | **The key's name.** `backup.data: none`, a string field, because `backup:` is already a block and `none` reads as `compatibility.database: none` does. #445 suggested `backup: {none: true}` or `stateless: true`. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 2 | `ASSUMED` | **What it does.** The backup is still taken, holding the configuration and the export, and is accepted with no product data. #445 suggested skipping it, which would lose the export a recovery imports. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 3 | `ASSUMED` | **What it cannot be declared beside.** A `backup` or `restore` operation, `backup.volumes`, `backup.off_machine: expected`, a `migrate` operation, or the database schema keys. `release verify` refuses each. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 4 | `ASSUMED` | **Named volumes at runtime.** They are captured as usual, and `doctor`'s `backup.volume-coverage` warns that the release says it keeps no data. The declaration cannot hide data. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 5 | `ASSUMED` | **The floor.** A release declaring the key needs manager 0.20.0, enforced by the manifest's rules as `off_machine`'s is. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 6 | `ASSUMED` | **Refines decisions 3 and 4.** `release verify` refuses a named volume the bundle's files define beside the key: a key under a Compose file's top-level `volumes:`, read without Docker as `ReadBundle` reads the files, or a Quadlet `.volume` unit or `Volume=` with a name for its source. Decision 4 covers what the files cannot show, such as a remote `include`. Decision 4 was ruled on the premise that Compose volumes need Docker to find, which holds only for their resolved names: the files alone define them (`compose/bundle.go:25-34`). |
| 7 | `ASSUMED` | The installed release's declaration decides, since its data is what is on the machine. An update to a release with the key is backed up under the one it replaces. |
| 8 | `ASSUMED` | The backup's manifest gains no field. A backup with no product data is recognised by its components: no `database`, `files` or `volumes` record. |
| 9 | `ASSUMED` | **Refines decision 4.** With no named volume, `backup.volume-coverage` passes, saying the release keeps no data, and reports no bind mount or anonymous volume. |
| 10 | `ASSUMED` | `restore` of a backup with no product data restores nothing, says so, and exits 0, before stopping any service. The refusal it gives today names a missing restore operation, which is not the cause. |
| 11 | `ASSUMED` | **Phasing.** One PR, with its docs and changelog entry. |
| 12 | `ASSUMED` | **Refines decision 2.** The export is in the backup only when the installation has a recovery recipient, as for any backup (`backup.go:543-549`). Without one the backup holds the configuration alone and is still accepted; `doctor`'s `secrets.recovery-recipient` check is what reports the gap, as it does for every release. |
| 13 | `ASSUMED` | *(2026-11-29, from the plan of P1)* **Refines decision 10.** `ops.Restore` reads the backup's manifest with `Backup.Inspect` once the backup is resolved and before the operation is journalled, so nothing stops and `--dry-run` says the same. See [logs/rfc-0063-p1.md](../logs/rfc-0063-p1.md) (decision 10, attempt 1, 2026-11-29T20:14:52Z). |
| 14 | `ASSUMED` | *(2026-11-29, from the plan of P1)* **Refines decision 2.** `morzer backup --component database` on a release declaring `backup.data: none` is accepted with nothing captured, as the whole backup is. See [logs/rfc-0063-p1.md](../logs/rfc-0063-p1.md) (decision 2, attempt 1, 2026-11-29T20:14:52Z). |
| 15 | `ASSUMED` | *(2026-11-29, from the plan of P1)* **Refines decision 6.** Every key under a Compose file's top-level `volumes:`, `external: true` included, is a named volume the files define. See [logs/rfc-0063-p1.md](../logs/rfc-0063-p1.md) (decision 6, attempt 1, 2026-11-29T20:14:52Z). |
| 16 | `ASSUMED` | *(2026-11-29, from the review of #463)* **Refines decision 6.** A Quadlet `Volume=` source is a path when it starts with `/` or with a systemd specifier that expands to an absolute path (`%t %h %S %C %L %E %T %V %d %y %Y %f`). Any other `%` source is a named volume, reported to `release verify` and refused by the Quadlet adapter for every release, as a `$` source that is not a path already is: a volume the files do not name can be neither captured nor removed. See [logs/rfc-0063-p1.md](../logs/rfc-0063-p1.md) (decision 6, attempt 2, 2026-11-29T22:05:19Z). |
| 17 | `ASSUMED` | *(2026-11-29, from the review of #463)* A release declaring `backup.data: none` keeps no database. The unattended gate and the update preview read its compatibility as `compatibility.database: none`, through `Manifest.EffectiveCompatibility`; the rollback assessment and the schema checks read no database kind. See [logs/rfc-0063-p1.md](../logs/rfc-0063-p1.md) (unlisted, attempt 2, 2026-11-29T22:05:19Z, drift). |

## 12. Phasing

- **P1 — the key and what it changes.** The manifest field and its rules, the
  schema, the engine, `doctor`, `restore`, the docs and a changelog entry.
  Decisions 1–12.
  *(2026-11-29: P1 was built.)*
