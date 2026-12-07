# RFC 0080 — Values a release reads about its host and runtime, and files per platform

- **Status:** 📝 Draft — design ruled, P2 **not scheduled**. Proposed
  2026-12-05 for #528 and ruled by the author the same day: decisions 1–7,
  each its lean. Rows 14 to 20 were proposed by review of #553 and ruled
  as leaned. P1 shipped in #620, which RFC 0074's P2 waited for. Decisions
  21 to 29 record what its build and reviews added, from
  [logs/rfc-0080.md](../logs/rfc-0080.md), accepted by the author in #621.
  P2, files per platform, is independent of RFC 0074 and can start now.
- **Scope:** Gives a release three values it cannot read today, and a way to
  leave a file out on a platform. Templates get `.Host.Platform`,
  `.Host.Architecture` and `.Installation.Runtime`. Compose interpolation
  gets `<PRODUCT>_PLATFORM` and `<PRODUCT>_ARCHITECTURE`, and the hook ABI
  gets those two and `<PRODUCT>_RUNTIME`. An entry of a runtime's `files`
  list, and a `configuration[]` entry, may name the platforms it applies to.
  It covers the names and values, where each is set, how `release verify`
  checks them, the manifest shape and its JSON Schema, and the floor an older
  manager refuses. **Contract changes:** one field in the render context and
  one in its installation view; two Compose variables; three hook variables;
  a mapping form for a `files` entry and a `platforms` key on a
  `configuration[]` entry; a `min_manager_version` floor for each phase
  (decision 16). **Out of scope:**
  any other fact about the machine (hostname, OS version, memory); the
  variables inside a container (decision 9); per-platform profiles, which RFC
  0055 decision 3 already gives; and the native runtimes, which are RFC 0074.
