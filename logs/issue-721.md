# issue-721 · what a machine files and sends about facts and attestations

On branch `perf-fleet-publish-cost` from `main` at `81d15e47`, executing parts 1
and 4 of [#721](https://github.com/morzecrew/morzer/issues/721) directly. The
issue is the spec. Part 1 is RFC 0057's: decision 31 (`ASSUMED`) has every row
publish write the facts pair before the row. Part 4 is RFC 0062's: decision 2
(`ASSUMED`) has readers list the installation's prefix and the root. Parts 2
and 3 are built elsewhere.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Part 1, facts sent once per hour

```divergence
decision: 31
grade: ASSUMED
class: discovery
at: 2026-12-12T02:46:24Z
attempt: 1
claim: decision 31 writes the facts pair before every row, which at a one-minute fleet interval is 4.4 MB and 2,880 PUTs a day per target for bytes that change only when a facts run does. The issue's rule, skip when the row already there names the same digest and was published under an hour ago, never sends them again once it holds: each skipping publish writes a row a minute old, so the next one always finds a recent row. Built instead as the same digest and schema in the same UTC hour: the first publish of each hour sends the pair whatever the row says, so facts deleted by hand stay missing at most until the next hour, as the issue accepts. A row only names facts once they were written whole beside it (decision 28's order), by the publish that wrote it or by the first of its hour. A forced publish, one whose read of the row failed (a write-only credential), and one whose schema differs (an authority that now takes sets) send them as before. A git target writes them in every commit, since each commit is parentless and leaving them out would delete them
evidence: test/suite/facts_test.go:1126 — TestUnchangedFactsAreSentOncePerHour, red on main: the second publish of the hour sent the pair again; internal/lifecycle/ops/fleet_publish.go:356 — factsAlreadyThere; internal/lifecycle/ops/fleet_publish.go:226 — the skip, on the object-store path only
action: departed
proposal: ASSUMED — "Refines decision 31: an object-store publish skips the facts pair when the row already on the target, read and accepted for ordering, names the same digest under the same row schema and was published in the same UTC hour, so the first publish of each hour sends it. A forced publish, an unchecked read and a git target always send it."
```
