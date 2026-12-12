# issue-718 · a production installation prunes old releases after each update, when asked

On branch `fix-release-prune-fetch-staging-restore-helper` from `main` at
`81d15e47`, executing [#718](https://github.com/morzecrew/morzer/issues/718)
directly. The issue is the spec. Pruning after an update is RFC 0031's
(decision 9, `ASSUMED`); what a desired-state document may set is RFC 0057's
(decision 5, `LOCKED`).

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

1. `internal/domain/installation.go`: `UpdateConfig.PruneReleases`, carried by
   unreleased schema 31.
2. `internal/lifecycle/ops/settings.go`: the `update.prune_releases` setting.
3. `internal/lifecycle/ops/update.go`: the update adds `prune-releases` when
   the setting is on, as it does on a sandbox.
4. `internal/lifecycle/ops/doctor.go`: `storage.releases-retained` says how many
   releases are past the count.
5. Docs: `parameters.md` (the wrong sentence and the settings table),
   `release-commands.md`.

## The build

```divergence
decision: 9
grade: ASSUMED
class: spec-gap
at: 2026-12-12T14:10:00Z
attempt: 1
claim: decision 9 says production never prunes automatically. That holds for the default, but an operator who set retention.releases had no way to have it applied short of running `release prune` on each machine, and on a fleet that updates unattended releases and their images filled small disks. The update now ends with the sandbox's `prune-releases` step when `update.prune_releases` is set: the same step, so last, non-fatal (Continue), honouring retention.releases, never the current, previous or staged release, and removing the pruned releases' images as `release prune` does. Unset, which is the default, nothing changes
evidence: internal/lifecycle/ops/update.go:888 — the step added for a sandbox or the setting; internal/lifecycle/ops/settings.go:87 — the setting; `go test ./test/suite -run TestAProductionUpdatePrunesReleasesOnlyWhenAsked` — failed on main with 'no installation setting named "update.prune_releases"'
action: departed
proposal: ASSUMED — "Refines decision 9: production prunes releases after an update only when the operator sets `update.prune_releases`, with the same `prune-releases` step a dev-mode machine runs. Absent, it never prunes automatically."
```

```divergence
decision: 5
grade: LOCKED
kind: resolved
at: 2026-12-12T14:12:00Z
attempt: 1
claim: decision 5 holds: `update.prune_releases` is an update setting, which morzer forbids a document to manage whatever a release declares. It is where `retention.releases` is, outside ManageableSettings, so a document can carry neither; an operator sets it with `config set`. The issue's "where allowed" is nowhere
evidence: internal/domain/sync.go:650 — ManageableSettings, unchanged
action: decided
```

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-12T14:14:00Z
attempt: 1
claim: the issue asks doctor to say how many releases are past retention.releases "as info, not a warning", and doctor has no info level: a result is ok, warn or fail. `storage.releases-retained` reports it as ok, with the count and `morzer release prune`, and on a production machine without the setting also names `update.prune_releases`. Ok, because keeping them is the operator's decision and a warning would change doctor's exit code over it. The count is the one PruneReleases removes (releasesPastRetention, shared). The field rides schema 31, still unreleased, rather than bumping again
evidence: internal/lifecycle/ops/doctor.go:1584 — the check; internal/domain/installation.go:625 — the field; `git show v0.25.0:internal/domain/installation.go` — InstallationSchemaVersion = 30
action: decided
proposal: ASSUMED — "`doctor` reports how many releases are past retention.releases as an ok result naming `morzer release prune`, never a warning: keeping them is the operator's decision."
```
