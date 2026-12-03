# rfc-0070-intervals · RFC 0070, a desired-state document sets how often a machine syncs and reports

On branch `rfc-0070-build` from `main` at `75a169ca` (#509, the RFC with its
rulings), executing
[RFC 0070](../rfcs/0070-a-desired-state-document-sets-how-often-a-machine-syncs-and-reports.md)
in full, as its §12 phases it: one PR. Decisions 16 to 21 were ruled by the
author 2026-12-03, 16 as (b) and 19 as (a), and decision 24 was confirmed
the same day. The six decisions below are ones the plan needs and the RFC
does not make. Each goes to the author with a lean before any code is
written.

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
| `internal/lifecycle/ops/change_document.go` | `sync` (`interval`, `hint_interval`) and `fleet` (`interval`) sections, read only into a desired-state envelope: positive durations in whole seconds, no empty section. `config apply -f` refuses both, as it refuses `release`. | 1, 3, 7, 13 |
| `internal/lifecycle/ops/state.go` | `state publish` accepts a body carrying them. | 1 |
| `internal/domain/sync.go` | `sync.allow_intervals`, the four sync bounds, and the record of what the applied document asked for. `SyncInterval()` and `SyncHintInterval()` return the interval in force, clamped to the bounds and floors. Local accessors serve `config get`. In force only while applied, allowed, and carried by the applied document. | 2, 5, 6, 7, 10, 18, 23, 24 |
| `internal/domain/installation.go`, `internal/infra/state/state.go`, `schemas/` | `policy.fleet_interval` and its bounds; `FleetIntervalInForce()`; `Validate` for each new field; schema 27's comments. No bump. | 4, 5, 6, 20, 21 |
| `internal/lifecycle/ops/settings.go` | The eight settings and their whole-command refusals. A document's intervals are dropped with the switch, the authority, the target or sync, journalled. `unitParams` carries the fleet interval in force. | 4, 6, 10, 12, 20, 23 |
| `internal/lifecycle/ops/sync.go`, `config_apply.go` | The verdict in the record step; the lapse at expiry; the units rewritten when a timer's interval in force changed; `sync now` and its dry run report the intervals; `sync status` names their source. | 7, 9, 11, 12, 14, 16, 19 |
| `internal/ports/supervisor.go`, `internal/adapters/supervisor/` | `UnitParams.FleetInterval`: a monotonic fleet timer on systemd, `StartInterval` on launchd. | 4 |
| `internal/domain/fleet.go` | Row schema 7: `fleet_interval` or `fleet_schedule`, `sync.hint_interval`, `sync.intervals`. | 10, 21 |
| `internal/lifecycle/ops/doctor.go` | Silence window, hint window and row age read the interval in force. | 9, 10 |
| `internal/cli/sync.go` | `sync status` and `sync now` lines. | 10, 14 |
| Tests | Beside the parser, the clamp, the adapters and the row; `test/suite/sync_intervals_test.go` for the cycle; `test/contract/supervisor.go` for the fleet interval. | §6 |
| Docs | `desired-state.md`, `parameters.md`, `fleet.md`, `managing-from-elsewhere.md`. | 1, §7 |
| `CHANGELOG.md` | `### Added`, under Unreleased. | §7 |

### Findings while reading

- No `LOCKED` row is contradicted by the code. Decisions 1 and 2 hold as
  written, so there is no halt.
- The RFC says a document's `config apply` already rewrites the units
  (§3, §5.5 step 3). It does so only when a setting name changed
  (`internal/lifecycle/ops/config_apply.go:282`). A document that changes no
  value runs no operation and saves its serial directly
  (`internal/lifecycle/ops/config_apply.go:262`).
- Decision 9 relies on `doctor`'s unit check reporting a unit that differs.
  `system.units` asks only whether each unit is loaded, enabled or failed
  (`internal/lifecycle/ops/doctor.go:1986`).
- Decision 12's "journalled change": among its four changes, only one of
  `sync.authority` is journalled today
  (`internal/lifecycle/ops/settings.go:1190`). The plan builds it as
  written, by extending `journalled()`.
- `morzer status` reports no sync interval; `sync status` does
  (`internal/lifecycle/ops/sync.go:897`).

### Unsettled, put to the author with a lean each

Three of these are load-bearing (U1, U2, U4), so the readiness gate trips:
the build waits for the rulings.

