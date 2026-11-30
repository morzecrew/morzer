# RFC 0067 — Env-secret delivery checked against the runtime

- **Status:** ✅ Complete — P1 built 2026-11-30. Decisions 10–20 record what
  the build settled, from [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md).
  ~~📝 Draft —~~ Proposed 2026-11-30 from #466, and ruled by the author the
  same day: decisions 1–6 as recommended. ~~One PR builds it.~~
- **Scope:** A check, before any service starts, that each variable an `env`
  secret delivers (RFC 0064) resolves in the runtime's own configuration to
  the secret's value, compared by fingerprint, and the same check in
  `doctor`. Contract changes: `ports.Rendered` gains per-service names and
  fingerprints of the resolved environment. No change to the manifest, the
  secret schema, the env files or `release verify`'s static checks, and no
  new subprocess.
- **Related:** [`internal/adapters/runtime/compose/compose.go`](../internal/adapters/runtime/compose/compose.go)
  (`Validate`);
  [`internal/adapters/runtime/quadlet/validate.go`](../internal/adapters/runtime/quadlet/validate.go)
  (`Validate`, `generate`);
  [`internal/ports/runtime.go`](../internal/ports/runtime.go) (`Rendered`);
  [`internal/lifecycle/ops/apply.go`](../internal/lifecycle/ops/apply.go)
  (`stepValidateRuntime`);
  [`internal/infra/atomicfs/copy.go`](../internal/infra/atomicfs/copy.go)
  (`FingerprintSecret`);
  [0064](0064-a-secret-delivered-as-an-environment-variable.md) (the env
  files, and the static checks rows 14 and 23–43 added).
- **Discussion:** #466.
- **Origin:** the review of #464, where each of four rounds found another
  case in which `release verify`'s reading of the files differed from the
  runtime's.

---

## 1. Summary

When a service takes an `env` secret, the manager checks what the runtime
will actually hand the container before starting it. It reads the resolved
environment out of the configuration the runtime already produces in
`validate-runtime`, and fingerprints each delivered variable's value. A
variable whose fingerprint isn't the secret's means something else set it:
an `environment:` entry, an inherited one, another env file, or a
`--env`. The operation is then refused before anything starts, naming the
service and the variable, never a value. `doctor` reports the same for the
running configuration.

## 2. Motivation

RFC 0064 delivers a secret through an env file, and whether the container
ends up with the secret depends on how the runtime merges that file with
everything else that can set the variable. `release verify` checks this
statically, with its own reading of Compose files, env files and Quadlet
units. In #464 the review found a new gap between that reading and the
runtimes' real parsers in each of four rounds (RFC 0064 rows 23–43). A case
the static reading misses doesn't fail anything: the service runs with a
value that isn't the secret. So the class stays open for as long as the
manager re-implements the runtimes' parsing.

## 3. Current state

- **What `validate-runtime` already runs.** On Compose, `Validate` runs
  `docker compose config --format json` and keeps its output without
  streaming it (`compose.go:261-290`). That output inlines each `env_file:`
  into the service's `environment:`. On Quadlet, `Validate` runs the
  generator with `-dryrun` over a staged copy of the units (`validate.go:36-45`,
  `validate.go:258-270`). Its output holds each unit's `podman run` command,
  `--env` and `--env-file` flags included.
- **When it runs.** In `apply`, `render-secrets` comes before
  `validate-runtime` (`apply.go:426`, `apply.go:843`), so the env files hold
  the current values when the configuration is resolved. `restart` calls
  `Validate` too (`restart.go:191`).
- **What `Rendered` carries.** `Config`, documented as being for the dry-run
  diff, and `Services` (`runtime.go:200-207`). No operation in
  `internal/lifecycle/ops` reads `Config`.
- **Fingerprints.** A secret's fingerprint is the first 12 hex characters
  of its SHA-256 (`copy.go:491-494`), the value `secret list` shows.

## 4. Goals / Non-goals

**Goals**

- A service that takes an `env` secret never starts with something else in
  that variable, whatever the files say and however the runtime merges them.
