# sync-hint · #482, a DNS hint so a machine lists the sync target only when something changed

On branch `sync-hint` from `main` at `b523ba27`. Implements #482: a machine
following a desired state (RFC 0057) reads a TXT record before each sync cycle
and lists the target only when the record's set of strings changed, or when
the last listing is older than `sync.interval` (the safety poll). The
publisher changes the record after each publish; morzer never writes it and
never interprets it. It is for 0.21.0, after 0.20.0 ships. The decisions it
needs were put to the author with the plan and ruled on 2026-12-01.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-12-01

What #482 asks, less DNS over HTTPS (decision 3):

- `sync.hint` (a DNS name), `sync.hint_interval` (how often the hint is read),
  `sync.hint_spread` (default 30 s), validated and cleared like the other
  `sync.*` settings; `sync.hint_resolver` refused until the follow-up.
- With a hint set, the sync timer fires every `sync.hint_interval`. A cycle
  reads the TXT set through the system resolver, at most 8 strings of at most
  255 bytes, else unreadable, and then:
  - the set changed: waits a random delay of up to `sync.hint_spread`, then
    runs the normal cycle;
  - the set is unchanged and the last listing is younger than `sync.interval`:
    stops with no request to the target;
  - the last listing is older than `sync.interval`: runs the normal cycle, the
    safety poll.
- An unreadable hint is an unchanged one, noted with `--verbose`, and never
  fails a cycle; `doctor` warns when no hint was read for three
  `sync.interval`s.
- The fleet row: `sync.hint` (the name or empty), `sync.last_hint` (when the
  set last changed), `sync.hint_state` (`ok`, `unreadable` or `off`). No hint
  value is published.
- launchd: `StartInterval` is `sync.hint_interval` with a hint set.

| File | Change |
|---|---|
| `internal/domain` | The settings on `SyncConfig`; `sync.last_list` and the hint state beside the applied and refused serials; installation schema 26; the fleet row fields, fleet schema 6. |
| `internal/lifecycle/ops/sync.go`, `settings.go`, `doctor.go`, `fleet_publish.go` | The cycle, the settings, the check, the row. |
| A resolver port and adapter | TXT through `net.Resolver`, bounded; a fake. |
| `internal/adapters/supervisor/systemd`, `launchd` | The sync timer's period and delay from the hint interval. |
| Tests, `pages/docs`, `CHANGELOG.md` | Unit and suite tests; the sync and fleet references; `### Added`. |

### Decisions this plan needs

1. Which release. Lean: 0.21.0, after 0.20.0: installation schema 26 and
   fleet row schema 6, rather than reopening 0.20.0's prepared release and
   its Mac acceptance.
2. A design document. Lean: this plan and log, with a proposed RFC 0057 row
   recording that a DNS read is pull, rather than a new RFC.
3. DNS over HTTPS through the proxies. Lean: its own follow-up PR; the first
   cut resolves through the system resolver, and `sync.hint_resolver` is
   refused until then.
4. Where the state lives. Lean: beside sync's applied and refused serials in
   installation state, `sync.last_list` and a hash of the hint set, never the
   values.
5. The spread after a change. Lean: a sleep inside the cycle, before it takes
   the lock, so a waiting machine never holds an operator up.
6. The timer's delay with a hint set. Lean: a third of `sync.hint_interval`,
   as `sync.interval` gets today; the spread after a change is on top.

### Rulings, 2026-12-01

The author ruled "agreed with leans" on 2026-12-01, so each lean stands.

