# network-change · #474, a change that re-creates networks fails half-way and wedges its rollback

On branch `network-change` from `main` at `d8c6cb27`. Fixes #474: a `config
set` whose parameter changes two Compose networks' options can fail after
Compose has already re-created one of them, when a container of another
project is attached to the other. The rollback's `up --force-recreate` then
fails to disconnect a container that is no longer connected, and the
installation is left at requires-manual-intervention. No RFC governs it; the
decisions it needs were put to the author with the plan and ruled on
2026-11-30.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-11-30

**Step 0, measured before any code.** On real Docker: two networks with
`driver_opts`, a container of another project attached to one, a repeated
`config set` of the parameter that changes both. Confirm both orders #474
describes and the exact Compose and Docker errors, and record them here.

| File | Change |
|---|---|
| `internal/ports/runtime.go`, `compose`, `quadlet`, `test/fakes` | `NetworkAttachments(ctx, cfg, networks)`: each container attached to the named networks and the project it belongs to. |
| `internal/lifecycle/ops/config.go` | Before `recreate-services`: networks whose resolved definition changes between the old and new configuration; refuse when one has a container outside this project's services, naming it and the network, with a hint to disconnect it. The compensation removes the affected services' containers (`compose rm --stop --force`) before `up --force-recreate` with the old values. |
| `internal/lifecycle/ops/apply.go`, `update.go` | The same refusal before a release starts services whose networks' options change. |
| `test/suite`, docker-tagged tests | The refusal; a forced half-done change whose rollback completes. |
| `pages/docs`, `CHANGELOG.md` | `config apply` / `config set` docs; `### Fixed`. |

### Decisions this plan needs

1. Which remedy. Lean: both — the refusal for the known cause, the robust
   rollback for any other way a network change fails half-way.
2. Where the refusal runs. Lean: `config apply`'s re-create, and `apply` and
   `update` when a release changes a network's options.
3. The port. Lean: `NetworkAttachments`, implemented on Quadlet through
   `podman network inspect`; the `rm` before the rollback is Compose-only,
   since Quadlet starts a new container on every start.
4. What counts as foreign. Lean: any container that is not one of this
   project's services, another Compose project's or a bare `docker run`'s.

### Rulings, 2026-11-30

