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
way it changes an installation is by running a command for you, from a button or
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

- **Places**, on the left: morzer's version on top; the installation's Overview,
  Services, Releases, Backups, Activity, Fleet and Config; every other installation;
  setting up another; and `Settings` at the bottom. A place shows how many it holds,
  and a mark where something in it needs a look.
- **A list**, in the middle: what the place holds.
- **The detail**, on the right: the row the list is on, its state, the buttons that
  act on it, always in the same spot, and what there is to know of it.

What is fine is grey. A mark in colour is one to look at: `↑` something newer, `!` a
warning, `✗` a failure. On a row that needs a look, the button that settles it is in
colour too.

`←` `→` move between the columns and `↑` `↓` within one, between the rows of
buttons too. One thing on the screen
is lit, and `Enter` acts on it: on a place it goes to the list, on a row to the
row's buttons, or into a row you can type in, and on a button it presses it. `Esc` goes back a step at a time:
from the buttons to the list, to the places, then to all the installations. The
last row lists the keys that work now, and in its corner how to refresh and quit.

A button shows its key, which presses it from any column. The lit one says
`enter` in its key's place. A button with nothing to act on is not drawn. Where a
list is empty, its button is lit.

`All installations` is the first place, whether the machine has one or several, and
has places of its own. The console opens on it, unless you named an installation
with `--product`. Moving onto an installation opens it, its places under its name.

| Key | Place | One installation | All installations | The same as |
| --- | --- | --- | --- | --- |
| `1` | Overview | what needs a look, then its release, services, health checks, backup, configuration, doctor, channel, sync and the installation itself | every installation, and the last operations of all of them | `morzer status`, `morzer ls` |
| `2` | Services | its services | every installation's services | `morzer ps` |
| `3` | Releases | the releases it holds, and what a check found | what each installation runs, has ready and kept, and what a check found | `morzer release list`, `morzer update --check` |
| `4` | Backups | its local backups | each installation's newest backup | `morzer backup list` |
| `5` | Activity | its journal, newest first | the journal of every installation | `morzer history` |
| `6` | Fleet | the rows on its targets, when you press `f` | | `morzer fleet ls`, with `tui`'s `--expect` |
| `7` | Config | what its files on disk say against its release, the release's parameters and its settings | | `morzer config diff`, `config list`, `config settings` |

### One installation's Overview

It opens on the first thing that needs a look, or on the release when nothing
does. `Needs you`, on top where there is any, has a held operation, with what clears
it, a stop, what `status` reports as a problem, and the secrets not set yet. Then come
the release, `Services`, `Checks` and `Upkeep`. Their rows each show in the detail what
a command prints:

