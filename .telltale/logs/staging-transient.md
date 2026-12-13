# staging-transient · a transient fetch failure is recorded as a refusal (#502)

On branch `staging-transient` from `main` at `939317be`. A fix to how RFC 0016's
staging records a refusal, released in 0.20.0: `stageUnderLock` records every
failure to stage what a channel points at as `candidate.Refused`
(`internal/lifecycle/ops/channel.go:281`), and `lastSeenUpstream` then answers
with that candidate's upstream digest, so no later poll fetches the release
again until the tag moves. A registry that answered the peek and then failed
the download is remembered as a refused release. No RFC governs it; the
decisions were put to the author with a lean each and ruled 2026-12-02: as
leaned.

**Drift count: 0.**

| Class | Test | Meaning |
|---|---|---|
| `discovery` | Could not have been known before code existed | Healthy — the spec was right to be silent |
| `spec-gap` | Could have been known; the spec was silent or at the wrong altitude | The design process missed something |
| `drift` | The spec covered it and it was built otherwise anyway | **A defect** |
| `irreducible` | No amount of design settles it | Stop and spike |

## Plan, 2026-12-02

| File | Change |
|---|---|
| `internal/lifecycle/ops/channel.go` | `stageUnderLock` records a refusal only when the failure is the artifact's; a failure of the transport or of this machine is returned with nothing written, so the next poll fetches again. |
| Tests | A blob the registry fails with a 503 records nothing, and the next poll, and the update timer's tick, stage it; a corrupt blob is still recorded and not fetched again; the classification against each kind. |
| `CHANGELOG.md`, `pages/docs/operating/updating.md` | `### Fixed`; "Following a channel" says which failures are remembered. |

The sources already classify by kind. OCI's `registryError`
(`internal/adapters/source/oci/oci.go:444`) gives `RuntimeError` for a response
other than 401, 403 or 404, or none, and `ValidationError` for those three.
HTTPS gives `RuntimeError` for a transport failure or a 5xx and retries it,
then wraps the last one as `ValidationError(lastErr)`
(`internal/adapters/source/https/https.go:245`), so its chain holds both
kinds. Verification and `stageCandidate`'s own refusals are `ValidationError`.

### Decisions

1. Which failures are recorded. A failure is recorded unless it is the
   transport's or this machine's own: `domain.ErrRuntime` anywhere in its
   chain (cannot reach, a status other than 401/403/404, a broken download,
   HTTPS's spent retries), `ErrInternal`, `ErrInstallation`, and a context
   cancelled or past its deadline. Everything else stays recorded as today.
   Enumerating the negative keeps today's behaviour for a kind nobody listed.
2. 401 and 403 stay recorded, as `ValidationError`: an operator fixes the
   login, then `update --check` or `update --stage` polls again.
3. No backoff. A registry that keeps failing costs a peek and a partial
   download per tick, bounded by the timer's interval.
4. Refusals an older manager recorded carry no kind; they are left alone and
   clear as today when the channel moves.
5. A transient failure is returned as a failed peek is today: the command
   exits non-zero naming it, the timer's tick fails once and tries again, and
   `status` keeps showing the last candidate.
6. A release a desired-state document names (RFC 0068, #501) needs no code:
   its cycle already holds a staging error with no recorded refusal as
   `pending`, `unreachable`. A test for it goes into whichever PR lands second.

### Rulings, 2026-12-02

Decisions 1 to 6 were put to the author with their leans before any code and
ruled 2026-12-02: as leaned.

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T14:58:59Z
attempt: 1
claim: RFC 0016 records a refused bundle so a poll does not download it every tick to reach the same refusal, and is silent on a fetch that failed for a reason the next attempt would not repeat. stageUnderLock records both alike, so a transport failure keeps a good release out until the channel moves. Ruled: only a failure that is not the transport's or this machine's is recorded; one whose chain holds ErrRuntime, ErrInternal, ErrInstallation or a context error is returned with nothing written.
evidence: internal/lifecycle/ops/channel.go:281
action: decided
proposal: UNLISTED — a staging failure of the transport or of this machine is not recorded as a refusal, and the next poll fetches again
```

## Review, 2026-12-02

```divergence
decision: UNLISTED
grade: UNLISTED
class: spec-gap
at: 2026-12-02T15:32:09Z
attempt: 1
claim: Decision 1 listed the transport's and this machine's failures by domain kind, and two do not arrive as those kinds. The HTTPS source returns domain.Interrupted when its retry backoff is cancelled, and atomicfs wraps a failed write of an extracted file as ValidationError, keeping the OS error as its cause, so a full disk was recorded as a refused release. Decided: ErrInterrupted joins the list, and so do ENOSPC, EDQUOT, EROFS and EIO anywhere in the chain; ENOENT does not, since a file the bundle lacks is the artifact's.
evidence: internal/lifecycle/ops/channel.go:334
action: decided
proposal: UNLISTED — a staging failure that is a cancelled download, or a full, over-quota, read-only or failing disk, is not recorded as a refusal
```
