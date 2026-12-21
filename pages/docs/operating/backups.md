---
title: Backups and restore
icon: lucide/archive
summary: Taking backups, what is in one, and the restore that is the way back from a failed update
---

# Backups and restore

```sh
morzer backup --reason "before the 1.4 upgrade"
morzer backup list
morzer backup verify <id>
```

The manager does not know how to back your product up — it coordinates the
release's own `backup` hook, wraps what that produces in a self-describing
manifest, and verifies the checksums by re-reading what was written. It does
know how to read the project's **volumes**, which is the part the hook usually
forgets.

## A backup is an identity artifact

Every backup carries the deployment's identity as well as its data: the
installation record, the encrypted secret state, and the list of who can
decrypt it. That is what makes [recovering a lost
machine](recovering-a-lost-machine.md) a matter of a recovery key and a backup
rather than a recovery key, a backup and an export somebody remembered to take.

It changes where you should be willing to store one.

**The identity part is encrypted to the recovery keys alone** — not to the
machine's own key like every other component. The machine that wrote the backup
cannot read it. So compromising the live host, which is the one that is online
and attackable, yields the data and not the ability to become the deployment;
only the offline key opens that, and by construction the offline key is not on
the machine.

What that does not remove:

- **An attacker with backup read access *and* the recovery key gets
  everything** — the installation, the secrets, and the credentials for the
  backup target itself. This was nearly true before (the secret state was
  already in every backup); what changed is that it now takes one command
  rather than manual `sops` work.
- **Retention multiplies the copies.** Thirty nightly backups are thirty copies
  of the identity bundle where there used to be one export file.

An installation with no recovery recipient gets **no** identity in its backups,
rather than one encrypted to the key that would die with the machine. `morzer
doctor` reports that as `secrets.recovery-recipient`.

## What a backup contains

| Component | Comes from |
| --- | --- |
| `database` | the release's backup hook |
| `files` | the release's backup hook |
| `volumes` | the project's named volumes, read by the manager |
| `config` | the operator-facing files as they stood — **forensic, not recoverable** |
| `export` | the installation identity: the authoritative record, the encrypted secret state, and who can decrypt it |
| `manifest` | the release identity, schema version, checksums, installation id |
| ~~`secrets`~~ | **retired.** `export` carries the same state byte for byte, plus the recipient roles |

`config` and `export` look similar and are not. `config` holds
`installation.yaml`, the report an operator reads — and `doctor` ships a
`config.installation-file` check for it disagreeing with the authoritative
state, which is exactly what makes it useful in an incident review and useless
for rebuilding a machine. `export` is the authoritative record. Naming both
roles is what turns a trap into two labelled artifacts.

`--component secrets` is still accepted, because a restore reads backups this
manager did not write. On a recent backup it selects nothing.

