---
title: Updating
icon: lucide/arrow-up-circle
summary: Moving to a new release, what is checked before anything changes, and what happens when it fails
---

# Updating

```sh
morzer update ./demo-1.3.0.tar.zst
morzer update --to 1.3.0                 # already in the release store
morzer update https://releases.example/demo-1.3.0.tar.zst
```

An update is not a deployment script. It is a sequence with a gate at the front,
a backup in the middle, and a defined answer for every way it can fail.

## Finding out a release exists

```sh
morzer update --check
```

| Flag | Meaning |
| --- | --- |
| `--check` | Report whether a newer release exists, without installing anything. |

Asks the release source what versions it offers, and reports the newest one
this installation could move to. Nothing is downloaded and nothing is
installed.

It needs to know where to look. `init` and `update` record the ref they
installed from, so a machine installed from a registry has a source. When
there is none, or it is a local path, which cannot list versions, the check asks
the repository of `update.channel`, when one is set. Without a channel, pass
one:

```sh
morzer update --check oci://registry.example/demo/bundle
```

Only an OCI registry keeps a tag list, so that is the only transport that can
answer. A source that cannot enumerate **says so** rather than reporting "up to
date" — the second would be an answer nobody gave, and it is the one you would
act on.

### Checking without being asked

`doctor` and `status` can report the same thing, and they are off by default:

```sh
morzer config set update.check=true
```

A check contacts the vendor's registry, which reveals an IP, a timestamp and by
inference the version you are running. For a product you chose to self-host,
turning that on by default would be a phone-home nobody agreed to — so
unprompted paths honour this setting, and it is absent-means-off.

`morzer update --check` ignores it. Typing the command is the consent.

`update.check` and `update.channel` are **installation settings**, not release
parameters: they are your arrangement with the manager rather than a knob the
vendor declared, and they change nothing that is running.
`morzer config settings` lists them.

## Following a channel

A channel is one reference that moves — the pattern a container registry's own
`latest` follows:

```sh
morzer config set update.channel=oci://registry.example/demo/bundle:stable
morzer update --stage
```

| Flag | Meaning |
| --- | --- |
| `--stage` | Fetch and verify what the channel points at, without installing it. |

This is a **different operation** from `--check`, not a spelling of it.
`--check` enumerates version tags and picks the highest one you could move to,
which needs tags that are versions. A channel is a tag that is not a version and
that changes what it points at, so enumeration cannot follow one.

The tag moves; the bundles behind it each carry a distinct version. So nothing
about immutable releases is weakened — the never-republish rule keeps working on
the versions while the channel does its work on the pointer.

### What a tick costs

