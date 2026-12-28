---
title: The fleet view
icon: lucide/network
summary: Each installation publishes one small row at a stable key, and a stateless command reads them back — what the row carries, what it never carries, and what a roster is for
---

# The fleet view

An operator or vendor with twelve deployments wants one screen: what version
each is on, whether it is up, and which one stopped reporting three weeks ago.

The obvious way to build that is a control plane — a privileged agent on every
machine, inbound connectivity to hosts whose selling point is that they are on
someone else's network, and a second source of truth about installation state
that will disagree with the first exactly when it matters.

morzer does not do that, because the valuable half does not need it. "What is
running where" is a **read**, and reads need a place to put facts and a way to
read facts back. Each installation writes one small document to a target it
already uses; `morzer fleet ls` lists them.

Nothing polls a managed machine. Nothing listens on one. And there is no command
here that acts on one — see [what this will never do](#what-this-will-never-do).
`fleet forget` deletes a gone machine's objects from a target, and acts on no
machine either.

## Publishing

```sh
morzer fleet publish
```

The row goes to the same targets this installation keeps its backups on, at a
key derived from the product and the installation id:

```text
fleet/<product>/<installation-id>/status.json
fleet/<product>/<installation-id>/status.json.minisig
fleet/<product>/<installation-id>/identity.json
```

`identity.json` is beside a row of [schema 10](#the-authoritys-schema) or later,
which keeps the machine's keys in it: see [the identity object](#the-identity-object).

The signature is detached and covers the bytes as published, so checking one is
`minisign -Vm status.json -P <key>` — the same gesture as an
[attestation](attestations.md), not a second thing to learn.

A `status.json.sigs` beside a row is a post-quantum signature file: a machine
that holds an ML-DSA key writes it, after the row and before the `.minisig`,
when its authority [reads schema 9](#the-authoritys-schema). `fleet ls` treats it as the row's own, as it does the
`.minisig`, and reports one with no row beside it as a problem. Beside a row
the [roster](#the-roster)'s minisign key verified, the set is read and judged
against the roster entry's other keys, never the row's: see
[a key per suite](#a-key-per-suite). Beside any other row it is only noted, as
`mldsa65 unverified`, since nothing anchors a key to check it with. `--json`
carries each row's `signatures`, a list of `suite` and `result`. The same file
beside `facts.age` is the facts', not a row.

`morzer init` installs a timer for this on any machine that has a backup
target — see [Publishing on a schedule](#publishing-on-a-schedule). Running it
by hand is safe at any time and safe to repeat.

| Flag | What it does |
| --- | --- |
| `--target` | publish to one target instead of all of the installation's |
| `--credentials-file` | a YAML credential document, for a target whose keys are not in the secret store |
| `--proxy` | reach the target through this proxy (`socks5h://`, `socks5://`, `http://` or `https://`); repeat it for fallbacks, tried in order, and the target is never connected to directly. See [reaching a target through a proxy](backup-targets.md#reaching-a-target-through-a-proxy) |
| `--proxy-credentials` | the secret holding `user:password` for the `--proxy` at the same position |
| `--proxy-credentials-file` | a file holding `user:password` for the `--proxy` at the same position, read as `--credentials-file` is, so a `/proc/self/fd/N` path keeps it off the command line; once per `--proxy`, an empty file for none; not beside `--proxy-credentials` |
| `--dry-run` | print the row that would be published and write nothing |
| `--force` | replace whatever is at the key, skipping the ordering check below, and write a row its [heartbeat](#a-heartbeat) would leave in place |

`--dry-run` prints the document itself rather than a description of it, which
is the honest way to answer "what would leave this machine".

### A failed publish fails nothing

A row that did not leave is a gap in a *view* whose subject — the deployment —
is fine, and this machine still knows everything the row would have said. So an
unreachable target is reported per target and the command carries on. It exits
non-zero when one did not answer, so a cron job finds out.

On a Mac, a publish before the engine answers exits 7 and publishes nothing,
yours as well as the timer's, and the start at boot publishes once the engine
answers; see [what runs at boot](../explanation/platforms.md#what-runs-at-boot-and-on-schedule).

This is the same asymmetry [attestations](attestations.md) have, and the
opposite of what a [backup](../operating/backups.md) does. A backup that did not
leave the machine is a data-loss risk that has already materialised; a row that
did not leave is bookkeeping.

### Replacing in place, without going backwards

The key is stable and every publish replaces what is there. So a slow publisher
finishing after a fast one would otherwise install stale state as current — a
real hazard once a timer runs beside an operator typing `morzer fleet publish`.

Before writing, the publisher reads what is at the key and declines to replace a
row that is **newer**, or one written by a **newer manager**. `--force`
overrides both.

That check is deliberately best effort. The credential a managed machine holds
for a shared bucket should be write-only and prefix-scoped, and a write-only
credential cannot perform this read. Refusing to publish would make the safer
credential the one that breaks the feature, so the row is published and the
report says the check did not happen:

```sh
morzer fleet publish --json | jq -r '.data.targets[] | select(.unchecked) | .url'
```

What else a machine's credential and a reader's must grant on the target, with
an example policy for each, is in [objects on a target](objects-on-a-target.md).

## Reading

```sh
morzer fleet ls s3://bucket/prefix
```

```text
2 row(s) on file:///tmp/fleet-target
  PRODUCT  VERSION  HEALTH  PUBLISHED  DRIFT  BACKUP      SIGNATURE
  demo     1.3.0    2/2 up  0s ago     none   3h0m0s ago  signed
  web      1.0.0    3/3 up  0s ago     none   none left   signed

  a row is called stale once it is older than 24h0m0s

  no roster was given, so no row below is authenticated and no absent installation can be shown;
  both need the roster that binds an installation id to a public key
```

Two installations, on two machines, read from one of them — which is the whole
feature. Neither machine knows anything about the other; both wrote a document
to the same place.

Stateless: no daemon, no database, no cache, and nothing on this machine is read
or written. It runs on a laptop. With no target URL, the installation on this
machine names its targets.

| Flag | What it does |
| --- | --- |
| `--expect` | a [roster](#the-roster): which installations should be there, and the key each signs with |
| `--stale-after` | call a row stale once it is this old (default 24h; a negative value judges nothing) |
| `--credentials-file` | a YAML credential document for the target |
| `--proxy` | reach the target through this proxy (`socks5h://`, `socks5://`, `http://` or `https://`); repeat it for fallbacks, tried in order, and the target is never connected to directly. See [reaching a target through a proxy](backup-targets.md#reaching-a-target-through-a-proxy) |
| `--proxy-credentials-file` | a file holding `user:password` for the `--proxy` at the same position, read as `--credentials-file` is, so a `/proc/self/fd/N` path keeps it off the command line; once per `--proxy`, an empty file for none |

`--json` emits the same data, and that is where anyone wanting a dashboard
starts. A static site generated from these objects is a fine thing to build; it
is not in this repository.

### Nothing is hidden

A row that will not parse, one written by a newer manager, one whose object
cannot be fetched, or one sitting at a key that names a *different* installation
is printed carrying that problem. `fleet ls` exits non-zero when there is one.

A view that quietly dropped what it could not read would report health it never
observed, which is worse than no view at all.

### What `not checked` means

Two columns can say `not checked`, and it is a different statement from a zero.

- **health** — the container runtime did not answer when the row was published.
  A deployment that is genuinely down publishes `0/3 up`. The distinction is
  carried in the payload as an absent count rather than a zero, so a machine
  whose daemon is wedged never looks like a machine whose services stopped.
- **drift** — no release is installed, or its configuration could not be
  rendered.

The `not checked` case is the one this design exists to make visible: reading
installation state needs no Docker call, so a machine whose runtime is the
problem can still publish a row saying exactly that.

A publish checks the installed release against the digest recorded when it was
installed, but hashes its files again only when one was added, removed or
renamed, or one's size, modification time or mode changed, since the last
publish did. An edit that keeps all three is found by `doctor`, `update`,
`rollback` and `release verify`, which hash every file every time.

### What the backup column says

The `backup` column reads the row's [`backup` block](#the-backup-block):

| Cell | What it means |
| --- | --- |
| an age, such as `3h0m0s ago` | every backup target took a backup at least that new, and it is the newest backup this machine took |
| an age with `(behind)` | every target took a backup that new, and the machine has taken a newer one that has not reached every target |
| `none left` | at least one configured target has taken no backup this machine pushed, or no target is configured |
| `elsewhere` | `backup.scheduled` is off: the machine is backed up at the storage layer |
| `unknown` | the machine could not read its backups or its push record; the reason is printed below the table |
| `—` | the row has no block, because a manager before schema 4 published it |

`, no recovery key` follows any of them when the secret store has no recovery
recipient, the offline key a [lost machine](../operating/recovering-a-lost-machine.md)
is recovered with.

## What the row carries

| Field | What it is |
| --- | --- |
| `schema` | the payload version, stated rather than inferred |
| `bound` | what a signature over this row does and does not prove |
| `product`, `installation_id` | which installation this is |
| `mode` | `dev` on a sandbox, absent on a production machine |
| `version` | the release currently installed |
| `staged` | the release the channel staged and this installation has not installed, absent when none is; a [desired-state document](desired-state.md#names-for-the-staged-release) may give values for the names it manages |
| `manager_version` | which manager published it |
| `health` | services and running counts, or why they were not taken, and `attention`, how many operations hold the next `apply` back, as [`status`](commands.md#status) lists them |
| `drift` | how many configuration targets differ — a count, never a diff |
| `last_operation` | id, kind, outcome and when |
| `signing_key` | the public half, for comparing a fingerprint by eye |
| `signing_keys` | the public half of each key the machine signs with, one per suite, typed, beside `signing_key`'s minisign line; display only, like it. A reader keeps each that parses as a key, the first of its suite, and drops the rest. Schema 9 |
| `age_recipient` | this machine's age public key, which an authority encrypts [desired-state documents](desired-state.md) to; trusted only from a row that verifies against the [roster](#the-roster). Read whole up to 1,959 bytes, a hybrid post-quantum key's length, which needs [schema 8](#the-authoritys-schema); 0.24 left a hybrid machine key out rather than cut it |
| `sync` | whether sync is enabled, the authority's key id, `authority_keys`, each suite [`sync.authority`](desired-state.md) pins with its `suite` and `key_id`, never the key (schema 9), the serials it applied and refused with the step, class and names, its last fetch with `proxy`, the position in `sync.proxy` of the proxy that carried it (never its address), `interval`, how often it fetches a document as a duration such as `15m0s`, in the whole seconds its timer runs, `last_hint`, when the strings of the [hint](desired-state.md#a-hint) it reads before listing last changed, and `hint_state`, `ok`, `unreadable` or `off` (never the hint's name or its strings), `pending`, the parameters a document left for the staged release, by name and never by value, `release`, what became of the release the applied document [named](desired-state.md#naming-the-release): `version` or `hold`, `state`, `class` when refused, `cause` when pending, and `at`, never a refusal's text, `hint_interval`, how often the hint is read, while one is set, and `intervals`, what became of the applied document's [`sync` and `fleet` sections](desired-state.md#setting-the-intervals): `state`, `class` when refused, `names`, the fields it set, `clamped`, each field held to a bound with `name` and `bound`, and `at`, never a value the authority sent; `interval` and `hint_interval` are the ones in force, a document's included; and `manager`, what became of the morzer a document [named](desired-state.md#naming-the-least-morzer): `version`, `serial`, `state`, `class` when refused, `cause` when pending, and `at`, never a refusal's text (schema 11); absent when no sync target or authority is configured |
| `facts_digest` | the sha256 of the [facts](desired-state.md#facts) published beside this row, which an authority uses only when they are these |
| `facts_problem` | why the latest facts run did not replace them, as a class: the task's exit status, too much output, an unfinished operation that held the run back, or a run that did not start for another reason |
| `backup` | where this installation's backups are: see [the backup block](#the-backup-block) |
| `fleet_schedule` | the calendar expression this row is published on, and its facts refreshed before it, the hourly default included; absent while neither a backup target nor a git `sync.target` is configured, since no fleet timer runs then and the row is published only by hand, and while the timer runs on `fleet_interval`: see [publishing on a schedule](#publishing-on-a-schedule) |
| `fleet_interval` | how often this row is published instead, as a duration such as `15m0s`, when the timer runs on an interval, a document's included; never beside `fleet_schedule` |
| `identity_digest` | the sha256 of the [identity object](#the-identity-object) beside this row, which carries `signing_key`, `signing_keys` and `age_recipient` in its place. Schema 10 |
| `heartbeat` | the longest the machine leaves an unchanged row on a target, as a duration such as `15m0s`: its [`fleet.heartbeat`](#a-heartbeat), stated only while it is in force; a reader calls the row stale only once it is older than this too. Schema 10 |
| `published_at` | when this row was written |

Rows are schema 11, which added the `sync` block's `manager`, written only for
an authority that [states it](#the-authoritys-schema). Schema 10 moved
`signing_key`, `signing_keys` and `age_recipient` into the
[identity object](#the-identity-object) beside the row, named by
`identity_digest`, and added `heartbeat`, under the same rule. Schema 9 added
`signing_keys` and the `sync` block's `authority_keys`. Schema 8 added the `backup` block's
`attestations` and widened `age_recipient` from 300 bytes to 1,959, a hybrid
key's length. Schema 7
added `fleet_interval` and the `sync` block's `hint_interval` and `intervals`.
Schema 6 added the `sync` block's `last_hint`,
`hint_state` and `release`. Schema 5 added `fleet_schedule`, the `sync` block's `interval`
and its last fetch's `proxy`. Schema 4 added `backup`. Schema 3
added `staged` and the
`sync` block's `pending`. Schema 2 added `age_recipient`, `sync`, `facts_digest` and `facts_problem`. A
manager refuses a row of a newer schema than it reads as written by a newer
manager.

### The authority's schema

An authority's [desired-state document](desired-state.md#the-document) can say
which schema its manager reads, in `fleet_schema`. A machine that applied one
writes its row in that schema when it is older than its own, and nothing in
the row needs a newer one. So a machine whose manager is updated before the
authority's is still read, and still sent documents, until it uses a field
the authority's schema lacks. Then it writes its newest schema, short of 9,
as a machine whose authority says nothing always does, and `sync status` and
`doctor` name the field.

| Schema | Needed for | Left out of an older row |
| --- | --- | --- |
| 7 | `fleet_interval`, `sync.intervals` | `sync.hint_interval` |
| 8 | an `age_recipient` longer than 300 bytes, a hybrid key | `backup.attestations` |
| 9 | nothing; written only for an authority that states 9 | `signing_keys`, `sync.authority_keys` |
| 10 | nothing; written only for an authority that states 10 | `heartbeat`; the keys stay in the row, with no `identity.json` |
| 11 | nothing; written only for an authority that states 11 | `sync.manager` |

Schema 9 goes further: a machine writes it, and the `.sigs` beside its row and
its facts, only for an authority whose document states 9 or later. One that
states less, or nothing, may run a manager that lists a `.sigs` as a row of
its own, broken, so it gets schema 8 and no set, whatever keys the machine
holds. Schema 10 is written only for an authority that states 10, since a
manager before 0.26 lists `identity.json` as a broken row, and schema 11 only
for one that states 11: a manager before 0.31 refuses a row of it, so read a
fleet with 0.31.0 or later wherever you read it once its documents come from
one. An authority that goes back to an older manager can neither read such a row
nor publish to its machine. A machine writes no schema older than 6. Each later schema adds its row here.
A field that needs its schema keeps the row at it while it holds a value; one
that does not is left out of an older row, as the manager that wrote that
schema left it out.

A machine learns the schema only from a document it applied, both its manager
and the authority's being later than 0.22.0: `state publish` leaves the field
out for a row from 0.22.0 or before, whose manager would refuse the whole
document. So update the manager you publish and read the fleet with first, and
let it publish to each machine once, before that machine's manager moves past
it.


### The identity object

From schema 10, a row carries its keys in an object of its own beside it,
`identity.json`, and names it by `identity_digest`: `signing_key`,
`signing_keys` and `age_recipient`, which change only when the machine's keys
do, so a row re-sent each minute no longer re-sends them.

The machine writes it before the row that names it, and only when the row
already on the target names another one, as a key rotation makes it, or at the
first write of the row in each hour, as it does [facts](desired-state.md#facts),
so one deleted by hand or by a bucket's lifecycle rule is back within the hour,
or within the hour and the [heartbeat](#a-heartbeat) while one leaves the row
unchanged. A target whose row could not be read, one this machine's last
write to did not finish, as when the row failed after the identity was
written, or a `--force` publish, gets it every time, and the facts with it. It carries no signature: a reader trusts it through the row's digest
alone. In a [git repository](desired-state.md#in-a-git-repository) it is in
every commit of the machine's ref, which sends nothing once the repository
holds it.

A reader fetches it with the row and fills the row's keys from it, and
trusts it as far as it trusts the row, through that digest: a row whose
identity is missing, not the one it names, or of a newer schema is a row
carrying that problem, and `state publish` encrypts to no such row. Signatures
beside it are not read. `fleet ls` and `state ls` leave it out of the rows, as
they do `facts.age`, and `fleet forget` and `installation remove` delete it
with the row. `fleet publish --json` reports the row with its keys filled in,
as a reader reads it, so a [roster entry](#getting-the-three-fields-off-a-machine)
is copied from it as before.

### The backup block

Built from what the machine already knows when it publishes. No target is
listed to build it.

| Field | What it is |
| --- | --- |
| `targets` | how many backup targets the installation configures |
| `last_at` | when the newest backup was taken; absent when there is none |
| `pushed_at` | of the newest backup each configured target took, the time of the oldest; absent when a configured target has taken none |
| `recovery_recipient` | whether the secret store has a recipient of kind `recovery` |
| `scheduled` | `false` only when `backup.scheduled` is off; absent otherwise |
| `expected` | `true` when the installed release declares [`backup.off_machine: expected`](manifest.md#off-machine-backups); absent otherwise |
| `problem` | why the release, the backups, the push record or the recipients could not be read; a field that could not be read is absent, never zero or false |
| `attestations` | how many [attestations](attestations.md#keeping-fewer-of-them) the installation keeps: `kept`, [`retention.attestations`](parameters.md), on this machine, and `kept_remote`, `retention.attestations_remote`, on each backup target; each a count, or `null` when unset, which keeps them all. Absent from a row of schema 7 or older. Counts only: never a target, and never how many are held |

Read `pushed_at` against `last_at`. The same time means the newest backup
reached every target. An older `pushed_at` says how far the furthest-behind
target lags. An absent `pushed_at` means at least one target has taken nothing
this machine pushed: a target added or replaced has taken nothing until the
next push reaches it.

`pushed_at` comes from a record the machine keeps of each target that took a
whole copy, written by the backup operation's push and by `backup push`. A push
that fails at a target removes what it wrote there, so that target's entry for
the same backup goes too. The record says what was delivered, not what a target
still holds: for that, run `doctor` on the machine: its
[`backup.target-freshness`](../operating/backups.md#what-doctor-says) lists
each target. A deleted record, or an `installation import`, costs a row without
`pushed_at` until the next push.

## What the row never carries

Parameter values, hostnames, container logs, configuration content, a backup
target's URL or name, and anything the [support bundle](support-bundle.md)
refuses. The payload is deliberately
smaller than a support bundle and smaller than an attestation: it is a *row*,
not a record.

A machine that publishes [facts](desired-state.md#facts) writes them **beside**
the row, never in it, as `facts.age` with its signature. They are encrypted to
the authority's recipient, so the bucket never holds them in plaintext, and the
row names only their digest.

Drift is the clearest case. It is published as a count of targets that differ
and never as the diff, because the number is the signal an operator acts on and
the files are on the machine for whoever is allowed to look at them. A shared
bucket holding twelve machines' configuration would be exactly the artifact this
design exists not to produce.

## The roster

Without one, `morzer fleet ls` cannot tell you two things, and they have one
cause. It prints both on every run rather than leaving them to this page.

**It cannot authenticate a row.** The `signature` column says a signature is
*there* — never that it checks out. This is not laziness about verification: the
key a row names is part of the row's own claim, and rows from several machines
share one bucket. A machine overwriting its neighbour's row rewrites the
payload, the embedded key and the signature together, and the result verifies
perfectly against itself. Checking a row against its own key therefore
establishes nothing against the only attacker this design has, which is why it
is not done at all rather than done and captioned.

**It cannot show an installation whose row is not there.** A machine that stops
publishing leaves its last row behind, and that one goes stale on its own. What
a listing structurally cannot show is an object that was never written, or one
somebody removed: neither can announce itself, so a table built from a listing
is complete by construction and complete-looking tables are the failure mode of
every fleet view ever built.

One file answers both, because they are one fact: *these installations, signing
with these keys, are the fleet*.

```yaml title="roster.yaml"
schema: 2
installations:
  - product: demo
    id: inst_01K2Z9QW8ERT6YH3VXNBM5CDFG
    key: RWT7rtLRtKF6w2xzWe+mSOZBhXrz+VxeN1mdnNL2xgQq1jwtbt+ccErb
  - product: web
    id: inst_01K3A7B2C9DEF4GH5JK6MN7PQR
    key: RWQ+QYtyW1lxQKN6N1DPOpPdi0VlWcoWadP9MjAAv8cpNYDqQ9jDLnpM
```

| Field | |
| --- | --- |
| `schema` | the roster's own version, stated rather than inferred |
| `product` | which product this installation runs |
| `id` | its installation id — the one in the key it publishes at. `inst_` and a ULID; an installation created by an older morzer keeps the `op_` id it was given |
| `key` | the minisign public key it signs with — the single base64 line, not the whole `.pub` file, or the same line after `minisign-ed25519:`; optional, see below |
| `keys` | instead of `key`, every key it signs with, one per suite, the minisign key among them: see [a key per suite](#a-key-per-suite). Schema 2 |

A roster of schema 1 is still read; it takes only `key`, a minisign key. A
manager before 0.25 refuses a roster of schema 2 by its version.
Keep it in version control beside whatever else describes the fleet. It is the
anchor for every verdict the reader prints, so it wants reviewing when a machine
joins and diffing when one leaves.

The file is refused, naming the entry, rather than read into a table: a
duplicate installation, an id that could never be a key, a schema that is not a
version, and a key that is not a minisign public key — the `.pub` file pasted in
whole, a line the terminal wrapped, or one truncated in transit — an entry
giving both `key` and `keys`, two keys of one suite, and `keys` with no
minisign key among them. A key that
cannot verify anything reports the machine it names as `unverifiable` on every
run, which is indistinguishable from the attack the roster was added to catch,
so a typo is worth catching at the file instead.

### Getting the three fields off a machine

A dry-run publish prints the row a machine *would* publish, and all three fields
of a roster entry are in it:

```sh
ssh box 'morzer fleet publish --dry-run --json' |
  jq -r '"  - product: " + .data.row.product,
         "    id: "      + .data.row.installation_id,
         "    key: "     + .data.row.signing_key'
```

The key has to arrive out of band — that is the whole point of it being the
anchor. A dry run mints nothing, so this is safe to run on a machine that has
never signed; such a machine prints an empty key, because it does not have one
yet. Running any real operation gives it one.

### What a roster changes

```text
2 row(s) on file:///tmp/fleet-target
  PRODUCT                          VERSION  HEALTH  PUBLISHED  DRIFT  BACKUP      SIGNATURE
  demo/inst_01ACCEPTANCEWENTQUIET  —        —       —          —      —           —
  demo                             1.3.0    2/2 up  0s ago     none   3h0m0s ago  verified
  web                              1.0.0    3/3 up  0s ago     none   none left   verified
  ROW                              WHAT IT SAYS
  demo/inst_01ACCEPTANCEWENTQUIET  the roster expects this installation; no target holds a row

  the roster expects 3 installation(s); 2 published a row and 1 did not
```

The first line of the table is the one the roster exists for. Nothing on the
target says that installation should be there; only the roster does — which is
also why the headline counts two rows above a table of three. The count is what
the target holds, and that line is there precisely because it holds nothing for
it.

The `signature` column now answers a question rather than reporting a fact:

| Verdict | What it means |
| --- | --- |
| `verified` | the key the roster binds to this installation produced these bytes |
| `signed-by-another-key` | the signature is valid, and made by the key the *row* carries, or from schema 10 the identity object it names, which the roster does not name — this is what one machine overwriting another's row looks like |
| `missing-signature` | the roster says this installation signs, and this row arrived without a signature |
| `unverifiable` | a signature is there and no key available accounts for it |
| `signed` | a signature is there and nothing checked it: no roster, or none that names this installation, or no key bound to it |
| `unsigned` | there is none, and nothing expected one |

The last three columns of a row that failed verification are dashes, and its
payload is not printed at all. A caption beside an impostor's `3/3 up` would be
the caption doing the work.

`fleet ls` exits non-zero for an absent installation and for the three failing
verdicts. It does **not** for a row from an installation the roster says nothing
about: that row is shown and noted, because a roster covering three of twelve
machines is a legitimate way to start, and a reader that failed on the other
nine would be unusable on the way in.

### A key per suite

A machine that signs with a post-quantum key too lists it under `keys`, beside
its minisign key, which every row's signature is still checked against:

```yaml title="roster.yaml"
schema: 2
installations:
  - product: demo
    id: inst_01K2Z9QW8ERT6YH3VXNBM5CDFG
    keys:
      - RWT7rtLRtKF6w2xzWe+mSOZBhXrz+VxeN1mdnNL2xgQq1jwtbt+ccErb
      - mldsa65:<the base64 key>
```

Once the minisign key verifies a row, the set beside it is judged against the
entry's other keys. A set that is not a signature file, or that carries a
signature of a suite the entry names a key of and none that verifies against
it, makes the row `unverifiable`. A row with no signature of a suite the entry
names a key of is `missing-signature`: the entry says the machine signs with
that key. Either way the row's payload is not shown, and `state publish` and
`state facts` refuse it as they refuse a row the minisign key does not verify.
The facts beside the row are held to the same keys, through `facts.age.sigs`,
which the machine signs at publish under the same rule as the row's set: see
[`state facts`](desired-state.md#state-facts).

So list a machine's post-quantum key only once it signs with one. A key the
row carries in `signing_keys` is never one a row is checked against; only the
roster's are.

### A key is optional, and the reader says which are missing

An entry with no `key` still says the installation is expected, so absence
reporting works before you have collected a single public key. The trade is
stated on every run:

```text
  the roster binds no key to demo/inst_01ACCEPTANCEWENTQUIET, so nothing published under it can be
  authenticated; `morzer fleet publish --dry-run --json` prints the key on the machine itself
```

### What a roster still does not buy

The anchor is a file you maintain, and nothing here can check that it is right.
A key transposed between two entries reads exactly like a machine overwriting
its neighbour's row, and this reader does not pretend to tell them apart. It
says so under every table.

## Publishing on a schedule

An installation with a backup target, or a git
[`sync.target`](desired-state.md#in-a-git-repository), which then takes its row
in place of the backup targets, gets a systemd timer that publishes its row. It
arrives when the first target is added and goes when the last one is removed — `morzer init` runs before any target exists, so this is not a unit you
get at install time, and a timer with nowhere to publish would fail on every
tick. A unit that fails on every tick is one an operator learns to ignore.

| Unit | |
| --- | --- |
| `<product>-fleet.timer` | on `fleet.schedule`, hourly by default, with a randomised delay so twelve machines do not write at the same second |
| `<product>-fleet.service` | one publish; `Persistent=true` on the timer catches up a machine that was off |

Hourly, where the backup and update timers are daily, and the difference is
deliberate: a row's only value is its age. `fleet ls` calls a row stale after a
day, so a daily publisher would sit at that threshold and report healthy
machines as stale whenever the two drifted apart.

`fleet.schedule` changes it, as a systemd `OnCalendar` expression, and
unsetting it brings back the hourly default. The facts of a release that asks
for it are refreshed before each publish, so a machine an authority judges by
its facts reports as often as this says, unless the release bounds how often
with [`published.refresh_every`](manifest.md#published):

```sh
morzer config set fleet.schedule='*:0/15'   # publish, and refresh facts, every 15 minutes
```

Under systemd, each publish is delayed by up to 15 minutes, so machines that
share a prefix are spread out. Where `systemd-analyze` can measure the
schedule, the delay is at most a third of its period, and on systemd 247 or
later it stays the same on a machine, so a short schedule keeps its cadence. On
a Mac a publish runs at the time the schedule names.

On a Mac, launchd runs a schedule at fixed times only, so a repetition such as
`*:0/15` is refused there; `*:15` publishes at a quarter past each hour. The
forms it takes are in [schedules on a Mac](parameters.md#schedules-on-a-mac).

To publish every so often rather than at set times, give `fleet.interval`
instead: the timer then runs that long after the last publish, with a random
delay of up to a third of it, and two minutes after boot. On a Mac launchd
runs it every interval with no random delay, and the start at boot publishes
once an interval has passed since the last. A machine runs one or the other, so setting either while the other is set is refused unless the same
[change](parameters.md#several-names-in-one-change) unsets it:

```sh
printf 'settings:\n  fleet.interval: 15m\nunset:\n  settings: [fleet.schedule]\n' | morzer config apply
```

The row carries the schedule as `fleet_schedule`, or the interval as
`fleet_interval`, and how often the machine fetches documents as
`sync.interval`. An authority reads them, and changes them only where the
machine's operator set `sync.allow_intervals`, within the bounds the operator
set: see [setting the intervals](desired-state.md#setting-the-intervals).

A tick that failed is not retried. A row that did not leave is a gap in a view
whose subject is fine, and the next tick carries the current truth rather than
an hour-old one.

### A heartbeat

On a short `fleet.interval`, most rows differ from the one before only in
`published_at`. `fleet.heartbeat` lets a machine leave such a row where it is:

```sh
morzer config set fleet.heartbeat=15m
```

The timer still runs at the interval, and the facts are still refreshed. A row
is written to a target when anything in it but `published_at` changed since the
row this machine last wrote there, when one of its signatures went without it
then because signing failed, or when the heartbeat could pass before the next
run, which may come an interval and a random delay of up to a third of it
later; otherwise `fleet publish` reports the target as `unchanged`, which is
not an error. Each target is judged on its own, so one that refused the row,
or took only part of it, is written to at the next run, and `--force` writes
it regardless. The facts and the identity go with the row, never without it. The machine keeps the digest of what it last
wrote whole to each target, and when, in `fleet-rows.json` beside its state,
with a heartbeat or without one; deleting it costs one write of the row, the
facts and the identity to each. Two publishes at once, the timer's and one
typed, take turns with it, the second waiting up to 30 seconds. A publish
that cannot update it does not write to a target it names, since the next
run would take that target to hold whatever this one left there. One it
cannot read is removed before any target is written, and while it can be
neither read nor removed, no target is written.

The heartbeat is a duration of at least `1m` and of at least the fleet
interval, a document's included when it is set; unset, as by default, every run
writes the row. It is in force only while the timer runs on an interval shorter
than it, never on `fleet.schedule`, and only in a row of
[schema 10](#the-authoritys-schema) or later, which states it as `heartbeat`. A reader
calls such a row stale only once it is older than both its own threshold and
the heartbeat, and `doctor`'s check of a git `sync.target` allows a row that
states a heartbeat to be that and a period old, and any other two periods. A row of an older schema is written at every run,
as its readers judge it by the interval. It is this machine's own setting: no
document sets it.

## Forgetting a machine that is gone

```sh
morzer fleet forget inst_01K2Z9QW8ERT6YH3VXNBM5CDFG --product demo --target s3://bucket/prefix
```

`installation remove` deletes its own row and facts as it goes. A machine that
was lost, or rebuilt under a new id, leaves its row, its facts, every
signature beside them and its identity object on the target, and every
`fleet ls` and manager poll reads them again. `fleet forget` deletes them: the
row first, in a call of its own, then the rest, so a target that refuses the
row keeps it whole. On a git target the installation's ref goes with its last
file.

It refuses, unless `--force`:

- an installation of that id on this machine, whose own
  [removal](installation-commands.md) deletes its row, and whose next publish
  would write it again;
- an installation record of that product on this machine that is there and
  cannot be read, as when it is corrupt, unreadable, written by a newer
  manager, or behind a link to a volume that is not mounted, since it may be
  that installation;
- a row published within `--stale-after`, or within its heartbeat if that is
  longer, since its machine may still publish;
- a row it cannot read, as with a write-only credential, since it cannot tell
  then.

The row is read unverified: its `published_at` is reported, and used only to
refuse. A row that is not there, or
that does not say when it was published, is what a crash or a one-off publish
leaves, and is forgotten. A target that refuses a delete fails the command,
which says what stays; run it again once the target lets it delete.

| Flag | What it does |
| --- | --- |
| `--product` | the installation's product; required |
| `--target` | the target the row is on, a git repository among them; required |
| `--stale-after` | forget a row only once it is this old, or its heartbeat if longer (default 24h) |
| `--credentials-file` | a YAML credential document for the target, which must read and delete |
| `--proxy`, `--proxy-credentials-file` | as for [`fleet ls`](#reading) |

`--dry-run` deletes nothing and lists the keys. `--json` reports the target,
the installation, the row's `published_at` as it read, and the keys. Nothing is
locked, attested or kept on the machine that runs it: the authority needs no
installation, and the target is the record.

## What this will never do

There is no `fleet update`, no `fleet exec` and no fan-out. Updating ten
machines means ten `morzer update`s over ssh, and the fact that this is tedious
is the point: it keeps the destructive path per-machine, per-decision, and
locally journalled.

A console that can act needs to know who may act, which is an authorisation
model, which is a control plane. Every user of the fleet view will ask for this
within a week. The refusal is the product.

[Desired state](desired-state.md) does not change that. An authority may
publish values for a machine, and only the machine applies them: to itself,
within the names its release lets be managed, behind its own health checks.
Nothing here or there acts on a remote machine.

## A sandbox must not publish into a production prefix

An installation imported from a production export keeps its id — deliberately,
because restore checks against it — and a recovery export carries backup targets
and their credentials. So a sandbox rebuilt from a production export would hold
the customer's bucket, the customer's credentials, and a matching id.

`morzer installation import --mode dev` drops everything that would let a
throwaway machine act on production's infrastructure, and it does so from one
list rather than one line per hazard:

| Dropped | What a sandbox would otherwise do |
| --- | --- |
| `backup.targets` | write into production's bucket — and fleet rows go to the same targets, so this covers them too |
| `notify.targets` | report into production's alerting; a webhook URL is itself the credential, and it travels in the export |
| `sync.*` | read production's [desired-state documents](desired-state.md), which the matching id addresses; every sync setting and serial goes, target or not |

The list is a list because the second thing to drop was the same field as the
first, by luck. Every field of an installation is classified in a test, so a
third cannot be added without somebody saying in writing which side of the line
it is on.

The rule for membership is **reach**, not sensitivity: parameters and domains
are sensitive too, and a sandbox needs them to render anything at all.

What is *not* covered is a target you add by hand afterwards. Pointing a
`--mode dev` installation at a production bucket makes it publish under the
production installation's own key, because an imported installation keeps its
id. There is no check for that, and there is deliberately no automatic one: the
manager cannot tell a sandbox you meant to point somewhere from one you did
not.
