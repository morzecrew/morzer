# RFC 0075 — Boot steps a release declares, run at a named stage of host boot

- **Status:** ✅ Complete — proposed 2026-12-05 and accepted by the author the
  same day: decisions 1–14 ruled as their recorded leans, 1–3 being the three
  questions #545 leaves to this RFC, with spike S1's measurements on Ubuntu
  26.04 and Fedora 45 folded in where they changed a lean (§10). Shipped in
  #568 (P1), #603 (P2 and P3) and #605 (P4 and P5), for 0.23.0. Decisions 40
  to 63 record what the builds and reviews added, from
  [logs/rfc-0075.md](../logs/rfc-0075.md), accepted by the author 2026-12-06;
  decisions 60 and 61, refusing rollback and restart during a hold, were
  built with them. The checks on a real
  host that no CI lane can make, a reboot's ordering among them, are still to
  be run by a person. Decisions 64 to 68 record what #611's acceptance run on
  Ubuntu 26.04 and Fedora 45 hosts found, from
  [logs/rfc-0075.md](../logs/rfc-0075.md).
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
- **Related:** [`internal/adapters/supervisor/systemd/systemd.go`](../internal/adapters/supervisor/systemd/systemd.go)
  (`serviceTemplate`, `InstallUnits`, `RemoveUnits`, `UnitNames`,
  `UnitsManagerPaths`, `unitData`);
  [`internal/ports/supervisor.go`](../internal/ports/supervisor.go)
  (`Supervisor`, `UnitParams`, `EnableScope`);
  [`internal/lifecycle/ops/settings.go`](../internal/lifecycle/ops/settings.go)
  (`unitParams`, `refreshUnits`, `writeUnits`, `reconcileUnitsAfterConverge`);
  [`internal/lifecycle/ops/doctor.go`](../internal/lifecycle/ops/doctor.go)
  (`checkUnits`); [`internal/lifecycle/ops/rollback.go`](../internal/lifecycle/ops/rollback.go);
  [`internal/lifecycle/ops/remove.go`](../internal/lifecycle/ops/remove.go);
  [`internal/domain/manifest.go`](../internal/domain/manifest.go)
  (`Manifest`, `PreflightCheck`, `RuntimeDecl.Platforms`, `Requirements.RunsOn`);
  [`internal/ports/hooks.go`](../internal/ports/hooks.go) (`HookEnvVars`,
  phases); [`internal/adapters/hooks/hooks.go`](../internal/adapters/hooks/hooks.go);
  [`internal/adapters/runtime/quadlet/quadlet.go`](../internal/adapters/runtime/quadlet/quadlet.go)
  (`unitDir`); [`internal/cli/supervisor_linux.go`](../internal/cli/supervisor_linux.go);
  [0023](0023-runtimes-beyond-compose.md) (Quadlet, user units, rows 26 and 28);
  [0030](0030-unit-enablement-is-the-operators.md) (enablement is the
  operator's); [0034](0034-removing-an-installation.md) (`installation
  remove`); [0040](0040-keeping-an-installation-down.md) (`stop` and `start`);
  [0045](0045-preflight-checks-a-vendor-ships.md) (a check a release ships,
  and the precedent for its timeouts); [0046](0046-updating-the-manager-itself.md)
  (row 13, the binary units run); [0053](0053-several-profiles-per-installation.md)
  (several profiles); [0055](0055-macos-as-a-host-for-an-installation.md)
  (macOS, launchd); [0074](0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows.md)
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
  ([`systemd.go:711-737`](../internal/adapters/supervisor/systemd/systemd.go)).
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
  ([`manifest.go:1104`](../internal/domain/manifest.go)), each run inside an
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
  ([`systemd.go:711-737`](../internal/adapters/supervisor/systemd/systemd.go))
  is `After=network-online.target` plus the runtime's engine unit (`:714`),
  `Requires=` the engine, `ExecStart=… apply --startup` (`:722`),
  `Restart=on-failure` with `RestartPreventExitStatus=12` (`:727-729`), and
  `WantedBy=multi-user.target` (`:736`). The engine unit comes from the
  runtime's `EngineUnitNamer` (`settings.go:1650-1655`); Compose names
  `docker.service` ([`compose.go:146`](../internal/adapters/runtime/compose/compose.go)).
- **The unit set is a fixed list per product.** `UnitNames`
  ([`systemd.go:1346`](../internal/adapters/supervisor/systemd/systemd.go)) is
  thirteen names derived from the product, "deliberately the superset"
  (`:1338-1345`), and `ManagedUnitNames` returns it with no I/O (`:1412`).
  Removal walks it: the stale set in `writeUnits`
  ([`settings.go:1738-1760`](../internal/lifecycle/ops/settings.go)),
  `installation remove` ([`remove.go:540`](../internal/lifecycle/ops/remove.go))
  and a failed `init`'s compensation
  ([`init.go:1706`](../internal/lifecycle/ops/init.go)). A unit whose name
  comes from a release cannot be in a list that is a function of the product
  name.
- **Two readers treat every managed unit as morzer's own.**
  `UnitsManagerPaths` (`systemd.go:300-343`) reads every `Exec*=` command in
  those units, and their drop-ins, as a manager binary, for `self-update`'s
  warning (RFC 0046 row 13). A release's command in that list would read as
  another copy of morzer. `InstalledUnits` (`systemd.go:275-288`) answers
  whether the installation manages units at all
  ([`supervisor.go:66-74`](../internal/ports/supervisor.go)), and `writeUnits`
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
  ([`apply.go:162-164`](../internal/lifecycle/ops/apply.go)) and `update`
  ([`update.go:324-325`](../internal/lifecycle/ops/update.go)), and never at
  boot. `refreshUnits` (`settings.go:1692`) runs after a settings change,
  including a profile change (`settings.go:1290-1295`). **`rollback` rewrites
  no unit** ([`rollback.go:187-193`](../internal/lifecycle/ops/rollback.go)),
  and neither does `stop` ([`stop.go:113`](../internal/lifecycle/ops/stop.go)),
  nor a change of parameters alone, which skips `refreshUnits` unless a
  setting changed too
  ([`config_apply.go:291-297`](../internal/lifecycle/ops/config_apply.go)).
- **What the units are computed from.** `unitParams`
  (`settings.go:1564-1646`) takes the installation and nothing from the
  release. `init`, `init --repair`, `installation import`, the reconciliation
  and `doctor` all go through it, deliberately ("Through the same computation
  the reconciliation uses", `init.go:1674`).
- **User installations have no system boot to hook into.** For a user layout
  the supervisor writes the user's own units and drives `systemctl --user`
  ([`supervisor_linux.go:16-22`](../internal/cli/supervisor_linux.go)). Those
  units name no `network-online.target`, "which only the system manager has"
  (`systemd.go:1233-1236`), and the product's is `WantedBy=default.target`
  (`:736`). The user's manager starts at login or with lingering, after the
  host's network. **Every Quadlet installation is one:** `unitDir` refuses
  root, "and rootful Podman is not built"
  ([`quadlet.go:152-160`](../internal/adapters/runtime/quadlet/quadlet.go)).
  #545's "Quadlet runs on systemd too, so it gets the same units" does not
  hold.
- **Unit names already collide across installations.** A product name is
  `^[a-z][a-z0-9-]{0,62}$` ([`paths.go:21`](../internal/domain/paths.go)), so
  `foo-backup.service` is both `foo`'s backup unit and the boot job of an
  installation named `foo-backup` (RFC 0074 row 17). #545's
  `<product>-boot-<name>.service` adds more: step `backup` of `app` is
  `app-boot`'s backup unit, and step `x` of `app` is the boot job of
  `app-boot-x`. A name with a dot cannot be any installation's.
- **Secrets are not on disk at boot.** `RunDir` is "expected to be tmpfs.
  Cleared on reboot; decrypted secrets live here and nowhere else"
  ([`paths.go:50-54`](../internal/domain/paths.go)), and the render directory
  is inside it (`:255`). `apply --startup` renders them again.
- **Parameters are not secret, but not world-readable either.** They are in
  installation state "in the clear"
  ([`parameter.go:51`](../internal/domain/parameter.go)), and that file is
  written `0640` ([`state.go:110`](../internal/infra/state/state.go)). A
  unit's `Environment=` values are not: systemd documents that they "are
  exposed to unprivileged clients via D-Bus IPC" (`systemd.exec(5)`), so
  `systemctl show` reads them to any local user. An `EnvironmentFile=`
  appears there as its path alone.
- **The hook ABI assumes morzer is the parent.** A hook runs from the
  release's root with fd 3 as its result pipe
  ([`hooks.go:155-165`](../internal/adapters/hooks/hooks.go)), and
  `HookEnvVars` always sets `RESULT_FD=3`
  ([`ports/hooks.go:176`](../internal/ports/hooks.go)), plus `OPERATION_ID`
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

- [`reference/manifest.md`](../pages/docs/reference/manifest.md): a `boot`
  section after `preflight`, and its row in the top-level table.
- [`reference/hooks.md`](../pages/docs/reference/hooks.md): `boot` under
  Phases, `BOOT_STAGE` in the environment table, and an "A boot step"
  subsection beside "A preflight check" saying what is absent and why.
- [`authoring/hooks.md`](../pages/docs/authoring/hooks.md): writing a step.
  Idempotent; no network at `before-network`; no secrets; the timeout, which
  bounds the step and its `undo` each; its effect stays until reboot unless it
  has an `undo`; that a `before-services` step's `undo` runs at every
  shutdown, since morzer never removes its environment file while the unit
  is active, so it must be safe there, and a `before-network` step's never
  does; that the `undo` sees the environment file as it is at the stop; that
  an nft `output` chain does not stop DHCP or ARP; and the gap a
  `before-network` step cannot close (§9).
- [`explanation/platforms.md`](../pages/docs/explanation/platforms.md): steps
  are Linux and system scope only.
- [`operating/running-as-your-own-user.md`](../pages/docs/operating/running-as-your-own-user.md)
  and [`operating/running-on-podman.md`](../pages/docs/operating/running-on-podman.md):
  a release whose selection declares a step is refused there.
- [`operating/rolling-back.md`](../pages/docs/operating/rolling-back.md):
  rollback rewrites the step units.
- [`operating/taking-a-product-down.md`](../pages/docs/operating/taking-a-product-down.md):
  a stop skips steps at boot and runs their `undo` (decision 12).
- [`reference/commands.md`](../pages/docs/reference/commands.md): the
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
  logs/rfc-0075-s1.md (unlisted, 2026-12-05T03:28:00Z).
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
and the decisions it touched cite logs/rfc-0075-s1.md:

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

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `LOCKED` | **Where the key lives** (#545). **Lean:** a top-level `boot` list. The stage is the init system's, and the supervisor maps it, not the runtime. Under `runtimes.<name>` Compose and Quadlet would carry identical copies, and what a runtime block holds is files only the adapter reads (RFC 0023 decision 10): a step is read by the supervisor and the lifecycle layer. A host or runtime that cannot map steps is excluded by `platforms` and by scope (decisions 4, 27), wherever the key sits. Cost: a release for Linux and macOS narrows each step to `[linux]`. Was `OPEN`; ruled by the author 2026-12-05: the recorded lean. `LOCKED`: it is the key dotdash's release and the published JSON Schema carry, so moving it after P2 refuses every bundle that declares a step. |
| 2 | `ASSUMED` | **Whether a step also runs at `apply`** (#545). **Lean:** no, not in v1. A step is written for the moment its stage names. `before-network` assumes no interface is up, and dotdash's kill switch run on a live host before its tunnel is up cuts every connection that leaves by the default route, an operator's SSH session among them. The release's own service covers the running host, as dotdash's `killswitch` does. `InstallUnits` already starts only timers (`systemd.go:231-247`). If a release asks, the opening is an opt-in per step at `before-services`. Was `OPEN`; ruled by the author 2026-12-05: the recorded lean. |
| 3 | `ASSUMED` | **A per-step user other than root** (#545). **Lean:** no. What must run before the network or the services (modules, sysctl, nft, devices) needs root. A `User=` would have to resolve in `sysinit`, where only local accounts can be relied on. Work that does not need root belongs in a service. Reopened when a release asks. Was `OPEN`; ruled by the author 2026-12-05: the recorded lean. |
| 4 | `ASSUMED` | **User installations: every Quadlet one, and rootless Compose.** **Lean:** refused. `init`, `apply`, `update` and a profile change refuse a selection that would install a step, naming it. The user's manager has no `network-pre.target`, `network-online.target` or `sysinit.target` (`systemd.go:1233-1236`), starts after the host's network at login or with lingering, and runs as the user, while a step is written for root. Quadlet is never rootful (`quadlet.go:152-160`), so #545's "Quadlet gets the same units" does not hold. `before-services` as the user is the one mapping that exists, and it opens when a release asks. Was `OPEN`; ruled by the author 2026-12-05: the recorded lean. *(Refined by decisions 48 and 52.)* |
| 5 | `LOCKED` | **Unit names.** **Lean:** `<installation>.boot-<step>.service`. A dot cannot occur in an installation's name (`paths.go:21`), so no other installation's unit or step unit can carry the prefix `<installation>.boot-`, and listing by that prefix is exact. #545's `<product>-boot-<name>` collides (§3): `app`'s step `backup` is `app-boot`'s backup unit, and its step `x` is `app-boot-x`'s boot job. RFC 0074 row 17 makes the same choice for launchd labels. A dotted name also fails `ValidateProductName`, so the completion that reads unit files never offers one as an installation (`complete_products.go:103-105`). Was `OPEN`; ruled by the author 2026-12-05: the recorded lean. `LOCKED`: units on hosts carry the name and removal finds them by its prefix, so renaming after P3 leaves the old units behind on every host. |
| 6 | `ASSUMED` | **Order among several steps at one stage.** **Lean:** list order. Each unit is `After=` the previous step at its stage, with no `Requires=`, so a failure does not skip the next (decision 26). The vendor knows that modules come before the sysctl that needs them, and steps started in parallel would race on one table. Alternatives: no order, or explicit `after:` names, which is more vocabulary for the same thing. Was `OPEN`; ruled by the author 2026-12-05: the recorded lean, with spike S1's evidence. S1 confirmed it: the second step ran after the first failed and the third after the second timed out, and the network waited for the last. See logs/rfc-0075-s1.md (D-6, 2026-12-05T03:22:00Z). |
| 7 | `ASSUMED` | **Timeouts.** **Lean:** 30 s default and 2 min ceiling per step, and at most 5 min declared per stage, checked at load. These are preflight's numbers (`manifest.go:1247-1250`). A `before-network` step holds the whole host's network, and a hung one costs its timeout at every boot. Rendered as `TimeoutStartSec=`. A wait longer than the ceiling belongs in a service. Was `OPEN`; ruled by the author 2026-12-05: the recorded lean, with spike S1's evidence. S1 changed the rendering: `TimeoutStartSec=` and `TimeoutStopSec=`, both the step's timeout. Under `TimeoutStartSec=5` alone a step that ignored SIGTERM held the network 95 s on Ubuntu and 50 s on Fedora, the distributions' stop timeouts, and a slow `undo` adds the stop timeout again. A step's worst case is twice its timeout, and the 5 min per stage counts each step's timeout twice. P1 pins the signal a stop timeout sends, since Fedora aborts with a core dump where Ubuntu kills. See logs/rfc-0075-s1.md (D-7, 2026-12-05T03:16:00Z). *(Refined by decisions 40 and 41.)* |
| 8 | `ASSUMED` | **How the environment reaches the step.** **Lean:** `EnvironmentFile=` naming `VarDir/boot/<step>.env`, `0600`, written and removed with the unit, in place of #545's `Environment=` lines. systemd exposes a unit's `Environment=` to every local user (`systemd.exec(5)`), while the parameters sit in a `0640` file (`state.go:110`). A parameter change rewrites the file and leaves the unit alone; that change rewrites no unit today (`config_apply.go:291-297`), so it gains the call. A value holding a newline, `text` or `string`, waits on S1 (§10). Was `OPEN`; ruled by the author 2026-12-05: the recorded lean, with spike S1's evidence. S1 settled it: each value is written in double quotes with `\`, `"`, `$` and `` ` `` escaped, which round-tripped 22 of 22 awkward values on systemd 259 and 262 and carries a newline, so no `text` or `string` value is refused for holding one. A value holding NUL or invalid UTF-8 is refused when the file would be written, naming the parameter, since systemd refuses the whole file and the step does not start. The file is removed only after the stop (decision 13). Every name the ABI produces is a valid key (`paths.go:21`, `parameter.go:92`). See logs/rfc-0075-s1.md (D-8, 2026-12-05T03:20:00Z). *(Refined by decision 42.)* |
| 9 | `ASSUMED` | **What `doctor` reports.** **Lean:** `system.boot-steps`, a check of its own (§5.7). It fails while a `hold-services` step failed at this boot. It warns for a declared step's unit that is missing, disabled, or stale (compared byte for byte with what the applied release renders); for an orphan; for a `continue` step failed at this boot; and for a step not run since it was installed. Not folded into `system.units`, which only warns and whose remedy is the manager's units. Was `OPEN`; ruled by the author 2026-12-05: the recorded lean, with spike S1's evidence. S1 added a warning: for a `before-network` step on a host whose initrd brings up an interface (a network module in `lsinitrd -m`, or a link the initrd's network manager configured at this boot), naming §9 and the distribution's opt-out. A warning, not a failure, since a network root needs it. See logs/rfc-0075-s1.md (D-9, 2026-12-05T03:27:00Z). *(Refined by decisions 56 and 67.)* |
| 10 | `ASSUMED` | **A profile switch, mid-boot included.** **Lean:** the switch rewrites the step units after the state, as `refreshUnits` does (`settings.go:1290-1295`), and runs nothing. A step the new profile adds runs at the next boot, and `doctor` says so. One it drops is stopped and removed, which runs its `undo` if decision 13 gives it one. The lock does not order this against boot: the steps run before the boot job takes it, so a switch can land while one runs. Removing a step unit that is still activating therefore waits for the run to end, at most its timeout (decision 7), before the stop, so no step is killed part way. Every removal does the same (§5.8). The steps that ran at this boot ran under the old selection. Was `OPEN`; ruled by the author 2026-12-05: the recorded lean, with spike S1's evidence. S1 confirmed the wait is needed: stopping a step still activating killed it with SIGTERM within 57 ms and left it failed, while waiting for `ActiveState` to leave `activating` first gave a clean stop. The wait is at most twice the step's timeout, its start and its stop (decision 7). See logs/rfc-0075-s1.md (D-10, 2026-12-05T03:24:00Z). *(Refined by decision 47.)* |
| 11 | `ASSUMED` | **A rollback across releases that add or drop steps.** **Lean:** `rollback` reconciles the units after it succeeds, as `apply` and `update` do. Today it rewrites none (`rollback.go:187-193`). A failed update's compensation needs nothing, since units are written only after success (decision 34). Was `OPEN`; ruled by the author 2026-12-05: the recorded lean. |
| 12 | `ASSUMED` | **A step while the installation is kept down** (RFC 0040). **Lean:** while `morzer stop` holds the product down, its steps are skipped at boot. Every step unit carries `ConditionPathExists=!VarDir/boot/stopped`; `stop` writes that marker and stops the step units it finds active, which runs their `undo` (decision 13), and `start` removes it. A skipped unit is not failed (`systemd.unit(5)`). `stop` removes and rewrites no unit, and `start`'s reconciliation, as after every successful `start` (§5.5), rewrites a kept step unit in place, which `EnableNew` never re-enables (`systemd.go:222`), so an operator's `systemctl disable` survives a stop and a start (decision 33). A release kept down runs nothing, and a kill switch at boot with no tunnel after it leaves the host offline. RFC 0074 §5.9 has `morzer stop` open the machine on purpose. The boot job's stop record cannot be read by a unit that runs without morzer (decision 21), hence the marker. After `start`, the steps run again at the next boot, as a step an update adds does (decision 2). Cost: `stop` writes a file units read, beside its record in state. Alternatives: remove the units at `stop` and write them back at `start`, which re-enables a step the operator disabled (`EnableNew`); or run steps regardless, as host preparation. Was `OPEN`; ruled by the author 2026-12-05: the recorded lean, with spike S1's evidence. S1 confirmed it as written: the marker skipped the step at boot on both hosts and on a running one, and the skipped unit was inactive, not failed. See logs/rfc-0075-s1.md (D-12, 2026-12-05T03:25:00Z). *(Refined by decision 53.)* |
| 13 | `ASSUMED` | **Undoing a step when its unit goes.** **Lean:** an optional `undo` command per step, rendered as `ExecStopPost=`, not `ExecStop=`. `ExecStop=` runs only after a successful start; `ExecStopPost=` also runs after a start that failed or timed out, and gets `$SERVICE_RESULT` to tell the two apart (`systemd.service(5)`). So a step that changed half the host and failed is undone at once, and one that succeeded is undone when morzer stops its unit to remove it (`systemd.go:252-266`): a profile turned off, a rollback, a dropped step, a stop if decision 12 rules so, and `installation remove`. `systemctl restart`, the hold remedy, runs it before the step again. `RemoveUnits` ignores what the stop returns (`systemd.go:260`), so for a step unit it reads the unit's result after the stop and warns, naming the step and `journalctl -u <unit>`, when the `undo` failed; the unit still goes, and that effect lasts until reboot. What `ExecStopPost=` does at shutdown for a `DefaultDependencies=no` unit is measured by S1 before anything relies on it. Built in P5, after S1. Without it, the docs say a removed step's effect lasts until reboot. Was `OPEN`; ruled by the author 2026-12-05: the recorded lean, with spike S1's evidence. S1 measured it. The `undo` ran after a failed start (`SERVICE_RESULT=exit-code`) and a timed-out one (`timeout`), on a stop (`success`, or `signal` if still activating), and before the step on restart. A `before-services` step's `undo` ran at every shutdown that found its environment file, after the boot job and before the engine and the network stop; a `before-network` step's does not, and its effect lasts until the kernel halts (decision 38). The authoring docs say both, and that a `before-services` `undo` must be safe at every shutdown. systemd reads the environment file when it spawns the `undo` and skips the `undo` without it, so the file is removed only after the stop and a parameter change replaces it by rename (§5.8). The `undo` is bounded by `TimeoutStopSec=` (decision 7), as `systemd.service(5)` has it; S1 did not measure an `undo` past that bound, and P1's renderer is the first to emit it. A 20 s `undo` after a failed `before-network` start held the network 20 s. See logs/rfc-0075-s1.md (D-13, 2026-12-05T03:08:00Z to 03:14:00Z). *(Refined by decisions 41 and 57.)* |
| 14 | `ASSUMED` | **Version and schema bumps.** **Lean:** a `min_manager_version` floor, `BootMinManagerVersion`, naming the minor that ships P4, with no `api_version` change, as every key since `tasks` (`manifest.go:1208`, `:1257`). No installation-state bump, since units are listed by prefix rather than recorded (state stays at 27, `installation.go:147`). Fleet rows unchanged. The JSON Schema is regenerated by `tools/schemagen`. Was `OPEN`; ruled by the author 2026-12-05: the recorded lean. |
| 15 | `LOCKED` | **A fixed stage vocabulary that morzer maps.** A step names a stage, and the manifest carries no unit directive, target name or ordering of its own. This keeps the manifest independent of the init system, lets load check a step, and stops a release handing root an arbitrary unit. Reversing it would invalidate the validation (P2), the rendering (P1) and every release written against the vocabulary. A need outside it is a new value (decision 30), never a passthrough. |
| 16 | `LOCKED` | **Step units follow the applied state, and go with the installation.** Whatever changes the applied release or the selected profiles (§5.5) rewrites the set: what is declared is written, and what is not is removed. `installation remove` and a failed `init` remove them all. A unit left behind is the damage #545 exists to prevent. Reversing this reopens decisions 5 and 10–13. *(Refined by decision 51.)* |
| 17 | `LOCKED` | **A `before-network` step never blocks boot.** It is wanted, never required, by what follows. Its run is bounded by its timeout. `hold-services` is refused at that stage at load. A host that cannot reach the network cannot be reached to fix, which is worse than one that boots with a step missing. Reversing it would let a bad release cut remote hosts off. *(Refined by decision 39, after spike S1.)* |
| 18 | `LOCKED` | **morzer delivers no secret to a step.** It sets no `SECRETS_DIR`, delivers no `env` secret, and renders nothing for one. At boot `RunDir` is empty until `apply --startup` renders (`paths.go:50-54`). A step runs as root and could read what is on disk, so this is a statement about delivery, not capability. A step that needs a secret belongs in the release's services. Reversing it would move decryption ahead of the boot job, and reopen where and when plaintext exists on the host. |
| 19 | `ASSUMED` | **One unit per step:** `Type=oneshot`, `RemainAfterExit=yes`, enabled so it runs at boot, never started at install. `InstallUnits`' "oneshots must never be enabled" comment (`systemd.go:214-218`) is reworded in P1 to name the timers' services, which is what it means: the boot job is already an enabled oneshot. |
| 20 | `ASSUMED` | **The stage mappings in §5.2,** as #545 tabled them. `before-network` has the shape of Debian's `nftables.service`, plus `After=local-fs.target`. `before-services` takes the engine unit from the runtime (`settings.go:1650-1655`) and is `Before=` the boot job. *(Refined by decision 38, after spike S1.)* |
| 21 | `ASSUMED` | **The step's own command is the unit's `ExecStart=`,** with no morzer process at boot. A kill switch that waits on morzer reading its state would fail open on any state error (§5.9). |
| 22 | `ASSUMED` | **The command is a file of the verified release,** as a hook's is (`checkRelPath`), checked present and executable by `release verify`. `ExecStart=` and `WorkingDirectory=` name the applied release's own directory (`paths.go:282`), not `current`. The reconciliation after each converge moves them, and a prune never removes the applied release (`prune.go:158`). *(Refined by decision 43.)* |
| 23 | `ASSUMED` | **`hold-services` is enforced by morzer, not by `Requires=`** (§5.4). `apply --startup` reads the step's state and exits 12 naming it. An operator's or unattended `apply`, `start` or `update` refuses while the unit is failed. The remedies are `systemctl restart <unit>`, or `systemctl reset-failed <unit>` to go on without the step, so a broken step never blocks the update that fixes it; nothing unattended resets it. A unit that has not run is not failed. *(Refined by decisions 54, 59, 60, 61, 62, 63, 64 and 68.)* |
| 24 | `ASSUMED` | **The ABI at boot** (§5.3): `PHASE=boot`, `OPERATION_TYPE=boot` as `doctor` has its own (`ports/hooks.go:50`), and a new `BOOT_STAGE`. No `OPERATION_ID`, `PREVIOUS_VERSION`, `SECRETS_DIR`, `RESULT_FD` or runtime variables. Exit 2 is success (`SuccessExitStatus=2`). A step that writes to fd 3 gets `EBADF`, and the hooks reference says not to. |
| 25 | `ASSUMED` | **The entry's shape** (§5.1): a list of `name`, `stage`, `command`, `profiles`, `platforms`, `timeout`, `on_failure`, checked the way `checkPreflight` checks a check (`manifest.go:2365-2391`). |
| 26 | `ASSUMED` | **`on_failure: continue` is the default.** The unit's failure is in the journal, and later steps at the stage still run. |
| 27 | `ASSUMED` | **`profiles` and `platforms`.** `profiles` names declared profiles, and the step is installed when the selection holds any of them (RFC 0053); absent means always. `platforms` is a subset of the release's, absent meaning the release's own (`manifest.go:899-906`), and any value but `linux` in the effective set is refused at load. Its one accepted value today is `[linux]`: the key exists so a release made for several platforms says which a step is for, and so a supervisor that maps steps later widens it without a new key. *(Refined by decision 46.)* |
| 28 | `ASSUMED` | **`hold-services` only at `before-services`**, refused at load elsewhere. |
| 29 | `ASSUMED` | **An optional `ports.BootStepper` capability lists step units by prefix,** and `ManagedUnitNames` stays the static superset (§5.8). `UnitsManagerPaths` (RFC 0046 row 13) and `InstalledUnits` never read a release's command. The pattern is `CatchUp`'s and `EngineUnitNamer`'s. *(Refined by decision 55.)* |
| 30 | `ASSUMED` | **A stage added later is a new value with its own floor.** A manager that knows `boot` but not the value refuses it at load. |
| 31 | `ASSUMED` | **The launchd supervisor refuses a non-empty `BootSteps`**, failing closed, although load already keeps darwin out. |
| 32 | `ASSUMED` | **No systemd, or `init --install-units=false`:** no step units, as no others (`settings.go:1713-1724`). `apply` and `doctor` warn that the release's steps are not installed. The operator's choice stands (RFC 0030). |
| 33 | `ASSUMED` | **Enablement is the operator's** (RFC 0030 row 1). A reconciliation enables only a step unit it creates (`EnableNew`). `systemctl disable` sticks until `init --repair --install-units` (`EnableAll`), and `doctor` warns meanwhile. |
| 34 | `ASSUMED` | **A failed update has nothing to undo.** Units are reconciled only after an operation succeeds (`apply.go:162-164`, `update.go:324-325`). |
| 35 | `ASSUMED` | **Steps are shown before they land.** `release show` lists them. `release diff` and `update --dry-run` name a step added, dropped or changed, and the stage it runs at. |
| 36 | `ASSUMED` | **No order between installations.** Two installations' steps at one stage run in whatever order systemd picks. |
| 37 | `ASSUMED` | **No extra gate for unattended updates.** A release already runs root hooks unattended. A step it adds takes effect at the next boot and is named in the update's summary. |
| 38 | `ASSUMED` | **The stage mappings, as spike S1 measured them** (refines decision 20). `before-network` runs before the real root's network stack configures an interface. One the initrd configured is already up: Ubuntu 26.04's cloud images do this by default (dracut's `systemd-networkd` and `dyn-netconf` modules), as does any host booted with `rd.neednet` (§9). Where the real root brings the network up, the step finished before the first frame in all 33 boots, on systemd-networkd and NetworkManager. Its ordering is the start ordering of Debian's `nftables.service`, without that unit's `Conflicts=` and `Before=shutdown.target`: the step is not stopped at shutdown, so a kill switch stays until the kernel halts and its `undo` does not run there. Rendering those two would run the `undo` after the network manager stopped, with NetworkManager's address and route still up, so a kill switch would open the host for the last moments of every shutdown. The step's own `Wants=network-pre.target` is load-bearing: without it, and with the host's other wanters turned off, the target was never reached and 83 to 154 frames left while the step ran. `before-services` held as tabled, after the distributions' own Docker and before the boot job. Proposed by spike S1 2026-12-05; ruled by the author the same day: as leaned — see logs/rfc-0075-s1.md (D-20, 2026-12-05T03:00:00Z to 03:06:00Z). |
| 39 | `LOCKED` | **A `before-network` step's run and its `undo` are each bounded by its timeout** (refines decision 17). Rendered as both `TimeoutStartSec=` and `TimeoutStopSec=`, each the step's timeout (decision 7). Under `TimeoutStartSec=` alone a step that ignored SIGTERM held the network 95 s on Ubuntu and 50 s on Fedora, the distributions' stop timeouts, so decision 17's "its run is bounded by its timeout" did not hold for the unit §5.2 first rendered. Boot still never waits on a failed step beyond that bound: the step is wanted, never required, by what follows, and `hold-services` is refused at that stage at load. `LOCKED` for decision 17's reason: a host that cannot reach the network cannot be reached to fix. Proposed by spike S1 2026-12-05; ruled by the author the same day: as leaned — see logs/rfc-0075-s1.md (D-17, 2026-12-05T03:18:00Z). |
| 40 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the decision 7 entries at 2026-12-05T18:20:00Z and 18:33:30Z)* **Refines decision 7: each step unit renders `WatchdogSignal=SIGKILL` and no `TimeoutStopFailureMode=` line.** Fedora's `service.d` drop-in sets `TimeoutStopFailureMode=abort`, and a drop-in outranks the unit file, so a `terminate` line would be overridden where it matters. Under `abort` systemd sends `WatchdogSignal=` at the stop timeout, so the signal line is what ends the step with SIGKILL under every mode. Measured on Fedora 45 and Ubuntu 26.04. |
| 41 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the unlisted discovery entry at 2026-12-05T18:35:30Z and the decision 7 entry at 2026-12-06T12:09:20Z)* **Refines decisions 7 and 13: a step with an `undo` can take four times its timeout,** its start, the SIGTERM it ignores, its undo, and the undo's SIGTERM. The 5 min declared per stage counts a step with an undo four times and one without twice. Measured: four times under Ubuntu's `terminate` mode, three under Fedora's `abort`. |
| 42 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the decision 8 entries at 2026-12-05T18:23:00Z and 20:41:37Z)* **Refines decision 8: the environment file refuses a value holding a NUL, invalid UTF-8 or a Unicode noncharacter, and a key that is not a variable name, naming the variable.** systemd ignores an assignment holding a noncharacter and then refuses the whole file, so the step would fail to start; Go counts a noncharacter as valid UTF-8. A key holding a newline or `=` would write a second assignment. The quoting lives in `ports` beside `HookEnvVars`. |
| 43 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the unlisted entries at 2026-12-05T18:24:00Z and 20:41:37Z)* **Refines decision 22: how a step unit names its paths and arguments.** `WorkingDirectory=`, `EnvironmentFile=` and `ConditionPathExists=` take absolute paths with `%` doubled, and a path holding a control character is refused. `EnvironmentFile=` is a wildcard pattern, so an environment file path holding `*`, `?`, `[` or a backslash is refused. `command[0]` and `undo[0]` must be local to the release directory, and the joined path is refused where it holds a quote, a backslash or a control character. `unitArg` writes an empty argument as `""` and a lone `;` as `\;`, which `ExecStart=` would otherwise drop or treat as the end of the command. |
| 44 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the unlisted entry at 2026-12-05T18:25:00Z)* **The lifecycle decides every path a step unit names.** `ports.BootStep` carries the release directory and the environment file as absolute paths, and `UnitParams.BootStopMarker` the marker; the supervisor derives no path. A non-empty `BootSteps` with no marker is refused, since every step unit carries the condition (decision 12). The unit is the same for `continue` and `hold-services`, so the port carries no `on_failure` (decision 23). |
| 45 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the unlisted entry at 2026-12-06T11:24:00Z)* **§12's phases ship as two PRs: P2 and P3, then P4 and P5.** The refusal P2 carries until P3 never shipped, and a `hold-services` step was refused until the second PR set the floor (decision 14). The author asked for fewer review rounds, and §12's phasing carries no grade. |
| 46 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the unlisted entry at 2026-12-06T11:24:30Z)* **Refines decision 27: a step's `profiles` or `platforms` written empty is refused at load.** Empty, it would name no selection or platform the step runs on, or read as absent and mean all of them, the ambiguity `checkPlatforms` already refuses. |
| 47 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the decision 10 entry at 2026-12-06T11:25:30Z)* **Refines decision 10: a removal waits at most twice the 2 min ceiling** for a step unit still activating, since the release that declared a removed step is no longer read. The unit's own timeout ends the run first. |
| 48 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the decision 4 entry at 2026-12-06T11:26:30Z)* **Refines decision 4: `rollback` is refused too,** in a user installation, to a release whose selection declares a step: the refusal sits in the validate step every apply, update and rollback runs before anything starts. |
| 49 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the unlisted entry at 2026-12-06T11:28:30Z)* **`unitParams` stays the installation's computation; `bootUnitParams` adds the applied release's steps** for the callers that write or remove units, and for doctor's `system.boot-steps`. `system.units` and launchd's catch-up never read a step unit, and computing the steps reads the applied release, which can fail. |
| 50 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the unlisted entry at 2026-12-06T11:29:00Z)* **A reconciliation removes every environment file in `VarDir/boot` no declared step wants,** after the units, so a crash between removing a unit and its file leaves nothing for good. |
| 51 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the unlisted discovery entry at 2026-12-06T12:00:00Z)* **Refines decision 16: a reconciliation that cannot read the applied release fails before it removes a unit,** so a damaged release keeps the step units it had, and the settings change that ran the reconciliation reports it. The exception is a machine that manages no units: it wants no step unit whatever the release declares, so every one is removed without reading the release (decision 32). |
| 52 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the decision 4 entry at 2026-12-06T12:46:40Z)* **Refines decision 4: a user's own manager has no order against the host's network,** where the row said it starts after the network at login or with lingering. On systemd 262, `user@.service` is not ordered after `systemd-user-sessions`, the unit ordered after `network.target`. The refusal stands on the row's other reasons. |
| 53 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the decision 12 entry at 2026-12-06T13:10:45Z)* **Refines decision 12: `stop` writes the step units with the marker first, as every reconciliation does.** Since RFC 0040 decision 20 (#601) a successful `stop` rewrites the units, so an installation stopped before its step units were first written gets them at the stop. |
| 54 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the decision 23 entry at 2026-12-06T12:09:05Z)* **Refines decision 23: the operator's refusal is a precondition, exit 3,** as every other blocker of an operation is. The boot job's exit 12 is what `RestartPreventExitStatus=12` stops looping on. An update checks the running release's `hold-services` steps, since the failed unit on disk is that release's, and a step the update adds has not run. |
| 55 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the unlisted entry at 2026-12-06T12:09:10Z)* **Refines decision 29: `ports.BootStepper` also reads one step unit's file, `BootStepUnit`,** for doctor's byte-for-byte comparison with what the applied release renders. Nothing else calls it. |
| 56 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the decision 9 entry at 2026-12-06T12:09:15Z)* **Refines decision 9: the initrd warning reads a network module in `lsinitrd -m`, or `rd.neednet=1` or an `ip=` other than `off` or `none` on the kernel command line.** Nothing after the switch root records which link the initrd configured. Neither found, or neither readable, warns nothing, since the warning is advice. |
| 57 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the decision 13 entry at 2026-12-06T12:27:50Z)* **Refines decision 13: a step unit active before the manager stops it and failed after is an undo that failed,** which removal and `stop` report, after waiting for an activating one to finish. A unit already failed at its start ran its undo then. |
| 58 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the unlisted discovery entry at 2026-12-06T12:27:55Z)* **A step unit removed while it is failed stays failed until `reset-failed`,** which the hold's remedy names. Declared again in the same boot, such a step reads as failed though it has not run since. `RemoveUnits` does not reset a failed unit, and changing that for every unit is outside this RFC. *(Refined by decision 65.)* |
| 59 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the unlisted discovery entry at 2026-12-06T12:28:00Z)* **Refines decision 23: a `hold-services` step whose undo failed on `stop` holds `start` until it is restarted or reset.** Its effect may still be in force, which is what the hold guards; `stop`'s warning says the undo failed. |
| 60 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the decision 23 spec-gap entry at 2026-12-06T12:51:40Z)* **Refines decision 23: `rollback` is refused while a `hold-services` step has failed, as `update` is, on the running release's step.** A rollback re-applies the previous release and starts its services, so leaving it out let an operator bring them up past the hold. Built with this row. Ruled by the author 2026-12-06. |
| 61 | `ASSUMED` | *(2026-12-06, from the build; see `logs/rfc-0075.md`, the decision 23 spec-gap entry at 2026-12-06T12:51:40Z)* **Refines decision 23: `restart` is refused while a `hold-services` step has failed, as `update` is.** Re-creating a named service starts it, so a restart would bring a service up past the hold. Built with this row. Ruled by the author 2026-12-06. |
| 62 | `ASSUMED` | *(2026-12-06, from the review of #609; see `logs/rfc-0075.md`, the decision 23 discovery entry at 2026-12-06T15:40:00Z)* **Refines decision 23: the hold check does not refuse a selection the running release does not declare; it checks every hold step on this platform.** An import with `--force` records profiles unchecked, and a rollback is the way back to a release that declares them, so a check that refused the selection blocked the recovery. Every step holds no less than the selection would. |
| 63 | `ASSUMED` | *(2026-12-06, from the review of #609; see `logs/rfc-0075.md`, the decision 23 discovery entry at 2026-12-06T15:41:00Z)* **Refines decision 23: a hold step still running, activating or deactivating, holds the services until it has finished,** refused as a precondition naming its unit. A step an operator restarted may yet fail, and an operation started meanwhile would otherwise bring the services up first. |
| 64 | `ASSUMED` | *(2026-12-06, from #611's acceptance run; see `logs/rfc-0075.md`, the decision 23 discovery entry at 2026-12-06T18:20:00Z)* **Refines decision 23: at boot, a hold takes down what the engine already started.** The engine starts a service it restarts on its own, as it does one with `restart: unless-stopped`, before the step runs, and nothing stops the project at shutdown, so the database was up through the hold on both hosts. When the boot job refuses for a failed hold step, it stops the installation's services as `stop` does (`Runtime.Stop`, never `Down`), records no stop and journals nothing, then exits 12. A take-down that fails still exits 12, naming the hold and the failure. A dry run and an operator's refusal take nothing down. Such a service runs from the engine's start until the boot job stops it. *(Refined by decision 69.)* |
| 65 | `ASSUMED` | *(2026-12-06, from #611's acceptance run; see `logs/rfc-0075.md`, the decision 58 discovery entry at 2026-12-06T18:20:30Z)* **Refines decision 58: `RemoveUnits` resets the failed state of every unit it removes,** after its stop and disable, so a removal leaves nothing loaded, and a step declared again in the same boot reads as not run. Every removal, step units and the manager's own, goes through it; the Quadlet runtime already resets its own units after it removes them. *(Refined by decision 70.)* |
| 66 | `ASSUMED` | *(2026-12-06, from #611's acceptance run; see `logs/rfc-0075.md`, the unlisted discovery entry at 2026-12-06T18:21:00Z)* **morzer writes no network configuration for a step.** systemd-networkd deletes routing policy rules it did not configure when it starts (`ManageForeignRoutingPolicyRules=yes`, its default), which removed a `before-network` step's `ip rule`s on Ubuntu; NetworkManager left them on Fedora. The authoring docs name the drop-in that keeps them. Network policy stays the release's (§4). |
| 67 | `ASSUMED` | *(2026-12-06, from #611's acceptance run; see `logs/rfc-0075.md`, the decision 9 discovery entry at 2026-12-06T18:21:30Z)* **Refines decision 9: the initrd remedy keeps the distribution's image generic:** on Ubuntu, the no-network link, then `dracut -f --no-hostonly`. A plain `dracut -f` rebuilt Ubuntu's generic 72 MB initrd as a 28 MB host-only one without lvm, crypt, mdraid, multipath or iscsi, since Ubuntu's `hostonly="no"` lives in a configuration file it does not link. |
| 68 | `ASSUMED` | *(2026-12-06, from #611's acceptance run; see `logs/rfc-0075.md`, the decision 23 discovery entry at 2026-12-06T18:22:00Z)* **Refines decision 23: the hold's remedies end with `systemctl restart <installation>.service`,** which runs `apply --startup` again, brings the services up and clears the boot job's status-12 failure, where `morzer apply` left it failed. Not named while the installation is stopped, where the boot job leaves it down. |
| 69 | `ASSUMED` | *(2026-12-06, from #614's review; see `logs/rfc-0075.md`, the decision 64 departure at 2026-12-06T20:57:00Z)* **Refines decision 64: the hold's take-down is made under the deployment lock, after the hold is asked again there.** Asked before the lock, a take-down could stop services that an operator who reset the step and ran `morzer apply` meanwhile had brought up. A hold released while the boot job waited takes nothing down, and the boot job goes on to bring the services up. |
| 70 | `ASSUMED` | *(2026-12-06, from #614's review; see `logs/rfc-0075.md`, the decision 65 departure at 2026-12-06T20:57:30Z)* **Refines decision 65: a reset systemd refuses for a unit that stays failed is reported,** once every unit's file is gone and systemd has reloaded, so the refusal never keeps another unit on disk. A refusal for a unit that is not failed, the one systemctl gives for a unit never loaded, is not. `installation remove` removes the step units whatever the manager's own units returned. |

## 12. Phasing

Each phase is one PR.

- **S1 — the spike.** Done: its findings are in logs/rfc-0075-s1.md and folded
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
