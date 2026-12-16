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
