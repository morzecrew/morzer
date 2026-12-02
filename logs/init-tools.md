# init-tools · #486, init without sops fails late, with a hint that blames the recipients

On branch `init-tools` from `main` at `fce8ffa1`. Fixes #486: `morzer init` on
a machine with no `sops` on `PATH` runs six steps, then fails at the recovery
recipient with "check that the recipients … are valid age public keys",
because `sopsage` attaches that hint to every failure of `sops --encrypt`,
the exec of a binary that is not there included. No RFC governs it; the
decisions it needs were put to the author with the plan and ruled on
2026-12-01.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-12-01

| File | Change |
|---|---|
| `internal/lifecycle/ops/init.go` | Before the first step, the checks `doctor` runs with no installation: the runtime's tools (`runtimeToolChecks`) and `sops`; a failure refuses with what is missing, and nothing is created. |
| `internal/adapters/secrets/sopsage/sopsage.go` | A `sops` that cannot be run gets "sops is not installed, or not on PATH", on every call; the recipients hint only when `sops`'s own message names a recipient; any other failure shows `sops`'s message. |
| Tests, `CHANGELOG.md` | `init` with no `sops` refused before step 1 with nothing under the product's directories; the adapter's missing binary against a bad recipient; `### Fixed`. |

### Decisions this plan needs

1. What `init` checks. Lean: exactly `doctor`'s no-installation set, the
   runtime's tools and `sops`, so the two cannot disagree; the release's own
   tool requirements stay with `apply`'s preflight.
2. `sops`'s version. Lean: any, as `doctor` checks it; morzer declares no
   minimum.
3. What a rollback leaves under `/etc/<product>`. Lean: unchanged; it is
   documented.

### Rulings, 2026-12-01

The author ruled "agreed, record leans" on 2026-12-01, so each lean stands.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T21:21:53Z
attempt: 1
claim: init checks none of the tools it needs before its first step, so a machine without sops is found out at the recovery recipient, six steps in, after it has written state that a rollback leaves behind
evidence: internal/lifecycle/ops/init.go:135
action: decided
proposal: ASSUMED — init runs doctor's no-installation tool checks, the runtime's tools and sops at any version, before its first step and refuses with what is missing, creating nothing; the release's own tool requirements stay with apply's preflight; what a rollback leaves is unchanged
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T21:21:53Z
attempt: 1
claim: sopsage attaches the recipients hint to every failure of sops --encrypt, the exec of a binary that is not there included, so the operator checks the wrong thing
evidence: internal/adapters/secrets/sopsage/sopsage.go:309
action: decided
proposal: ASSUMED — a sops that cannot be run is reported as not installed or not on PATH, on every sops call; the recipients hint is given only when sops's own message names a recipient; any other failure shows sops's message
```

**Drift count: 0.**

## Build, attempt 1, before the code

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T21:24:42Z
attempt: 1
claim: the rulings put the tool checks before init's first step and say nothing of --dry-run, which runs no step, or --repair, which runs on an installation that exists
evidence: internal/lifecycle/ops/init.go:311
action: decided
proposal: ASSUMED — the checks run in every mode, after init's own argument checks and before it takes the lock: a dry run that would be refused says so, and a repair re-encrypts the secret state with the same sops; a check that only warns refuses nothing
```

