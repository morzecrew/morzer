---
title: Running on Windows
icon: lucide/monitor
summary: An installation whose services run as Windows services under the Service Control Manager, for a release that declares the scm runtime
---

# Running an installation on Windows

A release that declares the `scm` runtime runs each service as a program on
Windows itself: a Windows service, `Morzer.<installation>.<service>`, that the
Service Control Manager starts through a copy of `morzer.exe`, with no
container. Every command opens `%ProgramData%\morzer`, which only SYSTEM and
Administrators can read or write, so run each one from a terminal opened with
**Run as administrator**.

A release ships its Windows archive only beside the record of an acceptance
run on Windows 11, which installs a release, updates it, rolls it back, runs a
task, stops and starts it with a service held by hand, restarts Windows and
removes it. What has been checked, and how, is in
[Platforms](../explanation/platforms.md#verified-and-where).

## Before you start

- **Windows 10 1809 or later on amd64, with morzer, sops and BitLocker**:
  steps 1 to 4 of [installing on Windows](../get-started/installation.md#on-windows).
  They put `morzer.exe` and `sops.exe` in `%ProgramFiles%\morzer`, where every
  command and every scheduled task finds them.
- **A release that declares `scm`**, lists `windows` in
  `requirements.platforms`, and needs manager 0.27.0 or later. Each field is
  in [`runtimes.scm`](../reference/manifest.md#scm).

## Create it

```powershell
morzer init --release .\demo-1.0.0 --recovery-recipient age1...
morzer apply
```

`--runtime scm` is needed only when the release declares another runtime as
well. Either way, the runtime is fixed for the life of the installation.

## Who runs what

- **The manager and its own jobs run as SYSTEM**: the start at boot and one
  scheduled task for each schedule, in Task Scheduler's folder
  `\Morzer\<installation>\`.
- **A service that names no `user` runs as its own virtual account**,
  `NT SERVICE\Morzer.<installation>.<service>`, which has no password and
  which no other service shares. It joins the local group
  `Morzer.<installation>`, which morzer creates, so it reads the secrets its
  service takes and those that name no service. The one folder it may write
  is its log folder.
- **A service whose release says `user: LocalSystem` has the whole machine.**
  No container is around it. The release's service file says which ones do.

## Where things are

| What | Where |
| --- | --- |
| Each service | Services (`services.msc`), as `Morzer.<installation>.<service>` |
| Its definition, and a record of what the manager registered | `%ProgramData%\morzer\var\lib\<installation>\scm\` |
| The copy of `morzer.exe` it runs | `%ProgramData%\morzer\var\lib\<installation>\scm\bin\<sha256>\` |
| Programs from images | `%ProgramData%\morzer\opt\<installation>\images` |
| Programs from the release | `%ProgramData%\morzer\opt\<installation>\programs\`, one copy for each program's bytes |
| A service's output | `%ProgramData%\morzer\var\lib\<installation>\logs\<service>\<service>.log` |
| What each scheduled task's run printed | `%ProgramData%\morzer\var\lib\<installation>\logs\<job>.log` |
| The releases | `%ProgramData%\morzer\opt\<installation>\releases\<version>` |
| The rendered secrets | `%ProgramData%\morzer\run\<installation>\secrets` |
| The machine key, which reads the secret state | `%ProgramData%\morzer\etc\<installation>\age\identity` |

Ask SCM about any of them with `sc.exe qc Morzer.<installation>.<service>` or
`Get-Service Morzer.<installation>.*`.

A service's name, its account, and its group's name the installation alone,
so a tree under `--root` and the machine's own installation of the same
product would share them, and each would read the secrets the other gives its
group. A machine runs a product from one tree only. `init`, `apply`, `start`,
`update`, `rollback`, `restore` and `task run` refuse, exit 3, while SCM holds
a service of the product, stopped or not, for an installation in another
tree, naming that tree, before they create or journal anything; so does every
render of the secrets. `stop`, `restart`, `status` and `installation remove`
leave the other one's services as they are, so removing one of the two is the
way out, and `installation remove` keeps the group while any of them is
there.

## Stop, start and restart

- **`morzer stop` disables each service, then stops it**, dependants first, so
  neither SCM nor a restart starts it again. The same call renames it
  `Morzer.<installation>.<service> (stopped by morzer)` in Services.
  `morzer start` enables and starts the ones the stop disabled, dependencies
  first, and takes the name back.
- **A service you disable yourself stays as you left it**, whether in
  Services, with `Set-Service -StartupType Disabled` or with
  `sc.exe config <name> start= disabled`. `apply` leaves that service down, and
  every service that depends on it, and `doctor` warns `scm.held`. To bring it
  back, run `Set-Service <name> -StartupType Manual`, then `morzer apply`.
- **When Windows starts**, SCM starts each service that depends on nothing,
  reads no rendered secret and is not a task. The start at boot renders the
  secrets and starts every other one in the order its release gives.
- **A service that ends** is started again 5 seconds later when its `restart`
  says so, and its count of failures goes back to none after a day.
- **`exec` and `stats` are refused**: there is no container to enter.
  `morzer task run` runs a task as a service of its own,
  `Morzer.<installation>.<service>.run`, removed once it ends.

## Logs

`morzer logs` reads each service's log. Each line is stamped with its time as
the runner reads it, so `--since`, `--timestamps` and `--json` work. Past
10 MB a log moves aside to `.1`, and five are kept.

## What doctor checks

`morzer doctor` runs the checks of any installation on Windows (see
[On Windows](../reference/commands.md#on-windows)), none of Docker's, and
these for scm:

| Check | What it means |
| --- | --- |
| `scm.accounts` | Fails while the group `Morzer.<installation>` is gone, or a service's account is not in it. `apply` makes the group again and puts each account back. A LocalSystem service joins no group, so an installation of LocalSystem services alone passes without one. |
| `scm.programs` | Fails while a payload, a program copy or a copy of `morzer.exe` a service runs is gone. `apply` puts a missing one back. |
| `scm.held` | Warns for a service disabled outside morzer, as above. |

## Removing it

`morzer installation remove --force --confirm <installation id>` deletes every
service, the group, the definitions and the copies of `morzer.exe`, the
releases and the scheduled tasks. It keeps the data, the backups, the
attestations, the journal, the machine key and the logs, the services' and the
scheduled tasks', and lists them; scm has no named volumes, so it names none.
`--purge` takes those too, all but the removal's own attestation and journal,
which it lists.

## Next

- [`runtimes.scm`](../reference/manifest.md#scm) has each field, and what the
  manager does with it.
- [Platforms](../explanation/platforms.md) has how a Windows host is weaker
  than a Linux server.
