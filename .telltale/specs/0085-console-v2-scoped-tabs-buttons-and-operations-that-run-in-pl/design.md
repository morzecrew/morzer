# Spec 0085 — Console v2: scoped tabs, buttons, and operations that run in place

- **Status:** 🚧 In progress. P1 (the rail, scoped tabs and buttons) merged
  in #792, P2 (runs in place) in #793, P3 (every installation at once) in
  #795, P4 (checks, downloads, verify and restore) in #797. P5 (morzer's own
  update and the golden screens) is in review in #801. Proposed by the author
  2026-12-14, after using the
  0.26.0 console to update an installation. The direction and the drawn
  screens were agreed the same day: the layout, the stronger dim, short
  text, and progress in the console rather than a hand-over. The rest of
  the boards were approved and the three `OPEN` rows (18, 19, 35) settled
  on their leans the same day.
- **Scope:** Rebuilds the console's layout and its write path. A rail on
  the left picks the scope: every installation, or one. Every tab shows that
  scope. Under the tabs, a row of buttons acts on the tab and the chosen
  row, each with a key and a click. A write is still a review of the
  command's own `--dry-run`, now with buttons. The reviewed command then
  runs as a child of the console, which draws its step events as progress
  instead of handing over the terminal. The console gains views across
  every installation, a way to download a release and to check for one,
  and morzer's own update with a restart into the new binary. Touches
  `internal/ui/tty` and `internal/cli/tui*.go`, and makes `self-update`
  emit step events of the kinds `update` already emits, so its
  `--json --verbose` output gains them. No state schema, manifest field,
  exit code or event kind changes. The allowlist grows by
  `update --stage`, `update --check`, `backup verify`,
  `restore --backup=<id> --force --confirm=<id typed>` and `self-update`.
  Setup keeps its hand-over.
- **Related:** [Spec 0083](../0083-a-redesigned-console-that-bare-morzer-opens/design.md)
  (the console this rebuilds: §9 lists the rows this supersedes),
  [Spec 0073](../0073-an-interactive-operator-console/design.md) (decision 7,
  that listing backups asks the backup engine; decision 10, no plaintext
  secret), issue #790 (ctrl+p on the setup screen),
  [`internal/ui/tty/focus.go`](../../../internal/ui/tty/focus.go),
  [`internal/ui/tty/shell.go`](../../../internal/ui/tty/shell.go),
  [`internal/ui/tty/help.go`](../../../internal/ui/tty/help.go),
  [`internal/ui/tty/console_act.go`](../../../internal/ui/tty/console_act.go),
  [`internal/cli/tui_act.go`](../../../internal/cli/tui_act.go),
  [`internal/cli/root.go`](../../../internal/cli/root.go),
  [`internal/events/event.go`](../../../internal/events/event.go).
  The screens are drawn on the design canvas, boards `V2Overview` to
  `V2AllActivity` in the rows titled "Console v2".

---

## 1. Summary

The console stops being a better way to read and becomes a way to act.

- **Scope first.** A rail on the left lists "All installations" and each
  installation. The tabs show the rail's choice: Overview, Services,
  Releases, Backups, Activity, and Fleet for one installation. No tab
  follows a selection that is off screen.
- **Buttons.** Under the tabs, a row of buttons acts on the tab and the
  chosen row: `[↑ Update to 0.36.0 u]`, `[Back up now b]`, `[Roll back to 0.34.0 z]`.
  Each takes a click and a key. The `a` key goes; ctrl+p still lists every
  command.
- **Runs in place.** A write opens a review with `[▸ Update enter]`,
  `[Copy command c]` and `[Cancel esc]`. Enter runs the command as a child
  of the console, which draws its steps, a progress bar and its output.
  `h` hides the run; the header and the rail keep showing it.
- **Every installation at once.** With "All installations" chosen, each
  tab reads every installation: a matrix of releases, services, health and
  backups, and a "Needs you" list with a button per item.