- **U1, load-bearing.** A document that changes only intervals: (a) an
  interval change in force counts as a change. A `config` operation runs
  with the record step, flags `intervals` and `clamped` by name, and an
  attestation as for any applied document, and the units are rewritten
  after it. Or (b) no operation, only a state write. Lean (a).
- **U2, load-bearing.** Retrying a failed unit rewrite: (a) a state flag,
  set when a timer's interval in force changes and cleared after a rewrite
  succeeds. Each tick retries while it is set, and `system.units` warns.
  (b) A port method that reads unit contents back, in both adapters.
  (c) `refreshUnits` on every tick. Lean (a).
- **U3, spike.** A fleet timer rewritten from `OnCalendar` to
  `OnBootSec`+`OnUnitActiveSec` is re-armed by `daemon-reload` alone
  (`internal/adapters/supervisor/systemd/systemd.go:239`). It may have no
  next elapse when its service has not run since boot. (a) Spike on systemd
  261, then `try-restart` the fleet timer when its kind changes. (b)
  `try-restart` unconditionally. (c) Accept. Lean (a).
- **U4, load-bearing on darwin.** A Mac's sync tick that changes the sync
  interval reloads its own launchd job. `bootout` stops the run in progress
  (`internal/adapters/supervisor/launchd/launchd.go:628`), and the job may
  stay unloaded until boot. (a) A detached helper reloads it after the tick.
  (b) The sync job never reloads itself: it writes the plist, keeps U2's
  flag, and is reloaded at the next command from outside it, or at boot.
  (c) Refuse `sync.allow_intervals=bounded` on darwin. Lean (b), after a
  short Mac spike.
- **U5, minor.** The lapse at expiry: (a) a state write and a warning line,
  no operation, as RFC 0068's lapse has none. (b) An operation of its own.
  Lean (a).
- **U6, minor.** Decision 10's `status`: (a) `sync status`, with each
  interval in force and its source. (b) Also `morzer status`. Lean (a).

## Rulings, 2026-12-03

