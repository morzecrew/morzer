# issue-727 · a writer that pushes outside the attestations lock, and a remote prune

On branch `fix-attest-prune-lock-and-listing` from `main` at `81d15e47`,
executing [#727](https://github.com/morzecrew/morzer/issues/727) directly. The
issue is the spec; the author asked for the option that serves best long-term.
The remote prune is RFC 0082's (decision 42, `ASSUMED`, from #716); the lock
and its 30-second wait are RFC 0049's (decisions 10 and 12, `ASSUMED`).

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

The race in both of the issue's cases is a `PutObject` of a statement's keys
that lands between a remote prune's listing and one of its delete requests,
after the prune stamped the file it put. Every delete request is already sent
under the `attestations` lock (decision 42). The puts are not:
`emitAttestation` files and signs under the lock, releases it, and pushes
after (`internal/lifecycle/ops/attest.go:51-56`). So the window is not only the
writer that gave up waiting: a writer that held the lock opens it too, when
another operation's prune takes the lock between its filing and its push. All
three are reproduced red on main by
`internal/lifecycle/ops/attest_writer_race_internal_test.go`.

Chosen: **no statement's keys are put on a target without the lock.**

1. The push runs under the same hold as the filing: file, sign, push, then
   release. A prune's stamp, listing and each delete request then fall wholly
   before or wholly after a writer's put. Before: the next request finds the
   file filed again and drops it (decision 42). After: the listing holds the
   new keys, and removing them is the window's call, every key in order.
2. A writer that gives up waiting still files its statement without the lock,
   since the record matters more than the race (RFC 0049 decision 12). It
   then waits for the lock again, files the statement again under it (a new
   file, so a prune that stamped the one before drops it), and pushes. If it
   cannot take the lock the second time it pushes nothing and says so, naming
   `morzer attest push`, which takes the lock. The target is left as the
   prunes left it: either the earlier keys, or the earlier statement without
   its signature, the state an interrupted prune leaves and the next one
   finishes (decision 10). Never a signature without its statement.

This closes both cases by construction: correctness needs no wait to come out
any particular way. A second wait that fails costs only the push, and it is
warned. The extra cost on the rare path is one more wait and one more write
of the statement. On the common path the lock is held for the push as well:
one put per key per target, about what one delete request holds it for. No
credential needs a new permission, and nothing on disk or on a target changes
shape.

Rejected:

- **Keep each held lock short** (the issue's first option: smaller requests
  on a store without batch delete). It makes the 30-second give-up rarer and
  closes neither case: a request can still outlast the wait on a slow link,
  and the second case needs another holder, such as `attest push` of a
  backlog, not the prune.
- **Mark a statement filed without the lock** (the second option), so the
  prune skips it. The writer writes the mark without the lock, so it can land
  after the prune's check and before its delete: the same race one file
  over. Only the lock orders a check before a delete.
- **Check after pushing, and push again what a prune removed** (the third
  option). Its check runs between two of a prune's requests as easily as
  after them: the next request removes the next key. It needs a listing or
  a read per key on every unlocked push, and it still converges only if
  someone waits for the lock.
- **Delete only if unchanged** (S3's conditional delete by ETag). Not on
  every store: SFTP, a directory and git have nothing like it.

## Build

```divergence
decision: 42
grade: ASSUMED
class: spec-gap
at: 2026-12-12T02:49:09Z
attempt: 1
claim: RFC 0082 decision 42 sends each remote delete request under the lock and drops a statement filed again since the prune stamped it. Its own text leaves out a writer that gave up waiting (#727). That is not the only writer it misses: `emitAttestation` releases the lock between filing and pushing, so a prune that takes the lock in that gap stamps the new file, lists the target's earlier keys, and removes the new ones the writer pushes between two of its requests. The target keeps the statement's signature without the statement, as #710 did. Reproduced red on main for the writer that held the lock and for both of #727's cases. Each writer now pushes under the hold it files under. A writer that filed without the lock files again under it before pushing, or pushes nothing.
evidence: internal/lifecycle/ops/attest_writer_race_internal_test.go:273 — TestAWriterThatGaveUpDuringADeleteKeepsItsStatement, red on main; :292 — TestAWriterThatGaveUpOnAnotherHolderKeepsItsStatement, red on main; :330 — TestAWriterThatHeldTheLockKeepsItsStatement, red on main: each target kept `<resumed>.json.minisig` without the statement; internal/lifecycle/ops/attest.go:51-56 — the push runs after fileAttestation has released the lock
action: departed
proposal: ASSUMED — "Refines decision 42: no statement's keys are put on a target without the `attestations` lock. An operation pushes its statement under the hold it files and signs it under, so a remote prune's listing and each of its delete requests fall wholly before or after the push. One that filed without the lock files the statement again under it before pushing, so a prune that stamped the earlier file drops it, and pushes nothing if it cannot take the lock: the target never keeps a statement's signature without the statement, however long any holder keeps the lock."
```

```divergence
decision: 12
grade: ASSUMED
class: spec-gap
at: 2026-12-12T02:49:10Z
attempt: 1
claim: RFC 0049 decision 12 writes the statement without the lock once the 30-second wait runs out, and says the prune removes nothing and `attest push` fails. It does not say what happens to the push, and the code pushed without the lock, which is #727's race. The statement is still written without the lock. The operation then waits for the lock once more, as long again, files the statement again under it and pushes. If that wait runs out too, it pushes nothing and warns, naming `morzer attest push`.
evidence: internal/lifecycle/ops/attest.go:120-124 — the statement written without the lock, then pushed by emitAttestation; internal/lifecycle/ops/attest_writer_race_internal_test.go:273 — the writer that gave up, red on main
action: departed
proposal: ASSUMED — "Refines decision 12: a statement written without the lock is not pushed without it. The operation waits for the lock once more, as long again, files the statement again under it, and pushes; if the lock is still held, the statement stays on this machine, with a warning naming `morzer attest push`."
```
