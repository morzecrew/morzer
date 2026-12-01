# facts-shown · #490, show the facts task an operation runs after it finishes

On branch `facts-shown` from `main` at `0279b3a2`. Implements #490: after a
successful `apply`, `start`, `update`, `rollback`, `restore`, backup or
configuration change, the release's facts task runs with nothing on screen,
so an operation that has printed `done` then sits silent for as long as the
task takes, and an operator reaches for Ctrl-C. `fleet publish` already shows
the same task as an operation of its own. No RFC governs it; the decisions it
needs were put to the author with the plan and ruled on 2026-12-02.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-12-02

1. After the operation's summary, the facts run prints as its own operation,
   rendered as `fleet publish` renders it: `run task facts (N steps)`, its
   steps, and ok or the failure with its hint. Where the task did not run,
   nothing extra is printed.
2. With `--json`, the operation's result carries `facts: {ran, ok, ms,
   problem}`.
3. A failure leaves the operation's exit status alone and warns that the
   previous facts stay, as `config set` already does.
4. Suite tests: the run printed, a failing task, the JSON field, nothing
   printed when the task did not run; `desired-state.md`'s Facts section;
   `### Changed`.

### Decisions this plan needs

1. Ctrl-C during the facts run. Lean: the operation it followed still exits 0,
   its result already recorded; the warning says the facts run was interrupted
   and the previous facts stay.
2. Unattended runs (an update tick, a sync that applied a document). Lean:
   the same lines, in their log output.
3. `--json` while the task runs. Lean: no progress events, only the final
   `facts` field.

### Rulings, 2026-12-02

The author ruled "record leans" on 2026-12-02, so each lean stands.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T22:20:02Z
attempt: 1
claim: the facts task runs after a successful operation with nothing on screen and its outcome nowhere in the operation's result, so a long task reads as a hung command and a wrapper cannot tell it ran
evidence: internal/lifecycle/ops/facts.go:38
action: decided
proposal: ASSUMED — after the operation's summary the facts run prints as its own operation, as fleet publish prints it; --json carries facts {ran, ok, ms, problem} and no progress events; a failure or an interrupt leaves the operation's exit status at 0 and warns that the previous facts stay; unattended runs print the same lines to their log
```

**Drift count: 0.**
