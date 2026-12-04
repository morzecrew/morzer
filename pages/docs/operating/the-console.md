---
title: The console
icon: lucide/monitor
summary: morzer tui — every installation on the machine, and the selected one's status, releases, backups, history, services, logs, doctor, configuration and sync, on one screen
---

# Watching a machine from one screen

`morzer tui` opens a console that lists the installations on this machine and
shows the one selected: its status, the releases it holds, its local backups,
its history, its services, its configuration and its sync, and, when you ask,
its logs and `doctor`. It is the same reports the commands print, drawn side by
side and read again on their own.

```sh
morzer tui
morzer --product wiki tui   # start on wiki
```

It needs an interactive terminal. Under `--json`, `--plain`, `CI` or
`TERM=dumb` it is refused, and the commands in the table below are the text it
would have shown. `NO_COLOR` turns colour off and nothing else.

## What it does not do

It observes. No key updates, rolls back, backs up or restarts anything: those
are commands, they take the deployment lock and they are journaled, and the
console takes no lock and writes nothing. Leave it open while an update runs in
another terminal; it shows the lock holder and the operation as they happen.

No secret is shown, in any panel. The logs are scrubbed of the installation's
secret values as `morzer logs` scrubs them, and when those values cannot be
read the panel shows no log at all and says so; `morzer logs` shows it with a
warning.

Nothing it reads reaches off the machine through the release source, a backup
target or the manager feed. Its `doctor` therefore leaves out the checks that
would, and names them at the top of the report: whether a newer release or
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

Every panel says when it was read. The status is read every two seconds; the
list and the other panels every ten, and only the one on screen. The logs and
`doctor` are read only when you press `r` with their panel on screen: opening
the panel, the clock and choosing another installation never run them, and the
panel keeps the time of the run you asked for. `doctor` is given seven minutes,
since a release's own checks may take five, and the other reads ten seconds. A read that
fails leaves the previous one on screen, marked `stale` with the error, so a
daemon that stops answering never looks like a deployment that is fine. A panel
that has never been read says `reading…`, never an empty table.

## Keys

| Key | Does |
| --- | --- |
| `↑` `↓`, `j` `k` | Move in the list, or scroll the panel |
| `Tab` | Move focus between the list and the panel; the focused one's heading is marked `▸` |
| `Enter` | Show the installation under the cursor |
| `1`–`9` | Overview, releases, backups, history, services, logs, doctor, configuration, sync |
| `r` | Read what is on screen again; on the logs and doctor panels, the one key that reads them |
| `?` | Help |
| `Esc` | Close the help, or go back on a narrow terminal |
| `q`, `Ctrl+C` | Quit |

From 100 columns the list and the panel sit side by side; below that the console
shows one at a time, and `Enter` and `Esc` move between them. It needs at least
60 by 16.
