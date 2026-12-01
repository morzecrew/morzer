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
evidence: logs/network-change.md:147
action: decided
proposal: ASSUMED — supersedes #475's ruling (logs/network-change.md, attempt 1, "Quadlet implements nothing"): Quadlet implements NetworkAttachments through podman network inspect for the networks whose files changed, and the start is refused before anything stops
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
