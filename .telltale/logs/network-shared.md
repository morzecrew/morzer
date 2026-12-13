# network-shared · #476, a change to a network shared with a service it does not re-create always fails

On branch `network-shared` from `main` at `5ee79778`. Fixes #476: a
parameter whose `services` names only some of the services on a network whose
options it changes is re-created with `up --force-recreate <services>`, and
Compose stops and disconnects only those before removing the network, so a
container of another service of the project keeps it in use and the change
can never be applied. No RFC governs it; the decisions it needs were put to
the author with the plan and ruled on 2026-12-01.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-12-01

**Step 0, measured before any code.** On Docker: two services on `egress`,
an `up --force-recreate` of one of them with `egress`'s options changed
fails on the other's endpoint; the same up naming both gets through; the dry
run of the one names the network; and the undo still recovers.

| File | Change |
|---|---|
| `internal/adapters/runtime/compose/compose.go`, `networks.go` | An `Up` of named services whose dry run re-creates a network also names every service declaring that network; the refusal check and the reconnect use the same widened list. |
| Tests | Unit tests on the widening; a docker test of a change naming one of two services on a changed network. |
| `pages/docs`, `CHANGELOG.md` | The parameters reference; `### Fixed`. |

### Decisions this plan needs

1. Where the widening lives. Lean: the Compose adapter's `Up`, so every
   caller is covered; the plan step keeps naming the parameter's services.
2. Which services. Lean: every service declaring the network, the set
   Compose itself stops for a full up.
3. PRs. Lean: this one alone; #477 is its own.

### Rulings, 2026-12-01

The author ruled "record leans" on 2026-12-01, so each lean stands.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-01T01:14:46Z
attempt: 1
claim: an up of named services whose dry run re-creates a network leaves the project's other services on it attached, so Compose cannot remove the network and the change always fails
evidence: .telltale/logs/network-change.md:290
action: decided
proposal: ASSUMED — the Compose adapter's Up widens named services to every service declaring a network the up would re-create, as Compose does for a full up; the refusal check and the reconnect use the widened list; the plan step keeps naming the parameter's services, and the docs say why the others restart too
```

**Drift count: 0.**

## Step 0, measured 2026-12-01

Docker 29.7.2, Compose 5.5.1. A throwaway project, `mz476a`: `gate` on
`egress`, `edge` on `edge` and `egress`, each network's MTU from its own
variable, both at 1400.

- **The dry run of the one service names the network.** `COMPOSE_PROGRESS=json
  docker compose --dry-run up -d gate` at `egress` 1450 writes
  `{"id":"Network mz476a_egress","status":"Working","text":"Removing"}` and
  `…"Done","text":"Removed"}`; with only `edge`'s MTU changed it names no
  network, since `gate` does not use it.
- **The change fails on the other service's endpoint.** `up -d
  --force-recreate gate` at 1450 fails with `error while removing network:
  network mz476a_egress has active endpoints (name:"mz476a-edge-1" …)`;
  `egress` stays at 1400, `gate` is exited and on no network, `edge` runs
  on both.
- **The undo still recovers.** `up -d --force-recreate gate` at 1400: `gate`
  runs on `egress` with its aliases `mz476a-gate-1,gate`; the network never
  diverged at the old value, since its removal failed.
- **Naming both gets through.** `up -d --force-recreate gate edge` at 1450:
  both run, `egress` at 1450, `edge` still 1400.
- **Compose 2.38.2 selects the same way**, read from its source at `v2.38.2`:
  a named up keeps the named services and their dependencies
  (`cmd/compose/compose.go:365`, `project.WithSelectedServices(services)`),
  drops the networks no selected service uses
  (`:371`, `WithoutUnnecessaryResources()`), and `removeDivergedNetwork`
  stops and disconnects only the selected services declaring the network
  (`pkg/compose/create.go:1416-1449`). Its dry run reports the removal as
  `Removed`, which the parser reads since #475.

### Decisions building it needs

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-01T01:18:38Z
attempt: 1
claim: a service added for one network may declare another network the up re-creates, whose other services then hold it in use; and Up and the check are separate port calls, so one dry run cannot serve both without state kept between them
evidence: internal/adapters/runtime/compose/networks.go:28
action: decided
proposal: ASSUMED — refines the ruling: the widening repeats the dry run with the widened services until it adds none, bounded by the project's services; Up and NetworkAttachments each run it, so a checked start runs the dry run twice; a dry run that fails leaves an Up as named, as #475 leaves the check; the wait for named services waits for the widened ones too
```

**Drift count: 0.**

## Built, 2026-12-01

- `recreating` in the Compose adapter: the dry run of an up of the named
  services, and while it re-creates a network a service not yet named
  declares (`config --format json`), that service is added and the dry run
  asked again; named none, nothing is widened. `NetworkAttachments` inspects
  the networks the widened up re-creates. `Up` brings up, reconnects, checks
  image mounts for and waits on the widened services; a dry run that fails
  leaves it as named.
