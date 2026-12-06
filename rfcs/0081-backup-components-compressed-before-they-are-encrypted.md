# RFC 0081 — Backup components compressed before they are encrypted

- **Status:** ✅ Complete — P1 shipped in #588 and P2 in #602, for 0.23.0.
  Proposed 2026-12-05 and ruled by the author the same day: decisions 4–8,
  13, 14 and 21, each its lean, with §3.4's measurements. Decisions 22 to 37
  record what the builds and reviews added, from
  [logs/rfc-0081.md](../logs/rfc-0081.md), accepted by the author in #597 and
  #607.
- **Scope:** Makes the backup engine compress each component with zstd
  before it encrypts it, and read such a component back, so a backup costs
  what its contents compress to rather than what `tar` writes. It covers the
  layering, the algorithm and level, which components, the per-component
  record in `backup.json` and the schema bump that makes an older manager
  refuse such a backup, how a new manager reads an old one, what a restore
  bounds when it inflates a component it did not write, what `backup list`'s
  size means afterwards and where per-component sizes are shown, `doctor`'s
  retention check, and RFC 0009 decision 9's reversal. **Contract changes:**
  two fields on a component record and `BackupManifestSchemaVersion` 5; a
  stored name gaining `.zst` (decision 8); a `logical_size` on `backup list
  --json` and a column at the end of its table (decision 13); a `backup
  inspect` command (decision 14). The hook ABI, the volume helper, the target
  port and `agecrypt` are unchanged. **Out of scope:** skipping WAL, index or
  any other path inside a volume, which needs knowledge of the product the
  manager does not have; dedup and incremental backups, which stay in RFC
  0009 §8's restic conversation; a sparse-aware `tar`; and streaming a
  volume straight from the helper into the encoder.
- **Related:** [`internal/adapters/backup/hookbackup/backup.go`](../internal/adapters/backup/hookbackup/backup.go)
  (`Create`, `encryptComponents`, `encryptFile`, `stage`,
  `decryptComponent`, `readManifest`, `BackupManifestSchemaVersion`);
  [`internal/adapters/backup/hookbackup/volumes.go`](../internal/adapters/backup/hookbackup/volumes.go)
  (`volumeSpace`, `restoreVolumes`);
  [`internal/ports/backup.go`](../internal/ports/backup.go)
  (`ComponentRecord`, `BackupRef`, `Encryption`);
  [`internal/adapters/runtime/compose/volumes.go`](../internal/adapters/runtime/compose/volumes.go)
  (`CaptureVolume`, `VolumeSize`);
  [`internal/infra/agecrypt/agecrypt.go`](../internal/infra/agecrypt/agecrypt.go);
  [`internal/infra/atomicfs/archive.go`](../internal/infra/atomicfs/archive.go)
  (`decoderMaxMemory`); [`internal/lifecycle/ops/doctor.go`](../internal/lifecycle/ops/doctor.go)
  (`checkBackupGrowth`); [`internal/lifecycle/ops/targets.go`](../internal/lifecycle/ops/targets.go)
  (`sameComponents`); [`internal/lifecycle/ops/recovery_backup.go`](../internal/lifecycle/ops/recovery_backup.go)
  (`readExportComponent`); [`internal/ui/views/lists.go`](../internal/ui/views/lists.go)
  (`backupsDoc`); [`pages/docs/operating/backups.md`](../pages/docs/operating/backups.md);
  [0009](0009-backup-targets.md) (decision 9, which this reverses for
  compression alone); [0010](0010-compose-volume-capture.md) (volume capture,
  its space check and the pinned helper);
  [0017](0017-recovery-artifacts.md) (decision 11, the export encrypted to
  the recovery keys alone); [0018](0018-the-pre-1-0-manifest-surface.md)
  (decision 7, an attacker-controlled declared size clamped by the reader);
  [0051](0051-resuming-an-interrupted-restore.md) (restore in parts);
  [0076](0076-a-cryptographic-policy-per-purpose-and-the-order-post-quantum-changes-land-in.md)
  (row 2, readers before writers, for post-quantum changes);
  [0077](0077-secret-state-and-recovery-keys-on-hybrid-post-quantum-age-recipients.md)
  (backups on hybrid recipients, which touches the same function and no
  field of this RFC).
- **Origin:** three of morzecrew's product releases, erp, bi and ai-stylist,
  whose backups carry a raw Postgres volume. Each product is adding a
  `pg_dump` hook in its own repository. This RFC is morzer's half, and it
  has to help a release that keeps capturing the raw volume too.

---

## 1. Summary

Every component a backup encrypts to the deployment's recipients is first
compressed with zstd at level 3, in the same stream: plaintext, encoder, age,
file. A Postgres volume whose PGroonga files are mostly preallocated went
from 186 MB to 3.9 MB; one filled with 300,000 indexed rows went from 1.13 GB
to 311 MB. Data that is already compressed grows by 0.0023%, because zstd
stores a block it cannot shrink as it is, so compression is always on, with
no switch and no skip. The export is never compressed.

Each component record gains `compression` and `logical_size`, and the
manifest schema becomes 5, so an older manager refuses the backup by version.
`size` and `sha256` stay the stored bytes, so `backup verify` and every
target keep working without a key. A new manager restores an old backup as
it does today. A restore inflates a component to exactly its recorded logical
size, with the decoder's window capped. Before it stages anything, it checks
that the logical sizes fit the free space, because those figures come from a
manifest somebody else may have written.

`backup list` keeps showing the stored size and adds the logical size in a
last column. `backup inspect` shows each component. `doctor` judges whether
the next backup fits by what the capture will reserve, its logical total plus
one more copy of its largest component, since a capture writes everything
uncompressed before it compresses anything. RFC 0009 decision 9 is
superseded for compression alone.

## 2. Motivation

- **A backup costs what `tar` writes, and `tar` writes zeros.** The engine
  tars each named volume with a pinned busybox helper
  ([`compose/volumes.go:32`](../internal/adapters/runtime/compose/volumes.go),
  `:353-397`), encrypts the tar as it is, and keeps it. A hole in a sparse
  file is written as zeros (`compose/volumes.go:490-493`, RFC 0010 §12), and
  so is a file preallocated with zeros. On a product's machine, a raw
  Postgres volume tarred to 988.7 MiB, mostly zeros from preallocated
  PGroonga index files. With `gzip -1` it was 23.1–24.2 MB.
- **It is paid fourteen times.** erp's backups are about 979 MiB, bi's about
  2 GB and ai-stylist's 488 MiB. Each keeps seven, on the machine and again
  on its target, so erp alone holds about 13 GiB of what is largely zeros,
  and pushes about 1 GiB of it every night.
- **The products' fix is not enough on its own.** A `pg_dump` hook gives a
  restorable dump far smaller than the data directory, and the products are
  adding one. But a release that keeps capturing the volume beside it, as
  RFC 0010 decision 11 has every backup do unless the vendor excludes it,
  still pays for the raw volume. Uploads, caches and queue spools are paid in
  full whatever the hook does.
