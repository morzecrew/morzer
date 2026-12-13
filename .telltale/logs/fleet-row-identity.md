# fleet-row-identity · a row's keys in an object of their own, and a heartbeat

On branch `feat-fleet-row-identity-heartbeat` from `main` at `81d15e47`,
executing [#722](https://github.com/morzecrew/morzer/issues/722) and
[#723](https://github.com/morzecrew/morzer/issues/723) directly; the author
accepted both issues as the spec (2026-12-12). Fleet rows are RFC 0026's, their
schema gate is #551's, and the schema 9 fields and sets are RFC 0078's
(decisions 47, 48, 58, 88–93). RFC 0076 decision 2 (`LOCKED`) orders every new
form of a row: its readers ship in a release before its writers.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

The gate first. `git show v0.25.0:internal/domain/fleet.go:61` is
`FleetReadSchema = 9`, with `signing_keys` inline (`:135`): released 0.25.0
managers read schema 9 rows as they are, so moving the keys out of a schema 9
row would hand them a row with no `age_recipient` to encrypt to. The identity
object and the heartbeat are therefore schema 10. Under RFC 0076 decision 2 a
schema 10 writer that lands with its reader is a defect, so this change is the
reader half, as 0.25 was schema 9's: this manager reads schema 10 and states it
in the documents it publishes, and writes 9 as before. The writers (the
identity object, `identity_digest`, `fleet.heartbeat` and the publish that
skips an unchanged row) follow in the release after this one ships.

Files, one line each:

- `internal/domain/fleet.go`: `FleetReadSchema` 10; the row's `identity_digest`
  and `heartbeat`, bounded; `FleetIdentity`, its key and its digest; a row
  stating a heartbeat is stale only past the heartbeat too.
- `internal/lifecycle/ops/fleet_list.go`: the listing leaves the identity
  object and its signatures out, as it does facts; `fleetRowAt` reads the
  identity a row names, checks it against the row's digest and fills the row's
  keys from it. `state publish`, `state facts` and the roster checks read rows
  through it, so all of them get the keys.
- `schemas/`, `pages/docs/`: the row schema and what a target holds.
- `test/suite/`: a schema 10 row with its identity, with the identity missing,
  changed, or of a newer schema, and a heartbeat row against the threshold.

Decisions the plan needs that the issues do not settle, each an entry below:
how a reader trusts the identity (through the row's digest), what a reader does
when it cannot (the row is a problem), and how a heartbeat meets a reader's
staleness threshold (the larger of the two). None is load-bearing past this
reader: the writer half can still sign the identity on its own.

## The build

```divergence
decision: RFC 0076 decision 2
grade: LOCKED
kind: resolved
at: 2026-12-12T14:05:00Z
attempt: 1
claim: touched the fleet row's schema; this change reads schema 10 and states it, and writes nothing of it: FleetSchemaVersion stays 9, so no machine writes an identity object, an identity_digest or a heartbeat until a release after this one, when every manager an authority states 10 for reads them
evidence: `git show v0.25.0:internal/domain/fleet.go | sed -n 61p` — `FleetReadSchema = 9`, so 0.25.0 reads schema 9 rows with their keys inline; internal/domain/fleet.go:66 — FleetReadSchema 10, FleetSchemaVersion unchanged
action: decided
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:10:00Z
attempt: 1
claim: #722 has the identity object written "plus its signatures" and says readers verify it against the row's digest, without saying which a reader needs. A reader reads the identity only through a row, and the row's signature (against the roster's key, RFC 0026 decision 6b) covers the digest, so the digest alone authenticates the identity as far as the row is authenticated, and a signature of its own adds nothing a reader checks
evidence: internal/lifecycle/ops/fleet_list.go:631 — fleetRowAt, the one place a row is read, the roster's verdict before the row is parsed
action: decided
proposal: ASSUMED — "A reader trusts a row's identity object as far as it trusts the row: the identity's sha256 must be the row's `identity_digest`, and nothing else about it is checked. Signatures beside the identity are the writer's choice; no reader requires them."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:12:00Z
attempt: 1
claim: neither issue says what a reader does with a row whose identity it cannot read or whose digest does not match, nor with inline keys beside an identity_digest. The facts beside a row are the nearest rule (RFC 0057 decision 28: used only when it is the digest), and a row without its keys cannot be encrypted to
evidence: internal/lifecycle/ops/state.go:766 — facts used only when their digest matches; internal/lifecycle/ops/state.go:227 — `state publish` refuses a row with no age recipient
action: decided
proposal: ASSUMED — "A row that names an identity is read with it or not at all: an identity missing, unreadable, of a newer schema, or not the row's digest makes the row a problem, as a forged row is. A row's keys come from its identity whenever it names one, and keys inline beside it are not read."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:15:00Z
attempt: 1
claim: #723 has readers judge staleness by published_at plus the heartbeat rather than by the interval, but no reader here judges by the interval: `fleet ls` and `state facts` call a row stale past a threshold the reader picks, a day by default. A heartbeat longer than that threshold would mark a healthy machine stale between heartbeats; a shorter one changes nothing
evidence: internal/lifecycle/ops/fleet_list.go:307 — the reader's threshold, DefaultFleetStaleAfter; `git show 81d15e47:internal/domain/fleet.go | sed -n 1056,1058p` — Stale, age against that threshold alone
action: decided
proposal: ASSUMED — "A row that states a heartbeat is stale only once it is older than both the reader's threshold and the heartbeat. A heartbeat that does not parse as a duration of at least `MinFleetInterval` is not read."
```
