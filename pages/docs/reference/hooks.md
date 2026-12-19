---
title: Hook ABI
icon: lucide/plug
summary: The contract between the manager and the executables a release ships — environment, result descriptor, exit codes, timeouts
---

# Hook ABI

Hooks are executables inside a release: **the only way to add product-specific
logic without changing the manager**. That makes the ABI a public, versioned
contract, and everything in it is deliberately conservative.

- The working directory is the **release root**, so a hook can use relative
  paths to its own files.
- The command is resolved against the release root: a hook named `backup` runs
  the bundle's `hooks/backup`, never something on `PATH` that shares its name.
- Hooks run **only from a release that has already been verified**.
- A declared-but-missing hook, or one without the executable bit, is a
  validation error — caught before the deployment lock is taken.
- **No hook runs on Windows yet.** A release whose `requirements.platforms`
  lists `windows` narrows each hook to the other platforms with
  [`platforms`](manifest.md#hooks-for-some-platforms), or is refused when it
  loads. A `backup`, `restore` or `migrate` hook needs no narrowing when no
  runtime the release runs on Windows keeps data, since it never runs there:
  its `scm` runtime says `backup.data: none`, and any other runtime is
  narrowed off Windows with `runs_on`.

## Environment

Variables are namespaced per product rather than under a fixed prefix. Hooks
ship inside a product's own release, so the author always knows the name, and
namespacing keeps two products' hooks from colliding.

The prefix is `metadata.name` upper-cased with `-` and `.` replaced by `_`. For
the example bundle, whose product is `demo`, `DATA_DIR` is `DEMO_DATA_DIR`. It
is the release's name whatever the installation is called, so an installation
`init --product` named otherwise reads the names its hooks were written with.

| Variable | Meaning |
| --- | --- |
| `<PRODUCT>_PRODUCT` | The installation's name, which its paths and units take. The release's name, unless `init --product` gave it another. |
| `<PRODUCT>_INSTALLATION_ID` | Identifies this deployment on this machine. |
| `<PRODUCT>_OPERATION_ID` | The operation the hook is running inside. Appears in the journal and in error output. |
| `<PRODUCT>_OPERATION_TYPE` | `apply`, `start`, `update`, `rollback`, `restart`, `config`, `backup`, `restore`: the operation running the hook. A first install is `apply`, as every re-apply is, a boot's included. `restore` runs the migrate steps and the smoke test once the data is back, unless the product was stopped, when `start` runs them. `restart` runs only the health checks. `config` is a [profile change](parameters.md#changing-the-profile), which runs apply's hooks under the new profile. `init` is reserved: no hook runs under it. A [task's container](#a-task) sees `task`, a [preflight check](#a-preflight-check) that `doctor` runs sees `doctor`, and a [boot step](#a-boot-step) sees `boot`. |
| `<PRODUCT>_PHASE` | Where in the lifecycle this invocation sits — see below. |
| `<PRODUCT>_RELEASE_VERSION` | Version of the release the hook belongs to. |
| `<PRODUCT>_RELEASE_DIR` | Absolute path to the release root. Same as the working directory. |
| `<PRODUCT>_PREVIOUS_VERSION` | The version being replaced, during an update or rollback. Absent otherwise, a first install included. |
| `<PRODUCT>_DATA_DIR` | Persistent product data. |
| `<PRODUCT>_BACKUP_DIR` | Where a backup hook writes, and a restore hook reads. Its contents are an ABI — see [below](#what-is-in-backup_dir). |
| `<PRODUCT>_SECRETS_DIR` | The directory secrets are rendered to: a tmpfs on Linux, on disk on a Mac. |
| `<PRODUCT>_CONFIG_FILE` | The rendered configuration file. |
| `<PRODUCT>_DOMAIN` | The canonical domain, as a [Compose file](variables.md) reads it. Absent when the installation has none. |
| `<PRODUCT>_DOMAINS` | Every domain, comma-separated, the canonical first. Absent when there is none. |
| `<PRODUCT>_URL` | The public address `status` shows, as a template's `.Installation.URL`: the canonical domain with `https://`, or the URL it was given as. Absent with no domain. |
| `<PRODUCT>_LOG_LEVEL` | The manager's current log level. |
| `<PRODUCT>_DRY_RUN` | `1` during a plan, `0` otherwise. |
| `<PRODUCT>_RESULT_FD` | The descriptor to write the structured result to. Always `3`. |
| `<PRODUCT>_BOOT_STAGE` | The stage a [boot step](#a-boot-step) runs at, `before-network` or `before-services`. Absent from every hook. |
| `<PRODUCT>_PLATFORM` | The host's platform, `linux`, `darwin` or `windows`, as a template's `.Host.Platform`. |
| `<PRODUCT>_ARCHITECTURE` | The host's architecture, `amd64` or `arm64`, as a template's `.Host.Architecture`. |
| `<PRODUCT>_RUNTIME` | The runtime the installation runs under, `compose` or `quadlet`, as a template's `.Installation.Runtime`. |

`DRY_RUN` is **always present**, including as `0`. A hook that tested for the
variable's existence rather than its value would otherwise mutate during a plan.

The domains are the installation's as they stand when the hook runs, so after
[`config set installation.domains`](parameters.md#changing-the-domains) the next
hook sees the new ones. Managers before 0.13.0 set none of the three: a release
whose hooks need them declares `min_manager_version: "0.13.0"`.

Managers before 0.24.0 set none of `PLATFORM`, `ARCHITECTURE` and `RUNTIME`.
Nothing can check what a hook reads, so read them with a fallback,
`${DEMO_PLATFORM:-linux}`, or declare `min_manager_version: "0.24.0"`
([where the release runs](variables.md#where-the-release-runs)).

### On a Mac

Beyond these, a hook gets the manager's own environment, with three changes on
a Mac:

- **`PATH` starts with a directory of the manager's that holds the `docker` CLI
  it checked**, a copy of Docker Desktop's or a link to the one on `PATH`. A
  hook that runs `docker` by name runs that CLI. One that names a path,
  `/usr/local/bin/docker` say, runs whatever that path holds.
- **`DOCKER_CONFIG` is the manager's**, so that CLI loads the Compose plugin
  the manager checked.
- **The rest of `PATH` holds only the directories that only root can change.**
  `sudo` on a Mac keeps the user's `PATH`, so it names their own directories
  and Homebrew's, and those are left out. A hook that runs a Homebrew tool by
  name does not find it.

No hook runs while anyone but root could replace an entry in a directory that
CLI searches for plugins, or in a directory on the way to one: the manager's
own plugin directories, and `/usr/local/lib/docker/cli-plugins`,
`/usr/local/libexec/docker/cli-plugins`, `/usr/lib/docker/cli-plugins` and
`/usr/libexec/docker/cli-plugins`. A command that lists plugins, `docker info`
say, runs each one it finds as root. The operation stops before the hook,
exit 3, naming the entry.

### What the runtime adds

The table above is what every installation gets. A runtime contributes its own
variables on top, and which ones depends on the runtime the installation is
fixed to — so a hook that needs one should test for it rather than assume it.

| Variable | Runtime | Meaning |
| --- | --- | --- |
| `<PRODUCT>_COMPOSE_PROJECT` | `compose` | The Compose project name, for a hook that shells out to `docker compose`. Set from `runtimes.compose.options.project`, or the product name. |

Absent under a runtime that has no such notion. A project is Compose's grouping
primitive; a runtime without one would have to invent a value, and a hook
branching on a variable that is always set cannot tell the two situations
apart.

### What a backup or a restore adds

The backup and restore hooks get the table above, the parameters included, and
are told about the backup too. Managers to 0.22.0 left the parameters,
`OPERATION_ID`, `OPERATION_TYPE` and `LOG_LEVEL` out of these two hooks, so a
release whose backup or restore hook reads them declares
`min_manager_version: "0.23.0"`.

| Variable | Phase | Meaning |
| --- | --- | --- |
| `<PRODUCT>_BACKUP_ID` | `backup`, `restore` | The backup being taken or restored. |
| `<PRODUCT>_BACKUP_COMPONENTS` | `backup`, `restore` | The components in scope, comma-separated. A backup lists those `backup --component` named, or `database,files,config,export,manifest,volumes` when it named none. A restore lists those the operator named with `--component`, and is empty when they named none, which restores everything. |
| `<PRODUCT>_BACKUP_REASON` | `backup` | Why it was taken: what `backup --reason` said, `manual` unless it said otherwise, or `pre-update` and `pre-remove` for the backups `update` and `remove` take. |
| `<PRODUCT>_BACKUP_RELEASE_VERSION` | `restore` | The version of the release that took the backup. |

An installation `init --product` named other than its release is told these
under its own name as well, with the same values: `OTHER_BACKUP_ID` beside
`DEMO_BACKUP_ID` for a `demo` release installed as `other`. Managers to 0.22.0
set them under the installation's name alone, so a hook written then may read
them there. **The installation's names are deprecated:** read the release's.
0.23 keeps them, and a release from 0.24.0 on may drop them. Where one of them
is a name this page already gives a meaning, that meaning stands: a release
`demo-backup` installed as `demo` is told its own version in
`DEMO_BACKUP_RELEASE_VERSION`, not the backup's.

The restore hook runs only for a restore that includes `database` or `files`,
so `restore --component volumes` puts back the volumes without it. A hook that
can restore its database and its files apart reads `BACKUP_COMPONENTS` to tell
which it was asked for. One that cannot restores both whenever it runs.

### A migration service

A `runtime-service` migrate step is a container, not a hook, and gets the part
of the table above that means the same inside one, set in its environment:

`PRODUCT`, `INSTALLATION_ID`, `OPERATION_ID`, `OPERATION_TYPE`, `PHASE`,
`RELEASE_VERSION`, `PREVIOUS_VERSION`, `LOG_LEVEL` and `DRY_RUN`, each with the
product prefix.

Left out:

- **The host paths**, `RELEASE_DIR`, `DATA_DIR`, `BACKUP_DIR`, `SECRETS_DIR`
  and `CONFIG_FILE`. They name the manager's filesystem, and the container sees
  only what its Compose service mounts.
- **`RESULT_FD`.** No descriptor is open in the container, so a migration
  service cannot report `schema_version`. Declare
  [`database_schema_produces`](manifest.md#database_schema_produces-is-what-opts-a-release-into-unattended-updates)
  instead: when the service succeeds, that is the schema the manager records.
- **Parameters, the domains and the runtime's variables.** A service receives
  parameters and the domain the way the release's Compose file passes them, as
  it does when it runs as part of the deployment.
- **`PLATFORM`, `ARCHITECTURE` and `RUNTIME`.** On a Mac a container is a Linux
  process in Docker Desktop's virtual machine, so the host's platform would be
  the wrong answer inside it.

The values are passed on the `docker compose run` command line, which other
users on the machine can read. None of them is a secret.

### A task

A [task](manifest.md#tasks) runs in a container the same way, and gets the same
variables, with `OPERATION_TYPE` and `PHASE` set to `task`. The arguments an
operator appended follow the task's `command`; nothing else of theirs reaches
the container.

### A preflight check

A [preflight check](manifest.md#preflight) runs on the host under this ABI, with
`PHASE` set to `preflight`, before anything is rendered for the release it
checks. So it gets the table above with these differences:

- `OPERATION_TYPE` is the operation running the check, `apply`, `start`,
  `update`, `rollback` or `config`, or `doctor`, which runs it with no
  operation and so no `OPERATION_ID`.
- `RELEASE_VERSION`, `RELEASE_DIR` and the parameters are the release being
  checked: the new one during an `update`, the previous one during a
  `rollback`.
- `SECRETS_DIR`, `CONFIG_FILE` and `BACKUP_DIR` are absent. A check that needs a
  secret belongs in the smoke test.
- `DRY_RUN` is always `0`: no check runs in a plan.

Exit `0` passes, and `2` says the check does not apply on this machine. Any
other exit fails, and so does a timeout or a result descriptor holding something
that is not a JSON object. The `message` on the result descriptor is what the
operator reads; without one, a failure quotes the end of stderr, then stdout.

A check must not change the machine: `doctor` runs it without the deployment
lock.

### A boot step

A [boot step](manifest.md#boot) runs on the host at every boot, started by
systemd from a unit the manager wrote, with no manager process as its parent and
no operation around it. It runs as root, with the release's own directory as its
working directory, and reads its variables from a file the manager writes
`0600` beside the installation's state, in
`/var/lib/<installation>/boot/<step>.env`, rewritten whenever the units or a
parameter change. So it gets the table above with these differences:

- `PHASE` and `OPERATION_TYPE` are both `boot`, and `BOOT_STAGE` names its
  stage.
- `OPERATION_ID` is absent: nothing is journaled. So is `PREVIOUS_VERSION`.
- `SECRETS_DIR` is absent, and no secret is delivered: at boot the secrets are
  not rendered until the installation's own start. A step that needs one
  belongs in the release's services.
- `RESULT_FD` is absent: systemd opens no descriptor 3, so a step that writes
  to it gets `EBADF`. Don't.
- The variables the runtime supplies, `COMPOSE_PROJECT` among them, are
  absent: they describe an engine that may not be up yet. `PLATFORM`,
  `ARCHITECTURE` and `RUNTIME` are present, since they mean the same at boot.
  A step's file gains them the next time it is rewritten.
- `DRY_RUN` is always `0`.

The exit status is the result: `0` succeeds, `2` succeeds as nothing to do,
and anything else fails, as does running past the step's `timeout`. Output goes
to the journal under the step's unit, `journalctl -b -u
<installation>.boot-<step>.service`.

A step's [`undo`](manifest.md#undoing-a-step) gets the same environment, read
from the file as it is when the `undo` starts, and systemd's
`$SERVICE_RESULT`: `success` after a stop, or how the run failed. Its exit
status is its result, as the step's is.

### Phases

`PHASE` is one of `migrate`, `smoke-test`, `backup`, `restore`, `health-check`
or `preflight`, `task` in a [task's container](#a-task), where no hook runs,
and `boot` for a [boot step](#a-boot-step).

`pre-update` and `post-update` are reserved. The ABI names them, but no release
of the manager runs a hook in them, so a hook may branch on them and nothing
reaches the branch.

The same executable may be invoked in more than one phase; branching on `PHASE`
is how one hook serves several.

## What is in `BACKUP_DIR`

`<PRODUCT>_BACKUP_DIR` names a directory, and this page once said nothing about
what is in it. That gap was closed before the first release rather than after,
because once bundles exist in the wild whatever their hooks happen to read
becomes a contract regardless of what any page says.

So this is the contract. It is deliberately narrow.

### What a hook may rely on

| Path | Phase | Meaning |
| --- | --- | --- |
| Whatever the backup hook writes | `backup` | The directory is empty when the hook starts, and yours to fill. Nothing else writes into it during the hook. |
| The same files, by the same names | `restore` | Exactly what your backup hook wrote, decrypted if it was encrypted at rest. |

That is the whole of it. **A restore hook may rely on reading back precisely
what the matching backup hook wrote, and on nothing else.**

By convention a database dump is called `database.sql`, and the example bundle
uses that name — but the manager never reads it, so the name is an agreement
between your two hooks rather than something this tool enforces.

### What a hook may not rely on

The manager also places its own files in the backup directory, alongside the
hook's. **They are not part of this ABI**, they are not guaranteed to be
present, and their names and contents may change:

- `backup.json` — the backup's manifest, which the manager reads. Never
  encrypted, so `backup list` needs no key.
- `installation.yaml`, `application.yaml` — a copy of the operator-facing
  configuration, for an incident review.
- `export.yaml` — the installation export: the authoritative installation
  record, the encrypted secret state, and who can decrypt it. Encrypted to the
  **recovery keys only**, so unlike every other component the machine that
  wrote the backup cannot read it — and neither can a hook running on that
  machine.
- ~~`secrets.sops.yaml`, `secrets.recipients.yaml`~~ — **retired.** `export.yaml`
  carries the same encrypted state byte for byte, and the recipient roles the
  sidecar existed to preserve. Backups taken by earlier versions still have
  them, and a restore still reads them.
- `manifest.yaml` — the release manifest as it was at the time.
- `volumes/<name>.tar` — captured named volumes.
- `.age` suffixes on any of the above, since components are encrypted at rest.

A hook that reads one of these is reading the manager's private bookkeeping.
The reason to say so explicitly is that the alternative is to say nothing and
discover later, from a support ticket, that a vendor built something on a file
that moved.

### Restore is staged

During `restore` the directory a hook is pointed at is **not** the stored
backup — it is a temporary directory holding the decrypted components, created
beside the backup and overwritten however the hook exits. A hook must not write
anything there expecting it to persist, and must not assume the path is stable
between runs.

## The result descriptor

Structured results are written as a single JSON object to file descriptor
**3**, not to stdout. stdout goes to the log and the live view, and a hook
forced to keep its human output free of JSON would be one whose logging is
constrained by the manager's parsing.

Every field is optional. A hook that writes nothing is not in error — but bytes
that are not a JSON object are: the hook tried to report something the manager
cannot hear, and the field that matters most is `schema_version`. Writing
`{"schema_version": "42"}` — a string where the ABI says number — would
otherwise record no schema at all, and a later `rollback` would run without the
check that stops it crossing a migration.

| Field | Type | Meaning |
| --- | --- | --- |
| `message` | string | One-line summary for the operator. Quoted verbatim in a failure. |
| `skipped` | bool | The hook did nothing, while still exiting 0. |
| `schema_version` | int | The database schema this hook left behind. |
| `artifacts` | list | Files the hook produced — see below. |
| `data` | map | Free-form, for hooks with something else to say. |

Each artifact carries `name`, `path`, `size` and `sha256`, so a backup manifest
can be self-describing and verifiable without re-reading the product's own
tooling.

The `name` is the component the manifest files the artifact under, as `backup
inspect` shows it: `database` when the name contains `database` or `db`, or
when there is no name, and `files` otherwise. A restore hands the restore hook
every artifact either way.

!!! tip "`schema_version` is what makes rollback decidable"

    A migrate hook reporting the schema it left behind is how `rollback` later
    knows whether the previous release can read the database. Asking the product
    afterwards would mean running its tooling to pose a question it already
    answered.

The manager reads at most 1 MiB from the descriptor. A hook that streams
gigabytes into fd 3 is broken, and must not take the manager's memory with it —
the read stops at the bound, which leaves a truncated object, which fails the
hook like any other unreadable result.

## Exit codes

| Exit | Meaning |
| ---: | --- |
| `0` | The hook did its work. |
| `2` | **Nothing to do.** Distinct from success, so `apply` can report "migrations: nothing to run" rather than implying work happened. |
| anything else | Failure. |

A failure quotes what the hook actually said: the `message` from the result
descriptor, or failing that the last few lines of stderr, then stdout.

## Timeouts

Timeouts come from the manifest — `operations.<name>.timeout`, default `10m`
for every operation, `backup` and `restore` included. A dump of a large
database takes longer: declare its timeout.

On expiry the manager sends `SIGTERM` to the **process group**, then `SIGKILL`.
The group, not the process: a hook that is a shell script has almost certainly
started children, and signalling only the shell leaves them running against a
database the manager is about to declare untouched.

## Memory

Where systemd runs the manager as a system service, a hook inherits the
manager's `OOMScoreAdjust=-500`, the same score dockerd runs with. When the
out-of-memory killer chooses, that score takes half of the machine's memory and
swap off the hook's weight. So the killer takes a container first, unless the
hook uses that much more memory than the container does. A hook that can grow
large should keep its work inside a container.

## A complete example

The migrate hook from the example bundle. It reports its schema version on the
result descriptor and uses exit 2 to say the schema was already current:

```sh title="testdata/bundle/hooks/migrate"
--8<-- "testdata/bundle/hooks/migrate"
```

Note the shape of the two exits — both write a result, and the `skipped` path
takes exit 2. `apply` will report "nothing to run" rather than claiming a
migration happened.
