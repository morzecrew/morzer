# timer-delay · a calendar timer's random delay outlasts a short schedule

On branch `timer-delay` from `main` at `b523ba27`. The fleet timer adds a
random delay of up to 15 minutes (`RandomizedDelaySec=900`) and
`fleet.schedule` has no minimum, so a 5-minute canary schedule can slip by up
to 15 minutes a run. The backup (900 s), doctor (1800 s) and update (30 min by
default) timers carry the same fixed delay under schedules an operator sets.
No RFC governs it; the decisions it needs were put to the author with the plan
and ruled on 2026-12-01.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Step 0, measured 2026-12-01

systemd 261, two transient user timers on `*:*:0/10` with
`RandomizedDelaySec=35` and `AccuracySec=1ms`, run for 150 s:

| Timer | Runs | Gaps (s) |
|---|---|---|
| random delay, per run | 6 | 15.1, 23.1, 25.7, 34.9, 10.0 |
| `FixedRandomDelay=yes` | 14 | 10.0 each |

A random delay longer than the period both slips runs and drops most of them.
A fixed one keeps the period exactly, offset by a stable amount per machine.
`FixedRandomDelay=` was added in systemd 247 and is ignored, with a logged
warning, by older ones (RHEL 8 ships 239). `RandomizedOffsetSec=`, which keeps
the cadence across reboots too, was added in 258, too new to rely on.

## Plan, 2026-12-01

| File | Change |
|---|---|
| `internal/adapters/supervisor/systemd/systemd.go` | The fleet, backup, doctor and update timers carry `FixedRandomDelay=yes`, and a delay capped at a third of their schedule's shortest period. |
| `internal/ports/supervisor.go`, systemd, launchd, fakes | The supervisor answers a schedule's shortest period: systemd from `systemd-analyze calendar --iterations=20`; launchd applies no delay and answers nothing. |
| `internal/lifecycle/ops/settings.go` | The unit parameters carry each timer's delay, computed from its schedule. |
| Tests, docs, `CHANGELOG.md` | The rendered timers, the period, a real-systemd check; the timer docs; `### Fixed`. |

### Decisions this plan needs

1. The fix. Lean: both `FixedRandomDelay=yes` and a cap at a third of the
   shortest period.
2. Scope. Lean: the fleet, backup, doctor and update timers; an update delay
   the operator set is kept as given.
3. The period. Lean: the shortest gap between the next 20 elapses, from
   `systemd-analyze calendar --iterations=20`; without `systemd-analyze`, the
   delay stays at today's maximum.
4. A minimum `fleet.schedule`. Lean: none.

### Rulings, 2026-12-01

