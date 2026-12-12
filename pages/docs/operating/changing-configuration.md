---
title: Changing configuration
icon: lucide/sliders-horizontal
summary: How to change what a deployment is configured with — parameters, domains, policy — and what each change actually moves
---

# Changing configuration

Almost everything an operator changes after install is a **parameter**: a value
the release declares and you choose. Ports, log levels, limits.

```sh
morzer config list                # what exists, what it is set to, and where that came from
morzer config set http_port=9000  # change one
morzer config unset http_port     # back to the release's default
```

## Find out what you can change

```console
$ morzer config list
demo 1.2.0

  NAME       VALUE  TYPE  SOURCE
  http_port  9000   port  installation
  log_level  info   enum  release
```

`SOURCE` is the column to read. **installation** means you set it; **release**
means it is the vendor's default and you have not touched it. That answers
*what have I changed on this machine* without diffing against the bundle.

What a parameter is for, which values it accepts and what a change to it
re-creates are beneath the table with `--describe`:

```console
$ morzer config list --describe
…
  http_port
    Port the application is published on
    changing it re-creates: app

  log_level
    Application log verbosity
    one of: debug, info, warn, error
    changing it re-creates: app
```

The release decides what exists. There is no way to set something it does not
declare, and a typo is refused by name:

```console
$ morzer config set htpp_port=9000
error: the release declares no parameter "htpp_port"
hint:  it declares: http_port, log_level
```

## Change one

`config set` is an operation, not a file edit. It takes the deployment lock,
plans under `--dry-run`, journals before and after each step, and unwinds what
it changed if a step fails. After the re-create it waits for the release's
health checks, and a check that fails undoes the change:

```console
$ morzer config set http_port=9000
[1/4] record parameters
[2/4] render configuration
[3/4] re-create app
[4/4] wait for health checks

set http_port; re-created app
```

The last line is the one to read. It tells you which of two things happened:

| Summary ends with | What it means |
| --- | --- |
| `re-created <services>` | The change is live. Those services are running with the new value. |
| `takes effect on the next morzer apply` | Recorded, not yet live. Run `apply`. |
| `not in the active profiles, so nothing was re-created` | Recorded. The services that read it start with it when their profile is turned on. |

Which one you get is the release's decision: each parameter declares the
services that depend on it, and one that declares none is a value read at
start-up rather than from the environment.

!!! note "It re-creates rather than restarts"

    A published port is fixed when a container is created, so restarting would
    report success and leave the old port in place. `config set` replaces the
    affected containers.

    This is the opposite of [`secret rotate`](secrets.md), which restarts —
    a secret reaches a container as a mounted file, and restarting re-reads it.

## Plan it first

```sh
morzer config set http_port=9000 --dry-run
```

