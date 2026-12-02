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

## Built, 2026-12-01

- **What shows.** In a terminal, an operation that starts after the previous
  one finished gets a view of its own, so the facts run shows as
  `run task <name>`, its steps, done or the failure with its hint. A warning
  published after a view's last frame is drawn after it, the facts run's
  among them. Plain output, and so the update timer's and a sync's logs,
  already showed the run; a suite test now holds the sync's.
- **The result.** `refreshFacts` returns the run: nil when the machine makes
  no facts, `ran` false when it gave way (stopped, the facts lock or the
  deployment lock held), else `ran`, `ok`, `ms` and `problem`. Apply,
  start, update, rollback, restore, `config set`, `config apply`, a settings
  change and `sync now` carry it; `--json` puts it in the envelope as
  `facts`.
- **Interrupt.** Records nothing and warns once: "facts: the facts run was
  interrupted; the previous facts stay". Exit status unchanged.
- **Found while building.** A journal record's times are whole seconds, so
  `ms` from the record read 0 for any run under a second. Measured around
  the task's operation with the deps clock instead.
- **Red first.** tty: the follow-on view (red), the late warning (red 3 of
  3 with a pause standing for the sign-and-record work; without the pause it
  passed by race). CLI envelope: red on behaviour. Facts hint: red on
  behaviour. The suite tests on `Result.Facts` were red at compile, since
  the field did not exist; the sabotage pass below is what shows they bite.
- **Sabotage, 22 mutations.** 18 killed on the first pass. Survived, then
  killed after a test was added: the task's own interrupt case (a second
  warning), a stopped installation's `ran: false`, and restore's wiring.
  Still survives: `sync now`'s CLI line handing the report's run to the
  envelope, which no in-process test drives.
- **Verified.** go build and vet with no tag, docker and podman; go test
  ./... (56 packages ok); golangci-lint 0 issues; runtimecheck 19 mentions,
  0 runtime branches; docs-check 52 pages, 184 checks; changelog validator
  220 problems, as before; log-check OK.

**Drift count: 0.**

## Review round 1, 2026-12-01

