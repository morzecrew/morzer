# rfc-0074-decision-84 · `release verify` reads each selection a deployment can make

On branch `fix-verify-reads-each-selection` from `main` at `795cf6d1`,
executing [RFC 0074](../design.md)
decision 84, `OPEN` until the author ruled it on 2026-12-13. The options it was
ruled from are laid out in `.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md`, in the section "Decision 84:
which selections `release verify` reads, 2026-12-12", on the branch of #747.
The ruling is option 3, capped. Verify reads every permitted selection, up to
256 per runtime and platform. Past that, it reads each profile outside
`combinable` with the base and every combinable profile, and warns that smaller
selections went unread. The same change fixes a second false refusal. A profile
narrowed by `runtimes.<name>.platforms` is no longer layered into the files of
platforms it does not run on. This log is the task's own, so it is not appended
beside #747's section in `.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md`.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan, 2026-12-12

| File | Change | Rows |
|---|---|---|
| `internal/domain/manifest.go` | `RuntimeDecl.Selections(platform, limit)` returns every permitted selection on a platform, in the order `FilesFor` layers each, and leaves out a profile not made for the platform. Past `limit` it returns option 2's sets and reports that it did. | 0074/84, 0055/3 |
| `internal/domain/combinable_profiles_test.go` | `Selections` on §5.1's shape, with a narrowed profile, and past a limit. | |
| `internal/cli/release.go` | `checkRuntimeFiles` reads, for each runtime and platform, `FilesFor` of each selection, each distinct set once. A problem found in some selections names them, and the cap's warning goes to `warn`. | 0074/84, 0074/48, 0080/18 |
| `internal/cli/release_selections_internal_test.go` | Five cases, each red on main: the cycle two alternatives make, a Quadlet unit two alternatives each carry, a narrowed profile, a defect only a smaller selection has, and the cap. | |
| `pages/docs/reference/release-commands.md` | Which selections verify reads. | |
| `CHANGELOG.md` | One `Fixed` entry. | |

Unsettled, and how each is settled here:

1. **Decision 84**: ruled by the author, in the entry below.
2. **Row 48**, `ASSUMED`, says verify validates the files merged with every
   profile's. The ruling replaces that, so the build departs from it in the
   second entry.
3. **How a problem names the selection it was found in**, which no row
   settles. Here, it is named only when some selections have the problem and
   others lack it. It reads as `with profile embedded`, `with profiles xdns
   and xhttp-reality` or `with no profile`, with `and N other selections`
   after the first when there are more. This sentence was in the row proposed
   with the options. Not load-bearing: it changes a message's text, not what
   is refused.

Each reader holds under per-selection reads. Compose's reader reads each file
apart and unites the results, so the problems it finds stay the same and only
the read count grows. Quadlet's reader refuses a file on its own, or two files
in the set it reads: one listed twice, or two that generate one unit. Read per
selection, it refuses only pairs a deployment would hold, and today's merged
read refuses two alternatives that each carry a same-named unit. launchd's
reader overlays the files and validates the result, which is what decision 84
is about. Every set verify reads is `FilesFor` of a selection that `Selection`
accepts on that platform, and that is the set a deployment reads. So no
release whose every selection validates is refused.

```divergence
decision: 84
grade: OPEN
kind: resolved
at: 2026-12-12T21:14:38Z
attempt: 1
claim: decision 84 was ruled by the author on 2026-12-13 as option 3, capped. Verify reads every permitted selection of each runtime on each platform it runs on: the base, at most one profile outside `combinable`, and any of those in it, as `FilesFor` layers them, leaving out a profile narrowed away from the platform. Past 256 selections it reads each profile outside `combinable` with the base and every combinable profile, or the combinable ones alone when none is outside, and warns that smaller selections went unread. Built so, with a problem found in some selections naming them
evidence: internal/cli/release.go:788-801 — today's one set per platform, every profile joined and no profile's narrowing read; internal/domain/manifest.go:526 — `FilesFor`, the files a deployment layers for a selection; internal/domain/manifest.go:608 — `ProfileRunsOn`, the narrowing verify did not read; internal/adapters/runtime/quadlet/units.go:199 — a unit file listed twice is refused; internal/adapters/nativeplan/plan.go:123 — the overlay that unites `depends_on`
action: decided
proposal: ASSUMED — row 84 becomes "**Which selections `release verify` reads.** Each permitted selection of each runtime, on each platform it runs on: the base, at most one profile outside `combinable` and any of those in it, layered as a deployment layers them, a profile narrowed away from the platform in none. Past 256 selections for one runtime and platform, it reads each profile outside `combinable` with the base and every combinable profile, and warns that smaller selections went unread. A problem found in some selections names them. So verify refuses no release every selection of which validates. Ruled by the author 2026-12-13."
```

```divergence
decision: 48
grade: ASSUMED
class: spec-gap
kind: departed
at: 2026-12-12T21:14:38Z
attempt: 1
claim: row 48 has verify validate a native runtime's files merged with every profile's, and leaves to deploy a defect that only one real selection has. Decision 84's ruling replaces the merged read with one read per selection, so verify now refuses that defect itself, unless the cap was passed
evidence: .telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/design.md:1016 — row 48; .telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/design.md:1052 — decision 84
action: departed
proposal: ASSUMED — row 48's first sentence becomes "**`release verify` validates a native runtime's files for each selection decision 84 reads.**" Its next becomes "A defect that only one real selection has passes verify only past decision 84's cap, and is refused there by the adapter's `Validate`, at validate-runtime, before any service is touched." Its note on decision 84 is dropped.
```
