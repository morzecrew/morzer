---
title: Writing hooks
icon: lucide/plug
summary: The product-specific logic a bundle ships, and what the manager does with what it says
---

# Writing hooks

Hooks are executables inside your bundle. They are the only way to add
product-specific logic without changing the manager, which is why the
[ABI](../reference/hooks.md) is a stable contract rather than an implementation
detail.

This page is how to write one. The reference is what you can rely on.

## The shape of a hook

```yaml title="manifest.yaml"
operations:
  migrate:
    kind: hook
    command: ["hooks/migrate"]
    timeout: 10m
```

A hook is a file in your bundle with the executable bit set. A declared hook
that is missing, or one that is not executable, is a **validation error** —
caught by `release verify` in your CI, before an operator ever sees it.

The working directory is the release root, so relative paths to your own files
work. The command is resolved against the release root too: a hook named
`backup` runs *your* `hooks/backup`, never something on `PATH` that shares the
name.

A hook runs on the host, as root. In a release made for a Mac it runs on macOS
too, with macOS's tools; [Running a release on a
Mac](running-on-a-mac.md#write-hooks-for-both-hosts) says what that rules out.
No hook runs on Windows yet: a release that lists `windows` gives each hook
the [`platforms`](../reference/manifest.md#hooks-for-some-platforms) it runs
on, `[linux]` say, and declares no hook that would run there.

## What a hook is told

Everything arrives as environment variables namespaced with your product name:

```sh
"${DEMO_DATA_DIR:?DEMO_DATA_DIR is required}"
"${DEMO_BACKUP_DIR:?}"
"${DEMO_SECRETS_DIR:?}"
"${DEMO_RESULT_FD:-3}"
```

Use `:?` as above. A hook that silently does nothing because a variable was
empty is much worse than one that fails loudly with the variable's name.

The full list is in the [ABI reference](../reference/hooks.md#environment).

## What a hook says back

Three exit codes, and one file descriptor.

| Exit | Meaning |
| ---: | --- |
| `0` | It did the work |
| `2` | **Nothing to do** |
| other | Failure |

Exit 2 is worth using. It is how `apply` reports "migrations: nothing to run"
rather than implying work happened, and it is what makes an idempotent run
readable.

Structured output goes to **file descriptor 3**, not stdout — stdout is your
log, and a hook whose logging is constrained by the manager's parsing is a hook
you will fight with:

```sh
printf '{"message":"migrated %s -> %s","schema_version":%s}' \
    "$current" "$target" "$target" >&"${DEMO_RESULT_FD:-3}"
```

## The migrate hook

The most consequential one, because what it reports decides whether a rollback
is allowed later:

```sh title="testdata/bundle/hooks/migrate"
--8<-- "testdata/bundle/hooks/migrate"
```

Three things to copy from it:

1. **It reports `schema_version`.** That is how the manager knows what the
   database is at, and it is the number a future rollback checks against your
   `database_schema_max`. A migrate hook that does not report one leaves every
   later rollback decision uninformed.
2. **It exits 2 when the schema is already current**, so a re-`apply` says
   "nothing to run" instead of claiming a migration.
3. **It is idempotent.** `apply` is idempotent, so everything it calls has to
   be. Check the current state and do nothing if it already holds. A
   `restore` runs it too, once the data is back and before the services
   start, to bring a database restored at an older schema forward. A
   restore of a stopped product leaves it stopped, and `morzer start` runs
   it then.

!!! warning "A migration cannot be undone by the manager"

    `migrate` is deliberately not compensable. If it fails partway, no automatic
    action the manager knows about can put the database back, so the operation
    ends in `requires-manual-intervention` — exit 12 — and keeps surfacing until
    a human clears it. Write migrations that fail cleanly.

## The backup and restore hooks

```sh title="testdata/bundle/hooks/backup"
--8<-- "testdata/bundle/hooks/backup"
```

The manager creates and owns `BACKUP_DIR`; you write into it and report what you
produced, with checksums, so the backup manifest is self-describing and
verifiable without your tooling.

Restore is the mirror image, and by the time it runs the manager has already
verified the backup, stopped every writer, and obtained a typed confirmation
from the operator:

```sh title="testdata/bundle/hooks/restore"
--8<-- "testdata/bundle/hooks/restore"
```

A restore cut off inside the hook is not resumed by default: nothing tells the
manager how far the hook got. Declare `restartable: true` on `operations.restore`
when running the hook again from the start puts the data where one full run
would, because it replaces what it restores, such as a database dropped and
loaded again, rather than adding to it. `morzer restore --resume` then runs the
hook again. The example bundle's hook extracts over what is there, so it does
not declare it. The field needs `min_manager_version: "0.14.0"`.

## Health checks

```yaml
health:
  checks:
    - {name: api, type: http, url: "http://127.0.0.1:18080/health/ready", timeout: 30s}
    - {name: db, type: command, command: ["hooks/check-db"], timeout: 15s}
```

An `http` check runs from the **host**, so the port has to be published by your
Compose file. A `command` check is a hook, for anything HTTP cannot answer:

```sh title="testdata/bundle/hooks/check-db"
--8<-- "testdata/bundle/hooks/check-db"
```

## The smoke test

Runs after health passes, and answers a different question: not "is it up" but
"is it behaving".

```sh title="testdata/bundle/hooks/smoke-test"
--8<-- "testdata/bundle/hooks/smoke-test"
```

A smoke-test failure fails the `apply`, and on an update that means the release
pointer goes back. Make it check something that would actually be broken by a
bad deployment — a rendered config that is missing, a secret that did not
render — rather than something that is true whenever the process started.

## Boot steps

A [boot step](../reference/manifest.md#boot) is a command from your bundle that
systemd runs at every boot of a Linux host, at the stage it names, with no
manager process around it. Its environment is the [hook
ABI](../reference/hooks.md#a-boot-step) less what has no meaning at boot, read
from a file. Write it to these rules:

- **Idempotent.** It runs at every boot, and again on `systemctl restart`,
  which is how you reproduce the second run. Adding a rule that is already
  there, or loading a module already loaded, must succeed.
- **No network at `before-network`.** Nothing is configured yet: no DNS, no
  route, no address of the host's own. Read what you need from your release and
  the environment file.
- **No secrets.** None is delivered, since they are rendered only when the
  installation starts. A step that needs one belongs in your services.
- **Inside its timeout.** The `timeout` bounds the run, the stop and the
  `undo` each, and a step that ignores `SIGTERM` is killed. A `before-network` step holds the
  whole host's network while it runs; a wait longer than `2m` belongs in a
  service.
- **Its effect stays until the next boot, unless it declares an `undo`.**
  Taking the step away, by a profile change, an update that drops it, a
  rollback or `installation remove`, removes its unit; without an `undo`, a
  rule it added is there until the host reboots.
- **Exit 2 for nothing to do**, as a hook does. There is no result descriptor.

The steps a release adds run at the next boot, not during the update that
installs them, and the update's summary says so. Make your services cover the
running host meanwhile.

### Undoing a step

An `undo` is a second command from your bundle that puts back what the step
did. systemd runs it whenever the step's unit stops, which is more often than
"when the step is taken away":

- **After a run that failed or timed out,** at once, so a step that changed
  half the host is undone before the next stage. `$SERVICE_RESULT` tells it
  why: `exit-code`, `timeout` or `signal` after a failure, `success` after a
  stop.
- **When the manager stops the unit:** to take the step away, and on
  `morzer stop`, which keeps the product down.
- **Before the step runs again** on `systemctl restart`.
- **At every shutdown, for a `before-services` step,** after the boot job
  and before the engine and the network stop. It must be safe there. A
  `before-network` step's `undo` does not run at shutdown, so a kill switch
  stays until the kernel halts.

It reads the step's environment file as it is when it runs, so after a
parameter change it sees the new values. An `undo` that fails when the manager
stops the unit is reported, naming the unit's journal, and what the step did
stays until the next boot. Make it idempotent as the step is: it runs after a
run that did nothing, too.

### Holding the services

`on_failure: hold-services` is for a `before-services` step without which your
services must not start, such as one preparing a device they bind. While it has
failed at this boot, the boot job does not bring the services up, and neither
does an operator's `apply`. Its unit is the operator's way out: `systemctl
restart` runs it again, `systemctl reset-failed` goes on without it, and
`systemctl restart <installation>.service` then brings the services up. Say in
your own docs which of the two is safe for your product.

The engine starts a service it restarts on its own, as it does one with
`restart: unless-stopped`, when the engine starts, which is before the step
runs. The boot job stops such a service when it finds the step failed, so it
runs for that moment. A service that must never run without the step needs no
restart policy at all.

### What a kill switch does not stop

A firewall rule in an nftables `output` chain does not stop DHCP or ARP: both
leave through packet sockets, which bypass the inet hooks. A step that must stop
them needs a `netdev` egress hook. What your rules are is yours; the manager
runs the command at the right moment and knows nothing about what it does.

systemd-networkd deletes routing policy rules it did not configure when it
starts, since `ManageForeignRoutingPolicyRules=` defaults to `yes`
(`networkd.conf(5)`), so `ip rule`s a `before-network` step adds are gone once
the network is up. A drop-in keeps them:

```ini
# /etc/systemd/networkd.conf.d/50-keep-foreign-rules.conf
[Network]
ManageForeignRoutingPolicyRules=no
```

NetworkManager leaves them alone, and an nftables table is not touched by
either. Writing the drop-in changes the host for every rule on it, so your
docs or your step's `undo` say what happens to it when the step goes.

### The gap before-network cannot close

`before-network` runs before the host's own network stack configures an
interface: systemd-networkd and NetworkManager wait for it. It cannot run
before the initrd, and an interface the initrd brings up is already up when the
step starts. Ubuntu 26.04's cloud images do this by default; Ubuntu ships an
opt-out that is not linked by default:

```sh
sudo ln -s /usr/lib/dracut/dracut.conf.d/no-network/10-no-network.conf /etc/dracut.conf.d/
sudo dracut -f --no-hostonly
```

`--no-hostonly` keeps the initrd generic, as Ubuntu ships it. A plain `dracut
-f` rebuilds it for this host alone, without the modules for LVM, encrypted
disks, software RAID, multipath or iSCSI.

dracut then prints three `dracut[E]` lines, for `dyn-netconf`, `network` and
`iscsi`, each depending on a network module the drop-in leaves out. They are
expected: dracut exits 0, and the initrd drops only the network modules and
iSCSI, which needs them. LVM, encrypted disks and software RAID stay.

Fedora brings the network up in the initrd only when asked, with `rd.neednet`.
A host booted from the network needs it, and there a `before-network` step
cannot be first.

## Timeouts and signals

Timeouts come from your manifest, and default to `10m`, a backup's and a
restore's too: declare a longer one for a dump that needs it. On expiry the
manager sends `SIGTERM` to the **process group**, then `SIGKILL`.

The group, not the process, and that matters to you: a shell script has almost
certainly started children, and signalling only the shell would leave them
running against a database the manager is about to report as untouched.

## Testing your hooks

They are executables with a documented environment, so they test like
executables:

```sh
DEMO_DATA_DIR=$(mktemp -d) \
DEMO_RESULT_FD=1 \
    ./hooks/migrate
```

Setting `DEMO_RESULT_FD=1` puts the structured result on stdout where you can
read it. In production it is 3, precisely so it is not mixed into the log.
