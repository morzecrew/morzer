---
title: Native services on a Mac
icon: lucide/cpu
summary: A release whose services run on a Mac as programs under launchd, with no container, and a kill switch beside a proxy worked through
---

# Running services natively on a Mac

On a Mac, a container runs in Docker Desktop's Linux VM, so it can neither
route the Mac nor guard the Mac's own traffic. The `launchd` runtime runs each
service as a program on the Mac itself, under macOS's own service manager,
with no container around it. This page builds a release for it: a proxy from
an image, and a kill switch beside it that holds the Mac's traffic to the
proxy while it runs. Every field is in the
[manifest reference](../reference/manifest.md#launchd).

!!! warning "Not yet verified on Apple silicon"

    Every change to the code tests this runtime against stand-ins for
    `launchctl` and `dscl`, and checks that `release verify` accepts the
    release on this page. No acceptance run has covered the runtime on a Mac
    yet, and nobody has shown the kill switch's rules holding on one. Take the
    release below as the shape of one, not as a guard that has been tested.

## What v1 takes

- **A release that keeps no data.** It declares `backup.data: none`: there is
  no volume to keep and no backup to take.
- **Secrets as files only.** A secret reaches a service as a rendered file,
  never as an environment variable, since a service's definition is readable
  by every local user. A secret's `owner` is enforced.
- **A Mac with Apple silicon.** The manager on a Mac is built for `arm64`
  alone, so each image a service runs needs a `darwin/arm64` payload.
- **`compatibility.min_manager_version` of 0.24.0 or later**, the first
  manager that reads these files.

## Declare the runtime

```yaml title="testdata/bundle-launchd/manifest.yaml"
--8<-- "testdata/bundle-launchd/manifest.yaml"
```

`runtimes.launchd.files` names the service files. Each image a service runs is
a native payload: its reference pins an index whose `darwin/arm64` manifest is
marked native, and [Native payloads](native-payloads.md) is how you build one.
A release can declare `compose` beside it, and the operator picks one runtime
when the installation is created.

## Write the service file

```yaml title="testdata/bundle-launchd/native/services.yaml"
--8<-- "testdata/bundle-launchd/native/services.yaml"
```

### Where a program comes from

- **`image:` and `path:`** run a file inside the image's payload. `apply`
  pulls the payload into the installation's store, or unpacks it from the
  bundle when it is bundled, and the service runs it from there.
- **`release:`** runs a file of the release, which must be executable. `apply`
  copies that one file, keyed by the digest of its bytes, and the service runs
  the copy. Nothing beside it is copied, so a script that reads a file next to
  it in the bundle does not find it. Keep what the program needs inside it, as
  the kill switch below keeps its rules.

A service runs in the directory of its payload or its copy, unless it sets
`working_dir`.

### Who it runs as

`user` is required, and `group` defaults to the user's own. `apply` creates a
missing name that begins with an underscore: hidden, with an id below 500, no
login shell and no home, and a user created with no `group` gets a group of its
own name. Any other name must already exist on the Mac. `installation remove`
deletes what `apply` created once no other installation names it.

In the example, the proxy runs as `_demo`, created at the first `apply` with a
group of the same name. The kill switch runs as root, since only root can load
firewall rules. A service that runs as root has the whole Mac: there is no
container around it.

### In what order it starts

A service with `depends_on` starts once each service it names is running and
passes its `health` checks. The kill switch declares none, so the proxy starts
once it runs.

Where a service starts at boot depends on what it needs:

- **A service that depends on nothing, reads no rendered secret and is not a
  task** is loaded by launchd at boot, on its own. The kill switch is one.
- **Any other** waits for the manager's start at boot, which renders the
  secrets and starts each service in the order `depends_on` gives. The proxy
  is one.

`restart` says when launchd starts a service that ended: `on-failure`, the
default, after an exit other than 0, a crash included; `always`, however it
ended; `no`, never.
launchd starts one service at most once every 10 seconds.

## The kill switch

```sh title="testdata/bundle-launchd/native/killswitch"
--8<-- "testdata/bundle-launchd/native/killswitch"
```

The runtime has no firewall vocabulary: the network is the release's, and the
rules are pf's. Three choices make this script a kill switch rather than a
firewall the proxy happens to start:

1. **It is a service of its own.** launchd keeps each service alive on its
   own, so the proxy can crash, or be replaced, while the kill switch keeps
   running.
2. **Its rules are inside it.** A change to them is a change to the program's
   bytes, which is what restarts it on an update. A rules file beside it
   would not be copied.
3. **It tells the proxy's traffic apart by group.** pf matches a socket by the
   group that owns it, and the proxy runs with the group `_demo`.

### What an update restarts

The manager restarts a service only when its definition changed: its program
or the program's bytes, `args`, `environment`, `working_dir`, `user`, `group`,
`restart` or `stop_timeout`. A rollback converges the same way.

| The new release changes | What restarts |
| --- | --- |
| The proxy's payload, a new digest for `images.proxy` | The proxy alone. The kill switch keeps its rules loaded. |
| The kill switch's script | The kill switch alone, and the proxy keeps running. Its `TERM` handler removes the rules, so the Mac is open until the new one loads them. |
| A service's `depends_on` or `health` | Nothing. The manager records the change. |
| Whether launchd loads a service at boot | Nothing. Its plist moves. |

`morzer restart <service>` restarts the service it names, whatever changed.

### What each event does to the Mac

A release that guards traffic says what happens at each of these. For the
example:

| Event | What happens |
| --- | --- |
| `morzer stop` | The proxy stops, then the kill switch, which removes its rules. The Mac is open, on purpose, until `morzer start`. |
| The proxy crashes | The kill switch keeps running, and launchd starts the proxy again. |
| The kill switch gets `TERM` from anything but the manager | It removes its rules and exits, and launchd starts it again within 10 seconds. The Mac is open in between. |
| The kill switch is killed with `KILL` | Its rules stay loaded, and launchd starts it again. |
| An update or a rollback | Only what changed restarts, as the table above has it. |
| A reboot | launchd loads the kill switch at boot. The proxy waits for the manager's start at boot. With FileVault on, nothing starts until somebody logs in. |
| `installation remove` | The proxy is removed, then the kill switch, which removes its rules. |

Nothing in this table has been shown on a Mac. Do not call a release
fail-closed until a run on one has shown each row.

## Check it

```sh
morzer release verify ./demo-1.0.0
```

`release verify` reads the service files, refuses what launchd cannot hold,
checks that each `release:` program is there and executable, and reads each
payload's index for a `darwin/arm64` manifest marked native. It runs no
program. On Windows it does not check that a program is executable, since
Windows keeps no executable bit. Then install the release on a Mac, as
[running natively on a Mac](../operating/running-natively-on-a-mac.md) has it,
run `sudo morzer doctor`, and bring about each event above before you publish.
Under launchd `doctor` runs no Docker Desktop check, so a Mac with no docker
CLI passes; the checks that speak for the release are the
[launchd ones](../operating/running-natively-on-a-mac.md#what-doctor-checks).

## Next

- [`runtimes.launchd`](../reference/manifest.md#launchd) has every field of a
  service file, and what the manager does with it.
- [Native payloads](native-payloads.md) is how an image carries a program.
- [Running a release on a Mac](running-on-a-mac.md) is the same release on
  Compose, under Docker Desktop.
- [Running on Windows](../operating/running-on-windows.md) is an installation
  of a release that declares `scm`, whose fields are in
  [`runtimes.scm`](../reference/manifest.md#scm).
