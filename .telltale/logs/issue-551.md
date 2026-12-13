# issue-551 · A machine writes its fleet row in the schema its authority reads

On branch `fix-fleet-row-schema` from `main` at `4bac2381`, executing
[#551](https://github.com/morzecrew/morzer/issues/551) directly, with no RFC,
as the user asked. The issue is the spec. Its explicit points are held as if
`LOCKED`: the authority states the newest fleet row schema it reads, one
field beside `issued_at` and `serial`; stating nothing is treated as today;
the machine writes the stated schema when the row needs nothing newer, else
its newest and says why in `sync status` and `doctor`; `state publish` then
stops refusing the machine on schema; each bump records which fields need it;
the reader's whole-row refusal (RFC 0026 §3.4, `FleetRow.Validate`) stays.
Every gap below is decided as its lean, as the user asked ("decide every gap
the issue leaves as its most reasonable lean"), so the readiness gate's
count does not stop the build; each owes a row back.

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

## Plan, 2026-12-05

| File | Change | Rows |
|---|---|---|
| `internal/domain/fleet.go` | The per-schema field table (schema 7's three fields, each saying whether it needs 7), `FleetRow.InSchema`, `FleetRowSchema` and its `Describe`; `NewFleetRow` writes the schema the applied document states; `Validate` keeps its rule through `ValidateUpTo`. The `FleetSchemaVersion` comment points at the table. No fleet schema bump. | U1, U4, U5, U6, U9 |
| `internal/domain/sync.go` | `SyncDocument.FleetSchema`, and `SyncConfig.AuthorityFleetSchema()`: the applied document's statement while its key is the pinned authority's. | U7 |
| `internal/domain/installation.go`, `internal/infra/state/state.go`, `schemas/` | Installation schema 28 for `sync.applied.fleet_schema`; the migration case converts nothing. | U7 |
| `internal/lifecycle/ops/change_document.go` | `fleet_schema` is an envelope key, optional, a positive whole number; a body carrying it is refused as now. | U2 |
| `internal/lifecycle/ops/state.go` | `state publish` stamps `fleet_schema` into the envelope only for a row whose `manager_version` is later than 0.22.0; the report carries it. | U1, U3, U11 |
| `internal/lifecycle/ops/sync.go` | The cycle records the statement with the applied serial; `sync status` gains `fleet_row`. | U7, U8 |
| `internal/lifecycle/ops/doctor.go` | `sync.fleet-schema`: OK, or a warning naming the fields that need a newer schema. | U8 |
| `internal/lifecycle/ops/ops.go`, `fleet_list.go` | `Deps.FleetSchema`, the newest schema this manager reads and states, zero being `domain.FleetSchemaVersion`; every row reader validates against it. | U10 |
| `internal/ui/views/sync.go` | A `fleet row:` line, only when a document stated a schema. | U8 |
| Tests | `test/suite/fleet_schema_test.go`: the dotdash case red first, then the row that needs the newer schema, and the authority that states nothing; units beside the parser, the table and the gate. | — |
| Docs | `reference/fleet.md`, `reference/desired-state.md`, `operating/managing-from-elsewhere.md`, `operating/upgrading-the-manager.md`. | U15 |
| `CHANGELOG.md` | `### Changed` under Unreleased, with the installation schema note. | U7 |

### Findings while reading

- **An older manager refuses a document carrying the new field.** The
  envelope is walked by a strict parser: a top-level key that is not an
  envelope key or a section is refused as "not a section of a change
  document" (`internal/lifecycle/ops/change_document.go:205`), which the
  cycle records as `invalid`. The trusted comment is read as exactly five
  fields (`internal/domain/sync.go:660`), so the comment cannot carry it
  either. RFC 0070 decision 13 sent its sections only to rows of schema 7
  (`internal/lifecycle/ops/state.go:206`); RFC 0068 decision 36 named a
  release only to machines whose row shows 0.21.0 or later. U1 follows 0068.
- Rows are decoded with `json.Unmarshal`
  (`internal/lifecycle/ops/fleet_list.go:670`), then refused whole above the
  reader's schema (`internal/domain/fleet.go:695`). Nothing changes there.
- Every statement that can ever be made is at least 7: only a manager with
  this change states one, and its schema is 7 or later. So a machine never
  needs to write below 7. Writing 6 (N-1) is what exercises the mechanism
  while N is 7.
- The intervals gate stays sound with downgraded rows: a row is written at
  min(stated, own) when nothing needs more, and an authority that gates on
  schema f knows f, so it states at least f. `row.Schema >= f` holds exactly
  when the machine's own schema does.
- No `LOCKED` row is contradicted (close-outs below). RFC 0026 decision 8
  ("no new state") was amended by RFC 0057 decision 12 for the sync block;
  the statement is sync state the cycle records with the applied serial, as
  it records the serial and expiry, and the publisher records nothing.

### Decided as leans

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-05T15:11:14Z
attempt: 1
claim: The issue puts the field in each document, and a manager on 0.22.0 or before refuses an unknown envelope key, so every document from an updated authority would be refused by its older machines. Decided: `state publish` stamps it only into a document for a machine whose verified row shows a manager_version later than 0.22.0, the last release whose parser refuses it, as RFC 0068 decision 36 gates a named release on the row's version. A version that does not parse, such as a dev build's 0.0.0, gets none, and that machine writes its newest, as today. Rejected: bumping the fleet schema to 8 and gating on it as RFC 0070 did, which makes every 0.22 authority refuse the rows of machines on this release, the harm the issue removes, once more.
evidence: internal/lifecycle/ops/change_document.go:205
action: decided
proposal: ASSUMED — `state publish` states the schema only to a machine whose row shows a manager later than 0.22.0; an older one, or one whose version does not parse, gets a document without it
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-05T15:11:14Z
attempt: 1
claim: The issue names no key. Decided: `fleet_schema`, a positive whole number in its decimal form, written after `expires_at`; optional, so a document without it parses as today; an envelope key, so a change document or a `state publish` body carrying it is refused as now.
evidence: internal/lifecycle/ops/change_document.go:112
action: decided
proposal: ASSUMED — the envelope's optional `fleet_schema` is the newest fleet row schema the publishing manager reads
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-05T15:11:14Z
attempt: 1
claim: The value an authority states is its own newest, FleetSchemaVersion, never a flag: the issue says the newest it reads, and no operator choice was asked for.
evidence: internal/domain/fleet.go:44
action: decided
proposal: ASSUMED — the value is the publishing manager's FleetSchemaVersion; there is no flag
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-05T15:11:14Z
attempt: 1
claim: How far back a machine writes. Decided: any schema from 6 to its own, 6 being N-1 when this lands; the table starts with schema 7's fields and every bump adds its entry, which a test requires for each schema from 7 to FleetSchemaVersion. A statement below 6 is treated as a row that needs a newer schema: its newest, and the reason says this manager writes none older than 6. Every real statement is 7 or later, so 6 is the floor that keeps the mechanism exercised today.
evidence: internal/domain/fleet.go:27-44
action: decided
proposal: ASSUMED — a machine writes any fleet schema from 6 to its own; the table in internal/domain/fleet.go records each bump's fields from 7 on
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-05T15:11:14Z
attempt: 1
claim: Which of schema 7's fields need it. Decided: `fleet_interval` and `sync.intervals` need 7: the first reports a timer on an interval, which no schema 6 field can say, and left out the row would claim no cadence (#473); the second reports a document's `sync` and `fleet` sections. `sync.hint_interval` does not: it reports `sync.hint_interval`, which a schema 6 manager had (#482) and never reported, so a schema 6 row leaves it out as that manager did. A document's hint_interval in force sets `sync.intervals`, which needs 7 anyway.
evidence: internal/domain/fleet.go:500-515
action: decided
proposal: ASSUMED — schema 7 is needed for fleet_interval and sync.intervals; sync.hint_interval is left out of an older row
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-05T15:11:14Z
attempt: 1
claim: The issue says to write the newest schema when something newer is needed, and names one field. Decided: the newest, as the issue says, never the oldest schema that holds the fields; the reason names every field that needs a schema above the stated one, each with its schema.
evidence: internal/domain/fleet.go:487
action: decided
proposal: ASSUMED — a row that needs a newer schema is written in the newest, and the reason lists each field with the schema it needs
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-05T15:11:14Z
attempt: 1
claim: Where the statement is kept, and for how long. Decided: `sync.applied.fleet_schema`, recorded with the applied serial in the cycle's record step, and read only while the applied document's key id is the pinned authority's, as IntervalsInForce reads its record. A refused document's statement is not kept. It does not lapse at the document's expiry: lapsing would write the newest schema, which the authority cannot read, so it could not publish the next document. It is installation state, so the installation schema goes to 28, as every field added to it has (installation.go, "for the write path, as every field added to the state has been"), and a 0.22 manager refuses a machine this release has written.
evidence: internal/domain/installation.go:118
action: decided
proposal: ASSUMED — the applied document's fleet_schema is kept in state until a newer document or a new authority replaces it, never lapsing at expiry; installation schema 28
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-05T15:11:14Z
attempt: 1
claim: The issue gives the words and not the surfaces. Decided: `sync status` prints a `fleet row:` line only when a document stated a schema, so its output is unchanged otherwise, as RFC 0070 decision 31 kept its lines for scripts; its JSON gains `fleet_row` with `authority`, `written` and `needs`. `doctor` gains `sync.fleet-schema`: OK when nothing is stated or the row is in a schema the authority reads, a warning naming each field and its schema otherwise, whose remedy is to update the authority's manager.
evidence: internal/ui/views/sync.go:25-61
action: decided
proposal: ASSUMED — sync status's fleet row line and fleet_row JSON, and doctor's sync.fleet-schema check, report the schema written and what needs a newer one
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-05T15:11:14Z
attempt: 1
claim: `sync status` reads only the installation, and building the full row would ask the runtime. Decided: the diagnostics judge the row built from the installation alone; publish judges the full row. They agree while every field that needs a schema is built from the installation, which holds for schema 7, and the table says so for the next bump.
evidence: internal/lifecycle/ops/sync.go:945-959
action: decided
proposal: ASSUMED — a field that needs its schema is one built from the installation, so sync status and doctor report what publish writes
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-05T15:11:14Z
attempt: 1
claim: The dotdash case cannot be reproduced in one process: authority and machine share FleetSchemaVersion. Decided: `Deps.FleetSchema`, the newest schema this manager reads and states, zero being FleetSchemaVersion through an accessor; only a test sets it, to stand in for an authority on an older release. The writer does not read it.
evidence: test/suite/state_test.go:35-52
action: decided
proposal: ASSUMED — Deps.FleetSchema stands in for an older authority in tests; production leaves it zero
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-05T15:11:14Z
attempt: 1
claim: The authority cannot see whether it stated a schema. Decided: `state publish --json` carries `fleet_schema` when it did; the printed line is unchanged.
evidence: internal/lifecycle/ops/state.go:75-101
action: decided
proposal: ASSUMED — state publish's report carries the fleet_schema it stated
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-05T15:11:14Z
attempt: 1
claim: What the statement cannot reach. A machine records it only by applying a document that carries it, while running a manager that reads it. A machine that crosses a fleet schema bump before applying one from an authority on this release writes its newest, as today, and the authority cannot publish to it until it updates: no in-document statement reaches a machine whose row it cannot read. Decided: the docs keep the order as advice with this one condition, update the authority and let it publish to the machine once before the machine moves past it.
evidence: internal/lifecycle/ops/state.go:195
action: decided
proposal: ASSUMED — a machine writes the authority's schema once it has applied a document from an authority on this release while itself on it or later; until then, as today
```

### Close-outs

```divergence
decision: RFC 0026 decision 4
grade: LOCKED
kind: resolved
at: 2026-12-05T15:11:14Z
attempt: 1
claim: touched the reader; a row of a newer schema than the reader's is still refused whole and displayed carrying that problem, against FleetSchemaVersion in production
evidence: internal/domain/fleet.go:690-700
action: decided
```

```divergence
decision: RFC 0026 decision 6a
grade: LOCKED
kind: resolved
at: 2026-12-05T15:11:14Z
attempt: 1
claim: touched what is signed; the row is written in the stated schema before it is serialised, and the signature is over those bytes as published
evidence: internal/lifecycle/ops/fleet_publish.go:148-176
action: decided
```

```divergence
decision: RFC 0026 decision 8
grade: LOCKED
kind: resolved
at: 2026-12-05T15:11:14Z
attempt: 1
claim: touched the row's inputs; as amended by RFC 0057 decision 12, the row is derived from sync state the cycle records, and the publisher records nothing; the statement is recorded with the applied serial and the payload gains no field
evidence: .telltale/specs/0057-desired-state-an-installation-pulls-and-applies-to-itself/design.md:823
action: decided
```

```divergence
decision: RFC 0057 decision 3
grade: LOCKED
kind: resolved
at: 2026-12-05T15:11:14Z
attempt: 1
claim: touched the envelope; the statement is read only from a document whose signature verified and which then decrypted and parsed
evidence: internal/lifecycle/ops/sync.go:509-592
action: decided
```

```divergence
decision: RFC 0057 decision 5
grade: LOCKED
kind: resolved
at: 2026-12-05T15:11:14Z
attempt: 1
claim: touched what a document can do; fleet_schema changes no setting, only which schema the machine writes its own row in, and at worst leaves out a field that does not need its schema
evidence: .telltale/specs/0057-desired-state-an-installation-pulls-and-applies-to-itself/design.md:816
action: decided
```

```divergence
decision: RFC 0070 decision 13
grade: ASSUMED
kind: resolved
at: 2026-12-05T15:11:14Z
attempt: 1
claim: touched the row schema the intervals gate reads; a downgraded row is at least the stated schema, so the gate still sends the sections only to a manager that reads them
evidence: internal/lifecycle/ops/state.go:206
action: decided
```

## Building, 2026-12-05

**Red first.** With only `Deps.FleetSchema` and `ValidateUpTo` in place,
`TestAMachineWritesItsRowInTheSchemaItsAuthorityReads` fails where the issue
says it does. The authority, reading up to schema 6, reads the machine's row
after the cycle as `it was written by a newer manager (schema 7, this manager
reads 6)`, and its next `state publish` refuses: `the row of demo
inst_01TESTINSTALLATION does not verify against the roster's key: it was
written by a newer manager (schema 7, this manager reads 6)`. Green once the
statement is stamped, recorded and written.

- `go run ./tools/schemagen` changes nothing: the installation's JSON Schema
  does not describe `sync`, so `schemas/` stays as it is. The plan listed it
  as a place to look, not a change.
- `TestEverySupportedSchemaMigratesForwardAndTerminates` covers the 27 -> 28
  case without a test of its own.

**Sabotage, on 07148b50.** 34 mutants over the new branches, each built and
vetted before its tests ran; none failed to compile. 33 killed. The one
survivor, `schema >= r.Schema` weakened to `>` in `InSchema`, is equivalent:
at an equal schema the loop runs no step and the row comes back with the same
fields and schema. Two kills were rechecked with port 18080 free, after
another lane held it during the sweep and a suite test failed at the ports
preflight instead: `if readsFleetSchema(...)` forced true is killed by
`TestAMachineWhoseAuthorityStatesNothingWritesItsNewest`, and `Validate`
reading one schema further by `TestARowFromANewerManagerIsRefusedWhole`.

## Review, 2026-12-05

Two findings on the PR changed what U2 and U8 decided, both inside the
decisions as written:

- U2's key is bounded. The envelope parsed `fleet_schema` as an int64 and
  converted it to int unbounded. Every build is 64-bit, as `GOARCH=386 go
  vet ./internal/lifecycle/ops/` failing at internal/domain/secret.go:404
  shows, so nothing was cut. A value past math.MaxInt32 is now refused,
  as past any schema (57b12972).
- U8's `fleet row:` line keeps the schema, and each field that needs a
  newer one moves to a line under it. The console's panel is 60 cells at
  its narrowest (internal/ui/tty/console.go:80) and cut the reason off
  (0004dfdd). `doctor` keeps the one-line form.
