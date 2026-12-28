---
title: Objects on a target
icon: lucide/folder-tree
summary: Each kind of object a backup target holds, which role writes, lists, reads and deletes it, the prefix each command lists, and an example S3 policy per role
---

# Objects on a target

A backup target holds more than backups. This page is every kind of object on
one, which role touches each, and what a credential limited to one role must
grant; for the URL grammar and the credential document, see
[backup target URLs](backup-targets.md).

## The layout

```text
<target root>/
  backups/<product>/<installation-id>/<backup-id>/backup.json
  backups/<product>/<installation-id>/<backup-id>/<component files>
  <backup-id>/backup.json                     a manager older than 0.20.0 wrote it
  <backup-id>/<component files>
  state/<product>/<installation-id>/<serial>.age
  state/<product>/<installation-id>/<serial>.age.minisig
  fleet/<product>/<installation-id>/status.json
  fleet/<product>/<installation-id>/status.json.minisig
  fleet/<product>/<installation-id>/status.json.sigs
  fleet/<product>/<installation-id>/facts.age
  fleet/<product>/<installation-id>/facts.age.minisig
  fleet/<product>/<installation-id>/facts.age.sigs
  fleet/<product>/<installation-id>/identity.json the row's keys, from schema 10 on
  attestations/<product>/<installation-id>/<operation-id>.json
  attestations/<product>/<installation-id>/<operation-id>.json.minisig
  attestations/<product>/<installation-id>/<operation-id>.json.sigs
  attestations/<operation-id>.json            a manager of 0.22.0 or older pushed it
  attestations/<operation-id>.json.minisig
```

The target root is the URL's path: a directory on `file://` and `ssh://`, and
the prefix after the bucket on `s3://`, which is none for `s3://bucket`. Every
key on this page is relative to it, and the keys are the same on all three
schemes.

