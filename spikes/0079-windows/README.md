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

Between a `#` header line and a `#` summary line, every line is `PASS`, `FAIL`,
`INFO` or `UNMEASURED`, then the spike and the assertion. `probe` exits 1 when
any assertion failed, and the workflow fails once all five have run. A hosted runner is Windows Server, elevated, with no reboot, so some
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
  Once it exits, it can be removed: at once in seven of eight runs. In one
  (`results/run3-s1.txt`), the first removal right after the exit failed
  with `ERROR_ACCESS_DENIED`; later runs retry, and never needed to.
- With the staged file held without `FILE_SHARE_DELETE`, the second rename
  fails (`ERROR_SHARING_VIOLATION`) and the undo puts the old binary back,
  which then runs.
- With `morzer.exe.old` held the same way, the undo fails too and there is
  no `morzer.exe`, as decision 26 says. A bounded retry (20 × 50 ms) puts it
  back once the holder lets go.

Decisions 8 and 26 hold as written. Removing `.old` at the next start can fail for a
moment after the old process exits, so that removal must warn and leave it
for the start after, not fail the start.

### S2 — renames under contention, `current`, long paths (decisions 13, 19, 27; §9)

- **Replacing a held file.** `MoveFileEx(REPLACE_EXISTING)` over a file
  another process holds open fails with `ERROR_ACCESS_DENIED` whatever the
  holder shares, `FILE_SHARE_DELETE` included. A POSIX rename by handle
  (`SetFileInformationByHandle`, `FileRenameInfoEx` with
  `REPLACE_IF_EXISTS | POSIX_SEMANTICS`) gets through when the holder shares
  delete, and fails with `ERROR_SHARING_VIOLATION` when it does not, Go's
  own `os.Open` included. §9's bounded retry gets through once the holder
  lets go, both as `MoveFileEx` and as the rename by handle retried only on
  `ERROR_SHARING_VIOLATION` (7 attempts of 20 × 50 ms, the holder letting go
  after 300 ms).
