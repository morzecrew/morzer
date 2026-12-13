# rfc-0062-s3-probe · RFC 0062, the S3 bucket check under a prefix-scoped credential

On branch `fix-s3-prefix-probe` from `main` at `d9df7d67`. RFC 0062 P2 (#455)
promised that a target added with `--prefix-only` works with a credential
limited to the installation's prefix (decision 3, §5.3). On S3 such a credential
is an `s3:ListBucket` grant conditioned on `s3:prefix`, and the adapter begins
every backup operation with a HeadBucket, which carries no prefix. Found while
writing P3's page on the objects on a target, before P3 shipped.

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
| `internal/adapters/target/s3/s3.go` | `store` checks the bucket with a one-key listing under the target's own prefix instead of a HeadBucket. `NoSuchBucket` keeps the "does not exist" refusal; anything else is `unreachable`, as before. |
| `test/suite/backup_prefix_scoped_docker_test.go` | A RustFS user whose policy is a prefix-conditioned `ListBucket` and object actions under the prefix pushes, lists, verifies, fetches and removes under it, and cannot list the root. |
| `CHANGELOG.md` | `### Fixed`. |

The page P3 writes follows this fix, without its "not measured" warning (the
author's ruling below).

### Decisions this plan needs

1. The order. Lean: this fix first, then P3's page states the scoped policy as
   working, measured on RustFS, and RFC 0062 is marked complete with P3. The
   other choice was P3 now, with a warning that the bucket check is not
   measured, and this fix after.

### Ruling, 2026-11-29

The author ruled "record leans" on 2026-11-29: this fix first, then P3.

```divergence
decision: 10
grade: ASSUMED
class: spec-gap
at: 2026-11-29T15:55:48Z
attempt: 1
claim: decision 10 leaves the three adapters unchanged, and the s3 adapter checks the bucket with a HeadBucket before every backup operation, which a ListBucket grant conditioned on s3:prefix refuses, so decision 3's credential limited to the prefix fails on S3
evidence: internal/adapters/target/s3/s3.go:94-112
action: departed
proposal: ASSUMED — refines decision 10: the s3 adapter checks the bucket with a one-key listing under the target's own prefix rather than a HeadBucket, so a credential limited to the prefix passes it; NoSuchBucket keeps its refusal, and nothing else in the adapters changes
```

Reproduced red before the fix:
`go test -tags docker ./test/suite -run TestABackupCredentialLimitedToItsPrefix`
failed on the push with "the backup target s3://backups-scoped refused these
credentials (AccessDenied)".

**Drift count: 0.**

## Built, 2026-11-29

- `store` lists one key under the target's own prefix, through
  `ListObjectsIter`, and stops at the first answer. `NoSuchBucket` keeps its
  refusal, and every other error goes to `unreachable` as before.
- `TestABackupCredentialLimitedToItsPrefix` passes: the scoped user pushes,
  lists, verifies, fetches and removes under its prefix, and listing the root
  is refused. `TestS3RefusesABucketThatIsNotThere`,
  `TestS3RefusesWrongCredentialsByName`, the S3 contract suite and
  `TestAWriteOnlyPrefixScopedCredential` still pass.
- No changelog entry, against the plan: `--prefix-only` is unreleased, and its
  `### Added` entry already says a credential limited to the prefix works.
  This makes it true before it ships.

**Drift count: 0.**
