---
title: secret
icon: lucide/key-round
summary: The secret command group — list, set, generate, rotate, remove, render, recipients
---

# `morzer secret`

Secrets live encrypted in `secrets.sops.yaml` and are rendered to tmpfs for the
product to read.

**Values are never printed, never passed in argv, and never written to the
journal.** `domain.Secret` renders as `[redacted]` through both `String` and
`LogValue`; a redacting log handler and the subprocess output scrubber are the
second and third lines of defence.

```text
/etc/<product>/secrets.sops.yaml     SOPS + age, encrypted at rest
        ↓
/run/<product>/secrets/*             tmpfs, 0700 directory, 0400 files
        ↓
/run/secrets/*                       inside the container
```

Rendered configuration in `/etc` contains *paths* to secrets, never values.

A Mac has no tmpfs: there the render directory is `/var/run/<product>/secrets`,
on a disk FileVault has to encrypt, and the files are the user's who runs
Docker Desktop. See [Platforms](../explanation/platforms.md#secrets-on-a-disk).
Windows has none either: there it is under `%ProgramData%\morzer`, on a
volume BitLocker has to protect.

Every write rewrites the whole file, so writes take turns. The commands below
that change a value or a recipient, `init`, `installation import`, and an update
generating a secret its release adds each hold the `secrets` lock for the length
of one write, and a second writer waits for it. Two writers at the same moment
both land, and neither drops the other's value. Reading takes no lock.

## secret list

Lists secret names, fingerprints and metadata — never values.

The fingerprint is what lets an operator confirm two machines hold the same
value without either of them revealing it.

`--describe` adds, beneath the table, the `description` the installed release
declares for each secret listed. `--json` prints the listing alone, with or
without it.

## secret set

```sh
morzer secret set <name>
```

The value is read without echo from the terminal, or from stdin when it is
piped. **There is no flag for the value**: argv is world-readable through
`/proc`, so a credential passed that way is a credential published.

At a terminal, `set` then says how many characters it read and asks before
storing them: `read 41 characters; store it? [Y/n]`. Enter, `y` or `yes`
stores the value; anything else stores nothing and exits 130. This is how a paste that
landed twice, came from the wrong clipboard or never arrived is caught before
any service restarts. `--yes` stores without asking, and a piped value is never
asked about.

After storing the value, `set`, `generate`, `rotate`, `edit` and `remove` render the
secrets again and restart the services that declare a dependency on what
changed. When the deployment has no containers at all, as before the first
`apply`, they restart nothing and render nothing: whatever creates them renders
first. A container that exists in any state, stopped or unhealthy included, is
rendered for and restarted. So a release with several values only you have can be given them
one at a time. While `morzer stop` is in force they render but restart nothing,
and `morzer start` brings the services back with the new value. A service that
takes the secret as an environment variable, through
[`env`](manifest.md#env), is re-created rather than restarted, since a
restarted container keeps the environment it was created with; a value on two
lines is refused for such a secret before it is stored. A declared service behind a profile that is not active is not
restarted: it reads the file when the profile is turned on and it is created.
If the render or the restart fails, the error says the change was stored, and
the exit code says which failed: `6` for the render, `7` for the runtime.

A secret that changes together with a parameter or a setting, such as the
credential for an upstream a profile turns on, is one
[`config apply`](parameters.md#several-names-in-one-change) instead: one
operation that puts every value back if a step fails. `secret set` takes no
deployment lock and is not journalled, which keeps it the command for a single
credential, including while an operation is stuck.

## secret generate

```sh
morzer secret generate <name>
```

Generates a value using the generator the release declares for that secret in
its [secret schema](manifest.md#the-secret-schema).

| Flag | Meaning |
| --- | --- |
| `--kind` | Override the generator: `password`, `hex`, `base64`, `uuid`, `age-key`, `age-hybrid-key`. |
| `--length` | Override the declared length. |
| `--alphabet` | Override the password alphabet. |

## secret rotate

```sh
morzer secret rotate <name>
```

Generates a new value of the same shape and restarts **only** the services the
release declares as depending on it — the difference between a blip and a full
outage.

## secret edit

```sh
morzer secret edit             # every secret
morzer secret edit db_password session_key
morzer secret edit vless_clients   # one secret, as its value alone
```

Decrypts into a temporary file on tmpfs, opens `$VISUAL` or `$EDITOR`, and
re-encrypts what changed. Rotating a related group of credentials is one logical
change; doing it as several `secret set` calls is several decrypt-modify-encrypt
cycles and several chances to stop halfway.

The editor sees a plain mapping and nothing else:

```yaml
db_password: the-current-value
session_key: the-current-value
```

Change a value to change it, delete a line to remove the secret, add a line to
add one. Leaving without changes changes nothing, and **only the services that
declare a dependency on a secret you changed are restarted**.

The encryption metadata is never in the file, so the envelope cannot be
corrupted by editing it.

**One name opens that secret's value alone,** as plain text, byte for byte,
with no YAML around it. A multi-line value, such as a certificate or a list of
clients, is edited line by line as it is stored, where in the mapping it would
need a `|` block and a second line typed under the first would fold into it.
What the editor leaves is saved, except for one thing: a value that had no
newline at its end does not gain the one most editors add when they save.
Emptying the file changes nothing; `morzer secret remove` removes a secret.

**A named secret that is not set yet opens empty, when the installed release
declares it.** That is the release `init` made current and the next `apply`
installs, so a value it needs from the start, multi-line or not, can be written
before the first `apply`. Saved with something in it, the secret is created,
checked and restarted for as an edit is. Left empty, nothing is created. With
several names it is an empty entry in the mapping, and one left empty is neither
created nor removed.

### Where the plaintext lives, and for how long

This is the one place in the manager where a decrypted secret is written to a
filesystem. What bounds it:

- The session lives in a `0700` directory root owns, **beside the render
  directory** on the same tmpfs, `/run/<product>/edit`, not `/tmp`, which is
  frequently not tmpfs, and where a crash would leave plaintext on a disk you
  believe is clean.
- The whole directory is overwritten and removed when the editor exits, however
  it exits: a clean save, a non-zero exit, a signal, a panic. The directory
  rather than just the file, because editors leave swap and backup files beside
  the one they were handed.
- On tmpfs, overwriting is as final as it sounds — those bytes are pages of RAM.
  On a disk-backed filesystem it is not, which is why `doctor` reports a render
  directory that is not tmpfs.

### Refusals

- **No terminal.** There is no sensible non-interactive editor session; use
  `secret set`, which reads from stdin.
- **A file that does not parse.** Nothing is written, and the message says so —
  an operator who has just lost an edit needs to know whether they also broke
  something.
- **An empty value.** Almost always a half-finished edit. Delete the line to
  remove a secret. A secret that opened empty because it is not set yet is the
  exception: left empty, it is not created.
- **A name that is not set and that the installed release does not declare.**
  It is most likely a typo. `morzer secret set <name>` creates it anyway, and
  reads all of stdin when it is piped, so a multi-line value can be piped in.
- **Removing a secret the release declares `required`**, without `--force`.

`$VISUAL` is preferred over `$EDITOR`, the order `git`, `crontab` and `sudoedit`
use. A non-zero exit from the editor — `:cq` in vim — abandons the edit. On a
Mac, an editor named without a path is found only in a directory that only root
can change, so one from Homebrew is not found; `vi` is in `/usr/bin`.

## secret remove

```sh
morzer secret remove <name>
```

Deletes a secret, then renders the secrets again and restarts the services
that declare it, as [`secret set`](#secret-set) does. An optional secret's file
is left empty, and the summary names what restarted.

A secret the release declares as required is refused, because the next `apply`
would fail; `--force` removes it anyway. A required secret is not rendered
without a value, so then nothing is rendered or restarted: the services that
read it keep the old value until `secret set` stores a new one, and `doctor`
reports it missing.

## secret render

Renders secrets to the tmpfs directory the product reads. `apply` does this as
one of its steps; running it directly is for recovering a `/run` that was
cleared by a reboot without a full converge.

Each file is `0400` in a `0700` directory. Under launchd the directory is
`0711`: each service opens its own file on the host, as the user it runs as,
and passes through the directory to reach it. Any local user can then learn a
secret file's size and time from its name, but not its value.

It lists every file it wrote, with its mode and its owner as `uid:gid`, which
is the one user a container can read the file as. With `--json`, each file
carries `name`, `path`, `mode`, `size`, `uid` and `gid`; never a value.

A declaration with an [`owner`](manifest.md#owner) has its file given to that
user. A manager that cannot do that, because it is not root, refuses with exit
6 and names the secret.

## secret recipients

Manages who can decrypt the secret state.

The state is always encrypted for at least two recipients: this machine, and an
offline recovery key. **Removing the last recipient, or the machine's own, is
refused** — either would produce a state nothing on the machine could read.

### secret recipients list

Lists recipients, with their kind and comment.

### secret recipients add

```sh
morzer secret recipients add <age-public-key>
```

Adds a recipient and re-encrypts the state for it. The key may be X25519
(`age1…`) or hybrid post-quantum (`age1pq1…`), and must be the kind the state's
recipients already are: a key of the other kind is refused before anything is
decrypted, since sops would encrypt to the mixture and the X25519 keys alone
would open it. See [one kind of key per set](../explanation/secrets.md#one-kind-of-key-per-set).

| Flag | Meaning |
| --- | --- |
| `--kind` | Recipient kind: `recovery` or `operator`. Default `operator`. |
| `--comment` | Note recorded alongside the key. |

### secret recipients remove

```sh
morzer secret recipients remove <age-public-key>
```

Removes a recipient and re-encrypts without it.

### secret recipients generate-recovery-key

```sh
morzer secret recipients generate-recovery-key <path>
morzer secret recipients generate-recovery-key --suite hybrid <path>
```

Generates an offline recovery identity, writes the private half to `path` at
mode `0400`, and prints its public key on stdout — so it can be fed straight to
`init --recovery-recipient`.

| Flag | Meaning |
| --- | --- |
| `--suite` | The kind of key: `x25519`, the default, or `hybrid` for a [hybrid post-quantum](../explanation/secrets.md#one-kind-of-key-per-set) one, for an installation `init --suite hybrid` makes. `--json` names it as `suite`: `age-x25519` or `age-mlkem768x25519`. |

!!! danger "Move it off the machine"

    A recovery key kept on the machine it is meant to recover protects nothing.
    The private half exists so a *rebuilt* machine can read the old state.

### secret recipients migrate

```sh
morzer secret recipients migrate --to hybrid --recovery <age1pq1…> --dry-run
morzer secret recipients migrate --to hybrid --recovery <age1pq1…> --recovery-answer <answer>
morzer secret recipients migrate --resume
morzer secret recipients migrate --finish
```

Moves an X25519 installation's whole set of recipients to
[hybrid post-quantum](../explanation/secrets.md#one-kind-of-key-per-set) keys in
one operation: a new hybrid machine key, the recovery and operator keys named,
and the secret state re-encrypted to them with a new data key. No key of the old
set is carried, since a set holds keys of one kind. The installation then
records `crypto.secrets.mode: hybrid`, and nothing routine moves it back.

Each new recovery key is proved before anything changes. `--dry-run` prints a
challenge encrypted to each one. Decrypt each on the host that holds that key,
with `age -d -i <recovery key file>`, and pass what it prints as
`--recovery-answer`, in the order of `--recovery`. The challenge is derived, not
stored, so the run after the plan asks the same one. A missing or wrong answer
changes nothing.

The run, in order:

1. Checks that this host's sops round-trips a hybrid key, as `doctor`'s
   `secrets.sops-hybrid` does, and the answers.
2. Mints the new machine key and writes the new state beside the old, as
   `.staged` files.
3. Checks the staged state: it holds the same values as the current one, it is
   encrypted to the new keys alone, the old machine key cannot open it, and the
   release's secrets render from it byte for byte as they do from the current
   one.
4. Moves the new identity, state and recipient list into place. The old
   identity and state stay beside them as `.previous`.
5. Takes a backup to the new keys, verifies it, and copies it to the backup
   targets, then publishes the fleet row with the new machine key.

A backup or fleet row that fails after step 4 does not undo the move: the
summary names a failed backup, and `morzer backup` takes one. Until a backup to
the new keys is verified, the newest backup that restores this installation is
an old one, which only the old set's keys open: the old machine key kept as
`.previous`, and the old recovery and operator keys.

A copy of the old state, an old backup or an old export stays readable by the
old keys; the migration does not re-encrypt them. The summary lists the secrets
the old keys could read: the generated ones, which `secret rotate` replaces,
and those set by hand, to change where they are issued.

Refused before anything changes: `--to` other than `hybrid`, a set already on
hybrid keys, no `--recovery` key, a key that is not hybrid or is named twice,
an installation with no installed release or no backup target, and a
migration that has not finished.

`--finish` removes the old identity, state and recipient list, the `.previous`
files, once the newest backup taken since the migration that carries the
installation export verifies. A backup whose `--component` leaves the export
out holds no secret state to recover, so it does not count. `--finish` verifies
that backup itself, and refuses while there is none, naming `morzer backup`.
Each file is overwritten before it is removed. It is journaled as its own
operation, `secret-migrate-finish`, and running it again when nothing is left
succeeds and says so. One that stopped, even one killed outright, is finished
with `--finish --resume`. `doctor`'s `secrets.migration` warns until it has run.

While it runs, every other write of the secret state waits. One that stops
after it began to move files leaves a record of what it moved; every write of
the secret state, and `apply`, `update` and the other operations that wait for
an unfinished one, refuse until `--resume` finishes the move. A resume needs no
answers when the stopped run had proved the keys, and stages again when the
stopped run had not begun to move files.

| Flag | Meaning |
| --- | --- |
| `--to` | The kind of key to move to. Only `hybrid`. |
| `--recovery` | A hybrid recovery key for the new set. At least one; repeat for more. |
| `--operator` | A hybrid operator key for the new set. Repeat for more. |
| `--recovery-answer` | What decrypting a recovery key's challenge printed, one per `--recovery`, in the same order. |
| `--resume` | Finish a migration that stopped, with the keys it started with. |
| `--finish` | Remove the old identity and state once a backup taken since the migration verifies. Takes `--dry-run` and `--resume`, and none of the other flags. |
| `--dry-run` | Print the plan and the challenges, and change nothing. |

## Why `sops` is a subprocess

`sops` is executed rather than imported. The library pulls in the AWS, GCP and
Azure KMS SDKs for a deployment that only ever uses age. It sits behind a port,
so the decision is reversible: replacing it is a new adapter, not a change to
the lifecycle layer.

Values reach it over stdin, never as arguments.
