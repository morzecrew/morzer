---
title: Your first deployment
icon: lucide/rocket
summary: From an empty machine to a running product, and how to take it back down
---

# Your first deployment

Fifteen minutes, on a throwaway directory, with nothing installed into the real
`/etc`. What you end up with is a genuine deployment — real containers, real
encrypted secrets, real health checks — that you can delete with `rm -rf`.

## Try it without touching /etc

Every path the manager owns derives from a single prefix, and the hidden
`--root` flag moves all of them — including the absolute configuration targets a
manifest declares. It exists for testing, and it is the fastest way to see what
this does. A tree under it gets no systemd units, launchd jobs or scheduled
tasks, so nothing starts it at boot or runs its schedules.

From a clone of the repository:

```sh
just demo
```

That runs `init`, `status`, `doctor` and `secret list` against the example
bundle in `testdata/bundle/`, writing everything under `tmp/demo/`. Three
variants go further:

```sh
just demo-plan      # what `apply` would do, as a step list with a config diff
just demo-json      # the machine-readable output contract
just demo-recovery  # delete an installation and rebuild it from an offline key
```

Everything below uses the same `--root` so you can follow along without a
dedicated machine. Drop it when you mean it.

## 1. An offline recovery key, first

```sh
morzer secret recipients generate-recovery-key ~/demo-recovery.key
```

It prints a public key and writes the private half at mode `0400`.

**Move the private half somewhere else** — a password manager, an offline drive.
A recovery key stored on the machine it is meant to recover protects nothing,
and this is the one step that cannot be done later: without a second recipient,
losing the machine loses its secrets permanently.

## 2. Create the installation

```sh
morzer --root ./demo init \
    --release ./testdata/bundle \
    --profile embedded \
    --domain demo.example \
    --recovery-recipient age1…
```

At a terminal with something missing, `init` asks instead of refusing, and
prints the equivalent command line when it is done — so the interactive run
produces the script for next time.

Or start from `morzer --root ./demo` on its own. On a machine with no
installation it opens the console on
[setting one up](../operating/the-console.md#setting-up-an-installation): the
same questions, with this command line growing beside them, reviewed with its
`--dry-run` before it runs. The flag form above stays, for scripts.

The example bundle is not signed, so `init` warns that this installation trusts
no signing key. A signed release that ships its key is trusted on first use;
[the key a release ships](../reference/commands.md#the-key-a-release-ships) says
what that does and does not prove.

What it created:

```text
demo/etc/demo/        installation.yaml, secrets.sops.yaml, the machine age key
demo/var/lib/demo/    data, backups, the operation journal
demo/opt/demo/        releases, and the `current` symlink
demo/run/demo/        where decrypted secrets will be rendered
```

It has **not** started anything. That separation is deliberate: a half-finished
install leaves a machine with directories and keys, not with a partially-running
deployment.

## 3. Look before you leap

```sh
morzer --root ./demo apply --dry-run
```

The step list `apply` would run, with each step marked as it would go, and a
diff of any configuration file that would change. Nothing is written.

## 4. Converge

```sh
morzer --root ./demo apply
```

Eleven steps: preflight, decrypt, render secrets, render configuration, validate
the Compose project, pull images, migrate, start, wait for health, smoke test,
record the release.

It is **idempotent**. Run it again and every step reports `skipped (already
satisfied)` — each one answers a question about the world before doing anything,
so a converged system converges to itself in milliseconds.

## 5. Check on it

```sh
morzer --root ./demo status
morzer --root ./demo doctor
```

`status` is what is deployed and whether it is working. `doctor` is read-only
diagnostics with a suggested remedy for every result that is not ok, and it
exits [3](../reference/exit-codes.md) when a check fails — which is what makes
it usable from a monitoring system.

Some results are warnings by design, including the one you will see here: your
`--root` directory is not tmpfs, so decrypted secrets are on disk. That is
correct and expected when trying things out.

For the questions those two do not answer — *what did it say*, *what is it
using*, *what does it think is in the database* — there are four more:

```sh
morzer --root ./demo ps
morzer --root ./demo logs --tail 20
morzer --root ./demo stats
morzer --root ./demo exec app -- ls /var/lib/demo
```

None of them needs to know the Compose project name, which files the profile
selected, or the environment they interpolate. That is the point of them, and
[Looking inside](../operating/looking-inside.md) is the rest of it.

## 6. Take a backup

```sh
morzer --root ./demo backup --reason "before I break something"
morzer --root ./demo backup list
```

The release's own backup hook runs, the result is wrapped in a self-describing
manifest, and the checksums are verified by re-reading what was written.

## Teardown

```sh
docker compose -p demo down
rm -rf ./demo ~/demo-recovery.key
```

This is the one place these pages reach for `docker` directly, and it works here
only because the example's Compose project name happens to equal its product
name. In general it does not — `runtimes.compose.options.project` is the
vendor's to set — which is why everything *read-only* about a running deployment
has a command of its own rather than an instruction to reconstruct the project
by hand.

That is all of it. The whole installation was under one directory, which is what
`--root` is for.

For a real machine, without `--root`, there is no teardown command on purpose:
removing `/etc/<product>` and `/var/lib/<product>` deletes the secret state and
every backup, and a tool that made that a one-liner would eventually make it an
accident.

## Where to go next

<div class="grid cards" markdown>

-   :lucide-arrow-up-circle:{ .lg .middle } **Move to a new release**

    ---

    [:octicons-arrow-right-24: Updating](../operating/updating.md) ·
    [Rolling back](../operating/rolling-back.md)

-   :lucide-key-round:{ .lg .middle } **Manage credentials**

    ---

    [:octicons-arrow-right-24: Secrets](../operating/secrets.md)

-   :lucide-package:{ .lg .middle } **Ship your own product**

    ---

    [:octicons-arrow-right-24: Authoring a bundle](../authoring/index.md)

-   :lucide-book-open:{ .lg .middle } **Understand the design**

    ---

    [:octicons-arrow-right-24: Architecture](../explanation/architecture.md) ·
    [The step engine](../explanation/the-step-engine.md)

</div>
