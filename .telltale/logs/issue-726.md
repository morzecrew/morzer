# issue-726 · smaller cleanups of what a machine stores and sends

On branch `perf-fleet-publish-cost` from `main` at `81d15e47`, executing parts 1
and 4 of [#726](https://github.com/morzecrew/morzer/issues/726) directly. The
issue is the spec. Rows and facts are RFC 0026's and RFC 0057's; neither has a
row on removing them, nor on how their JSON is laid out, beyond RFC 0026 §3.6:
a signature covers the bytes written, never a canonical form. Parts 2 and 3,
and `fleet forget`, are not built here.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Part 1, a removed installation's row and facts

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T03:20:00Z
attempt: 1
claim: no row says what becomes of an installation's fleet row and facts when it is removed, and the docs said no command deletes them, so a rebuilt machine, which gets a new id, left its old row and facts on every target for good, read again by every `fleet ls` and manager poll. `installation remove` now deletes them once the removal succeeds, from the targets a publish would use (the git sync target alone, or the backup targets), resolved before the first step as the attestation targets are, since the secret state holding their credentials goes with the configuration. Keys go in one DeleteObjects call, the row and its `.sigs` and `.minisig` first, then the facts and theirs: a row whose signature was removed reads as a finding (RFC 0026 A11), a signature without its row as nothing. Best effort: a target that refuses, as a write-only credential may, keeps them and the removal warns, naming that there may have been none. A plan deletes nothing, and a removal that fails deletes nothing either, since the installation is still there. `fleet forget` for the authority is left to its own change
evidence: test/suite/facts_test.go:1177 — TestRemovingAnInstallationRemovesItsRowAndFacts, red on main: the row, the facts and their signatures stayed; internal/lifecycle/ops/remove.go:276 — forgetFleetRow; internal/lifecycle/ops/remove.go:245 — called once the steps succeed; .telltale/specs/0026-fleet-as-a-read-model/design.md:576 — A11
action: decided
proposal: ASSUMED — "A successful `installation remove` deletes the installation's fleet row and facts, each with its `.sigs` and `.minisig`, the row first, from the targets its publish uses, best effort: a target that refuses keeps them and the removal warns. The authority's way to remove a gone machine's objects is a separate command."
```

## Part 4, compact JSON in signed objects

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T03:35:00Z
attempt: 1
claim: nothing settles how a row, a statement or a `.sigs` file is laid out; each was written with two-space indentation, about 9 % of a row and 23 % of a statement. All three are now written compact, one line and a newline. Signatures cover the bytes as written (RFC 0026 §3.6), so nothing re-encodes them, and every reader parses them: at v0.25.0 the only `MarshalIndent` calls for these objects are these three writers, `ParseSignatureFile` decodes with a `json.Decoder` that ignores layout, rows and statements are read with `json.Unmarshal`, and no reader compares their bytes with a re-encoding. Every `.sigs` takes it, the release's and the support bundle's included, since one writer makes them all. The other files a manager keeps for itself, and `--json` output, keep their indentation
evidence: test/suite/attest_verify_test.go:505 — TestSignedObjectsAreCompactJSON, red on main: the statement was indented, and it still verifies; test/suite/fleet_test.go:928 — TestARowIsCompactJSON, red on main; internal/domain/signature_test.go:358 — TestASignatureFileIsCompact, red on main; internal/lifecycle/ops/attest.go:103, internal/lifecycle/ops/fleet_publish.go:149, internal/domain/signature.go:324 — the three writers; `git grep -n MarshalIndent v0.25.0 -- internal` — at v0.25.0 these three are the only callers for signed objects
action: decided
proposal: ASSUMED — "Rows, statements and every `.sigs` file are written as compact JSON, one line and a newline. A signature covers the bytes written, and readers parse whatever layout they are given."
```

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-12T05:30:00Z
attempt: 2
claim: merging main brought #734's readers for schema 10 rows, which read an identity object, `identity.json`, beside the row and name it by `identity_digest`. A removal that deleted the row and facts alone would leave it once a release writes it, so `installation remove` now deletes it too, after the row and facts, unsigned as the reader expects: the row's digest vouches for it. No manager writes one yet, so today the key is absent and the delete is a no-op
evidence: test/suite/facts_test.go:1177 — TestRemovingAnInstallationRemovesItsRowAndFacts now plants an identity object, red before: the removal left identity.json on the target; internal/lifecycle/ops/remove.go:277 — forgetFleetRow
action: decided
proposal: ASSUMED — "Amends the row proposed above: a successful `installation remove` deletes the row, the facts, each with its `.sigs` and `.minisig`, and then the identity object, from the targets its publish uses, best effort."
```

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-12T10:05:00Z
attempt: 3
claim: the removal sent every key in one DeleteObjects call, row first in the list, but the port says keys of one call go in no order, as S3's batch delete takes them: a target that refused the row while removing the rest left a row without its signatures, which reads as a finding (RFC 0026 A11). The row now goes alone, and its signatures, the facts with theirs and the identity object go in a second call only once it is gone. A row a target keeps stays whole
evidence: test/suite/facts_test.go:1227 — TestARowATargetWillNotDeleteKeepsItsSignatures, red before: a target that refused the row lost its `.minisig` and the facts; internal/ports/target.go:155 — DeleteObjects' contract on order; internal/lifecycle/ops/remove.go:277 — forgetFleetRow
action: decided
proposal: ASSUMED — "Amends the rows proposed above: the removal deletes the row in a call of its own, and the rest only once that succeeded."
```
