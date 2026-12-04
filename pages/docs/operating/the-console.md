---
title: The console
icon: lucide/monitor
summary: morzer tui — every installation on the machine, and the selected one's status, releases, backups, history, services, logs, doctor, configuration, sync and fleet rows, on one screen; and an update, rollback, backup or restart run as typed
---

# Watching a machine from one screen

`morzer tui` opens a console that lists the installations on this machine and
shows the one selected: its status, the releases it holds, its local backups,
its history, its services, its configuration and its sync, and, when you ask,
its logs, `doctor` and the fleet's rows on its targets. It is the same reports the commands print, drawn side by
side and read again on their own. From it you can also run a backup, a restart,
an update or a rollback, which it hands to the command itself.

```sh
morzer tui
morzer --product wiki tui   # start on wiki
morzer tui --expect ./roster.yaml   # verify the fleet panel's rows
```

It needs an interactive terminal. Under `--json`, `--plain`, `CI` or
`TERM=dumb` it is refused, and the commands in the table below are the text it
would have shown. `NO_COLOR` turns colour off and nothing else.

## What it does not do

It changes nothing itself: its reads take no lock and write nothing. The one
way it changes an installation is by running a command for you, with `a`
([below](#running-a-command-from-it)), and the command takes the deployment
lock and is journaled as it is when typed. Leave the console open while an
update runs in another terminal; it shows the lock holder and the operation as
they happen.

No secret is shown, in any panel. The logs are scrubbed of the installation's
secret values as `morzer logs` scrubs them, and when those values cannot be
read the panel shows no log at all and says so; `morzer logs` shows it with a
warning.

Nothing it reads reaches off the machine through the release source or the
manager feed, and only the fleet panel, when you press `r` on it, reads a backup
target or the git sync repository. Its `doctor` therefore leaves out the checks that would reach off it, and names them at the top of the report: whether a newer release or
manager is published, whether the backup targets answer and hold recent copies
and their attestations, and whether the git sync repository answers. On a Mac
it leaves out the file-sharing probe too, which writes a file in the data
directory. `morzer doctor` runs all of them.

## Reading the screen

The list on the left is every installation the machine holds, read from their
state files alone, so it answers while Docker is down. An installation whose
state will not load is marked `✗ unreadable`; a directory that could not be
opened is marked `? skipped`. Opened with `--config`, the list holds that
installation alone.

The panel on the right is the selected installation:

| Key | Panel | The same as |
| --- | --- | --- |
| `1` | Overview | `morzer status` |
| `2` | Releases | `morzer release list` |
| `3` | Backups | `morzer backup list` |
| `4` | History | `morzer history` |
| `5` | Services | `morzer ps` |
| `6` | Logs | `morzer logs --tail 100`, when you press `r` |
| `7` | Doctor | `morzer doctor`, less what reaches off the machine, when you press `r` |
| `8` | Config | `morzer config diff`, `config list` and `config settings` |
| `9` | Sync | `morzer sync status` |
| `0` | Fleet | `morzer fleet ls`, with `tui`'s `--expect`, when you press `r` |

Every panel says when it was read. The status is read every two seconds; the
list and the other panels every ten, and only the one on screen. The logs,
`doctor` and the fleet are read only when you press `r` with their panel on
screen: opening the panel, the clock and choosing another installation never
run them, and the panel keeps the time of the run you asked for. `doctor` is
given seven minutes, since a release's own checks may take five, the fleet two,
and the other reads ten seconds. A read that
fails leaves the previous one on screen, marked `stale` with the error, so a
daemon that stops answering never looks like a deployment that is fine. A panel
that has never been read says `reading…`, never an empty table.

## The fleet panel

The fleet panel is [`morzer fleet ls`](../reference/fleet.md#reading) with no
target: the rows on the selected installation's own backup targets, each read
with the credentials stored for it, or, when it has a git
[`sync.target`](../reference/desired-state.md#in-a-git-repository), which takes
the rows in place of the backup targets, the rows in that repository. A row is
`verified` only against the key a [roster](../reference/fleet.md#the-roster)
binds to its installation, so give the console one with `--expect`, as you
would give it to `fleet ls`:

```sh
morzer tui --expect ./roster.yaml
```

Without a roster the panel says on every read that it can authenticate no row
and cannot show an installation that never published. With one, a row that is
unsigned, signed by another key, unreadable or older than a day says so, and an
installation the roster names that published nothing is a row saying it is
absent. A row shows what its machine last published, never whether the machine
answers now: an old row is marked stale, not offline.

## Running a command from it

`a` lists what the console can run for the installation shown: a backup, a
restart of one of its services, an update to a newer release it already holds,
and a rollback to an older one it kept. Restore, removal, secrets, self-update
and sync are not on the list; type those.

Choosing one runs the command's own `--dry-run` and shows its plan. If the dry
run refuses, there is nothing to run. Otherwise `y` hands the terminal to the
command as you would type it: the same `morzer`, with the console's `--root`
and `--config` or `--product`, and no `--yes`, `--force`, `--skip-backup` or
`--wait`. It takes the lock, journals, prompts and refuses as it does typed, and
`Ctrl+C` reaches it, not the console. When it ends, its output stays on the
normal screen until you press `Enter`; the console then comes back, says how the
command ended, and reads its panels again. The console's own exit is about the
console, never the command's.

Just before the hand-over the console reads the installation again. If it is
not the one reviewed (another installation under the name, another current or
staged release, the lock taken or released, or stopped or started) nothing
runs, the console says what changed, and `a` reviews it again. `a` does the
same after a review that could not be made: the installation could not be read
again, the action is no longer offered, or the dry run did not start or finish.
Anywhere else in an open action it does nothing, so a stray key never throws a
review away.

## Keys

| Key | Does |
| --- | --- |
| `↑` `↓`, `j` `k` | Move in the list, or scroll the panel |
| `Tab` | Move focus between the list and the panel; the focused one's heading is marked `▸` |
| `Enter` | Show the installation under the cursor |
| `1`–`9`, `0` | Overview, releases, backups, history, services, logs, doctor, configuration, sync, fleet |
| `r` | Read what is on screen again; on the logs, doctor and fleet panels, the one key that reads them |
| `a` | Choose a command to run for the installation shown, review its dry run, and run it with `y` |
| `?` | Help |
| `Esc` | Close the help, or go back on a narrow terminal |
| `q`, `Ctrl+C` | Quit |

From 100 columns the list and the panel sit side by side; below that the console
shows one at a time, and `Enter` and `Esc` move between them. It needs at least
60 by 16.
