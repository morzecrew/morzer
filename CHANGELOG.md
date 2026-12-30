# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `Channel` in the console sets the channel an installation follows and turns its checks
  on or off, and says when they are off. That took finding `update.channel` and
  `update.check` in `Config`.
- In the console's Config, `installation.profile` is chosen from the profiles the release
  has, with every selection it lets run together. It was a field to type in, and nothing
  said what it takes.
- `morzer update --check --json` says whether the installation follows a channel, as
  `follows_channel`.

### Fixed

- On Windows, a `file://` address takes a drive letter: `file:///C:/backups` as a backup
  or sync target, and `file:///C:/bundle` as a release. It was read as a path that names
  nothing, and a target like that was refused as one that does not answer.
- On Windows, `installation remove --backup --purge` refuses a folder target inside what it
  deletes. It took one, and would have deleted the only backup.
- On Windows, `doctor` warns about a bind mount that no backup holds. It took any folder on
  the same drive for morzer's own.
- The console's setup refuses a release, fleet repository or backup target address with a
  password or a token in it, and says where that goes instead. It was taken, and shown in
  the command.
- In the console, running `doctor` again shows that it runs, for how long, and that it
  just did. Where it found the same as before nothing seemed to happen. The same goes for
  the logs, the fleet and the comparison of an installation's files.
- The console no longer says `Up to date` of an installation that follows no channel. It
  says that nothing newer was found, and where it looked.
- Once a command in the console has ended, its result is the one thing in colour. The bars
  of its steps and `services down`, in yellow, stood out more than `succeeded`.
- Where FileVault or BitLocker is off, `init` says to run it again with
  `--allow-unencrypted-disk`. It named `morzer config set`, which has no installation to
  change before the first `init`.
- On a Mac, a release's native services start after an `init` that installs the scheduled
  jobs, as it does by default. A service that runs as any user but root could not reach its
  log, and `apply` ended with `service(s) not running after start`. The next `apply` puts
  right an installation this happened to.
- On a Mac, the logs of morzer's own scheduled jobs are root's alone to read, whatever made
  their directory.
- Where a service does not start or is not healthy, the hint names `morzer logs`, which
  works with every runtime. It named `docker compose logs`, also where no Docker runs.
- `morzer logs` shows what native services wrote in a first start that failed, on a Mac
  and on Windows. They are taken down then, and it refused them though their logs were
  kept.
- morzer refuses minisign's SLH-DSA keys, which minisign 2 makes unless told otherwise,
  and names the command for one it takes: `minisign -G -E`. It took such a key as
  trusted, and then no signature by it verified.
- A first start that fails shows the last lines its services wrote, with secret values
  scrubbed. The services are taken down then, and the error named `morzer logs`, which had
  nothing to show, or said that no release is installed.

## [0.31.0] - 2026-12-28

A document an authority publishes can keep morzer itself up to date on its machines.
It names the least version a machine runs, and a machine that allows it updates itself
before it applies the rest, so a release that needs a newer morzer no longer waits for
somebody to log in.

Installation state moves to schema 33, so a 0.30 manager refuses a machine this
release has run on. Operators may notice:

- No machine updates its morzer from a document until `sync.allow_manager` is on in each
  of its installations. Until then a document that asks for a newer one is reported in
  `sync status`.
- Read a fleet with this release or a later one before an authority publishes with it. An
  older `fleet ls` refuses the rows its machines then write.
- A release that was refused because it needs a newer morzer is staged after this update,
  at the first check of the update channel.

### Added

