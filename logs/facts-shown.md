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

## Building, 2026-12-01

Measured first, with a plain presenter on a suite harness's bus around
`ops.Apply`: plain output already prints the facts run as its own operation,
`run task entry (5 steps)` with its steps, after the apply's `done`. So the
update tick's and a sync's logs, which are plain, show it today. What hides it
is the live view in a terminal: `tty.Run` mutes the plain presenter and runs one
program, which quits on the first operation's finish, and every event after it
goes to a program that has exited.

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-01T22:25:30Z
attempt: 1
claim: the facts run is hidden only in a terminal, where the live view quits at the first operation's finish and is not there for the next; plain output, and so every unattended log, already shows it
evidence: internal/ui/tty/run.go:62
action: decided
proposal: ASSUMED — refines the plan's first point: the live view opens a new view for an operation that starts after the previous one finished, the view fleet publish shows the same run in; any follow-on operation is shown so, the facts run among them; plain output is unchanged
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T22:25:30Z
attempt: 1
claim: the ruling has --json carry facts {ran, ok, ms, problem}, and does not say when the field is absent, nor what --verbose, which embeds every event of the command, shows of the facts run
evidence: internal/lifecycle/ops/ops.go:1877
action: decided
proposal: ASSUMED — the field is present whenever this machine makes facts (a recipient and a release that publishes a task), ran false when the run was skipped (stopped, another operation holding the lock), and absent otherwise; it sits at the envelope's top level as facts; --json adds no event of its own, and --verbose's events include the facts run's as any operation's
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T22:25:30Z
attempt: 1
claim: an interrupted facts run today reads as "the facts task did not run", then fails to record under the cancelled context and warns of that too
evidence: internal/lifecycle/ops/facts.go:231
action: decided
proposal: ASSUMED — an interrupted run records nothing, so the previous facts and the row's facts_problem stand, and warns once that the facts run was interrupted and the previous facts stay; the operation it followed keeps exit status 0
```

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-01T22:32:46Z
attempt: 1
claim: in a terminal, a warning published after an operation's view drew its last frame is dropped, so the warning that the previous facts stay, published after the facts run finished, never reaches the screen
evidence: internal/ui/tty/model.go:265
action: decided
proposal: ASSUMED — the live view prints such a warning itself, as the view draws one, before the next operation's view opens or after the last
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T22:32:46Z
attempt: 1
claim: the failure hint a facts run shows sends the operator to what the task printed, after the step list and under data with --json, and a facts run shows neither
evidence: internal/lifecycle/ops/task.go:425
action: decided
proposal: ASSUMED — a facts run's failure says its output is kept from the screen as the facts are, and that task run with the task's name shows it
```

**Drift count: 0.**
