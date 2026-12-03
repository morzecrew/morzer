---
title: The console
icon: lucide/monitor
summary: morzer tui — every installation on the machine, and the selected one's status, releases, backups and history, on one screen
---

# Watching a machine from one screen

`morzer tui` opens a console that lists the installations on this machine and
shows the one selected: its status, the releases it holds, its local backups and
its history. It is the same reports `status`, `release list`, `backup list` and
`history` print, drawn side by side and read again on their own.

```sh
morzer tui
morzer --product wiki tui   # start on wiki
```

It needs an interactive terminal. Under `--json`, `--plain`, `CI` or
`TERM=dumb` it is refused, and the four commands above are the text it would
have shown. `NO_COLOR` turns colour off and nothing else.

## What it does not do

It observes. No key updates, rolls back, backs up or restarts anything: those
are commands, they take the deployment lock and they are journaled, and the
console takes no lock and writes nothing. Leave it open while an update runs in
another terminal; it shows the lock holder and the operation as they happen.

No secret is shown, in any panel.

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

Every panel says when it was read. The status is read every two seconds; the
list and the other panels every ten, and only the one on screen. A read that
fails leaves the previous one on screen, marked `stale` with the error, so a
daemon that stops answering never looks like a deployment that is fine. A panel
that has never been read says `reading…`, never an empty table.

## Keys

| Key | Does |
| --- | --- |
| `↑` `↓`, `j` `k` | Move in the list, or scroll the panel |
| `Tab` | Move focus between the list and the panel; the focused one's heading is marked `▸` |
| `Enter` | Show the installation under the cursor |
| `1`–`4` | Overview, releases, backups, history |
| `r` | Read what is on screen again |
| `?` | Help |
| `Esc` | Close the help, or go back on a narrow terminal |
| `q`, `Ctrl+C` | Quit |

From 100 columns the list and the panel sit side by side; below that the console
shows one at a time, and `Enter` and `Esc` move between them. It needs at least
60 by 16.
