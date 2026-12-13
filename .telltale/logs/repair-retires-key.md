# repair-retires-key · a key `init --repair` replaces is retired, not forgotten

On branch `repair-retires-replaced-key` from `main` at `4ab443cc`. The author
ruled on 2026-12-11, on the question RFC 0078 P3's PR 7a left open: when
`init --repair` replaces a recorded signing key, the old key is kept in
`signing.previous_keys` as retired, with a new reason. The signing record is
RFC 0028's (decisions 5, 6, 7, 10 and 11 govern the predecessor chain, all
`LOCKED`); the machine's ML-DSA key in it is RFC 0078's (decisions 18, 32 and
45, all `ASSUMED`). This lands before the ML-DSA key signs anything, which is
RFC 0078 P3's PR 7b.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

1. `internal/domain/installation.go`: `RetiredByRepair = "repair"`, accepted
   by `RetirementReason.Valid` and named in the validation message; schema
   31's comment says the reason shares its bump.
2. `internal/domain/signing.go`: `Signing.RetireReplaced(prev, at)`, retiring
   as `repair` each key of `prev`, minisign's then ML-DSA's, that is no longer
   the current key of its suite, newest first and ahead of the existing
   predecessors.
3. `internal/lifecycle/ops/init.go`: the repair branch of the record step
   retires what it replaced, after the check for a rotation waiting for
   `--resume`, which keeps the record whole and so retires nothing.
4. `internal/lifecycle/ops/doctor.go`: the minisign checks' remedies say what
   a repair now does: a lost key is re-minted and the recorded one kept as
   retired; a key on disk that state does not name is recorded, and the
   recorded one kept.
5. Tests: domain (the reason, `RetireReplaced`), and `test/suite` for both
   suites through `init --repair`, with an attestation signed by the replaced
   key still verifying as signed by a predecessor.
6. `pages/docs/reference/installation-commands.md`, `SECURITY.md` and
   `CHANGELOG.md`.

Statements carry `previous_keys[].reason` as a plain string in every schema
(`schemas/morzer-attestation-v1.json` to `-v4.json`), and verification reads
the reason only to report it (`internal/domain/attest_verify.go`), so no
statement schema or reader changes. Predicate v5 (PR 7b) must keep the reason
a plain string, or list `repair` beside `rebuild` and `rotation`.

## The build

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-11T20:48:00Z
attempt: 1
claim: RFC 0028 names two retirement reasons, `rebuild` and `rotation`, and its repair path recorded a re-minted or found key over the recorded one, forgetting it: what the forgotten key signed stopped verifying as this installation's. The author ruled on 2026-12-11 that a key `init --repair` replaces is kept as retired with a new reason. It is `repair`. A key is replaced when the key this run records for its suite differs from the recorded one: its file was lost and a new one minted (minisign alone; a repair mints no ML-DSA key, RFC 0078 decision 45), or the file on disk is another key. A repair that records the key already recorded retires nothing, and neither does one a rotation waiting for `--resume` keeps from writing the record
evidence: internal/domain/installation.go:224 — the two reasons; internal/lifecycle/ops/init.go:1136 — a repair writes the found or minted key over the recorded one
action: decided
proposal: ASSUMED — "A key `init --repair` replaces in the signing record, of either suite, is kept as the newest entry of `signing.previous_keys` with `reason: repair` and the time, minisign's first. A repair that records the key already recorded, or that a rotation waiting for `--resume` keeps from writing, retires none."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-11T20:48:01Z
attempt: 1
claim: a manager that does not know `repair` refuses a record holding it, as an unknown reason. Schema 31, which carries the ML-DSA key, is unreleased: 0.25.0 reads 30 and refuses 31 by its schema number. So `repair` shares 31's bump, and a downgraded manager is refused by the schema and never by the reason, as decision 32 of RFC 0078 settled for the typed keys
evidence: internal/domain/installation.go:162 — schema 31's bump; internal/domain/installation.go:1559 — an unknown reason refused
action: decided
proposal: ASSUMED — "The `repair` reason shares installation schema 31's bump, unreleased when it was added; a manager before 31 refuses the record by its schema."
```

```divergence
decision: 0028 D-7
grade: LOCKED
kind: resolved
at: 2026-12-11T20:48:02Z
attempt: 1
claim: decision 7 accepts a lost signing key because old signatures stay verifiable and only new ones are lost. A repair that re-mints a lost key now keeps the recorded public key as retired, so what it signed verifies as signed by a predecessor, which decision 10 keeps distinct from the current key. Nothing recovers the private key; decision 5's rebuild path is unchanged
evidence: .telltale/specs/0028-the-machines-signing-identity/design.md:322 — decision 7; internal/domain/attest_verify.go:96 — a predecessor's signature is its own outcome
action: decided
```