The author ruled "record leans" on U1 to U6 and the doc note on 2026-12-03, so
the readiness gate is cleared. One entry per item follows, each with the row
it proposes. U3's spike ran first, on this host's systemd user manager; its
output is below its entry. U4's Mac spike did not run: no Mac is reachable
from this machine, so lean (b), the one that needs no spike to be safe, is
built.

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-03T14:21:09Z
attempt: 1
claim: A document whose change alters no value runs no operation and saves its serial directly, so a document that changes only intervals would be neither journalled, attested nor followed by a unit rewrite; the RFC (§3, §5.5 step 3) assumes the operation runs. Author ruled 'record leans' 2026-12-03, U1 (a): a change to an interval in force counts as a change, and the operation runs with the record step alone, named "set sync.interval (document)", with flags `intervals` and `clamped` by name, attested as any applied document, and the units rewritten after it. Intervals that leave what is in force unchanged still run nothing.
evidence: internal/lifecycle/ops/config_apply.go:262-269
action: decided
proposal: UNLISTED — a document that changes an interval in force runs as a `config` operation, with the record step alone when nothing else changes; its description names each interval and its source, its flags carry `intervals` and `clamped`, and its statement names the document
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-03T14:21:09Z
attempt: 1
claim: Decision 9 has the next tick retry a failed unit rewrite and doctor's unit check report the difference, but a tick that finds the document current rewrites nothing, and `system.units` asks only loaded, enabled and failed. Author ruled 'record leans' 2026-12-03, U2 (a): a state flag, `sync.units_pending`, set in the record step when a timer's interval in force changes and cleared after a rewrite succeeds; every cycle that is not a dry run rewrites the units while it is set, and `system.units` warns while it is set.
evidence: internal/lifecycle/ops/doctor.go:1986-2160
action: decided
proposal: UNLISTED — a timer change from a document marks the units pending in state; every non-dry-run cycle rewrites them while marked, a successful rewrite clears the mark, and doctor's system.units warns while it is set
```

```divergence
decision: 9
grade: ASSUMED
class: spec-gap
at: 2026-12-03T14:21:09Z
attempt: 1
claim: Decision 9 says doctor's unit check reports a unit that differs; no check compares unit contents, and U2's ruling has `system.units` report the pending mark instead. On a Mac a sync tick rewrites no unit at all (U4), so there the units follow at the next command run from outside the job, not after the state in the same cycle.
evidence: internal/lifecycle/ops/doctor.go:1986-2160
action: departed
proposal: ASSUMED — supersedes the doctor clause of decision 9: doctor's system.units reports the units marked pending after a document's timer change, not a difference in their contents; on launchd a sync tick defers the rewrite to the next command run outside the job
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: irreducible
at: 2026-12-03T14:21:09Z
attempt: 1
claim: A fleet timer rewritten from OnCalendar to OnBootSec+OnUnitActiveSec under a service that has never run might have no next elapse after daemon-reload. Author ruled 'record leans' 2026-12-03, U3 (a): spike first, try-restart only if needed. The spike on systemd 261 shows daemon-reload alone re-arms it: the past OnBootSec elapses at the reload, the timer runs its service once and then waits OnUnitActiveSec; the "infinity" read at the reload is the timer in SubState=running while its service ran. No try-restart is added.
evidence: `bash scratchpad/spike-u3/run2.sh` — "== interval 20s, daemon-reload alone, +0s / ActiveState=active SubState=running NextElapseUSecMonotonic=infinity ... == +3s / ActiveState=active SubState=waiting NextElapseUSecMonotonic=1w 1d 2h 23min 21.992979s ... == +28s (one period later) / SubState=waiting LastTriggerUSecMonotonic=1w 1d 2h 23min 25.175944s"
action: decided
proposal: UNLISTED — a fleet timer that changes between a calendar and an interval is re-armed by the daemon-reload that installs it, as every rewritten timer is; on the switch it fires once at once
```

U3 spike output, first pass (`scratchpad/spike-u3/run.sh`, systemd 261, user
manager, host up 699762s; the units were linked from the scratchpad and
removed afterwards):

```
== case A: calendar timer, started, service never run
ActiveState=active NextElapseUSecRealtime=Thu 2026-12-03 18:11:10 MSK NextElapseUSecMonotonic=0 LastTriggerUSecMonotonic=0
== case A: rewritten to interval, daemon-reload alone
ActiveState=active NextElapseUSecMonotonic=infinity LastTriggerUSecMonotonic=1w 1d 2h 22min 43.611280s   (LAST: 5ms ago)
== case A: after try-restart
NextElapseUSecMonotonic=1w 1d 2h 23min 53.942050s   (NEXT: in 1min 10s)
== case B: back to calendar, daemon-reload alone (reverse switch)
NextElapseUSecRealtime=Thu 2026-12-03 18:11:10 MSK   (NEXT: in 57min)
== case C: service has run since boot, then calendar -> interval, daemon-reload alone
NextElapseUSecMonotonic=1w 1d 2h 23min 52.404094s   (NEXT: in 1min 8s)
== case D: timer stopped by the operator, then try-restart
ActiveState=inactive
```

The first pass read case A five milliseconds after the reload and saw no next
elapse. The second pass (`run2.sh`) read it again three seconds later and one
period later: the timer had fired at the reload, its service had run, and it
was waiting at the interval, firing again at the period. So the "infinity" was
the timer running its service, not a timer that never elapses.

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-03T14:21:09Z
attempt: 1
claim: On a Mac, InstallUnits reloads a changed job with bootout then bootstrap, and bootout stops the run in progress, so a sync tick that changes the sync interval would kill itself before or during the bootstrap. Author ruled 'record leans' 2026-12-03, U4 (b): the sync job never reloads itself on launchd; the rewrite happens at the next command run from outside the job, the units stay marked pending meanwhile, and doctor warns. The Mac spike did not run: no Mac is reachable from here.
evidence: internal/adapters/supervisor/launchd/launchd.go:507-525
action: decided
proposal: UNLISTED — on launchd a sync tick never rewrites or reloads the units; they stay marked pending until a command run outside the sync job (an operator's `sync now`, `config set`, an apply or update) rewrites them, and doctor warns meanwhile
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: discovery
at: 2026-12-03T14:21:09Z
attempt: 1
claim: Lean (b) as written has the tick write the plist and reload nothing, leaving the reload to the next command or boot. But launchd's InstallUnits reloads a job only when its plist's bytes changed, so a plist the tick already wrote reads unchanged to the next command, which would never reload it, and the old interval would hold until boot. So a Mac tick writes no unit at all: the next command from outside sees the change and reloads it. A Mac that boots before any command keeps the old interval until one runs, marked and warned of throughout. The same deferral covers the reconciliation an update run from the tick performs.
evidence: internal/adapters/supervisor/launchd/launchd.go:398-404
action: decided
proposal: UNLISTED — on launchd a sync tick rewrites no unit, so the next command run outside the job finds each changed plist and reloads it
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-03T14:21:09Z
attempt: 1
claim: Decision 19 lapses a document's intervals at the first tick past its expiry, and decision 12's drops ride on a journalled `config set`, but the lapse is a tick's own write. Author ruled 'record leans' 2026-12-03, U5 (a): a state write and a warning line, with no operation, as RFC 0068's lapse of a named release has none. It runs on every cycle that is not a dry run, before the fetch, so a skipped hint tick, an unchanged git ref and an unreachable target lapse it too, and the units are rewritten in the same cycle.
evidence: internal/lifecycle/ops/sync.go:115-136
action: decided
proposal: UNLISTED — at the first non-dry-run cycle past the applied document's expiry, its intervals are cleared from state with a warning line and no operation, and the units are rewritten
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-03T14:21:09Z
attempt: 1
claim: Decision 10 has `status` read the interval in force and name its source, but `morzer status` reports no sync interval or fleet schedule; `sync status` does. Author ruled 'record leans' 2026-12-03, U6 (a): `sync status` gains the sync, hint and fleet intervals in force with their source, "from document N" with any bound it was held to, or "local", and its JSON carries the row's `intervals` block and the values.
evidence: internal/lifecycle/ops/sync.go:897-925
action: decided
proposal: UNLISTED — decision 10's `status` is `sync status`: it prints each interval in force and its source, and its JSON carries the intervals block
```