The author ruled "record leans" on 2026-11-30, so each lean stands.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-11-30T20:42:54Z
attempt: 1
claim: a re-create that changes a network's options runs up --force-recreate with nothing checking what else is attached, and its compensation runs the same against containers Compose has already disconnected
evidence: internal/lifecycle/ops/config.go:382-430
action: decided
proposal: ASSUMED — a re-create refuses before touching anything when a network whose definition changes has a container outside this project's services attached, naming it; and the compensation removes the affected services' containers before up --force-recreate with the old values
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-11-30T20:42:54Z
attempt: 1
claim: apply and update also run up over a configuration whose networks' options may change, and hit the same refusal from Docker
evidence: internal/lifecycle/ops/apply.go:1167
action: decided
proposal: ASSUMED — the same refusal runs before apply and update start services whose networks' options change
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-11-30T20:42:54Z
attempt: 1
claim: the runtime port has no way to say which containers are attached to a network
evidence: internal/ports/runtime.go:26
action: decided
proposal: ASSUMED — the runtime port gains NetworkAttachments, each attached container and its project, on Compose and on Quadlet through podman network inspect; any container that is not one of this project's services is foreign; the rm before the rollback is Compose-only
```

**Drift count: 0.**

## Step 0, measured 2026-11-30

Docker 29.7.2, Compose 5.5.1, Podman 6.1.1. A throwaway project, `mz474`, of
two services, `gate` on `egress` and `edge` on `edge` and `egress`, and both
networks setting `com.docker.network.driver.mtu` from one variable; a
container of no project, `mz474-guest`, attached to `mz474_edge`.

- **Every change fails while the guest is attached.** Seven `up
  --force-recreate` runs with a new MTU, seven with exit 1 and `error while
  removing network: network mz474_edge has active endpoints
  (name:"mz474-guest" ...)`. Compose 5.5.1 removes the two networks together,
  so `mz474_egress` may already be gone, and its containers disconnected,
  when the removal of `mz474_edge` fails.
- **The rollback wedges some of the time.** `up --force-recreate` with the
  old MTU completed after six of the seven and failed after the first, with
  `Error response from daemon: container b9df442a... is not connected to the
  network mz474_egress`, and on every retry after it. The issue's order.
- **Removing the containers first lets it complete.** `compose rm --stop
  --force gate edge` and then `up --force-recreate` with the old MTU: exit 0,
  both networks back at 1400.
- **The wedge reproduces on demand.** Up at 1400, `docker network disconnect
  mz474_egress mz474-gate-1`, then `up --force-recreate` at 1450 fails with
  the same `is not connected to the network mz474_egress`; with `rm --stop
  --force` first it exits 0.
- **Compose says which networks it would re-create without touching any.**
  `docker compose --progress json --dry-run up -d gate edge` at a new MTU
  writes `{"id":"Network mz474_edge","status":"Working","text":"Removing"}`
  for each network on stderr, by Compose's own comparison with the live
  network; at the same MTU, none. The containers and networks were as before.
  The guest does not fail the dry run.
- **Docker reports what is attached and whose it is.** `docker network
  inspect mz474_edge` lists `mz474-edge-1` and `mz474-guest`; the
  `com.docker.compose.project` label is `mz474` on the first and empty on the
  guest.
- **A Quadlet network is never re-created.** The generator renders a
  `.network` file as `ExecStart=/usr/bin/podman network create --ignore --opt
  mtu=1400 systemd-mz474`: an existing network is kept as it is, whatever the
  file now says, so nothing attached can stop a start.

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-11-30T20:50:39Z
attempt: 1
claim: the ruled port method takes the networks to inspect, so the lifecycle layer would have to say which change, comparing the old configuration with the new; start-services, which apply and update share, has no old configuration, and only Compose knows which differences make it re-create a network
evidence: `docker compose --progress json --dry-run up -d gate edge` at a new MTU: {"id":"Network mz474_edge","status":"Working","text":"Removing"}
action: decided
proposal: ASSUMED — refines the third ruling: NetworkAttachments(ctx, cfg, services) reports each container outside the project attached to a network that bringing up those services would re-create, which the adapter learns from Compose's own dry run of that up and from docker network inspect; optional and type-asserted, like DefinitionDrifter; a dry run that fails leaves the start unchecked and says so, since the up that follows meets the same refusal it would have reported
```

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-11-30T20:50:39Z
attempt: 1
claim: the third ruling has Quadlet implement the check through podman network inspect, and a Quadlet .network file is created with --ignore, so an existing network is never re-created and nothing attached to it can stop a start
evidence: `QUADLET_UNIT_DIRS=<dir> /usr/lib/systemd/system-generators/podman-system-generator --user --dryrun` on a .network file: ExecStart=/usr/bin/podman network create --ignore --opt mtu=1400 systemd-mz474
action: decided
proposal: ASSUMED — refines the third ruling: Quadlet does not implement NetworkAttachments, having no re-create for anything attached to stop
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-11-30T20:50:39Z
attempt: 1
claim: the first ruling has the compensation remove the affected services' containers before up, and the runtime port has no operation that removes a service's containers without taking the project down
evidence: internal/ports/runtime.go:26
action: decided
proposal: ASSUMED — UpOptions gains RemoveFirst, which removes the named services' containers before creating them, and config apply's compensation sets it; Compose runs rm --stop --force first, and Quadlet, whose every start runs a new container, has nothing to remove
```

**Drift count: 0.**

## Building, 2026-11-30

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-11-30T20:55:52Z
attempt: 1
claim: checked where apply and update first start a container, an update whose migration is a hook is refused at start-services after migrate has passed the point of no return, so the refusal leaves the new release half-applied; a dry run simulates the pull of an image not yet local and fetches nothing, so the check can run before the pull
evidence: `go test ./test/suite -run TestUpdateRefusesANetworkAnotherProjectIsOn` with the check before the first start: update failed at step "start-services", after step "migrate" made it impossible to roll back
action: decided
proposal: ASSUMED — refines the second ruling: the check runs in validate-runtime, which every apply, update and rollback passes before anything starts, so it refuses before a migration or a pull; config apply's re-create checks its own services
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-11-30T20:55:52Z
attempt: 1
claim: the check runs in validate-runtime, and rollback passes there too, which the second ruling does not name
evidence: internal/lifecycle/ops/apply.go:843
action: decided
proposal: ASSUMED — a rollback is refused the same way, before anything starts; it would meet the same refusal from the daemon half-way through
```