PR #496: 12 threads and 4 nitpicks. Checked against the code before acting;
the entries below are the decisions the fixes need.

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-01T23:06:55Z
attempt: 1
claim: the live view hands each event to the program on the event bus's own goroutine, and waits there for the finished view to exit before opening the next, so a slow terminal stalls the operation that published the event
evidence: internal/ui/tty/run.go:134
action: decided
proposal: ASSUMED — events go into a queue the view drains on a goroutine of its own, so publishing never waits on the terminal; Run returns once the queue is drained and the last view has exited, and warnings held for after a view are printed then whether or not a view failed
```

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-01T23:06:55Z
attempt: 1
claim: the claim that an earlier view's input reader outlives it and can take a Ctrl-C meant for the next does not hold for Bubble Tea 1.3.10: a program's shutdown cancels its reader and waits for its read loop before Run returns, and the next view starts only after that
evidence: internal/ui/tty/run.go:93
action: decided
proposal: ASSUMED — no change to how input is read; a test sends Ctrl-C while the second view is on screen and requires the cancel to arrive
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T23:06:55Z
attempt: 1
claim: the installation is read before the facts lock, and the run counts as ran when the task's operation never started, as when a stop lands between the check and the task and the task refuses it; that refusal is then recorded as the row's facts_problem
evidence: internal/lifecycle/ops/facts.go:111
action: decided
proposal: ASSUMED — the facts lock is taken first and the installation read under it; ran means the task's operation started; a task refused because the installation was stopped meanwhile gives way, ran false, and records nothing, while any other refusal before the task starts stays a facts_problem
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T23:06:55Z
attempt: 1
claim: an interrupt during the signing or while waiting for the deployment lock to record yields a signing or recording problem and two warnings
evidence: internal/lifecycle/ops/facts.go:214
action: decided
proposal: ASSUMED — a cancelled context after the task, at any phase, is one interruption: nothing is recorded and one warning says the run was interrupted and the previous facts stay
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T23:06:55Z
attempt: 1
claim: facts made for a recipient or release that changed while the task ran are discarded, and the run is still reported ok
evidence: internal/lifecycle/ops/facts.go:165
action: decided
proposal: ASSUMED — ok false, problem "the recipient or the release changed while the task ran", and a warning that these facts were not kept; nothing is recorded, as before
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T23:06:55Z
attempt: 1
claim: the facts run's hint names task run without --output, which keeps stdout from the screen, and a terminal shows a step's message without its hint, so the remedy reaches nobody there
evidence: internal/lifecycle/ops/task.go:428
action: decided
proposal: ASSUMED — the hint names task run with --output, and the warning for a task that exited non-zero carries the same remedy; plain output shows both
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T23:06:55Z
attempt: 1
claim: problem is left out of facts when the run succeeded, while the ruling and the changelog name four fields
evidence: internal/lifecycle/ops/facts.go:47
action: decided
proposal: ASSUMED — problem is always present, empty when ok, matching the ruling's four fields
```

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-01T23:06:55Z
attempt: 1
claim: no in-process harness can run sync now --json through a document's apply and a facts task: clitest never completes an apply without a container runtime
evidence: internal/cli/sync.go:70
action: decided
proposal: ASSUMED — the command's result is built by a function of its own, and a cli test drives that function through finish and the envelope; a full sync now --json run stays unverified in-process
```

**Drift count: 0.**

## Round 1 built, 2026-12-01

- **Red first.** A terminal that takes no output held publishing for the
  full 2 s bound, red on the old view. The facts lock and deployment-lock
  stops, the interrupt while signing and while recording, the changed
  recipient, the hint and warning remedy, and `problem` on a success were
  each red on behaviour. `sync now`'s result was red at compile, since the
  function did not exist yet. Ctrl-C in the view that followed passed on the
  old view, as the entry above expects. The vacuous-order guard and the
  final-frame wait replace weaker checks and have no red of their own.
- **Not reproduced.** A view that fails after its last frame: Bubble Tea
  1.3.10 gives no way to make that happen from a test. The flush that
  covers it now runs on every path.
- **Sabotage, 10 mutations.** 9 caught. The tenth, publishing that waits for
  the queue to drain, did not build; the slow-terminal test's red on the old
  view stands for it. With a stop landing first now giving way at either
  point, reading the installation after the facts lock is not separately
  pinned by a test: both orders give the same outcome.
- **Verified.** go build and vet with no tag, docker and podman; go test
  ./... (56 packages ok); golangci-lint 0 issues; runtimecheck 19/0;
  docs-check 52 pages, 184 checks; changelog validator 220, as before.

**Drift count: 0.**

## Review round 2, 2026-12-02

CodeRabbit's first review of #496: 4 threads, each checked against the code
and Bubble Tea 1.3.10 before acting.

```divergence
decision: unlisted
grade: UNLISTED
class: drift
at: 2026-12-02T01:38:11Z
attempt: 1
claim: a facts run whose recording fails after a good task warns twice, once that the facts cannot be recorded and once that the previous facts stay, where the ruling has one warning
evidence: internal/lifecycle/ops/facts.go:233
action: decided
proposal: ASSUMED — one warning, the recording error folded into it beside "the previous facts stay"; problem stays "the facts could not be recorded" and the operation still exits 0
```

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-02T01:38:11Z
attempt: 1
claim: after a display failure, events queued while plain output was muted are dropped, and the operator's plain output starts wherever the bus happens to be when it is unmuted, so a queued warning or outcome can vanish
evidence: internal/ui/tty/run.go:146
action: decided
proposal: ASSUMED — the live view takes a fallback sink and hands it every event it did not draw, in order, from the failure on; the CLI keeps its plain presenter muted until the view returns, and the fallback is a second plain presenter on the same stream, so nothing is lost and nothing is printed twice; a package variable stands for Program.Run so a test can make a view fail when it chooses
```

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-02T01:38:11Z
attempt: 1
claim: Program.Send in Bubble Tea 1.3.10 returns once the event loop takes the message (tea.go:774), so a finished view is still shutting down when the next operation starts, and a failure while waiting for it is not seen before the next view opens beside plain output
evidence: internal/ui/tty/run.go:156
action: decided
proposal: ASSUMED — the failure is checked after the wait; with one, no next view opens, and the operation's events go to the fallback
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-02T01:38:11Z
attempt: 1
claim: the queue between the bus and the view is unbounded, and every line a subprocess prints is an event, so a terminal stalled through an image pull or a build grows it without limit
evidence: internal/ui/tty/run.go:188
action: decided
proposal: ASSUMED — at most 256 step output lines are queued; past that the oldest queued line is dropped, since the view shows only the last 3 lines of a step and a step boundary clears them; a queued progress event is replaced by the next one for the same step; every other event, operation and step boundaries, warnings and outcomes among them, is always kept; no marker for dropped lines, since what the view shows once it catches up is the same newest lines
```

**Drift count: 1.**

## Round 2 built, 2026-12-02

- **Red first.** One warning on a failed record: red, two warnings. A view
  that fails while shutting down, made to fail through the `runProgram`
  variable: red on the old loop, which opened a second view and drew the
  next operation beside plain output, and dropped the queued warning. The
  fallback assertions are written against the new `Fallback` option, so
  their red is at compile. The bounded queue: red, 20,205 events held
  through 20,000 lines. The stalled-terminal run through `Run` is a guard
  that the bound keeps boundaries, the warning and the outcome; it passes on
  the unbounded queue too.
- **Sabotage, 6 mutations, all caught.** Two warnings again, no hand-on
  after a failure, a view opened after a failure, dropping the oldest event
  of any kind, no progress folding, dropping the newest line.
- **Not tested.** The CLI keeping its plain presenter muted until the view
  returns: no in-process test drives `runLive`, which needs a terminal.
- **Verified.** go build and vet with no tag, docker and podman; go test
  ./... (56 packages ok); golangci-lint 0 issues; runtimecheck 19/0;
  docs-check 52 pages, 184 checks; log-check OK.

**Drift count: 1.**

## Review round 3, 2026-12-02

cubic on round 2: 5 threads, checked against the code and Bubble Tea 1.3.10.

### Pinned citations for round 2

The round 2 entries above cite lines the fixes then moved. As they stood when
the entries were written, at `a212f81c`:

- One warning on a failed record: `git show a212f81c:internal/lifecycle/ops/facts.go | sed -n '233p'` — `d.warnf("cannot record this machine's facts: %s", domain.AsError(err).Message)`
- Events dropped after a display failure: `git show a212f81c:internal/ui/tty/run.go | sed -n '146p'` — `if failed.Load() {`
- No view after one that failed: `git show a212f81c:internal/ui/tty/run.go | sed -n '156p'` — `<-done`
- The unbounded queue: `git show a212f81c:internal/ui/tty/run.go | sed -n '188p'` — `func (q *queue) push(e events.Event) {`

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-02T02:09:40Z
attempt: 1
claim: Program.Send returns without delivering once the view's context is cancelled, which its shutdown does before Run returns and the failure is recorded, so an event sent in that window, which the 500 ms wait for the read loop can stretch, is neither drawn nor handed on
evidence: internal/ui/tty/run.go:187
action: decided
proposal: ASSUMED — each event carries a channel the view closes when its model takes the event; the loop waits for that or for the view to end, and an event the view never took goes to the fallback when the view failed, so every event is drawn or handed on, decided per event rather than by a check made before sending
```

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-02T02:09:40Z
attempt: 1
claim: the fallback presenter numbers steps from an operation start it never saw when a view fails mid-operation, so plain output prints [n/0]
evidence: internal/ui/plain/plain.go:88
action: decided
proposal: ASSUMED — when a view fails during an operation whose start it took, that start is handed to the fallback before anything else; the operator sees the operation's header twice, in the dead view and again in plain output, which marks where plain output picks up, and that is accepted; plain keeps no other state from earlier events
```

**Drift count: 1.**

## Round 3 built, 2026-12-02

- **Red first.** An event sent as the view fails: red 3 of 3, through the
  `runProgram` variable, a first view that quits on demand and keeps its
  failure from being known until released, with a 50 ms pause for the loop
  to reach the event in that window. The fixed loop hands the event on
  whatever the timing; only the red needs the pause. Plain output picking
  up a failed operation: red 3 of 3, `[2/0]` and no header. The ordered
  check on what a failed view hands on, and the stalled terminal entered
  before the flood, strengthen tests that already passed.
- **Sabotage, 3 mutations.** An untaken event counted as taken, and no
  replay of the start: caught. The start handed on after the first event:
  survived, since the test asked only that plain output held the header;
  it now asks that plain output start with it, and the mutation is caught.
- **Verified.** go build and vet with no tag, docker and podman; go test
  ./... (56 packages ok); go test -race -count=3 on the view, ok;
  golangci-lint 0 issues; runtimecheck 19/0; docs-check 52 pages, 184
  checks; log-check OK.

**Drift count: 1.**

## A note on round 3, 2026-12-02

Appended rather than edited: "cubic on round 2" under round 3's heading means
the code review of round 2's commits, 5 threads, checked against the code and
Bubble Tea 1.3.10.

**Drift count: 1.**