- **Downloads and checks.** Releases offers `update --stage` (download)
  and `update --check`, so staging no longer needs a shell.
- **morzer's own update.** A newer morzer shows as `↑ 0.27.0` in the
  header and a row in Releases. Its run ends with
  `[↻ Restart into 0.27.0 enter]`, which re-executes the console in the
  new binary.
- **A deeper dim, a mouse in the palette, short text.**

## 2. Motivation

The author used the 0.26.0 console to update `dotdash-manager` and
reported six problems, then asked for two more things:

1. **The palette takes no mouse.** `click` returns at once while an
   overlay is open (`focus.go:846-849`: `if m.acting != nil || m.nav.help ...`).
2. **The dim is too weak.** `overlayBox` draws the screen behind in the
   Faint role (`help.go:211-219`), `#5D6190` on `#171728`, which still
   reads as text and competes with the palette.
3. **Writes are hard to find.** The Installations view is all table. The
   preview beside it is read-only. `a` opens the same list as ctrl+p
   (`focus.go:236`). The `↑` marks in three places are not clickable and
   have no key.
4. **Services follows the Installations selection but fills the screen.**
   The selection that decides what it shows is on another tab.
5. **Scope is inconsistent.** Services, Backups and Fleet follow the
   selected installation; Releases and Operations span the machine (0083
   row 29). Nothing on screen says which.
6. **The review has no buttons, and a release cannot be staged.** The
   review's footer says `y runs it, with the terminal` (`shell.go:210-211`) and
   only `y` runs it (`console_act.go:275-277`). The allowlist is backup,
   restart, update to a kept release and roll back (`tui_act.go:183-236`):
   there is no `update --stage`, so a new release means leaving the
   console.
7. **Batch reads.** Comparing backups or health across installations
   means moving the selection row by row.
8. **Hand-over breaks the flow.** Every write gives the terminal to the
   command (`console_act.go:345`, `tea.Exec`) and the console comes back
   only when it ends. The author asked for the operation to run in the
   console, with progress, for every operation.
9. **morzer's own update** should be reachable from the console, reopening
   it afterwards.

## 3. Current state

- **Views.** `focus.go:19-25` declares six views: Installations,
  Services, Releases, Backups, Operations, Fleet. 0083 row 29 makes
  Operations and Releases span the machine; the others follow the
  selection.
- **Actions.** `tui_act.go::actionsFor` builds the allowlist from the
  status, the services and the kept releases: `backup`,
  `restart -- <service>`, `update --to=<v>` for a newer kept release,
  `rollback --to=<v>` for an older one. `copyOnly` adds lines to copy and
  never run: restore of the newest backup, restart of every service,
  `stop`, `start` (0083 rows 46 and 70).
- **Review.** `tui_act.go::dryRun` runs the command's
  `--dry-run --json --verbose` and reads the envelope: the events it
  printed and the plan's step ids.
- **Run.** `tui_act.go::delegated` builds the argv, with `sudo` first when
  `needsSudo` says so (0083 rows 12 and 48). `console_act.go:345` hands it
  the terminal through `tea.Exec`.
- **Event stream.** Under `--json --verbose`, a command writes its events
  as JSONL on standard error while it runs (`root.go:1019-1022`,
  `eventStreamWriter`). The envelope with the result goes to standard
  output at the end. The kinds are in `internal/events/event.go`:
  `operation.started`, `operation.finished`, `step.started`,
  `step.progress`, `step.finished`, `step.output`, `message`.
- **Running operation.** The strip (`jump.go:127`, `stripLine`) reads the
  journal and the lock (0083 row 9).
- **Mouse.** Clicks and the wheel work in the main views
  (`console.go:610-621`) but not on the setup screen (0083 row 71) and not
  in an overlay (`focus.go:847`).