The author ruled "record leans" on 2026-12-01, so each lean stands.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T11:56:29Z
attempt: 1
claim: the fleet, backup and doctor timers add a fixed random delay of up to 15 or 30 minutes under schedules an operator sets, and a random delay longer than the period slips runs and drops most of them
evidence: internal/adapters/supervisor/systemd/systemd.go:809
action: decided
proposal: ASSUMED — the fleet, backup, doctor and update timers carry FixedRandomDelay=yes, and a delay that is the smaller of today's maximum and a third of the schedule's shortest gap between elapses; an update delay the operator set is kept as given
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T11:56:29Z
attempt: 1
claim: a calendar expression's period is not known to the unit renderer, and only systemd's own parser knows what an expression means
evidence: internal/adapters/supervisor/systemd/systemd.go:466
action: decided
proposal: ASSUMED — the supervisor answers a schedule's shortest period, systemd from the next 20 elapses of systemd-analyze calendar, launchd with none since it applies no delay; without systemd-analyze the delay stays at today's maximum; fleet.schedule keeps no minimum
```

**Drift count: 0.**

## Build, attempt 1, before the code

The first ruling caps the update timer's default delay too. RFC 0016 says
otherwise, and its decision table carries no grades, so its rows are held as
`LOCKED`: decision 26, "production keeps 1800 whatever the schedule", refined
by decision 31, "Unset keeps decision 26's defaults, 1800 seconds in
production". The cap is left off the update timer. `FixedRandomDelay=yes` is
not: it keeps the 1800 seconds and the spread across customers that decision
26 protects, and only fixes each machine's place in it.

```divergence
decision: RFC 0016 decision 26, refined by 31
grade: LOCKED
class: spec-gap
at: 2026-12-01T12:00:09Z
attempt: 1
claim: the ruling caps the update timer's default delay at a third of its schedule's period, and RFC 0016 keeps 1800 seconds in production whatever the schedule; its table is ungraded, so the row is held as LOCKED
evidence: .telltale/specs/0016-update-checking-and-unattended-updates/design.md:719
action: halted
proposal: LOCKED — the update timer keeps 1800 seconds by default whatever its schedule, now with FixedRandomDelay=yes; capping it needs RFC 0016 decisions 26 and 31 amended by the author
```

```divergence
decision: RFC 0043 decision 21
grade: ASSUMED
class: spec-gap
at: 2026-12-01T12:00:09Z
attempt: 1
claim: RFC 0043 decision 21 gives the doctor timer RandomizedDelaySec=1800, which on doctor.schedule *:0/5 slips and drops runs as the step-0 measurement shows
evidence: .telltale/specs/0043-notifications-that-survive-a-failed-delivery-and-a-scheduled-doctor/design.md:319
action: departed
proposal: ASSUMED — the doctor timer's delay is 1800 seconds or a third of its schedule's shortest period, whichever is less, with FixedRandomDelay=yes
```

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-01T12:00:09Z
attempt: 1
claim: each timer's maximum delay lives in the systemd adapter, beside the default schedules, and the sync timer already derives its delay there from its period; computing the delay in the lifecycle layer would copy those maxima out of the adapter
evidence: internal/adapters/supervisor/systemd/systemd.go:860
action: decided
proposal: ASSUMED — the lifecycle asks the supervisor for each schedule's shortest period and passes it in the unit parameters; the adapter renders the smaller of its maximum and a third of that period, as it renders the sync timer's; an empty schedule, or one it cannot measure, passes no period and keeps the maximum
```

**Drift count: 0.**

## Built, 2026-12-01

- The backup, fleet and doctor timers render `RandomizedDelaySec` as the
  smaller of their maximum (`DefaultBackupJitter` and `DefaultFleetJitter` 15
  minutes, `DefaultDoctorJitter` 30) and a third of the schedule's shortest
  period, and `FixedRandomDelay=yes`. The update timer keeps 1800 seconds, or
  `update.randomized_delay`, with `FixedRandomDelay=yes` (attempt 1, halted on
  RFC 0016 decisions 26 and 31). The sync timer is unchanged.
- `ports.Supervisor.SchedulePeriod`: systemd reads the next 20 elapses from
  `systemd-analyze calendar --iterations=20 -- <expr>`, from the `(in UTC)`
  lines, or the elapses themselves where the local zone is UTC; launchd and a
  host without `systemd-analyze` answer none. `unitParams` takes a context and
  passes `BackupPeriod`, `FleetPeriod` and `DoctorPeriod`; a schedule that
  cannot be measured passes none, and the operation goes on.
- Red first: the adapter tests did not compile before the period fields
  existed; `TestAShortScheduleGetsADelayThatFitsIt` rendered
  `RandomizedDelaySec=900` for a five-minute backup schedule before the change.
  Four suite assertions on the update timer's exact lines now include
  `FixedRandomDelay=yes`.
- On this machine's systemd 261: `SchedulePeriod("*:0/5")` read 5m0s from the
  real `systemd-analyze`, the fleet timer rendered `RandomizedDelaySec=100` and
  `FixedRandomDelay=yes`, and `systemd-analyze --user verify` passed on it. The
  test that did this was not kept.
