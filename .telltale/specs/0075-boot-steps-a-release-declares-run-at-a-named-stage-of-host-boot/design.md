# RFC 0075 — Boot steps a release declares, run at a named stage of host boot

- **Status:** ✅ Complete — proposed 2026-12-05 and accepted by the author the
  same day: decisions 1–14 ruled as their recorded leans, 1–3 being the three
  questions #545 leaves to this RFC, with spike S1's measurements on Ubuntu
  26.04 and Fedora 45 folded in where they changed a lean (§10). Shipped in
  #568 (P1), #603 (P2 and P3) and #605 (P4 and P5), for 0.23.0. Decisions 40
  to 63 record what the builds and reviews added, from
  [.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075.md](logs/rfc-0075.md), accepted by the author 2026-12-06;
  decisions 60 and 61, refusing rollback and restart during a hold, were
  built with them. The checks on a real
  host that no CI lane can make, a reboot's ordering among them, are still to
  be run by a person. Decisions 64 to 68 record what #611's acceptance run on
  Ubuntu 26.04 and Fedora 45 hosts found, from
  [.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075.md](logs/rfc-0075.md).
- **Scope:** A release declares **boot steps**: commands from the release, each
  run once per boot at a **stage** it names from a fixed vocabulary, which the
  systemd supervisor maps onto unit ordering. Two stages: `before-network` and
  `before-services`. It covers the manifest key and its load-time checks, the
  unit each step becomes, what a step runs and is told, what its failure does,
  how its unit follows the applied release and profiles through `apply`,
  `update`, `rollback`, a profile change, `stop` and `installation remove`, what
  `doctor` reports, and where steps are refused: on a Mac, in a user
  installation (every Quadlet one), and under a native runtime.
  **Contract changes:** a top-level `boot` key behind a `min_manager_version`
  floor; a `boot` phase and a `BOOT_STAGE` variable in the hook ABI; one
  optional supervisor capability. **Out of scope:** any raw unit directive in
  the manifest; secrets at boot; a step run outside boot; an `after-services`
  or shutdown stage; steps under launchd or SCM, which are RFC 0074's call; and
  a firewall or network vocabulary, which stays the release's.
