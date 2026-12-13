# quadlet-network · #477, a changed .network file never changes the existing Podman network

On branch `quadlet-network` from `main` at `5ee79778`. Fixes #477: a
Quadlet `.network` unit runs `podman network create --ignore`, so a change
to the file's options rewrites the unit and keeps the existing network as it
was, while the change reads as applied. No RFC governs it; the decisions it
needs were put to the author with the plan and ruled on 2026-12-01.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-12-01

**Step 0, measured before any code.** On Podman 6.1.1, rootless, through the
generator and the user's manager: stopping the container units on a network,
`podman network rm` (never `-f`), restarting the network's unit and starting
the containers applies a new MTU; `network rm` refuses while a container of
no installation is attached; and `podman network inspect` lists what is
attached.

| File | Change |
|---|---|
| `internal/adapters/runtime/quadlet/lifecycle.go`, `volumes.go` | `Up`: a `.network` file that differs from the installed one has its containers stopped, the network removed, its unit restarted, and the containers started. |
| `internal/adapters/runtime/quadlet` | `NetworkAttachments` through `podman network inspect` for the networks whose files changed: each container that is not this installation's own. |
| Tests | Unit tests; a real-Podman test where the runtime can run one. |
| `pages/docs`, `CHANGELOG.md` | The Quadlet and parameters references; `### Fixed`. |

### Decisions this plan needs

1. Re-creating. Lean: stop every container unit on the network, `podman
   network rm` without `-f`, restart the network unit, start them.
2. Detecting a change. Lean: the new `.network` file differs from the
   installed one; one changed under an older manager goes unseen until the file
   changes again.
3. The check. Lean: Quadlet implements `NetworkAttachments`, superseding
   #475's ruling that it implements nothing.
4. PRs. Lean: this one alone; #476 is its own.

### Rulings, 2026-12-01

