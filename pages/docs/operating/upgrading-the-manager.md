---
title: Upgrading the manager
icon: lucide/arrow-up-circle
summary: Knowing that morzer itself is out of date, and moving every installation on the machine to a newer one
---

# Upgrading the manager

This page is about the `morzer` binary. A product's releases are
[updated](updating.md) separately.

Only the newest minor line of the manager is supported (see
[SECURITY.md](https://github.com/morzecrew/morzer/blob/main/SECURITY.md#supported-versions)).
A fix ships in the next release, and a machine on an older one has to upgrade
to get it.

## Knowing a newer one exists

```sh
morzer version --check
```

```text
morzer 0.11.0
  commit        9ac42a3
  built         2026-10-29T17:38:58Z
  manifest api  selfhost/v1alpha1
  newest        0.12.0  https://github.com/morzecrew/morzer/releases/tag/v0.12.0

  0.11.0 is running and no longer supported; 0.12.0 is the newest release
  upgrade with
    install.sh --version 0.12.0 --require-signature \
      --dir /usr/local/bin
```

It asks GitHub for the newest published release, skipping drafts,
prereleases and any release that publishes no archive for this platform: a
release ships its macOS archive only once it has run on a Mac, and its Windows
one only once it has run on Windows, so the newest for a Mac can be an older
release than the newest for Linux. Whether this one is still supported is
read against the newest release whatever it carries, the only one
SECURITY.md supports, so a Mac already on the newest release it has can be
told it is no longer supported, with nothing to update to until a newer
release ships its archive. Asking is the consent, so no setting gates it. It
needs no installation. Under `--json` the answer is `data.check`, and its
`outdated` says whether to act on it.

To have `doctor` and the console ask as well, an installation has to consent,
because the scheduled `doctor`, and the console as it starts, would otherwise
contact GitHub unprompted:

```sh
morzer config set manager.check=true
```

From then on `doctor` runs `manager.version`. It warns while a newer manager is
published, and the scheduled run notifies any target that takes warnings. The
[console](the-console.md#settings) checks once as it starts where
any installation on the machine has the setting. Without it, the check reports
"not checked" and asks nobody.

## Upgrading

Read the release notes of the version you are moving to. Then run the binary
the units run, by its path: `sudo` searches its own `PATH`, which can find a
different `morzer`. Every unit names it:

```sh
systemctl cat <product>.service | grep ExecStart
sudo /usr/local/bin/morzer self-update
```

```text
morzer 0.12.0 -> 0.13.0
  path    /usr/local/bin/morzer
  notes   https://github.com/morzecrew/morzer/releases/tag/v0.13.0
  locked  demo, wiki
```

It downloads the newest release for this platform, checks its signature against the key compiled
into this binary, and its post-quantum signatures, when it carries them, against
the [post-quantum root](../get-started/installation.md#checking-the-post-quantum-root)
compiled in beside it. Then it runs the new binary once, and swaps it in while
it holds every installation's lock. An operation in progress anywhere on the machine refuses
it; run it again once that finishes. `--to 0.13.1` pins a version, and
`--dry-run` downloads, verifies and runs the new binary, then stops before it
takes any lock or replaces anything. On a machine without the internet,
download the release's archive for that machine's platform (on amd64 Linux,
`morzer_${VERSION}_linux_amd64.tar.zst`, on a Mac,
`morzer_${VERSION}_darwin_arm64.tar.zst`, and on Windows,
`morzer_${VERSION}_windows_amd64.zip`), `SHA256SUMS` and
`SHA256SUMS.minisig`, and `SHA256SUMS.sigs`, which each release from 0.26.0 on
has, into one
directory elsewhere, carry them over, and run
`morzer self-update --from <directory>`. The
[command reference](../reference/commands.md#self-update) has the refusals.

It replaces the binary it was run as. When an installation's units run another
copy, it says so and leaves them on it, so run the copy the units name.

On Windows, run `morzer self-update` from a terminal opened with **Run as
administrator**. Windows will not replace a running `morzer.exe`, so the
update moves it aside to `morzer.exe.old`, which the next `morzer` to start
removes. A manager started before the update can still be running the old
file; until it ends, the next `self-update` is refused, exit 4, and says so.
A scheduled task whose trigger fires between those two renames finds no
`morzer.exe` and does not start, so once the swap is done `self-update` runs
each installation's catch-up, as the start at boot does: a backup, update,
fleet publish or `doctor` that came due meanwhile starts once, and the command
waits for it to end.

The [console](the-console.md#settings) runs the same command:
once a check found a newer morzer, `Update morzer` in its `Settings` reviews
`self-update --to <version>`, runs it, and offers to restart the console into
the new binary.

### With the install script

The install script is the other way, and the only one for going back.

1. Find the binary the units run. Every unit names it by path:

    ```sh
    systemctl cat <product>.service | grep ExecStart
    ```

2. Install the release into that binary's directory, here `/usr/local/bin`:

    ```sh
    curl -fsSL https://morzecrew.github.io/morzer/install.sh \
      | sudo sh -s -- --version 0.31.0 --require-signature --dir /usr/local/bin
    ```

    Name the directory step 1 printed, whatever it is.

On Windows, run `install.ps1` again from a terminal opened with **Run as
administrator**, naming the folder the tasks run `morzer.exe` from,
`%ProgramFiles%\morzer` unless it was installed elsewhere:

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File install.ps1 -Version <version> -RequireSignature -Dir "$env:ProgramFiles\morzer"
```

`install.ps1` replaces a `morzer.exe` already in place with the same two
renames, and runs no catch-up after them: a scheduled task whose trigger fires
in between does not start, and waits for its next trigger. To start each one
that came due meanwhile, run the start at boot for each installation from the
same terminal; it converges the installation, then runs the catch-up:

```powershell
morzer --product <product> apply --startup
```

`--dir` matters. Left to itself, the script picks `/usr/local/bin` or
`~/.local/bin`. A manager installed anywhere else would get a second copy, and
the units would go on running the old one. `doctor`'s remedy and
`version --check` both name the directory of the binary that ran them.

## Let an authority do it

A machine that follows an authority's documents can be updated by one:
`morzer config set sync.allow_manager=on` on each installation lets a document
[name the least morzer](../reference/desired-state.md#naming-the-least-morzer)
the machine runs. No timer updates morzer without such a document.

## What happens to what is running

- **The units need nothing.** They name the path, which is unchanged, so the
  next timer to fire runs the new manager. The next `apply`, `start` or `update`
  reconciles the units anyway.
- **An operation already running finishes on the old binary.** Replacing the
  file does not touch a process that has it open.
- **Every installation whose units name this binary moves at once.** One
  binary normally serves them all
  ([several installations](several-installations.md)). An installation whose
  units name another copy keeps running that copy until it is upgraded too.
- **State moves forward only across a schema change.** When the new manager
  brings a newer installation schema, it migrates an installation's state the
  next time it writes it. From then on an older manager refuses that state at
  exit 9, "written by a newer manager", rather than misreading it. The
  changelog's upgrade notes say when the schema changes.
- **Statements go under each installation's prefix after 0.22.0.** A newer
  manager pushes each statement to
  `attestations/<product>/<installation-id>/` on a target, and still reads
  those an older one pushed directly below `attestations/`, so a target not
  marked prefix-only needs nothing. On a target marked prefix-only, give its
  credential `List` on `attestations/<product>/<installation-id>`, as
  [the machine's policy](../reference/objects-on-a-target.md#the-machine)
  does, then run `morzer attest push` once; until then `doctor` reports the
  statements as not pushed. The flat copies stay. A machine with
  [`retention.attestations_remote`](../reference/attestations.md#on-the-backup-targets)
  set removes its own, oldest first, from a target not marked prefix-only,
  when its journal or its directory names them; no manager removes the rest.
  They are the objects directly below `attestations/`; everything one level
  deeper is an installation's prefix. Before removing them with the store's
  own tools, note that a statement a machine no longer holds, because
  `retention.attestations` removed it there, has its only copy among them,
  and run `morzer attest push` on each machine afterwards.
- **A machine that follows an authority keeps its fleet row readable.** It
  writes the row in the schema the authority's documents say it reads, until
  the row needs a newer one. Update the authority's manager first all the
  same: see [updating morzer on the authority and the machines](managing-from-elsewhere.md#updating-morzer-on-the-authority-and-the-machines).
- **The operation journal stops growing without bound.** From the first
  operation the new manager runs, `operations.jsonl` keeps each operation's
  last record and the newest finished facts runs
  [`retention.operations`](../reference/parameters.md) allows, `1000` unless
  set. On a machine that refreshes its facts often, that first operation
  rewrites a file of tens or hundreds of megabytes once. The facts runs it
  drops go to `operations-<YYYY-MM>.jsonl.zst` beside it, which `history
  --limit 0` and `history <id>` read. The journal's format is unchanged, so an
  older manager still reads it, but not its archive: going back, its
  `history` does not list the archived runs, and its `installation remove`
  deletes the archive instead of keeping it beside the removed journal. It
  also deletes the compressed journals earlier removals left,
  `operations-removed-<operation-id>.jsonl.zst`; copy them elsewhere first to
  keep them.
- **A facts run's attestations are bounded too, by default.** From the first
  facts run the new manager runs, only the statements of the newest finished
  facts runs `retention.operations` allows stay, on this machine and on each
  backup target, and the newest that succeeded; see
  [a facts run's statements](../reference/attestations.md#a-facts-runs-statements).
  A machine with a long history removes a thousand a facts run until it is
  within the count, so a year of them at one every five minutes takes about
  nine hours. Every other operation's statement is kept as before. To keep more,
  set `retention.operations` higher before upgrading.

## Going back

`self-update` refuses an older release. Going back means running the install
script again with the older `--version`.
If the newer manager changed the installation schema and has since written an
installation's state, the older one refuses that state. Read the release notes
before upgrading rather than planning to undo it.

Backups move forward the same way. morzer 0.22 and earlier refuse a backup a
later manager took, which stores its components compressed: `restore` and
`backup verify` say it was written by a newer manager, and `backup list` leaves
it out, so retention does not count it and `doctor` may report no recent backup.
