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