The author ruled "record leans" on 2026-12-01, so each lean stands.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T01:14:46Z
attempt: 1
claim: a changed .network file rewrites its unit, but the unit is RemainAfterExit and active and its podman network create runs with --ignore, so the existing network keeps its old options while the change reads as applied
evidence: internal/adapters/runtime/quadlet/lifecycle.go:36
action: decided
proposal: ASSUMED — Up re-creates a network whose .network file differs from the installed one: it stops every container unit on it, removes the network without -f, restarts the network unit and starts them; a change made under an older manager goes unseen until the file changes again
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T01:14:46Z
attempt: 1
claim: #475 ruled that Quadlet implements no NetworkAttachments because it never re-creates a network; once it does, a container of another installation on the network would make the removal fail half-way
evidence: .telltale/logs/network-change.md:147
action: decided
proposal: ASSUMED — supersedes #475's ruling (.telltale/logs/network-change.md, attempt 1, "Quadlet implements nothing"): Quadlet implements NetworkAttachments through podman network inspect for the networks whose files changed, and the start is refused before anything stops
```

**Drift count: 0.**

## Step 0, measured 2026-12-01

Podman 6.1.1, rootless, systemd user manager. Throwaway units under
`$XDG_RUNTIME_DIR/containers/systemd/mz477/`: `mz477-net.network` with
`Options=mtu=${MZ_MTU}`, `mz477-app.container` joining it, each with a drop-in
reading a parameter file, as the adapter installs them. All removed after.

- **A changed value is not applied.** `ExecStart=/usr/bin/podman network create
  --ignore --opt mtu=${MZ_MTU} systemd-mz477-net`, `Type=oneshot`,
  `RemainAfterExit=yes`. Started at 1400; the parameter file set to 1450,
  daemon-reload, the container unit restarted: the network still 1400 and its
  unit still `active`. The value is in the parameter file, not the
  `.network` file, so the file is unchanged.
- **Stop, remove, restart applies it.** The container unit stopped (Quadlet
  removes its container), `podman network rm systemd-mz477-net` (rc 0),
  `systemctl --user restart mz477-net-network.service` (rc 0): MTU 1450; the
  container unit started on it (rc 0).
- **`network rm` refuses a container of no installation, running or not.**
  With `mz477-guest` (`podman run --network systemd-mz477-net`) attached:
  `Error: "systemd-mz477-net" has associated containers with it. Use -f to
  forcibly delete containers and pods: network is being used`, rc 2, the
  network kept at 1400. The same with the guest stopped, and with one only
  `podman create`d.
- **`podman network inspect` lists running containers only.** Its
  `.Containers` (id to `{name}`) named `systemd-mz477-app` and the running
  guest, and nothing for the stopped or created one, which `network rm`
  still refuses for. `podman ps --all --filter network=systemd-mz477-net
  --format '{{.Names}}'` named the app and the created guest.
- **A drop-in label reaches the network when it is created.** A
  `[Network] Label=dev.morzer.definition=abc123` drop-in rendered
  `--label dev.morzer.definition=abc123` into `ExecStart`; the existing
  network kept no label (`--ignore`); after remove and restart, `{{index
  .Labels "dev.morzer.definition"}}` read `abc123`. A network Quadlet
  created without one carries no labels at all.

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-01T01:20:31Z
attempt: 1
claim: the ruling compares the .network file with the installed one, and a parameter a network's options name changes the parameter copy, not the file, so the #474 shape, a network_mtu parameter, would never be applied
evidence: `systemctl --user cat mz477-net-network.service`: ExecStart=/usr/bin/podman network create --ignore --opt mtu=${MZ_MTU} systemd-mz477-net
action: decided
proposal: ASSUMED — departs from the second ruling: a network's definition is hashed as a container's is, its text and the value of every variable it names, and carried as the dev.morzer.definition label its drop-in sets; Up re-creates an existing network whose label differs, so a changed value is seen; one without the label counts as changed, since the quadlet runtime is unreleased and no installation predates the label
```

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-01T01:20:31Z
attempt: 1
claim: the third ruling reads the attached containers through podman network inspect, which lists running containers only, while podman network rm refuses for a stopped or created one too
evidence: `podman network inspect systemd-mz477-net --format '{{range $id, $c := .Containers}}{{$c.Name}} {{end}}'` with mz477-guest2 created: systemd-mz477-app only; `podman ps --all --filter network=systemd-mz477-net --format '{{.Names}}'`: systemd-mz477-app mz477-guest2
action: decided
proposal: ASSUMED — refines the third ruling: NetworkAttachments reads each network's containers with podman ps --all --filter network=, and reports every one whose name is not a container of the installation's units, before or after the change
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T01:20:31Z
attempt: 1
claim: an Up of named services re-creates a changed network whatever the services, and the installation's other containers on it must stop for the removal
evidence: internal/adapters/runtime/quadlet/lifecycle.go:46-57
action: decided
proposal: ASSUMED — every container of the installation on a network being re-created is stopped and started again, named or not, as #476 widens a Compose up to every service on the network
```

**Drift count: 0.**

## Built, 2026-12-01

- `changedNetworks` (`internal/adapters/runtime/quadlet/networks.go`): the
  bundle's networks that exist, from `podman network ls`, whose
  `dev.morzer.definition` label, read with `podman network inspect`, is not
  the definition their text and values now give; `definition` with no env
  file, as `install` now hashes every non-container unit. A network's drop-in
  carries `[Network] Label=dev.morzer.definition=<hash>`.
- `Up` reads them before installing anything, and after the reload
  `recreateNetworks` stops the installation's container units on each (by
  `podman ps --all --filter network=`), runs `podman network rm` without
  `-f`, restarts the network unit, and the stopped services are started with
  the others, named or not. A refused removal fails the Up naming the network,
  with a hint to find what is on it.
- `NetworkAttachments`: for each changed network, every container on it whose
  name is not a container of the installation's units, declared or installed.
  The services named are not read, since Up re-creates every changed network.
- Red first: four of the seven unit tests in `networks_internal_test.go`
  failed against a stub (the re-create, the failed removal, the drop-in label,
  the attachments); the two leaving a network alone passed, as nothing was
  re-created yet. The real-Podman tests in `test/suite/network_podman_test.go`
  (tag `podman`) pass on Podman 6.1.1: a value change re-creates the network
  at the new MTU with the service on it running again though the Up named the
  other; and a created guest is reported, the Up then fails naming the network
  and leaves it at 1400.
- Nine sabotage runs, each file restored: no re-create (unit and Podman red),
  stopped services not started (both), removal by `-f` (unit), every label
  matching (both), no label in the drop-in (both), the installation's own
  containers counted as another's (both), running containers only (Podman),
  every network checked (unit), and networks the bundle does not declare
  inspected, which stayed green until `TestUpLeavesANetworkNotCreatedYet` was
  given an unrelated network, and then went red.
- `go vet` with no tag and with `docker` and `podman`, `go test ./...`,
  golangci-lint (0 issues; with the `podman` tag, only the `contextcheck`
  issue `env_delivery_podman_test.go` already had), `just docs-check` (52
  pages, 184 checks), runtimecheck (19 known mentions, 0 runtime branches) and
  the changelog validator (220).
- Not verified: Podman 5.3, the floor. `ps --filter network=`, `network rm`
  refusing an attached container and a `.network` file's `Label=` are older
  than it, but were run on 6.1.1 only.

**Drift count: 0.**

## Review of #479, round 1, 2026-12-01

A one-shot's container is on its network only while it runs. Measured on
Podman 6.1.1 with `mz477-job.container` (`Type=oneshot`, `Exec=sleep 4`,
`Network=mz477-net.network`), removed after: while the unit was
`activating`, `podman ps --all --filter network=systemd-mz477-net` listed
`systemd-mz477-job running` and `podman network rm` refused with `has
associated containers with it`; after it exited the listing was empty and the
unit `inactive`; its `ExecStart` carries `--rm` and `--replace`. A run's copy
is named `<product>-<service>-run-<id>` (`oneshot.go`, `base`).

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T02:02:26Z
attempt: 2
claim: Up stops the installation's containers on a changed network before it learns that a container that is not the installation's is on it, and a refused removal then leaves those containers stopped
evidence: internal/adapters/runtime/quadlet/networks.go:129-157
action: decided
proposal: ASSUMED — Up lists what is on every changed network before it installs or stops anything, and refuses as the check before the start does when anything but the installation's services is on one; it lists again before stopping; a removal Podman still refuses, the last guard, has the services it stopped started again before the Up fails
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T02:02:26Z
attempt: 2
claim: a one-shot of the installation, a migration or a task, running on a changed network would be stopped under it and not started again, since Up never starts a one-shot
evidence: `podman ps --all --filter network=systemd-mz477-net --format '{{.Names}} {{.State}}'` while mz477-job.service was activating: systemd-mz477-job running; after it exited: nothing
action: decided
proposal: ASSUMED — a one-shot's container, the declared unit's or a run's copy, is not one of the installation's services: it is reported by NetworkAttachments and refuses the change as another container would, and is never stopped; the change runs again once it has finished, when its container is gone
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T02:02:26Z
attempt: 2
claim: recreateNetworks stops the installed units of an earlier release on the network, and only the current bundle's services were started again, so with RemoveOrphans false a service that ran before stays stopped
evidence: internal/adapters/runtime/quadlet/lifecycle.go:115-120
action: decided
proposal: ASSUMED — every unit stopped for a network is started again; a unit RemoveOrphans removes is gone before the network is re-created, so its container is not on it to be stopped
```

