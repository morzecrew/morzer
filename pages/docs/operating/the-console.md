---
title: The console
icon: lucide/monitor
summary: morzer, or morzer tui — every installation on the machine, its services, releases, backups, operations and fleet rows, on one screen; and an update, rollback, backup or restart run as typed
---

# Watching a machine from one screen

`morzer` on its own, typed at a terminal, opens a console that lists the
installations on this machine and shows the one selected: its status, its
services, the releases it holds, its local backups, its history, its
configuration and its sync, and, when you ask, its logs, `doctor` and the
fleet's rows on its targets. It is the same reports the commands print, drawn
side by side and read again on their own. From it you can also run a backup, a
restart, an update or a rollback, which it hands to the command itself.

```sh
morzer
morzer --product wiki       # start on wiki
morzer tui --expect ./roster.yaml   # verify the fleet view's rows
```

`morzer tui` opens the same console. The two differ only where the console
cannot be drawn: under `--json`, `--plain`, `CI` or `TERM=dumb`, or with input
or output that is not a terminal, `morzer` prints its help as it always has,
and `morzer tui` is refused, with the commands in the tables below as the text
it would have shown. `morzer --help` is help everywhere. `NO_COLOR` turns
colour off and nothing else.

On a machine with no installation yet, the console opens on
[setting one up](#setting-up-an-installation).

## What it does not do

It changes nothing itself: its reads take no lock and write nothing. The one
way it changes an installation is by running a command for you, from
`Ctrl+P` ([below](#running-a-command-from-it)), and the command takes the deployment
lock and is journaled as it is when typed. Leave the console open while an
update runs in another terminal; it shows the lock holder and the operation as
they happen.

No secret is shown, anywhere in it. The logs are scrubbed of the installation's
secret values as `morzer logs` scrubs them, and when those values cannot be
read the console shows no log at all and says so; `morzer logs` shows it with a
warning.

Nothing it reads reaches off the machine through the release source or the
manager feed, and only the fleet view, when you press `r` on it, reads a backup
target or the git sync repository. Its `doctor` therefore leaves out the checks that would reach off it, and names them at the top of the report: whether a newer release or
manager is published, whether the backup targets answer and hold recent copies
and their attestations, and whether the git sync repository answers. On a Mac
it leaves out the file-sharing probe too, which writes a file in the data
directory. `morzer doctor` runs all of them.

## Reading the screen

The header names the views, with a count on those that have one, and the
machine: its host name, its system and this `morzer`'s version. The digits
`1` to `6` choose a view:

| Key | View | Lists | The same as |
| --- | --- | --- | --- |
| `1` | Installations | every installation on the machine, and the selected one's preview | `morzer ls` |
| `2` | Services | the selected installation's services | `morzer ps` |
| `3` | Releases | every release each installation holds: current, staged or kept | `morzer release list` |
| `4` | Backups | the selected installation's local backups | `morzer backup list` |
| `5` | Operations | the journal of every installation, newest first | `morzer history` |
| `6` | Fleet | the rows on the selected installation's targets, when you press `r` | `morzer fleet ls`, with `tui`'s `--expect` |

The installations list is read from the installations' state files alone, so
it answers while Docker is down. Each row has a symbol, and its last column
says in a few words what needs you, if anything: a held operation, a failed
service or operation, a problem, a running operation or an update ready. An
installation whose state will not load says `unreadable` there, and a
directory that could not be opened says `skipped`. The health of the
services is read for the selected installation only, so other rows show `—`
in its place. `s` sorts the list by what needs you first, by name or by the
newest operation. Opened with `--config`, the list holds that installation
alone. Below it, the operations pane is the machine's journal, with what is
running now and its steps at the top. Whatever view is shown, a line above the
keys names each operation running on the machine, the step it is on and how
long it has run, or the lock on the selected installation when one is held
with nothing running. It says a step, never a percentage: no step records how
far along it is.

On the right, the preview is the selected installation, in tabs that `[` and
`]` move between:

| Tab | The same as |
| --- | --- |
| Overview | `morzer status` |
| Services | `morzer ps` |
| Releases | `morzer release list` |
| Backups | `morzer backup list` |
| History | `morzer history` |
| Config | `morzer config diff`, `config list` and `config settings` |
| Doctor | `morzer doctor`, less what reaches off the machine, when you press `d` |
| Sync | `morzer sync status` |

`l` opens the selected installation's logs, `morzer logs --tail 100`, or, in
the services view, those of the service under the cursor, `morzer logs <service>
--tail 100`: the last hundred lines of that service, each replica's under its
own prefix; a service with one replica shows its lines without one. Both are
read when you press it. With a service's log open, moving to another service
in the list shows that service's log instead. A one-off run's output is not in
its service's log, so its row offers none.

The status is read every two seconds; the lists and the other tabs every ten,
and only those on screen. While those reads keep up, the status bar shows `●`
and no pane says a time. A read older than twice its interval says
`as of 14:55:02`, in its pane's footer and, for the status and the list of
installations, in the status bar. The logs, `doctor` and the fleet are read
only when you ask: `l`, `d`, or `r` with the fleet on screen. Opening them,
the clock and choosing another installation never run them, and each says
`read at` the time of the run you asked for. `doctor` is
given seven minutes, since a release's own checks may take five, the fleet
two, and the other reads ten seconds. A read that fails leaves the previous
one on screen, with the error and when it was read, so a daemon that stops
answering never looks like a deployment that is fine. A list that has never
been read says `reading…`, never that it is empty.

## The fleet view

The fleet view is [`morzer fleet ls`](../reference/fleet.md#reading) with no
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

Without a roster the view says on every read that it can authenticate no row
and cannot show an installation that never published. With one, a row that is
unsigned, signed by another key, unreadable or older than a day says so, and an
installation the roster names that published nothing is a row saying it is
absent. A row shows what its machine last published, never whether the machine
answers now: an old row is marked stale, not offline.

## Running a command from it

`Ctrl+P` opens the palette: the views, the reads the console runs when you ask
(`doctor`, the logs, the fleet), the commands for the installation shown, and
the console's [theme](#its-theme).
Type to narrow it; `↑` `↓` move and `Enter` does the row. Each command row
shows the command as it runs, starting with the console's own `--root` and
`--config` or `--product`, what it costs where the journal says (a restart's
downtime from its last run, a restore's data age from the newest backup), and
its key if it has one. The row under the cursor is spelled out below the list:
the whole command, and what it does. `Tab` copies the command, through the
terminal's clipboard where it allows that.

The console runs a backup, a restart of one service, an update to a newer
release the installation already holds, and a rollback to an older one it kept.
`a` opens the palette on those. `R` reviews the restart of the service under the
cursor in the services view; the preview and the help show it with that
service's downtime in its last restart (`restart web · ~8 s down`). Nothing
that stops more than one service has a key. The palette also lists restoring
the newest backup, restarting every service, `stop` and `start`, but only as
their command, to copy and type: the console does not run them, and the restore
it offers needs `--force --confirm` and the installation id added by you.
Removal, secrets, self-update and sync are not in it; type those. Two
exceptions are copied, not run. For each secret the release requires and the
installation has no value for, there is `secret set -- <name>`, which asks for
the value in its own process; the installation's overview lists those secrets
as not set yet until they are. An installation with no current release, as
`installation import` leaves one, offers `update <bundle>` to install one and
`restore` for its data.

Choosing one runs the command's own `--dry-run` and shows over the console what
it prints, as you would see it typed, with how long each step took in the last
run of the same command beside the line that numbers it. Where every step can
be placed, a bar below it shows when the services are serving, down and being
checked. Then the console says what it can read for itself: the backup the plan
takes first, the release an update can roll back to, and who holds the lock.
The dry run runs as you, without `sudo`. If it refuses, its reason is shown and
there is nothing to run. Otherwise `y`, and only `y`, hands the terminal
to the command as you would type it: the same `morzer`, with the console's
`--root` and `--config` or `--product`, and no `--yes`, `--force`,
`--skip-backup` or `--wait`. Where the installation is in the system tree,
the console is not root and cannot write its state, the command starts with
`sudo`, shown in the review, and `sudo` asks for your password on the normal
screen. `c` copies the command instead. The command takes the lock, journals,
prompts and refuses as it does typed, and `Ctrl+C` reaches it, not the console.
When it ends, its output stays on the normal screen until you press `Enter`;
the console then comes back, says how the command ended, and reads what it
shows again. The console's own exit is about the console, never the command's.

Just before the hand-over the console reads the installation again. If it is
not the one reviewed (another installation under the name, another current or
staged release, the lock taken or released, or stopped or started) nothing
runs, the console says what changed, and `a` opens the palette to review it
again. `a` does the same after a review that could not be made: the
installation could not be read again, the command is no longer offered, or the
dry run did not start or finish. Anywhere else in a review it does nothing, so
a stray key never throws a review away.

`:` jumps to a view by name or by alias (`:inst`, `:svc`, `:rel`, `:bak`,
`:ops`, `:fleet`), to the Doctor and Config tabs with `:doc` and `:cfg`, or to
an installation by its name. `Tab` completes the name. A name typed whole wins;
otherwise what you typed must begin only one of them. An installation with the
name of a view or an alias is reached as `:installation <name>`.

## Setting up an installation

On a machine with no installation, the console opens on its setup screen;
elsewhere the palette's "set up another installation" opens it. Four tabs,
chosen with `←` `→` or `1` to `4`, are the four ways to start:

| Tab | Runs |
| --- | --- |
| New | `init`, with the release, product, profile, runtime, domains and recovery key you give |
| Rebuild from an export | `installation import --identity=<file> -- <export>` |
| Rebuild from a backup | `installation import --from-backup --identity=<file>`, with a backup id, `--target` and `--credentials-file` if you give them |
| Join a fleet | `init`, with the fleet repository and the authority's recipient. The authority's signing keys are not set here: type `morzer config set sync.authority=<its public keys>` once the installation exists, as [Managing from elsewhere](managing-from-elsewhere.md) shows |

`Enter` starts the tab's questions, one at a time, with the steps named above
them. Beside them the command grows as you answer: the same line `morzer
init` prints after its own questions, with the console's `--root` in front.
For a bundle on this machine the profile and runtime are chosen from what it
declares, each runtime marked found or not here. Under the command, `init`'s
checks of the tools the runtime needs run again as the answers change, by
their ids, and only read. Your answers stay while the console runs, if you
leave the screen and come back, and are never written.

Nothing secret is asked. The recovery key is a public key you already have,
or none: to make one, run `morzer secret recipients generate-recovery-key
<path>` in another terminal, ideally on another machine. The rebuild tabs ask
for the path of the recovery identity file and never read it. Whether to
trust the signing key a release ships is `init`'s own question, asked when it
runs.

At the last answer the command's own `--dry-run` is reviewed, as a command
from the palette is, and `y` hands it the terminal. It runs with `sudo` where
the console is not root and cannot write the directory the installation would
be made in: for an import, that of the product its dry run names, so the
review's line can start with `sudo` where the form's did not. It does not run
if an installation appeared or went since the review, or if whether it needs
`sudo` changed. When it ends and you press `Enter`, the console opens on the
installation it made. After an import, its palette offers the update and the
restore that come next, to copy.

A console opened with `--config` shows that installation alone and offers no
setup.

## Keys

| Key | Does |
| --- | --- |
| `↑` `↓`, `j` `k` | Move one line in the focused pane |
| `PgDn` `PgUp`, `Ctrl+D` `Ctrl+U` | Move a page, or half of one |
| `g` `G` | Go to the top or the bottom |
| `Tab`, `Shift+Tab` | Move focus to the next or previous pane; the focused one's border is drawn brighter and its title marked `▸` |
| `Enter` | Open what is under the cursor: an installation's services, a service's logs, an operation in the operations view |
| `Esc` | Go back along the breadcrumb on the second row |
| `J` `K` | Scroll the preview while the list keeps the focus |
| `[` `]`, `←` `→` | The preview's tabs |
| `/` | Filter the focused list, or search the preview; `n` `N` go to the next and previous match |
| `:` | Go to a view or an installation by name |
| `Ctrl+P` | The palette: every view, read and command, each with what it runs, and the [theme](#its-theme) |
| `s` | Sort by what needs you, by name or by age |
| `1`–`6` | The six views |
| `r` | Read everything on screen again now; on the logs, doctor and fleet, the key that reads them |
| `l` | Logs |
| `d` | Run `doctor` |
| `a` | The palette, on the commands for the installation shown |
| `R` | Review a restart of the service under the cursor, in the services view |
| `?` | Every key, with `/` to find one by what it does, and what each symbol means |
| `q`, `Ctrl+C` | Quit |

A click picks a pane and a row, or a view or a tab by its name; the wheel
scrolls what is under it. The mouse is the console's while it runs, so select
text with `Shift` held, as in other full-screen programs.

From 110 columns the list and the preview sit side by side; below that the
console shows one pane at a time, `Enter` opens the preview and `Esc` comes
back. It needs at least 60 by 16.

## Its theme

The console draws on the terminal's own background, in a dark or light palette
to suit it. To have it paint a background of its own, type `theme` in the
palette (`Ctrl+P`) and pick one:

| Theme | What it draws on |
| --- | --- |
| `system` | The terminal's own background. The default |
| `dark` | A dark background of its own, whatever the terminal's |
| `light` | A light background of its own, whatever the terminal's |

The console changes at once, with the palette left open to try another, and
keeps the theme for every later run in a file
beside the installations it lists: `/etc/morzer-console.yaml` as root,
`$XDG_DATA_HOME/morzer/etc/morzer-console.yaml` as
[your own user](running-as-your-own-user.md), or the same file under `--root`.
It holds one line, `theme: dark`. Where the console cannot write it, the theme
holds until you quit, and the palette says why.

`dark` and `light` need 256 colours. On a 16-colour terminal, or with colour
off, the console draws as `system` does, and says so under the header.

When the environment does not say the terminal takes 24-bit colour, the
console asks the terminal itself. `sudo` drops `COLORTERM`, which is what says
it. A terminal that answers is drawn in the palette's own colours; one that
does not, in the nearest of 256.