Shows the step list and a diff of any configuration file that would change,
the same diff [`config diff`](#a-hand-edit-is-replaced) shows. A plan never
claims a service was re-created; it says what *would* happen.

## Change several at once

A change that touches settings, parameters and secrets together is one
`config apply`. It reads a change document on stdin and applies all of it as
one operation, or none of it:

```yaml title="switch-to-openvpn.yaml"
settings:
  installation.profile: xdns,openvpn
parameters:
  upstream_protocol: openvpn
secrets:
  upstream_openvpn: |
    client
    remote vpn.example 1194
```

```sh
morzer config apply --dry-run < switch-to-openvpn.yaml   # the steps, and the config diff
morzer config apply < switch-to-openvpn.yaml
```

Done as three commands, every state in between would have to work on its own:
the secret set while its profile is off, the profile on while the old upstream
is still selected. As one operation it is one record, one render, one
re-create of everything the change reaches, and one health check. If any step
fails, every value is put back, a secret with the change time it had, and the
old services come back on the old values. If putting something back fails as
well, the operation ends needing manual intervention, as any operation whose
undo fails does, and `morzer history` shows which step it stopped at.

The summary names what changed and what was re-created or restarted:

```text
applied installation.profile, upstream_protocol, secret upstream_openvpn and re-created every service under the profiles xdns and openvpn
```

`config set` and `secret set` stay the simpler tool for one name. `secret set`
does not take the deployment lock, so it is the one to reach for while an
operation is stuck. The document is read from stdin and never from argv, so
pipe a credential from where it lives rather than keeping the document with
the value in it. [The parameters reference](../reference/parameters.md#several-names-in-one-change)
has the document's rules.

## What is not a parameter

| You want to change | How |
| --- | --- |
| A port, a log level, a limit | `config set`, if the release declares it |
| A credential | [`morzer secret`](secrets.md) — never a parameter |
| Several of these together, a credential included | [`config apply`](#change-several-at-once), one operation for all of them |
| The deployment profiles | [`config set installation.profile=<names>`](../reference/parameters.md#changing-the-profile), comma-separated, which applies the release under them; `apply --profile` for one run |
| The keys a release must be signed with | [`release trust add` / `remove`](../reference/release-commands.md#release-trust) |
| How many pre-update backups to keep | `config set retention.pre_update_backups=<n>` |
| No pre-update backup on a dev-mode machine | `config set backup.before_update=false` |
| The domains | `config set installation.domains=<a>,<b>`, which re-creates every running service |
| Whether a signature is required | `config set release.require_signature=true`, after `release trust add` |
| How many releases and ordinary backups to keep | `config set retention.releases=<n> retention.backups=<n>`; unset follows the manifest's [`retention`](../reference/manifest.md#retention) |
| How many attestations to keep | `config set retention.attestations=<n>` on this machine and `retention.attestations_remote=<n>` on each backup target; unset keeps them all. See [Keeping fewer of them](../reference/attestations.md#keeping-fewer-of-them) |
| How many facts runs the journal keeps | `config set retention.operations=<n>`; unset keeps `1000`, and every other operation is kept |
| How many months of the journal's archive to keep | `config set retention.operations_archive=<months>`; unset keeps all of it |
| The service topology | The vendor's, in the release's Compose files |

!!! danger "Parameters are not secrets"

    A parameter's value is visible in `docker inspect`, in `status --json`, in
    the journal and in `installation.yaml` in the clear. Anything that must not
    be visible belongs in the [secret state](secrets.md), which encrypts it at
    rest and renders it to tmpfs as a file.

## Editing installation.yaml does nothing

`/etc/<product>/installation.yaml` is a **report**. The manager reads its own
state file, so an edit there changes nothing at all — and `doctor` says so,
naming the fields that disagree:

```console
$ morzer doctor
config
  [warn] installation.yaml matches the recorded state: /etc/demo/installation.yaml
         disagrees with the recorded state (parameters.log_level); the recorded
         state is what runs
```

The file is rewritten from the recorded state by the next `config set`, or by
`morzer init --repair`.

## A hand edit is replaced

A configuration file the release renders, such as `/etc/demo/application.yaml`,
is rewritten from the release and the recorded parameters by every `apply`,
`update`, `rollback` and `config set`. An edit made to it by hand works until
the next one of those, and is then gone. An unattended update leaves the release
staged rather than replace an edited file, but nothing keeps the edit.

`morzer config diff` shows what would be replaced, before it is:

```console
$ sudo morzer config diff
--- /etc/demo/application.yaml
@@ -3,1 +3,1 @@
- log_level: debug
+ log_level: info

1 of 4 configuration files differ from what 1.2.0 renders.
`morzer apply` replaces them; a change meant to last belongs in a parameter.
```

The diffs go to stdout and the summary to stderr, and the command exits 0
whether or not anything differs; `doctor`'s `config.drift` check is the one that
warns. `--json` carries `release`, `targets`, `redacted`, `drift` (each
`{target, diff}`) and `unreadable` (each `{target, error}`), and the services
[below](#a-service-created-from-another-definition).

Every diff is scrubbed of this installation's secret values before it is shown,
because a value pasted into a file would otherwise print. When the secret state
cannot be decrypted, only the file names are shown and `redacted` is `false`.
A secret this installation does not hold, such as a third party's key pasted in
by hand, is not one it can recognise.

A file that cannot be read is listed apart and not compared. Run without
`sudo`, that is every root-only file. A change meant to last belongs in a
[parameter](../reference/parameters.md), if the release declares one, or in the
release.

### A service created from another definition

`config diff` also lists, under its own heading, the services whose containers
were created from another definition than the installed release declares. Compose
labels each container with the hash of the definition it was created from, and
`docker compose config --hash` prints the hash each service would get now; a
service whose containers carry another one is what the next `apply` re-creates.
That is a container started by hand with `docker compose up` from an edited file,
or one an older release created and nothing has re-created since.

```console
$ sudo morzer config diff
services created from another definition than 1.2.0 declares:
  web (1 of 2 containers)

no drift: the configuration file matches what 1.2.0 renders
1 service was created from another definition; the next `apply` re-creates it.
```

A stopped container is compared as a running one is. A service with no
container, a container of a service the release no longer declares, and a
one-off container `task run` left behind are not. `--json` carries the services
as `services` (each `{service, declared, running}`, with one hash per container)
and `services_compared`, which is `false` when the runtime could not be asked;
the summary then says why. `doctor` warns about them as `runtime.definition`.
An unattended update is not held for them: it re-creates every service from the
new release whatever it was created from, and loses nothing on disk.

## After a release changes what it declares

An update can add a parameter — it takes its default, and one with no default
waits for `config set` — or drop one. The update retires a value you recorded
for a dropped parameter, and says so. An operation that stops before it gets
there can leave the value bound to nothing, which `config list` reports as
**stale**, beneath its table:

```console
$ morzer config list
…
  ! recorded but no longer declared: legacy_flag
    clear with: morzer config unset legacy_flag
```

Nothing is blocked over it. Dropping a parameter is the vendor's decision, and
refusing every command until you tidy up would help nobody. `config unset`
clears it even while another parameter is still waiting for a value.
