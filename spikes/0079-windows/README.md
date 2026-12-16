# Spike — Windows as a host, on a hosted runner

Answers RFC 0079 §10, S1–S5, which P1 is gated on (§12). Each spike names, before
any code ran, the assertion its decision would be wrong without, and the probe
prints that assertion on the line that measures it. `results/` holds what the
runner printed; this file says what each result settles.

## How it runs

`probe` is one Go program in a module of its own, so the root module's build,
tests and lint never see it. `.github/workflows/windows-spikes.yaml` builds it on
`windows-latest` and runs `probe s1` to `probe s5`, each into
`results/sN.txt`. The workflow runs on demand (`workflow_dispatch`, once it is
on `main`) and on a push to `spike/0079-windows`.

It changes the machine it runs on: a local user `morzer-spike`, a service
`MorzerSpikeSvc`, tasks under `\Morzer\spike-installation\`, and directories
under `C:\`, `C:\ProgramData` and `C:\Program Files`. Run it only on a
throwaway runner.

Every line is `PASS`, `FAIL`, `INFO` or `UNMEASURED`, then the spike and the
assertion. A hosted runner is Windows Server, elevated, with no reboot, so some
assertions cannot be measured there; those lines say why.

## What each spike asserts

| Spike | The assertion | Decision |
| --- | --- | --- |
| S1.1 | Renaming over a running `morzer.exe` is refused: the reason for two renames. | 8 |
| S1.2 | A running `morzer.exe`, started by a SYSTEM scheduled task, renames to `morzer.exe.old`. | 8 |
| S1.3 | The staged binary renames into `morzer.exe`, and the new one starts. The window with no `morzer.exe` is measured. | 8 |
| S1.4 | `morzer.exe.old` cannot be removed while the old process runs, and can be once it exits. | 8 |
| S1.5 | When the second rename fails, the undo puts the old binary back at its path. | 8 |
| S1.6 | With `morzer.exe.old` held without sharing delete, the undo fails too, and a bounded retry gets through once the holder lets go. | 26, §9 |
| S2.1 | A rename over a rendered file another process holds open fails unless the holder shares delete, and a bounded retry gets through once it lets go. | §5.4, §9 |
| S2.2 | How often Defender, as the runner has it, holds a just-written file against a rename. | §9 |
| S2.3 | A directory symlink `current` can be replaced by one rename, or the junction fallback is needed. | 13 |
| S2.4 | A release deeper than 260 characters can be staged, placed and read by the manager. | §9 |
| S2.5 | Renaming a release aside fails, with nothing moved, while a running process holds a file in it. | 19, 27 |
| S3.1 | A standard user can create a folder in `C:\ProgramData` and owns it: the hazard decision 2 exists for. | 2 |
| S3.2 | Under a tree made as decision 2 says, a standard user cannot create, write, read, delete, rename, change the DACL of or take ownership of anything. | 2 |
| S3.3 | The replaceability walk refuses each way a standard user could replace a file, and passes the paths it guards. | §5.3 |
| S3.4 | A service's virtual account opens the secret granted to it, and no other, through a private directory it cannot list. | 3, §5.6 |
| S4.1 | BitLocker's `ProtectionStatus` reads as a number through Windows PowerShell. | 5 |
| S5.1 | A boot-trigger task as SYSTEM registers from XML and reads back; it runs as SYSTEM. | 7 |
| S5.2 | A task's state reads as a number from `Get-ScheduledTask | ConvertTo-Json`: 4 while running. | 25 |
| S5.3 | Waiting on that state, an overdue backup and update run one after the other and both succeed. | 28 |
| S5.4 | A `CTRL_BREAK` reaches a console child of a task, in a process group of its own. | 10 |
| S5.5 | The task finds the `sops.exe` beside `morzer.exe` once the manager puts its own directory first on `PATH`, and not before. | 24 |

## What it showed

Final run: the files in `results/`, on Windows Server 2025 Datacenter
10.0.26100, as the runner's elevated administrator.

### S1 — self-update's two renames (decisions 8, 26)

- Renaming over the running `morzer.exe` is refused (`ERROR_ACCESS_DENIED`);
  renaming it aside to `morzer.exe.old` is allowed while a SYSTEM task runs
  it. The staged binary then renames in, and the gap with no `morzer.exe` was
  under 3 ms in every run. The new binary starts and is the staged one; the
  old process runs on from `morzer.exe.old`.
- `morzer.exe.old` cannot be removed while the old process runs.
  S1_4_REMOVAL
- With the staged file held without `FILE_SHARE_DELETE`, the second rename
  fails (`ERROR_SHARING_VIOLATION`) and the undo puts the old binary back,
  which then runs.
- With `morzer.exe.old` held the same way, the undo fails too and there is
  no `morzer.exe`, as decision 26 says. A bounded retry (20 × 50 ms) puts it
  back once the holder lets go.

Decisions 8 and 26 hold as written. SUMMARY_S1_4

### S2 — renames under contention, `current`, long paths (decisions 13, 19, 27; §9)

- **Replacing a held file.** `MoveFileEx(REPLACE_EXISTING)` over a file
  another process holds open fails with `ERROR_ACCESS_DENIED` whatever the
  holder shares, `FILE_SHARE_DELETE` included. A POSIX rename by handle
  (`SetFileInformationByHandle`, `FileRenameInfoEx` with
  `REPLACE_IF_EXISTS | POSIX_SEMANTICS`) gets through when the holder shares
  delete, and fails with `ERROR_SHARING_VIOLATION` when it does not, Go's
  own `os.Open` included. §9's bounded retry gets through once the holder
  lets go.
- **A scanner.** S2_2_RESULT
- **`current`.** An elevated process makes `current` a relative directory
  symlink. `MoveFileEx(REPLACE_EXISTING)` cannot replace it
  (`ERROR_ACCESS_DENIED`); a POSIX rename by handle, opening the link itself
  with `FILE_FLAG_OPEN_REPARSE_POINT`, replaces it in one rename, also while
  a file under it is open. The same holds for junctions. Decision 13's
  symlinks hold, on the condition that the swap uses the POSIX rename by
  handle; the junction fallback is not needed.
- **Long paths.** With `LongPathsEnabled` 1, as the runner has it, Go
  creates, renames into place, reads and starts files 335 characters deep,
  and so do `cmd.exe` and Windows PowerShell. With it set to 0, as on a
  stock Windows, a new Go process still does all of that, since Go prefixes
  long paths itself, and starting the deep executable still works, while
  `cmd.exe` and Windows PowerShell 5.1 no longer find the file. Anything
  morzer hands a deep path to, a hook or a script, needs the `\\?\` form or
  the registry value.
- **A release renamed aside.** With nothing open, it renames. With a file
  in it held open by a running process, `FILE_SHARE_DELETE` or not, the
  rename fails and nothing has moved. With a process running from an
  executable in it and holding nothing else open, **the rename goes
  through**, and the process runs on from the aside name.

The last point contradicts decision 27's lean, which counts on the first
rename failing to find a running service: logged as a proposal (below).

### S3 — the protected tree, the walk, a virtual account (decision 2, §5.3, §5.6)

- A standard user (in `Users` only) creates `C:\ProgramData\morzer-squat`
  and owns it: the hazard decision 2 exists for.
- Under a tree made as decision 2 says (`O:BAG:SYD:PAI(A;OICI;FA;;;SY)
  (A;OICI;FA;;;BA)`), the same user cannot create a file or directory,
  open a file for writing or reading, delete or rename it, rewrite the
  DACL or take ownership: each is `ERROR_ACCESS_DENIED`. Decision 2, the
  one LOCKED row, holds.
- **The walk.** S3_3_RESULT
- A service under its virtual account (`NT SERVICE\MorzerSpikeSvc`) opens
  the secret granted to it through a private directory it cannot list,
  thanks to the bypass-traverse privilege every account holds, and cannot
  open the secret it is not granted. §5.6 holds.

### S4 — BitLocker (decision 5)

- `Win32_EncryptableVolume`'s `ProtectionStatus` reads as a number through
  Windows PowerShell's `ConvertTo-Json`: 0 for the runner's two unprotected
  volumes. A virtual disk with BitLocker turned on (a recovery-password
  protector, no TPM) reads 1.
- Windows PowerShell 5.1 started from a PowerShell 7 prompt keeps 7's
  `PSModulePath` and cannot load its own modules
  (`ConvertTo-SecureString`, from `Microsoft.PowerShell.Security`, fails to
  load); with `PSModulePath` removed from its environment it loads them.
  `Get-CimInstance` loaded either way. morzer should start `powershell.exe`
  without `PSModulePath`.
- **Unmeasured:** Windows Home. The runner is Server; whether Home exposes
  `Win32_EncryptableVolume` (it has device encryption, not BitLocker
  management) needs a Home machine. The OS volume protected by a TPM is
  unmeasured too; the virtual disk is a data volume.

Decision 5 holds as far as a Server can show.

### S5 — tasks (decisions 7, 10, 24, 25, 28)

- A boot-trigger task as SYSTEM at the highest run level registers from
  XML (`schtasks /Create /XML`, UTF-16 with a BOM) in
  `\Morzer\spike-installation\`, and `schtasks /Query /XML` reads back its
  trigger, principal and run level, with `StartWhenAvailable` off. Started
  on demand, it runs as SYSTEM.
- `Get-ScheduledTask | ConvertTo-Json` gives `State` as a number: 3 when
  ready, 4 while running. Waiting on it, an update started only after a
  backup ended, and both `LastTaskResult`s read 0.
- A `CTRL_BREAK` sent with `GenerateConsoleCtrlEvent` reaches a console
  child started with `CREATE_NEW_PROCESS_GROUP`, from inside a SYSTEM task
  (which has a console of its own) and from the job's console.
- The task's `PATH` does not hold `morzer.exe`'s directory, so `sops.exe`
  beside it is not found; with that directory first on `PATH` it is, and
  runs.
- **Unmeasured:** that the boot trigger fires before anyone logs on. A
  hosted runner cannot reboot, so the task was started on demand.

Decisions 7, 10, 24, 25 and 28 hold as far as a runner can show.

## What stays unmeasured

| Assertion | Why | Where to measure it |
| --- | --- | --- |
| A boot task runs before anyone logs on | a hosted runner cannot reboot | a VM, rebooted, with the task's `LastRunTime` read after |
| BitLocker on Windows Home | the runner is Server | a Home machine |
| BitLocker on the OS volume with a TPM | the runner has no TPM protector | a machine with one |
| UNMEASURED_ROWS

## Runs

RUNS_LINE
