# rfc-0073-console · RFC 0073, an interactive operator console

On branch `rfc-0073-build` from `rfc-0073-console` at `d90f8933` (#516, the
RFC as adopted), executing
[RFC 0073](../design.md) P0 and P1, as its
§12 phases them: one PR. Decisions 1–11 and 13–18 were ruled by the author
2026-12-03 as recommended; 19–21 were added from §3 when the draft was
adopted. Decision 12, P3's delegation, is `OPEN` and is not built: no key
mutates anything.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text. The
rows proposed below are put forward for the author to accept or refuse;
execution does not write them into a decision table itself.

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-12-03

| File | Change | Rows |
|---|---|---|
| `internal/ui/measure.go` | `ScreenFor` honours a writer that states its width, ahead of `COLUMNS` and the terminal. | 20 |
| `internal/ui/tty/console.go` | `ConsoleReads`, `ConsoleOptions`, `Console`: the model, keys, layout, per-panel freshness, an in-flight guard per panel, a cap of four reads, 2 s and 10 s refresh, a 10 s bound per read, and a filter that keeps only text and colour from a report. Panels are drawn by `ui.Render` into a pane-sized buffer. | 3, 4, 6–10, 17, 19–21 |
| `internal/cli/tui.go` | `tui` (machine scope); refusals for `--json` and a run that is not rich, before the screen is taken; a named installation that is not there refused with `status`'s error; the read adapter: each product wired once under a mutex through `rewireForProduct`, its `*ops.Deps` captured and `a.Deps` put back, the backup engine attached once, a rebuild when a status names a different installation ID; `--config` shows that installation alone. | 1, 5, 6, 11, 16 |
| `internal/cli/root.go` | Registers `tui` in the operate group, after `history`. | 1 |
| `internal/ui/tty/watch.go`, `pages/docs/reference/commands.md` | The "only alt-screen view" sentences, now false. | §3 |
| Tests | `internal/ui/tty/console_internal_test.go` (T01–T04, T06, T07, T09, T10, and the model under Bubble Tea); `test/suite/console_reads_test.go` (T05: the reads against ports whose writes are refused and recorded; several installations read at once); `test/clitest/tui_test.go` (T08); `test/clitest/tui_pty_linux_test.go` (T05 and T09 through a pseudo-terminal and the real wiring: every panel, two installations, the tree byte for byte unchanged, a secret canary absent, the alternate screen left; a missing installation refused before the screen is taken; `--config` not widened); `internal/cli/tui_internal_test.go`. | §6 |
| Docs | `pages/docs/operating/the-console.md`, a `tui` section and row in `commands.md`, the regenerated reference index, the nav. | §7 |
| `CHANGELOG.md` | `### Added`, under Unreleased. | §7 |

The plan put `tui` in the "Getting started" group beside `status`.
`TestTheFirstSectionIsInTheOrderYouWouldRunIt` pins that group to `init`,
`apply`, `status` (`internal/cli/groups_internal_test.go:83`), and a console is
not a first step, so it sits after `history`. The RFC names no group.

### Unsettled, with leans

None load-bearing. The history limit is `history`'s own (20,
`internal/cli/history.go:12`); a named installation that is not there gets the
error `status` gives; the escape filter keeps SGR and drops every other
sequence and control character. Readiness gate: clear.

## P0, 2026-12-03

Run before any console code, against the reads the RFC names.

**No read writes.** At the ops layer, `ListInstallations`, `GetStatus`,
`InstalledReleases`, `Backup.List` and `ListHistory` ran for three
installations against a state store, locker, runtime and backup engine whose
every write method is refused and recorded: no write was attempted
(`test/suite/console_reads_test.go`). Through the CLI's own wiring — the
pre-run of a real command, then `rewireForProduct` and `attachBackupEngine` per
product — about a hundred reads of two real installations, forty of them at
once, left all 90 files and directories under the root identical in mode, size,
time and content (sha256 of the walk `39fca80f…` before and after).

**Cost of each read**, median of ten, two installations made by `init` with
the real binary, no race detector, Docker 29 on this host:

| Read | Median |
|---|---|
| Wiring one product (`wireAt` + `attachBackupEngine`) | 1.6 ms, once |
| Inventory (`ListInstallations`, state files only) | 0.5 ms |
| Status, never applied (no runtime query) | 1.6 ms |
| Status, applied (one `docker compose ps`) | 35 ms |
| Releases (`InstalledReleases`) | 1.0 ms |
| Backups (`Backup.List`) | 0.03 ms |
| History (`ListHistory`, a short journal) | 0.12 ms |

Nothing was running, so no health probe ran; a status with running
services adds its probes, bounded at 15 s together
(`internal/lifecycle/ops/status.go:364`). Wiring executed no subprocess (an
`execve` trace of `status` shows the binary alone).

**Several installations.** Wiring is serial; reading through the captured
pointers is not. Forty concurrent status and history reads of two products
took 13 ms, returned no error, never answered for the wrong product, and are
clean under the race detector. Decision 5 holds as written.