- **Setup.** A screen of its own with four tabs (`setup.go:54`): New,
  Rebuild from an export, Rebuild from a backup, Join a fleet. ctrl+p does
  not open there (#790).
- **morzer's update.** `version --check` asks GitHub for the newest
  manager (`commands.go:1416`). `self-update` downloads it, checks its
  signed checksums, runs it, takes every installation's lock and replaces
  the binary; `--dry-run` does all but the last two (`commands.go:1451`).

## 4. Goals / Non-goals

**Goals**

- One scope on screen, chosen in the rail, honoured by every tab.
- Every write reachable by a visible button with a key, on the tab where
  its subject is.
- Writes run in the console with their progress, and keep running when
  hidden.
- Reads across every installation without moving a selection.
- Download, check and morzer's own update without a shell.
- Short text: a line says what a reader acts on, not how it works.

**Non-goals**

- A write path of the console's own. It still runs only allowlisted
  morzer commands, reviewed by their own `--dry-run`.
- Typing secrets, passwords or trust decisions into the console (0073
  decision 10, 0083 row 3). `sudo` asks for its password in the terminal,
  not in the console.
- Stopping an operation midway. The console never signals a running
  child.
- New CLI flags, events, exit codes or `--json` fields.

## 5. Design

### 5.1 The rail and the tabs

The left pane, 34 cells wide, titled "Installations", lists:

1. `≡ All installations  4` and under it one line of what needs attention:
   `2 updates ready · 1 old backup`.
2. A rule.
3. One row per installation, two lines each: a mark and the name, then
   its one-line state (`0.35.0 → 0.36.0 ready`, `dev.63 · 3 of 3 up`,
   `⠹ updating · 13 of 20`).
4. `+ set up another`.

The chosen row has the selection ground and the accent bar on its left.
`↑`/`↓` with the rail focused, or a click, choose. `esc` from any tab
returns to All installations.

The right pane is titled with the scope: `▸ dotdash-manager  /etc/dotdash-manager · system`
or `▸ All installations  4 on s3604`. Its tabs:

| Scope | Tabs, keys 1 to 6 |
|---|---|
| One installation | Overview, Services, Releases, Backups, Activity, Fleet |
| All installations | Overview, Services, Releases, Backups, Activity |

A tab's label carries a count or a mark: `Services 8`, `Releases ↑`,
`Backups !1`, `Activity ⠹1`. The `:` bar (0083 row 52) stays.

The header is `▬ ▬ morzer  │  s3604 · ubuntu 22.04 · v0.26.0`: the
version is `v` and the number, since the brand already names morzer. Its
right side is the freshness and `r refresh`, or a running operation's chip
(§5.4).

### 5.2 The button row

Under the tabs, one line of buttons. A button is a run of cells on the
button ground with its label and its key: ` Back up now b `. The one the
tab is for is primary, on the accent ground. A click or the key presses
it. `ctrl+p` is always last, as `⋯ More ctrl+p`.

| Tab | Buttons |
|---|---|
| Overview (one) | `↑ Update to <staged> u` (when one is staged), `Back up now b`, `Roll back to <previous> z`, `Restart <service> R` (one service) |
| Services | `Restart <service> R`, `Full log l`, `Copy image y` |
| Releases | per row: `↓ Download <channel> u` (a newer release found, not here), `↑ Update to <v> u` (staged), `Roll back to <v> u` (older, kept); always `Check for updates c` |
| Backups | `Back up now b`, `Restore this backup… e`, `Verify v` (`backup verify <id>`), `Copy id y` |
| Activity | `Read its log l`, `Copy y`, and `Open the run o` on a running entry |
| Fleet | `Read the rows again f`, `Copy row y` |

`u` always means the chosen row's next step: update, download or roll
back, as the row's button names it. A button with no subject (no staged
release, no service) is not drawn. The `a` key is removed; ctrl+p lists
every command, grouped by the installation in scope, "Go to", and
"Everything".

### 5.3 The review

A write opens a review over the dimmed screen:

