# secret-remove · #454, `secret remove` renders and restarts

On branch `fix-secret-remove-restart` from `main` at `d9df7d67`. Fixes #454:
`secret remove` deleted the value and stopped, so the rendered file kept it
and the services that read it went on using it. No RFC governs it; the one
decision it needs was put to the author with the plan and ruled on
2026-11-29.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-11-29

| File | Change |
|---|---|
| `internal/cli/secret.go` | `secret remove` asks the disk gate first, as `set` does, then renders and restarts through `restartDependents`, and its summary names what restarted. The "nothing restarted" notice says a removed secret's file is empty now. |
| `internal/cli/secret_restart_test.go`, `secret_filevault_test.go` | A removal renders and restarts; a forced required one does neither and says so; the disk gate refuses before the removal. |
| `pages/docs/reference/secret-commands.md` | `secret remove` and the paragraph on what follows a change. |
| `CHANGELOG.md` | `### Fixed`. |

### Decision this plan needs

1. What `remove --force` of a required secret does after the removal. A
   required secret is not rendered without a value, so the render refuses.
   Lean: store the removal, skip the render and the restart, and say the
   services keep the old value until the secret is set again. The other
   choice was `secret edit`'s: the render's refusal, reported as an error
   with the removal already stored.

### Ruling, 2026-11-29

The author ruled "record leans" on 2026-11-29, so the lean stands.

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-11-29T15:16:34Z
attempt: 1
claim: a forced removal of a required secret leaves nothing the render accepts, and the issue leaves open whether the command fails after the removal is stored or warns
evidence: internal/cli/secret.go:214
action: decided
proposal: ASSUMED — secret remove --force of a required secret stores the removal, renders and restarts nothing, and says the services keep the old value until secret set stores a new one; secret edit keeps reporting the render's refusal
```

**Drift count: 0.**
