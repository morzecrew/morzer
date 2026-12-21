---
title: Rolling back
icon: lucide/arrow-down-circle
summary: Returning to the previous release, and the three questions asked before it is allowed
---

# Rolling back

```sh
morzer rollback
morzer rollback --to 1.2.0
```

Rollback is **not update in reverse**. It asks three questions first, reports
them separately, and refuses when the answers do not permit a safe return.

## The three questions

| Question | Answered by | If no |
| --- | --- | --- |
| Are the containers reversible? | `compatibility.rollback_safe` on the *installed* release | Restore required |
| Can the previous release read this schema? | the running schema against the previous release's `database_schema_max`; one that declares none cannot, unless it declares `database: none` | Restore required |
| Is a restore required? | either of the above | The rollback is refused |

They are reported separately because they fail independently and have different
remedies. Collapsing them into one boolean would hide the difference between
"your migrations are irreversible" and "your schema has moved on".

```text
rollback 1.3.0 → 1.2.0: containers reversible: yes, schema compatible: no, restore required: yes
```

## Why a rollback is usually refused after a real update

This is the case that surprises people, so it is worth being plain about.

A release that migrates your database moves it to a schema the *previous*
release was never written to read. Swapping the containers back would put an old
binary in front of a newer schema — which does not crash. It misreads data,
quietly, for as long as it takes someone to notice.

So after an update that ran a migration, `rollback` says:

```text
error: cannot roll back 1.3.0 to 1.2.0: the database schema is at 14,
       past what 1.2.0 can read
hint:  return with the backup taken on 1.2.0, which puts its data back under 1.2.0:
       `morzer rollback --to 1.2.0 --restore=20260803T184218Z --force --confirm <installation-id>`
```

That is the tool working. The pre-update backup is the way back, and the refusal
names it. Where no backup was taken on the release you return to, it names the
newest backup to restore under the installed release instead.

!!! danger "`--force` does not override this"

    Force authorises destructive actions, not incorrect ones. The failure mode
    here is silent data corruption rather than a visible break, and a warning
    that can be scrolled past is not a safety mechanism when nothing will look
    wrong until it is far too late.

## Reaching further back

Each rollback promotes the release it displaced to *previous*. So a second
`rollback` returns to where the first one started:

```text
1.3.0 → rollback → 1.2.0 → rollback → 1.3.0 → …
```

That is not a bug, it is what "previous" means. To reach a release two steps
back, name it:

```sh
morzer release list
morzer rollback --to 1.1.0
```

`--to` refuses a version newer than what is installed — that is an update, and
they differ in what they check — and refuses the version already running, which
would be a stop and start for nothing.

## Parameters the older release does not declare

A value you set for a parameter that only the newer release declares is retired
on the way back, the way an update retires one a new release dropped: the
rollback's last step removes it and says so. A parameter the older release
requires and you have no value for is reported by its preflight, before
anything moves.

## Files the older release does not render

A file the newer release added stays as that release rendered it. When the
update replaced a file that was already at that path, the rollback's summary
names the copy the update kept. It does not put the copy back, because the file
may have changed since.

The other way round, a file at a target the older release renders and the newer
one does not is treated as an update treats one: the rollback keeps a copy
before replacing it, and its summary says where.

## Boot steps

A rollback rewrites the installation's units once it succeeds, as `apply` and
`update` do, so the [boot steps](../reference/manifest.md#boot) on the machine
are the older release's. A step the newer release added is removed. If it ran
at this boot and succeeded, its [`undo`](../reference/manifest.md#undoing-a-step)
runs; without one, what it did stays until the next boot. One that has not run
yet did nothing, and one that failed was undone when it failed. One the older release declares and the newer
dropped is written back, and runs at the next boot.

## When a rollback fails or is stopped

A rollback checks the older release and decrypts the secrets before it changes
anything, so a refusal there exits with its own code and leaves the newer
release as it was. A failure after that, before the rollback records the older
release as installed, puts the newer one back: its configuration files, its
secrets and the release pointer, and, once the older release's services had
begun to start, the newer release's services, waited for until their health
checks pass. That is [exit 11](../reference/exit-codes.md). Stopped by ctrl-C,
a SIGTERM or `--timeout`, it does the same and exits 130: run the rollback
again. If the newer release cannot be put back, the rollback exits 12 with both
failures in the error; `morzer doctor` shows what is running.

Once it has recorded the older release, a rollback is not undone: stopped
there, it stays interrupted, with the older release installed and running.

## When rollback is not the answer

If the rollback is refused, return with the backup taken on the older release:

```sh
morzer rollback --restore --force --confirm <installation-id>
```

Bare `--restore` takes the newest backup of this installation taken on the
release you return to that holds its data, which after an update is its
pre-update backup; `--restore=<id>` names another, and `morzer backup list`
shows each one's release. Refused before anything stops: a backup taken on a
newer release than the one you return to, one that does not name this
installation, and one the key in use, the one `--identity` names or this
machine's own, cannot decrypt. Which part of a backup holds the database is
the restore hook's to know, so any backup with the product's data is accepted.
Where the database is past what the older release reads and the backup left
storage out, as a `--no-downtime` backup can, the return names what was left
out before anything stops: the older release runs over what the newer one
left there. It is a restore, so it is destructive and confirmed as one:

1. The backup is verified and checked against the older release, and the older
   release's configuration and images are prepared, while the newer one still
   serves. A refusal here changes nothing, and a failure puts back the newer
   release's secrets and configuration and leaves it serving. So does ctrl-C,
   a SIGTERM or `--timeout`; run the return again.
2. The newer release stops, its one-off `run` containers with it, and the
   backup goes back with the *older* release's restore hook, its volumes into
   the older release's project.
3. The older release is installed over that data, with the schema the backup
   holds, and comes up.

Once the backup starts going back, nothing is undone: starting the newer release over the older data
would let its migrations carry it forward again. A failure there needs a person,
as a restore's does, and one interrupted there, or whose process died, is
finished with `morzer restore --resume --force --confirm <installation-id>`.
Until then, `apply`, `start` and the start at boot are held back, since they
would start the release the pointer names over the older data; `morzer status
--clear-intervention=<id>` gives the return up. The journal records it as a
`restore` that names the release it returned to.

A plain `morzer restore` is the other way: it puts a backup back under the
*currently installed* release and runs that release's migrations over it, so the
software stays where it is. See [Backups and restore](backups.md).
