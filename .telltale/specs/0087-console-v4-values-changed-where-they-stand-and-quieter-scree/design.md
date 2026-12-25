# Spec 0087 — Console v4: values changed where they stand, and quieter screens

- **Status:** ✅ Implemented. Proposed 2026-12-24, after the author used the 0.29.0
  console. The left column (option A of two), the Config screen, typing in the row
  (option A of two) and the reading pass were chosen and approved on the design
  canvas the same day. P1 (quieter screens, rows 1 to 8) was built in #918, P2 (the
  commands and the keys, rows 9 to 13) in #919, P3 (Config to read, and Sync's own row,
  rows 14 to 19) in #920, P4 (values changed in their rows, and the setup, rows 20 to
  26) in #922, and P5 (the editor, the switches and old releases, rows 27 to 32) in
  #923.
- **Scope:** Makes an installation's configuration readable and changeable in the
  console, and makes every screen quieter to read. Config becomes a place; a value
  is changed in the row it stands in; `morzer` becomes `Settings`; the commands are
  grouped; the keys say what works on the row. The allowlist gains `config set`,
  `config unset` and `release prune`, each reviewed by its own `--dry-run`. The
  console hands the terminal to the operator's editor for a value of many lines,
  which amends spec 0085's `LOCKED` row 1. No command, flag, exit code or JSON
  output changes. An installation of morzer's own updates without asking is not in
  it: morzer has no such thing yet.
