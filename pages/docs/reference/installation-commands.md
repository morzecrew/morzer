---
title: installation
icon: lucide/hard-drive-download
summary: Listing the installations on a machine, exporting or importing one installation's identity and secret state, and removing one
---

# `morzer installation`

## installation list

```sh
morzer installation list [--status]
morzer ls [--status]
```

Lists the installations on this machine. The two spellings are one command:
`morzer ls` is what somebody types on a host they have just logged into, and
`installation list` is where the noun hierarchy puts it.

```text
PRODUCT  RELEASE    MODE  UNITS  ID                               PATH
demo     1.4.0                5  inst_01K2Z9QW8ERT6YH3VXNBM5CDFG  /etc/demo
sandbox  1.5.0-rc1  dev       0  inst_01K2ZA4M7XDJ3Q8VTNB2RW6HSE  /etc/sandbox
```

Read from the state files alone — no Docker call, no lock, no network — so it
answers on a machine whose daemon is down. It exits 0 on a machine with no
installations and says so.

`ID` is the installation's id, whole, which `restore` and `rollback --restore`
ask for with `--confirm`. A narrow terminal never drops it or cuts it short:
the path, then the units and the mode, go first, and a terminal too narrow
for the id beside the product and the release gets a row that runs long.

`--status` adds a `SERVICES` column by asking each installation's runtime what
is running. One query per row, each bounded at five seconds on its own, so an
unresponsive daemon costs that row and no other. The counts are read without
taking the deployment lock, so a row may be a moment stale; the output says so.

An installation whose state will not load is listed as `unreadable` with the
reason beneath the table, never dropped — and its row carries no field this
manager could not read, its id included. One whose state loads and whose
release pointer does not is `unreadable` too, and keeps its id. A directory in `/etc` this process cannot open is listed
as `not counted` and marked `"skipped": true` in `--json`: on a real host most of
those belong to somebody else, so it is neither a deployment nor a fault — but a
listing that omitted it silently would be reporting a smaller machine than the
one that is there. An `/etc` that cannot be read at all is an error.

`--json` emits an array, one object per installation, with the same rows either
way:

```json
{
  "product": "demo",
  "installation_id": "inst_01K2Z9QW8ERT6YH3VXNBM5CDFG",
  "path": "/etc/demo",
  "layout": "system",
  "schema_version": 5,
  "release": "1.4.0",
  "units": 5,
  "services": {"running": 3, "total": 3}
}
```

`layout` is `user` when the installations are those of the user running the
command, in their own tree, and `system` otherwise; the table then says so
beneath it (see [Running as your own user](../operating/running-as-your-own-user.md)).
`schema_version` is JSON-only; `installation_id`, `mode`, `release`, `problem`,
`services` and `services_problem` are present only when they apply. `units` is always present
and is `null` when the supervisor could not be read — `0` is a real answer,
produced by `init --install-units=false`.

Selecting *which* installation every other command means is described in
[Several installations](../operating/several-installations.md).

## shell

```sh
sudo morzer shell <product>
```

Starts `$SHELL`, or `/bin/sh` when it is unset, with `MORZER_PRODUCT=<product>`,
so every `morzer` command inside it acts on that installation without
`--product`. `sudo` drops an exported `MORZER_PRODUCT`; this sets it after
`sudo`, inside the process `sudo` started. `--product` and `--config` still
override it for one command. Leaving the shell ends the selection, and nothing
is written to disk.

- The name is checked against what `morzer ls` lists before the shell starts,
  so a typo is refused with exit `2` and the names this machine has.
- Inside a shell already pinned to an installation it is refused with exit `2`:
  exit that shell first.
- A directory `ls` cannot open as this user is not taken as an installation:
  naming one is refused with a hint to run the command with `sudo`.
- It says so on stderr when the shell starts and when it ends, and exits with
  the shell's own status, or `128` plus the signal when the shell was killed
  by one.
