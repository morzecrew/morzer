# RFC 0064 — A secret delivered as an environment variable

- **Status:** ✅ Complete — P1 built 2026-11-29. Decisions 16–22 record what
  the build settled and added, and 23–43 what its review found, from
  [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md). ~~📝 Draft —~~ Proposed
  2026-11-29 from #448, and ruled by the author the same day: decisions 1–5
  and 7 as recommended, and decision 6 left to the build. Decision 13, found
  in review, is left to the build too. ~~One PR builds it.~~
- **Scope:** A field on a secret's declaration, `env`, naming the variable the
  services it lists get its value as, and how each runtime hands the value
  over: a per-service env file morzer renders beside the secret files, named
  by a new Compose variable, or by morzer's own Quadlet drop-in. Contract
  changes: one secret schema field with a minimum manager version, and one new
  family in the Compose interpolation ABI. No change to how a secret is stored,
  rendered as a file, or reaches a template, and no change to a release that
  does not use the field.
- **Related:** [`internal/domain/secret.go`](../internal/domain/secret.go)
  (`SecretDeclaration`, `SecretOwnerMinManagerVersion`);
  [`internal/release/load.go`](../internal/release/load.go) (the secret
  schema's floor);
  [`internal/ports/compose_abi.go`](../internal/ports/compose_abi.go)
  (`ComposeVars`, `ComposeVarPatterns`);
  [`internal/adapters/runtime/compose/bundle.go`](../internal/adapters/runtime/compose/bundle.go)
  (`ReadBundle`);
  [`internal/adapters/runtime/quadlet/install.go`](../internal/adapters/runtime/quadlet/install.go)
  (`dropInFor`);
  [`internal/cli/secret.go`](../internal/cli/secret.go) (`restartDependents`);
  [0032](0032-secrets-a-non-root-container-can-read.md) (`owner`, the last field
  added to a declaration);
  [`pages/docs/explanation/secrets.md`](../pages/docs/explanation/secrets.md)
  ("Files, not environment").
- **Discussion:** #448.
- **Origin:** packaging stock images as cover sites, where a monitoring app's
  image has no shell and reads its admin password from the environment alone
  (#448).

---

## 1. Summary

A secret's declaration names the variable its services get it as:

```yaml
secrets:
  - name: admin_password
    required: true
    generator: {kind: password, length: 32}
    services: [app]
    env: USER_PASSWORD
```

morzer renders, beside the secret files, one env file per service that takes
such a secret, holding `USER_PASSWORD=<value>`. On Compose the bundle names it
with a variable morzer sets, `env_file: ${<PRODUCT>_ENV_FILE_APP}`. On Quadlet
morzer's own drop-in adds it to the unit. A change to the secret re-creates
the services that take it. The secret is still rendered as a file as well.

## 2. Motivation

A secret reaches a service only as a file: Compose gets
`<PRODUCT>_SECRETS_DIR`, and templates get `.Secrets`, a name-to-path map with
no values. Many stock images read a password only from an environment
variable. They have no `*_FILE` variant, and no shell to read a file at start.
A bundle for one has three bad choices today (#448):

- a plain parameter, which is not encrypted at rest and shows in
  `config get` and in desired-state documents;
- a wrapper image or entrypoint, so the bundle no longer runs the image its
  project publishes;
- a secret whose value the operator writes in env-file form, `VAR=value`, read
  with `env_file: ${<PRODUCT>_SECRETS_DIR}/<name>`. It works only when the
  operator gets the format right, and never for a generated secret.

The docs say "Files, not environment" on purpose: `docker inspect` prints a
container's environment (`explanation/secrets.md:23-27`). That stays the
default. This RFC is for images that offer nothing else.

## 3. Current state

- **The declaration.** `SecretDeclaration` has `name`, `description`,
  `required`, `generator`, `file`, `services`, `rotation_period` and `owner`
  (`secret.go:137-158`). `services` are the services a change restarts.
- **The floor pattern.** A schema that uses `owner` needs manager 0.6.0,
  checked when the schema loads, because an older manager decodes it strictly
  and would call the field unknown (`load.go:263-277`).
- **The Compose ABI.** A Compose file may interpolate a fixed set of
  `<PRODUCT>_` variables and two families named from the manifest,
  `IMAGE_<NAME>` and `PARAM_<NAME>`, and nothing else
  (`compose_abi.go:3-39`). An image key becomes its suffix by upper-casing it
  and turning `-` and `.` into `_` (`ops.go:1638-1644`).
- **What `release verify` reads of a Compose project.** `ReadBundle` reads the
  Compose files themselves, with no Docker. It reports the services they
  define and the variables they interpolate (`bundle.go:25-34`,
  `runtime.go:681-691`).
- **Quadlet.** morzer writes a drop-in for every installed unit: a definition
  label for a container, and `[Service] EnvironmentFile=` for the parameter
  copy (`install.go:95-115`). A bundle's own `EnvironmentFile=` under a
  variable is refused, because Quadlet resolves it against the unit directory
  (`validate.go:131-138`), so a vendor cannot point a unit at a file morzer
  renders.
- **What a change restarts.** `restartDependents` renders and then runs the
  runtime's `Restart` on the declared services (`secret.go:456-580`). On
  Compose that is `compose restart` (`compose.go:556-562`), which keeps the
  container and so the environment it was created with.
- **Redaction.** The secret values are registered with the redactor
  (`inspect.go:190-200`), and the subprocess runner strips known values from
  what `docker` writes (`explanation/secrets.md:35-41`). A value in an env file
  is the secret's own value.

## 4. Goals / Non-goals

**Goals**

- A stock image that reads a password from the environment alone runs as
  published, with the password generated, encrypted at rest and rotated like
  any other secret.
- No Compose file is rewritten: the vendor writes `env_file:`, as they write
  every other path morzer hands them.
- The exposure is stated where the vendor and the operator will see it.

**Non-goals**

- Making the environment the default, or recommending it. The file stays the
  way a secret reaches a service, and the docs keep saying why.
- Arbitrary environment templating, such as building a URL around a secret.
  One variable carries one secret's value.
- Hiding the value from `docker inspect`. Nothing can.

## 5. Design

### 5.1 The field

`env` on a declaration is a variable name, `[A-Za-z_][A-Za-z0-9_]*`. It needs
a non-empty `services`, the services the value is delivered to, which are
already the ones a change restarts. The schema refuses two declarations giving
one service the same variable. The file under the render directory is still
written, so `.Secrets` and `<PRODUCT>_SECRETS_DIR` keep working for the same
secret.

### 5.2 The env file

For each service that takes at least one `env` secret, morzer renders
`<RunDir>/env/<service>.env`, beside the secret files on the same tmpfs, or on
disk on a Mac behind the same FileVault gate. It holds one `VAR=value` line
per secret, sorted by variable. An optional secret that is unset has no line,
so the image's own default applies, as with the variable unset.

The file is mode 0400 and owned by the manager. The runtime's CLI reads it,
not the container: Compose and Podman read an env file before the container
exists. So the declaration's `owner` does not apply to it, and on a Mac no
file sharing is needed.

A value holding a newline or a NUL cannot be written as one line, so it is
refused: by `secret set` and `secret edit` for a secret declaring `env`, and
again when the file renders. Generated values never hold either.

A value must reach the container byte for byte, and the two runtimes read an
env file differently. Compose interpolates `$` in an unquoted or double-quoted
value, so `pw-$HOME` would arrive changed; a single-quoted value is literal but
cannot hold a `'`. Podman's `--env-file` takes the rest of the line as it is.
How the file is written for each runtime is decided by the build against real
Compose and Podman (decision 13). A value the chosen form cannot carry is
refused when it is set, as a newline is.

### 5.3 Compose

morzer sets `<PRODUCT>_ENV_FILE_<SERVICE>` for each service that has an env
file. The suffix is the service name upper-cased, with `-` and `.` turned into
`_`, as an image key's is. The vendor names it under the service:

```yaml
services:
  app:
    image: ${DEMO_IMAGE_APP}
    env_file: ${DEMO_ENV_FILE_APP}
```

`release verify` refuses a service in `env` that the Compose files do not
define, and one whose variable they never interpolate, from what `ReadBundle`
already reads. It refuses two services whose names map to one suffix. Compose
gives a service's `environment:` precedence over its `env_file:`, even with an
empty value, so verify also refuses a service whose `environment:` names a
variable an `env` secret delivers to it: `ReadBundle` reads the key as well.

### 5.4 Quadlet

morzer's drop-in for a container unit whose service takes an `env` secret adds
`[Container] EnvironmentFile=` with the env file's absolute path. The vendor
writes nothing. A bundle that names the file itself is already refused
(`validate.go:131-138`).

### 5.5 A change

A change to a secret declaring `env` re-creates the services that take it on
Compose, rather than restarting them, because a restarted container keeps the
environment it was created with. That holds on every path that restarts for a
changed secret: `restartDependents`, behind `secret set`, `generate`,
`rotate`, `edit` and `remove` (`secret.go:576`), and `config apply`'s
`stepRestartForSecrets` (`config_apply.go:787-795`), which a secret-only
change and a desired-state document's secrets take. On Quadlet a start runs a new container, so a
restart reads the file again. Neither has been measured here, and the build
checks both against a real runtime.

### 5.6 Exposure

The value is in the container's environment, which `docker inspect`, `podman
inspect` and anything in the container that dumps its environment can read.
`release verify` warns for each declaration with `env`, saying so. The secrets
reference and the explanation page say so too, and say to prefer a file
whenever the image takes one.

### 5.7 Older managers

A schema using `env` needs manager 0.20.0, checked when the schema loads, as
`owner` is.

## 6. Tests

- **The schema.** `env` passes with `services`. It is refused with an invalid
  name, with no `services`, when two declarations give one service the same
  variable, and below the floor. Red today: the field is unknown.
- **The file.** It holds one line per `env` secret the service takes, is 0400
  and the manager's, leaves an unset optional secret out, and is rewritten on a
  change. Each value with a newline or NUL is refused at set, at edit and at
  render.
- **Compose.** `release verify` refuses an undefined service, a variable the
  files never interpolate, two names mapping to one suffix, and a service
  whose `environment:` names the variable. A real Compose
  run passes a value holding `$`, `'`, `"` and `\` through `env_file:`
  unchanged, and so does Podman's `EnvironmentFile=`. A changed secret re-creates the
  service, through `secret set` and through a secret-only `config apply`, and
  the new container has the new value. Red today.
- **Quadlet.** The drop-in names the file. On real Podman, the unit's
  container has the value, and a restart after a change has the new one.
- **Redaction.** A support bundle and the logs of an installation with an
  `env` secret hold no value.
- **The missing file.** What decision 6 settles, on real Compose.

## 7. Docs

- `reference/manifest.md`, "The secret schema": `env`, the env file, the
  newline refusal, the floor and the exposure.
- `reference/hooks.md`, where the Compose variables are listed, and
  `reference/release-commands.md`, where `release verify` names the families:
  `<PRODUCT>_ENV_FILE_<SERVICE>`.
- `reference/secret-commands.md`: a change re-creates a service that takes an
  `env` secret.
- `explanation/secrets.md`: "Files, not environment" gains the exception and
  its cost.
- `CHANGELOG.md`: `### Added`.

## 8. Out of scope

- Generating a Compose override that adds `env_file:` for the vendor. It would
  be new machinery, and it is the one place morzer would rewrite a vendor's
  project.
- `environment:` entries built from several secrets or parameters.
- Hooks and tasks, which already get secrets through their own ABI.

## 9. Risks

- **The value leaks.** It is visible to `inspect`, and an image may log its
  environment at start. The warning and the docs say so, and the redactor
  strips the value from what morzer itself writes, except a value shorter than
  its six-character floor (`logging.go:98-99`, `:161`), as for any secret. A
  generated value is never that short. Nothing stops the image.
- **A reboot clears the tmpfs before the files render again.** A Compose
  command that loads the project could then fail on a missing `env_file`.
  Decision 6 is left to the build for this reason.
- **A service is re-created where it was restarted before.** A re-create is
  slower and replaces the container. It is what a changed environment needs.

## 10. Unresolved questions

Decisions 6 and 13, left to the build.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `ASSUMED` | **How Compose gets the file.** A new variable, `<PRODUCT>_ENV_FILE_<SERVICE>`, which the vendor writes into their Compose file as `env_file:`. morzer never rewrites the project's Compose files, and `release verify` refuses a service whose variable the files never interpolate. A generated override file was the alternative, and is new machinery. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 2 | `ASSUMED` | **How Quadlet gets it.** morzer's own drop-in adds `EnvironmentFile=`. The vendor cannot, because a variable path there is refused. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 3 | `ASSUMED` | **Values.** A value holding a newline or a NUL is refused, when it is set and when it renders. Generated values never hold either. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 4 | `ASSUMED` | **A change.** The services that take the secret are re-created on Compose, since a restart keeps the old environment. On Quadlet a restart reads the file again. Neither is measured here; the build checks both. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 5 | `ASSUMED` | **Exposure.** `release verify` warns that the value is visible to `docker inspect`, and the docs say so. The values are the secrets' own, which the redactor already strips from what morzer writes, the support bundle included. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 6 | `OPEN` | **The env file missing when a Compose command loads the project**, as after a reboot clears the tmpfs and before secrets render again. Whether that fails, and what morzer does about it, is decided by the build on real Compose. Ruled by the author 2026-11-29: left to the build. |
| 7 | `ASSUMED` | **The floor.** A schema using `env` needs manager 0.20.0, checked when the schema loads, as `owner` is. Was `OPEN`; ruled by the author 2026-11-29: as recommended. |
| 8 | `ASSUMED` | The env file is mode 0400 and owned by the manager, whatever the declaration's `owner`: Compose and Podman read it before the container exists, and on a Mac it needs no file sharing. |
| 9 | `ASSUMED` | One env file per service, `<RunDir>/env/<service>.env`, with one line per secret sorted by variable. Two declarations giving one service the same variable are refused. The secret's own file is still rendered. |
| 10 | `ASSUMED` | An optional secret that is unset has no line in the env file, so the image's own default applies. |
| 11 | `ASSUMED` | The variable's suffix is the service name upper-cased, with `-` and `.` turned into `_`, as an image key's is. Two services mapping to one suffix are refused by `release verify`. |
| 12 | `ASSUMED` | **Phasing.** One PR, both runtimes, with its docs and changelog entry. |
| 13 | `OPEN` | **How the env file is written, so each runtime passes a value byte for byte.** Compose interpolates `$` in an unquoted or double-quoted value, and a single-quoted one cannot hold a `'`; Podman's `--env-file` reads a line as it is. The form per runtime, and whether it needs a newer Compose, is decided by the build on real runtimes. A value the chosen form cannot carry is refused when it is set, as a newline is (decision 3). |
| 14 | `ASSUMED` | `release verify` refuses a service whose Compose `environment:` names a variable an `env` secret delivers to it, since `environment:` wins over `env_file:` even when empty. |
| 15 | `ASSUMED` | **Refines decision 4.** The re-create covers every path that restarts for a changed secret: `restartDependents` and `config apply`'s `stepRestartForSecrets`, which both call `RestartServices` today. |
| 16 | `ASSUMED` | *(2026-11-29, from the build)* **Settles decision 13.** The env file is written per runtime: `VAR="value"` with `\`, `"` and `$` escaped by a backslash for Compose, which interpolates an unquoted value, and `VAR=value` as is for Quadlet, since Podman takes the rest of the line literally. A value holding a NUL, a line feed or a carriage return is refused. No newer Compose is needed, and the vendor keeps the short `env_file` syntax. Measured on Compose 5.5.1 and Podman 6.1.1. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 13, attempt 1, 2026-11-29T20:20:52Z, resolved). |
| 17 | `ASSUMED` | *(2026-11-29, from the build)* **Settles decision 6.** A missing env file is left to fail the Compose command that loads the project: `compose config` and `compose up` refuse it, so nothing starts without its secret, while `required: false` would start the service without it. `apply --startup` renders before anything starts at boot. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 6, attempt 1, 2026-11-29T20:20:52Z, resolved). |
| 18 | `ASSUMED` | *(2026-11-29, from the build)* **Refines decision 15.** `RestartServices` re-creates the services that take an `env` secret through `Runtime.Up` with `Services` and `ForceRecreate`, and restarts the rest. The runtime port gains no method; the plan's `Recreate` was not needed. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 15, attempt 1, 2026-11-29T20:24:33Z, the port already re-creates). |
| 19 | `ASSUMED` | *(2026-11-29, from the plan of the build)* **Refines decision 9.** `Deps.RenderSecrets` writes the env files after the secret files, so every render path writes both. A service that takes no `env` secret gets no env file and no `ENV_FILE` variable. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 9, attempt 1, 2026-11-29T20:14:52Z, where the files render). |
| 20 | `ASSUMED` | *(2026-11-29, from the build)* **Refines decisions 2 and 15.** `ports.RuntimeConfig` gains `EnvFiles`, each service that takes an `env` secret mapped to its env file. The Compose variable is built from it, the Quadlet drop-in reads it, and `RestartServices` re-creates what it names. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 2, attempt 1, 2026-11-29T20:21:32Z, EnvFiles). |
| 21 | `ASSUMED` | *(2026-11-29, from the build)* **Refines decision 3.** `secret set` and `secret edit` refuse a value no env file can carry before storing it. `config apply` and a desired-state document are refused by their render step, which puts every value back. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 3, attempt 1, 2026-11-29T20:21:32Z, the set paths). |
| 22 | `ASSUMED` | *(2026-11-29, from the build)* **Refines decision 13.** Each runtime adapter writes its own line through an optional `ports.EnvFileFormatter`. A runtime without one refuses an `env` secret. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 13, attempt 1, 2026-11-29T20:49:02Z, EnvFileFormatter). |
| 23 | `ASSUMED` | *(2026-11-29, from the review of #464)* **Refines decision 9.** A declaration with `env` refuses a service that is not one path segment, and the path builder refuses one too, so no service name puts an env file outside the run directory. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 9, attempt 2, 2026-11-29T21:30:50Z, a service name that escaped). |
| 24 | `ASSUMED` | *(2026-11-29, from the review of #464)* **Refines decision 3.** A declaration with `env` refuses a password alphabet holding a NUL, a line feed or a carriage return, and `secret generate` and `secret rotate` refuse such a generator before anything is stored: a generated value holds one if its alphabet does. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 3, attempt 2, 2026-11-29T21:30:50Z, the generator's alphabet). |
| 25 | `ASSUMED` | *(2026-11-29, from the review of #464)* **Refines decision 2.** The drop-in of a Quadlet one-shot's copy of a unit names the service's env file under `[Container]`, as the unit's own does, so a migrate or a task runs with its env secrets. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 2, attempt 2, 2026-11-29T21:30:50Z, a one-shot). |
| 26 | `ASSUMED` | *(2026-11-29, from the review of #464)* **Refines decision 2.** A Quadlet unit's definition hash includes its service's env file, so a release that starts or stops giving a service an env secret re-creates it at the next `Up`. A unit with none hashes as before. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 2, attempt 2, 2026-11-29T21:30:50Z, the definition hash). |
| 27 | `ASSUMED` | *(2026-11-29, from the review of #464)* **Refines decision 1.** `release verify` reads each Compose service's own `env_file:` entries, in both spellings, and refuses a service whose `env_file:` does not interpolate its variable; one interpolated anywhere else delivers nothing. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 1, attempt 2, 2026-11-29T21:30:50Z, the service's own env_file). |
| 28 | `ASSUMED` | *(2026-11-29, from round 2 of the review of #464)* **Refines decision 14.** `release verify` resolves `extends`, in the same file and in a `file:` inside the bundle, before it reads a service's `environment:` and `env_file:`, since Compose merges them in and an inherited entry wins over the env file. One whose file leaves the bundle or is interpolated is not followed. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 14, attempt 3, 2026-11-29T23:10:16Z, extends). |
| 29 | `ASSUMED` | *(2026-11-29, from round 2 of the review of #464)* **Refines decisions 1 and 6.** `release verify` refuses an `env_file:` entry naming a managed env file with `format: raw`, which keeps the quotes the file is written with, or `required: false`, which starts the service without its secret while the file is missing. The short form and the long form with neither are accepted. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 1, attempt 3, 2026-11-29T23:10:16Z, raw and required). |
| 30 | `ASSUMED` | *(2026-11-29, from round 2 of the review of #464)* **Refines decision 2.** `ports.RuntimeConfig` gains `EnvFileVariables`, each env file's variable names, and a Quadlet unit's definition hash includes them, names and never values since the hash is a label, so a release renaming a secret's variable re-creates the service. A unit with no env file hashes as before. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 2, attempt 3, 2026-11-29T23:10:16Z, the variable names). |
| 31 | `ASSUMED` | *(2026-11-29, from round 2 of the review of #464)* **Refines decision 14.** On Quadlet, `release verify` and the runtime's own validation refuse a unit whose `Environment=` sets a variable an env secret delivers to its service: Podman applies `--env` over `--env-file` whatever their order, measured on Podman 6.1.1. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 14, attempt 3, 2026-11-29T23:10:16Z, Quadlet's Environment=). |
| 32 | `ASSUMED` | *(2026-11-29, from round 2 of the review of #464)* **Refines decision 1.** `ports.BundleFiles` gains `NamesEnvFiles`, set by a reader whose files name each env file through a variable, which Compose's does and Quadlet's does not, and `release verify` reads it rather than the runtime's name, which RFC 0023 decision 7 forbids branching on. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 1, attempt 3, 2026-11-29T23:18:34Z, the branch on the runtime's name). |
| 33 | `ASSUMED` | *(2026-11-30, from round 3 of the review of #464)* **Refines decision 14.** `release verify` refuses a service that takes an env secret and `extends` one in a file it cannot follow, outside the bundle, absolute or interpolated, rather than accept an environment it cannot read. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 14, attempt 4, 2026-11-30T11:20:48Z, an extends not followed). |
| 34 | `ASSUMED` | *(2026-11-30, from round 3 of the review of #464)* **Refines decision 1.** An `env_file:` entry names a managed env file only when its whole path is the variable, `${VAR}` or `$VAR`; every other entry is another file. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 1, attempt 4, 2026-11-30T11:20:48Z, the exact reference). |
| 35 | `ASSUMED` | *(2026-11-30, from round 3 of the review of #464)* **Refines decision 14.** `release verify` reads each `env_file:` entry after a service's managed one, since Compose applies them in order and a later one wins, measured on Compose 5.5.1: a static file inside the bundle that sets a delivered variable, another service's managed file delivering one from a different secret, and an entry verify cannot read are refused. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 14, attempt 4, 2026-11-30T11:20:48Z, a later env file). |
| 36 | `ASSUMED` | *(2026-11-30, from round 3 of the review of #464)* **Refines decision 14.** On Quadlet, an empty `Environment=` clears the names before it, as systemd and Podman reset the list, measured through Quadlet on Podman 6.1.1. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 14, attempt 4, 2026-11-30T11:20:48Z, an empty Environment=). |
| 37 | `ASSUMED` | *(2026-11-30, from round 3 of the review of #464)* **Refines decision 9.** A secret's `env` may not be a name the manager sets in a migrate or a task run, applied over the env file on both runtimes: one `ServiceEnvVars` sets under the release's prefix, or one starting `MORZER_INPUT_`. The schema refuses it when it loads. Other names under the prefix stay open. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 9, attempt 4, 2026-11-30T11:20:48Z, the one-shot's own variables). |
| 38 | `ASSUMED` | *(2026-11-30, from round 3 of the review of #464)* **Refines decisions 1 and 6.** `format: raw` and `required: false` are refused on every `env_file:` entry that names any managed env file, and a service must still name its own. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 1, attempt 4, 2026-11-30T11:20:48Z, any managed file). |
| 39 | `ASSUMED` | *(2026-11-30, from round 3 of the review of #464)* **Refines decision 1.** The env-file checks skip a service the read files do not define, as the check that a secret's services exist does. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 1, attempt 4, 2026-11-30T11:20:48Z, a service the files hide). |
| 40 | `ASSUMED` | *(2026-11-30, from round 4 of the review of #464)* **Refines decision 14.** The `env_file:` entries a service inherits through `extends` come before its own, as Compose applies them, measured on Compose 5.5.1, so the service's own come last and win. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 14, attempt 5, 2026-11-30T11:53:41Z, the inherited order). |
| 41 | `ASSUMED` | *(2026-11-30, from round 4 of the review of #464)* **Refines decision 14.** A static env file's names are read as Compose reads them: a name ends at the first `=` or `:`, after an optional `export`, with whitespace and `#` comments skipped, measured on Compose 5.5.1. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 14, attempt 5, 2026-11-30T11:53:41Z, Compose's delimiters). |
| 42 | `ASSUMED` | *(2026-11-30, from round 4 of the review of #464)* **Refines decision 14.** On Quadlet, a bare name in `Environment=` counts as setting the variable: it becomes `podman --env NAME`, which forwards the host's value over the env file, measured on Podman 6.1.1. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 14, attempt 5, 2026-11-30T11:53:41Z, a bare name). |
| 43 | `ASSUMED` | *(2026-11-30, from round 4 of the review of #464)* **Refines decision 14.** On Quadlet, `Environment=` is split as Quadlet splits it, pinned by its generator's `--dryrun` on Podman 6.1.1: a backslash escapes the next character in and out of quotes, hex and octal escapes decode, quotes join mid-word, and a line with an escape Quadlet does not take is dropped and sets nothing. See [logs/rfc-0064-p1.md](../logs/rfc-0064-p1.md) (decision 14, attempt 5, 2026-11-30T11:53:41Z, Quadlet's splitting). |

## 12. Phasing

- **P1 — the field and both runtimes.** The schema field and its rules, the
  env file, the Compose variable and its checks, the Quadlet drop-in, the
  re-create on a change, the docs and a changelog entry. Decisions 1–15.
  *(2026-11-29: P1 was built.)*
