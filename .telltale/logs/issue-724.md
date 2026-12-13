# issue-724 · a fleet publish hashes the whole release every time

On branch `perf-fleet-publish-cost` from `main` at `81d15e47`, executing
[#724](https://github.com/morzecrew/morzer/issues/724) directly. The issue is
the spec, and its stated risk is accepted by the author (2026-12-12): an
in-place edit that keeps a file's size and modification time goes unseen by a
publish until the next doctor or update. No RFC row governs how often the
installed release is hashed; RFC 0026's drift column says only that a row
reports drift.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## The cache

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T03:55:00Z
attempt: 1
claim: the issue asks for a stat fingerprint per release file (path, size, mtime_ns, mode) kept with the digest. Built as one fingerprint, a sha256 over every file's path, size, modification time in nanoseconds and full mode, in DigestTree's sorted order and over its file set, kept with the tree's digest and the release's root in `manager/release-digest.json`. One record, for one root: the tree digest is what callers compare, so a per-file digest would buy nothing, and a new root after an update is one full hash. The fingerprint is taken before the hash, so a file changed during it is hashed again next time. Cached loads are the publish's: the row's drift (`fleet_row.go`) and the facts task's release, in `refreshFacts` and in the `RunTask` it makes. `task run` and `task list` from the command line, update, rollback, `release verify`, doctor and every other reader hash in full. `refreshFactsBeforePublish` reads `published.refresh` and `refresh_every` from the manifest alone. Measured on this machine with a warm page cache, 12 files of 16 MiB and 60 of 4 KiB: DigestTree 110.7 ms a call, TreeFingerprint 0.095 ms
evidence: test/suite/fleet_test.go:941 — TestAPublishReusesTheReleaseDigestWhileItsFilesAreUnchanged, red on main: a publish hashed the whole release again; then doctor finds the same-stat edit, and a size change is seen by the next publish; internal/infra/atomicfs/copy.go:409 — TreeFingerprint; internal/lifecycle/ops/release_digest.go:23 — cachedDigestTree; internal/lifecycle/ops/apply.go:1523 — resolveCurrentReleaseCached; internal/lifecycle/ops/fleet_row.go:71 — the row's load; internal/lifecycle/ops/facts.go:70 — refreshFactsBeforePublish, manifest alone
action: decided
proposal: ASSUMED — "A fleet publish, its row and the facts task it runs, reuses the installed release's digest while one fingerprint of its files' paths, sizes, modification times and modes is unchanged, kept in a derived `manager/release-digest.json`. Every other reader of the installed release hashes it in full, `doctor`, `update`, `rollback` and `release verify` among them."
```

## RFC 0026 decision 8, found when the rows were recorded

Recording A17 (#740) found that the cache sits against RFC 0026 decision 8,
which the build above logged as unlisted instead of halting on it.

```divergence
decision: RFC 0026 D-8
grade: LOCKED
class: drift
at: 2026-12-12T14:14:06Z
attempt: 2
claim: RFC 0026 decision 8 (LOCKED) is that what the publish uses holds no new state; `manager/release-digest.json` is new state the publish reads, and the entry above logged it as unlisted rather than halting on decision 8
evidence: .telltale/specs/0026-fleet-as-a-read-model/design.md:206 — decision 8; internal/lifecycle/ops/release_digest.go:10-16 — the record the publish reads
action: halted
proposal: ASSUMED — the release digest cache departs from RFC 0026 decision 8 as RFC 0061's push record did, and row 8's header names A17 beside RFC 0061 decision 15
```

```divergence
decision: RFC 0026 D-8
grade: LOCKED
kind: resolved
at: 2026-12-12T14:14:06Z
attempt: 2
claim: the author ruled 2026-12-12 to depart from RFC 0026 decision 8 for the cache, as RFC 0061 did; the published row is unchanged, and the record is derived, so one that cannot be read or written costs a full hash
evidence: internal/lifecycle/ops/release_digest.go:18-23 — cachedDigestTree, a full hash when the record cannot be used
action: departed
```

**Drift count: 1.**
