---
title: Platforms
icon: lucide/laptop
summary: What an installation on a Mac is and is not, beside one on a Linux server
---

# Platforms

morzer runs installations on Linux, and on a Mac with Apple silicon and Docker
Desktop, for a release whose vendor made it for one. A Mac is a weaker host
than a Linux server, and this page names each way it is weaker: who can read
what, where secrets sit, what runs without you, and what has been checked.
`doctor` reports each of them on the machine. Most of it is about Docker
Desktop: a release can also run its services on the Mac itself, under launchd,
which [native services](#native-services) covers.

!!! note "Verified on macOS 27.2.1 with Docker Desktop 4.103"

    A manager release ships a macOS archive only when its acceptance run has
    passed on a Mac with Docker Desktop. 0.18.0 was the first, and each
    release that ships one has passed on macOS 27.2.1: 0.28.0 and 0.29.0 with
    Docker Desktop 4.103.0, and those before them with 4.44.1. `doctor` warns on a
    Docker Desktop release the latest run did not pass on. For a release without a macOS archive, `install.sh` on a Mac
    says the release publishes no `darwin/arm64` archive.

## The shape of it

```mermaid
flowchart LR
    R["root<br/><small>sudo morzer</small>"]
    C["a checked copy of the docker CLI<br/><small>/var/lib/&lt;product&gt;/manager</small>"]
    V["Docker Desktop's Linux VM"]
    U["the user who runs Docker Desktop"]
    F["the Mac's files"]

    R --> C --> V
    V -->|reads and writes as| U --> F
```

The manager runs as root, as on Linux. The containers do not run on the Mac:
they run in Docker Desktop's Linux VM, and they reach the Mac's files as the
user who runs Docker Desktop, whatever uid a container runs as. Most of what
follows comes from that one fact.

## Root, and the user who runs Docker Desktop

That user is whoever owns the socket `/var/run/docker.sock` names. The manager
reads it at every render and every `apply`, so a different user starting
Docker Desktop later is followed. It refuses while the link is missing, which
is what Docker Desktop looks like before its "default Docker socket" setting
is allowed, and while the socket is root's.

That user owns Docker Desktop's own `docker` CLI and Compose plugin, so root
never runs them. Before root runs either, the manager copies them into a
directory under `/var/lib/<product>/manager` that only root can write, and
checks that each copy is signed by Docker. It runs only the copies, and copies
them again when Docker Desktop's version changes. Without Docker Desktop's
app, root runs the `docker` CLI on `PATH` only while root alone can replace it
and the Compose plugin it loads. `doctor` says which CLI root runs, under
`runtime.cli`.

A hook finds that CLI first on `PATH`, by name, and gets the manager's docker
configuration. A hook is refused, exit 3, while anyone but root could replace
an entry in a directory that CLI searches for plugins, since a command that
lists them, `docker info` say, runs each one as root.

`sudo` on a Mac keeps the user's `PATH`, which names their own directories and
Homebrew's, ahead of or beside `/usr/local/bin`. That user could put a binary
there that root would run. So the manager keeps on `PATH` only the directories
that only root can change, and refuses a tool, `sops` say, that it finds only
in another, naming where it found it and who could change it. A hook gets that
`PATH`, so it does not find a Homebrew tool by name. `install.sh` does run with
the `PATH` you give `sudo`, Homebrew's `zstd` among it, as anything you pipe
into `sudo sh` does.

## The paths

The paths are Linux's, except one:

| Directory | Linux | Mac |
| --- | --- | --- |
| Configuration | `/etc/<product>` | `/etc/<product>`, which is `/private/etc/<product>` |
| State and data | `/var/lib/<product>` | `/var/lib/<product>`, which is `/private/var/lib/<product>` |
| Releases | `/opt/<product>` | `/opt/<product>` |
| Rendered secrets | `/run/<product>` | `/var/run/<product>`, since a Mac has no `/run` |

A release that renders a file to a `render_to` under `/run/` gets it under
`/var/run/` on a Mac. Compose receives the path the release wrote, and the
variables it gets say where the files went.

Docker Desktop shares `/Users`, `/Volumes`, `/private`, `/tmp` and
`/var/folders` with containers by default, and not `/opt`. Add `/opt` to its
file sharing. `doctor` checks that a container can list each managed directory
and write the data directory, under `runtime.file-sharing`.

## Who can read what

Root keeps every directory it trusts, at `0755`, so other accounts on the Mac
can list them. That user has to be able to list each directory on the way to a
file a container reads, and no group holds that user alone.

- **A rendered configuration file is readable by other accounts.** It stays
  root's, at the release's mode with read for others added, so `0640` becomes
  `0644`. `apply` puts back a read bit taken away.
- **Rendered secrets are readable by root and that user alone.** Each is that
  user's, `0400` in a `0700` directory.
- **A secret's `owner` is not enforced.** A container reads a secret only when
  that user can, and then every container that mounts it can, whatever uid it
  runs as. `doctor` warns `secrets.owner` while a release declares one.
- **The data directory a container writes is that user's.** The age identity,
  the signing key, the state, the backups and the releases stay root's, at
  their Linux modes.

## Secrets on a disk

A Mac has no memory-backed filesystem, so rendered secrets are written to disk,
and `doctor` warns `secrets.ephemeral-storage` every time. The age identity is
on the same disk, so FileVault has to be on:

- `init` refuses with FileVault off before it writes anything, exit 6.
- Every render and every `secret` change refuses with it off, exit 6.
- `doctor` fails `secrets.disk-encryption` while it is off.

`init --allow-unencrypted-disk` goes on regardless, and records
[`secrets.allow_unencrypted_disk`](../reference/parameters.md#installation-settings-are-not-parameters),
which is journalled. `doctor` then warns while FileVault is off.

Windows has no memory-backed filesystem either, and asks the same of
BitLocker on the volume that holds the run directory and the age identity.
Windows Home and Pro encrypt `C:` during setup but leave it with no key
protector, which BitLocker reports as off;
[`secrets.disk-encryption`](../reference/commands.md#on-windows) names the
commands that turn it on.

## Nothing routes the Mac

A container's host network and `/dev/net/tun` are the VM's, not the Mac's. A
VPN or TUN profile on a Mac would route the VM and look like success, so a
release marks such a profile Linux-only, and it is refused on a Mac. No
container routes a Mac's own traffic; a [native service](#native-services) can.

A file can be Linux-only too, and that differs from a profile. A profile
narrowed to Linux is a choice a Mac refuses: the operator asked for a topology
the Mac cannot run. A file restricted to Linux is left out on a Mac without
asking anyone, and the release runs there without what it defines. The first
is for what an operator selects, the second for what the release always runs
where it can.

## Native services

A release that declares the `launchd` runtime runs its services on the Mac
itself, each a LaunchDaemon, with no Docker Desktop VM and no container. Most
of what this page says of containers does not hold for them:

- **Nothing isolates a native service.** It runs as the user and group its
  release names, and sees the Mac's files, processes and network as that user
  does. A container's own filesystem and network have no counterpart, and a
  service that runs as root has the whole Mac.
- **The network is the release's.** A native service reaches the Mac's
  network directly, and can route it. The runtime has no firewall vocabulary:
  a release that needs a firewall, a kill switch say, runs it as a service of
  its own, and says what its rules do when it stops, crashes, is updated or
  rolled back, at a reboot and at removal; see
  [the kill switch](../authoring/native-services.md#the-kill-switch).
- **A secret's `owner` is enforced.** Rendered secrets do not go to Docker
  Desktop's user: each is its declared owner's, or root's.
- **No data is kept.** The runtime takes only a release that declares
  `backup.data: none`.

Running one is in
[running natively on a Mac](../operating/running-natively-on-a-mac.md).

A release that declares the `scm` runtime runs its services on Windows the
same way, each a Windows service under the Service Control Manager, and the
same holds there: nothing isolates it, and the network is the release's. A
service runs as an account of its own, which reads only the secrets its
service takes, or as LocalSystem, which has the whole machine. A secret's
`owner` is not enforced on Windows; who reads a secret is the services it
names. Every field is in [`runtimes.scm`](../reference/manifest.md#scm),
and running one is in [running on Windows](../operating/running-on-windows.md).

## One release for Linux and a Mac

A product whose Mac side must open a TUN can still be one release. Its
containers run as Compose services on Linux, and on a Mac a native program
runs as a launchd service, where it can open the Mac's own TUN. The release
declares both runtimes, and narrows Compose to Linux with `runs_on`:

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
```

`init` counts the runtimes that run on the machine's platform. On Linux that
is Compose, since launchd runs on a Mac alone; on a Mac it is launchd, since
`runs_on` keeps Compose on Linux. Each takes its one with no `--runtime`, and
the templates, tasks and parameters are written once. The Compose installation
keeps and backs up its volumes. The launchd one keeps no data, so it runs none
of the release's data operations and is held to no schema bounds. The count never asks
what the machine can drive, so root and a user are given the same answer:
[Choosing between runtimes](../reference/manifest.md#choosing-between-runtimes)
has the rules.

An installation keeps its runtime for good, so narrowing a runtime retires its
installations on the other platform. A Mac's Compose installation of an
earlier release refuses an update to this one, and stays on the release it
runs.

## Bundled images go through a relay

A release whose images travel in the bundle loads them on a Mac as it does on
Linux: the daemon pulls each from the registry the manager serves on the
loopback, and verifies every blob. The daemon in Docker Desktop's VM has a
loopback of its own, so for the length of the load a container of the volume
helper image, on the VM's host network, relays it to the Mac's loopback
through `host.docker.internal`. It listens on the VM's `127.0.0.1` alone, so a
container on a bridge network cannot reach it, but one on the host network
could read the images while it runs.

The helper is never pulled for it. An offline Mac loads the helper before
`init`, as [Installing without a network](../operating/installing-offline.md)
says, and one that cannot run the relay is refused before anything is pulled.
A daemon on another host, named by `DOCKER_HOST`, `DOCKER_CONTEXT` or the CLI's
current context, is refused too: a relay there cannot reach the Mac.

## What runs at boot and on schedule

`init` installs a LaunchDaemon in `/Library/LaunchDaemons` for each thing
systemd runs on Linux: `dev.morzer.<product>`, which runs `apply --startup` at
boot, and one for each schedule the installation sets,
`dev.morzer.<product>-backup` and so on. An installation on the launchd
runtime has one more, `dev.morzer.<product>-logs`, which rotates its
services' logs hourly. Each job writes its output to
`/var/lib/<product>/logs/<job>.log`, which newsyslog rotates. launchd times
nothing there, so each line with anything on it names its own time in UTC: a
log record in its `time` field, and any other line at its start.

A restart clears `/var/run`, and the rendered secrets with it. With FileVault
on, the Mac starts no job until somebody logs in, and Docker Desktop starts
when its user does. Until the engine answers, the start at boot exits 7 and
launchd starts it again every 30 seconds. Once it answers, the start renders
the secrets again and brings the installation back to what its release
declares. Then it runs, one at a time, each backup, update, fleet publish and
scheduled `doctor` whose time passed while the Mac was off or before the engine
answered, as systemd catches up a missed run. A start that ends needing a human, exit 12, holds every later start
at boot, and `doctor` says so under `system.units`, until `sudo morzer apply`
succeeds.

On Windows the same jobs are scheduled tasks, in Task Scheduler's folder
`\Morzer\<product>\`, and run as SYSTEM: `boot`, which runs `apply --startup`
when the machine starts, and one for each schedule. Each task writes its
output, each line stamped, to
`%ProgramData%\morzer\var\lib\<product>\logs\<job>.log`, which is moved aside
to `.1` once it is past 10 MB, five kept. Task Scheduler starts no task again
after a failed exit, so the start at boot tries again itself every 30 seconds
until it succeeds, ends needing a human, or is stopped. The rest is as on a
Mac, the catch-up and the hold after an exit 12 included, which `morzer apply`
run as administrator releases.

A tree under `--root` gets none of these, on any platform, and `doctor` says
so under `system.units`. Root, or SYSTEM on Windows, would run a tree somebody
else may change, and the jobs are named by the product alone, so a tree's would
replace those of the machine's installation of the same product.

Four things are weaker than under systemd, on a Mac and on Windows:

- **A schedule runs at the time it names.** systemd delays each run, by a
  different amount on each machine, so machines that share a registry or a
  bucket do not all reach it at once. A Mac does not, and `update.randomized_delay` does nothing there.
- **A job has no time limit, and no order.** A schedule that fires while the
  start at boot runs is refused the lock, exit 4, as a command of yours would
  be.
- **A release's boot steps do not run.** launchd has no order against the
  network, and the containers' host is Docker Desktop's VM, so a [boot
  step](../reference/manifest.md#boot) names Linux alone and a release made for
  both narrows each step to it. On Linux, steps run under the system's systemd
  only: a [user installation](../operating/running-as-your-own-user.md) refuses
  them too.
- **A schedule that fires before the engine answers waits for it.** A backup,
  an update, a fleet publish or a scheduled `doctor` that cannot reach the
  engine exits 7, and the start at boot runs it once the engine answers. A
  `fleet publish` of yours does the same. So a Mac whose Docker Desktop never
  starts sends no `doctor.finished` and publishes no new fleet row; `fleet
  list` calls its row stale after a day.

A schedule takes the forms launchd runs exactly; see
[schedules on a Mac](../reference/parameters.md#schedules-on-a-mac).

## Verified, and where

- **Every change to the code** runs the unit tests on a hosted macOS runner.
  That runner has no Docker engine.
- **Every release** that ships a macOS archive has passed the acceptance run by
  hand on an Apple-silicon Mac with Docker Desktop, against a real engine, and
  across a restart. After the restart and a login, the start at boot has to
  have converged the installation and caught up a backup the restart missed.
  The run also checks that preflight's port check agrees with Docker Desktop
  about a busy port and a free one, TCP and UDP. Its record, with the macOS
  and Docker Desktop versions, is committed in the release's pull request. A
  release without that record ships no macOS archive.
- **On the machine**, `doctor` warns `runtime.engine-version` when Docker
  Desktop is a release the acceptance run did not pass on.
- **The launchd runtime** is tested on every change against stand-ins for
  `launchctl` and `dscl`, which run nothing. The acceptance run on a Mac also
  installs a release launchd runs natively, and stops and starts it, once
  with a service held by hand.
- **On Windows**, every change runs the Windows halves of the unit tests, the
  Task Scheduler adapter and the scm runtime against a hosted Windows runner's
  real Task Scheduler and Service Control Manager, and `install.ps1`. Every
  release that ships a Windows archive has passed the acceptance run by hand
  on a Windows 11 that held no morzer, across a restart: init, apply, status,
  a task, an update that restarts only the service it changed, rollback,
  `doctor`, stop and start with a service held by hand, and after the restart,
  the services back, the hold kept, and a removal that leaves no service,
  group or scheduled task. Its record, with the Windows edition and build, is
  committed in the release's pull request. A release without that record
  ships no Windows archive.

Intel Macs are not supported: the macOS build is `darwin/arm64` only, and
`install.sh` refuses on one. A shell under Rosetta on Apple silicon gets the
`arm64` build.

A vendor who wants a release to run on a Mac has a few things to change in the
bundle first; [running a release on a Mac](../authoring/running-on-a-mac.md)
lists them. Installing on one is in
[Installing morzer](../get-started/installation.md#on-a-mac).