```divergence
decision: 1
grade: LOCKED
kind: resolved
at: 2026-12-01T11:59:07Z
attempt: 1
claim: RFC 0057 decision 1 locks pull only, nothing on a managed machine listening and nothing outside it acting on it; a DNS TXT read the machine makes itself is a pull, of something cheaper than a LIST, and only decides when to list
evidence: .telltale/specs/0057-desired-state-an-installation-pulls-and-applies-to-itself/design.md:812
action: decided
proposal: LOCKED — unchanged; proposed row: a hint read by the machine from DNS, which decides only when to list and carries no content, is a pull under decision 1 (#482, ruled by the author 2026-12-01)
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T11:59:07Z
attempt: 1
claim: every sync cycle starts with a recursive listing of the target, so latency equals sync.interval and a short interval is a LIST per machine per interval in the store's log
evidence: internal/lifecycle/ops/sync.go:251
action: decided
proposal: ASSUMED — a TXT hint at sync.hint, read through the system resolver every sync.hint_interval, decides whether to list: a changed set lists after a random spread of up to sync.hint_spread, an unchanged one lists only once the last listing is older than sync.interval; an unreadable hint counts as unchanged and never fails a cycle; DNS over HTTPS through the proxies is a follow-up, and sync.hint_resolver is refused until it lands
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T11:59:07Z
attempt: 1
claim: the hint adds installation state and fleet row fields, and 0.20.0 is prepared with installation schema 25 and fleet row schema 5
evidence: internal/domain/installation.go:137
action: decided
proposal: ASSUMED — for 0.21.0: installation schema 26 for the hint settings, sync.last_list and the hash of the last hint set (never its values); fleet row schema 6 for sync.hint, sync.last_hint and sync.hint_state; the spread is a sleep before the cycle takes the lock; the timer's delay is a third of sync.hint_interval
```

**Drift count: 0.**

## Building, 2026-12-01

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-01T12:03:24Z
attempt: 1
claim: the ruling stores a new sync.last_list, and every cycle that lists, or fails before it can, already records sync.last_fetch with its time, which doctor and the row read
evidence: internal/domain/sync.go:54
action: decided
proposal: ASSUMED — refines the fourth ruling: the safety poll reads the last listing from sync.last_fetch.at, and a cycle the hint stops writes nothing there; the hint's own record, sync.hint_seen, holds the digest of the set, when it last changed, and whether it was readable and since when, and is written only when one of those changes, never once a tick; the digest is committed only after a cycle that reached the target, so a change met by an unreachable target is listed again on the next tick
```

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-01T12:03:24Z
attempt: 1
claim: the sync timer's period reaches both supervisors as UnitParams.SyncInterval, and its delay is already a third of it
evidence: internal/lifecycle/ops/settings.go:1301
action: decided
proposal: ASSUMED — refines the sixth ruling: with a hint set the unit parameters carry sync.hint_interval as the timer's period, so systemd ticks every hint interval with a third of it as delay and launchd's StartInterval is the hint interval, with no change to either adapter
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T12:03:24Z
attempt: 1
claim: the rulings do not say whether an operator's own sync now waits out the spread, nor the hint settings' defaults and bounds, nor what the row says before the hint is first read
evidence: internal/domain/sync.go:83
action: decided
proposal: ASSUMED — the spread is slept only by the timer's unattended cycle, and a dry run records nothing; sync.hint is a DNS name whose labels may carry underscores, and clearing it clears sync.hint_seen; sync.hint_interval is at least 10s, 1m when unset; sync.hint_spread is at least 0, 30s when unset; the row's hint_state is off with no hint and absent until the first read
```

**Drift count: 0.**

## Built, 2026-12-01

- `SyncConfig` carries `hint`, `hint_interval`, `hint_spread` and
  `hint_seen` (the digest of the TXT set, when it changed, and whether it is
  readable and since when). `HintDigest` compares the set in any order and
  refuses more than 8 strings or one over 255 bytes. The row carries
  `sync.hint`, `last_hint` and `hint_state`, never the strings or the
  digest. Installation schema 26, with a 25 -> 26 arm converting nothing;
  fleet rows schema 6.
- `ports.HintResolver`, read through `net.DefaultResolver` bounded at 10 s
  (`internal/adapters/dnshint`), and a fake. `syncCycle` reads the hint
  before `listCycle`, the cycle as it was; `recordHint` writes only a
  changed `hint_seen`. The spread is `Deps.Sleep` on an unattended tick.
