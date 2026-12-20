---
title: The step engine
icon: lucide/list-checks
summary: Four functions per step, and why idempotence, verification and compensation are separate concerns
---

# The step engine

Every mutating command is an Operation: an id, an ordered list of steps, and a
journal record. The engine owns ordering, journaling and compensation, so an
operation is a *plan* rather than a procedure.

## Four functions

```go
Check      func(ctx, *State) (done bool, err error)  // is it already done?
Execute    func(ctx, *State) error                   // do it
Verify     func(ctx, *State) error                   // did it take effect?
Compensate func(ctx, *State) error                   // undo it
```

Only `Execute` is required. The other three each buy something specific.

**`Check` is what makes `apply` idempotent.** A satisfied postcondition marks
the step skipped, so converging an already-converged system runs nothing and
says so. Idempotence built this way is a property of each step rather than a
claim about the whole.

**`Verify` is separate from `Execute` because a tool exiting zero is not the
same claim as the system being in the desired state.** `docker compose up`
returning 0 says the command succeeded; it does not say the services are
healthy. Two questions, two functions.

**`Compensate` undoes.** Not every step has one, and that is fine — most steps
without a compensator are simply read-only.

## What happens when a step fails

```mermaid
flowchart TD
    S[step fails] --> Q{RequiresIntervention?}
    Q -->|yes| M[requires-manual-intervention<br/><small>exit 12, keeps surfacing</small>]
    Q -->|no| P{FailurePolicy}
    P -->|Abort| A[stop, nothing mutated yet]
    P -->|Continue| C[record and carry on]
    P -->|Compensate| R[undo completed steps, newest first]
    R --> D[compensated<br/><small>exit 11, system where it started</small>]
```

Compensation runs newest-first and **includes the step that failed** — it may
have mutated before failing, which is exactly the case a `Verify` failure
describes.

A step that **succeeded** can also close the way back. A migration that leaves
the database at a schema the previous release cannot read has made every earlier
step unsafe to undo: putting them back would run the old release against a
database it does not understand. The step records a *point of no return* with
its reason. A later failure then undoes only what came after it, ends at
`requires-manual-intervention`, and the reason is in the error and the journal.
An operation interrupted past it is journaled `interrupted`, as any is, but
holds the next one back, as a crashed one does, until `--resume` finishes it or
`status --clear-intervention=<id>` gives it up.

## The distinction that matters most

Three outcomes that a lesser design would collapse into "error":

| Status | Exit | What it means |
| --- | ---: | --- |
| `failed` | varies | The system is where it started. |
| `compensated` | 11 | Partial work was successfully undone. |
| `requires-manual-intervention` | 12 | It could not be, and a human has to look. |

Collapsing these would hide exactly the case that needs a person. Exit 12 keeps
surfacing in `status` and `doctor` until an operator clears it explicitly, and
the systemd unit sets `RestartPreventExitStatus=12` so a machine that needs a
human stops instead of looping.

### Intervention is declared, not inferred

`RequiresInterventionOnFailure` is an explicit field on a step. Inferring it
from a missing compensator was the obvious shortcut and would have been wrong:
most steps without one are read-only, so every failed health check would demand
human acknowledgement. That trains people to clear the flag without looking,
which destroys the value of the one signal meant to stop them.

Migrations and restores declare it. Health checks do not.

## The journal

Every transition is written **before and after** the work:

```json
{"id":"op_01KZ…","type":"update","status":"running","steps":[…]}
```

Before, so a crash mid-step leaves a record saying which step was in flight.
After, so a completed step is known to be complete. That is what makes `--resume`
possible: the journal says where to pick up, rather than the operation guessing.

Operations only append to it, and the ids are ULIDs — lexicographically
sortable and timestamp-prefixed — so reading the file in order is reading the
history in order.

Each line is the whole record, so an operation's last line is its state. A
command that reads the journal keeps only that one per operation, so the memory
it takes follows how many operations the machine has run, not the dozen or so
lines each of them wrote. It tells the lines apart by the operation ID each one
starts with and decodes only the first, which places the operation, and the
last, and it keeps what it read, so reading the journal again in the same
command reads only what was appended since.

Appending is all an operation does to the journal, but it is not all that
happens to the file. Once it holds more than three lines an operation, or more
finished facts runs than [`retention.operations`](../reference/parameters.md)
keeps by a tenth, the operation that holds the deployment lock rewrites it
before letting the lock go: each operation's last record, with the last that
still has its steps beside one the line limit cut them from, and without the
oldest finished facts runs. Nothing else is dropped, unfinished operations and
those that need attention included, and what is kept reads as it did. The
rewrite is read back before it replaces the file, and an `exec` appending
meanwhile waits for it.

The facts runs it drops are archived, not lost. Before it replaces the file,
the rewrite appends their last records to
`/var/lib/<product>/manager/operations-<YYYY-MM>.jsonl.zst`, one file for each
month an operation ID was minted in, and syncs it; a rewrite that cannot leaves
the journal as it was. Each file is JSON Lines compressed with zstd, which
`zstd -dc` reads. A rewrite stopped between the two leaves a record in both,
and it is read once. `history --limit 0` reads the archive and lists those
operations without their steps, and `history <id>` reads the one file the ID's
month names and shows the operation whole. Completing `history`'s argument
reads the files of the months the typed prefix of an ID can have been minted
in, once `op_` and four characters pin them to two at most. The
[support bundle](../reference/support-bundle.md) takes the journal alone. With
[`retention.operations_archive`](../reference/parameters.md) set, the
operation that holds the lock removes the files of months more than that many
before the current one as it lets the lock go.

## Reuse rather than duplication

`update` is four steps of its own followed by `apply`'s eleven:

```mermaid
flowchart LR
    subgraph update
      V[verify] --> C[compatibility] --> B[backup] --> S[stage]
    end
    S --> A["apply's pipeline<br/><small>preflight → … → smoke test</small>"]
```

Duplicating those eleven would mean two lists to keep in agreement, and the
second one would be the one nobody tests. `rollback` does the same thing from
the other direction: run the previous release's preflight, swap the pointer,
then converge with the rest of the same pipeline. Preflight comes first because
it aborts rather than compensates: it is the check that runs before anything
moves.

## Dry runs

`--dry-run` runs the plan without any `Execute`. It reports the step list, marks
what `Check` says is already done, and renders a configuration diff.

It deliberately does **not** take the deployment lock: planning mutates nothing,
and making `--dry-run` wait on a running update would defeat the point of being
able to inspect a plan while one is in flight.