- **Related:** [`internal/adapters/supervisor/systemd/systemd.go`](../../../internal/adapters/supervisor/systemd/systemd.go)
  (`serviceTemplate`, `InstallUnits`, `RemoveUnits`, `UnitNames`,
  `UnitsManagerPaths`, `unitData`);
  [`internal/ports/supervisor.go`](../../../internal/ports/supervisor.go)
  (`Supervisor`, `UnitParams`, `EnableScope`);
  [`internal/lifecycle/ops/settings.go`](../../../internal/lifecycle/ops/settings.go)
  (`unitParams`, `refreshUnits`, `writeUnits`, `reconcileUnitsAfterConverge`);
  [`internal/lifecycle/ops/doctor.go`](../../../internal/lifecycle/ops/doctor.go)
  (`checkUnits`); [`internal/lifecycle/ops/rollback.go`](../../../internal/lifecycle/ops/rollback.go);
  [`internal/lifecycle/ops/remove.go`](../../../internal/lifecycle/ops/remove.go);
  [`internal/domain/manifest.go`](../../../internal/domain/manifest.go)
  (`Manifest`, `PreflightCheck`, `RuntimeDecl.Platforms`, `Requirements.RunsOn`);
  [`internal/ports/hooks.go`](../../../internal/ports/hooks.go) (`HookEnvVars`,
  phases); [`internal/adapters/hooks/hooks.go`](../../../internal/adapters/hooks/hooks.go);
  [`internal/adapters/runtime/quadlet/quadlet.go`](../../../internal/adapters/runtime/quadlet/quadlet.go)
  (`unitDir`); [`internal/cli/supervisor_linux.go`](../../../internal/cli/supervisor_linux.go);
  [0023](../0023-runtimes-beyond-compose/design.md) (Quadlet, user units, rows 26 and 28);
  [0030](../0030-unit-enablement-is-the-operators/design.md) (enablement is the
  operator's); [0034](../0034-removing-an-installation/design.md) (`installation
  remove`); [0040](../0040-keeping-an-installation-down/design.md) (`stop` and `start`);
  [0045](../0045-preflight-checks-a-vendor-ships/design.md) (a check a release ships,
  and the precedent for its timeouts); [0046](../0046-updating-the-manager-itself/design.md)
  (row 13, the binary units run); [0053](../0053-several-profiles-per-installation/design.md)
  (several profiles); [0055](../0055-macos-as-a-host-for-an-installation/design.md)
  (macOS, launchd); [0074](../0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/design.md)
  (§5.5, §5.9, rows 16 and 17). Issue #545; morzecrew/dotdash's client, the
  reference case.
- **Discussion:** #545, and the PR that proposes this RFC.

---

## 1. Summary

A release lists boot steps under a top-level `boot` key. Each names a command
from the release, a stage, and optionally the profiles and platforms it is for,
a timeout, and what its failure does. On a Linux host whose installation the
system's systemd supervises, `apply` writes one enabled oneshot unit per step
the applied release and profiles declare, ordered by the stage: before
`network-pre.target`, or after the network and the engine and before the boot
job. The units follow the applied state. A profile turned off, a rollback, an
update that drops a step and `installation remove` each take the unit away.

A step runs as root, from the applied release's directory, with the hook ABI's
non-secret variables and no secrets, since `/run` is empty until the boot job
renders them. A failure is logged and boot goes on. At `before-services` a
release may instead hold its own services, and then the boot job refuses to
bring them up and says which step failed. A step at `before-network` can never
block boot. `doctor` reports a step that is missing, stale, failed, or not yet
run. A Mac, a user installation and a native runtime have no stage to map: a
step cannot name a Mac's or a native runtime's platform, and a user
installation refuses a selection that would install one.

## 2. Motivation

- **The earliest point a release gets is inside the boot job.** Everything a
  release runs at boot starts from `<product>.service`, which is
  `After=network-online.target` and its engine unit and runs `apply --startup`
  ([`systemd.go:711-737`](../../../internal/adapters/supervisor/systemd/systemd.go)).
  Anything that must happen before the first packet leaves, or after the
  network but before the release's containers start, has nowhere to live.
- **The reference case leaks.** morzecrew/dotdash's client, under its `tun`
  profile, runs a `killswitch` service (root, `NET_ADMIN`, host network) that
  adds `ip rule`s making every default route unreachable unless the tunnel is
  up, and an nftables table that captures DNS. Neither survives a reboot. From
  the network coming up until the engine starts that container, the machine
  reaches the internet directly. Its docs close the gap by hand: a unit
  `Before=network-pre.target` and a copy of the nft table in `/etc`, which
  goes stale silently when a DNS parameter changes and leaves the machine
  offline at every boot once the client is removed.
- **A release cannot install such a unit itself.** Its only host-side commands
  are `operations` hooks, preflight checks and command health checks
  ([`manifest.go:1104`](../../../internal/domain/manifest.go)), each run inside an
  operation or `doctor`. A unit a migrate hook writes is removed by nothing:
  not `installation remove`, not a profile switch, not a rollback to a release
  that does not declare it.
- **morzer already owns this lifecycle for its own units.** It renders them,
  enables them under the operator's authority (RFC 0030), reconciles them after
  every converge, and removes them with the installation. A boot step is one
  more unit in that set, with a name and ordering the release chooses from a
  vocabulary morzer controls.
- **Other uses at `before-services`:** loading a kernel module, setting a
  sysctl, preparing a host directory or device the containers bind, or waiting
  for something the services need, without putting it in every entrypoint.

## 3. Current state

Measured on `main` at `bc2c185b`, 2026-12-05.

- **The boot job.** `serviceTemplate`
  ([`systemd.go:711-737`](../../../internal/adapters/supervisor/systemd/systemd.go))
  is `After=network-online.target` plus the runtime's engine unit (`:714`),
  `Requires=` the engine, `ExecStart=… apply --startup` (`:722`),
  `Restart=on-failure` with `RestartPreventExitStatus=12` (`:727-729`), and
  `WantedBy=multi-user.target` (`:736`). The engine unit comes from the
  runtime's `EngineUnitNamer` (`settings.go:1650-1655`); Compose names
  `docker.service` ([`compose.go:146`](../../../internal/adapters/runtime/compose/compose.go)).
- **The unit set is a fixed list per product.** `UnitNames`
  ([`systemd.go:1346`](../../../internal/adapters/supervisor/systemd/systemd.go)) is
  thirteen names derived from the product, "deliberately the superset"
  (`:1338-1345`), and `ManagedUnitNames` returns it with no I/O (`:1412`).
  Removal walks it: the stale set in `writeUnits`
  ([`settings.go:1738-1760`](../../../internal/lifecycle/ops/settings.go)),
  `installation remove` ([`remove.go:540`](../../../internal/lifecycle/ops/remove.go))
  and a failed `init`'s compensation
  ([`init.go:1706`](../../../internal/lifecycle/ops/init.go)). A unit whose name
  comes from a release cannot be in a list that is a function of the product
  name.
- **Two readers treat every managed unit as morzer's own.**
  `UnitsManagerPaths` (`systemd.go:300-343`) reads every `Exec*=` command in
  those units, and their drop-ins, as a manager binary, for `self-update`'s
  warning (RFC 0046 row 13). A release's command in that list would read as
  another copy of morzer. `InstalledUnits` (`systemd.go:275-288`) answers
  whether the installation manages units at all
  ([`supervisor.go:66-74`](../../../internal/ports/supervisor.go)), and `writeUnits`
  does nothing on a machine with none (`settings.go:1721-1724`), which is how
  `init --install-units=false` holds.
- **Enablement.** `InstallUnits` enables only units the call created under
  `EnableNew`, never disables, and starts only timers
  (`systemd.go:213-248`). Its comment says "the oneshots must never be
  enabled" (`:214-218`), meaning the services the timers start: the boot job
  is itself an enabled oneshot (`:1128`). A boot step is a second, so the
  comment has to say which it means. `RemoveUnits` stops and disables each unit
  before deleting it (`:252-266`), ignoring what the stop returns (`:260`).
  That stop is where an `undo` would run.
- **When units are rewritten.** `reconcileUnitsAfterConverge`
  (`settings.go:1674-1690`) runs after a successful `apply` or `start`
  ([`apply.go:162-164`](../../../internal/lifecycle/ops/apply.go)) and `update`
  ([`update.go:324-325`](../../../internal/lifecycle/ops/update.go)), and never at
  boot. `refreshUnits` (`settings.go:1692`) runs after a settings change,
  including a profile change (`settings.go:1290-1295`). **`rollback` rewrites
  no unit** ([`rollback.go:187-193`](../../../internal/lifecycle/ops/rollback.go)),
  and neither does `stop` ([`stop.go:113`](../../../internal/lifecycle/ops/stop.go)),
  nor a change of parameters alone, which skips `refreshUnits` unless a
  setting changed too
  ([`config_apply.go:291-297`](../../../internal/lifecycle/ops/config_apply.go)).
- **What the units are computed from.** `unitParams`
  (`settings.go:1564-1646`) takes the installation and nothing from the
  release. `init`, `init --repair`, `installation import`, the reconciliation
  and `doctor` all go through it, deliberately ("Through the same computation
  the reconciliation uses", `init.go:1674`).
- **User installations have no system boot to hook into.** For a user layout
  the supervisor writes the user's own units and drives `systemctl --user`
  ([`supervisor_linux.go:16-22`](../../../internal/cli/supervisor_linux.go)). Those
  units name no `network-online.target`, "which only the system manager has"
  (`systemd.go:1233-1236`), and the product's is `WantedBy=default.target`
  (`:736`). The user's manager starts at login or with lingering, after the
  host's network. **Every Quadlet installation is one:** `unitDir` refuses
  root, "and rootful Podman is not built"
  ([`quadlet.go:152-160`](../../../internal/adapters/runtime/quadlet/quadlet.go)).
  #545's "Quadlet runs on systemd too, so it gets the same units" does not
  hold.
- **Unit names already collide across installations.** A product name is
  `^[a-z][a-z0-9-]{0,62}$` ([`paths.go:21`](../../../internal/domain/paths.go)), so
  `foo-backup.service` is both `foo`'s backup unit and the boot job of an
  installation named `foo-backup` (RFC 0074 row 17). #545's
  `<product>-boot-<name>.service` adds more: step `backup` of `app` is
  `app-boot`'s backup unit, and step `x` of `app` is the boot job of
  `app-boot-x`. A name with a dot cannot be any installation's.
- **Secrets are not on disk at boot.** `RunDir` is "expected to be tmpfs.
  Cleared on reboot; decrypted secrets live here and nowhere else"
  ([`paths.go:50-54`](../../../internal/domain/paths.go)), and the render directory
  is inside it (`:255`). `apply --startup` renders them again.
- **Parameters are not secret, but not world-readable either.** They are in
  installation state "in the clear"
  ([`parameter.go:51`](../../../internal/domain/parameter.go)), and that file is
  written `0640` ([`state.go:110`](../../../internal/infra/state/state.go)). A
  unit's `Environment=` values are not: systemd documents that they "are
  exposed to unprivileged clients via D-Bus IPC" (`systemd.exec(5)`), so
  `systemctl show` reads them to any local user. An `EnvironmentFile=`
  appears there as its path alone.
- **The hook ABI assumes morzer is the parent.** A hook runs from the
  release's root with fd 3 as its result pipe
  ([`hooks.go:155-165`](../../../internal/adapters/hooks/hooks.go)), and
  `HookEnvVars` always sets `RESULT_FD=3`
  ([`ports/hooks.go:176`](../../../internal/ports/hooks.go)), plus `OPERATION_ID`
  and `SECRETS_DIR` when given (`:146`, `:154`). Phases are fixed
  (`ports/hooks.go:28-44`). A preflight check run by `doctor` already sees an
  `OPERATION_TYPE` that is no operation, `doctor` (`:50`).
- **The manifest's nearest shape is a preflight check.** `checkPreflight`
  (`manifest.go:2365-2391`) checks a name against the task pattern, a
  bundle-relative `command[0]`, and a timeout ceiling. Its defaults and
  ceilings are 30 s per check, 2 min at most, 5 min in all
  (`manifest.go:1247-1250`). New top-level keys arrive behind a floor:
  `TasksMinManagerVersion` (`:1208`), `PreflightMinManagerVersion` (`:1257`).
  No manifest entry carries a `profiles:` list today. Profiles restrict files
  (`runtimes.<name>.profiles`), runtimes narrow profiles to platforms
  (`manifest.go:463-469`), and `requirements.platforms` defaults to Linux
  alone (`RunsOn`, `manifest.go:899-906`).
- **`doctor`'s `system.units`** (`doctor.go:2030-2240`) warns, never fails. It
  compares against what this installation should have, not the superset
  (`:2052-2061`), reports any present unit that failed, and does not compare
  contents.
- **A stop is a record in state** (`installation.go:493-497`). The boot job
  reads it and leaves the product down (RFC 0040 decision 2). Nothing outside
  morzer can read it at boot.

## 4. Goals / Non-goals

**Goals**

- A release can run a command of its own before the host's network comes up,
  and between the network and the engine and its own services, at every boot.
- Its units exist exactly while the applied release and profiles declare them,
  and go with the installation.
- A step cannot keep a host off the network, cannot receive a secret, and
  cannot write a unit directive.
- A step that is missing, stale, failed or not yet run is visible in `doctor`.
- Nothing changes for a release that declares no step.

**Non-goals**

- **A unit passthrough.** The vocabulary is morzer's (decision 15). A need
  outside it is a new stage.
- **Network policy.** Routes, rules, DNS capture and their cleanup stay the
  release's, as RFC 0074 §5.9 has for native services. morzer runs the
  command at the right moment and knows nothing about what it does.
- **Steps on a Mac or Windows.** launchd has no ordering against the network,
  and under Compose on a Mac the containers' host is Docker Desktop's VM.
  Whether the native runtimes map steps is RFC 0074's call.
- **Secrets at boot.** A step that needs one belongs in the release's
  services (decision 18).
- **Ordering across installations.** Two installations' steps at one stage
  have no order between them (decision 36).

## 5. Design

### 5.1 The manifest

```yaml
boot:
  - name: killswitch
    stage: before-network
    command: [hooks/boot-killswitch]
    profiles: [tun]            # absent: every profile
    platforms: [linux]         # absent: the release's platforms
    timeout: 10s               # absent: 30s (decision 7)
  - name: modules
    stage: before-services
    command: [hooks/load-modules, --wait]
    on_failure: hold-services  # continue (the default) or hold-services
```

A list, because order within a stage means something (decision 6). Each entry:

| Field | Rule |
| --- | --- |
| `name` | the task pattern (`manifest.go:1216`), unique in the list |
| `stage` | `before-network` or `before-services`; anything else is refused at load |
| `command` | `command[0]` bundle-relative, as a hook's is (`checkRelPath`); `release verify` checks the file exists and is executable |
| `profiles` | each a profile the release declares; absent means every selection |
| `platforms` | a subset of `requirements.platforms`; absent means the release's own |
| `timeout` | positive, at most the ceiling (decision 7) |
| `on_failure` | `continue` (default) or `hold-services`; `hold-services` is refused at `before-network` |
| `undo` | optional, from P5: a command run as `ExecStopPost=` (decision 13) |

A step whose effective platforms include anything but `linux` is refused at
load: a release made for Linux and macOS narrows each step to `[linux]`. This
enumerates the permissive side, as RFC 0010 asks, and it is also what keeps a
step away from a native runtime. Those run on darwin and Windows, so no step
can be for them, and no separate check is needed.

### 5.2 Stages

One unit per step, named `<installation>.boot-<step>.service` (decision 5),
written beside the others in `/etc/systemd/system`. Each is
`Type=oneshot` with `RemainAfterExit=yes`, enabled and never started at
install (decision 2).

| Stage | When | Ordering |
| --- | --- | --- |
| `before-network` | before the real root's network stack configures an interface; one the initrd configured is already up (§9) | `DefaultDependencies=no`, `After=local-fs.target`, `Before=network-pre.target`, `Wants=network-pre.target`, `WantedBy=sysinit.target` |
| `before-services` | after the network and the engine, before the boot job | `After=network-online.target <engine unit>`, `Wants=network-online.target`, `Before=<installation>.service`, `WantedBy=multi-user.target` |

The `before-network` ordering has the start ordering of Debian's
`nftables.service` (`DefaultDependencies=no`, `Before=` and
`Wants=network-pre.target`, `WantedBy=sysinit.target`), plus
`After=local-fs.target`, since the command and its environment file are on
disk under `/opt` and `/var/lib`. It leaves out that unit's
`Conflicts=shutdown.target` and `Before=shutdown.target`: the step is not
stopped at shutdown, so a kill switch stays until the kernel halts and its
undo does not run there (decisions 13 and 38). `network-pre.target` is
passive, so the step's own `Wants=` is what pulls it in, and a network stack
that orders itself after it waits for the step to finish, whether it
succeeds or fails. On both stock images S1 measured, other units (ufw or
systemd-network-generator, and cloud-init-local) also want the target, so a
host's own wanters can hide a missing `Wants=`. Only S1's control, with them
turned off, showed it is load-bearing (decision 38). Several steps at one stage run in list
order, each `After=` the one before it, with no `Requires=` between them
(decision 6).

dotdash's step, rendered:

```ini
# /etc/systemd/system/dotdash.boot-killswitch.service
[Unit]
Description=dotdash boot step killswitch (managed by morzer)
DefaultDependencies=no
After=local-fs.target
Before=network-pre.target
Wants=network-pre.target
ConditionPathExists=!/var/lib/dotdash/boot/stopped

[Service]
Type=oneshot
RemainAfterExit=yes
WorkingDirectory=/opt/dotdash/releases/1.4.0
EnvironmentFile=/var/lib/dotdash/boot/killswitch.env
ExecStart=/opt/dotdash/releases/1.4.0/hooks/boot-killswitch
SuccessExitStatus=2
TimeoutStartSec=10
TimeoutStopSec=10
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=sysinit.target
```

Paths and arguments go through the quoting the unit templates already use
(`unitCommand`, `unitArg`, `systemd.go:1251-1269`).

### 5.3 What a step runs, and what it is told

- **The command, directly.** `ExecStart=` is the release's file in the applied
  release's own directory (`ReleaseDir`, `paths.go:282`), not the `current`
  link, with `WorkingDirectory=` the release root, as a hook's working
  directory is (`hooks.go:158`). No morzer process runs at boot for a step
  (§5.9).
- **As root**, the system manager's user, as hooks run today (decision 3).
- **Its environment from a file** morzer writes, `0600`, at
  `VarDir/boot/<step>.env`, and names in `EnvironmentFile=` (decision 8). Each
  value is double-quoted with `\`, `"`, `$` and `` ` `` escaped, which carries
  a newline. A value holding NUL or invalid UTF-8 is refused when the file
  would be written, since systemd refuses the whole file. The file is
  rewritten with the units, replaced by rename, so a parameter change reaches
  the next boot and a running step's `undo` never finds it missing.
- **The hook ABI, less what has no meaning at boot** (decision 24). Present:
  `PRODUCT`, `INSTALLATION_ID`, `RELEASE_VERSION`, `RELEASE_DIR`, `DATA_DIR`,
  `BACKUP_DIR`, `CONFIG_FILE`, `DOMAIN`, `DOMAINS`, `URL`, `LOG_LEVEL`,
  `DRY_RUN=0`, every `PARAM_*`, `PHASE=boot`, `OPERATION_TYPE=boot`, and a new
  `BOOT_STAGE`. Absent: `OPERATION_ID`, since nothing is journaled;
  `PREVIOUS_VERSION`; `SECRETS_DIR` (decision 18); `RESULT_FD`, since systemd
  opens no fd 3; and the runtime's variables. A step's result is its exit
  status. Exit 2, the ABI's "nothing to do", counts as success, and output
  goes to the journal under its unit.
- **It runs at every boot**, and again on `systemctl restart`. The authoring
  docs require it to be idempotent.

### 5.4 Failure

- **`continue`**, the default: the unit fails, the journal has the output,
  later steps at the stage still run, and boot goes on. `doctor` warns.
- **`hold-services`**, at `before-services` only. Ordering alone does not do
  it: `Requires=` from the boot job would cancel the job with a "dependency"
  result and no message morzer writes. Instead `apply --startup` asks
  `Supervisor.Status` for each `hold-services` step of the applied selection
  before it brings anything up. If one failed at this boot, it exits 12 naming
  the step and `journalctl -b -u <unit>`, which `RestartPreventExitStatus=12`
  keeps from looping (`systemd.go:707-729`). `doctor` fails. An operator's
  `apply`, `start` or `update`, and an unattended one, refuse while that unit
  is failed, and proceed once it is not. The refusal names two remedies:
  `systemctl restart <unit>` for a failure that will not recur, and
  `systemctl reset-failed <unit>` to go on without the step at this boot, so
  that an `update` can install a release whose step works. Nothing unattended
  clears it. A unit that has not run, such as one an update just added, is not
  failed and holds nothing (decision 23).
- **`before-network` never blocks boot** (decision 17). The unit is wanted,
  never required, by what follows it. Its run and its `undo` are each
  bounded by its timeout, rendered as `TimeoutStartSec=` and
  `TimeoutStopSec=` (decision 39).
  `hold-services` is refused there at load.

### 5.5 The units follow the applied state

`unitParams` gains the applied release's steps, filtered to the installation's
profiles and the host's platform, so every caller of that one computation gets
them: `init`, `--repair`, `import`, the reconciliation and `doctor`.

| Operation | Step units |
| --- | --- |
| `init`, `init --repair --install-units`, `installation import` | written with the rest; `--repair` re-enables them (`EnableAll`) |
| `apply`, `start`, `update`, attended or not | reconciled after the operation succeeds, as today |
| `apply --startup` | never rewritten; it reads `hold-services` states (§5.4) |
| `rollback` | reconciled after it succeeds, which is new (decision 11) |
| a profile change, from `config set` or a document | rewritten after the state, as `refreshUnits` does today (decision 10) |
| a parameter change | the step's environment file rewritten after it, which is new: today it rewrites no unit (decision 8) |
| a failed `update` | nothing to undo: units are written only after success (decision 34) |
| `stop` / `start` | units kept; a marker that skips them at boot written / removed (decision 12) |
| `installation remove`, a failed `init` | all removed |
| `doctor` | read only (decision 9) |

Writing a unit never runs it. A step the new state adds runs at the next boot,
and the update summary and `doctor` say so (decisions 2 and 9). Removing a
unit stops it, which runs the step's `undo` if it declares one (decision 13). Otherwise the
step's effect stays until the next boot, and the docs say so. A reconciliation
that fails warns and leaves the operation's outcome alone
(`settings.go:1679-1690`), so the previous step units stay, and run at the
next boot, until one succeeds. The warning names them, and `doctor` reports
them as stale or orphaned (decision 9).

### 5.6 Where steps cannot run

| Host | What happens |
| --- | --- |
| Linux, system scope, systemd running | installed |
| macOS (any runtime) | a step cannot name darwin (§5.1); the launchd supervisor refuses steps if one reaches it anyway (decision 31) |
| A user installation: every Quadlet one, and rootless Compose | refused when the selection would install a step (decision 4) |
| No systemd, or `init --install-units=false` | no step units; `apply` and `doctor` warn that the release's steps are not installed (decision 32) |

### 5.7 doctor

A check of its own, `system.boot-steps` (decision 9), because its severity
and remedy differ from `system.units`. It **fails** while a `hold-services`
step failed at this boot. It **warns** for a declared step whose unit is
missing, disabled, or different from what the applied release renders; for a
step unit present that no declared step wants; for a `continue` step that
failed at this boot; for one installed since the boot that has not run; and
for a `before-network` step on a host whose initrd brings up an interface (a
network module in `lsinitrd -m`, or a link the initrd configured at this
boot), naming §9 and the distribution's opt-out.
Each line names the step, its stage and its unit. The remedies are
`journalctl -b -u <unit>`, a reboot for a step that has not run, and `morzer
init --repair --install-units` for the rest. `system.units` keeps reading
`ManagedUnitNames` alone and does not change.

### 5.8 The supervisor's side

- **Rendering:** `UnitParams` gains `BootSteps`, and the systemd adapter renders
  a unit per step in system scope. `TestTheTwoUnitParamsCarryTheSameFields`
  holds the two structs together, as it does now.
- **Listing:** an optional capability, `ports.BootStepper`, with
  `BootStepUnits(ctx, product)`, which lists the step unit files present by
  their prefix `<product>.boot-` (decision 29). `ManagedUnitNames` stays the
  static superset with its one job. `UnitsManagerPaths` and `InstalledUnits`
  read it as before, so neither ever sees a release's command. `writeUnits`'
  stale set, `installation remove`, `init`'s compensation and `doctor` call
  both.
- **Removal:** `RemoveUnits` as it stands: stop, disable, delete, reload. Each
  step's environment file goes with its unit, and only after the stop: systemd
  reads it when it spawns the `undo`, and without it the `undo` is not run at
  all (decision 13). A step unit still activating is waited for, at most twice
  its timeout, before the stop (decision 10), and a failed `undo` is reported
  rather than dropped (decision 13).

### 5.9 Alternatives considered

- **Documenting the unit for the operator**, as dotdash does today. It works,
  but the copied nft table goes stale when a parameter changes, and a unit
  left after the client is removed keeps the machine offline at every boot.
- **Writing the unit from a migrate hook.** It is put in place and never taken
  away: not by `remove`, a profile switch or a rollback.
- **Restart policies and entrypoints.** Too late: the engine itself starts
  after the network.
- **A native runtime on Linux.** It would cover dotdash, since a native service
  can order itself before the network, but RFC 0074 makes it a non-goal
  because Compose and Quadlet cover everything else. Boot steps are much
  smaller.
- **Raw `After=`/`Before=` lines in the manifest.** It is more flexible, but it
  ties the manifest to systemd, nothing could be checked at load, and a
  release could hand root any ordering it liked. Decision 15 forbids it.
- **Running each step through morzer** (`ExecStart=morzer boot run <step>`).
  This provides fd 3, reads a stop record and the current parameters at run
  time, and journals the result. But morzer would then start in `sysinit`, and
  a kill switch that waits for morzer to read its state fails open whenever
  that state cannot be read. Kept direct (decision 21), at the cost of
  `RESULT_FD` (decision 24) and of the stop needing a record a unit can read
  (decision 12).
- **`Environment=` lines in the unit**, as #545 sketched. They are simpler,
  but `systemctl show` shows them to every local user (decision 8).
- **`<product>-boot-<name>.service` and a glob.** It collides with other
  installations' units (§3), so a glob would remove them (decision 5).
- **Recording the installed step units in installation state.** It is exact,
  but it needs a state schema bump and a record that can disagree with the
  disk. A prefix no other installation can carry makes the disk the record
  (decisions 5 and 14).
- **Steps under `runtimes.<name>`.** Compose and Quadlet would carry the same
  copy, and the stage belongs to the init system, not the runtime (decision
  1).

## 6. Tests

- **Rendering:** golden units for each stage in system scope, with list order
  as `After=` chains, `EnvironmentFile=`, quoting of an awkward path and
  argument, and `SuccessExitStatus=2`. User scope and the launchd supervisor
  refuse a non-empty `BootSteps`.
- **Validation:** a table over stage, name, duplicates, `command[0]`,
  timeouts, the per-stage total, undeclared profiles, platforms outside the
  release's, a platform other than linux, `hold-services` at
  `before-network`, and the floor. The JSON Schema regenerates.
- **Lifecycle:** `apply` writes and enables; a profile change adds one step and
  removes another; a `rollback` to a release without a step removes its unit;
  a failed `update` leaves none; `installation remove` and a failed `init`
  remove all; `--install-units=false` writes none and warns; an operator's
  `systemctl disable` survives a reconciliation (`EnableNew`), and a `stop`
  and `start` (decision 12), and is undone by `init --repair`. Removing a step
  unit that is still running lets the run finish first (decision 10).
- **The collision fixture:** installations named `app`, `app-boot` and
  `app-boot-x` on one machine. Listing, reconciling and removing `app`'s steps
  touches none of the others' units. No natural test data produces this case,
  which is why it is built by hand.
- **`UnitsManagerPaths`** never reports a step's command.
- **Hold:** `apply --startup` with a failed `hold-services` unit exits 12
  naming it, and brings nothing up. An operator's `apply` refuses while the
  unit is failed, and an `update` goes through after `systemctl reset-failed`.
  A step an update just added, not yet run, holds nothing.
- **doctor:** each state in §5.7, failing only for the hold.
- **Acceptance on a real systemd host,** after P4. Reboot, then show from the
  journal that the `before-network` step finished before `network-pre.target`
  and before the first interface came up; that the `before-services` step ran
  after the engine and before `<installation>.service`; that a failing
  `before-network` step left the network up; and that `installation remove`
  left no unit. dotdash's `tun` step is the fixture.

## 7. Docs

Pages that change when this is built, each in the phase that makes it true:

- [`reference/manifest.md`](../../../pages/docs/reference/manifest.md): a `boot`
  section after `preflight`, and its row in the top-level table.
- [`reference/hooks.md`](../../../pages/docs/reference/hooks.md): `boot` under
  Phases, `BOOT_STAGE` in the environment table, and an "A boot step"
  subsection beside "A preflight check" saying what is absent and why.
- [`authoring/hooks.md`](../../../pages/docs/authoring/hooks.md): writing a step.
  Idempotent; no network at `before-network`; no secrets; the timeout, which
  bounds the step and its `undo` each; its effect stays until reboot unless it
  has an `undo`; that a `before-services` step's `undo` runs at every
  shutdown, since morzer never removes its environment file while the unit
  is active, so it must be safe there, and a `before-network` step's never
  does; that the `undo` sees the environment file as it is at the stop; that
  an nft `output` chain does not stop DHCP or ARP; and the gap a
  `before-network` step cannot close (§9).
- [`explanation/platforms.md`](../../../pages/docs/explanation/platforms.md): steps
  are Linux and system scope only.
- [`operating/running-as-your-own-user.md`](../../../pages/docs/operating/running-as-your-own-user.md)
  and [`operating/running-on-podman.md`](../../../pages/docs/operating/running-on-podman.md):
  a release whose selection declares a step is refused there.
- [`operating/rolling-back.md`](../../../pages/docs/operating/rolling-back.md):
  rollback rewrites the step units.
- [`operating/taking-a-product-down.md`](../../../pages/docs/operating/taking-a-product-down.md):
  a stop skips steps at boot and runs their `undo` (decision 12).
- [`reference/commands.md`](../../../pages/docs/reference/commands.md): the
  `system.boot-steps` check under `doctor`.
- The changelog, per phase. The wording must not claim that a
  `before-network` step closes every gap (§9).

## 8. Out of scope

- **An `after-services` stage, or a shutdown stage.** Named as the way the
  vocabulary grows (decision 30), and not built until a release needs one.
- **Steps under launchd or SCM.** That is RFC 0074's decision. Until it is
  made, no step can name their platforms.
- **Reporting step state in fleet rows or attestations.** `doctor` reports it
  on the machine. A fleet field waits for an authority that asks.
- **dotdash's change:** one `before-network` step under `tun` that adds the
  same rules and table its `killswitch` service does, and the removal of its
  manual docs section. That belongs to dotdash.
- **The existing `<product>-<suffix>` collision among today's units.** RFC 0074
  row 17 leaves it out as well. This RFC only avoids adding to it.

## 9. Risks

- **`before-network` is only as early as the host's network stack lets it
  be.** `network-pre.target` holds back systemd-networkd and NetworkManager.
  A stack that does not order itself after the target, or an interface
  brought up in the initrd, is up before any unit of the real root runs.
  Ubuntu 26.04's cloud images do this by default: their dracut initrd takes a
  DHCP lease, and the address survives the switch root. Ubuntu ships an
  opt-out that is not linked by default: `ln -s
  /usr/lib/dracut/dracut.conf.d/no-network/10-no-network.conf
  /etc/dracut.conf.d/`, then `dracut -f`. Fedora 45 does it only when asked
  (`rd.neednet`). Running the step inside the initrd would close the gap, at
  the cost of a dracut module per distribution and an initramfs rebuild on
  every change, and is not proposed. `doctor` warns (decision 9), the docs
  say so, and the acceptance run measures the stock images the lanes use.
  Not claimed beyond them (decision 38).
- **A kill switch in an nft `output` chain does not stop DHCP or ARP.** Both
  leave through packet sockets, which bypass the inet hooks: S1 saw a DHCP
  discover and request leave while the chain's `udp dport 67` counter read 0,
  on both hosts. A release whose step must stop them uses a `netdev` egress
  hook, which S1 did not measure. What the rules are stays the release's
  (§4); morzer enforces nothing here, and the authoring docs say so. See
  .telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075-s1.md (unlisted, 2026-12-05T03:28:00Z).
- **A step is root code from the release, at every boot, with nobody
  watching.** This is the trust a migrate hook already has, minus the
  operator's presence. Bounded by: a fixed vocabulary, a timeout ceiling,
  `before-network` unable to block boot, no secrets, and `doctor`.
- **A step that is not idempotent** breaks on the second boot. The docs
  require idempotence, and `systemctl restart` reproduces the second run.
- **Removing a unit does not undo what it did.** Rules added at this boot stay
  until the next boot unless the step declares an `undo` (decision 13).
- **An operator's `systemctl disable` on a kill switch reopens the leak.** That
  is the operator's call (RFC 0030 row 1). `doctor` warns.
- **A step installed by an update has not run.** An operator may believe it is
  in force. The update summary and `doctor` say it runs at the next boot.
- **Misreading.** "Boot steps" could be read as a general init hook. The docs
  say: two fixed stages, Linux, system scope.

## 10. Unresolved questions

None. Spike S1 answered both of its questions on Ubuntu 26.04 and Fedora 45,
and the decisions it touched cite .telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075-s1.md:

- **~~S1, before P1: does a step finish before the first packet leaves, and
  what does its `ExecStopPost=` do at shutdown?~~** Where the real root
  brings the network up, a step as §5.2 renders it finished before the first
  frame in all 33 boots, on systemd-networkd and NetworkManager. An initrd
  that configures the NIC defeats it (§9, decision 38). `ExecStopPost=` runs
  after a failed or timed-out start, on a stop and before a restart. At
  shutdown a `before-services` step's runs whenever its environment file is
  there, which §5.8 makes always; a `before-network` step's never does
  (decision 13).
- **~~S1, too: do newlines survive `EnvironmentFile=`?~~** Yes, inside double
  quotes with four escapes. NUL and invalid UTF-8 make systemd refuse the
  whole file (decision 8).
- **Not measured by S1,** and left to P1's tests and the acceptance run: an
  `undo` that fails, a parameter changing between a step's start and its
  stop, a `netdev` egress hook, and ifupdown or netplan with NetworkManager.

## 11. Decisions

The decision rows are in [decisions.yaml](decisions.yaml).

## 12. Phasing

Each phase is one PR.

- **S1 — the spike.** Done: its findings are in .telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075-s1.md and folded
  into §5.2, §9 and decisions 6–10, 12, 13, 38 and 39.
- **P1 — rendering.** `UnitParams.BootSteps`, both stages, naming, both
  timeouts and the signal a stop timeout sends, the environment file's quoting, `ports.BootStepper`, the launchd and
  user-scope refusals, the reworded comment. No manifest key, so nothing
  reaches it outside tests.
- **P2 — the manifest.** The `boot` key, validation, the regenerated JSON
  Schema, `release show`, `release verify` and `release diff`. Until P3, `init`,
  `apply` and `update` refuse a release that declares steps, saying this
  manager does not install them yet.
- **P3 — the lifecycle.** `unitParams` from the applied release; environment
  files; reconciliation on `rollback`; the stop marker (decision 12); removal by
  prefix; the user-installation refusal; the
  no-units warning; the plan lines. Lifts P2's refusal for `continue` steps.
  Docs: manifest, hooks reference, authoring, platforms, the user and Podman
  pages, rolling back.
- **P4 — `doctor` and `hold-services`.** `system.boot-steps`, the startup
  hold, and the operator's refusal. Lifts P2's refusal of `hold-services` and
  sets the floor (decision 14). The acceptance run (§6) follows, with dotdash's
  `tun` step.
- **P5 — `undo`** (decision 13).
- **Downstream:** dotdash adds its step and drops its manual section once a
  release carries P4.