- `--json` is refused: the shell owns stdout until it exits.
- Under `sudo`, the shell is root's by default. `sudo`'s default `env_reset`
  sets `SHELL` and `HOME` from root's account, so `$SHELL` is root's login
  shell and it reads root's rc files, whatever your own shell is. A sudo policy
  that keeps either with `env_keep` changes that; `sudo env` shows what yours
  passes.
- The shell is started as `$SHELL` alone, with no arguments, in the
  environment `morzer` was given plus `MORZER_PRODUCT`. `morzer` never sets
  `PS1` or `PROMPT`; [Several installations](../operating/several-installations.md#a-shell-pinned-to-one-installation)
  shows how to put the pin in your prompt.
- `sudo --preserve-env=HOME,SHELL morzer shell <product>` starts the shell your
  `SHELL` names, normally your login shell, with your rc files, if your sudo
  policy allows it. Root then runs your rc files, which can put directories
  you can write ahead of the `PATH` sudo passed; reads your
  `~/.docker/config.json`; leaves files it writes in your home owned by root;
  and in zsh loses the completions `compaudit` will not trust. The same page
  explains each.

## Exporting and importing an identity

An **installation export** carries the identity of a deployment and its
encrypted secret state, so a machine that is gone can be rebuilt. It carries no
application data: [`backup`](commands.md#backup) owns that.

Every backup now carries one too, so `installation export` is an optimisation
and a fallback rather than a prerequisite. It stays the fastest path, and it is
the *only* path for a deployment that can never take a backup — a release with
no backup hook and no capturable volume is refused one.

The procedure that uses these commands is
[Recovering a lost machine](../operating/recovering-a-lost-machine.md). This page
is the surface.

### installation export

```sh
morzer installation export <path>
```

Writes the installation record, the encrypted secret state, the list of who can
decrypt it, and a note of which release was running.

It is read-only: no lock, no journal entry, safe to run at any time. That
matters more than it sounds — an export is worth nothing if taking one is
something an operator hesitates over.

| Contains | Does not contain |
| --- | --- |
| The installation id, product, profile, domains and policy | Any plaintext secret |
| The encrypted secret state, byte for byte | Any application data or database contents |
| Every recipient's public key, role and suite | The release bundle itself |
| The release name, version and content digest | The machine's own age private key |

The file is written `0600`. The ciphertext inside is useless without a key, but
the installation record names domains, policy and the layout of a production
deployment.

!!! danger "Store it where the machine cannot reach"

    An export kept only on the host it describes protects nothing. Neither does
    one kept next to the recovery key that opens it.

`--force` overwrites an existing file. `--dry-run` reports what would be written
without writing it.

#### What makes an export usable

The export is only ever as readable as the state already was. If the
installation was created with `--no-recovery-recipient`, the only recipient is
the machine's own key — and an export nobody but the dead machine can open is a
file that looks like an insurance policy and is not one.

`export` refuses to write one. Add a recovery recipient first:

```sh
morzer secret recipients generate-recovery-key ~/recovery.key
morzer secret recipients add <the printed public key> --kind recovery
```

### installation import

```sh
morzer installation import <path> --identity <recovery-key-file>
morzer installation import --from-backup [<id>] --identity <recovery-key-file>
morzer installation import --from-backup --target <url> \
    --credentials-file <file> --identity <recovery-key-file>
```

Rebuilds this machine from an installation export and the offline key that can
decrypt it. The export comes from a file, or out of a backup — every backup
carries one.

| Flag | Meaning |
| --- | --- |
| `--identity` | Private age identity that can decrypt the export. Required; there is no default, because the whole point is that this key was not on the machine that was lost. |
| `--from-backup` | Read the identity out of a backup rather than a file. With no id, the **newest** backup that carries one. |
| `--target` | Read the backup from a target rather than from this machine. Transfers the identity document and the manifest, not the archive. |
| `--credentials-file` | Credentials for `--target`, for when the secret store that held them is on the machine that died. |
| `--installation` | The installation whose backups to read on `--target`, when it holds several. Without it, a target holding several is refused, unless the backup id names one only one of them holds. See [several installations on one target](backup-targets.md#several-installations-on-one-target). |
| `--prefix-only` | Read `--target` only under the installation's prefix, for a credential limited to it. Pass `--installation` and `--product` too, so nothing above the prefix is listed. |
| `--proxy` | Reach `--target` through this proxy, never directly; repeat it for fallbacks, tried in order. A login comes from `proxy_username` and `proxy_password` in the `--credentials-file` document, since the secret store isn't readable yet. See [reaching a target through a proxy](backup-targets.md#reaching-a-target-through-a-proxy). |
| `--proxy-credentials` | The secret holding `user:password` for the `--proxy` at the same position, where a secret store exists. |
| `--proxy-credentials-file` | Or a file holding `user:password` for the `--proxy` at the same position, read as `--credentials-file` is, for a machine whose secret state is not readable: a `/proc/self/fd/N` path keeps it off the command line. Repeat once per `--proxy`, an empty file for none; not beside `--proxy-credentials`. |
| `--mode` | Rebuild as a sandbox with `dev`, which also **drops the export's backup targets**. Omitted keeps whatever the export was; a sandbox can never be imported as production. See [dev mode](../operating/unattended-updates.md#dev-mode-a-machine-that-is-a-sandbox-from-birth). |
| `--install-units` | Install the init system's units, systemd's, or launchd's jobs on a Mac, when it is available, as `init` does. A tree under `--root` gets none. Default `true`. |
| `--lower-floor` | `secrets` names a lowering of the secrets floor: an export from before a [migration to hybrid keys](secret-commands.md#secret-recipients-migrate) may replace the migrated installation here. See [lowering the secrets floor](#lowering-the-secrets-floor). |

With `--from-backup` the positional argument is a backup id rather than a path.

**No id means the newest, and that is the safer default rather than the lazier
one.** Identity and data are separate choices: a backup picked for the database
it holds is not necessarily the one whose secrets you want, and staleness in
identity only ever *loses* information. Naming an id is honoured — point-in-time
identity recovery is real — and warns when it is not the newest, naming the
newer backup.

A backup with no identity is refused, and the message says which of the two
reasons applies: it predates this manager version, or the installation that took
it had no recovery recipient to encrypt one to. The remedies differ, which is
why the messages do.

!!! info "On a rebuilt machine, pass `--product`"

    Every managed directory derives from the product name, and with
    `--from-backup` the manager has to find the backups *before* it can read the
    identity that names the product. `morzer --product demo installation import
    --from-backup …`. Importing from a file does not need it: the file is read
    first.

What it does, in order:

1. Creates the managed directory layout.
2. Mints **new** signing keys for this host, minisign and ML-DSA-65. The lost
   machine's keys are recorded as its predecessors, because their private
   halves did not travel.
3. Writes the installation record **with its original id** and the new signing
   keys.
4. Restores the encrypted secret state from the export.
5. Generates a **new** age identity for this host.
6. Re-encrypts the state for that new key plus every non-machine recipient, and
   verifies this machine can now read it.
7. Installs the init system's units, systemd's or launchd's jobs on a Mac, when
   it is available. A unit that already exists keeps whatever enablement it has.

The old machine's key is dropped. A decommissioned host must not retain the
ability to decrypt — if it is being replaced because it was compromised, keeping
its key would make the rebuild ceremonial.

!!! warning "The installation id is reused, on purpose"

    Backups are stamped with the installation id and `restore` checks against
    it, so a rebuilt machine with a fresh id could not restore its own backups —
    which is the point of having recovered at all.

    The consequence: **decommission the source machine.** Two live hosts sharing
    an installation id will confuse every backup either of them takes.

#### Refusals

- An existing installation is not replaced without `--force`. With it, an
  import that fails, or that a signal or `--timeout` stops, puts that
  installation back as it found it: its record, state, channel marks, secret
  state and boot steps' environment files. The one exception is a stop after
  an identity was moved aside, below.
- An export from a newer manager, whose installation record has a schema this
  manager does not read, is refused, exit `9`. A hybrid installation's export
  carries its `crypto` floor in that record, so no manager that predates the
  floor imports it.
- An identity that is not one of the export's recipients is refused **before**
  anything is created, naming the keys that would work. Discovering it after the
  directories and a new machine key exist is the worst moment for it.
- A secret provider that cannot be re-opened under another identity is refused
  by name. Recovery needs one that can; `sops-age` is it.
- The keys an export names, in its recipient list and in its secret state's
  header together, are judged before anything is created. A set mixing X25519
  and hybrid post-quantum keys is refused. A hybrid export imports onto a
  new hybrid machine key, after checking that the host's sops round-trips a
  hybrid key; where it does not, the import is refused, exit `9`. An X25519
  export onto a machine whose identity is hybrid, or a hybrid one onto an
  X25519 identity, is refused, since the import keeps the identity it finds;
  move it aside first, or name the lowering with `--lower-floor secrets`.
- An export whose secrets floor is below that of the installation it replaces
  is refused with `--force` alone: an export taken before a migration to hybrid
  keys, over the migrated installation.

#### Lowering the secrets floor

`--lower-floor secrets` names the lowering, and is the one way an import lowers
a floor. It is break-glass: the operation records `lower_floor` in the journal
and writes an attestation, whose steps say whether an identity moved.

Before a new machine key is made, a machine identity of another suite than the
export's is moved aside, to the identity's path with `.lowered-` and the UTC
time appended, `0400`. Nothing deletes it: backups and exports encrypted to it
before the import still open with it, and `doctor`'s `secrets.identity-aside`
warns until you remove it. `--dry-run` says when the import would lower the
floor, move an identity aside, or both. An identity of another suite can stand
at the same floor, as one `init --suite hybrid` made does, so the move can come
without the floor.

The `.previous` files a migration keeps until `--finish` stay too, and
`secrets.migration` warns while they are kept. `secret recipients migrate
--finish` no longer removes them, since the installation now records no
migration: remove them once no backup you keep needs them.

The move cannot be undone by the import. A failure after it leaves the
operation needing intervention, and every other operation waits. Run the same
import again with `--force`: it finds no identity to move, makes the key in the
export's suite and adopts the state. Then clear the flag with
`morzer status --clear-intervention=<id>`, naming the import that stopped, as
`doctor` does.

#### What it does not do

It restores identity, not software, and not data. After importing:

```sh
morzer update <bundle>                        # the export records which version
morzer restore --force --confirm <id>         # your offsite backup
morzer doctor
```

Release bundles are content-addressed and fetchable, so carrying one inside
every export would make exports enormous for no gain. The export records the
version and digest instead, which is what lets an operator confirm they got the
same bytes.

## Describing an installation as a file

### installation describe

```sh
morzer installation describe                      # to stdout
morzer installation describe --output morzer.yaml # to a file
```

Writes what an operator *chose*, as a document:

```yaml
# Written by `morzer installation describe`. Nothing reads it back:
# editing this file changes nothing.
api_version: selfhost/v1alpha1
kind: installation-document
id: 01J9Z5K3QH
product: acme
release:
  name: acme
  version: 4.2.1
  digest: sha256:…
  ref: oci://registry.example.com/acme/release
domains: [acme.example]
parameters:
  http_port: "8443"
secrets:
  - db_password
policy:
  require_signature: true
backup:
  targets:
    - url: s3://bucket/prefix
      credentials: s3_creds
sources:
  https:
    - host: downloads.vendor.example
      auth: bearer
      secret: vendor_download_token
```

The answer to "what is this machine" becomes a file rather than four commands.
It is reviewable, diffable, and safe to commit.

#### It holds no secret value, and cannot

Every credential in an installation is already a *reference*: a backup target
names the secret holding its credentials, a notification target names the secret
holding its URL, and a [source](release-commands.md#release-source) names the
secret holding the credential an HTTPS server is sent, a token or a login. The document carries those names. `secrets` is a list of names
too — what `secret set` would have to be run for, never what was set.

That is a property of the configuration rather than a filter applied on the way
out, which is why it can be stated flatly: there is nowhere in this document to
put a value.

#### Nothing reads it back

There is no `morzer apply -f`. Changing the file changes nothing, and the header
the document carries says so, because a file that looks like desired state and
is not is the defect [`config`](parameters.md) was built to fix.

Its uses are the ones that need no reader: documenting a machine, diffing two
that should match, and reviewing what changed after somebody ran `config set`.

#### What it leaves out, and why

| Not in the document | Why |
| --- | --- |
| `schema_version` | State bookkeeping. The document has its own `api_version`. |
| `created_at` | History, not a choice — a recreated installation has its own. |
| `signing` | Machine identity. The public half is derived from the key file, and a rebuilt machine is honestly a different signer. |
| `attestation_salt` | Minted, not chosen — and publishing it in a file meant for a git repository would make the digest it salts brute-forceable again. |
| `stopped` | An operation's record, not a choice: `morzer stop` writes it and `morzer start` clears it, and a document applied on another machine must not stop that one. |
| `crypto` | A floor this machine's own keys meet, raised by an operation on them such as [`secret recipients migrate`](secret-commands.md#secret-recipients-migrate). A document applied on another machine would name a floor that machine's keys do not meet. |
| `sync` | Trust set locally and root-only, and a record of the documents the machine applied. A committed file must not hand a machine to an authority. |
| `pending` | What an authority's document gave a release this machine staged, not an operator's choice: another machine never staged that release. |

Every field of an installation is either carried by the document or excluded
with a reason, and that accounting is checked against the struct in both
directions: a field added and left unclassified fails the build, and so does a
reason naming a field that no longer exists.

## Removing an installation

### installation remove

```sh
morzer installation remove --dry-run --force --confirm <installation-id>
morzer installation remove --force --confirm <installation-id>
morzer installation remove --force --purge --confirm <installation-id>
morzer installation remove --force --backup --purge --confirm <installation-id>
```

Takes one installation off this machine, and touches nothing whose path is not
derived from its product name, so another installation on the same host is
safe. It runs as an operation: under the deployment lock, journaled step by
step, and plannable with `--dry-run`.

| Flag | Meaning |
| --- | --- |
| `--force` | Required. Removal is destructive on every machine. |
| `--confirm` | The installation id, typed out. Required on a production installation, as it is for [`restore`](commands.md#restore). A dev installation needs `--force` alone, and a typed id that names another installation is refused on either. |
| `--purge` | Also remove the data and what unlocks it — see below. |
| `--backup` | Take the backup [`morzer backup`](commands.md#backup) takes first, verified and pushed to every configured target, under the removal's lock. If it fails, or a configured target does not receive it, nothing is removed; with no target it stays on this machine. With `--purge` it needs a backup target outside the installation's directories and a recipient other than the machine key, such as a recovery key, since `--purge` removes the local backups and the machine key. |

A plan is confirmed like the removal itself, because `--dry-run` refuses
whatever the operation would refuse. Pass it the same flags.

The containers are taken down through the current release's Compose files. When
those cannot do it, because the release cannot be read or its files no longer
interpolate, they are taken down by the project's name instead, and the removal
says so.

#### What goes and what stays

| What | Default | `--purge` |
| --- | --- | --- |
| systemd units, or launchd's jobs on a Mac | removed | removed |
| users and groups the `launchd` runtime created, once no other installation names them | removed | removed |
| containers and networks | removed | removed |
| named volumes, under Compose or Quadlet | **kept** | removed |
| images no release left on the machine names | removed | removed |
| `/opt/<product>`, the releases | removed | removed |
| `/run/<product>`, the rendered secrets | removed | removed |
| `/etc/<product>` configuration and signing key | removed | removed |
| `/etc/<product>` secret state and `age/`, the machine key | **kept** | removed |
| `/var/lib/<product>/data` and `backups` | **kept** | removed |
| `/var/lib/<product>/logs`, the services' logs and the start at boot's under launchd or scm | **kept** | removed |
| `/var/lib/<product>/attestations` | **kept** | only the removal's own |
| the journal | **kept**, renamed | only the removal's own record, renamed |
| its [fleet row](fleet.md#publishing), facts and [identity object](fleet.md#the-identity-object) on the targets it published them to | removed, best effort | removed, best effort |

The fleet row and facts go once the removal succeeds, from each target it
publishes to. A target whose credential cannot delete keeps them, and the
removal warns about it. A row that `fleet publish --target` put on another
target stays there, since the machine keeps no record of where a one-off
publish went.

The secret state and the machine key stay with the data because they are what
unlocks it. Backups are encrypted to the machine key, and on an installation
created with `--no-recovery-recipient` nothing else can read them. A kept
database volume was created with the credentials the secret state holds.

`init` reuses a machine key and secret state it finds, so installing the same
product again on this machine runs against the kept volumes with the
credentials they were created with. When you are moving the product off this
machine for good, pass `--purge`.

**Nothing on a backup target is removed,** `--purge` included. Remote backups
and attestations are the record that outlives the machine, and the removal adds
its own statement to them.

The command ends by saying what it kept and where; `--json` carries the same
list as `data.kept`. `data.volumes_kept` says it kept the named volumes, which
no path can say. Under launchd or scm, which have none, it is `false`, and the
list names the logs instead.

A tree under the hidden `--root` flag has no units or jobs of its own. Those an
earlier version wrote for one, in the machine's directory under the names the
machine's installation of the product uses, are left in place, and the removal
names them, though not in `--json`. Remove them by hand, or, where the machine
holds an installation of the product, run `morzer init --repair
--install-units` for it, which writes its own back.

#### The record it leaves

Like other operations, the removal journals its steps and files a signed
[attestation](attestations.md), which it pushes to the configured targets. The
signing key is the last thing removed, after the statement is written. A
statement that cannot be signed is filed unsigned with a warning, as any
operation's is, and the key is removed all the same.

The journal is then renamed to
`/var/lib/<product>/manager/operations-removed-<operation-id>.jsonl` and
compressed to `operations-removed-<operation-id>.jsonl.zst`, which `zstd -dc`
reads back line for line. A journal that cannot be compressed stays plain, with
a warning. Its archive, each `operations-<YYYY-MM>.jsonl.zst`, is renamed to
`operations-removed-<operation-id>-<YYYY-MM>.jsonl.zst` beside it. A later
`init` starts with an empty journal and inherits no unfinished operation from an
installation that no longer exists, and a later removal keeps these. With
`--purge`, the removed journal holds only the removal's record, the archive is
gone, and `attestations/` holds only its statement.

#### When it fails, or there is no installation record

Every step can be repeated safely. A removal that fails part way is finished by
fixing the cause and running it again, or with `--resume`. The installation
record is the last thing it forgets, so the second run asks for the same
confirmation.

A failed first install leaves directories and a machine key, and no record to
read an id or a mode from. `--product` names it, and `--force` alone is enough:

```sh
morzer --product demo installation remove --force --purge
```

With no record there is no installation to attest to and no target configured,
so that removal is journaled and files no statement.

A product with nothing of it on the machine is refused, so a typo in
`--product` removes nothing.

!!! tip "Take a backup first"

    `--backup` takes one as the removal's first step, under the same lock, so
    no timer runs between the backup and the removal, and a backup that fails
    stops the removal. With `--purge` the copy on your targets is the one that
    survives, and `installation import --from-backup` with your recovery key
    brings it back on any machine. The removal's journal names the backup.

## Rotating the signing key

### installation rotate-signing-key

```sh
morzer installation rotate-signing-key
```

Replaces the key this machine signs its own statements with: the
[attestations](attestations.md) it files and the [fleet](fleet.md) row it
publishes. Its ML-DSA-65 key, which `init` mints beside it, rotates with it. It mints a new key of each, records the current ones as the
newest entries of `signing.previous_keys` with `reason: rotation` and the time
they were retired, minisign's first, and moves the new keys into place. The old
private keys are gone afterwards; their public halves stay in installation
state.

A machine made by `init` before 0.26 has a minisign key and no ML-DSA key, and
this command is how it gets one: it retires the minisign key and mints both.
`morzer doctor` names it under `secrets.signing-identity-pq`. `init --repair`
mints no ML-DSA key, so that the only change to a machine's keys outside `init`
is a rotation, which records what it retired.

Everything the old key signed still verifies, as **signed by a predecessor** and
never as the current key: provenance, not validity, the same outcome a rebuilt
machine's predecessor gets. The rotation files its own statement, signed by the
new key, naming the old one through `previous_keys`. It is not countersigned by
the old key, because a key retired for a suspected compromise vouching for its
successor proves nothing.

!!! warning "Rotation protects the future and repairs nothing"

    After a suspected compromise, everything the old key signed stays suspect,
    including what looks old: whoever holds it can back-date a statement as
    easily as write a current one. `retired_at` is history for you, not a check
    any verifier makes. Re-sign what you still vouch for; treat the rest as
    unverified. See the [security policy](https://github.com/morzecrew/morzer/blob/main/SECURITY.md#rotation-protects-the-future-and-repairs-nothing).

It runs as the operation `rotate-signing-key`: under the deployment lock,
journaled with the public key it retires, attested, and planned by `--dry-run`
without minting anything. It asks for no confirmation beyond its name, as
`secret rotate` does.

The order is chosen so a crash cannot lose the old public key. The new keys
are staged beside the current ones, the old public keys are recorded as
retired, and only then are the new keys moved into place, minisign's first. A
rotation that fails before the minisign key moves puts state back and removes
the staged keys, except one that fails staging them, which has changed nothing
in state, and a resumed one: both stop for `--resume`. One that fails after it, moving the ML-DSA key, stops with both
new keys recorded, since the old minisign key is gone by then. One that was
interrupted or stopped there is finished by `morzer installation
rotate-signing-key --resume`, which retires the keys the interrupted run named
and mints no second ones, and which stops again if a key it recorded is not
the one in place after the move, as when its staged file is gone. Until it
has, `init --repair` keeps the keys the rotation recorded rather than the ones
on disk, and mints none in place of a lost one.

A rotation that cannot finish, because a key it staged is gone, is ended by
`morzer installation rotate-signing-key --abandon`. It keeps each new key that
moved into place, which may have signed, with its predecessor retired. For a
key that never moved, the predecessor is current again and leaves
`previous_keys`, and the new key, which never signed anything, is dropped. The
staged keys are removed. A lost key is not recovered: if a key on disk is not
the one installation state names afterwards, the summary says to run
`morzer init --repair`. The abandonment is a `rotate-signing-key` operation of
its own, journaled with `abandons` and attested, and the stopped rotation's
record gains `abandoned_by`; after it, `--resume` has nothing to finish and a
new rotation can run. One that fails is finished by `--abandon` again. A rotation the operation
journal cannot record changes no key. A rotation an older manager
stopped is finished as that manager planned it, minisign's key alone, and the
next rotation gives the machine its ML-DSA key.

It refuses a machine with no signing key, which has nothing to rotate, and one
whose key file, of either suite, is not the key installation state records,
because it is not clear which key to retire; `morzer init --repair` records the
key on disk, and keeps the one it replaces under `signing.previous_keys` with
`reason: repair`, as it does a minisign key it mints in place of a lost one. A recorded ML-DSA key whose file is gone is retired as it stands. A key
file state records no key for at all, as on a machine migrated to schema 6 that
minted one before anything recorded it, is not a disagreement: that key is
retired like a recorded one, so what it signed stays attributable. A rotation
also refuses to start while another operation is unfinished; a rotation that
was interrupted is finished with `--resume`, never run over.

A [fleet roster](fleet.md#the-roster) binds each installation to a public key,
so after a rotation `fleet ls --expect` reports this machine's row as
`signed-by-another-key` until its entry names the new key.
`morzer fleet publish --dry-run --json` prints it.

## Related

- [`secret recipients`](secret-commands.md#secret-recipients) — who can decrypt
- [`backup` and `restore`](commands.md#backup) — the data half of a recovery
- [Recovering a lost machine](../operating/recovering-a-lost-machine.md) — the
  whole procedure, in order