**Drift count: 0.**

### Corrections, round 1

- **The plan's step 0 (line 25)** expected `podman network inspect` to list
  what is attached. It lists running containers only (step 0 above); what is
  attached is read with `podman ps --all --filter network=`.
- **Evidence of the first ruling's entry (line 56)**, `lifecycle.go:36`, is
  `Up`'s signature and does not show the claim. The claim rests on the unit
  the generator renders, recorded in step 0: `systemctl --user cat
  mz477-net-network.service` gave `ExecStart=/usr/bin/podman network create
  --ignore --opt mtu=${MZ_MTU} systemd-mz477-net`, `Type=oneshot`,
  `RemainAfterExit=yes`.
- **Evidence of the third step-0 entry (line 141)**, `lifecycle.go:46-57`, is
  `Up`'s selection of the services it names. What the entry decided is at
  `internal/adapters/runtime/quadlet/lifecycle.go:64-128`: the changed networks
  read and checked whatever services are named, the re-create, and every
  service stopped for it started again.

**Drift count: 0.**

### Built, round 1

- `Up` lists what is on every changed network before it writes or stops
  anything, and refuses with the message the check before the start gives;
  `recreateNetworks` lists again before the stops and refuses the same way;
  a removal Podman refuses has the services stopped started again
  (`startAgain`) before the Up fails, with any failure to start them joined
  to it.