**Drift count: 0.**

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-11-30T20:56:26Z
attempt: 1
claim: validate-runtime is also the settings change that re-applies and a task's, so both are checked, a task against every network of the project rather than only the ones its service brings up
evidence: internal/lifecycle/ops/task.go:343
action: decided
proposal: ASSUMED — a task and a settings re-apply are refused the same way; a network whose definition has diverged with another project's container on it fails the next apply whatever runs first, so the refusal names a real fault, and narrowing a task's check to its service is left until one is refused for a network it does not use
```

**Drift count: 0.**

## Built, 2026-12-01

- `ports.NetworkInspector.NetworkAttachments(ctx, cfg, services)` and
  `ports.NetworkAttachment`; the Compose adapter runs `--dry-run up --detach`
  of the same services with `COMPOSE_PROGRESS=json`, reads each `Network
  <name> Removing` line in JSON or plain, inspects those networks, and
  reports every attached container `compose ps --all` does not list. A
  project it cannot list fails the call rather than naming its own. The fake
  answers from `Attachments`. Quadlet implements neither.
- `UpOptions.RemoveFirst`: Compose runs `rm --stop --force <services>` before
  the up. Set by config apply's compensation only; `restart --recreate` and
  the forward re-create pass false.
- `refuseForeignAttachments` in `ops`: a `RuntimeError` naming each container
  and network, hinting at the disconnect and that no container was touched;
  a runtime that cannot answer leaves a detail line and the start goes ahead.
  Called from config apply's `recreate-services` with its services, marking
  the step refused so the undo re-creates nothing, and from
  `validate-runtime` with the whole project.
- Red first: the Compose adapter's tests did not compile before
  `NetworkAttachments` existed. Four suite tests failed before the ops
  change: `TestConfigSetRefusesANetworkAnotherProjectIsOn`,
  `TestApplyRefusesANetworkAnotherProjectIsOn` and
  `TestUpdateRefusesANetworkAnotherProjectIsOn` with no error, and
  `TestAFailedConfigSetRemovesTheContainersBeforePuttingThemBack` with the
  undo not removing first. The update test then failed a second way with the
  check before the first start, which moved it to `validate-runtime`
  (attempt 1 above). The docker test reproduces the wedge itself before
  showing `RemoveFirst` gets past it.
- Twelve sabotage runs, each red, each file restored from git: `Up` ignoring
  `RemoveFirst` (the unit test and the docker test), the undo without it, a
  refusal that never refuses, the project's own containers counted as
  another's (the unit test and the docker test), plain progress unread,
  config set unchecked, `validate-runtime` unchecked, a failure to list the
  project's containers swallowed, the refusal not marked, and a runtime that
  cannot answer refusing the start.
- `go test ./...` passes, and with the docker tag the Compose runtime,
  re-create and start contracts, `TestComposeUp*` and both new docker tests
  pass against Docker 29.7.2 and Compose 5.5.1.
- `go vet` with and without the docker tag, golangci-lint (0 issues; with the
  docker tag, only the issues `prune_images_docker_test.go` and
  `env_delivery_docker_test.go` already had), `just docs-check` (52 pages,
  184 checks), runtimecheck (19 known mentions, 0 runtime branches) and the
  changelog validator (220) pass.

**Drift count: 0.**

## Review of #475, 2026-11-30

The "Built" heading above reads 2026-12-01; in UTC it was 2026-11-30.

Measured on Docker 29.7.2 and Compose 5.5.1, with throwaway projects
`mz474av` and `mz474nn`:

- **Removing a container loses its anonymous volume.** A service with
  `volumes: ["/data"]`, a file written there: after `up --force-recreate` it
  reads `kept`; after `rm --stop --force` and `up --force-recreate`, `can't
  open '/data/f': No such file or directory`. RemoveFirst lost it.
- **Reconnecting clears the wedge and keeps the volume.** Up at 1400,
  `docker network disconnect mz474av_egress mz474av-gate-1`: `up
  --force-recreate` at 1450 fails with `is not connected to the network
  mz474av_egress`; `docker network connect mz474av_egress mz474av-gate-1`
  and the same up exits 0, both networks at 1450, the file still there.
- **After a real half-done change it does no harm.** Ten changes from 1400
  to 1450 with a container of no project on `mz474av_edge`, each failing:
  five left `mz474av_egress` missing and five left it at 1400 with the
  services' containers disconnected. Each container was reconnected to every
  network its service declares that exists and it was not on, and the undo at
  1400 exited 0 every time with the file kept. A missing network is created
  by the up and needs nothing.
- **A stopped container is not in `network inspect`.** `.Containers` lists
  only running ones, so a stopped container read from it looks disconnected;
  the container's own `.NetworkSettings.Networks` keeps every network it is
  configured on, stopped or not.
- **Compose's resolved configuration names each service's networks.**
  `config --format json`: a service with no `networks:` has `{"default":
  null}`, one with `network_mode: host` has none, and the top-level
  `networks` maps each key to its `name`.
- **Found, not addressed here.** Re-creating only some of the services that
  share a network whose options change fails whatever the check says: Compose
  disconnects only the named services' containers, and the daemon refuses to
  remove the network the project's own unnamed container is on (`network
  mz474av_egress has active endpoints (name:"mz474av-edge-1" ...)`). The undo
  puts it back.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-11-30T21:48:36Z
attempt: 2
claim: the first ruling has the undo remove the affected services' containers before creating them, and removing a container loses its anonymous volume, which a re-create carries over to the container replacing it
evidence: `docker compose rm --stop --force gate && docker compose up -d --force-recreate --wait && docker compose exec gate cat /data/f`: can't open '/data/f': No such file or directory
action: decided
proposal: ASSUMED — supersedes the attempt-1 RemoveFirst entry and departs from the first ruling's removal: UpOptions.Reconnect connects each of the services' containers to every existing network its service declares and its own record does not list, before the up, so the up's re-create of a network can disconnect it and replaces the container with its volumes; Compose only, as RemoveFirst was
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-11-30T21:48:36Z
attempt: 2
claim: the check is a snapshot, so a container that attaches between the dry run and the up still fails a start half-way, and update's undo brings the previous release up with no recovery for a container left disconnected
evidence: internal/lifecycle/ops/update.go:1486
action: decided
proposal: ASSUMED — extends the first ruling: update's undo reconnects as config set's does, so every undo of a start that touches networks gets past a container a failure left disconnected; the check refuses what it can see, and the undo recovers either way
```

