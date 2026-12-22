---
title: Installing morzer
icon: lucide/download
summary: Getting the binary onto a machine, and what it needs from that machine
---

# Installing morzer

morzer is a single static binary with no runtime dependency on the machine's
libc. Getting it is a download and a checksum.

## The script

On a machine that will run installations, install it for root:

```sh
curl -fsSL https://morzecrew.github.io/morzer/install.sh | sudo sh -s -- --version 0.28.0
```

It resolves the archive for this machine's architecture, checks the checksum
against the release's own `SHA256SUMS`, checks the signature when `minisign` is
installed, installs one file, and puts the prefix on `PATH` if it is not there
already. Then it tells you what it did.

Without `sudo`, it installs into `~/.local/bin` for you alone. That copy is
enough to write and check bundles with `release new` and `release verify`, and
it is not one an installation can run: `sudo` keeps a `PATH` of its own and
does not find it, and the manager [refuses](#running-as-root) units that would
run it.

!!! warning "Unpacking needs `zstd` on the machine"

    Releases are `tar.zst`, and GNU tar's `--zstd` runs the `zstd` binary as a
    filter rather than decompressing on its own — so a machine without it cannot
    unpack a release however new its tar is. `apt install zstd`, `apk add zstd`
    or `dnf install zstd`, and `brew install zstd` on a Mac.

    An installed server usually has it — on Debian and Ubuntu the initramfs
    tooling pulls it in. Container images mostly do not: of
    `debian:bookworm-slim`, `ubuntu:24.04`, `rockylinux:9`, `alpine:3.20` and
    `fedora:41`, only Fedora ships it.

    `--print-only` reports whether this machine has it, and reports it before
    anything is downloaded. Without it the script still downloads, checksums and
    verifies the archive, then refuses at the last step and names this.

```sh
# See everything it detected and would do, and change nothing.
curl -fsSL https://morzecrew.github.io/morzer/install.sh | sh -s -- --print-only

# A production runbook: pin the version, and refuse to install unsigned.
curl -fsSL https://morzecrew.github.io/morzer/install.sh \
  | sudo sh -s -- --version 0.28.0 --require-signature

# Somewhere else, without touching a startup file.
curl -fsSL https://morzecrew.github.io/morzer/install.sh \
  | sudo sh -s -- --version 0.28.0 --dir /opt/morzer/bin --no-modify-path
```

`sh -s --` is how arguments reach a script that arrived on stdin. `MORZER_VERSION`
and `MORZER_INSTALL_DIR` do the same job for a runbook that would rather set
environment variables than get that incantation right.

| Option | |
| --- | --- |
| `--version X.Y.Z` | The release to install. Without it, the newest published release — resolved once, then printed. A prerelease is installed when you name it and never when it is inferred. |
| `--dir PATH` | Where to install. Default: `/usr/local/bin` when writable, otherwise `$HOME/.local/bin`. |
| `--digest sha256:…` | Bytes you are asserting. Checked before `SHA256SUMS`, and a mismatch is fatal. |
| `--require-signature` | Refuse to install when `minisign` is missing or the signature does not verify. |
| `--no-verify-signature` | Skip the signature check, and say so. Refused together with `--require-signature`. |
| `--no-modify-path` | Never edit a startup file; print the block instead. |
| `--completions` / `--no-completions` | Force shell completions on or off. On by default at a terminal, off in a build. |
| `--shell NAME` | Override the shell detected from `$SHELL`. |
| `--print-only` | Print what it detected and would do. Changes nothing. |

With `minisign` installed, a release that publishes no signature installs with
a warning. A signature the server has and the download cannot fetch — a server
error, a dropped connection, a redirect off https — stops the install, since the
checksum alone comes from the same place as the archive. `wget` cannot tell the
two apart, so on a machine without `curl` either one stops it.

Every download stays on https: one that a redirect takes to plain http stops
the install, through `curl` or `wget`. `wget` follows such a redirect, so the
script reads back the response headers it prints with `-S`, discards the
download and names where it was sent. A `wget` that prints none, as wget2
does, is not trusted, and the script asks for `curl`.

What it never does: run `sudo` on its own initiative — if the prefix needs root
it prints the command to re-run and exits non-zero — install anything but
`<dir>/morzer`, or leave a partial download behind.

Running it again over an existing binary is how the manager is upgraded. Pass
`--dir` the directory of the binary the units run — see
[Upgrading the manager](../operating/upgrading-the-manager.md). It takes the
lock `morzer self-update` takes on that directory, with `flock`, or `perl` on a
Mac, and refuses while another install or a `self-update` holds it.

### Reading it first

Piping a script into a shell means running what a server chose to send. The
criticism is correct in general, and the answer here is that everything the
script does is also documented below, and that you can read it before running
it:

```sh
curl -fsSLO https://morzecrew.github.io/morzer/install.sh
less install.sh
sh install.sh --print-only
sh install.sh --version 0.28.0
```

The same file is at
[`raw.githubusercontent.com`](https://raw.githubusercontent.com/morzecrew/morzer/main/install.sh)
— swap `main` for a tag to pin the script itself — and it ships as an asset of
every release, covered by that release's `SHA256SUMS`. So the script that
verifies the archive is itself verifiable against the file it teaches you to
check.

## On a Mac

An installation on a Mac needs Apple silicon, Docker Desktop, FileVault, and a
release whose vendor made it for one. What it is, and how it is weaker than one
on a Linux server, is in [Platforms](../explanation/platforms.md).

1. In Docker Desktop's settings, under Advanced, allow the default Docker
   socket. The manager reaches the engine through `/var/run/docker.sock`,
   which Docker Desktop creates only then.
2. Under Resources, File sharing, add `/opt`, where the manager unpacks
   releases. Docker Desktop does not share it by default.
3. Turn FileVault on, in System Settings, Privacy & Security. Rendered secrets
   and the machine's age identity are on disk on a Mac, and `init` refuses
   without it.
4. Install morzer for root, naming the prefix:

    ```sh
    curl -fsSL https://morzecrew.github.io/morzer/install.sh \
      | sudo sh -s -- --version <version> --dir /usr/local/bin
    ```

    `<version>` is a release that ships a macOS archive; the script names the
    release it was given when that one has none. Without `--dir`, a Mac
    without `/usr/local/bin` gets a copy under `$HOME`, which an installation
    cannot run. `sudo` keeps your `PATH`, so the script runs the tools on it,
    Homebrew's `zstd` among them.

5. Install `sops` for root, into `/usr/local/bin`, and not with Homebrew:

    ```sh
    SOPS=3.13.3
    BASE=https://github.com/getsops/sops/releases/download/v${SOPS}
    curl -fsSLO ${BASE}/sops-v${SOPS}.darwin.arm64
    curl -fsSLO ${BASE}/sops-v${SOPS}.checksums.txt
    grep " sops-v${SOPS}.darwin.arm64\$" sops-v${SOPS}.checksums.txt | shasum -a 256 -c -
    sudo install -m 0755 sops-v${SOPS}.darwin.arm64 /usr/local/bin/sops
    ```

    Root runs a tool it finds by name only from a directory that only root
    can change. Homebrew's prefix belongs to the user who installed Homebrew,
    so the manager refuses a `sops` it finds only there, and names it.

6. Check the machine:

    ```sh
    sudo morzer doctor
    ```

A binary that carries a browser's quarantine attribute is killed when it runs,
exit 137. Download with `curl`, as the script does, or take the attribute off
the installed binary with `sudo xattr -d com.apple.quarantine
/usr/local/bin/morzer`.

## On Windows

morzer is built for Windows 10 1809 and later, on amd64. It keeps everything under `%ProgramData%\morzer`, which only SYSTEM and
Administrators can read or write, so every command that opens it runs from a
terminal opened with **Run as administrator**. A release's services run there
under the `scm` runtime, as [running on Windows](../operating/running-on-windows.md)
describes.

1. Open PowerShell with **Run as administrator**.
2. Download the install script and run it, naming the release:

    ```powershell
    irm https://morzecrew.github.io/morzer/install.ps1 -OutFile install.ps1
    powershell -NoProfile -ExecutionPolicy Bypass -File install.ps1 -Version 0.28.0 -RequireSignature
    ```

    It creates `%ProgramData%\morzer` with that access list before it
    downloads anything, installs `morzer.exe` into `%ProgramFiles%\morzer`, and
    adds that folder to the machine's `PATH`, refusing while another install
    or a `self-update` is replacing `morzer.exe` there. Installs into
    different folders take turns at the `PATH` edit; one kept waiting more
    than 10 seconds stops with `morzer.exe` in place, and running it again
    adds the folder. `-RequireSignature` needs
    `minisign` on `PATH`. Without the flag, a machine without `minisign` gets
    the checksum checked and a warning that the signature was not.
    `-NoModifyPath` leaves `PATH` alone, `-Dir` installs elsewhere, and
    `-PrintOnly` says what it would do and changes nothing. `Get-Help
    .\install.ps1 -Detailed` lists every parameter. A folder that anyone but
    SYSTEM, Administrators and TrustedInstaller can write, that holds a file or
    folder directly inside it they can write, or that sits in a folder they
    could replace, is refused for `-Dir`: it goes on the machine's `PATH`, and
    morzer's scheduled tasks run as SYSTEM.

3. Put `sops.exe` beside `morzer.exe`. morzer looks for it in its own folder
   first, whoever runs it, so the tasks that run as SYSTEM find it there:

    ```powershell
    $sops = '3.13.3'
    $base = "https://github.com/getsops/sops/releases/download/v$sops"
    irm "$base/sops-v$sops.amd64.exe" -OutFile sops.exe
    irm "$base/sops-v$sops.checksums.txt" -OutFile sops.checksums.txt
    $want = ((Select-String -Path sops.checksums.txt -Pattern " sops-v$sops.amd64.exe$").Line -split ' ')[0]
    if ((Get-FileHash sops.exe).Hash -ne $want) { throw 'sops.exe does not match its checksum' }
    Move-Item sops.exe "$env:ProgramFiles\morzer\sops.exe"
    ```

4. Turn BitLocker on for the volume that holds `%ProgramData%\morzer`.
   Decrypted secrets and the machine's age identity are on disk on Windows,
   and `init` refuses without it.
   [`secrets.disk-encryption`](../reference/commands.md#on-windows) names
   the commands that turn it on.
5. Open a new terminal, as administrator, and check it runs:

    ```powershell
    morzer version
    ```

A `%ProgramData%\morzer` that already exists and that anyone but SYSTEM and
Administrators can write is refused, before anything is downloaded, and never
repaired: whoever could write it may have left something there. Move it
aside, check what it holds, and run the script again.

A release ships a Windows archive only when its acceptance run has passed on
Windows 11; 0.27.0 is the first. For a release without one, `install.ps1`
says the release publishes no `windows/amd64` archive.

## In GitHub Actions

A workflow that builds or tests a bundle installs morzer with the action in this
repository:

```yaml
- uses: morzecrew/morzer/actions/setup@<tag or commit>
  with:
    version: 0.28.0
```

It runs the script above, at the ref you call the action at, as
`--version <version> --require-signature --no-modify-path --no-completions`
into `$RUNNER_TEMP/morzer`, and puts that directory on `PATH` for the steps
after it. A hosted runner has no `minisign`, so the action installs it first
from its release archive, checked against a digest the action pins, and the
signature is always checked. It then fails unless `morzer version` reports the
version you asked for.

| Input | |
| --- | --- |
| `version` | The release to install, as `X.Y.Z`. Required: a job that installs whatever is newest is one nobody can reproduce. |
| `dir` | Where to install instead of `$RUNNER_TEMP/morzer`. |

Its outputs are `path`, the directory, and `version`, what the binary reports.
It runs on Linux runners only, and needs `curl`, `sha256sum`, `tar` and `zstd`,
which GitHub's Ubuntu runners have; a job container such as `ubuntu:24.04` has
no `curl` or `zstd` until the job installs them.

## By hand

The script is doing this. It stays documented because an operator who wants to
check its work needs to be able to, and because a machine that cannot reach the
site can still install from a release it already has.

```sh
VERSION=0.28.0                           # the release you mean, not "whatever is newest"
ARCHIVE=morzer_${VERSION}_linux_amd64.tar.zst
BASE=https://github.com/morzecrew/morzer/releases/download/v${VERSION}

curl -fsSLO ${BASE}/${ARCHIVE}
curl -fsSLO ${BASE}/SHA256SUMS
curl -fsSLO ${BASE}/SHA256SUMS.minisig
curl -fsSLO https://raw.githubusercontent.com/morzecrew/morzer/main/morzer.pub

minisign -Vm SHA256SUMS -p morzer.pub    # who published it
grep " ${ARCHIVE}\$" SHA256SUMS | sha256sum -c -  # that this is what they published

tar --zstd -xf ${ARCHIVE}                # runs zstd as a filter; install it first
sudo install -m 0755 morzer /usr/local/bin/morzer
```

On a Mac the archive is `morzer_${VERSION}_darwin_arm64.tar.zst`. Check it
with `shasum -a 256 -c -` where the block has `sha256sum -c -`, and unpack it
with `zstd -dc ${ARCHIVE} | tar -xf -`.

Both checks matter and they answer different questions. The signature says a key
you trust produced the checksum file; the checksum says the archive you have is
the one that file describes.

## Checking the post-quantum root

The manager you install carries a post-quantum root, an ML-DSA-87 key, which
every `self-update` after checks a release's post-quantum signatures,
`SHA256SUMS.sigs`, against; each release from 0.26.0 on carries them.
`install.sh` and the steps above check minisign only, so check the root once,
after installing:

```sh
morzer version    # the `pq root` line
```

It must read

```text
cddf7fd67c763fcf7c56ba98f4d8282ae69f116b407b09e92db13afa3c870551
```

the fingerprint that `SECURITY.md` in the repository and each release's notes
publish too, each by a different route than the release mirror. If it differs,
remove the binary and stop.

!!! warning "Not `sha256sum -c --ignore-missing`"

    `SHA256SUMS` covers every architecture's archive, so a plain
    `sha256sum -c SHA256SUMS` fails on the ones you did not download and
    `--ignore-missing` is the usual way around that. It is also the way to make
    the check meaningless: with **no** archive present — a download that failed,
    a typo in the name — `--ignore-missing` skips every line and reports `OK`.

    Pulling this archive's own line out of the file first is one more pipe and
    fails when there is nothing to check.

The version is written out rather than using `/releases/latest/download/…`.
`latest` is a moving target: a runbook written today installs something else
tomorrow, which is the same reason `update.channel` exists and is a decision an
operator makes rather than a default. If you do want the newest release, take
the version from the [releases page](https://github.com/morzecrew/morzer/releases)
and put it in the runbook.

!!! tip "Keep your copy of the public key"

    The key is published in the same repository as the releases it signs, so on
    its own it proves only that the repository was self-consistent. Its value is
    continuity: a release signed by a *different* key than the one you verified
    last time is worth stopping over. Save it the first time.

`linux/arm64` is published alongside `amd64`, and `darwin/arm64` with a
release that has passed the acceptance run on a Mac.

## From source

```sh
git clone https://github.com/morzecrew/morzer
cd morzer
just build          # ./morzer
```

Needs Go 1.27 or newer. `just build-all` cross-compiles both architectures with
a `SHA256SUMS`; the flags match what the release pipeline uses, so a binary you
build from a tag is byte-identical to the published one.

## Shell completion

```sh
morzer completion install
```

Puts the completion script where your shell reads completions from — bash, zsh
and fish — creating the directory if it is missing, and printing anything else
that shell needs. It defaults to `$SHELL`; name one to override.

The install script above runs exactly this command when the install is
interactive and the shell is one of the three, which is why there is no second
copy of these paths written in `sh`: a completion in the wrong directory
produces no error at all, just a Tab key that does nothing.

A shell it cannot place a file for gets the script on stdout instead, and exits
0. The paths are in [`completion install`](../reference/commands.md#completion-install).

## What the machine needs

| Tool | Why | Checked by |
| --- | --- | --- |
| `docker` and `docker compose` | The runtime the manager coordinates. | preflight, `doctor` |
| `sops` | Encrypting and decrypting the secret state. 3.13.3 or later for a hybrid post-quantum age key; an older one warns. | preflight, `doctor` |
| A tmpfs at `/run` | Decrypted secrets are written there. Standard on systemd hosts. | `doctor` |
| FileVault, on a Mac | A Mac has no tmpfs, so decrypted secrets and the age identity are on its disk. | `init`, every render, `doctor` |
| systemd | Optional. Boot-time convergence and scheduled backups. On a Mac, launchd does this; see [Platforms](../explanation/platforms.md#what-runs-at-boot-and-on-schedule). | `doctor` |

The versions a release requires are declared in its manifest, not by the
manager, so a bundle that needs `docker >= 24` says so and preflight enforces
it:

```sh
morzer doctor
```

On a machine with no installation yet, `doctor` still reports whether the tools
are present — which is the question you have before running `init`, not after.

One machine may hold more than one installation: every path, unit and lock is
keyed by the product name. `morzer ls` says what a host is already running,
which is worth asking on a machine somebody else set up — see
[Several installations](../operating/several-installations.md).

## Running as root

The manager writes to `/etc`, `/var/lib`, `/run` and `/opt`, installs systemd
units, and runs release hooks. It expects to be root.

The units run the manager as root, naming the binary by its path, so that
binary has to be one only root can replace: it, and every directory and link
on the way to it, owned by root and writable by no group or other user. `init`, and every operation that
rewrites the units, refuse a copy another user could replace, which is where a
copy installed without `sudo` lives. `doctor`'s `manager.binary` fails on units
that already name one.

To run an installation as your own user instead, with rootless Docker, see
[Running as your own user](../operating/running-as-your-own-user.md). To try it
without being root, or without touching those paths at all, see
[Your first deployment](first-deployment.md) — every managed path derives from a
single prefix, and there is a flag that moves all of them.