- `services` counts no one-shot, so a one-shot's container on a changed
  network, the declared unit's or a run's copy, is reported and refuses the
  change, and is never stopped.
- Every unit stopped for a network is started again, a still-installed unit
  of an earlier release included.
- Red first: four tests against the code at `17c0bad9` (the refusal before
  stopping, the services started again after a refused removal, both one-shot
  cases, the installed service), and the real-Podman assertion that a refused
  Up leaves the service running (`no such object` for its container before).
- Five sabotage runs, each red, each file restored: no check before install,
  no look before the stops, nothing started again after a refused removal,
  one-shots counted as services, only declared services started again.

**Drift count: 0.**

## Review of #479, round 2, 2026-12-01

A running one-shot of the installation was refused as "a container of
another project", with a hint to disconnect it, which would break the
migration or task. Under Compose the same case exists. Measured on Docker
29.7.2 and Compose 5.5.1 with a throwaway project `mz479c`, removed after: a
`docker compose run -d app sleep 60` container,
`mz479c-app-run-6e5f7cddf878`, sits on `mz479c_app` with
`com.docker.compose.oneoff=True`; `docker compose ps --all` lists it, so the
check counted it as the project's own and reported nothing; with the network's
MTU changed, `up --force-recreate` failed with `network mz479c_app has active
endpoints (name:"mz479c-app-run-6e5f7cddf878" ...)` and left `mz479c-app-1`
exited. Compose 2.38.2's `ps --all` includes one-offs too
(`pkg/compose/ps.go`, `oneOffInclude` when `All`), and its
`removeDivergedNetwork` stops none (`oneOffExclude`).

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T02:27:36Z
attempt: 3
claim: a one-off run of the installation on a network a start re-creates, a Quadlet one-shot or a compose run container, blocks the removal as another project's container does, but disconnecting it would break a migration or a task, and Compose's check did not report it at all
evidence: `docker compose up -d --force-recreate` with mz479c-app-run-6e5f7cddf878 attached: network mz479c_app has active endpoints (name:"mz479c-app-run-6e5f7cddf878" ...)
action: decided
proposal: ASSUMED — ports.NetworkAttachment carries OneOff for a container of one of the project's own one-off runs; Compose reports a run container on a network it would re-create with it, by its com.docker.compose.oneoff label, and Quadlet a one-shot's or a run copy's container; the refusal, one function in ports that the lifecycle and the Quadlet adapter both give, names a one-off as the installation's and says to wait for it to finish, and keeps saying to disconnect another project's
```

**Drift count: 0.**

## Review of #479, round 4, 2026-12-01

Both measured on Podman 6.1.1 with the tests that now pin them, in
`test/suite/network_podman_test.go`.

- **A one-shot labels a network with values its unit does not read.** Up at
  MTU 1400; the services stopped, the network unit stopped and the network
  removed; a one-shot run with 1450 had the network unit create the network,
  at 1400, read from the parameter copy, which a one-shot after the first Up
  leaves as it is (`oneshot.go`, `parameters: first`), while `install`
  hashed the label from 1450. The next Up at 1450 left it at 1400:
  `TestQuadletANetworkAOneShotCreatesIsReCreatedByTheNextUp`, expected 1450,
  actual 1400.
- **A network whose NetworkName= changed is never re-created.** Up with
  `NetworkName=<product>-a`, then the file set to `<product>-b` and Up again:
  the service stayed on `<product>-a`, and `<product>-a` was still there:
  `TestQuadletARenamedNetworkTakesItsContainersAlong`. `changedNetworks` looks
  only under the declared name, which does not exist yet, and the network unit
  is active, so the new one is never created.

```divergence
decision: unlisted
grade: UNLISTED
class: drift
at: 2026-12-01T03:09:11Z
attempt: 4
claim: the label was decided to be a network's definition, its text and the value of every variable it names, so that it says what the network was created from; on a path that leaves the parameter copy as it is, install hashed the caller's values, which the network unit does not read, and a network created there carried a label it was not created from
evidence: internal/adapters/runtime/quadlet/oneshot.go:65-69
action: decided
proposal: ASSUMED — a network is labelled with the values its unit reads: the caller's when the copy is written, and the copy's own, read back from it, when it is not
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T03:09:11Z
attempt: 4
claim: a network file whose NetworkName= changed exists under its installed name only, which the comparison by label never looks at, and its unit is active, so the network under the new name is never created and the containers stay on the old one
evidence: internal/adapters/runtime/quadlet/networks.go:51-67
action: decided
proposal: ASSUMED — a declared network whose installed file of the same name gave it another name counts as changed whenever the old one exists: what is on the old one refuses or is stopped, the old network is removed, and the unit creates the new one; a file renamed whole is left as before, its containers re-created onto the new file's network by their changed definitions, and the old network left as RemoveOrphans leaves an orphan's
```

**Drift count: 1.**

## Review of #479, round 6, 2026-12-01

A rename can fail after `Up` has installed the new files: the orphan removal,
the renamed stop, the reload, and in the re-create the look before the stops,
a stop, the removal Podman refuses, or the unit's restart
(`internal/adapters/runtime/quadlet/lifecycle.go:99-124`). The next Up reads
the new file as installed, so the old name was never looked at again:
`TestARetryAfterAFailedRenameStillFindsTheOldNetwork` failed with the retry
removing nothing. Podman finds a network by a label's key, and reads both
labels: `podman network ls --filter label=dev.morzer.file` listed only the
labelled one of two networks, and `podman network inspect --format
'{{.Name}}|{{index .Labels "dev.morzer.definition"}}|{{index .Labels
"dev.morzer.file"}}'` gave `mz477-lab-a|h1|mz477-x.network` and `mz477-lab-b||`.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T09:55:26Z
attempt: 5
claim: round 4 found a renamed network through the installed file, which a rename that fails after the install replaces, so a retry never finds the old network and its containers start on a network nothing creates
evidence: `podman network ls --filter label=dev.morzer.file --format '{{.Name}}'` with mz477-lab-a labelled and mz477-lab-b not: mz477-lab-a
action: decided
proposal: ASSUMED — supersedes the way round 4 finds a renamed network (attempt 4): each network carries the dev.morzer.file label, the file its unit created it from; one carrying a declared file's name under a name that file no longer gives counts as changed, whatever is installed, so a retry finds it; putting the earlier files back on a failure was not chosen, since a failure there would lose the name again; a network created before the label is not found this way, the quadlet runtime being unreleased
```

### Correction, round 6

The attempt-4 entry on a renamed network ends at "an orphan's". The full
proposal: a declared network whose installed file of the same name gave it
another name counts as changed whenever the old one exists: what is on the old
one refuses or is stopped, the old network is removed, and the unit creates the
new one; a file renamed whole is left as before, its containers re-created onto
the new file's network by their changed definitions, and the old network is
left behind, as RemoveOrphans leaves an orphan's network behind.

**Drift count: 1.**

## Review of #479, round 7, 2026-12-01

`TestUpReCreatesARenamedNetworkCreatedWithoutTheFileLabel`: a network
created before networks carried `dev.morzer.file`, under the name its
installed file gave it, was no longer found once round 6 replaced the
installed-file check with the label: the Up removed nothing.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T10:35:34Z
attempt: 6
claim: round 6 found a renamed network only by its file label, so a network created before the label, whose installed file gave it the old name, is no longer found
evidence: internal/adapters/runtime/quadlet/networks.go:61-110
action: decided
proposal: ASSUMED — refines attempt 5: a renamed network is found both ways, by the file label, which survives a failed attempt, and by the name the installed file of the same name gave it, which covers a network created before the label; the two are joined, each network once
```

**Drift count: 1.**