```divergence
decision: UNLISTED
grade: UNLISTED
class: discovery
at: 2026-12-03T19:05:04Z
attempt: 1
claim: On a machine with two installations and no --product, a scope rewired by rewireForProduct carries ProductNamed=false (internal/cli/root.go:1187), so GetStatus refuses with "this machine has 2 installations, so --product is required" before reading anything. The console names each product from the inventory, so its scopes set ProductNamed after wiring; the refusal is about an operator who named none.
evidence: internal/lifecycle/ops/ops.go:1006-1020
action: decided
proposal: UNLISTED — a scope the console builds for a product the inventory listed is a named installation, so the several-installations refusal does not apply to it
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-03T19:05:04Z
attempt: 1
claim: §5.4 bounds every local read at 10 s, and a status read's health probes are bounded at 15 s together. A status whose probes outlast the read's bound still returns: the probe error is not an error of GetStatus, so the panel shows the services with health unknown rather than a failed read. Built with the 10 s bound as written.
evidence: internal/lifecycle/ops/status.go:364-374
action: decided
proposal: UNLISTED — the status read keeps §5.4's 10-second bound; probes it cuts short leave health unknown, never healthy
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: discovery
at: 2026-12-03T19:05:04Z
attempt: 1
claim: InstalledReleases (internal/lifecycle/ops/prune.go:46-56) and ListHistory do not check that an installation exists: for a product removed while the console is open they return an empty list, not an error, until the next inventory read drops the row (at most 10 s). GetStatus does check, so the overview says the installation is missing at the next tick (2 s). Not changed: both reads are the commands' own, and an empty list for a removed installation is what `history` itself prints.
evidence: internal/lifecycle/ops/history.go:22-31
action: decided
proposal: UNLISTED — the console reports a removed installation through the overview and the inventory, and keeps the releases and history reads as the commands have them
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: discovery
at: 2026-12-03T19:05:04Z
attempt: 1
claim: Drawing the history panel with the registered view keeps its title, which says "--limit 0 lists them all" when the list is cut; the console has no --limit, so the hint names the command's flag. Kept: decision 20 is that no view is copied, and the hint is true of `morzer history`.
evidence: internal/ui/views/history.go:43-46
action: decided
proposal: UNLISTED — a registered view's hints about its command's flags are shown in the console as the command shows them, under decision 20
```

## Review of #516, 2026-12-03

The RFC's first review added decisions 22 to 24 (`b7eea184`), merged into
this branch at `096ed077`. The build follows each, so none is a departure:

- **22.** The backups read attaches the backup engine on every read, on a
  copy of the product's dependencies, as `backup list` does. The first build
  attached it once at wiring, so an installation first read before its first
  release kept saying "no release is installed" after one landed; the PTY test
  now installs a release under an open console and sees the panel list.
  Status keeps the engine attached at wiring, as `status --watch` does.
- **23.** A read gives back its place among the four ten seconds past its
  deadline and keeps its panel's in-flight mark until it returns. The model
  test expires a stuck status read, sees the freed place serve the panel on
  screen, and sees the status not asked again.
- **24.** No console read fetches. The ops-level test now hands the reads a
  release source, a backup target, a manager feed and a notifier that panic if
  called, and they are not called.

The same pass made `View` change nothing: it read panels through a helper
that stored an empty observation, and clamped the scroll offset while
drawing. Both now happen in `Update`.

## Sabotage sweep, 2026-12-03

Thirty-one mutants at `24bf08df`, each built before it was tested; three
that did not apply or compile were rewritten and run again at `39240421`.
Twenty-nine are killed. Three survived the first pass and now have tests:
a panel drawn at a default width instead of the pane's (a narrow terminal
now lays a long problem out for the pane), the timer that gives a stuck
read's place back (the model now waits for the expiry itself), and `View`
storing an observation (a re-created installation's dropped panel stays
dropped after drawing).

Two survive, and why:

- **Putting `a.Deps` back after wiring a product.** After the console only
  `closeSources` reads it (`internal/cli/root.go:438-453`), the release
  source is the same object across a rewire, and no console read opens a
  backup target, so nothing a test can observe changes. Kept: it is what
  keeps every later reader of the App on the installation the command
  resolved.
- **Wiring a product again when its installation ID changes.** The state is
  read afresh through the old scope, so the new installation's status shows
  either way. What the rewire changes is the runtime and the notifiers chosen
  from the installation at wiring, which only a re-created installation on
  another runtime would show; no fixture here varies the runtime cheaply.
  Kept, as §5.3 asks.

## Self-audit, 2026-12-03

```divergence
decision: 20
grade: ASSUMED
class: spec-gap
at: 2026-12-03T19:39:21Z
attempt: 1
claim: Decision 20 has the overview call views.StatusDoc with a fixed screen, as statusWatch does. The overview is drawn like every other panel, through ui.Render into the pane-sized writer, which reaches the registered ops.Status view and so StatusDoc on a fixed screen of the pane's width. The bytes are the same; the console package needs no import of the views, and the four panels have one drawing path.
evidence: internal/ui/views/status.go:15-18
action: departed
proposal: ASSUMED — supersedes the overview clause of decision 20: the overview is drawn through ui.Render like the other panels, reaching views.StatusDoc on the pane's fixed screen
```

Read against the RFC once more: the docs say what the build does (refresh
intervals, the 60 by 16 floor, the refusals and their exit code, `NO_COLOR`);
the RFC's file list names `console_test.go` where the tests are in
`console_internal_test.go`, since they drive the model's fields. No other
difference.

## Review of #518, 2026-12-03