- **RFC 0009 asked for this evidence.** Its decision 9 left compression out
  "in this milestone", and its §8 put compression "with dedup, in the restic
  conversation": out until a measurement made full copies painful. The
  measurement is the one above. Compression on its own needs none of what
  made restic a separate conversation: no repository, no second key, no
  second retention policy.

## 3. Current state

Read on `main` at `4461559b`, 2026-12-05.

### 3.1 How a backup is written

`Create` ([`backup.go:254`](../internal/adapters/backup/hookbackup/backup.go))
runs the release's backup hook (`:339-359`), then copies the volumes
(`:367-376`), the configuration and the release manifest (`:397`), and the
export (`:406`), every one as a plaintext file in a `0700` directory. Only
then does `encryptComponents` (`:723-769`) replace each recorded file with
its age ciphertext, one at a time. `encryptFile` (`:771-803`) is a plain
`agecrypt.Encrypt` of the open file, and `agecrypt.Encrypt`
([`agecrypt.go:47-79`](../internal/infra/agecrypt/agecrypt.go)) is an
`io.Copy` into age's writer. So the one place every component's stored bytes
are produced is `encryptFile`. A cold capture resumes its services before
`captureCold` returns ([`hookbackup/volumes.go:368-443`](../internal/adapters/backup/hookbackup/volumes.go)),
so anything `encryptFile` does adds nothing to downtime.

After encryption, a record's `size` and `sha256` are the ciphertext's
(`backup.go:750-766`). The plaintext's size is not kept anywhere.
`backup.json` stays plaintext, naming every component's path, size and digest
(`:437-465`). Schema 4 is written (`:63`), and a newer schema is refused when
read (`:1325-1330`). The rule in the comment beside the constant (`:41-47`):
"a new manager reads an old backup, an old manager refuses a new one
clearly". Every release since v0.1.0 writes 4 and refuses anything newer, so 5
is the first bump a released manager will meet. Schemas 2, 3 and 4 each
arrived in the change that started writing them, all before v0.1.0.

`size` on a `BackupRef` is `atomicfs.DirSize`
([`copy.go:497-512`](../internal/infra/atomicfs/copy.go)), the sum of the
apparent sizes of the files in the directory, at `:467` after a backup and
`:827` in `List`. Since a ciphertext has no holes, that is the stored bytes.
`backup list` shows it as SIZE
([`lists.go:127-145`](../internal/ui/views/lists.go)), the summary after
`backup` shows it ([`ops/backup.go:127`](../internal/lifecycle/ops/backup.go)),
and the console's backups panel is the same view. Per-volume sizes are in
`backup.json` and nowhere else. No `backup inspect` command exists.
`backup list --remote --json` prints whole manifests
([`targets.go:851-854`](../internal/lifecycle/ops/targets.go)).

### 3.2 How a backup is read

`Restore` verifies the stored digests of what it restores (`backup.go:916-930`,
RFC 0051 decision 7), then `stage` (`:1011-1078`) decrypts each encrypted
component of this part into a `.restore-` directory beside the backup.
Volumes are skipped when not selected, and the export always is.
`decryptComponent` (`:1080-1109`) is a plain `agecrypt.Decrypt` into a new
file, named by trimming `.age` (`:1089`). `restoreVolumes` derives the same
name a second time (`hookbackup/volumes.go:679`). Nothing checks free space
before staging: a restore that does not fit fails partway with `ENOSPC`, and
the staging directory is overwritten and removed.

The export has a reader of its own: `readExportComponent`
([`recovery_backup.go:260`](../internal/lifecycle/ops/recovery_backup.go))
checks the digest, refuses an unencrypted export (`:336-341`), and decrypts
it into memory (`:343-350`). That reader checks a schema floor (`:219`) and
no ceiling, so an older manager imports identity from a newer backup.

Targets copy files and compare stored sizes and digests: the port's
invariants ([`ports/target.go:14-35`](../internal/ports/target.go)), the
fetched copy's checks (`targets.go:1290-1310`), and `sameComponents`
(`:1345`), which compares the listing with what arrived.

`doctor`'s `backup.growth`
([`doctor.go:2705`](../internal/lifecycle/ops/doctor.go)) warns when
retention will not fit. Its second branch (`:2792`) asks whether the next
backup alone fits, and measures it by the largest stored backup. A capture
needs more than that: encryption writes each stored copy beside its
plaintext, and the capture's own check reserves the largest component a
second time (`hookbackup/volumes.go:264-275`), so the branch can already say
ok to a capture that will refuse.

### 3.3 What is already in the module

`github.com/klauspost/compress` v1.20.5 is a direct dependency
([`go.mod:17`](../go.mod)). Its zstd encodes release and support archives
([`archive_write.go:76`](../internal/infra/atomicfs/archive_write.go), at
concurrency 1), and its decoder reads them under a 64 MiB window cap
([`archive.go:36-42`](../internal/infra/atomicfs/archive.go),
[`support_inspect.go:454-458`](../internal/lifecycle/ops/support_inspect.go)).
No new dependency is needed.

### 3.4 What was measured

Measured for this RFC on 2026-12-05, on a 16-core Linux machine with files
on tmpfs, so the figures are the codec's and not a disk's. Go 1.26,
klauspost/compress v1.20.5, age v1.3.2. A separate process ran each
configuration, compressing one file to a byte counter and reporting its peak
resident memory (`VmHWM`). The samples, each tarred from a volume by
`DefaultHelperImage` exactly as `CaptureVolume` does (`tar -C /src -cf - .`),
with the services stopped:

- **dense**: a `ghcr.io/morzecrew/postgres:18.7` (PGroonga) data directory
  with 300,000 rows under two PGroonga indexes, a third of them updated, and
  its 21 WAL segments;
- **light**: the same image with 2,000 rows under two PGroonga indexes,
  which is the preallocated shape the products' volumes have;
- **WAL**, the dense volume's `pg_wal` alone;
- **sparse**, a volume holding one 100 MiB file that is all hole;
- **random**, 256 MiB from `/dev/urandom`, the worst case for any codec;
- **gzipped WAL**, the WAL tar through `gzip -6`, standing for data a
  product compressed itself (Parquet, `pg_dump -Fc`, images).

| Sample | Raw bytes | zstd Fastest | zstd Default (3) | zstd Better | `gzip -1` |
| --- | ---: | ---: | ---: | ---: | ---: |
| dense | 1,128,297,472 | 28.88% | **27.53%** | 26.49% | |
| light | 185,816,064 | 2.70% | **2.10%** (3,904,391) | 2.00% | 3.79% |
| WAL | 318,779,392 | 31.79% | **30.87%** | 29.65% | |
| sparse | 104,859,648 | 20,932 B | **11,332 B** | 3,321 B | 457,559 B |
| random | 268,435,456 | +12,301 B | **+6,157 B (+0.0023%)** | +6,157 B | |
| gzipped WAL | 94,758,215 | +4,348 B | **+2,179 B (+0.0023%)** | −2,608 B | |

