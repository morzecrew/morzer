---
title: Parameters
icon: lucide/sliders-horizontal
summary: The knobs a release exposes, how to set them, where the values go, and why they are not secrets
---

# Parameters

A parameter is a value the **release declares** and the **operator chooses** —
a port, a log level, an upload limit. The release says which exist and what
each accepts; the manager refuses anything else.

Declared, rather than free-form, because a free-form setting has no failure
mode for a typo: `htpp_port: 9000` would be accepted, ignored, and discovered
much later as "the port did not change".

## Setting one

After install, with [`config set`](#changing-one-after-install). At install
time:

```sh
morzer init --release ./bundle --set http_port=9000 --set log_level=debug
```

`--set` needs a `--release` to validate against — there is nothing to check a
value against without the manifest that declares it — and a value the release
does not accept is refused before anything is created:

```text
[4/6] stage release bundle
        failed: parameter "log_level"
        hint: log_level accepts debug, info, warn, error; default info -- Application log verbosity
```

`--set-file name=path` reads a value from a file instead, and `-` reads it from
standard input. It is how a multi-line [text value](#text-values) is given at
install time:

```sh
morzer init --release ./bundle --set-file rules=./rules.txt
```

The chosen values are recorded in the installation's state, and shown in
`installation.yaml`:

```yaml
parameters:
  http_port: "9000"
  log_level: debug
```

Stored as written, and re-validated against the release on every operation. A
release that later narrows an enum, or drops a parameter, surfaces as an error
naming the value rather than silently reinterpreting it.

## Where a value goes

Every declared parameter reaches three places, always under the same name, and
always present — an unset one carries the release's default, so nothing has to
tell "unset" from "set to the default":

| Consumer | Form | Example |
| --- | --- | --- |
| Compose files | `<PRODUCT>_PARAM_<NAME>` | `${DEMO_PARAM_HTTP_PORT}` |
| Configuration templates | `.Parameters.<name>` | `{{ .Parameters.http_port }}` |
| Hooks | `<PRODUCT>_PARAM_<NAME>` | `$DEMO_PARAM_HTTP_PORT` |

The `PARAM_` in the middle is not decoration. Without it a parameter named
`data_dir` would export `DEMO_DATA_DIR` — [a variable the manager already
owns](hooks.md) — and take the deployment's storage with it.

## The manifest follows the value

Two manifest fields interpolate parameters, and they are the two that would
otherwise contradict a changed port:

```yaml
requirements:
  ports: ["{{ .Parameters.http_port }}"]

health:
  checks:
    - name: api
      type: http
      url: "http://127.0.0.1:{{ .Parameters.http_port }}/health/ready"
```

Without this, changing a port gives you a deployment that works and an `apply`
that fails: Compose publishes 9000, preflight checks that 18080 is free, and the
health probe asks 18080 and times out. The three have to move together.

Only these two fields. They see `.Parameters`, and `.Profiles` with `has`,
so a port only a profile publishes is required only where the profile is
selected ([Ports](manifest.md#ports)). Nothing else: not paths, not secrets,
not the installation. A health URL able to interpolate a secret path is a
health URL able to put one in a log line.

## Only declared values reach the runtime

Setting `DEMO_PARAM_HTTP_PORT` in your shell does nothing. The manager builds
the runtime's environment from an allow-list plus the declared parameters, so
the recorded configuration is what runs.

This is deliberate, and it closed a real hole: the environment used to be
inherited wholesale, which meant any `<PRODUCT>_*` variable in a shell
interpolated into a Compose file — undocumented, unvalidated, unrecorded, and
invisible to the manifest that was supposed to describe the release.

What still passes through is what a tool needs to run at all: `PATH`, `HOME`,
`TMPDIR`, the `XDG_*` directories, Docker's own client configuration
(`DOCKER_HOST`, `DOCKER_CONTEXT`, `DOCKER_CONFIG`, the TLS variables),
`SSH_AUTH_SOCK`, and the proxy variables.

## Types

| Type | Accepts | Normalised to |
| --- | --- | --- |
| `port` | 1–65535 | the number |
| `int` | a whole number | the number |
| `bool` | `true`, `false`, `1`, `0`, `TRUE`… | `true` or `false` |
| `string` | anything | trimmed |
| `enum` | one of the declared `values` | as written |
| `duration` | `30s`, `5m`, `2h` | canonical form |
| `bytes` | `512KiB`, `25MiB`, `2GiB` | canonical form |
| `text` | several lines of UTF-8, up to 64 KiB | LF line endings, trailing newlines removed |

Values are normalised, so ` 9000 ` and `9000` cannot become two different ports
downstream. Port `0` is refused: Compose reads it as "pick any", and the health
check would then probe a port nothing is listening on.

!!! danger "Parameters are not secrets"

    A parameter's value is visible in `docker inspect`, in `status --json`, in
    the journal, and in `installation.yaml` in the clear.

    Anything that must not be visible is a **secret**. Secrets are declared in
    their own schema, encrypted at rest, rendered to a tmpfs directory as files
    with mode `0400`, never passed as environment, and audited by `doctor`. See
    [Secret commands](secret-commands.md) and
    [How secrets work](../explanation/secrets.md).

## Text values

A `text` parameter holds several lines: routing rules, an allow list, a
fragment of the product's own configuration. Line endings become LF and
trailing newlines are removed, and nothing else is trimmed, so indentation
survives. A value is at most 64 KiB once normalised, and a NUL byte or invalid
UTF-8 is refused.

Set one from a file, from standard input, or in your editor:

```sh
morzer config set --set-file rules=./rules.txt
generate-rules | morzer config set --set-file rules=-
morzer config edit rules
```

`--set-file` works for every type, and on `init` too. Whatever the type, it
refuses a file holding a NUL byte or invalid UTF-8: no process environment can
carry a NUL, and the recorded state is JSON, which would replace invalid bytes.

`config edit <name>` opens one text parameter's value alone, as plain text, in
`$VISUAL` or `$EDITOR`, and needs a terminal. Saving it runs `config set`.
Saving it unchanged changes nothing, and so does emptying it. To clear a value,
`config set rules=` records an empty one where the release declares a default,
and `config unset rules` returns to that default. A parameter with no default
cannot be left empty.

What each view shows:

| Where | A text value |
| --- | --- |
| `config list` | the first line and a count, such as `DOMAIN-SUFFIX,example.ru (42 lines)` |
| `config get`, `config list --json` | the whole value |
| `installation describe`, `installation.yaml` | the whole value, as a block scalar |
| the `config set` summary | the line counts before and after, such as `set rules (42 → 44 lines)` |

`config get rules > rules.txt` writes back what `--set-file rules=rules.txt`
reads.

A text value is not secret, like every parameter. Anything that must not be
visible in `docker inspect` or `installation.yaml` is a secret.

## Changing one after install

See [Changing configuration](../operating/changing-configuration.md) for the
operator's walkthrough. In short:

`morzer config set` takes the deployment lock, validates the value, records it,
re-renders the configuration, re-creates the services the release says depend
on it, and then waits for the release's health checks. A check that fails undoes
the change. Only the re-created services are waited on, so a service they depend
on that is already unhealthy does not fail the change, unless the release makes
them wait for it to be healthy (`condition: service_healthy`). With nothing re-created,
there is nothing to wait for. A dependant behind a profile that is not active is not re-created: it
reads the value when the profile is turned on and it is created.

```sh
morzer config list                    # every parameter, its value, and where it came from
morzer config list --describe         # and what the release says about each one
morzer config get http_port           # the value alone, for a script
morzer config set http_port=9000      # validate, record, re-create the dependants
morzer config set --set-file rules=rules.txt   # a value from a file; - is stdin
morzer config edit rules              # a text value in your editor
morzer config unset http_port         # back to the release's default
morzer config set http_port=9000 --dry-run   # the step list, and the config diff
```

`morzer config get` prints the value alone, with no decoration, so it
substitutes directly into a script. `config list` names the source of every
value, so *what have I changed on this machine* is answerable without diffing
against the bundle:

```text
demo 1.2.0

  NAME       VALUE  TYPE  SOURCE
  http_port  9000   port  installation
  log_level  info   enum  release
```

`config list --describe` adds, beneath the table, each parameter's
`description`, the values an `enum` accepts, and the services a change
re-creates. `config list --json` carries all of it, with or without the flag.

### Several names in one change

`morzer config apply` changes settings, parameters and secrets together as one
operation. It reads a change document on stdin:

```yaml
settings:
  installation.profile: xdns,openvpn
parameters:
  upstream_protocol: openvpn
secrets:
  upstream_openvpn: |
    client
    remote vpn.example 1194
unset:
  settings: []
  parameters: [legacy_proxy]
  secrets: [upstream_socks_password]
```

```sh
morzer config apply < change.yaml            # apply it
morzer config apply --dry-run < change.yaml  # the steps, and the config diff
```

The document's rules:

- **Stdin only.** There is no path argument, so a secret value never reaches
  argv. A terminal on stdin is refused.
- **Strict.** An unknown section, a list or a map where a value goes, a null,
  a tag, an anchor and an alias are refused, each with its line. A syntax
  error reports only its line and column, because the parser's message quotes
  the document and the document holds secret values.
- **A value is the text it was written as.** `9000` and `"9000"` are the same
  value, `yes` stays `yes`, and `1.10` is not turned into `1.1`. The parameter's
  own type then parses it, as `config set` does. A `text` value takes a block
  scalar (`|`).
- **An empty value is written `''`.** `name:` with nothing after it is
  refused; to remove a value, list the name under `unset`.
- **A secret value loses one trailing newline**, as a piped `secret set` value
  does, so `|` stores the bytes `printf '%s\n' "$v" | morzer secret set` would.
- **At most 1 MiB** in all.

It is refused whole, before anything changes, for any of these, and every
problem is listed at once:

| Refused | Why |
| --- | --- |
| A setting `config set` does not know, or a value it refuses | as `config set` refuses it |
| A parameter the release does not declare, or a value its type refuses | as `config set` refuses it |
| A secret the release does not declare | `secret set` would store it unrendered; in a document it is more likely a typo |
| An empty secret value | list it under `unset.secrets` to remove it |
| Unsetting a secret the release declares `required`, without `--force` | as `secret remove` refuses it |
| A name both set and unset | the document says two things about it |

Unsetting a secret the release no longer declares is allowed when one is
stored, as `config unset` clears a stale parameter.

What it touches:

- **A profile change on a running product** applies the release under the new
  profiles, as [changing the profile](#changing-the-profile) does, and
  re-creates every service.
- **Otherwise, while it runs**, it re-creates once the union of every running
  service (on a domain change), the services the changed parameters declare,
  and the dependents of the changed secrets. Only services the active profiles
  start are touched.
- **A change of secrets alone** restarts their dependents, as `secret set`
  does.
- **While the product is stopped**, it records, stores and renders, and
  `morzer start` brings the services up with the new values. **Before anything
  is created**, it stores the secrets, and renders the configuration when the
  change reaches it.

After a re-create or a restart it waits for the release's health checks. If
any step fails, every value is put back: the installation, each secret with
the change time it had, the rendered files, and the services on the old
values. If putting something back fails too, the operation ends needing manual
intervention, as any operation whose undo fails does. The journal names what
changed by section, never a value.

While containers exist, removing a required secret fails even with `--force`:
the secrets are loaded before they are rendered, a release missing a required
one is refused there, and the change is undone. `--force` lets a document
remove one before anything is created.

### Installation settings are not parameters

A parameter is declared by the vendor and reaches the deployment. An
**installation setting** is your arrangement with the manager — whether it may
contact a registry, which reference it follows — and changes nothing that is
running. The two exceptions are `installation.domains` and
`installation.profile`, below.

They share `morzer config` because that is where you look to change a value, and
they cannot collide: a parameter name is lowercase letters, digits and
underscores, so a dotted name is always a setting.

```sh
morzer config settings                       # every setting, its value and what it means
morzer config set update.check=true          # a setting: a flag, no services touched
morzer config unset update.channel           # back to absent, which is always the safe state
```

| Setting | Meaning |
| --- | --- |
| `update.check` | Contact the vendor's registry unprompted, for `doctor` and `status`. Absent means off. |
| `manager.check` | Ask GitHub unprompted whether a newer manager is published, for `doctor` and when the console starts. Absent means off. See [upgrading the manager](../operating/upgrading-the-manager.md). |
| `update.channel` | A mutable reference to follow. See [following a channel](../operating/updating.md#following-a-channel). |
| `update.auto_apply` | Install what the channel offers, when the release declares a failure cannot end needing a database restore. |
| `update.prune_releases` | End every update that succeeds by pruning releases past `retention.releases`, and their images, as a dev-mode machine does. The current, previous and staged releases are never pruned, and a prune that fails does not fail the update. Absent means off. |
| `update.schedule` | When the update timer follows the channel — and installs, if `update.auto_apply` allows — as a systemd `OnCalendar` expression. This is the maintenance window. Absent takes daily at 03:30. See [unattended updates](../operating/unattended-updates.md#the-maintenance-window-is-an-oncalendar-expression). |
| `update.randomized_delay` | How long each update tick may wait at random, as a duration in whole seconds such as `30m`; `0` for none. Absent takes 30 minutes, or none on a [dev-mode](../operating/unattended-updates.md#dev-mode-a-machine-that-is-a-sandbox-from-birth) machine. `morzer status` shows it with the schedule. |
| `backup.schedule` | When scheduled backups run, as a systemd `OnCalendar` expression. Absent takes the nightly default. |
| `backup.scheduled` | Whether this manager runs backups on a timer at all. Absent means it does. |
| `doctor.schedule` | When the [scheduled `doctor`](../operating/notifications.md#the-scheduled-doctor) runs, as a systemd `OnCalendar` expression. Absent takes the morning default, `*-*-* 06:00:00`. |
| `fleet.schedule` | When the [fleet row](fleet.md#publishing-on-a-schedule) is published, and its facts refreshed before it, as a systemd `OnCalendar` expression. Absent takes the hourly default, `*-*-* *:00:00`. Refused while `fleet.interval` is set, unless the same `config apply` unsets it. |
| `fleet.interval` | How often the fleet row is published instead, a duration of at least `1m`: every interval after the last, as the sync timer runs, with a random delay of a third of it, and two minutes after boot. On a Mac launchd runs it every interval with no random delay, and the start at boot publishes once an interval has passed since the last. Refused while `fleet.schedule` is set, unless the same `config apply` unsets it. Absent runs the calendar. |
| `fleet.heartbeat` | The longest a fleet row nothing in which changed but `published_at` is left on a target, a duration of at least `1m` and of at least the fleet interval: the timer still runs at the interval, and writes such a row only once the heartbeat could pass before the next run. In force only while the timer runs on an interval, and for a [schema 10](fleet.md#the-authoritys-schema) row; see [a heartbeat](fleet.md#a-heartbeat). Absent writes the row at every run. |
| `fleet.interval_min`, `fleet.interval_max` | The shortest and longest `fleet.interval` the authority's document may set, held to them; at least `1m`. Absent takes `1m` and `1h`. They never hold this machine's own `fleet.interval`. |
| `doctor.scheduled` | Whether `doctor` runs on a timer. Absent means it does, while a notify target or a metrics export is configured; with neither there is no timer. |
| `metrics.textfile` | The node exporter's textfile directory, which a timer writes this installation's metrics into every minute. An absolute path to an existing directory, with no whitespace, quotes, backslashes or `%`. Absent means no export. See [monitoring with Prometheus](../operating/monitoring-with-prometheus.md). |
| `backup.before_update` | Whether an update takes a backup before it changes anything. Absent means it does. Only a [dev-mode](../operating/unattended-updates.md#dev-mode-a-machine-that-is-a-sandbox-from-birth) machine may set `false`; on a production machine, `update --skip-backup --force` skips it for one update. |
| `retention.pre_update_backups` | How many of the newest pre-update backups retention keeps, on top of the ordinary count; at least `1`. Absent takes `3`. See [retention](../operating/backups.md#retention). |
| `retention.releases` | How many releases the store keeps beside the current, previous and staged ones, which are never pruned; at least `1`. Absent takes the release's `retention.releases`. |
| `retention.backups` | How many of the newest backups retention keeps; at least `1`. Absent takes the release's `retention.backups`. |
| `retention.attestations` | How many of the newest [attestations](attestations.md#keeping-fewer-of-them) this machine keeps; at least `1`. Absent keeps them all, and no release sets it. A statement a backup target should hold and does not have yet is never removed. |
| `retention.attestations_remote` | How many of this installation's newest [attestations](attestations.md#keeping-fewer-of-them) each backup target keeps; at least `1`. Absent removes none from any target, and no release sets it. The newest that succeeded stays, and so does everything newer. |
| `retention.operations` | How many finished facts runs the [operation journal](../explanation/the-step-engine.md) keeps; at least `1`. Absent keeps `1000`, and no release sets it. Every other operation, and one unfinished or needing attention, is kept whatever it says. The facts runs past it move to the journal's archive, which `history --limit 0` and `history <id>` read, and their [attestations](attestations.md#a-facts-runs-statements) are removed from this machine and from each backup target, but the newest that succeeded. |
| `retention.operations_archive` | How many months back from the current one the operation journal's [archive](../explanation/the-step-engine.md) keeps; at least `1`. Absent keeps all of it, and no release sets it. The file of each month further back is removed as the next operation lets the deployment lock go: `history` no longer lists its operations, and an [older attestation](objects-on-a-target.md) a backup target holds under one of their names is no longer read as this installation's. `2` set in December keeps October, November and December. |
| `secrets.allow_unencrypted_disk` | On a Mac, render secrets with FileVault off, and on Windows with BitLocker off. Without it, every render and every `secret` change refuses there, exit 6. `true` is journalled, and `doctor`'s `secrets.disk-encryption` then warns while the disk is unprotected, where it fails without it. Linux renders to a tmpfs and does not read it. |
| `release.require_signature` | Refuse any release not signed by a key [`release trust`](release-commands.md#release-trust) lists. `true` needs a trusted key; `false` is refused while `update.auto_apply` is on, and is journalled. See [unattended updates](../operating/unattended-updates.md#turning-it-on). |
| `installation.domains` | The public names the product is served under, comma-separated; the first is canonical. Each is a host name or an `https://` URL. A change renders the configuration and re-creates every running service. |
| `installation.profile` | The [deployment profiles](manifest.md#runtimes) the release is rendered and started with, comma-separated; a selection the installed release can deploy. Absent, or empty, is the base files. A change on a running product applies the release under it. |
| `sync.target` | Where this installation's desired-state documents are: a backup target URL, or a `git+https://` or `git+ssh://` repository, which then carries the row and facts too (see [in a git repository](desired-state.md#in-a-git-repository)). Set locally; a document can never change it. |
| `sync.credentials` | The secret holding `sync.target`'s credential document, as `backup target add --credentials` names one. On an object store, read-only access, with listing, scoped to `state/<product>/<installation-id>/`, is all it needs; a git repository's credential also pushes the machine's fleet ref. |
| `sync.proxy` | Proxies `sync.target` is reached through, comma-separated and tried in order, never bypassed. See [reaching a target through a proxy](backup-targets.md#reaching-a-target-through-a-proxy). |
| `sync.proxy_credentials` | The secrets holding `user:password` for the `sync.proxy` at the same position, comma-separated, empty for none. |
| `sync.authority` | The public keys a document must be signed with, comma-separated, one per suite: the authority's minisign key, the bare line or after `minisign-ed25519:`, and its `mldsa65:` key once it [signs with one](desired-state.md#state-key-generate). A post-quantum key alone, or two of one suite, is refused. With an ML-DSA key pinned, a document must carry a signature by it too. Changing it is journalled. A new minisign key clears the serials this machine applied and refused, so a new authority starts a watermark of its own; adding or removing the ML-DSA key keeps them. |
| `sync.recipient` | The authority's age recipient, which this machine's published facts are encrypted to. |
| `sync.interval` | How often the sync timer fetches, a duration of at least `1m`, or `10s` with a git `sync.target`, whose tick reads only a ref that moved. Absent takes `15m`. With `sync.hint`, the longest the target goes unlisted. A document's `sync.interval` stands in for it while `sync.allow_intervals` lets it; `config get` still reads this one. |
| `sync.hint` | A DNS name whose TXT strings the publisher changes after each publish. With one, the timer reads it every `sync.hint_interval` and lists the target only when they changed, or once the last listing is older than `sync.interval`. Refused with a git `sync.target`, as are its three settings below. See [a hint](desired-state.md#a-hint). |
| `sync.hint_interval` | How often the sync timer reads `sync.hint`, a duration of at least `10s`. Absent takes `1m`. Longer than `sync.interval`, the timer ticks every `sync.interval` instead, so the target is still listed that often. |
| `sync.hint_spread` | The most a changed `sync.hint` waits before the timer lists the target, so machines do not all list in the same second. Absent takes `30s`; longer than `sync.interval` waits `sync.interval` at most. |
| `sync.hint_resolver` | A DNS over HTTPS resolver `sync.hint` is read through, an `https://` URL with no login, query or fragment. With `sync.proxy` set it is reached through those proxies alone, never directly; without, as the store is without one, which honours `HTTPS_PROXY` and `NO_PROXY`. Changing it forgets what the hint last said. Absent is the system resolver. See [a hint](desired-state.md#a-hint). |
| `sync.enabled` | Fetch and apply desired-state documents on a timer. Refused without `sync.authority` and `sync.target`. Absent means off. |
| `sync.allow_release` | Whether the authority's document may [name the release](desired-state.md#naming-the-release) this machine installs from its own channel: `off`, `gated`, where a named release must pass the update timer's gate, or `ungated`. Anything but `off` needs `release.require_signature` with a trusted key, `update.channel` and `update.check`, and none of them can be turned off while it is on. Absent means off. |
| `sync.allow_intervals` | Whether the authority's document may [set how often this machine syncs and reports](desired-state.md#setting-the-intervals): `off`, or `bounded`, where each value is held between the bounds below. Turning it off puts this machine's own intervals back in force at once, in a journalled change. Absent means off. |
| `sync.allow_manager` | Whether the authority's document may [name the least morzer](desired-state.md#naming-the-least-morzer) this machine runs, and so update it: `off` or `on`. One binary serves every installation on the machine, so each must have it `on`, one that does not sync included. Absent means off. |
| `sync.interval_min`, `sync.interval_max` | The shortest and longest `sync.interval` the authority's document may set. The minimum is at least `1m`, or `10s` with a git `sync.target`, and moving the target off git is refused while it is under `1m`. Absent takes `1m`, on a git target too, and `1h`. |
| `sync.hint_interval_min`, `sync.hint_interval_max` | The shortest and longest `sync.hint_interval` the authority's document may set; at least `10s`. Absent takes `10s` and `10m`. |

`backup.schedule` is the same value `morzer init --backup-schedule` takes, and
until it was a setting it could not be changed afterwards at all. Changing it
rewrites the timer unit; unsetting it returns the default rather than turning
backups off, because an empty `OnCalendar` is a unit systemd refuses to load.

Both schedules are checked with systemd's own parser before they are stored —
by `config set`, and by `init --backup-schedule` before anything is created — so
an expression systemd cannot read is refused rather than left as a timer that
never loads. On a host without `systemd-analyze` there is nothing to ask, and
the value is stored as given.

Under systemd, each backup, fleet and doctor run is delayed, so machines that
share a bucket or a receiver do not all reach it at once: by never more than 15
minutes for backups and fleet rows or 30 for `doctor`, and by at most a third of
the shortest gap between the schedule's runs where `systemd-analyze` can measure
that gap. On systemd 247 or later the delay stays the same on a machine, so a
five-minute schedule runs every five minutes; an older systemd draws a new one
for every run. On a Mac, launchd runs each schedule at the time it names, with
no delay. The update timer keeps its own spread, `update.randomized_delay`.

### Schedules on a Mac

A schedule keeps systemd's `OnCalendar` grammar on a Mac, and launchd runs it at
fixed times, so `config set` takes the expressions that say one exactly:

| Form | Example |
| --- | --- |
| A time each day | `*-*-* 02:30`, `02:30:00` |
| Weekdays and a time | `Sun *-*-* 04:00`, `Mon..Fri 09:00`, `Mon,Thu 09:00` |
| A day of the month, or a month | `*-*-01 03:00`, `*-12-25 07:00` |
| A minute of every hour | `*:15`, `*-*-* *:00:00` |
| A name | `hourly`, `daily`, `weekly`, `monthly`, `quarterly`, `semiannually`, `yearly` |

Refused, naming these forms: a repetition such as `*:0/5`, a range or list of
times, seconds other than `00`, a year, a time zone, and a weekday beside a day
of the month, which launchd would run on either.

A retention count takes effect where retention already runs: backups after a
backup, and releases at `morzer release prune`. An update prunes releases only
on a [dev-mode](../operating/unattended-updates.md#dev-mode-a-machine-that-is-a-sandbox-from-birth)
machine or with `update.prune_releases`; on any other machine old releases stay
until `release prune` runs, and `doctor` says how many are past the count.
Setting one prunes nothing by itself.

`release.require_signature` applies from the next `release fetch` or `update`.
The installed release keeps running and nothing already in the store is checked
again, but an `update --to` a stored release whose signature does not verify is
then refused.

### Changing the domains

```sh
morzer config set installation.domains=demo.example,www.demo.example
morzer config unset installation.domains     # no domain, as an install without --domain
```

A domain reaches the deployment three ways: the templates' `.Domain` and
`.Domains`, the services' `DOMAIN` variable, and the public URL `status` shows.
No release says which services read it, so the change renders the configuration
and re-creates **every running service**, which is a short outage. It runs as
one `config` operation in `morzer history`: a render that fails puts the old
domains back, and `--dry-run` shows the steps without running them.

While the product is [stopped](../operating/taking-a-product-down.md), nothing is
re-created: `morzer start` brings every service up with the new value.

morzer issues no certificate for a new domain. Whatever terminates TLS, the
release's proxy or yours, needs one before the name is served.

### Changing the profile

```sh
morzer config set installation.profile=embedded
morzer config set installation.profile=embedded,xdns   # several, where the release allows
morzer config unset installation.profile     # the base files, as an install without --profile
```

The profile chooses which of the release's files are deployed, so a change can
add services and remove others. On a running product it applies the release
under the new profile, as `morzer apply` does, and re-creates **every
container**, including any whose definition is unchanged, since a service can
read `.Profile` from a rendered file. Services the new profile does not declare
are removed. It runs as one `config` operation in `morzer history`: a step that
fails brings back the old profile, its files and its services, and `--dry-run`
shows the steps without running them.

While the product is stopped, or nothing is running, the change is recorded and
rendered, and the next `morzer start` or `morzer apply` deploys it. A runtime
that cannot say what is running refuses the change.

Several profiles are a comma list, where the release lists them as
[`combinable`](manifest.md#combinable-profiles): any of those, plus at most one
other. The order you name them in does not count. The release decides the
order their files are layered in, and that is the order `config get` shows.
Naming the same profiles in another order changes nothing and runs nothing.

A name the installed release does not declare is refused, and so are two
profiles it does not let run together. `apply --profile` and `update
--profile` still choose a selection for one run and leave the recorded one as
it is; each says so when the two differ. An update or rollback to a release
that does not declare a recorded profile, or does not let the recorded ones run
together, is refused before it starts, even with `--profile`: change the
selection first, to one both releases accept, or unset it.

### `config diff`

```sh
morzer config diff            # each file that differs, then a summary on stderr
morzer config diff --json     # release, targets, redacted, drift, unreadable, services, services_compared
```

Renders every configuration file from the installed release and the recorded
parameters, and shows where the file on disk differs, scrubbed of secret
values, and which services were created from another definition than the
release declares. It changes nothing and exits 0 whether or not a file differs. What the
output means, and what replaces a hand edit, is in
[A hand edit is replaced](../operating/changing-configuration.md#a-hand-edit-is-replaced).

## Turning scheduled backups off

Two ways, and they are not the same thing.

```sh
morzer config set backup.scheduled=false   # this machine's backups are not morzer's job
systemctl disable --now demo-backup.timer  # this timer, on this machine, stops
```

The setting decides whether the timer **exists**. Declaring it removes the
backup service and timer, and `morzer doctor` stops asking how old the last
backup is — you have told it the job belongs to something else, which is a
declaration it can read rather than a fact it would be guessing at. It travels
with the installation, so `morzer init --repair` reproduces it and
[`installation describe`](installation-commands.md#installation-describe) records it.

`systemctl disable` decides whether an existing timer **runs**, and it now
sticks: reconciliation no longer re-enables a unit that already exists. The
units are reconciled when a setting or a target changes, and after each
`apply`, `start` and `update` that succeeds, so a machine an older manager set
up gets the units this one writes without being switched back on. Only
`morzer init --repair --install-units` switches it back on, which is the one
command whose job is to put a machine right. `doctor` reports a unit you
disabled as `not enabled`, and names both ways out of that.

`systemctl mask` does not work on a generated unit, and that is settled rather
than pending. A mask is a symlink to `/dev/null` at
`/etc/systemd/system/<unit>`, and that is exactly where morzer writes the unit,
so the path is already occupied. The units live there deliberately: systemd
loads `/etc/systemd/system` in preference to `/usr/lib/systemd/system`, so the
file morzer writes is the one that takes effect, and moving them elsewhere would
leave an older copy silently winning on every machine that already has one. Use
either of the two above — between them they say everything a mask would.

Taking a backup by hand is unaffected by both: `morzer backup` still works, and
a backup that exists is still expected to reach a target.

Settings and parameters are set in separate commands. They run on different
machinery — one converges a deployment, the other writes a flag — so a mixed
command is refused rather than half-applied.

### It re-creates, it does not restart

A published port is fixed when a container is created. `docker compose restart`
restarts the *existing* containers, so a restart after a port change would
report success and leave the old mapping in place. `config set` re-creates the
affected services instead, forced: a service that reads the value only from a
rendered file has an unchanged Compose definition, and a plain `up` would leave
it running with the file's old contents.

This is the opposite of [`secret rotate`](secret-commands.md), which restarts:
a secret reaches a container as a mounted file, and restarting re-reads it.

A parameter that declares no dependent services is recorded and takes effect on
the next `apply`. The summary says which of the two happened, and says it in the
tense it happened in — a `--dry-run` never claims a service was re-created.

### A network another project's container is on

A parameter can change a Compose network's options, such as its MTU, and Compose
re-creates the network to apply them. Every service on that network is
re-created with it, not only the ones the parameter names: Compose stops only
the services it is asked to bring up before removing a network, and another
service still on it would keep the removal failing or, from Compose 5.7, leave
the network as it was. The summary names the
parameter's services; Compose's own output shows the others. The daemon refuses
to remove a network that a container of another project, or one started with
`docker run`, is attached to, and by then Compose may have re-created another
network and disconnected its containers. So before anything starts, Compose is
asked which networks the change re-creates, and a change that would re-create
one with such a container already on it is refused, naming the container and the
network. No container is touched. Disconnect it with `docker network disconnect
<network> <container>` and run the change again. A one-off run of the
installation on such a network, a migration, a task or a `docker compose run`,
refuses the change too, named as the installation's: do not disconnect it, but
wait for it to finish. `apply`, `update`, `rollback` and `task run` refuse the
same way. A Compose that cannot answer is not asked,
and the change goes ahead.

The check sees only what is attached when it runs, so a change can still fail
part-way: a container can attach after it, or the change can fail for another
reason. The undo of `config set` and of `update` then first connects each
container to every existing network its service declares that it is not on,
and re-creates the services with the old values. Each container is replaced
with its volumes, as any re-create replaces it.

Under Quadlet, a network whose `.network` file or the values it names changed
is re-created the same way. Its containers are stopped, the network removed and
created again, and the containers started, whichever services the change names.
Podman refuses to remove a network another container is on, running or only
created, so a change that would re-create one with such a container on it is
refused before anything stops, naming both. Remove it, or disconnect it with
`podman network disconnect <network> <container>`, and run the change again.
A migration or a task of the installation running on the network refuses it
the same way, and is never stopped for it: run the change again once it has
finished.

### A value an older release left behind

A release that drops a parameter leaves its recorded value bound to nothing.
That is the vendor's decision, so it is reported rather than refused:
`config list` marks it stale, and `config unset <name>` clears it.