- The check reads the runtime's own resolution, so a new merge rule needs no
  change to the manager.
- No value leaves the adapter, and none reaches a log, a journal or an error.

**Non-goals**

- Replacing `release verify`'s static checks, which run where neither Docker
  nor Podman is installed and warn the vendor earlier.
- Checking file-delivered secrets, which nothing else can override.
- Checking what the image does with the variable once it has it.

## 5. Design

### 5.1 What `Validate` returns

`ports.Rendered` gains `Environment`: for each service, each resolved
variable's name and the fingerprint of its value. Each adapter computes it
from the output it already parses:

- **Compose:** the service's `environment:` in the merged configuration.
- **Quadlet:** the unit's `--env-file` contents, then its `--env` flags in
  the order Podman applies them. A bare `--env NAME` counts as set from
  Podman's own environment, and fingerprints as such.

The adapter discards each value as soon as it is fingerprinted. `Config`'s
comment is corrected: nothing uses it for a diff.

### 5.2 The check

For each service and each variable an `env` secret delivers to it, the
resolved value's full SHA-256 must equal the secret's. The comparison uses the
whole digest, never the 12-character fingerprint `secret list` shows: 48 bits
would let a different value pass by matching only its first characters. The
digests stay in memory. Messages show only the short fingerprint. A mismatch, or a variable that
doesn't resolve at all, is an error that names the service, the variable and
the secret, and says what usually causes it: an `environment:` entry, a later
env file, an inherited service, or a unit's `Environment=`.

### 5.3 Where it runs

In `apply`'s `validate-runtime` (`apply.go:843`), in every other operation
that validates the runtime's configuration before starting services, and on
every path that re-creates a service for a changed secret (RFC 0064 row 15),
before the re-create. On a mismatch nothing starts. `doctor` gains
`secrets.env-delivered`, which runs `Validate` over the installed release and
reports the same mismatches.

### 5.4 Keeping values out

The `compose config` output is never streamed or logged, as today, and the
runner's scrubber still strips known values from anything it does record.
The digests are compared in memory and never printed. What a message shows
is the fingerprint `secret list` already shows, so nothing about a value is
exposed that wasn't already.

## 6. Tests

- **Each adapter.** From a fixed `compose config` JSON and a fixed generator
  output, `Environment` holds the names and fingerprints, and nowhere in
  `Rendered` holds a value.
- **The check.** It passes when the fingerprints match. It refuses a mismatch,
  and a variable that isn't resolved, naming the service, variable and
  secret, never the value. Red today.
- **Against real runtimes.** On real Compose, a bundle that overrides the
  secret in a way `release verify` misses (one the review of #464 found, with
  the static check bypassed) is refused at `apply` before `up`. On real
  Podman, a unit `Environment=` is refused the same way.
- **Doctor.** `secrets.env-delivered` passes on a matching deployment and
  fails on a mismatch.
- **No value in output.** The journal, the error and a support bundle after a
  refused `apply` hold no value.

## 7. Docs

- `reference/secret-commands.md` or the secret schema reference: the check,
  and what a refusal names.
- `reference/commands.md`: the new `doctor` check.
- `CHANGELOG.md`: `### Added`.

## 8. Out of scope

- Removing `release verify`'s static checks.
- A check of the value inside the running container, which needs the image's
  cooperation.

## 9. Risks

- **A runtime whose resolved configuration omits a source.** Compose's
  `config` output is the configuration it runs; the generator's `-dryrun` is
  the command Quadlet runs. A bare `--env NAME` takes Podman's own
  environment at start, which the check reads as the manager's environment at
  `validate-runtime`, the environment the unit starts with under the same
  user manager.
- **Cost.** None new: both commands already run in `validate-runtime`. The
  `doctor` check runs them once more.

## 10. Unresolved questions