Throughput is of input, from one stream, in MiB/s. Memory is the whole
process's peak.

| | dense | light | random | Peak memory |
| --- | ---: | ---: | ---: | ---: |
| age alone, today | 2,083 | 2,014 | 2,101 | ≤ 6.8 MiB |
| zstd Fastest, concurrency 1 | 523 | 1,797 | 3,275 | ≤ 17.7 MiB |
| zstd Default, concurrency 1 | 417 | 1,677 | 2,839 | ≤ 27.7 MiB |
| zstd Default, concurrency 16 | 483 | | 3,182 | ≤ 28.8 MiB |
| zstd Better, concurrency 1 | 226 | 943 | 1,331 | ≤ 30.0 MiB |
| zstd Best, concurrency 1 | 47 | | 520 | ≤ 58.8 MiB |
| zstd Default then age (the design) | 399 | 1,571 | 1,336 | ≤ 26.4 MiB |
| decode, 64 MiB window cap, concurrency 1 | 2,087 | 5,412 | 5,302 | ≤ 17.6 MiB |

Memory did not grow with the input: inputs from 95 MB to 1.13 GB peaked
within the same few MiB at each level.

**The assertion the design is wrong without:** on input that does not
compress, zstd at the chosen level grows the stored bytes by under 0.1%, and
compressing then encrypting keeps at least half of age's own throughput.
Without it, "always on, no switch, no skip" (decision 7) would make some
backups larger or slower for nothing, and a vendor opt-out would be owed.
It holds: +0.0023% on both incompressible samples, and 1,336 MiB/s against
age's 2,101 (64%).

**Bounds on a hostile stream**, the same harness:

- 524,301 bytes that inflate to 16 GiB (×32,767), read through a limit of
  a declared 64 MiB plus one byte, stopped at 67,108,865 bytes in 0.024 s
  and were refused.
- A frame declaring a 512 MiB window, read with the 64 MiB cap that
  `archive.go:42` uses, failed with `zstd.ErrWindowSizeExceeded` before
  writing a byte.

What compression saves depends on how much of a volume is preallocated and
unused: 3.6× on a volume filled with indexed rows, 47× on one with a small
index, and about 43× (with `gzip -1`) on the product volume of §2. WAL is
3.2× here; old WAL on a product's machine was 2.6× with gzip (928 MiB to 354
MiB). Data a product already compressed gains nothing and loses nothing.

## 4. Goals / Non-goals

**Goals**

- A backup's stored bytes, on the machine and on every target, are what its
  components compress to.
- One change in the engine, at the function that writes every component and
  the function that reads them; hooks, the helper, targets and `agecrypt`
  are untouched.
- An older manager refuses a compressed backup by version; a new manager
  restores every old backup as it does today.
- A restore never inflates a component past what its record says, nor stages
  more than the disk holds, whoever wrote the manifest.
- An operator can still see what a backup costs on disk and what a restore
  will write back.

**Non-goals**

- **Knowing anything about Postgres.** The engine "does not know how to back
  up a PostgreSQL database, and should not" (`backup.go:4-9`). A product
  that wants a smaller backup of its database writes the `pg_dump` hook and
  excludes the volume; this RFC makes whatever it keeps cheaper.
- **Changing what is captured.** The same files are captured, in the same
  order and at the same consistency.
- **Compressing the transfer separately.** A target carries the stored bytes,
  so it carries them compressed with no change of its own.

## 5. Design

### 5.1 Where it sits

Compression goes inside encryption, per component, in one stream:

```text
write:  plaintext file ──► zstd encoder ──► age writer ──► <name>.zst.age
read:   <name>.zst.age ──► age reader ──► zstd decoder ──► limit(logical_size + 1) ──► staged <name>
```

`encryptFile` gains the encoder between the open file and age's writer, and
counts the bytes it reads, which become `logical_size`. `decryptComponent`
gains the decoder between age's reader and the staged file. `agecrypt` stays
an age wrapper: compression is a property of a backup component, not of
everything age encrypts in this repository (state, facts, support bundles),
so the zstd step lives in `hookbackup` beside the two functions, and
`agecrypt` gains at most a writer-returning form of `Encrypt` if the pipe
needs it. Encrypting first and compressing after would compress ciphertext,
which does not compress.

The encoder is `zstd.NewWriter(w, WithEncoderLevel(SpeedDefault),
WithEncoderConcurrency(1))`. The decoder is `zstd.NewReader(r,
WithDecoderMaxMemory(64<<20), WithDecoderConcurrency(1))`, reusing the
window cap release and support archives already apply (`archive.go:42`). The
level is not part of the format, since any zstd decoder reads any level, so a
later release may change it without a schema bump. The window is part of
the format, and the encoder's at level 3 (8 MiB) sits well inside the cap.

### 5.2 Which components

Every component encrypted to the deployment's recipients is compressed:
hook artifacts (`database`, `files`), volumes, and the configuration and
release manifest copies. Those are exactly the components `stage` decrypts,
so the rule is one sentence: a component a restore stages is compressed.
The configuration files are kilobytes and gain nothing, and making them an
exception would put a size threshold in the format.

The **export** is never compressed. It is a few kilobytes. It has its own
reader, which decrypts into memory (`recovery_backup.go:343-350`) and would
need a bound of its own. And an older manager imports identity from a newer
backup through it today (`:219` checks a floor only), so keeping it as it is
keeps that path working across the bump. The reader refuses an export record
that claims compression, as it already refuses one that is not encrypted
(`:336-341`): one that does did not come from this manager.

### 5.3 The record

```json
{
  "component": "volumes",
  "path": "volumes/pgdata.tar.zst.age",
  "size": 3905535,
  "sha256": "…",
  "encryption": "age",
  "compression": "zstd",
  "logical_size": 185816064,
  "volume": {"volume": "pgdata", "actual": "erp_pgdata", "consistency": "cold"}
}
```

- `compression` is a closed set: absent, meaning none, or `zstd`. Like
  `encryption` it is a field and not an inference from the name
  ([`ports/backup.go:256-262`](../internal/ports/backup.go)), and unknown is
  not plaintext. A reader refuses an unknown value, naming it. It also
  refuses `zstd` on a record that is not encrypted, since compression only
  ever happens inside encryption, and `zstd` without a `logical_size`.
- `logical_size` is the number of bytes the component decompresses to,
  which is what the hook or the capture wrote, and what a restore stages. A
  schema-5 manager writes it on every compressed component.
- `size` and `sha256` keep their meaning: the stored bytes. They are what
  `backup verify`, a fetch, a push and `sameComponents` compare
  (`backup.go:861-899`, `targets.go:1290-1310`, `:1345`), with no key.
- `BackupManifestSchemaVersion` becomes 5. Every released manager refuses
  it in `readManifest` (`backup.go:1325-1330`): "written by a newer manager
  (schema 5, this manager reads 4)", with the hint to upgrade.

