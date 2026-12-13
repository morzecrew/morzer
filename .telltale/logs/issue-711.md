# issue-711 · the registry probe asks for a pinned digest alone

On branch `fix-711-probe-by-digest` from `main` at `f10a3339`, executing
[#711](https://github.com/morzecrew/morzer/issues/711) directly. The issue is
the spec. `doctor`'s `network.registry` probe is RFC 0023's for Quadlet (decision
57, `ASSUMED`); no row says which form of a pinned reference the probe asks for.

**Drift count: 0.**

Where building this disagreed with the design for it, written at the moment it
happened. Nothing here is revised afterwards to agree with what was later
settled, and nothing here has been folded back into the spec's own text.

## Plan

1. `internal/domain/image.go`: `DigestRef(ref)`, the reference by its digest
   alone when it pins one, beside `RepositoryOf`, which already knows where a
   tag ends.
2. `internal/adapters/runtime/compose/compose.go` and
   `internal/adapters/runtime/quadlet/images.go`: `ProbeRegistry` inspects
   `DigestRef(imageRef)`.
3. Tests: both adapters' argv, and `DigestRef` with a registry port.

## The build

```divergence
decision: 57
grade: UNLISTED
class: discovery
at: 2026-12-11T21:25:00Z
attempt: 1
claim: decision 57 probes with `podman manifest inspect` and says nothing of the reference's form. Measured against a local registry whose tag was pushed twice: Docker 29.9.3's `docker manifest inspect repo:tag@<first digest>` fails ("unsupported manifest format" for a single image's manifest; the issue's index case reads "manifest verification failed") while `repo:tag@<current digest>` passes, and Podman 6.2.0's refuses any reference with both ("Docker references with both a tag and digest are currently not supported"), so on Quadlet a release pinning `tag@digest` warned on every run. `repo@<digest>` passes on both. Pulls are unaffected: Docker pulls such a reference by its digest, and `podman pull` of the same reference succeeded. Both adapters now probe `DigestRef(ref)`; a reference with a tag and no digest is probed as written
evidence: internal/adapters/runtime/quadlet/images.go:69 — the Quadlet probe; internal/adapters/runtime/compose/compose.go:1284 — the Compose probe; internal/domain/image.go:198 — DigestRef
action: decided
proposal: ASSUMED — "A registry probe asks for a pinned reference by its digest alone, `repo@sha256:…`, dropping a tag pinned beside it: Docker's `manifest inspect` fetches such a reference by its tag and fails once the tag has moved on, and Podman's refuses one with both. A reference with no digest is probed as written."
```
