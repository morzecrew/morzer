# RFC 0083 — A redesigned console that bare morzer opens

- **Status:** ✅ Complete — shipped 2026-12-13 and 2026-12-14, all four
  phases: P1 the port to Bubble Tea v2 (#769, #770), P2 the console bare
  `morzer` opens (#771), P3 the palette and the reviewed hand-over (#772),
  P4 the setup screen (#773). Rows 72 to 75 record what review of P4
  changed; #777 tracks an import's sudo check (row 75). Proposed by the
  author 2026-12-06. The direction
  (a command console in the manner of k9s, laid out and coloured like
  gh-dash) and the four screens sketched for it were agreed by the author
  the same day. The `OPEN` rows were ruled as leaned on 2026-12-13. The
  screens were then drawn cell by cell and approved by the author on
  2026-12-13: §5.3 to §5.7 carry them, and decisions 18 to 21 record the
  four choices the drawing made that this document had not.
- **Scope:** Makes the operator console morzer's front door. Bare `morzer`
  opens it on an interactive terminal, and does exactly what it does today
  everywhere else. The console is ported to Bubble Tea v2 and rebuilt from
  its own components instead of CLI views drawn into panes. Focus,
  scrolling and the mouse work in every pane. It gains an actions palette,
  a `:` bar to jump between views, a plan-and-confirm overlay, and a
  first-run screen that sets up an installation through `init`.
  The boundary is unchanged: the console reads typed reports and acts only
  by handing the terminal to an existing command, so it gets no write path
  of its own. The CLI and the hexagonal core keep every behaviour they
  have. No state schema, manifest field, exit code or `--json` output
  changes.
- **Related:** [RFC 0073](../0073-an-interactive-operator-console/design.md) (the
  console this replaces, whose decisions 1, 2, 9, 18, 20, 28 and 29 this
  supersedes and whose decisions 4, 10 and 31 it keeps),
  [`internal/ui/tty/console.go`](../../../internal/ui/tty/console.go),
  [`internal/ui/tty/console_act.go`](../../../internal/ui/tty/console_act.go),
  [`internal/cli/tui.go`](../../../internal/cli/tui.go),
  [`internal/cli/init_wizard.go`](../../../internal/cli/init_wizard.go),
  [`internal/cli/root.go`](../../../internal/cli/root.go),
  [`go.mod`](../../../go.mod). References studied:
  [k9s](https://github.com/derailed/k9s),
  [gh-dash](https://github.com/dlvhdr/gh-dash),
  [Crush](https://github.com/charmbracelet/crush) (FSL-licensed: studied,
  not copied), [lazygit](https://github.com/jesseduffield/lazygit),
  [pug](https://github.com/leg100/pug) (MPL-2.0: a copied file stays MPL).
- **Origin:** an operator's report that the console does not scroll and
  that j and k do nothing, and that it reads as CLI output in boxes rather
  than an interactive tool.

---

## 1. Summary

On an interactive terminal, `morzer` with no arguments opens the console.
Every other run of bare `morzer` gives what it gives today: help on stdout
with exit 0, or under `--json` the JSON usage error with exit 2. The console is ported to Bubble Tea v2 first, with no visible
change, so the port and the redesign are reviewed apart.

The redesign has four parts:

- **A new shell:** view tabs with counts, a filter bar, a table, a preview
  pane with its own tabs, a status bar of key hints and freshness, and a
  strip for a running operation. All of it is drawn from typed reports by
  the console's own components.
- **One focus model:** j, k, the arrows, PgUp, PgDn, Home, End and the
  mouse wheel move whatever has focus, in every pane and at every width.
- **Actions:** ctrl+p lists the actions for the selection, each with the
  exact command it runs. `:` jumps between views. Every action still goes
  through RFC 0073's review and hand-over, now drawn as an overlay.
- **A first-run screen:** on a machine with no installation, it fills
  `init`'s options in the console and hands the terminal to the
  `morzer init …` it built. No secret is typed into the console.

`morzer tui` stays as the explicit spelling.

## 2. Motivation

- **Scrolling and j/k do not work where an operator expects them to.**
  - On a wide terminal the list keeps the focus, and j and k move its
    cursor. A panel scrolls only after Tab or Enter has given it the
    focus (`console.go:536-538`, `console.go:554-561`), and a test pins
    that behaviour (`console_internal_test.go:352`).
  - Nothing handles PgUp or PgDn.
  - The program never enables mouse reporting (`console.go:123-128`), so
    the wheel does nothing.
  - These are not framework limits: bubbles' viewport binds PgUp, PgDn
    and the wheel, and Bubble Tea enables the mouse with one option.
- **The panels are CLI output in boxes.**
  - Each panel renders its report through the registered CLI view at the
    pane's width (`console.go:734-751`; RFC 0073 decisions 20 and 29).
    That kept P1 small and kept the console and the CLI byte-identical,
    and it is why the console reads as `morzer status` in a frame.
  - A table cannot be sorted or selected row by row when it is lines of
    text, and a list cannot be drilled into.
- **The stack is frozen.** Bubble Tea v1's last release is v1.3.10
  (September 2025). v2 has been stable since 2026-02-24 and is at v2.2.0,
  with bubbles v2.2.2 and Lip Gloss v2.1.1. Every reference worth copying
  on this stack (gh-dash, superfile, Crush) is on v2. v2 also brings what
  this design needs: layers for overlays, viewport search highlights, and
  OSC 52 copy over SSH.
- **There is no first run.**
  - On a machine with no installation, `morzer tui` shows an empty list.
  - Setting up is `morzer init` with flags, or the CLI wizard
    (`init_wizard.go`), which asks its questions one prompt after another
    in the normal screen.
  - For someone meeting morzer for the first time, the command they are
    most likely to type, `morzer`, prints forty lines of help.

## 3. Current state

Verified against `origin/main` at 80f62b9d (0.23.0).

- **Entry.** The root command has no `Run` (`root.go:551-585`), so bare
  `morzer` prints cobra's help on stdout and exits 0. `morzer tui`
  (`tui.go:17-49`) refuses `--json`, a run that is not rich, and input
  that is not a terminal. "Not rich" covers `--plain`, CI and `TERM=dumb`
  (`tui.go:52-60`, `render.go:23`, `render.go:95`). `tui` is
  machine-scoped, since a host may hold several installations.
- **The console.**
  - **Size:** `console.go` is 951 lines and holds the program, the
    model, the keys and the layout. Its internal test is 987 lines.
  - **Program:** it runs with the alternate screen and no mouse
    (`console.go:123-128`).
  - **Keys** (`console.go:504-567`):
    - `q` quits, `?` opens help, `r` refreshes or runs an on-request
      panel;
    - `1`–`9` and `0` pick a panel;
    - `tab` toggles between list focus and panel focus;
    - `j`/`k` move the list cursor, or scroll the panel when it has
      focus;
    - `enter` selects the installation under the cursor;
    - `a` opens actions.
  - **Panels:** overview, releases, backups, history, services, logs,
    doctor, configuration, sync and fleet. Each is drawn by `ui.Render`
    of the registered view (`console.go:751`).
- **Actions** (`console_act.go`, 317 lines; RFC 0073 §5.8 and decisions
  41–44):
  - The allowlist is `backup`, `restart` of a listed service,
    `update --to` and `rollback --to`.
  - The review is the command's own `--dry-run`, captured up to 64 KiB.
  - The review is voided if the installation, release, lock holder or
    stop changes before the hand-over.
  - The command runs on the normal screen, and its output stays until
    Enter.
- **The init wizard** (`init_wizard.go`, 494 lines):
  - It uses huh forms over the same `ops.InitOptions` the flags fill. It
    is "a front-end over the flags, never a second path", and prints the
    command line that would have produced its answers
    (`init_wizard.go:22-28`).
  - It runs only at an interactive terminal, without `--yes`, `--json` or
    `--quiet`, and when a required value is missing
    (`init_wizard.go:35-60`).
  - `init --dry-run` exists and plans without writing (`ops/init.go:319`,
    `338`, `359`).
- **Dependencies** (`go.mod:8-13`): bubbles v1.0.0, bubbletea v1.3.10,
  huh v1.0.0, a Lip Gloss v1.1.1 pseudo-version, x/ansi v0.12.0, and the
  v1 teatest.
  - Charm packages are imported by nine non-test files: five in
    `internal/ui/tty`, one each in `internal/cli`, `internal/release`,
    `internal/ui` and `internal/ui/theme`.
  - Depguard denies Lip Gloss in every `internal/ui` package except
    `theme` and `tty` (`.golangci.yml:101-113`).
- **The theme.** `internal/ui/theme` defines roles that carry a symbol as
  well as a colour, with an ASCII fallback. `NO_COLOR` and `--no-color`
  switch colour off in one place (RFC 0073 decision 9; RFC 0019 §5.6).

## 4. Goals / Non-goals

**Goals**

- Bare `morzer` on an interactive terminal opens the console. Every other
  invocation behaves byte for byte as today.
- The console is where an operator observes, acts and sets up. Every
  action is a CLI command, shown before it runs.
- Focus, scrolling and the mouse work in every pane at every width, with
  the keys people bring from k9s, lazygit and less.
- Panels are tables, lists and detail panes drawn from typed reports, not
  CLI text.
- Bubble Tea v2, with its tests headless as today.

**Non-goals**

- **A write path in the console.** It still acts only by handing the
  terminal to an existing command (RFC 0073 decisions 4 and 31). That is
  what keeps the lock, the journal and every gate in one place.
- **Replacing or deprecating the CLI.** The CLI is the contract, and the
  console is a client of it.
- **Plaintext secrets or trust decisions in the console** (RFC 0073
  decision 10, `LOCKED`; decision 3 here). A secret is typed into a
  command such as `secret set`, in its own process, never into the
  console.
- **A daemon, a web UI, or a second binary.**
- **Theme configuration or skins.** One palette, with a light variant and
  the ASCII fallback.
- **Bulk operations across installations or a fleet.**

## 5. Design

### 5.1 Entry: bare `morzer`

The root command gains a `RunE` that runs only with no arguments:

```text
morzer                      interactive terminal  -> console
morzer                      not interactive       -> help on stdout, exit 0 (today's bytes)
morzer --json                                     -> the usage-error envelope, exit 2 (today's bytes)
morzer --help | help | -h                         -> help, always
morzer tui                  interactive terminal  -> console
morzer tui                  anything else         -> today's refusal and exit code
```

The choice is made before the root's setup runs. Today bare `morzer` never
reaches `PersistentPreRunE`, so a bad persistent flag value
(`morzer --log-format=bogus`) still prints help and exits 0. On the
fallback path nothing new runs, so that stays true; only the console path
runs setup, as `tui` does.

- **What counts as interactive:** the same conditions `morzer tui`
  checks: not `--json`, a rich run (so not `--plain`, CI or `TERM=dumb`),
  and input that is a terminal. Bare `morzer` falls back to help instead
  of refusing, because it did not ask for the console. `morzer tui` keeps
  its refusal, because it did.
- **Scope:** bare `morzer` is machine-scoped like `tui`. It must start
  on a machine with no installation, and there it opens the first-run
  screen (§5.6), never an error.
- **Scripts are safe.** Anything that runs `morzer` with no arguments
  through a pipe, from a unit or under CI still gets help on stdout, as
  cobra prints it. With `--json` it still gets today's usage-error
  envelope (`"morzer" requires a subcommand`) and exit 2. Nothing that
  parses either breaks.

### 5.2 The port to Bubble Tea v2, first and alone

Before any visible change, one PR moves the module to:

- `charm.land/bubbletea/v2`, `charm.land/bubbles/v2` and
  `charm.land/lipgloss/v2`;
- huh v2 and teatest v2.

The changes are mechanical and follow each library's upgrade guide:

- `tea.KeyMsg` becomes `tea.KeyPressMsg`;
- `View()` returns a `tea.View`, which carries the alternate screen and
  the mouse mode;
- mouse messages are split by kind;
- colours are `color.Color`, and `AdaptiveColor` goes;
- the viewport takes options.

The exit gate is today's tests passing against the same behaviour. A test
that pinned a v1 rendering detail may change only where the change is
named in the PR. The theme's colours are carried across unchanged in this
step.

### 5.3 The shell

The approved layout, on a terminal 154 columns wide. The narrow layout is
at the end of this section.

```text
▬ ▬ morzer │ Installations 6 ✗1   Services 14 ✗1   Releases ↑2   Backups !1   Operations ⠹1   Fleet 6         prod-eu-1 · debian 13 · docker 28.1 · 0.25.0
/ filter installations                                                                                                             sort attention · 6 of 6
╭─ Installations ──────────────────────────────────────────────────────────────────────────╮╭─ analytics  prod · /srv/analytics · compose ───────────────╮
│    NAME       PROFILE  RELEASE          HEALTH   BACKUP          NEEDS                   ││ Overview  Services ✗  Releases ↑  Backups  History  Config │
│ ✗  analytics  prod     2.0.1 → 2.1.0    ●●●●✗    9 h · 1.8 GB    worker restarting       ││                                                            │
│ !  wiki       prod     3.2.0            ●●●      26 h · 2.2 GB   backup failed, retrying ││ ✗ worker keeps restarting                      since 11:42 │
│ ↑  notes      staging  1.4.2 → 1.5.0    ●●●●●    10 h · 640 MB   update ready            ││ 7 restarts in 10 min · killed at its 512 MiB limit         │
│ ✓  git        prod     16.4.1           ●●●●     11 h · 12.3 GB                          ││ l logs   R restart   u update, 2.1.0 doubles the limit     │
│ ✓  mail       prod     4.1.0            ●●●●●●   11 h · 3.1 GB                           ││                                                            │
│ ·  metrics    dev      0.9.2            ○○       —               stopped by you, 3 d     ││ Release  2.1.0 ready                              u review │
╰────────────────────────────────────────────────────────────── 1 needs you · enter opens ─╯│ installed  2.0.1 · 12 days · can roll back to 1.9.4        │
╭─ Operations ─────────────────────────────────────────────────────────────────────────────╮│ available  2.1.0 · signed ✓ by key …a91f · 18 MB           │
│ ⠹ backup wiki        upload to offsite · step 3 of 4                timer   1:12         ││                                                            │
│   ✓ snapshot ─ ✓ compress ─ ▸ upload ─ · verify                                          ││ Services  ●●●●✗ 4 of 5                                     │
│ today                                                                                    ││ ✓ web  ✓ api  ✓ db  ✓ cache  ✗ worker ▁▂▃▅▇ 7 restarts     │
│ ✗ backup wiki        failed at upload: offsite said 403             timer  03:00         ││                                                            │
│ ✓ backup analytics   1.8 GB in 2:41                                 timer  03:00         ││ Backup ✓  9 h ago · 1.8 GB · offsite · next 03:00          │
│ ✓ sync               fleet eu · 6 machines agree                    timer  00:00         ││ Host checks !  ✓ 23 pass · ! /srv is 81% full              │
│                                                                                          ││                                                            │
│                                                                                          ││ Log worker                                           l all │
│                                                                                          ││ 11:52:30 WARN  rss 498 MiB of 512 MiB                      │
│                                                                                          ││ 11:52:31 ERROR killed: memory limit reached                │
╰───────────────────────────────────────────────────────────────── journal · :ops for all ─╯╰───────────────────────────────── read 4s ago · J/K scroll ─╯
↑↓ move  enter open  tab next pane  / filter  : go to  ctrl+p actions  ? all keys                                                ● read 12s ago  r refresh
```

- **The header** is two rows, with no box around them.
  - Row one is the brand, `▬ ▬ morzer` (decision 21), then the view
    tabs, then on the right the host strip: host, OS, engine, morzer's
    version.
  - A tab carries a count where a count is cheap, and a badge with the
    symbol and number of what needs a look in it: `✗1` failed, `!1`
    warned, `↑2` updates ready, `⠹1` running.
  - Row two is the filter on the left, and the sort and count on the
    right. After Enter it carries the breadcrumb instead
    (`Installations › analytics › worker   esc back`), and a search in a
    pane shows its place there (`/memory  match 3 of 9 · n/N`).
- **Views** are tabs: Installations, Services, Releases, Backups,
  Operations (the journal) and Fleet, with counts where a count is cheap.
  - Views over state (installations, releases, backups, operations) may
    span the machine's installations, with an installation column.
  - Views that poll the runtime (services, logs) follow the selected
    installation. This keeps RFC 0073 decision 6: the inventory reads
    state alone, and only the selected installation's runtime is polled.
- **Native components.** Each view maps its typed report (`ops.Status`,
  the releases, backup and history reports, the fleet rows) to rows and
  fields. The CLI's views are no longer drawn into panes.
  - Formatting both sides need (sizes, durations, relative times, health
    symbols) lives once, in `internal/ui`, and both use it.
  - Reports arrive already redacted, as today, so decision 3 holds.
- **Freshness.** Every view and preview shows when it was read and keeps
  its error and its last success apart, as RFC 0073 decision 7 requires.
  - The status bar ends with the read and its key:
    `● read 12s ago  r refresh`. Each pane's bottom border says when its
    own content was read (`read 4s ago · J/K scroll`).
  - **A read that fails** keeps what was read last on screen and marks it
    in three places: a strip under the header names the error and the
    time of the last good read, with `r retry` and `enter why`; each
    pane's footer becomes `as of 11:42:10 · not current`; and the status
    bar becomes `✗ read failed 8s ago · last good 11:42:10  r retry`.
    Nothing is blanked, and nothing read before the failure is drawn as
    current.

    ```text
    ✗ can't read docker on prod-eu-1  permission denied on /var/run/docker.sock             showing what was read at 11:42:10, 3 min ago   r retry   enter why
    …
    ↑↓ move  enter open  tab next pane  / filter  : go to  ctrl+p actions  ? all keys                       ✗ read failed 8s ago · last good 11:42:10  r retry
    ```
- **Attention** sorts first: a hold, a failed or restarting service, a
  failed last operation, an update ready, a doctor failure. The preview
  leads with what needs attention and the keys that act on it
  (`l logs   R restart   u update, 2.1.0 doubles the limit`).
- **The installations table** has these columns: the row's worst symbol;
  name; profile; release, with `→ 2.1.0` when an update is ready; health
  as one pip per service (`●` up, `✗` failed, `○` not running); the last
  backup as age and size; and NEEDS, one phrase in the colour of the
  row's symbol. The selected row is drawn on the selected role with an
  accent bar on its left edge.
- **The operations pane** sits under the table on the Installations view.
  It opens with §5.5's strip, the running operation and its steps
  (`✓ snapshot ─ ✓ compress ─ ▸ upload ─ · verify`), then lists the
  journal by day. Each entry says who started it, `timer` or `you`.
- **Narrow terminals** (under about 110 columns) show one pane at a time.
  - The list keeps the table and the operations pane, and `tab` still
    moves between them.
  - Enter opens the preview at full width. Row two then carries the
    breadcrumb, `Installations › analytics   esc back`, and Esc comes
    back, as today.
  - The tabs keep their badges and drop their counts
    (`Installations ✗1  Services ✗1  Releases ↑2  Backups !1  Ops ⠹1  Fleet`).
    The host strip moves to the terminal's window title.
  - The status bar keeps only the keys that still apply.

### 5.4 One focus model

- **Focus ring.** Exactly one pane has focus, marked by its border.
  - `tab` and `shift+tab` move focus between the panes.
  - A mouse click focuses the pane under the pointer and selects the row
    under it.
- **Movement keys move whatever has focus:**
  - `j`, `k` and the arrows move one line;
  - `PgDn`, `PgUp`, `ctrl+d` and `ctrl+u` move a page or half a page;
  - `g` and `G`, or `Home` and `End`, go to the top or the bottom.
- **The wheel** scrolls the pane under the pointer without moving focus.
- **The preview scrolls without taking focus.** `J` and `K` (shift)
  scroll it while the table has focus. On a wide terminal the table keeps
  focus by default, as today, so moving down the table changes the
  preview.
- **Enter and Esc.** Enter drills in: an installation, then a service,
  then its logs. Esc pops, along a breadcrumb in the header.
- **Discoverability.** `?` lists every binding. The status bar shows the
  bindings for the pane with focus, built from the same `key.Binding`
  values, so the hints cannot drift from the keys.
- **The `?` overlay** sits over the dimmed console. It has a field to
  find a key by name or by what it does, and three groups of keys:
  - **Move:** `↑ ↓ j k` one line; `PgDn PgUp` a page; `ctrl+d ctrl+u`
    half a page; `g G` top and bottom; `tab shift+tab` next and previous
    pane; `enter` open; `esc` back along the breadcrumb; `J K` scroll the
    preview.
  - **Find:** `/` filter this list; `n N` next and previous match; `:` go
    to a view or an installation; `s` sort by attention, name or age;
    `ctrl+p` actions; `1` to `6` the six tabs; `?` this list; `q` quit.
  - **Act on the selection:** `r` read everything again now (decision
    18); `R` restart the selected service, shown with its downtime
    (`restart worker · ~8 s down`); `u` review the update; `l` logs;
    `b` back up now; `d` run doctor; `c` copy the command. Every action
    is reviewed first.

  Below the keys it lists every symbol beside its ASCII form (§5.7), and
  then the mouse: a click picks a pane and a row, the wheel scrolls what
  is under it, and shift+drag selects text.
- **Mouse capture** breaks the terminal's own text selection. Most
  terminals select with shift held while the mouse is captured, and the
  help screen says so. Whether the mouse is on by default is decision 13.

### 5.5 Actions: the palette, the `:` bar and the confirm overlay

- **ctrl+p** opens a filterable list of the actions for the selection.
  Each row is:
  - a label;
  - the exact argv it runs, starting with the console's own scope as
    RFC 0073 decision 43 requires;
  - what it costs, where the console can read it (`~8 s down`,
    `data back 9 h`);
  - the key bound to it, if any. `R` restarts the selected service;
    restarting every service and restoring have no key (decision 18).

  It lists navigation, the reads the console runs on request (doctor,
  logs), and the allowlisted commands. `tab` copies the command, by
  OSC 52 where the terminal supports it. Nothing outside the allowlist
  runs from the palette: an action that is not allowlisted is offered
  only as "copy the command". The row under the cursor is spelled out
  below the list: what it runs (`$ sudo morzer --config
  /etc/morzer/analytics.yaml restart worker`) and what it does (`stops and
  starts worker only; web, api, db and cache keep serving`).
- **`:`** jumps to a view by name or alias (`:inst`, `:svc`, `:rel`,
  `:bak`, `:ops`, `:fleet`, `:doc`, `:cfg`), with tab completion.
- **The review and the hand-over are RFC 0073 §5.8's, unchanged**
  (decisions 13, 14 and 41–45).
  - **Overlay:** the command's own `--dry-run` output is shown in an
    overlay over the dimmed console, beside what the console can read
    for itself: downtime, the lock, the rollback path. As drawn for
    `update analytics 2.0.1 → 2.1.0`:
    - **The plan**, numbered as the command will run it, each step with
      its cost where one is known (`~2:40`, `down`, `up`).
    - **When it hurts:** the run as a bar of cells in three phases, with
      the time each starts and a legend:

      ```text
      ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
      0:00                                     4:15   5:25
      ━━ serving while it backs up and pulls   ━━ down 40 s   ━━ checks
      ```

    - **What it costs:** downtime per service, the disk it needs against
      what is free, and what happens to data (`3 migrations, forward
      only`).
    - **What keeps you safe:** the backup it takes first, the release it
      can roll back to, the signature and when its key was approved, and
      the lock.
    - Warnings the console can read (`! worker is restarting now`) and
      the line of the release notes that bears on them.

    A duration is one the console can read: the journal's last run of
    the same step, or a size from the plan. A step with none shows none,
    and the bar draws that phase without a time rather than a guess.
  - **The command line:** the overlay shows the command it will run, with
    "Run", "Copy" and "Cancel".
  - **Revalidation:** the command checks everything again when it runs;
    a review is not authorization.
  - **Hand-over:** Run hands over the terminal; the command's output
    stays on the normal screen until Enter.
- **The strip** at the bottom of every view shows an operation that is
  running on this machine. It reads the journal and the lock: type,
  installation, current step, and elapsed time. It is a read, and it
  shows unattended operations as well as the operator's. A percentage is
  drawn only for steps whose journal entry records progress. None does
  today, so the strip shows the step.
- **Root.** The console runs as whoever started it and never elevates
  itself. When a command needs root and the console is not running as
  root, the command shown in the review starts with `sudo`. sudo's own
  prompt asks for the password on the normal screen, after the
  hand-over. `sudo` goes only where the tree the command acts on is the
  same under root: an installation listed from the system tree, a setup
  under the console's `--root`, anything on a Mac. On Linux the default
  tree follows the effective user, so a setup without `--root` runs as
  the console's user, in that user's tree. This is decision 12.

### 5.6 First run and setup

- **When it shows.** On a machine with no installation, the console
  opens the setup screen. Its header is the brand and
  `no installation on this machine yet`, with the host strip
  (`new-host · ubuntu 24.04 · podman 5.4 · 0.25.0`) on the right. It is also reachable from the palette as "Set
  up another installation".
- **Tabs.** It offers:
  - New, from a release: `init`;
  - Rebuild from an export: `installation import <path> --identity <file>`;
  - Rebuild from a backup: `installation import --from-backup --identity <file>`;
  - Join a fleet: `init` with the sync flags.

  The two rebuild tabs restore the installation's identity and nothing
  more. `installation import` installs no release and restores no data;
  its sequence is import, then `morzer update <bundle>`, then
  `morzer restore` (`installation.go:250-261`). After the import, the
  console opens on the imported installation and shows those two commands
  as the next steps, offered to copy unless decision 11 allowlists them.
  The form asks for the path of the recovery identity file, never its
  contents.
- **Scope.** Setup's argv carries the console's `--root` and the new
  installation's own `--product`, never the selected installation's
  `--config`. RFC 0073 decision 43's scope rule is about acting on an
  installation the console shows; a new one has no scope until its
  command names it. A console started with `--config` shows only that
  scope (RFC 0073 §5.1) and offers no setup.
- **The form.**
  - It is the init wizard's questions, moved into the console as
    embedded huh v2 forms, step by step with a step rail: Release,
    Product, Profile, Runtime, Domain, Recovery key, Review, each showing
    its answer once given.
  - The runtime step lists each runtime the release supports with
    whether its engine is here: `✓ podman 5.4 found, rootful`,
    `✗ docker not found`, `macOS only · not this machine`.
  - Answers are kept in memory while the console runs, so leaving the
    screen and coming back loses nothing. They are never written.
  - It fills the same `ops.InitOptions`, so the wizard stays "a
    front-end over the flags, never a second path".
  - Beside the form, the command line grows as it is answered. It is
    produced by the function the CLI wizard already uses to print its
    command line, so the two cannot disagree. That function leaves out
    `--runtime` today (`init_wizard.go:418-484`), so for a release with
    several runtimes the printed command is refused by `init`. P4 adds
    the runtime to it, with a test that renders `quadlet`; the setup
    argv always carries the selected runtime.
- **Checks.** Those of init's preflight checks that only read are re-run
  as the answers change, and are shown by their check IDs. A check that
  writes a probe runs only in the reviewed `init`.
- **No secret and no trust decision is taken in the console** (decision
  3).
  - The form asks nothing secret.
  - **Recovery:** the form offers the two choices that write nothing
    during the review: an existing age public key, or
    `--no-recovery-recipient` with the warning `init` gives for it. A
    recovery recipient is a public key, not a secret. Generating a key
    writes a private identity, so it stays in the CLI wizard and in
    `morzer secret recipients generate-recovery-key <path>`, which the
    form names as the way to make one, ideally on another machine.
  - **Secrets init cannot generate:** `init` generates what the release
    declares a generator for, and only warns about the rest: "secret(s)
    still to be set before `apply`" (`ops/init.go:1371-1398`). It does
    not prompt for them. After `init`, the setup screen lists those
    secrets, each with its `morzer secret set <name>` command to copy, and
    the installation's preview keeps them as attention until they are
    set. `secret set` reads the value in its own process, so the console
    never sees it. Whether `secret set` joins the allowlist is decision
    11.
  - **The shipped key:** the release's signature is shown as the read
    `release verify` gives. But the handed-over `init` decides nothing
    by itself today. When the form supplies the product and a recovery
    choice, the wizard does not run (`init_wizard.go:35-60`). So `init`
    asks no question and trusts a key the release ships, without the
    wizard's check that the bundle it runs against carries the key that
    was approved (`ApprovedKey`, `init_wizard.go:249-251`). How the
    operator's trust decision stays in `init` and is bound to the bundle
    is decision 17.
- **Review and run.** Each tab's command is reviewed by its own
  `--dry-run`: `init --dry-run` for the new and fleet tabs, and
  `installation import --dry-run` for the rebuild tabs, each with the
  built argv. Run hands the terminal to that command, under `sudo` only
  where decision 12 puts it. When it ends, the console reopens on the
  new installation.
- **The allowlist** gains `init` and `installation import`, each
  reviewed by its `--dry-run`. That is decision 11's lean; no other
  command is added by this RFC.

### 5.7 The look

- **Palette.** The theme's roles take these values. Dark is modelled on
  gh-dash's default theme, with grey text lightened so that body text
  meets 4.5:1 on the dark ground. Light keeps each hue and darkens it
  until it meets 4.5:1 on the light ground (decision 19).

  ```text
  role       dark      light
  ground     #171728   #F7F7FB
  text       #E2E1ED   #1E1D33     13.6:1  15.4:1
  secondary  #8A8FC9   #54588F      5.8:1   6.2:1
  faint      #5D6190   #767AA3      3.0:1   3.9:1
  border     #383B5B   #CFD0E3
  rule       #2A2C48   #E1E2EE
  selected   #39386B   #E3E2F8
  accent     #A6A3FF   #5B57D6      7.8:1   5.2:1
  ok         #3DF294   #0A7A45     12.0:1   5.1:1
  warn       #F2C94C   #8A5D00     11.1:1   5.4:1
  fail       #F23D5C   #C01D39      4.7:1   5.7:1
  ```

  Faint is the one role under 4.5:1, so it never carries text a reader
  needs: it is for empty pips, a stopped row's blank backup, a step not
  yet reached. Rule is the line between rows and between a pane's
  sections; border is a pane's edge.
- **Light terminals.** A light variant is chosen from Bubble Tea v2's
  background-colour report.
- **The brand.** The header opens with `▬ ▬ morzer`: two U+25AC, the
  letter M in Morse, then the name. Mark and name are both the accent,
  the name in bold (decision 21).
- **Symbols.** Every state has a symbol as well as a colour, and an ASCII
  form for terminals without Unicode:

  ```text
  ✓  +   healthy, done            ▸  >   current step
  ✗  x   failed                   ·  .   pending, stopped
  !  !   needs a look             »  -   skipped
  ↑  ^   update ready (new)       ↺  <   rolled back
  ⠹  |   running (the spinner)    ●  o   up: a service, a fresh read
                                  ○  .   not running
  ```

  `↑` is the one new symbol (decision 20). Running is the theme's
  spinner, whose ASCII frames are `| / - \`.
- **Fallbacks.** The symbols that accompany every colour, the ASCII
  fallback and `NO_COLOR` all stay. Roles are still the only way a view
  picks a colour, so depguard keeps Lip Gloss out of `internal/ui`
  outside `theme` and `tty`.
- **Borders** are rounded. A pane's title sits in its top border, and its
  footer (when it was read, and its keys) in its bottom border. The tab
  and table styling follows gh-dash. No other configuration is added.

### 5.8 Where the code lives

- **Package.** The console stays in `internal/ui/tty`, as RFC 0073
  decision 19 placed it, split into one file per view and one each for
  the shell, focus, palette, overlay and setup. `console.go` stops being
  the 951-line file it is.
- **The CLI's part.** It keeps composing the reads and the action
  controller and passes them in, as today (RFC 0073 §5.2).
- **The setup screen's form** needs `ops.InitOptions` and the
  command-line renderer from `internal/cli`, which `tty` cannot import.
  Both are passed in as values and functions, the way the reads are.

### 5.9 Alternatives considered

- **Stay on Bubble Tea v1 and fix focus and scrolling.** This would fix
  the report in a day. But the redesign would then be built on a line
  with no release since September 2025, overlays would be faked by
  splicing strings, and v2's viewport search would be rebuilt by hand. The
  fixes come with P2 anyway.
- **tview** (k9s's stack). It has focus, mouse and tables built in, so
  it would save work. Against it: it is a full rewrite of the console and
  every teatest, it has one maintainer, and its styling cannot reach the
  look the author chose.
- **ratatui or Textual.** Both are richer out of the box, and Textual
  has a palette, focus chain and DataTable built in. But either means a
  second binary and language for one screen of a Go tool.
- **Keep drawing the CLI views into panes.** This is the cheapest way to
  keep the console and the CLI byte-identical, and it is what the
  operator reported as "CLI output in boxes". Rows that can be selected,
  sorted and drilled into need data, not lines.
- **A separate `morzer-console` binary or package.** Rejected for the
  reason RFC 0073 decision 1 gave: one binary, one release, one
  signature.
- **Bare `morzer` opens the console even when not interactive, and
  refuses.** That would break every script that runs `morzer` for its
  help. Falling back to help costs nothing.

## 6. Tests

Each phase's gate, headless with teatest v2 unless marked:

- **T1 Entry matrix.** Bare `morzer` with a terminal, a pipe, `--plain`,
  `CI=1`, `TERM=dumb` and `--json`, and with a bad persistent flag value
  such as `--log-format=bogus`. Only the first opens the console. The
  rest give today's bytes and exit codes: help on stdout with exit 0, and
  under `--json` the usage-error envelope with exit 2. `morzer tui`
  under the same matrix keeps today's refusals and exit codes. `--help`
  prints help under all of them.
- **T2a No installation, before setup** (P2). Bare `morzer` on a machine
  with no installation opens the screen naming `morzer init`, with no
  error and no write to the state directory.
- **T2b No installation, with setup** (P4). The same machine opens the
  setup screen, with no error and no write until a reviewed command
  runs.
- **T3 Focus and scrolling.** For each pane at a wide and a narrow size:
  - `j`, `k`, `PgDn`, `PgUp`, `g`, `G` and the wheel move what they
    should;
  - a click focuses and selects;
  - `J` and `K` scroll the preview while the table keeps focus;
  - a scroll never passes the last line, and the last line can be
    reached.

  RFC 0073's pin that the list keeps focus on a wide terminal stays true.
- **T4 Report to rows.** Each view's mapping from its typed report is
  tested on report fixtures:
  - unknown health is never drawn as healthy;
  - an empty report is drawn differently from an unreadable one;
  - a redacted field stays redacted.
- **T5 The palette.** Every runnable row's argv is on the allowlist and
  starts with the console's scope. An action that is not allowlisted is
  offered only as "copy the command".
- **T6 Review first.** Run is unreachable until the `--dry-run` review
  has returned. A dry run that fails offers nothing to run. A change in
  installation, release, lock or stop voids the review (RFC 0073 T12–T15
  carried over).
- **T7 Setup builds the CLI's command.** For a table of answers, the
  argv the setup screen builds equals the command line the CLI wizard
  prints for the same `InitOptions`, golden-filed, with a selected
  runtime among them. The argv carries `--root` and the new product,
  never another installation's `--config`. The form contains no secret
  input and no key generation (decision 3).
- **T8 No write path.** RFC 0073's proof that the console writes nothing
  is kept and extended to the setup screen.
- **T9a PTY hand-over** (P3, Docker lane, as today): the hand-over of an
  allowlisted command, such as `backup`, under a pseudo-terminal returns
  to the console.
- **T9b PTY hand-over to setup** (P4, Docker lane): the hand-over to
  `init` and to `installation import`, under `sudo` where decision 12
  puts it, returns to the console on the new installation. Where
  decision 17 has `init` ask the trust question, it is asked there.
- **T10 The port.** P1's gate is today's console, watch and wizard tests
  passing on v2.
- **T11 The look** (P2). Every role that carries text meets 4.5:1 on its
  ground in both variants, and faint carries none (§5.7). Under the ASCII
  theme a rendered screen holds no rune above U+007F, and the header
  reads `morzer` alone. Under `NO_COLOR` it holds no colour sequence, and
  the header reads `▬ ▬ morzer`. With a read that fails, every pane that
  shows data read before it says `as of`.

## 7. Docs

- **`get-started`:** the first command is `morzer`, and on a fresh
  machine it opens setup. The flag form of `init` stays, for scripts.
- **The operating page on the console:** rewritten around views, focus
  and keys, the palette and `:`, the review and hand-over, and mouse
  selection with shift.
- **The reference page for the root command:** bare `morzer` opens the
  console on an interactive terminal and prints help otherwise. Name
  `morzer --help` for help at a terminal.
- **CHANGELOG:** bare `morzer` opens the console, under Changed, with an
  "Operators may notice" line in the release.
- **A VHS recording** for the README, once P3 lands.

## 8. Out of scope

- **Editing configuration or secrets in the console.** `config set` and
  `secret set` take values a person types, and decision 3 keeps secrets
  out. A later RFC may allowlist `config set` for non-secret settings.
- **Bulk or fleet-wide actions.** RFC 0073 decision 18's "no bulk
  operation" stands. Fleet observation stays read-only (RFC 0073
  decision 15).
- **Live progress from a handed-over command inside the console.** The
  command owns the terminal while it runs (RFC 0073 decision 42).
  Capturing it behind a PTY to draw it in a pane would need its own RFC.
- **The Windows console** (RFC 0079). The design assumes a VT terminal,
  as today.
- **Skins and theme configuration.**
- **The brand outside the console.** `morzer version` and the top of
  `--help` may carry the same `▬ ▬ morzer` line. That is a change to the
  CLI's own output, left to its own change.

## 9. Risks

- **`init` may ask where it did not.** Under decision 17's lean, an
  operator who types a full `morzer init` at a terminal without `--yes`
  or `--signing-key` is now asked whether to trust a shipped key, where
  today it is trusted and printed. Scripts pass `--yes` or run without a
  terminal, and are unchanged. The release notes say so.
- **Muscle memory and scripts.** A script that runs `morzer` with no
  arguments at a terminal, through `expect` or `script`, now gets the
  console. This is accepted: help is `morzer --help`, the docs and the
  release notes say so, and every non-interactive path is unchanged and
  tested (T1).
- **Port regressions.** v2 changes key, mouse and colour types across
  every file that imports Charm packages. The port is its own PR with no
  visible change, gated by today's tests.
- **The console and the CLI drift apart.** With the views no longer
  shared, the console may show a field differently from `morzer status`,
  or miss a new one. Both read the same typed report, shared formatting
  lives in `internal/ui`, and T4's fixtures are the reports the CLI's
  golden tests use.
- **Mouse capture annoys people who select text.** Shift-select works in
  most terminals and the help says so. Decision 13 decides the default.
- **Scope.** Four phases of UI work could stall halfway. Each phase
  ships something usable on its own: P1 changes nothing visible, P2 fixes
  the report, P3 adds actions, P4 adds setup.
- **Licences.** Crush is FSL-1.1 and pug is MPL-2.0. Their designs are
  studied and no code is copied. gh-dash and lazygit are MIT, and any
  code taken from them keeps its notice.

## 10. Unresolved questions

None. Decisions 11, 12, 13 and 17 were `OPEN`, each with a lean, and the
author ruled each as leaned on 2026-12-13.

## 11. Decisions

The decision rows are in [decisions.yaml](decisions.yaml).

## 12. Phasing

| Phase | Deliverable | Exit gate |
| --- | --- | --- |
| P1 | The port to v2 (§5.2). No visible change. | T10; `just ci`. |
| P2 | The shell, focus model, native views and the look (§5.3, §5.4, §5.7). Bare `morzer` opens the console, and on a machine with no installation it shows a screen naming `morzer init` until P4 replaces it (§5.1). | T1, T2a, T3, T4, T8, T11; decisions 12 and 13 ruled. |
| P3 | The palette, the `:` bar, the confirm overlay and the strip (§5.5). | T5, T6, T9a. |
| P4 | The setup screen (§5.6), the runtime in the shared renderer, and the allowlist's additions. | T2b, T7, T8, T9b; decisions 11 and 17 ruled. |

Each phase is its own PR, in order. P4 depends on P3 as well as P2: on a
machine that already has an installation, setup is reached through the
palette.
