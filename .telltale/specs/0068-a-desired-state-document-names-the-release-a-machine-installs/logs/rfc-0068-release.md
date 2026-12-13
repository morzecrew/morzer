# rfc-0068-release · RFC 0068, a desired-state document names the release a machine installs

On branch `rfc-0068-release` from `rfc-0068-rulings` at `f8b476e5` (#499,
the rulings, on `main` at `8fa5ba98`), executing
[RFC 0068](../design.md)
in full, as its §12 phases it: one PR, for 0.21.0. Decisions 6 and 12–23
were ruled by the author 2026-12-02. The thirteen decisions the plan needs
and the RFC does not make were put to the author with a lean each, and ruled
2026-12-02: as leaned.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-12-02

| File | Change | Rows |
|---|---|---|
| `internal/domain/sync.go` | `SyncConfig.AllowRelease` (`off`, `gated`, `ungated`; empty reads as `off`). `SyncConfig.Release`: the applied document's `release` and what became of it, with local-only `OperationID` and `Message` as `SyncDocument` has. The states, classes and causes. `ReleaseInForce(now)`: allowed, not refused as `not-allowed`, carried by the applied document, and that document not expired. | 4, 6, 7, 15, 18, 21 |
| `internal/domain/installation.go` | `Validate`: `sync.allow_release` takes only its values; anything but `off` needs `require_signature` with a key, `update.channel` and `update.check`. The schema 26 comment names the new fields; no bump. | 4, 18 |
| `internal/domain/fleet.go` | `FleetSync.Release`, built field by field, never the message. The schema 6 comment names it; no bump. | 18 |
| `internal/lifecycle/ops/change_document.go` | A `release` section, read only in a desired-state document or its body: exactly one of `version` (a semver) or `hold: true`. `config apply -f` keeps refusing it, with a hint. | 1, 2 |
| `internal/lifecycle/ops/state.go` | `state publish` reads the authority's file as a desired-state body, so it can carry `release`. | — |
| `internal/lifecycle/ops/settings.go` | The `sync.allow_release` setting, and its refusals for the whole command's result beside `checkSignaturePolicy`'s. | 4 |
| `internal/lifecycle/ops/sync_release.go` (new) | The release half of a cycle: the verdict before the change, the staging through `FollowChannel` and the checks after it, the install held back or refused or run, and the outcome written under the lock. | 3, 5–10, 13, 16, 20, 23 |
| `internal/lifecycle/ops/sync.go` | `listCycle` judges and stages before `runChange` (decision 13), records the verdict in the record step, and installs after a change that succeeded. Every tick retries a `pending` release while its document is in force. `SyncReport.Release`; a changed release state is news for the row. | 7, 13, 14 |
| `internal/lifecycle/ops/update.go` | An unexported field naming the document, for the journal and the attestation; under the lock, a document's install is refused when the staged candidate is no longer the named version; an operator's update while the authority owns the release journals what it said. | 5, 10, 19 |
| `internal/lifecycle/ops/channel.go` | `RunUnattended` installs nothing while `ReleaseInForce`, whatever `update.auto_apply` says. | 12, 15, 21 |
| `internal/lifecycle/ops/doctor.go` | Check `sync.release`. | 21 |
| `internal/cli`, `internal/ui/views` | The release line in `sync now` and `sync status`. | 18 |
| Docs | `desired-state.md`, `parameters.md`, `fleet.md`, `managing-from-elsewhere.md`, `commands.md`. | 1, §7 |
| `CHANGELOG.md` | `### Added`, under Unreleased. | §7 |

Tests are mapped to §6, in `test/suite/sync_release_test.go` and beside the
parser, the setting, the timer and the row.

### Findings while reading

- `config apply` runs while the installation is stopped and does not gate on
  an open operation, so `stopped` and `waiting` surface only at the install
  step.
- The setting the RFC calls `policy.require_signature` is
  `release.require_signature` at `config set`
  (`internal/lifecycle/ops/settings.go:724`). The docs use the setting's name.
- `assessUnattended` mixes the gate, `CheckUpgrade` and parameter waits into
  one list of reasons. The release half needs classes, so it calls
  `domain.AssessUnattended` and `domain.CheckUpgrade` apart.

## Rulings, 2026-12-02

