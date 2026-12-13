# fleet-forget-guard · `fleet forget` refuses an installation record it cannot read

On branch `fix-fleet-forget-unreadable-record` from `main` at `94a3f678`, on
the author's approval of 2026-12-13. #750's review found the gap, and RFC 0026
amendment A19 records it: `fleet forget` takes an installation record this
machine cannot read for no installation, so only `--stale-after` guards a live
installation whose record is broken. A19 is `ASSUMED`, proposed in
[issue-726-parts-2-3.md](issue-726-parts-2-3.md) at 2026-12-12T20:57:00Z, and
this departs from it. A20, the same command's lock and statement, is untouched.
RFC 0026 decision 2 (`LOCKED`: the reader cannot act) governs the file, and
the change reads this machine's state and writes none.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan, 2026-12-12

| File | Change | Rows |
|---|---|---|
| `internal/lifecycle/ops/fleet_forget.go` | `installedHere` returns an error beside its answer: none when the record is absent, the read's when it is there and does not read. `FleetForget` refuses that error unless `--force`, naming the record's path. | A19 |
| `test/suite/fleet_forget_test.go` | A record that is corrupt, or that cannot be read, is refused and forced; one that is absent is forgotten as before. | |
| `pages/docs/reference/fleet.md` | The refusal list gains the record. | |
| `CHANGELOG.md` | The Unreleased `fleet forget` entry gains it; the command has not shipped, so no `Fixed` entry. | |

Unsettled, and how each is settled here:

1. **Absent or unreadable.** `StateStore.InstallationExists` already tells
   "no" from "cannot tell", so a permission error on the record or its
   directory is never taken for absence. Present and unreadable covers a read
   error, a record that is not JSON, and one this manager's migration or
   validation refuses, a newer schema among them. Not load-bearing: it uses
   the distinction `init` already relies on.

One is load-bearing at most, under the gate's three.

```divergence
decision: A19
grade: ASSUMED
class: spec-gap
kind: departed
at: 2026-12-12T23:28:21Z
attempt: 1
claim: A19 takes an installation record this machine cannot read for no installation, so a live installation whose record is broken, unreadable or of a newer schema is guarded only by `--stale-after`, and a forced or late forget drops its row and facts until its next publish. The record's presence is knowable apart from its contents, so the command refuses a record that is there and does not read, unless `--force`, as it already refuses a row it cannot read. An absent record, and one naming another id, refuse nothing
evidence: .telltale/specs/0026-fleet-as-a-read-model/design.md:774-775 — A19, the unreadable record not taken for an installation; internal/lifecycle/ops/fleet_forget.go:69-84 — the refusal, unless --force; internal/lifecycle/ops/fleet_forget.go:142-156 — installedHere, a record there and unread now an error rather than absence; internal/infra/state/state.go:63-65 — InstallationExists, "no" told from "cannot tell"; internal/infra/atomicfs/atomicfs.go:500-513 — Exists, a permission error is not absence
action: departed
proposal: ASSUMED — A19's refusals gain one: "an installation record of that product on this machine that is there and cannot be read, since it may be that installation". Its sentence "An installation record this machine cannot read is not taken for one, so only `--stale-after` guards that case" no longer holds.
```

```divergence
decision: 2
grade: LOCKED
kind: resolved
at: 2026-12-12T23:28:21Z
attempt: 1
claim: the new refusal reads this machine's installation record and writes nothing, here or on the target, before it refuses; `fleet forget` still acts on a target and never on a machine
evidence: internal/lifecycle/ops/fleet_forget.go:142-156 — installedHere reads the record through a scoped state store; internal/lifecycle/ops/list.go:303-320 — forInstallation, a copy with no engine, lock or backup
action: decided
```

## Review, 2026-12-12

```divergence
decision: A19
grade: ASSUMED
class: spec-gap
kind: departed
at: 2026-12-12T23:52:06Z
attempt: 2
claim: the entry above told absence from "cannot tell" by `InstallationExists`, which follows links, so a record that is a symbolic link to nothing, or one under a state directory that is (as when `/var/lib/<product>` is moved to a volume that is not mounted), read as absent and the row was forgotten. Such a link is now an unreadable record: refused unless `--force`. A link that resolves, with no record behind it, is absence as before
evidence: internal/lifecycle/ops/fleet_forget.go:141-161 — installedHere, a link to nothing above the record now an error; internal/lifecycle/ops/fleet_forget.go:163-177 — linkToNothing, from the record up to the state directory; internal/infra/atomicfs/atomicfs.go:500-513 — Exists, os.Stat follows links
action: departed
proposal: ASSUMED — the row the entry above proposes reads "an installation record of that product on this machine that is there and cannot be read, or that a symbolic link to nothing stands for, since it may be that installation".
```
