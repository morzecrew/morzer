# RFC 0073 — An interactive operator console

- **Status:** ✅ Complete — **P2, P3 and P4 shipped 2026-12-04** in #524,
  #525 and #531: P2 still observing only, P3 handing the terminal to an
  existing command for a small allowlist, and P4 showing the fleet's rows on
  request, verifying each one a roster binds a key to. Decisions 32–51
  record what their builds and reviews added, from
  [logs/rfc-0073-console.md](../logs/rfc-0073-console.md), accepted by the
  author 2026-12-04.
  ~~🚧 In progress —~~ **P1 shipped 2026-12-04** in #518, observing
  only, with P0's measurements in its log. Decisions 25–30 record what its
  build added and where it departed, from
  [logs/rfc-0073-console.md](../logs/rfc-0073-console.md), accepted by the
  author 2026-12-04. Decision 12 was ruled by the author 2026-12-04, as
  decision 31: P3 is to be built, handing the terminal to an existing command
  for a small allowlist. ~~P2 to P4 are being built; P2 still observes only.~~
  ~~📝 Draft —~~ Proposed by the author 2026-12-03 and adopted the
  same day: decisions 1–11 and 13–18 as recommended. ~~Decision 12, whether a
  later phase may hand the terminal to a command, stays `OPEN` and is ruled on
  its own, so P1 and P2 observe only.~~ ~~P1 is built first.~~ Decisions 22–24
  were added in review the same day.
- **Scope:** Adds `morzer tui`, an optional, persistent terminal view for
  observing the installations on a machine, built on the terminal stack the
  binary already has. P1 lists the installations and shows the one selected:
  its status, its releases, its backups and its history. P2 adds services and
  logs, `doctor`, configuration and sync, still read-only. P3, which may hand
  the terminal to an existing command, and P4, a verified fleet view, are each
  gated separately. Contract changes: none. No lifecycle capability, network
  service, state schema, journal record, runtime adapter or control plane is
  added; existing commands, plain output, JSON envelopes and exit codes are
  unchanged. Out of scope: any write from the console in P1 and P2, secrets in
  plaintext, a daemon, and a monitoring system.
