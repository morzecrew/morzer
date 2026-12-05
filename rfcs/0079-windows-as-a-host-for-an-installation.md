# RFC 0079 — Windows as a host for an installation

- **Status:** 📝 Draft — design ruled, **not scheduled**. Proposed
  2026-12-05 for #534 and ruled by the author the same day: decisions 1 and
  3–14, each its lean. Decision 2 is `LOCKED`. Rows from 24 on were proposed
  by review of #554 and ruled as leaned. Nothing is built. Spikes S1–S5
  (§10) run on a Windows runner before P1. A Windows machine runs a release only once RFC
  0074's P5, the SCM adapter, is built on top of this.
- **Scope:** Makes Windows a host morzer runs on, as RFC 0055 did for macOS:
  a windows/amd64 build, its archive and installer, and `self-update`; a
  layout under ProgramData; the host primitives the code takes from POSIX
  today (locks, a process's start time, atomic replace, modes and owners,
  process groups); secrets on an NTFS disk under BitLocker; hooks; Task
  Scheduler as the supervisor, with the boot job; `doctor`'s host checks; the
  `windows` platform value; and CI. There are no containers on Windows, so
  the only runtime there is RFC 0074's `scm`. **Contract changes:** `windows`
  in `requirements.platforms` and `runtimes.<r>.platforms`, behind a
  `min_manager_version` floor; a `platforms` key on the manifest entries that
  run under the hook ABI (decision 6); a zip archive for Windows in each
  release. **Out of scope:** the SCM adapter and its runner, which are RFC
  0074's P5; Docker Desktop and WSL2, which are a Linux VM; windows/arm64 for
  now; a user (non-elevated) installation; boot steps (RFC 0074 decision 18);
  and a Windows hook form, until a release needs one.