```divergence
decision: 6
grade: ASSUMED
kind: resolved
at: 2026-12-03T14:21:09Z
attempt: 1
claim: The doc note, ruled with the leans: on a git target `sync.interval_min` still defaults to 1m, as decision 6's table says, so a document asking for 10s gets 1m unless the operator lowers the bound, even where the machine's own `sync.interval` is 10s; the docs say so.
evidence: rfcs/0070-a-desired-state-document-sets-how-often-a-machine-syncs-and-reports.md:253-257
action: decided
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: discovery
at: 2026-12-03T14:52:00Z
attempt: 1
claim: Decision 4 gives the systemd fleet timer OnBootSec=2min, which publishes soon after a boot as Persistent does for the calendar, and gives launchd StartInterval, which first fires an interval after the job loads; a Mac's start at boot catches up only calendar jobs, so a Mac switched to a fleet interval would publish nothing at boot for up to an interval. Written after the code, in the same sitting: the catch-up at boot also starts the fleet job when its last run is an interval or more ago.
evidence: internal/adapters/supervisor/launchd/catchup.go:52-80
action: decided
proposal: UNLISTED — on launchd, the start at boot catches up a fleet job on an interval whose last run is at least an interval ago, as systemd's OnBootSec publishes after a boot
```

The catch-up entry above is stamped 14:52:00Z, a time that had not come yet:
it was written at about 14:30Z, and its stamp was typed rather than read from
the clock. The entries below are read from it.

```divergence
decision: UNLISTED
grade: UNLISTED
class: discovery
at: 2026-12-03T14:41:19Z
attempt: 1
claim: U6 has `sync status` name each interval's source, "local" included. Its `interval:` line is read by scripts as it stands, and on a machine where no document may set an interval the source says nothing. So the source is printed only once `sync.allow_intervals` is bounded, or while a document's value is in force; otherwise the line is as before, and the JSON always carries `intervals_in_force` with every source.
evidence: `git show 6e6f8f94:internal/cli/sync.go | sed -n '128,140p'` — printSyncStatus prints the plain `interval:` line while no interval is in force, and an interval's source only once sync.allow_intervals is bounded or the source is a document
action: decided
proposal: UNLISTED — `sync status` prints an interval's source once sync.allow_intervals is bounded or a document's value is in force, and its line as before otherwise; the JSON carries every source
```

```divergence
decision: 1
grade: LOCKED
kind: resolved
at: 2026-12-03T14:41:19Z
attempt: 1
claim: Built as written: a desired-state document, and the body `state publish` takes, carry `sync` (interval, hint_interval) and `fleet` (interval); a local change document refuses both, as it refuses `release`. No departure.
evidence: internal/lifecycle/ops/change_document.go:275-320
action: decided
```

```divergence
decision: 2
grade: LOCKED
kind: resolved
at: 2026-12-03T14:41:19Z
attempt: 1
claim: Built as written: a document's value is held between the operator's bounds for its field and never below the floor for the target kind, the floor winning where a hand edit crosses them; the operator's own settings are never bounded. No departure.
evidence: internal/domain/sync.go:194-222
action: decided
```

