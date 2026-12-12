# RFC 0074 — A native service runtime: launchd on macOS and SCM on Windows

- **Status:** 📝 Draft — proposed 2026-12-04. Decisions 1–6 were agreed by
  the author the same day, in the discussion on #529. On 2026-12-05 the
  prose was brought in line with the phase issues as the author updated them
  (#528, #529, #532–#535), and decisions 7–15 and 17 were ruled as the
  author's recorded leans. Decision 16 is superseded by 20, and rows 18–27
  answer what the updated issues and RFC 0075 asked. Rows 28 and 29 were
  proposed by review of #552, and row 30 to match RFC 0079 decision 4
  (#554), all ruled as leaned. P1 shipped in #572. Decisions 31 to 40
  record what its build and review added, from
  [logs/rfc-0074.md](../logs/rfc-0074.md), accepted by the author in #618.
  P2 shipped in #638, after RFC 0080's P1 (#620). Decisions 41 to 60 record
  what its build and review added, from the same log, accepted by the
  author in #640. P3 shipped in #641. Decisions 61 to 84 record what its
  plan, build and review added, from the same log, accepted by the author in
  #645. The contract lane (decision 83) and the authoring page (decision 58)
  are still to come~~, and decision 84 is open~~. Decision 85 records what
  #747 changed for #737, from [logs/issue-737.md](../logs/issue-737.md),
  and decisions 86 and 87 the author's ruling of decision 84 on 2026-12-13
  and what #749 built from it, from
  [logs/rfc-0074-decision-84.md](../logs/rfc-0074-decision-84.md), all
  accepted by the author in #750.
- **Scope:** Runs a release's services natively, under the host's own service
  manager and with no container engine: `launchd` on macOS and `scm`, the
  Windows Service Control Manager. They are two runtimes chosen at `init`
  beside `compose` and `quadlet`, over one shared internal layer. That layer
  takes a program from an `images` entry's native manifest, verifies it and
  unpacks it into a digest-keyed store, and carries out a service plan that
  starts services in order and restarts only what changed. launchd is built
  first, and SCM, the second adapter, grades the shared layer.
  **Contract changes:** two runtime names under `runtimes:`, whose files are
  native service definitions, behind a `min_manager_version` floor; a marker
  an image publisher puts on a native payload; and, as decision 8 leans, no
  new method on `ports.Runtime`, with anything a native adapter needs added
  as an optional capability. **Out of scope:** Windows as a host, which is
  RFC 0079 (#534) and this RFC's P4; the platform and runtime values
  templates read, which are RFC 0080 (#528); backup and restore of native
  data, since v1 takes only releases that keep no data; any network policy,
  which is the product's; boot steps under launchd or SCM (RFC 0075, decision
  18 here); Network Extensions; rootless or per-user installations; a native
  runtime on Linux; and moving an installation between runtimes.
- **Related:** [`internal/ports/runtime.go`](../internal/ports/runtime.go)
  (`Runtime`, `Stats`, `RunOptions`, `DefinitionDrifter`, `BundleReader`);
  [`internal/cli/runtimes_darwin.go`](../internal/cli/runtimes_darwin.go)
  and [`runtimes_linux.go`](../internal/cli/runtimes_linux.go)
  (`hostRuntimes`); [`internal/cli/engine_darwin.go`](../internal/cli/engine_darwin.go)
  (`engineRunner`, `engineUser`);
  [`internal/adapters/supervisor/launchd/launchd.go`](../internal/adapters/supervisor/launchd/launchd.go);
  [`internal/domain/manifest.go`](../internal/domain/manifest.go)
  (`RuntimeDecl`, `Platform`, `KnownPlatforms`);
  [`internal/lifecycle/ops/apply.go`](../internal/lifecycle/ops/apply.go)
  (`applySteps`, `stepPullImages`);
  [`internal/adapters/imagepack/imagepack.go`](../internal/adapters/imagepack/imagepack.go);
  [`internal/infra/atomicfs/archive.go`](../internal/infra/atomicfs/archive.go)
  (`ExtractTarZst`); [`internal/adapters/hooks/hooks.go`](../internal/adapters/hooks/hooks.go);
  [`internal/ports/render.go`](../internal/ports/render.go) (`TemplateData`);
  [`tools/runtimecheck/check.go`](../tools/runtimecheck/check.go);
  [0023](0023-runtimes-beyond-compose.md) (the runtime port, graded by a
  second adapter); [0055](0055-macos-as-a-host-for-an-installation.md)
  (macOS as a host, and its launchd supervisor);
  [0031](0031-images-of-pruned-releases.md) (which images a prune removes);
  [0032](0032-secrets-a-non-root-container-can-read.md) (secret `owner`);
  [0040](0040-keeping-an-installation-down.md) (`stop` and `start`);
  [0063](0063-a-release-that-keeps-no-data.md) (`backup.data: none`);
  [0064](0064-a-secret-delivered-as-an-environment-variable.md) (`env`
  secrets); [0071](0071-a-release-can-start-a-new-container-beside-the-running-one-before-stopping-it.md)
  (replacing one Compose service without a gap);
  [0044](0044-configuration-drift-an-operator-can-see.md) (drift is a
  warning); [0075](0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot.md)
  (boot steps, which leaves the native runtimes to this RFC); RFC 0079,
  Windows as a host (#534); RFC 0080, platform and runtime values (#528).
  Issues: #528 (platform and runtime values, RFC 0080, a prerequisite of P2),
  #532 (P1), #533 (P2), #529 (P3), #534 (Windows as a host, RFC 0079, P4),
  #535 (P5), #545 (boot steps); morzecrew/platform-images#219, #222 and #223;
  morzecrew/dotdash#456 and #457.
- **Discussion:** #529, where decisions 1–6 were agreed; the PR that proposed
  this RFC (#536); and the phase issues as the author updated them on
  2026-12-04, which the PR of 2026-12-05 brought the prose in line with.
- **Origin:** the author's draft of 2026-12-04, a generic design whose
  closing note says nothing in it was checked against the code or the
  schemas; #529's sketch of a launchd runtime; and
  morzecrew/platform-images#219, which built the first native payload and
  measured it on a Mac. This RFC keeps the draft's architecture and its safety
  content, and measures the rest against the code (§3).

---

## 1. Summary

A release can declare `runtimes.launchd` beside `runtimes.compose`. An
installation created with `init --runtime launchd` runs that release's
services as LaunchDaemons on a Mac with no Docker, which is what a service
that has to act on the Mac itself needs. A service's program comes
from an `images` entry, still pinned by its index digest: the runtime takes
the index's manifest for the host's platform that carries the native-payload
marker, checks every blob by digest, and unpacks it into
`/opt/<installation>/images/<name>/<digest>/`. A program may instead be a
file of the verified release, for a script that needs only the OS's tools.

Services start in dependency order, and a dependant waits for each service it
depends on to be healthy. On `apply`, `update` and `rollback`, a service whose
rendered definition and program digest are both unchanged keeps running, so a
kill switch stays up while the proxy beside it is replaced. An explicit stop
is not undone by a crash restart, nor by a reboot. A failed update brings back
the previous release's definitions, whose payloads are still on disk.

The runtime owns the services' lifecycle and readiness and nothing about the
network: routes, DNS, a firewall and their cleanup are the release's. It maps
no boot step (RFC 0075): under a native runtime, what a release needs at boot
is a service the service manager starts at its own load. `scm` is the same
runtime on Windows, built after Windows becomes a host (RFC 0079), and it
corrects the shared layer's interfaces as Quadlet corrected the runtime port.
v1 takes only releases that keep no data.

## 2. Motivation

- **RFC 0055 named this RFC.** Its non-goals rule out whole-machine routing
  on a Mac: "It needs the proxy running natively, which is a runtime that is
  not Compose, and that is another RFC" (0055 §4, decision 10). A container's
  TUN routes Docker Desktop's VM, never the Mac (0055 §5.7).
- **The tunnel is the first case, not the only one** (#529). Docker Desktop's
  VM is the host every container on a Mac sees, so nothing that has to act on
  the Mac itself can run in one: what needs the Mac's network stack (a tunnel
  that routes the machine, a host firewall, a resolver for the Mac), what
  needs its devices or system services (hardware on USB, SystemConfiguration,
  the keychain), and an agent that observes the Mac (host metrics, its logs,
  files outside a shared folder).
- **The bundle exists, and on a Mac it is half of itself.** On Linux,
  morzecrew/dotdash's client has a `tun` profile that routes the whole
  machine, with a kill switch that outlives Xray and a DNS capture into the
  TUN. On a Mac it is a proxy port only (`runtimes.compose.platforms: {tun:
  [linux]}`, morzecrew/dotdash#455). A proxy port needs per-app settings, many apps
  ignore it, and nothing stops traffic when the tunnel is down. People who
  want the whole machine routed reach for a GUI client and lose the signed
  release, rollback, secrets, health and fleet facts morzer gives the same
  bundle on Linux.
- **Everything the profile needs is open to a root process outside a
  container.** On macOS: a utun Xray opens itself, a pf anchor loaded by a
  second daemon, and a resolver entry through SystemConfiguration, with no
  Network Extension and no entitlement. On Windows: Wintun, WFP and the IP
  Helper routes. None of these can run in a container, and all of them can
  run under launchd or SCM.
- **Windows has the same wall.** Docker Desktop and WSL2 are a Linux VM
  again, so a TUN there routes the VM. RFC 0055 §9 names the same false
  success under WSL2, where a `[linux]` TUN profile would route only the WSL
  VM, and leaves it to the Windows design.
- **Two adapters would otherwise write the same code twice.** Taking a
  program from an index, verifying it, unpacking it safely, keeping rollback
  generations, ordering services and deciding what an update restarts do not
  depend on the service manager. Supervising a process does. And building
  only launchd would leave the shared part a guess: RFC 0023's own lesson is
  that a port with one implementation is not yet an abstraction (0023 §1).

## 3. Current state

Measured on `main` at `cf7bbfd5`, 2026-12-04. The files cited are unchanged
at `06d5d432`, where on 2026-12-05 the template view was corrected and the
last three bullets were added.

- **The runtime port has 14 methods, and one comment a native runtime
  breaks.** `ports.Runtime` ([`runtime.go:26`](../internal/ports/runtime.go))
  is `Name`, `Validate`, `Pull`, `Up`, `Down`, `Restart`, `Stop`, `Start`,
  `RunOneShot`, `Exec`, `ExecInteractive`, `Status`, `Logs` and `Stats`.
  - `Stats` is mandatory "because every runtime this port targets is a
    container runtime" (`runtime.go:128-138`). A native runtime is not one.
    The same comment allows "a refusal with a reason".
  - `ExecInteractive` may already return `domain.ErrUnsupported`
    (`runtime.go:95-100`).
  - `RunOptions.Mounts`, a task's input files (RFC 0041), must be refused by
    a runtime that cannot mount one (`runtime.go:287-290`).
  - Of the optional capabilities, `DefinitionDrifter` (`runtime.go:708`) and
    `BundleReader` (`:786`) fit a native adapter. `ImageIngester` (`:655`)
    does not: there is no local image store to load into.
- **A Mac runs Compose alone.** `hostRuntimes` on darwin returns nil
  ([`runtimes_darwin.go:10`](../internal/cli/runtimes_darwin.go)). On Linux it
  adds Quadlet for a user and nothing for root
  ([`runtimes_linux.go:19`](../internal/cli/runtimes_linux.go)), which is
  0023 row 51: "root is offered no runtime beside the incumbent". The release
  commands read a bundle with a Compose and a Quadlet adapter on any host
  ([`root.go:1079`](../internal/cli/root.go), row 54). A release that declares
  several runtimes needs `init --runtime` (row 50), and the runtime is fixed
  for the installation's life (row 3,
  [`installation.go:398`](../internal/domain/installation.go)).
- **A runtime's manifest block has no room for a key of its own.**
  `RuntimeDecl` ([`manifest.go:450`](../internal/domain/manifest.go)) is
  `files`, `profiles`, `combinable`, `platforms` and `options`.
  - One `files` key for every runtime is 0023 decision 10. Deciding which
    keys are legal would mean asking which runtime a block is, which is a
    branch on a runtime's name above `internal/adapters`, and decision 7
    forbids it.
  - `runtimes.<r>.platforms` is already a map from profile to platforms
    (`manifest.go:469`, RFC 0055 decision 3). #529's `platforms: [darwin]`
    under a runtime would not decode there.
  - `KnownPlatforms` is `linux` and `darwin` (`manifest.go:868`). The floor
    for the platform keys is 0.18.0 (`manifest.go:882`), not the 0.16.0 RFC
    0055 named.
- **The launchd supervisor already does to launchd most of what a launchd
  runtime would.** RFC 0055's adapter
  ([`launchd.go`](../internal/adapters/supervisor/launchd/launchd.go)):
  - writes plists into `/Library/LaunchDaemons` (`:36`), labelled
    `dev.morzer.<installation>` and `dev.morzer.<installation>-backup` and so
    on (`:42`, `:137-152`), atomically and at mode `0644` (`:453`);
  - puts back the old plists when an install fails (`:421-442`), and reloads
    a changed one, since "launchd reads a plist when it loads it" (`:513`);
  - runs `launchctl bootstrap`, `bootout`, `kickstart`, `enable`, `disable`
    and `print` (`:619-669`), and checks a label before it reaches a path or
    an argv (`:791`).

  Its jobs run as root, and no plist sets `UserName`. It owns a fixed list of
  labels per installation (`Labels`, `:148`), so a runtime's labels are never
  its. That is 0023 decision 6: the supervisor owns the manager's units and
  the runtime owns the product's, whatever binary both call.
- **Images reach an engine, never the host.** The `pull-images` step
  ([`apply.go:886`](../internal/lifecycle/ops/apply.go)) passes the pinned
  references to `Runtime.Pull`. On Compose that runs `docker pull` for each
  one the engine lacks
  ([`compose.go:492-517`](../internal/adapters/runtime/compose/compose.go)).
  The step is skipped under `apply --startup`, so a machine boots without a
  network (`apply.go:898`). A bundled image (`from: bundle`,
  [`image.go:34`](../internal/domain/image.go)) is loaded from the bundle's
  OCI layout through `ImageIngester` and the manager's loopback registry
  ([`ingest.go:108`](../internal/lifecycle/ops/ingest.go)), through a relay on
  a Mac (RFC 0060). Nothing fetches a manifest for any platform but Linux, and
  nothing unpacks a layer onto the host. oras-go v2.7.0 is a dependency
  ([`go.mod:32`](../go.mod)). It serves the OCI bundle source and `release
  pack`, whose `--platform` already selects one manifest from an index
  ([`imagepack.go:232`](../internal/adapters/imagepack/imagepack.go)).
- **An extractor with the right refusals exists, for one format.**
  `ExtractTarZst` ([`archive.go:67`](../internal/infra/atomicfs/archive.go))
  writes through an `os.Root`. It refuses links and every entry that is not a
  regular file or a directory (`:377-389`), and absolute paths and `..`
  (`:476`). It bounds sizes while it writes, and keeps only the executable
  bit, as `0755` or `0644` (`:504`). It reads zstd; image layers are gzip.
- **On a Mac every secret render belongs to Docker Desktop's user, and
  refuses without it.**
  - The darwin wiring gives each rendered secret, and its directory, to the
    owner of `/var/run/docker.sock`
    ([`engine_darwin.go:42`](../internal/cli/engine_darwin.go),
    `root.go:1082-1083`,
    [`sopsage.go:81-88`](../internal/adapters/secrets/sopsage/sopsage.go);
    RFC 0055 decisions 17 and 19). It refuses when no engine answers there
    ([`user.go:30-33`](../internal/adapters/dockerdesktop/user.go)).
  - A hook first waits for a docker CLI that only root can replace
    (`engine_darwin.go:23-31`, `root.go:1095-1096`; decisions 22 and 24). It
    is refused when neither Docker Desktop nor a CLI on `PATH` is found
    ([`cli.go:215`](../internal/adapters/dockerdesktop/cli.go), `:564`).

  So a Mac with no Docker renders no secret and runs no hook today. RFC
  0032's `owner` is not enforced inside a container on a Mac (decision 17).
- **Templates cannot ask for a platform or a runtime.** `TemplateData`
  ([`render.go:42`](../internal/ports/render.go)) has no platform and no
  architecture. It carries the whole installation record
  ([`ops.go:1839`](../internal/lifecycle/ops/ops.go)), but a template reads a
  view of it that holds the identity and addressing alone, "deliberately less
  than the installation holds"
  ([`gotemplate/render.go:190-246`](../internal/adapters/render/gotemplate/render.go)),
  so `.Installation.Runtime` does not resolve. The record's `Runtime` is
  empty on an installation created before schema 9
  (`installation.go:373-398`). Neither Compose interpolation nor the hook ABI
  carries a platform. #528 adds all three, and RFC 0080 designs them.
- **The hook ABI is POSIX.** morzer runs a hook as an executable from the
  release root, not through a shell.
  - It refuses a hook without the executable bit
    ([`hooks.go:119`](../internal/adapters/hooks/hooks.go)).
  - It passes the result channel as fd 3 (`hooks.go:164`,
    [`ports/hooks.go:218`](../internal/ports/hooks.go)).
  - It runs the hook in a process group of its own, which a timeout signals
    ([`exec.go:224`](../internal/infra/exec/exec.go)).

  Bundles write their hooks as `sh` scripts, which run under a Mac's BSD
  userland (RFC 0055 §5.9). Windows has no executable bit, no fd 3 passed
  this way, and no process group to signal.
- **Health checks already run on the host.** The `http`, `tcp` and
  `command` checks (`manifest.go:1442-1444`) are the manager's, and a
  `command` check runs from the release root under the hook ABI
  ([`health.go:143`](../internal/adapters/health/health.go)). They are
  release-wide and run after the start. Per-service readiness under Compose is
  the engine's health check, which a native runtime does not have.
- **The build is Linux and Apple silicon.** `.goreleaser.yaml` builds linux
  amd64 and arm64 ([`:28`](../.goreleaser.yaml)), and darwin arm64 behind a
  release record (`:46-48`). There is no windows target.
  `golang.org/x/sys` v0.50.0 is a dependency (`go.mod:30`), and its
  `windows/svc` packages are unused.
- **The vocabulary check knows four runtime words**: `compose`, `docker`,
  `podman` and `quadlet`
  ([`check.go:31`](../tools/runtimecheck/check.go)).
- **The first native payload exists.** morzecrew/platform-images#219,
  merged 2026-12-04, added a `darwin/arm64` manifest to the xray image's
  index:
  - `FROM scratch`: three gzip tar layers (Xray, geodata, entrypoint), and no
    user, environment or entrypoint in its config;
  - `usr/local/bin/xray`, `usr/local/bin/xray-entrypoint` and
    `usr/local/share/xray/{geoip,geosite}.dat`. The entrypoint runs the
    `xray` beside itself and reads geodata from `../share/xray`, so the files
    work wherever they are unpacked;
  - `XRAY_TUN_SYSTEM_DNS=1` makes the TUN the system resolver while Xray
    runs, and configd drops the entry whenever Xray exits, `kill -9`
    included. `XRAY_RUNTIME_DIR` must be set, since macOS has no `/run`. It
    runs as root, for the utun;
  - the index carries an attestation manifest, `unknown/unknown`, that
    references the darwin manifest, so a pull has to select by platform;
  - Docker on a Mac still pulls `linux/arm64` from the same index.

  It carries no native-payload marker yet (platform-images#222).
- **A log line's instant is the runtime's, or absent.** The `Logs` framing
  carries an instant "exactly when `LogOptions.Timestamps` was set", and the
  contract suite asserts it ([`runtime.go:105-118`](../internal/ports/runtime.go)).
  The moment the manager reads a line "is a different fact wearing the same
  name" (`runtime.go:316-324`). Only the structured form of `morzer logs` asks
  for instants ([`inspect.go:168`](../internal/lifecycle/ops/inspect.go)).
- **`release verify` reads the bundle and nothing else.** It is "the command a
  bundle vendor runs in their own CI"
  ([`release.go:277-306`](../internal/cli/release.go)), and reaches no
  registry. `release push --tag-images` does: it resolves each pinned digest
  in its own repository with "the credentials the ambient Docker
  configuration holds" ([`push.go:229-245`](../internal/adapters/source/oci/push.go)).
- **A definition that differs from the release's is a warning.**
  `checkDefinitionDrift` warns, "as config.drift is: a service created by
  hand, or by an older manager, can be what an operator meant"
  ([`config_diff.go:244-249`](../internal/lifecycle/ops/config_diff.go);
  RFC 0044 §5.4).

## 4. Goals / Non-goals

**Goals**

- A release that declares `launchd` installs, applies, updates, rolls back,
  stops, starts and is checked by `doctor` on a Mac with no container engine,
  with the commands, journal and fleet facts it has on Linux.
- A program comes only from a digest-pinned image's marked native manifest,
  verified blob by blob, or from a file of the verified release. The runtime
  runs nothing else.
- A service that an operation leaves unchanged keeps running through it.
- A crash is restarted by the service manager, without morzer. An explicit
  stop is undone by neither a crash restart nor a reboot.
- The shared layer is written once, and SCM corrects it. macOS never waits on
  Windows.
- Linux, Compose and Quadlet behave exactly as before.

**Non-goals**

- **Running a Linux image's binaries on macOS or Windows.** A native payload
  is built for its platform.
- **Container isolation.** A native service runs on the host as the user it
  declares. The docs say so; nothing claims an equivalent.
- **Network policy.** Routes, DNS, a firewall and their cleanup are the
  release's. The runtime owns lifecycle and readiness (§5.9).
- **Native data.** v1 takes only releases that keep no data (decision 5).
- **Moving an installation between runtimes.** The runtime is fixed at
  `init` (0023 decision 3; decision 13 here).
- **Windows as a host.** It is RFC 0079 (#534), and this RFC's P4.
- **Boot steps under launchd or SCM** (RFC 0075). A native runtime's own
  services cover what a release needs at boot (decision 18).
- **Network Extensions and system extensions.** They need a signed app and
  Apple entitlements.
- **Rootless or per-user installations, and a native runtime on Linux,**
  where Compose and Quadlet cover it.

## 5. Design

### 5.1 Two runtimes over one shared layer

- **Names.** `launchd` and `scm` are runtimes, each a `ports.Runtime`
  adapter under `internal/adapters/runtime/`. Both import one shared package
  (its name is P2's) that no layer above the adapters sees. There is no public
  `native` runtime (decision 6).
- **Selection** is as for every runtime. A release declaring one runtime
  installs with it; one declaring several needs `init --runtime launchd`
  (0023 row 50). A runtime with no adapter on this host is refused at `init`,
  never replaced by another (0023 decision 5).
- **Wiring.** `hostRuntimes` on darwin returns the launchd adapter for root,
  who is the manager on a Mac (RFC 0055 decision 13). This amends 0023 row 51
  on darwin, where root is offered a runtime beside the incumbent because this
  runtime needs root, as Quadlet needs a user. The release commands read both
  adapters' files on any host (row 54). Windows wiring is P4's and P5's.
- **Building order** (decision 1). P1 and P2 build the shared layer with
  launchd as its only user. P2's review sets each shared interface beside
  what SCM will need of it, on paper, in the task log. P5 may change those
  interfaces, and each change is logged, as 0023 §15 counted what Quadlet
  changed.
- **The vocabulary check** gains `launchd` and `scm` before either adapter
  exists, as `podman` and `quadlet` were added early (0023 decision 7b).
  `launchd` is also RFC 0055's supervisor's name, so any mention above the
  adapters the check then reports is classified in its inventory, not
  renamed.

### 5.2 The service files (P2)

The manifest names a native runtime as it names Compose: files, and the files
each profile adds. The files are service definitions, which only the
adapters read (0023 decision 10). Their exact syntax is decision 7; the lean
looks like this:

```yaml
requirements:
  platforms: [linux, darwin]
images:
  xray: registry.example/xray@sha256:…   # an index, pinned as today
runtimes:
  compose:
    files: [compose/compose.yaml]
    profiles: {tun: [compose/tun.yaml]}
    platforms: {tun: [linux]}
  launchd:
    files: [native/services.yaml]
    profiles: {tun: [native/tun.yaml]}
backup:
  data: none                              # v1 (decision 5)
```

```yaml
# native/tun.yaml, a launchd file
services:
  killswitch:
    program: {release: native/killswitch.sh}   # a file of the release
    args: [hold]
    user: root
  xray:
    program: {image: xray, path: usr/local/bin/xray-entrypoint}
    args: [run]
    user: root
    group: _dotdash             # created if absent, removed on remove
    environment:
      XRAY_TUN_SYSTEM_DNS: "1"
      XRAY_RUNTIME_DIR: /var/run/dotdash-client/xray
    depends_on: [killswitch]
    restart: on-failure
    stop_timeout: 10s
    health:
      - {type: tcp, address: "localhost:7890"}
```

- **What a service says.**
  - `program`: an `images` entry and a path relative to its payload, or
    `release:` and a path inside the unpacked release. Never an absolute
    host path.
  - `args`: an argument vector; nothing goes through a shell. `working_dir`
    defaults to the payload's root, or the release root for `release:`.
  - `environment`: values that are not secret, interpolated with the
    variables Compose files get
    ([`variables.md`](../pages/docs/reference/variables.md)), so a parameter
    has one name on every runtime (0023 §4.3). RFC 0080 adds the platform and
    architecture to them. An `env` secret (RFC 0064) is delivered as each
    runtime can: by the runner on SCM (decision 22), and not at all under
    launchd in v1 (decision 15).
  - An identity, which is the adapter's to read: `user` and `group` for
    launchd, either of which the adapter may create (decision 19), and an
    account for SCM (decision 11).
  - `depends_on`, `restart` (`on-failure`, `always` or `no`),
    `stop_timeout`, and optional per-service `health` checks, a list in the
    shape of `health.checks`. The manager runs them, as it runs those.
  - `oneshot: true`: a task that `Up` never starts and `RunOneShot` runs, as
    Quadlet's `Type=oneshot` is (0023 row 60).
- **Profiles overlay files** by service name, as a Compose override merges.
- **Unknown fields are refused** by the adapter's `Validate`, as the manifest
  decodes strictly.
- **Validation runs before anything on the host changes**, in
  `validate-runtime`, which already comes before the pull (`apply.go:279-280`).
  It refuses:
  - a program that is missing or ambiguous, or that does not resolve on
    every platform the runtime runs on;
  - a path that is absolute or escapes its root;
  - a dependency cycle, or a `depends_on` naming no service;
  - an identity the adapter cannot give;
  - a profile combination the release does not allow (RFC 0053);
  - a release without `backup.data: none` (decision 5);
  - an `env` secret under launchd (decision 15).

  An image with no marked manifest for the host is refused by `Pull`, which
  also runs before any service is touched. `release verify` validates each
  file once per platform the runtime runs on, with RFC 0080's values (#528).
- **Refused shapes.** A key named per runtime, such as
  `runtimes.launchd.services` in #533's sketch, is what 0023 decision 10,
  `LOCKED`, removed. A runtime-wide
  `platforms: [darwin]` cannot decode where a profile map already is. Which
  platforms an adapter runs on is the adapter's to say (decision 8), and
  `release verify` refuses a release declaring `launchd` whose
  `requirements.platforms` lacks `darwin`.

### 5.3 Native payloads (P1)

- **Selection.** The `images` reference names an index, pinned by its
  digest as today. The runtime takes the one manifest whose descriptor names
  the host's os and architecture and carries the native-payload marker
  (decision 3). It skips attestation manifests (`unknown/unknown`).
  - An index with no marked manifest for the host is refused, naming the
    image and the platform. So is one with two.
  - A manifest without the marker is never a payload, whatever its platform.
    `windows/amd64` in an index normally means a Windows container image.
  - The marker is read on the manifest itself, which is what the payload is,
    and on its descriptor in the index, so selection need not fetch every
    manifest. When the two disagree, the image is refused. The marker's form
    is decision 9.
- **Verification.** oras-go fetches the manifest, its config and each layer,
  and every blob is checked against its digest. The index digest is pinned by
  the signed release (RFC 0004), which is where authenticity comes from: a
  digest proves integrity, not who published the bytes. In v1 only gzip tar
  layers are accepted, in their OCI and Docker media types. Any other layer
  type is refused, and so is a non-distributable layer. zstd layers are added
  when a payload needs them (#532); the release extractor already reads zstd.
- **The payload contract.** A payload is regular files and directories in
  gzip tar layers, applied in order. A path two layers both write as a
  regular file is refused; a directory they share is not. Only the
  executable bit is kept, as `0755` or `0644`. It has no entrypoint, user or
  environment. The service declares those, and a config that sets them is
  ignored. platform-images#219's manifest meets this contract as it stands.
- **Extraction** uses the release extractor's rules, shared rather than
  restated: the `os.Root`, the size and entry limits, and the refusal of
  links, device nodes, absolute paths and `..` (`archive.go:335-504`). Every
  link is refused, including one whose target stays inside the payload
  (decision 25). It
  adds a gzip reader and one OCI refusal, a whiteout entry (`.wh.`), since a
  payload only adds files. On Windows, P5 adds refusals for reparse points,
  reserved device names, alternate data streams and names that collide
  under case folding.
- **The store.** On macOS, `OptDir/images/<name>/<manifest digest>/`, such
  as `/opt/dotdash-client/images/xray/sha256-…/`. Root owns it, and nothing
  on the way to a program may be replaceable by another user, the rule
  `ReplaceableByNonRoot` checks
  ([`atomicfs.go:558`](../internal/infra/atomicfs/atomicfs.go)). A payload is
  unpacked into a staging directory on the same filesystem and renamed into
  place, so the digest's name is never on a partial tree. A directory already
  there under that name is the postcondition, which makes `Pull` idempotent.
  Windows uses the same layout under ProgramData, with ACLs, once it is a
  host.
- **At boot** the pull is skipped as it is for Compose (`apply.go:898`). The
  payload on disk is what lets a Mac come back without a network.
- **Bundled payloads.** An image `from: bundle` is read from the bundle's
  OCI layout instead of the registry. `release pack` copies a pinned index
  whole, with every manifest in it, the marked one included. It already
  refuses `--platform` for an index pin, since the manifest it would copy is
  not the digest the release pins (`imagepack.go:251`).
- **Generations.** A payload stays on disk while a release the installation
  keeps names it (`current`, `previous` and the retention count;
  [`paths.go:281-286`](../internal/domain/paths.go)). After an operation
  succeeds, a payload no kept release names is removed, which is RFC 0031's
  rule for an engine's images. The active and rollback generations are
  therefore always present.
- **`release verify`** checks that each image a native service names has a
  marked manifest for every platform its runtime runs on (decision 23). For a
  bundled image it reads the bundle's layout, offline as today. For a
  registry image it fetches the pinned index alone and reads its descriptors,
  with the ambient credentials `release push --tag-images` already uses. The
  manifest's own marker is checked at `Pull`. A release with no native
  runtime reaches no registry. The check is built in P2, since which images
  are native comes from the service files (§5.2).

### 5.4 The service plan (P2)

- **Order.** Services start in dependency order, and a dependant starts
  once each service it depends on is healthy, or running when it declares no
  check. They stop in reverse.
- **Restart only what changed** (decision 4). A service's definition digest
  is the SHA-256 of its canonical rendered definition: the program, by
  payload manifest digest or release file digest; the arguments, working
  directory and environment; the identity; the restart policy and stop
  timeout. The adapter records it where it writes the definition, and
  `DefinitionDrifter` reads it back. On `apply`, `update` and `rollback`,
  `Up`:
  - restarts a service whose digest changed;
  - starts one that is not installed;
  - stops and removes one the release no longer declares;
  - leaves every other service running.

  Every release gains from it, since nothing restarts without a reason, and
  a fail-closed release depends on it: its guard has to stay up while the
  service it guards is replaced (#533). A restart does not cascade. A dependant whose own definition did not change
  keeps running while its dependency is replaced, and waits for it only if it
  is itself (re)started. The rules that restart services today still apply on
  top: a parameter or secret change restarts the services it names
  ([`config.go:440`](../internal/lifecycle/ops/config.go)), and
  `--force-recreate` restarts them all. A rendered configuration file that a
  service reads, but its definition does not name, restarts it through those
  rules only, as on Compose.
- **A failed update** brings the previous release back through the same
  `Up` (`restorePreviousRuntime`), so the same rule holds there: a kill
  switch unchanged between the two releases is not touched by the update or
  by its undoing.
- **Interrupted operations.** Writing a definition and loading it are not
  one transaction on either OS. The recovery is morzer's: every step is
  idempotent and journalled (`apply.go:270`), and an unfinished operation
  holds every other until it is resumed (`gateUnfinished`,
  `apply.go:1502`). A native `Up` reconciles from what is on disk and what
  the service manager has loaded, not from what it last did. A definition
  written and never loaded, or loaded and never recorded, is converged by the
  next `Up`. The adapters keep no journal of their own.
- **One-shot tasks.** `RunOneShot` runs a `oneshot` service's program once,
  under its identity, and waits. It returns the exit status, and stdout apart
  from stderr, since facts are read from stdout. A task's input files (RFC
  0041) are refused in v1, as the port requires.
- **v1 scope** (decision 5). A native runtime answers neither
  `VolumeInspector` nor `VolumeCapturer`, so a backup holds the configuration
  and, with a recovery key, the export. RFC 0063 makes that a complete backup
  for a release that keeps no data, and `Validate` refuses any other release.

### 5.5 The launchd adapter (P3)

Each service is `/Library/LaunchDaemons/dev.morzer.<installation>.<service>.plist`,
or, for one the boot job starts, the same file name under `VarDir/launchd/`,
which launchd does not load at boot (decision 28). Each is
root-owned and written atomically, with `ProgramArguments`, `UserName`,
`GroupName`, `EnvironmentVariables`, `WorkingDirectory`, `KeepAlive` and
stdout and stderr in `VarDir/logs/<label>.log`, beside the supervisor's job
logs and rotated by newsyslog as they are (RFC 0055 decision 30), rather than
the `/var/log/<product>/` #529 sketched. `RunAtLoad` is set as decision 20
says. The separator after the installation is a dot,
which an installation's name cannot hold
([`paths.go:21`](../internal/domain/paths.go)). So no service label equals
another installation's label, which a dash would not ensure: an installation
named `foo-backup` already has the label of `foo`'s backup job
(`launchd.go:137-143`).

| Port method | launchd |
| --- | --- |
| `Name` | `launchd` |
| `Validate` | the shared plan's checks, then the identity: a user and a group that each exist or can be created (decision 19) |
| `Pull` | the shared layer (§5.3) |
| `Up` | the plan (§5.4): write changed plists, `bootstrap system` new ones, `bootout` and `bootstrap` changed ones, leave the rest; wait for health in order; remove undeclared ones. A label the operator disabled stays as they left it (decision 27) |
| `Down` | `bootout` in reverse order and remove the plists. Payloads follow §5.3's rule. Created identities go at `installation remove` |
| `Stop` / `Start` | as decision 20: `disable` then `bootout` / `enable` then `bootstrap` from the plist on disk, without re-rendering |
| `Restart` | `launchctl kickstart -k system/<label>` |
| `RunOneShot` | the program once, as the service's user and group, waited on |
| `Status` | `launchctl print system/<label>`: state, pid and last exit status. A plist that is not loaded reads as stopped, and no plist means no service, so a stopped service is never mistaken for an absent one |
| `Logs` | the log files, each line framed with the service's name where the port puts a container. A request for instants is refused in v1 (decision 24) |
| `Stats` | the pid's memory and CPU from `ps`, or a refusal with a reason (decision 8) |
| `Exec`, `ExecInteractive` | `domain.ErrUnsupported`: there is no container to enter |

- **Crashes.** `KeepAlive` is `{SuccessfulExit: false}` for `on-failure`
  and true for `always`, each with a `ThrottleInterval`, so launchd restarts
  a crashed service with no morzer process involved. Each service's
  `KeepAlive` is its own, so a service that should stay up while a sibling
  fails does: a kill switch when the proxy exits, a watchdog, a log shipper.
- **An explicit stop stays stopped.** `bootout` takes the job out of
  launchd, so `KeepAlive` cannot restart it. But launchd loads every plist in
  `/Library/LaunchDaemons` at boot, whatever morzer's stop record says (RFC
  0040 decision 2). So `Stop` also runs `launchctl disable`, which persists
  across a reboot, and `Start` runs `enable` (decision 20).
- **Boot.** `RunDir` is cleared at boot (RFC 0055 §13, S5), and the secrets
  with it, until the boot job's `apply --startup` renders them again. A
  service that reads no rendered secret, declares no `depends_on` and is not
  a `oneshot` task has `RunAtLoad`, so a kill switch is up from launchd's
  own load. A one-shot task never does, since `Up` never starts one (§5.2). The boot job's
  `Up` starts the rest in dependency order once it has rendered, since
  launchd orders nothing at load and a dependant started there would not wait
  for what it depends on (decision 20). `KeepAlive` would start the rest at
  load whatever `RunAtLoad` says, so their plists stay out of
  `/Library/LaunchDaemons` until that `Up` loads them (decision 28).
- **Identities** (decision 19). A service may name a group, and a user, that
  does not exist yet. The adapter creates it with `dscl`, as an underscore
  name with a free id below 500, hidden, with no login shell and no home, and
  marks it as morzer's in its own directory record, so the mark outlives the
  installation that made it. A missing name without the underscore is
  refused, not created. `installation remove` deletes an identity carrying
  the mark once no installation on the host names it, whichever one created
  it; one without the mark existed before and is never changed. A release uses its own group to scope file access
  or firewall rules to its own processes: pf matches a socket's group, which
  is how a kill switch tells the proxy's traffic apart.
- **Secrets and hooks on a Mac follow the runtime, not the platform**
  (decision 15). Under launchd there is no engine, so:
  - no docker CLI is settled, and hooks do not wait for one;
  - rendered secrets go to the owner RFC 0032 declares, or stay root's. They
    do not go to Docker Desktop's user, so a Mac with no Docker renders
    them;
  - the FileVault gate and the `PATH` rules stay (RFC 0055 decisions 5 and
    25);
  - a plist is readable by every local user (`launchd.go:453`), so it holds
    no secret value, and an `env` secret is refused under launchd in v1.
- **doctor** reports each service's state and last exit. It fails when a
  declared identity is missing or a payload directory is absent or
  replaceable. A plist that differs from what the applied release renders is
  reported by the definition-drift check, which warns, as it does for every
  runtime (RFC 0044; decision 26). So does a label the operator disabled
  (decision 27).

### 5.6 Configuration and templates

`configuration[]` renders as today. With RFC 0080 (#528), one template serves
both runtimes through `.Installation.Runtime` and `.Host.Platform`. For
example, the client's `config.json.tmpl` writes a Linux TUN inbound for
Compose and a utun inbound for launchd. P2 waits for RFC 0080's P1, the
values, since `release verify` renders each template once per platform.
RFC 0080's P2, files per platform, is independent of this RFC.

### 5.7 Hooks, health and boot steps

- **On macOS, hooks run as they do today,** under the hook ABI and a BSD
  userland, and the release owns their portability (RFC 0055 §5.9).
- **On Windows the ABI does not hold** (§3). In v1 a release's hooks are
  refused there at validation, and a hook entry may name its `platforms` so a
  release for several platforms narrows them off Windows (decision 12). RFC
  0079 (#534) builds it with the rest of the host, and designs a Windows hook
  form when a release needs one.
- **`health.checks` run unchanged.** A service's own `health` checks (§5.2)
  are what the plan waits on, and the release-wide checks still run after the
  start.
- **Boot steps are not mapped** (decision 18). RFC 0075 leaves it to this RFC
  whether launchd and SCM map its stages (0075 §8). They do not, in v1.
  launchd orders nothing against the network, so `before-network` has nothing
  to map onto, and `before-services` is what a native runtime's own services
  already give: one that reads no rendered secret and depends on nothing
  starts at the service manager's load, before the boot job on launchd and in
  no stated order against it on SCM (decision 29), and the rest
  start from the boot job's `Up` in dependency order (decision 20). RFC 0075
  already keeps every step's platforms to `linux` (its §5.1), so nothing new
  is refused here.

### 5.8 Windows: the host (P4) and the SCM adapter (P5)

- **P4, Windows as a host, is RFC 0079** (#534; decision 2), as RFC 0055 was
  for macOS. It is larger than the adapter:
  - windows/amd64 builds (arm64 later), an installer run from an elevated
    PowerShell, and `self-update`;
  - a layout under ProgramData, behind a host path abstraction;
  - locks, a process's start time and atomic replace (`internal/infra/lock`,
    `internal/infra/atomicfs`), and file ACLs in place of POSIX modes and
    owners, with RFC 0032's `owner` not enforced (decision 30);
  - sops and age on Windows, and rendered secrets on disk under BitLocker,
    readable by the service's SID, SYSTEM and Administrators (decision 11),
    with `doctor` failing without BitLocker as it fails on a Mac without
    FileVault;
  - hooks, since the ABI is POSIX (decision 12);
  - Task Scheduler for the supervisor's schedules, with elevation checked
    before anything changes;
  - a `windows` value in `KnownPlatforms`, whose comment says Windows has
    none "until a design gives it one" (`manifest.go:866`);
  - no containers, and so only `scm`.
- **P5, the SCM adapter** (#535), has the same method table as launchd's.
  - A program that does not speak the service protocol is started by a
    service runner (decision 10). The runner starts it without a shell,
    holds its process tree in a Job Object, and captures its output,
    bounded. On a stop or at shutdown it gives the program its grace period,
    then terminates it. It reports states and checkpoints to SCM, and tells a
    requested stop from a crash, so recovery actions answer crashes only. It
    delivers `env` secrets from their rendered files (decision 22).
  - Services are registered through `svc/mgr`, created, updated and deleted
    idempotently, named `Morzer.<installation>.<service>`, with quoted
    executable paths and no secret on a command line or in the registry. The
    start type follows decision 20, and a stop sets it so that a reboot does
    not undo it. Recovery actions come from the restart policy. SCM's own
    service dependencies are not set, since SCM would then stop a guarded
    service to replace its guard (decision 21); order is the plan's.
  - Identities are decision 11: a virtual service account per service, and
    LocalSystem only where a service declares it.

### 5.9 What the release owns

The runtime owns starting, stopping, ordering, supervising and waiting for
health. Everything about the network is the release's: routes for IPv4 and
IPv6, DNS capture and leak prevention, the tunnel endpoint's bypass, LAN
exceptions, the kill switch's rules and their cleanup. The runtime has no
firewall vocabulary, and a release that needs fail-closed behaviour builds
it from services: a kill switch that is its own service, with its own
`KeepAlive` and an unchanged definition. Restart-only-changed keeps it up
across an update and its undoing.

The reference case, dotdash's client (dotdash#456 for macOS, #457 for
Windows):

| | macOS | Windows |
| --- | --- | --- |
| Xray | the xray image's darwin payload (platform-images#219) | a windows/amd64 payload (platform-images#223), with Wintun |
| Tunnel | utun, routed by `autoSystemRoutingTable` with the whole IPv4 space as one prefix, since the `/1` pair breaks every connection Xray makes (platform-images#219) | Wintun |
| Kill switch | a pf anchor, from a release script, as its own service | WFP filters, held by its own service |
| DNS | `XRAY_TUN_SYSTEM_DNS=1`, plus a pf `route-to` of port 53 | adapter DNS on Wintun, plus WFP |
| Supervision | launchd | SCM |

The release, not the runtime, states each of these separately: an explicit
disconnect (`morzer stop` opens the machine on purpose), a crash, an update, a
rollback, a reboot and `remove`. Neither platform's fail-closed behaviour is
claimed until a real host has shown it (§6).

### 5.10 Alternatives considered

- **Two adapters with no shared layer,** or a plan per adapter (#533). A
  smaller first step, but verification, extraction, the store, validation
  and update semantics would be written twice and could drift apart. It
  loses to decision 1, which gets the sharing without waiting on Windows.
- **Leaving fail-closed updates to the product** (#533). Every product would
  need lifecycle hooks of its own for the same rule. Restart-only-changed is
  generic, and keeps the network the release's (decision 4, §5.9).
- **One public `native` runtime.** It hides which service manager runs the
  services, but a release's files differ per manager anyway (identities,
  hooks), and `init --runtime` already chooses by name. It loses to decision
  6.
- **Docker Desktop, OrbStack, Apple's `container`, WSL2.** Each runs a VM, so
  a TUN routes the VM (RFC 0055 §5.7).
- **Binaries inside the release bundle.** This duplicates what `images`
  already pins, and loses the per-platform index (#532).
- **Exporting the manifest with buildx** (`--output type=local`). It works in
  CI (platform-images#219), but the runtime would then depend on the engine
  it exists to avoid.
- **A hand-written LaunchDaemon or service.** It proves the case, but it has
  no digest pinning, no rollback, no rendered secrets and no fleet facts, and
  every Mac is updated by hand.
- **A platform-specific GUI app** (#529). morzer does not manage it, and each
  product would need its own.
- **`runtimes.<runtime>.services` in the manifest.** It reads well, but it is
  a key named per runtime, which 0023 decision 10 removed for a reason that
  still holds.
- **WinSW or NSSM for SCM.** One more binary to ship and pin; decision 10
  has P5's spike compare it with a runner of morzer's own.
- **SCM's own service dependencies** (#535). SCM would start dependencies
  at boot in order, but it refuses to stop a service whose dependants are
  running, so replacing a kill switch would mean stopping the proxy it
  guards. It loses to decision 4's restart that does not cascade
  (decision 21).
- **Boot steps on launchd or SCM** (RFC 0075). launchd has no stage before
  the network to map, and a native runtime's services already run before
  the boot job (decision 18).

## 6. Tests

- **Shared layer, unit:**
  - selection: a marked manifest is chosen, an attestation manifest is
    skipped, an unmarked `windows/amd64` manifest is refused, and so are an
    index with two marked manifests and a marker on the descriptor alone;
  - verification: a blob with a wrong digest is refused before anything is
    written;
  - extraction, against crafted layers: links (one whose target stays inside
    the payload among them), device nodes, `..`, absolute paths, whiteouts, a
    file two layers write, a zstd layer, a decompression bomb. Each is
    refused, and nothing appears under the digest's name;
  - `release verify`: a registry index with no marked manifest for a
    platform the runtime runs on is refused, naming the image, and a release
    with no native runtime makes no request (decision 23);
  - the store: an interrupted unpack leaves no final directory, a second
    `Pull` writes nothing, and the collection keeps every payload a kept
    release names;
  - the plan: cycles, unsafe paths, a platform with no program, an `env`
    secret under launchd, and a release that keeps data are each refused
    before a host call; start order and reverse stop order.
- **Restart only what changed,** with a fake service manager recording
  calls:
  - an update that changes Xray's payload restarts Xray alone, and the
    kill switch sees no call;
  - a failed update's undo does the same;
  - a changed kill switch does not restart Xray;
  - `--force-recreate` and a parameter naming a service restart what they
    name.
- **The real xray index as a fixture:** P1 pulls platform-images#219's
  darwin manifest, unpacks its four files, and checks that both binaries are
  Mach-O arm64.
- **launchd, on the hosted macOS runner, with sudo:**
  - the runtime contract batteries
    ([`test/contract/runtime.go`](../test/contract/runtime.go)) against real
    LaunchDaemons, under isolated installation names, cleaned up;
  - a `kill -9` is restarted by launchd, and the other service keeps its pid;
  - after `Stop`, a `bootstrap` of the plist, as at boot, does not start
    the service, and `Start` does;
  - an update that changes one service leaves the other running, on the same
    pid (#529);
  - `Status` tells a stopped service from an absent one;
  - a payload directory another user can write is refused before a plist is
    written;
  - a missing group and user are created, and `installation remove` leaves no
    plist, created identity or log behind, and never removes an identity that
    existed before (#529, decision 19);
  - `Logs` with `Timestamps` is refused with a reason, and without it
    answers (decision 24).
- **Acceptance on a Mac**, after P3: dotdash#456's profile installs, updates
  and rolls back, with routing and DNS through the utun, fail-closed after a
  `kill -9` of Xray, a reboot, and `remove` leaving no rule, group or plist. A
  probe with the tunnel down checks direct egress is blocked. An
  Apple-silicon Mac does this run by hand, as RFC 0055 decision 9's run is
  done.
- **SCM** gets the same contract batteries on a Windows runner in P5, plus
  the runner's stop, shutdown, crash and Job Object cases, and replacing a
  dependency while its dependant keeps running (decision 21). GitHub's
  Windows runners run as an administrator.
- **Sabotage:** drop the marker check, follow a link in a layer, restart
  every service on `Up`, skip `disable` in `Stop`, put an `env` secret into a
  plist, and set `RunAtLoad` on a service with a dependency. Each must turn a
  test red.
- **Compose and Quadlet suites** pass unchanged.

## 7. Docs

- **`pages/docs/operating/`:** a page on running natively on a Mac, beside
  `running-on-podman.md`. It covers `init --runtime launchd`, what runs as
  root, where payloads and logs are, stop and reboot, and what `doctor`
  checks.
- **`pages/docs/authoring/`:** service files, programs from images and from
  the release, the payload contract, identities, ordering, and
  restart-only-changed with the kill-switch case worked through. It says
  plainly that v1 takes only releases that keep no data. `running-on-a-mac.md`
  links to it.
- **`pages/docs/explanation/platforms.md`:** a native service has no
  container isolation, and the network is the release's.
- **Reference:** `manifest.md` for `runtimes.launchd` and the floor,
  `commands.md` for `init --runtime launchd`, and the `doctor` checks.
- **For image publishers:** the marker and the payload contract, worded as
  something a vendor puts on an index, with platform-images as the example.
- **`CHANGELOG.md`:** `### Added`, per phase.
- **Wording that must hold:** "verified on Apple silicon", never "works on
  macOS" alone, and no claim of fail-closed behaviour on any platform without
  the acceptance record.

## 8. Out of scope

- **Windows as a host.** It is RFC 0079 (#534; decision 2), and this RFC's
  P4. P5 depends on it.
- **The platform and runtime values templates, Compose files and hooks
  read, and base files per platform.** They are RFC 0080 (#528). P2 waits
  for its P1, the values.
- **Boot steps under launchd or SCM** (decision 18).
- **Backup and restore of native data.** Deferred by decision 5. Decision 14
  sketches what reopens it.
- **Network policy, including a kill switch morzer owns.** It is the
  release's (§5.9). A generic firewall API would be a product of its own.
- **Network Extensions.** They need a signed app and Apple entitlements, which
  a bundle is not.
- **Rootless and per-user installations.** The manager runs as root on a Mac
  (RFC 0055 decision 13).
- **A native runtime on Linux.** Compose and Quadlet cover it, and systemd
  units for a vendor's binary are what Quadlet already renders.
- **Moving an installation between runtimes** (decision 13).
- **The bundles' own changes:** service files, the pf script, the darwin
  template branch, and the payload marker. They belong to dotdash and
  platform-images.

## 9. Risks

- **A native service is not a container.** It runs on the host, as root for
  the utun, and a payload bug is a host bug. The docs say so, and only
  verified payloads and release files ever run.
- **The marker does not stop a Windows container host.** A Windows engine
  pulling the index by platform may take the native `windows/amd64` manifest
  for a container image, and fail to start it, since it has no Windows base
  layers. The publisher's docs say such an index is not a Windows container
  image.
- **launchd behaviour this rests on is partly measured.** `disable` surviving
  a reboot, and a boot-time `RunAtLoad` racing the boot job's render, are
  documented but not measured here. P3 measures both on a Mac before decision
  20 is built, and that a plist bootstrapped from `VarDir/launchd/` is not
  loaded at the next boot (decision 28).
- **An operator's own `launchctl disable`** on a service label looks like a
  stop. `Up` respects it, as the supervisor respects a disabled job
  (`launchd.go:513-521`), and `doctor` warns (decision 27). An operator who
  forgets it has a service that stays down, which `doctor` names.
- **Restart-only-changed misses a file the definition does not name.** A
  config change with an unchanged definition does not restart the service,
  as on Compose. The authoring page says so, and names the parameter's
  `services` and `--force-recreate` as the levers.
- **A runtime named `launchd` beside a supervisor named `launchd`.** Readers
  may confuse them. 0023 decision 6 keeps them apart by whose units they own,
  and the docs say which is which.
- **The shared layer may fit SCM badly.** That is decision 1's intent, not a
  failure: P5 corrects it, and the corrections are logged.

## 10. Unresolved questions

- ~~**Timestamps in `Logs`.** launchd writes a service's output to a file
  with no times, and the port promises an instant on each line when asked
  (`LogOptions.Timestamps`). A launcher on macOS, the same kind SCM needs,
  would give both. So would answering without times and saying so. P3
  settles it, and decision 10 says whether macOS gets a runner.~~ Decision
  24 on 2026-12-05: answering without times would break the port's framing
  (§3), so a request for instants is refused in v1.
- **What `launchctl print` reports for a disabled, unloaded job,** which
  `Status` reads to tell stopped from absent. A spike on a Mac in P3.
- ~~**Whether `release verify` may reach a registry** to check an image's
  marked manifests, or checks only a bundled layout and leaves the registry
  to `preflight`. P1 settles it.~~ Decision 23 on 2026-12-05: it reads a
  registry image's pinned index, and only for a release with a native
  runtime. Preflight's one image check, `images.bundled`, asks the engine's
  local store and no registry
  ([`preflight.go:723-744`](../internal/lifecycle/preflight/preflight.go)).

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `ASSUMED` | **launchd first, then SCM.** The shared layer is built with the launchd adapter (P1–P3). Its interfaces are reviewed against SCM on paper in P2's review, and SCM, the second adapter (P5), corrects them, each correction logged. This is RFC 0023's own lesson: a port with one implementation is a guess, and Quadlet is what graded `ports.Runtime` (0023 §1, §15). macOS never waits on Windows. Agreed by the author 2026-12-04, in the discussion on #529. |
| 2 | `ASSUMED` | **Windows as a host is its own RFC** (#534), as RFC 0055 was for macOS. The host part is larger than the adapter: builds and an installer; locks, atomic replace and ACLs in place of POSIX; secrets on disk under BitLocker; hooks, since the hook ABI is POSIX (§3); Task Scheduler for the schedules. It is this RFC's P4, and P5 waits on it. Agreed by the author 2026-12-04, in the discussion on #529. |
| 3 | `ASSUMED` | **Native payloads carry an explicit marker**, because `windows/amd64` in an index normally means a Windows container image. A manifest without it is never a payload, attestation manifests (`unknown/unknown`) are skipped, and an index with no marked manifest for the host is refused (§5.3). The form is decision 9. Agreed by the author 2026-12-04, in the discussion on #529. *(Refined by decision 37.)* |
| 4 | `ASSUMED` | **Restart only what changed.** On `apply`, `update` and `rollback`, a service whose rendered definition and program digest are unchanged keeps running. Dependency order applies, and dependants wait for health. This generic rule is what lets a kill switch stay up while the proxy beside it is replaced (§5.4). The rest of a fail-closed lifecycle stays the product's (§5.9). Agreed by the author 2026-12-04, in the discussion on #529. *(Refined by decisions 54, 55 and 56.)* |
| 5 | `ASSUMED` | **v1 accepts only releases that keep no data** (RFC 0063, `backup.data: none`). `Validate` refuses any other release under a native runtime. Backup and restore of native state is deferred (decision 14). Agreed by the author 2026-12-04, in the discussion on #529. *(Refined by decision 53.)* |
| 6 | `ASSUMED` | **The runtime names are `launchd` and `scm`**, chosen at `init` as `compose` and `quadlet` are: fixed for the installation's life (0023 decision 3), named with `init --runtime` when a release declares several (0023 row 50), and refused rather than replaced when absent (0023 decision 5). There is no single public `native` runtime: the shared layer is internal. Agreed by the author 2026-12-04, in the discussion on #529. |
| 7 | `ASSUMED` | **The manifest syntax for services and overlays.** **Lean:** `files` and `profiles` under `runtimes.launchd` and `runtimes.scm` name service files that only the adapter reads, as 0023 decision 10 requires. Each file is a `services:` map (§5.2), profiles overlay by service name, and values are interpolated with the variables Compose files get. There is no runtime-named key and no runtime-wide `platforms` list, whose name is taken by a profile map (`manifest.go:469`). A `min_manager_version` floor, the next minor. Settled before P2 starts. Was `OPEN`; ruled by the author 2026-12-05: as leaned. #533 sketches `runtimes.<launchd\|scm>.services`, the key named per runtime that 0023 decision 10, `LOCKED`, removed; this row keeps service files under `files`, and services take a list of `health` checks (§5.2). *(Refined by decisions 43 and 49.)* |
| 8 | `ASSUMED` | **Additions to `ports.Runtime`, if any.** **Lean:** no new method. Payloads come through `Pull`, restart-only-changed through `DefinitionDrifter`, and file reading through `BundleReader`, all of which exist. One optional capability names the platforms an adapter runs on, for `release verify` (0023 decision 14's pattern). `Stats`' comment, which says every runtime is a container runtime (`runtime.go:128-138`), is restated, and launchd answers it from the pid. `Exec` and `ExecInteractive` return `domain.ErrUnsupported`. 0023 §6's count is applied to what the second adapter, SCM, forces. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 9 | `LOCKED` | **The marker's form.** **Lean:** an annotation, `dev.morzer.payload: native`, on the manifest and on its descriptor in the index (platform-images#222), both required and agreeing. buildx sets the first at build and `imagetools create --annotation` the second, and Docker ignores both. The alternatives: a config or artifact media type of morzer's, more explicit, which a buildx bake cannot produce as simply; and an `os.features` value, which Windows engines read for other purposes. Ruled before P1 starts. Was `OPEN`; ruled by the author 2026-12-05: as leaned. `LOCKED`, because platform-images#222 marks published payloads in this form: reversing it would re-mark every one of them. |
| 10 | `ASSUMED` | **The runner versus WinSW.** **Lean:** a runner of morzer's own, on `golang.org/x/sys/windows/svc`, which is in a module already required (`go.mod:30`), installed where only administrators can write and loading a verified definition per installation. P5's spike compares WinSW. Whether macOS gets the same runner, for log timestamps (§10) or `env` secrets (decision 15): not in v1. Was `OPEN`; ruled by the author 2026-12-05: as leaned. With no runner on macOS in v1, an `env` secret stays refused under launchd (decision 15), and so does a request for log instants (decision 24). |
| 11 | `ASSUMED` | **Windows identities and secret ACLs.** **Lean:** a virtual service account (`NT SERVICE\<name>`) per service, LocalSystem only where a service declares it, and rendered secrets readable by the service's SID, SYSTEM and Administrators alone. RFC 0032's `owner` becomes a SID. Settled with #534. Was `OPEN`; ruled by the author 2026-12-05: as leaned. #534 and #535 both state it. RFC 0079 builds the ACLs and the SID `owner` on the host. *(Its SID `owner` is superseded by decision 30.)* |
| 12 | `ASSUMED` | **Hook portability.** **Lean:** on macOS hooks run as today (RFC 0055 §5.9). On Windows, where the ABI's executable bit, fd 3 and process group do not exist (§3), a release's hooks are refused at validation in v1, and a Windows hook form is designed when a release needs one, under #534. dotdash's `gateway` and `healthy` hooks are the first candidates. Was `OPEN`; ruled by the author 2026-12-05: as leaned. RFC 0079 decision 6 builds it with the host, adding `platforms` to hook entries so a release for several platforms narrows its hooks off Windows. Until a Windows hook form exists, dotdash#457 ships on Windows without its `gateway` and `healthy` hooks. |
| 13 | `ASSUMED` | **Runtime switching or migration.** **Lean:** none. The runtime is fixed at `init` (0023 decision 3), and `installation import` carries the runtime it was exported with, refusing one this manager cannot drive (0023 row 13). An operator moving a Mac from Compose to launchd removes the installation and creates a new one, which v1 makes cheap, since the release keeps no data. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 14 | `ASSUMED` | **The native-data backup that follows v1.** **Lean:** an RFC of its own when a release needs one. A native service declares its data directories under `DataDir`, and they are captured cold (`Stop`, copy, `Start`), as Compose's cold volumes are, through `VolumeInspector` and `VolumeCapturer` answered by the native adapters. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 15 | `ASSUMED` | **Secrets and hooks under launchd on a Mac.** Found in the code: the darwin wiring gives every rendered secret to Docker Desktop's user and refuses without its socket, and holds hooks until a docker CLI is settled (§3). **Lean:** both follow the runtime. Under launchd, no docker CLI is settled and hooks do not wait for one. Secrets go to RFC 0032's `owner`, or stay root's. The FileVault gate and the `PATH` rules stay (RFC 0055 decisions 5 and 25). A plist is readable by every local user (`launchd.go:453`), so it holds no secret value, and an `env` secret (RFC 0064) is refused under launchd until a launcher reads it from its protected file. Was `OPEN`; ruled by the author 2026-12-05: as leaned. #529 and #533 put `env` secrets in the service's environment; under launchd this row keeps them out, since the plist is readable by every local user. On SCM the runner delivers them (decision 22). *(Refined by decisions 53, 61 and 62.)* |
| 16 | `OPEN` | **An explicit stop, and boot.** Found in the code: launchd loads every plist in `/Library/LaunchDaemons` at boot, whatever morzer's stop record says (RFC 0040 decision 2), and `RunDir`'s secrets are gone at boot until the boot job renders them (RFC 0055 §13, S5). **Lean:** `Stop` runs `launchctl disable`, then `bootout`, and `Start` runs `enable`, then `bootstrap`, so neither `KeepAlive` nor a reboot undoes `morzer stop`. A service that reads no rendered secret has `RunAtLoad`, so a kill switch is up from launchd's own load. The boot job's `Up` starts the rest after it renders. On SCM, a stop also sets the start type, and the runner tells a requested stop from a crash. P3 measures both on a Mac first (§9). *(Superseded by decision 20.)* |
| 17 | `ASSUMED` | **Service labels.** **Lean:** `dev.morzer.<installation>.<service>` and `Morzer.<installation>.<service>`. A dot cannot occur in an installation's name (`paths.go:21`), so no service label is another installation's job label. A dash would not ensure this: an installation named `foo-backup` already has the label of `foo`'s backup job (`launchd.go:137-143`), as it has the systemd unit name. That existing collision is outside this RFC. Was `OPEN`; ruled by the author 2026-12-05: as leaned. #529 and #535 both use these names. |
| 18 | `ASSUMED` | **Boot steps under a native runtime** (RFC 0075). launchd and SCM map no boot step in v1. What a release needs at boot under a native runtime is a service: one that reads no rendered secret, depends on nothing and is not a one-shot task starts at the service manager's own load, before the boot job, and the rest start from the boot job's `Up` in dependency order (decision 20), which is what `before-services` gives on Linux. launchd orders nothing against the network, so `before-network` has nothing to map onto, and on Windows what must hold before the network is the release's own (§5.9). RFC 0075 already keeps every step's platforms to `linux` (its §5.1 and decision 27), and its launchd supervisor refuses a step that reaches it anyway (its decision 31), so nothing new is refused here. Reopened, as a new value of RFC 0075's vocabulary, when a release needs a step on a native runtime. Added 2026-12-05 for the question #545 left to this RFC (RFC 0075 §8). *(On SCM, decision 29 narrows "before the boot job".)* |
| 19 | `ASSUMED` | **Identities the launchd adapter creates** (#529). A service names a `group`, and may name a `user`, that need not exist. The adapter creates a missing one with `dscl`: an underscore name, a free id below 500, hidden, with no login shell and no home. A missing name without the underscore is refused, never created. Each one created is marked as morzer's in its own directory record, not only in one installation's state: if installation A creates it and B names it too, removing A keeps it, and removing B then deletes it. `installation remove` deletes an identity carrying the mark once no installation on the host names it; one without the mark existed before and is never changed. P3 settles which attribute carries the mark. `Validate` refuses an identity the adapter can neither find nor create. Added 2026-12-05 from #529, which widens §5.5's first draft, where only a group could be created. *(Refined by decisions 63 and 64.)* |
| 20 | `ASSUMED` | **An explicit stop, and boot.** `Stop` runs `launchctl disable`, then `bootout`, and `Start` runs `enable`, then `bootstrap`, so neither `KeepAlive` nor a reboot undoes `morzer stop`. A service that reads no rendered secret **and declares no `depends_on`**, and is not a `oneshot` task, has `RunAtLoad`, so a kill switch is up from launchd's own load. A one-shot task has neither `RunAtLoad` nor an automatic start, since `Up` never starts one (§5.2), and `RunOneShot` runs it. Every other service is started by the boot job's `Up`, in dependency order, once it has rendered: launchd orders nothing at load, so a dependant started there would not wait for what it depends on (§5.4). On SCM the same split is the start type: automatic for the first kind, demand for the rest, and disabled while stopped. The runner tells a requested stop from a crash. P3 measures `disable` across a reboot, and a `RunAtLoad` start before the boot job, on a Mac first (§9). Ruled 2026-12-05 from decision 16's lean, narrowed to services with no dependency: as leaned, a secret-free dependant would race its dependency at every boot. *(Decision 28 keeps the rest out of launchd's load; on SCM, decision 29 narrows the order.)* *(Refined by decision 66.)* |
| 21 | `ASSUMED` | **SCM registration** (#535). Services are created, updated and deleted through `svc/mgr` idempotently, with the start type of decision 20 and recovery actions from the restart policy. **SCM's own service dependencies are not set.** SCM refuses to stop a service whose dependants are running, so replacing a kill switch would mean stopping the proxy it guards, against decision 4's restart that does not cascade (§5.4). The plan orders starts, as on launchd, and decision 20 orders boot. Added 2026-12-05 from #535, which lists dependencies among what registration sets; this row departs from it there. |
| 22 | `ASSUMED` | **`env` secrets under SCM** (#533, #535). The runner reads each `env` secret (RFC 0064) from its rendered file, which only the service's SID, SYSTEM and Administrators can read (decision 11), and puts it in the program's environment. No secret goes on a command line or into the service's registry key, which local users can read. Under launchd an `env` secret stays refused in v1 (decision 15). Added 2026-12-05 from #533, which delivers `env` secrets on every native runtime. |
| 23 | `ASSUMED` | **`release verify` and registry images** (§10, #532). `release verify` checks that each image a native service names has a marked manifest for every platform its runtime runs on. A bundled image is read from the bundle's layout, offline as today. A registry image's pinned index is fetched alone, and its descriptors read, with the ambient credentials `release push --tag-images` already uses (`push.go:229-245`). The manifest's own marker is checked at `Pull`. Only a release declaring a native runtime reaches a registry, so every other release verifies offline exactly as before. A registry it cannot reach fails the check, naming the image, since a check that cannot run has not passed. Added 2026-12-05, settling §10's question as #532 asks. *(Refined by decisions 47 and 71.)* |
| 24 | `ASSUMED` | **Log instants under launchd** (§10). launchd writes a service's output with no times, and the port's framing carries an instant exactly when `LogOptions.Timestamps` is set, while the moment the manager reads a line is "a different fact wearing the same name" (`runtime.go:105-118`, `:316-324`). So in v1 launchd's `Logs` answers without instants, and refuses a request with `Timestamps` with `domain.ErrUnsupported` and a reason, which the structured form of `morzer logs` reports (`inspect.go:168`). P3 has the contract suite accept that refusal as an answer. A launcher on macOS would give both, and is not in v1 (decision 10). Added 2026-12-05, settling §10's question. *(Refined by decision 78.)* |
| 25 | `ASSUMED` | **Links in a payload** (#532). Every link is refused in v1, symbolic or hard, whether its target stays inside the payload or not, as the release extractor refuses them (`archive.go:377-389`). #532 refuses only links that escape the root. platform-images#219's payload has none, and an extractor that writes no link needs no proof that a link's target stays inside. A link inside the payload is admitted when a payload needs one, a macOS framework's versioned layout being the likely first, with its target resolved within the payload at extraction. Added 2026-12-05 from #532. |
| 26 | `ASSUMED` | **`doctor` and a plist that differs from the plan** (#529). A service definition that differs from what the applied release renders is reported by `doctor`'s definition-drift check, which warns for every runtime (RFC 0044 §5.4; `config_diff.go:244-249`): the next `Up` rewrites it, and an operator's change can be what they meant. `doctor` fails for a declared identity that is missing, and for a payload directory that is absent or replaceable by another user. Added 2026-12-05 from #529, which has `doctor` fail on drift too; this row keeps RFC 0044's grading. *(Refined by decision 69.)* |
| 27 | `ASSUMED` | **A label the operator disabled.** `Up` leaves a service whose label an operator disabled as they left it, as the supervisor leaves a disabled job (`launchd.go:513-521`), and `doctor` warns, naming `launchctl enable`. A label morzer disabled is told apart by the installation's stop record (RFC 0040): while it says stopped, the label is morzer's, and `Start` enables it; otherwise a disabled label is the operator's. Added 2026-12-05, settling §9's risk. *(Refined by decision 70.)* |
| 28 | `ASSUMED` | **What launchd loads at boot.** `KeepAlive` starts a job when launchd loads it, whatever `RunAtLoad` says: `true` keeps it running from the load, and `SuccessfulExit` implies `RunAtLoad` (launchd.plist(5)). launchd loads every plist in `/Library/LaunchDaemons` at boot, so under decision 20 a service with a restart policy that reads a rendered secret or declares `depends_on` would start there, before the boot job renders its secrets or starts its dependency, and `Up` leaves a running service alone (§5.4). **Lean:** only a service of decision 20's first kind has its plist in `/Library/LaunchDaemons`. Every other service's plist is written, root-owned, under `VarDir/launchd/`, which launchd does not read at boot, and the boot job's `Up` loads it from there with `launchctl bootstrap system <path>`, in dependency order, once it has rendered. Its `KeepAlive` is unchanged, so launchd restarts it after a crash once it is loaded. A service that moves between the two kinds in an update has its plist moved by that `Up`. P3 measures that such a plist is bootstrapped into the system domain and is not loaded at the next boot (§9). Proposed by review 2026-12-05, see #552; ruled by the author the same day: as leaned. *(Refined by decision 67.)* |
| 29 | `ASSUMED` | **What orders a service SCM starts at boot.** Rows 18 and 20 say a service of decision 20's first kind starts at the service manager's load, before the boot job. On SCM nothing establishes "before": the boot job is a Task Scheduler boot-trigger task (RFC 0079, #534), Windows orders neither an automatic service's start nor that task against the other, and decision 21 sets no SCM dependency that could. **Lean:** on SCM the first kind starts with SCM's automatic starts, in no stated order against the boot job. What holds is the plan's: the boot job's `Up` starts no dependant until each service it depends on is running, or healthy when it declares a check (§5.4), and starts one SCM has not started yet. A guard is therefore up before what it guards, whichever starts first, but not necessarily before the boot job. "Before the boot job" in rows 18 and 20 holds on launchd alone. Proposed by review 2026-12-05, see #552; ruled by the author the same day: as leaned. |
| 30 | `ASSUMED` | **RFC 0032's `owner` on Windows.** Not enforced: `doctor`'s `secrets.owner` warns, and a rendered secret's readers are narrowed by the declaration's `services` instead, as RFC 0079 decision 4 decides. Decision 11 said `owner` becomes a SID, which contradicts that; decision 11 already left the SID `owner` to RFC 0079, where the Windows host is designed, so RFC 0079's decision stands. A SID `owner` follows when a release needs a reader that is not one of its services. Partly supersedes decision 11. Proposed 2026-12-05 to match RFC 0079 decision 4 (#554); ruled by the author the same day: as leaned. |
| 31 | `ASSUMED` | *(2026-12-07, from P1's build and #572's review; see `logs/rfc-0074.md`, the first unlisted entry at 2026-12-05T18:17:00Z and the unlisted entry at 2026-12-05T20:51:37Z)* **The store records which manifest an index selects, per platform.** Beside an image's payload directories, `index-sha256-<hex>.<os>-<arch>` holds the manifest digest that index selects for that platform. `Pull` reads it first and fetches nothing when the payload directory it names is there. A record it cannot read, or whose directory is gone, is pulled again and rewritten. Collection keeps the payloads the kept releases' records name (decision 35). An os or architecture that is not lowercase letters, digits and underscores is refused, since both become part of the record's name. |
| 32 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0074.md`, the second unlisted entry at 2026-12-05T18:17:00Z and the reconcile entry at 2026-12-06T22:20:00Z)* **Every blob is checked before a layer is read as gzip or tar.** Each layer is downloaded into a staging directory under the image's directory and checked against its digest and size as it streams. The index, the manifest and the config are read into memory, at most 4 MiB each, and checked the same way before they are parsed. The config must be JSON and is otherwise ignored. The layers are unpacked only once every blob has passed. |
| 33 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0074.md`, the third unlisted entry at 2026-12-05T18:17:00Z)* **One budget bounds a payload's layers together.** The release extractor's defaults apply across every layer: 20,000 entries, 2 GiB in all and 1 GiB a file. Splitting a payload in two resets nothing. The layers' declared sizes are summed and held to the same 2 GiB before the config or any layer is fetched, and a negative size is refused. |
| 34 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0074.md`, the fourth unlisted entry at 2026-12-05T18:17:00Z)* **`Pull` trusts only an image directory nobody but the manager can replace.** It checks the image's directory, and any payload directory it finds already there, from the root down with `ReplaceableByOthers` and the manager's own uid. For root, the only manager a native runtime has, that is `ReplaceableByNonRoot`. A directory another user could replace is refused. P3 checks the program's whole path before it writes a plist. |
| 35 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0074.md`, the fifth unlisted entry at 2026-12-05T18:17:00Z, the RFC 0031 D-5 close-out at 2026-12-05T18:41:00Z and the reconcile entry at 2026-12-06T22:20:01Z)* **Collection removes what no kept release names.** `Collect` takes the manifest of every release the installation keeps. It removes each index record whose index no kept release pins for that image, each payload directory no kept record names, and every staging directory. An entry whose name has none of the store's forms is left alone; one that has a form is judged as the store's whoever wrote it, since nobody but the manager can write the image directory (decision 34). Its caller withholds it when any kept release will not load, and an image whose kept record cannot be read keeps everything (RFC 0031 decisions 3 and 5). P3's native adapter calls it once an operation has succeeded. It judges no staging directory stale, so it and every `Pull` run under the installation's lock. *(Refined by decision 73.)* |
| 36 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0074.md`, the sixth unlisted entry at 2026-12-05T18:17:00Z)* **P1's fixture re-marks the real darwin manifest until platform-images#222 marks it.** The test pins the published xray index, which marks nothing, and asserts that `Pull` refuses it through the registry. It then pulls the same config and layers from a local layout, under a manifest and an index that carry the marker, and checks the four files and that both binaries are Mach-O arm64. It runs in the docker lane, which already reaches public registries. |
| 37 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0074.md`, the seventh unlisted entry at 2026-12-05T18:17:00Z)* **A native image pins an index, and selection compares os and architecture alone.** The pin names an OCI index or a Docker manifest list, and the descriptor chosen from it names an OCI or Docker image manifest. A pin naming a single manifest is refused: no descriptor in an index carries the marker decision 9 requires there. `variant` and `os.version` are not compared, so two marked variants for one os and architecture are two payloads, and refused. |
| 38 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0074.md`, the eighth unlisted entry at 2026-12-05T18:17:00Z)* **The vocabulary check gains `launchd` and `scm` in P2,** the first phase that adds a package of the native runtime. §12 gives the check to no phase, and P1's scope does not list it. Tried in P1's build, the two words found nothing new. |
| 39 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0074.md`, the ninth unlisted entry at 2026-12-05T18:17:00Z)* **A name and a digest are checked before they become a path.** `Pull` refuses an image name the manifest's image-key rule would refuse, and a reference that pins no digest, before it builds a path from either. Collection reads only the directories whose names are image names. |
| 40 | `ASSUMED` | *(2026-12-07, from P1's build; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-05T19:02:00Z)* **A regular file and a directory at one path refuse a payload,** whichever layer comes first, since either way the tree would not be what the layers say. A directory two layers share stays allowed (§5.3). |
| 41 | `ASSUMED` | *(2026-12-08, from P2's build; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-07T22:41:00Z)* **A `release:` program runs from a copy keyed by its file digest.** Each release lives at its own versioned root, and old roots are pruned, so a service run from the release root would restart at every update, or keep a path a prune deletes. A `release:` program runs from a root-owned copy keyed by its file's digest, kept and collected as a payload is (decisions 31 and 35). The definition digest covers the declared values and the program's file digest, never the release root, and a `release:` program's default working directory is its copy's. P2 builds the digest; P3 writes the copy and collects it. *(Refined by decision 73.)* |
| 42 | `ASSUMED` | *(2026-12-08, from P2's build; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-07T22:41:30Z)* **P2 registers a launchd `Runtime` with the release commands alone.** It reads service files and names its platforms, as RFC 0023 row 54 has the release commands read files with an adapter of every runtime the build has. Every other method returns `ErrUnsupported` until P3. It is no host's runtime, so `init --runtime launchd` is still refused (RFC 0023 decision 5). |
| 43 | `ASSUMED` | *(2026-12-08, from P2's build; see `logs/rfc-0074.md`, decision 7's entry at 2026-12-07T22:42:00Z)* **Refines decision 7: the files' floor is `NativeRuntimesMinManagerVersion`.** It is 0.24.0, the Unreleased minor, corrected at release if that moves. `internal/domain` names no runtime, so the adapter reports the floor through `BundleFiles`, and the release commands refuse a release below it, naming the runtime. `min_manager_version` is the whole release's, so a release adding `runtimes.launchd` beside Compose raises the floor for its Compose operators too. |
| 44 | `ASSUMED` | *(2026-12-08, from P2's build; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-07T22:42:30Z)* **What a service file interpolates.** A service's `environment` values and `args` are interpolated as Compose interpolates a service's command: `$$`, `$VAR`, `${VAR}`, `${VAR:-d}` and `${VAR-d}`. An unset variable with no default is refused, and so is any other form. Every other field is literal and refuses a `$`. A value naming the release, its directory or its version changes at every release, and so restarts its service. |
| 45 | `ASSUMED` | *(2026-12-08, from P2's build and #638's review; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-07T22:43:00Z)* **A service file's health checks are `http` or `tcp` in v1.** A `command` check runs with the hook ABI environment, which needs the operation's id and type, and `RuntimeConfig` carries neither, so a service file refuses one. A guard whose readiness is a command counts as ready once it is running. A `tcp` check's address is `host:port` with a port, checked with no network call. A hook-ABI field on `RuntimeConfig` is P3's, if the reference case needs one. |
| 46 | `ASSUMED` | *(2026-12-08, from P2's build; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-07T22:43:30Z)* **A runtime's reader reports the images its files run as payloads.** `BundleFiles` gains them, since a native program names an `images` key directly where Compose's images reach verify as `IMAGE_` variables. Verify refuses one that `images` does not declare, and decision 23's check reads them. |
| 47 | `ASSUMED` | *(2026-12-08, from P2's build; see `logs/rfc-0074.md`, decision 23's entries at 2026-12-07T22:44:00Z and 22:44:30Z)* **Refines decision 23: where the index is checked, and for which platforms.** The check runs in `release verify` alone, after its integrity checks, so `build`, `pack`, `push` and `archive` verify offline as before. The platforms checked are the runtime's platforms that the release runs on, each with the architectures a manager is built for there that the release declares, or every one when it declares none: the pairs `--render-check` renders for that runtime. |
| 48 | `ASSUMED` | *(2026-12-08, from P2's build; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-07T22:45:00Z)* **`release verify` validates a native runtime's files merged with every profile's.** The adapter's `Validate` validates the selection deployed, at validate-runtime, before any service is touched. A defect that only one real selection has passes verify and is refused there, in P3. *(Decision 84 asks which selections verify reads.)* *(Refined by decision 87.)* |
| 49 | `ASSUMED` | *(2026-12-08, from P2's build and #638's review; see `logs/rfc-0074.md`, decision 7's entry at 2026-12-07T22:45:30Z)* **Refines decision 7: a service file is one YAML document, and a profile overlays it by field.** A second document is refused; a `---` that starts or ends the one document is accepted. A later file's `environment` merges by key and its `depends_on` is united, as Compose merges both. Any other field it sets replaces the earlier one, a later file may add a service, and validation runs after the merge. |
| 50 | `ASSUMED` | *(2026-12-08, from P2's build and #638's review; see `logs/rfc-0074.md`, the unlisted entries at 2026-12-07T22:46:00Z and 2026-12-08T05:32:39Z)* **One-shot tasks.** A `oneshot` service takes `restart: no` or none, which is `no`, and no `health` or `depends_on`. No `depends_on` may name one, since nothing would start it before its dependant. `Up` never starts one: an `Up` of the whole plan leaves it alone and does not count it as dropped, and an `Up` that names one is refused as a usage error. `RunOneShot` runs its `args`, or the caller's argv in their place when the caller gives one, as Quadlet does, leaves out the declared `environment` keys the caller's environment replaces before it interpolates, and refuses mounts. *(Refined by decisions 75 and 76.)* |
| 51 | `ASSUMED` | *(2026-12-08, from P2's build; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-07T22:46:30Z)* **A native service's name matches `^[a-z][a-z0-9-]{0,31}$`,** the manifest's rule for a runtime's name. Decision 17's labels then split at their dots, and the name is one path segment for a plist and an env file. It can be relaxed later without breaking a release. |
| 52 | `ASSUMED` | *(2026-12-08, from P2's build; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-07T22:47:00Z)* **Defaults, and `user` under launchd.** `restart` defaults to `on-failure`, since §5.2's kill switch declares none and §5.5 needs its `KeepAlive`, and to `no` for a one-shot task. A zero `stop_timeout` is the adapter's default. Under launchd `user` is required, as §4 runs a service as the user it declares; decision 19, P3's, may relax it. |
| 53 | `ASSUMED` | *(2026-12-08, from P2's build; see `logs/rfc-0074.md`, decision 5's entry at 2026-12-07T22:47:30Z and the unlisted entry at 23:04:00Z)* **Refines decisions 5 and 15: data and `env` secrets are refused by capability.** `release verify` refuses both by what the runtime answers, never by its name; its message names the runtime. A runtime that answers neither `VolumeInspector` nor `VolumeCapturer` accepts only `backup.data: none`, and one that is no `EnvFileFormatter` accepts no `env` secret. Compose and Quadlet answer all three. `backup.data` is the release's, so a release declaring a native runtime keeps no data on any runtime it declares, Compose included. *(Refined by decision 74.)* |
| 54 | `ASSUMED` | *(2026-12-08, from P2's build and #638's review; see `logs/rfc-0074.md`, decision 4's entries at 2026-12-07T22:48:00Z and 2026-12-08T05:32:36Z, and the unlisted entry at 05:32:40Z)* **Refines decision 4: start order and readiness.** `Up` starts services one at a time, in dependency order, waiting for each one's checks to pass; starts can run in parallel once start time is measured. A service that is not running is started whether or not it changed. Before a service is started or restarted, each service it depends on that this `Up` has not already waited for has its checks run, one left alone because it is unchanged and running included, and one failing stops the `Up` with the dependant untouched. A non-zero `WaitTimeout` is one deadline over every wait in the `Up`, from its start; an earlier deadline of the operation's still wins. |
| 55 | `ASSUMED` | *(2026-12-08, from P2's build and #638's review; see `logs/rfc-0074.md`, decision 4's entries at 2026-12-07T22:48:00Z, 2026-12-08T05:32:37Z and 06:47:11Z, and the unlisted entry at 05:32:38Z)* **Refines decision 4: what an `Up` removes, and when.** Only an `Up` of the whole plan with `RemoveOrphans` removes what a release no longer declares; one limited to some services removes nothing, since a replacement may lie outside the limit. Before removing anything, it runs the checks of each declared service it has not already waited for, so a replacement an earlier `Up` left running with failing checks keeps the old service in place. It removes dependants first, by the `depends_on` each recorded when it was written, which is outside the definition digest, and by name among those free to go, or on a cycle. |
| 56 | `ASSUMED` | *(2026-12-08, from #638's review; see `logs/rfc-0074.md`, decision 4's entry at 2026-12-08T06:47:10Z)* **Refines decision 4: what is written and what is loaded are reconciled apart** (§5.4). The manager reports each service's written digest and, for a running one, the digest it was started from, empty when it cannot tell. `Up` writes a service whose record differs from the plan's definition, `depends_on` included, and restarts one that runs anything but the plan's definition or that `--force-recreate` names. So a change of `depends_on` alone, or an undo after a restart that failed, rewrites the record with no restart, and a retry after a failed restart restarts the service. Where the launchd adapter reads the loaded digest from is P3's. *(Refined by decision 68.)* |
| 57 | `ASSUMED` | *(2026-12-08, from P2's build; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-07T22:48:30Z)* **The shared layer is `internal/adapters/nativeplan` and `internal/adapters/nativepayload`.** §5.1 left the name to P2. |
| 58 | `ASSUMED` | *(2026-12-08, from P2's build; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-07T22:49:00Z)* **P2 documents the service-file format and verify's checks in the reference, and the authoring page waits for P3.** §7 lists the docs without phasing them, and the kill-switch walkthrough needs files that run. |
| 59 | `ASSUMED` | *(2026-12-08, from P2's build; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-07T22:47:11Z)* **A runtime that runs on none of the release's platforms.** A release declaring `NativeRuntimesMinManagerVersion` or later is refused such a runtime, so a release declaring launchd without darwin is refused, as §5.2 asks. One declaring less has that runtime's files judged on every platform it runs on, as RFC 0080's P2 judges them, so no release published before the floor verifies differently. The rule names no runtime. |
| 60 | `ASSUMED` | *(2026-12-08, from P2's build and #638's review; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-07T22:47:41Z)* **Paths in a service file.** A `working_dir` written is an absolute, clean host path, with no `$` and no NUL; left out, it is the directory of the program's payload or copy. A program's `path` and `release` are relative, never leave their root, and hold no `\`, `:` or NUL, judged alike on every host. |
| 61 | `ASSUMED` | *(2026-12-09, from P3's plan and build and #641's review; see `logs/rfc-0074.md`, decision 15's entries at 2026-12-08T07:51:00Z and 19:19:25Z, and the unlisted entry at 07:57:51Z)* **Refines decision 15: what follows the runtime is decided by a capability.** The render owner, the hooks' wait for a docker CLI and the engine user's checks apply only where the selected runtime is a `FileSharingProber`, whose engine reads the host's files as one user. Compose alone answers it, and no runtime is named. Under launchd a hook settles no docker CLI, but it is still refused while a docker CLI on the `PATH` root was given would run a plugin that someone other than root could replace (RFC 0055 decision 24). With no docker CLI on that `PATH`, nothing can run a plugin, and nothing is checked. |
| 62 | `ASSUMED` | *(2026-12-09, from #641's review; see `logs/rfc-0074.md`, decision 15's entry at 2026-12-08T18:37:08Z)* **Refines decision 15: under launchd the secrets directory is `0711`.** A runtime whose services open their secrets on the host, each as its own user, answers `ports.HostSecretReader`. For it the directory secrets render into is `0711`, where RFC 0055 decision 16 keeps `0700`, so each service's user passes through to the one file it owns, still `0400` and its owner's, as RFC 0055's S2 measured on a Mac. Any local user can learn a secret file's size and modification time from its name, never what it holds. Every other runtime keeps `0700`. |
| 63 | `ASSUMED` | *(2026-12-09, from P3's plan and build; see `logs/rfc-0074.md`, decision 19's entries at 2026-12-08T07:51:06Z, 07:51:10Z, 10:33:01Z and 10:33:02Z)* **Refines decision 19: the mark, and how an identity is taken back.** The mark is the native attribute `dev.morzer.created`, which `dscl` keeps and reads, as M4 measured. It lists every installation that names the identity, comma-separated, and an `Up` or a task that finds an identity marked adds its own. `installation remove` reaches the runtime through `ports.HostReleaser`, in a step of its own once the services are down, so a removal that fails there is finished by running it again. It takes its installation off each mark and deletes an identity whose list is then empty, users before groups. An identity with no mark is never changed. One the adapter creates takes the highest id below 500 that no user or group holds. The services' log files are under `VarDir/logs/`, which `--purge` removes with the rest of the installation's data. |
| 64 | `ASSUMED` | *(2026-12-09, from #641's review; see `logs/rfc-0074.md`, decision 19's entries at 2026-12-08T11:30:01Z and 12:55:02Z)* **Refines decision 19: groups.** A service that names no `group` runs as its user's primary group, which is what the manifest reference says an omitted `group` means. A user the adapter creates gets a group of its own name as its primary group. An installation that names a user the adapter made claims that user's primary group too, whether or not the service names another, so removing the installation that made them cannot delete a group under a user another installation still names. |
| 65 | `ASSUMED` | *(2026-12-09, from #641's review; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-08T11:52:00Z)* **launchd reads and changes the host's identities under one host-wide lock.** Identities are the host's, not one installation's, and each installation's apply holds only its own lock, so two could take the same free id, or one's removal could rewrite a mark another is adding to. The lock is on `/Library/LaunchDaemons` itself, which every installation's boot plists share, and a lock on a directory leaves no file in it. A holder waits for it until cancelled. |
| 66 | `ASSUMED` | *(2026-12-09, from P3's plan; see `logs/rfc-0074.md`, decision 20's entry at 2026-12-08T07:51:01Z)* **Refines decision 20: which services read a rendered secret.** A service reads one when a secret's declaration names it in `services`, or names no service at all. `RuntimeConfig.SecretReaders` carries the set. A configuration file renders to the target the release declares, not under `RunDir`, and does not count. |
| 67 | `ASSUMED` | *(2026-12-09, from P3's plan and build; see `logs/rfc-0074.md`, decision 28's entries at 2026-12-08T07:51:03Z, 08:05:38Z and 08:06:11Z)* **Refines decision 28: whether a service starts at boot is the shared plan's, and a change of it restarts nothing.** The plan decides it for launchd and SCM alike, by decision 20's split, and it is not in the definition digest decision 4 compares. launchd addresses a loaded job by its label, not its plist's path, so a plist moved between `/Library/LaunchDaemons` and `VarDir/launchd/` leaves the running job as it is, and the next boot reads the move. The manager reports where each plist is, and `Up` rewrites a service whose kind changed, which moves its plist, without a restart. |
| 68 | `ASSUMED` | *(2026-12-09, from P3's plan; see `logs/rfc-0074.md`, decision 56's entry at 2026-12-08T07:51:02Z)* **Refines decision 56: where launchd's loaded digest is kept.** The adapter writes a record under `VarDir/launchd/` after each `bootstrap` that succeeds. A record missing or unreadable is an empty digest, which restarts the service. |
| 69 | `ASSUMED` | *(2026-12-09, from P3's build and #641's review; see `logs/rfc-0074.md`, decision 26's entries at 2026-12-08T08:32:18Z and 12:07:00Z)* **Refines decision 26: what is compared, and what the next `Up` does.** The declared hash is that of the plist the applied release renders now, its programs found without writing a copy, and the running one is that of the plist on disk, so an operator's edit is drift as a release's change is. A task, and a declared service with no plist, have nothing to compare, and a plist the release no longer declares is left out. The record keeps the digest of the plist written, and a plist on disk that is not it is written again by the next `Up`, without a restart. The entry at 12:07:00Z is drift: the row said so, and the first build compared the record alone. |
| 70 | `ASSUMED` | *(2026-12-09, from P3's build and #641's review; see `logs/rfc-0074.md`, decision 27's entries at 2026-12-08T08:07:56Z and 11:30:00Z)* **Refines decision 27: a held service, and what depends on it.** Every disabled label an `Up` meets is the operator's, since `apply` is refused while the stop record says stopped and the boot job leaves the installation down. The manager reports such a service as held. The shared plan rewrites a held service whose definition changed but neither starts nor restarts it, as SCM's disabled start type will need too. A service that depends on a held one, directly or through another, is left as it is too: its definition is written, and an `enable` of the held one and an `apply` start both. |
| 71 | `ASSUMED` | *(2026-12-09, from #641's review; see `logs/rfc-0074.md`, decision 23's entry at 2026-12-08T12:07:01Z)* **Refines decision 23: every image a service file names counts.** The files are read overlaid, and a base file's image that a profile replaces still runs on an installation without the profile. So `release verify` checks, and an ingest unpacks, every image any file names, collected before a later file replaces an earlier one's program. |
| 72 | `ASSUMED` | *(2026-12-09, from P3's plan and build; see `logs/rfc-0074.md`, the unlisted entries at 2026-12-08T07:51:04Z, 08:18:57Z and 08:26:51Z)* **How a native runtime gets its payloads.** A bundled payload comes through `ImageIngester`, from the bundle's layout, and a registry one through `Pull`. `RuntimeConfig.Images` names each declared image's pinned reference, from which the runtime finds its payload; Compose and Quadlet ignore it. From a bundle, launchd unpacks only the images its service files run, read as `release verify` reads them: the base files and every profile's, on this host's platform. A profile the installation does not select may leave a payload on disk, which a later collection removes. |
| 73 | `ASSUMED` | *(2026-12-09, from P3's plan and build and #641's review; see `logs/rfc-0074.md`, decision 35's entries at 2026-12-08T07:51:07Z, 12:07:02Z, 12:55:01Z and 2026-12-09T00:49:15Z, and decision 41's at 2026-12-08T08:41:48Z)* **Refines decisions 35 and 41: when a collection runs, and what it keeps.** Collection runs through an optional capability, `ports.PayloadCollector`, which ops calls where a prune removes images, with every kept release's manifest, under the installation's lock. Every `release prune` that is not a dry run collects, so a collection withheld or failed is retried by the next. Payloads are kept by the kept releases' manifests. A `release:` program's copy is kept while an installed service's record names it, and made again from its release when a later `Up` runs it. Under launchd, a record that names no program, or a service whose plist, record and loaded job disagree, withholds the whole collection, payloads and copies, until the next `apply` writes the service again. |
| 74 | `ASSUMED` | *(2026-12-09, from P3's plan; see `logs/rfc-0074.md`, decision 53's entry at 2026-12-08T07:51:05Z)* **Refines decision 53: validate-runtime refuses data by the same capabilities.** A release that does not declare `backup.data: none` is refused at validate-runtime, as at `release verify`, by a runtime that answers neither `VolumeInspector` nor `VolumeCapturer`. No runtime is named, and the adapter takes no new field. |
| 75 | `ASSUMED` | *(2026-12-09, from #640's and #641's reviews; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-08T08:12:07Z and decision 50's entries at 12:07:03Z and 12:55:00Z)* **Refines decision 50: tasks in the shared plan.** A definition the manager holds under a name the release declares as a task is a leftover. An `Up` of the whole plan removes it as it removes a dropped service, after the rest pass their checks, so a running service that a release turns into a task does not run on. `RunOneShot` readies what the service depends on, as an `Up` readies a dependant's: each is converged and waited for until its checks pass, and the service itself is not started. A dependency an operator stopped, directly or through another, refuses the run and stays stopped. |
| 76 | `ASSUMED` | *(2026-12-09, from P3's build; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-08T08:28:42Z)* **A launchd task runs as a job of its own.** Any declared service may be run once, so a run is a job labelled `<label>.run`, its plist beside the installation's others and never loaded at boot, with `KeepAlive` off whatever the service declares. Its stdout and stderr go to two files created empty before each run, its user's at `0600`, and removed with the plist after. The run is `bootstrap`, `kickstart`, and `print` read until `runs` is at least 1 and `state` is `not running`. The exit status is `last exit code`, and a `spawn failed` job is refused as a run that never started. launchd keeps no order between the two files, so the output is the last lines of stdout followed by the last lines of stderr. |
| 77 | `ASSUMED` | *(2026-12-09, from P3's build; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-08T08:32:18Z)* **What `Status` reports under launchd.** Each service is its own instance, named as the service, which is the prefix `Logs` frames each line with. Health is not probed, since a check runs from a program's working directory, which for a `release:` program is a copy `Status` must not write: a service declaring checks reads `unknown`, and one declaring none reads `none`. A loaded job reads `running` with its pid, `restarting` in `spawn scheduled`, and `exited` with its last exit code otherwise. A plist that is not loaded reads `exited`, and stopped when its label is disabled. *(Refined by decision 85.)* |
| 78 | `ASSUMED` | *(2026-12-09, from P3's build and #641's review; see `logs/rfc-0074.md`, decision 24's entry at 2026-12-08T08:32:18Z and the unlisted entries at 12:13:06Z and 12:13:22Z)* **Refines decision 24: `Since`, and how a line is framed.** A request with `Since` is refused as one with `Timestamps` is, for the same reason: launchd writes no line's instant. Each line of a service's log is framed whole however long, once its newline is in the file or the stream ends. The stream filter that scrubs secrets then reads it as the service wrote it, or drops it whole past its 64 KiB bound. |
| 79 | `ASSUMED` | *(2026-12-09, from P3's plan and build; see `logs/rfc-0074.md`, the unlisted entries at 2026-12-08T07:51:12Z and 10:33:00Z)* **A service's log files, and no rotation yet.** launchd opens a service's log files as its user, and a missing one in a directory only root can write fails the spawn. So each is created before `bootstrap`, the service user's, at `0600`, under `VarDir/logs/`. P3 writes no newsyslog entry for a service. newsyslog rotates by renaming, a running service keeps writing the renamed file until it restarts, this newsyslog takes no `R` flag, and `Z` would compress and remove a file the service still writes. The log grows, as the manifest reference says, and a later phase rotates it without newsyslog. |
| 80 | `ASSUMED` | *(2026-12-09, from P3's plan; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-08T07:51:11Z)* **Restarting under launchd.** The port's `Restart`, of an unchanged definition, is `kickstart -k`. The restart that follows a `Write` is `bootout`, then a wait until `print` no longer finds the label, bounded by the stop timeout and a margin, then `bootstrap`. `kickstart -k` restarts a job with the definition launchd loaded, and a `bootstrap` while a label is booting out exits 5. |
| 81 | `ASSUMED` | *(2026-12-09, from P3's plan; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-08T07:51:08Z)* **The launchd supervisor and runtime share one package of `launchctl` calls,** `internal/adapters/launchctl`, so both read `launchctl` one way. |
| 82 | `ASSUMED` | *(2026-12-09, from P3's build; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-08T08:45:57Z)* **A runtime that drives the host gives `doctor` checks of its own.** An optional capability, `ports.HostChecker`, gives the checks, each with an ID, whether a failure only warns, and its run. `doctor` adds them under the runtime category, beside the services check. launchd's are `launchd.identities`, `launchd.programs` and `launchd.held`. A held service reads `exited` with no failing code, which the services check passes over as a finished task, so `launchd.held` names it, told whether `morzer stop` holds the installation, since then the disabled labels are morzer's. |
| 83 | `ASSUMED` | *(2026-12-09, from P3's plan; see `logs/rfc-0074.md`, the unlisted entry at 2026-12-08T07:51:09Z)* **The launchd contract lane.** The contract batteries need a program launchd will run. A copied Apple binary is refused for its signature, and a registry would make the lane depend on one, so the test builds a `release:` program from a few lines of Go, and the lane runs as root on `macos-latest` under the build tag `launchd`. P3 shipped without the lane: the adapter's own tests drive a fake `launchctl` and `dscl`, and the lane is still to come. |
| 84 | `OPEN` | *(2026-12-09, from #640's review; see `logs/rfc-0074.md`, decision 48's entry at 2026-12-08T08:12:07Z and the unlisted entry at 08:12:33Z)* **Which selections `release verify` reads.** Verify validates the base files merged with every profile's, for every runtime, and a merge is not monotonic: the overlay unites `depends_on`, so two alternative profiles that each add one direction of an edge make a cycle no selection has. Verify then refuses a release every selection of which validates. Row 48 accepts the other direction alone, a defect only one selection has passing verify. Verify could read each alternative profile with the base and every combinable one, or each permitted selection, which grows with the profiles. Either changes verify for Compose and Quadlet too. Until it is ruled, verify reads one merged set. *(Superseded by decision 86.)* |
| 85 | `ASSUMED` | *(2026-12-13, from #747, for #737; see `logs/issue-737.md`, decision 77's entry at 2026-12-12T20:47:55Z, and #747's review fix d537c2a5; recorded as proposed on the author's ruling, 2026-12-13)* **Refines decision 77: `Status` runs a running service's `tcp` and `http` checks.** It runs each once, on its own and all at once, bounded at 15 seconds together as a status read's probes are (RFC 0073 row 26). A service reads `healthy` when every check passes and `unhealthy` when one fails before the bound, so a check the bound cuts short hides no other's failure. A check cut short, a service not running, and any other check type read `unknown`, and a service declaring none reads `none` (#737). An unhealthy service counts as not running wherever `ServiceState.Running` is asked, as an unhealthy container does under Compose. Decision 77's sentences on the instance and the job's states stand. Decision 77 kept a declared check `unknown` because a check runs from the program's working directory, which `Status` must not write, but a service file takes only `tcp` and `http` checks, and neither reads one. An operator then saw `running, unknown` where Compose shows `running, healthy`, and `doctor` could not flag an unhealthy service. A hung check costs every caller of `Status` at most 15 seconds a read (`internal/adapters/runtime/launchd/status.go:70`, `:109-128`; `internal/ports/runtime.go:485-486`; `pages/docs/reference/manifest.md:393-395`). |
| 86 | `ASSUMED` | *(2026-12-13, from #749; see `logs/rfc-0074-decision-84.md`, decision 84's entry at 2026-12-12T21:14:38Z, and the options laid out in `logs/rfc-0074.md`, "Decision 84: which selections `release verify` reads, 2026-12-12"; ruled by the author 2026-12-13, as each permitted selection, capped)* **Which selections `release verify` reads: each one a deployment can make.** For each runtime, on each platform it runs on, verify reads every permitted selection: the base, at most one profile outside `combinable` and any of those in it, layered as a deployment layers them, with a profile narrowed away from the platform in none. Past 256 selections for one runtime and platform, it reads each profile outside `combinable` with the base and every combinable profile, or the combinable ones alone when none is outside, and warns that smaller selections went unread. A problem found in some selections names them. So verify refuses no release every selection of which validates. Settles decision 84. One merged set of every profile made a `depends_on` cycle no selection has, since the overlay unites `depends_on`; refused, under Quadlet, a unit file two alternatives each carry as listed twice; and layered a narrowed profile into platforms it does not run on. Every set read is `FilesFor` of a selection `Selection` accepts on that platform, the set a deployment reads. Compose reads each file apart and unites the results, so only its read count grows. Measured in #749 against main: `testdata/bundle-web` 0.32 ms to 0.65 ms a run, and a launchd release at the cap 0.37 ms to 63 ms, 21 ms under Compose (`internal/domain/manifest.go:623`; `internal/cli/release.go:799`, `:940`). |
| 87 | `ASSUMED` | *(2026-12-13, from #749; see `logs/rfc-0074-decision-84.md`, decision 48's entry at 2026-12-12T21:14:38Z; recorded as proposed on the author's ruling, 2026-12-13)* **Refines decision 48: `release verify` validates a native runtime's files for each selection decision 86 reads.** A defect that only one real selection has passes verify only past decision 86's cap, and is refused there by the adapter's `Validate`, at validate-runtime, before any service is touched. Decision 48's note on decision 84 is answered by decision 86. Decision 48 read the files merged with every profile's and left to deploy a defect only one selection has; read per selection, verify refuses it itself. |

## 12. Phasing

Each phase is its issue. #528 is not a phase: RFC 0080 designs it, and P2
waits for its P1.

| Phase | Issue | Waits for |
| --- | --- | --- |
| P1 — native payloads | #532 | nothing: decision 9 is ruled |
| P2 — the service plan | #533 | RFC 0080's P1 (#528), the values |
| P3 — the launchd adapter | #529 | P1 and P2 |
| P4 — Windows as a host | #534, RFC 0079 | RFC 0079 accepted; nothing in P1–P3 |
| P5 — the SCM adapter and runner | #535 | P1, P2 and P4 |

- **P1 — native payloads** (#532): selection, verification, extraction, the
  store and generations (§5.3; decision 25). #532 also lists `release
  verify`'s check, which moves to P2: which images are native comes from the
  service files. Decision 9 is ruled, so it can start, and platform-images#222 marks
  the xray image in that form. Its fixture is platform-images#219's darwin
  manifest.
- **P2 — the service plan** (#533): the service files, validation, order,
  restart-only-changed and one-shot tasks (§5.2, §5.4), and `release
  verify`'s check of native images (§5.3; decision 23). Decision 7 is ruled;
  it waits for RFC 0080's P1, the platform and runtime values (#528). Its
  review sets each shared interface beside SCM (decision 1).
- **P3 — the launchd adapter** (#529): plists, `launchctl`, identities,
  logs, the port table, and decisions 15, 19, 20, 24, 26, 27 and 28 (§5.5), with
  the contract batteries on the macOS runner. It waits for P1 and P2, and
  measures decision 20's launchd behaviour on a Mac first (§9). **macOS
  acceptance follows P3:** dotdash#456 on an Apple-silicon Mac (§6), and a
  release with that record is the first to claim it.
- **P4 — Windows as a host** (#534): RFC 0079 (decision 2). It starts once
  that RFC, a 📝 Draft, is accepted and its spikes have run. It waits for
  nothing in P1–P3, and nothing in P1–P3 waits for it.
- **P5 — the SCM adapter and runner** (#535). It waits for P4, P1 and P2,
  builds decisions 10, 11, 21, 22 and 29, and corrects the shared layer where SCM
  needs it, each correction logged. **Windows waits on P4.**
- **Downstream:** platform-images#222 (the marker), now that decision 9 is
  ruled; platform-images#223 (a windows/amd64 payload) and dotdash#457 (the
  client under SCM), both on hold until P4 and P5; and dotdash#456 (the
  client's macOS tun profile) after P3.
