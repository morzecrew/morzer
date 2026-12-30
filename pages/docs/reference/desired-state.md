---
title: Desired state
icon: lucide/git-pull-request-arrow
summary: The document an authority publishes for one installation, the cycle a machine runs to apply it, what each outcome means, and the sync commands
---

# Desired state

An authority publishes a document for one installation, signed with its key and
encrypted to that machine. The machine pulls it on a timer, verifies it, and
applies it as one [`config apply`](parameters.md#several-names-in-one-change).
Nothing listens on the machine, and only names its release lets be managed can
change. For setting one up, see
[managing from elsewhere](../operating/managing-from-elsewhere.md).

## The document

```yaml
api_version: selfhost/v1alpha1
kind: desired-state
product: dotdash-relay
installation: inst_01M72B61SSWFT54B6KTJC26YD0
serial: 1794310000123
issued_at: 2026-11-10T12:00:00Z
expires_at: 2026-11-17T12:00:00Z
parameters:
  dotdash_servers: example.com,b.example.com
settings:
  installation.profile: own-site
secrets:
  vless_clients: |
    0b6c... phone pool=a
unset:
  parameters: [dotdash_address]
```

Below the envelope it is a [change document](parameters.md#several-names-in-one-change),
read by the same rules: `settings`, `parameters`, `secrets` and `unset`, each
optional, names not mentioned untouched. It may also carry
[`release`](#naming-the-release), and [`sync` and `fleet`](#setting-the-intervals),
which a local change document never does. Every envelope field but
`fleet_schema` is required:

| Field | What it is |
| --- | --- |
| `api_version` | `selfhost/v1alpha1` |
| `kind` | `desired-state` |
| `product`, `installation` | which installation it is for; both must match the machine and the signature |
| `serial` | a positive whole number, greater than the last one applied; a timestamp in milliseconds works |
| `issued_at`, `expires_at` | RFC 3339 times; a document is refused at or after `expires_at`, which must be after `issued_at` |
| `fleet_schema` | the newest [fleet row schema](fleet.md#the-authoritys-schema) the authority's manager reads, a positive whole number; the machine writes its row in it while nothing in the row needs a newer one. Optional: without it the machine writes its newest. A manager of 0.22.0 or before refuses a document carrying it whole, as `invalid` |

**Each document is cumulative.** It carries every value the authority manages
for the installation, every time. A machine applies only the newest document it
finds and may miss any before it, so a document holding only the latest change
would drop one published before it and never fetched. A document whose values
are already in force records its serial and runs no operation.

At most 1 MiB once decrypted, and the ciphertext at most 1 MiB on the target.

## On the target

```text
state/<product>/<installation-id>/<serial>.age
state/<product>/<installation-id>/<serial>.age.sigs
state/<product>/<installation-id>/<serial>.age.minisig
```

- **`<serial>.age`** is the document encrypted with [age](https://age-encryption.org)
  to the machine's recipient, the `age_recipient` its
  [fleet row](fleet.md#what-the-row-carries) carries, or from schema 10 the
  [identity object](fleet.md#the-identity-object) beside it. A machine on 0.26 or
  later also reads a document compressed with zstd before it was encrypted,
  held to the same 1 MiB once decompressed, and refuses one that does not
  decompress as invalid. `state publish` compresses the document before it
  encrypts it when the machine's row shows a manager at 0.26.0 or later, and
  writes it plain to any other.
- **`<serial>.age.minisig`** is a minisign signature over the ciphertext, whose
  trusted comment names the document in the clear:

    ```text
    morzer desired-state product=<product> installation=<installation-id> serial=<serial>
    ```

- **`<serial>.age.sigs`** is the authority's ML-DSA-65 signature over the same
  ciphertext, in a [signature set](release-commands.md#post-quantum-signatures) for the `desired-state`
  purpose. It is there when the authority has an ML-DSA key. A machine on 0.25
  or later refuses a malformed one, and checks the signature when
  `sync.authority` pins the key.

Each pair is written once and never replaced: the ciphertext first, then the
set, and the minisign signature last. A machine takes the highest serial that
has the ciphertext and its `.minisig`, so a publish cut off before its signature
leaves the previous document in force.

The machine lists `state/<product>/<installation-id>`, so a read-only credential
with listing on that prefix is all [`sync.credentials`](parameters.md#installation-settings-are-not-parameters)
needs. A credential that can list other installations' prefixes tells the
machine which installations exist, even though it cannot read their documents.
The authority's credential, and the rest of what is on the target, are in
[objects on a target](objects-on-a-target.md).

To keep the machine's address off the store, `sync.proxy` names proxies the
fetch goes through, tried in order and never bypassed, with
`sync.proxy_credentials` for their logins; see
[reaching a target through a proxy](backup-targets.md#reaching-a-target-through-a-proxy).

## A hint

A machine learns of a new document only at its next listing, so a short
`sync.interval` is a listing per machine per interval in the store's log, and
a long one is slow. `sync.hint` names a DNS name whose TXT strings the
publisher changes after each publish. With one, the timer ticks every
`sync.hint_interval`, or every `sync.interval` if that is shorter, and reads
it first:

| The hint | The tick |
|---|---|
| its set of strings changed | waits up to `sync.hint_spread`, then runs the cycle below |
| unchanged, the last listing younger than `sync.interval` | stops, with no request to the target |
| the last listing older than `sync.interval` | runs the cycle whatever the hint says |
| cannot be read, or holds more than 8 strings or one over 255 bytes | as unchanged |

The safety listing can come up to a third of the timer's interval after
`sync.interval`, the timer's own random delay, as every sync tick always has.

The machine never writes the hint and never reads anything into it: it compares
the whole set with the one it last saw, and keeps only a digest of it. A
forged, replayed or stale hint costs one listing at most, since a document is
verified as always, and a hint that cannot be read costs latency, never
correctness. Only the timer's tick reads the hint: an operator's
`morzer sync now`, and a dry run, list the target whatever it says.

The hint is read through the system resolver, which sees the machine's query
whatever `sync.proxy` says. `sync.hint_resolver` names a DNS over HTTPS
resolver instead, an `https://` URL with no login, query or fragment: the query
is an RFC 8484 GET, and with `sync.proxy` set it goes through those proxies and
their logins alone, tried in order and never bypassed, so the resolver sees the
same exit addresses the store does. Without `sync.proxy` it is reached the way
the store is without one, which honours `HTTPS_PROXY` and `NO_PROXY` from the
environment. A redirect is followed only to another `https://` address. An
answer that is not a DNS message, over 64 KiB, truncated, not a success, or not
read within 10 seconds is an unreadable hint, as is a proxy whose login cannot
be read. Neither the resolver nor the hint's name is published in the fleet
row.

## In a git repository

`sync.target` may name a private git repository instead of an object store:
`git+https://host/owner/repo.git` or `git+ssh://git@host/owner/repo.git`. It
carries the same documents, and the machine's row and facts, at no cost per
request on hosts that serve small repositories for free. A git repository
never holds backups: `backup target add git+…` is refused.

Each writer has a ref of its own:

| Ref | Written by | Holds |
|---|---|---|
| `refs/heads/state/<product>/<installation-id>` | the authority, with `state publish` | the newest three pairs, at the keys [above](#on-the-target) |
| `refs/heads/fleet/<product>/<installation-id>` | the machine | its row, `status.json` and `status.json.minisig`, and its facts beside it |

Every write replaces its ref with one commit that has no parent, holding the
files an object store would hold. Neither ref keeps history, so no document
outlives the three a bucket keeps. Each push names the commit it read, and the
host refuses it if the ref moved since: two writers never overwrite each other
blind. A push carries only the files that commit does not already hold, so a
publish whose facts did not change sends the row and its signatures alone. A
write that leaves no file, as `installation remove` and `fleet forget` do,
deletes the ref, on the same terms. A host may still keep a replaced commit, fetchable by its id, until it
collects it; what it keeps is ciphertext and signed rows. Commits are by
`morzer`, with the installation id in place of an address, and carry nothing
the files do not. Nothing in a commit is trusted: documents, rows and facts
are checked exactly as they are on a bucket.

**The tick.** Each tick of the timer asks the host for the machine's state ref
alone, with protocol v2's `ls-refs`, and stops there when the ref is where the
last cycle that finished found it. Only a ref that moved is fetched, one commit
deep. A cycle that could not reach the host records nothing, so the next tick
reads again, and so does every tick while a [named release](#naming-the-release)
is pending. That makes `sync.interval` as short as `10s` cheap, and a git target
allows it; an object store keeps the `1m` floor. A [hint](#a-hint) has nothing
to add, so `sync.hint` and its settings are refused beside a git target. A tick
that reads nothing tells `doctor` the host answered at most once a minute.

A host that speaks only protocol v0 cannot answer for one ref, and sends the
name of every ref in the repository each tick: about 100 bytes a ref, two refs
an installation. GitHub and GitLab speak v2. Every push downloads that list
too, on every host, as any git client's push does. A listing such as `fleet ls`
downloads each machine's facts with its row, since one commit carries both.

**Credentials.** `sync.credentials` names a secret holding the
[credential document](backup-targets.md#the-credential-document): `token`, and
optionally `username`, for `git+https://`; `private_key`, `passphrase` and a
required `known_hosts` for `git+ssh://`, as an `ssh://` target reads them. A
`git+https://` URL carrying a login is refused, since a token written there
would be stored and printed with it. The token is sent as HTTP basic
authentication and never reaches a command line, the journal or a message, and
a redirect off the repository's HTTPS host is refused rather than followed with
it. The server's certificate is checked against the system's roots, with no way
to turn that off.

**What the credential reaches.** A git host scopes a credential to a
repository, not to a ref. The machine's credential must write its fleet ref, so
it can read every installation's documents, which are encrypted to their
machines but whose ref names say which installations exist, and, unless the
host restricts refs, push to any ref. It cannot forge anything: documents are
signed by the authority and rows checked against the roster. It can delete or
rewind another machine's refs, which reads as no document, a replay, a stale
row or an absent one. Close what matters to you:

- On GitHub, a ruleset that lets only the authority's credential push
  `refs/heads/state/**` keeps machines off the documents. Let both
  `refs/heads/state/**` and `refs/heads/fleet/**` be replaced, since every
  write replaces its ref, and deleted, since removing an installation deletes
  its fleet ref.
- Where the list of installations is itself sensitive, give each installation
  a repository of its own, which the authority's credential reaches.

**The row.** With a git `sync.target`, the row and facts go there and to no
backup target, so the authority reads them where it writes documents, and
`fleet ls`, `state ls` and `state facts` on the machine read it there when no
`--target` is given. A `--target` naming the `sync.target` keeps its credential
and proxies. The fleet
timer runs once a git `sync.target` is set, backup target or not. `doctor`
asks the host for the state ref and warns when the row it holds is older than
two `fleet.schedule` periods, since a push the host refuses is otherwise
silent between publishes.

**Proxies.** `sync.proxy` applies to `git+https://` as to `s3://`: every
connection goes through the proxies in order, never directly. A `git+ssh://`
target takes no proxy; its tick, fetch and push honour `ALL_PROXY` in the
manager's environment, which its units do not set.

**Bounds.** A fetch is refused past 16 MiB on the wire, past 16 MiB of
everything it inflates to, with any file over 1 MiB, or with a tree that names
more than 8,192 entries. A write a reader could not fetch back is refused
before it leaves. A listing fetches 64 refs at a time and splits around one
past the bounds, which is reported as an unreadable row while the rest are
listed, and keeps at most 256 MiB across its batches.

## A cycle

Each tick, or `morzer sync now`:

1. List the prefix and take the newest complete pair. None: `absent`. No answer:
   `unreachable`.
2. Compare its serial with the watermark: the same as the last applied or
   refused is `current`, and lower than either is `replay`.
3. Verify the signature against the minisign key in `sync.authority`, then
   check that the trusted comment names this product, this installation and
   the pair's serial. Then read the `.sigs` beside the ciphertext, if there is
   one, and refuse it malformed. With an ML-DSA key pinned in `sync.authority`,
   verify a signature by that key over the ciphertext. A missing set, or one
   with no signature by the pinned key, fails the document too, and nothing
   falls back to the minisign signature alone. Otherwise `bad-signature`,
   before anything is decrypted.
4. Decrypt with the machine's age identity, read the envelope, check it against
   the comment, and check `expires_at`.
5. Check every name against the release's [`managed`](manifest.md#managed) list.
   A name only the release the channel staged lists waits for that release
   ([below](#names-for-the-staged-release)). One name neither lists refuses the
   whole document.
6. Apply it as one operation. The serial is written in the operation's record
   step, so it commits with the change and is undone with it.

**Only an authenticated serial is recorded as refused.** The serial in an
object's name is anybody's who can write to the bucket, so a pair that fails its
signature moves no watermark. A refused serial is not tried again, and a newer
one is.

## Names for the staged release

A release the channel has staged, by the update timer or `update --stage`, and
not yet installed, may list names the installed one does not. A cycle sorts each
name the document mentions:

| The installed release lists it | The staged release lists it | What happens |
| --- | --- | --- |
| yes | either | applied now |
| no | yes | kept for the staged release |
| no | no, or nothing is staged | the document is refused whole, `unmanageable` |

Settings are always the installed release's. A name kept for the staged release
is checked against it, and a value it would refuse refuses the document,
`invalid`.

- **A parameter** is kept *pending*, apart from the values in force, and
  nothing renders it. `unset.parameters` removes a pending value. A document
  that applies a value for the name now removes the pending one.
- **A secret** is stored now, for the staged release to find, when the
  installed release does not declare it. One the installed release declares
  and does not list is refused, because storing it would change what that
  release runs on.

The next `update` to a release that declares a pending parameter takes the
value as if it were given with `--set`, and so does the
[unattended tick](../operating/unattended-updates.md). The update clears
pending once it has recorded the values. A value its release does not declare
is dropped, and the journal names it. An update that fails or rolls back keeps
pending for the next one. An update to another release than the one the values
were checked against checks them again, and one it refuses stops it before
anything runs.

## Naming the release

```yaml
release:
  version: 1.3.0   # install this, from this machine's own channel
```

```yaml
release:
  hold: true       # the update timer installs nothing while this holds
```

A document may name the release its machine installs, or hold it where it is,
on a machine whose operator lets it with
[`sync.allow_release`](parameters.md#installation-settings-are-not-parameters):

| `sync.allow_release` | A document's `release` |
| --- | --- |
| `off`, the default | refused as `not-allowed`; the rest of the document applies |
| `gated` | taken, and a named release is installed only if the update timer's gate passes it: `rollback_safe` and a readable `database_schema_produces` |
| `ungated` | taken, without that gate |

`gated` and `ungated` need `release.require_signature` with a trusted key,
`update.channel` and `update.check`: a named release is only ever one a pinned
vendor key signed, staged from the channel the operator consented to contact.
None of the three can be turned off while `sync.allow_release` is on.

`release` holds exactly one of `version`, a semver, or `hold: true`. Both,
neither, another key, or `hold: false` makes the document invalid, and it is
refused whole. A document without `release` lifts what an earlier one said. A
manager before 0.21.0 refuses a document carrying `release` whole as `invalid`,
so name a release only to machines whose row shows 0.21.0 or later.

**A version** is installed within one cycle, in this order:

1. The cycle stages it from the machine's own channel, as the update timer
   stages, verified against the pinned key, the channel's signed index and the
   digest.
2. It applies the configuration, so names only that release lists are kept for
   it, as [names for the staged release](#names-for-the-staged-release) are: a
   document can set a secret in the same breath as naming the release that
   reads it.
3. It installs the release as `update --to` naming the channel, with the
   pre-update backup and the rollback a failed update gets. Under the update's
   lock, the staged release must still be the one named, from the channel
   followed now, and the channel's index is judged as for the timer's install.
   Its journal and its [statement](attestations.md) name the document.

Only the release the channel offers now can be named, and never one older than
the one installed. Naming the installed release changes nothing and reports
`installed`, whatever the channel offers. The checks run in this order, and a
refusal refuses `release` alone: the rest of the document applies and its
serial is recorded. A document whose configuration is refused, such as one
naming a name no release lets be managed, is still refused whole, `release`
with it.

| `state` | `class` or `cause` | Why |
| --- | --- | --- |
| `refused` | `not-allowed` | `sync.allow_release` is off |
| `installed` | | the named release runs, already or now |
| `refused` | `older` | older than the one installed; a document never goes back |
| `refused` | `no-backup` | `policy.skip_backup_before_update` is set, and the pre-update backup is required here |
| `refused` | `not-offered` | the channel does not offer it now: it moved past it, it is older than the release staged, the channel never offered it, or its bundle did not verify |
| `refused` | `index-expired` | the channel's signed index has expired, or names another release |
| `pending` | `stopped`, `waiting`, `drift`, `unreachable` | held back, as the timer's install is, by a stopped installation, an operation waiting for a person, a configuration file that differs from what the release renders, or a registry the staging could not reach; tried again on every tick while the document is in force, a tick the hint skips included |
| `refused` | `gate` | under `gated`, the update timer's gate refuses it |
| `refused` | `upgrade-from` | its `upgrade_from` or `min_manager_version` excludes this machine |
| `refused` | `preflight` | `update` refused it before anything ran, such as a value the release needs and nothing gave |
| `refused` | `failed` | the update ran and failed or rolled back; not tried again under this serial, and a newer document naming it is tried |

**A hold** stops the update timer installing anything, `update.auto_apply` or
not, while the applied document carries it. The timer still stages and
notifies, so the row keeps showing what waits. An operator's `morzer update`
still runs, and its journal records `authority_release=hold`.

While the applied document names a version or holds, the authority owns the
release: the timer installs nothing, and the cycle installs a named one. Once
that document expires the authority owns nothing, for a version as for a hold,
and the timer decides again; `doctor` says so.

`sync now --dry-run` stages and installs nothing. It reports what it can decide
without fetching, `not-allowed`, `installed`, `older` and `no-backup`, a hold
as `held`, and otherwise that the release would be staged and installed. Since nothing is
staged, a value only an unstaged release lists plans as `unmanageable`, though
the real cycle stages first and applies it.

## Naming the least morzer

```yaml
manager:
  min_version: 0.32.0   # update morzer to this, unless it is newer already
```

A document may name the least morzer its machine runs, on a machine whose
operator lets it with
[`sync.allow_manager`](parameters.md#installation-settings-are-not-parameters),
`off` by default. One binary serves every installation on a machine, so each of
them must have it `on`, one that does not sync included. A machine on an older
morzer installs exactly that version, never the newest, as
[`self-update --to`](commands.md#self-update) does: verified with the key the
running binary embeds, and never an older one. A document names no address, no
digest and no key.

`manager` holds `min_version` alone, a release's version such as `0.32.0`. A
prerelease, another key or an empty section makes the document invalid. A
manager before 0.31.0 refuses a document carrying `manager` whole, so
`state publish` refuses to write one for a machine whose row shows an older
one: update that machine by hand once.

**It comes before anything else in the document**, in this order:

1. The cycle reads `manager`, even in a document with a section this morzer
   does not know.
2. It downloads the release, checks its signature, and runs the new binary once
   to prove it can carry on from this machine's state: that it reads each
   installation, its release, and the newest document its authority published.
   That changes nothing and takes at most 5 minutes.
3. It takes every installation's lock, looks again that nothing changed, and
   puts the new binary in place. The cycle ends there.
4. The next sync runs on the new morzer and applies the whole document, a
   release that needs that morzer included.

So `manager` and `release` can be in one document. While the update waits,
nothing else in the document is applied, at most until the document expires. An
authority that cannot wait publishes one without `manager`. A refusal refuses
`manager` alone: the rest applies on the running morzer, or is refused whole if
that one cannot parse it.

| `state` | `class` or `cause` | Why |
| --- | --- | --- |
| `installed` | | the machine runs `min_version` or newer |
| `updated` | | the new binary is in place; the next sync applies the document |
| `pending` | `locked` | an operation held an installation's lock, or changed one while the new binary was being downloaded or checked |
| `pending` | `unreachable` | the release could not be downloaded, or a sync target did not answer the new binary |
| `refused` | `not-allowed` | an installation on the machine has `sync.allow_manager` off, or cannot be read |
| `refused` | `dev-build` | the running morzer is not a release |
| `refused` | `not-writable` | the user the sync runs as cannot replace the binary, as a rootless installation's cannot replace root's |
| `refused` | `not-published` | that version is not published, or has no archive for this platform |
| `refused` | `bad-signature` | the download did not verify |
| `refused` | `proof` | the new binary did not run, or cannot carry on from this machine's state |
| `refused` | `failed` | the new binary could not be put in place |

A pending update is tried at every tick, one the hint or an unmoved git ref
would skip included, except one whose new binary found a sync target down: each
try downloads the release, so the timer tries it again only once `sync.interval`
has passed, and `sync now` at once. A failed one is not tried again under its serial; a newer
document naming it is tried. `sync status` shows the outcome and its full text,
`sync now --json` carries it as `manager`, and the machine's
[fleet row](fleet.md#what-the-row-carries) as `sync.manager`, without the text.
Morzer never goes back to an older version: an older one refuses state a newer
one saved.

An operator's `sync now` updates morzer as the timer's does. `sync now
--dry-run` downloads nothing, and says that it would.

## Setting the intervals

```yaml
sync:
  interval: 2m          # list the target every two minutes
  hint_interval: 30s    # read sync.hint every thirty seconds
fleet:
  interval: 15m         # publish the fleet row every fifteen minutes
```

A document may set how often its machine syncs and reports, on a machine whose
operator lets it with
[`sync.allow_intervals`](parameters.md#installation-settings-are-not-parameters):

| `sync.allow_intervals` | A document's `sync` and `fleet` |
| --- | --- |
| `off`, the default | refused as `not-allowed`; the rest of the document applies |
| `bounded` | taken, each value held between the machine's bounds for it |

Each value is a duration in whole seconds, such as `90s`, `2m` or `1h`. A key
the document leaves out stays at the machine's own setting, and a document
without either section hands every interval back to it. An unknown key, a key
twice, zero, a negative or a fraction of a second makes the document invalid,
and so does an empty section; it is refused whole. A document never carries a
calendar such as `fleet.schedule`. A manager whose rows are before schema 7
refuses a document carrying either section whole as `invalid`, so `state
publish` refuses to send one to a machine whose row is older.

**The bounds.** A value is held to the nearer bound, never refused, and the row
names each field held and the bound it met:

| Field | Bounds | Default bounds | Floor |
| --- | --- | --- | --- |
| `sync.interval` | `sync.interval_min`, `sync.interval_max` | `1m` to `1h` | `1m`, or `10s` with a git `sync.target` |
| `sync.hint_interval` | `sync.hint_interval_min`, `sync.hint_interval_max` | `10s` to `10m` | `10s` |
| `fleet.interval` | `fleet.interval_min`, `fleet.interval_max` | `1m` to `1h` | `1m` |

On a git target `sync.interval_min` still defaults to `1m`, so a document asking
for `10s` gets `1m` unless the operator lowers it, even on a machine whose own
`sync.interval` is `10s`. The bounds hold only a document's values, never the
operator's own settings. A bound changed later holds the document's value at
once, and the timers are rewritten in the same change.

A document's `fleet.interval` stands in for whichever of `fleet.schedule` and
`fleet.interval` the machine sets. `hint_interval` without `sync.hint`, and
`fleet.interval` on a machine with no fleet timer, are recorded and reported,
and no timer reads them.

**Applying them.** The values commit with the document's serial, and the timers
are rewritten after the state when an interval in force changed. A document
that changes only an interval in force runs a `config` operation with the record
step alone; its journal names the intervals in `intervals` and those held to a
bound in `clamped`, and its [statement](attestations.md) names the document.
Intervals that leave what is in force unchanged run nothing.

A rewrite that fails warns and fails nothing: the document's intervals are in
force, `doctor`'s `system.units` warns, and every cycle that is not a dry run
rewrites the timers until it succeeds. On a Mac, the sync job never rewrites
its own units for a document's intervals, since reloading the job stops the
tick doing it: the timers are rewritten by the next command run outside the
job, such as `sudo morzer sync now`, `config set`, `apply` or `update`, and
`doctor` warns until then.

**Handing them back.** The machine's own intervals are back in force:

- once the applied document expires, at the first cycle past it, with a warning
  and no operation, even on a tick the hint skips or one whose target does not
  answer;
- in the same journalled change that turns `sync.allow_intervals` off, changes
  `sync.authority` or `sync.target`, or turns `sync.enabled` off. Its journal
  records `sync.intervals=dropped`.

`config get sync.interval` reads the machine's own setting, and
[`sync status`](#sync-status) prints the interval in force and where it came
from. `sync now --dry-run` reports what it would put in force and what it would
hold to a bound, and changes nothing.

## Outcomes

| Result | What happened | Recorded as refused |
| --- | --- | --- |
| `ok` | the document was applied, or its values were already in force | no; recorded as applied |
| `current` | nothing newer than the last applied or refused document | no |
| `absent` | no complete pair is published | no |
| `unreachable` | the target did not answer, or an object could not be read | no |
| `bad-signature` | the newest pair is not a document the authority signed for this installation and serial, or is over the 1 MiB a document can be | no |
| `replay` | the newest document is older than the one applied or the one refused | no |
| `expired` | the newest document has expired, or the one in force has and nothing newer is published | the newest, when it is the one expired |
| `undecryptable` | the document is not encrypted to this machine, as after a rebuild | yes |
| `invalid` | the document does not parse, names another installation inside, or a value is refused | yes |
| `unmanageable` | it names what the release does not let be managed | yes |
| `failed` | its operation failed and was undone | yes |
| `manager` | the cycle ended at the document's [`manager`](#naming-the-least-morzer): morzer was updated, or its update waits. In `sync now --json` only, never in `last_fetch` | no |

A refusal records the **step** it stopped at, a **class** and the **names**
involved, and never the error's text, which can quote the value refused. The
steps are `decrypt`, `parse`, `check`, `validate`, `plan`, or the operation's
own step. The classes are the results above, and `health-check`, `runtime`,
`secrets` and `manual-intervention` for an operation that failed. The text is
kept on the machine for `sync status`.

## Commands

### sync now

```sh
morzer sync now
morzer sync now --dry-run
```

Runs one cycle and prints its outcome. Refused while `sync.enabled` is off.
Exits non-zero when a document's operation failed and was undone; every other
outcome, a refusal included, is reported and exits 0. A failure of the
machine's own before the operation runs, such as a secret store it cannot read,
also exits non-zero: it refuses nothing, and the next tick tries the document
again.

| Flag | Meaning |
| --- | --- |
| `--unattended` | One scheduled tick: when another operation holds the deployment lock, exit 0, and the next tick tries again. Without it a held lock exits as a held lock does. |
| `--dry-run` | Fetch, verify and plan the document, and change nothing. |

### sync status

```sh
morzer sync status
morzer sync status --json
```

Prints the target, the authority's key id, each interval in force and, once
`sync.allow_intervals` is on, where it came from: `(local)`, or `(document N)`
with any bound it was held to. Then the last document
applied and when it expires, the last refused with its step, class, names and
full text, what the last cycle found, and what became of the release the
applied document named, and of the morzer a document named, with a refusal's
full text. Once the applied document
stated `fleet_schema`, a `fleet row:` line says which schema the row is written
in and, when that is newer than the authority reads, a line under it names each
field that needs it. Its JSON carries `intervals_in_force`, each with `name`,
`value`, `source`, `serial` and `bound`, `intervals`, the row's block,
`units_pending` while the timers wait to be rewritten for them, and
`fleet_row`, with `authority`, `written` and `needs`, each a `field` and its
`schema`.

## The authority's commands

`state` needs no installation of its own, as `fleet ls` needs none. It runs
where the authority's key is.

### state key generate

```sh
morzer state key generate ./authority.key
```

Writes a new minisign secret key to the path and a new ML-DSA-65 key beside it,
at `<path>.mldsa65`, each unencrypted and `0400`. It prints the minisign public
key, which every machine pins as `sync.authority`; `--json` adds `public_keys`,
both keys in their typed form, and a notice on stderr names the ML-DSA key.

A machine on 0.25 or later pins both, comma-separated:

```sh
morzer config set sync.authority=RWQ...,mldsa65:...
```

From then on it refuses a document without the ML-DSA signature. Re-pinning with
the ML-DSA key added keeps the watermark, since the minisign key is the same;
a new minisign key starts a new one.

With one of the two files there, it makes only the other, so an authority made
before 0.25 gets its ML-DSA key from the same command; it refuses when both
exist. A key from `minisign -G -W` serves too, or from `minisign -G -E -W`
with minisign 2; one with a password does not, since `state publish` runs
without a prompt.

### state publish

```sh
morzer state publish --target s3://acme-state/demo --expect ./roster.yaml \
    --product demo --installation inst_01M72B61SSWFT54B6KTJC26YD0 \
    --file ./demo.yaml --key ./authority.key
```

In order:

1. Refuses an installation the roster does not list, and a roster entry with
   no key.
2. Reads the document, a change document without the envelope, and checks it.
3. Refuses a serial not newer than the newest document the authority's key
   signed on the target, since a pair is written once. A pair it did not sign
   does not count, so one planted at a high serial cannot stop it.
4. Reads the installation's fleet row, with the identity object it
   names from schema 10 on, and refuses one that does not verify against the roster's key,
   whose identity does not match it, or that carries no `age_recipient`. A row of a
   manager that reads desired state carries none when its secret store could
   not read the key, or when a 0.24 manager left a hybrid one off the row;
   `morzer doctor` on that machine says which.
5. Stamps the envelope: the serial, the issue time, and the expiry, at least a
   minute later, and `fleet_schema`, the newest row schema it reads, when the
   row shows a manager later than 0.22.0. One of 0.22.0 or before, or a
   development build, would refuse the field, so its document goes without
   it. `--json` carries the `fleet_schema` stated.
6. Encrypts the whole document to the row's `age_recipient`, and to any
   `--recipient`, which must all be one kind of age key: X25519 or hybrid
   post-quantum, never [both](../explanation/secrets.md#one-kind-of-key-per-set). It refuses a ciphertext over 1 MiB, the most a machine
   reads.
7. Signs the ciphertext with the trusted comment that names it, and with the
   ML-DSA key at `<key>.mldsa65` when that file exists.
8. Writes the ciphertext, then the `.sigs`, then the `.minisig`, then prunes.
   `--json` names the set as `signature_set`.

The prune keeps the newest three pairs the authority's key signed and removes
every other complete pair, whether an older one of its own, one an earlier key
signed, or one planted there. It removes a lone object only below the serial
just published, since one above it may be another publish in flight. Each pair
loses its signature first, then its set. A failed prune fails nothing: the next
publish prunes again.

| Flag | Meaning |
| --- | --- |
| `--target` | The target the installation publishes its row to and pulls from. Required. |
| `--expect` | The [roster](fleet.md#the-roster). Required. |
| `--product`, `--installation` | Which installation the document is for. Required. |
| `--file` | The document, or `-` for stdin. Required. |
| `--key` | The authority's minisign secret key. Required. The ML-DSA key beside it, `<key>.mldsa65`, signs too when it exists. |
| `--serial` | The serial. Default: the time in milliseconds. |
| `--valid-for` | How long the document stays valid, at least `1m`. Default `168h`. |
| `--recipient` | An age recipient to encrypt to as well, such as the authority's own. Repeat for several. |
| `--credentials-file` | The target's credentials, as `fleet ls` takes them. |
| `--proxy` | Reach the target through this proxy; repeat it for fallbacks. See [through a proxy](#through-a-proxy). |
| `--proxy-credentials-file` | A file holding `user:password` for the `--proxy` at the same position. |
| `--dry-run` | Everything but the writes. |

### state ls

```sh
morzer state ls --target s3://acme-state/demo --expect ./roster.yaml
```

Every fleet row on the target, as `fleet ls` reads them, with the newest
document published for each installation, the serial it applied, the one it
refused with the step and class, and its last fetch. A row the roster does not
list is shown as unexpected. Without `--expect`, nothing a row says is
authenticated, and the signature column says so.

### state facts

```sh
morzer state facts --target s3://acme-state/demo --expect ./roster.yaml \
    --product demo --installation inst_01M72B61SSWFT54B6KTJC26YD0 \
    --identity ./authority.age
```

Prints an installation's [facts](#facts), as its task printed them, once three
checks pass, and prints nothing otherwise:

1. its fleet row verifies against the key the roster lists, and the set beside
   it against the entry's other keys, as [`fleet ls`](fleet.md#a-key-per-suite)
   holds it;
2. the facts are the ones that row names in `facts_digest`;
3. the facts' signature verifies against that key, and its trusted comment
   names the installation;
4. with a roster entry naming a [key per suite](fleet.md#a-key-per-suite),
   `facts.age.sigs` carries a signature by each of its post-quantum keys, for
   facts. It names no installation: the verified row binds the facts, by their
   digest.

An older pair put back by a bucket writer fails the second check, and so do
facts somebody else encrypted to the authority's recipient. The machine writes
its facts and then its row as separate objects, so a read that lands while it
publishes can find them out of step. When the second or third check fails, the
row and the facts are read again, up to three reads in all with at most 300
milliseconds of waiting between them. A reread that finds the row itself not
verifying reads again too, since the publish writes the row and its signature
separately as well. A refusal is reported only when every read is refused, as
the last one found it. Then the facts are decrypted with `--identity`, the
authority's age identity. `--json` carries them in `data.facts`, with the row's
`row_published_at`. A row older than a day is said to be stale on stderr: a
bucket writer who puts back an older row with its own facts passes every check,
and its age is how that shows.

### Through a proxy

`state publish`, `state ls` and `state facts`, like `fleet ls`, take `--proxy`:
the target is reached only through the proxies named, `socks5h://`,
`socks5://`, `http://` or `https://`, tried in order and never directly, as a machine's
`sync.proxy` is. An authority has no secret state to name a login in, so
`--proxy-credentials-file` names a file holding `user:password` for the
`--proxy` at the same position, read as `--credentials-file` is: a
`/proc/self/fd/N` path keeps the password off the command line. Give one per
`--proxy`, an empty file for none. `--json` names the proxy that carried the
last request by its position, as [`proxy`](output-modes.md#every-report-goes-through-the-mode),
never its address.

## Facts

A machine tells the authority what it needs to address documents to it and to
others about it, such as a public key and the address it is reached at. The
release names a task under [`published`](manifest.md#published), and the
machine sets `sync.recipient`, the authority's age recipient, X25519 or hybrid
post-quantum. Without either, nothing is published.

After every successful apply, start, update, rollback, restore and
configuration change, the task runs with no arguments. A release that declares
[`published.refresh: publish`](manifest.md#published) also has it run before
every `fleet publish`, the timer's and an operator's, though not before the row
a sync publishes, and `published.refresh_every` only once the facts are older
than it says. It never runs after `init`, which starts nothing, and gives
way when another operation holds the lock. Output that has not changed since
the last run keeps the facts the machine has. Its stdout, at most 64 KiB, is encrypted to `sync.recipient` and signed
with the machine's key, with a trusted comment naming the installation.

A row publish on a machine that holds facts writes them beside the row as
`fleet/<product>/<installation-id>/facts.age`, its `.sigs` when the machine
holds an ML-DSA key and its authority [states schema 9](fleet.md#the-authoritys-schema),
and its `.minisig`, then the row,
which names their digest in `facts_digest`. A target that refuses the facts
gets no new row. A machine with no facts yet, or whose facts were made for a
recipient no longer set, publishes its row without either. Changing or
clearing `sync.recipient` drops the facts it had; facts already on a target
stay there until the next ones replace them.

A run that fails keeps the previous facts, and the row's `facts_problem` says
why, as a class: the task's exit status, output over the bound, an unfinished
operation that held the run back, a run that did not start for another reason,
or facts it could not encrypt, sign or keep. Never what it printed.
The run is a task operation, journalled and attested like one, not sent to
notify targets, and not what the row reports as the last operation.

The run shows as an operation of its own after the one it followed, as
`fleet publish` shows it: `run task <name>`, its steps, then done or the
failure. The update timer's and a sync's logs show the same lines. A failure,
or an interrupt during the run, warns that the previous facts stay and leaves
the operation it followed succeeded, with exit status 0. With `--json`, the
envelope carries `facts`, with no progress events of its own:

| Field | Meaning |
|-------|---------|
| `ran` | false when the run gave way, to a stopped installation or a held lock |
| `ok` | the facts were made and kept |
| `ms` | how long the task's operation took |
| `problem` | empty when `ok`; otherwise why the previous facts stay, or that what the run made was not kept because the recipient or the release changed while it ran |

An operation on a machine that makes no facts has no `facts`.

**Facts are for public halves and addresses.** morzer cannot tell a secret from
a fact, and a task that prints a credential sends it to the authority.

## What it reports

| Where | What |
| --- | --- |
| [Fleet row](fleet.md#what-the-row-carries) | `age_recipient`, `facts_digest`, `facts_problem` and `staged`, the release the channel staged, and a `sync` block with the applied and refused serials, steps, classes and names, never a refusal's text, `pending`, the parameters kept for the staged release, by name, `release`, what became of the release the applied document named, and `intervals`, what became of its `sync` and `fleet` sections. A cycle publishes the row to the installation's backup targets when its outcome is news: a document applied or refused, or a result unlike the last |
| [Statement](attestations.md) | a `desired_state` block naming the document's serial, ciphertext digest and the authority's key id, on the configuration's statement and on the statement of an update the document named |
| [Notifications](../operating/notifications.md#what-is-sent) | `sync.refused` once per refused document, `sync.expired` when a cycle first finds the document in force expired |
| `config list`, `status --json` | the pending values, with the release they were checked against, and their names |
| `doctor` | `system.units` warns while the timers wait to be rewritten for a document's intervals; `sync.authority` warns when the document in force expires within a day or has expired, or the target has not answered for more than three intervals; `sync.hint` warns when the hint has not been readable for more than three; `sync.release` warns while a hold is in force and a newer release is staged, and when a hold or a pending release lapsed with its document; `sync.fleet-schema` warns while the row is in a newer schema than the applied document says the authority reads, and names the fields that need it |
| Supervisor | `<product>-sync.timer` and `<product>-sync.service` while `sync.enabled` is on, every `sync.interval` in force after the last tick, or every `sync.hint_interval` in force with a hint when it is shorter, with up to a third of it as spread |

## A local change to a managed name

While sync is enabled, `config set` and `config apply` refuse to change a
parameter, secret or setting the release lets the authority manage, and name the
authority's key. `--force` proceeds, and the authority's next document sets the
value back. `update --set` of a parameter the release being installed lets the
authority manage, or of one pending, is refused the same way, and with `--force`
the value given wins over the pending one. The `secret` commands are unchanged.

## What a document can never change

Settings are limited to `installation.domains` and `installation.profile`, and
only those the release also lists. A document can never change `sync.*`, which
names whom the machine follows, nor `release.*`, `update.*`, policy, recipients,
or backup and notify targets. Its `release` section is not a setting: it names
a release only on a machine whose operator set `sync.allow_release`, and only
one that machine's own channel offers. Its `sync` and `fleet` sections are not
settings either: they set intervals only on a machine whose operator set
`sync.allow_intervals`, and only within its bounds. Its `manager` section
updates morzer only on a machine whose operator set `sync.allow_manager` on
every installation, and only to a release this project signed. Changing `sync.authority` is a local act, and it
clears the serials the machine applied and refused, so a new authority starts a
watermark of its own.

An installation imported with `--mode dev` drops `sync.*`: a sandbox keeps
production's installation id and would otherwise read production's documents.
