# Spec 0086 — Console v3: three columns, and nothing floats

- **Status:** ✅ Implemented. Proposed 2026-12-22, after the author used the
  0.27.0 console; the layout (option A of three), the buttons (style 1) and the
  dim (bars) were chosen on the design canvas, and its Overview and review boards
  approved, the same day. P1 (the columns, with row 23 and most of row 22) was
  built in #907, P2 (nothing floats) in #911, and P3 (the setup, and the rest of
  morzer's place) in #912, all in 0.29.0.
- **Scope:** Rebuilds the console's layout, and moves everything that is drawn
  over it into it. Three columns: places, a list, and the chosen thing with its
  buttons. The palette, the review, a restore's question, a running command, its
  log and the keys are drawn in those columns. What a question keeps out of reach
  is drawn as bars. Touches `internal/ui/tty` and `internal/ui/theme` only. The
  allowlist, the review by `--dry-run`, runs as a child, `sudo`, the reads and
  their schedule, and every command's output stay as they are: no contract
  changes. Setup still hands the terminal over to `init`.
- **Related:** [Spec 0085](../0085-console-v2-scoped-tabs-buttons-and-operations-that-run-in-pl/design.md)
  (the console this rebuilds: §9 lists the rows this supersedes),
  [Spec 0083](../0083-a-redesigned-console-that-bare-morzer-opens/design.md)
  (rows 1 to 3 stay), [Spec 0073](../0073-an-interactive-operator-console/design.md)
  (row 41, the dry run as the review),
  [`internal/ui/tty/shell.go`](../../../internal/ui/tty/shell.go),
  [`internal/ui/tty/focus.go`](../../../internal/ui/tty/focus.go),
  [`internal/ui/tty/runpanel.go`](../../../internal/ui/tty/runpanel.go),
  [`internal/ui/tty/review.go`](../../../internal/ui/tty/review.go).
  The screens are boards `Main` and `A-*` of the design canvas "morzer console:
  redesign options".

---

## 1. Summary

- **Three columns.** Places on the left, a list in the middle, on the right the
  row the list is on and its buttons. In one terminal each is in the same place on
  every screen; a narrower terminal puts the row's detail under the list (§5.1).
- **One light.** One thing on the screen is lit, and `Enter` acts on it.
- **Nothing floats.** A command goes from the palette to its review, its run and
  its end in the same three columns. Its plan is the list all the way: only the
  marks and the times change.
- **A run is a place.** The console stays usable while a command runs, with
  nothing to hide and bring back.

## 2. Motivation

The author's notes on 0.27.0, with what is behind each:

- *Buttons do not respond to the arrows.* The main button stayed lit wherever the
  arrows were. Fixed ahead of this spec, with spec 0085's rows 20 and 61.
- *A lot of messy details.* On a 170 by 27 terminal, 9 of 27 rows are the header,
  the title, the tabs, the buttons, borders, sub-tabs and the status bar. One
  installation's Overview writes the staged version four times.
- *The layout is inconsistent.* One installation's Overview is one pane, its
  Activity two, and all installations' Overview three, stacked. Tabs, sub-tabs
  and filter chips are three levels that look alike. A list's sort and count are
  drawn above its detail.
- *The dim is not strong enough.* A terminal with a least contrast lifts dark
  words. xterm.js at its host's default of 4.5:1 draws `#34354F` words at 5.19:1.
  Bars fixed that ahead of this spec too, but the better answer is less to dim.

A review also puts what matters below its scroll. It prints all of a dry run's
steps, 20 for an update of which 9 take no time and 7 have nothing to do, above
"When it hurts" and "What keeps you safe".

## 3. Current state

- `View()` draws a header, a head strip, the body and a status bar
  (`internal/ui/tty/shell.go`, `content`). `layout()` gives the rail 34 columns
  from a width of 110 and the main area the rest; the main area opens with three
  lines, `mainChrome`: the title, the tabs and the buttons.
