---
title: Backup target URLs
icon: lucide/hard-drive-upload
summary: The URL grammar for backup targets, the credential document each transport takes, and what is refused
---

# Backup target URLs

A target is somewhere backups are kept that is not this machine. See
[backups](../operating/backups.md) for what pushing one means; this page is the
grammar and the options.

## The URL

| Scheme | Form | Credential |
| --- | --- | --- |
| `file` | `file:///absolute/path` | none |
| `ssh` | `ssh://user@host[:port]/absolute/path` | required |
| `s3` | `s3://bucket[/prefix]` | usually |

Three slashes in `file://`, because two would name a host. `file://nas/backups`
is refused rather than quietly interpreted: it is legal URL syntax that means
something under SMB, and accepting it here would write somewhere other than the
path you read in your own configuration.

On Windows the path starts with its drive: `file:///D:/backups`.

A URL that carries a password is refused. It is stored in `installation.yaml`,
printed by `morzer doctor`, and quoted in error messages — so a password in one
is a password in your support tickets. Credentials go in a secret.

`https://` is refused with a specific message: it is a release *source* scheme.
There is no standard way to push over HTTPS; use `s3://` for an object store.

`git+https://` and `git+ssh://` are refused too: a git repository carries sync
documents and fleet rows, never backups, which would stay in its history
forever. Name it as [`sync.target`](desired-state.md#in-a-git-repository).

## The credential document

One secret per target, holding a small YAML document. One document rather than
one secret per field, because a target needs several values at once and three
secrets that must be rotated together is three chances to rotate two of them.

```sh
morzer secret set backup_s3
morzer backup target add s3://acme-backups/demo --credentials backup_s3
```

| Field | Used by | Meaning |
| --- | --- | --- |
| `access_key_id` | `s3` | object store access key |
| `secret_access_key` | `s3` | its secret half |
| `session_token` | `s3` | for temporary credentials |
| `region` | `s3` | defaults to `us-east-1` |
| `endpoint` | `s3` | host, or a full `https://` URL; defaults to AWS |
| `private_key` | `ssh`, `git+ssh` | an OpenSSH private key, in PEM form |
| `passphrase` | `ssh`, `git+ssh` | when `private_key` is encrypted |
| `known_hosts` | `ssh`, `git+ssh` | the pinned host key, required |
| `token` | `git+https` | a token the git host issues, sent as HTTP basic authentication |
| `username` | `git+https` | the name sent with `token`; defaults to `git`, which hosts that issue tokens accept |

Supplying an access key with no secret — or the reverse — is refused. Supplying
neither is fine: that is an instance role.

## What is always verified

**TLS**, for `s3://`. No flag disables it. A bare host in `endpoint` means TLS;
`http://` is the only way to ask for plaintext and you have to write it out.

**The host key**, for `ssh://`. `known_hosts` is not optional and no flag skips
checking it. An impostor cannot read your backups — they are encrypted to your
own recipients — but it can accept every push and answer every listing, and you
would believe you had off-site backups you do not have.

The algorithms offered during the handshake are derived from what you pinned. A
host with both an ed25519 and an RSA key offers whichever it prefers, so a pin
covering only one of them would otherwise produce a mismatch against a server
doing nothing wrong — a refusal indistinguishable from a real attack.

An `ssh-rsa` pin is accepted with `rsa-sha2-256` and `rsa-sha2-512` signatures,
because SHA-1 is refused by every current OpenSSH.

## Object stores that are not AWS

`s3://` speaks to anything that speaks the S3 API. Point `endpoint` at it:

| Store | `endpoint` |
| --- | --- |
| MinIO | `minio.internal:9000`, or `http://` for a plaintext one |
| Cloudflare R2 | `<account>.r2.cloudflarestorage.com` |
| Backblaze B2 | `s3.<region>.backblazeb2.com` |
| Google Cloud Storage | `storage.googleapis.com` (interoperability mode) |

There is no native GCS adapter. Interoperability mode covers it, and a second
large SDK for a second API waits until somebody needs a feature that mode lacks.

## The bucket must already exist

The manager does not create buckets. A typo would silently make a new one and
your backups would go somewhere nobody is watching, which is worse than the
error you get instead.

## Layout on a target

Each installation's backups are under a prefix of their own, as
`backups/<product>/<installation-id>/<backup-id>/`: a `backup.json` in
plaintext, and the component files it names, encrypted to your recipients and,
all but the export, compressed first (`database.sql.zst.age`). A manager older
than 0.20.0 wrote each backup at the target's root instead, as
`<path or prefix>/<id>/`. This release still reads, verifies and prunes those,
and never moves them. Everything else a target holds, and which role reads and
writes each kind, is in [objects on a target](objects-on-a-target.md).

The same layout on all three, and the same two rules everywhere:

- **The manifest is written last.** A push interrupted halfway leaves a
  directory nothing lists and nobody can restore from.
- **The manifest is deleted first.** A removal interrupted halfway leaves the
  same, rather than a backup that looks whole and is missing a component.

Only what the manifest names is uploaded. A backup directory can hold other
files — an interrupted restore leaves decrypted components in a staging
directory beside the encrypted ones — and copying those would put a plaintext
database dump on a second machine.

## Several installations on one target

A target can hold the backups of several installations, for example when every
machine in a fleet is given the same URL. Each installation writes under its
own prefix, so two that back up in the same second keep both backups.

On a machine with an installation, every command reads only that
installation's backups: `backup list --remote`, `backup fetch`,
`backup verify --remote`, `backup target list`, `doctor`'s target checks and
retention. It reads its prefix, and the backups at the target's root whose
manifest names its installation id and product. A backup in both places is
one backup: it is listed once, read from the prefix, and retention removes
both copies. A backup whose manifest names no installation is never read or
removed. `--installation` on such a machine can only name its own
installation.

On a machine with no installation, the same commands find the installations
a target holds under `backups/`:

- `backup list --remote` and `backup verify --remote` cover every
  installation, and the listing names each backup's installation.
- `backup fetch` and `installation import --from-backup` use the only
  installation, when the target holds one. With several, they refuse and name
  each one with its newest backup. Pass `--installation <id>`, or a backup id
  that only one installation holds.
- With `--installation <id>` and `--product <name>` together, nothing under
  `backups/` is listed to find that installation's prefix.

`installation import --from-backup` always reads this way, `--force` included,
because it replaces the installation on the machine.

Every read also lists the target's root, for the backups older managers wrote
there. On a machine with an installation, once a listing finds none of its
backups at the root, reads skip the root for a week and then list it again,
`doctor`'s daily check among them. A credential limited to one installation's
prefix cannot list the root: see
[a credential limited to one installation](#a-credential-limited-to-one-installation).

An installation re-created with `init` gets a new installation id, and so a
new prefix. It no longer sees the backups its predecessor left, and its
retention does not count them. Read them with
`installation import --from-backup --installation <old-id>`, or remove them by
hand or with a lifecycle rule.

## A credential limited to one installation

Add the target with `--prefix-only` when its credential can reach only the
installation's own prefix:

```sh
morzer backup target add s3://backups.example/fleet \
    --credentials fleet-key --prefix-only
```

A prefix-only target is never read at its root. The backups an older manager
left there are then no longer listed, fetched, verified or pruned, so mark a
target once the installation's old-layout backups have aged out, or keep a
credential that can list the root until then. `backup target list` and
`doctor` mark it `(prefix only)`.

`backup target add` reads the target the way it will be read. Without
`--prefix-only`, a credential limited to the prefix is refused, and the hint
names the flag. To change the setting of a target you already have, remove it
and add it again: removing a target deletes nothing on it.

On a rebuilt machine, pass `--prefix-only` with `--target`, and name the
installation with `--installation <id>` and `--product <name>`. Nothing above
its prefix is then listed.

The machine also writes fleet rows and attestations to the target, outside
that prefix. A prefix-only target is read only under the installation's
prefixes, for attestations as for backups: the machine lists
`attestations/<product>/<installation-id>` there, never `attestations/`. What
its credential must grant, with an example policy, is in
[objects on a target](objects-on-a-target.md#the-machine).

## Reaching a target through a proxy

Every request to a target normally goes straight to the store, which then
sees each machine's address, and which machines share a bucket. An `s3://`
target can name proxies instead. Every request then goes through one of them,
and the store sees only the proxy's address:

```sh
morzer backup target add s3://backups.example/fleet/relay1 --credentials fleet-key \
    --proxy socks5h://127.0.0.1:1080 --proxy socks5h://127.0.0.1:1081
morzer config set sync.proxy=socks5h://127.0.0.1:1080,socks5h://127.0.0.1:1081
```

- **Schemes.** `socks5h://`, `socks5://`, `http://` (CONNECT) and `https://`
  (CONNECT over TLS to the proxy). With SOCKS, the store's name is resolved by
  the proxy, so it is never looked up on the machine; `socks5h` says so. A
  proxy URL carrying a login is refused, because the URL is stored in plain
  text: name a secret holding `user:password` with `--proxy-credentials`, once
  per `--proxy`, in the same order.
- **A login the network can't read.** SOCKS and `http://` send the proxy's
  login, and the name of the store, readable to anyone on the path. With
  `https://proxy.example.org:443`, morzer opens TLS to the proxy first and
  sends both inside it. The proxy's certificate must be valid for its name
  against the system's roots, as the store's is; there is no switch to skip
  that. A proxy whose TLS fails counts as one that refused, and the next is
  tried. Write `https://` only for a proxy that serves TLS, and `http://`
  only for one that doesn't: `http://` written for a TLS proxy sends the
  login in the clear before the proxy hangs up.
- **Several proxies.** Each new connection tries them in order and keeps the
  first that carries it. The next one is tried only before a request has gone
  out: when the proxy isn't there or refuses, when it can't reach the store,
  when TLS through it fails, or when the tunnel and TLS through it take longer
  than 30 seconds. A request that was sent is never moved to another proxy.
- **Never directly.** When none answers, the operation fails and names each
  proxy and why. It never connects to the store directly, and `HTTPS_PROXY`
  and `NO_PROXY` never change the route of a target that names a proxy.
  Repair one of the paths and run it again.
- **TLS to the store.** A target whose endpoint is plain `http://` is refused
  with a proxy: the proxy could read every request, and answer a write it
  never forwarded.
- **What shows which proxy carried it.** `--verbose` names the proxy of each
  new connection. The fleet row's `sync.last_fetch.proxy` holds the position
  of the proxy that carried the last desired-state fetch, never its address;
  see [fleet](fleet.md).

`sync.target` takes its own proxies, `sync.proxy` and
`sync.proxy_credentials`, in the same form. On a rebuilt machine, pass
`--proxy` with `--target`; with no secret store yet, the `--credentials-file`
document may carry `proxy_username` and `proxy_password` for every `--proxy`.
A configured target named with `--target` keeps its proxies when
`--credentials-file` replaces its credentials, and a login in the file replaces
theirs. With `--proxy`, it keeps its stored credentials and goes through the
proxies named instead of its own, whose logins are then not read. When its
stored credentials or proxy logins can't be read, it is refused rather than
read directly; name its proxies with `--proxy` to read it anyway. The same
holds for any `s3://` target named with `--target` on a machine whose
installation is there and can't be read, since its proxies are then unknown.
A machine with no installation reads it as given.
Only `s3://` targets go through a proxy; `ssh://` and `file://` are reached
directly.

### Changing a target's proxies

`backup target set` replaces the proxies of a target you already have, with
their logins, and `--no-proxy` takes them away. The target is then reached as
one added without `--proxy` is: directly, or through `HTTPS_PROXY` where the
environment sets one.

```sh
morzer backup target set s3://backups.example/fleet/relay1 \
    --proxy socks5h://127.0.0.1:1082 --proxy-credentials relay-login
morzer backup target set s3://backups.example/fleet/relay1 --no-proxy
```

The target keeps its credentials and `--prefix-only`. It is read through the
new route first, as `backup target add` reads a new target, and the route is
recorded only when the target answers; otherwise the old one stays in force.
The target is never removed in between, so no scheduled backup or publish
misses it. `--proxy` and `--proxy-credentials` take the forms they take with
`add`, and a login not named again is dropped. `sync.proxy` is changed apart,
with `config set`, even when `sync.target` is the same store.

## Recovering an identity without downloading the backup

Every backup carries the deployment's identity, and reading it does not require
fetching the archive around it:

```sh
morzer --product demo installation import --from-backup \
    --target s3://backups.example/demo \
    --credentials-file ./bucket.yaml \
    --identity ~/recovery.key
```

That transfers the identity document and the backup's manifest, and nothing
else — a few kilobytes rather than however large the data is. The manifest
comes too because a named key is not a bound file: it records each component's
digest over the stored bytes, so the manager can check that what it fetched
belongs to the backup it asked for rather than to whatever someone put under
that name.

`--credentials-file` exists for the circle a rebuilt machine is in: the bucket
credentials are in the secret state, the secret state is in the backup, and the
backup is in the bucket.

Recover with this release or later. A manager older than 0.20.0 looks only at
the target's root, so it does not see a backup this one pushed.

## Hardening a bucket

Give the manager `PutObject` and `GetObject`, withhold `DeleteObject`, run with
`--no-prune-remote`, and let the bucket's own lifecycle rules do retention. The
manager then cannot delete a backup even if the host is compromised. An update
that takes a pre-update backup still applies retention on the targets, and
reports that step's failure without stopping; see
[objects on a target](objects-on-a-target.md#the-machine).

!!! warning "Withholding `DeleteObject` is necessary and not sufficient"

    On S3 a `PutObject` to an existing key **replaces** it. Credentials that can
    write can therefore destroy history without ever calling delete, so this
    bounds the damage rather than preventing it.

    The property you actually want is immutability: Object Lock, or versioning
    with a lifecycle policy the backup credentials cannot alter. Without one of
    those, treat put+get as a speed bump rather than a guarantee.