```divergence
decision: 5
grade: ASSUMED
class: discovery
at: 2026-12-03T20:33:09Z
attempt: 1
claim: Decision 5 wires each product once and §5.3 wires it again only when a status names another installation ID. A scope wired before the installation's first release, or while its state would not load, kept the backup engine status's last backup comes from unattached for good, so the overview said "last backup none" beside a backups panel listing one; and a scope wired with no ID never compared one. The status read now wires the product again whenever the installation ID or the current release's digest differs from what the scope was wired from, a state unreadable then counting as "".
evidence: internal/cli/tui.go:133
action: departed
proposal: ASSUMED — amends decision 5: a product is wired again when a status names an installation or a current release other than the one it was wired from
```

The two PTY tests that show it, a release landing under an open console and
a state that would not load at first, also reach the rewire the sweep's
survivor note above could not: a change of installation ID, from none.

The other fixes from the review follow the RFC, so none is a departure:

- **§5.6.** On a wide terminal Tab moved j and k with nothing on screen
  changing. The focused pane's heading carries the active marker, so focus is
  shown by a symbol and not by colour alone.
- **T03.** A read out when another installation appeared under the selected
  name landed in the new one's panel, because only a selection moved the
  generation. A replaced installation now moves it too, a read still out keeps
  its in-flight mark (decision 23's "not asked twice"), and the scroll resets.
- **T09.** A colour sequence could carry a carriage return, and a private
  sequence ending in `m` passed as colour. Colour is digits, `;` and `:`; a
  control inside a sequence ends it.

Left as it is: the low-contrast reading of `Dim` is the theme's light-palette
grey (`theme.go:97`), shared by every view; the console uses it as they do.

## P2 plan, 2026-12-04

On branch `rfc-0073-p2` from `main` at `f2cbb6fe` (#518, P1), executing §12's
P2: services and logs, `doctor` on request, configuration and sync, still with
no write path (decision 4). Exit: T05, T06, T09–T11.

| File | Change | Rows |
|---|---|---|
| `internal/lifecycle/ops/doctor.go` | `LocalDoctor`: `doctor` without the checks that reach the release source, a backup target, the object store or the manager feed, or write a probe; `DoctorReport.NotRun` names them, and the CLI never sets it. | 4, 24, §5.5 |
| `internal/lifecycle/ops/inspect.go` | `LogTail`: the last lines of each service, scrubbed and not followed; refused when the scrubber is not armed. | 10, §5.4 |
| `internal/ui/views/doctor.go` | One line naming what was not run, and `morzer doctor`, only when set. | 20 |
| `internal/ui/views/sync.go`, `internal/cli/sync.go` | `sync status`'s printer becomes the registered view of its report; the command renders through it, byte for byte as before. | 20 |
| `internal/ui/tty/console.go` | Panels 5–9: services, logs, doctor, configuration, sync. Logs and doctor run only on `r` with the panel shown; doctor's read is bounded at two minutes; a panel may stack several reports; the tabs wrap. | 4, 7, 20, 23 |
| `internal/cli/tui.go` | The five reads, through each product's captured scope. | 5, 24 |
| Tests | Model tests for T06 on each new panel, T11 and the layout; the ops-level T05 with every P2 read against ports that refuse writes, and a release source, target, object store, feed and notifier that panic if called; the scrubbed log tail and its refusal (T09); the PTY test opens all nine panels, runs doctor and the logs, and compares the tree (T05, T09). | 17, §6 |
| Docs | `the-console.md`, the `tui` entry, the changelog. | §7 |

What the questions asked before building found:

- **`doctor` reaches four of decision 24's ports**: the release source
  (`release.update-available`, through `CheckForUpdate`), the manager feed
  (`manager.version`), backup targets (`backup.target-reachable`,
  `backup.target-freshness`) and the object store
  (`backup.attestations-pushed`, `network.sync_repository`). It calls no
  notifier: only the scheduled run sends the outbox and notifies.
  `runtime.file-sharing`, on a Mac, writes and removes a file in the data
  directory through a container.
- **The sync panel reaches none.** `SyncStatus` reads the installation and
  nothing else (`internal/lifecycle/ops/sync.go:944-959`).
- **On request** means the operator pressed `r` with that panel shown.

### Unsettled, decided

One is load-bearing, the first. Readiness gate: clear.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T22:38:00Z
attempt: 1
claim: §5.5 has the doctor panel run "existing checks", and decision 24 has no P2 read reach the release source, a backup target, the manager feed or a notifier. Seven of doctor's checks reach one of those ports, or the object store backup targets and the sync target are read through, or write a probe (decision 4). The console's doctor runs every other check, the registry probe and the vendor's checks included, and names the seven it left out with `morzer doctor`, so none reads as passed.
evidence: internal/lifecycle/ops/doctor.go:317-336
action: decided
proposal: ASSUMED — the console's doctor is every check `doctor` runs except those that reach the release source, a backup target, the object store or the manager feed, or write a probe; the panel names them and the command that runs them
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T22:38:00Z
attempt: 1
claim: §5.4 runs doctor and logs "only on request" and does not say what a request is. It is `r` with the panel shown. Opening the panel, a tick and a selection never run it, and its result keeps the time it was read, unrefreshed.
evidence: .telltale/specs/0073-an-interactive-operator-console/design.md:367
action: decided
proposal: ASSUMED — an on-request panel runs when the operator presses r with it shown, and at no other time
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T22:38:00Z
attempt: 1
claim: §5.4 bounds "the local reads" at ten seconds. Doctor's probes are bounded at thirty seconds each, so ten would fail it whenever one is slow. Its read is bounded at two minutes, and gives back its place among the four ten seconds after that (decision 23).
evidence: internal/lifecycle/ops/doctor.go:1533
action: decided
proposal: ASSUMED — the doctor panel's read is bounded at two minutes
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T22:38:00Z
attempt: 1
claim: Decision 20 draws panels with the registered views, and `sync status`'s report has none: the command prints it from internal/cli, which the console cannot import. The printer moves into the views as that report's view, unchanged, and the command renders through it.
evidence: `git grep -n 'printSyncStatus(app' f2cbb6fe -- internal/cli/sync.go` — f2cbb6fe:internal/cli/sync.go:107: printSyncStatus(app.Stream.Out, report)
action: decided
proposal: ASSUMED — the sync panel is drawn by a registered view of SyncStatusReport, moved from the command's printer
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T22:38:00Z
attempt: 1
claim: §5.5's configuration row says "redacted settings and drift" without naming reports. The panel stacks `config list`, `config settings` and `config diff`, each by its view: settings name secrets and never hold them, and the diff withholds its lines when the secret values cannot be loaded to scrub them. A read that fails fails the panel.
evidence: internal/lifecycle/ops/config_diff.go:57
action: decided
proposal: ASSUMED — the configuration panel is config list, config settings and config diff, each drawn by its view
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T22:38:00Z
attempt: 1
claim: §5.5 does not say how much of a log the panel shows. It shows `logs`' default, the last 100 lines of each service, not followed and scrubbed. A stream whose scrubber could not be armed is refused rather than shown, since the console shows only redacted reports (decision 10, LOCKED); `morzer logs` shows it with its warning.
evidence: internal/lifecycle/ops/inspect.go:104-108
action: decided
proposal: ASSUMED — the logs panel is the last 100 lines of each service, scrubbed, and nothing when they cannot be
```

## P2 sabotage sweep, 2026-12-04

44 mutants over the P2 code, run as a bash script against the committed
branch, each built before it was believed: 41 killed, 3 survived. The first
pass ran 43: 34 killed, 7 survived and 2 did not compile, which were rewritten
to compile and run again. Four of the seven survivors asked for tests, added
after it and folded into the feature commit, which was not pushed:

- **Doctor's bound held by the clock.** A doctor read's context deadline, the
  expiry that gives back its place, and the "no answer in" text each fell back
  to the ten-second bound unnoticed: the model test checked only the field.
  A test in a bubble now reads the deadline and waits for the expiry.
- **The drift.** It was drawn below the settings, off a forty-row screen, so a
  configuration panel without it passed. The drift is now first, being the
  finding, the pseudo-terminal is 120 rows, and the test waits for the diff,
  the parameters and the settings.
- **The sync view.** A rich half that drew nothing passed, because the
  comparison with the view's own output compared nothing with nothing. The
  comparison now refuses an empty rendering, and the sync panel is checked for
  a line as `sync status` prints it. The pseudo-terminal test waits for the
  interval, which an empty report does not print.

Three survive, and why:

- **`runtime.file-sharing` left in.** The check exists only where the runtime
  probes file sharing and the engine's user is known
  (`internal/lifecycle/ops/doctor.go:261`): a Mac. Nothing on Linux builds it,
  so no Linux test can see it run.
- **The services read returning nothing.** The hermetic fixture runs no
  container, and an empty service list draws as nothing running, which is what
  the read gives there. The ops-level test calls `ListServices` through the
  ports that refuse writes, and the dispatch to the read is killed.
- **The logs read without its bound.** The adapter passes `logs`' own default,
  `defaultLogTail` (`internal/cli/inspect.go:39`), and the fixture has no log
  to tell 100 lines from all of them. `LogTail` passing the bound to the
  runtime is killed at the ops level.

## Review of #524, 2026-12-04

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-04T00:11:03Z
attempt: 1
claim: The P2 plan bounded doctor's read at two minutes because its probes are bounded at thirty seconds each, but a release's own preflight checks run one after another and may take five minutes together, so the bound failed a doctor the release is allowed. The read is bounded at those five minutes and two more for doctor's own probes (the registry 30 s, images 60 s, health 30 s), seven in all, and gives back its place ten seconds after that (decision 23).
evidence: internal/domain/manifest.go:1243-1251
action: decided
proposal: ASSUMED — the doctor panel's read is bounded at the five minutes a release's checks may take together and two minutes more for doctor's own probes
```

**Drift count: 0.**

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-04T00:12:20Z
attempt: 1
claim: The P2 plan drew the configuration panel's drift by `config diff`'s view alone, but the command says on stderr, beneath that view, whether anything drifted, that a diff's lines were withheld because the secret values could not be loaded, and that the services were not compared; without it a clean comparison and a withheld one both drew as an empty section. The panel shows that summary beneath the diffs, as a terminal shows both.
evidence: internal/cli/config.go:65-69
action: decided
proposal: ASSUMED — the configuration panel's drift is `config diff`'s view and the summary the command prints beneath it
```

**Drift count: 0.**

The sweep's first survivor, `runtime.file-sharing` left in, is killed now.
The ops-level test's runtime probes file sharing, refusing and recording the
write, and the engine's user is set as on a Mac, so doctor builds the check on
Linux. With the check put back into the console's doctor, the test fails on
the probe's write.

## P3 plan, 2026-12-04

On branch `rfc-0073-p3` from `rfc-0073-p2` at `2624228a` (#524, P2), executing
§12's P3: delegation for a small allowlist. Decision 12, ruled by the author
2026-12-04, is recorded as decision 31 (`LOCKED`): P3 is to be built, the
console handing the terminal to an existing command per §5.8 and decisions 13
and 14. Exit: T12–T15 and a PTY proof.

| File | Change | Rows |
|---|---|---|
| `internal/ui/tty/console_act.go` | `ConsoleAct`: three functions the CLI supplies (offer, review, hand over). The action menu on `a`, the review, the confirmation, the hand-over through `tea.Exec`, and every panel read again after it. No engine, adapter or write port. | 13, 14, 31, §5.10 |
| `internal/ui/tty/console.go` | The program and its reads run on a context cut from the root's cancellation; the footer, header and help. | 31, 8 |
| `internal/cli/tui_act.go` | The controller: the allowlist, the argv, the captured dry run, the identity read again before the hand-over, and the command run by the executable's own path. | 13, 14, 31 |
| `internal/cli/tui.go` | Passes the controller to the console. | 31 |
| Tests | T12 on the argv and the allowlist; model tests for the menu, the review, a voided review and the hand-back; in-process PTY tests for the whole flow, a lock taken after the review, and one the command itself refuses (T13); a console in a session of its own, whose controlling terminal is the PTY, for Ctrl+C and a lost terminal (T14); the acceptance run delegates each action and compares the journal with the same command typed (T15). | §6 |
| Docs | `the-console.md`, the `tui` entry, the changelog. | §7 |

What the questions asked before building found:

- **A dry run takes no lock and journals nothing**
  (`internal/lifecycle/ops/ops.go:807-809`,
  `internal/lifecycle/engine/engine.go:126-130`), so a review never waits on a
  running operation and writes nothing. A lock held when the review was made is
  refused only by the real run.
- **All four candidates have a dry run, and none prompts.** No member of the
  allowlist lacks a preview.
- **`update --to` installs a release already in the store** and fetches
  nothing. The command is its own invocation with `--product`, so its
  credentials are its own installation's; §10's binding question does not
  arise in P3.
- **Ctrl+C reaches the console and the command alike.** Bubble Tea's exec runs
  the command in the console's process group. With the program tied to the
  root context, which `main` cancels on SIGINT, a Ctrl+C meant for the command
  killed the console under it ("program was killed: context canceled", in a
  spike under a PTY). Cut from that cancellation, the command took the signal
  and exited 130, and the console came back and showed it. Closing the terminal
  mid-hand-over left no process behind.

### Unsettled, decided

Two are load-bearing, the first and the second. Readiness gate: clear.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T23:28:30Z
attempt: 1
claim: §5.8 has the command own cancellation, and the root context is cancelled by the SIGINT an operator's Ctrl+C sends to the console's whole process group, the command's process included. A console tied to that context ends under its own command. The console's program and reads run on a context cut from the root's cancellation; Bubble Tea ignores signals while the command has the terminal, and outside a hand-over ends the program on SIGINT and SIGTERM itself, as the root context did.
evidence: cmd/morzer/main.go:32
action: decided
proposal: ASSUMED — the console runs on a context cut from the root's cancellation, and Bubble Tea's own signal handling ends it outside a hand-over
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T23:28:30Z
attempt: 1
claim: §5.8 has a CLI dry run as the review, and does not say how the console shows it or what follows a dry run that refuses. The review is the command's own `--dry-run`, run with nothing on its standard input and its output captured, up to 64 KiB, and shown in the console. A dry run that exits non-zero offers nothing to run: its refusal is the command's gate, shown as the command printed it.
evidence: internal/lifecycle/ops/ops.go:807-809
action: decided
proposal: ASSUMED — the review is the command's captured --dry-run; a dry run that does not pass offers nothing to run
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T23:28:30Z
attempt: 1
claim: Decision 8 keeps operations on the normal screen, and the console returns to the alternate screen when its command ends, over what the command printed. After the command, its outcome is printed beneath its output and the console waits for Enter before it comes back.
evidence: .telltale/specs/0073-an-interactive-operator-console/design.md:630
action: decided
proposal: ASSUMED — a delegated command's output and outcome stay on the normal screen until the operator presses Enter
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T23:28:30Z
attempt: 1
claim: §5.8 names the candidates, not their argv or which targets are offered. `backup`; `restart -- <service>` for each service the services read lists; `update --to=<v>` for each retained release newer than the current one; `rollback --to=<v>` for each one older. Every argv starts with the console's own scope (`--root`, then `--config` or `--product`) and carries no `--yes`, `--force`, `--skip-backup` or `--wait`. A target is after `--` or in `--flag=value`, so one starting with a dash stays a value. An action is reviewed and run only while the allowlist, read again, still names it.
evidence: .telltale/specs/0073-an-interactive-operator-console/design.md:471
action: decided
proposal: ASSUMED — the allowlist is backup, restart of a listed service, update to a newer retained release and rollback to an older one, each after the console's scope and with no override flag
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T23:28:30Z
attempt: 1
claim: §5.8 checks "scope, release and lock" again before the hand-over without saying what each is. The identity read for the review and again before the hand-over is the installation ID, the current release's version and digest, the staged release, who holds the lock, and whether the installation is stopped, from `status`. Any difference voids the review and names what changed.
evidence: .telltale/specs/0073-an-interactive-operator-console/design.md:502
action: decided
proposal: ASSUMED — a review is voided when the installation ID, the current or staged release, the lock holder or the stop differs at the hand-over
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T23:28:30Z
attempt: 1
claim: T13 has a command with no dry run say so rather than show a preview. Every command on the allowlist has a dry run, so that path has no member, and is not built; T13's last clause has nothing to test until a command without one is added.
evidence: .telltale/specs/0073-an-interactive-operator-console/design.md:560
action: decided
proposal: ASSUMED — no allowlisted command lacks a dry run, so the no-preview path is left until one does
```

**Drift count: 0.**

## P3 sabotage sweep, 2026-12-04

39 mutants of `console.go`, `console_act.go` and `tui_act.go`, run as a bash
script on the committed build against the model tests, the controller's tests
and the PTY tests. The first pass: 33 killed, 4 survived, 2 did not build. The
two that did not build were rewritten to build, and both are killed. After the
tests the survivors asked for: 38 killed, 1 survived.

The sweep found a defect, and a claim in the plan that holds only in part.

- **The dry run's output was never capped.** `capped` embedded a
  `bytes.Buffer`, and `os/exec` copies a command's output through the
  destination's `ReadFrom` when it has one. The embedded buffer's `ReadFrom`
  bypassed the cap. The buffer is now a field, and a 70,000-byte dry run is cut
  at 64 KiB in `TestTheReviewIsTheCommandsOwnDryRun`.
- **Ctrl+C at the terminal does not reach the console during a hand-over of
  these four commands.** Each draws its progress with a terminal program of its
  own (`internal/ui/tty/run.go:119`) in raw mode, so the terminal sends Ctrl+C
  to the command as a key and signals nobody. The command ends as interrupted
  (exit 130), and the console never sees the key. The plan's first entry says
  the operator's Ctrl+C reaches both processes. That holds for a command that
  has not taken raw mode, or one still starting: then the terminal sends SIGINT
  to the whole group. A Ctrl+C test survived the uncut context, because it
  never signalled the console. `TestAnInterruptToTheGroupEndsTheCommandAndNotTheConsole`
  sends SIGINT to the group during a hand-over, as such a terminal does. It
  fails with the console tied to the root context and passes cut from it.

Tests added for the first pass's survivors: the interrupt to the group (the
uncut context), a review that could not be made offers nothing to run
(`review-error-passes`), and a dry run that finds the operator's keys on its
standard input. That last mutant passed the first pass only because the test
process's standard input is empty.

The survivor:

- `review-skips-offered`: the review dry-runs an action without first checking
  the allowlist again. The console reviews only an action from the list it was
  offered (`internal/ui/tty/console_act.go:158`), and the hand-over checks the
  allowlist again before anything runs (`internal/cli/tui_act.go:60`), so no
  input the console can send tells the two apart. The check is defence in
  depth on a path the console does not reach.

**Drift count: 0.**

## P4 plan, 2026-12-04

On branch `rfc-0073-p4` from `rfc-0073-p3` at `cd8ab06e`, executing §12's P4:
verified fleet observation, on demand (decision 15). Exit: T16, and no remote
control. §12 calls P4 independent of P3, and its behaviour is. Its diff is
not: both change the console's panels and keys, `tui`'s command, the console
page, the changelog and this log. So it is built on P3, and its pull request
is based on P3's branch.

| File | Change | Rows |
|---|---|---|
| `internal/ui/views/fleet.go` | `FleetOf`, the mapping from `ops.FleetReport` to the fleet view, moved here from `internal/cli`; `ops.FleetReport` gets a registered view that draws through it. | 20, 29 |
| `internal/cli/fleet.go` | `fleet ls` renders `views.FleetOf(report)`. Its output and its `--json` do not change. | 20 |
| `internal/ui/tty/console.go` | Panel 0, Fleet: read only on `r`, bounded at two minutes, like doctor. | 15, 7 |
| `internal/cli/tui.go` | `--expect` on `tui`; the fleet read is `ops.FleetList` through the selected installation's captured scope, with the roster. | 5, 15, §10 |
| Tests | T16 in the model: a missing, stale, unsigned, forged or unreadable row is never drawn healthy, and with no roster the panel says it can verify nothing; in-process PTY: rows published to a target, verified against a roster that also names an installation that never published, and a row corrupted on the target. | §6 |
| Docs | `the-console.md`, the `tui` entry, the changelog. | §7 |

What the questions asked before building found:

- **`fleet ls` with no target reads the installation's own targets and its
  sync repository, each with its own stored credentials**
  (`internal/lifecycle/ops/targets.go:768`). The console's scope for an
  installation is wired for that installation (decision 5), so a fleet read
  through it reads that installation's targets with that installation's
  credentials. The one credential lookup that follows whichever installation
  the `App` holds is the release source's (`internal/cli/root.go:1113`), and a
  fleet read never reaches the source.
- **Verification is RFC 0026's and needs a roster.** A row is verified only
  against the key the roster binds to its installation. Without a roster the
  reader can authenticate nothing, and says so on every run. A roster comes
  from a file today, and only from one: `fleet ls --expect`.
- **The fleet table is drawn from a view the console cannot reach.**
  `fleetView` lives in `internal/cli`, which the console may not import; the
  console draws a report through its registered view (decisions 20 and 29). The
  mapping moves into the views, and `fleet ls` calls it there.

### Unsettled, decided

Two are load-bearing, the first and the second. Readiness gate: clear.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T23:54:25Z
attempt: 1
claim: §5.9 reuses RFC 0026's roster and does not say where the console gets one. The roster is `morzer tui --expect <file>`, read once before the screen is taken, as `fleet ls --expect` reads it, and a roster that will not read is refused there with the same error. Without one, the panel shows the reader's limitation, that no row can be authenticated, and no row is verified.
evidence: .telltale/specs/0073-an-interactive-operator-console/design.md:518
action: decided
proposal: ASSUMED — the fleet panel's roster is `tui --expect`, read as `fleet ls --expect` reads it
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T23:54:25Z
attempt: 1
claim: §10 leaves binding credentials to a product for the panel that first needs them, and decision 24 keeps P1 and P2's reads off backup targets for that reason. The fleet panel reads targets. It reads them through the selected installation's captured scope: its configured targets and its sync repository, each with the credentials stored for it, as `fleet ls` with no target reads them for that installation. It never reaches the release source, whose lookup follows the `App`, so `init`'s hold is not involved.
evidence: internal/lifecycle/ops/targets.go:768
action: decided
proposal: ASSUMED — the fleet panel reads the selected installation's targets with that installation's stored credentials, through its captured scope
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T23:54:25Z
attempt: 1
claim: Decision 15 makes fleet observation demand-gated and does not name the demand. Opening the panel reads nothing; `r` on it reads, as on the logs and doctor panels, bounded at two minutes like doctor, since it reads every row on every target.
evidence: .telltale/specs/0073-an-interactive-operator-console/design.md:637
action: decided
proposal: ASSUMED — the fleet panel is read only on r, bounded at two minutes
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T23:54:25Z
attempt: 1
claim: §12 says verified and does not define it. Verified is RFC 0026's verdict unchanged: a row signed by the key the roster binds to its installation, found at that installation's key, readable, and fresh within the default 24 hours. Every other row is drawn as `fleet ls` draws it, with its problem or its staleness, and an expected installation with no row is a row saying it is absent. The panel is `fleet ls`'s own view.
evidence: .telltale/specs/0073-an-interactive-operator-console/design.md:563
action: decided
proposal: ASSUMED — verified is RFC 0026's verdict, drawn by fleet ls's view
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-03T23:54:25Z
attempt: 1
claim: The console's panels are keyed 1 to 9. The fleet panel is the tenth, on 0.
evidence: .telltale/specs/0073-an-interactive-operator-console/design.md:516
action: decided
proposal: ASSUMED — the fleet panel is on 0
```

**Drift count: 0.**

## P4 sabotage sweep, 2026-12-04

14 mutants of `console.go`, `tui.go` and the fleet view, run as a bash script
on the committed build against the model tests, the views' tests and the PTY
tests. The first pass: 11 killed, 3 survived, none failed to build. After the
tests the survivors asked for: 13 killed, 1 survived.

- `machine-scope` survived the first pass. The fleet read went through the
  console's machine-wide dependencies in place of the selected installation's
  scope, and the PTY test opened the console on the same installation it read,
  so both were wired alike. The test now opens the console on a second
  installation that has no target, selects the first, and reads the first's
  rows. The mutant is killed: the read is the selected installation's, which
  is decision 2 of the plan.
- `tab-label` survived: the tab drawn as `10 Fleet` contains `0 Fleet`, which
  is all the test asked for. It now asks for the label as a word.

The survivor:

- `key0-reads`: choosing the fleet panel calls `readVisible` instead of
  nothing. `readVisible` never reads an on-request panel
  (`internal/ui/tty/console.go:341`), so the mutant reads the overview again
  and not the fleet. It is equivalent for decision 15: opening the panel
  still reads no target.

Found while testing, and not a drift: at a 120-column terminal, the fleet table
in the panel hides its signature column, and says so, as `fleet ls` does on a
terminal that narrow (`internal/ui/component.go:329`). The verdict word needs a
wider terminal. T16 does not depend on it: with a roster, a row that does not
verify carries its problem and no row, and so no health
(`internal/lifecycle/ops/fleet_list.go:661`). Every row drawn with a health is
one that verified, at any width.

**Drift count: 0.**

## P2's review merged into P4, 2026-12-04

#524's review gave doctor's read seven minutes: the five a release's own
checks may take together, and two for doctor's probes. The P4 plan bounded the
fleet's read at two minutes "like doctor", when doctor had two. The fleet keeps
the two minutes the plan gave it, now a bound of its own
(`internal/ui/tty/console.go:75`), since nothing it reads runs a release's
checks. The tab of the panel shown is bracketed since the same review, and the
test that every tab is on screen accepts the bracket. Nothing of P2's fixes is
undone.

**Drift count: 0.**

## Review of #526, 2026-12-04

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-04T04:29:03Z
attempt: 2
claim: The P4 plan and the entry at 2026-12-03T23:54:25Z said the fleet panel reads the selected installation's configured targets and its sync repository. It reads one or the other: with a git sync.target, `fleet ls` with no target reads that repository in place of the backup targets, where the rows go (RFC 0069 decision 8), so the console's page promised rows from both. The page and the comment beside the read say so now; the read is unchanged.
evidence: internal/lifecycle/ops/targets.go:888-895
action: decided
proposal: ASSUMED — the fleet panel reads the selected installation's backup targets, or its git sync.target in their place, with that installation's stored credentials, through its captured scope
```

**Drift count: 0.**

## Correction to the P4 sweep, 2026-12-04

The P4 sweep's last paragraph ends "Every row drawn with a health is one that
verified, at any width." That is wrong. The code follows RFC 0026's model and
is right; the sentence overstated what verification takes away.

- **A row nothing checked keeps its health.** With a roster, a row the roster
  does not name, or names without a key, has no key to be checked against
  (`internal/lifecycle/ops/fleet_list.go:743-748`), so it stays `signed` or
  `unsigned` (`internal/lifecycle/ops/fleet_list.go:66-69`) and is drawn with
  its health. One the roster does not name also gets the note "the roster
  does not name this installation" (`internal/ui/views/fleet.go:194-196`);
  for one it names without a key, the report's limitations say so
  (`internal/lifecycle/ops/fleet_list.go:375`). Without a roster nothing is
  verified, and every well-formed row is drawn with its health.
- **A stale row keeps the health it last reported**, and its published
  column says stale (`internal/lifecycle/ops/fleet_list.go:708-710`,
  `internal/ui/views/fleet.go:304-305`).
- **Verification takes the health away only from a row the roster names
  with a key and whose signature fails**: that row carries its problem and no
  health (`internal/lifecycle/ops/fleet_list.go:661-665`). A row that cannot
  be read, or is not a well-formed row for its key, has none either, with a
  roster or without (`internal/lifecycle/ops/fleet_list.go:643-647`,
  `internal/lifecycle/ops/fleet_list.go:669-701`).

"At any width" does not hold either. The published and signature columns are
not essential (`internal/ui/views/fleet.go:141-144`), so a pane narrow enough
drops them, and the stale mark and the verdict with them, and the table says
which it dropped (`internal/ui/component.go:329`).

**Drift count: 0.**

## The stale mark at a narrow width, 2026-12-04

The follow-up to the correction above.

```divergence
decision: 20
grade: ASSUMED
kind: resolved
at: 2026-12-04T15:05:40Z
attempt: 1
claim: a stale row says so at every width. When the pane hides the published column, which carries the mark, the mark leads the row's health cell instead, ahead so a cell cut to fit still carries it; a table wide enough for the column is drawn as before, and so is a pipe, where nothing is hidden
evidence: internal/ui/views/fleet.go:175-180
action: decided
```

The view asks the table whether it would hide the column
(`internal/ui/component.go:312`). The test sweeps every width from 21 to 160
and asks for the mark exactly once on the stale row and nowhere else
(`internal/ui/views/fleet_test.go:353`). T16 now also reads the panel at 100
columns, where it hides the column
(`internal/ui/tty/console_fleet_internal_test.go:78`).
The PTY test is not extended: at 120 columns the panel still shows the
published column, so an assertion there would pass without the fix.

The signature column needs no such move. A row whose signature fails carries
its problem and no health (`internal/lifecycle/ops/fleet_list.go:661-665`). A
row nothing checked is named by a sentence the table does not hide: without a
roster, for every row; with one, the note on a row it does not name
(`internal/ui/views/fleet.go:209-211`), and the limitation for an entry it
names without a key (`internal/lifecycle/ops/fleet_list.go:375`). Once the
column is hidden, the table says so.

**Drift count: 0.**

## Review of #538: `a` in an open action, 2026-12-04

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-04T15:13:05Z
attempt: 1
claim: CodeAnt's nitpick on #538 holds. With an action open, `a` opened it again from its menu in every stage, so a stray key threw away a review that had passed, cancelled a dry run still out, or dropped the menu, while the footer no longer names `a`. RFC 0073 nowhere names `a`, inside an action or out. Ruled by the author: `a` acts only where the action's lines name it, after a review that failed (the dry run did not start, or the hand-over voided it), and opens the action again there as before; anywhere else it does nothing. The footer is unchanged. Decisions 4 and 31 are untouched: the change only narrows a key P3 already had.
evidence: internal/ui/tty/console_act.go:207-212
action: decided
proposal: ASSUMED — inside an open action `a` reviews again only after a review that failed, where its lines say "a reviews again"; in the menu, while a dry run or the hand-over's check is out, and after a review that passed or refused, it does nothing
```

**Drift count: 0.**

## Correction to the entry on `a`, 2026-12-04

The entry above names two failed reviews after which `a` reviews again: a dry
run that did not start, and a hand-over voided by the identity check. There are
more. The console's review reads the installation again and checks the action
is still offered before it runs the dry run, and returns either failure as the
review's error (`internal/cli/tui_act.go:49-51`). A dry run that ran out of
time is one too (`internal/cli/tui_act.go:230`). Every one of them shows "a
reviews again", and `a` acts on all of them
(`internal/ui/tty/console_act.go:210`). The ruling and the code are unchanged.
Only the list was short, and so was the console's page, which now names them.

**Drift count: 0.**
