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
evidence: logs/network-change.md:290
action: decided
proposal: ASSUMED — the Compose adapter's Up widens named services to every service declaring a network the up would re-create, as Compose does for a full up; the refusal check and the reconnect use the widened list; the plan step keeps naming the parameter's services, and the docs say why the others restart too
```

**Drift count: 0.**
