---
title: The secrets model
icon: lucide/shield
summary: Why values are files rather than environment, why sops is a subprocess, and what the recovery key is for
---

# The secrets model

```mermaid
flowchart TD
    E["/etc/&lt;product&gt;/secrets.sops.yaml<br/><small>encrypted at rest, for ≥2 recipients</small>"]
    M["machine age identity<br/><small>/etc/&lt;product&gt;/age/identity, 0400</small>"]
    R["offline recovery key<br/><small>not on this machine</small>"]
    T["/run/&lt;product&gt;/secrets/*<br/><small>tmpfs, 0700 dir, 0400 files</small>"]
    C["/run/secrets/*<br/><small>inside the container</small>"]

    M -->|decrypts| E
    R -.->|decrypts, after a rebuild| E
    E -->|apply| T
    T -->|compose mount| C
```

## Files, not environment

A secret reaches a container as a mounted file. Not as an environment
variable, because `docker inspect` prints those and so does every crash reporter
and process listing that has ever existed.

The one exception is an image that reads a password from its environment and
nowhere else. A secret declaring [`env`](../reference/manifest.md#env) is
delivered to such an image through an env file the manager writes beside the
secret files, and pays the cost above: `release verify` warns, and the file stays
the way for every image that can read one.

The rendered configuration in `/etc` holds **paths** to secrets rather than
values, so a config file is never a credential — which matters because config
files end up in backups, support bundles and screenshots.

## Redaction is structural

`domain.Secret` renders as `[redacted]` through `String`, `GoString`,
`LogValue` and `MarshalJSON`. You cannot print one by accident; you have to call
`Reveal()`, which is greppable.

That is the first line. The second is a redacting `slog` handler, and the third
is the subprocess runner's output scrubber, which strips known values from
anything a hook or `docker` writes. Three independent mechanisms, because the
cost of one gap is unbounded.

Values reach `sops` over stdin, never argv.

## Why sops is a subprocess

The library pulls in the AWS, GCP and Azure KMS SDKs — tens of megabytes and a
large attack surface — for a deployment that only ever uses age.

It sits behind `SecretStore`, so the decision is reversible: if removing the
install-time dependency ever matters more than the size, the library goes behind
the same interface and nothing above it changes. The port is what makes that a
change to one package rather than a rewrite.

## At least two recipients, always

The state is encrypted for this machine **and** an offline recovery key.
`init` refuses to proceed without one unless you say `--no-recovery-recipient`
out loud.

Removing the last recipient, or the machine's own, is refused — either produces
state nothing on the machine can read, and you would not discover it until the
next `apply`, possibly after a reboot, with the product down.

### What the recovery key actually buys

A machine that is gone. Not corrupted — gone. Its age identity was on it, so the
encrypted state that survived in your backups is unreadable by anything you
still have.

Unless a second key exists somewhere else. That is the whole argument, and it is
why the manager insists on the decision at `init` rather than offering it as an
option to configure later: the moment to make it is before you need it.

The procedure is [Recovering a lost machine](../operating/recovering-a-lost-machine.md),
and it is executed end to end by the test suite on every run — a machine's
entire root deleted and rebuilt from an export plus the offline key. A recovery
path nobody has run is a recovery path you find out about during an incident.

## One kind of key per set

age has two kinds of key. The classical one is X25519, `age1…` and 62
characters. The hybrid one adds ML-KEM-768 to X25519, `age1pq1…` and 1,959
characters, so a copy of the ciphertext recorded today cannot be opened by a
quantum computer later. The manager reads either wherever it reads a key: the
machine identity, a recovery key, a recipient of the secret state, of a support
bundle or of a desired-state document.

A set of recipients holds keys of one kind. sops encrypts to a list holding
both without complaint, and the file it writes then opens through the X25519
key alone, so the hybrid keys beside it protect nothing. Every write of the
secret state, every backup, support bundle and desired-state document therefore
refuses a set that mixes them, before it does any work, and names two keys that
disagree. There is no path across one key at a time: `secret recipients add
age1pq1…` on an X25519 installation is refused.

A new installation starts on hybrid keys with `init --suite hybrid`: the
machine key is hybrid, and so must the recovery key be, which `secret
recipients generate-recovery-key --suite hybrid` makes. Without the flag `init`
mints an X25519 key, as before. An existing installation moves whole, with
[`secret recipients migrate --to hybrid`](../reference/secret-commands.md#secret-recipients-migrate):
a new machine key, new recovery and operator keys, each recovery key proved by
a challenge decrypted offline, and the state re-encrypted to them. It records
the kind as `crypto.secrets.mode`, and nothing routine moves the state back.
What the old keys could read stays readable by them: a copy of the old state,
an old backup, an old export. The migration lists the secrets to rotate. A
hybrid installation's fleet row carries its key whole, in
schema 8, so an authority on 0.23 or earlier refuses the row by its version
until it is updated, rather than cutting the key. `installation import`
mints the new machine key in the kind of the export's keys, so a hybrid
installation restores onto a hybrid key. `doctor` checks that the host's sops
round-trips a hybrid key, and warns when sops is older than 3.13.3, the version
hybrid keys are tested with; a hybrid `init` or import is refused where it does
not.

## Where plaintext exists, and for how long

Deliberately short, and deliberately enumerated:

| Where | When | Bounded by |
| --- | --- | --- |
| Manager memory | during an operation | the process lifetime |
| `/run/<product>/secrets/*` | while the product runs | tmpfs, `0400`, cleared on reboot |
| A `secret edit` session | while your editor is open | its own `0700` directory, overwritten and removed however the editor exits |
| A `config apply` document | while the operation runs | the manager's memory: read from stdin, never from argv, and never written to disk by the manager |

The tmpfs assumption is load-bearing. On memory-backed storage the bytes are
pages of RAM: a reboot clears them, and overwriting them destroys them. On a
disk-backed filesystem neither holds, which is why `doctor` reports a render
directory that is not tmpfs rather than assuming.

## Rotation restarts what depends on it

The release declares which services consume which secret, so rotating one
restarts exactly those. The alternative — restarting everything — turns a
credential rotation into a full outage, which is why the declaration exists in
the manifest at all.

## What this does not defend against

A root user on the same machine. Anyone with root can read the age identity and
every rendered secret, and nothing here changes that. The model protects secrets
at rest, in transit, in logs and in backups — not from someone who already owns
the machine.

A quantum computer, for now. No purpose can yet be held to post-quantum keys,
so each is as strong as the classical keys it uses:

- **The secret state, backups, support bundles and desired-state documents**
  are X25519 unless every recipient is hybrid, which only an installation
  started with `init --suite hybrid`, or imported from one, has. A copy recorded today could be
  opened by a quantum computer later, and re-encrypting afterwards does not
  undo a copy already taken.
- **A release and the channel index** need a minisign signature. An ML-DSA
  signature beside it is checked when the installation trusts a key of its
  suite, but none is required.
- **A self-update** is checked against the minisign key built into the binary.
  No ML-DSA key ships with it yet.
- **What this machine signs**, its attestations, fleet row and facts, carries a
  minisign signature alone.
- **A document this machine follows** is checked against the authority's
  minisign key alone.

`doctor`'s [`crypto` checks](../reference/commands.md#what-protects-what) say
which keys protect each purpose on this machine.