- **A scanner.** The runner ships with Defender's real-time protection off.
  Turned on (`Set-MpPreference -DisableRealtimeMonitoring $false`), it
  blocked none of 400 renames of a just-written `.env` or `.exe` over its
  target. A busier or third-party scanner may; S2.1 measures a holder that
  does, and the retry gets through once it lets go.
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
- **The walk.** §5.3 as written fails an entry whose DACL grants write,
  delete, `WRITE_DAC` or `WRITE_OWNER` to anyone else, `CREATOR OWNER` on a
  directory included. Read that way it fails every path on a stock Windows:
  `C:\` grants Authenticated Users the right to add a subdirectory, and
  Modify to subfolders and files as an inherit-only template;
  `C:\ProgramData` grants Users the right to add files and subdirectories,
  and `CREATOR OWNER` full control as a template; `C:\Program Files` has
  `CREATOR OWNER` as a template too. Both `%ProgramFiles%\morzer\morzer.exe`
  and decision 2's own tree fail it, so morzer could never pass its own
  check.
  A walk counting only what lets someone else replace an entry already
  there passes both. Per entry it skips inherit-only ACEs, which apply to
  children the walk checks in their turn; counts `DELETE`, `WRITE_DAC`,
  `WRITE_OWNER`, `GENERIC_ALL` and `GENERIC_WRITE` on every entry; and adds
  `FILE_WRITE_DATA` and `FILE_APPEND_DATA` on a file, `FILE_DELETE_CHILD` on
  a directory. Each of seven ways to grant a standard user too much was
  tried for real as that user. The walk fails all six where the user did
  replace or remove the file (the user owns it; write data; delete child on
  its directory; delete; `WRITE_DAC`; `WRITE_OWNER`), and passes the one
  where the user could not (`CREATOR OWNER` and add file on the directory,
  as `C:\ProgramData` has). The ground truth opens with `NtCreateFile`:
  `CreateFile` adds `FILE_READ_ATTRIBUTES`, and an open for `WRITE_DAC`
  must not ask for `SYNCHRONIZE`, so a grant of write data or `WRITE_DAC`
  alone looks harmless through `CreateFile` while an attacker uses it.
  Decision 2's own check of the tree, which refuses any other writer, adding
  a file included, is stricter and stays; the narrower rule is for the path
  above and around it. Logged as a proposal (below).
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
- **Windows Home**, measured under QEMU (below,
  `results/qemu-s4-home.txt`): Home has BitLocker. `Win32_EncryptableVolume`,
  the BitLocker module and `manage-bde` all answer, and `ProtectionStatus`
  reads as a number. Only `Get-WindowsFeature` is missing, as on any client.
  S4.2's data disk turns on and reads 1, as on Server.
- **A stock Windows 11 encrypts C: by itself.** On Home and Pro, with a
  TPM and Secure Boot, setup started automatic device encryption. It left C:
  with no key protector: `ProtectionStatus` 0 while converting and once fully
  encrypted. The key sits in clear on the disk, so 0 is the right answer,
  and decision 5 refuses a stock machine.
- **The OS volume protected by a TPM**, on Pro (`results/qemu-s4-pro-tpm.txt`):
  `Enable-BitLocker -MountPoint C: -TpmProtector` refuses while install media
  is in a drive (`0x80310030`). With the drives empty it adds a TPM protector
  (PCR 7, 11), and C: still reads 0. It also reads 0 with a recovery password
  added, and after a reboot the TPM unsealed. `Resume-BitLocker` makes it 1,
  and it reads 1 to the probe before and after the next reboot. Home takes
  the same two cmdlets to 1.

Decision 5's reading holds on Server, Home and Pro with a TPM. What
contradicts it is §5.6 saying Home has no BitLocker, and the remedy that
`init`'s refusal must name: logged as a proposal (below).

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
- **Before anyone logs on**, measured under QEMU on Home with autologon off
  and a real reboot (`results/qemu-s5-boot.txt`). The boot task's own output
  is dated 5 s after `LastBootUpTime`, as SYSTEM in session 0. From that
  boot until it was read, nobody logged on interactively. The only type-2
  logons are the lock screen's `UMFD` and `DWM` virtual accounts,
  `Win32_ComputerSystem.UserName` is empty, no `explorer.exe` runs, and the
  screen shows the lock screen. The SSH session that read all this is a
  network logon (type 3), not an interactive one. The probe's own
  `UNMEASURED S5.1` line is fixed text for the runner. `quser` does not ship
  on Home.

Decisions 7, 10, 24, 25 and 28 hold.

## What stays unmeasured

| Assertion | Why | Where to measure it |
| --- | --- | --- |
| A third-party scanner holding a just-written file | not to be measured, by the owner's decision: Defender is enough, and with real-time protection on it blocked none of 400 | — |

A boot task before logon, BitLocker on Home and BitLocker on a TPM-protected
OS volume were measured under QEMU (below).

## What it settles

| Spike | Result | Decision |
| --- | --- | --- |
| S1 | holds; `.old`'s removal at the next start must tolerate a failure | 8, 26 |
| S2 | `current` as a symlink holds with a rename by handle; `MoveFileEx` cannot replace a held file or a link; a running executable does not block a release's rename | 13; §9 and 27 contradicted |
| S3 | the protected tree and the virtual account hold; the walk as written refuses every path | 2, 3, §5.6; §5.3 contradicted |
| S4 | holds on Server, Home and a TPM-protected OS volume; start `powershell.exe` without `PSModulePath`; a stock Windows 11 reads 0 until `Resume-BitLocker` | 5; §5.6's "Home has no BitLocker" contradicted |
| S5 | holds, the boot task before logon included | 7, 10, 24, 25, 28 |

Four proposals are logged on spec 0079 for the owner to settle:

- **p0#7, §9:** every rename that replaces something is a rename by handle
  (`FileRenameInfoEx`, `REPLACE_IF_EXISTS | POSIX_SEMANTICS`), and §9's
  retry is keyed on the `ERROR_SHARING_VIOLATION` it returns. `os.Rename`
  fails over a held file with `ERROR_ACCESS_DENIED`, which no retry can tell
  from a real refusal, and cannot replace `current` at all.
- **p0#8, §5.3:** the walk counts only what lets someone else replace an
  entry already there; decision 2's stricter check of the tree stays.
- **p0#9, decision 27:** a repair asks the service manager which services
  run before its first rename, since a service running only its executable
  from the release does not fail that rename.
- **p0#15, decision 5:** applies to Home unchanged. `init`'s refusal names
  the remedy for the volume a stock Windows 11 leaves: a TPM protector and a
  recovery password, then `Resume-BitLocker`, with no install media in a
  drive.

Decision 2, the one LOCKED row, holds: nothing here halts P1.

## Runs

Eight runs of the workflow, each on a fresh `windows-latest`. The first five
found faults in the probe itself (a rename by handle given a bare name, a
password `net user` would not take without asking, and exploits that asked
for more rights than the case granted). The sixth,
[49828148065](https://github.com/morzecrew/morzer/actions/runs/49828148065),
and the seventh found no fault. `results/` is the eighth, run
[49837544472](https://github.com/morzecrew/morzer/actions/runs/49837544472),
the first to measure the retry p0#7 proposes and to fail on a `FAIL`, except
`run3-s1.txt`, the one run whose removal of `.old` failed.

## Measured locally under QEMU

A runner cannot reboot, run Home or hold a TPM, so S4 and S5.1 were run
again on two local VMs, on 2026-12-16. Both are Windows 11 10.0.26300 from
`Windows11_Client_x64_en-us_26300_9457.iso`: one Home, one Pro. Each runs
under QEMU 11.1 with KVM, with UEFI and Secure Boot (OVMF, Microsoft keys
enrolled with `virt-fw-vars`) and a TPM 2.0 (swtpm 0.10).

Setup was unattended. An `autounattend.xml` on a second CD-ROM chose the
edition (`/IMAGE/NAME`) and made a local administrator, with one autologon
whose first-logon command installed OpenSSH from that CD. The guests have no
network but SSH (`restrict=on`), so no Windows Update ran. The probe was
cross-compiled from this directory (`GOOS=windows GOARCH=amd64 go build`),
copied in with `scp`, and run over SSH, elevated. The results files name
each command and hold its output.

For the Pro VM (Home is the same with `home`, port 22201 and VNC `:91`):

```sh
swtpm socket --tpm2 --tpmstate dir=pro/tpm --ctrl type=unixio,path=pro/tpm/swtpm.sock \
  --log file=pro/tpm/swtpm.log --daemon