- Title: the action and the installation, `Update dotdash-manager to 0.36.0`,
  and one line of cost where the journal holds it (0083 row 47):
  `~25 s · manager down ~9 s`.
- The plan, from the dry run's events, as today (0083 row 49).
- Three buttons: `[▸ Update to 0.36.0 enter]` (primary), `[Copy command c]`,
  `[Cancel esc]`. `tab` and `←`/`→` move between them; a click presses one.

Enter on the primary button runs it (§5.4). `y` keeps working. A review
that did not pass has no primary button. Voiding rules stay (0083 row 68,
`tui_act.go::voided`).

Restore asks first. `restore` refuses without `--force` and a
`--confirm` equal to the installation id, dry run included
(`backup.go:730-741`). So `Restore this backup… e` opens a field,
`type <installation id> to restore over it`, before the review. The
console then adds `--force --confirm=<what was typed>` to the dry run and
to the run. It does not compare what was typed; the CLI does, and a wrong
id fails the review.

### 5.4 Runs in place

The reviewed command runs as a child of the console:

```
<exe> <scope…> --json --verbose <args…>
```

with `sudo -n` first when §5.5 says so. Standard input is `/dev/null`.
Standard error, the JSONL event stream (`root.go:1019-1022`), is read line
by line as it grows. Standard output, the envelope, is read at the end for
the result and the error.

Both are files the console creates, not pipes. A Go program exits on a
write to a broken pipe on file descriptor 1 or 2, so a pipe would kill the
child midway the moment the console exits. A file outlives the console.

Setup is the exception: `init` and `installation import` keep 0083's
hand-over of the terminal. `init` asks the trust question for a shipped
key on the terminal (0083 row 17), and under `--json` it asks nothing and
trusts on first use (`init_wizard.go:307-310`).

A command whose stream carries no step events (`update --check`, for one)
is drawn as one step: the spinner and its elapsed time, then the
envelope's result.

The run panel, over the dimmed screen:

- **Title** by state, in the state's colour: `⠹ Updating`, `✓ Updated`,
  `✗ Update failed`, then `· dotdash-manager`.
- **Status line**: running `step 13 of 20 · 0:14 · ~11 s left`; done
  `27 s · manager down 8 s`; failed `failed at step 16`, then what the
  envelope's error says.
- **A bar** of the steps finished out of the reviewed plan's steps.
- **Steps**: `✓` finished with its duration, `⠹` running with its
  `step.progress` as `▰▰▰▰▰▰▱▱▱▱ 41 of 64 MB`, `·` pending, `✗` failed with
  the step's error.
- **Beside the steps**: running, the last `step.output` lines; done, what
  now holds (release, services, the backup taken, `z` to roll back);
  failed, the error and its hint from the envelope.
- **Buttons**: running `[Hide h]`, `[Copy log y]`; done
  `[Close enter]`, `[Read the log l]`, `[Copy log y]`; failed
  `[Read the log l]`, `[Copy error y]`, `[Close esc]`.

`h` hides the panel and the console is usable again. While hidden, the
header's right side is `⠹ dotdash-manager · update 13 of 20 · 0:14  o open`,
the rail row says `⠹ updating · 13 of 20`, and Activity has the run as its
first row. `o` or a click on the chip opens the panel. When a hidden run
ends, the chip turns to `✓` or `✗` until opened.

Totals come from the reviewed plan: "step N of M" counts the plan's step
ids, in order. A step the plan did not list is drawn and not counted.

Only one run at a time. While one runs, a write button is drawn faint
and, pressed, says `one at a time: <running label>`. Reads go on.