- **Related:** [`internal/ui/tty/watch.go`](../internal/ui/tty/watch.go)
  (`Watch`, the only alt-screen view, and the "observes and never acts"
  rule); [`internal/ui/tty/run.go`](../internal/ui/tty/run.go) (`Run`, one
  program per operation); [`internal/cli/render.go`](../internal/cli/render.go)
  (`watchStatus`, `statusWatch`, `rich`, `terminalInput`);
  [`internal/cli/root.go`](../internal/cli/root.go) (`wireAt`,
  `rewireForProduct`, `attachBackupEngine`, `machineScope`);
  [`internal/lifecycle/ops/list.go`](../internal/lifecycle/ops/list.go)
  (`ListInstallations`); [`internal/lifecycle/ops/status.go`](../internal/lifecycle/ops/status.go)
  (`Status`, `GetStatus`); [`internal/lifecycle/ops/prune.go`](../internal/lifecycle/ops/prune.go)
  (`InstalledReleases`); [`internal/lifecycle/ops/history.go`](../internal/lifecycle/ops/history.go)
  (`ListHistory`); [`internal/lifecycle/ops/sources.go`](../internal/lifecycle/ops/sources.go)
  (`NewSourceCredentials`, `Hold`); [`internal/ui/view.go`](../internal/ui/view.go) (`Render`,
  the view registry); [`internal/ui/measure.go`](../internal/ui/measure.go)
  (`ScreenFor`); [`internal/ui/mode.go`](../internal/ui/mode.go)
  (`ResolveMode`); [`.golangci.yml`](../.golangci.yml) (the `terminal` and
  `views` depguard rules); [0002](0002-rich-terminal-renderer.md) (the rich
  renderer); [0019](0019-the-command-surface.md) (the command surface and the
  report boundary); [0020](0020-several-installations-on-one-machine.md)
  (several installations); [0026](0026-fleet-as-a-read-model.md) (the fleet
  read model, for P4); [0050](0050-restarting-a-service-and-an-interactive-exec.md)
  (restart, for P3's candidates).
- **Origin:** a draft the author wrote and asked to be adopted and executed,
  2026-12-03. Its design is kept; §3 is rewritten from the checkout, and where
  the draft's account of the code was wrong the text below follows the code
  and §3 says what changed.

---

## 1. Summary

An operator logs into a machine, runs `morzer tui`, and sees what is
installed, what is deployed, what has failed, and the evidence they weigh
before recovering an installation: its last local backup, the releases it
retains and the operations that need a person. The console shows that
evidence and does not judge it: whether a backup restores, or exists off the
host, is not something these reports know. The unit of navigation is an
installation, not a container.
The console presents the reports morzer already produces, drawn by the views
that already draw them; it does not invent a second account of the machine.

P1 is read-only: the installation list, and for the one selected its
overview, releases, backups and history, each refreshed on its own and each
saying when it was last read. P2 adds deeper diagnostic views, still
read-only. P3 is an explicitly gated extension: the operator may select an
action, review its plan where the CLI supports one, and hand the terminal to
the existing morzer command, which keeps its own validation, confirmations,
locks, journaling, cancellation and exit code. P4, also gated, adds verified
fleet observation. A useful P1 ships without any later phase.

The console is part of the existing binary and uses the Bubble Tea, Bubbles
and Lip Gloss already pinned. It lives in `internal/ui/tty`, beside `Watch`,
which already owns the program's only alt-screen view. There is no separate
install, agent, listener, database or configuration file.

```sh
morzer tui
morzer --product example tui   # selects example first; never a write target
```

## 2. Motivation

morzer answers a set of related operator questions through separate commands:
what is installed (`ls`), what is running (`status`), what changed
(`history`), whether the next release is staged (`status`, `release list`),
whether backups exist (`backup list`), and what needs a person (`status`'s
attention list). The reports are already good; finding and correlating them
is the operator's work.

A persistent console reduces that work during an incident and during ordinary
maintenance. It must not turn a release manager into a general-purpose
container dashboard. A container marked running is not evidence that a
release is healthy, that a backup exists off the host, or that a rollback is
safe. Those distinctions are exactly the information morzer owns.

The strongest test of usefulness is an unfamiliar machine with a broken
runtime: the installation list and the recorded evidence must stay available,
and missing evidence must stay visible rather than becoming a green status or
an empty list. `ls` was built for that machine (it reads state files alone,
`list.go:93-101`), and the console inherits it.

## 3. Current state

Verified against `main` at `6e6f8f94`, 2026-12-03.

**The stack.** `go.mod:8-13` pins Bubbles 1.0.0, Bubble Tea 1.3.10, Huh
1.0.0, Lip Gloss `v1.1.1-0.20250404203927-76690c660834` (a pseudo-version
after 1.1.0), `x/ansi` 0.12.0 and Teatest; `go.mod:25` pins Cobra 1.10.2.
Nothing new is needed.

**The one persistent view.** `tty.Watch` (`watch.go:65-95`) runs `status
--watch` and `stats --watch`: alt screen, a timer, a read off the update loop
(`watch.go:161-171`), an in-flight guard claimed in `Init` and on every tick
(`watch.go:149-159`, `:191-199`), and the last good reading kept on screen
over a failed one (`watch.go:201-228`). Its doc comment draws the boundary
this RFC keeps for P1 and P2: "It observes and never acts: no key restarts a
service or clears an intervention" (`watch.go:61-64`).

**Operations own their own program.** `tty.Run` (`run.go:61-78`) lives for
one operation and no longer, and is "why internal/cli does not import Bubble
Tea". The console never nests one inside itself; P3 would hand the terminal
over rather than draw an operation in a pane.

**Where Bubble Tea and Lip Gloss may be imported.** The `terminal` depguard
rule (`.golangci.yml:75-93`) confines Bubble Tea, Bubbles and Lip Gloss to
`internal/ui/**`. The `views` rule (`.golangci.yml:101-113`) then denies Lip
Gloss everywhere in `internal/ui/**` except `internal/ui/theme` and
`internal/ui/tty`. **Correction:** the draft placed the console in a new
`internal/ui/tui` package with its own Lip Gloss layout; that package would
be refused Lip Gloss by the `views` rule. The console therefore lives in
`internal/ui/tty`, the package exempted precisely because it builds Bubble
Tea programs, and no lint rule changes (decision 19).

**The inventory.** `ListInstallations` (`list.go:102`) reads state files
alone unless `--status` is asked for: no Docker call, no lock, no network
(`list.go:93-101`). A row whose state will not load is kept with its
`Problem` (`list.go:48`), and a directory discovery could not open is
kept as `Skipped` and never counted (`list.go:56`, `:131-139`). It needs
`Deps.StateFor` (`list.go:103-110`), which `wireAt` sets
(`root.go:1143`).

**The overview.** `ops.Status` (`status.go:22-97`) carries the product,
installation ID, mode, profile, public and support URLs, current, previous
and staged releases, pending parameters, the channel followed, notify
targets, services, health, last backup, last operation, the operations that
need attention, the lock holder, problems, a stop, and the next command.
`GetStatus` (`status.go:154`) reads the installation, the release pointers,
the candidate, the lock's owner (`status.go:240`), unfinished operations,
the runtime's services and health when a release is current, and the last
backup only when `Deps.Backup` is wired (`status.go:286-287`).
`views.StatusDoc` (`views/status.go:27`) draws it, and `statusWatch`
already redraws it in a live view (`render.go:229-247`).

**Releases, backups and history have reads and views.**
`ops.InstalledReleases` (`prune.go:46`) lists the release store with the
current, previous and staged roles, and `[]ops.ReleaseEntry` has a view
(`views/lists.go:41`); it is `release list`. Local backups are
`Deps.Backup.List` (`commands.go:1063`) after `attachBackupEngine`
(`root.go:1293`), with `[]ports.BackupRef`'s view at `views/lists.go:47`.
`ops.ListHistory` (`history.go:22`) reads the whole journal and keeps the
newest `limit` (`history.go:23-31`), with `ops.History`'s view at
`views/history.go:20`. **Correction:** the draft wondered whether history
reads everything; it does, and P1 keeps that read with a limit rather than
adding pagination (decision 21).

**How a report is drawn, and at what width.** `ui.Render` (`view.go:73`)
dispatches any registered report to its view. A view sizes itself with
`ScreenFor(w)` (`measure.go:57-69`), which finds a width only from `COLUMNS`
or an `*os.File` that is a terminal, and otherwise uses 100 columns
(`mode.go:199`). A pane is neither, so the console needs one small addition:
`ScreenFor` honouring a writer that states its width (decision 20).

**Scope is wired per command, for one product.** `wireAt`
(`root.go:1042`) builds a fresh `*ops.Deps` and assigns it to `a.Deps`
(`root.go:1210`). `rewireForProduct` (`root.go:1678`) does the same for a
product named after the pre-run, because adapters capture their paths at
construction. `wireAt` also replaces the `App`'s `bundleRuntimes`
(`root.go:1076`). It keeps the release source across a rewire, and with it
the HTTPS source's credential lookup, which is built once and reads whichever
`a.Deps` the `App` holds when a fetch asks (`root.go:1104-1110`,
`sources.go:39`). A fetch through one product's captured dependencies could
therefore look up another's credentials. No console read fetches: status,
releases, backups, history and the inventory read state, the release store
and the backups directory, and none calls the release source, a backup
target or the manager feed (decision 24). **Correction:** the draft asked for "a fresh or safely
immutable scoped dependency set" per request. What the code allows is
narrower: wiring is not safe to run concurrently, and a `*ops.Deps` is safe
to read once captured. So the console's read adapter wires each product
serially, once, captures its `*ops.Deps`, and reads through the captured
pointer (decision 5).

**The mode a command runs in.** `ResolveMode` (`mode.go:68-110`) gives
`--json` precedence, then `--plain`, then forces plain for `TERM=dumb` or
empty, `CI` and systemd. `NO_COLOR` does not force plain (`mode.go:81-92`);
it switches colour off and leaves the renderer alone, so the draft's "honour
`NO_COLOR` without treating it as a refusal" is what the code already does.
The function's doc comment still lists `NO_COLOR` among the signals that
force plain (`mode.go:63`); that comment is out of date and is left to its
own fix. `watchStatus` refuses `--json` and anything not rich, with a hint
(`render.go:206-216`), and mutes the plain presenter while the alt screen is
up (`render.go:219-220`). `--product` is a persistent root flag
(`root.go:616`).

**No earlier attempt.** No issue or branch in the repository is about a TUI
or a console (`gh issue list --search 'tui in:title'` and `git ls-remote
--heads` return none).

## 4. Goals / Non-goals

**Goals**

- A useful, keyboard-driven installation list and overview on an ordinary SSH
  terminal.
- The same facts and refusals as the CLI, drawn by the same views; no
  invented health or recoverability logic.
- A visible difference between absent, unknown, stale, failed and present
  evidence.
- Read-only observation that stays useful while another process operates on
  the installation.
- No new dependency, deterministic model tests, and a terminal that is always
  restored.
- If separately ruled, explicit command delegation that keeps every existing
  operational gate.

**Non-goals**

- **A second lifecycle engine.** No state edits, hooks, Docker actions,
  backup algorithms, locking or signature policy inside the UI.
- **A control plane.** No daemon, web server, remote shell orchestration,
  agents, fleet mutation or automatic remediation.
- **A secret browser.** No plaintext secret, credential export, recovery key
  or secret editing in the console.
- **A monitoring system.** No resource history, alert scheduler, metrics
  dashboard or high-frequency polling of remote targets.
- **A CLI replacement.** No change to command names, automation, plain
  output, JSON envelopes or exit codes.
- **A redesign.** No new theme system, no required mouse or Nerd Font, no
  framework upgrade, no second language stack.

## 5. Design

### 5.1 Command surface

A top-level `tui` command, machine-scoped (`machineScope`, `root.go:800`),
since a host may hold several installations. `--product`, `--config` or
`MORZER_PRODUCT` preselect an installation; one that names no installation is
the existing class of error, not a fallback to another. For a custom
configuration scope that cannot be enumerated, the console shows only that
scope; it never widens one silently.

P1 adds no flags. The console needs an interactive terminal: it refuses
`--json`, and refuses whenever the run is not rich, with `watchStatus`'s
wording and exit mapping, before raw mode is entered. `--help` works
anywhere. `NO_COLOR` switches colour off and nothing else, as it does today.
No root requirement is added; a permission error is reported as the read
that met it. The console never elevates.

The console uses the alternate screen because observation has no scrollback
worth keeping, as `Watch` does (`watch.go:52-58`). Operations keep the
normal screen.

### 5.2 Boundaries and dependency direction

```text
                  cmd/morzer
                       |
                 internal/cli
                  /         \
        console reads         command delegation (P3 only)
        (tui.go)                       |
                 |                     v
                 v              existing morzer CLI
          internal/ui/tty       (same executable, argv)
          console model/view           |
                 |                     |
          views + ui.Render            |
                 +---------+-----------+
                           v
                  lifecycle/ops reads
                           |
                 ports / existing adapters
```

The diagram shows calls, not imports. The CLI composes the reads and passes
them into the console as functions, the way `statusWatch` passes `Refresh`
to `Watch`. The console imports `ops` report types, `views` and `ui`, which
`internal/ui/views` already does; it never imports CLI wiring, adapters or
the engine. The lifecycle layer never imports the console. P3's intents, if
ruled, are carried out by a CLI-owned controller, not by view code.

Files:

```text
internal/cli/tui.go            command, refusals, console reads
internal/ui/tty/console.go     program, model, keys, layout
internal/ui/tty/console_test.go
internal/ui/measure.go         ScreenFor honours a sized writer
```

`watch.go` stays as it is. A helper is shared between `Watch` and the
console only when the duplication is real. No screens package, no widget
library.

### 5.3 Read model and scope

The console reads the reports the commands already read, through a small
set of functions the CLI provides:

```go
// internal/ui/tty: what the console needs, and nothing that writes.
type ConsoleReads struct {
    Inventory func(context.Context) ([]ops.InstallationEntry, error)
    Status    func(context.Context, string) (ops.Status, error)
    Releases  func(context.Context, string) ([]ops.ReleaseEntry, error)
    Backups   func(context.Context, string) ([]ports.BackupRef, error)
    History   func(context.Context, string) (ops.History, error)
}
```

The string is a product name taken from the inventory, never typed by the
operator. The CLI implements each with the existing read: `ListInstallations`
without `--status`, `GetStatus`, `InstalledReleases`, `Backup.List` and
`ListHistory` with a limit. The backups read attaches the backup engine
first, every time, as `backup list` does (`commands.go:1059-1063`), and on
its own copy of the product's dependencies, so a read in flight never sees
the engine change under it. An attach error, such as an installation with no
release yet, is the backups panel's error, never the console's (decision
22).

Scope (§3): the CLI wires a product the first time it is read, serially,
under one mutex, captures the resulting `*ops.Deps`, and reads through that
pointer from then on. The machine's own `*ops.Deps`, captured before any
rewiring, serves the inventory. A product is identified by its name and its
installation ID: a status whose installation ID differs from the one last
seen for that name drops every cached report for it and wires it again. No
read selects a different installation after a failure.

Each panel keeps its own observation:

```text
not loaded -> loading -> fresh value
                   |         |
                   v         v
                 error     refreshing (keeps the previous value)
                              |             |
                              v             v
                           fresh       stale + error
```

The time of the last successful read is kept apart from the last attempt,
the request's generation, its scope and its error. A successful empty report
is not an unreadable one. No cross-panel snapshot is claimed: another process
may change the installation between two reads.

### 5.4 Refresh and concurrency

- Inventory: at start, on `r`, and every 10 seconds.
- The selected installation's status: every 2 seconds, `Watch`'s interval,
  one read in flight at a time.
- Releases, backups and history: on first view, on `r`, and every 10 seconds
  while visible. Never every installation's runtime.
- `doctor`, remote checks and logs: P2, and only on request.
- Fleet: P4, on request only.

These are defaults, not settings. Each read gets a bounded context, 10
seconds for the local reads. A timeout is a failed read, not a health
verdict. At most four reads run at once, and a tick that finds its panel's
read in flight is skipped, as `Watch` skips one (`watch.go:191-199`). A read
that ignores cancellation keeps its panel's in-flight mark until it returns,
so a wedged daemon is never asked twice; but ten seconds past its deadline it
gives back its place among the four, so four reads that never return cannot
stop the inventory or another installation from being read. What is left
behind is at most one abandoned read per panel (decision 23).

```text
operator switches A -> B
  the model increments its selection generation
  A's reads are cancelled where possible
  B's read starts if a slot is free
  A's result arrives late -> discarded (generation mismatch)
  B's result arrives      -> accepted if generation and identity match
```

Bubble Tea commands do the reads off the update loop. `Update` alone changes
the model; `View` has no side effects. Quitting cancels reads, stops timers
and restores the terminal.

### 5.5 Information architecture

| Screen | Phase | Source |
| --- | --- | --- |
| Installations | P1 | `ListInstallations` without `--status`; unreadable and skipped rows kept. |
| Overview | P1 | `GetStatus`, drawn by `views.StatusDoc`. |
| Releases | P1 | `InstalledReleases`, drawn by its registered view; nothing about a newer release on a channel unless status reports one. |
| Backups | P1 | `Backup.List`, drawn by its registered view; local backups, and nothing inferred about an off-host copy. |
| History | P1 | `ListHistory` with a limit, drawn by its registered view, with the total. |
| Services and logs | P2 | Existing runtime-neutral reports; no Docker socket. |
| Doctor | P2 | Existing checks and remedies, run only on request. |
| Configuration | P2 | Redacted settings and drift; no plaintext secret. |
| Sync | P2 | Recorded sync state, as `sync status` reports it. |
| Actions | P3 | Allowlisted intents handed to existing commands; absent before P3. |
| Fleet | P4 | RFC 0026's verified read model. |

Every fact shown comes from a field of one of these reports, or is not shown.
A release is never called verified on its version alone, a service healthy
because it runs, or a machine recoverable because a backup completed.
Warnings and interventions stay prominent, and a sandbox or dev mode is
always visible where the report carries it.

### 5.6 Layout

The examples are text mockups of hierarchy, not frames to match.

```text
 morzer / installations                         host-01 | OBSERVE
+-------------------+---------------------------------------------+
| INSTALLATIONS     | example                      NEEDS ATTENTION|
| > example    !    | Overview  Releases  Backups  History        |
|   wiki       ?    |---------------------------------------------|
|   registry        | Current release      2.4.0                  |
|                   | Previous release     2.3.9                  |
|                   | Staged release       2.5.0                  |
|                   | Services             3 running (health ?)   |
|                   | Last backup          2h ago                 |
|                   | Intervention         1 unresolved           |
|                   | Lock                 held by update         |
|                   | Last status read     12:31:08 (stale)       |
+-------------------+---------------------------------------------+
 j/k move | Tab focus | 1-4 panel | r refresh | ? help | q quit
```

On a terminal narrower than 100 columns the console shows one pane at a time
with a back stack. It is useful at 80x24; below 60x16 it shows a message to
resize, keeping the selection. Widths are measured in display cells. Colour,
a spinner or an icon is never the only signal of a state.

History is the newest operations, in the journal's order, with the total
shown when the list is cut. A refresh keeps the selection by record ID, not
by row.

### 5.7 Navigation and input

| Key | Meaning |
| --- | --- |
| Up/Down, j/k | Move in the focused list, or scroll the panel |
| Tab / Shift+Tab | Move focus between the list and the panel |
| Enter | Select an installation |
| Esc | Close help, or go back on a narrow terminal |
| 1–4 | Overview, releases, backups, history |
| r | Refresh what is visible |
| ? | Help for the current screen |
| q | Quit |
| Ctrl+C | Quit |

No key mutates anything in P1 or P2. Mouse support is not a requirement. A
filter (`/`) waits until a machine with enough installations asks for it.

### 5.8 P3 — plan-first command delegation (not part of P1 or P2)

P3 is decision 12, and is ruled on its own, because `watch.go:61-64`
forbids a dashboard to act. The proposed boundary is that the console
expresses an operator's intent and the existing command, in a separate
invocation, exercises the authority. If that boundary is judged
insufficient, the console stays read-only for good, and is still useful.

The candidates are an update to an explicit release, a rollback to an
explicit retained release, a backup, and a restart of an explicitly selected
service. The flags, prompts, dry runs, confirmations and exit behaviour are
each verified before an action is offered, and no preview is shown for a
command that has none. Restore, removal, secret changes, self-update, sync
application and any force or skip-backup override are out.

```text
 [Observe] --select action--> [Intent + exact target]
                                  |
                           supported preview?
                           /              \
                      yes /                \ no
                         v                  v
                  [CLI dry run]       [no preview available]
                         |                  |
                     [review] <-------------+
                         |
              explicit confirmation + fresh identity
                         |
                 [release terminal]
                         |
                [existing morzer command]
                         |
               [exit / cancel / failure]
                         |
          [restore terminal; invalidate and refresh]
```

A plan is neither authorization nor a lock. Between review and execution a
timer, an operator or a desired-state document may change the installation,
so scope, release and lock are checked again just before the hand-over, and
a change voids the review. The command validates on its own anyway. An
operation whose target the CLI cannot name stably is not offered.

The CLI-owned controller builds an allowlisted argv, never a shell string,
runs the running executable by its absolute path, and adds no `--yes`,
`--force` or `--skip-backup`. It shows the command and target without
credentials and never answers a prompt on the child's stdin. Bubble Tea's
`ExecProcess` suspends the console and gives the child the terminal; polling
pauses meanwhile. The child owns cancellation and its exit code, a child's
failure stays a failure in the console, and the console's own exit code is
about its session. If the hand-over cannot be shown safe under a PTY, with
Ctrl+C reaching the right process, P3 is deferred.

### 5.9 P4 — fleet observation (demand-gated)

Reuses RFC 0026's roster, signature verification and read model. An
unsigned, invalidly signed, missing or stale report never becomes a healthy
row, and stale is never shown as offline: the reader sees published
evidence, not live reachability. No publish, signing, target change, SSH or
rollout.

### 5.10 Invariants

| Invariant | Enforcement |
| --- | --- |
| Opening, navigating, refreshing and quitting do not change installation state in P1 or P2. | The console receives read functions only; a test runs every panel against an installation and compares its tree before and after. |
| A view takes no part in an operation. | `internal/ui/tty` gets no engine, adapter or write port; P3's controller lives in the CLI. |
| An action names one installation and a stable target (P3). | Explicit scope and identity checks; argv tests; no bulk actions. |
| Existing gates stay authoritative (P3). | The delegated command runs as typed by an operator would. |
| No plaintext secret or recovery material in the console's state, output or arguments. | Only reports that are already redacted are shown; a seeded-canary test. |
| Terminal text from a report cannot drive the terminal. | Control and escape sequences in report strings are stripped before display. |
| A stale or failed read never shows as success. | Per-panel freshness with its own timestamps. |
| A slow read never blocks navigation or piles up. | Bounded contexts, an in-flight guard per panel, a cap of four that a read gives back ten seconds past its deadline. |
| No console read fetches, or reaches a backup target, the manager feed or a notifier. | The ops-level test hands the reads a release source, a target, a feed and a notifier that fail if called. |
| The terminal is restored on quit, error and signal. | Bubble Tea's teardown, as `Watch` relies on; a PTY test where feasible. |
| Existing CLI output is unchanged. | The existing suites and docs checks. |

## 6. Tests

Model tests inject reports, ticks and errors through the read functions,
with no real sleeps, in the style of `watch_test.go`. Assertions are on what
is shown, not on animation frames.

| ID | Criterion | Phase |
| --- | --- | --- |
| T01 | An empty machine, one installation, several, an unreadable row and a skipped directory are each told apart; none is left out. | P1 |
| T02 | The inventory loads with the runtime down; a failed status read keeps the previous report with its time and a stale mark. | P1 |
| T03 | A late result for A after B is selected never replaces B's; a changed installation ID for a name drops the old reports. | P1 |
| T04 | Ticks and `r` while a read is blocked start no second read; at most four run at once. | P1 |
| T05 | Opening every panel performs no write: the installation's tree is unchanged, and no lock is taken. | P1 |
| T06 | Given the same report, the console shows what the CLI's view shows. | P1 |
| T07 | Focus, panel switching, a kept selection, a narrow terminal, Unicode and ASCII-only themes behave. | P1 |
| T08 | `--json` and a non-rich run are refused before raw mode, with the hint; `--help` works. | P1 |
| T09 | A secret canary never reaches the screen, and escape sequences in report text are stripped. | P1 |
| T10 | A long history stays bounded and shows the total when cut. | P1 |
| T11 | Expensive diagnostics run only on request. | P2 |
| T12 | The action's argv is built from an allowlist: spaces and shell metacharacters in a target pass literally, an unknown action or a mismatched installation identity is refused, and no shell or implicit `--force` is ever involved. | P3 |
| T13 | A review is voided when the observed state changes before the hand-over, and the command itself still refuses an incompatible target, lock or signature. A command with no dry run says so rather than showing a preview. | P3 |
| T14 | Under a PTY the hand-over restores the normal screen, the child's prompts work, Ctrl+C reaches the process that owns it, and a child's failure or cancellation returns to a refreshed console. Losing the terminal and cleaning up the child are tested. | P3 |
| T15 | On a throwaway real deployment, each allowed update, backup, rollback and restart is delegated, and its journal is compared with the same command typed: no operation behaves differently. | P3 |
| T16 | Missing, stale and invalid fleet reports are never shown healthy. | P4 |

`just ci`, the docs checks and the acceptance lane run as for every change.
Linux first; macOS builds and runs, since `internal/ui/tty` has no
platform-specific code. Windows is not claimed.

## 7. Docs

- `pages/docs/reference/commands.md`: the `tui` entry, through the generated
  command index.
- `pages/docs/operating/`: a page on the console, with its keys, terminal and
  privilege requirements, what "stale" means, and that it observes only.
- `CHANGELOG.md`: `### Added`.

## 8. Out of scope

- **Restore and removal flows, secret editing, self-update, custom themes,
  remote operation, rollout management, a monitoring backend, a command
  palette, high-frequency remote refresh, and an operation engine inside the
  console.** Each reopens only on demonstrated operator demand and a design
  of its own.
- **The stale line in `ResolveMode`'s doc comment** (`mode.go:63`). It
  describes `NO_COLOR` as forcing plain, which the code stopped doing; a
  one-line fix of its own.

A read-only console is a complete outcome, not a failed first step toward a
control plane.

## 9. Risks

- **Wiring built for one product per command.** Mitigated by wiring products
  serially and reading through captured pointers (§5.3); P0 measures it.
- **A read with a side effect.** `GetStatus` asks the lock for its owner and
  the runtime for its services, as `status --watch` does every two seconds
  today. P0 checks the installation's tree before and after every read.
- **Polling a struggling daemon.** Only the selected installation's runtime
  is read, one read at a time, and the inventory never touches a runtime.
- **Misleading certainty.** The views and verdicts are the CLI's own; there
  is no composite health score.
- **P3 as a second authority.** Ruled on its own, with a PTY proof, or not
  built.
- **Maintenance.** The panels reuse the registered views, so a report's
  presentation changes in one place.

## 10. Unresolved questions

- **What each read costs, and whether reading writes anything.** Settled by
  P0 before P1 is built, and recorded in the build's log.
- **Decision 12.** Ruled by the author after P1 ships, or never.
  *(2026-12-04: ruled by the author, as decision 31. P3 is to be built.)*
- **Binding the release source's credentials to a product.** Needed only by a
  console read that fetches, and none does (decision 24). A panel that ever
  fetches must first look credentials up in its own installation without
  breaking `init`'s hold (`sources.go:43-51`); how is decided with that
  panel.
  *(2026-12-04: it never arose. No read in P1 (#518), P2 (#524) or P4 (#531)
  fetches through the release source, and P3 (#525) hands the terminal to a
  command in its own invocation, with its own installation's credentials.
  P4's fleet panel reads the selected installation's backup targets, or its
  git `sync.target` in their place, with that installation's stored
  credentials, decision 51.)*

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `ASSUMED` | **Same binary, explicit `tui` command.** No separate distribution and no change to how morzer is invoked. Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 2 | `ASSUMED` | **Reuse the pinned Bubble Tea stack** (`go.mod:8-13`). No unrelated dependency migration. Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 3 | `ASSUMED` | **The installation is the unit of navigation**, as it is morzer's unit of management. Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 4 | `LOCKED` | **P1 and P2 observe only; the console receives no write path.** Keeps `watch.go:61-64`'s boundary. Every later choice, the read functions and the tests that prove no writes, rests on it, so reversing it is P3's ruling, not a change inside P1 or P2. Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 5 | `ASSUMED` | **Typed reports, read through a CLI-owned adapter.** No parsing of human output. Each product is wired once, serially, and read through its captured `*ops.Deps`, since `wireAt` replaces `App` fields and is not safe to run concurrently (§3, §5.3). Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 6 | `ASSUMED` | **The inventory reads state alone; only the selected installation's runtime is polled**, one read at a time. Useful while the runtime is down; no fan-out. Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 7 | `ASSUMED` | **Every panel keeps its freshness, its error and its last success apart.** Unknown is not healthy, and an empty report is not an unreadable one. Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 8 | `ASSUMED` | **The alternate screen for the console only**; operations keep the normal screen and their scrollback. Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 9 | `ASSUMED` | **The existing theme, its ASCII fallback and no new configuration.** Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 10 | `LOCKED` | **No plaintext secret and no trust decision in the console.** It shows only reports that are already redacted, and never calls a reveal or export. A security boundary, not a presentation choice. Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 11 | `ASSUMED` | **An interactive terminal is required**, and `--json` or a run that is not rich is refused before raw mode, as `watchStatus` refuses (`render.go:206-216`). `NO_COLOR` is not a refusal (`mode.go:81-92`). Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 12 | `OPEN` | **P3: may the console hand the terminal to an existing command?** The console would express an intent, and the command, in its own invocation, would keep every gate (§5.8). Lean: rule it separately, after P1 ships and only on a concrete operator need; until then the console observes only, and a console that never acts is a complete outcome. |
| 13 | `ASSUMED` | **A P3 plan review is not authorization; the command revalidates.** Races with unattended operations are expected. Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 14 | `ASSUMED` | **P3 runs an allowlisted argv on a stable target, with no bypass flag.** Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 15 | `ASSUMED` | **Fleet observation is read-only and demand-gated**, inside RFC 0026's authority boundary. Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 16 | `ASSUMED` | **No daemon, schema, persisted cache or scheduler.** A presentation feature. Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 17 | `ASSUMED` | **The tests of §6 gate each phase.** The invariants are proved, not stated. Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 18 | `ASSUMED` | **No automatic mutation, no bulk operation, no command palette.** Was a recommendation; ruled by the author 2026-12-03: adopted as recommended. |
| 19 | `ASSUMED` | **The console lives in `internal/ui/tty`**, beside `Watch`, not in a new `internal/ui/tui`. The `views` depguard rule denies Lip Gloss in every `internal/ui` package but `theme` and `tty` (`.golangci.yml:101-113`), and the console lays out with it; `tty` is exempt because it builds the Bubble Tea programs. No lint rule changes. Added when the draft was adopted, from §3. |
| 20 | `ASSUMED` | **Panels are drawn by the registered views, at the pane's width.** `ScreenFor` (`measure.go:57`) honours a writer that states its width, so `ui.Render` draws a report for a pane as it draws it for a terminal; the overview calls `views.StatusDoc` with a fixed screen, as `statusWatch` does. No view is copied. Added when the draft was adopted, from §3. |
| 21 | `ASSUMED` | **History is `ListHistory` with a limit**, showing the total when cut. It reads the whole journal today (`history.go:23-31`); paging is added only if P0 measures a journal where that read is slow. Added when the draft was adopted, from §3. |
| 22 | `ASSUMED` | **The backups read attaches the backup engine on every read**, as `backup list` does, on a copy of the product's dependencies; an attach error is that panel's error. An engine attached once would keep "no release is installed" after the first release lands. Added in review, 2026-12-03. |
| 23 | `ASSUMED` | **A read gives back its place among the four ten seconds past its deadline**, and keeps its panel's in-flight mark until it returns. Four reads that ignore cancellation cannot stop the console; a panel is still never asked twice. Added in review, 2026-12-03. |
| 24 | `ASSUMED` | **No console read in P1 or P2 fetches** through the release source, or calls a backup target, the manager feed or a notifier. The source's credential lookup follows whichever installation the `App` holds (`root.go:1104-1110`), so a read that fetched could use another installation's credentials; binding it to a product is left to the panel that first needs it (§10). Added in review, 2026-12-03. |
| 25 | `ASSUMED` | **A product the console reads is a named installation.** Its scope is built for a product the inventory listed, so the refusal that asks for `--product` on a machine with several installations does not apply to it; that refusal is for an operator who named none. Added by execution, see logs/rfc-0073-console.md (unlisted, 2026-12-03T19:05:04Z, a rewired scope and `--product`); accepted by the author 2026-12-04. |
| 26 | `ASSUMED` | **The status read keeps §5.4's ten-second bound.** A status's health probes are bounded at 15 seconds together, so the read's bound may cut them short; the status still returns, with health unknown, never healthy, and is not a failed read. Added by execution, see logs/rfc-0073-console.md (unlisted, 2026-12-03T19:05:04Z, the status read's bound and its probes); accepted by the author 2026-12-04. |
| 27 | `ASSUMED` | **A removed installation is reported by the overview and the inventory.** `InstalledReleases` and `ListHistory` do not check that an installation exists, so for one removed under an open console those panels show an empty list until the next inventory read drops its row, at most ten seconds later; the overview says it is missing at its next read. Both reads stay as their commands have them. Added by execution, see logs/rfc-0073-console.md (unlisted, 2026-12-03T19:05:04Z, a removed installation); accepted by the author 2026-12-04. |
| 28 | `ASSUMED` | **A registered view's hints name its command's flags.** Under decision 20 no view is copied, so the history panel keeps its view's "--limit 0 lists them all" when the list is cut, though the console has no `--limit`; the hint is true of `morzer history`. Added by execution, see logs/rfc-0073-console.md (unlisted, 2026-12-03T19:05:04Z, the history view's hint); accepted by the author 2026-12-04. |
| 29 | `ASSUMED` | **The overview is drawn through `ui.Render`, like the other panels.** It reaches the registered `ops.Status` view, and so `views.StatusDoc` on a fixed screen of the pane's width: the same bytes, one drawing path for the four panels, and no import of the views in the console. Supersedes decision 20's overview clause, under which the overview called `views.StatusDoc` itself. Departed from decision 20 in execution, see logs/rfc-0073-console.md (decision 20, 2026-12-03T19:39:21Z); accepted by the author 2026-12-04. |
| 30 | `ASSUMED` | **A product is wired again when its status names another installation or current release.** The status read compares the installation ID and the current release's digest with those the scope was wired from, a state unreadable at wiring counting as empty. A scope wired once, before the first release or while its state would not load, kept the backup engine unattached for good, so the overview said "last backup none" beside a backups panel listing one. Amends decision 5 and §5.3's rewire on a changed installation ID. Departed from decision 5 in execution, see logs/rfc-0073-console.md (decision 5, 2026-12-03T20:33:09Z); accepted by the author 2026-12-04. |
| 31 | `LOCKED` | **Rules decision 12: P3 is to be built, and the console may hand the terminal to an existing command for a small allowlist**, per §5.8 and decisions 13 and 14. Decision 4 still holds P1 and P2 to observing only. P1 shipped against decision 12 as `OPEN`, so that row stays as written. Ruled by the author 2026-12-04. |
| 32 | `ASSUMED` | **The console's doctor runs every check `doctor` runs except those that reach the release source, a backup target, the object store or the manager feed, or write a probe.** Seven checks are left out, and the panel names them and `morzer doctor`, which runs them, so none reads as passed. §5.5 has the panel run existing checks, and decisions 4 and 24 keep P2's reads from writing and off those ports. Added by execution, see logs/rfc-0073-console.md (P2 plan, unlisted, attempt 1, 2026-12-03T22:38:00Z, the doctor's checks); accepted by the author 2026-12-04. |
| 33 | `ASSUMED` | **An on-request panel runs when the operator presses `r` with it shown, and at no other time.** Opening the panel, a tick and a selection never run it, and its result keeps the time it was read, unrefreshed. §5.4 runs doctor and logs only on request without saying what a request is. Added by execution, see logs/rfc-0073-console.md (P2 plan, unlisted, attempt 1, 2026-12-03T22:38:00Z, what a request is); accepted by the author 2026-12-04. |
| 34 | `ASSUMED` | *(Superseded by decision 38.)* **The doctor panel's read is bounded at two minutes.** Doctor's probes are bounded at thirty seconds each, so §5.4's ten seconds would fail it whenever one is slow; the read gives back its place among the four ten seconds after that (decision 23). Added by execution, see logs/rfc-0073-console.md (P2 plan, unlisted, attempt 1, 2026-12-03T22:38:00Z, the doctor read's bound); accepted by the author 2026-12-04. |
| 35 | `ASSUMED` | **The sync panel is drawn by a registered view of `SyncStatusReport`, moved from `sync status`'s printer.** Decision 20 draws panels with the registered views, and that report had none: the command printed it from `internal/cli`, which the console cannot import. The command renders through the view, byte for byte as before. Added by execution, see logs/rfc-0073-console.md (P2 plan, unlisted, attempt 1, 2026-12-03T22:38:00Z, the sync view); accepted by the author 2026-12-04. |
| 36 | `ASSUMED` | **The configuration panel is `config list`, `config settings` and `config diff`, each drawn by its view.** §5.5's "redacted settings and drift" names no reports. Settings name secrets and never hold them, the diff withholds its lines when the secret values cannot be loaded to scrub them, and a read that fails fails the panel. Added by execution, see logs/rfc-0073-console.md (P2 plan, unlisted, attempt 1, 2026-12-03T22:38:00Z, the configuration panel); accepted by the author 2026-12-04. |
| 37 | `ASSUMED` | **The logs panel is the last 100 lines of each service, scrubbed and not followed, and nothing when they cannot be scrubbed.** That is `logs`' default. A stream whose scrubber could not be armed is refused rather than shown, since the console shows only redacted reports (decision 10); `morzer logs` shows it with its warning. Added by execution, see logs/rfc-0073-console.md (P2 plan, unlisted, attempt 1, 2026-12-03T22:38:00Z, the logs panel); accepted by the author 2026-12-04. |
| 38 | `ASSUMED` | **The doctor panel's read is bounded at seven minutes**: the five a release's own preflight checks may take together, and two more for doctor's probes (the registry 30 s, images 60 s, health 30 s). It gives back its place ten seconds after that (decision 23). Two minutes failed a doctor the release is allowed. Supersedes decision 34. Added by execution, see logs/rfc-0073-console.md (Review of #524, unlisted, attempt 1, 2026-12-04T00:11:03Z, the doctor read's bound); accepted by the author 2026-12-04. |
| 39 | `ASSUMED` | **The configuration panel's drift is `config diff`'s view and the summary the command prints beneath it**: whether anything drifted, that a diff's lines were withheld, and that the services were not compared. Without it, a clean comparison and a withheld one both drew as an empty section. Amends decision 36. Added by execution, see logs/rfc-0073-console.md (Review of #524, unlisted, attempt 1, 2026-12-04T00:12:20Z, the drift's summary); accepted by the author 2026-12-04. |
| 40 | `ASSUMED` | **The console runs on a context cut from the root's cancellation**, and Bubble Tea's own signal handling ends it on SIGINT and SIGTERM outside a hand-over, as the root context did. §5.8 has the command own cancellation, and a SIGINT to the process group, which a terminal sends while the command has not taken raw mode, would otherwise end the console under its command. A command drawing in raw mode gets Ctrl+C as a key, and the console never sees it. Added by execution, see logs/rfc-0073-console.md (P3 plan, unlisted, attempt 1, 2026-12-03T23:28:30Z, the console's context, corrected in part by the P3 sabotage sweep); accepted by the author 2026-12-04. |
| 41 | `ASSUMED` | **The review is the command's own `--dry-run`**, run with nothing on its standard input, its output captured up to 64 KiB and shown in the console. A dry run that exits non-zero offers nothing to run: its refusal is the command's gate, shown as the command printed it. §5.8 has a dry run as the review without saying how it is shown. Added by execution, see logs/rfc-0073-console.md (P3 plan, unlisted, attempt 1, 2026-12-03T23:28:30Z, the review); accepted by the author 2026-12-04. |
| 42 | `ASSUMED` | **A delegated command's output and outcome stay on the normal screen until the operator presses Enter.** The outcome is printed beneath the command's output, so the console's return to the alternate screen does not cover what the command printed (decision 8). Added by execution, see logs/rfc-0073-console.md (P3 plan, unlisted, attempt 1, 2026-12-03T23:28:30Z, the screen after a command); accepted by the author 2026-12-04. |
| 43 | `ASSUMED` | **The allowlist is `backup`, `restart` of a service the services read lists, `update --to` a newer retained release and `rollback --to` an older one.** Every argv starts with the console's own scope (`--root`, then `--config` or `--product`) and carries no `--yes`, `--force`, `--skip-backup` or `--wait`; a target is after `--` or in `--flag=value`, so one starting with a dash stays a value. An action is reviewed and run only while the allowlist, read again, still names it. §5.8 names the candidates, not their argv. Added by execution, see logs/rfc-0073-console.md (P3 plan, unlisted, attempt 1, 2026-12-03T23:28:30Z, the allowlist); accepted by the author 2026-12-04. |
| 44 | `ASSUMED` | **A review is voided when the installation ID, the current or staged release, the lock holder or the stop differs at the hand-over.** That is §5.8's "scope, release and lock", read from `status` for the review and again before the hand-over; the void names what changed. Added by execution, see logs/rfc-0073-console.md (P3 plan, unlisted, attempt 1, 2026-12-03T23:28:30Z, what is checked again); accepted by the author 2026-12-04. |
| 45 | `ASSUMED` | **No allowlisted command lacks a dry run, so the no-preview path is left until one does.** T13's clause that a command with no dry run says so has nothing to test until such a command is added. Added by execution, see logs/rfc-0073-console.md (P3 plan, unlisted, attempt 1, 2026-12-03T23:28:30Z, a command with no dry run); accepted by the author 2026-12-04. |
| 46 | `ASSUMED` | **The fleet panel's roster is `tui --expect <file>`**, read once before the screen is taken, as `fleet ls --expect` reads it, and refused there with the same error when it will not read. Without one, the panel says no row can be authenticated, and no row is verified. §5.9 reuses RFC 0026's roster without saying where the console gets one. Added by execution, see logs/rfc-0073-console.md (P4 plan, unlisted, attempt 1, 2026-12-03T23:54:25Z, the roster); accepted by the author 2026-12-04. |
| 47 | `ASSUMED` | *(Superseded by decision 51.)* **The fleet panel reads the selected installation's targets with that installation's stored credentials, through its captured scope**: its configured targets and its sync repository, as `fleet ls` with no target reads them. It never reaches the release source, whose credential lookup follows the `App` (§10). Added by execution, see logs/rfc-0073-console.md (P4 plan, unlisted, attempt 1, 2026-12-03T23:54:25Z, the targets it reads); accepted by the author 2026-12-04. |
| 48 | `ASSUMED` | **The fleet panel is read only on `r`, bounded at two minutes**, since it reads every row on every target. Opening it reads nothing, as on the logs and doctor panels (decision 33). Decision 15 makes fleet observation demand-gated without naming the demand. Added by execution, see logs/rfc-0073-console.md (P4 plan, unlisted, attempt 1, 2026-12-03T23:54:25Z, the demand); accepted by the author 2026-12-04. |
| 49 | `ASSUMED` | **Verified is RFC 0026's verdict, unchanged, and the panel is `fleet ls`'s own view.** A row is verified only against the key the roster binds to its installation. Every other row is drawn as `fleet ls` draws it, and an expected installation with no row is a row saying it is absent. §12 says verified without defining it. Added by execution, see logs/rfc-0073-console.md (P4 plan, unlisted, attempt 1, 2026-12-03T23:54:25Z, what verified means); accepted by the author 2026-12-04. |
| 50 | `ASSUMED` | **The fleet panel is on `0`**, after panels 1 to 9. Added by execution, see logs/rfc-0073-console.md (P4 plan, unlisted, attempt 1, 2026-12-03T23:54:25Z, its key); accepted by the author 2026-12-04. |
| 51 | `ASSUMED` | **The fleet panel reads the selected installation's backup targets, or its git `sync.target` in their place, with that installation's stored credentials, through its captured scope.** With a git `sync.target`, `fleet ls` with no target reads that repository instead of the backup targets, since the rows go there (RFC 0069 decision 8), so the panel reads one or the other, never both. Supersedes decision 47. Added by execution, see logs/rfc-0073-console.md (Review of #526, unlisted, attempt 2, 2026-12-04T04:29:03Z, one or the other); accepted by the author 2026-12-04. |

## 12. Phasing

| Phase | Deliverable | Exit gate |
| --- | --- | --- |
| P0 | Measure each read's cost; check the installation's tree before and after every read; wire several products serially and read them. | Recorded in the build's log. If wiring cannot be made safe, decision 5 is revisited before P1. |
| P1 | `tui`, the installation list, overview, releases, backups, history, refresh, help, docs. | T01–T10; `just ci`; the acceptance lane. No write path. |
| P2 | Services and logs, `doctor` on request, configuration, sync. | T05, T06, T09–T11; no write path. |
| P3 | Delegation for a small allowlist. | Decision 12 ruled; T12–T15 and a PTY proof. Otherwise the console stays read-only. |
| P4 | Verified fleet observation, on demand. | T16; no remote control. Independent of P3. |

P0 and P1 are one PR. Each later phase is its own.