A release that declares
[`backup.data: none`](../reference/manifest.md#a-product-that-keeps-no-data) has
no `database`, `files` or `volumes` to give. Its backups hold `config`,
`manifest` and, with a recovery key, `export`, and one is still taken before
every update.

The manifest is what makes a backup self-describing: which release took it,
which database schema was current, and which installation it belongs to.
`morzer backup inspect` shows it: which backup it is, then each component
with the size it is stored at and the size it holds before compression, the
volume it holds and how consistent the copy is, then what was not captured and
why. It reads only the manifest, so it needs no key, and `--json` prints the
manifest itself. That is where to look when a backup is larger than expected,
to find which volume made it so.

## Volumes

A backup hook is usually written by somebody thinking about the database. They
do not think about the uploads volume, the generated thumbnails, the certificate
store, or the queue's spool directory — and nobody notices until a restore
produces a working database and an application with no files.

So the manager reads the project's named volumes itself. Each becomes one
component.

Every example below is the same deployment: four named volumes — `uploads`,
`caddy_data`, `spool` and `pgdata` — and one bind mount at `/srv/legacy`. The
release excludes `pgdata`, which is why three volumes end up in the backup and
the bind mount is not one of them:

```
20260805T174743Z/
  backup.json
  database.sql.zst.age            from the hook
  volumes/caddy_data.tar.zst.age  read by the manager
  volumes/spool.tar.zst.age
  volumes/uploads.tar.zst.age
```

Each name says what was done to it: compressed with zstd (`.zst`), then
encrypted (`.age`). A backup taken by morzer 0.22 or earlier has `.age` alone,
and restores the same way.

This also means a release that ships **no backup hook at all** can still produce
a restorable backup, which it previously could not — as long as there is
something for the manager to capture. A release with no hook *and* no named
volume produces no backup: `morzer backup` refuses rather than writing a
directory holding your configuration and none of your product's data. Bind
mounts and excluded volumes do not count towards it.

!!! warning "This does not replace your database backup"

    Copying a volume while something is writing to it gives you a
    **crash-consistent** copy — byte-for-byte what a power cut would have left,
    not what a clean shutdown would have. Postgres will usually replay its WAL
    and come up, because that is what it is built to do. *Usually* is not a
    property a restore should have, and other engines vary.

    Anything with a transaction log stays the backup hook's job. Volumes cover
    what the hook does not.

### Cold by default, hot only when the release says so

A volume the release has **not** classified is captured **cold**: the services
that mount it are stopped for the duration of the copy, and started again
afterwards. Nothing is writing, so the copy is exactly what a clean shutdown
would have left.

A release can declare that a volume is safe to read live:

```yaml
backup:
  volumes:
    uploads:    { consistency: hot }     # write-once files
    caddy_data: { consistency: hot }
    pgdata:     { consistency: exclude } # the backup hook owns this
```

Nothing is said about `spool`, so `spool` is the one this deployment stops for.

`hot` is a claim the **vendor** makes about their own product, not a guess the
manager makes on their behalf — which is why the default is the slow one. The
backup manifest records which claim applied to each volume, so a post-incident
review can see what was promised.

Only the services that mount a cold volume are stopped, and they are all stopped
once rather than once per volume — so capturing a certificate store stops the
web server, not the database. Services that are already stopped are left alone:
a backup never starts something you had deliberately taken down.

A **paused** service is not stopped, but it is not ignored either. It still
holds the volume open, frozen mid-write, so it is stopped for the copy like a
running one — and comes back running rather than paused.

!!! tip "If the pause is longer than you expect"

    A container is stopped with `SIGTERM` and then killed after two minutes. A
    process that does not handle `SIGTERM` — a shell loop, or anything running
    as PID 1 without a signal handler — never sees it, so the stop waits out the
    whole two minutes before killing it.

    That cost is per backup, not per volume. If a cold capture takes minutes
    where it should take seconds, the service is ignoring `SIGTERM`, and
    `init: true` or a `stop_signal` in the release's Compose file is the fix.

### When you cannot afford the downtime

```sh
morzer backup --no-downtime
```

`--no-downtime` skips volumes that would need their services stopped, and
**names them in the backup manifest** rather than capturing them live. They are
never silently downgraded to a hot copy: that would be the manager making the
vendor's claim for them, which is the one thing this design refuses to do.

`morzer backup` tells you either way. The ordinary run, which stops whatever
mounts `spool` for as long as the copy takes:

```
backup 20260805T174743Z created (1.4GiB, 9.6GiB before compression),
  3 volume(s): 1 cold, 2 hot, not captured: pgdata, /srv/legacy
```

and the same deployment with the flag, which stops nothing and says what that
cost:

```
backup 20260805T181102Z created (1.2GiB, 8.1GiB before compression),
  2 volume(s) captured hot, not captured: pgdata, spool, /srv/legacy
```

### What is never captured

- **Bind mounts.** A bind mount points at an arbitrary host path — it can be
  `/`, it can be a network mount, it can be shared with something the manager
  knows nothing about. They are reported in the backup manifest and in
  `morzer doctor`, never copied. Copying one is yours to arrange. `doctor`
  leaves out the ones morzer puts back itself: a file the release renders, a
  path in the release's directory, and the rendered secrets.
- **Volumes the release excludes.** `consistency: exclude` is the vendor saying
  their backup hook owns that data.
- **`tmpfs` mounts**, which hold nothing that outlives the container.
- **Anonymous volumes** — a mount written `- /data` rather than `- data:/data`.
  These *do* persist, which is what makes them worth reporting: the runtime
  invents a name that changes when the container is recreated, so there is no
  stable target a restore could write back into. `morzer doctor` names them, and
  the remedy belongs to the vendor — give the volume a name.

`morzer doctor` reports all of this, so you find out while you can do something
about it:

```text
[warn] every named volume is covered by a backup
       3 of 4 named volume(s) captured -- pgdata excluded by the release;
       /srv/legacy are bind mounts and are never captured
       → an excluded volume is the vendor saying its backup hook owns that
         data; a bind mount is yours to copy. Make sure something does.
```

Three of four, not two: `doctor` counts what a backup is configured to capture,
and `--no-downtime` is a decision made per run rather than something the
deployment records. A volume that the flag skips still counts as covered here.

### Restoring a volume

A volume is **replaced**, not merged: after a restore it holds exactly what the
backup held. A volume left holding files the backup does not contain, beside a
database restored to an exact moment, is how a record without its file is made.

The volume is emptied *before* the backup is extracted into it, so a failure
partway through leaves neither the old contents nor all of the new ones, and
there is nothing to roll back to. The backup is verified and decrypted before
anything is emptied, so the usual answer to a failure here is to run the same
restore again.

Restoring into a volume is **refused while any service that mounts it still
holds it open**, named by service and by the state it is in — untarring into a
volume a container has open is how a restore corrupts the thing it was
restoring. Paused counts as holding it open. `morzer restore` stops the services
for you, so seeing this message means something was still up.

### The helper image

Volumes are read and written through a small container (`busybox`, pinned by
digest) rather than through the host's storage directory, which is an
implementation detail and is unreadable under a rootless or remote daemon.

That is one more image to have locally. An `apply` or `update` that pulls the
release's images from a registry pulls the helper too, so a machine with a
network has it before its first backup. A backup that captures volumes pulls it
first when it is missing, as an `update` does before its pre-update backup, so
`docker image prune -a`, which removes the unused helper between backups, does
not stop the next one. A restore that writes volumes back pulls it the same
way, before it stops the product. That pull gives up after two minutes. If it
fails, for example because your registry mirror does not carry busybox, `apply`
and `update` warn and carry on, and a backup or a restore refuses with the
command to pull it: a backup rather than failing with a registry error halfway
through, a restore before it stops the product. `restore --resume` asks again
before it writes any volume, so a helper removed while a restore waited to be
resumed is refused the same way.

On a machine that pulls nothing, `morzer doctor` reports the helper when it is
absent, with the command to pull it — ask **before** you disconnect the
machine, not during a backup:

```sh
docker pull busybox@sha256:...   # doctor prints the exact reference
```

If your registry does not carry busybox, name a different image. Any image with
a POSIX `tar`, `du`, `find`, `wc` and `sh` will do — `find` and `wc` are for the
size check, which counts a volume's entries to bound what `tar` adds on top of
them. An image missing them measures nothing, and a backup that cannot be
measured is refused rather than started. On a Mac it needs `ls`, `mktemp` and
`rm` too, for `doctor`'s [file-sharing check](../reference/commands.md#on-a-mac),
and `timeout`, `wget` and busybox's `nc` with `-l`, `-k`, `-s`, `-p` and `-e`,
for the relay a release's [bundled images](../authoring/bundled-images.md)
load through:

```sh
MORZER_VOLUME_HELPER_IMAGE=registry.internal/toolbox@sha256:... morzer backup
```

An environment variable rather than a setting, because the backup that needs it
is usually the scheduled one — add it to the timer's unit with a drop-in:

```ini
# /etc/systemd/system/demo-backup.service.d/helper-image.conf
[Service]
Environment=MORZER_VOLUME_HELPER_IMAGE=registry.internal/toolbox@sha256:...
```

Pin it by digest. It runs with your data mounted.

See [installing offline](installing-offline.md).

### Size

Volume backups are much larger than database dumps, and retention counts
backups rather than bytes. Two things follow:

- A backup that would not fit is **refused before anything is written or
  stopped**, naming both figures — `needs about 140GiB and 60GiB is free` is a
  better message than `no space left on device` halfway through.
- A volume the manager cannot **measure** is refused the same way and for the
  same reason — starting the copy anyway means finding out it does not fit once
  the services are already stopped. The message names the volume and the remedy,
  which is nearly always the helper image. A measurement that simply did not run
  is not this case: that volume goes unbudgeted and the backup is still taken.
- `morzer doctor` warns when keeping `retention.backups` of them will not fit.

A backup is **stored compressed**. A Postgres volume whose index files were
mostly preallocated went from 186 MB to 3.9 MB, so the size `backup list` shows
is what the backup costs on this disk and on a target, not what it holds. Its
last column, `logical`, is what it holds: the size before compression, empty
for a backup taken before compression. `backup inspect` gives both for each
component. Three figures follow from that:

- **A capture still needs the uncompressed size free while it runs.** Every
  component is written to the backup directory as it is, then compressed and
  encrypted one at a time beside its plaintext. The check above reserves
  everything a capture holds plus one more full copy of its largest component
  for that, and so does `doctor` when it asks whether the next backup fits.
- **A restore needs the uncompressed size of what it puts back.** Each
  component is staged in the backup's directory before it is restored: the
  volumes, then what the restore hook reads. `morzer restore` checks each of
  the two before it stops the services, so a restore that will not fit is
  refused naming both figures with the product still up; free space, or stage
  less by naming what to restore with `--component`. Each is checked again
  just before it is staged, since the space can go in between, and the
  volumes a restore writes may take some of it: refused there, the services
  have stopped, so free the space and finish it as any
  [failed restore](#restoring) is finished.
- **A restore reads no further than the backup says.** How large each component
  is uncompressed is recorded in `backup.json`, and a restore refuses a
  component at the byte that takes it past that figure, and one that ends short
  of it. A backup fetched from a target is one somebody with write access
  to the target could have written.

If a volume is large enough for this to bite, the answers are lower retention,
pushing to a target and pruning locally, or a vendor `exclude`.

## Everything in a backup is encrypted except its manifest

Each component is compressed and then encrypted to the same recipients as the
secret state — this machine's age key plus whatever offline and operator keys
`secret recipients` knows about. Compression happens inside the encryption, so
it changes nothing about who can read a backup. The export is the exception
twice over: it is never compressed, being a few kilobytes, and it is encrypted
to the recovery keys alone, since it is what rebuilds a machine whose own key
is gone. An installation that has no secret state yet, such as one whose
release declares no secrets and that has no recovery key, backs up for this
machine's key alone. So a backup you copy to another machine, upload to a
bucket, or leave on a disk carries no credential and no data with it.

The manifest stays readable on purpose. `morzer backup list` works on a machine
whose key is gone, and an operator looking at a directory of ciphertext can
still tell what it is and which installation it belongs to.

```sh
morzer secret recipients list   # who can read this deployment's backups
```

Two consequences worth knowing before you need them:

- **A backup is readable by the recipients it had when it was taken.** Adding
  a recovery key today does not make yesterday's backups readable by it. Add
  the key first, then take a backup.
- **Verification needs no key.** The checksum is of the stored bytes, so
  `backup verify` detects rot without decrypting anything. Tampering is caught
  separately and more strongly: the encryption is authenticated, so an altered
  backup fails to decrypt rather than restoring altered data.
- **A stored size says how well a component compressed.** Whoever can see the
  sizes on a target can tell a component that compressed well from one that
  did not. Learning a secret from that needs somebody who can put data beside it
  in the same component and watch one size per night, with everything else in
  that night's data as noise. Sizes already said how large each component was.

```sh
morzer backup --component database --component files
```

Limits it, when a full backup is not what you need.

## Verification is not optional

Every backup is re-read and checksummed after it is written, unless you pass
`--no-verify`. A backup nobody has read is a hypothesis, and the moment to test
it is not during a restore.

```sh
morzer backup verify        # the most recent
morzer backup verify <id>   # a specific one
```

Worth running on a schedule against your oldest retained backup, which is the
one most likely to have rotted.

## Retention

Governed by `retention.backups` in the manifest. No command overrides it yet:
`policy.retain_backups` in `installation.yaml` is a report of the recorded
state, and editing it changes nothing (`doctor` says so). **The
most recent backup is never pruned**, whatever the number says.

Pre-update backups are counted apart. The newest three are kept on top of that
number, so the update you just ran can still be undone, and older ones are
pruned like any other backup. A machine that updates every few minutes would
otherwise keep a full backup per update. Change the three with
`retention.pre_update_backups`; **the newest pre-update backup is never
pruned**, so the least it takes is `1`:

```sh
morzer config set retention.pre_update_backups=5
```

Retention runs only once a newer backup exists. `morzer backup` applies it
after the backup it takes. A successful update applies it after its
pre-update backup, on this machine and on each target the copy reached. An
update that took no backup, or failed, prunes nothing.

`--no-prune` skips `morzer backup`'s retention pass for one run.

## Restoring

```sh
morzer restore --force --confirm <installation-id>
morzer restore --backup <id> --force --confirm <installation-id>
morzer restore --force --confirm <id> --identity ~/demo-recovery.key
```

Destructive, and it asks for two things:

- `--force`, which authorises destroying what is currently there.
- `--identity`, when the backup was taken by a machine that no longer exists.
  A rebuilt machine has a new key that was never a recipient of the old
  machine's backups; the offline recovery key is what opens them. See
  [recovering a lost machine](recovering-a-lost-machine.md). A restore whose
  key, the one `--identity` names or this machine's own, is not a recipient of
  what it reads is refused before anything stops, naming `--identity`.
- `--confirm <installation-id>`, typed out. A y/n prompt can be answered by
  reflex; an identifier you have to go and look up cannot.

What it does, in order: verify the backup, check there is room to stage it and
that its key opens it, **stop the services** so nothing is writing, put back the volumes, run the release's restore hook, re-apply the
release over the restored data, its migrations and then its services, and run
the smoke test. The migrations bring a backup taken at an older schema forward
to the installed release's, which is why a backup from an older release is
restored with a warning rather than refused. A backup at a schema newer than
the installed release's `database_schema_max` is refused. So is the database
of a backup taken on a newer release when the installed release declares no
`database_schema_max`, since nothing says it can read that schema. Its volumes
alone are still restored; its files are not, since the restore hook that puts
them back is handed the database dump too. To go back to the older release as
well, return with `morzer rollback --restore`, which restores with that
release's hook and brings it up over the data (see
[Rolling back](rolling-back.md#when-rollback-is-not-the-answer)). A product stopped with
`morzer stop` stays stopped: the restore ends with the restore hook, and
`morzer start` runs the migrations and starts it.

Stopping first is the part that matters. Restored data underneath containers
still holding stale state in memory is a combination that corrupts quietly.

A backup with no `database`, `files` or `volumes` in it, such as one of a
release that keeps no data, has nothing to put back. `restore` says so and
exits 0 before anything is stopped.

So exit 0 alone does not mean data came back. A script that checks a restore,
such as a restore rehearsal, tells the two apart under `--json`: a restore that
ran carries its journal record in `operation`, and one with nothing to put back
has no `operation` at all. Without `--json`, the sentence saying so goes to
stderr.

A backup holding a `database` or `files` is refused before anything stops when
the installed release declares no `restore` operation, after a rollback to an
older release say: only the release's restore hook puts them back, and a
restore that put back the volumes alone would leave the database as it was.
Restore under a release that declares one, or name the components:
`--component volumes` puts back the volumes alone. Without that operation the
volumes are all a restore puts back, so a backup with none is refused before
anything stops too, whatever `--component` names.

A restore whose `--component` puts back nothing of the backup is refused before
anything stops as well, naming what the backup holds and the `--component`
that puts it back: `--component volumes` out of a backup that holds no volumes,
or `--component config` alone, which no restore puts back.

!!! warning "A failed restore needs a human"

    Restore declares that it requires manual intervention on failure. A
    half-restored database is a state no automatic action can repair, so a
    failure exits [12](../reference/exit-codes.md) rather than pretending
    compensation succeeded — and keeps surfacing in `status` and `doctor` until
    you clear it with `morzer status --clear-intervention=<id>`. The services stay
    as they were rather than being started over what the restore wrote, and
    once you clear it, `--resume` continues from the step that failed.

### Resuming an interrupted restore

A restore cut off by ctrl-C, a killed process or a reboot is finished with
`--resume`, which continues from the step that was cut off:

```sh
morzer restore --resume --force --confirm <installation-id>
```

It restores the backup and the components the restore was started with, so
`--backup`, `--component` and `--allow-cross-installation` are refused beside
it. `--force` and `--confirm` are asked again, since a resume may write the
volumes again. Pass `--identity` again if the restore needed it: the key's
path is never written down.

What runs again depends on where the restore stopped:

- **After the data went back**, the resume runs the release's migrations,
  brings it up and runs the smoke test. Nothing is restored twice, and the
  backup is not read again.
- **While the volumes were being written**, it writes them again from the
  start. Each volume is wiped and extracted, so a half-written one is
  replaced. A killed manager can leave its helper container still writing a
  volume; the resume stops it before writing that volume again.
- **At the release's restore hook**, the resume is refused. Its step
  overwrites a database through the release's own hook, no automatic check
  can tell how far that got, and guessing is the one thing this tool will not
  do. Restore again from the start. The exception is a release that declares
  its hook [`restartable`](../reference/manifest.md#operations): the resume runs
  the hook again.

A restore interrupted under a manager whose restore runs other steps, 0.22 or
earlier among them, is refused by `--resume` rather than continued at the wrong
step: restore again from the start.

Retention keeps the backup an unfinished restore reads, so a backup taken in
the meantime cannot prune it.

An interruption is taken literally: nothing is brought back up, because a long
automatic recovery is not what "stop" means. A restore cut off after it
stopped the services leaves the product down, and the refusal it prints names
the two roads forward:

```sh
morzer restore --resume --force --confirm <installation-id>   # finish it
morzer apply     # start the current release again, restore abandoned
```

(`morzer start` instead of `apply` when the product was stopped with
`morzer stop`.) `morzer status` shows where the restore stopped.

A restore cut off once it began writing the volumes holds back `apply`,
`start`, `update` and the start at boot, as one that crashed does, since the
release would run over half-restored data. Their refusal names the same
`--resume`; to abandon the restore instead, run `morzer status
--clear-intervention=<id>` with the id it names before `apply`. Cut off
earlier, while it checked the backup or stopped the services, it left the data
as it was and holds nothing back.

`--resume` continues the newest restore, and no other. When an older restore
is held beside it, or a newer restore finished after it, `status` and the
refusal offer the older one no resume: only `morzer doctor` and
`morzer status --clear-intervention=<id>` naming it.

`apply` abandons the restore for good: a resume is refused once anything but a
backup has run since the restore began. An `apply` may have written to the
volumes the restore already put back, an `update` or a `rollback` would run
another release's hook over data checked for this one, and a `stop` or a
`start` changes what the restore would finish. After any of them, restore
again from the start.

A restore that crashed rather than being interrupted blocks `apply` and
`update` until it is finished or cleared, and their refusal names the same
`--resume`. A restore whose volumes, hook, re-apply or smoke test failed needs
a person, as above, and leaves the product down. Once it is cleared, `--resume`
continues from the step that failed. A failed restore hook is restored again
from the start, unless the release declares it restartable, and the failure
names the command.

### Restoring another machine's backup

Refused by default, before anything stops. Backups are stamped with the
installation they came from, and restoring one deployment's data over another
is almost always a mistake.

If the machine is a rebuild of the one the backup came from, the right answer is
[`installation import`](../reference/installation-commands.md), which restores
the original installation id so the guard never fires.

If you genuinely mean it:

```sh
morzer restore --force --confirm <this machine's id> --allow-cross-installation
```

A separate flag from `--force` on purpose: every restore already requires
forcing, so a shared flag would mean this check could never apply.

## Keeping them somewhere else

A backup on the same disk as the thing it protects is not a backup. A **target**
is somewhere else: another host over SSH, an object store, or a directory on
separate media.

```sh
morzer backup target add file:///mnt/usb/demo-backups
morzer backup target add ssh://backups@nas.internal/srv/demo --credentials backup_ssh
morzer backup target add s3://acme-backups/demo --credentials backup_s3
morzer backup target list
morzer backup target remove file:///mnt/usb/demo-backups
```

Every backup is copied to every configured target after it is verified.
`morzer backup target add` checks the target answers before recording it, so a
typo fails at your terminal rather than during a backup three weeks later, and
`morzer backup target list` shows which of them are reachable right now.

`morzer backup target remove` stops using a target. It deletes nothing that is
already there.

### A push that fails fails the backup

Not a warning. The point of a target is that the data is somewhere your machine
failing does not reach, and a green `backup` on a machine whose backups are all
local is the state this exists to end.

**The local backup is kept.** A failed push leaves you exactly where you were
before you configured a target, plus an error — so the remedy is not to take
another backup. `morzer backup push` retries the copy of a backup you already
have, verifying it again on the way:

```sh
morzer backup push          # retry the most recent
morzer backup push <id>
```

`--no-push` takes a local-only backup for the run, when you already know the
medium is disconnected. It prunes nothing on the targets, which received no
newer backup. `--no-prune-remote` skips the retention pass on the targets;
retention there follows the same policy as locally, runs only on the targets
the backup reached, and never removes the most recent backup or the newest
pre-update backups.

### Credentials

`file://` needs none, which is why it is the target a recovery can always reach.

The others take the `--credentials` flag, naming a secret that holds a small
YAML document. Set it first:

```sh
morzer secret set backup_s3
```

```yaml
access_key_id: AKIA...
secret_access_key: ...
region: eu-central-1      # optional
endpoint: minio.internal  # optional; for anything that is not AWS
```

For `ssh://`:

```yaml
private_key: |
  -----BEGIN OPENSSH PRIVATE KEY-----
  ...
known_hosts: |
  nas.internal ssh-ed25519 AAAA...
```

A name rather than the values, because the URL lives in `installation.yaml`,
which `doctor` prints and support tickets quote. A URL that carries a password
is refused for the same reason.

!!! warning "The host key is required"

    `known_hosts` is not optional and no flag disables checking it. An
    impostor cannot read your backups — they are encrypted to your own
    recipients — but it can accept every push and answer every listing, and you
    would believe you had off-site backups you do not have.

    Get the line with `ssh-keyscan`, then check it against the host itself with
    `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`. A keyscan is only as
    trustworthy as the network you ran it over.

`s3://` speaks to S3 and to everything else that speaks its API: MinIO,
Cloudflare R2, Backblaze B2, and Google Cloud Storage in interoperability mode.
Point `endpoint` at them. The bucket must already exist — the manager will not
create one, because a typo would silently make a new bucket and your backups
would go somewhere nobody is watching.

### Reading a target

```sh
morzer backup list --remote
morzer backup fetch            # the newest on the target
morzer backup fetch <id>
```

`--remote` reads only each backup's manifest, which is the one file in a backup
that is not encrypted — so it works from a machine that has lost every key it
ever had, which is the machine most likely to be running it.

`backup fetch` brings a backup down into this machine's backup store and
verifies it. Restoring is a separate step on purpose: a backup that has come
back from a bucket is one you should be able to look at before it overwrites a
database.

```sh
morzer backup verify --remote        # every backup on every target
morzer backup verify --remote <id>
```

Checks the copy on the target without keeping it: each component is streamed
through a checksum and discarded. That is a full transfer, which is the honest
cost of the claim — a backup nobody has read back is a hope, and copying one to
a bucket does not change that. It needs no key, because the checksums are of the
stored bytes.

Worth running on a schedule against your oldest retained backup, which is the
one most likely to have rotted, and it is the only thing that will notice: the
local copy can be perfect while the remote one is not.

`backup list`, `backup fetch` and `backup verify` all take `--target` to address
one target by URL, whether or not this installation configures it, and
`--credentials-file` to supply that target's credentials from a file instead of
from the secret store. That pair is the escape hatch for a rebuilt machine — see
[recovering a lost machine](recovering-a-lost-machine.md).

### What doctor says

| Check | When it fails |
| --- | --- |
| `backup.target-reachable` | a configured target does not answer, so every backup from now on will fail at the push |
| `backup.target-freshness` | the most recent backup is not on any target |

Both are failures rather than warnings, and both exit
[3](../reference/exit-codes.md). With no target configured,
`backup.target-reachable` is OK, unless the release declares
[`backup.off_machine: expected`](../reference/manifest.md#off-machine-backups).
Its data cannot be rebuilt, so the check warns and names
`morzer backup target add`. The second is the one worth watching: it is the
failure that hides, because the backup ran, the backup succeeded, and the copy
that would survive the machine is not there.

An [installation export](../reference/installation-commands.md) belongs on a
target too, or beside it, and separately from the recovery key that opens it.
