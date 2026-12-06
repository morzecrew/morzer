---
title: Taking a product down for a while
icon: lucide/pause-circle
summary: Stopping a product for maintenance, a move or an incident, and keeping it down until you start it
---

# Taking a product down for a while

```sh
morzer stop --reason "moving the data disk"
morzer start
```

`morzer stop` stops every service and records the stop in the installation's
state. The product stays down across a reboot and an unattended update until
`morzer start` brings it back. Containers, networks and volumes are kept, and
nothing about either command can remove a volume.

Stopping it with `docker compose stop` instead does not stay down: the boot-time
unit runs `morzer apply --startup`, which starts every service, and an
unattended update with `auto_apply` installs a release and starts it.

## Stop it

```sh
morzer stop --reason "moving the data disk"
```

`--reason` is optional and one line. It is shown by `status`, `doctor` and `ls`
until the product is started again, so the next person on the machine knows why
it is down. Known secret values are scrubbed out of it before it is written
down.

`stop` writes the record before it stops anything. A `stop` killed half-way
leaves the product marked stopped and still running; `morzer stop --resume`
finishes it, and the next boot leaves the product alone either way.

Once the services are down, `stop` rewrites the product's systemd units, or
launchd jobs on a Mac, to what this manager writes, as `apply` does. Nothing
else can while the product is stopped, so units an older manager wrote would
otherwise stay for the whole stop. It starts none of the product's services, and
a timer it creates runs as the table below says, which never starts them. A manager
installed during the stop leaves them as they are until the next `stop` or
`start`; `doctor`'s `system.units` names any that differ.

## While it is stopped

| What | While stopped |
| --- | --- |
| A reboot | Leaves the product down. The unit exits 0 and logs `stopped by the operator since <time>: <reason>`. |
| The release's [boot steps](../reference/manifest.md#boot) | Skipped at boot: `stop` writes `/var/lib/<product>/boot/stopped`, which each step's unit checks, and stops the steps running now, which runs each one's [`undo`](../reference/manifest.md#undoing-a-step). Their units stay, and a step you disabled stays disabled. `start` removes the marker, and the steps run again from the next boot. A step whose `undo` failed on the stop is reported, and if it [holds the services](../reference/manifest.md#holding-the-services), `start` refuses until it is restarted or reset. |
| The update timer | Fetches, verifies and stages a new release, and never installs it, whatever `update.auto_apply` says. |
| `apply`, `update`, `rollback`, `restart`, `task run` | Refused with [exit 2](../reference/exit-codes.md) and a hint to run `morzer start`: each would start the product. |
| `restore` | Runs, and leaves the product stopped. `morzer start` applies the release over the restored data. |
| The scheduled backup | Skipped, with a line in the unit's journal, whether or not its unit passes `--unattended`: a unit written before 0.11.0 does not, and is told by the unit it runs in. `morzer backup` still runs when you run it, and a backup hook that needs a running service will fail then. |
| `config set`, `secret set`, `secret generate`, `secret rotate`, `secret edit` | Store the change and restart nothing. It takes effect at `morzer start`. |
| `exec` | Refused, as for any service that is not running. |
| `status` | Shows the stop above the services, and `--json` has a `stopped` object. |
| `doctor` | `runtime.services` reports the stop as information, however long ago it was, and the health endpoints are not probed. A Docker daemon that cannot be reached still fails, because `start` needs it. `backup.freshness`, and `status`, stop calling the newest backup old once one holding the product's data was taken since the services went down. Until then they warn as usual, and a `morzer backup` settles it. It cannot for a release that keeps no data, and after a `start` that failed it settles it only once `morzer stop` has run again, because a failed `start` keeps the stop and can leave services running. |
| `ls` | Adds a `stopped` column with the time it stopped, and `stopped` in `--json`. |

`installation import` does not carry a stop to the machine it rebuilds: the stop
belongs to the machine that was stopped.

## Start it again

```sh
morzer start
```

`start` runs `apply` for the current release and clears the stop only once that
has converged and the health checks pass. A `start` that fails keeps the stop,
so a reboot or the update timer cannot bring up a half-converged machine; fix
the cause and run `start` again.

A release the update timer staged during the stop is not installed by `start`.
The next tick of the timer, or `morzer update`, installs it as it would have.
On a product that is not stopped, `start` is `apply` and says nothing was
stopped.
