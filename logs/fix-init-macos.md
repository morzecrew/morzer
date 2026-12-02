# fix-init-macos · init on a fresh Mac is refused by its own tool checks

On branch `fix-init-macos` from `main` at `8fa5ba98`. A regression of #489,
unreleased: `just acceptance-record 0.21.0` on macOS, as root, failed at the
port probe's `init` with

```
[FAIL] required tool: docker: the docker CLI root runs is kept in /private/var/morzer-acceptance.<rand>/probe-root/var/lib/demo/manager, which `init` creates
[FAIL] required tool: compose: (same)
error: preflight checks failed … exit 3
```

#489 moved `init`'s tool checks before its first step
(`internal/lifecycle/ops/init.go:316`). On a Mac every `docker` command goes
through `dockerdesktop.Runner` to `Engine.Settle`
(`internal/adapters/dockerdesktop/cli.go:157`), which copies Docker Desktop's
CLI into `<VarDir>/manager/docker` and refuses while `<VarDir>/manager` is
missing (cli.go:165). `init` creates that directory in its first step, which
now runs after the checks, so on a fresh Mac the checks can never pass.
`doctor` with no installation fails Docker the same way. No RFC governs it;
the decisions were put to the author and ruled on 2026-12-02.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-12-02

| File | Change |
|---|---|
| `internal/domain/errors.go` | `ErrEngineUnsettled`, a sentinel for an engine CLI that cannot be settled yet because the directory `init` keeps it in is missing. |
| `internal/adapters/dockerdesktop/cli.go` | `Settle` carries the sentinel when the manager directory does not exist; any other failure to read it stays a plain refusal. |
| `internal/lifecycle/ops/init.go` | Where the engine's CLI is settled by the manager (`Deps.EngineCLI` set, a Mac), `init` creates `VarDir` and `ManagerDir`, with the modes `ManagedDirs` gives them, right before the tool checks; nothing else. Not on a plan. |
| `internal/lifecycle/ops/tool_floor.go` | `runtimeTool`, which builds every runtime tool check, warns rather than fails while the engine's CLI refuses with the sentinel. |
| Tests, `CHANGELOG.md`, `pages/docs/reference/commands.md` | Below; #489's entry made true on a Mac without a new entry, since the regression is unreleased. |

### Decisions

1. How `init` gets past its checks on a Mac. Ruled by the author, option
   (a): on a Mac only, it creates `VarDir` and `VarDir/manager` with their
   managed modes right before the checks, and nothing else, so the checks
   settle the CLI as the steps' first `docker` command always did. On Linux
   nothing is created. A refused check leaves those two directories and the
   CLI's copy behind, and a retry reuses them. Rejected: (b) skipping the
   Docker check on a Mac, which is the check #486 asked for; (c) probing
   Docker Desktop's CLI in place, which runs as root a binary the admin user
   can replace, what RFC 0055 decisions 18 and 21 avoid.
2. `doctor` with no installation. Ruled by the author: `doctor` is
   read-only and creates nothing, so while the manager directory is missing
   the `docker` and `compose` checks come back as a warning that root's
   docker CLI is settled, and the tool checked, when `init` creates the
   directory. Told apart by a sentinel tested with `errors.Is`, as
   `ErrNoSigningKey` is, not by the message.
3. What says "a Mac". Lean: `Deps.EngineCLI` being set, the gate `doctor`
   already uses for its engine checks; it is set exactly where the manager
   settles the CLI root runs. No new field.
4. `init --dry-run` on a Mac. A plan creates nothing (RFC 0001 decision 12),
   and before #489 a plan ran no tool check at all. Lean: a plan creates
   neither directory, and its `docker` and `compose` checks warn as
   `doctor`'s do; the real run creates them and checks for real.
5. Where the warning is decided. Lean: in `runtimeTool`, which builds every
   runtime tool check `doctor` and `init` run, so the two cannot disagree.
   On a real `init` it cannot fire, because the directory exists by then;
   if it ever did, `init` would go on to fail at its first `docker`
   command, as before #489, rather than pass a check that did not run
   silently, since the warning is shown.
6. Which refusal is "not yet". Lean: only a manager directory that does not
   exist (`fs.ErrNotExist`). Any other failure to read it is a machine
   problem, and stays a failure.

### Rulings, 2026-12-02

Decisions 1 and 2 were ruled by the author on 2026-12-02. Decisions 3 to 6
are leans recorded as decided, following from 1 and 2.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-02T03:48:00Z
attempt: 1
claim: init's tool checks moved before its first step, and on a Mac the docker CLI they run is settled into the manager directory that first step creates, so init on a fresh Mac is refused by its own checks
evidence: internal/adapters/dockerdesktop/cli.go:165
action: decided
proposal: ASSUMED — where the manager settles the engine's CLI, init creates VarDir and its manager directory with their managed modes right before the tool checks and nothing else, except on a plan; doctor, and a plan, warn while the directory is missing, told apart by a sentinel
```

## Built, 2026-12-02

The tests are in `test/suite/init_tools_test.go`, against a fake engine that
settles the CLI as `Engine.Settle` does: `init` on a fresh Mac passes its
checks; a refused one creates only the two directories, with their modes; a
plan creates nothing; `doctor` warns, and still fails an engine that refuses
its CLI for another reason; a refused `init` on a fresh Linux machine creates
nothing. `internal/adapters/dockerdesktop/cli_internal_test.go` pins the
sentinel to a missing directory alone. The `CHANGELOG.md` entry of #489 and
the `init` section of `pages/docs/reference/commands.md` say what a Mac
creates before the checks.

A note on decision 1, which says a refused check leaves the two directories
"and the CLI's copy" behind: the copy is there only when settling succeeded,
as when Docker's check passed and a later one refused. A settle that fails
leaves the two directories alone.

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T13:04:21Z
attempt: 1
claim: Decision 1 creates the two directories with their managed modes before the checks, and is silent on ones that already exist. Created with MkdirExact, an existing VarDir or manager directory had its mode set before the checks, so `init --repair` refused for a missing tool still changed the machine. Settle reads only that the manager directory exists, never its mode. Decided: only a missing one is created; correcting an existing one's mode stays the repair's own step, after the checks.
evidence: internal/lifecycle/ops/init.go:1488
action: decided
proposal: UNLISTED — before its checks, init on a Mac creates VarDir and the manager directory only where missing, and changes nothing about ones that exist
```
