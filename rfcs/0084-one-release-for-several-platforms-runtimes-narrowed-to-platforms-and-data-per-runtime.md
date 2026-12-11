# RFC 0084 — One release for several platforms: runtimes narrowed to platforms, and data per runtime

- **Status:** 📝 Draft. Proposed 2026-12-10 for #656; not ruled. Decision 2
  narrows the issue's own wording, so it needs the author's ruling before P1
  starts.
- **Scope:** Lets one release run as Compose services on Linux and as
  launchd services on a Mac, with no `--runtime` on either and with data kept
  where the runtime can keep it. A runtime may be narrowed to the platforms it
  runs on (`runtimes.<name>.runs_on`), and `init` counts only the declared
  runtimes that run on this host's platform. A runtime may also declare that
  its installations keep no data (`runtimes.<name>.backup.data: none`). The
  capability check, `release verify`'s named-volume refusal, the backup, and
  `doctor` then read that declaration for the runtime in question rather than
  for the whole release. The RFC covers the two keys, how `init`, `update`,
  `installation import` and `release verify` treat them, how the release-wide
  backup keys apply beside a runtime that keeps no data, the JSON Schema, and
  the floor an older manager refuses. **Contract changes:** two optional keys
  under `runtimes.<name>`, and one `min_manager_version` floor for each phase.
  No installation state, export, fleet row or hook ABI change. **Out of
  scope:** moving an installation from one runtime to another, which RFC 0023
  decision 3 locks; narrowing an operation, a parameter or a secret to a
  runtime; and probing what a host has installed, which RFC 0023 decision 50
  rules out.
- **Related:** [`internal/lifecycle/ops/init.go`](../internal/lifecycle/ops/init.go)
  (`runtimeForRelease`, `RuntimeForManifest`);
  [`internal/lifecycle/ops/ops.go`](../internal/lifecycle/ops/ops.go)
  (`Deps.Runtimes`, `platform`, `canDrive`);
  [`internal/cli/commands.go`](../internal/cli/commands.go) (`init`'s early
  read of the runtime); [`internal/cli/root.go`](../internal/cli/root.go)
  (`bundleRuntimes`); [`internal/cli/runtimes_linux.go`](../internal/cli/runtimes_linux.go)
  and [`internal/cli/runtimes_darwin.go`](../internal/cli/runtimes_darwin.go)
  (`hostRuntimes`); [`internal/ports/runtime.go`](../internal/ports/runtime.go)
  (`PlatformNamer`); [`internal/domain/manifest.go`](../internal/domain/manifest.go)
  (`RuntimeDecl`, `BackupSpec`, `EffectiveCompatibility`, the floors);
  [`internal/cli/release.go`](../internal/cli/release.go) (`release verify`'s
  runtime checks); [`internal/cli/render_pairs.go`](../internal/cli/render_pairs.go)
  (`runtimeRunsOn`); [`internal/lifecycle/ops/apply.go`](../internal/lifecycle/ops/apply.go)
  (`refuseDataItCannotKeep`);
  [`internal/adapters/backup/hookbackup/backup.go`](../internal/adapters/backup/hookbackup/backup.go);
  [`internal/lifecycle/ops/doctor.go`](../internal/lifecycle/ops/doctor.go)
  (`backup.volume-coverage`). [0023](0023-runtimes-beyond-compose.md) (the
  runtime is fixed and never picked);
  [0055](0055-macos-as-a-host-for-an-installation.md) (platforms, and profiles
  narrowed to them); [0063](0063-a-release-that-keeps-no-data.md)
  (`backup.data: none`);
  [0074](0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows.md)
  (launchd, and data refused by capability);
  [0080](0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform.md)
  (what a release reads about its host, and files per platform).
- **Discussion:** #656, and the PR that proposes this RFC.

---

## 1. Summary

A runtime block gains `runs_on`, the platforms the runtime runs on for this
release. Absent, it runs wherever its adapter and the release do, as today.
`init` then counts the declared runtimes that run on this host's platform:
with one, it takes it; with none, it refuses; with two or more, it asks for
`--runtime` as today. The count is by platform alone. Whether this host can
drive a runtime at this moment, for example rootless Quadlet under root,
never makes the choice. A runtime block also gains `backup.data: none`,
which says that installations on this runtime keep no data. Every check that
reads `backup.data` today reads it for one runtime: the release's value, or
the runtime's when the release's is absent. A release can then declare
Compose with a named volume and launchd with no data, and ship once.