**Drift count: 0.**

## Self-audit, 2026-12-03

Whole branch, `75a169ca..HEAD`: seven commits and the audit's own, about
2.3k lines across source, tests, docs, schemas and this log. The decision
table was walked row by row against the diff first: every row is built as
written, ruled in an entry above, or departed from above. A sabotage sweep of
35 mutants ran over the new branches. 32 were killed on the first pass. One
survived (a maximum under the floor, now tested). Two did not apply or did not
build, and their rewritten mutants were then killed. Patch coverage of the
added non-test lines, over the domain, ops, cli and supervisor packages with
the suite, was 454 of 496 before the audit. The uncovered lines were the
`config get` wiring, the unset paths that drop the intervals, a failed retry
inside the cycle's first step, and two bound checks. Tests now reach each of
them.

Findings:

1. **Fixed: a Mac tick deferred every unit rewrite.** As built, a Mac's sync
   tick wrote no unit at all and marked the units pending. That included the
   rewrite after an update the authority's document named (RFC 0068), and the
   one after a document's setting. `doctor` would then warn on a Mac after
   every authority-driven update, naming intervals that had not changed, and
   so would the scheduled doctor's notifications. Only a change to the sync
   job's own plist stops the tick, and only a document's timer change makes
   one. So a tick now defers only while a timer change is pending. The entry
   below proposes the narrower row in place of U4's.
2. **Fixed:** a surviving mutant, the clamp's `max(hi, lo)` when a hand edit
   puts a maximum under the floor, now has its test.
3. **Not a decision:** the plan put the fleet interval in
   `test/contract/supervisor.go`, but that suite covers only enablement, and
   says unit contents are covered where they belong. The interval is tested
   beside each adapter instead.

Still to distrust: no Mac ran any of this. The Mac path is exercised with the
systemd adapter under `Platform: darwin` and launchd's plists by its scripted
runner. Whether a real launchd reload of the fleet job behaves as a reload of
the sync job does is not observed.

```divergence
decision: UNLISTED
grade: UNLISTED
class: discovery
at: 2026-12-03T15:38:11Z
attempt: 2
claim: Found by the self-audit. U4 as built deferred every unit rewrite from a Mac's sync tick, the reconciliation after an update the document named and the one after a document's setting included, and marked the units pending, so doctor warned after every authority-driven update on a Mac. Only a change to the sync job's own plist stops the tick, and only a document's timer change makes one: a Mac's tick now defers only while that change is pending, and otherwise writes the units as before.
evidence: internal/lifecycle/ops/sync_intervals.go:27-36
action: decided
proposal: UNLISTED — supersedes the U4 row: on launchd a sync tick rewrites no unit while a document's timer change waits to be written; those wait, marked, for a command run outside the job, and a tick with none waiting writes the units as it always has
```

**Drift count: 0.**

## Review of #511, 2026-12-03

```divergence
decision: UNLISTED
grade: UNLISTED
class: discovery
at: 2026-12-03T17:02:15Z
attempt: 1
claim: Found in review. U2 clears the pending mark after a rewrite that succeeds, but a rewrite on a supervisor this command cannot reach returns success having written nothing. On a Mac that is any command run without root, since only root reaches launchd's jobs, so the mark was cleared and the timers kept the old intervals with nothing left to retry. On a Mac the mark now stays while launchd cannot be reached. On Linux an unreachable systemd is one not in use, as doctor's system.units already says, with no timers to wait for, and the mark clears as before.
evidence: internal/lifecycle/ops/settings.go:1699-1705
action: decided
proposal: UNLISTED — refines U2's row: the mark clears after a rewrite that reached the supervisor; on a Mac a command run without root leaves it set
```

**Drift count: 0.**

```divergence
decision: UNLISTED
grade: UNLISTED
class: discovery
at: 2026-12-03T17:03:02Z
attempt: 1
claim: Found in review. The plan read decision 13's second sentence, that the authority sends the sections only to machines whose row shows a manager that reads them, as the operator's to follow, and had `state publish` accept a body carrying them for any row. `state publish` holds the verified row when it encrypts, so it can keep the sentence itself: a body carrying either section is refused for a row below schema 7, the dry run included, and a body without them goes to any row as before. This builds decision 13 as written; it departs from the plan's row for state.go.
evidence: internal/lifecycle/ops/state.go:203-210
action: decided
```

**Drift count: 0.**