**Drift count: 0.**

### Built, attempt 2

- `UpOptions.Reconnect` replaces `RemoveFirst`. Before the up, Compose reads
  the project's containers, each one's own `.NetworkSettings.Networks`, the
  networks each service declares in `config --format json`, and the networks
  that exist, and runs `docker network connect` for each declared network
  that exists and the container is not on. A `compose run` container, a
  service not named, and a network that does not exist are left alone. Best
  effort: the up that follows reports what it still cannot do.
- config set's undo and update's undo (`restorePreviousRuntime`) set it; no
  forward start does.
- Red first: the Compose adapter's tests did not compile before `Reconnect`
  existed, and `TestAFailedUpdateReconnectsWhenItBringsThePreviousReleaseBack`
  failed with "the undo brought 1.2.0 back without reconnecting". The docker
  tests now write to the anonymous volume first:
  `TestAReconnectGetsPastADisconnectedContainer` reproduces the wedge, then
  gets past it with the file kept, and `TestAReconnectWithTheNetworkMissing`
  covers a network the failure removed.
- Nine sabotage runs, each red, each file restored from git: `Reconnect`
  ignored (the unit tests and the docker test), the removal put back (the
  docker test, on `cat: can't open '/data/f'`), the container's own record
  unread, a missing network connected, a run container reconnected, the
  services not filtered, config set's undo and update's undo each without it,
  and a network's key taken for its name.