The stored name gains `.zst` before `.age`: `database.sql.zst.age`,
`volumes/uploads.tar.zst.age`. Nothing reads the name to decide anything, but
it tells an operator decrypting by hand what `age --decrypt` will give them.
One helper derives the staged name from the record, removing `.age` and then
`.zst` when the record says `zstd`, and both `decryptComponent` (`:1089`) and
`restoreVolumes` (`hookbackup/volumes.go:679`) call it. The restore hook
still finds `$BACKUP_DIR/database.sql`.

### 5.4 Reading old backups

A record with no `compression` is read exactly as today: decrypted when
`encryption` says so, used as it lies when it does not. Schema 1 to 4
backups restore unchanged. Nothing rewrites a stored backup: retention ages
the uncompressed ones out.

### 5.5 What a restore bounds

`logical_size` is read from `backup.json`, which is plaintext and unsigned,
and a backup fetched from a target is one somebody with write access to that
target may have written. age's authentication does not help here: it proves
the bytes were encrypted to the recipients, and their public keys are all
anyone needs to do that. So the restore bounds the inflation in three places:

1. **The window.** The decoder refuses a frame that asks for more than a 64
   MiB window, before it allocates or writes anything (§3.4).
2. **The size.** A component is read through a limit of `logical_size + 1`
   bytes. One byte more refuses the restore: the component inflates past its
   record. Ending short refuses it too, since the record or the stream is
   damaged. Either way the staging directory is removed, overwritten, by
   `stage`'s existing cleanup. A `logical_size` below zero, or one so large
   that `logical_size + 1` cannot be represented, is refused by name before
   any limit or sum uses it.
3. **The disk.** Before `stage` writes anything, it sums what it will stage:
   `logical_size` for a compressed component, and for any other the size of
   the stored file as it finds it on disk, never the manifest's `size`. age
   only adds to what it encrypts, so the stored file bounds its plaintext,
   whereas a manifest can record `size: 0`, which `verifyComponents` takes as
   nothing to check (`backup.go:874`). What age adds, its header and a
   16-byte tag per 64 KiB chunk, came to 0.02% on every §3.4 sample, so the
   figure errs towards refusing, and by that much. The sum saturates, as
   `volumeSpace.required` and `backup.growth` already sum
   (`hookbackup/volumes.go:264-275`, `doctor.go:2733-2756`): a total past the
   integer range compares as larger than any free space and never wraps into
   a small one. It compares the sum with the free space where it stages,
   through the engine's injectable `freeSpace`. If it does not fit, the
   restore is refused, naming both figures, as a capture is (RFC 0010
   decision 8), with the remedy: free space, or stage less with
   `--component`. Free space that cannot be measured refuses too, because
   it is the only bound on a figure somebody else chose. This also replaces
   today's `ENOSPC` partway through an honest restore, old backups included,
   with a refusal before anything is written.

This is RFC 0018 decision 7's rule in a second place: a size read before
anything vouches for it is clamped by the reader, and absent never means
unbounded.

### 5.6 Size, and where an operator sees it

**`size` stays the stored bytes** everywhere it is shown: in the summary after
`backup`, in `backup list`'s SIZE, and in the console's backups panel. That is
what this disk holds, what pruning frees and what a target is billed for.
`DirSize` is unchanged.

The logical size is shown beside it. `BackupRef` gains `logical_size`
(`omitempty`): the sum over its records of `logical_size`, or of `size` for
a record without one, read from the manifest `List` already opens. It is absent for a backup before schema 5.
`backup list` gains a last column, `logical`, that is not essential, empty
for such a backup. It goes last because the plain table is read by scripts,
so no existing column moves. The summary line becomes `backup <id> created
(3.7MiB, 177.2MiB before compression), …`.

**`backup inspect [backup-id]`** is a new read-only command over
`Engine.Inspect` (`backup.go:837`). It shows the backup's identity line, then
one row per component: path, stored size, logical size, compression, and,
for a volume, its name and consistency. Then it lists what was not
captured, and why. `--json` emits the manifest. It reads only the local
store: `backup list --remote --json` already prints a remote manifest. This
is where per-volume sizes are shown, and so which volume made a backup 2 GB.

### 5.7 `doctor`

`backup.growth` asks two questions (`doctor.go:2768-2800`). The first, whether
the retained set fits, keeps reading stored sizes, which is what retained
backups occupy. The second, whether the next backup alone fits, now asks
for what the capture's own check will ask for. A capture writes every
component uncompressed before it compresses any (`backup.go:339-431`), and
encryption then writes each stored copy beside its plaintext, so the capture
reserves the total plus the largest component once more
(`hookbackup/volumes.go:264-275`). The branch therefore compares free space
with the largest backup's logical total plus its largest logical component,
summed saturating. For a backup before schema 5, its stored total and its
largest stored component stand in for both, which closes §3.2's gap for
today's backups too. The figures come from each retained backup's manifest,
read through `Backup.Inspect` as `volumeSummary` already reads one
(`ops/backup.go:159`), so P1 needs no new field on `BackupRef`. Reading
stored sizes there would say ok the night before the capture refused: the
failure the comment at `:2768-2782` says the branch exists to catch.

### 5.8 What does not change

- **The capture.** Volumes are still tarred whole to disk before anything is
  compressed, so a backup's peak on disk is still everything uncompressed plus
  one stored copy. The capture's space check (`hookbackup/volumes.go:243-275`)
  reserves the largest component a second time for encryption, and keeps
  doing so: for data that compresses, the reservation is now larger than it
  needs to be, which is the direction RFC 0010 chose to err in.
- **The hook ABI.** A backup hook writes plaintext into `$BACKUP_DIR`. A
  restore hook reads plaintext from the staging directory.
- **Targets.** Push, list, fetch, fetch-file, verify and remove copy and
  compare stored bytes ([`ports/target.go:14-35`](../internal/ports/target.go)).
  `sameComponents` also compares `compression` and `logical_size`, so a
  manifest rewritten between the listing and the fetch cannot change how a
  component is read without being named. That is the one target-side line.
- **Retention**, which counts backups (`backup.go:1116`), locally and on a
  target.
