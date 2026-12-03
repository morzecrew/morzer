# RFC 0071 — A release can start a new container beside the running one before stopping it

- **Status:** 📝 Draft — design ruled, **not scheduled**. Proposed
  2026-12-03 and ruled by the author the same day: decisions 2, 4, 7 and 12
  as (a) and 18 as (b), each its lean. Built once a release is ready to
  declare the mark (decision 18).
- **Scope:** Lets a release mark a Compose service to be replaced
  start-first: on `apply`, `update` and `rollback`, morzer starts the
  service's new container beside the running one, waits for it to be
  healthy, and only then stops and removes the old one. Today every
  replaced container is stopped before its successor starts. Covers the
  mark, which services may carry it, the swap on the Compose runtime, its
  order among the rest of the start, what a failure leaves, and what the
  plan and step lines say. Contract changes: none to installation state, the
  journal schema, the fleet row or the manifest schema, since decision 2,
  as ruled, reads Compose's own `deploy.update_config.order`. The plan's JSON gains one field per service.
  Out of scope: a service that publishes a host port, which is every edge
  proxy; Quadlet, which keeps replacing in place and says so; traffic
  shifting, weights or canaries; a second copy of the whole project;
  databases.
- **Related:** [`internal/lifecycle/ops/apply.go`](../internal/lifecycle/ops/apply.go)
  (`applySteps`, `stepStartServices`, `stepValidateRuntime`);
  [`internal/adapters/runtime/compose/compose.go`](../internal/adapters/runtime/compose/compose.go)
  (`Up`, `Validate`);
  [`internal/adapters/runtime/compose/networks.go`](../internal/adapters/runtime/compose/networks.go)
  (`recreating`);
  [`internal/adapters/runtime/quadlet/lifecycle.go`](../internal/adapters/runtime/quadlet/lifecycle.go)
  (`Up`);
  [`internal/lifecycle/ops/update.go`](../internal/lifecycle/ops/update.go)
  (`restorePreviousRuntime`);
  [`internal/ports/runtime.go`](../internal/ports/runtime.go) (`Runtime`,
  `UpOptions`, `Rendered`);
  [0010](0010-compose-volume-capture.md) (cold volumes, the other place an
  operation stops services);
  [0050](0050-restarting-a-service-and-an-interactive-exec.md) (named
  services started, then waited on alone);
  [0059](0059-ports-a-release-needs-by-address-protocol-and-profile.md)
  (published ports). Prior art: Swarm's `update_config.order: start-first`,
  whose field this reads, and the third-party `docker-rollout` plugin, whose
  scale-then-remove sequence §5.3 uses.
- **Discussion:** the PR that proposes it.
- **Origin:** an operator asked whether morzer can update without downtime.
  The product in question, dotdash, gains little from this design, since its
  front is the edge (§2).

---

## 1. Summary

A release marks a service with Compose's own
`deploy.update_config.order: start-first`, which Compose ignores outside
Swarm. When an operation replaces that service's container, morzer starts
the new one beside the old: it scales the service to two without
recreating, waits for the new container's health check, stops the old one
with its own grace period, removes it, and goes on with the start as today.
For the service's clients, reached through a proxy that resolves its name,
there is no moment with nothing behind the name.

Only services that can run twice may carry it. Such a service publishes no
host port, has no fixed container name, shares no network namespace, has a
health check, runs one replica, writes to no shared volume and keeps
nothing in an anonymous volume. A marked
service that fails one of these is refused by `release verify` when the
release's own files make it so. When the operator's profiles or parameters
make it so, it is replaced in place, as today, and the plan says why.
Quadlet replaces in place and says so. A failure found before morzer stops
the old container leaves it running and untouched, so a failed update costs
that service nothing.

## 2. Motivation

An update replaces each changed container stop-first. Compose stops the old
container, creates the new one and starts it
(`compose.go:535`, `up --detach --wait`); Quadlet restarts the unit
(`quadlet/lifecycle.go:145`). Between the old process stopping and the new
one listening, the service answers nobody. For an application behind a
proxy that stays up, that gap is avoidable: the proxy can send requests to
a second copy as soon as it is ready.

