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

## Part 4, the root listed once a week

```divergence
decision: 2
grade: ASSUMED
class: discovery
at: 2026-12-12T03:05:00Z
attempt: 1
claim: decision 2 has every reader list the installation's prefix and the target's root, for backups managers before 0.20.0 wrote there. The root listing is recursive (decision 22), so on a target not marked prefix-only it walks every object every installation wrote, attestations included, at each backup's retention, `backup list --remote` and doctor's daily target check. Once a listing of the root finds none of this installation's backups there, readers skip the root for seven days, recorded per target in a derived `manager/backup-roots.json`, and then list it again; doctor runs daily, so it re-checks weekly as the issue asks, and so does any other reader first past the week. A root that holds one of the installation's backups is never recorded clean, and a record that cannot be read or written leaves the root listed as before. Only a read for this machine's own installation skips it: one that finds the installations a target holds lists the root as before. The `backup target add` probe reads the same way, so a target already found clean is not listed at the root by it either. Keyed by the target's canonical URL hashed, as RFC 0061's push record is
evidence: test/suite/backup_prefix_only_test.go:252 — TestARootWithNoOlderBackupsIsListedOnceAWeek, red on main: the second read listed the root again; internal/lifecycle/ops/target_layout.go:97 — the skip; internal/lifecycle/ops/target_layout.go:158 — rootClean; internal/lifecycle/ops/target_layout.go:122 — the record
action: departed
proposal: ASSUMED — "Refines decision 2: on a machine with an installation, a read skips the target's root for seven days after a listing of it found none of the installation's backups there, recorded in a derived `manager/backup-roots.json`, and lists it again after them; doctor's daily target check is the weekly re-check. A root that holds one is listed by every read."
```

```divergence
decision: unlisted
grade: UNLISTED
class: discovery
at: 2026-12-12T04:40:00Z
attempt: 2
claim: the record of clean roots was keyed by the target alone, so on one machine a root found clean of this installation's backups was skipped for another's: an import reads as on a machine with none, for the installation it names, and a machine with no installation reads whichever `--installation` says. The record is now keyed by the owner, product and installation id, and the target, so a root is skipped only for the owner whose listing found it clean
evidence: test/suite/backup_prefix_only_test.go:295 — TestARootCleanOfOneInstallationIsListedForAnother, red before: an import for another installation found none of its older backups at the root; internal/lifecycle/ops/target_layout.go:166 — rootKey
action: decided
proposal: ASSUMED — "Refines decision 2, as proposed above: the record of a clean root names the installation whose listing found it clean, and only that installation's reads skip it."
```
