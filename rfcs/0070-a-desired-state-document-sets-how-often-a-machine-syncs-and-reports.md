# RFC 0070 — A desired-state document sets how often a machine syncs and reports, within bounds the machine sets

- **Status:** ✅ Complete — shipped 2026-12-03 in #511, for 0.22.0. Proposed
  2026-12-03 from #508, and ruled by the author the same day: decisions 16 to
  21 as recommended, 16 as (b) and 19 as (a), and decision 24, which review
  added, confirmed. Decisions 25 to 32 record what execution added and
  where it departed from decision 9, from
  [logs/rfc-0070-intervals.md](../logs/rfc-0070-intervals.md), accepted by the
  author 2026-12-03.
- **Scope:** Lets an authority's desired-state document
  ([RFC 0057](0057-desired-state-an-installation-pulls-and-applies-to-itself.md))
  carry two sections of durations: `sync`, with `interval` and
  `hint_interval`, and `fleet`, with `interval`. They stand in for the
  machine's `sync.interval`, `sync.hint_interval` and a new local setting,
  `fleet.interval`, on a machine whose operator set `sync.allow_intervals`
  locally. Each value is held within a pair of bounds the machine's operator
  sets, so a document can move a timer only within that range: never slower
  than the bound that keeps the authority in touch, never faster than the one
  that protects the bucket. **Amends RFC 0057 decision 5 (`LOCKED`) and
  §5.6**, which keep `sync.*` out of a document's reach, as RFC 0068 amended
  them for `release`. Contract changes: the document gains `sync` and
  `fleet`; the machine gains `fleet.interval`, `sync.allow_intervals` and six
  bounds; installation state records what the applied document set; the
  fleet row reports the intervals in force and what was clamped, at schema 7.
  No change to how a document is signed, fetched, verified or applied, and no
  new timer: the sync and fleet timers are the ones there today, written by
  the same reconciliation. Out of scope: a calendar in a document;
  `sync.hint`, its resolver or spread; the backup, update and doctor timers;
  any setting other than these three.
- **Related:** [`internal/domain/sync.go`](../internal/domain/sync.go)
  (`ManageableSettings`, `SyncConfig.TimerInterval`, the floors);
  [`internal/lifecycle/ops/sync.go`](../internal/lifecycle/ops/sync.go)
  (`listCycle`, `sortManaged`);
  [`internal/lifecycle/ops/settings.go`](../internal/lifecycle/ops/settings.go)
  (`unitParams`, `refreshUnits`, `checkSyncTargetKind`);
  [`internal/lifecycle/ops/change_document.go`](../internal/lifecycle/ops/change_document.go)
  (`parseChangeDocument`);
  [`internal/adapters/supervisor/systemd/systemd.go`](../internal/adapters/supervisor/systemd/systemd.go)
  (`fleetTimerTemplate`, `syncTimerTemplate`);
  [`internal/adapters/supervisor/launchd/launchd.go`](../internal/adapters/supervisor/launchd/launchd.go);
  [`internal/domain/fleet.go`](../internal/domain/fleet.go) (`FleetSync`,
  `FleetRow.FleetSchedule`);
  [`internal/lifecycle/ops/doctor.go`](../internal/lifecycle/ops/doctor.go)
  (`checkSync`, `checkSyncRepository`);
  [0068](0068-a-desired-state-document-names-the-release-a-machine-installs.md)
  (the same shape for releases);
  [0069](0069-a-git-repository-a-machine-syncs-and-publishes-through.md)
  (the git floor);
  [0026](0026-fleet-as-a-read-model.md) (the fleet row).
- **Discussion:** #508.
- **Origin:** dotdash, whose manager sets these three at install and
  take-over, per kind of machine, and has to take each machine over again,
  one SSH run each, to change them.

---

## 1. Summary

A desired-state document can set how often its machine syncs and reports:

```yaml
sync:
  interval: 2m          # stands in for sync.interval
  hint_interval: 1m     # stands in for sync.hint_interval
fleet:
  interval: 1m          # stands in for fleet.interval
```

The machine acts on it only if its operator set `sync.allow_intervals=bounded`,
and holds each value between two bounds its operator sets,
`sync.interval_min` and `sync.interval_max` and so on, on top of the floors
morzer already keeps. So a document can't give the machine's fetch a period
longer than `sync.interval_max`, or its publish one longer than
`fleet.interval_max`. The timer adds its random delay of up to a third of
the period, which already spreads a fleet, and systemd its own timer
accuracy; neither is part of the bound. A compromised
authority can neither cut a machine off nor turn a fleet against its bucket
past what the operator allowed. A document without a section hands those
timers back to the machine's own settings. The row reports the intervals
in force and any value it clamped, so the authority sees whether its document
took.