- A list and its detail are side by side when the main area is 110 columns or
  more, which the rail makes 144 (spec 0085 row 44).
- Overlays are the palette, the review and a restore's field (`m.acting`), the
  run panel and its question (`m.run`), and the keys (`m.nav.help`). `overlayBox`
  draws each over the screen, whose words `theme.Console.Shade` draws as bars.
- `phases` in `internal/ui/tty/review.go` already puts a plan's steps in three
  phases: serving, down (`downSteps`: `migrate`, `start-services`,
  `recreate-services`) and checks. It gives up on a plan with no down step.
- The console's tests press keys on the model and read the screen as text; 30
  golden screens pin the layout at 80x24 and 120x40 (spec 0085 row 57).

## 4. Goals / Non-goals

**Goals**

- The same columns on every screen of one terminal, and one rule for where a
  thing goes.
- Every action within the arrows and `Enter`, with the single keys kept.
- The state, and what to do next, without scrolling on 80x24.

**Non-goals**

- New actions, reads or commands. What the console can do stays as it is.
- `init` and `installation import` in place: spec 0085 row 42 stands.
- The CLI's own live output (`internal/ui/tty/run.go`), which is not the console.

## 5. Design

### 5.1 The columns

| Column | Holds | Width from 150 columns |
| --- | --- | --- |
| Places | the brand, the host, the scope's places, the installations, setup, morzer, and a run | 28 |
| List | a title line, then rows | the rest |
| Detail | what the list's row is: facts as label and value, then its buttons | 40% of what is left, at least 56 |

No borders. Each column has its own ground; where grounds cannot be drawn (16
colours, `NO_COLOR`) a `│` separates them. The last row, under the list and the
detail, lists the keys that work now.

From 110 to 149 columns the detail is under the list, places beside both. Below
110 the places are not drawn: the first row is the brand, the installation and
the place, and `←` opens the places over the left 28 columns, the rest as bars.
There the detail is its title with one line of its facts beside it, then its
buttons. Under 20 rows it has no room below the list, and `Enter` opens it in the
list's place, as today. The least size stays 60x16.

### 5.2 Places

With one installation: its name, and under it Overview, Services, Releases,
Backups, Activity, Fleet. With several: All installations first, then each
installation with its mark. The one that is open shows its places under it; the
others are one line. Then `Set up another`, and `morzer` with its version.
Digits still choose a place of the open scope.

A place has at most a count. What needs attention is a mark: `✗`, `!`, `↑`.

`morzer` is the manager: its version and what was found, the theme, whether it
checks for updates, and where it runs from. It takes over the morzer row of
Releases, the header's `↑ <v>` and the themes' group in the palette.

### 5.3 The list and the detail

Moving in the list redraws the detail; nothing is opened to be read. One
installation's Overview is a list too: the release, each service, each health
check, then Backup, Config, Doctor and Channel. Each one's detail is what a
sub-tab showed.

`Enter` or `→` on a row goes to its buttons; `←` or `Esc` comes back. The buttons
are as wide as the widest of them, as many to a row as fit, a blank row between
rows, and wrap in reading order. In them `←` `→` move; `↑` `↓` move by row.

A detail has no more than two groups of facts above its buttons. What does not
fit goes behind a button (`Show all 18 checks`), into the log view of §5.6.

### 5.4 The palette and the keys

`ctrl+p` puts the commands in the list, and what the one under the cursor does,
costs and runs in the detail. The places are bars. Labels take the list's width.
`?` puts the keys in the list, in two columns, the other two columns as bars.

### 5.5 A command, from review to end

A review puts the plan in the list, in `phases`' three groups: Prepare (services
stay up), Switch (services down) and Check. Each step has its time in the last
run and a bar of it. Steps with nothing to do are one line with their number. A
plan `phases` cannot place is one group, with no name. The detail holds what
matters: how long, how long down, the backup taken first, what an undo goes back
to, who holds the lock if anyone does, then the command and the buttons. `s`
shows the dry run as it was printed, in the log view, so spec 0073 row 41 holds.