| Row | The same as |
| --- | --- |
| Release, a service, a health check, Backup, Installation | `morzer status` |
| Config | `morzer config diff`, once you open [Config](#config) or press `r` on the row |
| Doctor | `morzer doctor`, less what reaches off the machine, when you press `d`: what failed or needs a look, and how many passed. `Read in full` lists every check |
| Channel | the [channel](unattended-updates.md) it follows, whether it checks it by itself, and when this console last checked. `Set channel` or `Change channel` (`e`) opens `update.channel` in [Config](#config), and `Turn on checks` and `Turn off checks` review `config set update.check`. While it follows none, a check looks where the installed release came from, and the row says where that is |
| Sync | `morzer sync status`: off, or when it last fetched, marked `!` where that fetch found something wrong. `Turn on` and `Turn off` review `config set sync.enabled`; while the target or the authority is missing, it says which |

While the status cannot be read, as when Docker is down, the rows that do not
need it stay, `Doctor` and `Sync` among them.

### Config

`7` is the installation's configuration, a line for each value:

- `Files on disk`: whether a configuration file, or a service, is no longer what the
  release makes of the values below. Each that drifted is a row of its own, with what
  differs. It compares once as you open Config, and again when you press `r`;
- `Release parameters`: what the release lets you choose;
- the installation's settings, in groups: `Installation`, `Updates`, `Backups`, `Sync`,
  `Fleet`, `Checks` and `Records`.

At a row's right is `set here`, or `default` where the installation leaves it as it is;
`not set` is a parameter the release has no default for. A value recorded for a
parameter the release no longer has is under `No longer declared`, and one that waits
for an update is under `Waiting for <v>`. `[` and `]` move between
`All`, `Set here`, `Parameters` and `Settings`.

The detail says what the value is for, its default, what it takes, and which services
restart when it changes. A value of many lines is there whole, its lines numbered; a line
that ends in more spaces than fit says how many, as `+120 spaces`. A long description
has its start above the buttons and stands whole at the end. `J` `K` scroll the detail,
and `y` copies the value. The values are read from files, so they are
there while Docker is down.

`Enter`, or `e`, opens a value where it stands. Type the new one, or press the button of
one where there is a fixed set, and `Esc` closes it with nothing changed.
`installation.profile` has a button for each selection of profiles the release accepts,
or, past a dozen, their names to type with commas between them. The change is
reviewed as [every command is](#running-a-command-from-it): `config set` says what it
goes from and to, how to undo it, and which services it re-creates. A value the release
refuses stays in its row, with why, for you to mend. `x` resets a value set here,
`config unset`. One value goes at a time; [`morzer config
apply`](changing-configuration.md) changes several.

A parameter of type `text` can have many lines, so `Edit in <editor>`, on `e`, opens it
in your [editor](#its-editor), which has the terminal until you leave it. What you saved
is reviewed as any other change, as `config set --set-file`. Leave it as it was, empty
it, or end the editor with an error, and nothing is changed.

`sync.authority` and `release.require_signature` decide whom this machine trusts, so
they are not changed here: their rows give you the command to run in a shell.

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
could not be read. `Open` (`o`) opens it. Opened with `--config`, the console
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
| A newer release not here yet | `Update to <v> u`, which downloads it first |
| An installation in Releases, before a check | `Download <channel> u`: what its channel points at, and no more |
| In Releases, where any is `old` | `Remove <n> old releases x` |
| A service | `Restart R`, `Read log l`, `Copy image y` |
| A backup | `Verify v`, `Restore e`, `Back up now b`, `Copy ID y` |
| An operation | `Copy ID y` |
| Fleet | `Read rows f`, `Copy row y` |
| A value in Config | `Change e`, or `Edit in <editor> e` for one of many lines, `Reset to <default> x` where it is set here, `Copy value y` |
| Sync | `Turn on` or `Turn off`, `Open config`; `Set target e` and `Copy command y` while they are missing |

On an installation's Overview `u`, `z`, `c` and `b` work from any row, and `R`
restarts the service where there is only one.

A release is `old` in Releases once
[`retention.releases`](../reference/parameters.md) keeps enough newer ones: `morzer
release prune` removes it, and never the one that runs, the one before it, or one ready
to install. `x` reviews that command, with `--keep` and the number kept now: the releases
and images it removes, and what it keeps and why. Nothing stops for it, and to go back to
a removed release you fetch it again.

`l` opens the logs of the installation chosen, `morzer logs --tail 100`, or, on a
service's row, that service's, `morzer logs <service> --tail 100`: the last
hundred lines of that service, each replica's under its own prefix; a service
with one replica shows its lines without one. Both are read when you press it.
A one-off run's output is not in its service's log, so its row offers none.

A log has the list and the detail together, the places beside it. It opens at its
end, and stays there as lines are added until you scroll it. `↑` `↓` scroll, `/`
finds and `n` `N` go to the next and previous match, `y` copies it, `r` reads it
again, and `Esc` goes back to where you opened it. What a command printed, a dry run
as it was printed, and `doctor`'s report (`Read in full`) open the same way.

The status is read every two seconds; the lists every ten, and only those on
screen; Config compares its files once, as you open it. A read older than twice its interval says `as of 14:55:02` at its list's
right. The logs, `doctor` and the fleet are read only when you ask: `l`, `d` and
`f`. Opening them, the clock and choosing another installation never run them, and
each says `read at` the time of the run you asked for, `just now` for its first ten
seconds, and while it runs again, for how long. `doctor` is
given seven minutes, since a release's own checks may take five, the fleet
two, and the other reads ten seconds. A read that fails leaves the previous
one on screen, with the error and when it was read above the list, so a daemon
that stops answering never looks like a deployment that is fine. A list that has
never been read says `reading…`, never that it is empty.

### On a smaller terminal

| Width | What is drawn |
| --- | --- |
| 150 columns or more | the three columns; `w` makes the detail [narrower or wider](#its-width) |
| 110 to 149 | the places, and the list with the detail under it |
| under 110 | the list, and under it the detail's first line and its buttons; `←` opens the places over the list, and `Enter` the whole detail in its place, but for a value in [Config](#config) and a question of the [setup](#setting-up-an-installation), which open in their rows |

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

`Ctrl+P` puts the commands in the list, one row for each thing you can do:

- `Needs you`, where there is any: what settles what needs a look, as an update that
  is ready or a service that failed, and an operation held, to look at. With all
  installations chosen it has those of each;
- the installation's name: its commands, and the reads the console runs when you ask
  (`doctor`, the logs, the fleet). With all installations chosen, `All installations`
  checks each of them for updates;
- `morzer`: checking for a newer one, updating it once one is found, setting up
  another installation, and `Settings`.

A command with several targets is one row with their number, as `Restore ...  10
backups`. `Enter` on it lists them in its place, and `Esc` goes back. With one target
the row names it.

Type to find a command, a target inside one, a place, another installation or a name in
Config: the last three are found by typing alone. At most three targets of one command,
or names in Config, are listed, then how many more, which `Enter` opens. `↑` `↓` move,
and `Esc` goes back.

The detail says what the row under the cursor does, what it costs where the
journal says (a restart's downtime from its last run, a restore's data age from
the newest backup), and the command it runs, whole, starting with the console's own
`--root` and `--config` or `--product`. A key at a row's right is the button's that
does the same. `Enter` or a click does the row, and a click outside the list closes
it. `Tab` copies the command, through the terminal's clipboard where it allows that.
Where all of that does not fit, `Ctrl+D` and `Ctrl+U`, or the wheel over it, scroll it.

The console runs a backup, a restart of one service, an update to a newer
release the installation already holds, a rollback to an older one it kept, a
check for updates, a download of what the followed channel points at
(`update --stage`), a verify or a restore of a backup it lists, `release prune`, and
`config set` or `config unset` of one value in [Config](#config).
Their buttons review them: `u` an update or a rollback, `b` a
backup, `z` a rollback to the release before, `e` a restore of the backup
under the cursor in Backups, and `R` the restart of the service under
the cursor in Services. A check (`c`), a verify (`v`) and a download change nothing
that runs, so they run with no review; a verify is a button of its backup alone.

Where a check found a release that is not here, `u` is `Update to <v>`: it downloads the
release, then opens the update's review for you to confirm. If you went elsewhere
meanwhile, nothing opens: the title says `<v> is ready  u review`, and `u` reviews it
from there. The title leaves the key out where the row you are on has a `u` of its own.
What it fetches is what the channel points at now, and the review names the version that
came.

A restore first asks you, in the detail, to
type the installation's id, which it shows; its review and its run carry what you
typed as `--confirm`, with `--force`, and `restore` compares it, not the console. Nothing that stops more than one service has a key. The commands
have restarting every service, `stop` and `start` under `Stop, start ...`, but only
as their command, to copy and type: the console does not run them. Removal, secrets
and sync are not in it; type those. Two
exceptions are copied, not run. For each secret the release requires and the
installation has no value for, there is `secret set -- <name>`, which asks for
the value in its own process; the installation's overview lists those secrets
as not set yet until they are. An installation with no current release, as
`installation import` leaves one, offers `update <bundle>` to install one and
`restore` for its data.

Choosing one runs the command's own `--dry-run`, and the columns become its
review. The places are drawn as bars, out of reach until you answer.

- **The list is the plan**: the steps that will run, in three groups: `Prepare`,
  while the services stay up, `Switch`, while they are down, and `Check`. Each has
  the time it took in the last run of the same command, and a bar of it. Steps with
  nothing to do are one line, with their number. A plan with a step the console
  cannot place is one group.
- **The detail is what it means**: how long it takes and how long the services are
  down, where every step has a time; the backup it takes first; the release an
  update can go back to; who holds the lock, if anyone does; and the command.

`s` shows the dry run as it was printed, as you would see it typed. The dry run runs
as you, without `sudo`. If it refuses, the detail says why, the list shows what it
printed, and there is nothing to run. Otherwise the first button runs the command:
`Enter` on it, a click, or `y`. `Tab` and the arrows move between the buttons; past
the last row of them `↑` `↓` scroll the plan, as `PgUp` and `PgDn` do from anywhere.
`c` copies the command, and `Esc` cancels.
Under 110 columns the detail has the screen, with a bar for each group, and `p` puts
the plan in its place.

The command runs as you would type
it: the same `morzer`, with the console's `--root` and `--config` or
`--product`, and no `--yes`, `--skip-backup` or `--wait`; `--force` only on a
restore, beside the id you typed. It runs
as the console's child, with `--json --verbose` so the console can follow it,
and with nothing on its standard input, so it answers no prompt. Where the
installation is in the system tree, the console is not root and cannot write
its state, the command runs under `sudo`, as the review shows it. When `sudo` has
no password for this terminal yet, the console gives it the terminal for
`sudo -v` alone, so `sudo` asks as it does typed; if that fails, nothing runs
and the console says what `sudo` said. It never runs under `sudo` a morzer
binary that anyone but root and you could replace, or one in a directory they
could write: it says who could, and runs nothing. The command takes the lock,
journals and refuses as it does typed.

Once it starts, the command is a place, after `morzer`: `⠹ Update  8 of 9`, then
`✓ Update  done` or `✗ Update  failed`. You can go anywhere else while it runs, and come
back to it like to any place, from its row in Activity, or with `:run`.

- **A command that stops a service** opens its place: an update, a rollback, a restore,
  a restart, and a value in Config that re-creates one.
- **Any other command leaves you where you are**: a check, a download, a backup, a verify,
  the removal of old releases, and any other value. Its row turns `⠹`, and the right of
  the list's title says what goes and for how long, then what came of it, as `✓ Backed up
  in 16 s`. Its place goes with it, unless it warned of something. If it fails, its place
  opens, or, if you went elsewhere, waits for you marked `✗`.

A check of every installation (`c` in Releases, with all of them chosen) says on each
row what it found.

Its list is the plan you reviewed, each step on the row it had, with `✓` and the
time it took once it is done. A step the plan did not list is added at the end of
its group. The detail says which step it is on, how long it has run, about how long
is left where the journal holds the same command's last run, and the last lines it
printed. When it ends, the detail says how long it took and how long the services
were down, or where it failed, with the command's error and its hint. A check says
what it found and a download what it staged. Then comes what now holds: the release,
the services, the health checks, the newest backup and the release kept to go back
to, with `Roll back to <v>` (`z`) after a command that did what it was asked.

`l` reads its log, as the command prints it plain, and `y` copies the log, or the
error. `Close`, or `Esc`, takes its place away once it has ended, and goes back to
where you started it; so does going anywhere else, after a command that ended well. One command runs at a time; while one does, the buttons that
would start another are drawn faint. When it ends, the console reads everything it
shows again.

`q` while a command runs asks first, in the detail: `Enter` keeps the console open
on the command, so you can read how it ended and then quit; `q` quits now; `Esc`
goes back to what you were doing. Either way the command goes on. It runs in a
process group of its own and writes to files, not to the console, so neither closing
the terminal nor a signal to the console stops it, and nothing in the console does.
The console's own exit is about the console, never the command's.

Just before the command starts the console reads the installation again. If it is
not the one reviewed (another installation under the name, another current or
staged release, the lock taken or released, stopped or started, or another
channel followed) nothing
runs, the console says what changed, and `Ctrl+P` goes back to the commands to
review it again. `Ctrl+P` does the same after a review that could not be made: the
installation could not be read again, the command is no longer offered, or the
dry run did not start or finish. Anywhere else in a review it does nothing, so
a stray key never throws a review away.

## Settings

`Settings`, at the bottom of the places, is about morzer itself and this console:

| Row | What it says | Buttons |
| --- | --- | --- |
| Version | the version that runs, and what the console found published | `Update morzer u` where a newer one is, `Check for updates c`, `Copy version y` |
| Automatic checks | `on`, and for which installations, `off`, or `not read` where this user cannot read an installation's settings | `Turn on`, or `Turn off` for each that has it on; `Check for updates c` |
| Runs from | the path of the `morzer` that runs, which also runs the console's commands | `Copy path y` |
| Theme | [the theme](#its-theme) in use | one for each theme |
| Detail width | [how wide the detail is](#its-width) beside the list | one for each width |
| Editor | [the editor](#its-editor) for a value of many lines | `Change e`, `Reset to $EDITOR x` |

The console asks GitHub for a newer morzer once, as it opens, and only where an
installation on the machine has `manager.check` on, as `doctor` does (see
[upgrading the manager](upgrading-the-manager.md)). `Turn on` reviews `config set
manager.check=true` for the installation the row's detail names, and once that has run
the console asks at once. It only tells you: a newer morzer is installed when you ask.
With the check on nowhere, Version says "not checked", and `c`, or `Check for updates`
under `morzer` among the commands, asks once.
A check that fails at start shows nothing; one you asked for says why. A newer
morzer marks the version on top of the places, and `Settings`, with `↑`.

`Update morzer` on the row, or among the commands, reviews `self-update
--to=<version>`, naming the release the check found, and runs it in place like
any other command: its steps are downloading it, checking the signed checksums,
running it once, holding every installation's lock, putting it in place and
recording it on each installation. It runs under `sudo` where the console is
not root and cannot write the binary's directory, its dry run too, or cannot
write or read the state of an installation on the machine, whose locks it
takes; never for installations under your own user, whose locks root would
not hold. When it is done, it
offers `↻ Restart into 0.27.0`, which starts the console again from
the same path, the same arguments, on the same installation and place, and
`Later` (`Esc`), which keeps this console on the version it started as, with `↻`
beside its version and on `Settings` until you restart it there. Activity's `Updates` lists it.

## Setting up an installation

On a machine with no installation the console opens on `Set up an installation`.
Elsewhere it is the place `Set up another`, among the commands too.

Its list is what it asks, each with your answer beside it, `✓` once it is given. The
question at hand is open in its row, with its field or its choices, and the detail says
more of it. The first, `How`, chooses what the rest are:

| How | Runs | Asks for |
| --- | --- | --- |
| A new installation | `init` | the release, a name, a profile, what it runs with, domains, a recovery key |
| Rebuild from an export | `installation import --identity=<file> -- <export>` | the export, and the recovery identity's file |
| Rebuild from a backup | `installation import --from-backup --identity=<file>` | the recovery identity's file, and a backup's id, a target and a credentials file if you have them |
| Join a fleet | `init`, with the fleet's flags | what a new installation does, the fleet's repository, and the authority's recipient. The authority's signing keys are not set here: type `morzer config set sync.authority=<its public keys>` once the installation exists, as [Managing from elsewhere](managing-from-elsewhere.md) shows |

Type an answer and press `Enter` or `Tab`, or press the button of the one you want.
Either goes on to the next question not answered yet. `Shift+Tab` goes back to the one
before from a question you type, `Back` from any. `Esc` goes to the list, where you can go to any
question and change it; one you change is asked for again.

Under the questions the command grows as you answer: the same line `morzer init` prints
after its own questions, with the console's `--root` in front. For a bundle on this
machine the profile and the runtime are chosen from what it declares, each runtime
marked found or not here. Under the command, `init`'s checks of the tools the runtime
needs run again as the answers change, and only read; what failed is first. Your answers
stay while the console runs, wherever else you go in it, and are never written.

Nothing secret is asked. An address with a password or a token in it is refused, as the
command would show it, and the question says where that goes instead. The recovery key
is a public key you already have, or none: to make one, run `morzer secret recipients
generate-recovery-key <path>` in another terminal, ideally on another machine. A rebuild
asks for the path of the recovery identity's file and never reads it. Whether to trust
the signing key a release ships is `init`'s own question, asked when it runs.

At the last answer the command's own `--dry-run` is reviewed, as any other command's is.
`Esc` goes back to the question. Its first button, or `y`, hands the command the
terminal: `init` asks its own questions there. It runs with `sudo` where
the console is not root and cannot write the directory the installation would
be made in: for an import, that of the product its dry run names, so the
review's line can start with `sudo` where the setup's did not. It does not run
if an installation appeared or went since the review, or if whether it needs
`sudo` changed. When it ends and you press `Enter`, the console opens on the
installation it made. After an import, its commands offer the update and the
restore that come next, to copy.

A console opened with `--config` shows that installation alone and offers no
setup.

## Keys

`:` jumps to a place by name or by alias (`:over`, `:svc`, `:rel`, `:bak`,
`:act`, `:fleet`, `:cfg`, `:settings`, `:setup`, and `:run` for a command in place), to
the Overview's Doctor with `:doc`, to every installation with `:all`, or to an installation by its name. `Tab` completes the name. A name typed whole wins; otherwise what you typed must
begin only one of them. An installation with the name of a place or an alias is
reached as `:installation <name>`.

| Key | Does |
| --- | --- |
| `←` `→`, `Shift+Tab` `Tab` | Move between the places, the list and the buttons, and along the buttons |
| `↑` `↓`, `j` `k` | Move one place, one row or one row of buttons; past the last, scroll the detail |
| `PgDn` `PgUp`, `Ctrl+D` `Ctrl+U` | Move a page, or half of one |
| `g` `G` | Go to the top or the bottom |
| `Enter` | Act on what is lit: go to a place's list, to a row's buttons, open a value in Config in its row, or press the button |
| `Esc` | Go back: from a log to where it was opened, from the buttons to the list, to the places, to all installations |
| `J` `K` | Scroll the detail from the list |
| `w` | Make the detail wide, narrow, then normal again, where it is beside the list |
| `[` `]` | The filters of Activity and Config |
| `/` | Filter the list, or with the arrows on the buttons search the detail; `n` `N` go to the next and previous match |
| `:` | Go to a place or an installation by name |
| `Ctrl+P` | The [commands](#running-a-command-from-it), each with what it does and runs |
| `s` | Sort by what needs you, by name or by age |
| `1`–`7` | The places: seven for one installation, five for all of them |
| `r` | Read everything on screen again now; on the logs, doctor and fleet, the key that reads them |
| `l` | The log: the service's under the cursor, or every service's |
| `d` | Run `doctor` |
| `u` `b` `z` `R` `e` | Review an update, downloaded first where it is not here, or a rollback, a backup, a rollback to the release before, a restart, a restore: the buttons' keys |
| `c`, `v` | Check for updates; verify the backup under the cursor: they change nothing, so they run with no review |
| `y` | Copy the row's id, image or line |
| `f` | Read the fleet's rows again |
| `o` | Open the row's installation |
| `?` | The keys that work where you are: the row's buttons, the installation's, and those that work anywhere, with what each symbol means; type to find one by what it does |
| `q`, `Ctrl+C` | Quit; while a command runs, ask first whether to wait for it |

A click chooses a place or a row, and presses a button; the
wheel scrolls what is under it. The mouse is the console's while it runs, so select
text with `Shift` held, as in other full-screen programs.

## Its theme

The console paints a background of its own, whatever the terminal's: `dark`, the
default, or `light`. Pick one in `Settings`.

The console changes at once, and keeps the theme for every later run in a file
beside the installations it lists: `/etc/morzer-console.yaml` as root,
`$XDG_DATA_HOME/morzer/etc/morzer-console.yaml` as
[your own user](running-as-your-own-user.md), or the same file under `--root`.
It holds `theme: dark`, and [the detail's width](#its-width) and
[the editor](#its-editor) once you choose them. Where the console cannot write it, the
choice holds until you quit, and a line above the list says why.

Both need 256 colours. On a 16-colour terminal, or with colour off, the console
draws on the terminal's own background, with a line between the columns. The
theme's row says so, and a line above the list does when you picked the theme.

### Grey over SSH

The theme's own colours need 24-bit colour. A terminal says it has it in
`COLORTERM`, which `ssh` does not pass on unless both ends are told to. Without
it the console asks the terminal itself; where that does not answer, it draws the
nearest of 256 colours, and the dark columns come out grey.

To see whether that is why, run this on the server:

```sh
echo "COLORTERM=$COLORTERM"
COLORTERM=truecolor morzer
```

If the first line ends at `=` and the console then has its colours, pass the
variable on:

1. On your own machine, in `~/.ssh/config`:

    ```text
    Host my-server
      SetEnv COLORTERM=truecolor
    ```

2. On the server, let `sshd` take it. Debian 13 and Ubuntu 26.04 already do; older
   releases of theirs, and Arch and Manjaro, do not:

    ```sh
    echo 'AcceptEnv COLORTERM' | sudo tee /etc/ssh/sshd_config.d/colorterm.conf
    sudo systemctl reload sshd   # ssh on Debian and Ubuntu
    ```

3. Close the session and connect again: one already open keeps what it had.

`sudo` keeps the variable once it is set. If it still does not arrive,
`sudo sshd -T | grep -i acceptenv` on the server lists what `sshd` accepts.

## Its width

From 150 columns on, the detail stands beside the list, and you choose how they share
the screen. `w` goes through three widths from any place, and `Detail width` in
`Settings` picks one:

| Width | What the detail takes beside the places |
| --- | --- |
| `narrow` | 32%, and at least 44 columns: long names and releases fit the list |
| `normal`, the default | 45%, and at least 56 columns |
| `wide` | 60%: long values and text fit the detail |

It is kept beside the theme, as `detail: narrow`, for every console on the machine.
Under 150 columns the detail is under the list, whichever you chose.

## Its editor

A value of many lines opens in `$VISUAL`, or `$EDITOR`, or `vi`, as `morzer config edit`
opens it. `Editor` in `Settings` chooses another for the console: one of `nano`, `vim`,
`vi`, `micro`, `hx` and `emacs` that this machine has, or with `Other` a command you
type, as `code --wait`. `morzer config edit` in a shell does not use that choice.

It is kept beside the theme, as `editor: nano`, for every console on the machine. Where
someone other than root and you could have written that file, the console does not run
the editor it names, and the row says who could.