- The settings, `sync.hint_resolver` refused; the unit parameters carry
  `TimerInterval`, so neither supervisor adapter changed; `doctor`'s
  `sync.authority` warns of a hint unreadable for three intervals.
- Red first: the domain and suite tests did not compile before the types,
  the port and the fake existed. Twelve sabotage runs, each red, each file
  restored from git: the skip gate always listing, a change committed though
  the target did not answer, the safety poll ignored, an unreadable hint
  taken as a change, the bound on strings removed, an order-sensitive digest,
  the spread on an operator's run, the timer left at sync.interval, the
  doctor check removed, clearing the hint keeping what it said, the row
  without its state, and no hint state ever written.
- `go vet` (no tag, docker, podman), `go test ./...`, golangci-lint (0
  issues), runtimecheck (19, 0 runtime branches), `just docs-check` (52
  pages, 184 checks) and the changelog validator (220) pass; `schemagen`
  changed no published schema.

**Drift count: 0.**

## Review of #483, 2026-12-01

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T12:31:33Z
attempt: 2
claim: the hint's skip also stops an operator's sync now and a dry run, so an operator who repaired the target's access cannot list it until sync.interval has passed
evidence: internal/lifecycle/ops/sync.go:141
action: decided
proposal: ASSUMED — supersedes attempt 1's "an operator's sync now reads the hint too": only the timer's unattended tick reads the hint and may skip; an operator's sync now, and a dry run, always list
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T12:31:33Z
attempt: 2
claim: nothing stops sync.hint_interval from exceeding sync.interval, and with a hint the timer ticks only every hint interval, so the safety poll could wait longer than sync.interval
evidence: internal/domain/sync.go:123
action: decided
proposal: ASSUMED — with a hint the timer ticks every min(sync.hint_interval, sync.interval), so the safety poll holds whichever is set first; neither setting is refused for the other
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T12:31:33Z
attempt: 2
claim: the hint's warning is one more case inside sync.authority, and a target silent for three intervals returns first, so a failing target hides an unreadable hint
evidence: internal/lifecycle/ops/doctor.go:878
action: decided
proposal: ASSUMED — the hint is its own doctor check, sync.hint, which warns of a hint unreadable for three intervals whatever sync.authority reports; sync.authority keeps the target and expiry cases
```

**Drift count: 0.**

Built for the review of #483, each red first:

- Only the timer's unattended tick reads the hint; `sync now` and a dry run
  list (`TestAnOperatorsSyncAlwaysLists`). The hint tests now tick as the
  timer does.
- With a hint the timer ticks every min(hint interval, sync.interval)
  (`TestTheSyncTimerTicksAtTheHintIntervalWithAHint`).
- Each hint string is length-prefixed in the digest, so `["a\x00b"]` and
  `["a","b"]` differ (`TestAHintIsItsSetOfStrings`).
- `sync.hint` is its own doctor check, and warns beside a silent target
  (`TestDoctorWarnsOfAHintUnreadableForThreeIntervals`).
- The adapter takes its resolver; its test dials nothing and proves the bound
  in 0.1 s, and went red (10 s) with the bound removed.

**Drift count: 0.**

## Review of #483, round 2, 2026-12-01

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-01T17:45:07Z
attempt: 3
claim: the timer's sync now --unattended used the flag only to treat a held lock as a skip and never told the cycle, so the hint was never read on the timer; and Options.Unattended, the obvious carrier, also makes an applied document's render refuse a file it does not own
evidence: internal/cli/sync.go:37
action: decided
proposal: ASSUMED — SyncOptions gains Tick, set by sync now --unattended, and only a Tick reads sync.hint; Options.Unattended is left as it was, so applying a document behaves as before (written right after the code, in the same uncommitted change)
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T17:45:07Z
attempt: 3
claim: the plan, from #482, has the fleet row carry sync.hint, the name; RFC 0057 and fleet.md keep host names off the row, and the proxy's address is withheld for that reason (#472)
evidence: internal/domain/fleet.go:173
action: decided
proposal: ASSUMED — ruled by the author 2026-12-01: the row drops the hint's DNS name and keeps hint_state and last_hint only; departs from the plan's "sync.hint (the name, or empty)"
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T17:45:07Z
attempt: 3
claim: sync.hint_spread takes any duration, the largest wraps negative when one is added before rand.N, and a spread above sync.interval delays the safety poll by more than an interval
evidence: internal/domain/sync.go:114
action: decided
proposal: ASSUMED — the effective spread is the smaller of sync.hint_spread and sync.interval, with no refusal, as the timer's interval is the smaller of two (attempt 2); a zero spread sleeps not at all, and nothing adds to it
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T17:45:07Z
attempt: 3
claim: a single-label sync.hint is relative, so the resolver appends its search domains and a machine may read a name the operator never meant
evidence: internal/domain/sync.go:154
action: decided
proposal: ASSUMED — refines attempt 1's name rule: sync.hint must have at least two labels, a trailing dot allowed
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T17:45:07Z
attempt: 3
claim: the safety listing can run up to the timer's own random delay, a third of its interval, past sync.interval, as every sync tick already does
evidence: internal/domain/sync.go:124
action: decided
proposal: ASSUMED — left as it is and documented: the same bound the sync timer has always had
```