- **Digests**, which stay over the stored bytes. No plaintext digest is added.
  age's authentication and zstd's frame checksum (on by default in
  klauspost's encoder) already catch damage. A plaintext digest in an
  unsigned manifest would not stop the one party it might be meant for: a
  writer of the manifest who can also encrypt to the public recipients.

### 5.9 Alternatives considered

- **gzip.** In the standard library, and `tar` tools speak it. But it was
  1.8× larger than zstd level 3 on the light volume and 40× larger on the
  sparse one (§3.4), and zstd is already in the module.
- **A higher level.** Better saves 3–5% more at about half the speed.
  Best saves 10% at a ninth of the speed (47 MiB/s) and twice the memory. A
  nightly backup of a large volume would spend minutes for a few percent.
- **A vendor opt-out per volume** (`backup.volumes[].compress: false`). It
  is a manifest key (RFC 0018) to save nothing measurable: data that does
  not compress costs 0.0023% in size and still runs at 1.3 GB/s through
  both stages. A volume of Parquet beside JSON is mixed anyway, and zstd
  already falls back block by block where a per-volume flag could not.
- **Auto-skip: try the first megabytes and store uncompressed if they do not
  shrink.** It adds a second write path and a third state to the record, to
  do at whole-file granularity what zstd's raw blocks do at 128 KiB.
- **Compressing in the capture stream**, from the helper's stdout into the
  encoder. It would also remove the uncompressed tar from disk during a
  capture, and with it the capture's peak and its plaintext-on-disk window.
  But `CaptureVolume` writes a file through the runtime port, a hook's
  artifacts are plaintext files whatever the engine does, and the stored
  bytes would be the same. It is the follow-up in §8, not this RFC.
- **A sparse-aware `tar`.** It saves holes and nothing else. Busybox `tar`
  writes no sparse entries, so it would mean another `tar` in the helper
  image that RFC 0010 decision 7 pins for being the smallest thing to trust.
  Compression stores the 100 MiB hole in 11 KB, and also stores zeros that
  were written rather than left as holes, WAL and text, which `tar -S`
  does not touch.
- **Skipping `pg_wal`, index files or other paths** the engine could guess
  are regenerable. A cold data directory whose WAL is gone does not start:
  the checkpoint record it needs is in that WAL. Which paths are safe to
  leave out is the product's knowledge, so leaving them out is the product's
  call, through its hook and its `exclude`. The engine knows nothing about
  Postgres by design (`backup.go:4-9`).
- **Dedup across backups.** It saves more than compression on a slowly
  changing volume, but it needs a repository of chunks that every backup
  refers to, which is restic's model. RFC 0009 §8 keeps it out until a
  measurement makes full copies painful, because restic brings its own key
  and its own retention. Compression is per backup, so none of that applies.

## 6. Tests

- **Round trip, per kind.** A backup with a hook artifact, two volumes and the
  configuration restores byte for byte. Each record carries `zstd` and the
  logical size it inflated to, and the export's record carries neither.
- **An old backup, a new manager.** A schema-4 backup, uncompressed and
  written in the old shape by a fixture, restores unchanged through the same
  `Restore`, beside `TestASchemaOneBackupStillRestores`. The real-database
  suite takes a schema-4 backup of Postgres and restores it the same way.
- **A new backup, an old manager.** Every manifest P1 writes carries schema
  5 (pinned). `readManifest` refuses a schema above its own with
  `ErrIncompatible` and the upgrade hint, which is the same code an older
  manager runs with 4 in place of 5. The acceptance lane also builds the
  newest release tag, runs its `backup restore` against a backup this branch
  wrote, and asserts the exit code and the "written by a newer manager"
  message. Where the lane cannot build a tag, the first two stand, and the
  gap is logged.
- **A bomb.** A component whose stream inflates past its `logical_size` is
  refused, and the test asserts the refusal names the size step, the
  staging directory is gone, and no volume was written. A frame asking for a
  window over the cap is refused the same way. A stream that ends short of
  its record is refused. A manifest whose logical sizes exceed the injected
  free space is refused before `stage` creates its directory, naming both
  figures. So are a negative `logical_size`, one at the top of the integer
  range, a set whose sum overflows, and an uncompressed record whose
  manifest `size` is 0 while its stored file is larger than the free space.
- **The record's closed set.** An unknown `compression`, `zstd` on an
  unencrypted record, `zstd` without `logical_size`, and an export claiming
  compression are each refused, each naming what it found.
- **Targets.** The contract suite pushes, lists, fetches and verifies a
  compressed backup on every adapter. `sameComponents` refuses a listing and
  a copy that disagree on `compression` or `logical_size`.
- **`doctor`.** With a stored size that fits and a logical size that does
  not, the next-backup branch warns. With free space between the logical
  total and the total plus the largest component, it warns too, as the
  capture would refuse. A schema-4 history is judged by its stored total and
  largest stored component.
- **Surfacing (P2).** `backup list` plain and JSON, with the new column last
  and empty for an old backup; the summary line; `backup inspect` on a mixed
  backup, plain and JSON.
- **Not tested:** throughput and memory as numbers. §3.4 measured them and a
  CI runner cannot reproduce them. The window cap and concurrency 1 are
  options, pinned by the tests above.

## 7. Docs

- [`pages/docs/operating/backups.md`](../pages/docs/operating/backups.md):
  the layout example gains `.zst`. "Everything in a backup is encrypted
  except its manifest" says it is compressed first, and why that changes
  nothing about who can read it. The Size section says that a backup is
  stored compressed, that a restore needs the logical size free and refuses
  before staging when it is not, and that a capture still needs the
  uncompressed size free while it runs.
- [`pages/docs/operating/recovering-a-lost-machine.md`](../pages/docs/operating/recovering-a-lost-machine.md):
  the by-hand recipe notes that a `.zst.age` component needs `zstd -d`
  after `age --decrypt`.
- [`pages/docs/operating/upgrading-the-manager.md`](../pages/docs/operating/upgrading-the-manager.md),
  "Going back": an older manager refuses a backup a newer one took, as it
  refuses newer state, and its `backup list` does not show it.
- [`pages/docs/reference/commands.md`](../pages/docs/reference/commands.md):
  `backup list`'s column and `backup inspect` (P2).
- [`pages/docs/reference/backup-targets.md`](../pages/docs/reference/backup-targets.md)
  and [`objects-on-a-target.md`](../pages/docs/reference/objects-on-a-target.md):
  the stored names.
- [`pages/docs/explanation/what-is-tested.md`](../pages/docs/explanation/what-is-tested.md):
  rows for "a compressed backup restores byte for byte", "a component that
  inflates past its record is refused before it fills the disk" and "a
  backup from a newer manager is refused by version".
- The changelog's upgrade notes name the schema bump and what going back
  costs.

## 8. Out of scope

- **Streaming a volume from the helper into the encoder.** It would remove
  the uncompressed tar from disk during a capture: the capture's peak, and
  the window in which plaintext sits in the backup directory. It changes
  `CaptureVolume`'s contract and the capture's space check, and a hook's
  artifacts would still be plaintext files. What would change it: a machine
  whose disk fits the compressed backups and not one uncompressed capture.
- **Restoring a sparse file sparse.** A restore writes holes back as zeros,
  as it does today, so a restored volume needs its apparent size free. That
  is the restore helper's `tar`, not the stored bytes.
- **Dedup, incremental backups, restic.** RFC 0009 §8 stands for all three.
- **A level or a switch an operator sets.** Nothing measured needs one
  (decisions 4 and 7). The level is not in the format, so a later release can
  change it, or add a setting, without a bump.
- **Compressing anything else age encrypts here** (state, facts, support
  bundles, which are zstd archives already). Each is kilobytes, or already
  compressed.

## 9. Risks

- **Going back hides backups.** An older manager refuses a schema-5 backup on
  `restore` and `verify`, and its `List` skips a manifest it cannot read
  (`backup.go:820-826`), so `backup list` does not show it, retention does
  not count it, and `doctor` may report no recent backup. Schema 5 is the
  first backup bump a released manager meets, and this refusal is the one
  every release since v0.1.0 was built to give. Going back is a reinstall
  whose docs already warn that state moves forward only. The upgrade notes
  say it for backups explicitly.
- **Size reveals compressibility.** Compressing before encrypting lets
  whoever can see stored sizes, on a target for instance, learn how
  compressible each component was, which is the length side-channel behind
  CRIME. Exploiting it takes an attacker who can inject data next to a
  secret in the same component and observe one size per backup, with every
  other change in that night's data as noise. Accepted, and named in the
  backups docs. Today's sizes already reveal how large each component is.
- **The free-space check covers staging, not the volume.** It is exact for
  what `stage` writes. Where the backup store and the runtime's volumes
  share a filesystem, the restore helper then writes a volume's contents
  beside its staged tar, which the check does not count, as nothing does
  today. A restore that runs out of space there fails as it does today,
  with the volume partly written and RFC 0051's resume to finish it.
- **A lower stored size reads as a smaller backup.** An operator sizing a
  disk for a restore from `backup list` would read the stored figure. The
  `logical` column and the docs say which figure a restore needs.
- **Compression is the codec's work, on the manager's CPU.** At level 3 and
  one core, about 400 MiB/s on dense data, after the services have resumed
  (§3.1). A 2 GB backup spends about five seconds on it.

## 10. Unresolved questions

None. Decisions 4–8, 13, 14 and 21 were `OPEN` and are ruled as leaned.
§3.4 measured what the leans of 4, 5 and 7 rest on, and contradicted none of
them; the others needed no measurement. Not measured: a real `pg_dump` artifact and a Parquet volume.
The gzipped WAL stands for both, as already-compressed data, and §3.4's
assertion is about exactly that case.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `LOCKED` | **Compress, then encrypt, per component, in one stream, at the engine's two chokepoints** (§5.1). `encryptFile` (`backup.go:771-803`) puts a zstd encoder between the plaintext and age's writer; `decryptComponent` (`:1080-1109`) puts the decoder between age's reader and the staged file. Stored bytes are `age(zstd(plaintext))`. Hooks, the volume helper, targets and `agecrypt` do not change. Locked because a new manager reads every old backup forever (`:41-47`): a second layering later would be a third format to read, not a replacement. |
| 2 | `LOCKED` | **The record and the bump** (§5.3). A component record gains `compression`, a closed set (absent or `zstd`), and `logical_size`, the bytes it decompresses to. `size` and `sha256` stay the stored bytes. `BackupManifestSchemaVersion` becomes 5, so every released manager refuses such a backup by version (`backup.go:1325-1330`). A reader refuses an unknown `compression`, `zstd` on an unencrypted record, and `zstd` without `logical_size`, each by name. Locked for the same reason as row 1, and because `size`'s meaning is what `backup verify`, every target and `sameComponents` compare without a key. *(Refined by decisions 22, 24 and 29.)* |
| 3 | `ASSUMED` | **zstd, through klauspost/compress**, a direct dependency already (`go.mod:17`) that encodes and decodes this repository's archives (`archive_write.go:76`, `archive.go:36-42`). Not gzip: 1.8× larger on the light volume and 40× on the sparse one (§3.4). No new dependency. |
| 4 | `ASSUMED` | **The level.** **Lean:** `SpeedDefault` (zstd level 3), fixed in code with no setting. Against Fastest, dense data is 5% smaller and the light volume 22% smaller, at 417 against 523 MiB/s. Better saves 3–5% more at about half the speed, Best 10% at 47 MiB/s and twice the memory (§3.4). The level is not in the format, so a later release changes it without a bump. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 5 | `ASSUMED` | **Concurrency.** **Lean:** 1, for the encoder and the decoder, as release archives are written (`archive_write.go:76`). A stream encoder's concurrency overlaps encoding with writing and nothing more: 16 gave 16% more at level 3 (483 against 417 MiB/s) for the same memory. A backup runs beside the product it is backing up, and one core leaves the rest to it. Peak memory stays under 28 MiB for the whole process at any input size (§3.4). Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 6 | `ASSUMED` | **Which components.** **Lean:** every component encrypted to the deployment's recipients, meaning hook artifacts, volumes, configuration and the release manifest, which are exactly what `stage` decrypts. The export is never compressed (§5.2). It is kilobytes, its reader decrypts into memory (`recovery_backup.go:343-350`), and an older manager still imports identity from a newer backup through it (`:219`). That reader refuses an export record claiming compression, as it refuses an unencrypted one (`:336-341`). No size threshold: the configuration files gain nothing, and a threshold would be a rule in the format. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 7 | `ASSUMED` | **Always on, no switch, no skip.** **Lean:** every backup compresses, with no vendor opt-out in the manifest, no operator setting and no trial-and-skip. §3.4's assertion holds: data that does not compress grows 0.0023%, and compressing then encrypting it runs at 64% of age alone, 1,336 MiB/s. zstd stores a block it cannot shrink as it is, at 128 KiB granularity, which no per-volume flag could match on a mixed volume. An opt-out would be a manifest key (RFC 0018) bought for nothing measured. What would reopen it: a measured volume where compression is the backup's bottleneck. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 8 | `ASSUMED` | **Stored names.** **Lean:** `.zst` before `.age` (`database.sql.zst.age`, `volumes/pgdata.tar.zst.age`), so a name tells an operator decrypting by hand what `age --decrypt` yields. The record decides, never the name, as for `encryption` (`ports/backup.go:256-262`). One helper derives the staged name from the record, and `decryptComponent` (`backup.go:1089`) and `restoreVolumes` (`hookbackup/volumes.go:679`) both call it. Alternative: keep `.age` alone, with fewer names changed and a by-hand decrypt that yields a zstd stream named `.tar`. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 9 | `ASSUMED` | **Old backups are read unchanged and never rewritten.** A record with no `compression` is restored as today, from schema 1 on. Retention ages the uncompressed backups out, and no migration recompresses them: rewriting a backup in place opens a window in which it is neither the old copy nor the new one. |
| 10 | `LOCKED` | **A restore bounds what it inflates** (§5.5). The decoder's window is capped at 64 MiB, as `archive.go:42` caps archives. A component inflates to exactly `logical_size`: one byte past it refuses, and so does ending short. A `logical_size` below zero, or too large for `logical_size + 1`, is refused by name before it is used. Before staging anything, the sum of what this restore stages (`logical_size`, or for an uncompressed component the stored file's size as found on disk, never the manifest's `size`, which may be 0) is summed saturating and must fit the free space where it stages, or the restore is refused, naming both figures; unmeasurable free space refuses too. The stored size errs high by age's overhead, about 0.02%. `backup.json` is unsigned, a target's copy may be written by somebody else, and anyone holding the public recipients can produce a valid ciphertext, so the bound is the reader's (RFC 0018 decision 7). Locked because a later relaxation would turn every target writer into somebody who can fill this machine's disk. |
| 11 | `ASSUMED` | **Digests stay over the stored bytes, and no plaintext digest is added** (§5.8). `backup verify` keeps needing no key. Damage to the plaintext is caught by age's authentication and zstd's frame checksum. A plaintext digest in the unsigned manifest would not stop a writer of the manifest who can also encrypt to the public recipients. |
| 12 | `ASSUMED` | **Targets, retention and verification are unchanged** (§5.8), except that `sameComponents` (`targets.go:1345`) also compares `compression` and `logical_size` between a listing and the copy that arrived. A target carries the stored bytes, so it carries them compressed. Retention counts backups, as before. |
| 13 | `ASSUMED` | **What SIZE means.** **Lean:** the stored bytes, unchanged, in `backup list`, the console's backups panel and the summary after `backup` (§5.6). That is what the disk holds, what pruning frees and what a target bills. Beside it, `BackupRef` gains `logical_size` (`omitempty`, summed from the manifest `List` already reads), `backup list` gains a last, non-essential column `logical`, empty before schema 5, and the summary reads `(3.7MiB, 177.2MiB before compression)`. Last, because the plain table is parsed and no existing column may move. Alternative: SIZE becomes the logical size, which would make it disagree with `du` and with what pruning frees. Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(Refined by decisions 31 and 32.)* |
| 14 | `ASSUMED` | **Per-component sizes.** **Lean:** a new read-only `backup inspect [backup-id]` over `Engine.Inspect` (`backup.go:837`): one row per component with path, stored size, logical size, compression and, for a volume, its name and consistency, then what was not captured; `--json` emits the manifest. Local only, since `backup list --remote --json` already prints remote manifests. Built in P2. Alternative: widen the summary after `backup`, which is a line about what just happened, and with six volumes stops being read. Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(Refined by decision 33.)* |
| 15 | `ASSUMED` | **`doctor`'s next-backup branch asks for what the capture will reserve** (§5.7). `backup.growth`'s second branch (`doctor.go:2792`) compares free space with the largest backup's logical total plus its largest logical component, summed saturating, because a capture writes everything uncompressed and then each stored copy beside its plaintext, and its own check reserves the total plus the largest once more (`hookbackup/volumes.go:264-275`). Before schema 5, the stored total and largest stored component stand in, which closes the same gap for today's backups. The figures are read from each retained backup's manifest through `Backup.Inspect`, so P1 needs no field on `BackupRef`. The retained-set branch keeps stored sizes. Shipped with the writer, since that is when stored and logical diverge. *(Refined by decisions 28 and 30.)* |
| 16 | `ASSUMED` | **The capture is unchanged** (§5.8). Volumes are tarred whole to disk before compression, so a capture's peak and its space check (`hookbackup/volumes.go:243-275`) stay as they are; for data that compresses, the check's reservation for encryption is now larger than needed, the direction RFC 0010 errs in. Streaming the helper into the encoder is §8's follow-up. |
| 17 | `ASSUMED` | **No sparse-aware `tar`** (§5.9). Compression stores a 100 MiB hole in 11,332 bytes and also stores written zeros, WAL and text, which `tar -S` would not touch. A different `tar` would enlarge the helper RFC 0010 decision 7 pins for being small. A restore still writes holes back as zeros (§8). |
| 18 | `ASSUMED` | **The engine skips nothing inside a volume** (§5.9). Not `pg_wal`, not index files, not any path it might guess is regenerable: a cold data directory without its WAL does not start, and which paths are safe to drop is the product's knowledge, given through its hook and `exclude`. The engine knows nothing about Postgres by design (`backup.go:4-9`). |
| 19 | `ASSUMED` | **No dedup and no incremental backups.** RFC 0009 §8's restic conversation stands for both: they need a repository, its key and its retention. Compression is per backup and needs none of them. |
| 20 | `ASSUMED` | **RFC 0009 decision 9 is superseded for compression alone.** Its "no dedup, no incremental … and no restic" stands. RFC 0009 gains decision 10, saying so and citing this RFC, and its decision 9 is marked superseded. Nothing in it is rewritten. |
| 21 | `ASSUMED` | **Release order.** **Lean:** the reader and the writer ship in one release (P1), as schemas 2, 3 and 4 each arrived with their writer (all before v0.1.0). RFC 0076 row 2 (`LOCKED`, readers before writers) binds "every change under 0077 and 0078" (0076 §5.1), and its condition already holds here: every release since v0.1.0 refuses a newer backup schema by version (`backup.go:1325`), so 5 is refused cleanly by every manager that may meet it. What a separate reader release would buy is a manager moved back by one release that still restores; going back is a reinstall whose docs warn that state moves forward only, and §9 names the cost. Alternative: a P0 that reads schema 5 while writing 4, as RFC 0077 row 18 does for fleet rows, a release before P1 writes it. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 22 | `ASSUMED` | *(2026-12-06, from P1's build; see `logs/rfc-0081.md`, the unlisted spec-gap entry at 2026-12-05T18:13:41Z on which reader refuses)* **Refines decision 2: where a record is refused.** Where components are read, not in `readManifest`, which would hide the backup from `backup list`, since that skips any manifest it cannot read. A restore refuses a record it restores, before verification and staging; `backup verify` refuses any record. A damaged record on a component a restore leaves out does not block the rest, as for volume metadata. *(Refined by decision 27.)* |
| 23 | `ASSUMED` | *(2026-12-06, from P1's build; see `logs/rfc-0081.md`, the unlisted discovery entry at 2026-12-05T18:13:41Z)* **No older release runs against a schema-5 backup in the acceptance lane while that release refuses the installation state this one writes.** §6's step, the newest release tag restoring a backup this branch wrote, cannot reach `backup.json`: v0.22.0 reads installation state 27, `main` writes 28, and it refuses the machine first (#551), so the step would assert the state's refusal under the backup's message. `readManifest`'s refusal of a schema above its own and the pinned schema 5 stand for it. |
| 24 | `ASSUMED` | *(2026-12-06, from P1's build; see `logs/rfc-0081.md`, the unlisted spec-gap entry at 2026-12-05T18:13:41Z on `logical_size` without compression)* **Refines decision 2: `logical_size` on an uncompressed record is ignored, not refused.** No bound, sum or display reads it there. The free-space sum takes an uncompressed component's stored file, never a manifest figure. |
| 25 | `ASSUMED` | *(2026-12-06, from P1's build; see `logs/rfc-0081.md`, the unlisted discovery entry at 2026-12-05T18:22:15Z)* **The record check is one function, `BackupManifest.CheckStorage` in `ports`.** The engine's `Restore` and `Verify` call it, and so does the verifier a fetch uses on a machine with no release, which makes the same checks as the engine's `Verify` and cannot import the engine. Every keyless reader of a manifest refuses the same records. |
| 26 | `ASSUMED` | *(2026-12-06, from P1's build; see `logs/rfc-0081.md`, the decision 10 entry and the unlisted discovery entry at 2026-12-05T18:33:08Z)* **A later change checks the staging space before the services stop as well.** Decision 10's check runs in `stage`, which `morzer restore` reaches only inside restore-volumes, after stop-services. A restore that will not fit is refused with nothing staged or written, but with the product stopped and the restore needing a person. The later change runs the same check in a step before stop-services, from one function `stage` also calls, so such a restore is refused with the product still up. Until then the refusal comes from inside restore-volumes, and the docs say so. *(Refined by decisions 34, 35 and 37.)* |
| 27 | `ASSUMED` | *(2026-12-06, from P1's build; see `logs/rfc-0081.md`, the unlisted discovery entry at 2026-12-05T18:42:24Z)* **Refines decision 22: every restore checks every record.** `morzer restore` runs verify-backup first, and `backup verify` checks the storage record of every component, the volumes included. A restore of the database alone, out of a backup whose volume record is damaged, is refused before the services stop, as one whose volume bytes are damaged already is. Decision 22's last sentence holds for the engine's `Restore` called alone. |
| 28 | `ASSUMED` | *(2026-12-06, from P1's build; see `logs/rfc-0081.md`, the decision 15 entry at 2026-12-05T18:42:24Z)* **Refines decision 15: a damaged figure errs towards the warning.** In `doctor`'s reservation, a compressed record whose logical size is below zero counts at its stored size, and a stored size below zero counts as zero. `doctor` reads manifests without the record check, and a figure below zero summed as found would lower the reservation and could turn the warning off. |
| 29 | `LOCKED` | *(2026-12-06, from the review of P1 in #588; see `logs/rfc-0081.md`, the unlisted spec-gap entry at 2026-12-06T01:37:27Z)* **Refines decision 2: `zstd` on any record not encrypted with age is refused.** Decision 2's "`zstd` on an unencrypted record" reads "`zstd` on a record not encrypted with age". age is the only encryption a manager compresses inside, and the only one a restore stages: a record under any other encryption was skipped by `stage`, and the restore returned success without the component. The stricter reading refuses only records no manager writes. Locked by the author 2026-12-06, as decision 2 is. |
| 30 | `ASSUMED` | *(2026-12-06, from the review of P1 in #588; see `logs/rfc-0081.md`, the decision 15 entry at 2026-12-06T01:37:27Z)* **Refines decision 15: the reservation is never below the stored size of the backup it is estimated from.** A manifest naming fewer components than its directory holds made the logical figure smaller than the stored size, down to zero, where the check before compression compared the stored size. `doctor` says no less than it did before compression. |
| 31 | `ASSUMED` | *(2026-12-06, from P2's build; see `logs/rfc-0081.md`, the unlisted spec-gap entry at 2026-12-06T11:24:51Z on when `logical_size` is set)* **Refines decision 13: `logical_size` is set only when the backup records at least one compressed component.** Otherwise it is absent, as it is for every backup before schema 5. A backup holding only the export, the one component never compressed, then carries no logical figure, and the summary does not say "before compression" of a backup nothing was compressed in. |
| 32 | `ASSUMED` | *(2026-12-06, from P2's build; see `logs/rfc-0081.md`, the unlisted spec-gap entry at 2026-12-06T11:24:51Z on how `logical_size` is summed)* **Refines decision 13: `logical_size` counts each record as `doctor`'s reservation does (decision 28), summed without overflow, through one method both call.** `backup list` reads manifests without the record check, so a figure below zero summed as found would lower the total or wrap it. |
| 33 | `ASSUMED` | *(2026-12-06, from P2's build; see `logs/rfc-0081.md`, the unlisted spec-gap entry at 2026-12-06T11:24:51Z on what `backup inspect` shows)* **Refines decision 14: `backup inspect` shows the manifest as found, with no record check.** Its first line names the backup, the installation, when it was taken, the release and the manifest schema. A record without compression has empty logical and compression cells, since decision 24 has no display read `logical_size` there. A damaged figure is shown, and `backup verify` is what refuses it. |
| 34 | `ASSUMED` | *(2026-12-06, from P2's build; see `logs/rfc-0081.md`, the unlisted spec-gap entry at 2026-12-06T11:24:51Z on the step that checks before the stop)* **Refines decision 26: the check before the stop is a step of its own, `check-space`, between `check-compatibility` and `stop-services`.** Folding it into `check-compatibility` would keep the step list but journal a space refusal as a compatibility check. A new step changes the list, and the engine refuses to resume an operation whose journaled list differs, so `--resume` refuses a restore interrupted under a manager without the step, and the restore is started afresh, as RFC 0036's step was accepted for `update`. *(Refined by decision 36.)* |
| 35 | `ASSUMED` | *(2026-12-06, from P2's build; see `logs/rfc-0081.md`, the unlisted spec-gap entry at 2026-12-06T11:24:51Z on what the step asks)* **Refines decision 26: the step checks each part a restore stages, the volumes and then the hook's components, each against the free space, through `BackupEngine.CheckStagingSpace`.** A restore stages them in separate steps, removing each before the next begins, so checking their sum would refuse a restore that fits. It uses the selection `stage` uses, which leaves out the hook's components when the hook does not run; `stage` staged them anyway before. The check is a method on the engine port, since `ops` cannot import the engine. |
| 36 | `ASSUMED` | *(2026-12-06, from the review of P2 in #602; see `logs/rfc-0081.md`, the unlisted discovery entry at 2026-12-06T12:34:05Z on stale staging)* **Refines decision 34: `CheckStagingSpace` removes what a killed restore staged before it measures, as `Restore` does, and changes nothing else.** Without that, the stale staging counted as taken and refused every later restore before `Restore` could reclaim it. The step is no longer read-only in the sense decision 34's entry said: it touches nothing of the product's, and removes only the manager's own stale plaintext, under the deployment lock. A dry run does not run it. |
| 37 | `ASSUMED` | *(2026-12-06, from the review of P2 in #602; see `logs/rfc-0081.md`, the unlisted discovery entry at 2026-12-06T12:34:05Z on a resume)* **Refines decision 26: a resume of a restore that stopped nothing checks the staging space again before anything runs; a resume past the stop does not.** A restore cut off after `check-space` resumed at `stop-services` without the check, however long it had waited, and could stop the services and then be refused by the data step. Past the stop, the data already put back takes the space and the backup may be gone. |

## 12. Phasing

Each phase is one PR.

- **P1 — write, read, bound.** Rows 1–12 and 15: the encoder and the
  decoder at the two chokepoints, the record's two fields, schema 5 and its
  refusals, the export left alone and refused when it claims compression,
  `.zst` names and the one helper, the restore's three bounds,
  `sameComponents`, `doctor`'s next-backup branch, and §6's tests except
  surfacing. The operating docs, the upgrade notes and the claims rows ship
  with it, since a backup that is suddenly forty times smaller has to be
  explained by the release that makes it so.
- **P2 — surfacing.** Rows 13 and 14: `logical_size` on `BackupRef`, the
  `logical` column, the summary line, and `backup inspect`, with the
  commands reference. Needs P1's field and nothing else.

Neither is scheduled. P1 is independent of RFC 0077, which changes the
recipients of the same `encryptFile` call. Whichever lands second rebases
onto the other, and neither changes a field the other reads.
