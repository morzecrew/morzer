# Spec 0088 — Console: fewer keys to the same end

- **Status:** ✅ Implemented. Proposed 2026-12-25, after the author used the 0.29.0 console on
  two installations. Which commands open a place of their own, and that one key downloads
  a release and goes on to its update, were chosen by the author the same day. P1 was
  built in #924.
- **Scope:** Fewer key presses, and fewer changes of screen, for what the console already
  does. A command that stops no service runs where it was asked for; a release a check
  found is downloaded and updated to with one key and one review; a button opens its
  review at once. `internal/ui/tty`, and in `internal/cli/tui_act.go` that a download
  needs no review. No command, flag, exit code or JSON output changes.
- **Related:** specs [0085](../0085-console-v2-scoped-tabs-buttons-and-operations-that-run-in-pl/design.md),
  [0086](../0086-console-v3-three-columns-and-nothing-floats/design.md) and
  [0087](../0087-console-v4-values-changed-where-they-stand-and-quieter-scree/design.md).

---

## 1. Summary

To see that a release is out and to install it took ten keys and three screens of
commands in 0.29.0. It takes four keys, one review and one screen. A check, a backup, a
verify, a download, the removal of old releases and a setting's change no longer take the
operator away from where they are.

## 2. Motivation

What the author reported, and what is behind each:

- "Check for updates dialogue is quite long and result is not visible afterwards." A
  check of one second opens a place with five buttons, which has to be closed. The
  Overview is then as it was: it says a release is out only once the releases on the
  machine were read, to tell a new one from one that is there, and they are read in
  `Releases` alone.
- "Super long process to go back and forth just to download the release." The path is
  `c`, `Enter`, `3`, `↑`, `u`, `Enter`, `Enter`, `u`, `Enter`, `Enter`.
- "ctrl+p panel or so flickers every time I press buttons." A button reads what the
  installation offers, and until that is read the console draws the commands, as if
  `Ctrl+P` had been pressed, and then the review over them.

Keys pressed from an installation's Overview, its first row chosen, counting the ones
that close what a command opened:

| To | 0.29.0 | Here |
| --- | --- | --- |
| see whether a release is out | 3 | 1 |
| install one that is out | 10 | 4 |
| install one that is downloaded | 3 | 3 |
| roll back, or restart the only service | 3 | 3 |
| back up | 3 | 2 |
| verify a backup, on its row | 2 | 1 |
| remove the old releases, in `Releases` | 3 | 2 |
| give a setting another value, its row open | 3 | 2 |

What asks for a decision keeps its key: an update, a rollback, a restore and a restart
are reviewed, and what they did is read before it is closed.

## 3. Current state

- `internal/ui/tty/toolbar.go::commandButton` presses `reviewOf`
  (`console_act.go`), which opens the commands with `openActOf` and keeps what was asked
  for in `acting.want`. `scene()` draws `sceneCommands` for stage `actMenu`, so the
  commands are drawn until `offerMsg` lands.
- `runpanel.go::runUpdate` opens `viewRun` on `startedMsg` for every run but one of a
  check of every installation (`running.queued`, spec 0086 row 61), and `closeRun` goes
  back to `running.from`.
- `view_releases.go::newestFound` needs `panelAllReleases`, which `readVisible` reads
  only while `viewReleases` is shown.
- `tui_act.go::actionsFor` offers `update --stage` as `download <channel>`, reviewed
  (spec 0085 rows 32 and 38), and `update --check` and `backup verify` as `Direct`.

## 4. Goals / Non-goals

**Goals**

- Every operation of the table in the number of keys it says, held by a test.
- One change of screen from a press to its review, and none for what needs no review.

**Non-goals**

- Fewer reviews of what changes an installation. The download is the one exception, and
  the author's.
- A check for updates nobody asked for, as the console opens. An installation with
  `update.check` on has a timer that downloads what its channel points at.

## 5. Design

### 5.1 A button opens its review at once

Pressed, a button that reviews a command draws the review: its title is the command's,
its first button is drawn faint, and it says `running its dry run…`. What the
installation offers is read, then the dry run, and the review fills in where it stands.
`Enter` presses nothing until it has. If what was asked for is not offered, the commands
open on it, as before.

A button whose command needs no review, and a restore, whose question comes first, leave
the screen as it is until there is something to draw.

### 5.2 What stops nothing runs where it was asked for

A command is **quiet** if no service stops for it: `update --check`, `update --stage`,
`backup`, `backup verify`, `release prune`, and a `config set` or `unset` that re-creates
no service. A quiet command opens no place. While it goes, the row it was asked on has
the spinner for its mark, and the right of the list's title says what goes and for how
long, `⠹ Backing up  4 s`, in whatever place is shown. It is a place in the left column,
as every run is, for its log.

- Done, the title's right says what came of it, `✓ Backed up in 16 s`, until another
  command starts or another place is shown, and its place in the left column goes.
- Done with a warning, its place stays, to be read.
- Failed, its place opens, if the operator is where it was asked and has nothing open or
  typed. Otherwise the title's right says it failed, and its place stays, marked `✗`.

Every other command opens its place, as before. One that ended well and warned of nothing
is closed by going anywhere else, as well as by `Close`.

### 5.3 One key from a release that is out to its update

The releases on the machine are read on the Overview too, once a check found one, so its
`Release` row says `0.42.0 is out` as soon as the check has ended.

There, and on that release's row in `Releases`, the button is `Update to 0.42.0`, on `u`.
It downloads what the channel points at, with no review: a bundle is fetched and
verified, and nothing that runs is touched. When it is there, and the operator is where
they pressed it with nothing open or typed, the review of `update --to=<version>` opens,
for the version that was downloaded, whichever the check had found. Elsewhere, the title
says `0.42.0 is ready`, and `u` reviews it.

`Download <channel>`, where no check found a release, downloads and stops there.

## 6. Tests

- The table of §2, as a test that presses the keys and counts them.
- As properties: from a press to its review the commands are never drawn; a quiet command
  never changes the place; a review nobody is looking at never opens.
- The golden screens of a quiet command while it goes and once it is done, of a release
  that is out, and of a review as it opens.
- At a real terminal: a backup and a verify from the Overview, whose place does not
  change.

## 7. Out of scope

- **Restoring with fewer keys**: the installation's id is typed on purpose (spec 0073
  row 43).
- **`stop`, `start` and `apply`**: still copied (spec 0087 §8).

## 8. Risks

- A review that opens by itself could take a key meant for the place under it. It opens
  only over the row it was asked on, `Enter` presses nothing until its dry run is read,
  and `Esc` closes it.
- A download needs disk and network without being asked twice. It is one press, it says
  so while it goes, and `release prune` never takes what it staged.

## 9. Decisions

The decision rows are in [decisions.yaml](decisions.yaml). They supersede, in the phase
that builds them, spec 0086's rows 18 and 61 as to which commands open a place, and spec
0085's rows 32, 33 and 38 as to a download. Spec 0085's row 1, which is `LOCKED`, was
amended by the author for the download.

## 10. Phasing

- **P1 — All of it.** §5.1 to §5.3. Rows 1 to 10. Waits on spec 0087's P5.