- **Related:** [`internal/ports/render.go`](../internal/ports/render.go)
  (`TemplateData`, `TemplateFields`);
  [`internal/adapters/render/gotemplate/render.go`](../internal/adapters/render/gotemplate/render.go)
  (`installationView`, `newView`);
  [`internal/adapters/render/gotemplate/synthetic.go`](../internal/adapters/render/gotemplate/synthetic.go)
  (`SyntheticData`); [`internal/lifecycle/ops/ops.go`](../internal/lifecycle/ops/ops.go)
  (`templateData`, `runtimeConfig`, `hookEnv`);
  [`internal/ports/compose_abi.go`](../internal/ports/compose_abi.go)
  (`ComposeVars`); [`internal/ports/hooks.go`](../internal/ports/hooks.go)
  (`HookEnv`, `HookEnvVars`, `ServiceEnvVars`);
  [`internal/domain/manifest.go`](../internal/domain/manifest.go)
  (`RuntimeDecl`, `ConfigurationFile`, `KnownPlatforms`, `RunsOn`);
  [`internal/release/load.go`](../internal/release/load.go)
  (`checkDerivedValuesFloor`); [`internal/cli/release.go`](../internal/cli/release.go)
  (`checkRuntimeFiles`, `checkTemplatesRender`);
  [`internal/schema/schema.go`](../internal/schema/schema.go);
  [`pages/docs/reference/variables.md`](../pages/docs/reference/variables.md);
  [0023](0023-runtimes-beyond-compose.md) (one `files` key for every
  runtime); [0055](0055-macos-as-a-host-for-an-installation.md) (platforms,
  and profiles narrowed to them);
  [0065](0065-values-a-template-derives-from-the-installation.md) (values a
  template derives, and the floor this one copies);
  [0074](0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows.md)
  (the native runtime, whose P2 waits for this);
  [0075](0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot.md)
  (boot steps, whose environment is the hook ABI's). RFC 0079, Windows as a
  host (#534), adds `windows` to the platforms. Issue #528;
  morzecrew/dotdash's client, the reference case.
- **Discussion:** #528, and the PR that proposes this RFC.

---

## 1. Summary

A release serving Linux and macOS can tell where it landed. A template reads
`.Host.Platform` (`linux` or `darwin`), `.Host.Architecture` (`amd64` or
`arm64`) and `.Installation.Runtime` (`compose`, `quadlet`, and RFC 0074's
`launchd` and `scm`). A Compose file reads `<PRODUCT>_PLATFORM` and
`<PRODUCT>_ARCHITECTURE`, and a hook reads those and `<PRODUCT>_RUNTIME`.

A runtime's `files` list may hold `{file: compose/killswitch.yaml, platforms:
[linux]}` beside plain paths, and a `configuration[]` entry may carry
`platforms:`. On another platform that file is not layered and that entry is
not rendered. Each list keeps its order. `release verify` checks every entry
whatever its platforms, and `--render-check` renders each template once per
runtime and platform the release can run on. A release that uses any of this
declares a manager floor, which load enforces for the manifest and the
templates, and `release verify` for the Compose files.

## 2. Motivation

- **One release serves two platforms and cannot tell which it is on.** Since
  0.18.0 `requirements.platforms` can list both, and `runtimes.<r>.platforms`
  restricts a profile to one (RFC 0055 decision 3). But a profile is the
  operator's choice, not the host's, and nothing the release renders, layers
  or runs can ask which platform it landed on (#528).
- **The reference case carries a container that does nothing on a Mac.**
  morzecrew/dotdash's client has a `killswitch` service in its base Compose
  file, root with `NET_ADMIN` on the host network, that clears the `tun`
  profile's routing rules and nftables table and then idles. On a Mac the
  host network is Docker Desktop's VM, where it finds nothing to clear, but
  it still starts. Its Compose file says why: "it stays, as morzer gives a
  Compose file no platform to leave it out by", and its docs tell Mac users
  the idle container is expected.
- **Any release serving both platforms meets this.** A host-metrics exporter
  reading `/proc` only makes sense on Linux. A path, a socket or a setting
  differs on macOS.
- **The native runtime needs it.** Under RFC 0074 one release runs under
  Compose on Linux and under launchd on a Mac, and one `config.json.tmpl`
  writes a Linux TUN inbound for the first and a utun inbound for the second.
  RFC 0074's P2 waits for these values (its §5.6).
- **What was tried** (#528). Making the kill switch a profile: its cleanup
  must run whenever `tun` is off, so it cannot depend on an operator
  remembering a profile. A hook that stops the container on darwin: it races
  `up`, and `status` reports a service stopped by design as down.
  `deploy.replicas: ${VAR:-1}`: it needs a platform variable in the first
  place. Documenting it: it works, at a container per Mac and a paragraph per
  bundle.

## 3. Current state

Measured on `main` at `06d5d432`, 2026-12-05.

- **The render context has no host and no runtime.** `TemplateData`
  ([`render.go:42-67`](../internal/ports/render.go)) is `Installation`,
  `Release`, `Profiles`, `Paths`, `Secrets`, `Domains` and `Parameters`.
  `templateData` puts the whole installation record in it
  ([`ops.go:1839`](../internal/lifecycle/ops/ops.go)), but a template reads a
  view: `installationView` holds `ID`, `Product`, `Profiles`, `Domains`,
  `Domain` and `URL`, "deliberately less than the installation holds:
  identity and addressing, not policy, parameters or machine identity"
  ([`gotemplate/render.go:184-246`](../internal/adapters/render/gotemplate/render.go)).
  So `.Installation.Runtime` does not resolve today.
  [`variables.md`](../pages/docs/reference/variables.md) "The render
  context" (`:115-129`) documents the same names, and says templates have no
  access to the process environment (`:273-276`). `TemplateFields()` lists
  the top-level names by reflection, and `tools/docscheck` holds the page to
  it (`render.go:118-130`).
- **The runtime is recorded, and empty on old installations.**
  `Installation.Runtime` arrived in schema 9 and never changes (RFC 0023
  decision 3). It is empty on an installation created before then, and
  deliberately not backfilled ([`installation.go:373-398`](../internal/domain/installation.go)).
  `RuntimeName()` reads empty as `LegacyRuntimeName`, `compose`
  (`installation.go:319-324`, [`manifest.go:614`](../internal/domain/manifest.go)).
- **The platform is known, and nothing passes it on.** `Deps.platform()` is
  `runtime.GOOS` unless a test injects one (`ops.go:188-191`, `:559-566`),
  and it checks a selection's profiles against their platforms
  (`ops.go:1612-1618`).
- **Architecture names are already Go's.** `requirements.architectures` is
  compared with `runtime.GOARCH` as written, by the fatal
  `system.architecture` check
  ([`preflight.go:168-189`](../internal/lifecycle/preflight/preflight.go)),
  and the manifest reference gives `[amd64, arm64]` as its example.
  `self-update` builds for `linux/amd64`, `linux/arm64` and `darwin/arm64`
  ([`self_update.go:82-86`](../internal/lifecycle/ops/self_update.go)).
- **Compose interpolation has a fixed list.** `runtimeConfig` sets
  `<PRODUCT>_DATA_DIR`, `_SECRETS_DIR`, `_CONFIG_FILE`, `_RELEASE_DIR`,
  `_VERSION`, `_PROFILE` and, with a domain, `_DOMAIN` (`ops.go:1672-1687`),
  and the families `IMAGE_<NAME>`, `PARAM_<NAME>` and `ENV_FILE_<SERVICE>`.
  The published list is `ComposeVars`
  ([`compose_abi.go:18-42`](../internal/ports/compose_abi.go)), and
  docs-check fails when it and `variables.md` disagree in either direction
  ([`docscheck/main.go:660-690`](../tools/docscheck/main.go)).
- **`release verify` judges two families in a runtime file.** A variable in
  the product's namespace that is neither `IMAGE_` nor `PARAM_` "falls back to
  its default everywhere, which may be what was meant", and is not judged
  ([`release.go:595-598`, `:632`](../internal/cli/release.go)). So a Compose
  file that reads `<PRODUCT>_PLATFORM` loads on an older manager, which leaves
  it unset.
- **The hook ABI has no platform.** `HookEnv`
  ([`ports/hooks.go:56-106`](../internal/ports/hooks.go)) and `HookEnvVars`
  (`:136-183`) set the product, ids, phase, versions, paths, log level,
  domains, URL, parameters, `DRY_RUN`, `RESULT_FD` and the runtime's own
  extras. "Adding a variable is a minor change" (`:53-55`). `ServiceEnvVars`
  strips host paths, parameters, extras and domains for a migrate or task
  container (`:193-201`).
- **A runtime's files are plain paths in layering order.** `RuntimeDecl.Files`
  is a `[]string` (`manifest.go:450-487`). `filesFor` puts the base files
  first and then each selected profile's, and takes no platform: "which files
  a selection layers does not depend on where it runs"
  (`manifest.go:502-520`). `runtimeConfig` checks the selection against no
  platform, on purpose, so that reading, stopping and removing work whatever
  the selection is (`ops.go:1649-1658`). Compose gets one `--file` per entry,
  in order ([`compose.go:88-108`](../internal/adapters/runtime/compose/compose.go)).
- **A `configuration[]` entry is a template, a target and a mode**
  (`manifest.go:731-735`), checked at `manifest.go:1957-1966`. Two entries
  naming one target are refused at render, not at load
  ([`apply.go:640-646`](../internal/lifecycle/ops/apply.go)). Entries are read
  in eleven places: render (`apply.go:552`, `:665`), the support bundle
  (`support.go:1026`), rollback (`rollback.go:484`), the ownership that
  decides which existing file `apply` may overwrite (`config_diff.go:408`,
  `:437`; RFC 0048), attestation (`attest_verify.go:320`), load (`load.go:329`, `:594`)
  and verify (`release.go:526`).
- **Platforms already have a floor and a shape check.** `KnownPlatforms` is
  `linux` and `darwin`, and "Windows has none until a design gives it one"
  (`manifest.go:866-868`). `checkPlatforms` refuses an empty list, an unknown
  value and a duplicate (`manifest.go:2495-2509`). Writing either platforms
  key needs `PlatformsMinManagerVersion`, 0.18.0 (`manifest.go:878-882`,
  `:925-936`, `:1868-1875`). `RunsOn()` defaults to `[linux]`
  (`manifest.go:899-906`).
- **RFC 0065's floor is checked at load by reading the templates.**
  `checkDerivedValuesFloor` reads each `configuration[].template` and refuses
  one calling a derived-value function under a manifest declaring an older
  manager ([`load.go:310-357`](../internal/release/load.go)). It matches
  function names only (`manifest_template.go:320-323`). An older manager
  refuses a bundle declaring a newer floor in the lenient preamble, before the
  strict decode (`load.go:194-201`).
- **`release verify` renders only when asked.** It always parses each
  template and resolves every field chain against a synthetic view by
  reflection, reporting a field nothing has
  ([`references.go:26-47`](../internal/adapters/render/gotemplate/references.go),
  `release.go:571-585`). `--render-check` also renders each template once
  against `SyntheticData` (`release.go:839-866`), which has no runtime and no
  platform ([`synthetic.go:31-75`](../internal/adapters/render/gotemplate/synthetic.go)).
- **The manifest decodes strictly, and the schema is generated.**
  `ParseManifest` refuses unknown fields (`load.go:203-208`). The JSON Schema
  comes from the Go types, and `images`, which may be a string or a mapping,
  needs a hand-written override because reflection cannot say so
  ([`schema.go:170-175`](../internal/schema/schema.go), `:256-278`). A
  string-or-mapping field has two precedents: `ImageSpec`
  ([`image.go:231`](../internal/domain/image.go), `:268`) and `PortSpec`
  (`manifest.go:701-727`).

## 4. Goals / Non-goals

**Goals**

- A template, a Compose file and a hook can each read the host's platform and
  architecture, and a template and a hook the installation's runtime.
- A release can leave a base file or a configuration file out on a platform,
  in the manifest, without a profile.
- A template that breaks on one platform or runtime fails `release verify
  --render-check`.
- An older manager refuses a release that relies on any of this, rather than
  failing halfway through `apply`.
- A release that uses none of it is unchanged.

**Non-goals**

- **Machine identity.** `.Host` is the platform and the architecture, never a
  hostname, a serial or an OS version. The view excludes machine identity by
  design (`gotemplate/render.go:187-189`).
- **Per-platform profiles.** `runtimes.<r>.platforms` narrows a profile
  already (RFC 0055 decision 3).
- **The values inside a container** (decision 9).
- **A platform the manager cannot run on.** The values are what this binary
  runs on, from `KnownPlatforms`. Windows joins with RFC 0079.

## 5. Design

### 5.1 Templates

```gotemplate
{{- if eq .Installation.Runtime "launchd" }}
  "inbounds": [{"protocol": "tun", "settings": {"name": "utun9"}}],
{{- else if eq .Host.Platform "linux" }}
  "inbounds": [{"protocol": "tun", "settings": {"name": "xray0"}}],
{{- end }}
```

- **`.Host`** is a new top-level field of `TemplateData` and of the view, with
  `Platform` and `Architecture`. `Platform` is `Deps.platform()`, a value of
  `KnownPlatforms`. `Architecture` is `runtime.GOARCH`, so `amd64` or `arm64`
  on every build there is (decision 2).
- **`.Installation.Runtime`** is a new field of the installation view, set
  from `RuntimeName()`. An installation created before schema 9 reads
  `compose`, which is what it runs (`installation.go:319-324`).
- `TemplateFields()` gains `Host`, and `variables.md` documents the three
  names. docs-check holds them together as it does now.

### 5.2 Compose files and hooks

- **Compose interpolation** gains `<PRODUCT>_PLATFORM` and
  `<PRODUCT>_ARCHITECTURE`, set by `runtimeConfig` beside `_VERSION`, and
  `ComposeVars` lists them, so docs-check requires them in `variables.md`. No
  `_RUNTIME`: a runtime's files are read by that runtime alone (decision 3).
- **The hook ABI** gains `PLATFORM`, `ARCHITECTURE` and `RUNTIME`, as
  `HookEnv` fields that `hookEnv` and the backup adapter's builder both set,
  under the same names (decision 3). A minor change (`ports/hooks.go:53-55`).
- **Not in a container.** `ServiceEnvVars` drops all three, as it drops host
  paths: a migrate or task container's platform is its image's, which on a
  Mac is still `linux` (decision 9).
- RFC 0075's boot steps take the hook ABI less what has no meaning at boot,
  so a step sees `PLATFORM` and `ARCHITECTURE` too, if both RFCs are built.

### 5.3 Files per platform

```yaml
requirements:
  platforms: [linux, darwin]
runtimes:
  compose:
    files:
      - compose/compose.yaml
      - {file: compose/killswitch.yaml, platforms: [linux]}
    profiles:
      tun: [compose/tun.yaml]
    platforms: {tun: [linux]}

configuration:
  - template: templates/resolv.conf.tmpl
    target: /etc/dotdash-client/resolv.conf
    platforms: [linux]
```

- **A `files` entry** is a path, or a mapping of `file` and `platforms`
  (decision 4). The type decodes either, as `ImageSpec` does, and the list
  keeps its order, which is the order Compose layers files in. The form is
  accepted in a runtime's base `files` and in each profile's list, for every
  runtime, since one type serves every `files` key (RFC 0023 decision 10;
  decision 5).
- **A `configuration[]` entry** may carry `platforms`.
- **The checks at load** (decision 12): `platforms` is non-empty, of known
  values, without duplicates, as `checkPlatforms` has it; each value is one
  the release runs on (`RunsOn`); and on a profile's file, one that profile
  runs on when `runtimes.<r>.platforms` narrows it. #528's "a file restricted
  to a platform the release does not declare is a load error" is the second.
- **On the host.** `filesFor` takes the host's platform and leaves out an
  entry that does not name it. Every caller passes it, `runtimeConfig`
  included: the selection is still checked against no platform there, as
  today, but the file set is the host's, since a file left out on this
  platform never made a service here to stop or remove (decision 10).
  The set is never empty: load refuses a base list that keeps no file on a
  platform the release runs on, and a profile's list that keeps none on a
  platform that profile runs on, so Compose never runs without `--file`
  and finds a left-out `compose.yaml` itself (decision 17).
- **Configuration entries** are filtered by one domain method, used by every
  loop that renders, compares, claims or attests them (§3's list less load
  and verify). Load and `release verify` read every entry, whatever its
  platforms, so a template for the other platform is still parsed and
  checked (decision 11).
- **Ownership is the host's too.** An entry the installed release left out
  on this platform was never rendered here, so its target is not the
  release's here (`ownedTargetsFor`, `config_diff.go:383-412`). When a new
  release adds that target for this platform, an operator's file already
  there keeps RFC 0048's protection, rather than being overwritten as a file
  the release once wrote.
- **Two entries may name one target** when no platform is in both, so a
  release can render `resolv.conf` from one template on Linux and another on
  a Mac. The render-time check sees only this host's entries, so it holds
  as it is. Load refuses two entries for one target whose platforms overlap
  when either carries `platforms`; two without it stay the render-time
  check's, as today (decision 11).

### 5.4 `release verify`

- **Always:** the reference check resolves `.Host.Platform`,
  `.Host.Architecture` and `.Installation.Runtime`, and refuses a field
  neither has, as now. Every runtime file and configuration template is read
  whatever its platforms. `checkRuntimeFiles` judges the files each platform
  keeps apart, so a file left out on one platform satisfies no check there
  (decision 18).
- **With `--render-check`** (decision 6): each template is rendered once per
  pair of a runtime the release declares and a platform it runs on, and per
  architecture in `requirements.architectures`, or both when it names none.
  A pair no manager is built for, `darwin/amd64`, is skipped (RFC 0055
  decision 12), so a release is not failed for a host that cannot exist.
  `SyntheticData` sets the runtime and the host for each render, and a
  failure names the pair. Once RFC 0074's capability says which platforms an
  adapter runs on, pairs it cannot run are skipped: `quadlet` on `darwin`,
  `launchd` on `linux`. Until then a table of the runtimes this manager
  knows skips the pairs no build of it runs, `quadlet` on `darwin`
  (decision 19): a template may assert with `required` that it never runs
  there. A `configuration[]` entry that names
  its platforms has its template rendered for those platforms alone
  (decision 14).
- **The floor for Compose files** (decision 7): a runtime file that reads
  `<PRODUCT>_PLATFORM` or `<PRODUCT>_ARCHITECTURE` under a manifest declaring
  an older manager is refused, from the variables `checkRuntimeFiles` already
  reads. That runs in every command that blesses a bundle, `verify`, `build`,
  `pack`, `push` and `archive` (`checkBundleIntegrity`, `release.go:451-459`).
  Load does not read runtime files, and stays out of it on purpose, since it
  also runs during an operator's `apply` (`release.go:464-467`). A bundle
  assembled by hand past all five reaches an older manager without the
  floor, which leaves the variable unset, so the docs give the fallback
  form, as for a hook. A file behind an `include` or an `extends` the reader
  does not follow is not judged, and the command warns that it was not
  (decision 15).

### 5.5 The floor

One constant, `PlatformValuesMinManagerVersion`, the minor that ships P1
(decision 7). It is required:

- at load, when a `files` entry or a `configuration[]` entry carries
  `platforms` (P2), by `Validate`, as `declaresPlatforms` does;
- at load, when a configuration template references `.Host` or
  `.Installation.Runtime`, by reading the templates as
  `checkDerivedValuesFloor` does. That check matches the names of the
  functions a template calls; this one counts a field named `Host` or
  `Runtime` at any dot, so one read after `with`, `range`, a variable or a
  `define` has moved the dot is found too (decision 20);
- by every command that blesses a bundle, for a Compose file that reads
  either variable (§5.4).

The first trigger takes P2's own constant instead,
`PlatformFilesMinManagerVersion`, the minor that ships P2, which is P1's
when both ship together (decision 16).

A hook that reads one cannot be checked. Its docs say to declare the floor,
or to read the variable with a fallback (`${DOTDASH_PLATFORM:-linux}`). An
older manager refuses a bundle declaring the floor in its lenient preamble,
before it would meet a mapping in `files` it cannot decode.

### 5.6 Schema

A `files` item becomes a string or an object with `file` and `platforms`, by
a hand-written override as `images` has (`schema.go:170-175`).
`configuration` items gain `platforms`, which reflection already renders as
the `KnownPlatforms` enum. `tools/schemagen` regenerates the checked-in
schema, and its test holds the two together.

### 5.7 Alternatives considered

- **A sibling map, `platform_files: {linux: [...]}`** (#528's other option).
  It decodes without a mapping form, but it splits one ordered list into two,
  and Compose layering is order: a rule would be needed for where the
  platform's files go, and whichever it chose, some release would need the
  other. It is also a second files key in every runtime block.
- **The platform as a profile.** A profile is the operator's choice. The kill
  switch's cleanup must run whenever `tun` is off, so it cannot depend on an
  operator remembering one (#528).
- **`.Platform` at the top level, or `.Installation.Platform`.** The platform
  is a fact about the machine, not about the installation, and `.Host` leaves
  room for the architecture beside it without growing the installation view.
- **`<PRODUCT>_RUNTIME` in Compose files.** A Compose file is read only by the
  Compose runtime, so the value would always be `compose` there.
- **Rendering every template per platform without `--render-check`.** Today a
  plain `verify` renders nothing, because rendering with invented values is a
  smoke test that can fail a correct template. Per-platform rendering belongs
  where rendering is.
- **Handing the container the host's platform.** On a Mac a container is a
  Linux process in a VM. `<PRODUCT>_PLATFORM=darwin` there would be the wrong
  answer to the question a container's code would ask.

## 6. Tests

- **Templates:** each of the three fields renders on every platform and
  runtime value, and an installation with an empty `Runtime` reads `compose`.
  The reference check refuses `.Host.Hostname`.
- **Compose and hooks:** `runtimeConfig` sets the two variables and
  `HookEnvVars` the three, and `ServiceEnvVars` drops them. docs-check fails
  with either page missing one.
- **Files per platform:** the decoder takes a path, a mapping and a list of
  both, and refuses an unknown key in the mapping. `filesFor` on `darwin`
  leaves the `[linux]` entry out and keeps the order of the rest. Load refuses
  an empty `platforms`, an unknown value, one the release does not run on,
  and one outside a narrowed profile's platforms. Load refuses a base list
  whose only file is `[linux]` in a release that runs on `darwin`, naming
  the platform. A secret's env file named only by a `[darwin]` file, for a
  service a file on both platforms defines, is refused for `linux`.
- **Configuration per platform:** an entry for the other platform is not
  rendered, not compared for drift, and not attested, and is still checked at
  load. An operator's file at a target the installed release declared only
  for the other platform is protected when the new release declares it for
  this one. Two entries for one target load when their platforms are disjoint and
  are refused when they overlap.
- **`--render-check`:** a template that fails only on `darwin` fails the
  check, naming the pair, and a template that fails only under `launchd` does
  too. A template whose entry names `[linux]` is not rendered for `darwin`.
  A template that fails only under `quadlet` on `darwin` passes.
- **The floor:** each trigger in §5.5, under a manifest declaring 0.22.0, is
  refused with the floor in the message, and passes when the floor is
  declared. `{{with .Installation}}{{.Runtime}}{{end}}` and
  `{{$i := .Installation}}{{$i.Runtime}}` each need the floor. A release
  using none loads as before. A Compose file that
  includes `${EXTRA_FILE:-child.yaml}` gets the warning that the file was
  not checked, not a silent pass.
- **The schema** regenerates, and validates both spellings of a `files`
  entry.
- **Sabotage:** drop the platform filter from `filesFor`; render a
  configuration entry for the other platform; count the installed release's
  entry for the other platform as owned; let `ServiceEnvVars` keep
  `PLATFORM`; skip the floor for a field chain, or for a field read after `with`. Each must turn a test red.

## 7. Docs

- [`reference/variables.md`](../pages/docs/reference/variables.md): `.Host`
  and `.Installation.Runtime` in the render context, the two Compose
  variables in its table.
- [`reference/hooks.md`](../pages/docs/reference/hooks.md): the three
  variables in the environment table, and that a container does not get them.
- [`reference/manifest.md`](../pages/docs/reference/manifest.md): the mapping
  form of a `files` entry, `platforms` on `configuration[]`, and the floor.
- [`authoring/running-on-a-mac.md`](../pages/docs/authoring/running-on-a-mac.md):
  leaving a service out on a Mac, with the kill switch as the example, and a
  template that branches on the platform.
- [`explanation/platforms.md`](../pages/docs/explanation/platforms.md): the
  difference between a profile narrowed to a platform and a file restricted
  to one.
- The changelog, per phase.

## 8. Out of scope

- **Other machine facts.** Hostname, OS version, CPU count. The view keeps
  machine identity out on purpose, and nothing has asked.
- **A per-platform `images` entry or parameter default.** An image index
  already serves every platform, and a parameter's default can branch in the
  template that reads it.
- **dotdash's change:** moving `killswitch` to `{file: …, platforms:
  [linux]}`, and its config template's darwin branch. They belong to dotdash.
- **The native runtime's service files.** Their environment is interpolated
  with the Compose variables (RFC 0074 §5.2), so they get the two new ones
  with no work here.

## 9. Risks

- **A template's branch for a pair that never runs** is rendered by
  `--render-check` until RFC 0074's capability narrows the pairs. It costs
  time, and a vendor may write a branch only to satisfy the check. The docs
  say which pairs render.
- **A hook reading the variable on an older manager** sees it unset, and
  nothing can check it. The docs give the fallback form, and the floor.
- **Misreading `.Host.Platform` inside a container on a Mac** as the
  container's platform. It is never set there (decision 9), and the docs say
  why.
- **`architectures` that a release never declares** render both values. A
  template that fails on `arm64` only is found, which is the point.

## 10. Unresolved questions

None. Decisions 1–7 were `OPEN` and are ruled as leaned. Nothing here needs
a measurement on a host: every value is already known to the binary.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `ASSUMED` | **The names** (#528). **Lean:** as #528 has them. Templates: `.Host.Platform`, `.Host.Architecture`, `.Installation.Runtime`. Compose and hooks: `<PRODUCT>_PLATFORM`, `<PRODUCT>_ARCHITECTURE`, under the product's namespace like every other name (`ops.go:1685-1687`). `.Host` is a fact about the machine, not the installation, and holds the architecture beside the platform without growing the installation view, which is identity and addressing (`gotemplate/render.go:187-189`). Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 2 | `ASSUMED` | **The values.** **Lean:** the platform is a value of `KnownPlatforms`, `linux` or `darwin` (and `windows` once RFC 0079 adds it), the same words `requirements.platforms` uses. The architecture is `runtime.GOARCH` as written, `amd64` or `arm64`, the words `requirements.architectures` is already compared in (`preflight.go:168-189`). The runtime is `RuntimeName()`, so an installation from before schema 9 reads `compose`, which it runs. No translation table (`x86_64`, `aarch64`): a second vocabulary would be a second place to keep in step. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 3 | `ASSUMED` | **The runtime outside templates.** #528 gives hooks the platform and architecture only. **Lean:** hooks also get `<PRODUCT>_RUNTIME`, and Compose files do not. A hook runs under every runtime, and RFC 0074 puts one release under Compose and under launchd on the same Mac, where a hook may need to act differently. A Compose file is read only by the Compose runtime, so the value would always be `compose`. Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(Refined by decision 25.)* |
| 4 | `ASSUMED` | **The shape of a per-platform file** (#528). **Lean:** an entry of the existing list, `{file: …, platforms: […]}` beside plain paths, rather than a sibling `platform_files` map. One list keeps Compose's layering order without a rule for where a platform's files go, and keeps one `files` key per runtime block (RFC 0023 decision 10, `LOCKED`). The cost is a string-or-mapping type and a hand-written schema override, both of which `images` already has (`image.go:231`, `schema.go:170-175`). Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 5 | `ASSUMED` | **Which lists take the form.** #528 names a base Compose file. **Lean:** every `files` list, base and profile, of every runtime, since one type serves them all and refusing it in some would be extra code. On a profile's file, `platforms` must be within the profile's when `runtimes.<r>.platforms` narrows it. A launchd file needs none, since launchd runs on darwin alone, and may still carry it. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 6 | `ASSUMED` | **What `release verify` renders** (#528: "once per platform the release declares"). **Lean:** under `--render-check`, once per pair of a declared runtime and a platform the release runs on, and per declared architecture (both when none is declared), less `darwin/amd64`, which no manager is built for (RFC 0055 decision 12), each failure naming its pair. A plain `verify` renders nothing today, because rendering invented values is a smoke test (`release.go:302-306`). Its always-on reference check learns the new fields. Pairs an adapter cannot run are skipped once RFC 0074's capability names an adapter's platforms. Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(An entry's `platforms` narrows what its template renders for: decision 14.)* *(Until then, the pairs no build runs: decision 19.)* *(Refined by decision 24.)* |
| 7 | `ASSUMED` | **The floor.** **Lean:** one constant, `PlatformValuesMinManagerVersion`, the minor that ships P1, required at load for a `platforms` key on a `files` or `configuration[]` entry (as `declaresPlatforms`, `manifest.go:925-936`) and for a template referencing `.Host` or `.Installation.Runtime` (as `checkDerivedValuesFloor`, `load.go:310-357`, walking field chains), and by every command that blesses a bundle (`checkBundleIntegrity`: `verify`, `build`, `pack`, `push`, `archive`) for a runtime file reading either Compose variable. A hook cannot be checked; its docs give the floor and a fallback. One floor because the pieces ship together and a vendor using one usually uses another. Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(Runtime files the check cannot read: decision 15. Its floor for the `platforms` keys is superseded by decision 16.)* *(How the template walk finds a field: decision 20.)* |
| 8 | `ASSUMED` | **`.Host` is the platform and the architecture, and nothing else.** No hostname, serial or OS version: the view keeps machine identity out (`gotemplate/render.go:187-189`), and a template that branched on a hostname would render differently on every machine of a fleet. |
| 9 | `ASSUMED` | **A container does not get them.** `ServiceEnvVars` drops `PLATFORM`, `ARCHITECTURE` and `RUNTIME`, as it drops host paths (`ports/hooks.go:193-201`). On a Mac a container is a Linux process in Docker Desktop's VM, so the host's platform would be the wrong answer there. |
| 10 | `ASSUMED` | **The file set is the host's.** `filesFor` takes the host's platform, from every caller. `runtimeConfig` keeps checking the selection against no platform (`ops.go:1649-1658`), but layers this host's files: a file left out on this platform never made a service here, so stopping and removing need nothing from it. The comment at `manifest.go:503-505` is rewritten to say so. |
| 11 | `ASSUMED` | **One filter for configuration entries.** A domain method returns the entries for a platform, and every loop that renders, compares for drift, claims ownership of (RFC 0048), bundles or attests them uses it (§3's list). An entry the installed release left out on this host owns no target here. Load and `release verify` read every entry. Two entries may name one target when no platform is in both. Load refuses an overlap when either entry carries `platforms`, so a release using none of this loads as before; the render-time check (`apply.go:640-646`) is unchanged, since it sees one host's entries. |
| 12 | `ASSUMED` | **The checks on `platforms`.** Non-empty, known values, no duplicates (`checkPlatforms`, `manifest.go:2495-2509`), each one the release runs on (`RunsOn`), and on a profile's file, each one that profile runs on. A value the release does not declare is a load error, as #528 asks. *(A list left with no file on a platform: decision 17.)* |
| 13 | `ASSUMED` | **No new manifest key for the values.** They are read, never declared. A release that reads them declares the floor and nothing else. |
| 14 | `ASSUMED` | **`--render-check` and an entry's `platforms`.** Decision 6 renders every template once per runtime, platform and architecture, and a `configuration[]` entry may name its platforms (§5.3, P2), so a template for `[linux]` alone would be rendered with darwin values, and could fail the check for a host that never renders it. **Lean:** an entry's template is rendered only for the platforms that entry names, or for every platform the release runs on when it names none, still per runtime and architecture. Parsing and the reference check read every template, whatever its platforms (decision 11). Built with P2, since P1 has no `platforms` on an entry. Proposed by review 2026-12-05, see #553; ruled by the author the same day: as leaned. |
| 15 | `ASSUMED` | **The Compose floor and files `release verify` cannot read.** Decision 7's check reads the variables the Compose reader collects, and that reader does not follow an `include` that is interpolated, remote, absolute or outside the bundle ([`compose/bundle.go:293-329`](../internal/adapters/runtime/compose/bundle.go)), nor an `extends` whose `file:` is interpolated, absolute or outside it (`bundle.go:179`). It marks the first `ServicesPartial` and the second `ExtendsUnread`. A file behind either may read `<PRODUCT>_PLATFORM` unseen. **Lean:** the check judges only what was read, and says so. When either mark is set, each command that blesses the bundle warns that the files it could not follow were not checked against the floor, and does not refuse: such a file may read neither variable, and refusing would refuse a correct bundle, which is why `ServicesPartial` already skips the services check (`release.go:639-641`). The docs give the fallback form and the floor, as for a hook (§5.5). A file read only because a service extends it has its variables collected too, which the reader does not do today (`bundle.go:144-166`). Proposed by review 2026-12-05, see #553; ruled by the author the same day: as leaned. *(Refined by decisions 26 and 27.)* |
| 16 | `ASSUMED` | **A floor per phase.** Decision 7 names one constant, the minor that ships P1, and requires it for P2's `platforms` keys too, because the pieces ship together. They are two PRs (§12), and P2 may land in a later minor. A P2 bundle would then declare P1's minor, which a P1 manager accepts, and that manager fails the strict decode on a `files` mapping or `configuration[].platforms` (`load.go:203-208`) instead of refusing by the floor in its lenient preamble (§5.5). **Lean:** P2's keys need `PlatformFilesMinManagerVersion`, the minor that ships P2. `PlatformValuesMinManagerVersion` stays P1's, for the template fields and the Compose variables. When both phases ship in one minor, the two constants name the same version. Proposed by review 2026-12-05, see #553; ruled by the author the same day: as leaned. |
| 17 | `ASSUMED` | **A platform never empties a file set.** Load requires a runtime's base `files`, and each profile's list, to name at least one file (`manifest.go:1795-1804`), but counts entries whatever their platforms. A base list whose only file is `{file: compose.yaml, platforms: [linux]}` loads, and `filesFor` leaves it empty on `darwin`. The Compose adapter passes each file as `--file`, and none for an empty list (`compose.go:88-103`), so Compose would look for a file of its own in the project directory and could load the very `compose.yaml` left out. **Lean:** that rule is read per platform. Load refuses a base list that keeps no file on a platform the release runs on, and a profile's list that keeps none on a platform that profile runs on, naming the platform: a profile that adds nothing on a host would deploy the base topology quietly, which `filesFor` already refuses to do for an unknown profile (`manifest.go:495-497`). Load runs in every manager that reads the key, during `apply` too, and an older one refuses by the floor (decision 16), so no host meets an empty set. Built with P2. Proposed by review 2026-12-05, see #553; ruled by the author the same day: as leaned. |
| 18 | `ASSUMED` | **The runtime files are judged per platform.** §5.4 reads every runtime file whatever its platforms, and `checkRuntimeFiles` joins a runtime's base and profile files into one read before judging it (`release.go:614-622`). A service defined by a file both platforms keep, whose secret's env file only a `[darwin]` file names, therefore passes, and on `linux`, where that file is left out, the service starts without the secret. **Lean:** the checks run once per platform the release runs on, over the files that platform keeps, with profiles joined within it as today, and each problem names its platform when the release runs on more than one. Every file is still read, since each `platforms` value is one the release runs on (decision 12), so every file is in some platform's set. A release that uses no `platforms` keeps one set, checked once, as now. Built with P2. Proposed by review 2026-12-05, see #553; ruled by the author the same day: as leaned. |
| 19 | `ASSUMED` | **The pairs `--render-check` renders before RFC 0074.** Decision 6 skips the pairs an adapter cannot run only once RFC 0074's capability names them, and §5.4 said every pair renders until then, at a cost in time alone. It is more than time: a template that asserts with `required` (`render.go:277`) that it runs only on Linux under `quadlet` fails the `quadlet`/`darwin` render, so the check refuses a release every real host deploys. Which pairs a manager runs is known now. Quadlet is built into the Linux manager alone (`runtimes_linux.go:11-13`), the Darwin build adds no runtime to the incumbent (`runtimes_darwin.go`), and `compose` runs on both. **Lean:** P1 adds a domain table of the platforms each runtime this manager knows runs on, `compose` on both and `quadlet` on `linux`, and the matrix skips a pair it rules out. A test on each build checks that what `hostRuntimes` registers is in the table for that platform. A runtime the table does not name renders on every platform the release runs on, as decision 6 has it. RFC 0074's capability replaces the table when it lands. Proposed by review 2026-12-05, see #553; ruled by the author the same day: as leaned. *(Refined by decision 23.)* |
| 20 | `ASSUMED` | **The template floor finds a field by name, at any dot.** §5.5 and decision 7 read a template for `.Host` and `.Installation.Runtime` by field chains. `checkDerivedValuesFloor` walks no chains: it matches the names of the functions a template calls (`DerivedValueCalls`, `manifest_template.go:270-275`, `:320-323`), and decision 7's "as `checkDerivedValuesFloor`, walking field chains" can be read as saying it does. A literal chain also misses a field read after the dot moves, as `{{with .Installation}}{{.Runtime}}{{end}}`, `{{$i := .Installation}}{{$i.Runtime}}` or a `define` passed `.Installation` read it, and the reference check gives up on a chain whose dot `with`, `range` or a `define` moved (`references.go:19-21`). The floor would go unset, and an older manager fail at the render, partway through `apply`. **Lean:** the walk counts a field named `Host` or `Runtime` wherever it appears, in a field chain, a variable's chain or a parenthesised pipeline's, at any dot and in every template of the set, and resolves no scope. No other field of the render context carries either name (`render.go:169-200`, `ports/render.go:91-110`), and parameter names are lower-case (`parameter.go:92`), so it finds no field it should not. A map key of the same name, a secret's, only raises the floor, the safe direction. Proposed by review 2026-12-05, see #553; ruled by the author the same day: as leaned. |
| 21 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0080.md`, the unlisted entry at 2026-12-06T22:35:00Z)* **Each pair renders with the profiles its runtime deploys on that platform.** `--render-check` draws RFC 0053 decision 13's selection from the pair's runtime alone: its first profile outside `combinable`, in sorted order, then every combinable one, each only if it runs on the pair's platform. A profile `runtimes.<r>.platforms` narrows away from that platform is left out. A pair whose runtime declares no profile renders with none. A selection drawn from every runtime would render a darwin pair with a Linux-only profile, which no host deploys, and fail a template that asserts with `required` that the profile never runs there (`gotemplate/synthetic.go:104-126`). |
| 22 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0080.md`, the unlisted entry at 2026-12-06T22:37:00Z)* **`--render-check` fails when no pair is left to render.** A release whose runtimes, platforms and architectures leave no pair a manager runs fails the check: one declaring only `quadlet` and running only on `darwin`, or declaring only `amd64` and running only on `darwin`. The message names the runtimes, platforms and architectures it declares, and the hint names the builds that exist (`cli/render_pairs.go:52-61`). A check that rendered nothing would otherwise say the templates render. |
| 23 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0080.md`, decision 19, entry at 2026-12-06T22:35:30Z)* **Refines decision 19: the table lives in `internal/cli`.** In `internal/domain` it would write `quadlet` and `compose` as literals, which runtimecheck refuses above `internal/adapters`. It sits in `internal/cli`, the package that already wires both adapters and holds `hostRuntimes`, keyed by each adapter's `Name` (`cli/render_pairs.go:19-22`). It adds no literal and no entry to runtimecheck's inventory, and nothing branches on a runtime's name (RFC 0023 decisions 7 and 7c). The test on each build compares it with `hostRuntimes`. |
| 24 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0080.md`, decision 6, entries at 2026-12-06T22:36:00Z, 22:36:30Z and 22:37:30Z)* **Refines decision 6: the builds, the context and the failures of each pair.** The builds a manager is released for are one domain list, `ManagerBuilds`, which `self-update` reads too. A pair renders only when the list holds its platform and architecture. With no architecture declared, a platform's pairs take every architecture the list names for it. A declared architecture no build has renders nothing, as `darwin/amd64` does. Per pair the runtime, the host and the selection vary (decision 21). The paths are the verifying build's, as invented as the rest of the context. A template's failures with one message are one line naming every pair they happened on. A release rendered for a single pair has no label. |
| 25 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0080.md`, decision 3, entries at 2026-12-06T22:38:00Z and 22:38:30Z)* **Refines decision 3: the backup engine, and boot steps.** The backup engine's config carries no platform, and the lifecycle layer's is one a test may inject. So the engine is told the platform and the architecture with each call, in `HookContext`, and reads the runtime off its installation. A backup hook sees what every other hook sees. A boot step sees `PLATFORM`, `ARCHITECTURE` and `RUNTIME`: RFC 0075 is built, and all three mean the same at boot. §5.2 named the first two. A step's env file gains them at its next rewrite, so a step that reads one needs the floor or a fallback, as a hook does. |
| 26 | `ASSUMED` | *(2026-12-07, from P1's build and #620's review; see `logs/rfc-0080.md`, decision 15, entries at 2026-12-06T22:39:00Z and 23:32:00Z)* **Refines decision 15: when the warning appears.** Only while the declared floor is below `PlatformValuesMinManagerVersion`. A bundle declaring the floor has nothing the check could refuse, and a remote include would otherwise warn on every command for good. It is one line per runtime, on stderr. A service reading a non-raw env file the reader cannot read (decision 28) raises it too, as an unfollowed include does. The env file the manager writes for a secret, named by its `ENV_FILE` variable alone, does not: its values are the secret's. |
| 27 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0080.md`, decision 15, entry at 2026-12-06T22:39:30Z)* **Refines decision 15: an extended service's variables, not its file's.** Compose merges the extended service into the one extending it, and nothing else of that file reaches the deployment. The reader collects the extended service's variables at each step of the chain, and the floor and the image and parameter check judge them. An undeclared `<PRODUCT>_IMAGE_` variable there, which falls back on every machine, is refused where it passed before. |
| 28 | `ASSUMED` | *(2026-12-07, from P1's build and #620's review; see `logs/rfc-0080.md`, the unlisted entries at 2026-12-06T22:40:00Z, 23:01:30Z and 2026-12-07T00:24:00Z, and the reconcile entry at 2026-12-07T01:22:00Z)* **The reader reads a static env file's values as Compose does.** Compose interpolates an env file's values unless its entry says `format: raw`. For a non-raw env file at a static path inside the bundle, the Compose reader adds the variables its values interpolate to those of the Compose files. The floor, the image and parameter check, and the check for an `ENV_FILE` variable no secret delivers all judge them. It parses the file's statements as Compose 5.7.1 does: a quoted value may span lines, ` #` ends an unquoted value, a `#` after a closing quote starts a comment, and a single-quoted value is literal and interpolates nothing. A file Compose refuses, for an unterminated quote, text after a closing quote that is not a statement, or a name containing a space, is one the reader cannot read, as is one at an interpolated path or outside the bundle. Below the floor such a file raises decision 26's warning. After a service's own managed env file it is refused (RFC 0064 decision 14). |
| 29 | `ASSUMED` | *(2026-12-07, from P1's build and #620's review; see `logs/rfc-0080.md`, the unlisted entries at 2026-12-06T22:40:30Z and 23:33:00Z)* **docs-check holds each ABI to its own page.** The hook ABI, the variables a runtime adds included, must be on `reference/hooks.md`, and the Compose variables on `reference/variables.md`. A name on any page satisfied the check before, so `<PRODUCT>_PLATFORM` in `variables.md` passed the hook check with `hooks.md` silent. The check's hook environment sets the three new variables, which `HookEnvVars` leaves out while they are empty. |

## 12. Phasing

Each phase is one PR.

- **P1 — the values.** `.Host` and `.Installation.Runtime` in the context
  and the view, the two Compose variables, the three hook variables, their
  absence in containers, `--render-check` per pair a manager runs (decision
  19), the floor for templates
  and Compose files, and the docs for each. **RFC 0074's P2 waits for this.**
- **P2 — files per platform.** The `files` entry type and its schema
  override, `platforms` on `configuration[]`, the checks, `filesFor` and the
  configuration filter, a file set no platform leaves empty (decision 17),
  runtime files judged per platform (decision 18),
  the floor for both keys, `--render-check` rendering
  an entry's template for its platforms alone (decision 14), and the
  manifest and authoring docs. Independent of RFC 0074.
- **Downstream:** dotdash moves its `killswitch` to a `[linux]` file and drops
  its docs paragraph once a release carries P2, and writes its config
  template's darwin branch once it carries P1.