- Red first: `TestUpWidensToEveryServiceOnANetworkItReCreates`,
  `TestUpWidensUntilNoServiceIsAdded` and
  `TestNetworkAttachmentsSeesWhatTheWidenedUpReCreates` failed before the
  change, the last only once it also asserted which networks were inspected;
  it had passed on the fake's fixed answer. The docker test
  `TestAChangeNamingOneServiceReCreatesTheOthersOnItsNetwork` failed with
  `network …_egress has active endpoints (name:"…-edge-1" …)`.
  `TestUpWaitsOnTheNamedServicesAlone` counted the dry run as an up; it now
  leaves it out.
- Eight sabotage runs, each red, each file restored from git: no service ever
  added, `Up` ignoring the widening (the unit tests and the docker test), a
  single dry run, the wait kept to the named services, a failed dry run
  failing the up, the whole project dry-run, and the reconnect kept to the
  named services. Ignoring the widening first left
  `TestUpWidensUntilNoServiceIsAdded` green, because the dry run's own command
  line named every service; the up it checks is forced now, and it goes red.
- `go vet` with and without the docker tag, `go test ./...`, golangci-lint
  (0 issues; with the docker tag, only the `contextcheck` findings already in
  `prune_images_docker_test.go`, `env_delivery_docker_test.go` and the
  `docker` helper's callers in `network_change_docker_test.go`),
  `just docs-check` (52 pages, 184 checks), runtimecheck (19 known mentions,
  0 runtime branches) and the changelog validator (220) pass. With the docker
  tag, the Compose runtime contracts, `TestComposeUp*` and every network test
  pass against Docker 29.7.2 and Compose 5.5.1. Compose 2.38.2 is read from its
  source, not run.

**Drift count: 0.**

## Review of #478, 2026-12-01

- The widening's dry runs share one two-minute bound, so a project whose
  networks chain through many services cannot add a full timeout per round
  before the start.
- A `compose config` that fails, or prints nothing that parses, is an error
  rather than a configuration that adds no service: the check reports it and
  the start goes ahead with the services it was named, as with a dry run that
  fails. `TestAnUnreadableConfigurationIsNoAnswer` failed before.
- Services of a profile the installation does not run are not in `compose
  config`, and are not running either: every command carries the
  installation's profiles (`internal/adapters/runtime/compose/compose.go:104-106`),
  and a profile change converges first (`internal/lifecycle/ops/config_apply.go:557`).

**Drift count: 0.**

## Compose 5.7, 2026-12-04

Docker client 29.9.3, daemon 29.7.2, Compose 5.7.1.
`TestAChangeNamingOneServiceReCreatesTheOthersOnItsNetwork` fails on `main`:
`egress` keeps MTU 1400 where 1450 is expected
(`test/suite/network_change_docker_test.go:218`). Compose 5.7 (docker/compose
`79cd9f0f`, #14291) no longer re-creates a network for an up of named
services while a service outside them is still on it.

- **The up leaves the network as it was, and succeeds.** `up -d
  --force-recreate gate` at `egress` 1450 exits 0 with `egress` at 1400.
- **The dry run of the one service names no network.**
  `COMPOSE_PROGRESS=json docker compose --dry-run up -d gate` writes only
  `{"level":"warning","msg":"network \"…_egress\" config has changed but it is
  still used by edge, outside the current service selection: not recreated. …"}`,
  so step 0's widening never starts.
- **A dry run naming every service names it**, in the same
  `{"id":"Network …","status":"Done","text":"Removed"}` lines as 5.5.1. So
  does the whole project's, but that leaves out a service behind a profile
  that only naming activates.
- **A dependency's network is the up's.** With `gate` depending on `db`,
  and `db` sharing `data` with `other`, 5.7's dry run of `gate` warns
  that `data` is still used by `other`; Compose 5.1.3's names
  `data` removed. `compose config --format json gate` prints `gate` and
  `db`, and `compose config` of a service behind an inactive profile
  prints it, on both.
- **Compose 5.1.3 prints the same shapes** for each of these dry runs, and
  its dry run of the named service names the network, as 5.5.1's did.

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-04T04:29:57Z
attempt: 1
claim: on Compose 5.7 the dry run of the named services names no network another service is on, so the widening that repeats it never adds a service and the change is not applied; the assumed shape relied on the dry run of the widened services
evidence: test/suite/network_change_docker_test.go:214-218
action: decided
proposal: ASSUMED — refines step 0's widening: one dry run names every service the project declares a network for and the services named; `compose config` of the services, repeated as they are widened, says which of its networks are the up's (the services named, what they depend on, one behind a profile); every service declaring one of those is added until none is, and only those networks are checked
```

**Drift count: 0.**

## Built, 2026-12-04

- `recreating` reads `compose config` first, then dry-runs an up naming
  every service it declares a network for and the services named. Each round
  reads `compose config` of the services as widened so far, keeps the
  networks the dry run names that those services are on, and adds every
  service declaring one, until none is added; `NetworkAttachments` inspects
  only those networks.
- Red first: the docker test failed on `main` against Compose 5.7.1 (1400
  for 1450) and passes against 5.7.1 and 5.1.3.
  `TestUpLeavesOutANetworkNoServiceNamedIsOn` and
  `TestUpWidensForWhatTheServicesNamedDependOn` are new; the unit fakes
  answer `compose config` of the services with what Compose prints for them.
- Seven sabotage runs, each compiling and each red: the dry run of the named
  services alone (the docker test too), of the whole project with no names,
  without the services named, the up's networks read from the whole
  project's `compose config`, those networks unfiltered, every network
  returned, and a single round. A first form of the single-round mutant did
  not compile, and is not counted.

**Drift count: 0.**

## Review of #527, 2026-12-04

- A service the up does not name can fail the dry run that names every
  service where the dry run of the services named gets through: an external
  volume that does not exist fails it on Compose 5.1.3 and 5.7.1 alike,
  measured. The dry run of the services named is then asked instead, which
  answers as before Compose 5.7. `TestADryRunAnotherServiceFailsFallsBackToTheServicesNamed`
  failed before.
- Progress cut short at the capture bound is no answer: naming every service
  makes it longer, and a network removed after the cut would read as one the
  up does not re-create. `TestADryRunCutShortIsNoAnswer` failed before.
- A service behind the same inactive profile as one named is not added: the
  up would start a service of a profile the installation does not run.
  Compose 5.7.1 re-creates their network when that service has no container,
  measured, and it has none outside a one-off run (above, review of #478).
- Three sabotage runs, each compiling and each red: no fallback, the fallback
  naming every service again, and the cut ignored.

**Drift count: 0.**

## Review of #527, round 2, 2026-12-04

- Left as is: an installation where a service the start does not name fails
  the dry run naming every service, and the change is to a network another
  service shares. On Compose 5.7 the dry run of the services named then
  warns instead of naming the network, so the start succeeds without the
  change, as before this fix. Such an installation fails a whole-project
  start, so `apply` and `update` fail the same way. Narrowing the first dry
  run to the services connected to those named by networks and dependencies
  would cover it.
- `TestAnUnreadableConfigurationOfTheServicesIsNoAnswer` pins the error from
  reading `compose config` of the services; coverage showed nothing reached
  it, and a mutant that took it for no networks stayed green before.

**Drift count: 0.**

## F4, the dry run of the linked services, 2026-12-04

Ruled on 2026-12-04: build the follow-up from round 2 of the review of #527.
Docker client 29.9.3, daemon 29.7.2, Compose 5.7.1 and 5.1.3. A throwaway
project: `gate` on `egress`, `edge` on `edge` and `egress`, `backup` on
`side` with an external volume that does not exist; `gate` and `edge` up at
MTU 1400, then 1450.

- **`compose config` reads the project** on both: it does not look for the
  volume.
- **The dry run naming all three fails** on both, `external volume "…" not
  found`; 5.1.3 has already named `edge` and `egress` removed by then.
- **The dry run of `gate` alone** names `egress` removed on 5.1.3, and on
  5.7.1 only warns that `edge` still uses it: the fallback from the review
  of #527 leaves the change unapplied there.
- **The dry run of `edge gate`** names `edge` and `egress` removed on both.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-04T11:43:51Z
attempt: 1
claim: a dry run naming every service fails on a service the start does not touch and cannot start, and on Compose 5.7 the fallback to the dry run of the services named does not name a network another service shares; the services that matter are only those linked to the ones named
evidence: test/suite/network_change_docker_test.go:259-272
action: decided
proposal: ASSUMED — refines the Compose 5.7 entry: the dry run names the services linked to those named, being what `compose config` resolves for the linked services so far and every service declaring one of their networks, until none is added; the dry run of the services named stays the fallback for a linked service that fails it
```

## Built, F4

- `recreating` finds the linked services with the same loop that widens the
  up, given every network rather than only those the dry run re-creates;
  one helper, `widen`, runs both.
- Red first: `TestAChangeNamingOneServiceGetsPastAServiceItIsNotLinkedTo`
  failed against Compose 5.7.1 (`egress` 1400 for 1450) and
  `TestADryRunNamesOnlyTheServicesLinkedToThoseNamed` failed. Every network
  test in `test/suite` passes against 5.7.1 and 5.1.3; the new docker test
  passed against 5.1.3 before, through the fallback.
- Nine sabotage runs, each compiling and each red: no linking, every service
  named again, no fallback, the fallback naming the linked services, every
  network kept or returned, the keep filter ignored, a single round, and the
  cut ignored. The fallback naming the linked services in another order first
  stayed green, since the fake took it for the dry run of `gate`; the test
  now refuses a dry run naming `edge` after the failed one.

**Drift count: 0.**
