# issue-721, part 3 · listing the targets for the remote prune only when it could be due

On branch `fix-attest-prune-lock-and-listing` from `main` at `81d15e47`,
executing part 3 of [#721](https://github.com/morzecrew/morzer/issues/721)
directly. The issue is the spec. The remote prune is RFC 0082's: decision 11
(`ASSUMED`) lists every target on every operation, decision 4 (`ASSUMED`)
reads both layouts on a target not marked prefix-only and records no state
about it, and decision 17 (`ASSUMED`) has `doctor` warn when a prune would
remove anything. Parts 1, 2 and 4 of the issue are elsewhere.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

- With `retention.attestations_remote` set, the prune lists the targets only
  when a prune there could be due: once the statements filed since the last
  listing reach max(bound/10, 1), or a day after it. A derived file,
  `manager/attestation-listings.json`, keeps per target when it was last
  listed, how many statements were filed since, and what its last full
  listing showed. Between listings an operation reads that file, counts its
  statement, and stops: no stat of each statement, no rewrite of the order
  index, no listing.
- When `retention.attestations` is due on this machine, the prune lists as
  before, since the local prune keeps what a target lacks. The skip is for
  the case the issue names: only the remote bound set, or the local one not
  due.
- On a target not marked prefix-only, a full listing that shows none of this
  installation's statements directly below `attestations/` lets the next
  listings within a day read only the installation's prefix. The listing a
  day after the last full one reads both layouts again, so a flat statement
  that turns up later (an older manager run against this installation) is
  read within a day, and flat reading never ends.
- `doctor` lists every target whole, as before, and warns only once a target
  holds at least the slack past the bound, which a prune that runs would not
  leave.
- Deleting the file is safe: the next operation lists every target in full.

## Build

```divergence
decision: 11
grade: ASSUMED
class: spec-gap
at: 2026-12-12T02:54:26Z
attempt: 1
claim: decision 11 lists every target on every operation once the remote bound is set. That is a listing per operation per target, and a stat of every local statement and a rewrite of the order index before it, for a prune that removes about one statement an operation (#721 part 3: 81 ms an operation at 20,000 local statements). The prune now lists only once max(bound/10, 1) statements were filed since the last listing, or a day has passed, and between listings it reads a small derived file and stops. A local bound that is due lists as before. The window may run past the bound by under the slack between listings.
evidence: internal/lifecycle/ops/attest_prune.go:29-42 — pruneStatements returns early only with both bounds unset; internal/lifecycle/ops/attest_prune.go:60-79 — every operation stats each statement and rewrites the order index before listing
action: departed
proposal: ASSUMED — "Refines decision 11: with only the remote bound acting, the targets are listed for the prune once max(bound/10, 1) statements have been filed since the last listing, or a day after it, kept in the derived `manager/attestation-listings.json`; between listings an operation counts its statement there and reads nothing else. A target may hold up to the slack past the bound meanwhile. When retention.attestations is due, the targets are listed as before."
```

```divergence
decision: 4
grade: ASSUMED
class: spec-gap
at: 2026-12-12T02:54:27Z
attempt: 1
claim: decision 4 reads both layouts on every listing of a target not marked prefix-only, and says no state records when flat reading ends, citing RFC 0026 decision 8 (`LOCKED`). That row is about what the fleet publishes; nothing here is published. The listing it keeps on every prune covers every installation's statements on a shared target. A full listing that finds none of this installation's statements flat now lets the prune's listings for the next day read only its prefix. The listing a day after the last full one reads both layouts again, so flat reading never ends. `doctor` and `attest push` list as before. What is recorded is a cache: deleting it means a full listing next time.
evidence: internal/lifecycle/ops/attest_push.go:420-425 — a target not marked prefix-only is listed under attestations/ whole; .telltale/specs/0026-fleet-as-a-read-model/design.md:206 — RFC 0026 decision 8, about the published object
action: departed
proposal: ASSUMED — "Refines decision 4: on a target not marked prefix-only, the prune's listings read only the installation's prefix for a day after a full listing that found none of its statements directly below attestations/, recorded in `manager/attestation-listings.json`; the next listing after that day reads both layouts again. `doctor` and `attest push` read both layouts whenever they list."
```

```divergence
decision: 17
grade: ASSUMED
class: spec-gap
at: 2026-12-12T02:54:28Z
attempt: 1
claim: decision 17 has `backup.attestations-retained` warn whenever the next prune would remove anything. With listings spaced by the slack, a target holds up to slack−1 statements past the bound between listings, which no prune would remove yet. Warning about them would warn every day on every machine. The check now warns once a target holds the slack or more past the bound, which a prune that lists would not leave; fewer it reports as information.
evidence: internal/lifecycle/ops/doctor.go:966-973 — the warning on any statement past the bound
action: departed
proposal: ASSUMED — "Refines decision 17: `backup.attestations-retained` warns when a target holds max(bound/10, 1) or more statements past the bound; fewer, which the prune removes at its next listing, it reports without a warning."
```