Quitting while a run goes asks `[Wait enter]` `[Leave it running q]`. The
child survives the console in either case (§5.5's process group).

### 5.5 Root

0083 row 12 stands: the console never elevates itself. When a command
needs root (0083 row 48):

1. The console runs `sudo -n true`.
2. If it fails, the console hands the terminal to `sudo -v` alone, so
   `sudo` asks for the password on the terminal, as it does typed. The
   console never sees the password.
3. Back in the console, it starts `sudo -n <exe> …` as the child, in a
   process group of its own so the console's signals do not reach it.

The review's dry run still runs without sudo (0083 row 45), except
`self-update`'s. Its dry run checks that it can write the binary's
directory before it returns (`self_update.go:145-148`), so when the
console's user cannot, the dry run runs as `sudo -n` after steps 1 and 2.

### 5.6 Every installation at once

With "All installations" chosen:

- **Overview**: a matrix, one row per installation: NAME, RELEASE, READY
  TO INSTALL, SERVICES (`●●●` and `3 of 3 up`), HEALTH, LAST BACKUP,
  INSTALLED. Under it, "Needs you": one line per thing to act on, each
  with its button (`[Review update]`, `[Back up now]`, `[Update morzer]`).
  Then Activity across every installation, by day.
- **Services**: services grouped under their installation, with the
  chosen service's detail and log on the right.
- **Releases**: one row per installation, morzer first: RUNS, STAGED,
  NEWEST FOUND, KEPT, and the row's button. `c` checks every
  installation.
- **Backups**: one row per installation from what status already reads
  (newest backup, its age, `! none since`). A row opens with `→` or a
  click into that installation's backups, read from its backup engine
  then (0073 decision 7).
- **Activity**: every installation's journal, merged by time, with an
  INSTALLATION column, filter chips (`all`, `running`, `updates`,
  `backups`, `failed`), and the running run first.

### 5.7 Releases: download and check

One installation's Releases lists, newest first: the newest release the
last check found, when it is not here; a staged release (`↑ Update`, the
review of `update --to=<v>`); the current; the previous (`Roll back`); and
the kept older ones. `c` runs `update --check`. The pane's footer names
when it last ran.

The download button names the channel, not a version:
`↓ Download stable u`. `update --check` reports the highest compatible
version in the repository (`check.go:149-179`), while `update --stage`
fetches what the channel tag points at (`channel.go:164-171`), which may be
older. What it staged shows as its own row when it ends.

`update --stage` and `update --check` change no installed release; they
run in place like any write, without a review step's plan to show, and
their panel says what they found.

### 5.8 morzer's own update

At start, in the background, the console runs `version --check --json`.
A newer manager shows as `↑ 0.27.0` beside the header's version, a
`morzer` row first in All installations' Releases, and a "Needs you"
item. A failed check shows nothing.

`Update morzer` reviews `self-update --dry-run`, then runs `self-update`
in place like any write (§5.4). Today `self-update` emits no step events
(`self_update.go`); P5 makes it emit `step.started` and `step.finished`
for download, check the signed checksums, run it once, hold every
installation's lock, put it in place, and record it on each installation. When it ends, the panel offers
`[↻ Restart into 0.27.0 enter]` and `[Later esc]`. Restart re-executes the
console from the same path (row 35). Later keeps this console
open on the old binary, with `restart for 0.27.0` beside the version.

### 5.9 Overlays, the palette and the mouse

- **Dim.** Behind an overlay, every cell is drawn in a new Shade role,
  stripped of its own colour: dark `#34354F`, light `#D0D1E0`. Under
  NO_COLOR and on a 16-colour terminal the screen behind is blank.
- **Palette.** A click on a row runs it, as Enter does; the wheel scrolls
  it; hover is not drawn. A click outside closes it, as `esc` does. Its
  rows carry their key: `Update to 0.36.0  u`.
- **Keys.** `?` opens the keys in groups: Move, Act on the row, Read,
  Find, While it runs, Anywhere.
- **Setup.** `+ set up another` opens the setup form in the right pane,
  the rail still beside it, with its four tabs (`setup.go:54`). ctrl+p,
  `?` and the mouse work there (#790).

### 5.10 Text

A line says what the reader acts on. No line explains how morzer works;
the docs do. Hints in the status bar are keys and verbs:
`↑↓ row  u update  tab next pane  1–6 tabs  esc all  ctrl+p commands  ? all keys`.

### 5.11 Alternatives considered

- **Keep the hand-over and make it faster.** Rejected by the author: the
  console disappears for the length of the operation.
- **A write path in the console**, calling the core directly. Rejected:
  the CLI is the one place a write is validated, locked and journalled; a
  second path doubles what must be kept in step.
- **Detaching the child with `setsid`.** It survives everything, but
  `sudo`'s cached credentials are kept per terminal, so a child with no
  terminal cannot use the `sudo -v` the console just ran. Row 18.
- **Selection-following tabs with a visible "for <installation>" title.**
  Cheaper, but still leaves Releases and Activity spanning the machine and
  the rest not, which is what confused the author.

## 6. Tests

- teatest: a click on a palette row runs it; a click on a button presses
  it; the rail choice changes every tab's scope.
- A stand-in `morzer` (as 0083's hand-over tests use, row 69) that writes
  a scripted JSONL stream on stderr: the panel counts steps against the
  plan, draws progress, hides and reopens, and shows done and failed.
- Quitting during a run leaves the stand-in running (its pid alive after
  the console exits).
- `sudo` is a stand-in on PATH: `sudo -n true` failing hands over `sudo -v`
  and then starts `sudo -n`.
- Re-exec after self-update: the stand-in `self-update` replaces a temp
  binary; the console re-executes it (checked by the new binary's marker
  output), on Linux and macOS in CI.
- Golden screens for every board, dark and light, at 180×44 and 100×30.

Not tested: a real `sudo` password prompt (it is the system's), a real
GitHub check.

## 7. Out of scope

- Running two writes at once. The lock already serialises an
  installation; across installations it is a later step if asked.
- Stopping a run midway.
- `stop`, `start` and restarting every service stay commands to copy (0083
  row 70).
- A Fleet tab for All installations: the fleet is each installation's own
  targets.

## 8. Risks

- **A child that outlives the console has no one drawing it.** Its
  journal entry and lock still show it as running on the next start (0083
  row 9). Accepted.
- **A closed terminal sends SIGHUP.** The child's own process group keeps
  it from the console's signals; a hang-up of the terminal reaches only
  the foreground group. Spiked in P2 on Linux and macOS.
- **Polling every installation costs reads.** Services across every
  installation asks each runtime. It is read when the tab is open, on the
  schedule Services has today.
- **A wrong total.** A run whose steps differ from its review's plan is
  drawn honestly (unplanned steps are shown) but its bar may stop short.

## 9. Decisions

The decision rows are in [decisions.yaml](decisions.yaml). They supersede
spec 0083's rows 2 (hand-over only), 7 (the six views), 8 (in part: `a`),
29 (Releases and Operations span the machine) and 71 (no mouse on setup),
and refine 45 (self-update's dry run may run under sudo), 46, 50 and 70
(restore of a chosen backup becomes runnable, with `--force` and the
typed `--confirm`). They also amend spec 0073 row 43, the allowlist's
"no `--force`", for that one action.

## 10. Phasing

- **P1 — The rail, scoped tabs and buttons.** §5.1, §5.2, §5.9, §5.10.
  The run is still a hand-over. Settles the layout rows.
- **P2 — Runs in place.** §5.3, §5.4, §5.5, the review's buttons, the
  child and its panel, `h`/`o`, quitting. Starts with the SIGHUP and
  `sudo` spike that row 18 relies on.
- **P3 — Every installation at once.** §5.6.
- **P4 — Downloads and checks.** §5.7, and the allowlist additions but
  `self-update`: `update --check`, `update --stage`, `backup verify`, and
  restore with its typed id.
- **P5 — morzer's own update.** §5.8: `version --check`, `self-update` on
  the allowlist and the step events it emits, re-exec; and the golden
  screens. Split from P4 by the author, 2026-12-15, to keep each phase one
  review.