qemu-system-x86_64 -name morzer-0079-pro \
  -machine q35,smm=on -enable-kvm -cpu host -smp 4 -m 8192 \
  -global driver=cfi.pflash01,property=secure,value=on \
  -drive if=pflash,format=raw,unit=0,readonly=on,file=/usr/share/edk2-ovmf/x64/OVMF_CODE.secboot.4m.fd \
  -drive if=pflash,format=raw,unit=1,file=pro/OVMF_VARS.fd \
  -chardev socket,id=chrtpm,path=pro/tpm/swtpm.sock -tpmdev emulator,id=tpm0,chardev=chrtpm -device tpm-tis,tpmdev=tpm0 \
  -drive if=none,id=disk0,format=qcow2,file=pro/disk.qcow2 -device ide-hd,drive=disk0,bus=ide.0,bootindex=1 \
  -drive if=none,id=cd0,media=cdrom,readonly=on,file=Windows11_Client_x64_en-us_26300_9457.iso -device ide-cd,drive=cd0,bus=ide.1,bootindex=2 \
  -drive if=none,id=cd1,media=cdrom,readonly=on,file=pro/answer.iso -device ide-cd,drive=cd1,bus=ide.2 \
  -nic user,model=e1000e,restrict=on,hostfwd=tcp:127.0.0.1:22202-:22 \
  -display none -vnc 127.0.0.1:92 -qmp unix:pro/qmp.sock,server=on,wait=off \
  -pidfile pro/qemu.pid -daemonize
```

Setup also needed:

- `pro/OVMF_VARS.fd`: `virt-fw-vars --input OVMF_VARS.4m.fd --output pro/OVMF_VARS.fd --enroll-microsoft --microsoft-db all --microsoft-kek all --sb`.
- `pro/disk.qcow2`: `qemu-img create -f qcow2 pro/disk.qcow2 64G`.
- `answer.iso`: built with `pycdlib` (ISO 9660 level 4, Joliet and UDF).
  WinPE reads only the ISO 9660 names, so they must be the real ones.
- A key press over QMP (`send-key`), to answer the CD's "Press any key".
- The two `-drive ... cdrom` lines only for setup. Both drives were
  ejected over QMP before `Enable-BitLocker`, which refuses while install
  media is in one.