## 2. Motivation

- **One product, two bundles.** A client that runs Compose services on
  Linux and, on a Mac, launchd services for a TUN that only a native process
  can open there has to publish two bundles under two names. The templates,
  tasks and parameters are copied into both (#656).
- **Every Linux install would name the runtime.** `runtimeForRelease`
  refuses a release declaring two runtimes unless `--runtime` names one
  ([`init.go:1727-1732`](../internal/lifecycle/ops/init.go)). It does so
  even when only one of them can run on the host: launchd never runs on
  Linux.
- **A Compose installation would lose its volume.** launchd holds no volume,
  so a release declaring it must say `backup.data: none` (RFC 0074 decisions
  53 and 74). That value belongs to the release, so `release verify` then
  refuses a named volume in every runtime's files
  ([`release.go:685-692`](../internal/cli/release.go)). A cache volume the
  Compose installation has always kept and backed up cannot stay.
- **The rest is already there.** RFC 0080 gives a release `.Host.Platform`,
  `<PRODUCT>_RUNTIME` in hooks, and files and configuration entries narrowed
  to platforms. RFC 0055 decision 3 narrows profiles to platforms. What is
  missing is a runtime paired with its platforms, and data declared per
  runtime.

## 3. Current state

Verified against `origin/main` at d1885727.

- **The choice of runtime.** `runtimeForRelease`
  ([`init.go:1706-1733`](../internal/lifecycle/ops/init.go)) takes the
  release's declared runtimes and the requested name. It returns the
  requested name if the release declares it, the only name if there is one,
  and otherwise a usage error asking for `--runtime`. It knows nothing of
  the host. It has three callers: `init`'s plan check
  ([`ops.go:819`](../internal/lifecycle/ops/ops.go)), the repair and
  new-installation paths in `init.go`, and `RuntimeForManifest`
  ([`init.go:1691-1693`](../internal/lifecycle/ops/init.go)). The CLI calls
  `RuntimeForManifest` before any `Deps` exists, to learn the runtime from
  the bundle ([`commands.go:110`](../internal/cli/commands.go) and `:117`).
- **What a host can drive.** `canDrive`
  ([`ops.go:1416-1423`](../internal/lifecycle/ops/ops.go)) refuses a runtime
  with no adapter in `Deps.Runtimes`, after the runtime is chosen.
  `Deps.Runtimes` is built per platform and per user: Compose and launchd on
  a Mac ([`runtimes_darwin.go:14-20`](../internal/cli/runtimes_darwin.go)),
  and Compose plus rootless Quadlet on Linux, but Compose alone under root
  ([`runtimes_linux.go:19-29`](../internal/cli/runtimes_linux.go)). RFC 0023
  decision 50 says nothing is probed.
- **Which platforms a runtime runs on.** An adapter may answer
  `PlatformNamer` ([`runtime.go:924`](../internal/ports/runtime.go)): Compose
  answers Linux and macOS (`compose.go:189-191`), Quadlet Linux
  (`quadlet.go:127`), launchd macOS (`launchd.go:106`). Only `release verify`
  asks, through `runtimeRunsOn`
  ([`render_pairs.go:51-62`](../internal/cli/render_pairs.go)), which
  intersects the adapter's answer with `requirements.platforms`. The CLI
  holds every adapter, inert, for that purpose
  ([`root.go:1092`](../internal/cli/root.go)), whatever the host.
- **Platforms in a runtime block.** `runtimes.<name>.platforms` is already a
  map from a profile to its platforms
  ([`manifest.go:471-477`](../internal/domain/manifest.go)), so the name is
  taken. RFC 0074 decision 7 noted this when it declined a runtime-wide
  platforms list. `requirements.platforms` is the release's own list, and
  Linux alone when absent (`manifest.go:954-959`).
- **`backup.data`.** It is a field of the release's `backup` block
  ([`manifest.go:1527`](../internal/domain/manifest.go)), read through
  `KeepsNoData` (`:1543`). Validation refuses it beside a `backup`,
  `restore` or `migrate` operation, `backup.volumes`, `backup.off_machine`,
  and the database schema keys (`:2333-2369`, RFC 0063 decision 3).
  `EffectiveCompatibility` (`:1549`) reads it as `compatibility.database:
  none`, for the schema gates in `channel.go`, `sync_release.go` and
  `update_preview.go`.
- **Its readers.** Each takes the release's value:
  - `release verify` refuses a named volume beside it
    ([`release.go:685-692`](../internal/cli/release.go)), and requires it of
    a runtime with neither `VolumeInspector` nor `VolumeCapturer`
    (`:716-721`);
  - validate-runtime makes the same capability check
    (`refuseDataItCannotKeep`, [`apply.go:920`](../internal/lifecycle/ops/apply.go));
  - the backup accepts a backup with no product data
    ([`backup.go:306`](../internal/adapters/backup/hookbackup/backup.go));
  - `doctor`'s `backup.volume-coverage` reports it
    ([`doctor.go:2876`](../internal/lifecycle/ops/doctor.go)).
- **Operations carry no runtime.** An `operations` entry has a kind, a
  service, a command and a timeout (`manifest.go:777-792`). Nothing narrows
  one to a runtime or a platform.
- **Floors.** Each manifest feature an older manager cannot decode has a
  constant, required by `Validate`: `PlatformsMinManagerVersion`
  (`manifest.go:907`), `PlatformFilesMinManagerVersion` (`:927`) and
  `NativeRuntimesMinManagerVersion` (`:936`). The manifest decodes strictly,
  so an unknown key is refused. The floor turns that into one message naming
  the version.

## 4. Goals / Non-goals

**Goals**

- One release declaring Compose narrowed to Linux and launchd installs with
  no `--runtime` on either platform.
- The Compose installation of that release keeps and backs up a named
  volume. The launchd installation keeps no data and is not refused for it.
- A release declaring Compose and Quadlet, neither narrowed, still needs
  `--runtime` on Linux, for every user.

**Non-goals**

- **Picking among runtimes that run here.** With two left, `init` asks. The
  release narrows; the host only rules out what its platform cannot run.
- **Narrowing operations, parameters or secrets per runtime.** RFC 0080
  narrows files and configuration entries per platform; that covers the
  difference between the two installations except for data operations,
  which §5.4 handles without a new key.
- **A per-platform `backup.data`.** Data follows the runtime. Compose on a
  Mac keeps volumes as Compose on Linux does.

## 5. Design

### 5.1 `runs_on`

```yaml
runtimes:
  compose:
    runs_on: [linux]
    files: [compose.yaml]
  launchd:
    files: [services.yaml]
    backup:
      data: none
```

`runs_on` is a list of platforms, each from `KnownPlatforms`. Absent, the
runtime runs on every platform its adapter and the release run on, as today.
Present, it must be non-empty, and every platform in it must be one the
release is made for (`requirements.RunsOn()`). `Validate` refuses anything
else, without knowing any adapter.

A runtime's platforms are then the intersection of three sets: its adapter's
`PlatformNamer` answer, `runs_on`, and `requirements.RunsOn()`. A runtime
whose adapter answers nothing runs wherever the release does, as the port
says today. `runtimeRunsOn` gains the `runs_on` term, so `release verify`
judges files and renders templates only on the platforms a runtime runs on.

### 5.2 Counting at `init`

`runtimeForRelease` takes the host's platform and each runtime's platforms
as well as the request. Among the declared runtimes it keeps those whose
platforms include the host's:

- **None left:** refused. "Release X runs no runtime it declares on darwin",
  naming each runtime and its platforms.
- **One left:** taken, with no `--runtime`.
- **Two or more left:** refused as today, the hint listing only the runtimes
  left.
- **`--runtime` given:** the release must declare it, as today, and it must
  run on this platform. "The release runs compose on linux only."

The count is by platform, never by what the host can drive now. Linux under
root drives no Quadlet ([`runtimes_linux.go:21-23`](../internal/cli/runtimes_linux.go)),
and counting drivable runtimes would let `sudo morzer init` take Compose
where the same command as a user asks. The choice would then depend on who
ran it, which is the guess RFC 0023 forbids. `canDrive` still refuses a
runtime this host cannot drive, after the choice, as today.

`init` needs each declared runtime's platforms on a host whose `Deps.Runtimes`
may not hold that runtime. They come from the inert adapters the CLI already
builds for `release verify` ([`root.go:1092`](../internal/cli/root.go)).
`RuntimeForManifest`, which the CLI calls before `Deps` exists, takes them
and the platform as arguments (decision 12).

A declared runtime this build has no adapter for counts wherever `runs_on`
and the release allow. `init` then asks rather than taking the other
runtime, and `--runtime` with that name meets `canDrive`'s refusal.

### 5.3 The runtime stays where it runs

RFC 0023 decision 3 fixes an installation's runtime for its life. A release
can still be made for this platform while no longer running that runtime
here, so `PlatformRefusal`, which asks about the platform alone, passes it.
A new `Manifest.RuntimeRefusal(runtime, platform)` asks about both: it is
nil when the runtime's platforms (§5.2) hold this one, and otherwise names
the runtime's `runs_on`. Every path that adopts a release for an existing
installation calls it with the installation's runtime, before anything is
staged:

- `update`, and `sync`, which installs through it
  ([`sync_release.go:206`](../internal/lifecycle/ops/sync_release.go)):
  beside `refuseRuntimeOptionChange` and `PlatformRefusal`
  ([`update.go:161-166`](../internal/lifecycle/ops/update.go));
- `apply` of a staged release: in `refuseProfilesOffPlatform`
  ([`ops.go:1495`](../internal/lifecycle/ops/ops.go)), which already takes
  the installation;
- `installation import`, including `--from-backup`: beside `canDrive`
  ([`recovery.go:425`](../internal/lifecycle/ops/recovery.go));
- `init --repair`: beside `PlatformRefusal` in `stepStageRelease`
  ([`init.go:1278`](../internal/lifecycle/ops/init.go)).

`release verify` refuses a `runs_on` that shares no platform with the
adapter's answer ("compose is narrowed to windows, where it does not run").
It refuses a platform in `requirements.platforms` that no declared runtime
runs on. It also refuses a profile narrowed by `runtimes.<name>.platforms`
only to platforms outside `runs_on`, since no installation could select it.

### 5.4 `backup.data` per runtime

A runtime block may carry `backup: {data: none}`, with the same one value as
the release's key. A runtime keeps no data when the release declares
`backup.data: none` or the runtime does.

The release-wide keys RFC 0063 decision 3 refuses beside `backup.data: none`
stay allowed beside a runtime's. They serve the other runtimes. Today a
reader of any of them gets the answer `KeepsNoData` gives, because
validation refuses them beside the release-wide `none`
([`manifest.go:2333-2369`](../internal/domain/manifest.go)). A runtime's
`none` ends that agreement, so every accessor a reader uses to ask about one
installation's data takes the runtime. Each replaces the accessor it
extends rather than sitting beside it, so the compiler names every caller:

| Today | Becomes | For a runtime that keeps no data | Callers |
|---|---|---|---|
| `BackupSpec.KeepsNoData()` | `Manifest.KeepsNoData(runtime)` | true | the capability check at `release verify` ([`release.go:718`](../internal/cli/release.go)) and at validate-runtime ([`apply.go:923`](../internal/lifecycle/ops/apply.go)); the named-volume refusal ([`release.go:687`](../internal/cli/release.go)); the backup ([`backup.go:306`](../internal/adapters/backup/hookbackup/backup.go)); `doctor`'s `backup.volume-coverage` ([`doctor.go:2876`](../internal/lifecycle/ops/doctor.go)) |
| `BackupSpec.ExpectsOffMachine()` | `Manifest.ExpectsOffMachine(runtime)` | false | `doctor` ([`doctor.go:302`](../internal/lifecycle/ops/doctor.go)); the fleet row ([`fleet_row.go:115`](../internal/lifecycle/ops/fleet_row.go)) |
| `Manifest.Operation(name)` and `OperationSteps(name)` | each takes the runtime | `backup`, `restore` and `migrate` are not declared | the backup and restore ([`backup.go:287,1077,1154`](../internal/adapters/backup/hookbackup/backup.go), [`ops/backup.go:748,771,1278`](../internal/lifecycle/ops/backup.go)); the migrate step ([`apply.go:1029`](../internal/lifecycle/ops/apply.go)); attestation ([`attest_verify.go:303`](../internal/lifecycle/ops/attest_verify.go)), which reads the map today and moves to `OperationSteps`; the smoke test ([`apply.go:1397`](../internal/lifecycle/ops/apply.go)) passes the runtime through |
| `Manifest.EffectiveCompatibility()` | `EffectiveCompatibility(runtime)` | database `none`, and every `database_schema_*` zero | [`channel.go:853`](../internal/lifecycle/ops/channel.go), [`sync_release.go:192-193`](../internal/lifecycle/ops/sync_release.go), [`update_preview.go:81`](../internal/lifecycle/ops/update_preview.go) |

The `Operation` row is the rule that skips the data operations: an update
on a runtime that keeps no data finds no `migrate` step to run, and its
backup and restore find no hook, as a release that declared none would.
The backup and restore read the runtime from the installation and the
operations from the installed release, as RFC 0063 decision 7 reads the
release-wide key.

`Manifest.Compatibility` is a field, so the compiler cannot find its
readers. The gates that read it raw today read `EffectiveCompatibility(runtime)`
instead:

- `CheckUpgrade` at [`update.go:1139`](../internal/lifecycle/ops/update.go),
  [`sync_release.go:198`](../internal/lifecycle/ops/sync_release.go) and
  [`channel.go:856`](../internal/lifecycle/ops/channel.go);
- `AssessRollback` at [`rollback.go:113-114`](../internal/lifecycle/ops/rollback.go)
  and [`apply.go:1209`](../internal/lifecycle/ops/apply.go);
- the schema an apply records, at [`apply.go:1078,1207`](../internal/lifecycle/ops/apply.go);
- the unknown-schema warning at [`update.go:1154`](../internal/lifecycle/ops/update.go),
  the fallback at [`update.go:138`](../internal/lifecycle/ops/update.go), and
  `update --check` at [`check.go:193`](../internal/lifecycle/ops/check.go).

Zeroing the schema keys, not only setting the database to `none`, is what
those gates need: `CheckUpgrade` reads the bounds whenever an installation
recorded a schema ([`version.go:429-437`](../internal/domain/version.go)),
and `update` warns of an unchecked schema whenever the target declares a
maximum. Each gate is tested with a launchd installation whose release
gives Compose bounds that would refuse it (§6).

Two declarations are refused as saying one thing twice:

- a runtime's `data: none` beside the release's;
- `data: none` on every declared runtime, which is the release's key, and
  which would leave the data operations above declared and never run.

### 5.5 Schema and the floor

`RuntimeDecl` gains two fields:

```go
// RunsOn narrows the platforms this runtime runs on (RFC 0084).
RunsOn []Platform `yaml:"runs_on" json:"runs_on,omitempty"`

// Backup says what this runtime's installations keep (RFC 0084).
Backup *RuntimeBackup `yaml:"backup" json:"backup,omitempty"`

type RuntimeBackup struct {
	Data BackupData `yaml:"data" json:"data,omitempty"`
}
```

Reflection renders both, with `runs_on` as the `KnownPlatforms` enum.
`tools/schemagen` regenerates the checked-in schema.

There is one floor per phase: `RuntimePlatformsMinManagerVersion` for
`runs_on` and `RuntimeDataMinManagerVersion` for a runtime's `backup`. Each
is the minor that ships its phase, and they share a value when both ship in
one minor. `Validate` requires each when its key is present, as
`declaresPlatforms` does. An older manager decodes the manifest strictly
and refuses either key. The floor makes that refusal name the version in
its lenient preamble, before the strict decode. This is the readers-first
order RFC 0076 decision 2 sets for its own changes: a manager reads the keys
before a release relies on them, and a release relying on them names that
manager.

### 5.6 Alternatives considered

- **`on` as the key** (#656's example). YAML 1.1 reads an unquoted `on` as
  `true`, and linters such as yamllint flag it as a truthy key. A vendor
  whose tooling is 1.1 would see a boolean key and no list.
- **`platforms` as the key.** It is taken by the profile map (RFC 0055
  decision 3), and RFC 0074 decision 7 declined a runtime-wide list for that
  reason. Two meanings for one key, chosen by the value's shape, is a trap.
- **Counting the runtimes the host can drive** (#656's own wording). It
  makes the choice depend on the user running `init`, as §5.2 says, and
  counting by what is installed is the probe RFC 0023 decision 50 rules out.
- **Inferring `data: none` from the runtime's capability.** launchd answers
  neither volume capability, so its installations could be taken as keeping
  no data with no key at all. But a native program can keep data in files a
  backup hook would capture. RFC 0063 made "keeps no data" the vendor's
  claim, and a runtime's capability is not that claim.
- **Data per platform.** Compose on a Mac keeps volumes. The question is
  which runtime holds the data, not which platform.
- **Two bundles.** That is today's answer, with every template, task and
  parameter copied into both.
- **A preferred runtime per platform**, such as `default: compose` on Linux.
  It picks among runtimes that both run, which is the guess.

## 6. Tests

The acceptance list from #656:

- A release declares `compose` with `runs_on: [linux]` and a named volume in
  its Compose file, and `launchd` with `backup.data: none`.
  - `init` with it needs no `--runtime` on Linux, which takes Compose, or on
    a Mac, which takes launchd. Tested through `runtimeForRelease` with each
    platform, and through `init` in the suite with `Deps.Platform` set.
  - `release verify` passes it.
  - A Compose installation of it backs up its volume as before. A launchd
    installation's backup is accepted with no product data and runs no
    `backup` operation.
- A release declaring `compose` and `quadlet`, neither narrowed, still needs
  `--runtime` on Linux, with and without the root runtime set.

The refusals:

- `runs_on` empty, outside `KnownPlatforms`, or naming a platform outside
  `requirements.platforms` (`Validate`);
- `runs_on` that shares no platform with the adapter; a release platform
  no runtime runs on; a profile narrowed only outside `runs_on`
  (`release verify`);
- `--runtime` naming a runtime narrowed away from this platform;
- `update`, `sync`, `apply` of a staged release, `import` and
  `init --repair` to a release that narrows the installation's runtime
  away, while `PlatformRefusal` passes it;
- a runtime's `data: none` beside the release's, or on every runtime;
- a named volume in the files of a runtime that keeps no data;
- launchd declared with no `data: none` at all, still refused by capability;
- each key without its floor.

A launchd installation of a release that gives Compose a `migrate`
operation, `backup.off_machine: expected` and schema bounds its recorded
schema would fail: `update` runs no `migrate` step, `doctor` and the fleet
row report no off-machine expectation, and `CheckUpgrade`,
`AssessRollback`, the unknown-schema warning and `update --check` each pass
it. `release show` lists each runtime's `runs_on` and data.

## 7. Docs

- The manifest reference: `runtimes.<name>.runs_on` and
  `runtimes.<name>.backup.data`, and which release-wide backup keys a
  runtime that keeps no data does not apply.
- The `init` reference: how the runtime is chosen, with the count by
  platform and the root case stated.
- The runtimes explanation: one release for Linux and a Mac, with the #656
  shape as the worked example.
- The CHANGELOG, under Added, for each phase.

## 8. Out of scope

- **Moving an installation to another runtime.** RFC 0023 decision 3 locks
  it. A vendor who narrows Compose to Linux strands a Mac's Compose
  installations at their current release; §9 says so.
- **Narrowing operations, parameters or secrets per runtime.** §5.4 covers
  the data operations, the only ones a runtime that keeps no data cannot
  run. Anything else can wait for a release that needs it.
- **A runtime chosen by the console.** The console offers what `init`
  allows; no new question is added.

## 9. Risks

- **A narrowing strands installations.** A release that narrows Compose to
  Linux refuses to update a Mac's Compose installation. The refusal names
  `runs_on`, and the docs tell vendors that narrowing a runtime retires its
  installations on the other platform.
- **A reader keeps the release-wide value.** Any caller left reading the
  whole release would refuse a volume, run a `migrate` step, report an
  off-machine expectation or apply a schema gate wrongly. Replacing the
  four accessors in §5.4, rather than adding beside them, makes every caller
  name a runtime at compile time. `Manifest.Compatibility` stays a field the
  compiler cannot track; the per-gate tests in §6 are its guard.
- **Skipped operations surprise a vendor.** A `backup` operation written for
  Compose is not run on launchd. That is the point, but a vendor could
  expect otherwise. The manifest reference says so, and `release show`
  lists the data each runtime keeps.

## 10. Unresolved questions

- **The counting rule** (decision 2). #656 says to count the runtimes "the
  host's platform runs and its manager drives". This RFC counts by platform
  alone, for the root case in §5.2. The author rules.
- **The key names** (decisions 1 and 7): `runs_on`, and `backup.data` under
  the runtime.
- **Refusing `data: none` on every runtime** (decision 10). Allowing it would
  only leave operations declared and never run, but a vendor adding a third
  runtime later might prefer the per-runtime form.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `ASSUMED` | **The key is `runtimes.<name>.runs_on: [platform…]`.** Absent, a runtime runs wherever its adapter and the release do, as today. Not `on`, which YAML 1.1 reads as a boolean, and not `platforms`, which the profile map holds (RFC 0055 decision 3, RFC 0074 decision 7). |
| 2 | `LOCKED` | **`init` counts declared runtimes by platform, never by what this host can drive now.** A runtime's platforms are its adapter's answer, `runs_on` and `requirements.platforms` intersected. One left is taken; none is refused; two or more ask for `--runtime`. `canDrive` refuses after the choice, as today. Counting drivable runtimes would let root take Compose where a user is asked, the guess RFC 0023 forbids, and counting installed tools is the probe its decision 50 rules out. Locked because install scripts written against one rule break under the other. Narrows #656's wording; needs the author's ruling. |
| 3 | `ASSUMED` | **A declared runtime with no adapter in this build counts** wherever `runs_on` and the release allow, so `init` asks rather than taking the other runtime. |
| 4 | `ASSUMED` | **`--runtime` naming a runtime that does not run on this platform is refused,** naming the runtime's platforms. |
| 5 | `ASSUMED` | **`runs_on` is checked twice.** `Validate` refuses an empty list, an unknown platform, and a platform outside `requirements.platforms`. `release verify`, which knows the adapters, refuses a `runs_on` sharing no platform with its adapter, a release platform no runtime runs on, and a profile narrowed only outside `runs_on`. |
| 6 | `ASSUMED` | **A release that narrows an installation's runtime away from its platform is refused** by `update`, `apply`, `sync`, `installation import` and `init --repair`, before anything is staged. `PlatformRefusal` passes such a release, so a new `Manifest.RuntimeRefusal(runtime, platform)` is called with the installation's runtime at each path (§5.3). The runtime never moves (RFC 0023 decision 3). |
| 7 | `ASSUMED` | **Data per runtime is `runtimes.<name>.backup.data: none`.** It has the release key's one value, and a runtime keeps no data when the release or the runtime says so. `Manifest.KeepsNoData(runtime)` replaces `BackupSpec.KeepsNoData`. |
| 8 | `ASSUMED` | **Each reader of an installation's data asks about one runtime.** `KeepsNoData`, `ExpectsOffMachine`, `Operation`/`OperationSteps` and `EffectiveCompatibility` take the runtime and replace the accessors they extend, so the compiler names every caller; the gates that read `Manifest.Compatibility` raw move to `EffectiveCompatibility(runtime)`, which zeroes the schema keys for a runtime that keeps no data (§5.4). |
| 9 | `ASSUMED` | **Release-wide backup keys stay allowed beside a runtime that keeps no data, and do not apply to it.** Through the accessors of decision 8, its installations find no `backup`, `restore` or `migrate` operation, read no `backup.volumes`, report no `backup.off_machine`, and see the database as `none` with no schema bounds. |
| 10 | `ASSUMED` | **Saying it twice is refused:** a runtime's `data: none` beside the release's, and `data: none` on every declared runtime, which is the release's key. |
| 11 | `ASSUMED` | **One floor per phase**, `RuntimePlatformsMinManagerVersion` and `RuntimeDataMinManagerVersion`, each the minor that ships it and equal if both ship together. `Validate` requires each when its key is present. |
| 12 | `OPEN` | **Where `init` learns the platforms of a runtime this host does not drive.** Lean: the inert adapters the CLI builds for `release verify` (`root.go:1092`), handed to `Deps` and to `RuntimeForManifest`, which then takes the platform and that list as arguments. Settled by whichever keeps `ops` free of adapter imports. |
| 13 | `OPEN` | **The wording of the zero- and many-runtime refusals,** and whether `release show` prints `runs_on` per runtime or per platform. Settled in P1 against the existing messages in `runtimeForRelease`. |
| 14 | `ASSUMED` | *(2026-12-10, from P1's build; see `logs/rfc-0084.md`, decision 6, entry at 2026-12-09T22:55:00Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 6: `installation import` does not refuse; the update or apply after it does.** An import writes the exported installation, its secrets and its identity, and stages no release: bundles are not carried in an export (`internal/lifecycle/ops/recovery.go:379-382`). It has no manifest to ask, so it keeps `canDrive`'s refusal only (`recovery.go:425`), and the first `update` or `apply` after it meets `RuntimeRefusal` before anything is staged. Decision 6's list reads `update`, `apply`, `sync` and `init --repair`. |
| 15 | `ASSUMED` | *(2026-12-10, from P1's build; see `logs/rfc-0084.md`, unlisted, entry at 2026-12-09T22:56:00Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 5: its two release-wide refusals apply from `RuntimePlatformsMinManagerVersion`.** Refusing a release platform no runtime runs on, and a profile narrowed only where its runtime does not run, would newly refuse releases verified today, such as a Quadlet-only release declaring `linux` and `darwin`. A release declaring the floor, as any release writing `runs_on` must (decision 11), meets both; one declaring less is judged as before, the order RFC 0074 took for a runtime that runs nowhere (`internal/cli/release.go:699-704`). |
| 16 | `ASSUMED` | *(2026-12-10, from P2's build; see `logs/rfc-0084.md`, unlisted, entry at 2026-12-09T23:14:00Z; recorded as proposed on the author's ruling, 2026-12-10)* **Refines decision 7: a runtime's `backup` block says `data: none`, or is absent.** `backup: {}` says nothing, and is refused as a value other than `none` (`internal/domain/manifest.go:2132-2135`), as `platforms: {}` under a runtime is refused for narrowing nothing. The release-wide key keeps absent as its only other value. |
| 17 | `ASSUMED` | *(2026-12-11, from #699, for #697; see `logs/issue-697.md`, the unlisted entry at 2026-12-11T13:36:00Z; recorded as proposed on the author's ruling, 2026-12-11)* **A runtime declares `runtimes.<name>.requirements.tools`. It adds to the release-wide `requirements.tools`, and an entry of the same name replaces the release-wide constraint for that runtime; `apply` and `doctor` check `Manifest.ToolsFor(runtime)` for the installation's runtime.** §8 left narrowing per runtime to the release that needs one, and #697's does: a release pinning docker and compose for its Compose installations failed preflight on a Mac under launchd, where neither is used. `ToolsFor` takes the runtime as decision 8's accessors do (`internal/domain/manifest.go:1667`, `internal/lifecycle/ops/apply.go:316`, `internal/lifecycle/ops/doctor.go:308`). Inferring which tools a runtime uses was declined: a release may name any tool, and only the vendor knows which runtime needs it. |
| 18 | `ASSUMED` | *(2026-12-11, from #699, for #697; see `logs/issue-697.md`, the entry on decision 11 at 2026-12-11T13:36:01Z; recorded as proposed on the author's ruling, 2026-12-11)* **Refines decision 11: `runtimes.<name>.requirements` needs `RuntimeToolsMinManagerVersion`, the minor that ships it, and names at least one tool.** It is 0.26.0, since a 0.25 manager decodes `runtimes.<name>` strictly and refuses `requirements` there (`internal/domain/manifest.go:971`). The key is floored when written as null too, as `runs_on` and `backup` are (#673). An empty block, or one whose `tools` names nothing, is refused, as decision 16 refuses `backup: {}`: it says nothing. |
| 19 | `ASSUMED` | *(2026-12-11, from #699, for #697; see `logs/issue-697.md`, the unlisted entry at 2026-12-11T13:36:02Z; recorded as proposed on the author's ruling, 2026-12-11)* **A secret's `services` must name services some declared runtime defines. Each runtime restarts only those it defines, and a secret naming none of a runtime's services restarts nothing there.** `release verify` required a secret's services in every runtime's files, so #697's release needed a placeholder launchd service that only exits. As RFC 0080 already finds a secret's service in any of one runtime's platforms, a service any runtime's files define now passes; a name no runtime defines is refused once, naming no runtime, and the check is skipped while any runtime's files include ones verify could not follow (`internal/cli/release.go:728`, `:889`). |

## 12. Phasing

- **P1, `runs_on`:** §5.1 to §5.3, decisions 1 to 6, 11 and 12, with
  `RuntimePlatformsMinManagerVersion`. It lets the #656 release install
  with no `--runtime`, but `release verify` still refuses its Compose volume.
- **P2, data per runtime:** §5.4, decisions 7 to 10, with
  `RuntimeDataMinManagerVersion`. It completes #656's acceptance list.

The two phases are independent of each other's code, and either can go
first. #656 is satisfied only when both have shipped, so they should land
in one minor and share one floor value.