- **Related:** [`.goreleaser.yaml`](../.goreleaser.yaml);
  [`install.sh`](../install.sh);
  [`internal/domain/paths.go`](../internal/domain/paths.go) (`DefaultPaths`,
  `PathsUnder`, `Root`, `ManagedDirs`);
  [`internal/infra/lock/lock.go`](../internal/infra/lock/lock.go);
  [`internal/infra/atomicfs/atomicfs.go`](../internal/infra/atomicfs/atomicfs.go)
  (`WriteFile`, `ReplaceableByNonRoot`, `CheckMode`);
  [`internal/infra/exec/exec.go`](../internal/infra/exec/exec.go)
  (`signalGroup`, `PassthroughEnv`);
  [`internal/adapters/hooks/hooks.go`](../internal/adapters/hooks/hooks.go);
  [`internal/adapters/secrets/sopsage/sopsage.go`](../internal/adapters/secrets/sopsage/sopsage.go);
  [`internal/ports/supervisor.go`](../internal/ports/supervisor.go);
  [`internal/adapters/supervisor/launchd/launchd.go`](../internal/adapters/supervisor/launchd/launchd.go);
  [`internal/lifecycle/ops/self_update.go`](../internal/lifecycle/ops/self_update.go);
  [`internal/lifecycle/ops/doctor.go`](../internal/lifecycle/ops/doctor.go);
  [`internal/cli/root.go`](../internal/cli/root.go) and the per-OS files
  beside it; [`internal/domain/manifest.go`](../internal/domain/manifest.go)
  (`KnownPlatforms`); [`.github/workflows/ci.yml`](../.github/workflows/ci.yml);
  [0023](0023-runtimes-beyond-compose.md) (runtimes, row 50);
  [0032](0032-secrets-a-non-root-container-can-read.md) (secret `owner`);
  [0046](0046-updating-the-manager-itself.md) (`self-update`);
  [0055](0055-macos-as-a-host-for-an-installation.md) (macOS as a host, the
  model for this RFC);
  [0074](0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows.md)
  (the native runtime, whose P4 this is, and decisions 2, 10, 11, 12 and 18);
  [0075](0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot.md)
  (boot steps, Linux only). RFC 0080, platform and runtime values (#528,
  proposed in #553), whose `platforms` entry shape decision 6 reuses. Issues: #534, #535;
  morzecrew/platform-images#223; morzecrew/dotdash#457.
- **Discussion:** #534, and the PR that proposes this RFC.

---

## 1. Summary

morzer builds for windows/amd64. An administrator installs it from an
elevated PowerShell, which verifies the zip, puts `morzer.exe` under Program
Files, and creates the manager's tree under `%ProgramData%\morzer` with a
DACL that only SYSTEM and Administrators can write. The tree has the shape
the Linux layout has under a root (`etc`, `var\lib`, `run`, `opt`), so
the code that derives the machine's root and finds its installations works
unchanged.

The POSIX primitives get Windows forms: `LockFileEx` for locks,
`GetProcessTimes` for a process's start time, ACL templates in place of
modes and owners, and a Job Object in place of a process group. Rendered
secrets sit in `run` on an NTFS disk that `doctor` and `init` require to be
under BitLocker, readable by SYSTEM, Administrators and the services each
secret names. Task Scheduler runs the boot job and the schedules as
SYSTEM. `self-update` moves the running binary aside, since Windows will not
replace a running executable in place.

There are no containers: an installation on Windows uses RFC 0074's `scm`
runtime, and a release says `windows` in `requirements.platforms`. Hooks are
refused where they would run on Windows in v1, and a release narrows them to
its other platforms. Each `doctor` host check gets a Windows answer or says
it does not apply.

## 2. Motivation

- **RFC 0074's SCM adapter needs a host to run on.** morzer does not build for
  Windows, and the host part is larger than the adapter (#534; RFC 0074
  decision 2). RFC 0055 made macOS a host separately from any runtime, and
  Windows needs the same work first.
- **The reference case is waiting on it.** morzecrew/dotdash#457 runs the
  client natively under SCM, with Xray from a windows/amd64 payload
  (platform-images#223) and a kill switch holding WFP filters. Both are on
  hold until this and RFC 0074's P5.
- **WSL2 and Docker Desktop are a Linux VM again** (#534). A service there
  sees the VM's network, devices and files, not Windows'. A TUN there routes
  the VM, as RFC 0055 §9 found for a `[linux]` profile under WSL2.
- **The code takes POSIX as given in ten production packages.** A
  `GOOS=windows` build stops at three of them, because a failing package's
  dependants are never type-checked. Type-checking every package past that
  finds 93 errors in ten production packages (§3).

## 3. Current state

Measured on `main` at `06d5d432`, 2026-12-05. The type-check counts come from
`go/types` over `go list -e -deps` with `GOOS=windows`, since `go build`
reports only the first failing packages.

- **No Windows build, and no `_windows.go` file.** `.goreleaser.yaml` builds
  linux amd64 and arm64 (`:26-27`), and darwin arm64 only when
  `MORZER_DARWIN=true` (`:44-48`). Archives are `tar.zst` (`:50-60`). The
  per-OS files are `_linux.go` and `_darwin.go` in `internal/cli`,
  `internal/infra/atomicfs`, `internal/infra/lock` and
  `internal/lifecycle/preflight`, and `paths_darwin.go` beside
  `paths_default.go` (`//go:build !darwin`) in `internal/domain`, the one
  file whose default a Windows build would pick up. `golang.org/x/sys`
  v0.50.0 is required (`go.mod:30`), and nothing imports its `windows`
  packages.
- **What a Windows build trips on.** Production code has 93 errors in ten
  packages. With tests, there are 131 in fifteen directories:
  - `internal/infra/atomicfs` (36): `syscall.Statfs`, the `unix.Openat`
    no-follow descent with `O_DIRECTORY|O_NOFOLLOW` (`atomicfs.go:367-375`,
    `copy.go:268-340`), `syscall.Stat_t` for owners (`atomicfs.go:525`,
    `give.go:87`), and the per-OS `aclOf` and `availableBytes`;
  - `internal/cli` (27): every per-OS hook of the composition root
    (`engineRunner`, `hostRuntimes`, `engineUser`, `diskEncryption`,
    `runDirWriters`, `newSupervisor`, `userTree`, `root.go:1049-1172`,
    `:1436-1572`), termios for secret prompts (`secret.go:705-719`), and
    `SIGTSTP` (`shell.go:116`);
  - `internal/infra/lock` (11): `syscall.Flock` (`lock.go:140`, `:160`,
    `:176`), `pidStart`, and `syscall.Kill` (`:327`);
  - `internal/infra/exec` (3) and `internal/adapters/runtime/compose` (5):
    `Setpgid` and `Kill(-pgid)` (`exec.go:224-238`, `:398`;
    `compose/stream.go:123-190`);
  - `internal/lifecycle/preflight` (4), `internal/lifecycle/ops` (4),
    `internal/adapters/verify/minisign` (`O_NOFOLLOW`, `minisign.go:216`),
    `internal/adapters/dirservice` and `test/contract` (`Stat_t`).
- **The layout is POSIX roots, and a root prefix already exists.**
  `DefaultPaths` is `/etc/<p>`, `/var/lib/<p>`, `<runRoot>/<p>` and
  `/opt/<p>` ([`paths.go:58-68`](../internal/domain/paths.go)). `PathsUnder`
  puts the same layout under a prefix (`:73-80`), `Root()` trims
  `filepath.Join("/etc", product)` off `EtcDir` (`:120-127`), and
  `DiscoverProducts` lists `<root>/etc`
  ([`list.go:364-365`](../internal/lifecycle/ops/list.go)). `RunDir` is
  "ephemeral and expected to be tmpfs" (`paths.go:50-53`); on a Mac it is
  `/var/run`, on disk (`paths_darwin.go:5`). `current` and `previous` are
  symlinks swapped by `ReplaceSymlink` (`atomicfs.go:468-487`).
  `ManagedDirs` gives each directory a POSIX mode, `0700`, `0750` or `0755`
  (`paths.go:291-315`).
- **Locks are `flock` plus an owner record.** `tryFlock` takes
  `LOCK_EX|LOCK_NB` on a `0640` file that is never removed
  ([`lock.go:135-148`](../internal/infra/lock/lock.go)), and `Directory`
  flocks a directory, which `self-update` uses on the binary's
  (`:155-167`). Whether an owner is alive is a report, not the exclusion:
  `kill(pid, 0)`, and a start time that contradicts the record (`:320-360`).
  The start time is `/proc/<pid>/stat` field 22 on Linux and
  `kern.proc.pid` on a Mac (`pidstart_*.go`).
- **Atomic writes rename over the target.** `WriteFile` writes a temporary
  file in the same directory, sets its mode, syncs, renames it over the
  target, and syncs the directory, ignoring a failure there
  ([`atomicfs.go:33-122`](../internal/infra/atomicfs/atomicfs.go)).
  `SwapDirs`, used once to place a release (`init.go:1309-1311`), is
  `renameat2(RENAME_EXCHANGE)` on Linux and `renamex_np(RENAME_SWAP)` on a
  Mac (`swap_*.go`). NTFS has no atomic exchange.
- **"Replaceable by another user" is a POSIX walk.** `ReplaceableByNonRoot`
  walks from `/`, splitting on `/`, and fails an entry owned by neither root
  nor the trusted uid, or group- or world-writable and not sticky
  (`atomicfs.go:558-670`). On a Mac it also parses the ACL
  (`acl_darwin.go:20-49`); on Linux the ACL step is a no-op. It guards the
  binary every unit runs (`settings.go:1528-1548`, and `doctor`'s fatal
  `manager.binary`, `manager_version.go:130-140`).
- **Modes carry the secrets' privacy.** The age identity, rendered secrets
  and the signing key are `0400`, inside `0700` directories (`sopsage.go:558`,
  `:603-617`, `recipients.go:448`, `minisign.go:25`). State is `0640`
  (`state.go:110`). `doctor` and `apply` check the `0400`
  (`doctor.go:614`, `apply.go:474`).
- **A subprocess is a process group.** The runner sets `Setpgid`, signals
  the group with `SIGTERM` on cancel, escalates to `SIGKILL` after a grace
  period, and sweeps the group after `Wait` (`exec.go:220-307`, `:398`).
  `PassthroughEnv` is POSIX, XDG, Docker and proxy names (`exec.go:554-566`),
  with no `SystemRoot`, `PATHEXT` or `USERPROFILE`.
- **The hook ABI is POSIX.** A hook is refused without the executable bit
  ([`hooks.go:119-123`](../internal/adapters/hooks/hooks.go)). Its result
  pipe is fd 3 (`hooks.go:130-164`, `ports/hooks.go:213-218`), and it runs in
  the runner's process group. Every hook in the test bundles starts with
  `#!/bin/sh`.
- **Root is read from the euid, in a few places.** There is no central
  guard. The system layout is `euid == 0` (`layout_linux.go:19`), launchd's
  `Available()` is `isRoot` (`launchd.go:111`, `:133`), and permission
  errors carry a `sudo` hint, since the manager never escalates itself
  (`self_update.go:223-226`).
- **sops is a subprocess, age a library.** `sops` is resolved on `PATH`, and
  given the identity through `SOPS_AGE_KEY_FILE`
  ([`sopsage.go:1-14`](../internal/adapters/secrets/sopsage/sopsage.go),
  `:138`, `:169-175`). age is `filippo.io/age` (`go.mod:6`). RFC 0032's
  `owner` is a numeric `uid[:gid]` (`scalars.go:228-266`), applied with
  `Chown` in `WriteFileInAs` (`atomicfs.go:178-226`). On a Mac, rendered
  secrets go to Docker Desktop's user, and `doctor`'s `secrets.owner` warns
  that `owner` is not enforced (`doctor.go:1168-1194`; RFC 0055 decision 17).
- **Disk encryption is checked on a Mac only.** `fdesetup status`
  ([`filevault.go:16-42`](../internal/adapters/filevault/filevault.go)) feeds
  `doctor`'s `secrets.disk-encryption` (`doctor.go:1196-1230`), a render gate
  (`ops.go:330-350`) and an `init` gate, which `--allow-unencrypted-disk`
  records as `secrets.allow_unencrypted_disk` (`init.go:727-737`). On Linux
  `diskEncryption` is nil, and `secrets.ephemeral-storage` warns when the
  render directory is not tmpfs (`doctor.go:1018-1065`).
- **The supervisor is systemd or launchd, chosen at compile time.** The port
  installs, removes, enables and reports units, and validates schedules
  ([`supervisor.go:13-94`](../internal/ports/supervisor.go)), with an
  optional `CatchUp`. Its jobs are the boot job (`apply --startup`) and the
  backup, update, fleet, sync, doctor and metrics schedules
  ([`systemd.go:686-1026`](../internal/adapters/supervisor/systemd/systemd.go);
  [`launchd.go:137-260`](../internal/adapters/supervisor/launchd/launchd.go)).
  launchd translates systemd's calendar expressions, and catches up missed
  runs at boot from stamp files (`launchd.go:775-779`, `catchup.go:1-30`).
- **`self-update` renames over the running binary.** It refuses any platform
  but linux/amd64, linux/arm64 and darwin/arm64
  ([`self_update.go:82-86`](../internal/lifecycle/ops/self_update.go)),
  stages beside the binary, takes the directory lock and every
  installation's locks, and renames the staged file over `ManagerPath`
  (`:257-264`). The archive is `_<GOOS>_<GOARCH>.tar.zst`, holding a file
  named `morzer` ([`signed.go:77`](../internal/adapters/managerfeed/signed/signed.go),
  `:155-162`).
- **The installer is POSIX sh.** `install.sh` accepts Linux and Darwin
  (`:161-168`), needs `sha256sum` or `shasum` and `zstd`, and never runs
  sudo itself (`:14`). A docs-check test already has a fixture with a
  `morzer_windows.zip` archive ([`release_test.go:115-123`](../tools/docscheck/release_test.go)).
- **The host's checks.** `system.os` reads `/etc/os-release`,
  `system.memory` sysinfo or sysctl, `storage.disk` and `storage.free-space`
  statfs, and `storage.directories` compares modes with `ManagedDirs`
  ([`preflight.go`](../internal/lifecycle/preflight/preflight.go)). Others
  are Linux's or Docker's: `system.linger`, `runtime.cli`,
  `runtime.file-sharing`.
- **Windows is not a platform.** `KnownPlatforms` is `linux` and `darwin`,
  and "Windows has none until a design gives it one"
  (`manifest.go:866-868`). A test asserts `windows` is refused
  (`platforms_test.go:117-118`). `compose.New` is wired as the incumbent
  runtime on every host (`root.go:1060`).
- **CI runs one Mac lane.** Every job is `ubuntu-latest` but `macos`, which
  runs the host packages' tests (`ci.yml:234-262`). `just darwin-check`
  cross-builds and vets darwin (`justfile:191-199`), and the darwin archive
  is published only with an acceptance record made on a real Mac
  (`release.yaml:82-95`).

## 4. Goals / Non-goals

**Goals**

- An administrator installs morzer on Windows 10 or 11, or Windows Server,
  from an elevated PowerShell, and `doctor` passes on a host with BitLocker.
- With RFC 0074's P5, a release declaring `scm` installs, applies, updates,
  rolls back, stops, starts and is checked by `doctor`, with the journal and
  fleet facts it has elsewhere, and survives a reboot.
- No path on the way to a binary, a state file or a secret is writable by a
  user who is not an administrator.
- Linux and macOS behave exactly as before.

**Non-goals**

- **Containers on Windows.** No Compose or Quadlet adapter is wired there
  (decision 15).
- **A user installation.** The manager is elevated, as it is root on a Mac
  (RFC 0055 decision 13).
- **windows/arm64,** until a payload and a runner exist for it
  (platform-images#223 says the same of Wintun).
- **A Windows hook form** in v1 (decision 6).

## 5. Design

### 5.1 Build, archive and installer

- **A windows/amd64 build** with `CGO_ENABLED=0`, using `golang.org/x/sys/windows`
  from the module already required. Its archive is a zip holding
  `morzer.exe`, since a stock Windows has PowerShell's `Expand-Archive` and
  no zstd (decision 9). It is published only with an acceptance record from a
  real Windows machine, as darwin's is (decision 21).
- **`install.ps1`**, run from an elevated PowerShell, does what `install.sh`
  does: it downloads the archive and `SHA256SUMS`, checks the hash with
  `Get-FileHash`, checks the minisign signature when `minisign` is present,
  and installs to `%ProgramFiles%\morzer\morzer.exe`. Without `minisign` it
  warns, and `-RequireSignature` refuses, as `install.sh` does
  (`install.sh:396-450`, `:510-526`). A checksum from the same place as the
  zip proves only that the download is whole, so the docs recommend
  `-RequireSignature`, as they do for `install.sh`. PowerShell has no
  built-in Ed25519 to check the signature itself. `self-update` checks the
  feed's signature in the binary either way. Before anything else
  it creates `%ProgramData%\morzer` with the protected DACL of decision 2. It
  refuses without elevation. It never installs sops; the docs name the
  Windows build to put beside `morzer.exe`, as the Mac docs do.
- **`self-update`** (decision 8): the staged binary is written beside the
  running one, the running one is renamed to `morzer.exe.old`, and the staged
  one is renamed into its place. Windows lets a running executable be
  renamed, but not replaced or deleted. If the second rename fails, the
  first is undone before `self-update` returns, so the old binary keeps its
  path; if the undo fails too, `self-update` says so and names both remedies
  (decision 26). Power lost between the two leaves no `morzer.exe`, and no task can
  start a manager to repair it, so re-running `install.ps1` does; S1
  measures the window. The next start removes `morzer.exe.old`. The platform guard gains `windows/amd64`, and the feed
  learns the zip and `morzer.exe`.

### 5.2 Layout

The machine's root is `%ProgramData%\morzer`, and an installation's layout
is `PathsUnder(root, product)` (decision 1):

| | Linux | Windows |
| --- | --- | --- |
| `EtcDir` | `/etc/<p>` | `C:\ProgramData\morzer\etc\<p>` |
| `VarDir` | `/var/lib/<p>` | `C:\ProgramData\morzer\var\lib\<p>` |
| `RunDir` | `/run/<p>`, tmpfs | `C:\ProgramData\morzer\run\<p>`, on disk |
| `OptDir` | `/opt/<p>` | `C:\ProgramData\morzer\opt\<p>` |
| the binary | `/usr/local/bin/morzer` | `C:\Program Files\morzer\morzer.exe` |

`Root()` and `DiscoverProducts` work unchanged, since the shape under the
root is the same. A `paths_windows.go` sets the root from `%ProgramData%`.
`RunDir` is on disk, as on a Mac. Unlike a Mac's `/var/run`, nothing clears
it at boot, so rendered secrets rest there between boots, under BitLocker
and the DACL. The boot job renders over them, as it does elsewhere
(decision 17). `current` and `previous` stay symbolic links, which
Administrators and SYSTEM can create (decision 13).

### 5.3 Who can write: the tree's DACL and the replaceability check

- **The tree is protected first** (decision 2). `C:\ProgramData` lets any
  user create a folder and own it, and an inherited ACL would hand
  `%ProgramData%\morzer` to whoever made it first. So the installer, and
  `init` when the tree is absent, create it with inheritance off and a DACL
  granting full control to SYSTEM and Administrators alone. A tree that
  exists with any other writer is refused, never repaired in place, since
  whoever could write it may have left something.
- **Modes become three ACL templates** (decision 3), so every `0400`, `0600`,
  `0640`, `0700`, `0750` and `0755` keeps one meaning:

  | POSIX | Windows DACL |
  | --- | --- |
  | `0700`, `0600`, `0400` | SYSTEM and Administrators |
  | `0750`, `0640` | the above, and read for the installation's service accounts |
  | `0755`, `0644` | the above, and read and execute for Users |

  `ManagedDirs` keeps its modes as the source, `CheckMode` compares a
  path's DACL with the template its mode names, and `storage.directories`
  reports a difference as it reports a mode today.
- **`ReplaceableByNonRoot` gets a Windows walk.** From the volume root to the
  file, an entry fails when its owner is none of SYSTEM, Administrators and
  TrustedInstaller, or when its DACL grants write, delete, `WRITE_DAC` or
  `WRITE_OWNER` to anyone else, including `CREATOR OWNER` on a directory.
  A reparse point is followed as a symlink is, within the same bound. It
  guards `morzer.exe` before a task is written to run it, as it guards the
  binary a unit runs.
- **No-follow opens** become `FILE_FLAG_OPEN_REPARSE_POINT` with a check that
  the handle is not a reparse point, where the POSIX code uses `O_NOFOLLOW`
  (`copy.go`, `mkdirExactNoFollow`, `minisign.go:216`).
- **Release extraction** gains RFC 0074 §5.3's Windows refusals: reparse
  points, reserved device names (`CON`, `NUL`, `COM1`…), alternate data
  streams (a `:` in a name) and names that collide under case folding
  (decision 23).

### 5.4 Host primitives

- **Locks** (decision 12): `LockFileEx` with `LOCKFILE_EXCLUSIVE_LOCK |
  LOCKFILE_FAIL_IMMEDIATELY` on the same lock files. A directory lock takes a
  lock file inside the directory, since a directory handle cannot be locked.
  The owner record is unchanged.
- **A process's start time** is `GetProcessTimes`' creation time, and a
  process is live when `GetExitCodeProcess` on the handle `OpenProcess`
  returns gives `STILL_ACTIVE`, or when `OpenProcess` is denied access, as
  `EPERM` counts as live today, in place of `kill(pid, 0)`. The file lock
  stays what excludes; liveness only judges the owner record a reader reports
  (`lock.go:282-286`, `:313-314`).
- **Atomic replace.** `os.Rename` is `MoveFileEx` with
  `MOVEFILE_REPLACE_EXISTING` on Windows, which replaces a file that no
  process holds open without sharing delete. S2 measures what happens when a
  service holds a rendered file open. A directory sync is a no-op, as its
  failure is already ignored (decision 20).
- **Placing a release** without an atomic exchange (decision 19): rename the
  old directory aside and rename the new one in. A failed second rename puts
  the old tree back, and a resume, which reaches the placement only through
  its step's `Idempotent`, puts it back before staging again. A repair keeps
  the tree it replaced, as `placeRelease` does, and a first init's leftover
  is removed (decision 27).
- **Free space** from `GetDiskFreeSpaceEx`, and memory from
  `GlobalMemoryStatusEx`.
- **Subprocesses** (decision 10): each child runs in a Job Object that kills
  its tree when closed. On cancel a console child is first sent `CTRL_BREAK`,
  as its own process group. After the grace period the job is terminated.
  This replaces `Setpgid`, the `SIGTERM` and the group sweep in `exec` and in
  Compose's streaming, which a Windows build never wires.
- **The environment** a child inherits gains what Windows programs need:
  `SystemRoot`, `windir`, `ComSpec`, `PATHEXT`, `TEMP`, `TMP`,
  `USERPROFILE`, `ProgramData`, `ProgramFiles` and `SystemDrive`
  (decision 16). Many programs fail without `SystemRoot`.

### 5.5 Elevation

One check at the composition root (decision 11): the process token is
elevated, or is SYSTEM, before anything changes. It is read where `euid == 0`
is read on Linux. Without it, a command that changes the host is refused,
naming "Run as administrator", and the manager never elevates itself, as it
never runs sudo. There is no user layout on Windows.

### 5.6 Secrets

- **sops** runs as it does elsewhere: `sops.exe` on `PATH`, found through
  `PATHEXT`, with the identity through `SOPS_AGE_KEY_FILE`. age needs nothing.
  The manager's own directory is first on that `PATH`, so the `sops.exe`
  the docs put beside `morzer.exe` is found by a task running as SYSTEM too
  (decision 24).
- **Rendered secrets** go to `RunDir\secrets`, under the private template.
  Each file is also readable by the virtual accounts (RFC 0074 decision 11)
  of the services its declaration's `services` names
  ([`secret.go:148-151`](../internal/domain/secret.go)), which is the
  account the runner reads an `env` secret as (RFC 0074 decision 22). A
  secret that names no service is readable by every service of the
  installation, since nothing says which one reads it. A service opens its
  file by path without listing the private directory, because every account
  holds the right to pass through a folder it cannot list. S3 measures it.
- **RFC 0032's `owner`** is a uid, which has no meaning on Windows. It is not
  enforced there, and `doctor`'s `secrets.owner` warns as it does on a Mac
  (decision 4). `services` narrows the reader instead.
- **BitLocker** (decision 5): `init` refuses, and `doctor`'s
  `secrets.disk-encryption` fails, unless the volume holding `RunDir` and the
  age identity is protected, with `--allow-unencrypted-disk` as on a Mac. It
  is read from `Win32_EncryptableVolume`'s numeric `ProtectionStatus`
  through PowerShell, since `manage-bde`'s text is localised. S4 measures it,
  Windows Home included, which has no BitLocker.
- **`secrets.ephemeral-storage`** does not apply on Windows, and says so
  (decision 18).

### 5.7 Hooks

The hook ABI's executable bit, fd 3 and process group do not exist on
Windows (§3). RFC 0074 decision 12 rules what v1 does there, and this RFC
builds it with the host (decision 6):

- **In v1, nothing under the hook ABI runs on Windows.** That covers
  `operations` hooks, `command` health checks and preflight checks. A release
  whose selection would run one on Windows is refused at load, naming it.
- **So a release for several platforms can say which a hook is for:** each
  of those entries gains an optional `platforms`, a list of platform values.
  It is checked as `requirements.platforms` is today, non-empty, of known
  values and without duplicates
  ([`manifest.go:2496-2511`](../internal/domain/manifest.go)), and each
  value must be one the release runs on (`RunsOn`). It is the list RFC 0080
  (#553) puts on a file entry. A hook narrowed to `[linux, darwin]` leaves a
  Windows installation free of it.
- **A Windows hook form** follows when a release needs one: an executable
  or a PowerShell script, a result file named by `<PRODUCT>_RESULT_FILE` in
  place of fd 3, and a Job Object in place of the group. dotdash#457's
  `gateway` and `healthy` hooks are the first candidates. Until then the
  client ships on Windows without them, or waits.

### 5.8 The supervisor: Task Scheduler

`ports.Supervisor` gets a third adapter (decision 7):

- **Tasks, not units.** Each job is a task in a folder of its own per
  installation, `\Morzer\<installation>\`, named `boot`, `backup`, `update`,
  `fleet`, `sync`, `doctor` and `metrics`. A folder per installation makes
  listing and removal exact, with no name another installation can share.
  Tasks run as SYSTEM, at the highest run level.
- **Written with `schtasks.exe /Create /XML`**, from task XML the adapter
  renders, with no COM binding and no new dependency. `/Delete`, `/Change
  /ENABLE` and `/DISABLE`, and `/Query /XML` read and change them.
- **The boot job** is a task with a boot trigger running `morzer.exe apply
  --startup`. RFC 0074 decision 20's split applies on top: services that read
  no rendered secret and depend on nothing start with SCM, and the rest from
  this task.
- **Schedules** are translated from the systemd expressions the manifest
  and settings use, as launchd's are (`launchd.go:775-779`), into calendar
  triggers. A schedule Task Scheduler cannot express is refused by
  `ValidateSchedule`, naming it.
- **Missed runs** are caught up as launchd's are: the boot task runs the
  supervisor's `CatchUp`, which runs each job whose schedule passed since its
  stamp, one at a time, once the others it may start are idle, never
  waiting on the boot task itself (`catchup.go:14-30`; decision 28).
  Backup and update both take the deployment lock, and no job waits for it,
  so two started together would leave one refused with exit 4 until its
  next run. A calendar trigger that fires between the catch-up's look and
  its start can still meet one, and the lock refuses it, as on launchd
  (decision 28). Tasks therefore do not set `StartWhenAvailable`, which would
  start every missed task at once. A run missed while the machine slept,
  rather than was off, waits for its next run. Whether a task is running is
  read as the number `Get-ScheduledTask` gives its state, not from
  `schtasks`' localised text (decision 25).
- **Output.** Task Scheduler keeps no output. Where each task's output goes
  is §10's question, settled in P3.
- **Enablement stays the operator's** (RFC 0030): a reconciliation enables
  only a task it creates.

### 5.9 Platforms and runtimes

- **`windows` joins `KnownPlatforms`,** behind a new floor (decision 14).
  `requirements.platforms` still defaults to `[linux]`, so only a release
  that names `windows` installs there. The test asserting `windows` is not a
  platform changes with it.
- **No containers** (decision 15). The composition root on Windows wires no
  Compose or Quadlet adapter to drive, and RFC 0074's `scm` adapter once
  P5 builds it. Until then `init` on Windows refuses every release, since no
  runtime it declares has an adapter (RFC 0023 decision 5). The release
  commands still read every adapter's files on any host (RFC 0023 row 54).
- **Boot steps** are Linux's alone (RFC 0075; RFC 0074 decision 18).

### 5.10 doctor

Each host check gets a Windows answer, or reports that it does not apply.
None is skipped silently (decision 18):

| Check | On Windows |
| --- | --- |
| `system.platform`, `system.architecture` | as elsewhere |
| `system.os` | the version and edition from the registry |
| `system.memory`, `storage.disk`, `storage.free-space` | Win32 calls (§5.4) |
| `storage.directories`, `secrets.identity`, `secrets.signing-identity` | the ACL templates (§5.3) |
| `manager.binary` | the Windows replaceability walk (§5.3) |
| `secrets.disk-encryption` | BitLocker (§5.6) |
| `secrets.owner` | warns: not enforced (§5.6) |
| `secrets.ephemeral-storage`, `system.linger`, `network.unprivileged-ports` | does not apply |
| `runtime.cli`, `runtime.engine-version`, `runtime.file-sharing`, `backup.volume-helper` | does not apply: no engine |
| `system.units` | the installation's tasks (§5.8) |
| `network.ports` | `SO_EXCLUSIVEADDRUSE` in place of `SO_REUSEADDR`'s semantics |

### 5.11 Alternatives considered

- **WSL2 or Docker Desktop.** A Linux VM: a service sees the VM's network,
  devices and files (#534).
- **A layout of its own under ProgramData** (`morzer\<p>\etc`, and so on). It
  reads naturally, but `Root()` and `DiscoverProducts` would then need
  Windows branches, while `PathsUnder` gives the same safety for nothing.
- **The boot job as an SCM service of morzer's own.** It would start earlier,
  but every other job is a task, and two mechanisms for one supervisor is
  one too many. A boot trigger runs as SYSTEM at startup, which is what the
  job needs.
- **Task Scheduler through COM** (`ITaskService`). It is richer, but it needs
  a COM binding the module does not have. `schtasks /XML` covers what the
  jobs use.
- **A tar.zst archive for Windows too.** It would keep one format, but a
  stock Windows cannot unpack it, and the installer would have to ship a
  decompressor.
- **Junctions for `current` and `previous`.** Any user can create a junction,
  so the privilege that limits symlinks is a feature here. Junctions stay the
  fallback if S2 finds a symlink cannot be replaced atomically enough.
- **Refusing every release that declares hooks on Windows,** with no
  `platforms`. A release for Linux and Windows would then have to drop its
  hooks everywhere, or ship twice.
- **Running hooks through `bash` from Git for Windows.** It would run some
  `sh` hooks, but it is a dependency an installer would have to name, and fd 3
  and the process group still would not exist.

## 6. Tests

- **Cross-build and vet:** `just windows-check` runs `GOOS=windows go build`
  and `go vet` over every tag combination, beside `darwin-check`, in `just
  ci`.
- **A `windows-latest` lane** runs the host packages' tests, as the Mac lane
  does: `domain`, `atomicfs`, `lock`, `preflight`, `exec`, `cli`, and the
  Task Scheduler adapter against the real `schtasks`. GitHub's Windows
  runners run as an administrator.
- **The DACL:** a tree created by `init` grants write to SYSTEM and
  Administrators alone. A pre-made `%ProgramData%\morzer` owned by a
  standard user is refused. A `morzer.exe` whose folder Users can write is
  refused before a task is written to run it.
- **Locks:** two processes contend, the second fails at once, and a dead
  owner's record is reported as dead by its start time.
- **Process control:** a hook-like child that spawns a grandchild and hangs
  is gone, tree and all, after the timeout. A console child gets
  `CTRL_BREAK` before it is killed.
- **Placement:** a second rename made to fail puts the old tree back, and a
  crash between the renames is resumed with the old tree put back before
  staging starts again. A repair keeps the tree it replaced.
- **Self-update:** the running binary is replaced, and the old one is
  removed at the next start. A failed second rename leaves the old binary at
  its path, and it runs. A failed undo is reported with both remedies and
  leaves both files (decision 26). Power lost between the two renames leaves
  no `morzer.exe`, and re-running `install.ps1`, as a step of its own,
  restores one that runs.
- **Hooks:** a release whose selection runs a hook on Windows is refused at
  load, and one narrowed to `[linux]` loads.
- **Collision fixture:** installations `app` and `app-backup` on one host
  keep their tasks apart.
- **Acceptance on a Windows 11 machine,** by hand, after RFC 0074's P5:
  install, `init` of dotdash#457's release, apply, reboot, update, rollback,
  stop across a reboot, and `installation remove` leaving no task, service,
  file or ACL behind. The record gates the archive (decision 21).
- **Linux and macOS lanes** pass unchanged.

## 7. Docs

- **`pages/docs/get-started/installation.md`:** installing on Windows from an
  elevated PowerShell, sops beside `morzer.exe`, and BitLocker.
- **`pages/docs/operating/`:** a page on running on Windows, beside the Mac's:
  the layout, Task Scheduler, what runs as SYSTEM, and `doctor`.
- **`pages/docs/authoring/`:** declaring `windows`, narrowing hooks with
  `platforms`, and that only `scm` runs there.
- **`pages/docs/explanation/platforms.md`:** Windows as the third platform,
  with no containers.
- **Reference:** `manifest.md` for `windows` and `platforms` on hook entries,
  `commands.md` for each `doctor` check's Windows answer.
- **Wording that must hold:** "verified on Windows 11" names what the
  acceptance ran on, and no Windows Server claim is made until one has run.

## 8. Out of scope

- **The SCM adapter and the runner.** RFC 0074's P5, which this enables.
- **Docker Desktop and WSL2 as runtimes.** A Linux VM (§2).
- **windows/arm64.** Later, with an arm64 runner and payload.
- **A user installation** without elevation.
- **A Windows hook form** (decision 6), until a release needs one.
- **`owner` as a SID** (decision 4), until a release needs a reader that is
  not one of its services.
- **Windows containers.** A release built for them is a different product.

## 9. Risks

- **ProgramData's default ACL is the classic local privilege escalation.**
  Any user can create `%ProgramData%\morzer` before morzer does. Decision 2
  refuses such a tree rather than adopting it, and the installer creates the
  tree before anything else.
- **Antivirus holds files open.** A scanner opening a just-written file
  without sharing delete makes a rename over it fail. S2 measures it, and a
  bounded retry on a sharing violation is the likely answer.
- **Paths and names.** `MAX_PATH`, case-insensitive names and reserved
  device names can each break a release that works on Linux. Release
  extraction refuses the last two (decision 23). The first is measured with a
  deep release in S2.
- **Localised output.** `schtasks`, `manage-bde` and `net` print in the
  system's language. The adapter reads XML and numeric fields, never text.
- **A task's environment is SYSTEM's,** not an administrator's. A sops
  installed under one user's profile is not found by the boot task. The docs
  put it beside `morzer.exe`, where the manager's `PATH` finds it (decision
  24), and `doctor` checks it as SYSTEM sees it.
- **Readers expect containers on Windows.** The docs say plainly that only
  native services run there.

## 10. Unresolved questions

- **S1, self-update:** a running `morzer.exe` is renamed aside and replaced,
  while a scheduled task holds it running, and a second rename made to fail
  leaves the old binary at its path. The new one starts, and the old
  one is removed at the next start. The assertion decision 8 rests on. With
  `morzer.exe.old` held open without sharing delete, the failed undo is
  reported, as decision 26 says.
- **S2, files:** `MoveFileEx` over a file a service holds open, and over
  one a scanner holds; replacing a directory symlink for `current`; and a
  release path past 260 characters; and renaming a release directory a
  running native service holds a file in. Decisions 13, 19 and 27, and the
  retry in §9.
- **S3, the DACL:** a standard user cannot create, write or take ownership
  of anything under a tree made as decision 2 says, and the replaceability
  walk refuses each way they could have. A service's virtual account opens
  the secret its declaration names, and no other, through the private
  directory it cannot list.
- **S4, BitLocker:** `ProtectionStatus` on a protected volume, an
  unprotected one, and Windows Home.
- **S5, Task Scheduler:** a boot trigger runs before logon as SYSTEM; the
  boot task's catch-up runs overdue backup and update jobs one after the
  other, both succeeding; a `CTRL_BREAK` reaches a
  console child of a task; the boot task finds the `sops.exe` beside
  `morzer.exe` (decision 24); and a running task's numeric state reads as
  running (decision 25).
- **Where a task's output goes.** Task Scheduler keeps none. Each command
  could write its own log under `VarDir\logs` when the supervisor asks it
  to, rotated as launchd's logs are. P3 settles it.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `ASSUMED` | **The layout** (#534). **Lean:** the machine's root is `%ProgramData%\morzer`, and an installation's layout is `PathsUnder(root, product)`: `etc\<p>`, `var\lib\<p>`, `run\<p>` and `opt\<p>` under it, with the binary at `%ProgramFiles%\morzer\morzer.exe`. `Root()` and `DiscoverProducts` then work unchanged (`paths.go:120-127`, `list.go:364-365`), which a layout of its own would not. This is #534's "host path abstraction": the abstraction exists already, as a root prefix. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 2 | `LOCKED` | **The manager's tree is protected before anything is written to it.** `%ProgramData%\morzer` is created with inheritance off and full control for SYSTEM and Administrators alone, by the installer, or by `init` when absent. A tree that exists with any other writer is refused, never repaired in place. `C:\ProgramData` lets any user create a folder and own it, so adopting an existing tree, or inheriting its ACL, hands every later secret and binary to whoever got there first. Reversing this reopens a local privilege escalation that no later check can close. |
| 3 | `ASSUMED` | **Modes become ACL templates.** **Lean:** three templates. Private (`0700`, `0600`, `0400`): SYSTEM and Administrators. Shared (`0750`, `0640`): the same, plus read for the installation's service accounts. Public (`0755`, `0644`): the same, plus read and execute for Users. The code keeps writing modes; on Windows a mode names its template, so `ManagedDirs` and every call site keep one meaning, and `CheckMode` compares DACLs. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 4 | `ASSUMED` | **RFC 0032's `owner` on Windows** (#534: "as a SID"). **Lean:** not enforced, as on a Mac (RFC 0055 decision 17), and `doctor`'s `secrets.owner` warns. A uid has no meaning on Windows. The narrowing #534 asks for comes from the declaration's `services` instead (`secret.go:148-151`): a rendered secret is readable by SYSTEM, Administrators and the virtual accounts of the services it names, as RFC 0074 decisions 11 and 22 have it, and by every service of the installation when it names none. An `owner` written as a SID follows when a release needs a reader that is not one of its services. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 5 | `ASSUMED` | **BitLocker** (#534). **Lean:** `init` refuses and `doctor` fails unless the volume holding `RunDir` and the age identity is protected, with `--allow-unencrypted-disk` recorded as on a Mac (`init.go:727-737`). Read from `Win32_EncryptableVolume`'s numeric `ProtectionStatus` through PowerShell, since `manage-bde` prints localised text. Rendered secrets rest on disk between boots on Windows (decision 17), which makes the gate matter more than on a Mac. Measured by S4. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 6 | `ASSUMED` | **Hooks on Windows** (RFC 0074 decision 12, carried here with its lean; #534). **Lean:** in v1 nothing under the hook ABI runs on Windows: `operations` hooks, `command` health checks and preflight checks. A release whose selection would run one there is refused at load. Each of those entries gains an optional `platforms`, the shape RFC 0080 gives a file entry, so a release for several platforms narrows its hooks off Windows. A Windows form (an executable or a PowerShell script, a result file in place of fd 3, a Job Object) follows when a release needs one. Cost: dotdash#457 ships on Windows without its `gateway` and `healthy` hooks, or waits for that form. Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(§5.7 states the shape.)* |
| 7 | `ASSUMED` | **The supervisor** (#534). **Lean:** Task Scheduler, through `schtasks.exe /XML` with no COM binding, each task as SYSTEM in a folder `\Morzer\<installation>\`. The boot job is a boot-trigger task running `apply --startup`. Schedules are translated from systemd expressions as launchd's are, and one that cannot be expressed is refused by `ValidateSchedule`. Missed runs are caught up at boot from their stamps, one at a time, as launchd's are (`catchup.go:14-30`), not by `StartWhenAvailable`, which would start backup and update together and leave one refused by the deployment lock. A folder per installation keeps every task name out of reach of another installation's, unlike the `<product>-<suffix>` names (RFC 0074 decision 17). Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(How the catch-up sees a task running: decision 25.)* |
| 8 | `ASSUMED` | **`self-update`** (#534). **Lean:** stage beside the binary, rename the running `morzer.exe` to `morzer.exe.old`, rename the staged one in, and remove `.old` at the next start. Windows allows renaming a running executable but not replacing it (`self_update.go:257-264` renames over it). A failed second rename undoes the first. Power lost between the two leaves no `morzer.exe`, which `install.ps1` repairs. Measured by S1 while a task holds the binary running. Was `OPEN`; ruled by the author 2026-12-05: as leaned. *(When the undo fails too: decision 26.)* |
| 9 | `ASSUMED` | **The archive and the installer** (#534). **Lean:** a zip holding `morzer.exe`, and `install.ps1` from an elevated PowerShell that checks `SHA256SUMS` with `Get-FileHash`, and the minisign signature when `minisign` is present, warning without it and refusing with `-RequireSignature`, as `install.sh` does (`install.sh:396-450`). It installs to Program Files and creates the protected tree first (decision 2). A stock Windows has `Expand-Archive` and no zstd. The format is a runtime dependency of the installer, so it is the one the stock image can open. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 10 | `ASSUMED` | **Process control.** **Lean:** a Job Object per child, killing its tree when closed. A console child first gets `CTRL_BREAK`, in a process group of its own, and the job is terminated after the grace period. This replaces `Setpgid`, `SIGTERM` and the group sweep (`exec.go:220-307`). The runner of RFC 0074 decision 10 holds its program the same way. Measured by S5. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 11 | `ASSUMED` | **Elevation** (#534: "checked before anything changes"). **Lean:** one check at the composition root, that the token is elevated or is SYSTEM, read where `euid == 0` is read today. A command that changes the host is refused without it, naming "Run as administrator". The manager never elevates itself, as it never runs sudo. There is no user layout. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 12 | `ASSUMED` | **Locks and liveness.** **Lean:** `LockFileEx` on the existing lock files, with a lock file inside a directory standing for the directory lock. The start time is `GetProcessTimes`' creation time, and liveness is `OpenProcess` with `GetExitCodeProcess`. The owner record and its semantics are unchanged (`lock.go:252-360`). Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 13 | `ASSUMED` | **`current` and `previous`.** **Lean:** symbolic links, as elsewhere. Administrators and SYSTEM hold the privilege to create them, and a standard user does not. Junctions are the fallback if S2 finds a directory symlink cannot be replaced safely, at the cost that any user may create one. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 14 | `ASSUMED` | **The `windows` platform.** **Lean:** `windows` joins `KnownPlatforms`, behind a `min_manager_version` floor naming the minor that ships P1, and `requirements.platforms` still defaults to `[linux]`. The manifest comment and the test asserting `windows` is refused (`manifest.go:866`, `platforms_test.go:117-118`) change with it. Was `OPEN`; ruled by the author 2026-12-05: as leaned. |
| 15 | `ASSUMED` | **No containers on Windows** (#534). No Compose or Quadlet adapter is wired to drive there, and `scm` arrives with RFC 0074's P5. Until then `init` refuses every release on Windows (RFC 0023 decision 5). The release commands still read every adapter's files (RFC 0023 row 54). |
| 16 | `ASSUMED` | **The inherited environment gains Windows' names:** `SystemRoot`, `windir`, `ComSpec`, `PATHEXT`, `TEMP`, `TMP`, `USERPROFILE`, `ProgramData`, `ProgramFiles` and `SystemDrive`, added to `PassthroughEnv` (`exec.go:554-566`). Without `SystemRoot`, many Windows programs fail to start. |
| 17 | `ASSUMED` | **`RunDir` is on disk and is not cleared at boot.** Rendered secrets rest there between boots, under BitLocker (decision 5) and the private template, and the boot job renders over them. A secret the release no longer declares is removed by the render, as elsewhere. |
| 18 | `ASSUMED` | **Every host check gets a Windows answer or says it does not apply** (§5.10). A check skipped without a word reads as a pass. |
| 19 | `ASSUMED` | **Placing a release takes two renames,** since NTFS has no atomic exchange (`swap_*.go`). The old directory goes aside, the new one comes in, and the old one is removed. The journal resumes an interrupted placement, as it resumes every step. *(How a placement resumes, fails and keeps what it replaced: decision 27.)* |
| 20 | `ASSUMED` | **A directory sync is a no-op on Windows.** `SyncDir` already ignores its failure (`atomicfs.go:115-122`). NTFS journals metadata. |
| 21 | `ASSUMED` | **CI and publishing.** `just windows-check` cross-builds and vets every tag combination in `just ci`, and a `windows-latest` lane runs the host packages' tests. The Windows archive is published only with an acceptance record from a real Windows machine, as the darwin archive is (`release.yaml:82-95`). windows/amd64 first, and arm64 later (#534). |
| 22 | `ASSUMED` | **Paths in the manifest stay bundle-relative with forward slashes,** checked by `checkRelPath`, and become Windows paths through `filepath` where they are used. A release's own layout does not change for Windows. |
| 23 | `ASSUMED` | **Release extraction refuses on Windows what RFC 0074 §5.3 refuses for payloads:** reparse points, reserved device names, alternate data streams, and names that collide under case folding. A release that unpacks on Linux may not unpack here, and says which entry stopped it. |
| 24 | `ASSUMED` | **Where the manager finds sops.** §5.6 finds `sops.exe` on `PATH`, and the docs put it beside `morzer.exe` (§9), but no `PATH` the installer sets names `%ProgramFiles%\morzer`, so the boot task, running as SYSTEM, would not find it there and could not render. **Lean:** the manager puts its own executable's directory first on the `PATH` it searches and passes to what it starts, as RFC 0055 decision 22 puts a checked directory first on a Mac, so the `sops.exe` beside `morzer.exe` is found whoever runs the command. The installer changes no machine `PATH`. Only SYSTEM and Administrators can write that directory, and it is on the replaceability walk that guards `morzer.exe` (§5.3). S5 checks that the boot task finds it. Proposed by review 2026-12-05, see #554; ruled by the author the same day: as leaned. |
| 25 | `ASSUMED` | **What the catch-up reads to see a task running.** Decision 7's catch-up starts each overdue job once none of the installation's jobs is running, as launchd's waits on the state `launchctl print` reports ([`catchup.go:179-200`](../internal/adapters/supervisor/launchd/catchup.go)). But `schtasks /Query /XML` returns a task's definition, not whether it runs, and `schtasks`' status column is localised. **Lean:** the adapter reads each task's state in the installation's folder as the number `Get-ScheduledTask` returns, through PowerShell and `ConvertTo-Json`, where 4 is running, as decision 5 reads BitLocker's numeric `ProtectionStatus`. A state it cannot read counts as running, and nothing is started while it lasts, as on launchd. The wait stays: without it a backup and an update started together leave one refused by the deployment lock until its next run. S5 measures a running task's state. Proposed by review 2026-12-05, see #554; ruled by the author the same day: as leaned. *(Which jobs it waits on, and the window a calendar trigger leaves: decision 28.)* |
| 26 | `ASSUMED` | **When the undo of a failed `self-update` fails too.** Decision 8 undoes the first rename when the second fails, so the old binary keeps its path. The undo is a rename as well, and a scanner holding `morzer.exe.old` open without sharing delete fails it (§9). There is then no `morzer.exe`, as after a power cut, though the manager that ran the update is still up, and no task can start one. **Lean:** the second rename and the undo each take §9's bounded retry on a sharing violation. If the undo still fails, `self-update` exits with an error that names `morzer.exe.old` and the staged file, says no task can start the manager until one is back at its path, and gives both remedies: rename `morzer.exe.old` back, or re-run `install.ps1`. It leaves both files, and journals no manager update, since none happened: the journal is written only after a swap (`self_update.go:259-273`). S1 measures it. Proposed by review 2026-12-05, see #554; ruled by the author the same day: as leaned. |
| 27 | `ASSUMED` | **How a Windows placement resumes, fails and keeps what it replaced.** Decision 19 leaves three things out. The engine starts an interrupted step again only when the step, and its record, call it `Idempotent` or `Restartable` (`operation.go:252-257`), not every step. `placeRelease` exchanges in one step so its destination names a whole release through a crash, and keeps what a repair replaced, because something running may use files in it (`init.go:1297-1307`), as an RFC 0074 native service running from the release does. And between the two renames the destination is missing, so `current` names nothing. **Lean:** the placement stays inside `stage-release`, which is `Idempotent` (`init.go:1035-1037`), and a resume reaches it only through that flag. The tree at the destination goes aside under a name fixed by the destination, then the staged tree comes in. If the second rename fails, the aside tree is renamed back before the step returns, with §9's bounded retry. When the step runs again and finds the destination missing beside the aside tree, it renames that tree back before anything else, so `current` names a whole release again. Until then the crashed record holds every operation `gateUnfinished` guards, `apply --startup` among them (`apply.go:98`, `:1491-1502`). The placement never removes what a repair replaced: it renames it to the kept name `placeRelease` uses (`init.go:1319-1323`) and warns, as now (`init.go:1193-1196`). A first init's leftover, which runs nothing, is removed. If the first rename fails because a running service holds a file in the tree, nothing has moved, and the repair is refused naming the services to stop first. S2 measures that rename. `update` needs none of this: it renames a fetched tree into its version's own path, which is absent, and never moves the live release (`update.go:1308-1321`, `:1366`). Proposed by review 2026-12-05, see #554; ruled by the author the same day: as leaned. |
| 28 | `ASSUMED` | **Which jobs the catch-up waits on, and the window it leaves.** Decision 25 starts each overdue job once none of the installation's jobs is running. Read literally, that includes the boot task, which is the one running `CatchUp`, so the wait would never end; §5.8 says the others. And the wait narrows an overlap with a calendar trigger without closing it: a trigger for `update` or `backup` that fires between the look and the start still runs, in its own task. **Lean:** the jobs waited on are the ones a catch-up may start, backup, update, fleet and doctor, as in launchd's `persistent` set (`catchup.go:20-31`), never the boot task. The window stays open, as it is on launchd, whose `catchUpOne` looks and then starts (`catchup.go:106-112`), and on Linux, where systemd starts missed `Persistent=` timers at boot with no wait on each other (`systemd.go:754-762`, `:795-814`). The deployment lock keeps the two jobs from running together, and the window costs one run refused with exit 4. If that run is the catch-up's own, its stamp is unchanged and the catch-up reports the job as still due, as launchd's does (`catchup.go:131-136`); if it is the trigger's, its next schedule makes it up. Closing the window would take a job that waits for the lock, which no job does on purpose (`catchup.go:20-22`), or a catch-up that disables the installation's tasks while it runs, which takes enablement from the operator (RFC 0030) and leaves them off if the boot task dies. Proposed by review 2026-12-05, see #554; ruled by the author the same day: as leaned. |

## 12. Phasing

Each phase is one PR. RFC 0074's P5, the SCM adapter, follows P3.

- **S1–S5 — spikes** on a Windows runner (§10), before P1. Each records the
  assertion its decision rests on.
- **P1 — builds and primitives.** The windows/amd64 build and `just
  windows-check`, `paths_windows.go`, locks and start time, the ACL templates
  and the protected tree, the replaceability walk, no-follow opens,
  placement without exchange, extraction's refusals, Job Objects, the
  environment, the elevation check, `windows` in `KnownPlatforms` with its
  floor, and the `windows-latest` lane. `init` on Windows still refuses, since
  no runtime it can drive is wired.
- **P2 — secrets, hooks and `doctor`.** sops on Windows, the rendered
  secrets' DACL, BitLocker, `owner`'s warning, the hook refusal and
  `platforms` on hook entries, and every check's Windows answer.
- **P3 — the supervisor, the installer and `self-update`.** The Task
  Scheduler adapter, task output, `install.ps1`, the zip, and `self-update`.
- **Then RFC 0074's P5**, and the acceptance run on Windows 11 that gates the
  archive.
- **Downstream:** platform-images#223 and dotdash#457, after RFC 0074's P5.
