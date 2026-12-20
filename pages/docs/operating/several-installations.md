---
title: Several installations
icon: lucide/layers
summary: One machine can hold more than one installation — what they share, how to say which one you mean, and what to expect when they collide
---

# Several installations on one machine

A machine can run more than one installation, and always could. Every path is
keyed by the product name — `/etc/demo`, `/var/lib/demo`, `/run/demo`,
`/opt/demo` — the deployment lock lives under the product's own manager
directory, and the systemd units are named per product. Two installations
never contend for anything the manager owns.

What they do share is the host: one Docker daemon, one port space, one
filesystem, one set of CPUs. morzer does not pretend otherwise. This page is
about making that sharing legible rather than preventing it.

Two installations of one release read its variables under the release's name,
`DEMO_DATA_DIR` in both, each with its own paths in them, so the bundle needs no
change to run twice.

A machine runs a product from one tree only. The Compose project, the Quadlet
unit directory, a launchd label and a Windows service are named by the product,
or by its release, and never by the tree, so a tree under the hidden `--root`
flag and the machine's installation of the same product would act on each
other's containers, units or services, and read each other's secrets. `init`, `apply`, `start`, `update`, `rollback`,
`restore` and `task run` refuse, exit 3, while the runtime holds the product's
containers, stopped ones included, or its units or services, for an
installation in another tree, naming that tree; so does every render of the
secrets. `stop`, `restart`, `status` and `installation remove` do not, so
removing one of the two is the way out.

