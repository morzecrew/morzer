# issue-704 · Quadlet's Status and a one-off run still running

On branch `fix-704-quadlet-running-oneoff` from `main` at `f10a3339`, executing
[#704](https://github.com/morzecrew/morzer/issues/704) directly. The issue is
the spec. The Quadlet adapter is RFC 0023's; its row 47 (`ASSUMED`) runs a
one-shot as a transient copy of its service's unit, and no row says how
`Status` reports that copy or its run.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

1. `internal/adapters/runtime/quadlet/units.go`: `bundle.runOf(name)`, the
   service a run's copy or container belongs to, by the name `RunOneShot`
   gives it: the unit's file, `-run-`, and eight hex digits.
2. `internal/adapters/runtime/quadlet/status.go`: `Status` leaves a run's copy
   out of the services, and reports a run container that may hold a volume
   under its service; `fromContainer` is the container half of the state,
   shared by both.
3. `internal/adapters/runtime/quadlet/lifecycle.go`: `inspectWhere`, `inspect`
   by a predicate, so `Status` finds runs in the listing it already reads.
4. `internal/ports/runtime.go`: the `Status` comment says both runtimes report
   a run still running.

## The build

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T09:40:00Z
attempt: 1
claim: row 47's copy of the unit is a `.container` file in the unit directory, which `installed` reads as one of the bundle's units; a morzer killed mid-run leaves it there, since only `cleanUp` removes it. `Status` reported a copy of a service Up starts as a service of its own, `web-run-<id>`, under a container name the copy does not use, so from the unit alone: after its run ended, exited non-zero, which fails the next start as #700's leftover container did under Compose. The run itself, the container the copy names `<file>-run-<id>`, was never reported, so a restore could write a volume it holds. `Status` now leaves a copy out of the services and reports a run container that may hold a volume (`ServiceState.OccupiesVolume`) under its service, by its container, as Compose reports a running one-off; one that ended is left out, as Compose's are since #700. A run is told by its name, the unit's file name, `-run-` and `randomID`'s eight hex digits, so another product's run, or a service whose name merely contains `-run-`, is not taken for one
evidence: internal/adapters/runtime/quadlet/oneshot.go:73 — the copy and its container named `<file>-run-<id>`; internal/adapters/runtime/quadlet/install.go:285 — every `.container` file in the unit directory read as a unit; internal/adapters/runtime/quadlet/status.go:81 — Status, the copy left out and the run reported
action: decided
proposal: ASSUMED — "Under Quadlet, `Status` reports a one-off run's container that may still hold a volume under the run's service, as Compose reports a running one-off, and leaves out the copy of the unit a run installs, which is no service. A run is told by the name `RunOneShot` gives it: the unit's file name, `-run-`, and eight hex digits."
```