`Enter` on the first button runs it. The list stays, each step taking its mark
and its time. The run is a place at the end of the places, `⠹ Update  8 of 9`,
and the console opens on it. Any other place can be opened meanwhile. Its detail
has the step running, about how long is left, the last lines printed, and Read
the log and Copy the log. At the end the detail says what holds now, or why it
failed and what was put back. Close removes the place.

A restore's question is in the detail, with the field, the places and the list as
bars. So is `q` while a command runs.

### 5.6 The log view

A log, a dry run as printed and a doctor's whole report are drawn over the list
and the detail together, the places beside them. `Esc` comes back to where it was
opened.

### 5.7 Text

- One place says a thing. A staged release is on its row, and as `↑` on the
  installation's name; no strip or header repeats it.
- Times under a second are `<1 s`, others whole seconds or `m:ss`. Nothing is
  `0ms` or `16.0s`.
- An operation with one release says that one; `→` stands only between two.
- Labels are words, not capitals, and sentences only where one is needed.

### 5.8 Alternatives considered

- **One page** (option B): the state in a sentence, the next step under it, and
  everything opened as its own page. Lost because two sections cannot be seen at
  once, and it changes the most.
- **One frame** (option C): today's layout on one grid. Lost because popups stay,
  so the screen behind one still has to be dimmed.
- **Popups over the columns.** Lost: a review hides the list it is about, and a
  running command has to be hidden to use the console.
- **Buttons one a line** (style 3). Lost to style 1 by the author's choice.

## 6. Tests

- Golden screens of every board at 80x24, 120x40 and 170x27, colour off, replace
  spec 0085 row 57's.
- For every place at each of the three sizes: exactly one lit thing, by its mark
  with colour off and by its ground with colour on, and what it names is what
  `Enter` does. This is the author's first note as a property.
- The columns start at the same cells on every place at one size.
- A run from review to end keeps the list's steps at their rows.
- The model tests of spec 0085 that press keys stay, with the keys below.

## 7. Out of scope

- Resizing the columns with the mouse: nobody asked for it, and three fixed
  layouts are tested.
- Colours of the operator's own: the three themes stay.
- A second run at the same time: spec 0085 row 17 stands.

## 8. Risks

- **Keys change meaning.** `←` `→` moved between tabs and move between columns
  now; `[` `]` moved between sub-tabs. The digits, the single letters, `ctrl+p`
  and `/` keep theirs, and the last row says what the arrows do.
- **It is most of the console's drawing.** P1 alone leaves the palette, the
  review and the run as they are today, over the new columns, so each phase can
  be released.
- **Grounds on the terminal's own background.** Under the `system` theme the list
  is on a background the console does not choose. A light terminal reported as
  dark would get dark columns beside a light list. `theme: dark` and `light`
  paint all three.

## 9. Decisions

The decision rows are in [decisions.yaml](decisions.yaml). Spec 0085's rows 3 to 6,
9, 14 to 16, 21 to 24, 26, 29, 36, 43, 44, 46, 48, 52 to 55, 57, 69, 71, 74 to
76, 85, 101 and 105 to 109 describe the layout this replaces; each phase answers
for the ones it changes.

## 10. Phasing

- **P1 — The columns.** §5.1 to §5.3 and §5.7: places, lists, details with their
  buttons, the three sizes and the keys. Palette, review, run and keys stay
  overlays, and all installations' Overview, `morzer` and setup keep today's
  content in the new columns. Rows 1 to 12.
- **P2 — Nothing floats.** §5.4 to §5.6: the palette, the review, the run, the
  questions, the keys and the log in the columns. Rows 13 to 21. Waits on P1.
- **P3 — Every installation, setup and morzer.** §5.2's `morzer` place, setup in
  the columns, all installations' lists, and the docs page rewritten. Rows 22 to
  25. Waits on P2.
