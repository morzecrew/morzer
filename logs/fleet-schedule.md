# fleet-schedule · #470, a fleet.schedule setting and the row saying how often a machine syncs and publishes

On branch `fleet-schedule` from `main` at `66d8e202`. Fixes #470: the fleet
timer is fixed at hourly (`DefaultFleetSchedule`,
`internal/adapters/supervisor/systemd/systemd.go:935`) with no setting to
change it, and the fleet row says neither how often the machine fetches
desired state nor how often it publishes. No RFC governs it; the decisions it
needs were put to the author with the plan and ruled on 2026-11-30.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-11-30

| File | Change |
|---|---|
| `internal/domain/installation.go` | `Policy.FleetSchedule` (`fleet_schedule`) and `ValidateFleetSchedule`, as `doctor.schedule` has. |
| `internal/lifecycle/ops/settings.go` | The `fleet.schedule` setting, validated with `checkSchedule` and cleared to the hourly default; the unit parameters carry `FleetSchedule`, and a change rewrites the fleet timer as a `doctor.schedule` change rewrites the doctor's. |
| `internal/domain/fleet.go` | `FleetSync.Interval`, the effective `sync.interval` as a Go duration string, present whenever `sync` is; `FleetRow.FleetSchedule`, the effective expression as written to the timer, default included. |
| `internal/lifecycle/ops/fleet_publish.go` | Fill both. |
| Tests, `pages/docs/reference/fleet.md`, the settings reference | The setting, the timer on systemd and launchd, both fields in a published row; the docs. |
| `CHANGELOG.md` | `### Added`. |

### Decisions this plan needs

1. A plan here, or an RFC. Lean: this plan, one PR; it adds one setting and
   two read-only row fields along patterns that exist.
2. The fleet row's schema. RFC 0066's build moves it to 5 for
   `sync.last_fetch.proxy`. Lean: both land in the same release, so they share
   5 rather than bumping twice; whichever merges second adds its fields under
   5 and extends its comment.
3. The installation schema. `fleet_schedule` is a new state field, and RFC
   0066 takes 25. Lean: share 25 the same way, both being unreleased.
4. `fleet_schedule` when unset. Lean: the effective expression always,
   default included, so absence never reads as unknown; on a Mac the same
   expression, which launchd converts.

### Rulings, 2026-11-30

The author ruled "record leans" on 2026-11-30, so each lean stands.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-11-30T16:39:11Z
attempt: 1
claim: #470 adds a field to the fleet row, which refuses a schema it does not know, while RFC 0066's unreleased build moves the row to schema 5 for another field
evidence: internal/domain/fleet.go:39
action: decided
proposal: ASSUMED — the fleet row fields #470 adds share schema 5 with RFC 0066's, both being unreleased; whichever merges second adds its fields under 5 and extends the schema comment rather than bumping again
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-11-30T16:39:11Z
attempt: 1
claim: fleet_schedule is a new installation state field, and RFC 0066's unreleased build takes installation schema 25
evidence: internal/domain/installation.go:133
action: decided
proposal: ASSUMED — policy.fleet_schedule shares installation schema 25 with RFC 0066's fields, both being unreleased; whichever merges second adds to 25's migration arm rather than bumping again
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-11-30T16:39:11Z
attempt: 1
claim: #470 puts the effective fleet schedule in the row and does not say what the row holds when the operator set none
evidence: internal/adapters/supervisor/systemd/systemd.go:935
action: decided
proposal: ASSUMED — the row's fleet_schedule is always the effective expression, the hourly default included, and the same expression on a Mac, where launchd converts it
```

**Drift count: 0.**

## Built, 2026-11-30

- `Policy.FleetSchedule` (`fleet_schedule`), `ValidateFleetSchedule`, and
  `domain.DefaultFleetSchedule` with `Policy.EffectiveFleetSchedule`; the
  systemd adapter's `DefaultFleetSchedule` is now the domain's, so the row and
  the timer cannot disagree about the default.
- The `fleet.schedule` setting, validated and checked as `doctor.schedule` is,
  cleared to the hourly default; the unit parameters carry it, so the timer
  is rewritten by the same reconciliation every setting change runs. launchd
  already converted `FleetSchedule`.
- The row: `fleet_schedule`, always the effective expression, and
  `sync.interval`, the effective `sync.interval` as a Go duration, both
  bounded. `FleetSchemaVersion` 5 and `InstallationSchemaVersion` 25, with the
  24 → 25 arm converting nothing.
- Red first: the row test, the unit-params test and the setting's suite test
  did not compile before the fields existed;
  `TestASchemaTwentyFourInstallationPublishesHourly` and
  `TestEverySupportedSchemaMigratesForwardAndTerminates` failed with the
  migration arm taken out. `TestARowReportsSyncWithoutTheRefusalsText` pinned
  schema 4; it now reads the constant and asserts the interval.
- Seven sabotage runs, each red, each file restored: the default dropped from
  the row, the interval dropped, the unit parameter dropped (two tests), the
  drift comparison dropped, a clear that clears nothing, and both validation
  points removed together. The last stayed green at first, because the
  systemd adapter's own render guard still refused the newline; the test now
  also asserts a refused value leaves the stored schedule as it was, and goes
  red.
- `go vet`, `go test ./...`, golangci-lint (0 issues), `just docs-check`
  (52 pages, 184 checks) and the changelog validator (220) pass.

**Drift count: 0.**

## Review of #473, 2026-11-30

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-11-30T17:44:29Z
attempt: 2
claim: the ruling has the row always carry the effective fleet schedule, and with no configured backup target no fleet timer is installed, so a row published by hand would claim a cadence that never runs
evidence: internal/lifecycle/ops/settings.go:1262
action: decided
proposal: ASSUMED — refines the third ruling: the row carries fleet_schedule only while the fleet timer is installed, that is while a backup target is configured; absent then means the row is published only by hand
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-11-30T17:44:29Z
attempt: 2
claim: the row reports sync.interval as parsed, and both timer back ends run it in whole seconds, so 1m500ms runs every 60 seconds while the row says 1m500ms
evidence: internal/adapters/supervisor/systemd/systemd.go:852-857
action: decided
proposal: ASSUMED — the row's sync.interval is the interval the timer runs, truncated to whole seconds as both back ends render it
```

**Drift count: 0.**
