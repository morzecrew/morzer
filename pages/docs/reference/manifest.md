---
title: Manifest
icon: lucide/file-code
summary: The release manifest schema — every field of selfhost/v1alpha1, and the secret schema alongside it
---

# Release manifest

`manifest.yaml` is the release contract: everything the manager needs to know
about a product, declared by the vendor rather than configured by the operator.

```text
release/
├── manifest.yaml       api_version: selfhost/v1alpha1
├── compose/            service topology
├── templates/          configuration + the secret schema
├── hooks/              migrate · smoke-test · backup · restore · check-db
└── VERSION
```

The schema is versioned independently of the manager. `morzer version --json`
reports which `api_version` values a given binary can read; a previously
published version stays readable until it is explicitly deprecated.

!!! info "Unknown fields are an error"

    Not a warning, and not silently ignored. A typo must not fall back to a
    default — the failure would surface as behaviour nobody asked for, days
    later. Vendor-specific keys go under `extensions.<namespace>`.

## Top level

| Field | Type | Required | Meaning |
| --- | --- | :---: | --- |
| `api_version` | string | ✅ | Manifest schema version. `selfhost/v1alpha1` is the only one currently supported. |
| `kind` | string | ✅ | Must be `application-release`. |
| `metadata` | table | ✅ | Identity of the release. |
| `providers` | table | | Which port implementation to use for each capability. |
| `runtime` | table | | **Removed in 0.3.0.** A manifest carrying it is refused; see [runtime (removed in 0.3.0)](#runtime-removed-in-030). |
| `runtimes` | map | ✅ | Which runtimes this release supports, keyed by runtime name, and the files each is declared with. |
| `requirements` | table | | What the machine must provide. |
| `parameters` | map | | Knobs an operator may set, typed and defaulted. See [Parameters](parameters.md). |
| `images` | map | ✅ | Container images, pinned by digest. |
| `configuration` | list | | Templates rendered to absolute paths on the host. |
| `secrets` | table | | Where the encrypted state lives and where it renders. |
| `operations` | map | | Named lifecycle operations: migrate, smoke test, backup, restore. |
| `tasks` | map | | Commands an operator runs by name with `morzer task run`. |
| `boot` | list | | Commands from the bundle run at a named stage of every host boot, on Linux. |
| `backup` | table | | What the manager may do about the project's volumes. |
| `bundle` | table | | What the release says about its own packaging, as distinct from what it needs of the host. |
| `health` | table | | How to tell whether the product is working. |
| `compatibility` | table | | What this release can be installed over, and rolled back from. |
| `retention` | table | | How many releases and backups to keep. |
| `extensions` | map | | Namespaced vendor data the manager passes through untouched. |

## metadata

| Field | Type | Required | Meaning |
| --- | --- | :---: | --- |
| `name` | string | ✅ | Product name. Drives `/etc/<name>/`, `/var/lib/<name>/`, `/run/<name>/`, `/opt/<name>/` and the hook environment prefix. |
| `version` | semver | ✅ | Release version. |
| `description` | string | | One line, shown by `release show`. |
| `vendor` | string | | Who publishes this. |
| `release_notes` | path | | Bundle-relative path to what changed in this release, conventionally `RELEASE.md`. |
| `support_url` | https URL | | Where an operator goes when something is wrong. |

`release_notes` is **declared, not discovered**. Every other path a bundle
ships is declared and existence-checked, and a declared-but-missing file fails
`release verify`; there is deliberately no fallback to looking for a
`RELEASE.md` that nothing points at, because a convention layered under a
declaration reintroduces the ambiguity the declaration removes.

`support_url` must be `https`. It is shown by `status` and by `doctor` **when a
check fails** — not appended to every error hint, which would put a vendor URL
in every log line. The operator of a self-hosted product is usually not its
vendor, and "where do I get help" otherwise has no home.

## providers

Each entry selects a port implementation by `name`, with an optional `version`
constraint. New capabilities arrive as new provider names, never as changes to
the core.

| Field | Default | Accepted |
| --- | --- | --- |
| `runtime` | the declared runtime, when there is one | a runtime the release declares |
| `secrets` | `sops-age` | `sops-age` |
| `backup` | `hooks` | `hooks` |
| `health` | | `http` |

`release verify`, `build`, `pack` and `archive` refuse a `secrets`,
`backup` or `health` name outside the Accepted column. `init` and `update` only
warn about one: a release that names it has always run on the accepted
provider, and refusing it would strand an installation that is running.

Leave `runtime` out. With one runtime declared it is that one, and with several
no one name is true of the others. A release that declares three or more and
leaves it out needs `compatibility.min_manager_version` of at least `0.28.0`,
because an older manager requires a name there.

## runtimes

Which runtimes this release supports. The keys are the declaration: a release
declaring one runtime installs only where that runtime is present, and one
declaring several carries a set of files for each.

```yaml
runtimes:
  compose:
    files: [compose.yaml]
    profiles:
      external-db: [compose.external-db.yaml]
```

| Field | Type | Required | Meaning |
| --- | --- | :---: | --- |
| `files` | list | ✅ | The files this runtime is declared with, release-relative, in the order they are layered. Each is a path, or a mapping of `file` and the `platforms` it is for. See [Files for some platforms](#files-for-some-platforms). |
| `profiles` | map | | Named deployment topologies; each is a list of *additional* files, written as `files` is. |
| `combinable` | list | | The profiles that may run together, in the order their files are layered. See [Combinable profiles](#combinable-profiles). |
| `platforms` | map | | Profiles narrowed to some platforms, each a list. See [Platforms](#platforms). |
| `runs_on` | list | | The platforms this runtime runs on for this release. Absent, it runs wherever its runtime and the release do. See [Choosing between runtimes](#choosing-between-runtimes). |
| `backup` | map | | `data: none` says this runtime's installations keep no data. See [Data per runtime](#data-per-runtime). |
| `requirements` | map | | `tools` this runtime's installations need beside `requirements.tools`. See [Tools per runtime](#tools-per-runtime). |
| `options` | map | | Settings this runtime understands and the manager does not. Keys are lower-case identifiers, values one short line. |

One `files` field for every runtime, rather than a differently named key per
runtime. What the files mean is the runtime's business — a Compose file and a
systemd unit are both paths into the release from here — and a manifest whose
shape changed per runtime could only be validated by asking which runtime it
was, which is the coupling the manager does not have.

An unknown profile is an error rather than a silent fall back to the base files.
Deploying the wrong topology quietly is worse than refusing. For the same
reason an update or rollback to a release that no longer declares an
installation's profile is refused before it starts; the operator
[changes the profile](parameters.md#changing-the-profile) first.

### Combinable profiles

An installation runs one profile unless the release lists some as
`combinable`. A selection then holds any of those, plus at most one profile
outside the list:

```yaml
runtimes:
  compose:
    files: [compose/compose.yaml]
    profiles:
      embedded: [compose/embedded.yaml]
      external-db: [compose/external-db.yaml]
      xdns: [compose/xdns.yaml]
      xhttp-reality: [compose/xhttp-reality.yaml]
    combinable: [xdns, xhttp-reality]
compatibility:
  min_manager_version: "0.15.0"
```

Here `embedded,xdns,xhttp-reality` is a selection and `embedded,external-db`
is not: profiles outside the list are alternatives, and two of them never
deploy together. A release without `combinable` runs one profile at a time,
as before.

The files are the base files, then the one profile outside the list, then the
combinable ones **in `combinable` order**, whatever order the operator named
them in. That order is yours to choose: where two overlays set the same key,
the later one wins, and Compose merges the rest. A file already in the list is
not passed twice.

Each name must be one `profiles` declares, listed once, and lower-case letters,
digits and hyphens, starting with a letter. `combinable` needs
`compatibility.min_manager_version` of at least `0.15.0`, because an older
manager refuses the field as unknown. So do `.Profiles` and `has` in a template
([Variables](variables.md#the-render-context)), and `release verify` cannot tell
you when a template uses them without the floor.

To replace a combined profile with combinable ones, take two releases. The
first declares `combinable` and **keeps** the combined profile, so an
installation recording it can still update. Operators move to the
combination with `morzer config set installation.profile=a,b`. The second
release drops the combined profile.

### Options

The manager carries `options` and never reads them. It checks the shape — a key
is a lower-case identifier, a value is one line of at most 200 characters,
because these are handed to a runtime that puts them in a command line — and the
runtime refuses any key it does not understand. A mistyped option is an error,
not a setting that quietly does nothing.

The compose runtime understands one:

| Option | Meaning |
| --- | --- |
| `project` | The Compose project name: the namespace containers, networks and volumes are created in. Defaults to `metadata.name`. |

**Changing it renames every volume.** Compose prefixes a named volume with the
project, so `project: alpha` and `project: beta` are two different sets of
storage. An installation records the options it was created with, and a release
that changes them is refused rather than applied — the deployment would come up
against volumes nothing has ever written to, with the real data still on the
disk and nothing referring to it. If you mean it, the path is a backup, a fresh
`init` and a `restore`.

**What is compared is the value the runtime resolves, not the line you typed.**
Omitting `project` and setting it to your product's name are the same
deployment, so a release that starts spelling out the default is applied rather
than refused, and so is one that stops. Only a value that actually changes the
namespace is a change. The runtime decides this, which is why an option a
runtime does not understand is compared exactly as written — the manager has no
way to know what it would have meant.

Options are per runtime because their meaning is. A project is Compose's idea of
grouping; another runtime answers the same question differently or not at all,
which is why this is a map the manager passes through rather than a field it
defines.

**Which runtime an installation uses is fixed when it is created** and never
transitions. The state directory records volume names and image references that
belong to one runtime, so changing it is a migration of everything the manager
knows rather than a setting. A release that does not declare the runtime an
installation was created against is refused rather than run on a substitute.

### Choosing between runtimes

A release may declare several runtimes, each with its own files. An
installation runs on one. `init` counts the declared runtimes that run on
the machine's platform, and:

- **with one, takes it**, with no `--runtime`;
- **with none, refuses** the release as not made for the machine, naming
  where each runtime runs, exit 9;
- **with two or more, refuses** until [`init --runtime`](commands.md#init)
  names one, since nothing on the machine decides which one an operator
  meant.

A runtime runs on the platforms its runtime can run on (`compose` on Linux
and a Mac, `quadlet` on Linux, `launchd` on a Mac), of those
`requirements.platforms` lists, narrowed by its `runs_on` when it has one:

```yaml
requirements:
  platforms: [linux, darwin]
runtimes:
  compose:
    runs_on: [linux]
    files: [compose/compose.yaml]
  launchd:
    files: [launchd/services.yaml]
    backup:
      data: none
compatibility:
  min_manager_version: "0.25.0"
```

This release installs as Compose services on Linux and as launchd services on
a Mac, with no `--runtime` on either. Compose keeps its volumes, and launchd,
which holds none, keeps no data ([Data per runtime](#data-per-runtime)). Without `runs_on`, Compose would run on
both, and a Mac would ask which of the two to use.

The count is by platform alone, never by what the machine can drive at that
moment. Root on Linux drives no `quadlet`, so a release declaring `compose`
and `quadlet` asks for `--runtime` as root and as a user alike. A runtime the
machine cannot drive, once chosen, is refused before anything is created. So
is a `--runtime` naming one that does not run on this platform.

`runs_on` names `linux` or `darwin`, at least one, each once, and only
platforms `requirements.platforms` lists. It needs
`compatibility.min_manager_version` of at least `0.25.0`, because an older
manager refuses it as unknown. From that version, `release verify` also
refuses a `runs_on` naming no platform its runtime runs on, a platform the
release lists where none of its runtimes runs, and a profile narrowed by
`platforms` only to where its runtime does not run.

**Narrowing a runtime retires its installations elsewhere.** An
installation's runtime never changes, so once a release narrows `compose` to
Linux, a Mac's Compose installation cannot take it: `update`, `sync`,
`apply` and `init --repair` refuse it, exit 9, and the installation stays on
the release it runs.

### quadlet

The `quadlet` runtime runs each service as a `.container` unit under the
user's own systemd manager, on rootless Podman 5.3 or later. See
[Running on Podman](../operating/running-on-podman.md) for the operator's
side.

```yaml
runtimes:
  quadlet:
    files:
      - quadlet/demo-app.container
      - quadlet/demo-migrate.container
      - quadlet/demo-data.volume
compatibility:
  min_manager_version: "0.20.0"
```

- **Every file is named `<product>-<name>.<kind>`**, where the product is
  `metadata.name`. Only `.container`, `.volume` and `.network` files are
  carried: a `.pod`, `.kube`, `.image` or `.build` file is refused. A service
  is a `.container` file's name without the product and the kind, so the
  files above define `app` and `migrate`. The prefix keeps two installations'
  units, containers, volumes and networks apart.
- **A `.container` with `Type=oneshot` in `[Service]` is never started by
  `apply`.** It is still a service: an operation or a task runs it.
- **Values arrive as they do in a Compose file**: `${DEMO_PARAM_HTTP_PORT}` and
  `${DEMO_IMAGE_APP}` (see [Variables](variables.md)). systemd expands them, so
  there is no `${NAME:-default}`, and a `$` meant for the container's shell is
  written `$$`.
- **What the manager could not run as written is refused**, never rewritten:
  - an `[Install]` section, since the manager starts every unit itself after it
    renders what the unit reads;
  - a `Pod=`;
  - a `ContainerName=`, `VolumeName=` or `NetworkName=` that does not start
    with `<product>-`, or that holds a `%` or a `$`;
  - an anonymous volume, which a stop deletes with its data;
  - a relative bind, or a named volume or network that does not start with
    `<product>-`;
  - a `Volume=` whose source under a variable is not a path once its values
    are set;
  - a `Volume=` whose source is a specifier that expands to a name, such as
    `%N`, rather than to a path, such as `%h/conf` or `%t/app`;
  - a `Mount=` other than `type=tmpfs`;
  - an `EnvironmentFile=` that is not an absolute path.
- **There are no `options` and no `profiles`.** A release that sets either for
  `quadlet` is refused.
- **`compatibility.min_manager_version` should be at least 0.20.0.** An older
  manager cannot run the release, and the floor has it refuse at `init`.

`release verify` reads the files without Podman. Every image and parameter
variable they name must be declared, and every service a secret restarts must
be one of the `.container` files.

### launchd

The `launchd` runtime runs each service as a native program under macOS's own
service manager, with no container. A manager on a Mac runs it as root: each
service is a LaunchDaemon, labelled `dev.morzer.<installation>.<service>`,
whose program runs as the user the service names.

```yaml
runtimes:
  launchd:
    files: [native/services.yaml]
    profiles: {tun: [native/tun.yaml]}
images:
  xray: registry.example/demo/xray@sha256:…
backup:
  data: none
compatibility:
  min_manager_version: "0.24.0"
```

```yaml
# native/services.yaml
services:
  killswitch:
    program: {release: native/killswitch.sh}
    args: [hold]
    user: root
  xray:
    program: {image: xray, path: usr/local/bin/xray}
    args: [run, -c, "${DEMO_PARAM_CONFIG}"]
    user: root
    environment:
      XRAY_LOCATION_ASSET: "${DEMO_PARAM_ASSETS:-/usr/share/xray}"
    depends_on: [killswitch]
    stop_timeout: 10s
    health:
      - {type: tcp, address: "localhost:7890"}
```

- **A file is one `services:` map**, a single YAML document decoded
  strictly, so an unknown field or a second document is refused. A service's name is lowercase letters, digits and `-`, starting
  with a letter, at most 32 characters.
- **`program` is one of two things**: `image:` an `images` key and `path:` a
  file inside its payload, or `release:` a file inside the release. Neither
  path may be absolute or leave its root.
- **Each `images` entry a service runs is a native payload**: its reference
  pins an index by digest, and the index marks exactly one manifest per
  platform `dev.morzer.payload: native`. A container image is not one.
- **`args` and `environment` values are interpolated** with the variables a
  Compose file gets (see [Variables](variables.md)): `$NAME`, `${NAME}`,
  `${NAME:-default}` and `${NAME-default}`, and `$$` for a dollar. A variable
  that is not set and has no default is refused. Every other field is taken
  as written and may not hold a `$`.
- **`user` is required**, and `group` is optional; left out, it is the
  user's own. A missing one whose name begins with an underscore, such as
  `_proxy`, is created by `apply`: hidden, with an id below 500, no login
  shell and no home, and a user created with no `group` gets a group of its
  own name. Any other must already exist on the Mac: `apply` refuses a
  service whose user or group does not. `working_dir`, when
  written, is an absolute host path; left out, it is the directory of the
  program's payload or copy.
- **`depends_on` orders the start**: a service starts once what it depends on
  is up and its `health` checks pass. A cycle, or a name no file defines, is
  refused. `restart` is `on-failure`, the default, `always` or `no`.
- **`health` is a list of `http` or `tcp` checks** in the shape of
  [`health.checks`](#health), a `tcp` check's `address` written `host:port`.
  A `command` check is refused. `status` runs a running service's checks once,
  15 seconds at most for all of them together, and shows it `healthy` or
  `unhealthy`. A check cut short, or a service that is not running, shows
  `unknown`.
- **`oneshot: true` is a task**, which `apply` never starts and an operation
  or a task runs. It takes no `health` or `depends_on`, and its `restart` is
  `no`, written or left out.
- **A profile's file overlays by service name**, as a Compose override does:
  `environment` merges by key, `depends_on` adds, and every other field it
  writes replaces.
- **The release keeps no data**: it declares `backup.data: none`. A secret
  reaches a service as a file, never as a variable (`env`), since a service's
  definition is readable by every local user.
- **`requirements.platforms` lists `darwin`**, and
  **`compatibility.min_manager_version` is at least 0.24.0**, the first
  manager that reads these files.

`release verify` reads the files with each platform's values, and reads each
payload's index, from the bundle's image layout for a bundled image and from
its registry otherwise, to check a payload is marked for every platform and
architecture the release runs launchd on.

What the manager does with them:

- **`apply` pulls each payload a service runs** into the installation's
  store under `/opt/<installation>/images`, or unpacks a bundled one from the
  bundle, and copies each `release:` program, keyed by its bytes' digest,
  under `/opt/<installation>/programs`. A service runs from there, so a
  pruned release takes nothing a service runs with it.
- **Only a service whose definition changed restarts.** A service that
  depends on nothing, reads no rendered secret and is not a task is loaded
  at boot from `/Library/LaunchDaemons`; every other plist is under
  `/var/lib/<installation>/launchd`, and the manager's boot job starts it
  once the secrets are rendered.
- **A service's output goes to `/var/lib/<installation>/logs/<label>.log`**,
  its user's, readable by no one else. `morzer logs` reads it, each line
  framed with the service's name. launchd keeps no time with a line, so
  `--since` and `logs --json` are refused. An hourly job,
  `dev.morzer.<installation>-logs`, runs `morzer logs --rotate`: a log past
  10 MB is copied to `<label>.log.0`, the older copies move up to `.4` and
  the oldest goes, and the log is emptied in place. It is never renamed,
  since launchd holds it open and a running service would go on writing the
  renamed file. The lines a service writes while the copy is made are lost.
  The copies are root's, readable by no one else, and `morzer logs` reads
  the live log alone.
- **`morzer stop` disables each label and boots it out**, so neither
  `KeepAlive` nor a reboot starts it; `start` enables and loads again the
  labels the stop disabled, even one you disabled again after the stop. A
  label you disable yourself before a stop is left as you left it, and so
  is every service that depends on it, which would otherwise run without
  it; `doctor` warns for the label.
- **A task runs as a job of its own**, `<label>.run`, never kept alive, and
  removed once it ends. What its service depends on is started first and
  waited for, as `apply` starts it, and one that `morzer stop` or you
  stopped refuses the task until `morzer start`. There is no container to
  enter, so `exec` is refused.
- **`installation remove` deletes the users and groups `apply` created**
  once no other installation on the Mac names them. Each carries the
  installations that name it in its own directory record, under
  `dev.morzer.created`; one without it was there before, and is never
  changed.

### scm

The `scm` runtime runs each service as a native program under Windows'
Service Control Manager, with no container. Each service is registered as
`Morzer.<installation>.<service>` and run by a copy of `morzer.exe`, which
starts the program, writes its output to the service's log and stops it when
SCM asks. Its service file is the [`launchd`](#launchd) one, with these
differences:

```yaml
runtimes:
  scm:
    files: [windows/services.yaml]
requirements:
  platforms: [windows]
backup:
  data: none
compatibility:
  min_manager_version: "0.27.0"
```

```yaml
# windows/services.yaml
services:
  killswitch:
    program: {release: windows/killswitch.exe}
    user: LocalSystem
  proxy:
    program: {image: proxy, path: proxy.exe}
    depends_on: [killswitch]
    health:
      - {type: tcp, address: "localhost:7890"}
```

- **A service that names no `user` runs as its own virtual account**,
  `NT SERVICE\Morzer.<installation>.<service>`, which no other service shares
  and which has no password. `user: LocalSystem` runs it as LocalSystem, which
  has the whole machine. Any other `user`, and any `group`, is refused.
- **A `release:` program is an `.exe`**, and each payload a service runs is
  marked native for `windows/amd64`.
- **A secret reaches a service as a file or as a variable** (`env`). A
  service's definition holds no secret: its runner reads the variables from
  the service's env file as it starts the program. A rendered secret, and an
  env file, is readable by SYSTEM, Administrators and the accounts of the
  services it names; one that names no service is readable by the local
  group `Morzer.<installation>`, which every service's virtual account joins.
  LocalSystem reads every one.
- **The release keeps no data**, and **`requirements.platforms` lists
  `windows`**, with `compatibility.min_manager_version` at least 0.27.0.

What the manager does with them:

- **A service starts at boot** when it depends on nothing, reads no rendered
  secret and is not a task. Every other one waits for the manager's start at
  boot, which renders the secrets and starts each in the order `depends_on`
  gives. Only a service whose definition changed restarts.
- **`restart` is SCM's recovery**: a service that ends, under `on-failure`
  with an exit other than 0 or under `always` however it ends, is started
  again 5 seconds later, and the count of failures goes back to none after a
  day. Under `no` it stays stopped.
- **A service's output goes to
  `%ProgramData%\morzer\var\lib\<installation>\logs\<service>\<service>.log`**,
  each line stamped with its time, so `--since`, `--timestamps` and
  `logs --json` work. Past 10 MB the log moves aside to `.1`, five kept. The
  folder is the one place the service's account may write.
- **`morzer stop` disables each service and stops it**, so neither SCM nor a
  reboot starts it; `start` enables and starts again what the stop disabled.
  The same call that disables a service renames it to
  `Morzer.<installation>.<service> (stopped by morzer)` in Services, which
  is how the next `apply` tells morzer's stop from yours.
  A service you disable yourself is left as you left it, and so is every
  service that depends on it; `doctor`'s `scm.held` warns for it.
- **A task runs as a service of its own**, `Morzer.<installation>.<service>.run`,
  as an account of its own that reads what its service reads, and is removed
  once it ends. Its standard output and standard error come back apart. There
  is no container to enter, so `exec` is refused, and `stats` is refused too.
- **A manager of another version runs its own copy of `morzer.exe`**: the
  next `apply` moves each service to it, restarting it, and `prune` removes
  the copy no service runs. `installation remove` deletes every service and
  the installation's group.

## runtime (removed in 0.3.0)

The original single-runtime block. **It is no longer read.** A manifest carrying
it is refused, naming what to write instead — the manager will not install a
release whose runtime declaration it cannot read, because doing so would bring
the deployment up with no Compose files at all.

It was deprecated rather than removed at first, on the understanding that a
release would exist in which both spellings worked. None did: `runtimes` shipped
in 0.3.0 and no earlier manager ever read it, so 0.1.0 through 0.2.0 read only
`runtime:` and 0.3.0 reads only `runtimes:`. There was no version that read both
and so no migration window to preserve, which is why the removal came a release
earlier than first announced.

**Migrating.** Move the files under `runtimes.compose.files`, move `project` to
`runtimes.compose.options.project`, delete the old block, and raise
`compatibility.min_manager_version` to `0.3.0`. The old block's shape was:

| Field | Type | Required | Meaning |
| --- | --- | :---: | --- |
| `project` | string | | Compose project name. Defaulted to `metadata.name`. |
| `files` | list | ✅ | Base Compose files, release-relative. |
| `profiles` | map | | Named deployment topologies; each a list of *additional* Compose files. |

The version floor is not optional bookkeeping: `runtimes` is an unknown field to
anything older, and under strict decoding an unknown field refuses the whole
manifest — so without the floor your customer gets a report about a typo instead
of an upgrade requirement.

Do not drop `project` on the way. It is the namespace every volume, network and
container of a running deployment lives in, so a release that loses it points
existing installations at storage that does not exist. A `project:` left behind
left behind beside `runtimes:` is refused with the rest of the old block, for
the same reason, and a manager that has recorded what an installation was
created with refuses the change as well.

## requirements

Checked in preflight and reported by `doctor`.

| Field | Type | Meaning |
| --- | --- | --- |
| `architectures` | list | Accepted machine architectures, e.g. `[amd64, arm64]`. |
| `platforms` | list | The operating systems the release is made for: `linux`, `darwin`, `windows`. Absent, `[linux]`. See [Platforms](#platforms). |
| `os` | list | The distributions the release was tested on. Each entry has an `id` and a `version` constraint. A mismatch warns. |
| `tools` | map | Version constraints for external tools, e.g. `docker: ">=24"`. |
| `memory` | size | Minimum RAM, e.g. `2GiB`. |
| `disk` | size | Minimum free disk, e.g. `5GiB`. |
| `cpus` | int | Logical CPUs the release wants. A cgroup quota is honoured where one is in force, so a containerised manager sees what it may actually use rather than what the host has. |
| `ports` | list | Host ports the release publishes, checked free before an `apply` starts anything. Each is `[address:]port[/protocol]`, and may be templated. See [Ports](#ports). |

### Tools per runtime

A runtime can name tools its installations need and the release's other
runtimes do not, such as the Docker and Compose a Compose runtime was tested
with beside a launchd runtime that runs neither:

```yaml
requirements:
  platforms: [linux, darwin]
  tools:
    jq: ">=1.6"
runtimes:
  compose:
    runs_on: [linux]
    files: [compose/compose.yaml]
    requirements:
      tools:
        docker: ">=24"
        compose: ">=2.30"
  launchd:
    files: [launchd/services.yaml]
    backup:
      data: none
compatibility:
  min_manager_version: "0.26.0"
```

An installation is checked for the release's `requirements.tools` and its
runtime's together, in preflight and in `doctor`. A runtime's entry of the
same name replaces the release's constraint for that runtime alone. Here a
Compose installation needs `jq`, `docker` and `compose`, and a launchd one
needs `jq`.

A runtime's `requirements` names at least one tool, and says nothing else. It
needs `compatibility.min_manager_version` of at least `0.26.0`, because an
older manager refuses it as unknown.

### Platforms

A release runs only on the platforms `requirements.platforms` lists:

```yaml
requirements:
  platforms: [linux, darwin]
runtimes:
  compose:
    files: [compose/compose.yaml]
    profiles:
      tun: [compose/tun.yaml]
    platforms:
      tun: [linux]
compatibility:
  min_manager_version: "0.18.0"
```

- **Absent, the list is `[linux]`.** A release that does not declare it is
  refused on a Mac. Add `darwin` once the release runs there.
- **A release not made for the machine is refused.** `init --dry-run`,
  `update` and `rollback` refuse it before they start, exit 9. `init` refuses
  it once it has fetched the release, and leaves nothing installed, exit 11.
  The `system.platform` check in `apply` and `doctor` covers a machine whose
  state arrived another way, such as a Linux backup restored on a Mac.
- **`runtimes.<runtime>.platforms` narrows single profiles.** A profile listed
  there is refused on a platform it does not name, wherever a selection is
  deployed or recorded: `init --profile`, `--profile`, `config set
  installation.profile`, and a recorded selection at `update` and `rollback`.
  Reading, stopping and removing what runs still work, and so does
  `config set installation.profile` to a selection this platform runs. A
  profile not listed runs wherever the release does.
- **Mark a profile `[linux]` when a container on a Mac cannot do what it
  promises.** On a Mac, containers run in the engine's Linux VM, so a
  container's host network and `/dev/net/tun` are the VM's. A TUN profile
  there would route the VM and look like success.

Each list names `linux`, `darwin` or `windows`, at least one, each once. A
profile's list stays within the release's, and names a profile the runtime
declares. Either key needs `compatibility.min_manager_version` of at least
`0.18.0`, because an older manager refuses it as unknown. A release that names
`windows` needs at least `0.27.0`, the first manager that knows it. No runtime
runs on Windows yet, so `init` there refuses every release. `release verify` checks the
shape. It cannot check that a release works on a Mac; [Running a release on a
Mac](../authoring/running-on-a-mac.md) lists what decides that.

`platforms` is not `os`. `os` lists the Linux distributions a release was
tested on. It only warns, and passes when empty. On a Mac it passes, saying the
list names Linux distributions. `os: [darwin]` fails to decode, because each
`os` entry is a mapping with an `id`.

#### Files for some platforms

A runtime file, a profile's file and a `configuration` entry can each name the
platforms they are for. One that names none is for every platform the release
runs on.

```yaml
requirements:
  platforms: [linux, darwin]
runtimes:
  compose:
    files:
      - compose/compose.yaml
      - {file: compose/killswitch.yaml, platforms: [linux]}
configuration:
  - {template: templates/resolv.linux.tmpl, target: /etc/demo/resolv.conf, platforms: [linux]}
  - {template: templates/resolv.darwin.tmpl, target: /etc/demo/resolv.conf, platforms: [darwin]}
compatibility:
  min_manager_version: "0.24.0"
```

- **A file is left out on a platform it does not name.** On a Mac, every
  runtime call gets the files above without `killswitch.yaml`, the rest in
  the order written. `apply` removes the containers a left-out file defined,
  as it removes any orphan.
- **An entry is rendered only on the platforms it names.** On a Mac, the
  target of a `[linux]` entry is not the release's. It is not written, `config
  diff` does not compare it, the attestation does not digest it, and a file the
  operator keeps there stays theirs.
- **Two entries may name one target when no platform renders both.** Load
  refuses two that one platform would both render, when either names its
  platforms.
- **A file restricted to a platform is not a profile narrowed to one.** A Mac
  refuses a profile narrowed to Linux. A file restricted to Linux is left out
  on a Mac, and what lists it still runs there without it.

Each list names `linux` or `darwin`, at least one, each once, and stays within
`requirements.platforms`, or within the runtime's `runs_on` when it has one. A
profile's file stays within the profile's platforms too. A mapping names its
platforms. `{file: x}` alone is refused, since `x` is how a file for every
platform is written. No platform the release runs the runtime on may be left
with no file in `files`, and no profile may be left with none where it runs:
narrow the profile instead. A runtime that never runs on a
platform, Quadlet on a Mac, needs no `platforms` on its files. Either key needs
`compatibility.min_manager_version` of at least `0.24.0`, because an older
manager cannot decode it.

#### Hooks for some platforms

An operation step, a preflight check and a health check can each name the
platforms they run on. One that names none runs on every platform the release
runs on. No hook runs on Windows yet, so a release that lists `windows` narrows
each hook to the others. A `backup`, `restore` or `migrate` hook needs no
narrowing when no runtime the release runs on Windows keeps data
(`runtimes.scm.backup.data: none`, and every other runtime narrowed off
Windows with `runs_on`), since it never runs there:

```yaml
requirements:
  platforms: [linux, windows]
operations:
  migrate:
    kind: hook
    command: [hooks/migrate]
    platforms: [linux]
health:
  checks:
    - name: api
      type: http
      url: http://127.0.0.1:18080/health
    - name: queue
      type: command
      command: [hooks/queue-depth]
      platforms: [linux]
compatibility:
  min_manager_version: "0.27.0"
```

- **A step, check or health check is skipped on a platform it does not
  name.** On Windows, the release above migrates nothing and checks only
  `api`. A backup or a restore with no step that runs there is the same as
  one the release does not declare.
- **A backup taken where its hook does not run holds no dump.** Where the
  release narrows its `backup` step and runs a `restore` hook, `morzer restore`
  refuses such a backup before anything stops, since the hook would find
  nothing to put back. `--component volumes` puts back its volumes alone.
- **A hook that would run on Windows is refused when the release loads.**
  That is a hook with no `platforms` in a release that lists `windows`, or
  one whose `platforms` names `windows`. A health check of type `http` or
  `tcp`, and a `runtime-service` step, are not hooks: they run on Windows
  unnarrowed.

Each list names `linux`, `darwin` or `windows`, at least one, each once, and
stays within `requirements.platforms`. Any of them needs
`compatibility.min_manager_version` of at least `0.27.0`, because an older
manager refuses it as unknown.

### Ports

Each entry names a host port the way a Compose file publishes one, without the
container side:

```yaml
requirements:
  ports:
    - "80"
    - "{{ .Parameters.https_port }}"
    - "{{ .Parameters.listen }}:443"
    - '{{ if has "mkcp" .Profiles }}{{ .Parameters.kcp_port }}/udp{{ end }}'
    - '{{ if has "xdns" .Profiles }}53/udp{{ end }}'
compatibility:
  min_manager_version: "0.18.0"
```

- **`[address:]port[/protocol]`.** The address is an IP literal, an IPv6 one in
  brackets: `203.0.113.11:443`, `[2001:db8::1]:443`. The protocol is `tcp` or
  `udp`, and `tcp` when absent. A bare port is TCP on every address, as
  before. A port range, `sctp`, a host name, an IPv6 address without brackets
  and a zone are refused.
- **An empty address is every address**, as Compose reads `":443:443"`. So
  `"{{ .Parameters.listen }}:443"` with `listen` empty means the same as the
  Compose file's `${LISTEN}:443:443`.
- **A template sees `.Parameters` and `.Profiles`**, the installation's
  selection in layering order, with `has` as the configuration templates have
  it: `has "xdns" .Profiles`. A `health.checks[].url` sees the same, so a
  profile that moves a port can move its health URL with it.
- **A templated entry that renders empty requires nothing**, which is how a
  port only a profile publishes is declared. A literal empty entry is refused.
- **An address, a protocol, or `.Profiles` and `has`** in either field need
  `compatibility.min_manager_version` of at least `0.18.0`. So does a templated
  entry that writes `:`, `/` or `[` beside its template, as
  `"{{ .Parameters.listen }}:443"` does. An older manager refuses all of them;
  `release verify` names the version. A lone `"{{ .Parameters.port }}"` needs
  no floor.

Before an `apply` starts a project that is not running, `network.ports` binds
each entry on its own address and protocol, and closes it at once. It fails, and
`apply` starts nothing, when:

- **the port is in use:** `port 203.0.113.11:443/tcp already in use`. `ss
  -tulnp` shows what holds it;
- **the address is not this machine's:** `203.0.113.11 is not an address of
  this machine`, naming the parameter the entry reads, if any. Compose would
  fail the same way, after the old containers had stopped;
- **the bind fails another way,** such as a port below 1024 for a manager that
  is not root, which is reported as itself and never as "in use".

An entry with an address binds that address's family alone, so `[::]:443` is
free beside an IPv4 listener on 443, as Docker publishes `::` on IPv6 alone. A
UDP port is bound as Docker binds it, sharing it with a socket that allows
sharing. So systemd-resolved's stub listener on `127.0.0.53:53` leaves `53/udp`
free, and Docker publishes it beside the stub. TCP port 53 stays in use there.

`machine.ports` in `doctor` counts two installations as colliding only on one
protocol and port, and only where their addresses overlap: either is every
address, both are the same address, or one is `0.0.0.0` or `::` beside an
address of its family. Two installations on 443 at `203.0.113.10` and
`203.0.113.11` collide with nobody. [Sharing a machine with a web
server](../authoring/sharing-a-machine.md) shows both ways to run beside one the
operator already has.

## bundle

What the release says about its own packaging, as distinct from what it needs
of the host.

| Field | Type | Meaning |
| --- | --- | --- |
| `uncompressed_size` | size | What the archive expands to, e.g. `12GiB`. Raises the extraction ceiling for a bundle carrying container images. |

A separate block from `requirements` on purpose: everything there describes the
*host*, and this describes the *artefact*.

!!! warning "It can only ever lower the limit"

    This value is read out of the tar stream **before the signature is
    checked**, so it is attacker-controlled input in the strictest sense. The
    effective limit is `min(declared, hard cap)` — a declaration is a request
    for a smaller budget than the manager allows, never permission to exceed
    it. A bundle needing more than the cap is refused, and raising the cap is a
    change to morzer rather than something a bundle can ask for.

    Omitting it means the **default** ceiling, not "unbounded". A missing field
    must never be the permissive reading of anything that gates untrusted
    bytes.

## parameters

What an operator may change, and nothing else. Each entry declares a `type`, an
optional `default`, and — for an enum — the `values` it accepts.

```yaml
parameters:
  http_port:
    type: port
    default: 18080
    description: Port the application is published on
    services: [app]
  log_level:
    type: enum
    values: [debug, info, warn, error]
    default: info
    services: [app]
```

| Field | Type | Required | Meaning |
| --- | --- | :---: | --- |
| `type` | string | ✅ | One of `port`, `int`, `bool`, `string`, `enum`, `duration`, `bytes`, `text`. `text` needs `min_manager_version` 0.15.0; see [below](#text-parameters). |
| `default` | string | | Used when the operator sets nothing. `default: ""` is a default too, the empty string, so `init` does not ask for it; only a parameter with no `default` is asked for. Validated against `type` at `release verify`, an empty one included, so a `port` cannot default to empty, and an `enum` can only when its `values` list `""`. A manager before 0.18.0 reads `default: ""` as no default. |
| `required` | bool | | The operator must supply a value. Declaring it alongside a `default`, an empty one too, is a validation error. |
| `description` | string | | Shown when a value is refused, so the operator learns what is accepted, and by `config list --describe`. |
| `values` | list | | The permitted set. Required for `enum`, an error for anything else. |
| `services` | list | | Services to re-create when the value changes, except one behind a profile that is not active. Empty means the change needs a full `apply`. |

A declared parameter reaches three places, all under the same name:

| Consumer | Form |
| --- | --- |
| Compose files | `<PRODUCT>_PARAM_<NAME>` |
| Configuration templates | `.Parameters.<name>` |
| Hooks | `<PRODUCT>_PARAM_<NAME>` |

Every declared parameter is always exported, holding its default when the
operator has set nothing — so a Compose file's `:-` fallback is belt-and-braces
rather than the actual source of the value.

!!! danger "Parameters are not secrets"

    A parameter's value is visible in `docker inspect`, in `status --json`, in
    the journal, and in `installation.yaml` in the clear. Anything that must
    not be is a [secret](../authoring/index.md), which has its own declared,
    audited path and is rendered to tmpfs as a file.

### Text parameters

`type: text` holds several lines that are not secret, such as routing rules,
an allow list or a fragment of the product's own configuration:

```yaml
compatibility:
  min_manager_version: "0.15.0"

parameters:
  rules:
    type: text
    description: Routing rules, one per line
    services: [app]
```

**A release declaring one needs `min_manager_version: "0.15.0"` or later.** An
older manager refuses the type as unknown, and `release verify` refuses a
manifest that declares it below that version.

A value is UTF-8 text of at most 64 KiB. Line endings become LF and trailing
newlines are removed; nothing else is trimmed, so indentation survives. A NUL
byte or invalid UTF-8 is refused. The limit exists because every parameter is
in the environment of every Compose call and hook, and Linux refuses to start a
process whose one environment variable is 128 KiB.

A default written as a `|` block ends in a newline, which is removed like any
other trailing newline. Templates read the value whole, or line by line with
[`lines`](variables.md#lines). Compose and hooks get it as
`<PRODUCT>_PARAM_<NAME>`, newlines included. An operator sets one with
[`config set --set-file` or `config edit`](parameters.md#text-values).

### required

Without it, a parameter with no default resolves silently to the empty string —
so a vendor could declare a knob that exists to be an operator choice and had
no way to say the choice was not optional, while a *secret* could be required
all along.

`required: true` **and** a `default` is refused. It is a vendor saying two
contradictory things, and picking a winner silently would leave them believing
they had made the choice mandatory.

An unset required parameter fails preflight, so it is refused by `init`, by
`config unset`, and by `apply`. That last one is deliberate: a release that
introduces a required parameter fails to deploy rather than deploying with an
empty value the product then misreads, and the currently running release keeps
serving. A release that adds one is installed with its value, which `update`
records once it succeeds, and an update without it is refused before anything
stops:

```sh
morzer update ./demo-1.4.0.tar.zst --set admin_email=ops@example
```

An unattended update cannot give a value, so it leaves such a release staged and
names the parameter.

See [Parameters](parameters.md) for the operator's side.

## images

A map of logical name to image reference. **Every reference must be pinned by
digest**:

```yaml
images:
  app: registry.example/demo/app@sha256:0000…0001
```

A bare tag is rejected. An unpinned image makes a release mutable, and a mutable
release makes rollback meaningless — the same version could produce a different
system on a different day.

**The key** is lowercase letters, digits and hyphens, starting and ending with a
letter or digit — the same rule parameters carry, and for the same reason: it
becomes the tail of `<PRODUCT>_IMAGE_<NAME>`, which your Compose file
interpolates. Dots and underscores are refused because the variable name folds
both to `_`, so `web-ui` and `web.ui` would name the same variable and one
pinned reference would silently overwrite the other.

### Where the bytes come from

An entry may instead be a mapping, which adds one field:

```yaml
images:
  db: postgres@sha256:0000…0002              # pulled, as above
  app:
    ref: registry.example/demo/app@sha256:0000…0001
    from: bundle                             # travels inside the bundle
```

| Field | Type | Meaning |
| --- | --- | --- |
| `ref` | string | The image reference, pinned by digest. Same rule as the scalar spelling. |
| `from` | string | `registry` (default) or `bundle`. |

Both spellings exist because most images are never bundled, and making every one
of them carry a `from:` to say so is noise in the file you read most.

`from: bundle` means the image travels in the bundle as an OCI layout under
`images/`, covered by the same `SHA256SUMS` and signature as every other file —
so a customer installs a release containing your private images without ever
holding credentials for the registry they came from. **Per-image**, so a release
bundles what is private and keeps pulling `postgres` from Docker Hub.

`ref` stays a real image reference in both spellings. It is interpolated into
Compose as `<PRODUCT>_IMAGE_<NAME>`, so it must remain something the daemon can
resolve — which is why the source is a separate field rather than a scheme on
the reference the way `update` references are spelled.

An unrecognised `from` is refused rather than defaulted. The two plausible
typos — `bundled`, and `from` under the wrong image — both fail towards a
release you believe ships its own bytes and does not, which surfaces as a
credential failure on your customer's machine.

See [bundled images](../authoring/bundled-images.md) for the layout, what
`release verify` checks, and how to produce one.

## configuration

A list of templates rendered onto the host.

| Field | Type | Required | Meaning |
| --- | --- | :---: | --- |
| `template` | path | ✅ | Release-relative template file. |
| `target` | path | ✅ | Absolute destination on the host, [under the installation's root](#where-a-target-is-written) where it has one. Two entries may not name one file, however it is spelled, unless no platform renders both. |
| `mode` | quoted octal | | File mode. Default `"0640"`. |
| `platforms` | list | | The platforms the entry is rendered on. Absent, every platform the release runs on. See [Files for some platforms](#files-for-some-platforms). |

Rendered files contain *paths* to secrets, never secret values.

### Where a target is written

A target is written under the root of the tree the installation lives in:

| Installation | `/etc/<product>/x.json` is written to |
| --- | --- |
| The system's, on Linux or a Mac | `/etc/<product>/x.json`, as the manifest names it |
| The system's, on Windows | `%ProgramData%\morzer\etc\<product>\x.json` |
| [Your own user's](../operating/running-as-your-own-user.md) | `$XDG_DATA_HOME/morzer/etc/<product>/x.json`, where `$XDG_DATA_HOME` is `~/.local/share` when it is unset |
| One `--config` names as `<tree>/etc/<product>/installation.yaml` | `<tree>/etc/<product>/x.json`, on every platform |

So a service should not count on the path the manifest names. For
`/etc/<product>/application.yaml`, mount
[`<PRODUCT>_CONFIG_FILE`](variables.md), which is that file in any
installation.

A target the installed release does not declare may already hold a file the
operator wrote. The update keeps a copy before replacing it, and an unattended
update waits for an operator instead. Pick a target path that will not clash
with a file someone keeps by hand. See
[Updating](../operating/updating.md#a-file-where-the-new-release-puts-a-new-one).

The quotes on `mode` are load-bearing. YAML reads an unquoted `0640` as the
decimal number 416, which is the permission `0416` — owner read-only, group
execute-only, other read/write. Unquoted modes are refused rather than applied,
so a manifest that gets this wrong fails to load instead of installing a file
with permissions nobody chose.

## secrets

| Field | Type | Meaning |
| --- | --- | --- |
| `source` | path | Absolute path to the encrypted state, e.g. `/etc/demo/secrets.sops.yaml`. |
| `render_to` | path | Absolute tmpfs directory the decrypted values are written to. |
| `schema` | path | Release-relative [secret schema](#the-secret-schema). |

## operations

A map of operation name to how it runs. The manager runs four operations,
`migrate`, `smoke_test`, `backup` and `restore`, and refuses a manifest that
declares any other name, since an operation under a misspelled or invented name
would never run.

| Field | Type | Meaning |
| --- | --- | --- |
| `kind` | enum | `hook` — an executable in the release, run under the [hook ABI](hooks.md); or `runtime-service` — a one-shot container from the Compose project, for `migrate` only. `smoke_test`, `backup` and `restore` must be hooks. |
| `command` | list | For `hook`: argv, release-relative. Not allowed for `runtime-service`. |
| `service` | string | For `runtime-service`: the Compose service to run. Not allowed for `hook`. |
| `timeout` | duration | Time budget. Default `10m`. |
| `restartable` | bool | For `restore` only: the hook, cut off part way, may be run again from the start, so [`restore --resume`](commands.md#restore) runs it again instead of refusing. Default `false`. Declared at all, `false` included, it needs `min_manager_version` 0.14.0: an older manager refuses the key. |
| `platforms` | list | The platforms the step runs on. Absent, every platform the release runs on. See [Hooks for some platforms](#hooks-for-some-platforms). |

The two kinds are not collapsed into one field because their failure semantics
differ: a hook runs on the host and sees the host's filesystem, a runtime
service runs on the application network and sees the container's.

A runtime service starts the services it `depends_on` first, and waits for any
condition it names, so a migration service can reach the database on a first
install, before the deployment's other services have ever started. A dependency
behind a profile the deployment does not activate is removed once it exits 0. On an update,
a dependency whose configuration changed is recreated at that point, so
migrations run against the new release's database service. Exit `2` means
"nothing to do", as it does for a hook. Any other non-zero exit fails the step,
and the error quotes the last few lines the container printed, on either
stream, because the container is removed when it exits and its full output is
shown only under `--verbose`. It is told which operation is running
it and which version that replaces, through the
[hook ABI variables a container can use](hooks.md#a-migration-service).

### Several migrate steps

`migrate` alone may list several steps instead of one. They run in order, on
`apply` and on every `update`, after images are pulled and before services
start:

```yaml
compatibility:
  min_manager_version: "0.4.0"

operations:
  migrate:
    - kind: runtime-service
      service: flyway
      timeout: 15m
    - kind: runtime-service
      service: bootstrap
```

Every step is a migration as far as failure goes. If any of them fails, the
ones before it have already changed the database, so the operation stops for
manual intervention ([exit 12](exit-codes.md)) rather than rolling back. Write
each step so that running it again is harmless: a step after a failed one runs
again on the next attempt, and every step runs again on every `apply`.

**A list needs `min_manager_version: "0.4.0"` or later**, and a manifest with a
list that declares less is refused. A manager older than 0.4.0 cannot read the
list. The declaration is what makes it refuse the bundle as needing a newer
manager, instead of reporting a malformed operation.

## tasks

A map of task name to a command an operator runs on demand with
[`morzer task run`](commands.md#task): filling a sandbox with demo data,
unlocking a user, rebuilding a search index, printing a diagnostic report. Each
runs as a one-shot container of a service from the release's runtime
configuration, through the image's entrypoint, as an operation under the
deployment lock.

```yaml
compatibility:
  min_manager_version: "0.8.0"

tasks:
  seed:
    description: Fill an empty database with demo data
    service: backend
    command: [seed]
    args: true
    modes: [dev]
    timeout: 10m
```

| Field | Type | Required | Meaning |
| --- | --- | :---: | --- |
| `service` | string | ✅ | The service to run. One behind a Compose profile that is not active is run too, as `compose run` starts it when named. |
| `command` | list | ✅ | The command, replacing the service's own; the first entry names the program. The image's entrypoint still runs, so a wrapper that loads `*_FILE` secrets does its work. |
| `description` | string | | One line of at most 200 characters, with no control characters, shown by `morzer task list`. |
| `args` | bool | | Whether an operator may append arguments after `--`. Default `false`, and arguments to a task without it are refused. |
| `modes` | list | | The machine modes the task may run on: `dev`, `production`. Absent means every mode. |
| `timeout` | duration | | Time budget. Default `10m`. |
| `inputs` | map | | Files an operator passes with `task run --input <name>=<path>`. See [Inputs](#inputs). |

Names are lowercase letters, digits and dashes, starting with a letter, so a
name is typed on a command line without quoting.

**`modes` is a refusal, not a warning.** A task listing `[dev]` is refused on a
production machine by name, before anything runs, and `--force` does not
override it. A machine's mode is fixed when it is created.

A task runs whether or not the deployment is up: the container starts the
services it `depends_on` first, as a migration service does. A dependency
behind a profile the deployment does not activate, such as a chain of one-shot
jobs a reset task waits on, is removed once it exits 0, with the task's own
container. One that fails stays, for `docker compose logs`. It gets the same
[hook ABI variables](hooks.md#a-migration-service), with `OPERATION_TYPE` and
`PHASE` set to `task`. Any non-zero exit fails it, `2` included; "nothing to
do" belongs to migrations.

The operator sees a task's output only when they ask, with `task run --output`,
`--verbose` or `--json`, or the end of its stderr when it fails. A task whose output is
the point, a report, should say so in its `description`.

**Tasks need `min_manager_version: "0.8.0"` or later**, and a manifest declaring
tasks with less is refused. A manager older than 0.8.0 cannot read `tasks:`, and
the declaration makes it refuse the bundle as needing a newer manager instead of
reporting an unknown field.

### Inputs

A task that needs a file from the operator, a data snapshot to load or a CSV to
import, declares it under `inputs`:

```yaml
compatibility:
  min_manager_version: "0.11.0"

tasks:
  restore:
    service: worker
    command: [restore, "{inputs.snapshot}"]
    inputs:
      snapshot:
        description: Catalogue snapshot (JSONL)
        max_size: 2GiB
```

| Field | Type | Meaning |
| --- | --- | --- |
| `description` | string | One line of at most 200 characters, shown by `morzer task list` and in the refusal when the input is missing. |
| `max_size` | size | The largest file accepted, such as `2GiB`. Absent, or `0`, means only the free disk space bounds it. |

Input names are lowercase letters, digits and underscores, starting with a
letter. Every declared input is required.

The operator's file is copied for the run and mounted read-only at
`/morzer/inputs/<name>`, readable by any user in the image. The task finds it in
two ways:

- `{inputs.<name>}` anywhere in an element of `command` is replaced by that
  path, so `[restore, "{inputs.snapshot}"]` and `["--file={inputs.snapshot}"]`
  both work. Only the release's own `command` is substituted, never the
  operator's arguments after `--`.
- The variable `MORZER_INPUT_<NAME>`, the name upper-cased, holds the same path,
  for a command that reads its environment: `MORZER_INPUT_SNAPSHOT`.

A `{inputs.<name>}` that names no declared input, or one left unterminated, is
refused by `release verify`.

**Inputs need `min_manager_version: "0.11.0"` or later**, for the same reason
tasks need 0.8.0.

## preflight

A map of check name to an executable the bundle ships, which the manager runs
beside its own preflight checks before an operation changes the deployment, and
in `doctor`. It is for what `requirements` cannot state: a kernel setting the
product needs, a host it must resolve, a driver.

```yaml
compatibility:
  min_manager_version: "0.12.0"

preflight:
  max-map-count:
    description: the kernel allows enough memory maps for the search index
    command: [hooks/preflight, max-map-count]
    fatal: true
    timeout: 30s
    remedy: run `sysctl -w vm.max_map_count=262144` and persist it in /etc/sysctl.d
```

| Field | Type | Required | Meaning |
| --- | --- | :---: | --- |
| `description` | string | ✅ | The line `doctor` prints for the check. One line of at most 200 characters, with no control or formatting characters. |
| `command` | list | ✅ | An executable in the bundle and its arguments, resolved against the release root as every hook is. A missing file, or one without the executable bit, is refused when the bundle loads. |
| `fatal` | bool | | Whether a failure refuses `apply` and `update`. Default `false`, and a failure only warns. |
| `timeout` | duration | | Time budget. Default `30s`, at most `2m`. |
| `remedy` | string | | What the operator should do about a failure, shown with it. One line of at most 200 characters, with no control or formatting characters. |
| `platforms` | list | | The platforms the check runs on. Absent, every platform the release runs on. See [Hooks for some platforms](#hooks-for-some-platforms). |

Names follow the rule for task names. The checks run in name order, after the
manager's own, and all of a bundle's checks may take at most `5m` between them.
A check is run under the [hook ABI](hooks.md#a-preflight-check): exit `0`
passes, `2` means the check does not apply on this machine, and anything else
fails, quoting what it wrote to the result descriptor, or else its stderr, with
any escape sequence or control character removed.

Where a check that is `fatal` refuses:

| Operation | A failing fatal check |
| --- | --- |
| `apply`, a first install | Refuses with [exit 3](exit-codes.md), listed with any of the manager's own blockers. Nothing has changed. |
| `update` | Refuses with exit 3. The checks are the new release's, and the current release keeps running. They run where the manager's own checks do, after the pre-update backup and staging. |
| boot, `start`, `rollback`, `rollback --restore` | Warns. Each brings back a release that already ran on this machine, and a check that refused there could keep the product down with no way back. |
| `doctor` | Fails, as any failing check does. One that is not fatal warns, and `doctor` exits 0. |

`config set` and `restore` do not run preflight checks, the manager's or the
vendor's, and neither does a plan (`--dry-run`).

**A check must not change the machine.** `doctor` runs it without the
deployment lock, possibly while an operation is running, and every morning on a
machine with a [scheduled doctor](../operating/notifications.md#the-scheduled-doctor).

**Checks need `min_manager_version: "0.12.0"` or later**, for the same reason
tasks need 0.8.0: a manager older than 0.12.0 cannot read `preflight`. It has to
refuse the bundle rather than skip the checks, since one that skipped them would
install onto the machine they exist to refuse.

## boot

A list of commands the bundle ships, each run once at every boot of the host,
at a stage it names. It is for what has to happen before the release's own
services exist: loading a kernel module, setting a sysctl, preparing a device
the containers bind, or a firewall rule that must be in place before the
network comes up.

```yaml
boot:
  - name: killswitch
    stage: before-network
    command: [hooks/boot-killswitch]
    undo: [hooks/boot-killswitch, --off]
    profiles: [tun]
    timeout: 10s
  - name: modules
    stage: before-services
    command: [hooks/load-modules, --wait]
    on_failure: hold-services
```

| Field | Type | Required | Meaning |
| --- | --- | :---: | --- |
| `name` | string | ✅ | The step's name, unique in the list. Names follow the rule for task names. |
| `stage` | string | ✅ | When the step runs: `before-network` or `before-services`. Anything else is refused when the bundle loads. |
| `command` | list | ✅ | An executable in the bundle and its arguments, resolved against the release root as every hook is. A missing file, or one without the executable bit, is refused when the bundle loads. |
| `undo` | list | | An executable in the bundle and its arguments, checked as `command` is, that undoes what the step did. It runs when the step's unit stops: when the step is taken away, when `morzer stop` keeps the product down, after a run that failed or timed out, and before the step runs again on `systemctl restart`. See [below](#undoing-a-step). |
| `profiles` | list | | The step is installed while the installation's profiles include one of these. Absent, under every selection. Each must be a profile the release declares. |
| `platforms` | list | | The platforms the step is for, out of `requirements.platforms`. Absent, the release's own. `linux` is the only one a step can name. |
| `timeout` | duration | | Bounds the step's run and its stop, each, and its `undo`. Default `30s`, at most `2m`. |
| `on_failure` | string | | `continue`, the default: the failure is logged and boot goes on. `hold-services`: while the step has failed at this boot, the installation's services are not brought up. Refused at `before-network`. See [below](#holding-the-services). |

The stages:

| Stage | When the step runs |
| --- | --- |
| `before-network` | Before the host's own network stack configures an interface. A step there never holds boot back: a host that cannot reach the network cannot be reached to fix. |
| `before-services` | After the network and the container engine are up, before the installation's own start at boot. |

Steps at one stage run in the order the list gives, each after the one before
it, and one that fails does not stop the next. Each stage's steps may declare
at most `5m` between them, each step's timeout counted twice, since its run and
its stop are each bounded by it, and twice more for a step with an `undo`, whose
run and stop are bounded by it too. A step is installed as a unit of the system's
systemd, named `<installation>.boot-<name>.service`, beside the installation's
own units, and it follows the applied release and profiles: `apply`, `update`,
`rollback` and a profile change write the steps the new state declares and take
away the rest, and `installation remove` takes them all. Writing a step never
runs it; it first runs at the next boot.

A step runs as root, from the release's own directory, under the [hook
ABI](hooks.md#a-boot-step) less what has no meaning at boot, and is told no
secret. Its exit status is its result: `0` and `2` succeed. Nothing changes for
a release that declares no step. A release that declares one needs
`compatibility.min_manager_version` of at least `0.23.0`, since an older
manager does not install it.

**Steps run on Linux under the system's systemd alone.** A release made for
Linux and macOS narrows each step with `platforms: [linux]`, a [user
installation](../operating/running-as-your-own-user.md) refuses a selection
that would install one, and on a machine that manages no units (no systemd, or
`init --install-units=false`) the steps are not installed and `apply` says so.
How to write one is in the [authoring guide](../authoring/hooks.md#boot-steps).

**`before-network` is only as early as the host's network stack allows.** It
holds back systemd-networkd and NetworkManager, which order themselves after
`network-pre.target`. An interface the initrd brings up is up before any step
runs: Ubuntu 26.04's cloud images do this by default. See the [authoring
guide](../authoring/hooks.md#the-gap-before-network-cannot-close).
`morzer doctor` warns where the kernel command line or the initrd's modules
say the initrd brings up the network.

### Holding the services

A `before-services` step with `on_failure: hold-services` keeps the
installation's services down while it has failed at this boot. The boot job
stops the services and exits `12` naming the step, and systemd does not start
it again. It stops them because the engine may already have started some: a
service it restarts on its own, as it does one with `restart: unless-stopped`,
starts with the engine, before the step runs, and runs until the boot job
stops it. A service with `restart: on-failure` starts with the engine only
when it last exited with an error, and one with no restart policy is never
started before the step. The boot job records no stop, so `apply` is not refused for one. An
operator's `apply`, `start` or `restart`, an `update` and a `rollback` refuse
while the step's unit is failed.
The remedies are the step's own:

- `systemctl restart <unit>` runs the step again;
- `systemctl reset-failed <unit>` goes on without the step at this boot, which
  is how a broken step's fixed release is installed: the update that fixes it
  refuses until the unit is reset.

Then `systemctl restart <installation>.service` runs the boot job again, which
brings the services up and clears its own failure.

A step that has not run, as one an update just added has not, holds nothing.
Nothing unattended resets a failed step. `morzer doctor` fails while a step
holds the services.

### Undoing a step

systemd runs a step's `undo` when its unit stops, with the step's environment
as it is at that moment. A step that failed part way is undone at once, before
the next stage starts; one that succeeded is undone when the manager stops its
unit, to take it away or because `morzer stop` keeps the product down. An
`undo` that fails there is reported naming the unit's journal, and what the
step did stays until the next boot. A `before-services` step's `undo` also runs at every
shutdown; a `before-network` step's does not, so a kill switch stays in force
until the kernel halts. How to write one is in the [authoring
guide](../authoring/hooks.md#undoing-a-step).

## backup

What the manager may do about the project's named volumes, which it captures
itself rather than through the backup hook, whether the product's backups
belong off the machine, and whether the product keeps any data at all.

| Field | Type | Meaning |
| --- | --- | --- |
| `volumes` | map | Keyed by the volume's name in the Compose `volumes:` block. |
| `off_machine` | `expected` | The product's data cannot be rebuilt, so its backups belong off the machine. Optional; see [below](#off-machine-backups). Needs `compatibility.min_manager_version` 0.20.0. |
| `data` | `none` | The product keeps no data, so a backup that captured none of it is accepted. Optional; see [below](#a-product-that-keeps-no-data). Needs `compatibility.min_manager_version` 0.20.0. |

Each entry takes one field, and it is **required** — an entry that names a
volume without saying anything about it is refused at load. Leaving the volume
out of the map entirely is how you ask for the default:

| Field | Type | Required | Meaning |
| --- | --- | :---: | --- |
| `consistency` | enum | ✅ | `cold`, `hot` or `exclude`. |

| Value | Meaning |
| --- | --- |
| `cold` | The services mounting the volume are stopped for the copy. The default, and correct for every volume. |
| `hot` | The vendor claims a copy taken while the product runs is usable. True for write-once files, false for anything with a write-ahead log. |
| `exclude` | The manager never reads or writes this volume. Expected for a database's storage, which the backup hook owns. |

```yaml
backup:
  volumes:
    uploads:    { consistency: hot }
    caddy_data: { consistency: hot }
    pgdata:     { consistency: exclude }
```

The map is partial: declare only the volumes that need something other than the
default of `cold`. A volume named here that the project does not declare is
ignored by the backup, and reported by `morzer doctor` — a typo in this map
otherwise does nothing at all, which for an intended `exclude` means the
manager captures a database volume the hook already owns.

`hot` is a claim about the product, not a performance hint — see
[declaring volume consistency](../authoring/backing-up-volumes.md) for what it
commits a vendor to. Bind mounts are never captured and have no declaration.

### Off-machine backups

```yaml
backup:
  off_machine: expected
compatibility:
  min_manager_version: "0.20.0"
```

On a machine with no [backup target](backup-targets.md), `morzer doctor` then
warns at `backup.target-reachable` and names `morzer backup target add`. A
product that does not declare it gets OK there. An unreachable target fails the
check either way. The key takes `expected` only: leave it out for any other
product.

It is a warning, not a refusal. `init` still installs on a machine with no
target, because one is often added minutes later. The machine's
[fleet row](fleet.md#the-backup-block) says `expected: true`, so an authority
can find such a machine without reading the manifest.

A manifest that declares it needs `compatibility.min_manager_version` of at
least 0.20.0. An older manager refuses the key as unknown.

### A product that keeps no data

```yaml
backup:
  data: none
compatibility:
  min_manager_version: "0.20.0"
```

For a product with nothing worth restoring, such as a status page that keeps
its state in memory. Its backups are then accepted with no product data in
them. Each still holds `config` and, when the installation has a recovery key,
`export`, which is what
[recovering a lost machine](../operating/recovering-a-lost-machine.md) imports.
So `update`, an unattended update, `morzer backup` and the nightly timer need no
`--force`. `morzer restore` of such a backup says it holds no product data and
restores nothing.

The key cannot hide data. `release verify` refuses it beside:

- a `backup`, `restore` or `migrate` operation;
- `backup.volumes` or `backup.off_machine`;
- `compatibility.database_schema_min`, `database_schema_max` or
  `database_schema_produces`;
- a named volume the bundle's files define: a key under a Compose file's
  top-level `volumes:`, an external one included, a Quadlet `.volume` unit, or a
  `Volume=` whose source is a name, `%N` and the other name specifiers
  included.

A named volume the files cannot show, such as one a remote `include` defines, is
captured anyway, and `morzer doctor` warns at `backup.volume-coverage`. A bind
mount is never captured, with the key or without it, so declare `none` only for
a product that keeps nothing on one either.

A manifest that declares it needs `compatibility.min_manager_version` of at
least 0.20.0. An older manager refuses the key as unknown.

### Data per runtime

A runtime can say that its installations keep no data while the release's
other runtimes keep theirs:

```yaml
runtimes:
  compose:
    files: [compose/compose.yaml]
  launchd:
    files: [launchd/services.yaml]
    backup:
      data: none
backup:
  volumes:
    cache: {consistency: hot}
compatibility:
  min_manager_version: "0.25.0"
```

An installation keeps no data when the release declares `backup.data: none`
or its runtime does. The release-wide keys the section above refuses beside
`backup.data: none` stay allowed beside a runtime's. They serve the other
runtimes, and do not apply to one that keeps no data. Its installations:

- run no `backup`, `restore` or `migrate` operation, as if the release
  declared none, so **a `backup` operation written for Compose is not run on
  launchd**;
- read no `backup.volumes`, and report no `backup.off_machine` expectation in
  `doctor` or the fleet row;
- see `compatibility.database` as `none` and no `database_schema_*` bounds,
  so no schema gate of `update`, `rollback` or an unattended update holds
  them.

`release verify` refuses a named volume only in the files of a runtime that
keeps no data. It still requires `none`, for the release or the runtime, of a
runtime that can hold no volume, such as `launchd`. `release show` notes
each runtime that keeps no data.

The value is `none`, and a runtime's `backup` says nothing else. It is
refused beside the release's `backup.data: none`, which says it for every
runtime, and on every runtime the release declares, which is the release's
key. It needs `compatibility.min_manager_version` of at least `0.25.0`.

## managed

What a desired-state document an authority publishes may change on an
installation that follows it. Absent, nothing is: a release opts in name by
name, because only the vendor knows which values are safe to take from
elsewhere.

```yaml
managed:
  parameters: [dotdash_servers, dotdash_port, site]
  secrets: [vless_clients, dotdash_short_id]
  settings: [installation.profile, installation.domains]
compatibility:
  min_manager_version: "0.16.0"
```

| Field | Type | Meaning |
| --- | --- | --- |
| `parameters` | list | Parameters a document may set or unset. Each must be declared under `parameters`. |
| `secrets` | list | Secrets a document may set or unset. Each must be declared by the secret schema, which `release verify` checks. |
| `settings` | list | Settings a document may change: `installation.profile` and `installation.domains`, and no other. Trust, update, sync and policy settings, recipients and targets are never manageable, whatever a release lists. |

A document naming anything outside these lists is refused whole, unless the
release the channel has staged lists it: a value for a name only that release
lists waits for it, so an authority can give it before the release is
installed. See
[names for the staged release](desired-state.md#names-for-the-staged-release).
Name a
parameter here only if its value is safe to take from an authority: one that
reaches a command line hands whoever holds the authority's key code execution
on the machine.

A release declaring `managed` needs `compatibility.min_manager_version` of at
least `0.16.0`. The manifest is decoded strictly, so an older manager refuses
the field rather than ignoring it.

## published

The task whose output is this machine's facts, which it publishes to the
authority it follows: what the authority needs to address documents to this
machine and to others about it, such as a public key and the address it is
reached at.

```yaml
published:
  task: relay-entry
compatibility:
  min_manager_version: "0.16.0"
```

| Field | Type | Meaning |
| --- | --- | --- |
| `task` | string | Required. A task the release declares under `tasks`. It runs with no arguments and no inputs, so it must take none, and on every machine, so its `modes` must not leave one out. Its stdout is the facts, at most 64 KiB. |
| `refresh` | string | `publish` also runs the task before every [`fleet publish`](fleet.md), the hourly timer's and an operator's, for facts that change while the installation does not, such as a canary's view of the relay it watches. Absent, the task runs after operations only. |
| `refresh_every` | duration | With `refresh: publish`, how old the facts may grow before a publish runs the task again, such as `1h`. Counted from the last run that printed them, changed or not; a publish before then carries the facts the machine has. Absent, every publish runs it. |

The task runs after every successful apply, start, update, rollback, restore
and configuration change, on a machine that sets `sync.recipient`. Never after
`init`, which starts nothing, while a task may start the services it needs. Its
output is encrypted to that recipient and signed with the machine's key, and
published beside the machine's [fleet row](fleet.md). A failed run keeps the
previous facts, and the row says it failed.

**Facts are for public halves and addresses.** morzer cannot tell a secret from
a fact, and a task that prints a credential sends it to the authority.

A release declaring `published` needs `compatibility.min_manager_version` of at
least `0.16.0`, for the reason `managed` does. Either block written empty needs
it too: an older manager refuses the field, not its contents. One declaring
`refresh` needs at least `0.17.0`, and one declaring `refresh_every` at least
`0.24.0`.

Each run is a task operation, journalled and attested, so `refresh: publish`
adds one of each per publish, every hour on the default schedule. A release
that asks for it should tell operators to set
[`retention.attestations`](attestations.md#keeping-fewer-of-them), and
`retention.attestations_remote` for the copies on each backup target. Output that has not
changed keeps the facts the machine has, so the row's `facts_digest` stays the
same; the row is still written to the target on every publish, unless a
[`fleet.heartbeat`](fleet.md#a-heartbeat) leaves it unchanged, and the facts
on the first write of the row in each hour, or at once when they change.
A machine that publishes more often than its facts change, every minute under
a [`fleet.schedule`](fleet.md) or a document's `fleet.interval`, runs the task
on every one of them unless the release sets `refresh_every`. With
`refresh_every: 1h`, publishes run it at most 24 times a day whatever the
schedule, beside the run after each operation. A run that fails records why,
so the next publish runs it again. One interrupted, or giving way to another
operation, records nothing: the facts kept stand until the bound passes, or
until an operation runs the task.

## health

`checks` is a list; each entry has a unique `name`, a `type`, a `timeout`
(default `120s`), an optional `start_period`, and optional `platforms`, the
platforms it runs on (see [Hooks for some platforms](#hooks-for-some-platforms)).

| `type` | Additional field | Meaning |
| --- | --- | --- |
| `http` | `url` | Considered healthy on a 2xx response. |
| `tcp` | `address` | Considered healthy when the connection is accepted. Written `host:port`. |
| `command` | `command` | Considered healthy on exit 0. Release-relative argv. |

`timeout` bounds a **single attempt**. `start_period` is different: it is how
long the check may keep failing before the failure means anything.

```yaml
health:
  checks:
    - name: api
      type: http
      url: http://127.0.0.1:18080/health
      timeout: 5s
      start_period: 90s
```

Without it, a product with a ninety-second first boot and a product that is
dead are the same observation, and the only lever is a timeout long enough to
delay noticing the second. With it, `apply` stops waiting once every
still-failing check has outlived its own declared period, and says so in
different words from a plain timeout — "the vendor said how long this takes and
it took longer" is acted on differently from "we ran out of time".

Omitted means the waiter keeps trying for as long as the operation allows,
which is what it has always done. A check that declares none also holds the
wait open for the checks beside it, so adding `start_period` to one check never
shortens the wait for another.

## compatibility

The declarations that make `update` and `rollback` decidable without running
anything.

| Field | Type | Meaning |
| --- | --- | --- |
| `database_schema_min` | int | Oldest schema this release can read. |
| `database_schema_max` | int | Newest schema this release can read. A release that declares none, and not `database: none`, is taken to read no known schema: returning to it needs a restore. |
| `database_schema_produces` | int | What this release's migrations leave the database at. Optional; see below. |
| `database` | `none` | The release keeps no database. Optional; see [below](#a-release-with-no-database). Needs `min_manager_version` 0.13.0. |
| `rollback_safe` | bool | Whether this release's migrations can be undone by returning to the previous one. |
| `min_manager_version` | semver | Oldest manager that may install this release. |
| `upgrade_from` | constraint | Which currently-installed versions this may be installed over, e.g. `">=1.0.0 <2.0.0"`. |

`rollback_safe: false` is how a vendor says "going back needs a restore". The
manager takes it literally and refuses the rollback, naming the backup instead.

**A key written as `null` needs its `min_manager_version` too.** This manager
reads `runs_on: null` as if the key were absent, but an older manager refuses
the key as unknown whatever it holds. So the manifest is refused below the
key's floor either way, as it is for a key with a value. The same holds for a
secret's `owner` and `env` in the secret schema.

### `database_schema_produces` is what opts a release into unattended updates

```yaml
compatibility:
  rollback_safe: true
  database_schema_min: 12
  database_schema_max: 14
  database_schema_produces: 14   # what my migrations leave the database at
```

The other three fields describe what a release can *read*. This one states what
it *writes*, and it exists so the manager can answer a question before an update
rather than after one: if this release is installed and then has to be rolled
back, would the previous release still understand the database?

**Omitting it is a valid and conservative choice.** A release that does not
declare it is never installed unattended — the manager will fetch it, verify it,
stage it and notify the operator, and stop there. If you do not want customers
running your releases without a human present, declare nothing and nothing
changes for you.

Declaring it is not sufficient on its own. See
[unattended updates](../operating/unattended-updates.md) for the whole gate,
and for what the promise is and is not.

**For a release that migrates with a `runtime-service` step, it is also the
schema the manager records.** A container cannot report the schema it leaves, so
when a migration service succeeds and no step reported one, the declared value
is recorded as what the database is at. It is how `rollback`, `update` and the
unattended gate learn the schema at all; without it they skip their schema
checks, and `release verify` warns. A schema a hook reports always wins over the
declaration.

### A release with no database

```yaml
compatibility:
  rollback_safe: true
  database: none
  min_manager_version: "0.13.0"
```

A product that keeps no database has no migrations and no schema to declare.
`database: none` says so, and the unattended gate then has no schema to ask
about: `rollback_safe`, a required signature and the pre-update backup still
apply. A release that declares neither `database: none` nor
`database_schema_produces` is still never installed unattended. The manager
does not infer "no database" from a release with no `migrate` step, because an
application can migrate its own database when it starts.

`release verify` refuses `database: none` beside any `database_schema_*` field
or an `operations.migrate` step, and below `min_manager_version` 0.13.0, the
first manager that reads it.

## retention

| Field | Type | Default | Meaning |
| --- | --- | --- | --- |
| `releases` | int | 3 | Non-active releases kept in the store. Must be at least 1. |
| `backups` | int | 7 | Backups kept. Must be at least 1. |

## extensions

Namespaced free-form data, passed through untouched:

```yaml
extensions:
  example.com/telemetry:
    endpoint: https://telemetry.example/ingest
```

The namespace must contain a `.` or a `/`, so a typo'd core field cannot hide
inside a vendor block.

---

## The secret schema

The document `secrets.schema` names — `secrets.schema.yaml` at the bundle root
by convention — declares what secrets exist, so `init` can provision them and
`doctor` can audit them without the manager knowing anything about the product.

| Field | Type | Meaning |
| --- | --- | --- |
| `api_version` | string | Same version vocabulary as the manifest. |
| `secrets` | list | The declarations below. |

Each declaration:

| Field | Type | Meaning |
| --- | --- | --- |
| `name` | string | Secret name, as `morzer secret` refers to it. |
| `description` | string | Shown by `secret list --describe`. |
| `required` | bool | Whether `doctor` reports its absence as a failure. An unset secret that is not required renders as an empty file; see [below](#an-optional-secret). |
| `generator` | table | How the manager may produce it: `kind`, `length`, `alphabet`. It does at `init`, and at the `update` whose release first declares the secret. |
| `file` | string | Filename under the render directory. Defaults to `name`. |
| `services` | list | Services that consume it. A change restarts exactly these, except one behind a profile that is not active, which reads the file when the profile is turned on, and one the installation's runtime does not define. |
| `rotation_period` | duration | Advisory; `doctor` warns when a secret is older. |
| `owner` | string | Numeric uid, or `uid:gid`, the rendered file is given to. Absent, the file is the manager's. See below. |
| `env` | string | The environment variable the services in `services` also get the value as, for an image that reads it nowhere else. See [below](#env). |

Generator `kind` is one of `password`, `hex`, `base64`, `uuid`, `age-key`,
`age-hybrid-key`, or absent — meaning the operator must supply the value.
`age-key` is an X25519 age identity and `age-hybrid-key` a hybrid post-quantum
one, for a product that does its own encryption. `age-hybrid-key` needs
`compatibility.min_manager_version` 0.24.0, so an older manager refuses the
bundle as too new rather than the generator as unknown.

The default password alphabet excludes characters that are ambiguous read aloud
or that need shell quoting. Secrets get copied by humans more often than anyone
plans for.

### `owner`

A Compose file secret is a bind mount of the rendered file as it is. Compose
ignores `uid`, `gid` and `mode` on a file secret, so the file's owner on the
host decides who can read it inside the container. Every file is `0400`, so
that is its owner and nobody else. A service whose image runs as a user other
than root reads its secret only when the declaration gives the file to that
user:

```yaml
secrets:
  - name: backend_key
    generator: {kind: hex, length: 64}
    owner: "65532:65532"
    services: [backend]
```

- **Numeric, and quoted.** One or two decimal ids, each from 0 to 4294967294,
  as a string. A name is refused: it would resolve through the host's users,
  and the user that reads the file is the one in the image.
- **One owner per secret.** Two services running as different users need two
  declarations with the same value.
- **Without a gid**, the group is left as the manager's. The file is `0400`,
  so its group cannot read it either way.
- **Applied on every render:** `apply`, an update and its restore,
  `secret render`, and the re-render after `secret set`, `generate`, `rotate`
  and `edit`. A release that drops `owner` renders the file back to the
  manager.
- **A manager that cannot give the file away refuses** to render it, exit 6,
  naming the secret. It never falls back to a file it owns, which would fail
  later as `Permission denied` inside the container. Only root can give a
  file to another user, so an installation
  [run as its own user](../operating/running-as-your-own-user.md) refuses a
  secret whose owner is someone else.
- **On macOS with Docker Desktop, `owner` is not enforced.** Docker Desktop
  reads the Mac's files as the user who runs it, whatever uid the container
  runs as. A container reads a secret only when that user can, and then every
  container uid can. So the manager gives every rendered secret to that user,
  and `doctor` warns `secrets.owner` while a secret declares an owner.
- **Under launchd, `owner` is enforced.** Each service opens its file on the
  host as the user it runs as, so a service that does not run as root reads
  only a secret whose `owner` it is. The secrets directory is `0711` there, so
  that user can pass through it to the file.

A schema that declares `owner` needs the manifest to declare
`compatibility.min_manager_version: "0.6.0"` or later. An older manager then
says it is too old, instead of calling `owner` an unknown field.

### `env`

Some images read a password only from an environment variable, with no
`*_FILE` variant and no shell to read a file at start. For those, `env` names
the variable the declaration's `services` get the value as:

```yaml
secrets:
  - name: admin_password
    required: true
    generator: {kind: password, length: 32}
    services: [app]
    env: USER_PASSWORD
```

The manager writes one env file per service that takes such a secret, under the
run directory beside the secret files, one `VAR=value` line per secret. The
secret's own file is still rendered. On Compose, name the file under the
service with the variable the manager sets for it:

```yaml
services:
  app:
    image: ${DEMO_IMAGE_APP}
    env_file: ${DEMO_ENV_FILE_APP}
```

On Quadlet, write nothing: the manager's own drop-in adds the file to the unit.
Set no `Environment=` for the same variable in the unit, not even a bare name,
which passes on the host's value: Podman applies it over the file whatever
their order, so `release verify` and the runtime both refuse one.

- **Visible to `inspect`.** A variable is in the container's configuration, so
  `docker inspect` and `podman inspect` print it, and an image may log its
  environment at start. A file is not. `release verify` warns for each `env`,
  and a file is the better choice wherever the image reads one.
- **One line.** A value holding a line break or a NUL cannot be written into an
  env file, so `secret set` and `secret edit` refuse it, and a render that meets
  one fails. A generated value holds one only if its password alphabet does,
  so a declaration with `env` refuses such an alphabet, and so do
  `secret generate` and `secret rotate`.
- **A change re-creates.** A restarted container keeps the environment it was
  created with, so on Compose a change re-creates the services that take the
  secret. On Quadlet a start runs a new container, so a restart reads the file.
- **An unset optional secret** has no line, so the image's own default applies.
- **Not a name the manager sets.** A migrate or a task runs with the manager's
  own variables applied over the env file: the hook ABI's under your prefix,
  such as `<PRODUCT>_PHASE`, and the task inputs' `MORZER_INPUT_*`. A secret
  by one of those names is refused when the schema loads. Other names under
  your prefix are yours.
- **`release verify` refuses** a variable that is not a name, an `env` with no
  `services`, two secrets giving one service the same variable, a Compose
  service whose `<PRODUCT>_ENV_FILE_<SERVICE>` no file interpolates, and one
  whose `environment:` sets the same variable, its own or one it `extends`,
  which would win over the file even when empty. A service that takes such a
  secret and `extends` one in a file `verify` cannot read, outside the bundle,
  absolute or interpolated, is refused too, since what it inherits is unknown.
  Compose applies env files in order and a later one wins, so a file listed
  after the managed one is read: one that sets a delivered variable is
  refused, and so is one `verify` cannot read, interpolated, outside the
  bundle or missing. A relative path is read from the directory of the file
  that names it. It also refuses the long `env_file:` form with
  `format: raw`, which would keep the quotes the file is written with, or with
  `required: false`, which would start the service without its secret while
  the file is missing.
- **After a boot,** the env files are gone with the run directory until the
  secrets render again. `apply --startup` renders them before anything starts;
  until then a Compose command that loads the project, such as `doctor`'s
  volume check, fails on the missing file, and `morzer secret render` writes
  them by hand.

Before anything starts, `apply`, `update`, `rollback`, a task, `restart` and
every re-create after a changed secret or setting also check what the runtime
itself resolves. That is the merged configuration `docker compose config`
prints, or the command Quadlet's generator prints for the unit with the env
file in place. Each delivered variable must resolve to the secret, compared by
digest, never by value. One that gets another value, or none, is refused,
naming the service, the variable and the secret. So is a required secret with
no value, as after `secret remove --force`: nothing renders it, and its env
file still holds the value it had. This catches what the static
checks above cannot see, such as a unit's `PodmanArgs=--env`, and `doctor`
runs the same check as `secrets.env-delivered`.

A schema that declares `env` needs the manifest to declare
`compatibility.min_manager_version: "0.20.0"` or later, as `owner` does.

### An optional secret

A secret declared `required: false` that the operator has not set renders as
an empty file, mode `0400`, with its declared `owner`. A Compose service that
mounts it starts, and reads an empty file where a set secret would have a
value:

```yaml
secrets:
  - name: upstream6
    description: IPv6 upstream credential, when the IPv6 proxy is on
    required: false
    services: [gate]
```

Test for an empty file to tell "not set" from "set". There is no need for a
generated placeholder that every consumer has to recognise. `secret list` and
`doctor` report the secret as unset, and `secret set` fills the same file.
Removing it with `secret remove` empties the file again.

A release that relies on the empty file needs
`compatibility.min_manager_version: "0.15.0"` or later. An older manager
renders no file for an unset optional secret, so a service that mounts it fails
at start.

---

## Validating a manifest

A JSON Schema for `selfhost/v1alpha1` ships with every release, generated from
the Go types that enforce the contract rather than written alongside them:

```text
schemas/selfhost-v1alpha1-manifest.json
schemas/selfhost-v1alpha1-secrets.json
```

Point an editor at it for completion and typo-catching, or validate in CI
without installing the manager. It is regenerated by `just schemas`, and a test
fails the build when the checked-in copy no longer matches the types — two
descriptions of one contract disagree eventually, and the one a vendor validates
against is usually the more permissive.

The schema describes **shape**, not rules. Images must be pinned by digest,
paths may not escape the release root, an unknown field is an error — none of
that is expressible here, and all of it is enforced by the loader. The schema
catches a typo in an editor; `morzer release verify` catches everything:

```sh
morzer release verify ./bundle
```

## A complete example

This is `testdata/bundle/manifest.yaml`, included from the repository rather
than transcribed: the manifest loader, the step engine and the contract suites
all run against it, so it cannot drift from what the manager actually accepts.

```yaml title="testdata/bundle/manifest.yaml"
--8<-- "testdata/bundle/manifest.yaml"
```

And its secret schema:

```yaml title="testdata/bundle/secrets.schema.yaml"
--8<-- "testdata/bundle/secrets.schema.yaml"
```
