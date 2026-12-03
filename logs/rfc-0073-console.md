# rfc-0073-console · RFC 0073, an interactive operator console

On branch `rfc-0073-build` from `rfc-0073-console` at `d90f8933` (#516, the
RFC as adopted), executing
[RFC 0073](../rfcs/0073-an-interactive-operator-console.md) P0 and P1, as its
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