Who gains, honestly:

- **A release whose front is not replaced** (Caddy, Traefik or nginx
  publishing 80 and 443, changing rarely) with one or more stateless
  services behind it. An update that changes only the application replaces
  it with no gap. This is the common shape of a web application bundle.
- **Not a release whose changed service is the edge.** Two containers can't
  publish the same host port, so the service holding 443 is replaced in
  place whatever is marked. dotdash is this case: its gate publishes 443 and
  shares an image with Xray, so both change together. Its outage is shortened
  in the bundle (health-check timing, backup declarations) and removed by
  updating machines one at a time, not by this design.
- **Not a service that carries long connections.** A tunnel, a WebSocket or
  a stream ends when its container stops, start-first or not. Start-first
  keeps *new* connections flowing.

No release in hand would declare it today. That is decision 18.

## 3. Current state

**The start.** `applySteps` (`apply.go:274-288`) runs `migrate` and then
`start-services`. `start-services` calls `Up` with `Wait`, a 10-minute
`WaitTimeout`, `RemoveOrphans` and the operator's `ForceRecreate`
(`apply.go:1189-1194`). On Compose that is one
`docker compose up --detach --wait --remove-orphans` over the whole
project. When services are named, `Up` first widens the names to every
service on a network it re-creates (`compose.go:547-551`, #476), runs a
first `up`, then waits on the names alone with a second
`up --no-deps --no-build --pull never --wait` (RFC 0050 decision 1).

**What gets replaced.** Compose recreates a container when its
configuration hash changes. morzer reads the declared hashes with
`compose config --hash '*'` and the running ones from the
`com.docker.compose.config-hash` label (`compose.go:385-430`), and asks
Compose which services an `up` would recreate with `--dry-run`
(`networks.go:126`).

**The merged configuration.** `validate-runtime` runs `compose config`
before anything is pulled (`compose.go:262`) and keeps the merged
configuration in `Rendered.Config`, with profiles and interpolation
applied. Every property §5.2 checks is in it.

**Migrations run first.** `migrate` runs before `start-services`, while the
release being replaced still serves (`apply.go:282-283`). A migration's
one-shot starts what it depends on, and on an update recreates a dependency
whose configuration changed (`apply.go:1061-1063`).

**A failed update** puts the configuration back and brings the previous
release up with the same `Up`, `Reconnect` set (`restorePreviousRuntime`,
`update.go:1522`, `:1550`).

**Quadlet** installs units named per service, stops a renamed one, reloads,
and `systemctl restart`s each unit whose definition changed
(`quadlet/lifecycle.go:75-96`, `:145`). One unit per service, so no second
copy.

**The manifest decodes strictly.** An unknown field is fatal
(`manifest.go:53`), so a new manifest field needs a `min_manager_version`
floor in every release that uses it.

**Measured, Compose 5.5.1, Docker 28, on this machine, 2026-12-03:**

- `docker compose up -d --wait --no-deps --no-recreate --scale app=2 app`,
  after changing `app`'s environment, created `app-2` with the new
  configuration hash, equal to `compose config --hash app`, and left
  `app-1` running with the old one. `--wait` waited for both.
- During the overlap the service's name resolved to both containers'
  addresses on the project network.
- After `docker stop` and `docker rm` of `app-1`, a plain `up` at the same
  configuration reported `app-2` `Running` and recreated nothing. The next
  change recreated `app-2` in place, keeping its name.
- With both copies left in place, a plain `up` at the new configuration
  removed `app-1` and kept `app-2`.
- `deploy.update_config.order: start-first` stayed in `compose config
  --format json`'s output, and `up` ignored it without a warning.
- After the swap, `compose exec`, `logs` and `ps` reached `app-2` by the
  service's name. During the overlap `exec` reached `app-1`.
- A service with an anonymous volume (`volumes: ["/data"]`): the copy
  `--scale` created started with the volume empty, while an in-place
  recreate of the same service kept the old container's contents.
- For comparison: a front behind a recreated `service_healthy` dependency
  was unreachable for 6.1 s in an ordinary `up`, and a front with no
  dependency for 0.5 s. The 0.5 s is the floor stop-first can't go below.

## 4. Goals / Non-goals

**Goals**

- A marked, eligible service has a healthy container throughout its
  replacement, unless the new copy fails after the check that precedes the
  old one's stop. That failure is caught by the `health-checks` step, as a
  failing release is today (§5.5).
- A marked service that can't be swapped is replaced as today, and the plan
  says which and why. Nothing is silently different.
- A failure found before morzer stops the old container leaves the service
  exactly as it was.
- A release that marks a service works unchanged under a manager that
  predates this. It is replaced in place there, as today.

**Non-goals**

- Swapping a service that publishes a host port. That needs a front morzer
  doesn't own.
- Moving traffic. morzer starts and stops containers; which copy gets a
  request is the proxy's and Docker DNS's business.
- Keeping long connections alive across a replacement.
- Quadlet in the first build.

## 5. Design

### 5.1 The mark

A service is marked in the Compose file, with the field Compose defines for
exactly this and applies only under Swarm:

```yaml
services:
  app:
    deploy:
      update_config:
        order: start-first
```

morzer reads it from the merged configuration (`Rendered.Config`), so an
override file or a profile can set or clear it like any other property.
`stop-first`, or no `update_config`, means today's behaviour. Decision 2
weighed this against a manifest field.

### 5.2 Which services can be swapped

Evaluated on the merged configuration in `validate-runtime`, for every
marked service. Each condition is a reason two copies can't coexist, or
can't be told apart from one:

| Condition | Why |
| --- | --- |
| No published host port (`ports:`) | Two containers can't bind one host port. |
| No `container_name` | Two containers can't share a name. |
| `network_mode` unset or a named network: not `host`, `service:` or `container:` | Two copies in one namespace collide on every port. |
| No other service has `network_mode: service:<it>` | Its dependants live in its namespace and would stay with the old one. |
| A health check, not disabled | It's the only signal that the new copy is ready. Without it, "started" would pass for "ready". |
| One replica (`scale`, `deploy.replicas`) | The swap is defined for one copy becoming another. |
| No named volume or bind mount read-write; tmpfs and read-only mounts are fine | Two writers to one volume is the case a database corrupts in. A release that knows its writes are safe has `hot` for backups, but that claim is about live copying, not concurrent writing, so it isn't reused here. |
| No `volumes_from` | It inherits another container's mounts, read-write unless marked `:ro`, so the row above can't see what the service writes to. |
| No anonymous volume (a `volumes:` entry with no source) | An in-place recreate carries an anonymous volume over to the new container, but the copy `--scale` creates starts with it empty (§3, measured). The swap would silently drop its contents. |

A marked service that fails a condition is ineligible. What happens then
is decision 4.

### 5.3 The swap, on Compose

For each marked, eligible service that the operation will recreate, in
dependency order:

1. `docker compose up --detach --no-deps --no-recreate --scale <svc>=2 <svc>`,
   without `--wait`. Compose creates a second container from the new
   configuration and leaves the old one alone (§3, measured). From here
   Docker DNS returns the new copy's address as well, before it is healthy
   (§5.8).
2. Wait for the new container, by its ID, to report `healthy`. The swaps
   share one 10-minute deadline, so each waits for what the ones before it
   left, and the step's timeout grows to make room for them (decision 17).
   Not with Compose's `--wait`, which waits on the old container too: an old
   copy that is already unhealthy would fail a swap that doesn't need it,
   which is #351's failure in a new place (decision 6).
3. Inspect the new container once more. If it is no longer running and
   healthy, the swap fails as in §5.5's first case. Otherwise stop the old
   container by its ID, with the service's own `stop_grace_period`, and
   remove it.

Which containers are old and which new is read before step 1 and after it,
by ID, from the `com.docker.compose.service` label, never by number or
name. A service that already has more than one container before step 1 is
left from an interrupted swap. It isn't swapped: the project `up`
reconciles it in place (§5.5, decision 19).

The service then has one container, numbered one higher than before, on
the new configuration. The `up` that follows finds it converged.

A service the operation won't recreate (same configuration hash) is not
swapped: there is nothing to replace. Under `--force-recreate` a marked
service is replaced in place with the rest, and the plan says so
(decision 20). The project `up` recreates every service it is given under
that flag, so a copy swapped before it would be recreated again, in place:
the outage without the benefit.

### 5.4 Order among the rest of the start

The swaps run first. Then the existing `up` runs over the whole project as
today and finds each swapped service converged. Running the `up` first
would recreate a marked service in place, since an `up` that starts a
dependant recreates a changed dependency unless told `--no-deps`. Decision 7
weighed the other order.

A marked service is replaced in place, as today, when the same operation
recreates something it can't outlive:

- **A service it depends on.** That dependency's restart is an outage for it
  anyway, and a `depends_on` with `restart: true` would have Compose restart
  it in place.
- **A network it is attached to.** Compose re-creates a network only with
  everything on it stopped (`compose.go:547-551`).

Both are read from the `--dry-run` that `recreating` already runs
(`networks.go:126`). This is decision 8.

### 5.5 Failure

- **The new copy isn't healthy in time, exits while morzer waits for it,
  or fails the check before the stop.** morzer removes the new copy, and
  the old one is untouched and still serving. The step fails, and the update's compensation runs as
  today: the configuration is put back and the previous release's `up`
  finds the old copy at the old hash, so that service doesn't restart. A
  marked service swapped earlier in the same step is at the new
  configuration by then, and the compensation's `up` recreates it in place,
  as it recreates every replaced service today (decision 9).
- **The new copy fails after that check**, while the old one stops or
  after it has. The check is a moment, not a lock: from then until the
  `health-checks` step that follows catches it and the update's
  compensation runs, the service may have no healthy copy. This is a
  release that fails after it starts, as today.
- **Stopping the old copy fails** after the new one is healthy. The step
  fails, naming the container. Two copies run, both healthy, so the service
  still answers.
- **Removing the old copy fails** after it stopped. The step fails, naming
  the container. The new copy serves alone, and the old one is left
  stopped.
- In both of the last two cases the compensation's `up`, at scale one,
  removes the surplus. Which copy it keeps when the configuration has been
  put back is §10's first question.
- **morzer is killed mid-swap.** The next `apply`, or the resumed
  operation, finds the service with two containers before its swap and
  doesn't swap it (§5.3). The project `up` reconciles it to one, and at the
  new configuration keeps the new copy (§3, measured). `docker compose ps`
  lists both until then.

### 5.6 Quadlet

The Quadlet runtime has one unit per service and no notion of a second
copy. A marked service is replaced in place there. The plan and the
`start-services` step line say so once per operation: "app is marked
start-first; Quadlet replaces it in place". Decision 12.

### 5.7 What the operator sees

- **The plan** (`--dry-run`) lists each marked service the operation will
  recreate as `started beside the running container`, or as
  `replaced in place` with the reason from §5.2, §5.3 or §5.4. Its JSON
  carries `"replacement": "start-first" | "stop-first"` and the reason, per
  service.
- **The `start-services` step** carries one detail line per swap:
  "app: new container healthy, old container stopped".
- **The journal** records the step's details as it does today. No new
  record kind.

### 5.8 What the release owes

morzer can't check any of these. The authoring page says them plainly:

- **The proxy resolves the name per connection, retries a failed
  connection on the name's other address, and sends requests only to a
  copy that can serve them.** During the overlap Docker DNS returns both
  copies, and after it only the new one. A proxy that resolved once at
  start (nginx without `resolver`) keeps sending to the address of a
  container that no longer exists. DNS returns the new copy's address from
  the moment it starts, health or not (§5.3, step 1). Until the new copy
  listens, a connection to it fails, and a retry on the other address
  reaches the old copy, which serves until the new one is healthy. A retry
  after a pause alone can pick the new address again. A copy that accepts
  connections before it can serve answers with errors no connection retry
  catches, so either the service opens its port only once it can serve, or
  the proxy checks each address's readiness before sending to it. morzer
  routes around none of this (§4).
- **The service drains on SIGTERM.** In-flight requests finish within
  `stop_grace_period`. That is the drain; there is no separate knob
  (decision 13).
- **There is memory for two.** Both copies run for the length of the new
  one's start.
- **Nothing addresses the container by name or number.** After a swap the
  service's container is `<project>-app-2`. Compose's `exec`, `logs` and
  `ps` find it by service name (§3).
- **The image declares no `VOLUME` whose contents must survive.** The
  merged configuration doesn't show an image's own volumes, so §5.2 can't
  refuse them, and the new copy starts with them empty (§3).

## 6. Tests

In `test/suite`, with the fake runtime recording calls:

- A marked, eligible service that the operation recreates is scaled to two,
  waited on by the new ID, and has the old ID stopped and removed, all
  before the project `up`. An unmarked service sees only the `up`.
- Each §5.2 condition, set in a fixture, makes a marked service ineligible.
  The plan names it `replaced in place` with that condition's reason, and
  the service sees only the `up`.
- A dependency recreated in the same operation, and a re-created network,
  each replace a marked service in place (decision 8).
- A new copy that never becomes healthy is removed, the old copy is never
  stopped, the step fails, and the compensation's `up` is the only other
  call. The assertion names the step the failure came from. The same holds
  for a copy that was healthy and isn't at the check before the stop.
- Two marked services share one wait deadline: the second waits only for
  what the first left.
- When the second of two marked services fails its swap, the first, already
  swapped, is recreated in place by the compensation's `up`.
- A service with two containers before its swap is not swapped, and the
  project `up` is its only call.
- A marked service whose configuration hash is unchanged is not swapped.
  Under `--force-recreate` it isn't either: the plan names it `replaced in
  place`, and it sees only the `up`.
- Quadlet: a marked service gets the restart it gets today, and one line
  saying so.
- `release verify` refuses a marked service that the release's own files
  make ineligible, naming the condition (decision 4).

In the acceptance lane, on a real daemon: a release with a proxy
publishing a port, configured as §5.8 asks, and a marked application
behind it. A probe opens a new
connection through the proxy every 100 ms while an update changes the
application. It fails if one connection fails. The same release with the
mark removed shows the gap, so the test proves it measures something.

## 7. Docs

- `pages/docs/authoring/`: a new page, "Replacing a service without
  stopping it": the mark, the conditions with their reasons, what the
  release owes (§5.8), and the shape it helps, with the edge's case said
  plainly.
- `pages/docs/operating/updating.md`: "What happens, in order" gains the
  swap before the start, and "When an update fails" gains §5.5's first
  case.
- `pages/docs/reference/output-modes.md` or the plan's reference: the
  `replacement` field.
- `pages/docs/operating/running-on-podman.md`: one sentence, §5.6.
- `CHANGELOG.md`: `### Added`.

## 8. Out of scope

- **A host-port service**, which is every edge proxy. Swapping it needs a
  listener that outlives both copies, which means a front morzer would own.
  That is a different product.
- **Quadlet**, until a second unit per service is designed (decision 12).
- **Weights, canaries, traffic mirroring.**
- **The update's compensation.** It puts back a known state with the plain
  `up`, in place. A failure path is not the place to be clever.
- **A migration's one-shot** that recreates a marked dependency
  (`apply.go:1061-1063`). It recreates in place, as today.

## 9. Risks

- **A proxy that caches DNS, or doesn't retry,** turns a swap into an
  outage, or into failed requests while the new copy starts, that the plan
  calls start-first. That is the release's to get right (§5.8), and the
  acceptance test is the shape it should copy.
- **Two copies writing.** §5.2 refuses read-write mounts, but a service can
  still write somewhere shared, such as a database or a queue. Start-first
  puts two versions on one database for seconds, which the migration
  ordering already does for longer (decision 14).
- **Memory.** Two copies at once on a machine sized for one. No preflight
  change. The page says it.
- **Compose behaviour this rests on is measured, not documented.** That
  `--scale` with `--no-recreate` creates the new copy from the new
  configuration is Compose's behaviour, not its contract. The acceptance
  test is what notices if it changes.

## 10. Unresolved questions

- **Which copy does an `up` at scale one keep when both are present and the
  configuration has been put back?** Measured only the other way: at the
  new configuration, it kept the new copy. Whether Compose picks by stale
  hash, by number or by state decides §5.5's stop and removal cases, with
  the old copy running and with it stopped. It is a spike in the build,
  before §5.5 is coded.

## 11. Decisions

| # | Grade | Decision |
| --- | --- | --- |
| 1 | `LOCKED` | **Stop-first stays the default.** Only a service a release marks is started first, and a manager that predates this ignores the mark and replaces in place. Changing the default would change every release's update behaviour at once, including the ones whose services can't run twice. |
| 2 | `ASSUMED` | **Where the mark lives.** (a) Compose's own `deploy.update_config.order: start-first`, read from the merged configuration: no manifest schema change, no `min_manager_version` floor, ignored by Compose outside Swarm (§3, measured), and set or cleared by an override or profile like any other property. (b) A manifest field, such as `runtime.start_first: [app]`: one place for every runtime, but strict decoding (`manifest.go:53`) makes it fatal to older managers, so every release using it needs a floor, and it names services from outside the files that define them. **Lean: (a).** Was `OPEN`; ruled by the author 2026-12-03: (a), the lean. |
| 3 | `ASSUMED` | **Eligibility is §5.2's table, on the merged configuration**, evaluated in `validate-runtime`. Read-write mounts are refused outright rather than allowed where backups say `hot`, because `hot` claims a live copy is consistent, not that two writers are safe. |
| 4 | `ASSUMED` | **What an ineligible marked service does.** (a) `release verify` refuses what the release's own base files make ineligible. At apply time, what the operator's profiles or parameters make ineligible is replaced in place, and the plan and step line say why. (b) Refuse the operation. **Lean: (a).** A refusal at apply time blocks an update over a property the operator may not control. Replacing in place is today's behaviour, so the fallback is the safe one. Was `OPEN`; ruled by the author 2026-12-03: (a), the lean. |
| 5 | `ASSUMED` | **The swap is scale-to-two without recreating, wait, stop and remove the old one** (§5.3), by container ID throughout. Measured on Compose 5.5.1 (§3). |
| 6 | `ASSUMED` | **The new copy is waited on alone, by ID**, not with Compose's `--wait`, which also waits on the old copy (§3). An old copy already unhealthy would fail a swap that replaces it, as #351 failed a re-create that didn't touch the unhealthy service. |
| 7 | `ASSUMED` | **Swaps before the project `up`, or after.** (a) Swaps first, in dependency order, then the `up`, which finds them converged. (b) The `up` first, over the unmarked services by name, then the swaps. In (b), an `up` that starts a dependant recreates a changed marked dependency in place unless `--no-deps`, which would drop the dependency handling the `up` exists for. **Lean: (a).** Was `OPEN`; ruled by the author 2026-12-03: (a), the lean. |
| 8 | `ASSUMED` | **A marked service is replaced in place when the same operation recreates a service it depends on or a network it is on** (§5.4), read from the `--dry-run` `recreating` runs. Its dependency's restart, or the network's, is an outage for it anyway. |
| 9 | `ASSUMED` | **It applies wherever `start-services` replaces containers**: `apply`, `update` and `rollback`. Not `restart`, which means restart. Not the update's compensation, which puts back a known state in place. Not a migration's one-shot. |
| 10 | `ASSUMED` | **A new copy that fails before the check that precedes the stop is removed, and the old one is never touched** (§5.5). The compensation's `up` then finds that service's old copy at the old hash and doesn't restart it. A new copy that fails after that check is caught by the `health-checks` step, and the service may have no healthy copy until then; the old copy is stopped or gone by that point, so the compensation's `up` recreates the service in place at the old configuration. A service swapped earlier in the same step is recreated in place, as the compensation recreates every replaced service today. |
| 11 | `ASSUMED` | **A failure to stop or remove the old copy fails the step.** A failed stop leaves both copies running; a failed removal leaves the old copy stopped and the new one serving. The compensation's `up` at scale one removes the surplus; which copy it keeps is §10's question, a spike before this is built. |
| 12 | `ASSUMED` | **Quadlet.** (a) Replaces in place, with one line saying so per operation. (b) Refuses a release with a marked service under Quadlet. (c) Implements a second unit per marked service. **Lean: (a).** (b) blocks a release that works today over a speed-up, and (c) is a design of its own. Was `OPEN`; ruled by the author 2026-12-03: (a), the lean. |
| 13 | `ASSUMED` | **No drain setting.** The service's `stop_grace_period` is the drain, as it is for every stop today. |
| 14 | `ASSUMED` | **No schema gate.** Migrations already run before any container is replaced, while the old release serves (`apply.go:282-283`). The overlap adds seconds of the same condition, not a new one. |
| 15 | `ASSUMED` | **The plan names each marked service's replacement and the reason for a fallback**, with `replacement` in its JSON (§5.7). The step carries one line per swap. Nothing new in the journal or the fleet row. |
| 16 | `ASSUMED` | **No manifest `api_version` change and no `min_manager_version` floor**, which follows from decision 2 (a). Under (b) a floor is needed. |
| 17 | `ASSUMED` | **The swaps share one 10-minute wait deadline**, the budget `up --wait` has today, and each new copy waits for what is left of it. Separate 10-minute waits per swap would overrun the step with two marked services. **`start-services`' timeout goes from 20 to 30 minutes** (`apply.go:1177`, `:1191`), so the swaps' waits, their stops and the project `up`'s own 10 minutes keep the 10 minutes of slack the `up` alone has today. The timeout is set when the step is built, before the merged configuration says what is marked, so it rises for every operation; one with nothing marked only takes longer to time out on a hang outside the `up`'s wait. Stop grace periods long enough to use up the slack fail the step, as a hung `up` does today. |
| 18 | `ASSUMED` | **When to build it.** (a) Now. (b) When a release is ready to declare it, so the acceptance test is written against a real shape rather than a fixture. No release in hand would use it (§2). **Lean: (b)**, the way 0027 gates its P2. If the author has such a release, (a). Was `OPEN`; ruled by the author 2026-12-03: (b), the lean. |
| 19 | `ASSUMED` | **A service found with more than one container before its swap isn't swapped.** An earlier swap was interrupted; the project `up` reconciles it in place and, at the new configuration, keeps the new copy (§3, measured). An in-place fallback is today's behaviour and needs no way to tell the copies apart. |
| 20 | `ASSUMED` | **Under `--force-recreate` a marked service is replaced in place**, and the plan says so. The project `up` recreates every service it is given under that flag, so a swapped copy would be recreated again in place. Keeping swapped services out of a forced `up` would mean naming the rest with `--no-deps`, which drops the dependency handling the `up` exists for (decision 7). An operator who forces recreation has asked for every container to be replaced. |

## 12. Phasing

One PR, Compose only, once a release is ready to declare the mark
(decision 18, ruled (b)). It starts with §10's spike,
recorded in the task log, then the eligibility check and the plan, then the
swap, then the acceptance test. Quadlet comes later, if ever, in an RFC of
its own (decision 12 (c)).
