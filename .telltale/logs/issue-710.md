# issue-710 · a remote prune and a resumed operation filing its statement again

On branch `fix-710-prune-resume-race` from `main` at `f10a3339`, executing
[#710](https://github.com/morzecrew/morzer/issues/710) directly. The issue is
the spec. The remote prune is RFC 0082's; decision 40 (`ASSUMED`, from #703)
moved its deletes outside the `attestations` lock and names this case as its
exception.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

```divergence
decision: 40
grade: ASSUMED
class: spec-gap
at: 2026-12-11T21:25:00Z
attempt: 1
claim: decision 40 runs the remote deletes after the `attestations` lock is released. A resumed operation keeps its first id and start time, files its statement again under the lock and pushes it after, so a prune that chose that statement's keys can remove some of them after the resume pushed them: the target is left with the statement's signature and not the statement. Reproduced with a store that files the statement again between the prune's two delete requests. Each request is now sent under the lock, after checking that no statement in it was filed again since its keys were chosen (the file at its name is not the one stamped then); one that was is dropped from the rest of the prune. A filing that lands between two requests is caught by the next check, and one that lands after the last request is pushed after every delete, so either way the target holds both keys. Another operation waits for the lock at most one request, not the whole prune
evidence: test/suite/attest_remote_retention_test.go:420 — TestAStatementFiledAgainMidPruneKeepsItsSignature, red on main: the target held `<resumed>.json.minisig` without the statement; internal/lifecycle/ops/attest_prune.go:31 — the deletes run past the lock; internal/lifecycle/engine/engine.go:674 — a resume keeps the record's id and start
action: departed
proposal: ASSUMED — "Refines decision 40: each remote delete request is sent under the `attestations` lock, after dropping from the prune every statement filed again since its keys were chosen, which only a resumed operation does, so the target never keeps one of its keys without the other. Another operation waits for the lock at most one request: one round trip on a store that batches deletes, up to 1,000 single deletes on one that does not."
```
