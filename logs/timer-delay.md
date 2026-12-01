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