None. Each was ruled, or is an `ASSUMED` row the build may depart from.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `ASSUMED` | **Where the facts come from.** `Validate`, which already runs before `up`: Compose's `compose config --format json`, Quadlet's generator `-dryrun`. No new subprocess. `ports.Rendered` gains each service's resolved variable names and value fingerprints; values never leave the adapter. Was `OPEN`; ruled by the author 2026-11-30: as recommended. |
| 2 | `ASSUMED` | **The check.** Each variable an `env` secret delivers must resolve to the secret's fingerprint, the truncated hash `secret list` shows. On Quadlet, a `--env` naming a delivered variable fails it, since Podman applies `--env` over `--env-file`. Was `OPEN`; ruled by the author 2026-11-30: as recommended. |
| 3 | `ASSUMED` | **On a mismatch.** Refused before anything starts, naming the service and variable, never the value: `apply`, `update`, the re-create after a secret change, and `config apply`. `doctor` gains `secrets.env-delivered` for the running configuration. Was `OPEN`; ruled by the author 2026-11-30: as recommended. |
| 4 | `ASSUMED` | **Keeping values out.** The adapter fingerprints and drops each value; the `compose config` output is never streamed or logged; the runner's scrubber stays as a backstop. `Rendered.Config`'s comment is corrected. Was `OPEN`; ruled by the author 2026-11-30: as recommended. |
| 5 | `ASSUMED` | **`release verify`.** Its static checks stay, as an early warning where no runtime is installed; the runtime check is the one that decides. Was `OPEN`; ruled by the author 2026-11-30: as recommended. |
| 6 | `ASSUMED` | **Floor.** None: no manifest or schema change. Was `OPEN`; ruled by the author 2026-11-30: as recommended. |
| 7 | `ASSUMED` | A delivered variable that doesn't resolve at all is a mismatch, as one with another value is. |
| 8 | `ASSUMED` | **Phasing.** One PR, both runtimes, with its docs and changelog entry. |
| 9 | `ASSUMED` | **Refines decision 2.** The check compares full SHA-256 digests of the resolved value and the secret, held in memory and never printed. The 12-character fingerprint is only what a message shows, since 48 bits would let another value pass. |
| 10 | `ASSUMED` | *(2026-11-30, from the plan of P1)* **Departs from §5.1.** A bare Quadlet `--env NAME` naming a delivered variable is a mismatch outright: its value at start comes from the user manager's environment, which can't be read reliably at `validate-runtime`. RFC 0064 row 42 already refuses it statically. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 1, attempt 1, 2026-11-30T16:06:47Z). |
| 11 | `ASSUMED` | *(2026-11-30, from the plan of P1)* **Refines decision 3.** The refusal is a validation error, `ErrValidation`. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 3, attempt 1, 2026-11-30T16:06:47Z). |
| 12 | `ASSUMED` | *(2026-11-30, from the plan of P1)* **Refines decision 9.** The secrets' digests come from the secret store's loaded values, digested at the check and dropped. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 9, attempt 1, 2026-11-30T16:06:47Z). |
| 13 | `ASSUMED` | *(2026-11-30, from the build of P1)* **Refines decision 4.** Before `Rendered.Config` leaves the Compose adapter, the value of every variable an env file delivers, in every service's environment, is replaced by `sha256:` and its fingerprint; nothing else changes. `compose config` inlines every env file, so the raw output held the secrets. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 4, attempt 1, 2026-11-30T16:12:57Z). |
| 14 | `ASSUMED` | *(2026-11-30, from the build of P1)* **Refines decision 1.** The Quadlet `Validate` stages each service's env-file drop-in for the generator's dry run, so it prints the command Podman runs. On Podman 6.1.1 the drop-in's `--env-file` comes after the unit's own, and every `Environment=` is an `--env`. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 1, attempt 1, 2026-11-30T16:12:57Z). |
| 15 | `ASSUMED` | *(2026-11-30, from the build of P1)* **Departs from decision 1 on two paths.** `config apply`'s re-creates and `morzer restart` ran no `Validate`. They now validate once before re-creating, and only on an installation with an env file. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 3, attempt 1, 2026-11-30T16:12:57Z). |
| 16 | `ASSUMED` | *(2026-11-30, from the build of P1)* **Refines decision 3.** The bring-back after a failed update, and a restore's restart of what it stopped, are not checked. They up what ran before, and refusing there would leave the product down. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 3, attempt 1, 2026-11-30T16:12:57Z). |
| 17 | `ASSUMED` | *(2026-11-30, from the build of P1)* **Refines decision 7.** An optional secret that is unset delivers nothing and is not checked; the image's own default applies. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 7, attempt 1, 2026-11-30T16:12:57Z). |
| 18 | `ASSUMED` | *(2026-11-30, from the build of P1)* **Refines row 11.** The secret commands exit 2 with the refusal. An operation run by the engine (`apply`, `update`, `rollback`) reports it inside its compensated failure, exit 11, as it does every step after the render. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 3, attempt 1, 2026-11-30T16:17:16Z). |
| 19 | `ASSUMED` | *(2026-11-30, from the build of P1)* **Refines decision 5.** RFC 0064's static Quadlet checks don't read `PodmanArgs=`, which the generator copies into `podman run`. The runtime check is what refuses a delivered variable set there; measured on Podman 6.1.1, the container gets that value. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 5, attempt 1, 2026-11-30T16:35:02Z). |
| 20 | `ASSUMED` | *(2026-11-30, from the build of P1)* **Refines decision 3.** A refused re-create's compensation puts the secrets back and re-creates nothing, as `config apply`'s `recreate-services` already does after a refusal. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 3, attempt 1, 2026-11-30T16:35:02Z). |
| 21 | `ASSUMED` | *(2026-11-30, from the review of #471)* **Refines decision 1.** Compose prints each literal `$` of a value doubled in `docker compose config`, and the container gets one, measured on Compose 5.5.1. The adapter turns each `$$` back into `$` before it digests a value or writes its fingerprint into Config. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 1, attempt 2, 2026-11-30T17:15:07Z). |
| 22 | `ASSUMED` | *(2026-11-30, from the review of #471)* **Refines decision 1.** Only the words of a Quadlet `ExecStart` before the image are Podman's options. The generator writes the unit's `Exec=` words last and verbatim, with the image just before them, so an `--env` among them is the app's argument. Measured on Podman 6.1.1. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 1, attempt 2, 2026-11-30T17:15:07Z). |
| 23 | `ASSUMED` | *(2026-11-30, from the review of #471)* **Refines decision 1.** The Quadlet reader takes every spelling Podman's `run` parser does: `--env X`, `--env=X`, `-e X`, `-eX`, `-e=X` and `-e` in a shorthand cluster such as `-ie X`. The shorthands that take a value are `-a -c -e -h -l -m -p -u -v -w`. Measured on Podman 6.1.1. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 1, attempt 2, 2026-11-30T17:15:07Z). |
| 24 | `ASSUMED` | *(2026-11-30, from the review of #471)* **Refines decision 1.** An env file's line is read past leading spaces and tabs, as Podman reads it. The rest of the name is kept as written, so `TR =x` sets `TR `. Measured on Podman 6.1.1. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 1, attempt 2, 2026-11-30T17:15:07Z). |
| 25 | `ASSUMED` | *(2026-11-30, from the review of #471)* **Refines decision 3.** `doctor`'s `secrets.env-delivered` fails on a Validate error that is a validation refusal. It warns only when the runtime or its tools cannot answer. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 3, attempt 2, 2026-11-30T17:15:07Z). |
| 26 | `ASSUMED` | *(2026-11-30, from the review of #471)* **Refines decision 7.** A required secret delivered as a variable with no value is refused, with a hint to set it. After `secret remove --force` nothing renders it, so its env file still holds the old value, and `restart` would re-create services on it. Only an unset optional secret is skipped. Also refines row 17. See [logs/rfc-0067-p1.md](../logs/rfc-0067-p1.md) (decision 7, attempt 2, 2026-11-30T17:15:07Z). |

## 12. Phasing

- **P1 — the check on both runtimes, and in `doctor`.** Decisions 1–9.
  *(2026-11-30: P1 was built.)*