## 2. Motivation

dotdash's manager sets three timers when a ticket installs a machine or takes
it over: `fleet.schedule` every minute; `sync.interval` at 2 minutes for
servers and relays, 5 for canaries, or 1 hour once `sync.hint` is set; and
`sync.hint_interval` at 1 minute. Changing them later, to slow a fleet down
and save bucket requests or to speed canaries up during an incident, takes a
take-over per machine: one SSH run each, for a change the authority could
otherwise make in the document it already signs for every machine.

A document can't: RFC 0057 decision 5 forbids every `sync.*` setting
whatever a release declares, and for good reason. Handed `sync.interval`
outright, a compromised authority key could cut a machine off
(`sync.interval=8760h`) or turn a whole fleet against its bucket
(`sync.interval=1m`, or every 10 seconds with a git target). RFC 0068 met the
same tension for releases with a machine-side switch and machine-side limits;
this RFC applies that shape to the two timers.

## 3. Current state

Verified against `main` at 7fb245d9:

- **A document can't touch a timer.** `ManageableSettings`
  ([`sync.go:447`](../internal/domain/sync.go)) is `installation.domains` and
  `installation.profile`, and a document naming any other setting is refused
  whole, as `unmanageable`, by `sortManaged`
  ([`sync.go:658`](../internal/lifecycle/ops/sync.go)).
- **A section a machine doesn't allow is refused alone.** A `release` section
  on a machine without `sync.allow_release` is refused as `not-allowed`, and
  the rest of the document applies (RFC 0068 §5.2 and decision 14;
  [`sync.go:411`](../internal/lifecycle/ops/sync.go)). #508 says such a
  document is "refused whole, as `release` is"; it isn't (decision 16).
- **The timers are systemd units, rewritten from state.**
  - The sync timer is monotonic, `OnUnitActiveSec` at
    `SyncConfig.TimerInterval()` ([`sync.go:288`](../internal/domain/sync.go)):
    `sync.interval`, or with `sync.hint` set the shorter of it and
    `sync.hint_interval`. Its random delay is a third of the period
    ([`systemd.go:897`](../internal/adapters/supervisor/systemd/systemd.go)).
  - The fleet timer is a calendar, `OnCalendar` at `fleet.schedule` (hourly
    by default, [`installation.go:996`](../internal/domain/installation.go)),
    with `Persistent=true` and a fixed random delay of the smaller of 15
    minutes and a third of the period
    ([`systemd.go:860`](../internal/adapters/supervisor/systemd/systemd.go)).
    It exists while the machine has a backup target or a git `sync.target`
    (`unitParams`, [`settings.go:1424`](../internal/lifecycle/ops/settings.go)).
  - On a Mac, launchd renders the sync timer as `StartInterval` and the fleet
    schedule as `StartCalendarInterval`
    ([`launchd.go:226`](../internal/adapters/supervisor/launchd/launchd.go)).
  - `refreshUnits` ([`settings.go:1549`](../internal/lifecycle/ops/settings.go))
    writes the units from the installation, after the state is saved. A
    document's `config apply` already calls it when the document changes a
    setting ([`config_apply.go:287`](../internal/lifecycle/ops/config_apply.go)),
    so a sync tick already rewrites the units it runs under. No new
    mechanism is needed for a document to reach a timer.
- **The floors.** `sync.interval` defaults to 15m and is at least 1m, or 10s
  with a git target (`MinSyncInterval`, `MinSyncIntervalGit`;
  `checkSyncTargetKind`,
  [`settings.go:737`](../internal/lifecycle/ops/settings.go)).
  `sync.hint_interval` defaults to 1m and is at least 10s, and a git target
  refuses every `sync.hint*` setting (RFC 0069 decision 7). `fleet.schedule`
  has no floor: any OnCalendar expression the supervisor accepts.
- **The row already reports two of the three.** `sync.interval`, the
  effective one, and `fleet_schedule`, both at schema 5 (#470,
  [`fleet.go:139`](../internal/domain/fleet.go) and
  [`:164`](../internal/domain/fleet.go)). Fleet row schema 6 shipped in
  0.21.0; installation schema 27 is unreleased, from RFC 0069.
- **Doctor reads the timers.** `sync.authority` warns when the target has
  been silent for three sync intervals
  ([`doctor.go:860`](../internal/lifecycle/ops/doctor.go)), and
  `network.sync_repository` when the machine's own row is older than twice
  the fleet schedule's period (`checkSyncRepository`).
