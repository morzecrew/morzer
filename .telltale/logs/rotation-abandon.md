# rotation-abandon · ending a signing-key rotation that cannot finish

On branch `rotate-signing-key-abandon` from `main` at `4ab443cc`. The author
ruled on 2026-12-11 that a rotation which stopped after recording its new keys,
and then lost a staged key file, must have a way to be abandoned: #698 left it
stopped for good (`.telltale/specs/0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations/logs/rfc-0078.md`, "PR 7a, review of 7a479de", the entry at
2026-12-11T19:09:33Z). The rotation is RFC 0028 P2's and RFC 0078 P3's;
RFC 0078 decision 18 (`ASSUMED`, one rotation with one undo) and decision 45
(`ASSUMED`, the signing record changes only through the journaled, attested
rotation) govern it. RFC 0028 decision 7 (`LOCKED`, a lost signing key is not
recoverable) bounds it: abandoning recovers no lost key, it only ends the
rotation with the record naming the keys in place.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

1. `internal/lifecycle/ops/rotate_abandon.go`: `AbandonRotation`, run as a
   `rotate-signing-key` operation of its own with one step that puts the
   record back to the keys in place, discards the staged keys and closes the
   stopped record; `AbandonReport` for `--json`.
2. `internal/lifecycle/ops/rotate.go`: a `--resume` that finds a failed
   abandonment is told to run `--abandon` again; the hints for a stopped
   rotation name `--abandon` beside `--resume`.
3. `internal/lifecycle/ops/doctor.go`, `internal/lifecycle/preflight/preflight.go`:
   the same hints.
4. `internal/cli/installation.go`: `--abandon` on `installation
   rotate-signing-key`, refused with `--resume`.
5. `test/suite/signing_rotation_abandon_test.go`: the cases below.
6. `pages/docs/reference/installation-commands.md`, `CHANGELOG.md`.

Decisions the plan needs that the spec does not settle: how the journal records
an abandonment (entry 1) and what the record says afterwards for each key
(entry 2). Two, so the spec is ready to execute.

## The build

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-11T20:38:00Z
attempt: 1
claim: a rotation whose recorded successor's staged file is gone cannot be resumed, and until now nothing ended it. `--abandon` ends it as a `rotate-signing-key` operation of its own, journaled with `abandons: <id>`. `--resume` and the guards on a fresh rotation and on `init --repair` take the newest record of the type, so the abandonment, once it succeeds, is what they find, and none of them sees a rotation waiting. The stopped record is appended again with `abandoned_by: <id>`, and as failed when a killed process left it running, which would otherwise hold back every operation. An abandonment that fails is abandoned again by `--abandon`, which follows `abandons` to the rotation; `--resume` refuses it. Journaled and attested as the rotation is, so decision 45 holds: the signing record changes only through the rotation's operation
evidence: .telltale/specs/0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations/logs/rfc-0078.md:2017 — the proposal that a rotation whose staged key is lost stays stopped; internal/lifecycle/ops/apply.go:1840 — `latestResumable`, the newest record of the type decides
action: decided
proposal: ASSUMED — "`installation rotate-signing-key --abandon` ends a rotation that stopped, as a `rotate-signing-key` operation of its own journaled with `abandons`, which supersedes it for `--resume` and the guards on a fresh rotation and on `init --repair`; the stopped record gains `abandoned_by`, and ends failed if it was left running. Supersedes the clause of the 2026-12-11T19:09:33Z proposal that such a rotation stays stopped."
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-11T20:38:01Z
attempt: 1
claim: what an abandonment leaves in the record, for each key the rotation planned to move. A successor that moved into place (the key on disk is the recorded one, or the journal says its move succeeded) may have signed, so it stays current and its predecessor stays retired by the rotation. A successor that never moved never signed anything: the predecessor the rotation retired is current again, its `previous_keys` entry from this rotation is removed, since it never stopped signing, and the successor is dropped; no new retirement reason is needed. Staged files are discarded. A key on disk that is neither is left to `init --repair`, which the abandonment names, as for any key the record does not hold; RFC 0028 decision 7 stands, nothing lost is recovered. A key the rotation did not plan to move, as in a minisign-only rotation, is not touched
evidence: internal/lifecycle/ops/rotate.go:440 — the record step retires the predecessors and records the successors; internal/lifecycle/ops/rotate.go:457 — the minisign move; internal/lifecycle/ops/rotate.go:484 — the ML-DSA move
action: decided
proposal: ASSUMED — "An abandoned rotation keeps each new key that moved into place, its predecessor retired; for a key that never moved, the predecessor it retired is current again and out of `previous_keys`, and the successor is dropped, never having signed. The staged keys are discarded. A key on disk that is neither is `init --repair`'s."
```

### Review of ed7efe3b

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-12T00:20:00Z
attempt: 2
claim: found in review: an abandonment a killed process left journaled as running held back its own retry, since the unfinished-operation gate excluded only the rotation it ends, and `--resume` refuses an abandonment. `--abandon` now asks the gate under the deployment lock alone, where the lock proves that process gone, and first closes the killed abandonment as failed, marked `abandoned_by` the retry. Other unfinished operations still block. The entry at 20:38:00Z said a failed abandonment is abandoned again; a killed one now is too
evidence: internal/lifecycle/ops/rotate_abandon.go:82 — the killed abandonment closed under the lock; test/suite/signing_rotation_abandon_test.go:209 — a killed abandonment finished by abandoning again
action: decided
proposal: ASSUMED — "An abandonment a killed process left running is closed as failed by the next `--abandon`, under the deployment lock, before that one is gated."
```
