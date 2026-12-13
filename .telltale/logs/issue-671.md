# issue-671 · A resume closes an operation whose steps all finished

On branch `fix-671-resume` from `main` at `198d22df`, executing
[#671](https://github.com/morzecrew/morzer/issues/671) directly, with no RFC.
The issue is the spec. What a resume does is RFC 0051's, whose decisions say
which step a resume starts again and which keep their credit, and none says
what a resume does when no step is left.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## The build

```divergence
decision: unlisted
grade: UNLISTED
class: spec-gap
at: 2026-12-10T12:43:00Z
attempt: 1
claim: an operation stopped after its last step was journaled, before the operation was, stays running with every step finished; resumePoint read FirstIncompleteStep's "not resumable" for it as a poisoned journal and refused, and a fresh run is refused by the gate on unfinished operations, so only status --clear-intervention closed it; a resume now closes it as succeeded, the step list still checked against the journal, completed steps carried forward, and the run treats them as any resume does: a step that is not idempotent on both sides keeps its credit, and an idempotent one runs again (RFC 0051 decision 15), which is how a resuming process rebuilds the state its command reads after the run; the gate's restore remedy names the resume for such a record
evidence: internal/lifecycle/engine/engine.go:613 — closing, and :657 — the safety check asked only of a step left to run; internal/lifecycle/preflight/preflight.go:704 — the remedy; internal/lifecycle/engine/engine_test.go:621 — TestResumeClosesAnOperationWhoseStepsAllFinished, red before the fix ("operation op_test cannot be resumed safely"); test/suite/restore_resume_test.go:450 — "after its last step", red before the fix
action: decided
proposal: ASSUMED — RFC 0051 gains "A resume of a record whose steps all finished closes it as succeeded: the step list is checked as for any resume, and no step that is not idempotent on both sides runs again."
```

**Drift count: 0.**