- An authority's desired-state document can name the least morzer its machine runs, with
  `manager.min_version`. A machine on an older one updates itself to exactly that version
  before it applies anything else in the document, and applies the document at the next
  sync, a release that needs the new morzer included. The new binary is verified as
  `self-update` verifies it, and first proves that it can carry on from the machine's
  state. Off by default: each installation on the machine must have the new setting
  `sync.allow_manager` on. `sync status` says what became of it. Update a machine to this
  release by hand once first; an older morzer refuses a document carrying `manager`. (#930)
- A machine's fleet row says what became of the morzer a document named, as
  `sync.manager`: installed, waiting and for what, or refused and why. That is fleet row
  schema 11, written only for an authority whose applied document was published by this
  release or a later one. An older `fleet ls` anywhere else refuses such a row as written
  by a newer manager. (#930)
- The console's detail can be made narrower, which leaves the list room for long names and
  releases, or wider. `w` goes through the three widths, and `Detail width` in `Settings`
  picks one; it is kept for the next run beside the theme.

### Fixed

- A release the update channel offered, refused because it needs a newer morzer, is
  staged at the first poll after morzer is updated. It stayed refused until the channel
  moved, so a machine could not follow its vendor past a raised `min_manager_version`
  without `update --to` and the release's address. A refusal an older morzer recorded is
  looked at again too.
- A release an authority's document names, which needs a newer morzer than the machine
  runs, is reported as `upgrade-from`, as documented, not as `not-offered`.
- In the console, a long description of a parameter stands after its value and no longer
  pushes the value out of sight. A value of many lines breaks between words, and spaces at
  the end of a line are counted, not drawn as empty rows.

## [0.30.0] - 2026-12-25

The console changes an installation's configuration, and takes fewer keys. `Config`
lists each parameter and setting with what it is for, and most can be changed there,
once you have seen what that restarts and how to undo it. Seeing that a release is out
and installing it takes four keys, where it took ten, and a command that stops no
service runs where you are, with no screen of its own to close.

Installation state stays at schema 32. Operators may notice:

- The console is dark until you pick `light` in `Settings`, on a light terminal too.
  Its `system` theme is gone.
- In the console, `u` on a release that is not here downloads it with no question. The
  update itself is still reviewed first.
- `update --stage` exits 0 where the channel points at the release that is installed. It
  failed there, and so did the first scheduled check, and `status` warned until the
  channel moved.
- `release prune` can remove more than it did, or less: where a file the installed
  release lists was missing, it kept the default three releases, and now keeps the
  number that release declares.

### Added

- `Config` in the console, on `7`: an installation's parameters and settings, a line
  each, with what each is for, its default and what it takes. A value of many lines is
  shown whole. It says which files on disk, and which services, have drifted from the
  release, and shows the values while Docker is down. Typing in `Ctrl+P` finds a value
  by its name.
- A parameter or a setting can be changed in the console: `Enter` on it opens it in its
  row, and `x` resets it. You see what it changes from and to, what it restarts and how
  to undo it before anything runs. `sync.authority` and `release.require_signature`,
  which decide whom the machine trusts, are still set in a shell.
- A parameter of many lines opens in your editor from the console, and what you saved is
  reviewed before it is set. `Editor` in `Settings` chooses which, over `$VISUAL` and
  `$EDITOR`; `morzer config edit` keeps to those.
- `Releases` in the console marks the releases past `retention.releases` as `old`, and
  `x` removes them with `morzer release prune`, once you have seen what goes and what
  stays.
- The check for a newer morzer is turned on and off in the console's `Settings`, and
  sync in an installation's Overview, which says what is missing before it can be on.

### Changed

- The console paints a dark background until you pick `light` in `Settings`.
  It drew on the terminal's own, which showed through its list and not through the
  columns beside it. Operators may notice:
  - On a light terminal the console is dark now, until `light` is picked.
  - A 16-colour terminal, or one with colour off, still shows its own background.
- The console opens on `All installations` on a machine with one installation too.
  `--product` still opens the one it names.
- `↑` `↓` on the console's buttons go to the row of buttons above or below. Past the
  last row they scroll the detail, as they did from any button.
- The console's buttons say less: `Restart`, `Verify`, `Restore`, `Read log`,
  `Copy ID`, `Open`. Their keys are the same.
- `Doctor` in the console names what failed or needs a look and counts what passed.
  `Read in full` still lists every check.
- The console's last row says how to refresh and to quit, and `+` marks
  `Set up another`.
- The console's `morzer` place is `Settings`, at the bottom of the places, and morzer's
  version is on top of them. `:morzer` still goes there.
- What is fine is grey in the console, so a mark in colour is one to look at. The
  groups of an installation's Overview have names, a detail's buttons are always in the
  same spot, right under its title, and the one that settles what needs a look is in
  colour.
- What you type in the console has a blinking cursor everywhere.
- `Ctrl+P` in the console lists one row for each thing you can do, what needs you
  first. `Restore ...`, `Roll back ...`, `Restart ...` and `Update ...` open a list of
  what they can act on, and typing finds what is inside them. Operators may notice:
  - Places and other installations are found by typing, and no longer listed.
  - Verifying a backup is its button in `Backups` alone, on `v`.
- `?` in the console shows the keys that work on the row you are on, by its buttons'
  names, and then those that work everywhere.
- The console compares an installation's files with its release as you open `Config`, and
  when you press `r`. It did every ten seconds while the Overview's `Config` row was
  chosen.
- The console's setup asks each question in its row of the list, where it asked beside
  it.
- Sync has its own row in an installation's Overview, on or off and when it last
  fetched. It was in the detail of `Channel`.
- What the console does takes fewer keys. To see that a release is out and install it
  took ten, and takes four: `c`, `u`, `Enter`, `Enter`. Operators may notice:
  - A command that stops no service, as a check, a download, a backup or a verify, no
    longer opens a screen to close. Its row and the title say that it runs, and then what
    came of it.
  - `Update to <v>` on a release that is not here downloads it, with no question, and then
    opens the update's review.
  - Going elsewhere closes the screen of a command that ended well.

### Fixed

- A button of the console that runs a command drew the commands of `Ctrl+P` for a moment
  before its review.
- What the console's check for updates found was said in `Releases` alone, until that
  was opened once. An installation's Overview says it too.
- `status`, and the console with it, warned that "the update channel offered something
  that was refused" where the channel points at the release that is installed, as after
  installing from a file. `update --stage` failed on it, and so did the first scheduled
  check. Both now say there is nothing to stage.
- `All installations` left the console's places as soon as the machine's only
  installation was opened, and could be reached only by its name.
- `release prune` kept the default three releases, and not the number the installed
  release declares, where a file that release lists was missing.

### Removed

- The console's `system` theme. A machine that kept it starts in `dark`.

## [0.29.0] - 2026-12-23

The console is drawn in three columns: where you are, a list, and what the row you
are on says, with the buttons that act on it. Nothing floats over it any more. The
commands, a review, a command that runs, a log and the setup of an installation are
each drawn in the columns, and one thing is lit at a time: the one `Enter` acts on.

Installation state stays at schema 32. Operators may notice:

- The console's keys moved. `←` `→` and `Tab` go between its columns, not its tabs,
  `Enter` on a row goes to the row's buttons, and `h`, which hid a running command,
  is gone, as the rest of the console stays usable beside one. `?` lists them all.
- On a Mac or on Windows with `secrets.allow_unencrypted_disk` set, `doctor` exits 0
  where the unencrypted disk alone made it exit 3. A monitor that watched for that
  sees a warning in `doctor --json` instead.

### Changed

- The console is three columns: the places on the left, a list, and the detail of
  the row the list is on, with the buttons that act on it. `←` `→` move between
  them and `↑` `↓` within one, and `Enter` acts on the one thing that is lit.
  Operators may notice:
  - `←` `→` and `Tab` moved between tabs and panes. The digits still choose a
    place, and a button's key presses it from any column.
  - `Esc` goes back a step at a time, from the buttons to the list to the places,
    before it goes to all installations.
  - `Enter` on a row goes to its buttons. `o` opens an installation from a row of
    all of them, and `l` a service's log.
  - An installation's Overview is a list, which opens on what needs a look. Its
    Config, Doctor and Sync tabs are rows of it, and all of them stay reachable
    while its status cannot be read.
  - With all installations chosen, the detail of each says what needs you there;
    the "Needs you" pane is gone.
  - morzer's own version, its update and the theme are on a place of their own,
    not in Releases or among the commands.
- Nothing floats over the console any more: what used to be drawn over it is drawn
  in its columns, and what a question keeps out of reach is drawn as bars.
  Operators may notice:
  - `Ctrl+P` puts the commands in the list, and what the one under the cursor does,
    costs and runs in the detail.
  - A review shows the plan as a list, in what runs while the services are up, down
    and being checked, each step with the time it took last time. `s` shows the dry
    run as it was printed.
  - A command that runs is a place, after `morzer`, with its steps on the rows the
    review gave them. The rest of the console stays usable, so `h`, which hid the
    panel, is gone, and `o` only opens an installation. `Close` takes the place away.
  - A log has the list and the detail together, and opens at its end. `Esc` goes back
    to where it was opened, and reading another installation's no longer leaves the
    one you are in.
  - `?` lists the keys in two columns, and typing finds one, without `/`.
- The console's setup is in its columns too: its questions are the list, with your
  answers beside them and the command and `init`'s checks under them, and the
  question you are on is the detail. Operators may notice:
  - The four tabs are the first question, `How`, answered as every choice is, with
    `←` `→` and `Enter` or a click; `1` to `4` go to the console's places there, as
    they do everywhere else.
  - Any question can be gone back to and changed, from the list or with `Shift+Tab`.
    Only what is not answered yet is asked again, and a review closed, or a command
    that failed, is back on the last question, not the first.
- The console's `morzer` place says whether it checks for updates by itself, and for
  which installations, and the path of the `morzer` that runs.
- In the console, what a question keeps out of reach is drawn as bars, not as dark
  words. Terminals with a least contrast, VS Code's among them, lift dark words back
  to a readable grey, so the screen behind a box was hardly dimmed there.
- `doctor` warns about FileVault or BitLocker being off, where it failed, once
  `secrets.allow_unencrypted_disk` accepts it. It failed on every run, so its exit
  code and its scheduled check could not say when something else was wrong. Without
  the setting it still fails, and `init`, `apply` and every `secret` change refuse.

### Fixed

- In the console's review, `Tab` and the arrows move the highlight with them:
  the button `Enter` presses is the lit one, and it alone says `enter`. The main
  button used to stay lit wherever you were. A running command's buttons and the
  question about quitting take the same keys, and a question's button under the
  pointer is drawn lighter.
- In the console, checking every installation for updates no longer takes the screen
  and the keys from what you are doing between one check and the next. It waits while
  the commands, a review or a question is open, and goes on once that is closed.
- The console starts nothing while its terminal is too small to draw it: `y` and
  `Enter` used to act on what was not on the screen.
- `apply` keeps the date the release was installed on. It used to write its own,
  so the console and `status --json`'s `installed_at` said when the release last
  converged. A date already written over stays until the next update.

## [0.28.0] - 2026-12-22

One release can now run on Linux, a Mac and Windows: Windows takes a secret
that declares an `owner`, `release verify` there takes a Mac's programs, and a
release that declares three runtimes need not name one. A release's
configuration is written inside the tree its installation lives in, which on
Windows keeps it under `%ProgramData%\morzer` and its access list.

Installation state stays at schema 32. Operators may notice:

- On Windows, in a tree that `--config` names, and in an installation of your
  own user's, a release's configuration moves. A target at
  `/etc/<product>/x.yaml` is written under the root of that tree, where
  `<PRODUCT>_CONFIG_FILE` already pointed, and a service that reads a literal
  `/etc` path does not find it there. Run `morzer apply` after updating the
  manager to write it. The file an older manager wrote stays behind and is no
  longer updated: remove it by hand.
- In those installations the first `apply` keeps a copy of a file that is
  already at the new path and differs, and an unattended update waits for an
  operator while one is there.
- A system installation on Linux or a Mac keeps its paths.

### Changed

- The macOS acceptance run passed on Docker Desktop 4.103, where earlier
  releases ran on 4.44. `doctor`'s `runtime.engine-version` no longer warns on
  4.103, and warns on 4.44, which this release was not run on.

### Fixed

- On Windows, a release's `configuration[].target` was written where the
  manifest names it, `/etc/<product>/x.json`, which Windows reads as
  `\etc\<product>\x.json` on the current drive (#895). That folder is outside
  `%ProgramData%\morzer` and the access list `init` gives it, and any user may
  create it first and own it, then add files beside the ones morzer renders.
  A target is now written under the machine's root, as `--root` puts it under
  its tree: `%ProgramData%\morzer\etc\<product>\x.json`, so a program that
  reads its configuration has to read it there. A file 0.27.0 rendered under
  `\etc` stays where it is and is no longer updated; remove it by hand. The
  first apply after 0.27.0 keeps a copy of any file already at the new path,
  as a first apply does.
- A tree that `--config` names without `--root`, and an installation of your
  own user's, wrote `configuration[].target` where the manifest names it,
  `/etc/<product>/x.yaml`, outside the tree (#897). `<PRODUCT>_CONFIG_FILE`
  names it inside, so a service that mounts that path found no file, and an
  ordinary user could not write to `/etc` at all. A target is now written under
  the root of the tree its installation lives in, as `--root` had it. A file an
  older manager rendered outside stays where it is and is no longer updated;
  remove it by hand. The first apply keeps a copy of any file already at the new
  path. A system installation on Linux or a Mac is unchanged.
- A restore before a release's first `apply` made that release own the
  configuration files already on the host, though it renders none, so the
  `apply` replaced them without keeping a copy. Only an operation that rendered
  the configuration counts now.
- A configuration target spelled with `..`, such as `/../../etc/x.json`,
  could be written outside the tree `--root` names, and now on Windows outside
  `%ProgramData%\morzer`. It is cleaned as a rooted path, with a backslash read
  as a separator on Windows, so it stays under the tree.
- On Windows, `apply` stopped at `render-secrets` for a secret that declares
  an `owner`: "has the wrong owner: owner is -1:-1" (#898). A Windows file has
  no uid, so the owner is no longer compared there, as it was already not set.
  `doctor`'s `secrets.owner` still says it is not enforced.
- A release that declares three or more runtimes had to name one of them in
  `providers.runtime.name` (#899). It may leave the name out, as one declaring
  two may, once `compatibility.min_manager_version` is at least `0.28.0`: an
  older manager still requires it.
- On Windows, `release verify` refused a release whose launchd service runs a
  file of the release: "is not executable (mode 0666)" (#900). Windows keeps no
  executable bit, so it is no longer checked there. An archive written on
  Windows records none, and `release archive` now warns when the release also
  runs on Linux or a Mac.

## [0.27.0] - 2026-12-21

Windows is a host. A release that names `windows` in
`requirements.platforms` runs its services under the Service Control Manager
as native programs, its jobs as scheduled tasks, on a machine `install.ps1`
installed, and this is the first release to ship a `windows/amd64` zip.
`rollback --restore` leads back to the older release where its database has
moved past it. The console runs commands in place, lists the installations
in a rail, has a row of buttons and a theme, and updates morzer itself.
Machines write fleet rows of schema 10, their keys in `identity.json` beside
the row, and may leave an unchanged row in place for a `fleet.heartbeat`.

Installation state moves to schema 32, so a 0.26 manager refuses a machine
0.27.0 has run on. Operators may notice:

- An `update`, `rollback` or `rollback --restore` stopped by ctrl-C, a
  SIGTERM or `--timeout` before its point of no return is rolled back at once
  and exits 130: run it again. One whose rollback does not complete exits 12.
- An operation interrupted past its point of no return, or left running by a
  process that died, holds back `apply`, `start`, `update` and the start at
  boot. `status` lists it as needing attention, with the `--resume` or the
  `--clear-intervention=<id>` that clears it, and the attention metric and
  fleet count include it.
- A tree under `--root` gets no systemd units, launchd jobs or scheduled
  tasks, and a host runs a product from one tree only: `init` and the commands
  that bring a product up refuse while a runtime holds it for another tree.
- `install.sh` with `wget` and no `curl` refuses a `wget` that prints no
  response headers, as `wget2` does, naming `curl`.
- `morzer ls` shows each installation's id, and on an 80-column terminal
  leaves out the path to fit it.

### Added

- `morzer ls` shows each installation's id, whole, in an `ID` column a
  narrow terminal never drops or cuts short, and `morzer ls --json` gives it
  as `installation_id`, as `status --json` does (#861). It is the id `restore`
  and `rollback --restore` ask for with `--confirm`, which an operator had to
  run `status` once per installation to find. A row whose state will not
  load, or a directory not counted, has none. The id is wide, so on an
  80-column terminal the table now leaves out the path.
- `windows` is a platform a release may name in `requirements.platforms`,
  with `compatibility.min_manager_version` of at least `0.27.0`. On Windows,
  morzer keeps its tree in `%ProgramData%\morzer`, made by `morzer init` with
  inheritance off and full control for SYSTEM and Administrators alone, and
  refuses a tree anyone else can write rather than repairing it. Every
  command that opens the tree needs an administrator: a terminal opened with
  Run as administrator, or a service or task running as SYSTEM. File modes
  map to access lists: SYSTEM and Administrators alone, and for a mode others
  may read, Users too. A release that unpacks to a name Windows cannot hold,
  a reserved device name, a `:`, a `\` or a name that differs from another
  only in case, is refused naming the entry (RFC 0079 P2).
- An operation step, a preflight check and a health check may name the
  `platforms` they run on, with `compatibility.min_manager_version` of at
  least `0.27.0`; on a platform it does not name, it is skipped. No hook runs
  on Windows yet, so a release that lists `windows` is refused when it loads
  while any hook would run there; a `backup`, `restore` or `migrate` hook
  does not when no runtime the release runs on Windows keeps data. On Windows, decrypted secrets and the age
  identity need BitLocker on their volume: `init`, every render and `doctor`
  refuse while it is off, naming the PowerShell commands that turn it on.
  `doctor` names the Windows edition and build in `system.os`, warning below
  Windows 10 1809, and warns in `secrets.owner` that a declared owner is not
  enforced there. A `sops.exe` beside `morzer.exe` is found before any on
  `PATH`, and a rendered secret is replaced even while a reader holds it
  open (RFC 0079 P3).
- On Windows, the manager can write an installation's jobs as scheduled tasks
  in Task Scheduler's folder `\Morzer\<installation>\`, run as SYSTEM: the
  start at boot and one task for each schedule, each schedule at the time it
  names.
  Each task writes its output, each line stamped, to its own log under the
  installation's `logs` directory, moved aside past 10 MB with five kept. The
  start at boot tries again itself every 30 seconds after a failure, and
  holds after an exit 12, as on a Mac; then it runs each backup, update,
  fleet publish and scheduled `doctor` missed while the machine was off.
  `doctor`'s `system.units` reads the tasks. A task an operator disabled stays
  disabled when the tasks are registered again, and a `morzer.exe` its user or
  anyone else but SYSTEM and Administrators could replace is refused before a
  task runs it (RFC 0079 P4).
- `install.ps1` installs morzer on Windows, from a PowerShell opened with
  Run as administrator, and is published beside `install.sh` at the site
  root and with each release. It creates `%ProgramData%\morzer` protected
  before anything else, refuses one anyone but SYSTEM and Administrators can
  write, checks the zip against `SHA256SUMS` and, when `minisign` is on
  `PATH`, the signature, installs `morzer.exe` into `%ProgramFiles%\morzer`,
  and adds that folder to the machine's `PATH`. It refuses an install folder
  anyone but SYSTEM, Administrators and TrustedInstaller can write, that holds
  a file or folder directly inside it they can write, or that sits in a folder
  they could replace. Its parameters are
  `install.sh`'s: `-Version`, `-Dir`, `-Digest`, `-RequireSignature`,
  `-NoVerifySignature`, `-NoModifyPath` and `-PrintOnly`. `self-update` on
  Windows moves the running `morzer.exe` aside to `morzer.exe.old`, which the
  next start removes, and puts it back if the new one cannot take its place;
  `doctor`'s `manager.version` and `version --check` name `install.ps1` there,
  or the manager's own `self-update` for one `install.ps1` cannot replace.
  A release ships the `windows/amd64` zip only beside its Windows acceptance
  record, and this release is the first with one (RFC 0079 P5).
- The `scm` runtime runs a release's services on Windows under the Service
  Control Manager, as native programs with no container, each registered as
  `Morzer.<installation>.<service>` and run as a virtual account of its own,
  or as LocalSystem where the service file says `user: LocalSystem`. A
  secret, as a file or as an `env` variable, is readable by the accounts of
  the services it names, or by the installation's group `Morzer.<installation>`
  when it names none. Logs carry each line's time, a task runs as a service
  of its own with its two streams apart, and `exec` and `stats` are refused.
  `morzer stop` holds a service disabled until `start`, renaming it
  `Morzer.<installation>.<service> (stopped by morzer)` in Services in the same
  call, so a service you disable yourself stays as you left it. `doctor`'s
  `scm.accounts` fails while the group is gone or a service's account is out
  of it. The acceptance run on Windows 11 covers it (RFC 0074 P6, P7).

- `morzer rollback --restore` returns to the older release where a rollback is
  refused because the database moved past what it reads: it stops the
  installed release, puts back the backup taken on the older one, the
  update's pre-update backup by default, with the older release's own restore
  hook, and brings the older release up over it. A refused rollback's hint now
  names it, and `rollback --json` reports the backup as `return_backup`.
  Before, a restore put the backup back under the newer release and ran its
  migrations again, so no command led back (#806).
- With all installations chosen, the console's Overview lists each
  installation's release, the release ready to install, its services, health
  checks, newest backup and when it was installed, read from each
  installation's status in turn; below it, Needs you has a line and a button
  for each held operation, failed service, staged release and old backup. Services lists every installation's services, Releases what each
  runs, has staged and kept, Backups each newest backup, and Activity every
  journal with chips that choose running, updates, backups or failed. `Enter`
  on a row chooses its installation on the same tab, and the buttons act on
  the row's installation. The rail counts old backups, and the Backups tab
  marks them.

- The console updates morzer itself. With all installations chosen, Releases
  lists morzer first, with what a check found; it asks GitHub at start only
  where an installation has `manager.check` on, and `c` on its row asks once.
  A newer morzer shows beside the header and in Needs you, and
  `↑ Update morzer` reviews and runs `self-update --to <version>` in place,
  then offers to restart the console into it on the same tab, or later.
  `self-update` reports its steps under `--json --verbose`, and its
  `--dry-run` lists them.

- The console checks for updates, downloads and restores. `c` in Releases
  runs `morzer update --check`, for each installation with a release in turn
  with all of them chosen, and Releases then shows what it found; `↓ Download <channel>`
  stages what the followed channel points at, after reviewing
  `update --stage`. In Backups, `v` verifies the backup under the cursor and
  `e` restores it, once you type the installation's id, which the command
  receives as `--confirm` and compares.

- `morzer status --json` carries `"backup_overdue": true` when the newest
  backup is older than the installation's `stale_backup_after` allows, where
  it already says so among its problems.

- The console has a theme: `system`, the default, draws on the terminal's
  background; `dark` and `light` paint the console's own, given 256 colours.
  Type `theme` in `Ctrl+P` to choose: it applies at once and is kept in
  `/etc/morzer-console.yaml`, or in `$XDG_DATA_HOME/morzer/etc` for a user's
  own installations.
- The acceptance run on Windows 11, which a release's Windows archive needs:
  `just windows-acceptance-build <version>` builds it, and
  `just windows-acceptance-record <version> <record>` keeps its record.
  The docs' Running on Windows page is how to run an installation there
  (RFC 0074 P8).
- `fleet.heartbeat`, a machine's own setting: the longest a fleet row that
  changed in nothing but `published_at` is left on a target (#723). The
  timer still runs at `fleet.interval`, and writes such a row, and its
  signatures, only once the heartbeat could pass before the next run, so a
  one-minute interval with a fifteen-minute heartbeat writes an unchanged row
  about four times an hour instead of sixty. Each target is judged on its own, and `fleet publish` reports a
  row left in place as `unchanged`; `--force` writes it anyway. It is a
  duration of at least a minute and of at least the fleet interval, in force
  only while the timer runs on an interval and only in a schema 10 row,
  which states it as `heartbeat`; unset, as by default, every run writes the
  row. The installation state moves to schema 32, so a 0.26 manager refuses
  a machine this release has run on.

### Changed

- A machine whose authority states fleet schema 10, as 0.26 does, writes its
  row in it (#722). Its `signing_key`, `signing_keys` and `age_recipient`
  move into `identity.json` beside the row, which the row names by
  `identity_digest` and which is written only when the row on the target
  names another, as a key rotation makes it, or at the first publish of the
  hour: a row re-sent every minute no longer re-sends its keys, up to 2 KB
  for a hybrid age recipient and 2.6 KB more for an ML-DSA key.
  `fleet publish --json` still shows the keys in its row. An authority that states 9 or less, or nothing, gets the rows it
  got before.

- `state publish` compresses a desired-state document with zstd before it
  encrypts it, for a machine whose fleet row shows a manager at 0.26.0 or
  later, the first that reads one; any other gets it plain, as before (#726).
  A document of long text parameters takes a few times less room on the
  target, and one near 1 MiB that was refused as over the 1 MiB a machine
  reads can now be sent.
- A command the console runs, a backup, a restart, an update or a rollback,
  runs in the console instead of taking over the terminal: a panel shows its
  steps as they go, how far it is and about how long is left, and at the end
  what now holds, or where it failed and why. `h` hides the panel, and the
  header, the installation's rail row and Activity say what runs; `o` opens
  it again. One runs at a time, the review's buttons run, copy or cancel it,
  and `q` while it runs asks whether to wait. The command goes on if the
  console quits or its terminal closes. Where it needs `sudo` and no password
  is cached, `sudo -v` alone is given the terminal to ask for it. It never
  runs under `sudo` a binary anyone but root and you could replace.

- The console lists the installations in a rail on its left: choosing one, or
  All installations, sets what every tab shows. One installation has six tabs,
  History renamed Activity; all of them have every tab but Fleet.
  A machine with several installations opens on all of them.

- Under the console's tabs, a row of buttons does what the tab is for, each
  with its key: `u` updates or rolls back, `b` backs up, `z` rolls back to the
  release before, `R` restarts a service, `y` copies and `f` reads the fleet
  again. A click presses one.

- `Ctrl+P` lists the console's commands grouped under the installation chosen,
  "Go to" and "Everything", a row's key beside it where it has one; a click
  on a row runs it and a click outside closes it.

- Behind the palette, the keys or a review, the console's screen is drawn in
  one shade; without colour it is blank.

- The console's header names this `morzer`'s version, as `v0.27.0`.

- The console's key hints are dimmed: each key in the secondary colour and
  what it does in faint, where they were as bright as the panes; `?` still
  lists every key at full contrast.

- The console says when it read something only when that matters: a read
  that keeps up shows no time, so nothing at the screen's edges ticks, and a
  read older than twice its interval says `as of` its time. The logs, `doctor`
  and the fleet, read only when asked, say `read at` theirs.

- A pane's footer in the console no longer repeats keys the status bar shows,
  and the operations pane's says `5 every installation`.

- The console's services table shows an image by its name and tag, and draws
  no image column for services that have none, as on launchd.

- One service's log in the console drops the `name | ` prefix every line of it
  carried; a service with several replicas keeps theirs.

- A release builds its macOS or Windows archive only when the tag's tree is
  the one the acceptance run tested, apart from the records: a change merged
  after the run fails the release, naming the files that differ, instead of
  shipping in an archive whose record describes other code (#839).

### Removed

- The console's `a` key. `Ctrl+P` lists the same commands, and the buttons'
  keys review them.

- `MORZER_CONSOLE_GROUND`, the trial of a painted console background. The
  `dark` and `light` themes replace it.

### Fixed

- `fleet publish` could leave a row on an object store beside an
  `identity.json` or facts it does not name (#889). This happened when a
  publish wrote a changed identity or changed facts and then failed to write
  the row, and they changed back within the same hour. Readers saw that row as
  a problem until a row write in a later hour. A target whose last write did
  not finish now gets the facts and the identity again at the next publish.
  Two publishes at once now take turns with the machine's record of rows
  written, and a publish that cannot update that record does not write to
  the targets it names, or to any target while it can neither read nor
  remove it.
- On a Mac, removing one tree of a product kept the launchd users and groups
  its services ran as while another installation of the product kept only
  the manager's own boot job, `dev.morzer.<product>.plist`, which runs as
  root and is no service's (#881). Only another tree's service jobs keep
  them now.
- `status` and the refusal of the next `apply` offered `--resume` for every
  held operation of a type that has one, though `--resume` continues only the
  newest operation of its type: beside a newer one, as with two interrupted
  restores, or after a newer one finished, it continued the other or was
  refused (#875). They now offer it only for the operation it continues, and
  any other only `morzer doctor` and `morzer status --clear-intervention=<id>`
  naming it, but a signing-key rotation beside an abandonment of it that did
  not finish, which `rotate-signing-key --abandon` ends.
- `doctor`'s `config.operations` reported the operation a resume was running
  as unfinished, which `status` does not list (#876). It now reports what
  `status` lists as needing attention, with the remedy `status` gives the
  first it names, in place of `morzer <command> --resume`.
- The messages of a failed or refused operation, of `update`, of a restore
  that was interrupted and of `doctor`'s `config.operations` and
  `secrets.identity-aside` told the operator to run the bare
  `morzer status --clear-intervention`, which acknowledges the first record
  held and, beside another, not necessarily the one the message is about
  (#877). Each now names the record, as `--clear-intervention=<id>`.
- `status` did not list two kinds of operation that hold back the next
  `apply`, `start` and `update` and the start at boot: one left running by a
  process that died, and one interrupted past its point of no return (#856).
  The metrics export's `morzer_operations_needing_attention`, the fleet row's
  `health.attention` and the console did not count them either, so an
  operator watching any of them saw nothing while every unattended `apply`
  was refused. `needs_attention` in `status --json` now lists these too, and
  each entry carries `remedy`, what clears it: its resume where it has one,
  and, unless only a resume may end it, `morzer status
  --clear-intervention=<id>` naming it, which the refusal of the next `apply`
  now names too, since the bare flag acknowledges the first record held and
  `--resume` the newest of its type, neither necessarily that one. An operation still running is not listed,
  a resume included: `lock_held_by` in `status --json` gains `resumes`, the
  operation a resume continues.
- On Windows, a start at boot given `--timeout` whose time ran out during an
  attempt that then failed in a way it tries again after, such as a refused
  preflight, exited with that failure's code, 3 for the preflight. Had the
  time run out while it waited to try again, it exited 130, timed out
  waiting to try the start at boot again: which one depended on how long the
  attempt took (#852). Such a run now times out as one that ran out while
  waiting, with the attempt's failure in its log. An attempt cut off by the
  time itself, or ending needing a human, still exits as it did.
- A `morzer restore` whose `--component` put back nothing of the backup
  stopped the services, started them again and exited 0: `--component
  volumes` out of a backup that holds no volumes, under a release that
  declares a `restore` operation, and a selection that leaves out every
  component a restore puts back, such as `--component config`, out of a
  backup that holds volumes (#860). It is now refused before anything stops,
  with exit 10, naming what the backup holds and the `--component` that puts
  it back; a script that ran such a restore and read exit 0 now gets the
  refusal. A `--resume` of such a restore that had stopped nothing is refused
  likewise, naming the fresh restore.
- On Linux and a Mac, a tree under `--root` got systemd units or launchd jobs
  in the machine's directories, named by its product alone and run as root
  (#821). `init --root /srv/test acme` replaced the units of the machine's
  own `acme` installation, `installation remove --root /srv/test acme`
  deleted them, and root ran a tree somebody else may change at boot and on
  schedule. A tree under `--root` now gets none: `init`, `init --repair`,
  `installation import` and the reconciliation install none for it; its
  removal, catch-up, update and `self-update` read none of the machine's as
  its own, on Windows as well; and `doctor`'s `system.units` says so without
  `--verbose`. Units an earlier version wrote for such a tree are left alone,
  since they carry the machine's names, and `installation remove` names
  them: where the machine holds an installation of the same product,
  `morzer init --repair --install-units` writes its own back.
- Under launchd on a Mac and under scm on Windows, a tree under `--root`
  registered its services under the machine's own names,
  `dev.morzer.<installation>.<service>` and `Morzer.<installation>.<service>`
  (#857). `init --root /srv/test acme` replaced the services of the machine's
  own `acme` installation, and `installation remove --root /srv/test acme`
  deleted them, with the users and groups they ran as on a Mac and their group
  `Morzer.acme` on Windows. The names stay, and an installation now leaves
  another's alone: `apply`, `start`, and every other command that registers a
  service or runs a task, refuse, exit 3, a service the host's service manager
  holds for an installation in another tree, naming that tree, before they
  write anything; a removal, a stop, a restart and `status` read none of the
  other's services as their own; and a removal keeps those users and groups,
  and that group, while another tree still has a service of the installation.
  The machine's installation refuses a tree's services the same way, which
  that tree's removal takes away.
- A tree under `--root` and the machine's installation of the same product
  could both run it, each keeping only the other's services as they were
  (#857). Under scm on Windows they shared the group `Morzer.<installation>`
  and the services' accounts, so each read the secrets the other gave them
  (#871), and a removal of one kept its own files while the other had a
  service (#874). Under launchd on a Mac they shared each label's disable, so
  an operator's hold on one held the other (#872). Under Compose and Quadlet,
  which name the project and the unit directory after the product alone, they
  shared the containers, networks and volumes, and the units (#873). A
  machine now runs a product from one tree only: `init`, `apply`, `start`,
  `update`, `rollback`, `restore` and `task run` refuse, exit 3, while the
  runtime holds the product's containers, units or services for an
  installation in another tree, naming that tree, before they create or
  journal anything, a plan included; so does every render of the secrets.
  `stop`, `restart`, `status` and `installation remove` do not, so removing
  one of the two is the way out, and a removal under scm now takes its own
  files whatever services the other tree holds.
- For a tree under `--root`, a release's boot steps were reported as not
  installed, by `apply` and by `doctor`'s `system.boot-steps`, with
  `morzer init --repair --install-units` as the remedy, which installs nothing
  for such a tree (#858). `apply` no longer warns there, and
  `system.boot-steps` says, without `--verbose`, that a tree under `--root`
  runs none of the release's boot steps, as `system.units` says it gets no
  units.
- `installation remove` under launchd, and under scm on Windows, said it kept
  the named volumes of the runtime's project, which neither has, and did not
  say it kept the services' logs. It now lists the logs folder,
  `/var/lib/<installation>/logs` on a Mac and
  `%ProgramData%\morzer\var\lib\<installation>\logs` on Windows, among what
  it keeps, and names no named volumes: `--json`'s `data.volumes_kept` is
  `false` there. Compose and Quadlet report their volumes as before.
- With `minisign` installed, `install.sh` took any failure to download the
  signature for a release that publishes none, and installed on the checksum
  alone (#827). Only a 404 counts as no signature now: a server error, a
  dropped connection or a redirect off https stops the install before the
  downloaded binary runs. Through `wget`, which cannot tell a 404 from the
  rest, any failure stops it.
- `install.ps1` followed redirects off https unchecked when it looked up the
  newest release, so under Windows PowerShell a lookup sent through plain
  http could choose the version installed. The lookup now refuses every hop
  off https, as its downloads do, and names where it went.
- `install.sh` on a machine with `wget` and no `curl` followed a redirect from
  https to plain http for every download, the archive, `SHA256SUMS` and the
  signature alike, so the checksum could come from the same place as a
  substituted archive (#853). The script now reads back every redirect
  `wget` followed, from the headers it prints with `-S`, and stops the
  install before the downloaded binary runs when one left https, naming
  where it went. GNU wget and busybox wget print them; a `wget` that prints
  none, as wget2 does, is refused with a request to install `curl`.
- Two `install.ps1` runs into different folders at once could each read the
  machine `PATH` before the other wrote it, so the later write dropped the
  earlier folder while both reported it added (#854). The edit now takes a
  lock every install on the machine shares, held for the edit alone; an
  install kept waiting for it more than 10 seconds stops with `morzer.exe`
  in place and the `PATH` as it was, and running it again adds the folder.
- On Windows, `init` found no `sops.exe` beside `morzer.exe` when it ran in a
  folder that held another one, as the installation guide's download leaves
  it: Windows searches that folder first. The manager now searches its own
  folder and the machine's `PATH` alone.
- On Windows, every write of the secret state, and `doctor`'s probe of sops,
  failed, since sops was given `/dev/stdin`. It now reads standard input
  through `sops encrypt`.
- On Windows, preflight warned on every operation that each managed folder
  was mode 0777, and `doctor` that the machine key was 0444, naming `chmod`.
  A folder is checked for being there, the tree's access list guarding it,
  and the key's access list is compared as `init` writes it.
- Under `scm`, `installation remove` left the copy of `morzer.exe` the
  services ran. It is removed with the last service.
- A release that declares no `database_schema_max` is taken to read no schema
  the manager knows, where the schema check was skipped for it (#789). Once a
  schema is recorded, `morzer rollback` to such a release is refused, naming
  the newest backup, a failed update does not roll back to one, and the first
  update to declare `database_schema_produces` over one is not installed
  unattended. `morzer restore` refuses to put back the database of a backup
  taken on a newer release under one, and still restores one taken on that
  release or an older one, and any backup's volumes alone. A
  release declaring `database: none` reads no schema, and rollback and the
  unattended gate let it through.
  
- A resumed update or restore no longer rolls back over the point its first
  run passed, such as migrations the previous release cannot read, or a
  restore that had begun writing data (#805). That point was known only to
  the process that passed it, so a migration run again on `--resume` that
  reported nothing let a later failure start the old release over the
  migrated database. Each step's journal record now carries it as
  `no_return`.

- An `update` or a `rollback --restore` stopped by ctrl-C, a SIGTERM or
  `--timeout` before its point of no return is now rolled back at once, as a
  failed one is, and exits 130: run it again (#813). Before, it stayed
  interrupted, and until somebody resumed it the release still serving ran
  over the configuration and secrets rendered for the other one. Past the
  point, once it has recorded the new release, or when it was itself a
  resume, it is left for `--resume`, as before. The update keeps a copy of
  each configuration file it replaces under the manager's `undo` directory,
  mode 0600, until it records the new release or is rolled back, so a run
  resumed after a crash that then fails puts back what the first run
  replaced, where the file still holds what that run wrote. Its render used
  to find the files already written and skip, leaving nothing to put back.

- A `morzer rollback` stopped by ctrl-C, a SIGTERM or `--timeout` before it
  records the older release is now rolled back at once, as a failed one is,
  and exits 130: run it again (#855). Before, it stayed interrupted, and the
  newer release ran over the older one's configuration and secrets until
  somebody ran something else. A rollback that fails or is stopped there now
  also renders the newer release's secrets again and, once the older
  release's services had begun to start, brings the newer release back up
  and waits for its health checks, exiting 12 if it does not come back. A
  failed one used to put back the pointer and the configuration alone,
  leaving the older release's services running over them without a secret
  only the newer release declares. Once it has recorded the older release,
  a stopped rollback is left as it is. A rollback that cannot decrypt the
  secrets now stops before it moves the pointer; it used to fail with the
  pointer on the older release and the newer one still running.

- An operation stopped by ctrl-C, a SIGTERM or `--timeout` whose rollback
  then does not complete, an `installation import` among them, now exits 12
  rather than 130 (#813). What it left needs a person, and a script reading
  130 as a clean cancellation would not look.

- `morzer restore` and `morzer rollback --restore` refuse a key that cannot
  decrypt the backup, the one `--identity` names or this machine's own,
  before anything stops, naming `--identity` (#815). Only the header of each
  encrypted component the restore reads is read. `morzer restore` refuses
  before anything stops another installation's backup without
  `--allow-cross-installation` too, and a backup holding no volumes under a
  release that declares no `restore` operation (#814). Each was refused only
  once the services had stopped, and the restore then needed a person.
- A restore, a `rollback --restore` or an update stopped by ctrl-C, a
  SIGTERM or `--timeout` once past its point of no return now holds back
  `apply`, `start`, the start at boot and every other command a crashed one
  holds back, until `--resume` finishes it or `status --clear-intervention`
  gives it up (#810). Before, the next converge ran over what it left: a
  half-restored database, or the newer release, still current, over the older
  data a return had put back. One stopped before that point holds nothing
  back.

- `Ctrl+P`, `?` and the mouse work on the console's setup screen, which now
  opens beside the installations (#790).

- In the console, a review whose plan keeps the running release to bring
  back on failure and takes no backup, as an update set to skip its backup
  does, said a backup is taken first. It now says what it keeps, as it does
  for a `rollback`.

- In the console, with a service's log open, moving to another service in the
  Services list shows that service's log, where it went on showing the first.

- `morzer logs` on Quadlet names the container on every line of a message
  that spans several, where the lines after the first had no prefix and read
  as nobody's.

- The console ends on a SIGTERM or SIGINT sent while it starts. One that
  arrived in its first moments was lost, and the console ran on until killed.

- Under `sudo`, the console drew in the nearest of 256 colours on a terminal
  that takes 24-bit colour, because `sudo` drops `COLORTERM`. It now asks the
  terminal, and draws in the palette's own colours when the terminal says it
  takes them.

- On Windows, a scheduled task whose trigger fired between the two renames of
  a `self-update` found no `morzer.exe`, failed to start and waited for its
  next trigger, a day later for a daily backup (#826). Once the swap is done,
  `self-update` now runs each installation's catch-up, as the start at boot
  does: each scheduled job that came due since its last run starts once. One
  it cannot start is a warning. `install.ps1` replacing a running manager
  leaves the same gap and says so in its help, with the command that catches
  up: `morzer --product <product> apply --startup`.

- `install.sh` and `install.ps1` take the lock `self-update` takes on the
  binary's folder before they change anything in it, and hold it through the
  `PATH` edit (#824). Two installs into one folder, or an install and a
  `self-update`, could overlap: on Windows one could remove the other's way
  back to the old `morzer.exe`. A run that finds the lock held refuses,
  naming the binary, and `self-update` says an install may be the holder.
  `install.sh` takes it with `flock`, or with `perl` on a Mac, which has no
  `flock` command, and refuses on a machine with neither.
  
- `version --check`, doctor's `manager.version`, the console's update and
  `self-update` without `--to` take the newest release that publishes an
  archive for this platform (#825). A release ships its macOS archive only
  once it has run on a Mac, and its Windows one only once it has run on
  Windows, so they named an upgrade the installer then refused, and
  `self-update` stopped at the download. Whether the running manager is
  still supported is still read against the newest release whatever it
  carries. A feed where no release carries this platform's archive now says
  so.

## [0.26.0] - 2026-12-14

Bare `morzer` at a terminal opens a redesigned console: six views of the
machine's installations, a `Ctrl+P` palette whose commands it reviews with
their own `--dry-run` before handing the terminal over, and a setup screen
for a machine with no installation yet. A machine mints an ML-DSA key beside
its minisign key, signs attestations, support archives and fleet rows with
both, and rotates both. The operation journal is bounded and archived, fleet
publishes and attestation prunes cost a fraction of what they did, and
`fleet forget` takes a gone machine's row off a target. A launchd
installation starts again after `morzer stop`.

Installation state moves to schema 31, so a 0.25 manager refuses a machine
0.26.0 has run on. Machines write fleet rows of schema 9 for an authority
that states it, and read schema 10, which a later release writes.
Attestations are predicate v5. Operators may notice:

- `morzer` with no command at an interactive terminal opens the console;
  `morzer --help` prints the help there. Pipes, units, CI and `--json` see
  no change.

- Where a signature is required and an ML-DSA release key is trusted, `init`
  and `update` refuse a release with no ML-DSA signature. A vendor's releases
  signed only with minisign install again once its ML-DSA key is removed with
  `release trust remove`.

### Added

- `init` mints an ML-DSA-65 signing key beside the machine's minisign key, at
  `/etc/<product>/signing/identity.mldsa65.key`, and records its public half
  as `signing.pq_key`.

- `doctor`'s `secrets.signing-identity-pq` checks the ML-DSA key against
  installation state. It names `installation rotate-signing-key` to a machine
  made before this release, which has none: `init --repair` records a key it
  finds and mints none.

- A runtime can name the tools its installations need with
  `runtimes.<name>.requirements.tools`, beside the release's
  `requirements.tools`, so a launchd installation is not refused a Docker that
  only the release's Compose runtime runs. Such a release declares
  `min_manager_version: "0.26.0"` (#697).

- A machine that holds an ML-DSA key signs each attestation with it beside
  minisign, as `op_<id>.json.sigs`, written after the statement and before its
  `.minisig`. `attest push` sends it, and both retention bounds remove it
  before its statement. `attest verify` checks it.

- `support bundle` writes the archive's `.sigs` beside its `.minisig` on such
  a machine, and `--json` names it in `signature_set_path`. `support inspect`
  checks it.

- For an authority whose document states fleet schema 9, such a machine
  writes its row in schema 9, with `signing_keys`, and a `.sigs` beside the
  row and beside its facts. An authority that states less, or nothing, gets
  schema 8 and no `.sigs`. `fleet ls` and `state facts` check them.

- A schema 9 fleet row lists each suite `sync.authority` pins in the `sync`
  block's `authority_keys`, by suite and key id and never the key. An
  authority that signs with ML-DSA beside minisign can find the machines that
  still check minisign alone (#774).

- `schemas/morzer-attestation-v5.json` ships beside the earlier schemas.

- `installation rotate-signing-key --abandon` ends a rotation that cannot
  finish, as when a key it staged is gone. Each new key that moved into place
  stays current; for a key that never moved, the old one is current again.

- `fleet ls` and the `state` commands read fleet rows of schema 10, which keep
  their keys in an `identity.json` beside the row and may state a `heartbeat`;
  such a row is stale only once older than its heartbeat too. Machines still
  write schema 9; a later release writes 10.

- `update.prune_releases`, off by default, ends every update that succeeds on
  a production machine by pruning releases past `retention.releases` and their
  images, as a dev-mode machine does. `doctor`'s `storage.releases-retained`
  says how many releases are past the count (#718).

- The operation journal stays bounded: it keeps each operation's last record
  and the newest finished facts runs `retention.operations` allows, `1000`
  unless set. Every other operation is kept, and so is any unfinished or
  needing attention (#719).

- The facts runs the journal drops move to its archive,
  `manager/operations-<YYYY-MM>.jsonl.zst`. `history --limit 0` lists them
  without their steps, and `history <id>` shows one whole. `installation
  remove` keeps the archive beside the removed journal, which an older
  manager's `remove` deletes (#720).

- `history`'s argument completes an archived operation's id once the typed
  prefix pins the month it was minted in to two at most, which `op_` and four
  characters of the id always do (#720).

- `installation remove` compresses the journal it keeps, to
  `operations-removed-<operation-id>.jsonl.zst`, which `zstd -dc` reads back:
  a bounded journal of about 1.8 MB is about 40 KB. An older manager's
  `remove` deletes these (#720).

- `config set retention.operations_archive=<months>` caps the journal's
  archive: as an operation lets the deployment lock go, the files of months
  more than that many before the current one are removed. Unset keeps all of
  it (#720).

- Only the attestations of the newest finished facts runs
  `retention.operations` keeps stay, and the newest that succeeded. The rest
  are removed after each facts run, here and from each backup target by name,
  without listing it; a target that refuses warns once a day (#721).

- `fleet forget <installation-id>` deletes a gone machine's fleet row from a
  target, then its signatures, facts and identity object. Without `--force`
  it refuses an installation on this machine or a record of one it cannot
  read, a row published within `--stale-after` (default 24h) and a row it
  cannot read (#726).

- A machine reads a desired-state document compressed with zstd before it was
  encrypted, held to 1 MiB once decompressed, and refuses one that does not
  decompress. `state publish` does not compress yet (#726).

### Changed

- `morzer` with no command opens the console at an interactive terminal, as
  `morzer tui` does. Anywhere else it prints its help and exits 0, and under
  `--json` it gives the usage error and exits 2, as before. Operators may
  notice: `morzer --help` is now the way to see the help at a terminal.

- The console shows six views, chosen with `1` to `6`, beside tabs previewing
  the selected installation. Its keys change: `[` and `]` move between tabs,
  `l` opens the logs, `d` runs `doctor`, `/` filters, `s` sorts, the mouse
  picks and scrolls, and `?` lists every key.

- The console's commands are in a `Ctrl+P` palette, beside the views and the
  reads it runs on request; `a` opens it on the commands, `:` jumps to a view
  or an installation by name, and `R` reviews a restart of the service under
  the cursor. Each command shows what it runs and, where the journal says, what
  it costs, and `Tab` copies it. Restoring the newest backup, restarting every
  service, `stop` and `start` are offered only to copy, the restore without
  `--force` or `--confirm`.

- The console's review shows the dry run as it prints typed, with each step's
  time from the last run, when the services will be down, and what keeps the
  run safe. Where the installation's state needs root the console does not
  have, the command it hands over starts with `sudo`. A line above the keys
  names the operation running on the machine, on every view.

- On a machine with no installation the console opens on setting one up, as
  `Ctrl+P` does elsewhere: `init`, or `installation import` from an export or
  a backup. It asks nothing secret, reviews the command's own `--dry-run`,
  hands it the terminal, and opens on the installation it made.

- The console's overview lists the secrets the release requires that have no
  value yet, and its palette offers `secret set` for each, to copy. An
  installation with no release offers `update <bundle>` and `restore`, to
  copy.

- `init` at a terminal asks whether to trust the signing key the release
  ships even when the flags answer every other question. Under `--yes`,
  `--json` or `--quiet`, or with no terminal, it trusts the key as before.

- The command line `init`'s questions print writes each value as
  `--flag=value`, and carries `--runtime` when one was given.

- Attestations are predicate v5, which adds `installation.signing_keys`, the
  machine's key of each suite. `previous_keys` names retired keys of every
  suite, where v4 named minisign's alone.
  
- `init --repair` keeps a signing key it replaces, of either suite, under
  `signing.previous_keys` with `reason: repair`: a minisign key whose file was
  lost, or a recorded key that the key file no longer holds. What it signed still
  verifies, as signed by a predecessor.

- `installation rotate-signing-key` rotates both keys, retiring them minisign's
  first, and gives a machine without an ML-DSA key its first. A failure moving
  the ML-DSA key stops with both new keys recorded, for `--resume` to finish;
  a fresh rotation is refused until it has.

- A rotation 0.25 stopped is finished by `installation rotate-signing-key
  --resume` as 0.25 planned it, rotating minisign's key alone.

- `installation import` mints both keys and retires both of the lost
  machine's.

- Installation state moves to schema 31 to record `signing.pq_key`, so a 0.25
  manager refuses a machine this release has run on.

- With `retention.attestations_remote` set, the prune reads a target once a
  tenth of the bound's statements were filed since it last did, or a day
  later, not every operation: 9 ms an operation at 100,000 statements instead
  of 895 ms. A target may hold that tenth past the bound (#721).

- On a target not marked prefix-only, the prune reads only the installation's
  prefix for the rest of the day once it found none of its statements flat
  there (#721).

- `backup.attestations-retained` warns once a target holds a tenth of the
  bound or more past it, not one statement (#721).

- `fleet publish` to an object store sends unchanged facts and their
  signatures once an hour, not on every publish: new facts, `--force` or a row
  it could not read still send them at once (#721).

- Backup retention, `backup list --remote` and `doctor` list a target's root
  once a week, not on every read, once a listing finds none of this
  installation's backups an older manager left there (#721).

- `installation remove` deletes the installation's fleet row and facts, with
  their signatures, from the targets it published them to, once the removal
  succeeds. A target whose credential cannot delete keeps them, with a
  warning (#726).

- Fleet rows, attestation statements and every `.sigs` file are written as
  compact JSON, about a tenth to a quarter smaller. Readers, 0.25's included,
  verify and read them as before (#726).

- `fleet publish` hashes the installed release again only when a file's size,
  time or mode changed, about 0.1 ms instead of 110 ms for 192 MiB of bundled
  images, and reads whether to refresh facts from the manifest alone.
  `doctor`, `update`, `rollback` and `release verify` still hash it all (#724).

- A git write pushes only the files its ref does not hold yet: unchanged
  facts are not sent again, about a third less per publish. A write that
  leaves no file deletes the ref, so a host protecting `refs/heads/fleet/**`
  must let the credential delete it (#726).

- Under launchd, `status` runs a running service's `tcp` and `http` checks,
  15 seconds at most in all, and shows `healthy` or `unhealthy` where it showed
  `unknown`. An unhealthy service counts as down, as under Compose (#737).

### Security

- Where a signature is required and an ML-DSA release key trusted, `init` and
  `update` refuse a release without an ML-DSA signature, which they installed
  on minisign's alone. A vendor's releases signed only with minisign install
  again once its ML-DSA key is removed with `release trust remove` (#776).

### Fixed

- `morzer start` on a launchd installation starts its services again. Before,
  it read the labels `morzer stop` had disabled as held by the operator,
  started nothing, and rolled back once its health checks timed out. A label
  you disabled yourself before the stop stays disabled (#775).

- A launchd or Quadlet installation whose release declared runtime options
  when it was created can be updated again. Neither runtime reads options, so
  the next `apply`, `update` or `rollback` clears the recorded ones, with a
  warning naming them. Before, every release was refused: one that kept the
  options failed validation, and one that dropped them was refused as a change
  to what the installation was created with (#764).

- `release verify` reads each selection of profiles an installation can make,
  not every profile at once, so two that never deploy together no longer
  refuse a release, and a defect only one selection has is refused.

- `release verify` accepts a secret whose `services` names a service only one
  of the release's runtimes defines, as each runtime restarts only the
  services it defines, and still refuses a service no runtime defines (#697).

- The prune `retention.attestations_remote` asks for holds the attestations
  lock for one removal request at a time, not for all of them, so another
  operation waits for one request at most (#701). A statement an operation
  resumed files again meanwhile keeps both its keys on the target (#710).

- The same prune asks an `s3://` target to remove up to 1,000 keys a request
  instead of one (#701).

- A statement an operation files again is no longer left on a target as its
  signature alone when another operation's remote prune runs meanwhile: the
  push now holds the attestations lock (#727).

- An operation that waited 30 seconds for the attestations lock in vain
  pushes its statement only once it holds the lock, or leaves it for
  `morzer attest push` with a warning (#727).

- A delete the target did not refuse, because it could not be reached, timed
  out or throttled the prune, no longer tells you to change the credential's
  policy; the warning says the next operation starts again from the oldest
  (#701).
  
- A Compose task run killed before or during its run no longer makes the
  next `apply` or `update` fail its start check and roll back over the
  container it left; `status`, `doctor` and the metrics no longer list that
  container as a service either (#700).

- `doctor`'s backup coverage check no longer warns about bind mounts morzer
  puts back itself: a file the release renders, the release's directory, and
  the rendered secrets. Any other bind mount still warns (#709).

- `doctor`'s `network.registry` no longer warns about a reachable registry
  when a release pins an image as `tag@digest`: it asks for the digest alone.
  Docker failed such a probe once the tag moved on, and Podman refused it
  outright (#711).

- A backup that captures volumes pulls the volume helper image first when it
  is missing, as an update does before its backup, so a helper that
  `docker image prune -a` removed no longer fails every scheduled backup
  until something runs `apply` (#712).

- Under Quadlet, a task or migration run still going after the morzer that
  started it was killed now keeps a `restore` off the volumes it holds, as
  under Compose. The unit copy such a run leaves behind no longer counts as a
  service, so it no longer fails the next start check (#704).

- A cold backup no longer copies a volume that a task or migration run still
  holds, under either runtime. It refuses and names the run, and no longer
  starts again a service you had stopped because the run was going. A Quadlet
  bundle file named like a run of another, `<file>-run-` and eight hex digits,
  is refused (#704).

- `exec` no longer takes a task or migration run still going for its service
  running, so it no longer sends a command to a stopped service's container.
  A settings change no longer restarts a service because its run is going,
  and `doctor` no longer judges a service's health by its run (#704).
- `attest push` no longer calls a statement already on a target that lacks its
  signature when the signature beside it cannot be looked at, a link to nothing
  included. It tries to send it, and the target's error says why it failed.
  `attest log` no longer lists such a statement as unsigned.

- A restore that writes volumes back pulls the volume helper image first when
  it is missing, before it stops the product, as a backup does (#712).

- `doctor`'s `network.registry` no longer says updates will fail until the
  registry answers: an update needs it only for an image it has to pull, and
  one that cannot pull stops, leaving the running release as it is (#711).

- An update that fetches a bundle removes what an update killed mid-fetch left
  in `manager/staging/fetch-*`, once nothing in it has changed for a day,
  often the bundle's size.
  `doctor`'s `storage.fetch-staging` names any left, with its size (#725).

- A restore that writes volumes back refuses before it stops the product when
  the volume helper image is still missing after its pull, naming the command
  that pulls it, and `--resume` asks again before it writes any. It used to
  stop the product, fail at its volumes and need manual intervention (#732).

- The settings reference no longer says an update prunes releases on every
  machine: only on a dev-mode machine, or with `update.prune_releases` (#718).

- A `logs --json` record, and a support bundle's log line, keeps its time when
  Docker Compose writes NUL bytes before it. The record used to have no `ts`,
  and its text started with the NULs and the time (#743).

- `installation remove` refuses an installation on a runtime this manager does
  not drive before it removes anything, whether or not its release can be
  read. It used to remove the units first and refuse at the take-down, or,
  with a release it could not read, take down a project of the same name
  through the runtime it does drive.

- A launchd installation refuses a release that sets `runtimes.launchd.options`
  and names each key, since the launchd runtime takes none. They used to be
  accepted and ignored.

- `task run --verbose` shows the last 10 lines of a failed task's stderr on
  Quadlet and launchd, which print nothing as it arrives. It used to show
  none of it.

- A task that runs out of time or is interrupted, on any runtime, shows the
  last 10 lines of its stderr, and `--output` and `--json` give what it
  printed until then. All of it used to be lost. Its `--json` `exit_code` is
  `null`, since it has none of its own.

- `doctor` on a Mac states three weaker guarantees it left unsaid, as the
  Platforms page says it does. A new check, `network.routing`, says no
  container can route the Mac's traffic, also when the release or the
  installation cannot be read. `system.units` says a job has no time limit and no order
  after the start at boot, and, while the engine is Docker Desktop, that
  nothing converges until a login. It says these and that no schedule is
  spread on every run, also when a job is wrong or `doctor` runs without
  root, where it used to say only what was wrong, and without `--verbose`,
  which every other passing check needs. A `doctor` that cannot tell
  which engine runs, without root or before `init`, says what Docker Desktop
  would mean.

- `init --repair` and `installation import` remove each boot step's unit and
  environment file that the release and profiles they leave in force no
  longer declare. Such a step used to stay and run at every boot, and the
  repair `doctor`'s `system.boot-steps` names for it did not clear it. They
  remove it once the units are installed, so one whose install fails removes
  none, and a unit they cannot remove is a warning, which `doctor` names, as
  it is for `config set`, which used to fail on it. Each step they stop gets
  as long as its release's limits allow, where all of them shared two
  minutes with the install.
- `installation describe` no longer writes the password of a notify target
  whose `url` carries one. The document keeps the URL and its username.

- On an installation whose secrets floor is `hybrid`, `doctor`'s
  `crypto.secrets` fails while any recipient is not a hybrid key, or while the
  sops probe failed, and warns while it cannot read the recipients or nothing
  probed sops. It used to report ok, and only warned for a mixed set.

- `restore`, `backup verify` and a backup fetched from a target refuse a
  component whose `encryption` is neither absent nor `age`, naming the
  component and the value. An uncompressed one used to be left out of the
  restore, or read as plaintext.

- An `installation import --force` that fails before it moves an identity
  aside leaves the installation it would have replaced as it found it: its
  record, state, channel marks and indexes, push record, secret state and the
  recipients' roles. It used to delete the record and the secret state,
  leaving no installation, or, when creating or moving the machine identity
  failed, leave them replaced. One stopped by a signal or its `--timeout` puts
  them back too, and still exits `130`; it used to leave them half replaced.
  When it fails at installing the units, it and `init --repair` also put back
  the boot steps' environment files, which they used to leave rewritten.

## [0.25.0] - 2026-12-11

An installation on X25519 keys can move its secret state to hybrid
post-quantum keys in one operation, and remove the old keys once a backup to
the new ones verifies. Vendors sign bundles and channel indexes with ML-DSA
keys beside minisign, an authority signs desired state with both, and a
machine can pin its authority's ML-DSA key. An ML-DSA signature beside a fleet
row, its facts, an attestation or a support archive is now checked, and the
manager's post-quantum root is replaced before it signed anything. A runtime
can name the platforms it runs on and declare that it keeps no data, so one
release can run as Compose services on Linux and as launchd services on a
Mac, and launchd services' logs are rotated.

Installation state moves to schema 30, so a 0.24 manager refuses a machine
0.25.0 has run on. Machines still write fleet rows of schema 8 and now read
schema 9, which they write from the next release, and a fleet roster of schema
2, which a 0.24 reader refuses. Operators may notice:

- A hybrid installation's fleet row now carries its machine key whole, so it
  takes desired state. A machine whose authority reads schema 7 writes 8 for
  it, which that authority refuses until it is updated.

- Once `sync.authority` pins the authority's ML-DSA key, a desired-state
  document without a valid signature by that key is refused as
  `bad-signature`, before it is decrypted.

- A roster entry that names an installation's ML-DSA key makes `fleet ls` and
  the `state` commands refuse that installation's rows and facts not signed
  by it.

- `attest verify` and `support inspect` refuse a statement or archive whose
  `.sigs` is malformed or verified by no key of its suite, whatever minisign
  says. `support inspect --key` is given once per suite, minisign's among
  them.

- `installation import --force` no longer replaces an installation migrated
  to hybrid keys with an export taken before the migration; that takes
  `--lower-floor secrets`.

- `release build` and `release pack` refuse a bundle `release sign` signed,
  as they refuse one carrying `SHA256SUMS.minisig`, and `--force` removes
  both signatures and `PQSUMS`.

- 0.25.0 replaces the post-quantum root 0.24.0 compiled in, whose seed was
  lost before it signed anything. The new root's fingerprint is
  `cddf7fd67c763fcf7c56ba98f4d8282ae69f116b407b09e92db13afa3c870551`, and the
  one in 0.24.0's release notes no longer applies.

- 0.25.0 carries no `SHA256SUMS.sigs`, so a 0.24.0 manager updates to it.
  Each release from 0.26.0 on carries one by the new root, which 0.24.0
  refuses, so a machine on 0.24.0 updates to 0.25.0 first:
  `self-update --to 0.25.0` once a later release is out.

- A release naming `runtimes.<name>.runs_on` or declaring
  `runtimes.<name>.backup.data: none` declares
  `min_manager_version: "0.25.0"`.

- Backup and restore hooks are still told the backup's variables under an
  installation's own name, which 0.23.0 deprecated.

### Added

- `secret recipients migrate --to hybrid` moves an existing installation's
  secret state to hybrid post-quantum keys in one operation: a new machine key,
  new recovery and operator keys, and the state re-encrypted to them. Each
  recovery key is proved first by a challenge decrypted offline, the old
  identity and state are kept as `.previous`, and a backup to the new keys
  follows. A copy of the old state, an old backup or an old export stays
  readable by the old keys, and the summary lists the secrets to rotate.
  Installation state moves to schema 30 to record the kind as
  `crypto.secrets.mode`, so a 0.24 manager refuses a machine this release has
  run on.

- An installation export names each recipient's suite, `age-x25519` or
  `age-mlkem768x25519`, for whoever reads the file. Import still reads each
  key's suite from the key.

- `installation import --lower-floor secrets` lets an export taken before a
  migration to hybrid keys replace the migrated installation, which `--force`
  alone now refuses. A machine identity of another suite is moved aside, kept
  `0400` as `<identity>.lowered-<time>`, and reported by `doctor`'s
  `secrets.identity-aside` until removed; `--dry-run` names the move. The
  lowering is journaled and attested.

- `secret recipients migrate --finish` removes the old identity and state a
  migration kept, once the newest backup taken since the migration that
  carries the installation export verifies.
  `doctor`'s `secrets.migration` fails while a migration is stopped partway,
  warns while the old files remain, and counts the retained backups that
  predate the migration, which the new keys do not open.

- A runtime may name the platforms it runs on for a release, with
  `runtimes.<name>.runs_on`. `init` counts the declared runtimes that run on
  the machine's platform: it takes one, refuses none, and asks for
  `--runtime` with two or more. A release can then run as Compose services on
  Linux and as launchd services on a Mac with no `--runtime` on either. The
  count is by platform alone, so root and a user are asked the same. `update`,
  `sync`, `apply` and `init --repair` refuse a release that narrows the
  installation's runtime away from its platform. The key needs
  `min_manager_version` 0.25.0 (#656).

- A runtime may declare that its installations keep no data, with
  `runtimes.<name>.backup.data: none`, while the release's other runtimes
  keep theirs. Such an installation runs no `backup`, `restore` or `migrate`
  operation, expects no off-machine backups and meets no schema gate, and
  `release verify` refuses a named volume only in its files. A release can
  then keep a Compose volume beside launchd services. The key needs
  `min_manager_version` 0.25.0 (#656).

- Under the launchd runtime, a service's log no longer grows without bound. An
  hourly job, `dev.morzer.<installation>-logs`, runs the new `morzer logs
  --rotate`, which copies a log past 10 MB aside and empties it in place,
  keeping five copies. The service keeps running; the lines it writes while
  the copy is made are lost.

- `release sign` signs a built bundle with a vendor's ML-DSA key, writing
  `PQSUMS` and `PQSUMS.sigs` and listing both in `SHA256SUMS`, and signs that
  with minisign when given the key. A manager before 0.24 checks the bundle as
  before. Without the minisign key, a bundle already carrying
  `SHA256SUMS.minisig` is refused.

- `release key generate` writes a new ML-DSA-65 signing key, `0400`, and
  prints the public key users trust with `release trust add`.

- `release index` takes `--key` again for an ML-DSA key, and then publishes
  `index.json.sigs` beside the index, which a manager from 0.24 checks.

- A fleet roster of schema 2 lists an installation's keys, one per suite,
  under `keys`. `fleet ls` and the `state` commands judge the ML-DSA
  signatures beside a row and its facts against them, and refuse a row or
  facts not signed by each. Schema 1 is still read; 0.24 refuses schema 2.

- Fleet rows of schema 9 are read, with `signing_keys`, the machine's public
  keys one per suite, which a machine writes from the next release. An
  authority states schema 9 in its desired-state documents; machines on this
  release still write 8.

- `attest verify` and `support inspect` check the post-quantum signature file
  `<file>.sigs` beside a statement or archive against the keys its minisign
  signature is checked with. A malformed one, or one no key of its suite
  verifies, refuses it whatever minisign says; `--json` gives the reason as
  `signature_set_refused`.

- `support inspect --key` is given once per suite, the minisign key among
  them, and `attest verify` reads attestation predicate v5, which the next
  release writes.

- `sync.authority` takes the authority's ML-DSA-65 key beside its minisign
  key, comma-separated. With one pinned, a desired-state document without a
  valid signature by it in the `.sigs` beside it is refused as
  `bad-signature`, before it is decrypted. Schema 30 records the list.

- `state key generate` also writes an ML-DSA-65 key at `<path>.mldsa65`, and
  makes only the missing key when one exists. `state publish --key <path>`
  signs with both when `<path>.mldsa65` is there, and a machine on 0.23 or
  0.24 reads the document as before.

### Changed

- `fleet ls` reads the signature set beside a row the roster's key verified,
  where 0.24 only noted it, and a set that is not a signature file makes the
  row `unverifiable`.

- Adding a hybrid key to an X25519 set with `secret recipients add` is still
  refused, and the refusal now names `secret recipients migrate --to hybrid`,
  which moves the whole set.

- A hybrid installation's fleet row carries its machine key whole, so it takes
  desired state. The key needs fleet schema 8: a machine whose authority reads
  7 writes 8 for it, which that authority refuses until it is updated, and
  `doctor`'s `sync.fleet-schema` and `sync status` name `age_recipient` as why.

- `release build` and `release pack` refuse a bundle carrying `PQSUMS.sigs`,
  as they refuse one carrying `SHA256SUMS.minisig`, since a new checksum list
  would leave `PQSUMS` disagreeing with it. `--force` removes both signatures
  and `PQSUMS`.

### Security

- The manager's post-quantum root is replaced; the one 0.24.0 compiled in
  signed nothing. Each release from 0.26.0 on carries `SHA256SUMS.sigs`, an
  ML-DSA-87 signature over `SHA256SUMS` by the new root, made offline, which
  `self-update` checks against the compiled-in root; none is required.

### Fixed

- On a Mac, `apply` renders secrets under `/var/run`. It read the
  members of `/var/run`'s group, daemon, as `rootNo such key: NestedGroups`,
  because it joined `dscl`'s output and errors with no newline between them, and
  it refused a directory that a non-root account could write.

- Under launchd on a Mac, `doctor` no longer fails `runtime.cli` when root has
  neither Docker Desktop nor a `docker` CLI on its `PATH`: no service needs
  one, so it no longer checks for one. `runtime.cli` and
  `runtime.engine-version` are Compose's checks.

- An export written by a newer manager is refused as one, exit `9`, with the
  hint to upgrade the manager. It was reported as an invalid manifest, which
  read as a damaged file.

- A manifest that writes a key as `null`, such as `runtimes.<name>.backup:
  null` or `tasks: null`, is now held to that key's `min_manager_version`. It
  passed below it, so the release claimed a manager that refuses the key as
  unknown (#673). A secret schema that writes a secret's `owner` or `env` as
  `null` is held to the floor the same way.

- An operation stopped after its last step finished, but before the operation
  itself was recorded as finished, can now be closed with `--resume`. The
  resume runs no step again unless that step is safe to repeat, and records the
  operation as succeeded. Before, `--resume` refused it as "cannot be resumed
  safely", a fresh run refused it as unfinished, and only
  `morzer status --clear-intervention` got past it (#671).

- Verifying a backup now stops when the operation is cancelled or reaches
  its `--timeout`, rather than hashing the rest of the backup with the
  deployment lock held. This covers `backup verify`, the verification after
  `backup` and before `update`, and `secret recipients migrate --finish`. The
  operation is reported as interrupted, not as a failed backup (#672).

## [0.24.0] - 2026-12-09

A Mac can run a release's native programs as launchd services, with no
container. A new installation can start its secret state on hybrid
post-quantum age keys, every reader of an age key takes one, and a set of
recipients holds keys of one suite. ML-DSA signatures are read beside
minisign's, and the manager carries a post-quantum root for its own releases;
nothing writes or requires either yet. `doctor` says what protects each
purpose. Templates and hooks can tell the platform, architecture and runtime
they run on, and files and configuration entries can name their platforms. A
publish can bound how often it refreshes facts, each backup target can keep a
bounded number of attestations, and the journal is read once per command.

Installation state moves to schema 29, so a 0.23 manager refuses a machine
0.24.0 has run on, and the fleet row moves to schema 8, which a machine whose
authority reads 7 does not write. Schema 8 also reads an `age_recipient` up to
1,959 bytes, a hybrid post-quantum key's length, where 7 cut it at 300.
Operators may notice:

- A hybrid installation leaves its machine key out of its fleet row, so it
  takes no desired state until a later release writes the key whole.

- A secret state whose recipients mix X25519 and hybrid keys, which only a
  hand edit makes, is refused on every write until it holds one suite, and
  `doctor`'s `crypto.secrets` warns of it.

- `release verify` and the commands that bless a bundle refuse an undeclared
  `<PRODUCT>_IMAGE_` or `<PRODUCT>_PARAM_` variable in a service another
  `extends`, and in the values a static env file interpolates.

- `sync.authority`, a roster entry and `support inspect --key` take a
  minisign key only, and `release trust remove` keeps the last minisign key
  while a signature is required.

- A release reading `.Host`, `.Installation.Runtime` or the platform and
  runtime variables, naming `platforms`, declaring `launchd`,
  `published.refresh_every` or `age-hybrid-key` declares
  `min_manager_version: "0.24.0"`. A release declaring 0.24.0 or later is
  refused a runtime that runs on none of its platforms.

- Backup and restore hooks are still told the backup's variables under an
  installation's own name, which 0.23.0 deprecated.

- Building from source needs Go 1.27 or newer.

### Added

- **A bound on how often a publish refreshes a release's facts.**
  `published.refresh_every: <duration>`, beside `refresh: publish`, has a
  `fleet publish` run the facts task only once the facts the machine keeps
  are older than the bound, counted from the last run that printed them,
  changed or not. The rows between carry the facts kept. With `1h` and a
  publish a minute, publishes run at most 24 facts operations a day, not
  1,440, each journalled and attested, beside the run after each operation.
  A run that fails records why, so the next publish runs it again; one
  interrupted, or giving way to another operation, records nothing, and the
  facts kept stand until the bound passes or an operation runs the task.
  Absent, every publish runs the task, as before. A release declaring it
  needs a manager of at least 0.24.0 (#647).

- **A bound on the attestations each backup target keeps.**
  `config set retention.attestations_remote=<n>` keeps this installation's
  newest `n` statements on each target, with the newest that succeeded and
  everything newer; after each operation the rest leave every target the
  machine could list, oldest first, each signature before its statement. On a
  target not marked prefix-only that includes the statements an older manager
  pushed directly below `attestations/`, where this machine's journal or
  directory names them; nothing another installation pushed is touched. A
  statement older than what a target keeps is not sent there again, and no
  longer keeps `retention.attestations` from removing it here; `attest push`
  says how many it left. The machine's example policy grants `s3:DeleteObject`
  on the installation's attestation prefix for it. A target that refuses a
  delete gets one warning per operation and the operation succeeds.
  `doctor`'s new `backup.attestations-retained` says how many statements each
  target holds and how many the next operation would remove. The first
  operation after the bound is set removes everything past it at once, unless
  the target refuses a delete: it then stops at that statement, and the next
  operation starts again from the oldest. Unset, nothing is removed from a
  target, as before.

- **The fleet row reports both attestation bounds.** The `backup` block gains
  `attestations`, with `kept` and `kept_remote`, each a count or `null` when
  unset, so an authority can find the machines whose statements pile up. A
  machine whose authority's documents say it reads schema 7 leaves it out.

- **Templates, runtime files and hooks can tell where they run.** A
  configuration template reads `.Host.Platform` (`linux` or `darwin`),
  `.Host.Architecture` (`amd64` or `arm64`) and `.Installation.Runtime`
  (`compose` or `quadlet`). A Compose file or a Quadlet unit reads
  `<PRODUCT>_PLATFORM` and `<PRODUCT>_ARCHITECTURE`. Hooks, backup and restore
  hooks, preflight and command checks, and boot steps get those two and
  `<PRODUCT>_RUNTIME`. A container gets none of them. A release reading any of
  them declares `compatibility.min_manager_version: "0.24.0"`. Loading refuses
  a template that reads `.Host` or `.Installation.Runtime` without it, wherever
  in the template it is read. `release verify`, `build`, `pack`, `push` and
  `archive` refuse a runtime file that reads either variable without it, and
  warn about files they could not follow. A boot step's environment file gains
  the three at its next rewrite.

- **A runtime file or a configuration entry can name the platforms it is
  for.** A `files` entry, a runtime's or a profile's, is a path or
  `{file: …, platforms: […]}`, and a `configuration` entry takes `platforms`.
  A host leaves out what does not name its platform: a Mac stops starting a
  Linux-only service, and removes it from an installation moved from Linux.
  Two entries may write one target for different platforms. Loading refuses a
  platform left with no file, two entries one platform would both render, and
  either key without `compatibility.min_manager_version: "0.24.0"`. `release
  verify` judges each platform's files apart, naming the platform of each
  problem, and `--render-check` renders an entry only for its platforms.
  `release show --json` still prints a plain file as a string.

- **Post-quantum signatures, read beside minisign's.** A bundle may carry
  `PQSUMS`, in `SHA256SUMS`'s format, and `PQSUMS.sigs`, ML-DSA signatures over
  it; `SHA256SUMS` lists both, so an older manager checksums them and reads
  neither. Each list is checked against the files, and the two must name the
  same files with the same digests. An installation trusts an ML-DSA key as
  `mldsa65:<base64>` or `mldsa87:<base64>`, with `release trust add` or
  `--signing-key`. A channel index may carry the same kind of set as a third
  layer, `application/vnd.morzer.channel.index.v1.sigs`. `self-update` fetches
  a release's `SHA256SUMS.sigs` and reads it, and `--from` reads one in the
  directory. `release verify` reports what it found for each suite, as a
  `signatures` line and field, and `attest verify`, `fleet ls` and
  `support inspect` report a set beside what they read. Nothing writes these
  files yet, a required signature is still a minisign one, and a missing set
  changes nothing.

- **A post-quantum root for the manager's own releases.** The manager carries
  an ML-DSA-87 key, `morzer.mldsa87.pub`, compiled in beside `morzer.pub`.
  `self-update` checks a release's `SHA256SUMS.sigs` against it and refuses one
  carrying ML-DSA-87 signatures none of which verify; a release without the
  file, or without such a signature in it, installs as before, since nothing
  requires one yet. `morzer version` prints the root's
  fingerprint as `pq root`, and `version --json` lists it as `manager_roots`.
  `SECURITY.md`, the installation page and each release's notes publish the
  same fingerprint to compare it with.

- **Hybrid post-quantum age keys are read wherever an age key is.** A
  recipient, a fleet row's `age_recipient` and the machine identity may be
  age's `age1pq1…` key as well as an X25519 `age1…`. The row leaves a hybrid
  machine key out rather than cut it, so a hybrid installation takes no desired
  state yet.

- **A new installation can start on hybrid post-quantum keys.** `init --suite
  hybrid` mints a hybrid machine key and takes a hybrid recovery key, which
  `secret recipients generate-recovery-key --suite hybrid` makes; `--json`
  names a key's `suite`. X25519 stays the default, and a recovery key of the
  other kind than the machine's is refused, as before, never taken as a choice
  of kind. A hybrid `init` is refused, exit 9, before anything is created, on
  a host whose sops does not round-trip a hybrid key.

- **The `age-hybrid-key` secret generator**, a hybrid age identity for a
  product that does its own encryption. `age-key` stays X25519. A secret
  schema using it needs `compatibility.min_manager_version` 0.24.0.

- **A set of age recipients holds keys of one suite.** sops encrypts to both,
  and then the X25519 keys alone open the file, so each write of the secret
  state, a backup, a support bundle or a desired-state document refuses a mixed
  set before any work, as `init` refuses a recovery key of the other suite.

- **`doctor` probes sops with a hybrid key.** `secrets.sops-hybrid` round-trips
  a two-value document through a throwaway hybrid identity in a private
  temporary directory, and warns naming the step that failed. `tools.sops`
  warns below sops 3.13.3, the version hybrid keys are tested with.

- **`doctor` says what protects each purpose.** Five checks under `crypto`,
  `crypto.secrets`, `crypto.release`, `crypto.manager`, `crypto.machine` and
  `crypto.authority`, give each purpose's mode, the keys found and their
  suites, and what verified them; `crypto.secrets` adds whether a recovery is
  proved. Every purpose reads `compatible`, which requires nothing, so
  `unknown` there is no problem. `crypto.secrets` warns while the secret
  state's recipients are of more than one suite. The checks read local state
  alone and the console's `doctor` shows them. `doctor --json` gains these five
  results, and the scheduled run's metrics a series for each.

- **A release can declare the `launchd` runtime**, whose services are native
  programs that macOS's service manager runs, with no container. Its files
  are `services:` maps naming each service's program, from a native payload
  or from the release, with its arguments, environment, user, dependencies,
  restart policy and `http` or `tcp` checks. `release verify` and the
  commands that bless a bundle read them as a deployment would, and refuse
  one without `backup.data: none`, with an `env` secret, below
  `min_manager_version` 0.24.0, or made for no platform `launchd` runs on.
  `release verify` also reads each payload's index, from the bundle or its
  registry, and refuses one that marks no native payload for a platform and
  architecture the release runs `launchd` on.

- **A manager on a Mac runs the `launchd` runtime.** Each service is a
  LaunchDaemon running its program as the user it names, from a payload
  pulled or unpacked into the installation's store, or from a copy of a
  release file keyed by its digest, so a prune takes nothing a service runs.
  `apply` restarts only a service whose definition changed, waits on each
  service's checks in dependency order, and leaves a label the operator
  disabled as it is. `stop` disables and boots out each service, `start`
  loads it again, a task runs as a job of its own, and `status`, `logs`,
  `stats` and `config diff` read the services. `logs` refuses `--since` and
  `--json`, since launchd keeps no time with a line, and `exec` is refused.
  `apply` refuses a release that keeps data on a runtime that cannot keep
  it, and `release prune` collects the payloads and copies nothing needs.
  `doctor` gains `launchd.identities`, `launchd.programs` and
  `launchd.held`. `apply` creates a service's missing user or group when
  its name begins with an underscore, hidden and below id 500, and
  `installation remove` deletes it once no installation on the Mac names
  it. A service reads a secret whose `owner` it runs as through a secrets
  directory at `0711`. A service's log is not rotated yet.

### Changed

- Building from source needs Go 1.27 or newer, for the standard library's
  ML-DSA, which verifies post-quantum release signatures.

- `installation import` judges the keys an export names, in its recipient list
  and its secret state's header, before it creates anything. It mints the new
  machine key in their kind, so a hybrid export or backup imports onto a
  hybrid key, once the host's sops is checked to round-trip one, or is refused,
  exit 9. A mixed one, and an export onto a machine whose identity is of the
  other kind, are refused.

- `secret recipients list` shows a hybrid key by its first 12 and last 6
  characters; `--json` carries it whole, as do messages that print a key for
  copying.

- `release verify --render-check` renders each template once for every
  runtime, platform and architecture a manager runs the release on, with the
  profiles that runtime deploys there. It skips `darwin/amd64` and `quadlet` on
  `darwin`, and names in each failure where it happened. A release that leaves
  nothing to render fails the check.

- A release declaring `min_manager_version` 0.24.0 or later is refused a
  runtime that runs on none of its `requirements.platforms`, such as `quadlet`
  in a release made for `darwin` alone. One declaring less has that runtime's
  files judged on every platform it runs on, as before.

- `release verify` and the commands that bless a bundle check the variables of
  a service another `extends`, and those a static env file's values
  interpolate, unless its entry says `format: raw`. An undeclared
  `<PRODUCT>_IMAGE_` or `<PRODUCT>_PARAM_` variable there is now refused, as it
  is in a Compose file.

- A minisign key can be written `minisign-ed25519:<line>` wherever a key is
  accepted, and is stored as the bare line. `release trust remove` keeps the
  last minisign key, not the last key, while a signature is required, and
  `init` refuses a required signature given only ML-DSA keys.
  `sync.authority`, a roster entry and `support inspect --key` take a minisign
  key only.

### Security

- A private age key given where a recipient belongs, to `config set
  sync.recipient`, as `init`'s recovery recipient or as a recipient of `state
  publish`, is refused with "that is an age private key, not a recipient",
  and the error quotes none of it. That holds for a key pasted with the rest
  of its file, or still inside the quotes it was copied from. It used to repeat
  the whole key to the terminal and to any log that kept the error.

- A bundle's `SHA256SUMS` is read no further than 4 MiB before anything has
  vouched for it, and `release build` refuses to write a longer one. `attest
  verify` reads a statement no further than 1 MiB: `--path` reads whatever
  directory an auditor was handed. Either was read whole before.

### Fixed

- Reading the operation journal decodes each operation's first and latest
  lines alone, and a command that reads it again reads only what was appended
  since. On a journal of 8,000 operations, about 90 MB, a read took 516 ms of
  one core and takes 125 ms, and the second and third reads a `fleet publish`
  makes take 5 ms each rather than 516 again. Its time still grows with the
  operations the machine has run (#646).

- A `tcp` health check whose `address` names no port, such as `localhost`, is
  refused when the manifest is loaded. Its connection could never be made, so
  the check failed on every attempt.

- A release whose `configuration` declares one target twice, spelled the same
  way both times, is refused before anything is written, as two spellings of
  one file already were. The second template used to replace the first
  without a word, so the file held whichever came last. A dry run's plan,
  `config diff`, `doctor`'s drift check and the support bundle say so rather
  than show one of the two renders as the file.

- A `release build` or `release pack` refused by the checks after it writes
  `SHA256SUMS` puts the tree back as it found it: the checksum list it found,
  or none, and with `--version` the manifest and `VERSION` it found. The tree
  used to keep the new list and the stamped version, so it looked built and
  `minisign` signed it without complaint. (#619)

- `fleet ls` and `state ls` no longer report a machine's facts as a row that
  could not be read. The facts and their signature sit beside the row, and
  every fleet with a machine that publishes facts reported a problem for each
  one and exited non-zero; they are now left to `state facts`. A `facts.age`
  anywhere else under `fleet/` is still reported.

- A boot step with `on_failure: hold-services` keeps the services down when it
  fails at boot. The engine starts a service it restarts on its own, such as
  one with `restart: unless-stopped`, before the step runs, so the hold left it
  up; the boot job now stops the installation's services before it exits 12,
  without recording a stop, and exits 12 naming both if they cannot be
  stopped. The hold's remedies end with `systemctl restart
  <installation>.service`, which brings the services up and clears the boot
  job's failure, where `morzer apply` left it failed (#611).

- Under Compose, what acts on containers that already exist no longer needs a
  service's env file, which is gone after a reboot until an apply renders it:
  `morzer stop`, `status`, `stats`, `logs` and `exec`, with or without `-i`,
  `installation remove`, restore's take-down and the boot job's hold. Compose
  5.7 ignores a missing file for these commands; an older Compose may load it
  and fail, so each missing one is now passed as `/dev/null` to every `stop`,
  `down`, `start`, `restart`, `ps`, `logs` and `exec`. Creating a container
  still fails on a missing file, so a service never starts without its secrets
  (#616).

- Removing a unit, by `installation remove` or by any change that takes one
  away, no longer leaves one that had failed loaded as `not-found failed` until
  the next reboot. One systemd will not reset is named, with the command that
  unloads it, once the rest is removed (#611).

- `doctor`'s remedy for an initrd that brings up the network keeps Ubuntu's
  initrd generic, as it ships. The `dracut -f` it named rebuilt it for that
  host alone, without the modules for LVM, encrypted disks or software RAID
  (#611).

- The authoring guide says systemd-networkd deletes the `ip rule`s a
  `before-network` step adds when it starts, and which drop-in keeps them
  (#611).

- `state publish`, refusing a fleet row without an `age_recipient`, no longer
  says the machine's manager is older than desired state when its row says it
  reads it. It names the two causes, a hybrid machine key or one its secret
  store could not read, and `morzer doctor` on that machine.


## [0.23.0] - 2026-12-06

A release can run boot steps, commands of its own that the host's systemd runs
at every boot before the network or before the services, and a step can hold
the services down while it has failed. A backup is stored compressed, a
restore checks that what it stages fits before it stops anything and runs the
release's migrations before the services start, and `backup inspect` shows
what each component holds. Each installation's attestations go under a prefix
of their own on a target, a machine writes its fleet row in the schema its
authority reads, and backup and restore hooks are given the release's
parameters. `status` names the operation that ran last, a resumed one
included, the journal is read once per command, and a facts run killed
mid-run no longer holds back the operations after it.

Installation state moves to schema 28, so a 0.22 manager refuses a machine
0.23.0 has run on, and the backup manifest moves to schema 5, so 0.22 and
earlier refuse a backup 0.23.0 takes, on `restore` and `backup verify`, and
leave it out of `backup list`. Operators may notice:

- A restore interrupted under 0.22 or earlier is not resumed by this release:
  start it again without `--resume`.

- On a target marked prefix-only, attestations are read only under
  `attestations/<product>/<installation-id>/`. Add that prefix to the machine
  credential's `List`, then run `morzer attest push` once; until then `doctor`
  warns.

- A stored backup component is named `.tar.zst.age`, and reading one by hand
  needs `zstd -d` after `age --decrypt`. `doctor`'s `backup.growth` asks
  whether the next backup fits by its size before compression, plus one more
  copy of its largest component, so it may warn where it did not.

- `config list` prints its table alone, and the paragraph for each parameter
  needs `config list --describe`. `backup list` gains a last column,
  `logical`, and `--json` gains `logical_size`; no other column moves.

- Under `--verbose` or `--json`, a dry run's log line carries `dry_run`,
  `plan_run` and `plan_skip`, a check's `check_id` and `check_status`, and
  `doctor.finished` the checks that warn or fail, where a bare `plan` or
  `check` line was written.

- A release that declares a boot step, or whose backup or restore hook reads
  the release's parameters or `OPERATION_ID`, declares
  `min_manager_version: "0.23.0"`.

- A backup or restore hook of an installation `init --product` named other
  than its release is told the backup's variables under the release's name as
  well. The installation's names are deprecated: 0.23 keeps them, and a
  release from 0.24.0 on may drop them.

- `restore --component volumes` no longer runs the release's restore hook,
  and a restore runs the release's migrations before it starts the services.

- `installation import` refuses an installation id that is not safe as one
  path segment. One imported before keeps working, and `doctor` warns of it.

- `morzer stop` rewrites the product's units as `apply` does, and the units
  that run operations set `OOMScoreAdjust=-500` from the next `apply` or
  `start`.

### Added

- **A release can run boot steps: commands of its own at a named stage of
  every boot of a Linux host.** A manifest's new `boot` list names each step's
  command from the bundle, its stage, `before-network` or `before-services`,
  and optionally the profiles and platforms it is for and a timeout of at most
  `2m`. Each becomes a unit of the system's systemd,
  `<installation>.boot-<step>.service`, which `apply`, `update`, `rollback`
  and a profile change write and take away with the applied release, and
  `installation remove` takes with the installation. A step runs as root under
  the hook ABI less what has no meaning at boot, with `PHASE` `boot` and a new
  `BOOT_STAGE`, and is told no secret. A failure is logged and boot goes on.
  Writing a step never runs it: `update` says which steps run from the next
  boot, and `release show`, `release diff` and `update --dry-run` list them.
  `stop` keeps them from running at boot until `start`. A user installation,
  every Podman one among them, refuses a release whose profiles would install
  one. `before-network` runs before the host's own network stack configures an
  interface; one the initrd brings up is already up, as on Ubuntu 26.04's
  cloud images, and the authoring guide says how to turn that off, and
  `doctor` warns of it. A step may declare an `undo`, which systemd runs when
  its unit stops: after a failed run, when a step is taken away or `stop`
  keeps the product down, and, for a `before-services` step, at shutdown; an
  `undo` that fails when the manager stops the unit is reported. A
  `before-services` step with `on_failure: hold-services` keeps the services
  down while it has failed at this boot: the boot job exits 12 naming it, and
  `apply`, `start`, `update`, `rollback` and `restart` refuse until its unit
  is restarted or reset. `doctor`'s new `system.boot-steps` checks each step's
  unit and state, and fails while one holds the services. A release declaring
  a step needs `min_manager_version` 0.23.0 (RFC 0075, #545).

- **The contract for a native payload, for image publishers.** A manifest in
  an image index is a program to run without a container only when it carries
  `dev.morzer.payload: native`, on the manifest and on its entry in the index.
  Its layers are gzip tar holding regular files and directories alone: no
  links, whiteouts or device nodes, and no path two layers both write as a
  file. The authoring guide's Native payloads page says how to set both marks
  with buildx. No released manager pulls a native payload yet: the manager
  reads the marker once the launchd runtime lands (RFC 0074, #532).

- **`morzer backup inspect [backup-id]` shows what each component of a backup
  holds**: its size as stored and before compression, how it was compressed,
  and for a volume which one and how consistent the copy is, then what the
  backup did not capture and why. It reads only the manifest, so it needs no
  key, and `--json` prints the manifest. `backup list` gains a last column,
  `logical`, each backup's size before compression, empty for a backup taken
  before compression; no other column moves. `backup list --json` gains
  `logical_size` beside `size`, and the line after `backup` reads `created
  (3.7MiB, 177.2MiB before compression)` (RFC 0081).

### Changed

- **Each installation's attestations go under a prefix of their own on a
  target**, `attestations/<product>/<installation-id>/`, the shape backups,
  desired state and fleet rows have. So the machine's credential can be
  limited to it: the example policy on the objects-on-a-target page now lists
  and writes that prefix alone, and no longer lets a machine overwrite another
  installation's statement. Statements a manager of 0.22.0 or older pushed
  directly below `attestations/` are still read on a target not marked
  prefix-only, so the upgrade sends nothing again there. A prefix-only target
  is read only under the installation's prefix: add
  `attestations/<product>/<installation-id>` to its credential's `List`, then
  run `morzer attest push` once to copy the statements the machine holds under
  it. Until then `doctor` warns, and names the line to add when the listing is
  refused. Nothing is moved or removed from a target (RFC 0082, #567).

- **A machine writes its fleet row in the schema its authority reads.** `state
  publish` states in each document the newest fleet row schema its manager
  reads, as `fleet_schema`, and a machine that applied one writes its row in
  that schema while nothing in the row needs a newer one. So an authority whose
  manager is older than a machine's keeps reading that machine's row and
  publishing to it, until the machine uses a field the authority's schema
  lacks; then the machine writes its newest schema, and `sync status` and
  `doctor`'s `sync.fleet-schema` name the field. The field goes only to a
  machine whose row shows a manager later than 0.22.0, since 0.22.0 and before
  refuse a document carrying it whole. A machine writes no schema older than 6.
  Installation state moves to schema 28 to keep the schema stated, so a 0.22
  manager refuses a machine this release has run on (#551).

- **The prune `retention.attestations` asks for reads only the statements it
  has not read.** It used to read every statement this machine keeps after
  each operation, to find the oldest. It now keeps each statement's place in
  `/var/lib/<product>/manager/attestation-order.json`, and reads a statement
  again only when its size or modification time changed. At 3,000 statements
  an operation's prune takes about a fifth of the time it did. The order is
  unchanged: when each operation started, then its id (#576).

- **A task or a migration runs fewer `docker compose` processes.** Each one
  takes 40 MiB or more, and a facts task runs before every hourly fleet
  publish. A run of a service the configuration starts no longer reads the
  configuration twice more after it ends, since it can have left no job to
  remove: a task on such a service runs docker 5 times instead of 7. A run
  of a service behind a profile no longer reads the whole configuration
  again, and one that re-creates a lost image mount reads what it starts
  once instead of twice (#575).

- **A backup is stored compressed.** Every component but the export is
  compressed with zstd before it is encrypted, so a backup costs what its
  contents compress to, on this machine and on every target: a volume of
  preallocated Postgres index files went from 186 MB to 3.9 MB. Data that is
  already compressed grows by 0.0023%. Stored names gain `.zst` before `.age`
  (`volumes/pgdata.tar.zst.age`), and each component's
  record in `backup.json` gains `compression` and `logical_size`, the bytes it
  decompresses to. `backup list` still shows the stored size. A capture still
  needs the uncompressed size free while it runs, and `doctor`'s
  `backup.growth` now asks whether the next backup fits by that, plus one more
  copy of its largest component, rather than by the size it is stored at.
  Backups taken before this restore as they always did (RFC 0081).

- **A restore checks that what it stages fits before it stops the services,**
  and refuses naming what it needs and what is free, with the product still
  up, where it failed with `no space left on device` partway; old backups
  included. It checks again just before it stages each part. The check is a
  restore step of its own, `check-space`, so a restore interrupted under 0.22
  or earlier is not resumed by this release: start it again without
  `--resume`. A restore reads a compressed component no further than
  `logical_size`, refuses one that inflates past it or ends short of it, and
  refuses a stream asking for a decompression window over 64 MiB: a backup
  fetched from a target may have been written by anyone with write access to
  it. A record with a `compression` this manager does not read, or with no
  usable `logical_size`, is refused by `restore`, `backup verify` and `backup
  fetch` by name (RFC 0081).

- **The backup manifest moves to schema 5**, the first backup schema a released
  manager meets. 0.22 and earlier refuse a backup this release takes, on
  `restore` and `backup verify`, and leave it out of `backup list`, so after
  going back their retention does not count it and `doctor` may report no
  recent backup. Reading a backup by hand needs `zstd -d` after `age
  --decrypt` for a `.zst.age` component (RFC 0081).

- **`config list` is its table, and `--describe` adds what the release says
  about each parameter.** The paragraph it printed beneath the table for every
  parameter, its description, the values it accepts and what a change
  re-creates, now comes with `config list --describe`, as it looked before.
  `secret list --describe` adds the description the installed release declares
  for each secret listed, which `secret list` never showed. `--json` is the
  same for both with or without the flag, and `config list --json` keeps every
  description. The console's configuration panel draws `config list` as it now
  prints, without the paragraphs.

### Security

- Every command that checks a bundle's signature (`release verify`, `init`,
  `update`, `fetch` among them) and `attest verify` read a signature to 64 KiB,
  as `self-update` and `support inspect` already did, and refuse a larger one
  by name rather than reading it whole: a bundle's signature is read before
  anything vouches for it. `attest verify` reports a statement whose signature
  is there but cannot be read as unreadable, a problem, where it said
  unsigned.

- `config list --describe` and `secret list --describe` quote a description
  holding anything a terminal acts on rather than prints, an escape sequence
  or a carriage return among them, as `config list` already quoted such a
  value. `config list` printed a parameter's description raw, so a release
  could move the cursor or retitle the operator's terminal with one.

### Fixed

- `status`, the fleet row's `last_operation` and the
  `morzer_last_operation_timestamp_seconds` and `morzer_last_operation_success`
  metrics name the operation that ran last, a resumed one included. A resume
  keeps its first run's start time, and they placed it there, so an operation
  started in between was reported as the last one, and a type's metrics
  reported that operation's outcome and end (#604).

- A `start` resumed after a `stop` brought the services up after it, and
  `doctor` and `status` still called a backup taken before the resume current:
  a resume keeps the operation id and start time of its first run, and the
  check placed it there. The same left `restore --resume` free to run over an
  `apply` resumed since the restore began. Both now read the order operations
  last ran in, which a resume moves (#600).

- `morzer stop` rewrites the product's systemd units or launchd jobs to what
  this manager writes, as `apply` and `update` do, and starts none of the
  product's services. Nothing rewrote them while a product was stopped, so one
  stopped before its manager learned a unit change kept the old units for the
  whole stop, however many manager versions it passed. `doctor`'s
  `system.units` now also warns when an installed unit differs from what this
  manager writes, whatever left it so, and names `morzer apply`, or `morzer
  stop` again while stopped, as the remedy (#580).

- Backup and restore hooks are given the release's parameters,
  `<PRODUCT>_PARAM_<NAME>`, and `OPERATION_ID`, `OPERATION_TYPE` and
  `LOG_LEVEL`, as every other hook is and as the hooks page always said.
  Managers to 0.22.0 left all four out of these two hooks, so a hook that reads
  them declares `min_manager_version: "0.23.0"` (#598).

- `installation import` refuses an installation id that is not safe as one
  path segment: one that is empty, longer than 128 characters, begins with a
  dot, or holds anything but ASCII letters, digits, `-` and `_`, the rule the
  fleet row already had.
  Only an empty id was refused, so a hand-edited export could carry a NUL, a
  newline or a slash into every key, path and log line the id reaches. The
  backup and attestation prefixes hold the id to the same rule. An
  installation imported with such an id before keeps loading and backing up
  locally, and `doctor`'s `config.installation` warns and names it (#596).

- Unpacking a release archive refuses a directory entry over a file an
  earlier entry wrote, as a native payload already did; the archive kept the
  file and failed later, on a file under it, without the cause. Every refusal
  quotes at most 120 characters of an entry's name, and a name longer than the
  255 bytes a filesystem takes is refused by name rather than quoted whole in
  the filesystem's error. `morzer release archive` refuses a bundle every
  manager would refuse to install, more than 20,000 files and directories, a
  path more than 64 components deep or a name longer than 255 bytes, so the
  vendor finds out from the build (#599).

- Under `--verbose` or `--json`, the log mirrors a plan with `dry_run` and its
  step ids in `plan_run` and `plan_skip`, a check with `check_id` and
  `check_status`, and `doctor.finished` with each check that warns or fails and
  its status in `checks`. It wrote one bare `plan` line for a dry run and a
  bare `check` line for each check. A step's diff stays out of the log (#581).

- Unpacking a release archive or a native payload counts every directory it
  makes against the limit of 20,000 entries, including the parents a path
  implies without listing them, and refuses a path more than 64 components
  deep. Only listed entries counted before, so one file 50 levels deep made 51
  directories under a limit of 2, and making a path's parents costs the square
  of its depth: one file 16,000 deep took over two minutes to unpack. An entry
  the limit cannot hold is refused before any of its directories is made. An
  image's layers list their directories, and a release archive implies only
  the few its files sit in, so neither comes near either limit (#577).

- A command that reads the operation journal holds one record per operation
  rather than every line, and `status`, the metrics export and the fleet row
  read it once rather than two or three times. An operation writes about a
  dozen lines and the journal is never compacted, so every command took more
  memory the longer the machine had run: on a journal of 3000 five-step
  operations, `status` peaked at 129 MiB in 706 ms, and now at 46 MiB in
  250 ms. Each read still parses every line, so its time grows with the
  journal (#573).

- `config list` reports values recorded for parameters the release no longer
  declares even when the release declares none at all. It printed only that
  the release declares no parameters, so a release that dropped every
  parameter hid the values it left behind and the `config unset` that clears
  them.

- The facts run killed mid-run, by the out-of-memory killer or by systemd after
  a stop timed out, no longer holds back every later operation, its own refresh
  before each fleet publish included, until someone clears it by hand. The next
  operation that takes the deployment lock records it as `interrupted` and says
  so, once the lock shows the process that ran it has exited: its PID is gone,
  or a later process has it. A task an operator ran, whose container may outlive
  the manager, and every other operation kind still need `--resume` or
  `status --clear-intervention`. A fleet row whose facts an unfinished operation
  held back says so in `facts_problem`. The system units that run operations set
  `OOMScoreAdjust=-500`, dockerd's own score, from the next `apply` or `start`
  (#574).

- `state facts` reads a machine's facts again when they and its row disagree,
  up to three reads in all with at most 300 milliseconds of waiting, and
  refuses them only when every read finds them wrong. The machine writes its
  facts and then its row as separate objects, so a read that landed while it
  published refused facts that were fine, and as not signed by the key the
  roster lists, the message a forgery gets. The facts' digest is now checked
  before their signature: facts that are not the ones the row names, an older
  pair put back or somebody else's among them, are refused as that, and only
  the row's own facts with a signature that fails are called not signed.

- The scheduled backup is skipped while a product is stopped with
  `morzer stop` on a machine whose backup unit was written before 0.11.0.
  That unit runs `backup` without `--unattended`, nothing rewrites it, and the
  run was taken for an operator's, so a stopped product got an identical
  backup every night, which retention then counted against older ones. The
  run is now told by the systemd unit it runs in as well. `morzer backup`
  from a shell still runs while stopped.

- `doctor`'s `backup.freshness` and `status` no longer call a stopped
  product's newest backup old when it holds the product's data and was taken
  since the services last went down for the stop: the timer skips a stopped
  product, and nothing it captures has run since. A `morzer start` that fails
  keeps the stop and can leave services running, so a backup counts again
  only once a `morzer stop` has followed it. A backup from before then, one of
  `--component config` alone, or any backup of a release that keeps no data
  still goes stale, and the remedy now says to take one by hand rather than to
  check the timer.

- Backup and restore hooks are told `<PRODUCT>_COMPOSE_PROJECT`, as the hook
  ABI promises every hook. The backup's own variables replaced the runtime's
  rather than joining them, so neither hook ever saw it.

- A backup hook's artifact named `database`, as the example bundle and the
  docs name the dump, is recorded as the `database` component. Only a name
  containing `db` was, so it was filed as `files`. Backups taken before keep
  the label they were written with; a restore hands the hook every artifact
  whichever its label, so they restore as they always did.

- `morzer restore` refuses a backup holding a database or files when the
  installed release declares no `restore` operation, as after a rollback to
  an older release, before it stops anything and without journaling a
  restore. It put back the volumes, skipped the database and reported
  success. `--component volumes` restores the volumes alone. `--resume` of
  such a restore that an earlier manager began is refused the same way while
  it has stopped nothing, and points at a fresh restore.

- `morzer restore --component volumes` no longer runs the release's restore
  hook, which reloaded the database the operator had left out. The hook runs
  for a restore that includes `database` or `files`, and the journal says it
  was skipped otherwise. The hook ABI page documents the variables a backup
  or restore hook is told, `<PRODUCT>_BACKUP_COMPONENTS` among them, and they
  take the release's prefix as every other variable does: an installation
  `init --product` named otherwise got them under its own name.

- A backup or restore hook of an installation `init --product` named other
  than its release keeps the backup's variables under the installation's
  name, as 0.22.0 named them, beside the release's they take now, with the
  same values: `OTHER_BACKUP_ID` and `DEMO_BACKUP_ID` for a `demo` release
  installed as `other`. The release's name alone left a hook that reads the
  old one with nothing, in a restore too. The installation's names are
  deprecated: read the release's. 0.23 keeps them, and a release from 0.24.0
  on may drop them. One that is a name the hook ABI already sets keeps the
  ABI's value.

- `morzer restore` runs the release's migrations once the data is back and
  before it starts the services, as `apply` does. A backup taken on an older
  release was restored with a warning that migrations would run after the
  restore, and none did: the services started over a database at the
  backup's schema. A restore of a stopped product still leaves it down, and
  `morzer start` runs them.

## [0.22.0] - 2026-12-05

`morzer tui` opens a console that observes every installation on the machine
and, after showing a command's own dry run, hands it the terminal for a
backup, a restart, an update or a rollback. A private git repository can
carry an authority's documents and a machine's fleet row, read on each tick
only when its ref moved, and a document can set how often its machine syncs
and reports, within bounds the machine's operator sets. The fleet row can be
published every so often rather than on a calendar, a proxy can be reached
over TLS, `backup target set` changes a target's proxies in place, and
`secret edit` creates a secret the release declares. A change to a Compose
network's options is applied on Compose 5.7 too, `sync status` and `sync now`
print no terminal controls and keep each value on its line, and a table in a
pipe carries every cell whole.

Installation state moves to schema 27, so a 0.21 manager refuses a machine
0.22.0 has run on, and fleet rows move to schema 7, so upgrade the manager you
read the fleet with first: a 0.21 `fleet ls` shows a 0.22.0 machine's row as
written by a newer manager, and a 0.21 `state publish` refuses that machine.
Operators may notice:

- A document's `sync` and `fleet` sections act only where the machine's
  operator set `sync.allow_intervals` to `bounded`; `off`, the default,
  refuses them as `not-allowed` and applies the rest. Each value is held to
  the operator's bounds: `1m` to `1h` unless set, `10s` to `10m` for
  `sync.hint_interval`.

- A manager before 0.22.0 refuses a document carrying either section whole,
  as `invalid`, and `state publish` will not send one to a machine whose row
  is older than schema 7, so upgrade a machine before its document sets its
  intervals.

- A git `sync.target` takes the machine's row and facts in place of its
  backup targets, so an authority reads that machine's row from the
  repository from then on. The last row it published to a bucket stays there
  and goes stale.

- A table written to a pipe or a file carries every cell whole, where a cell
  over 100 characters was cut to its first 97 and `...`, so a script reading
  one can meet longer lines. `COLUMNS` in the environment still cuts it to
  fit.

- `sync status` and `sync now` drop terminal control sequences and print a
  message of several lines as one, and `sync status` prints a `hint every:`
  line beneath `interval:` while `sync.hint` is set.

- `sync status --json` carries `allow_intervals` and `intervals_in_force`, and
  `intervals` and `units_pending` when there is something in them.
  `sync now --json` can carry `intervals`, and fleet rows `fleet_interval` and
  the `sync` block's `hint_interval` and `intervals`.

- On Compose 5.7, a change to a network's options re-creates every service on
  that network, as it does on earlier Compose. An earlier manager reported
  such a change as done and left the network with its old options, which
  `docker network inspect` shows.

### Added

- `morzer tui` opens a console that lists every installation on the machine
  and shows the selected one's status, releases, backups and history, each
  read again on its own and marked with when it was read. It observes and
  never acts: it takes no lock, writes nothing and shows no secret. It needs
  an interactive terminal (RFC 0073).

- The console also shows the selected installation's services, configuration
  and sync, and its logs and `doctor` when asked for, with `r` on their panel.
  Its `doctor` leaves out the checks that reach the release source, a backup
  target, the object store or the manager feed, and names them; its logs are
  scrubbed, and not shown when they cannot be (RFC 0073 P2).

- The console can run a backup, a restart, an update to a release the
  installation holds or a rollback to one it kept: `a` shows the command's own
  dry run, and `y` hands the terminal to the command, run as typed, with no
  override flag (RFC 0073 P3).

- The console shows the fleet's rows on the selected installation's targets
  when asked for, with `r` on panel `0`: `fleet ls`'s view, verified against
  the roster `morzer tui --expect` names. A row that is missing, fails
  verification or will not parse shows no health, a stale row is marked
  stale beside the health it last reported, and without a roster the panel
  says that no row is authenticated (RFC 0073 P4).

- `sync.target` can name a private git repository, `git+https://` or
  `git+ssh://`. It carries the authority's documents and the machine's row and
  facts, one ref each, and a tick reads only a ref that moved, so
  `sync.interval` may be `10s`. A git target never holds backups.

- An authority's desired-state document can set how often its machine lists
  the sync target, reads its hint and publishes its fleet row, with `sync` and
  `fleet` sections, where the machine's operator set
  `sync.allow_intervals=bounded`. Each value is held within bounds the
  operator sets, `sync.interval_min` and `_max` and their like, and the
  machine's own intervals are back once the document expires or the operator
  turns the switch off. `sync status` prints each interval in force and where
  it came from, and the fleet row carries `fleet_interval` and the `sync`
  block's `hint_interval` and `intervals`. `state publish` refuses to send
  either section to a machine whose row is from a manager before 0.22.0,
  since that manager would refuse the whole document.

- `fleet.interval` publishes the fleet row every so often, rather than on the
  `fleet.schedule` calendar; a machine runs one or the other.

- A proxy may be `https://`: morzer opens TLS to the proxy itself and sends
  the CONNECT and the proxy's login inside it, so neither crosses the network
  readable. It is verified against the system's roots, and one whose TLS
  fails is passed over for the next proxy.

- `backup target set <url>` changes the proxies of a backup target you already
  have, with `--proxy` and `--proxy-credentials` as `add` takes them, or
  `--no-proxy` to drop them. The target answers through the new route
  before it is recorded, keeps its credentials and `--prefix-only`, and is
  never removed in between, so no scheduled backup or publish misses it.

### Changed

- **`secret edit <name>` can create a secret the release declares.** A named
  secret that is not set yet opens empty where it was refused, so a
  multi-line value a release needs from the start can be written before the
  first `apply`. Left empty, nothing is created. A name the release does not
  declare is still refused, and the hint says `secret set` takes a piped
  multi-line value.

### Fixed

- The help and docs for `morzer shell` now say that under `sudo` it is root's
  shell by default: `sudo` sets `SHELL` and `HOME` from root's account unless
  its policy keeps them, so the shell reads root's rc files and none of yours.
  `sudo --preserve-env=HOME,SHELL morzer shell <product>` starts the shell
  your `SHELL` names where your sudo policy allows it, at a cost the docs
  spell out: root then runs your rc files, with any `PATH` they set, and uses
  your Docker configuration. The command itself is unchanged.

- A change to a Compose network's options re-creates every service on it on
  Compose 5.7 too, even while a service sharing no network with it cannot
  start, on an external volume that does not exist, say. Compose 5.7 leaves a
  network as it was while a service the start does not name is still on it,
  so before, the change reported success and the network kept its old
  options.

- On a terminal too narrow for the `published` column, `fleet ls` and the
  console's fleet panel put `(stale)` at the head of a stale row's health. The
  mark lived in that column alone, so a stale row lost it with the column and
  read as current. Wide output is unchanged, and so is output to a pipe.

- `sync status` drops terminal control sequences from what it prints, as the
  console already did, and keeps each value on its line. A refusal's text
  quotes a document's value or a remote's or git's error, so before, an escape
  sequence in it could retitle the terminal, clear the screen or overwrite the
  line, and a newline could print a line that read as the command's. A message
  of several lines now prints as one. `--json` is unchanged.

- In the console, `a` inside an open action acts only after a review that
  failed, where the action's lines name it, and reviews again. Anywhere else
  it does nothing; before, it opened the action again from its menu, so a
  stray key threw away a review that had passed (RFC 0073 P3).

- `sync now` drops terminal control sequences from the line it prints when it
  is done, as `sync status` does, and keeps it to one line. A refusal names
  what the document named, so before, an escape sequence in a name could
  retitle the terminal, clear the screen or overwrite the line, and a newline
  could print a line of its own beneath it. `--json` is unchanged.

- A table written to a pipe or a file carries every cell whole. A cell longer
  than 100 characters, such as the problem `fleet ls` reports for a row, was
  cut there to its first 97 and `...`, so a script reading the table got part
  of the error. On a terminal, or with `COLUMNS` set, a long cell is still cut
  to fit.

## [0.21.0] - 2026-12-02

An authority's desired-state document can name the release a machine
installs from its own channel, or hold the machine on the one it runs, on a
machine whose operator allows it. A machine can watch a DNS name for a change
and list the sync target only when it does, or on its interval, reading that
name with DNS over HTTPS through its proxies. An authority's own commands now
reach a target through proxies too. `init` checks the tools it needs before it
creates anything. The facts run that follows an operation now shows on screen
and in `--json`, and a channel poll whose download failed on the way is tried
again rather than remembered as a refusal.

Installation state moves to schema 26, so a 0.20 manager refuses a machine
0.21.0 has run on, and fleet rows move to schema 6, so upgrade the manager you
read the fleet with first. Operators may notice:

- A document naming the release, or holding it, acts only where the machine's
  operator set `sync.allow_release` to `gated` or `ungated`; it is `off` by
  default. Either needs `release.require_signature` with a trusted key,
  `update.channel` and `update.check`, none of which can then be turned off.

- A manager before 0.21.0 refuses a document carrying `release` whole, so
  upgrade a machine before naming its release.

- While the authority's document names a release or holds, the update timer
  installs nothing, `update.auto_apply` or not. `morzer update` still runs,
  and its journal records what the document said.

- `init` now exits 3 before its first step on a machine without `sops` or its
  runtime's tools, or whose Docker daemon is not running, so a script must
  install them first. On a Mac it first creates only the two directories
  root's docker CLI is kept in.

- The `--json` envelope can carry two new fields: `facts`, after an operation
  a facts run followed, and `proxy`, the position of the proxy that carried
  the last request to a target.

### Added

- A desired-state document can name the release its machine installs from
  its channel, or stop the update timer with `hold: true`, where
  `sync.allow_release` is `gated`, keeping the timer's gate, or `ungated`.
  The row's `sync.release` reports it; a machine before 0.21.0 refuses the
  document whole.

- `state publish`, `state ls`, `state facts`, `fleet ls` and `fleet publish`
  take `--proxy`, as the backup readers do, and every command reaching a target
  named with `--target` takes `--proxy-credentials-file`, a login per proxy read
  from a file. `--json` names the carrying proxy by position.

- `sync.hint_resolver` reads the hint with DNS over HTTPS from an `https://`
  resolver, through the `sync.proxy` proxies when there are any and never
  directly then, so the resolver sees the store's exit addresses. A failure
  is an unreadable hint, as with the system resolver.

- `sync.hint` is a DNS name whose TXT strings change after each publish. The
  timer reads it every `sync.hint_interval`, or `sync.interval` if shorter,
  and lists only on a change or every `sync.interval`.

### Changed

- The facts run after a successful operation shows as an operation of its
  own, as `fleet publish` shows it, and a failure or interrupt warns that
  the previous facts stay while the operation still exits 0. With `--json`,
  the envelope carries `facts`: `ran`, `ok`, `ms` and `problem`.

### Fixed

- A channel poll that failed for a reason the next need not repeat, such as
  a registry that did not answer or answered with a server error, a
  cancelled download or a full disk, is tried again at the next poll, rather
  than remembered as a refused release until the tag moved.

- `init` refuses with exit 3, having created nothing but, on a Mac, the
  docker CLI's two directories, a machine without `sops` or the tools of
  its runtime. Docker must be running, not only installed. The hint that
  blamed the recipients for a missing `sops` now goes only with an error from
  `sops` that names one.

- `doctor` on a Mac with no installation warns, rather than fails, that
  Docker and Compose are checked when `init` creates the directory root's
  docker CLI is kept in.

## [0.20.0] - 2026-12-01

An installation can now run on rootless Podman with the `quadlet` runtime, and
a user other than root can own one. Backups go under a prefix per installation,
so several installations can share a target, and a target or sync can be
reached through proxies. A secret can reach a service as an environment
variable, checked against what the runtime resolves, and a vendor can sign its
channel's index, which a machine that pins the vendor's key checks on every
poll.

Installation state moves to schema 25, so a 0.19 manager refuses a machine
0.20.0 has run on, and fleet rows move to schema 5, so upgrade the manager you
read the fleet with first. Operators may notice:

- Backups taken from now on are under `backups/<product>/<installation-id>/`,
  which a 0.19 manager does not see, so recover them with 0.20.0. Backups
  already at a target's root are still read and pruned, except on a target
  recorded with `--prefix-only`.

- A release that uses `hash`, `pick`, `shuffle` or `intRange`, an `env`
  secret, `backup.data: none` or `backup.off_machine` needs manager 0.20.0.

- A change to a network's options re-creates every service on it, and is
  refused while another project's container or one of the installation's own
  one-off runs is on it.

- Timers are rewritten after the next `apply`, `start` or `update`. The
  scheduled backup then waits for the Docker daemon it starts. On systemd 247
  or later each timer's random delay becomes an offset fixed per machine, and
  the backup, fleet and doctor offsets fit a short schedule (see Fixed).

### Added

- A backup target and `sync.target` can name proxies, with `--proxy` and
  `sync.proxy`, tried in order, so the object store sees a proxy's address
  rather than the machine's. Nothing falls back to a direct connection, and
  the fleet row says which proxy carried the last fetch.

- `fleet.schedule` sets when the fleet row is published and its facts
  refreshed, as an `OnCalendar` expression; hourly when unset. The row now
  carries `fleet_schedule` and the sync block's `interval`, so an authority
  can tell how often each machine reports and fetches.

- Before a service that takes a secret as an environment variable starts or
  is re-created, the manager checks what the runtime itself resolves, by
  digest, and refuses one that would get another value, none, or a removed
  required secret's old one. `doctor` reports it as `secrets.env-delivered`.

- Configuration templates have `hash`, and `pick`, `shuffle` and `intRange`,
  seeded by the installation's id and a key, so a fleet's intervals and cron
  fields spread across machines and stay put on each. A release calling them
  needs manager 0.20.0.

- A release can declare `backup.data: none` when its product keeps no data. Its
  backups then hold the configuration, and the export with a recovery key,
  and are accepted, so an update, attended or not, and `morzer backup` need
  no `--force`.
  `release verify` refuses the key beside a backup hook or a named volume.

- A secret's declaration can name `env`, the variable its services get the
  value as, for images that read a password only from their environment. The
  manager writes an env file per service, which Compose names through
  `${<PRODUCT>_ENV_FILE_<SERVICE>}` and Quadlet gets from the manager's own
  drop-in. Needs manager 0.20.0.

- `morzer release index` signs a channel's index, naming the release the
  channel points at and when that statement expires, and publishes it beside
  the channel. Re-sign it after each channel move and before it expires,
  seven days unless `--valid-for` says otherwise.

- `morzer update --stage --forget-index` forgets the signed index a machine
  accepted from its channel, for a vendor who stopped publishing one. It is
  recorded in the journal.

- `morzer release source add` sends an HTTPS server that serves bundles only
  to customers who log in the token or login held in a secret, and only that
  server. `morzer init --source-secret-file` takes one for the first install.

- `installation describe` lists the HTTPS servers sent a credential, by secret
  name, and `doctor` warns when one's secret is not set.

- A fleet row now says where the installation's backups are: how many
  targets, when the newest backup was taken, how new a backup every target
  holds, and whether a recovery key exists. `fleet ls` shows it in a `backup`
  column.

- A release can declare `backup.off_machine: expected` when its data cannot be
  rebuilt. `doctor` then warns on a machine with no backup target, and the
  machine's fleet row says `expected`. The key needs
  `compatibility.min_manager_version` 0.20.0.

- `morzer release push --tag-images <prefix>` tags each image the release
  pins under that prefix, in its own repository, so a registry that deletes
  untagged images keeps them. The version is written only once every such
  image is tagged, and a pinned image the registry already deleted stops the
  push.

- On Linux, `morzer init` run by a user other than root creates an
  installation that user owns: in their own directories, run by their own
  systemd manager on rootless Docker. Their later commands find it, and
  `morzer ls` says whose installations it lists. With Docker Compose this is
  untested.

- On Linux, a release can declare the `quadlet` runtime, and an installation
  of your own then runs on rootless Podman under your own systemd manager.
  It loads the images a bundle carries, and `doctor` checks that the
  registry it pulls from answers.

- A release declaring several runtimes installs with the one
  `morzer init --runtime` names. `release verify` checks each runtime's
  files, and `doctor` with no installation reports each runtime's tools.

- `--installation` says whose backups to read on a target several
  installations share, on a machine with none: for `backup fetch`,
  `backup list --remote`, `backup verify --remote` and
  `installation import --from-backup`. Without it, fetch and import refuse a
  target holding several.

- `morzer backup target add --prefix-only` records a target that is read only
  under the installation's prefix, so a credential limited to that prefix
  works. Backups older managers left at its root are then not read or pruned.

### Changed

- A backup now goes under `backups/<product>/<installation-id>/` on its
  target, so installations sharing one no longer overwrite each other's.
  Backups an older manager left at the root are still read and pruned. Recover
  with this release or later: an older manager does not see these backups.

### Security

- A machine that pins its vendor's key now checks the channel's signed index
  on every poll, so a channel held on an old release is noticed. It refuses a
  bundle the index does not name and a replayed index. An expired index is
  reported by `status` and `doctor`, notified once, and holds an unattended
  install.

- A bundle behind HTTPS authentication no longer needs its password in the
  URL, where argv and shell history keep it. A credential goes only to the
  server it names, never across a redirect.

- A server that redirects without end no longer gets the reference's query
  printed and journaled with the refusal. A signed URL carries its token
  there.

### Fixed

- On systemd 247 or later a short schedule keeps its cadence: each timer waits
  an offset fixed per machine. The backup, fleet and doctor offsets are at most a
  third of the schedule's period where `systemd-analyze` measures it. Timers are
  rewritten after the next `apply`, `update` or schedule change.

- A change that would re-create a network another project's container is
  already on is refused before any container is touched. One that still fails
  half-way, as when a container attaches after the check, no longer leaves
  `config set` or `update` needing manual intervention: their undo reconnects
  what it disconnected.

- A change that re-creates a Compose network now re-creates every service on
  it, not only the ones the parameter names, wherever Compose can dry-run the
  start. Before, another service still on the network kept its removal
  failing, so the change could never be applied.

- `secret remove` now renders the secrets again and restarts the services
  that declare the secret, as `secret set` does. The rendered file kept the
  removed value and the services went on using it until the next `apply`.

- On a target several installations share, `backup fetch`,
  `backup list --remote`, `backup verify --remote`, `backup target list` and
  `doctor` read only the installation's own backups. `backup fetch` with no id
  could take another machine's newest, and `doctor` passed a backup that never
  left if a neighbour's had its id.

- On a backup target that several installations share, retention now
  removes only the installation's own backups. It used to count every backup
  on the target, so each installation deleted the others' past its own keep
  count. A backup whose manifest names no installation is never removed.

- An update tick on a channel that has not moved now says which staged
  release is still waiting and why. It used to say only that the channel was
  unchanged, so a release held on an earlier night read as nothing waiting.

- A channel-marks file left holding only `null` is now refused as damaged
  installation state. The next channel poll used to crash on it.

- A scheduled backup now starts after the Docker daemon when it has to
  start the daemon. It required the daemon without waiting for it, so a
  backup the timer started while the daemon was down could run before the
  daemon answered. The backup unit is rewritten after the next `apply`,
  `start` or `update`.

## [0.19.1] - 2026-11-22

A service with an image mount starts again after the machine restarts, which
0.19.0 left down until its container was removed by hand. Installation state
is unchanged, so 0.19.0 and 0.19.1 run the same machine.

### Fixed

- A service with an image mount starts again after the machine restarts.
  Docker does not make the mount again, so `apply` failed with
  `cannot access path` until the container was removed by hand. `apply`,
  `update` and the start at boot now re-create such a stopped container.

## [0.19.0] - 2026-11-20

A Mac can install and update a release whose images travel in the bundle,
which 0.18.0 refuses there. This release also finds a volume helper image
loaded from an archive, which was reported missing on every image store, and
ends `logs --follow` cleanly when Ctrl-C stops it. On a Mac, each line of a
job's log now carries its time.

Installation state is unchanged from 0.18.0, so a 0.18 manager still reads a
machine 0.19.0 has run on. Operators may notice:

- On a Mac, a release that bundles its images loads them through a container
  of the volume helper image. An offline Mac loads the helper before `init`,
  and a helper named by `MORZER_VOLUME_HELPER_IMAGE` needs busybox's
  `timeout`, `nc` and `wget` there.

- On the classic image store, a helper loaded from an archive is still not
  found, so it has to be pulled while the machine has a network.

- Jobs 0.18.0 installed on a Mac stamp their log lines once
  `morzer init --repair --install-units` installs them again.

### Added

- A Mac installs and updates a release whose images travel in the bundle,
  which 0.18.0 refuses there. A container of the volume helper image relays
  Docker Desktop's VM to the manager for the length of the load, so an offline
  Mac loads the helper before `init`.

### Fixed

- On a Mac, `doctor` no longer warns `runtime.engine-version` on Docker
  Desktop 4.44, the release the acceptance runs passed on. 0.18.0 shipped
  without naming it, so it warned there too.

- A volume helper image loaded from an archive, as Installing without a
  network says, is found by its ID on the containerd image store, so backups
  can capture volumes there. It was reported missing on every store. On the
  classic store it has to be pulled, which the refusal and `doctor` now say.

- `logs --follow` stopped by Ctrl-C ends cleanly when a process compose
  started outlives the stop. Once the grace period ran out, it used to fail
  with `file already closed`.

- On a Mac, each line a job writes to its log names its time in UTC, which
  launchd leaves out. Jobs 0.18.0 installed gain it once
  `morzer init --repair --install-units` installs them again, and the start at
  boot from the next boot.

## [0.18.0] - 2026-11-19

An installation can run on a Mac with Apple silicon and Docker Desktop, for a
release whose vendor declares `darwin`. There, launchd starts it at boot and
runs its schedules, and a schedule missed while the Mac was off runs once it
is up. A release can also name the ports it needs by address, protocol and
profile. This release also fixes a refused `init --repair`, which could delete
an installation's state or rewrite its release, and lets a parameter default to
the empty string.

Upgrading moves installation state from schema 21 to 22, so a 0.17 manager
refuses a machine once 0.18.0 has written its state. Operators, scripts and
authors may notice:

- A bundle that declares platforms, gives a `requirements.ports` entry an
  address or a protocol, or uses `.Profiles` or `has` in its manifest needs
  `compatibility.min_manager_version: "0.18.0"`, which `release verify`
  checks.

- A bundle is refused at load where a parameter that defaults to `""` is a
  `port`, is `required`, or is an `enum` whose `values` leave `""` out.

- A release that declares no platforms is made for Linux alone, so a Mac
  refuses every release published before its vendor declares `darwin`.

Under `--json`, `config list` reports a `default` of `""`, which it used to
leave out, and no existing field changed meaning.

### Added

- `requirements.platforms` names the operating systems a release is made
  for, Linux alone when absent, and `runtimes.<runtime>.platforms` narrows a
  profile. `init`, `update` and `rollback` refuse a release or profile not
  made for the machine. Either key needs a 0.18.0 floor.

- An installation runs on a Mac with Apple silicon and Docker Desktop, for a
  release that declares `darwin`, from the `darwin/arm64` archive
  `install.sh` and `self-update` take. The Platforms page says how a Mac is
  weaker: secrets on disk need FileVault, `owner` is not enforced, and
  bundled images are refused.

- On a Mac, `init` installs launchd jobs: `apply --startup` at boot, started
  again every 30 seconds until Docker Desktop answers and held after an exit
  12 until `sudo morzer apply`, and each schedule at the time it names.
  `config set` refuses a schedule launchd cannot run exactly.

- On a Mac, a backup, update, fleet publish or scheduled `doctor` missed while
  the Mac was off, or fired before Docker Desktop answered, runs once the start
  at boot has converged, one at a time.

- On a Mac, root runs a tool it finds by name only from a directory only root
  can change, such as `/usr/local/bin`, so `sops` belongs in one, and a hook
  does not find Homebrew's tools by name.

- A `requirements.ports` entry can name an address and a protocol,
  `[address:]port[/protocol]`, and depend on profiles through `.Profiles` and
  `has`. `apply` checks each on its own address and protocol, and
  `machine.ports` reports only overlapping ones. Either needs a 0.18.0 floor.

### Fixed

- A refused `init --repair` keeps the installation it was asked to repair.
  A `--profile` the release does not declare used to delete its state.

- After a reboot, rendering secrets recreates `/run/<product>` at `0750`, as
  `init` made it, rather than at the secrets directory's `0700`. `doctor` no
  longer warns `storage.directories` about it after every boot.

- A refused `init --repair` of the installed version leaves that release as
  it was. A bundle that failed its signature check used to rewrite the
  installed release first, which then no longer matched its record.

- `release diff` reports a change to a profile named `combinable` and to the
  combinable list beside it. Each used to hide the other.

- A parameter can default to the empty string, which `init` used to ask for
  as if it had no default, and hooks receive every parameter, an empty one
  too. A `port` with that default, an `enum` whose `values` leave out `""`,
  or `required` beside it, is now refused at load.

## [0.17.1] - 2026-11-15

A release that declares no secrets, installed with no recovery recipient, can
update again. Installation state is unchanged, so 0.17.0 and 0.17.1 run the
same machine.

### Fixed

- A release that declares no secrets, installed with
  `--no-recovery-recipient`, can back up, so it can update. With no secret
  state, every backup was refused for having no recipients, the one before an
  update included. Until the state exists, a backup is encrypted for the
  machine's own key.

## [0.17.0] - 2026-11-14

An update can give values to the parameters of the release it installs, so a
release that adds one with no default installs in one command. A desired-state
document can give those values to the release the channel staged, so a fleet
crosses such a release with nobody at each machine. A release can also ask for
its facts before every fleet publish. This release also fixes `release pack`,
`release prune` and `installation remove` on Docker 29's containerd image
store.

Upgrading moves installation state from schema 20 to 21, so a 0.16 manager
refuses a machine 0.17.0 has run on. Operators, scripts and authors may notice:

- Fleet rows are schema 3, which a 0.16 manager refuses. Upgrade the machine
  that reads the fleet before the machines that publish to it.

- While sync is enabled, `update --set` of a parameter the authority manages,
  or one it left pending, needs `--force`.

- An unattended update leaves a release that needs a parameter value it was
  not given staged, and names the command that installs it, instead of
  trying to install it.

- A bundle declaring `published.refresh` needs
  `compatibility.min_manager_version: "0.17.0"`, which `release verify`
  checks.

Under `--json`, `status` and `config list` gain `pending`, fleet rows gain
`staged` and `sync.pending`, and no existing field changed meaning.

### Added

- `update --set` and `--set-file` give values to the parameters of the release
  being installed, such as one it adds with no default. They are recorded
  once the update converges, so a rollback records none, and the journal
  names them without their values. A `--resume` is held to the values its run
  was given.

- A desired-state document can give values to the release the channel staged,
  for names only that release lets an authority manage. The machine keeps them
  pending, and the next update to it, the tick's included, takes them as if
  given with `--set`. `config list`, `status --json` and the fleet row report
  them.

- A release can ask for its facts before every `fleet publish` with
  `published.refresh: publish`, for facts that change while the installation
  does not. Each run is journalled and attested like any facts run, and
  output that has not changed keeps the row's facts digest.

### Changed

- While sync is enabled, `update --set` of a parameter the authority manages,
  or one it left pending, is refused unless `--force`, as `config set` of one
  already is.

- Fleet rows are schema 3 and name the staged release and the pending
  parameters; a 0.16 manager refuses them, so upgrade the manager that reads
  the fleet first. Installation state moves to schema 21.

### Fixed

- `config set` and `restart` wait only on the services they re-create. A
  dependency already unhealthy used to fail the change, and then its rollback,
  which stopped at manual intervention. A service that will not start is now
  reported with Compose's reason, such as the container that is unhealthy.

- `release pack` of an image pinned by its index, without `--platform`, wrote
  a layout `release verify` refused, naming each manifest inside the index as
  undeclared. The layout now names the index alone. Docker 29's containerd
  image store pushes even a single-platform build as an index.

- `release prune` and `installation remove` report an image a container
  still uses as kept because a container uses it on Docker 29's containerd
  image store too. They used to report the daemon's message instead.

- An update to a release that adds a parameter with no default, given no value
  for it, is refused before the backup and the stop, naming `--set`. It used to
  fail its render or health check after the downtime and roll back.

- An unattended update leaves a release that adds a parameter with no default,
  or no longer accepts a value recorded for one, staged, and names the
  parameter and the `morzer update --to <version> --set` that installs it,
  rather than trying to install it.

- `init` and `config set` refuse a parameter given both as `name=value` and
  with `--set-file name=-`, and `config set` refuses a setting beside
  `--set-file`, before reading standard input. They used to wait for input they
  then refused.

- `apply`, `update` and `rollback` refuse when a `config set` of a parameter
  their release declares, or of the domains, landed while they waited for the
  deployment lock, as they already did for the profile. They used to deploy the
  values read before it, so deployment and recorded state disagreed until the
  next converge.

## [0.16.0] - 2026-11-11

An installation can follow an authority's desired state: signed, encrypted
documents it pulls from a target it already uses and applies to itself, with
nothing listening on the machine. `morzer state` publishes them and reads back
what each machine applied, refused and reported as its facts. `config apply`
changes settings, parameters and secrets together as one operation.

Upgrading moves installation state from schema 18 to 20, so a 0.15 manager
refuses a machine 0.16.0 has run on. Operators, scripts and authors may notice:

- Fleet rows are schema 2, which a 0.15 manager refuses. Upgrade the machine
  that reads the fleet before the machines that publish to it.

- `config set`, `config unset` and `config edit` of a parameter now wait for
  the release's health checks after re-creating its services, and a failing
  check undoes the change and fails the command.

- A bundle declaring `managed` or `published` needs
  `compatibility.min_manager_version: "0.16.0"`, which `release verify`
  checks.

- `installation import --mode dev` drops `sync.*` along with the backup and
  notify targets.

- `init`, and every operation that rewrites the units, refuse a manager binary
  another user could replace, and `doctor` fails units that run one. A machine
  whose units run a copy installed without `sudo` needs the manager installed
  for root, then `init --repair` with that copy.

Under `--json`, fleet rows gain `age_recipient`, `sync`, `facts_digest` and
`facts_problem`, and no existing field changed meaning.

### Added

- `config apply` changes settings, parameters and secrets together as one
  operation, from a document on stdin. It records, renders, re-creates and
  health-checks once, and puts every value back if a step fails, a secret with
  the change time it had.

- A machine can follow an authority's desired state: documents published for
  one installation, signed with the authority's minisign key and encrypted to
  the machine. A timer fetches the newest, verifies its signature before
  reading it, and applies it as one `config apply`; nothing listens.

- The `sync.*` settings configure it, locally only. `morzer sync now` runs a
  cycle, and `morzer sync status` shows what was applied and refused, and why.
  `init --sync-target` and `--sync-authority` record what to follow.

- A release lists what a desired-state document may change in a `managed`
  section, of parameters, secrets and `installation.domains` or
  `installation.profile`. A release without one lets nothing be managed, and a
  document naming anything else is refused whole. `managed` needs
  `min_manager_version` 0.16.0.

- While sync is on, `config set` and `config apply` refuse to change a managed
  name unless given `--force`, since the authority's next document would set it
  back.

- A refused document reaches notify targets as `sync.refused`, and one in force
  that expired as `sync.expired`. `doctor` warns when the document in force
  expires within a day, or when the target has not answered for three
  intervals.

- A sync's attestation names the document it applied, in a `desired_state`
  block of the new v4 predicate. `attest verify` still reads v3, v2 and v1
  statements.

- `morzer state publish` encrypts and signs a desired-state document for one
  installation. It addresses only a machine whose fleet row verifies against
  the key the roster lists, and keeps the newest three documents.

- `morzer state ls` shows what each installation applied and refused, and
  `morzer state key generate` makes the authority's key.

- A release can name a task under `published` whose output is a machine's
  facts, such as a public key and an address. With `sync.recipient` set, the
  machine publishes them after each successful operation, encrypted to the
  authority and signed, beside its fleet row.

- `morzer state facts` prints an installation's facts only when the machine's
  key signed them and they are the ones its newest row names.
  `init --sync-recipient` records the recipient.

### Changed

- Fleet rows are schema 2 and carry `age_recipient`, the machine's age public
  key, a `sync` block and the digest of its facts. A manager that reads schema
  1 refuses a schema 2 row, so upgrade the manager that reads the fleet first.

- Installation state moves from schema 18 to 20, so a 0.15 manager refuses a
  machine this version has run on.

- `installation import --mode dev` also drops `sync.*`.

- `config set`, `config unset` and `config edit` of a parameter wait for the
  release's health checks after re-creating its services, and undo the change
  if a check fails.

- `install.sh` run without root says that its copy is for that user alone, which
  `sudo` does not find and an installation cannot run, and prints the command
  that installs one for root.

### Fixed

- `config set` no longer fails when a service the parameter declares is behind
  a profile that is not active. Its rollback failed the same way and left the
  installation needing manual intervention. Only the services the active
  profiles start are re-created.

- `self-update` run by a user who cannot take the installations' locks says so,
  where it reported an installation as busy. It prints the command to re-run
  with `sudo`, or, for a copy another user could replace, how to install one
  for root.

### Security

- `init`, and every operation that rewrites the systemd units, refuse units
  that would run as root a manager binary another user could replace, such as
  one installed without `sudo`. `doctor` fails units that already run one, as
  `manager.binary`.

## [0.15.1] - 2026-11-10

A secret change no longer fails when a service the secret declares sits behind
a profile that is not active. Installation state is unchanged, so 0.15.0 and
0.15.1 run the same machine.

### Fixed

- `secret set`, `generate`, `rotate` and `edit` no longer fail when a service
  the secret declares is behind a profile that is not active. The value was
  stored, yet the command exited 7. Only the services the active profiles
  define restart; the others read the new file when their profile is turned
  on.

## [0.15.0] - 2026-11-09

An installation can run several deployment profiles together, and a parameter
can hold several lines as `type: text`, set from a file or in an editor. A
bundle can ship its public key as `minisign.pub`, which `init` trusts on first
use. Templates gain `.Profiles`, `has`, `lines` and `split`, and an unset
optional secret renders as an empty file a service can mount.

Upgrading moves installation state from schema 17 to 18, so a 0.14.0 manager
refuses a machine 0.15.0 has run on. Operators, scripts and authors may notice:

- `init --signing-key` refuses an unsigned release; pass
  `--require-signature=false` to keep installing one. Given no key, `init`
  trusts a key the release ships, and every later release must be signed by
  it. `init --repair --release` now checks the release against the
  installation's keys.

- `installation.yaml` lists the profiles under `profiles`, and its `profile`
  field is gone. `morzer config get installation.profile` prints the same
  names comma-joined.

- An unset optional secret has an empty file where it had none. A consumer
  that tested whether the file exists should test whether it is empty.

- `config list` and `config get` show a default as the deployment gets it, so
  a port default of `08` lists as `8`, under `--json` too.

- `init --profile` refuses a profile the release does not declare, where it
  recorded it for the first `apply` to refuse.

- A bundle declaring `combinable` profiles or a `text` parameter needs
  `compatibility.min_manager_version: "0.15.0"`, which `release verify`
  checks. So does one whose templates use `.Profiles`, `has`, `lines` or
  `split`, or that relies on the empty optional secret file, and `release
  verify` does not check that.

Under `--json`, commands gain `profiles` and `shipped_key_id`, and no existing
field changed meaning.

### Added

- **A bundle can ship its public key as `minisign.pub`.** `release verify`,
  `archive` and `push` refuse one its signature does not verify against, or
  one shipped unsigned, so a stale key is caught before it is published.
  `verify --json` reports the key's id as `shipped_key_id`.

- **`init` trusts the key a release ships.** Given no `--signing-key`, it
  checks the release's signature against its `minisign.pub`, prints the key,
  and requires every later release to be signed by it. `update` never trusts
  a shipped key, and names one it refuses by its id.

- **An installation can run several deployment profiles.** A release lists
  the ones that may run together under `runtimes.<name>.combinable`, which
  needs `compatibility.min_manager_version: "0.15.0"`. `config set
  installation.profile` and `--profile` then take a comma list.

- **Templates get `.Profiles` and `has`.** `has "xdns" .Profiles` asks about
  one profile of a selection, and `.Profile` fails the render when several
  are selected. `<PRODUCT>_PROFILE` joins the names with commas.

- **`status --json` and `installation describe` add a `profiles` list.**
  `profile` keeps the comma-joined form `config set` takes. Installation state
  moves to schema 18, so an older manager refuses a machine this one touched.

- **`init --profile` is checked against the release it stages.** A profile
  the release does not declare was recorded, and refused by the first
  `apply`.

- **A parameter can hold several lines, as `type: text`.** It takes UTF-8 text
  of up to 64 KiB, keeps indentation, and reaches templates, Compose and hooks
  whole, so a list of rules no longer has to be a secret. A release declaring
  one needs `compatibility.min_manager_version: "0.15.0"`.

- **`morzer config edit <name>` opens a text parameter in your editor.** Saving
  it sets the value as `config set` does; saving it unchanged or empty changes
  nothing.

- **`--set-file name=path` sets a parameter from a file,** or from standard
  input with `-`, on `config set` and `init`.

- **Templates get `lines`,** which splits a text value for a `range`.

- **Templates get `split`, the counterpart of `join`.** `split ","
  .Parameters.servers` turns a comma-separated parameter into a list to
  `range` over, each item trimmed and empty ones dropped.

### Changed

- **An unset optional secret renders as an empty file.** A service that
  mounts one now starts, and reads an empty file. A bundle relying on that
  needs `min_manager_version: "0.15.0"`. A consumer that tested whether the
  file exists should test whether it is empty.

- **`installation.yaml` lists the deployment profiles under `profiles`.** Its
  `profile` field is gone. A script reading it can read `morzer config get
  installation.profile`, which prints the same names comma-joined.

- **`init --signing-key` requires a signature.** A trusted key, given or
  shipped, now means an unsigned release is refused. Pass
  `--require-signature=false` to keep installing unsigned releases.

### Fixed

- **`config list` and `config get` show a default as the deployment gets it.**
  A default is normalised as every value is, so a port default of `08` lists
  as `8`.

- **`init --repair --release` checks the release against the installation's
  keys.** Given no `--signing-key`, it checked nothing, even where the
  installation requires a signature.

## [0.14.0] - 2026-11-08

A release can declare its restore hook restartable, so `restore --resume`
runs it again, and `secret edit <name>` opens one secret's value as plain text.
The rest fix what deploying a first product turned up: a failed first `apply`
takes down what it started, a failed restore leaves the product down and
resumes, `init --release oci://…` names the product from the bundle, and an
installation named other than its release reads its variables.

Installation state stays at schema 17, so a 0.13.0 manager still reads a
machine 0.14.0 has run on. Operators, scripts and authors may notice:

- An installation named other than its release passes its variables under the
  release's name, `DOTDASH_*` for a `dotdash` release installed as `dd`, where
  it passed `DD_*`. `PRODUCT` still names the installation.

- `secret edit` with one name opens that value as plain text, where it opened a
  YAML mapping. Several names, or none, still open the mapping.

- A first `apply` that fails ends with no containers, and a restore that fails
  writing the data ends with the product stopped; `restore --resume` continues
  it once the cause is cleared.

- A rolled-back operation's error carries the failed step's hint, under
  `--json` and in `history` too.

- A bundle declaring `operations.restore.restartable` needs
  `compatibility.min_manager_version: "0.14.0"`.

Under `--json`, no existing field changed meaning.

### Added

- **A release can declare its restore hook restartable.** With
  `operations.restore.restartable: true`, a restore cut off inside the hook
  resumes and runs it again, where `restore --resume` refused. It needs
  `min_manager_version` 0.14.0.

### Changed

- **`secret edit <name>` opens the value itself.** One name opens that
  secret's value as plain text, so a certificate or a list of clients is
  edited line by line, where in YAML a second line folded into the first.
  Several names, or none, keep the YAML mapping.

### Fixed

- **An installation named other than its release reads its variables.**
  `init --product dd` for a release named `dotdash` handed it `DD_*` while
  its files read `DOTDASH_*`. The prefix is the release's name, as the hook
  reference says, and a Compose error quotes Compose's own diagnostic.

- **`init --release oci://…` names the product from the bundle.** It read
  the reference as a local path, `oci:/…/manifest.yaml`, and failed unless
  `--product` was given. It now reads the name through the release source,
  and the bundle is downloaded once for the name and the staging both.

- **`installation remove` takes down a project whose release no longer
  works.** When the release's Compose files could not take the project
  down, as when they no longer interpolate, the removal failed and could not
  remove the installation. It now takes the project down by name, and says so.

- **A first `apply` that fails takes down the containers it started.**
  Left, they restarted over the files the rollback removed, and Docker made
  a directory of each, which every later `apply` tripped on. A render that
  finds a directory at a target now says so, and names the `rmdir`.

- **A rolled-back operation keeps the failed step's hint.** Its error said
  only that the changes were rolled back, so the last line printed, JSON
  output and `history` lost what to do about it.

- **A restore that fails leaves the product down, and resumes.** A failure
  writing the data started the services again over what was half-restored,
  and the restore could not be resumed. They stay stopped now, and once
  cleared, `restore --resume` continues from the failed step.

## [0.13.0] - 2026-11-07

An operator can finish an interrupted restore with `restore --resume`, re-create
a service with `morzer restart`, give a command this terminal with `exec -i`,
and keep a deployment profile with `config set installation.profile`. The
manager can say it is out of date and replace itself with `morzer self-update`,
which checks the release's signature against a key compiled into the binary.
Prometheus can alert on an installation, `installation remove --backup` backs
up first, and a machine can bound the attestations it keeps. `doctor` now fails
when a running product is unhealthy.

Upgrading moves installation state from schema 15 to 17, so a 0.12.0 manager
refuses a machine 0.13.0 has run on. Operators, scripts and authors may notice:

- `update` refuses a release older than the one installed, which it only
  warned about before; `update --allow-older` installs one on purpose, and is
  journalled. A followed channel is refused a release older than the newest it
  delivered.

- `doctor` exits 3 when a service runs unhealthy or a release health check
  fails, where it warned and exited 0, so an error-level notify target now
  hears a product that is up and broken.

- An `update` or `rollback` whose release does not declare the installation's
  profile is refused before it starts, even with `--profile`. A `--profile`
  that differs from the recorded one warns that it lasts the run.

- Hooks gain `<PRODUCT>_DOMAIN`, `<PRODUCT>_DOMAINS` and `<PRODUCT>_URL`, and
  `OPERATION_TYPE` gains `config`, for a profile change. A command health
  check is told the operation running it, where it was always told `apply`.

- A bundle declaring `compatibility.database: none` needs
  `compatibility.min_manager_version: "0.13.0"`.

- At a terminal, `init` offers no profile first, so pressing enter takes the
  base files. `status` prints how a stopped service exited, as `exited (137)`.

Under `--json`, commands gain fields and no existing field changed meaning.

### Added

- **`morzer restore --resume` finishes an interrupted restore.** It continues
  from the step that was cut off, with the backup and components the restore
  was started with, and asks for `--force --confirm` again. A restore cut off
  after its data went back restores nothing again; one cut off while writing
  volumes writes them again. One stopped at the release's restore hook, or
  followed by anything but a backup, is refused and is restored again from the
  start. Retention keeps the backup an unfinished restore reads.

- **`morzer version --check` says whether a newer manager is published.** It
  asks GitHub, skipping drafts and prereleases, says whether the running
  manager is still supported, and prints the command that upgrades it. Asking
  is the consent, so no setting gates it.

- **`doctor` can warn that the manager is out of date.** An installation that
  sets `manager.check=true` gets the `manager.version` check, and the scheduled
  `doctor` notifies it. Off by default, because it contacts GitHub unprompted.

- **A page on upgrading the manager**, including why `install.sh --dir` must
  name the directory of the binary the units run.

- **`morzer self-update` replaces the manager with a newer release.** It
  checks the release's signature against the key compiled into the binary,
  which nothing can skip, and swaps the binary only while it holds every
  installation's lock. `--to` pins a release, `--from` reads one offline, and
  an older one is refused.

- **Prometheus can alert on an installation.** With `metrics.textfile` naming
  the node exporter's textfile directory, a timer writes the status there each
  minute and the scheduled `doctor` writes its checks. `morzer metrics` prints
  the same. Installation state moves to schema 16.

- **`installation remove --backup` backs up before it removes.** The backup
  `morzer backup` takes runs first, under the removal's lock, and a backup
  that fails or does not reach a target stops the removal. With `--purge` it
  needs a target outside the installation and a recovery key.

- **An operator can bound the attestations a machine keeps.**
  `config set retention.attestations=<n>` keeps the newest n. A statement a
  backup target does not have yet is never removed, nor is the newest one that
  succeeded, and the targets keep every copy. Installation state moves to
  schema 17.

- **`morzer restart <service>` re-creates services from the installed
  release.** It waits for the health checks, is journalled under the
  deployment lock, and is refused while the product is stopped or for a
  service the release does not start.

- **`morzer exec -i` gives a command this terminal.** Its stdin, and a TTY
  when stdin and stdout are terminals, for as long as it runs, so `psql` and
  `sh` work inside a service. Ctrl-C belongs to the command, and the session
  is journalled without what passed through it.

- **`config set installation.profile` changes the deployment profile.** On a
  running product it applies the release under the new profile and removes
  the services that profile drops; a failure brings the old one back. A plain
  `apply`, the boot unit and unattended updates keep it. Its hooks see
  `OPERATION_TYPE` `config`.

- **Hooks are told the domains.** `<PRODUCT>_DOMAIN`, `<PRODUCT>_DOMAINS`
  and `<PRODUCT>_URL` carry what Compose files and templates already get, so
  a smoke test can check the product answers on its public name. None is set
  for an installation with no domain.

- **A release can declare it keeps no database.** `compatibility.database:
  none` lets one with no migrations install unattended without declaring a
  schema it does not have. It needs `min_manager_version` 0.13.0.

### Changed

- **`apply --profile` and `update --profile` say they last one run.** When
  the flag differs from the recorded profile, a warning names the
  `config set` command that keeps it.

- **An update or rollback is refused when its release lacks the profile.**
  It failed partway, after the backup, at the render. Now nothing starts,
  even with `--profile`, and the message says how to change the profile.

- **The `init` wizard offers no profile first.** Pressing enter takes the
  base files rather than the first profile the release declares.

### Fixed

- **`doctor` fails when a running product is unhealthy.** A service whose
  Docker healthcheck failed was reported as not running and only warned,
  and failing release health checks were not probed or only warned, so a
  product up and broken never reached an error-level notify target.

- **A product whose every container is unhealthy counts as running.** `apply`
  took its own published ports for a conflict and refused, a domain or
  profile change re-created nothing, and `status` and `doctor` skipped the
  health checks that would have said why.

- **A failed `update --profile` comes back under the recorded profile.** The
  previous release was brought back under the one-run profile, which it need
  not declare, and the update then needed a person.

- **A second `--resume` no longer repeats a step that finished.** A resume
  runs the earlier steps that are safe to repeat again, and one interrupted
  there left the next `--resume` to run a completed step that is not, such
  as an update's migration or its pre-update backup. It is now kept as done,
  and so is a step the manager that started the operation recorded as unsafe
  to repeat, whatever a newer manager says of it.

- **`/dev/null` is not taken for a terminal.** Redirected from it, `init`
  offered its interactive form and `secret edit` opened an editor, because the
  check asked whether stdin was a character device rather than a terminal.

- **A command health check is told the operation running it.** During
  `update`, `rollback` and `start` its `OPERATION_TYPE` said `apply`, which
  the hook reference says is the value for an `apply` alone.

- **An update keeps a file it replaces at a new configuration target.** A
  release that added a target overwrote whatever file was there and kept
  nothing. The plan now names such a file, an update or rollback keeps a copy
  and says where, and an unattended update waits.

- **`config set` re-creates a service that reads the value only from a
  rendered file.** Its Compose definition does not change, so a plain `up`
  kept the container on the old file while the summary said it was
  re-created. It is now re-created forced, as a domain change already was.

- **A failed `config set` or domain change is undone with the old value.**
  The undo re-created the services before the recorded values and the
  rendered files were put back, so they came back with the rejected value.

- **A secret no service declares is rendered when it changes.** `secret set`,
  `generate`, `rotate` and `edit` skipped the render when nothing would be
  restarted, so the rendered file kept the old value. Now it is rendered, and
  the command says what picks the new value up.

- **`doctor` says when the current-release record cannot be read.** It
  reported a corrupt or unreadable record as "no release is installed yet",
  which describes a machine that never installed one. It now fails
  `runtime.release` with the read error, and `config.drift` says why it did
  not check.

- **A task no longer leaves its finished dependencies behind.** A task whose
  service waits on one-shot jobs behind a profile left each of them exited,
  and `status` drew them as failures. Once they exit 0 they are removed with
  the task's container; one that fails stays for its logs.

- **`status` says how a stopped service exited.** It printed `exited` alone,
  for a finished job and a killed service alike, and now prints the exit code,
  as in `exited (0)` or `exited (137)`.

### Security

- **`update` refuses a release older than the one installed.** It only warned
  before, whatever the release came from, a local path included. `rollback`
  goes back, and `update --allow-older` installs an older release on purpose,
  recorded in the journal.

- **A channel is refused a release older than one it already delivered.** Each
  followed channel's newest verified release is remembered, and an export
  carries it. A rollback or an `--allow-older` install lowers the followed
  channel's memory to the release it installed.

## [0.12.0] - 2026-11-02

A bundle author can check more before a release reaches a customer. `release
verify` refuses a template or Compose file that names something the manifest
does not declare, `release build` refuses an unedited scaffold, and both
`verify` and `show` read the archive a customer receives. `release diff` says
what changed between two releases, and a template that fails to render names
the line, the field and the likely fix. A release can ship preflight checks of
its own, which run beside the manager's checks and in `doctor`.

Installation state stays at schema 15, so a 0.11.0 manager still reads a
machine 0.12.0 has run on. Authors and scripts may notice:

- `release verify`, `build`, `pack`, `archive` and `push` refuse a template
  naming an undeclared secret, parameter or field, and a Compose variable
  `${<PRODUCT>_IMAGE_*}` or `${<PRODUCT>_PARAM_*}` nothing sets. A bundle that
  passed 0.11.0 may not.

- A bundle declaring `preflight:` needs
  `compatibility.min_manager_version: "0.12.0"`, and an older manager refuses
  it as needing a newer one. The hook ABI's `preflight` phase is now run, and
  `OPERATION_TYPE` gains `doctor`.

- A hook that exits while a process it started still holds fd 3 fails as timed
  out once its timeout passes, instead of waiting for that process. A hook
  that is a directory is refused when the bundle loads.

- A template that fails to render at `apply` is reported in new words, giving
  the line, the field and the release's template path.

Under `--json`, `release show` gains `preflight` and `release diff` is new; no
existing field changed meaning.

### Added

- **`release verify` and `release show` take an archive.** Each accepts the
  `tar.zst` archive `release archive` writes as well as a bundle directory,
  unpacked under the limits `init` applies, so an author can check the file a
  customer receives.

- **`release diff` shows what changed between two releases.** It lists the
  images, parameters, secrets, compatibility declarations, tasks, profiles and
  files that were added, removed or changed. Each side is an installed version,
  a bundle directory or an archive, and it exits 0 whatever differs.

- **A release can ship preflight checks of its own.** Each runs a bundle
  executable beside the manager's checks, and in `doctor`. A failing fatal one
  refuses `apply` and `update` and fails `doctor`, and only warns at boot, in
  `start` and in `rollback`; any other warns. Bundles declaring checks need
  manager 0.12.0.

### Changed

- **A template that fails to render says where and what.** At `apply` the error
  named only the file. It now gives the line and column and the field as the
  template wrote it, names its owner by template path rather than Go type, and
  offers the nearest declared name; `release verify` says it the same way.

- **`release verify` reads what each template names.** A template naming a
  secret, a parameter or a field nothing declares is now refused without
  `--render-check`, in every branch. `build`, `pack`, `archive` and `push` run
  the same check, so a bundle that passed them before may not.

- **`release verify` checks the Compose files against the manifest.** It
  refuses a `${<PRODUCT>_IMAGE_*}` or `${<PRODUCT>_PARAM_*}` variable nothing
  sets, and a secret restarting a service no Compose file defines, unless a
  file includes one from outside the bundle. `build`, `pack`, `archive` and
  `push` refuse them too.

- **`release build` refuses what `release new` left to fill in.** An image
  pinned to the all-zero digest, or the scaffold's `TODO --` description, stops
  the build as 0.0.0 already did. `release verify` warns about
  both and still passes.

### Fixed

- **A bundle directory named like an archive is read as a directory.** `init`,
  `update` and `release fetch` tried to extract a directory whose name ends in
  `.tar.zst` or `.tzst`, and refused it.

- **`release show` says why it cannot read a bundle path.** A path it was not
  allowed to look at was reported as neither a directory nor a version; it is
  now reported as unreadable, with the reason.

- **A description in a non-Latin script is not refused at half its length.**
  The 200-character bounds on task and input descriptions, and on runtime
  options, counted bytes, so a word of two-byte letters counted twice.

- **Release notes cannot reorder what the operator reads.** Bidi controls are
  removed from them, as escape sequences already were, before `update --check`
  prints them or a notification carries their first line.

- **A hook's background process cannot hold an operation past the timeout.**
  A hook that exited while a process it started still held fd 3 kept the
  operation waiting until that process ended. The wait now ends with the
  hook's timeout, and the hook fails as timed out, even if it exited 2.

- **A hook that is a directory is refused when the bundle loads.** It passed
  `release verify` with its executable bit set and failed only when an
  operation ran it.

## [0.11.0] - 2026-11-01

An operator can now see what a machine did and what it is about to do: `morzer
history` lists the operations it ran, `update --dry-run` says what an update
risks, and `config diff` shows a hand edit, and a service created from another
definition, before `apply` replaces it. `morzer stop` keeps a product down until
`morzer start`, `config set` changes the signature requirement, the domains and
retention after `init`, and a task takes files with `--input`. A notification a
target was down for is kept and sent later, and a scheduled `doctor` reports
what warns or fails.

Upgrading moves installation state from schema 13 to 15, so a 0.10.0 manager
refuses a machine 0.11.0 has run on. The first `apply`, `start` or `update`
after upgrading rewrites the systemd units: the backup unit learns to skip a
stopped product, and a machine with a notify target gains
`<product>-doctor.timer`. Scripts and receivers may notice:

- An unattended update leaves the release staged, not installed, while a
  configuration file on disk differs from what the installed release renders.
  `morzer config diff` shows the difference and `morzer apply` replaces it.

- A notify target hears `doctor.finished` each morning while a check warns or
  fails, at or above its `min_level`. Every event carries an `id`, also sent as
  `Idempotency-Key`, which a redelivery keeps; a `--credentials` document naming
  that header is refused.

- `doctor` gains `config.drift`, `runtime.definition` and `notify.outbox`. Each
  warns, so the exit code is unchanged.

- `config list`, `get`, `set` and `diff` refuse a release directory changed
  after install, as `apply` already did.

- A usage error prints two lines instead of the command's usage, still exiting
  2, and `secret set` at a terminal asks before storing; `--yes` skips it.

- A bundle whose tasks declare `inputs` needs
  `compatibility.min_manager_version: "0.11.0"`. Attestation statements are
  predicate v3; v1 and v2 are still read.

Under `--json`, commands gain fields and no existing field changed meaning.

### Added

- **`config diff` lists services created from another definition.** A service
  whose containers do not run the definition the installed release declares is
  listed, and `doctor` warns as `runtime.definition`; the next `apply`
  re-creates it.

- **A notification a target missed is kept and sent later.** An event a down
  target could accept later waits in an outbox, up to 100 per target, and
  `morzer notify flush` or the scheduled `doctor` sends it, oldest first, with
  the same `id`.

- **`doctor` runs on a timer and notifies what it finds.** With a notify
  target configured, a timer runs `doctor --unattended` each morning by default
  and sends one `doctor.finished` naming what warns or fails; `doctor.schedule`
  moves it and `doctor.scheduled=false` removes it. State moves to schema 15.

- **`morzer config diff` shows a hand edit before `apply` replaces it.** It
  prints where configuration files differ from what the release renders,
  scrubbed of this installation's secrets. `doctor` warns as `config.drift`,
  and an unattended update leaves the release staged while an edited file would
  be replaced.

- **A notify target that blinks still gets the event.** A target that did not
  answer, or answered 408, 429 or a 5xx, is tried once more after a second,
  inside the same fifteen-second deadline. Each event carries an `id`, also sent
  as `Idempotency-Key`, so a receiver can drop a duplicate.

- **`config set` changes the signature requirement, domains and retention
  after `init`.** `release.require_signature=true` lets an installation made
  without `--require-signature` turn on `update.auto_apply`.
  `installation.domains` re-creates every running service; `retention.releases`
  and `retention.backups` take counts.

- **`update --dry-run` says what the update risks.** After the plan it says
  whether `morzer rollback` could return to the installed release afterwards,
  or a restore or a parameter the update drops would stop it, which images
  change, and the release notes. `--json` carries them as `data.preview`.

- **`morzer history` lists the operations an installation ran.** Newest
  first, with each one's status, start time, release change and duration;
  `history <operation-id>` adds its steps, flags and error. It reads only the
  journal, so it answers while Docker is down, and `--json` carries the
  journal's records.

- **Tab completes products, services, tasks, releases, config names and
  backups.** `--product` and `morzer shell` offer what `morzer ls` lists.
  `logs`, `exec`, `task run`, `release show`, `--to`, `config` and `restore
  --backup` offer what the installation holds. Under `sudo`, only products
  complete.

- **Help shows examples and links the documentation.** `init`, `update`,
  `rollback`, `restore` and `release verify` gain examples, and each command
  group's help ends with a link to its page on the documentation site.

- **`init` and `status` say what to run next.** `init` starts nothing, and now
  ends by naming `morzer apply`, or `morzer update <bundle>` without a release.
  Before the first `apply`, `status` shows that as `next`, also in `--json`,
  instead of `cannot read service status`.

- **`morzer shell <product>` starts a shell pinned to one installation.** It
  sets `MORZER_PRODUCT` after `sudo`, which drops an exported one, so
  `sudo morzer shell demo` gives a root shell where commands need no
  `--product`. Nothing is written to disk; the pin ends with the shell.

- **`morzer stop` keeps a product down until `morzer start`.** The stop is
  recorded, so a reboot leaves the product down and the update timer stages
  without installing. `apply`, `update`, `rollback` and `task run` are refused
  meanwhile, and `start` applies the release before it clears the stop.

- **`task run --input <name>=<path>` passes a file to a task.** A task declares
  `inputs`; the file is copied, hashed, mounted read-only at
  `/morzer/inputs/<name>` and removed afterwards. The journal and the
  attestation, now predicate v3, record its size and digest, never its content.

### Changed

- **A usage error is two lines, not the command's whole usage.** A mistyped flag
  printed some thirty lines of usage, on stderr even under `--json`. A wrong
  argument count now says what the command takes, such as `morzer release
  verify takes <path>`, instead of `accepts 1 arg(s), received 0`.

- **`secret set` at a terminal asks before storing what it read.** It prints
  `read 41 characters; store it? [Y/n]`, so a paste that landed twice or not at
  all is caught before any service restarts. `--yes` skips it; piped values are
  unchanged.

### Fixed

- **An upgraded machine gets the systemd units this version writes.** `apply`,
  `start` and `update` reconcile the units after they succeed, so the backup
  unit gains `--unattended` and a machine with a notify target gains the doctor
  timer. A unit an operator disabled stays disabled.

- **`config set` no longer renders from a modified release.** `config list`,
  `get`, `set` and `diff` refuse a release directory changed after install, as
  `apply` already did, instead of rendering from what the digest no longer
  vouches for.

- **A notification a target refuses is logged.** A webhook target that was down
  or answered an error was reported nowhere: the fan-out dropped the error, and
  the webhook does not log its own. Each failure is now a `notifier failed`
  warning naming the target. The operation's outcome is unchanged.

### Security

- **An image reference with a control character is refused.** Loading a bundle
  rejects an image `ref` containing a control or format character, such as a
  terminal escape sequence. Commands print references as the bundle wrote
  them, so one could otherwise send commands to the operator's terminal.

## [0.10.0] - 2026-10-30

`morzer release push` publishes a bundle archive to an OCI registry and moves
its channels, and a GitHub Action installs morzer in CI. Commands report
failure and success more honestly: `logs` and `doctor` fail when the container
runtime cannot be reached, a mistyped subcommand fails instead of printing
help, and an empty listing is an empty list. A rollback refused by preflight no
longer leaves the release pointer moved, and `task run` prints the task's
output only when asked.

Upgrading migrates nothing: the installation schema stays at 13. A bundle built
for 0.9.0 installs unchanged; one that names a `secrets`, `backup` or `health`
provider morzer does not have now draws a warning on install and a refusal from
`release verify` and `build`. Scripts may notice:

- `doctor` exits 3, not 0, when the container runtime cannot be reached, and
  `logs` exits 7, not 0, when the runtime cannot produce the stream.

- `task run` no longer prints the task's stdout and stderr. Pass `--output` to
  keep them: `morzer task run report --output > report.txt`.

- A mistyped subcommand, `release archive -o` with a name that does not end in
  `.tar.zst` or `.tzst`, and `config unset` of an undeclared parameter exit 2
  where they exited 0. `attest log` with nothing recorded exits 0, not 5.

- `release build --version-from-git` versions a bundle by the last commit that
  changed it, so a repository holding more than the bundle mints fewer dev
  versions, with different numbers.

- New installations get `inst_` ids; existing `op_` ids keep working.

Under `--json`, an empty list is `[]` at any depth where it was `null`, an error
raised before a command runs names that command, and a command group run with
no subcommand exits 2 with an error envelope instead of printing help. No
existing field changed meaning.

### Added

- **A GitHub Action that installs morzer: `morzecrew/morzer/actions/setup`.** A
  workflow that builds or tests a bundle used to copy the download, checksum and
  signature steps into its own scripts. The action runs `install.sh` with the
  version it is given and `--require-signature`, installs `minisign` first when
  the runner has none, and puts `morzer` on `PATH` for the steps after it.

- **`morzer release push` publishes an archive to an OCI registry.** It checks
  the archive as `release verify` does, refuses to overwrite a version with
  different content, moves `--channel` tags only after the push, and prints both
  digests. Re-pushing the same content succeeds, so a failed pipeline can re-run.

### Changed

- **`release build --version-from-git` names the bundle, not the repository.**
  It used to describe HEAD, so in a repository holding more than the bundle
  every commit to a workflow, script or README gave the same bundle a new dev
  version. It now describes the last commit that changed the bundle directory.
  A tag on a commit that did not touch the bundle builds as that tag, and only
  uncommitted changes inside the bundle directory make a build dirty. Even in a
  repository that holds only the bundle, a commit that changes no file, such as
  a merge whose result matches one side, no longer moves the version.

- **`doctor` fails when the container runtime cannot be reached.** With the
  Docker daemon stopped or unreachable, the service check was downgraded to a
  warning, so `doctor` exited 0 and monitoring that watches its exit code saw a
  healthy machine. It now exits 3. A stopped service, or a deployment with no
  containers yet, still only warns.

- **Bundle commands refuse a provider name morzer does not have.** The
  `secrets`, `backup` and `health` provider names were never read, so a manifest
  asking for `vault` installed and ran sops-age. `release verify`, `build`,
  `pack` and `archive` now refuse any name but `sops-age`, `hooks` and `http`.
  `init` and `update` only warn, so a release already installed keeps working.

- **New installation ids start with `inst_`.** They were minted like operation
  ids, so an installation's `op_…` id was easy to mistake for one of the
  journal's operations. An installation created before this keeps its `op_` id:
  backups, fleet keys and `--confirm` go on accepting it.

- **`task run` prints the task's output only when asked.** Pass `--output` to
  get its stdout and stderr when it finishes, as before:
  `morzer task run report --output > report.txt`. `--verbose` still shows them
  as they arrive, and a task that fails shows the last 10 lines of its stderr.
  `--json` still carries both.

### Fixed

- **`morzer logs` fails when the runtime cannot produce the stream.** With the
  Docker daemon down, or a service name that does not exist, it printed nothing
  and exited 0, and `--json` reported `"ok": true`. It now exits 7 with the
  runtime's own reason.

- **Nothing to list is an empty list.** `attest log` on an installation that
  has recorded nothing exited 5; it now lists no statements and exits 0, while
  `attest verify` still refuses. Under `--json`, a listing with no entries, such
  as `backup list` or `release list`, carried `"data": null`; it is now `[]`.

- **An empty list inside a `--json` report is `[]`.** `release prune` with
  nothing to remove reported `"removed": null`. Every list in every report is
  now `[]` when empty.

- **A mistyped subcommand fails instead of printing help.** `morzer release
  verfy` printed the group's help and exited 0, even under `--json`. It now
  exits 2 with `unknown command` and suggests a subcommand when one is close;
  `morzer release` alone still prints its help.

- **A command group with no subcommand fails under `--json`.** `morzer release
  --json` printed help text and exited 0. It now exits 2 and lists the
  subcommands; without `--json` it still prints help.

- **`--json` errors name the command.** A mistyped flag or command reported
  `"command": ""` in its envelope. It now names the command the arguments
  resolve to, such as `morzer release verify` for an unknown flag.

- **`morzer doctor -v` works.** Doctor's own `--verbose` hid the global `-v`, so
  `doctor -v` was refused as an unknown flag. Both spellings now expand every
  check.

- **Flag help no longer shows an example as the flag's value.** A backticked
  word in a flag's help became its value name, so `--help` printed
  `--since 10m` and `--mode dev`. Those lines now show the value's type, or
  nothing for a switch.

- **`release show --help` names a flag that exists.** It pointed at
  `release verify --bundle`; it now names `release verify <bundle-dir>`.

- **`release archive -o` refuses a name no source would read.** The archive is
  always zstd, and morzer recognises one only by a `.tar.zst` or `.tzst`
  suffix, so `-o demo.tar.gz` wrote a file nothing could install. It now exits 2
  before writing.

- **`update --check` says what to set when it cannot list versions.** A release
  installed from a file or an HTTPS URL, with no channel, was refused with
  `file cannot list available versions`. The refusal now says where the
  reference came from, and the hint names `config set update.channel=oci://…`.

- **A refused HTTPS or OCI download names its URL, not a temporary file.** A
  corrupt download, or one whose digest did not match, was refused with the path
  of an already-deleted temporary file. It now names the reference.

- **`config unset` refuses a parameter the release does not declare.**
  `config unset typo` reported success where `config set typo=1` was refused.
  It now exits 2 and lists the declared parameters; a stale value left by an
  older release still clears.

- **`config unset` clears a stale value while another parameter has none.** A
  recorded value the release no longer declares, beside a parameter with no
  default and no value, refused every `config` change. Clearing the stale value
  no longer waits on the other.

- **Command output no longer cites RFCs an operator does not have.**
  `config settings`, `installation describe` and two refusals named an RFC by
  number, such as "See RFC 0027". The text now stands without the citation.

- **A rollback refused by preflight leaves the installation where it was.** The
  release pointer moved to the previous release before its preflight ran, so a
  refusal there left it moved while the newer release kept running. Preflight
  now runs before anything moves, and the refusal exits 3.

- **A rollback no longer refuses over a parameter only the newer release
  declares.** A value set for it made every resolve against the older release
  fail with `the release declares no parameter`. The rollback now retires that
  value, as an update retires one a new release dropped.

- **A statement no longer names a parameter its operation retired.** After an
  update or a rollback that retired a value, the signed statement still listed
  that parameter beside a configuration digest rendered without it. It now
  names only the parameters left recorded.

- **`release verify --signing-key` explains an unsigned bundle to a vendor.**
  It refused with the installation's message, telling a build machine to clear
  `require_signature`, a setting it does not have. It now says the key was
  given and the bundle is not signed, and shows the `minisign -Sm` command.

- **A value set while an update or rollback starts is retired with the rest.**
  A `config set` landing between the operation's first read and its lock, for
  a parameter the target release does not declare, stayed recorded and showed
  as stale. The retire step now decides from what is recorded when it runs.

### Security

- **A signed URL's token no longer appears in a download error.** A 404 or an
  unreachable host quoted the HTTPS URL with its query, where a signed URL
  carries its token, into the operation journal and support bundles. Errors now
  drop the query; rotate a token used this way.

## [0.9.0] - 2026-10-29

A machine can now replace the key it signs its own statements with, and its
statements say which operation verified a release's signature. A password in a
bundle URL no longer reaches the journal or a support bundle, `doctor` says when
attestations have no target to go to, a task's output no longer carries
Compose's progress, and a rollback keeps the source `update --check` asks.

Upgrading moves the installation schema from 12 to 13, with nothing to migrate.
Once a 0.9.0 manager has written an installation's state, a 0.8.x manager
refuses it rather than rewriting its release record without the new signature
check, so that machine cannot go back to 0.8.x. A bundle built for 0.8.0
installs unchanged. Four things behave differently:

- Attestation statements use the predicate `…/attestation/v2`. `attest verify`
  reads v1 and v2; a consumer validating statements against
  `schemas/morzer-attestation-v1.json` needs `morzer-attestation-v2.json` for
  new ones.
- After `installation rotate-signing-key`, a fleet roster that pins the
  machine's key reports its row as `signed-by-another-key` until the roster
  entry names the new key.
- A journal written by an earlier `update` given a URL with a password still
  holds that password on the machine. Support bundles strip it from now on;
  rotate such a token.
- With Compose 2.36 or later, the output of a task or a migration service no
  longer includes Compose's progress for the services it starts.

Statements gain `signature_verified` and `key_id` for an `update`'s own check
and `signature_verified_when_staged` for every later one. `doctor`'s
`backup.attestations-pushed` has a new description, and reports on a machine
with no backup target where it said nothing. A support bundle's journal count
includes URL passwords it removed, and `installation rotate-signing-key` has a
payload of its own. No existing field changed meaning.

### Added

- **`installation rotate-signing-key` replaces the key a machine signs its own statements with.** Retiring a key suspected of being stolen meant rebuilding the machine with `installation import`. The command mints a new key, records the old one under `signing.previous_keys` and moves the new one into place, so everything the old key signed still verifies as a predecessor's signature and never as the current key's; it repairs nothing the old key signed, and a fleet roster naming the machine needs the new key.

### Changed

- **An attestation says where a release's signature was verified.** Signatures are checked when a release is staged, and no statement said so, not even the `update` that did the checking. An `update`'s statement now sets `signature_verified` and `key_id`, and every later statement about that release carries `signature_verified_when_staged`, naming the operation that verified it. The predicate type is now `…/attestation/v2`, validated by `schemas/morzer-attestation-v2.json`; v1 statements are still read. The installation schema moves to 13, so an older manager refuses the installation rather than rewriting the release record without the check.
- **`doctor` says when a machine's attestations can never leave it.** An installation with no backup target keeps what it writes on the machine, and `doctor` said nothing about it. It now reports how many statements are on the machine and that no target is configured to push them, as information shown by `doctor --verbose` and in `--json` rather than as a warning, since nothing records whether a machine is air-gapped on purpose. The check's description now reads "attestations have left this machine", or, with no target, "attestations: no backup target to push them to".

### Fixed

- **A rollback keeps where the release it returns to came from.** The release record a rollback writes left out its source, so `update --check` on that machine afterwards had no reference to ask and needed one typed. The source the release was installed from is now carried back with it.
- **A task's output no longer carries Compose's progress for the services it starts.** `task run` printed lines such as `Container erp-postgres-1 Healthy` with the task's own stderr, and a failed migration service could quote them, because `docker compose run` writes them to the same stream. One-shot runs now set `COMPOSE_PROGRESS=quiet`, which Compose reads from 2.36; an older Compose ignores it and prints them as before.

### Security

- **A password in a bundle URL no longer reaches the journal or a support bundle.** `morzer update https://user:token@host/…` recorded the reference as typed, so the token sat in the operation journal and travelled in any support bundle sent to a vendor. The journal now keeps the URL without its password, and a support bundle strips URL credentials from every journal record, including ones written before this release. Rotate a token that was used this way.

## [0.8.0] - 2026-10-29

Three things done by hand now have commands. A release can declare tasks an
operator runs by name, `installation remove` takes an installation off the
machine, and `update` generates a secret the new release adds. A bundle author
working with an AI coding agent can give it a skill for writing bundles. Two
writes to the secret state at once no longer lose one of them, `init` keeps the
recovery key when it has no secret to write, and `exec` says when it cut a
command's output.

Upgrading changes no schema: the installation stays at 12, and a bundle built
for 0.7.0 installs unchanged. A manifest that declares `tasks:` needs
`compatibility.min_manager_version: "0.8.0"`. Six things behave differently:

- `update` generates each secret the new release declares with a generator
  and has no value for, before it converges, and an unattended update does the
  same. Such an update used to stop at `load-secrets` until somebody ran
  `morzer secret generate`; `update --generate-secrets=false` keeps that, for
  one run.
- Writes to the secret state take turns under a new lock,
  `/var/lib/<product>/manager/locks/secrets.lock`. A `secret` command run while
  another write is under way waits for it, a second or two, instead of racing
  it.
- `init` with `--recovery-recipient` on a release that declares no secrets
  creates an empty secret state for the machine's key and the recovery key,
  where it used to create none and drop the recovery key. A machine initialised
  that way by an earlier version, that has written a secret since, has no
  recovery recipient: `morzer doctor` warns, and
  `morzer secret recipients add <age-public-key> --kind recovery` adds one.
- `exec` and `task run` print a warning on stderr after output the runtime
  cut at 256 KiB a stream. Stdout and exit codes are unchanged.
- A command that prints a line longer than 4 MiB runs to completion. It used to
  block on a full pipe and be killed at its timeout.
- The journal, notifications and attestations can carry two new operation
  types, `task` and `remove`, and a task's container sees `PHASE=task`.

`exec --json` carries `truncated` when the output was cut, and `task list`,
`task run` and `installation remove` have payloads of their own. No existing
JSON field changed.

### Added

- **A release can declare tasks an operator runs by name.** Filling a sandbox with demo data, unlocking a user or rebuilding an index meant `docker exec` by hand: knowing the Compose project's labels, naming the entrypoint wrapper that loads `*_FILE` secrets, and having the container running, with nothing journalled and nothing stopping a sandbox's seed on production. A manifest's new `tasks:` names a service, a command, whether an operator may append arguments, and the machine modes it may run on. `morzer task list` shows them and whether this machine may run each; `morzer task run <task> [-- args...]` runs one as a one-shot container of the service, through its entrypoint, starting its dependencies, as the operation `task`: under the deployment lock, journalled with its arguments scrubbed of known secret values, attested and notified. A task whose `modes` leave out this machine's is refused by name before anything runs, and `--force` does not override it. The task's output is printed when it finishes, its stdout on stdout, and the invocation exits with the task's own exit code. A manifest with tasks needs `compatibility.min_manager_version: "0.8.0"`, so an older manager says it is too old.
- **`installation remove` takes an installation off the machine.** Nothing removed one, so retrying a failed first install, changing a mode fixed at creation, or retiring one of several products on a host meant deleting units, containers and directories by hand, with a glob that could reach another product's units and no record that it happened. The command runs as an operation, under the deployment lock, journaled step by step and plannable with `--dry-run`. It removes the units, the containers, the releases, the images no release left on the machine names, the rendered secrets, the configuration, the signing key and the installation record. By default it keeps the named volumes, the data and backup directories, the attestations, the journal, the secret state and the machine key, which unlock the kept data, and says where each is. `--purge` removes those too, leaving only the removal's own journal record and attestation. Nothing on a backup target is removed, and the removal's own attestation is pushed there. It needs `--force`, and on a production installation `--confirm <installation-id>` as well. A machine left by a failed `init` is cleaned with `--product` and `--force`. The removal is attested and pushed like other operations, and the journal is renamed to `operations-removed-<operation-id>.jsonl`, so a later `init` starts with an empty one.
- **`update` generates a secret the new release adds.** Only `init` generated secrets, so a release declaring a new secret with a `generator` stopped every existing machine at `load-secrets` with `required secret(s) not set`, and an unattended machine retried the same failure every tick until somebody ran `morzer secret generate` by hand. An update now generates, before it converges, each secret the new release declares with a generator that has no value and that the release being replaced did not declare; the step names them, a plan names what it would generate, and no value is printed or journaled. A secret both releases declare and nobody set stays unset, a new one with no generator still stops the update, and `update --generate-secrets=false` leaves the new ones to you. A value generated by an update that then fails is kept, so the retry uses the same one. `apply` and `rollback` generate nothing.
- **A skill for AI coding agents that write a release bundle.** An agent asked to author a bundle guessed at fields and conventions the documentation covers. The repository now ships `morzer-bundle-authoring` in the Agent Skills format, installed with `npx skills add`; it gives the agent the verify loop and the decisions a passing verify cannot catch, and sends it to the right page for each part of the bundle. The documentation build checks every command, long flag and link it names.

### Fixed

- **`exec` says when it cut a command's output.** The runtime keeps the first 256 KiB of each of a command's streams, and `exec` printed that much as if it were all of it, so `morzer exec db -- pg_dump > dump.sql` could write a dump cut short with nothing on the terminal to say so. A warning on stderr now follows output that was cut, and `--json` carries `truncated: true`; `task run` does the same. The exit code is still the command's own.
- **A command that printed a line longer than 4 MiB no longer stalls until its timeout.** The manager stopped reading a command's output at such a line, so a hook, migration service, `exec` or task that went on printing blocked on a full pipe and was killed at its timeout. The rest of the output is now read and dropped, and the output is reported as cut.
- **Two writes to the secret state at once no longer lose one of them.** Every write decrypts the whole state, changes it and encrypts it back, and nothing stopped two from overlapping, so the later one saved over the earlier one's change: a `secret set` while an update generated a secret its release adds, two `secret` commands in parallel, or a script setting several values at once. Writes now take turns under a `secrets` lock, and reading takes none.
- **`init` keeps the recovery key when it has no secret to write.** On a release that declares no secrets, `init` put off adding `--recovery-recipient` until the first secret was written and kept the key nowhere, so the state that first write created could be opened by the machine's key alone. `init` now creates the state for both keys at once. A machine initialised that way by an earlier version, with secrets written since, has no recovery recipient, and `morzer doctor` warns about it; `morzer secret recipients add <age-public-key> --kind recovery` adds one.

## [0.7.0] - 2026-10-26

Fixes found by rehearsing the whole lifecycle on rebuilt and unattended
machines. An unattended update now takes its pre-update backup, a timer runs
when it is installed rather than at the next boot, and a networked machine
pulls the image its backups read volumes through. A rebuilt machine needs no
`init --repair` after its import. A release that migrates with a service now
has a known database schema, and keeps a failed migration's last lines of
output in the error.

Upgrading changes no schema: the installation stays at 12, and a bundle built
for 0.6.0 installs unchanged. Five things behave differently:

- `installation import` installs the systemd units, as `init` does. On a host
  running systemd where the manager does not run as root, it now fails at that
  step; `--install-units=false` opts out.
- An `apply` or `update` that pulls the release's images from a registry also
  pulls the pinned volume helper image, and an `update` pulls it before its
  pre-update backup. A registry or mirror that does not carry it is a warning,
  not a failure.
- A release that migrates with a service and declares
  `database_schema_produces` has that schema recorded after its next
  successful converge. The schema checks of `rollback`, `update` and the
  unattended gate, skipped until now, then run against it, so an unattended
  update that went ahead on 0.6.0 can now be held for a person.
- Timers installed by 0.6.0 or earlier are enabled and not started, and
  `config set` does not start them. `morzer init --repair`, or a reboot, does.
- `release verify` prints a warning, and still exits 0, for a release that
  migrates with a service and declares no `database_schema_produces`.

No JSON output changed.

### Fixed

- **A release that migrates with a service never had a known database schema.** A migration run as a one-shot container cannot report the schema it leaves, so the installed schema stayed 0, and `rollback`, `update` and the unattended gate skipped their schema checks. When a migration service succeeds and no step reported a schema, the release's `database_schema_produces` is now recorded as the schema it left. A schema a hook reports still wins over the declaration. `release verify` warns, and still exits 0, when a release migrates with a service and declares no `database_schema_produces`. (#143, RFC 0033)
- **A re-apply reset a known database schema to 0.** The schema recorded after a converge came from that run's migrations alone, and a migration that reported none, such as one run as a service, recorded 0. So an `apply`, including the one at every boot, could forget the schema an earlier migration had reported, and `rollback`, `update` and the unattended gate then skipped their schema checks. A converge of the installed release that reports no schema now keeps the recorded one. An update still records only what its migrations report, because a new release's migrations may have moved the schema. How a migration service reports the schema it leaves is proposed in RFC 0033.
- **A networked machine's first backup could refuse for want of the volume helper image.** Backups read volumes through a pinned `busybox`, and nothing pulled it: `apply` pulled only the release's images, and a backup refuses rather than pulls on purpose. So unless somebody had acted on `doctor`'s warning, the first backup failed with `the volume helper image … is not on this machine`, the pre-update backup included. An `apply` or `update` that pulls the release's images from a registry now pulls the helper as well, and an `update` pulls it before its pre-update backup, so a machine that lost it, to `docker image prune -a` for example, is not refused. A failed helper pull is a warning and does not fail the operation. A release whose images all travel in the bundle pulls nothing, so an offline machine still preloads it by hand, as `doctor` says.
- **A failed migration service's output was lost unless `--verbose` was passed.** A `runtime-service` migrate step that exited non-zero reported only its exit code, and the hint sent the operator to a log that did not hold the output. The container is removed when it exits and the journal keeps no output, so a unit started by systemd, which runs without `--verbose`, lost the migration's error entirely. The error now quotes the last lines the container printed, as a failed hook's does, taken from both streams in the order they arrived, so a migration that reports its failure on stdout is not quoted as Compose's own progress on stderr.
- **`secret set` exited 6 before the first `apply`, though the value was stored.** `init` makes the release current, so the restart after a secret change rendered every secret the release declares, and refused over a required one the operator had not set yet. A release needing two values only the operator has could not be given the first without exit 6, which a script under `set -e` reads as the value not being saved. `set`, `generate`, `rotate` and `edit` now restart nothing, and render nothing, when the deployment has no containers at all. When the render or the restart fails on a deployment that has them, the error now says the change was stored, and the exit code still says which failed.
- **A timer that `init` or `config set` installed did not fire until the next reboot.** The backup, update and fleet timers were enabled and never started, so `systemctl list-timers` showed no next run and the schedule an operator had just set waited for a boot. A timer is now started when it is enabled. The product's own service is still only enabled, because starting it runs `apply --startup`. A timer an operator disabled stays stopped. On a machine set up by an earlier version, `morzer init --repair` starts its timers, and so does a reboot.
- **A failed `init --repair` removed the units it had found installed.** When installing the units failed, the undo removed every unit the product manages rather than only what the failed install had created, so a timer that would not start, or an `enable` that failed, took the product's service file with it. Only a completed install is undone now; a failed one already reverses its own changes. Separately, an install interrupted part-way now still stops and disables what it had started and enabled before removing the files it wrote.
- **`update --check` refused on a machine installed from a registry until its first update.** `init --release oci://…` recorded no release source, so the bare check said `this installation has no recorded release source`, even with `update.channel` set. `init` now records the ref it installed from, as `update` does. A machine with no recorded source, or one that cannot list versions such as a local path, now checks the repository of `update.channel` when one is set. A ref passed to `--check` is still used as given. A machine installed before this change still has no recorded source; setting `update.channel`, or one update from a ref, gives it one.
- **Attestation counts mixed two units with more than one target.** `doctor` and `attest push` counted each statement once per target that lacked it, and reported that against a total of statements, so two targets after five operations read `10 of 5 attestation(s) are only on this machine`, and the push that closed the gap reported ten. Every count is now of statements: `5 of 5 attestation(s) are missing from at least one of 2 targets`, then `pushed 5 attestation(s) to 2 targets`. With one target, `doctor` still says `only on this machine`. The per-target `missing` and `pushed` fields of `attest push --json` were already per target and are unchanged.
- **`attest verify --against-live` reported a migration service's image as missing.** A release that migrates with one-shot services, `flyway` in a container for example, attests their images, and those services exit by design once the migrations are done. So the check failed with exit 3 on every healthy machine running such a release, and could not serve as a cron or CI gate. An image that only the release's `migrate` services run is no longer expected to be running. An image that a service the deployment starts also runs is still reported when nothing runs it.
- **A machine rebuilt by `installation import` needed an `init --repair` nobody was told to run, and the remedy `doctor` printed for it failed as printed.** The import minted no signing key, so the first `update` or `restore` minted one that installation state never recorded, and it installed no systemd units, so the service and the timers stayed missing. It now mints and records the signing key, keeping the lost machine's as its predecessor, and installs the units as `init` does; `--install-units=false` opts out. Separately, `init --repair` now finds the installation the way every other command does, so `--product` is needed only on a machine with several, and secret state that already has a recovery recipient needs neither `--recovery-recipient` nor `--no-recovery-recipient`. (#135)
- **An unattended update could never take its pre-update backup.** `update --unattended`, which the update timer runs, did not wire the backup engine that a manual `update` wires. With `update.auto_apply` on and the pre-update backup left on, every tick that found a release to install failed at that step with `no backup engine is configured`, exit 10. A tick now takes the same pre-update backup a manual `update` does.

## [0.6.0] - 2026-10-20

Two things that live on the machine. A pruned release's images now leave the
store with it, on `release prune` and on dev mode's automatic prune, so a dev
machine following a channel no longer fills its disk one build's images at a
time. And a secret can be given to the user its container runs as, so an image
that does not run as root reads its Compose file secret without `user: "0:0"`.

Upgrading changes no schema: the installation stays at 12, and a bundle built
for 0.5.0 installs unchanged. Three things behave differently:

- The first prune after upgrading also removes the images of the releases it
  prunes. It removes only names that no release left on the machine uses, in
  any installation, and never forces a removal. While any release directory
  on the machine cannot be read, it removes no image at all. Images left by
  earlier prunes stay; the `release prune` reference says how to clear them
  by hand.
- `release prune` takes the deployment lock. A script that runs it while an
  `update` of the same installation holds the lock is now refused with exit 4,
  unless it passes `--wait`.
- A bundle whose secret schema declares `owner` needs
  `compatibility.min_manager_version: "0.6.0"`, and a manager running as root
  to apply it. A manager on macOS refuses `owner`, and user-namespace
  remapping and rootless Docker are not handled.

The JSON changes are additive: `release prune --json` gains `dry_run` and
`images`, and `secret render --json` gains `uid` and `gid`.

### Added

- **`release prune` removes the images of the releases it prunes.** A release directory went and every image the runtime pulled or loaded for it stayed, so a dev machine following a channel, which prunes after every update, filled its disk one build's images at a time. The pruned releases' images now go with them, on both `release prune` and dev mode's automatic prune. A name stays when any release left on the machine, in any installation and whatever its role, still names it; spellings the daemon treats as one name, such as `postgres@sha256:…` and `docker.io/library/postgres@sha256:…`, count as one. Nothing is forced: a name a container uses is reported as kept, and the prune still succeeds. If any release directory on the machine cannot be read, no image is removed and the report names the directory. Images left by earlier prunes are not reclaimed; the `release prune` reference says how to clear them by hand.
- **A secret can be given to the user its container runs as.** Every rendered secret was `0400` and the manager's, which is root, and Compose ignores `uid`, `gid` and `mode` on a file secret, so a service whose image runs as another user, as distroless and most hardened images do, could not read the secret it was given. A declaration in the secret schema now takes `owner: "65532"` or `"65532:65532"`, numeric only, and every render gives the file to that user: `apply`, an update and its restore, `secret render`, and a rotation. The mode stays `0400` and the directory `0700`. A manager that cannot give the file away refuses with exit 6, naming the secret, rather than render a file the container is refused; a manager on macOS refuses every `owner` for now. A schema using `owner` needs `compatibility.min_manager_version: "0.6.0"`, so an older manager says it is too old. `secret render` and its `--json` show each file's owner as `uid` and `gid`.

### Changed

- **`release prune` takes the deployment lock**, so it waits for or refuses beside an `update` of the same installation, and honours `--wait`. Its `--json` output gains `dry_run`, without which a plan and an act read the same, and `images` with what was removed, what was kept and why, and why removal was skipped.

## [0.5.0] - 2026-10-19

Most of this release is about the data the manager decides to remove. A failed
`update` no longer deletes a secret the running release still reads,
`backup --no-push` no longer prunes the backup targets, and an operation queued
behind the deployment lock refuses a plan made for a release that has since
moved. Only the newest three pre-update backups are kept past retention, where
every one was, which filled the disk of a machine that updates often. A manifest that names an operation the manager
never runs, or gives a `runtime-service` step to anything but `migrate`, is
refused when it loads instead of doing nothing or failing at `apply`.
Notification targets are set with `notify target add`, and a migrate step is
told which operation is running it.

Upgrading moves the installation schema 11 → 12 on the first read and converts
nothing. Going back is not automatic, because a 0.4.x manager declines the
installation rather than dropping `update.randomized_delay` and
`retention.pre_update_backups`. Three more things change on upgrade:

- The first backup or update after upgrading prunes the pre-update backups
  beyond the newest three, locally and on backup targets. To keep more, run
  `morzer config set retention.pre_update_backups=<n>` straight after
  upgrading, before the next scheduled backup or update.
- A bundle that loaded under 0.4.0 may now be refused. `operations` may name
  only `migrate`, `smoke_test`, `backup` and `restore`, and only `migrate` may
  be a `runtime-service` step. Either mistake was a step that never ran or one
  that failed every time it was reached.
- A migrate step or smoke test that branched on `OPERATION_TYPE=apply` now
  sees `update` or `rollback` on those operations, with `PREVIOUS_VERSION` set.

### Added

- **A migration service is told what is running it.** A `runtime-service` migrate step received none of the hook ABI's variables, so it could not tell an update from a re-apply or learn the version it was migrating to. It now gets the ones that mean the same inside a container: the product, installation and operation ids, `OPERATION_TYPE`, `PHASE`, `RELEASE_VERSION`, `PREVIOUS_VERSION`, `LOG_LEVEL` and `DRY_RUN`. Host paths and `RESULT_FD` are left out, so a service still reports its schema through `database_schema_produces`.
- **`backup.before_update`: a dev-mode machine can stop taking pre-update backups.** The installation's `skip_backup_before_update` was honoured by `update` but no command could set it, so a sandbox following a channel every ten minutes took a full backup before every update. `morzer config set backup.before_update=false` turns it off on a dev-mode machine. A production machine refuses, because that backup is what a failed migration is recovered from; `update --skip-backup --force` still skips it for one update.
- **`update.randomized_delay` sets how late an update tick may run.** A production update timer always waited up to 1800 seconds at random, whatever `update.schedule` said, and a dev-mode one never did. Set a duration in whole seconds, such as `10m`, or `0` for none; unset keeps those defaults. `morzer status` shows the delay beside the schedule.

### Changed

- **Only the newest pre-update backups are kept past retention.** Every pre-update backup was exempt from pruning forever, so a machine that updates every few minutes kept a full backup per update until its disk filled. Now the newest three are exempt, and older ones are pruned like any other backup, locally and on backup targets. A successful update now applies retention too, after its pre-update backup, so a machine that only updates is pruned as well. **The first backup or update after upgrading prunes the older ones already there**, unless it is a backup run with `--no-prune`. Change the three with `morzer config set retention.pre_update_backups=<n>`; the newest is never pruned. Installation state moves to schema 12, so an older manager refuses it rather than dropping either setting.
- **`morzer notify target add|remove|list`: notification targets are set by a command.** The notifications page said to configure them in `installation.yaml`, which is a report the manager rewrites, and nothing else wrote them. A target is checked when it is added, and nothing is sent to it: the URL must be `https` with no password in it, and every secret it names must be set and well formed. A URL kept in a secret is named by the target's `--name` wherever it is shown. `status` names the targets, and `doctor` warns about one whose secret has gone, which was dropped with only a log line.

### Fixed

- **`morzer exec` passed a stopped service's failure off as the command's.** The check that the service is running and the exec itself are two calls, so a container could stop between them. Compose then exited 1 with `service "db" is not running`, and `exec` exited 1 as if the command had failed. A failed command now checks the service again, and a service that is no longer running is refused with exit 7 and its state, as it is before the command runs. Whatever the command printed is still printed.
- **`morzer exec` refused a scaled service whose first instance was down.** The check read only the first instance listed, so a stopped `app-1` refused the command although `app-2` was up and Compose would have run it there. A scaled service is now refused only when none of its instances is running.
- **A failed update could delete a secret the running release still reads.** An update that failed before starting anything, on an image pull for example, left the old release's containers running against the new release's rendered secrets. Rendering removes any secret the release does not declare, so one only the old release declares was gone, and an old container that restarted could not read it. The update now renders the old release's secrets back as it rolls back. If that fails, the update stops at exit 12 instead of 11.
- **An operation that waited for the deployment lock ran a plan made for a release no longer installed.** `apply`, `update`, `rollback`, `backup` and `restore` read the current release before taking the lock. With `--wait`, the operation they queued behind could move it, so an update queued behind another update to 1.3.0 journalled `from 1.2.0` and told its hooks `PREVIOUS_VERSION=1.2.0`, and an `apply` queued behind a rollback re-converged the release just rolled off. Each now reads the release again once it holds the lock, and refuses with exit 2 if it changed, naming the release now installed. So does a change to the database schema the release recorded, and, for a rollback without `--to`, a change to the previous release. Run the command again to plan against what is there now.
- **A migrate step and the smoke test were always told the operation was `apply`.** `OPERATION_TYPE` was `apply` and `PREVIOUS_VERSION` was absent on every run, so an update from 1.2.0 looked like a re-apply. They are now told `update` or `rollback` and the version being replaced. A first install is still `apply`, as the hook ABI reference now says.
- **`backup --no-push` pruned the backup targets.** A local-only backup copied nothing to the targets but still applied retention there, removing their oldest backups to make room for one that never arrived. Retention on a target now runs only when this run's backup reached it, as an update's already did.
- **A backport release would have replaced the installer at the site root with its older copy.** Every docs release published `install.sh`, and now `schemas/`, at the site root, so tagging 0.3.5 after 0.4.0 would have served 0.3.5's installer and schemas to everyone. Only a release that moves the documentation's `latest` alias publishes them now. The nightly check compares the published schemas with the newest release, as it already did `install.sh`.
- **The update timer fetched a private `oci://` channel without credentials.** systemd sets no `HOME` for the manager's units, and the registry client looked for the Docker configuration only under `HOME`, so it went anonymous and the registry refused it, while `docker compose pull` in the same run found root's login through the password database. The manager now finds the configuration the way the `docker` CLI does: `DOCKER_CONFIG`, then `HOME`, then the password database.
- **An operation under a name the manager never runs is refused.** `operations` accepted any name, so a misspelled `smoke-test:` or an invented `post_migrate:` loaded cleanly and never ran, and the bundle's customer got no smoke test and no error. `preflight`, which the manifest reference listed as looked up, was never run either. A manifest may now declare only `migrate`, `smoke_test`, `backup` and `restore`, and **a bundle declaring any other operation, `preflight` included, is now refused** with the field named and the four listed. The published manifest schema closes the names the same way, so an editor underlines one before the manager sees it.
- **The schema URL in every scaffolded manifest returned 404.** `release new` writes a `yaml-language-server` modeline naming `https://morzecrew.github.io/morzer/schemas/selfhost-v1alpha1-manifest.json`, which is also the schema's own `$id`, and nothing published the schemas there: the documentation site is versioned, and they lived only in the repository. Each docs release now publishes `schemas/` at the site root beside `install.sh`, so an editor following the modeline gets the schema.
- **The publishing page told you to configure signing keys by editing `installation.yaml`.** That file is a report the manager writes, and an edit to it changes nothing, so a machine set up from the page required no signature from your key. The page now shows `init --signing-key … --require-signature` and `morzer release trust add`. The updating, backups, parameters and release-command pages treated the same file as configuration and are corrected too, and the hook ABI page no longer lists `preflight`, `pre-update` and `post-update` as phases a hook runs in: they are reserved, and no release runs one.
- **A `runtime-service` smoke test, backup or restore is refused when the bundle loads.** Only `migrate` can run a one-shot container. The other three handed the step to the hook runner, which a `runtime-service` step gives no command, so a `runtime-service` smoke test failed every `apply` that reached it with an internal error, a restore failed the same way, and a backup was refused only once one ran. The manifest now refuses a `runtime-service` under any operation but `migrate`, naming `hook` as what the others support.

### Security

- **A refusal no longer sends a bundle's control characters to the terminal.** A manifest, installation or secrets refusal names the field at fault, and a field under a map, such as an operation, a runtime or an extension, is named by its key as the bundle wrote it. A key carrying an escape sequence reached the terminal raw, so a release could clear the screen or rewrite what the operator read. A refusal holding a character that is not printable is now written escaped, `\x1b` rather than the character itself.

## [0.4.0] - 2026-10-17

Most of this release is about what a failed `update` leaves behind. The previous
release's services now come back up with their own secrets; an update whose
migrations left a database the old release cannot read stops at exit 12 instead
of reporting a rollback that did not happen; an unattended update that failed is
tried once rather than on every tick; and a failed `apply` or `update` no longer
removes the secrets running containers read. The update timer gets a real
maintenance window, `update.schedule`, after the documented drop-in turned out to
add a trigger rather than narrow one. `release trust` rotates signing keys
without re-creating the installation, and `operations.migrate` may list several
steps.

Upgrading is automatic: the installation schema moves 10 → 11 on the first read
and converts nothing. Going back is not, because a 0.3.x manager declines the
installation rather than dropping `update.schedule`. If you followed the old
unattended-updates page and added an `OnCalendar=` drop-in to the update timer,
remove it and set `update.schedule` instead. A bundle whose `operations.migrate`
is a list declares `min_manager_version: "0.4.0"`, which a 0.3.x manager refuses
as needing a newer manager.

### Added

- **`morzer config set update.schedule`**: when the update timer follows the channel — and installs, if `update.auto_apply` allows — as a systemd `OnCalendar` expression. This is the maintenance window RFC 0016 always said `OnCalendar` was, and nothing let you set it: every installation ticked daily at 03:30. Unsetting it returns to that default. A sandbox that should follow `main` within minutes sets `*:0/5`.
- **`morzer status` shows the update channel a machine follows**: when the timer looks at it, and whether it installs what it finds or only stages it. A channel set while `update.check` is off is reported as not polled, since no timer exists then. Until now the schedule was visible only in the unit file.
- **`morzer release trust add|remove|list`: the keys a release must be signed with can change after `init`.** Rotating a vendor key used to mean re-creating the installation. Trust the new key, install a release it signed, then remove the old one. A key is parsed before it is trusted, adding one already trusted changes nothing, and the last key cannot be removed while a signature is required, which `update.auto_apply` also needs.
- **`operations.migrate` may list several steps**, run in order before services start, on `apply` and every `update`: migrations, then the application's own bootstrap, for example. A failure in any of them stops for manual intervention as a failed migration always has. A manifest using a list declares `compatibility.min_manager_version: "0.4.0"`, so an older manager refuses it as needing a newer manager instead of reporting a malformed operation.

### Changed

- **Building from source needs Go 1.26 or newer.** The `golang.org/x` modules moved their `go` directive to 1.26.0 together, and that directive is a requirement rather than a preference, so taking any of their updates raises this floor. Published binaries are unaffected.
- **A dev-mode installation's update timer has no `RandomizedDelaySec`.** The half-hour spread exists so a vendor's registry does not see every customer at once, and a sandbox polls its own vendor's registry; with it, a five-minute schedule ticked every five to thirty-five minutes. Production timers keep it whatever the schedule.
- **Installation schema 10 → 11**, for `update.schedule`. Migration is automatic and converts nothing. The bump is for the write path, as schema 7 was for `policy.backup_schedule`: without it, an older manager's `config set` would drop the field and its next reconciliation would put the timer back on 03:30 without saying so. With it, an older manager declines the installation instead.
- **`init --dry-run` refuses a bundle the real run would refuse.** It reported "would create an installation" for a manifest the next command rejected. It now validates a local bundle's manifest and exits 2 naming it, as the run would, and `--json` carries `manifest_validated`. A remote reference is still not fetched for a plan, and the plan now says it did not validate the manifest instead of staying silent.
- **Release notes print as the vendor wrote them.** Where a bundle's `RELEASE.md` is shown, `update --check` among them, it is no longer styled or reflowed: reflowing broke the fenced command blocks an operator copies. Dropping the renderer took ten modules out of the build and 6.7 MB out of the binary.

### Fixed

- **A failed `apply` or `update` removed the secrets of running services.** When an `apply` failed after starting services, for example on a health check that never passed, its rollback deleted the rendered secrets while those containers kept running, so any that restarted could not read them. Every boot runs an `apply`, so a database slow to come up after a reboot was enough. The same happened to services already running when an `apply` or `update` began, if it failed before starting anything, for example on an image pull. The secrets now stay whenever services may be reading them; an operation that fails with nothing running still removes them.
- **A failed unattended update was installed again on every tick.** The staged release stayed staged and nothing recorded that installing it had failed, so each tick took another pre-update backup, which retention never removes, ran the migrations again, and failed again. The tick now tries a release once: after a failure it leaves the release alone until the channel moves or an operator runs `morzer update --to <version>`, and `status` says so. A tick also does nothing while an operation waits for manual intervention, where it used to fetch and stage first.
- **`init` accepted a `--signing-key` that is not a minisign public key.** Only its presence was checked, so a typo surfaced at the first update, after the installation had been created around it. The key is now parsed before anything is created.
- **A migration run as a `runtime-service` could not reach the database on a first install.** It ran with `docker compose run --no-deps`, and migrations run before services start, so nothing had started the database it migrates. Its `depends_on` services are now started first, and any condition it names is waited for. On an update, a dependency whose configuration changed is now recreated before the migration rather than after it.
- **A migration service that exited 2 stopped the deployment for manual intervention.** Exit 2 means "nothing to do" under the hook contract, and the runtime adapter already returned it as data for that reading. It is now treated as such.
- **A failed update left the new release's containers running.** Compensation put the release pointer, configuration and secrets back, but not the services, so the new release's containers ran against the old release's configuration until somebody ran `apply` — on an unattended machine, until the next boot. When the update got as far as starting services, it now brings the previous release back up with its own secrets and waits for its health checks; if that fails too, the update ends at exit 12 with both failures in its error. Restored configuration files also keep their own mode instead of coming back as 0640.
- **An update that failed after its migrations reported a rollback that had not happened.** When a step after `migrate` failed — a service that would not start, a health check that never passed — the update compensated back toward the release that was running and exited 11, "earlier changes were rolled back", although the database stayed migrated. The old release was left recorded at its old schema over a database it could not read, nothing was flagged, and the next `apply`, including the one every boot runs, ran its migrations against it. Now, when the migrations leave a database that release cannot read (judged as `rollback` judges it), the update stops at exit 12 without rolling back, leaving the new release's configuration and containers in place, and the error names the way forward (`update --to <version>`) and the way back (the pre-update backup).
- **A schedule systemd cannot parse is refused instead of stored.** `config set backup.schedule`, `config set update.schedule` and `init --backup-schedule` accepted any single line, so a typo such as `every 5m` exited 0 and left a timer systemd would not load: no scheduled backups, or no unattended updates, and nothing said so. The expression is now checked with `systemd-analyze calendar` on the machine that will run it, before anything is written. A host without `systemd-analyze` accepts the value unchecked, as before.
- **The published manifest schema rejected every bundle this manager accepts.** `schemas/selfhost-v1alpha1-manifest.json` still required the `runtime:` block that stopped being read in 0.3.0, and did not require the `runtimes:` the manager refuses a manifest without, so an editor following `$schema` or a CI validating against the file failed a valid bundle. It now requires `runtimes` and no longer offers `runtime`, and refuses an empty `runtimes`, `images` or runtime `files` as the loader does. Tests remove each top-level key of a manifest in turn, and empty each of those three, and fail when the loader and the schema disagree.
- **The documented maintenance window did not narrow anything.** The unattended-updates page told you to add `OnCalendar=Sun *-*-* 04:00:00` to the update timer, and a drop-in's `OnCalendar=` *adds* a trigger to the one in the unit — so updates ran on Sunday morning and every night as well. Remove any such drop-in and use `update.schedule` instead.
- **`apply --dry-run` and `update --dry-run` described a plan in the past tense.** They printed "demo 1.2.0 applied" and "updated demo from 1.2.0 to 1.2.0" beneath the line saying nothing was changed. They now say what they would do, as `init --dry-run` already did.
- **A manifest refusal named a temporary copy instead of the bundle you passed.** A plan, or an install from an archive, read the manifest from a staging directory and named `/tmp/morzer-plan-…/manifest.yaml`, which was gone before you could look. It now names the `--release` path or the archive.
- **`installation.yaml` could describe a change the manager never recorded.** It was written before the state store, so a refused state write left the report ahead of the record, and every backup copies the report, so a later restore brought back as true an installation that was never recorded. The state is written first now: a failure can only leave the report stale, and the next successful save rewrites it.

### Security

- **A release reference's password could reach the update timer's journal.** When a reference was refused, as malformed, as plaintext `http`, or as a `file://` URL naming a host, the error quoted it in full, password included, and a malformed one twice. `config set update.channel` refuses such a channel, but a state file edited by hand, imported or restored could still carry one, and the timer then logged its password on every tick. The refusal now quotes the reference without its password, or withholds a malformed one entirely when it has userinfo. The https source's own errors, a 404, a refused login, an unreachable server, quoted the URL with its password too, and now leave it out, as they do a malformed redirect that echoes it back.
- **An `oci://` reference carrying a username and password is refused.** The registry source takes its credentials from `docker login` and read userinfo as part of the repository name, so the password authenticated nothing and appeared only in error messages. Remove it from the reference and log in to the registry instead.
- **A release's notes could write to the operator's terminal and clipboard.** A bundle's `RELEASE.md` reached the terminal byte for byte, so an escape sequence in it, such as one that sets the clipboard, ran the moment you ran `update --check`, and the same bytes went into notification bodies. Terminal control sequences and bare control characters are now stripped from notes in every output mode, before they reach a notifier.

## [0.3.0] - 2026-08-21

The manifest gains a runtime dimension. `runtimes:` names the substrate a bundle
is written for and carries that runtime's files, profiles and options — Compose
is still the only runtime this manager drives, so what changed is that a bundle
now says so rather than the manager assuming it. An installation is fixed to its
runtime when it is created and never transitions.

**A bundle written for 0.2.0 does not install on this release.** The `runtime:`
block stopped being read: move its files under `runtimes.compose.files`, any
`runtime.project` under `runtimes.compose.options.project`, and raise
`compatibility.min_manager_version` to `0.3.0`. The refusal names all three, so
a bundle meeting this manager is told what to write instead of failing as an
unrecognised field. This is a withdrawn compatibility promise rather than a
moved date — `runtimes:` ships here for the first time, so 0.2.0 and earlier
read only the old spelling and this release reads only the new one. No version
ever read both, which is why the grace period first announced for 0.4.0 was a
window no release could have opened.

Upgrading is automatic — the installation schema moves 8 → 10 on the first read
and converts nothing. Going back is not, and here the refusal earns its keep: an
older manager meeting a state file that names a runtime it has never heard of
has exactly one adapter and would drive the installation with it, operating the
wrong substrate while reporting success.

### Added

- **A release declares which runtimes it supports, under `runtimes:`.** Each key names a runtime and carries that runtime's own files and profiles, so a bundle states the substrate it is written for instead of leaving the manager to assume the only one that has ever existed. An installation records the runtime it was created against and never transitions to another, which is what lets a later manager tell a machine that chose Compose from one that predates the question being askable. A release declaring more than one runtime is refused at `init` rather than chosen between, because choosing needs a second adapter to choose with and that arrives alongside it.

- **A release can set per-runtime options with `runtimes.<name>.options`.** The compose runtime reads `project` there — the namespace its volumes, networks and containers live in — and defaults to the product name. The manager carries these without interpreting them, and the runtime refuses a key it does not understand.

- **`morzer doctor` reports the runtime an installation is fixed to**, and fails when this manager drives a different one. There is no fix on the machine, since a runtime never transitions, so the check names the two ways out instead. With no installation yet, it asks the runtime which tools `init` will need.

- **A support bundle is signed, and `morzer support inspect` reads one back.** The signature is this installation's own key and lands beside the archive as a `.minisig`, checkable with `minisign -Vm <archive> -P <key>` like any release. It covers the file that leaves rather than the plaintext inside it, so an encrypted bundle's origin can be established by whoever receives it *before* anything decrypts — and by an intake holding no recipient key at all. A machine that has never minted a key still writes the archive, unsigned and saying so, because withholding evidence from the installation that has the least of it is the wrong failure.

- **`morzer support inspect` will not tell you a bundle is authentic on the bundle's own say-so.** The archive names the key that signed it, and that name proves nothing: whoever wrote the archive wrote the name beside the signature they made. So the check runs against this installation's recorded keys when you inspect your own archive, or against `--key` when somebody sent you one — a key you got from the operator rather than from the file. With neither, it prints the claimed key and says the signature was not checked. Nothing is extracted: an encrypted bundle is read in memory, so inspecting one leaves no readable copy behind.

### Changed

- **A planned operation's steps report `planned` rather than `pending` in `--json`.** A dry run's steps were never going to run, and `pending` means not yet, so the record was the one part of the output still claiming work was owed. The operation status is unchanged at `succeeded`: planning is what succeeded.

- **`morzer release new` scaffolds a bundle using `runtimes:` rather than the `runtime:` block this release stops reading**, and declares the manager version that spelling needs. A bundle scaffolded now therefore requires 0.3.0 or newer, which is stated by the manifest rather than discovered as a decoding error.

- **A release that changes a runtime option an installation was created with is refused.** Under Compose the project prefixes every volume, so such a release would bring the product up against storage nothing has written to and leave the real data unreferenced. The way through is a backup, a fresh `init` and a `restore`.

- **`<PRODUCT>_COMPOSE_PROJECT` is supplied by the runtime rather than by the core hook ABI.** Unchanged for every Compose installation, and absent under a runtime that has no projects instead of carrying a value it cannot mean. Hooks that need it should test for it.

- **`morzer installation import` refuses an export whose runtime this manager does not drive**, before anything on the new host is created. A runtime is fixed when an installation is created and never transitions, so importing one this binary cannot operate would rebuild a machine no command could use.

### Removed

- **The `runtime:` manifest block is no longer read.** A bundle carrying it is refused, naming what to write instead: files under `runtimes.compose.files`, `project` under `runtimes.compose.options.project`, and `min_manager_version` raised to `0.3.0`.

### Fixed

- **A release bundle no longer carries the vendor's version-control directory.** `release build` summed and `release archive` packed whatever sat in the bundle directory, so a bundle built inside a git repository shipped `.git` — history and `.git/config` included — under the signature. Bundles already published are unaffected and still verify.

- **`morzer init --release <bundle>.tar.zst` works without `--product`.** Reading the product name from an archive's manifest built a path inside the archive file, so the primary install path failed on a valid bundle. The manifest is now read from the archive's first entry, which the format guarantees is the manifest.

- **The init wizard offers the profiles of a bundle written with `runtimes:`.** It read the deprecated block directly, so from the moment the new spelling existed it offered nothing — indistinguishable from a release that declares no profiles.

- **A release that spells out a runtime option already in force is no longer refused.** An installation with no `project` runs under its product name, so a release naming that same value changes nothing, and dropping such a line is equally harmless. A value that really changes the namespace is refused as before.

- **`morzer init --dry-run` names the product it would create.** The summary read the installation out of engine state, which a plan never populates, so it closed with `installation  created for` — two empty slots and a creation claimed in the past tense, directly beneath the line saying nothing had changed. Under `--json`, `data.product` was empty for the same reason. `--repair` says *repaired* rather than *created* on both paths too: a repair on the wrong machine and a first install differ in exactly what that line reports.

## [0.2.0] - 2026-08-15

Three things a machine could not do before: sign statements about itself,
package the evidence for somebody who is not sitting at its terminal, and be
seen from outside without a control plane. The signing identity is underneath
the first and the third; the support archive is the second and needs nothing
but the files already on disk.

Upgrading is automatic — the installation schema moves 5 → 8 on the first read
and converts nothing. Going back is not: a manager refuses state written by a
newer one rather than misreading it, so a 0.1.x binary put back on this machine
declines the installation rather than quietly dropping what it cannot read.

### Added

- **`morzer support bundle` writes one archive an operator can hand to a stranger.** A `.tar.zst` carrying the operation journal, `doctor`'s results, the resolved manifest, the parameters, configuration drift, the version history, service state and bounded container logs — everything the conversation with a vendor needs, in a form they open with `tar --zstd -xf` and nothing from this project. Every component is scrubbed against the secret values the installation holds now, rather than trusting the redaction that ran when each file was written months earlier, and the container logs are dropped altogether rather than shipped unfiltered when those values cannot be loaded. Parameter values do travel, because a parameter is not a secret by construction and withholding them would hide the commonest cause of a support question. The age identity, the encrypted secret state, the signing key, the backup credentials, a recovery export and the directory where secrets are rendered in the clear are refused outright — checked against the archive's own bytes, not against the list of things it was asked to collect. `--preview` prints what would be collected, what was left out and why, and writes nothing.

- **`morzer support redact --check` reads a file and reports whether any of this installation's secret values appear in it**, changing nothing. The archive is safe by construction; the terminal output somebody is about to paste into a chat window is not, and that is the paste this command exists for.

- **A support bundle can be encrypted to your vendor, and to nobody else.** A release declares who its bundles are for; the archive is then encrypted to those keys alone, gets an `.age` suffix, and is unreadable by the machine that produced it — so an archive sitting in a ticket system, a mail thread or a bucket is not readable by the ticket system, the mail provider, or whoever later takes the host. A declaration the manager cannot use is a refusal before anything is collected, never a quiet fall back to plaintext, and `--preview` prints the recipients in full so the target can be checked against what the vendor published while the archive still does not exist. Declaring nobody still produces a plaintext archive on purpose: posting to a forum is the case the whole feature was built around.

- **Every installation has a signing key of its own.** Minted at `init`, kept readable only by root, and used to sign statements this machine makes *about itself* — never to verify a release, which stays the vendor's key and stays off deployment hosts. The public half is recorded in the installation state and travels in an export, and `morzer doctor` reports whether the recorded key and the key on disk still agree. A rebuilt machine mints a fresh key and records its predecessor's, so a signature from before the rebuild reads as *signed by a predecessor* rather than as plainly valid — collapsing the two would make rotating after a suspected compromise pointless.

- **Every lifecycle operation writes a signed record of what it did.** `apply`, `update`, `rollback`, `restore` and `config` produce an in-toto statement with a detached minisign signature beside it: the release and its content digest, the images by digest, the names of the parameters that changed, and a digest of the rendered configuration. Parameter *values* never appear; what a failing step said does, scrubbed against the installation's secret values, stripped of control characters and truncated at 300 bytes, because a record that cannot say why an operation failed is not worth pushing anywhere. Failures attest too, since the operation an auditor asks about is the one that went wrong — and an operation refused before it ran files nothing, there being nothing yet to describe.

- **`morzer attest log`, `morzer attest verify` and `morzer attest push`.** `log` reads the record back without asking whether to believe it; `verify` answers three questions separately, because an operator acts on them differently — did a key this installation knows about produce these bytes, do the version-moving statements join up, and, with `--against-live`, does the deployment running right now match the newest statement. Statements are pushed to the backup targets as they are written, `morzer doctor` reports the ones still only on this machine, and `attest push` sends those. A push that fails does not fail the operation: a record that did not leave is a gap whose local copy is still here, and failing an update over bookkeeping would stop the fix an operator was applying.

- **`morzer fleet publish` and `morzer fleet ls`: several machines visible without a control plane.** Each installation publishes one small signed document to a stable key on a backup target it already uses, and a stateless command reads them back — no agent, no listener, no database, and no inbound connection to a managed machine. The row says which installation it is, the release it runs, its mode, what the runtime reports or why that could not be taken, how many configuration targets differ, and what the last operation was — a count of drifted targets and never the diff, no parameter values, no hostnames, no logs and no configuration. `--dry-run` prints the document that would be published rather than a description of it.

- **A roster answers absence and authenticity at once.** `morzer fleet ls --expect roster.yaml` takes the file naming which installations are the fleet and which key may speak for each, so a machine that has stopped publishing is reported as absent instead of quietly missing from a list, and a row signed by another key is reported as a mismatch. A row whose signature has been *removed* is its own verdict rather than an unsigned machine: forging a signature is hard and deleting one is an unlink, so folding the two together would let anyone with write access to the target forge a row and then take away the evidence.

- **An installation with a backup target publishes its fleet row hourly.** A generated systemd timer runs `fleet publish`, so `fleet ls` sees machines nobody has logged into. `morzer backup target add` and `remove` install and take away that pair as the target arrives and goes, and a reconciliation that fails warns rather than failing the command — the target is on disk either way, and re-running would meet "already a backup target" and refuse before reaching the step that failed, leaving an operator an error with nothing to type. The timer shipped after the payload was settled rather than beside it, deliberately: a scheduled publisher built earlier would have put badly shaped objects into every bucket, and objects in buckets are the one thing this design cannot recall.

- **`morzer config set backup.schedule`**, which the schedule never was: it arrived as an `init` flag and could not be changed afterwards without re-running `init --repair`. Unsetting it returns the nightly default rather than turning backups off, because an empty `OnCalendar` is a unit systemd refuses to load.

- **`morzer config set backup.scheduled=false`, for a machine whose backups are handled elsewhere.** The backup service and timer are then not generated at all, and an existing pair is removed — the same mechanism that already takes the update timer away when you stop following a channel. `morzer doctor` and `morzer status` stop asking how old the last backup is, because you have told them the job belongs to something else rather than left them guessing. Taking one by hand still works, and a backup that exists is still expected to reach a target. Unsetting returns to scheduled backups, which is also what an installation that never mentioned the field gets.

- **The tree builds for macOS.** `go build ./cmd/morzer` with Go 1.25 or newer produces a working binary for `darwin/amd64` and `darwin/arm64`, which is a CLI for authoring bundles and looking around. There is no macOS release build and running a deployment stays a Linux server's job, so this is a development host rather than a supported target.

### Changed

- **`systemctl disable` on a morzer timer now sticks.** Every reconciliation — any `config set`, any backup-target change — re-ran `systemctl enable` on the units it manages, so an operator who switched a timer off had it switched back on by the next unrelated command, with no message. Reconciliation now enables only units it has just created; `morzer init --repair --install-units` is the one command that re-asserts enablement, which is the command whose job is to put a machine right. `morzer doctor` still reports a unit that is installed and switched off, and now names both ways out of that warning: repair it, or declare that this machine's backups are handled elsewhere.

- **Installation schema 5 → 8**, for the machine's signing key and attestation salt, `policy.backup_schedule`, and `policy.skip_scheduled_backups`. Migration is automatic on the first read and converts nothing — an installation arriving at schema 6 has no signing key and mints one the first time something asks it to sign, because acquiring a key is not something loading a file should do. Each number moved for the write path rather than the read path: an older manager rewriting this state would drop the fields it does not know, which is how an operator's maintenance window silently becomes nightly again and how a machine that declared it wants no backup timer gets one. The bump is what stops that happening quietly — a 0.1.x binary put back on this machine declines the installation instead.

### Fixed

- **`morzer init --repair` no longer drops the backup targets, the notification targets and the update channel.** It rebuilt the installation record from the flags on *that* command line, so everything an operator arranged after `init` was silently discarded — by the command they run precisely because something is already wrong. An operator found out at the next backup, during a recovery, or never. The repair now carries what it did not create, and every field of an installation is classified in a test as carried or rebuilt, so a field added later cannot be forgotten the way these three were.

- **An unrelated `morzer config set` no longer rewrites the backup window.** The schedule was an `init` flag that nothing persisted, so every later reconciliation of the systemd units rendered the *default* instead: an operator's `Mon *-*-* 04:00:00` became nightly `02:30`, with exit zero and no warning. It is now `policy.backup_schedule` in the installation, which is also what makes it settable.

- **`morzer doctor` no longer reports units this machine should not have.** It checked against the supervisor's *removal* superset, so the conditional update and fleet pairs read as `not installed` on every ordinary machine, on every run, with a remedy that could not clear them.

- **`install.sh` on macOS no longer gives advice that could not work.** It refused to install, as it still does — the release matrix is Linux only — and told the reader to build from source with Go 1.25 or newer, while the tree did not compile for darwin at all. That is the sentence somebody acts on, and it cost them an hour before failing. The refusal now says what a source build actually gets them.

### Security

- **A backup schedule can no longer add a directive to a systemd unit.** The guard trimmed the value and then inspected the trimmed copy, so a schedule whose *first* character was a newline passed validation and was stored and rendered unchanged — producing `OnCalendar=` followed by a second line of the operator's choosing in a root-owned unit file. `Unit=` in a `[Timer]` section names what the timer starts, so that is a way to have root run something else on a schedule, reachable from an `init` flag or from the manager's own state file. The value is now inspected as given, trimmed before it is stored so what was validated is what is written, and refused a third time by the renderer itself — the guard nearest the file holds for a caller that does not exist yet. Never released: `policy.backup_schedule` is new in this version.

- **`morzer installation import --mode dev` now drops the notification targets as well as the backup targets.** An import keeps the original installation id on purpose, and an export carries credentials so a rebuilt machine can reach what it needs, so a sandbox rebuilt from a production export held both. Dropping the backup targets stopped it writing into the customer's bucket; nothing stopped it reporting into the customer's alerting, and a Slack or Teams webhook URL *is* the credential — a machine that exists in order to be broken would page the on-call every time it was. Both are dropped by one list now, and every field of an installation is classified in a test as safe for a sandbox to keep or not, so a third thing to drop does not depend on somebody remembering.

## [0.1.1] - 2026-08-13

Repairs the documented way to install this. 0.1.0 is unaffected as an artifact —
its binaries, checksums and signature are what they always were, and installing
from the release assets worked throughout — but the one-line command the README
and the installation page give did not.

### Fixed

- **`install.sh` is served from the documentation site's root**, which is the URL the README and the installation page tell people to `curl`. It never was: the URL returned 404 for the whole of 0.1.0. The publication step decides whether to commit by comparing the file it is about to write against the branch, and `git diff` reports nothing at all for a path the branch does not yet track — so on the one run that matters, the first, into a root with no `install.sh`, it announced that the file was already published and exited successfully. It could only ever have worked where the file already existed.

- The installation examples name a release that exists. They pinned `--version 1.0.0`, a placeholder from before there was anything to install.

## [0.1.0] - 2026-08-12

First release. Everything here is new, so there is nothing to record as changed,
removed or fixed: entries of that kind would describe churn between unreleased
commits rather than anything an operator installing this can observe.

The manifest contract is `selfhost/v1alpha1`. It is an alpha API version on
purpose — it may change, and the mechanisms for changing it without breaking a
bundle in the field are in place.

### Added

- A command-line manager for the whole life of a self-hosted product on one Linux machine running Docker Compose: install, converge, update, roll back, back up, restore, inspect and diagnose. No agent, no control plane, and no network dependency beyond fetching a release.

- A step engine behind every mutating command, giving idempotent runs, dry-run planning, resume after interruption, and automatic compensation of completed work when a step fails. Each transition is journalled before and after it executes, so a crash mid-operation stays diagnosable.

- Dry-run planning that shows the intended steps, marks the ones whose work is already done, and renders a diff of any configuration file that would change.

- Operations that cannot be undone automatically, such as a partially applied migration, end in a state that keeps surfacing in `status` and `doctor` until an operator acknowledges it explicitly.

- `update` verifies the bundle, gates it on the compatibility the manifest declares, takes a pre-update backup and converges. A failure returns the release pointer to what was running and keeps both the staged release and the backup.

- `rollback` reports three things separately before acting: whether the containers can be reversed, whether the database schema is still readable by that release, and whether a restore is required instead. It refuses rather than guessing, forcing does not override the refusal, and the database is never rolled back automatically — an old release reading a newer schema corrupts data quietly. `--to` reaches a specific installed release, since each rollback promotes the release it displaced.

- Refusal to install a release whose declared compatibility does not admit the installed version, the running database schema, or the manager's own version. Forcing does not bypass it: a release stating it cannot be installed over what is running is stating a fact about its migrations.

- The release bundle contract under manifest version `selfhost/v1alpha1`, covering providers, runtime topology, requirements, images, configuration templates, operations, health checks, compatibility and retention. Decoding is strict, so an unknown or misspelled field is an error rather than a silent fall back to a default.

- Published JSON Schemas for the manifest, the secret schema and the installation document, generated from the types that enforce them, so a bundle author can validate in an editor or in their own pipeline without running the manager.

- Container images must be pinned by digest; a bare tag is refused at load time. Releases are identified by name and version together with the bundle's content digest, and the same version appearing with a different digest is an error rather than a warning.

- Releases install from an unpacked directory, a compressed archive, HTTPS, or an OCI registry using the credentials the machine already holds for its container images. A bundle and its archive produce the same content digest, so pinning a release does not pin a transport. A reference whose scheme cannot be fetched is refused by name.

- Signature verification for release bundles, against the public keys the installation configures rather than any the bundle names. The signature covers the per-file checksum manifest, so the two together cover every file and both stay checkable with standard command-line tools. An installation can require signing, at creation or afterwards.

- Operator parameters: a release declares the knobs an operator may set, each with a type, an optional default and the services to re-create when it changes. Set them at `init` with `--set name=value`; read and change them afterwards with `morzer config`, which reports where each value came from. A value the release does not declare, or does not accept, is refused by name before anything is created.

- A parameter reaches Compose files and hooks as a namespaced environment variable, and configuration templates as a template field, always under the same name. Changing one re-creates the services the release says depend on it rather than restarting them, because a published port is fixed when a container is created.

- A release's port requirements and health-check URLs can follow a parameter, so changing a published port moves the conflict check and the health probe with it.

- A hook ABI letting a release ship its own migrate, smoke-test, backup, restore and health-check executables. Hooks receive a documented environment, report structured results on a dedicated descriptor, and use a distinct exit code to mean nothing to do.

- Backups coordinated through the release's own hooks *and* the project's named volumes, which the manager reads for itself — the uploads directory, the generated thumbnails, the certificate store and the queue's spool are not in a database dump, and nobody notices until a restore produces a working database and an application with no files. A release that declares no backup operation at all can still produce a restorable backup.

- Each backup is wrapped in a self-describing manifest recording the installation, release, schema version, component list and checksums, and is verified by re-reading it. Retention never removes the most recent backup or the one taken before an update.

- Volume consistency is the release's declaration: an unclassified volume is read with the services that mount it stopped, `hot` is a claim the vendor makes about their own product and is recorded in every manifest taken under it, and `exclude` leaves the volume to their backup hook. `--no-downtime` skips what it would have to stop rather than quietly taking a live copy, bind mounts are reported and never captured, and the manifest records what was left out and why.

- A backup that would not fit is refused before anything is written or stopped, naming what it needs and what is free — as is a volume the manager cannot measure.

- Backup targets: somewhere a backup is kept that is not the machine that took it. `file://` for a second disk, `ssh://` for another host, and `s3://` for S3 and everything that speaks its API. Every verified backup is pushed to every target, and a failed push fails the backup. Retention, listing, fetching and verification all work against a target, and listing transfers only the manifest — the one file in a backup that is not encrypted — so it works from a machine that has lost every key it ever had.

- `restore` verifies the backup, stops writers, restores, re-applies the release and runs the smoke test, behind an explicit force flag and a typed confirmation of the installation identifier. Restoring a backup belonging to a different installation is refused unless it is asked for by name.

- Rebuilding a lost machine from an offline recovery key, with `installation export` and `installation import`. The export carries the installation identity and the encrypted secret state — never plaintext and never application data — and import keeps the original installation identifier so backups taken by the lost machine remain restorable, generates a fresh key for the new host, and revokes the lost machine's.

- Secret management covering listing, setting, generating, rotating, removing, rendering and recipient administration, plus `secret edit` for changing several in one editor session. Rotation restarts only the services a release declares as dependent on what changed.

- Several installations on one machine: `morzer ls` lists them from the state files alone — no Docker call, no lock, no network — and `--status` adds what is running, bounded per installation so one unresponsive daemon costs that row and no other. An installation whose state will not load is listed with the reason rather than left out. A command that acts on one installation is refused unless the operator says which, and `--config`, `--product` and `MORZER_PRODUCT` select one.

- Commands for a deployment that is already running and misbehaving: `logs` with follow, tail and since; `ps` for the service table with the container beside each service; `stats` for CPU, memory and I/O per container; and `exec` to run one command inside a running container, propagating its exit code. None of them takes the deployment lock, because they are what an operator runs *while* something else is happening. Every `exec` is journalled with its service, argv and exit code, and never its output.

- `installation describe` writes the installation as a file: the release and its digest, the parameters, the policy, the backup and notification targets, and the names of the secrets that must exist. It is reviewable, diffable and committable, holds no secret value and structurally cannot, and nothing reads it back — the header says so.

- Notifications for the operations that run with nobody watching, and update checking that is off by default because a check reveals an IP, a timestamp and by inference an installed version. Unattended updates install only what passes a gate the release and the installation both have to open.

- Read-only diagnostics covering host, tools, installation, secrets, runtime, systemd units and backup freshness. Every result that is not ok carries a suggested remedy, and the exit code reflects the worst finding.

- Stable exit codes distinguishing usage errors, preflight failures, a held lock, a missing installation, secret problems, runtime failures, failed health checks, incompatible releases, backup failures, rolled-back operations, and operations needing manual intervention.

- Plain and machine-readable output, resolved once at startup, honouring a non-terminal, `NO_COLOR`, `CLICOLOR`, a dumb terminal and CI without needing a flag. A machine-readable run emits exactly one object on stdout; `logs --json` is the single documented exception, because a stream has no end at which to write an envelope.

- A live view at a terminal showing each operation as a step list with elapsed times, progress where a step can report it, and a tail of the current subprocess output. It carries no information the plain mode omits, every state is distinguishable without colour, and symbols fall back to ASCII where the terminal or locale cannot render them.

- Generated systemd units for boot-time convergence and scheduled backups. The main unit will not restart on the exit code meaning manual intervention is required, so a system needing a human stops instead of looping.

- An install script, published at `https://morzecrew.github.io/morzer/install.sh` and as a release asset covered by that release's `SHA256SUMS`. It verifies before it installs — the archive against its own line in the checksum file, the checksum file's signature against a key embedded in the script, and the extracted binary against the version that was asked for — installs one file, and puts the prefix on `PATH` in one marked block in the files the shell actually reads. It never runs `sudo`.

- Shell completions for bash, zsh and fish via `morzer completion install`, which writes where each shell actually reads from and prints whatever else that shell needs.

- A documentation site, versioned per release, with a generated index of every command and the reference section that documents it. The build fails on drift between the code and the pages.

- A three-tier example bundle — frontend, backend and database — installed and exercised against real Docker on every change, so the worked example in the documentation is a bundle that runs.

### Security

- Secret values never reach process arguments, logs, the operation journal or machine-readable output. The secret type renders as redacted anywhere it is printed, a redacting log handler and subprocess output scrubbing back it up, and values are read from a terminal without echo or from standard input — there is no flag for supplying one, because process arguments are readable by other local users.

- Secret state is encrypted at rest for the machine and for an offline recovery recipient. Removing the last recipient, or the machine's own, is refused: either would make the state permanently unreadable.

- Backups are encrypted to the same recipients, so nothing in one is readable without a key except its manifest. `restore --identity` covers the case the recovery design exists for — a rebuilt machine whose new key was never a recipient of the lost machine's backups.

- Rendered secrets are written read-only to the owner, inside an owner-only directory on memory-backed storage, and files no longer backed by a declaration are removed so stale credentials do not linger. Generated configuration contains paths to secrets rather than the values. `secret edit` writes plaintext only inside that directory, in a directory of its own that is overwritten and removed however the editor exits — including a crash — because editors leave swap and backup files beside the one they were given.

- Backup target credentials are named rather than written into the installation, and a target URL carrying a password is refused: the URL is stored on disk, printed by diagnostics and quoted in support requests. Only the components a backup's manifest names are copied to a target, so a plaintext dump left by an interrupted restore is not pushed off the machine.

- An SSH target must pin its host key and no flag disables checking it. An impostor cannot read a backup, but it can accept every push and answer every listing while an operator believes they have off-site copies they do not have. A second target on the same host is handshaked in its own right rather than inheriting the first connection's key.

- Bundle extraction and configuration rendering are confined to their target directory by the operating system rather than by string inspection. Archives are bounded by entry count and by size *while they are being written*, so an archive that expands enormously is refused before it fills the disk. Entries that escape the destination, links of any kind, device nodes and other non-regular files are refused, and extracted files carry either an executable or a plain permission set so a release cannot arrive world-writable.

- Transport-layer encryption is not optional when fetching over the network and a redirect out of it is refused. Response and layer sizes are bounded as they are read rather than trusted to match what the server declared, and content fetched from a registry is checked against the digests that registry advertises for it. A registry reference naming no version is refused, since it resolves to whatever a moving tag points at today.

- The container runtime receives an allow-list of what a tool needs plus the release's declared parameters, rather than inheriting the environment of whoever invoked the manager. The configuration-template render context does not expose the process environment either.

- Secret values belonging to the installation are scrubbed from `logs` output by default, holding bytes to a line boundary so a value split across two reads is still caught. It is best effort and the documentation says so — a value a service *derived* from a secret is beyond any redactor — and `--no-redact` warns.

- Requiring signatures without configuring any signing key is refused when the installation is written, rather than reported as a failure of every later operation.

- An installation export is refused when the only key that can open it belongs to the machine being exported. Such a file looks like an insurance policy and is not one, and the moment to discover that is not during a recovery.

[unreleased]: https://github.com/morzecrew/morzer/compare/v0.31.0...HEAD
[0.31.0]: https://github.com/morzecrew/morzer/compare/v0.30.0...v0.31.0
[0.30.0]: https://github.com/morzecrew/morzer/compare/v0.29.0...v0.30.0
[0.29.0]: https://github.com/morzecrew/morzer/compare/v0.28.0...v0.29.0
[0.28.0]: https://github.com/morzecrew/morzer/compare/v0.27.0...v0.28.0
[0.27.0]: https://github.com/morzecrew/morzer/compare/v0.26.0...v0.27.0
[0.26.0]: https://github.com/morzecrew/morzer/compare/v0.25.0...v0.26.0
[0.25.0]: https://github.com/morzecrew/morzer/compare/v0.24.0...v0.25.0
[0.24.0]: https://github.com/morzecrew/morzer/compare/v0.23.0...v0.24.0
[0.23.0]: https://github.com/morzecrew/morzer/compare/v0.22.0...v0.23.0
[0.22.0]: https://github.com/morzecrew/morzer/compare/v0.21.0...v0.22.0
[0.21.0]: https://github.com/morzecrew/morzer/compare/v0.20.0...v0.21.0
[0.20.0]: https://github.com/morzecrew/morzer/compare/v0.19.1...v0.20.0
[0.19.1]: https://github.com/morzecrew/morzer/compare/v0.19.0...v0.19.1
[0.19.0]: https://github.com/morzecrew/morzer/compare/v0.18.0...v0.19.0
[0.18.0]: https://github.com/morzecrew/morzer/compare/v0.17.1...v0.18.0
[0.17.1]: https://github.com/morzecrew/morzer/compare/v0.17.0...v0.17.1
[0.17.0]: https://github.com/morzecrew/morzer/compare/v0.16.0...v0.17.0
[0.16.0]: https://github.com/morzecrew/morzer/compare/v0.15.1...v0.16.0
[0.15.1]: https://github.com/morzecrew/morzer/compare/v0.15.0...v0.15.1
[0.15.0]: https://github.com/morzecrew/morzer/compare/v0.14.0...v0.15.0
[0.14.0]: https://github.com/morzecrew/morzer/compare/v0.13.0...v0.14.0
[0.13.0]: https://github.com/morzecrew/morzer/compare/v0.12.0...v0.13.0
[0.12.0]: https://github.com/morzecrew/morzer/compare/v0.11.0...v0.12.0
[0.11.0]: https://github.com/morzecrew/morzer/compare/v0.10.0...v0.11.0
[0.10.0]: https://github.com/morzecrew/morzer/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/morzecrew/morzer/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/morzecrew/morzer/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/morzecrew/morzer/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/morzecrew/morzer/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/morzecrew/morzer/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/morzecrew/morzer/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/morzecrew/morzer/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/morzecrew/morzer/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/morzecrew/morzer/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/morzecrew/morzer/releases/tag/v0.1.0