Corrections to earlier entries, which stay as written:

- The attempt-2 entry for the hint's doctor warning is `drift`, not
  `spec-gap`: the plan specified "doctor warns when no hint has been read for
  more than three intervals", and it was built behind sync.authority's earlier
  returns, otherwise than specified.
- The two attempt-1 `discovery` entries, on `sync.last_fetch` and on the sync
  timer's period, are `spec-gap`: both relied on code that existed before this
  work, so both could have been known when the plan was written.


```divergence
decision: unlisted
grade: UNLISTED
class: drift
at: 2026-12-01T17:45:24Z
attempt: 3
claim: correction of attempt 2's spec-gap: the plan specified that doctor warns when no hint was read for three intervals, and the warning was built behind sync.authority's earlier returns, so a silent target hid it — built otherwise than specified
evidence: internal/lifecycle/ops/doctor.go:901
action: decided
proposal: ASSUMED — unchanged from attempt 2: sync.hint is its own check
```

**Drift count: 1.**

Built for round 2 of #483, each red first:

- The timer's `sync now --unattended` sets `SyncOptions.Tick`, which alone
  reads the hint (`TestTheTimersTickReadsTheHint`, through the CLI command:
  before, the tick skipped the hint and listed).
- The row drops the hint's name (`TestARowSaysHowOftenItsMachinePublishesAndFetches`).
- The spread is capped at sync.interval and no longer adds one before
  `rand.N` (`TestTheLargestSpreadWaitsNoLongerThanTheInterval` panicked).
- A failed hint write warns and fails no cycle, and writes only over what the
  cycle read (`TestAHintThatCannotBeRecordedFailsNoCompletedSync`,
  `TestAnOlderCycleDoesNotOverwriteANewerHint`).
- Installation.Validate checks the hint's values; the digest is a set; a
  single-label name is refused; the doctor check names sync off and a briefly
  unreadable hint; the bound's test allows 1 s and needs a timeout; the fake
  keeps its own copy.

**Drift count: 1.**

## Correction, round 4, 2026-12-01

The attempt-3 entry on how the timer's tick reaches the hint is classed
`discovery`. It rests on `sync now --unattended`'s lock handling and on what
`Options.Unattended` does to a render, both in the code before this work, so
it could have been known: it is `spec-gap`, like the attempt-1 corrections
above. The drift count is unchanged.

**Drift count: 1.**
