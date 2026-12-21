---
title: Running natively on a Mac
icon: lucide/cpu
summary: An installation whose services run on a Mac as LaunchDaemons, with no container, for a release that declares the launchd runtime
---

# Running an installation natively on a Mac

A release that declares the `launchd` runtime runs each service as a program
on the Mac itself: a LaunchDaemon that launchd starts, with no container and no
Docker Desktop VM in between. The manager runs as root, as it does on any Mac,
so every `morzer` command here takes `sudo`.

No acceptance run has covered this runtime on a Mac yet. Every change to the
code tests it against stand-ins for `launchctl` and `dscl`; what has been
checked on a Mac, and how, is in
[Platforms](../explanation/platforms.md#verified-and-where).

## Before you start

- **An Apple-silicon Mac with FileVault on, and morzer and sops installed for
  root**: steps 3 to 5 of [installing on a Mac](../get-started/installation.md#on-a-mac).
  Its Docker Desktop steps are for Compose; no service here runs in it.
- **A release that declares `launchd`** and lists `darwin` in
  `requirements.platforms`. Its vendor wrote it as
  [native services](../authoring/native-services.md) describes.

## Create it

```sh
sudo morzer init --release ./demo-1.0.0 --runtime launchd \
    --recovery-recipient age1...
```

`--runtime launchd` is needed only when the release declares Compose as well.
A release declaring `launchd` alone installs with it. Either way, the runtime
is fixed for the life of the installation: one on Compose does not move to
launchd.

Then start it as any installation:

```sh
sudo morzer apply
```

## What runs as root

- **The manager, and its own jobs**: the start at boot, `dev.morzer.<installation>`,
  and one job for each schedule.
- **Each service runs as the `user` and `group` its release names.** `apply`
  creates a missing one whose name begins with an underscore: hidden, with an
  id below 500, no login shell and no home, and marked in its directory record
  as created by morzer. `installation remove` deletes it once no installation
  on the Mac names it. A user or group that was there before is never changed.
- **A service the release runs as root has the whole Mac.** No container is
  around it. The release's service file says which ones do; see
  [`runtimes.launchd`](../reference/manifest.md#launchd).

## Where things are

| What | Where |
| --- | --- |
| A service launchd loads at boot | `/Library/LaunchDaemons/dev.morzer.<installation>.<service>.plist` |
| Every other service | `/var/lib/<installation>/launchd/`, beside a record of each service the manager wrote |
| Programs from images | `/opt/<installation>/images` |
| Programs from the release | `/opt/<installation>/programs/sha256-<digest>/`, one copy for each program's bytes |
| A service's output | `/var/lib/<installation>/logs/dev.morzer.<installation>.<service>.log`, readable by the service's user alone |

A service launchd loads at boot is one that depends on nothing, reads no
rendered secret and is not a task. Ask launchd about any of them with
`sudo launchctl print system/dev.morzer.<installation>.<service>`.

A label names the installation alone, so a tree under `--root` and the Mac's
own installation of the same product would share their labels, and the
disable launchd keeps for each label: a hold on one would hold the other. A
Mac runs a product from one tree only. `init`, `apply`, `start`, `update`,
`rollback`, `restore` and `task run` refuse, exit 3, while launchd runs a job
of the product, or loads one at boot, for an installation in another tree,
naming that tree, before they create or journal anything; so does every
render of the secrets. `stop`, `restart`, `status` and `installation remove`
leave the other one's jobs as they are, so removing one of the two is the way
out. A tree whose jobs are all stopped, none of them loaded at boot, is not
seen.

## Stop, start and reboot

- **`sudo morzer stop` disables each service, then stops it**, dependants
  first, so neither launchd nor a reboot starts it again. `sudo morzer start`
  enables the ones the stop disabled and loads them, dependencies first. A
  service you had disabled before the stop stays disabled. A release whose
  service guards the Mac's traffic, a kill switch, says what a stop does to
  it; on the example release, a stop opens the Mac.
- **A service you disable yourself stays as you left it.** After
  `sudo launchctl disable system/<label>`, `apply` leaves that service down,
  and every service that depends on it. `doctor` warns `launchd.held`. To
  bring it back, run `sudo launchctl enable system/<label>`, then
  `sudo morzer apply`.
- **At boot**, launchd loads each service from `/Library/LaunchDaemons` on its
  own. The start at boot runs `apply --startup`, which renders the secrets and
  starts every other service in the order its release gives. With FileVault
  on, nothing starts until somebody logs in.
- **A service that ends** is started again by launchd as its `restart` says,
  and at most once every 10 seconds.
- **`exec` is refused**: there is no container to enter. `morzer task run`
  runs a task as a job of its own, `<label>.run`, removed once it ends.

## Logs

`sudo morzer logs` reads each service's log, each line framed with the
service's name. launchd keeps no time with a line, so `--since` and `--json`
are refused.

Nothing rotates a service's log yet. launchd holds it open, so a log moved
aside under a running service is still the one it writes. To start one afresh,
run `sudo morzer stop`, move the log aside, and run `sudo morzer start`, which
creates an empty one. The manager's own jobs log beside them, and newsyslog
rotates those.

## What doctor checks

`sudo morzer doctor` runs the checks of any installation on a Mac (see
[On a Mac](../reference/commands.md#on-a-mac)), and adds these for launchd:

| Check | What it means |
| --- | --- |
| `launchd.identities` | Fails while a user or group a service runs as is missing. `apply` creates one whose name begins with an underscore. |
| `launchd.programs` | Fails while a payload or a program copy a service runs is missing, or a user other than root could replace it. `apply` puts a missing one back. |
| `launchd.held` | Warns for a service disabled outside morzer, as above. |
| `runtime.services` | Each service's state from launchd, and its last exit code. |
| `runtime.definition` | Warns while a plist on disk differs from the one the installed release renders, an edit of yours included. `apply` writes it again. |

`doctor` runs none of the Docker Desktop checks under launchd, so a Mac where
root has no docker CLI passes.

## Removing it

`sudo morzer installation remove --force --confirm <installation id>` takes
every service down and removes it, with the users and groups morzer created
that no other installation names, and that no service of the same
installation in another tree, under `--root` or the Mac's own, runs as while
launchd holds it or starts it at boot. It keeps the data, the backups, the
attestations, the journal, the secret state, the machine key and
`/var/lib/<installation>/logs`, the services' logs and its own jobs', and lists
them; launchd has no named volumes, so it names none. `--purge` takes those
too, all but the removal's own attestation and journal, which it lists. See
[`installation remove`](../reference/installation-commands.md#installation-remove).

## Next

- [Native services on a Mac](../authoring/native-services.md) is what a
  release ships for this runtime, with a kill switch worked through.
- [`runtimes.launchd`](../reference/manifest.md#launchd) has each field, and
  what the manager does with it.
- [Platforms](../explanation/platforms.md) has how a Mac is weaker than a
  Linux server.