**Drift count: 0.**

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-01T21:35:17Z
attempt: 1
claim: doctor's no-installation set holds Docker to reporting its version, which it reads through the daemon, so init now refuses a machine whose Docker daemon is down, as it refuses one without Docker; the user-layout CLI tests stood in for such a daemon, and TestInitWithoutRootLandsInTheUsersTree exits 3
evidence: test/clitest/clitest.go:80
action: decided
proposal: ASSUMED — kept as the first ruling has it: a daemon that is down refuses init, which an apply would meet next; the CLI tests' stand-in docker answers version and compose version as a running daemon would, and still never asks the host's daemon
```

**Drift count: 0.**

## Built, 2026-12-01

- `Deps.installToolChecks`, the runtime's tool checks and `sops` at any
  version, is what `doctor` runs with no installation and what `init` runs,
  through the preflight runner, after its own argument checks and before it
  takes the lock; a fatal failure refuses with `Report.Err`, exit 3, and nothing
  is created. It runs for a dry run and a repair too.
- `sopsage`: a `sops` that cannot be started, the runner's missing-tool error
  or a configured path that is not there, is "sops is not installed, or not on
  PATH" (or "… at <path>") with an install hint, on encrypt and decrypt; the
  recipients hint goes only with a message of `sops`'s that names a recipient,
  as sops 3.13.3's "failed to parse input as Bech32-encoded age public key:
  malformed recipient …" does; any other failure shows `sops`'s message.
- Red first: `TestInitWithoutSopsIsRefusedBeforeItChangesAnything` ran `init`
  through to a failure at the identity file, and a dry run succeeded;
  `TestAFailedEncryptionNamesItsCause` failed all three cases and
  `TestADecryptionWithoutSopsSaysSo` its one.
- `TestInitWithoutRootLandsInTheUsersTree` failed: the CLI tests' stand-in
  docker played a daemon that is down, which init now refuses (attempt 1,
  discovery). The stand-in answers `version` and `compose version`.
- Nine sabotage runs, each red, each file restored from git: init running no
  tool check; init ignoring the report; a dry run skipping the check; the shared
  helper leaving out sops; only a PATH miss counting as missing; nothing
  counting as missing; every sops failure naming a recipient; none naming one;
  decrypt not checking for a missing sops.
- `go vet` with no tag, `docker` and `podman`, `go test ./...`, golangci-lint (0
  issues), runtimecheck (19 known mentions, 0 runtime branches), `just
  docs-check` (52 pages, 184 checks), `just log-check` and the changelog
  validator (220) pass.

**Drift count: 0.**

## Ruled, 2026-12-02

The consequence logged above, a Docker daemon that is down refusing `init`,
was put to the author, who ruled to keep it: `init` runs `doctor`'s checks
exactly, and a daemon that does not answer is found before anything is
created rather than at the image load or the first `apply`. The `init`
reference now says so.

**Drift count: 0.**

## Review of #489, round 1, 2026-12-01

```divergence
decision: unlisted
grade: ASSUMED
class: spec-gap
at: 2026-12-01T22:07:19Z
attempt: 2
claim: doctor's no-installation rule passes when any runtime this manager drives has its tools, each runtime's own failure only a warning, so init --runtime quadlet passed with Podman missing while Compose was ready
evidence: internal/lifecycle/ops/doctor.go:1536
action: departed
proposal: ASSUMED — departs from the first ruling's "exactly doctor's set": init holds the runtime it will use, the one --runtime names, a repair's, or with no release the default, to that runtime's tools, each check fatal, plus sops; with a release that names no runtime it is not known before staging, and init keeps doctor's any-runtime rule; doctor with no installation keeps that rule; both build each tool's check the same way
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T22:07:19Z
attempt: 2
claim: the preflight runner stops at a context that is done, so a deadline that passes during init's tool checks leaves a report with nothing failed, and init went on as if the tools were there
evidence: internal/lifecycle/ops/init.go:315
action: decided
proposal: ASSUMED — init refuses when its context's deadline passes during the tool checks, as a preflight failure saying they did not finish, exit 3; an operator's interrupt stays an interruption
```

The attempt-1 entry on a Docker daemon that is down is classed `discovery`,
and it was knowable before any code: `doctor`'s own Docker check reads the
version through the daemon. It is re-classed here; the entry above stays as
written.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T22:07:19Z
attempt: 2
claim: corrects attempt 1's class for the daemon that is down: doctor's Docker check already read its version through the daemon, so init refusing a daemon that is down could have been known before code existed
evidence: test/clitest/clitest.go:84
action: decided
proposal: ASSUMED — as attempt 1 and the author's ruling: a Docker daemon that is down refuses init
```

**Drift count: 0.**

## Built, round 1 of #489, 2026-12-01

- `init` holds the runtime it will use, the one `--runtime` names, a
  repair's, or with no release the default, to that runtime's tools, each
  check fatal, plus `sops` (`initToolChecks`, `runtimeToolChecksFor`); with
  a release that names none it keeps `doctor`'s any-runtime rule (attempt 2,
  departed). `TestInitHoldsTheRuntimeItWillUseToItsTools` went on past a
  runtime missing its tool before.
- A deadline that passes during the checks refuses `init` as a preflight
  failure; `TestInitWhoseToolChecksRunOutOfTimeIsRefused` failed at
  `create-directories` before.
- The suite harness and `clitest` answer `init`'s tool checks without the
  host's tools: the harness's registry answers sops, Docker and Compose; the
  stand-in `docker` under `New` answers `info`, `version` and
  `compose version` and passes anything else to the host's; the Quadlet init
  test has a stand-in `podman`. Run with `sops` off `PATH`, the suite
  failed 30 tests before and passes after.
- Tests now compare directories as well as files after a refused `init`,
  refuse a repair without `sops` with its state unchanged, and assert the
  install hint for a missing `sops` at the default and a configured path.
- Five sabotage runs, each red, each file restored: `init` keeping the
  any-runtime rule; the chosen runtime's checks dropped; a deadline let
  through; a repair skipping the check; `sops` left out for the chosen
  runtime.

**Drift count: 0.**