- Sabotage, each red, each file restored from git: `FixedRandomDelay` dropped
  from the fleet timer, and from the update timer; the cap ignoring the period;
  the first gap taken for the shortest; the `(in UTC)` lines ignored; `Units`
  dropping each of the three periods; `unitParams` passing none for each of
  them; a schedule the supervisor refused failing the operation. The `Units`
  and `unitParams` runs stayed green at first, since no test crossed those
  seams; `TestUnitsPassesEachTimersPeriodOn` and
  `TestEachCalendarTimerIsGivenItsSchedulesPeriod` were added and turn them red.
- `go vet` with no tag, `docker` and `podman`, `go test ./...`, golangci-lint (0
  issues; with the `docker` and `podman` tags, only `contextcheck` findings in
  files this branch does not touch), `just docs-check` (52 pages, 184 checks),
  runtimecheck (19 known mentions, 0 runtime branches) and the changelog
  validator (220) pass.

**Drift count: 0.**

## Review of #485, round 1, 2026-12-01

The attempt-1 entry placing the cap in the adapter is classed `discovery`,
and it was knowable before any code: the sync timer already derived its delay
from its period in the adapter. It is re-classed here; the entry above stays as
written.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T12:37:59Z
attempt: 2
claim: corrects attempt 1's class for the cap's placement: the sync timer's delay was already derived from its period in the adapter, so where the cap belongs could have been known before code existed
evidence: internal/adapters/supervisor/systemd/systemd.go:918
action: decided
proposal: ASSUMED — as attempt 1: the lifecycle passes each schedule's period and the adapter renders the smaller of its maximum and a third of it
```

**Drift count: 0.**

Measured for the review's question whether the default `AccuracySec=1min`
can still push a short schedule's run past the next: systemd 261, two
transient user timers on `*:*:0/20` with `RandomizedDelaySec=6` and
`FixedRandomDelay=yes`, for 170 s. With the default accuracy, 8 runs, each
20.5 s after the last; with `AccuracySec=6s`, 8 runs, each 20.0 s after the
last. The default accuracy shifted every run by the same half second and
pushed none past the next, so the timers keep it.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T12:38:53Z
attempt: 2
claim: a review asks whether the default AccuracySec=1min pushes a run of a schedule shorter than about 90 seconds past the next elapse, which would leave the cap's purpose undone
evidence: `systemd-run --user --on-calendar='*:*:0/20' --timer-property=RandomizedDelaySec=6 --timer-property=FixedRandomDelay=yes /bin/true`, 170 s: 8 runs, gaps 20.5 s each; with AccuracySec=6s, 8 runs, gaps 20.0 s each
action: decided
proposal: ASSUMED — the calendar timers keep systemd's default AccuracySec: measured, it shifts every run of a 20-second schedule by the same half second and pushes none past the next
```

**Drift count: 0.**

## Correction, accuracy measured again, 2026-12-01

The round-1 entry says the default accuracy "shifted every run by the same
half second". It does not. Measured again on systemd 261: two user timers on
`*:*:0/20` with `RandomizedDelaySec=6` and `FixedRandomDelay=yes`, 780 s,
about 39 slots each, each run timed from its 20 s calendar slot:

| Timer | Runs | Missed slots | Offset from the slot (s) |
|---|---|---|---|
| default `AccuracySec` (1 min) | 39 | 0 | climbs 0.5 s a run to 6.18, holds about ten runs, resets low; always 0.96 to 6.18 |
| `AccuracySec=1s` | 39 | 0 | 6.18 throughout (twice 5.71) |

The offset is bounded by the fixed delay and does not accumulate, so no run
is pushed past the next and the default accuracy stays, as decided. Only the
description was wrong.

**Drift count: 0.**

The correction above says the offset is bounded by the fixed delay, and its
own table reaches 6.18 s against `RandomizedDelaySec=6`. What the measurement
shows is narrower: every run fired between 0.96 and 6.18 s after its slot,
far inside the 20 s to the next, and the offset did not accumulate, so no run
was pushed past the next. The decision stands on that.

**Drift count: 0.**
