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

Added after review of #717:

5. `ServiceState.OneOff` marks a run's row, set by both adapters. The backup
   engine lets it outrank its service's row, and a cold capture refuses while
   one is going, as it refuses a `removing` service: neither `Stop` nor
   `Start` reaches a run. This keeps RFC 0010's decision 4, a cold volume is
   captured with what mounts it stopped, and decision 6, a restore refused
   while what mounts the volume runs.
6. `Status` looks for runs in a product of one-shots alone too.
7. The bundle refuses a `.container` named as a run of another one.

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

```divergence
decision: 59
grade: ASSUMED
class: discovery
at: 2026-12-12T10:30:00Z
attempt: 1
claim: row 59 lists what `Validate` refuses of a file's name. A `.container` named `<file>-run-<eight hex digits>.container`, where `<file>` is another `.container` of the bundle, is the name `RunOneShot` gives its copy of that unit: a run of the other could write over it, and its cleanup delete it, and `Status` now leaves such a copy out of the services. The bundle refuses that name too. A name of that shape with no `<file>` beside it, or a suffix other than eight hex digits, is accepted as before
evidence: .telltale/specs/0023-runtimes-beyond-compose/design.md:383 — row 59, the names Validate refuses; internal/adapters/runtime/quadlet/units.go:228 — the refusal; internal/adapters/runtime/quadlet/oneshot.go:73 — the copy's name
action: departed
proposal: ASSUMED — "Refines row 59: `Validate` also refuses a `.container` named as a one-off run's copy of another `.container` in the bundle, `<file>-run-` and eight hex digits, since a run of the other would replace it."
```