- `go vet` with and without the docker tag, `go test ./...`, golangci-lint (0
  issues; with the docker tag only the issues two other files already had),
  `just docs-check` (52 pages, 184 checks), runtimecheck (19, 0 branches),
  the changelog validator (220), and with the docker tag the Compose runtime,
  re-create and start contracts, `TestComposeUp*` and the three network tests
  pass against Docker 29.7.2 and Compose 5.5.1.
- The changelog entry and the reference no longer say the refusal precedes
  every failure: it sees only what is attached when it runs, and the undo
  recovers either way.

**Drift count: 0.**

## Compose 2 on the runners, 2026-11-30

CI's container suites failed `TestNetworkAttachmentsAgainstARealCompose` on
04dcc119: no attachment found. The GitHub runner's image (ubuntu-24.04,
20261122) carries Docker Compose 2.38.2; step 0 measured 5.5.1. In 2.38.2,
`removeDivergedNetwork` (`pkg/compose/create.go:1416-1449` at `v2.38.2`) emits
only `progress.RemovedEvent`, text `Removed`, after the removal, where 5.5.1
also emits `Removing` first; and its plain writer prefixes a dry run's lines
with `DRY-RUN MODE -` (`pkg/progress/plain.go:42-48`). The parser read only
`Removing`. It now takes either, and strips the prefix;
`TestNetworkAttachmentsReadsCompose2Progress` failed for both shapes before.
Read from Compose's source rather than run, so CI is the proof on 2.38.2.

The same run's `TestRuntimeContract_Compose/every_log_line_names_the_container_that_wrote_it`
failure, a timestamp read as `\x00\x002026-11-30T23:01:30…`, is in log reading
this branch does not touch.

**Drift count: 0.**

## Review of #475, round 3, 2026-12-01

A reconnect loses the endpoint's settings. Measured on Docker 29.7.2 and
Compose 5.5.1, a project of `web` and `peer` on one network: before,
`nslookup web` from `peer` answers; after `docker network disconnect` and
`docker network connect` of `web`, its aliases are `[]` and `web` no longer
resolves; a plain `up -d` keeps the container (`Running`) and the name stays
unresolved; `up -d --force-recreate` restores `["mz474al-web-1","web"]` and
the answer. Update's undo passes `ForceRecreate` only when the release says
so, so it could bring a release back with a service its peers cannot reach.

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-01T00:15:56Z
attempt: 3
claim: docker network connect gives the endpoint none of the aliases or static addresses Compose gives it, and an up without --force-recreate keeps the reconnected container as it is, so the undo succeeds with a service its peers cannot resolve by name
evidence: `docker inspect mz474al-web-1 --format '{{json (index .NetworkSettings.Networks "mz474al_app").Aliases}}'` after a reconnect: []; after up --force-recreate: ["mz474al-web-1","web"]
action: decided
proposal: ASSUMED — an up that reconnected any container force-recreates, so Compose recreates every endpoint with its own settings; a re-create keeps anonymous volumes, which removal did not
```

**Drift count: 0.**
