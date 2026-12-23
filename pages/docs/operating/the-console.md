---
title: The console
icon: lucide/monitor
summary: morzer, or morzer tui — every installation on the machine, its services, releases, backups, operations and fleet rows, on one screen; and an update, rollback, backup or restart run as typed
---

# Watching a machine from one screen

`morzer` on its own, typed at a terminal, opens a console that lists the
installations on this machine and shows the one you choose: its status, its
services, the releases it holds, its local backups, its activity, its
configuration and its sync, and, when you ask, its logs, `doctor` and the
fleet's rows on its targets. It is the same reports the commands print, read
again on their own. From it you can also run a backup, a
restart, an update or a rollback, which the command itself runs, in the
console.

```sh
morzer
morzer --product wiki       # start on wiki
morzer tui --expect ./roster.yaml   # verify the Fleet place's rows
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
manager feed, and only Fleet, when you press `f` on it, reads a backup target
or the git sync repository. Its `doctor` therefore leaves out the checks that would reach off it, and names them at the top of the report: whether a newer release or
manager is published, whether the backup targets answer and hold recent copies
and their attestations, and whether the git sync repository answers. On a Mac
it leaves out the file-sharing probe too, which writes a file in the data
directory. `morzer doctor` runs all of them.

## Reading the screen

The console is three columns:

- **Places**, on the left: the installation's Overview, Services, Releases,
  Backups, Activity and Fleet; every other installation; setting up another; and
  `morzer` itself. A place shows how many it holds, and a mark where something in
  it needs a look.
- **A list**, in the middle: what the place holds.
- **The detail**, on the right: the row the list is on, and the buttons that act
  on it.

`←` `→` move between the columns and `↑` `↓` within one. One thing on the screen
is lit, and `Enter` acts on it: on a place it goes to the list, on a row to the
row's buttons, and on a button it presses it. `Esc` goes back a step at a time:
from the buttons to the list, to the places, then to all the installations. The
last row lists the keys that work now.

A button shows its key, which presses it from any column. The lit one says
`enter` in its key's place. A button with nothing to act on is not drawn. Where a
list is empty, its button is lit.

With several installations, `All installations` is the first place and has places
of its own. Moving onto an installation opens it, its places under its name. A
machine with one installation opens on it, and one with several on all of them,
unless you named one with `--product`.

| Key | Place | One installation | All installations | The same as |
| --- | --- | --- | --- | --- |
| `1` | Overview | what needs a look, then its release, services, health checks, backup, configuration, doctor, channel and the installation itself | every installation, and the last operations of all of them | `morzer status`, `morzer ls` |
| `2` | Services | its services | every installation's services | `morzer ps` |
| `3` | Releases | the releases it holds, and what a check found | what each installation runs, has ready and kept, and what a check found | `morzer release list`, `morzer update --check` |
| `4` | Backups | its local backups | each installation's newest backup | `morzer backup list` |
| `5` | Activity | its journal, newest first | the journal of every installation | `morzer history` |
| `6` | Fleet | the rows on its targets, when you press `f` | | `morzer fleet ls`, with `tui`'s `--expect` |

### One installation's Overview

It opens on the first thing that needs a look, or on the release when nothing
does. Above the release stand a held operation, with what clears it, a stop, what
`status` reports as a problem, and the secrets not set yet. The other rows each
show in the detail what a command prints:

| Row | The same as |
| --- | --- |
| Release, a service, a health check, Backup, Installation | `morzer status` |
| Config | `morzer config diff`, `config list` and `config settings`, read while the row is chosen |
| Doctor | `morzer doctor`, less what reaches off the machine, when you press `d` |
| Channel | `morzer sync status` |

While the status cannot be read, as when Docker is down, the rows that do not
need it stay, `Doctor` and `Channel` among them.

### All installations

The list has each installation's release, services, health checks and newest
backup, what needs you first; `s` sorts it by what needs you, by name or by the
newest operation. It is read from the installations' state files, so it answers
while Docker is down; the services, health and backups are each installation's
`morzer status`, read one installation after another, at most ten seconds each,
while the Overview, Services or Backups is shown.

The detail says what needs you in the installation, with the buttons that act on
it: a held operation, a service that failed (`Read <service>'s log`, `Restart
<service>`), a backup older than its `stale_backup_after` allows (`Back up now`),
and a release ready to install (`Update to <v>`). It says too why an installation
could not be read. `Open it` (`o`) opens it. Opened with `--config`, the console
has that installation alone.

`c` in Releases checks for updates: `morzer update --check` for the installation
chosen, or for each installation with a release in turn with all of them
chosen; one that cannot be checked does not stop the rest. What a check found
is kept while the console runs, never written anywhere: one installation's
list shows a newer release that is not on the machine first, as `newest
found`, and all of them have a `Newest found` column, `—` before a check and
`up to date` after one that found nothing newer. The list says at its right when
the last check ran.

Activity's filters `All`, `Running`, `Updates`, `Backups` and `Failed` choose
which operations it lists: `[` and `]` move between them, or click one. Whatever
place is shown, a line above the keys names each operation running on the
machine, the step it is on and how long it has run, or the lock on the
installation chosen when one is held with nothing running. It says a step, never
a percentage: no step records how far along it is.

### The buttons

| Row | Buttons |
| --- | --- |
| A release | `Update to <v> u` where a newer one is ready, `Roll back to <v> z`, `Check for updates c`, `Back up now b`; in Releases `u` updates or rolls back to the row's |
| A newer release not here yet | `Download <channel> u` |
| A service | `Restart <service> R`, `Read its log l`, `Copy its image y` |
| A backup | `Verify it v`, `Restore it e`, `Back up now b`, `Copy its id y` |
| An operation | `Copy its id y` |
| Fleet | `Read the rows f`, `Copy the row y` |

On an installation's Overview `u`, `z`, `c` and `b` work from any row, and `R`
restarts the service where there is only one.

`l` opens the logs of the installation chosen, `morzer logs --tail 100`, or, on a
service's row, that service's, `morzer logs <service> --tail 100`: the last
hundred lines of that service, each replica's under its own prefix; a service
with one replica shows its lines without one. Both are read when you press it.
With a service's log open, moving to another service in the list shows that
service's log instead. A one-off run's output is not in its service's log, so its
row offers none.

The status is read every two seconds; the lists every ten, and only those on
screen. A read older than twice its interval says `as of 14:55:02` at its list's
right. The logs, `doctor` and the fleet are read only when you ask: `l`, `d` and
`f`. Opening them, the clock and choosing another installation never run them, and
each says `read at` the time of the run you asked for. `doctor` is
given seven minutes, since a release's own checks may take five, the fleet
two, and the other reads ten seconds. A read that fails leaves the previous
one on screen, with the error and when it was read above the list, so a daemon
that stops answering never looks like a deployment that is fine. A list that has
never been read says `reading…`, never that it is empty.

### On a smaller terminal

| Width | What is drawn |
| --- | --- |
| 150 columns or more | the three columns |
| 110 to 149 | the places, and the list with the detail under it |
| under 110 | the list, and under it the detail's first line and its buttons; `←` opens the places over the list, and `Enter` the whole detail in its place |

It needs at least 60 by 16.

## The Fleet place

Fleet is [`morzer fleet ls`](../reference/fleet.md#reading) with no
target: the rows on the chosen installation's own backup targets, each read
with the credentials stored for it, or, when it has a git
[`sync.target`](../reference/desired-state.md#in-a-git-repository), which takes
the rows in place of the backup targets, the rows in that repository. A row is
`verified` only against the key a [roster](../reference/fleet.md#the-roster)
binds to its installation, so give the console one with `--expect`, as you
would give it to `fleet ls`:

```sh
morzer tui --expect ./roster.yaml
```

Without a roster it says on every read that it can authenticate no row
and cannot show an installation that never published. With one, a row that is
unsigned, signed by another key, unreadable or older than a day says so, and an
installation the roster names that published nothing is a row saying it is
absent. A row shows what its machine last published, never whether the machine
answers now: an old row is marked stale, not offline.

## Running a command from it

`Ctrl+P` opens the palette, in three groups: the installation chosen, with its
commands and the reads the console runs when you ask (`doctor`, the logs, the
fleet); "Go to", with all installations, each of the others and the places; and
"Everything", with setting up another installation and the console's
[theme](#its-theme). With all of them chosen, the installation's group is
"Every installation", which checks each of them for updates. A "morzer" group
checks for a newer morzer and, once one is found, updates morzer itself. Type to narrow it; `↑` `↓` move and `Enter` does the row. Each command row
shows the command as it runs, starting with the console's own `--root` and
`--config` or `--product`, what it costs where the journal says (a restart's
downtime from its last run, a restore's data age from the newest backup), and
its key if it has one: the key of the button that does it. A click on a row
does it too, the wheel moves along the rows, and a click outside the palette
closes it. The row under the cursor is spelled out below the list:
the whole command, and what it does. `Tab` copies the command, through the
terminal's clipboard where it allows that.

The console runs a backup, a restart of one service, an update to a newer
release the installation already holds, a rollback to an older one it kept, a
check for updates, a download of what the followed channel points at
(`update --stage`), and a verify or a restore of a backup it lists.
Their buttons review them: `u` an update, a rollback or a download, `b` a
backup, `z` a rollback to the release before, `e` a restore of the backup
under the cursor in Backups, and `R` the restart of the service under
the cursor in Services, which the palette shows with that service's
downtime in its last restart (`restart web · ~8 s down`). The download names
the channel, not a version: it fetches what the channel points at now, which
may be older than what a check found. A check (`c`) and a verify (`v`) change
nothing, so they run with no review. A restore first asks you to type the
installation's id, shown in the question; its review and its run carry what
you typed as `--confirm`, with `--force`, and `restore` compares it, not the
console. Nothing that stops more than one service has a key. The palette also
lists restarting every service, `stop` and `start`, but only as their
command, to copy and type: the console does not run them. Removal, secrets
and sync are not in it; type those. Two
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
there is nothing to run. Otherwise the review's first button runs the command:
`Enter` on it, a click, or `y`. `Tab` and the left and right arrows move between
the buttons: the lit one is the one `Enter` presses. `c` copies the command, and
`Esc` cancels. The command runs as you would type
it: the same `morzer`, with the console's `--root` and `--config` or
`--product`, and no `--yes`, `--skip-backup` or `--wait`; `--force` only on a
restore, beside the id you typed. It runs
as the console's child, with `--json --verbose` so the console can follow it,
and with nothing on its standard input, so it answers no prompt. Where the
installation is in the system tree, the console is not root and cannot write
its state, the command runs under `sudo`, shown in the review. When `sudo` has
no password for this terminal yet, the console gives it the terminal for
`sudo -v` alone, so `sudo` asks as it does typed; if that fails, nothing runs
and the console says what `sudo` said. It never runs under `sudo` a morzer
binary that anyone but root and you could replace, or one in a directory they
could write: it says who could, and runs nothing. The command takes the lock,
journals and refuses as it does typed.

While it runs, a panel over the console shows its steps: the one it is on, of
those the review planned, how long it has run and, where the journal holds the
same command's last run, about how long is left, and the last lines it
printed. `h` hides the panel and the console is yours again: a line under the
places says what runs and how far it is, and Activity lists it first. `o`, a
click on that line, or
`Enter` on that row opens it again. One command runs at a time; while one does, the buttons
that would start another are drawn faint. When it ends, the panel says how long
it took, or where it failed, with the command's error and its hint; done, a
check says what it found and a download what it staged, and then it shows
what now holds: the release, the services, the newest backup, and `z` to
roll back where a release was kept. `l` reads its log, as the command prints it
plain, and `y` copies the log, or the error. `Tab` and the left and right arrows
move between its buttons too; while the command runs none is lit until you move,
so a second `Enter` does nothing. The console then reads everything it shows
again.

`q` while a command runs asks first: `Enter` keeps the console open on the
command, so you can read how it ended and then quit; `q` quits now. Either way
the command goes on. It runs in a process group
of its own and writes to files, not to the console, so neither closing the
terminal nor a signal to the console stops it, and nothing in the console
does. The console's own exit is about the console, never the command's.

Just before the command starts the console reads the installation again. If it is
not the one reviewed (another installation under the name, another current or
staged release, the lock taken or released, stopped or started, or another
channel followed) nothing
runs, the console says what changed, and `Ctrl+P` opens the palette to review
it again. `Ctrl+P` does the same after a review that could not be made: the
installation could not be read again, the command is no longer offered, or the
dry run did not start or finish. Anywhere else in a review it does nothing, so
a stray key never throws a review away.

### Updating morzer itself

`morzer`, the last place, has the version that runs and what the console found
published. It asks GitHub at start only where an installation on the machine has
`manager.check` on, as `doctor` does (see
[upgrading the manager](upgrading-the-manager.md)); otherwise the row says "not
checked", and `c` on it, or "check for a newer morzer" in the palette, asks once.
A check that fails at start shows nothing; one you asked for says why. A newer
morzer marks the place with `↑`.

`Update morzer` on the row, or the palette, reviews `self-update
--to=<version>`, naming the release the check found, and runs it in place like
any other command: its steps are downloading it, checking the signed checksums,
running it once, holding every installation's lock, putting it in place and
recording it on each installation. It runs under `sudo` where the console is
not root and cannot write the binary's directory, its dry run too, or cannot
write or read the state of an installation on the machine, whose locks it
takes; never for installations under your own user, whose locks root would
not hold. When it is done, the panel
offers `↻ Restart into 0.27.0` (`Enter`), which starts the console again from
the same path, the same arguments, on the same installation and place, and
`Later` (`Esc`), which keeps this console on the version it started as, with `↻`
on the `morzer` place until you restart it there. Activity's `Updates` lists it.

`:` jumps to a place by name or by alias (`:over`, `:svc`, `:rel`, `:bak`,
`:act`, `:fleet`, `:morzer`), to the Overview's Doctor and Config with `:doc` and
`:cfg`, to
every installation with `:all`, or to an installation by its name. `Tab`
completes the name. A name typed whole wins; otherwise what you typed must
begin only one of them. An installation with the name of a place or an alias is
reached as `:installation <name>`.

## Setting up an installation

On a machine with no installation, the console opens on its setup screen;
elsewhere `Set up another`, among the places, or the palette's "set up
another installation" opens it beside them. `Esc` or choosing another place
leaves it. Four tabs,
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
from the palette is, and its first button, or `y`, hands it the terminal:
`init` asks its own questions there. It runs with `sudo` where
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
| `←` `→`, `Shift+Tab` `Tab` | Move between the places, the list and the buttons, and along the buttons |
| `↑` `↓`, `j` `k` | Move one place or one row; on the buttons, scroll the detail |
| `PgDn` `PgUp`, `Ctrl+D` `Ctrl+U` | Move a page, or half of one |
| `g` `G` | Go to the top or the bottom |
| `Enter` | Act on what is lit: go to a place's list, to a row's buttons, or press the button |
| `Esc` | Go back: from a log to where it was opened, from the buttons to the list, to the places, to all installations |
| `J` `K` | Scroll the detail from the list |
| `[` `]` | Activity's filters |
| `/` | Filter the list, or with the arrows on the buttons search the detail; `n` `N` go to the next and previous match |
| `:` | Go to a place or an installation by name |
| `Ctrl+P` | The palette: every place, read and command, each with what it runs, and the [theme](#its-theme) |
| `s` | Sort by what needs you, by name or by age |
| `1`–`6` | The places: six for one installation, five for all of them |
| `r` | Read everything on screen again now; on the logs, doctor and fleet, the key that reads them |
| `l` | Logs |
| `d` | Run `doctor` |
| `u` `b` `z` `R` `e` | Review an update, a rollback or a download, a backup, a rollback to the release before, a restart, a restore: the buttons' keys |
| `c`, `v` | Check for updates; verify the backup under the cursor: they change nothing, so they run with no review |
| `y` | Copy the row's id, image or line |
| `f` | Read the fleet's rows again |
| `h`, `o` | Hide the running command's panel; open it again. With none hidden, `o` opens the row's installation |
| `?` | Every key, with `/` to find one by what it does, and what each symbol means |
| `q`, `Ctrl+C` | Quit; while a command runs, ask first whether to wait for it |

A click chooses a place or a row, and presses a button; the
wheel scrolls what is under it. The mouse is the console's while it runs, so select
text with `Shift` held, as in other full-screen programs.

## Its theme

The console draws on the terminal's own background, in a dark or light palette
to suit it; the places and the detail have grounds of their own. To have it paint
the whole screen, pick a theme on the `morzer` place, or type `theme` in the
palette (`Ctrl+P`):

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
off, the console draws as `system` does, with a line between the columns, and
says so above the list.

When the environment does not say the terminal takes 24-bit colour, the
console asks the terminal itself. `sudo` drops `COLORTERM`, which is what says
it. A terminal that answers is drawn in the palette's own colours; one that
does not, in the nearest of 256.
