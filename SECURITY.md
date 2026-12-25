# Security policy

## Reporting a vulnerability

Please report privately through
[GitHub's security advisories](https://github.com/morzecrew/morzer/security/advisories/new)
rather than opening a public issue.

Include what you did, what happened, and what you expected. A proof of concept
helps, but a clear description is enough — do not delay a report to build one.

You should get an acknowledgement within a few days. This is a small project;
there is no paid response team and no bounty.

## Supported versions

**The latest 0.x release, and nothing else.** There is no backport branch: a fix
ships in the next release and an operator on an older one upgrades to it.

While the major version is 0 there is no long-term support to offer and saying
otherwise would be a promise nobody here can keep. What *is* promised is that
upgrading is a supported path rather than a reinstall — an older installation's
state is migrated forward, and a manager refuses state written by a newer one
rather than misreading it.

| Version | Supported |
| --- | --- |
| 0.25.x | ✅ |
| 0.24.x | ❌ — upgrade to 0.25.x |
| 0.23.x | ❌ — upgrade to 0.25.x |
| 0.22.x | ❌ — upgrade to 0.25.x |
| 0.21.x | ❌ — upgrade to 0.25.x |
| 0.20.x | ❌ — upgrade to 0.25.x |
| 0.19.x | ❌ — upgrade to 0.25.x |
| 0.18.x | ❌ — upgrade to 0.25.x |
| 0.17.x | ❌ — upgrade to 0.25.x |
| 0.16.x | ❌ — upgrade to 0.25.x |
| 0.15.x | ❌ — upgrade to 0.25.x |
| 0.14.x | ❌ — upgrade to 0.25.x |
| 0.13.x | ❌ — upgrade to 0.25.x |
| 0.12.x | ❌ — upgrade to 0.25.x |
| 0.11.x | ❌ — upgrade to 0.25.x |
| 0.10.x | ❌ — upgrade to 0.25.x |
| 0.9.x | ❌ — upgrade to 0.25.x |
| 0.8.x | ❌ — upgrade to 0.25.x |
| 0.7.x | ❌ — upgrade to 0.25.x |
| 0.6.x | ❌ — upgrade to 0.25.x |
| 0.5.x | ❌ — upgrade to 0.25.x |
| 0.4.x | ❌ — upgrade to 0.25.x |
| 0.3.x | ❌ — upgrade to 0.25.x |
| 0.2.x | ❌ — upgrade to 0.25.x |
| 0.1.x | ❌ — upgrade to 0.25.x |
| `main` | Fixes land here first; it is not a release |

## Verifying a release

Released binaries ship a `SHA256SUMS` signed with minisign. The public key is
[`morzer.pub`](morzer.pub) in this repository:

```sh
minisign -Vm SHA256SUMS -p morzer.pub
sha256sum -c SHA256SUMS
```

`morzer self-update` makes both checks itself, in-process, against a copy of
`morzer.pub` compiled into the binary: the signature over `SHA256SUMS`, then the
downloaded archive against its own line. It needs no `minisign` tool, and no
flag, setting or environment variable changes the key or skips a check. The
key is the one compiled into the binary that runs it, so it is the key your
first install verified against only if that install checked the signature:
`install.sh --require-signature` makes it.

**Keep your own copy of the key.** Published here, it is only as trustworthy as
this repository: anyone who could replace a release artifact could replace the
key beside it. What it does give you is continuity — a release signed by a
different key than the one you verified last time is worth stopping over. The
key does not change between releases.

### The post-quantum root

The manager also carries a post-quantum root, an ML-DSA-87 key, in
[`morzer.mldsa87.pub`](morzer.mldsa87.pub), compiled in beside `morzer.pub`.
A `self-update` checks a release's post-quantum signatures, `SHA256SUMS.sigs`,
against it whenever the release carries them, and refuses one whose signatures
do not verify; none is required yet, so a release without them installs as
before. Each release from 0.26.0 on carries them, made with the root on a
machine with no network: the root never enters CI, and
[`RELEASING.md`](RELEASING.md) has the step. The root is learned now, while
minisign still holds, so that a later release can require it
([RFC 0078](.telltale/specs/0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations/design.md),
decision 4).

Its fingerprint, which `morzer version` prints as `pq root`:

```text
cddf7fd67c763fcf7c56ba98f4d8282ae69f116b407b09e92db13afa3c870551
```

This file, each release's notes and the
[installation page](https://morzecrew.github.io/morzer/latest/get-started/installation/#checking-the-post-quantum-root)
publish it, each by a different route than the release mirror. Compare the
one your manager prints with at least one of them, and stop if they differ.

0.25.0 replaced the root 0.24.0 compiled in, which signed nothing before its
seed was lost. The fingerprint in 0.24.0's release notes is that root's and no
longer applies.

This is a different key from the one an installation configures in
`policy.signing_keys`. That one belongs to whoever publishes the release bundles
you deploy, and is theirs to rotate.

## What is in the threat model

morzer is a deployment tool that runs as root, holds an installation's secrets,
and executes hooks that ship inside release bundles. The threats it is built to
resist:

- **A tampered release bundle.** Bundles are identified by a content digest over
  every file's path, contents and executable bit. `update` refuses a digest that
  does not match what was pinned, and a version already installed with different
  content is refused rather than overwritten.
- **Secret leakage.** Values never reach process arguments, logs, the operation
  journal, or machine-readable output. Rendered secrets are `0400` inside a
  `0700` directory on tmpfs, and generated configuration holds paths to secrets
  rather than the values.
- **Two operations racing.** Every mutating command takes an advisory lock
  recording who holds it.
- **A partially applied change.** Operations are step sequences that journal
  before and after each step and compensate on failure. What cannot be undone
  automatically stops and says so rather than guessing a repair.
- **Path traversal from a bundle.** Extraction and configuration rendering are
  confined by `os.Root`, so containment is enforced by the kernel rather than by
  string inspection.
- **A hostile archive.** `tar.zst` extraction refuses entries that escape the
  destination, symlinks and hardlinks, device nodes, FIFOs and sockets, and
  anything exceeding the entry, per-file or total size limits — enforced *during*
  extraction, so a decompression bomb is refused while it is being written rather
  than once the disk is full. Permissions are normalised to `0755` or `0644`, so
  a bundle cannot ship a world-writable file. Each of these is covered by a
  fixture built in the test that asserts its refusal.
- **A bundle arriving over a network.** TLS is not optional and a redirect may
  not leave it, so a server cannot downgrade a fetch to plaintext by asking.
  Bodies and registry layers are bounded while they are read rather than trusted
  to match a declared length, and registry content is checked against the digests
  the registry advertises for it.
- **A bundle from someone other than your vendor.** A detached minisign
  signature over the bundle's `SHA256SUMS` is verified against keys the
  *installation* configures, never keys the bundle names.
  `policy.require_signature` makes one mandatory, and the two checks compose:
  signature → `SHA256SUMS` → every file.

## The machine's signing key

Each installation mints an Ed25519 key at `init`, in minisign format, at
`/etc/<product>/signing/identity.key` (`0400`, in a `0700` directory). It signs
statements the machine makes *about itself* — the attestation written after each
lifecycle operation, and the row it publishes for the fleet view. The public
half is recorded in installation state, so an export carries it; to read it off
a running machine, `morzer fleet publish --dry-run --json` prints the key that
would sign the row and mints nothing. `morzer installation describe` deliberately
does not: that document is desired state, and a signing key is machine identity.

Beside it, `init` mints an ML-DSA-65 key at
`/etc/<product>/signing/identity.mldsa65.key`, under the same permissions, and
records its public half as `signing.pq_key`
([RFC 0078](.telltale/specs/0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations/design.md)
P3). A machine made before 0.26 has none until its keys are rotated, which
`morzer doctor` names. The two keys rotate together, and a rebuilt machine
mints both.

This does not reverse the rule that keeps release signing off deployment hosts
([RFC 0004](.telltale/specs/0004-distribution-and-verification/design.md) decision 8). That rule
protects a *vendor's* key, whose signatures every customer trusts. This one
speaks for one installation, to whoever reads that installation's artifacts, and
a host holding a key that can impersonate only itself has given nothing away.

**What a signature by it proves**, carried verbatim in every document it signs:

> This signature proves that a process holding this installation's signing key
> produced these bytes. It does not prove the bytes are true, it does not prove
> the machine was uncompromised when it signed, and it does not identify the
> operator.

There is no passphrase, deliberately: the key is used unattended by a timer, and
a passphrase for an unattended signer is a passphrase stored beside the key.

**Losing it is not recoverable, and that is an accepted cost.** Old signatures
stay verifiable against the recorded public key; only the ability to make new
ones is lost. `morzer init --repair` signs with a new key from then on and keeps
the lost one under `signing.previous_keys` with `reason: repair`. That is a
small enough loss that a recovery path — one more secret
to protect, travelling in an export — is the worse trade. The age identity is
the opposite case, and is why it gets ceremony this key does not.

**A rebuilt machine is a new signer.** An export never carries a private key, so
`installation import` mints a fresh one and records the predecessor's public key
under `signing.previous_keys`. A signature checking out against one of those is
*provenance* — "signed by a predecessor of this installation" — and never plain
validity. Collapsing the two would make rotation useless.

### Rotation protects the future and repairs nothing

`morzer installation rotate-signing-key` replaces the key
([RFC 0028](.telltale/specs/0028-the-machines-signing-identity/design.md) P2). It mints a new
one, records the old public key under `signing.previous_keys` with
`reason: rotation`, and then moves the new key into place, so the old private
key is gone and its signatures still verify — as *signed by a predecessor*,
never as the current key. The rotation's own statement is signed by the new key.
A fleet roster that names this machine needs its entry moved to the new key.

The sentence to read before rotating after a suspected compromise:

**Rotating does not un-sign anything.** Every artifact bearing the old key stays
suspect, including the ones that look old, because whoever holds a stolen key
can back-date a statement as easily as write a current one. `retired_at` is
recorded for an operator reading their own timeline; it is **not** a check, and
no verifier may reject a signature for being dated after it — the date comes
from the artifact, and the artifact is what the forger writes.

An operator who still vouches for particular artifacts re-signs those. The rest
stay suspect. Closing this properly needs a chronology an attacker cannot write
— a countersignature from off the machine, or a transparency log — and neither
is built. See [RFC 0028](.telltale/specs/0028-the-machines-signing-identity/design.md).

## What is not

- **A malicious root user on the same machine.** Anyone with root can read the
  age identity and every rendered secret. Nothing here defends against that.
- **Attacks against the Docker daemon itself.**
- **A malicious release bundle from a trusted vendor.** Hooks run as root by
  design — that is what a hook *is*. Signature verification proves a bundle came
  from the holder of a key. It does not prove the bundle is safe to run, and it
  is not intended to. Signing narrows *who* can hand you a release; it does not
  narrow what a release can do.
- **The secrecy of a recovery key stored on the machine it protects.** Move it
  elsewhere; `init` says so when it generates one.

## Known gaps

Stated here rather than discovered during an incident:

- A signature's *freshness* is checked only against what the machine has seen.
  `update` refuses a release older than the one installed unless an operator
  passes `--allow-older`, and a channel is refused a release older than one it
  already delivered, until a `rollback` or an `--allow-older` install lowers
  that memory to the release it installed. A vendor who publishes a signed
  channel index ([RFC 0037](.telltale/specs/0037-freshness-of-a-signed-release/design.md)) closes
  the rest for a machine that pins their key: a channel held on an old release
  shows as an index that expires, or one naming another release than the tag
  serves. What remains is a channel without an index, a machine with no pinned
  key, a release installed from a path, and the time until an index expires:
  there, a correctly signed older release can still be the newest thing a
  machine knows of.
- A signature is verified *after* the archive is extracted, because it travels
  inside the bundle. Extraction is confined and bounded, so what an unsigned
  hostile archive can do is refuse to extract — but the ordering is worth
  knowing: the extractor runs on bytes nothing has authenticated yet.
- An attestation leaves the machine as it is written, to the same targets the
  backups go to, and a push that fails does not fail the operation. So a machine
  lost between writing a statement and pushing it takes that statement with it;
  `morzer doctor` reports statements that are still only local, and `morzer
  attest push` sends them. An installation with no backup target has nowhere
  to push, so its whole record is local.
- Redaction is bounded by what the manager knows. A support bundle reports zero
  replacements in a file when no value this installation *currently* holds
  appeared in it — which is not the same as the file being clean, because a
  secret that was rotated away, or one that was never declared to the manager,
  is not something it can recognise. The same bound applies to the text a
  failing step contributes to an attestation, and that artifact is pushed off
  the machine automatically.
- A fleet row cannot be authenticated without a roster. Rows from several
  machines share one prefix, so a machine that overwrites its neighbour's row
  rewrites the payload, the embedded key and the signature together, and the
  result verifies perfectly against itself. A listing also cannot show a row
  that was never written or that somebody removed. `morzer fleet ls --expect`
  is what answers both, and without it the `signature` column says a signature
  is present rather than that it checks out.
- Every signature that is required is a classical one, unless an operator
  trusts a post-quantum key. A product bundle and a channel index may carry
  ML-DSA signatures beside minisign's
  ([RFC 0078](.telltale/specs/0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations/design.md)),
  and a manager refuses one that does not verify against a post-quantum key it
  trusts. An installation that requires a signature and trusts an ML-DSA key
  also refuses a product bundle without a signature of that key's suite. But a
  key of that suite is trusted only if an operator adds one, a channel index is
  still accepted without ML-DSA signatures, the manager's own
  releases need only `morzer.pub`'s signature, those with post-quantum
  signatures are checked against a root nothing requires yet, and attestations, fleet
  rows, facts, support archives and desired-state documents are signed with
  minisign only. A forger who can break Ed25519 can still produce what those
  accept.

## Dependency advisories with no code change

An advisory against a module this project depends on is not the same as a
vulnerability in this project, and the difference is worth writing down once
rather than re-deriving it each time a scanner reports one.

`govulncheck ./...` is the check that answers it: it resolves call paths, so it
distinguishes "the module is in the graph" from "this code reaches the
vulnerable symbol". Scorecard's vulnerabilities check works at module level and
cannot make that distinction, so it reports both alike.

- **[GO-2026-5932](https://osv.dev/GO-2026-5932) — `golang.org/x/crypto/openpgp`
  is unmaintained.** Not imported anywhere in this repository. `x/crypto` is
  here for `ssh` and `ssh/knownhosts`, which the SFTP backup target uses; the
  advisory covers a sibling package with no fixed version, since its remedy is
  to stop using it. `govulncheck` reports it as not called. Nothing to change,
  and no version to move to.

## Closed gaps

Kept here because a security policy that only ever grows is one nobody trusts to
be current.

- **The manager stored no credentials for HTTPS** (closed 2026-11-23). A bundle
  behind authentication could be fetched only with a password typed into its
  URL, where it sat in argv and shell history, and a bearer token could not be
  sent at all. `morzer release source add` now names a server and the secret
  its token or login is in, and `init --source-secret-file` takes one for the
  first install. The credential is sent only to the authority it names, over
  TLS, and never across a redirect to another host or port; a refusal names
  the secret, never the value. A password in a URL still works, with a warning.
  See [RFC 0038](.telltale/specs/0038-credentials-for-https-bundle-sources/design.md).

- **An attestation did not say a release's signature was verified**
  (closed 2026-10-29). Signatures are checked when a release is staged, and no
  statement said so, not even the `update` that did the checking. An `update`'s
  statement now reports its own check with the key it verified against. The
  release record keeps the check `init` or `update` made, so every later
  statement about that release reports it as `signature_verified_when_staged`,
  naming the operation that made it, never as a check of its own. The
  predicate moved to `…/attestation/v2` to carry the new field; v1 statements
  are still read. See [Attestations](https://morzecrew.github.io/morzer/latest/reference/attestations/#which-operation-verified-the-signature).

- **`doctor` said nothing about a record that could never leave the machine**
  (closed 2026-10-29). An installation with no backup target keeps every
  attestation local, and `doctor` checked pushing only where a target existed,
  so a machine that never configured one had the exposure of an air-gapped one
  without having chosen it, and no sign of it. `doctor` now reports how many
  statements are on the machine and that no target is configured to push them.
  It does so as information, shown by `doctor --verbose` and in `--json`,
  rather than as a warning: nothing records whether a machine is air-gapped on
  purpose, and a warning on every one that is would teach its operator to read
  past `doctor`.

- **There was no way to rotate the machine's signing key** (closed 2026-10-29).
  Retiring a key meant rebuilding the machine with `installation import`.
  `morzer installation rotate-signing-key` now does it in place; what a
  rotation can and cannot do is above, under
  [Rotation protects the future and repairs nothing](#rotation-protects-the-future-and-repairs-nothing).

- **`secret edit` and the `doctor` check for a `/run` that is not tmpfs were
  listed as missing after both had shipped** (corrected 2026-10-29). `morzer
  secret edit` decrypts into a temporary file on tmpfs for an editor and
  re-encrypts what changed, and `doctor`'s
  `secrets.ephemeral-storage` check warns when rendered secrets are not on
  memory-backed storage. See
  [RFC 0003](.telltale/specs/0003-secrets-recovery-and-onboarding/design.md).

- **A password in a bundle URL reached the journal** (closed 2026-10-29).
  `update` journalled its reference as typed, so `morzer update
  https://user:token@host/…` put the token in `operations.jsonl`, and a support
  bundle, which is built to be sent to a vendor, carried it on: its scrubber
  removes the values an installation holds, and a URL's password is not one.
  The reference is now journalled with the password removed, and a support
  bundle strips URL credentials from every journal record, including those
  written before the fix. A token used this way should be rotated.

- **A reachable XSS advisory in a markdown dependency** (closed 2026-08-12).
  `goldmark` before 1.7.17 carried [GO-2026-5320](https://osv.dev/GO-2026-5320),
  and it was reachable rather than merely present: `ui.RenderNotes` renders a
  release's notes through `glamour`, which reaches goldmark's HTML renderer.
  What a terminal does with the injected markup is another question, and not one
  worth resting on — the module is now 1.7.17 and `govulncheck` reports no
  reachable vulnerability. The golden renderings are unchanged by the upgrade.

- **`require_signature: true` refused every operation instead of enforcing
  signing** (closed 2026-08-03). Every part of the policy existed except a
  verifier that could satisfy it, so the one control that raised the bar made
  the tool unusable instead. A minisign verifier now enforces it, and an
  installation that requires a signature with no `policy.signing_keys`
  configured is refused where it is written rather than failing every later
  operation with a message about bundles.

- **The offline recovery key had no import path** (closed 2026-08-03). It could
  be created and registered, but nothing could rebuild a machine from it —
  a safeguard `init` insisted on and could not deliver. `installation export`
  and `installation import` close it, and the path is proven end to end against
  real age keys on every CI run: create an installation, delete its entire root,
  rebuild from the export plus the offline key, and read the secrets back with
  the new host's own identity. See
  [Recovering a lost machine](https://morzecrew.github.io/morzer/latest/operating/recovering-a-lost-machine/).

- **The cross-installation restore guard could never fire** (closed 2026-08-03).
  `restore` requires `--force`, and that same flag was passed down as the
  authorisation to restore a backup belonging to a *different* installation — so
  every restore that reached the check had already disabled it. Restoring one
  deployment's data over another now needs `--allow-cross-installation`, which
  is a separate answer to a separate question. Found by the recovery test above,
  not by review.
