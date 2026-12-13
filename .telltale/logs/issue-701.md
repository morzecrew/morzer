# issue-701 · the remote attestation prune: batched, outside the lock, hinting only on a refusal

On branch `fix-701-attestation-prune` from `main` at `8dac3b67`, executing
[#701](https://github.com/morzecrew/morzer/issues/701) directly. The issue is
the spec. The remote prune is RFC 0082's, whose decisions 10, 11, 12 and 34
govern the three parts; all four are `ASSUMED`.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

1. `internal/ports/target.go`: `ObjectStore.DeleteObjects(ctx, target, keys)
   (int, error)`, removing keys in as few requests as the store allows, keys
   of one call in no order among themselves, and reporting how many keys from
   the first are known removed, so on an error `keys[n]` is the key that
   failed.
2. `internal/adapters/target/blob`: `BatchDeleter`, the optional half of a
   `Store` that removes many keys in one request; `DeleteObjects` guards every
   key, uses it when the store has it, and otherwise deletes one by one in
   order, stopping at the first failure. `Delegate.DeleteObjects` dispatches.
3. `internal/adapters/target/s3/s3.go`: `bucketStore.DeleteBatch` over the
   SDK's `RemoveObjectsWithIter` (DeleteObjects, 1,000 keys a request, and
   single deletes where the SDK knows the endpoint has none), falling back to
   single deletes on `NotImplemented`; `AccessDenied` carries
   `fs.ErrPermission`, as a refused file or SFTP removal already does.
4. `internal/adapters/target/registry.go`, `gitrepo`, `test/fakes/target.go`:
   the method on every other `ObjectStore`.
5. `internal/lifecycle/ops/attest_prune.go`: the local prune and the choice of
   keys under the `attestations` lock; the remote deletes after it is
   released, in requests of at most 1,000 statements, each request holding one
   key of each statement in its removal order; the delete hint only when the
   store refused (`fs.ErrPermission`), and otherwise that the target could not
   be reached and the next operation starts again from the oldest.
6. Tests, the reference page if it says what the prune holds, and
   `CHANGELOG.md`.

## The build

```divergence
decision: 10
grade: ASSUMED
class: discovery
at: 2026-12-11T18:57:00Z
attempt: 1
claim: decision 10 removes a target's statements oldest first, a prefix only, each statement's companions before it, one key per request; at 100k objects that is 100k requests and many fleet periods. The prune now asks the store to remove many keys in one request (`ObjectStore.DeleteObjects`; S3's DeleteObjects, 1,000 keys a request), and keys in one request go in no order among themselves. So each request holds at most one key of each statement, in that statement's removal order: request one takes every chunk statement's first key, request two its second, and so on, over chunks of at most 1,000 statements, oldest chunk first. A companion still goes before its statement. What weakens is "a prefix only" within one request: a request that fails part way may have removed a later statement's key and not an earlier one's. Every key in it is outside the window, so the next prune removes what is left, as it already finishes an interrupted one. A store with no batch delete (file, SFTP, and S3 endpoints answering `NotImplemented`) removes the keys of a request one by one in order, as before
evidence: .telltale/specs/0082-pruning-the-attestations-a-machine-pushes-to-its-backup-targets/design.md:861 — decision 10, the order of a removal; internal/lifecycle/ops/attest_prune.go:96 — one DeleteObject per key
action: departed
proposal: ASSUMED — "Refines decision 10: a target's statements are removed in requests the store batches (S3's DeleteObjects), over chunks of at most 1,000 statements, oldest chunk first, each request holding at most one key of each statement in its removal order, so a companion still goes before its statement. Keys of one request go in no order, so a request that fails part way may leave an older statement's key beside a newer one removed; all of it is outside the window, and the next prune removes it. A store with no batch delete removes them one by one, in order."
```

```divergence
decision: 11
grade: ASSUMED
class: discovery
at: 2026-12-11T18:57:01Z
attempt: 1
claim: decision 11 runs the remote prune under the `attestations` lock. While a long prune holds it, every other operation waits 30 seconds and writes its statement without the lock (#701). The lock exists so no statement is read before it is signed, and so the order index has one writer. Both are about the machine's own directory, which the local prune and the choice of keys read under the lock as before. The remote deletes then run after it is released. They cannot remove a statement an operation is writing or one inside a window: the keys are older than the window this pass computed, and a statement filed later is newer still, so a later pass's window is the same or newer; `attest push` never pushes a statement older than its window (decision 8), and deleting a key already gone is not an error. The listing stays under the lock, since the local prune's keep set is read from it
evidence: .telltale/specs/0082-pruning-the-attestations-a-machine-pushes-to-its-backup-targets/design.md:862 — decision 11, under the attestations lock; internal/lifecycle/ops/attest_prune.go:34 — the lock taken; internal/lifecycle/ops/attest_prune.go:58 — each target pruned while it is held
action: departed
proposal: ASSUMED — "Refines decision 11: the targets are listed, the keys to remove chosen and the local prune run under the `attestations` lock; the remote deletes run after it is released, so a long prune never makes another operation wait for the lock or write its statement without it."
```

```divergence
decision: 34
grade: ASSUMED
class: spec-gap
at: 2026-12-11T18:57:02Z
attempt: 1
claim: decision 34 gives the delete hint after any failed delete, so a transport failure, a timeout or throttling sent the operator to change a policy that already allowed the delete (#701). The hint now follows only a refusal, an error satisfying `errors.Is(err, fs.ErrPermission)`: S3's `AccessDenied`, which the adapter now marks so, a file target's permission error and SFTP's permission-denied status, which already were. Any other failure says the target could not be reached and that the next operation starts again from the oldest. Decision 12's single warning, naming the target, the setting and the store's bounded words, is unchanged
evidence: .telltale/specs/0082-pruning-the-attestations-a-machine-pushes-to-its-backup-targets/design.md:885 — decision 34, the hint names the layout; internal/lifecycle/ops/attest_prune.go:113 — the hint appended to every failure
action: departed
proposal: ASSUMED — "Refines decision 34: the delete hint follows only a refusal (S3's `AccessDenied`, a permission error on a file or SFTP target). Any other failed delete says the target could not be reached and that the next operation starts again from the oldest."
```