- **The parser is strict.** An unknown top-level section is an invalid
  document, refused whole
  ([`change_document.go:166`](../internal/lifecycle/ops/change_document.go)),
  so a manager before this RFC refuses a document carrying `sync` or `fleet`.
- **A faster fleet timer runs the facts task more often** where the release
  declares `published.refresh: publish`, which runs the task before every
  `fleet publish`
  ([desired-state.md](../pages/docs/reference/desired-state.md)).

## 4. Goals / Non-goals

**Goals**

- An authority sets, per machine, how often it fetches, reads its hint and
  publishes its row, from the document it already signs.
- The machine's operator decides whether a document may, and within which
  range; outside it, the machine's own floors and settings hold.
- The authority learns from the row which intervals are in force and what was
  clamped.

**Non-goals**

- **A calendar in a document.** `fleet.schedule` stays local: an authority
  never hands systemd an `OnCalendar` expression of its choosing (decision 3).
- **`sync.hint`, `sync.hint_resolver` or `sync.hint_spread`.** The hint's name
  decides what a machine listens to, and its resolver where it asks: both
  trust-adjacent, both local (decision 22).
- **The backup, update and doctor timers.** They are about the machine's own
  data, vendor and health, not about the authority's link to it.
- **Changing the switch or the bounds from a document.** Both are local, as
  every other `sync.*` setting stays (RFC 0057 decision 5).
- **A new timer or a scheduler in morzer.** The existing sync and fleet units
  run at the interval in force.

## 5. Design

### 5.1 The document's sections

```yaml
api_version: selfhost/v1alpha1
kind: desired-state
product: dotdash-relay
installation: inst_01M72B61SSWFT54B6KTJC26YD0
serial: 1794310000456
issued_at: 2026-12-03T12:00:00Z
expires_at: 2026-12-10T12:00:00Z
sync:
  interval: 2m
  hint_interval: 1m
fleet:
  interval: 1m
parameters:
  dotdash_servers: example.com,b.example.com
```

- `sync` takes `interval` and `hint_interval`; `fleet` takes `interval`.
  Each value is a Go duration, positive, in whole seconds. Another key, a
  value that doesn't parse, zero, a negative or a fraction of a second is an
  invalid document, refused whole as any invalid document is. An empty
  section is invalid too: a document without the section is what returns it
  to local (decision 7).
- Every key is named after the setting it stands in for, so the document,
  the local settings, the bounds and the row say the same thing.
- These are sections, not settings. `settings: {sync.interval: 2m}` is still
  refused whole as `unmanageable`, and no release's `managed` list reaches
  them: whether a machine's timers may be moved from elsewhere is its
  operator's decision (§5.3), as for `release`.
- Documents are cumulative (RFC 0057 decision 24). A document without `sync`
  says nothing about those timers, and the machine's own settings hold;
  likewise a `sync` section without `hint_interval`, for that key alone
  (decision 7).

### 5.2 `fleet.interval`, a local setting

`fleet.interval` is new, a duration beside `fleet.schedule`, so an operator
can write `fleet.interval=5m` where today they write a calendar. The fleet
timer runs on whichever is set, never both (decision 20):

- With `fleet.interval`, the timer is monotonic like the sync timer:
  `OnBootSec=2min`, which publishes at boot as `Persistent=true` does now,
  `OnUnitActiveSec` at the interval, and a random delay of a third of it; on
  a Mac, `StartInterval` (decision 4).
- With `fleet.schedule`, or neither, it is the calendar timer it is today.

`fleet.interval` is at least 1m, the floor `fleet.interval_min` defaults to;
dotdash publishes every minute today, through a calendar.

### 5.3 The machine's switch

`sync.allow_intervals`, a local setting like everything under `sync.*`, takes
`off`, the default, or `bounded`. No `unbounded`: the bounds are the whole
safety story, and an operator who wants a wide range sets wide bounds
(decision 5). One switch governs both sections (decision 17).

With it `off`, a document carrying `sync` or `fleet` has those sections
refused, as `not-allowed`, and the rest applied, as a `release` section is
without `sync.allow_release` (decision 16).

### 5.4 The bounds

One pair per field, local, never in a document's reach:

| Document | Stands in for | Bounds | Default bounds |
|---|---|---|---|
| `sync.interval` | `sync.interval` | `sync.interval_min`, `sync.interval_max` | 1m, 1h |
| `sync.hint_interval` | `sync.hint_interval` | `sync.hint_interval_min`, `sync.hint_interval_max` | 10s, 10m |
| `fleet.interval` | `fleet.interval` | `fleet.interval_min`, `fleet.interval_max` | 1m, 1h |