A poll asks the registry what the tag points at, and for the channel's
[signed index](#a-channel-that-stops-moving) beside it — two manifest requests,
and the index's two small files when one is published. Only when the tag's
answer differs from what this machine has already seen is the bundle
downloaded. An unchanged channel therefore costs a few kilobytes at most,
whatever the size of the release.

A bundle the poll refuses, because its signature, digest or version does not
pass, is remembered, and not downloaded again until the tag moves or morzer itself is
updated: a release that needs a newer morzer is staged at the first poll after
[`self-update`](upgrading-the-manager.md). A poll that
fails for a reason the next need not repeat is not: a registry that does not
answer or answers with a server error, a download cancelled, or a full,
read-only or failing disk. The next poll fetches the bundle again.

There is **no interval floor**. The cost belongs to your vendor's registry
rather than to the manager, and a rate-limited registry counts manifest
requests: a cadence chosen without regard to that will exhaust a budget other
things need.

### Staged, not installed

What `--stage` leaves behind is a release fetched, verified against your
signature policy, and sitting in the store — with nothing about the running
deployment changed:

```sh
morzer status              # shows: staged 1.4.0 (not installed)
morzer update --check      # prints the incoming release's notes
morzer update --to 1.4.0   # installs it, when you choose
```

That middle state is where most of the value is and almost none of the risk:
the network, the credentials and the verification happen ahead of time, and the
decision that costs downtime stays yours. A staged release is exempt from
retention until it is installed or superseded, so `release prune` cannot remove
the candidate a poll just fetched.

The bundle is fetched **by digest**, not by tag. A channel is a tag built to
move, so between the moment the manager reads it and the moment it downloads,
the tag may point somewhere else — pinning to what was actually read closes
that window.

If the channel offers something unusable — a version older than the one
installed, a version older than one the channel already delivered, a version
already installed republished with different content, or a bundle the channel's
[signed index](#a-channel-that-stops-moving) does not name — it is refused and the
refusal is *recorded*, so the next tick does not download the same bundle again
to reach the same answer. `status` reports it. See [never older](#never-older).

## What happens, in order

```mermaid
flowchart TD
    A[verify the bundle] --> B[check compatibility]
    B --> C[pre-update backup]
    C --> D[stage the release]
    D --> S[generate the secrets it adds]
    S --> E[apply's convergence pipeline]
    E --> F{healthy?}
    F -->|yes| G[record the new release]
    G --> K[apply backup retention]
    F -->|no| I{can the old release read the database now?}
    I -->|yes| H[compensate: the release that was running, containers included]
    I -->|no| J[stop: requires-manual-intervention, exit 12]
```

The first two steps mutate nothing, so a bundle that fails them costs you
nothing but the time to read the error.

A release that adds a secret with a `generator` has it generated before the
convergence, as `init` does, so a new key needs no manual step on an unattended
machine either. Only a secret the release being replaced did not declare counts:
one both releases declare and you never set stays unset. A new secret with no
generator still stops the update before anything is rendered, naming it, and
`--generate-secrets=false` leaves the new ones to you too. A value generated by
an update that then fails stays in the encrypted state, so the retry uses the
same one.

### When an update fails

A failure rolls the update back: the configuration files return to what they
were, in the modes they had, and if the new release's services had already been
started — or a migration service had run, which starts what it depends on —
the release that was running is brought back up with its own secrets and
waited for until its health checks pass. If the update stopped before starting
anything, the release that was running never stopped, and its secrets are
rendered back for it, including any the new release no longer declares. That is
[exit 11](../reference/exit-codes.md): the release that was running is running
again. The database is not rolled back: if migrations ran, it stays at the
schema they left, which is allowed only when the old release declares it can
read it (see below).

An update stopped by ctrl-C, a SIGTERM or `--timeout` is rolled back the same
way, and exits [130](../reference/exit-codes.md): run it again. If the rollback
does not complete, it exits 12, as a failed update does. It is left for
`morzer update --resume` instead, as one whose process died is, when it was
stopped past the point described below, once it had recorded the new release as
installed, or while it was itself a resume. Until it ends, the update keeps a
copy of each configuration file it replaces under
`/var/lib/<product>/manager/undo/<operation-id>/`, mode 0600, so a resumed run
that fails puts back the files the first run replaced, and brings the previous
release back up with its secrets. A file that no longer
holds what the first run wrote there is one it never replaced, and the resume
keeps it as a first run would. The copies go once the update records the new
release as installed, or is rolled back; left beside the recorded release by a
crash, they put nothing back under it.

If bringing it back fails as well, the deployment matches neither release —
some services may be the new release's and some the old one's — and the update
stops at exit 12 with both failures in the error. So does a failure to render
the old release's secrets back. So does a configuration file
that could not be put back: the old release is not started against the new
release's files.

### A failure after the migrations

A failure before the migrations run — an image that will not pull, a
configuration that will not render — rolls back to the release that was running.
A failure after them, such as a service that never becomes healthy, rolls back
only if the release that was running can still read the database the migrations
left. That is the same question [`rollback`](rolling-back.md) asks: the new
release must declare `rollback_safe: true`, and the schema it reported, or
declares in `database_schema_produces`, must be within the old release's
`database_schema_max`. An old release that declares none cannot read it,
unless it declares `database: none` and reads no database.

When it cannot, the update stops at
[exit 12](../reference/exit-codes.md) without rolling anything back. The new
release's configuration and containers stay in place, because they are the ones
that match the database. The error names the two ways on:

```text
error: update failed at step "health-checks", after step "migrate" made it
       impossible to roll back: returning to 1.2.0 would need a database restore
       (database schema is at 14 but the previous release supports at most 12; …)
```

- **Forward.** Fix the cause, clear the flag with `morzer status
  --clear-intervention=<id>`, naming the update as its hint does, and run
  `morzer update --to 1.3.0`. Its migrations find
  the database already current, and the update finishes.
- **Back.** Restore the backup the update took before it started. That is a
  decision about your data, which is why the manager does not make it for you.

## Before it starts

**Verification.** The bundle is checked against its digest if you pinned one,
against the `SHA256SUMS` it ships, and against your configured signing keys if
your installation requires signatures. See
[Verification](../reference/release-commands.md#verification).

```sh
morzer update ./demo-1.3.0.tar.zst --digest sha256:bcca96e8…
```

Pin the digest when you have one. It is the difference between "a release
claiming to be 1.3.0" and "the release the vendor published as 1.3.0".

**Compatibility.** The release declares what it can be installed over:

```yaml
compatibility:
  upgrade_from: ">=1.2.0 <2.0.0"
  database_schema_min: 12
  database_schema_max: 14
  min_manager_version: "1.0.0"
```

All four are checked against what is actually running. A failure here is
[exit 9](../reference/exit-codes.md) and **`--force` does not override it** — a
release stating it cannot be installed over what you have is stating a fact
about its migrations, not expressing a preference.

**A backup.** Taken automatically, before anything is staged. It is what a
failed migration is recovered from, and it is the backup a refused rollback will
name.

`--skip-backup` exists and requires `--force`, and the choice is recorded in the
journal so an incident review can see it was made deliberately. A dev-mode
machine can turn the backup off for every update with
`morzer config set backup.before_update=false`; a production machine cannot.

## Never older

A signature proves who made a release, not that it is the newest one. Whoever
controls what a machine is offered could offer an older signed release with a
known flaw, so the manager refuses two things:

- **A release older than the one installed.** `update` refuses it at [exit
  9](../reference/exit-codes.md), whatever it came from: a registry, a channel,
  the release store or a local path.
- **A release older than one its channel already delivered.** For each channel
  it follows, the machine remembers the newest release it fetched and verified
  from it, in `/var/lib/<product>/manager/channel-marks.json`. A channel that
  delivered 1.4.0 and now serves 1.3.0 is refused, even on a machine still
  running 1.2.0 that never installed 1.4.0. Only a verified fetch counts:
  `update --check` and a poll whose tag did not move change nothing, so a
  registry advertising a version it never published cannot block real ones.
  Each channel is judged by its own history, and an
  [export](recovering-a-lost-machine.md) carries it to a rebuilt machine.

Going back on purpose is still possible:

```sh
morzer rollback                          # the previous release
morzer update --to 1.3.2 --allow-older   # an older release you name
```

`--allow-older` holds for that one install and is recorded in the journal; there
is no setting that turns the refusal off. Both a rollback and an
`--allow-older` install also lower the followed channel's memory to the release
they installed, so after a vendor withdraws 1.4.0, the machine takes the 1.3.x
patches the channel serves next instead of refusing them.

What this does not catch alone is a channel that never moves: a machine that was
never shown the newer release has nothing to compare with. A signed index does.

### A channel that stops moving

A channel that stops moving looks the same whether its vendor released nothing
or someone who controls the registry holds it on an old release. A vendor tells
the two apart with a signed index beside the channel, under `stable.index` for
`stable`: the release the channel points at, a sequence, and a date the
statement expires, re-signed before that date
([how a vendor publishes one](../authoring/publishing.md#signing-the-channels-index)).
A machine that pins the vendor's key in `policy.signing_keys` reads the index on
every poll, moved or not. Only the update timer and `update --stage` read it; an
`update` you run and `update --check` do not.

- **What it accepts.** An index signed by a pinned key, naming this channel,
  with a sequence higher than the one accepted before. The same sequence is
  accepted again only with the same bytes, and a lower one is refused as a
  replay.
- **While it holds.** A bundle the index does not name is refused, and fetched
  again once the vendor re-signs, so a tag moved before its index costs one
  wait. A tag that has not moved, and still serves another release than a fresh
  index names, is reported by `status` and `doctor` and not installed
  unattended.
- **When it expires.** `status` and `doctor` say so, the timer sends
  `update.index_expired` once, and under `update.auto_apply` a staged release
  waits for you. An `update` you run still installs: an expired index is a
  reason to look, not a lock. It is judged by this machine's clock.
- **What counts as none.** An index signed by another key, naming another
  channel, that does not read as one, or that the registry refuses to show is
  not accepted, and `status` says why. A registry that cannot be reached fails
  the poll, as it does for the tag. Removing the index does not undo it: the
  channel is judged by the one accepted until that expires.
- **Without a pinned key** the machine does not check the index, and `doctor`
  says the channel publishes one it could check once you pin the vendor's key.

The accepted index is kept in `/var/lib/<product>/manager/channel-indexes.json`,
and an [export](recovering-a-lost-machine.md) carries it, so a rebuilt machine
does not accept a replayed older one. If your vendor stops publishing an index,
forget the one accepted; this is recorded in the journal:

```sh
morzer update --stage --forget-index
```

## When it fails

The release pointer goes back to what was running, and the previously-running
release is what comes back up. The staged release and the backup both stay —
you will want them to diagnose with.

**The database is never rolled back automatically.** Containers are reversible
and data is not, and a tool that pretended otherwise would be a tool that
occasionally destroyed a database while reporting success. If the migration ran
and the update then failed, your options are forward (fix and re-run) or a
[restore](backups.md#restoring) from the backup taken at the start.

An operation that mutated something it could not undo exits
[12](../reference/exit-codes.md) and keeps surfacing in `status` and `doctor`
until you clear it explicitly.

## Planning first

```sh
morzer update ./demo-1.3.0.tar.zst --dry-run
```

Resolves and verifies the bundle, runs the compatibility gate, and prints the
step list with a configuration diff — without taking the deployment lock, so you
can inspect a plan while something else is running.

After the step list it says what the update risks:

- **rollback**: whether `morzer rollback` could return to the release installed
  now, once this one is installed, or whether going back would need a restore.
  It reads the new release's `rollback_safe`, and compares the schema its
  `database_schema_produces` declares with the installed release's
  `database_schema_max`. A release declaring `rollback_safe: false` needs a
  restore whatever the schema, and so does one producing a schema when the
  installed release declares neither `database_schema_max` nor
  `database: none`. One declaring `true` without `database_schema_produces` is
  reported with the schema not checked.
  The answer rests on what the releases declare; `morzer rollback` itself
  checks the schema recorded when the release was installed. It also names each parameter the installed
  release requires and the new one does not declare: the update drops that
  value, `morzer config set` takes only parameters the running release
  declares, and so `morzer rollback` would refuse.
- **images**: each image whose reference changes, is added or is removed.
- The new release's notes, as `update --check` prints them.

The rollback and images lines need a release to compare against, so they
appear only when the update replaces one this manager can read. A first
install shows the notes alone.

`--json` carries the same as `data.preview`: `rollback`, `image_changes` and
`release_notes`.

### A file where the new release puts a new one

A release can add a configuration file at a path the installed release never
rendered, such as `/etc/nginx/conf.d/demo.conf`. When a file is already there,
the plan's `render configuration` line names it:

```text
/etc/nginx/conf.d/demo.conf exists, and 1.2.0 does not render it: 1.3.0 replaces it and keeps a copy
```

The update replaces it and keeps the old file under the installation's data
directory, at `replaced/<operation id>/` followed by the file's own path, readable by root
only. The update's summary says where. A file that already holds what the
release renders is left alone. A first install treats every file it renders
this way, and so does the first `morzer apply` after `init --release`. An
update that fails puts the file back and removes the copy. If it cannot put the
file back, the copy stays and the error says where.
[`morzer config diff`](changing-configuration.md) does not show these files,
because it compares against the installed release, which does not render them.

For a reference that has to be fetched, a dry run does fetch: a plan that
refused to could tell you nothing about the release you asked about. It goes to
the staging directory and is removed when the command ends.

## After it lands

```sh
morzer status
morzer doctor
morzer release list
```

The store keeps the previous release so that rolling back has somewhere to go —
how many, in total, is the manifest's `retention.releases`.