Each decision below was put to the author with its lean before any code and
ruled 2026-12-02 as leaned.

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T12:01:38Z
attempt: 1
claim: Staging the named release peeks the channel, a phone-home `update.check` gates unless an operator typed the command (RFC 0016). A sync tick is nobody typing. The RFC requires require_signature with a key for sync.allow_release and says nothing of the channel or update.check. Ruled: sync.allow_release other than off also needs update.channel set and update.check on, refused at config set and in Validate as require_signature is, and clearing either while it is on is refused; the authority's document never stands in for the operator's consent to contact the vendor.
evidence: internal/lifecycle/ops/channel.go:135
action: decided
proposal: UNLISTED — sync.allow_release other than off needs release.require_signature with a key, update.channel and update.check; turning any of them off while it is on is refused
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T12:01:38Z
attempt: 1
claim: `state publish` validates the authority's file with the change-document parser, which refuses a `release` section, and the RFC does not say how the authority writes one. Ruled: in the same file, read as a desired-state body; no new flag. `config apply -f` keeps refusing it.
evidence: internal/lifecycle/ops/state.go:126
action: decided
proposal: UNLISTED — the authority writes `release` in the file `state publish` takes; a local change document refuses it
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T12:01:38Z
attempt: 1
claim: §5.1 allows `hold: true` and is silent on `hold: false`. A document without `release` is what lifts a hold (decision 21), so false would be a second way to say it. Ruled: `hold: false` is an invalid document, refused whole.
evidence: .telltale/specs/0068-a-desired-state-document-names-the-release-a-machine-installs/design.md:174
action: decided
proposal: UNLISTED — `release.hold` takes only true; false is invalid
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T12:01:38Z
attempt: 1
claim: Decision 5 has the version checked again, under the lock and right before installing, to be the one the channel offers. Under the lock the code judges only a pinned key's index (refuseHeldForIndex); without an index there is nothing signed to read there, and a registry call under the deployment lock is what FollowChannel is shaped to avoid. Ruled: the cycle's own FollowChannel peek, at the install's cycle, is what the channel offers now; under the lock the install is refused when the staged candidate record is no longer the named version, and the index is judged as the timer's install judges it. No second peek under the lock.
evidence: internal/lifecycle/ops/channel_index.go:488
action: decided
proposal: UNLISTED — "checked again right before installing" is the install cycle's peek plus, under the lock, the staged candidate still being the named version and the index judged as for the timer
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T12:01:38Z
attempt: 1
claim: §5.4 installs at the first cycle after the cause clears, and a tick whose hint is unchanged lists nothing and returns early. Decision 21 lapses a hold with its document and is silent on a named version. Ruled: every sync tick retries a pending release while its document is in force, a tick the hint skipped included; past the document's expiry nothing is installed and the authority owns nothing, for a named version as for a hold, so a quiet authority hands the machine back to its timer. State keeps what was recorded, and doctor says it lapsed.
evidence: internal/lifecycle/ops/sync.go:171
action: decided
proposal: UNLISTED — a pending release is retried on every tick while its document is in force; a named version lapses with its document as a hold does
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T12:01:38Z
attempt: 1
claim: Decision 6 names the gate as rollback_safe and a readable database_schema_produces, and §5.7 lists the classes without saying which refusal is which. AssessUnattended also checks the signature policy, which sync.allow_release already requires, relaxes the recovery half on a dev installation, and refuses skip_backup, which decision 23 makes its own class. Ruled: `gate` is AssessUnattended's recovery half, relaxed on a dev installation as it is today; policy.skip_backup_before_update is `no-backup` whichever value of sync.allow_release, checked first; CheckUpgrade's problems (upgrade_from, min_manager_version) are `upgrade-from`; a value the release needs and the machine lacks, and update's other refusals before the engine runs, are `preflight`; a run that failed or rolled back is `failed`.
evidence: internal/domain/version.go:527-572
action: decided
proposal: UNLISTED — the refusal classes map as: gate, AssessUnattended's recovery half; no-backup, skip_backup whatever the value; upgrade-from, CheckUpgrade; preflight, update's refusals before the engine; failed, a run that ended unsucceeded
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T12:01:38Z
attempt: 1
claim: The RFC lists the checks and classes and gives no order, and the order decides which class a release failing two of them reports. Ruled: not-allowed; installed or older; no-backup; stage, then not-offered, index-expired; the configuration; then pending (stopped, waiting, drift, the last including a file no release rendered); gate; upgrade-from; preflight; the update.
evidence: .telltale/specs/0068-a-desired-state-document-names-the-release-a-machine-installs/design.md:256-261
action: decided
proposal: UNLISTED — the release's checks run in the order not-allowed, installed or older, no-backup, not-offered, index-expired, pending, gate, upgrade-from, preflight
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T12:01:38Z
attempt: 1
claim: The timer marks a candidate whose install failed (candidate.Failed) and never retries it until the channel moves. Decision 9 makes the serial the retry key for a document. Ruled: a document's failed install does not mark candidate.Failed; the timer installs nothing while the authority owns the release anyway, and a newer document naming it again is tried.
evidence: internal/lifecycle/ops/channel.go:763
action: decided
proposal: UNLISTED — a document's failed install is recorded on sync.release, never on the update candidate
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T12:01:38Z
attempt: 1
claim: `sync now --dry-run` plans the document and applies nothing, and a plan of FollowChannel stops before staging, so the version behind a moved channel is unknown to it. Ruled: a dry run stages and installs nothing and records nothing; it reports the classes it can decide without fetching (not-allowed, installed, older, no-backup), and otherwise that the version would be staged and installed.
evidence: internal/lifecycle/ops/channel.go:205
action: decided
proposal: UNLISTED — a dry run of a document naming a release reports what it can decide without fetching, and stages nothing
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T12:01:38Z
attempt: 1
claim: Decision 10 journals an operator's update that ran under a hold, and says nothing of one that ran while the authority named a version. The fact is the same for the same reader. Ruled: an operator's update while the authority owns the release journals what the document said, a hold or the version.
evidence: .telltale/specs/0068-a-desired-state-document-names-the-release-a-machine-installs/design.md:442
action: decided
proposal: UNLISTED — an operator's update while the authority owns the release journals what its document said
```

```divergence
decision: 7
grade: ASSUMED
class: spec-gap
at: 2026-12-02T12:01:38Z
attempt: 1
claim: Staging the named release can fail for this machine's own reasons, a registry that does not answer, which §5.7 neither lists as a cause nor as a class; and for the bundle's, a signature or digest that does not verify. Ruled: an unreachable registry is the machine's own failure, as a sync target it cannot reach is, so the release stays pending with a fourth cause, `unreachable`, and is retried; a bundle that fails its signature or digest is `not-offered`, since the vendor offers no such release. Departs from decision 7's list of causes.
evidence: .telltale/specs/0068-a-desired-state-document-names-the-release-a-machine-installs/design.md:305
action: departed
proposal: ASSUMED — held back as the timer is, reported as pending with a cause of stopped, drift, waiting, or unreachable for a registry the staging could not reach; a bundle that does not verify is not-offered
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T12:01:38Z
attempt: 1
claim: The document's serial commits in config apply's record step (RFC 0057 decision 25), and the install is a second operation after it, under its own lock. The RFC records the release's outcome and does not say when. Ruled: the verdict before the install (refused with its class, held, installed, or accepted) commits with the serial in the record step; the install's outcome is written after it, under the deployment lock, as markInstallFailed writes the timer's.
evidence: internal/lifecycle/ops/sync.go:298
action: decided
proposal: UNLISTED — sync.release's verdict commits with the serial; the install's outcome is a second write under the lock
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T12:01:38Z
attempt: 1
claim: A manager without this RFC parses a document with `release` as one naming an unknown section, and refuses it whole as invalid. The RFC is silent on a mixed fleet. Ruled: no negotiation; the authority reads each machine's version in its row, and the docs say a machine before 0.21.0 refuses such a document whole.
evidence: internal/lifecycle/ops/change_document.go:148
action: decided
proposal: UNLISTED — a manager before 0.21.0 refuses a document carrying `release` whole, as invalid; the authority names a release only to machines whose row shows 0.21.0 or later
```

## Building, 2026-12-02

```divergence
decision: UNLISTED
grade: UNLISTED
class: discovery
at: 2026-12-02T12:17:08Z
attempt: 1
claim: A dry run stages nothing (U9), and RFC 0058's sort reads the staged release to decide which names wait for it. So a dry run of a document that names a release not yet staged, and gives a value only that release reads, plans the document as refused whole (unmanageable), where the real run stages first and applies it. Found writing the dry-run test. Decided: kept; a plan cannot know what an unfetched release manages, and fetching it is the change a plan declines. With the release staged, by the timer or `update --stage`, the plan agrees with the run. The docs say so.
evidence: test/suite/sync_release_test.go:555
action: decided
proposal: UNLISTED — a dry run of a document naming an unstaged release plans its values against what is staged now, and can report a refusal the real run does not make
```

## Reconciling, 2026-12-02

Two corrections found while the build's rows were reviewed for RFC 0068.

```divergence
decision: 5
grade: ASSUMED
class: spec-gap
at: 2026-12-02T17:20:37Z
attempt: 2
claim: The entry above for "checked again right before installing" was logged as unlisted, and it narrows decision 5, which reads as a second look at what the channel offers, under the lock and right before installing. The build makes no registry call under the lock: the install cycle's own peek is what the channel offers, and under the lock the staged candidate must still be the named version from the channel followed now, with the index judged as for the timer. A channel that moves between the peek and the lock is not caught by that install; the next cycle's peek is. Recorded here against decision 5, which it departs from.
evidence: internal/lifecycle/ops/sync_release.go:108
action: departed
proposal: ASSUMED — under the lock, the named install is checked against the staged candidate and the index, not a second peek; a channel moving between the cycle's peek and the lock is caught at the next cycle
```

```divergence
decision: UNLISTED
grade: UNLISTED
class: drift
at: 2026-12-02T17:20:37Z
attempt: 1
claim: The ruled order of the checks puts not-offered before index-expired. judgeRelease reports a staging refusal the channel's index made, one that names another release, as index-expired before it asks whether the named version is staged, so that refusal is index-expired and not not-offered; and a registry the staging could not reach is pending, unreachable, at the staging step, which the ruled order leaves unplaced. Built that way without an entry first.
evidence: internal/lifecycle/ops/sync_release.go:108
action: decided
proposal: UNLISTED — the checks run not-allowed; installed or older; no-backup; staged, or pending unreachable; index-expired for a staging refusal the index made; not-offered; index-expired for an index that expired or names another release; the configuration; pending (stopped, waiting, drift); gate; upgrade-from; preflight; the update
```

**Drift count: 1.**