- A document's value outside its bounds is clamped to the nearer bound, not
  refused (decision 18), and the row names it and the bound (§5.7). An
  authority sending one value per kind of machine gets the closest each
  machine allows, rather than a refusal from some.
- The floors still hold beneath the bounds: 1m for `sync.interval`, or 10s
  with a git target, and 10s for `sync.hint_interval`. `config set` refuses a
  `_min` below its floor for the target kind, or above its `_max`, as it
  refuses a `sync.interval` below the floor (decision 6); moving
  `sync.target` off git while `sync.interval_min` is under 1m is refused, as
  it is for `sync.interval`.
- With a hint set, a tick that finds it changed lists the target at once,
  whatever `sync.interval` says, as it does today
  ([`sync.go:180`](../internal/lifecycle/ops/sync.go), #482). The hint is read
  at every tick, and the timer ticks at the shorter of `sync.interval` and
  `sync.hint_interval` in force (`TimerInterval`). So listings a hint
  triggers come at that period while whoever controls the hint's DNS name
  keeps changing it. A document's values can't make that period shorter
  than the smaller of `sync.interval_min` and `sync.hint_interval_min`; an
  operator's own faster `sync.interval` or `sync.hint_interval`, where no
  document sets it, keeps the timer, its hint reads and those listings at its
  pace (decision 24).
- Bounds constrain only what a document sets. The operator's own
  `sync.interval` may sit outside them, as their decision, made at the
  machine.

### 5.5 Applying them

Within a sync cycle, after the document is verified and decrypted, and
parsed by the same strict rules:

1. **The verdict.** `not-allowed`, if the switch is off (decision 16);
   otherwise each value clamped into its bounds and floors (decision 18).
2. **Recorded with the serial**, in `config apply`'s record step, as the
   outcome of a `release` is (RFC 0068 decision 35): installation state keeps
   what the applied document asked for. The interval in force, and whether it
   was clamped, are computed from that and the bounds and floors wherever
   they are read, so a bound changed later re-clamps at once (decision 23).
3. **The units rewritten**, after the state, when the interval in force for
   either timer changed: `refreshUnits`, as `config set sync.interval` does.
   A failure to rewrite warns and changes nothing about the cycle's outcome;
   the next tick tries again, and `doctor`'s unit check reports a unit that
   differs (decision 9).

A value has effect only where its timer reads it: `hint_interval` while
`sync.hint` is set, so never with a git target; `fleet.interval` while the
fleet timer exists. Elsewhere it is recorded and reported, not refused, since
an authority sends one document shape per kind of machine (decision 8).

Everything that reads an interval reads the one in force (decision 10): the
units, `doctor`'s silence window and row-age check, `status`, and the row.
`config get` reads the local setting, which a document never changes, and
`status` names where each interval in force came from.

### 5.6 How long they hold

The values in force are the applied document's while it is in force:

- **A newer document** replaces them; one without the section hands that
  timer back to the local settings.
- **A bound changed with `config set`**, or a target change that moves a
  floor, re-clamps them in that change, and the units are rewritten as for any
  timer setting (decision 23).
- **Turning the switch off**, changing `sync.authority` or `sync.target`, or
  turning sync off drops them at once, in the same journalled change, with
  the applied watermark where RFC 0057 decision 27 already clears it
  (decision 12).
- **At the document's expiry**, they lapse to the local settings, as a named
  release does (RFC 0068 decision 28), at the first tick past it (decision
  19).

An operator at the machine who wants their own cadence back turns the switch
off; their `sync.interval` was never changed, and is in force again.

### 5.7 Reported back

The row's `sync.interval` keeps its meaning, `SyncConfig.SyncInterval()`
([`fleet.go:226`](../internal/domain/fleet.go)): how often the machine lists
its target whatever its hint says, not the period its timer ticks at, which
with a hint is the shorter of the two. Its value is now the document's or the
machine's, whichever is in force. Beside it (decision 21):

```json
"fleet_interval": "1m0s",
"sync": {
  "interval": "2m0s",
  "hint_interval": "1m0s",
  "intervals": {
    "state": "applied",
    "names": ["sync.interval", "sync.hint_interval", "fleet.interval"],
    "clamped": [{"name": "sync.interval", "bound": "min"}],
    "at": "2026-12-03T12:04:10Z"
  },
  "…": "…"
}
```

- `fleet_interval` or `fleet_schedule`, whichever the fleet timer runs on:
  never both.
- `sync.hint_interval` while a hint is set: the interval in force.
- `sync.intervals` while the applied document carries `sync` or `fleet`:
  `state` is `applied` or `refused`, `class` is `not-allowed` when refused,
  `names` the fields the document set, and `clamped` each one held to a
  bound, by name and `min` or `max`. Never a value the authority sent, only
  the values in force above. Absent when the document said nothing, or once
  its values lapsed.

Fleet row schema 7, since 6 shipped in 0.21.0. Installation schema 27, shared
with RFC 0069 while neither is released, as one release's fields share its
bump ([`installation.go:136`](../internal/domain/installation.go) and
[`:140`](../internal/domain/installation.go)); 28 if a release ships 27
without these fields.

### 5.8 Security

What a compromised authority key could do, against what it can do today:

| | Today | With this RFC, on a machine with `sync.allow_intervals=bounded` |
|---|---|---|
| Cut a machine off from its authority | No | No: a document can't make the fetch's period longer than `sync.interval_max`, 1h by default; 1h20m is that period plus the largest random delay, a third of it. systemd's timer accuracy can add to it, and the fetch itself can be slow or fail, so it is the schedule, not when a fetch happens |
| Hide a machine from the authority | No | No: a document can't make the publish's period longer than `fleet.interval_max`, 1h by default; 1h20m is that period plus the largest random delay, as for the fetch, the schedule rather than when a row lands |
| Make a fleet hammer its bucket or repository | No | Up to every `sync.interval_min` and `fleet.interval_min`, 1m by default. Where a hint is set, a DNS read at every tick, and a listing at each tick that finds the hint changed, for as long as it keeps changing; a document's values can't make that tick's period shorter than the smaller of `sync.interval_min` and `sync.hint_interval_min`, 10s by default, while an operator's own faster setting stays theirs. Changing the hint takes its DNS name, not a document (decision 24) |
| Run a release's facts task more often | No | Up to every `fleet.interval_min`, only where the release declares `refresh: publish` |
| Hand systemd a calendar | No | No: durations only (decision 3) |
| Change the switch, the bounds, the target, the authority, the hint | No | No: all local, by RFC 0057 decision 5, unchanged |

So the new reach is the cadence, within the operator's range, and only on a
machine whose operator turned the switch on.

### 5.9 Alternatives considered

- **Making the three settings manageable through a release's `managed`
  list.** The wrong owner: a vendor would decide, per release, whether an
  authority may move a machine's timers, and nothing would bound the values.
  RFC 0057 decision 5 exists to stop exactly that.
- **Refusing a value outside the bounds.** Keeps the authority's intent
  unbent, at the cost of a refusal from every machine whose operator chose a
  narrower range than the kind's value. Clamping gets each machine as close
  as its operator allows, and the row says it was bent (decision 18).
- **One pair of bounds for every timer.** Reporting costs a bucket write,
  fetching a listing and a read, and a hint read a DNS query: their sensible
  ranges differ, which #508's first draft asked about.
- **`report_every` or a calendar for the fleet timer.** A calendar hands
  systemd an expression an authority chose; a new name in place of
  `fleet.interval` breaks "every name is the setting it stands in for".
- **An `unbounded` value, as `ungated` beside `gated`.** `ungated` lifts a
  gate with a meaning of its own; here the bounds are the only protection,
  and wide bounds are the same thing, said where the operator can see it.
- **A command the authority pushes.** RFC 0057 decision 1 (`LOCKED`): pull
  only.

## 6. Tests

- **The document:** each key, an unknown key, a value that doesn't parse,
  zero, negative, a fraction of a second, an empty section: invalid, refused
  whole.
- **The switch:** off by default; off, the sections are refused as
  `not-allowed` and the rest applies (as ruled under decision 16).
- **The bounds:** a value below `_min`, above `_max` and between; a `_min`
  below the floor for the target kind, or above `_max`, refused at
  `config set`; a target moved off git under a low `_min` refused.
- **Effect:** the sync and fleet units rendered at the interval in force, on
  systemd and launchd; `fleet.interval` and `fleet.schedule` never both
  (decision 20); a `hint_interval` without a hint, and a `fleet.interval`
  without a fleet timer, recorded and inert.
- **Lifetime:** a newer document without a section hands it back; the switch
  off, a new authority, a new target and sync off each drop them; expiry
  lapses them (as ruled under decision 19); every change rewrites the units
  once, and a failed rewrite is retried next tick.
- **Readers:** doctor's silence window and row age, `status`, and the row
  follow the interval in force; `config get` reads the local setting.
- **The row:** `fleet_interval`, `sync.hint_interval`, `sync.intervals` with
  each state, class and bound; no value the authority sent; the leak test
  covers the block.
- **An older manager:** refuses a document carrying either section, as
  `invalid`.

## 7. Docs

- `pages/docs/reference/desired-state.md`: a "Setting the intervals"
  section; "What a document can never change" restated: `sync.*` and
  `fleet.*` settings still, the two sections only with
  `sync.allow_intervals`.
- `pages/docs/reference/parameters.md`: `fleet.interval`,
  `sync.allow_intervals` and the six bounds.
- `pages/docs/reference/fleet.md`: `fleet_interval`, `sync.hint_interval`,
  `sync.intervals`.
- `pages/docs/operating/managing-from-elsewhere.md`: changing a fleet's
  cadence from the authority.
- `CHANGELOG.md`: `### Added`.

## 8. Out of scope

- **The backup, update and doctor timers.** No authority asked, and each
  belongs to the machine's own operator; a later RFC could extend the
  sections if one does.
- **`sync.hint_spread`.** It spreads a fleet's listings after a hint
  changes, and is already capped by `sync.interval`.
- **Per-group documents** (RFC 0057 decision 34): one document per
  installation already lets the authority set cadence per kind.

## 9. Risks

- **An authority that slows a fleet and forgets.** It slows to at most
  `sync.interval_max` and `fleet.interval_max`, and the values lapse with
  the document carrying them (decision 19).
- **A clamp the authority doesn't read.** The row names every clamped field;
  an authority that never reads `sync.intervals` believes its value is in
  force. Accepted: the row is how an authority learns what took, for
  releases as for this.
- **A machine whose units aren't managed** (`init --install-units=false`)
  records the values and reports them in force, while whatever schedules
  `sync now` there keeps its own cadence. Accepted, as it is for the local
  settings today.

## 10. Unresolved questions

None. Decisions 16 to 21 were `OPEN`, each with a recommendation, and were
ruled by the author 2026-12-03 as recommended: 16 as (b), 19 as (a).

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `LOCKED` | **Amends RFC 0057 decision 5 (`LOCKED`) and §5.6**, as RFC 0068 decision 1 did for `release`. A document gains `sync` (`interval`, `hint_interval`) and `fleet` (`interval`) sections, governed by the machine's local `sync.allow_intervals` rather than a release's `managed` list. Every `sync.*` and `fleet.*` setting stays forbidden in `settings`; desired-state.md's "What a document can never change" is restated to match. Reversing this withdraws document-set cadence from every machine relying on it. |
| 2 | `LOCKED` | **Held within the machine's bounds and floors.** A document's value is held between the operator's `_min` and `_max` for that field, and never below morzer's floor. A document can't make the period of a fetch longer than `sync.interval_max` or of a publish longer than `fleet.interval_max`, nor shorter than its `_min`; the bounds are on the period, and the timer's random delay of up to a third of it comes on top. Where a hint is set, the listings a changed hint triggers come at the timer's period, the shorter of the two sync intervals in force: a document's values for them are held to their `_min`s, and an operator's own faster setting keeps the timer at its pace (decision 24). The security argument (§5.8) rests on this. |
| 3 | `ASSUMED` | **Durations only.** A document never carries `fleet.schedule` or any calendar. |
| 4 | `ASSUMED` | **`fleet.interval` is a local setting, at least 1m.** With it set, the fleet timer is monotonic: `OnBootSec=2min`, `OnUnitActiveSec` at the interval, a random delay of a third of it; `StartInterval` on launchd. |
| 5 | `ASSUMED` | **Off by default, local, two values.** `sync.allow_intervals` is `off` or `bounded`, a machine setting no document changes; no `unbounded`. |
| 6 | `ASSUMED` | **One pair of bounds per field, local**, defaults 1m–1h for `sync.interval`, 10s–10m for `sync.hint_interval`, 1m–1h for `fleet.interval`. `config set` refuses a `_min` above its `_max` or below its floor for the target kind, and a target change that would leave one below it. Bounds constrain a document's values, never the operator's own settings. |
| 7 | `ASSUMED` | **Absent means local.** A document without `sync` or `fleet`, or a section without a key, leaves that interval to the machine's own setting; an empty section is invalid. |
| 8 | `ASSUMED` | **Inert where its timer doesn't read it.** `hint_interval` without `sync.hint`, so always with a git target, and `fleet.interval` without a fleet timer, are recorded and reported, not refused. |
| 9 | `ASSUMED` | **Applied as part of the cycle.** The verdict commits with the serial in `config apply`'s record step; the units are rewritten after the state when an interval in force changed. A failed rewrite warns, the next tick retries, and `doctor`'s unit check reports the difference. |
| 10 | `ASSUMED` | **One interval in force, read everywhere.** The units, `doctor`'s `sync.authority` silence window and `network.sync_repository` row age, `status` and the row read it; `config get` reads the local setting, and `status` names the source. |
| 11 | `ASSUMED` | **The journal and the attestation.** The cycle's `config apply` operation records the intervals it put in force and those it clamped, by name, and its attestation names the document as today. |
| 12 | `ASSUMED` | **Dropped with the authority.** Turning `sync.allow_intervals` off, changing `sync.authority` or `sync.target`, or turning sync off drops the document's intervals in the same journalled change, and the units are rewritten. |
| 13 | `ASSUMED` | **An older manager** refuses a document carrying either section whole, as `invalid`, by its strict parser; no negotiation. The authority sends them only to machines whose row shows a manager that reads them. |
| 14 | `ASSUMED` | **`sync now --dry-run`** reports the intervals it would put in force and what it would clamp, and changes nothing. |
| 15 | `ASSUMED` | **Phasing.** One PR after the rulings, with docs and changelog. |
| 16 | `ASSUMED` | **A document carrying `sync` or `fleet` on a machine with `sync.allow_intervals=off`.** #508 says it is refused whole "as `release` is", but `release` is refused as a section, `not-allowed`, with the rest applied (RFC 0068 §5.2, decision 14). (a) Refuse the whole document. (b) Refuse the sections as `not-allowed` and apply the rest. Recommended: (b). dotdash sends one shape per kind, and under (a) a machine whose operator didn't opt in would refuse every document, parameters and secrets included, losing its authority altogether. Was `OPEN`; ruled by the author 2026-12-03: (b), as recommended. |
| 17 | `ASSUMED` | **One switch for both timers, or a `fleet.allow_intervals` apart?** Recommended: one, `sync.allow_intervals`: it says what a synced document may set, as `sync.allow_release` does, and the bounds already separate the timers. Was `OPEN`; ruled by the author 2026-12-03: as recommended. |
| 18 | `ASSUMED` | **A value outside its bounds: clamp or refuse?** Recommended: clamp to the nearer bound, and name it and the bound in the row. An authority sends one value per kind; refusing would fail every machine whose operator chose a narrower range, and the bounds, not the refusal, are what protect the machine. Was `OPEN`; ruled by the author 2026-12-03: as recommended. |
| 19 | `ASSUMED` | **At the document's expiry.** (a) The intervals lapse to the local settings at the first tick past it, as a named release does (RFC 0068 decision 28). (b) They hold until a newer document or a local change. Recommended: (a). An authority gone quiet hands the machine back whole, and a speed-up set for an incident can't outlive the document that carried it. Was `OPEN`; ruled by the author 2026-12-03: (a), as recommended. |
| 20 | `ASSUMED` | **`fleet.interval` beside `fleet.schedule`, locally.** Recommended: one at a time; setting either while the other is set is refused, unless the same command unsets the other, so a calendar is never dropped silently. A document's `fleet.interval` stands in for whichever is set. Was `OPEN`; ruled by the author 2026-12-03: as recommended. |
| 21 | `ASSUMED` | **The row's fields and the schemas.** Recommended: `fleet_interval` or `fleet_schedule`, whichever the timer runs on; `sync.hint_interval` in force while a hint is set; `sync.intervals` with `state`, `class` (refused), `names`, `clamped` (`name`, `bound`) and `at`; never a value the authority sent. Fleet row schema 7; installation schema 27, shared with RFC 0069. Was `OPEN`; ruled by the author 2026-12-03: as recommended. |
| 22 | `ASSUMED` | **Never the hint itself.** `sync.hint`, `sync.hint_resolver` and `sync.hint_spread` stay local: the name decides what a machine listens to, the resolver where it asks. #508 asked; this answers it no. |
| 23 | `ASSUMED` | **Bounds re-clamp at once.** State keeps what the applied document asked for; the interval in force and `clamped` are computed from it and the current bounds and floors wherever they are read. A bound changed with `config set`, or a target change that moves a floor, re-clamps in that change and rewrites the units, as a timer setting does. |
| 24 | `ASSUMED` | **Listings a hint triggers come at the timer's period.** A tick that finds the hint changed lists the target, as today (#482), and the hint is read at every tick, at the shorter of `sync.interval` and `sync.hint_interval` in force. So with a hint set, listings can come every tick, plus the random delay, for as long as the hint keeps changing, and a document can't make that period shorter than the smaller of `sync.interval_min` and `sync.hint_interval_min`. Changing the hint takes its DNS name, which no document reaches. Not gated on `sync.interval_min`: that would hold every hint change back by up to the interval, which is what a hint exists to avoid. An operator who wants those listings slower raises both minimums and sets neither interval below them locally: a field no document sets runs at the operator's own setting, which the bounds never constrain, so a local `sync.interval=1m` holds the timer, its hint reads and those listings to a minute at most, since the shorter interval in force sets the period, and a document's `sync.hint_interval` can shorten it only down to `sync.hint_interval_min`. Confirmed by the author 2026-12-03. |
| 25 | `ASSUMED` | **A document that changes an interval runs an operation.** A document that changes an interval in force runs as a `config` operation, with the record step alone when nothing else changes. Its description names each interval and its source, its flags carry `intervals` and `clamped`, and its statement names the document. Added by execution and ruled by the author 2026-12-03, see logs/rfc-0070-intervals.md (unlisted, 2026-12-03T14:21:09Z, U1); accepted by the author 2026-12-03. |
| 26 | `ASSUMED` | **A document's timer change is retried until written.** It marks the units pending in state. Every non-dry-run cycle rewrites them while they are marked, and the mark clears only after a rewrite that reached the supervisor, so on a Mac a command run without root leaves it set. `doctor`'s `system.units` warns while it is set. Added by execution and ruled by the author 2026-12-03, see logs/rfc-0070-intervals.md (unlisted, 2026-12-03T14:21:09Z, U2; unlisted, 2026-12-03T17:02:15Z, the mark after a rewrite); accepted by the author 2026-12-03. |
| 27 | `ASSUMED` | **What `doctor` compares.** `system.units` reports the units marked pending after a document's timer change, not a difference in their contents, since no check reads unit contents back. Supersedes decision 9's `doctor` clause. Departed from decision 9 in execution, see logs/rfc-0070-intervals.md (decision 9, 2026-12-03T14:21:09Z); accepted by the author 2026-12-03. |
| 28 | `ASSUMED` | **A fleet timer switched between a calendar and an interval** is re-armed by the `daemon-reload` that installs it, as every rewritten timer is, and on the switch it fires once at once. Measured on systemd 261's user manager; no `try-restart`. Added by execution and ruled by the author 2026-12-03, see logs/rfc-0070-intervals.md (unlisted, 2026-12-03T14:21:09Z, U3); accepted by the author 2026-12-03. |
| 29 | `ASSUMED` | **A Mac's sync tick and its own job.** On launchd a sync tick rewrites no unit while a document's timer change waits to be written. Those wait, marked, for a command run outside the job (an operator's `sync now`, `config set`, an apply or an update), which finds each changed plist and reloads it, and `doctor` warns meanwhile. A tick with no such change waiting writes the units as it always has. Added by execution and ruled by the author 2026-12-03, see logs/rfc-0070-intervals.md (unlisted, 2026-12-03T14:21:09Z, U4; unlisted, 2026-12-03T14:21:09Z, no plist from a tick; unlisted, 2026-12-03T15:38:11Z, which supersedes both); accepted by the author 2026-12-03. |
| 30 | `ASSUMED` | **At the document's expiry.** At the first non-dry-run cycle past the applied document's expiry, its intervals are cleared from state with a warning line and no operation, and the units are rewritten. Builds decision 19 (a). Added by execution and ruled by the author 2026-12-03, see logs/rfc-0070-intervals.md (unlisted, 2026-12-03T14:21:09Z, U5); accepted by the author 2026-12-03. |
| 31 | `ASSUMED` | **Where the intervals in force are shown.** Decision 10's `status` is `sync status`. It prints an interval's source once `sync.allow_intervals` is `bounded` or a document's value is in force, and its line exactly as before otherwise, since scripts read it; its JSON carries the intervals block with every source. Added by execution and ruled by the author 2026-12-03, see logs/rfc-0070-intervals.md (unlisted, 2026-12-03T14:21:09Z, U6; unlisted, 2026-12-03T14:41:19Z, the source's line); accepted by the author 2026-12-03. |
| 32 | `ASSUMED` | **A Mac catches up a fleet job at boot.** On launchd, the start at boot catches up a fleet job on an interval whose last run is at least an interval ago, as systemd's `OnBootSec` publishes after a boot. Added by execution, see logs/rfc-0070-intervals.md (unlisted, 2026-12-03T14:52:00Z, the catch-up at boot); accepted by the author 2026-12-03. |

## 12. Phasing

One phase, one PR, now that decisions 16 to 21 are ruled: the sections, the
settings, the cycle's verdict and the units, the state and row fields, the
docs.