The daemon's image store is shared too. Two installations of one product, or
two products built on one base image, hold the same images under the same
names. `release prune` in one installation removes a pruned release's images
only when no release left in *any* installation names them, so a prune here
never costs another installation a rollback target. See
[`release prune`](../reference/release-commands.md#release-prune).

## What is on this machine

```sh
morzer ls
```

```text
PRODUCT  RELEASE    MODE  UNITS  ID                               PATH
demo     1.4.0                5  inst_01K2Z9QW8ERT6YH3VXNBM5CDFG  /etc/demo
sandbox  1.5.0-rc1  dev       0  inst_01K2ZA4M7XDJ3Q8VTNB2RW6HSE  /etc/sandbox
```

Read from the state files alone: no Docker call, no lock, no network. That is
deliberate — the moment somebody most needs to know what a machine is running is
the moment the daemon is wedged, and a listing that needed the daemon would be
unavailable exactly then.

`morzer installation list` is the same command under its long name.

| Column | What it is |
| --- | --- |
| `PRODUCT` | The name every path, unit and Compose project derives from |
| `RELEASE` | The version the state records as current, or `none` |
| `MODE` | `dev` for a sandbox; blank for a production installation |
| `UNITS` | How many systemd units this installation manages; `0` after `init --install-units=false`, and `unknown` when the supervisor could not be read |
| `ID` | The installation's id, whole, which `restore --confirm` asks for; never dropped or cut short on a narrow terminal |
| `PATH` | Where its configuration lives |

`morzer ls --json` gives the id as `installation_id`, and adds `schema_version`
per row. The schema version is absent from the table on purpose: it matters on
one day in a hundred, and a terminal's width is scarcer.
`units` is `null` there when the count could not be read — zero is a real answer
and a supervisor nobody could ask is not one.

### An installation it cannot read

A row whose state will not load says `unreadable` and the reason is printed
underneath:

```text
PRODUCT  RELEASE     MODE  UNITS  ID                               PATH
demo     1.4.0                 5  inst_01K2Z9QW8ERT6YH3VXNBM5CDFG  /etc/demo
legacy   unreadable            5                                   /etc/legacy

✗ legacy
  installation state at /var/lib/legacy/manager/installation.json is invalid:
  installation was written by a newer manager (schema 9, this manager reads 5)
```

A directory in `/etc` that this process cannot open at all is a different case
again. It is listed as `not counted`, with a warning rather than a failure:

```text
credstore  not counted        unknown                                   /etc/credstore

! credstore
  cannot be read by this process, so it is not counted as an installation;
  re-run as root if it is one
```

`/etc/<product>` is `0750` and owned by root, and so are several of the host's
own directories — `/etc/credstore`, `/etc/wireguard`. An unprivileged process
cannot tell one from the other, so morzer does neither of the two obvious wrong
things: it does not refuse to run (which would make every non-root invocation
fail on a real machine), and it does not count them (which would tell an
operator with one deployment that they have four). It says what it could not
look at, and `morzer ls` is where that belongs — an empty-looking listing that
does not mention them is the misleading answer.

An `/etc` that cannot be read **at all** is an error, because that is the
manager's own root rather than one directory inside it.

An installation whose *state* will not load is listed rather than skipped. The
moment an installation's state breaks is the moment it must not look absent — and
the row carries nothing this manager could not read, because a `mode` or a
`release` reported out of a state file it does not understand would be a guess
presented as a fact.

### What is running

```sh
morzer ls --status
```

Adds a `SERVICES` column of running-out-of-total, at the cost of one runtime
query per installation. Each query is bounded at five seconds on its own, so one
unresponsive daemon costs that row and no other:

```text
PRODUCT  RELEASE    MODE  UNITS  SERVICES  ID                               PATH
demo     1.4.0                5  3/3       inst_01K2Z9QW8ERT6YH3VXNBM5CDFG  /etc/demo
sandbox  1.5.0-rc1  dev       0  unknown   inst_01K2ZA4M7XDJ3Q8VTNB2RW6HSE  /etc/sandbox

! sandbox
  services: timed out after 5s
```

The counts are read **without** taking the deployment lock. A listing that
blocked behind a running update would be useless exactly when somebody is
watching one; the price is that a row can be a moment out of date, and the
output says so.

## Saying which installation you mean

With one installation, nothing has to be said: the manager finds it. With two or
more, a command that acts on an installation refuses rather than guessing.

```text
$ morzer status
error: this machine has 2 installations, so --product is required
hint:  demo, sandbox — pass `--product demo`, or `--config /etc/demo/installation.yaml`; `morzer ls` lists them
```

Guessing is the one thing it must not do. An operator who typed `morzer update`
on the wrong deployment finds out during the downtime.

Three ways to say it, in precedence order:

| Source | Rank | Notes |
| --- | --- | --- |
| `--config <path>/installation.yaml` | 1 | Selects the layout the file sits in. This is what the generated systemd units pass. |
| `--product <name>` | 1 | The ordinary spelling. |
| `MORZER_PRODUCT` | 2 | For a shell session pinned to one installation. |
| Discovery | 3 | Used only when exactly one installation exists. |

`--config` and `--product` **share** rank 1, and passing both is refused rather
than resolved:

```text
$ morzer --config /etc/demo/installation.yaml --product sandbox status
error: --product sandbox and --config /etc/demo/installation.yaml name different installations
hint:  pass one or the other
```

The exception is agreement: if both name the same installation, the command
proceeds. Somebody who spelled one deployment two ways has said one thing twice.

`MORZER_PRODUCT` is *not* in that exclusion — a flag overrides it, which is what
makes it usable in the case it exists for:

```sh
export MORZER_PRODUCT=sandbox
morzer status                       # sandbox
morzer --product demo status        # demo, just this once
```

!!! note "It does not reach your timers"

    The generated systemd units pass `--config`, which outranks the variable. An
    operator who exports `MORZER_PRODUCT` globally has not redirected their
    backup or update timers, and should not expect to have.

There is deliberately no `morzer use <product>` that writes a selection to disk.
That is kubectl's context, and its failure mode is why people wrap kubectl in
scripts that print the context in the prompt: a mutable global that decides which
deployment a destructive command hits. A variable dies with the shell that set
it.

### A shell pinned to one installation

Most commands need root, and `sudo` resets the environment, so an exported
`MORZER_PRODUCT` does not reach `sudo morzer status`. `morzer shell` sets it
after `sudo` instead:

```sh
sudo morzer shell demo              # a root shell pinned to demo
morzer status                       # demo
exit                                # the pin ends with the shell
```

By default the shell is root's, not yours. The same reset sets `SHELL` and
`HOME` from root's account, and `morzer shell` starts `$SHELL` in the
environment it was given, so you get root's login shell reading root's rc
files. A sudo policy that keeps either variable with `env_keep` changes that;
`sudo env` shows what yours passes. If root's shell is bash and yours is zsh,
you get bash with root's prompt, and none of your plugins. `morzer` adds
`MORZER_PRODUCT` and nothing else; it never sets `PS1` or `PROMPT`.

To start your own shell with your own rc files, ask `sudo` to keep those two
variables:

```sh
sudo --preserve-env=HOME,SHELL morzer shell demo
```

That starts the shell your `SHELL` names, which is normally your login shell.
If you start zsh from a bash login, `SHELL` still names bash, and bash is what
runs; `chsh` changes the login shell, and with it `SHELL` at your next login.

Your sudo policy decides whether you may, and where it does not, `sudo`
refuses the command. To see what it passes on your machine, before relying on
it:

```sh
sudo --preserve-env=HOME,SHELL env | grep -E '^(HOME|SHELL)='
```

Both lines should name your home and the shell you mean to start.

!!! warning "Root then runs your shell's configuration"

    Everything your rc files do, they now do as root, for every command in that
    shell:

    - **Your `PATH`.** rc files often put directories you can write, such as
      `~/.local/bin`, ahead of the `PATH` that `sudo` passed, its `secure_path`
      where one is set. `morzer` finds `docker` and `sops` through `PATH`, so a
      program there with either name runs as root.
    - **Your Docker configuration.** With your `HOME`, registry logins come from
      your `~/.docker/config.json`, for `morzer` and for the `docker compose` it
      runs, and so does the Docker context `docker compose` talks to. Outside
      the shell, `sudo morzer` reads root's.
    - **Root-owned files in your home.** Shell history, completion dumps and
      prompt caches written as root, which your own shell then cannot update.
    - **Fewer completions in zsh.** zsh's `compaudit` treats completion
      directories owned by another user as insecure, so as root it skips the
      ones in your home, and oh-my-zsh warns about them at every start.
    - **Code you can write, run as root.** Whatever can change your rc files or
      the plugins they load gets root the next time you start this shell,
      without your sudo password.

A shell's rc files overwrite a prompt set from outside, which is why `morzer`
sets none. To see the pin in the prompt, add a line to the rc file of the
shell that runs: root's under plain `sudo`, yours with `--preserve-env`:

```sh
PS1='${MORZER_PRODUCT:+[$MORZER_PRODUCT] }'"$PS1"                     # bash
setopt PROMPT_SUBST; PROMPT='${MORZER_PRODUCT:+[$MORZER_PRODUCT] }'$PROMPT  # zsh
```

powerlevel10k rebuilds `PROMPT` before every prompt, so the zsh line does not
survive it. A custom segment does. For example, in `~/.p10k.zsh`:

```zsh
# Example: show the pin as a powerlevel10k segment.
function prompt_morzer() {
  [[ -n $MORZER_PRODUCT ]] && p10k segment -f 208 -t "$MORZER_PRODUCT"
}
typeset -g POWERLEVEL9K_LEFT_PROMPT_ELEMENTS=(morzer $POWERLEVEL9K_LEFT_PROMPT_ELEMENTS)
```

### The commands that answer anyway

Not everything needs an installation. These run on a machine with three of them
and no selection, because they are about the host, a file, or an installation
they name themselves:

`morzer ls` · `morzer version` · `morzer init` · `morzer doctor` ·
`morzer installation import` · `morzer release new` · `morzer release verify` ·
`morzer release pack` · `morzer release build` · `morzer release archive` ·
`morzer release push` · `morzer release index`

`morzer release show ./bundle` joins them, because the argument decides: a
directory is inspected without an installation, while `release show` and
`release show 1.4.0` read this installation's store and are refused like
anything else.

`doctor` is the interesting one: it runs its machine-scope checks, reports them,
and refuses the rest by name. Taking the diagnostic away at the moment the
diagnosis is "you have two installations" would be exactly the wrong time.

## What `doctor` says about the neighbours

Two checks, both read-only, both warnings and never failures — a machine with
several installations is a supported arrangement, and a `doctor` that failed on a
supported arrangement would teach everyone to ignore `doctor`.

**`machine.installations`** counts them, and warns about the one arrangement
nothing else reports: an installation whose state will not load while units may
be installed. systemd starts it on every boot and the manager cannot tell it
anything. A unit count that could not be read counts as "may have them" — a
failed read is not evidence that there are none.

**`machine.ports`** warns when two installations declare the same host port,
on the same protocol and on addresses that overlap:

```text
! no two installations publish the same port
  two installations want the same host port: 18080/tcp (demo on every address, sandbox on every address)
  they cannot both run; change one release's port parameter with
  `morzer --product <name> config set`, or keep only one started
```

Two on 443 at different addresses, or one on 53/udp and one on 53/tcp,
collide with nobody. The rule is in [Ports](../reference/manifest.md#ports).

They cannot both run. Without this check the second one's `apply` fails inside
Compose with a message about a port already in use — true, and silent about the
neighbour holding it, which sends an operator looking for a stray process with
`ss -tlnp`.

It reads what each release *declares* it needs, resolved against that
installation's own parameters, not what is bound right now. The collision matters
before either is started, which is exactly when nothing is listening and a probe
would report all clear.

The usual fix is a parameter:

```sh
morzer --product sandbox config set http_port=18081
morzer --product sandbox apply
```

## Taking one off the machine

```sh
morzer --product demo installation remove --force --confirm <installation-id>
```

This removes one installation and nothing of another. Every path, unit and lock
it touches is derived from `demo`. The images it removes are only those that no
release of *any* installation names, the same rule `release prune` follows. A
glob typed by hand, such as `/etc/systemd/system/demo*`, also matches
`demo-admin`'s units.

By default the data, and the keys that read it, stay on the machine.
`--backup` takes a backup first and removes nothing if it fails. See
[`installation remove`](../reference/installation-commands.md#installation-remove)
for what goes and what stays.

## What is deliberately not here

**No `--all`.** There is no `morzer update --all`, and there will not be. Three
installations have three releases, three compatibility gates and three windows of
downtime; a command that updated all of them would be a loop with one exit code
and no way to say which one failed. That loop belongs in a shell script, where
its failure handling is yours.

**No isolation between installations.** They share a daemon, a port space and a
disk. Making them not share those is a container-per-installation design, which
is a different product. What ships instead is the `machine.ports` check above,
and the fact that everything the manager owns is already keyed by product.

**No renaming.** The product name is the paths, the Compose project, the unit
names and the comment on every secret recipient. Changing it is a migration, not
a flag: export, `init` under the new name, import, restore.

**No machine-level registry file.** Which installations exist is read off the
filesystem: `morzer ls` lists each `/etc/*/` that holds an `installation.yaml`.
A second index would be one more thing to keep in
sync — wrong precisely when a machine had been rebuilt by hand, which is when
somebody is reading it.

## Related

- [`morzer ls`](../reference/installation-commands.md#installation-list) — the command surface
- [Recovering a lost machine](recovering-a-lost-machine.md) — rebuilding one installation
- [`installation remove`](../reference/installation-commands.md#installation-remove) — taking one off the machine
- [Changing configuration](changing-configuration.md) — `config set`, which is how a port moves