- **Related:** [Spec 0086](../0086-console-v3-three-columns-and-nothing-floats/design.md)
  (the columns this keeps; §9 lists the rows this supersedes),
  [Spec 0085](../0085-console-v2-scoped-tabs-buttons-and-operations-that-run-in-pl/design.md)
  (rows 1 and 2 `LOCKED`: what the console may run, and what is never typed in it),
  [Spec 0083](../0083-a-redesigned-console-that-bare-morzer-opens/design.md)
  (row 11, which left `config set` for an operator's need),
  [`internal/ui/tty/columns.go`](../../../internal/ui/tty/columns.go),
  [`internal/ui/tty/palette.go`](../../../internal/ui/tty/palette.go),
  [`internal/ui/tty/setup.go`](../../../internal/ui/tty/setup.go),
  [`internal/cli/tui_act.go`](../../../internal/cli/tui_act.go),
  [`internal/lifecycle/ops/settings.go`](../../../internal/lifecycle/ops/settings.go).
  The screens are the boards `N-*` and `P-*` of the design canvas "morzer console:
  redesign options", pages "Your 11 points" and "Second pass".

---

## 1. Summary

- **Config is a place.** Parameters and settings are a line each, in groups; the
  chosen one is in full on the right.
- **What you type, you type in its row.** A value opens where it stands, with its
  buttons under it. The setup's questions open the same way.
- **Colour means look here.** What is fine is grey.
- **Commands are one row for each thing to do**, and the keys start with what works
  on the row you are on.

## 2. Motivation

The author's notes on 0.29.0, with what is behind each:

- *Config is a bunch of text.* `configLines` (`internal/ui/tty/detail.go`) prints
  `name = value  source` for every parameter and 47 settings in one detail, a value
  of many lines folded onto one by `oneLine`.
- *Sync and morzer's update checks cannot be turned on from the console.* Both are
  settings, `sync.enabled` and `manager.check`. Spec 0083 row 11 left `config set`
  out "until an operator needs it"; this is that need.
- *Old releases cannot be removed from it.* `release prune` is typed.
- *The commands list too much.* `actionsFor` (`internal/cli/tui_act.go`) offers a
  verify and a restore for every backup listed: 20 rows for 10 backups.
- *The keys are hard to read.* A key is 13 cells from its words at most and one at
  least, the words are cut at 34, and the symbols stand twice, in Unicode and ASCII.
- *An edit in the right column pulls the eyes off the row it changes.*

And from reading the screens again: a healthy installation draws ten green marks, so
the one that needs a look is one of eleven coloured things; and a detail's buttons
stand under its text, so they move as the row changes.

## 3. Current state

- The places are drawn by `placeLines` (`internal/ui/tty/rail.go`): the brand, the
  host, the scopes with their views, the setup, `morzer <version>`, then a run.
- `drawDetail` (`internal/ui/tty/columns.go`) draws the title, the text and then the
  buttons, one or two rows under the text (spec 0086 row 9).
- `panelConfig` reads three reports in one go (`internal/cli/tui.go`):
  `ops.ConfigDiff`, which asks the runtime, then `ops.ConfigList` and
  `ops.ListSettings`, which read files. With the runtime down the first may fail and
  neither of the others is shown.
- `ops.ConfigEntry` has a parameter's type, default, description, permitted values,
  the services it restarts and whether it is set here (`Source`: `installation` or
  `release`). `ops.SettingEntry` has a name, a value and a description only. The
  settings table (`settings` in `internal/lifecycle/ops/settings.go`) has each one's
  `Read` and, where a default is shown in its place, `Stored`.
- `config set --dry-run --json --verbose` of a parameter has a plan event with its
  steps (`record-parameters`, `render-configuration`, and the restarts when the
  product runs); of a setting it has no event and no data at all, only `ok`. A value
  the release refuses ends with exit 2, its error and a hint that names what is
  accepted.
- `release prune` is not a step operation: it takes the lock, writes no journal
  record, and under `--dry-run --json` answers `data.removed`, `data.retained` and
  `data.images`. `releasesPastRetention` says which releases it takes.
- The setup's typed questions use `textinput` with its own drawn cursor, which
  blinks; every other typed line draws `▏` as text, which does not.
- `config edit` opens a `text` parameter in `$VISUAL` or `$EDITOR`, on a file of mode
  0600 in a directory of its own (`internal/cli/config_edit.go`).
- `morzer-console.yaml` holds `theme:` and is written whole by `saveConsoleTheme`.

## 4. Goals / Non-goals

Goals: read a configuration at a glance and change one value without leaving the
row; see at once what needs a look; keep every change behind the same review as
today.

Non-goals:

- **Changing several values at once.** `config apply` does that from a file. One
  value, one review.
- **Secrets.** `secret set` stays a command to copy (spec 0085 row 2).
- **Installing morzer's own updates by itself.** There is no such command.

## 5. Design

### 5.1 The left column

The brand's line has morzer's version at its right, with `↑` before it where a newer
one is published and `↻` where one waits for a restart. The place `morzer` is
`Settings`, on the column's last row, apart from the installations. A run's place
stays after the setup's.

### 5.2 Quiet when fine

A mark that says a thing is well is drawn in the secondary role, as is that row's
value. Accent, warning and failure keep their colours, so a coloured mark is one to
look at. The end of a command stays in colour: it is news.

The Overview's groups have names, as Config's do.

### 5.3 The detail

Title, one line of what state it is in, the buttons, then the facts. The buttons are
then on the same rows whatever the row chosen is, and a long text scrolls under
them. A question's buttons stay under what it asks: that is read first.

### 5.4 Commands and keys

A command with several targets is one row that opens a second list, which has the
same filter line. Typing in the first list finds targets too, so nothing takes
longer than it did.

### 5.5 Config

Files on disk first, since drift is the finding, then the release's parameters, then
the settings in groups. The two file reads are made apart from the comparison, so
values show while the runtime is asked or down.

### 5.6 A value in its row

`Enter` on a value opens it: the row grows into a block on the selected ground with
the field, what it takes, and its buttons. The rest of the list stays readable; the
places are bars. The right column explains and has no buttons meanwhile.

One rule for the whole console: what is typed is typed in its row, and a question
about a command is answered beside its plan. So the setup changes with it, and a
restore's id does not.

### 5.7 What a change runs

`config set -- <name>=<value>`, reviewed and run as every other command. The review
says `<old> → <new>` itself, since a setting's dry run prints nothing. A value of
many lines goes by `--set-file`, from the file the editor saved.

### Alternatives considered

- **The field in the right column**, as a restore's id: one rule fewer to build, but
  the eyes leave the row that changes (the author's note).
- **A field in the middle of the screen, over the list**: spec 0086 took everything
  that floats away.
- **`config edit` with the terminal handed to it**: it opens the editor and records in
  one go, so the change could not be reviewed first (spec 0085 row 1).
- **Every place in the commands list**: it repeats the left column.

## 6. Tests

- The golden screens of every place at 80x24, 120x40 and 170x27, colour off, with the
  new ones: Config, a value of many lines, a value open, a choice open, the commands'
  second list.
- As properties, over every board: one thing is lit; the buttons of a place's detail
  start on the same row whatever row is chosen; a row that is fine has no colour but
  text and secondary.
- Every setting is either set through a review or offered as a command to copy, and
  the two that decide whom to trust are the latter.
- The argv that runs is the one reviewed, for a typed value, a chosen one, a reset
  and a file.
- The editor: unchanged, emptied, failed and gone; the file is removed afterwards.

## 7. Docs

`pages/docs/operating/the-console.md` with each phase, and the changelog.

## 8. Out of scope

- **A console for the setting files of the release itself**: the vendor's.
- **`stop`, `start`, `apply`**: still copied (spec 0085 row 32); nobody asked.

## 9. Decisions

The decision rows are in [decisions.yaml](decisions.yaml). They supersede, in the
phase that builds them, spec 0086's rows 9 (its order), 13 (its groups), 14, 22 (its
name), 70, 75, 78, 80 and 82, spec 0083's row 11 for the three commands named here,
and spec 0085's row 98 for the commands list alone.

## 10. Phasing

- **P1 — Quieter screens.** §5.1 to §5.3, and one blinking cursor for every typed
  line. Rows 1 to 8.
- **P2 — Commands and keys.** §5.4. Rows 9 to 13. Waits on P1.
- **P3 — Config, to read.** §5.5, and Sync's own row. Rows 14 to 19. Waits on P1.
- **P4 — Values in their rows.** §5.6 and §5.7 for a value of one line, and the
  setup. Rows 20 to 26. Waits on P3.
- **P5 — The editor, the switches and old releases.** Rows 27 to 32. Waits on P4.