| Kind | Keys | What it is |
| --- | --- | --- |
| Backups | `backups/<product>/<installation-id>/<backup-id>/` | `backup.json` in plaintext, and the component files it names, [each encrypted](../operating/backups.md#everything-in-a-backup-is-encrypted-except-its-manifest), and all but the export compressed first. `backup.json` is written last and deleted first. |
| Older backups | `<backup-id>/`, at the root | The same, where a manager older than 0.20.0 wrote it. Still read and pruned, and never moved; see [several installations on one target](backup-targets.md#several-installations-on-one-target). |
| Desired state | `state/<product>/<installation-id>/` | One [document](desired-state.md#on-the-target) per serial, and its signature. |
| Fleet row and facts | `fleet/<product>/<installation-id>/` | The installation's [row](fleet.md#publishing), and its [facts](desired-state.md#facts) when it has some, each with its signature. |
| Attestations | `attestations/<product>/<installation-id>/` | One [statement](attestations.md#getting-them-off-the-machine) per operation, and its signature. |
| Older attestations | `attestations/<operation-id>.json`, directly below `attestations/` | The same, where a manager of 0.22.0 or older pushed it, whichever installation it was. Still read on a target not marked prefix-only, and never moved. |

Backups, fleet rows and attestations go to each of the installation's backup
targets. Desired state is on the target `sync.target` names, read with the
credential `sync.credentials` names. `state publish` reads the installation's
row and writes its documents on the one target it is given, so `sync.target`
names a target the machine publishes its row to as well.

A target reached [through a proxy](backup-targets.md#reaching-a-target-through-a-proxy)
holds the same objects under the same keys: the proxy changes the route, and
what the store sees of the machine, never what is stored.

## Who does what

Two roles. **The machine** is an installation: `morzer` on the host, its
timers, and a machine being rebuilt from its backups. **The authority** is
whoever publishes desired state and reads the fleet, with the `state` commands
and `fleet ls`. It needs no installation of its own.

| Object | The machine | The authority |
| --- | --- | --- |
| Its backups | writes, lists, reads, deletes | never touches them |
| Older backups at the root | lists the root and reads every `backup.json` there, then fetches and deletes only the backups whose manifest names its installation id and product; never writes. On a [prefix-only](#what-prefix-only-changes) target, none of that | never touches them |
| Desired state | lists and reads its own prefix | writes, lists, reads, deletes |
| Fleet row | writes its own, after reading it back to check the order, best effort; deletes its own when the installation is removed, best effort | lists `fleet/`, reads every row; reads and deletes one gone installation's, with `fleet forget` |
| Facts | writes its own; deletes its own when the installation is removed, best effort | reads one installation's, with `state facts`; deletes one gone installation's, with `fleet forget` |
| Attestations | writes its own under `attestations/<product>/<installation-id>/`; lists that prefix, or `attestations/` on a target not marked [prefix-only](#what-prefix-only-changes); deletes its own past `retention.attestations_remote`, and its facts runs' past `retention.operations` under that prefix by name, without listing | never touches them |
| Older attestations | in its listing of `attestations/`, reads only the names of statements it still holds or its journal or the journal's archive names; deletes those past `retention.attestations_remote`; never writes one. On a prefix-only target, none of that | never touches them |

Only `installation remove` deletes a fleet row or facts from a target, the
installation's own, and `fleet forget` one gone installation's; only the prunes `retention.attestations_remote` and
`retention.operations` ask for delete an attestation. None reads an
attestation back from one either: `attest verify` reads this
machine's directory, as [what this does not do yet](attestations.md#what-this-does-not-do-yet)
says.

## What each command lists

Below, `<own>` is `backups/<product>/<installation-id>/`, and *the root* is the
target's root, where older backups are. A prefix-only target is never listed
at the root, by any command. On a machine with an installation, a root whose
last listing found none of its backups there is not listed again for a week.

### On a machine with an installation

Every backup reader keeps only this installation's backups: those under
`<own>`, and those at the root whose manifest names its installation id and
product.

| Command | Lists | Reads | Writes | Deletes |
| --- | --- | --- | --- | --- |
| `morzer backup` and its timer, `backup push`, an update's pre-update backup | nothing | nothing | the components under `<own>/<backup-id>/`, then `backup.json` | the partial copy of a push that failed, best effort |
| Retention on the targets, after `morzer backup` and after an update that took a backup | `<own>`, the root, and the directory of each backup it removes | each `backup.json` | nothing | each pruned backup in both layouts, `backup.json` first |
| `backup list --remote` | `<own>`, the root | each `backup.json` | nothing | nothing |
| `backup fetch` | `<own>`, the root | each `backup.json`, then the chosen backup, from `<own>` when it is in both | nothing | nothing |
| `backup verify --remote` | `<own>`, the root | each `backup.json`, then every component of each backup it checks | nothing | nothing |
| `backup target add` | `<own>`, and the root unless `--prefix-only` | each `backup.json` | nothing | nothing |
| `backup target list`; `doctor`'s `backup.target-reachable` and `backup.target-freshness` | `<own>`, the root | each `backup.json` | nothing | nothing |
| The statement each operation files | nothing | nothing | `attestations/<product>/<installation-id>/<operation-id>.json`, then its `.sigs` when the machine holds an ML-DSA key, then its `.minisig` | nothing |
| `attest push`; `doctor`'s `backup.attestations-pushed` and `backup.attestations-retained`; the prunes `retention.attestations` and `retention.attestations_remote` ask for, when one could be due | `attestations/`, or `attestations/<product>/<installation-id>` on a prefix-only target, and for the prune on a target where its reading that day found none of this installation's statements directly below `attestations/` | nothing | `attest push`: the statements the target lacks and should hold, under the installation's prefix | the prune `retention.attestations_remote` asks for: this installation's statements past it, in both layouts, each signature first |
| `fleet publish` and its timer, and a sync cycle whose outcome is news | nothing | its own `status.json`, unless `--force` or its [heartbeat](fleet.md#a-heartbeat) leaves the row unchanged | nothing at all when its heartbeat leaves the row unchanged; otherwise `facts.age` and its `.minisig` when it has facts the row there does not already name, on the first publish of the hour, with `--force`, or when it could not read the row there, then `identity.json` for a schema 10 row on the same terms, both in every commit to a git repository, then `status.json` and its `.minisig`, each with its `.sigs` between them for an authority that states schema 9 | nothing |
| `installation remove`, once it succeeds | nothing | nothing | nothing | its own `status.json`, and once it is gone its `.sigs` and `.minisig`, `facts.age` with its, and `identity.json`, best effort |
| `sync now` and its timer | `state/<product>/<installation-id>/`, on `sync.target` | the newest complete pair, signature first | nothing | nothing |

### On a machine with no installation

There is no configured target, so every read names one with `--target`. The
readers find the installations the target holds before they read their
backups:

| Given | Lists |
| --- | --- |
| no `--installation` | `backups/`, or `backups/<product>/` with `--product`; each installation's prefix found there; the root |
| `--installation <id>` alone | `backups/`, keeping that installation's prefix; the prefix; the root |
| `--installation <id>` and `--product <name>` | the prefix outright; the root |
| `--prefix-only`, with any of the above | the same, without the root |

With `--installation`, `--product` and `--prefix-only` together, nothing above
`backups/<product>/<installation-id>/` is listed. `--product` is the global
flag, or `MORZER_PRODUCT`.

`backup list --remote` and `backup verify --remote` cover every installation
they find. `backup fetch` and `installation import --from-backup` take the only
one. With several, they refuse and name each, unless `--installation`, or a
backup id that only one installation holds, says which. `installation import
--from-backup` reads this way on any machine, `--force` included, and of the
backup it chooses it reads only `backup.json` and the `export` component.

### The authority's commands

| Command | Lists | Reads | Writes | Deletes |
| --- | --- | --- | --- | --- |
| `fleet ls` | `fleet/` | every `status.json`, its `.minisig` when the roster names the installation's key, its `.sigs` when that key verified it, and the `identity.json` a row names from schema 10 on | nothing | nothing |
| `state ls` | `fleet/`, and `state/<product>/<installation-id>/` for each row | every `status.json`, its `.minisig` when the roster names the installation's key, its `.sigs` when that key verified it, and the `identity.json` a row names from schema 10 on | nothing | nothing |
| `state publish` | `fleet/<product>/<installation-id>/`, `state/<product>/<installation-id>/` | the row, its `.minisig`, its `.sigs` and the `identity.json` a row names from schema 10 on; each complete pair, to find the newest its key signed | `<serial>.age`, then `<serial>.age.minisig` | the pairs [its prune](desired-state.md#state-publish) removes, signature first |
| `state facts` | `fleet/<product>/<installation-id>/` | the row, its `.minisig`, its `.sigs` and the `identity.json` a row names from schema 10 on, then `facts.age.minisig`, `facts.age` and `facts.age.sigs`, up to three times while they disagree | nothing | nothing |
| `fleet forget` | nothing | `status.json`, to tell whether its machine still publishes | nothing | `status.json`, then its `.sigs` and `.minisig`, `facts.age` with its `.sigs` and `.minisig`, and `identity.json` |

## What prefix-only changes

A target added with `backup target add --prefix-only` is recorded with
`prefix_only: true`, and no reader on the machine lists its root or
`attestations/`. On a
machine with no installation, `--prefix-only` beside `--target` does the same
for one command. See
[a credential limited to one installation](backup-targets.md#a-credential-limited-to-one-installation)
for when to set it.

A root listing asks for every key under the root, recursively: every
installation's backups, rows and documents included. It keeps the manifests
one level down. A prefix-only target never pays for it.

It changes where backups and attestations are read, and nothing else. For
attestations, the machine lists `attestations/<product>/<installation-id>`
there and never `attestations/`, so the statements a manager of 0.22.0 or
older pushed flat to that target are not read. Those the machine still holds
count as not pushed until `morzer attest push` copies them under its prefix,
once. The flat copies stay, and no manager removes them; one whose statement
the machine no longer holds is the only copy of that record.

A credential limited to `<own>` backs up, lists, fetches, verifies and prunes.
On that target, `fleet publish` reports the target as failed, each operation
warns that its statement did not reach it, and `doctor` warns that it cannot
tell whether attestations have.

## Example S3 policies

Both are for one target, `s3://acme-fleet`, at the bucket's root, given to
every machine and to the authority. The installation is
`inst_01M72B61SSWFT54B6KTJC26YD0` of `demo`. For a URL with a path, such as
`s3://acme-fleet/prod`, put `prod/` before every key and pattern.

The manager asks for a listing without a trailing slash: `s3:prefix` is
`backups/demo/inst_01M72B61SSWFT54B6KTJC26YD0`, not the same with a `/` after
it. Each pattern below names the prefix itself for that reason.

The `List` and `Backups` statements of the machine's policy are measured: a
user holding exactly those on RustFS pushes, lists, verifies, fetches and
removes its backups, and cannot list the root. So are `List` and
`Attestations`: a machine holding exactly those pushes each statement under its
prefix, `attest push` and `doctor` read them there, and it can neither list
`attestations/` nor write a statement outside its prefix. With the same two,
the prune `retention.attestations_remote` asks for removes the statements past
the bound under its prefix, unrefused, and leaves a neighbour's prefix alone.
Neither whole policy has been measured as written against AWS. Read them as the grants each command's
requests need, and try one against your store before you rely on it.

### The machine

```json
{
  "Version": "2012-10-17",
  "Statement": [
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
      "Sid": "Backups",
      "Effect": "Allow",
      "Action": ["s3:PutObject", "s3:GetObject", "s3:DeleteObject"],
      "Resource": "arn:aws:s3:::acme-fleet/backups/demo/inst_01M72B61SSWFT54B6KTJC26YD0/*"
    },
    {
      "Sid": "DesiredState",
      "Effect": "Allow",
      "Action": "s3:GetObject",
      "Resource": "arn:aws:s3:::acme-fleet/state/demo/inst_01M72B61SSWFT54B6KTJC26YD0/*"
    },
    {
      "Sid": "Fleet",
      "Effect": "Allow",
      "Action": ["s3:PutObject", "s3:GetObject"],
      "Resource": "arn:aws:s3:::acme-fleet/fleet/demo/inst_01M72B61SSWFT54B6KTJC26YD0/*"
    },
    {
      "Sid": "Attestations",
      "Effect": "Allow",
      "Action": ["s3:PutObject", "s3:DeleteObject"],
      "Resource": "arn:aws:s3:::acme-fleet/attestations/demo/inst_01M72B61SSWFT54B6KTJC26YD0/*"
    }
  ]
}
```

It lists nothing at the root or at `attestations/`, so add the target
prefix-only:

```sh
morzer backup target add s3://acme-fleet --credentials backup_s3 --prefix-only
morzer config set sync.target=s3://acme-fleet
morzer config set sync.credentials=backup_s3
```

- **`List`** is every listing the machine makes: its backups prefix, the
  directory of each backup retention removes, its desired-state prefix, and
  its attestations prefix.
- **`Backups`**: `s3:DeleteObject` is retention, and the clean-up of a push
  that failed. To withhold it, run `morzer backup --no-prune-remote` and let a
  lifecycle rule do retention, as
  [hardening a bucket](backup-targets.md#hardening-a-bucket) says. An update
  that took a pre-update backup still applies retention on the targets, and
  has no flag to skip it: that step fails, is reported, and the update carries
  on. A push that fails then leaves its partial copy, which has no
  `backup.json`, so no reader offers it.
- **`DesiredState`**, with the `state/` entry of `List`, is all
  `sync.credentials` needs. The secret it names can hold a credential with
  only those two.
- **`Fleet`**: `s3:GetObject` is the check that a newer row is not already
  there. Without it, the row is published anyway, and the report says the
  check did not happen.
- **`Attestations`** is the statement each operation files, and `attest
  push`. Without the attestations prefix in `List`, the statements still go,
  `attest push` and `doctor` cannot tell what the target holds, `doctor` names
  the line to add, and `retention.attestations` keeps every statement.
  `s3:DeleteObject` is the prune `retention.attestations_remote` asks for,
  and nothing else. Without it, leave that setting unset, or each operation
  with a statement to remove from the target warns that it refused.

Before each backup operation, a push, a listing, a fetch, a verify or a
removal, the `s3://` adapter checks that the bucket exists by listing one key
under the target's own prefix, so the `List` statement covers the check too.
Desired state, fleet rows and attestations skip it.

On a rebuilt machine, the same credential reads its backups when
`--installation`, `--product` and `--prefix-only` are given together:

```sh
morzer --product demo installation import --from-backup \
    --target s3://acme-fleet --credentials-file ./bucket.yaml \
    --installation inst_01M72B61SSWFT54B6KTJC26YD0 --prefix-only \
    --identity ~/recovery.key
```

Without `--installation` and `--product`, it lists `backups/`, which the
policy refuses, and the error names both flags.

### The authority

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "List",
      "Effect": "Allow",
      "Action": "s3:ListBucket",
      "Resource": "arn:aws:s3:::acme-fleet",
      "Condition": {
        "StringLike": {
          "s3:prefix": ["fleet", "fleet/*", "state/*"]
        }
      }
    },
    {
      "Sid": "Read",
      "Effect": "Allow",
      "Action": "s3:GetObject",
      "Resource": [
        "arn:aws:s3:::acme-fleet/fleet/*",
        "arn:aws:s3:::acme-fleet/state/*"
      ]
    },
    {
      "Sid": "DesiredState",
      "Effect": "Allow",
      "Action": ["s3:PutObject", "s3:DeleteObject"],
      "Resource": "arn:aws:s3:::acme-fleet/state/*"
    }
  ]
}
```

It reaches no backup and no attestation. Only `state publish` writes and
deletes, so `fleet ls`, `state ls` and `state facts` need `List` and `Read`
alone. `fleet forget` reads a row and deletes under `fleet/`, which this
policy does not grant: run it with a credential that may, such as one with
`s3:GetObject` and `s3:DeleteObject` on `arn:aws:s3:::acme-fleet/fleet/*`. None of the authority's commands makes the bucket check.
