---
title: Commands
icon: lucide/terminal
summary: Global flags and the lifecycle commands — init, apply, update, rollback, status, doctor, backup, restore, version
---

# Commands

Every command is `morzer <command> [flags]`. The two command groups with their
own subcommands live on their own pages:
[`secret`](secret-commands.md) and [`release`](release-commands.md).

`morzer` with no command opens [the console](../operating/the-console.md), as
[`tui`](#tui) does, when it runs at an interactive terminal: not under
`--json`, `--plain`, `CI` or `TERM=dumb`, and with its input and output a
terminal. Anywhere else it prints its help on stdout and exits 0, and under
`--json` it answers with the usage error `"morzer" requires a subcommand` and
exits 2, as it did before the console. `morzer --help` prints the help
everywhere, a terminal included.

[Every command](index.md) is the generated list of all of them with the page
that documents each — start there when you know a command exists and not where
it is written up.

Every mutating command takes the deployment lock, journals what it did before
and after each step, and can be planned first with `--dry-run`. Every command
maps its failure onto a stable [exit code](exit-codes.md).

## Global flags

These are accepted by every command.

| Flag | Meaning |
| --- | --- |
| `--json` | Machine-readable output. stdout carries exactly one JSON object; narration moves to stderr. |
| `--dry-run` | Plan only; make no changes. Prints the step list and, where applicable, a configuration diff. A plan validates the release manifest it plans against, and the `--set` values against it, refusing what the operation would refuse; where it could not read the bundle — a remote reference is not fetched for a plan — it says so. The digest and signature are verified when the operation runs, not by a plan. |
| `--yes` | Assume yes for confirmations. Destructive actions still need `--force`. |
| `--force` | Confirm a destructive operation. It authorises destructive actions, not incorrect ones — a refusal on safety grounds is not overridden by it. |
| `--timeout` | Overall time budget for the operation, as a Go duration (`30m`, `2h`). |
| `--verbose`, `-v` | Verbose output, including per-step detail and the subprocess log. |
| `--quiet`, `-q` | Errors only. |
| `--log-format` | `text` (default) or `json`. Logs always go to stderr. |
| `--no-color` | Disable colour. Equivalent to `NO_COLOR` or `CLICOLOR=0` in the environment; the live renderer still draws, since every state carries a symbol too. |
| `--plain` | Line-oriented output; no interactive rendering. Already automatic under CI, systemd, `TERM=dumb` and without a terminal — see [Output modes](output-modes.md). |
| `--resume` | Continue an interrupted operation from where its journal left off. |
| `--wait` | Wait for the deployment lock instead of failing with exit 4. An `apply`, `update` or `rollback` that waited is refused if a `config set` changed the profile, a parameter its release declares, or the domains meanwhile, since it planned against what it read before; run it again. |
| `--config` | Path to an installation's `installation.yaml`, which selects that installation: `/etc/demo/installation.yaml` means the `demo` layout, and a path with a prefix means that prefix. Equivalent to `--product` (and `--root`); naming both is refused when they disagree. |
| `--product` | Product name. Inferred from the installation when omitted, and required on a host with more than one. |

### Which installation a command acts on

A machine may hold several installations: every path is keyed by the product
name, so `/etc/demo` and `/etc/other` are separate deployments with separate
locks, separate secret state and separate systemd units.

Selection, in order:

| Source | Rank | Notes |
| --- | --- | --- |
| `--config <path>` | 1 | Selects the layout the file sits in. This is what the generated systemd units pass. |
| `--product <name>` | 1 | With `--root` when the layout is relocated. |
| `MORZER_PRODUCT` | 2 | For a shell session pinned to one installation. Both flags override it. |
| Discovery | 3 | Used only when the machine holds **exactly one** installation. |

`--config` and `--product` share a rank because they are alternatives rather than
a precedence: naming both is refused when they disagree, and accepted when they
name the same installation.

On a machine with more than one installation, a command that acts on one and was
given no selector is refused, and the refusal names what it found:

```console
$ morzer status
error: this machine has 2 installations, so --product is required
hint:  demo, other — pass `--product demo`, or `--config /etc/demo/installation.yaml`; `morzer ls` lists them
```

Commands that touch no installation are unaffected: `version`, `self-update`, `ls`, `doctor`,
`init`, `installation import`, and the bundle-authoring half of `release` —
`new`, `verify`, `pack`, `build` and `archive`.

[Several installations](../operating/several-installations.md) is the whole
picture: what two deployments share, and what `doctor` says about it.

On Linux, who runs the command decides which installations discovery looks at.
Root, under `sudo` too, looks at the system's. Anyone else looks at their own,
under `$XDG_DATA_HOME/morzer`, when it holds one or the command is `init`, and
at the system's otherwise. `--config` naming a file in that tree selects that
user's installation. See
[Running as your own user](../operating/running-as-your-own-user.md).

## Index

| Command | What it does |
| --- | --- |
| [`init`](#init) | Create a new installation. |
| [`apply`](#apply) | Converge the system to the installed release. |
| [`update`](#update) | Install a new release over the current one. |
| [`rollback`](#rollback) | Return to the previous release. |
| [`stop`](#stop) | Take the product down and keep it down until it is started. |
| [`start`](#start) | Bring a stopped product back. |
| [`restart`](#restart) | Re-create services from the installed release. |
| [`status`](#status) | Show what is deployed and whether it is working. |
| [`tui`](#tui) | Observe every installation on the machine in an interactive console. |
| [`doctor`](#doctor) | Run read-only diagnostics. |
| [`logs`](#logs) | Read the deployment's logs. |
| [`ps`](#ps) | List the deployment's containers. |
| [`stats`](#stats) | Show CPU, memory and I/O per container. |
| [`metrics`](#metrics) | Print this installation's state as Prometheus metrics. |
| [`exec`](#exec) | Run a command inside a running service. |
| [`task`](#task) | List and run the commands the release declares. |
| [`backup`](#backup) | Back up the database, files, configuration and secret state. |
| [`restore`](#restore) | Restore from a backup. |
| [`notify`](#notify) | Manage where operation outcomes are reported. |
| [`sync`](desired-state.md#commands) | Follow the desired state an authority publishes. |
| [`state`](desired-state.md#the-authoritys-commands) | Publish desired state for installations that follow an authority. |
| [`version`](#version) | Print version, commit, and supported manifest API versions. |
| [`self-update`](#self-update) | Replace this manager with a newer published release. |
| [`completion install`](#completion-install) | Put the shell completion script where your shell reads it. |
| [`config`](parameters.md#changing-one-after-install) | Read and change the release parameters. |
| [`secret`](secret-commands.md) | Manage the encrypted secret state. |
| [`release`](release-commands.md) | Inspect and manage release bundles. |
| [`ls`](installation-commands.md#installation-list) | List the installations on this machine. |
| [`installation`](installation-commands.md) | List, export, rebuild and remove installations. |

---

## init

Creates the directory layout, the machine's age identity, the installation
configuration, the encrypted secret state and, optionally, the init system's
units: systemd's, or launchd's jobs on a Mac.

It never overwrites an existing installation, and it does not start the product:
run `apply` afterwards.

The installation's runtime is the one the release runs on this machine's
platform. With two or more running here, `--runtime` names one; with none,
the release is refused, exit 9. The count is by platform, never by what this
machine can drive: root on Linux drives no `quadlet`, and is still asked to
choose between `compose` and `quadlet` as a user is. See [Choosing between
runtimes](manifest.md#choosing-between-runtimes).

Before it creates any state, it checks the tools it will need: those of the
runtime it will use, the one `--runtime` names, a repair's, or with no release
the default, and `sops`. A
machine that lacks one is refused, exit 3, naming what is missing, and no state
is created, but on a Mac the two directories below. With a release that runs several runtimes here and none named, any
runtime that has its tools will do, as for [`doctor`](#doctor) with no
installation. Docker is asked its version through its daemon, so a daemon that
is down is refused too: start Docker before `init`. A dry run and a repair are
checked the same way.

On a Mac, root runs a copy of Docker Desktop's CLI kept in the installation's
manager directory, so `init` creates that directory and the one above it before
the checks, when they are missing, and nothing else; a refused check leaves the
two, and the next `init` reuses them. A dry run creates nothing, so there Docker and Compose are
reported as warnings, checked when `init` runs, as [`doctor`](#doctor) reports
them with no installation.

```sh
morzer init --release ./bundle --profile embedded --domain example.com \
    --recovery-recipient age1...
```

| Flag | Meaning |
| --- | --- |
| `--release` | Release bundle to stage during init. The product name is taken from its manifest. |
| `--profile` | Deployment profile from the release manifest. Repeat, or separate with commas, for several where the release lists them as [`combinable`](manifest.md#combinable-profiles). With `--release`, a selection the release cannot deploy is refused before anything is created. |
| `--runtime` | The runtime to install with, one the release declares and runs on this platform. Required when two or more of its runtimes run here ([Choosing between runtimes](manifest.md#choosing-between-runtimes)), and checked when one does. Fixed for good once the installation exists. A repair keeps the installation's runtime, and refuses another named. Refused without `--release`. |
| `--domain` | Public domain. Repeat for several; the first is canonical. |
| `--recovery-recipient` | Offline age public key that can also decrypt the secret state. It must be the kind of key the machine's is: the kind `--suite` names, or the kind of an identity already at the path. A key of the other kind is refused before anything is created, since a set of recipients holds [one kind](../explanation/secrets.md#one-kind-of-key-per-set). |
| `--no-recovery-recipient` | Proceed without one. Losing this machine then loses its secrets. |
| `--suite` | The kind of machine key `init` makes: `x25519`, the default, or `hybrid` for a [hybrid post-quantum](../explanation/secrets.md#one-kind-of-key-per-set) one. With `hybrid`, the recovery key must be hybrid too, as `secret recipients generate-recovery-key --suite hybrid` makes, and the host's sops must round-trip a hybrid key, or `init` is refused before anything is created, exit 9. A hybrid installation's [fleet row](fleet.md#the-authoritys-schema) needs schema 8, which an authority on 0.23 or earlier refuses until it is updated. Refused when an identity of the other kind is already at the path, which `init` would keep. |
| `--allow-unencrypted-disk` | On a Mac, go on with FileVault off, and on Windows with BitLocker off, and record [`secrets.allow_unencrypted_disk`](parameters.md#installation-settings-are-not-parameters). Without it, `init` refuses there before it writes anything, exit 6. On Linux it records the setting, and nothing reads it. |
| `--generate-secrets` | Generate every secret the release declares a generator for. Default `true`. |
| `--install-units` | Install the init system's units, systemd's, or launchd's jobs on a Mac, when it is available. A tree under `--root` gets none, as `doctor`'s `system.units` says. Default `true`. |
| `--backup-schedule` | systemd `OnCalendar` expression for scheduled backups. |
| `--signing-key` | Public key a release signature must verify against: minisign's key line, or a [post-quantum](release-commands.md#post-quantum-signatures) `mldsa65:<base64>` or `mldsa87:<base64>` beside it. Repeat for several; a required signature needs a minisign key, so one given alone is refused unless `--require-signature=false`. Given one, `init` requires a signature and ignores a key the release ships. On a repair it is checked beside the installation's keys and not recorded, and requires a signature only with `--require-signature`. |
| `--require-signature` | Refuse any release that is not signed by a trusted key. On whenever a key is trusted, given or [shipped by the release](#the-key-a-release-ships); `--require-signature=false` turns it off and trusts no key the release ships. |
| `--sync-target` | Target an authority publishes this installation's [desired state](desired-state.md) to, as `config set sync.target` takes it. Sync stays off until `sync.enabled` is set. |
| `--sync-authority` | The public keys a desired-state document must be signed with, comma-separated, as `config set sync.authority` takes them: the authority's minisign key, and its `mldsa65:` key once it signs with one. |
| `--sync-recipient` | The authority's age recipient, which this machine's [facts](desired-state.md#facts) are encrypted to, as `config set sync.recipient` takes it. |
| `--source-secret-file` | A file holding the credential the `https://` `--release`'s server wants: a token, or `user:password`. It is sent for every fetch from that server, the one that reads the product's name included, then stored as a secret and configured as with [`release source add`](release-commands.md#release-source), so updates send it too. Refused beside `--repair`, or with a `--release` that is not `https://`. |
| `--source-auth` | How `--source-secret-file`'s credential is sent: `bearer`, the default, or `basic`. |
| `--source-secret` | The secret `--source-secret-file`'s credential is stored as: by default `source_` and the server's name, as `source_downloads_vendor_example`. Refused when the release declares a secret of that name. |
| `--product` | Product name, when no `--release` is given to take it from. |
| `--set` | Set a release parameter, as `name=value`. Repeat for several. Needs `--release` to validate against. See [Parameters](parameters.md). |
| `--set-file` | Read a release parameter's value from a file, as `name=path`, or from standard input with `-`. Repeat for several. Refuses a file holding a NUL byte or invalid UTF-8. See [Text values](parameters.md#text-values). |
| `--repair` | Restore missing directories on an existing installation. It restores a layout; `morzer config set installation.domains` and `installation.profile` are how the domains and the profile change afterwards. It finds the installation as every other command does, so `--product` is needed only on a machine with several, and secret state that already has a recovery recipient needs neither recovery flag. |
| `--mode` | What this machine is for: `dev` for a sandbox, or production (the default). Fixed at creation and never changeable — see [unattended updates](../operating/unattended-updates.md#dev-mode-a-machine-that-is-a-sandbox-from-birth). |

### The interactive first run

At a terminal, with something required still missing, `init` asks for it —
product name, deployment profile (offering none first, then what the release declares), domains,
and the recovery key, with an option to generate one on the spot. Where `init`
would trust the key the release ships, it asks that too, defaulting to yes. A
local bundle's key is shown by its id; a registry's is printed when the release
is fetched. No installs with checksums only, as `--require-signature=false`
does, and is refused after `--require-signature`.

It is a front-end over the flags and never a second path. It fills the same
options the flags do, and prints the command line that would have produced the
same result:

```text
equivalent to:
  morzer init \
      --product=demo \
      --profile=embedded \
      --domain=demo.example \
      --recovery-recipient=age1vm6ncva…
```

Put that in your provisioning script and you never need the wizard again, which
is the point of printing it.

It never runs with `--yes`, `--json` or `--quiet`, without a terminal, or when
the command line already answers everything. A CI job, a systemd unit and a
scripted install all take the flags exactly as given. One question is still
asked at a terminal when the flags answer everything else: whether to trust
the key the release ships, where `init` would trust it. The
[console's setup](../operating/the-console.md#setting-up-an-installation)
relies on that, since it hands `init` a full command line.

### The key a release ships

A vendor can ship its public key in the release, as `minisign.pub`. Given no
`--signing-key`, `init` checks the release's signature against that key and
trusts it. The key becomes the installation's only trusted key, and every later
release must be signed by it. `init` prints the key and its id:

```text
  CHECK THIS:
    Trusted the signing key the release ships: RWQf6LRCGA9i53ml… (E7620F1842B4E81F).
    Every release after this one must be signed by it. …
```

This pins the installation; it does not verify the first release. That release
was checked only against the key it came with, so it is worth what the registry,
or the directory it was copied from, is worth at the moment of `init`. Whoever
controlled that could have shipped their own key. Compare the printed key with
the one the vendor publishes. To verify the first release too, pass the
vendor's key as `--signing-key`.

| `init` flags | Signed, ships its key | Signed, ships no key | Not signed |
| --- | --- | --- | --- |
| none | Trusts the shipped key; signature required | Installs unchecked, with a warning | Installs, warning that later releases will not be checked |
| `--signing-key K` | Checked against `K`; signature required | Checked against `K`; signature required | Refused |
| `--signing-key K --require-signature=false` | Checked against `K`; not required | Checked against `K`; not required | Installs |
| `--require-signature` | As none | Refused | Refused |
| `--require-signature=false` | Checksums only; no key trusted | Checksums only | Checksums only |

A release that ships a key declares that it is signed. In the two rows that
would trust its key, one whose signature does not verify against that key, or
that ships a key with no signature, is refused. The other rows ignore the file.

After the first install, a shipped key is never trusted again:

- `update` checks every release against the installation's trusted keys. A
  release signed by a key it ships, which the installation does not trust, is
  refused by that key's id. If the vendor moved to a new key, trust the one
  they publish with [`morzer release trust add`](release-commands.md#release-trust).
- An installation that trusts no key is told when a release ships one, and
  stays without. `morzer release trust add <key>` and `morzer config set
  release.require_signature=true` change that.
- `init --repair` of an installation that exists checks the release against
  the installation's keys, plus any `--signing-key` it is given, which it does
  not record. It requires a signature where the installation does, or with
  `--require-signature`; a `--signing-key` alone does not. It never reads the
  key the release ships.

`--require-signature` with no `--release` and no `--signing-key` is refused
before anything is created: there is no release to find a key in. A key that
does not parse is refused too. The keys change afterwards with [`morzer release
trust`](release-commands.md#release-trust), and whether a signature is required
with `morzer config set release.require_signature`. `installation.yaml` shows
both, but it is a report, and editing it changes nothing.

!!! warning "Keep the recovery key off this machine"

    A recovery key stored on the machine it is meant to recover protects
    nothing. `init` insists on one, or on `--no-recovery-recipient` said out
    loud.

## apply

Renders configuration and secrets, pulls images, runs migrations, starts
services and waits for health.

Idempotent: applying an unchanged system runs nothing and says so. Each step
answers a `Check` before it runs, and a satisfied postcondition marks it skipped
rather than repeating the work.

| Flag | Meaning |
| --- | --- |
| `--profile` | Override the installation's deployment profiles for this run. Repeat, or separate with commas, for several. [`config set installation.profile`](parameters.md#changing-the-profile) keeps a selection. |
| `--startup` | Boot-time mode: skip pulls when images are local, skip migrations when the schema is current. |

`--startup` is what the systemd unit uses. It exists so a machine rebooting
without network connectivity still comes back up.

## update

Installs a new release over the current one.

Takes a bundle path, or `--to <version>` for a release already fetched into the
release store. A pre-update backup is taken by default.

```sh
morzer update ./bundle-1.3.0
morzer update --to 1.3.0
```

| Flag | Meaning |
| --- | --- |
| `--to` | Install a version already in the release store, instead of a bundle path. |
| `--allow-older` | Install a release older than the one running, which is otherwise refused. Recorded in the journal, and `--resume` keeps it for the same release. Refused beside `--check`, `--stage` and `--unattended`. |
| `--set` | Set a parameter of the release being installed, as `name=value`. Repeat for several. Recorded once the update has converged on it, so an update that rolls back records nothing; the journal names it and never quotes the value. Refused beside `--check`, `--stage` and `--unattended`. While [sync](desired-state.md) is enabled, a name the authority manages, or one it left pending, needs `--force`. |
| `--set-file` | Read such a parameter's value from a file, as `name=path`; `-` is standard input. Repeat for several. |
| `--digest` | Expected bundle content digest. A mismatch refuses the update. |
| `--profile` | Override the installation's deployment profiles for this run. Repeat, or separate with commas, for several. [`config set installation.profile`](parameters.md#changing-the-profile) keeps a selection. |
| `--skip-backup` | Skip the pre-update backup. Requires `--force` and is recorded in the journal. |
| `--generate-secrets` | Generate the secrets the new release adds with a `generator`. Default `true`; `false` is recorded in the journal, and `--resume` keeps it. |
| `--check` | Report whether a newer release exists, without installing anything. |
| `--stage` | Follow the configured channel: fetch and verify what it points at, without installing it. |
| `--forget-index` | With `--stage`: forget the [signed index](../operating/updating.md#a-channel-that-stops-moving) accepted from the channel, for a vendor who stopped publishing one, then poll. Recorded in the journal. Refused without `--stage`. |
| `--unattended` | One scheduled tick: follow the channel, stage, and install only what declares a failure cannot need a database restore. This is what the update timer runs; see [unattended updates](../operating/unattended-updates.md). On a Mac it exits 7 while the engine does not answer, and the start at boot runs it once it does; see [what runs at boot](../explanation/platforms.md#what-runs-at-boot-and-on-schedule). |

Before it converges, an update generates each secret the new release declares
with a generator, has no value here, and the release being replaced did not
declare. The step names them, and a plan names what it would generate; no value
is printed or journaled. A secret both releases declare and nobody set is left
unset, and `apply` and `rollback` generate nothing. See
[updating](../operating/updating.md#what-happens-in-order).

A release that adds a parameter with no default needs a value for it: an
update without one is refused before the backup, so the running release keeps
serving and nothing is undone, and the hint names `--set`. A name the release
does not declare is refused as a typo, and a value of the wrong type is refused
by name. The values are recorded once the update has converged on them, so one
that rolls back records none.

On a machine that follows an authority, an update also takes the values a
document left pending for the release it installs, as if they were given with
`--set`, and the journal names them apart from those given with `--set`. See
[names for the staged release](desired-state.md#names-for-the-staged-release).

A `--resume` is held to the values its run was given. The journal keeps a
digest of each, never the value, so a run that stopped before recording them
needs the same `--set` again. A value that differs, or one the run was not
given, is refused by name; change it after the update with
[`config set`](parameters.md#changing-one-after-install).

An update stopped by ctrl-C, a SIGTERM or `--timeout` is rolled back as a
failed one is, and exits 130, or 12 if the rollback does not complete. So
`--resume` continues one whose process died, one stopped past the point it can
no longer be rolled back over or once it recorded the new release, and a resume
that was itself stopped.

A `--resume` also starts behind the point its run could no longer be rolled back
over, such as migrations the release it replaced cannot read. The journal
records it on the step that passed it, so a failure in the resumed run is not
rolled back over it, even when the migration runs again and reports nothing.

A release older than the one running is refused at [exit 9](exit-codes.md),
whatever it came from, a local path included. `rollback` is how a machine goes
back, and `--allow-older` installs an older release on purpose. See [never
older](../operating/updating.md#never-older).

While the authority's document holds the release or names one, `update` still
runs: a hold binds the update timer, not a person. Its journal records what the
document said, `authority_release=hold` or the version. See
[naming the release](desired-state.md#naming-the-release).

`--check` and `--stage` are alternatives, and both stop short of installing.
See [following a channel](../operating/updating.md#following-a-channel) for what
staging leaves behind and what a poll costs.

A failed update rolls back to the release that was running, unless its
migrations have already left a database that release cannot read, or cannot be
shown to read because its manifest no longer loads. Then it stops
at exit 12 and leaves the new release in place; see [a failure after the
migrations](../operating/updating.md#a-failure-after-the-migrations). **The
database is never rolled back automatically**: when a migration cannot be undone,
the release says so through `compatibility.rollback_safe`, and the answer is a
restore from the backup taken here.

## rollback

Returns to the previous release.

It is not "update in reverse". It assesses three questions first — are the
containers reversible, is the schema compatible, is a restore required — and
refuses when the answers do not permit a safe return, naming the backup to
restore from instead.

| Flag | Meaning |
| --- | --- |
| `--to` | Roll back to this installed version rather than the immediate previous one. |
| `--restore[=<backup-id>]` | Return with a backup taken on the release returned to: the newest such when bare, which after an update is its pre-update backup. |
| `--confirm` | The installation id, typed to confirm `--restore`; `morzer ls` shows it. |
| `--identity` | An age identity that can decrypt the backup `--restore` uses, as `restore --identity` takes one; this machine's own key by default. A key that is not a recipient of the backup is refused before anything stops. |

Each rollback promotes the release it displaced to *previous*, so a second
rollback without `--to` returns to where the first started. Reaching a release
two steps back means naming it.

`--force` does not override a refusal. Force authorises destructive actions, not
incorrect ones, and the failure mode here is quiet data corruption rather than a
visible break.

A rollback that fails once past its checks and the decryption of the
secrets, and before it records the older release, puts the newer one back,
its services too once the older release's had begun to start, and exits 11. Stopped by ctrl-C, a SIGTERM or `--timeout`, it does the same and
exits 130: run it again. It exits 12 if the newer release cannot be put back.
See
[when a rollback fails or is
stopped](../operating/rolling-back.md#when-a-rollback-fails-or-is-stopped).

`--restore` is the way back where a rollback is refused. It stops the installed
release, puts the backup back with the older release's restore hook, and brings
the older release up over it, recording the schema the backup holds. A backup
taken on a newer release than the one returned to is refused. Destructive, as
`restore` is: it requires `--force` and `--confirm <installation-id>`, and runs
as a `restore` in the journal, with the release it returned to in its
`return_to` flag. Interrupted before the backup goes back, it puts the newer
release's files back and leaves it serving, exiting 130, or 12 if that does
not complete; once the backup is going back, it is finished with
`morzer restore --resume --force --confirm <installation-id>`.
[Rolling back](../operating/rolling-back.md#when-rollback-is-not-the-answer)
has the order of its steps.

## stop

Stops every service and records the stop, so the product stays down across a
reboot and an unattended update until `morzer start`. Containers, networks and
volumes are kept: no flag of `stop` or `start` can remove a volume.

| Flag | Meaning |
| --- | --- |
| `--reason` | Why, in one line of at most 200 characters; shown by `status`, `doctor` and `ls` until `start`. |

While stopped, `apply`, `update`, `rollback`, `restart` and `task run` are refused with
[exit 2](exit-codes.md), the update timer stages without installing, and the
scheduled backup is skipped. `restore` and an explicit `backup` still run.
[Taking a product down for a while](../operating/taking-a-product-down.md) has
the full table.

Refused, with exit 2, before the first `apply`: there is nothing to stop. A stop
killed between recording and stopping is finished with `--resume`.

## start

Applies the current release, then clears the stop. Cleared only once the release
has converged, so a `start` that fails keeps boot and the update timer away until
it succeeds.

It does not install a release staged while the product was stopped; the next
tick of the update timer, or `morzer update`, does. On a product that is not
stopped, `start` is `apply`, and says nothing was stopped.

## restart

```sh
morzer restart <service>...
```

Re-creates the named services from the installed release, forced, then waits
for the release's health checks. A container changed by hand comes back as the
release defines it, and its writable layer does not survive, as with any
re-create `apply` does. Dependencies are converged as `apply` converges them,
not forced: one that is down is started, and one whose container no longer
matches the release is re-created. After an `apply`, every one matches, so
only the named services are replaced. The wait covers the named services
alone, so a dependency that is already unhealthy does not fail the restart,
unless the release makes them wait for it to be healthy
(`condition: service_healthy`).

A `restart` operation in the journal, under the deployment lock. Refused with
[exit 2](exit-codes.md) while the product is stopped, before the first `apply`,
with no service named, and for a service the release does not start, including
one behind an inactive profile; the refusal lists the services it does start.
A service that does not come back healthy fails the restart, and nothing is put
back. It files no attestation: it moves neither a version nor a configuration.

An interrupted restart has no `--resume`. Clear it with
`morzer status --clear-intervention=<id>` and run it again.

To restart everything, use `stop` and `start`.

## status

Shows what is deployed, which services are up, the last backup, the last
operation, and anything needing attention.

| Flag | Meaning |
| --- | --- |
| `--clear-intervention` | Acknowledge an operation that holds the next one back: one flagged `requires-manual-intervention`, one left running by a process that died, or one interrupted past its point of no return. Give it the operation's id, as `--clear-intervention=<id>`; an empty value acknowledges the first one the journal holds. |
| `--watch` | Refresh until interrupted. Needs a terminal. |
| `--interval` | How often `--watch` refreshes. Default `2s`. |

Before the first `apply`, nothing is running, so `status` does not ask the
runtime. It shows `next` instead, with the command that starts the product, or
`morzer update <bundle>` when no release is installed yet. `--json` carries the
same sentence as `next`. While an operation holds the lock there is no `next`.

When the newest backup is older than the installation's `stale_backup_after`,
48 hours unless set, `status` says so among its problems, and `--json` carries
`"backup_overdue": true`, left out otherwise. It is not said where scheduled
backups are skipped, nor on a product stopped since that backup was taken.

While the product is [stopped](#stop), `status` shows `stopped by the operator
since <time>: <reason>` above the services, its stopped services are not drawn
as failures, and `next` names `morzer start`. `--json` carries the stop as a
`stopped` object with `at`, `reason`, `operation_id` and `release`.

An operation that ended in [exit 12](exit-codes.md) keeps surfacing in `status`
and `doctor` until it is cleared explicitly. That is deliberate: the flag exists
to stop an operator proceeding as though nothing happened.

`status` lists, as needing attention, every operation that holds back the next
`apply`, `start` and `update` and the start at boot: one that ended in exit 12,
one left running by a process that died, and one interrupted past its point of
no return. Each says what clears it: its resume where it has one, and,
unless only a resume may end it, `morzer status --clear-intervention=<id>`
naming it. A resume continues the newest operation of its type, so it is
offered for that one only: an older one held beside it, or one a newer
operation of its type finished after, is offered `morzer doctor` and the
named clear, as the refusal of what it holds back says. A signing-key rotation
beside the abandonment of it that did not finish is offered
`rotate-signing-key --abandon`, which ends both. An operation still
running is not listed, a resume included: the deployment lock names the
operation a resume continues, as `resumes` in `lock_held_by`.
`--json` carries them as `needs_attention`, each with `remedy`. The metrics
export's `morzer_operations_needing_attention` and the fleet row's
`health.attention` count the same operations.

### Watching

`--watch` redraws the status on a timer until you press `q`. It takes over the
screen, as [`morzer tui`](../operating/the-console.md) does, and restores what was
there when it exits — there is nothing in a repeatedly-redrawn table worth
keeping in the scrollback.

It observes and never acts. No key restarts a service or clears an
intervention: those take the deployment lock and are journaled, which makes them
commands rather than keystrokes.

A refresh that fails leaves the last good reading on screen with the error
underneath, because a runtime that briefly stops answering is exactly when the
previous reading matters most. Refreshes never overlap: if one is still in
flight when the timer fires, the tick is skipped rather than queued against a
runtime that is already struggling.

It is refused without a terminal, rather than falling back to printing the table
in a loop — a `--watch` left in a unit file would otherwise fill a journal with
thousands of copies of the same output. For scripts, poll `morzer status --json`
instead.

## tui

Opens the console that `morzer` with no command opens at a terminal. It lists
every installation on the machine and their services, releases, backups,
operations, fleet rows and configuration, in seven places, and shows the selected
one's status, services, releases, backups, history, configuration, `doctor` and
sync, each read again on its own and marked with when it was read. Its logs,
`doctor` and the fleet's rows are read only when asked for. Its `doctor`
leaves out the checks that reach the release source, a backup target or the
manager feed, and names them. The fleet view reads the installation's own
targets as `fleet ls` with no target does, and verifies rows against the
roster `--expect` names, its one flag; `--product` or `--config` selects the
installation shown first. See [The console](../operating/the-console.md).

Its reads take no lock and write nothing. From its `Ctrl+P` palette it runs a
backup, a restart of one service, an update to a release the installation holds
or a rollback to one it kept, `release prune`, and `config set` or `config unset` of one
value, after showing the plan of the command's own
`--dry-run --json --verbose`: the command as typed, with the console's `--root`
and `--config` or `--product` and no override flag, and `sudo` in front where
the installation's state needs root the console does not have. Any other
command it offers only to copy, without `--force` or `--confirm`. The console's exit is its own, not the
command's. It needs an interactive terminal:
under `--json`, `--plain`, `CI` or `TERM=dumb` it exits 2 and names the commands
that print the same reports.

## doctor

Read-only diagnostics, with a suggested remedy for every non-ok result. It
checks tool versions against what the release requires, the installation layout,
the secret state, service and health status, disk headroom, and the journal.

Exits [3](exit-codes.md) when any check fails; warnings exit 0.

A release's own [preflight checks](manifest.md#preflight) run last, under
`vendor`, each as `vendor.<name>`. One its vendor declared fatal fails when it
fails, and any other warns. Their messages and remedies are the vendor's words.

`--unattended` is the [scheduled run](../operating/notifications.md#the-scheduled-doctor):
it sends the notification outbox first, then notifies one `doctor.finished`
naming the checks that warn or fail. A run where every check passes notifies
nothing. On a Mac, once the outbox is sent, it exits 7 while the engine does
not answer, and the start at boot runs it once it does; see
[what runs at boot](../explanation/platforms.md#what-runs-at-boot-and-on-schedule). Every run leaves out of `config.operations` the operation holding the
deployment lock while it is running, a resume's included, so a backup in
progress is not reported as unfinished; `config.operations` reports what
`status` lists as needing attention, and its remedy is the one `status` gives
the first it names.

Eleven checks are advisory by design, and warn rather than fail:

| Check | What it means |
| --- | --- |
| `system.units` | A unit this installation should have is missing, switched off, not loaded or failed, or its contents differ from what this manager writes: an older manager's, one a package or a hand edit left. A unit that only differs is rewritten by the next `apply`, or by `morzer stop` again while the product is stopped; the rest by `morzer init --repair --install-units`, which also switches back on a unit somebody switched off. A tree under `--root` gets no units, launchd jobs or scheduled tasks, and the check says so: root, or SYSTEM on Windows, would run a tree somebody else may change, and they are named by the product alone, so they would replace those of the machine's installation of it. |
| `config.drift` | A configuration file on disk differs from what the installed release renders, or is absent. The next `apply`, `update`, `rollback` or `config set` replaces it, and [`config diff`](../operating/changing-configuration.md#a-hand-edit-is-replaced) shows how it differs. A hand edit can be deliberate, so this warns. A file that cannot be read is named and not counted. |
| `runtime.definition` | A service's containers were created from another definition than the installed release declares: the hash Compose labels each container with differs from `docker compose config --hash`. The next `apply` re-creates it, and [`config diff`](../operating/changing-configuration.md#a-service-created-from-another-definition) lists it. A service with no container, an orphan container and a one-off `run` container are not counted. A runtime that cannot be asked is reported as not compared. |
| `notify.outbox` | A notify target has events it did not accept waiting in the [outbox](../operating/notifications.md#delivery): it names the target, how many, and how many were dropped past the bound of 100. `morzer notify flush` sends them once the target answers, as the scheduled `doctor` does. |
| `secrets.rotation` | A secret is older than the `rotation_period` its release declares. That period is the vendor's recommendation, and failing an exit code monitoring watches over a recommendation is how a team learns to ignore it. Secrets with no declared period are not mentioned at all. |
| `secrets.ephemeral-storage` | The directory decrypted secrets are written to is not tmpfs, so they touch disk and are not reliably erasable. A container with no tmpfs mounted is a legitimate way to run this. |
| `release.channel-index` | The followed channel's [signed index](../operating/updating.md#a-channel-that-stops-moving), as the last poll found it: ok with its sequence, release and expiry, and a warning when it has expired, when the channel's tag still serves another release than it names, when the last index found was not accepted, or when the channel publishes one this machine pins no key to check. It reads no registry. Present only on a machine that follows a channel. |
| `release.source-credentials` | A server in [`release source list`](release-commands.md#release-source) names a secret that is not set, so the next fetch from it will be refused. The machine runs meanwhile. Present only when a server is configured. |
| `secrets.sops-hybrid` | Whether this host's sops encrypts to, and decrypts through, a hybrid post-quantum age key: a throwaway key, a two-value document in a private temporary directory, and a check that the header sops wrote names that key alone. `sops --version` is not that evidence. Ok names the version. An installation of X25519 keys needs none of it, so a failed probe warns, naming the step. |
| `runtime.images-local` | Some of the release's **pulled** images are not present locally, so this machine would not come up without network access. Images that travel in the bundle are not counted here — they are either loaded or the deployment is refused, which is `images.bundled` below. See [Installing without a network](../operating/installing-offline.md). |
| `secrets.identity-aside` | A machine identity that [`installation import --lower-floor secrets`](installation-commands.md#lowering-the-secrets-floor) moved aside is still kept, named in the message. Nothing deletes it, since what was encrypted to it before the import still opens with it; remove it once no backup or export you keep needs it. While the import that moved it is unfinished, the remedy is that import's re-run instead. |

`tools.sops`, which `init` checks and `doctor` checks on a machine with no
installation, fails when sops is missing and warns when it is older than
3.13.3, the version hybrid post-quantum age keys are tested with. X25519 keys
work on any sops.

The rotation remedy names the command that will actually work: `secret rotate`
for a secret the release declares a generator for, and `secret set` for one it
does not — pointing at `rotate` there would point at a command that fails.

These checks **fail** rather than warn:

| Check | What it means |
| --- | --- |
| `secrets.env-delivered` | A secret delivered as an [environment variable](manifest.md#env) would not reach its service as the secret: in the configuration the runtime resolves, something sets the variable over the env file, or passes it with no value of its own; or a required secret has no value, and its env file still holds the old one. The message names the service, the variable and the secret, never a value. `apply` and every re-create refuse the same thing before anything starts. |
| `images.bundled` | An image the release marks `from: bundle` is not in the local image store. Fatal, and `apply` refuses on it: a bundled image is deployed under a tag the manager creates, and letting a converge proceed without it would send the deployment to the vendor's registry for whatever that tag pointed at. `morzer release ingest` loads it out of the bundle, with no network. |
| `runtime.declared` | The runtime this installation is fixed to, and whether this manager drives it. Ok reports the name. It fails when they differ — a state file that arrived from a machine running something else, by import or by hand — and that failure is the one with no fix on this machine: the runtime is chosen when the installation is created and never transitions, so the way out is a manager built for it, or a fresh `init` and a `restore`. On a machine with no installation yet, `doctor` instead checks the tools that runtime needs, which is what `init` will want next. |
| `runtime.services` | Fails when the runtime cannot say what is running, which is what a stopped or unreachable Docker daemon looks like: nothing the release runs can be up, and monitoring that watches the exit code has to see it. Fails too when a service is running and its Docker healthcheck says unhealthy: the product is up and broken, which nobody chooses. A stopped service, or a deployment with no containers yet, only warns, because an operator may have stopped it on purpose. While the product is [stopped](#stop) with `morzer stop`, it reports the stop as information, however old, and `runtime.health` does not probe. |
| `runtime.health` | Fails when a health check the release declares does not pass while its services run, an unhealthy one included. With nothing running, or a runtime it cannot ask, it does not probe and only warns, as the service check above already says why. |
| `launchd.identities` | Under launchd, fails while a user or group a service runs as does not exist on the Mac, naming the service. `apply` creates a missing one whose name begins with an underscore. |
| `launchd.programs` | Under launchd, fails while a payload a service runs is not unpacked, a program copy an installed service runs is gone, or another user could replace either: the store, or a directory above it, owned by neither root nor the manager, or writable by its group or by everyone without the sticky bit. `apply` puts a missing one back. |
| `launchd.held` | Under launchd, warns for a service whose label is disabled while the installation is not stopped: someone ran `launchctl disable`, and `apply` leaves it as they left it. Ok while `morzer stop` holds the installation. |
| `scm.programs` | Under scm, fails while a payload a service runs is not unpacked, or a program copy or a copy of `morzer.exe` an installed service runs is gone. Who could replace them is the machine tree's check, which every elevated command runs first. `apply` puts a missing one back. |
| `scm.accounts` | Under scm, fails while the installation's group `Morzer.<installation>` is gone, or the account of a service that runs as its own account is not in it: that service then reads no secret that names no service. A LocalSystem service joins no group, and an installation of LocalSystem services alone needs none. `apply`, or `start` while the installation is stopped, makes the group again and puts each account back; a group of the name morzer did not create is named as `apply` refuses it. |
| `scm.held` | Under scm, warns for a service whose start type is disabled while the installation is not stopped, and whose name in Services is not `Morzer.<installation>.<service> (stopped by morzer)`: someone disabled it in Services or with `sc config`, and `apply` leaves it as they left it. Ok while `morzer stop` holds the installation. |
| `system.platform` | Fails when the installed release is not made for this operating system: its [`requirements.platforms`](manifest.md#platforms) leaves it out. A Linux installation's state restored on a Mac is how it happens. `apply` refuses on it too. |
| `system.boot-steps` | The applied release's [boot steps](manifest.md#boot) under this selection, on Linux. Fails while a step with `on_failure: hold-services` failed at this boot, since the services stay down until it is [restarted or reset](manifest.md#holding-the-services) and the boot job runs again. Warns for a step whose unit is missing, disabled, or differs from what the applied release renders, and for a step unit no declared step wants, which `init --repair --install-units` puts right; for a `continue` step that failed at this boot, whose journal says why (`journalctl -b -u <unit>`); for a step that has not run at this boot, which runs at the next, unless `morzer stop` skipped it; for a `before-network` step where the kernel command line or the initrd's modules say the initrd brings up the network before it; and where the machine manages no units, so no step is installed. Each line about a declared step names the step, its stage and its unit; one about a unit no step wants names the unit, and on a machine that manages no units the line names the steps. A tree under `--root` gets no units, so it runs none of the release's steps: the check says so, naming them, and passes. |
| `secrets.migration` | Fails while a [migration of the secret state](secret-commands.md#secret-recipients-migrate) stopped once its commit began, naming `--resume`: every write of the secret state refuses until it finishes. Warns while the old identity and state are kept as `.previous`, naming `--finish`, or `morzer backup` first when no backup taken since the migration carries the installation export, and naming what failed when the backups cannot be listed. Once they are gone, ok says how many retained backups predate the migration, which the new keys do not open. After an [import that lowered the floor](installation-commands.md#lowering-the-secrets-floor), it warns while the `.previous` files remain and names their removal by hand, since `--finish` needs a migration the installation records. |
| `manager.binary` | Fails when the installed units run a manager binary another user could replace: the units run it as root, so whoever can swap it gets root at the next timer tick. The binary, and every directory and link on the way to it, must be owned by root and writable by no group or other user. Every command a unit runs counts: those in its file and its drop-ins, and those systemd reports for it. Units it cannot read fail it too. The remedy installs the manager into `/usr/local/bin` for root and runs `init --repair` with it. |

### What protects what

Five checks under `crypto` say what protects each purpose of the
installation: the keys it uses, their suites, and what verified them. They
read local state alone, so the console runs them too. Each message holds the
columns in this order, separated by `;`:

- `configured`: the mode the purpose is held to. It reads
  `compatible (no crypto section)`, or `compatible (compiled in)` for
  `crypto.manager`, since no setting chooses a mode yet. On `crypto.secrets` it
  reads `hybrid` once
  [`secret recipients migrate`](secret-commands.md#secret-recipients-migrate)
  has run. `compatible` requires
  no evidence, so `unknown` in the columns after it is not a problem.
- `found`: how many keys, and each key's suite. For the secret state, how many
  recipients of each kind, and their suite (`age-x25519` or
  `age-mlkem768x25519`). For the others, each key's suite (`minisign-ed25519`,
  `mldsa65` or `mldsa87`) and its id. A key this manager cannot parse is
  counted as `unknown`. Never a whole key.
- `verified`: what checked the keys, when anything recorded it.
- `recovery proved`, on `crypto.secrets` alone: when the migration proved the
  recovery keys, or `not recorded` for an installation that has not migrated.

| Check | Found | Verified |
| --- | --- | --- |
| `crypto.secrets` | The recipients in the secret state's header, by [kind](secret-commands.md#secret-recipients) and suite | What `secrets.sops-hybrid` found in the same run: the sops version that round-trips a hybrid key, or the step that failed |
| `crypto.release` | The keys [`release trust`](release-commands.md#release-trust) lists, `policy.signing_keys` | The signature the release record says was checked when the installed release was staged. A suite the record cannot hold reads `not recorded` |
| `crypto.manager` | The keys this binary verifies a `self-update` against | `unknown`: each self-update checks them, and nothing records it |
| `crypto.machine` | `signing.public_key` in state, the key this machine signs with, and `signing.pq_key`, its ML-DSA-65 key | `unknown` |
| `crypto.authority` | [`sync.authority`](parameters.md#installation-settings-are-not-parameters) | The applied document, when the key pinned now signed it |

Each is ok, except that `crypto.secrets` warns while the recipients are of
more than one suite. sops writes such a file without complaint, and it then
opens through its X25519 keys alone, so the hybrid keys beside them protect
nothing. The remedy is to keep keys of one suite, with
[`secret recipients remove`](secret-commands.md#secret-recipients-remove).

Configured `hybrid`, `crypto.secrets` requires its evidence. It fails while
any recipient is not `age-mlkem768x25519`, or while `secrets.sops-hybrid`
failed. It warns while the recipients cannot be read, or while nothing probed
sops in the run. It is ok only for hybrid recipients and a probe that passed.

### On a Mac

A Mac adds these checks, for what is weaker there (see
[Platforms](../explanation/platforms.md)):

| Check | What it means |
| --- | --- |
| `network.routing` | Says, on every run, that no container can route the Mac's traffic: a container's network is its engine VM's. It never fails or warns; see [Nothing routes the Mac](../explanation/platforms.md#nothing-routes-the-mac). |
| `secrets.disk-encryption` | Fails while FileVault is off, or warns once [`secrets.allow_unencrypted_disk`](parameters.md#installation-settings-are-not-parameters) is set: the age identity, and any decrypted secret, is readable by anyone with the disk. If the disk left your hands while it was off, rotate the identity and every secret. |
| `storage.run-directory` | Fails while an account other than root can write `/var/run`, where the run directory sits. Such an account could move the run directory aside and redirect where root writes decrypted secrets. `/var/run` is writable by its group, so take the accounts it names out of that group. |
| `runtime.cli` | Under Compose, says which `docker` CLI root runs: a copy of Docker Desktop's, signed by Docker, or one on `PATH` that only root can replace. Fails while root has neither to run. Warns when the docker config root reads names a credential helper someone else could replace: the manager leaves it out, and `docker login` run as root with that config stores the credential where the manager reads it. `sudo` keeps `HOME`, so that config is the one in your home directory, and the remedy names it and the `--config` to log in with. |
| `runtime.engine-version` | Under Compose, warns when Docker Desktop is a release the acceptance run of this manager did not pass on. Nothing to change if it works: how it shares the Mac's files is the part of it least pinned by documentation. |
| `runtime.file-sharing` | Fails while a container cannot list each managed directory and write the data directory, which is what `/opt` missing from Docker Desktop's file sharing looks like. `apply` runs it too, before it starts anything. It runs `sh`, `ls`, `mktemp` and `rm` in the [volume helper image](../operating/backups.md#the-helper-image), and warns when it cannot run. |
| `secrets.owner` | Warns while the release declares an `owner` for a secret: on a Mac every container that mounts it can read it. |

`secrets.ephemeral-storage`, above, warns on every run there, since a Mac has
no tmpfs. `system.units` reads launchd's jobs, which only root can. It warns
while the start at boot is held after an exit 12, until `sudo morzer apply`
succeeds, and while a schedule is not loaded, which then runs at no time
before the next boot.

### On Windows

Windows answers these checks its own way:

| Check | What it means |
| --- | --- |
| `secrets.disk-encryption` | Fails while BitLocker does not protect the volume that holds the run directory and the age identity, or warns once [`secrets.allow_unencrypted_disk`](parameters.md#installation-settings-are-not-parameters) is set. Windows Home and Pro encrypt `C:` during setup but leave it with no key protector, which BitLocker reports as off. The remedy names the three PowerShell commands that turn it on: `Enable-BitLocker -MountPoint C: -TpmProtector`, `Add-BitLockerKeyProtector -MountPoint C: -RecoveryPasswordProtector`, keeping the recovery password off the machine, and `Resume-BitLocker -MountPoint C:`. A data volume cannot take a TPM protector, so for one the remedy names `Enable-BitLocker -MountPoint D: -RecoveryPasswordProtector` and `Enable-BitLockerAutoUnlock -MountPoint D:`. A run directory or age identity on a volume mounted in a folder fails, since BitLocker is asked about drive letters. |
| `secrets.identity` | Compares the machine key's access list with the one `init` writes, SYSTEM and Administrators its only readers, where Linux compares its mode. Warns while it differs, or cannot be read. |
| `secrets.owner` | Warns while the release declares an `owner` for a secret: a uid names no account on Windows, so a rendered secret is readable by SYSTEM and Administrators. |
| `storage.directories` | Compares each managed folder's access list with the one `init` writes for its mode, where Linux compares the mode. `init --repair` writes it again. |
| `system.os` | Names the Windows edition, version and build. Warns below Windows 10 1809 or Windows Server 2019 (build 17763). The release's `os` list names Linux distributions and is not compared. |
| `system.units` | Reads the installation's scheduled tasks, in Task Scheduler's folder `\Morzer\<installation>\`, which only an administrator can. It says on every run what they do without: each schedule runs at the time it names, with no spread, and a task has no time limit and no order after the start at boot. It warns while the start at boot is held after an exit 12, until `morzer apply` run as administrator succeeds. |

`secrets.ephemeral-storage`, above, warns on every run there too, since Windows
has no memory-backed file system, and says there is nothing to mount. The
other checks above answer as they do on Linux. `system.linger` and
`runtime.engine-scope` are not run, as for a system installation on Linux,
and neither is `system.boot-steps`, since boot steps run on Linux alone.

### For your own installation

An installation of a user other than root, in their own tree (see
[Running as your own user](../operating/running-as-your-own-user.md)), adds
these. `manager.binary` holds the binary its units run to the same rule, with
that user in root's place.

| Check | What it means |
| --- | --- |
| `runtime.engine-scope` | Fails while the Docker daemon is not the user's own: `docker info` lists no `name=rootless`. On the system's daemon, the installation and a system one of the same product would share a Compose project. `init`, every command that changes the installation, and `exec` refuse there too. Warns when the daemon cannot be asked. |
| `system.linger` | Warns while the account does not linger, so its units stop at logout and do not start at boot. The remedy is `sudo loginctl enable-linger <user>`. |
| `runtime.tool-floor` | Fails while a tool of the installation's runtime is missing or older than the runtime can drive: Podman before 5.3, for the quadlet runtime. `init`, every command that changes the installation, and `exec` refuse a tool that is too old. A missing one is left to the commands that run it. |
| `network.unprivileged-ports` | Warns while the release publishes a port below `net.ipv4.ip_unprivileged_port_start`, which an engine without `CAP_NET_BIND_SERVICE` cannot bind. |

## history

Lists the operations the installation ran, newest first: every `apply`,
`update`, `rollback`, `backup`, `restore`, `task run` and the rest, with its
status, when it started, what it did to the installed release and how long it
took. A dry run is listed as one. It reads the operation journal and its
archive and nothing else, so it answers when the Docker daemon is down, and it
takes no lock. The journal keeps every operation but the finished facts runs
past [`retention.operations`](parameters.md), which it moves to its
[archive](../explanation/the-step-engine.md): a listing cut at `--limit` reads
the journal alone, and `--limit 0` lists the archived runs too, without their
steps.

| Flag | Meaning |
| --- | --- |
| `--limit` | List at most this many operations. Default `20`; `0` lists them all. |

`morzer history <operation-id>` shows one operation: its steps with their
status and duration, the flags it ran with, and its error with the hint. The id
is the one `status` names as the last operation, and Tab completes the ones in
the journal. An archived operation is shown whole too, read from the one
archive file its ID's month names.

`--json` carries the journal's own records, as `operations` with `total`, the
number of operations in the journal, and in its archive under `--limit 0`, or
as the one record when an id is given:

```bash
morzer history --limit 0 --json | jq -r '.data.operations[] | select(.status != "succeeded") | .id'
```

An id neither the journal nor its archive holds exits [2](exit-codes.md).

## logs

Streams the deployment's logs, resolving the Compose project, its files and its
environment. Scoped to the project rather than to the manifest's service list,
so a sidecar the vendor's Compose file starts is included.

| Flag | Meaning |
| --- | --- |
| `--follow`, `-f` | Keep the stream open. Ctrl-C exits 0. |
| `--tail` | Lines of history before following. Default `100`; `0` is the whole retained backlog, which is also the default with `--follow`. |
| `--since` | A duration back from now (`10m`, `2h`) or an RFC 3339 instant **with a zone**. A timestamp with no zone is refused rather than assumed local. |
| `--no-redact` | Do not scrub this installation's secret values. Prints a warning to stderr. |
| `--rotate` | Read nothing, and rotate each service's log past its bound instead, under a runtime that keeps the logs itself: [launchd](manifest.md#launchd), whose hourly job runs it. Takes no services and none of the other flags. Refused under Compose and Podman, whose engine keeps the logs. |

Takes no lock: reading logs must never queue behind an update, since during one
is when they are most wanted. Nothing is stored or shipped, and only `--rotate`
rotates.

A stream the runtime could not produce — the Docker daemon is down, or a named
service does not exist — exits 7 with the runtime's own reason, rather than 0
having printed nothing. Under [launchd](manifest.md#launchd), whose lines
carry no time, `--since` and `--json` are refused.

Secret values are scrubbed by default, holding bytes to a line boundary so a
value split across two reads is still caught, and dropping any line over 64 KiB
rather than passing it through unmatched. It is best effort — a value the
service *derived* from a secret is beyond any redactor. See
[Looking inside](../operating/looking-inside.md#redaction-and-what-it-cannot-do).

`--json` is the one exception to the [single-envelope
contract](output-modes.md#the-one-streaming-exception): one object per line, no
envelope, and the exit code is what says whether the stream ended cleanly.

## ps

The service table `status` draws, on its own: what is running, whether it is
healthy, which image, and the runtime's own sentence about it. No flags, no
lock, and nothing changed.

The container column is never dropped on a narrow terminal — it is the only
thing that tells two replicas of one service apart.

## stats

One sample of CPU, memory and I/O, one row per container.

| Flag | Meaning |
| --- | --- |
| `--watch` | Re-sample until interrupted. Refused with `--json`. |
| `--interval` | How often `--watch` re-samples. Default `2s`, floor `1s`. |

Never an aggregate per service: a scaled service is several containers, and one
row under the service's name would be one replica's numbers wearing the whole
service's label. The total line covers CPU and memory, which add, and not the
memory limit, which does not; `--json` emits the rows and no total.

A `-` in a column — `null` under `--json` — is a figure this host does not
account for, which is what a rootless daemon reports for block I/O. It is not a
zero, because a container that has written nothing reports one of those.

At a terminal `--watch` redraws; elsewhere it appends a block per sample, unlike
[`status --watch`](#watching), which is refused without a terminal. A sequence
of samples is a time series worth keeping; a redrawn status table is not.

A runtime that cannot report statistics refuses by name with
[exit 7](exit-codes.md) rather than returning an empty table, which would be
indistinguishable from an idle deployment.

## metrics

```sh
morzer metrics
morzer metrics --textfile /var/lib/prometheus/node-exporter
```

Prints what `status` knows in the Prometheus text format: the release, the
services and their health, the stop, the operations that need a human, the last
outcome of each kind of operation, the last backup and a staged update. It reads
and changes nothing. Every series carries a `product` label, and no label
carries free text.

`--textfile <dir>` is what the metrics timer runs every minute once
[`metrics.textfile`](parameters.md#changing-one-after-install) is set: it writes
`morzer-status-<product>.prom` into that directory, atomically and with mode
0644. The directory travels in the unit so that a state that will not load can
still be reported. A run whose directory is no longer the setting's, from a unit
or a run older than a change, removes its file there instead. To write
somewhere else, print and redirect. A state that will not load is reported as `morzer_up 0` and exits 0,
since that is the answer; a directory it cannot write is an error. See
[monitoring with Prometheus](../operating/monitoring-with-prometheus.md) for
the metrics and example alerts.

| Flag | Meaning |
| --- | --- |
| `--textfile` | Write into this directory, which must be `metrics.textfile`'s, instead of printing. |

## exec

```sh
morzer exec [-i] <service> -- <command> [args...]
```

Runs one command inside a running container of the named service and propagates
its exit code, so a failed command fails the invocation. Everything after `--`
is the container's command line and nothing else; the terminator is required.

The command's output is printed when it ends, its stdout on stdout and its
stderr on stderr, unchanged. The first 256 KiB of each is kept, so a longer
output is cut; a warning on stderr after it says so, and with `--json`
`truncated` is true. The exit code is still the command's own, so `exec`
cannot carry a dump larger than that.

Without `-i` there is no TTY and no stdin, so a command that prompts waits for an
answer nobody can give. There is no `--user` and no shortcut for running as
root.

| Flag | Meaning |
| --- | --- |
| `-i`, `--interactive` | Give the command this terminal's stdin, and a TTY when stdin and stdout are both terminals, for as long as it runs. |

With `-i` the command's streams are the terminal's own: nothing is buffered or
cut, and no timeout applies. Ctrl-C belongs to the command. Without a TTY it ends
the session. With one, `compose` holds the terminal in raw mode, so Ctrl-C reaches
the container's terminal and interrupts the command there, as it would at a
terminal inside it. `morzer` leaves Ctrl-Z to the shell rather than catching it,
so a session without a TTY is suspended as any foreground job is. A `SIGTERM`
sent to `morzer` ends the session too when its output is not a terminal. At a
terminal Docker does not pass it on, so unless the command ends first, `morzer`
kills `docker` after 10 seconds, and the command can still be running in the
container. The command is still named after `--`, there is
no `--json`, and the journal records the session with `interactive: true`, the
argv scrubbed as for any `exec`, and none of what passed through it.

A service that is not running is refused by name, with the state it is in, and
exit 7. A scaled service is refused only when none of its instances is running,
because Compose runs the command in one that is. A command that fails because
its service stopped or its containers were removed is refused too: a failed
command is checked against the service's state again, after whatever it
printed, so the runtime's own failure is not passed off as the command's exit
code. A command that succeeded is not checked, and a state that cannot be read
leaves the command's exit code as it was.

Journaled with its type, service, argv and exit code — and never its output. The
argv is redacted with this installation's known secret values first, because a
password in an argv is the ordinary case; when those values cannot be loaded at
all the record keeps everything else and carries `argv_omitted` saying why,
rather than writing down a command line it could not scrub. A credential the
manager has never
been told about is beyond that; see
[Looking inside](../operating/looking-inside.md#it-is-written-down).

## task

```sh
morzer task list
morzer task run <task> [--input <name>=<path>]... [-- args...]
```

Runs a command the release declares under
[`tasks`](manifest.md#tasks): a one-shot container of a release service, with the
task's command, through the image's entrypoint. Where [`exec`](#exec) runs a
command the operator writes, a task is one the vendor wrote and named, and says
which machines it may run on.

`task list` shows each task's service, the machine modes it allows, whether this
machine is one of them, whether it takes arguments, the inputs it needs, and its
description.

`task run` is an operation, `task`. It takes the deployment lock, is refused
while an earlier operation needs attention, and is journalled, attested and
reported to the notify targets like a converge:

1. the task's [inputs](manifest.md#inputs), when it declares any, are copied
   for the run;
2. secrets and configuration are rendered as `apply` renders them, so a task
   after a reboot finds the files its service mounts;
3. the task's container runs to completion. The services it depends on are
   started first, so a task runs whether or not the deployment is up.

Refused before anything runs, and journalled as nothing:

- a task the release does not declare, naming the ones it does;
- arguments to a task whose release does not declare `args: true` for it;
- a task whose `modes` do not include this machine's. `--force` does not override
  it;
- `--resume`. Running a task's command again is not the same as running it once,
  and whether that is safe is the vendor's to say;
- an `--input` the task does not declare, a declared input not given, a name
  given twice, a path that is not a regular file once symlinks are followed (a
  directory, a named pipe, a device), and a file larger than the input's
  `max_size`, all with exit 2;
- inputs that do not fit in the free space under the manager's directory, with
  64 MiB kept back.

A service the release's runtime configuration does not define is refused before
the container starts, rather than reported through an exit code that would pass
for the task's own.

The task's output is printed only when asked. `--output` prints it when the task
finishes: its stdout on stdout, so a report can be piped to a file
(`morzer task run report --output > report.txt`), and its stderr on stderr. It is
kept line by line and printed ending in a newline. As with `exec`, the first
256 KiB of each is kept, so a longer report is cut, and a warning on stderr after
it says so; with `--json`, `truncated` is true and both streams are in the
envelope whatever the flags. From Compose 2.36 on, Compose's own progress for
the services the task starts first is not part of it. The live view tails it
while it runs, and `--verbose` prints it as it arrives. Quadlet and launchd
read it back only once the task ends, so under them `--verbose` prints none of
it. Without `--output`, a task that fails shows the last 10 lines of its
stderr unless `--verbose` printed them, and one that succeeds shows nothing of
its own. A task that runs out of time fails the same way, with what it printed
until then, and has no exit code of its own: `--json` gives `exit_code` as
`null`. The invocation exits with the
task's own exit code. A non-zero exit fails the operation: it is `failed`, with
nothing rolled back and nothing flagged, since the task's effects are the
vendor's. Its error names the exit code and quotes none of the output, which the
journal does not keep. A task that runs out of time has no exit code, and the
invocation exits with the manager's own for the timeout.

A task killed mid-run, by the kernel's out-of-memory killer or by systemd once a
stop has timed out, leaves its record `running`, and that record holds back
every later operation. The manager's own [facts](desired-state.md#facts) run is
let go by itself: the next operation that takes the deployment lock records it
as `interrupted` and prints a warning naming it, if the lock shows that the
process running it has exited: its PID is no longer running, or a later process
now has it. A PID that is still running keeps the record, unless its start time
shows a later process, and so does a holder on another host.

Any other task keeps its record until you clear it with
`morzer status --clear-intervention=<id>`, which records it as `failed`. The task's
container belongs to the runtime and is not stopped with the manager, so a
restore or a reindex may still be running: check that it has exited first. An
`apply`, `update`, `restore` or sync converge killed midway is still resumed or
cleared by hand.

To make a kill less likely, the system units that run
operations (the product's unit and the backup, update, fleet and sync services)
set `OOMScoreAdjust=-500`, the score dockerd runs with. An installation's units
pick this up the next time `apply` or `start` rewrites them; nothing is
restarted.

Not an interactive session: there is no TTY and no stdin. `--dry-run` lists the
steps and the command the task would run. The arguments in that command are
scrubbed, as they are in the journal, and left out when they cannot be.

The journal keeps the task's name, its service and the arguments, with this
installation's known secret values scrubbed first, and never the output. When
those values cannot be loaded the record carries `args_omitted` saying why, as
[`exec`](#exec)'s does.

The arguments are passed on the `docker compose run` command line, which other
users on the machine can read while the task runs, so they are not the place for
a credential.

### Passing a file

```sh
morzer task run restore --input snapshot=./catalog-snapshot.jsonl
```

Each `--input` is copied into `/var/lib/<product>/manager/inputs/<operation-id>/`
before the task runs. That directory is readable only by root, and the copy is
removed when the operation ends, whether the task succeeded or not. The copy is
hashed as it is made, and it stops at the input's `max_size` and at the free
space, so a file that grows after it was checked is refused. The task reads the
copy read-only at `/morzer/inputs/<name>`: exactly the bytes whose digest is
recorded, whatever happens to your file meanwhile.

The journal records each input as `input.<name>`, its size and sha256, and never
its content or your path. The operation's [attestation](attestations.md) lists
the same. `--dry-run` checks the inputs and copies nothing. A task killed
mid-run leaves its copy behind: `doctor` reports it as `tasks.staged-inputs`,
and the next `task run`, with inputs or without, removes it.

An installation under a root whose path contains `:` cannot be given inputs:
Compose's `--volume` splits on it, so the run is refused rather than mounting
the wrong path.

## backup

Coordinates the release's backup hook, wraps the result in a self-describing
manifest, and verifies the checksums by re-reading what was written.

| Flag | Meaning |
| --- | --- |
| `--component` | Limit the backup to these components: `database`, `files`, `config`, `export`, `manifest`, `volumes`. |
| `--reason` | Why this backup was taken; recorded in its manifest. Default `manual`. |
| `--no-verify` | Skip re-reading the backup to check its checksums. |
| `--no-prune` | Skip applying the retention policy afterwards. |
| `--no-push` | Do not copy the backup to the configured targets; it stays only on this machine. |
| `--no-prune-remote` | Skip applying the retention policy on the targets. |
| `--unattended` | The backup timer's run, which the timer's unit passes. Skipped, exit 0, while the product is [stopped](#stop). On a Mac it exits 7 while the engine does not answer, and the start at boot runs it once it does; see [what runs at boot](../explanation/platforms.md#what-runs-at-boot-and-on-schedule). |

### backup list

Lists backups, newest first: each one's id, when it was taken, its size as
stored, and in a last column, `logical`, its size before compression. `logical`
is empty for a backup taken before
backups were compressed, and is the first column dropped on a narrow terminal.
Under `--json`, each backup's `size` is the stored size and `logical_size` the
size before compression, absent where `logical` is empty.

| Flag | Meaning |
| --- | --- |
| `--remote` | List what is on the configured backup targets instead. |
| `--target` | List one target by URL, whether or not this installation configures it. |
| `--credentials-file` | YAML file holding the credentials of the target `--target` names, for a machine whose secret state is not readable yet. |
| `--installation` | Read one installation's backups, on a machine with no installation. On a machine with one, it can only name that one. See [several installations on one target](backup-targets.md#several-installations-on-one-target). |
| `--prefix-only` | Read `--target` only under the installation's prefix, for a credential limited to it. It narrows a configured target too; without it, a configured target is read as it was added. See [a credential limited to one installation](backup-targets.md#a-credential-limited-to-one-installation). |
| `--proxy` | Reach `--target` through this proxy (`socks5h://`, `socks5://`, `http://` or `https://`). Repeat it for fallbacks, tried in order; the target is never connected to directly. For a configured target, these replace its own proxies and its stored credentials still apply; without `--proxy`, it goes through its own. See [reaching a target through a proxy](backup-targets.md#reaching-a-target-through-a-proxy). |
| `--proxy-credentials` | The secret holding `user:password` for the `--proxy` at the same position. Repeat once per `--proxy`, empty for none. |
| `--proxy-credentials-file` | Or a file holding `user:password` for the `--proxy` at the same position, read as `--credentials-file` is, for a machine whose secret state is not readable: a `/proc/self/fd/N` path keeps it off the command line. Repeat once per `--proxy`, an empty file for none; not beside `--proxy-credentials`. |

### backup inspect

Shows one of this machine's backups. Takes a backup id; the most recent when
omitted.

```sh
morzer backup inspect
morzer backup inspect 20261206T030000Z
```

It opens by naming the backup, the installation, when it was taken, the release
and the manifest schema. Then one row per component: its path in the
backup, the size it is stored at, the size it holds before compression, how it
was compressed, and for a volume, which one and whether it was captured cold or
hot. Then what the backup did not capture, and why. A component that is not
compressed has no size before compression to show.

It reads only the backup's manifest, so it needs no key, and checks nothing:
`backup verify` is what finds a damaged backup. With `--json`, it prints the
manifest. A backup on a target is shown by `backup list --remote --json`, which
prints each one's manifest.

### backup target

Manages where backups are kept besides this machine. See
[backup target URLs](backup-targets.md).

`morzer backup target add <url>` records a target, checking it answers first.
`morzer backup target set <url>` changes the proxies of one and keeps the rest
it was added with, checking it answers through them first.
`morzer backup target list` shows them and whether each is reachable.
`morzer backup target remove <url>` stops using one and deletes nothing that is
already there.

| Flag | Meaning |
| --- | --- |
| `--credentials` | Name of a secret holding this target's credential document. |
| `--prefix-only` | Never read the target's root, only this installation's prefix, for a credential limited to it. The backups an older manager left at the root are then not read or pruned. See [a credential limited to one installation](backup-targets.md#a-credential-limited-to-one-installation). |
| `--proxy` | Send every request to the target through this proxy (`socks5h://`, `socks5://`, `http://` or `https://`), never directly. Repeat it for fallbacks, tried in order. The endpoint must use TLS. See [reaching a target through a proxy](backup-targets.md#reaching-a-target-through-a-proxy). |
| `--proxy-credentials` | The secret holding `user:password` for the `--proxy` at the same position. Repeat once per `--proxy`, empty for none. |
| `--no-proxy` | `set` only: forget the target's proxies and their logins. It is then reached as a target added without `--proxy` is, which follows `HTTPS_PROXY` and `NO_PROXY`. Not beside `--proxy`. See [changing a target's proxies](backup-targets.md#changing-a-targets-proxies). |

### backup push

Copies an existing backup to every configured target, verifying it again first.
Takes a backup id; the most recent when omitted.

This is the retry for a push that failed. A backup whose push failed is still on
this machine, verified and correct — what failed was the network or the medium,
and the remedy should not be taking another backup.

### backup fetch

Copies a backup down from a target into this machine's backup store, and
verifies it. Takes a backup id; the newest on the target when omitted.

On a machine with an installation, only that installation's backups are
candidates. On one with none, a target holding several installations' backups
needs `--installation`, or an id only one of them holds.

Restoring is a separate command on purpose: a backup that has come back from a
bucket is one you should be able to look at before it overwrites a database.

| Flag | Meaning |
| --- | --- |
| `--target` | Target URL to fetch from; the installation's targets when omitted. |
| `--credentials-file` | YAML file holding the credentials of the target `--target` names, for a machine whose secret state is not readable yet. |
| `--installation` | Read one installation's backups, on a machine with no installation. On a machine with one, it can only name that one. See [several installations on one target](backup-targets.md#several-installations-on-one-target). |
| `--prefix-only` | Read `--target` only under the installation's prefix, for a credential limited to it. It narrows a configured target too; without it, a configured target is read as it was added. See [a credential limited to one installation](backup-targets.md#a-credential-limited-to-one-installation). |
| `--proxy` | Reach `--target` through this proxy (`socks5h://`, `socks5://`, `http://` or `https://`). Repeat it for fallbacks, tried in order; the target is never connected to directly. For a configured target, these replace its own proxies and its stored credentials still apply; without `--proxy`, it goes through its own. See [reaching a target through a proxy](backup-targets.md#reaching-a-target-through-a-proxy). |
| `--proxy-credentials` | The secret holding `user:password` for the `--proxy` at the same position. Repeat once per `--proxy`, empty for none. |
| `--proxy-credentials-file` | Or a file holding `user:password` for the `--proxy` at the same position, read as `--credentials-file` is, for a machine whose secret state is not readable: a `/proc/self/fd/N` path keeps it off the command line. Repeat once per `--proxy`, an empty file for none; not beside `--proxy-credentials`. |

### backup verify

Re-reads a backup and checks its checksums. Takes a backup id; locally, the most
recent backup when omitted.

```sh
morzer backup verify 01J8ZP...
morzer backup verify --remote
```

With `--remote` it checks the copy on the configured targets instead, streaming
each component through a checksum and keeping nothing. A full transfer, and the
only thing that notices rot on a target.

Omitting the id means something different in each mode: locally it verifies the
most recent backup, and with `--remote` it verifies **every** backup of this
installation on every configured target, which is what a scheduled check wants.
On a machine with no installation, it verifies every installation's backups on
the target it is given, unless `--installation` names one.

| Flag | Meaning |
| --- | --- |
| `--remote` | Check the copy on the configured backup targets; a full transfer. |
| `--target` | Verify on one target by URL, whether or not this installation configures it. |
| `--credentials-file` | YAML file holding the credentials of the target `--target` names, for a machine whose secret state is not readable yet. |
| `--installation` | Read one installation's backups, on a machine with no installation. On a machine with one, it can only name that one. See [several installations on one target](backup-targets.md#several-installations-on-one-target). |
| `--prefix-only` | Read `--target` only under the installation's prefix, for a credential limited to it. It narrows a configured target too; without it, a configured target is read as it was added. See [a credential limited to one installation](backup-targets.md#a-credential-limited-to-one-installation). |
| `--proxy` | Reach `--target` through this proxy (`socks5h://`, `socks5://`, `http://` or `https://`). Repeat it for fallbacks, tried in order; the target is never connected to directly. For a configured target, these replace its own proxies and its stored credentials still apply; without `--proxy`, it goes through its own. See [reaching a target through a proxy](backup-targets.md#reaching-a-target-through-a-proxy). |
| `--proxy-credentials` | The secret holding `user:password` for the `--proxy` at the same position. Repeat once per `--proxy`, empty for none. |
| `--proxy-credentials-file` | Or a file holding `user:password` for the `--proxy` at the same position, read as `--credentials-file` is, for a machine whose secret state is not readable: a `/proc/self/fd/N` path keeps it off the command line. Repeat once per `--proxy`, an empty file for none; not beside `--proxy-credentials`. |

## restore

Restores from a backup.

Destructive: it requires `--force` **and** `--confirm <installation-id>`, typed
out. A restore that could be triggered by one mistyped command is a restore
waiting to destroy a production database.

| Flag | Meaning |
| --- | --- |
| `--backup` | Backup id. The most recent when omitted. |
| `--component` | Limit the restore to these components: `database`, `files`, `config`, `manifest`, `volumes`. `secrets`, a retired component, is still accepted for older backups. |
| `--confirm` | The installation id, typed to confirm a destructive restore; `morzer ls` shows it. |
| `--identity` | An age identity that can decrypt the backup; this machine's own key by default. |
| `--allow-cross-installation` | Restore a backup that belongs to a different installation. |

`--allow-cross-installation` is separate from `--force` because `--force` is
already required for every restore: using it for both would mean the
cross-installation guard was only ever checked after the one thing that disabled
it. Restoring another deployment's data is a distinct decision and gets its own
answer.

If the machine is a rebuild of the one the backup came from,
[`installation import`](installation-commands.md#installation-import) is the
right answer instead — it restores the original id, so the guard never fires.

Restore declares that it requires manual intervention on failure: a half-restored
database is a state no automatic action can repair, so a failure here exits
[12](exit-codes.md) rather than pretending compensation succeeded.

A backup with no `database`, `files` or `volumes` in it, as a release that
[keeps no data](manifest.md#a-product-that-keeps-no-data) takes, is not
restored: the command says it holds no product data and exits 0 before stopping
anything.

A backup holding a `database` or `files` is refused, before stopping anything,
when the installed release declares no `restore` operation to put them back.
`--component volumes` restores the volumes alone, and a backup with no volumes
is refused under such a release whatever `--component` names. Refused before
stopping anything too: a `--component` that puts back nothing of the backup,
such as `volumes` out of a backup with none or `config` alone, naming what the
backup holds; another installation's backup without
`--allow-cross-installation`, and a key, the one `--identity` names or this
machine's own, that is not a recipient of what the restore reads.

`--resume` finishes an interrupted restore from the step that was cut off, with
the backup and the components it was started with: `--backup`, `--component`
and `--allow-cross-installation` are refused beside it, and `--force` and
`--confirm` are asked again. It writes the volumes again if they were being
written, and runs the release's restore hook again if it stopped there and the
release declares the hook [`restartable`](manifest.md#operations). It is refused
if it stopped at a restore hook the release does not declare restartable, or if
anything but a backup has run since. See
[resuming an interrupted restore](../operating/backups.md#resuming-an-interrupted-restore).

## notify

### notify target

Manages the webhooks this deployment reports to. See
[notifications](../operating/notifications.md) for what is sent.

`morzer notify target add [url]` records a target. It checks what the target
names before recording it, and sends nothing: an `https` URL with no password
in it, and any secret it reads, set and well formed. `morzer notify target list`
shows them, naming a URL kept in a secret by its secret.
`morzer notify target remove <url|name>` stops reporting to one, and deletes
what the outbox held for it. The first target added installs the
[doctor timer](../operating/notifications.md#the-scheduled-doctor) unless
`doctor.scheduled` is off, and removing the last removes it, unless a
[metrics export](../operating/monitoring-with-prometheus.md) keeps it.

| Flag | Meaning |
| --- | --- |
| `--name` | What diagnostics call the target. Required with `--url-secret`. |
| `--url-secret` | Name of a secret holding the whole URL, in place of `[url]`, for services where the URL is the credential. |
| `--credentials` | Name of a secret holding a header to send: a YAML document with `header` and `value`. |
| `--min-level` | Lowest `doctor` finding sent to this target: `warn` or `error`. Default `error`. |

### notify flush

`morzer notify flush` sends the [outbox](../operating/notifications.md#delivery)
now, oldest first: the events a target was down for, or answered in a way a later
send can get past. Each is deleted once its target answers, and kept while it is
still down; a target still down gets no more of its entries that run. One
sender runs at a time, so while the scheduled `doctor` is sending, this sends
nothing and says so. It exits 0 whatever the targets answered.

## version

Prints the manager version, the commit it was built from, the manifest API
versions it can read, and the fingerprint of the post-quantum root compiled
into it, as `pq root`. The root is the ML-DSA-87 key a `self-update` checks a
release's post-quantum signatures against; this manager's is

```text
cddf7fd67c763fcf7c56ba98f4d8282ae69f116b407b09e92db13afa3c870551
```

Compare it with the copies in `SECURITY.md` and in each release's notes, which
reach you by other routes. Under `--json` the roots are `data.manager_roots`,
each with `suite`, `id` and `fingerprint`.

Under `--json` the supported API versions are a list, so a bundle author can
check compatibility programmatically rather than by trial and error.

```sh
morzer version --check
```

`--check` also asks GitHub for the newest published manager, skipping drafts,
prereleases and any release that publishes no archive for this platform. It
says whether this one is still supported and, when it is
outdated, prints the command that upgrades it. Asking is the consent, so no
setting gates it. Under `--json` the answer is `data.check`, with `running`,
`newest`, `url`, `dev_build`, `outdated`, `supported` and `upgrade`. It exits 0
whether or not a newer manager exists. A feed it cannot reach or read is
exit 2. See [upgrading the manager](../operating/upgrading-the-manager.md).

| Flag | Meaning |
| --- | --- |
| `--check` | Compare this manager with the newest published release. |

## self-update

```sh
morzer self-update                     # the newest published release for this platform
morzer self-update --to 0.13.1
morzer self-update --from ./downloads  # offline: the archive, SHA256SUMS, SHA256SUMS.minisig and any SHA256SUMS.sigs
morzer self-update --check             # what version --check says, and nothing else
```

Replaces the binary this command ran from with a published release, in this
order:

1. It resolves the release: the newest published one that carries an archive
   for this platform, the one `--to` names, or with `--from` the one whose
   archive for this platform that directory's `SHA256SUMS` lists. With
   `--from` it asks nobody.
2. It downloads that release's archive for this platform, `SHA256SUMS`,
   `SHA256SUMS.minisig` and, when the release publishes one, `SHA256SUMS.sigs`,
   unless `--from` has them. Only a 404 is a release without
   `SHA256SUMS.sigs`; any other failure to fetch it is an error.
3. It verifies the signature over `SHA256SUMS` against `morzer.pub`, the key
   compiled into this binary, and the archive against its own line. No flag,
   setting or environment variable changes the key or skips either check, and
   no `minisign` tool is needed. A `SHA256SUMS.sigs` is read too, up to
   64 KiB, in the [signature file](release-commands.md#post-quantum-signatures)
   format with `purpose` `manager`, and one that is malformed refuses the
   release, as does one whose ML-DSA-87 signatures none verify against the
   post-quantum root compiled into this binary, `morzer.mldsa87.pub` (see
   [`version`](#version)). A release without `SHA256SUMS.sigs` installs as
   before: no post-quantum signature is required yet.
4. It unpacks the new binary beside this one and runs it with
   `version --json`. The binary has to report the release it was fetched as.
5. It locks the binary's directory, so two `self-update` runs never race,
   nor a `self-update` and `install.sh` or `install.ps1`, which take the same
   lock, and takes every installation's deployment lock and notification-outbox
   lock, all without waiting. A held lock refuses the update and names what
   holds it.
   Under the locks it asks the binary at the path for its version again, in
   case another `self-update` finished first.
6. It renames the new binary over this one. An operation already running
   finishes on the old file, and the next one any unit starts is the new
   manager. Windows renames a running `morzer.exe` but never replaces it, so
   there it moves this one aside to `morzer.exe.old` first, then renames the
   new one in, and puts the old one back if that fails. The next `morzer` to
   start removes `morzer.exe.old`.
7. It records a `manager-update` operation, with the old and new versions, in
   each installation's journal, then releases the locks.
8. On Windows, a scheduled task whose trigger fired between the two renames
   found no `morzer.exe` and did not start, and Task Scheduler leaves it to
   its next trigger. So once the locks are released, it runs each
   installation's catch-up, as the start at boot does: each scheduled
   backup, update, fleet publish and `doctor` that came due since its last
   run starts once, one at a time, and the command waits for each to end.
   `--timeout` does not bound it. One it cannot start is a warning, since
   the swap succeeded.

It only moves forward. A release older than this one, named with `--to` or
carried by `--from`, is refused at exit 2. Moving back is a re-run of
`install.sh`, or of `install.ps1` on Windows (see [upgrading the manager](../operating/upgrading-the-manager.md#going-back)).
When nothing newer is published, or `--to` names the running release, nothing
changes and it exits 0.

It refuses:

- a dev build, which has no version to compare, unless `--to` or `--from` names
  the release;
- a directory this user cannot write to, or an installation whose locks this
  user cannot take. It prints the command to re-run with `sudo`, and never
  escalates itself. When another user could replace this copy, `sudo` on it
  would run as root whatever they put there, so it prints how to install one
  for root instead;
- a platform no release is published for: only `linux/amd64`,
  `linux/arm64`, `darwin/arm64` and `windows/amd64` are;
- on Windows, a `morzer.exe.old` it cannot remove, exit 4: a manager started
  before the last update still runs it. Run it again once that one ends;
- a release that publishes no archive for this platform, as one that ships
  no macOS archive on a Mac. It names the release, and `--to` names one
  that does. Without `--to` it takes the newest release that does, and
  refuses when none does.

When an installation's units run another copy of the manager, it warns and
names that copy, since replacing this one leaves those units where they are. A
directory under `/etc` it cannot read is not locked, and it warns about that
too.

`--dry-run` does everything up to the locks: it downloads, verifies, unpacks
and runs the new binary, then reports what it would replace, and leaves the
binary as it was.

No unit or timer runs `self-update` on its own. A sync does what it does when an
authority's document
[names a newer morzer](desired-state.md#naming-the-least-morzer), on a machine
where every installation has `sync.allow_manager` on.

Under `--json`, `data` has `path`, `from`, `to`, `dev_build`, `updated`, `url`
and `installations`, and `dry_run` and `warnings` when they are set. `updated`
says whether the binary was replaced. It prints its steps on stderr as it
goes, `[1/6] download the release` to `[6/6] record it on each installation`,
and with `--verbose` the envelope carries them, as an update's do: `download`,
`verify`, `run`, `lock`, `swap` and `record`, each started and finished. A `--dry-run` runs the first
three and publishes all six as the plan of the update it stands for, `download`
marked as not run when `--from` names the files.

| Flag | Meaning |
| --- | --- |
| `--to` | The release to install instead of the newest. |
| `--from` | A directory holding the release's archive, `SHA256SUMS` and `SHA256SUMS.minisig`. |
| `--check` | Only say whether a newer manager is published, as `version --check` does. |

## completion install

```sh
morzer completion install            # the shell $SHELL names
morzer completion install zsh
morzer completion install --print-path
sudo morzer completion install bash --system
```

Generates the completion script and puts it where that shell reads completions
from, creating the directory when it is missing.

| Flag | Meaning |
| --- | --- |
| `--print-path` | Print where the file would go and write nothing. |
| `--system` | Write the distribution's own completion directory instead of one under your home. Needs the privileges for it. |

| Shell | Where it goes | What else |
| --- | --- | --- |
| `bash` | `${XDG_DATA_HOME:-$HOME/.local/share}/bash-completion/completions/morzer` | bash reads that directory through the bash-completion package, 2.8 or newer. Without it, source the file from `~/.bashrc`. |
| `zsh` | `${XDG_DATA_HOME:-$HOME/.local/share}/zsh/site-functions/_morzer` | the directory must be on `fpath` before `compinit`; the command prints the line to add. |
| `fish` | `${XDG_CONFIG_HOME:-$HOME/.config}/fish/completions/morzer.fish` | read on the next start. |

Those paths are a table in the code rather than a guess, because the failure of
a completion is silence — no error, no warning, just a Tab key that does
nothing. It is also the only place this project knows them: the
[install script](../get-started/installation.md) calls this command rather than
learning the paths itself, so there is no second copy to drift.

Writing is idempotent: the same path and the same bytes every run.

**A shell it cannot place a file for is not a failure.** No `$SHELL`, an
unrecognised one, or something exotic: the script goes to stdout with a note
naming the shells it can place, and the command exits 0. That keeps
`morzer completion install > somewhere` useful, and keeps an installer's
optional completion step from failing an install.

PowerShell is generated by `morzer completion powershell` and not installed by
this: its location is a profile script this program has no business editing.

### What completes

Commands and flags complete everywhere. `--product` and `morzer shell` also
complete the names `morzer ls` lists, read from the state files alone, with no
Docker call, no lock and no network. zsh and fish show each one's release beside
it, or that its state does not load.

Arguments that name something inside an installation complete from it:

| Argument | Offers |
|---|---|
| `logs`, `exec` | the services `ps` lists, with their state |
| `task run` | the tasks `task list` shows |
| `release show` | the versions in the release store, then file names |
| `update --to`, `rollback --to` | the stored versions newer, or older, than the installed one |
| `config get`, `config set`, `config unset` | the parameter and setting names, as `name=` for `set`; `unset` adds the stale values `config list` reports |
| `config edit` | the text parameters |
| `restore --backup`, `backup verify`, `backup target push` | this machine's backups, newest first |
| `history` | the operations in the journal, newest first, with their type and status |

They read the installation the line names, by `--product`, `--config` or
`MORZER_PRODUCT`, or the only one on the machine. With several and none named,
nothing is offered. Services ask the Docker daemon, as `ps` does, and offer
nothing if it has not answered within three seconds; the rest read the state
files.

Under `sudo` the completion runs as you, not as root, and cannot open an
installation's directory. It then offers the products whose service unit the
manager wrote in `/etc/systemd/system`, or on a Mac whose boot job it wrote in
`/Library/LaunchDaemons`, both world-readable, described as not readable as
this user. An installation created with `--install-units=false` has no unit
and is not offered then; run the
completion in a root shell to see it. The arguments in the table offer nothing
under `sudo`, since they need the installation itself: `sudo morzer shell
<product>` gives a root shell where they complete.
